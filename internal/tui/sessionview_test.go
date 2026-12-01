package tui

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitstatus"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/sidepanel"
)

// ----------------------------------------------------------------------------
// The session seat: one operation writes the session-owned fields (seatSession)
// ----------------------------------------------------------------------------

// spentSessionModel is a session that has been lived in: every field a session boundary owns
// holds something of the session being closed.
func spentSessionModel(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t)
	m.transcript.addUser("an old question", nil)
	m.spentSkills = map[string]bool{"review": true}
	m.ctxUsed = 4096
	m.usage = domain.Usage{Calls: 3, PromptTokens: 3000, TotalTokens: 3000}
	m.usageBase = domain.Usage{Calls: 1, PromptTokens: 1000, TotalTokens: 1000}
	m.delegateUsage = childTotals
	m.servedModels = []string{"old-answerer"}
	m.sessionCurrency = "EUR"
	m.panel = sidepanel.New(time.Now)
	m.detached = true
	m.flash = "copied 12 chars"
	m.autoTitleFired = true
	m.titleTouched = true
	m.pendingTitle = titleStash{name: "late title"}
	m.sessionName = "the closed session"
	m.cacheBoundary(domain.Session{Version: domain.SessionVersion, State: []byte(`"old"`)})
	return m
}

// TestSeatSessionZeroSeedEmptiesEverySessionField pins the empty session /clear and /new seat: every
// field the closed session owned is emptied, and the transcript is a fresh launch's — the start-up
// box and nothing of the conversation. Under a live background workflow that has already spent, the
// side panel stays nil: the zero seed seeds no usage section, so the workflow's earlier spend (which
// the closed record counted) cannot open one before the rebase moves it out of the session.
func TestSeatSessionZeroSeedEmptiesEverySessionField(t *testing.T) {
	t.Parallel()

	t.Run("a lived-in session", func(t *testing.T) {
		t.Parallel()
		fresh := newTestModel(t)
		m := spentSessionModel(t)

		m.seatSession(sessionSeed{})

		if got, want := entryKinds(m), entryKinds(fresh); !slices.Equal(got, want) {
			t.Errorf("transcript kinds = %v, want a fresh launch's %v", got, want)
		}
		if m.spentSkills != nil {
			t.Errorf("spentSkills = %v, want none", m.spentSkills)
		}
		if m.ctxUsed != 0 {
			t.Errorf("ctxUsed = %d, want 0", m.ctxUsed)
		}
		if m.usage != (domain.Usage{}) || m.usageBase != (domain.Usage{}) || m.delegateUsage != (domain.Usage{}) {
			t.Errorf("usage = %+v, base = %+v, delegate = %+v, want all zero", m.usage, m.usageBase, m.delegateUsage)
		}
		if m.servedModels != nil {
			t.Errorf("servedModels = %q, want none", m.servedModels)
		}
		if m.sessionCurrency != "" {
			t.Errorf("sessionCurrency = %q, want \"\" (the configured label read live)", m.sessionCurrency)
		}
		if m.panel != nil {
			t.Error("the side panel's folded state survived the seat")
		}
		if m.detached || m.flash != "" {
			t.Errorf("detached = %v, flash = %q, want attached and no flash", m.detached, m.flash)
		}
		if m.autoTitleFired || m.titleTouched || m.pendingTitle.stashed() || m.sessionName != "" {
			t.Errorf("naming = fired %v, touched %v, stash %+v, name %q; want all unset",
				m.autoTitleFired, m.titleTouched, m.pendingTitle, m.sessionName)
		}
		if m.hasBoundary || m.boundary.State != nil {
			t.Errorf("boundary = %+v (has %v), want forgotten", m.boundary, m.hasBoundary)
		}
	})

	t.Run("under a spent live workflow the panel stays nil", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(t)
		m = foldEvents(t, m,
			bgPhase(domain.WorkflowStarted),
			workflowRunUsage(bgChildBase("bg.1"), 1, 1000, 100),
		)
		if m.delegateUsageTotal().Calls <= 0 {
			t.Fatalf("precondition: the live workflow has spent nothing (%+v)", m.delegateUsageTotal())
		}

		m.seatSession(sessionSeed{})

		if m.panel != nil {
			t.Error("the zero seed opened a side panel from the closed session's workflow spend")
		}
		if !m.workflowsRunning() {
			t.Error("the seat dropped the live workflow; it runs on across the boundary")
		}
	})
}

// TestSeatSessionRecordSeedRelightsFromTheRecord pins a record's seat: the binding's first-contact
// lines come back under the box, the stored scrollback is repainted with its resume notices, the
// gauge, the accounting, the answerers and the label are relit from the record, the naming call
// is latched off with the human's titleTouched left standing, and the record's payload is the
// cached boundary. A record with an empty title keeps the name the frame shows.
func TestSeatSessionRecordSeedRelightsFromTheRecord(t *testing.T) {
	t.Parallel()
	const contactLine = "the server reports no context window"

	record := func(t *testing.T, title string) session.Record {
		t.Helper()
		stored := newTestModel(t)
		stored.transcript.addUser("a stored question", nil)
		blob, err := encodeTranscript(&stored.transcript)
		if err != nil {
			t.Fatalf("encodeTranscript: %v", err)
		}
		return session.Record{
			Meta: session.Meta{
				ID: "sess-1", Title: title, CtxUsed: 2048,
				Usage: eurRecordUsage, DelegateUsage: session.Usage(childTotals),
				ServedModels: []string{"stored-answerer"}, Currency: "EUR",
			},
			Transcript: blob,
			Session:    domain.Session{Version: domain.SessionVersion, State: []byte(`"stored"`)},
		}
	}
	seat := func(t *testing.T, rec session.Record) Model {
		t.Helper()
		m := spentSessionModel(t)
		m.hb.firstContactLines = []firstContactLine{{text: contactLine}}
		m.seatSession(recordSeed(rec, true))
		return m
	}

	t.Run("a titled record", func(t *testing.T) {
		t.Parallel()
		rec := record(t, "prior work")
		m := seat(t, rec)

		if m.transcript.entries[0].kind != entryStartup {
			t.Errorf("the first entry is %v, want the start-up box", m.transcript.entries[0].kind)
		}
		for _, want := range []struct {
			kind entryKind
			text string
		}{
			{entryNote, contactLine},
			{entryUser, "a stored question"},
			{entryNote, "resumed: prior work"},
			{entryNote, interruptedNote},
		} {
			if !hasEntry(m, want.kind, want.text) {
				t.Errorf("the seated transcript has no %v %q", want.kind, want.text)
			}
		}
		if hasEntry(m, entryUser, "an old question") {
			t.Error("the closed session's scrollback survived the seat")
		}
		if m.ctxUsed != 2048 {
			t.Errorf("ctxUsed = %d, want the record's 2048", m.ctxUsed)
		}
		if want := domain.Usage(eurRecordUsage); m.usageBase != want || m.usage != want {
			t.Errorf("usage = %+v, base = %+v, want both the record's %+v", m.usage, m.usageBase, want)
		}
		if m.delegateUsage != childTotals {
			t.Errorf("delegateUsage = %+v, want the record's %+v", m.delegateUsage, childTotals)
		}
		if !slices.Equal(m.servedModels, []string{"stored-answerer"}) {
			t.Errorf("servedModels = %q, want the record's", m.servedModels)
		}
		rec.Meta.ServedModels[0] = "mutated"
		if m.servedModels[0] != "stored-answerer" {
			t.Error("servedModels aliases the record's slice")
		}
		if m.sessionCurrency != "EUR" {
			t.Errorf("sessionCurrency = %q, want the record's EUR", m.sessionCurrency)
		}
		if m.panel == nil {
			t.Error("the side panel's usage section was not seeded from the record")
		}
		if m.spentSkills != nil || m.detached || m.flash != "" {
			t.Errorf("spentSkills %v, detached %v, flash %q: want the closed session's gone",
				m.spentSkills, m.detached, m.flash)
		}
		if !m.autoTitleFired || !m.titleTouched || m.pendingTitle.stashed() || m.sessionName != "prior work" {
			t.Errorf("naming = fired %v, touched %v, stash %+v, name %q; want latched, kept, dropped, the record's",
				m.autoTitleFired, m.titleTouched, m.pendingTitle, m.sessionName)
		}
		if !m.hasBoundary || string(m.boundary.State) != `"stored"` {
			t.Errorf("boundary = %+v (has %v), want the record's payload", m.boundary, m.hasBoundary)
		}
	})

	t.Run("an untitled record keeps the name", func(t *testing.T) {
		t.Parallel()
		m := seat(t, record(t, ""))
		if m.sessionName != "the closed session" {
			t.Errorf("sessionName = %q, want the name the frame already shows", m.sessionName)
		}
	})
}

// TestBootResumeAndBrowserRestoreSeatAlike pins the two doors into a stored session to one seat: a
// record boot-resumed (Options.Resumed, resumedSeed) and the same record restored through /sessions
// (sessionLoadedMsg, recordSeed) end with the same transcript, commit times aside, and the same
// seat-owned fields. Two fields differ by door and are left out: the cached engine boundary (a
// restore caches the record's payload, a --resume start hands the view none) and the panel disk
// check's generation (a boot seat opens generation 1, a restore over a launched view generation 2).
func TestBootResumeAndBrowserRestoreSeatAlike(t *testing.T) {
	t.Parallel()
	stored := newTestModel(t)
	stored.transcript.addUser("a stored question", nil)
	blob, err := encodeTranscript(&stored.transcript)
	if err != nil {
		t.Fatalf("encodeTranscript: %v", err)
	}
	meta := session.Meta{
		ID: "sess-1", Title: "prior work", CtxUsed: 2048,
		Usage: eurRecordUsage, DelegateUsage: session.Usage(childTotals),
		ServedModels: []string{"stored-answerer"}, Currency: "EUR",
	}
	opts := testOpts
	opts.Currency = "USD"
	size := tea.WindowSizeMsg{Width: 140, Height: 40}

	boot := opts
	boot.Resumed = &ResumedSession{
		Transcript: blob, Title: meta.Title, CtxUsed: meta.CtxUsed, Usage: meta.Usage,
		DelegateUsage: meta.DelegateUsage, ServedModels: slices.Clone(meta.ServedModels),
		Currency: meta.Currency,
	}
	booted := step(t, newModel(context.Background(), &fakeEngine{}, boot, nil), size)

	restored := step(t, newModel(context.Background(), &fakeEngine{}, opts, nil), size)
	restored = step(t, restored, sessionLoadedMsg{rec: session.Record{
		Meta:       meta,
		Transcript: blob,
		Session:    domain.Session{Version: domain.SessionVersion, State: []byte(`"stored"`)},
	}})

	if !hasEntry(booted, entryUser, "a stored question") || !hasEntry(booted, entryNote, "resumed: prior work") {
		t.Fatalf("the boot resume did not repaint the record: %v", entryKinds(booted))
	}
	if !reflect.DeepEqual(unstamped(booted), unstamped(restored)) {
		t.Errorf("transcripts differ:\nboot     %v\nrestored %v", entryKinds(booted), entryKinds(restored))
	}
	for _, field := range []struct {
		name          string
		boot, restore any
	}{
		{"autoTitleFired", booted.autoTitleFired, restored.autoTitleFired},
		{"titleTouched", booted.titleTouched, restored.titleTouched},
		{"pendingTitle", booted.pendingTitle, restored.pendingTitle},
		{"sessionName", booted.sessionName, restored.sessionName},
		{"usage", booted.usage, restored.usage},
		{"usageBase", booted.usageBase, restored.usageBase},
		{"delegateUsage", booted.delegateUsage, restored.delegateUsage},
		{"servedModels", booted.servedModels, restored.servedModels},
		{"sessionCurrency", booted.sessionCurrency, restored.sessionCurrency},
		{"ctxUsed", booted.ctxUsed, restored.ctxUsed},
		{"panel usage", panelUsageTotals(booted), panelUsageTotals(restored)},
	} {
		if !reflect.DeepEqual(field.boot, field.restore) {
			t.Errorf("%s: boot resume %+v, /sessions restore %+v", field.name, field.boot, field.restore)
		}
	}
	if booted.sessionCurrency != "EUR" || booted.sessionName != "prior work" || booted.panel == nil {
		t.Errorf("sessionCurrency %q, sessionName %q, panel seeded %v: want the record's EUR, its title and a usage section",
			booted.sessionCurrency, booted.sessionName, booted.panel != nil)
	}
}

// TestBootResumeSeatsTheLabelByTheOneRule pins the --resume door to the one currency rule: the
// binary hands the record's own stored label across unresolved (ResumedSession.Currency), and the
// seat weighs it against the configured label (session.Meta.EffectiveCurrency) — a priced record
// keeps its own label, a record with nothing priced reads the configured one.
func TestBootResumeSeatsTheLabelByTheOneRule(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		usage session.Usage
		want  string
	}{
		{"a priced EUR record keeps EUR", eurRecordUsage, "EUR"},
		{"an unpriced EUR record reads the configured USD", session.Usage{Calls: 2, UnpricedCalls: 2}, "USD"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := testOpts
			opts.Currency = "USD"
			opts.Resumed = &ResumedSession{Title: "prior work", Usage: tc.usage, Currency: "EUR"}

			m := newModel(context.Background(), &fakeEngine{}, opts, nil)

			if got := m.currency(); got != tc.want {
				t.Errorf("currency() = %q, want %q", got, tc.want)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The view's binding: whose session the view shows (viewBinding)
// ----------------------------------------------------------------------------

// TestSessionViewBindingFollowsTheSwap pins that the chrome, the Event fold and the git chain read
// the binding of the view in place, with no test of the watch: with no watch active, a swap to a
// view bound to another workspace, model, window and git snapshot moves each fact, and the swap back
// moves it back. The own view's override is empty, so its model and window read the session's own binding
// (m.opts). Each row is one fact the view's binding states, and the last is the queued input the
// view holds beside it: the band's row count follows the view in place too.
func TestSessionViewBindingFollowsTheSwap(t *testing.T) {
	t.Parallel()
	const ownWorkspace, otherWorkspace, otherWorkdir = "/ws/own", "/ws/other", "~/other"
	const otherModel, otherWindow = "model-b", 131072
	const ownBranch, otherBranch = "own-branch", "other-branch"
	opts := testOpts
	opts.Workspace = ownWorkspace
	opts.Model = "model-a" // the own binding, with testOpts' 32768 window
	rows := []struct {
		name       string
		read       func(*testing.T, Model) string
		own, other string
	}{
		{
			name:  "the footer's workdir",
			read:  func(_ *testing.T, m Model) string { return m.footerLeftText().segment(footerSegWorkdir) },
			own:   filepath.FromSlash(ownWorkspace),
			other: otherWorkdir,
		},
		{
			name: "the git status root",
			read: func(_ *testing.T, m Model) string {
				root, _ := m.gitRoot()
				return root
			},
			own:   ownWorkspace,
			other: otherWorkspace,
		},
		{
			name: "the gauge's limit",
			read: func(_ *testing.T, m Model) string {
				fill, _ := m.viewedFill()
				return strconv.Itoa(fill.Limit)
			},
			own:   strconv.Itoa(opts.ContextWindow),
			other: strconv.Itoa(otherWindow),
		},
		{
			// A child's reading on model-b is a different model from the own binding's model-a, so
			// its row names it, and none from a binding that is itself model-b.
			name: "the yardstick of a sub-agent row's model cell",
			read: func(t *testing.T, m Model) string {
				if strings.Contains(subAgentRowOf(foldChildUnder(t, opts, m.binding, otherModel), "scout-one"), otherModel) {
					return "a model-b cell"
				}
				return "no model cell"
			},
			own:   "a model-b cell",
			other: "no model cell",
		},
		{
			name: "the footer's git segment",
			read: func(_ *testing.T, m Model) string {
				segment := m.footerLeftText().segment(footerSegGit)
				for _, branch := range []string{ownBranch, otherBranch} {
					if strings.Contains(segment, branch) {
						return branch
					}
				}
				return segment
			},
			own:   ownBranch,
			other: otherBranch,
		},
		{
			name:  "the band's staged row count",
			read:  func(_ *testing.T, m Model) string { return strconv.Itoa(m.stagedRowCount()) },
			own:   "2",
			other: "0",
		},
	}
	own := newTestModelEng(t, &fakeEngine{}, opts)
	own.binding.git = gitSlot{snap: gitstatus.Snapshot{Branch: ownBranch}, hasSnap: true}
	own.pendingInterjections = []queuedInterjection{{id: 1, raw: "held words"}}
	own.deferredCommands = []parsedInput{{kind: kindCommand, command: "clear"}}
	other := own.sessionView
	other.binding = viewBinding{workspace: otherWorkspace, workdir: otherWorkdir, model: otherModel, window: otherWindow,
		git: gitSlot{snap: gitstatus.Snapshot{Branch: otherBranch}, hasSnap: true}}
	other.pendingInterjections, other.deferredCommands = nil, nil

	swapped := own
	parked := swapped.swapSessionView(other)
	back := swapped
	back.swapSessionView(parked)

	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			if got := row.read(t, own); got != row.own {
				t.Errorf("own view reads %q, want %q", got, row.own)
			}
			if got := row.read(t, swapped); got != row.other {
				t.Errorf("after the swap it reads %q, want the swapped-in view's %q", got, row.other)
			}
			if got := row.read(t, back); got != row.own {
				t.Errorf("after the swap back it reads %q, want %q again", got, row.own)
			}
		})
	}
}

// foldChildUnder folds one delegated child's reading on model into a fresh Model under opts whose
// view carries binding — a fresh one per call, so parallel reads share no transcript or ring.
func foldChildUnder(t *testing.T, opts Options, binding viewBinding, model string) Model {
	t.Helper()
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m.binding = binding
	child := runRef{depth: 1, spawn: "s1", id: "run-s1"}
	for _, e := range append(delegationEvents(child, "scout-one"), childUsageOn(child, model, 9000)) {
		m = m.foldEvent(e)
	}
	return m
}

// TestOwnSessionNeverSetsTheBindingOverride pins that the model and window override is a watch's
// alone: outside a watch, a depth-0 usage line naming a model and a window, and a server switch
// that rebinds the session, leave the override empty — the own binding lives in m.opts — and the
// gauge measures against m.opts.ContextWindow.
func TestOwnSessionNeverSetsTheBindingOverride(t *testing.T) {
	t.Parallel()
	opts := testOpts
	opts.Model = "model-a"
	m := newTestModelEng(t, &fakeEngine{}, opts)

	m = m.foldEvent(domain.UsageEvent{EventBase: domain.EventBase{Turn: 1}, Model: "model-b",
		ContextWindow: 131072, PromptTokens: 2000, TotalTokens: 2000,
		Cumulative: domain.Usage{Calls: 1, PromptTokens: 2000, TotalTokens: 2000}})
	next, _ := m.foldServerSwitch("test-host", ServerSwitchResult{Endpoint: "http://elsewhere:1", HostAlias: "elsewhere", ContextWindow: 65536}, choiceRecord{})
	m = next.(Model)

	if m.binding.model != "" || m.binding.window != 0 {
		t.Errorf("binding override = %q, %d outside a watch; want empty and zero", m.binding.model, m.binding.window)
	}
	fill, _ := m.viewedFill()
	if fill.Limit != m.opts.ContextWindow {
		t.Errorf("gauge limit = %d; want the session's own bound window %d", fill.Limit, m.opts.ContextWindow)
	}
}

// TestSeatSessionLeavesTheBindingAlone pins that a session boundary never writes the view's
// binding: the workspace is fixed at launch, so /clear and a restore keep the one construction
// seated, whatever seed they seat — its git slot included, so the footer's git segment stands. A
// held message beside it survives the seat as well (ADR 0025): the queue is the view's, and no
// boundary writes it.
func TestSeatSessionLeavesTheBindingAlone(t *testing.T) {
	t.Parallel()
	const branch = "bound-branch"
	bound := viewBinding{workspace: "/ws/bound", workdir: "~/bound",
		git: gitSlot{snap: gitstatus.Snapshot{Branch: branch}, hasSnap: true}}
	record := func(t *testing.T) session.Record {
		t.Helper()
		stored := newTestModel(t)
		stored.transcript.addUser("a stored question", nil)
		blob, err := encodeTranscript(&stored.transcript)
		if err != nil {
			t.Fatalf("encodeTranscript: %v", err)
		}
		return session.Record{Meta: session.Meta{ID: "sess-1", Title: "prior work"}, Transcript: blob}
	}
	cases := []struct {
		name string
		seed func(t *testing.T) sessionSeed
	}{
		{"a zero seed", func(*testing.T) sessionSeed { return sessionSeed{} }},
		{"a record seed", func(t *testing.T) sessionSeed { return recordSeed(record(t), false) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := spentSessionModel(t)
			m.binding = bound
			held := []queuedInterjection{{id: 1, raw: "held words"}}
			m.pendingInterjections = held

			m.seatSession(tc.seed(t))

			if !reflect.DeepEqual(m.binding, bound) {
				t.Errorf("binding = %+v after the seat, want %+v left alone", m.binding, bound)
			}
			if !reflect.DeepEqual(m.pendingInterjections, held) {
				t.Errorf("held rows = %+v after the seat, want %+v kept (ADR 0025)", m.pendingInterjections, held)
			}
			if segment := m.footerLeftText().segment(footerSegGit); !strings.Contains(segment, branch) {
				t.Errorf("footer's git segment = %q after the seat, want it still naming %q", segment, branch)
			}
		})
	}
}

// unstamped is the transcript's entries with their commit time cleared: a resume note is stamped
// when it is added, so two seats a moment apart differ in that alone.
func unstamped(m Model) []entry {
	entries := slices.Clone(m.transcript.entries)
	for i := range entries {
		entries[i].at = time.Time{}
	}
	return entries
}

// panelUsageTotals is the side panel's main usage totals, zero when no panel was folded.
func panelUsageTotals(m Model) domain.Usage {
	if m.panel == nil {
		return domain.Usage{}
	}
	return m.panel.Usage(sidepanel.RunKey{}).Totals
}

// entryKinds lists the kinds of the transcript's entries, in order.
func entryKinds(m Model) []entryKind {
	kinds := make([]entryKind, 0, len(m.transcript.entries))
	for _, e := range m.transcript.entries {
		kinds = append(kinds, e.kind)
	}
	return kinds
}
