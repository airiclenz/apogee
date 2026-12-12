package tools

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// schemaProperties decodes the top-level property names of tool's JSON schema.
func schemaProperties(t *testing.T, tool domain.Tool) []string {
	t.Helper()
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tool.Schema(), &schema); err != nil {
		t.Fatalf("%s: schema does not decode: %v", tool.Name(), err)
	}
	keys := make([]string, 0, len(schema.Properties))
	for key := range schema.Properties {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// undeclaredArgKeys is the declared table of the built-in schema keys no tool gives an argument role
// (domain.ArgRole), each with the reason it has none. A key with no role is fully inspected by the
// dangerous-action guard — the safe default — so an entry here costs no coverage; what it records is
// that the key is not payload, prompt, read-source or shell-command text by oversight. It is keyed by
// schema spelling and matched under domain.ArgKeySpelling, the reduction the guard matches a call's
// keys with, so the table cannot classify a spelling the guard would read as a different key.
var undeclaredArgKeys = map[string]string{
	// Paths the tool reads, writes, moves or deletes through: the write and secret rules must see them.
	"path":        "a file or directory the tool reads, writes or deletes through",
	"paths":       "files or directories the tool reads through",
	"destination": "the path copy_file and move_file write to",
	"source":      "move_file's source, which the move deletes — a write target by another name (copy_file declares its own source a read source)",
	"files":       "the paths git_commit stages and commits",
	"output_path": "the file a sub-agent is expected to write",
	"out":         "where each fan_out helper writes its detail output",
	"over":        "the files or lines fan_out hands its helpers, which they act on",
	"context":     "the files every fan_out helper reads (sub_agent declares its own context a read source)",
	"workdir":     "the directory a command or program runs in",
	"include":     "a glob naming the files grep reads",
	"exclude":     "a glob naming the files grep skips",
	"url":         "the address the host fetches or sends a request to",

	// Text the host executes, types or hands to a program: never inert.
	"code":    "the program python_exec runs",
	"input":   "the text console_send types into a running console",
	"filter":  "the test-name pattern run_tests hands its runner's filter flag",
	"headers": "the request headers http_request sends",
	"method":  "the HTTP method http_request uses",

	// Git refs the host resolves, creates or deletes.
	"ref":         "the git revision the tool reads",
	"base":        "the git revision a range starts from",
	"head":        "the git revision a range ends at",
	"start_point": "the git revision a new branch starts from",
	"name":        "the branch git_branch creates, switches to or deletes (sub_agent declares its own name a prompt)",

	// Search text on a read tool: short and fully inspected.
	"locate": "a substring read_file and git_show locate in what they read",

	// Delegation and workflow controls: which tools, where, which recipe, which run.
	"tools":      "the tool names a delegation is narrowed to",
	"run_on":     "an enum naming where a delegation runs",
	"background": "a flag that starts a delegation in the background",
	"batch":      "how many fan_out items one helper gets",
	"recipe":     "the name of the recipe fan_out runs",
	"inputs":     "a recipe's declared inputs, which the recipe acts on",
	"returns":    "the names and types of the fields each fan_out helper reports",
	"max_steps":  "a sub-agent's step cap",
	"action":     "an enum naming the operation git_branch or workflow performs",
	"id":         "a console or workflow id",
	"item":       "a running workflow item's run id or name",
	"tasks":      "task_list's entries: a status and a short title each, the session's own bookkeeping",

	// Numbers, flags and enums that shape the result, never text the host acts on as prose.
	"offset":          "a result offset",
	"max_results":     "a result cap",
	"max_depth":       "a recursion depth cap",
	"max_count":       "a commit-count cap",
	"max_lines":       "a line cap",
	"start_line":      "a line number",
	"end_line":        "a line number",
	"context_lines":   "a count of lines around each match",
	"count_only":      "a flag selecting match counts",
	"files_only":      "a flag selecting file names",
	"recursive":       "a flag",
	"overwrite":       "a flag letting the write replace an existing file",
	"allow_empty":     "a flag",
	"amend":           "a flag",
	"name_only":       "a flag",
	"stat":            "a flag",
	"vet":             "a flag",
	"raw":             "a flag",
	"multi_select":    "a flag",
	"unconfined":      "a flag asking to run one terminal call outside the workspace confinement, read by dispatch alone",
	"timeout_seconds": "a timeout",
	"wait_ms":         "a wait in milliseconds",
}

// escalationVariantTool is a tool whose Schema is its escalation variant for a box that leaves the
// network open (EscalationSchemaOffering.SchemaForEscalation(true, true) — the deny variant
// declares the same keys) and whose every other method — ArgRoles included — is the wrapped
// tool's: the schema the session offers in confined Auto, as the walks see a published schema.
type escalationVariantTool struct {
	*Terminal
}

func (v escalationVariantTool) Schema() json.RawMessage { return v.SchemaForEscalation(true, true) }

// argRoleWalkTools is every built-in schema variant the argument-role walks check: the roster
// builtinTools assembles — default-off and host-delegate tools included — plus the gated
// sub_agent and fan_out variants that roster never builds, so `run_on`, `background` and
// `context` are walked too, and terminal's escalation variant, so `unconfined` and
// `justification` are.
func argRoleWalkTools(t *testing.T) []domain.Tool {
	t.Helper()
	return append(builtinTools(t.TempDir(), HostTools{}),
		NewSubAgentWith(SubAgentOptions{SeatChoice: true, Background: true, Context: true}),
		NewFanOutWith(FanOutOptions{SeatChoice: true, Background: true}),
		escalationVariantTool{NewTerminal(t.TempDir(), nil)},
	)
}

// TestBuiltinToolSchemaKeysDeclareAnArgRoleOrAReason walks every built-in schema variant and fails on
// a top-level key that its tool declares no argument role for and undeclaredArgKeys does not list:
// a new key is classified on purpose — given its role, or listed with the reason it has none —
// never left payload text the guard inspects by oversight. It also fails on a table entry with no
// reason, two entries one spelling, or an entry no schema still carries.
func TestBuiltinToolSchemaKeysDeclareAnArgRoleOrAReason(t *testing.T) {
	reasons := make(map[string]string, len(undeclaredArgKeys))
	for key, reason := range undeclaredArgKeys {
		spelling := domain.ArgKeySpelling(key)
		if reason == "" {
			t.Errorf("undeclaredArgKeys[%q] gives no reason", key)
		}
		if _, dup := reasons[spelling]; dup {
			t.Errorf("undeclaredArgKeys lists the spelling %q twice", spelling)
		}
		reasons[spelling] = reason
	}

	used := make(map[string]bool)
	for _, tool := range argRoleWalkTools(t) {
		var roles map[string]domain.ArgRole
		if declaring, ok := tool.(domain.ArgRoleTool); ok {
			roles = declaring.ArgRoles()
		}
		for _, key := range schemaProperties(t, tool) {
			if _, declared := roles[key]; declared {
				continue
			}
			spelling := domain.ArgKeySpelling(key)
			if _, listed := reasons[spelling]; !listed {
				t.Errorf("%s: schema key %q declares no argument role and undeclaredArgKeys gives no reason for it", tool.Name(), key)
				continue
			}
			used[spelling] = true
		}
	}
	for key := range undeclaredArgKeys {
		if !used[domain.ArgKeySpelling(key)] {
			t.Errorf("undeclaredArgKeys lists %q, but no built-in schema carries it without a role", key)
		}
	}
}

// TestBuiltinToolArgRolesNameSchemaKeys fails when a built-in tool declares a role for a key
// its own schema does not carry: a misspelled declaration (`newcontent` for `newContent`)
// would silently narrow nothing. A tool that offers an escalation variant
// (EscalationSchemaOffering) may declare a key only that variant carries — terminal's
// `justification` — so its keys are read from both of its schemas.
func TestBuiltinToolArgRolesNameSchemaKeys(t *testing.T) {
	for _, tool := range builtinTools(t.TempDir(), HostTools{}) {
		declaring, ok := tool.(domain.ArgRoleTool)
		if !ok {
			continue
		}
		properties := schemaProperties(t, tool)
		if offering, offers := tool.(EscalationSchemaOffering); offers {
			properties = append(properties, declaredArgumentNames(offering.SchemaForEscalation(true, true))...)
		}
		for key, role := range declaring.ArgRoles() {
			if !slices.Contains(properties, key) {
				t.Errorf("%s: declares %q with role %q, but its schema has no such key (keys: %v)",
					tool.Name(), key, role, properties)
			}
		}
	}
}

// TestMultiFindReplaceDeclaresReplacementsArgRoleAsPayload pins the one declaration the
// top-level walk cannot see the reason for: multi_find_and_replace's `oldText`/`newText` sit
// inside the `replacements` array, so the top-level `replacements` key is the declaration that
// reaches them.
func TestMultiFindReplaceDeclaresReplacementsArgRoleAsPayload(t *testing.T) {
	got := domain.ArgKeysWithRole(NewMultiFindReplace(t.TempDir()), domain.ArgRolePayload)
	if want := []string{"replacements"}; !slices.Equal(got, want) {
		t.Fatalf("multi_find_and_replace payload keys = %v, want %v", got, want)
	}
}

// TestSubAgentContextArgRoleFollowsTheGate pins sub_agent's one gated declaration: `context` is a
// read source only on the variant that publishes it. TestBuiltinToolArgRolesNameSchemaKeys walks the
// plain variant, so this is the walk's check for the context variant — the declared key is in its
// schema — and the reason the plain variant declares nothing for it: a stray `context` there names a
// key its schema lacks, so the write rules keep inspecting it as they inspect every undeclared one.
func TestSubAgentContextArgRoleFollowsTheGate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		tool *SubAgent
		want []string
	}{
		{name: "context variant", tool: NewSubAgentWith(SubAgentOptions{Context: true}), want: []string{"context"}},
		{name: "plain variant", tool: NewSubAgent()},
		{name: "seat choice and background", tool: NewSubAgentWith(SubAgentOptions{SeatChoice: true, Background: true})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := domain.ArgKeysWithRole(tc.tool, domain.ArgRoleReadSource)

			if !slices.Equal(got, tc.want) {
				t.Errorf("read-source keys = %v, want %v", got, tc.want)
			}
			properties := schemaProperties(t, tc.tool)
			for key := range tc.tool.ArgRoles() {
				if !slices.Contains(properties, key) {
					t.Errorf("declares %q, but the schema has no such key (keys: %v)", key, properties)
				}
			}
		})
	}
}

// TestTerminalJustificationArgRoleFollowsTheVariant pins terminal's one variant-only declaration:
// `justification` is inert payload (the model's reason, shown to the user — no guard matches against
// it), and the escalation variant is the schema that carries it, while the plain schema does not.
// TestBuiltinToolArgRolesNameSchemaKeys reads both schemas, so this is the check that the key is in
// the variant and nowhere else.
func TestTerminalJustificationArgRoleFollowsTheVariant(t *testing.T) {
	t.Parallel()

	term := NewTerminal(t.TempDir(), nil)
	if got, want := domain.ArgKeysWithRole(term, domain.ArgRolePayload), []string{"justification"}; !slices.Equal(got, want) {
		t.Errorf("payload keys = %v, want %v", got, want)
	}
	if slices.Contains(schemaProperties(t, term), "justification") {
		t.Error("the plain schema carries justification; only the escalation variant may")
	}
	if !slices.Contains(schemaProperties(t, escalationVariantTool{term}), "justification") {
		t.Error("the escalation variant does not carry justification")
	}
}
