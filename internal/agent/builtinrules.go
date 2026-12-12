package agent

import (
	"context"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitconfigkeys"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/security"
)

// The built-in Allow rules (ADR 0115) ride the installed allow-rule set as ordinary entries of
// layer domain.AllowRuleBuiltIn (domain.BuiltInAllowRules), so they are live, tree-wide and
// switched off by leaving them out of the set. Their text only names them: what one covers is the
// stricter matcher below, never the word prefix a user rule's text is read as
// (terminalRulesCovering passes a built-in rule over). The one rule today is `git fetch`.

// gitFetchFlags are the only options the built-in `git fetch` rule lets through: each changes
// what is fetched or how much git prints, and none names a program, a path, a URL or a config
// value. Any other option — `--upload-pack`, `--server-option`, `--negotiation-tip`, a combined
// short form — makes the line ask.
var gitFetchFlags = map[string]bool{
	"-q": true, "--quiet": true, "-v": true, "--verbose": true, "--all": true,
	"-p": true, "--prune": true, "-P": true, "--prune-tags": true,
	"-t": true, "--tags": true, "-n": true, "--no-tags": true,
}

// builtInRuleCovering returns the first built-in terminal rule of rules whose stricter matcher
// covers command at site, or nil. A built-in rule whose text apogee has no matcher for covers
// nothing.
func (a *Agent) builtInRuleCovering(
	ctx context.Context,
	rules []domain.AllowRule,
	command string,
	site security.AllowSite,
) []domain.AllowRule {
	for _, r := range rules {
		if r.Layer != domain.AllowRuleBuiltIn || r.Kind != domain.AllowRuleTerminal {
			continue
		}
		if r.Text == domain.BuiltInGitFetchRule && a.coversGitFetch(ctx, command, site) {
			return []domain.AllowRule{r}
		}
	}
	return nil
}

// coversGitFetch reports whether the built-in `git fetch` rule covers command at site: the line
// reads (security.AllowCommandWords, so a workdir outside the workspace never matches — ADR 0114
// decision 5) as exactly one simple command `git fetch`, with no git global option, no wrapper,
// no leading `cd` and no word holding a `$`; its options are all gitFetchFlags; its first
// positional, if any, is a remote name the repository's own config defines and every later one is
// a refspec; and that config sets no key that reaches a program (gitconfigkeys.WriteViewSource)
// and no transport-trust key (gitconfigkeys.IsTransportTrustKey). The words are judged first, so
// a line that cannot match spawns no git.
func (a *Agent) coversGitFetch(ctx context.Context, command string, site security.AllowSite) bool {
	remote, ok := gitFetchRemote(command, site)
	if !ok {
		return false
	}
	entries, ok := a.readFetchRepoConfig(ctx, site.Workdir)
	if !ok {
		return false
	}
	return isFetchConfigClean(entries) && (remote == "" || hasConfiguredRemote(entries, remote))
}

// gitFetchRemote reads command as the built-in rule's `git fetch` line and returns the remote its
// first positional names ("" when it names none), or false when the line's words are anything
// else (coversGitFetch's syntactic conditions).
func gitFetchRemote(command string, site security.AllowSite) (string, bool) {
	commands, ok := security.AllowCommandWords(command, site)
	if !ok || len(commands) != 1 {
		return "", false
	}
	words := commands[0]
	if len(words) < 2 || words[0] != "git" || words[1] != "fetch" {
		return "", false
	}
	var positionals []string
	for _, w := range words[2:] {
		if strings.Contains(w, "$") {
			return "", false
		}
		if strings.HasPrefix(w, "-") {
			if !gitFetchFlags[w] {
				return "", false
			}
			continue
		}
		positionals = append(positionals, w)
	}
	if len(positionals) == 0 {
		return "", true
	}
	if !isRemoteNick(positionals[0]) {
		return "", false
	}
	return positionals[0], true
}

// isRemoteNick reports whether name can only be read by git as a remote's nickname, never a URL
// or a path: non-empty, led by neither `-` nor `.`, and built of ASCII letters, digits, `-`, `_`
// and `.` alone — no `/`, `\` or `:`. A configured remote with another name asks.
func isRemoteNick(name string) bool {
	if name == "" || name[0] == '-' || name[0] == '.' {
		return false
	}
	for _, r := range name {
		isAlnum := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !isAlnum && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

// readFetchRepoConfig lists the repository's own config at workdir the way the Escalation trust
// guard does — resolved as the terminal will run the call unconfined (escalationWorkdir), under
// the git repository variables the run inherits (escalationGitEnv), bounded by
// escalationTrustTimeout — and reports false when the read fails or outlasts that bound, so the
// call asks.
func (a *Agent) readFetchRepoConfig(ctx context.Context, workdir string) ([]gitexec.RepoLocalEntry, bool) {
	dir, err := a.escalationWorkdir(shellToolName, workdir)
	if err != nil {
		return nil, false
	}
	readCtx, cancel := context.WithTimeout(ctx, escalationTrustTimeout)
	defer cancel()

	entries, err := readRepoLocalConfig(readCtx, a.gitHost, dir, a.escalationGitEnv(shellToolName))
	if err != nil {
		return nil, false
	}
	return entries, true
}

// isFetchConfigClean reports whether no entry of the repository's own config is one the built-in
// rule steps aside for: a key that reaches a program (security.GitCommandConfigName, compiled
// from gitconfigkeys.WriteViewSource) or a transport-trust key. The key is lower-cased first,
// since the catalogue spells every key lower-case and a subsection keeps the case it was written
// in; a doubtful match only makes the call ask.
func isFetchConfigClean(entries []gitexec.RepoLocalEntry) bool {
	for _, entry := range entries {
		key := strings.ToLower(entry.Key)
		if security.GitCommandConfigName.MatchString(key) ||
			gitconfigkeys.IsTransportTrustKey(entry.Key, entry.Value, entry.HasValue) {
			return false
		}
	}
	return true
}

// hasConfiguredRemote reports whether the repository's own config gives the remote named name a
// URL (`remote.<name>.url`, the subsection as written).
func hasConfiguredRemote(entries []gitexec.RepoLocalEntry, name string) bool {
	key := "remote." + name + ".url"
	for _, entry := range entries {
		if entry.Key == key && entry.HasValue && entry.Value != "" {
			return true
		}
	}
	return false
}
