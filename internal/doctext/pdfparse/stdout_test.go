package pdfparse

import (
	"io"
	"os"
	"testing"
)

// captureStdout runs read with os.Stdout redirected into a pipe and returns every byte written to
// it. The redirect swaps a process-wide variable, so a test calling it must not run in parallel.
func captureStdout(t *testing.T, read func()) []byte {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	original := os.Stdout
	os.Stdout = writer
	restored := false
	restore := func() {
		if !restored {
			os.Stdout = original
			restored = true
		}
	}
	t.Cleanup(restore)

	written := make(chan []byte, 1)
	go func() {
		captured, _ := io.ReadAll(reader)
		written <- captured
	}()

	read()
	restore()
	if err := writer.Close(); err != nil {
		t.Fatalf("closing the pipe's write end: %v", err)
	}
	captured := <-written
	if err := reader.Close(); err != nil {
		t.Fatalf("closing the pipe's read end: %v", err)
	}
	return captured
}

// TestReadDict_NonNameKeyWritesNothingToStdout pins that a dictionary key which is not a name
// fails the read as a parse error without echoing the document's bytes — here a terminal
// clipboard escape sequence — to stdout. Serial: it redirects os.Stdout.
func TestReadDict_NonNameKeyWritesNothingToStdout(t *testing.T) {
	var recovered any
	captured := captureStdout(t, func() {
		recovered = panicOf(func() {
			programBuffer("<< (k\x1b]52;c;AAAA\x07) 1 >>").readObject()
		})
	})

	if len(captured) != 0 {
		t.Errorf("reading the dictionary wrote %d bytes to stdout: %q", len(captured), captured)
	}
	if recovered == nil {
		t.Fatal("reading a dictionary with a non-name key did not fail")
	}
	if _, ok := recovered.(error); !ok {
		t.Errorf("the read panicked with %T(%v), want a parse error", recovered, recovered)
	}
}
