package floor

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

// FuzzSalvageToolCall feeds arbitrary text to the salvage guard as a wire-less reply, against the
// salvage tests' tool menu and no history, and holds it to what the guard guarantees whatever the
// model wrote:
//
//   - nothing panics out of it;
//   - it fires exactly when it hands back a call, and a reply it leaves alone carries no text;
//   - every call names an offered tool, carries no ID (the engine assigns one), and carries
//     arguments that are one JSON object;
//   - the text handed back is the reply less what was salvaged, so it is never longer than the
//     reply;
//   - it is pure: the same reply yields the same answer on a second call.
//
// The seed corpus under testdata/fuzz/FuzzSalvageToolCall/ is every reply this package's tests
// hand the guard, plus overlapping-tag-and-fence: a fence that opens inside a <tool_call> pair's
// JSON string and closes past it, which once sliced the stripped text backwards.
func FuzzSalvageToolCall(f *testing.F) {
	offered := salvageOffered()

	f.Fuzz(func(t *testing.T, reply string) {
		calls, text, fired := SalvageToolCall(textResponse(reply), offered, nil)

		if fired != (len(calls) > 0) {
			t.Fatalf("fired = %v with %d calls, want fired exactly when a call is salvaged", fired, len(calls))
		}
		if !fired && text != "" {
			t.Errorf("guard did not fire but returned text %q, want none", text)
		}
		for i, call := range calls {
			if !slices.Contains(offered, call.Tool) {
				t.Errorf("call %d names %q, not one of the offered %v", i, call.Tool, offered)
			}
			if call.ID != "" {
				t.Errorf("call %d carries ID %q, want it left for the engine", i, call.ID)
			}
			var arguments map[string]json.RawMessage
			if err := json.Unmarshal(call.Arguments, &arguments); err != nil || arguments == nil {
				t.Errorf("call %d arguments %q are not one JSON object: %v", i, call.Arguments, err)
			}
		}
		if len(text) > len(reply) {
			t.Errorf("stripped text is %d bytes, longer than the %d-byte reply", len(text), len(reply))
		}

		againCalls, againText, againFired := SalvageToolCall(textResponse(reply), offered, nil)
		if againFired != fired || againText != text || !reflect.DeepEqual(againCalls, calls) {
			t.Errorf("a second call answered (%v, %q, %v), want the first answer (%v, %q, %v)",
				againCalls, againText, againFired, calls, text, fired)
		}
	})
}
