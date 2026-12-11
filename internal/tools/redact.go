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
