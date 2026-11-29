package processing

import (
	"encoding/json"
	"testing"
)

// FuzzMarkdownFenced feeds arbitrary text to the markdown-fenced parser with the default config
// and holds both halves of it to what they guarantee whatever the model wrote:
//
//   - nothing panics out of ParseToolCall or StripToolCall;
//   - a call ParseToolCall finds carries arguments that are one JSON object, since every value
//     is encoded as a JSON string and the object is assembled from them;
//   - StripToolCall only cuts the markup out and trims, so it never returns more than it got.
//
// The seed corpus under testdata/fuzz/FuzzMarkdownFenced/ is every text this package's tests
// hand the parser.
func FuzzMarkdownFenced(f *testing.F) {
	parser := NewMarkdownFencedParser(MarkdownFencedConfig{})

	f.Fuzz(func(t *testing.T, raw string) {
		if call, found := parser.ParseToolCall(raw); found {
			var arguments map[string]json.RawMessage
			if err := json.Unmarshal(call.Arguments, &arguments); err != nil || arguments == nil {
				t.Errorf("call %q arguments %q are not one JSON object: %v", call.Tool, call.Arguments, err)
			}
		}

		if stripped := parser.StripToolCall(raw); len(stripped) > len(raw) {
			t.Errorf("StripToolCall returned %d bytes, more than the %d it got", len(stripped), len(raw))
		}
	})
}

// FuzzStripThinking feeds arbitrary text and arbitrary delimiter tokens to StripThinking and
// holds it to what it guarantees:
//
//   - nothing panics out of it, and it ends on any tokens — every step moves past a non-empty
//     token or stops;
//   - an empty token is the no-op pass-through: Visible is the text unchanged, with no reasoning;
//   - Visible is pieces of the text joined and trimmed, so it is never longer than the text
//     (Reasoning carries no such bound: its blank-line join can outgrow a text whose EndToken is
//     one byte);
//   - Reasoning is empty whenever HasReasoning is false.
//
// The seed corpus under testdata/fuzz/FuzzStripThinking/ is every text and token pair this
// package's tests hand StripThinking, a nil config recorded as two empty tokens.
func FuzzStripThinking(f *testing.F) {
	f.Fuzz(func(t *testing.T, raw, startToken, endToken string) {
		got := StripThinking(raw, &ThinkingConfig{StartToken: startToken, EndToken: endToken})

		if (startToken == "" || endToken == "") && (got.Visible != raw || got.HasReasoning) {
			t.Errorf("an empty token returned %+v, want the text passed through untouched", got)
		}
		if len(got.Visible) > len(raw) {
			t.Errorf("Visible is %d bytes, longer than the %d-byte text", len(got.Visible), len(raw))
		}
		if !got.HasReasoning && got.Reasoning != "" {
			t.Errorf("HasReasoning is false but Reasoning is %q", got.Reasoning)
		}
	})
}

// FuzzStripHarmony feeds arbitrary text to StripHarmony and holds it to what it guarantees:
//
//   - nothing panics out of it;
//   - Visible is the text outside every message plus the final-channel bodies, joined and
//     trimmed, so it is never longer than the text;
//   - Reasoning and Commentary are both empty whenever HasReasoning is false.
//
// The seed corpus under testdata/fuzz/FuzzStripHarmony/ is every text this package's tests
// hand StripHarmony.
func FuzzStripHarmony(f *testing.F) {
	f.Fuzz(func(t *testing.T, raw string) {
		got := StripHarmony(raw)

		if len(got.Visible) > len(raw) {
			t.Errorf("Visible is %d bytes, longer than the %d-byte text", len(got.Visible), len(raw))
		}
		if !got.HasReasoning && (got.Reasoning != "" || got.Commentary != "") {
			t.Errorf("HasReasoning is false but Reasoning is %q and Commentary %q", got.Reasoning, got.Commentary)
		}
	})
}

// FuzzDecodeSchemaTypedArgs feeds arbitrary arguments and an arbitrary argument schema to
// DecodeSchemaTypedArgs and holds it to what it guarantees:
//
//   - nothing panics out of it;
//   - arguments that were valid JSON come back valid JSON — either the same bytes or the object
//     re-encoded from members that each decoded as JSON.
//
// The seed corpus under testdata/fuzz/FuzzDecodeSchemaTypedArgs/ is every pair this package's
// tests hand it, plus hand-written pairs for the schema shapes they leave out: anyOf, oneOf and
// type lists, folded and duplicate keys, a fold two properties share, non-object arguments,
// trailing data and a malformed schema.
func FuzzDecodeSchemaTypedArgs(f *testing.F) {
	f.Fuzz(func(t *testing.T, args, schema []byte) {
		got := DecodeSchemaTypedArgs(args, schema)

		if json.Valid(args) && !json.Valid(got) {
			t.Errorf("valid arguments %q came back as invalid JSON %q", args, got)
		}
	})
}
