package main

// The `prompt-recall:` switch end to end: real sessions over a scripted upstream, asserted on what
// each leaves under the home's prompts/ folder and on what ↑ hands back in the prompt box.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/recall"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

const (
	// recallKey is the switch's registry path.
	recallKey = "prompt-recall"
	// storedPrompt is the prompt an earlier session left in the workspace's recall file.
	storedPrompt = "stored by an earlier session"
)

// The prompts the journeys send, and the reply testdata/stubllm/prompt-recall.yaml gives each.
var (
	recallPrompts = []string{"alpha question", "bravo question", "charlie question"}
	recallReplies = []string{"The first answer.", "The second answer.", "The third answer."}
)

// recallFixture is one home and workspace a journey launches on, and the recall file they share.
type recallFixture struct {
	home, ws string
	stub     *stubllm.Server
	roots    stateRoots
}

// newRecallFixture writes a home whose config carries extra.
func newRecallFixture(t *testing.T, extra string) recallFixture {
	t.Helper()

	stub := stubllm.New(t, loadScript(t, "prompt-recall"))
	home, ws := e2eHome(t, stub), e2eWorkspace(t)
	// auto-title off, so the naming call takes none of the script's replies.
	appendHomeConfig(t, home, "auto-title: false\n"+extra)
	roots, err := resolveRoots(home, ws)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	return recallFixture{home: home, ws: ws, stub: stub, roots: roots}
}

// stored reads the workspace's recorded prompts straight from the store, past any switch.
func (f recallFixture) stored(t *testing.T) []string {
	t.Helper()

	prompts, err := recall.New(f.roots.prompts, f.roots.workspace).LoadPrompts()
	if err != nil {
		t.Fatalf("read the recall store: %v", err)
	}
	return prompts
}

// seed records storedPrompt as an earlier session would have.
func (f recallFixture) seed(t *testing.T) {
	t.Helper()

	if err := recall.New(f.roots.prompts, f.roots.workspace).AppendPrompt(storedPrompt); err != nil {
		t.Fatalf("seed the recall store: %v", err)
	}
}

// promptFiles is the prompts/ folder as file name → bytes; a missing folder is nil.
func (f recallFixture) promptFiles(t *testing.T) map[string]string {
	t.Helper()

	entries, err := os.ReadDir(f.roots.prompts)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("list the prompts folder: %v", err)
	}
	files := make(map[string]string, len(entries))
	for _, entry := range entries {
		body, err := os.ReadFile(filepath.Join(f.roots.prompts, entry.Name()))
		if err != nil {
			t.Fatalf("read a recall file: %v", err)
		}
		files[entry.Name()] = string(body)
	}
	return files
}

// askNth sends the nth prompt and waits for its own reply and an idle box.
func askNth(drv *tuitest.Driver, n int) {
	submit(drv, recallPrompts[n])
	drv.WaitText(recallReplies[n])
	waitIdle(drv)
}

// Switched off, a session with an existing recall file neither reads nor changes it, while ↑ still
// recalls what the session itself sent. The walk is the proof nothing was read: ↑ ↑ ↓ empties the
// box only when the sent prompt is the one entry there is — with the stored one loaded beneath it,
// ↓ would land back on the sent prompt and the box would never come back empty.
func TestPromptRecallOffLeavesTheStoreAlone(t *testing.T) {
	t.Parallel()

	f := newRecallFixture(t, "prompt-recall: false\n")
	f.seed(t)
	before := f.promptFiles(t)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, f.stub, f.home, f.ws)

	askNth(drv, 0)
	drv.Press(tuitest.Up)
	awaitPrompt(drv, recallPrompts[0])
	drv.Press(tuitest.Up)
	drv.Press(tuitest.Down)
	waitIdle(drv)
	quitCleanly(t, sess)

	after := f.promptFiles(t)
	if len(after) != len(before) {
		t.Errorf("the prompts folder holds %d files after the session, want the %d it held", len(after), len(before))
	}
	for name, body := range before {
		if after[name] != body {
			t.Errorf("recall file %s = %q after the session, want it unchanged: %q", name, after[name], body)
		}
	}
}

// On, which is the default, a session loads the stored prompts beneath its own and records each one
// it sends.
func TestPromptRecallOnReadsAndWritesTheStore(t *testing.T) {
	t.Parallel()

	f := newRecallFixture(t, "")
	f.seed(t)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, f.stub, f.home, f.ws)

	askNth(drv, 0)
	drv.Press(tuitest.Up)
	awaitPrompt(drv, recallPrompts[0])
	drv.Press(tuitest.Up)
	awaitPrompt(drv, storedPrompt)
	want := []string{storedPrompt, recallPrompts[0]}
	drv.WaitFor(func() bool { return slices.Equal(f.stored(t), want) },
		tuitest.Awaiting("the sent prompt to land after the stored one"))
	quitCleanly(t, sess)
}

// The settings row flips the switch in the running session: off, the next prompt is recalled from
// memory and never stored; on again, the one after it is stored.
func TestPromptRecallSettingsRowAppliesToTheNextPrompt(t *testing.T) {
	t.Parallel()

	f := newRecallFixture(t, "")
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, f.stub, f.home, f.ws)
	toggle := func(want string) {
		openSettings(drv)
		settingsGoDown(t, drv, recallKey)
		pressAndRepaint(drv, tuitest.Enter)
		if row := settingsCursor(drv); !strings.Contains(row, want) {
			t.Fatalf("the row reads %q after the toggle; want %s", row, want)
		}
		closePane(drv, settingsHint)
	}
	askNth(drv, 0)
	drv.WaitFor(func() bool { return slices.Equal(f.stored(t), recallPrompts[:1]) },
		tuitest.Awaiting("the first prompt to be stored"))

	toggle("false")
	askNth(drv, 1)
	drv.Press(tuitest.Up)
	awaitPrompt(drv, recallPrompts[1])
	drv.Press(tuitest.Down)
	waitIdle(drv)
	toggle("true")
	askNth(drv, 2)

	drv.WaitFor(func() bool { return slices.Contains(f.stored(t), recallPrompts[2]) },
		tuitest.Awaiting("the prompt sent after the switch came back on to be stored"))
	quitCleanly(t, sess)
	if got, want := f.stored(t), []string{recallPrompts[0], recallPrompts[2]}; !slices.Equal(got, want) {
		t.Errorf("stored prompts = %q, want %q: nothing sent while the switch was off", got, want)
	}
}

// A project's config cannot set the key in either direction: the global value stands, and the
// session says the project's was ignored.
func TestPromptRecallIgnoresTheProjectConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, global, project string
		wantStored            []string
	}{
		{name: "a project cannot switch it on", global: "prompt-recall: false\n", project: "prompt-recall: true\n"},
		{name: "a project cannot switch it off", project: "prompt-recall: false\n", wantStored: recallPrompts[:1]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newRecallFixture(t, tt.global)
			writeProjectConfig(t, f.ws, tt.project)
			drv := tuitest.NewDriver(t, e2eSize)
			sess := launchTUIOn(t, drv, f.stub, f.home, f.ws)

			askNth(drv, 0)
			if len(tt.wantStored) > 0 {
				drv.WaitFor(func() bool { return len(f.stored(t)) > 0 }, tuitest.Awaiting("the prompt to be stored"))
			}
			quitCleanly(t, sess)

			if got := f.stored(t); !slices.Equal(got, tt.wantStored) {
				t.Errorf("stored prompts = %q, want %q", got, tt.wantStored)
			}
			if want := `ignoring global-only key "` + recallKey + `"`; !strings.Contains(sess.Output(), want) {
				t.Errorf("the session printed %q; want the notice %q", sess.Output(), want)
			}
		})
	}
}

// The settings apply moves the holder and the gate together, and a nil gate answers like an empty
// store rather than panicking.
func TestApplyPromptRecallMovesTheHolderAndTheGate(t *testing.T) {
	t.Parallel()

	applier := fakeApplier(t)
	apply := applySettingFor(applier)

	for _, want := range []bool{true, false} {
		value := "false"
		if want {
			value = "true"
		}
		note, err := apply(recallKey, value)
		if err != nil || note != "" {
			t.Fatalf("apply %s=%s: note %q, err %v; want success with no note", recallKey, value, note, err)
		}
		if got := applier.live.options().PromptRecall; got != want {
			t.Errorf("holder PromptRecall = %v after %s=%s", got, recallKey, value)
		}
		if got := applier.recall.open(); got != want {
			t.Errorf("gate open = %v after %s=%s", got, recallKey, value)
		}
	}

	var unwired *recallGate
	unwired.set(true)
	if err := unwired.AppendPrompt("x"); err != nil {
		t.Errorf("a nil gate's AppendPrompt = %v, want nil", err)
	}
	if prompts, err := unwired.LoadPrompts(); err != nil || prompts != nil {
		t.Errorf("a nil gate's LoadPrompts = %q, %v; want nothing", prompts, err)
	}
}
