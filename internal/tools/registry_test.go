package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
)

func TestNewDefaultRegistry_HoldsTheBuiltInTools(t *testing.T) {
	t.Parallel()

	registry := NewDefaultRegistry(t.TempDir())

	for _, name := range []string{
		"read_file", "write_file", "list_dir", "grep", "find_files",
		"single_find_and_replace", "multi_find_and_replace", "edit_existing_file",
		"view_diff", "copy_file", "move_file", "delete_file",
		"terminal", "python_exec",
		"git_branch", "git_commit", "git_diff_range", "git_status", "git_log", "git_show",
		"diagnostics", "run_tests",
		"web_fetch", "http_request", "web_search",
		"sub_agent", "task_list",
	} {
		if _, ok := registry.Lookup(name); !ok {
			t.Errorf("default registry is missing %q", name)
		}
	}

	// ask_user (no Asker) and present_document (no Presenter) are omitted when NewDefaultRegistry
	// uses a zero HostTools, so the default set is 27 (22 base/exec/git/diag/tests + 3 network +
	// sub_agent + task_list).
	if got := len(registry.All()); got != 27 {
		t.Errorf("default registry holds %d tools, want 27", got)
	}
	if _, ok := registry.Lookup("ask_user"); ok {
		t.Error("ask_user must NOT be registered without an Asker")
	}
	if _, ok := registry.Lookup("present_document"); ok {
		t.Error("present_document must NOT be registered without a Presenter")
	}
}

func TestNewDefaultRegistry_MenuOrderIsDeterministic(t *testing.T) {
	t.Parallel()

	registry := NewDefaultRegistry(t.TempDir())

	want := []string{
		"read_file", "write_file", "list_dir", "grep", "find_files",
		"single_find_and_replace", "multi_find_and_replace", "edit_existing_file",
		"view_diff", "copy_file", "move_file", "delete_file",
		"terminal", "python_exec",
		"git_branch", "git_commit", "git_diff_range", "git_status", "git_log", "git_show",
		"diagnostics", "run_tests",
		"web_fetch", "http_request", "web_search",
		"sub_agent", "task_list",
	}
	for i, tool := range registry.All() {
		if tool.Name() != want[i] {
			t.Errorf("tool %d = %q, want %q", i, tool.Name(), want[i])
		}
	}
}

func TestNewDefaultRegistryWithHost_RegistersAskUserOnlyWithAsker(t *testing.T) {
	t.Parallel()

	// No Asker ⇒ ask_user absent.
	if _, ok := NewDefaultRegistryWithHost(t.TempDir(), HostTools{}).Lookup("ask_user"); ok {
		t.Error("ask_user must be absent without an Asker")
	}

	// An Asker ⇒ ask_user present, appended after the network tools (last in the menu).
	reg := NewDefaultRegistryWithHost(t.TempDir(), HostTools{Asker: stubAsker{}})
	if _, ok := reg.Lookup("ask_user"); !ok {
		t.Fatal("ask_user must be present with an Asker")
	}
	all := reg.All()
	if got := all[len(all)-1].Name(); got != "ask_user" {
		t.Errorf("ask_user should be last in the menu, got last = %q", got)
	}
	if got := len(all); got != 28 {
		t.Errorf("registry with Asker holds %d tools, want 28", got)
	}
}

func TestNewDefaultRegistryWithHost_RegistersPresentDocumentOnlyWithPresenter(t *testing.T) {
	t.Parallel()

	// No Presenter ⇒ present_document absent (a headless host never offers a document-showing
	// affordance nobody can honour — ADR 0019).
	if _, ok := NewDefaultRegistryWithHost(t.TempDir(), HostTools{}).Lookup("present_document"); ok {
		t.Error("present_document must be absent without a Presenter")
	}

	// A Presenter alone ⇒ present_document present; ask_user stays absent (the two delegates are
	// independent).
	reg := NewDefaultRegistryWithHost(t.TempDir(), HostTools{Presenter: stubPresenter{}})
	if _, ok := reg.Lookup("present_document"); !ok {
		t.Fatal("present_document must be present with a Presenter")
	}
	if _, ok := reg.Lookup("ask_user"); ok {
		t.Error("ask_user must stay absent when only a Presenter is configured")
	}
	if got := len(reg.All()); got != 28 {
		t.Errorf("registry with a Presenter holds %d tools, want 28", got)
	}

	// Both delegates ⇒ both tools, present_document last in the menu.
	both := NewDefaultRegistryWithHost(t.TempDir(), HostTools{Asker: stubAsker{}, Presenter: stubPresenter{}}).All()
	if got := len(both); got != 29 {
		t.Errorf("registry with both delegates holds %d tools, want 29", got)
	}
	if got := both[len(both)-1].Name(); got != "present_document" {
		t.Errorf("present_document should be last in the menu, got last = %q", got)
	}
}

// TestNewDefaultRegistryWithHost_ThreadsURLGuardIntoNetworkTools pins the assembly seam the
// url-filter marker's vouching rests on: the marker asserts every outbound URL passed THE
// HOST's URLGuard (ADR 0012 Amendment 2026-07-25(a)), which is false the moment the registry
// hands a network tool a guard that is not the host's. The zero URLGuard still has the SSRF
// floor on — and the composition root currently passes exactly that — so replacing
// host.URLGuard with security.URLGuard{} at one of the three call sites would drop an
// embedder's DenyHosts policy SILENTLY: the tool set still assembles, every other registry
// test still passes, and only the embedder's own allow/deny policy quietly stops applying.
//
// The DENY WORDING is the load-bearing assertion, not merely "an error": a dropped guard
// leaves the zero value, whose floor refuses this host too (it does not resolve), so a test
// that only asked for a url-safety refusal would stay green through exactly the regression it
// exists to catch. Only "host … is denied" proves the HOST's policy is what refused.
func TestNewDefaultRegistryWithHost_ThreadsURLGuardIntoNetworkTools(t *testing.T) {
	t.Parallel()

	const deniedHost = "blocked.example"

	// The host's policy: one denied host, built the way a CONFIGURED policy is built — through
	// security.NewURLGuard, from an entry spelled as a human writes one into `url-safety:`
	// (mixed case, a trailing root dot). That makes the table pin the whole path a config deny
	// travels: normalised at guard construction, threaded into every network tool, and biting on
	// the host the transport would actually dial. The injected resolver answers a public address
	// for every name, so the test stays hermetic (no DNS) even though the deny check fires first
	// — a future reordering that let the floor run ahead of it cannot turn this into a lookup.
	guard := security.NewURLGuard(nil, []string{"Blocked.EXAMPLE."}).
		WithResolver(func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		})
	registry := NewDefaultRegistryWithHost(t.TempDir(), HostTools{
		URLGuard: guard,
		// web_search never takes a URL from the model: the CONFIGURED endpoint is the only
		// host it ever requests, so that is where its guard threading shows.
		WebSearchEndpoint: "https://" + deniedHost + "/s",
	})

	cases := []struct {
		tool string
		args map[string]any
	}{
		{tool: "web_fetch", args: map[string]any{"url": "https://" + deniedHost + "/"}},
		{tool: "http_request", args: map[string]any{"url": "https://" + deniedHost + "/"}},
		{tool: "web_search", args: map[string]any{"query": "needle"}},
	}

	// A future fourth network tool must be threaded too, so the table is required to cover
	// every EffectNetwork tool in the default set rather than trusting an author to remember.
	covered := make(map[string]bool, len(cases))
	for _, tc := range cases {
		covered[tc.tool] = true
	}
	for _, tool := range DefaultToolsWithHost(t.TempDir(), HostTools{}) {
		ext, ok := tool.(domain.ExternalEffectTool)
		if !ok || ext.ExternalEffect() != domain.EffectNetwork {
			continue
		}
		if !covered[tool.Name()] {
			t.Errorf("%q declares EffectNetwork but no row of this table drives it: add one, so the host's URLGuard is pinned as arriving in that tool too", tool.Name())
		}
	}

	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			t.Parallel()

			tool, ok := registry.Lookup(tc.tool)
			if !ok {
				t.Fatalf("%q is not in the default registry", tc.tool)
			}

			res, err := tool.Execute(context.Background(), domain.ToolCall{
				ID: "c1", Tool: tc.tool, Arguments: jsonArgs(t, tc.args),
			})

			if err != nil {
				t.Fatalf("a blocked URL is not caller cancellation, so it must not be a Go error: %v", err)
			}
			if !res.IsError {
				t.Fatalf("%q did not refuse the host the embedder denied: the host's URLGuard never reached the tool: %q", tc.tool, res.Content)
			}
			if !strings.Contains(res.Content, "url-safety") {
				t.Errorf("%q: the refusal must come from url-safety: %q", tc.tool, res.Content)
			}
			if !strings.Contains(res.Content, "is denied") {
				t.Errorf("%q: the refusal must be the HOST's DenyHosts policy, not the zero guard's floor refusing an unresolvable host: %q", tc.tool, res.Content)
			}
			if !strings.Contains(res.Content, deniedHost) {
				t.Errorf("%q: the refusal should name the denied host for diagnosability: %q", tc.tool, res.Content)
			}
		})
	}
}

func TestDefaultTools_DeclareReadOnlyNature(t *testing.T) {
	t.Parallel()

	want := map[string]bool{
		"read_file":  true,
		"list_dir":   true,
		"grep":       true,
		"find_files": true,  // naming files is a read, like grep's reading of them
		"write_file": false, // the lone write tool: must gate through Approval (P1.2)
		// File-editing family (P3.7): writers gate, diff reads.
		"single_find_and_replace": false,
		"multi_find_and_replace":  false,
		"edit_existing_file":      false,
		"view_diff":               true,
		// File operations (2026-08-10): moving or removing bytes that already exist is still a
		// write — all three must gate, like every other member of the family.
		"copy_file":   false,
		"move_file":   false,
		"delete_file": false,
		// Execution tools (P3.8): write-capable subprocess tools — the loop confines/gates
		// them, so they must not declare read-only.
		"terminal":    false,
		"python_exec": false,
		// Git tools (P3.9): branch/commit mutate the repo (write-capable); diff-range is a
		// harmless read. Its read-only DECLARATION is an honest statement about the tool; what
		// decides the class is the readOnlySubprocess marker it carries (§4 amended 2026-09-06),
		// which the ladder gives the read-only row in every mode — Plan offers and runs it, Auto
		// runs it unconfined.
		"git_branch":     false,
		"git_commit":     false,
		"git_diff_range": true,
		// git_status and git_log (2026-08-10) report the working tree and the history and mutate
		// nothing — the same declaration-vs-marker split as git_diff_range.
		"git_status": true,
		"git_log":    true,
		// git_show (2026-09-15) reads one file at a revision and mutates nothing — the same
		// declaration-vs-marker split again.
		"git_show": true,
		// Diagnostics (P3.10): inspects only — read-only, same declaration-vs-marker split as
		// git_diff_range (the go vet half shells out, so the call takes the subprocess row).
		"diagnostics": true,
		// run_tests (2026-08-10): a suite runs the project's OWN code, which writes — so unlike
		// diagnostics it declares no read-only nature and takes terminal's disposition.
		"run_tests": false,
		// Network tools (P3.11): external-effect, write-capable (the loop gates/auto-runs them
		// by effect kind, not read-only) — they must NOT declare read-only.
		"web_fetch":    false,
		"http_request": false,
		"web_search":   false,
		// sub_agent (P3.13): the recursion point carries NO disposition marker — it is not
		// read-only (its blast radius is owned per-child-call one level down, ADR 0013).
		"sub_agent": false,
		// task_list (ADR 0072): writing down what you mean to do touches nothing the host owns —
		// read-only, ungated in every mode and offered in Plan.
		"task_list": true,
		// ask_user (P3.11): asking a question writes nothing — read-only, runs in Plan.
		"ask_user": true,
		// present_document (ADR 0019): showing a document writes nothing — read-only, runs in
		// Plan, mode-independent through the Presenter.
		"present_document": true,
		// The Console family (ADR 0059) splits along this line rather than sitting on one side of
		// it. open and send are write-capable: a shell executes what it is sent, so the subprocess
		// marker outranks any declaration and the call is confined or gated per send. read and
		// close take the read-only floor and run in Plan — close too, which reads oddly for a tool
		// that kills a process and is nonetheless right: the blast radius the class measures is
		// what a call leaves BEHIND, and closing a Console leaves strictly less behind than
		// opening one did. They are asserted on a LIFTED roster because all four ship default-off.
		"console_open":  false,
		"console_send":  false,
		"console_read":  true,
		"console_close": true,
	}

	lifted := HostTools{Asker: stubAsker{}, Presenter: stubPresenter{}, Enabled: consoleFamilyNames}
	for _, tool := range DefaultToolsWithHost(t.TempDir(), lifted) {
		if got := domain.IsReadOnly(tool); got != want[tool.Name()] {
			t.Errorf("IsReadOnly(%q) = %v, want %v", tool.Name(), got, want[tool.Name()])
		}
	}
}

// TestHostToolsDisabled_DropsExactlyTheListedTools pins the roster switch (`tools.disabled:`): the
// named tools leave the menu, everything else keeps its place and its order, and both halves of
// "disabled" hold at once — the set the model is OFFERED and the set a call can RESOLVE against are
// the same registry, so a tool that is not offered cannot be dispatched either.
func TestHostToolsDisabled_DropsExactlyTheListedTools(t *testing.T) {
	t.Parallel()

	full := NewDefaultRegistry(t.TempDir()).All()
	registry := NewDefaultRegistryWithHost(t.TempDir(), HostTools{Disabled: []string{"view_diff", "python_exec"}})

	for _, name := range []string{"view_diff", "python_exec"} {
		if _, ok := registry.Lookup(name); ok {
			t.Errorf("%q is disabled but a call could still resolve it", name)
		}
	}
	var offered []string
	for _, tool := range registry.All() {
		offered = append(offered, tool.Name())
	}
	if len(offered) != len(full)-2 {
		t.Fatalf("disabling two tools left %d of %d", len(offered), len(full))
	}
	// Everything else survives, in unchanged menu order.
	want := make([]string, 0, len(full))
	for _, tool := range full {
		if name := tool.Name(); name != "view_diff" && name != "python_exec" {
			want = append(want, name)
		}
	}
	for i, name := range offered {
		if name != want[i] {
			t.Errorf("tool %d = %q, want %q — the switch must subtract, never reorder", i, name, want[i])
		}
	}
}

// TestHostToolsDisabled_EmptyAndUnknownChangeNothing pins the two no-ops the key must have: the
// default (nothing listed) is the whole roster, and a name that is no tool disables nothing rather
// than failing the assembly — reporting the typo is the host's job, not this one's.
func TestHostToolsDisabled_EmptyAndUnknownChangeNothing(t *testing.T) {
	t.Parallel()

	full := len(NewDefaultRegistry(t.TempDir()).All())
	for _, tc := range []struct {
		name     string
		disabled []string
	}{
		{name: "nil", disabled: nil},
		{name: "empty", disabled: []string{}},
		{name: "unknown name", disabled: []string{"grepp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := NewDefaultRegistryWithHost(t.TempDir(), HostTools{Disabled: tc.disabled}).All()
			if len(got) != full {
				t.Errorf("roster holds %d tools, want the full %d", len(got), full)
			}
		})
	}
}

// TestHostToolsDisabled_TrimsTheNamesItIsGiven pins the forgiveness the key needs: the list reaches
// the assembly from a YAML sequence a human wrote, so a stray space around a name is a spelling of
// that name rather than a different tool.
func TestHostToolsDisabled_TrimsTheNamesItIsGiven(t *testing.T) {
	t.Parallel()

	registry := NewDefaultRegistryWithHost(t.TempDir(), HostTools{Disabled: []string{"  grep  "}})
	if _, ok := registry.Lookup("grep"); ok {
		t.Error("a name written with surrounding spaces must still disable its tool")
	}
}

// TestKnownToolNamesCoversTheComposedSet pins the catalogue a host checks a configured name against
// to the assembly itself: every tool a fully-composed registry holds must be a name KnownToolNames
// answers for, or a valid `tools.disabled:` entry would be reported to the user as a typo.
//
// Since the Console family (ADR 0059) the two sets are no longer the same size, and the gap is the
// point: known = composed + the tools registered DEFAULT-OFF. A default-off tool must be a name
// apogee knows precisely because `tools.enabled:` exists to name one — the day KnownToolNames
// stopped listing it, the only valid entry for that key would be reported as a typo.
func TestKnownToolNamesCoversTheComposedSet(t *testing.T) {
	t.Parallel()

	known := make(map[string]bool)
	for _, name := range KnownToolNames() {
		known[name] = true
	}
	composed := DefaultToolsWithHost(t.TempDir(), HostTools{
		Asker: stubAsker{}, Presenter: stubPresenter{}, SkillLookup: &stubLookup{},
	})
	for _, tool := range composed {
		if !known[tool.Name()] {
			t.Errorf("%q is a built-in tool but KnownToolNames does not list it", tool.Name())
		}
	}

	offMenu := make(map[string]bool)
	for _, tool := range builtinTools(t.TempDir(), HostTools{}) {
		if domain.IsDefaultOff(tool) {
			offMenu[tool.Name()] = true
		}
	}
	for _, name := range consoleFamilyNames {
		if !known[name] {
			t.Errorf("%q ships default-off but KnownToolNames does not list it: `tools.enabled: [%s]` would be reported as a typo", name, name)
		}
		if !offMenu[name] {
			t.Errorf("%q must declare itself default-off — the Console family is not on the composed menu", name)
		}
	}
	for _, tool := range composed {
		if offMenu[tool.Name()] {
			t.Errorf("%q is registered default-off but reached the composed menu", tool.Name())
		}
	}

	if got, want := len(KnownToolNames()), len(composed)+len(offMenu); got != want {
		t.Errorf("KnownToolNames lists %d names for %d composed tools plus %d default-off, want %d", got, len(composed), len(offMenu), want)
	}
}

// consoleFamilyNames is the Console family in menu order — the four tools ADR 0059 registers and
// ADR 0057's build rung leaves off the default menu until configuration lifts them.
var consoleFamilyNames = []string{"console_open", "console_send", "console_read", "console_close"}

// TestNewDefaultRegistry_OmitsTheConsoleFamily pins the default-off rung where a model meets it: an
// unlifted registry cannot LOOK UP a console tool either, so a call naming one cannot resolve — the
// set the model is offered and the set a call resolves against are one registry.
func TestNewDefaultRegistry_OmitsTheConsoleFamily(t *testing.T) {
	t.Parallel()

	registry := NewDefaultRegistry(t.TempDir())
	for _, name := range consoleFamilyNames {
		if _, ok := registry.Lookup(name); ok {
			t.Errorf("%q ships default-off but a call could resolve it with nothing lifting it", name)
		}
	}
	if got := len(registry.All()); got != 27 {
		t.Errorf("default registry holds %d tools, want the 27 it held before the Console family — a default-off family must not grow the default menu", got)
	}
}

// TestHostToolsEnabled_LiftsTheConsoleFamilyInMenuOrder pins the lift itself: the global
// `tools.enabled:` key puts all four back, at the END of the menu where builtinTools assembles
// them, so a lifted roster is the default one plus the family rather than a reshuffle of it.
func TestHostToolsEnabled_LiftsTheConsoleFamilyInMenuOrder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	base := rosterNamesOf(DefaultTools(root))
	lifted := DefaultToolsWithHost(root, HostTools{Enabled: consoleFamilyNames})

	want := base + ",console_open,console_send,console_read,console_close"
	if got := rosterNamesOf(lifted); got != want {
		t.Errorf("lifted menu = %q, want %q", got, want)
	}
}

// TestRosterConflicts_ConsoleFamilyNamedBothWays pins the fail-closed tie on a default-off tool,
// where it bites hardest: `enabled:` is the only thing that could have lifted console_open, so a
// same-scope `disabled:` entry leaves it exactly where the build left it — and the user is told,
// because a roster that silently ignored half of what it was given is unreadable.
func TestRosterConflicts_ConsoleFamilyNamedBothWays(t *testing.T) {
	t.Parallel()

	deltas := RosterDeltas{Global: domain.ToolRosterDelta{
		Enabled:  []string{"console_open"},
		Disabled: []string{"console_open"},
	}}

	conflicts := RosterConflicts(deltas)
	if len(conflicts) != 1 || conflicts[0].Tool != "console_open" || conflicts[0].Scope != RosterScopeGlobal {
		t.Fatalf("RosterConflicts = %+v, want one global conflict on console_open", conflicts)
	}

	kept, alsoConflicts := EffectiveRoster(builtinTools(t.TempDir(), HostTools{}), deltas)
	if len(alsoConflicts) != len(conflicts) {
		t.Errorf("EffectiveRoster reported %d conflicts, RosterConflicts %d — the two must not drift", len(alsoConflicts), len(conflicts))
	}
	if strings.Contains(rosterNamesOf(kept), "console_open") {
		t.Error("console_open is named in both directions of one scope: disabled must win and leave it off the menu")
	}
}

// TestHostToolsSubAgentSeatChoice_ShapesTheRegisteredSubAgent pins the host seam for ADR 0069's
// `sub-agents-choice: model` gate. The flag changes the sub_agent VARIANT the assembly builds, not
// whether it is built: the tool is registered either way and the menu is the same length, so a host
// that never enables seat choice gets the roster it always got, byte-identical schema included.
func TestHostToolsSubAgentSeatChoice_ShapesTheRegisteredSubAgent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		seatChoice     bool
		wantSeatChoice bool
	}{
		{"fixed", false, false},
		{"model", true, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			reg := NewDefaultRegistryWithHost(root, HostTools{SubAgentSeatChoice: tc.seatChoice})
			tool, ok := reg.Lookup(SubAgentToolName)
			if !ok {
				t.Fatal("sub_agent must be registered whichever way the seat choice is set")
			}
			sub, ok := tool.(*SubAgent)
			if !ok {
				t.Fatalf("registered sub_agent is a %T, want *SubAgent", tool)
			}
			if got := sub.OffersSeatChoice(); got != tc.wantSeatChoice {
				t.Errorf("OffersSeatChoice = %v, want %v — the registry did not honour SubAgentSeatChoice", got, tc.wantSeatChoice)
			}
			if got := strings.Contains(string(sub.Schema()), "run_on"); got != tc.wantSeatChoice {
				t.Errorf("schema publishes run_on = %v, want %v", got, tc.wantSeatChoice)
			}
			if got, want := rosterNamesOf(DefaultToolsWithHost(root, HostTools{SubAgentSeatChoice: tc.seatChoice})), rosterNamesOf(DefaultTools(root)); got != want {
				t.Errorf("seat choice changed the menu:\n got: %s\nwant: %s", got, want)
			}
		})
	}
}

// TestHostToolsOfSubAgentContext_ShapesTheRegisteredSubAgent pins the host seam for the
// `sub-agents-context` gate, through the composer the Drivers build with: the gate changes the
// sub_agent VARIANT, never the menu, and off is the plain schema byte for byte.
func TestHostToolsOfSubAgentContext_ShapesTheRegisteredSubAgent(t *testing.T) {
	t.Parallel()

	for _, offered := range []bool{false, true} {
		t.Run(fmt.Sprintf("context %v", offered), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()

			set := DefaultToolsWithHost(root, HostToolsOf(domain.Config{}, false, offered, false))

			sub := findSubAgent(t, set)
			if got := sub.OffersContext(); got != offered {
				t.Errorf("OffersContext = %v, want %v — the registry did not honour the gate", got, offered)
			}
			if !offered && string(sub.Schema()) != string(NewSubAgent().Schema()) {
				t.Errorf("the gate off published %s, want the plain schema", sub.Schema())
			}
			if got, want := rosterNamesOf(set), rosterNamesOf(DefaultTools(root)); got != want {
				t.Errorf("the context gate changed the menu:\n got: %s\nwant: %s", got, want)
			}
		})
	}
}

// findSubAgent returns the sub_agent tool of a built-in set, failing when there is none.
func findSubAgent(t *testing.T, set []domain.Tool) *SubAgent {
	t.Helper()
	for _, tool := range set {
		if sub, ok := tool.(*SubAgent); ok {
			return sub
		}
	}
	t.Fatal("the built-in set carries no sub_agent")
	return nil
}

// HostToolsOf is the ONE translation from domain.Config into HostTools, shared by the engine's own
// default roster (internal/agent) and cmd/apogee's MCP-aware registryWithMCP. Before it existed the
// two composed the struct by hand, field-identical bar SubAgentSeatChoice, and nothing structural
// held them that way: a tool-NAMES equivalence between the two registries cannot, because a name
// depends only on the roster rungs and the three nil-gated delegates, so a dropped URLGuard,
// SecretEnvVars scrub or read-root mount leaves every tool name identical while the user's policy
// quietly stops applying on one of the two paths.
//
// So the pin is field-by-field: with every Config field this composer reads set to something
// non-zero and every gate on, every field of the struct it returns must come back non-zero — and
// every sub-field of its ReadMounts, each mount on its own. A field added to HostTools and missed
// by the composer fails here.
func TestHostToolsOfFillsEveryHostField(t *testing.T) {
	t.Parallel()

	host := reflect.ValueOf(HostToolsOf(domain.Config{
		URLAllowHosts:     []string{"allowed.example"},
		URLDenyHosts:      []string{"denied.example"},
		WebSearchEndpoint: "https://search.example/v1",
		Asker:             stubAsker{},
		Presenter:         stubPresenter{},
		SkillLookup:       &stubLookup{},
		DisabledTools:     []string{"run_terminal_cmd"},
		EnabledTools:      []string{"web_search"},
		Profile:           domain.ModelProfile{Tools: domain.ToolRosterDelta{Enabled: []string{"console_open"}}},
		SecretEnvVars:     []string{"SOME_PROVIDER_KEY"},
		SecretEnv:         domain.NewSecretEnv([]string{"SOME_PROVIDER_KEY"}),
		SecretValues:      domain.NewSecretValues(),
		ReadMounts: ReadMounts{
			Roots:   func() []string { return []string{t.TempDir()} },
			Scratch: func() string { return t.TempDir() },
			Virtual: func() map[string]fs.FS { return nil },
		},
	}, true, true, true))
	for _, name := range zeroHostFields(host) {
		t.Errorf("HostToolsOf left HostTools.%s zero for a Config that sets every field it "+
			"reads — a host policy that stops here is one the operator configured and never got", name)
	}
}

// zeroHostFields names every zero field of a HostTools value, descending into ReadMounts: a
// struct-level zero check on it passes with ONE of its three funcs set, so a composer that carried
// the disk roots and dropped the scratch root would slip past it. Each mount is checked on its own,
// named `ReadMounts.<field>`.
func zeroHostFields(host reflect.Value) []string {
	mountsType := reflect.TypeFor[ReadMounts]()
	var zero []string
	for i := range host.NumField() {
		field, name := host.Field(i), host.Type().Field(i).Name
		if field.Type() != mountsType {
			if field.IsZero() {
				zero = append(zero, name)
			}
			continue
		}
		for j := range field.NumField() {
			if field.Field(j).IsZero() {
				zero = append(zero, name+"."+mountsType.Field(j).Name)
			}
		}
	}
	return zero
}

// TestHostToolsOfLeavesSeatChoiceToTheCaller pins the three Driver policies this composer takes
// from its caller rather than from cfg: the engine passes both gates false and
// Config.OffersBackground, the composition root its own values. The argument alone decides — a
// Config.OffersBackground set the other way does not reach the field — and no argument reaches
// another's field.
func TestHostToolsOfLeavesSeatChoiceToTheCaller(t *testing.T) {
	t.Parallel()

	for _, seatChoice := range []bool{false, true} {
		for _, subAgentContext := range []bool{false, true} {
			for _, offersBackground := range []bool{false, true} {
				host := HostToolsOf(domain.Config{OffersBackground: !offersBackground},
					seatChoice, subAgentContext, offersBackground)
				if host.SubAgentSeatChoice != seatChoice || host.SubAgentContext != subAgentContext ||
					host.OffersBackground != offersBackground {
					t.Errorf("HostToolsOf(cfg, %v, %v, %v) = seat choice %v, context %v, background %v",
						seatChoice, subAgentContext, offersBackground,
						host.SubAgentSeatChoice, host.SubAgentContext, host.OffersBackground)
				}
			}
		}
	}
}

// TestHostToolsCarriesSecretEnvVars covers the credential half of that translation: the variables a
// host resolved out of its configured `api-key-env:` entries (two servers naming distinct ones) have
// to reach HostTools, because that is the only route by which the execution tools learn to drop them
// from a subprocess environment.
func TestHostToolsCarriesSecretEnvVars(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		cfg  domain.Config
		want []string
	}{
		{
			name: "two configured key variables both reach the tools",
			cfg:  domain.Config{SecretEnvVars: []string{"FIRST_KEY", "SECOND_KEY"}},
			want: []string{"FIRST_KEY", "SECOND_KEY"},
		},
		{
			name: "a config naming none leaves the scrub at apogee's own",
			cfg:  domain.Config{},
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := HostToolsOf(tc.cfg, false, false, false).SecretEnvVars; !slices.Equal(got, tc.want) {
				t.Errorf("HostToolsOf().SecretEnvVars = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestHostToolsOfCarriesTheRedactValues pins the seam through which the tools receive the engine's
// secret value set. The feed is bound AFTER the HostTools is composed — the order the engine runs
// in, since the tools are assembled before the Agent that owns the set — and rebound after a first
// read, so the rows prove HostToolsOf carries the feed's live read rather than a value taken at
// composition. A Config with no feed composes a nil func: no values, and nothing to check.
func TestHostToolsOfCarriesTheRedactValues(t *testing.T) {
	t.Parallel()

	t.Run("a bound feed reaches the tools and is read per use", func(t *testing.T) {
		t.Parallel()

		feed := domain.NewSecretValues()
		host := HostToolsOf(domain.Config{SecretValues: feed}, false, false, false)
		if host.SecretValues == nil {
			t.Fatal("HostToolsOf().SecretValues = nil for a Config carrying a feed")
		}
		if got := host.SecretValues(); got != nil {
			t.Errorf("SecretValues() before the Agent binds the feed = %q, want none", got)
		}

		feed.Bind(func() []string { return []string{"sk-first-value"} })
		if got := host.SecretValues(); !slices.Equal(got, []string{"sk-first-value"}) {
			t.Errorf("SecretValues() after the bind = %q, want the bound set", got)
		}
		feed.Bind(func() []string { return []string{"sk-second-value"} })
		if got := host.SecretValues(); !slices.Equal(got, []string{"sk-second-value"}) {
			t.Errorf("SecretValues() after a rebind = %q, want the set read now", got)
		}
	})

	t.Run("no feed yields no values", func(t *testing.T) {
		t.Parallel()

		if host := HostToolsOf(domain.Config{}, false, false, false); host.SecretValues != nil {
			t.Errorf("HostToolsOf().SecretValues = %v for a Config with no feed, want nil", host.SecretValues())
		}
	})
}

// TestHostToolsBuildsTheURLGuardFromTheConfiguredHosts covers the network half of that
// translation. Until this key existed the composer handed the tools a zero URLGuard, so the whole
// question was whether the SSRF floor was on; now the operator's own `url-safety:` hosts ride
// Config, and they reach the network tools through this one field or not at all. The deny is
// spelled the way a human writes one into config.yaml (mixed case, a trailing root dot) because
// the entry has to be normalised on the way in — an un-normalised list assembles a guard that
// looks configured and matches nothing.
func TestHostToolsBuildsTheURLGuardFromTheConfiguredHosts(t *testing.T) {
	t.Parallel()

	// Every name resolves to a public address, so the string-level allow/deny decisions under
	// test are reached without touching DNS.
	publicResolver := func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}

	t.Run("a configured deny reaches the guard", func(t *testing.T) {
		t.Parallel()

		guard := HostToolsOf(domain.Config{URLDenyHosts: []string{"Blocked.EXAMPLE."}}, false, false, false).
			URLGuard.WithResolver(publicResolver)

		if err := guard.Check("https://blocked.example/x"); !errors.Is(err, security.ErrURLBlocked) {
			t.Errorf("the configured deny never reached the tools' guard: %v", err)
		}
		if err := guard.Check("https://elsewhere.example/x"); err != nil {
			t.Errorf("the deny entry blocked a host it does not name: %v", err)
		}
	})

	t.Run("a configured allow list reaches the guard", func(t *testing.T) {
		t.Parallel()

		guard := HostToolsOf(domain.Config{URLAllowHosts: []string{"docs.example.com"}}, false, false, false).
			URLGuard.WithResolver(publicResolver)

		if err := guard.Check("https://docs.example.com/x"); err != nil {
			t.Errorf("the allowed host was refused: %v", err)
		}
		if err := guard.Check("https://elsewhere.example/x"); !errors.Is(err, security.ErrURLBlocked) {
			t.Errorf("a host outside the configured allow list was permitted: %v", err)
		}
	})

	t.Run("a config naming no hosts leaves the reach as it was", func(t *testing.T) {
		t.Parallel()

		guard := HostToolsOf(domain.Config{}, false, false, false).URLGuard
		if guard.AllowHosts != nil || guard.DenyHosts != nil {
			t.Errorf("an unconfigured Config produced host lists: allow=%q deny=%q", guard.AllowHosts, guard.DenyHosts)
		}
	})
}

// stubAsker is a no-op Asker for the registry tests (it is never called — the tests only
// check registration/ordering). ask_user's round-trip behaviour is covered in ask_user_test.go.
type stubAsker struct{}

func (stubAsker) Ask(context.Context, domain.AskRequest) (domain.AskAnswer, error) {
	return domain.AskAnswer{}, nil
}

// stubPresenter is a no-op Presenter for the registry tests (never called — the tests only
// check registration/ordering). present_document's behaviour lives in present_document_test.go.
type stubPresenter struct{}

func (stubPresenter) Present(context.Context, domain.PresentRequest) (domain.PresentOutcome, error) {
	return domain.PresentOutcome{}, nil
}

// IsExecutionCapable: this stub wires no opener at all, so it can execute nothing of the
// user's choosing.
func (stubPresenter) IsExecutionCapable() bool { return false }

// TestHostToolsReadTheSecretScrubPerCall pins the live half of the credential scrub (ADR 0104
// §12): the execution tools hold the host's SecretEnv rather than a copy of its list, so a name the
// host widens it by AFTER the roster was built is dropped from the very next child — no rebuild —
// while a holder never widened leaves the variable inherited.
func TestHostToolsReadTheSecretScrubPerCall(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_LIVE_SCRUB_TOKEN", "tok-adopted-mid-session")
	h, captured := capturedRunHost(t)
	holder := domain.NewSecretEnv(nil)
	terminal := findTool(t, builtinToolsWith(t.TempDir(), HostTools{SecretEnv: holder}, h), "terminal")

	if _, err := terminal.Execute(context.Background(), terminalCall("c1", "echo before")); err != nil {
		t.Fatalf("Execute before the widening: %v", err)
	}
	_, inheritedBefore := envValue(captured.Env, "APOGEE_TEST_LIVE_SCRUB_TOKEN")
	holder.Widen([]string{"APOGEE_TEST_LIVE_SCRUB_TOKEN"})
	if _, err := terminal.Execute(context.Background(), terminalCall("c2", "echo after")); err != nil {
		t.Fatalf("Execute after the widening: %v", err)
	}
	value, inheritedAfter := envValue(captured.Env, "APOGEE_TEST_LIVE_SCRUB_TOKEN")

	if !inheritedBefore {
		t.Error("the variable was dropped before any entry named it; only the widened scrub drops it")
	}
	if inheritedAfter {
		t.Errorf("APOGEE_TEST_LIVE_SCRUB_TOKEN = %q reached the child after the widening; the tool must "+
			"read the holder per call", value)
	}
}

// findTool is the tool named name in tools, failing the test when there is none.
func findTool(t *testing.T, tools []domain.Tool, name string) domain.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("no %s tool among %d", name, len(tools))
	return nil
}
