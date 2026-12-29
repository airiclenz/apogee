package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/mcp"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/profiles"
	"gopkg.in/yaml.v3"
)

func strptr(s string) *string                              { return &s }
func boolptr(b bool) *bool                                 { return &b }
func stableSystemPtr(s stableSystemText) *stableSystemText { return &s }
func countptr(n int) *WholeCount                           { w := WholeCount(n); return &w }

// wantUIDefault is the resolved `ui:` block a config that configures none must produce: the
// default spinner style with its colour loop on, the transcript's scroll bar shown, the stall
// guard waiting 120 seconds of engine silence out, the skill-suggestion band painting, the task-list cards open, and a Tools umbrella
// folding past five type rows with large umbrellas starting folded, all drawn in the unicode glyph set, with the
// terminal bell rung when apogee waits on the human, the footer's periodic git fetch on, the footer laid out on two rows, and the side panel
// drawn 44 columns wide on a wide window with every section in auto. It is spelled out rather than taken from
// domain.DefaultUIPrefs, so a change to any shipped default shows up here as a failure instead of
// silently agreeing with itself.
var wantUIDefault = domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true,
	ColorScheme: "dark", StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
	FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault}

// wantFooterRowsDefault is the `ui.footer.rows` a config that names none resolves to — the upstream
// row, the mode marker at its right edge, above the workspace row — spelled out for wantUIDefault's
// reason.
const wantFooterRowsDefault domain.FooterRows = "[[host, model, effort, mode], [workdir, git, spend]]"

// wantSidePanelSectionsDefault is the `ui.side-panel.sections` a config that names none resolves to
// — every section in auto, in the documented order — spelled out for wantUIDefault's reason.
const wantSidePanelSectionsDefault domain.SidePanelSections = "[sub-agents: auto, tasks: auto, changed-files: auto, usage: auto, mcp: auto]"

// testHostID is the machine identity injected into resolution so the Host acknowledgement
// ladder is pinned off whatever host the tests happen to run on.
const testHostID = "testbox-a1b2c3"

// unidentifiedTestHostID is what platform.HostID() composes on a host that can supply
// neither a hostname nor a machine id: the one value that is identical on every such
// machine, and therefore the one an acknowledgement must never match. It is spelled out
// rather than computed, so a change to the composition shows up here as a failure.
const unidentifiedTestHostID = "unknown-e3b0c4"

// The precedence rule itself: a flag beats an env var beats the file beats the default, resolved
// per field (phase-2 detail plan §4 P2.5). The sources are the real ones — a parsed fileConfig, a
// getenv, an explicitly-changed flag — because there is no carrier between them and the Options
// they resolve onto any more: what the passes write IS the answer.
//
// Each case names only the fields its sources MOVE off the defaults; the defaults themselves are
// wantDefaults', spelled out once. The keys with no environment variable and no flag are file-only
// by construction rather than by convention — their rows carry no accessor for either source, so
// there is no path to close and nothing here can hand them one; that fence is asserted over the
// whole schema by TestMultiSourceKeysReadTheRegistry below.
func TestResolvePrecedence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		file    fileConfig
		env     map[string]string
		flags   Options
		changed []string
		want    func(*Options)
	}{
		{
			name: "nothing stated → the defaults",
		},
		{
			name: "the file fills the keys it states",
			file: fileConfig{Server: "file-box", Mode: "plan", Bypass: boolptr(true)},
			want: func(o *Options) { o.StartupServer = "file-box"; o.Mode = "plan"; o.Bypass = true },
		},
		{
			name: "env beats file, file fills the rest",
			file: fileConfig{Server: "file-box", Mode: "plan"},
			env:  map[string]string{EnvServer: "env-box"},
			want: func(o *Options) { o.StartupServer = "env-box"; o.Mode = "plan" },
		},
		{
			name:    "flag beats env beats file, per field",
			file:    fileConfig{Server: "file-box", Mode: "plan"},
			env:     map[string]string{EnvServer: "env-box", EnvMode: "auto"},
			flags:   Options{StartupServer: "flag-box"},
			changed: []string{"server"},
			want:    func(o *Options) { o.StartupServer = "flag-box"; o.Mode = "auto" },
		},
		{
			// The flag's own zero value is not a setting: only an explicitly-changed flag is read, which
			// is what keeps an unset `--bypass` from shadowing the file below it.
			name:  "an unchanged flag does not shadow the file",
			file:  fileConfig{Bypass: boolptr(true)},
			flags: Options{Bypass: false},
			want:  func(o *Options) { o.Bypass = true },
		},
		{
			name:    "an explicit false in a higher source overrides a true below it",
			file:    fileConfig{Bypass: boolptr(true)},
			flags:   Options{Bypass: false},
			changed: []string{"bypass"},
			want:    func(o *Options) { o.Bypass = false },
		},
		{
			// The servers list is file-only: it describes machines, not this invocation, so neither the
			// environment nor a flag can name one (only `server:` — which of them to start on — has
			// sources above the file).
			name: "servers is file-only",
			file: fileConfig{Servers: []ServerEntry{{Name: "box", Endpoint: "http://box:1111"}}},
			want: func(o *Options) { o.Servers = []ServerEntry{{Name: "box", Endpoint: "http://box:1111"}} },
		},
		{
			name: "confine-to-workspace is global-config-only and defaults true",
			file: fileConfig{ConfineToWorkspace: boolptr(false)},
			want: func(o *Options) { o.ConfineToWorkspace = false },
		},
		{
			name: "use-project-skills is file-only and defaults true",
			file: fileConfig{UseProjectSkills: boolptr(false)},
			want: func(o *Options) { o.UseProjectSkills = false },
		},
		{
			name: "use-shipped-skills is file-only and defaults true",
			file: fileConfig{UseShippedSkills: boolptr(false)},
			want: func(o *Options) { o.UseShippedSkills = false },
		},
		{
			name: "auto-compact is file-only and defaults true",
			file: fileConfig{AutoCompact: boolptr(false)},
			want: func(o *Options) { o.AutoCompact = false },
		},
		{
			name: "use-default-prompt is file-only and defaults true",
			file: fileConfig{UseDefaultPrompt: boolptr(false)},
			want: func(o *Options) { o.UseDefaultPrompt = false },
		},
		{
			name: "delegate-max-steps is file-only and defaults 80",
			file: fileConfig{DelegateMaxSteps: countptr(12)},
			want: func(o *Options) { o.DelegateMaxSteps = 12 },
		},
		{
			// The one value a plain int could not carry: 0 is "unbounded", not "absent", so an
			// explicit zero has to survive resolution instead of resolving back to the default.
			name: "an explicit delegate-max-steps: 0 stays 0 — the documented spelling of unbounded",
			file: fileConfig{DelegateMaxSteps: countptr(0)},
			want: func(o *Options) { o.DelegateMaxSteps = 0 },
		},
		{
			name: "delegate-fanout-rounds is file-only and defaults 2",
			file: fileConfig{DelegateFanOutRounds: countptr(3)},
			want: func(o *Options) { o.DelegateFanOutRounds = 3 },
		},
		{
			name: "an explicit delegate-fanout-rounds: 0 stays 0 — the documented spelling of no ceiling",
			file: fileConfig{DelegateFanOutRounds: countptr(0)},
			want: func(o *Options) { o.DelegateFanOutRounds = 0 },
		},
		{
			name: "delegate-max-depth is file-only and defaults 1",
			file: fileConfig{DelegateMaxDepth: countptr(2)},
			want: func(o *Options) { o.DelegateMaxDepth = 2 },
		},
		{
			name: "delegate-max-tokens is file-only and defaults 20000000",
			file: fileConfig{DelegateMaxTokens: countptr(5_000_000)},
			want: func(o *Options) { o.DelegateMaxTokens = 5_000_000 },
		},
		{
			name: "an explicit delegate-max-tokens: 0 stays 0 — the documented spelling of unbounded",
			file: fileConfig{DelegateMaxTokens: countptr(0)},
			want: func(o *Options) { o.DelegateMaxTokens = 0 },
		},
		{
			name: "delegate-timeout is file-only, a duration, and defaults 2h",
			file: fileConfig{DelegateTimeout: strptr("30m")},
			want: func(o *Options) { o.DelegateTimeout = 30 * time.Minute },
		},
		{
			name: "an explicit delegate-timeout: 0 stays 0 — the documented spelling of unbounded",
			file: fileConfig{DelegateTimeout: strptr("0")},
			want: func(o *Options) { o.DelegateTimeout = 0 },
		},
		{
			name: "stream-idle-timeout is file-only, a duration, and defaults 10m",
			file: fileConfig{StreamIdleTimeout: strptr("30s")},
			want: func(o *Options) { o.StreamIdleTimeout = 30 * time.Second },
		},
		{
			name: "an explicit stream-idle-timeout: 0 stays 0 — the documented spelling of disabled",
			file: fileConfig{StreamIdleTimeout: strptr("0")},
			want: func(o *Options) { o.StreamIdleTimeout = 0 },
		},
		{
			name: "re-stream-budget is file-only and defaults 3",
			file: fileConfig{RestreamBudget: countptr(1)},
			want: func(o *Options) { o.RestreamBudget = 1 },
		},
		{
			name: "an explicit re-stream-budget: 0 stays 0 — the documented spelling of never",
			file: fileConfig{RestreamBudget: countptr(0)},
			want: func(o *Options) { o.RestreamBudget = 0 },
		},
		{
			name: "the workflow keys are file-only and default 1, 2 and on",
			file: fileConfig{WorkflowRetries: countptr(3), WorkflowContinuations: countptr(4), WorkflowWake: "off"},
			want: func(o *Options) {
				o.WorkflowRetries = 3
				o.WorkflowContinuations = 4
				o.WorkflowWake = false
			},
		},
		{
			name: "an explicit workflow-retries: 0 and workflow-continuations: 0 stay 0 — no second chance",
			file: fileConfig{WorkflowRetries: countptr(0), WorkflowContinuations: countptr(0)},
			want: func(o *Options) { o.WorkflowRetries = 0; o.WorkflowContinuations = 0 },
		},
		{
			name: "auto-title is file-only and defaults true",
			file: fileConfig{AutoTitle: boolptr(false)},
			want: func(o *Options) { o.AutoTitle = false },
		},
		{
			name: "an explicit auto-title: true resolves to the same value as an absent key",
			file: fileConfig{AutoTitle: boolptr(true)},
		},
		{
			name: "remember-model is file-only and defaults true",
			file: fileConfig{RememberModel: boolptr(false)},
			want: func(o *Options) { o.RememberModel = false },
		},
		{
			name: "update-check defaults true and a file false turns it off",
			file: fileConfig{UpdateCheck: boolptr(false)},
			want: func(o *Options) { o.UpdateCheck = false },
		},
		{
			name: "context-window is file-only (default 0 ⇒ discover)",
			file: fileConfig{ContextWindow: 65536},
			want: func(o *Options) { o.ContextWindow = 65536 },
		},
		{
			name: "response-reserve is file-only (default 0 ⇒ the engine's own share)",
			file: fileConfig{ResponseReserve: 0.35},
			want: func(o *Options) { o.ResponseReserve = 0.35 },
		},
		{
			name: "a matching unconfined-hosts entry resolves confine-to-workspace to false",
			file: fileConfig{UnconfinedHosts: []UnconfinedHost{{ID: testHostID, Acknowledged: "2026-07-21", Note: "disposable"}}},
			want: func(o *Options) {
				o.ConfineToWorkspace = false
				o.UnconfinedHosts = []UnconfinedHost{{ID: testHostID, Acknowledged: "2026-07-21", Note: "disposable"}}
			},
		},
		{
			name: "web-search endpoint is file-only (default empty)",
			file: fileConfig{WebSearch: "https://search.example.com"},
			want: func(o *Options) { o.WebSearchEndpoint = "https://search.example.com" },
		},
		{
			name: "mcp servers are file-only (default empty)",
			file: fileConfig{MCPServers: []mcpServerConfig{{Name: "github", Transport: "stdio", Command: "gh-mcp"}}},
			want: func(o *Options) {
				o.MCPServers = []mcp.ServerConfig{{Name: "github", Transport: mcp.TransportStdio, Command: "gh-mcp"}}
			},
		},
		{
			name: "the model-profiles map is file-only and is carried whole",
			file: fileConfig{ModelProfiles: map[string]modelProfileConfig{
				"gemma": {Thinking: thinkingConfig{Style: "delimited", Start: "<think>", End: "</think>"}},
			}},
			want: func(o *Options) {
				o.ModelProfiles = []profiles.Entry{{Pattern: "gemma", Profile: domain.ModelProfile{
					Thinking: domain.ThinkingProfile{Style: domain.ThinkingDelimited, Start: "<think>", End: "</think>"}}}}
			},
		},
		{
			name: "the present block is file-only (all five keys)",
			file: fileConfig{Present: &presentConfig{AutoOpen: boolptr(false), Command: "zed {path}",
				CommandOnModelDocuments: true, Port: 8934, Host: "10.0.0.2"}},
			want: func(o *Options) {
				o.Present = PresentSettings{AutoOpen: false, Command: "zed {path}",
					CommandOnModelDocuments: true, Port: 8934, Host: "10.0.0.2"}
			},
		},
		{
			name: "the ui block is file-only (three of its keys stated)",
			file: fileConfig{UI: &uiConfig{Spinner: "glitter", SpinnerColor: boolptr(false), ShowScrollbar: boolptr(false)}},
			want: func(o *Options) {
				o.UI = domain.UIPrefs{Spinner: domain.SpinnerGlitter, SpinnerColor: false, ShowScrollbar: false,
					ColorScheme: "dark", StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
					FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault}
			},
		},
		{
			// The keys are independent: naming a style says nothing about the colour loop.
			name: "ui with only spinner: set → the colour loop stays at its default",
			file: fileConfig{UI: &uiConfig{Spinner: "classic"}},
			want: func(o *Options) { o.UI.Spinner = domain.SpinnerClassic },
		},
		{
			// …and the other way round: turning the loop off does not change which style paints.
			name: "ui with only spinner-color: false → the style stays at its default",
			file: fileConfig{UI: &uiConfig{SpinnerColor: boolptr(false)}},
			want: func(o *Options) { o.UI.SpinnerColor = false },
		},
		{
			// The scroll-bar switch is the third independent key: hiding the bar leaves both spinner
			// keys exactly where they were.
			name: "ui with only show-scrollbar: false → the spinner keys stay at their defaults",
			file: fileConfig{UI: &uiConfig{ShowScrollbar: boolptr(false)}},
			want: func(o *Options) { o.UI.ShowScrollbar = false },
		},
		{
			// The band's key is independent in the same way, and its pointer runs the other way round:
			// the default is TRUE, so an absent key is the band shown and only an explicit false takes
			// it away.
			name: "ui with no skill-suggestions: → the band is shown",
			file: fileConfig{UI: &uiConfig{Spinner: "classic"}},
			want: func(o *Options) { o.UI.Spinner = domain.SpinnerClassic },
		},
		{
			name: "ui with skill-suggestions: false → the band goes and nothing else moves",
			file: fileConfig{UI: &uiConfig{SkillSuggestions: boolptr(false)}},
			want: func(o *Options) { o.UI.SkillSuggestions = false },
		},
		{
			// The task-list fold key runs the same way round: absent, the cards start open; only an
			// explicit false — the value a fold gesture writes back — starts them folded.
			name: "ui with no task-list-open: → the task-list cards start open",
			file: fileConfig{UI: &uiConfig{SkillSuggestions: boolptr(false)}},
			want: func(o *Options) { o.UI.SkillSuggestions = false },
		},
		{
			name: "ui with task-list-open: false → the cards start folded and nothing else moves",
			file: fileConfig{UI: &uiConfig{TaskListOpen: boolptr(false)}},
			want: func(o *Options) { o.UI.TaskListOpen = false },
		},
		{
			// The footer's fetch key is default-TRUE too: absent, the fetch runs; only an explicit
			// false stops it, and nothing else in the block moves.
			name: "ui with no git-fetch: → the footer's fetch runs",
			file: fileConfig{UI: &uiConfig{Spinner: "classic"}},
			want: func(o *Options) { o.UI.Spinner = domain.SpinnerClassic },
		},
		{
			name: "ui with git-fetch: false → the fetch stops and nothing else moves",
			file: fileConfig{UI: &uiConfig{GitFetch: boolptr(false)}},
			want: func(o *Options) { o.UI.GitFetch = false },
		},
		{
			// The Tools umbrella pair runs the other way round: absent, large umbrellas start folded
			// and fold past five type rows; an explicit true — or a threshold of its own — moves that
			// one key and nothing else.
			name: "ui with tools-open: true → large Tools umbrellas start open and nothing else moves",
			file: fileConfig{UI: &uiConfig{ToolsOpen: boolptr(true)}},
			want: func(o *Options) { o.UI.ToolsOpen = true },
		},
		{
			name: "ui with tools-fold-over: 0 → no umbrella is ever large and nothing else moves",
			file: fileConfig{UI: &uiConfig{ToolsFoldOver: countptr(0)}},
			want: func(o *Options) { o.UI.ToolsFoldOver = 0 },
		},
		{
			name: "ui with tools-auto-collapse: false → settled umbrellas keep the size rule and nothing else moves",
			file: fileConfig{UI: &uiConfig{ToolsAutoCollapse: boolptr(false)}},
			want: func(o *Options) { o.UI.ToolsAutoCollapse = false },
		},
		{
			name: "a context-files block replaces the default name list whole",
			file: fileConfig{ContextFiles: &contextFilesConfig{Names: []string{"CONVENTIONS.md", "AGENTS.md"}}},
			want: func(o *Options) { o.ContextFiles = []string{"CONVENTIONS.md", "AGENTS.md"} },
		},
		{
			// Both spellings of "off" collapse to the one value downstream: no names to look for.
			name: "a context-files block switched off resolves to no names",
			file: fileConfig{ContextFiles: &contextFilesConfig{Enable: boolptr(false)}},
			want: func(o *Options) { o.ContextFiles = nil },
		},
		{
			name: "cursor-shape and editor are file-only (default empty)",
			file: fileConfig{CursorShape: "bar", Editor: "hx"},
			want: func(o *Options) { o.CursorShape = "bar"; o.Editor = "hx" },
		},
		{
			// The seat-choice gate is file-only like the target it gates, and the ONE word an absent
			// key resolves to is `fixed` (wantDefaults) — so this case is the other word.
			name: "sub-agents-choice is file-only and defaults fixed",
			file: fileConfig{SubAgentsChoice: "model"},
			want: func(o *Options) { o.SubAgentsChoice = SubAgentsChoiceModel },
		},
		{
			// The context gate is file-only beside it and an absent key resolves to off
			// (wantDefaults' zero), so this case is the other word.
			name: "sub-agents-context is file-only and defaults off",
			file: fileConfig{SubAgentsContext: "on"},
			want: func(o *Options) { o.SubAgentsContext = true },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := wantDefaults()
			if tt.want != nil {
				tt.want(&want)
			}
			got, notices := resolveSources(t, tt.file, tt.env, tt.flags, tt.changed)
			if diffs := structDiff(got, want); len(diffs) != 0 {
				t.Errorf("resolution disagrees with the expected options:\n%s", strings.Join(diffs, "\n"))
			}
			if len(notices) != 0 {
				t.Errorf("resolution notices = %q; want none for a well-formed config", notices)
			}
		})
	}
}

// wantDefaults is the Options a config that states nothing resolves to: every key of the schema at
// its built-in default. Spelled out rather than taken from the resolution under test, like
// wantUIDefault it embeds, so a change to a shipped default shows up as a failure here instead of
// silently agreeing with itself. Every other field is the zero value — no key of the schema
// defaults to anything else, and the fields config does not own are not resolution's to fill.
func wantDefaults() Options {
	return Options{
		Mode: "ask-before", ConfineToWorkspace: true, UseProjectSkills: true, AutoCompact: true,
		PruneToolResults: true,
		ToolUseEnforcer:  true, EmptyResponseRecovery: true, ToolCallRepair: true,
		ToolCallSalvage: true,
		ToolLoopBreaker: true, ToolResultCap: true, ReadCache: true,
		UndoSnapshots:         true,
		BuiltInAllowRules:     true,
		SubAgentsChoice:       SubAgentsChoiceFixed,
		StableSystemMessage:   domain.StableSystemAuto,
		UseShippedSkills:      true,
		UseDefaultPrompt:      true,
		DelegateMaxSteps:      defaultDelegateMaxSteps,
		DelegateFanOutRounds:  defaultDelegateFanOutRounds,
		DelegateMaxDepth:      defaultDelegateMaxDepth,
		DelegateMaxTokens:     defaultDelegateMaxTokens,
		DelegateTimeout:       defaultDelegateTimeout,
		StreamIdleTimeout:     defaultStreamIdleTimeout,
		RestreamBudget:        defaultRestreamBudget,
		WorkflowRetries:       domain.DefaultWorkflowRetries,
		WorkflowContinuations: domain.DefaultWorkflowContinuations,
		WorkflowWake:          true,
		ServerStats:           true,
		PromptRecall:          true,
		Currency:              DefaultCurrency,
		AutoTitle:             true, RememberModel: true, UpdateCheck: true, ContextFiles: []string{"AGENTS.md"},
		Present: PresentSettings{AutoOpen: true}, UI: wantUIDefault,
	}
}

// resolveSources drives the three passes in the order ResolveOptions drives them, off injected
// sources: a parsed file, a getenv over a map, and a flag set whose changed names are listed. It
// stops where ResolveOptions' validation begins, so a case can state a value the validators would
// refuse and still assert what resolution made of it; what the file pass itself refuses (a
// string-spelled key's value the row's Set admits nothing of) fails the case, as it fails startup.
func resolveSources(t *testing.T, fc fileConfig, env map[string]string, flags Options, changed []string) (Options, []string) {
	t.Helper()
	var o Options
	mustApplyFile(t, &o, fc)
	if err := applyEnv(&o, func(name string) string { return env[name] }); err != nil {
		t.Fatalf("applyEnv(%v): %v", env, err)
	}
	applyFlags(&o, flags, func(name string) bool { return slices.Contains(changed, name) })
	confine, notices := resolveConfineToWorkspace(o.ConfineToWorkspace, o.UnconfinedHosts, testHostID)
	o.ConfineToWorkspace = confine
	return o, notices
}

// mustApplyFile is the file pass over a fileConfig every key of which the rows accept: the pass
// refuses through the rows now, so a test that builds its file in code states that acceptance
// here rather than discarding the refusal.
func mustApplyFile(t *testing.T, o *Options, fc fileConfig) {
	t.Helper()
	if err := applyFile(o, fc); err != nil {
		t.Fatalf("applyFile: %v", err)
	}
}

// The five keys that resolve from more than one source, driven end to end through their registry
// rows: a real fileConfig, a real getenv, a real explicitly-set flag, and the precedence the
// three sources produce. The WIRE-FACING names — the variable a user exports, the flag they type — are
// spelled out here as literals rather than read from the row, which is what makes this a test of
// the rows and not of itself: resolution asks the registry which variable and which flag carry
// each key, so editing a row's EnvVar or FlagName to anything else means the value this test sets
// is never seen and the precedence assertions fail.
//
// The closing check is the file-only fence for the WHOLE schema, which no case of a precedence
// table can make any more: exactly these five rows carry an environment or a flag accessor, so
// every other key of the schema can be read from the config file and from nowhere else. ADR 0012's
// two global-config-only keys are covered by it like the rest.
//
// The raw startup overrides (APOGEE_ENDPOINT, APOGEE_API_KEY, APOGEE_MODEL, --endpoint, --model)
// are deliberately absent: since ADR 0036 they name no config key at all, so they do not ride
// these sources and nothing here should claim they do.
func TestMultiSourceKeysReadTheRegistry(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path            string
		envVar          string // the variable name the row must carry; "" ⇒ the key has none
		flagName        string // the flag name the row must carry; "" ⇒ the key has none
		file, env, flag string // what each source supplies, as that source spells it
		setFile         func(*fileConfig, string)
		setFlag         func(*Options, string)
		resolved        func(Options) string
	}{
		{
			path: "server", envVar: "APOGEE_SERVER", flagName: "server",
			file: "the-file-box", env: "the-env-box", flag: "the-flag-box",
			setFile:  func(fc *fileConfig, v string) { fc.Server = v },
			setFlag:  func(o *Options, v string) { o.StartupServer = v },
			resolved: func(o Options) string { return o.StartupServer },
		},
		{
			path: "mode", envVar: "APOGEE_MODE", flagName: "mode",
			file: string(domain.ModePlan), env: string(domain.ModeAllowEdits), flag: string(domain.ModeAuto),
			setFile:  func(fc *fileConfig, v string) { fc.Mode = v },
			setFlag:  func(o *Options, v string) { o.Mode = v },
			resolved: func(o Options) string { return o.Mode },
		},
		{
			path: "bypass", envVar: "APOGEE_BYPASS", flagName: "bypass",
			file: "true", env: "false", flag: "true",
			setFile: func(fc *fileConfig, v string) { fc.Bypass = boolptr(v == "true") },
			setFlag: func(o *Options, v string) { o.Bypass = v == "true" },
			resolved: func(o Options) string {
				if o.Bypass {
					return "true"
				}
				return "false"
			},
		},
		{
			// The headless budgets: a count and a duration, each spelled here the way its row reads it
			// back, so the resolved value compares as text.
			path: "headless-max-turns", envVar: "APOGEE_HEADLESS_MAX_TURNS", flagName: "max-turns",
			file: "12", env: "20", flag: "30",
			setFile:  func(fc *fileConfig, v string) { n, _ := strconv.Atoi(v); fc.HeadlessMaxTurns = countptr(n) },
			setFlag:  func(o *Options, v string) { o.HeadlessMaxTurns, _ = strconv.Atoi(v) },
			resolved: func(o Options) string { return strconv.Itoa(o.HeadlessMaxTurns) },
		},
		{
			path: "headless-max-wall-time", envVar: "APOGEE_HEADLESS_MAX_WALL_TIME", flagName: "max-wall-time",
			file: "30m0s", env: "1h0m0s", flag: "1h30m0s",
			setFile:  func(fc *fileConfig, v string) { fc.HeadlessMaxWallTime = strptr(v) },
			setFlag:  func(o *Options, v string) { o.HeadlessMaxWallTime = mustParseDuration(v) },
			resolved: func(o Options) string { return o.HeadlessMaxWallTime.String() },
		},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			row, ok := LookupKey(tt.path)
			if !ok {
				t.Fatalf("no registry row for %q — resolution reads this key's sources from it", tt.path)
			}
			if row.EnvVar != tt.envVar {
				t.Errorf("row %q EnvVar = %q, want %q (the variable users export for this key)", tt.path,
					row.EnvVar, tt.envVar)
			}
			if row.FlagName != tt.flagName {
				t.Errorf("row %q FlagName = %q, want %q (the flag users type for this key)", tt.path,
					row.FlagName, tt.flagName)
			}

			var fc fileConfig
			tt.setFile(&fc, tt.file)
			got, _ := resolveSources(t, fc, nil, Options{}, nil)
			if tt.resolved(got) != tt.file {
				t.Fatalf("file only: %s = %q, want %q", tt.path, tt.resolved(got), tt.file)
			}

			env := map[string]string{tt.envVar: tt.env}
			got, _ = resolveSources(t, fc, env, Options{}, nil)
			if tt.resolved(got) != tt.env {
				t.Errorf("%s over the file: %s = %q, want %q (does the row still name %s?)", tt.envVar,
					tt.path, tt.resolved(got), tt.env, tt.envVar)
			}

			var flags Options
			tt.setFlag(&flags, tt.flag)
			got, _ = resolveSources(t, fc, env, flags, []string{tt.flagName})
			if tt.resolved(got) != tt.flag {
				t.Errorf("--%s over %s: %s = %q, want %q (does the row still name --%s?)", tt.flagName,
					tt.envVar, tt.path, tt.resolved(got), tt.flag, tt.flagName)
			}
		})
	}

	multiSource := map[string]bool{}
	for _, tt := range tests {
		multiSource[tt.path] = true
	}
	for _, k := range KeyRegistry {
		if (k.fromEnv != nil || k.fromFlag != nil) && !multiSource[k.Path] {
			t.Errorf("key %q reads an environment variable or a flag, but only the keys listed here do — "+
				"either it stopped being file-only or this table has fallen behind the schema", k.Path)
		}
	}
}

// Resolution takes its base mode from the registry row rather than a literal, so the row is what
// the "nothing stated → the defaults" expectation above now rests on. This pins that row to the
// autonomy ladder's own default constant: a row edited to another mode — or to nothing — would
// otherwise quietly change what a session with no config starts in.
func TestRegistryModeDefaultIsTheLadderDefault(t *testing.T) {
	t.Parallel()
	row, ok := LookupKey("mode")
	if !ok {
		t.Fatal("no registry row for mode — resolution takes the default mode from it")
	}
	if row.Default != string(domain.ModeAskBefore) {
		t.Errorf("registry mode default = %q, want %q (the mode a session with no config starts in)",
			row.Default, string(domain.ModeAskBefore))
	}
}

// Every key of the schema, carried end to end: a file that states all of them, resolved onto the
// Options the composition root builds everything from. The assertion is the SET of Options fields
// that moved off what an empty file resolves to — which is what catches the two failures the
// accessor table can have and the completeness guard above cannot see: a row whose accessor writes
// its value onto a NEIGHBOUR's field (the neighbour's name appears, its own does not), and a row
// whose value never reaches opts at all (its name is missing).
//
// It is the set rather than a hand-written expected Options because the values themselves are
// pinned per key by TestResolvePrecedence above and the TestApplyConfig* suites below; what has no
// other home is the claim that every key of the schema reaches construction, and that only the
// fields config owns are touched.
func TestEveryConfigKeyReachesTheOptions(t *testing.T) {
	t.Parallel()

	// The Options fields the config schema owns — every field some registry row writes, and no
	// other. The startup fields (Endpoint, Model, APIKey, the Startup* run) are deliberately absent:
	// since ADR 0036 they name no config key, and they are resolved from the selected servers entry
	// rather than from a source of the precedence ladder.
	want := map[string]bool{
		"Mode": true, "Bypass": true, "Servers": true, "StartupServer": true, "Editor": true,
		"SubAgentsServer":    true,
		"SubAgentsChoice":    true,
		"SubAgentsContext":   true,
		"ConfineToWorkspace": true, "UnconfinedHosts": true, "WebSearchEndpoint": true,
		"UseProjectSkills": true, "AutoCompact": true, "PruneToolResults": true,
		"ToolUseEnforcer": true, "EmptyResponseRecovery": true, "ToolCallRepair": true,
		"ToolCallSalvage": true,
		"ToolLoopBreaker": true, "ToolResultCap": true, "ReadCache": true,
		"ContextFillNotice":      true,
		"StableSystemMessage":    true,
		"GitToolsNeedRepo":       true,
		"EmptyRetryLadder":       true,
		"FirstWriteNudge":        true,
		"ReasoningOffAfterStall": true,
		"UndoSnapshots":          true,
		"DelegateMaxSteps":       true,
		"DelegateFanOutRounds":   true,
		"DelegateMaxDepth":       true,
		"DelegateMaxTokens":      true,
		"DelegateTimeout":        true,
		"StreamIdleTimeout":      true,
		"RestreamBudget":         true,
		"WorkflowRetries":        true,
		"WorkflowContinuations":  true,
		"WorkflowWake":           true,
		"HeadlessMaxTurns":       true,
		"HeadlessMaxWallTime":    true,
		"ServerStats":            true,
		"PromptRecall":           true,
		"UseShippedSkills":       true,
		"UseDefaultPrompt":       true,
		"AutoTitle":              true, "RememberModel": true, "UpdateCheck": true,
		"ContextWindow": true, "WorkingWindow": true, "ResponseReserve": true, "MCPServers": true, "Reactions": true,
		"ToolsDisabled": true,
		"URLAllowHosts": true, "URLDenyHosts": true, "DangerousRules": true, "AllowRules": true, "BuiltInAllowRules": true, "ModelProfiles": true,
		"Present":      true,
		"SystemPrompt": true, "ContextFiles": true, "UI": true, "CursorShape": true,
		"ToolsEnabled": true, "Sessions": true, "Currency": true,
	}

	var got, unset Options
	mustApplyFile(t, &got, everyKeyFileConfig())
	mustApplyFile(t, &unset, fileConfig{})

	moved := map[string]bool{}
	for _, diff := range structDiff(got, unset) {
		moved[strings.SplitN(diff, " ", 2)[0]] = true
	}
	for name := range want {
		if !moved[name] {
			t.Errorf("Options.%s is unchanged by a file that states every key — the key that owns it "+
				"is read and then never reaches construction", name)
		}
	}
	for name := range moved {
		if !want[name] {
			t.Errorf("Options.%s was written by a config key, but no key owns it — an accessor is "+
				"writing its value onto a neighbour's field", name)
		}
	}
}

// everyKeyFileConfig is a file that sets EVERY key of the schema to a non-default value, so an
// accessor that reads or writes the wrong field cannot hide behind a key the case left absent. It
// is a function rather than a literal at its call site so the exhaustive file has one home as the
// suites that want it come and go.
func everyKeyFileConfig() fileConfig {
	// bob's home is absolute on this OS: "/home/bob/.apogee" on Linux, a volume-rooted twin on
	// Windows, where a path with a bare leading separator is not absolute and watch-homes refuses it.
	bobHome := filepath.Join(filepath.VolumeName(os.TempDir())+string(filepath.Separator), "home", "bob", ".apogee")
	return fileConfig{
		Mode: "auto", Bypass: boolptr(true), Server: "the-box", Editor: "hx",
		SubAgentsServer:    "the-box",
		SubAgentsChoice:    "model",
		SubAgentsContext:   "on",
		Servers:            []ServerEntry{{Name: "the-box", Endpoint: "http://localhost:9000"}},
		Currency:           strptr("EUR"),
		ConfineToWorkspace: boolptr(false),
		UnconfinedHosts:    []UnconfinedHost{{ID: "another-host", Acknowledged: "2026-08-20"}},
		WebSearch:          "https://search.example.com",
		UseProjectSkills:   boolptr(false), AutoCompact: boolptr(false), AutoTitle: boolptr(false),
		PruneToolResults: boolptr(false),
		ToolUseEnforcer:  boolptr(false), EmptyResponseRecovery: boolptr(false),
		ToolCallRepair: boolptr(false), ToolCallSalvage: boolptr(false),
		ToolLoopBreaker: boolptr(false),
		ToolResultCap:   boolptr(false), ReadCache: boolptr(false),
		ContextFillNotice:      boolptr(true),
		StableSystemMessage:    stableSystemPtr("true"),
		GitToolsNeedRepo:       boolptr(true),
		EmptyRetryLadder:       boolptr(true),
		FirstWriteNudge:        boolptr(true),
		ReasoningOffAfterStall: boolptr(true),
		BuiltInAllowRules:      boolptr(false),
		UndoSnapshots:          boolptr(false),
		UseShippedSkills:       boolptr(false),
		UseDefaultPrompt:       boolptr(false),
		DelegateMaxSteps:       countptr(12),
		DelegateFanOutRounds:   countptr(3),
		DelegateMaxDepth:       countptr(2),
		DelegateMaxTokens:      countptr(5_000_000),
		DelegateTimeout:        strptr("30m"),
		StreamIdleTimeout:      strptr("30s"),
		RestreamBudget:         countptr(1),
		WorkflowRetries:        countptr(3),
		WorkflowContinuations:  countptr(4),
		WorkflowWake:           "off",
		HeadlessMaxTurns:       countptr(25),
		HeadlessMaxWallTime:    strptr("90m"),
		ServerStats:            boolptr(false),
		PromptRecall:           boolptr(false),
		RememberModel:          boolptr(false),
		UpdateCheck:            boolptr(false),
		ContextWindow:          64000, WorkingWindow: countptr(32000), ResponseReserve: 0.3,
		MCPServers: []mcpServerConfig{{Name: "docs", Command: "mcp-docs"}},
		Reactions: []reactionConfig{{ID: "bell", On: []string{"error"},
			Run: []any{"true"}}},
		Tools:     &toolsConfig{Disabled: []string{"web_search"}, Enabled: []string{"web_fetch"}},
		URLSafety: &urlSafetyConfig{AllowHosts: []string{"example.com"}, DenyHosts: []string{"evil.example"}},
		DangerousRules: &dangerousRulesConfig{
			Add:    []dangerousRuleConfig{{ID: "no-prod", Pattern: `kubectl .*prod`, Tier: "ask", Reason: "prod"}},
			Remove: []string{"sudo-escalation"},
		},
		Allow:         &allowConfig{Terminal: []string{"go test"}, MCPServers: []string{"docs"}},
		ModelProfiles: map[string]modelProfileConfig{"qwen": {ToolCallFormat: "xml"}},
		Present: &presentConfig{AutoOpen: boolptr(false), Command: "open {path}",
			CommandOnModelDocuments: true, Port: 8080, Host: "box.local"},
		SystemPromptText: "be brief", SystemPromptFile: "prompt.md",
		SystemPromptModels: map[string]systemPromptEntryConfig{"qwen": {Text: "be terse"}},
		SystemPromptLayers: []systemPromptLayerConfig{{Text: "prefer tables"}},
		ContextFiles:       &contextFilesConfig{Enable: boolptr(false), Names: []string{"CLAUDE.md"}},
		CursorShape:        "bar",
		UI: &uiConfig{Spinner: "glitter", SpinnerColor: boolptr(false), Glyphs: "safe", ShowScrollbar: boolptr(false),
			ColorScheme: "nord", StallAfter: strptr("30s"), Inspector: boolptr(true),
			SkillSuggestions: boolptr(false), TaskListOpen: boolptr(false), ToolsOpen: boolptr(true),
			ToolsFoldOver: countptr(8), ToolsAutoCollapse: boolptr(false), Notify: "osc9", GitFetch: boolptr(false),
			PointerShapes: boolptr(true),
			SidePanel: &uiSidePanelConfig{Show: "on", Width: countptr(48), Sections: sidePanelSectionsConfig{
				{Section: domain.SidePanelUsage, Mode: domain.SidePanelModePinned},
				{Section: domain.SidePanelTasks, Mode: domain.SidePanelModeHidden},
			}}},
		Sessions: &sessionsConfig{MaxAge: strptr("720h"), MaxCount: countptr(50),
			WatchHomes: watchHomesConfig{{Label: "bob", Path: bobHome}},
			ShareGroup: "apogee-watch"},
	}
}

// structDiff names the fields two carriers disagree on, one line each, dereferencing the pointers
// a Layer is made of: printing a whole Layer with %+v prints addresses, which says nothing about
// the value that differs, and printing a whole Settings buries the one field that moved in
// twenty-odd that did not.
func structDiff[T any](got, want T) []string {
	var diffs []string
	g, w := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := range g.NumField() {
		if reflect.DeepEqual(g.Field(i).Interface(), w.Field(i).Interface()) {
			continue
		}
		diffs = append(diffs, fmt.Sprintf("%s = %s; want %s", g.Type().Field(i).Name,
			renderFieldValue(g.Field(i)), renderFieldValue(w.Field(i))))
	}
	return diffs
}

// renderFieldValue prints one carrier field as the VALUE it stands for: an unset pointer as
// "unset", a set one as what it points at.
func renderFieldValue(v reflect.Value) string {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return "unset"
		}
		return fmt.Sprintf("%+v", v.Elem().Interface())
	}
	return fmt.Sprintf("%+v", v.Interface())
}

// The Host acknowledgement ladder (ADR 0012, amendment 2026-07-21), pinned in the order the
// ADR fixes: a file that loosens the key globally wins; else a match on THIS host's id loosens
// here; else confinement stays on. confine is what the FILE resolves the key to, so an absent key
// and an explicit `confine-to-workspace: true` are the same input — neither loosens anything. A malformed entry degrades softly with a notice, and an entry naming
// another machine is simply not this host — neither is an error. Step 2 additionally requires
// an identity to match: on a host that can supply none, the id stands for every such machine,
// so honouring it would let one saved acknowledgement loosen all of them.
func TestResolveConfineToWorkspace(t *testing.T) {
	t.Parallel()
	const otherHost = "laptop-9f8e7d"
	tests := []struct {
		name        string
		confine     bool
		hosts       []UnconfinedHost
		hostID      string
		want        bool
		wantNotices int
	}{
		{name: "the file does not loosen, nothing acknowledged → the secure default", confine: true, hostID: testHostID, want: true},
		{name: "an explicit global false → unconfined everywhere", hostID: testHostID, want: false},
		{
			name:    "this host is acknowledged → unconfined here",
			confine: true,
			hosts:   []UnconfinedHost{{ID: otherHost}, {ID: testHostID, Acknowledged: "2026-07-21", Note: "disposable container"}},
			hostID:  testHostID,
			want:    false,
		},
		{
			name:    "only other machines are acknowledged → still confined here",
			confine: true,
			hosts:   []UnconfinedHost{{ID: otherHost}, {ID: "buildbox-000111"}},
			hostID:  testHostID,
			want:    true,
		},
		{
			name:    "a file that does not loosen never vetoes a match — the entry is the more specific claim",
			confine: true,
			hosts:   []UnconfinedHost{{ID: testHostID}},
			hostID:  testHostID,
			want:    false,
		},
		{
			name:        "a malformed entry is skipped with a notice, the well-formed one still matches",
			confine:     true,
			hosts:       []UnconfinedHost{{Note: "no id here"}, {ID: testHostID}},
			hostID:      testHostID,
			want:        false,
			wantNotices: 1,
		},
		{
			name:        "a blank id never matches a blank host id — it is malformed, not a wildcard",
			confine:     true,
			hosts:       []UnconfinedHost{{ID: "   "}},
			hostID:      "",
			want:        true,
			wantNotices: 1,
		},
		{
			name:        "an identity-less host is not acknowledged by an entry naming its shared id",
			confine:     true,
			hosts:       []UnconfinedHost{{ID: unidentifiedTestHostID, Acknowledged: "2026-07-21"}},
			hostID:      unidentifiedTestHostID,
			want:        true,
			wantNotices: 1,
		},
		{
			name:   "an explicit global false still loosens an identity-less host — step 1 is untouched",
			hosts:  []UnconfinedHost{{ID: unidentifiedTestHostID}},
			hostID: unidentifiedTestHostID,
			want:   false,
			// The entry is still reported: the match was refused, and saying so is what keeps
			// the notice honest about why the id cannot stand for one machine.
			wantNotices: 1,
		},
		{
			name:    "an identity-less host with a real machine's entry is simply not that machine",
			confine: true,
			hosts:   []UnconfinedHost{{ID: otherHost}},
			hostID:  unidentifiedTestHostID,
			want:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if !platform.IsUnidentifiedHostID(unidentifiedTestHostID) {
				t.Fatalf("%q is no longer the identity-less host id; the cases below prove nothing",
					unidentifiedTestHostID)
			}
			got, notices := resolveConfineToWorkspace(tt.confine, tt.hosts, tt.hostID)
			if got != tt.want {
				t.Errorf("confineToWorkspace = %v; want %v", got, tt.want)
			}
			if len(notices) != tt.wantNotices {
				t.Errorf("notices = %q; want %d", notices, tt.wantNotices)
			}
			for _, n := range notices {
				if !strings.Contains(n, "unconfined-hosts") {
					t.Errorf("notice %q does not name the offending key", n)
				}
			}
		})
	}
}

// The unconfined-hosts block reaches opts end-to-end: an entry naming THIS machine (the real
// platform.HostID(), which is what production matches against) resolves the effective
// confine-to-workspace to false, and the list itself is carried on opts. This is the
// load-bearing host-scoping proof — the same config on any other machine stays confined.
func TestApplyConfigUnconfinedHosts(t *testing.T) {
	t.Parallel()
	noFlags := func(string) bool { return false }
	noEnv := func(string) string { return "" }

	t.Run("this host acknowledged", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		configYAML := "unconfined-hosts:\n  - id: \"" + platform.HostID() + "\"\n" +
			"    acknowledged: \"2026-07-21\"\n    note: \"disposable container\"\n"
		writeConfigHome(t, home, configYAML)
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, noFlags, noEnv, os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		if opts.ConfineToWorkspace {
			t.Error("opts.confineToWorkspace = true; want false — this host is acknowledged")
		}
		want := []UnconfinedHost{{ID: platform.HostID(), Acknowledged: "2026-07-21", Note: "disposable container"}}
		if !reflect.DeepEqual(opts.UnconfinedHosts, want) {
			t.Errorf("opts.unconfinedHosts = %+v; want %+v", opts.UnconfinedHosts, want)
		}
	})

	t.Run("another host acknowledged", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		const configYAML = "unconfined-hosts:\n  - id: \"someone-elses-box-abc123\"\n"
		writeConfigHome(t, home, configYAML)
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, noFlags, noEnv, os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		if !opts.ConfineToWorkspace {
			t.Error("opts.confineToWorkspace = false; want true — the acknowledgement names another machine")
		}
	})

	t.Run("a malformed entry notifies and does not block startup", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		const configYAML = "unconfined-hosts:\n  - note: \"forgot the id\"\n"
		writeConfigHome(t, home, configYAML)
		var got []string
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, noFlags, noEnv, os.ReadFile, func(msg string) { got = append(got, msg) }); err != nil {
			t.Fatalf("ApplyConfig: %v; want a soft skip, not a blocked startup", err)
		}
		if !opts.ConfineToWorkspace {
			t.Error("opts.confineToWorkspace = false; want true — a malformed entry acknowledges nothing")
		}
		if len(got) != 1 || !strings.Contains(got[0], "unconfined-hosts") {
			t.Errorf("notices = %q; want one naming unconfined-hosts", got)
		}
	})
}

// ApplyConfig drives the whole chain end-to-end: a config file on disk, env overrides, and
// an explicit flag, all resolved with the real loader/parser against injected sources.
func TestApplyConfigEndToEnd(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n"+
		"  - name: file-box\n    endpoint: http://file:1111\n    model: m-file\n"+
		"  - name: flag-box\n    endpoint: http://flag:1111\n    model: m-flag\n"+
		"server: file-box\nmode: plan\nbypass: true\n")

	// env turns bypass off; the flag names another server, whose own fields come with it.
	getenv := func(k string) string {
		if k == EnvBypass {
			return "false"
		}
		return ""
	}
	changed := func(name string) bool { return name == "server" || name == "config" }
	opts := Options{ConfigDir: home, StartupServer: "flag-box"}

	if err := ApplyConfig(&opts, changed, getenv, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.Endpoint != "http://flag:1111" {
		t.Errorf("endpoint = %q; want the --server entry's", opts.Endpoint)
	}
	if opts.Model != "m-flag" {
		t.Errorf("model = %q; want the --server entry's hint", opts.Model)
	}
	if opts.Mode != "plan" {
		t.Errorf("mode = %q; want the file value", opts.Mode)
	}
	if opts.Bypass {
		t.Error("bypass = true; want the env value false to override the file's true")
	}
}

// A run with no config file, no env, and only defaults resolves cleanly to the defaults.
func TestApplyConfigDefaults(t *testing.T) {
	t.Parallel()
	noEnv := func(string) string { return "" }
	noFlags := func(string) bool { return false }
	opts := Options{ConfigDir: testConfigHome(t, "")} // nothing but a startup server

	if err := ApplyConfig(&opts, noFlags, noEnv, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.Model != "" || opts.Bypass {
		t.Errorf("non-default model/bypass: %+v", opts)
	}
	if opts.Mode != string(domain.ModeAskBefore) {
		t.Errorf("mode = %q; want the default %q", opts.Mode, domain.ModeAskBefore)
	}
	if !opts.AutoCompact {
		t.Error("autoCompact = false; want the structural default true (auto-compaction on)")
	}
	if opts.APIKey != "" {
		t.Errorf("apiKey = %q; want empty — an unconfigured key sends no Authorization header", opts.APIKey)
	}
}

// The upstream half of resolution, end to end: the `server:` name picks an entry out of `servers:`,
// and that ONE entry is what the session is built from — endpoint, key, model hint, and the alias
// the footer calls it (ADR 0036: the list is the single definition).
func TestApplyConfigSelectsTheNamedServer(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n"+
		"  - name: laptop\n    endpoint: http://127.0.0.1:1111\n"+
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n    api-key: sk-work\n    model: qwen\n"+
		"server: workstation\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.Endpoint != "http://192.168.1.9:1111" {
		t.Errorf("endpoint = %q; want the named entry's", opts.Endpoint)
	}
	if opts.APIKey != "sk-work" {
		t.Errorf("apiKey = %q; want the named entry's", opts.APIKey)
	}
	if opts.Model != "qwen" {
		t.Errorf("model = %q; want the named entry's hint", opts.Model)
	}
	if opts.HostAlias != "workstation" {
		t.Errorf("hostAlias = %q; want the entry's own name — the name IS the alias", opts.HostAlias)
	}
	if opts.StartupServer != "workstation" {
		t.Errorf("startupServer = %q; want the resolved server: value", opts.StartupServer)
	}
	// A startup that came out of the list is not ephemeral, which is what tells the switch list it
	// already holds this server (upstreamChoices).
	if opts.StartupEphemeral {
		t.Error("startupEphemeral = true; want false — the session started on a configured entry")
	}
}

// The entry a session STARTS on is held on the options ONCE, whole, rather than flattened field by
// field: the SELECTED entry with the invocation's overlays applied — endpoint, key, model hint —
// and every per-entry fact carried exactly as written, so the composition root's bind and every
// command that resolves the startup key read one shape without re-assembling it. Its Name is what
// HostAlias is: the configured entry's own name, or — for the ephemeral entry a raw
// `--endpoint`/`APOGEE_ENDPOINT` override builds — the endpoint-derived label the alias fallback
// writes, because the held entry is stored AFTER that fallback.
func TestApplyConfigHoldsTheStartupEntry(t *testing.T) {
	t.Parallel()
	const servers = "servers:\n" +
		"  - name: laptop\n    endpoint: http://127.0.0.1:1111\n" +
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n    api-key: sk-work\n" +
		"    model: qwen\n    description: the big box upstairs\n    llama-launcher: auto\n" +
		"    parallel-agents: 4\n    max-output-tokens: 2048\n    context-window: 32768\n" +
		"    working-window: 16384\n    response-reserve: 0.25\n    effort-dialect: openai\n"

	t.Run("a configured entry, whole", func(t *testing.T) {
		t.Parallel()
		opts := Options{ConfigDir: testConfigHome(t, servers+"server: workstation\n")}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		want := ServerEntry{
			Name: "workstation", Endpoint: "http://192.168.1.9:1111", APIKey: "sk-work", Model: "qwen",
			Description: "the big box upstairs", LlamaLauncher: "auto", ParallelAgents: 4,
			MaxOutputTokens: 2048, ContextWindow: 32768, WorkingWindow: 16384, ResponseReserve: 0.25,
			EffortDialect: "openai",
		}
		if opts.StartupEntry != want {
			t.Errorf("StartupEntry = %+v; want the SELECTED entry as written %+v", opts.StartupEntry, want)
		}
		// And the flag-bound trio says the same thing the entry does — one selection, two readers.
		if opts.Endpoint != want.Endpoint || opts.APIKey != want.APIKey || opts.Model != want.Model ||
			opts.HostAlias != want.Name {
			t.Errorf("flag-bound fields (%q, %q, %q, %q) disagree with the held entry",
				opts.Endpoint, opts.APIKey, opts.Model, opts.HostAlias)
		}
	})

	t.Run("an endpoint override holds the ephemeral entry under its alias", func(t *testing.T) {
		t.Parallel()
		opts := Options{ConfigDir: testConfigHome(t, servers+"server: workstation\n")}
		getenv := func(name string) string {
			if name == EnvEndpoint {
				return "http://rented.example:8080/v1"
			}
			return ""
		}
		if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		// The ephemeral entry carries nothing but the endpoint — no key, no pins, no words — and its
		// Name is the label the footer calls it by, not the empty name that marks it ephemeral.
		want := ServerEntry{Name: "rented.example", Endpoint: "http://rented.example:8080/v1", Ephemeral: true}
		if opts.StartupEntry != want {
			t.Errorf("StartupEntry = %+v; want the ephemeral entry under its alias %+v", opts.StartupEntry, want)
		}
		if !opts.StartupEphemeral {
			t.Error("startupEphemeral = false; want true — the held entry's Name is the alias, not the marker")
		}
	})
}

// The launcher a session STARTS with is the selected entry's own key, carried as written for the
// composition root to resolve: the key belongs to the entry the launcher fronts, so a session that
// starts on any other entry starts with the integration off and reaches it by switching. The
// ephemeral entry a raw `--endpoint`/`APOGEE_ENDPOINT` override builds carries no key at all, which
// is the honest answer for an endpoint no entry names.
func TestApplyConfigStartupLauncherComesFromTheSelectedEntry(t *testing.T) {
	t.Parallel()
	const servers = "servers:\n" +
		"  - name: laptop\n    endpoint: http://127.0.0.1:1111\n    llama-launcher: auto\n" +
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n"

	tests := []struct {
		name     string
		start    string
		endpoint string
		want     string
	}{
		{name: "the selected entry names a launcher", start: "laptop", want: "auto"},
		{name: "the selected entry names none", start: "workstation"},
		{name: "an endpoint override names nothing", start: "laptop", endpoint: "http://rented.example:8080/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, servers+"server: "+tt.start+"\n")}
			getenv := func(name string) string {
				if name == EnvEndpoint {
					return tt.endpoint
				}
				return ""
			}
			if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.StartupEntry.LlamaLauncher != tt.want {
				t.Errorf("StartupEntry.LlamaLauncher = %q; want %q — the key travels from the SELECTED entry, unresolved",
					opts.StartupEntry.LlamaLauncher, tt.want)
			}
		})
	}
}

// The window a session STARTS bounded by is the selected entry's own `context-window:` — and the
// room it works INSIDE that window, its `working-window:` — flattened
// exactly as the launcher key above is and for the same reason: the pin belongs to the entry, so the
// composition root resolves it over the top-level key at the bind rather than a beat later. An entry
// that pins none carries a zero, which leaves that top-level key answering — and so does the
// ephemeral entry a raw `--endpoint`/`APOGEE_ENDPOINT` override builds, which is in no list at all.
func TestApplyConfigStartupContextWindowComesFromTheSelectedEntry(t *testing.T) {
	t.Parallel()
	const servers = "servers:\n" +
		"  - name: cloud\n    endpoint: https://openrouter.ai/api/v1\n    context-window: 65536\n" +
		"    working-window: 32768\n" +
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n"

	tests := []struct {
		name        string
		start       string
		endpoint    string
		want        int
		wantWorking int
	}{
		{name: "the selected entry pins its own window", start: "cloud", want: 65536, wantWorking: 32768},
		{name: "the selected entry pins none", start: "workstation"},
		{name: "an endpoint override pins nothing", start: "cloud", endpoint: "http://rented.example:8080/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, servers+"server: "+tt.start+"\n")}
			getenv := func(name string) string {
				if name == EnvEndpoint {
					return tt.endpoint
				}
				return ""
			}
			if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if int(opts.StartupEntry.ContextWindow) != tt.want {
				t.Errorf("StartupEntry.ContextWindow = %d; want %d — the pin travels from the SELECTED entry, unresolved",
					opts.StartupEntry.ContextWindow, tt.want)
			}
			// And the room INSIDE it, carried on the same entry and for the same reason: a session
			// that starts on a bounded entry must work in that room from its first Turn.
			if int(opts.StartupEntry.WorkingWindow) != tt.wantWorking {
				t.Errorf("StartupEntry.WorkingWindow = %d; want %d — the bound travels from the SELECTED entry, unresolved",
					opts.StartupEntry.WorkingWindow, tt.wantWorking)
			}
		})
	}
}

// --server beats APOGEE_SERVER beats `server:` at selection too, not only in resolution: the value
// that wins is the one the entry is looked up by.
func TestApplyConfigStartupServerOverrideSelects(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n"+
		"  - name: laptop\n    endpoint: http://127.0.0.1:1111\n"+
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n"+
		"server: laptop\n")
	opts := Options{ConfigDir: home, StartupServer: "workstation"}
	changed := func(name string) bool { return name == "server" }
	if err := ApplyConfig(&opts, changed, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.Endpoint != "http://192.168.1.9:1111" {
		t.Errorf("endpoint = %q; want the --server entry's", opts.Endpoint)
	}
}

// A padded `name:` or `endpoint:` is canonicalised at the decode, so the trimmed form is what the
// list stores, what `server:` selects the entry by, what the footer calls it, and what the session
// dials. YAML strips the padding off a plain scalar by itself, so a quoted value is the only way
// one reaches apogee at all — and it used to select nothing and dial an unparseable URL.
func TestApplyConfigTrimsAPaddedServerNameAndEndpoint(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n"+
		"  - name: \" box \"\n    endpoint: \"  http://x:1 \"\n"+
		"server: box\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false },
		func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	if len(opts.Servers) != 1 || opts.Servers[0].Name != "box" || opts.Servers[0].Endpoint != "http://x:1" {
		t.Fatalf("servers = %+v; want the one entry stored as {box http://x:1}", opts.Servers)
	}
	if opts.Endpoint != "http://x:1" {
		t.Errorf("endpoint = %q; want the trimmed endpoint — a padded one reaches the wire", opts.Endpoint)
	}
	if opts.HostAlias != "box" {
		t.Errorf("hostAlias = %q; want box — the footer calls the server by its canonical name", opts.HostAlias)
	}
}

// A `servers:` entry's `description:` is free text apogee never validates, so the only thing the
// decode does with it is what it does with the entry's other two canonical values: trim it. It has
// to, because nothing downstream would ever refuse the padding — the sentence travels straight into
// the orientation line the model picks a seat off and into the picker row beside the name (ADR 0069).
func TestApplyConfigTrimsAServerEntryDescription(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n"+
		"  - name: box\n    endpoint: http://x:1\n    description: \"  fast local 27B — search and edits  \"\n"+
		"server: box\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false },
		func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	if len(opts.Servers) != 1 {
		t.Fatalf("servers = %+v; want the one entry", opts.Servers)
	}
	if got, want := opts.Servers[0].Description, "fast local 27B — search and edits"; got != want {
		t.Errorf("description = %q; want the trimmed %q", got, want)
	}
}

// The three ways selection has no answer. Each is a hard error naming the config file and showing
// what to write — the permanent behaviour for the non-interactive drivers — and each carries the
// REASON that lets the TUI answer it by asking instead (ADR 0036 decisions 3, 4 and 7). The resolved
// opts must survive the refusal intact, because the pre-bound TUI asks with exactly that: the
// servers list it offers, and every other key the session runs on.
func TestApplyConfigStartupServerRefusals(t *testing.T) {
	t.Parallel()
	const list = "servers:\n  - name: laptop\n    endpoint: http://127.0.0.1:1111\n"
	tests := []struct {
		name       string
		configYAML string
		wantParts  []string
		wantStart  domain.PreboundStart
	}{
		{
			name:       "an empty list has nothing to start on",
			configYAML: "mode: plan\n",
			wantParts:  []string{"no servers are configured", "config.yaml", "servers:", "server: my-box"},
			wantStart:  domain.PreboundStart{Reason: domain.PreboundNoServers},
		},
		{
			name:       "a list with no choice recorded",
			configYAML: list,
			wantParts:  []string{"no startup server is chosen", "laptop", "--server"},
			wantStart:  domain.PreboundStart{Reason: domain.PreboundFirstBoot},
		},
		{
			name:       "a choice no entry carries",
			configYAML: list + "server: the-old-name\n",
			wantParts:  []string{`names "the-old-name"`, "configured: laptop", "--server"},
			wantStart:  domain.PreboundStart{Reason: domain.PreboundStaleChoice, Name: "the-old-name"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(tt.configYAML), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			// serverFlagBound as the root command sets it: these messages name `--server` as the
			// fix, and only a command that registers the flag may say so (see the remedy test).
			opts := Options{ConfigDir: home, Mode: "ask-before", ServerFlagBound: true}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if err == nil {
				t.Fatal("startup was allowed with no server to talk to")
			}
			for _, want := range tt.wantParts {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not mention %q: %v", want, err)
				}
			}
			var undetermined *StartupUndetermined
			if !errors.As(err, &undetermined) {
				t.Fatalf("the refusal is not a StartupUndetermined (%T); the TUI cannot tell it from "+
					"a config error it must print", err)
			}
			if undetermined.Start != tt.wantStart {
				t.Errorf("reason = %+v; want %+v", undetermined.Start, tt.wantStart)
			}
			// Resolution finished despite the refusal: the list to pick from is there, and so is
			// every other key. Nothing is bound, so the upstream fields are empty and the startup
			// is not the ephemeral one either.
			if len(opts.Servers) != strings.Count(tt.configYAML, "  - name:") {
				t.Errorf("opts.servers = %+v; want the file's list, resolved despite the refusal", opts.Servers)
			}
			if opts.Mode != "plan" && tt.configYAML == "mode: plan\n" {
				t.Errorf("opts.mode = %q; want the file's — the write-back must complete", opts.Mode)
			}
			if opts.Endpoint != "" || opts.APIKey != "" || opts.Model != "" || opts.HostAlias != "" {
				t.Errorf("an undetermined startup left upstream fields set: endpoint=%q key-set=%t model=%q alias=%q",
					opts.Endpoint, opts.APIKey != "", opts.Model, opts.HostAlias)
			}
			if opts.StartupEphemeral {
				t.Error("startupEphemeral = true; nothing was selected, so there is no row to synthesize")
			}
		})
	}
}

// The remedy a refusal offers has to be one the command printing it actually HAS. The root command
// and `apogee headless` register `--server` (their flag blocks); `apogee probe` — the one driver
// that PRINTS these refusals rather than asking a human and declares its flag surface without it —
// would send the user to a parser that rejects the flag if the message named it. Both name-shaped
// refusals are pinned, in both directions: what is offered, and what must not be.
func TestSelectStartupServerRemedyFollowsTheFlagSurface(t *testing.T) {
	t.Parallel()
	servers := []ServerEntry{{Name: "laptop", Endpoint: "http://127.0.0.1:1111"}}
	tests := []struct {
		name       string
		chosen     string
		serverFlag bool
		want       string
		unwanted   string
	}{
		{name: "nothing chosen, on a command with the flag", serverFlag: true,
			want: "--server <name>", unwanted: "APOGEE_SERVER"},
		{name: "nothing chosen, on a command without it",
			want: "APOGEE_SERVER=<name>", unwanted: "--server"},
		{name: "a stale name, on a command with the flag", chosen: "gone", serverFlag: true,
			want: "--server <name>", unwanted: "APOGEE_SERVER"},
		{name: "a stale name, on a command without it", chosen: "gone",
			want: "APOGEE_SERVER=<name>", unwanted: "--server"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := selectStartupServer(tt.chosen, servers, "/home/config.yaml", tt.serverFlag)
			if err == nil {
				t.Fatal("selection answered a question the config cannot answer")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("the refusal does not offer %q: %v", tt.want, err)
			}
			if strings.Contains(err.Error(), tt.unwanted) {
				t.Errorf("the refusal offers %q, which this command has no way to accept: %v", tt.unwanted, err)
			}
		})
	}
}

// The raw invocation overrides, end to end through ApplyConfig (ADR 0036 decision 6). An endpoint
// override builds an EPHEMERAL unnamed entry that wins over any recorded or flagged name and
// carries the key and hint overrides as its own fields; without one, those two overlay the
// selected entry's own fields and the list is still what says where the session talks.
func TestApplyConfigStartupOverrides(t *testing.T) {
	t.Parallel()
	const twoServers = "servers:\n" +
		"  - name: laptop\n    endpoint: http://127.0.0.1:1111\n    api-key: file-key\n    model: file-model\n" +
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n" +
		"server: laptop\n"

	tests := []struct {
		name          string
		configYAML    string
		flags         Options
		changed       map[string]bool
		env           map[string]string
		wantEndpoint  string
		wantAPIKey    string
		wantModel     string
		wantHostAlias string
	}{
		{
			name:          "APOGEE_ENDPOINT alone builds the ephemeral entry",
			configYAML:    twoServers,
			env:           map[string]string{EnvEndpoint: "http://rented:8080"},
			wantEndpoint:  "http://rented:8080",
			wantHostAlias: "rented",
		},
		{
			name:          "--endpoint beats APOGEE_ENDPOINT",
			configYAML:    twoServers,
			flags:         Options{Endpoint: "http://flag-box:1111"},
			changed:       map[string]bool{"endpoint": true},
			env:           map[string]string{EnvEndpoint: "http://env-box:1111"},
			wantEndpoint:  "http://flag-box:1111",
			wantHostAlias: "flag-box",
		},
		{
			name:       "the ephemeral entry carries the key and hint overrides",
			configYAML: twoServers,
			flags:      Options{Model: "flag-model"},
			changed:    map[string]bool{"model": true},
			env: map[string]string{
				EnvEndpoint: "http://rented:8080",
				EnvAPIKey:   "sk-rented",
				EnvModel:    "env-model",
			},
			wantEndpoint:  "http://rented:8080",
			wantAPIKey:    "sk-rented",
			wantModel:     "flag-model", // --model beats APOGEE_MODEL, per pair
			wantHostAlias: "rented",
		},
		{
			name:       "an endpoint override ignores server: and --server",
			configYAML: twoServers,
			flags:      Options{StartupServer: "workstation"},
			changed:    map[string]bool{"server": true},
			env:        map[string]string{EnvEndpoint: "http://rented:8080"},
			// Neither the recorded `laptop` nor the flagged `workstation`: the URL is the most
			// explicit thing the invocation said.
			wantEndpoint:  "http://rented:8080",
			wantHostAlias: "rented",
		},
		{
			name:          "an endpoint override rescues a config that lists nothing",
			configYAML:    "mode: plan\n",
			env:           map[string]string{EnvEndpoint: "http://rented:8080", EnvAPIKey: "sk-rented"},
			wantEndpoint:  "http://rented:8080",
			wantAPIKey:    "sk-rented",
			wantHostAlias: "rented",
		},
		{
			name:          "APOGEE_API_KEY overlays the selected entry's own key",
			configYAML:    twoServers,
			env:           map[string]string{EnvAPIKey: "sk-today"},
			wantEndpoint:  "http://127.0.0.1:1111",
			wantAPIKey:    "sk-today",
			wantModel:     "file-model",
			wantHostAlias: "laptop",
		},
		{
			name:          "--model overlays the selected entry's own hint",
			configYAML:    twoServers,
			flags:         Options{Model: "flag-model"},
			changed:       map[string]bool{"model": true},
			wantEndpoint:  "http://127.0.0.1:1111",
			wantAPIKey:    "file-key",
			wantModel:     "flag-model",
			wantHostAlias: "laptop",
		},
		{
			name:          "no override leaves the selected entry exactly as configured",
			configYAML:    twoServers,
			wantEndpoint:  "http://127.0.0.1:1111",
			wantAPIKey:    "file-key",
			wantModel:     "file-model",
			wantHostAlias: "laptop",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(tt.configYAML), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			opts := tt.flags
			opts.ConfigDir = home
			err := ApplyConfig(&opts, func(name string) bool { return tt.changed[name] },
				func(name string) string { return tt.env[name] }, os.ReadFile, noNotify)
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.Endpoint != tt.wantEndpoint {
				t.Errorf("endpoint = %q; want %q", opts.Endpoint, tt.wantEndpoint)
			}
			if opts.APIKey != tt.wantAPIKey {
				t.Errorf("apiKey = %q; want %q", opts.APIKey, tt.wantAPIKey)
			}
			if opts.Model != tt.wantModel {
				t.Errorf("model = %q; want %q", opts.Model, tt.wantModel)
			}
			if opts.HostAlias != tt.wantHostAlias {
				t.Errorf("hostAlias = %q; want %q", opts.HostAlias, tt.wantHostAlias)
			}
			// An override describes ONE run: it is never written back, so the file the run read
			// must come out of it byte-identical and the home must gain nothing.
			after, readErr := os.ReadFile(filepath.Join(home, "config.yaml"))
			if readErr != nil {
				t.Fatalf("re-read config: %v", readErr)
			}
			if string(after) != tt.configYAML {
				t.Errorf("ApplyConfig rewrote config.yaml:\n%s\nwant:\n%s", after, tt.configYAML)
			}
			assertHomeHoldsOnlyConfig(t, home, "an override run")
		})
	}
}

// The ephemeral entry is unnamed on purpose — namelessness is what keeps it out of the file — so
// the footer's alias comes from the endpoint's own host, and `server:` keeps naming what the FILE
// records (which is what the next run without the override starts on).
func TestApplyConfigEphemeralEntryIsUnnamed(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	opts := Options{ConfigDir: home}
	getenv := func(name string) string {
		if name == EnvEndpoint {
			return "http://rented.example:8080/v1"
		}
		return ""
	}
	if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.HostAlias != "rented.example" {
		t.Errorf("hostAlias = %q; want the endpoint host — an ephemeral entry has no name", opts.HostAlias)
	}
	if opts.StartupServer != testServerName {
		t.Errorf("startupServer = %q; want the file's %q — an override does not rewrite the record",
			opts.StartupServer, testServerName)
	}
	// And it is marked ephemeral, because nothing in `servers:` names it: the switch list has to
	// synthesize a row for it or the way back to this run's server would be lost.
	if !opts.StartupEphemeral {
		t.Error("startupEphemeral = false; want true — the run started on an override endpoint")
	}
	// And the entry itself carries the mark the bind hands the engine (domain.Config.ServerEphemeral).
	if !opts.StartupEntry.Ephemeral {
		t.Error("StartupEntry.Ephemeral = false; want true — the entry is the override's, in no file")
	}
}

// A configured entry is never marked ephemeral, whichever way it was selected — by `server:` or by
// `--server` — so the engine only calls a server ephemeral when no `servers:` entry names it.
func TestApplyConfigConfiguredEntryIsNotEphemeral(t *testing.T) {
	t.Parallel()
	const servers = "servers:\n" +
		"  - name: laptop\n    endpoint: http://127.0.0.1:1111\n" +
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n" +
		"server: laptop\n"
	tests := []struct {
		name    string
		changed func(string) bool
		server  string
	}{
		{name: "by server:", changed: func(string) bool { return false }},
		{name: "by --server", changed: func(name string) bool { return name == "server" }, server: "workstation"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, servers), StartupServer: tc.server}
			if err := ApplyConfig(&opts, tc.changed, func(string) string { return "" }, os.ReadFile,
				noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.StartupEntry.Name == "" {
				t.Fatal("no startup entry was selected")
			}
			if opts.StartupEntry.Ephemeral {
				t.Errorf("StartupEntry(%q).Ephemeral = true; want false — the entry is in servers:",
					opts.StartupEntry.Name)
			}
		})
	}
}

// And unnamed is not the same as unlabelled: the synthesized alias also names the switch row this
// run is offered under, so a host that happens to spell a configured entry's name is suffixed
// rather than left to collide with it. A host that collides with nothing keeps its bare form.
func TestApplyConfigEphemeralAliasAvoidsConfiguredName(t *testing.T) {
	t.Parallel()
	const servers = "servers:\n  - name: workstation\n    endpoint: http://workstation:1111\nserver: workstation\n"
	tests := []struct {
		name      string
		endpoint  string
		wantAlias string
	}{
		{
			name:      "host equal to a configured name is suffixed",
			endpoint:  "http://workstation:8080/v1",
			wantAlias: "workstation (endpoint)",
		},
		{
			name:      "host that collides with nothing stays bare",
			endpoint:  "http://rented.example:8080/v1",
			wantAlias: "rented.example",
		},
		{
			name:      "a case-only near-match is not a collision",
			endpoint:  "http://Workstation:8080/v1",
			wantAlias: "Workstation",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, servers)}
			getenv := func(name string) string {
				if name == EnvEndpoint {
					return tt.endpoint
				}
				return ""
			}
			if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.HostAlias != tt.wantAlias {
				t.Errorf("hostAlias = %q; want %q", opts.HostAlias, tt.wantAlias)
			}
		})
	}
}

// An explicitly-set flag speaks even when its value is empty: `--endpoint ""` says "nothing from
// the command line", and letting the variable slip back in underneath would make the flag mean
// the opposite of what was typed.
func TestResolveStartupOverridesEmptyFlagBeatsTheVariable(t *testing.T) {
	t.Parallel()
	got := resolveStartupOverrides(Options{},
		func(name string) bool { return name == "endpoint" },
		func(name string) string {
			if name == EnvEndpoint {
				return "http://env-box:1111"
			}
			return ""
		})
	if got.endpoint != "" {
		t.Errorf("endpoint = %q; want empty — the explicitly-set flag wins", got.endpoint)
	}
}

// The override table cannot half-describe a source, on TestRegistryRowInvariants'
// reasoning: every entry must read the variable it names and the flag it names, the three
// detached variables must each be bound exactly once, and no override name may collide with a
// registry row's — since ADR 0036 these names describe no config key, and an overlap would mean
// two resolvers fighting over one variable or flag.
func TestStartupOverrideSourcesBindTheDetachedNames(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, src := range startupOverrideSources {
		if src.envVar == "" {
			t.Error("a startup override names no environment variable, so nothing could set it")
		}
		if src.into == nil {
			t.Errorf("startup override %s has no projection, so resolution would drop it", src.envVar)
		}
		if (src.flagName == "") != (src.fromFlag == nil) {
			t.Errorf("startup override %s names flag %q but reads %v — a flag that is advertised "+
				"must be read, and one that is read must be advertised", src.envVar, src.flagName, src.fromFlag != nil)
		}
		seen[src.envVar] = true
		for _, row := range KeyRegistry {
			if row.EnvVar == src.envVar {
				t.Errorf("startup override %s is also registry row %q's variable", src.envVar, row.Path)
			}
			if src.flagName != "" && row.FlagName == src.flagName {
				t.Errorf("startup override --%s is also registry row %q's flag", src.flagName, row.Path)
			}
		}
	}
	for _, name := range []string{EnvEndpoint, EnvAPIKey, EnvModel} {
		if !seen[name] {
			t.Errorf("%s is named as a startup override but nothing reads it", name)
		}
	}
	if len(seen) != len(startupOverrideSources) {
		t.Errorf("startupOverrideSources binds %d entries over %d variables; one variable is bound twice",
			len(startupOverrideSources), len(seen))
	}

	// The other half of the claim — that the flags they name are really registered, so none
	// advertises a flag cobra would reject — belongs to the Driver that owns the flag set:
	// cmd/apogee's TestRootCommandRegistersTheStartupOverrideFlags walks StartupOverrideFlags
	// against its own root command.
	if got := StartupOverrideFlags(); len(got) == 0 {
		t.Error("StartupOverrideFlags names nothing, so the Driver-side guard checks nothing")
	}
}

// A config in the retired schema that CANNOT be folded for the user is refused with the block that
// replaces it, key by key: the decoder ignores keys fileConfig no longer has, so without the sniff
// a working endpoint would simply stop being read. Every case here has no endpoint: to move, so
// there is no entry to fold into — the configs the migration DOES rewrite are in
// configmigrate_test.go.
func TestApplyConfigRefusesTheRetiredKeys(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		wantParts  []string
	}{
		{
			name:       "api-key alone",
			configYAML: "api-key: sk-secret\n",
			wantParts:  []string{"retired top-level", "servers:", "api-key: sk-secret"},
		},
		{
			name:       "host-alias alone names the entry",
			configYAML: "host-alias: the-box\n",
			wantParts:  []string{"retired top-level", "- name: the-box", "server: the-box"},
		},
		{
			name:       "model alone",
			configYAML: "model: qwen\n",
			wantParts:  []string{"retired top-level", "model: qwen"},
		},
		{
			name:       "the quadruple without its endpoint",
			configYAML: "api-key: sk-secret\nhost-alias: the-box\nmodel: qwen\nmode: plan\n",
			wantParts: []string{
				"no endpoint:", "- name: the-box", "api-key: sk-secret", "model: qwen", "server: the-box",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(tt.configYAML), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if err == nil {
				t.Fatal("a config in the retired schema was accepted")
			}
			for _, want := range tt.wantParts {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not carry %q: %v", want, err)
				}
			}
		})
	}
}

// And the converse: a config in the new schema never trips the sniff, however much it says.
func TestApplyConfigNewSchemaDoesNotTripTheLegacySniff(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "mode: plan\nweb-search-endpoint: \"off\"\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, noNotify); err != nil {
		t.Fatalf("a new-schema config was refused: %v", err)
	}
	if opts.Endpoint != testServerEndpoint || opts.HostAlias != testServerName {
		t.Errorf("endpoint/alias = %q/%q; want the entry's %q/%q", opts.Endpoint, opts.HostAlias,
			testServerEndpoint, testServerName)
	}
}

// The api-key surface end-to-end through ApplyConfig. Since ADR 0036 the key belongs to the
// `servers:` entry the session starts on, not to a top-level key of its own: the selected entry's
// key is the one sent, and an entry that names none resolves empty — which is what makes a keyless
// local server behave exactly as it did before the key existed (no Authorization header).
func TestApplyConfigAPIKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		want       string
	}{
		{
			name:       "the selected entry's key",
			configYAML: "servers:\n  - name: box\n    endpoint: http://box:1111\n    api-key: box-secret\nserver: box\n",
			want:       "box-secret",
		},
		{
			name: "only the SELECTED entry's key is sent",
			configYAML: "servers:\n  - name: box\n    endpoint: http://box:1111\n    api-key: box-secret\n" +
				"  - name: other\n    endpoint: http://other:1111\nserver: other\n",
			want: "",
		},
		{
			name:       "an entry with no key → empty (no auth header)",
			configYAML: "servers:\n  - name: box\n    endpoint: http://box:1111\nserver: box\n",
			want:       "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, tt.configYAML)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.APIKey != tt.want {
				t.Errorf("opts.apiKey = %q; want %q", opts.APIKey, tt.want)
			}
		})
	}
}

// The auto-compact config block parses into opts.autoCompact (item 9): a file-only, default-true
// key, so an explicit `auto-compact: false` is the only way to turn the structural trigger off.
func TestApplyConfigAutoCompactOptOut(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "auto-compact: false\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.AutoCompact {
		t.Error("opts.autoCompact = true; want the file's explicit false to opt out")
	}
}

// The seven FLOOR-GUARD keys (ADR 0071), end to end and one case each: absent resolves TRUE — the
// floor is what a config that says nothing gets — and an explicit `<key>: false` is the only way to
// take a guard away, there being no flag and no environment variable for any of them. The seeded
// template is read as its own case because it ships the seven ACTIVE rather than commented, so a
// first run has to land on the same value an empty file does.
//
// The table names each key beside the Options field it owns, which is what catches an accessor
// writing its neighbour's field: six guards left at the default while the seventh moves is a claim
// no single-key case could make on its own.
func TestApplyConfigFloorGuardKeys(t *testing.T) {
	t.Parallel()
	guards := []struct {
		key  string
		read func(Options) bool
	}{
		{"tool-use-enforcer", func(o Options) bool { return o.ToolUseEnforcer }},
		{"empty-response-recovery", func(o Options) bool { return o.EmptyResponseRecovery }},
		{"tool-call-repair", func(o Options) bool { return o.ToolCallRepair }},
		{"tool-call-salvage", func(o Options) bool { return o.ToolCallSalvage }},
		{"tool-loop-breaker", func(o Options) bool { return o.ToolLoopBreaker }},
		{"tool-result-cap", func(o Options) bool { return o.ToolResultCap }},
		{"read-cache", func(o Options) bool { return o.ReadCache }},
	}

	resolve := func(t *testing.T, fileYAML string) Options {
		t.Helper()
		home := testConfigHome(t, "")
		writeConfigHome(t, home, fileYAML)
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false },
			func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		return opts
	}

	t.Run("a config that states nothing keeps the whole floor", func(t *testing.T) {
		t.Parallel()
		opts := resolve(t, "")
		for _, g := range guards {
			if !g.read(opts) {
				t.Errorf("%s resolved false with no key stated; want the floor's default true", g.key)
			}
		}
	})

	t.Run("the seeded template keeps the whole floor", func(t *testing.T) {
		t.Parallel()
		opts := resolve(t, string(defaultConfigYAML))
		for _, g := range guards {
			if !g.read(opts) {
				t.Errorf("%s resolved false from the shipped template; a first run must get the floor", g.key)
			}
		}
	})

	for _, off := range guards {
		t.Run("an explicit false takes away "+off.key, func(t *testing.T) {
			t.Parallel()
			opts := resolve(t, off.key+": false\n")
			for _, g := range guards {
				want := g.key != off.key
				if got := g.read(opts); got != want {
					t.Errorf("with %s: false stated, %s = %v; want %v", off.key, g.key, got, want)
				}
			}
		})
	}
}

// The auto-title config block parses into opts.autoTitle: a file-only, default-TRUE key, so the
// automatic session-naming call runs unless a config explicitly opts out. The seeded template is
// in the table because it is what a first run actually resolves — the key ships commented, so it
// must land on the same default as an empty file.
func TestApplyConfigAutoTitle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fileYAML string
		want     bool
	}{
		{name: "absent key ⇒ the default", want: true},
		{name: "an explicit false opts out", fileYAML: "auto-title: false\n", want: false},
		{name: "an explicit true is the default, said out loud", fileYAML: "auto-title: true\n", want: true},
		{name: "the seeded template resolves the default", fileYAML: string(defaultConfigYAML), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.fileYAML != "" {
				writeConfigHome(t, home, tt.fileYAML)
			}
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.AutoTitle != tt.want {
				t.Errorf("opts.autoTitle = %v; want %v", opts.AutoTitle, tt.want)
			}
		})
	}
}

// The server-stats key parses into opts.ServerStats: a file-only, default-ON switch (ADR 0085), so
// the per-server stats store records unless a config opts out. The YAML `on` / `off` spellings the
// ADR and the manual use land as the same two values `true` / `false` do.
func TestApplyConfigServerStats(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fileYAML string
		want     bool
	}{
		{name: "absent key ⇒ the default", want: true},
		{name: "an explicit false switches it off", fileYAML: "server-stats: false\n", want: false},
		{name: "off is the same as false", fileYAML: "server-stats: off\n", want: false},
		{name: "on is the same as true", fileYAML: "server-stats: on\n", want: true},
		{name: "the seeded template resolves the default", fileYAML: string(defaultConfigYAML), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.fileYAML != "" {
				writeConfigHome(t, home, tt.fileYAML)
			}
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.ServerStats != tt.want {
				t.Errorf("opts.ServerStats = %v; want %v", opts.ServerStats, tt.want)
			}
		})
	}
}

// The prompt-recall key parses into opts.PromptRecall: a file-only, default-ON switch, so sent
// prompts are kept for ↑ unless a config opts out, in either of YAML's spellings.
func TestApplyConfigPromptRecall(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fileYAML string
		want     bool
	}{
		{name: "absent key ⇒ the default", want: true},
		{name: "an explicit false switches it off", fileYAML: "prompt-recall: false\n", want: false},
		{name: "off is the same as false", fileYAML: "prompt-recall: off\n", want: false},
		{name: "on is the same as true", fileYAML: "prompt-recall: on\n", want: true},
		{name: "the seeded template resolves the default", fileYAML: string(defaultConfigYAML), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.fileYAML != "" {
				writeConfigHome(t, home, tt.fileYAML)
			}
			opts := Options{ConfigDir: home}

			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)

			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.PromptRecall != tt.want {
				t.Errorf("opts.PromptRecall = %v; want %v", opts.PromptRecall, tt.want)
			}
		})
	}
}

// The remember-model config block parses into opts.rememberModel: a file-only key in auto-title's
// shape, BUILT-IN default ON — absent ⇒ on, the value the starter template ships as an active line
// (ADR 0048, amended 2026-09-16), so a hand-written config that omits the key and a seeded one come
// back the same way, and an explicit `false` is the opt-out. The seeded template is in the table
// for the same reason it is in auto-title's: its active line has to reach opts rather than be read
// past, and a template that ever flipped the line away from the default would fail here first.
func TestApplyConfigRememberModel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fileYAML string
		want     bool
	}{
		{name: "absent key ⇒ on", want: true},
		{name: "an explicit true is the default, said out loud", fileYAML: "remember-model: true\n", want: true},
		{name: "an explicit false opts out", fileYAML: "remember-model: false\n", want: false},
		{name: "the seeded template ships it on", fileYAML: string(defaultConfigYAML), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.fileYAML != "" {
				writeConfigHome(t, home, tt.fileYAML)
			}
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.RememberModel != tt.want {
				t.Errorf("opts.rememberModel = %v; want %v", opts.RememberModel, tt.want)
			}
		})
	}
}

// `context-fill-notice` is a file-only pointer whose built-in default is OFF — auto-title's shape
// turned round — for ADR 0077's reason: the notice steers the model rather than correcting it, so it is
// not a Floor guard and ships off until bench evidence turns it on. The seeded template is in the
// table because it carries the key as an ACTIVE `false` line: a first run must come back off with
// the line read rather than read past, and a template that ever flipped the line would fail here
// before it shipped the notice on by default.
func TestApplyConfigContextFillNotice(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fileYAML string
		want     bool
	}{
		{name: "absent key ⇒ off", want: false},
		{name: "an explicit true opts in", fileYAML: "context-fill-notice: true\n", want: true},
		{name: "an explicit false is the default, said out loud", fileYAML: "context-fill-notice: false\n", want: false},
		{name: "the seeded template ships it off", fileYAML: string(defaultConfigYAML), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.fileYAML != "" {
				writeConfigHome(t, home, tt.fileYAML)
			}
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.ContextFillNotice != tt.want {
				t.Errorf("opts.ContextFillNotice = %v; want %v", opts.ContextFillNotice, tt.want)
			}
		})
	}
}

// Four of the five ship-off keys are context-fill-notice's shape: file-only pointers whose built-in
// default is OFF, model-facing behaviour above the Floor that ships off until a bench arm turns it
// on. The seeded template carries each as an ACTIVE `false` line, so a first run reads it off.
func TestApplyConfigShipOffKeys(t *testing.T) {
	t.Parallel()
	keys := []struct {
		key  string
		read func(Options) bool
	}{
		{key: "git-tools-need-repo", read: func(o Options) bool { return o.GitToolsNeedRepo }},
		{key: "empty-retry-ladder", read: func(o Options) bool { return o.EmptyRetryLadder }},
		{key: "first-write-nudge", read: func(o Options) bool { return o.FirstWriteNudge }},
		{key: "reasoning-off-after-stall", read: func(o Options) bool { return o.ReasoningOffAfterStall }},
	}
	for _, k := range keys {
		tests := []struct {
			name     string
			fileYAML string
			want     bool
		}{
			{name: "absent key ⇒ off", want: false},
			{name: "an explicit true opts in", fileYAML: k.key + ": true\n", want: true},
			{name: "an explicit false stays off", fileYAML: k.key + ": false\n", want: false},
			{name: "the seeded template ships it off", fileYAML: string(defaultConfigYAML), want: false},
		}
		for _, tt := range tests {
			t.Run(k.key+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				home := testConfigHome(t, "")
				if tt.fileYAML != "" {
					writeConfigHome(t, home, tt.fileYAML)
				}
				opts := Options{ConfigDir: home}
				if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
					t.Fatalf("ApplyConfig: %v", err)
				}
				if got := k.read(opts); got != tt.want {
					t.Errorf("%s = %v; want %v", k.key, got, tt.want)
				}
			})
		}
	}
}

// `stable-system-message` resolves to `auto` when a file leaves it out, takes `auto` and every
// boolean spelling a plain bool key takes, as it did while it was one, and refuses the rest at the load.
func TestApplyConfigStableSystemMessage(t *testing.T) {
	t.Parallel()
	resolve := func(t *testing.T, fileYAML string) (Options, error) {
		t.Helper()
		home := testConfigHome(t, "")
		if fileYAML != "" {
			writeConfigHome(t, home, fileYAML)
		}
		opts := Options{ConfigDir: home}
		err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
		return opts, err
	}
	accepted := map[string]domain.StableSystemMode{
		"":                              domain.StableSystemAuto,
		string(defaultConfigYAML):       domain.StableSystemAuto,
		"stable-system-message:\n":      domain.StableSystemAuto,
		"stable-system-message: null\n": domain.StableSystemAuto,
	}
	for value, want := range map[string]domain.StableSystemMode{
		"auto": domain.StableSystemAuto, "Auto": domain.StableSystemAuto, `"auto"`: domain.StableSystemAuto,
		"true": domain.StableSystemOn, "True": domain.StableSystemOn, "TRUE": domain.StableSystemOn,
		"on": domain.StableSystemOn, "On": domain.StableSystemOn, "yes": domain.StableSystemOn, "y": domain.StableSystemOn,
		"false": domain.StableSystemOff, "False": domain.StableSystemOff, "FALSE": domain.StableSystemOff,
		"off": domain.StableSystemOff, "OFF": domain.StableSystemOff, "no": domain.StableSystemOff, "n": domain.StableSystemOff,
	} {
		accepted["stable-system-message: "+value+"\n"] = want
	}
	for file, want := range accepted {
		opts, err := resolve(t, file)
		if err != nil {
			t.Errorf("file %.60q: %v", file, err)
			continue
		}
		if opts.StableSystemMessage != want {
			t.Errorf("file %.60q resolves %q; want %q", file, opts.StableSystemMessage, want)
		}
	}
	for _, value := range []string{"local", "1", "[true]", "{on: true}"} {
		if _, err := resolve(t, "stable-system-message: "+value+"\n"); err == nil || !strings.Contains(err.Error(), "stable-system-message") {
			t.Errorf("value %s: err = %v; want a refusal naming the key", value, err)
		}
	}
}

// The `step-budget-notice` key is retired: the step-budget notice is structural for every delegate
// (ADR 0077, 2026-09-19 addendum), so the starter template no longer seeds the key, and there is no
// registry row for a `/settings` pane to show. A home config still carrying it is the loader's
// concern (unknownkeys_test.go), not the template's.
func TestStepBudgetNoticeKeyIsRetired(t *testing.T) {
	t.Parallel()
	if strings.Contains(string(defaultConfigYAML), "step-budget-notice") {
		t.Error("the starter template still spells `step-budget-notice`; the switch is retired")
	}
	if _, ok := LookupKey("step-budget-notice"); ok {
		t.Error("LookupKey(\"step-budget-notice\") found a registry row; the switch is retired")
	}
}

// The context-window config block parses into opts.contextWindow (item 3): a file-only key (no
// flag/env). This proves the config-file surface lands in opts; the downstream opts →
// ContextConfig.MaxContextTokens threading (which the Budget, Compaction and Pruning bind against) is
// pinned separately by TestRunRootThreadsContextWindow in wire_boot_test.go.
func TestApplyConfigContextWindow(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "context-window: 65536\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.ContextWindow != 65536 {
		t.Errorf("opts.contextWindow = %d; want the file's explicit 65536", opts.ContextWindow)
	}
}

// A `context-window:` value that is not a whole, non-negative token count is refused when the file
// LOADS (TokenCount) instead of being floored to a window nobody wrote: yaml.v3 decodes `3.5` into
// a plain int as 3, and applyFile then dropped it for being ≤ 0, so a typo cost the pin in silence.
// Both scopes that carry the key decode through the type, so every case runs twice — once on the
// top-level key, once on a `servers:` entry's own.
//
// The `!!float` rows are the deliberate part of this: a whole number written `65536.0` or `1e3`
// loaded before the type existed and does not now, because the decoder cannot tell either of them
// from `3.5` without refusing the tag. The `!!int` spellings yaml.v3 already accepts — hex here,
// and underscores, octal and a leading `+` with it — keep loading, which is why the value is
// decoded through the node rather than parsed off its text.
func TestApplyConfigContextWindowRefusesAFractionOrANegative(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		value   string
		want    int      // the pin both scopes carry when the file loads
		wantErr []string // non-empty ⇒ the load is refused, and the error says all of these
	}{
		{name: "a whole count pins the window", value: "65536", want: 65536},
		{name: "an explicit 0 leaves the window unpinned", value: "0", want: 0},
		{name: "hex is a whole count too", value: "0x10000", want: 65536},
		{
			name:    "a fraction is refused rather than truncated",
			value:   "3.5",
			wantErr: []string{"context-window", "0 or more"},
		},
		{
			name:    "a whole number written as a float is refused with it",
			value:   "1e3",
			wantErr: []string{"context-window", "0 or more"},
		},
		{
			name:    "a negative pin is refused",
			value:   "-1",
			wantErr: []string{"context-window", "0 or more"},
		},
		{
			name:    "a word that is no count at all is refused",
			value:   "lots",
			wantErr: []string{"context-window", "0 or more"},
		},
	}
	scopes := []struct {
		name string
		file func(value string) string
		got  func(o Options) int
	}{
		{
			name: "the top-level key",
			file: func(value string) string { return "context-window: " + value + "\n" },
			got:  func(o Options) int { return o.ContextWindow },
		},
		{
			name: "a servers: entry's own pin",
			file: func(value string) string {
				return "server: box\nservers:\n  - name: box\n    endpoint: http://one:1111\n" +
					"    context-window: " + value + "\n"
			},
			got: func(o Options) int { return int(o.Servers[0].ContextWindow) },
		},
	}
	for _, tt := range tests {
		for _, scope := range scopes {
			t.Run(tt.name+" — "+scope.name, func(t *testing.T) {
				t.Parallel()

				home := testConfigHome(t, "")
				writeConfigHome(t, home, scope.file(tt.value))
				opts := Options{ConfigDir: home}

				err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
					os.ReadFile, noNotify)

				if len(tt.wantErr) == 0 {
					if err != nil {
						t.Fatalf("ApplyConfig: %v; want context-window: %s accepted", err, tt.value)
					}
					if got := scope.got(opts); got != tt.want {
						t.Errorf("context-window = %d; want the file's %s read as %d", got, tt.value, tt.want)
					}
					return
				}
				if err == nil {
					t.Fatalf("ApplyConfig = nil error; want context-window: %s refused at load", tt.value)
				}
				for _, want := range tt.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q; want it to contain %q", err, want)
					}
				}
			})
		}
	}
}

// Every other count key — top-level, and a servers: entry's own three — gets context-window's decode
// guard through WholeCount: a value yaml.v3 would truncate into the int — a fraction, or a whole
// number written as a float — is a load error naming the value, never a bound nobody wrote. Every `!!int` spelling still loads, and
// the sign is not WholeCount's to judge (each key's own validator keeps that, pinned elsewhere).
func TestApplyConfigCountKeysRefuseAFraction(t *testing.T) {
	t.Parallel()
	keys := []struct {
		key  string
		file func(value string) string
		got  func(o Options) int
	}{
		{"delegate-max-steps", topLevelKey("delegate-max-steps"), func(o Options) int { return o.DelegateMaxSteps }},
		{"delegate-fanout-rounds", topLevelKey("delegate-fanout-rounds"),
			func(o Options) int { return o.DelegateFanOutRounds }},
		{"delegate-max-tokens", topLevelKey("delegate-max-tokens"), func(o Options) int { return o.DelegateMaxTokens }},
		{"delegate-max-depth", topLevelKey("delegate-max-depth"), func(o Options) int { return o.DelegateMaxDepth }},
		{"re-stream-budget", topLevelKey("re-stream-budget"), func(o Options) int { return o.RestreamBudget }},
		{"workflow-retries", topLevelKey("workflow-retries"), func(o Options) int { return o.WorkflowRetries }},
		{"workflow-continuations", topLevelKey("workflow-continuations"),
			func(o Options) int { return o.WorkflowContinuations }},
		{"working-window", topLevelKey("working-window"), func(o Options) int { return o.WorkingWindow }},
		{
			"sessions.max-count",
			func(value string) string { return "sessions:\n  max-count: " + value + "\n" },
			func(o Options) int { return o.Sessions.MaxCount },
		},
		{
			"ui.tools-fold-over",
			func(value string) string { return "ui:\n  tools-fold-over: " + value + "\n" },
			func(o Options) int { return o.UI.ToolsFoldOver },
		},
		{"a servers: entry's parallel-agents", serverEntryKey("parallel-agents"),
			func(o Options) int { return int(o.Servers[0].ParallelAgents) }},
		{"a servers: entry's working-window", serverEntryKey("working-window"),
			func(o Options) int { return int(o.Servers[0].WorkingWindow) }},
		{"a servers: entry's max-output-tokens", serverEntryKey("max-output-tokens"),
			func(o Options) int { return int(o.Servers[0].MaxOutputTokens) }},
	}
	tests := []struct {
		name  string
		value string
		want  int  // the count the key resolves to when the file loads
		fails bool // the load is refused, naming the value as written
	}{
		{name: "a whole count loads", value: "7", want: 7},
		{name: "hex is a whole count too", value: "0x10", want: 16},
		{name: "a fraction is refused rather than truncated", value: "2.5", fails: true},
		{name: "a whole number written with a decimal point is refused", value: "32000.0", fails: true},
		{name: "a whole number written with an exponent is refused", value: "1e3", fails: true},
		{name: "a word that is no count at all is refused", value: "lots", fails: true},
	}
	for _, k := range keys {
		for _, tt := range tests {
			t.Run(k.key+" — "+tt.name, func(t *testing.T) {
				t.Parallel()

				home := testConfigHome(t, "")
				writeConfigHome(t, home, k.file(tt.value))
				opts := Options{ConfigDir: home}

				err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
					os.ReadFile, noNotify)

				if !tt.fails {
					if err != nil {
						t.Fatalf("ApplyConfig: %v; want %s: %s accepted", err, k.key, tt.value)
					}
					if got := k.got(opts); got != tt.want {
						t.Errorf("%s = %d; want the file's %s read as %d", k.key, got, tt.value, tt.want)
					}
					return
				}
				if err == nil {
					t.Fatalf("ApplyConfig = nil error (%s = %d); want %s: %s refused at load",
						k.key, k.got(opts), k.key, tt.value)
				}
				for _, want := range []string{fmt.Sprintf("%q", tt.value), "whole number"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q; want it to contain %q", err, want)
					}
				}
			})
		}
	}
}

// The six count keys whose 0 is a value of its own refuse a negative count at the load, naming the
// key and the value as written, rather than resolving it to the default — a bound that quietly
// became the default would leave the file reading as configured under a limit nobody set. A 0 and
// an absent key resolve exactly as they always have: each key's own 0 meaning (unbounded, no
// ceiling, never, the whole window) and its built-in default.
func TestApplyConfigCountKeysRefuseANegative(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		key        string
		got        func(o Options) int
		wantZero   int
		wantAbsent int
	}{
		{"delegate-max-steps", func(o Options) int { return o.DelegateMaxSteps }, 0, 80},
		{"delegate-fanout-rounds", func(o Options) int { return o.DelegateFanOutRounds }, 0, 2},
		{"delegate-max-tokens", func(o Options) int { return o.DelegateMaxTokens }, 0, 20_000_000},
		{"workflow-retries", func(o Options) int { return o.WorkflowRetries }, 0, 1},
		{"workflow-continuations", func(o Options) int { return o.WorkflowContinuations }, 0, 2},
		{"working-window", func(o Options) int { return o.WorkingWindow }, 0, 0},
	} {
		for _, c := range []struct {
			name    string
			file    string
			want    int
			refused bool
		}{
			{name: "a negative count is refused", file: tt.key + ": -1\n", refused: true},
			{name: "a 0 resolves as before", file: tt.key + ": 0\n", want: tt.wantZero},
			{name: "an absent key resolves as before", file: "", want: tt.wantAbsent},
		} {
			t.Run(tt.key+" — "+c.name, func(t *testing.T) {
				t.Parallel()
				home := testConfigHome(t, "")
				writeConfigHome(t, home, c.file)
				opts := Options{ConfigDir: home}

				err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
					os.ReadFile, noNotify)

				if c.refused {
					if err == nil {
						t.Fatalf("ApplyConfig = nil error (%s = %d); want %s: -1 refused at load", tt.key, tt.got(opts), tt.key)
					}
					for _, want := range []string{tt.key, `"-1"`} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("error = %q; want it to contain %q", err, want)
						}
					}
					return
				}
				if err != nil {
					t.Fatalf("ApplyConfig: %v", err)
				}
				if got := tt.got(opts); got != c.want {
					t.Errorf("%s = %d; want %d", tt.key, got, c.want)
				}
			})
		}
	}
}

// topLevelKey is the file text that sets one top-level key to a value, as written.
func topLevelKey(key string) func(value string) string {
	return func(value string) string { return key + ": " + value + "\n" }
}

// serverEntryKey is the file text that sets one key of the only `servers:` entry to a value, as
// written — the entry the session starts on, so the load reaches the entry-level validation too.
func serverEntryKey(key string) func(value string) string {
	return func(value string) string {
		return "server: box\nservers:\n  - name: box\n    endpoint: http://one:1111\n" +
			"    " + key + ": " + value + "\n"
	}
}

// WholeCount judges the tag and nothing else: every `!!int` spelling decodes, a negative one
// included (the sign is each key's own validator's), and every other scalar or node is refused.
func TestWholeCountDecodesOnlyAWholeNumber(t *testing.T) {
	t.Parallel()
	tests := []struct {
		text    string
		want    WholeCount
		refused bool
	}{
		{text: "12", want: 12},
		{text: "-3", want: -3},
		{text: "1_000", want: 1000},
		{text: "+5", want: 5},
		{text: "2.5", refused: true},
		{text: "32000.0", refused: true},
		{text: "1e3", refused: true},
		{text: `"12"`, refused: true},
		{text: "true", refused: true},
		{text: "99999999999999999999", refused: true},
		{text: "[1, 2]", refused: true},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			t.Parallel()
			var got struct {
				N WholeCount `yaml:"n"`
			}
			err := yaml.Unmarshal([]byte("n: "+tt.text+"\n"), &got)
			if tt.refused {
				if err == nil || !strings.Contains(err.Error(), "whole number") {
					t.Errorf("decode of n: %s = (%d, %v); want the whole-number refusal", tt.text, got.N, err)
				}
				return
			}
			if err != nil || got.N != tt.want {
				t.Errorf("decode of n: %s = (%d, %v); want %d", tt.text, got.N, err, tt.want)
			}
		})
	}
}

// The delegate-max-steps key parses into opts.delegateMaxSteps: a file-only key (no flag/env),
// like the context-window pin above it. Three states, because a pointer on disk is what makes the
// third one reachable — a stated bound, an absent key resolving to the built-in default, and an
// explicit 0 that stays 0 because "unbounded" is a value here rather than the absence of one. The
// downstream opts → Config.Delegation.MaxSteps threading is the composition root's, pinned by
// TestBootConfigCarriesTheDelegateStepCap in wire_boot_test.go.
func TestApplyConfigDelegateMaxSteps(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		file string
		want int
	}{
		{"a stated bound", "delegate-max-steps: 12\n", 12},
		{"an absent key takes the built-in default", "", defaultDelegateMaxSteps},
		{"an explicit 0 is unbounded, not absent", "delegate-max-steps: 0\n", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.DelegateMaxSteps != tt.want {
				t.Errorf("opts.delegateMaxSteps = %d; want %d", opts.DelegateMaxSteps, tt.want)
			}
		})
	}
}

// The delegate-fanout-rounds key parses into opts.delegateFanOutRounds on delegate-max-steps's
// footing: a file-only key (no flag/env), a pointer on disk, and the same three states — a stated
// round count, an absent key resolving to the built-in default, and an explicit 0 that stays 0
// because "no ceiling" is a value here rather than the absence of one. The downstream opts →
// Config.Delegation.FanOutRounds threading is the composition root's, pinned by
// TestBootConfigCarriesTheDelegateFanOutRounds in wire_boot_test.go.
func TestApplyConfigDelegateFanOutRounds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		file string
		want int
	}{
		{"a stated round count", "delegate-fanout-rounds: 3\n", 3},
		{"an absent key takes the built-in default", "", defaultDelegateFanOutRounds},
		{"an explicit 0 is no ceiling, not absent", "delegate-fanout-rounds: 0\n", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.DelegateFanOutRounds != tt.want {
				t.Errorf("opts.delegateFanOutRounds = %d; want %d", opts.DelegateFanOutRounds, tt.want)
			}
		})
	}
}

// The delegate-max-depth key parses into opts.DelegateMaxDepth: a file-only key (no flag/env)
// beside the step cap above. Unlike that cap it has no "off" spelling — the bound is at least 1 —
// so an absent key resolves to the built-in 1, while a 0 or a negative value on disk is refused at
// the load in the row's own sentence (TestDelegateMaxDepthSettingKeyValidator's), never resolved as
// absent. The opts → Config.Delegation.MaxDepth threading is the composition root's.
func TestApplyConfigDelegateMaxDepth(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		file    string
		want    int
		refused bool
	}{
		{name: "a stated bound", file: "delegate-max-depth: 2\n", want: 2},
		{name: "an absent key takes the built-in default", file: "", want: defaultDelegateMaxDepth},
		{name: "a 0 is refused naming the key", file: "delegate-max-depth: 0\n", refused: true},
		{name: "a negative bound is refused naming the key", file: "delegate-max-depth: -1\n", refused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if tt.refused {
				if err == nil || !strings.Contains(err.Error(), "delegate-max-depth") {
					t.Fatalf("ApplyConfig error = %v; want a refusal naming delegate-max-depth", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.DelegateMaxDepth != tt.want {
				t.Errorf("opts.DelegateMaxDepth = %d; want %d", opts.DelegateMaxDepth, tt.want)
			}
		})
	}
}

// TestDelegateMaxDepthSettingKeyValidator pins the one refusal the depth bound has: a value below
// 1 is refused with the reason spelled, and the default and a deeper bound are both writable.
func TestDelegateMaxDepthSettingKeyValidator(t *testing.T) {
	t.Parallel()
	row, ok := LookupKey("delegate-max-depth")
	if !ok || row.Validate == nil {
		t.Fatal("delegate-max-depth has no validate hook")
	}
	for _, value := range []string{"1", "2"} {
		if err := row.Validate(value); err != nil {
			t.Errorf("validate delegate-max-depth = %q: %v; want it accepted", value, err)
		}
	}
	for _, value := range []string{"0", "-1", "deep"} {
		err := row.Validate(value)
		if err == nil {
			t.Errorf("validate delegate-max-depth = %q: want a refusal", value)
			continue
		}
		if !strings.Contains(err.Error(), "delegate-max-depth") || !strings.Contains(err.Error(), "must be at least 1") {
			t.Errorf("error = %v, want it to name the key and say the bound is at least 1", err)
		}
	}
}

// The delegate-max-tokens key parses into opts.delegateMaxTokens on delegate-max-steps's footing: a
// file-only key, a pointer on disk so an explicit 0 — the documented "unbounded" — survives as 0,
// and an absent key resolving to the built-in twenty million.
func TestApplyConfigDelegateMaxTokens(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		file string
		want int
	}{
		{"a stated budget", "delegate-max-tokens: 5000000\n", 5_000_000},
		{"an absent key takes the built-in default", "", defaultDelegateMaxTokens},
		{"an explicit 0 is unbounded", "delegate-max-tokens: 0\n", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.DelegateMaxTokens != tt.want {
				t.Errorf("opts.delegateMaxTokens = %d; want %d", opts.DelegateMaxTokens, tt.want)
			}
		})
	}
}

// The delegate-timeout key parses into opts.delegateTimeout as a DURATION, `ui.stall-after`'s
// posture: the file's text is read once, an absent key resolves to the built-in 2h, an explicit 0
// is unbounded, and text no duration can be made of — or a negative one — is a startup error that
// names the key and quotes the value as written, rather than a bound that quietly resolved to the
// default.
func TestApplyConfigDelegateTimeout(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		file    string
		want    time.Duration
		wantErr string
	}{
		{name: "a stated limit", file: "delegate-timeout: 30m\n", want: 30 * time.Minute},
		{name: "an absent key takes the built-in default", file: "", want: defaultDelegateTimeout},
		{name: "an explicit 0 is unbounded", file: "delegate-timeout: 0\n", want: 0},
		{name: "text that is no duration is refused", file: "delegate-timeout: soon\n", wantErr: `invalid delegate-timeout "soon"`},
		{name: "a negative limit is refused", file: "delegate-timeout: -5m\n", wantErr: "invalid delegate-timeout -5m0s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ApplyConfig error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.DelegateTimeout != tt.want {
				t.Errorf("opts.delegateTimeout = %s; want %s", opts.DelegateTimeout, tt.want)
			}
		})
	}
}

// The stream-idle-timeout key parses into opts.streamIdleTimeout as a DURATION, delegate-timeout's
// posture: an absent key resolves to the built-in 10m, an explicit 0 is disabled — the stream then
// waits for as long as the server takes — and text no duration can be made of, or a negative one,
// is a startup error that names the key and quotes the value as written, rather than a silence
// bound that quietly resolved to the default. The opts → Config.StreamIdleTimeout threading is
// the composition root's, pinned by TestBootConfigCarriesTheStreamIdleTimeout in wire_boot_test.go.
func TestApplyConfigStreamIdleTimeout(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		file    string
		want    time.Duration
		wantErr string
	}{
		{name: "a stated bound", file: "stream-idle-timeout: 30s\n", want: 30 * time.Second},
		{name: "an absent key takes the built-in default", file: "", want: defaultStreamIdleTimeout},
		{name: "an explicit 0 is disabled", file: "stream-idle-timeout: 0\n", want: 0},
		{name: "text that is no duration is refused", file: "stream-idle-timeout: soon\n", wantErr: `invalid stream-idle-timeout "soon"`},
		{name: "a negative bound is refused", file: "stream-idle-timeout: -5m\n", wantErr: "invalid stream-idle-timeout -5m0s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ApplyConfig error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.StreamIdleTimeout != tt.want {
				t.Errorf("opts.streamIdleTimeout = %s; want %s", opts.StreamIdleTimeout, tt.want)
			}
		})
	}
}

// The re-stream-budget key parses into opts.restreamBudget as a COUNT, delegate-fanout-rounds's
// posture: an absent key resolves to the built-in 3, an explicit 0 lands as 0 — "never re-stream",
// a value and not "unset" — and a negative one is a startup error naming the key, rather than a
// budget that quietly resolved to the default. The opts → Config.RestreamBudget threading is the
// composition root's, pinned by TestBootConfigCarriesTheRestreamBudget in wire_boot_test.go.
func TestApplyConfigRestreamBudget(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		file    string
		want    int
		wantErr string
	}{
		{name: "a stated budget", file: "re-stream-budget: 1\n", want: 1},
		{name: "an absent key takes the built-in default", file: "", want: defaultRestreamBudget},
		{name: "an explicit 0 lands as 0, never re-stream", file: "re-stream-budget: 0\n", want: 0},
		{name: "a negative budget is refused", file: "re-stream-budget: -1\n", wantErr: `invalid re-stream-budget "-1"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ApplyConfig error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.RestreamBudget != tt.want {
				t.Errorf("opts.restreamBudget = %d; want %d", opts.RestreamBudget, tt.want)
			}
		})
	}
}

// The three workflow keys parse off the file the way the engine will read them: each count lands as
// written, an absent key takes the engine's own default, an explicit 0 is a value (no second chance)
// rather than "unset", and a negative count is refused at the load naming the key (the rows are
// file-only, so the rows' own parse refuses it, not a settings hook). `workflow-wake:` takes its
// two words only — `off` lands as off, while a YAML `true`, which a *bool field would have taken, is
// refused rather than read as a switch the key does not spell. The opts → Config.Workflow threading
// is the composition root's (projectConfig).
func TestApplyConfigWorkflowKeys(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name              string
		file              string
		wantRetries       int
		wantContinuations int
		wantWake          bool
		wantErr           string
	}{
		{name: "absent keys take the defaults", file: "",
			wantRetries: 1, wantContinuations: 2, wantWake: true},
		{name: "stated values land", file: "workflow-retries: 3\nworkflow-continuations: 5\nworkflow-wake: off\n",
			wantRetries: 3, wantContinuations: 5, wantWake: false},
		{name: "an explicit 0 is no second chance, not absent",
			file:        "workflow-retries: 0\nworkflow-continuations: 0\nworkflow-wake: on\n",
			wantRetries: 0, wantContinuations: 0, wantWake: true},
		{name: "a negative count is refused naming the key", file: "workflow-retries: -1\nworkflow-continuations: -2\n",
			wantErr: `apogee: invalid workflow-retries "-1": want a count of 0 or more`},
		{name: "a YAML true is not a wake word", file: "workflow-wake: true\n",
			wantErr: `workflow-wake is one of on, off, not "true"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ApplyConfig error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.WorkflowRetries != tt.wantRetries {
				t.Errorf("opts.WorkflowRetries = %d; want %d", opts.WorkflowRetries, tt.wantRetries)
			}
			if opts.WorkflowContinuations != tt.wantContinuations {
				t.Errorf("opts.WorkflowContinuations = %d; want %d", opts.WorkflowContinuations, tt.wantContinuations)
			}
			if opts.WorkflowWake != tt.wantWake {
				t.Errorf("opts.WorkflowWake = %v; want %v", opts.WorkflowWake, tt.wantWake)
			}
		})
	}
}

// The file pass refuses through the registry rows: a string-spelled key whose value the row's Set
// admits nothing of is refused at the pass itself, so startup (ApplyConfig) and a live re-read of
// the same file (LoadFileConfig — every `/settings` apply under a running session) refuse it in
// ONE sentence, the row's own. Before the pass carried the refusal, the live re-read resolved the
// bad value to the key's default in silence, while startup refused it.
func TestFilePassRefusesThroughTheRows(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		file     string
		wantErr  string
		wantPath string
	}{
		{name: "delegate-timeout", file: "delegate-timeout: 5x\n", wantErr: `apogee: invalid delegate-timeout "5x": want a length of time like 2h or 30m, or 0 to let a delegation run unbounded`},
		{name: "stream-idle-timeout", file: "stream-idle-timeout: 5x\n", wantErr: `apogee: invalid stream-idle-timeout "5x": want a length of time like 10m or 30s, or 0 to wait for as long as the server takes`},
		{name: "delegate-max-depth", file: "delegate-max-depth: 0\n", wantErr: `apogee: invalid delegate-max-depth "0": must be at least 1 (1 is the default: the session delegates, its delegates do not)`},
		{name: "re-stream-budget", file: "re-stream-budget: -1\n", wantErr: `apogee: invalid re-stream-budget "-1": want a count of 0 or more (0 never re-streams; 3 is the default)`},
		{name: "workflow-retries", file: "workflow-retries: -1\n", wantErr: `apogee: invalid workflow-retries "-1": want a count of 0 or more (0 never restarts an item; 1 is the default)`},
		{name: "workflow-continuations", file: "workflow-continuations: -1\n", wantErr: `apogee: invalid workflow-continuations "-1": want a count of 0 or more (0 never continues a capped sub-agent; 2 is the default)`},
		{name: "workflow-wake", file: "workflow-wake: maybe\n", wantErr: `apogee: workflow-wake is one of on, off, not "maybe"`},
		{name: "headless-max-turns", file: "headless-max-turns: -1\n", wantErr: `apogee: invalid headless-max-turns "-1": want a Turn count of 0 or more (0, the default, sets no Turn budget)`},
		{name: "headless-max-wall-time", file: "headless-max-wall-time: 5x\n", wantErr: `apogee: invalid headless-max-wall-time "5x": want a length of time like 90m or 2h, or 0 to set no wall-time budget`},
		{name: "cursor-shape", file: "cursor-shape: sideways\n", wantErr: `apogee: invalid cursor-shape: unknown cursor shape "sideways" (known shapes: block, underline, bar)`},
		{name: "sub-agents-context", file: "sub-agents-context: maybe\n", wantErr: `apogee: sub-agents-context is one of off, on, not "maybe"`},
		{name: "sub-agents-choice", file: "sub-agents-choice: banana\n", wantErr: `apogee: invalid sub-agents-choice: "banana" — it takes "fixed" (the sub-agents-server: key alone picks where a delegation runs) or "model" (the top-level model may say run_on per delegation)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, tt.file)

			opts := Options{ConfigDir: home}
			startupErr := ApplyConfig(&opts, func(string) bool { return false },
				func(string) string { return "" }, os.ReadFile, noNotify)
			_, liveErr := LoadFileConfig(FilePath(home), os.ReadFile, noNotify)

			if startupErr == nil || startupErr.Error() != tt.wantErr {
				t.Fatalf("ApplyConfig error = %v, want the row's whole sentence %q", startupErr, tt.wantErr)
			}
			if liveErr == nil || liveErr.Error() != startupErr.Error() {
				t.Fatalf("LoadFileConfig error = %v, want the startup sentence %q", liveErr, startupErr)
			}
		})
	}
}

// The headless budgets are opt-in: a file that leaves them out, and one that writes `0`, both resolve
// to no budget. A value that is no count or no length of time, or a negative one, is refused before
// any run could start — from the file and from the variable alike — in a sentence naming the key,
// rather than read as "no budget", which would let run on a supervised job somebody meant to bound.
// The flag layer is headless's own to judge (applyFlags copies a flag unjudged), so it is pinned in
// cmd/apogee.
func TestHeadlessBudgetsResolveOrRefuse(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"", "headless-max-turns: 0\nheadless-max-wall-time: 0\n"} {
		home := testConfigHome(t, file)
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false },
			func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig over %q: %v", file, err)
		}
		if opts.HeadlessMaxTurns != 0 || opts.HeadlessMaxWallTime != 0 {
			t.Errorf("file %q: budgets = %d turns, %s; want 0 and 0s (no budget)", file,
				opts.HeadlessMaxTurns, opts.HeadlessMaxWallTime)
		}
	}

	for _, tt := range []struct {
		key, envVar string
		values      []string
	}{
		{"headless-max-turns", "APOGEE_HEADLESS_MAX_TURNS", []string{"-1", "abc", "5x"}},
		{"headless-max-wall-time", "APOGEE_HEADLESS_MAX_WALL_TIME", []string{"-5m", "abc", "5x"}},
	} {
		for _, value := range tt.values {
			t.Run(tt.key+"="+value, func(t *testing.T) {
				t.Parallel()
				env := map[string]string{tt.envVar: value}
				var o Options
				mustApplyFile(t, &o, fileConfig{})
				err := applyEnv(&o, func(name string) string { return env[name] })
				if err == nil || !strings.Contains(err.Error(), tt.envVar) || !strings.Contains(err.Error(), tt.key) {
					t.Errorf("%s=%s: error = %v; want a refusal naming %s and %s", tt.envVar, value, err,
						tt.envVar, tt.key)
				}

				_, err = LoadFileConfig("config.yaml", func(string) ([]byte, error) {
					return []byte(tt.key + ": " + value + "\n"), nil
				}, noNotify)
				if err == nil || !strings.Contains(err.Error(), value) {
					t.Errorf("file %s: %s: error = %v; want a refusal quoting the value", tt.key, value, err)
				}
			})
		}
	}
}

// TestDelegateBoundSettingKeyValidators pins the write path's guard on the two new bounds: the
// token budget refuses a negative count and text, the timeout refuses text that is no duration and
// a negative one, and each accepts its default and its documented 0.
func TestDelegateBoundSettingKeyValidators(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		key     string
		accept  []string
		refuse  []string
		wantErr string
	}{
		{"delegate-max-tokens", []string{"0", "20000000"}, []string{"-1", "lots"}, "0 or more"},
		{"delegate-timeout", []string{"0", "2h", "30m"}, []string{"soon", "-5m"}, "delegate-timeout"},
		{"stream-idle-timeout", []string{"0", "10m", "30s"}, []string{"soon", "-5m"}, "stream-idle-timeout"},
	} {
		row, ok := LookupKey(tc.key)
		if !ok || row.Validate == nil {
			t.Fatalf("%s has no validate hook", tc.key)
		}
		for _, value := range tc.accept {
			if err := row.Validate(value); err != nil {
				t.Errorf("validate %s = %q: %v; want it accepted", tc.key, value, err)
			}
		}
		for _, value := range tc.refuse {
			err := row.Validate(value)
			if err == nil {
				t.Errorf("validate %s = %q: want a refusal", tc.key, value)
				continue
			}
			if !strings.Contains(err.Error(), tc.key) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want it to name %s and say %q", err, tc.key, tc.wantErr)
			}
		}
	}
}

// The response-reserve config block parses into opts.responseReserve (item 12): a file-only key
// (no flag/env), like the context-window pin it stands beside. What this pins is that an ACCEPTED
// share reaches the composition root unchanged and that an absent key leaves 0 there — the state
// the engine reads as "hold my own built-in fifth back". The range refusals are the loader's own
// business and live in TestLoadFileConfigRefusesAResponseReserveThatIsNotAShare; the downstream
// opts → ContextConfig.ResponseReserveFraction threading is the composition root's.
func TestApplyConfigResponseReserve(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fileYAML string
		want     float64
	}{
		{name: "an explicit share resolves to itself", fileYAML: "response-reserve: 0.35\n", want: 0.35},
		{name: "an absent key leaves 0 — the engine's own share stands", want: 0},
		{name: "an explicit 0 is the absent state spelled out", fileYAML: "response-reserve: 0\n", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, tt.fileYAML)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.ResponseReserve != tt.want {
				t.Errorf("opts.responseReserve = %v; want %v", opts.ResponseReserve, tt.want)
			}
		})
	}
}

// A `response-reserve:` that is not a share of the window is REFUSED at load, with the key named:
// a negative share has no meaning, 1 (or anything above it) holds the whole window back and leaves
// no prompt to send, and NaN is not a share at all — it compares false against both bounds, so the
// allocator's own defensive guard would wave it through and multiply the window by it
// (internal/context.Allocate). The refusal has to happen here, where the file and the number the
// user wrote can still be named.
func TestLoadFileConfigRefusesAResponseReserveThatIsNotAShare(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, fileYAML string }{
		{name: "a negative share", fileYAML: "response-reserve: -0.1\n"},
		{name: "the whole window", fileYAML: "response-reserve: 1.0\n"},
		{name: "more than the whole window", fileYAML: "response-reserve: 1.5\n"},
		{name: "not a number at all", fileYAML: "response-reserve: .nan\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.fileYAML), 0o600); err != nil {
				t.Fatalf("write config.yaml: %v", err)
			}
			_, err := LoadFileConfig(path, os.ReadFile, noNotify)
			if err == nil {
				t.Fatalf("LoadFileConfig accepted %q; want a refusal", strings.TrimSpace(tt.fileYAML))
			}
			if !strings.Contains(err.Error(), "response-reserve") {
				t.Errorf("the refusal does not name the key the user has to fix: %v", err)
			}
		})
	}
}

// The accepted half of the same gate: a share inside the open range loads, and resolves to the
// file's own number rather than to the 0 an absent key resolves to — the distinction the engine
// reads as "hold my own built-in share back".
func TestLoadFileConfigAcceptsAResponseReserveShare(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("response-reserve: 0.2\n"), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	file, err := LoadFileConfig(path, os.ReadFile, noNotify)
	if err != nil {
		t.Fatalf("LoadFileConfig: %v", err)
	}
	if file.ResponseReserve != 0.2 {
		t.Errorf("resolved response-reserve = %v; want the file's explicit 0.2", file.ResponseReserve)
	}
}

// The working-window config block parses into opts.workingWindow: a file-only key (no flag/env),
// like the context-window pin it stands beside, and spelled the same way — presence IS the positive
// value, so 0 and an absent key both leave the whole advertised window as the working room. The
// downstream opts → ContextConfig.WorkingWindow threading is the composition root's, pinned by
// TestBindServerResolvesTheWorkingWindow in wire_server_test.go.
func TestApplyConfigWorkingWindow(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		file string
		want int
	}{
		{"a stated bound", "working-window: 200000\n", 200000},
		{"an absent key leaves the whole window", "", 0},
		{"an explicit 0 is the absent state spelled out", "working-window: 0\n", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.file)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.WorkingWindow != tt.want {
				t.Errorf("opts.workingWindow = %d; want %d", opts.WorkingWindow, tt.want)
			}
		})
	}
}

// The per-entry half of the working room: a `servers:` entry's own `working-window:` outranks the
// top-level one for the server the session is ON, and 0 at either scope is the absent state that
// falls through — to the top-level key first, then to the 0 that leaves the advertised window as the
// whole room. The ranks are ResolveContextWindow's, one key over, so the table is that one's.
//
// The negative rows are the defensive floor rather than a second validation: ValidateServers and the
// registry refuse those numbers where the file can still be named, so anything reaching here arrived
// from a caller that never saw the file — and falling through beats budgeting against it.
func TestResolveWorkingWindow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		entry, top int
		want       int
	}{
		{name: "the entry's own bound wins", entry: 200000, top: 65536, want: 200000},
		{name: "an entry bounding nothing falls through to the top-level key", top: 65536, want: 65536},
		{name: "neither bounds anything — the whole window is the room", want: 0},
		{name: "a negative entry bound falls through", entry: -1, top: 65536, want: 65536},
		{name: "a negative bound at both ranks falls through to 0", entry: -1, top: -1, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ResolveWorkingWindow(tt.entry, tt.top); got != tt.want {
				t.Errorf("ResolveWorkingWindow(%d, %d) = %d; want %d", tt.entry, tt.top, got, tt.want)
			}
		})
	}
}

// The per-entry half of the same key (item 13): a `servers:` entry's own `response-reserve:`
// outranks the top-level one for the server the session is ON, and 0 at either scope is the absent
// state that falls through — to the top-level key first, then to the 0 the engine reads as "hold my
// own built-in share back". The ranks are ResolveContextWindow's, one key over.
//
// The out-of-range rows are the defensive floor rather than a second validation: ValidateServers and
// LoadFileConfig refuse those numbers where the file can still be named, so anything reaching here
// arrived from a caller that never saw the file — and falling through beats multiplying a window by
// it.
func TestResolveResponseReserve(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		entry, session float64
		want           float64
	}{
		{name: "the entry's own share wins", entry: 0.35, session: 0.2, want: 0.35},
		{name: "an entry stating none falls through to the top-level key", session: 0.2, want: 0.2},
		{name: "neither states one — the engine's own share stands", want: 0},
		{name: "an entry share of the whole window falls through", entry: 1, session: 0.2, want: 0.2},
		{name: "a negative entry share falls through", entry: -0.1, session: 0.2, want: 0.2},
		{name: "NaN falls through at both ranks", entry: math.NaN(), session: math.NaN(), want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ResolveResponseReserve(tt.entry, tt.session); got != tt.want {
				t.Errorf("ResolveResponseReserve(%v, %v) = %v; want %v", tt.entry, tt.session, got, tt.want)
			}
		})
	}
}

// An entry's own `stream-idle-timeout:` outranks the top-level window for that server alone, and
// its 0 is a value — the cut turned off for this server — not the absence; only an absent key, or
// one that is only whitespace (which ParseStreamIdleTimeout would read as its own 10m default),
// falls through to the root.
func TestResolveStreamIdleTimeout(t *testing.T) {
	t.Parallel()
	const root = 10 * time.Minute
	tests := []struct {
		name  string
		entry string
		want  time.Duration
	}{
		{name: "an entry stating none takes the root", entry: "", want: root},
		{name: "a whitespace-only entry takes the root, not the parser's default", entry: "  ", want: root},
		{name: "an entry's 0 turns the cut off for that server", entry: "0", want: 0},
		{name: "an entry's own window wins", entry: "90s", want: 90 * time.Second},
		{name: "an entry that does not parse falls through to the root", entry: "soon", want: root},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ResolveStreamIdleTimeout(tt.entry, root); got != tt.want {
				t.Errorf("ResolveStreamIdleTimeout(%q, %v) = %v; want %v", tt.entry, root, got, tt.want)
			}
		})
	}
	if got := ResolveStreamIdleTimeout("", 0); got != 0 {
		t.Errorf("ResolveStreamIdleTimeout(\"\", 0) = %v; want the root's own off, 0", got)
	}
}

// A `stream-idle-timeout:` on a `servers:` entry is read by the parser its top-level twin is read by,
// and a value that parser refuses is refused at startup under ValidateServers' own prefix — the entry
// and the key named, then the parser's reason. Whitespace is refused outright, as `api-key-env:`'s
// is, rather than silently becoming the parser's 10m default.
func TestValidateServersRefusesAnEntryStreamIdleTimeoutThatIsNotALength(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		idle    string
		wantErr string
	}{
		{name: "the key absent", idle: ""},
		{name: "the cut turned off", idle: "0"},
		{name: "a window of its own", idle: "90s"},
		{name: "not a length of time", idle: "soon", wantErr: `stream-idle-timeout: invalid stream-idle-timeout "soon": want a length of time`},
		{name: "a negative window", idle: "-5s", wantErr: "stream-idle-timeout: invalid stream-idle-timeout -5s: want 0 or more"},
		{name: "only whitespace", idle: "   ", wantErr: "stream-idle-timeout: is only whitespace"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateServers([]ServerEntry{{
				Name: "workstation", Endpoint: "http://127.0.0.1:1111", StreamIdleTimeout: tt.idle,
			}})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateServers refused stream-idle-timeout: %q — %v", tt.idle, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateServers accepted stream-idle-timeout: %q; want a refusal", tt.idle)
			}
			want := `apogee: servers: entry 1 ("workstation"): ` + tt.wantErr
			if !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error = %q; want it to start %q", err, want)
			}
		})
	}
}

// An entry's `stream-idle-timeout:` loads as the text the file wrote — an unquoted 0 included, which
// is the off value rather than the absence — renders back as itself, and an entry without the key
// renders no key at all.
func TestServerEntryStreamIdleTimeoutRoundTrips(t *testing.T) {
	t.Parallel()
	var loaded []ServerEntry
	given := "- {name: slow, endpoint: http://h, stream-idle-timeout: 0}\n" +
		"- {name: patient, endpoint: http://h, stream-idle-timeout: 30m}\n" +
		"- {name: plain, endpoint: http://h}\n"
	if err := yaml.Unmarshal([]byte(given), &loaded); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	want := []ServerEntry{
		{Name: "slow", Endpoint: "http://h", StreamIdleTimeout: "0"},
		{Name: "patient", Endpoint: "http://h", StreamIdleTimeout: "30m"},
		{Name: "plain", Endpoint: "http://h"},
	}
	if !reflect.DeepEqual(loaded, want) {
		t.Fatalf("loaded %#v; want %#v", loaded, want)
	}
	out, err := yaml.Marshal(loaded)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	var back []ServerEntry
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("yaml.Unmarshal of the rendered entries: %v", err)
	}
	for i := range want {
		if back[i] != want[i] {
			t.Errorf("round trip of entry %d = %+v; want %+v", i, back[i], want[i])
		}
	}
	if got := strings.Count(string(out), "stream-idle-timeout"); got != 2 {
		t.Errorf("rendered %d stream-idle-timeout keys, want 2 — the entry without one must render none:\n%s", got, out)
	}
}

// A `response-reserve:` on a `servers:` entry is refused at startup by the range rule its top-level
// twin is refused by — one number, one meaning, wherever in the file it is written — and the refusal
// names the entry as well as the key, because a list of servers is where a typo hides longest. 0 is
// the absent state and passes, exactly as it does at the top level.
func TestValidateServersRefusesAnEntryResponseReserveThatIsNotAShare(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		reserve float64
		wantErr bool
	}{
		{name: "a share inside the open range", reserve: 0.35},
		{name: "the key absent", reserve: 0},
		{name: "a negative share", reserve: -0.1, wantErr: true},
		{name: "the whole window", reserve: 1, wantErr: true},
		{name: "more than the whole window", reserve: 1.5, wantErr: true},
		{name: "not a number at all", reserve: math.NaN(), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateServers([]ServerEntry{{
				Name: "workstation", Endpoint: "http://127.0.0.1:1111", ResponseReserve: tt.reserve,
			}})
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("ValidateServers refused response-reserve: %v — %v", tt.reserve, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateServers accepted response-reserve: %v; want a refusal", tt.reserve)
			}
			if !strings.Contains(err.Error(), "response-reserve") || !strings.Contains(err.Error(), "workstation") {
				t.Errorf("the refusal names neither the key nor the entry the user has to fix: %v", err)
			}
		})
	}
}

// A `wire:` on a `servers:` entry is an enum the way `effort-dialect:` is (ADR 0078): the two words
// pass, absent is `openai` spelled by omission, and any other word names no codec at all — refused at
// startup with the entry, the key and the two words that may stand there, never resolved silently
// to the default while the entry reads as configured.
func TestValidateServersRefusesAnUnknownWire(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		wire    string
		wantErr bool
	}{
		{name: "the chat-completions wire", wire: "openai"},
		{name: "the Messages wire", wire: "anthropic"},
		{name: "the key absent", wire: ""},
		{name: "a word naming no wire", wire: "bogus", wantErr: true},
		{name: "a spelling that differs only in case", wire: "Anthropic", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateServers([]ServerEntry{{
				Name: "workstation", Endpoint: "http://127.0.0.1:1111", Wire: tt.wire,
			}})
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("ValidateServers refused wire: %q — %v", tt.wire, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateServers accepted wire: %q; want a refusal", tt.wire)
			}
			for _, want := range []string{"servers: entry 1", "workstation", "wire: " + fmt.Sprintf("%q", tt.wire) + " is not a wire", "openai", "anthropic"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q; want it to contain %q", err, want)
				}
			}
		})
	}
}

// The anthropic wire spells the thinking-effort dial itself (`output_config.effort`, ADR 0078), so
// an `effort-dialect:` beside `wire: anthropic` describes a request that is never sent — refused
// rather than letting one key silently outrank the other, and refused for EVERY dialect word,
// `auto` and `off` included, because none of them has a meaning on that wire. The same dialect on
// the openai wire, and an anthropic entry naming none, both pass.
func TestValidateServersRefusesEffortDialectOnTheAnthropicWire(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		wire    string
		dialect string
		wantErr bool
	}{
		{name: "anthropic with no dialect", wire: "anthropic"},
		{name: "openai with a dialect", wire: "openai", dialect: "kwargs"},
		{name: "the absent wire with a dialect", wire: "", dialect: "reasoning"},
		{name: "anthropic with the openai dialect", wire: "anthropic", dialect: "openai", wantErr: true},
		{name: "anthropic with auto", wire: "anthropic", dialect: "auto", wantErr: true},
		{name: "anthropic with off", wire: "anthropic", dialect: "off", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateServers([]ServerEntry{{
				Name: "claude-box", Endpoint: "https://api.anthropic.com", Wire: tt.wire, EffortDialect: tt.dialect,
			}})
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("ValidateServers refused wire: %q with effort-dialect: %q — %v", tt.wire, tt.dialect, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateServers accepted effort-dialect: %q on the anthropic wire; want a refusal", tt.dialect)
			}
			for _, want := range []string{
				"servers: entry 1", "claude-box", "effort-dialect: " + fmt.Sprintf("%q", tt.dialect),
				"wire: anthropic sets the effort spelling itself — drop effort-dialect",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q; want it to contain %q", err, want)
				}
			}
		})
	}
}

// The wire rides the entry it describes and reaches the composition root as the word the user
// wrote (ADR 0078): mapping it onto a codec is the provider package's job, and an absent key
// travels as the empty string, which every reader treats as `openai`.
func TestServerEntryWireRoundTrips(t *testing.T) {
	t.Parallel()
	configYAML := `servers:
  - name: claude-box
    endpoint: https://api.anthropic.com
    api-key-env: ANTHROPIC_API_KEY
    wire: anthropic
  - name: openai
    endpoint: https://api.openai.com/v1
    wire: openai
    effort-dialect: openai
  - name: absent
    endpoint: http://192.168.64.1:1111
server: absent
`
	home := testConfigHome(t, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := []ServerEntry{
		{Name: "claude-box", Endpoint: "https://api.anthropic.com", APIKeyEnv: "ANTHROPIC_API_KEY", Wire: "anthropic"},
		{Name: "openai", Endpoint: "https://api.openai.com/v1", Wire: "openai", EffortDialect: "openai"},
		{Name: "absent", Endpoint: "http://192.168.64.1:1111"},
	}
	if !reflect.DeepEqual(opts.Servers, want) {
		t.Errorf("opts.servers = %#v; want %#v", opts.Servers, want)
	}
}

// TestServerEntryAPIPrefix_LoadsCanonical pins how `api-prefix:` reaches the composition root: an
// absent key stays the empty zero value (read as /v1 downstream, never filled in here), a bare `/`
// is stored as `/` (no prefix), and only trailing slashes are trimmed. The key is a known one, so
// the loader announces no unknown key for it.
func TestServerEntryAPIPrefix_LoadsCanonical(t *testing.T) {
	t.Parallel()
	configYAML := `servers:
  - name: absent
    endpoint: http://127.0.0.1:1111
  - name: empty
    endpoint: http://127.0.0.1:2222
    api-prefix: ""
  - name: copilot
    endpoint: https://api.githubcopilot.com
    api-prefix: /
  - name: slashes
    endpoint: http://127.0.0.1:3333
    api-prefix: //
  - name: nested
    endpoint: http://127.0.0.1:4444
    api-prefix: /api/v2/
  - name: default-spelled
    endpoint: http://127.0.0.1:5555
    api-prefix: /v1/
server: absent
`
	home := testConfigHome(t, configYAML)
	opts := Options{ConfigDir: home}
	var notices []string
	notify := func(s string) { notices = append(notices, s) }
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, notify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := map[string]string{
		"absent": "", "empty": "", "copilot": "/", "slashes": "/", "nested": "/api/v2", "default-spelled": "/v1",
	}
	if len(opts.Servers) != len(want) {
		t.Fatalf("loaded %d servers; want %d", len(opts.Servers), len(want))
	}
	for _, s := range opts.Servers {
		if s.APIPrefix != want[s.Name] {
			t.Errorf("entry %q: APIPrefix = %q; want %q", s.Name, s.APIPrefix, want[s.Name])
		}
	}
	for _, n := range notices {
		if strings.Contains(n, "api-prefix") {
			t.Errorf("the loader announced api-prefix as unknown: %q", n)
		}
	}
}

// TestValidateServers_RefusesAMalformedAPIPrefix pins each shape of `api-prefix:` that is not one
// plain URL path, refused with its exact message, beside the values that pass.
func TestValidateServers_RefusesAMalformedAPIPrefix(t *testing.T) {
	t.Parallel()
	const head = `apogee: servers: entry 1 ("copilot"): api-prefix: `
	const remedy = "or remove the key, which is /v1"
	tests := []struct {
		name    string
		prefix  string
		wantErr string
	}{
		{name: "the key absent", prefix: ""},
		{name: "no prefix", prefix: "/"},
		{name: "the default spelled out", prefix: "/v1"},
		{name: "a nested path", prefix: "/api/v2"},
		{name: "dots inside a segment", prefix: "/api/v1..2"},
		{
			name: "no leading slash", prefix: "v1",
			wantErr: head + `"v1" does not start with / — give the path the server's API hangs off, like ` +
				"/v1 or /api/v2, or / for a server that serves it at the root; " + remedy,
		},
		{
			name: "a space inside", prefix: "/api v2",
			wantErr: head + `"/api v2" holds whitespace — a prefix is one URL path, like /v1; take the ` +
				"spaces out, " + remedy,
		},
		{
			name: "a tab at the end", prefix: "/v1\t",
			wantErr: head + `"/v1\t" holds whitespace — a prefix is one URL path, like /v1; take the ` +
				"spaces out, " + remedy,
		},
		{
			name: "a query", prefix: "/v1?x=1",
			wantErr: head + `"/v1?x=1" holds a ? or # — a prefix is a path, never a query or a fragment; ` +
				"give the path alone, like /v1, " + remedy,
		},
		{
			name: "a fragment", prefix: "/v1#top",
			wantErr: head + `"/v1#top" holds a ? or # — a prefix is a path, never a query or a fragment; ` +
				"give the path alone, like /v1, " + remedy,
		},
		{
			name: "a step back up", prefix: "/api/../v1",
			wantErr: head + `"/api/../v1" holds a .. segment — a prefix names the path down to the API, ` +
				"never a step back up the endpoint; spell the path out, like /api/v2, " + remedy,
		},
		{
			name: "a trailing step back up", prefix: "/..",
			wantErr: head + `"/.." holds a .. segment — a prefix names the path down to the API, ` +
				"never a step back up the endpoint; spell the path out, like /api/v2, " + remedy,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateServers([]ServerEntry{{
				Name: "copilot", Endpoint: "https://api.githubcopilot.com", APIPrefix: tt.prefix,
			}})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateServers refused api-prefix: %q — %v", tt.prefix, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateServers accepted api-prefix: %q; want a refusal", tt.prefix)
			}
			if err.Error() != tt.wantErr {
				t.Errorf("error = %q;\nwant    %q", err, tt.wantErr)
			}
		})
	}
}

// A malformed prefix is refused at startup, and the value it names is the canonical one: the
// trailing slash is trimmed before the check runs, so `v1/` is refused as "v1".
func TestApplyConfig_RefusesAMalformedAPIPrefix(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n  - name: testbox\n    endpoint: http://127.0.0.1:1111\n"+
		"    api-prefix: v1/\nserver: testbox\n")
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, noNotify)
	if err == nil {
		t.Fatal("ApplyConfig accepted api-prefix: v1/; want a refusal")
	}
	if want := `apogee: servers: entry 1 ("testbox"): api-prefix: "v1" does not start with /`; !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q; want it to contain %q", err, want)
	}
}

// TestServerEntryVisionLoads pins the `vision:` key: an entry that states `vision: true` opts into
// image input, and one that leaves the key out — or states false — does not.
func TestServerEntryVisionLoads(t *testing.T) {
	t.Parallel()
	configYAML := `servers:
  - name: eyes
    endpoint: https://api.anthropic.com
    wire: anthropic
    vision: true
  - name: blind
    endpoint: http://192.168.64.1:1111
    vision: false
  - name: absent
    endpoint: http://192.168.64.1:2222
server: absent
`
	home := testConfigHome(t, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := []ServerEntry{
		{Name: "eyes", Endpoint: "https://api.anthropic.com", Wire: "anthropic", Vision: true},
		{Name: "blind", Endpoint: "http://192.168.64.1:1111"},
		{Name: "absent", Endpoint: "http://192.168.64.1:2222"},
	}
	if !reflect.DeepEqual(opts.Servers, want) {
		t.Errorf("opts.servers = %#v; want %#v", opts.Servers, want)
	}
}

// The share a session STARTS with is the selected entry's own, flattened exactly as its
// `context-window:` pin is and for that pin's reason: the number belongs to the entry, so the
// composition root resolves it over the top-level key at the bind rather than a beat later. An entry
// stating none carries a zero, which leaves that top-level key answering — and so does the ephemeral
// entry a raw `--endpoint`/`APOGEE_ENDPOINT` override builds, which is in no list at all.
func TestApplyConfigStartupResponseReserveComesFromTheSelectedEntry(t *testing.T) {
	t.Parallel()
	const servers = "servers:\n" +
		"  - name: cloud\n    endpoint: https://openrouter.ai/api/v1\n    response-reserve: 0.35\n" +
		"  - name: workstation\n    endpoint: http://192.168.1.9:1111\n"

	tests := []struct {
		name     string
		start    string
		endpoint string
		want     float64
	}{
		{name: "the selected entry states its own share", start: "cloud", want: 0.35},
		{name: "the selected entry states none", start: "workstation"},
		{name: "an endpoint override states nothing", start: "cloud", endpoint: "http://rented.example:8080/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, servers+"server: "+tt.start+"\n")}
			getenv := func(name string) string {
				if name == EnvEndpoint {
					return tt.endpoint
				}
				return ""
			}
			if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.StartupEntry.ResponseReserve != tt.want {
				t.Errorf("StartupEntry.ResponseReserve = %v; want %v — the share travels from the SELECTED "+
					"entry, unresolved", opts.StartupEntry.ResponseReserve, tt.want)
			}
		})
	}
}

// The mcp-servers config block parses into opts.mcpServers (P3.15): a stdio and an HTTP server,
// each mapped across to mcp.ServerConfig, so the composition root can connect them.
func TestApplyConfigMCPServers(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `mcp-servers:
  - name: github
    transport: stdio
    command: gh-mcp
    args: ["--stdio"]
    env: ["TOKEN=x"]
  - name: docs
    transport: streamable-http
    endpoint: https://mcp.example.com/
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := []mcp.ServerConfig{
		{Name: "github", Transport: mcp.TransportStdio, Command: "gh-mcp", Args: []string{"--stdio"}, Env: []string{"TOKEN=x"}},
		{Name: "docs", Transport: mcp.TransportStreamableHTTP, Endpoint: "https://mcp.example.com/"},
	}
	if !reflect.DeepEqual(opts.MCPServers, want) {
		t.Errorf("mcpServers = %+v; want %+v", opts.MCPServers, want)
	}
}

// The optional per-server `env-allowlist:` round-trips as a POINTER, so the three states stay
// distinguishable on disk: absent leaves the stdio launch inheriting apogee's whole environment,
// an explicit `[]` hands the child the platform floor alone, and a named list scopes it to those
// keys. Only the pointer can tell the first two apart.
func TestApplyConfigMCPServerEnvAllowlist(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `mcp-servers:
  - name: inherits
    transport: stdio
    command: a-mcp
  - name: floor
    transport: stdio
    command: b-mcp
    env-allowlist: []
  - name: named
    transport: stdio
    command: c-mcp
    env-allowlist: [PATH, HOME]
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := []mcp.ServerConfig{
		{Name: "inherits", Transport: mcp.TransportStdio, Command: "a-mcp"},
		{Name: "floor", Transport: mcp.TransportStdio, Command: "b-mcp", EnvAllowlist: &[]string{}},
		{Name: "named", Transport: mcp.TransportStdio, Command: "c-mcp", EnvAllowlist: &[]string{"PATH", "HOME"}},
	}
	if !reflect.DeepEqual(opts.MCPServers, want) {
		t.Errorf("mcpServers = %+v; want %+v", opts.MCPServers, want)
	}
	if opts.MCPServers[0].EnvAllowlist != nil {
		t.Errorf("an absent env-allowlist parsed to %v; want nil so the default launch is untouched",
			*opts.MCPServers[0].EnvAllowlist)
	}
}

// `env-allowlist:` is meaningful to the stdio launch alone — it narrows what a child process
// inherits — so an `sse` or `streamable-http` entry that sets it is a line doing nothing, and until
// now doing nothing silently. The notice says so and names the entry; it is never a refusal, so the
// server still loads. The trigger is the key's PRESENCE, which is why an explicitly empty list
// notices too and an entry that omits the key never does.
func TestApplyConfigMCPEnvAllowlistOnANonStdioServerNotices(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		entryYAML  string
		wantNotice bool
	}{
		{
			name: "an sse entry with a populated allowlist",
			entryYAML: `  - name: remote
    transport: sse
    endpoint: https://mcp.example.com/
    env-allowlist: [PATH, HOME]
`,
			wantNotice: true,
		},
		{
			name: "the same entry with an explicitly empty allowlist",
			entryYAML: `  - name: remote
    transport: sse
    endpoint: https://mcp.example.com/
    env-allowlist: []
`,
			wantNotice: true,
		},
		{
			name: "an sse entry that omits the key",
			entryYAML: `  - name: remote
    transport: sse
    endpoint: https://mcp.example.com/
`,
			wantNotice: false,
		},
		{
			name: "a stdio entry with the key",
			entryYAML: `  - name: remote
    transport: stdio
    command: a-mcp
    env-allowlist: [PATH]
`,
			wantNotice: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, "mcp-servers:\n"+tc.entryYAML)
			opts := Options{ConfigDir: home}
			var notices []string
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, func(n string) { notices = append(notices, n) }); err != nil {
				t.Fatalf("an ignored key must not stop startup: %v", err)
			}

			const want = "apogee: mcp-servers.remote sets env-allowlist:, which only a stdio server " +
				"reads — this sse server inherits nothing from it; drop the key or switch the " +
				"transport to stdio"
			var reported string
			for _, n := range notices {
				if strings.Contains(n, "env-allowlist:") {
					reported = n
				}
			}
			switch {
			case !tc.wantNotice && reported != "":
				t.Fatalf("a key the transport reads must produce no notice; got %q", reported)
			case !tc.wantNotice:
				return
			case reported == "":
				t.Fatalf("no env-allowlist notice; got %v", notices)
			case reported != want:
				t.Errorf("notice = %q; want %q", reported, want)
			}
			if len(opts.MCPServers) != 1 {
				t.Errorf("the entry must still load: mcpServers = %+v", opts.MCPServers)
			}
		})
	}
}

// The notice names the transport the entry actually spells, so a `streamable-http` server reads a
// sentence about itself rather than about SSE: both remote transports are dialled over http and
// neither launches the child an allowlist could scope.
func TestMCPEnvAllowlistNoticesNameTheTransportInFileOrder(t *testing.T) {
	t.Parallel()

	notices := mcpEnvAllowlistNotices([]mcp.ServerConfig{
		{Name: "first", Transport: mcp.TransportStreamableHTTP, EnvAllowlist: &[]string{"PATH"}},
		{Name: "quiet", Transport: mcp.TransportStdio, EnvAllowlist: &[]string{"PATH"}},
		{Name: "second", Transport: mcp.TransportSSE, EnvAllowlist: &[]string{}},
	})

	want := []string{
		"apogee: mcp-servers.first sets env-allowlist:, which only a stdio server reads — this " +
			"streamable-http server inherits nothing from it; drop the key or switch the transport to stdio",
		"apogee: mcp-servers.second sets env-allowlist:, which only a stdio server reads — this " +
			"sse server inherits nothing from it; drop the key or switch the transport to stdio",
	}
	if !reflect.DeepEqual(notices, want) {
		t.Errorf("notices = %q; want %q", notices, want)
	}
}

// An HTTP MCP server's `headers:` and `headers-env:` round-trip as the two maps the transport
// sends from, and an entry that spells neither keeps both nil (TestApplyConfigMCPServers pins that).
func TestApplyConfigMCPServerHeaders(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `mcp-servers:
  - name: docs
    transport: streamable-http
    endpoint: https://mcp.example.com/
    headers:
      X-Tenant: acme
    headers-env:
      Authorization: DOCS_MCP_TOKEN
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}

	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)

	if err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := []mcp.ServerConfig{{
		Name:       "docs",
		Transport:  mcp.TransportStreamableHTTP,
		Endpoint:   "https://mcp.example.com/",
		Headers:    map[string]string{"X-Tenant": "acme"},
		HeadersEnv: map[string]string{"Authorization": "DOCS_MCP_TOKEN"},
	}}
	if !reflect.DeepEqual(opts.MCPServers, want) {
		t.Errorf("mcpServers = %+v; want %+v", opts.MCPServers, want)
	}
}

// A header that could not be sent as written is a startup refusal naming the entry, the key and
// the header — never the value, which may be a token. The reserved names are refused by rule and
// case-insensitively: every Mcp-* name (the SDK sets Mcp-Method and Mcp-Name per request, beside
// Mcp-Session-Id and Mcp-Protocol-Version), plus the names the HTTP transport frames itself.
func TestApplyConfigMCPServerHeadersRefusals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		mapsYAML string
		want     string
	}{
		{
			name:     "a name that is not an HTTP token",
			mapsYAML: "    headers:\n      \"X Tenant\": acme\n",
			want:     `apogee: mcp-servers.docs: headers: "X Tenant" is not a valid HTTP header name`,
		},
		{
			name:     "a transport-owned name",
			mapsYAML: "    headers:\n      Host: evil.example\n",
			want:     `apogee: mcp-servers.docs: headers: "Host" is set by apogee's MCP transport itself`,
		},
		{
			name:     "a transport-owned name in lower case",
			mapsYAML: "    headers-env:\n      content-type: SOME_VAR\n",
			want:     `apogee: mcp-servers.docs: headers-env: "content-type" is set by apogee's MCP transport itself`,
		},
		{
			name:     "an Mcp-* name the SDK sets per request",
			mapsYAML: "    headers:\n      Mcp-Method: tools/call\n",
			want:     `apogee: mcp-servers.docs: headers: "Mcp-Method" is set by apogee's MCP transport itself`,
		},
		{
			name:     "a mixed-case Mcp-* name",
			mapsYAML: "    headers-env:\n      mCp-NaMe: SOME_VAR\n",
			want:     `apogee: mcp-servers.docs: headers-env: "mCp-NaMe" is set by apogee's MCP transport itself`,
		},
		{
			name:     "a value with a line break",
			mapsYAML: "    headers:\n      X-Tenant: \"acme\\r\\nX-Injected: secret-value\"\n",
			want:     `apogee: mcp-servers.docs: headers: "X-Tenant" has a value with a line break or NUL in it`,
		},
		{
			name:     "a value with a NUL",
			mapsYAML: "    headers:\n      X-Tenant: \"secret-value\\0\"\n",
			want:     `apogee: mcp-servers.docs: headers: "X-Tenant" has a value with a line break or NUL in it`,
		},
		{
			name: "one name in both maps, spelled in two cases",
			mapsYAML: "    headers:\n      Authorization: secret-value\n" +
				"    headers-env:\n      authorization: DOCS_MCP_TOKEN\n",
			want: `apogee: mcp-servers.docs: headers-env: "authorization" is already configured under headers:`,
		},
		{
			name:     "a blank variable name",
			mapsYAML: "    headers-env:\n      Authorization: \" \"\n",
			want: `apogee: mcp-servers.docs: headers-env: "Authorization" maps to no environment variable ` +
				`name — the value is the NAME of the variable holding the header, not the header itself`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, "mcp-servers:\n  - name: docs\n    transport: sse\n"+
				"    endpoint: https://mcp.example.com/\n"+tc.mapsYAML)
			opts := Options{ConfigDir: home}

			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)

			if err == nil {
				t.Fatalf("ApplyConfig accepted the entry; want a refusal containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q; want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Errorf("error = %q; it must never echo a header value", err)
			}
		})
	}
}

// An entry whose name holds "__" or ends in "_" is a startup refusal naming it: either would let two
// servers' tools be offered to the model under one qualified name (mcp.ServerConfig.ValidateName).
func TestApplyConfigMCPServerNameRefusals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		want string
	}{
		{name: "a__b", want: `apogee: mcp-servers.a__b: name: "a__b" holds "__"`},
		{name: "a_", want: `apogee: mcp-servers.a_: name: "a_" ends in "_"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, "mcp-servers:\n  - name: "+tc.name+"\n    transport: stdio\n    command: x\n")
			opts := Options{ConfigDir: home}

			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ApplyConfig error = %v; want a refusal containing %q", err, tc.want)
			}
		})
	}
}

// `auth: oauth` on a streamable-http entry loads with its optional preregistered client, and every
// combination that could not do what it says is a startup refusal naming the entry and the key.
// `auth:` on a stdio or sse server is refused, not noticed like the other transport-mismatched
// keys: ignored, it would connect unauthenticated. An entry that omits `transport:` is refused in
// transport-free wording — never an empty transport word.
func TestApplyConfigMCPServerAuth(t *testing.T) {
	t.Parallel()

	t.Run("the accepted shape", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		writeConfigHome(t, home, "mcp-servers:\n  - name: docs\n    transport: streamable-http\n"+
			"    endpoint: https://mcp.example.com/\n    auth: oauth\n    client-id: apogee-client\n"+
			"    client-secret-env: DOCS_CLIENT_SECRET\n    issuer: https://auth.example.com/realms/a\n")
		opts := Options{ConfigDir: home}

		err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify)

		if err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		want := []mcp.ServerConfig{{
			Name:            "docs",
			Transport:       mcp.TransportStreamableHTTP,
			Endpoint:        "https://mcp.example.com/",
			Auth:            mcp.AuthOAuth,
			ClientID:        "apogee-client",
			ClientSecretEnv: "DOCS_CLIENT_SECRET",
			Issuer:          "https://auth.example.com/realms/a",
		}}
		if !reflect.DeepEqual(opts.MCPServers, want) {
			t.Errorf("mcpServers = %+v; want %+v", opts.MCPServers, want)
		}
	})

	t.Run("an issuer is parsed as written", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		writeConfigHome(t, home, "mcp-servers:\n  - name: docs\n    transport: streamable-http\n"+
			"    endpoint: https://mcp.example.com/\n    auth: oauth\n    issuer: https://auth.example.com/realms/a\n")
		opts := Options{ConfigDir: home}

		err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify)

		if err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		want := []mcp.ServerConfig{{
			Name:      "docs",
			Transport: mcp.TransportStreamableHTTP,
			Endpoint:  "https://mcp.example.com/",
			Auth:      mcp.AuthOAuth,
			Issuer:    "https://auth.example.com/realms/a",
		}}
		if !reflect.DeepEqual(opts.MCPServers, want) {
			t.Errorf("mcpServers = %+v; want %+v", opts.MCPServers, want)
		}
	})

	cases := []struct {
		name      string
		entryYAML string
		want      string
	}{
		{
			name:      "auth on an sse server",
			entryYAML: "    transport: sse\n    endpoint: https://mcp.example.com/\n    auth: oauth\n",
			want: "apogee: mcp-servers.docs: auth: oauth needs transport: streamable-http — " +
				"this sse server would connect without it",
		},
		{
			name:      "auth on a stdio server",
			entryYAML: "    transport: stdio\n    command: a-mcp\n    auth: oauth\n",
			want: "apogee: mcp-servers.docs: auth: oauth needs transport: streamable-http — " +
				"this stdio server would connect without it",
		},
		{
			name:      "auth on an entry that omits transport",
			entryYAML: "    endpoint: https://mcp.example.com/\n    auth: oauth\n",
			want:      "apogee: mcp-servers.docs: auth: oauth needs transport: streamable-http",
		},
		{
			name:      "an auth value other than oauth",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n    auth: bearer\n",
			want:      `apogee: mcp-servers.docs: auth: "bearer" is not a recognised value — the only one is oauth`,
		},
		{
			name:      "client-id without auth",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n    client-id: apogee-client\n",
			want:      "apogee: mcp-servers.docs: client-id: is read only with auth: oauth — set auth: oauth or drop the key",
		},
		{
			name: "client-secret-env without auth",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n" +
				"    client-secret-env: DOCS_CLIENT_SECRET\n",
			want: "apogee: mcp-servers.docs: client-secret-env: is read only with auth: oauth — " +
				"set auth: oauth or drop the key",
		},
		{
			name: "client-secret-env without client-id",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n    auth: oauth\n" +
				"    client-secret-env: DOCS_CLIENT_SECRET\n",
			want: "apogee: mcp-servers.docs: client-secret-env: needs client-id:",
		},
		{
			name: "client-secret-env without issuer",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n    auth: oauth\n" +
				"    client-id: apogee-client\n    client-secret-env: DOCS_CLIENT_SECRET\n",
			want: "apogee: mcp-servers.docs: client-secret-env: needs issuer: — the secret is sent only to " +
				"the authorization server issuer: names",
		},
		{
			name: "issuer without auth",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n" +
				"    issuer: https://auth.example.com/\n",
			want: "apogee: mcp-servers.docs: issuer: is read only with auth: oauth — set auth: oauth or drop the key",
		},
		{
			name: "an issuer with user info",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n    auth: oauth\n" +
				"    issuer: https://user:secret-value@auth.example.com/\n",
			want: "apogee: mcp-servers.docs: issuer: carries user info",
		},
		{
			name: "an Authorization header beside auth",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n    auth: oauth\n" +
				"    headers:\n      Authorization: Bearer secret-value\n",
			want: `apogee: mcp-servers.docs: headers: "Authorization" cannot be configured with auth: oauth`,
		},
		{
			name: "an authorization header-env in another case beside auth",
			entryYAML: "    transport: streamable-http\n    endpoint: https://mcp.example.com/\n    auth: oauth\n" +
				"    headers-env:\n      AUTHORIZATION: DOCS_MCP_TOKEN\n",
			want: `apogee: mcp-servers.docs: headers-env: "AUTHORIZATION" cannot be configured with auth: oauth`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, "mcp-servers:\n  - name: docs\n"+tc.entryYAML)
			opts := Options{ConfigDir: home}

			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)

			if err == nil {
				t.Fatalf("ApplyConfig accepted the entry; want a refusal containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q; want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "this  server") {
				t.Errorf("error = %q; it must never print an empty transport word", err)
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Errorf("error = %q; it must never echo a header value", err)
			}
		})
	}
}

// `headers:` and `headers-env:` ride an HTTP request, which a stdio server never receives, so a
// stdio entry that spells either is told so — a notice naming both keys when both are set, and
// never a refusal: the server still loads. An HTTP entry spelling them is silent.
func TestMCPStdioHeaderNoticesNameTheKeysInFileOrder(t *testing.T) {
	t.Parallel()

	notices := mcpStdioHeaderNotices([]mcp.ServerConfig{
		{Name: "both", Transport: mcp.TransportStdio, Headers: map[string]string{"X-A": "a"},
			HeadersEnv: map[string]string{"X-B": "B_VAR"}},
		{Name: "remote", Transport: mcp.TransportSSE, Headers: map[string]string{"X-A": "a"}},
		{Name: "quiet", Transport: mcp.TransportStdio},
		{Name: "empty", Transport: mcp.TransportStdio, HeadersEnv: map[string]string{}},
	})

	want := []string{
		"apogee: mcp-servers.both sets headers: and headers-env:, which only an sse or streamable-http " +
			"server sends — a stdio server has no HTTP request to carry them; drop the key or switch the transport",
		"apogee: mcp-servers.empty sets headers-env:, which only an sse or streamable-http " +
			"server sends — a stdio server has no HTTP request to carry them; drop the key or switch the transport",
	}
	if !reflect.DeepEqual(notices, want) {
		t.Errorf("notices = %q; want %q", notices, want)
	}
}

// The stdio notice reaches the startup notify seam, and the entry still loads.
func TestApplyConfigMCPHeadersOnAStdioServerNotices(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "mcp-servers:\n  - name: local\n    transport: stdio\n    command: a-mcp\n"+
		"    headers:\n      X-Tenant: acme\n")
	opts := Options{ConfigDir: home}
	var notices []string

	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, func(n string) { notices = append(notices, n) })

	if err != nil {
		t.Fatalf("a key the transport ignores must not stop startup: %v", err)
	}
	if !slices.ContainsFunc(notices, func(n string) bool {
		return strings.HasPrefix(n, "apogee: mcp-servers.local sets headers:, which only an sse")
	}) {
		t.Errorf("notices = %q; want the stdio headers notice for mcp-servers.local", notices)
	}
	if len(opts.MCPServers) != 1 {
		t.Errorf("the entry must still load: mcpServers = %+v", opts.MCPServers)
	}
}

// MCPHeaderEnvNames is the secret set's MCP contribution: every `headers-env:` and
// `client-secret-env:` variable name across the configured servers, trimmed, deduplicated and
// sorted, so the scrub is stable run to run.
func TestMCPHeaderEnvNamesAreSortedAndDeduplicated(t *testing.T) {
	t.Parallel()
	opts := Options{MCPServers: []mcp.ServerConfig{
		{Name: "a", Transport: mcp.TransportSSE, HeadersEnv: map[string]string{"Authorization": "ZED_TOKEN", "X-Key": "ALPHA_KEY"}},
		{Name: "b", Transport: mcp.TransportStreamableHTTP, HeadersEnv: map[string]string{"Authorization": " ZED_TOKEN "}},
		{Name: "c", Transport: mcp.TransportStreamableHTTP},
		{Name: "d", Transport: mcp.TransportStreamableHTTP, Auth: mcp.AuthOAuth, ClientID: "apogee-client",
			ClientSecretEnv: " MID_SECRET "},
		{Name: "e", Transport: mcp.TransportStreamableHTTP, Auth: mcp.AuthOAuth, ClientID: "apogee-client",
			ClientSecretEnv: "ZED_TOKEN"},
	}}

	got := MCPHeaderEnvNames(opts)

	if want := []string{"ALPHA_KEY", "MID_SECRET", "ZED_TOKEN"}; !slices.Equal(got, want) {
		t.Errorf("MCPHeaderEnvNames = %q; want %q", got, want)
	}
}

// The `tools:` block round-trips: the disabled roster parses into opts.toolsDisabled in file
// order, an absent block leaves the whole roster standing, and a name matching no tool is a NOTICE
// rather than a startup error — the rest of the list still applies, so pruning a roster can never
// cost the user their session.
func TestApplyConfigToolsDisabled(t *testing.T) {
	t.Parallel()

	t.Run("the listed names resolve in file order", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		writeConfigHome(t, home, "tools:\n  disabled: [view_diff, python_exec]\n")
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		if want := []string{"view_diff", "python_exec"}; !reflect.DeepEqual(opts.ToolsDisabled, want) {
			t.Errorf("toolsDisabled = %v; want %v", opts.ToolsDisabled, want)
		}
	})

	t.Run("an absent block disables nothing", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		writeConfigHome(t, home, "mode: plan\n")
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		if len(opts.ToolsDisabled) != 0 {
			t.Errorf("toolsDisabled = %v; want nothing disabled", opts.ToolsDisabled)
		}
	})

	t.Run("a name that is no tool warns and is otherwise ignored", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		writeConfigHome(t, home, "tools:\n  disabled: [grepp, grep]\n")
		opts := Options{ConfigDir: home}
		var notices []string
		err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, func(n string) { notices = append(notices, n) })
		if err != nil {
			t.Fatalf("an unrecognised tool name must not stop startup: %v", err)
		}
		if want := []string{"grepp", "grep"}; !reflect.DeepEqual(opts.ToolsDisabled, want) {
			t.Errorf("toolsDisabled = %v; want the list as written %v", opts.ToolsDisabled, want)
		}
		var warned string
		for _, n := range notices {
			if strings.Contains(n, "tools.disabled") {
				warned = n
			}
		}
		switch {
		case warned == "":
			t.Fatalf("no notice named tools.disabled; got %v", notices)
		case !strings.Contains(warned, "grepp"):
			t.Errorf("the notice must name the unrecognised entry: %q", warned)
		case strings.Contains(warned, `"grep"`):
			t.Errorf("the notice must not name the entry that IS a tool: %q", warned)
		}
	})
}

// The `tools:` block's OTHER half round-trips the same way (ADR 0057 decision 3): `enabled:` parses
// into opts.ToolsEnabled in file order, each half stands on its own so a block naming one leaves the
// other empty, and an absent block adds nothing back — which is the whole menu the build offers.
func TestApplyConfigToolsEnabled(t *testing.T) {
	t.Parallel()

	t.Run("the listed names resolve in file order", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "tools:\n  enabled: [web_search, grep]\n")
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		if want := []string{"web_search", "grep"}; !reflect.DeepEqual(opts.ToolsEnabled, want) {
			t.Errorf("toolsEnabled = %v; want %v", opts.ToolsEnabled, want)
		}
		if len(opts.ToolsDisabled) != 0 {
			t.Errorf("toolsDisabled = %v; a block naming one half must leave the other empty", opts.ToolsDisabled)
		}
	})

	t.Run("both halves of one block resolve independently", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "tools:\n  disabled: [view_diff]\n  enabled: [web_search]\n")
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		if want := []string{"view_diff"}; !reflect.DeepEqual(opts.ToolsDisabled, want) {
			t.Errorf("toolsDisabled = %v; want %v", opts.ToolsDisabled, want)
		}
		if want := []string{"web_search"}; !reflect.DeepEqual(opts.ToolsEnabled, want) {
			t.Errorf("toolsEnabled = %v; want %v — the two halves must not alias one another",
				opts.ToolsEnabled, want)
		}
	})

	t.Run("an absent block adds nothing back", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "mode: plan\n")
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
			os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}
		if len(opts.ToolsEnabled) != 0 {
			t.Errorf("toolsEnabled = %v; want nothing added back", opts.ToolsEnabled)
		}
	})
}

// A `model-profiles:` entry's `tools:` axis round-trips onto the profile it describes (ADR 0057
// decision 1): both lists reach domain.ModelProfile.Tools in file order, an entry that spells no
// axis carries the zero delta, and the axis rides the same entry as the wire-shape axes rather than
// a map of its own.
func TestApplyConfigProfileToolsAxis(t *testing.T) {
	t.Parallel()

	home := testConfigHome(t, `model-profiles:
  big-model:
    thinking:
      style: harmony
    tools:
      disabled: [view_diff]
      enabled: [web_search, grep]
  small-model:
    thinking:
      style: none
`)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	byPattern := map[string]domain.ModelProfile{}
	for _, e := range opts.ModelProfiles {
		byPattern[e.Pattern] = e.Profile
	}
	big := byPattern["big-model"].Tools
	want := domain.ToolRosterDelta{Disabled: []string{"view_diff"}, Enabled: []string{"web_search", "grep"}}
	if !reflect.DeepEqual(big, want) {
		t.Errorf("big-model tools axis = %+v; want %+v", big, want)
	}
	// The other axes of the same entry are untouched by the new one.
	if got := byPattern["big-model"].Thinking.Style; got != domain.ThinkingHarmony {
		t.Errorf("big-model thinking style = %q; want harmony — the roster axis must not disturb its neighbours", got)
	}
	// And an entry that spells no axis carries no deltas, which is what keeps it the anchor it was.
	if small := byPattern["small-model"].Tools; !reflect.DeepEqual(small, domain.ToolRosterDelta{}) {
		t.Errorf("small-model tools axis = %+v; want the zero delta", small)
	}
}

// Axis PRESENCE is a fact of the FILE and is kept there (ADR 0057 decision 5): an entry that spells
// `tools:` — empty lists included — is distinguishable from one that leaves the key out, which is
// exactly what axis-wise resolution needs and what the domain value, carrying only the deltas, can
// no longer say once both arrive as the zero delta.
func TestProfileEntryRecordsWhetherItSpellsTheToolsAxis(t *testing.T) {
	t.Parallel()

	home := testConfigHome(t, `model-profiles:
  spells-it:
    tools: {}
  leaves-it-out:
    thinking:
      style: none
`)
	fc, err := parseConfigFile(filepath.Join(home, "config.yaml"), os.ReadFile, noNotify, true)
	if err != nil {
		t.Fatalf("parseConfigFile: %v", err)
	}
	if !fc.ModelProfiles["spells-it"].spellsToolsAxis() {
		t.Error("an entry writing `tools: {}` does not report the axis as spelled; an explicit empty " +
			"axis is how a deeper layer's roster is overridden")
	}
	if fc.ModelProfiles["leaves-it-out"].spellsToolsAxis() {
		t.Error("an entry with no `tools:` key reports the axis as spelled; absence is the inherit spelling")
	}
	// Both project to the same domain value, which is why presence cannot live there.
	spelled := fc.ModelProfiles["spells-it"].toModelProfile().Tools
	absent := fc.ModelProfiles["leaves-it-out"].toModelProfile().Tools
	if !reflect.DeepEqual(spelled, absent) {
		t.Errorf("the two entries project to %+v and %+v; both are the zero delta, and the difference "+
			"between them is a file fact only", spelled, absent)
	}
}

// The projection into the resolver carries the roster axis's PRESENCE beside the profile (ADR 0057
// decision 5), because that is the fact axis-wise resolution turns on: an entry that leaves `tools:`
// out defers the axis to the shipped tier, while one that writes it empty overrides that tier with
// no deltas at all — and the two project to the same domain value, so the profile alone cannot say
// which was written.
//
// The third spelling is the degenerate one YAML allows and a human writes by accident: a bare
// `tools:` key with nothing under it parses as NULL, which reaches the pointer as absent. It reads
// as "I said nothing about the roster", which is the safe half of the pair — the entry inherits
// rather than silently emptying a roster it never meant to touch.
func TestProfileEntriesCarryTheToolsAxisPresence(t *testing.T) {
	t.Parallel()

	home := testConfigHome(t, `model-profiles:
  empty-axis:
    tools: {}
  listed-axis:
    tools:
      disabled: [web_search]
  null-axis:
    tools:
  no-axis:
    thinking:
      style: none
`)
	fc, err := parseConfigFile(filepath.Join(home, "config.yaml"), os.ReadFile, noNotify, true)
	if err != nil {
		t.Fatalf("parseConfigFile: %v", err)
	}

	spelled := map[string]bool{}
	for _, entry := range toProfileEntries(fc.ModelProfiles) {
		spelled[entry.Pattern] = entry.SpellsTools
	}

	for pattern, want := range map[string]bool{
		"empty-axis":  true,
		"listed-axis": true,
		"null-axis":   false,
		"no-axis":     false,
	} {
		if spelled[pattern] != want {
			t.Errorf("entry %q reports the tools axis spelled = %v, want %v", pattern, spelled[pattern], want)
		}
	}
}

// Every roster list a config can spell is checked for names that are no tool, and every roster BLOCK
// for a name written under both halves — and each notice says WHICH key it is about, because the
// same list can now be written in four places and a complaint that does not name one sends the user
// hunting. None of them is ever a refusal: a roster being tuned must not be able to stop a session.
func TestApplyConfigRosterNoticesNameTheOffendingKey(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		yaml     string
		wantKey  string
		wantName string
	}{
		{
			name:     "an unknown name in the global disabled list",
			yaml:     "tools:\n  disabled: [grepp, grep]\n",
			wantKey:  "tools.disabled",
			wantName: "grepp",
		},
		{
			name:     "an unknown name in the global enabled list",
			yaml:     "tools:\n  enabled: [web_searchh, web_search]\n",
			wantKey:  "tools.enabled",
			wantName: "web_searchh",
		},
		{
			name:     "an unknown name in a profile's disabled list",
			yaml:     "model-profiles:\n  big-model:\n    tools:\n      disabled: [view_diffff]\n",
			wantKey:  "model-profiles.big-model.tools.disabled",
			wantName: "view_diffff",
		},
		{
			name:     "an unknown name in a profile's enabled list",
			yaml:     "model-profiles:\n  big-model:\n    tools:\n      enabled: [grepp]\n",
			wantKey:  "model-profiles.big-model.tools.enabled",
			wantName: "grepp",
		},
		{
			name:     "a name written under both halves of the global block",
			yaml:     "tools:\n  disabled: [grep]\n  enabled: [grep]\n",
			wantKey:  "tools lists",
			wantName: "grep",
		},
		{
			name:     "a name written under both halves of a profile's axis",
			yaml:     "model-profiles:\n  big-model:\n    tools:\n      disabled: [grep]\n      enabled: [grep]\n",
			wantKey:  "model-profiles.big-model.tools lists",
			wantName: "grep",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, tc.yaml)
			opts := Options{ConfigDir: home}
			var notices []string
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, func(n string) { notices = append(notices, n) }); err != nil {
				t.Fatalf("a roster complaint must not stop startup: %v", err)
			}
			var reported string
			for _, n := range notices {
				if strings.Contains(n, tc.wantKey) {
					reported = n
				}
			}
			switch {
			case reported == "":
				t.Fatalf("no notice named %q; got %v", tc.wantKey, notices)
			case !strings.Contains(reported, tc.wantName):
				t.Errorf("the notice must name the offending tool %q: %q", tc.wantName, reported)
			}
		})
	}
}

// The conflict notice says which way the clash is resolved, because a line that only reported the
// disagreement would leave the user guessing which tool they end up with. Disabled wins — the
// roster fails CLOSED (ADR 0057 decision 4) — and the wording has to say so.
func TestRosterConflictNoticeSaysDisabledWins(t *testing.T) {
	t.Parallel()

	notice := rosterConflictNotice("tools", domain.ToolRosterDelta{
		Disabled: []string{"grep", " view_diff "},
		Enabled:  []string{"view_diff", "grep"},
	})
	for _, want := range []string{"tools", "grep", "view_diff", "disabled wins"} {
		if !strings.Contains(notice, want) {
			t.Errorf("conflict notice %q does not carry %q", notice, want)
		}
	}
	// A block whose lists disagree about nothing says nothing at all.
	if quiet := rosterConflictNotice("tools", domain.ToolRosterDelta{
		Disabled: []string{"grep"}, Enabled: []string{"view_diff"},
	}); quiet != "" {
		t.Errorf("two lists naming different tools produced %q; want silence", quiet)
	}
}

// The `url-safety:` block round-trips to Options the way the roster above it does: both host lists
// parse in file order, each key stands on its own so a block naming one leaves the other empty, and
// an absent block configures no host layer at all — which is every host, subject to the SSRF floor
// no config key can reach. Entries travel VERBATIM through this package: normalising them to the
// form the transport dials belongs where the guard is built, not at the yaml seam.
func TestApplyConfigURLSafety(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		yaml      string
		wantAllow []string
		wantDeny  []string
	}{
		{
			name:      "both lists resolve in file order",
			yaml:      "url-safety:\n  allow-hosts: [docs.example.com, api.github.com]\n  deny-hosts: [ads.example.com]\n",
			wantAllow: []string{"docs.example.com", "api.github.com"},
			wantDeny:  []string{"ads.example.com"},
		},
		{
			name:     "a block naming only the deny list leaves the allow list empty",
			yaml:     "url-safety:\n  deny-hosts: [ads.example.com]\n",
			wantDeny: []string{"ads.example.com"},
		},
		{
			name:      "an entry travels as written, for the guard to normalise",
			yaml:      "url-safety:\n  allow-hosts: [Example.COM.]\n",
			wantAllow: []string{"Example.COM."},
		},
		{
			name: "an absent block configures no host layer",
			yaml: "mode: plan\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.yaml)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if len(opts.URLAllowHosts) != len(tt.wantAllow) || (tt.wantAllow != nil &&
				!reflect.DeepEqual(opts.URLAllowHosts, tt.wantAllow)) {
				t.Errorf("urlAllowHosts = %v; want %v", opts.URLAllowHosts, tt.wantAllow)
			}
			if len(opts.URLDenyHosts) != len(tt.wantDeny) || (tt.wantDeny != nil &&
				!reflect.DeepEqual(opts.URLDenyHosts, tt.wantDeny)) {
				t.Errorf("urlDenyHosts = %v; want %v", opts.URLDenyHosts, tt.wantDeny)
			}
		})
	}
}

// The servers config block parses into opts.servers: every entry, in file order, with all four
// fields — so the composition root can offer them as the servers this session may move to. It is
// file-only, like mcp-servers, and the two optional keys default empty (a keyless server with no
// model hint), which is what a plain local entry looks like. The optional `llama-launcher:` key
// travels the same way and UNRESOLVED, since only the composition root knows what `auto` means.
func TestApplyConfigServers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		want       []ServerEntry
	}{
		{
			name: "every entry resolves in file order, with all four fields",
			configYAML: `servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    model: gpt-oss-20b
  - name: rented-box
    endpoint: https://llm.example.com
    api-key: sk-rented-token
    model: qwen2.5-coder
server: workstation
`,
			want: []ServerEntry{
				{Name: "workstation", Endpoint: "http://192.168.64.1:1111", Model: "gpt-oss-20b"},
				{Name: "rented-box", Endpoint: "https://llm.example.com", APIKey: "sk-rented-token", Model: "qwen2.5-coder"},
			},
		},
		{
			name:       "api-key and model are optional (a keyless server, no hint)",
			configYAML: "servers:\n  - name: laptop\n    endpoint: http://127.0.0.1:1111\nserver: laptop\n",
			want:       []ServerEntry{{Name: "laptop", Endpoint: "http://127.0.0.1:1111"}},
		},
		{
			// The launcher key rides on the entry it describes, and reaches the root as written:
			// resolving `auto` is the composition root's job, not resolution's.
			name: "the optional llama-launcher key travels per entry, as written",
			configYAML: `servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    llama-launcher: auto
  - name: rented-box
    endpoint: https://llm.example.com
    llama-launcher: ~/elsewhere/launcher.yaml
  - name: openrouter
    endpoint: https://openrouter.ai/api/v1
server: workstation
`,
			want: []ServerEntry{
				{Name: "workstation", Endpoint: "http://192.168.64.1:1111", LlamaLauncher: "auto"},
				{Name: "rented-box", Endpoint: "https://llm.example.com", LlamaLauncher: "~/elsewhere/launcher.yaml"},
				{Name: "openrouter", Endpoint: "https://openrouter.ai/api/v1"},
			},
		},
		{
			// The recorded launch profile rides the entry whose launcher loads it, and reaches the
			// root as written: whether that profile still exists is asked at use time, not here.
			name: "the optional launch-profile pointer travels per entry, as written",
			configYAML: `servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    llama-launcher: auto
    launch-profile: gpt-oss-20b
  - name: laptop
    endpoint: http://127.0.0.1:1111
    llama-launcher: ~/elsewhere/launcher.yaml
server: workstation
`,
			want: []ServerEntry{
				{Name: "workstation", Endpoint: "http://192.168.64.1:1111", LlamaLauncher: "auto",
					LaunchProfile: "gpt-oss-20b"},
				{Name: "laptop", Endpoint: "http://127.0.0.1:1111", LlamaLauncher: "~/elsewhere/launcher.yaml"},
			},
		},
		{
			// The cap is a pin per entry (ADR 0039 decision 2): a positive value travels as written,
			// and both spellings of unset — the absent key and an explicit 0 — resolve to the same
			// zero, which is what tells the resolver to ask the server instead.
			name: "the optional parallel-agents cap travels per entry, absent and 0 alike",
			configYAML: `servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    parallel-agents: 4
  - name: single-slot
    endpoint: http://192.168.64.1:2222
    parallel-agents: 1
  - name: explicit-zero
    endpoint: http://192.168.64.1:3333
    parallel-agents: 0
  - name: openrouter
    endpoint: https://openrouter.ai/api/v1
server: workstation
`,
			want: []ServerEntry{
				{Name: "workstation", Endpoint: "http://192.168.64.1:1111", ParallelAgents: 4},
				{Name: "single-slot", Endpoint: "http://192.168.64.1:2222", ParallelAgents: 1},
				{Name: "explicit-zero", Endpoint: "http://192.168.64.1:3333"},
				{Name: "openrouter", Endpoint: "https://openrouter.ai/api/v1"},
			},
		},
		{
			// The Sub-agent server's keys (ADR 0045, as the root `sub-agents-server:` key recast
			// them): the delegation posture — an explicit `bypass: false` surviving as a value, not
			// as an absent key — and the window pin, both legal on ANY entry because they describe
			// the server, with the root key naming which entry the posture currently governs.
			name: "the delegation posture keys and the context-window pin travel per entry",
			configYAML: `servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    context-window: 65536
  - name: grunt-box
    endpoint: http://192.168.64.1:2222
    model: qwen3-4b
    bypass: false
    context-window: 32768
server: workstation
sub-agents-server: grunt-box
`,
			want: []ServerEntry{
				{Name: "workstation", Endpoint: "http://192.168.64.1:1111", ContextWindow: 65536},
				{
					Name: "grunt-box", Endpoint: "http://192.168.64.1:2222", Model: "qwen3-4b",
					Bypass:        boolptr(false),
					ContextWindow: 32768,
				},
			},
		},
		{
			// The posture keys are legal on ANY entry now that the root key names the target and can
			// move mid-session (`/sub-agents-server`): an entry nothing currently delegates to still
			// describes what delegations to it WOULD run as, so the file loads rather than refusing.
			name: "delegation posture keys load on an entry the root key does not name",
			configYAML: `servers:
  - name: box
    endpoint: http://one:1111
    bypass: true
  - name: other
    endpoint: http://two:1111
server: box
`,
			want: []ServerEntry{
				{Name: "box", Endpoint: "http://one:1111", Bypass: boolptr(true)},
				{Name: "other", Endpoint: "http://two:1111"},
			},
		},
		{
			// An entry names ONE key source, and all three spellings travel to the composition root
			// exactly as written: resolving one is a first-use question there, never resolution's.
			// The plaintext marker rides the literal key it silences the migration offer for.
			name: "each key source travels per entry, the plaintext marker beside the literal",
			configYAML: `servers:
  - name: rented-box
    endpoint: https://llm.example.com
    api-key: sk-rented-token
    plaintext-key-ok: true
  - name: keychain-box
    endpoint: https://llm.example.com
    api-key-cmd: security find-generic-password -s apogee -a keychain-box -w
  - name: openrouter
    endpoint: https://openrouter.ai/api/v1
    api-key-env: OPENROUTER_API_KEY
  - name: laptop
    endpoint: http://127.0.0.1:1111
server: laptop
`,
			want: []ServerEntry{
				{
					Name: "rented-box", Endpoint: "https://llm.example.com",
					APIKey: "sk-rented-token", PlaintextKeyOK: true,
				},
				{
					Name: "keychain-box", Endpoint: "https://llm.example.com",
					APIKeyCmd: "security find-generic-password -s apogee -a keychain-box -w",
				},
				{Name: "openrouter", Endpoint: "https://openrouter.ai/api/v1", APIKeyEnv: "OPENROUTER_API_KEY"},
				{Name: "laptop", Endpoint: "http://127.0.0.1:1111"},
			},
		},
		{
			// The reply ceiling is the window pin's idiom verbatim (ADR 0046): a positive value
			// travels as written, and both spellings of unset — the absent key and an explicit 0 —
			// resolve to the same zero, which is what tells the engine to derive the cap instead.
			name: "the optional max-output-tokens cap travels per entry, absent and 0 alike",
			configYAML: `servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    max-output-tokens: 8192
  - name: explicit-zero
    endpoint: http://192.168.64.1:2222
    max-output-tokens: 0
  - name: openrouter
    endpoint: https://openrouter.ai/api/v1
server: workstation
`,
			want: []ServerEntry{
				{Name: "workstation", Endpoint: "http://192.168.64.1:1111", MaxOutputTokens: 8192},
				{Name: "explicit-zero", Endpoint: "http://192.168.64.1:2222"},
				{Name: "openrouter", Endpoint: "https://openrouter.ai/api/v1"},
			},
		},
		{
			// The forced thinking-effort dialect rides the entry it describes and reaches the root
			// as written (ADR 0060 decision 3): mapping the word onto a wire is the provider
			// package's job, and `auto` — like the absent key — travels as the word the user wrote.
			name: "the optional effort-dialect override travels per entry, as written",
			configYAML: `servers:
  - name: openai
    endpoint: https://api.openai.com/v1
    effort-dialect: openai
  - name: vllm
    endpoint: http://192.168.64.1:8000
    effort-dialect: kwargs
  - name: fussy
    endpoint: https://llm.example.com
    effort-dialect: off
  - name: detected
    endpoint: http://192.168.64.1:1111
    effort-dialect: auto
  - name: absent
    endpoint: http://192.168.64.1:2222
server: openai
`,
			want: []ServerEntry{
				{Name: "openai", Endpoint: "https://api.openai.com/v1", EffortDialect: "openai"},
				{Name: "vllm", Endpoint: "http://192.168.64.1:8000", EffortDialect: "kwargs"},
				{Name: "fussy", Endpoint: "https://llm.example.com", EffortDialect: "off"},
				{Name: "detected", Endpoint: "http://192.168.64.1:1111", EffortDialect: "auto"},
				{Name: "absent", Endpoint: "http://192.168.64.1:2222"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, tt.configYAML)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if !reflect.DeepEqual(opts.Servers, tt.want) {
				t.Errorf("opts.servers = %#v; want %#v", opts.Servers, tt.want)
			}
		})
	}
}

// An entry that could never be switched to is a loud startup error that counts the offending entry
// out — not a row that fails at the moment of the switch, and not a name that silently resolves to
// whichever entry came first.
func TestApplyConfigServersInvalid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		wantErr    []string
	}{
		{
			name:       "an entry with no name",
			configYAML: "servers:\n  - endpoint: http://box:1111\n",
			wantErr:    []string{"servers: entry 1", "http://box:1111", "has no name"},
		},
		{
			name:       "an entry whose name is only whitespace",
			configYAML: "servers:\n  - name: \"   \"\n    endpoint: http://box:1111\n",
			wantErr:    []string{"servers: entry 1", "has no name"},
		},
		{
			name:       "an entry with no endpoint",
			configYAML: "servers:\n  - name: workstation\n",
			wantErr:    []string{"servers: entry 1", "workstation", "has no endpoint"},
		},
		{
			name:       "an entry whose endpoint is only whitespace",
			configYAML: "servers:\n  - name: workstation\n    endpoint: \"  \"\n",
			wantErr:    []string{"servers: entry 1", "workstation", "has no endpoint"},
		},
		{
			name:       "two entries sharing one name",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n  - name: box\n    endpoint: http://two:1111\n",
			wantErr:    []string{"servers: entry 2", "box", "already has that name"},
		},
		{
			// The names are canonical by the time the dedup sees them, so padding is not a second
			// entry nobody could ever select — it is the same name written twice.
			name: "two entries whose names differ only in padding",
			configYAML: "servers:\n  - name: \" box \"\n    endpoint: http://one:1111\n" +
				"  - name: box\n    endpoint: http://two:1111\n",
			wantErr: []string{"servers: entry 2", "box", "already has that name"},
		},
		{
			// The whole list is checked, so a defect below a usable entry is still named.
			name:       "a defect after a well-formed entry",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n  - name: other\n",
			wantErr:    []string{"servers: entry 2", "other", "has no endpoint"},
		},
		{
			// One key comes from ONE place, so a second source is the duplicate-name defect wearing
			// another key — and the refusal names every source the entry set, because choosing
			// between them is the fix.
			name: "an entry setting both a literal key and a command",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    api-key: sk-token\n    api-key-cmd: pass show apogee/box\n",
			wantErr: []string{"servers: entry 1", "box", "sets api-key: and api-key-cmd:", "ONE source"},
		},
		{
			name: "an entry setting both a literal key and a variable name",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    api-key: sk-token\n    api-key-env: BOX_API_KEY\n",
			wantErr: []string{"servers: entry 1", "box", "sets api-key: and api-key-env:", "ONE source"},
		},
		{
			name: "an entry setting both a command and a variable name",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    api-key-cmd: pass show apogee/box\n    api-key-env: BOX_API_KEY\n",
			wantErr: []string{"servers: entry 1", "box", "sets api-key-cmd: and api-key-env:", "ONE source"},
		},
		{
			name: "an entry setting all three key sources",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    api-key: sk-token\n    api-key-cmd: pass show apogee/box\n    api-key-env: BOX_API_KEY\n",
			wantErr: []string{
				"servers: entry 1", "box", "sets api-key:, api-key-cmd: and api-key-env:", "ONE source",
			},
		},
		{
			// The `llama-launcher:` reasoning: a value that is only whitespace reads as configured
			// while naming nothing, and leaving the key out is already how "no key" is spelled.
			name: "an entry whose api-key-cmd is only whitespace",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    api-key-cmd: \"   \"\n",
			wantErr: []string{"servers: entry 1", "box", "api-key-cmd: is only whitespace", "remove the key"},
		},
		{
			name: "an entry whose api-key-env is only whitespace",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    api-key-env: \" \"\n",
			wantErr: []string{"servers: entry 1", "box", "api-key-env: is only whitespace", "remove the key"},
		},
		{
			// The marker only silences the offer to migrate a PLAINTEXT key, so on an entry whose
			// key comes from anywhere else it is configured while doing nothing.
			name: "the plaintext marker on an entry whose key comes from a command",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    api-key-cmd: pass show apogee/box\n    plaintext-key-ok: true\n",
			wantErr: []string{"servers: entry 1", "box", "plaintext-key-ok: true without an api-key:", "remove it"},
		},
		{
			name: "the plaintext marker on a keyless entry",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"  - name: other\n    endpoint: http://two:1111\n    plaintext-key-ok: true\n",
			wantErr: []string{"servers: entry 2", "other", "plaintext-key-ok: true without an api-key:"},
		},
		{
			name: "an entry whose llama-launcher value is only whitespace",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    llama-launcher: \"   \"\n",
			wantErr: []string{"servers: entry 1", "box", "llama-launcher: is only whitespace", "set auto"},
		},
		{
			// Absent is already the off state, so a second spelling of it is a defect in the file.
			name: "an entry spelling the launcher off",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    llama-launcher: off\n",
			wantErr: []string{"servers: entry 1", "box", "off is not a value", "remove the key"},
		},
		{
			name: "an entry spelling the launcher OFF in another casing",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    llama-launcher: \" OFF \"\n",
			wantErr: []string{"servers: entry 1", "box", "off is not a value", "remove the key"},
		},
		{
			// A launcher on another machine is an mcp-servers: entry; this key takes a local path.
			name: "an entry whose llama-launcher value is a URL",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    llama-launcher: http://192.168.64.1:7331/mcp\n",
			wantErr: []string{"servers: entry 1", "box", "looks like a URL", "mcp-servers:"},
		},
		{
			name: "a launcher defect below a well-formed entry",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"  - name: other\n    endpoint: http://two:1111\n    llama-launcher: off\n",
			wantErr: []string{"servers: entry 2", "other", "off is not a value"},
		},
		{
			// The pointer names a profile the launcher loads, so on an entry apogee cannot launch
			// there is nothing to actuate it — the lone-key defect the `llama-launcher` checks share.
			name: "an entry pointing at a launch profile with no launcher to load it",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    launch-profile: gpt-oss-20b\n",
			wantErr: []string{"servers: entry 1", "box", "launch-profile: \"gpt-oss-20b\" without a llama-launcher:",
				"llama-launcher: auto"},
		},
		{
			name: "an entry whose launch-profile value is only whitespace",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    llama-launcher: auto\n    launch-profile: \"   \"\n",
			wantErr: []string{"servers: entry 1", "box", "launch-profile: is only whitespace", "remove the key"},
		},
		{
			name: "a launch-profile defect below a well-formed entry",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n    llama-launcher: auto\n" +
				"  - name: other\n    endpoint: http://two:1111\n    launch-profile: qwen3\n",
			wantErr: []string{"servers: entry 2", "other", "without a llama-launcher:"},
		},
		{
			// Absent and 0 already mean discover and every N ≥ 1 is a pin, so a negative cap is the
			// one parallel-agents value with nothing left to mean.
			name: "an entry whose parallel-agents cap is negative",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    parallel-agents: -1\n",
			wantErr: []string{"servers: entry 1", "box", "parallel-agents: -1 is negative", "1 or more"},
		},
		{
			name: "a negative cap below a well-formed entry",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"  - name: other\n    endpoint: http://two:1111\n    parallel-agents: -4\n",
			wantErr: []string{"servers: entry 2", "other", "parallel-agents: -4 is negative"},
		},
		{
			// The window pin is refused on the parallel-agents reasoning: absent and 0 already mean
			// observe, every N ≥ 1 is a pin, so a negative number has nothing left to mean. It is
			// refused one layer earlier than its neighbours, at the DECODE (TokenCount), which is what
			// makes a fractional value impossible to floor — and the price is the locator: yaml.v3
			// hands a scalar Unmarshaler the value node alone, never the key above it or the list
			// index it hangs under, so the refusal names the key and the line instead of entry 1
			// ("box"). The whole table of decode refusals is
			// TestApplyConfigContextWindowRefusesAFractionOrANegative's.
			name: "an entry whose context-window pin is negative",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    context-window: -8192\n",
			wantErr: []string{"context-window", "0 or more"},
		},
		{
			// The working room is refused on the window pin's reasoning one key over: absent and 0
			// already mean "work in the whole window", every N ≥ 1 is a bound, so a negative one has
			// nothing left to mean.
			name: "an entry whose working-window is negative",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    working-window: -8192\n",
			wantErr: []string{"servers: entry 1", "box", "working-window: -8192 is negative", "1 or more"},
		},
		{
			// And the one refusal the room has that no other pin does: it is the space INSIDE the
			// window, so a bound above this entry's own pin is a ceiling above its roof. The refusal
			// names both numbers, because which of the two is wrong is the user's call.
			name: "an entry working in more room than its own context-window pins",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    context-window: 200000\n    working-window: 300000\n",
			wantErr: []string{"servers: entry 1", "box", "working-window: 300000 is larger",
				"context-window: 200000"},
		},
		{
			// The reply ceiling is refused on that same reasoning (ADR 0046): absent and 0 mean
			// derive, every N ≥ 1 is a pin, so a negative cap has nothing left to mean.
			name: "an entry whose max-output-tokens cap is negative",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    max-output-tokens: -4096\n",
			wantErr: []string{"servers: entry 1", "box", "max-output-tokens: -4096 is negative", "1 or more"},
		},
		{
			// The dialect key is an ENUM, so its defect is a word that names nothing rather than a
			// number nothing can spend (ADR 0060 decision 3) — and the refusal names the entry, the
			// key and the words that may stand there.
			name: "an entry whose effort-dialect names no dialect",
			configYAML: "servers:\n  - name: box\n    endpoint: http://one:1111\n" +
				"    effort-dialect: bogus\n",
			wantErr: []string{
				"servers: entry 1", "box", `effort-dialect: "bogus" is not a dialect`,
				"auto", "kwargs", "reasoning", "openai", "off",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.configYAML)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
			if err == nil {
				t.Fatalf("ApplyConfig = nil error; want the entry refused (opts.servers = %#v)", opts.Servers)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q; want it to contain %q", err, want)
				}
			}
		})
	}
}

// SubAgentsServerTarget is the same lookup one key out: the entry the root `sub-agents-server:`
// key names. Not-found is again the ordinary answer rather than a defect — an unset key means no
// target is configured, and a name no entry carries is answered here, with the notice the key's
// comment promises, rather than by refusing the file that holds it.
func TestSubAgentsServerTarget(t *testing.T) {
	t.Parallel()
	entries := []ServerEntry{
		{Name: "workstation", Endpoint: "http://one:1111"},
		{Name: "grunt-box", Endpoint: "http://two:1111"},
	}
	tests := []struct {
		name    string
		entries []ServerEntry
		key     string
		want    string
	}{
		{
			name:    "the named entry is returned whole, wherever it sits in the list",
			entries: entries,
			key:     "grunt-box",
			want:    "grunt-box",
		},
		{
			name:    "an empty key is not found — delegations stay on the session's own server",
			entries: entries,
		},
		{
			name:    "a name no entry carries is not found rather than an error",
			entries: entries,
			key:     "retired-box",
		},
		{name: "an empty list is not found", key: "grunt-box"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, found := SubAgentsServerTarget(tt.entries, tt.key)
			if found != (tt.want != "") {
				t.Fatalf("SubAgentsServerTarget(%q) found = %v, want %v", tt.key, found, tt.want != "")
			}
			if got.Name != tt.want {
				t.Errorf("SubAgentsServerTarget(%q) = %q, want %q", tt.key, got.Name, tt.want)
			}
		})
	}
}

// The root key round-trips: a file that states it lands on the Options field, and a file that omits
// it leaves the field empty — the opt-in default, where delegations run on the session's upstream.
func TestApplyConfigSubAgentsServer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "the key names the delegation target",
			yaml: "sub-agents-server: grunt-box\n",
			want: "grunt-box",
		},
		{
			name: "a name no entry carries is carried through rather than refused",
			yaml: "sub-agents-server: retired-box\n",
			want: "retired-box",
		},
		{name: "the key absent leaves no target named"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			const servers = `servers:
  - name: workstation
    endpoint: http://one:1111
  - name: grunt-box
    endpoint: http://two:1111
server: workstation
`
			home := testConfigHome(t, servers+tt.yaml)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false },
				func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.SubAgentsServer != tt.want {
				t.Errorf("SubAgentsServer = %q, want %q", opts.SubAgentsServer, tt.want)
			}
		})
	}
}

// The gate over the key above resolves to a TYPED value, and an absent key resolves to `fixed` —
// the behaviour of every session before the key existed, so the feature is opt-in. A word outside
// the two is a loud startup error naming BOTH of them: with no refusal the file would read as
// configured while the model went on never being offered the choice, and a message that named only
// what was wrong would leave the reader guessing at what is right.
func TestApplyConfigSubAgentsChoice(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		yaml    string
		want    SubAgentsChoice
		wantErr []string // substrings the startup error must carry; nil ⇒ the config is accepted
	}{
		{name: "the key absent resolves to fixed", want: SubAgentsChoiceFixed},
		{name: "fixed stated outright", yaml: "sub-agents-choice: fixed\n", want: SubAgentsChoiceFixed},
		{name: "model hands the choice to the top-level model", yaml: "sub-agents-choice: model\n", want: SubAgentsChoiceModel},
		{
			name:    "a word outside the two errors, naming the key and both values",
			yaml:    "sub-agents-choice: banana\n",
			wantErr: []string{"sub-agents-choice", "banana", "fixed", "model"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, tt.yaml)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false },
				func(string) string { return "" }, os.ReadFile, noNotify)
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("ApplyConfig with %q: want an error, got nil", tt.yaml)
				}
				for _, want := range tt.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q; want it to contain %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.SubAgentsChoice != tt.want {
				t.Errorf("SubAgentsChoice = %q, want %q", opts.SubAgentsChoice, tt.want)
			}
		})
	}
}

// The context gate resolves to a switch, and an absent key resolves to off: `context` is a
// model-facing argument, so it ships off until bench evidence turns it on (ADR 0087 D8). A word
// outside the two — a YAML `true` included — is a startup error naming the key, since a value read
// as either switch would leave the file saying something the session does not do.
func TestApplyConfigSubAgentsContext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		yaml    string
		want    bool
		wantErr []string // substrings the startup error must carry; nil ⇒ the config is accepted
	}{
		{name: "the key absent resolves to off"},
		{name: "off stated outright", yaml: "sub-agents-context: off\n"},
		{name: "on offers the argument", yaml: "sub-agents-context: on\n", want: true},
		{
			name:    "a word outside the two errors, naming the key and both values",
			yaml:    "sub-agents-context: maybe\n",
			wantErr: []string{"sub-agents-context", "maybe", "off", "on"},
		},
		{
			name:    "a YAML true is not a context word",
			yaml:    "sub-agents-context: true\n",
			wantErr: []string{"sub-agents-context", "true"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, tt.yaml)
			opts := Options{ConfigDir: home}

			err := ApplyConfig(&opts, func(string) bool { return false },
				func(string) string { return "" }, os.ReadFile, noNotify)

			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("ApplyConfig with %q: want an error, got nil", tt.yaml)
				}
				for _, want := range tt.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q; want it to contain %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.SubAgentsContext != tt.want {
				t.Errorf("SubAgentsContext = %v, want %v", opts.SubAgentsContext, tt.want)
			}
		})
	}
}

// The `mechanisms:` key is gone from the schema entirely: the catalogue it named is gone (ADR 0071),
// the /settings row went with it (ADR 0076 decision 1), the Options field and the registry-free
// accessor that carried it went with ADR 0076 A6, and a config still carrying the block is STRIPPED
// at startup with a note naming the Floor key that governs each promoted row now (configmigrate.go).
// This holds the half that survives — no row, no field, no refusal — while configmigrate_test.go
// holds the strip itself.
func TestMechanismsKeyIsStrippedAndHasNoRegistryRow(t *testing.T) {
	t.Parallel()
	if row, ok := LookupKey("mechanisms"); ok {
		t.Errorf("registry describes %q (%s) — the /settings row went with the catalogue (ADR 0076)",
			row.Path, row.Kind)
	}
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "mechanisms:\n  grammar: true\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v — a saved configuration naming a retired row must never be refused", err)
	}
	rewritten, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("read back config.yaml: %v", err)
	}
	if strings.Contains(string(rewritten), "mechanisms:") {
		t.Error("the `mechanisms:` block survived the startup read; the key has no field to reach any more")
	}
}

// The present config block parses into opts.present (ADR 0019): all five keys, file-only like
// the blocks around it, so the composition root can build the ladder's mechanisms from them.
func TestApplyConfigPresent(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `present:
  auto-open: false
  command: "zed {path}"
  command-on-model-documents: true
  port: 8934
  host: 192.168.64.2
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := PresentSettings{
		AutoOpen: false, Command: "zed {path}", CommandOnModelDocuments: true,
		Port: 8934, Host: "192.168.64.2",
	}
	if opts.Present != want {
		t.Errorf("opts.present = %+v; want %+v", opts.Present, want)
	}
}

// present.command-on-model-documents defaults OFF, which is the whole of the gate it opens: a
// block that configures a command but never writes the key must not read as consent to run that
// command on a document the model named. Both silences are pinned — the key absent from a present
// block, and the block absent altogether — because the key's default is the opposite of
// auto-open's and a resolution that leaned on the block's presence would pass one and fail the
// other.
func TestApplyConfigPresentCommandOnModelDocumentsDefaultsOff(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		yaml string
	}{
		{name: "a present block that never writes the key", yaml: "present:\n  command: \"sh {path}\"\n"},
		{name: "no present block at all", yaml: ""},
		{name: "the key written false", yaml: "present:\n  command-on-model-documents: false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tc.yaml)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.Present.CommandOnModelDocuments {
				t.Error("present.command-on-model-documents resolved true; want off unless the file says otherwise")
			}
		})
	}
}

// A present block that sets ONE key leaves the other four at their defaults — the reason
// auto-open is a pointer on the on-disk schema. Setting `port:` alone must not read as
// `auto-open: false` and silently disable the rung the feature exists for.
func TestApplyConfigPresentPartialKeepsDefaults(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = "present:\n  port: 8934\n"
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := PresentSettings{AutoOpen: true, Port: 8934}
	if opts.Present != want {
		t.Errorf("opts.present = %+v; want %+v (an absent auto-open keeps the default)", opts.Present, want)
	}
}

// With no present block at all, the ladder's defaults stand: auto-open ON (the headline want —
// a run on the user's own desktop opens the deliverable), no command override, an ephemeral
// port, and a detected advertise host.
func TestApplyConfigNoPresentDefaultsAutoOpen(t *testing.T) {
	t.Parallel()
	opts := Options{ConfigDir: testConfigHome(t, "")} // nothing but a startup server
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if want := (PresentSettings{AutoOpen: true}); opts.Present != want {
		t.Errorf("opts.present = %+v; want %+v (no block ⇒ auto-open on, everything else zero)", opts.Present, want)
	}
}

// An out-of-range present.port is a loud startup error naming the key, not a degraded rung at
// the first presentation: the doc server would fail at the listen, deep inside a Turn, where all
// the user would see is "could not serve" with no hint that a config typo caused it.
func TestApplyConfigPresentPortRangeErrors(t *testing.T) {
	t.Parallel()
	for _, port := range []string{"-1", "65536", "99999"} {
		home := testConfigHome(t, "")
		configYAML := "present:\n  port: " + port + "\n"
		writeConfigHome(t, home, configYAML)
		opts := Options{ConfigDir: home}
		err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
		if err == nil {
			t.Errorf("ApplyConfig with present.port %s: want an error, got nil", port)
			continue
		}
		if !strings.Contains(err.Error(), "present.port") {
			t.Errorf("error = %q; want it to name the present.port key", err)
		}
	}

	// The boundaries themselves are valid: 0 (ephemeral, the default) and 65535.
	for _, port := range []string{"0", "65535"} {
		home := testConfigHome(t, "")
		configYAML := "present:\n  port: " + port + "\n"
		writeConfigHome(t, home, configYAML)
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
			t.Errorf("ApplyConfig with present.port %s: %v", port, err)
		}
	}
}

// The four system-prompt keys parse into opts.systemPrompt (ADR 0023, ADR 0067): the global prompt,
// the per-model overrides and the appended layers, file-only like the blocks around them. This is the end-to-end proof that
// the keys reach the composition root, which is where ResolveSystemPrompt then selects one.
func TestApplyConfigSystemPrompt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		want       SystemPromptSettings
	}{
		{
			name:       "an inline prompt reaches the global source",
			configYAML: "system-prompt-text: \"hi {{workspace}}\"\n",
			want:       SystemPromptSettings{Global: PromptSource{Text: "hi {{workspace}}"}},
		},
		{
			// Every key spelling at once, in the only shape that is legal: text and file at ONE
			// level contradict each other (validate refuses that), so the global carries the file
			// spelling and the per-model entries carry one each.
			name: "a global file and both per-model spellings populate every field",
			configYAML: `system-prompt-file: prompts/global.md
system-prompt-models:
  qwen2.5-coder:
    system-prompt-text: "code first, prose second"
  gpt-oss-20b:
    system-prompt-file: ~/prompts/gpt-oss.md
`,
			want: SystemPromptSettings{
				Global: PromptSource{File: "prompts/global.md"},
				Models: map[string]PromptSource{
					"qwen2.5-coder": {Text: "code first, prose second"},
					"gpt-oss-20b":   {File: "~/prompts/gpt-oss.md"},
				},
			},
		},
		{
			// The additive channel (ADR 0067), in listed order and beside a selected prompt: the
			// layers are carried as written, both spellings, and neither replaces the global one.
			name: "layers parse in listed order beside the selected prompt",
			configYAML: `system-prompt-text: "be brief"
system-prompt-layers:
  - text: "prefer tables"
  - file: ~/prompts/house-style.md
  - text: "cite the file you read"
`,
			want: SystemPromptSettings{
				Global: PromptSource{Text: "be brief"},
				Layers: []SystemPromptLayer{
					{Text: "prefer tables"},
					{File: "~/prompts/house-style.md"},
					{Text: "cite the file you read"},
				},
			},
		},
		{
			// A layer needs no prompt above it: the settings carry it alone. Configuring layers is not
			// configuring a prompt (ADR 0067 §3), so with nothing else set the ladder selects nothing
			// and the run sends the layers alone — the embedded default never fires behind them.
			name: "layers alone reach the settings without a configured prompt",
			configYAML: `system-prompt-layers:
  - file: layers/house.md
`,
			want: SystemPromptSettings{Layers: []SystemPromptLayer{{File: "layers/house.md"}}},
		},
		{
			name:       "no system-prompt key leaves the zero value — no prompt",
			configYAML: "mode: plan\n",
			want:       SystemPromptSettings{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.configYAML)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if !reflect.DeepEqual(opts.SystemPrompt, tt.want) {
				t.Errorf("opts.systemPrompt = %+v; want %+v", opts.SystemPrompt, tt.want)
			}
		})
	}
}

// The structural half of the system-prompt checks (ADR 0023): the contradictions that are defects
// in the FILE, independent of this machine and of the model that will be resolved — so they are
// refused for every level, including entries this host will never select. Whether a file reads and
// whether its placeholders are known belong to the selected source alone (TestResolveSystemPrompt).
func TestSystemPromptSettingsValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		sp   SystemPromptSettings
		// wantErr are the substrings the message must carry; empty ⇒ the block must validate.
		wantErr []string
	}{
		{name: "an inline prompt alone", sp: SystemPromptSettings{Global: PromptSource{Text: "hi"}}},
		{name: "a file prompt alone", sp: SystemPromptSettings{Global: PromptSource{File: "p.md"}}},
		{name: "nothing configured at all", sp: SystemPromptSettings{}},
		{
			name:    "both spellings at the global level",
			sp:      SystemPromptSettings{Global: PromptSource{Text: "hi", File: "p.md"}},
			wantErr: []string{"system-prompt-text", "system-prompt-file", "both"},
		},
		{
			name:    "both spellings in one model entry",
			sp:      SystemPromptSettings{Models: map[string]PromptSource{"qwen2.5-coder": {Text: "hi", File: "p.md"}}},
			wantErr: []string{`system-prompt-models["qwen2.5-coder"]`, "system-prompt-text", "system-prompt-file"},
		},
		{
			name:    "a model entry that sets neither spelling",
			sp:      SystemPromptSettings{Models: map[string]PromptSource{"qwen2.5-coder": {}}},
			wantErr: []string{`system-prompt-models["qwen2.5-coder"]`, "neither"},
		},
		{
			name: "a layer alone",
			sp:   SystemPromptSettings{Layers: []SystemPromptLayer{{Text: "prefer tables"}}},
		},
		{
			// A layer is named by POSITION, since the list has no key to quote.
			name:    "a layer that sets neither spelling",
			sp:      SystemPromptSettings{Layers: []SystemPromptLayer{{}}},
			wantErr: []string{"system-prompt-layers[0]", "neither"},
		},
		{
			name:    "a layer that sets both spellings",
			sp:      SystemPromptSettings{Layers: []SystemPromptLayer{{Text: "hi", File: "p.md"}}},
			wantErr: []string{"system-prompt-layers[0]", "both"},
		},
		{
			name: "a well-formed model entry beside a global prompt",
			sp: SystemPromptSettings{
				Global: PromptSource{Text: "hi"},
				Models: map[string]PromptSource{"qwen2.5-coder": {File: "p.md"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.sp.Validate()
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatalf("validate: %v; want the block to validate", err)
				}
				return
			}
			if err == nil {
				t.Fatal("validate: want an error, got nil")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q; want it to contain %q", err, want)
				}
			}
		})
	}
}

// ResolveSystemPrompt collapses the block into the ONE template this session runs with, for the
// RESOLVED model (ADR 0023): whole-entry replacement on an exact model match, an inert entry for
// every other model, `~` and apogee-home-relative file paths, and the two checks that belong to
// the selected source alone — the file must read and the placeholders must be the known four.
//
// And the rung ADR 0064 §2 added beneath all of them: with nothing configured anywhere the
// EMBEDDED default is what this session runs on, and only `use-default-prompt: false` — the flag
// this table spells inverted — brings back the promptless run. The flag is inert wherever a prompt
// is configured, which is what the two paired cases pin.
//
// And the channel that is NOT a rung (ADR 0067): the layers append after whatever the ladder
// selected, in listed order, joined by a blank line. Three of their cases are the load-bearing
// ones — layers alone send the layers alone (the embedded default does not fire behind them), a
// per-model entry that replaced the global prompt does not replace the layers, and an empty layer
// list leaves every resolution above byte-identical to what it was before the key existed.
func TestResolveSystemPrompt(t *testing.T) {
	// Deliberately NOT parallel: the `~` case redirects the environment os.UserHomeDir reads.
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)        // POSIX
	t.Setenv("USERPROFILE", userHome) // Windows
	home := testConfigHome(t, "")     // the apogee home a relative path resolves against
	absFile := filepath.Join(t.TempDir(), "absolute.md")

	files := map[string]string{
		absFile: "from an absolute path",
		filepath.Join(home, "prompts", "relative.md"):  "from the apogee home",
		filepath.Join(userHome, "prompts", "user.md"):  "from the user home",
		filepath.Join(home, "prompts", "per-model.md"): "the per-model file",
		filepath.Join(home, "prompts", "layer.md"):     "the layer file",
		filepath.Join(userHome, "prompts", "layer.md"): "the user-home layer",
	}
	readFile := func(path string) ([]byte, error) {
		if content, ok := files[path]; ok {
			return []byte(content), nil
		}
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}

	const model = "gpt-oss-20b"
	tests := []struct {
		name string
		sp   SystemPromptSettings
		// noDefault is `use-default-prompt: false`. It is spelled inverted so the zero value is the
		// KEY's default (true): every case that configures a prompt resolves the same either way,
		// which is the point of the flag, and only the nothing-configured pair has to say so.
		noDefault bool
		want      string
		// wantErr are the substrings the message must carry; empty ⇒ want must be returned.
		wantErr []string
	}{
		{
			name: "the global inline prompt is selected",
			sp:   SystemPromptSettings{Global: PromptSource{Text: "hi {{workspace}}"}},
			want: "hi {{workspace}}",
		},
		{
			name: "a matching model entry replaces the global prompt",
			sp: SystemPromptSettings{
				Global: PromptSource{Text: "the global prompt"},
				Models: map[string]PromptSource{model: {Text: "the per-model prompt"}},
			},
			want: "the per-model prompt",
		},
		{
			name: "a matching entry with only a file replaces a global text whole",
			sp: SystemPromptSettings{
				Global: PromptSource{Text: "the global prompt"},
				Models: map[string]PromptSource{model: {File: "prompts/per-model.md"}},
			},
			want: "the per-model file",
		},
		{
			name: "an entry naming another model is inert and its file is never read",
			sp: SystemPromptSettings{
				Global: PromptSource{Text: "the global prompt"},
				Models: map[string]PromptSource{"some-other-model": {File: "prompts/absent.md"}},
			},
			want: "the global prompt",
		},
		{
			name: "nothing configured resolves the embedded default",
			sp:   SystemPromptSettings{},
			want: DefaultSystemPrompt(),
		},
		{
			name:      "nothing configured with use-default-prompt false sends no prompt",
			sp:        SystemPromptSettings{},
			noDefault: true,
			want:      "",
		},
		{
			name:      "a configured prompt is unaffected by use-default-prompt false",
			sp:        SystemPromptSettings{Global: PromptSource{Text: "hi {{workspace}}"}},
			noDefault: true,
			want:      "hi {{workspace}}",
		},
		{
			name: "a matching model entry wins over the embedded default",
			sp: SystemPromptSettings{
				Models: map[string]PromptSource{model: {Text: "the per-model prompt"}},
			},
			want: "the per-model prompt",
		},
		{
			name: "an absolute file is read as written",
			sp:   SystemPromptSettings{Global: PromptSource{File: absFile}},
			want: "from an absolute path",
		},
		{
			name: "a relative file resolves against the apogee home",
			sp:   SystemPromptSettings{Global: PromptSource{File: filepath.Join("prompts", "relative.md")}},
			want: "from the apogee home",
		},
		{
			name: "a ~-prefixed file resolves against the user home",
			sp:   SystemPromptSettings{Global: PromptSource{File: "~/prompts/user.md"}},
			want: "from the user home",
		},
		{
			name:    "an unreadable selected file names the key and the path",
			sp:      SystemPromptSettings{Global: PromptSource{File: filepath.Join("prompts", "absent.md")}},
			wantErr: []string{"system-prompt-file", filepath.Join(home, "prompts", "absent.md")},
		},
		{
			name:    "an unknown placeholder names the source key and the known four",
			sp:      SystemPromptSettings{Global: PromptSource{Text: "hi {{bogus}}"}},
			wantErr: []string{"system-prompt-text", "{{bogus}}", "{{workspace}}", "{{datetime}}", "{{mode}}", "{{scratch}}"},
		},
		{
			name:    "an unknown placeholder in a model entry names that entry",
			sp:      SystemPromptSettings{Models: map[string]PromptSource{model: {Text: "hi {{nope}}"}}},
			wantErr: []string{`system-prompt-models["` + model + `"]`, "{{nope}}", "{{workspace}}"},
		},
		{
			name: "layers append after the selected prompt in listed order",
			sp: SystemPromptSettings{
				Global: PromptSource{Text: "the global prompt"},
				Layers: []SystemPromptLayer{{Text: "first layer"}, {Text: "second layer"}},
			},
			want: "the global prompt\n\nfirst layer\n\nsecond layer",
		},
		{
			name: "layers ride the per-model entry that replaced the global prompt",
			sp: SystemPromptSettings{
				Global: PromptSource{Text: "the global prompt"},
				Models: map[string]PromptSource{model: {Text: "the per-model prompt"}},
				Layers: []SystemPromptLayer{{Text: "a standing layer"}},
			},
			want: "the per-model prompt\n\na standing layer",
		},
		{
			name: "layers alone send the layers alone, never the embedded default behind them",
			sp:   SystemPromptSettings{Layers: []SystemPromptLayer{{Text: "first layer"}, {Text: "second layer"}}},
			want: "first layer\n\nsecond layer",
		},
		{
			name:      "a prompt plus layers sends both with use-default-prompt false",
			sp:        SystemPromptSettings{Global: PromptSource{Text: "hi {{workspace}}"}, Layers: []SystemPromptLayer{{Text: "a layer"}}},
			noDefault: true,
			want:      "hi {{workspace}}\n\na layer",
		},
		{
			name: "an empty layer list resolves byte-identically to the ladder alone",
			sp:   SystemPromptSettings{Global: PromptSource{Text: "hi {{workspace}}"}, Layers: []SystemPromptLayer{}},
			want: "hi {{workspace}}",
		},
		{
			name: "an empty layer list leaves the embedded default rung intact",
			sp:   SystemPromptSettings{Layers: []SystemPromptLayer{}},
			want: DefaultSystemPrompt(),
		},
		{
			name: "a layer file resolves against the apogee home and the user home",
			sp: SystemPromptSettings{
				Global: PromptSource{Text: "the global prompt"},
				Layers: []SystemPromptLayer{
					{File: filepath.Join("prompts", "layer.md")},
					{File: "~/prompts/layer.md"},
				},
			},
			want: "the global prompt\n\nthe layer file\n\nthe user-home layer",
		},
		{
			name: "an unreadable layer file names the layer index and the path",
			sp: SystemPromptSettings{Layers: []SystemPromptLayer{
				{Text: "a readable layer"},
				{File: filepath.Join("prompts", "absent.md")},
			}},
			wantErr: []string{"system-prompt-layers[1]", filepath.Join(home, "prompts", "absent.md")},
		},
		{
			name: "an unknown placeholder in a layer names the layer index and the known four",
			sp: SystemPromptSettings{Layers: []SystemPromptLayer{
				{Text: "fine"},
				{Text: "hi {{bogus}}"},
			}},
			wantErr: []string{"system-prompt-layers[1]", "{{bogus}}", "{{workspace}}", "{{datetime}}", "{{mode}}", "{{scratch}}"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveSystemPrompt(tt.sp, model, home, !tt.noDefault, readFile)
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatalf("ResolveSystemPrompt: %v", err)
				}
				if got != tt.want {
					t.Errorf("template = %q; want %q", got, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("ResolveSystemPrompt = %q; want an error", got)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q; want it to contain %q", err, want)
				}
			}
		})
	}
}

// The context-files block parses into opts.contextFiles — the RESOLVED name list the composition
// root folds into domain.Config.ContextFiles. The table walks every shape of the block, including
// the two spellings of "off" (which both collapse to nil, the engine's contract for the feature
// being off) and the no-block default that is the whole point: a repo carrying an AGENTS.md works
// with nothing configured.
func TestApplyConfigContextFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		want       []string
	}{
		{
			name:       "no config file at all ⇒ the default name",
			configYAML: "",
			want:       []string{"AGENTS.md"},
		},
		{
			name:       "a config without the block ⇒ the default name",
			configYAML: "mode: plan\n",
			want:       []string{"AGENTS.md"},
		},
		{
			name:       "enable: false ⇒ off",
			configYAML: "context-files:\n  enable: false\n",
			want:       nil,
		},
		{
			name:       "an explicitly empty list ⇒ off (absent is not empty)",
			configYAML: "context-files:\n  names: []\n",
			want:       nil,
		},
		{
			name:       "enable: false wins over a list",
			configYAML: "context-files:\n  enable: false\n  names: [AGENTS.md, CONVENTIONS.md]\n",
			want:       nil,
		},
		{
			name:       "enable alone keeps the default name",
			configYAML: "context-files:\n  enable: true\n",
			want:       []string{"AGENTS.md"},
		},
		{
			name:       "names alone leaves the switch on",
			configYAML: "context-files:\n  names: [CONVENTIONS.md]\n",
			want:       []string{"CONVENTIONS.md"},
		},
		{
			name:       "a custom list is preserved in list order",
			configYAML: "context-files:\n  names: [AGENTS.md, docs/house-style.md, .apogee/context.md]\n",
			want:       []string{"AGENTS.md", "docs/house-style.md", ".apogee/context.md"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.configYAML != "" {
				writeConfigHome(t, home, tt.configYAML)
			}
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if !reflect.DeepEqual(opts.ContextFiles, tt.want) {
				t.Errorf("opts.contextFiles = %#v; want %#v", opts.ContextFiles, tt.want)
			}
		})
	}
}

// A name that cannot be a workspace file is a loud startup error naming `context-files.names` and
// the value, not a lookup that quietly reaches outside the workspace (or folds one file in twice).
// Every case is machine-independent — the Windows spellings are refused on every OS, so a config
// that travels is refused where it was written rather than where it lands.
func TestApplyConfigContextFilesInvalidNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		wantErr    []string
	}{
		{
			name:       "an empty entry",
			configYAML: "context-files:\n  names: [\"\"]\n",
			wantErr:    []string{"context-files.names", "empty"},
		},
		{
			name:       "a whitespace-only entry",
			configYAML: "context-files:\n  names: [\"   \"]\n",
			wantErr:    []string{"context-files.names", "empty"},
		},
		{
			name:       "an absolute path",
			configYAML: "context-files:\n  names: [/etc/passwd]\n",
			wantErr:    []string{"context-files.names", "/etc/passwd", "workspace-relative"},
		},
		{
			name:       "a Windows drive-relative name",
			configYAML: "context-files:\n  names: [\"C:AGENTS.md\"]\n",
			wantErr:    []string{"context-files.names", "C:AGENTS.md", "workspace-relative"},
		},
		{
			name:       "a name rooted at the current drive",
			configYAML: "context-files:\n  names: [\"\\\\AGENTS.md\"]\n",
			wantErr:    []string{"context-files.names", "workspace-relative"},
		},
		{
			name:       "the parent directory itself",
			configYAML: "context-files:\n  names: [..]\n",
			wantErr:    []string{"context-files.names", "climbs out of the workspace"},
		},
		{
			name:       "a walk-up out of the workspace",
			configYAML: "context-files:\n  names: [../secrets.md]\n",
			wantErr:    []string{"context-files.names", "../secrets.md", "climbs out of the workspace"},
		},
		{
			name:       "a walk-up that only cancels out on the way",
			configYAML: "context-files:\n  names: [docs/../../secrets.md]\n",
			wantErr:    []string{"context-files.names", "climbs out of the workspace"},
		},
		{
			name:       "a backslash-spelled walk-up",
			configYAML: "context-files:\n  names: [\"..\\\\secrets.md\"]\n",
			wantErr:    []string{"context-files.names", "climbs out of the workspace"},
		},
		{
			name:       "the same name twice",
			configYAML: "context-files:\n  names: [AGENTS.md, AGENTS.md]\n",
			wantErr:    []string{"context-files.names", "AGENTS.md", "listed twice"},
		},
		{
			name:       "the same name twice in two spellings",
			configYAML: "context-files:\n  names: [AGENTS.md, ./AGENTS.md]\n",
			wantErr:    []string{"context-files.names", "listed twice"},
		},
		{
			// The names are checked whatever the switch says: a defect in the file outlives the
			// day the block is switched back on.
			name:       "a bad name under enable: false",
			configYAML: "context-files:\n  enable: false\n  names: [../secrets.md]\n",
			wantErr:    []string{"context-files.names", "climbs out of the workspace"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.configYAML)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
			if err == nil {
				t.Fatalf("ApplyConfig = nil error; want the name refused (opts.contextFiles = %#v)", opts.ContextFiles)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q; want it to contain %q", err, want)
				}
			}
		})
	}
}

// A name whose files do NOT exist is deliberately fine: discovery is the feature, so one global
// config travels across repos that carry different context files, or none. Nothing in the config
// layer may touch the filesystem to decide this.
func TestApplyConfigContextFilesDoesNotRequireTheFilesToExist(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = "context-files:\n  names: [AGENTS.md, docs/nothing-here.md]\n"
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := []string{"AGENTS.md", "docs/nothing-here.md"}
	if !reflect.DeepEqual(opts.ContextFiles, want) {
		t.Errorf("opts.contextFiles = %#v; want %#v (existence is the engine's question, not config's)",
			opts.ContextFiles, want)
	}
}

// The ui config block parses into opts.ui: every key, file-only like the blocks around it, so the
// composition root can hand the renderer a style, a colour flag, a scroll-bar flag, a colour scheme
// and a quiet threshold it never has to parse.
func TestApplyConfigUI(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `ui:
  spinner: glitter
  spinner-color: false
  show-scrollbar: false
  color-scheme: light
  stall-after: 2m
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := domain.UIPrefs{Spinner: domain.SpinnerGlitter, SpinnerColor: false, ShowScrollbar: false, ColorScheme: "light",
		StallAfter: 2 * time.Minute, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
		FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault}
	if opts.UI != want {
		t.Errorf("opts.ui = %+v; want %+v", opts.UI, want)
	}
}

// The `inspector:` key, end to end: YAML → Options, in the three shapes a bool key has. It is the
// arming switch for the raw-protocol capture, and the arming happens ONCE at startup — so what the
// resolved Options say is exactly what the session will and will not capture, and a default that
// drifted to true would turn every session into a capturing one silently.
func TestApplyConfigUIInspector(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		yaml string
		want bool
	}{
		{name: "armed", yaml: "ui:\n  inspector: true\n", want: true},
		{name: "an explicit false is the shipped default said out loud", yaml: "ui:\n  inspector: false\n"},
		{name: "an absent key leaves the capture disarmed", yaml: "ui:\n  spinner: classic\n"},
		{name: "no ui block at all", yaml: "mode: plan\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.yaml)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.UI.Inspector != tt.want {
				t.Errorf("opts.ui.inspector = %v; want %v", opts.UI.Inspector, tt.want)
			}
		})
	}
}

// Naming one ui key must not disturb the ones beside it — the property the pointer-typed schema
// buys — so an armed Inspector leaves the spinner, the bar, the scheme and the threshold at their
// defaults, and naming any of those leaves the Inspector disarmed.
func TestApplyConfigUIInspectorIsIndependentOfTheOtherUIKeys(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "ui:\n  inspector: true\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := domain.DefaultUIPrefs()
	want.Inspector = true
	if opts.UI != want {
		t.Errorf("opts.ui = %+v; want %+v", opts.UI, want)
	}
}

// The `stall-after:` key, in every shape it takes: the durations Go spells, the explicit `0` that
// turns the quiet qualifier off, and the two refusals — a length of time that is negative, and text
// that is no length of time at all. The zero and the absent key are the pair the pointer exists
// for: one disables the guard, the other keeps the shipped 90 seconds.
func TestApplyConfigStallAfter(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		yaml    string
		want    time.Duration
		wantErr string
	}{
		{name: "the shipped default, said out loud", yaml: "ui:\n  stall-after: 120s\n", want: 120 * time.Second},
		{name: "minutes", yaml: "ui:\n  stall-after: 2m\n", want: 2 * time.Minute},
		{name: "a compound duration", yaml: "ui:\n  stall-after: 1m30s\n", want: 90 * time.Second},
		{name: "a bare 0 turns the guard off", yaml: "ui:\n  stall-after: 0\n", want: 0},
		{name: "no ui block at all keeps the default", yaml: "", want: 120 * time.Second},
		{name: "the block without the key keeps the default", yaml: "ui:\n  spinner: classic\n", want: 120 * time.Second},
		{
			name:    "a negative wait is refused",
			yaml:    "ui:\n  stall-after: -5s\n",
			wantErr: "invalid ui.stall-after -5s",
		},
		{
			name:    "text that is no duration is refused, quoted as written",
			yaml:    "ui:\n  stall-after: soonish\n",
			wantErr: `invalid ui.stall-after "soonish"`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.yaml)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("ApplyConfig accepted %q; want it refused", tt.yaml)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.UI.StallAfter != tt.want {
				t.Errorf("opts.ui.stallAfter = %s; want %s", opts.UI.StallAfter, tt.want)
			}
		})
	}
}

// The `sessions:` block, in every shape it takes: both keys together, either one alone, the absent
// block that is the shipped behaviour, and the two refusals — a count below zero and a max-age that
// is no length of time at all. The pair is what pins the rules INDEPENDENT: a block naming one key
// leaves the other at its off-state, so a config that bounds the age has not silently bounded the
// count as well.
func TestApplyConfigSessionsRetention(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		yaml    string
		want    SessionSettings
		wantErr string
	}{
		{
			name: "both keys round-trip",
			yaml: "sessions:\n  max-age: 720h\n  max-count: 200\n",
			want: SessionSettings{MaxAge: 720 * time.Hour, MaxCount: 200},
		},
		{
			name: "an age alone leaves the count off",
			yaml: "sessions:\n  max-age: 30m\n",
			want: SessionSettings{MaxAge: 30 * time.Minute},
		},
		{
			name: "a count alone leaves the age off",
			yaml: "sessions:\n  max-count: 5\n",
			want: SessionSettings{MaxCount: 5},
		},
		{
			name: "an explicit zero pair is the off-state said out loud",
			yaml: "sessions:\n  max-age: 0\n  max-count: 0\n",
			want: SessionSettings{},
		},
		{name: "no sessions block at all keeps everything", yaml: "", want: SessionSettings{}},
		{name: "the block without either key keeps everything", yaml: "sessions:\n", want: SessionSettings{}},
		{
			name:    "a negative age is refused",
			yaml:    "sessions:\n  max-age: -1h\n",
			wantErr: "invalid sessions.max-age -1h",
		},
		{
			name:    "text that is no duration is refused, quoted as written",
			yaml:    "sessions:\n  max-age: fortnightly\n",
			wantErr: `invalid sessions.max-age "fortnightly"`,
		},
		{
			name:    "a negative count is refused",
			yaml:    "sessions:\n  max-count: -1\n",
			wantErr: "invalid sessions.max-count -1",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.yaml)
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("ApplyConfig accepted %q; want it refused", tt.yaml)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if !reflect.DeepEqual(opts.Sessions, tt.want) {
				t.Errorf("opts.sessions = %+v; want %+v", opts.Sessions, tt.want)
			}
		})
	}
}

// applySessionsYAML resolves a fresh home whose config carries yaml — built from the home's own
// path, so a case can name that path — and answers the resolution's error with the resolved block.
func applySessionsYAML(t *testing.T, yaml func(home string) string) (SessionSettings, error) {
	t.Helper()
	home := t.TempDir()
	writeConfigHome(t, home, yaml(home))
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, noNotify)
	return opts.Sessions, err
}

// notAGroupOfMine is a gid this process is not a member of — neither its effective gid nor one of
// its supplementary groups — for the membership refusal.
func notAGroupOfMine(t *testing.T) int {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatalf("os.Getgroups: %v", err)
	}
	gid := 2_000_000_000
	for gid == os.Getegid() || slices.Contains(groups, gid) {
		gid++
	}
	return gid
}

// `sessions.watch-homes` and `sessions.share-group` parse beside the retention keys: the homes in
// the order the file lists them, trimmed, and the group as written — here this process's own gid,
// which a numeric value names with no lookup at all.
func TestApplyConfigSessionsWatchHomesAndShareGroup(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("sessions.share-group is refused on Windows; TestResolveShareGroup covers that")
	}
	gid := strconv.Itoa(os.Getegid())
	got, err := applySessionsYAML(t, func(string) string {
		return "sessions:\n  max-count: 3\n  watch-homes:\n    zed: /home/zed/.apogee\n" +
			"    bob:  /home/bob/.apogee \n  share-group: \"" + gid + "\"\n"
	})
	if err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := SessionSettings{
		MaxCount: 3,
		WatchHomes: []WatchHome{
			{Label: "zed", Path: "/home/zed/.apogee"},
			{Label: "bob", Path: "/home/bob/.apogee"},
		},
		ShareGroup: gid,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sessions = %+v; want %+v", got, want)
	}
}

// Every refusal of the two keys is a startup error naming the key and the value, pinned here by its
// exact text.
func TestApplyConfigSessionsWatchRefusals(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the share-group cases resolve against POSIX groups")
	}
	outsider := notAGroupOfMine(t)
	for _, tt := range []struct {
		name string
		yaml func(home string) string
		want func(home string) string
	}{
		{
			name: "an empty label",
			yaml: func(string) string { return "sessions:\n  watch-homes:\n    \"\": /home/bob/.apogee\n" },
			want: func(string) string {
				return `apogee: invalid sessions.watch-homes entry "/home/bob/.apogee": want a non-empty label naming the home`
			},
		},
		{
			name: "a label two homes share",
			yaml: func(string) string {
				return "sessions:\n  watch-homes:\n    bob: /home/bob/.apogee\n    bob: /srv/bob/.apogee\n"
			},
			want: func(string) string {
				return `apogee: invalid sessions.watch-homes label "bob": it names two homes; want each label once`
			},
		},
		{
			name: "a relative path",
			yaml: func(string) string { return "sessions:\n  watch-homes:\n    bob: bob/.apogee\n" },
			want: func(string) string {
				return `apogee: invalid sessions.watch-homes.bob "bob/.apogee": want the absolute path of another apogee home`
			},
		},
		{
			name: "this apogee's own home",
			yaml: func(home string) string { return "sessions:\n  watch-homes:\n    me: " + home + "/\n" },
			want: func(home string) string {
				return `apogee: invalid sessions.watch-homes.me "` + home + `/": that is this apogee's own home, ` +
					`whose sessions are listed already; want another user's home`
			},
		},
		{
			name: "a group this machine does not have",
			yaml: func(string) string { return "sessions:\n  share-group: no-such-group-apogee\n" },
			want: func(string) string {
				return `apogee: invalid sessions.share-group "no-such-group-apogee": no group of that name in ` +
					`/etc/group (apogee looks group names up there only; write the numeric gid for a group ` +
					`another directory holds)`
			},
		},
		{
			name: "a group the user is not in",
			yaml: func(string) string { return "sessions:\n  share-group: " + strconv.Itoa(outsider) + "\n" },
			want: func(string) string {
				return fmt.Sprintf(`apogee: invalid sessions.share-group "%d": you are not a member of that `+
					`group (gid %d); want a group you belong to`, outsider, outsider)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var home string
			_, err := applySessionsYAML(t, func(h string) string { home = h; return tt.yaml(h) })
			if err == nil {
				t.Fatal("ApplyConfig accepted the block; want it refused")
			}
			if want := tt.want(home); err.Error() != want {
				t.Errorf("error = %q\nwant    %q", err, want)
			}
		})
	}
}

// A `watch-homes:` value no entry can be made of — a list where the map belongs, or a home that is
// not one path — is refused at the load, naming the key and the line.
func TestApplyConfigSessionsWatchHomesShapeRefusals(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, yaml, want string }{
		{
			name: "a list where the map belongs",
			yaml: "sessions:\n  watch-homes: [/home/bob/.apogee]\n",
			want: "apogee: invalid sessions.watch-homes at line 2: want a map of label to home path",
		},
		{
			name: "a home that is not one path",
			yaml: "sessions:\n  watch-homes:\n    bob: [/home/bob/.apogee]\n",
			want: "apogee: invalid sessions.watch-homes.bob at line 3: want one home path",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := applySessionsYAML(t, func(string) string { return tt.yaml })
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v; want it to carry %q", err, tt.want)
			}
		})
	}
}

// resolveShareGroup with the machine injected: a numeric gid is taken as written with no lookup, a
// name through the lookup, and membership is judged by the supplementary groups (os.Getgroups) or
// the effective gid — on every OS but Windows, which refuses the key outright.
func TestResolveShareGroup(t *testing.T) {
	t.Parallel()
	lookup := func(name string) (*user.Group, error) {
		if name == "watchers" {
			return &user.Group{Gid: "1500", Name: name}, nil
		}
		return nil, user.UnknownGroupError(name)
	}
	noLookup := func(name string) (*user.Group, error) {
		t.Errorf("a numeric gid was looked up as the name %q", name)
		return nil, user.UnknownGroupError(name)
	}
	groups := func() ([]int, error) { return []int{20, 1500}, nil }
	const egid = 1000

	for _, tt := range []struct {
		name   string
		group  string
		goos   string
		lookup func(string) (*user.Group, error)
		want   int
		err    string
	}{
		{name: "a numeric supplementary gid", group: "20", goos: "linux", lookup: noLookup, want: 20},
		{name: "the effective gid", group: "1000", goos: "darwin", lookup: noLookup, want: 1000},
		{name: "a name through the lookup", group: "watchers", goos: "linux", lookup: lookup, want: 1500},
		{
			name: "a numeric gid the user is not in", group: "30", goos: "linux", lookup: noLookup,
			err: `apogee: invalid sessions.share-group "30": you are not a member of that group (gid 30); ` +
				`want a group you belong to`,
		},
		{
			name: "a negative gid", group: "-1", goos: "linux", lookup: noLookup,
			err: `apogee: invalid sessions.share-group "-1": want a group name or a gid of 0 or more`,
		},
		{
			name: "Windows", group: "20", goos: "windows", lookup: noLookup,
			err: `apogee: invalid sessions.share-group "20": Windows files have no POSIX group, so ` +
				`sessions cannot be shared through one; remove the key`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveShareGroup(tt.group, tt.goos, tt.lookup, groups, egid)
			if tt.err != "" {
				if err == nil || err.Error() != tt.err {
					t.Errorf("error = %v\nwant    %s", err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("resolveShareGroup(%q) = %d, %v; want %d", tt.group, got, err, tt.want)
			}
		})
	}
}

// Both keys are global-only (ADR 0096 D6): a Project config that sets either is ignored, and the
// one global-only notice names them.
func TestProjectConfigCannotSetTheSessionsWatchKeys(t *testing.T) {
	t.Parallel()
	globalPath, projectRoot := layerFixture(t, "",
		"sessions:\n  watch-homes:\n    bob: /home/bob/.apogee\n  share-group: staff\n")

	o, notices := loadLayered(t, globalPath, projectRoot)

	if o.Sessions.WatchHomes != nil || o.Sessions.ShareGroup != "" {
		t.Errorf("sessions = %+v; want the project's watch keys ignored", o.Sessions)
	}
	want := "apogee: project config " + projectFilePath(projectRoot) + `: ignoring global-only keys ` +
		`"sessions.watch-homes", "sessions.share-group" — set them in the global config ` + globalPath
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q\nwant one: %q", notices, want)
	}
}

// The two `sessions:` rows the /settings surface edits, checked where the registry's own mechanical
// guards cannot reach: that each hook refuses exactly what startup refuses and accepts the spellings
// the key documents. The empty value is the field's way of saying "the default", and `0` is the
// documented spelling of "off" — both must be writable, or a human clearing the field would be told
// their own default is invalid.
func TestSessionsSettingKeyValidators(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		path, value, wantIn string
	}{
		{path: "sessions.max-age", value: "720h"},
		{path: "sessions.max-age", value: "30m"},
		{path: "sessions.max-age", value: "0"},
		{path: "sessions.max-age", value: "0s"},
		{path: "sessions.max-age", value: ""},
		{path: "sessions.max-count", value: "0"},
		{path: "sessions.max-count", value: "200"},
		{path: "sessions.max-age", value: "fortnightly", wantIn: "invalid sessions.max-age"},
		{path: "sessions.max-age", value: "-1h", wantIn: "invalid sessions.max-age"},
		{path: "sessions.max-age", value: "720", wantIn: "invalid sessions.max-age"}, // a bare number that is not 0 has no unit
		{path: "sessions.max-count", value: "-1", wantIn: "invalid sessions.max-count"},
		{path: "sessions.max-count", value: "many", wantIn: "invalid sessions.max-count"},
	} {
		t.Run(tt.path+"="+tt.value, func(t *testing.T) {
			t.Parallel()
			row, ok := LookupKey(tt.path)
			if !ok || row.Validate == nil {
				t.Fatalf("%s has no validate hook", tt.path)
			}
			err := row.Validate(tt.value)
			if tt.wantIn == "" {
				if err != nil {
					t.Fatalf("validate %s = %q: %v; want it accepted", tt.path, tt.value, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validate %s = %q: want a refusal naming the key", tt.path, tt.value)
			}
			if !strings.Contains(err.Error(), tt.wantIn) {
				t.Errorf("error = %v, want it to mention %q", err, tt.wantIn)
			}
		})
	}
}

// A `color-scheme:` naming a scheme that does not exist is NOT a startup error — the one ui key
// that is deliberately forgiving (ADR 0040 design call 8). The name travels through resolution as
// written and the palette is resolved later, where an unresolvable one costs a warning and the
// default colours rather than the session. Pinned because the two keys beside it do the opposite:
// an unknown spinner style fails startup loudly, and the temptation is to make this one match.
func TestApplyConfigUnknownColorSchemeIsNotAStartupError(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "ui:\n  color-scheme: no-such-scheme\n")
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig refused an unknown colour scheme: %v", err)
	}
	if opts.UI.ColorScheme != "no-such-scheme" {
		t.Errorf("opts.ui.colorScheme = %q; want the name as written, for the resolver to warn about",
			opts.UI.ColorScheme)
	}
}

// The ui keys are INDEPENDENT, from the on-disk block onward: a block that names a style leaves the
// colour loop at its default, one that turns the loop off leaves the style at its default, and one
// that hides the scroll bar leaves both spinner keys alone. This is the reason spinner-color and
// show-scrollbar are pointers on the on-disk schema — `spinner: classic` alone must not read as
// "and no colour, and no scroll bar", which is a different look from what was asked for.
func TestApplyConfigUIPartialKeepsTheOtherDefault(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		yaml string
		want domain.UIPrefs
	}{
		{
			name: "only spinner: → the colour loop stays on and the bar stays shown",
			yaml: "ui:\n  spinner: classic\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerClassic, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark",
				StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			name: "only spinner-color: false → the style stays the default and the bar stays shown",
			yaml: "ui:\n  spinner-color: false\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: false, ShowScrollbar: true, ColorScheme: "dark",
				StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			name: "only show-scrollbar: false → the bar goes, the spinner keys stay put",
			yaml: "ui:\n  show-scrollbar: false\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: false, ColorScheme: "dark",
				StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			// The explicit `true` and the absent key resolve alike — pinned so the pointer's
			// present-and-true branch is exercised, not just its nil one.
			name: "only show-scrollbar: true → the shipped default, said out loud",
			yaml: "ui:\n  show-scrollbar: true\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark",
				StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			name: "only color-scheme: → the spinner keys and the bar stay put",
			yaml: "ui:\n  color-scheme: light\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "light",
				StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			// The band's key, the one whose default is TRUE: an explicit false takes the band away and
			// leaves every other key of the block where it was.
			name: "only skill-suggestions: false → the band goes and the look is untouched",
			yaml: "ui:\n  skill-suggestions: false\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark",
				StallAfter: 120 * time.Second, SkillSuggestions: false, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			// The task-list fold key, the other default-TRUE bool: an explicit false starts the cards
			// folded and leaves the band and the look exactly where they were.
			name: "only task-list-open: false → the cards start folded and nothing else moves",
			yaml: "ui:\n  task-list-open: false\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark",
				StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: false, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			// And the newest key is independent in both directions: turning the stall guard off says
			// nothing about the look, and none of the four keys above moves it.
			name: "only stall-after: 0 → the look is untouched and only the guard goes",
			yaml: "ui:\n  stall-after: 0\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark",
				StallAfter: 0, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: true,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
		{
			// The footer's fetch key, default TRUE: an explicit false stops the fetch and leaves the
			// look and every other key where they were.
			name: "only git-fetch: false → the fetch stops and the look is untouched",
			yaml: "ui:\n  git-fetch: false\n",
			want: domain.UIPrefs{Spinner: domain.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark",
				StallAfter: 120 * time.Second, SkillSuggestions: true, TaskListOpen: true, ToolsFoldOver: 5, ToolsAutoCollapse: true, Glyphs: domain.GlyphsUnicode, Notify: domain.NotifyBell, GitFetch: false,
				FooterRows: wantFooterRowsDefault, SidePanelShow: domain.SidePanelShowAuto, SidePanelSections: wantSidePanelSectionsDefault},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tt.yaml)
			opts := Options{ConfigDir: home}
			if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.UI != tt.want {
				t.Errorf("opts.ui = %+v; want %+v", opts.UI, tt.want)
			}
		})
	}
}

// applyUIRows resolves a global file holding yaml the way startup does, answering the options and
// the refusal.
func applyUIRows(t *testing.T, yaml string) (Options, error) {
	t.Helper()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, yaml)
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
	return opts, err
}

// TestUIRowsLoadFromTheGlobalFile: `ui.footer.rows` lands in its canonical spelling, whatever flow or
// block style the file writes it in, and a file that names no rows — or a `footer:` block with
// nothing in it — resolves to the two-row default and leaves every other key of the block alone. The
// one-row shape is the case that tells a written value from the default.
func TestUIRowsLoadFromTheGlobalFile(t *testing.T) {
	t.Parallel()
	const (
		twoRows domain.FooterRows = "[[host, model, effort, mode], [workdir, git, spend]]"
		oneRow  domain.FooterRows = "[[host, model, effort, workdir, git, spend, mode]]"
	)
	tests := []struct {
		name, yaml string
		want       domain.FooterRows
	}{
		{"flow style", "ui:\n  footer:\n    rows: [[host, model, effort, mode], [workdir, git, spend]]\n", twoRows},
		{"block style", "ui:\n  footer:\n    rows:\n      - [host, model, effort, mode]\n      - - workdir\n        - git\n        - spend\n", twoRows},
		{"one row", "ui:\n  footer:\n    rows: [[host, model, effort, workdir, git, spend, mode]]\n", oneRow},
		{"no ui block", "mode: auto\n", wantFooterRowsDefault},
		{"an empty footer block", "ui:\n  footer:\n", wantFooterRowsDefault},
		{"a null rows key", "ui:\n  footer:\n    rows:\n", wantFooterRowsDefault},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts, err := applyUIRows(t, tt.yaml)

			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			want := wantUIDefault
			want.FooterRows = tt.want
			if opts.UI != want {
				t.Errorf("opts.ui = %+v; want %+v", opts.UI, want)
			}
		})
	}
}

// TestUIRowsRefusedAtLoad: each shape the key refuses stops the load in a sentence naming the key
// and the value — an explicit empty list at the row's file pass, a shape no row is made of at the
// yaml seam, and every other at UIPrefs.Validate.
func TestUIRowsRefusedAtLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, rows string
		want       []string
	}{
		{"no rows", "[]", []string{`ui.footer.rows "[]"`, "want 1 or 2 rows, not 0"}},
		{"three rows", "[[host], [model], [mode]]", []string{`ui.footer.rows "[[host], [model], [mode]]"`, "not 3"}},
		{"an empty row", "[[host, mode], []]", []string{`ui.footer.rows "[[host, mode], []]"`, "row 2 is empty"}},
		{"an unknown segment", "[[host, clock, mode]]", []string{`ui.footer.rows "[[host, clock, mode]]"`, `unknown segment "clock"`}},
		{"a repeated segment", "[[host, mode], [host]]", []string{`ui.footer.rows "[[host, mode], [host]]"`, `"host" is named twice`}},
		{"no mode", "[[host, model]]", []string{`ui.footer.rows "[[host, model]]"`, `want "mode" in exactly one row`}},
		{"two modes", "[[mode], [mode]]", []string{`ui.footer.rows "[[mode], [mode]]"`, `"mode" is named twice`}},
		{"a flat list", "[host, mode]", []string{"ui.footer.rows at line 3", "want a list of rows"}},
		{"a scalar", "host", []string{"ui.footer.rows at line 3", "want a list of rows"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := applyUIRows(t, "ui:\n  footer:\n    rows: "+tt.rows+"\n")

			if err == nil {
				t.Fatalf("ApplyConfig accepted rows %s; want refused", tt.rows)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %s", err, want)
				}
			}
		})
	}
}

// TestUIRowsInAProjectFileAreDroppedAsGlobalOnly: like every `ui:` key, `ui.footer.rows` belongs to
// the global file — a Project config stating it is ignored, with the one notice naming the key.
func TestUIRowsInAProjectFileAreDroppedAsGlobalOnly(t *testing.T) {
	t.Parallel()
	globalPath, projectRoot := layerFixture(t, "mode: plan\n",
		"ui:\n  footer:\n    rows: [[host, model, effort, mode], [workdir, git, spend]]\n")

	o, notices := loadLayered(t, globalPath, projectRoot)

	if o.UI.FooterRows != wantFooterRowsDefault {
		t.Errorf("ui.footer.rows = %q; want the global default %q", o.UI.FooterRows, wantFooterRowsDefault)
	}
	if len(notices) != 1 || !strings.Contains(notices[0], `"ui.footer.rows"`) {
		t.Errorf("notices = %q; want one naming the global-only ui.footer.rows", notices)
	}
}

// TestApplyConfigUIFooterColorsLoadFromTheGlobalFile: `ui.footer.colors` lands each segment's role,
// whatever style or order the file writes the map in, and a file that names no overrides — no key,
// a null key, or an empty map — resolves to none and leaves every other key of the block alone.
func TestApplyConfigUIFooterColorsLoadFromTheGlobalFile(t *testing.T) {
	t.Parallel()
	const canonical = "{model: success, branch: warning}"
	tests := []struct {
		name, yaml, want string
	}{
		{"flow style", "ui:\n  footer:\n    colors: {branch: warning, model: success}\n", canonical},
		{"block style", "ui:\n  footer:\n    colors:\n      model: success\n      branch: warning\n", canonical},
		{"no footer block", "mode: auto\n", "{}"},
		{"a null colors key", "ui:\n  footer:\n    colors:\n", "{}"},
		{"an empty map", "ui:\n  footer:\n    colors: {}\n", "{}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts, err := applyUIRows(t, tt.yaml)

			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			want := wantUIDefault
			want.FooterColors, _ = domain.ParseFooterColors(tt.want)
			if opts.UI != want {
				t.Errorf("opts.ui = %+v; want %+v", opts.UI, want)
			}
		})
	}
}

// TestApplyConfigUIFooterColorsRefusedAtLoad: each override the key refuses stops the load in a
// sentence naming the key and the value — a shape no override is made of at the yaml seam, a segment
// that cannot be overridden or is no segment at the file pass, and a role the scheme vocabulary does
// not declare beside UIPrefs.Validate. Unlike a scheme file's unknown role, which is forgiven, this
// one is refused: the role set is compiled in.
func TestApplyConfigUIFooterColorsRefusedAtLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, colors string
		want         []string
	}{
		{"the mode marker", "{mode: success}", []string{`ui.footer.colors "{mode: success}"`, `"mode" cannot be overridden`}},
		{"the offline marker", "{offline: error}", []string{`ui.footer.colors "{offline: error}"`, `"offline" cannot be overridden`}},
		{"an unknown segment", "{clock: success}", []string{`ui.footer.colors "{clock: success}"`, `unknown segment "clock"`}},
		{"an unknown role", "{model: sparkly}", []string{`ui.footer.colors "{model: sparkly}"`, `unknown role "sparkly"`, "footer-accent"}},
		{"a raw colour", "{model: \"#ff0000\"}", []string{`ui.footer.colors "{model: #ff0000}"`, `unknown role "#ff0000"`}},
		{"a list", "[model, success]", []string{"ui.footer.colors at line 3", "want a map of segment names"}},
		{"a nested map", "{model: {fg: success}}", []string{"ui.footer.colors at line 3", "want a map of segment names"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := applyUIRows(t, "ui:\n  footer:\n    colors: "+tt.colors+"\n")

			if err == nil {
				t.Fatalf("ApplyConfig accepted colors %s; want refused", tt.colors)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %s", err, want)
				}
			}
		})
	}
}

// TestApplyConfigUIFooterColorsInAProjectFileAreDroppedAsGlobalOnly: like every `ui:` key,
// `ui.footer.colors` belongs to the global file — a Project config stating it is ignored, with the
// one notice naming the key.
func TestApplyConfigUIFooterColorsInAProjectFileAreDroppedAsGlobalOnly(t *testing.T) {
	t.Parallel()
	globalPath, projectRoot := layerFixture(t, "mode: plan\n", "ui:\n  footer:\n    colors: {model: success}\n")

	o, notices := loadLayered(t, globalPath, projectRoot)

	if o.UI.FooterColors != (domain.FooterColors{}) {
		t.Errorf("ui.footer.colors = %q; want no overrides", o.UI.FooterColors)
	}
	if len(notices) != 1 || !strings.Contains(notices[0], `"ui.footer.colors"`) {
		t.Errorf("notices = %q; want one naming the global-only ui.footer.colors", notices)
	}
}

// TestApplyConfigUISidePanelLoadsFromTheGlobalFile: `ui.side-panel.show` lands its mode and
// `ui.side-panel.sections` its entries in their canonical spelling, every section named, whatever
// style the file writes the list in; a file that names neither — no block, a null key, an empty
// list — resolves to the defaults and leaves every other key of the block alone.
func TestApplyConfigUISidePanelLoadsFromTheGlobalFile(t *testing.T) {
	t.Parallel()
	const reordered = "[usage: pinned, tasks: hidden, sub-agents: auto, changed-files: auto, mcp: auto]"
	tests := []struct {
		name, yaml string
		show       domain.SidePanelShow
		sections   domain.SidePanelSections
	}{
		{"flow style", "ui:\n  side-panel:\n    sections: [usage: pinned, tasks: hidden]\n",
			domain.SidePanelShowAuto, reordered},
		{"block style", "ui:\n  side-panel:\n    sections:\n      - usage: pinned\n      - tasks: hidden\n",
			domain.SidePanelShowAuto, reordered},
		{"show off", "ui:\n  side-panel:\n    show: off\n", domain.SidePanelShowOff, wantSidePanelSectionsDefault},
		{"show on", "ui:\n  side-panel:\n    show: on\n", domain.SidePanelShowOn, wantSidePanelSectionsDefault},
		{"no side-panel block", "mode: auto\n", domain.SidePanelShowAuto, wantSidePanelSectionsDefault},
		{"a null sections key", "ui:\n  side-panel:\n    sections:\n", domain.SidePanelShowAuto, wantSidePanelSectionsDefault},
		{"an empty list", "ui:\n  side-panel:\n    sections: []\n", domain.SidePanelShowAuto, wantSidePanelSectionsDefault},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts, err := applyUIRows(t, tt.yaml)

			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			want := wantUIDefault
			want.SidePanelShow, want.SidePanelSections = tt.show, tt.sections
			if opts.UI != want {
				t.Errorf("opts.ui = %+v; want %+v", opts.UI, want)
			}
		})
	}
}

// TestApplyConfigUISidePanelWidthLoadsFromTheGlobalFile: `ui.side-panel.width` lands the columns the
// file states, and a file that states none — no block, a block without the key — resolves to the
// unset width, leaving every other key of the block alone; the key's row still reads that as 44.
func TestApplyConfigUISidePanelWidthLoadsFromTheGlobalFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, yaml string
		width      domain.SidePanelWidth
	}{
		{"a stated width", "ui:\n  side-panel:\n    width: 48\n", domain.StatedSidePanelWidth(48)},
		{"the floor", "ui:\n  side-panel:\n    width: 24\n", domain.StatedSidePanelWidth(24)},
		{"no width key", "ui:\n  side-panel:\n    show: auto\n", domain.SidePanelWidth{}},
		{"no side-panel block", "mode: auto\n", domain.SidePanelWidth{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts, err := applyUIRows(t, tt.yaml)

			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			want := wantUIDefault
			want.SidePanelWidth = tt.width
			if opts.UI != want {
				t.Errorf("opts.ui = %+v; want %+v", opts.UI, want)
			}
			row := strconv.Itoa(tt.width.Resolve())
			if got := mustKey(domain.UIKeySidePanelWidth).Read(opts); got != row {
				t.Errorf("the %s row reads %q; want %q", domain.UIKeySidePanelWidth, got, row)
			}
		})
	}
}

// TestApplyConfigUISidePanelRefusedAtLoad: each value the block refuses stops the load in a
// sentence naming the key — a shape no entry is made of at the yaml seam, an unknown section or
// mode and a section given twice at the file pass, a width below 24 (0 included) at the width's
// file pass, and an unknown show mode at UIPrefs.Validate.
func TestApplyConfigUISidePanelRefusedAtLoad(t *testing.T) {
	t.Parallel()
	const sections = "ui:\n  side-panel:\n    sections: "
	tests := []struct {
		name, yaml string
		want       []string
	}{
		{"an unknown section", sections + "[lsp: auto]\n",
			[]string{`ui.side-panel.sections "[lsp: auto]"`, `unknown section "lsp"`}},
		{"an unknown mode", sections + "[tasks: shown]\n",
			[]string{`ui.side-panel.sections "[tasks: shown]"`, `unknown mode "shown"`}},
		{"a section twice", sections + "[tasks: auto, tasks: pinned]\n",
			[]string{`ui.side-panel.sections "[tasks: auto, tasks: pinned]"`, `"tasks" is named twice`}},
		{"a scalar", sections + "tasks\n", []string{"ui.side-panel.sections at line 3", "want a list of section: mode entries"}},
		{"a map", sections + "{tasks: auto}\n", []string{"ui.side-panel.sections at line 3", "want a list of section: mode entries"}},
		{"a bare name", sections + "[tasks]\n", []string{"ui.side-panel.sections at line 3", "want a list of section: mode entries"}},
		{"an unknown show mode", "ui:\n  side-panel:\n    show: wide\n",
			[]string{"ui.side-panel.show", `unknown side-panel mode "wide"`}},
		{"a zero width", "ui:\n  side-panel:\n    width: 0\n",
			[]string{"ui.side-panel.width 0", "want 24 columns or more"}},
		{"a width below the floor", "ui:\n  side-panel:\n    width: 10\n",
			[]string{"ui.side-panel.width 10", "want 24 columns or more"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := applyUIRows(t, tt.yaml)

			if err == nil {
				t.Fatalf("ApplyConfig accepted %q; want refused", tt.yaml)
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %s", err, want)
				}
			}
		})
	}
}

// With no ui block at all, the renderer's own defaults stand: the default spinner style with its
// colour loop on, and the scroll bar shown. This is the anchor for "an absent block changes
// nothing".
func TestApplyConfigNoUIDefaults(t *testing.T) {
	t.Parallel()
	opts := Options{ConfigDir: testConfigHome(t, "")} // nothing but a startup server
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.UI != wantUIDefault {
		t.Errorf("opts.ui = %+v; want %+v (no block ⇒ the default style, colour loop on, bar shown)", opts.UI, wantUIDefault)
	}
}

// The `cursor-shape:` key resolves like the ui block beside it: a flat, file-only name carried raw
// into opts (the composition root parses it once for the renderer), empty when the key is absent —
// which is the request for the default, a steady block. An unknown name is a loud startup error
// that names the key AND lists the shapes that would have worked, for the same reason a bad
// spinner style is: silently drawing a block would leave the user wondering why their key did
// nothing. The vocabulary comes from internal/domain (CursorShapeNames), so this also pins that
// the message the user sees carries it.
func TestCursorShapeConfigParses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		yaml    string
		want    string
		wantErr []string // substrings the startup error must carry; nil ⇒ the config is accepted
	}{
		{name: "absent ⇒ empty, the request for the default", yaml: "", want: ""},
		{name: "block", yaml: "cursor-shape: block\n", want: "block"},
		{name: "underline", yaml: "cursor-shape: underline\n", want: "underline"},
		{name: "bar", yaml: "cursor-shape: bar\n", want: "bar"},
		{
			name:    "an unknown shape errors, naming the key and the options",
			yaml:    "cursor-shape: beam\n",
			wantErr: []string{"cursor-shape", "beam", "block", "underline", "bar"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.yaml != "" {
				writeConfigHome(t, home, tt.yaml)
			}
			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("ApplyConfig with %q: want an error, got nil", tt.yaml)
				}
				for _, want := range tt.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q; want it to contain %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.CursorShape != tt.want {
				t.Errorf("opts.cursorShape = %q; want %q", opts.CursorShape, tt.want)
			}
			// The renderer is handed a NAME to draw: what survives resolution must be one the
			// vocabulary knows, or the empty request for the default.
			if opts.CursorShape != "" && !domain.ValidCursorShapeName(opts.CursorShape) {
				t.Errorf("the resolved shape %q is not a name the vocabulary carries", opts.CursorShape)
			}
		})
	}
}

// A ui.spinner naming a style this build has no animation for is a loud startup error that names
// the key AND lists the styles that would have worked — not a silent fall back, which would leave
// the user watching a spinner their config did not ask for with nothing pointing at the typo. The
// valid set comes from internal/domain (ParseSpinnerStyle), so this also pins that the message the
// user sees carries it.
func TestApplyConfigUIUnknownSpinnerErrors(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "ui:\n  spinner: sparkle\n")
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
	if err == nil {
		t.Fatal("ApplyConfig with ui.spinner: sparkle: want an error, got nil")
	}
	for _, want := range []string{"ui.spinner", "sparkle", "snake", "glitter", "classic"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q; want it to contain %q", err, want)
		}
	}

	// Every style this build knows is accepted, so the check rejects only what it should.
	for _, style := range []domain.SpinnerStyle{domain.SpinnerSnake, domain.SpinnerGlitter, domain.SpinnerClassic} {
		home := testConfigHome(t, "")
		writeConfigHome(t, home, "ui:\n  spinner: "+string(style)+"\n")
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
			t.Errorf("ApplyConfig with ui.spinner: %s: %v", style, err)
		}
	}
}

// The `model-profiles:` map reaches opts.modelProfiles as entries the composition root matches a
// model name against (ADR 0044): each pattern keeps every axis of the block it was given — the
// projection carries the file's word across intact, and which axis WINS against the shipped table is
// the resolver's business — and the entries come back ordered by pattern, whatever order the map
// decoded in.
func TestApplyConfigModelProfiles(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `model-profiles:
  minimax-m3:
    thinking:
      style: delimited
      start: "<mm:think>"
      end: "</mm:think>"
  gemma:
    tool-call-format: markdown-fenced
    thinking:
      style: delimited
      start: "<think>"
      end: "</think>"
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := []profiles.Entry{
		{
			Pattern: "gemma",
			Profile: domain.ModelProfile{
				ToolCallFormat: domain.FormatMarkdownFenced,
				Thinking:       domain.ThinkingProfile{Style: domain.ThinkingDelimited, Start: "<think>", End: "</think>"},
			},
		},
		{
			Pattern: "minimax-m3",
			Profile: domain.ModelProfile{
				Thinking: domain.ThinkingProfile{Style: domain.ThinkingDelimited, Start: "<mm:think>", End: "</mm:think>"},
			},
		},
	}
	if !reflect.DeepEqual(opts.ModelProfiles, want) {
		t.Errorf("opts.modelProfiles = %+v; want %+v", opts.ModelProfiles, want)
	}
}

// The thinking block's `effort:` reaches the domain profile as the typed level (ADR 0050), across
// the whole widened vocabulary (ADR 0060) rather than just the original four, and an entry that
// leaves the key out keeps the ZERO effort — the anchor that means "emit nothing", so a config
// written before the key existed still produces byte-identical requests.
func TestApplyConfigModelProfileEffort(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `model-profiles:
  qwen3.8:
    thinking:
      style: delimited
      start: "<think>"
      end: "</think>"
      effort: low
  no-effort-here:
    thinking:
      style: harmony
  wide-effort:
    thinking:
      effort: xhigh
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := []profiles.Entry{
		{
			Pattern: "no-effort-here",
			Profile: domain.ModelProfile{
				Thinking: domain.ThinkingProfile{Style: domain.ThinkingHarmony},
			},
		},
		{
			Pattern: "qwen3.8",
			Profile: domain.ModelProfile{
				Thinking: domain.ThinkingProfile{
					Style:  domain.ThinkingDelimited,
					Start:  "<think>",
					End:    "</think>",
					Effort: domain.EffortLow,
				},
			},
		},
		{
			Pattern: "wide-effort",
			Profile: domain.ModelProfile{
				Thinking: domain.ThinkingProfile{Effort: domain.EffortXHigh},
			},
		},
	}
	if !reflect.DeepEqual(opts.ModelProfiles, want) {
		t.Errorf("opts.modelProfiles = %+v; want %+v", opts.ModelProfiles, want)
	}
}

// The thinking block's `cut-tokens:` reaches the domain profile as the reasoning limit (ADR 0050,
// amendment 2026-12-24). Absent and 0 are the same word, "never cut", so both arrive as 0.
func TestApplyConfigModelProfileThinkingCutTokens(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		thinking string
		want     int
	}{
		{name: "a limit reaches the profile", thinking: "cut-tokens: 8000", want: 8000},
		{name: "a spelled 0 is no limit", thinking: "cut-tokens: 0", want: 0},
		{name: "an absent key is no limit", thinking: "effort: low", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, "model-profiles:\n  qwen3.8:\n    thinking:\n      "+tt.thinking+"\n")
			opts := Options{ConfigDir: home}

			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)

			if err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if len(opts.ModelProfiles) != 1 {
				t.Fatalf("opts.ModelProfiles = %+v; want the one entry written", opts.ModelProfiles)
			}
			if got := opts.ModelProfiles[0].Profile.Thinking.CutTokens; got != tt.want {
				t.Errorf("CutTokens = %d; want %d", got, tt.want)
			}
		})
	}
}

// The thinking block's `pre-opened:` reaches the domain profile as ThinkingProfile.PreOpened — the
// flag that marks a chat template opening the channel before the model's first byte, so the loop
// holds the live stream until the first closer (item 12 of the 2026-09-21 audit plan) — and an
// entry that leaves the key out keeps it false. It is only read by the delimited stripper, so a
// `pre-opened: true` beside any other style is a LOAD error naming the key path and the one style
// it needs, in the shape the block's other refusals take.
func TestApplyConfigModelProfileThinkingPreOpened(t *testing.T) {
	t.Parallel()

	t.Run("pre-opened: true under delimited reaches the profile", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		const configYAML = `model-profiles:
  minimax-m3:
    thinking:
      style: delimited
      start: "<mm:think>"
      end: "</mm:think>"
      pre-opened: true
  gemma:
    thinking:
      style: delimited
      start: "<think>"
      end: "</think>"
`
		writeConfigHome(t, home, configYAML)
		opts := Options{ConfigDir: home}
		if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
			t.Fatalf("ApplyConfig: %v", err)
		}

		want := []profiles.Entry{
			{
				Pattern: "gemma",
				Profile: domain.ModelProfile{
					Thinking: domain.ThinkingProfile{Style: domain.ThinkingDelimited, Start: "<think>", End: "</think>"},
				},
			},
			{
				Pattern: "minimax-m3",
				Profile: domain.ModelProfile{
					Thinking: domain.ThinkingProfile{
						Style:     domain.ThinkingDelimited,
						Start:     "<mm:think>",
						End:       "</mm:think>",
						PreOpened: true,
					},
				},
			},
		}
		if !reflect.DeepEqual(opts.ModelProfiles, want) {
			t.Errorf("opts.modelProfiles = %+v; want %+v", opts.ModelProfiles, want)
		}
	})

	t.Run("pre-opened: true beside another style is refused", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, "")
		const configYAML = `model-profiles:
  gpt-oss:
    thinking:
      style: harmony
      pre-opened: true
`
		writeConfigHome(t, home, configYAML)
		opts := Options{ConfigDir: home}
		err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
		if err == nil {
			t.Fatal("pre-opened: true under style: harmony — want a load error, got nil")
		}
		const wantMsg = "model-profiles.gpt-oss.thinking.pre-opened needs style: delimited"
		if !strings.Contains(err.Error(), wantMsg) {
			t.Errorf("error %q does not carry %q", err, wantMsg)
		}
	})
}

// Every axis of a `model-profiles:` entry is checked at LOAD, and a bad value on any of them is a
// startup error rather than a silently-dropped setting — because each one fails invisibly further
// down: an unknown format or style fails the first Rebind naming no config key, a pattern that does
// not compile parses no call at all, and an unmapped effort reaches the wire as nothing (a model
// that ignores an effort dial and a model that was never sent one answer alike). So every message
// has to name the full key path it is about, and spell out the vocabulary that key takes.
func TestApplyConfigBadModelProfileAxisErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		configYAML string
		wantIn     []string
	}{
		{
			name: "a tool-call-format outside the three the parse seam knows",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: markdown-fencd
`,
			wantIn: []string{
				"model-profiles.qwen3.8.tool-call-format", "markdown-fencd",
				"native", "markdown-fenced", "custom-regex",
			},
		},
		{
			name: "a custom-regex format with no pattern to parse with",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: custom-regex
`,
			wantIn: []string{"model-profiles.qwen3.8.tool-call-pattern", "custom-regex"},
		},
		{
			name: "a tool-call-pattern that does not compile",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: custom-regex
    tool-call-pattern: "(?<name>\\w+"
`,
			wantIn: []string{`model-profiles.qwen3.8.tool-call-pattern`, `(?<name>\w+`},
		},
		{
			name: "a tool-call-pattern under a format that never reads one",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: markdown-fenced
    tool-call-pattern: "(?<name>\\w+)"
`,
			wantIn: []string{
				"model-profiles.qwen3.8.tool-call-pattern",
				"model-profiles.qwen3.8.tool-call-format", "custom-regex",
			},
		},
		{
			name: "a tool-call-example under a format that never reads one",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: native
    tool-call-example: '<tool_call>read_file {"path": "a.go"}</tool_call>'
`,
			wantIn: []string{
				"model-profiles.qwen3.8.tool-call-example",
				"model-profiles.qwen3.8.tool-call-format", "custom-regex",
			},
		},
		{
			name: "a custom-regex pattern with no args group",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: custom-regex
    tool-call-pattern: '\[(?<name>\w+)\]'
`,
			wantIn: []string{"model-profiles.qwen3.8.tool-call-pattern", "args"},
		},
		{
			name: "a tool-call-example the pattern does not parse",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: custom-regex
    tool-call-pattern: '<tool_call>\s*(?<name>[\w.-]+)\s*(?<args>\{.*?\})\s*</tool_call>'
    tool-call-example: '<call>read_file {"path": "a.go"}</call>'
`,
			wantIn: []string{"model-profiles.qwen3.8.tool-call-example", `<call>read_file {\"path\": \"a.go\"}</call>`},
		},
		{
			name: "a tool-call-example beside a pattern with no args group",
			configYAML: `model-profiles:
  qwen3.8:
    tool-call-format: custom-regex
    tool-call-pattern: '\[(?<name>\w+)\]'
    tool-call-example: '[read_file]'
`,
			wantIn: []string{"model-profiles.qwen3.8.tool-call-pattern", "[read_file]"},
		},
		{
			name: "a thinking style outside the three strippers",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      style: delimted
`,
			wantIn: []string{
				"model-profiles.qwen3.8.thinking.style", "delimted",
				"none", "delimited", "harmony",
			},
		},
		{
			name: "an effort outside the widened vocabulary",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      effort: hihg
`,
			wantIn: []string{
				"model-profiles.qwen3.8.thinking.effort", "hihg",
				"off", "low", "medium", "high", "minimal", "xhigh", "max", "none",
			},
		},
		{
			name: "a negative reasoning limit",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      cut-tokens: -1
`,
			wantIn: []string{"model-profiles.qwen3.8.thinking.cut-tokens", "-1", "0 or more"},
		},
		{
			// The decoder refuses these two before any key is known, so the message names the value.
			name: "a fractional reasoning limit",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      cut-tokens: 1.5
`,
			wantIn: []string{`"1.5"`, "whole number"},
		},
		{
			name: "a whole reasoning limit written with a decimal point",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      cut-tokens: 8000.0
`,
			wantIn: []string{`"8000.0"`, "whole number"},
		},
		{
			name: "a delimited style with no token pair to strip with",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      style: delimited
`,
			wantIn: []string{
				"model-profiles.qwen3.8.thinking.style", "delimited",
				"model-profiles.qwen3.8.thinking.start",
				"model-profiles.qwen3.8.thinking.end",
			},
		},
		{
			name: "a delimited style holding only half its token pair",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      style: delimited
      start: "<think>"
`,
			wantIn: []string{
				"model-profiles.qwen3.8.thinking.style", "delimited",
				"model-profiles.qwen3.8.thinking.end",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tc.configYAML)

			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)

			if err == nil {
				t.Fatalf("%s — want a load error, got nil", tc.name)
			}
			for _, want := range tc.wantIn {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q — it must name the offending key path and the vocabulary", err, want)
				}
			}
		})
	}
}

// A profile that sets all four axes to legitimate values loads, and reaches the composition root
// whole — the other half of the check above: validation refuses typos, never a config that means
// exactly what it says.
func TestApplyConfigFullyValidModelProfileLoads(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	const configYAML = `model-profiles:
  qwen3.8:
    tool-call-format: custom-regex
    tool-call-pattern: "(?<name>[a-z_]+)\\s+(?<args>.*)"
    thinking:
      style: delimited
      start: "<think>"
      end: "</think>"
      effort: medium
  my-xml-model:
    tool-call-format: custom-regex
    tool-call-pattern: '<tool_call>\s*(?<name>[\w.-]+)\s*(?<args>\{.*?\})\s*</tool_call>'
    tool-call-example: '<tool_call>read_file {"path": "src/main.go"}</tool_call>'
`
	writeConfigHome(t, home, configYAML)
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	want := []profiles.Entry{
		{
			Pattern: "my-xml-model",
			Profile: domain.ModelProfile{
				ToolCallFormat:  domain.FormatCustomRegex,
				Pattern:         `<tool_call>\s*(?<name>[\w.-]+)\s*(?<args>\{.*?\})\s*</tool_call>`,
				ToolCallExample: `<tool_call>read_file {"path": "src/main.go"}</tool_call>`,
			},
		},
		{
			Pattern: "qwen3.8",
			Profile: domain.ModelProfile{
				ToolCallFormat: domain.FormatCustomRegex,
				Pattern:        `(?<name>[a-z_]+)\s+(?<args>.*)`,
				Thinking: domain.ThinkingProfile{
					Style:  domain.ThinkingDelimited,
					Start:  "<think>",
					End:    "</think>",
					Effort: domain.EffortMedium,
				},
			},
		},
	}
	if !reflect.DeepEqual(opts.ModelProfiles, want) {
		t.Errorf("opts.modelProfiles = %+v; want %+v", opts.ModelProfiles, want)
	}
}

// The other three styles need no token pair, so none of them is dragged into the delimited check: a
// profile naming them — or naming no style at all — loads with `start:`/`end:` left out entirely.
func TestApplyConfigTokenlessThinkingStylesLoad(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		configYAML string
		wantStyle  domain.ThinkingStyle
	}{
		{
			name: "the none style passes content through untouched",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      style: none
`,
			wantStyle: domain.ThinkingNone,
		},
		{
			name: "the harmony style reads gpt-oss channels",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      style: harmony
`,
			wantStyle: domain.ThinkingHarmony,
		},
		{
			name: "no style at all, just an effort",
			configYAML: `model-profiles:
  qwen3.8:
    thinking:
      effort: high
`,
			wantStyle: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			writeConfigHome(t, home, tc.configYAML)

			opts := Options{ConfigDir: home}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)

			if err != nil {
				t.Fatalf("ApplyConfig: %v — a style that needs no tokens must load without them", err)
			}
			if len(opts.ModelProfiles) != 1 || opts.ModelProfiles[0].Profile.Thinking.Style != tc.wantStyle {
				t.Errorf("opts.ModelProfiles = %+v; want one qwen3.8 entry with style %q",
					opts.ModelProfiles, tc.wantStyle)
			}
		})
	}
}

// With no `model-profiles:` map, opts.modelProfiles is empty — the user configures no shape, so the
// composition root resolves against the shipped table alone and, failing that, the zero profile.
func TestApplyConfigNoProfilesIsEmpty(t *testing.T) {
	t.Parallel()
	opts := Options{ConfigDir: testConfigHome(t, "")} // nothing but a startup server
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if len(opts.ModelProfiles) != 0 {
		t.Errorf("opts.modelProfiles = %+v; want no entries", opts.ModelProfiles)
	}
}

// APOGEE_CONFIG / APOGEE_WORKSPACE fill the config dir and workspace when their flags are
// not set, and the config file is then read from that env-resolved home.
func TestApplyConfigEnvDirsAndFile(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "cursor-shape: bar\n")
	ws := t.TempDir()
	getenv := func(k string) string {
		switch k {
		case EnvConfig:
			return home
		case EnvWorkspace:
			return ws
		default:
			return ""
		}
	}
	opts := Options{}
	if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.ConfigDir != home {
		t.Errorf("configDir = %q; want the APOGEE_CONFIG value %q", opts.ConfigDir, home)
	}
	if opts.Workspace != ws {
		t.Errorf("workspace = %q; want the APOGEE_WORKSPACE value %q", opts.Workspace, ws)
	}
	if opts.CursorShape != "bar" {
		t.Errorf("cursorShape = %q; want it read from the env-resolved config home", opts.CursorShape)
	}
}

// An explicit --config flag wins over APOGEE_CONFIG (the flag is not overlaid by env).
func TestApplyConfigFlagDirBeatsEnvDir(t *testing.T) {
	t.Parallel()
	flagHome := testConfigHome(t, "")
	getenv := func(k string) string {
		if k == EnvConfig {
			return filepath.Join(t.TempDir(), "ignored")
		}
		return ""
	}
	changed := func(name string) bool { return name == "config" }
	opts := Options{ConfigDir: flagHome}
	if err := ApplyConfig(&opts, changed, getenv, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.ConfigDir != flagHome {
		t.Errorf("configDir = %q; want the flag value %q (env must not overlay a set flag)", opts.ConfigDir, flagHome)
	}
}

// A malformed config file is a hard error — a typo'd setting must not be silently ignored.
func TestApplyConfigMalformedFileErrors(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "")
	writeConfigHome(t, home, "endpoint: [not a string\n")
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" }, os.ReadFile, noNotify)
	if err == nil {
		t.Fatal("malformed config: want an error, got nil")
	}
}

// A set-but-unparseable APOGEE_BYPASS is a hard error rather than a silently-ignored flag. The
// refusal is the env pass's lead — the variable and the value — around the sentence the row's Set
// refuses with, which is the settings writer's own for a bool: one wording per key, whichever
// source offered the value.
func TestApplyConfigBadBypassEnvErrors(t *testing.T) {
	t.Parallel()
	getenv := func(k string) string {
		if k == EnvBypass {
			return "yes-please"
		}
		return ""
	}
	opts := Options{ConfigDir: t.TempDir()}
	err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify)
	if err == nil {
		t.Fatal("invalid APOGEE_BYPASS: want an error, got nil")
	}
	const want = `apogee: invalid APOGEE_BYPASS "yes-please": bypass is true or false, not "yes-please"`
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}

// A mode outside the ladder in APOGEE_MODE is refused by the env pass itself, with the variable
// named, rather than carried raw for the Driver's own ParseMode to refuse at wiring: the row's Set
// admits the text through the mode hook (validateSettingMode — ParseMode's sentence), and the pass
// puts its lead in front. A mode ON the ladder lands exactly as it always did.
func TestApplyConfigBadModeEnvErrors(t *testing.T) {
	t.Parallel()
	getenv := func(k string) string {
		if k == EnvMode {
			return "fast"
		}
		return ""
	}
	opts := Options{ConfigDir: t.TempDir()}
	_, err := ResolveOptions(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify, testHostID)
	if err == nil {
		t.Fatal("invalid APOGEE_MODE: want an error, got nil")
	}
	const want = `apogee: invalid APOGEE_MODE "fast": invalid --mode "fast" (want plan, ask-before, allow-edits, or auto)`
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}

	getenv = func(k string) string {
		if k == EnvMode {
			return string(domain.ModeAuto)
		}
		return ""
	}
	opts = Options{ConfigDir: t.TempDir()}
	if _, err := ResolveOptions(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify, testHostID); err != nil {
		t.Fatalf("APOGEE_MODE=auto: %v", err)
	}
	if opts.Mode != string(domain.ModeAuto) {
		t.Errorf("mode = %q, want %q", opts.Mode, domain.ModeAuto)
	}
}

// An absent config file is not an error — a config file is optional — and resolves to exactly
// what an empty one does: every key of the schema at its built-in default.
func TestLoadFileConfigAbsentIsTheDefaults(t *testing.T) {
	t.Parallel()
	file, err := LoadFileConfig(filepath.Join(t.TempDir(), "config.yaml"), os.ReadFile, noNotify)
	if err != nil {
		t.Fatalf("absent config: unexpected error %v", err)
	}
	if diffs := structDiff(file, wantDefaults()); len(diffs) != 0 {
		t.Errorf("an absent config does not resolve to the defaults:\n%s", strings.Join(diffs, "\n"))
	}
}

// A read error other than not-exist propagates (it is not swallowed as "absent").
func TestLoadFileConfigReadErrorPropagates(t *testing.T) {
	t.Parallel()
	boom := errors.New("permission denied")
	readFile := func(string) ([]byte, error) { return nil, boom }
	_, err := LoadFileConfig("/some/config.yaml", readFile, noNotify)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read error = %v; want it propagated (not treated as absent)", err)
	}
}

// ----------------------------------------------------------------------------
// Which source won (the /settings override marker's input)
// ----------------------------------------------------------------------------

// overrideSources must agree with the PASSES themselves about which source beat the config file:
// the marker it feeds tells the user their file's value is not the one in force, so a marker naming
// a source that did not win would be a lie in both directions. The cases mirror applyFlags' and
// applyEnv's own predicates, including the shape that is easy to get wrong — an empty variable is
// not a setting.
func TestOverrideSourcesNameTheWinningSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		changed map[string]bool
		env     map[string]string
		want    map[string]Source
	}{
		{
			name: "nothing set leaves every key on the file",
			want: map[string]Source{},
		},
		{
			name: "an environment variable beats the file",
			env:  map[string]string{EnvServer: "workstation"},
			want: map[string]Source{"server": SourceEnv},
		},
		{
			name:    "an explicitly-set flag beats its own variable",
			changed: map[string]bool{"mode": true},
			env:     map[string]string{EnvMode: "auto"},
			want:    map[string]Source{"mode": SourceFlag},
		},
		{
			name: "an empty variable is not a setting",
			env:  map[string]string{EnvServer: ""},
			want: map[string]Source{},
		},
		{
			// The raw startup overrides name no config key since ADR 0036, so nothing marks a row
			// for them: a marker for a key the pane does not show would point at nothing.
			name:    "the raw endpoint override marks no row",
			changed: map[string]bool{"endpoint": true},
			env:     map[string]string{EnvEndpoint: "http://box:1111", EnvAPIKey: "sk-token"},
			want:    map[string]Source{},
		},
		{
			name:    "several keys are marked independently",
			changed: map[string]bool{"bypass": true},
			env:     map[string]string{EnvServer: "workstation"},
			want:    map[string]Source{"bypass": SourceFlag, "server": SourceEnv},
		},
		{
			// The hand-coded override's row names no variable, so the marker is its own predicate's.
			name: "the no-update-check variable marks update-check as the environment's",
			env:  map[string]string{EnvNoUpdateCheck: "1"},
			want: map[string]Source{"update-check": SourceEnv},
		},
		{
			name: "an empty no-update-check variable is not a setting",
			env:  map[string]string{EnvNoUpdateCheck: ""},
			want: map[string]Source{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := overrideSources(
				func(name string) bool { return tc.changed[name] },
				func(name string) string { return tc.env[name] },
			)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("overrideSources() = %v; want %v", got, tc.want)
			}
		})
	}
}

// ApplyConfig records the winning sources on the resolved options, because that is the only place
// the layers still exist: the /settings pane is handed the resolved options long after they have
// been collapsed into single values.
func TestApplyConfigRecordsOverrideSources(t *testing.T) {
	t.Parallel()
	getenv := func(name string) string {
		if name == EnvServer {
			return testServerName
		}
		return ""
	}
	opts := Options{ConfigDir: testConfigHome(t, ""), Mode: "auto"}
	changed := func(name string) bool { return name == "mode" }
	if err := ApplyConfig(&opts, changed, getenv, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	want := map[string]Source{"server": SourceEnv, "mode": SourceFlag}
	if !reflect.DeepEqual(opts.Overrides, want) {
		t.Errorf("opts.overrides = %v; want %v", opts.Overrides, want)
	}
}

// update-check resolves on the file and the default like any bool key, and APOGEE_NO_UPDATE_CHECK set
// to ANY non-empty value — `1`, `true`, even `false` — forces it off over a file `true`, because the
// variable says "no check", never a bool. Driven through ApplyConfig rather than resolveSources: the
// override is applied after the env pass and marked beside the other overrides, and both halves are
// what /settings reads.
func TestApplyConfigUpdateCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		fileYAML     string
		env          string
		want         bool
		wantOverride bool
	}{
		{name: "absent key ⇒ on", want: true},
		{name: "an explicit false turns it off", fileYAML: "update-check: false\n", want: false},
		{name: "the seeded template ships it on", fileYAML: string(defaultConfigYAML), want: true},
		{name: "the variable beats a file true", fileYAML: "update-check: true\n", env: "1",
			want: false, wantOverride: true},
		{name: "any non-empty value is off, even the word false", fileYAML: "update-check: true\n",
			env: "false", want: false, wantOverride: true},
		{name: "an empty variable is not a setting", fileYAML: "update-check: true\n", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := testConfigHome(t, "")
			if tt.fileYAML != "" {
				writeConfigHome(t, home, tt.fileYAML)
			}
			getenv := func(name string) string {
				if name == EnvNoUpdateCheck {
					return tt.env
				}
				return ""
			}
			opts := Options{ConfigDir: home}

			if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}

			if opts.UpdateCheck != tt.want {
				t.Errorf("opts.UpdateCheck = %v; want %v", opts.UpdateCheck, tt.want)
			}
			if got := opts.Overrides["update-check"] == SourceEnv; got != tt.wantOverride {
				t.Errorf("update-check marked as the environment's = %v; want %v (overrides %v)",
					got, tt.wantOverride, opts.Overrides)
			}
		})
	}
}

// Every key reports the source that supplied it once the layers are collapsed: a key only the
// Project config states is the project's, one only the global file states is the global file's, a
// key both files state is the project's (it outranks), an override is the override's, and a key
// nothing states is the built-in default. A bare `key:` states nothing.
func TestSourceOfReportsEachLayer(t *testing.T) {
	t.Parallel()

	global := "workflow-retries: 2\nauto-title: false\ncontext-files:\n  names: [A.md]\nmode: plan\nui:\n  spinner:\n"
	project := "context-files:\n  names: [B.md]\n"
	o, _ := resolveLayeredStartup(t, global, project, Options{}, nil)

	for path, want := range map[string]Source{
		"context-files.names": SourceProject,
		"workflow-retries":    SourceGlobal,
		"auto-title":          SourceGlobal,
		"mode":                SourceGlobal,
		"ui.spinner":          SourceDefault,
		"delegate-max-depth":  SourceDefault,
	} {
		if got := o.SourceOf(path); got != want {
			t.Errorf("SourceOf(%q) = %q; want %q", path, got, want)
		}
	}
}

// An override outranks both files, and the Project config outranks the global file: SourceOf reads
// the three facts resolution recorded in precedence order.
func TestSourceOfRanksOverridesOverTheFiles(t *testing.T) {
	t.Parallel()

	o := Options{
		Overrides:   map[string]Source{"mode": SourceEnv, "bypass": SourceFlag},
		ProjectKeys: map[string]bool{"mode": true, "workflow-retries": true},
		GlobalKeys:  map[string]bool{"mode": true, "bypass": true, "workflow-retries": true},
	}
	for path, want := range map[string]Source{
		"mode":             SourceEnv,
		"bypass":           SourceFlag,
		"workflow-retries": SourceProject,
		"auto-title":       SourceDefault,
	} {
		if got := o.SourceOf(path); got != want {
			t.Errorf("SourceOf(%q) = %q; want %q", path, got, want)
		}
	}
}

// Without a global file every key the project does not state is the default's, and the global
// file's keys are recorded only when there is one.
func TestSourceOfWithoutAGlobalFileIsTheDefault(t *testing.T) {
	t.Parallel()

	o, _ := resolveLayeredStartup(t, "", "workflow-retries: 6\n", Options{}, nil)

	if got := o.SourceOf("workflow-retries"); got != SourceProject {
		t.Errorf("SourceOf(workflow-retries) = %q; want %q", got, SourceProject)
	}
	if got := o.SourceOf("auto-title"); got != SourceDefault {
		t.Errorf("SourceOf(auto-title) = %q; want %q", got, SourceDefault)
	}
	if len(o.GlobalKeys) != 0 {
		t.Errorf("GlobalKeys = %v; want none without a global file", o.GlobalKeys)
	}
}

// The Parallel agents cap has three ranks and no fourth (ADR 0039 decision 2, amended 2026-09-19):
// a pin is never overruled, discovery answers when nothing is pinned, and the entry's own floor —
// 1, strictly serial, for a server nobody described; 4 for a keyed one — is what a session falls
// back to when neither can say.
func TestResolveParallelAgents(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		pinned     int
		discovered int
		floor      int
		want       int
	}{
		{name: "pin beats discovery", pinned: 2, discovered: 8, floor: 1, want: 2},
		{name: "a pin of 1 is still a pin", pinned: 1, discovered: 8, floor: 1, want: 1},
		{name: "discovery beats the default", pinned: 0, discovered: 4, floor: 1, want: 4},
		{name: "neither says anything", pinned: 0, discovered: 0, floor: 1, want: 1},
		{name: "a nonsense pin falls through", pinned: -3, discovered: 4, floor: 1, want: 4},
		{name: "a nonsense slot count falls through", pinned: 0, discovered: -1, floor: 1, want: 1},
		{name: "a keyed entry's floor is 4", pinned: 0, discovered: 0, floor: 4, want: 4},
		{name: "a keyed entry keeps what discovery says", pinned: 0, discovered: 2, floor: 4, want: 2},
		{name: "a keyed entry pinned to 1 stays 1", pinned: 1, discovered: 0, floor: 4, want: 1},
		{name: "an unkeyed non-loopback entry stays 1", pinned: 0, discovered: 0, floor: 1, want: 1},
		{name: "a floor of 0 reads 1", pinned: 0, discovered: 0, floor: 0, want: 1},
		{name: "a nonsense floor reads 1", pinned: 0, discovered: 0, floor: -2, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ResolveParallelAgents(tt.pinned, tt.discovered, tt.floor); got != tt.want {
				t.Errorf("ResolveParallelAgents(%d, %d, %d) = %d, want %d",
					tt.pinned, tt.discovered, tt.floor, got, tt.want)
			}
		})
	}
}

// The floor follows the KEY SOURCE, not the address: an entry that names a key any of the three ways,
// or speaks `wire: anthropic` — which ValidateServers lets stand keyless, a proxy in front — is a
// hosted server and reads 4; an unkeyed entry, on the LAN, on loopback or the ephemeral `--endpoint`
// one, reads 1. The launcher-built entry a `/model` profile load moves onto (launcher.go: name,
// endpoint and the launcher's own api-key, nothing else) is the loopback case in both shapes: keyless
// it stays serial, and with a key it reads four like any other keyed entry — the beat that binds its
// model reports the server's `total_slots` before a delegation can run.
func TestDefaultParallelAgentsFollowsTheKeySource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		entry ServerEntry
		want  int
	}{
		{name: "a literal key", entry: ServerEntry{Name: "hosted", Endpoint: "https://api.example.com/v1",
			APIKey: "sk-rented", PlaintextKeyOK: true}, want: 4},
		{name: "a key command", entry: ServerEntry{Name: "hosted", Endpoint: "https://api.example.com/v1",
			APIKeyCmd: "pass show hosted"}, want: 4},
		{name: "a key from the environment", entry: ServerEntry{Name: "hosted",
			Endpoint: "https://api.example.com/v1", APIKeyEnv: "HOSTED_API_KEY"}, want: 4},
		{name: "a keyless anthropic wire", entry: ServerEntry{Name: "claude-box",
			Endpoint: "https://api.anthropic.com", Wire: "anthropic"}, want: 4},
		{name: "an unkeyed LAN server", entry: ServerEntry{Name: "workstation",
			Endpoint: "http://192.168.64.1:1111"}, want: 1},
		{name: "an unkeyed loopback server", entry: ServerEntry{Name: "here",
			Endpoint: "http://127.0.0.1:1111"}, want: 1},
		{name: "the ephemeral --endpoint entry", entry: ServerEntry{Endpoint: "http://10.0.0.7:8080"}, want: 1},
		{name: "the launcher-built loopback entry without a key", entry: ServerEntry{Name: "qwen-32b",
			Endpoint: "http://127.0.0.1:1111"}, want: 1},
		{name: "the launcher-built loopback entry with the launcher's key", entry: ServerEntry{Name: "qwen-32b",
			Endpoint: "http://127.0.0.1:1111", APIKey: "launcher-token"}, want: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := DefaultParallelAgents(tt.entry); got != tt.want {
				t.Errorf("DefaultParallelAgents(%+v) = %d, want %d", tt.entry, got, tt.want)
			}
		})
	}
}

// A server entry's `request-extra:` passthrough (ADR 0085) loads as the canonical JSON of the mapping
// the file wrote, and every shape the Client could not merge — a non-mapping, a value JSON cannot
// carry, a top-level key the encoder owns — is a load error that names the entry and the key, so
// the user is pointed at the block to fix rather than at a request the upstream rejected later.
func TestServerEntryRequestExtraLoads(t *testing.T) {
	t.Parallel()
	const head = "server: box\nservers:\n  - name: box\n    endpoint: http://127.0.0.1:1111\n"
	tests := []struct {
		name    string
		extra   string // the request-extra lines, indented under the entry; "" leaves the key out
		want    RequestExtra
		wantErr string // a substring the refusal must carry beyond the entry and the key
	}{
		{name: "the key absent", want: ""},
		{
			name: "a nested mapping, keys sorted",
			extra: "    request-extra:\n" +
				"      provider: {order: [x, y], allow_fallbacks: false}\n      top_k: 20\n",
			want: `{"provider":{"allow_fallbacks":false,"order":["x","y"]},"top_k":20}`,
		},
		{
			name:  "a non-reserved null is a deletion, accepted",
			extra: "    request-extra: {temperature: null}\n",
			want:  `{"temperature":null}`,
		},
		{name: "a scalar", extra: "    request-extra: 5\n", wantErr: "not a mapping"},
		{name: "a list", extra: "    request-extra: [a, b]\n", wantErr: "not a mapping"},
		{name: "an explicit null", extra: "    request-extra: null\n", wantErr: "empty"},
		{name: "a NaN inside", extra: "    request-extra: {temperature: .nan}\n", wantErr: "JSON"},
		{name: "a nested non-string key", extra: "    request-extra: {provider: {1: x}}\n", wantErr: "JSON"},
		{name: "a top-level non-string key", extra: "    request-extra: {1: x}\n", wantErr: "JSON"},
		{name: "a non-string key inside a list", extra: "    request-extra: {a: [{1: x}]}\n",
			wantErr: "JSON"},
		{name: "a bool key", extra: "    request-extra: {provider: {true: x}}\n", wantErr: "JSON"},
		{name: "a mixed mapping", extra: "    request-extra: {provider: {1: x, a: y}}\n", wantErr: "JSON"},
		{
			name:  "a quoted numeric key is a string, accepted",
			extra: "    request-extra: {provider: {\"1\": x}}\n",
			want:  `{"provider":{"1":"x"}}`,
		},
		{name: "reserved model", extra: "    request-extra: {model: other}\n", wantErr: `"model"`},
		{name: "reserved messages", extra: "    request-extra: {messages: []}\n", wantErr: `"messages"`},
		{name: "reserved stream", extra: "    request-extra: {stream: false}\n", wantErr: `"stream"`},
		{name: "reserved stream_options", extra: "    request-extra: {stream_options: {}}\n",
			wantErr: `"stream_options"`},
		{name: "reserved tools", extra: "    request-extra: {tools: []}\n", wantErr: `"tools"`},
		{name: "reserved system", extra: "    request-extra: {system: hi}\n", wantErr: `"system"`},
		{name: "reserved model as null", extra: "    request-extra: {model: null}\n", wantErr: `"model"`},
		{name: "reserved tools as null", extra: "    request-extra: {tools: null}\n", wantErr: `"tools"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, head+tt.extra)}
			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ApplyConfig refused %q: %v", tt.extra, err)
				}
				if opts.StartupEntry.RequestExtra != tt.want {
					t.Errorf("StartupEntry.RequestExtra = %q; want %q",
						opts.StartupEntry.RequestExtra, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("ApplyConfig accepted %q; want a refusal", tt.extra)
			}
			for _, part := range []string{`"box"`, "request-extra", tt.wantErr} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("the refusal does not carry %s: %v", part, err)
				}
			}
		})
	}
}

// The passthrough is carried as a string so ServerEntry stays comparable, and it round-trips
// through the YAML writer as the mapping it was read from, never as a quoted JSON string the
// decoder would refuse on the next load.
func TestServerEntryRequestExtraRoundTrips(t *testing.T) {
	t.Parallel()
	in := ServerEntry{Name: "box", Endpoint: "http://h", RequestExtra: `{"provider":{"order":["x"]}}`}
	out, err := yaml.Marshal([]ServerEntry{in})
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	if strings.Contains(string(out), `'{`) || !strings.Contains(string(out), "request-extra:") {
		t.Fatalf("rendered %q; want request-extra as a YAML mapping", out)
	}
	var back []ServerEntry
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("yaml.Unmarshal of the rendered entry: %v", err)
	}
	if len(back) != 1 || back[0] != in {
		t.Errorf("round trip = %+v; want %+v", back, in)
	}
	// Absent stays absent: an entry with no passthrough renders no key at all.
	plain, err := yaml.Marshal([]ServerEntry{{Name: "box", Endpoint: "http://h"}})
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	if strings.Contains(string(plain), "request-extra") {
		t.Errorf("an entry with no passthrough rendered %q", plain)
	}
}

// A priced entry round-trips through the YAML writer as the `price:` mapping it was read from:
// only the stated rates render, so an omitted `cached-input:` stays omitted and still falls back to
// the input rate, a stated rate of 0 survives as a price, and an unpriced entry renders no key.
func TestServerEntryPriceRoundTrips(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		price      Price
		wantKeys   []string // the rate keys the rendered block must carry
		absentKeys []string // the keys the rendering must not carry at all
		wantCached float64
	}{
		{
			name:       "all three rates",
			price:      Price{Input: 0.3, Output: 1.2, CachedInput: 0.03, HasInput: true, HasOutput: true, HasCachedInput: true},
			wantKeys:   []string{"price:", "input: 0.3", "output: 1.2", "cached-input: 0.03"},
			wantCached: 0.03,
		},
		{
			name:       "cached-input omitted",
			price:      Price{Input: 3, Output: 15, HasInput: true, HasOutput: true},
			wantKeys:   []string{"price:", "input: 3", "output: 15"},
			absentKeys: []string{"cached-input"},
			wantCached: 3,
		},
		{
			name:     "zero rates",
			price:    Price{HasInput: true, HasOutput: true, HasCachedInput: true},
			wantKeys: []string{"price:", "input: 0", "output: 0", "cached-input: 0"},
		},
		{
			name:       "unpriced",
			price:      Price{},
			absentKeys: []string{"price", "input", "output", "cached-input"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := ServerEntry{Name: "box", Endpoint: "http://h", Price: tt.price}

			out, err := yaml.Marshal([]ServerEntry{in})
			if err != nil {
				t.Fatalf("yaml.Marshal: %v", err)
			}
			for _, key := range tt.wantKeys {
				if !strings.Contains(string(out), key) {
					t.Errorf("rendered %q; want it to carry %q", out, key)
				}
			}
			for _, key := range tt.absentKeys {
				if strings.Contains(string(out), key) {
					t.Errorf("rendered %q; want no %q", out, key)
				}
			}
			var back []ServerEntry
			if err := yaml.Unmarshal(out, &back); err != nil {
				t.Fatalf("yaml.Unmarshal of the rendered entry: %v", err)
			}
			if len(back) != 1 || back[0] != in {
				t.Fatalf("round trip = %+v; want %+v", back, in)
			}
			if got := back[0].Price.CachedInputRate(); got != tt.wantCached {
				t.Errorf("CachedInputRate() = %v; want %v", got, tt.wantCached)
			}
		})
	}
}

// A server entry's `price:` block loads its three rates with a presence flag each, so a rate of 0
// is a price rather than a key left out, and `cached-input:` falls back to the input rate. Every
// refusal names the entry and the key and points at removing it: the decoder's for a shape no price
// can have, ValidateServers' for a well-shaped block a call still could not be priced by.
func TestServerEntryPriceLoads(t *testing.T) {
	t.Parallel()
	const head = "server: box\nservers:\n  - name: box\n    endpoint: http://127.0.0.1:1111\n"
	tests := []struct {
		name       string
		price      string // the price lines, indented under the entry; "" leaves the key out
		want       Price
		wantCached float64
		wantErr    string // a substring the refusal must carry beyond the entry and the key
	}{
		{name: "the key absent", want: Price{}},
		{
			name:       "all three rates",
			price:      "    price: {input: 0.3, output: 1.2, cached-input: 0.03}\n",
			want:       Price{Input: 0.3, Output: 1.2, CachedInput: 0.03, HasInput: true, HasOutput: true, HasCachedInput: true},
			wantCached: 0.03,
		},
		{
			name:       "cached-input left out takes the input rate",
			price:      "    price:\n      input: 3\n      output: 15\n",
			want:       Price{Input: 3, Output: 15, HasInput: true, HasOutput: true},
			wantCached: 3,
		},
		{
			name:  "a zero rate is a price",
			price: "    price: {input: 0, output: 0}\n",
			want:  Price{HasInput: true, HasOutput: true},
		},
		{name: "missing output", price: "    price: {input: 3}\n", wantErr: "no output rate"},
		{name: "missing input", price: "    price: {output: 3, cached-input: 1}\n", wantErr: "no input rate"},
		{name: "a negative rate", price: "    price: {input: -1, output: 3}\n", wantErr: "input: -1 is not a rate"},
		{name: "a NaN rate", price: "    price: {input: 1, output: .nan}\n", wantErr: "output: NaN is not a rate"},
		{name: "an infinite cached rate", price: "    price: {input: 1, output: 2, cached-input: .inf}\n",
			wantErr: "cached-input: +Inf is not a rate"},
		{name: "an unknown sub-key", price: "    price: {input: 1, output: 2, reasoning: 4}\n",
			wantErr: `names "reasoning", which is not a rate`},
		{name: "a rate that is not a number", price: "    price: {input: cheap, output: 2}\n",
			wantErr: "not a number"},
		{name: "an empty rate", price: "    price: {input: 1, output: null}\n", wantErr: "output: is empty"},
		{name: "a scalar", price: "    price: 5\n", wantErr: "not a mapping"},
		{name: "an empty block", price: "    price: {}\n", wantErr: "is empty"},
		{name: "an explicit null", price: "    price: null\n", wantErr: "is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, head+tt.price)}

			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ApplyConfig refused %q: %v", tt.price, err)
				}
				if got := opts.StartupEntry.Price; got != tt.want {
					t.Errorf("StartupEntry.Price = %+v; want %+v", got, tt.want)
				}
				if got := opts.StartupEntry.Price.CachedInputRate(); got != tt.wantCached {
					t.Errorf("CachedInputRate() = %v; want %v", got, tt.wantCached)
				}
				return
			}
			if err == nil {
				t.Fatalf("ApplyConfig accepted %q; want a refusal", tt.price)
			}
			for _, part := range []string{`"box"`, "price:", tt.wantErr, "or remove the key"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("the refusal does not carry %s: %v", part, err)
				}
			}
		})
	}
}

// The root `currency:` label resolves to USD when absent, lands trimmed as written when stated, and
// a label that would print as nothing, as a sentence or as a terminal control sequence is refused
// at the file pass.
func TestCurrencyLoads(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		file    string
		want    string
		wantErr string
	}{
		{name: "absent is USD", file: "", want: "USD"},
		{name: "a stated code", file: "currency: EUR\n", want: "EUR"},
		{name: "a symbol", file: "currency: \"€\"\n", want: "€"},
		{name: "padding is trimmed", file: "currency: \"  GBP \"\n", want: "GBP"},
		{name: "a blank label", file: "currency: \"   \"\n", wantErr: "it is empty"},
		{name: "an empty label", file: "currency: \"\"\n", wantErr: "it is empty"},
		{name: "an over-long label", file: "currency: seventeen-letters\n", wantErr: "longer than 16"},
		{name: "a control character", file: "currency: \"U\\tSD\"\n", wantErr: "control character"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{ConfigDir: testConfigHome(t, tt.file)}

			err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
				os.ReadFile, noNotify)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ApplyConfig refused %q: %v", tt.file, err)
				}
				if opts.Currency != tt.want {
					t.Errorf("Currency = %q; want %q", opts.Currency, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("ApplyConfig accepted %q; want a refusal", tt.file)
			}
			for _, part := range []string{"currency", tt.wantErr} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("the refusal does not carry %s: %v", part, err)
				}
			}
		})
	}
}

// ApplyConfigOffer answers the project offer beside the refusal a config naming no startup server
// earns: *StartupUndetermined still comes back, and the offer is filled from the same read, as
// opts is.
func TestApplyConfigOfferFillsTheOfferBesideAnUndeterminedStartup(t *testing.T) {
	t.Parallel()
	globalPath, projectRoot := offerFixture(t, "mode: plan\n")
	opts := Options{ConfigDir: filepath.Dir(globalPath), Workspace: projectRoot, ServerFlagBound: true}

	offer, err := ApplyConfigOffer(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, noNotify)

	var undetermined *StartupUndetermined
	if !errors.As(err, &undetermined) {
		t.Fatalf("err = %v (%T); want a *StartupUndetermined", err, err)
	}
	assertOfferOf(t, opts, offer)
}

// A `fallback:` list decodes into the canonical FallbackList — names trimmed, file order kept — and
// Names reads them back; every shape no list of server names can have is refused at the decode,
// naming the entry, and an absent key is the empty list.
func TestServerEntryFallbackDecodes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		given     string
		wantNames []string
		wantAfter string
		wantErr   string
	}{
		{name: "the key absent", given: "{name: box, endpoint: http://h}"},
		{name: "one fallback", given: "{name: box, endpoint: http://h, fallback: [backup]}",
			wantNames: []string{"backup"}},
		{name: "an ordered list", given: "{name: box, endpoint: http://h, fallback: [second, first]}",
			wantNames: []string{"second", "first"}},
		{name: "names trimmed", given: `{name: box, endpoint: http://h, fallback: [" backup "]}`,
			wantNames: []string{"backup"}},
		{name: "a name holding a comma", given: `{name: box, endpoint: http://h, fallback: ["a, b"]}`,
			wantNames: []string{"a, b"}},
		{name: "a grace of its own", given: "{name: box, endpoint: http://h, fallback: [b], fallback-after: 90s}",
			wantNames: []string{"b"}, wantAfter: "90s"},
		{name: "a lone scalar", given: "{name: box, endpoint: http://h, fallback: backup}",
			wantErr: `servers: entry "box": fallback: (line 1) is not a list`},
		{name: "a mapping", given: "{name: box, endpoint: http://h, fallback: {a: b}}",
			wantErr: `servers: entry "box": fallback: (line 1) is not a list`},
		{name: "an empty list", given: "{name: box, endpoint: http://h, fallback: []}",
			wantErr: `servers: entry "box": fallback: (line 1) is empty`},
		{name: "an explicit null", given: "{name: box, endpoint: http://h, fallback: null}",
			wantErr: `servers: entry "box": fallback: (line 1) is empty`},
		{name: "a null item", given: "{name: box, endpoint: http://h, fallback: [a, null]}",
			wantErr: `servers: entry "box": fallback: (line 1) holds an item that is not a server name`},
		{name: "a blank item", given: `{name: box, endpoint: http://h, fallback: ["  "]}`,
			wantErr: `servers: entry "box": fallback: (line 1) holds an item that is not a server name`},
		{name: "a nested list", given: "{name: box, endpoint: http://h, fallback: [[a]]}",
			wantErr: `servers: entry "box": fallback: (line 1) holds an item that is not a server name`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var entry ServerEntry
			err := yaml.Unmarshal([]byte(tt.given), &entry)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("decoded %q as %+v; want a refusal", tt.given, entry)
				}
				if !strings.HasPrefix(err.Error(), tt.wantErr) {
					t.Errorf("error = %q; want it to start %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("yaml.Unmarshal(%q): %v", tt.given, err)
			}
			if got := entry.Fallback.Names(); !slices.Equal(got, tt.wantNames) {
				t.Errorf("Fallback.Names() = %q; want %q", got, tt.wantNames)
			}
			if entry.Fallback != NewFallbackList(tt.wantNames...) {
				t.Errorf("Fallback = %q; want the canonical %q", entry.Fallback, NewFallbackList(tt.wantNames...))
			}
			if entry.FallbackAfter != tt.wantAfter {
				t.Errorf("FallbackAfter = %q; want %q", entry.FallbackAfter, tt.wantAfter)
			}
		})
	}
}

// A `fallback-after:` grace reads as a length of time above 0, the absent key as two minutes; a 0,
// a negative length and text that is no duration are refused with the key named.
func TestParseFallbackAfter(t *testing.T) {
	t.Parallel()
	tests := []struct {
		value   string
		want    time.Duration
		wantErr string
	}{
		{value: "", want: 2 * time.Minute},
		{value: "  ", want: 2 * time.Minute},
		{value: "90s", want: 90 * time.Second},
		{value: "10m", want: 10 * time.Minute},
		{value: "0", wantErr: "apogee: invalid fallback-after 0s: want more than 0"},
		{value: "0s", wantErr: "apogee: invalid fallback-after 0s: want more than 0"},
		{value: "-5s", wantErr: "apogee: invalid fallback-after -5s: want more than 0"},
		{value: "soon", wantErr: `apogee: invalid fallback-after "soon": want a length of time like 2m or 90s`},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Parallel()
			got, err := ParseFallbackAfter(tt.value)
			if tt.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
					t.Fatalf("ParseFallbackAfter(%q) = %v, %v; want an error starting %q", tt.value, got, err, tt.wantErr)
				}
				if resolved := ResolveFallbackAfter(tt.value); resolved != 2*time.Minute {
					t.Errorf("ResolveFallbackAfter(%q) = %v; want the 2m default for a value that does not parse",
						tt.value, resolved)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("ParseFallbackAfter(%q) = %v, %v; want %v", tt.value, got, err, tt.want)
			}
			if resolved := ResolveFallbackAfter(tt.value); resolved != tt.want {
				t.Errorf("ResolveFallbackAfter(%q) = %v; want %v", tt.value, resolved, tt.want)
			}
		})
	}
}

// ValidateServers refuses a `fallback:` that names a server no entry carries, the entry itself, or
// one server twice, and a `fallback-after:` that is not a grace above 0 — each refusal naming the
// entry and the bad value. A fallback listed after its entry is still known.
func TestValidateServersRefusesABadFallback(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fallback FallbackList
		after    string
		wantErr  string
	}{
		{name: "the keys absent"},
		{name: "a fallback listed later", fallback: NewFallbackList("backup")},
		{name: "two fallbacks in order", fallback: NewFallbackList("cloud", "backup")},
		{name: "a grace of its own", fallback: NewFallbackList("backup"), after: "5m"},
		{name: "a grace with no list", after: "5m"},
		{name: "an unknown name", fallback: NewFallbackList("backup", "nowhere"),
			wantErr: `fallback: names "nowhere", which no servers: entry is called`},
		{name: "the entry itself", fallback: NewFallbackList("primary"),
			wantErr: `fallback: names "primary", this entry itself`},
		{name: "a name twice", fallback: NewFallbackList("backup", "cloud", "backup"),
			wantErr: `fallback: names "backup" twice`},
		{name: "a hand-built value that is no list", fallback: FallbackList("backup"),
			wantErr: "fallback: is not a list of server names"},
		{name: "a hand-built blank name", fallback: FallbackList(`[""]`),
			wantErr: "fallback: holds a name that is only whitespace"},
		{name: "a grace of 0", fallback: NewFallbackList("backup"), after: "0",
			wantErr: "fallback-after: invalid fallback-after 0s: want more than 0"},
		{name: "a negative grace", fallback: NewFallbackList("backup"), after: "-1m",
			wantErr: "fallback-after: invalid fallback-after -1m0s: want more than 0"},
		{name: "a grace that is no length", fallback: NewFallbackList("backup"), after: "later",
			wantErr: `fallback-after: invalid fallback-after "later": want a length of time`},
		{name: "a whitespace grace", fallback: NewFallbackList("backup"), after: "  ",
			wantErr: "fallback-after: is only whitespace"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateServers([]ServerEntry{
				{Name: "primary", Endpoint: "http://127.0.0.1:1111", Fallback: tt.fallback, FallbackAfter: tt.after},
				{Name: "backup", Endpoint: "http://127.0.0.1:2222"},
				{Name: "cloud", Endpoint: "https://llm.example.com"},
			})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateServers refused fallback %q / fallback-after %q — %v", tt.fallback, tt.after, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateServers accepted fallback %q / fallback-after %q; want a refusal", tt.fallback, tt.after)
			}
			want := `apogee: servers: entry 1 ("primary"): ` + tt.wantErr
			if !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error = %q; want it to start %q", err, want)
			}
		})
	}
}

// A bad `fallback:` in the file is refused at load, the way every other entry defect is, so a
// Driver never starts on a list that names a server it could not move to.
func TestApplyConfigRefusesAnUnknownFallback(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n  - name: testbox\n    endpoint: http://127.0.0.1:1111\n"+
		"    fallback: [nowhere]\nserver: testbox\n")
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, noNotify)
	if err == nil {
		t.Fatal("ApplyConfig accepted a fallback: naming no servers: entry; want a refusal")
	}
	if want := `servers: entry 1 ("testbox"): fallback: names "nowhere"`; !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q; want it to contain %q", err, want)
	}
}

// The one-run `--endpoint` entry is in no file, so it carries no fallback list and no grace, even
// when the configured startup entry has both.
func TestApplyConfigEphemeralEntryHasNoFallback(t *testing.T) {
	t.Parallel()
	home := testConfigHome(t, "servers:\n  - name: testbox\n    endpoint: http://127.0.0.1:1111\n"+
		"    fallback: [backup]\n    fallback-after: 5m\n  - name: backup\n    endpoint: http://127.0.0.1:2222\n"+
		"server: testbox\n")
	opts := Options{ConfigDir: home}
	getenv := func(name string) string {
		if name == EnvEndpoint {
			return "http://rented.example:8080/v1"
		}
		return ""
	}
	if err := ApplyConfig(&opts, func(string) bool { return false }, getenv, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if !opts.StartupEntry.Ephemeral {
		t.Fatal("StartupEntry.Ephemeral = false; want the override's one-run entry")
	}
	if opts.StartupEntry.Fallback != "" || opts.StartupEntry.FallbackAfter != "" {
		t.Errorf("ephemeral entry carries fallback %q / fallback-after %q; want neither",
			opts.StartupEntry.Fallback, opts.StartupEntry.FallbackAfter)
	}
}

// A `fallback:` list round-trips through the YAML writer as the list it was read from — never as
// the JSON string it is held as — an entry without one renders no key, and the field keeps
// ServerEntry comparable: two entries that differ only in their list are told apart with `!=`.
func TestServerEntryFallbackRoundTrips(t *testing.T) {
	t.Parallel()
	in := ServerEntry{Name: "box", Endpoint: "http://h", Fallback: NewFallbackList("cloud", "backup"),
		FallbackAfter: "90s"}
	out, err := yaml.Marshal([]ServerEntry{in})
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	if strings.Contains(string(out), `'[`) || !strings.Contains(string(out), "fallback:\n") ||
		!strings.Contains(string(out), "- cloud\n") {
		t.Fatalf("rendered %q; want fallback as a YAML list", out)
	}
	var back []ServerEntry
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("yaml.Unmarshal of the rendered entry: %v", err)
	}
	if len(back) != 1 || back[0] != in {
		t.Errorf("round trip = %+v; want %+v", back, in)
	}
	reordered := in
	reordered.Fallback = NewFallbackList("backup", "cloud")
	if reordered == in {
		t.Error("entries with differently ordered fallback lists compare equal; the order is the walk")
	}
	plain, err := yaml.Marshal([]ServerEntry{{Name: "box", Endpoint: "http://h"}})
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	if strings.Contains(string(plain), "fallback") {
		t.Errorf("an entry with no fallback rendered %q", plain)
	}
}

// TestBuiltInAllowRulesIsGlobalOnly pins `builtin-allow-rules` (ADR 0115): absent it resolves on,
// the global file switches it off, and a project file that states it — either way — changes nothing
// but earns the global-only notice that names it.
func TestBuiltInAllowRulesIsGlobalOnly(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, global, project string
		want, wantNotice      bool
	}{
		{name: "absent everywhere resolves on", want: true},
		{name: "the global file switches it off", global: "builtin-allow-rules: false\n"},
		{
			name: "a project file cannot switch it off", project: "builtin-allow-rules: false\n",
			want: true, wantNotice: true,
		},
		{
			name: "a project file cannot switch it back on", global: "builtin-allow-rules: false\n",
			project: "builtin-allow-rules: true\n", wantNotice: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			globalPath, projectRoot := layerFixture(t, tt.global, tt.project)

			o, notices := loadLayered(t, globalPath, projectRoot)

			if o.BuiltInAllowRules != tt.want {
				t.Errorf("BuiltInAllowRules = %v; want %v", o.BuiltInAllowRules, tt.want)
			}
			named := len(notices) == 1 && strings.Contains(notices[0], `"builtin-allow-rules"`)
			if named != tt.wantNotice {
				t.Errorf("notices = %q; want a global-only notice naming the key: %v", notices, tt.wantNotice)
			}
		})
	}
}
