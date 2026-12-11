package tui

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
)

// The TUI half of a Server fallback (ADR 0105): the engine already rehomed a seat onto a fallback
// server mid-Turn and announced it with one UpstreamSwitchedEvent. Every seat's switch is one note;
// the session seat's is also followed — the host moves its Monitor and the display adopts the
// fallback's server, model and window — so the heartbeat beats the fallback from then on without a
// second "model changed" note, and `/server` back to the primary is a real move.

// fallbackWindow is the window the fake host says the engine was bound to on the fallback.
const fallbackWindow = 8192

// sessionSwitch is the session seat's switch from the seeded session's server onto "remote".
func sessionSwitch(depth int) domain.UpstreamSwitchedEvent {
	return domain.UpstreamSwitchedEvent{
		EventBase:  domain.EventBase{Depth: depth},
		FromServer: "test-host", FromModel: "test-model",
		ToServer: "remote", ToModel: "remote-model",
		Fault: "status 503", Waited: 2 * time.Second,
		Seat: domain.UpstreamSeatSession,
	}
}

// fakeFollow stands in for the composition root's follow of a committed fallback: it records every
// server it was asked to follow and answers with what the binary would have adopted, which tweak
// (when set) restates before it is answered.
type fakeFollow struct {
	calls []string
	err   error
	tweak func(*ServerFallbackResult)
}

func (f *fakeFollow) follow(name string) (ServerFallbackResult, error) {
	f.calls = append(f.calls, name)
	if f.err != nil {
		return ServerFallbackResult{}, f.err
	}
	result := ServerFallbackResult{
		Endpoint:       "http://remote:8080",
		HostAlias:      name,
		Model:          "remote-model",
		ContextWindow:  fallbackWindow,
		ObservedWindow: fallbackWindow,
	}
	if f.tweak != nil {
		f.tweak(&result)
	}
	return result, nil
}

// seededFallback is a ready, idle session on test-host with the switch and the follow seams wired.
func seededFallback(t *testing.T, follow *fakeFollow) (Model, *fakeSwitch, *fakeRebind) {
	t.Helper()
	sw := &fakeSwitch{}
	opts := testOpts
	seams := serverSeams(&opts)
	seams.list, seams.switchTo, seams.follow = staticServers(twoServers), sw.switchTo, follow.follow
	m, rb := seededPicker(t, opts)
	return m, sw, rb
}

// The session seat's switch, whichever agent on the seat hit the fault — the top-level one or an
// unrouted child — writes one note and is followed: the display adopts the fallback, the fallback's
// profile is settled by one rebind (at once here, where nothing holds the engine), the next beat
// off it is no change, and `/server test-host` afterwards is a move back rather than "already on".
func TestFallbackSessionSeatSwitchIsNotedAndFollowed(t *testing.T) {
	t.Parallel()
	for _, depth := range []int{0, 1} {
		t.Run("depth "+strconv.Itoa(depth), func(t *testing.T) {
			t.Parallel()
			follow := &fakeFollow{}
			m, sw, rb := seededFallback(t, follow)
			notesBefore := len(noteTexts(m))

			m, cmd := stepCmd(t, m, eventMsg{Event: sessionSwitch(depth)})

			if want := []string{"remote"}; !reflect.DeepEqual(follow.calls, want) {
				t.Fatalf("follow calls = %v, want %v", follow.calls, want)
			}
			want := "server fallback: test-host (test-model) failed (status 503); " +
				"continuing on remote (remote-model) after waiting 2s"
			if got := noteTexts(m)[notesBefore:]; !reflect.DeepEqual(got, []string{want}) {
				t.Errorf("new notes = %q, want only %q", got, want)
			}
			if m.opts.Endpoint != "http://remote:8080" || m.opts.HostAlias != "remote" ||
				m.opts.Model != "remote-model" || m.opts.ContextWindow != fallbackWindow {
				t.Errorf("opts = {%q %q %q %d}, want the fallback adopted", m.opts.Endpoint,
					m.opts.HostAlias, m.opts.Model, m.opts.ContextWindow)
			}
			if box := m.transcript.entries[0]; box.kind != entryStartup || box.startup.Host != "remote" {
				t.Errorf("start-up box = %+v, want it restated on the fallback", box.startup)
			}
			if cmd == nil {
				t.Fatal("the follow armed no beat — a beat in flight against the server left would stay live")
			}
			settle := []rebindCall{{model: "remote-model", window: fallbackWindow}}
			if !reflect.DeepEqual(rb.calls, settle) {
				t.Fatalf("rebind calls = %+v, want the one settle %+v", rb.calls, settle)
			}

			notesBefore = len(noteTexts(m))
			m = foldBeatMsg(t, m, upBeat("remote-model", fallbackWindow))

			if !reflect.DeepEqual(rb.calls, settle) {
				t.Errorf("rebind calls = %+v, want only the settle %+v — the fallback's beat is no change", rb.calls, settle)
			}
			if got := noteTexts(m)[notesBefore:]; len(got) != 0 {
				t.Errorf("the fallback's first beat wrote %q, want no second note", got)
			}

			m, _ = typeCommand(t, m, "/server test-host")

			if want := []string{"test-host"}; !reflect.DeepEqual(sw.calls, want) {
				t.Errorf("switch calls = %v, want %v — the session is on remote now", sw.calls, want)
			}
			if m.opts.HostAlias != "test-host" {
				t.Errorf("HostAlias = %q, want the session moved back to test-host", m.opts.HostAlias)
			}
		})
	}
}

// A switch that lands mid-Turn settles the fallback's profile at the Turn's end boundary: nothing
// is rebound while the worker holds the engine, and the Exchange's end runs the one rebind — on the
// window the fallback's beat OBSERVED, not the pinned one the engine was handed, with the dial it
// reported — which clears an effort override the fallback model does not offer and writes no
// second model-change note.
func TestFallbackSessionSeatSwitchSettlesAtTheBoundary(t *testing.T) {
	t.Parallel()
	const observedWindow = 32768
	effort := domain.EffortSupport{
		Supported: true, Dialect: domain.EffortDialectReasoning, Efforts: []string{"low"}, Default: "low",
	}
	follow := &fakeFollow{tweak: func(r *ServerFallbackResult) {
		r.ObservedWindow = observedWindow
		r.ObservedDialect = effort.Dialect
		r.ObservedEffort = effort
	}}
	m, _, rb := seededFallback(t, follow)
	// The binary binds the entry's pin over the observed window, as rootWiring.rebind does.
	rb.answer = func(model string, _ int) (RebindResult, error) {
		return RebindResult{Model: model, ContextWindow: fallbackWindow}, nil
	}
	m.eng.SetEffortOverride(domain.EffortHigh)
	startStubWorker(t, &m)
	notesBefore := len(noteTexts(m))

	m = step(t, m, eventMsg{Event: sessionSwitch(0)})

	if len(rb.calls) != 0 {
		t.Fatalf("rebind calls = %+v mid-Turn, want none while the worker holds the engine", rb.calls)
	}
	if override, _ := m.eng.ThinkingEffort(); override != domain.EffortHigh {
		t.Errorf("override = %q mid-Turn, want high kept until the boundary", override)
	}

	m = step(t, m, exchangeDoneMsg{})

	want := []rebindCall{{model: "remote-model", window: observedWindow, dialect: effort.Dialect}}
	if !reflect.DeepEqual(rb.calls, want) {
		t.Errorf("rebind calls = %+v, want the one settle on the observed window %+v", rb.calls, want)
	}
	if m.hb.pendingRebind != nil {
		t.Errorf("pendingRebind = %+v, want it cleared by the boundary", m.hb.pendingRebind)
	}
	if m.opts.Model != "remote-model" || m.opts.ContextWindow != fallbackWindow {
		t.Errorf("opts = {%q %d}, want the fallback's model on its pinned window", m.opts.Model, m.opts.ContextWindow)
	}
	if override, _ := m.eng.ThinkingEffort(); override != "" {
		t.Errorf("override = %q after the boundary, want it cleared — remote-model offers only low", override)
	}
	notes := noteTexts(m)[notesBefore:]
	if n := countNotes(m, "model changed"); n != 0 {
		t.Errorf("model-change notes = %d, want none — the fallback note already said it; notes = %q", n, notes)
	}
	cleared := effortClearedNote(domain.EffortHigh, "", "remote-model", "low")
	if n := countNotes(m, cleared); n != 1 {
		t.Errorf("notes = %q, want exactly one %q", notes, cleared)
	}
}

// A background workflow child on the session's live holder that hit the fault moved the session's
// own seat: its switch is workflow-owned, yet it is noted once and followed like any other.
func TestFallbackBackgroundSessionSeatSwitchIsFollowed(t *testing.T) {
	t.Parallel()
	follow := &fakeFollow{}
	m, _, _ := seededFallback(t, follow)
	m = foldEvents(t, m, bgPhase(domain.WorkflowStarted))
	switched := sessionSwitch(1)
	switched.EventBase = bgChildBase("run-bg-1")
	if !m.workflows.owns(switched) {
		t.Fatal("the background child's switch is not workflow-owned; the test would not reach the owned path")
	}
	notesBefore := len(noteTexts(m))

	m, cmd := stepCmd(t, m, eventMsg{Event: switched})

	if want := []string{"remote"}; !reflect.DeepEqual(follow.calls, want) {
		t.Fatalf("follow calls = %v, want %v", follow.calls, want)
	}
	want := "server fallback: test-host (test-model) failed (status 503); " +
		"continuing on remote (remote-model) after waiting 2s"
	if got := noteTexts(m)[notesBefore:]; !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("new notes = %q, want only %q", got, want)
	}
	if m.opts.HostAlias != "remote" || m.opts.Model != "remote-model" || m.opts.ContextWindow != fallbackWindow {
		t.Errorf("opts = {%q %q %d}, want the fallback adopted", m.opts.HostAlias, m.opts.Model, m.opts.ContextWindow)
	}
	if cmd == nil {
		t.Error("the follow armed no beat — a beat in flight against the server left would stay live")
	}
}

// A Sub-agents seat's switch is noted, naming that seat's servers, and moves no part of the session:
// nothing is followed and the display stays on the session's server.
func TestFallbackSubAgentsSeatSwitchIsNotedAndNotFollowed(t *testing.T) {
	t.Parallel()
	follow := &fakeFollow{}
	m, _, _ := seededFallback(t, follow)
	before := m.opts
	notesBefore := len(noteTexts(m))
	switched := domain.UpstreamSwitchedEvent{
		EventBase:  domain.EventBase{Depth: 1},
		FromServer: "delegate", FromModel: "small",
		ToServer: "delegate-backup", ToModel: "smaller",
		Fault: "connection", Waited: 0,
		Seat: domain.UpstreamSeatSubAgents,
	}

	m = step(t, m, eventMsg{Event: switched})

	if len(follow.calls) != 0 {
		t.Errorf("follow calls = %v, want none — a Sub-agents seat is not the session's", follow.calls)
	}
	want := "sub-agents server fallback: delegate (small) failed (connection); " +
		"continuing on delegate-backup (smaller) after waiting 0s"
	if got := noteTexts(m)[notesBefore:]; !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("new notes = %q, want only %q", got, want)
	}
	if m.opts.Endpoint != before.Endpoint || m.opts.HostAlias != before.HostAlias || m.opts.Model != before.Model {
		t.Errorf("opts moved to {%q %q %q}, want the session's server kept", m.opts.Endpoint,
			m.opts.HostAlias, m.opts.Model)
	}
}

// A watcher of another session's journal folds the switch to its note and follows nothing: the
// server it would follow is not this process's.
func TestFallbackWatchedSwitchIsNotedAndNotFollowed(t *testing.T) {
	t.Parallel()
	follow := &fakeFollow{}
	m, _, _ := seededFallback(t, follow)

	m = m.foldWatchedEvent(sessionSwitch(0))

	if len(follow.calls) != 0 {
		t.Errorf("follow calls = %v, want none for a watched journal", follow.calls)
	}
	if n := countNotes(m, "server fallback: test-host"); n != 1 {
		t.Errorf("fallback notes = %d, want 1; notes = %q", n, noteTexts(m))
	}
	if m.opts.HostAlias != "test-host" {
		t.Errorf("HostAlias = %q, want the display left on test-host", m.opts.HostAlias)
	}
}

// A watcher folds a background workflow child's switch of the session's own seat to the one note the
// owner's transcript carries, and follows nothing: the server it names is not this process's.
func TestFallbackWatchedBackgroundSessionSeatSwitchIsNotedAndNotFollowed(t *testing.T) {
	t.Parallel()
	follow := &fakeFollow{}
	m, _, _ := seededFallback(t, follow)
	m = m.foldWatchedEvent(bgPhase(domain.WorkflowStarted))
	switched := sessionSwitch(1)
	switched.EventBase = bgChildBase("run-bg-1")
	if !m.workflows.owns(switched) {
		t.Fatal("the background child's switch is not workflow-owned; the test would not reach the owned path")
	}
	notesBefore := len(noteTexts(m))

	m = m.foldWatchedEvent(switched)

	if len(follow.calls) != 0 {
		t.Errorf("follow calls = %v, want none for a watched journal", follow.calls)
	}
	want := "server fallback: test-host (test-model) failed (status 503); " +
		"continuing on remote (remote-model) after waiting 2s"
	if got := noteTexts(m)[notesBefore:]; !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("new notes = %q, want only %q", got, want)
	}
	if m.opts.HostAlias != "test-host" {
		t.Errorf("HostAlias = %q, want the display left on test-host", m.opts.HostAlias)
	}
}

// A background workflow child's Sub-agents seat switch moves no part of the session: neither the
// live fold nor a watcher's notes or follows it.
func TestFallbackBackgroundSubAgentsSeatSwitchIsUnnoted(t *testing.T) {
	t.Parallel()
	switched := domain.UpstreamSwitchedEvent{
		EventBase:  bgChildBase("run-bg-1"),
		FromServer: "delegate", FromModel: "small",
		ToServer: "delegate-backup", ToModel: "smaller",
		Fault: "connection", Waited: 0,
		Seat: domain.UpstreamSeatSubAgents,
	}
	paths := []struct {
		name string
		fold func(*testing.T, Model, domain.Event) Model
	}{
		{"live", func(t *testing.T, m Model, e domain.Event) Model { return step(t, m, eventMsg{Event: e}) }},
		{"watched", func(_ *testing.T, m Model, e domain.Event) Model { return m.foldWatchedEvent(e) }},
	}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			follow := &fakeFollow{}
			m, _, _ := seededFallback(t, follow)
			m = path.fold(t, m, bgPhase(domain.WorkflowStarted))
			if !m.workflows.owns(switched) {
				t.Fatal("the background child's switch is not workflow-owned; the test would not reach the owned path")
			}
			notesBefore := len(noteTexts(m))

			m = path.fold(t, m, switched)

			if len(follow.calls) != 0 {
				t.Errorf("follow calls = %v, want none — a Sub-agents seat is not the session's", follow.calls)
			}
			if got := noteTexts(m)[notesBefore:]; len(got) != 0 {
				t.Errorf("new notes = %q, want none", got)
			}
		})
	}
}

// A host with nothing to follow says so once beside the fallback note, and the display stays put.
func TestFallbackFollowRefusedLeavesTheDisplay(t *testing.T) {
	t.Parallel()
	follow := &fakeFollow{err: errors.New("the seat never landed there")}
	m, _, _ := seededFallback(t, follow)

	m = step(t, m, eventMsg{Event: sessionSwitch(0)})

	if m.opts.HostAlias != "test-host" || m.opts.Model != "test-model" {
		t.Errorf("opts = {%q %q}, want the display left on test-host", m.opts.HostAlias, m.opts.Model)
	}
	notes := noteTexts(m)
	if len(notes) == 0 || !strings.Contains(notes[len(notes)-1], "could not follow remote: the seat never landed there") {
		t.Errorf("notes = %q, want the refusal said last", notes)
	}
}

// The note names a server with no known model by its name alone.
func TestFallbackNoteNamesAServerWithNoModelAlone(t *testing.T) {
	t.Parallel()
	switched := sessionSwitch(0)
	switched.FromModel = ""

	got := fallbackNote(switched)

	want := "server fallback: test-host failed (status 503); continuing on remote (remote-model) after waiting 2s"
	if got != want {
		t.Errorf("fallbackNote = %q, want %q", got, want)
	}
}

// The tests below read the display after a fallback is followed and before the beat followFallback
// arms has landed: an Up beat off the fallback would set the offering, the effort tell and the
// published State itself (foldBeat), so only that window shows what the follow alone takes.

// fallbackFooter is the footer's plain text, wide enough to hold every segment.
func fallbackFooter(m Model) string {
	return ansiPattern.ReplaceAllString(m.footerContent(120), "")
}

// After a fallback the `/model` picker offers the fallback's advertised models, not the server
// left's, and `/model <id>` names a model against that same offering.
func TestFallbackShowsTheFallbacksOffering(t *testing.T) {
	t.Parallel()
	follow := &fakeFollow{tweak: func(r *ServerFallbackResult) {
		r.ObservedModels = []heartbeat.ModelSummary{
			{ID: "remote-model", ContextWindow: fallbackWindow},
			{ID: "remote-coder", ContextWindow: 16384},
		}
	}}
	m, _, _ := seededFallback(t, follow)

	m = step(t, m, eventMsg{Event: sessionSwitch(0)})
	m, _ = typeCommand(t, m, "/model other-model")

	want := `unknown model "other-model" — /model with no argument lists what the server serves`
	if notes := noteTexts(m); len(notes) == 0 || notes[len(notes)-1] != want {
		t.Errorf("notes = %q, want the server left's model refused last: %q", notes, want)
	}

	m, _ = typeCommand(t, m, "/model")

	if !m.picker.open || m.picker.kind != pickerModel {
		t.Fatalf("picker = {open:%v kind:%v}, want an open model picker", m.picker.open, m.picker.kind)
	}
	rows := m.pickerRows()
	if len(rows) != 1 || rows[0][0] != "remote-coder" {
		t.Errorf("rows = %v, want only the fallback's other model remote-coder", rows)
	}
}

// After a fallback the footer states the fallback model's effort tell, which the server left never
// reported.
func TestFallbackFooterShowsTheFallbacksEffort(t *testing.T) {
	t.Parallel()
	effort := domain.EffortSupport{
		Supported: true, Dialect: domain.EffortDialectReasoning, Efforts: []string{"low", "medium"}, Default: "medium",
	}
	follow := &fakeFollow{tweak: func(r *ServerFallbackResult) {
		r.ObservedDialect = effort.Dialect
		r.ObservedEffort = effort
	}}
	m, _, _ := seededFallback(t, follow)
	if footer := fallbackFooter(m); strings.Contains(footer, "medium") {
		t.Fatalf("footer = %q before the fallback, want no effort word — the test would prove nothing", footer)
	}

	m = step(t, m, eventMsg{Event: sessionSwitch(0)})

	if footer, want := fallbackFooter(m), "remote ✦ remote-model ✦ medium"; !strings.Contains(footer, want) {
		t.Errorf("footer = %q, want the run %q — the fallback's effort tell", footer, want)
	}
	if got := m.effortSupport(); !reflect.DeepEqual(got, effort) {
		t.Errorf("effortSupport = %+v, want the fallback's %+v", got, effort)
	}
}

// A fallback drops the failure the server left had piled up but keeps everOnline, so the offline
// debounce starts over on the fallback: one idle failure there is absorbed rather than believed at
// once, and does not join the one seeded on the server left to cross the threshold.
func TestFallbackRestartsTheOfflineDebounce(t *testing.T) {
	t.Parallel()
	follow := &fakeFollow{}
	m, _, _ := seededFallback(t, follow)
	m = foldBeatMsg(t, m, downBeat("timeout")) // one idle failure on test-host: debounced
	if m.hb.offline || m.hb.failures != 1 {
		t.Fatalf("hb = {offline:%v failures:%d}, want one debounced failure seeded", m.hb.offline, m.hb.failures)
	}

	m = step(t, m, eventMsg{Event: sessionSwitch(0)})

	if m.hb.failures != 0 || m.hb.lastFailure != "" || !m.hb.everOnline {
		t.Errorf("hb = {failures:%d lastFailure:%q everOnline:%v}, want the left server's failure dropped "+
			"and everOnline kept", m.hb.failures, m.hb.lastFailure, m.hb.everOnline)
	}

	m = foldBeatMsg(t, m, downBeat("connection refused")) // one idle failure on remote

	if m.hb.offline {
		t.Errorf("footer = %q, want online — one failure on the fallback is debounced", fallbackFooter(m))
	}
}

// A fallback off a server the footer called offline reports the server up, as the `/server` reset
// does, so a latched absent verdict about the server left refuses no Firing on the fallback; the
// footer stops saying offline, and the fallback's first idle-folded beat publishes whatever it finds.
func TestFallbackReportsTheServerUp(t *testing.T) {
	t.Parallel()
	var reports []upstreamReport
	follow := &fakeFollow{}
	opts := testOpts
	recordUpstream(&opts, &reports)
	seams := serverSeams(&opts)
	seams.list, seams.switchTo, seams.follow = staticServers(twoServers), (&fakeSwitch{}).switchTo, follow.follow
	m, _ := seededPicker(t, opts)
	m = foldBeatMsg(t, m, downBeat("timeout"))
	m = foldBeatMsg(t, m, downBeat("timeout")) // the second idle failure: the offline crossing
	if !m.hb.offline {
		t.Fatal("the footer never crossed offline; the test would prove nothing")
	}

	m = step(t, m, eventMsg{Event: sessionSwitch(0)})

	want := []upstreamReport{
		{state: heartbeat.Up},
		{state: heartbeat.Absent, failure: "timeout"},
		{state: heartbeat.Up},
	}
	if !reflect.DeepEqual(reports, want) {
		t.Errorf("reports = %+v, want %+v — the first contact, the offline crossing and the fallback's "+
			"report up", reports, want)
	}
	if footer := fallbackFooter(m); m.hb.offline || m.hb.loading || strings.Contains(footer, offlineLabel) {
		t.Errorf("footer = %q, want the fallback shown online", footer)
	}
	if m.hb.reported {
		t.Error("hb.reported is set after the fallback, want it cleared so the fallback's first beat publishes")
	}
}
