package mcp

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// fuzzMessageMax is the bound the framing fuzz target reads under: small, so the fuzzer trips
// it often and every framing's reset path is reached by short inputs.
const fuzzMessageMax = 32

// FuzzLineBoundedReader reads arbitrary server output through the message-bounded reader under
// each framing, once as one chunk and once cut in two at split, and holds it to what the reader
// guarantees whatever the server sent:
//
//   - nothing panics out of it, and the only failure it reports is errMCPMessageTooLarge;
//   - the verdict does not depend on how the bytes were chunked;
//   - a plain HTTP body trips exactly when it is longer than the bound;
//   - with no trip, the caller reads exactly the input;
//   - on a trip, the caller has read a prefix of the input that passes a fresh reader with the
//     same bound and framing whole — the tripping chunk is withheld, so the two chunkings may
//     hand over prefixes of different lengths;
//   - a trip is sticky: the next Read returns the same error and never reaches the server.
//
// The seed corpus under testdata/fuzz/FuzzLineBoundedReader/ is the inputs this package's bound
// tests feed the reader, under each framing.
func FuzzLineBoundedReader(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte, split uint16, framing uint8) {
		mode := messageFraming(framing % 3)
		cut := int(split) % (len(data) + 1)

		whole, wholeErr := readBounded(t, mode, data)
		parts, partsErr := readBounded(t, mode, data[:cut], data[cut:])

		if !errors.Is(wholeErr, partsErr) {
			t.Fatalf("framing %d: whole read ended with %v, split at %d with %v, want one verdict", mode, wholeErr, cut, partsErr)
		}
		tripped := wholeErr != nil
		if mode == frameWholeBody && tripped != (len(data) > fuzzMessageMax) {
			t.Errorf("whole body of %d bytes tripped = %v, want a trip exactly past %d bytes", len(data), tripped, fuzzMessageMax)
		}
		if !tripped {
			if !bytes.Equal(whole, data) || !bytes.Equal(parts, data) {
				t.Errorf("framing %d: no trip, but the reads handed over %q and %q, want the input %q", mode, whole, parts, data)
			}
			return
		}
		for _, prefix := range [][]byte{whole, parts} {
			if !bytes.HasPrefix(data, prefix) {
				t.Errorf("framing %d: a tripped read handed over %q, not a prefix of the input %q", mode, prefix, data)
				continue
			}
			if again, err := readBounded(t, mode, prefix); err != nil || !bytes.Equal(again, prefix) {
				t.Errorf("framing %d: the handed-over prefix %q re-read as %q with %v, want it to pass whole", mode, prefix, again, err)
			}
		}
	})
}

// readBounded reads pieces through a lineBoundedReader with fuzzMessageMax and the given framing,
// one piece per underlying Read, and returns what the caller received and the reader's failure
// (nil at a clean end of input). It fails the test when the reader reports any other error, or
// when a Read after a trip does not repeat the trip or reaches the underlying reader.
func readBounded(t *testing.T, mode messageFraming, pieces ...[]byte) ([]byte, error) {
	t.Helper()
	total := 0
	for _, piece := range pieces {
		total += len(piece)
	}
	underlying := &countingReader{Reader: &pieceReader{pieces: pieces}}
	reader := &lineBoundedReader{r: underlying, max: fuzzMessageMax, framing: mode}
	buf := make([]byte, total+1)
	var out []byte
	for {
		n, err := reader.Read(buf)
		out = append(out, buf[:n]...)
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if !errors.Is(err, errMCPMessageTooLarge) {
			t.Fatalf("framing %d: Read failed with %v, want only %v", mode, err, errMCPMessageTooLarge)
		}
		readsAtTrip := underlying.reads
		if _, again := reader.Read(buf); !errors.Is(again, errMCPMessageTooLarge) || underlying.reads != readsAtTrip {
			t.Fatalf("framing %d: Read after the trip = %v with %d underlying reads, want the sticky %v with %d",
				mode, again, underlying.reads, errMCPMessageTooLarge, readsAtTrip)
		}
		return out, err
	}
}

// pieceReader hands over one piece per Read, then io.EOF. Every Read in readBounded offers a
// buffer longer than the whole input, so a piece is never cut.
type pieceReader struct {
	pieces [][]byte
}

func (p *pieceReader) Read(buf []byte) (int, error) {
	if len(p.pieces) == 0 {
		return 0, io.EOF
	}
	n := copy(buf, p.pieces[0])
	p.pieces = p.pieces[1:]
	return n, nil
}

// providerToolNameMax is the providers' tool-name length bound, from their shared pattern
// ^[a-zA-Z0-9_-]{1,64}$.
const providerToolNameMax = 64

// FuzzModelToolName feeds arbitrary qualified names to modelToolName and holds the result to
// what the providers accept and what the rule promises:
//
//   - every character is inside the providers' alphabet, and the name is at most 64 bytes;
//   - the result is empty exactly when the qualified name is;
//   - a name already inside the pattern comes back unchanged;
//   - it is idempotent: the result, offered again, comes back unchanged.
//
// The seed corpus under testdata/fuzz/FuzzModelToolName/ is the names TestModelToolName pins.
func FuzzModelToolName(f *testing.F) {
	f.Fuzz(func(t *testing.T, qualified string) {
		got := modelToolName(qualified)

		for _, r := range got {
			if !isModelToolNameRune(r) {
				t.Fatalf("modelToolName(%q) = %q; %q is outside the providers' alphabet", qualified, got, r)
			}
		}
		if len(got) > providerToolNameMax {
			t.Errorf("modelToolName(%q) = %q; %d bytes, longer than %d", qualified, got, len(got), providerToolNameMax)
		}
		if (got == "") != (qualified == "") {
			t.Errorf("modelToolName(%q) = %q; want an empty result exactly for an empty name", qualified, got)
		}
		if providerToolNamePattern.MatchString(qualified) && got != qualified {
			t.Errorf("modelToolName(%q) = %q; a name inside the pattern must come back unchanged", qualified, got)
		}
		if again := modelToolName(got); again != got {
			t.Errorf("modelToolName(%q) = %q, not idempotent on %q", got, again, qualified)
		}
	})
}
