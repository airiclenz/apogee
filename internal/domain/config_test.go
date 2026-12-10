package domain_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// TestModeLadder proves the ladder the pickers OFFER is the one Shift+Tab cycles: the four rungs in
// cycle order, and a COPY — a caller that reorders or truncates what it was handed cannot move
// NextMode, which is what keeps one list from quietly becoming two.
func TestModeLadder(t *testing.T) {
	want := []domain.Mode{domain.ModePlan, domain.ModeAskBefore, domain.ModeAllowEdits, domain.ModeAuto}
	got := domain.ModeLadder()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ModeLadder() = %v, want the cycle order %v", got, want)
	}

	got[0] = domain.ModeAuto
	if again := domain.ModeLadder(); !reflect.DeepEqual(again, want) {
		t.Errorf("after mutating the result, ModeLadder() = %v, want the untouched %v", again, want)
	}
	if next := domain.NextMode(domain.ModePlan); next != domain.ModeAskBefore {
		t.Errorf("after mutating the result, NextMode(plan) = %q, want %q", next, domain.ModeAskBefore)
	}
}

// TestNextMode walks the autonomy privilege ladder: each rung advances to the next, Auto wraps
// back to Plan, and an unknown/empty mode starts the cycle at Plan (never stuck off-ladder).
func TestNextMode(t *testing.T) {
	cases := []struct {
		cur  domain.Mode
		want domain.Mode
	}{
		{domain.ModePlan, domain.ModeAskBefore},
		{domain.ModeAskBefore, domain.ModeAllowEdits},
		{domain.ModeAllowEdits, domain.ModeAuto},
		{domain.ModeAuto, domain.ModePlan}, // wrap-around
		{domain.Mode(""), domain.ModePlan},
		{domain.Mode("bogus"), domain.ModePlan},
	}
	for _, tc := range cases {
		if got := domain.NextMode(tc.cur); got != tc.want {
			t.Errorf("NextMode(%q) = %q, want %q", tc.cur, got, tc.want)
		}
	}

	// Four advances from any rung return to it — a closed 4-cycle.
	m := domain.ModePlan
	for i := 0; i < 4; i++ {
		m = domain.NextMode(m)
	}
	if m != domain.ModePlan {
		t.Errorf("four NextMode steps from Plan landed on %q, want a full wrap back to Plan", m)
	}
}

// TestTighterMode proves the sub-agent tighten-only helper (ADR 0013): the more restrictive of
// two modes (lower on the Plan < Ask-Before < Allow-Edits < Auto ladder) wins, the result is
// symmetric, tightening below the spawn mode takes effect while loosening above it never does,
// and an off-ladder mode ranks with Ask-Before so a stray value can neither loosen nor
// over-tighten the result.
func TestTighterMode(t *testing.T) {
	cases := []struct {
		a, b, want domain.Mode
	}{
		{domain.ModeAuto, domain.ModePlan, domain.ModePlan}, // parent tightens Auto→Plan below the child
		{domain.ModePlan, domain.ModeAuto, domain.ModePlan}, // symmetric: order does not matter
		{domain.ModeAllowEdits, domain.ModeAskBefore, domain.ModeAskBefore},
		{domain.ModeAuto, domain.ModeAllowEdits, domain.ModeAllowEdits},
		{domain.ModePlan, domain.ModePlan, domain.ModePlan},       // equal ⇒ itself
		{domain.ModeAuto, domain.ModeAuto, domain.ModeAuto},       // a parent loosening back to Auto stays Auto only when the child is Auto too
		{domain.Mode(""), domain.ModeAuto, domain.Mode("")},       // off-ladder ranks as Ask-Before ⇒ tighter than Auto
		{domain.ModePlan, domain.Mode("bogus"), domain.ModePlan},  // Plan is tighter than an off-ladder (Ask-Before-ranked) mode
		{domain.ModeAllowEdits, domain.Mode(""), domain.Mode("")}, // off-ladder (Ask-Before rank) is tighter than Allow-Edits
	}
	for _, tc := range cases {
		if got := domain.TighterMode(tc.a, tc.b); got != tc.want {
			t.Errorf("TighterMode(%q, %q) = %q, want %q", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestThinkingEffortValid pins the effort vocabulary the config loader gates on (ADR 0050, widened
// by ADR 0060): every level of the seven-name union passes — plus "none", the spelling the
// OpenRouter dialect gives the "off" rung — the ZERO value passes because absence is a legitimate
// configuration (the one that emits nothing and leaves the model's own template default alone), and
// everything else is refused, including a near-miss typo and a case variant (the wire mapping is
// verbatim, so "High" is not "high").
func TestThinkingEffortValid(t *testing.T) {
	cases := []struct {
		effort domain.ThinkingEffort
		want   bool
	}{
		{domain.EffortOff, true},
		{domain.EffortNone, true},
		{domain.EffortMinimal, true},
		{domain.EffortLow, true},
		{domain.EffortMedium, true},
		{domain.EffortHigh, true},
		{domain.EffortXHigh, true},
		{domain.EffortMax, true},
		{domain.ThinkingEffort(""), true}, // unset: the send-nothing anchor, not a defect
		{domain.ThinkingEffort("hihg"), false},
		{domain.ThinkingEffort("High"), false},
		{domain.ThinkingEffort("xhi"), false},
		{domain.ThinkingEffort("maximum"), false},
	}
	for _, tc := range cases {
		if got := tc.effort.Valid(); got != tc.want {
			t.Errorf("ThinkingEffort(%q).Valid() = %v, want %v", string(tc.effort), got, tc.want)
		}
	}

	// The constants spell exactly what goes on the wire — a rename that changed a level's text
	// would change the bytes the template sees without any test noticing.
	for _, tc := range []struct {
		effort domain.ThinkingEffort
		want   string
	}{
		{domain.EffortOff, "off"},
		{domain.EffortNone, "none"},
		{domain.EffortMinimal, "minimal"},
		{domain.EffortLow, "low"},
		{domain.EffortMedium, "medium"},
		{domain.EffortHigh, "high"},
		{domain.EffortXHigh, "xhigh"},
		{domain.EffortMax, "max"},
	} {
		if string(tc.effort) != tc.want {
			t.Errorf("effort constant = %q, want %q", string(tc.effort), tc.want)
		}
	}
}

// TestModelProfileZeroValueCarriesNoRosterDeltas pins the anchor the third axis must not move: a
// zero ModelProfile is still native tool calls with no inline thinking, and now also no roster
// deltas — so a host that configures no profile builds exactly the default menu, byte-identical
// to the set it built before the axis existed.
func TestModelProfileZeroValueCarriesNoRosterDeltas(t *testing.T) {
	t.Parallel()

	var profile domain.ModelProfile

	if profile.ToolCallFormat != "" || profile.Thinking.Style != "" {
		t.Errorf("zero ModelProfile = %+v, want the native/no-thinking anchor", profile)
	}
	if len(profile.Tools.Disabled) != 0 || len(profile.Tools.Enabled) != 0 {
		t.Errorf("zero ModelProfile.Tools = %+v, want no deltas in either direction", profile.Tools)
	}
}

// TestToolRosterDeltaSpellsBothDirectionsIndependently covers the axis itself: the two lists are
// separate words about separate tools — one subtracts, the other lifts — so neither direction can
// be read as the other. A delta with only one list spoken leaves the other silent, which is what
// lets a profile say "just this one extra tool" without restating the whole roster.
func TestToolRosterDeltaSpellsBothDirectionsIndependently(t *testing.T) {
	t.Parallel()

	delta := domain.ToolRosterDelta{Disabled: []string{"terminal"}, Enabled: []string{"web_search"}}

	if len(delta.Disabled) != 1 || delta.Disabled[0] != "terminal" {
		t.Errorf("ToolRosterDelta.Disabled = %v, want [terminal]", delta.Disabled)
	}
	if len(delta.Enabled) != 1 || delta.Enabled[0] != "web_search" {
		t.Errorf("ToolRosterDelta.Enabled = %v, want [web_search]", delta.Enabled)
	}

	subtractOnly := domain.ToolRosterDelta{Disabled: []string{"python_exec"}}

	if len(subtractOnly.Enabled) != 0 {
		t.Errorf("a disabled-only delta lifted %v, want nothing", subtractOnly.Enabled)
	}
}

// TestConfigCarriesBothGlobalRosterLists pins the global rung of the roster ladder on the
// construction surface: both directions are spelled on Config, they are independent lists, and a
// zero Config asks for neither — the default every embedder gets without saying anything.
func TestConfigCarriesBothGlobalRosterLists(t *testing.T) {
	t.Parallel()

	var zero domain.Config

	if len(zero.DisabledTools) != 0 || len(zero.EnabledTools) != 0 {
		t.Errorf("zero Config roster lists = %v / %v, want both empty",
			zero.DisabledTools, zero.EnabledTools)
	}

	cfg := domain.Config{
		DisabledTools: []string{"view_diff"},
		EnabledTools:  []string{"web_search"},
	}

	if len(cfg.DisabledTools) != 1 || cfg.DisabledTools[0] != "view_diff" {
		t.Errorf("Config.DisabledTools = %v, want [view_diff]", cfg.DisabledTools)
	}
	if len(cfg.EnabledTools) != 1 || cfg.EnabledTools[0] != "web_search" {
		t.Errorf("Config.EnabledTools = %v, want [web_search]", cfg.EnabledTools)
	}
}

// TestFloorConfigZeroValueKeepsEveryGuardOn pins the polarity the whole Floor rests on: every
// field is a Disable… bool, so a zero FloorConfig — the one an embedder gets from a bare Config,
// and the one a config.yaml that names none of the seven keys produces — leaves all seven guards ON.
// A field spelled the other way round (an Enable…, or a guard whose off state is the zero value)
// would silently drop the floor for every caller that never mentioned it, which is exactly the
// regression ADR 0070's empty-list semantics survive by not having.
func TestFloorConfigZeroValueKeepsEveryGuardOn(t *testing.T) {
	t.Parallel()

	var zero domain.Config

	value := reflect.ValueOf(zero.Floor)
	if value.NumField() == 0 {
		t.Fatal("FloorConfig carries no fields — the seven guards have no opt-out")
	}
	for i := range value.NumField() {
		field := value.Type().Field(i)
		if !strings.HasPrefix(field.Name, "Disable") {
			t.Errorf("FloorConfig.%s is not spelled Disable… — the zero value must mean ON",
				field.Name)
			continue
		}
		if field.Type.Kind() != reflect.Bool {
			t.Errorf("FloorConfig.%s is %s, want bool", field.Name, field.Type)
			continue
		}
		if value.Field(i).Bool() {
			t.Errorf("zero FloorConfig.%s = true — the guard is off before anyone asked",
				field.Name)
		}
	}

	// Opting one guard out leaves the other five alone: the fields are independent words.
	one := domain.Config{Floor: domain.FloorConfig{DisableReadCache: true}}

	if !one.Floor.DisableReadCache {
		t.Error("Config.Floor.DisableReadCache = false, want true")
	}
	if one.Floor.DisableToolResultCap || one.Floor.DisableToolUseEnforcer ||
		one.Floor.DisableEmptyResponseRecovery || one.Floor.DisableToolCallRepair ||
		one.Floor.DisableToolLoopBreaker {
		t.Errorf("opting out the read cache moved another guard: %+v", one.Floor)
	}
}

// TestWorkflowConfigZeroValueResolvesToTheDocumentedDefaults pins the nil rule the three workflow
// fields share: a bare Config — an embedder's, every test's — runs a workflow with one retry, two
// continuations and the wake on, the defaults the host's keys document, while a stated 0 or false is
// the human's value rather than "unset" and a negative count reads as no second chance at all.
func TestWorkflowConfigZeroValueResolvesToTheDocumentedDefaults(t *testing.T) {
	t.Parallel()

	var zero domain.Config
	if got := zero.Workflow.ResolvedRetries(); got != 1 {
		t.Errorf("zero WorkflowConfig retries = %d, want 1", got)
	}
	if got := zero.Workflow.ResolvedContinuations(); got != 2 {
		t.Errorf("zero WorkflowConfig continuations = %d, want 2", got)
	}
	if !zero.Workflow.ResolvedWake() {
		t.Error("zero WorkflowConfig wake = off, want on")
	}

	none, off, negative := 0, false, -3
	stated := domain.WorkflowConfig{Retries: &none, Continuations: &none, Wake: &off}
	if got := stated.ResolvedRetries(); got != 0 {
		t.Errorf("a stated 0 retries resolved to %d, want 0", got)
	}
	if got := stated.ResolvedContinuations(); got != 0 {
		t.Errorf("a stated 0 continuations resolved to %d, want 0", got)
	}
	if stated.ResolvedWake() {
		t.Error("a stated wake off resolved to on")
	}

	below := domain.WorkflowConfig{Retries: &negative, Continuations: &negative}
	if got := below.ResolvedRetries(); got != 0 {
		t.Errorf("a negative retry count resolved to %d, want 0", got)
	}
	if got := below.ResolvedContinuations(); got != 0 {
		t.Errorf("a negative continuation count resolved to %d, want 0", got)
	}
}

// TestResolvedSkillBlock pins the one skill block both doors onto the catalog hand the model —
// the loop for an attached "/id", load_skill for a query: the `<skill: name>` opener alone on the
// first line (the TUI reads the display name back out of it), the files: sentence only when the
// skill has a Dir, every {{SKILL_DIR}} expanded to that Dir and left literal without one, and the
// `</skill>` closer followed by exactly one newline. The body is the caller's: a clamped copy
// renders in place of the skill's own, and a body Expand already touched passes through unchanged.
func TestResolvedSkillBlock(t *testing.T) {
	t.Parallel()

	const filesLine = "files: /lib/debugging — this skill's bundled files; read one (read_file, " +
		"list_dir, grep or find_files) or copy one out (copy_file) only when these " +
		"instructions call for it — use these tools, never terminal commands, to " +
		"touch this folder\n"

	cases := []struct {
		name  string
		skill domain.ResolvedSkill
		body  string
		want  string
	}{
		{
			name:  "no Dir: no files line, token stays literal",
			skill: domain.ResolvedSkill{ID: "debugging", DisplayName: "Debugging"},
			body:  "Read {{SKILL_DIR}}/refs/a.md first.",
			want:  "<skill: Debugging>\nRead {{SKILL_DIR}}/refs/a.md first.\n</skill>\n",
		},
		{
			name:  "Dir: files line and every token expanded",
			skill: domain.ResolvedSkill{ID: "debugging", DisplayName: "Debugging", Dir: "/lib/debugging"},
			body:  "Read {{SKILL_DIR}}/refs/a.md, then {{SKILL_DIR}}/refs/b.md.",
			want: "<skill: Debugging>\n" + filesLine +
				"Read /lib/debugging/refs/a.md, then /lib/debugging/refs/b.md.\n</skill>\n",
		},
		{
			name:  "the body is the caller's, not the skill's",
			skill: domain.ResolvedSkill{ID: "debugging", DisplayName: "Debugging", Body: "the whole body"},
			body:  "a clamped copy",
			want:  "<skill: Debugging>\na clamped copy\n</skill>\n",
		},
		{
			name:  "an already-expanded body passes through unchanged",
			skill: domain.ResolvedSkill{ID: "debugging", DisplayName: "Debugging", Dir: "/lib/debugging"},
			body:  "Read /lib/debugging/refs/a.md first.",
			want:  "<skill: Debugging>\n" + filesLine + "Read /lib/debugging/refs/a.md first.\n</skill>\n",
		},
		{
			name:  "empty body still closes",
			skill: domain.ResolvedSkill{ID: "empty", DisplayName: "Empty"},
			body:  "",
			want:  "<skill: Empty>\n\n</skill>\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.skill.Block(tc.body); got != tc.want {
				t.Errorf("Block(%q) =\n%q\nwant\n%q", tc.body, got, tc.want)
			}
		})
	}

	// Expand on its own follows the same Dir rule, so the loop can bound a body against the text
	// the model actually reads before it hands Block the clamped copy.
	withDir := domain.ResolvedSkill{Dir: "/lib/x"}
	if got := withDir.Expand("{{SKILL_DIR}}/f"); got != "/lib/x/f" {
		t.Errorf("Expand with Dir = %q, want %q", got, "/lib/x/f")
	}
	var noDir domain.ResolvedSkill
	if got := noDir.Expand("{{SKILL_DIR}}/f"); got != "{{SKILL_DIR}}/f" {
		t.Errorf("Expand without Dir = %q, want the token left literal", got)
	}
}

// TestRecipeLaunchLine proves the one renderer of a recipe's launch line: "/<id>" alone when the
// text holds nothing but whitespace, else "/<id> " and the text trimmed.
func TestRecipeLaunchLine(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		name   string
		launch domain.RecipeLaunch
		want   string
	}{
		{name: "without inputs", launch: domain.RecipeLaunch{SkillID: "audit"}, want: "/audit"},
		{name: "whitespace-only inputs", launch: domain.RecipeLaunch{SkillID: "audit", Text: " \t\n"}, want: "/audit"},
		{name: "with inputs", launch: domain.RecipeLaunch{SkillID: "audit", Text: "internal/ depth=2"}, want: "/audit internal/ depth=2"},
		{name: "inputs trimmed", launch: domain.RecipeLaunch{SkillID: "audit", Text: "  internal/ depth=2\n"}, want: "/audit internal/ depth=2"},
		{name: "background does not change the line", launch: domain.RecipeLaunch{SkillID: "audit", Text: "x", Background: true}, want: "/audit x"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			if got := testCase.launch.Line(); got != testCase.want {
				t.Errorf("Line() = %q, want %q", got, testCase.want)
			}
		})
	}
}

// TestEscalationOfferedReadsWhatTheAgentRecorded proves the escalation context pair: a ctx no Agent
// stamped reads false, the stamped answer reads back, and a later stamp overrides an earlier one —
// a child's answer is its own, never its parent's.
func TestEscalationOfferedReadsWhatTheAgentRecorded(t *testing.T) {
	t.Parallel()
	bare := context.Background()
	if domain.EscalationOffered(bare) {
		t.Error("EscalationOffered on a ctx no Agent stamped = true, want false")
	}
	offered := domain.WithEscalationOffered(bare, true)
	if !domain.EscalationOffered(offered) {
		t.Error("EscalationOffered after WithEscalationOffered(true) = false, want true")
	}
	if domain.EscalationOffered(domain.WithEscalationOffered(offered, false)) {
		t.Error("EscalationOffered after a child's WithEscalationOffered(false) = true, want the child's false")
	}
	if domain.FanOutOffered(offered) {
		t.Error("FanOutOffered read the escalation stamp; the two keys must stay apart")
	}
}
