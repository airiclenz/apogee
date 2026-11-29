package workflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// fuzzReceipts are the receipts a parsed fuzz condition is evaluated against: the zero receipt,
// one carrying every field shape a receipt decodes to (a JSON number, a json.Number, a string, a
// list, a float past the int64 range), and one whose fields hold the wrong shapes.
var fuzzReceipts = []Receipt{
	{},
	{Status: StatusOK, Summary: "two issues", Fields: map[string]any{
		"findings": float64(3), "level": json.Number("2"), "verdict": "confirmed",
		"note": "looks fine", "paths": []any{"a", "b"}, "huge": float64(1e300),
	}},
	{Status: StatusBlocked, Fields: map[string]any{"findings": "three", "verdict": 3, "note": nil}},
}

// FuzzParseCond parses an arbitrary `when:` condition and holds ParseCond to what it guarantees
// whatever the recipe held:
//
//   - nothing panics out of ParseCond, nor out of Check or Eval on a condition it accepts;
//   - every error ParseCond or Check returns is a *CondError whose Token is the offending text
//     exactly as written at Offset in the input, or endOfInput at the input's length;
//   - a refused condition is the zero Cond, which evaluates false;
//   - an accepted condition wrapped as `not ( … )` parses too and evaluates to the opposite on
//     every receipt tried.
//
// The seed corpus under testdata/fuzz/FuzzParseCond/ is every condition this package's tests
// parse or hand a stage as its when:.
func FuzzParseCond(f *testing.F) {
	f.Fuzz(func(t *testing.T, input string) {
		cond, err := ParseCond(input)
		if err != nil {
			requireCondErrorQuotesInput(t, "ParseCond", input, err)
			if cond.Eval(fuzzReceipts[1]) {
				t.Fatalf("ParseCond(%q) refused the condition but it evaluates true", input)
			}
			return
		}

		for _, spec := range []ReceiptSpec{nil, condSpec} {
			if err := cond.Check(spec); err != nil {
				requireCondErrorQuotesInput(t, "Check", input, err)
			}
		}
		negated, err := ParseCond("not (" + input + ")")
		if err != nil {
			t.Fatalf("ParseCond(%q) accepted it, but its negation does not parse: %v", input, err)
		}
		for _, receipt := range fuzzReceipts {
			if cond.Eval(receipt) == negated.Eval(receipt) {
				t.Fatalf("ParseCond(%q) and its negation agree on %+v", input, receipt)
			}
		}
	})
}

// requireCondErrorQuotesInput fails t unless err is a *CondError quoting input: its Token sits at
// its Offset in input, or it is endOfInput at input's length.
func requireCondErrorQuotesInput(t *testing.T, call, input string, err error) {
	t.Helper()
	var condErr *CondError
	if !errors.As(err, &condErr) {
		t.Fatalf("%s(%q) = %v, want a *CondError", call, input, err)
	}
	if condErr.Token == endOfInput {
		if condErr.Offset != len(input) {
			t.Fatalf("%s(%q) quotes the %s at offset %d, want %d", call, input, endOfInput, condErr.Offset, len(input))
		}
		return
	}
	if condErr.Offset < 0 || condErr.Offset > len(input) || !strings.HasPrefix(input[condErr.Offset:], condErr.Token) {
		t.Fatalf("%s(%q) quotes %q at offset %d, which is not what the input holds there", call, input, condErr.Token, condErr.Offset)
	}
}
