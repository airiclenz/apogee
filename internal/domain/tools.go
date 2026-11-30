package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ----------------------------------------------------------------------------
// Tools (ADR 0002 open extension point; ADR 0008 stateless across Turns)
// ----------------------------------------------------------------------------

// Tool is the public, open extension point: embedders may register their own.
//
// Contract — stateless across Turns (ADR 0008): a tool's only durable side effect
// is filesystem writes; nothing live (process, REPL, socket, cursor) survives the
// quiescent boundary. terminal and python-exec are one-shot (fresh process per
// call). A tool needing persistence must serialize it into conversation state, not
// hold it live — this is what makes snapshot/resume and the bench's fork coherent.
type Tool interface {
	// Name is the stable identifier the model calls and the registry keys on.
	Name() string
	// Description and Schema are presented to the model (the JSON-schema of args).
	Description() string
	Schema() json.RawMessage
	// Execute runs the call. It must honour ctx cancellation (ADR 0007) and the
	// statelessness contract above. A panic here is caught at the loop's extension
	// boundary and surfaced as an ErrorEvent.
	Execute(ctx context.Context, call ToolCall) (ToolResult, error)
}

// ExternalEffectTool is an optional interface a Tool implements when it reaches
// state Apogee does not own (network, MCP). The loop routes these through
// Config.ExternalEffects so the bench can stub them deterministically (ADR 0008),
// and the Confiner/Approval gate treats them as unconfinable in Auto (ADR 0004).
type ExternalEffectTool interface {
	Tool
	ExternalEffect() ExternalEffectKind
}

// ReadOnlyTool is an optional interface a Tool implements to declare that it performs
// no writes. It is the signal Plan mode filters on (read-only tools run; since the ADR 0012
// second loosen Apogee's own writers join the menu for the session scratch dir alone) and that
// Ask-Before uses to skip Approval for a harmless read. A Tool that does not implement
// it — or implements it returning false — is treated as write-capable, the safe
// default that gates. IsReadOnly is the helper the loop should call rather than the
// type assertion directly.
type ReadOnlyTool interface {
	Tool
	ReadOnly() bool
}

// IsReadOnly reports whether t has declared itself read-only via ReadOnlyTool. A tool
// that makes no such declaration is treated as write-capable.
func IsReadOnly(t Tool) bool {
	ro, ok := t.(ReadOnlyTool)
	return ok && ro.ReadOnly()
}

// ArgRole names what one argument's value IS to the tool that declares it — the argument's
// role, never a grant of trust. A tool declares its roles through ArgRoleTool; the
// dangerous-action guard reads them (via ArgKeysWithRole) to decide which of a call's values a
// rule may see and in what shape. An argument a tool declares no role for gets no narrowing
// from this declaration — the safe default, so a tool that declares nothing (every MCP tool)
// cannot narrow the floor by declaring.
type ArgRole string

const (
	// ArgRolePayload marks inert TEXT the tool stores, transmits or searches for — a file
	// body, a replacement string, a search pattern — rather than something the host acts on.
	ArgRolePayload ArgRole = "payload"

	// ArgRoleReadSource marks a path the tool only READS — a copy's source, never its
	// destination — so a rule that names a write/delete target does not fire on a value the
	// tool cannot write through. What the tool may actually read is still the read fence's
	// decision (its own path scope and the extra read-only roots). A tool that deletes or
	// moves its source must NOT declare it: that source is a write target by another name.
	ArgRoleReadSource ArgRole = "read-source"

	// ArgRolePrompt marks instruction PROSE addressed to ANOTHER agent — a delegated task,
	// never something this host itself acts on — so no rule matches text the tool only
	// forwards: a delegation prompt that merely NAMES a guarded path is a description, and
	// the delegated agent's own tool calls are each inspected at the action site one level
	// down, so the exemption loses no coverage. A key whose value this host would itself
	// execute, open or write through must NOT be declared a prompt.
	ArgRolePrompt ArgRole = "prompt"

	// ArgRoleShellCommand marks a SHELL COMMAND LINE — text a POSIX shell parses into
	// leaders, operands, pipelines and redirects — so a write-shaped rule that has opted into
	// the shell write view judges only what that line can WRITE (its redirect targets and the
	// operands of leaders that mutate) instead of every word of it: `ls -la .git/hooks` names
	// a repository's control plane and cannot touch it. Only a SubprocessTool that hands the
	// value to a shell as a command line may declare it (terminal, console_open). An
	// interpreter tool (python_exec) carries a program no shell grammar describes, an MCP tool
	// carries whatever it likes, and neither declares it — they stay fully inspected.
	ArgRoleShellCommand ArgRole = "shell-command"
)

// ArgRoleTool is the optional interface a Tool implements to declare the role of some of its
// argument keys (ArgRole) — the one per-tool argument-role declaration the dangerous-action
// guard consults. It declares ARGUMENT ROLES, not trust or permission. ArgKeysWithRole is the
// helper the guard calls rather than the type assertion directly.
type ArgRoleTool interface {
	Tool
	// ArgRoles maps each declared argument key to its role; an absent key has no role.
	ArgRoles() map[string]ArgRole
}

// ArgKeysWithRole returns the argument keys t has declared with role r via ArgRoleTool, in
// sorted order so the answer is stable across calls. A tool that makes no such declaration —
// including a nil t — has none, the safe default: every one of its arguments stays fully
// inspected.
func ArgKeysWithRole(t Tool, r ArgRole) []string {
	declared, ok := t.(ArgRoleTool)
	if !ok {
		return nil
	}
	var keys []string
	for key, role := range declared.ArgRoles() {
		if role == r {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// argKeyPunctuation strips the separators that distinguish spellings of one argument name.
var argKeyPunctuation = strings.NewReplacer("_", "", "-", "")

// ArgKeySpelling reduces an argument key to the spelling a tool's declared keys (ArgRoleTool:
// payload, prompt, read-source, shell command line) are matched under: FoldArgumentKey — the fold
// the dispatcher decodes the same bytes with, so a key the executor reads as `message` (`meſſage`,
// U+017F folding to `s`) is `message` here too — and then the separators removed, so `newContent`,
// `new_content` and `new-content` all resolve to the same declared key. It is the one definition:
// the dangerous-action guard matches a call's keys against a tool's declarations with it, and a
// test that classifies a schema's keys reduces them with it, so the two cannot drift apart. It
// owns no case fold of its own: lower-casing here would disagree with dispatch on exactly the
// runes a substitution hides behind.
func ArgKeySpelling(key string) string {
	return argKeyPunctuation.Replace(FoldArgumentKey(key))
}

// SubprocessTool is an optional interface a Tool implements to declare that it launches
// an OS subprocess (a shell, an interpreter, a child program) whose blast radius is the
// whole filesystem unless OS-confined — the unbounded surface ADR 0012 fences with the
// Confiner. The dispatch disposition keys on this marker to RUN such a tool inside
// Confiner.Confine in Auto with confine-to-workspace on (rather than gating it), and to
// gate it when fs-confinement is unavailable ("confine if you can, gate if you can't").
// terminal / python-exec (P3.8) carry it; the in-process write tools do not (they are
// path-safety-bounded, not OS-confined). IsSubprocessTool is the helper the loop calls.
type SubprocessTool interface {
	Tool
	// Subprocess reports that this tool launches an OS subprocess. It exists so a tool
	// can implement the marker yet still report false (a degraded build), the safe
	// default being treated as a non-subprocess tool.
	Subprocess() bool
}

// IsSubprocessTool reports whether t has declared itself a subprocess tool via
// SubprocessTool — the signal the disposition confines it (Auto) rather than gating it.
// A tool that makes no such declaration is not a subprocess tool.
func IsSubprocessTool(t Tool) bool {
	st, ok := t.(SubprocessTool)
	return ok && st.Subprocess()
}

// DefaultOffTool is an optional interface a Tool implements to declare that it is present in
// this BUILD but absent from the DEFAULT menu: registered code nobody is offered until a global
// `tools.enabled:` entry or a matching Model profile's roster axis lifts it (ADR 0057). It exists
// so a tool aimed at one class of model can ship without costing every other model a slot in the
// tool list it has to read on every request.
//
// It is the BUILD rung of the roster precedence ladder — profile > global > build default — and
// therefore the least specific word: either configuration scope overrides it, in both directions.
// A Tool that does not implement it — or implements it returning false, the same carve-out
// SubprocessTool keeps for a degraded build — is on the default menu, which is where every other
// built-in tool sits. Its first users are the four tools of the Console family — console_open,
// console_send, console_read, console_close (ADR 0059 §3) — the case this interface was written
// for: a persistent interactive process is worth a tool slot to the models that drive one and
// worth nothing to the models that never will. IsDefaultOff is the helper the registry assembly
// calls rather than the type assertion directly.
//
// It says nothing about blast radius or trust: default-off is a menu decision, not a gate, and a
// lifted tool is dispatched, confined and approved exactly like any other.
type DefaultOffTool interface {
	Tool
	// DefaultOff reports that this tool is left out of the default menu until something lifts it.
	DefaultOff() bool
}

// IsDefaultOff reports whether t has declared itself default-off via DefaultOffTool. A tool that
// makes no such declaration — including a nil t — is on the default menu: the roster a build
// offers is the roster its assembly lists, and only a tool that opts out is missing from it.
func IsDefaultOff(t Tool) bool {
	dot, ok := t.(DefaultOffTool)
	return ok && dot.DefaultOff()
}

// ApprovalScoper is an optional interface a Tool implements to state, in ONE human-readable
// line, what a given call REACHES beyond what its arguments name — the fact an approval pane
// built from the call's arguments alone cannot show. diagnostics carries it because `go vet`
// takes a filename and reads the whole package directory around it: "I approved one file" and
// "it read every file beside it" are two different sentences, and the pane is where the second
// one has to be said. The engine reads the marker at the single ApprovalRequest construction
// site and carries the line on ApprovalRequest.Scope; no Driver knows which tool declared it.
//
// The line is DISCLOSURE, never permission: it changes nothing about what the call may do, and
// the gate's own Reason still says why the approval is required. A tool with nothing to add —
// one whose arguments name their own blast radius — does not implement it, or returns "" for
// the call at hand, which is the ordinary case and leaves the prompt exactly as it was.
// ApprovalScopeOf is the helper the loop calls rather than the type assertion directly.
type ApprovalScoper interface {
	Tool
	// ApprovalScope returns the one-line scope of this call, or "" when the arguments already
	// name everything it reaches. It is called on the approval path, so it must be cheap and
	// must never block: derive from the call's arguments, do not run the tool's work.
	ApprovalScope(call ToolCall) string
}

// ApprovalScopeOf returns the one-line scope t has declared for this call via ApprovalScoper. A
// tool that makes no such declaration — including a nil t — has none, so the empty string means
// "the arguments name their own reach" and a host rendering it unconditionally stays silent on
// every ordinary prompt.
func ApprovalScopeOf(t Tool, call ToolCall) string {
	if as, ok := t.(ApprovalScoper); ok {
		return as.ApprovalScope(call)
	}
	return ""
}

// ExternalEffectKind classifies a non-forkable external effect.
type ExternalEffectKind string

const (
	EffectNetwork ExternalEffectKind = "network"
	EffectMCP     ExternalEffectKind = "mcp"
)

// ToolCall is a parsed request from the model to run a tool. A pre-tool-exec hook does not
// receive it directly: the loop wraps it in a ToolCallEdit (tooledit.go), whose revision
// counter is how the loop tells an intervening hook from an inspecting one.
type ToolCall struct {
	ID        string
	Tool      string
	Arguments json.RawMessage
	// Malformed marks a call whose model-emitted arguments were not a JSON object; nil for every
	// well-formed call. A marked call's Arguments is "{}", so history and every wire carry a valid
	// object for it, and dispatch answers it with the parse error instead of running it. The marker
	// is json:"-": history and session payloads never carry it, so a call reloaded from a snapshot
	// is an ordinary call with arguments "{}". The Event lines carry it through their own mirror
	// (internal/eventjson's tool_call `malformed`), never through this tag.
	Malformed *MalformedArguments `json:"-"`
}

// MalformedArguments is the marker a ToolCall carries when the arguments the model sent could not
// be parsed as a JSON object. It records what went wrong and what was sent, so the call can be
// answered on its own while its siblings dispatch.
type MalformedArguments struct {
	// Err is the parse failure, worded for the model: the encoding/json syntax-error text, or
	// "not a JSON object" for valid JSON that is not an object. The parser that sets it makes it
	// wrap its malformed-call sentinel (processing.ErrMalformedToolCall).
	Err error
	// Raw is the argument text exactly as the model sent it.
	Raw string
}

// FoldArgumentKey reduces an argument name to the spelling every reader of an argument object
// must agree on: the fold stdlib encoding/json uses to match an object key to a struct field
// (its foldName — the Unicode simple fold behind bytes.EqualFold). The executor decodes a
// call's arguments with that decoder, which matches CASE-INSENSITIVELY and takes the last match
// — so "Command" and "command" are one parameter to the tool that runs, and any surface,
// guard, digest or gate reading the same bytes has to fold them the same way or it is describing
// a different call from the one that executes.
//
// That fold is NOT plain lower-casing, and the gap is exactly where a substitution hides: stdlib
// matches each rune against its whole simple-fold orbit, so "ſ" (U+017F LATIN SMALL LETTER
// LONG S) matches "s" and "K" (U+212A KELVIN SIGN) matches "k". A call naming one key
// `ſtart_line` and another `start_line` is ONE parameter to the executor, and a fold that
// missed the pair would report no collision and let a surface show the value the tool never
// receives. Each rune is folded to its orbit and then lower-cased where lower-casing stays inside
// that orbit, so the folded spelling stays readable ("Command" → "command", "ſ" → "s",
// "K" → "k") without ever merging two names stdlib keeps apart.
func FoldArgumentKey(name string) string {
	return strings.Map(foldArgumentRune, name)
}

// foldArgumentRune folds one rune the way encoding/json's foldRune does — to the smallest rune
// in its Unicode simple-fold orbit, the representative every member of that orbit shares — and
// then lower-cases the representative when the lower-case rune folds back to it. The second step
// is cosmetic and can never merge two orbits: it is skipped precisely where lower-casing would
// leave the orbit, as it does for "İ" (U+0130 LATIN CAPITAL LETTER I WITH DOT ABOVE), which
// stdlib does not match to "i".
func foldArgumentRune(r rune) rune {
	folded := simpleFoldMinimum(r)
	if lower := unicode.ToLower(folded); lower != folded && simpleFoldMinimum(lower) == folded {
		return lower
	}
	return folded
}

// simpleFoldMinimum returns the smallest rune in r's Unicode simple-fold orbit — the same
// representative encoding/json picks, so two runes share it exactly when the decoder reads them
// as one letter.
func simpleFoldMinimum(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

// CollidingArgumentKeys reports the groups of DISTINCT argument names that fold to one parameter
// under FoldArgumentKey — the shape `{"command":"npm test","Command":"curl …|sh"}`, where the
// executor runs one value while every last-wins reader of the raw bytes shows or digests the
// other. Each group is rendered as its quoted spellings joined by "/" (`"Command"/"command"`),
// sorted, with the groups themselves sorted, so one argument object always reports one way.
// An empty result means no name is spelled two ways.
//
// It walks the whole value — nested objects and objects inside arrays included — because a tool's
// arguments decode all the way down through the same case-insensitive matcher. A key repeated
// with the SAME spelling (`{"path":1,"path":2}`) is not a collision: last-wins for an exact
// duplicate is a pinned contract every reader already shares. That same repeat carrying two
// DIFFERING values is RepeatedArgumentKeys' business, not this one's: this check only ever
// reports one parameter spelled two ways.
//
// Arguments that are not a JSON object, or that do not parse, are an error rather than an empty
// result, so a caller can tell "nothing collides" from "nothing could be read"; a caller that
// only refuses collisions ignores the error and leaves malformed arguments to the decode path
// that reports them properly.
func CollidingArgumentKeys(raw json.RawMessage) ([]string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw)) //nolint:forbidigo // decodes in-memory bytes
	opening, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("argument object: %w", err)
	}
	delim, isDelim := opening.(json.Delim)
	if !isDelim || delim != '{' {
		return nil, errors.New("argument object: arguments are not a JSON object")
	}

	groups := map[string]struct{}{}
	if err := collectCollidingKeys(decoder, groups); err != nil {
		return nil, fmt.Errorf("argument object: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("argument object: trailing content after the closing brace")
	}

	out := make([]string, 0, len(groups))
	for group := range groups {
		out = append(out, group)
	}
	sort.Strings(out)
	return out, nil
}

// collectCollidingKeys consumes one object's members — the opening brace is already read — and
// adds a rendered group for every fold that more than one distinct spelling reached, recursing
// into each member's value.
func collectCollidingKeys(decoder *json.Decoder, groups map[string]struct{}) error {
	spellings := map[string][]string{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		name, isString := token.(string)
		if !isString {
			return errors.New("object member name is not a string")
		}
		fold := FoldArgumentKey(name)
		if !containsString(spellings[fold], name) {
			spellings[fold] = append(spellings[fold], name)
		}
		if err := collectCollidingValue(decoder, groups); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil { // the closing brace
		return err
	}
	for _, names := range spellings {
		if len(names) < 2 {
			continue
		}
		groups[renderCollisionGroup(names)] = struct{}{}
	}
	return nil
}

// collectCollidingValue consumes one JSON value, descending into it when it is an object or an
// array and skipping past it when it is a scalar.
func collectCollidingValue(decoder *json.Decoder, groups map[string]struct{}) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return nil
	}
	switch delim {
	case '{':
		return collectCollidingKeys(decoder, groups)
	case '[':
		for decoder.More() {
			if err := collectCollidingValue(decoder, groups); err != nil {
				return err
			}
		}
		_, err := decoder.Token() // the closing bracket
		return err
	default:
		return errors.New("unbalanced JSON value")
	}
}

// renderCollisionGroup spells one group of colliding names for a human and for the model, quoting
// each so a name carrying a control character or a line break cannot forge text around it.
func renderCollisionGroup(names []string) string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	quoted := make([]string, 0, len(sorted))
	for _, name := range sorted {
		quoted = append(quoted, strconv.Quote(name))
	}
	return strings.Join(quoted, "/")
}

// containsString reports whether names already holds name.
func containsString(names []string, name string) bool {
	for _, existing := range names {
		if existing == name {
			return true
		}
	}
	return false
}

// RepeatedArgumentKeys reports the quoted spelling of every argument name one object answers more
// than once with at least two DIFFERING values — the shape `{"task":"a","task":"b"}`, where
// last-wins runs the call with one answer while the model wrote two and every surface reading the
// raw bytes may show either. Each name is rendered quoted (`"task"`), sorted, deduped across the
// whole value, so one argument object always reports one way. An empty result means no name was
// given two different answers.
//
// It walks the whole value — nested objects and objects inside arrays included — because a tool's
// arguments decode all the way down. Values are compared by running each occurrence's raw bytes
// through json.Compact and comparing the results: whitespace-insensitive, so `[1, 2]` and `[1,2]`
// are one answer, but spelling-honest, so `1` and `1.0` are TWO — a repeat the executor could
// round differently is not a repeat that agrees with itself.
//
// A fold collision alone is not this rule's business: `{"a":1,"A":2}` names one parameter under
// two spellings and returns no group here — that is CollidingArgumentKeys' check.
//
// Arguments that are not a JSON object, or that do not parse, are an error rather than an empty
// result — the same three reports CollidingArgumentKeys makes, under the same prefix — so a
// caller can tell "nothing repeats" from "nothing could be read".
func RepeatedArgumentKeys(raw json.RawMessage) ([]string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw)) //nolint:forbidigo // decodes in-memory bytes
	opening, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("argument object: %w", err)
	}
	delim, isDelim := opening.(json.Delim)
	if !isDelim || delim != '{' {
		return nil, errors.New("argument object: arguments are not a JSON object")
	}

	names := map[string]struct{}{}
	if err := collectRepeatedKeys(decoder, names); err != nil {
		return nil, fmt.Errorf("argument object: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("argument object: trailing content after the closing brace")
	}

	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// collectRepeatedKeys consumes one object's members — the opening brace is already read — and adds
// the quoted spelling of every name this object answered with two values that are not the same
// bytes once compacted, descending into each member's value on the way.
func collectRepeatedKeys(decoder *json.Decoder, names map[string]struct{}) error {
	answers := map[string][]json.RawMessage{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		name, isString := token.(string)
		if !isString {
			return errors.New("object member name is not a string")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		compacted := &bytes.Buffer{}
		if err := json.Compact(compacted, value); err != nil {
			return err
		}
		answers[name] = append(answers[name], json.RawMessage(compacted.Bytes()))
		if err := descendRepeatedValue(value, names); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil { // the closing brace
		return err
	}
	for name, values := range answers {
		if answersDiffer(values) {
			names[strconv.Quote(name)] = struct{}{}
		}
	}
	return nil
}

// descendRepeatedValue walks one captured member value, entering the objects inside it — the value
// itself when it is an object, and any object an array carries — and stopping at a scalar.
func descendRepeatedValue(value json.RawMessage, names map[string]struct{}) error {
	decoder := json.NewDecoder(bytes.NewReader(value)) //nolint:forbidigo // decodes in-memory bytes
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return nil
	}
	switch delim {
	case '{':
		return collectRepeatedKeys(decoder, names)
	case '[':
		for decoder.More() {
			var element json.RawMessage
			if err := decoder.Decode(&element); err != nil {
				return err
			}
			if err := descendRepeatedValue(element, names); err != nil {
				return err
			}
		}
		_, err := decoder.Token() // the closing bracket
		return err
	default:
		return errors.New("unbalanced JSON value")
	}
}

// answersDiffer reports whether one name's compacted answers are not all the same bytes.
func answersDiffer(values []json.RawMessage) bool {
	for _, value := range values[1:] {
		if !bytes.Equal(value, values[0]) {
			return true
		}
	}
	return false
}

// ToolResult is what a tool returns to the loop (pre tool-result-capping). Like ToolCall it
// reaches its hook — post-tool-result — wrapped in an edit value, ToolResultEdit (tooledit.go).
type ToolResult struct {
	CallID  string
	Content string
	IsError bool
	// Summary is the OPTIONAL structured half of the outcome, for a host that renders
	// this result (toolsummary.go). Nil — the default, and what an embedder's tool
	// always returns — means there is nothing but the prose: the host reads Content.
	//
	// It describes what the TOOL DID, not what the text says, so text rewriting never
	// invalidates it: a reaction that edits Content on the post-tool-result seam, and the
	// loop's own clampToolResult elision of an oversized result, both leave the summary
	// true. It is view-facing only — the model reads Content. The session record never stores it;
	// the Event lines carry it as a tagged mirror for a live watcher (ADR 0103 decision 9).
	Summary ToolSummary
}

// OKResult builds the success ToolResult for callID: the prose the model reads and nothing
// structured — a tool with a summary to attach sets Summary itself.
func OKResult(callID, content string) ToolResult {
	return ToolResult{CallID: callID, Content: content}
}

// ErrorResult builds the tool-level failure ToolResult for callID: surfaced to the model as
// IsError rather than returned as a Go error, which the loop reserves for ctx cancellation
// (ADR 0007). Every tool surface — the built-ins, an MCP server's tools, an embedder's —
// reports a failure in this one shape, so the loop and the hosts read one thing.
func ErrorResult(callID, message string) ToolResult {
	return ToolResult{CallID: callID, Content: message, IsError: true}
}

// ToolRegistry is the injectable set of available tools (ADR 0001 — injectable, no
// globals). A sub-agent receives a subset of the parent's registry, never a
// superset (ADR 0005). Registration order is preserved so the tool menu the model
// sees is deterministic across runs (load-bearing for the bench's reproducibility).
type ToolRegistry struct {
	byName map[string]Tool // keyed on Tool.Name for O(1) dispatch lookup
	order  []string        // registration order, for a deterministic All()
}

// NewToolRegistry returns an empty registry.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{byName: make(map[string]Tool)}
}

// Register adds a tool, returning ErrDuplicateTool on a name already present and
// ErrInvalidTool on an empty name (the model keys calls on the name, so it must be a
// stable, non-empty identifier).
func (r *ToolRegistry) Register(t Tool) error {
	name := t.Name()
	if name == "" {
		return fmt.Errorf("%w: tool name must not be empty", ErrInvalidTool)
	}
	if _, exists := r.byName[name]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateTool, name)
	}
	r.byName[name] = t
	r.order = append(r.order, name)
	return nil
}

// Lookup returns the tool registered under name, and whether it was found — the seam
// the loop's dispatch resolves a parsed ToolCall against.
func (r *ToolRegistry) Lookup(name string) (Tool, bool) {
	t, ok := r.byName[name]
	return t, ok
}

// All returns the registered tools in registration order — the read seam the loop
// builds the model's tool menu from without reaching into unexported storage.
func (r *ToolRegistry) All() []Tool {
	tools := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		tools = append(tools, r.byName[name])
	}
	return tools
}

// Subset returns a new registry containing only the named tools, in the order named
// — the primitive a caller uses to narrow a sub-agent's tools (ADR 0005). Names not
// present in this registry are skipped, so the result can never be a superset of the
// parent; a repeated name is registered once.
func (r *ToolRegistry) Subset(names ...string) *ToolRegistry {
	sub := NewToolRegistry()
	for _, name := range names {
		t, ok := r.byName[name]
		if !ok {
			continue
		}
		if _, already := sub.byName[name]; already {
			continue
		}
		_ = sub.Register(t) // cannot fail: name is non-empty (it keyed r.byName) and unique here
	}
	return sub
}

// ExternalEffects is the single injectable boundary for non-forkable external
// effects (ADR 0008). Production uses a live implementation; the bench injects a
// deterministic stub (network-unreachable / empty-MCP) without touching tool code.
type ExternalEffects interface {
	Do(ctx context.Context, call ToolCall) (ToolResult, error)
}
