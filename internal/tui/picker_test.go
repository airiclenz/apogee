package tui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/schedule"
	"github.com/airiclenz/apogee/internal/scheme"
)

// ----------------------------------------------------------------------------
// /model picker harness
// ----------------------------------------------------------------------------

// The picker is driven the way every other overlay is: synthetic Msgs into Update, asserting the
// state, the transcript, and what the seams were called with. The rebind seam is the SAME fake the
// heartbeat tests use (fakeRebind), which is the point of the design — a picked model travels the
// orchestration a beat-observed one does.

// offerBeat is one observation of a reachable server serving active out of a multi-model offering —
// upBeat's sibling for the picker, whose rows are derived from AvailableModels.
func offerBeat(active string, window int, models ...heartbeat.ModelSummary) heartbeat.Beat {
	return heartbeat.Beat{
		State:           heartbeat.Up,
		ActiveModel:     active,
		ContextWindow:   window,
		AvailableModels: models,
	}
}

// twoModelBeat is the fixture most picker tests open on: the bound test-model beside a second
// model the server also serves — which, once the bound one is excluded from the offering, is a
// one-row picker.
func twoModelBeat() heartbeat.Beat {
	return offerBeat("test-model", 32768,
		heartbeat.ModelSummary{ID: "test-model", ContextWindow: 32768},
		heartbeat.ModelSummary{ID: "other-model", ContextWindow: 16384},
	)
}

// threeModelBeat is the same server serving one model more, so the offering left after the
// exclusion still has a second row to move the highlight onto.
func threeModelBeat() heartbeat.Beat {
	return offerBeat("test-model", 32768,
		heartbeat.ModelSummary{ID: "test-model", ContextWindow: 32768},
		heartbeat.ModelSummary{ID: "other-model", ContextWindow: 16384},
		heartbeat.ModelSummary{ID: "third-model", ContextWindow: 8192},
	)
}

// typeCommand puts line in the input box and presses ⏎, the way a human invokes a whole-input
// command.
func typeCommand(t *testing.T, m Model, line string) (Model, tea.Cmd) {
	t.Helper()
	m.input.SetValue(line)
	return stepCmd(t, m, keyEnter())
}

// seededPicker is a ready model with both upstream seams wired and one two-model beat folded, with
// the seed rebind that beat drove forgotten — so a test asserts only the calls IT caused.
func seededPicker(t *testing.T, opts Options) (Model, *fakeRebind) {
	t.Helper()
	rb := &fakeRebind{}
	m := wireRebind(t, opts, &fakeHeartbeat{}, rb)
	m = foldBeatMsg(t, m, twoModelBeat())
	rb.calls = nil // the first beat's own seed is not what these tests are about
	return m, rb
}

// ----------------------------------------------------------------------------
// Opening the picker
// ----------------------------------------------------------------------------

// /model on a host without a launcher lists what the server advertises MINUS the model this session
// is already bound to: every offered row switches something, which is what makes pickerHint's
// "⏎ switch" true on all of them.
func TestModelPickerListsTheOffering(t *testing.T) {
	t.Parallel()
	m, _ := seededPicker(t, testOpts)

	m, cmd := typeCommand(t, m, "/model")
	if cmd != nil {
		t.Error("/model returned a Cmd; opening the picker launches no worker")
	}
	if !m.picker.open || m.picker.kind != pickerModel {
		t.Fatalf("picker = {open:%v kind:%v}, want an open model picker", m.picker.open, m.picker.kind)
	}
	if m.picker.selected != 0 {
		t.Errorf("selected = %d, want the first row — no row is the current one any more", m.picker.selected)
	}

	got := plain(m.View())
	for _, want := range []string{"switch model — test-host", "other-model", "16k", pickerHint} {
		if !strings.Contains(got, want) {
			t.Errorf("the pane is missing %q:\n%s", want, got)
		}
	}
	want := []popupRow{{"other-model", "— 16k"}}
	rows := m.pickerRows()
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %v, want %v — only the advertised models the session is NOT bound to", rows, want)
	}
	for _, cell := range rows[0] {
		if strings.Contains(cell, "current") {
			t.Errorf("rows[0] = %v, want no current marker in an offering that excludes the current row", rows[0])
		}
	}
}

// A beat landing under an open picker refreshes the offering in place, and a selection the shorter
// list can no longer hold is clamped rather than left pointing past the end.
func TestModelPickerFollowsTheOfferingWhileOpen(t *testing.T) {
	t.Parallel()
	m, _ := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat()) // two offered rows once the bound model is excluded
	m, _ = typeCommand(t, m, "/model")
	m = step(t, m, keyDown())
	if m.picker.selected != 1 {
		t.Fatalf("precondition: selected = %d, want the second row", m.picker.selected)
	}

	// The server drops back to serving what the session is bound to plus one alternative.
	m = foldBeatMsg(t, m, twoModelBeat())

	if !m.picker.open {
		t.Fatal("the picker closed on a beat; a refreshed offering must not dismiss it")
	}
	if m.picker.selected != 0 {
		t.Errorf("selected = %d, want 0 — the selection is clamped into the shorter list", m.picker.selected)
	}
	if got := m.pickerRows(); len(got) != 1 {
		t.Errorf("rows = %v, want the refreshed one-row offering", got)
	}
}

// Esc closes the picker and moves nothing.
func TestModelPickerEscCloses(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m, _ = typeCommand(t, m, "/model")

	m = step(t, m, keyEsc())

	if m.picker.open {
		t.Error("esc left the picker open")
	}
	if len(rb.calls) != 0 {
		t.Errorf("rebind calls = %v, want none — esc binds nothing", rb.calls)
	}
}

// ----------------------------------------------------------------------------
// Accepting a row
// ----------------------------------------------------------------------------

// Accepting a row drives the EXISTING rebind orchestration: the seam is called with the picked id
// and its window, the display adopts what came back, the start-up box is restated, and the change
// is worded by rebindNote — no second set of strings.
func TestModelPickerAcceptRebindsThroughTheSeam(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m, _ = typeCommand(t, m, "/model")

	m, cmd := stepCmd(t, m, keyEnter())

	if cmd != nil {
		t.Error("an accepted row returned a Cmd; the rebind runs on the Update loop")
	}
	if m.picker.open {
		t.Error("the picker stayed open after an accept")
	}
	want := []rebindCall{{model: "other-model", window: 16384}}
	if len(rb.calls) != 1 || rb.calls[0] != want[0] {
		t.Fatalf("rebind calls = %v, want %v", rb.calls, want)
	}
	if m.opts.Model != "other-model" || m.opts.ContextWindow != 16384 {
		t.Errorf("opts = {%q %d}, want the picked binding adopted", m.opts.Model, m.opts.ContextWindow)
	}
	if got := plain(m.View()); !strings.Contains(got, "model changed: test-model → other-model") {
		t.Errorf("the change is not worded in the transcript:\n%s", got)
	}
	// The box's facts were frozen when it was seeded; applyRebind restates it in place.
	if got := plainTranscript(m); !strings.Contains(got, "other-model") {
		t.Errorf("the start-up box was not restated with the new binding:\n%s", got)
	}
}

// The flap-back pin: a pick records itself as the last OBSERVATION, so the next beat reporting the
// picked model measures as "nothing new" and binds nothing back. Without it, a multi-model server
// still resolving the old discovery hint would yank the session back within one Interval.
func TestModelPickerPickSurvivesTheNextBeat(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m, _ = typeCommand(t, m, "/model")
	m, _ = stepCmd(t, m, keyEnter())
	notesBefore := len(noteTexts(m))

	m = foldBeatMsg(t, m, offerBeat("other-model", 16384,
		heartbeat.ModelSummary{ID: "test-model", ContextWindow: 32768},
		heartbeat.ModelSummary{ID: "other-model", ContextWindow: 16384},
	))

	if len(rb.calls) != 1 {
		t.Errorf("rebind calls = %v, want only the pick's own — the beat had nothing new to report", rb.calls)
	}
	if m.opts.Model != "other-model" {
		t.Errorf("opts.Model = %q, want the session still on the picked model", m.opts.Model)
	}
	if got := noteTexts(m); len(got) != notesBefore {
		t.Errorf("notes = %v, want nothing added by a beat that changed nothing", got)
	}
}

// A refused rebind leaves every binding exactly where it was and says so once, in the heartbeat's
// own words (rebindFailNote).
func TestModelPickerAcceptReportsARefusedRebind(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	rb.answer = func(string, int) (RebindResult, error) { return RebindResult{}, errors.New("engine busy") }
	m, _ = typeCommand(t, m, "/model")

	m, _ = stepCmd(t, m, keyEnter())

	if m.opts.Model != "test-model" || m.opts.ContextWindow != 32768 {
		t.Errorf("opts = {%q %d}, want the bindings unmoved by a refused rebind", m.opts.Model, m.opts.ContextWindow)
	}
	want := rebindFailNote("test-model", "other-model", errors.New("engine busy"))
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("last note = %v, want %q", got, want)
	}
}

// NAMING the model the session is already on is ANSWERED, not ignored — an explicit act deserves a
// reply — and drives no seam. No ROW can reach this any more (that row is not offered), so the
// argument form is the one route left to it.
func TestModelCommandNamingTheBoundModelIsANote(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)

	m, _ = typeCommand(t, m, "/model test-model")

	if m.picker.open {
		t.Error("the argument form opened an overlay")
	}
	if len(rb.calls) != 0 {
		t.Errorf("rebind calls = %v, want none — the session is already on that model", rb.calls)
	}
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != "already bound to test-model" {
		t.Errorf("notes = %v, want the already-bound answer", got)
	}
}

// ----------------------------------------------------------------------------
// The argument form
// ----------------------------------------------------------------------------

func TestModelCommandArgumentForm(t *testing.T) {
	t.Parallel()
	t.Run("known id switches without an overlay", func(t *testing.T) {
		t.Parallel()
		m, rb := seededPicker(t, testOpts)

		m, _ = typeCommand(t, m, "/model other-model")

		if m.picker.open {
			t.Error("the argument form opened an overlay; it takes the id directly")
		}
		want := rebindCall{model: "other-model", window: 16384}
		if len(rb.calls) != 1 || rb.calls[0] != want {
			t.Fatalf("rebind calls = %v, want [%v]", rb.calls, want)
		}
		if m.opts.Model != "other-model" {
			t.Errorf("opts.Model = %q, want the named model bound", m.opts.Model)
		}
	})

	t.Run("unknown id points at the bare form", func(t *testing.T) {
		t.Parallel()
		m, rb := seededPicker(t, testOpts)

		m, _ = typeCommand(t, m, "/model nope")

		if m.picker.open {
			t.Error("an unknown id opened an overlay")
		}
		if len(rb.calls) != 0 {
			t.Errorf("rebind calls = %v, want none", rb.calls)
		}
		want := `unknown model "nope" — /model with no argument lists what the server serves`
		if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("notes = %v, want %q", got, want)
		}
	})

	t.Run("surplus arguments earn the usage line", func(t *testing.T) {
		t.Parallel()
		m, rb := seededPicker(t, testOpts)

		m, _ = typeCommand(t, m, "/model a b")

		if m.picker.open {
			t.Error("a usage error opened an overlay")
		}
		if len(rb.calls) != 0 {
			t.Errorf("rebind calls = %v, want none", rb.calls)
		}
		if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != modelUsage {
			t.Errorf("notes = %v, want %q", got, modelUsage)
		}
	})
}

// ----------------------------------------------------------------------------
// The effort override a pick is judged against
// ----------------------------------------------------------------------------

// reasoningSupport is one model's advertised thinking-effort answer: the reasoning dialect and the
// level vocabulary that model named for itself (domain.EffortSupport).
func reasoningSupport(levels ...string) domain.EffortSupport {
	return domain.EffortSupport{
		Supported: true, Dialect: domain.EffortDialectReasoning, Efforts: levels,
	}
}

// A `/model` pick judges the live session effort override against the model it is picking INTO,
// never against the one the session is leaving: the vocabulary is a property of the MODEL, both are
// advertised on the same beat, and only the target's can say whether the next request would fail.
// Judged against the model being left, a switch OUT of a restrictive model dropped an override the
// target offers, and a switch INTO one kept an override the target refuses until a beat happened to
// land — the pick has no beat of its own, so the entry it names is the whole evidence (ADR 0060 D8).
func TestModelPickJudgesTheOverrideAgainstThePickedModel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		active       domain.EffortSupport // what the model the session is LEAVING advertises
		picked       domain.EffortSupport // what the model being picked advertises
		wantOverride domain.ThinkingEffort
		wantCleared  bool
	}{
		{
			name:        "the target rules it out — cleared at the pick, though the model left offers it",
			active:      reasoningSupport("low", "medium", "high"),
			picked:      reasoningSupport("low", "medium"),
			wantCleared: true,
		},
		{
			name:         "the target offers it — kept, though the model left rules it out",
			active:       reasoningSupport("low", "medium"),
			picked:       reasoningSupport("low", "medium", "high"),
			wantOverride: domain.EffortHigh,
		},
		{
			name:         "the target reports no set — kept, and the next beat judges it",
			active:       reasoningSupport("low", "medium"),
			picked:       domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs},
			wantOverride: domain.EffortHigh,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rb := &fakeRebind{}
			m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)
			beat := offerBeat("test-model", 32768,
				heartbeat.ModelSummary{ID: "test-model", ContextWindow: 32768, EffortSupport: tt.active},
				heartbeat.ModelSummary{ID: "other-model", ContextWindow: 16384, EffortSupport: tt.picked},
			)
			beat.EffortSupport = tt.active // the beat's own answer is about the ACTIVE model
			m = foldBeatMsg(t, m, beat)
			m.eng.SetEffortOverride(domain.EffortHigh)

			// One Update, no beat in between: the pick is the whole evidence the clear decides from.
			m, _ = typeCommand(t, m, "/model other-model")

			if m.opts.Model != "other-model" {
				t.Fatalf("opts.Model = %q, want the pick bound", m.opts.Model)
			}
			if override, _ := m.eng.ThinkingEffort(); override != tt.wantOverride {
				t.Errorf("override after the pick = %q, want %q", override, tt.wantOverride)
			}
			notes := countNotes(m, "effort override")
			if !tt.wantCleared {
				if notes != 0 {
					t.Errorf("clear notes = %d, want none — a kept override is silent; notes = %q",
						notes, noteTexts(m))
				}
				return
			}
			want := `effort override "high" is not offered by other-model — cleared; back to auto`
			if notes != 1 || countNotes(m, want) != 1 {
				t.Errorf("notes = %q, want exactly one reading %q", noteTexts(m), want)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// Recording the pick — the `model:` key (remember-model)
// ----------------------------------------------------------------------------

// seededModelRecording is seededPicker with the model-recording seam wired too — the state a human is
// in when `remember-model:` is on and a /model pick is also the choice their server comes back on.
func seededModelRecording(t *testing.T, rec *fakeRecorder) (Model, *fakeRebind) {
	t.Helper()
	opts := testOpts
	opts.Config = fakeConfigHost{recordModelChoice: rec.record}
	return seededPicker(t, opts)
}

// An accepted ROW is an explicit pick, so it reaches the recording seam exactly once with the id that
// bound, and the note says the key now names it.
func TestModelPickerAcceptRecordsTheChoice(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{saved: true}
	m, _ := seededModelRecording(t, rec)
	m, _ = typeCommand(t, m, "/model")

	m, _ = stepCmd(t, m, keyEnter())

	if want := []string{"other-model"}; !reflect.DeepEqual(rec.names, want) {
		t.Fatalf("recorded ids = %v, want %v — the pick is what this server starts on next", rec.names, want)
	}
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != modelSavedNote {
		t.Errorf("notes = %v, want %q last", got, modelSavedNote)
	}
}

// "/model <id>" is the same explicit act down the same bind path, so it records on the same terms —
// which is the whole reason the recording hangs off bindPickedModel and not off either caller.
func TestModelCommandArgumentFormRecordsTheChoice(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{saved: true}
	m, _ := seededModelRecording(t, rec)

	m, _ = typeCommand(t, m, "/model other-model")

	if want := []string{"other-model"}; !reflect.DeepEqual(rec.names, want) {
		t.Fatalf("recorded ids = %v, want %v", rec.names, want)
	}
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != modelSavedNote {
		t.Errorf("notes = %v, want %q last", got, modelSavedNote)
	}
}

// The renderer cannot tell a writable pick from one the binary skips — the toggle off, an unlisted
// server, a launcher-fronted entry — so it offers every explicit pick and believes the answer: false
// with no error is announced as nothing at all.
func TestModelPickRecordedFalseClaimsNothing(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{} // the binary's silent skip: no write, no error
	m, _ := seededModelRecording(t, rec)

	m, _ = typeCommand(t, m, "/model other-model")

	if want := []string{"other-model"}; !reflect.DeepEqual(rec.names, want) {
		t.Fatalf("recorded ids = %v, want %v — the binary decides, the renderer asks", rec.names, want)
	}
	for _, note := range noteTexts(m) {
		if note == modelSavedNote {
			t.Errorf("notes = %v, want no saved line for a write that never happened", noteTexts(m))
		}
	}
	if m.opts.Model != "other-model" {
		t.Errorf("opts.Model = %q, want the pick bound whatever the recording answered", m.opts.Model)
	}
}

// A write that could not land is a footnote and never an undo: the session is on the picked model
// either way, and the warning follows the change it is a footnote to.
func TestModelPickRecordingFailureWarnsAndKeepsTheBinding(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{err: errors.New("config.yaml is a directory")}
	m, _ := seededModelRecording(t, rec)

	m, _ = typeCommand(t, m, "/model other-model")

	if m.opts.Model != "other-model" {
		t.Errorf("opts.Model = %q, want the binding kept — a failed recording undoes nothing", m.opts.Model)
	}
	want := "could not record the model choice: config.yaml is a directory"
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q last", got, want)
	}
}

// An unwired seam is the ordinary hand-built Options and the pre-remember-model behaviour: the pick
// binds, and nothing is recorded or claimed.
func TestModelPickWithNoRecordingSeamStillBinds(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts) // testOpts wires no ConfigHost

	m, _ = typeCommand(t, m, "/model other-model")

	if len(rb.calls) != 1 || m.opts.Model != "other-model" {
		t.Fatalf("rebind calls = %v, opts.Model = %q — want the pick bound through the unwired seam",
			rb.calls, m.opts.Model)
	}
	for _, note := range noteTexts(m) {
		if note == modelSavedNote {
			t.Errorf("notes = %v, want no saved line from a seam nobody wired", noteTexts(m))
		}
	}
}

// A pick that did not BIND is not a choice to remember: the rebind was refused, the session is still
// on the old model, and writing the new id would leave the file describing a server nobody is on.
func TestModelPickRefusedRebindRecordsNothing(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{saved: true}
	m, rb := seededModelRecording(t, rec)
	rb.answer = func(string, int) (RebindResult, error) { return RebindResult{}, errors.New("engine busy") }

	m, _ = typeCommand(t, m, "/model other-model")

	if len(rec.names) != 0 {
		t.Errorf("recorded ids = %v, want none — a refused rebind bound nothing to remember", rec.names)
	}
	if m.opts.Model != "test-model" {
		t.Errorf("opts.Model = %q, want the session left where it was", m.opts.Model)
	}
}

// The rule the whole feature turns on (design call 4): a rebind the HEARTBEAT observed is news about
// the server, not a choice — the same orchestration runs, and the recording seam is never consulted.
func TestHeartbeatObservedRebindRecordsNothing(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{saved: true}
	m, rb := seededModelRecording(t, rec)

	foldBeatMsg(t, m, upBeat("other-model", 16384))

	if len(rb.calls) != 1 {
		t.Fatalf("rebind calls = %v, want the observed change applied", rb.calls)
	}
	if len(rec.names) != 0 {
		t.Errorf("recorded ids = %v, want none — a passive rebind writes no config", rec.names)
	}
}

// Naming the model already bound rebinds nothing and records everything: it is the ONE pin available
// to a human the heartbeat (or start-up) put on that model, so the pick reaches the seam anyway and
// the saved line follows the already-bound answer it is a consequence of.
func TestModelNamingTheBoundModelRecordsThePin(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{saved: true}
	m, rb := seededModelRecording(t, rec)

	m, _ = typeCommand(t, m, "/model test-model")

	if len(rb.calls) != 0 {
		t.Fatalf("rebind calls = %v, want none — the session is already on that model", rb.calls)
	}
	if want := []string{"test-model"}; !reflect.DeepEqual(rec.names, want) {
		t.Fatalf("recorded ids = %v, want %v — pinning what the beat chose is the whole act", rec.names, want)
	}
	got := noteTexts(m)
	if len(got) < 2 {
		t.Fatalf("notes = %v, want the already-bound answer and the saved line under it", got)
	}
	if want := "already bound to test-model"; got[len(got)-2] != want {
		t.Errorf("notes = %v, want %q stated first", got, want)
	}
	if got[len(got)-1] != modelSavedNote {
		t.Errorf("notes = %v, want %q last", got, modelSavedNote)
	}
}

// /model is idle-only by the commandSpecs table, so a line typed mid-run is queued to run at idle
// instead of running now — the tag the dropdown shows and what ⏎ does are one rule.
func TestModelCommandIsIdleOnly(t *testing.T) {
	t.Parallel()
	if spec, ok := commandByName("model"); !ok || spec.whileRunning || !spec.takesArgs {
		t.Fatalf("commandSpec = %+v, want an idle-only verb that reads its arguments", spec)
	}
	m := newTestModelEng(t, &fakeEngine{}, testOpts)
	m, _ = typeCommand(t, m, "open the exchange")
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v, want running", m.state)
	}

	m, _ = typeCommand(t, m, "/model")

	if m.picker.open {
		t.Error("the picker opened mid-run; /model is idle-only")
	}
	if got := plain(m.View()); !strings.Contains(got, "queued command: /model") {
		t.Errorf("the queued-command row is missing from the band:\n%s", got)
	}
}

// ----------------------------------------------------------------------------
// Degrades — each an honest note and no overlay
// ----------------------------------------------------------------------------

func TestModelCommandDegradesWithAnHonestNote(t *testing.T) {
	t.Parallel()
	t.Run("heartbeat unwired", func(t *testing.T) {
		t.Parallel()
		m := newTestModelEng(t, &fakeEngine{}, testOpts)

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, "/model needs the upstream monitor — not wired")
	})

	t.Run("server offline", func(t *testing.T) {
		t.Parallel()
		rb := &fakeRebind{}
		m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)
		m = foldBeatMsg(t, m, twoModelBeat())
		m = foldBeatMsg(t, m, downBeat("dial tcp: refused"))
		m = foldBeatMsg(t, m, downBeat("dial tcp: refused"))
		if !m.hb.offline {
			t.Fatalf("precondition: the model is not offline after two failed beats")
		}
		rb.calls = nil

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, m.upstreamBlockNote())
		if len(rb.calls) != 0 {
			t.Errorf("rebind calls = %v, want none while offline", rb.calls)
		}
	})

	t.Run("display-frozen heartbeat", func(t *testing.T) {
		t.Parallel()
		m := wireHeartbeat(t, testOpts, &fakeHeartbeat{}) // no Rebind seam
		m = foldBeatMsg(t, m, twoModelBeat())

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, "model switching is unavailable — the display is read-only")
	})

	t.Run("nothing advertised yet", func(t *testing.T) {
		t.Parallel()
		m := wireRebind(t, testOpts, &fakeHeartbeat{}, &fakeRebind{})
		m = foldBeatMsg(t, m, heartbeat.Beat{State: heartbeat.Up, ActiveModel: "test-model", ContextWindow: 32768})

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, "the server has not advertised any models yet")
	})

	t.Run("nothing but what the session is already bound to", func(t *testing.T) {
		t.Parallel()
		// The rung below "nothing advertised yet": the server answered, but everything it serves is
		// what this session is on — so the exclusion empties the offering and the note takes over.
		m := wireRebind(t, testOpts, &fakeHeartbeat{}, &fakeRebind{})
		m = foldBeatMsg(t, m, upBeat("test-model", 32768))

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, noOtherModelNote)
	})
}

// assertPickerDegrade pins one degrade: the overlay never opened and the last note is the honest
// line that says why.
func assertPickerDegrade(t *testing.T, m Model, want string) {
	t.Helper()
	if m.picker.open {
		t.Error("the picker opened; a degrade must open no overlay")
	}
	if m.renderPicker() != "" {
		t.Error("a pane was painted for a picker that never opened")
	}
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q", got, want)
	}
}

// ----------------------------------------------------------------------------
// /server harness
// ----------------------------------------------------------------------------

// twoServers is the /server fixture: the endpoint testOpts launched on, under the alias its footer
// shows, beside a second configured server to move to.
var twoServers = []ServerChoice{
	{Name: "test-host", Endpoint: "http://localhost:1234"},
	{Name: "remote", Endpoint: "http://remote:8080"},
}

// siblingServers are two entries pointing at ONE endpoint, the shape that separates an identity by
// name from an identity by URL. The session is on the first of them (testOpts.HostAlias).
var siblingServers = []ServerChoice{
	{Name: "test-host", Endpoint: "http://localhost:1234"},
	{Name: "twin", Endpoint: "http://localhost:1234"},
}

// siblingSwitch answers for that list the way the binary would: whichever entry was named is now the
// session's, on the endpoint they share. The default fakeSwitch answer only knows twoServers, and an
// unknown-name error would hide the very move these tests are about.
func siblingSwitch() *fakeSwitch {
	return &fakeSwitch{answer: func(name string) (ServerSwitchResult, error) {
		return ServerSwitchResult{
			Endpoint:      siblingServers[0].Endpoint,
			HostAlias:     name,
			ContextWindow: remoteWindow,
		}, nil
	}}
}

// staticServers is the [ServerHost.List] answer a test that never changes its list wires: the same
// choices every time it is asked, which is what a session whose `servers:` block nobody edits has.
func staticServers(servers []ServerChoice) func() []ServerChoice {
	return func() []ServerChoice { return servers }
}

// fakeServerHost is the per-family stand-in for [ServerHost] (ADR 0054 decision 6): one func per act,
// and the DOCUMENTED unwired answer for every act a test leaves nil. That is what keeps the
// per-member degrades provable one at a time — "this session can list servers but cannot move onto
// one", "the display is frozen because nothing applies what a beat observes" — without a fake per
// combination of wired halves.
//
// It is a pointer receiver because the spies behind its funcs are, and because [serverSeams] adds one
// member at a time to a host a helper wired before it.
type fakeServerHost struct {
	list     func() []ServerChoice
	switchTo func(name string) (ServerSwitchResult, error)
	bind     func(name string) (ServerSwitchResult, error)
	record   func(name string) (bool, error)
	beat     func(context.Context) heartbeat.Beat
	rebind   func(model string, window int, dialect domain.EffortDialect) (RebindResult, error)
	follow   func(name string) (ServerFallbackResult, error)
}

// Acts reports exactly the members this fake was wired with, so one nil func is one per-member
// degrade and a bare &fakeServerHost{} is the wired host that can do nothing at all.
func (h *fakeServerHost) Acts() ServerActs {
	return ServerActs{
		CanObserve: h.beat != nil,
		CanRebind:  h.rebind != nil,
		CanSwitch:  h.switchTo != nil,
		CanBind:    h.bind != nil,
	}
}

// Beat answers the zero Beat when nothing was wired; CanObserve is false then, so nothing asks it.
func (h *fakeServerHost) Beat(ctx context.Context) heartbeat.Beat {
	if h.beat == nil {
		return heartbeat.Beat{}
	}
	return h.beat(ctx)
}

// Rebind answers with an error when nothing was wired; CanRebind is false then, so nothing asks it.
func (h *fakeServerHost) Rebind(model string, window int, dialect domain.EffortDialect) (RebindResult, error) {
	if h.rebind == nil {
		return RebindResult{}, errors.New("this host does not rebind")
	}
	return h.rebind(model, window, dialect)
}

// List answers with no servers — the "nothing to switch to" degrade, which `/server` words itself.
func (h *fakeServerHost) List() []ServerChoice {
	if h.list == nil {
		return nil
	}
	return h.list()
}

// Switch answers with an error, the only way an act with a result can say it cannot act.
func (h *fakeServerHost) Switch(name string) (ServerSwitchResult, error) {
	if h.switchTo == nil {
		return ServerSwitchResult{}, errors.New("this host does not switch servers")
	}
	return h.switchTo(name)
}

// Bind answers as Switch does, and a pre-bound session then stays pre-bound.
func (h *fakeServerHost) Bind(name string) (ServerSwitchResult, error) {
	if h.bind == nil {
		return ServerSwitchResult{}, errors.New("this host does not bind servers")
	}
	return h.bind(name)
}

// RecordChoice answers "not recorded, and nothing went wrong" — the silent skip a name no `servers:`
// entry holds earns, and the whole answer of a host that records nothing.
func (h *fakeServerHost) RecordChoice(name string) (bool, error) {
	if h.record == nil {
		return false, nil
	}
	return h.record(name)
}

// FollowFallback answers with an error when nothing was wired — a host with nothing to follow.
func (h *fakeServerHost) FollowFallback(name string) (ServerFallbackResult, error) {
	if h.follow == nil {
		return ServerFallbackResult{}, errors.New("this host follows no fallback")
	}
	return h.follow(name)
}

// serverSeams is the [ServerHost] fake opts carries, created on the spot when it carries none. Every
// test wires the family through it so a helper that adds one member — wireHeartbeat's beat over a
// list its caller wired — finds the members that are already there instead of replacing them.
func serverSeams(opts *Options) *fakeServerHost {
	host, ok := opts.Server.(*fakeServerHost)
	if !ok {
		host = &fakeServerHost{}
		opts.Server = host
	}
	return host
}

// remoteWindow is the `context-window:` pin the fake switch reports back — GLOBAL config, so it
// survives the move, which is what lets a test tell an adopted result from a cleared one.
const remoteWindow = 8192

// fakeSwitch stands in for the composition root's switch closure: it records every server name it
// was asked to move to and answers with what the binary would have returned — the entry's endpoint,
// its name as the new alias, and the surviving window pin. It is called synchronously on the test's
// own goroutine, so it needs no guard.
type fakeSwitch struct {
	calls  []string
	answer func(name string) (ServerSwitchResult, error)
}

func (f *fakeSwitch) switchTo(name string) (ServerSwitchResult, error) {
	f.calls = append(f.calls, name)
	if f.answer != nil {
		return f.answer(name)
	}
	for _, choice := range twoServers {
		if choice.Name == name {
			return ServerSwitchResult{
				Endpoint:      choice.Endpoint,
				HostAlias:     choice.Name,
				ContextWindow: remoteWindow,
			}, nil
		}
	}
	return ServerSwitchResult{}, errors.New("unknown server " + name)
}

// seededServers is a ready model with all three upstream seams wired and one beat folded — the
// state a human is in when they type /server.
func seededServers(t *testing.T, sw *fakeSwitch) (Model, *fakeRebind) {
	t.Helper()
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = staticServers(twoServers), sw.switchTo
	return seededPicker(t, opts)
}

// ----------------------------------------------------------------------------
// The server picker
// ----------------------------------------------------------------------------

// /server lists the configured servers, marks the one this session is on (by entry name, the identity
// the binary assembled the list by) and opens on it.
func TestServerPickerListsTheConfiguredServers(t *testing.T) {
	t.Parallel()
	m, _ := seededServers(t, &fakeSwitch{})

	m, cmd := typeCommand(t, m, "/server")

	if cmd != nil {
		t.Error("/server returned a Cmd; opening the picker switches nothing yet")
	}
	if !m.picker.open || m.picker.kind != pickerServer {
		t.Fatalf("picker = {open:%v kind:%v}, want an open server picker", m.picker.open, m.picker.kind)
	}
	if m.picker.selected != 0 {
		t.Errorf("selected = %d, want 0 — the picker opens on the server the session is on", m.picker.selected)
	}
	got := plain(m.View())
	for _, want := range []string{"switch server", "test-host", "http://remote:8080", pickerHint} {
		if !strings.Contains(got, want) {
			t.Errorf("the pane is missing %q:\n%s", want, got)
		}
	}
	rows := m.pickerRows()
	if len(rows) != 2 {
		t.Fatalf("rows = %v, want one per configured server", rows)
	}
	const markCell = 2 // ["name", "— endpoint", "· current"]
	if got := rows[0][markCell]; got != currentRowCell {
		t.Errorf("rows[0] mark cell = %q, want the current server marked %q", got, currentRowCell)
	}
	if got := rows[1][markCell]; got != "" {
		t.Errorf("rows[1] mark cell = %q, want an empty cell on a server the session is not on", got)
	}
}

// Two configured entries may point at ONE endpoint — the same box reached under two names, each with
// its own key source — and what tells them apart is the NAME (ADR 0036 decision 1), which is what
// [Options.HostAlias] holds. So the mark sits on the bound entry alone, picking its sibling is a real
// switch (the key source rebinds, and the pin records the entry the human named), and re-picking the
// bound entry is still the already-on answer.
func TestServerEntriesSharingAnEndpointAreToldApartByName(t *testing.T) {
	t.Parallel()
	t.Run("only the bound entry is marked", func(t *testing.T) {
		t.Parallel()
		m, _ := seededSiblings(t, &fakeSwitch{}, &fakeRecorder{saved: true})

		m, _ = typeCommand(t, m, "/server")

		if m.picker.selected != 0 {
			t.Errorf("selected = %d, want the bound entry's row, not its same-endpoint sibling", m.picker.selected)
		}
		rows := m.pickerRows()
		if len(rows) != 2 {
			t.Fatalf("rows = %v, want one per configured entry", rows)
		}
		const markCell = 2 // ["name", "— endpoint", "· current"]
		if got := rows[0][markCell]; got != currentRowCell {
			t.Errorf("rows[0] mark cell = %q, want the bound entry marked %q", got, currentRowCell)
		}
		if got := rows[1][markCell]; got != "" {
			t.Errorf("rows[1] mark cell = %q, want no mark on a sibling that only shares the endpoint", got)
		}
	})

	t.Run("picking the sibling switches", func(t *testing.T) {
		t.Parallel()
		sw, rec := siblingSwitch(), &fakeRecorder{saved: true}
		m, _ := seededSiblings(t, sw, rec)

		m, _ = typeCommand(t, m, "/server")
		m = step(t, m, keyDown())
		m, _ = stepCmd(t, m, keyEnter())

		if want := []string{"twin"}; !reflect.DeepEqual(sw.calls, want) {
			t.Fatalf("switch calls = %v, want %v — a different entry is a move, whatever URL it names", sw.calls, want)
		}
		if want := []string{"twin"}; !reflect.DeepEqual(rec.names, want) {
			t.Errorf("recorded names = %v, want %v — the pin names the entry, so it is truthful", rec.names, want)
		}
		if m.opts.HostAlias != "twin" {
			t.Errorf("HostAlias = %q, want the sibling adopted as the session's entry", m.opts.HostAlias)
		}
		for _, note := range noteTexts(m) {
			if strings.Contains(note, "already on") {
				t.Errorf("notes = %v, want no already-on answer for a real switch", noteTexts(m))
				break
			}
		}
	})

	t.Run("re-picking the bound entry answers and records", func(t *testing.T) {
		t.Parallel()
		sw, rec := siblingSwitch(), &fakeRecorder{saved: true}
		m, _ := seededSiblings(t, sw, rec)

		m, _ = typeCommand(t, m, "/server")
		m, _ = stepCmd(t, m, keyEnter())

		if len(sw.calls) != 0 {
			t.Fatalf("switch calls = %v, want none — the session is already on that entry", sw.calls)
		}
		if want := []string{"test-host"}; !reflect.DeepEqual(rec.names, want) {
			t.Errorf("recorded names = %v, want %v", rec.names, want)
		}
		want := "already on test-host (http://localhost:1234)"
		if got := noteTexts(m); len(got) < 2 || got[len(got)-2] != want {
			t.Errorf("notes = %v, want %q with the saved line under it", got, want)
		}
	})
}

// The happy path, end to end: the seam is called with the picked name, the display adopts what came
// back, the model is UNBOUND, the box is restated, the move is worded — and the new chain's first
// beat fires at once and binds through the ordinary rebind path, announcing itself (a switch is not
// a launch, so the quiet first-contact seed does not apply).
func TestServerSwitchHappyPath(t *testing.T) {
	t.Parallel()
	sw := &fakeSwitch{}
	m, rb := seededServers(t, sw)
	oldGen := m.hb.gen
	m, _ = typeCommand(t, m, "/server")
	m = step(t, m, keyDown())

	m, cmd := stepCmd(t, m, keyEnter())

	if want := []string{"remote"}; !reflect.DeepEqual(sw.calls, want) {
		t.Fatalf("switch calls = %v, want %v", sw.calls, want)
	}
	if m.picker.open {
		t.Error("the picker stayed open after an accept")
	}
	if m.opts.Endpoint != "http://remote:8080" || m.opts.HostAlias != "remote" {
		t.Errorf("opts = {%q %q}, want the switch result adopted", m.opts.Endpoint, m.opts.HostAlias)
	}
	if m.opts.ContextWindow != remoteWindow {
		t.Errorf("opts.ContextWindow = %d, want the surviving pin %d", m.opts.ContextWindow, remoteWindow)
	}
	if m.opts.Model != "" {
		t.Errorf("opts.Model = %q, want the model unbound until the new server's first beat", m.opts.Model)
	}
	if m.hb.gen == oldGen || !m.hb.switched || len(m.hb.models) != 0 || m.hb.everOnline {
		t.Errorf("hb = %+v, want a fresh generation, the switched mark, and no memory of the old server", m.hb)
	}
	if box := m.transcript.entries[0]; box.kind != entryStartup || box.startup.Host != "remote" || box.startup.Model != "" {
		t.Errorf("start-up box = %+v, want it restated on the new server with no model", box.startup)
	}
	want := "switching server: test-host → remote (http://remote:8080)"
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q", got, want)
	}
	// The switch records a move the session made, so its note is its own persisted line — saved with
	// the session record, never folded into the start-up log nor dropped as re-derived chrome.
	if last := m.transcript.entries[len(m.transcript.entries)-1]; last.kind != entryNote || last.text != want || last.ephemeral {
		t.Errorf("last entry = {kind %d, %q, ephemeral %t}, want the switch note on a persisted line",
			last.kind, last.text, last.ephemeral)
	}
	if len(rb.calls) != 0 {
		t.Errorf("rebind calls = %v, want none — the switch binds nothing; the first beat does", rb.calls)
	}

	// The returned Cmd is the new chain's first beat, fired NOW rather than one Interval later.
	if cmd == nil {
		t.Fatal("the switch returned no Cmd — the new server would not be observed for a full Interval")
	}
	// Beside the beat the Cmd may carry the spinner's tick: until that beat binds a model the session
	// is waiting on it, and the status line spins for the wait (busy.go).
	msgs := untickedAll(t, cmd)
	beat, ok := beatMsg{}, len(msgs) == 1
	if ok {
		beat, ok = msgs[0].(beatMsg)
	}
	if !ok {
		t.Fatalf("the switch's Cmd yielded %v, want the new chain's first beatMsg alone", msgs)
	}
	if beat.gen != m.hb.gen {
		t.Errorf("the first beat carries generation %d, want the switched-in %d", beat.gen, m.hb.gen)
	}

	m = foldBeatMsg(t, m, upBeat("remote-model", remoteWindow))

	if want := []rebindCall{{model: "remote-model", window: remoteWindow}}; !reflect.DeepEqual(rb.calls, want) {
		t.Fatalf("rebind calls = %v, want %v — the first beat completes the switch", rb.calls, want)
	}
	if n := countNotes(m, "connected: remote-model"); n != 1 {
		t.Errorf("connected notes = %d, want exactly 1 — a post-switch seed is news; notes = %q",
			n, noteTexts(m))
	}
	if m.blockedUpstream() {
		t.Error("the upstream is still blocked after the new server bound a model")
	}
}

// seededServersRecording is seededServers with the recording seam wired too — the state a human is in
// when a `/server` switch is also a choice the next session can start on.
func seededServersRecording(t *testing.T, sw *fakeSwitch, rec *fakeRecorder) (Model, *fakeRebind) {
	t.Helper()
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list, seams.switchTo, seams.record = staticServers(twoServers), sw.switchTo, rec.record
	return seededPicker(t, opts)
}

// seededSiblings is that same ready session over siblingServers — both seams wired, so a test can
// tell a move onto the same URL from the already-on answer.
func seededSiblings(t *testing.T, sw *fakeSwitch, rec *fakeRecorder) (Model, *fakeRebind) {
	t.Helper()
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list, seams.switchTo, seams.record = staticServers(siblingServers), sw.switchTo, rec.record
	return seededPicker(t, opts)
}

// A switch onto a configured entry is also a CHOICE (ADR 0036 decision 2): the name the session moved
// to goes to the recording seam, and the move's own note says the key now remembers it.
func TestServerSwitchRecordsTheChoice(t *testing.T) {
	t.Parallel()
	sw, rec := &fakeSwitch{}, &fakeRecorder{saved: true}
	m, _ := seededServersRecording(t, sw, rec)

	m, _ = typeCommand(t, m, "/server remote")

	if want := []string{"remote"}; !reflect.DeepEqual(rec.names, want) {
		t.Fatalf("recorded names = %v, want %v — the switch is what the next session starts on", rec.names, want)
	}
	want := "switching server: test-host → remote (http://remote:8080)" + savedChoiceClause
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q", got, want)
	}
}

// The renderer cannot tell a configured row from the synthesized one an override startup earns, so it
// offers every name it was given and believes the answer: a write the binary skipped claims nothing.
func TestServerSwitchOntoAnUnlistedRowClaimsNoRecording(t *testing.T) {
	t.Parallel()
	sw, rec := &fakeSwitch{}, &fakeRecorder{} // the binary's silent skip: no write, no error
	m, _ := seededServersRecording(t, sw, rec)

	m, _ = typeCommand(t, m, "/server remote")

	if want := []string{"remote"}; !reflect.DeepEqual(rec.names, want) {
		t.Fatalf("recorded names = %v, want %v — the binary decides, the renderer asks", rec.names, want)
	}
	want := "switching server: test-host → remote (http://remote:8080)"
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q — an unwritten choice must not be announced as saved", got, want)
	}
	if m.opts.Endpoint != "http://remote:8080" {
		t.Errorf("opts.Endpoint = %q, want the switch itself unaffected by the skipped recording", m.opts.Endpoint)
	}
}

// The recording is best-effort persistence of something already true: a failed write is a footnote
// UNDER the move it belongs to, and the session stays on the server it just moved to.
func TestServerSwitchRecordFailureWarnsAndTheSwitchStands(t *testing.T) {
	t.Parallel()
	sw, rec := &fakeSwitch{}, &fakeRecorder{err: errors.New("permission denied")}
	m, _ := seededServersRecording(t, sw, rec)

	m, _ = typeCommand(t, m, "/server remote")

	if m.opts.Endpoint != "http://remote:8080" || m.opts.HostAlias != "remote" {
		t.Errorf("opts = {%q %q}, want the switch to stand despite the failed recording",
			m.opts.Endpoint, m.opts.HostAlias)
	}
	got := noteTexts(m)
	if len(got) < 2 {
		t.Fatalf("notes = %v, want the move and its warning", got)
	}
	if want := "switching server: test-host → remote (http://remote:8080)"; got[len(got)-2] != want {
		t.Errorf("notes = %v, want %q stated first, with no saved clause", got, want)
	}
	if want := "could not record the server choice: permission denied"; got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q as the last line", got, want)
	}
}

// The /model twin, one server up: naming the server the session is already on switches nothing and
// records the name anyway, because start-up put this session here and the pin is the only thing left
// to ask for. The saved line is a line of its own — there is no move's note to carry the clause.
func TestServerNamingTheActiveServerRecordsThePin(t *testing.T) {
	t.Parallel()
	sw, rec := &fakeSwitch{}, &fakeRecorder{saved: true}
	m, _ := seededServersRecording(t, sw, rec)

	m, _ = typeCommand(t, m, "/server test-host")

	if len(sw.calls) != 0 {
		t.Fatalf("switch calls = %v, want none — the session is already on that server", sw.calls)
	}
	if want := []string{"test-host"}; !reflect.DeepEqual(rec.names, want) {
		t.Fatalf("recorded names = %v, want %v — the entry named is the one to come back on", rec.names, want)
	}
	got := noteTexts(m)
	if len(got) < 2 {
		t.Fatalf("notes = %v, want the already-on answer and the saved line under it", got)
	}
	if want := "already on test-host (http://localhost:1234)"; got[len(got)-2] != want {
		t.Errorf("notes = %v, want %q stated first", got, want)
	}
	if got[len(got)-1] != serverSavedNote {
		t.Errorf("notes = %v, want %q last", got, serverSavedNote)
	}
}

// An unwired seam is the ordinary hand-built Options, and on both twins the re-selection answers
// exactly as it did before the pin existed: the "already …" note, alone, and no panic reaching for a
// recorder nobody supplied.
func TestReSelectionWithNoRecordingSeamAnswersAndNothingMore(t *testing.T) {
	t.Parallel()
	t.Run("model", func(t *testing.T) {
		t.Parallel()
		m, _ := seededPicker(t, testOpts) // testOpts wires no ConfigHost
		before := len(noteTexts(m))

		m, _ = typeCommand(t, m, "/model test-model")

		got := noteTexts(m)
		if len(got) != before+1 || got[len(got)-1] != "already bound to test-model" {
			t.Errorf("notes = %v, want the already-bound answer and nothing else", got)
		}
	})

	t.Run("server", func(t *testing.T) {
		t.Parallel()
		m, _ := seededServers(t, &fakeSwitch{}) // seededServers wires no RecordServerChoice
		before := len(noteTexts(m))

		m, _ = typeCommand(t, m, "/server test-host")

		got := noteTexts(m)
		if len(got) != before+1 || got[len(got)-1] != "already on test-host (http://localhost:1234)" {
			t.Errorf("notes = %v, want the already-on answer and nothing else", got)
		}
	})
}

// Everything still in flight on the old chain lands inert: the switch retired that generation, so a
// beat or a tick from the server the session just left changes nothing and schedules nothing.
func TestServerSwitchRetiresTheOldChain(t *testing.T) {
	t.Parallel()
	m, rb := seededServers(t, &fakeSwitch{})
	oldGen := m.hb.gen
	m, _ = typeCommand(t, m, "/server remote")
	notesBefore := len(noteTexts(m))

	stale, cmd := stepCmd(t, m, beatMsg{gen: oldGen, beat: upBeat("test-model", 32768)})
	if cmd != nil {
		t.Error("a beat from the retired chain re-armed it — two chains would beat at once")
	}
	stale, cmd = stepCmd(t, stale, heartbeatTickMsg{gen: oldGen})
	if cmd != nil {
		t.Error("a tick from the retired chain issued a beat")
	}

	if stale.opts.Model != "" || stale.hb.everOnline {
		t.Errorf("the old chain moved the switched session: model %q, everOnline %v",
			stale.opts.Model, stale.hb.everOnline)
	}
	if len(rb.calls) != 0 {
		t.Errorf("rebind calls = %v, want none from a retired chain", rb.calls)
	}
	if got := noteTexts(stale); len(got) != notesBefore {
		t.Errorf("notes = %v, want nothing added by a retired chain", got)
	}
}

// In the gap between the switch and the first bind there is nothing to send to, and the refusal
// names the NEW endpoint — the async cold start's own wording, reached by a second route.
func TestServerSwitchBlocksSendsUntilTheFirstBind(t *testing.T) {
	t.Parallel()
	sw := &fakeSwitch{}
	opts := testOpts
	rb := &fakeRebind{}
	eng := &fakeEngine{}
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = staticServers(twoServers), sw.switchTo
	seams.rebind, seams.beat = rb.rebind, (&fakeHeartbeat{}).beat
	m := newTestModelEng(t, eng, opts)
	m = foldBeatMsg(t, m, twoModelBeat())

	m, _ = typeCommand(t, m, "/server remote")

	if !m.blockedUpstream() {
		t.Fatal("a session with no model bound is not blocked after a switch")
	}
	m.input.SetValue("what is the capital of France?")
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd != nil || len(eng.submitted) != 0 {
		t.Errorf("a send reached the engine in the unbound gap (submitted %d)", len(eng.submitted))
	}
	want := "cannot send — still connecting to http://remote:8080"
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q", got, want)
	}
}

// The offline debounce goes back to its cold-start posture with the rest of the heartbeat state: a
// new server that is not there says so on its FIRST failed beat, because nothing observed about the
// old server is evidence about this one.
func TestServerSwitchBelievesTheFirstFailureOnTheNewServer(t *testing.T) {
	t.Parallel()
	m, _ := seededServers(t, &fakeSwitch{})
	m, _ = typeCommand(t, m, "/server remote")

	m = foldBeatMsg(t, m, downBeat("connection refused"))

	if !m.hb.offline {
		t.Error("the first failed beat on a freshly switched-to server did not go offline")
	}
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != offlineNote("connection refused") {
		t.Errorf("notes = %v, want %q", got, offlineNote("connection refused"))
	}
}

// A refused switch moves NOTHING: the seam is validate-then-commit all the way down, so the note is
// the whole of the answer.
func TestServerSwitchReportsARefusedSwitch(t *testing.T) {
	t.Parallel()
	sw := &fakeSwitch{answer: func(string) (ServerSwitchResult, error) {
		return ServerSwitchResult{}, errors.New("an exchange is in flight")
	}}
	m, _ := seededServers(t, sw)
	before := m.opts
	beforeGen, beforeBox := m.hb.gen, m.transcript.entries[0]

	m, _ = typeCommand(t, m, "/server remote")

	if m.opts.Endpoint != before.Endpoint || m.opts.HostAlias != before.HostAlias ||
		m.opts.Model != before.Model || m.opts.ContextWindow != before.ContextWindow {
		t.Errorf("upstream opts = {%q %q %q %d}, want them unmoved by a refused switch",
			m.opts.Endpoint, m.opts.HostAlias, m.opts.Model, m.opts.ContextWindow)
	}
	if m.hb.gen != beforeGen || m.hb.switched {
		t.Errorf("hb = %+v, want the live chain untouched by a refused switch", m.hb)
	}
	if got := m.transcript.entries[0]; got.startup != beforeBox.startup {
		t.Errorf("start-up box = %+v, want it unchanged", got.startup)
	}
	want := "could not switch server: an exchange is in flight"
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q", got, want)
	}
}

// ----------------------------------------------------------------------------
// /server — the answers that are notes
// ----------------------------------------------------------------------------

func TestServerCommandAnswersWithoutSwitching(t *testing.T) {
	t.Parallel()
	t.Run("already on it", func(t *testing.T) {
		t.Parallel()
		sw := &fakeSwitch{}
		m, _ := seededServers(t, sw)

		m, _ = typeCommand(t, m, "/server")
		m, _ = stepCmd(t, m, keyEnter())

		if len(sw.calls) != 0 {
			t.Errorf("switch calls = %v, want none — the session is already on that server", sw.calls)
		}
		if m.picker.open {
			t.Error("the picker stayed open after an accept")
		}
		want := "already on test-host (http://localhost:1234)"
		if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("notes = %v, want %q", got, want)
		}
	})

	t.Run("unknown name lists the configured ones", func(t *testing.T) {
		t.Parallel()
		sw := &fakeSwitch{}
		m, _ := seededServers(t, sw)

		m, _ = typeCommand(t, m, "/server nope")

		if len(sw.calls) != 0 {
			t.Errorf("switch calls = %v, want none", sw.calls)
		}
		assertPickerDegrade(t, m, `unknown server "nope" — configured: test-host, remote`)
	})

	t.Run("surplus arguments earn the usage line", func(t *testing.T) {
		t.Parallel()
		sw := &fakeSwitch{}
		m, _ := seededServers(t, sw)

		m, _ = typeCommand(t, m, "/server a b")

		if len(sw.calls) != 0 {
			t.Errorf("switch calls = %v, want none", sw.calls)
		}
		assertPickerDegrade(t, m, serverUsage)
	})

	t.Run("no servers configured", func(t *testing.T) {
		t.Parallel()
		// An empty list and an unwired seam are ONE situation for the human, so they are one line.
		for _, tc := range []struct {
			name string
			opts Options
		}{
			{name: "empty list", opts: func() Options {
				o := testOpts
				serverSeams(&o).switchTo = (&fakeSwitch{}).switchTo
				return o
			}()},
			{name: "unwired seam", opts: func() Options {
				o := testOpts
				serverSeams(&o).list = staticServers(twoServers)
				return o
			}()},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				m, _ := seededPicker(t, tc.opts)

				m, _ = typeCommand(t, m, "/server")

				assertPickerDegrade(t, m, noServersNote)
			})
		}
	})
}

// /server is idle-only by the commandSpecs table: it ends in an engine mutation Agent.SwitchUpstream
// allows only at a quiescent boundary, so a line typed mid-run earns the standing answer.
func TestServerCommandIsIdleOnly(t *testing.T) {
	t.Parallel()
	if spec, ok := commandByName("server"); !ok || spec.whileRunning || !spec.takesArgs {
		t.Fatalf("commandSpec = %+v, want an idle-only verb that reads its arguments", spec)
	}
	sw := &fakeSwitch{}
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = staticServers(twoServers), sw.switchTo
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m, _ = typeCommand(t, m, "open the exchange")
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v, want running", m.state)
	}

	m, _ = typeCommand(t, m, "/server remote")

	if m.picker.open {
		t.Error("the picker opened mid-run; /server is idle-only")
	}
	if len(sw.calls) != 0 {
		t.Errorf("switch calls = %v, want none mid-run", sw.calls)
	}
	if got := plain(m.View()); !strings.Contains(got, "queued command: /server remote") {
		t.Errorf("the queued-command row is missing from the band:\n%s", got)
	}
}

// ----------------------------------------------------------------------------
// /model over the Launch profiles — the launcher's offering (ADR 0029 D3)
// ----------------------------------------------------------------------------
//
// The harness is the launcher fake in actuation_test.go: these rows come from a seam rather than
// from Model state, so these tests script what the launcher's config defines and assert what the
// overlay makes of it. The accept path stops at the LATCH — what happens after it is the actuation
// suite's subject.

// seededLoad is a ready model with the heartbeat, the rebind and the four launcher seams wired —
// the state a human is in when they type /model on a host with a launcher.
func seededLoad(t *testing.T, fake *fakeLauncher) Model {
	t.Helper()
	m, _ := wireLauncher(t, fake)
	return m
}

// With the launcher wired, /model lists what its config defines, in the launcher's own order, and
// each row carries the facts the choice is made on: the backend, the configured context window, the
// port when the profile lives somewhere other than this session's server, and the running mark.
func TestModelPickerListsTheLaunchProfiles(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	m := seededLoad(t, fake)

	m, cmd := typeCommand(t, m, "/model")

	if cmd != nil {
		t.Error("/model returned a Cmd; opening the picker actuates nothing")
	}
	if !m.picker.open || m.picker.kind != pickerLoad {
		t.Fatalf("picker = {open:%v kind:%v}, want the launcher's offering", m.picker.open, m.picker.kind)
	}
	if m.picker.selected != 0 {
		t.Errorf("selected = %d, want the first row — the launcher's order puts favourites first",
			m.picker.selected)
	}
	if got := fake.listCount(); got != 1 {
		t.Errorf("the profile list was read %d times, want exactly one fresh read at open", got)
	}
	// The five-column schema: name, backend, window, elsewhere-port, running mark — an absent tier
	// (alpha serves this session's own address and is not running) is an empty cell, not a short row.
	want := []popupRow{
		{"alpha", "— llamacpp", "· 32k", "", ""},
		{"beta", "— ollama", "· 8k", "(:8081)", "· running"},
	}
	if got := m.pickerRows(); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
	got := plain(m.View())
	// "alpha" is one cell wider than "beta", so the pane pads "beta" out to it: the backends land in
	// one column, which is the whole point of the cell schema.
	for _, want := range []string{loadPickerTitle, "alpha  — llamacpp", "beta   — ollama", pickerHint} {
		if !strings.Contains(got, want) {
			t.Errorf("the pane is missing %q:\n%s", want, got)
		}
	}
}

// Names of different lengths do not stagger the facts beside them: every row starts its backend cell
// at one shared display column, so the offering reads as a table rather than as a ragged list.
func TestModelPickerAlignsTheProfileColumns(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	fake.profiles = []LaunchProfileChoice{
		{Name: "a-much-longer-profile", Backend: "llamacpp", ContextWindow: 32768},
		{Name: "b", Backend: "mlx", ContextWindow: 8192},
	}
	m := seededLoad(t, fake)

	m, _ = typeCommand(t, m, "/model")

	lines := layoutPopupRows(m.th, m.pickerRows())
	if len(lines) != 2 {
		t.Fatalf("rows = %v, want one per offered profile", lines)
	}
	want := ansi.StringWidth("a-much-longer-profile") + len(popupGutter)
	for i, ln := range lines {
		if got := popupCellOffset(t, ln, "—"); got != want {
			t.Errorf("row %d starts its backend column at %d, want %d: %q", i, got, want, ln)
		}
	}
}

// A launcher-supplied address is untrusted text and the port cell is escape-stripped like every
// other cell. net.SplitHostPort validates an address's SHAPE, not its bytes — it rejects "[" and "]"
// but passes an ESC byte straight through — and the popup module truncates ANSI-preserving without
// stripping anything, so an unstripped "\x1bc" (RIS, a full terminal reset) hidden in a profile's
// address would be painted for real. Stripped, the sequence goes whole and the digits around it
// stay.
func TestModelPickerEscapeStripsTheProfilePort(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	fake.profiles = []LaunchProfileChoice{
		{Name: "alpha", Backend: "llamacpp", Addr: "1.2.3.4:\x1bc9999", ContextWindow: 32768},
	}
	m := seededLoad(t, fake)

	m, _ = typeCommand(t, m, "/model")

	rows := m.pickerRows()
	if len(rows) != 1 {
		t.Fatalf("rows = %v, want the one offered profile", rows)
	}
	for i, cell := range rows[0] {
		if strings.ContainsRune(cell, 0x1b) {
			t.Errorf("cell %d = %q carries a raw ESC into the pane", i, cell)
		}
	}
	if got, want := rows[0][3], "(:9999)"; got != want {
		t.Errorf("port cell = %q, want %q", got, want)
	}
}

// The profile this session is ALREADY served by is not offered: the launcher attributes a running
// instance to it at the very address the session is talking to, so loading it would switch nothing.
// A profile running SOMEWHERE ELSE is exactly the switch this verb is for and keeps its row, port
// marker and all.
func TestModelPickerExcludesTheLoadedProfile(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	fake.profiles = []LaunchProfileChoice{
		{Name: "alpha", Backend: "llamacpp", Addr: "localhost:1234", ContextWindow: 32768, Running: true},
		{Name: "beta", Backend: "ollama", Addr: "localhost:8081", ContextWindow: 8192, Running: true},
	}
	m := seededLoad(t, fake)

	m, _ = typeCommand(t, m, "/model")

	if !m.picker.open {
		t.Fatal("the picker did not open; one profile is still switchable")
	}
	want := []popupRow{{"beta", "— ollama", "· 8k", "(:8081)", "· running"}}
	if got := m.pickerRows(); !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v, want %v — the profile serving this session is not a choice", got, want)
	}
}

// An unresolvable session address excludes NOTHING: not knowing where the session points is no
// evidence that a profile points there, and dropping a row on that guess would hide the very
// profile the human came to load.
func TestModelPickerExcludesNothingWithoutASessionAddress(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	fake.profiles = []LaunchProfileChoice{
		{Name: "alpha", Backend: "llamacpp", Addr: "localhost:1234", Running: true},
	}
	m := seededLoad(t, fake)
	m.opts.Endpoint = "://not a url"

	m, _ = typeCommand(t, m, "/model")

	if !m.picker.open || len(m.pickerRows()) != 1 {
		t.Errorf("picker = {open:%v rows:%v}, want the profile still offered", m.picker.open, m.pickerRows())
	}
}

// The rows are re-read on EVERY open (ADR 0029 D4), so a profile added in the launcher's own TUI a
// moment ago is offered here without restarting apogee.
func TestModelPickerReadsTheProfilesFreshOnEveryOpen(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	m := seededLoad(t, fake)
	m, _ = typeCommand(t, m, "/model")
	m = step(t, m, keyEsc())

	fake.profiles = append(fake.profiles, LaunchProfileChoice{Name: "gamma", Backend: "lmstudio"})
	m, _ = typeCommand(t, m, "/model")

	if got := fake.listCount(); got != 2 {
		t.Errorf("the profile list was read %d times, want one read per open", got)
	}
	if got := m.pickerRows(); len(got) != 3 || got[2][0] != "gamma" {
		t.Errorf("rows = %v, want the profile added since the last open", got)
	}
}

// ⏎ on a row hands off to the actuation latch: the overlay closes, the latch is taken for THAT
// profile, and the blocking verb rides the returned Cmd (actuation.go owns everything after this).
func TestModelPickerAcceptTakesTheLatch(t *testing.T) {
	t.Parallel()
	m := seededLoad(t, newLauncher())
	m, _ = typeCommand(t, m, "/model")
	m = step(t, m, keyDown())

	m, cmd := stepCmd(t, m, keyEnter())

	if m.picker.open {
		t.Error("the picker stayed open after an accept")
	}
	if !m.actuation.inFlight || m.actuation.verb != verbLoad || m.actuation.profile != "beta" {
		t.Fatalf("actuation = %+v, want the latch held for the picked profile", m.actuation)
	}
	if cmd == nil {
		t.Error("the accept returned no Cmd — the blocking verb would never run")
	}
}

// Esc closes the picker and actuates nothing.
func TestProfilePickerEscCloses(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	m := seededLoad(t, fake)
	m, _ = typeCommand(t, m, "/model")

	m = step(t, m, keyEsc())

	if m.picker.open {
		t.Error("esc left the picker open")
	}
	if m.actuation.inFlight {
		t.Error("esc took the actuation latch")
	}
	if got := fake.loaded(); len(got) != 0 {
		t.Errorf("loads = %v, want none — esc activates nothing", got)
	}
}

func TestModelCommandProfileArgumentForm(t *testing.T) {
	t.Parallel()
	t.Run("known name activates without an overlay", func(t *testing.T) {
		t.Parallel()
		m := seededLoad(t, newLauncher())

		m, cmd := typeCommand(t, m, "/model beta")

		if m.picker.open {
			t.Error("the argument form opened an overlay; it takes the name directly")
		}
		if !m.actuation.inFlight || m.actuation.profile != "beta" {
			t.Fatalf("actuation = %+v, want the latch held for the named profile", m.actuation)
		}
		if cmd == nil {
			t.Error("the argument form returned no Cmd — the blocking verb would never run")
		}
	})

	t.Run("a profile that is already loaded is still a name", func(t *testing.T) {
		t.Parallel()
		// The exclusion is about the OFFERING. A name the config plainly holds is never "unknown",
		// and re-activating it is the launcher's own idempotent no-op.
		fake := newLauncher()
		fake.profiles = []LaunchProfileChoice{
			{Name: "alpha", Backend: "llamacpp", Addr: "localhost:1234", Running: true},
		}
		m := seededLoad(t, fake)

		m, _ = typeCommand(t, m, "/model alpha")

		if !m.actuation.inFlight || m.actuation.profile != "alpha" {
			t.Fatalf("actuation = %+v, want the named profile activated all the same", m.actuation)
		}
	})

	t.Run("unknown name lists the defined ones", func(t *testing.T) {
		t.Parallel()
		m := seededLoad(t, newLauncher())

		m, _ = typeCommand(t, m, "/model nope")

		if m.actuation.inFlight {
			t.Error("an unknown name took the latch")
		}
		assertPickerDegrade(t, m, `unknown launch profile "nope" — configured: alpha, beta`)
	})

	t.Run("surplus arguments earn the usage line", func(t *testing.T) {
		t.Parallel()
		m := seededLoad(t, newLauncher())

		m, _ = typeCommand(t, m, "/model a b")

		if m.actuation.inFlight {
			t.Error("a usage error took the latch")
		}
		assertPickerDegrade(t, m, modelUsage)
	})
}

// Each rung of the launcher offering's degrade ladder is one honest sentence and no overlay: the
// config the seam reads, the profiles that config was supposed to hold, and the profile list that
// held nothing but what is already loaded.
func TestModelCommandLauncherDegradesWithAnHonestNote(t *testing.T) {
	t.Parallel()
	t.Run("the config could not be read", func(t *testing.T) {
		t.Parallel()
		fake := newLauncher()
		fake.listErr = errors.New("no launcher config at /home/x/.config/llama-launcher/config.yaml")
		m := seededLoad(t, fake)

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, "no launcher config at /home/x/.config/llama-launcher/config.yaml")
	})

	t.Run("no profiles defined", func(t *testing.T) {
		t.Parallel()
		m := seededLoad(t, &fakeLauncher{})

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, noProfilesNote)
	})

	t.Run("the only profile is the one already loaded", func(t *testing.T) {
		t.Parallel()
		fake := newLauncher()
		fake.profiles = []LaunchProfileChoice{
			{Name: "alpha", Backend: "llamacpp", Addr: "localhost:1234", Running: true},
		}
		m := seededLoad(t, fake)

		m, _ = typeCommand(t, m, "/model")

		assertPickerDegrade(t, m, onlyProfileLoadedNote)
	})

	t.Run("the integration reported off is not a degrade at all", func(t *testing.T) {
		t.Parallel()
		// `llama-launcher: off`, or a key cleared mid-session (ADR 0037): the seams stay wired for
		// the session and say so per call. That is the host having no launcher, which /model answers
		// with the models the server itself advertises — exactly what an unwired seam does.
		fake := newLauncher()
		fake.listErr = ErrNoLauncher
		m := seededLoad(t, fake)

		m, _ = typeCommand(t, m, "/model")

		if !m.picker.open || m.picker.kind != pickerModel {
			t.Fatalf("picker = {open:%v kind:%v}, want the advertised-model offering",
				m.picker.open, m.picker.kind)
		}
	})

	t.Run("the argument form takes the same ladder", func(t *testing.T) {
		t.Parallel()
		// A degrade must answer BOTH forms: an argument reaching the accept path past a config that
		// cannot be read would actuate nothing and say nothing.
		fake := newLauncher()
		fake.listErr = errors.New("no launcher config at /home/x/.config/llama-launcher/config.yaml")
		m := seededLoad(t, fake)

		m, _ = typeCommand(t, m, "/model alpha")

		if m.actuation.inFlight {
			t.Error("the argument form took the latch with no config to read")
		}
		assertPickerDegrade(t, m, "no launcher config at /home/x/.config/llama-launcher/config.yaml")
	})
}

// The launcher's offering is NOT gated on the heartbeat — not even on the offline rung, /server's
// posture: bringing a server up is the one useful act while the current one is down, and that is
// exactly what this verb does now.
func TestModelPickerOffersProfilesWhileOffline(t *testing.T) {
	t.Parallel()
	m := seededLoad(t, newLauncher())
	for range offlineFailureThreshold {
		m = foldBeatMsg(t, m, downBeat("dial tcp: refused"))
	}
	if !m.hb.offline {
		t.Fatalf("precondition: the session is not offline after %d failed beats", offlineFailureThreshold)
	}

	m, _ = typeCommand(t, m, "/model")

	if !m.picker.open || m.picker.kind != pickerLoad {
		t.Errorf("picker = {open:%v kind:%v}, want the launcher's offering open while offline",
			m.picker.open, m.picker.kind)
	}
}

// /model is idle-only by the commandSpecs table, and that covers the launcher offering too: it ends
// in a blocking launcher verb that changes the server the running Exchange is talking to.
func TestModelCommandIsIdleOnlyWithTheLauncher(t *testing.T) {
	t.Parallel()
	fake := newLauncher()
	opts := launcherOpts(fake)
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m, _ = typeCommand(t, m, "open the exchange")
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v, want running", m.state)
	}

	m, _ = typeCommand(t, m, "/model alpha")

	if m.picker.open {
		t.Error("the picker opened mid-run; /model is idle-only")
	}
	if m.actuation.inFlight {
		t.Error("the latch was taken mid-run")
	}
	if got := plain(m.View()); !strings.Contains(got, "queued command: /model alpha") {
		t.Errorf("the queued-command row is missing from the band:\n%s", got)
	}
}

// /load is not a verb any more: the launcher's profiles are /model's offering, so the old word earns
// the sole-token typo guard's refusal rather than quietly doing something.
func TestLoadIsNoLongerAVerb(t *testing.T) {
	t.Parallel()
	if spec, ok := commandByName("load"); ok {
		t.Errorf("commandSpecs still carries %+v; /model is the launcher's verb now", spec)
	}
	m := seededLoad(t, newLauncher())

	m, cmd := typeCommand(t, m, "/load")

	if cmd != nil {
		t.Error("/load returned a Cmd; the word names nothing")
	}
	if m.picker.open || m.actuation.inFlight {
		t.Errorf("/load still acted: picker %v, actuation %+v", m.picker.open, m.actuation)
	}
	want := unknownSlashNote("/load")
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want the unknown-slash refusal %q", got, want)
	}
}

// ----------------------------------------------------------------------------
// The filtered view — one seam for rows, count and accept
// ----------------------------------------------------------------------------

// leadRow is the row of rows whose first cell is lead, or nil when none is — so a matched-text case
// built from a kind's real row builder fails loudly if the builder stops offering the row it names.
func leadRow(rows []popupRow, lead string) popupRow {
	for _, row := range rows {
		if len(row) > 0 && row[0] == lead {
			return row
		}
	}
	return nil
}

// The filter reads each kind's MATCHED TEXT and nothing else (ADR 0053, 2026-10-14 amendment): what a
// row says it is — an id, a name, a label and its gloss, a prompt — never the windows, marks, summaries
// or endpoints painted beside it. The match is a case-insensitive substring, and a space is a filter
// character like any other because the overlay is modal and space is no verb inside it. Every kind is
// asked through its own pickerOfferings projection, so a kind whose projection drifted fails here.
func TestPickerFilterMatchesTheRowsMatchedText(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	profile := popupRow{"beta", "— ollama", "· 32k", "(:8081)", runningRowCell}
	tests := []struct {
		name   string
		kind   pickerKind
		row    popupRow
		filter string
		want   bool
	}{
		{"an empty filter keeps every row", pickerModel, popupRow{"Qwen3-Coder", "— 32k"}, "", true},
		{"the filter is case-insensitive", pickerModel, popupRow{"Qwen3-Coder", "— 32k"}, "QWEN3", true},
		{"and so is the row", pickerModel, popupRow{"Qwen3-Coder", "— 32k"}, "coder", true},
		{"a model's window is not its name", pickerModel, popupRow{"Qwen3-Coder", "— 32k"}, "32k", false},
		{"a server matches by name", pickerServer,
			popupRow{"remote", "— http://10.0.0.2:8080/v1", currentRowCell, "· ttft 1.8s"}, "remote", true},
		{"a server's endpoint is not its name", pickerServer,
			popupRow{"remote", "— http://10.0.0.2:8080/v1", currentRowCell, "· ttft 1.8s"}, "10.0.0.2", false},
		{"nor is its current mark", pickerServer,
			popupRow{"remote", "— http://10.0.0.2:8080/v1", currentRowCell, "· ttft 1.8s"}, "current", false},
		{"nor its measured summary", pickerServer,
			popupRow{"remote", "— http://10.0.0.2:8080/v1", currentRowCell, "· ttft 1.8s"}, "ttft", false},
		{"a profile matches by its backend gloss", pickerLoad, profile, "ollama", true},
		{"a filter may span the join between name and gloss", pickerLoad, profile, "beta — ollama", true},
		{"the running mark is live state, not a name", pickerLoad, profile, "run", false},
		{"so is a profile's window", pickerLoad, profile, "32k", false},
		{"and its port", pickerLoad, profile, "8081", false},
		{"a cycle matches by its gloss", pickerCycle, leadRow(cycleRows(), "1h"), "hour", true},
		{"a schedule mode matches by its gloss", pickerScheduleMode,
			leadRow(scheduleModeRows("closed here"), modeLabel(domain.ModeAuto)), "unattended", true},
		{"its unavailable mark does not", pickerScheduleMode,
			leadRow(scheduleModeRows("closed here"), modeLabel(domain.ModeAuto)), "unavailable", false},
		{"a live schedule matches by its every gloss", pickerScheduleStop,
			scheduleStopRows([]schedule.Status{{Name: "log watch", Cycle: 15 * time.Minute, Mode: domain.ModeAuto, InFlight: true}})[0],
			"every 15m", true},
		{"its mode and running mark do not", pickerScheduleStop,
			scheduleStopRows([]schedule.Status{{Name: "log watch", Cycle: 15 * time.Minute, Mode: domain.ModeAuto, InFlight: true}})[0],
			"running", false},
		{"an effort level matches by itself", pickerEffort,
			leadRow(effortRows(domain.EffortSupport{Supported: true}), "high"), "hig", true},
		{"the auto row matches by its gloss", pickerEffort,
			leadRow(effortRows(domain.EffortSupport{Supported: true}), effortAutoLabel), "drop the override", true},
		{"a sub-agents target matches by name", pickerSubAgentsServer,
			popupRow{"gpu-box", "— http://gpu:8080 · fast local 27B", "· ttft 1.8s"}, "gpu-box", true},
		{"its description and summary do not", pickerSubAgentsServer,
			popupRow{"gpu-box", "— http://gpu:8080 · fast local 27B", "· ttft 1.8s"}, "fast local", false},
		{"the sub-agents auto row matches by its label", pickerSubAgentsServer,
			popupRow{subAgentsAutoLabel, subAgentsAutoDescription}, subAgentsAutoLabel, true},
		{"a rung matches by its marker", pickerMode,
			leadRow(modeRows(th), modeMarker(th, domain.ModeAllowEdits)), "allow", true},
		{"and by its gloss", pickerMode,
			leadRow(modeRows(th), modeMarker(th, domain.ModeAllowEdits)), "commands still ask", true},
		{"a fork point matches by its prompt", pickerFork, forkRows([]forkPoint{{text: "fix the parser"}})[0], "parser", true},
		{"never by its ordinal", pickerFork, forkRows([]forkPoint{{text: "fix the parser"}})[0], "1.", false},
		{"a key-migration answer by its gloss", pickerKeyMigration, keyMigrationRows("keychain")[0], "keychain", true},
		{"a sub-agents migration answer by its gloss", pickerSubAgentsMigration,
			subAgentsMigrationRows([]string{"gpu"})[0], "retired flag", true},
		{"a boundary answer by its gloss", pickerWorkflowBoundary, boundaryRows()[1], "keep them", true},
		{"an adoption answer by its label", pickerAdoption, adoptionRows(domain.Proposal{})[2], "reject", true},
		{"a substring the matched text lacks prunes the row", pickerModel, popupRow{"Qwen3-Coder", "— 32k"}, "gemma", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.row == nil {
				t.Fatal("precondition: the kind's row builder no longer offers the row this case names")
			}
			matched := pickerOfferings[tc.kind].matched
			if got := rowMatchesFilter(tc.row, matched, tc.filter); got != tc.want {
				t.Errorf("rowMatchesFilter(%v, %q) = %v over matched text %q, want %v",
					tc.row, tc.filter, got, matched(tc.row), tc.want)
			}
		})
	}
}

// typedFilter is an overlay filter holding text, built exactly as the first keystroke into an open
// overlay builds it (typeIntoOverlayFilter). It exists for the tests that SEED a filter rather than
// type one: the filter is a [lineEditor] behind a [copyOnWriteField], and a field is a widget rather
// than a string, so a test that is not about the typing still has to hand the pane a real one.
func typedFilter(m Model, text string) copyOnWriteField {
	return newCopyOnWriteField(newPopupField(m.opts.CursorShape, m.th.surface, pickerFilterCursor, text))
}

// pickerKindCase is one open picker of one kind, the filter that narrows it to a single row, and the
// assertion that ⏎ took the thing THAT row named — the regression the whole seam exists for, since a
// filtered highlight and an index into the unfiltered offering name different things.
type pickerKindCase struct {
	name   string
	open   func(t *testing.T) (Model, func(*testing.T, Model))
	filter string
	want   string // the first cell of the one row the filter leaves standing
}

// pickerKindCases covers every kind the overlay lists, because the filter is one uniform mechanism
// rather than a /model feature: each case narrows a multi-row offering to a row that is NOT the
// first, so an accept that ignored the mapping would take the wrong one and say so.
func pickerKindCases() []pickerKindCase {
	return []pickerKindCase{
		{
			name:   "advertised models",
			filter: "third",
			want:   "third-model",
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				m, rb := seededPicker(t, testOpts)
				m = foldBeatMsg(t, m, threeModelBeat())
				rb.calls = nil
				m, _ = typeCommand(t, m, "/model")
				return m, func(t *testing.T, _ Model) {
					t.Helper()
					if len(rb.calls) != 1 || rb.calls[0].model != "third-model" {
						t.Errorf("rebind calls = %+v, want the one model the filter left", rb.calls)
					}
				}
			},
		},
		{
			name:   "configured servers",
			filter: "remote",
			want:   "remote",
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				sw := &fakeSwitch{}
				m, _ := seededServers(t, sw)
				m, _ = typeCommand(t, m, "/server")
				return m, func(t *testing.T, _ Model) {
					t.Helper()
					if want := []string{"remote"}; !reflect.DeepEqual(sw.calls, want) {
						t.Errorf("switch calls = %v, want %v — row 0 of the FILTERED view is row 1 of the list",
							sw.calls, want)
					}
				}
			},
		},
		{
			name:   "launch profiles",
			filter: "ollama",
			want:   "beta",
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				m := seededLoad(t, newLauncher())
				m, _ = typeCommand(t, m, "/model")
				return m, func(t *testing.T, m Model) {
					t.Helper()
					if !m.actuation.inFlight || m.actuation.profile != "beta" {
						t.Errorf("actuation = %+v, want the latch held for the filtered profile", m.actuation)
					}
				}
			},
		},
		{
			name:   "schedule cycles",
			filter: "4h",
			want:   "4h",
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				m := scheduleModel(t, &fakeScheduler{}, "")
				m, _ = typeCommand(t, m, "/schedule tidy the logs")
				return m, func(t *testing.T, m Model) {
					t.Helper()
					if m.picker.draft.cycle != 4*time.Hour {
						t.Errorf("draft cycle = %v, want the filtered row's 4h", m.picker.draft.cycle)
					}
				}
			},
		},
		{
			name:   "schedule modes",
			filter: "auto",
			want:   "auto",
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				sch := &fakeScheduler{}
				m := scheduleModel(t, sch, "")
				m, _ = typeCommand(t, m, "/schedule tidy the logs")
				m = step(t, m, keyEnter()) // the cycle question is answered; the mode question is up
				return m, func(t *testing.T, _ Model) {
					t.Helper()
					if len(sch.added) != 1 || sch.added[0].Mode != domain.ModeAuto {
						t.Errorf("added = %+v, want one schedule in the filtered row's mode", sch.added)
					}
				}
			},
		},
		{
			name:   "live schedules",
			filter: "log watch",
			want:   "log watch",
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				sch := &fakeScheduler{live: []schedule.Status{
					liveStatus("sch-1", "nightly tidy", time.Hour, domain.ModePlan),
					liveStatus("sch-2", "log watch", 15*time.Minute, domain.ModeAuto),
				}}
				m := scheduleModel(t, sch, "")
				m, _ = typeCommand(t, m, "/schedule-stop")
				return m, func(t *testing.T, _ Model) {
					t.Helper()
					if want := []string{"sch-2"}; !reflect.DeepEqual(sch.stopped, want) {
						t.Errorf("stopped = %v, want %v — the row the filter left, not row 0 of the live set",
							sch.stopped, want)
					}
				}
			},
		},
		{
			// The vocabulary is REPORTED rather than left to the canonical-four fallback, because the
			// levels a server names are the ones the filter has to narrow: a fallback offering would
			// test apogee's own four words instead of the model's.
			name:   "effort levels",
			filter: "med",
			want:   "medium",
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				eng := &fakeEngine{}
				m := openEffortPicker(t, eng, domain.EffortSupport{
					Supported: true,
					Dialect:   domain.EffortDialectReasoning,
					Efforts:   []string{"low", "medium", "high"},
				})
				return m, func(t *testing.T, _ Model) {
					t.Helper()
					want := []domain.ThinkingEffort{domain.EffortMedium}
					if got := eng.effortsSet(); !reflect.DeepEqual(got, want) {
						t.Errorf("SetEffortOverride calls = %v, want %v — the level the filter left, not the first reported one",
							got, want)
					}
				}
			},
		},
		{
			name:   "autonomy rungs",
			filter: "allow",
			want:   modeMarker(newTheme(scheme.Default()), domain.ModeAllowEdits),
			open: func(t *testing.T) (Model, func(*testing.T, Model)) {
				t.Helper()
				m, eng := openModePicker(t, domain.ModePlan)
				return m, func(t *testing.T, m Model) {
					t.Helper()
					want := []domain.Mode{domain.ModeAllowEdits}
					if got := eng.modesSet(); !reflect.DeepEqual(got, want) {
						t.Errorf("SetMode calls = %v, want %v — the rung the filter left, not the first on the ladder",
							got, want)
					}
					if m.opts.Mode != domain.ModeAllowEdits {
						t.Errorf("opts.Mode = %q, want the filtered rung %q", m.opts.Mode, domain.ModeAllowEdits)
					}
				}
			},
		},
	}
}

// Under a non-empty filter the three consumers of the view agree: the pane paints the surviving rows,
// the count is their count, and ⏎ takes the offering entry the highlighted row stands for. Every kind
// is checked, because nothing is opt-out of the filter.
func TestPickerFilteredViewAgreesOnRowsCountAndAccept(t *testing.T) {
	t.Parallel()
	for _, tc := range pickerKindCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, assertAccept := tc.open(t)
			if !m.picker.open {
				t.Fatal("precondition: the picker is not open")
			}
			if got := len(m.pickerOfferingRows()); got < 2 {
				t.Fatalf("precondition: the offering has %d rows, want a list the filter can prune", got)
			}

			m.picker.filter = typedFilter(m, tc.filter)

			rows := m.pickerRows()
			if len(rows) != 1 || rows[0][0] != tc.want {
				t.Fatalf("filtered rows = %v, want the one row naming %q", rows, tc.want)
			}
			if got := m.pickerCount(); got != len(rows) {
				t.Errorf("count = %d, want %d — the count and the painted rows are one view", got, len(rows))
			}
			if got := plain(m.View()); !strings.Contains(got, tc.want) {
				t.Errorf("the pane does not paint the surviving row %q:\n%s", tc.want, got)
			}

			m, _ = stepCmd(t, m, keyEnter())
			assertAccept(t, m)
		})
	}
}

// An empty filter is the IDENTITY view — the whole offering, each row at its own index — which is
// what keeps every unfiltered behaviour (the rows, the count, the accept target) exactly what it was
// before a filter existed.
func TestPickerEmptyFilterIsTheIdentityView(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	rb.calls = nil
	m, _ = typeCommand(t, m, "/model")

	offering := m.pickerOfferingRows()
	view := m.pickerFilteredView()
	if !reflect.DeepEqual(view.rows, offering) {
		t.Errorf("filtered rows = %v, want the whole offering %v", view.rows, offering)
	}
	if want := []int{0, 1}; !reflect.DeepEqual(view.offering, want) {
		t.Errorf("offering indices = %v, want %v — every row at its own place", view.offering, want)
	}
	if got := m.pickerCount(); got != len(offering) {
		t.Errorf("count = %d, want the whole offering's %d", got, len(offering))
	}

	m = step(t, m, keyDown()) // the second offered row, as it always was
	stepCmd(t, m, keyEnter())
	if len(rb.calls) != 1 || rb.calls[0].model != "third-model" {
		t.Errorf("rebind calls = %+v, want the second row of the unfiltered offering", rb.calls)
	}
}

// A filter that narrows the list under a highlight sitting past its new end clamps the selection the
// way a shorter offering does — the same posture a beat carrying fewer models takes — so ⏎ can still
// only take a row the pane painted.
func TestPickerFilterNarrowingClampsTheSelection(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	rb.calls = nil
	m, _ = typeCommand(t, m, "/model")
	m = step(t, m, keyDown())
	if m.picker.selected != 1 {
		t.Fatalf("precondition: selected = %d, want the second row", m.picker.selected)
	}

	m.picker.filter = typedFilter(m, "other") // one surviving row, and the highlight is past it
	m = step(t, m, keyDown())

	if m.picker.selected != 0 {
		t.Fatalf("selected = %d, want 0 — the highlight is clamped into the filtered list", m.picker.selected)
	}
	m, _ = stepCmd(t, m, keyEnter())
	if len(rb.calls) != 1 || rb.calls[0].model != "other-model" {
		t.Errorf("rebind calls = %+v, want the one row the filter left", rb.calls)
	}
}

// Typing into the picker's filter keeps the highlight on the rung it stood on, and trimming the
// filter back to nothing leaves it there — the shared surface's re-seat, taken through the picker's
// real key path rather than a clamp that would keep the position and drop the row.
func TestPickerFilterKeepsTheHighlightOnItsRow(t *testing.T) {
	t.Parallel()
	m, _ := openModePicker(t, domain.ModePlan)
	m = step(t, m, keyDown())
	m = step(t, m, keyDown())
	highlighted := func(m Model) int {
		at, ok := m.pickerFilteredView().offeringIndex(m.picker.selected)
		if !ok {
			return -1
		}
		return at
	}
	if got := highlighted(m); got != 2 {
		t.Fatalf("precondition: highlight on rung %d, want the third (allow-edits)", got)
	}

	for _, r := range "allow" {
		m = step(t, m, keyRune(r))
	}
	if got := highlighted(m); got != 2 {
		t.Errorf("after %q the highlight is on rung %d, want it to stay on allow-edits (2)", "allow", got)
	}

	for range "allow" {
		m = step(t, m, keyBackspace())
	}
	if m.picker.filter.value() != "" {
		t.Fatalf("filter = %q, want it trimmed empty", m.picker.filter.value())
	}
	if got := highlighted(m); got != 2 {
		t.Errorf("with the filter emptied the highlight is on rung %d, want it left on allow-edits (2)", got)
	}
}

// A filter matching nothing keeps the pane open with no rows to take and no highlight: the one row it
// paints is the zero-match note, and neither ↓ nor ⏎ can make it a choice — backspace is the way back.
func TestPickerFilterWithNoMatchesTakesNothing(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	rb.calls = nil
	m, _ = typeCommand(t, m, "/model")

	m.picker.filter = typedFilter(m, "no-such-model")

	if got := m.pickerCount(); got != 0 {
		t.Errorf("count = %d, want 0", got)
	}
	if got := m.pickerRows(); len(got) != 0 {
		t.Errorf("rows = %v, want none", got)
	}
	if c, _ := m.pickerListContent(); len(c.rows) != 1 || c.selected != -1 {
		t.Errorf("painted rows = %v selected %d, want the one zero-match row with no highlight", c.rows, c.selected)
	}
	m = step(t, m, keyDown())
	m, _ = stepCmd(t, m, keyEnter())
	if !m.picker.open {
		t.Error("⏎ over zero matches closed the pane; there was nothing to take")
	}
	if len(rb.calls) != 0 {
		t.Errorf("rebind calls = %+v, want none", rb.calls)
	}
}

// ----------------------------------------------------------------------------
// Typing the filter — the overlay's key routing
// ----------------------------------------------------------------------------

// typeFilter presses one printable key per rune of text, the way a human types into the open
// overlay: through Update, so the routing under test is the real one.
func typeFilter(t *testing.T, m Model, text string) Model {
	t.Helper()
	for _, r := range text {
		m = step(t, m, keyRune(r))
	}
	return m
}

// Printable keys build the filter as they are pressed and the rows narrow with it — there is no
// activation key and nothing to submit. Backspace is the undo, one rune at a time, and on an empty
// filter it is a no-op rather than a second way to close.
func TestPickerTypingNarrowsTheRowsLive(t *testing.T) {
	t.Parallel()
	m, _ := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	m, _ = typeCommand(t, m, "/model")
	if got := m.pickerCount(); got != 2 {
		t.Fatalf("precondition: count = %d, want the two offered models", got)
	}

	m = typeFilter(t, m, "third")

	if m.picker.filter.value() != "third" {
		t.Errorf("filter = %q, want the keys typed", m.picker.filter.value())
	}
	if got := m.pickerCount(); got != 1 {
		t.Fatalf("count = %d, want the one row %q leaves", got, "third")
	}
	if rows := m.pickerRows(); rows[0][0] != "third-model" {
		t.Errorf("rows = %v, want the row the filter left", rows)
	}
	if got := plain(m.View()); strings.Contains(got, "other-model") {
		t.Errorf("the pane still paints a row the filter pruned:\n%s", got)
	}

	m = step(t, m, keyBackspace())
	if m.picker.filter.value() != "thir" || m.pickerCount() != 1 {
		t.Errorf("after one backspace: filter = %q, count = %d, want %q over one row",
			m.picker.filter.value(), m.pickerCount(), "thir")
	}
	for range 4 {
		m = step(t, m, keyBackspace())
	}
	if m.picker.filter.value() != "" {
		t.Errorf("filter = %q, want backspace to have emptied it", m.picker.filter.value())
	}
	if got := m.pickerCount(); got != 2 {
		t.Errorf("count = %d, want the whole offering back", got)
	}

	m = step(t, m, keyBackspace())
	if !m.picker.open || m.picker.filter.value() != "" {
		t.Errorf("picker = {open:%v filter:%q}, want backspace on an empty filter to do nothing",
			m.picker.open, m.picker.filter.value())
	}
}

// ⏎ takes the highlighted FILTERED row rather than the same index into the offering behind it — the
// regression the one filtered view exists for, driven here through the keys a human actually presses:
// row 0 of the pruned list is row 1 of the advertised offering.
func TestPickerEnterTakesTheTypedFilterRow(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	rb.calls = nil
	m, _ = typeCommand(t, m, "/model")

	m = typeFilter(t, m, "third")
	m, _ = stepCmd(t, m, keyEnter())

	if m.picker.open {
		t.Error("the accept left the picker open")
	}
	if len(rb.calls) != 1 || rb.calls[0].model != "third-model" {
		t.Errorf("rebind calls = %+v, want the row the pane was showing", rb.calls)
	}
}

// esc closes outright with a filter set: one key, one meaning, so the legend's "esc close" is never
// conditionally wrong. There is no clear-the-filter-first stage — backspace is that.
func TestPickerEscClosesMidFilter(t *testing.T) {
	t.Parallel()
	m, rb := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	rb.calls = nil
	m, _ = typeCommand(t, m, "/model")
	m = typeFilter(t, m, "third")

	m = step(t, m, keyEsc())

	if m.picker.open {
		t.Error("esc with a filter set left the picker open")
	}
	if m.picker.filter.value() != "" {
		t.Errorf("filter = %q, want the closed overlay to carry none into the next open", m.picker.filter.value())
	}
	if len(rb.calls) != 0 {
		t.Errorf("rebind calls = %+v, want none — esc moves nothing", rb.calls)
	}
}

// The movement chords still MOVE: ctrl+p/ctrl+n are the picker's own verbs and carry no printable
// text, so they can never end up in the filter. Every other chord stays swallowed by the modal.
func TestPickerChordsMoveOrAreSwallowedRatherThanTyped(t *testing.T) {
	t.Parallel()
	m, _ := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	m, _ = typeCommand(t, m, "/model")

	m = step(t, m, tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	if m.picker.selected != 1 || m.picker.filter.value() != "" {
		t.Errorf("after ctrl+n: selected = %d, filter = %q, want the highlight moved and nothing typed",
			m.picker.selected, m.picker.filter.value())
	}
	m = step(t, m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if m.picker.selected != 0 || m.picker.filter.value() != "" {
		t.Errorf("after ctrl+p: selected = %d, filter = %q, want the highlight moved and nothing typed",
			m.picker.selected, m.picker.filter.value())
	}

	m = step(t, m, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	if !m.picker.open || m.picker.selected != 0 || m.picker.filter.value() != "" {
		t.Errorf("picker = {open:%v selected:%d filter:%q}, want an unrelated chord swallowed whole",
			m.picker.open, m.picker.selected, m.picker.filter.value())
	}
	if got := m.pickerCount(); got != 2 {
		t.Errorf("count = %d, want the unfiltered offering", got)
	}
}

// The filter is one uniform mechanism rather than a /model feature: typing into /schedule's cycle
// popup prunes its rows the same way, and ⏎ answers with the row the pane was left showing.
func TestPickerTypingFiltersTheCyclePicker(t *testing.T) {
	t.Parallel()
	m := scheduleModel(t, &fakeScheduler{}, "")
	m, _ = typeCommand(t, m, "/schedule tidy the logs")
	if got := m.pickerCount(); got != len(scheduleCycles) {
		t.Fatalf("precondition: count = %d, want every cycle preset", got)
	}

	m = typeFilter(t, m, "4h")

	if got := m.pickerCount(); got != 1 {
		t.Fatalf("count = %d, want the one cycle %q leaves", got, "4h")
	}
	m, _ = stepCmd(t, m, keyEnter())
	if m.picker.draft.cycle != 4*time.Hour {
		t.Errorf("draft cycle = %v, want the filtered row's 4h", m.picker.draft.cycle)
	}
}

// The cycle accept is the overlay's ONE partial reset — the kind and the highlight move on rather
// than the whole struct being zeroed — and the filter goes with them: it was typed against the
// CYCLES, so carrying "4h" into a list of modes would open the second question over zero rows, a
// pane that answers nothing and reads as broken.
func TestPickerCycleAcceptClearsTheFilter(t *testing.T) {
	t.Parallel()
	sch := &fakeScheduler{}
	m := scheduleModel(t, sch, "")
	m, _ = typeCommand(t, m, "/schedule tidy the logs")
	m = typeFilter(t, m, "4h")

	m, _ = stepCmd(t, m, keyEnter())

	if !m.picker.open || m.picker.kind != pickerScheduleMode {
		t.Fatalf("picker = {open:%v kind:%v}, want the mode question up", m.picker.open, m.picker.kind)
	}
	if m.picker.filter.value() != "" {
		t.Errorf("filter = %q, want the cycle pane's filter cleared with the kind", m.picker.filter.value())
	}
	if got := m.pickerCount(); got != len(scheduleModes) {
		t.Fatalf("count = %d, want every mode offered — a stale filter empties the second pane", got)
	}

	m, _ = stepCmd(t, m, keyEnter())
	if len(sch.added) != 1 || sch.added[0].Cycle != 4*time.Hour || sch.added[0].Mode != domain.ModePlan {
		t.Errorf("added = %+v, want one schedule on the filtered cycle in the highlighted mode", sch.added)
	}
}

// Every hint variant LEADS with the filter segment while the filter is empty: ↑/↓ and esc are
// legible from any list, but a filter with no activation key is the one thing a legend has to say
// out loud — until something is typed, when the title row says it and the segment drops.
func TestPickerHintsLeadWithTypeToFilter(t *testing.T) {
	t.Parallel()
	kinds := []pickerKind{
		pickerModel, pickerServer, pickerLoad, pickerCycle, pickerScheduleMode, pickerScheduleStop,
		pickerEffort, pickerMode, pickerFork,
	}
	for _, kind := range kinds {
		if got := pickerHintFor(kind); !strings.HasPrefix(got, "type to filter · ") {
			t.Errorf("pickerHintFor(%v) = %q, want the leading filter segment", kind, got)
		}
		if got := filterLegend(pickerHintFor(kind), "x", 1); strings.Contains(got, "type to filter") {
			t.Errorf("filtered legend for %v = %q, want the segment gone once a filter is typed", kind, got)
		}
	}
}

// Every kind that filters states its filter's state in its legend and, at zero matches, in one row
// of its own noun (ADR 0053, 2026-10-14 amendment rules 7 and 8): with the filter empty the legend
// leads with "type to filter"; once text is typed that segment drops and "⌫ trim" stands before
// "esc close"; at zero matches only those two stay, over the one unselectable `no <noun> matches`
// row.
func TestPickerLegendFollowsTheFilterState(t *testing.T) {
	t.Parallel()
	const zeroLegend = "⌫ trim · esc close"
	cases := []struct {
		kind     pickerKind
		noun     string
		filtered string
	}{
		{pickerModel, "model", "↑/↓ select · ⏎ switch · ⌫ trim · esc close"},
		{pickerServer, "server", "↑/↓ select · ⏎ switch · ⌫ trim · esc close"},
		{pickerLoad, "profile", "↑/↓ select · ⏎ switch · ⌫ trim · esc close"},
		{pickerCycle, "cycle", "↑/↓ select · ⏎ choose · ⌫ trim · esc close"},
		{pickerScheduleMode, "mode", "↑/↓ select · ⏎ choose · ⌫ trim · esc close"},
		{pickerScheduleStop, "schedule", "↑/↓ select · ⏎ stop · ⌫ trim · esc close"},
		{pickerEffort, "level", "↑/↓ select · ⏎ choose · ⌫ trim · esc close"},
		{pickerSubAgentsServer, "server", "↑/↓ select · ⏎ choose · ⌫ trim · esc close"},
		{pickerMode, "mode", "↑/↓ select · ⏎ choose · ⌫ trim · esc close"},
		{pickerFork, "prompt", "↑/↓ select · ⏎ fork · ⌫ trim · esc close"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d-%s", tc.kind, tc.noun), func(t *testing.T) {
			t.Parallel()
			m := newTestModel(t)
			m.picker = picker{open: true, kind: tc.kind}

			empty, _ := m.pickerListContent()
			filtered := filterLegend(pickerHintFor(tc.kind), "x", 1)
			m.picker.filter = typedFilter(m, "qqq-none")
			zero, _ := m.pickerListContent()

			if empty.hint != pickerHintFor(tc.kind) || !strings.HasPrefix(empty.hint, "type to filter · ") {
				t.Errorf("empty-filter legend = %q, want %q leading with the filter segment",
					empty.hint, pickerHintFor(tc.kind))
			}
			if filtered != tc.filtered {
				t.Errorf("filtered legend = %q, want %q", filtered, tc.filtered)
			}
			if zero.hint != zeroLegend {
				t.Errorf("zero-match legend = %q, want %q", zero.hint, zeroLegend)
			}
			want := []popupRow{{`no ` + tc.noun + ` matches "qqq-none"`}}
			if !reflect.DeepEqual(zero.rows, want) || zero.selected != -1 {
				t.Errorf("zero-match rows = %q selected %d, want %q unselected", zero.rows, zero.selected, want)
			}
		})
	}
}

// A bracketed paste over a filtering picker is typing (ADR 0053, 2026-10-14 amendment): it lands in
// the filter folded onto one line and re-seats the highlight by the filter's own rule — here off
// plan, which the pasted text prunes, onto the first match. It is pasted before any key, so the
// filter field is still the unbuilt zero value and has to be built by the paste itself. The prompt
// draft behind the pane is never touched.
func TestPickerPasteLandsInTheFilter(t *testing.T) {
	t.Parallel()
	m, _ := openModePicker(t, domain.ModePlan)
	m.input.SetValue("keep")

	m = step(t, m, tea.PasteMsg{Content: "auto\n"})

	if got := m.picker.filter.value(); got != "auto " {
		t.Errorf("filter = %q, want the paste folded onto one line (%q)", got, "auto ")
	}
	if at, ok := m.pickerFilteredView().offeringIndex(m.picker.selected); !ok || at != 3 {
		t.Errorf("highlight on rung %d (ok=%v), want the first match, auto (3)", at, ok)
	}
	if got := m.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste over the picker", got)
	}
}

// A pane that asks rather than lists has no filter for a paste to land in, and the paste does not
// fall through to the prompt draft behind it either: it is dropped, and the pane keeps every answer.
func TestQuestionPickerPasteIsDropped(t *testing.T) {
	t.Parallel()
	m := armOffer(t, offerModel(t, &configWriteLog{path: "/home/x/.apogee/config.yaml"}, "workstation"))
	if !m.picker.open || m.picker.kind != pickerKeyMigration {
		t.Fatalf("picker = %+v, want the key migration offer open", m.picker)
	}
	m.input.SetValue("keep")
	offered := len(m.pickerOfferingRows())

	m = step(t, m, tea.PasteMsg{Content: "q\nq"})

	if got := m.picker.filter.value(); got != "" {
		t.Errorf("filter = %q, want none — a question pane does not filter", got)
	}
	if got := m.pickerCount(); got != offered {
		t.Errorf("pickerCount() = %d, want every one of the %d answers", got, offered)
	}
	if got := m.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste over the question pane", got)
	}
}

// The panes that ASK rather than list — the workflow-boundary confirm, the key migration offer, the
// sub-agents migration offer, the adoption pane and the rebase confirm — have no List filter (ADR 0053,
// 2026-10-14 amendment): a letter they do not bind prunes nothing, backspace edits nothing, and their
// legend never offers "type to filter". The probe letter is `q` because it is in no row of any of the five
// and is not the boundary's own `y`/`n`, so a filter that still listened would empty the pane.
func TestQuestionPickersDoNotFilter(t *testing.T) {
	t.Parallel()
	log := func() *configWriteLog { return &configWriteLog{path: "/home/x/.apogee/config.yaml"} }
	for _, tc := range []struct {
		name string
		kind pickerKind
		open func(t *testing.T) Model
	}{
		{"workflow boundary", pickerWorkflowBoundary, func(t *testing.T) Model {
			t.Helper()
			m, _ := typeCommand(t, runningWorkflowModel(t, &fakeEngine{}), "/clear")
			return m
		}},
		{"key migration", pickerKeyMigration, func(t *testing.T) Model {
			t.Helper()
			return armOffer(t, offerModel(t, log(), "workstation"))
		}},
		{"sub-agents migration", pickerSubAgentsMigration, func(t *testing.T) Model {
			t.Helper()
			return armOffer(t, subAgentsOfferModel(t, log(), "cheap"))
		}},
		{"adoption", pickerAdoption, func(t *testing.T) Model {
			t.Helper()
			return armAdoption(t, newTestModelEng(t, &fakeEngine{}, adoptionOpts(&adoptionLog{}, goTestRule)))
		}},
		{"rebase confirm", pickerGitRebase, func(t *testing.T) Model {
			t.Helper()
			m, _ := gitActionsModel(t, tracked(), &fakeGitActionsHost{}, false)
			m, _ = acceptGitRow(t, m, gitActionRebase)
			return armOffer(t, m)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tc.open(t)
			if !m.picker.open || m.picker.kind != tc.kind {
				t.Fatalf("picker = %+v, want the %v pane open", m.picker, tc.kind)
			}
			offered := len(m.pickerOfferingRows())

			for _, key := range []tea.KeyPressMsg{keyRune('q'), keyBackspace()} {
				m = step(t, m, key)
				if !m.picker.open || m.picker.kind != tc.kind {
					t.Fatalf("after %q: picker = %+v, want the %v pane still asking", key.String(), m.picker, tc.kind)
				}
				if got := m.pickerCount(); got != offered {
					t.Errorf("after %q: pickerCount() = %d, want every one of the %d answers", key.String(), got, offered)
				}
				if got := m.picker.filter.value(); got != "" {
					t.Errorf("after %q: filter = %q, want none — a question pane does not filter", key.String(), got)
				}
			}
			if hint := pickerHintFor(tc.kind); strings.Contains(hint, "type to filter") {
				t.Errorf("pickerHintFor(%v) = %q, want no filter offered on a question pane", tc.kind, hint)
			}
		})
	}
}

// Every value of the pickerKind enum — pickerModel through the last declared constant — has a row
// in pickerOfferings with all five answers filled in. The four lookups (pickerTitle, pickerHintFor,
// pickerOfferingRows, acceptPicker) carry no missing-key branch on the strength of this test, so a
// kind added to the enum without a row would fail here rather than as a nil call on the first ⏎.
func TestEveryPickerKindHasAnOffering(t *testing.T) {
	t.Parallel()
	for kind := pickerModel; kind <= pickerGitRebase; kind++ {
		offering, ok := pickerOfferings[kind]
		if !ok {
			t.Errorf("pickerOfferings[%v]: no row", kind)
			continue
		}
		if offering.title == nil || offering.hint == "" || offering.rows == nil || offering.matched == nil ||
			offering.accept == nil {
			t.Errorf("pickerOfferings[%v] = {title:%v hint:%q rows:%v matched:%v accept:%v}, want every answer filled in",
				kind, offering.title != nil, offering.hint, offering.rows != nil, offering.matched != nil,
				offering.accept != nil)
		}
	}
	if got, want := len(pickerOfferings), int(pickerGitRebase)+1; got != want {
		t.Errorf("len(pickerOfferings) = %d, want %d — a row for every kind and nothing beyond the enum", got, want)
	}
}

// ----------------------------------------------------------------------------
// Painting the filter — the line and its breathing room
// ----------------------------------------------------------------------------

// pickerPaneLines is the open picker's pane as a human reads it: the box's own two border lines
// dropped and every line between them stripped of its styling and its border/padding chrome — so a
// spacer line arrives as "" and a content line as its own text.
func pickerPaneLines(t *testing.T, m Model) []string {
	t.Helper()
	pane := m.renderPicker()
	if pane == "" {
		t.Fatal("the open picker painted nothing")
	}
	lines := popupLines(pane)
	if len(lines) < 2 {
		t.Fatalf("the pane is %d lines, want at least its two borders: %q", len(lines), lines)
	}
	out := make([]string, 0, len(lines)-2)
	for _, ln := range lines[1 : len(lines)-1] {
		out = append(out, popupInterior(ln))
	}
	return out
}

// pickerFilterTitle is the title row a picker pane typed into says: its name, then the filter with
// the caret where the next key lands (overlayFilterTail on popupSpec.titleTail).
func pickerFilterTitle(m Model, filter string) string {
	return m.pickerTitle() + popupTitleTailSeparator + pickerFilterLead + filter + pickerFilterCursor
}

// The filter shows on the pane's TITLE row and only while there IS one: an unfiltered pane's title is
// its name alone, a typed one reads "<title> · filter: third▌". It is never a line of its own, so a
// filter every row survives leaves every line under the title exactly where it was — nothing moves on
// the first key (ADR 0053, 2026-10-14 amendment rule 5).
func TestPickerPaintsTheFilterOnItsTitleRow(t *testing.T) {
	t.Parallel()
	m, _ := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	m, _ = typeCommand(t, m, "/model")
	unfiltered := pickerPaneLines(t, m)

	kept := typeFilter(t, m, "model")
	narrowed := typeFilter(t, m, "third")

	if got, want := unfiltered[0], m.pickerTitle(); got != want {
		t.Errorf("unfiltered title row = %q, want the name alone %q", got, want)
	}
	keptLines := pickerPaneLines(t, kept)
	if got, want := keptLines[0], pickerFilterTitle(kept, "model"); got != want {
		t.Errorf("title row = %q, want %q — the name, the label, the typed text and the caret", got, want)
	}
	// Everything between the title and the legend stays put; the legend itself is the one line that
	// answers to the filter's state (filterLegend).
	if !reflect.DeepEqual(keptLines[1:len(keptLines)-1], unfiltered[1:len(unfiltered)-1]) {
		t.Errorf("a filter every row survives moved the pane under its title:\n%q\nwant\n%q",
			keptLines[1:], unfiltered[1:])
	}
	if got, want := keptLines[len(keptLines)-1], filterLegend(pickerHint, "model", 2); got != want {
		t.Errorf("legend = %q, want the filtered legend %q", got, want)
	}
	lines := pickerPaneLines(t, narrowed)
	if got, want := lines[0], pickerFilterTitle(narrowed, "third"); got != want {
		t.Errorf("title row = %q, want %q", got, want)
	}
	if len(lines) < 3 || lines[1] != "" || !strings.Contains(lines[2], "third-model") {
		t.Errorf("the surviving row wants the row block's own blank above it and nothing else: %q", lines)
	}
}

// A filter matching nothing keeps the pane OPEN and keeps saying what is being filtered: the title
// row with the filter on it, and in place of the rows one faint, unselectable row saying so in the
// pane's own noun — `no model matches "zzz"` — with no highlight anywhere. The legend keeps only the
// way back and the way out (ADR 0053, 2026-10-14 amendment rules 7 and 8).
func TestPickerZeroMatchesPaintsTheFilterOverNoRows(t *testing.T) {
	t.Parallel()
	m, _ := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	m, _ = typeCommand(t, m, "/model")

	m = typeFilter(t, m, "zzz")

	if got := m.pickerCount(); got != 0 {
		t.Fatalf("precondition: count = %d, want a filter that matches nothing", got)
	}
	lines := pickerPaneLines(t, m)
	if got, want := lines[0], pickerFilterTitle(m, "zzz"); got != want {
		t.Errorf("title row = %q, want %q — the pane still naming itself and its filter", got, want)
	}
	if got, want := lines[len(lines)-1], "⌫ trim · esc close"; got != want {
		t.Errorf("hint line = %q, want %q", got, want)
	}
	if len(lines) < 3 || lines[1] != "" || strings.TrimSpace(lines[2]) != `no model matches "zzz"` {
		t.Errorf("the pane wants the zero-match row under the row block's blank: %q", lines)
	}
	for _, ln := range lines {
		if strings.Contains(ln, "-model") {
			t.Errorf("a row survived a filter matching nothing: %q", ln)
		}
	}
	if strings.Contains(m.renderPicker(), defaultGlyphs.user) {
		t.Error("a pane with no rows drew a selection marker; there is nothing to highlight")
	}
}

// manyModelBeat is a server advertising more models than a short window can seat: eight rows once
// the bound model is excluded, every one of them on the same stem so a filter that keeps ALL of them
// isolates the only other thing that can shrink the list — the frame's own row budget.
func manyModelBeat() heartbeat.Beat {
	return offerBeat("test-model", 32768,
		heartbeat.ModelSummary{ID: "test-model", ContextWindow: 32768},
		heartbeat.ModelSummary{ID: "alpha-01", ContextWindow: 8192},
		heartbeat.ModelSummary{ID: "alpha-02", ContextWindow: 8192},
		heartbeat.ModelSummary{ID: "alpha-03", ContextWindow: 8192},
		heartbeat.ModelSummary{ID: "alpha-04", ContextWindow: 8192},
		heartbeat.ModelSummary{ID: "alpha-05", ContextWindow: 8192},
		heartbeat.ModelSummary{ID: "alpha-06", ContextWindow: 8192},
		heartbeat.ModelSummary{ID: "alpha-07", ContextWindow: 8192},
		heartbeat.ModelSummary{ID: "alpha-08", ContextWindow: 8192},
	)
}

// On a window too short for the whole offering, typing a filter that prunes nothing costs the list
// no row: the filter rides the title row the pane already draws, so the window seats the very rows
// it seated before the first key, and the pane still fits the rows the frame granted it.
func TestPickerShortWindowFilterCostsNoRow(t *testing.T) {
	t.Parallel()
	m, _ := seededPicker(t, testOpts)
	m = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 20})
	m = foldBeatMsg(t, m, manyModelBeat())
	m, _ = typeCommand(t, m, "/model")
	before := pickerPaneLines(t, m)
	seated := 0
	for _, ln := range before {
		if strings.Contains(ln, "alpha-0") {
			seated++
		}
	}
	if seated == 0 || seated >= m.pickerCount() {
		t.Fatalf("precondition: the window seats %d of %d rows, want one that already crops the offering",
			seated, m.pickerCount())
	}

	m = typeFilter(t, m, "alpha")

	if got := m.pickerCount(); got != 8 {
		t.Fatalf("count = %d, want the filter to have pruned nothing — only the budget may shrink the list", got)
	}
	after := pickerPaneLines(t, m)
	if got, want := after[0], pickerFilterTitle(m, "alpha"); got != want {
		t.Errorf("title row = %q, want %q", got, want)
	}
	// The legend is the one line that answers to the filter's state (filterLegend); every line
	// between it and the title is the rows the window seated before the first key.
	if !reflect.DeepEqual(after[1:len(after)-1], before[1:len(before)-1]) {
		t.Errorf("the filter took a row from the list:\n%q\nwant\n%q", after[1:], before[1:])
	}
	granted := m.frameRowPlan(m.openPanes().with(panePicker)).panes[panePicker]
	if got := len(popupLines(m.renderPicker())); got > granted {
		t.Errorf("the pane is %d rows tall, want no more than the %d the frame granted it", got, granted)
	}
}

// ----------------------------------------------------------------------------
// /effort — the offering the levels come from
// ----------------------------------------------------------------------------

// The pane lists the model's OWN vocabulary when the server reported one, and the canonical fallback
// its dialect implies when it did not — a llama.cpp /props sighting proves the dial and names no
// levels at all (ADR 0060 D4) — with the "auto" row appended under either. The openai dialect is the
// fallback's one variation: those endpoints have no "off" rung and offer a "minimal" below "low".
func TestEffortPickerRowsFollowTheReportedVocabulary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		support domain.EffortSupport
		want    []string
	}{
		{
			name: "a reported set is offered as reported, in the server's own order",
			support: domain.EffortSupport{
				Supported: true,
				Dialect:   domain.EffortDialectReasoning,
				Efforts:   []string{"none", "low", "medium", "high", "xhigh"},
				Default:   "medium",
			},
			want: []string{"none", "low", "medium", "high", "xhigh", "auto"},
		},
		{
			name:    "a template sighting names no levels, so the canonical four stand",
			support: domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs},
			want:    []string{"off", "low", "medium", "high", "auto"},
		},
		{
			name:    "the openai dialect trades off for minimal",
			support: domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectOpenAI},
			want:    []string{"minimal", "low", "medium", "high", "auto"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, row := range effortRows(c.support) {
				got = append(got, row[0])
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("effortRows = %v, want %v", got, c.want)
			}
		})
	}
}

// The open pane derives those same rows through the offering seam every kind shares, names the dial
// it is asking about, and takes the "⏎ choose" legend: nothing it accepts re-points the session at
// another model or server, which is the only thing "switch" may promise.
func TestEffortPickerPaneNamesTheDialAndChooses(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.hb.effort = domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs}
	m.picker = picker{open: true, kind: pickerEffort}

	if got, want := len(m.pickerRows()), len(canonicalEfforts)+1; got != want {
		t.Errorf("pane rows = %d, want the %d levels plus the auto row", got, want)
	}
	if got := m.pickerTitle(); !strings.Contains(got, "thinking effort") {
		t.Errorf("title = %q, want it to name the thinking-effort dial", got)
	}
	if got := pickerHintFor(pickerEffort); !strings.Contains(got, "⏎ choose") {
		t.Errorf("hint = %q, want the choosing verb rather than a switch", got)
	}
}

// ----------------------------------------------------------------------------
// /sub-agents-server — where the DELEGATIONS run (ADR 0045)
// ----------------------------------------------------------------------------

// fakeDelegationHost stands in for [DelegationHost]: the targets it offers, every name it was asked
// to retarget to and every name offered to its recording seam, with the two failures each act can
// answer with. It is called synchronously on the test's own goroutine, so it needs no guard.
type fakeDelegationHost struct {
	targets     []ServerChoice
	retargets   []string
	retargetErr error
	recorded    []string
	saved       bool
	recordErr   error
	// entriesLeft counts down the reads that still answer with the targets, and is armed by the one
	// test that needs the `servers:` block to vanish MID-accept: zero disables it, so every other
	// test's list simply stands. Targets is asked per draw, and the accept asks it twice — once for
	// the frame it maps the highlight against, once for the entry that highlight names — so this is
	// what puts the emptied block between those two reads.
	entriesLeft int
}

func (h *fakeDelegationHost) Targets() []ServerChoice {
	if h.entriesLeft > 0 {
		h.entriesLeft--
		if h.entriesLeft == 0 {
			answered := h.targets
			h.targets = nil
			return answered
		}
	}
	return h.targets
}

func (h *fakeDelegationHost) Retarget(name string) error {
	if h.retargetErr != nil {
		return h.retargetErr
	}
	h.retargets = append(h.retargets, name)
	return nil
}

func (h *fakeDelegationHost) RecordChoice(name string) (bool, error) {
	h.recorded = append(h.recorded, name)
	return h.saved, h.recordErr
}

// ephemeralRow is the synthesized `--endpoint` startup the SESSION's switchable list carries and the
// file does not (ADR 0036 decision 6). Every seed below puts it at the head of [ServerHost.List], so
// a picker that read the wrong list would name it.
var ephemeralRow = ServerChoice{Name: "rented (endpoint)", Endpoint: "http://rented:9000"}

// seededSubAgents is a ready model whose SESSION can switch between three rows — the ephemeral one
// and the two configured entries — while its delegation host offers only the two the file carries.
func seededSubAgents(t *testing.T, host *fakeDelegationHost) Model {
	t.Helper()
	if host.targets == nil {
		host.targets = twoServers
	}
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list = staticServers(append([]ServerChoice{ephemeralRow}, twoServers...))
	seams.switchTo = (&fakeSwitch{}).switchTo
	opts.Delegation = host
	m, _ := seededPicker(t, opts)
	return m
}

// The picker lists what the FILE carries — the delegation host's own targets — and nothing else: not
// the synthesized ephemeral row of the session's switchable list, and no "· current" mark, which on
// this pane could only name the server the session is bound to rather than the one its delegations
// run on. One row is no entry: `auto`, LAST, the opt-out that clears the routing — an action, which
// is why it still costs the pane no third cell.
func TestSubAgentsServerPickerListsTheConfiguredTargets(t *testing.T) {
	t.Parallel()
	host := &fakeDelegationHost{}
	m := seededSubAgents(t, host)

	m, cmd := typeCommand(t, m, "/sub-agents-server")

	if cmd != nil {
		t.Error("/sub-agents-server returned a Cmd; opening the picker retargets nothing yet")
	}
	if !m.picker.open || m.picker.kind != pickerSubAgentsServer {
		t.Fatalf("picker = {open:%v kind:%v}, want an open sub-agents picker", m.picker.open, m.picker.kind)
	}
	if len(host.retargets) != 0 {
		t.Errorf("retargets = %v, want none — opening the picker moves nothing", host.retargets)
	}
	got := plain(m.View())
	for _, want := range []string{subAgentsServerTitle, "test-host", "http://remote:8080"} {
		if !strings.Contains(got, want) {
			t.Errorf("the pane is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, ephemeralRow.Name) {
		t.Errorf("the pane offered the synthesized --endpoint row, which names no servers: entry:\n%s", got)
	}
	rows := m.pickerRows()
	if len(rows) != len(twoServers)+1 {
		t.Fatalf("rows = %v, want one per configured entry plus the auto row", rows)
	}
	for i, row := range rows {
		if len(row) != 2 {
			t.Errorf("rows[%d] = %v, want two cells — no marker borrowed from the session's server", i, row)
		}
		for _, cell := range row {
			if cell == currentRowCell {
				t.Errorf("rows[%d] = %v, want no %q mark on a delegation target", i, row, currentRowCell)
			}
		}
	}
	want := popupRow{subAgentsAutoLabel, subAgentsAutoDescription}
	if last := rows[len(rows)-1]; !reflect.DeepEqual(last, want) {
		t.Errorf("last row = %v, want the auto row %v", last, want)
	}
	for _, cell := range want {
		if !strings.Contains(got, cell) {
			t.Errorf("the pane is missing the auto row's %q:\n%s", cell, got)
		}
	}
}

// A `servers:` entry may carry a free-text `description:` — the human's own words for what the box
// is FOR (ADR 0069) — and THIS is the pane that shows it: the choice here is between two boxes, and
// "fast local 4B — search and edits" is the whole of what makes that a choice rather than a guess.
// It rides the endpoint's own cell, so an entry nobody described draws exactly the row it drew
// before descriptions existed and the pane keeps its two columns either way.
func TestSubAgentsServerPickerShowsTheEntryDescription(t *testing.T) {
	t.Parallel()
	host := &fakeDelegationHost{targets: []ServerChoice{
		{Name: "grunt", Endpoint: "http://grunt:2222", Description: "fast local 4B — search and edits"},
		{Name: "plain", Endpoint: "http://plain:3333"},
	}}
	m := seededSubAgents(t, host)

	m, _ = typeCommand(t, m, "/sub-agents-server")

	rows := m.pickerRows()
	if len(rows) != 3 {
		t.Fatalf("rows = %v, want one per target plus the auto row", rows)
	}
	if want := (popupRow{"grunt", "— http://grunt:2222 · fast local 4B — search and edits"}); !reflect.DeepEqual(rows[0], want) {
		t.Errorf("the described row = %v, want %v", rows[0], want)
	}
	if want := (popupRow{"plain", "— http://plain:3333"}); !reflect.DeepEqual(rows[1], want) {
		t.Errorf("the undescribed row = %v, want %v — no separator with nothing after it", rows[1], want)
	}
	if got := plain(m.View()); !strings.Contains(got, "fast local 4B — search and edits") {
		t.Errorf("the pane does not show the description:\n%s", got)
	}
}

// And `/server` does NOT show it, on the very same [ServerChoice] values: that pane asks which box
// this session TALKS to, a question the description does not answer, and its three cells are the ones
// the "· current" mark is aligned in. The projection is shared, so this is the pin that the rendering
// decision stayed where rows are composed.
func TestServerPickerRowsIgnoreTheEntryDescription(t *testing.T) {
	t.Parallel()
	described := []ServerChoice{
		{Name: "test-host", Endpoint: "http://localhost:1234", Description: "the big box upstairs"},
		{Name: "remote", Endpoint: "http://remote:8080", Description: "the box in the cupboard"},
	}
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = staticServers(described), (&fakeSwitch{}).switchTo
	m, _ := seededPicker(t, opts)

	m, _ = typeCommand(t, m, "/server")

	rows := m.pickerRows()
	if len(rows) != len(described) {
		t.Fatalf("rows = %v, want one per configured entry", rows)
	}
	for i, row := range rows {
		if len(row) != 3 || row[1] != "— "+described[i].Endpoint {
			t.Errorf("rows[%d] = %v, want the plain three cells with %q", i, row, "— "+described[i].Endpoint)
		}
	}
	if got := plain(m.View()); strings.Contains(got, "the big box upstairs") {
		t.Errorf("the /server pane showed a delegation-seat description:\n%s", got)
	}
}

// ⏎ on a row retargets through the seam and records the choice, and the note states the CHOICE with
// the recording hung off it — never the routing, which the host's own notice says once the newly
// named server is observed.
func TestSubAgentsServerAcceptRetargetsAndRecords(t *testing.T) {
	t.Parallel()
	host := &fakeDelegationHost{saved: true}
	m := seededSubAgents(t, host)

	m, _ = typeCommand(t, m, "/sub-agents-server")
	m, _ = stepCmd(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = stepCmd(t, m, keyEnter())

	if want := []string{"remote"}; !reflect.DeepEqual(host.retargets, want) {
		t.Errorf("retargets = %v, want %v — the highlighted row's entry", host.retargets, want)
	}
	if want := []string{"remote"}; !reflect.DeepEqual(host.recorded, want) {
		t.Errorf("recorded = %v, want %v", host.recorded, want)
	}
	if m.picker.open {
		t.Error("the picker stayed open after an accept")
	}
	want := "sub-agents server: remote" + subAgentsSavedClause
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q", got, want)
	}
}

// esc closes the overlay and changes nothing at all — neither the routing nor the file.
func TestSubAgentsServerPickerEscCloses(t *testing.T) {
	t.Parallel()
	host := &fakeDelegationHost{saved: true}
	m := seededSubAgents(t, host)

	m, _ = typeCommand(t, m, "/sub-agents-server")
	m, _ = stepCmd(t, m, keyEsc())

	if m.picker.open {
		t.Error("esc left the picker open")
	}
	if len(host.retargets) != 0 || len(host.recorded) != 0 {
		t.Errorf("retargets = %v, recorded = %v, want neither — esc chooses nothing", host.retargets, host.recorded)
	}
	if got := noteTexts(m); len(got) != 0 {
		t.Errorf("notes = %v, want none", got)
	}
}

// The argument form skips the picker entirely and takes the named entry — the "/server <name>" idiom,
// resolved against the very list the picker would have shown.
func TestSubAgentsServerArgumentFormSkipsThePicker(t *testing.T) {
	t.Parallel()
	host := &fakeDelegationHost{saved: true}
	m := seededSubAgents(t, host)

	m, _ = typeCommand(t, m, "/sub-agents-server remote")

	if m.picker.open {
		t.Error("the argument form opened the picker")
	}
	if want := []string{"remote"}; !reflect.DeepEqual(host.retargets, want) {
		t.Errorf("retargets = %v, want %v", host.retargets, want)
	}
	if want := []string{"remote"}; !reflect.DeepEqual(host.recorded, want) {
		t.Errorf("recorded = %v, want %v", host.recorded, want)
	}
}

// autoNamedServers are the entries of a file that happens to carry one called `auto` — the name the
// pane's own last row uses. The configured entry is the LAST of the three, so the row that takes it
// and the synthetic row that follows are neighbours.
var autoNamedServers = append(append([]ServerChoice{}, twoServers...),
	ServerChoice{Name: subAgentsAutoLabel, Endpoint: "http://auto:9100"})

// autoRowNote is what taking the opt-out states: the label, what it resolved to, and the clause of
// the write that happened — which for this row is a REMOVAL, never "saved".
const autoRowNote = "sub-agents server: auto · this session's own server · sub-agents-server: cleared"

// The `auto` row is the ratified opt-out (ADR 0045's key, owner 2026-09-01): it retargets to the
// EMPTY name and records that same emptiness, which clears the `sub-agents-server:` key so the
// opt-out survives a restart. Both forms of the verb reach it, and both say the same line.
func TestSubAgentsServerAutoRowClearsTheRouting(t *testing.T) {
	t.Parallel()
	t.Run("the picker's last row", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{saved: true}
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server")
		for range twoServers { // past the last configured entry, onto the appended row
			m, _ = stepCmd(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
		}
		m, _ = stepCmd(t, m, keyEnter())

		if want := []string{""}; !reflect.DeepEqual(host.retargets, want) {
			t.Errorf("retargets = %v, want the empty name — the opt-out points at no entry", host.retargets)
		}
		if want := []string{""}; !reflect.DeepEqual(host.recorded, want) {
			t.Errorf("recorded = %v, want the empty name — the key is cleared, not skipped", host.recorded)
		}
		if m.picker.open {
			t.Error("the picker stayed open after the auto row was taken")
		}
		if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != autoRowNote {
			t.Errorf("notes = %v, want %q", got, autoRowNote)
		}
	})

	t.Run("the argument form", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{saved: true}
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server auto")

		if m.picker.open {
			t.Error("the argument form opened the picker")
		}
		if want := []string{""}; !reflect.DeepEqual(host.retargets, want) {
			t.Errorf("retargets = %v, want the empty name from the argument form too", host.retargets)
		}
		if want := []string{""}; !reflect.DeepEqual(host.recorded, want) {
			t.Errorf("recorded = %v, want the empty name", host.recorded)
		}
		if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != autoRowNote {
			t.Errorf("notes = %v, want %q — one line for both forms", got, autoRowNote)
		}
	})

	// A host that wrote nothing claims nothing, the named pick's own posture: the clause states a
	// write that happened, and "cleared" is a write like "saved" is.
	t.Run("a recording that did not happen claims no clause", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{} // saved false, no error
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server auto")

		want := "sub-agents server: auto · this session's own server"
		if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("notes = %v, want %q with no cleared clause", got, want)
		}
	})
}

// A CONFIGURED entry named `auto` outranks the synthetic row in BOTH forms: the entries are the
// file's, and a name the file carries must stay reachable by that name — the invariant that the two
// forms never disagree about what exists cuts this way too.
func TestSubAgentsServerConfiguredAutoEntryWinsTheName(t *testing.T) {
	t.Parallel()
	t.Run("the argument form resolves the entry", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{targets: autoNamedServers, saved: true}
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server auto")

		if want := []string{subAgentsAutoLabel}; !reflect.DeepEqual(host.retargets, want) {
			t.Errorf("retargets = %v, want the configured entry %v, not the opt-out", host.retargets, want)
		}
		want := "sub-agents server: auto" + subAgentsSavedClause
		if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("notes = %v, want %q — an entry was named, so the key was SAVED", got, want)
		}
	})

	t.Run("the picker offers the entry and the opt-out both", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{targets: autoNamedServers, saved: true}
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server")
		rows := m.pickerRows()
		if len(rows) != len(autoNamedServers)+1 {
			t.Fatalf("rows = %v, want every entry plus the opt-out", rows)
		}
		for i := 0; i < len(autoNamedServers)-1; i++ { // onto the configured `auto` entry
			m, _ = stepCmd(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
		}
		stepCmd(t, m, keyEnter())

		if want := []string{subAgentsAutoLabel}; !reflect.DeepEqual(host.retargets, want) {
			t.Errorf("retargets = %v, want the configured entry %v", host.retargets, want)
		}
	})
}

// The accept re-reads the targets, so a `servers:` block emptied under the OPEN overlay costs the
// accept and nothing more: an index past the offering's last row names no entry and moves nothing.
func TestSubAgentsServerAcceptSurvivesTargetsThatVanished(t *testing.T) {
	t.Parallel()
	host := &fakeDelegationHost{saved: true}
	m := seededSubAgents(t, host)

	m, _ = typeCommand(t, m, "/sub-agents-server")
	for range twoServers {
		m, _ = stepCmd(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	// Two more reads answer with the entries — the clamp the key press runs, then the frame the
	// accept maps the highlight against — and the accept's own re-read finds nothing.
	host.entriesLeft = 2
	m, _ = stepCmd(t, m, keyEnter())

	if len(host.retargets) != 0 || len(host.recorded) != 0 {
		t.Errorf("retargets = %v, recorded = %v, want neither — the row named no entry",
			host.retargets, host.recorded)
	}
	if got := noteTexts(m); len(got) != 0 {
		t.Errorf("notes = %v, want none", got)
	}
}

// The answers that are notes: a name no entry carries, surplus arguments, and nothing to delegate to
// (an empty list and an unwired host being one situation for the human).
func TestSubAgentsServerAnswersWithoutRetargeting(t *testing.T) {
	t.Parallel()
	t.Run("unknown name lists the configured ones", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{}
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server nope")

		if len(host.retargets) != 0 {
			t.Errorf("retargets = %v, want none", host.retargets)
		}
		assertPickerDegrade(t, m, `unknown server "nope" — configured: test-host, remote`)
	})

	t.Run("surplus arguments earn the usage line", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{}
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server a b")

		if len(host.retargets) != 0 {
			t.Errorf("retargets = %v, want none", host.retargets)
		}
		assertPickerDegrade(t, m, subAgentsServerUsage)
	})

	t.Run("nothing to delegate to", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			host *fakeDelegationHost
		}{
			{name: "empty targets", host: &fakeDelegationHost{targets: []ServerChoice{}}},
			{name: "unwired host", host: nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var m Model
				if tc.host == nil {
					opts := testOpts
					serverSeams(&opts).list = staticServers(twoServers)
					m, _ = seededPicker(t, opts) // Options.Delegation left nil
				} else {
					m = seededSubAgents(t, tc.host)
				}

				m, _ = typeCommand(t, m, "/sub-agents-server")

				assertPickerDegrade(t, m, noSubAgentsTargetsNote)
			})
		}
	})
}

// A refused retarget is the whole of the answer: nothing moved, so nothing is recorded either.
func TestSubAgentsServerRefusedRetargetRecordsNothing(t *testing.T) {
	t.Parallel()
	host := &fakeDelegationHost{saved: true, retargetErr: errors.New("no servers entry named \"remote\"")}
	m := seededSubAgents(t, host)

	m, _ = typeCommand(t, m, "/sub-agents-server remote")

	if len(host.recorded) != 0 {
		t.Errorf("recorded = %v, want none — the retarget was refused", host.recorded)
	}
	want := `could not retarget the sub-agents: no servers entry named "remote"`
	if got := noteTexts(m); len(got) == 0 || got[len(got)-1] != want {
		t.Errorf("notes = %v, want %q", got, want)
	}
}

// A recording that did not happen claims nothing, and one that FAILED warns while the retarget
// stands: the routing already moved, and the key is best-effort persistence of that fact.
func TestSubAgentsServerRecordingIsBestEffort(t *testing.T) {
	t.Parallel()
	t.Run("skipped silently", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{} // saved false, no error: the binary's silent skip
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server remote")

		if want := "sub-agents server: remote"; noteTexts(m)[0] != want {
			t.Errorf("notes = %v, want %q with no saved clause", noteTexts(m), want)
		}
	})

	t.Run("a failed write warns and the retarget stands", func(t *testing.T) {
		t.Parallel()
		host := &fakeDelegationHost{recordErr: errors.New("permission denied")}
		m := seededSubAgents(t, host)

		m, _ = typeCommand(t, m, "/sub-agents-server remote")

		if want := []string{"remote"}; !reflect.DeepEqual(host.retargets, want) {
			t.Errorf("retargets = %v, want %v — a failed recording undoes nothing", host.retargets, want)
		}
		want := []string{"sub-agents server: remote", "could not record the sub-agents server choice: permission denied"}
		if got := noteTexts(m); !reflect.DeepEqual(got, want) {
			t.Errorf("notes = %v, want %v", got, want)
		}
	})
}

// The ratified mid-run posture (ADR 0045): the verb runs while a worker works, because it moves
// where the NEXT delegation is spawned and reaches no sub-agent already in flight. It is also not on
// the actuation latch's list, so a launcher verb in flight does not block it either.
func TestSubAgentsServerRunsWhileTheWorkerWorks(t *testing.T) {
	t.Parallel()
	spec, ok := commandByName("sub-agents-server")
	if !ok || !spec.whileRunning || !spec.takesArgs || !spec.runsBareAtAccept {
		t.Fatalf("commandSpec = %+v, want an argument-taking, bare-running verb that is safe mid-run", spec)
	}
	if actuationBlocked("sub-agents-server") {
		t.Error("the actuation latch blocked /sub-agents-server; retargeting touches no server this session is on")
	}

	host := &fakeDelegationHost{saved: true}
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list = staticServers(append([]ServerChoice{ephemeralRow}, twoServers...))
	host.targets = twoServers
	opts.Delegation = host
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m, _ = typeCommand(t, m, "open the exchange")
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v, want running", m.state)
	}

	m, _ = typeCommand(t, m, "/sub-agents-server remote")

	if want := []string{"remote"}; !reflect.DeepEqual(host.retargets, want) {
		t.Errorf("retargets = %v, want %v mid-run", host.retargets, want)
	}
	if got := plain(m.View()); strings.Contains(got, "queued command") {
		t.Errorf("a whileRunning verb was queued instead of run:\n%s", got)
	}

	// The BARE form too: the overlay opens over a working agent and claims its own keys, or it would
	// be a modal nobody can answer (the picker's key claim, model.go).
	m, _ = typeCommand(t, m, "/sub-agents-server")
	if !m.picker.open || m.picker.kind != pickerSubAgentsServer {
		t.Fatalf("picker = {open:%v kind:%v} mid-run, want the sub-agents picker", m.picker.open, m.picker.kind)
	}
	m, _ = stepCmd(t, m, keyEnter())
	if want := []string{"remote", "test-host"}; !reflect.DeepEqual(host.retargets, want) {
		t.Errorf("retargets = %v, want %v — the picker's own accept lands mid-run", host.retargets, want)
	}
}

// ----------------------------------------------------------------------------
// The autonomy ladder — the mode picker
// ----------------------------------------------------------------------------

// openModePicker is an idle, sized session on `start` with the mode picker up, plus the fakeEngine
// whose SetMode the accept has to drive. The pane has no verb of its own — Shift+Tab stays the
// keyboard route and the footer's marker is what opens it — so the state is set here the way the
// marker's click sets it.
func openModePicker(t *testing.T, start domain.Mode) (Model, *fakeEngine) {
	t.Helper()
	m, eng := newModeModel(t, start)
	m.picker = picker{open: true, kind: pickerMode}
	return m, eng
}

// The pane offers the whole ladder in the order Shift+Tab walks it, each row led by the very marker
// the footer paints for that rung and followed by what the rung permits, under the choosing legend:
// nothing here re-points the session at another model or server, which is all "switch" may promise.
func TestPickerModeOffersTheLadderInOrder(t *testing.T) {
	t.Parallel()
	m, _ := openModePicker(t, domain.ModePlan)

	rows := m.pickerRows()
	var got []string
	for _, row := range rows {
		got = append(got, row[0])
	}
	want := []string{
		modeMarker(m.th, domain.ModePlan), modeMarker(m.th, domain.ModeAskBefore),
		modeMarker(m.th, domain.ModeAllowEdits), modeMarker(m.th, domain.ModeAuto),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %v, want the four rungs in ladder order %v", got, want)
	}
	for i, row := range rows {
		if len(row) != 2 || strings.TrimSpace(strings.TrimPrefix(row[1], "—")) == "" {
			t.Errorf("row %d = %v, want the marker and a sentence for what the rung permits", i, row)
		}
	}
	if got := m.pickerTitle(); !strings.Contains(got, "autonomy mode") {
		t.Errorf("title = %q, want it to name the autonomy ladder", got)
	}
	if got := pickerHintFor(pickerMode); !strings.Contains(got, "⏎ choose") {
		t.Errorf("hint = %q, want the choosing verb rather than a switch", got)
	}
}

// The two lower rungs' glosses say where each may write without asking: the session scratch dir
// is the one target Plan writes and the one write Ask-Before does not gate (ADR 0012 second
// loosen, 2026-09-14), so a gloss calling Plan write-free or Ask-Before all-gating would misread the
// ladder to the human choosing a rung. The strings are pinned whole.
func TestModeGlossNamesTheScratchDirOnTheLowerRungs(t *testing.T) {
	t.Parallel()
	for mode, want := range map[domain.Mode]string{
		domain.ModePlan:      "reads and reports; writes only its scratch dir",
		domain.ModeAskBefore: "asks first for every edit outside its scratch dir and every command",
	} {
		if got := modeGloss(mode); got != want {
			t.Errorf("modeGloss(%s) = %q, want %q", mode, got, want)
		}
	}
}

// ⏎ on a rung does exactly what Shift+Tab onto that rung does — the engine seam first, then
// opts.Mode, which is what the footer reads — and closes the overlay behind it.
func TestPickerModeAcceptMovesTheRungLikeShiftTab(t *testing.T) {
	t.Parallel()
	m, eng := openModePicker(t, domain.ModePlan)

	m = step(t, m, keyDown()) // plan → ask before
	m = step(t, m, keyDown()) // → allow edits
	m, _ = stepCmd(t, m, keyEnter())

	if m.picker.open {
		t.Errorf("the overlay is still open after ⏎")
	}
	if m.opts.Mode != domain.ModeAllowEdits {
		t.Errorf("opts.Mode = %q, want %q — the footer renders the mode from opts", m.opts.Mode, domain.ModeAllowEdits)
	}
	if got := eng.modesSet(); len(got) != 1 || got[0] != domain.ModeAllowEdits {
		t.Errorf("engine SetMode = %v, want [%q]", got, domain.ModeAllowEdits)
	}
	if footer := ansiPattern.ReplaceAllString(m.footerContent(80), ""); !strings.Contains(footer, "allow edits") {
		t.Errorf("footer = %q, want the rung the pane took", footer)
	}
}

// The Auto row is offered on every host and taking it ACTS, unlike /schedule's blocked-auto answer:
// this is the session's own ladder, which Shift+Tab already reaches unconditionally, so refusing it
// in one route only would be a new restriction.
func TestPickerModeAutoRungActsOnEveryHost(t *testing.T) {
	t.Parallel()
	m, eng := openModePicker(t, domain.ModePlan)
	m.opts.ScheduleAutoBlocked = "this host cannot fence the filesystem"

	if got := len(m.pickerRows()); got != 4 {
		t.Fatalf("rows = %d, want all four rungs offered whatever the host can fence", got)
	}
	for i := 0; i < 3; i++ {
		m = step(t, m, keyDown())
	}
	m, _ = stepCmd(t, m, keyEnter())

	if m.opts.Mode != domain.ModeAuto {
		t.Errorf("opts.Mode = %q, want %q", m.opts.Mode, domain.ModeAuto)
	}
	if got := eng.modesSet(); len(got) != 1 || got[0] != domain.ModeAuto {
		t.Errorf("engine SetMode = %v, want [%q] — the rung acts, it is not answered", got, domain.ModeAuto)
	}
}

// esc is a "not now": the overlay closes and neither the engine's rung nor the one the footer reads
// has moved, even from a highlight the human walked onto.
func TestPickerModeEscapeMovesNothing(t *testing.T) {
	t.Parallel()
	m, eng := openModePicker(t, domain.ModeAskBefore)

	m = step(t, m, keyDown())
	m = step(t, m, keyEsc())

	if m.picker.open {
		t.Errorf("the overlay is still open after esc")
	}
	if m.opts.Mode != domain.ModeAskBefore {
		t.Errorf("opts.Mode = %q, want the rung the session was on", m.opts.Mode)
	}
	if got := eng.modesSet(); len(got) != 0 {
		t.Errorf("engine SetMode = %v, want no call at all", got)
	}
}

// measuredServers are twoServers with a measured summary each (ADR 0085): the session's own entry
// with a full one, the other under the sample floor.
var measuredServers = []ServerChoice{
	{Name: "test-host", Endpoint: "http://localhost:1234", Stats: &ServerSummary{
		Model: "qwen", Total: 20, Failed: 2, TTFT: 1800 * time.Millisecond, HasTTFT: true,
		TokensPerSec: 42, HasTokensPerSec: true,
	}},
	{Name: "remote", Endpoint: "http://remote:8080", Stats: &ServerSummary{Model: "qwen", Total: 3, NoData: true}},
}

// fullSummaryCell and noDataCell are the summary cells measuredServers draw.
const (
	fullSummaryCell = "· ttft 1.8s · 42 tok/s · 2/20 failed"
	noDataCell      = "· no data"
)

// seededServerPicker is a ready model whose `/server` picker is open over servers at the given width.
func seededServerPicker(t *testing.T, servers []ServerChoice, width int) Model {
	t.Helper()
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = staticServers(servers), (&fakeSwitch{}).switchTo
	m, _ := seededPicker(t, opts)
	m = step(t, m, tea.WindowSizeMsg{Width: width, Height: 40})
	m, _ = typeCommand(t, m, "/server")
	return m
}

// On a pane wide enough for everything, a measured server's row reads name — endpoint · summary,
// the summary a column of its own after the "· current" mark so the painter's right-hand truncation
// reaches it before the mark; a server under the sample floor says "no data".
func TestServerPickerRowsShowTheMeasuredSummary(t *testing.T) {
	t.Parallel()
	m := seededServerPicker(t, measuredServers, 140)

	want := []popupRow{
		{"test-host", "— http://localhost:1234", currentRowCell, fullSummaryCell},
		{"remote", "— http://remote:8080", "", noDataCell},
	}
	if got := m.pickerRows(); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	got := plain(m.View())
	for _, want := range []string{"http://localhost:1234", "ttft 1.8s · 42 tok/s · 2/20 failed", "no data"} {
		if !strings.Contains(got, want) {
			t.Errorf("the pane is missing %q:\n%s", want, got)
		}
	}
}

// At a width the endpoints no longer fit beside the summaries, the endpoint drops first — its column
// collapses and the name and the whole summary stay; narrower still, the summary truncates and the
// name is never what goes.
func TestServerPickerNarrowDropsTheEndpointFirst(t *testing.T) {
	t.Parallel()
	m := seededServerPicker(t, measuredServers, 70)

	rows := m.pickerRows()
	if want := (popupRow{"test-host", "", currentRowCell, fullSummaryCell}); !reflect.DeepEqual(rows[0], want) {
		t.Fatalf("narrow row = %q, want %q", rows[0], want)
	}
	got := plain(m.View())
	if strings.Contains(got, "http://localhost:1234") {
		t.Errorf("the narrow pane still shows the endpoint:\n%s", got)
	}
	if !strings.Contains(got, "ttft 1.8s · 42 tok/s · 2/20 failed") {
		t.Errorf("the narrow pane truncated the summary before it had to:\n%s", got)
	}

	m = seededServerPicker(t, measuredServers, 36)
	got = plain(m.View())
	if !strings.Contains(got, "test-host") || !strings.Contains(got, "remote") {
		t.Errorf("the narrowest pane lost a server name:\n%s", got)
	}
	if !strings.Contains(got, "ttft") || strings.Contains(got, "2/20 failed") || !strings.Contains(got, "…") {
		t.Errorf("the narrowest pane should truncate the summary with an ellipsis:\n%s", got)
	}
}

// With `server-stats: off` (every summary nil) the rows are the three cells they always were, and a
// narrow pane keeps its endpoints — nothing about the summary rule reaches a pane without summaries.
func TestServerPickerRowsWithoutStatsAreUnchanged(t *testing.T) {
	t.Parallel()
	for _, width := range []int{140, 40} {
		m := seededServerPicker(t, twoServers, width)
		for i, row := range m.pickerRows() {
			if len(row) != 3 || row[1] != "— "+twoServers[i].Endpoint {
				t.Errorf("width %d: rows[%d] = %q, want the plain three cells", width, i, row)
			}
		}
		if got := plain(m.View()); strings.Contains(got, "no data") || strings.Contains(got, "ttft") {
			t.Errorf("width %d: the pane drew a summary with stats off:\n%s", width, got)
		}
	}
}

// `/sub-agents-server` shows the same summary after the endpoint-and-description cell, and at a
// narrow width drops the endpoint but keeps the description — the choice's reason, not its address.
func TestSubAgentsServerPickerShowsTheMeasuredSummary(t *testing.T) {
	t.Parallel()
	targets := []ServerChoice{
		{Name: "grunt", Endpoint: "http://grunt:2222", Description: "fast 4B", Stats: measuredServers[0].Stats},
		{Name: "plain", Endpoint: "http://plain:3333", Stats: measuredServers[1].Stats},
	}
	open := func(width int) Model {
		m := seededSubAgents(t, &fakeDelegationHost{targets: targets})
		m = step(t, m, tea.WindowSizeMsg{Width: width, Height: 40})
		m, _ = typeCommand(t, m, "/sub-agents-server")
		return m
	}

	wide := open(140).pickerRows()
	want := []popupRow{
		{"grunt", "— http://grunt:2222 · fast 4B", fullSummaryCell},
		{"plain", "— http://plain:3333", noDataCell},
		{subAgentsAutoLabel, subAgentsAutoDescription},
	}
	if !reflect.DeepEqual(wide, want) {
		t.Fatalf("wide rows = %q, want %q", wide, want)
	}

	narrow := open(64)
	want = []popupRow{
		{"grunt", "— fast 4B", fullSummaryCell},
		{"plain", "", noDataCell},
		{subAgentsAutoLabel, subAgentsAutoDescription},
	}
	if got := narrow.pickerRows(); !reflect.DeepEqual(got, want) {
		t.Fatalf("narrow rows = %q, want %q", got, want)
	}
	if got := plain(narrow.View()); strings.Contains(got, "http://grunt:2222") || !strings.Contains(got, "fast 4B") {
		t.Errorf("the narrow pane should drop the endpoint and keep the description:\n%s", got)
	}
}

// The summary cell's wording: a duration under a second in milliseconds, a missing rate as
// "— tok/s", a missing ttft as "ttft —", and a summary of the last RECORDED model rather than the
// bound one naming that model first, in parentheses.
func TestServerRowsSummaryCell(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   *ServerSummary
		want string
	}{
		{"nil", nil, ""},
		{"no data", &ServerSummary{NoData: true}, "· no data"},
		{"no data, last recorded", &ServerSummary{Model: "llama", LastRecorded: true, NoData: true}, "· (llama) no data"},
		{"full", measuredServers[0].Stats, fullSummaryCell},
		{"no tok/s", &ServerSummary{Total: 6, TTFT: 850 * time.Millisecond, HasTTFT: true}, "· ttft 850ms · — tok/s · 0/6 failed"},
		{"no ttft", &ServerSummary{Total: 5, Failed: 5}, "· ttft — · — tok/s · 5/5 failed"},
		{"last recorded", &ServerSummary{
			Model: "qwen", LastRecorded: true, Total: 5, TTFT: 2 * time.Second, HasTTFT: true,
			TokensPerSec: 30.4, HasTokensPerSec: true,
		}, "· (qwen) ttft 2.0s · 30 tok/s · 0/5 failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := serverSummaryCell(tc.in); got != tc.want {
				t.Errorf("serverSummaryCell = %q, want %q", got, tc.want)
			}
		})
	}
}
