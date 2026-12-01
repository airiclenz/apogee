package tui

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// TestWorkspaceRootShorten pins the four cases the rule is made of (layout.md, "The rules behind
// the tool-call sketch"): a path inside the workspace prints relative to it with no leading `./`
// and no leading separator, the root itself prints `.`, a path OUTSIDE the workspace keeps its
// absolute form, and a path that arrived relative is passed through untouched.
//
// The rows past those four are the boundary rules, and they are the ones that would break
// silently: a sibling directory whose name merely opens with the root's spelling must survive
// whole, a longer path that merely ENDS in the root's spelling is a different directory, and
// ordinary prose carrying a slash is not a path at all.
func TestWorkspaceRootShorten(t *testing.T) {
	t.Parallel()

	abs := func(slashPath string) string { return testAbsPath(t, slashPath) }
	sep := string(filepath.Separator)
	root := abs("/home/me/proj")
	ws := newWorkspaceRoot(root)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"a path inside the workspace loses the root", abs("/home/me/proj/docs/plan.md"), filepath.FromSlash("docs/plan.md")},
		{"a file at the top of the workspace keeps no separator", abs("/home/me/proj/main.go"), "main.go"},
		{"the workspace root itself reads as here", root, "."},
		{"a trailing separator is still the root", root + sep, "."},
		{"a repeated separator is one separator", root + sep + sep + filepath.FromSlash("docs/plan.md"), filepath.FromSlash("docs/plan.md")},
		{"a path outside the workspace stays absolute", abs("/etc/passwd"), abs("/etc/passwd")},
		{"a path in another project stays absolute", abs("/home/me/other/main.go"), abs("/home/me/other/main.go")},
		{"an already-relative path is untouched", "docs/plan.md", "docs/plan.md"},
		{"a bare filename is untouched", "main.go", "main.go"},
		{"a sibling opening with the root's spelling stays whole", abs("/home/me/proj-old/main.go"), abs("/home/me/proj-old/main.go")},
		{"a longer path ending in the root's spelling stays whole", abs("/mnt/backup/home/me/proj/main.go"), abs("/mnt/backup/home/me/proj/main.go")},
		{"the root mid-sentence is shortened in place", "replaced text in " + abs("/home/me/proj/main.go"), "replaced text in main.go"},
		{"a quoted argument is shortened inside its quotes", `"path": "` + abs("/home/me/proj/docs/x.md") + `"`, `"path": "` + filepath.FromSlash("docs/x.md") + `"`},
		{"a command shortens each of its paths", "cp " + abs("/home/me/proj/a.go") + " " + abs("/home/me/proj/b.go"), "cp a.go b.go"},
		{"a command shortens only what is inside", "cp " + abs("/home/me/proj/a.go") + " " + abs("/tmp/b.go"), "cp a.go " + abs("/tmp/b.go")},
		{"prose with a slash is not a path", "3/4 of the way through, see also http://example.com/x", "3/4 of the way through, see also http://example.com/x"},
		{"an empty line stays empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ws.shorten(tc.in); got != tc.want {
				t.Errorf("shorten(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// A root that cannot be shortened against leaves every line exactly as it came. The zero value is
// the one every hand-built test view carries, so this is also what pins the rest of the package's
// expectations to the unshortened paint; a filesystem root is refused because it would make every
// absolute path on the machine "inside the workspace".
func TestWorkspaceRootWithoutARootShortensNothing(t *testing.T) {
	t.Parallel()

	const line = "/home/me/proj/docs/plan.md"
	for _, tc := range []struct {
		name string
		ws   workspaceRoot
	}{
		{"the zero value", workspaceRoot{}},
		{"an unwired workspace", newWorkspaceRoot("")},
		{"a relative workspace", newWorkspaceRoot("proj")},
		{"the filesystem root", newWorkspaceRoot("/")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.ws.shorten(line); got != line {
				t.Errorf("shorten(%q) = %q, want it untouched", line, got)
			}
		})
	}
}

// A workspace path is cleaned once, at construction, so a trailing separator or a `..` segment in
// the wiring shortens exactly as the canonical spelling does.
func TestWorkspaceRootIsCleanedOnce(t *testing.T) {
	t.Parallel()

	// testAbsPath cleans what it joins, so the uncleaned spellings are put after the host's
	// rooting prefix by hand: "" where a leading slash roots a path, the volume on Windows.
	volume := strings.TrimSuffix(testAbsPath(t, "/"), string(filepath.Separator))
	for _, spelling := range []string{"/home/me/proj", "/home/me/proj/", "/home/me/./proj", "/home/me/other/../proj"} {
		spelling = volume + filepath.FromSlash(spelling)
		if got := newWorkspaceRoot(spelling).shorten(testAbsPath(t, "/home/me/proj/main.go")); got != "main.go" {
			t.Errorf("workspace %q shortened to %q, want %q", spelling, got, "main.go")
		}
	}
}

// The footer's own respelling of the workspace is the `~` substitution and nothing else, and the
// row that makes it a rule rather than a string trim is the sibling: `/home/me-other/proj` merely
// OPENS with home's spelling, and abbreviating it would name a directory the session is not in.
// The degenerate inputs are pinned beside it because the footer's segment is dropped on "" and the
// home lookup is allowed to fail (newModel passes "" when it does).
func TestWorkdirDisplay(t *testing.T) {
	t.Parallel()

	const home = "/home/me"
	cases := []struct {
		name string
		path string
		home string
		want string
	}{
		{"a path under home is abbreviated", "/home/me/repos/apogee", home, "~/repos/apogee"},
		{"a child of home is abbreviated", "/home/me/proj", home, "~/proj"},
		{"home itself reads as the tilde alone", "/home/me", home, "~"},
		{"a trailing separator is still home", "/home/me/", home, "~"},
		{"a sibling opening with home's spelling stays whole", "/home/me-other/proj", home, "/home/me-other/proj"},
		{"a sibling of home stays whole", "/home/you/proj", home, "/home/you/proj"},
		{"a path outside home stays whole", "/srv/build/apogee", home, "/srv/build/apogee"},
		{"a path is cleaned on the way to the screen", "/home/me/repos/../proj/", home, "~/proj"},
		{"an unknown home leaves the path alone", "/home/me/proj", "", "/home/me/proj"},
		{"no workspace names nothing", "", home, ""},
		{"blank workspace names nothing", "   ", home, ""},
		{"a relative workspace is passed through cleaned", "./proj", home, "proj"},
		{"a root home abbreviates the whole machine", "/proj", "/", "~/proj"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// workdirDisplay cleans to the host separator, so a want is spelled in it too.
			want := filepath.FromSlash(tc.want)
			if got := workdirDisplay(tc.path, tc.home); got != want {
				t.Errorf("workdirDisplay(%q, %q) = %q, want %q", tc.path, tc.home, got, want)
			}
		})
	}
}

// The shortening reaches the two halves of a tool card that NAME a path: the target that leads the
// branch row, and the one-line summary of the outcome standing in that row's outcome slot. The
// call's own arguments are the oracle — what the model asked for is untouched, only its spelling on
// screen changes.
func TestToolCardPaintsWorkspaceRelativePaths(t *testing.T) {
	t.Parallel()

	root := testAbsPath(t, "/home/me/proj")
	ws := newWorkspaceRoot(root)
	docs := filepath.Join(root, "docs")
	call := domain.ToolCall{ID: "1", Tool: "terminal", Arguments: toolArgs(t, map[string]string{"command": "ls " + docs})}
	tv := presentToolCall(call, "", ws)
	if tv.Target != "ls docs" {
		t.Errorf("target = %q, want %q", tv.Target, "ls docs")
	}
	if got := toolArgValue(t, call.Arguments, "command"); !strings.Contains(got, docs) {
		t.Errorf("the call's own arguments were rewritten: %s", call.Arguments)
	}

	mainGo := filepath.Join(root, "main.go")
	summarised := presentToolCall(domain.ToolCall{ID: "2", Tool: "single_find_and_replace",
		Arguments: toolArgs(t, map[string]string{"path": mainGo})}, "", ws)
	summarised.enrichWithResult(domain.ToolResult{CallID: "2", Content: "replaced text in " + mainGo}, ws)
	if summarised.Target != "main.go" {
		t.Errorf("target = %q, want %q", summarised.Target, "main.go")
	}
	if summarised.Summary.Text != "replaced text in main.go" {
		t.Errorf("summary = %q, want %q", summarised.Summary.Text, "replaced text in main.go")
	}
}

// A block's BODY is text it QUOTES, not a path it names, so the shortening stops at it. The case
// that makes this a rule rather than a preference is the write a human is approving: a diff hunk
// and an edit's replacement string are verbatim file content, and an in-workspace absolute path
// inside that content is content too — displayed shortened, the block would show a spelling the
// file will not actually contain. The same block's target still shortens, because that IS a path
// the block names.
func TestToolCardBodyKeepsTheSpellingOfWhatItQuotes(t *testing.T) {
	t.Parallel()

	abs := func(slashPath string) string { return testAbsPath(t, slashPath) }
	ws := newWorkspaceRoot(abs("/home/me/proj"))
	devYAML, prodYAML := abs("/home/me/proj/config/dev.yaml"), abs("/home/me/proj/config/prod.yaml")
	plan, notes, hosts := abs("/home/me/proj/docs/plan.md"), abs("/home/me/proj/docs/notes.md"), abs("/etc/hosts")
	cases := []struct {
		name string
		call domain.ToolCall
		res  domain.ToolResult
		want []string // the body, line for line, every path in it spelled as the tool wrote it
	}{
		{
			name: "a diff hunk quoting a workspace path",
			call: domain.ToolCall{ID: "1", Tool: "view_diff", Arguments: toolArgs(t, map[string]string{"path": abs("/home/me/proj/main.go")})},
			res: domain.ToolResult{CallID: "1", Content: strings.Join([]string{
				`  cfg, err := load(`,
				`- 	"` + devYAML + `")`,
				`+ 	"` + prodYAML + `")`,
			}, "\n"), Summary: domain.DiffStat{Added: 1, Removed: 1}},
			want: []string{
				`1   cfg, err := load(`,
				`2 - 	"` + devYAML + `")`,
				`2 + 	"` + prodYAML + `")`,
			},
		},
		{
			name: "a command's output, which may itself be file content",
			call: domain.ToolCall{ID: "2", Tool: "terminal", Arguments: toolArgs(t, map[string]string{"command": "cat " + abs("/home/me/proj/paths.txt")})},
			res: domain.ToolResult{CallID: "2", Content: strings.Join([]string{
				plan,
				notes,
				hosts,
			}, "\n")},
			want: []string{plan, notes, hosts},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tv := presentToolCall(tc.call, "", ws)
			tv.enrichWithResult(tc.res, ws)

			body := detailTexts(tv.Details.all())
			if strings.Join(body, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("body = %q, want the paths in it verbatim: %q", body, tc.want)
			}
		})
	}

	// The target of the diff above is the one path that block names, and it shortens.
	diff := presentToolCall(cases[0].call, "", ws)
	if diff.Target != "main.go" {
		t.Errorf("target = %q, want %q — a named path still shortens beside a verbatim body", diff.Target, "main.go")
	}
}

// The SUMMARY slot is not always a phrase the block wrote. Output that came to exactly one line is
// PROMOTED into it — the line takes the outcome slot at the branch row's right edge instead of
// hanging beneath it — and promotion moves where the text sits, never whose text it is: `cat` on a
// one-line file puts that file's content in the slot, so an in-workspace absolute path in it must
// reach the screen with the spelling the file holds, exactly as it would one row lower in a body.
//
// The other rows are the contrast the rule needs: a sentence the tool reported about a path it
// acted on, and the typed stat the registry words for a run that printed nothing, are the block's
// words and still shorten. That is why the slot cannot be judged by its text — the mark travels with the line
// (branchSummary), set where the line was put there.
func TestToolCardSummaryQuotesPromotedOutputOnly(t *testing.T) {
	t.Parallel()

	abs := func(slashPath string) string { return testAbsPath(t, slashPath) }
	root := abs("/home/me/proj")
	ws := newWorkspaceRoot(root)
	cases := []struct {
		name        string
		call        domain.ToolCall
		res         domain.ToolResult
		wantTarget  string
		wantSummary string
	}{
		{
			name:        "a one-line output is quoted where it lands",
			call:        domain.ToolCall{ID: "1", Tool: "terminal", Arguments: toolArgs(t, map[string]string{"command": "cat " + abs("/home/me/proj/paths.txt")})},
			res:         domain.ToolResult{CallID: "1", Content: abs("/home/me/proj/docs/plan.md") + "\n"},
			wantTarget:  "cat paths.txt",
			wantSummary: abs("/home/me/proj/docs/plan.md"),
		},
		{
			name:        "a sentence the tool reported names its path and shortens",
			call:        domain.ToolCall{ID: "2", Tool: "single_find_and_replace", Arguments: toolArgs(t, map[string]string{"path": abs("/home/me/proj/main.go")})},
			res:         domain.ToolResult{CallID: "2", Content: "replaced text in " + abs("/home/me/proj/main.go")},
			wantTarget:  "main.go",
			wantSummary: "replaced text in main.go",
		},
		{
			name:        "the typed stat in the slot is the block's own words",
			call:        domain.ToolCall{ID: "3", Tool: "terminal", Arguments: toolArgs(t, map[string]string{"command": "touch " + abs("/home/me/proj/new.txt")})},
			res:         domain.ToolResult{CallID: "3", Content: "\n"},
			wantTarget:  "touch new.txt",
			wantSummary: "exit 0",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tv := presentToolCall(tc.call, "", ws)
			tv.enrichWithResult(tc.res, ws)

			if tv.Summary.Text != tc.wantSummary {
				t.Errorf("summary = %q, want %q", tv.Summary.Text, tc.wantSummary)
			}
			if tv.Target != tc.wantTarget {
				t.Errorf("target = %q, want %q — the path the block NAMES shortens either way", tv.Target, tc.wantTarget)
			}
			if !strings.Contains(string(tc.call.Arguments), jsonEscaped(t, root)) {
				t.Errorf("the call's own arguments were rewritten: %s", tc.call.Arguments)
			}
		})
	}
}

// ask_user shares firstLineDetail's SHAPE — one clipped line on the branch — but not its sense of
// whose words that line is: its result is the answer the human typed, quoted content the block must
// not respell. Someone who answers a question with an absolute path wrote that path, and a
// transcript that shortens it puts words in their mouth.
//
// The second row is the contrast that makes the split a fact about the SLOT rather than the text:
// a tool reporting a sentence that NAMES a path still shortens, through the very same extractor
// shape. Both answers here read exactly like a path, which is why neither can be judged by reading
// it (branchSummary).
func TestAskUserAnswerIsQuotedAndAPathReportStillShortens(t *testing.T) {
	t.Parallel()

	ws := newWorkspaceRoot(testAbsPath(t, "/home/me/proj"))
	plan := testAbsPath(t, "/home/me/proj/docs/plan.md")
	cases := []struct {
		name        string
		call        domain.ToolCall
		res         domain.ToolResult
		wantSummary string
	}{
		{
			name:        "the user's own answer keeps the spelling they typed",
			call:        domain.ToolCall{ID: "1", Tool: "ask_user", Arguments: []byte(`{"question":"Which file?"}`)},
			res:         domain.ToolResult{CallID: "1", Content: plan},
			wantSummary: plan,
		},
		{
			name:        "a tool's own sentence about a path still shortens",
			call:        domain.ToolCall{ID: "2", Tool: "single_find_and_replace", Arguments: toolArgs(t, map[string]string{"path": plan})},
			res:         domain.ToolResult{CallID: "2", Content: "replaced text in " + plan},
			wantSummary: "replaced text in " + filepath.FromSlash("docs/plan.md"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tv := presentToolCall(tc.call, "", ws)
			tv.enrichWithResult(tc.res, ws)

			if tv.Summary.Text != tc.wantSummary {
				t.Errorf("summary = %q, want %q", tv.Summary.Text, tc.wantSummary)
			}
		})
	}
}

// An unregistered tool's arguments are the model's request quoted verbatim — the approval surface's
// whole point — so the VALUES are shown exactly as they were sent, workspace paths included, even
// though the body labels them by name rather than printing the JSON envelope around them. What is
// equally untouched is the tool's own id: it is a name, not a path. The TARGET row is the other
// side of the line: it names the first string argument (unregisteredTarget), so it is shortened
// like every target while the same value in the body stays absolute.
func TestUnregisteredToolCardQuotesItsArgumentsVerbatim(t *testing.T) {
	t.Parallel()

	ws := newWorkspaceRoot(testAbsPath(t, "/home/me/proj"))
	plan, hosts := testAbsPath(t, "/home/me/proj/docs/plan.md"), testAbsPath(t, "/etc/hosts")
	// A struct, not a map: json.Marshal sorts a map's keys, and the target is the FIRST string
	// argument, so "path" must stay ahead of "other".
	args, err := json.Marshal(struct {
		Path  string `json:"path"`
		Other string `json:"other"`
	}{plan, hosts})
	if err != nil {
		t.Fatalf("marshal tool arguments: %v", err)
	}
	tv := presentToolCall(domain.ToolCall{ID: "1", Tool: "mcp_thing", Arguments: args}, "", ws)
	if tv.Label != "mcp_thing" || tv.Verb != "running mcp_thing" {
		t.Errorf("view = %+v; want the raw-name fallback", tv)
	}
	if want := filepath.FromSlash("docs/plan.md"); tv.Target != want {
		t.Errorf("target = %q, want the first string argument shortened to %q", tv.Target, want)
	}
	got := detailsText(tv)
	if !strings.Contains(got, "path:\n  "+plan) {
		t.Errorf("arguments body = %q; want the argument quoted exactly as it was sent", got)
	}
	if !strings.Contains(got, "other:\n  "+hosts) {
		t.Errorf("arguments body = %q; want the outside path left absolute", got)
	}
}

// The transcript resolves the root once and keeps it across a session reset: /clear opens a new
// conversation, not a new workspace.
func TestTranscriptShortensPathsAndKeepsItsRootAcrossReset(t *testing.T) {
	t.Parallel()

	var tr transcript
	tr.ws = newWorkspaceRoot(testAbsPath(t, "/home/me/proj"))
	tr.addToolCall(domain.ToolCall{ID: "1", Tool: "read_file",
		Arguments: toolArgs(t, map[string]string{"path": testAbsPath(t, "/home/me/proj/main.go")})}, "", "", runRef{})
	if got := tr.entries[0].tool.Target; got != "main.go" {
		t.Fatalf("target = %q, want %q", got, "main.go")
	}

	tr.reset()
	tr.addToolCall(domain.ToolCall{ID: "2", Tool: "read_file",
		Arguments: toolArgs(t, map[string]string{"path": testAbsPath(t, "/home/me/proj/docs/plan.md")})}, "", "", runRef{})
	want := filepath.FromSlash("docs/plan.md")
	if got := tr.entries[0].tool.Target; got != want {
		t.Errorf("after reset the target = %q, want %q — the root did not survive /clear", got, want)
	}
}

// toolArgs is a tool call's JSON arguments as a model sends them: each value encoded by
// json.Marshal, so a Windows path's backslashes arrive escaped rather than as invalid JSON.
func toolArgs(t *testing.T, args map[string]string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal tool arguments: %v", err)
	}
	return raw
}

// toolArgValue is the string value of key in a call's JSON arguments, decoded.
func toolArgValue(t *testing.T, raw json.RawMessage, key string) string {
	t.Helper()
	var args map[string]string
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatalf("decode tool arguments %s: %v", raw, err)
	}
	return args[key]
}

// jsonEscaped is s as it reads inside a JSON string, without the quotes around it.
func jsonEscaped(t *testing.T, s string) string {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal %q: %v", s, err)
	}
	return string(raw[1 : len(raw)-1])
}
