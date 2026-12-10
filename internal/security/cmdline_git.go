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

// cmdIfBuiltin is cmd's `if`, whose condition may hold an expanded word that names the command
// it runs.
const cmdIfBuiltin = "if"

// cmdCommandPrefixes are the words after which cmd runs the next word as a command name: `call`,
// a `for` loop's `do`, an `if`'s `else`, and cmd's own `/c` and `/k` (all case-insensitive).
var cmdCommandPrefixes = map[string]bool{"call": true, "do": true, "else": true, "/c": true, "/k": true}

// cmdRedirectionCharacters are the characters a cmd redirection starts with, after an optional
// handle digit (`>nul`, `2>&1`, `<in.txt`).
const cmdRedirectionCharacters = "><"

// cmdExpansionMarks are the characters that open and close a cmd variable expansion: `%X%`, and
// `!X!` under delayed expansion.
const cmdExpansionMarks = "%!"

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
// repository options (gitRepositoryOptions) or a GIT_DIR-style assignment (any case). It also
// moves when a command it runs before git is hidden by a variable expansion (cmdSegmentsMove): a
// word holding a `%…%` or `!…!` pair in command position (`%X% sub & git push`), or anywhere in an
// `if` command, in a segment that a later git segment follows — unless the word's base name is
// git itself (`"%ProgramFiles%\Git\cmd\git.exe" push`). A line that moves and runs git is
// elsewhere. Like the POSIX reading it reads the line's text only and over-reads rather than
// under-reads: a word that merely spells git (`echo git`) counts. Pure.
func CmdLineRunsGit(command string) (runsGit, elsewhere bool) {
	words := cmdWords(command)
	runsGit = cmdWordsRunGit(words) || RunsGit(command)
	moves := cmdWordsMove(words) || cmdSegmentsMove(cmdSegments(command))
	elsewhere = (runsGit && moves) || RunsGitElsewhere(command)
	return runsGit, elsewhere
}

// cmdWords splits command into its cmd words: cmdEscapeCharacters dropped, split on white space
// and cmdWordSeparators, each word's leading cmdLeadingDelimiters stripped, empty words left out.
func cmdWords(command string) []string {
	fields := strings.FieldsFunc(cmdUnescape(command), func(r rune) bool {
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

// cmdUnescape returns command with its cmdEscapeCharacters dropped.
func cmdUnescape(command string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(cmdEscapeCharacters, r) {
			return -1
		}
		return r
	}, command)
}

// cmdSegments splits command into the commands cmd runs one after another — the text between the
// separators `&`, `&&`, `||`, `|` and the block parentheses, after cmdEscapeCharacters are
// dropped — each as its cmdWords, empty segments left out. A `&` right after `>` or `<` belongs to
// a redirection (`2>&1`, `>&2`) and opens no segment.
func cmdSegments(command string) [][]string {
	unescaped := cmdUnescape(command)
	var segments [][]string
	start := 0
	for i := 0; i <= len(unescaped); i++ {
		if i < len(unescaped) && !isCmdSegmentSeparator(unescaped, i) {
			continue
		}
		if words := cmdWords(unescaped[start:i]); len(words) > 0 {
			segments = append(segments, words)
		}
		start = i + 1
	}
	return segments
}

// isCmdSegmentSeparator reports whether the byte at i of text separates two cmd segments: one of
// cmdWordSeparators, but not a `&` that a redirection's `>` or `<` precedes.
func isCmdSegmentSeparator(text string, i int) bool {
	if !strings.ContainsRune(cmdWordSeparators, rune(text[i])) {
		return false
	}
	return text[i] != '&' || i == 0 || !strings.ContainsRune(cmdRedirectionCharacters, rune(text[i-1]))
}

// cmdSegmentsMove reports whether a segment of segments hides a command behind a variable
// expansion (cmdSegmentHidesCommand) and a later segment runs git (cmdWordsRunGit): cmd may run
// any command there, a `cd` among them, before that git.
func cmdSegmentsMove(segments [][]string) bool {
	for i, segment := range segments {
		if !cmdSegmentHidesCommand(segment) {
			continue
		}
		for _, later := range segments[i+1:] {
			if cmdWordsRunGit(later) {
				return true
			}
		}
	}
	return false
}

// cmdSegmentHidesCommand reports whether segment holds a word with a variable expansion
// (hasCmdVariableExpansion) that cmd may run as a command: a word in command position
// (cmdCommandWords), or any word of an `if` command, whose condition can name it. A word whose
// base name is git (cmdWordIsGit) runs git, not a hidden command, and does not count.
func cmdSegmentHidesCommand(segment []string) bool {
	candidates := cmdCommandWords(segment)
	for _, command := range candidates {
		if strings.EqualFold(command, cmdIfBuiltin) {
			candidates = segment
			break
		}
	}
	for _, word := range candidates {
		if hasCmdVariableExpansion(word) && !cmdWordIsGit(word) {
			return true
		}
	}
	return false
}

// cmdCommandWords returns the words of segment that cmd runs as a command name: the first word
// after any leading redirections, the word after a cmdCommandPrefixes word, and `start`'s command
// word after its switches.
func cmdCommandWords(segment []string) []string {
	var commands []string
	addCommandAt := func(at int) {
		if at = skipCmdRedirections(segment, at); at < len(segment) {
			commands = append(commands, segment[at])
		}
	}
	addCommandAt(0)
	for i, word := range segment {
		switch name := strings.ToLower(word); {
		case cmdCommandPrefixes[name]:
			addCommandAt(i + 1)
		case name == cmdStartBuiltin:
			addCommandAt(skipCmdStartSwitches(segment, i+1))
		}
	}
	return commands
}

// skipCmdRedirections returns the index of the first word of words from at on that is not part
// of a redirection: a word starting, after an optional handle digit, with `>` or `<` is skipped,
// and so is the word after it when it names no target of its own (`> nul`, the `2>` of `2>&1`).
func skipCmdRedirections(words []string, at int) int {
	for at < len(words) {
		operator := strings.TrimLeft(words[at], "0123456789")
		if operator == "" || !strings.ContainsRune(cmdRedirectionCharacters, rune(operator[0])) {
			return at
		}
		at++
		if strings.Trim(operator, cmdRedirectionCharacters) == "" {
			at++
		}
	}
	return at
}

// skipCmdStartSwitches returns the index of the first word of words from at on that is not one of
// `start`'s switches: a word starting with `/` is skipped, and a bare `/D` (any case) skips its
// directory too.
func skipCmdStartSwitches(words []string, at int) int {
	for at < len(words) && strings.HasPrefix(words[at], "/") {
		if strings.EqualFold(words[at], "/d") {
			at++
		}
		at++
	}
	return at
}

// hasCmdVariableExpansion reports whether word holds a cmd variable expansion: a pair of `%` or
// of `!` (`%X%`, `c%PATH:~0,0%d`, `!X!`), whose value cmd substitutes before it runs the word.
func hasCmdVariableExpansion(word string) bool {
	for _, mark := range cmdExpansionMarks {
		if strings.Count(word, string(mark)) >= 2 {
			return true
		}
	}
	return false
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
