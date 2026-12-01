package main

// The announced-paths floor: in Auto, every path apogee ANNOUNCES to the model must be usable by
// every tool, with nobody asked.
//
// Two independently correct changes shipped in v0.18.2 broke exactly that and each passed its own
// item's tests — a skill header naming a folder the read tools then refused, an orientation line
// naming a scratch dir the dangerous-action guard then prompted on. What neither could fail was a
// test that reads the announcement off the wire and hands it straight back: the fixtures here
// script the model to use the path it was told, verbatim, over the host shapes the announcement
// actually meets (a dotfiles-symlinked home, a symlinked workspace), and assert that no approval
// pane was raised on the way.
//
// This file owns the suite's shared fixtures — the symlinked-home builder, symlinkTo, and the
// in-process pane counter that stands in for paneTrace, which reads a pty run's trace file and so
// has nothing to answer with under the in-process driver.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tuitest"
	"github.com/airiclenz/apogee/internal/undo"
)

// announcedMarker is the line the fixture skill's bundled file carries: what a read of that file
// through the announced path has to come back with, and what the grep goes looking for. It is
// distinctive enough that finding it in a tool result cannot be an accident.
const announcedMarker = "APOGEE-ANNOUNCED-MARKER-8f21"

// announcedSkillPrompt invokes the fixture skill the way a human does — the inline `/<skill-id>`
// token documented in docs/manual/commands.md — rather than by pre-injecting a header into the
// script. The `files:` path the stub captures is therefore the one the shipped code rendered.
const announcedSkillPrompt = "/announced Please exercise every read tool on your own bundled files."

// symlinkedHome is the host shape the owner's devbox actually has: an apogee home reached through a
// dotfiles symlink, whose skill library is itself a symlink into a repo somewhere else again.
type symlinkedHome struct {
	home string // the SYMLINK spelling of the apogee home — what --config is given
	real string // the directory that symlink resolves to
	repo string // the skill library the home's skills/ symlink points at
	ws   string // the workspace the run edits
}

// TestE2EAnnouncedSkillPathsUnderASymlinkedHome is the invariant over the skill header: the folder
// apogee names on the `files:` line is readable, listable, greppable, findable and copyable through
// that exact spelling, in Auto, with no approval pane raised.
//
// Every argument the model sends is the captured header path rather than a path this test built, so
// the day the header announces something the read tools do not mount, the tools fail here rather
// than in a user's session. The spelling itself is asserted too: the header must keep naming the
// home the operator configured, symlinks and all, and a header that started announcing the resolved
// path would fail this test rather than silently change what is covered.
func TestE2EAnnouncedSkillPathsUnderASymlinkedHome(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "announced-skill"))
	fx := announcedSkillFixture(t, stub)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, stub, fx.home, fx.ws, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedSkillPrompt)
	drv.WaitText("All bundled files answered.")
	drv.WaitQuiet(settled)

	// The header announced the configured home's spelling — the symlink — and the model used it.
	wantDir := filepath.Join(fx.home, "skills", "announced")
	assertEveryToolCallNames(t, stub, wantDir)

	// Every one of the five results came back with the bundled file in it, and none of them is the
	// read-scope refusal this whole suite exists to keep out of a user's session.
	results := toolResults(stub)
	if len(results) != 5 {
		t.Fatalf("the run produced %d tool results; want the fixture's five:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	for i, got := range results {
		if strings.Contains(got, "outside the workspace root") {
			t.Errorf("tool result %d was refused as an escape:\n%s", i+1, got)
		}
		if !strings.Contains(got, "a.md") {
			t.Errorf("tool result %d does not name the bundled file:\n%s", i+1, got)
		}
	}
	// The read and the grep are the two that carry the file's own content back.
	for _, i := range []int{0, 3} {
		if !strings.Contains(results[i], announcedMarker) {
			t.Errorf("tool result %d does not carry the marker line:\n%s", i+1, results[i])
		}
	}

	// The copy landed in the workspace with the marker intact — the announced path is not merely
	// readable, its content survives being copied out of the library.
	if got := sess.readWorkspaceFile(filepath.Join("out", "a.md")); !strings.Contains(got, announcedMarker) {
		t.Errorf("the copied bundled file reads %q; want the marker line", got)
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); an announced path must cost nobody a look", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// announcedSkillPresentPrompt is what the skill-present fixture's model is asked, and the phrase
// announced-skill-present.yaml keys its one capturing turn on.
const announcedSkillPresentPrompt = "Show me the bundled prompt of the announced skill."

// TestE2EAnnouncedSkillsRootIsPresentable is the invariant over the orientation's `Read-only
// library roots:` line for the one read tool that took no mounts: present_document on a file under
// the announced root shows it rather than refusing it as an escape. The path is under the root the
// script captured off that request's own system prompt, so what is exercised is the announcement.
func TestE2EAnnouncedSkillsRootIsPresentable(t *testing.T) {
	// A local desktop with a fake opener, so the presentation climbs a rung this test can see
	// rather than whatever the developer's own shell would make of it.
	fakeOpener(t)
	presentDesktop(t)

	stub := stubllm.New(t, loadScript(t, "announced-skill-present"))
	fx := announcedSkillFixture(t, stub)
	appendHomeConfig(t, fx.home, announcedStandingPrompt)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, stub, fx.home, fx.ws, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedSkillPresentPrompt)
	drv.WaitText("The bundled prompt is presented.")
	drv.WaitQuiet(settled)

	// The call named a file under the announced root — the library's resolved real path, which is
	// what the roots line states — and the capture matched at all. The fixture's repo is spelled off
	// t.TempDir, which on Windows can be the 8.3 short form the resolved root no longer carries.
	repo, err := filepath.EvalSymlinks(fx.repo)
	if err != nil {
		t.Fatalf("resolve the skill library: %v", err)
	}
	assertEveryToolCallNames(t, stub, filepath.Join(repo, "announced", "prompts", "a.md"))

	results := toolResults(stub)
	if len(results) != 1 {
		t.Fatalf("the run produced %d tool results; want the fixture's one:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	if strings.Contains(results[0], "outside the workspace root") {
		t.Errorf("present_document refused the announced library root as an escape:\n%s", results[0])
	}
	// windows: rung 1 there is `cmd /c start`, and fakeOpener's #!/bin/sh script cannot stand in for it.
	if runtime.GOOS != "windows" &&
		(!strings.HasPrefix(results[0], "Presented ") || !strings.Contains(results[0], "opened on the user's machine")) {
		t.Errorf("the bundled prompt was not presented through the opener rung:\n%s", results[0])
	}
	if !strings.Contains(results[0], "a remote session shows the path only") {
		t.Errorf("the result does not state the remote-session degradation a mount path carries:\n%s", results[0])
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); an announced path must cost nobody a look", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// announcedToolchainPrompt is what the toolchain-roots fixture's model is asked, and the phrase
// announced-toolchain-roots.yaml keys its one capturing turn on.
const announcedToolchainPrompt = "Show me the VERSION file of the Go toolchain."

// announcedToolchainToken is the stand-in the fixture's capture pattern carries for the GOROOT the
// test probes on its own; withAnnouncedToolchainRoot puts the real directory in its place.
const announcedToolchainToken = "GOROOT-STANDS-HERE"

// announcedRootsLine is the orientation's own `Read-only library roots:` bullet as it stands on the
// wire, applied to the system text the stub was sent, so a test can hold the whole announced list
// next to the root a tool result had to come through.
var announcedRootsLine = regexp.MustCompile(`Read-only library roots: (.+?) — read them`)

// TestE2EAnnouncedToolchainRootsAreReadable is the invariant over the orientation's `Read-only
// library roots:` line for the roots the host PROBES rather than configures: the Go toolchain's
// GOROOT, which `go build` under `terminal` has always been able to read, is named on the line and
// readable through read_file by that exact spelling — under the dotfiles-symlinked home, in Auto,
// with nobody asked. The expected root is probed independently here (`go env GOROOT`, resolved),
// and the fixture's capture is anchored on it, so the test fails if the line stopped naming the
// directory as well as if the read tool refused it.
//
// The module cache is not asserted: the suite's HOME is a throwaway (main_test.go), so its default
// `$HOME/go/pkg/mod` does not exist and the probe rightly drops it — exactly the "announced only
// when it is a directory" rule the unit tests pin.
func TestE2EAnnouncedToolchainRootsAreReadable(t *testing.T) {
	goroot := probedGOROOT(t)

	stub := stubllm.New(t, withAnnouncedToolchainRoot(loadScript(t, "announced-toolchain-roots"), goroot))
	fx := announcedSkillFixture(t, stub)
	appendHomeConfig(t, fx.home, announcedStandingPrompt)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, stub, fx.home, fx.ws, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)
	// The probe runs off the boot path and the orientation is rendered per request: the prompt is
	// sent only once the process-wide library has its answer, so what is exercised is the mount and
	// not a race with the toolchain's start-up.
	hostToolchain.wait()

	submit(drv, announcedToolchainPrompt)
	drv.WaitText("The toolchain root is read.")
	drv.WaitQuiet(settled)

	// The line named the probed GOROOT, and the one call read through that spelling.
	line := announcedRootsLineOnTheWire(t, stub)
	if !slices.Contains(strings.Split(line, ", "), goroot) {
		t.Errorf("the orientation announced the library roots %q; want the probed GOROOT %s among them", line, goroot)
	}
	assertEveryToolCallNames(t, stub, goroot)

	results := toolResults(stub)
	if len(results) != 1 {
		t.Fatalf("the run produced %d tool results; want the fixture's one:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	if strings.Contains(results[0], "outside the workspace root") {
		t.Errorf("read_file refused the announced toolchain root as an escape:\n%s", results[0])
	}
	if !strings.Contains(results[0], "go1.") {
		t.Errorf("the read did not come back with the toolchain's VERSION file:\n%s", results[0])
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); an announced path must cost nobody a look", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// probedGOROOT is the toolchain root this test expects on the line: `go env GOROOT` asked the way
// the host asks it (local toolchain, no go.work), resolved to its real path. It skips the test when
// there is no `go` to ask — the probe then announces nothing, which the unit tests cover.
func probedGOROOT(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH; the toolchain probe announces nothing here")
	}
	cmd := exec.Command("go", "env", "GOROOT")
	cmd.Env = append(os.Environ(), toolchainProbePins...)
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("go env GOROOT failed: %v", err)
	}
	goroot, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("resolve GOROOT: %v", err)
	}
	return goroot
}

// withAnnouncedToolchainRoot anchors the fixture's `goroot` capture on the directory the test
// probed, in place of the token the file carries, and fails if the fixture no longer has such a
// capture — the substitution must not silently stop happening.
func withAnnouncedToolchainRoot(script stubllm.Script, goroot string) stubllm.Script {
	replaced := false
	for i := range script.Turns {
		for j := range script.Turns[i].Captures {
			capture := &script.Turns[i].Captures[j]
			if strings.Contains(capture.Pattern, announcedToolchainToken) {
				capture.Pattern = strings.Replace(capture.Pattern, announcedToolchainToken, regexp.QuoteMeta(goroot), 1)
				replaced = true
			}
		}
	}
	if !replaced {
		panic("announced-toolchain-roots.yaml carries no capture with the " + announcedToolchainToken + " token")
	}
	return script
}

// announcedRootsLineOnTheWire is the root list the orientation announced on the run's requests,
// read off the system message itself.
func announcedRootsLineOnTheWire(t *testing.T, stub *stubllm.Server) string {
	t.Helper()

	for _, req := range stub.Requests() {
		for _, msg := range req.Messages {
			if msg.Role != "system" {
				continue
			}
			if match := announcedRootsLine.FindStringSubmatch(msg.Content); match != nil {
				return match[1]
			}
		}
	}
	t.Fatal("no request's system prompt announced read-only library roots; the orientation bullet is missing")
	return ""
}

// announcedUser is the account name the fixture's home hangs under, so the shape it builds is a
// `/home/<user>/.apogee` and not merely an `.apogee` somewhere under a temp root. The difference is
// load-bearing for the scratch fixture: the dangerous-action guard's control-plane rule is anchored
// on a HOME spelling (internal/security's homeAnchor), so under a home the guard cannot recognise
// the rule never fires, the forced look never happens, and a test claiming the announced scratch dir
// escapes it would pass with the escape removed.
const announcedUser = "operator"

// announcedSkillFixture builds the dotfiles-symlinked host shape and returns its parts.
//
// It is the owner's real layout rather than an abstraction of it, because the two symlinks are the
// bug: `<tmp>/home/<user>/.apogee` is a link into a dotfiles checkout, and that checkout's `skills/` is
// itself a link into a third tree. A path announced out of the first is resolved through both
// before any tool can read it, and the run is handed the LINK spelling throughout.
func announcedSkillFixture(t *testing.T, stub *stubllm.Server) symlinkedHome {
	t.Helper()

	tmp := t.TempDir()

	// The home apogee will read, moved into a dotfiles checkout and reached through a link.
	real := filepath.Join(tmp, "dotfiles", "apogee")
	mkdirAll(t, filepath.Dir(real))
	if err := os.Rename(e2eHome(t, stub), real); err != nil {
		t.Fatalf("move the e2e home into the dotfiles checkout: %v", err)
	}
	mkdirAll(t, filepath.Join(tmp, "home", announcedUser))
	home := filepath.Join(tmp, "home", announcedUser, ".apogee")
	linkAt(t, home, real)

	// The skill library, in a third tree, reached from the home through a second link.
	repo := filepath.Join(tmp, "skills-repo")
	skill := filepath.Join(repo, "announced")
	mkdirAll(t, filepath.Join(skill, "prompts"))
	writeFile(t, filepath.Join(skill, "SKILL.md"), announcedSkillBody)
	writeFile(t, filepath.Join(skill, "prompts", "a.md"),
		"# The bundled prompt\n\n"+announcedMarker+"\n")
	linkAt(t, filepath.Join(real, "skills"), repo)

	// The workspace the copy lands in. copy_file writes into an existing folder, so out/ is seeded
	// rather than created mid-run.
	ws := e2eWorkspace(t)
	mkdirAll(t, filepath.Join(ws, "out"))

	return symlinkedHome{home: home, real: real, repo: repo, ws: ws}
}

// announcedSkillBody is the fixture skill: a real SKILL.md, with the {{SKILL_DIR}} token in it so
// the body the model receives is one whose paths the shipped expansion filled in. Its instructions
// match what the script makes the model do, so the fixture reads as a skill rather than as a prop.
const announcedSkillBody = `---
name: announced
description: Exercise every read tool against this skill's own bundled files.
---

# Announced

Your bundled files live in the folder the ` + "`files:`" + ` line above names.

1. ` + "`read_file`" + ` the prompt at {{SKILL_DIR}}/prompts/a.md.
2. ` + "`copy_file`" + ` that same file into the workspace as out/a.md.
3. ` + "`list_dir`" + ` the folder, ` + "`grep`" + ` it for ` + announcedMarker +
	", and `find_files` a.md under it.\n\nUse the dedicated read tools for all of it, never a terminal command.\n"

// announcedScratchPrompt is what the scratch fixture's model is asked, and the phrase
// announced-scratch.yaml keys its one capturing turn on.
const announcedScratchPrompt = "Set up the scratch dir and then the control plane probe."

// announcedScratchEcho is what the scratch command prints when it has done all of its work: the
// last link of an `&&` chain, so a result carrying it is a result where the mkdir and the write
// under the announced path both succeeded.
const announcedScratchEcho = "scratch-ok"

// announcedStandingPrompt is the one config key this fixture's home needs beyond the e2e default.
// The orientation block RIDES ALONG on a standing system message rather than seeding one of its own
// (ADR 0023 §6 amendment), so a home with neither a prompt nor a workspace context file sends no
// system message at all and states no host facts — there would be nothing announced to test. A real
// install always has that message: since ADR 0064 a config stating no prompt at all resolves the
// EMBEDDED default. This fixture states a prompt of its own rather than leaning on that text, so
// what is asserted below stays about the orientation block and not about the default's wording.
const announcedStandingPrompt = "system-prompt-text: |\n  You are apogee, a terminal coding agent.\n"

// TestE2EAnnouncedScratchDirRunsUnpromptedInAuto is the invariant over the orientation block: the
// dir apogee names on its `Scratch dir:` line is writable, in Auto, with nobody asked — while the
// control plane the same guard rule protects still forces a look.
//
// The two halves are one conversation on purpose. The scratch dir lives UNDER `~/.apogee`, which is
// exactly what the dangerous-action guard's Tier-2 rule matches, so for one release a model doing
// precisely what the orientation told it was stopped to ask permission on every scratch-routed
// command. Asserting only that nobody was asked would be passed by an approver that had stopped
// asking altogether; the `touch ~/.apogee/guard-probe.txt` in the same run is the positive control
// that makes the silence mean something.
func TestE2EAnnouncedScratchDirRunsUnpromptedInAuto(t *testing.T) {
	// The control command names `~`, and a run that somehow let it through would touch the
	// developer's own apogee home. It is denied below, but the home it would reach is a temp one
	// either way.
	guardHome(t)
	deps, _ := installFenceableConfiner(t)

	stub := stubllm.New(t, loadScript(t, hostShellFixture("announced-scratch")))
	fx := announcedSkillFixture(t, stub)
	appendHomeConfig(t, fx.home, announcedStandingPrompt)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOnWith(t, drv, stub, fx.home, fx.ws, deps, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedScratchPrompt)

	// The FIRST pane the run raises carries the whole negative claim. Nothing but the line below
	// answers a pane in this fixture, so the scratch command has to have run — unasked — for the
	// conversation to have reached the control at all; and a guard that forced a look at the
	// announced scratch dir would raise ITS pane first, which is what the command assertions here
	// tell apart.
	pane := paneText(awaitForcedPane(drv))
	if !strings.Contains(pane, forcedReason) {
		t.Errorf("the pane does not read %q; the control plane no longer forces a look:\n%s", forcedReason, pane)
	}
	if !strings.Contains(pane, "guard-probe.txt") {
		t.Errorf("the first pane of the run is not the control plane's:\n%s", pane)
	}
	if strings.Contains(pane, announcedScratchCommandMarker()) {
		t.Errorf("the announced scratch dir raised an approval pane; a path apogee itself named "+
			"must cost nobody a look:\n%s", pane)
	}
	decideForced(drv, "d")
	drv.WaitText("Both commands answered.")
	drv.WaitQuiet(settled)

	// The orientation announced the configured home's spelling — the symlink — and the model wrote
	// through it. Reading the path back off the command the model SENT is reading the announcement
	// itself: the script captured it out of that request's own system prompt.
	scratch := announcedScratchDir(t, stub)
	if got, want := filepath.Dir(scratch), filepath.Join(fx.home, "scratch"); got != want {
		t.Errorf("the orientation announced the scratch dir as %s; want this session's dir under "+
			"the configured home %s", scratch, want)
	}

	results := toolResults(stub)
	if len(results) != 2 {
		t.Fatalf("the run produced %d tool results; want the fixture's two:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	if !strings.Contains(results[0], announcedScratchEcho) {
		t.Errorf("the scratch command did not run to its end:\n%s", results[0])
	}
	if !strings.Contains(results[1], "denied by approver") {
		t.Errorf("the denied control call did not come back as a denial:\n%s", results[1])
	}

	// And the write landed in the REAL tree the home symlink points at, not merely somewhere that
	// spells the same.
	probe := announcedScratchProbe(filepath.Join(fx.real, "scratch", filepath.Base(scratch)))
	if _, err := os.Stat(probe); err != nil {
		t.Errorf("the scratch write did not reach %s: %v", probe, err)
	}

	if n := panes(); n != 1 {
		t.Errorf("the run raised %d approval pane(s); want exactly the control plane's one", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// announcedScratchCachesPrompt is what the caches fixture's model is asked, and the phrase
// announced-scratch-caches.yaml keys its one tool turn on.
const announcedScratchCachesPrompt = "Show me where the toolchain caches live."

// TestE2EAnnouncedScratchDirHoldsTheToolchainCaches is the invariant over the scratch bullet's
// own tail: the orientation tells the model that under workspace confinement TMPDIR and the Go
// build cache point at the scratch dir, so a confined command asking its toolchain where it will
// write must be told exactly that dir — the announced spelling, read off the system prompt the
// stub received, never a path this test built. The command names no path of its own: `go env
// GOCACHE` and `$TMPDIR` are what a real build reads, so what they print is what the seed made
// true (subprocess.ScratchEnv), and a seed that pointed anywhere else fails here.
func TestE2EAnnouncedScratchDirHoldsTheToolchainCaches(t *testing.T) {
	guardHome(t)
	// The confined command inherits this process's environment, so a GOTOOLCHAIN the outer run
	// exported (`GOTOOLCHAIN=go1.27.4 make check`) would send the `go` on PATH off to switch
	// toolchains — a download into a module cache under guardHome's empty HOME, which the fence
	// refuses — and the command would fail before it ever printed GOCACHE. Which toolchain answers
	// is not what this test proves, so it pins the one on PATH.
	t.Setenv("GOTOOLCHAIN", "local")
	deps, _ := installFenceableConfiner(t)

	stub := stubllm.New(t, loadScript(t, hostShellFixture("announced-scratch-caches")))
	fx := announcedSkillFixture(t, stub)
	appendHomeConfig(t, fx.home, announcedStandingPrompt)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOnWith(t, drv, stub, fx.home, fx.ws, deps, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedScratchCachesPrompt)
	drv.WaitText("Caches answered.")
	drv.WaitQuiet(settled)

	scratch := announcedScratchDirOnTheWire(t, stub)
	results := toolResults(stub)
	if len(results) != 1 {
		t.Fatalf("the run produced %d tool results; want the fixture's one:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	// The result is the command's output: the build cache on the first line, TMPDIR on the
	// second, each of which has to start with the announced dir — a value that merely contained
	// it, or one under a scratch dir of a different spelling, is not the announcement kept.
	var printed []string
	for _, line := range strings.Split(results[0], "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, scratch+string(filepath.Separator)) {
			printed = append(printed, line)
		}
	}
	if len(printed) != 2 {
		t.Errorf("the confined command printed %d path(s) under the announced scratch dir %s; "+
			"want GOCACHE and TMPDIR both there:\n%s", len(printed), scratch, results[0])
	} else {
		if got, want := printed[0], filepath.Join(scratch, "go-build"); got != want {
			t.Errorf("go env GOCACHE printed %q, want the announced dir's build cache %q", got, want)
		}
		if got, want := printed[1], filepath.Join(scratch, "tmp"); got != want {
			t.Errorf("$TMPDIR printed %q, want the announced dir's temp dir %q", got, want)
		}
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); want none for a path apogee itself named", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// installFenceableConfiner keeps this suite's question about who was ASKED rather than about the
// machine it runs on. Auto on a backend that cannot fence the filesystem gates every terminal
// command through Approval instead (ADR 0012, "confine if you can, gate if you can't"), so a
// container without landlock would raise panes for a reason that has nothing to do with an
// announced path.
//
// A host that CAN fence takes its own real backend, so the command below is really confined. One
// that cannot takes the caps-only stand-in the headless tests already use: it reports FSWrite and
// confines nothing, which is the right trade for a fixture asserting PROMPTING. The fence itself
// has its own suite (confinement_e2e_test.go).
//
// The deps are what the launch hands the boot (launchTUIInWith, launchTUIOnWith): zero on a host
// that fences, so the run takes the production backend, and the stand-in's constructor on one that
// cannot. Nothing process-wide is swapped, so the runs that take them are as parallel-safe as any
// other driven launch. The bool says which of the two the run got — true for the host's real
// backend — so a caller asserting on what a REAL box did to a confined command can tell a run
// where one was there from a run where the stand-in confined nothing. Callers asserting prompting
// alone ignore it.
func installFenceableConfiner(t *testing.T) (deps rootDeps, real bool) {
	t.Helper()

	if platform.NewConfiner().Capabilities().FSWrite {
		return rootDeps{}, true
	}
	return rootDeps{confiner: func() apogee.Confiner { return fenceableHost }}, false
}

// hostShellFixture names the fixture whose terminal lines the host's shell can run: the POSIX
// fixture itself, or on Windows — where the terminal runs its line under `cmd /c` — its
// `-windows` twin, which scripts the same conversation in cmd.exe's spelling.
func hostShellFixture(name string) string {
	if runtime.GOOS == "windows" {
		return name + "-windows"
	}
	return name
}

// announcedScratchExport lifts the scratch dir back out of the command the model sent. The `\S+` is
// greedy and the path has no spaces in it, so it ends at the LAST `/tmp ` in the export — the one
// the fixture appended — rather than at the temp root the path itself starts under.
var announcedScratchExport = regexp.MustCompile(`export TMPDIR=(\S+)/tmp `)

// announcedScratchRedirect is announcedScratchExport for the cmd.exe twin
// (announced-scratch-windows.yaml), which redirects into the literal `<scratch>\probe` path rather
// than exporting it: the quote ends the path, so the `\probe` before it is the one the fixture
// appended.
var announcedScratchRedirect = regexp.MustCompile(`> "(\S+)\\probe"`)

// announcedScratchCommandMarker is a word only the scratch command's own text carries — not the
// control's — so a pane naming it was raised on the announced scratch dir.
func announcedScratchCommandMarker() string {
	if runtime.GOOS == "windows" {
		return announcedScratchEcho
	}
	return "TMPDIR"
}

// announcedScratchProbe is where the scratch command's write lands under the session's scratch
// dir: `tmp/probe`, or on Windows the scratch root itself. windows: the label-before-seed defect —
// ConfinementHandoff labels the scratch dir Low before ScratchEnv seeds `tmp` at Medium, so the
// confined child is refused a write there; revert to `tmp/probe` together with the
// announced-scratch-windows.yaml twin once that is fixed.
func announcedScratchProbe(scratch string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(scratch, "probe")
	}
	return filepath.Join(scratch, "tmp", "probe")
}

// announcedScratchDir is the scratch path the run's terminal command carried: what the script
// captured out of the orientation on that request and handed straight back, so reading it here
// reads what apogee ANNOUNCED rather than what this test could have built for itself. The command
// is read decoded, so a Windows path comes back with single backslashes rather than JSON's doubled ones.
func announcedScratchDir(t *testing.T, stub *stubllm.Server) string {
	t.Helper()

	extract := announcedScratchExport
	if runtime.GOOS == "windows" {
		extract = announcedScratchRedirect
	}
	for _, call := range toolCalls(stub) {
		for _, value := range toolCallStrings(t, call) {
			if match := extract.FindStringSubmatch(value); match != nil {
				return match[1]
			}
		}
	}
	t.Fatalf("no terminal call exported TMPDIR; the run never used the announced scratch dir")
	return ""
}

// announcedScratchWritePrompt is what the scratch-write fixture's model is asked, and the phrase
// announced-scratch-write.yaml keys its one capturing turn on.
const announcedScratchWritePrompt = "Create the probe file in the scratch dir."

// announcedScratchWriteMarker is the line the native write leaves in the probe file: what a read
// of the announced dir has to come back with, so a receipt that reported success against a path
// the write never reached would leave nothing behind to find.
const announcedScratchWriteMarker = "APOGEE-ANNOUNCED-SCRATCH-7e15"

// announcedScratchWritePath lifts the scratch dir back out of the write_file call the model sent:
// the decoded `path` argument minus the probe file the fixture appended (announcedScratchWriteDir).
var announcedScratchWritePath = regexp.MustCompile(`^(.+)/probe\.txt$`)

// announcedScratchWriteDir is the scratch dir the run's write_file call named, read off the
// decoded `path` argument so a Windows path keeps its single backslashes; empty when no call
// named the probe file.
func announcedScratchWriteDir(t *testing.T, stub *stubllm.Server) string {
	t.Helper()

	var scratch string
	for _, call := range toolCalls(stub) {
		path, _ := toolCallArguments(t, call)["path"].(string)
		if match := announcedScratchWritePath.FindStringSubmatch(path); match != nil {
			scratch = match[1]
		}
	}
	return scratch
}

// TestE2EAnnouncedScratchDirIsWritableByTheNativeWriters is the invariant over the orientation
// block for apogee's OWN write tools: the dir apogee names on its `Scratch dir:` line is writable
// by write_file, in Allow-Edits, with nobody asked.
//
// It is the native-writer twin of TestE2EAnnouncedScratchDirRunsUnpromptedInAuto. That test proves
// the terminal route past the dangerous-action guard; this one proves the blast-radius ladder,
// which classified a write_file into the session's scratch dir as an out-of-workspace escape and
// gated it — in Allow-Edits a pane on every scratch file the model created, in an unattended Auto
// run a denial — while the orientation on the same request called the dir writable. Allow-Edits is
// the mode under test because it is the one whose contract runs an in-fence native write
// unprompted and gates everything else (ADR 0012 D5), so a pane here can only be the fence
// misclassifying the announced path.
func TestE2EAnnouncedScratchDirIsWritableByTheNativeWriters(t *testing.T) {
	assertAnnouncedScratchDirIsWritableIn(t, "allow-edits")
}

// TestE2EAnnouncedScratchDirIsWritableInPlan is the same invariant one rung down the ladder, where
// it is a stronger claim: Plan runs the read-only floor and nothing else, so for a write_file to
// land at all the ladder must have recognised the announced dir as the ONE target Plan's writers
// run on (ADR 0012 second loosen, 2026-09-14). Before that loosen the orientation in Plan named no
// scratch dir and the writers were off the menu; a Plan that announces the dir again has to honour
// the announcement on the same request.
func TestE2EAnnouncedScratchDirIsWritableInPlan(t *testing.T) {
	assertAnnouncedScratchDirIsWritableIn(t, "plan")
}

// TestE2EAnnouncedScratchDirIsWritableInAskBefore is the invariant in the mode whose whole contract
// is to ask: Ask-Before gates every write and every command, and the scratch dir is the one
// exception the second loosen carves out — a native write into the announced dir runs unprompted,
// everything else still raises its pane. The zero-pane assertion is the claim; a pane here means
// the exception was lost and the model is again stopped on every scratch file it creates.
func TestE2EAnnouncedScratchDirIsWritableInAskBefore(t *testing.T) {
	assertAnnouncedScratchDirIsWritableIn(t, "ask-before")
}

// assertAnnouncedScratchDirIsWritableIn drives announced-scratch-write.yaml in the given mode and
// asserts the whole journey: the model's write_file names the dir the orientation announced on that
// very request, the tool result is a success receipt, the bytes reached the announced dir, and no
// approval pane was raised on the way. The script is the same for every mode — what differs is the
// launch flag, which is why one fixture serves three tests.
func assertAnnouncedScratchDirIsWritableIn(t *testing.T, mode string) {
	t.Helper()

	stub := stubllm.New(t, loadScript(t, "announced-scratch-write"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIIn(t, drv, stub, "", announcedStandingPrompt, "--mode", mode)
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedScratchWritePrompt)
	drv.WaitText("The scratch probe is written.")
	drv.WaitQuiet(settled)

	// The path is read back off the call the model SENT — the script captured it out of that
	// request's own system prompt — so what is checked below is what apogee ANNOUNCED.
	scratch := announcedScratchWriteDir(t, stub)
	if scratch == "" {
		t.Fatal("no write_file call named the announced scratch dir; the capture went unmatched")
	}

	results := toolResults(stub)
	if len(results) != 1 {
		t.Fatalf("the run produced %d tool results; want the fixture's one:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	if strings.Contains(results[0], "denied by approver") || strings.Contains(results[0], "outside the workspace root") ||
		strings.Contains(results[0], "plan mode:") {
		t.Errorf("the write into the announced scratch dir was refused in %s:\n%s", mode, results[0])
	}
	if !strings.Contains(results[0], "wrote ") {
		t.Errorf("the write did not come back as a success receipt:\n%s", results[0])
	}

	// And the bytes reached the announced dir itself.
	probe := filepath.Join(scratch, "probe.txt")
	body, err := os.ReadFile(probe)
	if err != nil {
		t.Errorf("the scratch write did not reach %s: %v", probe, err)
	} else if !strings.Contains(string(body), announcedScratchWriteMarker) {
		t.Errorf("%s holds %q; want the written content", probe, string(body))
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s) in %s; a path apogee itself named must cost nobody a look", n, mode)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// announcedScratchReadPrompt is what the scratch-read fixture's model is asked, and the phrase
// announced-scratch-read.yaml keys its first capturing turn on.
const announcedScratchReadPrompt = "Write the report to the scratch dir, then read it back through every read tool."

// announcedScratchReadMarker is the line the report carries: what the read and the grep of the
// announced dir have to come back with.
const announcedScratchReadMarker = "APOGEE-ANNOUNCED-SCRATCH-READ-3c9a"

// TestE2EAnnouncedScratchDirIsReadableByTheReadTools is the invariant over the orientation block
// for apogee's OWN read tools: the dir apogee names on its `Scratch dir:` line is readable back —
// by read_file, grep, list_dir, find_files and present_document — through the announced spelling,
// a dotfiles-symlinked home included, with nobody asked.
//
// It is the read twin of TestE2EAnnouncedScratchDirIsWritableByTheNativeWriters. Every earlier
// test in this file proves a path the model may WRITE; this one proves that what it wrote there
// it can read back, because on 2026-09-14 it could not: the read scope mounted the skills library
// and nothing else, so a model that drafted its report exactly where the orientation told it to
// was answered `security: path resolves outside the workspace root` by every tool it reached for
// next — and present_document, which took no mounts at all, refused the skills root too.
func TestE2EAnnouncedScratchDirIsReadableByTheReadTools(t *testing.T) {
	// A local desktop with a fake opener, so the presentation climbs a rung this test can see.
	fakeOpener(t)
	presentDesktop(t)

	stub := stubllm.New(t, loadScript(t, "announced-scratch-read"))
	fx := announcedSkillFixture(t, stub)
	appendHomeConfig(t, fx.home, announcedStandingPrompt)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, stub, fx.home, fx.ws, "--mode", "allow-edits")
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedScratchReadPrompt)
	drv.WaitText("The scratch report is read back.")
	drv.WaitQuiet(settled)

	// Every call named the announced dir — the configured home's spelling, symlink and all — and
	// the captures matched on both turns.
	scratch := announcedScratchDirOnTheWire(t, stub)
	if got, want := filepath.Dir(scratch), filepath.Join(fx.home, "scratch"); got != want {
		t.Errorf("the orientation announced the scratch dir as %s; want this session's dir under "+
			"the configured home %s", scratch, want)
	}
	assertEveryToolCallNames(t, stub, scratch)

	results := toolResults(stub)
	if len(results) != 6 {
		t.Fatalf("the run produced %d tool results; want the fixture's six:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	for i, got := range results {
		if strings.Contains(got, "outside the workspace root") {
			t.Errorf("tool result %d was refused as an escape:\n%s", i+1, got)
		}
	}
	if !strings.Contains(results[0], "wrote ") {
		t.Errorf("the write did not come back as a success receipt:\n%s", results[0])
	}
	// The read and the grep carry the report's own line back; the listing and the find name the file.
	for _, i := range []int{1, 2} {
		if !strings.Contains(results[i], announcedScratchReadMarker) {
			t.Errorf("tool result %d does not carry the marker line:\n%s", i+1, results[i])
		}
	}
	for _, i := range []int{3, 4} {
		if !strings.Contains(results[i], "report.md") {
			t.Errorf("tool result %d does not name the report:\n%s", i+1, results[i])
		}
	}
	// windows: rung 1 there is `cmd /c start`, and fakeOpener's #!/bin/sh script cannot stand in for it.
	if runtime.GOOS != "windows" &&
		(!strings.HasPrefix(results[5], "Presented ") || !strings.Contains(results[5], "opened on the user's machine")) {
		t.Errorf("the report was not presented through the opener rung:\n%s", results[5])
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); a path apogee itself named must cost nobody a look", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// announcedScratchRefusalPrompt is what the refusal fixture's model is asked, and the phrase
// announced-scratch-refusal-plan.yaml keys its one tool turn on.
const announcedScratchRefusalPrompt = "Create the probe file in the workspace."

// announcedScratchLine is the orientation's own `Scratch dir:` bullet as it stands on the wire —
// the same pattern the fixtures capture with, applied here to the system text the stub was sent,
// so a test can hold the announced spelling next to a tool result that has to name it.
var announcedScratchLine = regexp.MustCompile(`Scratch dir: (\S+) — writable`)

// announcedScratchDirOnTheWire is the scratch dir the orientation announced on the run's requests,
// read off the system message itself. It is what a refusal that claims to name "the session
// scratch dir" is compared against: the announcement, not a path this test built.
func announcedScratchDirOnTheWire(t *testing.T, stub *stubllm.Server) string {
	t.Helper()

	for _, req := range stub.Requests() {
		for _, msg := range req.Messages {
			if msg.Role != "system" {
				continue
			}
			if match := announcedScratchLine.FindStringSubmatch(msg.Content); match != nil {
				return match[1]
			}
		}
	}
	t.Fatal("no request's system prompt announced a scratch dir; the orientation bullet is missing")
	return ""
}

// TestE2EPlanRefusalNamesTheAnnouncedScratchDir is the other half of Plan's contract: a write_file
// aimed anywhere BUT the scratch dir is still refused, and the refusal the model reads names the
// dir the orientation announced — in the same spelling — so the way out is in the tool result
// rather than left for the model to guess. The reason is compared against the announcement read
// off the same conversation's system prompt: a refusal naming a resolved or otherwise re-spelled
// path would fail here, because the model can only act on the spelling it was given.
func TestE2EPlanRefusalNamesTheAnnouncedScratchDir(t *testing.T) {
	stub := stubllm.New(t, loadScript(t, "announced-scratch-refusal-plan"))
	drv := tuitest.NewDriver(t, e2eSize)
	ws := e2eWorkspace(t)
	sess := launchTUIIn(t, drv, stub, ws, announcedStandingPrompt, "--mode", "plan")
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedScratchRefusalPrompt)
	drv.WaitText("The workspace write was refused.")
	drv.WaitQuiet(settled)

	scratch := announcedScratchDirOnTheWire(t, stub)

	results := toolResults(stub)
	if len(results) != 1 {
		t.Fatalf("the run produced %d tool results; want the fixture's one:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	// The bare reason is the result's content; an advise trailer may follow it, so the claim is
	// containment of the exact sentence, path and all.
	want := "plan mode: writes are permitted only inside the session scratch dir " + scratch
	if !strings.Contains(results[0], want) {
		t.Errorf("the Plan refusal reads:\n%s\nwant it to carry %q", results[0], want)
	}
	if strings.Contains(results[0], "wrote ") {
		t.Errorf("a workspace write ran in Plan:\n%s", results[0])
	}

	// And nothing landed in the workspace: a refusal that had already written would be a receipt
	// with the wrong words, not a refusal.
	if _, err := os.Stat(filepath.Join(ws, "probe.txt")); !os.IsNotExist(err) {
		t.Errorf("the refused write reached the workspace (stat err = %v)", err)
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); Plan refuses, it never asks", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// announcedWorkspacePrompt is what the workspace fixture's model is asked, and the phrase
// announced-workspace.yaml keys its first tool turn on.
const announcedWorkspacePrompt = "Use every workspace tool on the project tree."

// announcedWorkspaceEdit is the line the edit leaves behind in the seeded file, and
// announcedWorkspaceWrite the line the write leaves in the file it creates. Each is what a read of
// the REAL tree has to come back with, which is a stronger claim than the tool's own receipt: a
// write that landed anywhere but where the project actually lives would still report success
// against the name it was given.
const (
	announcedWorkspaceEdit  = "APOGEE-ANNOUNCED-EDIT-4b93"
	announcedWorkspaceWrite = "APOGEE-ANNOUNCED-WRITE-2c07"
)

// announcedWorkspaceCanary is a file this test seeds into the real tree and tells nobody about. The
// listing's receipt has to name it: the script never mentions it, so a `list_dir` that answered
// from anywhere but the directory the announced name resolves to could not have invented it.
const announcedWorkspaceCanary = "canary-9d4e.txt"

// TestE2EAnnouncedWorkspaceThroughASymlink is the invariant over the orientation's `Workspace:`
// line on the host shape macOS hands every user by default: a project tree reached through a
// symlink, so the name apogee announces and the path the filesystem resolves it to differ in every
// byte after the temp root.
//
// The workspace is the one root every tool measures against, and the two sides of that measurement
// are spelled differently here on purpose. A read tool that resolved the announced path and then
// compared it against the CONFIGURED root would call the workspace's own files an escape; a write
// tool that compared the other way round would refuse to create a file in the project. The chain
// below reads, writes, edits, lists and cats through the announced spelling alone — the last of
// those from a confined subprocess, whose fence is built from the same name — and asserts that not
// one of them was refused, and that nobody was asked.
//
// Every receipt is judged against the real tree rather than against its own wording: the listing has
// to name a canary file the script never mentions, and each write is read back out of the directory
// the link resolves to. A tool that answered from the wrong root would leave those checks with
// nothing to find.
//
// The tail is the undo floor over the same run (ADR 0074): the first write in a confined Auto run
// takes its pre-image OUTSIDE the workspace box, so the settled frame paints no `undo:` error and the
// session's journal records the exchange with a pre image. This run reproduced the `index.lock:
// Permission denied` capture failure on every landlock host while its tool-result assertions
// passed — the snapshot git ran inside the box the confined `cat` was meant for. Both assertions
// need a REAL box to mean anything: where the fixture swapped in fenceableHost the bookkeeping git
// was never confined, so the test logs that and judges the rest.
func TestE2EAnnouncedWorkspaceThroughASymlink(t *testing.T) {
	deps, realBox := installFenceableConfiner(t)

	// The tree the project really lives in, and the name apogee is given for it.
	tree := e2eWorkspace(t)
	writeFile(t, filepath.Join(tree, announcedWorkspaceCanary), "seeded before the run\n")
	ws := symlinkTo(t, tree)

	// windows: a symlinked workspace root is a reparse point the label backend refuses (ADR 0020
	// §6), so the confined-subprocess leg runs on POSIX hosts only.
	fixture, turns := "announced-workspace", 5
	if runtime.GOOS == "windows" {
		fixture, turns = "announced-workspace-windows", 4
	}
	stub := stubllm.New(t, loadScript(t, fixture))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIInWith(t, drv, stub, ws, announcedStandingPrompt, deps, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)

	submit(drv, announcedWorkspacePrompt)
	// Five sequential tool turns (four on Windows) sit between the prompt and this line — the
	// suite's longest chain.
	awaitReply(drv, "Every workspace tool answered.", turns)
	drv.WaitQuiet(settled)

	// The orientation announced the configured spelling — the link — and every call the model made
	// used it. A run whose orientation had started naming the resolved tree would fail here rather
	// than quietly leave the symlinked shape untested.
	assertEveryToolCallNames(t, stub, ws)

	results := toolResults(stub)
	if len(results) != turns {
		t.Fatalf("the run produced %d tool results; want the fixture's %d:\n%s",
			len(results), turns, strings.Join(results, "\n---\n"))
	}
	// What the run actually left in the tree the link points at. The two write receipts are judged
	// against these bytes rather than against their own wording: a tool that had measured the
	// announced spelling against the resolved root and written somewhere else would still report
	// success against the name it was handed.
	wrote := readTreeFile(t, tree, "b.txt")
	edited := readTreeFile(t, tree, "a.txt")

	// Each result is its own tool's success receipt. A tool that had measured the announced spelling
	// against the resolved root would answer with the read-scope refusal instead, which is the
	// failure this whole suite exists to keep out of a user's session.
	wants := [][]string{
		// read_file gave the seeded file back, before the edit replaced it.
		{"hello"},
		// write_file created a file in the project, and counted the bytes that landed on disk.
		{fmt.Sprintf("wrote %d bytes to ", len(wrote)), "b.txt"},
		// edit_existing_file replaced the seeded file's content.
		{"updated ", "a.txt"},
		// list_dir saw all three files, the canary the script never mentions included.
		{"a.txt", "b.txt", announcedWorkspaceCanary},
		// And the confined subprocess read the edit back through the link.
		{announcedWorkspaceEdit},
	}
	for i, want := range wants[:turns] {
		if strings.Contains(results[i], "outside the workspace root") {
			t.Errorf("tool result %d was refused as an escape:\n%s", i+1, results[i])
			continue
		}
		for _, text := range want {
			if !strings.Contains(results[i], text) {
				t.Errorf("tool result %d does not read as a success — no %q in it:\n%s",
					i+1, text, results[i])
			}
		}
	}

	// And each write reached the tree the link points at, not merely a path that spells the same.
	if !strings.Contains(wrote, announcedWorkspaceWrite) {
		t.Errorf("the real workspace holds %q as b.txt; want the written content", wrote)
	}
	if !strings.Contains(edited, announcedWorkspaceEdit) {
		t.Errorf("the real workspace holds %q as a.txt; want the edited content", edited)
	}

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); an announced path must cost nobody a look", n)
	}
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}
	stub.AssertConsumed(t)

	// The undo floor: the pre-image snapshot git ran outside the box, so nothing about it reached
	// the screen. Read before the quit — that is the frame the human was left looking at.
	frame := drv.Frame().String()

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}

	if !realBox {
		t.Logf("the box was fenceableHost, which confines nothing: the undo-line and journal " +
			"assertions are skipped — they mean something only where a real box could have " +
			"caught the snapshot git")
		return
	}
	for _, needle := range []string{"Permission denied", "undo:"} {
		if strings.Contains(frame, needle) {
			t.Errorf("the settled frame holds %q; a confined write must take its pre-image "+
				"outside the box and paint no undo error:\n%s", needle, frame)
		}
	}
	assertJournaledPreImage(t, sess.home)
}

// assertJournaledPreImage reads the one session journal a driven run left under home and requires
// it to hold exactly one exchange with a pre image: the capture the first confined write took
// before it landed. The driven run exposes no session id, so the store is found by its shape —
// `snapshots/<session>/journal.json` (internal/snapshot) — and a run that opened two stores or
// none is a failure of its own.
//
// The journal is written when the exchange closes, which the engine does after its reply is on
// screen, so the read waits for the file rather than assuming the settled frame meant a closed
// exchange.
func assertJournaledPreImage(t *testing.T, home string) {
	t.Helper()

	pattern := filepath.Join(home, "snapshots", "*", "journal.json")
	var matches []string
	testtime.Eventually(t, tuitest.DefaultTimeout, func() bool {
		var err error
		if matches, err = filepath.Glob(pattern); err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		return len(matches) > 0
	}, "a journal under "+pattern)
	if len(matches) != 1 {
		t.Fatalf("the run left %d journal(s) under %s; want exactly one: %v",
			len(matches), pattern, matches)
	}

	data, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatalf("read the session journal: %v", err)
	}
	var index undo.Index
	if err := json.Unmarshal(data, &index); err != nil {
		t.Fatalf("decode the session journal %s: %v\n%s", matches[0], err, data)
	}
	if len(index.Groups) != 1 {
		t.Fatalf("the journal records %d exchange(s); want the run's one:\n%s", len(index.Groups), data)
	}
	if index.Groups[0].Pre == "" {
		t.Errorf("the journal's exchange has no pre image; the first confined write must have "+
			"captured one:\n%s", data)
	}
}

// announcedSeatCalls are the two `run_on` arguments the model must end up sending — the two values
// the orientation's Delegations line names, in the order it names them. They are spelled here as
// they ride the wire so that a value the fixture merely echoed and a value it re-invented cannot
// both satisfy the check.
var announcedSeatCalls = []string{`"run_on":"session"`, `"run_on":"sub-agents-server"`}

// TestE2EAnnouncedDelegationSeatsAreAcceptedVerbatim is the invariant over the Delegations line
// (ADR 0069): every `run_on` value apogee names in the orientation is a value the sub_agent tool
// then accepts, and the delegation runs where it says.
//
// It is the same shape as the rest of this suite and for the same reason. The line is an
// ANNOUNCEMENT — the model is told "run_on \"sub-agents-server\" = qwen on grunt-box" and has no
// other source for the word — so a schema that drifted from the prose (an enum re-spelled, a value
// dropped, a clause the renderer stopped emitting) would be an instruction apogee itself refuses.
// The fixture never spells the two values: it lifts them out of the system text of the very request
// it is answering (seat-session.yaml's captures) and hands them straight back, so the day the line
// changes this test fails rather than quietly testing a constant of its own.
func TestE2EAnnouncedDelegationSeatsAreAcceptedVerbatim(t *testing.T) {
	t.Parallel()

	run := launchSeatSession(t, seatChoiceModel)

	// Routing has to be in force before the far value can mean anything: an ask that finds no
	// target falls back, which would prove the fallback rather than the acceptance.
	awaitNotice(t, run.drv, "sub-agents: routing to "+seatTargetServer)
	submit(run.drv, seatAnnouncedPrompt)
	run.drv.WaitText(seatWrapUp)
	run.drv.WaitQuiet(settled)

	// What the model sent is what it was told, in the order it was told.
	calls := toolCalls(run.session)
	if len(calls) != 2 {
		t.Fatalf("the run issued %d tool calls; want the fixture's two delegations", len(calls))
	}
	for i, want := range announcedSeatCalls {
		if !strings.Contains(calls[i].Arguments, want) {
			t.Errorf("delegation %d reads %s; want the announced seat %s", i+1, calls[i].Arguments, want)
		}
	}

	// And both were honoured rather than refused: one child on each server, and no result carrying
	// the engine's own refusal of a value it does not know.
	if got := childRequests(run.session, seatNearTask); got != 1 {
		t.Errorf("the session server answered %d of the near child's requests; want 1", got)
	}
	if got := childRequests(run.target, seatFarTask); got != 1 {
		t.Errorf("the sub-agents server answered %d of the far child's requests; want 1", got)
	}
	for i, res := range toolResults(run.session) {
		if strings.Contains(res, "invalid run_on") {
			t.Errorf("delegation %d was refused the seat the orientation named it:\n%s", i+1, res)
		}
	}
	run.quit(t)
}

// ----------------------------------------------------------------------------
// Shared fixtures for the announced-paths suite
// ----------------------------------------------------------------------------

// symlinkTo makes a symlink to target in a temp dir of its own and returns the LINK's path — the
// spelling a test hands apogee when what is under test is that apogee answers about the path it was
// GIVEN rather than the one the filesystem resolves it to.
func symlinkTo(t *testing.T, target string) string {
	t.Helper()

	link := filepath.Join(t.TempDir(), filepath.Base(target)+"-link")
	linkAt(t, link, target)
	return link
}

// linkAt makes one symlink at link pointing at target.
func linkAt(t *testing.T, link, target string) {
	t.Helper()

	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("link %s -> %s: %v", link, target, err)
	}
}

// mkdirAll creates dir and its parents.
func mkdirAll(t *testing.T, dir string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create %s: %v", dir, err)
	}
}

// writeFile writes one fixture file, creating nothing above it.
func writeFile(t *testing.T, path, body string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// readTreeFile reads one file back out of the tree a workspace symlink points at — the REAL
// directory, named without going through the link, so a tool that wrote to the announced spelling
// and a tool that wrote to the resolved one cannot both satisfy it by accident.
func readTreeFile(t *testing.T, tree, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join(tree, name))
	if err != nil {
		t.Fatalf("read %s back from the real workspace: %v", name, err)
	}
	return string(body)
}

// paneWatchInterval is how often the pane counter polls the screen's byte counter — the sleep
// between two looks, not how often a frame is read. An approval pane stands until it is answered,
// and these fixtures answer none, so any interval short of the suite's own timeout catches one —
// this is small enough that a test asserting "no pane BEFORE the next request" is asking about
// the moment it thinks it is. Pacing, so it is [testtime.Fixed].
var paneWatchInterval = testtime.Fixed(10 * time.Millisecond)

// watchApprovalPanes counts the approval panes a driven run raises, and returns the reader for that
// count. It is the in-process counterpart of [paneTrace]: the trace file paneTrace reads is written
// by --tui-trace, which only a pty run passes (launchTUI's own note), so an in-process fixture has
// no cumulative paint to count panes out of and watches the frame instead.
//
// It counts RISING EDGES rather than frames, so a pane that stands over many polls is one pane, and
// a second pane raised after the first is answered is two. The watcher stops at cleanup, before the
// suite's leak check runs.
//
// It reads a frame only after the screen was painted, on [stepSettings]'s precedent: a frame is
// every cell of the terminal rebuilt under the screen's lock, and rebuilding one every poll costs
// more than the run it is measuring and holds the lock against the program's own writes. The byte
// counter says "something was painted" for the price of a mutex, and a pane that was raised is
// still standing at the next poll that sees the counter move, so nothing is missed by waiting.
func watchApprovalPanes(t *testing.T, drv *tuitest.Driver) func() int {
	t.Helper()

	var (
		mu    sync.Mutex
		count int
		up    bool
	)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		painted := drv.Screen().BytesWritten()
		tick := time.NewTicker(paneWatchInterval)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			now := drv.Screen().BytesWritten()
			if now == painted {
				continue
			}
			painted = now
			// Either pane counts: an ordinary gate paints the session row, a forced one the
			// disclosure that stands in for it (e2e_approval_test.go's two markers).
			frame := drv.Frame()
			_, _, ordinary := frame.Find(approvalMarker)
			_, _, forced := frame.Find(forcedMarker)
			showing := ordinary || forced
			mu.Lock()
			if showing && !up {
				count++
			}
			up = showing
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return count
	}
}

// toolResults is every tool-result message the stub was sent, in the order the run produced them —
// what a claim about what a TOOL answered is made against, since the transcript shows the same text
// clipped inside a collapsed block. A result is told by its ToolCallID, which only a tool message
// carries.
func toolResults(stub *stubllm.Server) []string {
	var out []string
	seen := make(map[string]bool)
	for _, req := range stub.Requests() {
		for _, msg := range req.Messages {
			if msg.ToolCallID == "" || seen[msg.ToolCallID] {
				continue
			}
			seen[msg.ToolCallID] = true
			out = append(out, msg.Content)
		}
	}
	return out
}

// toolCalls is every tool call the run issued, in the order it issued them and each seen once —
// what a claim about the ARGUMENTS the model sent is made against. A request carries the whole
// conversation so far, so the same call arrives again on every later request; the id tells them
// apart.
func toolCalls(stub *stubllm.Server) []stubllm.ToolCall {
	var out []stubllm.ToolCall
	seen := make(map[string]bool)
	for _, req := range stub.Requests() {
		for _, msg := range req.Messages {
			for _, call := range msg.ToolCalls {
				if seen[call.ID] {
					continue
				}
				seen[call.ID] = true
				out = append(out, call)
			}
		}
	}
	return out
}

// assertEveryToolCallNames fails unless the run issued tool calls at all and every one of them
// carries want in one of its decoded string arguments — the assertion that the model used the
// announced path verbatim rather than a path the fixture could have supplied itself.
//
// No single field is compared, because the path rides in different ones: a `path`, a copy's
// `source`, a terminal `command`. Each value is decoded first, so a Windows path is not held in
// JSON's doubled backslashes, and both sides are cleaned with forward slashes made native, because
// the fixtures append `/a.md` or `/report.md` to a capture that is backslash-spelled on Windows.
func assertEveryToolCallNames(t *testing.T, stub *stubllm.Server, want string) {
	t.Helper()

	calls := toolCalls(stub)
	if len(calls) == 0 {
		t.Fatalf("the run issued no tool calls at all; the announced path was never exercised")
	}
	want = filepath.Clean(want)
	for _, call := range calls {
		named := slices.ContainsFunc(toolCallStrings(t, call), func(value string) bool {
			return strings.Contains(filepath.Clean(filepath.FromSlash(value)), want)
		})
		if !named {
			t.Errorf("the %s call reads %s; want the announced path %s",
				call.Name, call.Arguments, want)
		}
	}
}

// toolCallArguments is a tool call's arguments decoded from the JSON the model sent.
func toolCallArguments(t *testing.T, call stubllm.ToolCall) map[string]any {
	t.Helper()

	var args map[string]any
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		t.Fatalf("the %s call's arguments %s are not a JSON object: %v", call.Name, call.Arguments, err)
	}
	return args
}

// toolCallStrings is every string value among a tool call's decoded arguments.
func toolCallStrings(t *testing.T, call stubllm.ToolCall) []string {
	t.Helper()

	var out []string
	for _, value := range toolCallArguments(t, call) {
		if text, ok := value.(string); ok {
			out = append(out, text)
		}
	}
	return out
}
