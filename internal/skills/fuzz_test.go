package skills

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzParseSkill parses an arbitrary untrusted SKILL.md and holds the parser to what it
// guarantees whatever the file held:
//
//   - nothing panics out of parseSkill, on either path (frontmatter or fallback) and through the
//     strict-then-lenient frontmatter read and the recipe parse;
//   - a skill it accepts carries a non-empty ID, DisplayName, Summary and Body, an ID of one token
//     (no whitespace, no control character), and no Dir — Load sets that, parseSkill never does;
//   - the caps hold, counted in runes as sanitize.ClampRunes counts them: Summary at most
//     maxSummaryLen, Description at most maxDescriptionLen, and Summary is where Description starts
//     whenever Description is valid UTF-8 (both clamp one text; a raw invalid byte the wider cap
//     keeps reads as U+FFFD once the narrower cap rewrites it, so the two differ only then);
//   - Triggers holds at most maxTriggers phrases, each non-empty, at most maxTriggerLen runes, and
//     none repeated.
//
// The seed corpus under testdata/fuzz/FuzzParseSkill/ is every SKILL.md this package's parse
// tests hand parseSkill as a literal, plus each shipped skill's SKILL.md.
func FuzzParseSkill(f *testing.F) {
	f.Fuzz(func(t *testing.T, content string) {
		sk, err := parseSkill(content, "fuzz")
		if err != nil {
			return
		}

		for name, value := range map[string]string{"ID": sk.ID, "DisplayName": sk.DisplayName, "Summary": sk.Summary, "Body": sk.Body} {
			if value == "" {
				t.Fatalf("parseSkill(%q) accepted a skill with an empty %s: %+v", content, name, sk)
			}
		}
		if r, bad := badIDRune(sk.ID); bad {
			t.Fatalf("parseSkill(%q) accepted id %q, which holds %U", content, sk.ID, r)
		}
		if sk.Dir != "" {
			t.Fatalf("parseSkill(%q) set Dir to %q; only Load sets it", content, sk.Dir)
		}
		if n := utf8.RuneCountInString(sk.Summary); n > maxSummaryLen {
			t.Fatalf("parseSkill(%q): Summary holds %d runes, past the %d cap", content, n, maxSummaryLen)
		}
		if n := utf8.RuneCountInString(sk.Description); n > maxDescriptionLen {
			t.Fatalf("parseSkill(%q): Description holds %d runes, past the %d cap", content, n, maxDescriptionLen)
		}
		if utf8.ValidString(sk.Description) && !strings.HasPrefix(sk.Description, sk.Summary) {
			t.Fatalf("parseSkill(%q): Description %q does not start with Summary %q", content, sk.Description, sk.Summary)
		}

		if len(sk.Triggers) > maxTriggers {
			t.Fatalf("parseSkill(%q): %d triggers, past the %d cap", content, len(sk.Triggers), maxTriggers)
		}
		seen := make(map[string]bool, len(sk.Triggers))
		for _, trigger := range sk.Triggers {
			if trigger == "" {
				t.Fatalf("parseSkill(%q): an empty trigger in %q", content, sk.Triggers)
			}
			if n := utf8.RuneCountInString(trigger); n > maxTriggerLen {
				t.Fatalf("parseSkill(%q): trigger %q holds %d runes, past the %d cap", content, trigger, n, maxTriggerLen)
			}
			if seen[trigger] {
				t.Fatalf("parseSkill(%q): trigger %q repeats in %q", content, trigger, sk.Triggers)
			}
			seen[trigger] = true
		}
	})
}
