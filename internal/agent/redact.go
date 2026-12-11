package agent

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/airiclenz/apogee/internal/domain"
)

// minSecretLen is the shortest secret value output redaction replaces. A shorter value is left
// out of the set: a three-letter key would otherwise turn every word that contains it into
// "[redacted]", and the text a model reads into noise. Leaving one out is reported, once per
// source per session (secretValues), so the operator learns that key is not redacted.
const minSecretLen = 8

// secretSource is one place a secret value comes from, named for the operator's report — never by
// its value.
type secretSource struct {
	name  string
	value string
}

// secretValues is the ONE secret value set — what output redaction (tools.RedactSecrets) replaces
// with "[redacted]" — built from cfg, the Config its caller holds, at the moment of the call:
//
//   - the value of every environment variable the credential scrub names (cfg.SecretEnvNames —
//     `api-key-env:`, `headers-env:` and `client-secret-env:`), read with os.LookupEnv, so a name
//     the live holder gained mid-session is in the next set;
//   - the API key cfg binds this Agent to its server with;
//   - the Delegation target's API key, when routing is engaged (delegationTarget);
//   - and, for a delegate, the whole of its parent's set (parentSecrets), so a child redacts
//     everything the tree above it does plus its own bound key.
//
// A source with no value adds nothing; one whose value is shorter than minSecretLen characters is
// left out and reported through cfg.Report — never an Event, so the model never learns it — once
// per source per session across the whole tree (shortSecretsWarned). The set is deduplicated and
// ordered longest first.
//
// It is built per use and never cached: the scrub widens and the upstream rebinds mid-session, and
// a cached set would redact the departed key and miss the arrived one. cfg is never the live a.cfg
// read off another goroutine: callAdvise passes the Config its route holds, and the tools and the
// dispatch's output redaction (redactResult) reach the set through liveSecretValues, which copies
// what it needs under bindMu.
func (a *Agent) secretValues(cfg *domain.Config) []string {
	var sources []secretSource
	for _, configured := range cfg.SecretEnvNames() {
		name := strings.TrimSpace(configured)
		if name == "" {
			continue
		}
		if value, ok := os.LookupEnv(name); ok {
			sources = append(sources, secretSource{name: "the value of " + name, value: value})
		}
	}
	sources = append(sources, secretSource{name: "the bound API key", value: cfg.APIKey})
	if a.delegation != nil {
		if target := a.delegationTarget(); target != nil {
			sources = append(sources, secretSource{name: "the delegation target's API key", value: target.APIKey})
		}
	}

	var values []string
	if a.parentSecrets != nil {
		values = append(values, a.parentSecrets()...)
	}
	for _, source := range sources {
		if source.value == "" {
			continue
		}
		if utf8.RuneCountInString(source.value) < minSecretLen {
			a.reportShortSecret(cfg, source.name)
			continue
		}
		values = append(values, source.value)
	}
	slices.SortFunc(values, func(x, y string) int {
		return cmp.Or(cmp.Compare(len(y), len(x)), strings.Compare(x, y))
	})
	return slices.Compact(values)
}

// reportShortSecret tells the operator, once per session for each source, that the value of the
// source named is too short to redact. The line names the source and never the value.
func (a *Agent) reportShortSecret(cfg *domain.Config, source string) {
	if cfg.Report == nil || !a.shortSecretsWarned.first(source) {
		return
	}
	cfg.Report(fmt.Sprintf("redaction: %s is shorter than %d characters, so it is not redacted from tool output",
		source, minSecretLen))
}

// liveSecretValues is the secret value set over this Agent's live Config: what the tools' feed
// (Config.SecretValues) answers for a top-level Agent, what a delegate reads as its parent's
// set (parentSecrets), and what the dispatch redacts every tool result with (redactResult). A
// tool may run on any goroutine — a fan-out child's, a background workflow's — so the cells the
// set needs are copied under bindMu, the lock every Config commit takes (Rebind, SwitchUpstream,
// applyRehome), and the set is built from the copy.
func (a *Agent) liveSecretValues() []string {
	a.bindMu.RLock()
	cfg := domain.Config{
		Dial:          domain.Dial{APIKey: a.cfg.APIKey},
		SecretEnvVars: a.cfg.SecretEnvVars,
		SecretEnv:     a.cfg.SecretEnv,
		Report:        a.cfg.Report,
	}
	a.bindMu.RUnlock()
	return a.secretValues(&cfg)
}
