package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/mcp"
	"github.com/airiclenz/apogee/internal/profiles"
	"github.com/airiclenz/apogee/internal/projectroot"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/tui"
)

// The same key, live: committing `tools.disabled` in the settings pane rebuilds the set and hands it
// to the engine through the one door a set-level change goes through (SwapTools, ADR 0037 binding
// F), so the NEXT request's tool list is built without the disabled tool. The row's note says that
// boundary, and a name that is no tool is reported on the row rather than refused.
func TestApplySettingToolsDisabledSwapsTheSet(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	var built []string
	spy := &applySettingSpy{}
	live := newLiveTools(tools.NewDefaultRegistry(workspace), toolSetSpec{},
		func(spec toolSetSpec) *apogee.ToolRegistry {
			built = append(built, strings.Join(spec.disabled, ","))
			return tools.NewDefaultRegistryWithHost(workspace,
				tools.HostTools{WebSearchEndpoint: spec.endpoint, Disabled: spec.disabled})
		})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = live
	apply := applySettingFor(applier)

	note, err := apply("tools.disabled", "[view_diff, python_exec]")
	if err != nil {
		t.Fatalf("apply tools.disabled: %v", err)
	}
	if note != toolRosterNote {
		t.Errorf("note = %q, want %q", note, toolRosterNote)
	}
	if want := []string{"view_diff,python_exec"}; !slices.Equal(built, want) {
		t.Fatalf("rebuilds = %v, want %v", built, want)
	}
	if len(spy.swaps) != 1 {
		t.Fatalf("SwapTools calls = %d, want 1: which tools exist is a set-level change", len(spy.swaps))
	}
	if _, ok := spy.swaps[0].Lookup("view_diff"); ok {
		t.Error("the swapped-in registry still holds a disabled tool")
	}
	if _, ok := spy.swaps[0].Lookup("grep"); !ok {
		t.Error("the swapped-in registry lost a tool nobody disabled")
	}

	// A later edit is built from the roster it names, not from the one before it — and the search
	// endpoint the session is on rides along, rather than reverting to the startup value.
	if _, err := apply("tools.disabled", "grep"); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if want := []string{"view_diff,python_exec", "grep"}; !slices.Equal(built, want) {
		t.Errorf("rebuilds = %v, want %v", built, want)
	}

	// A name that is no tool disables nothing and says so on the row, over a value already written.
	note, err = apply("tools.disabled", "grepp")
	if err != nil {
		t.Fatalf("an unrecognised name must not fail the apply: %v", err)
	}
	if !strings.Contains(note, "grepp") {
		t.Errorf("note = %q, want it to name the entry that is no tool", note)
	}
}

// The `url-safety:` host lists take the same door, for a related reason: the guard is built WITH the
// set — registryWithMCP hands one URLGuard to every network tool and no tool exposes a setter for it
// — so which hosts are reachable is part of the set's identity rather than a value on a tool.
// Committing either list rebuilds the set, hands it to the engine (SwapTools, ADR 0037 binding F) and
// reports the roster's boundary: the next request runs against the guard the new set carries.
func TestApplySettingURLSafetyHostsSwapTheSet(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	var guards []security.URLGuard
	spy := &applySettingSpy{}
	live := newLiveTools(tools.NewDefaultRegistry(workspace), toolSetSpec{},
		func(spec toolSetSpec) *apogee.ToolRegistry {
			// Built through the guard's own constructor, exactly as the composition root builds it:
			// the entries the row carries are normalised THERE, so a test that hand-built a
			// URLGuard literal would pass over a list the running session never matches with.
			guard := security.NewURLGuard(spec.allowHosts, spec.denyHosts)
			guards = append(guards, guard)
			return tools.NewDefaultRegistryWithHost(workspace, tools.HostTools{URLGuard: guard})
		})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = live
	apply := applySettingFor(applier)

	note, err := apply("url-safety.deny-hosts", "[metadata.internal, EVIL.example.com]")
	if err != nil {
		t.Fatalf("apply url-safety.deny-hosts: %v", err)
	}
	if note != toolRosterNote {
		t.Errorf("note = %q, want %q", note, toolRosterNote)
	}
	if len(spy.swaps) != 1 {
		t.Fatalf("SwapTools calls = %d, want 1: the guard is part of the set, not a field on a tool", len(spy.swaps))
	}
	if len(guards) != 1 {
		t.Fatalf("rebuilds = %d, want 1", len(guards))
	}
	if want := []string{"metadata.internal", "evil.example.com"}; !slices.Equal(guards[0].DenyHosts, want) {
		t.Fatalf("deny hosts = %v, want %v", guards[0].DenyHosts, want)
	}

	// The other list moves without reverting the one already committed: a rebuild carries the
	// configuration the session is ON, not the one it launched with.
	if _, err := apply("url-safety.allow-hosts", "[docs.example.com]"); err != nil {
		t.Fatalf("apply url-safety.allow-hosts: %v", err)
	}
	moved := guards[len(guards)-1]
	if want := []string{"docs.example.com"}; !slices.Equal(moved.AllowHosts, want) {
		t.Errorf("allow hosts = %v, want %v", moved.AllowHosts, want)
	}
	if want := []string{"metadata.internal", "evil.example.com"}; !slices.Equal(moved.DenyHosts, want) {
		t.Errorf("deny hosts = %v, want %v: an allow-list edit must not re-open a denied host", moved.DenyHosts, want)
	}

	// An EMPTY value is the pane saying the file no longer SETS the key, and it resolves the built-in
	// default a fresh start resolves: the empty list, which tightens nothing. The guard's own SSRF
	// floor is not reachable from configuration, so clearing a list never unfences it.
	if _, err := apply("url-safety.deny-hosts", ""); err != nil {
		t.Fatalf("apply url-safety.deny-hosts on an empty value: %v", err)
	}
	cleared := guards[len(guards)-1]
	if len(cleared.DenyHosts) != 0 {
		t.Errorf("deny hosts = %v, want none: an emptied key resolves the built-in default", cleared.DenyHosts)
	}
	if want := []string{"docs.example.com"}; !slices.Equal(cleared.AllowHosts, want) {
		t.Errorf("allow hosts = %v, want %v: clearing one list must not clear the other", cleared.AllowHosts, want)
	}
}

// ----------------------------------------------------------------------------
// The live-apply dispatcher (ADR 0037)
// ----------------------------------------------------------------------------

// Every key the dispatcher knows lands on ITS seam and no other, carrying the value the file spells.
// The context-files keys are the ones that answer with a boundary note, because their names are folded
// into the standing prompt only at a session boundary (ADR 0037 decision 3) — every other key is in
// force the moment it returns, which is what an empty note means.
func TestApplySettingDrivesTheRightEngineSeam(t *testing.T) {
	t.Parallel()
	names := []string{"AGENTS.md", "CLAUDE.md"}
	tests := []struct {
		name     string
		key      string
		value    string
		wantNote string
		check    func(t *testing.T, spy *applySettingSpy)
	}{
		{
			name: "mode", key: "mode", value: "allow-edits",
			check: func(t *testing.T, spy *applySettingSpy) {
				t.Helper()
				if want := []apogee.Mode{domain.ModeAllowEdits}; !slices.Equal(spy.modes, want) {
					t.Errorf("SetMode = %v, want %v", spy.modes, want)
				}
			},
		},
		{
			// One generation, not a bare switch: `bypass:` is a field of the value the one swap door
			// takes (ADR 0076 A8), so what the row drives is SetReactions carrying it.
			name: "bypass", key: "bypass", value: "true",
			check: func(t *testing.T, spy *applySettingSpy) {
				t.Helper()
				if len(spy.generations) != 1 || !spy.generations[0].Bypass {
					t.Errorf("SetReactions = %+v, want one generation with Bypass on", spy.generations)
				}
			},
		},
		{
			name: "auto-compact", key: "auto-compact", value: "false",
			check: func(t *testing.T, spy *applySettingSpy) {
				t.Helper()
				if want := []bool{false}; !slices.Equal(spy.compaction, want) {
					t.Errorf("SetCompactionEnabled = %v, want %v", spy.compaction, want)
				}
			},
		},
		{
			name: "prune-tool-results", key: "prune-tool-results", value: "false",
			check: func(t *testing.T, spy *applySettingSpy) {
				t.Helper()
				if want := []bool{false}; !slices.Equal(spy.prune, want) {
					t.Errorf("SetPruneToolResults = %v, want %v", spy.prune, want)
				}
			},
		},
		{
			name: "context-files.enable on carries this run's names", key: "context-files.enable", value: "true",
			wantNote: contextFileNote,
			check: func(t *testing.T, spy *applySettingSpy) {
				t.Helper()
				if len(spy.contextFiles) != 1 || !spy.contextFiles[0].enable ||
					!slices.Equal(spy.contextFiles[0].names, names) {
					t.Errorf("SetContextFiles = %+v, want one call with %v", spy.contextFiles, names)
				}
			},
		},
		{
			name: "context-files.enable off", key: "context-files.enable", value: "false",
			wantNote: contextFileNote,
			check: func(t *testing.T, spy *applySettingSpy) {
				t.Helper()
				if len(spy.contextFiles) != 1 || spy.contextFiles[0].enable {
					t.Errorf("SetContextFiles = %+v, want one call with the switch off", spy.contextFiles)
				}
			},
		},
		{
			// The names arrive as the FILE spells them — the one-line flow sequence the writer just
			// rendered — and reach the seam parsed back into the list a reader takes out of it, with
			// the switch the session is running carried along beside them.
			name: "context-files.names", key: "context-files.names", value: "[NOTES.md, docs/HOWTO.md]",
			wantNote: contextFileNote,
			check: func(t *testing.T, spy *applySettingSpy) {
				t.Helper()
				want := []string{"NOTES.md", "docs/HOWTO.md"}
				if len(spy.contextFiles) != 1 || !spy.contextFiles[0].enable ||
					!slices.Equal(spy.contextFiles[0].names, want) {
					t.Errorf("SetContextFiles = %+v, want one call with %v and the switch on",
						spy.contextFiles, want)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			spy := &applySettingSpy{}
			live := newLiveSettings(config.Options{ContextFiles: names}, config.ProjectOffer{})
			applier := fakeApplier(t)
			applier.engine = spy
			applier.live = live
			note, err := applySettingFor(applier)(tt.key, tt.value)
			if err != nil {
				t.Fatalf("apply %s=%s: %v", tt.key, tt.value, err)
			}
			if note != tt.wantNote {
				t.Errorf("note = %q, want %q", note, tt.wantNote)
			}
			tt.check(t, spy)
		})
	}
}

// The `context-files:` block is TWO keys and one engine call, so each key's apply has to carry the
// other's current half — which is why they share the live holder rather than a captured startup value.
// The case that proves it is the one the startup snapshot could not answer: a block that launched OFF
// resolves to no names at all, so the switch alone has nothing to install until the names row has been
// given some, and then it installs exactly those.
func TestApplySettingCarriesTheOtherHalfOfTheContextFilesBlock(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	live := newLiveSettings(config.Options{}, config.ProjectOffer{}) // a session that launched with the block off
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	apply := applySettingFor(applier)

	if _, err := apply("context-files.enable", "true"); err != nil {
		t.Fatalf("apply the switch: %v", err)
	}
	if len(spy.contextFiles) != 1 || len(spy.contextFiles[0].names) != 0 {
		t.Fatalf("SetContextFiles = %+v, want the switch on with no names to install yet", spy.contextFiles)
	}

	if _, err := apply("context-files.names", "[NOTES.md]"); err != nil {
		t.Fatalf("apply the names: %v", err)
	}
	want := []string{"NOTES.md"}
	if len(spy.contextFiles) != 2 || !spy.contextFiles[1].enable ||
		!slices.Equal(spy.contextFiles[1].names, want) {
		t.Fatalf("SetContextFiles = %+v, want %v under the switch this session turned on",
			spy.contextFiles, want)
	}

	// And back the other way: the switch now installs the names the names row gave it, not the empty
	// list this run launched with.
	if _, err := apply("context-files.enable", "false"); err != nil {
		t.Fatalf("apply the switch off: %v", err)
	}
	if _, err := apply("context-files.enable", "true"); err != nil {
		t.Fatalf("apply the switch on again: %v", err)
	}
	if n := len(spy.contextFiles); n != 4 || !slices.Equal(spy.contextFiles[3].names, want) {
		t.Errorf("SetContextFiles = %+v, want the last call to re-install %v", spy.contextFiles, want)
	}
}

// The seven Floor-guard keys are ONE engine seam and seven rows, so every apply has to carry the six
// gates its own row does not name — and, since that seam takes a whole Generation (ADR 0076 A8), the
// `bypass:` switch and the observe list beside them. That is the shape of problem the context-files
// pair has, and the reason both families need the holder as well as the engine. The failure this
// pins is the one a row that composed a fresh Generation from its own key alone would ship: a second
// flip that silently puts the first guard back — and, now, an armed Reaction list that vanishes
// because a guard moved.
//
// It also pins the NEGATION. The keys are positive in the file and the pane (`read-cache: false`
// means the guard is gone) and negative at the engine (`DisableReadCache: true`), and one seam
// turns one into the other.
func TestFloorRowAppliesOneGeneration(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	// A session running the whole floor, which is what every start resolves to: the seven keys
	// default to true and nothing in this fixture opts out. The other two halves of the generation
	// are set to something a lost field would show as: a bypassed session firing one Reaction.
	boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
	live := newLiveSettings(config.Options{
		ToolUseEnforcer:       true,
		EmptyResponseRecovery: true,
		ToolCallRepair:        true,
		ToolCallSalvage:       true,
		ToolLoopBreaker:       true,
		ToolResultCap:         true,
		ReadCache:             true,
		Bypass:                true,
		Reactions:             boot,
	}, config.ProjectOffer{})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	apply := applySettingFor(applier)

	// Every toggle drives the ONE swap door, and each generation carries the two halves this row
	// never named: the switch the session is on, and the list it is firing.
	assertCarriesTheRest := func(t *testing.T, gen apogee.Generation) {
		t.Helper()
		if !gen.Bypass {
			t.Error("the generation a Floor row applied carries Bypass off; want the switch the session is on")
		}
		if len(gen.Observe) != 1 || gen.Observe[0].ID != "boot" {
			t.Errorf("the generation a Floor row applied carries Observe %+v, want the list the session is firing",
				gen.Observe)
		}
	}

	if _, err := apply("read-cache", "false"); err != nil {
		t.Fatalf("apply read-cache=false: %v", err)
	}
	want := apogee.FloorConfig{DisableReadCache: true}
	if len(spy.generations) != 1 || spy.generations[0].Floor != want {
		t.Fatalf("SetReactions = %+v, want one call carrying %+v — the other six guards stand",
			spy.generations, want)
	}
	assertCarriesTheRest(t, spy.generations[0])

	// A second row moves, and the first row's opt-out is still gone: the gates are read back off the
	// holder rather than composed from the key in hand.
	if _, err := apply("tool-loop-breaker", "false"); err != nil {
		t.Fatalf("apply tool-loop-breaker=false: %v", err)
	}
	want = apogee.FloorConfig{DisableReadCache: true, DisableToolLoopBreaker: true}
	if len(spy.generations) != 2 || spy.generations[1].Floor != want {
		t.Fatalf("SetReactions = %+v, want the second call to carry %+v", spy.generations, want)
	}
	assertCarriesTheRest(t, spy.generations[1])

	// And back on again, which is the same claim in the other direction.
	if _, err := apply("read-cache", "true"); err != nil {
		t.Fatalf("apply read-cache=true: %v", err)
	}
	want = apogee.FloorConfig{DisableToolLoopBreaker: true}
	if len(spy.generations) != 3 || spy.generations[2].Floor != want {
		t.Fatalf("SetReactions = %+v, want the third call to carry %+v", spy.generations, want)
	}
	assertCarriesTheRest(t, spy.generations[2])

	// The projection a Firing composes from says the same thing in the file's positive spelling, so
	// an unattended run raised from this session runs the floor the human left it on.
	got := live.options()
	if got.ReadCache != true || got.ToolLoopBreaker != false || got.ToolResultCap != true {
		t.Errorf("options() floor keys = read-cache:%v tool-loop-breaker:%v tool-result-cap:%v; "+
			"want true/false/true", got.ReadCache, got.ToolLoopBreaker, got.ToolResultCap)
	}
	if floor := floorFromOptions(got); floor != want {
		t.Errorf("floorFromOptions(options()) = %+v, want the %+v the engine holds", floor, want)
	}
}

// The `bypass` row is the Floor rows' other half: one field of the same generation, so its apply has
// to carry the seven gates and the observe list it never names. A row that pushed a bare switch
// would put every guard back and disarm every Reaction the session had.
func TestBypassRowAppliesOneGeneration(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
	// A session that has already opted one guard out, so a generation composed from the switch alone
	// would show as that guard coming back.
	live := newLiveSettings(config.Options{
		ToolUseEnforcer:       true,
		EmptyResponseRecovery: true,
		ToolCallRepair:        true,
		ToolCallSalvage:       true,
		ToolLoopBreaker:       true,
		ToolResultCap:         true,
		ReadCache:             false,
		Reactions:             boot,
	}, config.ProjectOffer{})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	apply := applySettingFor(applier)

	if _, err := apply("bypass", "true"); err != nil {
		t.Fatalf("apply bypass=true: %v", err)
	}
	if len(spy.generations) != 1 {
		t.Fatalf("SetReactions = %+v, want exactly one generation", spy.generations)
	}
	gen := spy.generations[0]
	if !gen.Bypass {
		t.Error("the generation carries Bypass off; want the switch the row just moved")
	}
	if want := (apogee.FloorConfig{DisableReadCache: true}); gen.Floor != want {
		t.Errorf("Floor = %+v, want %+v — the guard the session had already opted out of", gen.Floor, want)
	}
	if len(gen.Observe) != 1 || gen.Observe[0].ID != "boot" {
		t.Errorf("Observe = %+v, want the list the session is firing", gen.Observe)
	}

	// And the projection a Firing composes from says the same, in the file's own spelling.
	if got := live.options(); !got.Bypass || got.ReadCache {
		t.Errorf("options() = bypass:%v read-cache:%v, want true/false", got.Bypass, got.ReadCache)
	}
}

// The Generation is DERIVED from the overlay, never held beside it: what generation() reports after
// two rows have moved is byte-for-byte the value the last apply pushed through the engine seam, and
// the two lanes of the `reactions:` key ride along in it. A mirror kept beside the overlay is the one
// place these two could have come to disagree; with the value derived there is nothing to disagree.
func TestLiveSettingsGenerationIsDerivedFromTheOverlay(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	armed := []domain.Reaction{observeReaction("notify"), gateReaction("read-cache")}
	live := newLiveSettings(config.Options{
		ToolUseEnforcer:       true,
		EmptyResponseRecovery: true,
		ToolCallRepair:        true,
		ToolCallSalvage:       true,
		ToolLoopBreaker:       true,
		ToolResultCap:         true,
		ReadCache:             true,
		Reactions:             armed,
	}, config.ProjectOffer{})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	apply := applySettingFor(applier)

	if _, err := apply("bypass", "true"); err != nil {
		t.Fatalf("apply bypass=true: %v", err)
	}
	if _, err := apply("read-cache", "false"); err != nil {
		t.Fatalf("apply read-cache=false: %v", err)
	}

	if len(spy.generations) != 2 {
		t.Fatalf("SetReactions = %+v, want one generation per apply", spy.generations)
	}
	got, pushed := live.generation(), spy.generations[1]
	if !reflect.DeepEqual(got, pushed) {
		t.Errorf("generation() = %+v, want the %+v the engine received", got, pushed)
	}
	want := apogee.Generation{
		Floor:   apogee.FloorConfig{DisableReadCache: true},
		Bypass:  true,
		Observe: armed[:1],
		Sync:    armed[1:],
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("generation() = %+v, want %+v — both moves and both lanes, derived from the overlay", got, want)
	}
	// And the answer is the holder's own: a caller that edits the lanes it was handed edits nothing
	// this session is running.
	got.Observe[0].ID = "edited"
	if again := live.generation(); again.Observe[0].ID != "notify" {
		t.Errorf("generation().Observe[0].ID = %q after editing a handed-out copy; want %q", again.Observe[0].ID, "notify")
	}
}

// The `context-fill-notice` row is the third writer of the same generation (ADR 0077): one field of
// the value the single seam takes, so its apply has to carry the seven gates, the `bypass:` switch
// and both lanes it never names — and, being no Floor guard, it must move WITHOUT the negation the
// seven Floor keys take. A row that pushed a bare switch would put every guard back, throw the
// floor switch and disarm every Reaction the session had.
func TestContextFillNoticeRowAppliesOneGeneration(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
	// A session that has already opted one guard out, thrown the floor switch and armed one
	// Reaction, so a generation composed from the notice alone would show as all three coming back.
	live := newLiveSettings(config.Options{
		ToolUseEnforcer:       true,
		EmptyResponseRecovery: true,
		ToolCallRepair:        true,
		ToolCallSalvage:       true,
		ToolLoopBreaker:       true,
		ToolResultCap:         true,
		ReadCache:             false,
		Bypass:                true,
		Reactions:             boot,
	}, config.ProjectOffer{})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	apply := applySettingFor(applier)

	if _, err := apply("context-fill-notice", "true"); err != nil {
		t.Fatalf("apply context-fill-notice=true: %v", err)
	}
	if len(spy.generations) != 1 {
		t.Fatalf("SetReactions = %+v, want exactly one generation", spy.generations)
	}
	gen := spy.generations[0]
	if !gen.ContextFillNotice {
		t.Error("the generation carries ContextFillNotice off; want the switch the row just moved")
	}
	if want := (apogee.FloorConfig{DisableReadCache: true}); gen.Floor != want {
		t.Errorf("Floor = %+v, want %+v — the guard the session had already opted out of", gen.Floor, want)
	}
	if !gen.Bypass {
		t.Error("Bypass = false; the notice row moves no floor switch")
	}
	if len(gen.Observe) != 1 || gen.Observe[0].ID != "boot" {
		t.Errorf("Observe = %+v, want the list the session is firing", gen.Observe)
	}

	// And back off: the second swap carries the switch off with the same three fields untouched.
	if _, err := apply("context-fill-notice", "false"); err != nil {
		t.Fatalf("apply context-fill-notice=false: %v", err)
	}
	if len(spy.generations) != 2 || spy.generations[1].ContextFillNotice {
		t.Errorf("SetReactions after the second apply = %+v, want a second generation with the switch off",
			spy.generations)
	}

	// The projection a Firing composes from says the same, in the file's own spelling: the switch
	// where the row left it, the guard and the floor where the session had them.
	if got := live.options(); got.ContextFillNotice || !got.Bypass || got.ReadCache {
		t.Errorf("options() = context-fill-notice:%v bypass:%v read-cache:%v, want false/true/false",
			got.ContextFillNotice, got.Bypass, got.ReadCache)
	}
}

// TestBuiltInAllowRulesRowReinstallsTheSet: a live `builtin-allow-rules` edit pushes the whole
// effective Allow-rule set at the engine — the user's rules kept, the built-in rules (ADR 0115)
// joining or leaving — and the holder a Firing composes from says the same.
func TestBuiltInAllowRulesRowReinstallsTheSet(t *testing.T) {
	t.Parallel()
	userRule := config.AllowRule{Kind: config.AllowTerminal, Text: "go test", Layer: config.SourceGlobal}
	spy := &applySettingSpy{}
	live := newLiveSettings(config.Options{
		AllowRules:        config.AllowRules{Rules: []config.AllowRule{userRule}},
		BuiltInAllowRules: true,
	}, config.ProjectOffer{})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	apply := applySettingFor(applier)
	userOnly := engineAllowRules([]config.AllowRule{userRule})
	withBuiltIn := append(engineAllowRules([]config.AllowRule{userRule}), domain.BuiltInAllowRules()...)

	if _, err := apply("builtin-allow-rules", "false"); err != nil {
		t.Fatalf("apply builtin-allow-rules=false: %v", err)
	}
	if _, err := apply("builtin-allow-rules", "true"); err != nil {
		t.Fatalf("apply builtin-allow-rules=true: %v", err)
	}

	if len(spy.allowRules) != 2 {
		t.Fatalf("SetAllowRules = %+v, want one set per apply", spy.allowRules)
	}
	if !slices.Equal(spy.allowRules[0], userOnly) {
		t.Errorf("switched off, the engine got %+v; want the user's rules alone %+v", spy.allowRules[0], userOnly)
	}
	if !slices.Equal(spy.allowRules[1], withBuiltIn) {
		t.Errorf("switched on, the engine got %+v; want %+v", spy.allowRules[1], withBuiltIn)
	}
	if got := allowRulesFromOptions(live.options()); !slices.Equal(got, withBuiltIn) {
		t.Errorf("the holder installs %+v; want the set the engine got %+v", got, withBuiltIn)
	}
}

// shipOffSettingKeys names the five ship-off keys' Options and Generation fields for the tests
// that carry them from the file and the settings rows to the engine seam.
var shipOffSettingKeys = []struct {
	key    string
	setOpt func(*config.Options, bool)
	getOpt func(config.Options) bool
	setGen func(*apogee.Generation, bool)
	getGen func(apogee.Generation) bool
	getCfg func(apogee.Config) bool
}{
	{
		key:    "stable-system-message",
		setOpt: func(o *config.Options, on bool) { o.StableSystemMessage = stableSystemMode(on) },
		getOpt: func(o config.Options) bool { return o.StableSystemMessage == domain.StableSystemOn },
		setGen: func(g *apogee.Generation, on bool) { g.StableSystemMessage = stableSystemMode(on) },
		getGen: func(g apogee.Generation) bool { return g.StableSystemMessage == domain.StableSystemOn },
		getCfg: func(c apogee.Config) bool { return c.StableSystemMessage == domain.StableSystemOn },
	},
	{
		key:    "git-tools-need-repo",
		setOpt: func(o *config.Options, on bool) { o.GitToolsNeedRepo = on },
		getOpt: func(o config.Options) bool { return o.GitToolsNeedRepo },
		setGen: func(g *apogee.Generation, on bool) { g.GitToolsNeedRepo = on },
		getGen: func(g apogee.Generation) bool { return g.GitToolsNeedRepo },
		getCfg: func(c apogee.Config) bool { return c.GitToolsNeedRepo },
	},
	{
		key:    "empty-retry-ladder",
		setOpt: func(o *config.Options, on bool) { o.EmptyRetryLadder = on },
		getOpt: func(o config.Options) bool { return o.EmptyRetryLadder },
		setGen: func(g *apogee.Generation, on bool) { g.EmptyRetryLadder = on },
		getGen: func(g apogee.Generation) bool { return g.EmptyRetryLadder },
		getCfg: func(c apogee.Config) bool { return c.EmptyRetryLadder },
	},
	{
		key:    "first-write-nudge",
		setOpt: func(o *config.Options, on bool) { o.FirstWriteNudge = on },
		getOpt: func(o config.Options) bool { return o.FirstWriteNudge },
		setGen: func(g *apogee.Generation, on bool) { g.FirstWriteNudge = on },
		getGen: func(g apogee.Generation) bool { return g.FirstWriteNudge },
		getCfg: func(c apogee.Config) bool { return c.FirstWriteNudge },
	},
	{
		key:    "reasoning-off-after-stall",
		setOpt: func(o *config.Options, on bool) { o.ReasoningOffAfterStall = on },
		getOpt: func(o config.Options) bool { return o.ReasoningOffAfterStall },
		setGen: func(g *apogee.Generation, on bool) { g.ReasoningOffAfterStall = on },
		getGen: func(g apogee.Generation) bool { return g.ReasoningOffAfterStall },
		getCfg: func(c apogee.Config) bool { return c.ReasoningOffAfterStall },
	},
}

// stableSystemMode is the explicit `stable-system-message` mode a switch reads as.
func stableSystemMode(on bool) domain.StableSystemMode {
	if on {
		return domain.StableSystemOn
	}
	return domain.StableSystemOff
}

// Each ship-off key's row is one more writer of the same generation, on the context-fill notice
// row's terms: its apply carries the Floor gates, the `bypass:` switch and the lanes it never names,
// moves its own key positively, and leaves the other ship-off keys where they were.
func TestShipOffKeyRowAppliesOneGeneration(t *testing.T) {
	t.Parallel()
	for _, k := range shipOffSettingKeys {
		t.Run(k.key, func(t *testing.T) {
			t.Parallel()
			spy := &applySettingSpy{}
			boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
			live := newLiveSettings(config.Options{
				ToolUseEnforcer:       true,
				EmptyResponseRecovery: true,
				ToolCallRepair:        true,
				ToolCallSalvage:       true,
				ToolLoopBreaker:       true,
				ToolResultCap:         true,
				ReadCache:             false,
				Bypass:                true,
				ContextFillNotice:     true,
				Reactions:             boot,
			}, config.ProjectOffer{})
			applier := fakeApplier(t)
			applier.engine = spy
			applier.live = live
			apply := applySettingFor(applier)

			if _, err := apply(k.key, "true"); err != nil {
				t.Fatalf("apply %s=true: %v", k.key, err)
			}
			if len(spy.generations) != 1 {
				t.Fatalf("SetReactions = %+v, want exactly one generation", spy.generations)
			}
			gen := spy.generations[0]
			if !k.getGen(gen) {
				t.Errorf("the generation carries %s off; want the key the row just moved", k.key)
			}
			for _, other := range shipOffSettingKeys {
				if other.key != k.key && other.getGen(gen) {
					t.Errorf("the generation carries %s on; the %s row moves no other key", other.key, k.key)
				}
			}
			if want := (apogee.FloorConfig{DisableReadCache: true}); gen.Floor != want {
				t.Errorf("Floor = %+v, want %+v — the guard the session had already opted out of", gen.Floor, want)
			}
			if !gen.Bypass || !gen.ContextFillNotice {
				t.Errorf("Bypass = %v, ContextFillNotice = %v; the row moves neither", gen.Bypass, gen.ContextFillNotice)
			}
			if len(gen.Observe) != 1 || gen.Observe[0].ID != "boot" {
				t.Errorf("Observe = %+v, want the list the session is firing", gen.Observe)
			}

			if _, err := apply(k.key, "false"); err != nil {
				t.Fatalf("apply %s=false: %v", k.key, err)
			}
			if len(spy.generations) != 2 || k.getGen(spy.generations[1]) {
				t.Errorf("SetReactions after the second apply = %+v, want a second generation with %s off",
					spy.generations, k.key)
			}
			if got := live.options(); k.getOpt(got) || !got.Bypass || got.ReadCache {
				t.Errorf("options() = %s:%v bypass:%v read-cache:%v, want false/true/false",
					k.key, k.getOpt(got), got.Bypass, got.ReadCache)
			}
		})
	}
}

// The `stable-system-message` row hands the engine `auto` as `auto`: which server it is on for is the
// engine's to judge, request by request, so the row must not settle it.
func TestStableSystemMessageRowAppliesAuto(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = newLiveSettings(config.Options{StableSystemMessage: domain.StableSystemOff}, config.ProjectOffer{})

	if _, err := applySettingFor(applier)("stable-system-message", "auto"); err != nil {
		t.Fatalf("apply stable-system-message=auto: %v", err)
	}
	if len(spy.generations) != 1 || spy.generations[0].StableSystemMessage != domain.StableSystemAuto {
		t.Errorf("SetReactions = %+v, want one generation carrying auto", spy.generations)
	}
}

// The step-budget notice has no row: it is structural for every delegate (ADR 0077, 2026-09-19
// addendum), so the settings table carries no arm for its retired key and the pane cannot offer it.
func TestStepBudgetNoticeHasNoSettingsRow(t *testing.T) {
	t.Parallel()
	if _, ok := settingsEntryFor("step-budget-notice"); ok {
		t.Error("the settings table has a `step-budget-notice` arm; the switch is retired")
	}
}

// The seven Floor-guard keys are ONE table, internal/domain's (domain.FloorGuards), and every place
// that knows them by name is derived from it: the engine joins its guard table's gates on its ids,
// config refuses them as an entry's `id:` (config.FloorGuardKeys), and this package loops its
// settings rows, the key→row map behind setFloorGuard and the negation seam out of it. What none of
// them derives is the config REGISTRY — the rows that give each key its Options field — so this
// test holds the table to registry-row coverage: every id is an editable bool registry row, the
// rows applying through applyFloorGuard are exactly the ids, and the engine's key set
// (apogee.FloorGuardKeys) and config's are the table's. Set rather than list: the engine keeps
// salvage first, the table keeps the registry's order, and neither order is the other's business.
func TestFloorGuardTableMatchesTheConfigKeys(t *testing.T) {
	t.Parallel()
	sorted := func(keys []string) []string {
		out := slices.Clone(keys)
		slices.Sort(out)
		return out
	}
	ids := make([]string, 0, 7)
	for _, g := range domain.FloorGuards() {
		ids = append(ids, g.ID)
	}
	ids = sorted(ids)
	if len(ids) != 7 {
		t.Fatalf("domain.FloorGuards() ids = %v, want the seven Floor guards", ids)
	}
	for _, id := range ids {
		row, ok := config.LookupKey(id)
		if !ok {
			t.Errorf("Floor guard %q has no config registry row", id)
			continue
		}
		if row.Kind != config.KindBool || !row.Editable {
			t.Errorf("Floor guard %q's registry row is kind %v, editable %v; want an editable bool", id, row.Kind, row.Editable)
		}
	}
	if engine := sorted(apogee.FloorGuardKeys()); !slices.Equal(engine, ids) {
		t.Errorf("apogee.FloorGuardKeys() = %v, want the table's %v", engine, ids)
	}
	if file := sorted(config.FloorGuardKeys()); !slices.Equal(file, ids) {
		t.Errorf("config.FloorGuardKeys() = %v, want the table's %v", file, ids)
	}
	if fields := sorted(slices.Collect(maps.Keys(floorGuardFields))); !slices.Equal(fields, ids) {
		t.Errorf("floorGuardFields keys = %v, want the table's %v", fields, ids)
	}

	// The rows that apply through applyFloorGuard are exactly the table's keys: one row per guard,
	// and no row applying a key the table does not hold.
	floorApply := reflect.ValueOf(applyFloorGuard).Pointer()
	var rows []string
	for _, entry := range settingsTable {
		if reflect.ValueOf(entry.apply).Pointer() == floorApply {
			rows = append(rows, entry.key)
		}
	}
	if rows = sorted(rows); !slices.Equal(rows, ids) {
		t.Errorf("settingsTable rows applying through applyFloorGuard = %v, want the table's %v", rows, ids)
	}

	// And each key moves its own field and no other's: setting one key on over an all-off Options
	// leaves exactly one Disable… gate off at the engine, and the seven keys leave seven different
	// ones — the map is a bijection onto the seven bools.
	gateType := reflect.TypeFor[apogee.FloorConfig]()
	moved := make([]string, 0, len(ids))
	for _, key := range ids {
		var positive config.Options
		if err := floorGuardFields[key].Set("true", &positive); err != nil {
			t.Fatalf("%s row Set(true): %v", key, err)
		}
		gates := reflect.ValueOf(floorFromOptions(positive))
		for i := 0; i < gateType.NumField(); i++ {
			if !gates.Field(i).Bool() {
				moved = append(moved, gateType.Field(i).Name)
			}
		}
	}
	slices.Sort(moved)
	if distinct := slices.Compact(slices.Clone(moved)); len(moved) != 7 || len(distinct) != 7 {
		t.Errorf("the seven keys moved the gates %v, want each Disable… gate exactly once", moved)
	}
}

// What the dispatcher will not apply, it REFUSES by name — the write has already landed, so a silent
// success would leave the file and the session disagreeing with nothing said about it. A key this
// build cannot apply and a value its seam cannot take are the same kind of answer.
func TestApplySettingRefusesWhatItCannotApply(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, key, value, wantIn string
	}{
		// `server` is the one key with no dispatcher home and never will have one: its live apply is
		// the picker's own switch (ADR 0037 decision 4), so a value arriving here is a value nothing
		// can do anything with. Every other editable key either has a seam or, like `editor`, is
		// already in force from the write itself (TestApplySettingAcceptsTheEditorKey).
		{name: "a key with no live seam", key: settingKeyServer, value: "second", wantIn: "server"},
		{name: "a key that is not a setting", key: "nonsense", value: "1", wantIn: "nonsense"},
		{name: "a bool that is not one", key: "bypass", value: "yes please", wantIn: "bypass is true or false"},
		{name: "a mode outside the ladder", key: "mode", value: "yolo", wantIn: "invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			spy := &applySettingSpy{}
			applier := fakeApplier(t)
			applier.engine = spy
			note, err := applySettingFor(applier)(tt.key, tt.value)
			if err == nil {
				t.Fatalf("apply %s=%s: want a refusal naming the key, got note %q", tt.key, tt.value, note)
			}
			if !strings.Contains(err.Error(), tt.wantIn) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantIn)
			}
			if spy.drove() != 0 {
				t.Errorf("a refused apply still drove the engine: %+v", spy)
			}
		})
	}
}

// `editor` is the counter-case to the refusal above: a key with no seam that must NOT refuse. The
// editor ladder reads it off a fresh projection of the file every time an external edit starts, so
// the pane's write has already put it in force — and the default refusal would have told the user
// "editor cannot be applied to the running session" about a change that had taken effect. It answers
// with the empty note every in-force key answers with and drives no seam.
func TestApplySettingAcceptsTheEditorKey(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	note, err := applySettingFor(applier)("editor", "code -w")
	if err != nil {
		t.Fatalf("apply editor: %v", err)
	}
	if note != "" {
		t.Errorf("note = %q, want none: the key is in force from the write itself", note)
	}
	if spy.drove() != 0 {
		t.Errorf("applying editor drove an engine seam: %+v", spy)
	}
}

// startupOnlyContract is the closing sentence a key whose edit lands only at the NEXT start carries
// in its own registry Description. The row shows no note (ADR 0037 decision 3 gives one only when
// the session itself moves), so the pane's Description header is the single place the human is told.
const startupOnlyContract = "takes effect at the next start."

// The START-UP-only keys are `editor`'s counter-case from the other side: keys with no seam
// that must not refuse either. `ui.inspector` decides whether a wire observer is installed while
// the provider client is constructed, `response-reserve` is read into the budget the session opens
// with, `undo-snapshots` decides whether the session's undo store is opened while its id is minted,
// and `delegate-max-steps`, `delegate-fanout-rounds`, `delegate-max-depth`, `delegate-max-tokens`,
// `delegate-timeout`, `stream-idle-timeout`, `re-stream-budget` and `working-window` are fields of the Config the engine was constructed with, so this session
// genuinely cannot move any of them, while `headless-max-turns` and `headless-max-wall-time` are
// read by `apogee headless` alone — but the file the next one starts from HAS moved,
// which is the whole of what the key promises. Refusing would report a failed apply over a
// save that did exactly that, which is the defect this pins.
//
// The promise itself is asserted beside the silence, because they are one design: a row with no note
// says nothing, so the Description is where the human learns when the edit lands.
//
// These keys, `editor` and the two `sessions.` bounds are the keys whose entire live apply is the
// write the pane has already made. `editor` is re-read off a fresh projection of the file every time
// an external edit starts (ADR 0041 decision 1); the keys here are read once, while the session is
// being built, and say so in their Descriptions. `ui.inspector`, `delegate-max-steps`,
// `delegate-fanout-rounds`, `delegate-max-depth`, `delegate-max-tokens`, `delegate-timeout`,
// `stream-idle-timeout`, `re-stream-budget`, `working-window` and `undo-snapshots` still mirror their
// value onto the live holder for the Firings a session raises — a mirror, never an engine seam.
func TestApplySettingAcceptsTheStartupOnlyKeys(t *testing.T) {
	t.Parallel()
	tests := []struct{ key, value string }{
		{key: "ui.inspector", value: "true"},
		{key: "response-reserve", value: "0.25"},
		{key: "delegate-max-steps", value: "40"},
		{key: "delegate-fanout-rounds", value: "3"},
		{key: "delegate-max-depth", value: "2"},
		{key: "delegate-max-tokens", value: "5000000"},
		{key: "delegate-timeout", value: "30m"},
		{key: "stream-idle-timeout", value: "30s"},
		{key: "re-stream-budget", value: "1"},
		{key: "headless-max-turns", value: "40"},
		{key: "headless-max-wall-time", value: "90m"},
		{key: "working-window", value: "200000"},
		{key: "undo-snapshots", value: "false"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()
			spy := &applySettingSpy{}
			applier := fakeApplier(t)
			applier.engine = spy
			note, err := applySettingFor(applier)(tt.key, tt.value)
			if err != nil {
				t.Fatalf("apply %s: %v; the write is the whole of the apply, not a failure", tt.key, err)
			}
			if note != "" {
				t.Errorf("note = %q, want none: nothing about this session changed to report", note)
			}
			if spy.drove() != 0 {
				t.Errorf("applying %s drove an engine seam: %+v", tt.key, spy)
			}
			row, ok := config.LookupKey(tt.key)
			if !ok {
				t.Fatalf("no registry row for %q", tt.key)
			}
			if !strings.HasSuffix(row.Desc, startupOnlyContract) {
				t.Errorf("Description = %q, want it to end %q: the silent row leaves the header to say when",
					row.Desc, startupOnlyContract)
			}
		})
	}
}

// `stream-idle-timeout` has ONE reading — config.ParseStreamIdleTimeout — on delegate-timeout's contract
// below: an empty value resolves to the row's declared default, `0` is disabled, a stated bound lands,
// and a value the parser refuses is refused in the parser's own words with the live holder left where
// it was.
func TestApplyStreamIdleTimeoutReadsThroughTheOneParser(t *testing.T) {
	t.Parallel()
	row, ok := config.LookupKey("stream-idle-timeout")
	if !ok {
		t.Fatal("no registry row for stream-idle-timeout")
	}
	declared, err := time.ParseDuration(row.Default)
	if err != nil {
		t.Fatalf("the registry default %q is no duration: %v", row.Default, err)
	}

	tests := []struct {
		name, value string
		want        time.Duration
		wantErr     string
	}{
		{name: "an empty value is the built-in default", value: "", want: declared},
		{name: "0 is disabled", value: "0", want: 0},
		{name: "a stated bound", value: "30s", want: 30 * time.Second},
		{name: "text that is no duration is refused", value: "soon", wantErr: `invalid stream-idle-timeout "soon"`},
		{name: "a negative bound is refused", value: "-5m", wantErr: "invalid stream-idle-timeout -5m0s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			live := newLiveSettings(config.Options{StreamIdleTimeout: 2 * time.Minute}, config.ProjectOffer{})

			applier := fakeApplier(t)
			applier.live = live
			note, err := applyMirror(applier, "stream-idle-timeout", tt.value)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("apply stream-idle-timeout=%q: err = %v, want it to contain %q", tt.value, err, tt.wantErr)
				}
				if got := live.options().StreamIdleTimeout; got != 2*time.Minute {
					t.Errorf("StreamIdleTimeout = %v after a refusal, want the 2m the session held", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("apply stream-idle-timeout=%q: %v", tt.value, err)
			}
			if note != "" {
				t.Errorf("note = %q, want none", note)
			}
			if got := live.options().StreamIdleTimeout; got != tt.want {
				t.Errorf("StreamIdleTimeout = %v, want %v", got, tt.want)
			}
		})
	}
}

// `delegate-timeout` has ONE reading — config.ParseDelegateTimeout — and the live apply reads through
// it rather than a duration parse of its own: an empty value resolves to the built-in default the
// registry row declares, exactly as an absent key does at startup (the pane never sends one — it
// hands a reset key its Default — but one rule all the same), `0` is unbounded, and a value the parser
// refuses is refused here in the parser's own words — the sentence the row's validator already uses —
// with the live holder left where it was.
func TestApplyDelegateTimeoutReadsThroughTheOneParser(t *testing.T) {
	t.Parallel()
	row, ok := config.LookupKey("delegate-timeout")
	if !ok {
		t.Fatal("no registry row for delegate-timeout")
	}
	declared, err := time.ParseDuration(row.Default)
	if err != nil {
		t.Fatalf("the registry default %q is no duration: %v", row.Default, err)
	}

	tests := []struct {
		name, value string
		want        time.Duration
		wantErr     string
	}{
		{name: "an empty value is the built-in default", value: "", want: declared},
		{name: "0 is unbounded", value: "0", want: 0},
		{name: "a stated limit", value: "30m", want: 30 * time.Minute},
		{name: "text that is no duration is refused", value: "soon", wantErr: `invalid delegate-timeout "soon"`},
		{name: "a negative limit is refused", value: "-5m", wantErr: "invalid delegate-timeout -5m0s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			live := newLiveSettings(config.Options{DelegateTimeout: 10 * time.Minute}, config.ProjectOffer{})

			applier := fakeApplier(t)
			applier.live = live
			note, err := applyMirror(applier, "delegate-timeout", tt.value)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("apply delegate-timeout=%q: err = %v, want it to contain %q", tt.value, err, tt.wantErr)
				}
				if got := live.options().DelegateTimeout; got != 10*time.Minute {
					t.Errorf("DelegateTimeout = %v after a refusal, want the 10m the session held", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("apply delegate-timeout=%q: %v", tt.value, err)
			}
			if note != "" {
				t.Errorf("note = %q, want none", note)
			}
			if got := live.options().DelegateTimeout; got != tt.want {
				t.Errorf("DelegateTimeout = %v, want %v", got, tt.want)
			}
		})
	}
}

// Every settings row that applies through applyMirror (or applyServerStats or applyPromptRecall,
// which mirror the same way) is a key whose registry row carries a Copy: mirrorSetting refuses a key
// without one, so a row pointed at the mirror over a hand-written registry row would refuse every
// edit.
func TestMirrorRowsCarryACopy(t *testing.T) {
	t.Parallel()

	mirrors := map[uintptr]bool{
		reflect.ValueOf(applyMirror).Pointer():       true,
		reflect.ValueOf(applyServerStats).Pointer():  true,
		reflect.ValueOf(applyPromptRecall).Pointer(): true,
	}
	for _, entry := range settingsTable {
		if !mirrors[reflect.ValueOf(entry.apply).Pointer()] {
			continue
		}
		row, ok := config.LookupKey(entry.key)
		if !ok || row.Copy == nil {
			t.Errorf("settings row %q applies through the mirror, but its registry row has no Copy", entry.key)
		}
	}
}

// A mirrored block key moves its own field of the block and leaves the rest of the holder's block
// as it was: landSetting lands the value on a zero Options, so a mirror that copied the whole `ui:`
// block would reset the holder's spinner, colour loop and every other `ui.*` field to zero values.
func TestApplyMirrorMovesOnlyTheKeysFieldOfTheBlock(t *testing.T) {
	t.Parallel()
	boot := config.Options{UI: domain.DefaultUIPrefs()}
	boot.UI.SpinnerColor = false
	boot.UI.Spinner = domain.SpinnerGlitter
	live := newLiveSettings(boot, config.ProjectOffer{})

	applier := fakeApplier(t)
	applier.live = live
	note, err := applyMirror(applier, "ui.inspector", "true")

	if err != nil || note != "" {
		t.Fatalf("apply ui.inspector=true: note %q, err %v; want success with no note", note, err)
	}
	want := boot.UI
	want.Inspector = true
	if got := live.options().UI; !reflect.DeepEqual(got, want) {
		t.Errorf("UI after the mirror = %+v, want the boot block with only Inspector moved: %+v", got, want)
	}
}

// The settings table is kept in config.KeyRegistry order — the order the pane renders the rows in —
// so the surface and the table can be read side by side, and a key inserted into the registry cannot
// quietly land at the bottom of the table. A subsequence is what is asserted rather than an exact
// match, because most registry keys reach no live seam at all and so have no entry.
//
// Duplicates are checked here too: two entries for one key would give settingsEntryFor a silent
// winner, and the loser's apply would be dead code nobody could see was dead.
func TestSettingsTableIsInRegistryOrder(t *testing.T) {
	t.Parallel()
	seen := make(map[string]bool, len(settingsTable))
	next := 0
	for _, entry := range settingsTable {
		if seen[entry.key] {
			t.Errorf("%s has two table entries; settingsEntryFor would pick one and orphan the other",
				entry.key)
		}
		seen[entry.key] = true

		for next < len(config.KeyRegistry) && config.KeyRegistry[next].Path != entry.key {
			next++
		}
		if next == len(config.KeyRegistry) {
			t.Fatalf("%s is out of registry order (or is no registry key at all); the table and the "+
				"settings surface would disagree about where the row belongs", entry.key)
		}
		next++
	}
}

// Every Editable key has SOMETHING that applies it. This is the guard four keys went missing from:
// `Editable: true` with no case in the dispatcher writes the file and then tells the human the save
// could not be applied to the running session — a lying row, over an edit that landed. There are
// exactly three honest homes for an editable key and this names all three, so a new key with none
// fails here rather than shipping that row:
//
//	a. the renderer applies it itself (tui.AppliedSettingKeys, read here rather than mirrored),
//	b. the pane intercepts it before the dispatcher is ever asked (`server`, whose live apply is the
//	   picker's own switch — ADR 0037 decision 4), or
//	c. applySettingFor accepts it.
//
// Every `ui.*` row is held to the same three homes, editable or not: a hand edit to a structured
// key reaches the live apply as a re-read of the file (applyReloaded), so a `ui.*` key with no home
// would answer that re-read with cannotApply.
func TestEveryEditableSettingKeyHasAnApply(t *testing.T) {
	t.Parallel()
	apply := applySettingFor(fakeApplier(t))
	appliedByTheRenderer := tui.AppliedSettingKeys()
	uiKeys := domain.AllUIKeys()
	for _, k := range config.KeyRegistry {
		reachesTheApply := k.Editable || slices.Contains(uiKeys, k.Path)
		if !reachesTheApply || k.Path == settingKeyServer ||
			slices.Contains(appliedByTheRenderer, k.Path) {
			continue
		}
		t.Run(k.Path, func(t *testing.T) {
			if _, err := apply(k.Path, k.Default); err != nil {
				t.Errorf("apply %s=%q: %v; an editable key with no apply shows the human a failed save",
					k.Path, k.Default, err)
			}
		})
	}
}

// `remember-model` is the third shape again: a toggle with no engine seam and no re-resolution, whose
// whole apply is a store on the live holder. What makes the store the apply is that everything the
// toggle gates is still in the future — the next explicit `/model` pick, the next committed profile
// load, the next start-up — and all three ask the holder at the moment they have something to decide,
// so the flip governs the very next one rather than the next process.
func TestApplySettingRememberModelFlipsTheLiveToggle(t *testing.T) {
	t.Parallel()
	spy := &applySettingSpy{}
	live := newLiveSettings(config.Options{}, config.ProjectOffer{})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	apply := applySettingFor(applier)

	if live.remember() {
		t.Fatal("the holder opened with remembering on; a zero Options carries the toggle off")
	}
	note, err := apply("remember-model", "true")
	if err != nil {
		t.Fatalf("apply remember-model: %v", err)
	}
	if note != "" {
		t.Errorf("note = %q, want none: the toggle states its own outcome when it records", note)
	}
	if !live.remember() {
		t.Error("the flip did not reach the holder the recording seams read")
	}
	if spy.drove() != 0 {
		t.Errorf("applying remember-model drove an engine seam: %+v", spy)
	}

	// And back off again, since a toggle that could only be switched on would leave a session recording
	// picks the human has just said to stop recording.
	if _, err := apply("remember-model", "false"); err != nil {
		t.Fatalf("apply remember-model off: %v", err)
	}
	if live.remember() {
		t.Error("switching the toggle back off did not reach the holder")
	}

	// The bool vocabulary is the registry's, enforced at the write; the dispatcher refuses anything
	// else rather than storing a reading of its own, and leaves the toggle where it was.
	if _, err := apply("remember-model", "yes"); err == nil {
		t.Error("apply remember-model=yes was accepted; the key is a bool")
	}
	if live.remember() {
		t.Error("a refused value moved the toggle")
	}
}

// The two defaults the starter template used to override are the built-in defaults themselves
// (ADR 0048, amended 2026-09-16): a config that omits both `remember-model:` and `ui.stall-after:`
// resolves through the startup pass to exactly what a first-run seeded config resolves to — on,
// and two minutes — so a hand-written config and a seeded one start the same session. Asserted
// here, at the composition root's own startup seam (config.ApplyConfig is what every command
// runs), rather than only on the registry rows, because it is the resolved Options the Drivers
// carry.
func TestStartupDefaultsRememberModelAndStallAfterFollowTheTemplate(t *testing.T) {
	t.Parallel()
	opts := config.Options{ConfigDir: testConfigHome(t, "")}
	if err := config.ApplyConfig(&opts, func(string) bool { return false },
		func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	if !opts.RememberModel {
		t.Error("a config that omits remember-model resolves it off; want on, the starter template's value")
	}
	if opts.UI.StallAfter != 120*time.Second {
		t.Errorf("a config that omits ui.stall-after resolves it to %s; want 2m0s, the starter template's value",
			opts.UI.StallAfter)
	}
}

// `sub-agents-choice` is the SWAP DOOR's class rather than the holder's: what the gate decides is
// which schema sub_agent publishes, and that is settled when the tool is CONSTRUCTED — so committing
// the key rebuilds the set and hands it to the engine (SwapTools, ADR 0037 binding F) and the row
// carries `tools.disabled`'s boundary note. The holder records the word beside it, because a Firing
// composed out of this session is armed from the file's spelling rather than from the tool's bool.
// The reset spelling (an empty value) is the key left out, and resolves to the same `fixed` an absent
// key does rather than to an empty gate nothing could read.
func TestApplySettingSubAgentsChoiceSwapsTheSeatGate(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	var built []bool
	spy := &applySettingSpy{}
	live := newLiveSettings(config.Options{SubAgentsChoice: config.SubAgentsChoiceFixed}, config.ProjectOffer{})
	set := newLiveTools(tools.NewDefaultRegistry(workspace), toolSetSpec{},
		func(spec toolSetSpec) *apogee.ToolRegistry {
			built = append(built, spec.seatChoice)
			return tools.NewDefaultRegistryWithHost(workspace,
				tools.HostTools{SubAgentSeatChoice: spec.seatChoice})
		})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	applier.tools = set
	apply := applySettingFor(applier)

	note, err := apply("sub-agents-choice", "model")
	if err != nil {
		t.Fatalf("apply sub-agents-choice: %v", err)
	}
	if note != seatChoiceNote {
		t.Errorf("note = %q, want %q", note, seatChoiceNote)
	}
	if got := live.options().SubAgentsChoice; got != config.SubAgentsChoiceModel {
		t.Errorf("the holder reads %q, want %q", got, config.SubAgentsChoiceModel)
	}
	if len(spy.swaps) != 1 {
		t.Fatalf("SwapTools calls = %d, want 1: which schema sub_agent publishes is a set-level change",
			len(spy.swaps))
	}
	if !seatChoiceOffered(t, spy.swaps[0]) {
		t.Error("the swapped-in registry's sub_agent publishes no run_on; `model` is what offers it")
	}

	// And back, since a gate that could only be opened would leave the model choosing seats the human
	// has just taken the choice away from — and the way back is the same door, so the roster the
	// engine is handed goes back to the plain variant with it.
	if _, err := apply("sub-agents-choice", "fixed"); err != nil {
		t.Fatalf("apply sub-agents-choice back to fixed: %v", err)
	}
	if got := live.options().SubAgentsChoice; got != config.SubAgentsChoiceFixed {
		t.Errorf("the holder reads %q after the second apply, want %q", got, config.SubAgentsChoiceFixed)
	}
	if len(spy.swaps) != 2 || seatChoiceOffered(t, spy.swaps[1]) {
		t.Error("closing the gate did not swap back to the plain sub_agent")
	}

	// The reset: no value at all is the key removed from the file, which is `fixed` — and `fixed`
	// builds the plain tool, so an empty value can never leave the model holding an argument the
	// engine will not read.
	if _, err := apply("sub-agents-choice", "model"); err != nil {
		t.Fatalf("apply sub-agents-choice: %v", err)
	}
	if _, err := apply("sub-agents-choice", ""); err != nil {
		t.Fatalf("reset sub-agents-choice: %v", err)
	}
	if got := live.options().SubAgentsChoice; got != config.SubAgentsChoiceFixed {
		t.Errorf("the reset left the holder on %q, want %q", got, config.SubAgentsChoiceFixed)
	}
	if want := []bool{true, false, true, false}; !slices.Equal(built, want) {
		t.Fatalf("rebuilds = %v, want %v — every commit builds the set the gate describes", built, want)
	}
	if len(spy.swaps) != 4 || seatChoiceOffered(t, spy.swaps[3]) {
		t.Error("the reset did not swap back to the plain sub_agent")
	}

	// The vocabulary is the registry's, enforced at the write; the dispatcher refuses anything else
	// rather than storing a reading of its own, and leaves the gate — and the set — where it was.
	if _, err := apply("sub-agents-choice", "banana"); err == nil {
		t.Error("apply sub-agents-choice=banana was accepted; the key takes fixed or model")
	}
	if got := live.options().SubAgentsChoice; got != config.SubAgentsChoiceFixed {
		t.Errorf("a refused value moved the gate to %q", got)
	}
	if len(spy.swaps) != 4 {
		t.Errorf("a refused value swapped the tool set: swaps = %d, want 4", len(spy.swaps))
	}
}

// SwapTools is idle-only, so the gate is refusable mid-run exactly as `tools.disabled` is. The
// refusal is REPORTED over a value the file already carries (binding A), the session keeps the set it
// had, and — the half only this key has — the HOLDER keeps the word it had too, so a Firing raised
// after the refusal is armed with the gate the session is actually running rather than one it was
// refused.
func TestApplySettingSubAgentsChoiceSwapRefusalKeepsTheGate(t *testing.T) {
	t.Parallel()
	old := apogee.NewToolRegistry()
	spy := &applySettingSpy{swapErr: errors.New("input pending: the tool set can only be swapped between runs")}
	live := newLiveSettings(config.Options{SubAgentsChoice: config.SubAgentsChoiceFixed}, config.ProjectOffer{})
	set := newLiveTools(old, toolSetSpec{}, func(spec toolSetSpec) *apogee.ToolRegistry {
		return tools.NewDefaultRegistryWithHost(t.TempDir(),
			tools.HostTools{SubAgentSeatChoice: spec.seatChoice})
	})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	applier.tools = set
	apply := applySettingFor(applier)

	if _, err := apply("sub-agents-choice", "model"); err == nil {
		t.Fatal("apply sub-agents-choice: want the engine's refusal, got none")
	}
	if set.current != old {
		t.Error("a refused swap still became the live set; the session must keep the tools it had")
	}
	if got := live.options().SubAgentsChoice; got != config.SubAgentsChoiceFixed {
		t.Errorf("the holder reads %q after a refused swap, want the gate it was on (%q)",
			got, config.SubAgentsChoiceFixed)
	}
}

// seatChoiceOffered reports whether the sub_agent tool in registry published the `run_on` argument —
// the one observable difference between the two variants the gate picks between (ADR 0069).
func seatChoiceOffered(t *testing.T, registry *apogee.ToolRegistry) bool {
	t.Helper()
	found, ok := registry.Lookup("sub_agent")
	if !ok {
		t.Fatal("the registry holds no sub_agent tool")
	}
	sub, ok := found.(*tools.SubAgent)
	if !ok {
		t.Fatalf("sub_agent is a %T, want *tools.SubAgent", found)
	}
	return sub.OffersSeatChoice()
}

// The holder is the session's live configuration, not just its exception list: a Firing raised
// inside the session composes its whole Config from options(), so every key a `/settings` commit
// applies has to be visible there (ADR 0037's promise carried into the runs a session raises).
// The first eleven keys below are the ones whose apply moves something OUTSIDE the holder — the tool
// set's five, the engine's two toggles, the start-up-only inspector, the context-file pair and the
// `servers:` list an unattended run's secret-env union is read off — which is exactly the set that
// used to leave the projection describing the launch snapshot. The six after the inspector are the
// keys whose apply is the WRITE ALONE for this session (the three delegation bounds, the delegate
// timeout, the working window, the undo switch): nothing outside the holder moves, so the overlay is
// the only place the edit can be seen at all, and a Firing composed off it is the only thing that
// ever acts on it.
//
// Each case is asserted twice: once on the projection, and once more after a caller has mauled every
// list and map it was handed. A holder that returned its own backing arrays would come back changed.
func TestLiveSettingsOptionsFollowEveryApply(t *testing.T) {
	t.Parallel()

	// The boot snapshot every case starts from, with each of the edited keys set to something its edit
	// moves OFF: a value that came back unchanged would be the launch snapshot showing through rather
	// than the apply landing.
	boot := config.Options{
		SubAgentsChoice:      config.SubAgentsChoiceFixed,
		WebSearchEndpoint:    "https://boot.example.com/s",
		ToolsDisabled:        []string{"python_exec"},
		URLAllowHosts:        []string{"boot.example.com"},
		URLDenyHosts:         []string{"metadata.internal"},
		AutoCompact:          true,
		PruneToolResults:     true,
		ContextFillNotice:    true,
		DelegateMaxSteps:     40,
		DelegateFanOutRounds: 3,
		DelegateMaxDepth:     2,
		DelegateMaxTokens:    100_000,
		DelegateTimeout:      10 * time.Minute,
		StreamIdleTimeout:    2 * time.Minute,
		RestreamBudget:       2,
		WorkingWindow:        8192,
		UndoSnapshots:        true,
		ContextFiles:         []string{"AGENTS.md"},
		Servers:              []config.ServerEntry{{Name: "here", Endpoint: "http://127.0.0.1:1111"}},
		// The `reactions:` list is the one key here that NO case below edits, and it is in the snapshot
		// for exactly that reason: its own apply is a whole-list swap tested beside the arm, so what
		// this test owes it is the other half — a holder nobody edited hands back the list the run
		// launched with, so a Firing raised before any `/settings` commit fires the session's Reactions
		// rather than none at all.
		Reactions: []domain.Reaction{hookEntry("boot", reactions.TurnFinished)},
	}

	// The unedited case, asserted around every apply below: seeded from the snapshot, handed back as
	// a COPY, and left alone by every other key's apply.
	assertBootHooks := func(t *testing.T, opts config.Options) {
		t.Helper()
		if len(opts.Reactions) != 1 || opts.Reactions[0].ID != "boot" {
			t.Errorf("options().Reactions = %+v, want the one reaction the run launched with",
				opts.Reactions)
		}
	}
	// The list the `servers:` apply re-reads. Its second entry names a key SOURCE rather than a key,
	// which is the fact an unattended run composed from these Options has to see (SecretEnvVars).
	const serversFile = "servers:\n" +
		"  - name: here\n    endpoint: http://127.0.0.1:1111\n" +
		"  - name: elsewhere\n    endpoint: http://127.0.0.1:2222\n    api-key-env: ELSEWHERE_KEY\n"

	tests := []struct {
		name  string
		key   string
		value string
		want  func(t *testing.T, opts config.Options)
	}{
		{
			name: "web-search-endpoint", key: "web-search-endpoint", value: "https://moved.example.com/s",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.WebSearchEndpoint; got != "https://moved.example.com/s" {
					t.Errorf("WebSearchEndpoint = %q, want the endpoint the session moved to", got)
				}
			},
		},
		{
			name: "sub-agents-choice", key: "sub-agents-choice", value: "model",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.SubAgentsChoice; got != config.SubAgentsChoiceModel {
					t.Errorf("SubAgentsChoice = %q, want the gate the session moved to", got)
				}
			},
		},
		{
			name: "tools.disabled", key: "tools.disabled", value: "[grep, view_diff]",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if want := []string{"grep", "view_diff"}; !slices.Equal(opts.ToolsDisabled, want) {
					t.Errorf("ToolsDisabled = %v, want %v", opts.ToolsDisabled, want)
				}
			},
		},
		{
			name: "url-safety.allow-hosts", key: "url-safety.allow-hosts", value: "[docs.example.com]",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if want := []string{"docs.example.com"}; !slices.Equal(opts.URLAllowHosts, want) {
					t.Errorf("URLAllowHosts = %v, want %v", opts.URLAllowHosts, want)
				}
				if want := []string{"metadata.internal"}; !slices.Equal(opts.URLDenyHosts, want) {
					t.Errorf("URLDenyHosts = %v, want %v: one list moving must not clear the other",
						opts.URLDenyHosts, want)
				}
			},
		},
		{
			name: "url-safety.deny-hosts", key: "url-safety.deny-hosts", value: "[evil.example.com]",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if want := []string{"evil.example.com"}; !slices.Equal(opts.URLDenyHosts, want) {
					t.Errorf("URLDenyHosts = %v, want %v", opts.URLDenyHosts, want)
				}
			},
		},
		{
			name: "bypass", key: "bypass", value: "true",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if !opts.Bypass {
					t.Error("Bypass = false, want the floor the session was put on")
				}
			},
		},
		{
			name: "auto-compact", key: "auto-compact", value: "false",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if opts.AutoCompact {
					t.Error("AutoCompact = true, want the toggle the session switched off")
				}
			},
		},
		{
			name: "prune-tool-results", key: "prune-tool-results", value: "false",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if opts.PruneToolResults {
					t.Error("PruneToolResults = true, want the toggle the session switched off")
				}
			},
		},
		{
			name: "context-fill-notice", key: "context-fill-notice", value: "false",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if opts.ContextFillNotice {
					t.Error("ContextFillNotice = true, want the switch the session turned off")
				}
			},
		},
		{
			name: "ui.inspector", key: "ui.inspector", value: "true",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if !opts.UI.Inspector {
					t.Error("UI.Inspector = false; the flip reaches no seam in THIS session, but the " +
						"runs it raises build a client of their own")
				}
			},
		},
		{
			name: "delegate-max-steps", key: "delegate-max-steps", value: "80",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.DelegateMaxSteps; got != 80 {
					t.Errorf("DelegateMaxSteps = %d, want the bound the session set (80)", got)
				}
			},
		},
		{
			name: "delegate-fanout-rounds", key: "delegate-fanout-rounds", value: "5",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.DelegateFanOutRounds; got != 5 {
					t.Errorf("DelegateFanOutRounds = %d, want the ceiling the session set (5)", got)
				}
			},
		},
		{
			name: "delegate-max-depth", key: "delegate-max-depth", value: "4",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.DelegateMaxDepth; got != 4 {
					t.Errorf("DelegateMaxDepth = %d, want the bound the session set (4)", got)
				}
			},
		},
		{
			name: "delegate-max-tokens", key: "delegate-max-tokens", value: "250000",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.DelegateMaxTokens; got != 250_000 {
					t.Errorf("DelegateMaxTokens = %d, want the budget the session set (250000)", got)
				}
			},
		},
		{
			name: "delegate-timeout", key: "delegate-timeout", value: "30m",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.DelegateTimeout; got != 30*time.Minute {
					t.Errorf("DelegateTimeout = %v, want the limit the session set (30m)", got)
				}
			},
		},
		{
			name: "stream-idle-timeout", key: "stream-idle-timeout", value: "30s",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.StreamIdleTimeout; got != 30*time.Second {
					t.Errorf("StreamIdleTimeout = %v, want the bound the session set (30s)", got)
				}
			},
		},
		{
			name: "re-stream-budget", key: "re-stream-budget", value: "0",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.RestreamBudget; got != 0 {
					t.Errorf("RestreamBudget = %d, want the 0 the session set — never re-stream", got)
				}
			},
		},
		{
			name: "working-window", key: "working-window", value: "16384",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if got := opts.WorkingWindow; got != 16384 {
					t.Errorf("WorkingWindow = %d, want the room the session set (16384)", got)
				}
			},
		},
		{
			name: "undo-snapshots", key: "undo-snapshots", value: "false",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if opts.UndoSnapshots {
					t.Error("UndoSnapshots = true, want the switch the session turned off")
				}
			},
		},
		{
			// The block is two keys and ONE resolved list, so switching it off is the empty list a
			// start-up with `enable: false` resolves — not the names left standing behind the switch.
			name: "context-files.enable", key: "context-files.enable", value: "false",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if len(opts.ContextFiles) != 0 {
					t.Errorf("ContextFiles = %v, want none while the block is off", opts.ContextFiles)
				}
			},
		},
		{
			name: "context-files.names", key: "context-files.names", value: "[NOTES.md, docs/HOWTO.md]",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				want := []string{"NOTES.md", "docs/HOWTO.md"}
				if !slices.Equal(opts.ContextFiles, want) {
					t.Errorf("ContextFiles = %v, want %v", opts.ContextFiles, want)
				}
			},
		},
		{
			// The value is not read for this key — the list is re-read off the file — so what the
			// projection must carry is the entry the file gained, key source and all.
			name: "servers", key: "servers", value: "",
			want: func(t *testing.T, opts config.Options) {
				t.Helper()
				if len(opts.Servers) != 2 {
					t.Fatalf("Servers = %+v, want the two the re-read file lists", opts.Servers)
				}
				if got := opts.Servers[1].APIKeyEnv; got != "ELSEWHERE_KEY" {
					t.Errorf("Servers[1].APIKeyEnv = %q, want ELSEWHERE_KEY", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(serversFile), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			live := newLiveSettings(boot, config.ProjectOffer{})
			set := newLiveTools(apogee.NewToolRegistry(), toolSetSpec{
				endpoint:   boot.WebSearchEndpoint,
				disabled:   boot.ToolsDisabled,
				allowHosts: boot.URLAllowHosts,
				denyHosts:  boot.URLDenyHosts,
				seatChoice: boot.SubAgentsChoice == config.SubAgentsChoiceModel,
			}, func(toolSetSpec) *apogee.ToolRegistry { return apogee.NewToolRegistry() })
			applier := fakeApplier(t)
			applier.live = live
			applier.tools = set
			applier.configPath = path
			apply := applySettingFor(applier)

			assertBootHooks(t, live.options())

			if _, err := apply(tt.key, tt.value); err != nil {
				t.Fatalf("apply %s=%s: %v", tt.key, tt.value, err)
			}

			handed := live.options()
			tt.want(t, handed)
			assertBootHooks(t, handed)

			clobberOptions(handed)
			tt.want(t, live.options())
			assertBootHooks(t, live.options())
		})
	}
}

// clobberOptions does to a projection what a careless caller would: it overwrites every element of
// every list it was handed and empties every map, in place. A holder that gave out its own backing
// arrays rather than copies would come back changed by it.
func clobberOptions(opts config.Options) {
	for _, list := range [][]string{
		opts.ToolsDisabled, opts.URLAllowHosts, opts.URLDenyHosts, opts.ContextFiles,
	} {
		for i := range list {
			list[i] = "clobbered"
		}
	}
	for i := range opts.Servers {
		opts.Servers[i] = config.ServerEntry{Name: "clobbered"}
	}
	for i := range opts.ModelProfiles {
		opts.ModelProfiles[i] = profiles.Entry{}
	}
	for i := range opts.Reactions {
		opts.Reactions[i] = domain.Reaction{ID: "clobbered"}
	}
	clear(opts.SystemPrompt.Models)
}

// cloneOptions shares no collection with its source, at any depth. Reflection fills every slice
// and map config.Options reaches — element-wise through its structs, through pointers to the
// collections behind them, one nested level into a self-referential type — so a collection added
// to config.Options, or to a type it carries, fails here until a Clone copies it. Interface, func
// and scalar-pointer fields are shared by design and exempt by kind; unexported fields are
// skipped. A clone keeps nil exactly where the source had nil, which the zero value and the one
// load-bearing empty-but-not-nil field (`env-allowlist: []` scrubs the environment; nil does not)
// pin down.
func TestCloneOptionsSharesNoCollection(t *testing.T) {
	t.Parallel()

	t.Run("filled", func(t *testing.T) {
		t.Parallel()
		var src config.Options
		fillCollections(reflect.ValueOf(&src).Elem(), map[reflect.Type]int{})
		clone := cloneOptions(src)

		checked := map[string]bool{}
		assertNoSharedCollection(t, "Options", reflect.ValueOf(src), reflect.ValueOf(clone), checked)

		// The filler must actually reach the deep collections the rule names; a filler that
		// stopped short would pass every check above vacuously.
		for _, path := range []string{
			"Options.SystemPrompt.Layers",
			"Options.SystemPrompt.Models",
			"Options.Sessions.WatchHomes",
			"Options.Reactions[0].On",
			"Options.ModelProfiles[0].Profile.Tools.Disabled",
			"Options.ModelProfiles[0].Profile.Tools.Enabled",
			"Options.MCPServers[0].EnvAllowlist",
			"Options.MCPServers[0].Headers",
			"Options.AllowRules.Rules",
			"Options.DangerousRules.ProjectAdd",
			"Options.Overrides",
		} {
			if !checked[path] {
				t.Errorf("the filler never reached %s: the check above proves nothing about it", path)
			}
		}
	})

	t.Run("nil stays nil", func(t *testing.T) {
		t.Parallel()
		var src config.Options
		assertNoSharedCollection(t, "Options", reflect.ValueOf(src), reflect.ValueOf(cloneOptions(src)),
			map[string]bool{})
	})

	t.Run("an empty env allowlist survives", func(t *testing.T) {
		t.Parallel()
		empty := []string{}
		src := config.Options{MCPServers: []mcp.ServerConfig{{Name: "scrubbed", EnvAllowlist: &empty}}}
		got := cloneOptions(src).MCPServers[0].EnvAllowlist
		if got == nil || *got == nil {
			t.Fatalf("cloned EnvAllowlist = %v, want a non-nil pointer to an empty list: "+
				"`env-allowlist: []` scrubs the environment, and a nil one inherits all of it", got)
		}
		if got == &empty {
			t.Errorf("cloned EnvAllowlist is the source's own pointer, want a fresh one")
		}
		if len(*got) != 0 {
			t.Errorf("cloned EnvAllowlist = %v, want empty", *got)
		}
	})
}

// fillCollections makes every exported slice and map v reaches non-nil with one element, filling
// that element in turn, and follows a pointer to a collection or struct by allocating it. inside
// counts the struct types being filled on the way down: a slice of a struct type already entered
// twice is left nil, which fills a self-referential type (ProposalField.Fields) one nested level
// deep and stops there. Interfaces, funcs and pointers to scalars stay zero — they are shared by
// design and are not the clone's to copy.
func fillCollections(v reflect.Value, inside map[reflect.Type]int) {
	switch v.Kind() {
	case reflect.Struct:
		inside[v.Type()]++
		defer func() { inside[v.Type()]-- }()
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fillCollections(v.Field(i), inside)
			}
		}
	case reflect.Slice:
		if elem := v.Type().Elem(); elem.Kind() == reflect.Struct && inside[elem] >= 2 {
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillCollections(v.Index(0), inside)
	case reflect.Map:
		key := reflect.New(v.Type().Key()).Elem()
		value := reflect.New(v.Type().Elem()).Elem()
		fillCollections(value, inside)
		v.Set(reflect.MakeMapWithSize(v.Type(), 1))
		v.SetMapIndex(key, value)
	case reflect.Pointer:
		switch v.Type().Elem().Kind() {
		case reflect.Slice, reflect.Map, reflect.Struct:
			v.Set(reflect.New(v.Type().Elem()))
			fillCollections(v.Elem(), inside)
		}
	}
}

// assertNoSharedCollection walks src and clone side by side and fails on every slice, map or
// pointer to a collection the two share, and on every one whose nil-ness the clone changed. Each
// collection compared is recorded in checked under its path.
func assertNoSharedCollection(t *testing.T, path string, src, clone reflect.Value, checked map[string]bool) {
	t.Helper()
	switch src.Kind() {
	case reflect.Struct:
		for i := range src.NumField() {
			if field := src.Type().Field(i); field.IsExported() {
				assertNoSharedCollection(t, path+"."+field.Name, src.Field(i), clone.Field(i), checked)
			}
		}
		return
	case reflect.Pointer:
		switch src.Type().Elem().Kind() {
		case reflect.Slice, reflect.Map, reflect.Struct:
		default:
			return
		}
	case reflect.Slice, reflect.Map:
	default:
		return
	}

	checked[path] = true
	if src.IsNil() != clone.IsNil() {
		t.Errorf("%s: source nil = %t, clone nil = %t — a clone keeps nil exactly where the source had it",
			path, src.IsNil(), clone.IsNil())
		return
	}
	if src.IsNil() {
		return
	}
	if src.Pointer() == clone.Pointer() && (src.Kind() != reflect.Slice || src.Cap() > 0) {
		t.Errorf("%s: the clone shares the source's backing storage", path)
	}
	switch src.Kind() {
	case reflect.Pointer:
		assertNoSharedCollection(t, "(*"+path+")", src.Elem(), clone.Elem(), checked)
	case reflect.Slice:
		for i := range min(src.Len(), clone.Len()) {
			assertNoSharedCollection(t, fmt.Sprintf("%s[%d]", path, i), src.Index(i), clone.Index(i), checked)
		}
	case reflect.Map:
		for _, key := range src.MapKeys() {
			if value := clone.MapIndex(key); value.IsValid() {
				assertNoSharedCollection(t, fmt.Sprintf("%s[%v]", path, key), src.MapIndex(key), value, checked)
			}
		}
	}
}

// A rebind sees what the session sees. rebindInputs starts from the overlay rather than the launch
// snapshot, so the `tools.disabled:` roster a `/settings` commit swapped the session onto — one of
// the keys that used to be left behind on the boot value — is what the next per-model resolution
// is handed, exactly as a Firing composed off options() would read it (ratified 2026-09-16). The
// projection keeps its own overlay on top: the bound wire and the resolved pins still land on the
// copy, so a `/server` move and a roster edit are both in force at once.
func TestRebindInputsCarriesTheToggledToolRoster(t *testing.T) {
	t.Parallel()
	boot := config.Options{ToolsDisabled: []string{"python_exec"}}
	live := newLiveSettings(boot, config.ProjectOffer{})
	set := newLiveTools(apogee.NewToolRegistry(), toolSetSpec{disabled: boot.ToolsDisabled},
		func(toolSetSpec) *apogee.ToolRegistry { return apogee.NewToolRegistry() })
	applier := fakeApplier(t)
	applier.live = live
	applier.tools = set
	apply := applySettingFor(applier)

	if _, err := apply("tools.disabled", "[grep, view_diff]"); err != nil {
		t.Fatalf("apply tools.disabled: %v", err)
	}
	bound := upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid", APIKey: "bound-key"}, Model: "bound-model"}
	base, _, _ := live.rebindInputs(bound)

	if want := []string{"grep", "view_diff"}; !slices.Equal(base.ToolsDisabled, want) {
		t.Errorf("rebindInputs hands ToolsDisabled = %v, want the toggled %v — a rebind that read the "+
			"launch snapshot would re-resolve against a roster the session has left", base.ToolsDisabled, want)
	}
	if base.Endpoint != bound.Endpoint || base.APIKey != bound.APIKey {
		t.Errorf("rebindInputs hands wire %q/%q, want the bound %q/%q written over the overlay",
			base.Endpoint, base.APIKey, bound.Endpoint, bound.APIKey)
	}
	base.ToolsDisabled[0] = "clobbered"
	if got := live.options().ToolsDisabled; got[0] != "grep" {
		t.Errorf("the copy rebindInputs handed out shares the holder's roster: options() now reads %v", got)
	}
}

// The overlay's `context-files:` list is the RESOLVED one — the names while the switch is on, nothing
// while it is off — and the names survive the off. Both halves matter to a Firing raised from this
// session: one composed while the block is off must read no list at all (not the names standing
// behind the switch), and one composed after the human switched it back on must read the names the
// pane last gave it, not the ones this run launched with. The pair beside now is where they wait.
//
// boot is asserted last, untouched: the overlay is written over a COPY, so the snapshot this run
// launched with still says what it said.
func TestLiveSettingsContextFilesReEnableReinstallsTheNames(t *testing.T) {
	t.Parallel()
	live := newLiveSettings(config.Options{ContextFiles: []string{"AGENTS.md"}}, config.ProjectOffer{})

	if got := live.setContextFilesEnable(false); !slices.Equal(got, []string{"AGENTS.md"}) {
		t.Errorf("setContextFilesEnable(false) = %v, want the names kept aside", got)
	}
	if got := live.options().ContextFiles; len(got) != 0 {
		t.Errorf("options().ContextFiles = %v while off, want none", got)
	}

	// New names given while the block is OFF wait beside the switch: the projection stays empty, and
	// the setter reports the switch it would install them under.
	if on := live.setContextFileNames([]string{"NOTES.md"}); on {
		t.Error("setContextFileNames while off reported the switch on")
	}
	if got := live.options().ContextFiles; len(got) != 0 {
		t.Errorf("options().ContextFiles = %v after naming files under an off switch, want none", got)
	}

	want := []string{"NOTES.md"}
	if got := live.setContextFilesEnable(true); !slices.Equal(got, want) {
		t.Errorf("setContextFilesEnable(true) = %v, want %v — the names given while off", got, want)
	}
	if got := live.options().ContextFiles; !slices.Equal(got, want) {
		t.Errorf("options().ContextFiles = %v after the re-enable, want %v", got, want)
	}

	if got := live.boot.ContextFiles; !slices.Equal(got, []string{"AGENTS.md"}) {
		t.Errorf("boot.ContextFiles = %v, want the launch snapshot untouched by every apply", got)
	}
}

// The window pin has no engine setter of its own: it is a per-model binding, so a committed edit
// lands in the live holder and the whole per-model resolution is re-driven over it — the same door a
// heartbeat-observed model change goes through. Clearing the pin re-drives with the window the last
// beat reported, which is what keeps `0` meaning discover-live (ADR 0024) rather than "unknown".
func TestApplySettingContextWindowPinRidesTheRebind(t *testing.T) {
	t.Parallel()
	live := newLiveSettings(config.Options{ContextWindow: 4096}, config.ProjectOffer{})
	live.observe(8192, provider.EffortDialectNone) // what the last landed beat could name about the server's own window
	probe := &rebindProbe{}
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	applier.rebind = probe.rebind
	apply := applySettingFor(applier)

	note, err := apply("context-window", "32768")
	if err != nil {
		t.Fatalf("apply context-window: %v", err)
	}
	if note != "" {
		t.Errorf("note = %q, want none: the pin is in force the moment the rebind commits", note)
	}
	if live.pin() != 32768 {
		t.Errorf("pin = %d, want the edited 32768", live.pin())
	}
	if want := []rebindCall{{model: "bound-model", window: 8192}}; !slices.Equal(probe.calls, want) {
		t.Fatalf("rebind drives = %+v, want %+v", probe.calls, want)
	}

	if _, err := apply("context-window", "0"); err != nil {
		t.Fatalf("apply context-window=0: %v", err)
	}
	if live.pin() != 0 {
		t.Errorf("pin = %d, want 0 — the cleared pin hands the window back to the server", live.pin())
	}
	if len(probe.calls) != 2 || probe.calls[1].window != 8192 {
		t.Errorf("rebind drives = %+v, want a second drive carrying the observed 8192", probe.calls)
	}
	if spy.drove() != 0 {
		t.Errorf("a rebind-riding key drove an anytime-safe mutator: %+v", spy)
	}
}

// Before a server is bound there is no model to rebind FOR (ADR 0036 decision 3 opens the pane on a
// session that has none). The edit is still recorded in the holder — the first beat's rebind resolves
// it in — and the row is told nothing, because nothing failed.
func TestApplySettingRideIsSilentBeforeAServerIsBound(t *testing.T) {
	t.Parallel()
	live := newLiveSettings(config.Options{}, config.ProjectOffer{})
	probe := &rebindProbe{}
	applier := fakeApplier(t)
	applier.live = live
	applier.binding = func() upstreamBinding { return upstreamBinding{} }
	applier.rebind = probe.rebind
	apply := applySettingFor(applier)

	note, err := apply("context-window", "16384")
	if err != nil || note != "" {
		t.Fatalf("apply context-window unbound = (%q, %v), want it to land quietly", note, err)
	}
	if len(probe.calls) != 0 {
		t.Errorf("rebind drives = %+v, want none: nothing is bound to rebind", probe.calls)
	}
	if live.pin() != 16384 {
		t.Errorf("pin = %d, want the edit held at 16384 for the first bind", live.pin())
	}
}

// A refused rebind — Agent.Rebind is idle-only, so an open Exchange is one — is reported rather than
// swallowed: the file already says the new value, so the honest answer is that the session has not
// taken it yet. The holder keeps the edit, which is what makes a re-committed edit a retry.
func TestApplySettingReportsARefusedRebind(t *testing.T) {
	t.Parallel()
	live := newLiveSettings(config.Options{}, config.ProjectOffer{})
	probe := &rebindProbe{err: errors.New("input pending")}
	applier := fakeApplier(t)
	applier.live = live
	applier.rebind = probe.rebind
	apply := applySettingFor(applier)

	if _, err := apply("context-window", "16384"); err == nil {
		t.Fatal("apply context-window: want the rebind's refusal, got none")
	}
	if live.pin() != 16384 {
		t.Errorf("pin = %d, want the persisted 16384 kept for the retry", live.pin())
	}
}

// The three `system-prompt-*` keys are ONE prompt (ADR 0023), and `system-prompt-models:` is a map no
// single string spells — so the apply re-READS the block the pane just wrote and lets the rebind
// re-resolve it per model, exactly as startup does. The spec the rebind builds is the assertion: it
// is what the engine is handed.
func TestApplySettingSystemPromptReResolvesFromTheFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	roots, err := resolveRoots(home, t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	path := filepath.Join(roots.config, "config.yaml")
	launchOpts := config.Options{SystemPrompt: config.SystemPromptSettings{
		Global: config.PromptSource{Text: "the launch prompt"},
	}}
	live := newLiveSettings(launchOpts, config.ProjectOffer{})

	// The rebind closure the composition root wires: it re-resolves through the holder, so what the
	// dispatcher installed there is what the spec carries.
	var spec apogee.RebindSpec
	rebind := func(model string, window int, dialect provider.EffortDialect) (tui.RebindResult, error) {
		base, pinnedWindow, outputCap := live.rebindInputs(upstreamBinding{Model: "bound-model"})
		got, _, err := rebindSpecFor(base, roots, model, window, pinnedWindow, outputCap)
		if err != nil {
			return tui.RebindResult{}, err
		}
		got.EffortDialect = dialect
		spec = got
		return tui.RebindResult{Model: got.Model, ContextWindow: got.MaxContextTokens}, nil
	}
	applier := fakeApplier(t)
	applier.live = live
	applier.rebind = rebind
	applier.configPath = path
	apply := applySettingFor(applier)

	// What the pane's write left behind, then the apply that follows it.
	writeSettingsFixture(t, path, "system-prompt-text: the edited prompt\n")
	if _, err := apply("system-prompt-text", "the edited prompt"); err != nil {
		t.Fatalf("apply system-prompt-text: %v", err)
	}
	if spec.SystemPrompt != "the edited prompt" {
		t.Errorf("RebindSpec.SystemPrompt = %q, want the re-read %q", spec.SystemPrompt, "the edited prompt")
	}

	// A per-model entry is the same round trip: the map cannot travel as a value, so only the re-read
	// can carry it.
	writeSettingsFixture(t, path, "system-prompt-models:\n  bound-model:\n    system-prompt-text: the per-model prompt\n")
	if _, err := apply("system-prompt-models", ""); err != nil {
		t.Fatalf("apply system-prompt-models: %v", err)
	}
	if spec.SystemPrompt != "the per-model prompt" {
		t.Errorf("RebindSpec.SystemPrompt = %q, want the per-model entry to win", spec.SystemPrompt)
	}

	// Validate-then-commit: a block the file cannot express never displaces a prompt that works.
	writeSettingsFixture(t, path, "system-prompt-text: both\nsystem-prompt-file: both.md\n")
	if _, err := apply("system-prompt-file", "both.md"); err == nil {
		t.Fatal("apply of a contradictory block: want the refusal, got none")
	}
	if _, err := apply("context-window", "0"); err != nil {
		t.Fatalf("re-drive after the refusal: %v", err)
	}
	if spec.SystemPrompt != "the per-model prompt" {
		t.Errorf("RebindSpec.SystemPrompt = %q, want the last GOOD block still installed", spec.SystemPrompt)
	}
}

// A search endpoint is a tool's configuration, not a change of WHICH tools exist — so while
// web_search is registered (the ordinary case: the built-in set always carries it) the apply is a
// write on the tool the registry already holds. The engine hears nothing, which is what lets the
// endpoint move mid-run.
func TestApplySettingWebSearchEndpointMovesTheRegisteredTool(t *testing.T) {
	t.Parallel()
	registry := tools.NewDefaultRegistryWithHost(t.TempDir(), tools.HostTools{})
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = newLiveTools(registry, toolSetSpec{},
		func(toolSetSpec) *apogee.ToolRegistry { return apogee.NewToolRegistry() })
	apply := applySettingFor(applier)

	if _, err := apply("web-search-endpoint", "https://search.example.com/s"); err != nil {
		t.Fatalf("apply web-search-endpoint: %v", err)
	}
	found, ok := registry.Lookup("web_search")
	if !ok {
		t.Fatal("web_search left the registry; the endpoint move must not rebuild the set")
	}
	if _, ok := found.(*tools.WebSearch); !ok {
		t.Fatalf("web_search is a %T; the registry must still hold the tool that was re-pointed", found)
	}
	if spy.drove() != 0 {
		t.Errorf("re-pointing a registered tool drove the engine: %+v", spy)
	}
}

// The swap door is the OTHER case: a set with no web_search to re-point cannot answer the edit in
// place, so the whole set is rebuilt and handed to the engine (ADR 0037 binding F). The rebuilt set
// becomes the live one, which is what makes the NEXT edit an in-place move again — a root still
// looking up tools in the swapped-out registry would be re-pointing an object nothing dispatches to.
func TestApplySettingWebSearchEndpointSwapsWhenTheToolIsAbsent(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	var built []string
	spy := &applySettingSpy{}
	live := newLiveTools(apogee.NewToolRegistry(), toolSetSpec{},
		func(spec toolSetSpec) *apogee.ToolRegistry {
			built = append(built, spec.endpoint)
			return tools.NewDefaultRegistryWithHost(workspace,
				tools.HostTools{WebSearchEndpoint: spec.endpoint, Disabled: spec.disabled})
		})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = live
	apply := applySettingFor(applier)

	if _, err := apply("web-search-endpoint", "https://first.example.com/s"); err != nil {
		t.Fatalf("apply web-search-endpoint: %v", err)
	}
	if want := []string{"https://first.example.com/s"}; !slices.Equal(built, want) {
		t.Fatalf("rebuilds = %v, want %v", built, want)
	}
	if len(spy.swaps) != 1 {
		t.Fatalf("SwapTools calls = %d, want 1: an absent tool is a set-level change", len(spy.swaps))
	}
	if _, ok := spy.swaps[0].Lookup("web_search"); !ok {
		t.Error("the swapped-in registry has no web_search; the rebuild must carry the tool the edit is about")
	}

	// The second edit finds web_search in the set the first one installed, so it moves in place.
	if _, err := apply("web-search-endpoint", "https://second.example.com/s"); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if len(built) != 1 || len(spy.swaps) != 1 {
		t.Fatalf("the second edit rebuilt again (rebuilds %v, swaps %d); the live set must be the swapped-in one", built, len(spy.swaps))
	}
}

// SwapTools is idle-only, so a run in flight refuses it. The refusal is REPORTED — the row renders it
// over a value the file already carries (binding A) — and the session stays on the set it had, which
// is what makes re-committing the edit a retry rather than a second half-application.
func TestApplySettingWebSearchSwapRefusalKeepsTheOldSet(t *testing.T) {
	t.Parallel()
	old := apogee.NewToolRegistry()
	spy := &applySettingSpy{swapErr: errors.New("input pending: the tool set can only be swapped between runs")}
	live := newLiveTools(old, toolSetSpec{}, func(spec toolSetSpec) *apogee.ToolRegistry {
		return tools.NewDefaultRegistryWithHost(t.TempDir(),
			tools.HostTools{WebSearchEndpoint: spec.endpoint, Disabled: spec.disabled})
	})
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = live
	apply := applySettingFor(applier)

	if _, err := apply("web-search-endpoint", "off"); err == nil {
		t.Fatal("apply web-search-endpoint: want the engine's refusal, got none")
	}
	if live.current != old {
		t.Error("a refused swap still became the live set; the session must keep the tools it had")
	}
}

// An EMPTY value is the pane's way of saying the file no longer SETS a key — what a reset of a key
// whose default is unset dispatches — and every such key has to answer it with the built-in default a
// fresh start would have resolved, not with a refusal and not by standing still. Three of the six are
// driven here; the `system-prompt-` pair re-read the file itself (their own tests above) and
// `present.host` takes the identical path present.command does.
func TestApplySettingOnAnEmptyValueResolvesTheBuiltInDefault(t *testing.T) {
	t.Parallel()

	// The endpoint the live set is built from goes back to the one a start-up with no key builds from
	// (`tools.HostTools{}`), which is what resolves to the built-in provider — while the tool itself is
	// re-pointed in place, so clearing the key is no more a set-level change than moving it was.
	t.Run("web-search-endpoint", func(t *testing.T) {
		t.Parallel()
		workspace := t.TempDir()
		registry := tools.NewDefaultRegistryWithHost(workspace,
			tools.HostTools{WebSearchEndpoint: "https://search.example.com/s"})
		spy := &applySettingSpy{}
		live := newLiveTools(registry, toolSetSpec{endpoint: "https://search.example.com/s"},
			func(toolSetSpec) *apogee.ToolRegistry { return apogee.NewToolRegistry() })

		applier := fakeApplier(t)
		applier.engine = spy
		applier.tools = live
		if _, err := applySettingFor(applier)("web-search-endpoint", ""); err != nil {
			t.Fatalf("apply web-search-endpoint on an empty value: %v", err)
		}
		if got := live.built().endpoint; got != "" {
			t.Errorf("the live set is built from %q; want the empty endpoint a fresh start with no key resolves", got)
		}
		if _, ok := registry.Lookup("web_search"); !ok {
			t.Error("web_search left the registry; clearing the endpoint re-points the tool it already holds")
		}
		if spy.drove() != 0 {
			t.Errorf("clearing the endpoint drove the engine: %+v", spy)
		}

		// And where there is no tool to re-point, the rebuild is handed exactly what start-up hands it
		// when the key is absent, rather than the endpoint the session happened to launch on.
		var built []string
		bare := newLiveTools(apogee.NewToolRegistry(), toolSetSpec{endpoint: "https://search.example.com/s"},
			func(spec toolSetSpec) *apogee.ToolRegistry {
				built = append(built, spec.endpoint)
				return tools.NewDefaultRegistryWithHost(workspace,
					tools.HostTools{WebSearchEndpoint: spec.endpoint, Disabled: spec.disabled})
			})
		bareApplier := fakeApplier(t)
		bareApplier.tools = bare
		if _, err := applySettingFor(bareApplier)("web-search-endpoint", ""); err != nil {
			t.Fatalf("apply web-search-endpoint on a set with no web_search: %v", err)
		}
		if want := []string{""}; !slices.Equal(built, want) {
			t.Errorf("rebuilds = %q, want %q", built, want)
		}
	})

	// `editor` answers an emptied key the way it answers every other value: success with nothing to do.
	// The ladder reads the key off a FRESH projection of the file each time an external edit starts, so
	// a removed line is already the $VISUAL/$EDITOR/OS-opener ladder of ADR 0041 by the time the next ⏎
	// asks — and the default refusal would have reported a failure over a change already in force.
	t.Run("editor", func(t *testing.T) {
		t.Parallel()
		spy := &applySettingSpy{}
		applier := fakeApplier(t)
		applier.engine = spy
		note, err := applySettingFor(applier)("editor", "")
		if err != nil {
			t.Fatalf("apply editor on an empty value: %v", err)
		}
		if note != "" {
			t.Errorf("note = %q, want none: the write itself is the whole of the apply", note)
		}
		if spy.drove() != 0 {
			t.Errorf("clearing editor drove an engine seam: %+v", spy)
		}
	})

	// The ladder is rebuilt from a block with the field CLEARED, which is the block a fresh start
	// resolves from a file that does not set the key: rung 1 goes back to resolving the OS opener.
	t.Run("present.command", func(t *testing.T) {
		t.Parallel()
		var installed []tui.Presentation
		live := newLivePresentation(
			config.PresentSettings{AutoOpen: true, Command: "zed {path}"}, t.TempDir(), "darwin",
			func(string) string { return "" }, // no SSH: a local session, so rung 1 is wired
			func(p tui.Presentation) { installed = append(installed, p) })

		applier := fakeApplier(t)
		applier.present = live
		if _, err := applySettingFor(applier)("present.command", ""); err != nil {
			t.Fatalf("apply present.command on an empty value: %v", err)
		}
		if len(installed) != 2 || installed[1].Opener == nil {
			t.Fatalf("installed ladders = %+v; want the rebuilt one to still carry the opener", installed)
		}
		if got := installed[1].Opener.CommandOverride; got != "" {
			t.Errorf("the opener still overrides with %q; want none — the OS opener a fresh start wires", got)
		}
	})
}

// The seven int rows take the same empty value the same way, end to end through applySettingFor: an
// emptied `context-window`, `working-window`, `delegate-max-steps`, `delegate-fanout-rounds`,
// `delegate-max-depth`, `delegate-max-tokens` or `re-stream-budget` is landed as the row's own Default (landSetting) and mirrored onto the holder
// — so a session that launched with a pin or a bound reads the built-in a fresh start without the
// key would, rather than standing on the number it launched with. Whitespace is the same empty
// value. The two window keys ride the rebind, which is silent while nothing is bound
// (TestApplySettingRideIsSilentBeforeAServerIsBound), so the applier is composed for the ride.
func TestApplySettingOnAnEmptyIntValueLandsTheRowDefault(t *testing.T) {
	t.Parallel()
	rows := []struct {
		key  string
		read func(config.Options) int
	}{
		{key: "context-window", read: func(o config.Options) int { return o.ContextWindow }},
		{key: "working-window", read: func(o config.Options) int { return o.WorkingWindow }},
		{key: "delegate-max-steps", read: func(o config.Options) int { return o.DelegateMaxSteps }},
		{key: "delegate-fanout-rounds", read: func(o config.Options) int { return o.DelegateFanOutRounds }},
		{key: "delegate-max-depth", read: func(o config.Options) int { return o.DelegateMaxDepth }},
		{key: "delegate-max-tokens", read: func(o config.Options) int { return o.DelegateMaxTokens }},
		{key: "re-stream-budget", read: func(o config.Options) int { return o.RestreamBudget }},
	}
	for _, row := range rows {
		for _, value := range []string{"", "  "} {
			t.Run(fmt.Sprintf("%s %q", row.key, value), func(t *testing.T) {
				t.Parallel()
				entry, ok := config.LookupKey(row.key)
				if !ok {
					t.Fatalf("no registry row for %s", row.key)
				}
				want, err := strconv.Atoi(entry.Default)
				if err != nil {
					t.Fatalf("%s Default %q is not an int: %v", row.key, entry.Default, err)
				}
				// Seeded off every row's Default, so a landed Default is a MOVE the read can see.
				live := newLiveSettings(config.Options{
					ContextWindow: 4096, WorkingWindow: 8192,
					DelegateMaxSteps: 7, DelegateFanOutRounds: 9, DelegateMaxDepth: 3, DelegateMaxTokens: 5000,
					RestreamBudget: 1,
				}, config.ProjectOffer{})
				if got := row.read(live.options()); got == want {
					t.Fatalf("%s seeded at its Default %d; the seed must differ for the landing to show", row.key, got)
				}
				spy := &applySettingSpy{}
				probe := &rebindProbe{}
				applier := fakeApplier(t)
				applier.engine = spy
				applier.live = live
				applier.binding = func() upstreamBinding { return upstreamBinding{} }
				applier.rebind = probe.rebind
				apply := applySettingFor(applier)

				note, err := apply(row.key, value)

				if err != nil || note != "" {
					t.Fatalf("apply %s %q = (%q, %v), want a silent success", row.key, value, note, err)
				}
				if got := row.read(live.options()); got != want {
					t.Errorf("%s = %d after the empty apply, want the row's Default %d", row.key, got, want)
				}
				if row.key == "context-window" && live.pin() != want {
					t.Errorf("pin = %d, want the row's Default %d", live.pin(), want)
				}
				if spy.drove() != 0 {
					t.Errorf("clearing %s drove an anytime-safe mutator: %+v", row.key, spy)
				}
				if len(probe.calls) != 0 {
					t.Errorf("rebind drives = %+v, want none: nothing is bound to rebind", probe.calls)
				}
			})
		}
	}
}

// The headline of ADR 0037 decision 6, per server (ADR 0109): a committed `mcp-servers:` edit is
// REQUESTED on its caller and dialled off it. Once the dial is taken in, the whole tool registry is
// rebuilt around what the added server advertises and handed to the engine, and only then is the
// removed server's session closed — so at no instant is the session without the tools of one set or
// the other.
func TestApplySettingMCPReconnectSwapsTheToolsAndClosesTheOldSessions(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)

	old := &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "gone__echo"}}}
	next := &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "docs__search"}}}
	var dialled [][]mcp.ServerConfig
	fixture := newMCPFixture(old, "https://search.example.com/s", func(servers []mcp.ServerConfig) (mcpSession, error) {
		dialled = append(dialled, servers)
		return next, nil
	})
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path
	apply := applySettingFor(applier)

	note, err := apply("mcp-servers", "1 server")
	if err != nil || note != "" || !fixture.set.isDialQueued() {
		t.Fatalf("apply mcp-servers = (%q, %v), dial queued %t; want (\"\", nil) and a queued dial: the dial runs off the caller",
			note, err, fixture.set.isDialQueued())
	}
	if _, err := drainMCP(t, fixture.set, fixture.tools, spy); err != nil {
		t.Fatalf("drain: %v", err)
	}

	if len(dialled) != 1 || len(dialled[0]) != 1 {
		t.Fatalf("dialled = %+v, want exactly one dial of one server", dialled)
	}
	if got := dialled[0][0]; got.Name != "docs" || got.Transport != mcp.TransportStreamableHTTP ||
		got.Endpoint != "https://mcp.example.com/" {
		t.Fatalf("dialled %+v, want the file's own block (docs, streamable-http, mcp.example.com)", got)
	}
	if len(spy.swaps) != 1 {
		t.Fatalf("SwapTools calls = %d, want 1: another server's tools are a change of the SET", len(spy.swaps))
	}
	if _, ok := spy.swaps[0].Lookup("docs__search"); !ok {
		t.Error("the swapped-in registry has none of the new server's tools")
	}
	if _, ok := spy.swaps[0].Lookup("gone__echo"); ok {
		t.Error("the swapped-in registry still carries the old server's tools")
	}
	if !old.isClosed() {
		t.Error("the old sessions are still open; a reconnect that landed leaves no orphan behind it")
	}
	if next.isClosed() {
		t.Error("the sessions the session is now running on were torn down")
	}
	if endpoints := []string{"https://search.example.com/s"}; !slices.Equal(fixture.built, endpoints) {
		t.Errorf("rebuilds = %v, want %v: a rebuild carries the endpoint the session is on", fixture.built, endpoints)
	}
}

// Applying `mcp-servers:` records the request and dials nothing on its caller: a connect that would
// block is never entered during the apply, and the dial waits as one job for its taker.
func TestApplySettingMCPServersRecordsADialWithoutDialling(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)

	var entered atomic.Bool
	fixture := newMCPFixtureDialling(nil, "", func(ctx context.Context, _ mcp.ServerConfig, _, _ []string) (mcpSession, error) {
		entered.Store(true)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	applier := fakeApplier(t)
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path

	note, err := applySettingFor(applier)("mcp-servers", "1 server")

	if err != nil || note != "" || !fixture.set.isDialQueued() {
		t.Fatalf("apply mcp-servers = (%q, %v), dial queued %t; want (\"\", nil) and a queued dial",
			note, err, fixture.set.isDialQueued())
	}
	if entered.Load() {
		t.Error("the apply entered connect on its caller")
	}
	if got := jobServers(fixture.set.takeWork()); !slices.Equal(got, []string{"docs"}) {
		t.Errorf("queued dials = %v, want one of docs", got)
	}
}

// A request that only removes a server queues no dial, so the row has nothing in progress to say:
// the note is empty, and the removed server's tools leave at the next commit.
func TestApplySettingMCPServersRemovalOnlyNotesNothing(t *testing.T) {
	t.Parallel()
	fixture := newMCPFixture(&fakeMCPSession{}, "", func([]mcp.ServerConfig) (mcpSession, error) {
		return &fakeMCPSession{}, nil
	})
	applier := fakeApplier(t)
	applier.tools = fixture.tools
	applier.mcp = fixture.set

	note, err := applySettingFor(applier)("mcp-servers", "none")

	if err != nil || note != "" {
		t.Fatalf("apply mcp-servers = (%q, %v), want a silent request", note, err)
	}
	if jobs := fixture.set.takeWork(); len(jobs) != 0 {
		t.Errorf("queued dials = %v, want none for a removal", jobServers(jobs))
	}
	if !fixture.set.wantsRebuild() {
		t.Error("the removal wants no commit; the seed's tools would never leave the registry")
	}
}

// mcpTwoServersFixture is mcpServersFixture plus a wiki server, and mcpThreeServersFixture that plus
// a news server: the sets a retry test moves between.
const (
	mcpTwoServersFixture = mcpServersFixture +
		"  - name: wiki\n" +
		"    transport: streamable-http\n" +
		"    endpoint: https://wiki.example.com/\n"
	mcpThreeServersFixture = mcpTwoServersFixture +
		"  - name: news\n" +
		"    transport: streamable-http\n" +
		"    endpoint: https://news.example.com/\n"
)

// mcpWikiFailsFixture is an applier over a file naming docs and wiki whose first request has been
// drained: docs answered and is live, wiki's dial failed. The file path is returned for the edit.
func mcpWikiFailsFixture(t *testing.T) (settingsApplier, *mcpFixture, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpTwoServersFixture)
	fixture := newMCPFixture(&fakeMCPSession{}, "", func(servers []mcp.ServerConfig) (mcpSession, error) {
		if servers[0].Name == "wiki" {
			return nil, errors.New("dial: connection refused")
		}
		return &fakeMCPSession{}, nil
	})
	applier := fakeApplier(t)
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path
	if _, err := applySettingFor(applier)("mcp-servers", "2 servers"); err != nil {
		t.Fatalf("apply mcp-servers: %v", err)
	}
	if _, err := drainMCP(t, fixture.set, fixture.tools, applier.engine); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if !fixture.set.hasFailedDial() {
		t.Fatal("wiki's dial did not fail; the fixture has nothing to retry")
	}
	return applier, fixture, path
}

// The row's own commit is the retry gesture (ADR 0109 decision 7): a changed round trip re-dials the
// failed server once beside the server it added, and leaves the untouched healthy one alone.
func TestApplySettingMCPServersRowCommitRetriesTheFailedServer(t *testing.T) {
	t.Parallel()
	applier, fixture, path := mcpWikiFailsFixture(t)
	writeSettingsFixture(t, path, mcpThreeServersFixture)
	applier.retryFailedMCP = true

	note, err := applySettingFor(applier)("mcp-servers", "3 servers")

	if err != nil || note != "" || !fixture.set.isDialQueued() {
		t.Fatalf("apply mcp-servers = (%q, %v), dial queued %t; want (\"\", nil) and a queued dial",
			note, err, fixture.set.isDialQueued())
	}
	if got, want := jobServers(fixture.set.takeWork()), []string{"wiki", "news"}; !slices.Equal(got, want) {
		t.Errorf("queued dials = %v, want %v: the failed server and the added one, never docs", got, want)
	}
}

// A watched save is never the retry gesture: with the failed server's config unchanged it queues no
// dial of it, whether the save moved nothing about MCP or added a server.
func TestApplySettingMCPServersWatchedSaveNeverRedialsAFailedServer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{name: "unchanged", body: mcpTwoServersFixture, want: []string{}},
		{name: "a server added", body: mcpThreeServersFixture, want: []string{"news"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			applier, fixture, path := mcpWikiFailsFixture(t)
			writeSettingsFixture(t, path, tc.body)

			if _, err := applySettingFor(applier)("mcp-servers", "servers"); err != nil {
				t.Fatalf("apply mcp-servers: %v", err)
			}

			if got := jobServers(fixture.set.takeWork()); !slices.Equal(got, tc.want) {
				t.Errorf("queued dials = %v, want %v: a watched save retried the failed wiki", got, tc.want)
			}
		})
	}
}

// mcpHostWiring is a rootWiring carrying only what its tui.MCPHost half reads — the MCP holder, the
// tool set and an engine — plus the config home the retry's re-read resolves.
func mcpHostWiring(t *testing.T, fixture *mcpFixture, engine *lateEngine, configHome string) *rootWiring {
	t.Helper()
	return &rootWiring{mcpSet: fixture.set, toolSet: fixture.tools, engine: engine, roots: stateRoots{config: configHome}}
}

// An unchanged `$EDITOR` round trip on the row, after a failed dial, is the retry: RetryFailedMCP
// answers that it queued a dial, and the drained work is exactly one dial, of the failed server.
func TestMCPUnchangedRoundTripRedialsOnlyTheFailedServer(t *testing.T) {
	t.Parallel()
	_, fixture, path := mcpWikiFailsFixture(t)
	var dialled []string
	fixture.set.connect = func(_ context.Context, server mcp.ServerConfig, _, _ []string) (mcpSession, error) {
		dialled = append(dialled, server.Name)
		return &fakeMCPSession{}, nil
	}
	w := mcpHostWiring(t, fixture, &lateEngine{}, filepath.Dir(path))

	queued, err := w.RetryFailedMCP()

	if err != nil || !queued {
		t.Fatalf("RetryFailedMCP = (%t, %v), want (true, nil)", queued, err)
	}
	if _, err := drainMCP(t, fixture.set, fixture.tools, &applySettingSpy{}); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if !slices.Equal(dialled, []string{"wiki"}) {
		t.Errorf("dialled %v, want exactly one dial, of the failed wiki", dialled)
	}
}

// With no failed dial the same round trip is the no-op it has always been: nothing queued, no work.
func TestMCPUnchangedRoundTripWithNothingFailedDialsNothing(t *testing.T) {
	t.Parallel()
	fixture := newMCPFixture(&fakeMCPSession{}, "", func([]mcp.ServerConfig) (mcpSession, error) {
		return &fakeMCPSession{}, nil
	})
	w := mcpHostWiring(t, fixture, &lateEngine{}, t.TempDir())

	queued, err := w.RetryFailedMCP()

	if err != nil || queued {
		t.Errorf("RetryFailedMCP = (%t, %v), want a silent no-op", queued, err)
	}
	if dials, commit := w.TakeMCPWork(); len(dials) != 0 || commit {
		t.Errorf("TakeMCPWork = (%d dials, commit %t), want no work", len(dials), commit)
	}
}

// CommitMCP asks the engine first: an unbound engine refuses the swap, so nothing is rebuilt, the
// finished dial stays pending, and the one outcome is the refusal as the row's failure.
func TestMCPCommitRefusedByAnUnboundEngineRebuildsNothing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)
	fixture := newMCPFixture(&fakeMCPSession{}, "", func([]mcp.ServerConfig) (mcpSession, error) {
		return &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "docs__search"}}}, nil
	})
	applier := fakeApplier(t)
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path
	if _, err := applySettingFor(applier)("mcp-servers", "1 server"); err != nil {
		t.Fatalf("apply mcp-servers: %v", err)
	}
	w := mcpHostWiring(t, fixture, &lateEngine{}, t.TempDir())
	dials, _ := w.TakeMCPWork()
	for _, dial := range dials {
		dial(context.Background())
	}

	outcomes, pending := w.CommitMCP()

	if !pending {
		t.Error("CommitMCP landed a swap an unbound engine refuses")
	}
	want := []tui.MCPOutcome{{RowFailure: mcpReconnectFailed(errNoServerBound).Error()}}
	if !slices.Equal(outcomes, want) {
		t.Errorf("outcomes = %+v, want %+v", outcomes, want)
	}
	if len(fixture.built) != 0 {
		t.Errorf("rebuilds = %v, want none behind a refused swap", fixture.built)
	}
	if names := toolNames(fixture.set.tools()); slices.Contains(names, "docs__search") {
		t.Errorf("live MCP tools = %v, want the dialled server still pending", names)
	}
}

// A rebuild is the whole set, so it has to be the set as the session is configured NOW — otherwise a
// reconnect would quietly revert a web-search endpoint edited an hour earlier, which is a key nobody
// touched being changed by a key somebody did.
func TestMCPReconnectRebuildsWithTheEndpointTheSessionIsOn(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)

	fixture := newMCPFixture(&fakeMCPSession{}, "https://launch.example.com/s", func([]mcp.ServerConfig) (mcpSession, error) {
		return &fakeMCPSession{}, nil
	})
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path
	apply := applySettingFor(applier)

	// The fixture's registry has no web_search to re-point, so the endpoint edit goes through the
	// swap door — and the endpoint it installed is what the reconnect must build the next set from.
	if _, err := apply("web-search-endpoint", "https://moved.example.com/s"); err != nil {
		t.Fatalf("apply web-search-endpoint: %v", err)
	}
	if _, err := apply("mcp-servers", "1 server"); err != nil {
		t.Fatalf("apply mcp-servers: %v", err)
	}
	if _, err := drainMCP(t, fixture.set, fixture.tools, spy); err != nil {
		t.Fatalf("drain: %v", err)
	}
	want := []string{"https://moved.example.com/s", "https://moved.example.com/s"}
	if !slices.Equal(fixture.built, want) {
		t.Errorf("rebuilds = %v, want %v — the reconnect rebuilt from the startup endpoint", fixture.built, want)
	}
}

// A changed server that cannot be reached costs the session nothing: its re-dial fails before
// anything has moved, the session it is using stays open, and the commit names the server and why.
func TestApplySettingMCPReconnectKeepsTheOldSessionsWhenTheDialFails(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)

	// docs is live on a config the file no longer matches, so the request re-dials it.
	old := &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "serving__echo"}}}
	fixture := newMCPFixtureWith([]mcpEntry{{config: mcp.ServerConfig{Name: "docs"}, session: old}}, "", func([]mcp.ServerConfig) (mcpSession, error) {
		return nil, errors.New("mcp: connect to server \"docs\": dial: connection refused")
	})
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path
	apply := applySettingFor(applier)

	if _, err := apply("mcp-servers", "1 server"); err != nil {
		t.Fatalf("apply mcp-servers: %v", err)
	}
	outcomes, err := drainMCP(t, fixture.set, fixture.tools, spy)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}

	failure := mcpRowFailures(outcomes)
	if failure == nil {
		t.Fatal("the commit reported no failure for a dial that failed")
	}
	if want := `docs: connect to server "docs": dial: connection refused`; failure.Error() != want {
		t.Errorf("row failure = %q, want %q", failure, want)
	}
	if old.isClosed() {
		t.Error("the session that is still serving was torn down by a reconnect that never happened")
	}
	if spy.drove() != 0 || len(fixture.built) != 0 {
		t.Errorf("a failed dial still moved the tool set (swaps %d, rebuilds %v)", len(spy.swaps), fixture.built)
	}
	if names := toolNames(fixture.set.tools()); !slices.Equal(names, []string{"serving__echo"}) {
		t.Errorf("live MCP tools = %v, want the old set still installed", names)
	}
}

// The other failure is the engine's: SwapTools is idle-only. The request no longer asks the engine
// first (ADR 0109 decision 3) — the dial runs at once, mid-Turn included — so the server is dialled,
// and the swap the commit then asks for is refused: the result stays pending for the next idle
// point, and the session keeps the connections and the tools it had.
func TestApplySettingMCPReconnectKeepsEverythingWhenTheEngineIsBusy(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)

	// docs is live on a config the file no longer matches, so the request re-dials it; a REMOVED
	// server would be closed at the request itself (ADR 0109), whatever the engine says.
	old := &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "serving__echo"}}}
	dials := 0
	fixture := newMCPFixtureWith([]mcpEntry{{config: mcp.ServerConfig{Name: "docs"}, session: old}}, "", func([]mcp.ServerConfig) (mcpSession, error) {
		dials++
		return &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "docs__search"}}}, nil
	})
	spy := &applySettingSpy{swapErr: errors.New("input pending: the tool set can only be swapped between runs")}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path
	apply := applySettingFor(applier)

	if _, err := apply("mcp-servers", "1 server"); err != nil {
		t.Fatalf("apply mcp-servers: %v", err)
	}
	_, err := drainMCP(t, fixture.set, fixture.tools, spy)

	if _, isPending := errors.AsType[mcpPendingError](err); !isPending {
		t.Errorf("commit err = %v, want the engine's refusal with the result still pending", err)
	}
	if dials != 1 {
		t.Errorf("the request dialled %d time(s), want once: the dial does not wait for the engine", dials)
	}
	if old.isClosed() {
		t.Error("a refused swap tore down the sessions the run is still using")
	}
	if names := toolNames(fixture.set.tools()); !slices.Equal(names, []string{"serving__echo"}) {
		t.Errorf("live MCP tools = %v, want the holder still on the set that is serving", names)
	}
}

// The url-safety row's MCP clause is composed by mcpNoteFor, and the `mcp ` it prepends is the row's
// own label for whose subsystem is speaking — not part of the error. internal/mcp words the refusals
// it owns with an `mcp: server "<name>":` lead of its own (ratified wording, not this side's to
// re-write), so a clause that pasted the label on unconditionally stuttered the word at the reader:
// `; mcp mcp: server "docs": …` for a refusal carried straight, and `; mcp reconnect failed: mcp:
// server "docs": …` once mcpReconnectFailed had composed it. One label, at the front — and the
// spelling of every error that never carried internal/mcp's own is unchanged to the byte.
func TestMCPNoteForDoesNotDoubleTheLabel(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "a refusal internal/mcp labelled is carried once",
			err: errors.New(`mcp: server "proxied": security: url blocked by url-safety: ` +
				"the configured egress proxy is not a usable URL"),
			want: `; mcp server "proxied": security: url blocked by url-safety: ` +
				"the configured egress proxy is not a usable URL",
		},
		{
			name: "the reconnect sentence carries a labelled refusal once",
			err: mcpReconnectFailed(errors.New(`mcp: server "proxied": security: url blocked by ` +
				"url-safety: the configured egress proxy is not a usable URL")),
			want: `; mcp reconnect failed: server "proxied": security: url blocked by url-safety: ` +
				"the configured egress proxy is not a usable URL — previous connections kept",
		},
		{
			name: "the reconnect sentence around an unlabelled error is unchanged",
			err:  mcpReconnectFailed(errors.New("dial: connection refused")),
			want: "; mcp reconnect failed: dial: connection refused — previous connections kept",
		},
		{
			name: "an unlabelled error still gets the row's label",
			err:  errors.New("config.yaml no longer parses"),
			want: "; mcp config.yaml no longer parses",
		},
		{
			name: "a label-shaped word that is not the label is left alone",
			err:  errors.New("mcpd: server is gone"),
			want: "; mcp mcpd: server is gone",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := mcpNoteFor(tc.err); got != tc.want {
				t.Errorf("mcpNoteFor(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

// The row itself, end to end, against a refusal internal/mcp really produced rather than a copy of
// its wording: the file names a server the dial cannot build a transport for, the operator closes the
// host the OTHER server sits on, and the re-admission that follows dials what is left and fails. What
// the human reads on the `url-safety:` row, and the note the dial's commit answers, are asserted
// whole, because the defect this pins is a property of the composed sentences and of nothing smaller
// — the helper reads correctly in isolation either way. docs is live on its configured endpoint; the
// broken server is new to the session, so the readmit request dials it and its note is the
// connect-failed sentence; docs is denied, so it is never dialled.
func TestApplySettingURLSafetyRowCarriesTheMCPLabelOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	// A second block with no `transport:` — admitted by the host lists (they gate endpoints, and it
	// names none) and refused by the dial, which is what puts internal/mcp's own sentence on the row.
	writeSettingsFixture(t, path, mcpServersFixture+"  - name: broken\n")

	workspace := t.TempDir()
	home := t.TempDir()
	old := &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "docs__echo"}}}
	docs := mcpEntry{config: resolvedMCPServer(t, path, "docs"), session: old}
	fixture := newMCPFixtureWith([]mcpEntry{docs}, "", func(servers []mcp.ServerConfig) (mcpSession, error) {
		// The production recipe (wire_live.go): the file's blocks, this session's guard, the real client.
		return mcp.ConnectWith(context.Background(), liveMCPHost(home), servers, mcpGuard(nil, nil), workspace)
	})
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path
	apply := applySettingFor(applier)

	// Closing the docs host closes docs on the keystroke; the readmit request then dials broken, the
	// one server the holder never knew, which fails on the block behind it and says so in one sentence.
	note, err := apply("url-safety.deny-hosts", "[mcp.example.com]")
	if err != nil {
		t.Fatalf("apply url-safety.deny-hosts: %v — the MCP half of this row cannot fail it", err)
	}
	if want := toolRosterNote + "; mcp server docs disconnected — its endpoint is denied"; note != want {
		t.Errorf("row note = %q, want %q", note, want)
	}
	outcomes, err := drainMCP(t, fixture.set, fixture.tools, spy)
	if err != nil {
		t.Fatalf("drain the re-admission's dial: %v", err)
	}
	if len(outcomes) != 1 {
		t.Fatalf("outcomes = %+v, want one: broken's dial (docs is denied and never dialled)", outcomes)
	}
	if want := `mcp connect failed: broken: server "broken" has no transport configured`; outcomes[0].note != want {
		t.Errorf("broken's note = %q, want %q", outcomes[0].note, want)
	}
	for _, said := range []string{note, outcomes[0].note} {
		if strings.Contains(said, mcpErrorPrefix) {
			t.Errorf("%q: internal/mcp's own label reached the human under the row's", said)
		}
	}
	if fixture.set.session("broken") != nil {
		t.Error("the server whose first dial failed holds a live entry; it stays absent")
	}
}

// Dropping the label is a RENDERING change and must stay one: mcpReconnectFailed still wraps, so a
// caller matching what internal/mcp wrapped — the sentinel item 20 of the sweep put on the
// unusable-proxy refusal — reaches it through the reconnect sentence exactly as it did when that
// sentence was an fmt.Errorf with %w.
func TestMCPReconnectFailedKeepsTheErrorInTheChain(t *testing.T) {
	t.Parallel()
	refusal := fmt.Errorf("mcp: server %q: %w: the configured egress proxy is not a usable URL",
		"proxied", security.ErrURLBlocked)
	wrapped := mcpReconnectFailed(refusal)
	if !errors.Is(wrapped, security.ErrURLBlocked) {
		t.Errorf("errors.Is(%v, ErrURLBlocked) = false; de-labelling the sentence broke the chain", wrapped)
	}
	if !errors.Is(wrapped, refusal) {
		t.Errorf("errors.Is(%v, the refusal) = false; the carried error is no longer reachable", wrapped)
	}
}

// `use-project-skills` moves WHICH dirs are skill sources, so the apply re-points the shared Provider
// and re-scans: the flag is not something a catalogue already loaded can answer. One Provider feeds
// the loop and the "/" menu (ADR 0032), so both see the same set the moment the edit lands.
func TestApplySettingUseProjectSkillsRescansTheSources(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	roots, err := resolveRoots(t.TempDir(), workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	writeSkillFixture(t, filepath.Join(workspace, "skills", "project-only"),
		"---\nid: project-only\nsummary: from the bare project folder\n---\nbody")

	provider := skills.NewProvider(skills.Sources{
		Home:             roots.config,
		Workspace:        roots.workspace,
		UseProjectSkills: true,
	})
	if _, ok := provider.Get("project-only"); !ok {
		t.Fatal("the fixture skill is not discovered with the flag on; the test proves nothing")
	}
	applier := fakeApplier(t)
	applier.skills = provider
	applier.roots = roots
	apply := applySettingFor(applier)

	if _, err := apply("use-project-skills", "false"); err != nil {
		t.Fatalf("apply use-project-skills=false: %v", err)
	}
	if _, ok := provider.Get("project-only"); ok {
		t.Error("the project skill still resolves with the flag off; the re-scan did not happen")
	}

	if _, err := apply("use-project-skills", "true"); err != nil {
		t.Fatalf("apply use-project-skills=true: %v", err)
	}
	if _, ok := provider.Get("project-only"); !ok {
		t.Error("the project skill did not come back with the flag on again")
	}
}

// The two skill-source gates — `use-project-skills` and `use-shipped-skills` — are separate keys
// over ONE skills.Sources value, so each apply must leave the other exactly as it stands. An apply
// that recomposed the literal from the key in hand would zero its sibling: committing the project
// gate would silently switch the shipped skills off, and the reverse.
func TestApplySettingSkillGatesLeaveEachOtherAlone(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	roots, err := resolveRoots(t.TempDir(), workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	writeSkillFixture(t, filepath.Join(workspace, "skills", "project-only"),
		"---\nid: project-only\nsummary: from the bare project folder\n---\nbody")

	provider := skills.NewProvider(skills.Sources{
		Home:             roots.config,
		Workspace:        roots.workspace,
		UseProjectSkills: true,
		UseShippedSkills: true,
	})
	if _, ok := provider.Get("debugging"); !ok {
		t.Fatal("a shipped skill is missing with both gates on; the test proves nothing")
	}
	applier := fakeApplier(t)
	applier.skills = provider
	applier.roots = roots
	apply := applySettingFor(applier)

	if _, err := apply("use-project-skills", "false"); err != nil {
		t.Fatalf("apply use-project-skills=false: %v", err)
	}
	if !provider.Sources().UseShippedSkills {
		t.Error("a use-project-skills apply zeroed use-shipped-skills")
	}
	if _, ok := provider.Get("debugging"); !ok {
		t.Error("the shipped skills left the catalog when the project gate moved")
	}

	// The mirror of the pair above needs a live `true` to survive, so the project gate goes back on
	// before the shipped apply — otherwise the assertions below would read the `false` the previous
	// apply legitimately wrote and pass whether or not the shipped apply zeroed its sibling.
	if _, err := apply("use-project-skills", "true"); err != nil {
		t.Fatalf("apply use-project-skills=true: %v", err)
	}

	if _, err := apply("use-shipped-skills", "false"); err != nil {
		t.Fatalf("apply use-shipped-skills=false: %v", err)
	}
	if _, ok := provider.Get("debugging"); ok {
		t.Error("a shipped skill still resolves with use-shipped-skills off; the re-scan did not happen")
	}
	if !provider.Sources().UseProjectSkills {
		t.Error("a use-shipped-skills apply zeroed use-project-skills")
	}
	if _, ok := provider.Get("project-only"); !ok {
		t.Error("the project skills left the catalog when the shipped gate moved")
	}

	if _, err := apply("use-project-skills", "true"); err != nil {
		t.Fatalf("apply use-project-skills=true: %v", err)
	}
	if _, ok := provider.Get("project-only"); !ok {
		t.Error("the project skill did not come back with its own gate on again")
	}
	if _, ok := provider.Get("debugging"); ok {
		t.Error("a use-project-skills apply switched the shipped source back on")
	}
}

// A committed `present.` key rebuilds the ladder exactly as startup built it and re-installs it, so
// the presenter the engine captured walks the new rungs from the next presentation (ADR 0037). A
// value the block refuses changes nothing.
func TestApplySettingPresentRebuildsTheLadder(t *testing.T) {
	t.Parallel()
	var installed []tui.Presentation
	live := newLivePresentation(
		config.PresentSettings{AutoOpen: true}, t.TempDir(), "darwin",
		func(string) string { return "" }, // no SSH: a local session, so rungs 1/3
		func(p tui.Presentation) { installed = append(installed, p) })
	applier := fakeApplier(t)
	applier.present = live
	apply := applySettingFor(applier)

	if len(installed) != 1 || installed[0].Opener == nil {
		t.Fatalf("startup installed %+v; want one ladder carrying the opener", installed)
	}

	if _, err := apply("present.command", "zed {path}"); err != nil {
		t.Fatalf("apply present.command: %v", err)
	}
	if len(installed) != 2 || installed[1].Opener == nil || installed[1].Opener.CommandOverride != "zed {path}" {
		t.Fatalf("after present.command the ladder is %+v; want an opener carrying the override", installed)
	}

	if _, err := apply("present.auto-open", "false"); err != nil {
		t.Fatalf("apply present.auto-open: %v", err)
	}
	if len(installed) != 3 || installed[2].Opener != nil {
		t.Fatalf("after auto-open=false the ladder is %+v; want no opener at all", installed)
	}

	// The block's own validate, run before anything is installed: a port no server could bind is
	// refused here rather than deep inside the first presentation.
	for _, value := range []string{"not a number", "70000"} {
		if _, err := apply("present.port", value); err == nil {
			t.Errorf("present.port=%q was accepted; want the startup check's refusal", value)
		}
	}
	if len(installed) != 3 {
		t.Errorf("a refused value installed a ladder: %+v", installed[3:])
	}
}

// The doc server's listener follows its ADDRESS and nothing else (ADR 0037 binding D): an edit that
// leaves the address alone keeps the bound listener and every URL it issued, while a port change
// closes it — the URLs die with it — and the next presentation binds the new port.
func TestPresentPortEditRebindsTheDocServer(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	doc := filepath.Join(workspace, "report.html")
	if err := os.WriteFile(doc, []byte("<h1>report</h1>"), 0o600); err != nil {
		t.Fatalf("write doc: %v", err)
	}

	var installed []tui.Presentation
	live := newLivePresentation(
		config.PresentSettings{AutoOpen: true}, workspace, "linux",
		// An SSH session: remote, so the ladder wires rung 2 and advertises the server-side address.
		func(name string) string {
			if name == "SSH_CONNECTION" {
				return "10.0.0.1 51000 10.0.0.2 22"
			}
			return ""
		},
		func(p tui.Presentation) { installed = append(installed, p) })
	t.Cleanup(live.close)

	first := installed[0].Docs
	if first == nil {
		t.Fatal("a remote session wired no doc server; want rung 2")
	}
	url, err := first.Serve(doc)
	if err != nil {
		t.Fatalf("serve: %v", err)
	}

	// An edit that does not touch the address: the same server, still bound, still holding its grant.
	if err := live.apply("present.command", "zed {path}"); err != nil {
		t.Fatalf("apply present.command: %v", err)
	}
	if installed[1].Docs != first {
		t.Error("an unrelated edit displaced the doc server; want the bound listener and its URLs kept")
	}
	if _, err := first.Serve(doc); err != nil {
		t.Errorf("serve after an unrelated edit: %v; want the server still running", err)
	}

	port := freePort(t)
	if err := live.apply("present.port", strconv.Itoa(port)); err != nil {
		t.Fatalf("apply present.port: %v", err)
	}
	next := installed[2].Docs
	if next == nil || next == first {
		t.Fatalf("present.port installed %v; want a doc server on the new address", next)
	}
	if _, err := first.Serve(doc); err == nil {
		t.Errorf("the displaced server still serves %q; want it closed with the port change", url)
	}
	moved, err := next.Serve(doc)
	if err != nil {
		t.Fatalf("serve on the new port: %v", err)
	}
	if want := ":" + strconv.Itoa(port) + "/"; !strings.Contains(moved, want) {
		t.Errorf("URL = %q; want it served from %q", moved, want)
	}
}

// freePort reserves an ephemeral port, releases it, and returns it — a port the doc server can bind
// on its own without the test having to know one the machine happens to have free.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("release the reserved port: %v", err)
	}
	return port
}

// writeSkillFixture writes one SKILL.md into dir, the shape internal/skills discovers.
func writeSkillFixture(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
}

// The seam is wired at the composition root, over this run's resolved context-file names: without it
// the pane would persist and apply nothing, which is the Driver degrade and not what the binary
// composes (ADR 0031).
func TestRunRootWiresTheLiveApplySeam(t *testing.T) {
	t.Parallel()
	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "fake",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:         "ask-before",
		Workspace:    t.TempDir(),
		ConfigDir:    t.TempDir(),
		ContextFiles: []string{"AGENTS.md"},
	}
	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}
	if rec.opts.Settings == nil {
		t.Fatal("tui.Options.Settings is nil; the composition root did not wire the settings host")
	}
	if rec.opts.MCP == nil {
		t.Error("tui.Options.MCP is nil; the composition root did not wire the MCP host")
	}
	note, err := rec.opts.Settings.Apply("context-files.enable", "true", false)
	if err != nil {
		t.Fatalf("Settings.Apply: %v", err)
	}
	if note != contextFileNote {
		t.Errorf("note = %q, want %q", note, contextFileNote)
	}
	// The two keys whose seam is a live OBJECT rather than an engine call — the tool registry the
	// root holds and the shared skill Provider — so an unwired member would panic rather than
	// degrade, and this is where the wiring is proved.
	if _, err := rec.opts.Settings.Apply("web-search-endpoint", "off", false); err != nil {
		t.Errorf("Settings.Apply(web-search-endpoint): %v", err)
	}
	if _, err := rec.opts.Settings.Apply("use-project-skills", "false", false); err != nil {
		t.Errorf("Settings.Apply(use-project-skills): %v", err)
	}
	// And the third live object: the MCP connections. With no servers configured the request records
	// an empty set and queues nothing, which is a no-op the session cannot tell from the outside — but
	// an unwired holder would panic here rather than degrade quietly.
	if _, err := rec.opts.Settings.Apply("mcp-servers", "none", false); err != nil {
		t.Errorf("Settings.Apply(mcp-servers): %v", err)
	}
	// And the fourth: the `reactions:` row, whose swap reaches the Reaction Runner (ADR 0073) through
	// the engine's one generation door (ADR 0076 A8). It is asked for the ABSENCE of the dispatcher's
	// "cannot be applied" rather than for success, because runRoot has already returned here and
	// close() ends the Runner with everything else it opened: reaching a CLOSED Runner is the wiring
	// being right.
	if _, err := rec.opts.Settings.Apply("reactions", "none", false); err != nil &&
		strings.Contains(err.Error(), "cannot be applied") {
		t.Errorf("Settings.Apply(reactions): %v; the running binary's applier has no reactions row", err)
	}
	if _, err := rec.opts.Settings.Apply("model-profiles", "1 model profile", false); err != nil {
		t.Errorf("Settings.Apply(model-profiles): %v", err)
	}
	// `server` is the key with no dispatcher home BY DESIGN and permanently: its live apply is the
	// picker's own switch (ADR 0037 decision 4), so a value arriving here is a value nothing can do
	// anything with, and the refusal has to name it.
	if _, err := rec.opts.Settings.Apply("server", "anything", false); err == nil {
		t.Error("a key with no live seam applied silently; want a refusal naming it")
	}
}

// The anytime-safe mutators are REMEMBERED while the session has no engine and applied the moment one
// is constructed — the SetMode posture, for the same reason: the settings pane is open before a server
// is chosen (ADR 0036 decision 3), and an edit that persisted must not be the only half that happened.
// A key never moved here leaves the Agent on the seed its Config carried.
func TestLateEngineRemembersSettingsMovedBeforeTheBind(t *testing.T) {
	t.Parallel()
	e := newLateEngine(domain.ModeAskBefore, true)

	if err := e.SetReactions(apogee.Generation{Bypass: true}); err != nil {
		t.Fatalf("SetReactions: %v", err)
	}
	e.SetCompactionEnabled(false)
	e.SetPruneToolResults(false)
	e.SetContextFiles(true, []string{"AGENTS.md"})

	// Bypass rides the generation the holder remembers rather than a pointer of its own (ADR 0076
	// A8): one value carries where Bypass and all seven Floor guards stand, so a bind can never
	// install a shape no apply asked for.
	if e.pendingGeneration == nil || !e.pendingGeneration.Bypass {
		t.Errorf("pendingGeneration = %+v, want Bypass held for the bind", e.pendingGeneration)
	}
	if e.pendingCompaction == nil || *e.pendingCompaction {
		t.Errorf("pendingCompaction = %v, want false held for the bind", e.pendingCompaction)
	}
	if e.pendingPrune == nil || *e.pendingPrune {
		t.Errorf("pendingPrune = %v, want false held for the bind", e.pendingPrune)
	}
	if e.pendingContextFiles == nil || !e.pendingContextFiles.enable {
		t.Fatalf("pendingContextFiles = %+v, want the pair held for the bind", e.pendingContextFiles)
	}
	if want := []string{"AGENTS.md"}; !slices.Equal(e.pendingContextFiles.names, want) {
		t.Errorf("pending names = %v, want %v", e.pendingContextFiles.names, want)
	}

	// The model profile is remembered on the same terms, though its own door is idle-only: unbound
	// there is no Agent to refuse it, and a bind with no memory of the edit would install the dialect
	// the process started with — which is the "(next launch)" outcome ADR 0037 exists to abolish.
	if err := e.SetProfile(apogee.ModelProfile{ToolCallFormat: apogee.FormatMarkdownFenced}); err != nil {
		t.Fatalf("SetProfile while unbound: %v, want it held for the bind", err)
	}
	if e.pendingProfile == nil || e.pendingProfile.ToolCallFormat != apogee.FormatMarkdownFenced {
		t.Errorf("pendingProfile = %+v, want the edited dialect held for the bind", e.pendingProfile)
	}

	// A holder nothing moved holds nothing: the Agent is then constructed from its Config alone.
	fresh := newLateEngine(domain.ModeAskBefore, true)
	if fresh.pendingGeneration != nil || fresh.pendingCompaction != nil || fresh.pendingPrune != nil ||
		fresh.pendingContextFiles != nil || fresh.pendingProfile != nil {
		t.Errorf("a fresh holder already carries overrides: %+v", fresh)
	}
}

// The remembered profile is installed at the bind, and it is validated there — by the Agent, which is
// the only thing that can build a dialect's parsers. A profile this build cannot read makes the bind
// FAIL, exactly as a config carrying that profile at launch does, and the holder is left free to bind
// again once the human has fixed it: no Agent is ever installed reading replies in a language it
// does not have.
func TestLateEngineBindRefusesAProfileItCannotParse(t *testing.T) {
	t.Parallel()
	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	cfg := validCfg(t)

	if err := engine.SetProfile(apogee.ModelProfile{
		Thinking: apogee.ThinkingProfile{Style: "telepathy"},
	}); err != nil {
		t.Fatalf("SetProfile while unbound: %v", err)
	}
	if err := engine.Bind(cfg, apogee.New); err == nil {
		t.Fatal("Bind with an unreadable profile succeeded; want the dialect refused")
	}

	// Left free: the failed bind installed nothing, so a corrected profile still gets its session.
	if err := engine.SetProfile(apogee.ModelProfile{ToolCallFormat: apogee.FormatMarkdownFenced}); err != nil {
		t.Fatalf("SetProfile after the refused bind: %v", err)
	}
	if err := engine.Bind(cfg, apogee.New); err != nil {
		t.Fatalf("Bind after the refused one: %v, want the holder still free", err)
	}
}

// The `servers:` row's live apply reaches one thing the engine actually holds: the fan-out width of
// the server this session is on (ADR 0039 decision 2). A `parallel-agents:` edited in the pane is in
// force in the running session, like every other ADR 0037 key, rather than waiting for the next
// switch — and clearing it hands the width back to what the server itself advertised.
func TestApplySettingServersReResolvesTheParallelAgentsCap(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "config.yaml")
	write := func(pin string) {
		t.Helper()
		body := "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n" + pin
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}

	spy := &parallelAgentsSpy{}
	caps := newParallelAgentsCap(spy)
	caps.follow(config.ServerEntry{Name: "here", Endpoint: "http://127.0.0.1:1111", ParallelAgents: 2})
	caps.observe(6) // what this server's own beat reported, which the pin outranks

	applier := fakeApplier(t)
	applier.configPath = path
	applier.caps = caps
	apply := applySettingFor(applier)

	write("    parallel-agents: 5\n")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers: %v", err)
	}
	if spy.last() != 5 {
		t.Errorf("installed %v; want the edited pin 5 in force at once", spy.widths)
	}

	write("")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers with the pin removed: %v", err)
	}
	if spy.last() != 6 {
		t.Errorf("installed %v; want the observed 6 back once the pin is gone", spy.widths)
	}
}

// The `servers:` row's live apply reaches the bound entry's window pin as well as its fan-out width:
// a `context-window:` edited on the entry this session is ON is an ADR 0037 key like every other, so
// the latch the next rebind resolves against re-derives from the re-read list rather than keeping
// what the file said at the last move. Clearing it hands the window back to the top-level key.
func TestApplySettingServersReResolvesTheBoundEntrysContextWindow(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "config.yaml")
	write := func(pin string) {
		t.Helper()
		body := "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n" + pin
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}

	// The holder as a startup bind onto `here` leaves it: the entry's own 32,768 latched over the
	// top-level 16,384.
	live := newLiveSettings(config.Options{
		ContextWindow: 16384, HostAlias: "here",
		StartupEntry: config.ServerEntry{Name: "here", ContextWindow: 32768},
	}, config.ProjectOffer{})
	if got := live.window(); got != 32768 {
		t.Fatalf("the bound window = %d; want the startup entry's 32768", got)
	}
	applier := fakeApplier(t)
	applier.live = live
	applier.configPath = path
	apply := applySettingFor(applier)

	write("    context-window: 65536\n")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers: %v", err)
	}
	if _, pin, _ := live.rebindInputs(upstreamBinding{}); pin != 65536 {
		t.Errorf("the next rebind's pin = %d; want the edited 65536 — the latch went stale", pin)
	}

	write("")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers with the pin removed: %v", err)
	}
	if _, pin, _ := live.rebindInputs(upstreamBinding{}); pin != 16384 {
		t.Errorf("the next rebind's pin = %d; want the top-level 16384 back once the entry pins nothing", pin)
	}

	// A list that no longer names this session's server leaves the pin exactly where it was: the
	// file stopped describing the server, which is not the server changing.
	live.followEntry(config.ServerEntry{Name: "here", ContextWindow: 65536})
	if err := os.WriteFile(path, []byte("servers:\n  - name: elsewhere\n    endpoint: http://127.0.0.1:2222\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers naming another entry: %v", err)
	}
	if _, pin, _ := live.rebindInputs(upstreamBinding{}); pin != 65536 {
		t.Errorf("the next rebind's pin = %d; want the bound entry's 65536 kept", pin)
	}
}

// Re-deriving the latch is only half of an apply: a latch is read at the NEXT rebind, so an edited
// window would describe the session from whenever the next beat happens to drive one — seconds or
// minutes away — while the top-level `context-window:` key edited on the row above is in force the
// moment it commits. So a `servers:` edit that moves the bound entry's window rides the rebind too,
// through the same door and with the same result: the spec the engine is handed carries the edited
// number without a beat of its own. Clearing the entry's pin is the same act — the window it hands
// back to the top-level key is in force at once, not at the next observation.
func TestApplySettingServersRidesTheRebindForTheBoundEntrysWindow(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	path := filepath.Join(roots.config, "config.yaml")
	write := func(pin string) {
		t.Helper()
		body := "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n" + pin
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}

	// The holder as a startup bind onto `here` leaves it: the entry's own 32,768 over the top-level
	// 16,384, and a beat that has since reported what the server itself advertises.
	launchOpts := config.Options{
		ContextWindow: 16384, HostAlias: "here",
		StartupEntry: config.ServerEntry{Name: "here", ContextWindow: 32768},
	}
	live := newLiveSettings(launchOpts, config.ProjectOffer{})
	live.observe(131072, provider.EffortDialectNone)

	// The rebind closure the composition root wires: it re-resolves through the holder, so the spec
	// it builds is what the engine would be handed.
	var spec apogee.RebindSpec
	drives := 0
	rebind := func(model string, window int, dialect provider.EffortDialect) (tui.RebindResult, error) {
		drives++
		base, pinnedWindow, outputCap := live.rebindInputs(upstreamBinding{Model: model})
		got, _, err := rebindSpecFor(base, roots, model, window, pinnedWindow, outputCap)
		if err != nil {
			return tui.RebindResult{}, err
		}
		got.EffortDialect = dialect
		spec = got
		return tui.RebindResult{Model: got.Model, ContextWindow: got.MaxContextTokens}, nil
	}
	applier := fakeApplier(t)
	applier.live = live
	applier.rebind = rebind
	applier.configPath = path
	apply := applySettingFor(applier)

	write("    context-window: 65536\n")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers: %v", err)
	}
	if drives != 1 {
		t.Fatalf("rebind drives = %d, want 1: the edited window must not wait for the next beat", drives)
	}
	if spec.MaxContextTokens != 65536 {
		t.Errorf("RebindSpec.MaxContextTokens = %d; want the edited 65536 in force at once",
			spec.MaxContextTokens)
	}

	write("")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers with the pin removed: %v", err)
	}
	if drives != 2 {
		t.Fatalf("rebind drives = %d, want 2: dropping the pin moves the window as much as adding one", drives)
	}
	if spec.MaxContextTokens != 16384 {
		t.Errorf("RebindSpec.MaxContextTokens = %d; want the top-level 16384 back at once rather than "+
			"the observed 131072", spec.MaxContextTokens)
	}
}

// The other side of that ride: a `servers:` edit that leaves this session's window exactly where it
// was must not rebind for it. A rebind re-resolves every per-model binding, resets the token
// estimator and the compaction latch, and is idle-only — so driving one for an entry the session is
// not on would refuse mid-Exchange to install numbers nothing changed. The list still installs; only
// the ride is conditional, and the condition is the RESOLVED window rather than the entry's field.
func TestApplySettingServersDoesNotRebindForAnEditThatMovesNoWindow(t *testing.T) {
	t.Parallel()

	const bound = "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n"
	tests := []struct {
		name      string
		entryPin  int
		list      string
		wantNames []string
		wantPin   int
	}{
		{
			name:      "an edit to an entry this session is not on",
			entryPin:  32768,
			list:      bound + "    context-window: 32768\n  - name: elsewhere\n    endpoint: http://127.0.0.1:2222\n    context-window: 131072\n",
			wantNames: []string{"here", "elsewhere"},
			wantPin:   32768,
		},
		{
			name:      "another key on the bound entry's own block",
			entryPin:  32768,
			list:      bound + "    context-window: 32768\n    parallel-agents: 5\n",
			wantNames: []string{"here"},
			wantPin:   32768,
		},
		{
			name:      "a pin dropped onto a top-level key that already said the same",
			entryPin:  16384,
			list:      bound,
			wantNames: []string{"here"},
			wantPin:   16384,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.list), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			live := newLiveSettings(config.Options{
				ContextWindow: 16384, HostAlias: "here",
				StartupEntry: config.ServerEntry{Name: "here", ContextWindow: config.TokenCount(tt.entryPin)},
			}, config.ProjectOffer{})
			probe := &rebindProbe{}
			applier := fakeApplier(t)
			applier.live = live
			applier.rebind = probe.rebind
			applier.configPath = path
			apply := applySettingFor(applier)

			if _, err := apply("servers", ""); err != nil {
				t.Fatalf("apply servers: %v", err)
			}
			if len(probe.calls) != 0 {
				t.Errorf("rebind drives = %+v, want none: this edit moved no bound this session holds",
					probe.calls)
			}
			var names []string
			for _, e := range live.serverList() {
				names = append(names, e.Name)
			}
			if !slices.Equal(names, tt.wantNames) {
				t.Errorf("installed list = %v, want %v: the list applies whether or not a ride does",
					names, tt.wantNames)
			}
			if _, pin, _ := live.rebindInputs(upstreamBinding{}); pin != tt.wantPin {
				t.Errorf("the next rebind's pin = %d; want the unchanged %d", pin, tt.wantPin)
			}
		})
	}
}

// The reply ceiling beside that window is the other half of one ride, and it was the half that
// waited: `RebindSpec` carried no ceiling at all, so a `max-output-tokens:` edited on the bound entry
// re-derived a latch nothing read and reached the engine only at the next bind or `/server` move —
// while the window, edited in the same block of the same file, was in force the moment it committed.
// It rides now, on the same spec through the same door: the ceiling the engine states on the wire is
// the number the file says, without a beat of its own. Dropping the pin is the same act — the 0 the
// engine reads as "derive the cap from the reply budget again" is in force at once, which is why the
// spec's field is a pointer and this resolver always fills it in.
func TestApplySettingServersRidesTheRebindForTheBoundEntrysReplyCap(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	path := filepath.Join(roots.config, "config.yaml")
	write := func(pin string) {
		t.Helper()
		body := "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n" + pin
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}

	// The holder as a startup bind onto `here` leaves it: that entry's own 2,048-token ceiling, the
	// top-level window key, and a beat that has since reported what the server advertises.
	launchOpts := config.Options{
		ContextWindow: 16384, HostAlias: "here",
		StartupEntry: config.ServerEntry{Name: "here", MaxOutputTokens: 2048},
	}
	live := newLiveSettings(launchOpts, config.ProjectOffer{})
	live.observe(131072, provider.EffortDialectNone)

	// The rebind closure the composition root wires: it re-resolves through the holder, so the spec it
	// builds is what the engine would be handed.
	var spec apogee.RebindSpec
	drives := 0
	rebind := func(model string, window int, dialect provider.EffortDialect) (tui.RebindResult, error) {
		drives++
		base, pinnedWindow, outputCap := live.rebindInputs(upstreamBinding{Model: model})
		got, _, err := rebindSpecFor(base, roots, model, window, pinnedWindow, outputCap)
		if err != nil {
			return tui.RebindResult{}, err
		}
		got.EffortDialect = dialect
		spec = got
		return tui.RebindResult{Model: got.Model, ContextWindow: got.MaxContextTokens}, nil
	}
	applier := fakeApplier(t)
	applier.live = live
	applier.rebind = rebind
	applier.configPath = path
	apply := applySettingFor(applier)

	write("    max-output-tokens: 8192\n")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers: %v", err)
	}
	if drives != 1 {
		t.Fatalf("rebind drives = %d, want 1: the edited ceiling must not wait for the next bind", drives)
	}
	if spec.MaxOutputTokens == nil {
		t.Fatalf("RebindSpec.MaxOutputTokens is nil; want the edited ceiling stated on the spec")
	}
	if *spec.MaxOutputTokens != 8192 {
		t.Errorf("RebindSpec.MaxOutputTokens = %d; want the edited 8192 in force at once",
			*spec.MaxOutputTokens)
	}
	// The window is untouched throughout, which is what makes this the CAP's own arm of the ride
	// condition rather than the window's arm firing for it.
	if spec.MaxContextTokens != 16384 {
		t.Errorf("RebindSpec.MaxContextTokens = %d; want the unmoved top-level 16384", spec.MaxContextTokens)
	}

	write("")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers with the ceiling removed: %v", err)
	}
	if drives != 2 {
		t.Fatalf("rebind drives = %d, want 2: dropping the pin moves the ceiling as much as adding one", drives)
	}
	if spec.MaxOutputTokens == nil || *spec.MaxOutputTokens != 0 {
		t.Errorf("RebindSpec.MaxOutputTokens = %v; want the stated 0 that hands the ceiling back to the "+
			"engine's own derivation", spec.MaxOutputTokens)
	}
}

// And the other side of the cap's ride, the guard the window's own no-ride table states for the
// window: a `servers:` edit that leaves this session's ceiling exactly where it was must not rebind
// for it. The list still installs; only the ride is conditional, and the condition is the ceiling
// this session RESOLVES — which for the cap is the bound entry's own field, since ADR 0046 grew no
// top-level key to fall back to.
func TestApplySettingServersDoesNotRebindForACapEditThatMovesNothing(t *testing.T) {
	t.Parallel()

	const bound = "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n"
	tests := []struct {
		name     string
		entryCap int
		list     string
		wantCap  int
	}{
		{
			name:     "a ceiling edited on an entry this session is not on",
			entryCap: 2048,
			list: bound + "    max-output-tokens: 2048\n  - name: elsewhere\n" +
				"    endpoint: http://127.0.0.1:2222\n    max-output-tokens: 32768\n",
			wantCap: 2048,
		},
		{
			name:     "a ceiling restating the number already in force",
			entryCap: 2048,
			list:     bound + "    max-output-tokens: 2048\n",
			wantCap:  2048,
		},
		{
			name:     "an entry that pinned no ceiling and still pins none",
			entryCap: 0,
			list:     bound + "    parallel-agents: 5\n",
			wantCap:  0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.list), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			live := newLiveSettings(config.Options{
				HostAlias:    "here",
				StartupEntry: config.ServerEntry{Name: "here", MaxOutputTokens: config.WholeCount(tt.entryCap)},
			}, config.ProjectOffer{})
			probe := &rebindProbe{}
			applier := fakeApplier(t)
			applier.live = live
			applier.rebind = probe.rebind
			applier.configPath = path
			apply := applySettingFor(applier)

			if _, err := apply("servers", ""); err != nil {
				t.Fatalf("apply servers: %v", err)
			}
			if len(probe.calls) != 0 {
				t.Errorf("rebind drives = %+v, want none: this edit moved no bound this session holds",
					probe.calls)
			}
			if len(live.serverList()) == 0 {
				t.Error("the re-read list was not installed: the list applies whether or not a ride does")
			}
			if _, _, outputCap := live.rebindInputs(upstreamBinding{}); outputCap != tt.wantCap {
				t.Errorf("the next rebind's ceiling = %d; want the unchanged %d", outputCap, tt.wantCap)
			}
		})
	}
}

// The share that DIVIDES that window is the third bound the bound entry decides, and it was the last
// one still waiting: the re-read installed it on the latch, but `RebindSpec` carried no share, so a
// `response-reserve:` edited on the entry this session is on reached the engine only at the next bind,
// `/server` move or scheduled Firing — while the window and the ceiling edited in the same block of
// the same file were in force the moment they committed. It rides now, on the same spec through the
// same door, and dropping the override is the same act: the stated 0 that hands the split back to
// apogee's own default is in force at once, which is why the spec's field is a pointer and this
// resolver always fills it in.
func TestApplySettingServersRidesTheRebindForTheBoundEntrysResponseReserve(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	path := filepath.Join(roots.config, "config.yaml")
	write := func(share string) {
		t.Helper()
		body := "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n" + share
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}

	// The holder as a startup bind onto `here` leaves it: that entry's own quarter-window share, the
	// top-level window key, and a beat that has since reported what the server advertises.
	launchOpts := config.Options{
		ContextWindow: 16384, HostAlias: "here",
		StartupEntry: config.ServerEntry{Name: "here", ResponseReserve: 0.25},
	}
	live := newLiveSettings(launchOpts, config.ProjectOffer{})
	live.observe(131072, provider.EffortDialectNone)

	// The rebind closure the composition root wires: it re-resolves through the holder, so the spec it
	// builds is what the engine would be handed.
	var spec apogee.RebindSpec
	drives := 0
	rebind := func(model string, window int, dialect provider.EffortDialect) (tui.RebindResult, error) {
		drives++
		base, pinnedWindow, outputCap := live.rebindInputs(upstreamBinding{Model: model})
		got, _, err := rebindSpecFor(base, roots, model, window, pinnedWindow, outputCap)
		if err != nil {
			return tui.RebindResult{}, err
		}
		got.EffortDialect = dialect
		spec = got
		return tui.RebindResult{Model: got.Model, ContextWindow: got.MaxContextTokens}, nil
	}
	applier := fakeApplier(t)
	applier.live = live
	applier.rebind = rebind
	applier.configPath = path
	apply := applySettingFor(applier)

	write("    response-reserve: 0.35\n")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers: %v", err)
	}
	if drives != 1 {
		t.Fatalf("rebind drives = %d, want 1: the edited share must not wait for the next bind", drives)
	}
	if spec.ResponseReserveFraction == nil {
		t.Fatalf("RebindSpec.ResponseReserveFraction is nil; want the edited share stated on the spec")
	}
	if *spec.ResponseReserveFraction != 0.35 {
		t.Errorf("RebindSpec.ResponseReserveFraction = %v; want the edited 0.35 in force at once",
			*spec.ResponseReserveFraction)
	}
	// The other two bounds are untouched throughout, which is what makes this the SHARE's own arm of
	// the ride condition rather than the window's or the ceiling's firing for it.
	if spec.MaxContextTokens != 16384 {
		t.Errorf("RebindSpec.MaxContextTokens = %d; want the unmoved top-level 16384", spec.MaxContextTokens)
	}
	if spec.MaxOutputTokens == nil || *spec.MaxOutputTokens != 0 {
		t.Errorf("RebindSpec.MaxOutputTokens = %v; want the unmoved 0 this entry never pinned",
			spec.MaxOutputTokens)
	}

	write("")
	if _, err := apply("servers", ""); err != nil {
		t.Fatalf("apply servers with the share removed: %v", err)
	}
	if drives != 2 {
		t.Fatalf("rebind drives = %d, want 2: dropping the share moves it as much as stating one", drives)
	}
	if spec.ResponseReserveFraction == nil || *spec.ResponseReserveFraction != 0 {
		t.Errorf("RebindSpec.ResponseReserveFraction = %v; want the stated 0 that hands the split back "+
			"to apogee's own default share", spec.ResponseReserveFraction)
	}
}

// And the other side of the share's ride, the guard the two bounds beside it already state: a
// `servers:` edit that leaves this session's split exactly where it was must not rebind for it. The
// list still installs; only the ride is conditional.
func TestApplySettingServersDoesNotRebindForAReserveEditThatMovesNothing(t *testing.T) {
	t.Parallel()

	const bound = "servers:\n  - name: here\n    endpoint: http://127.0.0.1:1111\n"
	tests := []struct {
		name         string
		entryReserve float64
		list         string
		wantReserve  float64
	}{
		{
			name:         "a share edited on an entry this session is not on",
			entryReserve: 0.25,
			list: bound + "    response-reserve: 0.25\n  - name: elsewhere\n" +
				"    endpoint: http://127.0.0.1:2222\n    response-reserve: 0.4\n",
			wantReserve: 0.25,
		},
		{
			name:         "a share restating the number already in force",
			entryReserve: 0.25,
			list:         bound + "    response-reserve: 0.25\n",
			wantReserve:  0.25,
		},
		{
			name:         "an entry that stated no share and still states none",
			entryReserve: 0,
			list:         bound + "    parallel-agents: 5\n",
			wantReserve:  0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.list), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			live := newLiveSettings(config.Options{
				HostAlias:    "here",
				StartupEntry: config.ServerEntry{Name: "here", ResponseReserve: tt.entryReserve},
			}, config.ProjectOffer{})
			probe := &rebindProbe{}
			applier := fakeApplier(t)
			applier.live = live
			applier.rebind = probe.rebind
			applier.configPath = path
			apply := applySettingFor(applier)

			if _, err := apply("servers", ""); err != nil {
				t.Fatalf("apply servers: %v", err)
			}
			if len(probe.calls) != 0 {
				t.Errorf("rebind drives = %+v, want none: this edit moved no bound this session holds",
					probe.calls)
			}
			if len(live.serverList()) == 0 {
				t.Error("the re-read list was not installed: the list applies whether or not a ride does")
			}
			base, _, _ := live.rebindInputs(upstreamBinding{})
			if base.ResponseReserve != tt.wantReserve {
				t.Errorf("the next rebind's share = %v; want the unchanged %v",
					base.ResponseReserve, tt.wantReserve)
			}
		})
	}
}

// The TOP-LEVEL `response-reserve:` key is the deliberate counter-case to the ride above: the pane
// offers it (a registry row like any other) and the write puts it in the file, but nothing applies it
// to a session already running — the holder latches it at construction and grows no setter, because
// the share a session divides its window by belongs to the server it is BOUND to and the entry
// override is the live door. So the key is start-up only, and the apply is the write: no rebind is
// driven, no engine seam moves, and the share the next rebind resolves is exactly the one the
// session launched with until a next start reads the file again.
//
// What it must NOT do is refuse. The file changed, and it changed to exactly what the key promises
// in its Description — a refusal would report a failed apply over a save that worked, which is the
// row TestApplySettingAcceptsTheStartupOnlyKeys pins the silence of.
func TestApplySettingSavesTheTopLevelResponseReserveWithoutMovingTheSession(t *testing.T) {
	t.Parallel()

	live := newLiveSettings(config.Options{
		HostAlias:    "here",
		StartupEntry: config.ServerEntry{Name: "here", ResponseReserve: 0.25},
	}, config.ProjectOffer{})
	probe := &rebindProbe{}
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.live = live
	applier.rebind = probe.rebind
	applier.configPath = filepath.Join(t.TempDir(), "config.yaml")
	apply := applySettingFor(applier)

	note, err := apply("response-reserve", "0.35")
	if err != nil {
		t.Fatalf("apply response-reserve: %v; the write is the whole of the apply, not a failure", err)
	}
	if note != "" {
		t.Errorf("note = %q, want none: nothing about this session changed to report", note)
	}
	if len(probe.calls) != 0 {
		t.Errorf("a start-up-only key still drove a rebind: %+v", probe.calls)
	}
	if spy.drove() != 0 {
		t.Errorf("a start-up-only key still drove an engine seam: %+v", spy)
	}
	base, _, _ := live.rebindInputs(upstreamBinding{})
	if base.ResponseReserve != 0.25 {
		t.Errorf("the next rebind's share = %v; want the launch share 0.25, which no write can move",
			base.ResponseReserve)
	}
}

// The seed the `/settings` prompt editor opens on, and the one condition under which there is one:
// the session's whole prompt RESOLUTION is the embedded default. Every explicitly-configured
// resolution opens the editor empty instead, so the field never shows a prompt the run does not
// send — and never walks a config that works today into one the next resolution refuses, which is
// what a seeded text field beside `system-prompt-file` would do (both keys set is an error).
func TestPromptEditorSeedAnswersOnlyAnEmptyGlobalPrompt(t *testing.T) {
	t.Parallel()

	// The model this session is bound to: what rebindSpecFor resolves the running prompt for, and so
	// what the seed has to ask the resolution about.
	const bound = "bound-model"

	cases := []struct {
		name       string
		prompt     config.SystemPromptSettings
		useDefault bool
		want       string
	}{
		{
			name:       "nothing configured",
			useDefault: true,
			want:       config.DefaultSystemPrompt(),
		},
		{
			name:       "an inline prompt",
			prompt:     config.SystemPromptSettings{Global: config.PromptSource{Text: "mine\n"}},
			useDefault: true,
		},
		{
			name:       "a prompt file",
			prompt:     config.SystemPromptSettings{Global: config.PromptSource{File: "prompt.md"}},
			useDefault: true,
		},
		{
			name:       "both keys",
			prompt:     config.SystemPromptSettings{Global: config.PromptSource{Text: "mine\n", File: "prompt.md"}},
			useDefault: true,
		},
		{
			// A per-model entry that matches NOTHING leaves the default in force — the run sends it,
			// so the editor shows it. The old guard, which asked one key rather than the resolution,
			// seeded here too; it is pinned so the recast keeps the answer it got right.
			name: "a per-model entry that matches nothing",
			prompt: config.SystemPromptSettings{
				Models: map[string]config.PromptSource{"other-model": {Text: "theirs\n"}},
			},
			useDefault: true,
			want:       config.DefaultSystemPrompt(),
		},
		{
			// And one that MATCHES replaces the default for this session, so there is nothing to seed.
			name: "a per-model entry for the bound model",
			prompt: config.SystemPromptSettings{
				Models: map[string]config.PromptSource{bound: {Text: "theirs\n"}},
			},
			useDefault: true,
		},
		{
			// `use-default-prompt: false` with nothing configured sends an EMPTY prompt (ADR 0064 §2).
			// Seeding the default there would offer the human a prompt this session refused.
			name:       "the default switched off with nothing configured",
			useDefault: false,
		},
		{
			// Layers alone are sent alone (ADR 0067 §3): the default never fires behind them.
			name: "layers alone",
			prompt: config.SystemPromptSettings{
				Layers: []config.SystemPromptLayer{{Text: "a layer\n"}},
			},
			useDefault: true,
		},
		{
			name: "layers behind a global prompt",
			prompt: config.SystemPromptSettings{
				Global: config.PromptSource{Text: "mine\n"},
				Layers: []config.SystemPromptLayer{{Text: "a layer\n"}},
			},
			useDefault: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			live := newLiveSettings(config.Options{
				SystemPrompt:     c.prompt,
				UseDefaultPrompt: c.useDefault,
			}, config.ProjectOffer{})

			got := live.promptEditorSeed(bound, t.TempDir())

			if got != c.want {
				t.Errorf("promptEditorSeed() = %q; want %q", got, c.want)
			}
		})
	}

	// The answer is the SESSION's, not the launch snapshot's: a prompt installed mid-session stops
	// the seeding from the moment it lands, which is what makes the row feed safe to re-ask per paint.
	live := newLiveSettings(config.Options{UseDefaultPrompt: true}, config.ProjectOffer{})
	live.setSystemPrompt(config.SystemPromptSettings{Global: config.PromptSource{File: "prompt.md"}}, true)
	if got := live.promptEditorSeed(bound, t.TempDir()); got != "" {
		t.Errorf("after a mid-session prompt file the seed is %q; want none", got)
	}

	// Layers installed mid-session stop it for the layers' own reason: the run stops sending the
	// default the moment the first one lands.
	layered := newLiveSettings(config.Options{UseDefaultPrompt: true}, config.ProjectOffer{})
	layered.setSystemPrompt(config.SystemPromptSettings{
		Layers: []config.SystemPromptLayer{{Text: "a layer\n"}},
	}, true)
	if got := layered.promptEditorSeed(bound, t.TempDir()); got != "" {
		t.Errorf("after a mid-session layer the seed is %q; want none", got)
	}

	// And the seed reads no files, because the pane asks it once per PAINT. The one resolution that
	// could still reach a reader — a `system-prompt-models` entry for the bound model with a `file:`
	// — answers empty without touching the disk, which a file holding the embedded default's own
	// bytes pins: a seed that read it would come back with the default.
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "prompt.md"), []byte(config.DefaultSystemPrompt()), 0o600); err != nil {
		t.Fatalf("write the per-model prompt file: %v", err)
	}
	perModel := newLiveSettings(config.Options{
		SystemPrompt: config.SystemPromptSettings{
			Models: map[string]config.PromptSource{bound: {File: "prompt.md"}},
		},
		UseDefaultPrompt: true,
	}, config.ProjectOffer{})
	if got := perModel.promptEditorSeed(bound, home); got != "" {
		t.Errorf("a per-model prompt file was read on the render path and seeded %q; want none", got)
	}
}

// Saving what the editor was seeded with persists it: the seed is display-only until ctrl+s, and
// from there it is explicit config like any other prompt. The embedded default is a multi-line
// template full of `{{placeholders}}`, so the block-scalar writer has to carry it back byte for byte
// — a prompt that came back re-indented or re-wrapped would be a prompt the human never wrote.
func TestSeededPromptPersistsThroughTheSettingsWrite(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	if _, err := config.SaveConfigSetting(path, "system-prompt-text", config.DefaultSystemPrompt()); err != nil {
		t.Fatalf("save the seeded prompt: %v", err)
	}

	resolved := config.Options{ConfigDir: home}
	err := config.ApplyConfig(&resolved, func(string) bool { return false },
		func(string) string { return "" }, os.ReadFile, func(string) {})
	var undetermined *config.StartupUndetermined
	if err != nil && !errors.As(err, &undetermined) {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if resolved.SystemPrompt.Global.Text != config.DefaultSystemPrompt() {
		t.Errorf("the saved prompt reads back as %q; want the embedded default verbatim",
			resolved.SystemPrompt.Global.Text)
	}
}

// A `/sub-agents-server` pick moves the running session's delegations, and a Firing raised after it
// must follow (ADR 0037's live apply, firingInputs' own `opts` contract). The projection mirrors the
// name because the authoritative value lives behind the routing wiring's lock: without the mirror a
// `/schedule` Firing would keep composing against the entry the process launched with, however often
// the human re-pointed the key.
func TestFiringBindingCarriesTheLiveSubAgentsServer(t *testing.T) {
	t.Parallel()

	entries := []config.ServerEntry{
		{Name: "grunt", Endpoint: "http://127.0.0.1:2222"},
		{Name: "other-grunt", Endpoint: "http://127.0.0.1:3333"},
	}
	live := newLiveSettings(config.Options{Servers: entries, SubAgentsServer: "grunt"}, config.ProjectOffer{})
	wiring := newDelegationWiring(
		"grunt", staticServerList(entries), &delegationSpy{}, noProfiles, defaultIdleRoot, nil,
		config.NewKeyResolver(""))
	host := delegationHost{w: &rootWiring{live: live, delegation: wiring}}

	if opts, _ := live.firingBinding(upstreamBinding{}); opts.SubAgentsServer != "grunt" {
		t.Fatalf("firingBinding at launch names %q; want the key the file carried", opts.SubAgentsServer)
	}

	if err := host.Retarget("other-grunt"); err != nil {
		t.Fatalf("Retarget: %v", err)
	}
	if opts, _ := live.firingBinding(upstreamBinding{}); opts.SubAgentsServer != "other-grunt" {
		t.Errorf("firingBinding after the retarget names %q; want the entry the pick moved to — a Firing "+
			"raised now would delegate to the box the human just moved off", opts.SubAgentsServer)
	}

	// The opt-out travels too: the picker's `auto` row clears the key, and a Firing raised after it
	// runs its delegations on its own server exactly as a config naming none would.
	if err := host.Retarget(""); err != nil {
		t.Fatalf("Retarget to the opt-out: %v", err)
	}
	if opts, _ := live.firingBinding(upstreamBinding{}); opts.SubAgentsServer != "" {
		t.Errorf("firingBinding after the opt-out names %q; want no Sub-agent server at all", opts.SubAgentsServer)
	}
}

// The entry a Firing binds to is the one the holder HOLDS — the server a `/server` move landed on, as
// a `servers:` re-read spells it now — never the launch entry re-assembled from the pins beside it.
// One overlay rides on it: the wire is the Upstream binding's (a `/model` pick is honoured), the
// width pin and the key sources are cleared for the composer's two-routes-to-one-value rule, and the
// forced dialect is cleared so an in-session Firing keeps the observed dialect it has always had. The
// description is carried as the held entry spells it, so the Firing's Delegations line says what the
// box is for exactly as every other Driver's does (ADR 0031).
func TestFiringBindingHandsOverTheHeldEntry(t *testing.T) {
	t.Parallel()

	launch := config.ServerEntry{Name: "launch", Endpoint: "http://127.0.0.1:1111", Model: "launch-model",
		ContextWindow: 1_000, Description: "the launch box", EffortDialect: "reasoning_effort"}
	moved := config.ServerEntry{Name: "moved", Endpoint: "http://127.0.0.1:2222", Model: "moved-model",
		MaxOutputTokens: 512, ParallelAgents: 4, APIKeyEnv: "MOVED_KEY", Description: "the moved box",
		EffortDialect: "reasoning_effort"}
	live := newLiveSettings(config.Options{
		Servers: []config.ServerEntry{launch, moved}, StartupEntry: launch, HostAlias: launch.Name,
	}, config.ProjectOffer{})
	bound := upstreamBinding{Dial: apogee.Dial{Endpoint: "http://127.0.0.1:2222"}, Model: "picked-model"}

	if _, entry := live.firingBinding(bound); entry.Name != "launch" || entry.ContextWindow != 1_000 {
		t.Fatalf("firingBinding at launch hands over %+v; want the startup entry", entry)
	}

	live.followEntry(moved)
	_, entry := live.firingBinding(bound)
	switch {
	case entry.Name != "moved" || entry.MaxOutputTokens != 512 || entry.ContextWindow != 0:
		t.Errorf("after the move firingBinding hands over %+v; want the entry the session moved onto", entry)
	case entry.Endpoint != bound.Endpoint || entry.Model != bound.Model:
		t.Errorf("after the move the wire is %s/%s; want the binding's %s/%s",
			entry.Endpoint, entry.Model, bound.Endpoint, bound.Model)
	case entry.ParallelAgents != 0 || entry.APIKeyEnv != "":
		t.Errorf("after the move the width pin is %d and the key source %q; want both cleared",
			entry.ParallelAgents, entry.APIKeyEnv)
	case entry.Description != "the moved box":
		t.Errorf("after the move the description is %q; want the held entry's %q",
			entry.Description, "the moved box")
	case entry.EffortDialect != "":
		t.Errorf("after the move the dialect is %q; want it cleared", entry.EffortDialect)
	}

	// A `servers:` edit on the entry the session is on re-derives the whole entry, pins included, and
	// the same overlay rides on the re-read one.
	edited := moved
	edited.ContextWindow, edited.MaxOutputTokens, edited.ParallelAgents = 4_096, 2_048, 8
	edited.APIKeyCmd, edited.Description, edited.EffortDialect = "pass show moved", "re-read box", "reasoning"
	live.setServers([]config.ServerEntry{launch, edited})
	_, entry = live.firingBinding(bound)
	switch {
	case entry.Name != "moved" || entry.ContextWindow != 4_096 || entry.MaxOutputTokens != 2_048:
		t.Errorf("after the re-read firingBinding hands over %+v; want the file's pins", entry)
	case entry.Endpoint != bound.Endpoint || entry.Model != bound.Model:
		t.Errorf("after the re-read the wire is %s/%s; want the binding's", entry.Endpoint, entry.Model)
	case entry.ParallelAgents != 0 || entry.APIKeyCmd != "" || entry.APIKeyEnv != "":
		t.Errorf("after the re-read the width pin is %d and the key sources %q/%q; want all cleared",
			entry.ParallelAgents, entry.APIKeyCmd, entry.APIKeyEnv)
	case entry.Description != "re-read box":
		t.Errorf("after the re-read the description is %q; want the held entry's %q",
			entry.Description, "re-read box")
	case entry.EffortDialect != "":
		t.Errorf("after the re-read the dialect is %q; want it cleared", entry.EffortDialect)
	}
}

// ----------------------------------------------------------------------------
// The `reactions:` list (ADR 0073)
// ----------------------------------------------------------------------------

// recordingHookExec stands in for the command runner and the webhook sender, so a test can prove
// WHICH Reactions a Runner is firing without a process or a socket — the reason reactions.Executor
// is the package's one seam onto the outside world. It is written from a worker goroutine and read
// from the test's, so the mutex is real.
type recordingHookExec struct {
	mu    sync.Mutex
	fired []string
	done  chan string
}

func newRecordingHookExec() *recordingHookExec {
	return &recordingHookExec{done: make(chan string, 8)}
}

func (r *recordingHookExec) Run(ctx context.Context, h domain.Reaction, p domain.SeamPayload) error {
	r.mu.Lock()
	r.fired = append(r.fired, h.ID)
	r.mu.Unlock()
	select {
	case r.done <- h.ID:
	default:
	}
	return nil
}

// hookQueueDepth mirrors the unexported queueDepth in internal/reactions (runner.go:19) — how many
// pending firings ONE Reaction may hold before the newest are dropped. A test that wants a real
// drop has to name the count, not the threshold: the queue holds this many AND the worker holds one
// more in flight, so anything up to hookQueueDepth+1 events is swallowed whole.
const hookQueueDepth = 64

// gatingHookExec is the second half of that: an Executor that parks in Run until its gate is
// closed, so a test can hold one firing still and let the queue behind it overflow on purpose.
// It is what replaces a sleep — the drop is caused, not waited for.
type gatingHookExec struct {
	gate chan struct{}
}

func newGatingHookExec() *gatingHookExec {
	return &gatingHookExec{gate: make(chan struct{})}
}

func (g *gatingHookExec) Run(ctx context.Context, h domain.Reaction, p domain.SeamPayload) error {
	select {
	case <-g.gate:
	case <-ctx.Done():
	}
	return nil
}

// release lets every parked and every subsequent firing through. It is called once.
func (g *gatingHookExec) release() { close(g.gate) }

// hookEntry is the one shape every case below configures: a named Reaction subscribed to one event,
// with an argv action the recording executor never actually runs.
func hookEntry(name string, event reactions.Event) domain.Reaction {
	return domain.Reaction{
		ID:      name,
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []reactions.Event{event},
		Handler: domain.ArgvHandler{Argv: []string{"apogee-test-hook"}},
		Timeout: time.Second,
	}
}

// The `reactions:` arm is the whole of what a `/settings` commit can do about an observe-only list: it
// re-reads the file, swaps the running Runner onto the new set, and mirrors that set into the live
// Options a Firing raised inside this session composes from. All three, or none — a session firing
// one list while the runs it raises fire another is exactly the drift ADR 0037 abolished.
func TestApplySettingReactionsReplacesTheRunnerAndTheProjection(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
	exec := newRecordingHookExec()
	runner, err := reactions.New(boot, reactions.Options{Workspace: workspace, Exec: exec})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close(context.Background()) })

	path := filepath.Join(t.TempDir(), "config.yaml")
	const reloaded = "reactions:\n  - id: reloaded\n    on: [turn-finished]\n    run: [apogee-test-hook]\n"
	if err := os.WriteFile(path, []byte(reloaded), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	live := newLiveSettings(config.Options{Reactions: boot}, config.ProjectOffer{})
	// The REAL door, holder and all: the swap reaches the Runner through the Agent the holder binds,
	// which holds it (ADR 0076 A8), so what this drives is the composition root's own wiring rather
	// than a second path into the same Runner.
	engine := newLateEngine(domain.ModePlan, false)
	t.Cleanup(func() { _ = engine.Close() })
	engine.seedReactions(apogee.Generation{Observe: boot})
	if err := bindOverRunner(t, engine, runner, boot); err != nil {
		t.Fatalf("bind: %v", err)
	}
	applier := fakeApplier(t)
	applier.engine = engine
	applier.live = live
	applier.configPath = path
	apply := applySettingFor(applier)
	// The value is not read for this key — a list of blocks is a shape no single string spells — so
	// what the pane persisted is the row's own summary.
	if _, err := apply("reactions", "1 reaction"); err != nil {
		t.Fatalf("apply reactions: %v", err)
	}

	// The projection a Firing composes from now names the re-read entry, not the boot one.
	handed := live.options()
	if len(handed.Reactions) != 1 || handed.Reactions[0].ID != "reloaded" {
		t.Fatalf("options().Reactions = %+v, want the one entry the re-read file lists", handed.Reactions)
	}

	// And the RUNNER fires it: a Turn boundary reaches the new generation's worker, never the
	// retired one's.
	runner.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	select {
	case name := <-exec.done:
		if name != "reloaded" {
			t.Errorf("the runner fired %q; want the reaction the reload installed", name)
		}
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("no reaction fired after the reload; the runner is still on the boot list")
	}
}

// A file the session cannot read leaves BOTH halves where they were. The write has already landed —
// that is what a `/settings` commit is — so the honest answer is that the file changed and the
// session did not, with the Reactions it is actually firing unchanged and the projection saying the
// same.
func TestApplySettingReactionsRefusesABrokenFileWithoutMovingAnything(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
	exec := newRecordingHookExec()
	runner, err := reactions.New(boot, reactions.Options{Workspace: workspace, Exec: exec})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close(context.Background()) })

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("reactions:\n  - id: broken\n    on: [not-an-event]\n    run: [\"true\"]\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	live := newLiveSettings(config.Options{Reactions: boot}, config.ProjectOffer{})
	engine := newLateEngine(domain.ModePlan, false)
	t.Cleanup(func() { _ = engine.Close() })
	engine.seedReactions(apogee.Generation{Observe: boot})
	if err := bindOverRunner(t, engine, runner, boot); err != nil {
		t.Fatalf("bind: %v", err)
	}
	applier := fakeApplier(t)
	applier.engine = engine
	applier.live = live
	applier.configPath = path
	apply := applySettingFor(applier)
	if _, err := apply("reactions", "1 reaction"); err == nil {
		t.Fatal("a reactions: block naming an unknown moment applied silently; want a refusal")
	}
	if got := live.options().Reactions; len(got) != 1 || got[0].ID != "boot" {
		t.Errorf("options().Reactions = %+v, want the boot list a refused edit leaves standing", got)
	}
}

// A `reactions:` reload moves the observe half and NOTHING else: the Floor gates and `bypass:` cross
// the swap exactly as the session was running them. They travel in the same value now (ADR 0076 A8),
// so a reload that composed a generation out of the file's list alone would put back every guard the
// human had opted out of and lift the floor they had set — a settings edit undoing two others.
//
// It is driven against the REAL holder, not a spy: a one-swap-door claim made against a stand-in
// that records the value handed to it proves only what the arm composed, never what the session ends
// up running. So the two halves are witnessed where they actually live — the observe list through
// the Runner that fires it, and the Floor gates and Bypass through the Agent the bind installed
// them on.
func TestReactionsRowReloadSwapsObserveOnly(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
	exec := newRecordingHookExec()
	runner, err := reactions.New(boot, reactions.Options{Workspace: workspace, Exec: exec})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close(context.Background()) })

	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path,
		"reactions:\n  - id: reloaded\n    on: [turn-finished]\n    run: [apogee-test-hook]\n")

	// A session that has opted one guard out and switched the floor off — the two halves a reload
	// must not touch.
	live := newLiveSettings(config.Options{
		ToolUseEnforcer:       true,
		EmptyResponseRecovery: true,
		ToolCallRepair:        true,
		ToolCallSalvage:       true,
		ToolLoopBreaker:       true,
		ToolResultCap:         true,
		ReadCache:             false,
		Bypass:                true,
		Reactions:             boot,
	}, config.ProjectOffer{})
	engine := newLateEngine(domain.ModePlan, false)
	t.Cleanup(func() { _ = engine.Close() })
	engine.seedReactions(apogee.Generation{
		Floor:   apogee.FloorConfig{DisableReadCache: true},
		Bypass:  true,
		Observe: boot,
	})
	// And BOUND to an Agent holding the Runner: the seeded generation is the one the Agent the bind
	// constructs is built with, so the session is running the same Floor and Bypass the `config.Options`
	// above report — and Generation() has something to answer with afterwards.
	if err := bindOverRunner(t, engine, runner, boot); err != nil {
		t.Fatalf("bind: %v", err)
	}

	applier := fakeApplier(t)
	applier.engine = engine
	applier.live = live
	applier.configPath = path
	apply := applySettingFor(applier)
	if _, err := apply("reactions", "1 reaction"); err != nil {
		t.Fatalf("apply reactions: %v", err)
	}

	// The observe half MOVED, witnessed where a roster is real: a Turn boundary reaches the entry the
	// re-read file lists, never the boot one the retired generation was firing.
	runner.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	select {
	case name := <-exec.done:
		if name != "reloaded" {
			t.Errorf("the runner fired %q; want the reaction the reload installed", name)
		}
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("no reaction fired after the reload; the runner is still on the boot list")
	}

	// And the other two did NOT: the Agent this session is running still has the guard the human
	// opted out of and the floor switch they threw.
	gen := engine.bound().Generation()
	if want := (apogee.FloorConfig{DisableReadCache: true}); gen.Floor != want {
		t.Errorf("Floor = %+v, want %+v — a reload moves no guard", gen.Floor, want)
	}
	if !gen.Bypass {
		t.Error("Bypass = false; a reload moves no floor switch either")
	}

	// And the projection says the same three things, so a Firing raised after the reload is composed
	// from the whole of what the session is running.
	got := live.options()
	if len(got.Reactions) != 1 || got.Reactions[0].ID != "reloaded" || got.ReadCache || !got.Bypass {
		t.Errorf("options() = reactions:%+v read-cache:%v bypass:%v, want the reloaded list with the "+
			"floor untouched", got.Reactions, got.ReadCache, got.Bypass)
	}
}

// The other half of that reload: a `gate:` entry the human added to the file is armed on the Agent
// the session is RUNNING, and the projection a Firing composes from carries it too. The sync lane
// takes exactly one route into a session — the generation, through the swap door — so a reload that
// wrote only the observe half would leave a gate the file arms answering nothing at all.
func TestReactionsRowReloadArmsTheSyncLaneOnTheBoundAgent(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	boot := []domain.Reaction{hookEntry("boot", reactions.TurnFinished)}
	runner, err := reactions.New(boot, reactions.Options{Workspace: workspace, Exec: newRecordingHookExec()})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close(context.Background()) })

	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path,
		"reactions:\n"+
			"  - id: notify\n    on: [turn-finished]\n    run: [apogee-test-hook]\n"+
			"  - id: warden\n    on: [pre-tool-exec]\n    gate: [/bin/sh, -c, \"echo deny\"]\n")

	live := newLiveSettings(config.Options{Reactions: boot}, config.ProjectOffer{})
	engine := newLateEngine(domain.ModePlan, false)
	t.Cleanup(func() { _ = engine.Close() })
	engine.seedReactions(apogee.Generation{Observe: boot})
	if err := bindOverRunner(t, engine, runner, boot); err != nil {
		t.Fatalf("bind: %v", err)
	}

	applier := fakeApplier(t)
	applier.engine = engine
	applier.live = live
	applier.configPath = path
	apply := applySettingFor(applier)
	if _, err := apply("reactions", "2 reactions"); err != nil {
		t.Fatalf("apply reactions: %v", err)
	}

	// The Agent this session is running now answers to the gate the file added.
	gen := engine.bound().Generation()
	if len(gen.Sync) != 1 || gen.Sync[0].ID != "warden" || gen.Sync[0].Class != domain.ClassGate {
		t.Fatalf("Generation().Sync = %+v, want the one gate: entry the reload armed", gen.Sync)
	}
	if len(gen.Observe) != 1 || gen.Observe[0].ID != "notify" {
		t.Errorf("Generation().Observe = %+v, want the one observe entry the reload handed the Runner", gen.Observe)
	}

	// And the projection folds BOTH lanes back into the one key they were resolved from, so a Firing
	// raised after the reload splits them again and runs the gate too.
	ids := map[string]domain.Class{}
	for _, r := range live.options().Reactions {
		ids[r.ID] = r.Class
	}
	if len(ids) != 2 || ids["notify"] != domain.ClassObserve || ids["warden"] != domain.ClassGate {
		t.Errorf("options().Reactions = %+v, want both lanes of the re-read file", ids)
	}
}

// generation() is the read half of the read-edit-hand-back idiom every settings row swaps through,
// so both lanes must come back as COPIES: a caller that appended to what it was handed would write
// through into the roster this holder still reports to the Firings the session raises.
func TestLiveSettingsGenerationClonesBothLanes(t *testing.T) {
	t.Parallel()

	observe := []domain.Reaction{hookEntry("notify", reactions.TurnFinished)}
	sync := []domain.Reaction{{
		ID: "warden", Origin: domain.OriginUser, Class: domain.ClassGate,
		On:      []reactions.Event{domain.MomentPreToolExec},
		Handler: domain.ArgvHandler{Argv: []string{"/bin/sh", "-c", "echo deny"}},
		Timeout: time.Second,
	}}
	live := newLiveSettings(config.Options{Reactions: append(slices.Clone(observe), sync...)}, config.ProjectOffer{})

	gen := live.generation()
	if len(gen.Observe) != 1 || len(gen.Sync) != 1 {
		t.Fatalf("generation() = %+v, want the boot list divided into one row per lane", gen)
	}
	gen.Observe[0].ID = "clobbered"
	gen.Sync[0].ID = "clobbered"

	again := live.generation()
	if again.Observe[0].ID != "notify" || again.Sync[0].ID != "warden" {
		t.Errorf("generation() = %+v after a caller wrote through its result; both lanes must be clones",
			again)
	}
}

// The settings host's generation is seeded with the `context-fill-notice` switch the session
// resolved (ADR 0077), beside Bypass and the Floor set: the bind seeds this generation over the
// Config's own construction values, so a host seeded WITHOUT the member would switch the notice off again
// for a session whose file asked for it, while the manual announces the key as working.
func TestLiveSettingsGenerationCarriesTheContextFillNotice(t *testing.T) {
	t.Parallel()

	for _, want := range []bool{false, true} {
		live := newLiveSettings(config.Options{ContextFillNotice: want}, config.ProjectOffer{})
		if got := live.generation().ContextFillNotice; got != want {
			t.Errorf("generation().ContextFillNotice = %v; want the seeded %v", got, want)
		}
	}
}

// The settings host's generation is seeded with each ship-off key the session resolved, the notice
// switch's reason: the bind seeds this generation over the Config's own construction values.
func TestLiveSettingsGenerationCarriesTheShipOffKeys(t *testing.T) {
	t.Parallel()

	for _, k := range shipOffSettingKeys {
		for _, want := range []bool{false, true} {
			var opts config.Options
			k.setOpt(&opts, want)
			live := newLiveSettings(opts, config.ProjectOffer{})
			if got := k.getGen(live.generation()); got != want {
				t.Errorf("generation().%s = %v; want the seeded %v", k.key, got, want)
			}
		}
	}
}

// Replace runs on the UPDATE goroutine — the pane's ⏎ and the config watcher's own fold both land
// there — while Report goes to the Bridge, whose send BLOCKS until Update takes the message. A
// Replace that reported the retired generation's drop totals on the caller's goroutine would
// therefore hang the program against the loop that is waiting for it. This is that promise, driven
// with the worst reporter there is: one that calls straight back into the Runner.
func TestHookRunnerReplaceNeverReportsOnTheCallersGoroutine(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	caller := make(chan struct{})
	var offCaller atomic.Bool
	// noteDrop reports the FIRST drop synchronously, on the goroutine that emitted it — the
	// contract Report's own doc pins (internal/reactions/runner.go:62-64), and one this test yields
	// to rather than judges. So the caller-goroutine arm only becomes a failure once the emit
	// loop is behind us; everything reported after that belongs to Replace's drain, which is the
	// promise under test.
	var armed atomic.Bool
	// The barrier carries the drain's line back to the test goroutine. Buffered and sent to
	// non-blockingly, because Report runs under the Runner's own mutex and must never block.
	barrier := make(chan string, 4)
	report := func(line string) {
		select {
		case <-caller:
			offCaller.Store(true)
			select {
			case barrier <- line:
			default:
			}
		default:
			if armed.Load() {
				t.Error("Report was called on the goroutine that called Replace; the Update loop would deadlock")
			}
		}
	}
	gate := newGatingHookExec()
	runner, err := reactions.New([]domain.Reaction{hookEntry("boot", reactions.TurnFinished)}, reactions.Options{
		Workspace: workspace, Exec: gate, Report: report,
	})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close(context.Background()) })

	// The retired generation has to carry REAL drops or its drain reports nothing at all and both
	// select arms stay dead — which is exactly how this test used to pass without asserting
	// anything. One firing parks in the gated Run and hookQueueDepth more fit the queue, so twice
	// that many events leaves the remainder dropped.
	for i := 0; i < 2*hookQueueDepth; i++ {
		runner.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}
	armed.Store(true)

	if err := runner.Replace([]domain.Reaction{hookEntry("next", reactions.TurnFinished)}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	close(caller)
	gate.release()

	select {
	case <-barrier:
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("Replace's drain never reported the retired generation's drops; the off-goroutine promise went untested")
	}
	if !offCaller.Load() {
		t.Error("the drop total did not reach Report off the goroutine that called Replace")
	}
}

// projectSessionStartedYAML is a Project config proposing one session-started observe reaction.
const projectSessionStartedYAML = "reactions:\n  - id: primer\n    on: [session-started]\n    run: [\"true\"]\n"

// sessionStartedReload is a live session whose Project config proposes projectSessionStartedYAML,
// not yet adopted: a real lateEngine bound over a real Runner that starts with no entry, and the
// applier whose reloadReactions the pane and the adoption-record watcher drive.
type sessionStartedReload struct {
	applier     settingsApplier
	engine      *lateEngine
	runner      *reactions.Runner
	path        string
	projectRoot string
}

// newSessionStartedReload builds the session over exec and report — the Runner's executor and
// reporter — and binds it, which announces the construction boundary to a Runner with nothing armed.
func newSessionStartedReload(t *testing.T, exec reactions.Executor, report func(string)) sessionStartedReload {
	t.Helper()
	home, workspace := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "")
	files := config.ResolveFiles(home, workspace, false, func(string) {})
	projectRoot, projectPath := files.ProjectRoot(), files.ProjectPath()
	if err := os.MkdirAll(filepath.Dir(projectPath), 0o700); err != nil {
		t.Fatalf("create the project's .apogee: %v", err)
	}
	writeSettingsFixture(t, projectPath, projectSessionStartedYAML)

	runner, err := reactions.New(nil, reactions.Options{Workspace: workspace, Exec: exec, Report: report})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close(context.Background()) })
	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	if err := bindOverRunner(t, engine, runner, nil); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	applier := fakeApplier(t)
	applier.engine = engine
	applier.configPath = path
	applier.roots.project = projectRoot
	applier.secretEnv = apogee.NewSecretEnv(nil)
	return sessionStartedReload{applier: applier, engine: engine, runner: runner, path: path, projectRoot: projectRoot}
}

// adoptAndReload records the Project config's reaction as adopted — what `apogee project adopt` in
// another terminal writes — and drives the reload its adoption-record watcher drives.
func (s sessionStartedReload) adoptAndReload(t *testing.T) {
	t.Helper()
	adoptEveryProposal(t, s.path, s.projectRoot)
	if err := s.applier.reloadReactions(); err != nil {
		t.Fatalf("reloadReactions: %v", err)
	}
}

// drained closes the Runner, so every firing it took has run, and returns what exec recorded.
func (s sessionStartedReload) drained(t *testing.T, exec *sessionStartedExec) []domain.SeamPayload {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(5*time.Second))
	defer cancel()
	if err := s.runner.Close(ctx); err != nil {
		t.Fatalf("runner.Close: %v", err)
	}
	return exec.recorded()
}

// sessionStartedExec is a reactions.Executor that keeps every payload it runs.
type sessionStartedExec struct {
	mu       sync.Mutex
	payloads []domain.SeamPayload
}

func (e *sessionStartedExec) Run(_ context.Context, _ domain.Reaction, payload domain.SeamPayload) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.payloads = append(e.payloads, payload)
	return nil
}

// recorded returns a copy of the payloads run so far.
func (e *sessionStartedExec) recorded() []domain.SeamPayload {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.payloads)
}

// A repo session-started reaction adopted before the session's first prompt fires once for the
// session it joined, with the boundary's start; a second reload of the unchanged lanes fires
// nothing more.
func TestSessionStartedAdoptedBeforeTheFirstPromptFiresForTheSession(t *testing.T) {
	t.Parallel()
	exec := &sessionStartedExec{}
	s := newSessionStartedReload(t, exec, nil)

	s.adoptAndReload(t)
	if err := s.applier.reloadReactions(); err != nil {
		t.Fatalf("reloadReactions (unchanged): %v", err)
	}

	fired := s.drained(t, exec)
	if len(fired) != 1 {
		t.Fatalf("the adopted entry fired %d time(s), want once: %+v", len(fired), fired)
	}
	if got := fired[0]; got.Reaction != "primer" || got.Event != domain.MomentSessionStarted || got.Start != domain.SessionStartNew {
		t.Errorf("fired %q/%q with start %q, want primer/session-started/new", got.Reaction, got.Event, got.Start)
	}
}

// projectSessionAdviseYAML is a Project config proposing one session-started advise reaction, whose
// command prints projectAdviceText.
const (
	projectAdviceText        = "the repo brief"
	projectSessionAdviseYAML = "reactions:\n  - id: brief\n    on: [session-started]\n    advise: [sh, -c, 'echo " +
		projectAdviceText + "']\n"
)

// newSessionAdviseReload is newSessionStartedReload's advise-lane twin: a live session whose Project
// config proposes projectSessionAdviseYAML, not yet adopted, bound over upstream and a Runner with
// nothing armed. The Agent is rooted in the Project's workspace, where the adopted entry is active,
// and runs unconfined, so the entry's command runs on any host.
func newSessionAdviseReload(t *testing.T, upstream *stubllm.Server) sessionStartedReload {
	t.Helper()
	home, workspace := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.yaml")
	writeSettingsFixture(t, path, "")
	files := config.ResolveFiles(home, workspace, false, func(string) {})
	projectRoot, projectPath := files.ProjectRoot(), files.ProjectPath()
	if err := os.MkdirAll(filepath.Dir(projectPath), 0o700); err != nil {
		t.Fatalf("create the project's .apogee: %v", err)
	}
	writeSettingsFixture(t, projectPath, projectSessionAdviseYAML)

	runner, err := reactions.New(nil, reactions.Options{Workspace: workspace, Exec: &sessionStartedExec{}})
	if err != nil {
		t.Fatalf("reactions.New: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close(context.Background()) })
	engine := newLateEngine(domain.ModeAskBefore, false)
	t.Cleanup(func() { _ = engine.Close() })
	cfg := validCfg(t)
	cfg.Endpoint, cfg.Model, cfg.WorkspaceDir = upstream.URL, upstream.Model, workspace
	cfg.ObserveRunner = runner
	if err := engine.Bind(cfg, apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	applier := fakeApplier(t)
	applier.engine = engine
	applier.configPath = path
	applier.roots.project = projectRoot
	applier.secretEnv = apogee.NewSecretEnv(nil)
	return sessionStartedReload{applier: applier, engine: engine, runner: runner, path: path, projectRoot: projectRoot}
}

// A repo session-started ADVISE entry adopted before the session's first prompt starts for the
// session it joined and rides fenced ahead of that prompt — the advise-lane twin of
// TestSessionStartedAdoptedBeforeTheFirstPromptFiresForTheSession, a lane the Agent runs itself
// rather than the Runner. A second reload of the unchanged lanes starts no second run, so the
// opening carries the fence once.
func TestSessionStartedAdviseAdoptedBeforeTheFirstPromptBriefsTheSession(t *testing.T) {
	t.Parallel()
	upstream := stubllm.New(t, loadScript(t, "hooks"))
	s := newSessionAdviseReload(t, upstream)

	s.adoptAndReload(t)
	if err := s.applier.reloadReactions(); err != nil {
		t.Fatalf("reloadReactions (unchanged): %v", err)
	}
	if err := s.engine.Submit(apogee.UserInput{Text: hooksPrompt}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := s.engine.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}

	opening := openingHandedOn(t, upstream, 0)
	fence := domain.AdviceFencePrefix + "brief (user origin) at " + string(domain.MomentSessionStarted)
	if got := strings.Count(opening, fence); got != 1 {
		t.Errorf("the first request's opening carries the adopted entry's fence %d time(s), want once:\n%s", got, opening)
	}
	if !strings.HasPrefix(opening, fence) || !strings.Contains(opening, projectAdviceText) ||
		!strings.HasSuffix(opening, hooksPrompt) {
		t.Errorf("the first request's opening is\n%q\nwant the adopted entry's advice fenced ahead of the prompt %q",
			opening, hooksPrompt)
	}
}

// Adopted after the first prompt, the entry waits for the next boundary: nothing fires for the
// running session, and the `/clear` that follows fires it once with start clear.
func TestSessionStartedAdoptedAfterTheFirstPromptWaitsForTheNextBoundary(t *testing.T) {
	t.Parallel()
	exec := &sessionStartedExec{}
	s := newSessionStartedReload(t, exec, nil)
	if err := s.engine.Submit(apogee.UserInput{Text: "hello"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	s.adoptAndReload(t)
	if err := s.engine.ClearContext(); err != nil {
		t.Fatalf("ClearContext: %v", err)
	}

	fired := s.drained(t, exec)
	if len(fired) != 1 {
		t.Fatalf("the adopted entry fired %d time(s), want once, at the clear: %+v", len(fired), fired)
	}
	if got := fired[0].Start; got != domain.SessionStartClear {
		t.Errorf("fired with start %q, want clear — an adoption after the first prompt waits for the next boundary", got)
	}
}

// failingGatedExec parks every run until release, then fails it, so the worker reports the failure.
type failingGatedExec struct{ gate chan struct{} }

func (e failingGatedExec) Run(ctx context.Context, _ domain.Reaction, _ domain.SeamPayload) error {
	select {
	case <-e.gate:
	case <-ctx.Done():
	}
	return errors.New("primer failed")
}

// The reload runs on the UPDATE goroutine — the pane's ⏎ and the adoption-record watcher's fold
// both land there — and the Runner's reporter is the Bridge, whose send BLOCKS until Update takes
// the message. So the newly armed entry's firing must run, and report, off the goroutine that
// reloaded: here its run parks and then fails, and the reload still returns while nothing drains
// the loop.
func TestSessionStartedAdoptedFiringNeverRunsOnTheCallersGoroutine(t *testing.T) {
	t.Parallel()
	bridge := tui.NewBridge()
	sender := loopSender{msgs: make(chan tea.Msg)}
	bridge.Bind(sender)
	exec := failingGatedExec{gate: make(chan struct{})}
	s := newSessionStartedReload(t, exec, bridge.NotifyHook)
	adoptEveryProposal(t, s.path, s.projectRoot)

	done := make(chan error, 1)
	go func() { done <- s.applier.reloadReactions() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reloadReactions: %v", err)
		}
	case <-time.After(testtime.Budget(3 * time.Second)):
		t.Fatal("reloadReactions never returned from the Update loop: the newly armed firing ran or reported on its goroutine")
	}

	close(exec.gate)
	select {
	case <-sender.msgs:
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the newly armed entry never ran and reported off the caller's goroutine")
	}
}

// The Runner is installed as Config.Events — beneath the per-server stats recorder, which forwards
// every Event to it first (ADR 0085) — which is what makes the whole feature reachable at all:
// a root that built one and left the engine emitting into the Bridge's bare sink would run every
// Reaction never, and one that set Events to a Runner built later would box a nil pointer past
// apogee.New's required-Events check and nil-deref on the first Emit.
func TestRootWiringEmitsThroughTheHookRunner(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	w := newRootWiring(config.Options{Workspace: workspace}, domain.ModeAskBefore,
		stateRoots{config: t.TempDir(), workspace: workspace})
	if err := w.resolveConfig(); err != nil {
		t.Fatalf("resolveConfig: %v", err)
	}
	if w.reactionHost == nil || w.reactionHost.Runner() == nil {
		t.Fatal("the root built no Reaction Runner")
	}
	// Config.Events is the engine's own serializing seam, wrapped once by the root (ADR 0111 decision
	// 8): wrapping it again answers the same sink, so the engine and the MCP dial owner share its mutex.
	if apogee.SerializeEvents(w.cfg.Events) != w.cfg.Events {
		t.Fatalf("Config.Events = %T, want the engine's serializing seam the root wrapped once", w.cfg.Events)
	}
	serial, ok := w.cfg.Events.(interface{ Unwrap() apogee.EventSink })
	if !ok {
		t.Fatalf("Config.Events = %T, want a seam that unwraps to the chain beneath it", w.cfg.Events)
	}
	// Beneath it, the live Event journal's sink is outermost (ADR 0103 decision 1) and the root's own:
	// unwrapped, it holds the stats recorder over the Runner — the journal never sits inside the Runner.
	journal, ok := serial.Unwrap().(*liveJournalSink)
	if !ok || journal != w.events {
		t.Fatalf("the serial seam's inner = %T, want the root's own live Event journal sink outermost", serial.Unwrap())
	}
	sink, ok := journal.inner.(statsSink)
	if !ok || sink.inner != domain.EventSink(w.reactionHost.Runner()) {
		t.Fatalf("the journal sink's inner = %T, want the stats recorder over the root's own *reactions.Runner",
			journal.inner)
	}
	// And an Event emitted before wireSession has installed a tool set at all — the first beat of a
	// cold start — is forwarded: the Runner holds no handle on the registry to dereference.
	w.cfg.Events.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	_ = w.reactionHost.Close()
}

// A webhook Reaction's `headers-env:` names a variable holding a token, and the execution tools
// drop it from the environment they hand a subprocess for exactly the reason an `api-key-env:`
// variable is dropped: a token a `terminal` child can read is a token the model can read.
func TestRootWiringScrubsHookHeaderVariables(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	w := newRootWiring(config.Options{
		Workspace: workspace,
		Servers:   []config.ServerEntry{{Name: "here", Endpoint: "http://127.0.0.1:1111", APIKeyEnv: "SERVER_KEY"}},
		Reactions: []domain.Reaction{{
			ID:     "notify",
			Origin: domain.OriginUser,
			Class:  domain.ClassObserve,
			On:     []reactions.Event{reactions.TurnFinished},
			Handler: domain.WebhookHandler{
				URL:        "https://hooks.example.com/notify",
				HeadersEnv: map[string]string{"Authorization": "HOOK_TOKEN"},
			},
			Timeout: time.Second,
		}},
	}, domain.ModeAskBefore, stateRoots{config: t.TempDir(), workspace: workspace})
	if err := w.resolveConfig(); err != nil {
		t.Fatalf("resolveConfig: %v", err)
	}
	t.Cleanup(func() { _ = w.reactionHost.Close() })
	for _, want := range []string{"SERVER_KEY", "HOOK_TOKEN"} {
		if !slices.Contains(w.cfg.SecretEnvVars, want) {
			t.Errorf("Config.SecretEnvVars = %v, want it to carry %q", w.cfg.SecretEnvVars, want)
		}
	}
}

// Every structured key's apply re-reads the config file through [settingsApplier.fileConfig], so a
// file the loader can no longer parse has to cost each of the six callers exactly what it cost them
// before they shared one read: the loader's own sentence, dressed only where that caller dresses it.
func TestSettingsApplierReloadsRefuseAnUnparseableFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("servers: [\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	_, loadErr := config.LoadFileConfig(path, os.ReadFile, func(string) {})
	if loadErr == nil {
		t.Fatal("the fixture parses; want a file the loader refuses")
	}
	want := loadErr.Error()

	// A fully composed applier over the unparseable file: each reload answers at the read, before it
	// touches any member, so the members' own fixtures never come into it.
	a := fakeApplier(t)
	a.configPath = path
	// Each row takes the subtest's t so a row-specific failure is attributed to its own subtest.
	for _, tc := range []struct {
		name string
		run  func(t *testing.T) error
	}{
		{"reloadSystemPrompt", func(*testing.T) error { return a.reloadSystemPrompt() }},
		{"reloadServers", func(t *testing.T) error {
			moved, err := a.reloadServers()
			if moved {
				t.Error("reloadServers reported a moved token bound off a file it refused")
			}
			return err
		}},
		{"requestMCP", func(t *testing.T) error {
			err := a.requestMCP(true)
			if a.mcp.isDialQueued() {
				t.Error("requestMCP queued a dial off a file it refused")
			}
			return err
		}},
		{"reloadReactions", func(*testing.T) error { return a.reloadReactions() }},
		{"reloadModelProfiles", func(*testing.T) error { return a.reloadModelProfiles() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(t)
			if err == nil {
				t.Fatalf("%s applied an unparseable file; want the loader's refusal", tc.name)
			}
			if got := err.Error(); got != want {
				t.Errorf("%s error = %q, want the loader's own sentence %q", tc.name, got, want)
			}
		})
	}

	// readmitMCP is the one caller that dresses the refusal rather than returning it: this half cannot
	// fail the row, so a file it cannot parse requests nothing and says so. The note is the refusal
	// alone.
	if got, wantNote := a.readmitMCP(), mcpNoteFor(mcpReconnectFailed(loadErr)); got != wantNote {
		t.Errorf("readmitMCP note = %q, want %q", got, wantNote)
	}
}

// unparseableMCPFixture is docs live on its own configured endpoint, resolved from a config file that
// is then broken: the layered config refuses to load, and the server has no dial to queue.
func unparseableMCPFixture(t *testing.T) (*mcpFixture, *fakeMCPSession, string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)
	old := &fakeMCPSession{tools: []apogee.Tool{mcpFixtureTool{name: "docs__echo"}}}
	fixture := newMCPFixtureWith([]mcpEntry{{config: resolvedMCPServer(t, path, "docs"), session: old}}, "",
		func([]mcp.ServerConfig) (mcpSession, error) { return &fakeMCPSession{}, nil })
	writeSettingsFixture(t, path, "servers: [\n")
	_, loadErr := config.LoadFileConfig(path, os.ReadFile, func(string) {})
	if loadErr == nil {
		t.Fatal("the fixture parses; want a file the loader refuses")
	}
	return fixture, old, path, loadErr
}

// A url-safety deny lands on the keystroke even when the config file does not parse (ADR 0109
// decision 5): the live session on the newly denied endpoint is closed before Apply returns, and the
// row names it before it reports the file it could not read.
func TestURLSafetyDenyWithAnUnreadableConfigClosesTheDeniedSession(t *testing.T) {
	t.Parallel()
	fixture, old, path, loadErr := unparseableMCPFixture(t)
	spy := &applySettingSpy{}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path

	note, err := applySettingFor(applier)("url-safety.deny-hosts", "[mcp.example.com]")

	if err != nil {
		t.Fatalf("apply url-safety.deny-hosts: %v", err)
	}
	want := toolRosterNote + "; mcp server docs disconnected — its endpoint is denied" +
		mcpNoteFor(mcpReconnectFailed(loadErr))
	if note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	if !old.isRetired() {
		t.Error("an unreadable config kept the denied server's session answering calls")
	}
	if got := fixture.set.session("docs"); got != nil {
		t.Errorf("the holder still carries %p for docs after the deny; want no live entry", got)
	}
}

// A url-safety deny of a server's CONFIGURED endpoint lands on the keystroke even when the config file
// does not parse: the deny half reads the holder's own last-requested servers, never the file, so
// docs' dial in flight to the endpoint the edit closes is superseded, the row names docs before it
// reports the file it could not read, and the superseded dial's session is closed when it returns,
// never installed.
func TestURLSafetyDenyWithAnUnreadableConfigClosesTheConfiguredServer(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeSettingsFixture(t, path, mcpServersFixture)
	dial := newGatedDial("docs")
	fixture := newMCPFixtureDialling(nil, "", dial.connect)
	spy := &applySettingSpy{}
	if err := fixture.set.request([]mcp.ServerConfig{resolvedMCPServer(t, path, "docs")}, openGuard, false); err != nil {
		t.Fatalf("request docs: %v", err)
	}
	finished := runJobsAsync(fixture.set.takeWork())
	awaitClosed(t, dial.entered, "the dial to docs to start")
	writeSettingsFixture(t, path, "servers: [\n")
	_, loadErr := config.LoadFileConfig(path, os.ReadFile, func(string) {})
	if loadErr == nil {
		t.Fatal("the fixture parses; want a file the loader refuses")
	}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path

	note, err := applySettingFor(applier)("url-safety.deny-hosts", "[mcp.example.com]")

	if err != nil {
		t.Fatalf("apply url-safety.deny-hosts: %v", err)
	}
	want := toolRosterNote + "; mcp server docs disconnected — its endpoint is denied" +
		mcpNoteFor(mcpReconnectFailed(loadErr))
	if note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	close(dial.release)
	awaitClosed(t, finished, "the superseded dial to return")
	outcomes, err := drainMCP(t, fixture.set, fixture.tools, spy)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if len(outcomes) != 0 {
		t.Errorf("outcomes = %q, want none: the deny superseded docs' dial", outcomeNotes(outcomes))
	}
	if !dial.session.isClosed() {
		t.Error("the superseded dial's session to the denied endpoint was left open")
	}
	if got := fixture.set.session("docs"); got != nil {
		t.Errorf("the holder carries %p for docs after the deny; want no live entry", got)
	}
}

// The same deny refused mid-Turn: the swap door refuses, but the session still closes, and the row's
// error still names the server the edit disconnected.
func TestURLSafetyDenyRefusedMidTurnWithAnUnreadableConfigNamesTheServer(t *testing.T) {
	t.Parallel()
	fixture, old, path, _ := unparseableMCPFixture(t)
	busy := errors.New("input pending: the tool set can only be swapped between runs")
	spy := &applySettingSpy{swapErr: busy}
	applier := fakeApplier(t)
	applier.engine = spy
	applier.tools = fixture.tools
	applier.mcp = fixture.set
	applier.configPath = path

	_, err := applySettingFor(applier)("url-safety.deny-hosts", "[mcp.example.com]")

	if err == nil {
		t.Fatal("apply url-safety.deny-hosts mid-Turn: want the engine's refusal, got none")
	}
	if !errors.Is(err, busy) {
		t.Errorf("apply error = %v, want it to wrap the engine's refusal", err)
	}
	if clause := "mcp server docs disconnected — its endpoint is denied"; !strings.Contains(err.Error(), clause) {
		t.Errorf("apply error = %q, want it to carry %q", err, clause)
	}
	if !old.isRetired() {
		t.Error("a host-list swap refused mid-Turn with an unreadable config kept the denied server answering")
	}
	if got := fixture.set.session("docs"); got != nil {
		t.Errorf("the holder still carries %p for docs after the deny; want no live entry", got)
	}
}

// A live apply reads the pane's value through the registry row's Set — the ONE admission the writer
// judged the same keystrokes by — onto a scratch Options, so what is refused is refused in the
// writer's own sentence (the key's validator where it has one, the kind's where the kind is the whole
// contract), what is accepted lands typed on the field the row reads, an empty value lands the row's
// own Default, and a key with no spelled inverse is the dispatcher's refusal rather than a reading
// of its own.
func TestLandSettingIsTheRowsOwnReading(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, key, value string
		want             func(config.Options) bool
		wantErr          string
	}{
		{name: "a bool lands typed", key: "auto-compact", value: " false ",
			want: func(o config.Options) bool { return !o.AutoCompact }},
		{name: "a count lands typed", key: "delegate-max-steps", value: "80",
			want: func(o config.Options) bool { return o.DelegateMaxSteps == 80 }},
		{name: "a list lands typed", key: "tools.disabled", value: "grep, view_diff",
			want: func(o config.Options) bool { return slices.Equal(o.ToolsDisabled, []string{"grep", "view_diff"}) }},
		{name: "a block field lands on its block", key: "present.port", value: "8080",
			want: func(o config.Options) bool { return o.Present.Port == 8080 }},
		{name: "an empty value lands the row's Default", key: "sub-agents-choice", value: "",
			want: func(o config.Options) bool { return o.SubAgentsChoice == config.SubAgentsChoiceFixed }},
		{name: "a bool that is not one is the kind's sentence", key: "bypass", value: "yes please",
			wantErr: `bypass is true or false, not "yes please"`},
		{name: "a negative count is the validator's sentence", key: "context-window", value: "-1",
			wantErr: `invalid context-window "-1"`},
		{name: "a row with no spelled inverse is the dispatcher's refusal", key: "context-files.enable", value: "true",
			wantErr: "context-files.enable cannot be applied to the running session"},
		{name: "a key that is not a setting is the dispatcher's refusal", key: "nonsense", value: "1",
			wantErr: "nonsense cannot be applied to the running session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			landed, err := landSetting(tt.key, tt.value)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("landSetting(%s, %q): err = %v, want it to contain %q", tt.key, tt.value, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("landSetting(%s, %q): %v", tt.key, tt.value, err)
			}
			if !tt.want(landed) {
				t.Errorf("landSetting(%s, %q) landed %+v; the row's field did not take the value", tt.key, tt.value, landed)
			}
		})
	}
}

// TestReloadRecomputesTheSecretScrub pins the credential scrub on the live reload (ADR 0104 §12):
// either of the `mcp-servers:` and `reactions:` applies re-reads the layered set, and every token
// variable an adopted repo entry names — a server's `headers-env:`, a webhook reaction's — joins the
// live holder the execution tools read per call, while the names the session started with stay.
func TestReloadRecomputesTheSecretScrub(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"mcp-servers", "reactions"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			projectRoot := projectroot.Resolve(t.TempDir(), "")
			projectFile := config.ProjectFilePath(projectRoot)
			if err := os.MkdirAll(filepath.Dir(projectFile), 0o700); err != nil {
				t.Fatalf("create the project's .apogee: %v", err)
			}
			writeSettingsFixture(t, projectFile, projectWikiServerYAML+
				"reactions:\n"+
				"  - id: bell\n"+
				"    on: [approval-requested]\n"+
				"    run:\n"+
				"      url: https://hooks.example.com/apogee\n"+
				"      headers-env:\n"+
				"        Authorization: BELL_WEBHOOK_TOKEN\n")
			applier := fakeApplier(t)
			applier.roots.project = projectRoot
			applier.secretEnv = apogee.NewSecretEnv([]string{"BOX_KEY"})
			adoptEveryProposal(t, applier.configPath, projectRoot)

			_, err := applySettingFor(applier)(key, "1")

			if err != nil {
				t.Fatalf("apply %s: %v", key, err)
			}
			want := []string{"BOX_KEY", "BELL_WEBHOOK_TOKEN", "WIKI_MCP_TOKEN"}
			if got := applier.secretEnv.Names(); !slices.Equal(got, want) {
				t.Errorf("scrub after the %s reload = %q, want %q — the startup name kept, both adopted "+
					"tokens joined", key, got, want)
			}
		})
	}
}
