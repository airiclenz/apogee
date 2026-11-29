package boundedio

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// testLimit is the cap the boundary tables run at: small enough to spell out, large enough that
// max-1, max and max+1 are distinct non-empty inputs.
const testLimit = 16

// errRead is the failure the erroring readers below return.
var errRead = errors.New("read failed")

// endlessReader never ends: every read fills the buffer, so a reader that is not bounded by its
// cap would never return.
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// failingAfter yields data and then fails with errRead, one byte per read so the failure lands on
// the very next read after the data.
func failingAfter(data string) io.Reader {
	return io.MultiReader(iotest.OneByteReader(strings.NewReader(data)), iotest.ErrReader(errRead))
}

func TestReadAll_CapBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		max       int64
		size      int
		isRefused bool
	}{
		{name: "one byte under the cap", max: testLimit, size: testLimit - 1},
		{name: "exactly the cap", max: testLimit, size: testLimit},
		{name: "one byte over the cap", max: testLimit, size: testLimit + 1, isRefused: true},
		{name: "empty input under a zero cap", max: 0, size: 0},
		{name: "one byte under a zero cap", max: 0, size: 1, isRefused: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			input := strings.Repeat("a", tt.size)

			data, err := ReadAll(iotest.OneByteReader(strings.NewReader(input)), tt.max)

			if !tt.isRefused {
				if err != nil || string(data) != input {
					t.Fatalf("ReadAll = (%q, %v), want (%q, nil)", data, err, input)
				}
				return
			}
			if !errors.Is(err, ErrTooLarge) || data != nil {
				t.Fatalf("ReadAll = (%q, %v), want (nil, ErrTooLarge)", data, err)
			}
		})
	}
}

func TestReadAll_ErrorNamesTheCap(t *testing.T) {
	t.Parallel()

	_, err := ReadAll(strings.NewReader(strings.Repeat("a", testLimit+1)), testLimit)

	if err == nil || err.Error() != "input too large: more than 16 bytes" {
		t.Fatalf("ReadAll error = %v, want %q", err, "input too large: more than 16 bytes")
	}
}

func TestReadAll_StopsAnEndlessSource(t *testing.T) {
	t.Parallel()

	_, err := ReadAll(endlessReader{}, testLimit)

	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ReadAll over an endless source = %v, want ErrTooLarge", err)
	}
}

func TestReadAll_ReadErrorKeepsThePartialBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
	}{
		{name: "error before the cap", input: strings.Repeat("a", testLimit-1)},
		{name: "error on the read past a full cap", input: strings.Repeat("a", testLimit)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			data, err := ReadAll(failingAfter(tt.input), testLimit)

			if !errors.Is(err, errRead) || string(data) != tt.input {
				t.Fatalf("ReadAll = (%q, %v), want (%q, %v)", data, err, tt.input, errRead)
			}
		})
	}
}

func TestReadPrefix_CapBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		max           int64
		size          int
		wantSize      int
		wantTruncated bool
	}{
		{name: "one byte under the cap", max: testLimit, size: testLimit - 1, wantSize: testLimit - 1},
		{name: "exactly the cap", max: testLimit, size: testLimit, wantSize: testLimit},
		{name: "one byte over the cap", max: testLimit, size: testLimit + 1, wantSize: testLimit, wantTruncated: true},
		{name: "empty input under a zero cap", max: 0, size: 0, wantSize: 0},
		{name: "one byte under a zero cap", max: 0, size: 1, wantSize: 0, wantTruncated: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			input := strings.Repeat("a", tt.size)

			data, truncated, err := ReadPrefix(iotest.OneByteReader(strings.NewReader(input)), tt.max)

			want := input[:tt.wantSize]
			if err != nil || string(data) != want || truncated != tt.wantTruncated {
				t.Fatalf("ReadPrefix = (%q, %v, %v), want (%q, %v, nil)", data, truncated, err, want, tt.wantTruncated)
			}
		})
	}
}

func TestReadPrefix_StopsAnEndlessSource(t *testing.T) {
	t.Parallel()

	data, truncated, err := ReadPrefix(endlessReader{}, testLimit)

	if err != nil || len(data) != testLimit || !truncated {
		t.Fatalf("ReadPrefix over an endless source = (%d bytes, %v, %v), want (%d bytes, true, nil)",
			len(data), truncated, err, testLimit)
	}
}

func TestReadPrefix_ReadErrorBeforeTheCapKeepsThePartialBody(t *testing.T) {
	t.Parallel()
	input := strings.Repeat("a", testLimit-1)

	data, truncated, err := ReadPrefix(failingAfter(input), testLimit)

	if !errors.Is(err, errRead) || string(data) != input || truncated {
		t.Fatalf("ReadPrefix = (%q, %v, %v), want (%q, false, %v)", data, truncated, err, input, errRead)
	}
}

func TestReadPrefix_ErrorOnTheProbeByteIsNotSurfaced(t *testing.T) {
	t.Parallel()
	input := strings.Repeat("a", testLimit)

	data, truncated, err := ReadPrefix(failingAfter(input), testLimit)

	if err != nil || string(data) != input || truncated {
		t.Fatalf("ReadPrefix = (%q, %v, %v), want (%q, false, nil)", data, truncated, err, input)
	}
}

// jsonString returns a JSON string literal exactly size bytes long, quotes included.
func jsonString(t *testing.T, size int) string {
	t.Helper()
	if size < 2 {
		t.Fatalf("a JSON string literal takes at least 2 bytes, asked for %d", size)
	}
	return `"` + strings.Repeat("a", size-2) + `"`
}

func TestNewJSONDecoder_CapBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		size      int
		isRefused bool
	}{
		{name: "one byte under the cap", size: testLimit - 1},
		{name: "exactly the cap", size: testLimit},
		{name: "one byte over the cap", size: testLimit + 1, isRefused: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			input := jsonString(t, tt.size)

			var got string
			err := NewJSONDecoder(iotest.OneByteReader(strings.NewReader(input)), testLimit).Decode(&got)

			if tt.isRefused {
				if !errors.Is(err, ErrTooLarge) {
					t.Fatalf("Decode = %v, want ErrTooLarge", err)
				}
				return
			}
			if err != nil || got != input[1:len(input)-1] {
				t.Fatalf("Decode = (%q, %v), want (%q, nil)", got, err, input[1:len(input)-1])
			}
		})
	}
}

func TestNewJSONDecoder_ZeroCapRefusesAnyValue(t *testing.T) {
	t.Parallel()

	var got int
	err := NewJSONDecoder(strings.NewReader("1"), 0).Decode(&got)

	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Decode under a zero cap = %v, want ErrTooLarge", err)
	}
}

func TestNewJSONDecoder_OversizedValueIsNotAnUnexpectedEOF(t *testing.T) {
	t.Parallel()
	input := `{"text":` + jsonString(t, 4*testLimit) + `}`

	var got map[string]string
	err := NewJSONDecoder(strings.NewReader(input), testLimit).Decode(&got)

	if !errors.Is(err, ErrTooLarge) || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Decode of an oversized object = %v, want ErrTooLarge and not io.ErrUnexpectedEOF", err)
	}
}

func TestNewJSONDecoder_StopsAnEndlessSource(t *testing.T) {
	t.Parallel()
	source := io.MultiReader(strings.NewReader(`"`), endlessReader{})

	var got string
	err := NewJSONDecoder(source, testLimit).Decode(&got)

	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Decode over an endless source = %v, want ErrTooLarge", err)
	}
}

func TestNewJSONDecoder_ReadErrorPassesThrough(t *testing.T) {
	t.Parallel()

	var got string
	err := NewJSONDecoder(failingAfter(`"aa`), testLimit).Decode(&got)

	if !errors.Is(err, errRead) {
		t.Fatalf("Decode over a failing source = %v, want %v", err, errRead)
	}
}

func TestNegativeLimitPanics(t *testing.T) {
	t.Parallel()

	calls := map[string]func(){
		"ReadAll":        func() { _, _ = ReadAll(bytes.NewReader(nil), -1) },
		"ReadPrefix":     func() { _, _, _ = ReadPrefix(bytes.NewReader(nil), -1) },
		"NewJSONDecoder": func() { _ = NewJSONDecoder(bytes.NewReader(nil), -1) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recover() == nil {
					t.Fatalf("%s with a negative limit did not panic", name)
				}
			}()

			call()
		})
	}
}
