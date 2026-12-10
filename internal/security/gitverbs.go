package security

import (
	"path"
	"slices"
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

// RunsGit reports whether command runs git at all: any of its simple commands — a pipeline,
// chain, subshell or substitution member included — whose first word, read past wrappers
// (`env`, `nohup`, …) and `NAME=value` assignments, has base name `git` (`/usr/bin/git`
// counts). Whatever git subcommand follows counts too, an alias included, since a repo-local
// alias can stand for a network verb. It reads the line with the shell write view's tokenizer,
// so a word that only spells git (`echo git push`) is no such run. Pure: it reads the text and
// nothing else.
func RunsGit(command string) bool {
	for _, cmd := range splitSimpleCommands(command, workDir{}) {
		if words := stripWrappers(cmd.words, lenientStrip); len(words) > 0 && path.Base(words[0]) == "git" {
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

// gitRepositoryVariables are the environment variables that point git at another repository or
// work tree than the one its working directory reaches.
var gitRepositoryVariables = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_COMMON_DIR": true,
}

// GitRepositoryEnv returns the entries of env ("KEY=value") that set a gitRepositoryVariables
// name, verbatim and in order: the part of a child's inherited environment that points git at
// another repository or work tree than its working directory reaches. The name is compared
// case-insensitively (a Windows `Git_Dir=` counts), as Windows reads environment names; on POSIX
// git ignores a mixed-case entry, so passing it on unchanged keeps the reader's git reading what
// the child's git will.
func GitRepositoryEnv(env []string) []string {
	var kept []string
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if ok && gitRepositoryVariables[strings.ToUpper(name)] {
			kept = append(kept, entry)
		}
	}
	return kept
}

// gitRepositoryOptions are git's global options that point it at another directory or
// repository: `-C <dir>`, `--git-dir`, `--work-tree` (each in its `=` and space form) and
// `--bare`, which takes the working directory itself for the repository.
var gitRepositoryOptions = map[string]bool{
	"-C": true, "--git-dir": true, "--work-tree": true, "--bare": true,
}

// directoryBuiltins are the shell builtins besides `cd` that change the working directory. The
// shell write view follows a literal `cd` (simpleCommand.dir); these it does not follow, so any
// of them on the line counts as a move.
var directoryBuiltins = map[string]bool{"pushd": true, "popd": true}

// wrapperDirectoryOption names, for one wrapper leader, the options that run the wrapped command
// somewhere else: the short letters (each one of the wrapper's wrapperValueLetters) and the long
// option names (each one of its wrapperLongOptions).
type wrapperDirectoryOption struct {
	letters string
	names   []string
}

// wrapperDirectoryOptions are, per wrapper leader, the options that move the wrapped command:
// env's `-C`/`--chdir`, and sudo's `-D`/`--chdir` and `-R`/`--chroot`.
var wrapperDirectoryOptions = map[string]wrapperDirectoryOption{
	"env":  {letters: "C", names: []string{"chdir"}},
	"sudo": {letters: "DR", names: []string{"chdir", "chroot"}},
}

// RunsGitElsewhere reports whether any git simple command of command runs against a directory
// or repository other than the one the line starts in — the move the escalation trust guard
// refuses (ADR 0113 decision 8), since it reads the repository the call's workdir and its
// inherited GIT_DIR, GIT_WORK_TREE and GIT_COMMON_DIR name, never one the line itself moves to. The
// rule is any word that changes where a git command runs: a `cd` earlier in the line (a lost
// one included), a `pushd` or `popd` anywhere in it, an assignment to GIT_DIR, GIT_WORK_TREE or
// GIT_COMMON_DIR anywhere in it (`export` included, since it reaches every later command), a
// wrapper's directory option (`env -C`, `env --chdir`, `sudo -D`), or git's own `-C`,
// `--git-dir`, `--work-tree` or `--bare`. Every git simple command of the line is checked, not
// only those that run a network verb. Like RunsGitNetworkVerb it reads the line's own text and
// nothing else, and over-reads rather than under-reads: a word that only spells an assignment
// (`echo GIT_DIR=x`) counts too.
func RunsGitElsewhere(command string) bool {
	commands := splitSimpleCommands(command, workDir{})
	if lineMovesEveryCommand(commands) {
		for _, cmd := range commands {
			if words := stripWrappers(cmd.words, lenientStrip); len(words) > 0 && path.Base(words[0]) == "git" {
				return true
			}
		}
		return false
	}
	for _, cmd := range commands {
		if gitCommandMoves(cmd) {
			return true
		}
	}
	return false
}

// lineMovesEveryCommand reports whether a word of the line moves every command after it
// whatever simple command it sits in: a directory builtin the write view does not follow
// (directoryBuiltins), or an assignment to a gitRepositoryVariables name.
func lineMovesEveryCommand(commands []simpleCommand) bool {
	for _, cmd := range commands {
		if words := stripWrappers(cmd.words, lenientStrip); len(words) > 0 && directoryBuiltins[path.Base(words[0])] {
			return true
		}
		for _, w := range cmd.words {
			name, _, _ := strings.Cut(w, "=")
			if isAssignment(w) && gitRepositoryVariables[name] {
				return true
			}
		}
	}
	return false
}

// gitCommandMoves reports whether cmd is a git simple command that runs somewhere else than the
// line's start: a `cd` before it moved it, a wrapper in front of it carries a directory option,
// or git's own global options name another directory or repository.
func gitCommandMoves(cmd simpleCommand) bool {
	words := stripWrappers(cmd.words, lenientStrip)
	if len(words) == 0 || path.Base(words[0]) != "git" {
		return false
	}
	if cmd.dir != (workDir{}) {
		return true
	}
	if wrapperMovesCommand(cmd.words[:len(cmd.words)-len(words)]) {
		return true
	}
	options, _ := gitGlobalOptions(words[1:])
	for _, option := range options {
		name, _, _ := strings.Cut(option, "=")
		if gitRepositoryOptions[name] {
			return true
		}
	}
	return false
}

// wrapperMovesCommand reports whether prefix — the assignments and wrapper words stripWrappers
// strips in front of a leader — holds a wrapper's directory option (wrapperDirectoryOptions). A
// short cluster moves when its first value letter is a directory letter (`-C`, `-iC`, `-Cdir`);
// a long option when it names a directory option exactly or by unique prefix (`--chdir=x`,
// `--ch x`).
func wrapperMovesCommand(prefix []string) bool {
	wrapper := ""
	for _, w := range prefix {
		if !strings.HasPrefix(w, "-") || w == "-" || w == "--" {
			if wrapperLeaders[path.Base(w)] {
				wrapper = path.Base(w)
			}
			continue
		}
		if isWrapperDirectoryOption(w, wrapper) {
			return true
		}
	}
	return false
}

// isWrapperDirectoryOption reports whether option, an option word of wrapper, is one of its
// directory options (wrapperDirectoryOptions).
func isWrapperDirectoryOption(option, wrapper string) bool {
	directory, ok := wrapperDirectoryOptions[wrapper]
	if !ok {
		return false
	}
	if long, isLong := strings.CutPrefix(option, "--"); isLong {
		name, isResolved := longOptionName(long, wrapperLongOptions[wrapper])
		return isResolved && slices.Contains(directory.names, name)
	}
	flags := option[1:]
	letter := strings.IndexAny(flags, wrapperValueLetters[wrapper]+wrapperOptionalValueLetters[wrapper])
	return letter >= 0 && strings.IndexByte(directory.letters, flags[letter]) >= 0
}
