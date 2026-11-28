package pdfparse

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// programStream returns a stream Value whose decoded body is program, read through a Reader the
// way Interpret reads a page's content stream or a font's CMap.
func programStream(t *testing.T, program string) Value {
	t.Helper()

	reader := chainedReader(t, 0,
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(program), program))
	return reader.Trailer().Key("Root")
}

func TestInterpret_RefusesPastMaxStack(t *testing.T) {
	t.Parallel()

	ignore := func(*Stack, string) {}
	pushOnEveryOperator := func(stk *Stack, _ string) { stk.Push(newDict()) }
	cases := []struct {
		name         string
		program      string
		do           func(stk *Stack, op string)
		wantOverflow bool
	}{
		{name: "one operand past MaxStack", program: strings.Repeat("1 ", MaxStack+1),
			do: ignore, wantOverflow: true},
		{name: "MaxStack operands and an operator", program: strings.Repeat("1 ", MaxStack) + "op",
			do: ignore, wantOverflow: false},
		{name: "a callback that pushes on every operator, past MaxStack",
			program: strings.Repeat("op ", MaxStack+1), do: pushOnEveryOperator, wantOverflow: true},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			strm := programStream(t, testCase.program)

			recovered := panicOf(func() { Interpret(strm, testCase.do) })

			err, isError := recovered.(error)
			isOverflow := isError && errors.Is(err, ErrStackOverflow)
			if isOverflow != testCase.wantOverflow || (!testCase.wantOverflow && recovered != nil) {
				t.Fatalf("Interpret panicked with %v, want ErrStackOverflow: %v", recovered, testCase.wantOverflow)
			}
			if isOverflow && !strings.Contains(err.Error(), fmt.Sprint(MaxStack)) {
				t.Errorf("the overflow reads %q, want it to name the cap %d", err, MaxStack)
			}
		})
	}
}
