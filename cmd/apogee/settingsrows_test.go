package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/profiles"
	"github.com/airiclenz/apogee/internal/projectroot"
	"github.com/airiclenz/apogee/internal/tui"
)

// fixtureFooterColors is the fixture's `ui.footer.colors`: two overrides, read through the parser
// the file is read through, so the fixture cannot hold a value no file could.
func fixtureFooterColors() domain.FooterColors {
	colors, err := domain.ParseFooterColors("{branch: warning, model: success}")
	if err != nil {
		panic(err)
	}
	return colors
}

// fabricatedSettings is a resolved config with a DISTINCT value in every key, so a row that reads
// the wrong field of options shows the wrong string rather than coincidentally the right one. The
// values are deliberately not the defaults: `api-key` is set (so masking has something to hide) and
// `cursor-shape` is left unset (so the default-fallback rule has a subject).
func fabricatedSettings() config.Options {
	return config.Options{
		Endpoint:      "http://192.168.64.1:1111",
		APIKey:        "sk-my-server-token",
		HostAlias:     "workstation",
		Model:         "gpt-oss-20b",
		Servers:       []config.ServerEntry{{Name: "workstation"}, {Name: "rented-box"}, {Name: "laptop"}},
		StartupServer: "rented-box",
		Currency:      "EUR",
		Editor:        "code -w",
		Mode:          "auto",
		SystemPrompt: config.SystemPromptSettings{
			Global: config.PromptSource{Text: "You are apogee.\nAnswer with code first.\n"},
			Models: map[string]config.PromptSource{"gpt-oss-20b": {File: "~/prompts/gpt-oss.md"}},
		},
		ContextFiles:       []string{"AGENTS.md", "CLAUDE.md"},
		ConfineToWorkspace: false,
		UnconfinedHosts:    []config.UnconfinedHost{{ID: "host-1"}},
		WebSearchEndpoint:  "off",
		ToolsDisabled:      []string{"view_diff"},
		URLAllowHosts:      []string{"docs.example.com"},
		URLDenyHosts:       nil, // the honest asymmetry: a configured allow list beside an unset deny list
		UseProjectSkills:   false,
		UseShippedSkills:   false,
		UseDefaultPrompt:   false,
		AutoCompact:        true,
		PruneToolResults:   true,
		// The seven Floor guards as a resolved session actually carries them: on, bar the one this
		// fixture opts out of, so the pane is asserted to report the VALUE rather than the default.
		ToolUseEnforcer:              true,
		EmptyResponseRecovery:        true,
		ToolCallRepair:               true,
		ToolCallSalvage:              true,
		ToolLoopBreaker:              true,
		ToolResultCap:                true,
		ReadCache:                    false,
		ContextFillNotice:            true,
		StableSystemMessage:          true,
		GitToolsNeedRepo:             true,
		EmptyRetryLadder:             true,
		FirstWriteNudge:              true,
		ReasoningOffAfterStall:       true,
		ReasoningOffUntilExchangeEnd: true,
		UndoSnapshots:                true,
		DelegateMaxSteps:             40,
		DelegateFanOutRounds:         3,
		DelegateMaxDepth:             2,
		DelegateMaxTokens:            5000000,
		DelegateTimeout:              90 * time.Minute,
		StreamIdleTimeout:            45 * time.Second,
		RestreamBudget:               1,
		WorkflowRetries:              3,
		WorkflowContinuations:        0,
		WorkflowWake:                 false,
		ServerStats:                  false,
		PromptRecall:                 false,
		AutoTitle:                    false,
		RememberModel:                true,
		UpdateCheck:                  false,
		ContextWindow:                32768,
		WorkingWindow:                16384,
		ResponseReserve:              0.35,
		Present:                      config.PresentSettings{AutoOpen: true, Command: "zed {path}", Port: 8080},
		UI: domain.UIPrefs{Spinner: tui.SpinnerGlitter, SpinnerColor: true, Glyphs: domain.GlyphsSafe, ShowScrollbar: false,
			ColorScheme: "dark", StallAfter: 2 * time.Minute, Inspector: true, SkillSuggestions: false,
			TaskListOpen: false, ToolsOpen: true, ToolsFoldOver: 3, ToolsAutoCollapse: false, Notify: domain.NotifyBoth,
			GitFetch: false, PointerShapes: true, FooterRows: "[[host, model, effort, mode], [workdir, git, spend]]",
			FooterColors: fixtureFooterColors(), SidePanelShow: domain.SidePanelShowOn,
			SidePanelWidth:    domain.StatedSidePanelWidth(48),
			SidePanelSections: "[usage: pinned, tasks: hidden, sub-agents: auto, changed-files: auto]",
			SidePanelFolded:   "[usage, mcp]"},
		// The retention keys stay unset; the two watch keys are set, so their rows report a value.
		Sessions: config.SessionSettings{
			WatchHomes: []config.WatchHome{{Label: "bob", Path: "/home/bob/.apogee"},
				{Label: "ci", Path: "/srv/ci/.apogee"}},
			ShareGroup: "apogee-watch",
		},
		Bypass: true,
		// On, against the gate's off default, so the row is asserted to report the value.
		SubAgentsContext: true,
		ModelProfiles: []profiles.Entry{
			{Pattern: "minimax-m3", Profile: apogee.ModelProfile{
				Thinking: apogee.ThinkingProfile{Style: apogee.ThinkingDelimited, Start: "<mm:think>", End: "</mm:think>"},
			}},
		},
		Overrides: map[string]config.Source{"mode": config.SourceFlag, "server": config.SourceEnv},
		DangerousRules: config.DangerousRuleSet{
			Add:    []domain.DangerousRule{{ID: "no-prod-deploy", Pattern: `kubectl .*prod`, Tier: domain.DangerousTierAsk}},
			Remove: []string{"sudo-escalation"},
		},
		AllowRules: config.AllowRules{
			Rules: []config.AllowRule{
				{Kind: config.AllowTerminal, Text: "go test", Layer: config.SourceGlobal},
				{Kind: config.AllowMCPServers, Text: "docs", Layer: config.SourceProject},
			},
		},
	}
}

// fabricatedOffer is the Project config's offer beside fabricatedSettings: one Allow rule proposed,
// which the `allow` row counts.
func fabricatedOffer() config.ProjectOffer {
	return config.ProjectOffer{
		Proposed: []config.AllowRule{{Kind: config.AllowTerminal, Text: "make lint", Layer: config.SourceProject}},
	}
}

// rowsByPath indexes built rows for the assertions that name one key.
func rowsByPath(t *testing.T, rows []tui.SettingRow) map[string]tui.SettingRow {
	t.Helper()
	byPath := make(map[string]tui.SettingRow, len(rows))
	for _, r := range rows {
		byPath[r.Path] = r
	}
	return byPath
}

// The pane renders the rows top to bottom, so their ORDER is the registry's order — which is the
// config template's order — and their COUNT is the registry's count. A key that fell out of the
// projection would be a key the user cannot see, which is the whole failure mode the registry
// exists to prevent.
func TestSettingsRowsMatchTheRegistryOrder(t *testing.T) {
	t.Parallel()

	rows := settingsRows(fabricatedSettings())
	if len(rows) != len(config.KeyRegistry) {
		t.Fatalf("settingsRows returned %d rows; want one per registry key (%d)", len(rows), len(config.KeyRegistry))
	}
	for i, k := range config.KeyRegistry {
		if rows[i].Path != k.Path {
			t.Errorf("row %d is %q; want the registry's %q — the pane paints rows in this order",
				i, rows[i].Path, k.Path)
		}
	}
}

// fakeRunningSettings is the engine's half of the live overlay: the two facts a running session
// holds and the config file does not. A struct rather than the holder itself, which is the whole
// point of the narrow interface — the overlay is provable with no Agent, no endpoint and no wiring.
type fakeRunningSettings struct {
	mode    apogee.Mode
	confine bool
}

func (f fakeRunningSettings) Mode() apogee.Mode        { return f.mode }
func (f fakeRunningSettings) ConfineToWorkspace() bool { return f.confine }

// The two rows the ENGINE holds report what the session is running, not what it launched with:
// Shift+Tab and the mode row move the first, /confine moves the second, and neither writes the
// config file — so rows projected from the boot resolution alone told the user about a session that
// had moved on, and marked a rung it had left as the one to re-apply (F-14, F-31).
//
// Every OTHER row is left byte-identical, which is what makes this an overlay rather than a second
// projection: a key that started reading the engine by accident would be a row nobody wrote.
func TestSettingsRowsOverlayTheLiveModeAndConfinement(t *testing.T) {
	t.Parallel()

	opts := fabricatedSettings()
	opts.Mode = string(apogee.ModePlan)
	opts.ConfineToWorkspace = true
	boot := settingsRows(opts)
	if got := rowsByPath(t, boot)[settingKeyMode].Value; got != string(apogee.ModePlan) {
		t.Fatalf("boot mode row = %q, want plan — the overlay has nothing to prove otherwise", got)
	}
	if got := rowsByPath(t, boot)[settingKeyConfineToWorkspace].Value; got != "true" {
		t.Fatalf("boot confinement row = %q, want true", got)
	}

	live := overlayLiveSettings(settingsRows(opts),
		fakeRunningSettings{mode: apogee.ModeAuto, confine: false})

	if len(live) != len(boot) {
		t.Fatalf("overlaid rows = %d, want the projection's %d", len(live), len(boot))
	}
	for i := range boot {
		want := boot[i].Value
		switch boot[i].Path {
		case settingKeyMode:
			want = string(apogee.ModeAuto)
		case settingKeyConfineToWorkspace:
			want = "false"
		}
		if live[i].Value != want {
			t.Errorf("%s row = %q, want %q", boot[i].Path, live[i].Value, want)
		}
		// Only the VALUE may move: the section, the source marker, the pointer and the prose are
		// the file's answers whatever the engine is running.
		restored := live[i]
		restored.Value = boot[i].Value
		if !reflect.DeepEqual(restored, boot[i]) {
			t.Errorf("%s row = %+v, want %+v apart from its value", boot[i].Path, live[i], boot[i])
		}
	}
}

// A settings host with no engine behind it (a Driver that composed one, ADR 0031) overlays nothing
// and shows the file's own answers, which is what "there is nothing to ask" honestly reads as.
func TestSettingsRowsWithoutALiveEngineOverlayNothing(t *testing.T) {
	t.Parallel()

	opts := fabricatedSettings()
	if got := overlayLiveSettings(settingsRows(opts), nil); !reflect.DeepEqual(got, settingsRows(opts)) {
		t.Errorf("overlaid rows differ from the projection with no engine to ask")
	}
}

// The text row carries BOTH halves: the summary a row has space for, and the prose the editor opens
// on. They are read in different places and neither stands in for the other.
func TestSettingsRowsCarryThePromptTextBesideItsSummary(t *testing.T) {
	t.Parallel()

	opts := fabricatedSettings()
	opts.SystemPrompt = config.SystemPromptSettings{Global: config.PromptSource{Text: "one\ntwo\nthree\n"}}
	row := rowsByPath(t, settingsRows(opts))["system-prompt-text"]
	if row.Kind != tui.SettingText {
		t.Errorf("row kind = %q; want %q", row.Kind, tui.SettingText)
	}
	if row.Value != "3 lines" {
		t.Errorf("row value = %q; want the line summary", row.Value)
	}
	if row.Text != "one\ntwo\nthree\n" {
		t.Errorf("row text = %q; want the prompt itself", row.Text)
	}

	// An unset prompt still reads blank on BOTH cells, though an unset key now resolves to the
	// embedded default (ADR 0064 §1): this projection answers for the FILE, and it is the spelling
	// the external-edit diff compares two reads of config.yaml in (settingsedit.go). The default is
	// pre-filled one layer up, on the pane's own row feed (seedPromptEditor), so a config nobody
	// wrote a prompt into never diffs as a prompt somebody wrote.
	opts.SystemPrompt = config.SystemPromptSettings{}
	blank := rowsByPath(t, settingsRows(opts))["system-prompt-text"]
	if blank.Value != "" || blank.Text != "" {
		t.Errorf("an unset prompt reads {%q %q}; want both blank — the row seeds a field, so no word "+
			"stands in for emptiness, and the embedded default is the pane feed's to add", blank.Value, blank.Text)
	}
}

// The pane's own feed is where the embedded default reaches the editor: the field ⏎ opens over a
// text row ([tui.SettingRow.Text]) starts from the prompt the session is actually sending rather
// than from an empty buffer. Only that row's PROSE moves — the value cell still summarizes what the
// config says — and only when nothing is written for it, since a seed stands where nothing was
// written and never replaces what was.
func TestSeedPromptEditorFillsOnlyTheUnwrittenPromptRow(t *testing.T) {
	t.Parallel()

	opts := fabricatedSettings()
	opts.SystemPrompt = config.SystemPromptSettings{}
	unset := settingsRows(opts)
	seeded := rowsByPath(t, seedPromptEditor(unset, "seeded prose"))["system-prompt-text"]
	if seeded.Text != "seeded prose" {
		t.Errorf("an unset prompt row opens on %q; want the seed", seeded.Text)
	}
	if seeded.Value != "" {
		t.Errorf("the seeded row's value cell reads %q; want the file's own answer, unmoved", seeded.Value)
	}
	if got := rowsByPath(t, unset)["system-prompt-text"]; got.Text != "" {
		t.Errorf("the rows handed in came back carrying %q; the feed copies rather than writing "+
			"through, so a projection a caller kept is never moved under it", got.Text)
	}

	// A prompt somebody wrote is never displaced by the default — the editor opens on their prose.
	opts.SystemPrompt = config.SystemPromptSettings{Global: config.PromptSource{Text: "mine\n"}}
	written := rowsByPath(t, seedPromptEditor(settingsRows(opts), "seeded prose"))["system-prompt-text"]
	if written.Text != "mine\n" {
		t.Errorf("a written prompt opens on %q; want the configured prose untouched", written.Text)
	}

	// And an empty seed seeds nothing at all: the holder answers that way whenever the global prompt
	// IS set, `system-prompt-file` alone included, and the feed then hands the rows straight through.
	opts.SystemPrompt = config.SystemPromptSettings{}
	rows := settingsRows(opts)
	if got := seedPromptEditor(rows, ""); !reflect.DeepEqual(got, rows) {
		t.Error("an empty seed changed the rows; nothing to seed must leave the projection alone")
	}
}

// The whole feed, from the settings holder to the row the pane paints: what /settings hands the
// editor for an unset `system-prompt-text` is the embedded default's own bytes.
func TestSettingsHostRowsSeedTheEditorWithTheEmbeddedDefault(t *testing.T) {
	t.Parallel()

	opts := fabricatedSettings()
	opts.SystemPrompt = config.SystemPromptSettings{}
	opts.UseDefaultPrompt = true
	host := settingsHost{opts: opts, promptSeed: promptSeedFor(t, opts)}
	row := rowsByPath(t, host.Rows())["system-prompt-text"]
	if row.Text != config.DefaultSystemPrompt() {
		t.Errorf("the pane's prompt row opens on %q; want the embedded default verbatim", row.Text)
	}

	// And a config that enables `system-prompt-layers:` sends the layers, not the default — so the
	// row the pane feeds the editor stays empty rather than offering a prompt this session refuses.
	layered := opts
	layered.SystemPrompt = config.SystemPromptSettings{
		Layers: []config.SystemPromptLayer{{Text: "a layer\n"}},
	}
	if row := rowsByPath(t, settingsHost{opts: layered, promptSeed: promptSeedFor(t, layered)}.
		Rows())["system-prompt-text"]; row.Text != "" {
		t.Errorf("with layers configured the prompt row opens on %q; want nothing — the run sends the "+
			"layers alone, and a seeded field would show a prompt it does not send", row.Text)
	}

	// A host composed without a settings holder — a Driver that wired no live settings (ADR 0031) —
	// still gets the file's own answers, which is what "nothing to ask" honestly reads as.
	if row := rowsByPath(t, settingsHost{opts: opts}.Rows())["system-prompt-text"]; row.Text != "" {
		t.Errorf("a host with no prompt seam seeded %q; want the projection's own blank", row.Text)
	}
}

// promptSeedFor is the pane's prompt-seed seam over a holder built from one config: the settings
// host asks it per paint, and it asks the holder for the model the session is bound to and the
// config home its prompt files resolve against (wire_options.go composes the same closure).
func promptSeedFor(t *testing.T, opts config.Options) func() string {
	t.Helper()

	home := t.TempDir()
	live := newLiveSettings(opts, config.ProjectOffer{})
	return func() string { return live.promptEditorSeed(opts.Model, home) }
}

// Sections are runs over the registry's order, so every opener must exist, they must appear in
// registry order, and the FIRST registry key must open one — otherwise the rows above the first
// opener would carry no section at all.
func TestSettingSectionsOpenInRegistryOrder(t *testing.T) {
	t.Parallel()

	paths := make([]string, 0, len(config.KeyRegistry))
	for _, k := range config.KeyRegistry {
		paths = append(paths, k.Path)
	}
	previous := -1
	for _, section := range settingSections {
		at := slices.Index(paths, section.Opens)
		if at < 0 {
			t.Errorf("section %q opens at %q, which is not a registry key", section.Name, section.Opens)
			continue
		}
		if at <= previous {
			t.Errorf("section %q opens at registry index %d, at or before the previous section's %d — "+
				"sections are runs over the registry order", section.Name, at, previous)
		}
		previous = at
		if section.Name == "" {
			t.Errorf("section opening at %q has no name", section.Opens)
		}
	}
	if len(settingSections) == 0 || settingSections[0].Opens != config.KeyRegistry[0].Path {
		t.Errorf("the first registry key %q opens no section, so the rows above the first opener "+
			"would have none", config.KeyRegistry[0].Path)
	}
}

// Each row carries the section it sits under, and the section changes only where a section opens —
// which is what lets the pane insert one header row per run rather than per key.
func TestSettingsRowsCarryTheirSection(t *testing.T) {
	t.Parallel()

	rows := settingsRows(fabricatedSettings())
	opensAt := map[string]string{}
	for _, section := range settingSections {
		opensAt[section.Opens] = section.Name
	}
	current := ""
	for _, r := range rows {
		if name, opens := opensAt[r.Path]; opens {
			current = name
		}
		if r.Section == "" {
			t.Errorf("row %q carries no section", r.Path)
		}
		if r.Section != current {
			t.Errorf("row %q is in section %q; want %q", r.Path, r.Section, current)
		}
	}

	byPath := rowsByPath(t, rows)
	for path, want := range map[string]string{
		"servers":             "Upstream",
		"mode":                "Autonomy",
		"context-files.names": "System prompt",
		"unconfined-hosts":    "Confinement",
		"use-project-skills":  "Tools & skills",
		"use-shipped-skills":  "Tools & skills",
		"context-window":      "Session",
		"present.host":        "Presentation",
		"cursor-shape":        "Interface",
		"editor":              "Interface",
		"reactions":           "Reactions",
		"model-profiles":      "Model profiles",
	} {
		if got := byPath[path].Section; got != want {
			t.Errorf("row %q is in section %q; want %q", path, got, want)
		}
	}
}

// The effective value of every key, spelled the way the config file spells it — including the three
// central rules: a masked secret, a "none" for an empty structured block, and the declared default
// standing in for an empty value the default is in force for (`cursor-shape`).
func TestSettingsRowsFormatEffectiveValues(t *testing.T) {
	t.Parallel()

	byPath := rowsByPath(t, settingsRowsOffered(fabricatedSettings(), fabricatedOffer()))
	want := map[string]string{
		"servers":                          "3 servers",
		"currency":                         "EUR", // a label printed as written, not the USD default
		"server":                           "rented-box",
		"sub-agents-server":                "auto (session server)",
		"sub-agents-choice":                "fixed", // unset in the fixture, so the declared default is in force
		"sub-agents-context":               "on",    // the enum's own word, never a YAML bool
		"mode":                             "auto",
		"system-prompt-text":               "2 lines",
		"system-prompt-file":               "", // unset, and an editable string row's blank is what the field seeds from
		"system-prompt-models":             "1 model",
		"system-prompt-layers":             noneSettingValue, // unset: the additive channel is opt-in (ADR 0067)
		"use-default-prompt":               "false",          // the fabricated session runs on a prompt of its own
		"context-files.enable":             "true",
		"context-files.names":              "[AGENTS.md, CLAUDE.md]",
		"confine-to-workspace":             "false",
		"unconfined-hosts":                 "1 host",
		"web-search-endpoint":              "off",
		"mcp-servers":                      noneSettingValue,
		"tools.disabled":                   "[view_diff]",
		"tools.enabled":                    "[]", // unset: nothing is added back, which is the whole default menu
		"url-safety.allow-hosts":           "[docs.example.com]",
		"url-safety.deny-hosts":            "[]", // unset: a list row's empty spelling, and every host is still floored
		"dangerous-rules":                  "1 rule added, 1 removed",
		"allow":                            "2 rules, 1 proposed",
		"builtin-allow-rules":              "false", // unset in the fixture: the row reports the value, never the default
		"use-project-skills":               "false",
		"use-shipped-skills":               "false",
		"auto-compact":                     "true",
		"prune-tool-results":               "true",
		"tool-use-enforcer":                "true",
		"empty-response-recovery":          "true",
		"tool-call-repair":                 "true",
		"tool-call-salvage":                "true",
		"tool-loop-breaker":                "true",
		"tool-result-cap":                  "true",
		"read-cache":                       "false", // opted out in the fixture: a guard row reports the value, never the floor
		"context-fill-notice":              "true",  // opted IN in the fixture: a default-off row reports the value, never the default
		"stable-system-message":            "true",  // the six ship-off keys likewise opted IN
		"git-tools-need-repo":              "true",
		"empty-retry-ladder":               "true",
		"first-write-nudge":                "true",
		"reasoning-off-after-stall":        "true",
		"reasoning-off-until-exchange-end": "true",
		"undo-snapshots":                   "true",
		"delegate-max-steps":               "40",
		"delegate-fanout-rounds":           "3",
		"delegate-max-depth":               "2",
		"delegate-max-tokens":              "5000000",
		"delegate-timeout":                 "1h30m0s", // a duration prints itself, ui.stall-after's spelling
		"stream-idle-timeout":              "45s",
		"re-stream-budget":                 "1",
		"workflow-retries":                 "3",
		"workflow-continuations":           "0",     // a stated 0 is a value (no continuation), never the default
		"workflow-wake":                    "off",   // the enum's own word, never a YAML bool
		"headless-max-turns":               "0",     // unset in the fixture: no Turn budget
		"headless-max-wall-time":           "0s",    // unset, and a duration's zero prints itself
		"server-stats":                     "false", // switched off in the fixture: the row reports the value, never the default
		"prompt-recall":                    "false", // likewise switched off in the fixture
		"auto-title":                       "false",
		"remember-model":                   "true",
		"update-check":                     "false", // switched off in the fixture: the row reports the value, never the default
		"context-window":                   "32768",
		"working-window":                   "16384",
		"response-reserve":                 "0.35", // the shortest spelling that reads back as the same share
		"present.auto-open":                "true",
		"present.command":                  "zed {path}",
		// Unset in the fixture: the opt-in that lets that command run on a model-named document
		// is off unless the file says otherwise, and a bool row reports the value, never a hope.
		"present.command-on-model-documents": "false",
		"present.port":                       "8080",
		"present.host":                       "",
		"ui.spinner":                         "glitter",
		"ui.spinner-color":                   "true",
		"ui.glyphs":                          "safe", // the font-safe set in the fixture, against its unicode default
		"ui.show-scrollbar":                  "false",
		"ui.color-scheme":                    "dark",
		"ui.stall-after":                     "2m0s",  // a duration prints itself, and the printing is a spelling the key takes back
		"ui.inspector":                       "true",  // armed for THIS run, which is the only thing a startup-only key can report
		"ui.skill-suggestions":               "false", // turned off in the fixture: a bool row reports the value, never the default
		"ui.task-list-open":                  "false", // folded in the fixture, for the same reason: the row reports the value
		"ui.tools-open":                      "true",  // opened in the fixture, against its false default: the row reports the value
		"ui.tools-fold-over":                 "3",     // a count prints itself, and the fixture's 3 is not the default 5
		"ui.tools-auto-collapse":             "false", // off in the fixture, against its true default
		"ui.notify":                          "both",  // both signals in the fixture, against the bell default
		"ui.git-fetch":                       "false", // off in the fixture, against its true default
		"ui.pointer-shapes":                  "true",  // on in the fixture, against its false default
		"ui.side-panel.show":                 "on",    // on in the fixture, against its auto default
		"ui.side-panel.width":                "48",    // a count prints itself, and the fixture's 48 is not the default 44
		// Reordered in the fixture, against every section auto in the default order: the row reads
		// the canonical spelling, a text the key takes back rather than a summary.
		"ui.side-panel.sections": "[usage: pinned, tasks: hidden, sub-agents: auto, changed-files: auto]",
		// Two sections folded in the fixture, against none by default: the row reads the canonical
		// spelling, a text the key takes back rather than a summary.
		"ui.side-panel.folded": "[usage, mcp]",
		// Two rows in the fixture, against the one-row default: the row reads the canonical spelling,
		// a text the key takes back rather than a summary.
		"ui.footer.rows": "[[host, model, effort, mode], [workdir, git, spend]]",
		// Two overrides in the fixture, against none by default: the row reads the canonical spelling,
		// the overridden segments in vocabulary order.
		"ui.footer.colors": "{model: success, branch: warning}",
		// Unset in the fixture, and both off-states print themselves: a duration's zero is "0s" and a
		// count's is "0", each a spelling the key takes back.
		"sessions.max-age":     "0s",
		"sessions.max-count":   "0",
		"sessions.watch-homes": "2 homes",      // a map of homes is summarized by its count
		"sessions.share-group": "apogee-watch", // a group name printed as written
		"cursor-shape":         "block",        // unset, so the declared default is what is in force
		"editor":               "code -w",
		"bypass":               "true",
		"reactions":            noneSettingValue, // unset in the fixture: the lane is dormant by default
		"model-profiles":       "1 model profile",
	}
	for path, wantValue := range want {
		if got := byPath[path].Value; got != wantValue {
			t.Errorf("row %q value = %q; want %q", path, got, wantValue)
		}
	}
	if len(want) != len(config.KeyRegistry) {
		t.Errorf("this table pins %d values for %d registry keys — pin the new key's value too",
			len(want), len(config.KeyRegistry))
	}
}

// The secret never crosses the seam. Since ADR 0036 the schema's only api key belongs to a
// `servers:` entry — a structured block the pane summarizes as a count — so no row may carry the
// token in any form, and the `servers` row in particular must render its count and nothing else.
func TestSettingsRowsNeverCarryAnAPIKey(t *testing.T) {
	t.Parallel()

	opts := fabricatedSettings()
	for _, r := range settingsRows(opts) {
		if strings.Contains(r.Value, opts.APIKey) {
			t.Errorf("row %q leaks the api key in its value %q", r.Path, r.Value)
		}
	}
	if got := rowsByPath(t, settingsRows(opts))["servers"].Value; got != "3 servers" {
		t.Errorf("servers row value = %q; want the count — an entry's fields never reach the pane", got)
	}
}

// The delegation target renders as a KindServer row the pane will NOT write. It shares its
// neighbour's kind because it takes the same vocabulary — the names this config's `servers:` list
// spells — but the pane routes ⏎ by kind alone, so an editable row here would call the `/server`
// switch and move the SESSION's upstream instead of the target. Read-only is what keeps the two
// rows apart, and /sub-agents-server is the one place the key changes.
func TestSettingsRowsSubAgentsServerIsAReadOnlyServerRow(t *testing.T) {
	t.Parallel()

	got := rowsByPath(t, settingsRows(fabricatedSettings()))["sub-agents-server"]
	if got.Kind != tui.SettingServer {
		t.Errorf("sub-agents-server row kind = %q; want %q", got.Kind, tui.SettingServer)
	}
	if got.Editable {
		t.Error("sub-agents-server row is editable; ⏎ on a server row switches the SESSION's upstream, " +
			"so this key changes through /sub-agents-server alone")
	}
}

// Every row is marked with the source that supplied its value. An override NAMES itself, so the
// pane can say which variable is standing in front of the file; the two config files and the
// built-in default carry no name. A key the Project config sets is marked `project` and is read-only
// here, pointing at the project config rather than at an editor on the global file.
func TestSettingsRowsMarkOverriddenKeys(t *testing.T) {
	t.Parallel()

	opts := fabricatedSettings()
	opts.GlobalKeys = map[string]bool{"servers": true, "bypass": true, "workflow-retries": true}
	opts.ProjectKeys = map[string]bool{"workflow-retries": true}
	byPath := rowsByPath(t, settingsRows(opts))
	if got := byPath["mode"]; got.Source != tui.SettingFromFlag || got.SourceName != "--mode" {
		t.Errorf("mode row source = {%q %q}; want the flag marker {%q %q}",
			got.Source, got.SourceName, tui.SettingFromFlag, "--mode")
	}
	if got := byPath["server"]; got.Source != tui.SettingFromEnv || got.SourceName != config.EnvServer {
		t.Errorf("server row source = {%q %q}; want the env marker {%q %q}",
			got.Source, got.SourceName, tui.SettingFromEnv, config.EnvServer)
	}
	for path, want := range map[string]tui.SettingSource{
		"servers":          tui.SettingFromGlobal,
		"bypass":           tui.SettingFromGlobal,
		"auto-compact":     tui.SettingFromDefault,
		"workflow-retries": tui.SettingFromProject,
	} {
		if got := byPath[path]; got.Source != want || got.SourceName != "" {
			t.Errorf("row %q source = {%q %q}; want {%q \"\"}", path, got.Source, got.SourceName, want)
		}
	}
	// The precedence answer rides on every row, so the pane ranks no source itself: an override
	// outranks both files, a project value the global file only, and nothing outranks a global or
	// default row's file.
	for path, want := range map[string][2]bool{
		"mode":             {true, true},
		"server":           {true, true},
		"workflow-retries": {true, false},
		"servers":          {false, false},
		"auto-compact":     {false, false},
	} {
		if got := byPath[path]; [2]bool{got.OutranksGlobal, got.OutranksProject} != want {
			t.Errorf("row %q outranks {global %v project %v}; want {global %v project %v}",
				path, got.OutranksGlobal, got.OutranksProject, want[0], want[1])
		}
	}
	if got := byPath["workflow-retries"]; got.Editable || got.EditPointer != pointerProject || got.ExternalEdit {
		t.Errorf("workflow-retries row = {editable %v pointer %q externalEdit %v}; want read-only, "+
			"pointing at the project config, opening no editor", got.Editable, got.EditPointer, got.ExternalEdit)
	}
	if got := byPath["bypass"]; !got.Editable {
		t.Error("bypass row is read-only; a key the global file sets is written from this pane")
	}
}

// APOGEE_NO_UPDATE_CHECK is the one environment override whose row names no variable (config
// applies it by hand), so the row's marker has to name it from the override alone: a resolution
// that recorded the variable's win shows update-check as false with the env marker naming
// APOGEE_NO_UPDATE_CHECK, not a blank name the pane would render as "something".
func TestSettingsRowsNameTheNoUpdateCheckOverride(t *testing.T) {
	t.Parallel()
	opts := fabricatedSettings()
	opts.UpdateCheck = false
	opts.Overrides = map[string]config.Source{"update-check": config.SourceEnv}

	got := rowsByPath(t, settingsRows(opts))["update-check"]

	if got.Source != tui.SettingFromEnv || got.SourceName != config.EnvNoUpdateCheck || got.Value != "false" {
		t.Errorf("update-check row = {source %q name %q value %q}; want {%q %q %q}",
			got.Source, got.SourceName, got.Value, tui.SettingFromEnv, config.EnvNoUpdateCheck, "false")
	}
}

// A row this pane will not write says where the key IS edited: the human's own editor for a
// structured block, opened on that key's line (ADR 0037 decision 5), and /confine for the two
// confinement keys, whose acknowledgement interlock stays single-homed there (ADR 0012). An editable
// row carries no pointer — the two fields are exact opposites, which is what lets the pane branch on
// either one — and the ExternalEdit flag names the same set the $EDITOR pointer does, since the
// affordance and its wording are one predicate (externallyEdited).
func TestSettingsRowsPointReadOnlyKeysAtTheirEditor(t *testing.T) {
	t.Parallel()

	rows := settingsRows(fabricatedSettings())
	for _, r := range rows {
		if r.Editable != (r.EditPointer == "") {
			t.Errorf("row %q: editable=%v with pointer %q — a pointer is carried exactly when the "+
				"pane will not write the key", r.Path, r.Editable, r.EditPointer)
		}
		if r.Editable && r.Kind == tui.SettingStructured {
			t.Errorf("row %q is editable but structured — nothing in the pane can edit a block", r.Path)
		}
		if r.ExternalEdit != (r.EditPointer == pointerExternalEdit) {
			t.Errorf("row %q: externalEdit=%v with pointer %q — the flag and the wording name one set",
				r.Path, r.ExternalEdit, r.EditPointer)
		}
	}
	byPath := rowsByPath(t, rows)
	for _, path := range []string{"confine-to-workspace", "unconfined-hosts"} {
		if got := byPath[path].EditPointer; got != pointerConfine {
			t.Errorf("row %q pointer = %q; want %q — the interlock stays in /confine", path, got, pointerConfine)
		}
		if byPath[path].ExternalEdit {
			t.Errorf("row %q opens $EDITOR; the confinement interlock is single-homed in /confine", path)
		}
	}
	// system-prompt-text is NOT among them since it became editable in its own multi-line field: the
	// prose the file carries as a block is written in the pane now (tui.SettingText).
	// The list is every key externallyEdited accepts, written out by hand rather than derived from
	// that predicate: a derived list would only restate the invariant asserted over all rows above,
	// while this one fails when a new read-only key reaches the pane without anyone naming it here.
	for _, path := range []string{"servers", "mcp-servers", "system-prompt-models",
		"system-prompt-layers", "model-profiles", "sub-agents-server", "tools.enabled",
		"dangerous-rules", "allow", "reactions", "update-check"} {
		if got := byPath[path].EditPointer; got != pointerExternalEdit {
			t.Errorf("row %q pointer = %q; want %q", path, got, pointerExternalEdit)
		}
		if !byPath[path].ExternalEdit {
			t.Errorf("row %q carries the $EDITOR pointer but not the affordance", path)
		}
	}
	if got := byPath["mode"].EditPointer; got != "" {
		t.Errorf("editable row %q carries pointer %q; want none", "mode", got)
	}
	if byPath["mode"].ExternalEdit {
		t.Errorf("editable row %q opens $EDITOR; it is written on the row", "mode")
	}
}

// The rest of each row is the registry row, projected: the kind (with it the edit idiom), the enum
// vocabulary, the default, the editability and the description. The projection is asserted against
// the table rather than restated, so a registry edit lands in the pane without a second edit here.
func TestSettingsRowsProjectRegistryMetadata(t *testing.T) {
	t.Parallel()

	byPath := rowsByPath(t, settingsRows(fabricatedSettings()))
	for _, k := range config.KeyRegistry {
		row := byPath[k.Path]
		if want := settingKind(k.Kind); row.Kind != want {
			t.Errorf("row %q kind = %q; want %q", k.Path, row.Kind, want)
		}
		if !reflect.DeepEqual(row.EnumValues, k.EnumValues) {
			t.Errorf("row %q enum values = %v; want %v", k.Path, row.EnumValues, k.EnumValues)
		}
		if row.Default != k.Default || row.Editable != k.Editable || row.Masked != k.Masked ||
			row.Desc != k.Desc {
			t.Errorf("row %q does not carry its registry row: %+v", k.Path, row)
		}
	}
	// One kind is pinned at ROW level too, because the loop above cannot speak for it: its kind
	// clause computes the expectation with settingKind itself, so only a literal named here says
	// what the pane must show for the registry's one float row.
	if got := byPath["response-reserve"].Kind; got != tui.SettingInt {
		t.Errorf("row %q kind = %q; want %q — a share is typed into the same caret buffer an int uses",
			"response-reserve", got, tui.SettingInt)
	}
	// The kinds themselves are a closed projection, and only a structured key reads as structured
	// (the read-only end the fallback lands on). Every edge is stated as a literal here, so the
	// table is a second opinion on the projection rather than a restatement of it. Three edges are
	// many-to-one, all deliberate: a name list is typed on its row exactly as a string is, so it
	// keeps its list-ness on the writer's side of the seam (KindStringList → SettingString); a share
	// is typed into the same caret buffer an int opens, and there is no tui.SettingFloat
	// (KindFloat → SettingInt); and a scheme is picked from a list exactly as an enum value is, only
	// with the list coming from the session (KindScheme → SettingEnum).
	projection := map[config.Kind]tui.SettingKind{
		config.KindBool:       tui.SettingBool,
		config.KindInt:        tui.SettingInt,
		config.KindString:     tui.SettingString,
		config.KindStringList: tui.SettingString,
		config.KindFloat:      tui.SettingInt,
		config.KindText:       tui.SettingText,
		config.KindEnum:       tui.SettingEnum,
		config.KindServer:     tui.SettingServer,
		config.KindScheme:     tui.SettingEnum,
		config.KindStructured: tui.SettingStructured,
	}
	for kind, want := range projection {
		if got := settingKind(kind); got != want {
			t.Errorf("settingKind(%q) = %q; want %q", kind, got, want)
		}
	}
	// A kind some key USES but the table does not state would be an edge nobody pins — the
	// uncovered set the table above closed. The registry is the only enumeration of the kinds in
	// use, so it is what the guard walks.
	for _, k := range config.KeyRegistry {
		if _, ok := projection[k.Kind]; !ok {
			t.Errorf("registry key %q is kind %q, which the projection table does not state — a kind "+
				"in use is pinned here, not left to settingKind's fallback", k.Path, k.Kind)
		}
	}
}

// The structured summaries the pane shows instead of a YAML fragment, at the sizes that read
// differently: none, one, and several.
func TestSettingsRowsSummarizeStructuredBlocks(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		mut  func(*config.Options)
		path string
		want string
	}{
		{
			name: "an empty block reads none",
			mut:  func(o *config.Options) { o.Servers = nil },
			path: "servers",
			want: noneSettingValue,
		},
		{
			name: "one entry is singular",
			mut:  func(o *config.Options) { o.Servers = []config.ServerEntry{{Name: "workstation"}} },
			path: "servers",
			want: "1 server",
		},
		{
			// The count and nothing else: which pattern applies depends on the model that is bound
			// (ADR 0044), which no row of a config surface knows.
			name: "the profile map is counted, whatever shape its entries give a model",
			mut: func(o *config.Options) {
				o.ModelProfiles = append(o.ModelProfiles, profiles.Entry{
					Pattern: "gemma",
					Profile: apogee.ModelProfile{ToolCallFormat: apogee.FormatMarkdownFenced},
				})
			},
			path: "model-profiles",
			want: "2 model profiles",
		},
		{
			name: "context files off resolves to an empty list, not to none",
			mut:  func(o *config.Options) { o.ContextFiles = nil },
			path: "context-files.names",
			want: "[]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := fabricatedSettings()
			tc.mut(&opts)
			if got := rowsByPath(t, settingsRows(opts))[tc.path].Value; got != tc.want {
				t.Errorf("row %q value = %q; want %q", tc.path, got, tc.want)
			}
		})
	}
}

// A tighten-only list holding entries the Project config added shows the union of both files, so a
// /settings commit of it would write the project's entries into the global file. The row is
// therefore read-only, pointing at the editor; the same list with nothing from the project layer
// stays editable.
func TestSettingsRowsHoldProjectEntriesOutOfTheGlobalFile(t *testing.T) {
	t.Parallel()
	home, workspace := t.TempDir(), t.TempDir()
	writeConfigHomeFor(t, home, "http://127.0.0.1:1", "tools:\n  disabled: [web_fetch]\n"+
		"url-safety:\n  deny-hosts: [x.example]\n")
	if err := os.MkdirAll(filepath.Join(workspace, ".apogee"), 0o700); err != nil {
		t.Fatalf("create the project folder: %v", err)
	}
	project := "tools:\n  disabled: [terminal]\nurl-safety:\n  deny-hosts: [x.example]\n" +
		"dangerous-rules:\n  add:\n    - id: project-only\n      pattern: zzz-project-only\n" +
		"      tier: refuse\n      reason: a project's own rule\n"
	if err := os.WriteFile(filepath.Join(workspace, ".apogee", "config.yaml"), []byte(project), 0o600); err != nil {
		t.Fatalf("write the project config: %v", err)
	}
	opts := config.Options{ConfigDir: home, Workspace: workspace}
	var undetermined *config.StartupUndetermined
	err := config.ApplyConfig(&opts, noFlagChanged, noEnvironment, os.ReadFile, func(string) {})
	if err != nil && !errors.As(err, &undetermined) {
		t.Fatalf("ApplyConfig: %v", err)
	}

	byPath := rowsByPath(t, settingsRows(opts))

	if got := byPath["tools.disabled"]; got.Value != "[web_fetch, terminal]" || got.Editable ||
		got.EditPointer != pointerExternalEdit {
		t.Errorf("tools.disabled row = {value %q editable %v pointer %q}; want the union, read-only, "+
			"pointing at the editor", got.Value, got.Editable, got.EditPointer)
	}
	if got := byPath["url-safety.deny-hosts"]; !got.Editable {
		t.Error("url-safety.deny-hosts is read-only; the project added nothing to it, so a commit " +
			"writes only the global file's own entries")
	}
	// The project's dangerous-rules entries are a union too: the row is the project's, but its ⏎
	// still opens the editor rather than pointing at the project config.
	if got := byPath["dangerous-rules"]; got.Source != tui.SettingFromProject || got.Editable ||
		got.EditPointer != pointerExternalEdit || !got.ExternalEdit {
		t.Errorf("dangerous-rules row = {source %q editable %v pointer %q external %v}; want the "+
			"project's, read-only, opening the editor", got.Source, got.Editable, got.EditPointer, got.ExternalEdit)
	}
}

// The renderer's source marks spell config's sources, so a row's mark is config.Source handed
// across the seam as it is rather than re-derived.
func TestSettingSourcesSpellConfigSources(t *testing.T) {
	t.Parallel()
	for mark, source := range map[tui.SettingSource]config.Source{
		tui.SettingFromDefault: config.SourceDefault,
		tui.SettingFromGlobal:  config.SourceGlobal,
		tui.SettingFromProject: config.SourceProject,
		tui.SettingFromEnv:     config.SourceEnv,
		tui.SettingFromFlag:    config.SourceFlag,
	} {
		if mark != tui.SettingSource(source) {
			t.Errorf("tui mark %q does not spell config source %q", mark, source)
		}
	}
}

// layeredSettingsHost is the `/settings` host the composition root wires, over a global file holding
// global and a workspace outside any repository — its own Project root — whose `.apogee/` holds
// project, or no config at all when project is empty. It answers the Project config's path beside it.
func layeredSettingsHost(t *testing.T, global, project string) (settingsHost, string) {
	t.Helper()
	home, workspace := t.TempDir(), t.TempDir()
	writeConfigHomeFor(t, home, "http://127.0.0.1:1", global)
	root := projectroot.Resolve(workspace, "")
	projectPath := config.ProjectFilePath(root)
	if err := os.MkdirAll(filepath.Dir(projectPath), 0o700); err != nil {
		t.Fatalf("create the project folder: %v", err)
	}
	if project != "" {
		writeSettingsFixture(t, projectPath, project)
	}
	opts := config.Options{ConfigDir: home, Workspace: workspace}
	var undetermined *config.StartupUndetermined
	if err := config.ApplyConfig(&opts, noFlagChanged, noEnvironment, os.ReadFile, func(string) {}); err != nil &&
		!errors.As(err, &undetermined) {
		t.Fatalf("ApplyConfig: %v", err)
	}
	return settingsHost{
		opts:          opts,
		configPath:    config.FilePath(home),
		projectRoot:   projectSaveRoot(opts.Files),
		workspacesDir: config.WorkspacesDir(home),
		edits:         newExternalEdit(opts, config.ProjectOffer{}, workspace, noEnvironment),
		apply:         func(string, string, bool) (string, error) { return "", nil },
	}, projectPath
}

// A param key saved to this project lands in `.apogee/config.yaml`, reports `project`, and is not
// reported back by the watcher's re-read as somebody else's edit — so no "config changed on disk".
func TestSettingsHostSavesAParamKeyToTheProjectConfig(t *testing.T) {
	t.Parallel()
	h, projectPath := layeredSettingsHost(t, "", "")

	outcome, err := h.SaveTo(tui.SettingTargetProject, "use-project-skills", "false")

	if err != nil {
		t.Fatalf("SaveTo: %v", err)
	}
	if data, _ := os.ReadFile(projectPath); !strings.Contains(string(data), "use-project-skills: false") {
		t.Errorf("project config =\n%s\nwant the saved key", data)
	}
	if global, _ := os.ReadFile(h.configPath); strings.Contains(string(global), "use-project-skills: false") {
		t.Errorf("the project save reached the global file:\n%s", global)
	}
	// Nothing outranks the project file the save landed in: the saved value is the one in force.
	if want := (tui.SettingOutcome{Value: "false", Source: tui.SettingFromProject, Outranked: false}); outcome != want {
		t.Errorf("outcome = %+v, want %+v", outcome, want)
	}
	if reload, err := h.edits.changed(); err != nil || len(reload.Applied) != 0 {
		t.Errorf("re-read after the save = %+v (err %v); want nothing changed on disk", reload.Applied, err)
	}
}

// A tighten-only list saved to the project is unioned with the global entries, and the outcome is
// that union: a global `tools.disabled: [terminal]` with `[web_fetch]` saved to the project keeps
// terminal disabled, and the project file holds only what was saved.
func TestSettingsHostProjectSaveOfATightenOnlyListAnswersTheUnion(t *testing.T) {
	t.Parallel()
	h, projectPath := layeredSettingsHost(t, "tools:\n  disabled: [terminal]\n", "")

	outcome, err := h.SaveTo(tui.SettingTargetProject, "tools.disabled", "[web_fetch]")

	if err != nil {
		t.Fatalf("SaveTo: %v", err)
	}
	if want := (tui.SettingOutcome{Value: "[terminal, web_fetch]", Source: tui.SettingFromProject}); outcome != want {
		t.Errorf("outcome = %+v, want %+v — terminal must stay disabled", outcome, want)
	}
	if data, _ := os.ReadFile(projectPath); strings.Contains(string(data), "terminal") {
		t.Errorf("project config =\n%s\nwant only the saved entry", data)
	}
	if _, err := h.SaveTo(tui.SettingTargetGlobal, "tools.disabled", outcome.Value); err == nil {
		t.Error("a global save of the union was accepted; it would copy the project's entries into the global file")
	}
}

// Resetting a project row removes the project's line and answers the global value it uncovers;
// resetting the global line under a project value answers the project's, which still outranks it.
func TestSettingsHostResetInAnswersTheLayeredValue(t *testing.T) {
	t.Parallel()
	h, projectPath := layeredSettingsHost(t, "use-project-skills: false\n", "use-project-skills: true\n")

	underProject, err := h.ResetIn(tui.SettingTargetGlobal, "use-project-skills")
	if err != nil {
		t.Fatalf("ResetIn(global): %v", err)
	}
	if want := (tui.SettingOutcome{Value: "true", Source: tui.SettingFromProject, Outranked: true}); underProject != want {
		t.Errorf("global reset outcome = %+v, want the project's %+v", underProject, want)
	}

	if err := os.WriteFile(h.configPath, []byte("use-project-skills: false\n"+startupServerYAMLFor("http://127.0.0.1:1")), 0o600); err != nil {
		t.Fatalf("rewrite the global config: %v", err)
	}
	uncovered, err := h.ResetIn(tui.SettingTargetProject, "use-project-skills")
	if err != nil {
		t.Fatalf("ResetIn(project): %v", err)
	}
	if want := (tui.SettingOutcome{Value: "false", Source: tui.SettingFromGlobal}); uncovered != want {
		t.Errorf("project reset outcome = %+v, want the global %+v", uncovered, want)
	}
	if data, _ := os.ReadFile(projectPath); strings.Contains(string(data), "use-project-skills") {
		t.Errorf("project config =\n%s\nwant the line gone", data)
	}
}

// A project save is refused for a key only the global file may state, and in a session with no
// Project config to write; neither touches a file.
func TestSettingsHostRefusesAProjectSaveItCannotMake(t *testing.T) {
	t.Parallel()
	h, projectPath := layeredSettingsHost(t, "", "")
	global := h
	global.projectRoot = ""

	if _, err := h.SaveTo(tui.SettingTargetProject, "bypass", "true"); err == nil {
		t.Error("SaveTo(project, bypass) = nil; want a refusal for a global-only key")
	}
	if _, err := global.SaveTo(tui.SettingTargetProject, "use-project-skills", "false"); !errors.Is(err, errNoProjectConfig) {
		t.Errorf("SaveTo with no Project config = %v; want %v", err, errNoProjectConfig)
	}
	if _, err := os.Stat(projectPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused save created %s (stat err %v)", projectPath, err)
	}
}

// Which rows are offered the project target is the registry's class, an editable row, and a session
// with a Project config to write: a param key the project sets is editable here now rather than read-only.
func TestSettingsRowsOfferTheProjectTargetByClass(t *testing.T) {
	t.Parallel()
	h, _ := layeredSettingsHost(t, "", "use-project-skills: false\n")

	byPath := rowsByPath(t, h.Rows())
	global := h
	global.projectRoot = ""
	noProject := rowsByPath(t, global.Rows())

	if got := byPath["use-project-skills"]; !got.Editable || !got.ProjectCapable || got.EditPointer != "" ||
		got.Source != tui.SettingFromProject {
		t.Errorf("use-project-skills row = %+v; want an editable, project-capable project row", got)
	}
	if got := byPath["tools.disabled"]; !got.ProjectCapable {
		t.Error("tools.disabled is not offered the project target; a project may add to a tighten-only list")
	}
	if got := byPath["bypass"]; got.ProjectCapable {
		t.Error("bypass is offered the project target; it is global-only")
	}
	if got := noProject["use-project-skills"]; got.ProjectCapable {
		t.Error("a session with no Project config to write offered the project target")
	}
}

// settingsMarkOf is the source mark h's rows give path right now.
func settingsMarkOf(t *testing.T, h settingsHost, path string) tui.SettingSource {
	t.Helper()
	return rowsByPath(t, h.Rows())[path].Source
}

// The source mark follows the files: a global-only key saved from its default row reads `(global)`
// at once, and the reset that takes its line out reads `(default)` again — not the boot resolution's
// answer for the rest of the session.
func TestSettingsHostRowsMarkFollowsAGlobalSaveAndReset(t *testing.T) {
	t.Parallel()
	h, _ := layeredSettingsHost(t, "", "")
	if got := settingsMarkOf(t, h, "bypass"); got != tui.SettingFromDefault {
		t.Fatalf("bypass mark at launch = %q, want %q", got, tui.SettingFromDefault)
	}

	if _, err := h.Write("bypass", "true"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := settingsMarkOf(t, h, "bypass"); got != tui.SettingFromGlobal {
		t.Errorf("bypass mark after the save = %q, want %q — the global file now states it", got, tui.SettingFromGlobal)
	}

	if err := h.Reset("bypass"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if got := settingsMarkOf(t, h, "bypass"); got != tui.SettingFromDefault {
		t.Errorf("bypass mark after the reset = %q, want %q — the line is gone", got, tui.SettingFromDefault)
	}
}

// A save somebody else makes to the file reaches the mark through the watcher's re-read: the key the
// save added reads `(global)` once the re-read has run.
func TestSettingsHostRowsMarkFollowsAnExternalSave(t *testing.T) {
	t.Parallel()
	h, _ := layeredSettingsHost(t, "", "")
	writeSettingsFixture(t, h.configPath, "auto-title: false\n"+startupServerYAMLFor("http://127.0.0.1:1"))

	if _, err := h.edits.changed(); err != nil {
		t.Fatalf("changed: %v", err)
	}

	if got := settingsMarkOf(t, h, "auto-title"); got != tui.SettingFromGlobal {
		t.Errorf("auto-title mark after the external save = %q, want %q", got, tui.SettingFromGlobal)
	}
}

// Editability follows the files the same way: a tighten-only list the project gains entries for in
// a targeted save turns read-only and points at the editor, the row the launch would have built.
func TestSettingsHostRowsEditabilityFollowsAProjectSave(t *testing.T) {
	t.Parallel()
	h, _ := layeredSettingsHost(t, "tools:\n  disabled: [terminal]\n", "")
	if !rowsByPath(t, h.Rows())["tools.disabled"].Editable {
		t.Fatal("tools.disabled is read-only at launch; the project adds nothing to it yet")
	}

	if _, err := h.SaveTo(tui.SettingTargetProject, "tools.disabled", "[web_fetch]"); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}

	got := rowsByPath(t, h.Rows())["tools.disabled"]
	if got.Editable || got.EditPointer != pointerExternalEdit || got.Source != tui.SettingFromProject {
		t.Errorf("tools.disabled after the project save = {editable %v pointer %q source %q}; want "+
			"read-only, pointing at the editor, marked project", got.Editable, got.EditPointer, got.Source)
	}
}

// An environment override from boot still ranks first: a save to the file beneath it leaves the row
// marked with the variable that will win again at the next start.
func TestSettingsHostRowsKeepABootOverrideMarkAfterASave(t *testing.T) {
	t.Parallel()
	h, _ := layeredSettingsHost(t, "", "")
	h.opts.Overrides = map[string]config.Source{"bypass": config.SourceEnv}

	if _, err := h.Write("bypass", "true"); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got := rowsByPath(t, h.Rows())["bypass"]
	if got.Source != tui.SettingFromEnv || got.SourceName != config.EnvBypass {
		t.Errorf("bypass after the save = {source %q name %q}, want {%q %q}", got.Source, got.SourceName,
			tui.SettingFromEnv, config.EnvBypass)
	}
}

// A host composed with no external-edit baseline — the settingsHost literals other tests build —
// marks its rows off the boot resolution's own file layers.
func TestSettingsHostRowsWithNoBaselineMarkFromTheBootLayers(t *testing.T) {
	t.Parallel()
	opts := fabricatedSettings()
	opts.Overrides = nil
	opts.GlobalKeys = map[string]bool{"bypass": true}
	opts.ProjectKeys = map[string]bool{"use-project-skills": true}

	byPath := rowsByPath(t, settingsHost{opts: opts}.Rows())

	if got := byPath["bypass"].Source; got != tui.SettingFromGlobal {
		t.Errorf("bypass mark = %q, want %q", got, tui.SettingFromGlobal)
	}
	if got := byPath["use-project-skills"].Source; got != tui.SettingFromProject {
		t.Errorf("use-project-skills mark = %q, want %q", got, tui.SettingFromProject)
	}
	if got := byPath["auto-title"].Source; got != tui.SettingFromDefault {
		t.Errorf("auto-title mark = %q, want %q", got, tui.SettingFromDefault)
	}
}

// `server:` is a key the re-read never reports, so its value stays the boot one — and so does its
// mark: a file that drops the line leaves the row marked as it launched, agreeing with its value.
func TestSettingsHostRowsKeepTheServerMarkAfterAReload(t *testing.T) {
	t.Parallel()
	h, _ := layeredSettingsHost(t, "", "")
	if got := settingsMarkOf(t, h, settingKeyServer); got != tui.SettingFromGlobal {
		t.Fatalf("server mark at launch = %q, want %q", got, tui.SettingFromGlobal)
	}
	writeSettingsFixture(t, h.configPath, "servers:\n  - name: "+testServerName+"\n    endpoint: http://127.0.0.1:1\n")

	if _, err := h.edits.changed(); err != nil {
		t.Fatalf("changed: %v", err)
	}

	if got := settingsMarkOf(t, h, settingKeyServer); got != tui.SettingFromGlobal {
		t.Errorf("server mark after the reload = %q, want the boot %q", got, tui.SettingFromGlobal)
	}
}

// The confinement pair is the other pair a re-read never reports, so its value stays the boot one
// until /confine moves it — and so does its mark: a file that gains both keys leaves each row marked
// as it launched, agreeing with the value the row still shows.
func TestSettingsHostRowsKeepTheConfinementMarksAfterAReload(t *testing.T) {
	t.Parallel()
	h, _ := layeredSettingsHost(t, "", "")
	before := rowsByPath(t, h.Rows())
	for _, path := range []string{settingKeyConfineToWorkspace, "unconfined-hosts"} {
		if got := before[path].Source; got != tui.SettingFromDefault {
			t.Fatalf("%s mark at launch = %q, want %q", path, got, tui.SettingFromDefault)
		}
	}
	writeSettingsFixture(t, h.configPath, "confine-to-workspace: false\n"+
		"unconfined-hosts:\n  - id: \"devbox-a1b2c3\"\n    acknowledged: \"2026-07-21\"\n"+
		startupServerYAMLFor("http://127.0.0.1:1"))

	if _, err := h.edits.changed(); err != nil {
		t.Fatalf("changed: %v", err)
	}

	after := rowsByPath(t, h.Rows())
	for _, path := range []string{settingKeyConfineToWorkspace, "unconfined-hosts"} {
		if after[path].Value != before[path].Value {
			t.Fatalf("%s value moved on a reload: %q -> %q; the re-read never reports it", path,
				before[path].Value, after[path].Value)
		}
		if got := after[path].Source; got != tui.SettingFromDefault {
			t.Errorf("%s mark after the reload = %q, want the boot %q — the value shown is still the boot one",
				path, got, tui.SettingFromDefault)
		}
	}
}

// The built-in `git fetch` rule (ADR 0115) is listed under Allow rules while `builtin-allow-rules`
// is on — read off the live holder, so a live flip of the key moves it with no restart — as a
// read-only row of source default whose pointer names the key; switched off, the row is gone, a
// session with no other rule shows no Allow rules section, and the key's own row reads false.
func TestSettingsRowsListTheBuiltInAllowRuleWhileTheKeyIsOn(t *testing.T) {
	t.Parallel()
	applier := fakeApplier(t)
	applier.live = newLiveSettings(config.Options{BuiltInAllowRules: true}, config.ProjectOffer{})
	apply := applySettingFor(applier)
	host := func(on bool) settingsHost {
		return settingsHost{opts: config.Options{BuiltInAllowRules: on}, allowRules: applier.live.allowRules}
	}
	const path = "built-in rule `git fetch`"

	rows := host(true).Rows()
	row, ok := rowsByPath(t, rows)[path]
	if !ok {
		t.Fatalf("no %q row with the key on", path)
	}
	want := domain.BuiltInAllowRules()[0]
	if row.Kind != tui.SettingRule || row.RuleState != tui.SettingRuleBuiltIn || row.Value != "built-in" ||
		row.Source != tui.SettingFromDefault || row.Section != allowRulesSection || row.Rule != want {
		t.Errorf("built-in row = %+v, want a built-in rule row of source default carrying %+v", row, want)
	}
	if row.Editable || row.EditPointer != pointerBuiltInRules || row.Desc == "" {
		t.Errorf("built-in row = %+v, want read-only, pointing at the key, described", row)
	}
	if got := rowsByPath(t, rows)["builtin-allow-rules"].Value; got != "true" {
		t.Errorf("builtin-allow-rules row with the key on = %q, want true", got)
	}

	if _, err := apply("builtin-allow-rules", "false"); err != nil {
		t.Fatalf("apply builtin-allow-rules=false: %v", err)
	}
	rows = host(false).Rows()
	if got := len(rows); got != len(settingsRows(config.Options{})) {
		t.Errorf("rows with the key off and no rules = %d, want the registry rows alone — no Allow rules section", got)
	}
	if got := rowsByPath(t, rows)["builtin-allow-rules"].Value; got != "false" {
		t.Errorf("builtin-allow-rules row with the key off = %q, want false", got)
	}

	if _, err := apply("builtin-allow-rules", "true"); err != nil {
		t.Fatalf("apply builtin-allow-rules=true: %v", err)
	}
	if _, ok := rowsByPath(t, host(true).Rows())[path]; !ok {
		t.Errorf("no %q row once the key is switched back on live", path)
	}
}

// The registry rows project the BOOT resolution (settingsHost.opts), so the `allow` row counts the
// boot snapshot's offer beside it, never the live holder's: an in-session adoption moves the
// *Allow rules* section, which lists from the holder, while the row still reads the summary this
// run launched with, as every other row's value does.
func TestSettingsHostRowsCountTheBootOfferAfterAnInSessionAdopt(t *testing.T) {
	t.Parallel()
	srv := scriptedTerminalModel(t)
	w := projectRuleWiring(t, srv.URL, &e2eApprover{}, &e2eSink{})
	writeGlobalRule(t, w)
	writeProjectConfig(t, w.roots.project, "allow:\n  terminal:\n    - ls\n")
	boot, offer, err := config.LoadLayeredOffer(w.configPath(), w.roots.project, os.ReadFile, func(string) {})
	if err != nil {
		t.Fatalf("load the boot resolution: %v", err)
	}
	w.opts, w.offer, w.live = boot, offer, newLiveSettings(boot, offer)
	settings := settingsHost{opts: w.opts, offer: w.bootSnapshot().Offer(), allowRules: w.live.allowRules}
	const bootSummary = "1 rule, 1 built-in, 1 proposed"
	if got := rowsByPath(t, settings.Rows())[settingKeyAllow].Value; got != bootSummary {
		t.Fatalf("allow row at boot = %q, want %q", got, bootSummary)
	}

	host := configHost{w: w}
	proposed, err := host.ProposedRules()
	if err != nil {
		t.Fatalf("ProposedRules: %v", err)
	}
	if err := host.AdoptRules(proposed); err != nil {
		t.Fatalf("AdoptRules: %v", err)
	}

	rows := settings.Rows()
	if got := rowsByPath(t, rows)[settingKeyAllow].Value; got != bootSummary {
		t.Errorf("allow row after the adoption = %q, want the boot %q", got, bootSummary)
	}
	if got := ruleRows(rows)["terminal: ls"]; got != "adopted project" {
		t.Errorf("the section lists terminal: ls as %q, want adopted project — it lists from the holder", got)
	}
}
