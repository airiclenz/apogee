package security

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
)

// ----------------------------------------------------------------------------
// Dangerous-action guard (the footgun-guard floor — ADR 0012, NOT a boundary)
// ----------------------------------------------------------------------------

// Tier is the severity of a dangerous-action match. It is tighten-only: the guard runs
// ahead of the mode disposition and can only make a call stricter, never looser.
type Tier int

const (
	// TierNone means the call matched no dangerous-action rule.
	TierNone Tier = iota
	// TierForceApproval forces the Approver even in Auto — a speed-bump for an idiom
	// that is sometimes legitimate (curl | bash-class). A nil Approver downstream ⇒
	// refuse (the caller enforces this; the guard only reports the tier).
	TierForceApproval
	// TierHardRefuse refuses the call outright with a clear error result, in every
	// mode, with no per-call override (rm -rf of root/home/system, fork bombs, writes
	// to ~/.ssh / credential / persistence files).
	TierHardRefuse
)

// Decision is the dangerous-action guard's verdict on a single tool call.
type Decision struct {
	Tier   Tier
	RuleID string // the matched rule's id ("" when Tier==TierNone)
	Reason string // the human-facing why (empty when Tier==TierNone)
	Hint   string // the matched rule's model-facing way out (empty when the rule offers none)
}

// Triggered reports whether the call matched any rule (Tier above TierNone).
func (d Decision) Triggered() bool { return d.Tier != TierNone }

// Rule is one dangerous-action pattern. The pattern is matched against the call's
// whitespace-normalized inspectable text — the tool name, its target paths and its command
// lines, but NOT the payload a write carries (a key its tool declares domain.ArgRolePayload,
// see inspectableText). Matching is deliberately
// narrow literal/regex — there is no obfuscation-chasing (this is a footgun-guard catching
// obvious mistakes, NOT an adversary boundary, ADR 0012).
type Rule struct {
	// ID is the stable identifier the config merge removes a rule by (a global
	// `dangerous-rules: {remove: [id]}` — MergeDangerousRules, the ADR 0012 merge seam the
	// `dangerous-rules:` key feeds). It must be non-empty, and is unique within a
	// ruleset except for the one case MergeDangerousRules creates deliberately: a
	// tighten-only project add coexisting with the shipped rule whose tier it promoted.
	ID string
	// Pattern is a Go regexp matched against the normalized inspectable text. The text
	// is whitespace-collapsed, lower-cased, and has `\` folded to `/` before matching, so
	// a Pattern should be written against single-spaced, lower-case, forward-slash input
	// (see normalize) — one forward-slash path pattern therefore covers Windows too.
	Pattern string
	// Tier is the severity this rule asserts when it matches.
	Tier Tier
	// Reason is the human-facing explanation surfaced in the error / approval prompt.
	Reason string
	// Hint is the model-facing way out — the sanctioned route to what the refused call
	// was presumably after. It is surfaced only in the refusal / approval message shown
	// to the model, never in the audit record (Reason alone is the record of why).
	// Empty for rules with no better route to offer.
	Hint string
	// WritesOnly marks a rule whose Pattern names a WRITE or DELETE target (the write-*
	// rules). Such a rule is skipped for a tool that declares itself read-only
	// (domain.ReadOnlyTool), and is matched against text that omits any argument value
	// the tool declares as a read-only source (domain.ArgRoleReadSource — copy_file's
	// `source`): a declared read cannot perform the action the rule names, and what a
	// read may see is the read fence's decision, not this guard's — the home skill
	// library lives under ~/.apogee and is listed, read and copied FROM as the ordinary
	// start of every skill run. Tools that declare nothing — terminal, python_exec,
	// every MCP tool — are always fully inspected, so a third-party tool cannot opt out
	// of the floor. False (the zero value, and every config-supplied rule) means the
	// rule is matched against the full text of every call, the pre-field behaviour.
	WritesOnly bool
	// ShellWriteView opts a WritesOnly rule into the shell write view: for a tool that
	// declares which argument carries a shell command line (domain.ArgRoleShellCommand —
	// terminal, console_open), the rule is matched against what that line can WRITE
	// (writeTargetsOf: redirect targets and the operands of leaders that mutate or are
	// unknown) in place of the line's every word, so `ls -la .git/hooks` or `cat .git/config`
	// is the read it is. It is opt-in per rule, and only `write-git-control-plane` opts in
	// (owner call, 2026-09-14 — ADR 0049): the secret-file rules and the `~/.apogee` forced
	// look keep the full shell text, so what they refuse or put to the human is unchanged.
	// A tool without that declaration — python_exec, every MCP tool — is judged on its full text
	// whatever the rule says. Meaningless without WritesOnly.
	ShellWriteView bool
	// SegmentedView puts a rule on the segmented view of the call in place of the full text: the
	// same leaves, minus the same declared payloads and prompts, but with ` ; ` written wherever a
	// command boundary the full text folds away stood — at a line break (segmentLines) and between
	// two top-level argument values (segmentedText). A pattern that scans forward over a command's
	// operands therefore stops at the next line and never reads another argument as one of them.
	// Only the two recursive-delete rules set it (rm-rf-root-home-system, rm-fr-root-home-system),
	// whose operand scan (rmEarlierOperands) needs both stops; every other rule, and every rule
	// from a config file, sees the full text. It is engine-internal: domain.DangerousRule carries it
	// for the shipped rules' round trip, and the config projection never sets it.
	SegmentedView bool
	// ProjectConfigView puts a WritesOnly rule on the project-config write view in place of the
	// write-shaped one: a declared shell command line is read for what it can write, move or
	// delete as projectConfigTargetsOf reads it — git commands and a cp's sources are reads
	// there — and git_commit's `files` (the paths it stages) are out of sight, so neither git nor
	// a copy taken of the Project config trips the rule while a redirect, an `rm`, a `mv` or a
	// file tool's write still does. Only `write-project-config` sets it (ProjectConfigRule, ADR
	// 0096 §5): staging, committing and copying the config are ordinary, and the Adoption
	// fingerprint is what guards its content. It is engine-built and never configurable, so
	// domain.DangerousRule does not carry it. Meaningless without WritesOnly.
	ProjectConfigView bool

	re *regexp.Regexp // compiled lazily by compile()
}

// DangerousActionGuard inspects a tool call against a tighten-only ruleset before the
// mode disposition runs (D6 / ADR 0012). It is the mode-independent floor: it runs in
// every mode, independent of the Confiner, and can only tighten a call. It is built once
// (rules compiled) and is safe for concurrent read use.
type DangerousActionGuard struct {
	rules []Rule // compiled, ordered: hard-refuse rules are consulted before force-approval
}

// NewDangerousActionGuard compiles rules into a guard, skipping any rule whose Pattern
// fails to compile (a malformed user-supplied rule must not crash the guard — it is
// dropped, never fatal). Rules are ordered so a TierHardRefuse match always wins over a
// TierForceApproval match on the same call.
func NewDangerousActionGuard(rules []Rule) *DangerousActionGuard {
	compiled := make([]Rule, 0, len(rules))
	for _, r := range rules {
		if r.ID == "" || r.Pattern == "" || r.Tier == TierNone {
			continue
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			continue // a malformed pattern is dropped, never fatal (footgun-guard, not a boundary)
		}
		r.re = re
		compiled = append(compiled, r)
	}
	// Hard-refuse first so the strictest matching tier is reported.
	sort.SliceStable(compiled, func(i, j int) bool { return compiled[i].Tier > compiled[j].Tier })
	return &DangerousActionGuard{rules: compiled}
}

// DefaultDangerousActionGuard returns the guard seeded with the built-in default
// ruleset (DefaultDangerousRules) — the default-on floor (ADR 0012).
func DefaultDangerousActionGuard() *DangerousActionGuard {
	return NewDangerousActionGuard(DefaultDangerousRules())
}

// Inspect reports the guard's verdict for call, resolved by tool — nil when the call
// names no known tool, which is treated as write-capable and fully inspected, the
// conservative direction. It extracts the call's inspectable text (the tool name plus
// every string value in its JSON arguments except the top-level ones the tool itself
// declares payload, domain.ArgRolePayload, or a delegation prompt, domain.ArgRolePrompt —
// a nil tool, an MCP tool or an undeclared key is inspected in full, nested values included),
// normalizes it, and returns the strictest matching rule's Decision (TierNone when
// nothing matches). A WritesOnly rule additionally respects the tool's own declared
// class: it is skipped when the tool is read-only, and judges a text that omits the
// tool's declared read-source values (see the Rule field's doc); one that also carries
// ShellWriteView judges a tool's declared shell command line (domain.ArgRoleShellCommand) by
// what it writes rather than by every word it names, and one that carries ProjectConfigView judges
// the project-config write view instead (projectConfigViewOf). A rule that carries SegmentedView
// judges the segmented view of the full text (segmentedText). It never errors and never executes
// anything — pure inspection.
//
// exemptPaths are paths whose spellings NO rule may see: maskExempt removes them from both
// views before any rule runs, hard-refuse rules included. Today the caller names the
// session's own scratch dir, the box's extra writable path (ADR 0056) — a dir the
// confinement already declares writable, so a look there would answer nothing. A nil or
// empty slice is the guard as before, byte for byte. The exemption is an ARGUMENT of the
// inspection rather than guard state: one guard is shared read-only across an agent and its
// sub-agents (Guards.ForSubAgent), and each of them exempts its OWN scratch dir.
func (g *DangerousActionGuard) Inspect(call domain.ToolCall, tool domain.Tool, exemptPaths []string) Decision {
	// A value the tool only FORWARDS — prose it hands to another agent — is outside
	// EVERY rule's sight, not just the write-shaped ones: it describes an action rather
	// than performing one, and the delegated agent's own calls are inspected one level
	// down, at the action site.
	// A value the tool declares its payload — inert text it stores, transmits or searches
	// for — is out of every rule's sight too, but only by the calling tool's own declaration.
	prompts := domain.ArgKeysWithRole(tool, domain.ArgRolePrompt)
	payloads := domain.ArgKeysWithRole(tool, domain.ArgRolePayload)
	hidden := make([]string, 0, len(prompts)+len(payloads))
	hidden = append(hidden, prompts...)
	hidden = append(hidden, payloads...)
	full := maskExempt(normalize(inspectableText(call, hidden)), exemptPaths)
	readOnly := domain.IsReadOnly(tool)

	// The write-shaped view of the same call: identical unless the tool declares
	// read-source keys, in which case those values are out of a write rule's sight too.
	writes := full
	sources := domain.ArgKeysWithRole(tool, domain.ArgRoleReadSource)
	dropped := make([]string, 0, len(hidden)+len(sources))
	dropped = append(dropped, hidden...)
	dropped = append(dropped, sources...)
	if len(sources) > 0 {
		writes = maskExempt(normalize(inspectableText(call, dropped)), exemptPaths)
	}

	// The shell write view of the same call, for the rules that opted in: identical unless
	// the tool declares a shell command-line argument, in which case that argument is
	// replaced by what its command line can write (writeTargetsOf).
	shellKeys := domain.ArgKeysWithRole(tool, domain.ArgRoleShellCommand)
	shellWrites := writes
	if len(shellKeys) > 0 {
		if text, ok := shellWriteText(call, shellKeys, dropped, writeTargetsOf); ok {
			shellWrites = maskExempt(normalize(text), exemptPaths)
		}
	}

	// The project-config write view, built only when a rule on it is reached.
	var projectConfigWrites string
	projectConfigBuilt := false

	// The segmented view of the full text, built only when a rule on it is reached.
	var segmented string
	segmentedBuilt := false

	for _, r := range g.rules {
		if r.WritesOnly {
			if readOnly {
				continue
			}
			view := writes
			switch {
			case r.ProjectConfigView:
				if !projectConfigBuilt {
					projectConfigWrites = projectConfigViewOf(call, tool, shellKeys, dropped, writes, exemptPaths)
					projectConfigBuilt = true
				}
				view = projectConfigWrites
			case r.ShellWriteView:
				view = shellWrites
			}
			if r.re.MatchString(view) {
				return Decision{Tier: r.Tier, RuleID: r.ID, Reason: r.Reason, Hint: r.Hint}
			}
			continue
		}
		view := full
		if r.SegmentedView {
			if !segmentedBuilt {
				segmented = maskExempt(normalize(segmentedText(call, hidden)), exemptPaths)
				segmentedBuilt = true
			}
			view = segmented
		}
		if r.re.MatchString(view) {
			return Decision{Tier: r.Tier, RuleID: r.ID, Reason: r.Reason, Hint: r.Hint}
		}
	}
	return Decision{Tier: TierNone}
}

// Rules returns a copy of the guard's compiled rules (id/pattern/tier/reason/class) for
// inspection and audit — without exposing the internal slice.
func (g *DangerousActionGuard) Rules() []Rule {
	out := make([]Rule, len(g.rules))
	for i, r := range g.rules {
		out[i] = Rule{
			ID: r.ID, Pattern: r.Pattern, Tier: r.Tier, Reason: r.Reason, Hint: r.Hint,
			WritesOnly: r.WritesOnly, ShellWriteView: r.ShellWriteView,
			SegmentedView: r.SegmentedView, ProjectConfigView: r.ProjectConfigView,
		}
	}
	return out
}

// Payload exclusion: an argument whose value is inert TEXT the tool stores, transmits or
// searches for — a file body, a replacement string, a search pattern, a commit message —
// rather than something the host will act on is excluded from the inspectable text, but
// only when the call's OWN tool declares that argument with domain.ArgRolePayload.
//
// The rules describe ACTIONS, and an action is the tool plus its target path, command line
// or code — never the payload it carries. Matching payload text made the guard fire on
// documents that merely MENTION a guarded literal: writing this repo's own ADR 0012 (it
// names ~/.ssh) was hard-refused with no per-call override, and grepping for that literal
// was refused as a write. That is precision-over-recall inverted — the near-miss failure
// mode ADR 0012 forbids.
//
// The exemption is per tool, never by key name: a nil tool, an MCP tool (which declares no
// roles) and any key its tool did not declare stay fully inspected, so a third-party tool
// cannot rename an action into a payload-shaped `body` or `message` to slip past the
// floor. It also applies at the TOP LEVEL of the arguments only — a declaration names an
// argument key, and a declared key's whole value (arrays and objects included) is dropped
// — so a payload-shaped key nested inside an undeclared argument is still inspected. The
// keys that decide what the host does are never declared payload: `command`, `code`, `path`
// and `url` are all still inspected, so a shell heredoc writing to ~/.ssh still matches (the
// heredoc lives in `command`).
//
// A delegation prompt (domain.ArgRolePrompt — sub_agent declares `task` and `name`) and a
// read-only source (domain.ArgRoleReadSource) are exempt by the same per-tool route. The
// prompt exemption costs no coverage: the delegated agent's tool calls are each inspected
// one level down, where the text is an action the host performs rather than a description
// of one.

// keyPunctuation strips the separators that distinguish spellings of one argument name.
var keyPunctuation = strings.NewReplacer("_", "", "-", "")

// keySpelling reduces an argument key to the spelling a tool's declared keys (payload, prompt,
// read-source, shell command line) are matched under: domain.FoldArgumentKey — the fold the
// dispatcher decodes the same bytes with, so a key the executor reads as `message` (`meſſage`,
// U+017F folding to `s`) is `message` here too — and then the separators removed, so
// `newContent`, `new_content` and `new-content` all resolve to the same declared key. The
// guard owns no case fold of its own: lower-casing here would disagree with dispatch on
// exactly the runes a substitution hides behind.
func keySpelling(key string) string {
	return keyPunctuation.Replace(domain.FoldArgumentKey(key))
}

// spellingSet builds the keySpelling-reduced membership set of every key in lists.
func spellingSet(lists ...[]string) map[string]bool {
	set := make(map[string]bool)
	for _, keys := range lists {
		for _, k := range keys {
			set[keySpelling(k)] = true
		}
	}
	return set
}

// inspectableText pulls the strings the guard matches against out of a tool call: the
// tool name and every string leaf in the JSON arguments (command lines, paths, scripts)
// except the values under dropKeys — the top-level argument keys the tool itself declared
// out of a rule's sight: its payloads and delegation prompts in the full view, those plus
// its read-only sources in the write-shaped view a WritesOnly rule matches (nil when the
// tool declares none, so every leaf is inspected). A non-object / malformed argument
// payload degrades to the raw argument bytes, so a guard rule still sees the text even
// when the shape is unexpected.
func inspectableText(call domain.ToolCall, dropKeys []string) string {
	var b strings.Builder
	b.WriteString(call.Tool)
	b.WriteByte(' ')

	var decoded any
	if err := json.Unmarshal(call.Arguments, &decoded); err != nil {
		b.Write(call.Arguments) // unparseable args: match against the raw bytes
		return b.String()
	}
	collectArgs(decoded, &b, spellingSet(dropKeys))
	return b.String()
}

// shellWriteText is inspectableText's shell-aware twin for the write views a ShellWriteView or
// ProjectConfigView rule matches: the tool name and every string leaf in the arguments except
// dropKeys and the shell command-line keys — whose values contribute their write targets as
// targetsOf reads them (writeTargetsOf, projectConfigTargetsOf) instead of their words. ok is false when the arguments are not a JSON object, in which
// case the caller keeps the write-shaped view it already has (the raw bytes, fully judged):
// the narrowing is earned by a well-formed call, never by a malformed one.
func shellWriteText(call domain.ToolCall, shellKeys, dropKeys []string,
	targetsOf func(string) string) (text string, ok bool) {
	var args map[string]any
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return "", false
	}
	shell := spellingSet(shellKeys)

	var b strings.Builder
	b.WriteString(call.Tool)
	b.WriteByte(' ')
	collectArgs(args, &b, spellingSet(shellKeys, dropKeys))
	for key, value := range args {
		line, isString := value.(string)
		if !shell[keySpelling(key)] || !isString {
			continue
		}
		b.WriteByte(' ')
		b.WriteString(targetsOf(line))
	}
	return b.String(), true
}

// segmentSeparator is what the segmented view (Rule.SegmentedView) writes at a command boundary
// the full text folds into a space: a `;`, which every operand scan already stops at.
const segmentSeparator = " ; "

// segmentedText is inspectableText's twin for the segmented view (Rule.SegmentedView): the tool
// name and the same string leaves, minus the values under dropKeys, with each leaf's line breaks
// read by segmentLines and segmentSeparator written between two top-level argument values — the
// leaves of one value stay joined by a space. Arguments that are not a JSON object are one value;
// unparseable arguments are the raw bytes, their line breaks read the same way.
func segmentedText(call domain.ToolCall, dropKeys []string) string {
	var b strings.Builder
	b.WriteString(call.Tool)
	b.WriteByte(' ')

	var decoded any
	if err := json.Unmarshal(call.Arguments, &decoded); err != nil {
		b.WriteString(segmentLines(string(call.Arguments)))
		return b.String()
	}
	obj, isObject := decoded.(map[string]any)
	if !isObject {
		writeSegmentedLeaves(decoded, &b)
		return b.String()
	}
	skip := spellingSet(dropKeys)
	first := true
	for k, value := range obj {
		if skip[keySpelling(k)] {
			continue
		}
		if !first {
			b.WriteString(segmentSeparator)
		}
		first = false
		writeSegmentedLeaves(value, &b)
	}
	return b.String()
}

// writeSegmentedLeaves appends every string leaf of v, at any depth, each read by segmentLines and
// joined to the next by one space.
func writeSegmentedLeaves(v any, b *strings.Builder) {
	switch t := v.(type) {
	case string:
		b.WriteString(segmentLines(t))
		b.WriteByte(' ')
	case []any:
		for _, e := range t {
			writeSegmentedLeaves(e, b)
		}
	case map[string]any:
		for _, e := range t {
			writeSegmentedLeaves(e, b)
		}
	}
}

// segmentLines spells each line break of s as segmentSeparator — a new line is a new command —
// except where the shell reads on: after a backslash continuation the break and its backslash
// become one space (before normalize folds `\` to `/`, which would leave a `/` operand behind),
// and after a line ending in `|`, `&`, `;`, `{` or `(` the command is still open and the break
// is one space. A `\r\n` is one break.
func segmentLines(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var b strings.Builder
	for i, line := range lines {
		if i == len(lines)-1 {
			b.WriteString(line)
			break
		}
		switch {
		case endsInContinuation(line):
			b.WriteString(line[:len(line)-1])
			b.WriteByte(' ')
		case leavesCommandOpen(line):
			b.WriteString(line)
			b.WriteByte(' ')
		default:
			b.WriteString(line)
			b.WriteString(segmentSeparator)
		}
	}
	return b.String()
}

// endsInContinuation reports whether line ends in an unescaped backslash — an odd run of them —
// which joins the next line to it.
func endsInContinuation(line string) bool {
	run := len(line) - len(strings.TrimRight(line, `\`))
	return run%2 == 1
}

// leavesCommandOpen reports whether line, trailing blanks aside, ends in a `|`, `&`, `;`, `{` or
// `(` — a pipe, list or group the shell carries on to the next line.
func leavesCommandOpen(line string) bool {
	trimmed := strings.TrimRight(line, " \t")
	return trimmed != "" && strings.IndexByte("|&;{(", trimmed[len(trimmed)-1]) >= 0
}

// gitCommitToolName is the built-in git_commit tool's name (internal/tools' GitCommitToolName,
// spelled here because this package is imported by tools, never the reverse). Its `files` are the
// paths it stages — a git verb's operands — which the project-config write view leaves out of sight.
const gitCommitToolName = "git_commit"

// gitCommitStagedKey is git_commit's argument naming the paths it stages.
const gitCommitStagedKey = "files"

// projectConfigViewOf builds the project-config write view of call (Rule.ProjectConfigView) from
// the write-shaped view's dropped keys: git_commit's staged paths drop out too, and a declared
// shell command line contributes what projectConfigTargetsOf reads off it. The built-in git_commit
// is known by its resolved tool, never by the call's name alone, so an unknown tool stays judged
// in full. Arguments that are not a JSON object leave the write-shaped view, writes, as it is.
func projectConfigViewOf(call domain.ToolCall, tool domain.Tool, shellKeys, dropped []string,
	writes string, exemptPaths []string) string {
	drop := dropped
	if tool != nil && tool.Name() == gitCommitToolName {
		drop = append(slices.Clone(dropped), gitCommitStagedKey)
	}
	if len(shellKeys) > 0 {
		if text, ok := shellWriteText(call, shellKeys, drop, projectConfigTargetsOf); ok {
			return maskExempt(normalize(text), exemptPaths)
		}
		return writes
	}
	if len(drop) == len(dropped) {
		return writes
	}
	return maskExempt(normalize(inspectableText(call, drop)), exemptPaths)
}

// collectArgs appends the string leaves of a decoded argument value, dropping the whole value
// of every TOP-LEVEL key whose spelling is in skip. Only depth 0 is skipped: a declaration
// names one of the tool's own argument keys, so a key of the same spelling nested inside
// another argument is inspected like any other leaf — a nested `{"x":{"body":"rm -rf /"}}`
// never borrows an exemption its tool did not declare. A declared array or object (a
// multi_find_and_replace `replacements`) is dropped whole.
func collectArgs(args any, b *strings.Builder, skip map[string]bool) {
	obj, isObject := args.(map[string]any)
	if !isObject {
		collectStrings(args, b)
		return
	}
	for k, e := range obj {
		if skip[keySpelling(k)] {
			continue
		}
		collectStrings(e, b)
	}
}

// collectStrings walks a decoded JSON value appending every string leaf (space-joined) so
// the guard inspects command lines and paths regardless of which argument key carries them,
// at any depth.
func collectStrings(v any, b *strings.Builder) {
	switch t := v.(type) {
	case string:
		b.WriteString(t)
		b.WriteByte(' ')
	case []any:
		for _, e := range t {
			collectStrings(e, b)
		}
	case map[string]any:
		for _, e := range t {
			collectStrings(e, b)
		}
	}
}

// normalize collapses all whitespace runs to single spaces, folds `\` to `/`, and
// lower-cases the text, so rule patterns are written against a single, predictable shape.
// The separator fold is what lets one set of forward-slash patterns recognise a Windows
// path: `C:\Users\alice\.ssh` arrives as `c:/users/alice/.ssh`, so every path rule gains
// Windows robustness from here rather than each pattern spelling both separators. It costs
// a little precision on non-path text that happens to carry a backslash (a `\t` inside a
// printf string reads as `/t`), which is an acceptable trade for a footgun-guard. This is
// the only "normalization" the guard does — it is deliberately not an obfuscation-resistant
// canonicaliser (ADR 0012: this is not the adversary game).
var whitespaceRun = regexp.MustCompile(`\s+`)

func normalize(s string) string {
	folded := strings.ReplaceAll(strings.ToLower(s), `\`, "/")
	return strings.TrimSpace(whitespaceRun.ReplaceAllString(folded, " "))
}

// exemptPlaceholder is what a masked path's spelling collapses to before any rule runs. It
// carries no slash and no dot, so no path rule can match through it: masking takes the path
// out of the guard's sight entirely rather than leaving a shape a rule might still catch.
const exemptPlaceholder = "<exempt>"

// apogeeHomeSegment is the control-plane segment whose home spellings maskExempt generalises.
const apogeeHomeSegment = "/.apogee/"

// maskExempt replaces every spelling of each exempt path in already-normalized text with
// exemptPlaceholder, so the rules that follow cannot see it. It is the one seam the
// dangerous-action guard's per-call exemptions run through: the caller names paths no rule may
// judge, and the text reaches EVERY rule — hard-refuse ones included — with those spellings
// already gone. Masking a path never masks its neighbours, so a command naming both an exempt
// dir and a guarded one still fires on the guarded half.
//
// An empty or nil exempt list returns text unchanged, byte for byte: the guard without
// exemptions is the guard as it was.
//
// Two spellings are masked per path. The literal one is the path itself, normalized, with any
// trailing separator dropped. A path under `~/.apogee/` masks additionally in every home
// spelling homeAnchor knows — `~/…`, `$HOME/…`, `/root/…`, `/home/<user>/…`, `/Users/<user>/…` —
// so the guard need not know which home an absolute path was built from. Both patterns mask
// the WHOLE path token that starts at the dir: a deeper path or a trailing separator collapses
// with it (`<dir>/gocache` → `<exempt>`, `<dir>/repo/.git/config` → `<exempt>`), so a rule
// keyed on a segment deeper down — `write-git-control-plane` on a repo cloned under the scratch
// dir — never sees that segment. A token with a `..` segment is the exception: it is left whole
// and unmasked (maskSpelling), since it may name a path outside the dir. The token ends at
// whitespace or a shell metacharacter, so what follows a `;`, `&&` or `|` stays fully judged
// (`cat <dir>/x;rm -rf /` → `cat <exempt>;rm -rf /`), and a sibling whose name merely extends the dir (`<dir>x`) does not mask at all.
//
// The patterns are compiled per call: an exemption list is a handful of paths and the guard is
// not a hot path. Cache by path string only if a benchmark says otherwise.
func maskExempt(text string, exempt []string) string {
	if text == "" || len(exempt) == 0 {
		return text
	}
	for _, path := range exempt {
		dir := strings.TrimRight(normalize(path), "/")
		if dir == "" {
			continue
		}
		text = maskSpelling(text, regexp.QuoteMeta(dir))
		if i := strings.Index(dir, apogeeHomeSegment); i >= 0 {
			text = maskSpelling(text, homeAnchor+regexp.QuoteMeta(dir[i:]))
		}
	}
	return text
}

// exemptTokenTail extends a masked path pattern to the end of its shell token: a `/` and
// everything up to the next whitespace or shell metacharacter (`;`, `|`, `&`, redirects,
// parentheses, quotes, backticks), or — when no `/` follows — a word boundary, which is what
// leaves a longer sibling name (`<dir>x`) unmasked.
const exemptTokenTail = `(?:/[^\s;|&<>()'"\x60]*|\b)`

// maskSpelling replaces every occurrence of one path pattern, extended over the rest of its
// shell token (exemptTokenTail), with exemptPlaceholder. A pattern that fails to compile
// leaves the text untouched, which is the stricter answer: the rules still see the path.
//
// A matched token with a `..` path segment is left whole and unmasked: `<dir>/../../.ssh`
// names a path outside the dir, so the rules judge it as if no exemption applied. The token is
// refused outright rather than cleaned or cut at the `..`, so the guard never has to reason
// about where a traversal lands — even one that stays inside the dir is judged in full. A `..`
// inside a name (`<dir>/a..b`) is not a segment and still masks.
func maskSpelling(text, pattern string) string {
	re, err := regexp.Compile(pattern + exemptTokenTail)
	if err != nil {
		return text
	}
	return re.ReplaceAllStringFunc(text, func(token string) string {
		if hasDotDotSegment(token) {
			return token
		}
		return exemptPlaceholder
	})
}

// hasDotDotSegment reports whether a slash-separated path token carries a `..` segment.
func hasDotDotSegment(token string) bool {
	for _, segment := range strings.Split(token, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}
