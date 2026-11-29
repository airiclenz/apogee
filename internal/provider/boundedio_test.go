package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/boundedio"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// paddedReply is a well-formed non-streamed reply of exactly maxResponseBodyBytes+1 bytes: the
// reply text is padded so the document closes one byte past the cap, which only a capped decode
// refuses.
func paddedReply(prefix, suffix string) string {
	return prefix + strings.Repeat("a", maxResponseBodyBytes+1-len(prefix)-len(suffix)) + suffix
}

// TestRespond_OversizedReplyIsTooLarge proves a non-streamed 200 past maxResponseBodyBytes fails
// on both wires with an error wrapping boundedio.ErrTooLarge, wrapped as the response decode
// error, rather than as a truncated-JSON error or a reply buffered whole.
func TestRespond_OversizedReplyIsTooLarge(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		wire Wire
		body string
	}{
		{
			name: "openai wire",
			wire: WireOpenAI,
			body: paddedReply(`{"choices":[{"message":{"role":"assistant","content":"`, `"}}]}`),
		},
		{
			name: "anthropic wire",
			wire: WireAnthropic,
			body: paddedReply(`{"type":"message","role":"assistant","content":[{"type":"text","text":"`, `"}]}`),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{HTTP: &stubllm.HTTPReply{
				Status:      http.StatusOK,
				Body:        tt.body,
				ContentType: "application/json",
			}}}})

			_, err := NewClient(srv.URL, "m", WithWire(tt.wire)).Respond(context.Background(), Request{})

			if !errors.Is(err, boundedio.ErrTooLarge) {
				t.Fatalf("Respond error = %v, want one wrapping boundedio.ErrTooLarge", err)
			}
			if !strings.Contains(err.Error(), "decode response") {
				t.Errorf("error = %q, want it wrapped as the response decode error", err)
			}
		})
	}
}

// TestErrorBody_MarkerPastCapNeverClassifies proves a scripted non-2xx body is read through
// maxErrorBodyBytes on both surfaces: an overflow marker sitting past the cap never reaches the
// classifier, while the same marker inside the cap classifies as an overflow. The rendered text
// stays within the sanitised bound however much was read.
func TestErrorBody_MarkerPastCapNeverClassifies(t *testing.T) {
	t.Parallel()

	const marker = "context length exceeded"
	filler := strings.Repeat("A", maxErrorBodyBytes)

	tests := []struct {
		name         string
		body         string
		wantOverflow bool
	}{
		{name: "marker past the cap is never read", body: filler + marker},
		{name: "marker ending at the cap still fires", body: filler[len(marker):] + marker, wantOverflow: true},
		{name: "marker within the cap still fires", body: marker + filler, wantOverflow: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			turn := stubllm.Turn{Repeat: true, HTTP: &stubllm.HTTPReply{Status: http.StatusBadRequest, Body: tt.body}}
			srv := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{turn}})
			client := NewClient(srv.URL, "m")

			_, err := client.Respond(context.Background(), Request{})
			if err == nil {
				t.Fatal("Respond returned no error, want the capped body surfaced as one")
			}
			if got := errors.Is(err, ErrContextOverflow); got != tt.wantOverflow {
				t.Errorf("Respond: errors.Is(err, ErrContextOverflow) = %t, want %t", got, tt.wantOverflow)
			}
			if len(err.Error()) > maxErrorLength+100 {
				t.Errorf("Respond error text is %d bytes, want the sanitised bound", len(err.Error()))
			}

			deltas := collectStream(client, Request{})
			if len(deltas) != 1 {
				t.Fatalf("Stream deltas = %+v, want a single terminal delta", deltas)
			}
			wantKind := DeltaError
			if tt.wantOverflow {
				wantKind = DeltaContextOverflow
			}
			if deltas[0].Kind != wantKind {
				t.Errorf("Stream kind = %q, want %q", deltas[0].Kind, wantKind)
			}
		})
	}
}

// TestIsLoadingReply_PeekKeepsBodyWhole proves the loading-reply peek reads at most
// maxErrorBodyBytes and puts every byte back: whatever size the 503 body is, the next reader —
// statusError, statusDelta, drain — reads it whole, and a loading marker past the cap never counts.
func TestIsLoadingReply_PeekKeepsBodyWhole(t *testing.T) {
	t.Parallel()

	const marker = `{"error":{"message":"Loading model","type":"unavailable_error"}}`
	tests := []struct {
		name        string
		body        string
		wantLoading bool
	}{
		{name: "body one byte under the cap", body: strings.Repeat("x", maxErrorBodyBytes-1)},
		{name: "body exactly the cap", body: strings.Repeat("x", maxErrorBodyBytes)},
		{name: "body one byte over the cap", body: strings.Repeat("x", maxErrorBodyBytes+1)},
		{name: "body far over the cap", body: strings.Repeat("x", 4*maxErrorBodyBytes)},
		{name: "loading marker within the cap", body: marker + strings.Repeat(" ", 2*maxErrorBodyBytes), wantLoading: true},
		{name: "loading marker past the cap", body: strings.Repeat(" ", maxErrorBodyBytes) + marker},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp := &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(bytes.NewReader([]byte(tt.body))),
			}

			if got := isLoadingReply(resp); got != tt.wantLoading {
				t.Errorf("isLoadingReply = %t, want %t", got, tt.wantLoading)
			}
			rest, err := boundedio.ReadAll(resp.Body, int64(len(tt.body)))
			if err != nil {
				t.Fatalf("reading the restored body: %v", err)
			}
			if string(rest) != tt.body {
				t.Errorf("restored body is %d bytes, want the whole %d-byte body", len(rest), len(tt.body))
			}
		})
	}
}
