package tools

import (
	"cmp"
	"slices"
	"strings"
)

// redactedMarker is what a configured secret's value becomes on its way out. It is deliberately
// NOT network.go's "[redacted-url]": that marker says a request URL was removed from an error
// string, this one says a credential value was removed from arbitrary output, and a reader who
// meets either wants to know which happened.
const redactedMarker = "[redacted]"

// RedactSecrets returns text with every occurrence of each of values replaced by "[redacted]".
//
// It is the OUTPUT-side half of the credential scrub whose input-side half is subprocessEnv
// (exec_common.go): the scrub keeps a configured `api-key-env:` value (ADR 0047) out of a child's
// environment, and this keeps a value the child printed anyway — from its own config file, from a
// URL it built, from an environment apogee did not spawn it with — out of the text apogee then
// hands a model, a reporter or a session record. The two are complementary rather than
// alternative: neither one makes the other redundant.
//
// Its callers cover every text a tool or a Reaction hands back (adr-0076-amend-1210):
// internal/agent's dispatch redacts every tool result — the built-in tools, read_file included,
// MCP tools, a delegation's and a Workflow's result, and the edit regions a result's Summary
// carries — and the tool-error text before the post-tool-result Reactions, the model, the session
// record or a Driver's Events read it; the gate redacts a `gate:` reaction's reason and its "did
// not answer" error text before the clamp; and the advise slot redacts an answer before it is
// capped and fenced. An `observe` (`run:`) payload is the one Reaction text left unredacted
// beyond the tool result it carries. Its write-side half is markerGuard below.
//
// values are RESOLVED secrets — the engine's secret value set (internal/agent's secretValues),
// never variable names: which values count, and how short a value may be before it is left out,
// is the set builder's question and not this function's. An empty value is skipped all the same,
// because it would otherwise match at every position and redact the whole of text. Values are
// replaced longest first, on a copy this function orders itself, so a secret that is a prefix of
// another never consumes the longer one and leaves its tail in the clear whatever order the caller
// handed them in.
//
// It is a pure function of text and values: no I/O, and nothing about the caller — tool, Reaction
// or subprocess — reaches it.
func RedactSecrets(text string, values []string) string {
	if text == "" || len(values) == 0 {
		return text
	}
	ordered := slices.Clone(values)
	slices.SortFunc(ordered, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, value := range ordered {
		if value == "" {
			continue
		}
		text = strings.ReplaceAll(text, value, redactedMarker)
	}
	return text
}

// markerWriteRefusal is the error a file-writing tool returns when its new content would put the
// redaction marker where a secret stands (markerGuard). It tells the model why in terms it can act
// on: the marker is apogee's stand-in for a value the model was never shown, so writing it back
// would destroy that value, and the edit has to leave the secret's text as the file holds it.
const markerWriteRefusal = nothingWritten + "the new content carries \"" + redactedMarker +
	"\", the marker that stands in for a configured secret this file holds; writing it would " +
	"replace the real value with the marker. Leave the text that shows as \"" + redactedMarker +
	"\" out of the edit, or ask the user to change that line"

// markerGuard is the write-side half of output redaction (adr-0076-amend-1210): a model that read a
// file holding a secret read "[redacted]" in its place, and a write built from that reading would
// put the marker over the real value. write_file, edit_existing_file, single_find_and_replace and
// multi_find_and_replace — every built-in that writes file content — each hold one and ask it before
// writing.
//
// It is the engine's secret value set feed (HostTools.SecretValues), called per check so a value
// the session gained after the tools were built counts. A nil guard — a tool built outside
// builtinToolsWith, or a host with no feed — checks nothing and every write proceeds as before.
type markerGuard func() []string

// refuses reports whether a write that turns current into updated must be refused: updated
// carries the marker while current holds a value of the secret set. A file holding no secret is
// written whatever the new content says — the marker is ordinary text there — and so is a write
// that carries no marker. Empty values are skipped, as RedactSecrets skips them.
func (g markerGuard) refuses(current, updated string) bool {
	if g == nil || !strings.Contains(updated, redactedMarker) {
		return false
	}
	for _, value := range g() {
		if value != "" && strings.Contains(current, value) {
			return true
		}
	}
	return false
}
