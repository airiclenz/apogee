package tui

import "testing"

// TestFooterControlsTableIsWellFormed pins the footer control table: every row has a distinct name,
// a span and a wired check; it carries exactly one of a verb and an opener; a verb names a
// commandSpecs entry, so the click drives a command a typed line could; and a verb row carries the
// wait note its click answers with while the verb cannot run.
func TestFooterControlsTableIsWellFormed(t *testing.T) {
	t.Parallel()
	if len(footerControls) == 0 {
		t.Fatal("footerControls is empty")
	}
	seen := map[string]bool{}
	for i, control := range footerControls {
		if control.name == "" {
			t.Errorf("row %d has no name", i)
		}
		if seen[control.name] {
			t.Errorf("row %d repeats the name %q", i, control.name)
		}
		seen[control.name] = true
		if control.span == nil || control.wired == nil {
			t.Errorf("row %q lacks its span or its wired check", control.name)
		}
		hasVerb, hasOpener := control.verb != "", control.open != nil
		if hasVerb == hasOpener {
			t.Errorf("row %q: verb %q and opener set %v — want exactly one", control.name, control.verb, hasOpener)
		}
		if !hasVerb {
			continue
		}
		if _, ok := commandByName(control.verb); !ok {
			t.Errorf("row %q names the verb %q, which commandSpecs does not carry", control.name, control.verb)
		}
		if control.waitNote == "" {
			t.Errorf("verb row %q has no wait note", control.name)
		}
	}
}
