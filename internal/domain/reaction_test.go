package domain

// White-box tests for the Reaction core's vocabulary and its one gate. They are
// package-internal because the Handler seal is unexported: only a test inside domain can
// prove that the five func types are the whole of it.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// noopPreRequest is a handler that does nothing, used wherever a table row needs a valid
// pre-request handler and the handler's body is beside the point.
var noopPreRequest = PreRequestFunc(func(context.Context, *Request) (Outcome, error) {
	return Outcome{}, nil
})

// TestMomentValuesArePinnedLiterals pins all nineteen Moment spellings. The strings are the ones a
// user writes in configuration and an observer reads off a ReactionFiredEvent, so changing one
// breaks every configuration in the wild — the seams carry the retired hook-point values and the
// notices the reactions.Event values, unchanged.
func TestMomentValuesArePinnedLiterals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		moment Moment
		want   string
	}{
		{MomentPreRequest, "pre-request"},
		{MomentPostResponse, "post-response"},
		{MomentPreToolExec, "pre-tool-exec"},
		{MomentPostToolResult, "post-tool-result"},
		{MomentHistoryRewrite, "history-rewrite"},
		{MomentExchangeFinished, "exchange-finished"},
		{MomentTurnFinished, "turn-finished"},
		{MomentFileChanged, "file-changed"},
		{MomentApprovalRequested, "approval-requested"},
		{MomentApprovalDecided, "approval-decided"},
		{MomentError, "error"},
		{MomentPreRequestFinished, "pre-request-finished"},
		{MomentPostResponseFinished, "post-response-finished"},
		{MomentPreToolExecFinished, "pre-tool-exec-finished"},
		{MomentPostToolResultFinished, "post-tool-result-finished"},
		{MomentHistoryRewriteFinished, "history-rewrite-finished"},
		{MomentSessionStarted, "session-started"},
		{MomentCompactionFinished, "compaction-finished"},
		{MomentQuestionAsked, "question-asked"},
	}

	for _, c := range cases {
		t.Run(c.want, func(t *testing.T) {
			t.Parallel()

			if string(c.moment) != c.want {
				t.Errorf("Moment = %q, want %q", string(c.moment), c.want)
			}
		})
	}
}

// spelledCounts is how the prose docs write a small count — "the sixteen Moments" — indexed by the
// number it spells.
var spelledCounts = []string{
	"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
	"eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen",
	"nineteen", "twenty",
}

// manualMomentCount matches the manual index's count of the Moments: "the sixteen Moments". A
// rewording that drops it fails the test below rather than skipping it.
var manualMomentCount = regexp.MustCompile(`the (\w+) Moments`)

// The manual index counts the Moments in prose, and the vocabulary is the seams plus the notices: a
// Moment added or retired fails here until the manual's number says so — the spellings test above
// pins each value but not how many there are.
func TestManualStatesTheMomentCount(t *testing.T) {
	t.Parallel()

	const manualPath = "../../docs/manual/README.md"

	manual, err := os.ReadFile(manualPath)
	if err != nil {
		t.Fatalf("reading %s: %v", manualPath, err)
	}
	match := manualMomentCount.FindSubmatch(manual)
	if match == nil {
		t.Fatalf("%s no longer counts the Moments as %q", manualPath, manualMomentCount)
	}
	stated := slices.Index(spelledCounts, string(match[1]))
	if stated < 0 {
		t.Fatalf("%s counts the Moments as %q, which is no spelled number", manualPath, match[1])
	}
	if got := len(Seams()) + len(Notices()); stated != got {
		t.Errorf("%s states %s Moments; the vocabulary holds %d seams and %d notices",
			manualPath, match[1], len(Seams()), len(Notices()))
	}
}

// TestSeamsAndNoticesReportTheVocabularyAsACopy checks both listings' contents and order, and
// that a caller mutating a returned slice cannot disturb the vocabulary behind it.
func TestSeamsAndNoticesReportTheVocabularyAsACopy(t *testing.T) {
	t.Parallel()

	wantSeams := []Moment{
		MomentPreRequest,
		MomentPostResponse,
		MomentPreToolExec,
		MomentPostToolResult,
		MomentHistoryRewrite,
	}
	wantNotices := []Moment{
		MomentExchangeFinished,
		MomentTurnFinished,
		MomentFileChanged,
		MomentApprovalRequested,
		MomentApprovalDecided,
		MomentError,
		MomentPreRequestFinished,
		MomentPostResponseFinished,
		MomentPreToolExecFinished,
		MomentPostToolResultFinished,
		MomentHistoryRewriteFinished,
		MomentSessionStarted,
		MomentCompactionFinished,
		MomentQuestionAsked,
	}

	seams := Seams()
	notices := Notices()

	assertMoments(t, "Seams", seams, wantSeams)
	assertMoments(t, "Notices", notices, wantNotices)

	seams[0] = "clobbered"
	notices[0] = "clobbered"

	assertMoments(t, "Seams after a caller mutated its copy", Seams(), wantSeams)
	assertMoments(t, "Notices after a caller mutated its copy", Notices(), wantNotices)
}

// assertMoments fails t when got does not equal want, element for element.
func assertMoments(t *testing.T, what string, got, want []Moment) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

// TestMomentIsSeam separates the in-loop half of the vocabulary from the post-hoc half, per
// const, and refuses a spelling outside it.
func TestMomentIsSeam(t *testing.T) {
	t.Parallel()

	cases := []struct {
		moment Moment
		want   bool
	}{
		{MomentPreRequest, true},
		{MomentPostResponse, true},
		{MomentPreToolExec, true},
		{MomentPostToolResult, true},
		{MomentHistoryRewrite, true},
		{MomentExchangeFinished, false},
		{MomentTurnFinished, false},
		{MomentFileChanged, false},
		{MomentApprovalRequested, false},
		{MomentApprovalDecided, false},
		{MomentError, false},
		{MomentPreRequestFinished, false},
		{MomentPostResponseFinished, false},
		{MomentPreToolExecFinished, false},
		{MomentPostToolResultFinished, false},
		{MomentHistoryRewriteFinished, false},
		{MomentSessionStarted, false},
		{MomentCompactionFinished, false},
		{MomentQuestionAsked, false},
		{Moment("not-a-moment"), false},
		{Moment(""), false},
	}

	for _, c := range cases {
		t.Run(string(c.moment), func(t *testing.T) {
			t.Parallel()

			if got := c.moment.IsSeam(); got != c.want {
				t.Errorf("Moment(%q).IsSeam() = %v, want %v", string(c.moment), got, c.want)
			}
		})
	}
}

// TestMomentIsNotice separates the post-hoc half of the vocabulary from the in-loop half. It is
// deliberately not the negation of IsSeam: a spelling outside the vocabulary is neither, which is
// the case a caller validating a configured Moment has to see.
func TestMomentIsNotice(t *testing.T) {
	t.Parallel()

	for _, m := range Notices() {
		t.Run(string(m), func(t *testing.T) {
			t.Parallel()

			if !m.IsNotice() {
				t.Errorf("Moment(%q).IsNotice() = false, want true", string(m))
			}
		})
	}

	for _, m := range append(Seams(), "not-a-moment", "") {
		t.Run("not a notice: "+string(m), func(t *testing.T) {
			t.Parallel()

			if m.IsNotice() {
				t.Errorf("Moment(%q).IsNotice() = true, want false", string(m))
			}
		})
	}
}

// TestMomentTakesAdvise pins the advise Moments over the whole vocabulary: the tool-result
// trailer's two, the background briefings' two and the request-tail slot's two take advise, and
// every other Moment — history-rewrite, pre-tool-exec, every other notice, and a spelling outside
// the vocabulary — does not.
func TestMomentTakesAdvise(t *testing.T) {
	t.Parallel()

	takes := []Moment{
		MomentPostToolResult,
		MomentFileChanged,
		MomentSessionStarted,
		MomentCompactionFinished,
		MomentPreRequest,
		MomentPostResponse,
	}
	for _, m := range append(append(Seams(), Notices()...), "not-a-moment", "") {
		t.Run(string(m), func(t *testing.T) {
			t.Parallel()

			if got, want := m.TakesAdvise(), slices.Contains(takes, m); got != want {
				t.Errorf("Moment(%q).TakesAdvise() = %v, want %v", string(m), got, want)
			}
		})
	}
}

// TestClosingMapsEverySeamToItsNotice walks the whole vocabulary: each of the five seams answers
// its own `<seam>-finished` notice, that answer is itself a notice and never a seam, and every
// notice — plus a spelling outside the vocabulary — answers the zero Moment.
func TestClosingMapsEverySeamToItsNotice(t *testing.T) {
	t.Parallel()

	wantClosings := map[Moment]Moment{
		MomentPreRequest:     MomentPreRequestFinished,
		MomentPostResponse:   MomentPostResponseFinished,
		MomentPreToolExec:    MomentPreToolExecFinished,
		MomentPostToolResult: MomentPostToolResultFinished,
		MomentHistoryRewrite: MomentHistoryRewriteFinished,
	}

	for _, seam := range Seams() {
		t.Run(string(seam), func(t *testing.T) {
			t.Parallel()

			got := seam.Closing()

			if got != wantClosings[seam] {
				t.Fatalf("Moment(%q).Closing() = %q, want %q", string(seam), string(got), string(wantClosings[seam]))
			}
			if !got.IsNotice() || got.IsSeam() {
				t.Errorf("Moment(%q).Closing() = %q, which is not a notice — a closing reports a pass, it is not one", string(seam), string(got))
			}
		})
	}

	for _, m := range append(Notices(), "not-a-moment", "") {
		t.Run("no closing: "+string(m), func(t *testing.T) {
			t.Parallel()

			if got := m.Closing(); got != "" {
				t.Errorf("Moment(%q).Closing() = %q, want the zero Moment — only a seam closes", string(m), string(got))
			}
		})
	}
}

// TestReactionValidateAppliesTheReactionSurfaceMatrix walks every origin × class cell: the
// engine takes all five classes, the user takes observe, advise and gate, and an origin or class
// outside the vocabulary occupies no cell at all (ADR 0076 D2).
func TestReactionValidateAppliesTheReactionSurfaceMatrix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		origin  Origin
		class   Class
		wantOK  bool
		subtest string
	}{
		{OriginEngine, ClassObserve, true, "engine/observe"},
		{OriginEngine, ClassAdvise, true, "engine/advise"},
		{OriginEngine, ClassGate, true, "engine/gate"},
		{OriginEngine, ClassShapeView, true, "engine/shape-view"},
		{OriginEngine, ClassShapeWork, true, "engine/shape-work"},
		{OriginUser, ClassObserve, true, "user/observe"},
		{OriginUser, ClassAdvise, true, "user/advise"},
		{OriginUser, ClassGate, true, "user/gate"},
		{OriginUser, ClassShapeView, false, "user/shape-view is reserved"},
		{OriginUser, ClassShapeWork, false, "user/shape-work is refused"},
		{Origin("bench"), ClassObserve, false, "an unknown origin has no cell"},
		{OriginEngine, Class("nudge"), false, "an unknown class has no cell"},
	}

	for _, c := range cases {
		t.Run(c.subtest, func(t *testing.T) {
			t.Parallel()

			reaction := Reaction{
				ID:      "probe",
				Origin:  c.origin,
				Class:   c.class,
				On:      []Moment{MomentPreRequest},
				Handler: noopPreRequest,
			}

			err := reaction.Validate()

			switch {
			case c.wantOK && err != nil:
				t.Errorf("Validate() = %v, want nil", err)
			case !c.wantOK && err == nil:
				t.Errorf("Validate() = nil, want an error")
			case !c.wantOK && !errors.Is(err, ErrInvalidReaction):
				t.Errorf("Validate() = %v, want it to wrap ErrInvalidReaction", err)
			}
		})
	}
}

// TestReactionValidateRefusesAMalformedReaction covers the failures that are not about the
// matrix: a reaction nothing can name, one nothing can run, and one whose On list disagrees with
// the seam its handler serves.
func TestReactionValidateRefusesAMalformedReaction(t *testing.T) {
	t.Parallel()

	valid := Reaction{
		ID:      "probe",
		Origin:  OriginEngine,
		Class:   ClassShapeView,
		On:      []Moment{MomentPreRequest},
		Handler: noopPreRequest,
	}

	cases := []struct {
		name   string
		mutate func(*Reaction)
	}{
		{"empty ID", func(r *Reaction) { r.ID = "" }},
		{"empty Origin", func(r *Reaction) { r.Origin = "" }},
		{"empty Class", func(r *Reaction) { r.Class = "" }},
		{"nil Handler", func(r *Reaction) { r.Handler = nil }},
		{"empty On", func(r *Reaction) { r.On = nil }},
		{"duplicated On entry", func(r *Reaction) {
			r.On = []Moment{MomentPreRequest, MomentPreRequest}
		}},
		{"On names a seam the handler does not serve", func(r *Reaction) {
			r.On = []Moment{MomentPostResponse}
		}},
		{"On names a notice Moment", func(r *Reaction) {
			r.On = []Moment{MomentTurnFinished}
		}},
	}

	if err := valid.Validate(); err != nil {
		t.Fatalf("the unmutated reaction must be valid, got %v", err)
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			reaction := valid
			c.mutate(&reaction)

			err := reaction.Validate()

			if err == nil {
				t.Fatalf("Validate() = nil, want an error")
			}
			if !errors.Is(err, ErrInvalidReaction) {
				t.Errorf("Validate() = %v, want it to wrap ErrInvalidReaction", err)
			}
		})
	}
}

// TestReactionValidateAcceptsEverySeamHandler proves the seal is complete and that each of the
// five func types declares the seam its On list must name.
func TestReactionValidateAcceptsEverySeamHandler(t *testing.T) {
	t.Parallel()

	cases := []struct {
		moment  Moment
		handler Handler
	}{
		{MomentPreRequest, noopPreRequest},
		{MomentPostResponse, PostResponseFunc(func(context.Context, *Response) (Outcome, error) {
			return Outcome{}, nil
		})},
		{MomentPreToolExec, PreToolExecFunc(func(context.Context, LoopView, *ToolCallEdit) (Outcome, error) {
			return Outcome{}, nil
		})},
		{MomentPostToolResult, PostToolResultFunc(
			func(context.Context, LoopView, ToolCall, *ToolResultEdit) (Outcome, error) {
				return Outcome{}, nil
			},
		)},
		{MomentHistoryRewrite, HistoryRewriteFunc(func(context.Context, *Conversation) (Outcome, error) {
			return Outcome{}, nil
		})},
	}

	for _, c := range cases {
		t.Run(string(c.moment), func(t *testing.T) {
			t.Parallel()

			reaction := Reaction{
				ID:      "probe",
				Origin:  OriginEngine,
				Class:   ClassShapeView,
				On:      []Moment{c.moment},
				Handler: c.handler,
			}

			if err := reaction.Validate(); err != nil {
				t.Errorf("Validate() = %v, want nil", err)
			}
			if got := c.handler.seam(); got != c.moment {
				t.Errorf("handler seam = %q, want %q", got, c.moment)
			}
		})
	}
}

// TestReactionValidateAdmitsASessionStartedHandlerUnderAdviseOnly pins the session-start advise
// slot's Go handler (SessionStartedFunc): it serves session-started, Validate accepts it there under
// class advise, and refuses it under every other class — observe and shape-view among them — and on
// any other Moment.
func TestReactionValidateAdmitsASessionStartedHandlerUnderAdviseOnly(t *testing.T) {
	t.Parallel()

	handler := SessionStartedFunc(func(context.Context, SessionStart) (Outcome, error) {
		return Outcome{}, nil
	})
	if got := handler.seam(); got != MomentSessionStarted {
		t.Fatalf("handler seam = %q, want %q", got, MomentSessionStarted)
	}
	cases := []struct {
		name    string
		class   Class
		on      Moment
		wantErr string
	}{
		{"advise on session-started", ClassAdvise, MomentSessionStarted, ""},
		{"observe", ClassObserve, MomentSessionStarted,
			`"probe": a session-started handler reacts as class advise, not "observe"`},
		{"shape-view", ClassShapeView, MomentSessionStarted,
			`"probe": a session-started handler reacts as class advise, not "shape-view"`},
		{"advise on another Moment", ClassAdvise, MomentPostToolResult,
			`"probe": Moment "post-tool-result" is not the handler's seam "session-started"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			reaction := Reaction{ID: "probe", Origin: OriginEngine, Class: c.class, On: []Moment{c.on}, Handler: handler}

			err := reaction.Validate()

			if c.wantErr == "" {
				if err != nil {
					t.Errorf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !errors.Is(err, ErrInvalidReaction) || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("Validate() = %v, want ErrInvalidReaction containing %q", err, c.wantErr)
			}
		})
	}
}

// TestReactionValidateAppliesThePerClassRulesToAnAsyncHandler walks the rules the argv and
// webhook handlers brought in. They key on the handler KIND, not the class alone: an argv handler
// serves observe on notices, advise at post-tool-result, file-changed, session-started,
// compaction-finished, pre-request or post-response and gate at pre-tool-exec, while a webhook
// stays observe-only and a Go handler keeps the per-seam rule for every class — which is why the bench's class-observe Go reactions still validate. The refusals
// are pinned by their exact text: they are what a user reads when their `run:` entry names the
// wrong Moment.
func TestReactionValidateAppliesThePerClassRulesToAnAsyncHandler(t *testing.T) {
	t.Parallel()

	argv := ArgvHandler{Argv: []string{"/usr/bin/notify", "--quiet"}}
	webhook := WebhookHandler{
		URL:        "https://example.test/apogee",
		Headers:    map[string]string{"Content-Type": "application/json"},
		HeadersEnv: map[string]string{"Authorization": "APOGEE_WEBHOOK_TOKEN"},
	}
	mcp := MCPHandler{
		Server:     "llm",
		Tool:       "status",
		Args:       map[string]any{"verbose": true},
		PayloadArg: "moment",
	}

	cases := []struct {
		name     string
		reaction Reaction
		wantErr  string
	}{
		{
			name: "an argv handler on a notice validates",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentTurnFinished, MomentPostResponseFinished},
				Handler: argv,
			},
		},
		{
			name: "a webhook handler on a notice validates",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentFileChanged},
				Handler: webhook,
			},
		},
		{
			name: "a Go handler stays on its seam as class observe",
			reaction: Reaction{
				ID:      "probe",
				Origin:  OriginEngine,
				Class:   ClassObserve,
				On:      []Moment{MomentPreRequest},
				Handler: noopPreRequest,
			},
		},
		{
			name: "an argv handler on a seam is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentPreRequest},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "notify": run: reacts to notices; "pre-request" is a seam`,
		},
		{
			name: "a webhook handler on a seam is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentTurnFinished, MomentHistoryRewrite},
				Handler: webhook,
			},
			wantErr: `apogee: invalid reaction "notify": run: reacts to notices; "history-rewrite" is a seam`,
		},
		{
			name: "an argv handler on a spelling outside the vocabulary is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{"turn-done"},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "notify": run: reacts to notices; "turn-done" is not one`,
		},
		{
			name: "an argv handler on session-started validates",
			reaction: Reaction{
				ID:      "greet",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentSessionStarted},
				Handler: argv,
			},
		},
		{
			name: "an argv handler advising at session-started validates",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentSessionStarted},
				Handler: argv,
			},
		},
		{
			name: "a webhook handler advising at session-started validates",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentFileChanged, MomentSessionStarted},
				Handler: webhook,
			},
		},
		{
			name: "an argv handler gating at session-started is refused",
			reaction: Reaction{
				ID:      "warden",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentSessionStarted},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "warden": gate: reacts at pre-tool-exec; "session-started" is not it`,
		},
		{
			name: "an argv handler on compaction-finished validates",
			reaction: Reaction{
				ID:      "folded",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentCompactionFinished},
				Handler: argv,
			},
		},
		{
			name: "an argv handler advising at compaction-finished validates",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentSessionStarted, MomentCompactionFinished},
				Handler: argv,
			},
		},
		{
			name: "a webhook handler advising at compaction-finished validates",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentCompactionFinished},
				Handler: webhook,
			},
		},
		{
			name: "an argv handler gating at compaction-finished is refused",
			reaction: Reaction{
				ID:      "warden",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentCompactionFinished},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "warden": gate: reacts at pre-tool-exec; "compaction-finished" is not it`,
		},
		{
			name: "an argv handler advising at post-tool-result validates",
			reaction: Reaction{
				ID:      "advise",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentPostToolResult, MomentFileChanged},
				Handler: argv,
			},
		},
		{
			name: "an argv handler gating at pre-tool-exec validates",
			reaction: Reaction{
				ID:      "gate",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentPreToolExec},
				Handler: argv,
			},
		},
		{
			name: "an argv handler advising on another notice is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentTurnFinished},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "notify": advise: reacts at post-tool-result, file-changed, session-started, compaction-finished, pre-request or post-response; "turn-finished" is none of them`,
		},
		{
			name: "an argv handler advising at pre-request and post-response validates",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentPostToolResult, MomentPreRequest, MomentPostResponse},
				Handler: argv,
			},
		},
		{
			name: "a webhook handler advising at pre-request and post-response validates",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentPreRequest, MomentPostResponse},
				Handler: webhook,
			},
		},
		{
			name: "an argv handler advising at history-rewrite is refused and pointed to pre-request",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentPreRequest, MomentHistoryRewrite},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "notify": advise: reacts at post-tool-result, file-changed, session-started, compaction-finished, pre-request or post-response; "history-rewrite" is none of them — advise at pre-request to reach the request after a rewrite`,
		},
		{
			name: "an argv handler advising at pre-tool-exec is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentPreToolExec},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "notify": advise: reacts at post-tool-result, file-changed, session-started, compaction-finished, pre-request or post-response; "pre-tool-exec" is none of them`,
		},
		{
			name: "an argv handler gating anywhere else is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentPostToolResult},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "notify": gate: reacts at pre-tool-exec; "post-tool-result" is not it`,
		},
		{
			name: "an argv handler gating on a spelling outside the vocabulary is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{"pre-tool"},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "notify": gate: reacts at pre-tool-exec; "pre-tool" is not it`,
		},
		{
			name: "a webhook handler advising at post-tool-result validates",
			reaction: Reaction{
				ID:      "advise",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentPostToolResult, MomentFileChanged},
				Handler: webhook,
			},
		},
		{
			name: "a webhook handler gating at pre-tool-exec validates",
			reaction: Reaction{
				ID:      "gate",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentPreToolExec},
				Handler: webhook,
			},
		},
		{
			name: "a webhook handler gating anywhere else is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentTurnFinished},
				Handler: webhook,
			},
			wantErr: `apogee: invalid reaction "notify": gate: reacts at pre-tool-exec; "turn-finished" is not it`,
		},
		{
			name: "an engine-origin argv handler under a shape class is refused",
			reaction: Reaction{
				ID:      "shaper",
				Origin:  OriginEngine,
				Class:   ClassShapeView,
				On:      []Moment{MomentPreRequest},
				Handler: argv,
			},
			wantErr: `apogee: invalid reaction "shaper": run: a command or webhook reacts as class observe, advise or gate, not "shape-view"`,
		},
		{
			name: "an engine-origin webhook handler under a shape class is refused",
			reaction: Reaction{
				ID:      "shaper",
				Origin:  OriginEngine,
				Class:   ClassShapeWork,
				On:      []Moment{MomentPreToolExec},
				Handler: webhook,
			},
			wantErr: `apogee: invalid reaction "shaper": run: a command or webhook reacts as class observe, advise or gate, not "shape-work"`,
		},
		{
			name: "an mcp handler on a notice validates",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentTurnFinished},
				Handler: mcp,
			},
		},
		{
			name: "an mcp handler advising at session-started validates",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentSessionStarted},
				Handler: mcp,
			},
		},
		{
			name: "an mcp handler gating at pre-tool-exec validates",
			reaction: Reaction{
				ID:      "gate",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentPreToolExec},
				Handler: mcp,
			},
		},
		{
			name: "an mcp handler advising at pre-request and post-response validates",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentPreRequest, MomentPostResponse},
				Handler: mcp,
			},
		},
		{
			name: "an mcp handler advising at history-rewrite is refused and pointed to pre-request",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentHistoryRewrite},
				Handler: mcp,
			},
			wantErr: `apogee: invalid reaction "primer": advise: reacts at post-tool-result, file-changed, session-started, compaction-finished, pre-request or post-response; "history-rewrite" is none of them — advise at pre-request to reach the request after a rewrite`,
		},
		{
			name: "an mcp handler on a seam is refused",
			reaction: Reaction{
				ID:      "notify",
				Origin:  OriginUser,
				Class:   ClassObserve,
				On:      []Moment{MomentPreToolExec},
				Handler: mcp,
			},
			wantErr: `apogee: invalid reaction "notify": run: reacts to notices; "pre-tool-exec" is a seam`,
		},
		{
			name: "an engine-origin mcp handler under a shape class is refused",
			reaction: Reaction{
				ID:      "shaper",
				Origin:  OriginEngine,
				Class:   ClassShapeView,
				On:      []Moment{MomentPreRequest},
				Handler: mcp,
			},
			wantErr: `apogee: invalid reaction "shaper": run: an mcp tool reacts as class observe, advise or gate, not "shape-view"`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := c.reaction.Validate()

			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() = nil, want %q", c.wantErr)
			}
			if !errors.Is(err, ErrInvalidReaction) {
				t.Errorf("Validate() = %v, want it to wrap ErrInvalidReaction", err)
			}
			if got := err.Error(); got != c.wantErr {
				t.Errorf("Validate() = %q, want %q", got, c.wantErr)
			}
		})
	}
}

// unparseableURL returns a URL net/url cannot parse — the host's bracket is never closed. It is a
// function rather than a constant because staticcheck's SA1007 reads a constant operand of
// url.Parse and reports the very malformation the refusal table is here to exercise.
func unparseableURL() string { return "http://[::1" }

// TestReactionValidateRefusesAnUnrunnableHandler pins the handler-runnability rows of the one
// table — a command with no program, a webhook whose URL is not an absolute http(s) URL with a
// host, a header mapped to no environment variable name, an MCP tool with a blank server or tool or
// a payload argument its static arguments already hold — on the WHOLE sentence each announces,
// key prefix and quoted operand included, so a rewording is a deliberate change here rather than
// something a tail substring would let through. The command sentence names no config key: the same
// ArgvHandler reaches Validate from `run:`, `advise:` and `gate:` alike.
func TestReactionValidateRefusesAnUnrunnableHandler(t *testing.T) {
	t.Parallel()

	// The unparseable URL's refusal quotes net/url's own error text, so the expectation is built
	// from that error rather than copied: a stdlib rewording must not fail this test.
	badURL := unparseableURL()
	_, parseErr := url.Parse(badURL)
	if parseErr == nil {
		t.Fatalf("url.Parse(%q) returned no error, want the one the refusal quotes", badURL)
	}

	observe := func(handler Handler) Reaction {
		return Reaction{
			ID:      "notify",
			Origin:  OriginUser,
			Class:   ClassObserve,
			On:      []Moment{MomentError},
			Handler: handler,
		}
	}
	webhook := func(handler WebhookHandler) Reaction { return observe(handler) }

	cases := []struct {
		name     string
		reaction Reaction
		wantErr  string
	}{
		{
			name:     "empty argv",
			reaction: observe(ArgvHandler{}),
			wantErr:  `apogee: invalid reaction "notify": the command's first element is the program to run and must not be blank`,
		},
		{
			name:     "blank argv[0]",
			reaction: observe(ArgvHandler{Argv: []string{"   ", "done"}}),
			wantErr:  `apogee: invalid reaction "notify": the command's first element is the program to run and must not be blank`,
		},
		{
			name: "blank argv[0] on the sync lane",
			reaction: Reaction{
				ID:      "warden",
				Origin:  OriginUser,
				Class:   ClassGate,
				On:      []Moment{MomentPreToolExec},
				Handler: ArgvHandler{Argv: []string{"  "}},
			},
			wantErr: `apogee: invalid reaction "warden": the command's first element is the program to run and must not be blank`,
		},
		{
			name:     "unparseable webhook url",
			reaction: webhook(WebhookHandler{URL: badURL}),
			wantErr:  fmt.Sprintf(`apogee: invalid reaction "notify": run: url: %q is not a URL: %v`, badURL, parseErr),
		},
		{
			name:     "relative webhook",
			reaction: webhook(WebhookHandler{URL: "example.test/hook"}),
			wantErr:  `apogee: invalid reaction "notify": run: url: "example.test/hook" must be an absolute http:// or https:// URL`,
		},
		{
			name:     "non-http webhook",
			reaction: webhook(WebhookHandler{URL: "ftp://example.test/hook"}),
			wantErr:  `apogee: invalid reaction "notify": run: url: "ftp://example.test/hook" must be an absolute http:// or https:// URL`,
		},
		{
			name:     "hostless webhook",
			reaction: webhook(WebhookHandler{URL: "https:///hook"}),
			wantErr:  `apogee: invalid reaction "notify": run: url: "https:///hook" names no host`,
		},
		{
			name: "blank headers-env value",
			reaction: webhook(WebhookHandler{
				URL:        "https://example.test/hook",
				HeadersEnv: map[string]string{"Authorization": " "},
			}),
			wantErr: `apogee: invalid reaction "notify": headers-env: "Authorization" maps to no environment variable name — ` +
				"the value is the NAME of the variable holding the header, not the header itself",
		},
		{
			name:     "blank mcp server",
			reaction: observe(MCPHandler{Server: "  ", Tool: "status"}),
			wantErr:  `apogee: invalid reaction "notify": run: mcp server is blank`,
		},
		{
			name:     "blank mcp tool",
			reaction: observe(MCPHandler{Server: "llm"}),
			wantErr:  `apogee: invalid reaction "notify": run: mcp tool is blank`,
		},
		{
			name: "blank mcp server on the advise lane names advise:",
			reaction: Reaction{
				ID:      "primer",
				Origin:  OriginUser,
				Class:   ClassAdvise,
				On:      []Moment{MomentSessionStarted},
				Handler: MCPHandler{Tool: "status"},
			},
			wantErr: `apogee: invalid reaction "primer": advise: mcp server is blank`,
		},
		{
			name: "mcp payload-arg colliding with an args key",
			reaction: observe(MCPHandler{
				Server:     "llm",
				Tool:       "status",
				Args:       map[string]any{"moment": "fixed", "verbose": true},
				PayloadArg: "moment",
			}),
			wantErr: `apogee: invalid reaction "notify": run: mcp payload-arg: "moment" names a key args: already holds`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := c.reaction.Validate()

			if err == nil {
				t.Fatalf("Validate() = nil, want %q", c.wantErr)
			}
			if !errors.Is(err, ErrInvalidReaction) {
				t.Errorf("Validate() = %v, want it to wrap ErrInvalidReaction", err)
			}
			if got := err.Error(); got != c.wantErr {
				t.Errorf("Validate() = %q, want %q", got, c.wantErr)
			}
		})
	}
}

// TestValidateHandlerRunnableNamesTheKeyItChecks pins the key a webhook refusal names: a
// domain.Reaction carries no configuration key, so the sentence derives it from the class — `run:`
// for observe, `advise:` for advise, `gate:` for gate — and a user reading the refusal is sent to
// the line they wrote. The observe rows stay byte-identical to the `run: url:` pins above.
func TestValidateHandlerRunnableNamesTheKeyItChecks(t *testing.T) {
	t.Parallel()

	cases := []struct {
		class   Class
		on      Moment
		wantKey string
	}{
		{ClassObserve, MomentError, "run:"},
		{ClassAdvise, MomentPostToolResult, "advise:"},
		{ClassGate, MomentPreToolExec, "gate:"},
	}

	for _, c := range cases {
		t.Run(string(c.class), func(t *testing.T) {
			t.Parallel()

			reaction := Reaction{
				ID:      "hook",
				Origin:  OriginUser,
				Class:   c.class,
				On:      []Moment{c.on},
				Handler: WebhookHandler{URL: "example.test/hook"},
			}

			err := reaction.Validate()

			want := fmt.Sprintf(
				`apogee: invalid reaction "hook": %s url: "example.test/hook" must be an absolute http:// or https:// URL`,
				c.wantKey,
			)
			if err == nil || err.Error() != want {
				t.Errorf("Validate() = %v, want %q", err, want)
			}
		})
	}
}

// TestAsyncHandlersNameNoSeam pins the seal's other half: the three async-lane handlers answer the
// ZERO Moment, which is what makes "the handler's seam" a question Validate must not ask of
// them.
func TestAsyncHandlersNameNoSeam(t *testing.T) {
	t.Parallel()

	if got := (ArgvHandler{Argv: []string{"true"}}).seam(); got != "" {
		t.Errorf("ArgvHandler.seam() = %q, want the zero Moment", got)
	}
	if got := (WebhookHandler{URL: "https://example.test"}).seam(); got != "" {
		t.Errorf("WebhookHandler.seam() = %q, want the zero Moment", got)
	}
	if got := (MCPHandler{Server: "llm", Tool: "status"}).seam(); got != "" {
		t.Errorf("MCPHandler.seam() = %q, want the zero Moment", got)
	}
	if got := noopPreRequest.seam(); got != MomentPreRequest {
		t.Errorf("PreRequestFunc.seam() = %q, want %q", got, MomentPreRequest)
	}
}

// TestGenerationValidateRejectsANonObserveEntry pins the one rule a Generation adds beyond what
// each entry already answers for itself: the observe list is the Runner's lane, so an entry in
// any other class is refused there even though the entry validates on its own.
func TestGenerationValidateRejectsANonObserveEntry(t *testing.T) {
	t.Parallel()

	gen := Generation{
		Floor:  FloorConfig{DisableReadCache: true},
		Bypass: true,
		Observe: []Reaction{{
			ID:      "shaper",
			Origin:  OriginEngine,
			Class:   ClassShapeView,
			On:      []Moment{MomentPreRequest},
			Handler: noopPreRequest,
		}},
	}

	if err := gen.Observe[0].Validate(); err != nil {
		t.Fatalf("the entry must validate on its own, got %v", err)
	}

	err := gen.Validate()

	if err == nil {
		t.Fatalf("Generation.Validate() = nil, want an error")
	}
	if !errors.Is(err, ErrInvalidReaction) {
		t.Errorf("Generation.Validate() = %v, want it to wrap ErrInvalidReaction", err)
	}
	want := `apogee: invalid reaction "shaper": the observe list takes class "observe", not "shape-view"`
	if got := err.Error(); got != want {
		t.Errorf("Generation.Validate() = %q, want %q", got, want)
	}
}

// TestGenerationValidateAcceptsAnObserveListAndRefusesTheRest covers the generation's remaining
// answers: an empty generation is well formed — a Driver with no user entries applies one every
// time — a list of distinct observe entries passes, and a repeated ID is refused, since the ID is
// what a firing is reported under. An entry's OWN rules are not re-run here: they are answered once
// where the entry is built (the config layer's mapping pins those sentences), so a Generation
// carrying one is a caller's mistake, not this check's catch.
func TestGenerationValidateAcceptsAnObserveListAndRefusesTheRest(t *testing.T) {
	t.Parallel()

	entry := func(id string) Reaction {
		return Reaction{
			ID:      id,
			Origin:  OriginUser,
			Class:   ClassObserve,
			On:      []Moment{MomentTurnFinished},
			Handler: ArgvHandler{Argv: []string{"/usr/bin/notify"}},
		}
	}

	cases := []struct {
		name    string
		gen     Generation
		wantErr string
	}{
		{name: "the zero generation", gen: Generation{}},
		{
			name: "every boolean on and no lane",
			gen:  Generation{Floor: FloorConfig{DisableReadCache: true}, Bypass: true, ContextFillNotice: true},
		},
		{
			name: "two distinct observe entries",
			gen:  Generation{Observe: []Reaction{entry("first"), entry("second")}},
		},
		{
			name:    "a repeated ID",
			gen:     Generation{Observe: []Reaction{entry("notify"), entry("notify")}},
			wantErr: `apogee: invalid reaction "notify": listed twice in the observe list`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := c.gen.Validate()

			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Generation.Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Generation.Validate() = nil, want %q", c.wantErr)
			}
			if !errors.Is(err, ErrInvalidReaction) {
				t.Errorf("Generation.Validate() = %v, want it to wrap ErrInvalidReaction", err)
			}
			if got := err.Error(); got != c.wantErr {
				t.Errorf("Generation.Validate() = %q, want %q", got, c.wantErr)
			}
		})
	}
}

// TestGenerationValidateGuardsTheSyncLane pins what the sync lane adds beyond the rules each
// entry already answers for itself: the lane is the user's alone, it takes advise or gate and
// nothing else, and it refuses a repeated ID of its own. The "one id in both lanes" case is the
// one a configured entry actually produces — the SAME id in both lanes, because one entry
// resolves to up to one reaction per class and they all carry the entry's id.
func TestGenerationValidateGuardsTheSyncLane(t *testing.T) {
	t.Parallel()

	argv := ArgvHandler{Argv: []string{"/usr/bin/react"}}
	entry := func(id string, origin Origin, class Class, on Moment) Reaction {
		return Reaction{ID: id, Origin: origin, Class: class, On: []Moment{on}, Handler: argv}
	}
	observe := func(id string) Reaction {
		return entry(id, OriginUser, ClassObserve, MomentTurnFinished)
	}
	advise := func(id string) Reaction {
		return entry(id, OriginUser, ClassAdvise, MomentPostToolResult)
	}
	gate := func(id string) Reaction {
		return entry(id, OriginUser, ClassGate, MomentPreToolExec)
	}

	cases := []struct {
		name    string
		gen     Generation
		wantErr string
	}{
		{
			name: "an advise and a gate entry",
			gen:  Generation{Sync: []Reaction{advise("first"), gate("second")}},
		},
		{
			name: "one id in both lanes",
			gen: Generation{
				Observe: []Reaction{observe("watch")},
				Sync:    []Reaction{advise("watch"), gate("guard")},
			},
		},
		{
			name:    "an observe entry in the sync lane",
			gen:     Generation{Sync: []Reaction{observe("notify")}},
			wantErr: `apogee: invalid reaction "notify": the sync list takes class "advise" or "gate", not "observe"`,
		},
		{
			name:    "an engine-origin entry in the sync lane",
			gen:     Generation{Sync: []Reaction{entry("builtin", OriginEngine, ClassAdvise, MomentPostToolResult)}},
			wantErr: `apogee: invalid reaction "builtin": the sync list takes origin "user", not "engine"`,
		},
		{
			name:    "a repeated ID within the sync lane",
			gen:     Generation{Sync: []Reaction{advise("advice"), advise("advice")}},
			wantErr: `apogee: invalid reaction: the sync list names "advice" twice`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := c.gen.Validate()

			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Generation.Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Generation.Validate() = nil, want %q", c.wantErr)
			}
			if !errors.Is(err, ErrInvalidReaction) {
				t.Errorf("Generation.Validate() = %v, want it to wrap ErrInvalidReaction", err)
			}
			if got := err.Error(); got != c.wantErr {
				t.Errorf("Generation.Validate() = %q, want %q", got, c.wantErr)
			}
		})
	}
}

// TestSplitLanesDividesByClassAndKeepsOrder pins the divider a Driver uses to turn one resolved
// list into a Generation's two lanes: observe on one side, advise and gate on the other, each in
// the order the list carried them, and a class belonging to neither lane dropped.
func TestSplitLanesDividesByClassAndKeepsOrder(t *testing.T) {
	t.Parallel()

	argv := ArgvHandler{Argv: []string{"/usr/bin/react"}}
	entry := func(id string, class Class) Reaction {
		return Reaction{ID: id, Origin: OriginUser, Class: class, Handler: argv}
	}

	list := []Reaction{
		entry("a", ClassObserve),
		entry("b", ClassGate),
		entry("c", ClassAdvise),
		entry("d", ClassObserve),
		entry("e", ClassShapeView),
		entry("f", ClassGate),
	}

	observe, sync := SplitLanes(list)

	ids := func(list []Reaction) []string {
		out := make([]string, 0, len(list))
		for _, r := range list {
			out = append(out, r.ID)
		}
		return out
	}
	if got, want := ids(observe), []string{"a", "d"}; !slices.Equal(got, want) {
		t.Errorf("observe lane = %v, want %v", got, want)
	}
	if got, want := ids(sync), []string{"b", "c", "f"}; !slices.Equal(got, want) {
		t.Errorf("sync lane = %v, want %v", got, want)
	}

	observe, sync = SplitLanes(nil)

	if observe != nil || sync != nil {
		t.Errorf("SplitLanes(nil) = %v, %v, want both nil", observe, sync)
	}
}

// TestLanesOfCarriesBothLanesAndNothingElse pins the seam a host divides its list at: the
// Generation it returns holds the two lanes SplitLanes divides, and leaves Floor, Bypass and the
// notice switch at their zero for the caller to fill.
func TestLanesOfCarriesBothLanesAndNothingElse(t *testing.T) {
	t.Parallel()

	argv := ArgvHandler{Argv: []string{"/usr/bin/react"}}
	observe := Reaction{ID: "notify", Origin: OriginUser, Class: ClassObserve, Handler: argv}
	gate := Reaction{ID: "warden", Origin: OriginUser, Class: ClassGate, Handler: argv}

	got := LanesOf([]Reaction{gate, observe})

	if len(got.Observe) != 1 || got.Observe[0].ID != "notify" {
		t.Errorf("LanesOf(...).Observe = %+v, want the one observe entry", got.Observe)
	}
	if len(got.Sync) != 1 || got.Sync[0].ID != "warden" {
		t.Errorf("LanesOf(...).Sync = %+v, want the one gate entry", got.Sync)
	}
	if got.Floor != (FloorConfig{}) || got.Bypass || got.ContextFillNotice {
		t.Errorf("LanesOf(...) = %+v, want Floor, Bypass and the notice switch at their zero", got)
	}
}

// TestGenerationShipOffKeyAccessorsResolveBypass pins the one read of each ship-off key that
// acts on its own (TestGenerationReasoningOffUntilExchangeEndTakesBothKeys has the sixth): the key
// on reads on, the key on under Bypass reads off — none of them is a classed Reaction the
// dispatcher's Bypass gate would skip, so the accessor is what takes it away — and the key off
// reads off whatever Bypass says.
func TestGenerationShipOffKeyAccessorsResolveBypass(t *testing.T) {
	t.Parallel()

	keys := []struct {
		name string
		set  func(*Generation)
		read func(Generation) bool
	}{
		{
			name: "stable-system-message",
			set:  func(g *Generation) { g.StableSystemMessage = true },
			read: Generation.StableSystemMessageOn,
		},
		{
			name: "git-tools-need-repo",
			set:  func(g *Generation) { g.GitToolsNeedRepo = true },
			read: Generation.GitToolsNeedRepoOn,
		},
		{
			name: "empty-retry-ladder",
			set:  func(g *Generation) { g.EmptyRetryLadder = true },
			read: Generation.EmptyRetryLadderOn,
		},
		{
			name: "first-write-nudge",
			set:  func(g *Generation) { g.FirstWriteNudge = true },
			read: Generation.FirstWriteNudgeOn,
		},
		{
			name: "reasoning-off-after-stall",
			set:  func(g *Generation) { g.ReasoningOffAfterStall = true },
			read: Generation.ReasoningOffAfterStallOn,
		},
	}
	for _, key := range keys {
		t.Run(key.name, func(t *testing.T) {
			t.Parallel()
			tests := []struct {
				name   string
				keyOn  bool
				bypass bool
				want   bool
			}{
				{name: "key on", keyOn: true, want: true},
				{name: "key on under Bypass", keyOn: true, bypass: true, want: false},
				{name: "key off", want: false},
				{name: "key off under Bypass", bypass: true, want: false},
			}
			for _, tt := range tests {
				gen := Generation{Bypass: tt.bypass}
				if tt.keyOn {
					key.set(&gen)
				}
				if got := key.read(gen); got != tt.want {
					t.Errorf("%s: accessor = %v, want %v", tt.name, got, tt.want)
				}
			}
		})
	}
}

// TestGenerationReasoningOffUntilExchangeEndTakesBothKeys pins the one ship-off key that acts only
// beside another: it reads on with `reasoning-off-after-stall` on too and Bypass off, and off in
// every other case.
func TestGenerationReasoningOffUntilExchangeEndTakesBothKeys(t *testing.T) {
	t.Parallel()

	for _, afterStall := range []bool{false, true} {
		for _, untilEnd := range []bool{false, true} {
			for _, bypass := range []bool{false, true} {
				gen := Generation{
					Bypass:                       bypass,
					ReasoningOffAfterStall:       afterStall,
					ReasoningOffUntilExchangeEnd: untilEnd,
				}
				want := afterStall && untilEnd && !bypass
				if got := gen.ReasoningOffUntilExchangeEndOn(); got != want {
					t.Errorf("after-stall %v, until-end %v, Bypass %v: accessor = %v, want %v",
						afterStall, untilEnd, bypass, got, want)
				}
			}
		}
	}
}

// TestSeamPayloadRevisionsForwardToTheWorkingValue pins the two paired payloads: the dispatcher
// brackets a firing on the payload's Revision(), so each pair must report the revision of the
// working value it wraps rather than one of its own.
func TestSeamPayloadRevisionsForwardToTheWorkingValue(t *testing.T) {
	t.Parallel()

	t.Run("ToolResultMoment forwards to the edit", func(t *testing.T) {
		t.Parallel()

		edit := NewToolResultEdit(&ToolResult{CallID: "c1", Content: "raw"})
		payload := ToolResultMoment{Call: ToolCall{ID: "c1", Tool: "read_file"}, Edit: edit}

		before := payload.Revision()
		edit.SetContent("reshaped")

		if before != edit.Revision()-1 {
			t.Fatalf("payload revision %d did not track the edit's %d", before, edit.Revision())
		}
		if got := payload.Revision(); got != edit.Revision() {
			t.Errorf("ToolResultMoment.Revision() = %d, want the edit's %d", got, edit.Revision())
		}
	})

	t.Run("PostResponseMoment forwards to the response", func(t *testing.T) {
		t.Parallel()

		resp := NewResponse("answer", "", nil, FinishStop, nil)
		payload := PostResponseMoment{Resp: resp, Retryable: true}

		before := payload.Revision()
		resp.SetText("reshaped")

		if before != resp.Revision()-1 {
			t.Fatalf("payload revision %d did not track the response's %d", before, resp.Revision())
		}
		if got := payload.Revision(); got != resp.Revision() {
			t.Errorf("PostResponseMoment.Revision() = %d, want the response's %d", got, resp.Revision())
		}
	})
}
