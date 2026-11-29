package tools

import (
	"slices"
	"strings"
	"testing"
)

// FuzzApplyPatch parses arbitrary patch text and applies it to an arbitrary file, and holds the
// edit tool's patch path to what it guarantees whatever the model sent:
//
//   - nothing panics out of parsing or applying;
//   - a refused patch hands back no text (applyPatch is pure, so the file itself is never at
//     stake; the tool discards the result on any error);
//   - a patch of context lines only, none under "*** Add File", either is refused or leaves every
//     line's content as it was. The comparison strips each line's ending, "\r" included: a block
//     takes the ending of the line it starts on (see applyPatch), so a context-only hunk over
//     mixed endings may rewrite an ending but never a character of a line;
//   - the same holds for the patch's own hunks recast as context only (each hunk's removed lines
//     kept on both sides), which reaches the identity check from any patch the fuzzer writes.
//
// The seed corpus under testdata/fuzz/FuzzApplyPatch/ is every patch this package's tests parse or
// apply, paired with the file it was applied to (empty for a parse-only test; a hunk a test builds
// directly is spelled as '-' and '+' lines), plus three context-only patches: one over mixed
// endings with a "\r" inside a line, one ending in a blank context line, and one under
// "*** Add File".
func FuzzApplyPatch(f *testing.F) {
	f.Fuzz(func(t *testing.T, original, patch string) {
		hunks := parsePatchHunks(patch)
		out, err := applyPatch(original, hunks)
		if err != nil && out != "" {
			t.Fatalf("applyPatch(%q) refused the patch with %v but handed back %q, want no text", original, err, out)
		}
		if err == nil && contextOnly(hunks) {
			assertSameLines(t, original, out, patch)
		}

		recast := make([]patchHunk, len(hunks))
		for i, hunk := range hunks {
			recast[i] = patchHunk{oldLines: hunk.oldLines, newLines: hunk.oldLines}
		}
		out, err = applyPatch(original, recast)
		if err != nil {
			if out != "" {
				t.Fatalf("applyPatch(%q) refused the patch %q recast as context only with %v but handed back %q, want no text", original, patch, err, out)
			}
			return
		}
		assertSameLines(t, original, out, patch)
	})
}

// contextOnly reports whether every hunk keeps exactly the lines it matches and none sits under
// "*** Add File", where a hunk with no lines left to match appends at the file's end.
func contextOnly(hunks []patchHunk) bool {
	for _, hunk := range hunks {
		if hunk.addFile || !slices.Equal(hunk.oldLines, hunk.newLines) {
			return false
		}
	}
	return true
}

// assertSameLines fails the test unless got holds the same lines as want, each compared without
// its line ending ("\n", and every "\r" before it or ending an unterminated last line).
func assertSameLines(t *testing.T, want, got, patch string) {
	t.Helper()
	if !slices.Equal(contentLines(got), contentLines(want)) {
		t.Fatalf("a context-only patch %q turned %q into %q, want the same lines", patch, want, got)
	}
}

// contentLines splits text at each "\n" and strips the "\r"s each piece ends with.
func contentLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, "\r")
	}
	return lines
}

// fuzzScriptBody is the body FuzzCleanHTMLText appends inside a closed <script> element. It opens
// with a NUL because nothing but a NUL in the input can put one in the output: an entity that
// names U+0000 decodes to U+FFFD, and every replacement the cleaner makes is a space, a break or a
// sentinel. So a page that holds no NUL of its own must come out with no trace of the body.
const fuzzScriptBody = "\x00fuzz-script-body"

// FuzzCleanHTMLText cleans arbitrary markup in either form and holds the cleaner to what it
// guarantees whatever the page held:
//
//   - nothing panics out of it, in either form;
//   - the fragment form is one line: no newline and no carriage return;
//   - the page form lets none of its working sentinels through — the break (a carriage return),
//     the <pre> space and the <pre> tab — and leaves no empty line;
//   - the page form drops the body of a closed <script> element appended to the page, checked
//     only when the page holds no NUL (see fuzzScriptBody).
//
// The fragment form passes the private-use sentinel runes through as text — it never protects a
// <pre> — and its output is pinned byte-for-byte (TestCleanHTMLText_FragmentFormIsUnchanged), so
// the sentinel check is the page form's alone.
//
// The seed corpus under testdata/fuzz/FuzzCleanHTMLText/ is every page and fragment this
// package's tests clean, plus hand-written pages: a <pre> block, each skipped element and a
// comment, an unclosed <script>, the sentinels spelled raw and as entities, and a fragment
// carrying them.
func FuzzCleanHTMLText(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string, mode uint8) {
		if htmlTextMode(mode%2) == htmlFragment {
			if got := cleanHTMLText(s, htmlFragment); strings.ContainsAny(got, "\n\r") {
				t.Fatalf("cleanHTMLText(%q, htmlFragment) = %q, want one line", s, got)
			}
			return
		}

		got := cleanHTMLText(s, htmlPage)
		for _, sentinel := range []string{htmlBreak, htmlPreSpace, htmlPreTab} {
			if strings.Contains(got, sentinel) {
				t.Fatalf("cleanHTMLText(%q, htmlPage) = %q, which still holds the sentinel %q", s, got, sentinel)
			}
		}
		if got != "" && slices.Contains(strings.Split(got, "\n"), "") {
			t.Fatalf("cleanHTMLText(%q, htmlPage) = %q, which holds an empty line", s, got)
		}

		if strings.ContainsRune(s, 0) {
			return
		}
		page := s + "<script>" + fuzzScriptBody + "</script>"
		if got := cleanHTMLText(page, htmlPage); strings.Contains(got, fuzzScriptBody) {
			t.Fatalf("cleanHTMLText(%q, htmlPage) = %q, which keeps the script body", page, got)
		}
	})
}
