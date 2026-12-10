package security

import (
	"strings"
	"unicode"
)

// cmdEscapeCharacters are the characters cmd drops from a line before it runs it: the caret
// escape (`g^it`) and the double quote (`"git" push`).
const cmdEscapeCharacters = "^\""

// cmdWordSeparators are the characters, besides white space, that end a cmd word: the command
// separators `&` and `|` and the block parentheses.
const cmdWordSeparators = "&|()"

// cmdLeadingDelimiters are the characters cmd skips in front of a command name: `;`, `,` and
// `=` delimit like a space, and `@` silences the command's echo (`;git push`, `@git push`).
const cmdLeadingDelimiters = ";,=@"

// cmdDirectoryBuiltins are cmd's own builtins that change the working directory, beside the
// shared directoryBuiltins (pushd, popd), which cmd runs too.
var cmdDirectoryBuiltins = map[string]bool{"cd": true, "chdir": true}

// cmdGluedPathCharacters are the characters cmd lets a directory builtin's argument start
// with, glued to the builtin's name (`cd..`, `cd\other`, `cd/d`).
const cmdGluedPathCharacters = `.\/`

// cmdStartBuiltin is cmd's `start`, whose `/D <dir>` runs the started command in dir.
const cmdStartBuiltin = "start"

// CmdLineRunsGit reads command as Windows cmd runs it and reports whether it runs git at all
// (runsGit) and whether a git it runs uses another directory or repository than the line's start
// (elsewhere) — the escalation trust guard's two questions (ADR 0113 decision 8) for a terminal
// whose shell is not POSIX. Each answer is the union of the POSIX reading (RunsGit,
// RunsGitElsewhere) and a cmd reading, so a cmd line is never judged more leniently than the
// same text read by a POSIX shell. The cmd reading drops carets and double quotes, splits words
// on white space and `&`, `|`, `(`, `)`, and strips a leading `;`, `,`, `=` or `@` from each
// word. It runs git when a word's base name (`/` or `\` separated, case-insensitive, `.exe`
// dropped) is `git`, or when a word holds a substring expansion (`%PATH:~0,0%`) that could
// spell it. It moves on a directory builtin (`cd`, `chdir`, `pushd`, `popd`, case-insensitive,
// also glued to `.`, `\` or `/`), a bare drive word (`D:`), a `/D` after `start`, git's own
// repository options (gitRepositoryOptions) or a GIT_DIR-style assignment (any case); a line
// that moves and runs git is elsewhere. Like the POSIX reading it reads the line's text only and
// over-reads rather than under-reads: a word that merely spells git (`echo git`) counts. Pure.
func CmdLineRunsGit(command string) (runsGit, elsewhere bool) {
	words := cmdWords(command)
	runsGit = cmdWordsRunGit(words) || RunsGit(command)
	elsewhere = (runsGit && cmdWordsMove(words)) || RunsGitElsewhere(command)
	return runsGit, elsewhere
}

// cmdWords splits command into its cmd words: cmdEscapeCharacters dropped, split on white space
// and cmdWordSeparators, each word's leading cmdLeadingDelimiters stripped, empty words left out.
func cmdWords(command string) []string {
	unescaped := strings.Map(func(r rune) rune {
		if strings.ContainsRune(cmdEscapeCharacters, r) {
			return -1
		}
		return r
	}, command)
	fields := strings.FieldsFunc(unescaped, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(cmdWordSeparators, r)
	})
	words := make([]string, 0, len(fields))
	for _, field := range fields {
		if word := strings.TrimLeft(field, cmdLeadingDelimiters); word != "" {
			words = append(words, word)
		}
	}
	return words
}

// cmdWordsRunGit reports whether any of words runs git: its base name is `git` (cmdWordIsGit),
// or it holds a substring expansion, which can spell any name cmd will run.
func cmdWordsRunGit(words []string) bool {
	for _, word := range words {
		if cmdWordIsGit(word) || hasCmdSubstringExpansion(word) {
			return true
		}
	}
	return false
}

// cmdWordIsGit reports whether word names git: its base name, after the last `/` or `\`,
// case-insensitive and with a `.exe` suffix dropped, is `git` (`C:\Git\cmd\GIT.EXE`).
func cmdWordIsGit(word string) bool {
	base := strings.ToLower(word[strings.LastIndexAny(word, `/\`)+1:])
	return strings.TrimSuffix(base, ".exe") == "git"
}

// hasCmdSubstringExpansion reports whether word holds a cmd substring expansion, a `%` later
// followed by `:~` (`g%PATH:~0,0%it`).
func hasCmdSubstringExpansion(word string) bool {
	percent := strings.IndexByte(word, '%')
	return percent >= 0 && strings.Contains(word[percent+1:], ":~")
}

// cmdWordsMove reports whether any of words moves a git command to another directory or
// repository than the line's start: a directory builtin (cmdWordIsDirectoryBuiltin), a bare
// drive word (`D:`), a `/D` option after `start`, one of git's gitRepositoryOptions (with or
// without `=`, case-sensitive), or an assignment to a gitRepositoryVariables name (any case).
func cmdWordsMove(words []string) bool {
	isAfterStart := false
	for _, word := range words {
		if cmdWordIsDirectoryBuiltin(word) || isCmdDriveWord(word) {
			return true
		}
		if isAfterStart && len(word) >= 2 && strings.EqualFold(word[:2], "/d") {
			return true
		}
		name, _, isAssignment := strings.Cut(word, "=")
		if gitRepositoryOptions[name] || (isAssignment && gitRepositoryVariables[strings.ToUpper(name)]) {
			return true
		}
		isAfterStart = isAfterStart || strings.EqualFold(word, cmdStartBuiltin)
	}
	return false
}

// cmdWordIsDirectoryBuiltin reports whether word is a cmd directory builtin — cd, chdir, pushd
// or popd, case-insensitive — alone or glued to a cmdGluedPathCharacters character (`cd..`).
func cmdWordIsDirectoryBuiltin(word string) bool {
	name := strings.ToLower(word)
	if cut := strings.IndexAny(name, cmdGluedPathCharacters); cut >= 0 {
		name = name[:cut]
	}
	return cmdDirectoryBuiltins[name] || directoryBuiltins[name]
}

// isCmdDriveWord reports whether word is a bare drive letter and colon (`D:`), which cmd runs
// as a change to that drive's current directory.
func isCmdDriveWord(word string) bool {
	if len(word) != 2 || word[1] != ':' {
		return false
	}
	letter := word[0]
	return ('a' <= letter && letter <= 'z') || ('A' <= letter && letter <= 'Z')
}
