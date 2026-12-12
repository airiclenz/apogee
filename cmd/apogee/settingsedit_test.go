package main

// The `$EDITOR` round trip's root half (ADR 0037 decision 5): which command line the pane is handed
// on the way out, and which keys it is told changed on the way back.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/tui"
)

// The two stubs that make ApplyConfig resolve from the FILE alone: no flag was set on this
// invocation, and no variable is in the environment.
func noFlagChanged(string) bool   { return false }
func noEnvironment(string) string { return "" }

// The editor ladder has four rungs (ADR 0041 decision 2): the `editor` key, then $VISUAL, then
// $EDITOR, then the platform's own default opener. The key outranks the environment because it is
// the only rung set for apogee, a rung carrying flags is honoured as the command line it is rather
// than looked up as a program with a space in its name, and a blank or whitespace-only rung is no
// answer at all.
func TestEditorArgvFollowsTheLadder(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configured string
		env        map[string]string
		goos       string
		want       []string
	}{
		{name: "the config key outranks VISUAL", configured: "code -w",
			env: map[string]string{"VISUAL": "hx", "EDITOR": "vi"}, goos: "linux", want: []string{"code", "-w"}},
		{name: "VISUAL outranks EDITOR", env: map[string]string{"VISUAL": "hx", "EDITOR": "vi"}, goos: "linux", want: []string{"hx"}},
		{name: "EDITOR when VISUAL is unset", env: map[string]string{"EDITOR": "nvim"}, goos: "darwin", want: []string{"nvim"}},
		{name: "a command with flags", env: map[string]string{"EDITOR": "code -w"}, goos: "linux", want: []string{"code", "-w"}},
		{name: "an empty variable is no answer", env: map[string]string{"VISUAL": "   ", "EDITOR": "nano"}, goos: "linux", want: []string{"nano"}},
		{name: "a whitespace-only key is no answer either", configured: "  \t ",
			env: map[string]string{"EDITOR": "nano"}, goos: "linux", want: []string{"nano"}},
		{name: "the darwin opener", goos: "darwin", want: []string{"open"}},
		{name: "the linux opener", goos: "linux", want: []string{"xdg-open"}},
		{name: "the windows opener", goos: "windows", want: []string{"cmd", "/c", "start", ""}},
		{name: "an unknown platform is offered the freedesktop opener", goos: "plan9", want: []string{"xdg-open"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := editorArgv(tt.configured, func(k string) string { return tt.env[k] }, tt.goos)
			if !slices.Equal(got.argv, tt.want) {
				t.Errorf("editorArgv = %v, want %v", got.argv, tt.want)
			}
		})
	}
}

// How a resolved editor is started is a fact about the program (ADR 0041 decision 6): the nine
// terminal editors need the tty and are run in the foreground, and everything else — a GUI editor, a
// desktop opener stub, a program apogee has never heard of — is started detached, because a GUI
// editor held open by the pane blanks the session for as long as somebody is editing and an opener
// returns before the editor is even on screen.
func TestEditorArgvClassifiesTheSpawnMode(t *testing.T) {
	t.Parallel()
	for _, program := range []string{"vi", "vim", "nvim", "nano", "pico", "emacs", "micro", "hx", "kak"} {
		if got := editorArgv(program, noEnvironment, "linux"); got.spawn != spawnForeground {
			t.Errorf("%s resolved detached; a terminal editor drawn over a live alt-screen TUI is broken", program)
		}
	}
	// A terminal editor spelled as a path is still recognised by its name, exactly as the line jump is.
	if got := editorArgv(filepath.Join("/usr", "bin", "vim"), noEnvironment, "linux"); got.spawn != spawnForeground {
		t.Error("a path-spelled vim resolved detached; the classification asks for the program's NAME")
	}
	for _, program := range []string{"code -w", "open", "xdg-open", "some-editor-nobody-has-heard-of"} {
		if got := editorArgv(program, noEnvironment, "linux"); got.spawn != spawnDetached {
			t.Errorf("%s resolved foreground; only the nine terminal editors take the terminal", program)
		}
	}
	for _, goos := range []string{"darwin", "linux", "windows", "plan9"} {
		if got := editorArgv("", noEnvironment, goos); got.spawn != spawnDetached {
			t.Errorf("the %s opener resolved foreground; an opener is a launcher stub, not a terminal editor", goos)
		}
	}
}

// `+<line>` goes to the editors known to take it and to nothing else: an editor that does not know
// the argument takes it as a FILENAME and opens an empty buffer called "+37", which is worse than
// landing at the top of the file.
func TestExternalEditPassesTheLineJumpOnlyToEditorsThatTakeOne(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "mode: auto\nservers:\n  - name: local\n    endpoint: http://127.0.0.1:1111\n")

	// `servers:` is on the second line of that fixture, and it is the line the jump names.
	withVim := specFor(t, home, map[string]string{"EDITOR": "vim"}, "servers")
	if want := resolvedEditorArgv([]string{"vim", "+2", path}); !slices.Equal(withVim.Argv, want) {
		t.Errorf("argv = %v, want %v", withVim.Argv, want)
	}
	withCode := specFor(t, home, map[string]string{"EDITOR": "code -w"}, "servers")
	if want := resolvedEditorArgv([]string{"code", "-w", path}); !slices.Equal(withCode.Argv, want) {
		t.Errorf("argv = %v, want %v — an editor outside the allowlist is handed the file alone", withCode.Argv, want)
	}
	// A path-spelled editor is still recognised by its NAME, and a key the file does not set has no
	// active line to jump to (this fixture documents no commented example either).
	byPath := specFor(t, home, map[string]string{"EDITOR": filepath.Join(editorBinDir, "nvim")}, "mcp-servers")
	if want := []string{filepath.Join(editorBinDir, "nvim"), path}; !slices.Equal(byPath.Argv, want) {
		t.Errorf("argv = %v, want %v — no line to point at, so no jump", byPath.Argv, want)
	}
	// The OS opener is the rung nobody chose, and it is the one that must never see a `+<line>`: it
	// would hand the argument to the desktop as a second FILE to open.
	opener := specFor(t, home, nil, "servers")
	if want := resolvedEditorArgv([]string{"xdg-open", path}); !slices.Equal(opener.Argv, want) {
		t.Errorf("argv = %v, want %v — an opener takes the file alone", opener.Argv, want)
	}

	// The ladder's first rung follows the same rule as the rest: the jump goes with the program the
	// `editor` key names, and `servers:` sits one line lower in a file that sets it.
	keyed := t.TempDir()
	keyedPath := filepath.Join(keyed, "config.yaml")
	writeSettingsFixture(t, keyedPath, "editor: nvim\nmode: auto\nservers:\n"+
		"  - name: local\n    endpoint: http://127.0.0.1:1111\n")
	withKey := specFor(t, keyed, map[string]string{"EDITOR": "code"}, "servers")
	if want := resolvedEditorArgv([]string{"nvim", "+3", keyedPath}); !slices.Equal(withKey.Argv, want) {
		t.Errorf("argv = %v, want %v — the config key outranks $EDITOR, jump included", withKey.Argv, want)
	}
}

// specFor builds the seam over a temp home and asks it for one key's launch. The platform is pinned
// and every program is found: these are assertions about the command the pane is handed, not about
// which editors the machine running the test has installed.
func specFor(t *testing.T, home string, env map[string]string, key string) tui.EditorCommand {
	t.Helper()
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "",
		func(k string) string { return env[k] })
	e.goos = "linux"
	e.look = editorAlwaysFound
	launch, err := e.spec(key)
	if err != nil {
		t.Fatalf("spec(%s): %v", key, err)
	}
	return launch
}

// editorBinDir is the directory the tests' PATH lookup answers with: an absolute one on every OS
// (os.TempDir is, where a literal "/usr/bin" would not be on Windows), and outside any workspace a
// test builds, so the rows below exercise the ladder with nothing for the exec fence to refuse. It
// is the internal/present opener suite's idiom, for the same reason.
var editorBinDir = filepath.Join(os.TempDir(), "apogee-editor-bin")

// editorAlwaysFound is the lookup for the tests whose subject is the resolution rather than the
// machine: every program the ladder names exists, in editorBinDir. A program the ladder already
// spelled as a path is answered with itself, which is what exec.LookPath does with one.
func editorAlwaysFound(program string) (string, error) {
	if filepath.IsAbs(program) {
		return program, nil
	}
	return filepath.Join(editorBinDir, program), nil
}

// resolvedEditorArgv is a wanted command line with its program NAME rewritten to the absolute path
// editorAlwaysFound resolves it to. The tables keep naming the program — that name is the ladder's
// contract — while the assertion pins what the pane is now handed: an absolute argv[0], because a
// bare name would be resolved a second time, by apogee's inherited PATH, at the moment of launch.
func resolvedEditorArgv(argv []string) []string {
	resolved := append([]string(nil), argv...)
	resolved[0] = filepath.Join(editorBinDir, resolved[0])
	return resolved
}

// The return trip reports what the human CHANGED and nothing else: the baseline is taken when the
// editor is launched, so a key they left alone is silent however this session resolved it. Three
// kinds of key are never reported — the confinement pair, whose interlock stays single-homed in
// /confine (ADR 0012), and the two RECORDED picks, `server:` and `sub-agents-server:`, whose live
// move is a deliberate act at a picker (ADR 0037 decision 4, ADR 0045). The second of those has to
// be silent as well as deserving to be: `/sub-agents-server` writes it itself, so reporting it would
// hand the pane apogee's own write back as an external change nothing can apply.
func TestExternalEditReloadReportsTheKeysTheFileChanged(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "server: local\nsub-agents-server: local\nmode: ask-before\nservers:\n"+
		"  - name: local\n    endpoint: http://127.0.0.1:1111\n")

	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })
	e.look = editorAlwaysFound                   // the subject is the return trip, not this machine's editors
	if _, err := e.spec("servers"); err != nil { // the baseline the return trip diffs against
		t.Fatalf("spec: %v", err)
	}

	writeSettingsFixture(t, path, "server: other\nsub-agents-server: other\nmode: auto\nconfine-to-workspace: false\nservers:\n"+
		"  - name: local\n    endpoint: http://127.0.0.1:1111\n"+
		"  - name: other\n    endpoint: http://127.0.0.1:2222\n"+
		"system-prompt-text: |\n  hand written\n")

	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	applied := reload.Applied
	got := map[string]string{}
	for _, a := range applied {
		got[a.Path] = a.Value
	}
	want := map[string]string{"mode": "auto", "servers": "2 servers", "system-prompt-text": "hand written\n"}
	for path, value := range want {
		if got[path] != value {
			t.Errorf("reload reported %s = %q, want %q", path, got[path], value)
		}
	}
	for _, skipped := range []string{"server", "sub-agents-server", "confine-to-workspace", "unconfined-hosts"} {
		if v, ok := got[skipped]; ok {
			t.Errorf("reload reported %s = %q; that key is never applied from a re-read", skipped, v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("reload reported %v, want exactly %v", got, want)
	}

	// A second reload over an unchanged file reports nothing: the baseline moved with the first one.
	if again, err := e.changed(); err != nil || len(again.Applied) != 0 {
		t.Errorf("second reload = (%v, %v), want nothing changed", again.Applied, err)
	}
}

// A Project config edit that only proposes a rule moves no effective rule, yet the `allow` key is
// still reported: its summary and its lossless value count the offer read beside the options
// (config.Key.ReadOf, StructureOf), so the watched refresh re-installs what the `/settings`
// section lists. A swap of one proposed rule for another keeps the summary ("1 built-in, 1
// proposed" — the built-in rule is on by default, ADR 0115) and is caught by the lossless value alone.
func TestExternalEditReloadReportsAllowForAProposedOnlyAddition(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, before, after, value string
	}{
		{"addition", "workflow-retries: 6\n", "allow:\n  terminal:\n    - ls\n", "1 built-in, 1 proposed"},
		{"swap", "allow:\n  terminal:\n    - ls\n", "allow:\n  terminal:\n    - rm\n", "1 built-in, 1 proposed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home, root := t.TempDir(), t.TempDir()
			writeSettingsFixture(t, filepath.Join(home, "config.yaml"), "mode: ask-before\n")
			writeProjectConfig(t, root, tc.before)
			opts := config.Options{ConfigDir: home, Workspace: root, Files: config.FilesAt(home, root, root)}
			e := newExternalEdit(opts, config.ProjectOffer{}, root, noEnvironment)

			writeProjectConfig(t, root, tc.after)
			reload, err := e.changed()
			if err != nil {
				t.Fatalf("changed: %v", err)
			}
			i := slices.IndexFunc(reload.Applied, func(a tui.AppliedSetting) bool { return a.Path == settingKeyAllow })
			if i < 0 {
				t.Fatalf("reload reported %+v; want %s — the proposed rules moved", reload.Applied, settingKeyAllow)
			}
			if got := reload.Applied[i].Value; got != tc.value {
				t.Errorf("reload reported %s = %q, want %q", settingKeyAllow, got, tc.value)
			}
		})
	}
}

// A text key is reported as the PROSE itself, not as the summary its row shows — the value an
// in-pane commit of the same key would have carried, so the pane journals and applies one spelling.
func TestExternalEditReloadCarriesProseForATextKey(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "system-prompt-text: one\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })
	writeSettingsFixture(t, path, "system-prompt-text: |\n  first line\n  second line\n")

	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	applied := reload.Applied
	if len(applied) != 1 || applied[0].Path != "system-prompt-text" {
		t.Fatalf("reload = %+v, want the one prompt key", applied)
	}
	if want := "first line\nsecond line\n"; applied[0].Value != want {
		t.Errorf("value = %q, want the prose %q", applied[0].Value, want)
	}
}

// A key deleted from the file is reported as the reset it amounts to, carrying the default its row
// reads — and for `ui.side-panel.width` the re-read resolves the unset width, not a stated default,
// so the pane lands the width nobody chose. A key the file still states is no reset.
func TestExternalEditReloadReportsADeletedSidePanelWidthAsAReset(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "mode: ask-before\nui:\n  side-panel:\n    width: 48\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })
	writeSettingsFixture(t, path, "mode: auto\n")

	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	got := map[string]tui.AppliedSetting{}
	for _, a := range reload.Applied {
		got[a.Path] = a
	}
	want := tui.AppliedSetting{Path: domain.UIKeySidePanelWidth, Value: strconv.Itoa(domain.DefaultSidePanelWidth), Reset: true}
	if got[domain.UIKeySidePanelWidth] != want {
		t.Errorf("reload reported %+v for the deleted width, want %+v", got[domain.UIKeySidePanelWidth], want)
	}
	if a := got["mode"]; a.Value != "auto" || a.Reset {
		t.Errorf("reload reported %+v for mode, want auto and no reset: the file still states it", a)
	}
	if width := e.baseline.opts.UI.SidePanelWidth; width.IsStated() {
		t.Errorf("the re-read resolved ui.side-panel.width %+v, want the unset width", width)
	}
}

// A `ui.side-panel.width` whose row reads the same on both sides is still a change when the re-read
// moved it between the unset width and a stated one: a deleted `width: 44` reads "44" before and
// after, as the default the unset width is drawn at, and a newly stated `width: 44` over an unset one
// reads "44" too. The layout clamps the two differently (set to the transcript minimum, unset to the
// show mode's gate floor), so the reload reports the key — a reset when the line went, a set width
// when it came — and no other key.
func TestExternalEditReloadReportsASidePanelWidthWhoseRowDidNotMove(t *testing.T) {
	t.Parallel()
	stated := "mode: ask-before\nui:\n  side-panel:\n    width: " + strconv.Itoa(domain.DefaultSidePanelWidth) + "\n"
	unstated := "mode: ask-before\n"
	value := strconv.Itoa(domain.DefaultSidePanelWidth)
	for _, tc := range []struct {
		name          string
		before, after string
		want          tui.AppliedSetting
		resolved      domain.SidePanelWidth
	}{
		{"the stated default deleted", stated, unstated,
			tui.AppliedSetting{Path: domain.UIKeySidePanelWidth, Value: value, Reset: true}, domain.SidePanelWidth{}},
		{"the default stated over the unset width", unstated, stated,
			tui.AppliedSetting{Path: domain.UIKeySidePanelWidth, Value: value},
			domain.StatedSidePanelWidth(domain.DefaultSidePanelWidth)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := filepath.Join(home, "config.yaml")
			writeSettingsFixture(t, path, tc.before)
			e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })
			writeSettingsFixture(t, path, tc.after)

			reload, err := e.changed()
			if err != nil {
				t.Fatalf("changed: %v", err)
			}
			if want := []tui.AppliedSetting{tc.want}; !slices.Equal(reload.Applied, want) {
				t.Errorf("reload reported %+v, want exactly %+v", reload.Applied, want)
			}
			if width := e.baseline.opts.UI.SidePanelWidth; width != tc.resolved {
				t.Errorf("the re-read resolved ui.side-panel.width %+v, want %+v", width, tc.resolved)
			}
		})
	}
}

// A structured block whose SUMMARY did not move is still a change. Repointing the single
// `mcp-servers:` entry at another machine leaves the row reading "1 server" character for character,
// and a diff over row summaries alone reports nothing — so nothing reconnects and the edit waits for
// a relaunch, which is the deferral ADR 0037 abolishes.
func TestExternalEditReloadReportsAnMCPServerRepointedUnderTheSameSummary(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "mcp-servers:\n  - name: files\n    transport: streamable-http\n"+
		"    endpoint: http://127.0.0.1:7331/mcp\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })

	writeSettingsFixture(t, path, "mcp-servers:\n  - name: files\n    transport: streamable-http\n"+
		"    endpoint: http://192.0.2.1:7331/mcp\n")
	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	applied := reload.Applied
	if len(applied) != 1 || applied[0].Path != "mcp-servers" {
		t.Fatalf("reload = %+v, want the repointed mcp-servers block", applied)
	}
	if applied[0].Value != "1 server" {
		t.Errorf("value = %q, want the row's own summary %q", applied[0].Value, "1 server")
	}

	// The baseline moved with it, so the same file re-read reports nothing.
	if again, err := e.changed(); err != nil || len(again.Applied) != 0 {
		t.Errorf("second reload = (%v, %v), want nothing changed", again.Applied, err)
	}
}

// The same blind spot on the other proved key: the one entry of a `model-profiles:` map keeps its
// pattern — so its row keeps reading "1 model profile" — while the delimiters the stripper actually
// matches on are replaced. Nothing about the summary can say so.
func TestExternalEditReloadReportsThinkingDelimitersUnderTheSameSummary(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	profile := func(start, end string) string {
		return "model-profiles:\n  minimax-m3:\n    tool-call-format: markdown-fenced\n    thinking:\n" +
			"      style: delimited\n      start: \"" + start + "\"\n      end: \"" + end + "\"\n"
	}
	writeSettingsFixture(t, path, profile("<think>", "</think>"))
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })

	writeSettingsFixture(t, path, profile("<|channel|>", "<|message|>"))
	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	applied := reload.Applied
	if len(applied) != 1 || applied[0].Path != "model-profiles" {
		t.Fatalf("reload = %+v, want the re-delimited model-profiles entry", applied)
	}
	if want := "1 model profile"; applied[0].Value != want {
		t.Errorf("value = %q, want the row's own summary %q", applied[0].Value, want)
	}
}

// A file the startup resolution refuses is refused HERE, with nothing reported: the human's own text
// is left exactly as they wrote it and the pane puts the reason on the row they launched from. The
// baseline stands, so fixing the file and coming back reports the fix against what was there before.
func TestExternalEditReloadRefusesAConfigItCannotResolve(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "mode: ask-before\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })

	writeSettingsFixture(t, path, "mode: [this is not a mode]\n")
	refused, err := e.changed()
	if err == nil {
		t.Fatalf("changed over a malformed config = %+v, want the refusal", refused.Applied)
	}
	if len(refused.Applied) != 0 {
		t.Errorf("a refused reload reported %+v; nothing may be applied from a file that did not resolve", refused.Applied)
	}

	writeSettingsFixture(t, path, "mode: auto\n")
	fixed, err := e.changed()
	if err != nil {
		t.Fatalf("changed after the fix: %v", err)
	}
	if got := fixed.Applied; len(got) != 1 || got[0].Path != "mode" || got[0].Value != "auto" {
		t.Errorf("reload after the fix = %+v, want the mode change against the surviving baseline", fixed)
	}
}

// The live re-read never migrates: a file saved mid-session in a retired shape is refused with
// config.ErrRetiredShape, its bytes are left exactly as the human wrote them, and no backup is
// written — the fold is the startup pass's alone.
func TestExternalEditReloadRefusesARetiredShapeWithoutRewriting(t *testing.T) {
	t.Parallel()
	const servers = "servers:\n  - name: box\n    endpoint: http://box:1111\n\nserver: box\n"
	tests := []struct {
		name  string
		saved string
	}{
		{"a hooks: block", servers + "\nhooks:\n" +
			"  - name: notify\n" +
			"    events: [turn-finished]\n" +
			"    command: [\"notify-send\", \"done\"]\n"},
		{"a top-level endpoint:", "endpoint: http://box:1111\nmode: plan\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := filepath.Join(home, "config.yaml")
			writeSettingsFixture(t, path, servers)
			e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })

			writeSettingsFixture(t, path, tt.saved)
			reload, err := e.changed()
			if !errors.Is(err, config.ErrRetiredShape) {
				t.Fatalf("changed over %s = (%+v, %v), want config.ErrRetiredShape", tt.name, reload.Applied, err)
			}
			got, rerr := os.ReadFile(path)
			if rerr != nil {
				t.Fatalf("read config back: %v", rerr)
			}
			if string(got) != tt.saved {
				t.Errorf("the live re-read rewrote the config:\n got: %q\nwant: %q", got, tt.saved)
			}
			backups, gerr := filepath.Glob(filepath.Join(home, "config.yaml.bak-*"))
			if gerr != nil {
				t.Fatalf("glob backups: %v", gerr)
			}
			if len(backups) != 0 {
				t.Errorf("the live re-read wrote a backup %v; a session never migrates its config", backups)
			}
		})
	}
}

// pinnedRootFixture builds a repository whose Project config sets a project-param key and a
// subfolder workspace below it, answering the global config home, the repository root and the
// workspace. The `.git` entry is what lets the walk count an `.apogee/` above the workspace at all.
func pinnedRootFixture(t *testing.T) (home, root, workspace string) {
	t.Helper()
	home, root = t.TempDir(), t.TempDir()
	workspace = filepath.Join(root, "sub")
	for _, dir := range []string{filepath.Join(root, ".git"), filepath.Join(root, ".apogee"), workspace} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	writeSettingsFixture(t, filepath.Join(home, "config.yaml"), "workflow-retries: 2\n")
	writeSettingsFixture(t, filepath.Join(root, ".apogee", "config.yaml"), "workflow-retries: 6\n")
	return home, root, workspace
}

// A `.apogee/` that appears in a subfolder workspace mid-session would make a fresh walk stop there
// and take the empty folder's no-layer answer, so the re-read would report the project's key as
// changed back to the global value. The re-read resolves against the Project root the session pinned
// at boot instead: nothing changed, and the row still reads the project's value as the project's.
func TestExternalEditReloadKeepsThePinnedProjectRoot(t *testing.T) {
	t.Parallel()
	home, root, workspace := pinnedRootFixture(t)
	opts := config.Options{ConfigDir: home, Workspace: workspace, Files: config.FilesAt(home, workspace, root)}
	e := newExternalEdit(opts, config.ProjectOffer{}, workspace, func(string) string { return "" })

	if err := os.Mkdir(filepath.Join(workspace, ".apogee"), 0o700); err != nil {
		t.Fatalf("create the workspace's .apogee: %v", err)
	}
	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	if len(reload.Applied) != 0 {
		t.Errorf("reload reported %+v; the session's Project root did not move", reload.Applied)
	}
	i := slices.IndexFunc(e.baseline.rows, func(r tui.SettingRow) bool { return r.Path == "workflow-retries" })
	if i < 0 {
		t.Fatal("the projection carries no workflow-retries row")
	}
	if row := e.baseline.rows[i]; row.Value != "6" || row.Source != tui.SettingFromProject {
		t.Errorf("workflow-retries row = %q from %v; want the project's 6, marked project", row.Value, row.Source)
	}
}

// The composition root pins the root it resolved at boot onto the re-read, so the TUI's own reload
// keeps the layer when a `.apogee/` appears in the subfolder workspace.
func TestRunRootPinsTheReReadToTheBootProjectRoot(t *testing.T) {
	t.Parallel()
	rec := &recordingLauncher{}
	home, _, workspace := pinnedRootFixture(t)
	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "fake",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:         "ask-before",
		Workspace:    workspace,
		ConfigDir:    home,
	}
	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}
	if rec.opts.Config == nil {
		t.Fatal("the composition root left the config host unwired")
	}

	if err := os.Mkdir(filepath.Join(workspace, ".apogee"), 0o700); err != nil {
		t.Fatalf("create the workspace's .apogee: %v", err)
	}
	reload, err := rec.opts.Config.ReloadConfig()
	if err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if len(reload.Applied) != 0 {
		t.Errorf("ReloadConfig reported %+v; the session's Project root did not move", reload.Applied)
	}
}

// A config that resolves but names no startup server is NOT a failure: it is the pre-bound start
// ADR 0036 answers with a picker, and it is exactly the state a config is in halfway through having
// its first `servers:` entry added by hand.
func TestExternalEditReloadAcceptsAConfigWithNoStartupServer(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "mode: ask-before\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })

	writeSettingsFixture(t, path, "mode: ask-before\nauto-compact: false\n")
	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	applied := reload.Applied
	if len(applied) != 1 || applied[0].Path != "auto-compact" || applied[0].Value != "false" {
		t.Errorf("reload = %+v, want the one changed key", applied)
	}
}

// The `servers:` list reaches no engine seam: the picker, the switch and the choice recording all
// resolve names against the holder, so installing the re-read list IS the apply — and the popup
// provider, which projects that same list, offers the new entry the moment it lands.
func TestApplySettingServersInstallsTheReReadList(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	launchOpts := config.Options{Servers: []config.ServerEntry{{Name: "local", Endpoint: "http://127.0.0.1:1111"}}}
	live := newLiveSettings(launchOpts, config.ProjectOffer{})
	applier := fakeApplier(t)
	applier.live = live
	applier.configPath = path
	apply := applySettingFor(applier)

	writeSettingsFixture(t, path, "servers:\n"+
		"  - name: local\n    endpoint: http://127.0.0.1:1111\n"+
		"  - name: box\n    endpoint: http://192.0.2.1:1111\n")
	if _, err := apply("servers", "2 servers"); err != nil {
		t.Fatalf("apply servers: %v", err)
	}
	names := []string{}
	for _, c := range live.choices(launchOpts) {
		names = append(names, c.Name)
	}
	if want := []string{"local", "box"}; !slices.Equal(names, want) {
		t.Errorf("switchable servers = %v, want %v", names, want)
	}

	// Validate-then-commit: a list startup would refuse never displaces one that works.
	writeSettingsFixture(t, path, "servers:\n  - endpoint: http://127.0.0.1:1111\n")
	if _, err := apply("servers", "1 server"); err == nil {
		t.Fatal("apply of a nameless server entry: want the refusal, got none")
	}
	if got := len(live.serverList()); got != 2 {
		t.Errorf("server list holds %d entries, want the last good 2", got)
	}
}

// The composition root wires both halves of the round trip, and the spec it hands back names the
// config file this session resolved.
func TestRunRootWiresTheExternalEditSeams(t *testing.T) {
	t.Parallel()
	rec := &recordingLauncher{}
	home := t.TempDir()
	// The composition root looks the resolved editor up for real, so the config names one that exists
	// on every machine this suite runs on: the test binary itself.
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	writeSettingsFixture(t, filepath.Join(home, "config.yaml"), "editor: "+self+"\nmode: ask-before\n")
	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "fake",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:         "ask-before",
		Workspace:    t.TempDir(),
		ConfigDir:    home,
	}
	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}
	if rec.opts.Config == nil {
		t.Fatal("the composition root left the config host unwired")
	}
	launch, err := rec.opts.Config.ExternalEditSpec("servers")
	if err != nil {
		t.Fatalf("ExternalEditSpec: %v", err)
	}
	if want := filepath.Join(home, "config.yaml"); launch.Argv[len(launch.Argv)-1] != want {
		t.Errorf("argv ends with %q, want the session's config %q", launch.Argv[len(launch.Argv)-1], want)
	}
	// Nothing has touched the file since the spec read it, so the return trip over it reports nothing.
	reload, err := rec.opts.Config.ReloadConfig()
	if err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if len(reload.Applied) != 0 {
		t.Errorf("ReloadConfig over an untouched config reported %+v, want nothing", reload.Applied)
	}
}

// A key the schema does not spell changes nothing, and that is exactly why the re-read has to say
// so: the loader's notice rides back beside the applied keys, in the very sentence start-up would
// have printed for the same file (apogee-ibd). It is diffed against the baseline like the keys are —
// the notice is reported at the save that introduced the key, and a re-read that finds the same key
// still there says nothing more, since apogee's own writes would otherwise narrate the typo on every
// pane commit the watcher sees.
func TestExternalEditReloadCarriesTheLoaderNotices(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "mode: ask-before\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })

	writeSettingsFixture(t, path, "mode: ask-before\nbogus-key: 1\n")
	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	want := []string{fmt.Sprintf("apogee: config %s: unknown key %q at line %d is ignored", path, "bogus-key", 2)}
	if !slices.Equal(reload.Notices, want) {
		t.Errorf("notices = %q, want %q — the loader's own sentence, verbatim", reload.Notices, want)
	}
	if len(reload.Applied) != 0 {
		t.Errorf("an unknown key applied %+v; it reaches no row", reload.Applied)
	}

	// The key is still there, and the baseline now knows it: the same sentence is not news twice.
	writeSettingsFixture(t, path, "mode: ask-before\nbogus-key: 1\nauto-compact: false\n")
	again, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	if len(again.Notices) != 0 {
		t.Errorf("a re-read over the same unknown key reported %q again; it was said at the save that added it", again.Notices)
	}
	if len(again.Applied) != 1 || again.Applied[0].Path != "auto-compact" {
		t.Errorf("reload = %+v, want the one changed key beside the silent notice", again.Applied)
	}
}

// The value a reload carries for a plain row is the row's own displayed value, so what the pane
// journals reads exactly as the row would have read had the run started with it.
func TestAppliedValuePrefersProseOverASummary(t *testing.T) {
	t.Parallel()
	if got := appliedValue(tui.SettingRow{Value: "8 lines", Text: "the prose"}); got != "the prose" {
		t.Errorf("appliedValue = %q, want the prose a text row carries beside its summary", got)
	}
	if got := appliedValue(tui.SettingRow{Value: "3 servers"}); got != "3 servers" {
		t.Errorf("appliedValue = %q, want the row's own value", got)
	}
}

// settingKeyLine points at the ACTIVE line a key is set on, else the commented example the seeded
// template documents it with — which is where a human goes to set a key their file does not carry.
func TestSettingKeyLineFallsBackToTheCommentedExample(t *testing.T) {
	t.Parallel()
	data := []byte(strings.Join([]string{
		"# mcp-servers:",
		"#   - name: files",
		"mode: auto",
		"",
	}, "\n"))
	if got := settingKeyLine(data, "mode"); got != 3 {
		t.Errorf("active key line = %d, want 3", got)
	}
	if got := settingKeyLine(data, "mcp-servers"); got != 1 {
		t.Errorf("commented example line = %d, want 1", got)
	}
	if got := settingKeyLine(data, "not-a-key"); got != 0 {
		t.Errorf("unknown key line = %d, want 0", got)
	}
}

// A key two blocks deep is found on its own nested line — `rows:` in `footer:` in `ui:`, not the
// `ui:` or `footer:` line above it — and a file that does not set it answers 0 rather than a line of
// some other key that merely shares a block with it.
func TestSettingKeyLineFindsANestedBlockKey(t *testing.T) {
	t.Parallel()
	data := []byte(strings.Join([]string{
		"mode: auto",
		"ui:",
		"  spinner: snake",
		"  footer:",
		"    rows: [[host, model, effort, mode], [workdir, git, spend]]",
		"",
	}, "\n"))
	unset := []byte("ui:\n  spinner: snake\n  footer:\n")

	got, gotUnset := settingKeyLine(data, "ui.footer.rows"), settingKeyLine(unset, "ui.footer.rows")

	if got != 5 {
		t.Errorf("nested key line = %d, want 5", got)
	}
	if gotUnset != 0 {
		t.Errorf("unset nested key line = %d, want 0", gotUnset)
	}
}

// The `reactions:` block is a list of blocks no row can spell, so the pane will not write it: ⏎ on
// that row hands the human the file itself, opened on the key's own line (ADR 0076 A3 — the
// external-edit machinery the `mcp-servers:` block already uses). This is that affordance stated
// from both ends: the row advertises the editor, and the jump lands on the block.
func TestReactionsRowOpensTheEditorOnTheKey(t *testing.T) {
	t.Parallel()
	key, ok := config.LookupKey("reactions")
	if !ok {
		t.Fatal("the registry has no `reactions` row; the pane could not offer the block at all")
	}
	if key.Editable {
		t.Error("the `reactions` row claims to be writable in the pane; a list of blocks is not a value a row can spell")
	}
	if !externallyEdited(key) {
		t.Error("the `reactions` row offers no editor; a read-only key the pane cannot open is a key nobody can set")
	}
	if got := editPointer(key); got != pointerExternalEdit {
		t.Errorf("editPointer = %q, want %q", got, pointerExternalEdit)
	}
	data := []byte(strings.Join([]string{
		"mode: auto",
		"reactions:",
		"  - id: notify",
		"    on: [turn-finished]",
		"    run: [notify-send, done]",
		"",
	}, "\n"))
	if got := settingKeyLine(data, "reactions"); got != 2 {
		t.Errorf("settingKeyLine = %d, want 2 — the line the `reactions:` block itself sits on", got)
	}
}

// A malformed document still opens — at the top, with no jump. "Your config is malformed" is a
// reason to hand somebody the file, not to keep it from them.
func TestSettingKeyLineIsSilentAboutADocumentItCannotParse(t *testing.T) {
	t.Parallel()
	if got := settingKeyLine([]byte("mode: [unterminated\n"), "mode"); got != 0 {
		t.Errorf("line = %d, want 0 for a document the parse refuses", got)
	}
}

// The baseline seeded at construction is the FILE's own view, so a key an environment variable
// outranks this run is not reported as changed the first time the pane opens an editor.
func TestExternalEditBaselineIsTheFileNotTheResolution(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeSettingsFixture(t, filepath.Join(home, "config.yaml"), "mode: plan\n")
	// The session resolved `auto` (an APOGEE_MODE override would do this); the file still says plan.
	e := newExternalEdit(config.Options{ConfigDir: home, Mode: "auto"}, config.ProjectOffer{}, "",
		func(string) string { return "" })

	reload, err := e.changed()
	if err != nil {
		t.Fatalf("changed: %v", err)
	}
	applied := reload.Applied
	if len(applied) != 0 {
		t.Errorf("reload reported %+v over an unedited file; the baseline must be the file's own view", applied)
	}
}

// The `editor` key is read from the FILE at every launch, not from the session's startup snapshot:
// a key set on its row a minute ago — or by another window — opens the next edit, not the next run.
func TestExternalEditSpecReadsTheEditorTheFileNamesNow(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "mode: auto\n")
	// The startup snapshot names an editor the file no longer does; it must not be consulted.
	e := newExternalEdit(config.Options{ConfigDir: home, Editor: "stale-editor"}, config.ProjectOffer{}, "",
		func(string) string { return "" })
	e.goos = "linux"
	e.look = editorAlwaysFound

	launch, err := e.spec("mode")
	if err != nil {
		t.Fatalf("spec: %v", err)
	}
	if want := resolvedEditorArgv([]string{"xdg-open", path}); !slices.Equal(launch.Argv, want) {
		t.Errorf("argv = %v, want %v — the file sets no editor, and the startup snapshot is not the file", launch.Argv, want)
	}

	writeSettingsFixture(t, path, "editor: micro\nmode: auto\n")
	launch, err = e.spec("mode")
	if err != nil {
		t.Fatalf("spec after the key was set: %v", err)
	}
	if want := resolvedEditorArgv([]string{"micro", "+2", path}); !slices.Equal(launch.Argv, want) {
		t.Errorf("argv = %v, want %v — an editor set in this session opens the next edit", launch.Argv, want)
	}
}

// The spawn mode crosses the seam with the argv (ADR 0041 decision 6): the renderer is told whether
// this program takes the terminal, because which editors need a tty is a fact about the programs and
// the thin renderer holds no table of them. The argv is the same either way — the classification
// changes how it is STARTED, not what is run.
func TestExternalEditSpecCarriesTheSpawnModeAcrossTheSeam(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")

	writeSettingsFixture(t, path, "editor: vim\nmode: auto\n")
	foreground := specFor(t, home, nil, "mode")
	if want := resolvedEditorArgv([]string{"vim", "+2", path}); !slices.Equal(foreground.Argv, want) {
		t.Errorf("argv = %v, want %v", foreground.Argv, want)
	}
	if foreground.Detached {
		t.Error("a terminal editor crossed the seam detached; the pane has to suspend for it")
	}

	// Nothing set: the ladder ends at the platform's opener, which returns before the editor is on
	// screen and must never hold the pane.
	opener := t.TempDir()
	openerPath := filepath.Join(opener, "config.yaml")
	writeSettingsFixture(t, openerPath, "mode: auto\n")
	detached := specFor(t, opener, nil, "mode")
	if want := resolvedEditorArgv([]string{"xdg-open", openerPath}); !slices.Equal(detached.Argv, want) {
		t.Errorf("argv = %v, want %v", detached.Argv, want)
	}
	if !detached.Detached {
		t.Error("the OS opener crossed the seam foreground; the pane would blank on a stub that returns at once")
	}
}

// A program this machine cannot run is refused before the pane suspends into it, and the refusal
// names all three ways to set an editor (ADR 0041 decision 4): with nothing set the ladder ends at an
// opener the user never chose, and "executable file not found in $PATH" names that program at them.
func TestExternalEditSpecRefusesAnEditorThisMachineCannotRun(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeSettingsFixture(t, filepath.Join(home, "config.yaml"), "mode: auto\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })
	e.goos = "linux"
	e.look = func(string) (string, error) { return "", errors.New("executable file not found in $PATH") }

	launch, err := e.spec("mode")
	if err == nil {
		t.Fatalf("spec over an editor nobody can run = %+v, want the refusal", launch)
	}
	for _, want := range []string{"xdg-open", "editor", "$VISUAL", "$EDITOR"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not name %s; all three ways to set an editor belong in it", err, want)
		}
	}
}

// The pane suspends into the path the lookup RESOLVED, not the name the ladder spelled: a bare
// argv[0] would be looked up a second time — by apogee's inherited PATH, at the moment of launch —
// and the program that ran need not be the one this resolution judged.
func TestExternalEditSpecCarriesTheResolvedEditorPath(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "editor: vim\nmode: auto\n")
	installed := filepath.Join(os.TempDir(), "apogee-editor-opt", "vim")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, "", func(string) string { return "" })
	e.goos = "linux"
	e.look = func(string) (string, error) { return installed, nil }

	launch, err := e.spec("mode")
	if err != nil {
		t.Fatalf("spec: %v", err)
	}

	if want := []string{installed, "+2", path}; !slices.Equal(launch.Argv, want) {
		t.Errorf("argv = %v, want %v — the resolved path is what the pane launches, and the jump still\n"+
			"follows the editor's NAME out of it", launch.Argv, want)
	}
}

// An editor that resolves inside the workspace is refused: the model may write those bytes, and the
// pane would then execute them outside any box. The refusal is its OWN sentence — it names the
// resolved path and wraps the exec fence — because "cannot run editor" would send the operator after
// a missing install instead of after the PATH entry pointing into their workspace.
func TestExternalEditSpecRefusesAnEditorInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeSettingsFixture(t, filepath.Join(home, "config.yaml"), "editor: vim\nmode: auto\n")
	workspace := t.TempDir()
	planted := filepath.Join(workspace, "bin", "vim")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, workspace,
		func(string) string { return "" })
	e.goos = "linux"
	e.look = func(string) (string, error) { return planted, nil }

	launch, err := e.spec("mode")

	if err == nil {
		t.Fatalf("spec over an editor inside the workspace = %+v, want the fence's refusal", launch)
	}
	if !errors.Is(err, security.ErrExecFromWritablePath) {
		t.Errorf("refusal %q does not wrap security.ErrExecFromWritablePath", err)
	}
	if resolved := security.EvalRealPath(planted); !strings.Contains(err.Error(), resolved) {
		t.Errorf("refusal %q does not name the resolved program %q — the operator has a PATH entry to fix",
			err, resolved)
	}
}

// An editor found only through a RELATIVE PATH entry is refused with the fence's own sentence, not
// the install hint. Go spells that entry as the relative path paired with exec.ErrDot, and the pane
// would resolve it against a working directory that is the workspace itself — so the operator has a
// PATH entry to fix, not a missing install to go looking for.
func TestExternalEditSpecRefusesAnEditorOnARelativePathEntry(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeSettingsFixture(t, filepath.Join(home, "config.yaml"), "editor: vim\nmode: auto\n")
	e := newExternalEdit(config.Options{ConfigDir: home}, config.ProjectOffer{}, t.TempDir(),
		func(string) string { return "" })
	e.goos = "linux"
	e.look = func(string) (string, error) { return "bin/vim", exec.ErrDot }

	launch, err := e.spec("mode")

	if err == nil {
		t.Fatalf("spec over an editor on a relative PATH entry = %+v, want the fence's refusal", launch)
	}
	if !errors.Is(err, security.ErrExecFromWritablePath) {
		t.Errorf("refusal %q does not wrap security.ErrExecFromWritablePath", err)
	}
	if !strings.Contains(err.Error(), "refusing to run editor") {
		t.Errorf("refusal %q is not the fence's own sentence", err)
	}
	if strings.Contains(err.Error(), "cannot run editor") {
		t.Errorf("refusal %q carries the install hint; a relative PATH entry is a refusal, not an absent program", err)
	}
}

// A build with no config path to open refuses rather than launching an editor on a promise it
// cannot keep — the same refusal every write in this package makes for the same reason.
func TestExternalEditSpecRefusesWhenThereIsNoConfigPath(t *testing.T) {
	t.Parallel()
	e := &externalEdit{getenv: func(string) string { return "" }, goos: "linux"}
	if launch, err := e.spec("servers"); err == nil {
		t.Errorf("spec with no config path = %+v, want the refusal", launch)
	}
}
