package security

import (
	"path"
	"strings"
)

// gitNetworkSubcommands are the git subcommands that reach a remote whatever word follows them.
var gitNetworkSubcommands = map[string]bool{
	"push": true, "fetch": true, "pull": true, "clone": true, "ls-remote": true,
}

// gitNetworkSubSubcommands are the git subcommands that reach a remote only through one
// subcommand of their own: `git remote update` and `git submodule update`.
var gitNetworkSubSubcommands = map[string]string{
	"remote": "update", "submodule": "update",
}

// RunsGitNetworkVerb reports whether command runs a git verb that reaches a remote — push,
// fetch, pull, clone, ls-remote, `remote update` or `submodule update` — in any of its simple
// commands: a pipeline, chain, subshell or substitution member included, read past wrappers
// (`env`, `nohup`, …), `NAME=value` assignments and git's global options (`-C <dir>`,
// `-c <k=v>`). It reads the line with the shell write view's tokenizer, so a word that only
// spells git (`echo git push`) or names a verb as an option value (`git log --grep push`) is no
// such run. Pure: it reads the text and nothing else.
func RunsGitNetworkVerb(command string) bool {
	for _, cmd := range splitSimpleCommands(command, workDir{}) {
		words := stripWrappers(cmd.words, lenientStrip)
		if len(words) == 0 || path.Base(words[0]) != "git" {
			continue
		}
		if _, rest := gitGlobalOptions(words[1:]); isGitNetworkVerb(rest) {
			return true
		}
	}
	return false
}

// isGitNetworkVerb reports whether rest — a git command's words from its subcommand on — runs
// a network verb. A `remote` or `submodule` reaches a remote through its own subcommand, the
// first word after it that is no option (`git submodule --quiet update`).
func isGitNetworkVerb(rest []string) bool {
	if len(rest) == 0 {
		return false
	}
	if gitNetworkSubcommands[rest[0]] {
		return true
	}
	want, ok := gitNetworkSubSubcommands[rest[0]]
	if !ok {
		return false
	}
	for _, w := range rest[1:] {
		if !strings.HasPrefix(w, "-") {
			return w == want
		}
	}
	return false
}
