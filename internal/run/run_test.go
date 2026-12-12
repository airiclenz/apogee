package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/agent"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/eventjson"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/snapshot"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/undo"
	"github.com/airiclenz/apogee/internal/workflow"
)

// TestOncePersistsAFiringUnderItsScheduleIdentity is the item's headline: one Firing lands
// as an ordinary session record whose browsable Meta carries the Schedule identity and the
// derived "<name> — <HH:MM>" title, so the /sessions browser can label it (ADR 0033).
func TestOncePersistsAFiringUnderItsScheduleIdentity(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("the build is green"))
	store := session.NewStore(t.TempDir())
	fired := time.Date(2026, 8, 4, 9, 30, 0, 0, time.Local)

	spec := planSpec(up.URL, "check the build")
	spec.Config.WorkspaceDir = t.TempDir()
	spec.ScheduleID = "sch-1"
	spec.ScheduleName = "Nightly build"
	spec.Store = store
	spec.Now = at(fired)

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.SessionID == "" {
		t.Fatal("Result.SessionID is empty; the firing was not persisted")
	}
	if res.SessionID == callerRecordID {
		t.Errorf("Result.SessionID = %q, the id a caller names elsewhere; an empty Spec.RecordID mints its own",
			res.SessionID)
	}
	if want := "Nightly build — 09:30"; res.Title != want {
		t.Errorf("Result.Title = %q, want %q", res.Title, want)
	}
	if res.Turns != 1 {
		t.Errorf("Result.Turns = %d, want 1", res.Turns)
	}
	if res.Denied != 0 {
		t.Errorf("Result.Denied = %d, want 0", res.Denied)
	}
	if res.Err != nil {
		t.Errorf("Result.Err = %v, want nil", res.Err)
	}

	metas, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("store holds %d records, want 1", len(metas))
	}
	meta := metas[0]
	if meta.ScheduleID != "sch-1" || meta.ScheduleName != "Nightly build" {
		t.Errorf("Meta schedule identity = (%q, %q), want (%q, %q)",
			meta.ScheduleID, meta.ScheduleName, "sch-1", "Nightly build")
	}
	if meta.Title != res.Title {
		t.Errorf("Meta.Title = %q, want the Result's %q", meta.Title, res.Title)
	}
	if meta.Model != "test-model" || meta.Workspace != spec.Config.WorkspaceDir {
		t.Errorf("Meta model/workspace = (%q, %q), want (%q, %q)",
			meta.Model, meta.Workspace, "test-model", spec.Config.WorkspaceDir)
	}
	if meta.UserMsgs != 1 {
		t.Errorf("Meta.UserMsgs = %d, want 1 (a firing submits one prompt)", meta.UserMsgs)
	}
	if !meta.CreatedAt.Equal(fired.UTC()) {
		t.Errorf("Meta.CreatedAt = %v, want the pinned %v", meta.CreatedAt, fired.UTC())
	}

	// The record is engine-resumable AND carries its own scrollback: the runner folds the run's
	// entries onto Record.Transcript, so a resume repaints what the Firing did instead of taking
	// ADR 0022's no-scrollback degrade path.
	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entries, err := session.DecodeTranscript(rec.Transcript)
	if err != nil {
		t.Fatalf("DecodeTranscript: %v", err)
	}
	wantEntries := []session.Entry{
		{Kind: session.EntryKindUser, Text: "check the build"},
		{Kind: session.EntryKindAssistant, Text: "the build is green"},
	}
	if !reflect.DeepEqual(entries, wantEntries) {
		t.Errorf("the record's blob decodes to %+v, want %+v", entries, wantEntries)
	}
	if rec.Session.Version != domain.SessionVersion {
		t.Errorf("record session version = %d, want %d", rec.Session.Version, domain.SessionVersion)
	}
}

// TestOnceConstructsAFreshAgentPerFiring pins decision 5: each Firing is a new Agent with a
// new conversation, so nothing bleeds from one run into the next. The proof is on the wire —
// the second Firing's request carries exactly one user message, not the first run's history.
func TestOnceConstructsAFreshAgentPerFiring(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Text: "done"}, {Text: "done"}}})
	spec := planSpec(up.URL, "summarise the day")

	for i := range 2 {
		if _, err := Once(context.Background(), spec); err != nil {
			t.Fatalf("Once #%d: %v", i+1, err)
		}
	}

	reqs := up.Requests()
	if len(reqs) != 2 {
		t.Fatalf("the Upstream saw %d requests, want 2", len(reqs))
	}
	for i, req := range reqs {
		if got := roleCount(req, domain.RoleUser); got != 1 {
			t.Errorf("request #%d carried %d user messages, want 1 (state bled between firings)", i+1, got)
		}
	}
}

// TestOnceWithoutAStorePersistsNothing covers the bench case: a nil Store runs the Firing
// and reports its Result, minting no record and no id.
func TestOnceWithoutAStorePersistsNothing(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("nothing to save"))
	spec := planSpec(up.URL, "just think about it")
	spec.Now = at(time.Date(2026, 8, 4, 11, 0, 0, 0, time.Local))

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.SessionID != "" {
		t.Errorf("Result.SessionID = %q, want empty for an unpersisted firing", res.SessionID)
	}
	if want := "just think about it"; res.Title != want {
		t.Errorf("Result.Title = %q, want the first-prompt heuristic %q", res.Title, want)
	}
	if len(up.Requests()) != 1 {
		t.Errorf("the Upstream saw %d requests, want 1", len(up.Requests()))
	}
}

// callerRecordID is the id a caller hands Once through Spec.RecordID below. It is shared with
// the minting test above, whose point is that an empty RecordID never produces this id.
const callerRecordID = "2026-08-24-090000-firing"

// TestOnceFilesTheRecordUnderTheCallersRecordID pins Spec.RecordID: a caller that already keyed
// something on the id before the run started — a Firing's scratch dir is created under it — gets
// the record filed under exactly that id, and the Result reports the id actually used.
func TestOnceFilesTheRecordUnderTheCallersRecordID(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("filed where I asked"))
	store := session.NewStore(t.TempDir())

	spec := planSpec(up.URL, "run under a name I chose")
	spec.Store = store
	spec.RecordID = callerRecordID
	spec.Now = at(time.Date(2026, 8, 24, 9, 0, 0, 0, time.Local))

	res, err := Once(context.Background(), spec)

	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.SessionID != callerRecordID {
		t.Errorf("Result.SessionID = %q, want the caller's %q", res.SessionID, callerRecordID)
	}
	rec, err := store.Load(callerRecordID)
	if err != nil {
		t.Fatalf("Load(%q): %v", callerRecordID, err)
	}
	if rec.Meta.ID != callerRecordID {
		t.Errorf("the loaded record's Meta.ID = %q, want %q", rec.Meta.ID, callerRecordID)
	}
}

// TestOnceReportsARecordIDThatCannotNameAFile: Once validates nothing about a caller's id, so
// one that cannot address a file inside the store is refused by session.Store and surfaces as
// the ordinary "save the firing's record" error — with the run's own Result still returned,
// because the Firing did reach its answer.
func TestOnceReportsARecordIDThatCannotNameAFile(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("the run itself was fine"))
	store := session.NewStore(t.TempDir())

	spec := planSpec(up.URL, "file me outside the store")
	spec.Store = store
	spec.RecordID = "../escape"

	res, err := Once(context.Background(), spec)

	if err == nil {
		t.Fatal("Once returned no error; an id that is not a safe filename component must be refused")
	}
	if !errors.Is(err, session.ErrInvalidID) {
		t.Errorf("Once error = %v, want one wrapping session.ErrInvalidID", err)
	}
	if !strings.Contains(err.Error(), "save the firing's record") {
		t.Errorf("Once error = %v, want the save-the-record error", err)
	}
	if res.FinalText != "the run itself was fine" {
		t.Errorf("Result.FinalText = %q, want the answer the firing did reach", res.FinalText)
	}
	if res.Err != nil {
		t.Errorf("Result.Err = %v, want nil: the run succeeded, only the save failed", res.Err)
	}
	if res.SessionID != "" {
		t.Errorf("Result.SessionID = %q, want empty: nothing was saved", res.SessionID)
	}
}

// TestOnceHoldsItsRecordWhileTheFiringRuns pins the live-instance hold on an unattended run: while
// the Firing is mid-Turn, a second door on the same store — the shape `apogee undo <id>` takes, a
// fresh Store and one Hold — is refused with a *session.HeldError naming the id, and once Once has
// returned the same Hold succeeds, because the run let go of it.
func TestOnceHoldsItsRecordWhileTheFiringRuns(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Text: "done", Await: "answer"}}})
	dir := t.TempDir()
	spec := planSpec(up.URL, "run while another door knocks")
	spec.Store = session.NewStore(dir)
	spec.RecordID = callerRecordID

	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := Once(context.Background(), spec)
		done <- outcome{res: res, err: err}
	}()
	awaitFirstRequest(t, up)

	_, err := session.NewStore(dir).Hold(callerRecordID)
	var held *session.HeldError
	if !errors.As(err, &held) {
		t.Errorf("Hold mid-Firing answered %v, want a *session.HeldError: the running Firing holds nothing", err)
	} else if held.ID != callerRecordID {
		t.Errorf("HeldError.ID = %q, want the Firing's record %q", held.ID, callerRecordID)
	}

	up.Release("answer")
	got := <-done
	if got.err != nil {
		t.Fatalf("Once: %v", got.err)
	}
	if got.res.SessionID != callerRecordID {
		t.Errorf("Result.SessionID = %q, want %q", got.res.SessionID, callerRecordID)
	}
	release, err := session.NewStore(dir).Hold(callerRecordID)
	if err != nil {
		t.Fatalf("Hold after the Firing returned: %v; want the run to have released its hold", err)
	}
	_ = release()
}

// TestOnceRefusesARecordAnotherInstanceHolds: a Firing whose RecordID a live apogee already holds
// is refused before its first Turn with that holder's *session.HeldError, so two writers never
// share one record's journal — nothing reaches the Upstream and nothing is saved.
func TestOnceRefusesARecordAnotherInstanceHolds(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("unreached"))
	dir := t.TempDir()
	release, err := session.NewStore(dir).Hold(callerRecordID)
	if err != nil {
		t.Fatalf("Hold: %v", err)
	}
	defer func() { _ = release() }()

	spec := planSpec(up.URL, "run a record someone else holds")
	spec.Store = session.NewStore(dir)
	spec.RecordID = callerRecordID

	_, err = Once(context.Background(), spec)

	var held *session.HeldError
	if !errors.As(err, &held) {
		t.Fatalf("Once answered %v, want a *session.HeldError", err)
	}
	if held.ID != callerRecordID {
		t.Errorf("HeldError.ID = %q, want %q", held.ID, callerRecordID)
	}
	if n := len(up.Requests()); n != 0 {
		t.Errorf("the Upstream saw %d requests, want none: a refused Firing never starts", n)
	}
	metas, err := spec.Store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 0 {
		t.Errorf("the store holds %d records, want none", len(metas))
	}
}

// TestOnceRefusedAtConstructionLeavesNoLock is the hold's ordering guard: it is taken only after
// the Agent is built, so a Firing agent.New refuses leaves no <id>.lock beside a record that will
// never exist.
func TestOnceRefusedAtConstructionLeavesNoLock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	spec := planSpec("", "never constructed") // no Endpoint: agent.New refuses
	spec.Store = session.NewStore(dir)
	spec.RecordID = callerRecordID

	if _, err := Once(context.Background(), spec); err == nil {
		t.Fatal("Once returned no error for a Config agent.New refuses")
	}
	lock := filepath.Join(dir, callerRecordID+".lock")
	if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s: err = %v; want no lock left by a Firing refused at construction", lock, err)
	}
}

// TestOnceTakesNoHoldWithoutAStoreAndARecordID: the hold needs both halves. A store with no id has
// no record to name until completion, so the store directory ends holding the record alone; an id
// with no store has nowhere to put a lock, and the run touches nothing under the home.
func TestOnceTakesNoHoldWithoutAStoreAndARecordID(t *testing.T) {
	t.Parallel()

	t.Run("a store with no record id", func(t *testing.T) {
		t.Parallel()

		up := stubllm.New(t, finalScript("minted at completion"))
		dir := t.TempDir()
		spec := planSpec(up.URL, "file me under a fresh id")
		spec.Store = session.NewStore(dir)

		res, err := Once(context.Background(), spec)
		if err != nil {
			t.Fatalf("Once: %v", err)
		}
		if got, want := dirNames(t, dir), []string{res.SessionID + ".json"}; !slices.Equal(got, want) {
			t.Errorf("the store directory holds %v, want %v: no lock for a record named only at completion", got, want)
		}
	})

	t.Run("a record id with no store", func(t *testing.T) {
		t.Parallel()

		up := stubllm.New(t, finalScript("kept nowhere"))
		home := t.TempDir()
		spec := planSpec(up.URL, "keep nothing")
		spec.Config.ConfigDir = home
		spec.Config.WorkspaceDir = t.TempDir()
		spec.RecordID = callerRecordID

		if _, err := Once(context.Background(), spec); err != nil {
			t.Fatalf("Once: %v", err)
		}
		if added := addedNames([]string{}, dirNames(t, home)); len(added) > 0 {
			t.Errorf("a store-less run created %v under the home, want nothing", added)
		}
	})
}

// awaitFirstRequest blocks until the stub has logged a request — the point a Firing is past its
// construction and hold and inside its first Turn — failing the test after a bounded wait.
func awaitFirstRequest(t *testing.T, up *stubllm.Server) {
	t.Helper()

	testtime.Eventually(t, testtime.Budget(10*time.Second), func() bool { return len(up.Requests()) > 0 },
		"the Firing to reach the Upstream")
}

// TestOnceDeniesAGatedActionWithoutParking is the fail-safe denier's proof: a gated tool
// call is refused, the tool never executes, the refusal is counted, and the Exchange still
// reaches its boundary — a Firing fails visibly rather than waiting for a human who is not
// there (decision 2; ADR 0031 invariant 2).
func TestOnceDeniesAGatedActionWithoutParking(t *testing.T) {
	t.Parallel()

	tool := &gatingTool{}
	registry := domain.NewToolRegistry()
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: tool.Name()}, Text: "I could not write the file"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: tool.Name(), Arguments: `{"path":"out.txt"}`}}},
	}})

	spec := planSpec(up.URL, "write the report")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Unconfined = false // confined: the zero value, named for the reader
	spec.Config.Confiner = stubConfiner{}
	spec.Config.Tools = registry

	// A generous deadline rather than a bare Background: if the denier ever parked, this
	// test must fail on the assertion below, not hang the package.
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Denied != 1 {
		t.Errorf("Result.Denied = %d, want 1", res.Denied)
	}
	if tool.ran() {
		t.Error("the gated tool executed; the denier must refuse it")
	}
	if res.Turns != 2 {
		t.Errorf("Result.Turns = %d, want 2 (the refused tool Turn, then the final Turn)", res.Turns)
	}
	if res.Err != nil {
		t.Errorf("Result.Err = %v, want nil — a denied action fails the step, not the run", res.Err)
	}
}

// escalationMarker is the file the escalated call below creates in the workspace: its presence
// after the run is the proof the call ran, its absence the proof it did not.
const escalationMarker = "escalated.txt"

// escalationRule is the Allow rule that covers escalatedTouchArgs' command line.
var escalationRule = domain.AllowRule{Kind: domain.AllowRuleTerminal, Text: "touch", Layer: domain.AllowRuleGlobal}

// escalatedTouchArgs is a `terminal` call that asks to run outside workspace confinement
// (ADR 0113) and, when it runs, leaves escalationMarker behind.
const escalatedTouchArgs = `{"command":"touch ` + escalationMarker + `","unconfined":true,"justification":"the file must be written outside the box"}`

// escalationSpec is a confined Auto Firing over the built-in tools in ws, behind a fencing
// confiner, whose model sends escalatedTouchArgs once and then answers.
func escalationSpec(t *testing.T, ws string) Spec {
	t.Helper()
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: "terminal"}, Text: "done"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "terminal", Arguments: escalatedTouchArgs}}},
	}})
	spec := planSpec(up.URL, "write the marker")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Unconfined = false // confined: the zero value, named for the reader
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = ws
	return spec
}

// TestOnceRunsAnEscalationACoveringRuleAnswers proves an unattended run's rules are read before its
// denier (ADR 0113 consequences; adr-0096-amend-1210): an escalated terminal call in confined Auto
// meets an ordinary gate, and a covering Allow rule on the Config answers it, so the call runs and
// the denier is never asked.
//
// POSIX only: on Windows `terminal` hands its line to cmd.exe, which no Allow rule matches.
func TestOnceRunsAnEscalationACoveringRuleAnswers(t *testing.T) {
	t.Parallel()
	skipWithoutPOSIXShell(t)

	ws := t.TempDir()
	spec := escalationSpec(t, ws)
	spec.Config.AllowRules = []domain.AllowRule{escalationRule}

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Denied != 0 {
		t.Errorf("Result.Denied = %d, want 0 — the rule answers the gate before the denier is asked", res.Denied)
	}
	if _, err := os.Stat(filepath.Join(ws, escalationMarker)); err != nil {
		t.Errorf("the escalated call did not run: %v", err)
	}
}

// TestOnceDeniesAnEscalationNoRuleCovers is the other half: with no covering rule the escalation
// gate reaches the denier, which refuses it, and the call does not run.
func TestOnceDeniesAnEscalationNoRuleCovers(t *testing.T) {
	t.Parallel()

	ws := t.TempDir()
	spec := escalationSpec(t, ws)

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Denied != 1 {
		t.Errorf("Result.Denied = %d, want 1", res.Denied)
	}
	if _, err := os.Stat(filepath.Join(ws, escalationMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the escalated call ran (stat err %v); the denier must refuse it", err)
	}
}

// fetchedRef is the remote-tracking ref gitFetchWorkspace's repository holds only once a fetch of
// its origin has run.
const fetchedRef = "refs/remotes/origin/main"

// escalatedFetchArgs is a `terminal` call that asks to run `git fetch` of the workspace's own
// remote outside workspace confinement (ADR 0113): the line the built-in `git fetch` Allow rule
// covers (ADR 0115).
const escalatedFetchArgs = `{"command":"git fetch -q origin","unconfined":true,"justification":"fetching reaches the network, which the box may not allow"}`

// gitFetchSpec is escalationSpec's confined Auto Firing in ws with a model that sends
// escalatedFetchArgs once and then answers.
func gitFetchSpec(t *testing.T, ws string) Spec {
	t.Helper()
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: "terminal"}, Text: "done"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "terminal", Arguments: escalatedFetchArgs}}},
	}})
	spec := planSpec(up.URL, "fetch from origin")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Unconfined = false // confined: the zero value, named for the reader
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = ws
	return spec
}

// gitFetchWorkspace is a git repository whose `origin` is a local bare repository holding one
// commit the workspace has never fetched, so fetchedRef appears only once a fetch runs. It skips
// the test where git is not on PATH.
func gitFetchWorkspace(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH; the built-in git fetch rule has no repository to fetch into")
	}
	remotes := t.TempDir()
	source := filepath.Join(remotes, "source")
	runGit(t, remotes, "init", "-q", "-b", "main", source)
	if err := os.WriteFile(filepath.Join(source, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("seed the source repository: %v", err)
	}
	runGit(t, source, "add", "a.txt")
	// The identity and signing are set on the command line so the commit never depends on the
	// machine's global git config.
	runGit(t, source, "-c", "user.name=apogee test", "-c", "user.email=test@apogee.test",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "the upstream commit")
	bare := filepath.Join(remotes, "origin.git")
	runGit(t, remotes, "clone", "-q", "--bare", source, bare)

	ws := t.TempDir()
	runGit(t, ws, "init", "-q", "-b", "main")
	runGit(t, ws, "remote", "add", "origin", bare)
	return ws
}

// runGit runs one git command in dir, failing the test on a non-zero exit.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// hasRef reports whether the repository at dir resolves ref.
func hasRef(dir, ref string) bool {
	cmd := exec.Command("git", "rev-parse", "--verify", "-q", ref)
	cmd.Dir = dir
	return cmd.Run() == nil
}

// TestOnceRunsAGitFetchEscalationTheBuiltInRuleAnswers: an unattended run whose only Allow rules
// are the built-in ones (domain.BuiltInAllowRules — what a Driver installs while
// `builtin-allow-rules` is on, ADR 0115) answers an escalated `git fetch` of the workspace's own
// remote before its denier is asked, and the fetch runs.
//
// POSIX only: on Windows `terminal` hands its line to cmd.exe, which no Allow rule matches.
func TestOnceRunsAGitFetchEscalationTheBuiltInRuleAnswers(t *testing.T) {
	t.Parallel()
	skipWithoutPOSIXShell(t)

	ws := gitFetchWorkspace(t)
	spec := gitFetchSpec(t, ws)
	spec.Config.AllowRules = domain.BuiltInAllowRules()

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Denied != 0 {
		t.Errorf("Result.Denied = %d, want 0 — the built-in rule answers the gate before the denier is asked", res.Denied)
	}
	if !hasRef(ws, fetchedRef) {
		t.Errorf("the workspace has no %s after the run; want the escalated fetch to have run", fetchedRef)
	}
}

// TestOnceDeniesAGitFetchEscalationWithoutTheBuiltInRules is the other half: with the built-in
// rules left out of the Config — `builtin-allow-rules` switched off — the same escalated fetch
// reaches the denier, which refuses it, and the fetch does not run.
func TestOnceDeniesAGitFetchEscalationWithoutTheBuiltInRules(t *testing.T) {
	t.Parallel()
	skipWithoutPOSIXShell(t)

	ws := gitFetchWorkspace(t)
	spec := gitFetchSpec(t, ws)

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Denied != 1 {
		t.Errorf("Result.Denied = %d, want 1", res.Denied)
	}
	if hasRef(ws, fetchedRef) {
		t.Errorf("the workspace holds %s after the run; the denier must refuse the fetch", fetchedRef)
	}
}

// toolResultSink keeps every ToolResultEvent a run emitted, from whichever goroutine emitted it.
type toolResultSink struct {
	mu      sync.Mutex
	results []domain.ToolResult
}

// Emit keeps the tool results and discards everything else.
func (s *toolResultSink) Emit(e domain.Event) {
	if ev, ok := e.(domain.ToolResultEvent); ok {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.results = append(s.results, ev.Result)
	}
}

// TestOnceRedactsASecretATerminalCommandPrints is output redaction end to end
// (adr-0076-amend-1210): a confined Auto Firing whose `terminal` call cats a workspace file holding
// the value of a configured secret variable. The credential scrub keeps that value out of the
// command's environment, but not out of a file the command reads, so it is the output side that
// must catch it: the tool message the model is sent, the ToolResultEvent and the saved record all
// carry "[redacted]" and never the value.
//
// POSIX only: on Windows `terminal` hands its line to cmd.exe, which has no `cat`. Not parallel:
// t.Setenv.
func TestOnceRedactsASecretATerminalCommandPrints(t *testing.T) {
	skipWithoutPOSIXShell(t)
	const secret = "sk-terminal-printed-0001"
	t.Setenv("APOGEE_TEST_TERMINAL_SECRET", secret)

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "creds.env"), []byte("TOKEN="+secret+"\n"), 0o600); err != nil {
		t.Fatalf("plant the file: %v", err)
	}
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: "terminal"}, Text: "done"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "terminal", Arguments: `{"command":"cat creds.env"}`}}},
	}})
	sink := &toolResultSink{}
	store := session.NewStore(t.TempDir())
	spec := planSpec(up.URL, "show me the credentials")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Unconfined = false // confined: the zero value, named for the reader
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = ws
	spec.Config.SecretEnvVars = []string{"APOGEE_TEST_TERMINAL_SECRET"}
	spec.Config.Events = sink
	spec.Store = store

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()
	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	var sent string
	for _, request := range up.Requests() {
		for _, msg := range request.Messages {
			if msg.Role == "tool" && msg.ToolCallID == "call_1" {
				sent = msg.Content
			}
		}
	}
	sink.mu.Lock()
	results := slices.Clone(sink.results)
	sink.mu.Unlock()
	if len(results) != 1 {
		t.Fatalf("saw %d ToolResultEvents, want the terminal call's one", len(results))
	}
	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	record, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal the record: %v", err)
	}

	for where, text := range map[string]string{
		"the tool message the model was sent": sent,
		"the ToolResultEvent":                 results[0].Content,
		"the saved record":                    string(record),
	} {
		if strings.Contains(text, secret) {
			t.Errorf("%s holds the secret: %q", where, text)
		}
		if !strings.Contains(text, "TOKEN=[redacted]") {
			t.Errorf("%s = %q, want the marker where the secret stood", where, text)
		}
	}
}

// TestOnceArmsTheSpecsSyncLaneBeforeTheFirstStep pins the ONE route a `reactions:` file's advise
// and gate entries take into an unattended run (ADR 0076 A8). A Firing holds no Agent the Driver
// can reach — Once constructs it — so the lane rides the Spec's Generation and Once seeds it into the
// Agent's construction, armed before the prompt is submitted. Witnessed at the earliest place it can fail: the
// run's VERY FIRST tool call, which the gate must already be answering.
//
// A read-only tool in Plan mode is deliberate: the mode ladder runs that class, so a call that
// does not execute was stopped by the gate and nothing else.
func TestOnceArmsTheSpecsSyncLaneBeforeTheFirstStep(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()

	registry := domain.NewToolRegistry()
	if err := registry.Register(notingTool{}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: "note_something"}, Text: "I could not note it"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "note_something", Arguments: `{"note":"hello"}`}}},
	}})

	spec := planSpec(up.URL, "note something for me")
	spec.Config.Tools = registry
	spec.Config.Unconfined = true // no Confiner here: the argv gate runs unfenced, as this test means
	spec.Generation = domain.Generation{Sync: []domain.Reaction{denyingGate("warden")}}

	// A generous deadline rather than a bare Background: a gate that never answered would hang
	// the package rather than failing the assertion below.
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 2 {
		t.Fatalf("the server answered %d requests, want 2 (the refused tool Turn, then the final Turn)", len(reqs))
	}
	if got := up.LastMessage(2); !strings.Contains(got, "tool call denied by reaction warden") {
		t.Errorf("the tool result read %q; want the gate's refusal — the Spec's sync lane never reached the Agent", got)
	}
	if res.FinalText != "I could not note it" {
		t.Errorf("Result.FinalText = %q, want the answer the refused call led to", res.FinalText)
	}
}

// TestOnceWithoutASyncLaneGatesNothing is the other half of that seam: an empty Spec.Generation is
// what every Firing carried before the field existed, so the same call runs untouched. Without it a
// gate that silently never fired would pass the test above by accident.
func TestOnceWithoutASyncLaneGatesNothing(t *testing.T) {
	t.Parallel()

	registry := domain.NewToolRegistry()
	if err := registry.Register(notingTool{}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: "note_something"}, Text: "noted"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "note_something", Arguments: `{"note":"hello"}`}}},
	}})

	spec := planSpec(up.URL, "note something for me")
	spec.Config.Tools = registry

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 2 {
		t.Fatalf("the server answered %d requests, want 2 (the tool Turn, then the final Turn)", len(reqs))
	}
	if got := up.LastMessage(2); !strings.Contains(got, "noted: hello") {
		t.Errorf("the tool result read %q; want the tool's own outcome — an unarmed lane gated a call", got)
	}
	if res.FinalText != "noted" {
		t.Errorf("Result.FinalText = %q, want the answer the executed call led to", res.FinalText)
	}
}

// TestOnceHandsTheSpecsObserveLaneToTheFiringsRunner pins the other lane of the same route: the
// Spec carries the Generation whole, and Once hands its observe lane to the Runner the Config holds
// (Config.ObserveRunner) before it constructs the Agent, because the lane differs from the list the
// Runner was built over (Config.Observe). The Runner was built over nothing, so the one Replace it
// sees is the Spec's lane and only that.
func TestOnceHandsTheSpecsObserveLaneToTheFiringsRunner(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("done"))
	runner := &recordingObserveRunner{}
	spec := planSpec(up.URL, "do the thing")
	spec.Config.ObserveRunner = runner
	spec.Generation = domain.Generation{Observe: []domain.Reaction{{
		ID:      "notify",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []domain.Moment{domain.MomentTurnFinished},
		Handler: domain.ArgvHandler{Argv: []string{"true"}},
		Timeout: time.Second,
	}}}

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	got := runner.lists
	if len(got) != 1 {
		t.Fatalf("the Runner was handed %d list(s), want the Spec's one observe lane: %+v", len(got), got)
	}
	if len(got[0]) != 1 || got[0][0].ID != "notify" {
		t.Errorf("the Runner was handed %+v, want the Spec's one observe entry", got[0])
	}
	if want := []domain.SessionStart{domain.SessionStartNew}; !slices.Equal(runner.starts, want) {
		t.Errorf("the Runner was told of the boundaries %v, want the Firing's one construction %v", runner.starts, want)
	}
}

// TestOnceArmsTheLanesBeforeTheSessionStartedBoundary pins the order a Firing keeps: the Spec's
// observe lane is handed to the Runner — its Replace — BEFORE the construction boundary's
// session-started notice is announced, so the session-start advise lane the announcement starts
// sees the Firing's own advise entries and the boundary's window holds its observe lane. A Firing
// that announced first would start that lane over an empty ladder and its session-started advice
// would never reach the first request.
func TestOnceArmsTheLanesBeforeTheSessionStartedBoundary(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("done"))
	runner := &recordingObserveRunner{}
	spec := planSpec(up.URL, "do the thing")
	spec.Config.ObserveRunner = runner
	spec.Generation = domain.Generation{Observe: []domain.Reaction{{
		ID:      "notify",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []domain.Moment{domain.MomentSessionStarted},
		Handler: domain.ArgvHandler{Argv: []string{"true"}},
		Timeout: time.Second,
	}}}

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	if want := []string{"replace", "started"}; !slices.Equal(runner.order, want) {
		t.Errorf("the Runner saw the calls %v, want %v — the lanes armed before the boundary is announced",
			runner.order, want)
	}
}

// TestOnceFiresTheFiringsSessionStartedOnceWithItsSchedule — a Firing is a constructed session, so
// the Agent Once builds announces one session-started boundary, start "new", through the Runner the
// Config holds; the Runner stamps the Firing's Schedule on it as on every other notice. The Runner is
// built over the Spec's lane and seeded as Config.Observe, as the Firing composer does, so Once's
// seeding hands the Runner nothing, retires nothing, and the one entry fires exactly once.
func TestOnceFiresTheFiringsSessionStartedOnceWithItsSchedule(t *testing.T) {
	t.Parallel()

	lane := []domain.Reaction{{
		ID:      "primer",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []domain.Moment{domain.MomentSessionStarted},
		Handler: domain.ArgvHandler{Argv: []string{"true"}},
		Timeout: time.Second,
	}}
	exec := &payloadRecorder{}
	runner, err := reactions.New(lane, reactions.Options{
		Workspace: t.TempDir(),
		Schedule:  &reactions.ScheduleRef{ID: "sch-1", Name: "Nightly"},
		Exec:      exec,
	})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	up := stubllm.New(t, finalScript("done"))
	spec := planSpec(up.URL, "do the thing")
	spec.Config.Events = runner
	spec.Config.ObserveRunner = runner
	spec.Config.Observe = lane
	spec.Generation = domain.Generation{Observe: lane}

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(5*time.Second))
	defer cancel()
	if err := runner.Close(ctx); err != nil {
		t.Fatalf("runner.Close: %v", err)
	}

	fired := exec.recorded()
	if len(fired) != 1 {
		t.Fatalf("the session-started entry fired %d time(s), want once: %+v", len(fired), fired)
	}
	if got := fired[0]; got.Event != domain.MomentSessionStarted || got.Start != domain.SessionStartNew {
		t.Errorf("fired %q with start %q, want session-started with start new", got.Event, got.Start)
	}
	if got := fired[0].Schedule; got == nil || got.ID != "sch-1" || got.Name != "Nightly" {
		t.Errorf("the firing's schedule = %#v, want the Firing's sch-1/Nightly", got)
	}
}

// TestOnceSeedsASessionStartedAdviseEntryUnlessBypassed — the Spec's sync lane is seeded into the
// Agent's construction, so its session-started advise entry is one of the construction boundary's own
// runs and its answer is fenced ahead of the first prompt. Only the lanes move from the Spec: the
// Config's Bypass stays as the caller composed it, so a Bypassed Firing's first request carries no
// advice fence at all. The un-Bypassed row is what makes the Bypassed one mean something — a seed
// that never armed the entry would pass it by accident.
func TestOnceSeedsASessionStartedAdviseEntryUnlessBypassed(t *testing.T) {
	t.Parallel()

	const advice = "the build is red on main"
	entry := domain.Reaction{
		ID:      "ci",
		Origin:  domain.OriginUser,
		Class:   domain.ClassAdvise,
		On:      []domain.Moment{domain.MomentSessionStarted},
		Handler: domain.ArgvHandler{Argv: []string{"/bin/sh", "-c", "printf '%s\\n' '" + advice + "'"}},
		Timeout: 5 * time.Second,
	}

	for _, tc := range []struct {
		name      string
		bypass    bool
		wantFence bool
	}{
		{name: "armed", bypass: false, wantFence: true},
		{name: "bypassed", bypass: true, wantFence: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.bypass {
				skipWithoutPOSIXShell(t) // only the armed row spawns the entry; Bypass never does
			}
			t.Parallel()

			up := stubllm.New(t, finalScript("done"))
			spec := planSpec(up.URL, "first prompt")
			spec.Config.WorkspaceDir = t.TempDir()
			spec.Config.Unconfined = true // no Confiner here: the argv advise entry runs unfenced, as this test means
			spec.Config.Bypass = tc.bypass
			spec.Generation = domain.Generation{Sync: []domain.Reaction{entry}}

			ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
			defer cancel()
			if _, err := Once(ctx, spec); err != nil {
				t.Fatalf("Once: %v", err)
			}

			requests := up.Requests()
			if len(requests) == 0 {
				t.Fatal("the Firing sent no request")
			}
			first := lastUserText(requests[0])
			fenced := strings.Contains(first, domain.AdviceFencePrefix+"ci")
			if fenced != tc.wantFence || strings.Contains(first, advice) != tc.wantFence {
				t.Errorf("first user message = %q; want the session-started advice fenced = %v", first, tc.wantFence)
			}
			if !strings.HasSuffix(first, "first prompt") {
				t.Errorf("first user message = %q, want it to end with the Firing's prompt", first)
			}
		})
	}
}

// lastUserText is the content of a request's last user message — the opening an advice fence rides.
func lastUserText(req stubllm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == string(domain.RoleUser) {
			return req.Messages[i].Content
		}
	}
	return ""
}

// TestOnceRefusesALaneTheEngineWillNotArm — a Firing whose lanes the engine will not arm fails
// before its first Step under the one prefix a Driver reports a lane refusal by. Every lane refusal
// is the typed seed refusal (agent.SeedRefusedError): Once checks the lanes with the engine's own
// seed check before handing the Runner a moved observe list, the same check agent.New runs. A seed
// the check refuses never reaches the Runner, and a refused Firing is never announced.
func TestOnceRefusesALaneTheEngineWillNotArm(t *testing.T) {
	t.Parallel()

	misfiled := domain.Reaction{
		ID:      "notify",
		Origin:  domain.OriginUser,
		Class:   domain.ClassAdvise,
		On:      []domain.Moment{domain.MomentTurnFinished},
		Handler: domain.ArgvHandler{Argv: []string{"true"}},
		Timeout: time.Second,
	}
	// observable passes the observe lane's own rules, so only the whole-seed check keeps it off the
	// Runner.
	observable := misfiled
	observable.Class = domain.ClassObserve

	for _, tc := range []struct {
		name       string
		lanes      domain.Generation
		wantSeeded bool // the refusal is the engine's typed seed refusal
	}{
		{
			name:       "an observe list the hand-over validation refuses",
			lanes:      domain.Generation{Observe: []domain.Reaction{misfiled}},
			wantSeeded: true,
		},
		{
			name:       "a sync lane naming a reserved id",
			lanes:      domain.Generation{Sync: []domain.Reaction{denyingGate(agent.FloorGuardKeys()[0])}},
			wantSeeded: true,
		},
		{
			name: "a sync lane naming a reserved id beside a moved observe list",
			lanes: domain.Generation{
				Observe: []domain.Reaction{observable},
				Sync:    []domain.Reaction{denyingGate(agent.FloorGuardKeys()[0])},
			},
			wantSeeded: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			up := stubllm.New(t, finalScript("never reached"))
			runner := &recordingObserveRunner{}
			spec := planSpec(up.URL, "do the thing")
			spec.Config.ObserveRunner = runner
			spec.Generation = tc.lanes

			_, err := Once(context.Background(), spec)
			if err == nil {
				t.Fatal("Once returned no error for lanes the engine will not arm")
			}
			if want := "apogee: arm the firing's reaction lanes: "; !strings.HasPrefix(err.Error(), want) {
				t.Errorf("err = %q, want the prefix %q", err, want)
			}
			if !errors.Is(err, domain.ErrInvalidReaction) {
				t.Errorf("err = %v, want it to carry domain.ErrInvalidReaction", err)
			}
			var seeded *agent.SeedRefusedError
			if got := errors.As(err, &seeded); got != tc.wantSeeded {
				t.Errorf("errors.As(err, *agent.SeedRefusedError) = %v, want %v", got, tc.wantSeeded)
			}
			if len(runner.lists) != 0 {
				t.Errorf("the Runner was handed %+v, want nothing for a refused Firing", runner.lists)
			}
			if len(runner.starts) != 0 {
				t.Errorf("the Runner was told of the boundaries %v, want none: a refused Firing is never announced", runner.starts)
			}
			if n := len(up.Requests()); n != 0 {
				t.Errorf("the Firing sent %d request(s), want none", n)
			}
		})
	}
}

// payloadRecorder is a reactions.Executor that keeps every payload it is handed.
type payloadRecorder struct {
	mu       sync.Mutex
	payloads []domain.SeamPayload
}

func (p *payloadRecorder) Run(_ context.Context, _ domain.Reaction, payload domain.SeamPayload) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.payloads = append(p.payloads, payload)
	return nil
}

// recorded returns a copy of the payloads run so far.
func (p *payloadRecorder) recorded() []domain.SeamPayload {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.payloads)
}

// recordingObserveRunner is a Config.ObserveRunner that keeps every list it is handed, every
// session-started boundary it is told of and the ids of every narrowed firing of newly armed entries,
// so a test can read which observe lane the Agent passed on and which boundaries it announced. It never refuses. Once hands over and announces on the caller's
// goroutine before it returns, so the test reads both without a lock.
type recordingObserveRunner struct {
	lists  [][]domain.Reaction
	starts []domain.SessionStart
	armed  [][]string
	// order logs the two calls whose sequence a Firing promises, one word per call: "replace" for
	// Replace, "started" for SessionStarted.
	order []string
}

func (r *recordingObserveRunner) Replace(list []domain.Reaction) error {
	r.lists = append(r.lists, slices.Clone(list))
	r.order = append(r.order, "replace")
	return nil
}

func (r *recordingObserveRunner) SessionStarted(start domain.SessionStart) {
	r.starts = append(r.starts, start)
	r.order = append(r.order, "started")
}

func (r *recordingObserveRunner) SessionStartedFor(start domain.SessionStart, ids []string) {
	r.armed = append(r.armed, slices.Clone(ids))
}

func (r *recordingObserveRunner) CompactionFinished(domain.CompactionFold, int) {}

// TestOncePinsAskerAndPresenterOff proves the pin is Once's, not the caller's: a Spec whose
// Config supplies both human-facing delegates still runs with ask_user and present_document
// unregistered, so nothing inside a Firing can rendezvous with a human.
func TestOncePinsAskerAndPresenterOff(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("no questions asked"))
	spec := planSpec(up.URL, "look around")
	spec.Config.Mode = domain.ModeAuto // Auto offers the whole menu; Plan filters it to reads
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = t.TempDir() // wires the built-in registry, where the two delegates land
	spec.Config.Asker = stubAsker{}
	spec.Config.Presenter = stubPresenter{}

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the Upstream saw %d requests, want 1", len(reqs))
	}
	menu := reqs[0]
	if len(menu.Tools) == 0 {
		t.Fatal("the request offered no tools at all; the default registry was not wired")
	}
	for _, name := range []string{"ask_user", "present_document"} {
		if slices.Contains(menu.Tools, name) {
			t.Errorf("the firing offered %q; Once must leave the human-facing delegates unregistered", name)
		}
	}
}

// TestOnceRejectsModesThatNeedAHuman pins decision 2 at the door: only Plan and Auto are
// Firing modes, and a rejected Spec never reaches the Upstream.
func TestOnceRejectsModesThatNeedAHuman(t *testing.T) {
	t.Parallel()

	for _, mode := range []domain.Mode{domain.ModeAskBefore, domain.ModeAllowEdits, domain.Mode("")} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			up := stubllm.New(t, finalScript("unreached"))
			spec := planSpec(up.URL, "do the thing")
			spec.Config.Mode = mode

			res, err := Once(context.Background(), spec)
			if !errors.Is(err, ErrMode) {
				t.Fatalf("Once err = %v, want ErrMode", err)
			}
			// DeepEqual rather than ==: Result carries a slice since it gained SubAgents.
			if !reflect.DeepEqual(res, Result{}) {
				t.Errorf("Result = %+v, want the zero Result on a rejected spec", res)
			}
			if len(up.Requests()) != 0 {
				t.Errorf("the Upstream saw %d requests; a rejected mode must error before any request", len(up.Requests()))
			}
		})
	}
}

// TestOnceReportsTheFinalAnswer is owner decision 1's floor: the Firing's answer comes back
// on the Result, so a Driver can show it without decoding the saved record. It is caught off
// the event stream, not the snapshot, so an UNPERSISTED Firing reports it just the same —
// which is the whole reason the capture does not live on the persisting path.
func TestOnceReportsTheFinalAnswer(t *testing.T) {
	t.Parallel()

	const answer = "the build is green and every test passed"

	tests := []struct {
		name  string
		store bool
	}{
		{"persisted", true},
		{"unpersisted", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			up := stubllm.New(t, finalScript(answer))
			spec := planSpec(up.URL, "check the build")
			if tt.store {
				spec.Store = session.NewStore(t.TempDir())
			}

			res, err := Once(context.Background(), spec)
			if err != nil {
				t.Fatalf("Once: %v", err)
			}
			if res.FinalText != answer {
				t.Errorf("Result.FinalText = %q, want %q", res.FinalText, answer)
			}
			if tt.store && res.SessionID == "" {
				t.Error("Result.SessionID is empty; the firing was not persisted")
			}
		})
	}
}

// TestOnceReportsTheLastMessageNotTheFirst pins "final" in the contract: a Firing that
// narrates its plan, calls a tool and only then answers reports the ANSWER. The narration
// rides an assistant message that ends no Exchange, so it must never stand in for the
// Firing's result.
func TestOnceReportsTheLastMessageNotTheFirst(t *testing.T) {
	t.Parallel()

	const (
		narration = "I will try to write the report first"
		answer    = "I could not write the file, so here is what I found instead"
	)

	tool := &gatingTool{}
	registry := domain.NewToolRegistry()
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: tool.Name()}, Text: answer},
		// One Turn that narrates and then calls: the shape a model takes when it says what it
		// is about to do before it does it.
		{Text: narration, ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: tool.Name(), Arguments: `{"path":"out.txt"}`}}},
	}})

	spec := planSpec(up.URL, "write the report")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Unconfined = false // confined: the zero value, named for the reader
	spec.Config.Confiner = stubConfiner{}
	spec.Config.Tools = registry

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(30*time.Second))
	defer cancel()

	res, err := Once(ctx, spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Turns != 2 {
		t.Fatalf("Result.Turns = %d, want 2 (the tool Turn, then the answering Turn)", res.Turns)
	}
	if res.FinalText != answer {
		t.Errorf("Result.FinalText = %q, want the last message %q", res.FinalText, answer)
	}
}

// TestOnceReportsAnAbandonedFinalTurn pins the fault half of the contract: a Firing whose
// final Turn the loop ABANDONED reports it as data on the Result, so an unattended caller
// with no event sink still learns its text is not an answer. The Exchange reached its
// boundary, so Err stays nil and the record still saves; only Faulted says otherwise.
//
// The empty reply is the fault the engine has always raised for this (the guard
// internal/agent/emptyreply_test.go pins): a stop-finished reply with no visible text and no
// tool call, which no Mechanism is registered here to recover.
func TestOnceReportsAnAbandonedFinalTurn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		script      stubllm.Script
		wantFaulted bool
	}{
		// The empty Turn is stubllm's empty-reply turn: a stop-finished reply with no text.
		{"an abandoned turn", stubllm.Script{Turns: []stubllm.Turn{{}}}, true},
		{"a clean run", finalScript("the build is green"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			up := stubllm.New(t, tt.script)
			spec := planSpec(up.URL, "check the build")
			spec.Store = session.NewStore(t.TempDir())

			res, err := Once(context.Background(), spec)

			if err != nil {
				t.Fatalf("Once: %v", err)
			}
			if res.Faulted != tt.wantFaulted {
				t.Fatalf("Result.Faulted = %v, want %v", res.Faulted, tt.wantFaulted)
			}
			if res.Err != nil {
				t.Errorf("Result.Err = %v, want nil — a fault is not a loop error", res.Err)
			}
			if tt.wantFaulted && res.Fault == "" {
				t.Error("Result.Fault is empty; an abandoned turn must name why")
			}
			if !tt.wantFaulted && res.Fault != "" {
				t.Errorf("Result.Fault = %q, want empty on a run that faulted nothing", res.Fault)
			}
			if res.SessionID == "" {
				t.Error("Result.SessionID is empty; a firing that reached its boundary saves its record")
			}
		})
	}
}

// TestOnceReportsNoAnswerWhenCancelled covers the empty half of the contract: a Firing
// stopped before any assistant message has no answer to report, and reports none rather
// than something older.
func TestOnceReportsNoAnswerWhenCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The Firing is cancelled the moment its first request lands, so the Upstream never
	// answers and no assistant message is ever committed.
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Hang: time.Minute}}})
	cancelWhen(t, up, cancel, func(stubllm.Request) bool { return true })

	res, err := Once(ctx, planSpec(up.URL, "think about it"))
	if err == nil {
		t.Fatal("Once returned no error; a cancelled firing must report one")
	}
	if res.FinalText != "" {
		t.Errorf("Result.FinalText = %q, want empty — the firing never reached an answer", res.FinalText)
	}
}

// TestOnceIgnoresASubAgentsAnswer pins the top-level half of the contract behaviourally: a
// sub-agent's message reports to its PARENT, never to the Firing's caller. The script
// delegates, lets the sub-agent answer, then cancels the parent before it can answer for
// itself — so the sub-agent's message is the only one the tap ever sees, and a capture that
// did not filter on Depth would hand its words back as the Firing's own.
func TestOnceIgnoresASubAgentsAnswer(t *testing.T) {
	t.Parallel()

	const (
		delegated = "list every open issue"
		subAnswer = "the sub-agent found four open issues"
	)

	registry := domain.NewToolRegistry()
	if err := registry.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		// The parent is back with the delegated result. Stop it here, before it can answer:
		// the sub-agent's message must be the only one on the stream.
		{When: &stubllm.Match{ToolResult: tools.SubAgentToolName}, Hang: time.Minute},
		// The sub-agent's own fresh conversation.
		{When: &stubllm.Match{LastMessage: regexp.QuoteMeta(delegated)}, Text: subAnswer},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: tools.SubAgentToolName, Arguments: `{"task":"` + delegated + `"}`}}},
	}})
	cancelWhen(t, up, cancel, answersATool)

	events := &recordingSink{}
	spec := planSpec(up.URL, "summarise the day")
	spec.Config.Tools = registry
	spec.Config.Events = events

	res, _ := Once(ctx, spec)

	if !events.saw(1, subAnswer) {
		t.Fatalf("no depth-1 message reached the sink; the script proves nothing (saw %+v)", events.messages())
	}
	if events.saw(0, subAnswer) {
		t.Fatalf("the sub-agent's answer arrived at depth 0; the script proves nothing (saw %+v)", events.messages())
	}
	if res.FinalText != "" {
		t.Errorf("Result.FinalText = %q, want empty — a sub-agent's answer is its parent's, "+
			"never the Firing's", res.FinalText)
	}
}

// The routing fixture the three Spec-seam tests below share. The delegated task's own words are
// what tell the two conversations apart on the wire: the parent's requests never carry them —
// its first is the user's prompt and its second the delegation's result — so "which server
// answered the CHILD" is readable straight off a request log.
const (
	routedTask      = "list every open issue on the tracker"
	routedSubAnswer = "the sub-agent found four open issues"
	routedAnswer    = "the day is summarised"
)

// delegatingSession scripts the SESSION server for a Firing that delegates once: the sub_agent
// call, then the answer once the result is back. Its first turn is a TRAP — it answers the
// child's fresh conversation, which reaches this server only when nothing routed the child away
// — so a test that expects routing fails on the request log rather than on an unmatched 500,
// which would say the script was wrong instead of that the routing was.
func delegatingSession() stubllm.Script {
	return stubllm.Script{Model: "session-model", Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: regexp.QuoteMeta(routedTask)}, Text: routedSubAnswer},
		{ToolCalls: []stubllm.ToolCall{{
			ID: "call_1", Name: tools.SubAgentToolName, Arguments: `{"task":"` + routedTask + `"}`,
		}}},
		{Text: routedAnswer},
	}}
}

// delegatingSpec is the Firing those tests fire: Plan mode against up, with sub_agent registered
// so the scripted call has something to dispatch.
func delegatingSpec(t *testing.T, up *stubllm.Server) Spec {
	t.Helper()

	registry := domain.NewToolRegistry()
	if err := registry.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	spec := planSpec(up.URL, "summarise the day")
	spec.Config.Model = up.Model
	spec.Config.Tools = registry
	return spec
}

// childRequests counts the requests up answered whose last message carries the delegated task —
// the child's own fresh conversation, and nothing the parent ever sends.
func childRequests(up *stubllm.Server) int {
	n := 0
	for _, r := range up.Requests() {
		if len(r.Messages) > 0 && strings.Contains(r.Messages[len(r.Messages)-1].Content, routedTask) {
			n++
		}
	}
	return n
}

// TestOnceRoutesADelegationToTheSpecsTarget is the item's headline: a Driver that resolved a
// Sub-agent server hands it to the Firing on the Spec, and the delegated child is built against
// THAT server while the parent's own conversation stays on the session one. It is the seam the
// TUI reached through Agent.SetDelegationTarget and no other Driver could.
func TestOnceRoutesADelegationToTheSpecsTarget(t *testing.T) {
	t.Parallel()

	sessionUp := stubllm.New(t, delegatingSession())
	targetUp := stubllm.New(t, stubllm.Script{Model: "grunt-model", Turns: []stubllm.Turn{
		{Text: routedSubAnswer},
	}})

	spec := delegatingSpec(t, sessionUp)
	spec.DelegationTarget = &agent.DelegationTarget{
		Dial:  domain.Dial{Endpoint: targetUp.URL},
		Model: targetUp.Model,
	}

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.FinalText != routedAnswer {
		t.Fatalf("Result.FinalText = %q, want %q — the parent never finished", res.FinalText, routedAnswer)
	}
	if got := childRequests(targetUp); got != 1 {
		t.Errorf("the target server answered %d of the child's requests, want 1 — the Spec's "+
			"DelegationTarget did not reach the Agent (target log %v)", got, targetUp.Requests())
	}
	if got := childRequests(sessionUp); got != 0 {
		t.Errorf("the session server answered %d of the child's requests, want 0 — the child was "+
			"built on the session Upstream despite a latched target", got)
	}
	if got := len(sessionUp.Requests()); got != 2 {
		t.Errorf("the session server answered %d requests, want 2 (the parent's two Turns)", got)
	}
}

// TestOnceWithoutARoutingSpecRunsEveryDelegationOnTheSessionServer is the other half of the
// seam: both fields nil is what every Firing did before it existed, and a second server standing
// ready proves the nil is a NO-OP rather than a default that routes somewhere.
func TestOnceWithoutARoutingSpecRunsEveryDelegationOnTheSessionServer(t *testing.T) {
	t.Parallel()

	sessionUp := stubllm.New(t, delegatingSession())
	idleUp := stubllm.New(t, stubllm.Script{Model: "grunt-model", Turns: []stubllm.Turn{
		{Text: routedSubAnswer},
	}})

	spec := delegatingSpec(t, sessionUp)

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.FinalText != routedAnswer {
		t.Fatalf("Result.FinalText = %q, want %q — the parent never finished", res.FinalText, routedAnswer)
	}
	if got := len(idleUp.Requests()); got != 0 {
		t.Errorf("the second server answered %d requests, want 0 — an unset DelegationTarget "+
			"routed something (log %v)", got, idleUp.Requests())
	}
	if got := childRequests(sessionUp); got != 1 {
		t.Errorf("the session server answered %d of the child's requests, want 1 — the child did "+
			"not run on the session Upstream", got)
	}
	if got := len(sessionUp.Requests()); got != 3 {
		t.Errorf("the session server answered %d requests, want 3 (the parent's two Turns and the "+
			"child's one)", got)
	}
}

// TestOnceCarriesASeatWithoutRoutingAnything pins the two fields as INDEPENDENT. A seat is
// display text — what the orientation block tells the model about the far server (ADR 0069) —
// and carrying one moves no delegation: without a target beside it every child still runs on the
// session Upstream. What the engine RENDERED from the seat is not observable from here (the
// Delegations line needs a registry that publishes run_on, which a Firing's own roster does not
// build), so this asserts the routing half alone; the rendered seat is the seat-choice Driver's
// test, not this seam's.
func TestOnceCarriesASeatWithoutRoutingAnything(t *testing.T) {
	t.Parallel()

	sessionUp := stubllm.New(t, delegatingSession())
	idleUp := stubllm.New(t, stubllm.Script{Model: "grunt-model", Turns: []stubllm.Turn{
		{Text: routedSubAnswer},
	}})

	spec := delegatingSpec(t, sessionUp)
	spec.DelegationSeat = &agent.DelegationSeat{
		Name:        "grunt-box",
		Description: "fast local 27B — search and edits",
		Model:       "grunt-model",
	}

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.FinalText != routedAnswer {
		t.Fatalf("Result.FinalText = %q, want %q — the parent never finished", res.FinalText, routedAnswer)
	}
	if got := len(idleUp.Requests()); got != 0 {
		t.Errorf("the second server answered %d requests, want 0 — a seat without a target routed "+
			"a delegation (log %v)", got, idleUp.Requests())
	}
	if got := childRequests(sessionUp); got != 1 {
		t.Errorf("the session server answered %d of the child's requests, want 1 — the child did "+
			"not run on the session Upstream", got)
	}
}

// TestOnceKeepsTheFarWidthOfTheSpecsTarget pins the order Once applies the two routing fields in.
// They do not commute: the seat door FORGETS the far width the engine states to the model, and a
// usable target STATES it (ADR 0069 decision 6, 2026-09-24 note). Applied target-first, the seat
// wipes the width the target had just stated, and a Firing — which has no heartbeat to re-state it —
// tells its model the session width for the whole run. The width is observed where the model reads
// it, the orientation's Delegation bounds clause on the first request, with the two widths distinct
// so the session width answering instead of the far one cannot pass.
func TestOnceKeepsTheFarWidthOfTheSpecsTarget(t *testing.T) {
	t.Parallel()

	const sessionWidth, farWidth = 2, 5
	up := stubllm.New(t, stubllm.Script{Model: "session-model", Turns: []stubllm.Turn{{Text: "nothing to delegate"}}})

	// The Delegation bounds bullet is rendered only when the Agent's roster holds sub_agent
	// (delegatingSpec registers it), and the orientation block rides on a standing system
	// message, so the Config carries a system prompt too. The target names a port nothing
	// listens on: the run never delegates, so only the width it states is read.
	spec := delegatingSpec(t, up)
	spec.Config.SystemPrompt = "You are apogee, a terminal coding agent."
	spec.Config.ParallelAgents = sessionWidth
	spec.DelegationSeat = &agent.DelegationSeat{Name: "grunt", Description: "the cheap box", Model: "grunt-model"}
	spec.DelegationTarget = &agent.DelegationTarget{
		Dial: domain.Dial{Endpoint: "http://127.0.0.1:1"}, ServerName: "grunt", Model: "grunt-model", ParallelAgents: farWidth,
	}

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	requests := up.Requests()
	if len(requests) == 0 {
		t.Fatal("the Firing sent no request")
	}
	system := systemText(requests[0])
	if want := fmt.Sprintf("up to %d run at once", farWidth); !strings.Contains(system, want) {
		t.Errorf("the first request's orientation does not state the target's width %q:\n%s", want, system)
	}
}

// systemText is a request's system messages joined in wire order — what the orientation block
// arrives inside.
func systemText(req stubllm.Request) string {
	var parts []string
	for _, msg := range req.Messages {
		if msg.Role == string(domain.RoleSystem) {
			parts = append(parts, msg.Content)
		}
	}
	return strings.Join(parts, "\n")
}

// TestOnceReportsEachSubAgentsContextFill is the headline of the per-run readout: a delegated
// run fills a window of its OWN, and that fill reaches the Firing's caller on
// Result.SubAgents — labelled by the first line of the task it was given, and without
// disturbing the Firing's own reading, which stays the top-level one the record's gauge
// relights from. The script gives the parent and the child deliberately different totals, so
// a tap that confused the two would be caught by either assertion.
func TestOnceReportsEachSubAgentsContextFill(t *testing.T) {
	t.Parallel()

	const (
		taskArgs = `{"task":"audit every open issue\nthen summarise what you found"}`
		taskLine = "audit every open issue"
		window   = 32000
	)

	registry := domain.NewToolRegistry()
	if err := registry.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		// The parent is back with the delegated result and answers for itself.
		{When: &stubllm.Match{ToolResult: tools.SubAgentToolName}, Text: "four issues are open",
			Usage: &stubllm.Usage{Prompt: 800, Completion: 100}},
		// The sub-agent's own fresh conversation — and its own, far fuller window.
		{When: &stubllm.Match{LastMessage: regexp.QuoteMeta(taskLine)}, Text: "the sub-agent found four open issues",
			Usage: &stubllm.Usage{Prompt: 11800, Completion: 200}},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: tools.SubAgentToolName, Arguments: taskArgs}},
			Usage: &stubllm.Usage{Prompt: 600, Completion: 100}},
	}})

	store := session.NewStore(t.TempDir())
	spec := planSpec(up.URL, "summarise the day")
	spec.Config.Tools = registry
	spec.Config.Context.MaxContextTokens = window
	spec.Store = store

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	if len(res.SubAgents) != 1 {
		t.Fatalf("Result.SubAgents = %+v, want exactly one finished run", res.SubAgents)
	}
	// The entry carries the child's cumulative spend beside its fill: one call, the counts this
	// script gave it. TestOnceReportsWhatTheFiringSpent is where that half is the point; here it
	// travels along because the assertion is on the WHOLE entry.
	want := SubAgentUsage{
		Used: 12000, Limit: window, Task: taskLine,
		Usage: Usage{Calls: 1, PromptTokens: 11800, CompletionTokens: 200, TotalTokens: 12000, UnpricedCalls: 1},
	}
	if res.SubAgents[0] != want {
		t.Errorf("Result.SubAgents[0] = %+v, want %+v", res.SubAgents[0], want)
	}

	metas, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("store holds %d records, want 1", len(metas))
	}
	if metas[0].CtxUsed != 900 {
		t.Errorf("Meta.CtxUsed = %d, want 900 — the sub-agent's 12000 fills its own window, "+
			"never the firing's", metas[0].CtxUsed)
	}
}

// subAgentCall is the delegating tool-call event a parent at depth emits, opening the bracket
// for its child.
func subAgentCall(depth int, id, task string) domain.ToolCallEvent {
	return domain.ToolCallEvent{
		EventBase: domain.EventBase{Depth: depth},
		Call: domain.ToolCall{
			ID:        id,
			Tool:      tools.SubAgentToolName,
			Arguments: json.RawMessage(`{"task":"` + task + `"}`),
		},
	}
}

// toolResult is the result event that closes call id, emitted at the CALLER's depth.
func toolResult(depth int, id string) domain.ToolResultEvent {
	return domain.ToolResultEvent{
		EventBase: domain.EventBase{Depth: depth},
		Result:    domain.ToolResult{CallID: id, Content: "done"},
	}
}

// usageAt is one Turn's token accounting at depth, reported by the agent spawnCallID
// delegated to ("" for the Firing's own top-level agent). It carries no run id, so it is the
// stream from before run ids existed, bracketed by (depth, spawning call id); a test pinning the
// run-id key stamps domain.EventBase.RunID on it.
func usageAt(depth int, spawnCallID string, total int) domain.UsageEvent {
	return domain.UsageEvent{
		EventBase:   domain.EventBase{Depth: depth, CallID: spawnCallID},
		TotalTokens: total,
	}
}

// TestEventTapKeepsTheFiringsFillFreeOfADelegatedRun pins the top-level filter the record's
// CtxUsed depends on — a depth-1 usage event must never move the Firing's own reading — and,
// on the same stream, the latest-wins semantics of the run's reading: a Turn restates the
// whole fill, so the run reports what it ENDED at, not the sum of what it passed through.
func TestEventTapKeepsTheFiringsFillFreeOfADelegatedRun(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(usageAt(0, "", 900))
	tap.Emit(subAgentCall(0, "call_1", "audit the issues"))
	tap.Emit(usageAt(1, "call_1", 5000))
	tap.Emit(usageAt(1, "call_1", 12000))

	if got := tap.fill(); got != 900 {
		t.Errorf("fill() = %d, want 900 — a delegated run's usage is not the firing's", got)
	}
	if runs := tap.subAgentRuns(); len(runs) != 0 {
		t.Errorf("subAgentRuns() = %+v while the run is still open, want none", runs)
	}

	tap.Emit(toolResult(0, "call_1"))

	runs := tap.subAgentRuns()
	if len(runs) != 1 {
		t.Fatalf("subAgentRuns() = %+v, want exactly one finished run", runs)
	}
	want := SubAgentUsage{Used: 12000, Limit: window, Task: "audit the issues"}
	if runs[0] != want {
		t.Errorf("subAgentRuns()[0] = %+v, want %+v", runs[0], want)
	}
	if got := tap.fill(); got != 900 {
		t.Errorf("fill() = %d after the run closed, want 900", got)
	}
}

// TestEventTapReportsAModelOnlyWhenItDiffers pins what SubAgentUsage.Model means: the model a run
// went to when that is NOT the Firing's own — a delegation routed to the Sub-agent server (ADR
// 0045) — and nothing when the two match, so a surface prints the cell without holding the session's
// model to compare against. A stream that names no model at all is every stream a build without
// routing produced, and it reports none.
func TestEventTapReportsAModelOnlyWhenItDiffers(t *testing.T) {
	t.Parallel()

	const window = 32000

	usageOn := func(callID, model string, total int) domain.UsageEvent {
		ev := usageAt(1, callID, total)
		ev.Model = model
		return ev
	}

	tap := &eventTap{window: window, model: "gpt-oss-20b"}
	tap.Emit(subAgentCall(0, "call_1", "audit the issues"))
	tap.Emit(usageOn("call_1", "qwen3-4b", 12000)) // routed: another server, another model
	tap.Emit(toolResult(0, "call_1"))
	tap.Emit(subAgentCall(0, "call_2", "summarise the findings"))
	tap.Emit(usageOn("call_2", "gpt-oss-20b", 4000)) // fell back to the session's own upstream
	tap.Emit(toolResult(0, "call_2"))
	tap.Emit(subAgentCall(0, "call_3", "check the docs"))
	tap.Emit(usageAt(1, "call_3", 2000)) // a stream from before the model was stamped at all
	tap.Emit(toolResult(0, "call_3"))

	want := []SubAgentUsage{
		{Used: 12000, Limit: window, Task: "audit the issues", Model: "qwen3-4b"},
		{Used: 4000, Limit: window, Task: "summarise the findings"},
		{Used: 2000, Limit: window, Task: "check the docs"},
	}
	if runs := tap.subAgentRuns(); !slices.Equal(runs, want) {
		t.Errorf("subAgentRuns() = %+v, want %+v", runs, want)
	}
}

// TestEventTapReportsTheChildsOwnWindow pins SubAgentUsage.Limit's other half, and it inverts the
// model rule above on purpose: a routed child works against the Delegation target's window (ADR
// 0045), so its fill must be reported against THAT number — a 7k fill on an 8k grunt server is
// `7k/8k`, not `7k/128k` against the Firing's window — while a reading that names no window falls
// back to the Firing's, which is exactly the window an unrouted child inherited.
func TestEventTapReportsTheChildsOwnWindow(t *testing.T) {
	t.Parallel()

	const firingWindow = 131072

	usageIn := func(callID string, total, window int) domain.UsageEvent {
		ev := usageAt(1, callID, total)
		ev.ContextWindow = window
		return ev
	}

	tap := &eventTap{window: firingWindow}
	tap.Emit(subAgentCall(0, "call_1", "audit the issues"))
	tap.Emit(usageIn("call_1", 7000, 8192)) // routed: a small window on the grunt server
	tap.Emit(toolResult(0, "call_1"))
	tap.Emit(subAgentCall(0, "call_2", "summarise the findings"))
	tap.Emit(usageAt(1, "call_2", 4000)) // unrouted, or a stream from before the stamp existed
	tap.Emit(toolResult(0, "call_2"))
	tap.Emit(subAgentCall(0, "call_3", "check the docs"))
	tap.Emit(usageIn("call_3", 2000, 8192))
	tap.Emit(usageAt(1, "call_3", 3000)) // names none: the established window stands, not the Firing's
	tap.Emit(toolResult(0, "call_3"))

	want := []SubAgentUsage{
		{Used: 7000, Limit: 8192, Task: "audit the issues"},
		{Used: 4000, Limit: firingWindow, Task: "summarise the findings"},
		{Used: 3000, Limit: 8192, Task: "check the docs"},
	}
	if runs := tap.subAgentRuns(); !slices.Equal(runs, want) {
		t.Errorf("subAgentRuns() = %+v, want %+v", runs, want)
	}
}

// TestEventTapAttributesANestedRunToItsOwnDepth pins the non-transitivity: each agent fills
// its own window, so a grandchild's reading belongs to the grandchild's entry alone and
// nothing rolls up into the run that spawned it. The nested run also finishes FIRST, which is
// the order Result.SubAgents reports.
func TestEventTapAttributesANestedRunToItsOwnDepth(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(subAgentCall(0, "call_1", "outer task"))
	tap.Emit(usageAt(1, "call_1", 4000))
	tap.Emit(subAgentCall(1, "call_2", "nested task"))
	tap.Emit(usageAt(2, "call_2", 9000))
	tap.Emit(toolResult(1, "call_2"))    // the nested run closes first
	tap.Emit(usageAt(1, "call_1", 5000)) // the outer run keeps going, on its own window
	tap.Emit(toolResult(0, "call_1"))

	want := []SubAgentUsage{
		{Used: 9000, Limit: window, Task: "nested task"},
		{Used: 5000, Limit: window, Task: "outer task"},
	}
	runs := tap.subAgentRuns()
	if len(runs) != len(want) {
		t.Fatalf("subAgentRuns() = %+v, want %+v", runs, want)
	}
	for i := range want {
		if runs[i] != want[i] {
			t.Errorf("subAgentRuns()[%d] = %+v, want %+v", i, runs[i], want[i])
		}
	}
}

// TestEventTapAttributesTwoRunsFromOneTurnByCallID pins the re-keying (ADR 0039): two
// delegations dispatched in ONE Turn share a depth, so nothing but each reading's run identity
// can say whose fill it is. The readings interleave and the runs close out of dispatch order,
// which is exactly the shape a concurrent fan-out produces — a depth-keyed bracket would report
// whichever landed last as both runs' fill, and lose one of them entirely.
func TestEventTapAttributesTwoRunsFromOneTurnByCallID(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(subAgentCall(0, "call_a", "audit the issues"))
	tap.Emit(subAgentCall(0, "call_b", "write the docs"))
	tap.Emit(usageAt(1, "call_a", 4000))
	tap.Emit(usageAt(1, "call_b", 9000))
	tap.Emit(usageAt(1, "call_a", 7000)) // a later Turn of the FIRST child restates its whole fill
	tap.Emit(toolResult(0, "call_b"))    // the second child finishes first
	tap.Emit(toolResult(0, "call_a"))

	want := []SubAgentUsage{
		{Used: 9000, Limit: window, Task: "write the docs"},
		{Used: 7000, Limit: window, Task: "audit the issues"},
	}
	runs := tap.subAgentRuns()
	if len(runs) != len(want) {
		t.Fatalf("subAgentRuns() = %+v, want %+v", runs, want)
	}
	for i := range want {
		if runs[i] != want[i] {
			t.Errorf("subAgentRuns()[%d] = %+v, want %+v", i, runs[i], want[i])
		}
	}
}

// TestEventTapAttributesSiblingsThatShareACallIDByRunID pins the run identity the brackets are keyed
// by: two delegations of one reply whose call ids COLLIDE — a text-format parser numbering calls per
// Turn hands both "call_1" — are still two runs, told apart by the engine-minted run id every event
// of theirs carries (domain.EventBase.RunID) and their call and result carry as SpawnRunID. A tap
// keyed by call id alone opens the second bracket over the first, folds both children's readings
// and the rename into it, files the mix under the first result, and drops the second run.
//
// The stream also carries a leaf tool's result under the same colliding id, from the Firing's own
// level: a result that names no spawned run closes no delegation, whatever its call id.
func TestEventTapAttributesSiblingsThatShareACallIDByRunID(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	call := func(task, runID string) domain.ToolCallEvent {
		ev := subAgentCall(0, "call_1", task)
		ev.SpawnRunID = runID
		return ev
	}
	usage := func(runID string, total int, cumulative Usage) domain.UsageEvent {
		ev := usageWithTotals(1, "call_1", total, cumulative, false)
		ev.RunID = runID
		return ev
	}
	result := func(runID string) domain.ToolResultEvent {
		ev := toolResult(0, "call_1")
		ev.SpawnRunID = runID
		return ev
	}
	named := subAgentNamed(1, "call_1", "audit config keys")
	named.RunID = "r.1"

	tap.Emit(call("audit the issues", "r.1"))
	tap.Emit(call("write the docs", "r.2"))
	tap.Emit(usage("r.1", 4000, Usage{Calls: 1, TotalTokens: 4000}))
	tap.Emit(usage("r.2", 9000, Usage{Calls: 1, TotalTokens: 9000}))
	tap.Emit(named)
	tap.Emit(usage("r.1", 7000, Usage{Calls: 2, TotalTokens: 11000}))
	tap.Emit(toolResult(0, "call_1")) // a leaf tool's result under the same id closes neither run
	tap.Emit(result("r.2"))           // the second child finishes first
	tap.Emit(result("r.1"))

	want := []SubAgentUsage{
		{Used: 9000, Limit: window, Task: "write the docs", Usage: Usage{Calls: 1, TotalTokens: 9000}},
		{Used: 7000, Limit: window, Task: "audit the issues", Name: "audit config keys",
			Usage: Usage{Calls: 2, TotalTokens: 11000}},
	}
	if runs := tap.subAgentRuns(); !slices.Equal(runs, want) {
		t.Errorf("subAgentRuns() = %+v, want %+v", runs, want)
	}
}

// TestEventTapBracketsEachFanOutItemByItsPhases pins the headless readout of a fan_out (ADR 0087):
// one call spawns one child per item, so the call names no run and no tool result answers a child.
// Each item child's started phase under the noted call opens a bracket under its own run id, its
// usage fills it, and its finished phase files it in finish order, carrying the call's brief. A
// sub_agent child's phases under a call the tap never noted as a fan_out open nothing.
func TestEventTapBracketsEachFanOutItemByItsPhases(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}
	fanOut := domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "fo1", Tool: tools.FanOutToolName, Arguments: json.RawMessage(`{"task":"audit {item}","over":["a","b"]}`),
	}}
	phase := func(callID, runID string, which domain.SubAgentPhase) domain.SubAgentPhaseEvent {
		return domain.SubAgentPhaseEvent{EventBase: domain.EventBase{Depth: 1, CallID: callID, RunID: runID}, Phase: which}
	}
	usage := func(callID, runID string, total int) domain.UsageEvent {
		ev := usageWithTotals(1, callID, total, Usage{Calls: 1, TotalTokens: total}, false)
		ev.RunID = runID
		return ev
	}

	tap.Emit(fanOut)
	tap.Emit(phase("fo1", "r.1", domain.SubAgentStarted))
	tap.Emit(phase("fo1", "r.2", domain.SubAgentStarted))
	tap.Emit(phase("other", "r.3", domain.SubAgentStarted)) // no fan_out was noted under this call
	tap.Emit(usage("fo1", "r.1", 4000))
	tap.Emit(usage("fo1", "r.2", 6000))
	tap.Emit(usage("other", "r.3", 9000))
	tap.Emit(phase("fo1", "r.2", domain.SubAgentFinished))
	tap.Emit(phase("fo1", "r.1", domain.SubAgentFinished))
	tap.Emit(phase("other", "r.3", domain.SubAgentFinished))
	tap.Emit(toolResult(0, "fo1"))

	want := []SubAgentUsage{
		{Used: 6000, Limit: window, Task: "audit {item}", Usage: Usage{Calls: 1, TotalTokens: 6000}},
		{Used: 4000, Limit: window, Task: "audit {item}", Usage: Usage{Calls: 1, TotalTokens: 4000}},
	}
	if runs := tap.subAgentRuns(); !slices.Equal(runs, want) {
		t.Errorf("subAgentRuns() = %+v, want %+v", runs, want)
	}
}

// TestEventTapRecipeVerdictReadsTheEndPhaseTally pins where the recipe Workflow's item counts come
// from: the end phase's Tally, the one the model's note reports — never the item_finished events,
// which an ok verify receipt and every earlier round also emit. Items is the tally's ok, partial
// and blocked, without its unfinished; an end phase without a Tally keeps the End-based verdict.
func TestEventTapRecipeVerdictReadsTheEndPhaseTally(t *testing.T) {
	t.Parallel()

	phase := func(which domain.WorkflowPhase, status string, tally *domain.WorkflowTally) domain.WorkflowPhaseEvent {
		return domain.WorkflowPhaseEvent{
			Workflow: "wf-1", Phase: which, Receipt: domain.WorkflowReceipt{Status: status}, Tally: tally,
		}
	}
	itemEvents := []domain.WorkflowPhaseEvent{
		phase(domain.WorkflowItemFinished, "ok", nil), // round 1, later redone
		phase(domain.WorkflowItemFinished, "blocked", nil),
		phase(domain.WorkflowItemFinished, "blocked", nil),
		phase(domain.WorkflowItemFinished, "ok", nil), // a verify receipt
		phase(domain.WorkflowItemFinished, "ok", nil),
	}

	tests := []struct {
		name string
		end  domain.WorkflowPhaseEvent
		want WorkflowOutcome
	}{
		{
			"finished with every item blocked",
			phase(domain.WorkflowFinished, "", &domain.WorkflowTally{Blocked: 2}),
			WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFinished, Items: 2, Blocked: 2},
		},
		{
			"stopped leaves its unfinished items out",
			phase(domain.WorkflowStopped, "", &domain.WorkflowTally{OK: 1, Partial: 1, Blocked: 1, Unfinished: 3}),
			WorkflowOutcome{ID: "wf-1", End: domain.WorkflowStopped, Items: 3, Blocked: 1},
		},
		{
			"failed without a tally",
			phase(domain.WorkflowFailed, "", nil),
			WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFailed},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tap := &eventTap{isRecipe: true}
			tap.Emit(phase(domain.WorkflowStarted, "", nil))
			for _, ev := range itemEvents {
				tap.Emit(ev)
			}
			if got := tap.workflowOutcome(); got != (WorkflowOutcome{ID: "wf-1"}) {
				t.Errorf("before the end phase workflowOutcome() = %+v; want no items counted", got)
			}
			tap.Emit(tt.end)
			if got := tap.workflowOutcome(); got != tt.want {
				t.Errorf("workflowOutcome() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// namedSubAgentCall is the delegating tool-call event for a delegation that carries the OPTIONAL
// short name beside its task.
func namedSubAgentCall(depth int, id, task, name string) domain.ToolCallEvent {
	args, err := json.Marshal(tools.SubAgentArgs{Task: task, Name: name})
	if err != nil {
		panic("marshal sub_agent args: " + err.Error())
	}
	return domain.ToolCallEvent{
		EventBase: domain.EventBase{Depth: depth},
		Call:      domain.ToolCall{ID: id, Tool: tools.SubAgentToolName, Arguments: args},
	}
}

// subAgentNamed is the out-of-band naming event for the run call id delegated (ADR 0068), emitted
// at the CHILD's depth with the spawning call as its run identity — the stamp every event that
// child emits carries.
func subAgentNamed(depth int, id, name string) domain.SubAgentNamedEvent {
	return domain.SubAgentNamedEvent{
		EventBase: domain.EventBase{Depth: depth, CallID: id},
		Name:      name,
	}
}

// TestEventTapFoldsTheGeneratedDelegationName pins the second event that feeds SubAgentUsage.Name
// (ADR 0068): a delegation the model left unnamed is GIVEN a name while it runs, and the reading
// filed when it closes carries that name instead of nothing — which is what makes a headless run
// report a generated name on its sub-agent line. A delegation whose own call named it is never
// renamed, because no event is emitted for one: the name the model gave wins by never being
// contested, and this pins that it still stands beside a sibling that was renamed.
func TestEventTapFoldsTheGeneratedDelegationName(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(subAgentCall(0, "call_a", "audit the config loader"))
	tap.Emit(namedSubAgentCall(0, "call_b", "summarise the findings", "scribe"))
	tap.Emit(usageAt(1, "call_a", 4000))
	tap.Emit(usageAt(1, "call_b", 9000))
	tap.Emit(subAgentNamed(1, "call_a", "audit config keys"))
	tap.Emit(toolResult(0, "call_a"))
	tap.Emit(toolResult(0, "call_b"))

	want := []SubAgentUsage{
		{Used: 4000, Limit: window, Task: "audit the config loader", Name: "audit config keys"},
		{Used: 9000, Limit: window, Task: "summarise the findings", Name: "scribe"},
	}
	runs := tap.subAgentRuns()
	if len(runs) != len(want) {
		t.Fatalf("subAgentRuns() = %+v, want %+v", runs, want)
	}
	for i := range want {
		if runs[i] != want[i] {
			t.Errorf("subAgentRuns()[%d] = %+v, want %+v", i, runs[i], want[i])
		}
	}
}

// TestEventTapDropsANameWithNothingToName pins the two names that change no reading: one for a call
// this tap opened no bracket for — a run it never saw, or one that has already closed, the same
// drop every unbracketed reading takes — and an empty one, which would replace a usable label with
// nothing.
func TestEventTapDropsANameWithNothingToName(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(subAgentCall(0, "call_a", "audit the config loader"))
	tap.Emit(usageAt(1, "call_a", 4000))
	tap.Emit(subAgentNamed(1, "call_gone", "names nobody here"))
	tap.Emit(subAgentNamed(1, "call_a", ""))
	tap.Emit(toolResult(0, "call_a"))

	want := SubAgentUsage{Used: 4000, Limit: window, Task: "audit the config loader"}
	runs := tap.subAgentRuns()
	if len(runs) != 1 {
		t.Fatalf("subAgentRuns() = %+v, want exactly one finished run", runs)
	}
	if runs[0] != want {
		t.Errorf("subAgentRuns()[0] = %+v, want %+v", runs[0], want)
	}
}

// TestEventTapRecordsTheDelegationName pins what a headless caller can say about a run beyond its
// fill: the short name the delegation was given, normalised on the way in the way the recursion
// point normalises it (first line, trimmed), so a record carries a label a line can hold. A
// delegation that named nothing records nothing — the emptiness that means "fall back to the task".
func TestEventTapRecordsTheDelegationName(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(namedSubAgentCall(0, "call_a", "audit the issues", "  repo-scout \n and some prose"))
	tap.Emit(subAgentCall(0, "call_b", "write the docs"))
	tap.Emit(usageAt(1, "call_a", 4000))
	tap.Emit(usageAt(1, "call_b", 9000))
	tap.Emit(toolResult(0, "call_a"))
	tap.Emit(toolResult(0, "call_b"))

	want := []SubAgentUsage{
		{Used: 4000, Limit: window, Task: "audit the issues", Name: "repo-scout"},
		{Used: 9000, Limit: window, Task: "write the docs"},
	}
	runs := tap.subAgentRuns()
	if len(runs) != len(want) {
		t.Fatalf("subAgentRuns() = %+v, want %+v", runs, want)
	}
	for i := range want {
		if runs[i] != want[i] {
			t.Errorf("subAgentRuns()[%d] = %+v, want %+v", i, runs[i], want[i])
		}
	}
}

// TestEventTapDropsWhatItCannotAttribute covers the defensive edges: usage with no run to
// belong to, a result that closes some OTHER call, a plain tool that is not a delegation at
// all, and a run whose Upstream never reported usage — the last one is skipped rather than
// reported as a fill of zero, which would read as an empty window.
func TestEventTapDropsWhatItCannotAttribute(t *testing.T) {
	t.Parallel()

	tap := &eventTap{window: 32000}

	// Nothing is open: a deep usage event has no owner and is dropped.
	tap.Emit(usageAt(1, "call_9", 7000))
	tap.Emit(toolResult(0, "call_0"))
	// A plain tool call opens no bracket, so the usage that follows it stays unattributed.
	tap.Emit(domain.ToolCallEvent{
		EventBase: domain.EventBase{},
		Call:      domain.ToolCall{ID: "call_1", Tool: "read_file"},
	})
	tap.Emit(usageAt(1, "call_1", 7000))
	if runs := tap.subAgentRuns(); len(runs) != 0 {
		t.Fatalf("subAgentRuns() = %+v, want none — nothing was ever delegated", runs)
	}

	// A real delegation, but the same Turn's OTHER tool result must not close it.
	tap.Emit(subAgentCall(0, "call_2", "audit the issues"))
	tap.Emit(usageAt(1, "call_2", 6000))
	tap.Emit(toolResult(0, "call_1"))
	if runs := tap.subAgentRuns(); len(runs) != 0 {
		t.Fatalf("subAgentRuns() = %+v, want none — call_1 is not the delegating call", runs)
	}
	tap.Emit(toolResult(0, "call_2"))
	if runs := tap.subAgentRuns(); len(runs) != 1 || runs[0].Used != 6000 {
		t.Fatalf("subAgentRuns() = %+v, want the one run at 6000", runs)
	}

	// A run whose server reported no usage at all reports nothing.
	tap.Emit(subAgentCall(0, "call_3", "silent task"))
	tap.Emit(toolResult(0, "call_3"))
	if runs := tap.subAgentRuns(); len(runs) != 1 {
		t.Errorf("subAgentRuns() = %+v, want the silent run absent", runs)
	}
}

// usageWithTotals is one accounting event in the shape internal/agent stamps: the call's OWN
// counts in the fill fields, the emitting agent's running counters in the cumulative ones.
// maintenance marks the Compaction fold — an event whose tokens are real spend but whose fill
// describes the summarizer's request rather than the conversation.
func usageWithTotals(depth int, spawnCallID string, fill int, cumulative Usage, maintenance bool) domain.UsageEvent {
	return domain.UsageEvent{
		EventBase:   domain.EventBase{Depth: depth, CallID: spawnCallID},
		TotalTokens: fill,
		Cumulative:  cumulative,
		Maintenance: maintenance,
	}
}

// TestEventTapKeepsCumulativeTotalsPerAgent pins the second grain of the readout: an agent's
// running totals ride its own events, so the Firing's land on Result.Usage and a delegated run's
// on its own entry — never mixed, never summed by the tap. The script gives the child far bigger
// totals than the parent and lets the parent report AGAIN after the child closed, so a tap that
// folded the two together would be caught by either assertion.
func TestEventTapKeepsCumulativeTotalsPerAgent(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(usageWithTotals(0, "", 900, Usage{Calls: 1, PromptTokens: 800, CompletionTokens: 100, TotalTokens: 900}, false))
	tap.Emit(subAgentCall(0, "call_1", "audit the issues"))
	tap.Emit(usageWithTotals(1, "call_1", 5000, Usage{Calls: 1, PromptTokens: 4800, CompletionTokens: 200, TotalTokens: 5000}, false))
	tap.Emit(usageWithTotals(1, "call_1", 12000, Usage{Calls: 2, PromptTokens: 16600, CompletionTokens: 400, TotalTokens: 17000}, false))
	tap.Emit(toolResult(0, "call_1"))
	tap.Emit(usageWithTotals(0, "", 1800, Usage{Calls: 2, PromptTokens: 2500, CompletionTokens: 200, TotalTokens: 2700}, false))

	wantTotals := Usage{Calls: 2, PromptTokens: 2500, CompletionTokens: 200, TotalTokens: 2700}
	if got := tap.totals(); got != wantTotals {
		t.Errorf("totals() = %+v, want %+v — the firing counts its own calls only", got, wantTotals)
	}

	runs := tap.subAgentRuns()
	if len(runs) != 1 {
		t.Fatalf("subAgentRuns() = %+v, want exactly one finished run", runs)
	}
	want := SubAgentUsage{
		Used: 12000, Limit: window, Task: "audit the issues",
		Usage: Usage{Calls: 2, PromptTokens: 16600, CompletionTokens: 400, TotalTokens: 17000},
	}
	if runs[0] != want {
		t.Errorf("subAgentRuns()[0] = %+v, want %+v", runs[0], want)
	}
}

// TestEventTapCountsMaintenanceInTheTotalsOnly pins the flagged Compaction event's split
// treatment at BOTH grains: its tokens are real spend and advance the totals, while the fill it
// carries describes the summarizer's own request and must leave the context reading where the
// last Turn put it. Getting this wrong the other way would report a fold as the run's fill —
// which is what the engine's old silence about compaction avoided by losing the tokens entirely.
func TestEventTapCountsMaintenanceInTheTotalsOnly(t *testing.T) {
	t.Parallel()

	const window = 32000
	tap := &eventTap{window: window}

	tap.Emit(usageWithTotals(0, "", 12000, Usage{Calls: 1, PromptTokens: 11800, CompletionTokens: 200, TotalTokens: 12000}, false))
	tap.Emit(usageWithTotals(0, "", 14000, Usage{Calls: 2, PromptTokens: 25600, CompletionTokens: 600, TotalTokens: 26000}, true))

	if got := tap.fill(); got != 12000 {
		t.Errorf("fill() = %d after a maintenance event, want 12000 — a fold does not restate the window", got)
	}
	wantFolded := Usage{Calls: 2, PromptTokens: 25600, CompletionTokens: 600, TotalTokens: 26000}
	if got := tap.totals(); got != wantFolded {
		t.Errorf("totals() = %+v, want %+v — a fold's tokens are spent tokens", got, wantFolded)
	}

	// The Turn after the fold restates the (now much smaller) window and keeps counting from the
	// totals the fold left behind.
	tap.Emit(usageWithTotals(0, "", 3000, Usage{Calls: 3, PromptTokens: 28400, CompletionTokens: 800, TotalTokens: 29000}, false))
	if got := tap.fill(); got != 3000 {
		t.Errorf("fill() = %d after the post-fold turn, want 3000", got)
	}
	wantAfter := Usage{Calls: 3, PromptTokens: 28400, CompletionTokens: 800, TotalTokens: 29000}
	if got := tap.totals(); got != wantAfter {
		t.Errorf("totals() = %+v, want %+v", got, wantAfter)
	}

	// A delegated run folds too, and the same split holds one level down: its entry reports the
	// fill of its last TURN and the totals of everything it spent, the fold included.
	tap.Emit(subAgentCall(0, "call_1", "audit the issues"))
	tap.Emit(usageWithTotals(1, "call_1", 9000, Usage{Calls: 1, PromptTokens: 8800, CompletionTokens: 200, TotalTokens: 9000}, false))
	tap.Emit(usageWithTotals(1, "call_1", 11000, Usage{Calls: 2, PromptTokens: 19600, CompletionTokens: 400, TotalTokens: 20000}, true))
	tap.Emit(toolResult(0, "call_1"))

	runs := tap.subAgentRuns()
	if len(runs) != 1 {
		t.Fatalf("subAgentRuns() = %+v, want exactly one finished run", runs)
	}
	wantRun := SubAgentUsage{
		Used: 9000, Limit: window, Task: "audit the issues",
		Usage: Usage{Calls: 2, PromptTokens: 19600, CompletionTokens: 400, TotalTokens: 20000},
	}
	if runs[0] != wantRun {
		t.Errorf("subAgentRuns()[0] = %+v, want %+v", runs[0], wantRun)
	}
}

// TestOnceReportsWhatTheFiringSpent is the end-to-end half of the totals: the engine stamps the
// cumulative fields, the tap keeps the latest per agent, and Result.Usage carries the Firing's own
// spend to a caller that never saw the events. The script's two parent calls and one child call
// have deliberately different counts, so the assertion fails on a tap that kept a single call's
// numbers, summed the stream, or let the child's totals reach the parent's.
func TestOnceReportsWhatTheFiringSpent(t *testing.T) {
	t.Parallel()

	const (
		taskArgs = `{"task":"audit every open issue"}`
		taskLine = "audit every open issue"
	)

	registry := domain.NewToolRegistry()
	if err := registry.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: tools.SubAgentToolName}, Text: "four issues are open",
			Usage: &stubllm.Usage{Prompt: 800, Completion: 100}},
		{When: &stubllm.Match{LastMessage: regexp.QuoteMeta(taskLine)}, Text: "the sub-agent found four open issues",
			Usage: &stubllm.Usage{Prompt: 11800, Completion: 200}},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: tools.SubAgentToolName, Arguments: taskArgs}},
			Usage: &stubllm.Usage{Prompt: 600, Completion: 100}},
	}})

	spec := planSpec(up.URL, "summarise the day")
	spec.Config.Tools = registry
	spec.Config.Context.MaxContextTokens = 32000

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	wantUsage := Usage{Calls: 2, PromptTokens: 1400, CompletionTokens: 200, TotalTokens: 1600, UnpricedCalls: 2}
	if res.Usage != wantUsage {
		t.Errorf("Result.Usage = %+v, want %+v — the firing's two calls, and only those", res.Usage, wantUsage)
	}
	if len(res.SubAgents) != 1 {
		t.Fatalf("Result.SubAgents = %+v, want exactly one finished run", res.SubAgents)
	}
	got := res.SubAgents[0]
	if got.Calls != 1 || got.PromptTokens != 11800 || got.CompletionTokens != 200 || got.TotalTokens != 12000 {
		t.Errorf("Result.SubAgents[0] = %+v, want the child's own single call (11800/200/12000)", got)
	}
}

// TestOnceRecordsWhatTheFiringAndItsDelegatesSpent is the producer half of the /sessions spend
// cell: an unattended record carries BOTH grains, because nothing else will fill them — a
// Schedule fires and walks away, so there is no Driver holding run heads at Save. Meta.Usage
// takes the Firing's own totals and Meta.DelegateUsage the SUM over its delegated runs. The
// script delegates TWICE with deliberately different counts, so a save that kept one run's
// numbers instead of summing them fails, as does one that let a child's spend reach Meta.Usage.
func TestOnceRecordsWhatTheFiringAndItsDelegatesSpent(t *testing.T) {
	t.Parallel()

	const (
		firstTask  = "audit every open issue"
		secondTask = "summarise the release notes"
		firstArgs  = `{"task":"audit every open issue"}`
		secondArgs = `{"task":"summarise the release notes"}`
	)

	registry := domain.NewToolRegistry()
	if err := registry.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		// The first delegation is back; the parent spends again and delegates once more. Two
		// matching turns on the same tool result play in script order, one per return.
		{When: &stubllm.Match{ToolResult: tools.SubAgentToolName},
			ToolCalls: []stubllm.ToolCall{{ID: "call_2", Name: tools.SubAgentToolName, Arguments: secondArgs}},
			Usage:     &stubllm.Usage{Prompt: 800, Completion: 100}},
		// The second is back too; the parent answers for itself.
		{When: &stubllm.Match{ToolResult: tools.SubAgentToolName}, Text: "both audits are done",
			Usage: &stubllm.Usage{Prompt: 900, Completion: 100}},
		{When: &stubllm.Match{LastMessage: regexp.QuoteMeta(firstTask)}, Text: "four issues are open",
			Usage: &stubllm.Usage{Prompt: 5000, Completion: 50}},
		{When: &stubllm.Match{LastMessage: regexp.QuoteMeta(secondTask)}, Text: "the notes are ready",
			Usage: &stubllm.Usage{Prompt: 3000, Completion: 30}},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: tools.SubAgentToolName, Arguments: firstArgs}},
			Usage: &stubllm.Usage{Prompt: 600, Completion: 100}},
	}})

	store := session.NewStore(t.TempDir())
	spec := planSpec(up.URL, "close out the day")
	spec.Config.Tools = registry
	spec.Config.Context.MaxContextTokens = 32000
	spec.Store = store

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if len(res.SubAgents) != 2 {
		t.Fatalf("Result.SubAgents = %+v, want two finished runs; the script proves nothing", res.SubAgents)
	}

	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	wantOwn := session.Usage{Calls: 3, PromptTokens: 2300, CompletionTokens: 300, TotalTokens: 2600, UnpricedCalls: 3}
	if rec.Meta.Usage != wantOwn {
		t.Errorf("Meta.Usage = %+v, want %+v — the firing's own three calls, and only those",
			rec.Meta.Usage, wantOwn)
	}
	wantDelegated := session.Usage{Calls: 2, PromptTokens: 8000, CompletionTokens: 80, TotalTokens: 8080, UnpricedCalls: 2}
	if rec.Meta.DelegateUsage != wantDelegated {
		t.Errorf("Meta.DelegateUsage = %+v, want %+v — the SUM over both delegated runs",
			rec.Meta.DelegateUsage, wantDelegated)
	}
}

// TestOnceRecordsTheRunsScrollback is item 4's headline: the saved record carries a transcript
// blob folded from the run's own Event stream, so an unattended Firing REPLAYS in /sessions
// instead of taking ADR 0022's no-scrollback degrade path. The script exercises every kind the
// fold writes — the submitted prompt, a plain tool call and its result, a delegation and the
// text its child committed at depth 1, and the parent's final answer.
func TestOnceRecordsTheRunsScrollback(t *testing.T) {
	t.Parallel()

	const delegated = "summarise the notes"

	registry := domain.NewToolRegistry()
	if err := registry.Register(notingTool{}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := registry.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: regexp.QuoteMeta(delegated)}, Text: "the notes are short"},
		{When: &stubllm.Match{ToolResult: "note_something"},
			ToolCalls: []stubllm.ToolCall{{ID: "call_2", Name: tools.SubAgentToolName, Arguments: `{"task":"` + delegated + `"}`}}},
		{When: &stubllm.Match{ToolResult: tools.SubAgentToolName}, Text: "all done"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "note_something", Arguments: `{"note":"hello"}`}}},
	}})

	store := session.NewStore(t.TempDir())
	spec := planSpec(up.URL, "close out the day")
	spec.Config.Tools = registry
	spec.Store = store

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entries, err := session.DecodeTranscript(rec.Transcript)
	if err != nil {
		t.Fatalf("DecodeTranscript: %v", err)
	}

	want := []foldedEntry{
		{kind: session.EntryKindUser, text: "close out the day"},
		{kind: session.EntryKindToolCall, name: "note_something", args: `{"note":"hello"}`, done: true},
		{kind: session.EntryKindToolResult, text: "noted: hello"},
		{kind: session.EntryKindToolCall, name: tools.SubAgentToolName, args: `{"task":"` + delegated + `"}`, done: true},
		{kind: session.EntryKindAssistant, text: "the notes are short", depth: 1, spawn: "call_2"},
		{kind: session.EntryKindToolResult, text: "the notes are short"},
		{kind: session.EntryKindAssistant, text: "all done"},
	}
	if got := foldedEntries(entries); !reflect.DeepEqual(got, want) {
		t.Errorf("the record's blob decodes to\n%+v\nwant\n%+v", got, want)
	}
}

// TestOnceBoundsTheStoredToolArguments pins the cap the fold applies to a call's stored
// arguments. internal/run may not import internal/tui, so the bound is a MIRROR of the
// 1024-byte per-field cap internal/tui/wireargs.go applies (wireArgsFieldCap) rather than a
// shared helper — an unbounded ToolView.Args in a runner-written blob is exactly the regression
// this constant prevents, and the two spellings must not drift.
func TestOnceBoundsTheStoredToolArguments(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("x", boundArgsFieldCap+1)

	registry := domain.NewToolRegistry()
	if err := registry.Register(notingTool{}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	args, err := json.Marshal(map[string]string{"note": oversized})
	if err != nil {
		t.Fatalf("marshal the oversized arguments: %v", err)
	}
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: "note_something"}, Text: "noted"},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "note_something", Arguments: string(args)}}},
	}})

	store := session.NewStore(t.TempDir())
	spec := planSpec(up.URL, "write a long note")
	spec.Config.Tools = registry
	spec.Store = store

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entries, err := session.DecodeTranscript(rec.Transcript)
	if err != nil {
		t.Fatalf("DecodeTranscript: %v", err)
	}

	var stored string
	for _, e := range entries {
		if e.Kind == session.EntryKindToolCall && e.Tool != nil {
			stored = string(e.Tool.Args)
		}
	}
	want := fmt.Sprintf(`{"note":"…[%d bytes]"}`, len(oversized))
	if stored != want {
		t.Errorf("stored arguments = %s, want %s — the over-long value is replaced by its own size",
			stored, want)
	}
}

// foldedEntry is the projection the scrollback assertions compare on: the facts the fold is
// responsible for, without the wire members it never writes. Comparing whole session.Entry values
// would pin members this item does not own and break on the next additive one.
type foldedEntry struct {
	kind  string
	text  string
	depth int
	spawn string
	name  string
	args  string
	done  bool
}

// foldedEntries projects a decoded blob onto that shape.
func foldedEntries(entries []session.Entry) []foldedEntry {
	out := make([]foldedEntry, 0, len(entries))
	for _, e := range entries {
		f := foldedEntry{kind: e.Kind, text: e.Text, depth: e.Depth, spawn: e.SpawnCallID, done: e.Done}
		if e.Tool != nil {
			f.name, f.args = e.Tool.Name, string(e.Tool.Args)
		}
		out = append(out, f)
	}
	return out
}

// TestOnceRecordsNoDelegateSpendWhenNothingWasDelegated is the zero-value guard: a Firing that
// delegated nothing leaves Meta.DelegateUsage at the zero Usage, which omitzero keeps out of the
// JSON entirely — so a record written by this build has exactly the shape one written before the
// fill did, and an older build reading it finds no key it cannot place.
func TestOnceRecordsNoDelegateSpendWhenNothingWasDelegated(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{Text: "the build is green", Usage: &stubllm.Usage{Prompt: 600, Completion: 100}},
	}})

	dir := t.TempDir()
	store := session.NewStore(dir)
	spec := planSpec(up.URL, "check the build")
	spec.Store = store

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantOwn := session.Usage{Calls: 1, PromptTokens: 600, CompletionTokens: 100, TotalTokens: 700, UnpricedCalls: 1}
	if rec.Meta.Usage != wantOwn {
		t.Errorf("Meta.Usage = %+v, want %+v", rec.Meta.Usage, wantOwn)
	}
	if (rec.Meta.DelegateUsage != session.Usage{}) {
		t.Errorf("Meta.DelegateUsage = %+v, want the zero Usage — nothing was delegated",
			rec.Meta.DelegateUsage)
	}

	raw, err := os.ReadFile(filepath.Join(dir, res.SessionID+".json"))
	if err != nil {
		t.Fatalf("read the record: %v", err)
	}
	if strings.Contains(string(raw), "delegateUsage") {
		t.Errorf("the record carries a delegateUsage key at zero; omitzero must keep the "+
			"old JSON shape:\n%s", raw)
	}
}

// TestOncePricesTheFiringAndRecordsItsCurrency pins ADR 0093 decisions 3 and 6 for an unattended
// run: a Firing on a priced server prices each call at that server (Config.Price), and the record
// writes the configured currency label (Spec.Currency) onto Meta.Currency beside the amount it
// labels, so the amount is never read under another label. The record round-trips the label through
// the store, and the Result states it beside the amount for the Driver that reports the run, with
// the Turn-1 reading carrying that first call's own price.
func TestOncePricesTheFiringAndRecordsItsCurrency(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{Text: "the build is green", Usage: &stubllm.Usage{Prompt: 600, Completion: 100}},
	}})
	store := session.NewStore(t.TempDir())
	spec := planSpec(up.URL, "check the build")
	spec.Store = store
	spec.Currency = "EUR"
	spec.Config.Price = domain.ServerPrice{
		Rate:     domain.Price{Input: 2, Output: 10, CachedInput: 2},
		IsStated: true,
	}

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// 600 prompt × 2 + 100 completion × 10 millionths.
	wantOwn := session.Usage{
		Calls: 1, PromptTokens: 600, CompletionTokens: 100, TotalTokens: 700,
		CostMicros: 2200, PricedCalls: 1,
	}
	if rec.Meta.Usage != wantOwn {
		t.Errorf("Meta.Usage = %+v, want %+v", rec.Meta.Usage, wantOwn)
	}
	if rec.Meta.Currency != "EUR" {
		t.Errorf("Meta.Currency = %q, want the configured %q", rec.Meta.Currency, "EUR")
	}
	if res.Currency != "EUR" {
		t.Errorf("Result.Currency = %q, want the configured %q", res.Currency, "EUR")
	}
	if res.Usage.CostMicros != 2200 || res.Usage.PricedCalls != 1 {
		t.Errorf("Result.Usage = %+v, want the priced amount 2200 over one priced call", res.Usage)
	}
	if res.Turn1Usage.CostMicros != 2200 || res.Turn1Usage.PricedCalls != 1 || res.Turn1Usage.UnpricedCalls != 0 {
		t.Errorf("Result.Turn1Usage = %+v, want the first call's own price (2200, one priced call)", res.Turn1Usage)
	}
}

// TestSpecTitle covers the three title sources and the truncation the browser's rows rely on.
func TestSpecTitle(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 4, 14, 5, 0, 0, time.Local)
	long := "rewrite the whole confinement contract from scratch and then write the tests too"

	tests := []struct {
		name string
		spec Spec
		want string
	}{
		{"explicit title wins", Spec{Title: "pinned", ScheduleName: "Nightly", Prompt: "ignored"}, "pinned"},
		{"schedule identity derives the clock form", Spec{ScheduleName: "Nightly", Prompt: "ignored"}, "Nightly — 14:05"},
		{"a short prompt is its own title", Spec{Prompt: "check the build"}, "check the build"},
		{"a first line wins over the rest", Spec{Prompt: "check the build\nand the tests"}, "check the build"},
		{"a long prompt truncates on a word boundary", Spec{Prompt: long}, "rewrite the whole confinement contract from…"},
		{"an empty prompt falls back to a dated label", Spec{Prompt: "   "}, "Session 2026-08-04"},
		{"a code fence has no useful title", Spec{Prompt: "```go\nfunc main() {}"}, "Session 2026-08-04"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.spec.title(now); got != tt.want {
				t.Errorf("title = %q, want %q", got, tt.want)
			}
		})
	}
}

// The two derived title forms get one test EACH, deliberately, and never a shared table. They are
// different paths with different callers — a Schedule's Firing, and any other run.Once — and each
// states its own time zone at its own site in Spec.title. One test per site is what proves that:
// change the zone of one site and exactly one of these two goes red. A single case covering both
// would let one path's spelling ride along on the other's, which is the coupling they replaced.

// TestSpecTitleScheduleFormSpellsTheLocalWallClock pins the SCHEDULE path's zone: "<name> — HH:MM"
// is what a human reads a scheduled run by, in its firing block and in /sessions, so it is spelled
// against the wall clock they set the schedule by whatever zone the instant handed in carries. Now
// is an injectable seam and a Driver's clock may well be UTC-located, which is exactly this case.
// The record's own stamps are unaffected and stay UTC.
func TestSpecTitleScheduleFormSpellsTheLocalWallClock(t *testing.T) {
	t.Parallel()

	local, away := titleZoneFixture(t)
	spec := Spec{ScheduleName: "Nightly", Prompt: "ignored"}
	want := "Nightly — " + local.Format("15:04")
	if got := spec.title(away); got != want {
		t.Errorf("title = %q, want the local spelling %q", got, want)
	}
}

// TestSpecTitleDatedFallbackSpellsTheLocalWallClock pins the GENERIC Once path's zone, which is a
// separate choice from the schedule form's above and reached by every caller whose prompt yields no
// title: the "Session <date>" label answers "which day did I run this?" for whoever browses their
// own sessions, so it is their day, not the day the caller's clock happened to be located in.
func TestSpecTitleDatedFallbackSpellsTheLocalWallClock(t *testing.T) {
	t.Parallel()

	local, away := titleZoneFixture(t)
	spec := Spec{Prompt: "```go\nfunc main() {}"} // a code fence has no useful title
	want := "Session " + local.Format("2006-01-02")
	if got := spec.title(away); got != want {
		t.Errorf("title = %q, want the local spelling %q", got, want)
	}
}

// titleZoneFixture returns one instant twice: as local's own wall clock, and expressed in a zone 90
// minutes ahead of wherever the test runs. Building the away zone from LOCAL's own offset is what
// makes both title tests assert the same thing on any machine's TZ, and 23:00 local puts the two
// spellings on different dates as well as different minutes, so the date form is pinned as hard as
// the clock form.
func titleZoneFixture(t *testing.T) (local, away time.Time) {
	t.Helper()

	local = time.Date(2026, 8, 4, 23, 0, 0, 0, time.Local)
	_, offset := local.Zone()
	away = local.In(time.FixedZone("away", offset+90*60))
	if away.Format("2006-01-02 15:04") == local.Format("2006-01-02 15:04") {
		t.Fatalf("the fixture no longer distinguishes the zones: away %s, local %s", away, local)
	}
	return local, away
}

// ---------------------------------------------------------------------------

// TestOnceResolvesTheFiringsFileRefs is the Driver-parity claim of ADR 0031: the @file grammar
// a session's message carries is read from a Firing's prompt too (internal/refs), so an
// unattended run reaches the very same file context the loop builds for a chat message.
func TestOnceResolvesTheFiringsFileRefs(t *testing.T) {
	t.Parallel()

	const firstLine = "module github.com/airiclenz/apogee"
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte(firstLine+"\n\ngo 1.25\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	up := stubllm.New(t, finalScript("it declares the module"))
	spec := planSpec(up.URL, "summarise @go.mod")
	spec.Config.WorkspaceDir = ws

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the Upstream saw %d requests, want 1", len(reqs))
	}
	got := up.LastMessage(1)
	if !strings.Contains(got, "Referenced file `go.mod`:\n") {
		t.Errorf("the firing's user message carries no file-context block for @go.mod:\n%s", got)
	}
	if !strings.Contains(got, firstLine) {
		t.Errorf("the firing's user message does not carry go.mod's first line %q:\n%s", firstLine, got)
	}
	if !strings.HasSuffix(got, "summarise @go.mod") {
		t.Errorf("the prompt itself did not survive the prepended file context:\n%s", got)
	}
}

// TestOnceSkipsAMissingFileRefWithoutNotice pins what a Firing CANNOT do: the loop reports an
// unresolvable @ref as an ErrorEvent, and a Firing has no event sink to carry one (headless and
// the daemon both leave Config.Events nil). So the run simply completes, nothing is injected,
// and the prompt travels verbatim — the skip leaves no notice behind.
func TestOnceSkipsAMissingFileRefWithoutNotice(t *testing.T) {
	t.Parallel()

	const prompt = `summarise @"no such.md"`

	up := stubllm.New(t, finalScript("there was nothing to read"))
	spec := planSpec(up.URL, prompt)
	spec.Config.WorkspaceDir = t.TempDir()

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Err != nil {
		t.Errorf("Result.Err = %v, want nil; a missing ref is skipped, never fatal", res.Err)
	}

	reqs := up.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the Upstream saw %d requests, want 1", len(reqs))
	}
	if got := up.LastMessage(1); got != prompt {
		t.Errorf("the firing's user message = %q, want the prompt verbatim %q", got, prompt)
	}
}

// ---------------------------------------------------------------------------

// stubSkills is a domain.SkillResolver over a literal catalog — the run-layer stand-in for the
// internal/skills provider a host injects. It answers ResolveSkills the way the real catalog
// does: the known IDs in the requested order, unknown ones skipped.
type stubSkills struct {
	byID map[string]domain.ResolvedSkill
}

// newStubSkills builds a resolver holding one skill per given entry.
func newStubSkills(skills ...domain.ResolvedSkill) *stubSkills {
	byID := make(map[string]domain.ResolvedSkill, len(skills))
	for _, s := range skills {
		byID[s.ID] = s
	}
	return &stubSkills{byID: byID}
}

// ResolveSkills returns the known skills among ids, in the order asked.
func (s *stubSkills) ResolveSkills(ids []string) []domain.ResolvedSkill {
	var out []domain.ResolvedSkill
	for _, id := range ids {
		if sk, ok := s.byID[id]; ok {
			out = append(out, sk)
		}
	}
	return out
}

// TestOnceResolvesTheFiringsSkillRefs is the Driver-parity claim of ADR 0031 for the OTHER half
// of the prompt mini-language: the /skill grammar a session's message carries is read from a
// Firing's prompt too, so a headless or scheduled run reaches the same injected skill body a
// chat message does. It asserts the ANNOUNCED surface — the exact block spelling the loop emits
// — because that block is what the model reads.
func TestOnceResolvesTheFiringsSkillRefs(t *testing.T) {
	t.Parallel()

	const prompt = "/code-audit internal/tui"
	skill := domain.ResolvedSkill{
		ID:          "code-audit",
		DisplayName: "Code Audit",
		Body:        "Review correctness first, then report.",
	}

	up := stubllm.New(t, finalScript("audited"))
	spec := planSpec(up.URL, prompt)
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.Skills = newStubSkills(skill)

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the Upstream saw %d requests, want 1", len(reqs))
	}
	got := up.LastMessage(1)
	want := "<skill: " + skill.DisplayName + ">\n" + skill.Body + "\n</skill>\n\n" + prompt
	if got != want {
		t.Errorf("the firing's user message =\n%q\nwant\n%q", got, want)
	}
}

// TestOnceLeavesAnUnknownSkillTokenAsProse pins the grammar's own gate: only a token the wired
// catalog confirms is a reference, so a slash word that names no skill — a path, a typo — travels
// to the model untouched and attaches nothing.
func TestOnceLeavesAnUnknownSkillTokenAsProse(t *testing.T) {
	t.Parallel()

	const prompt = "/code-adit internal/tui"

	up := stubllm.New(t, finalScript("nothing to audit"))
	spec := planSpec(up.URL, prompt)
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.Skills = newStubSkills(domain.ResolvedSkill{
		ID:          "code-audit",
		DisplayName: "Code Audit",
		Body:        "Review correctness first, then report.",
	})

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the Upstream saw %d requests, want 1", len(reqs))
	}
	if got := up.LastMessage(1); got != prompt {
		t.Errorf("the firing's user message = %q, want the prompt verbatim %q", got, prompt)
	}
}

// TestOnceWithoutASkillCatalogSendsTheTokenVerbatim pins the nil-resolver case: with no catalog
// wired there is nothing to test a token against, so no "/" word is a reference and the prompt
// is byte-identical to what it was before this seam existed.
func TestOnceWithoutASkillCatalogSendsTheTokenVerbatim(t *testing.T) {
	t.Parallel()

	const prompt = "/code-audit internal/tui"

	up := stubllm.New(t, finalScript("audited"))
	spec := planSpec(up.URL, prompt)
	spec.Config.WorkspaceDir = t.TempDir()

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the Upstream saw %d requests, want 1", len(reqs))
	}
	if got := up.LastMessage(1); got != prompt {
		t.Errorf("the firing's user message = %q, want the prompt verbatim %q", got, prompt)
	}
}

// TestOnceReportsTheWorkspaceContextFiles is the item's headline: a Firing carries back what
// its session LOADED, so an unattended Driver can say the same three things an interactive
// session says without re-reading the workspace itself. The report is measured at session
// construction, so the byte size on it is the size the standing system content actually rode.
func TestOnceReportsTheWorkspaceContextFiles(t *testing.T) {
	t.Parallel()

	const contents = "the workspace's standing instructions\n"

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(contents), 0o600); err != nil {
		t.Fatalf("seed the context file: %v", err)
	}

	up := stubllm.New(t, finalScript("read it"))
	spec := planSpec(up.URL, "do the thing")
	spec.Config.WorkspaceDir = dir
	spec.Config.ContextFiles = []string{"AGENTS.md"}

	res, err := Once(context.Background(), spec)

	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	want := []domain.ContextFileNote{{Name: "AGENTS.md", Bytes: len(contents)}}
	if !reflect.DeepEqual(res.ContextFiles.Files, want) {
		t.Errorf("Result.ContextFiles.Files = %+v, want %+v", res.ContextFiles.Files, want)
	}
}

// TestOnceReportsNoContextFilesWhenTheWorkspaceHasNone pins the common case: a repo carrying
// none of the configured names produces an EMPTY note list, not a placeholder entry — absence
// stays silent, which is what lets a Driver render the notice by saying nothing at all.
func TestOnceReportsNoContextFilesWhenTheWorkspaceHasNone(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("nothing to read"))
	spec := planSpec(up.URL, "do the thing")
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.ContextFiles = []string{"AGENTS.md"}

	res, err := Once(context.Background(), spec)

	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if len(res.ContextFiles.Files) != 0 {
		t.Errorf("Result.ContextFiles.Files = %+v, want none", res.ContextFiles.Files)
	}
}

// TestOnceReportsTheContextFilesWhenSubmitFails is the exit that would otherwise lose them: a
// session that constructed and loaded its files but was refused at Submit — here by a Firing
// with no model bound — still reports what it loaded. Turns stays zero, which is the marker an
// unattended Driver reads to tell a run that never started from one that failed.
func TestOnceReportsTheContextFilesWhenSubmitFails(t *testing.T) {
	t.Parallel()

	const contents = "the workspace's standing instructions\n"

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(contents), 0o600); err != nil {
		t.Fatalf("seed the context file: %v", err)
	}

	up := stubllm.New(t, finalScript("unreached"))
	spec := planSpec(up.URL, "do the thing")
	spec.Config.Model = "" // no model bound: construction succeeds, Submit refuses
	spec.Config.WorkspaceDir = dir
	spec.Config.ContextFiles = []string{"AGENTS.md"}

	res, err := Once(context.Background(), spec)

	if err == nil {
		t.Fatal("Once accepted a prompt with no model bound")
	}
	if res.Turns != 0 {
		t.Errorf("Result.Turns = %d, want 0 — no Turn was driven", res.Turns)
	}
	want := []domain.ContextFileNote{{Name: "AGENTS.md", Bytes: len(contents)}}
	if !reflect.DeepEqual(res.ContextFiles.Files, want) {
		t.Errorf("Result.ContextFiles.Files = %+v, want %+v", res.ContextFiles.Files, want)
	}
	if len(up.Requests()) != 0 {
		t.Errorf("the Upstream saw %d requests; a refused submit must never reach the wire", len(up.Requests()))
	}
}

// ---------------------------------------------------------------------------
// The Turn-1 context cost (ADR 0079)
// ---------------------------------------------------------------------------

// TestOnceReportsContextCostAndTurn1Usage is the Firing's half of the Context cost report: the
// idle estimate taken before the first Step rides Result.ContextCost with its per-piece rows, and
// the server's OWN Turn-1 count rides Result.Turn1Usage from the first call's per-call figures.
// The script's two calls carry deliberately different counts, so the assertion fails on a tap that
// kept the latest reading, summed the stream, or read the cumulative field.
func TestOnceReportsContextCostAndTurn1Usage(t *testing.T) {
	t.Parallel()

	registry := domain.NewToolRegistry()
	if err := registry.Register(notingTool{}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{ToolResult: "note_something"}, Text: "noted",
			Usage: &stubllm.Usage{Prompt: 2345, Completion: 20}},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "note_something", Arguments: `{"note":"hello"}`}},
			Usage: &stubllm.Usage{Prompt: 1234, Completion: 10, Cached: 100}},
	}})

	spec := planSpec(up.URL, "note something for me")
	spec.Config.Tools = registry

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	if len(res.ContextCost.Rows) == 0 {
		t.Errorf("Result.ContextCost.Rows is empty; a constructed Firing puts a tool menu in front of the model")
	}
	if res.ContextCost.Tokens <= 0 || res.ContextCost.Bytes <= 0 {
		t.Errorf("Result.ContextCost = %+v, want a positive estimate over the Turn-1 bytes", res.ContextCost)
	}
	if res.ContextCost.Calibrated {
		t.Error("Result.ContextCost.Calibrated = true; the report is taken idle, before any server count could fold in")
	}
	wantTurn1 := Usage{
		Calls: 1, PromptTokens: 1234, CachedPromptTokens: 100, CompletionTokens: 10, TotalTokens: 1244,
		UnpricedCalls: 1,
	}
	if res.Turn1Usage != wantTurn1 {
		t.Errorf("Result.Turn1Usage = %+v, want %+v — the first call's own figures, untouched by the second", res.Turn1Usage, wantTurn1)
	}
	if res.Usage.PromptTokens != 1234+2345 {
		t.Errorf("Result.Usage.PromptTokens = %d, want the cumulative %d beside the Turn-1 figure", res.Usage.PromptTokens, 1234+2345)
	}
}

// TestEventTapTurn1IgnoresAMaintenanceReading pins the field the latch reads: a Maintenance call
// the engine made at Turn 0 (a predictive fold) reports its own prompt AND a cumulative figure
// that already includes it — and neither may become the Turn-1 count, which is the first
// non-maintenance reading's per-call prompt alone. A later Turn's reading never moves it either.
func TestEventTapTurn1IgnoresAMaintenanceReading(t *testing.T) {
	t.Parallel()

	tap := &eventTap{window: 32000}

	tap.Emit(domain.UsageEvent{
		EventBase: domain.EventBase{Turn: 0}, PromptTokens: 5000, CompletionTokens: 300, Maintenance: true,
		CostMicros: 900, Priced: true,
		Cumulative: domain.Usage{Calls: 1, PromptTokens: 5000, CompletionTokens: 300, CostMicros: 900, PricedCalls: 1},
	})
	if got := tap.turn1(); got.Calls != 0 {
		t.Fatalf("turn1() = %+v after a maintenance reading alone, want nothing latched", got)
	}
	tap.Emit(domain.UsageEvent{
		EventBase: domain.EventBase{Turn: 0}, PromptTokens: 1234, CompletionTokens: 10, CachedPromptTokens: 100,
		CostMicros: 50, Priced: true,
		Cumulative: domain.Usage{Calls: 2, PromptTokens: 6234, CompletionTokens: 310, CostMicros: 950, PricedCalls: 2},
	})
	tap.Emit(domain.UsageEvent{
		EventBase: domain.EventBase{Turn: 1}, PromptTokens: 2345, CompletionTokens: 20,
		Cumulative: domain.Usage{Calls: 3, PromptTokens: 8579, CompletionTokens: 330},
	})

	want := Usage{Calls: 1, PromptTokens: 1234, CachedPromptTokens: 100, CompletionTokens: 10, CostMicros: 50, PricedCalls: 1}
	if got := tap.turn1(); got != want {
		t.Errorf("turn1() = %+v, want %+v — the first real call's own figures, not the cumulative", got, want)
	}
}

// ---------------------------------------------------------------------------
// The written-files account
// ---------------------------------------------------------------------------

// TestOnceReportsTheFilesTheFiringWrote is the item's headline: a Firing carries back the
// paths its writes touched, so an unattended Driver can tell a human who was not watching
// what the run CHANGED. The account is the whole run's, not one exchange's, and it is paths
// only — a report, never a handle to revert from.
func TestOnceReportsTheFilesTheFiringWrote(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "write_file", Arguments: `{"path":"first.txt","content":"one"}`}}},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_2", Name: "write_file", Arguments: `{"path":"second.txt","content":"two"}`}}},
		{Text: "both files are written"},
	}})

	dir := t.TempDir()
	spec := planSpec(up.URL, "write the two files")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = dir

	res, err := Once(context.Background(), spec)

	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	got := make([]string, 0, len(res.Wrote))
	for _, path := range res.Wrote {
		if !filepath.IsAbs(path) {
			t.Errorf("Result.Wrote carries %q, which is not absolute", path)
		}
		got = append(got, filepath.Base(path))
	}
	want := []string{"first.txt", "second.txt"}
	if !slices.Equal(got, want) {
		t.Errorf("Result.Wrote = %v, want the two paths %v in first-write order", res.Wrote, want)
	}
}

// TestOnceReportsNoWrittenFilesForAReadOnlyRun pins the common case: a Firing that changed
// nothing reports an EMPTY account rather than a placeholder, which is what lets a Driver
// render the report by saying nothing at all.
func TestOnceReportsNoWrittenFilesForAReadOnlyRun(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, finalScript("nothing needed changing"))
	spec := planSpec(up.URL, "look around")

	res, err := Once(context.Background(), spec)

	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if len(res.Wrote) != 0 {
		t.Errorf("Result.Wrote = %v, want none — the run wrote nothing", res.Wrote)
	}
}

// TestOnceReportsTheFilesAFaultedFiringWrote is the exit that matters most: a faulted Auto
// run is exactly the one whose writes a human needs to see, so the account is taken after
// the loop returns whatever the loop's verdict was.
func TestOnceReportsTheFilesAFaultedFiringWrote(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		// The empty Turn: an empty reply, the fault the engine raises for an abandoned turn.
		{When: &stubllm.Match{ToolResult: "write_file"}},
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "write_file", Arguments: `{"path":"half-done.txt","content":"partial"}`}}},
	}})

	dir := t.TempDir()
	spec := planSpec(up.URL, "write the file")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = dir

	res, err := Once(context.Background(), spec)

	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if !res.Faulted {
		t.Fatalf("Result.Faulted = false, want the abandoned turn this script drives")
	}
	if len(res.Wrote) != 1 || filepath.Base(res.Wrote[0]) != "half-done.txt" {
		t.Errorf("Result.Wrote = %v, want the one file the faulted run wrote", res.Wrote)
	}
}

// ---------------------------------------------------------------------------
// The Firing's own undo snapshots (ADR 0074)
// ---------------------------------------------------------------------------

// TestOnceImagesTheWorkspaceIntoTheRecordsSnapshotStore is item 13's headline for the unattended
// Drivers: a Firing opens the undo store named by the record id its caller minted, so what a run
// nobody watched changed is reversible afterwards through `apogee undo <session-id>`. The proof is
// the index the store keeps beside its objects — one exchange, with both halves of its capture pair
// — because that file, not the process's memory, is what the revert verb reads.
func TestOnceImagesTheWorkspaceIntoTheRecordsSnapshotStore(t *testing.T) {
	t.Parallel()
	requireSnapshots(t)

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "write_file", Arguments: `{"path":"note.txt","content":"written"}`}}},
		{Text: "the file is written"},
	}})

	home := t.TempDir()
	spec := planSpec(up.URL, "write the note")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.ConfigDir = home
	spec.Config.UndoSnapshots = true
	spec.Store = session.NewStore(t.TempDir())
	spec.RecordID = "firing-1"

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	index := readJournalIndex(t, filepath.Join(home, "snapshots", "firing-1", "journal.json"))
	if len(index.Groups) != 1 {
		t.Fatalf("journal.json holds %d groups, want the Firing's one exchange", len(index.Groups))
	}
	if index.Groups[0].Pre == "" || index.Groups[0].Post == "" {
		t.Errorf("the recorded group is %+v, want both halves of the capture pair", index.Groups[0])
	}
}

// TestOnceWithNoStoreKeepsTheInMemoryJournal pins what a run that keeps no record does about undo:
// nothing on disk. `apogee headless --no-save` and the bench hand Once a Spec with a RecordID (the
// scratch dir is keyed on it) and no Store, and with snapshots fully in force — a home, git, the
// key on — the run still opens no store under that id, because no `apogee undo <session-id>` could
// ever name a record that was never saved. The proof is the snapshot root: no directory appears
// under it, and the note says why in the snapshot package's own words.
func TestOnceWithNoStoreKeepsTheInMemoryJournal(t *testing.T) {
	t.Parallel()
	requireSnapshots(t)

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "write_file", Arguments: `{"path":"note.txt","content":"written"}`}}},
		{Text: "the file is written"},
	}})

	home := t.TempDir()
	spec := planSpec(up.URL, "write the note")
	spec.Config.Mode = domain.ModeAuto
	spec.Config.Confiner = stubConfiner{}
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.ConfigDir = home
	spec.Config.UndoSnapshots = true
	spec.RecordID = "firing-3"

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	if res.UndoNote != snapshot.ReasonNoRecord {
		t.Errorf("UndoNote = %q, want %q: a run with no Store keeps no record for undo to name", res.UndoNote, snapshot.ReasonNoRecord)
	}
	if _, err := os.Stat(filepath.Join(home, "snapshots")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat <home>/snapshots: err = %v; want the root never to have been created — a run that keeps no record opens no store", err)
	}
	if added := addedNames([]string{}, dirNames(t, home)); len(added) > 0 {
		t.Errorf("the run created %v under the home, want nothing at all", added)
	}
}

// TestOnceWithNoApogeeHomeKeepsTheInMemoryJournal pins the fallback an embedder runs in: a Config
// that injects no apogee home names no store, so a SAVED run keeps ADR 0051's in-memory journal,
// REPORTS why in the note a Driver renders, and writes nothing at all outside the workspace and its
// own record store. A missing home is a supported configuration, never a failed Firing. The Spec
// carries a Store on purpose — a Spec without one never asks the snapshot package anything (see
// TestOnceWithNoStoreKeepsTheInMemoryJournal), and this test is about the home-less reason.
func TestOnceWithNoApogeeHomeKeepsTheInMemoryJournal(t *testing.T) {
	t.Parallel()

	// The process's working directory is watched from here on, before any home-less call is made:
	// it is where a store named under an empty home would land, since "snapshots/<id>" resolves
	// against it.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the working directory: %v", err)
	}
	beforeCWD := dirNames(t, cwd)

	// The reason is taken from the snapshot package rather than spelled out again here: it is
	// OpenJournal that words a home-less call, and Once's whole job with it is to pass that
	// wording on to the Driver untouched. A copied literal would keep agreeing with itself after
	// the announced phrase had changed.
	_, wantNote, err := snapshot.OpenJournal(context.Background(), gitexec.OS(), "", "firing-2", t.TempDir(), true)
	if err != nil {
		t.Fatalf("OpenJournal for a home-less call: %v", err)
	}
	if wantNote == "" {
		t.Fatal("OpenJournal announced no reason for a home-less call, so there is nothing for the note to carry")
	}

	// The workspace gets a directory of its own, so anything written BESIDE it shows up as a new
	// sibling.
	outside := t.TempDir()
	workspace := filepath.Join(outside, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("make the workspace: %v", err)
	}

	up := stubllm.New(t, finalScript("nothing to do"))
	spec := planSpec(up.URL, "look around")
	spec.Config.WorkspaceDir = workspace
	spec.Config.UndoSnapshots = true
	spec.Store = session.NewStore(t.TempDir())
	spec.RecordID = "firing-2"

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	if res.UndoNote != wantNote {
		t.Errorf("UndoNote = %q, want the reason a home-less call earns, %q", res.UndoNote, wantNote)
	}
	if added := addedNames(beforeCWD, dirNames(t, cwd)); len(added) > 0 {
		t.Errorf("a home-less run created %v in the working directory, want nothing written outside the workspace", added)
	}
	if added := addedNames([]string{"workspace"}, dirNames(t, outside)); len(added) > 0 {
		t.Errorf("the run created %v beside the workspace, want nothing written outside the workspace", added)
	}
}

// dirNames returns the names directly inside dir, sorted as os.ReadDir sorts them, so two
// listings of the same directory compare entry for entry.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// addedNames returns the entries present in after that before did not have — what a run created,
// reported on its own so a failure names the new paths rather than two whole listings.
func addedNames(before, after []string) []string {
	var added []string
	for _, name := range after {
		if !slices.Contains(before, name) {
			added = append(added, name)
		}
	}
	return added
}

// requireSnapshots skips a test on a machine that cannot open a snapshot store — the store is a
// git object database, and git is a convenience dependency (ADR 0042 decision 2).
func requireSnapshots(t *testing.T) {
	t.Helper()

	if !snapshot.Available(gitexec.OS()) {
		t.Skip("git is not on PATH: the snapshot store cannot be opened here")
	}
}

// readJournalIndex decodes the index a session's snapshot store keeps beside its objects.
func readJournalIndex(t *testing.T, path string) undo.Index {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the journal index: %v", err)
	}
	var index undo.Index
	if err := json.Unmarshal(data, &index); err != nil {
		t.Fatalf("decode the journal index: %v", err)
	}
	return index
}

// firingRecipes serves one recipe, `review`, through a Firing's skill resolver: a fanout over one
// item whose brief names the `scope` input its prompt binds.
type firingRecipes struct{}

func (firingRecipes) ResolveSkills(ids []string) []domain.ResolvedSkill {
	var out []domain.ResolvedSkill
	for _, id := range ids {
		if id == "review" {
			out = append(out, domain.ResolvedSkill{ID: id, DisplayName: id, Body: "REVIEW SKILL BODY"})
		}
	}
	return out
}

func (firingRecipes) Recipe(id string) (workflow.Recipe, bool) {
	if id != "review" {
		return workflow.Recipe{}, false
	}
	return workflow.Recipe{
		ID: "review",
		Plan: workflow.Plan{Name: "review", Stages: []workflow.Stage{{
			Name: "items",
			Kind: workflow.StageFanout,
			Task: "check {item} in {scope}",
			Over: &workflow.ItemSource{List: []string{"alpha"}},
		}}},
		Inputs: []workflow.InputDecl{{Name: "scope", Required: true}},
		Dir:    "/skills/review",
	}, true
}

func (firingRecipes) RecipeIDs() []string { return []string{"review"} }

// TestOnceLaunchesALeadingRecipeReference pins the headless door onto a Recipe: a prompt opening
// with a recipe skill's "/<id>" runs that recipe as a Workflow on the Firing's first Step — its
// child answers through `finish` — and the model's request carries the prompt plus the result
// lines, not the skill's body.
func TestOnceLaunchesALeadingRecipeReference(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: "check alpha in src"}, ToolCalls: []stubllm.ToolCall{{
			ID: "call_1", Name: tools.FinishToolName, Arguments: `{"status":"ok","summary":"alpha is fine"}`,
		}}},
		{Text: "reviewed"},
	}})
	spec := planSpec(up.URL, "/review src")
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.ScratchDir = t.TempDir()
	spec.Config.Skills = firingRecipes{}

	if _, err := Once(context.Background(), spec); err != nil {
		t.Fatalf("Once: %v", err)
	}

	reqs := up.Requests()
	if len(reqs) != 2 {
		t.Fatalf("the Upstream saw %d requests, want the child's and the firing's", len(reqs))
	}
	got := up.LastMessage(2)
	if !strings.HasPrefix(got, "/review src\n\n") || !strings.Contains(got, "#1 alpha — ok — alpha is fine") {
		t.Errorf("the firing's message does not carry the prompt plus the result lines:\n%s", got)
	}
	if strings.Contains(got, "REVIEW SKILL BODY") {
		t.Errorf("the launch attached the skill body:\n%s", got)
	}
}

// TestOnceLaunchesTheSpecsRecipe pins Spec.Recipe: the launch's Text binds the recipe's inputs
// with no Prompt beside it, its Background is ignored so the Workflow blocks the Firing to its
// end, and the record's title reads the "/<id> <text>" line a session would have typed.
func TestOnceLaunchesTheSpecsRecipe(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: "check alpha in src"}, ToolCalls: []stubllm.ToolCall{{
			ID: "call_1", Name: tools.FinishToolName, Arguments: `{"status":"ok","summary":"alpha is fine"}`,
		}}},
		{Text: "reviewed"},
	}})
	spec := planSpec(up.URL, "")
	spec.Recipe = &domain.RecipeLaunch{SkillID: "review", Text: "src", Background: true}
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.ScratchDir = t.TempDir()
	spec.Config.Skills = firingRecipes{}

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}

	if res.Workflow.ID == "" || res.Workflow.End != domain.WorkflowFinished {
		t.Errorf("Result.Workflow = %+v; want the recipe's Workflow finished on the Firing", res.Workflow)
	}
	if got := up.LastMessage(2); !strings.HasPrefix(got, "/review src\n\n") || !strings.Contains(got, "#1 alpha — ok — alpha is fine") {
		t.Errorf("the firing's message does not carry the launch line plus the result lines:\n%s", got)
	}
	if !strings.HasPrefix(res.Title, "/review src") {
		t.Errorf("Result.Title = %q; want it derived from the launch line", res.Title)
	}
}

// recordingJournal is a LiveJournal that keeps what Once did with it: the start it was opened
// with, the prompt lines written, how many Events passed through it and how often it was ended.
// onEnd, when set, runs inside End, so a test can read the store at exactly that moment.
type recordingJournal struct {
	mu      sync.Mutex
	start   JournalStart
	opened  int
	prompts []string
	events  int
	ended   int
	inner   domain.EventSink
	onEnd   func()
}

func (j *recordingJournal) open(start JournalStart) LiveJournal {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.start = start
	j.opened++
	return j
}

func (j *recordingJournal) Wrap(inner domain.EventSink) domain.EventSink {
	j.inner = inner
	return j
}

func (j *recordingJournal) Emit(e domain.Event) {
	j.mu.Lock()
	j.events++
	j.mu.Unlock()
	if j.inner != nil {
		j.inner.Emit(e)
	}
}

func (j *recordingJournal) Prompt(text string, interjection bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if interjection {
		text = "interjection: " + text
	}
	j.prompts = append(j.prompts, text)
}

func (j *recordingJournal) End() {
	j.mu.Lock()
	j.ended++
	onEnd := j.onEnd
	j.mu.Unlock()
	if onEnd != nil {
		onEnd()
	}
}

// snapshot returns the counters under the lock.
func (j *recordingJournal) snapshot() (start JournalStart, opened int, prompts []string, events, ended int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.start, j.opened, append([]string(nil), j.prompts...), j.events, j.ended
}

// TestOnceJournalsAHeldFiringForTheLifeOfItsHold pins the live Event journal's lifecycle (ADR
// 0103): a held Firing opens its journal through Spec.Journal before its first request, with the
// record's id, the title the record will carry, its workspace, Entries 0 and the run's model and
// window, and writes the Firing's prompt as the journal's first line; every Event passes through
// the journal on its way to the caller's sink; and the journal is ended exactly once, after the
// record is saved and while the hold is still taken.
func TestOnceJournalsAHeldFiringForTheLifeOfItsHold(t *testing.T) {
	t.Parallel()

	const prompt = "journal this firing"
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Text: "done", Await: "answer"}}})
	dir := t.TempDir()
	store := session.NewStore(dir)
	sink := &recordingSink{}
	spec := planSpec(up.URL, prompt)
	spec.Config.WorkspaceDir = t.TempDir()
	spec.Config.Context.MaxContextTokens = 65536
	spec.Config.Events = sink
	spec.Store = store
	spec.RecordID = callerRecordID
	spec.Now = at(time.Date(2026, 8, 24, 9, 0, 0, 0, time.Local))

	var savedAtEnd, heldAtEnd bool
	journal := &recordingJournal{}
	journal.onEnd = func() {
		_, loadErr := store.Load(callerRecordID)
		savedAtEnd = loadErr == nil
		held, _, probeErr := session.NewStore(dir).ProbeHold(callerRecordID)
		heldAtEnd = held && probeErr == nil
	}
	spec.Journal = journal.open

	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := Once(context.Background(), spec)
		done <- outcome{res: res, err: err}
	}()
	awaitFirstRequest(t, up)

	start, opened, prompts, _, ended := journal.snapshot()
	if opened != 1 || ended != 0 {
		t.Errorf("mid-Firing the journal was opened %d time(s) and ended %d; want 1 and 0", opened, ended)
	}
	if !slices.Equal(prompts, []string{prompt}) {
		t.Errorf("journal prompts = %q; want the Firing's own prompt, once", prompts)
	}

	up.Release("answer")
	got := <-done
	if got.err != nil {
		t.Fatalf("Once: %v", got.err)
	}

	want := JournalStart{
		RecordID:      callerRecordID,
		Title:         got.res.Title,
		Workspace:     spec.Config.WorkspaceDir,
		Entries:       0,
		Model:         spec.Config.Model,
		ContextWindow: 65536,
	}
	if start != want {
		t.Errorf("JournalStart = %+v; want %+v", start, want)
	}
	_, _, _, events, ended := journal.snapshot()
	if ended != 1 {
		t.Errorf("the journal was ended %d time(s); want exactly once", ended)
	}
	if events == 0 || !sink.saw(0, "done") {
		t.Errorf("journal saw %d Event(s), caller saw the answer: %v; want every Event through "+
			"the journal and on to the caller's sink", events, sink.saw(0, "done"))
	}
	if !savedAtEnd {
		t.Error("the journal ended before the record was saved; want it ended after the final save")
	}
	if !heldAtEnd {
		t.Error("the journal ended after the hold was released; want it ended while the record is held")
	}
}

// TestOnceOpensNoJournalWithoutAHeldRecord: the journal is a held record's alone. A run with no
// Store (`--no-save`, the bench), one with no RecordID, and one whose RecordID cannot name a file
// (and so runs unheld) never call the opener — its truncating open is safe only under the hold.
func TestOnceOpensNoJournalWithoutAHeldRecord(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		hasStore bool
		recordID string
		// isSaveRefused marks the run whose record Store.Save refuses at completion.
		isSaveRefused bool
	}{
		{name: "no store", recordID: callerRecordID},
		{name: "no record id", hasStore: true},
		{name: "an id that cannot name a file", hasStore: true, recordID: "../escape", isSaveRefused: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			up := stubllm.New(t, finalScript("unjournaled"))
			spec := planSpec(up.URL, "run with no hold")
			if tc.hasStore {
				spec.Store = session.NewStore(t.TempDir())
			}
			spec.RecordID = tc.recordID
			journal := &recordingJournal{}
			spec.Journal = journal.open

			if _, err := Once(context.Background(), spec); (err != nil) != tc.isSaveRefused {
				t.Fatalf("Once: %v; want an error only when the record's save is refused", err)
			}

			if _, opened, _, _, _ := journal.snapshot(); opened != 0 {
				t.Errorf("the opener was called %d time(s); want none for a run that holds no record", opened)
			}
		})
	}
}

// failingWriter refuses every write, as a full disk or a removed directory would.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// eventjsonLive adapts an eventjson.Journal to LiveJournal for the write-failure case below.
type eventjsonLive struct{ *eventjson.Journal }

func (l eventjsonLive) End() { l.Close() }

// TestOnceCompletesWhenTheJournalFails: a journal can never fail the run. An opener that could not
// open one (nil) runs the Firing unjournaled, and a journal whose every write fails reports once
// and goes silent — in both the Firing finishes, its answer reaches the caller and its record lands.
func TestOnceCompletesWhenTheJournalFails(t *testing.T) {
	t.Parallel()

	var reports []error
	var mu sync.Mutex
	openers := map[string]JournalOpener{
		"the journal would not open": func(JournalStart) LiveJournal { return nil },
		"every journal write fails": func(start JournalStart) LiveJournal {
			return eventjsonLive{eventjson.NewJournal(failingWriter{}, eventjson.JournalOptions{
				Session: start.RecordID,
				Report: func(err error) {
					mu.Lock()
					defer mu.Unlock()
					reports = append(reports, err)
				},
			})}
		},
	}
	for name, opener := range openers {
		t.Run(name, func(t *testing.T) {
			up := stubllm.New(t, finalScript("finished anyway"))
			store := session.NewStore(t.TempDir())
			sink := &recordingSink{}
			spec := planSpec(up.URL, "run past a broken journal")
			spec.Config.Events = sink
			spec.Store = store
			spec.RecordID = callerRecordID
			spec.Journal = opener

			res, err := Once(context.Background(), spec)

			if err != nil {
				t.Fatalf("Once: %v; a journal failure must never fail the run", err)
			}
			if res.FinalText != "finished anyway" || !sink.saw(0, "finished anyway") {
				t.Errorf("FinalText = %q, caller saw the answer: %v; want the run to finish and forward",
					res.FinalText, sink.saw(0, "finished anyway"))
			}
			if _, err := store.Load(callerRecordID); err != nil {
				t.Errorf("the record did not land: %v", err)
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 {
		t.Errorf("the failing journal reported %d time(s); want exactly once: %v", len(reports), reports)
	}
}

// toolLoopScript scripts a model that answers every request with one more note_something call,
// for turns requests, each call under its own id, and has nothing for a request after them — so a
// run its budget failed to stop reaches the end of the Script and errors instead of passing.
func toolLoopScript(turns int) stubllm.Script {
	script := stubllm.Script{}
	for i := range turns {
		script.Turns = append(script.Turns, stubllm.Turn{ToolCalls: []stubllm.ToolCall{{
			ID: fmt.Sprintf("call_%d", i+1), Name: "note_something", Arguments: fmt.Sprintf(`{"note":"n%d"}`, i+1),
		}}})
	}
	return script
}

// budgetSpec is a Plan Firing against up with note_something registered, so a scripted tool call
// runs rather than gates.
func budgetSpec(t *testing.T, up *stubllm.Server) Spec {
	t.Helper()
	registry := domain.NewToolRegistry()
	if err := registry.Register(notingTool{}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	spec := planSpec(up.URL, "keep noting")
	spec.Config.Tools = registry
	return spec
}

// steppingClock returns a clock that starts at start and moves on by step every time it is read.
func steppingClock(start time.Time, step time.Duration) func() time.Time {
	var mu sync.Mutex
	next := start
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now := next
		next = next.Add(step)
		return now
	}
}

// countEntries counts the transcript entries of kind.
func countEntries(entries []session.Entry, kind string) int {
	n := 0
	for _, e := range entries {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// TestOnceStopsAtItsTurnBudget pins the Turn budget: a model that keeps calling tools is stopped
// once its second Turn completes, no third request is sent, the record is saved with the two
// Turns it took, and the Result names the budget and its limit — as a stop, not an error.
func TestOnceStopsAtItsTurnBudget(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, toolLoopScript(3))
	store := session.NewStore(t.TempDir())
	spec := budgetSpec(t, up)
	spec.Store = store
	spec.Budget = Budget{MaxTurns: 2}

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.Err != nil || res.Faulted {
		t.Errorf("Result.Err = %v, Faulted = %v; a budget stop is neither", res.Err, res.Faulted)
	}
	if want := (&BudgetStop{Budget: BudgetMaxTurns, Limit: "2"}); !reflect.DeepEqual(res.BudgetStop, want) {
		t.Errorf("Result.BudgetStop = %+v, want %+v", res.BudgetStop, want)
	}
	if res.Turns != 2 {
		t.Errorf("Result.Turns = %d, want 2", res.Turns)
	}
	if got := len(up.Requests()); got != 2 {
		t.Errorf("the stub served %d requests, want 2: no Turn starts past the budget", got)
	}

	rec, err := store.Load(res.SessionID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entries, err := session.DecodeTranscript(rec.Transcript)
	if err != nil {
		t.Fatalf("DecodeTranscript: %v", err)
	}
	if calls, results := countEntries(entries, session.EntryKindToolCall),
		countEntries(entries, session.EntryKindToolResult); calls != 2 || results != 2 {
		t.Errorf("the saved record holds %d tool calls and %d results, want the 2 finished Turns' 2 and 2", calls, results)
	}
}

// TestOnceStopsAtItsWallTimeBudgetAtTheNextTurnBoundary pins the wall-time budget on the Spec.Now
// seam: with a clock that moves a minute per reading and a two-minute budget, the first boundary
// reads one minute spent and goes on, the second reads two and stops — the Turn under way is never
// cut, the run ends where it next reaches a boundary.
func TestOnceStopsAtItsWallTimeBudgetAtTheNextTurnBoundary(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, toolLoopScript(3))
	spec := budgetSpec(t, up)
	spec.Now = steppingClock(time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Minute)
	spec.Budget = Budget{MaxWallTime: 2 * time.Minute}

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if want := (&BudgetStop{Budget: BudgetMaxWallTime, Limit: "2m0s"}); !reflect.DeepEqual(res.BudgetStop, want) {
		t.Errorf("Result.BudgetStop = %+v, want %+v", res.BudgetStop, want)
	}
	if res.Turns != 2 {
		t.Errorf("Result.Turns = %d, want 2", res.Turns)
	}
	if got := len(up.Requests()); got != 2 {
		t.Errorf("the stub served %d requests, want 2", got)
	}
}

// TestOnceReportsNoBudgetStopWhenTheExchangeEndsOnTheBudgetedTurn pins the boundary case: a run
// whose final Turn ends the Exchange is a normal completion, even when that Turn reached the
// Turn budget exactly — the budget is checked only at a boundary another Turn would follow.
func TestOnceReportsNoBudgetStopWhenTheExchangeEndsOnTheBudgetedTurn(t *testing.T) {
	t.Parallel()

	script := toolLoopScript(1)
	script.Turns = append(script.Turns, stubllm.Turn{Text: "all noted"})
	up := stubllm.New(t, script)
	spec := budgetSpec(t, up)
	spec.Budget = Budget{MaxTurns: 2}

	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if res.BudgetStop != nil {
		t.Errorf("Result.BudgetStop = %+v, want nil: the Exchange finished within budget", res.BudgetStop)
	}
	if res.Turns != 2 || res.FinalText != "all noted" {
		t.Errorf("Result = (Turns %d, FinalText %q), want (2, %q)", res.Turns, res.FinalText, "all noted")
	}
}

// TestOnceWithoutABudgetRunsAsBefore pins the zero Budget: the run is the Agent's own Run, so it
// reports what it always did, and a budget set too wide to be reached changes nothing it reports.
func TestOnceWithoutABudgetRunsAsBefore(t *testing.T) {
	t.Parallel()

	run := func(budget Budget) Result {
		t.Helper()
		script := toolLoopScript(2)
		script.Turns = append(script.Turns, stubllm.Turn{Text: "all noted"})
		up := stubllm.New(t, script)
		spec := budgetSpec(t, up)
		spec.Budget = budget
		res, err := Once(context.Background(), spec)
		if err != nil {
			t.Fatalf("Once(%+v): %v", budget, err)
		}
		return res
	}

	unbudgeted := run(Budget{})
	if unbudgeted.BudgetStop != nil || unbudgeted.Turns != 3 || unbudgeted.FinalText != "all noted" {
		t.Errorf("zero Budget: Result = (BudgetStop %+v, Turns %d, FinalText %q), want (nil, 3, %q)",
			unbudgeted.BudgetStop, unbudgeted.Turns, unbudgeted.FinalText, "all noted")
	}
	wide := run(Budget{MaxTurns: 10, MaxWallTime: time.Hour})
	type outcome struct {
		FinalText     string
		Turns, Denied int
		Faulted       bool
		Err           error
		BudgetStop    *BudgetStop
		Usage         Usage
		Wrote         []string
	}
	of := func(r Result) outcome {
		return outcome{r.FinalText, r.Turns, r.Denied, r.Faulted, r.Err, r.BudgetStop, r.Usage, r.Wrote}
	}
	if !reflect.DeepEqual(of(wide), of(unbudgeted)) {
		t.Errorf("an unreached budget reports %+v, want the unbudgeted run's %+v", of(wide), of(unbudgeted))
	}
}

// switchedTo is the UpstreamSwitchedEvent a seat's Server fallback announces (ADR 0105): the seat
// moved from the primary entry onto backup's model, reported by an agent at depth.
func switchedTo(depth int, seat domain.UpstreamSeat, toModel string) domain.UpstreamSwitchedEvent {
	return domain.UpstreamSwitchedEvent{
		EventBase:  domain.EventBase{Depth: depth},
		FromServer: "primary",
		FromModel:  "primary-model",
		ToServer:   "backup",
		ToModel:    toModel,
		Fault:      "connection refused",
		Waited:     2 * time.Minute,
		Seat:       seat,
	}
}

// TestEventTapRecordsTheSessionFallbacksModel pins the record's model after a session seat fails
// over: the fallback's, the model the run finished on — whether the top-level agent hit the fault or
// an unrouted child did (Depth 1), because the seat is read off the event, never its depth.
func TestEventTapRecordsTheSessionFallbacksModel(t *testing.T) {
	t.Parallel()

	for _, depth := range []int{0, 1} {
		tap := &eventTap{model: "primary-model", recordModel: "primary-model"}
		tap.Emit(switchedTo(depth, domain.UpstreamSeatSession, "backup-model"))

		if got := tap.boundModel(); got != "backup-model" {
			t.Errorf("depth %d: the record names %q after a session switch, want the fallback's %q",
				depth, got, "backup-model")
		}
		if tap.model != "primary-model" {
			t.Errorf("depth %d: the child yardstick moved to %q, want it left on the bound %q",
				depth, tap.model, "primary-model")
		}
	}
}

// TestEventTapKeepsTheRecordModelOnASubAgentsSwitch pins the other seat: a routed Sub-agents seat
// that fails over moves neither the record's model nor the yardstick a child's model is measured
// against, so a child on the switched seat still reports its own model.
func TestEventTapKeepsTheRecordModelOnASubAgentsSwitch(t *testing.T) {
	t.Parallel()

	tap := &eventTap{window: 32000, model: "primary-model", recordModel: "primary-model"}
	tap.Emit(subAgentCall(0, "call_1", "audit the issues"))
	tap.Emit(switchedTo(1, domain.UpstreamSeatSubAgents, "grunt-backup"))
	usage := usageAt(1, "call_1", 3000)
	usage.Model = "grunt-backup"
	tap.Emit(usage)
	tap.Emit(toolResult(0, "call_1"))

	if got := tap.boundModel(); got != "primary-model" {
		t.Errorf("the record names %q after a sub-agents switch, want the bound %q", got, "primary-model")
	}
	want := []SubAgentUsage{{Used: 3000, Limit: 32000, Task: "audit the issues", Model: "grunt-backup"}}
	if runs := tap.subAgentRuns(); !slices.Equal(runs, want) {
		t.Errorf("subAgentRuns() = %+v, want %+v", runs, want)
	}
}

// TestEventTapKeepsTheRecordModelOnASwitchNamingNone: a switch that names no model leaves the
// record on the last model it knew rather than blanking it.
func TestEventTapKeepsTheRecordModelOnASwitchNamingNone(t *testing.T) {
	t.Parallel()

	tap := &eventTap{model: "primary-model", recordModel: "primary-model"}
	tap.Emit(switchedTo(0, domain.UpstreamSeatSession, ""))

	if got := tap.boundModel(); got != "primary-model" {
		t.Errorf("the record names %q after a switch naming no model, want the bound %q", got, "primary-model")
	}
}

// TestEventTapFoldsTheSwitchIntoTheScrollback pins the note a switch leaves in the record's
// scrollback: the event's own sentence, escape-stripped to one line, so a record replays the same
// words the headless stderr and the daemon log carry.
func TestEventTapFoldsTheSwitchIntoTheScrollback(t *testing.T) {
	t.Parallel()

	tap := &eventTap{scrollback: newTranscriptFold("")}
	tap.Emit(switchedTo(0, domain.UpstreamSeatSession, "backup\x1b[31m-model"))

	entries := tap.scrollback.entries
	if len(entries) != 1 {
		t.Fatalf("the fold wrote %d entries, want the switch note alone: %+v", len(entries), entries)
	}
	const want = "apogee: primary failed (connection refused); continuing on backup (backup-model) after waiting 2m0s"
	if entries[0].Kind != session.EntryKindNote || entries[0].Text != want {
		t.Errorf("switch entry = %s/%q, want %s reading %q",
			entries[0].Kind, entries[0].Text, session.EntryKindNote, want)
	}
}
