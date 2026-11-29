package boundedio

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrTooLarge is wrapped by every error this package returns for an input past its cap. The
// wrapping error names the cap ("input too large: more than 1048576 bytes"), so a caller that
// renders its own wording branches on errors.Is and a caller that does not can pass it through.
var ErrTooLarge = errors.New("input too large")

// ReadAll reads r to its end and returns the bytes, refusing an input of more than max bytes.
//
// An input of exactly max bytes is accepted; one byte more returns a nil slice and an error
// wrapping ErrTooLarge that names max. No more than max+1 bytes are ever read from r, so an
// endless or hostile source costs at most the cap. A read error before the cap returns the bytes
// read so far alongside that error, as io.ReadAll does; so does an error on the read that checks
// for a byte past a full cap. max must not be negative.
func ReadAll(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(newCappedReader(r, max))
	if errors.Is(err, ErrTooLarge) {
		return nil, err
	}
	return data, err
}

// ReadPrefix returns the first max bytes of r, with truncated true when r held more.
//
// It reads at most one byte past the cap, and only to set truncated: an error from that extra
// read is never surfaced — the max bytes come back with truncated false and a nil error. A read
// error before the cap returns the bytes read so far alongside that error, with truncated false.
// The byte read past the cap is consumed from r and not returned. max must not be negative.
func ReadPrefix(r io.Reader, max int64) (data []byte, truncated bool, err error) {
	requireLimit(max)

	data, err = io.ReadAll(io.LimitReader(r, max))
	if err != nil || int64(len(data)) < max {
		return data, false, err
	}
	var probe [1]byte
	n, _ := io.ReadFull(r, probe[:])
	return data, n > 0, nil
}

// NewJSONDecoder returns a json.Decoder over r that fails with an error wrapping ErrTooLarge once
// it has read more than max bytes from r.
//
// The cap counts the bytes the decoder pulls from r, not the bytes of one value: a decoder buffers
// ahead, so the cap bounds everything it reads across every Decode call. A value that ends within
// the cap decodes; one that runs past it fails with the cap's error rather than with the
// io.ErrUnexpectedEOF an io.LimitReader cut would produce, so an oversized body never reads as a
// truncated one. max must not be negative.
func NewJSONDecoder(r io.Reader, max int64) *json.Decoder {
	return json.NewDecoder(newCappedReader(r, max))
}

// cappedReader passes through at most max bytes of r. Once they are spent, the next read checks
// for one byte more: none ends the stream as r does, one fails the read with the cap's error.
// That failure is sticky, so a caller that retries after it can never read past the cap.
type cappedReader struct {
	source    io.Reader
	max       int64
	remaining int64
	err       error
}

// newCappedReader wraps r in a cappedReader allowing max bytes.
func newCappedReader(r io.Reader, max int64) *cappedReader {
	requireLimit(max)
	return &cappedReader{source: r, max: max, remaining: max}
}

// Read implements io.Reader under the cap.
func (c *cappedReader) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if c.remaining == 0 {
		return 0, c.checkPastCap()
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.source.Read(p)
	c.remaining -= int64(n)
	return n, err
}

// checkPastCap reads one byte once the cap is spent. A byte arriving means the input is over the
// cap; otherwise r's own result (io.EOF, an error, or an empty read) stands.
func (c *cappedReader) checkPastCap() error {
	var probe [1]byte
	n, err := c.source.Read(probe[:])
	if n > 0 {
		c.err = fmt.Errorf("%w: more than %d bytes", ErrTooLarge, c.max)
		return c.err
	}
	return err
}

// requireLimit panics on a negative cap. Every cap is a named constant, so a negative one is a
// programming error that the first test reaching the call reports, never an input condition.
func requireLimit(max int64) {
	if max < 0 {
		panic(fmt.Sprintf("boundedio: negative size limit %d", max))
	}
}
