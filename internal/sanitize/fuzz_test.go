package sanitize

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzStripEscapes strips arbitrary untrusted text in both forms and holds the strip to what it
// guarantees whatever the text held:
//
//   - nothing panics out of either form;
//   - neither output holds an ESC, a C0 control other than the newline and the tab, DEL, a C1
//     control or a bidi formatting character, read rune by rune (an invalid byte the fast path
//     keeps reads as U+FFFD, which is not a control);
//   - the line form holds no newline and no tab either;
//   - both forms are idempotent, and neither adds a rune;
//   - on valid UTF-8 the line form is the body form with each newline and tab folded to a space —
//     one rune for one rune, every other character where the body form sends it. On invalid
//     UTF-8 the two may differ by design: a form with nothing to rewrite keeps the raw bytes, one
//     that rewrites turns each into U+FFFD.
//
// The seed corpus under testdata/fuzz/FuzzStripEscapes/ is every string this package's tests hand
// either form, plus one mixing an invalid byte, a newline, a CSI pair, a tab, a bidi override and
// a C1 control.
func FuzzStripEscapes(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		body := StripEscapes(s)
		line := StripEscapesToLine(s)
		inRunes := utf8.RuneCountInString(s)

		for _, form := range []struct {
			name  string
			strip func(string) string
			out   string
			kept  func(rune) bool
		}{
			{"StripEscapes", StripEscapes, body, isBreak},
			{"StripEscapesToLine", StripEscapesToLine, line, func(rune) bool { return false }},
		} {
			for _, r := range form.out {
				if isControlOrBidi(r) && !form.kept(r) {
					t.Fatalf("%s(%q) = %q, which still holds %U", form.name, s, form.out, r)
				}
			}
			if again := form.strip(form.out); again != form.out {
				t.Fatalf("%s is not idempotent on %q: %q, then %q", form.name, s, form.out, again)
			}
			if n := utf8.RuneCountInString(form.out); n > inRunes {
				t.Fatalf("%s(%q) = %q holds %d runes, more than the input's %d", form.name, s, form.out, n, inRunes)
			}
		}

		if utf8.ValidString(s) {
			if folded := strings.NewReplacer("\n", " ", "\t", " ").Replace(body); line != folded {
				t.Fatalf("StripEscapesToLine(%q) = %q, want the body form %q folded: %q", s, line, body, folded)
			}
		}
	})
}

// isControlOrBidi reports whether r is in the class the strip removes, spelled from the contract
// rather than from isDropped: ESC and the rest of C0, DEL, C1 and the bidi formatting characters.
func isControlOrBidi(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r <= 0x9f) || BidiControl(r)
}
