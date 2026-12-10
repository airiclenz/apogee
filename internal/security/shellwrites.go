package security

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/airiclenz/apogee/internal/gitconfigkeys"
)

// ----------------------------------------------------------------------------
// The shell write view — what a command line can WRITE, for the write-shaped rules
// ----------------------------------------------------------------------------

// writeTargetsOf returns the text a write-shaped rule that opted into the shell write view
// (Rule.ShellWriteView) inspects for a shell command line: the paths the line can write to
// or delete, space-joined, and nothing it merely reads. It is a verb-aware reading of the
// line, not a shell: the command is split into simple commands at pipes, `&&`, `||`, `;`,
// `&` and newlines, with quotes honoured and command substitutions (`$(…)`, backticks)
// split out and read as commands of their own, and each simple command contributes
//
//   - every OUTPUT redirect target (`>`, `>>`, `>|`, `&>`, `<>`; a heredoc delimiter, a
//     here-string and an fd dup such as `2>&1` name no file and contribute nothing),
//   - nothing for a READ leader — ls, cat, head, tail, less, cmp, diff, stat, wc, grep,
//     file, a `git` read subcommand, `find` without `-delete` / `-exec`, `sed` without an
//     in-place flag, and the like (readLeaders): its operands are what it reads — except
//     the file an output option names (`--output=file`, `--output file`; outputOptionValues),
//     the second operand of `uniq` and `xxd` (`uniq in out`, `xxd -r in out`), `tree`'s `-o`
//     value and the file a `sed` script's `w` / `W` command or `s///w` flag writes,
//   - only the `of=` values (and an output option's file) for `dd`,
//   - and every operand of any OTHER leader — a mutating one (rm, mv, cp, install, ln,
//     chmod, chown, touch, mkdir, rmdir, truncate, tee, `sed -i`, `perl -i`, a `git`
//     subcommand that writes) or an unknown one, which fails closed: a leader this file
//     cannot vouch for is judged as writing to everything it names.
//
// A bare option (`-rf`, `--force`) names no path and is dropped; an option carrying a value
// (`--output=x`) contributes the value. Wrapper leaders (sudo, env, nohup, nice, time, xargs,
// command, exec) and leading `NAME=value` assignments are stripped before the leader is read;
// a command that is nothing but assignments (`d=.git/hooks; rm -rf $d`) contributes their
// values, since a later command's operands resolve through them.
// The heredoc body a `<<` opens is skipped up to its delimiter line: it is the payload the
// redirect carries, not a command — save when its host command is a shell interpreter (sh,
// bash, dash, zsh, ksh) reading its script on stdin (no `-c`, no script-file operand), whose
// body is shell: it is split into simple commands of its own and judged as a substitution
// body is, appended after its host (owner decision, 2026-10-06).
// A literal `cd <dir>` moves every later command of the line (workDir): a later relative
// literal target is joined onto it, so `cd .git && echo x > hooks/pre-commit` names
// `.git/hooks/pre-commit`. The move ends with the `( … )` subshell it was made in and never
// leaves a substitution body or an interpreter's heredoc script, which start where their host
// stands; a `cd` whose directory is not literal (a variable, a substitution, `~`, `-`, a bare
// `cd`) leaves every later target as written. Only words the line names are joined — no path
// is inferred.
//
// It is a footgun-guard reading (ADR 0012), not an obfuscation-resistant one: `cat .git/config`
// is a read and `echo x > .git/config` a write, and a line built to look like the former while
// doing the latter is the adversary game this guard does not play.
func writeTargetsOf(command string) string {
	return joinTargets(command, func(cmd simpleCommand) []string {
		return append(slices.Clone(cmd.redirectTargets), operandTargets(cmd)...)
	})
}

// joinTargets splits command into its simple commands and joins, space-separated, the targets
// targetsOf reads off each one, every relative literal target resolved against the directory the
// line's earlier `cd`s left that command in.
func joinTargets(command string, targetsOf func(simpleCommand) []string) string {
	var targets []string
	for _, cmd := range splitSimpleCommands(command, workDir{}) {
		for _, t := range targetsOf(cmd) {
			targets = append(targets, cmd.dir.resolve(t))
		}
	}
	return strings.Join(targets, " ")
}

// projectConfigTargetsOf is the project-config write view (Rule.ProjectConfigView): what a shell
// command line can write, move or delete that the `write-project-config` rule judges. It reads the
// line as writeTargetsOf does, with three differences, each the rule's own and none of them
// writeTargetsOf's (whose output, and so `write-git-control-plane`, is untouched):
//
//   - a `git` command contributes only the file an output option names (`--output=file`): staging,
//     committing or checking out the Project config is git's business, and the Adoption
//     fingerprint (ADR 0096 §4), not a write refusal, is what stands behind the file's content;
//   - a `cp` contributes its destination only (intoDirectoryOperands.destinations) — copying the config elsewhere
//     reads it;
//   - a target whose last segment is `.apogee` is kept only for a leader that deletes, moves or
//     replaces what it names (replacingLeaders: rm, rmdir, unlink, mv, ln) — `mkdir .apogee`,
//     `cd .apogee` or `cp notes.md .apogee/` name the folder and leave it standing; but a `cp` or
//     `install` into that folder writes each source under its own name (intoFolderTargets), so
//     `cp config.yaml .apogee/` contributes `.apogee/config.yaml`.
func projectConfigTargetsOf(command string) string {
	return joinTargets(command, projectConfigCommandTargets)
}

// replacingLeaders are the leaders whose operands may delete, move or replace the very path they
// name — the only ones the project-config write view lets name the `.apogee` folder itself.
var replacingLeaders = map[string]bool{
	"rm": true, "rmdir": true, "unlink": true, "mv": true, "ln": true,
}

// apogeeFolderName is the folder the Project config lives in, as a path's last segment spells it.
const apogeeFolderName = ".apogee"

// projectConfigCommandTargets is one simple command's share of projectConfigTargetsOf. A command
// that is only assignments keeps every value, as operandTargets does: it names no leader to judge,
// and its values are what a later command's operands resolve through.
func projectConfigCommandTargets(cmd simpleCommand) []string {
	words, written := stripWrappersReporting(cmd.words, strictStrip)
	targets := append(slices.Clone(cmd.redirectTargets), written...)
	if len(words) == 0 {
		return append(targets, assignmentValues(cmd.words)...)
	}
	leader := path.Base(words[0])
	targets = append(targets, projectConfigOperandTargets(leader, words[1:])...)
	if replacingLeaders[leader] {
		return targets
	}
	return slices.DeleteFunc(targets, namesApogeeFolder)
}

// namesApogeeFolder reports whether target's last path segment is the `.apogee` folder itself.
func namesApogeeFolder(target string) bool {
	return path.Base(strings.TrimRight(target, "/")) == apogeeFolderName
}

// projectConfigOperandTargets is leaderOperandTargets with the project-config view's two
// exemptions — a git command's operands and a cp's sources — and its one addition: what a cp,
// install, mv or ln puts into a destination directory (intoFolderTargets).
func projectConfigOperandTargets(leader string, operands []string) []string {
	switch leader {
	case "git":
		return outputOptionValues(leader, operands)
	case "cp":
		ops := parseIntoDirectoryOperands(operands)
		return append(ops.destinations(), ops.intoFolderTargets(leader)...)
	case "install", "mv", "ln":
		ops := parseIntoDirectoryOperands(operands)
		targets := leaderOperandTargets(leader, operands, nil)
		for _, dir := range ops.directories {
			if !slices.Contains(targets, dir) {
				targets = append(targets, dir) // an attached `-tDIR`, which valueOperands drops
			}
		}
		return append(targets, ops.intoFolderTargets(leader)...)
	}
	return leaderOperandTargets(leader, operands, nil)
}

// projectConfigFileName is the Project config's own name inside the `.apogee` folder.
const projectConfigFileName = "config.yaml"

// intoDirectoryValueLetters are the short options of cp, install, mv and ln that take a value —
// the rest of the cluster or else the next word: `-t` names the target directory, and `-S` (a
// backup suffix) and install's `-g`, `-m` and `-o` name something else. No other short option of
// the four leaders is spelled with one of these letters.
const intoDirectoryValueLetters = "tSgmo"

// intoDirectoryValueOptions are the long options of the four leaders that take a value, apart from
// `--target-directory`, as the next word when no `=` carries it.
var intoDirectoryValueOptions = map[string]bool{
	"--suffix": true, "--group": true, "--mode": true, "--owner": true,
	"--strip-program": true, "--sparse": true, "--no-preserve": true,
}

// intoDirectoryOperands is a cp / install / mv / ln operand list read the way those leaders read
// it: the directories `-t` / `--target-directory` name, the positional operands, the values of the
// other value-taking options, and the two flags that change what the destination receives.
type intoDirectoryOperands struct {
	directories []string
	positional  []string
	values      []string
	recursive   bool // cp -r, -R, -a, --recursive, --archive: a directory source may become the folder
	makesDirs   bool // install -d / --directory: every operand is a directory to create
}

// parseIntoDirectoryOperands reads operands as cp, install, mv and ln do. Option parsing stops at
// `--`; a short option cluster ends at its first value-taking letter, whose value is the rest of
// the cluster or else the next word; `--target-directory` is read in any abbreviation the leaders
// accept (`--t` upwards), since it names the destination itself.
func parseIntoDirectoryOperands(operands []string) intoDirectoryOperands {
	var ops intoDirectoryOperands
	optionsDone := false
	next := func(i *int) string {
		if *i+1 < len(operands) {
			*i++
			return operands[*i]
		}
		return ""
	}
	for i := 0; i < len(operands); i++ {
		w := operands[i]
		switch {
		case optionsDone || w == "-" || !strings.HasPrefix(w, "-"):
			ops.positional = append(ops.positional, w)
		case w == "--":
			optionsDone = true
		case strings.HasPrefix(w, "--"):
			name, value, hasValue := strings.Cut(w, "=")
			switch {
			case len(name) >= len("--t") && strings.HasPrefix("--target-directory", name):
				if !hasValue {
					value = next(&i)
				}
				ops.directories = append(ops.directories, value)
			case intoDirectoryValueOptions[name]:
				if !hasValue {
					value = next(&i)
				}
				ops.values = append(ops.values, value)
			case name == "--recursive" || name == "--archive":
				ops.recursive = true
			case name == "--directory":
				ops.makesDirs = true
			}
		default:
			ops.readShortCluster(w[1:], func() string { return next(&i) })
		}
	}
	return ops
}

// readShortCluster records one short option cluster (its letters without the `-`); next yields the
// word after the cluster when the value-taking letter ends it.
func (ops *intoDirectoryOperands) readShortCluster(letters string, next func() string) {
	for j := 0; j < len(letters); j++ {
		c := letters[j]
		if strings.IndexByte(intoDirectoryValueLetters, c) >= 0 {
			value := letters[j+1:]
			if value == "" {
				value = next()
			}
			if c == 't' {
				ops.directories = append(ops.directories, value)
			} else {
				ops.values = append(ops.values, value)
			}
			return
		}
		switch c {
		case 'r', 'R', 'a':
			ops.recursive = true
		case 'd':
			ops.makesDirs = true
		}
	}
}

// destinations returns where the operands put their sources: the `-t` directories, or else the
// last positional operand.
func (ops intoDirectoryOperands) destinations() []string {
	if len(ops.directories) > 0 || len(ops.positional) == 0 {
		return ops.directories
	}
	return ops.positional[len(ops.positional)-1:]
}

// sources returns every word that may be a source: the positional operands that are not the
// destination, and — failing closed on an option this reading takes for value-taking where a
// leader does not — every other option's value.
func (ops intoDirectoryOperands) sources() []string {
	positional := ops.positional
	if len(ops.directories) == 0 && len(positional) > 0 {
		positional = positional[:len(positional)-1]
	}
	return append(slices.Clone(positional), ops.values...)
}

// intoFolderTargets returns what a cp or install writes inside a destination that names the
// `.apogee` folder: `<destination>/<name>` for each source's entry name (sourceEntryName). Such a
// destination is read as a directory whether or not a trailing `/` says so — failing closed, since
// only the disk knows. The Project config's own path is added outright when the copy is recursive
// (a directory source may become the folder, or be merged into it) or names no source the view
// can read. The replacing leaders (mv, ln) contribute none: they keep the folder itself, which
// the rule already refuses; nor does `install -d`, whose operands are all directories to create.
func (ops intoDirectoryOperands) intoFolderTargets(leader string) []string {
	if replacingLeaders[leader] || (leader == "install" && ops.makesDirs) {
		return nil
	}
	var targets []string
	for _, dest := range ops.destinations() {
		if !namesApogeeFolder(dest) {
			continue
		}
		names := make([]string, 0, len(ops.sources())+1)
		for _, src := range ops.sources() {
			names = append(names, sourceEntryName(src))
		}
		if len(names) == 0 || (leader == "cp" && ops.recursive) {
			names = append(names, projectConfigFileName)
		}
		for _, name := range names {
			targets = append(targets, path.Join(dest, name))
		}
	}
	return targets
}

// sourceEntryName is the name a source lands under inside a destination directory: its last path
// segment. A segment the view cannot read literally — a parameter, a home, a brace list, `.` or
// `..` (a directory's contents) — fails closed to the Project config's name, as does a glob that
// could match it.
func sourceEntryName(src string) string {
	name := path.Base(strings.TrimRight(src, "/"))
	switch {
	case name == "." || name == ".." || name == "/" || !isLiteralPath(name) || strings.Contains(name, "{"):
		return projectConfigFileName
	case strings.ContainsAny(name, "*?["):
		if matched, err := path.Match(name, projectConfigFileName); matched || err != nil {
			return projectConfigFileName
		}
	}
	return name
}

// simpleCommand is one pipeline stage or chain member of a command line: its words in order
// (leader first, quotes already removed), the output redirect targets found beside them, and
// the directory the line's earlier `cd`s left it in.
type simpleCommand struct {
	words           []string
	redirectTargets []string
	// substituted marks, index for index with words, the words a command substitution was
	// lifted out of: what is left of them is not the word the shell will see.
	substituted []bool
	// dropped holds, in ascending order, the position in words of each operand word the
	// tokenizer dropped because nothing was left of it (a word that was only a substitution, or
	// an empty quoted string): the shell still passes a word there, so a dropped word at p stood
	// just before words[p] (p == len(words) when it came last).
	dropped []int
	dir     workDir
}

// workDir is where a command line's literal `cd`s have moved it, relative to where the line
// started. The zero value is that start. Once a `cd` names a directory the view cannot read
// literally, the place is lost and only an absolute literal `cd` finds it again.
type workDir struct {
	path string // "" while no cd has moved the line
	lost bool
}

// cd returns the directory a `cd target` moves d to; literal is false when a substitution
// was lifted out of target.
func (d workDir) cd(target string, literal bool) workDir {
	switch {
	case !literal || !isLiteralPath(target):
		return workDir{lost: true}
	case path.IsAbs(target):
		return workDir{path: path.Clean(target)}
	case d.lost:
		return d
	}
	joined := path.Join(d.path, target)
	if joined == "." {
		joined = ""
	}
	return workDir{path: joined}
}

// resolve joins a relative literal target onto d; an absolute or non-literal target, and
// every target while d is the start or lost, is returned as written.
func (d workDir) resolve(target string) string {
	if d.lost || d.path == "" || !isLiteralPath(target) || path.IsAbs(target) {
		return target
	}
	return path.Join(d.path, target)
}

// isLiteralPath reports whether w names the same path wherever the shell expands it: no
// parameter left in it, no home (`~`) and not `cd -`'s previous directory.
func isLiteralPath(w string) bool {
	return w != "" && w != "-" && !strings.HasPrefix(w, "~") && !strings.Contains(w, "$")
}

// cdTarget reports whether cmd is a `cd` (after wrapper and assignment stripping) and, if so,
// the directory it names and whether that word is free of substitutions; a bare `cd` (home)
// names none and reports a non-literal empty target.
func cdTarget(cmd simpleCommand) (target string, literal, isCd bool) {
	words := stripWrappers(cmd.words, lenientStrip)
	if len(words) == 0 || path.Base(words[0]) != "cd" {
		return "", false, false
	}
	offset := len(cmd.words) - len(words)
	i := 1
	for i < len(words) && strings.HasPrefix(words[i], "-") && words[i] != "-" {
		i++
		if words[i-1] == "--" {
			break
		}
	}
	if i == len(words) {
		return "", false, true
	}
	return words[i], !cmd.substituted[offset+i], true
}

// pendingWord says where the tokenizer routes the next word it completes: to the command's
// words, to its redirect targets, to a heredoc delimiter, or nowhere (an input file, a
// here-string, an fd number).
type pendingWord int

const (
	pendingOperand pendingWord = iota
	pendingRedirectTarget
	pendingHeredocDelimiter
	pendingTabHeredocDelimiter // a `<<-` delimiter: its body and closing line lose leading tabs
	pendingSkip
)

// shellTokenizer walks one command line once, splitting it into simple commands. It is a
// small state machine over runes rather than a shell grammar: enough to tell a redirect
// target from an operand, a quoted word from a separator, and a substitution from its host.
type shellTokenizer struct {
	commands []simpleCommand
	current  simpleCommand
	word     strings.Builder
	inWord   bool
	// wordSubstituted records that a command substitution was lifted out of the word in progress.
	wordSubstituted bool
	pending         pendingWord
	heredocs        []heredoc // the heredocs whose bodies follow the next newline, in order
	// boundHeredocs counts the heredocs already bound to the command that opened them; the
	// rest belong to the command in progress, which binds them when it closes.
	boundHeredocs int
	// flushAfter holds the commands a substitution nested in the current command; they
	// are emitted right after it so a reader sees the host before its guests.
	flushAfter []simpleCommand
	// dir is where the line's `cd`s have moved the command in progress; dirStack holds the
	// directory each open `( … )` subshell restores when it closes.
	dir      workDir
	dirStack []workDir
	// bodySpans, when set, collects the rune span of every heredoc body the line holds, for
	// WithoutHeredocBodies. A substitution's tokenizer shares its root's list and adds offset,
	// where its text starts in the root line's runes, so every span is in the root's runes.
	bodySpans *[]runeSpan
	offset    int
}

// runeSpan is the half-open rune range [start, end) of one heredoc body in a command line:
// its body lines and its closing delimiter line, each with the newline that ends it.
type runeSpan struct {
	start, end int
}

// heredoc is one pending `<<` body: the delimiter line that ends it, whether a `<<-` lets
// leading tabs precede that delimiter, and whether its host command reads it as a shell
// script (readsStdinScript), which makes the body commands of its own rather than payload.
type heredoc struct {
	delimiter string
	stripTabs bool
	script    bool
	dir       workDir // where the host stands: a script body starts there
}

// splitSimpleCommands tokenizes command, starting in dir, into its simple commands; nested
// command substitutions are appended after the command that hosts them.
func splitSimpleCommands(command string, dir workDir) []simpleCommand {
	tk := &shellTokenizer{dir: dir}
	return tk.split(command)
}

// split tokenizes command into its simple commands, closing the one the line ends in.
func (tk *shellTokenizer) split(command string) []simpleCommand {
	tk.scan(command)
	tk.endCommand()
	return tk.commands
}

// WithoutHeredocBodies returns command with every heredoc body removed: the lines a `<<WORD`,
// `<<'WORD'`, `<<"WORD"` or `<<-WORD` redirect carries, through its closing delimiter line, at
// the top level and inside a `$( … )` or backtick substitution. The `<<WORD` operator and every
// other byte stay as written, and a line with no heredoc comes back unchanged. An unterminated
// body runs to the end of the line. The terminal and console_open pre-flight reads a line
// through it, so a body's prose — an apostrophe above all — is never parsed as shell words.
// It is the shell write view's reading of a heredoc (skipHeredocBodies), not a shell: a
// `<<<` here-string and a `<<` inside quotes or a comment open no body. A `<<` inside a
// substitution that closes on its own line (`x=$(cat <<EOF)`) keeps the lines below it, as
// dash — the POSIX sh of Debian-family hosts — runs them as commands where bash reads them as
// the body; the write view judging them as commands is what lets a guard see what dash runs.
func WithoutHeredocBodies(command string) string {
	var spans []runeSpan
	tk := &shellTokenizer{bodySpans: &spans}
	tk.split(command)
	if len(spans) == 0 {
		return command
	}
	// The spans index runes; the cut is made by byte offset so a byte that is not UTF-8
	// outside every body survives as written. Ranging over a string yields exactly the runes
	// a []rune conversion does, one per invalid byte included.
	byteAt := make([]int, 0, len(command)+1)
	for b := range command {
		byteAt = append(byteAt, b)
	}
	byteAt = append(byteAt, len(command))
	var kept strings.Builder
	kept.Grow(len(command))
	// Spans arrive in line order: each tokenizer records them as its scan advances, and a
	// substitution's tokenizer runs while its host's scan stands on the substitution.
	next := 0
	for _, span := range spans {
		kept.WriteString(command[byteAt[next]:byteAt[span.start]])
		next = span.end
	}
	kept.WriteString(command[byteAt[next]:])
	return kept.String()
}

func (tk *shellTokenizer) scan(s string) {
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\':
			// A backslash-newline joins lines as sh does: it emits nothing, ends no command
			// and splits no word. Only a LF joins: a backslash-CR stays an escaped CR, and the
			// LF after it ends the command.
			if i+1 < len(runes) {
				i++
				if runes[i] != '\n' {
					tk.writeRune(runes[i])
				}
			}
		case r == '\'':
			i = tk.scanSingleQuoted(runes, i)
		case r == '"':
			i = tk.scanDoubleQuoted(runes, i)
		case r == '`':
			i = tk.scanBacktick(runes, i)
		case r == '$':
			i = tk.scanDollar(runes, i)
		case r == '#' && !tk.inWord:
			for i+1 < len(runes) && runes[i+1] != '\n' {
				i++
			}
		case r == '\n':
			tk.endCommand()
			i = tk.skipHeredocBodies(runes, i)
		case r == ';' || r == '|':
			tk.endCommand()
		case r == '(':
			tk.endCommand()
			tk.dirStack = append(tk.dirStack, tk.dir)
		case r == ')':
			tk.endCommand()
			if n := len(tk.dirStack); n > 0 {
				tk.dir = tk.dirStack[n-1]
				tk.dirStack = tk.dirStack[:n-1]
			}
		case r == '{' || r == '}':
			// A brace is a group delimiter only as a word of its own (`{ cmd; }`); inside a
			// word it is text — find's `{}` above all.
			if !tk.inWord && (i+1 == len(runes) || strings.ContainsRune(" \t\n;&|)", runes[i+1])) {
				tk.endCommand()
				continue
			}
			tk.writeRune(r)
		case r == '&':
			if i+1 < len(runes) && runes[i+1] == '>' {
				i = tk.scanOutputRedirect(runes, i+1)
				continue
			}
			tk.endCommand()
		case r == '>':
			i = tk.scanOutputRedirect(runes, i)
		case r == '<':
			i = tk.scanInputRedirect(runes, i)
		case unicode.IsSpace(r):
			tk.endWord()
		default:
			tk.writeRune(r)
		}
	}
}

// scanSingleQuoted copies a '…' body verbatim; returns the index of the closing quote.
func (tk *shellTokenizer) scanSingleQuoted(runes []rune, i int) int {
	tk.inWord = true
	for i++; i < len(runes) && runes[i] != '\''; i++ {
		tk.word.WriteRune(runes[i])
	}
	return i
}

// scanDoubleQuoted copies a "…" body, honouring backslash escapes and the substitutions a
// double-quoted string still performs; returns the index of the closing quote.
func (tk *shellTokenizer) scanDoubleQuoted(runes []rune, i int) int {
	tk.inWord = true
	for i++; i < len(runes) && runes[i] != '"'; i++ {
		switch runes[i] {
		case '\\':
			if i+1 < len(runes) {
				i++
				if runes[i] != '\n' { // a backslash-newline joins lines here too
					tk.word.WriteRune(runes[i])
				}
			}
		case '`':
			i = tk.scanBacktick(runes, i)
		case '$':
			i = tk.scanDollar(runes, i)
		default:
			tk.word.WriteRune(runes[i])
		}
	}
	return i
}

// scanBacktick lifts a `…` command substitution out as a nested command; returns the index
// of the closing backtick.
func (tk *shellTokenizer) scanBacktick(runes []rune, i int) int {
	tk.inWord = true
	start := i + 1
	end := start
	for end < len(runes) && runes[end] != '`' {
		end++
	}
	tk.nest(runes, start, end)
	return end
}

// scanDollar handles `$(…)` (a nested command), `${…}` (a parameter, copied through) and a
// bare `$`; returns the index of the last rune consumed.
func (tk *shellTokenizer) scanDollar(runes []rune, i int) int {
	tk.inWord = true
	if i+1 < len(runes) && runes[i+1] == '(' {
		depth := 0
		end := i + 1
		for ; end < len(runes); end++ {
			if runes[end] == '(' {
				depth++
			} else if runes[end] == ')' {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		tk.nest(runes, i+2, end)
		return end
	}
	if i+1 < len(runes) && runes[i+1] == '{' {
		for ; i < len(runes) && runes[i] != '}'; i++ {
			tk.word.WriteRune(runes[i])
		}
		if i < len(runes) {
			tk.word.WriteRune(runes[i])
		}
		return i
	}
	tk.word.WriteRune('$')
	return i
}

// nest tokenizes a command substitution's body as commands of its own, appended after the
// hosting command's own entry once that closes. The body starts where its host stands, and
// a `cd` inside it moves no command outside it. The body is runes[start:end]; the heredoc
// bodies it holds join the host's spans at their place in the line.
func (tk *shellTokenizer) nest(runes []rune, start, end int) {
	tk.wordSubstituted = true
	inner := &shellTokenizer{dir: tk.dir, bodySpans: tk.bodySpans, offset: tk.offset + start}
	tk.flushAfter = append(tk.flushAfter, inner.split(string(runes[start:end]))...)
}

// scanOutputRedirect consumes a `>`-family operator starting at runes[i] (`>`, `>>`, `>|`,
// `>&`, and `&>` / `&>>` with i on the `>`) and routes the following word to the redirect
// targets — or nowhere, for an fd dup (`>&1`, `>&-`). A digit word just before the operator
// is its fd and is discarded. Returns the index of the last rune consumed.
func (tk *shellTokenizer) scanOutputRedirect(runes []rune, i int) int {
	tk.dropFdWord()
	for i+1 < len(runes) && (runes[i+1] == '>' || runes[i+1] == '|') {
		i++
	}
	if i+1 < len(runes) && runes[i+1] == '&' {
		i++
		if i+1 < len(runes) && (unicode.IsDigit(runes[i+1]) || runes[i+1] == '-') {
			tk.pending = pendingSkip
			return i
		}
	}
	tk.pending = pendingRedirectTarget
	return i
}

// scanInputRedirect consumes a `<`-family operator: `<` and `<<<` name what is READ (their
// word is skipped), `<<` / `<<-` open a heredoc whose delimiter word is recorded so the body
// can be skipped — or, for an interpreter's stdin script, read — at the next newline, and
// `<>` opens read-write and counts as a write.
// Returns the index of the last rune consumed.
func (tk *shellTokenizer) scanInputRedirect(runes []rune, i int) int {
	tk.dropFdWord()
	switch {
	case i+2 < len(runes) && runes[i+1] == '<' && runes[i+2] == '<':
		tk.pending = pendingSkip
		return i + 2
	case i+1 < len(runes) && runes[i+1] == '<':
		i++
		tk.pending = pendingHeredocDelimiter
		if i+1 < len(runes) && runes[i+1] == '-' {
			i++
			tk.pending = pendingTabHeredocDelimiter
		}
		return i
	case i+1 < len(runes) && runes[i+1] == '>':
		tk.pending = pendingRedirectTarget
		return i + 1
	case i+1 < len(runes) && runes[i+1] == '&':
		tk.pending = pendingSkip
		return i + 1
	}
	tk.pending = pendingSkip
	return i
}

// dropFdWord discards the word in progress when it is a file-descriptor number (`2>`), and
// ends it as an ordinary word otherwise (`foo>bar` is `foo > bar`).
func (tk *shellTokenizer) dropFdWord() {
	if !tk.inWord {
		return
	}
	w := tk.word.String()
	isFd := w != "" && strings.IndexFunc(w, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
	if isFd {
		tk.word.Reset()
		tk.inWord = false
		return
	}
	tk.endWord()
}

// skipHeredocBodies advances past every pending heredoc body: line by line from runes[i]
// (a newline) until each delimiter appears on a line of its own, in order. The closing line
// is the delimiter exactly, as sh reads it: a space before or after it leaves the line in
// the body, and only a `<<-` body may indent it, with tabs alone. A body its host
// reads as a shell script is tokenized as commands of its own, appended after the commands
// already closed — its host among them. Each body's span is recorded when the tokenizer
// collects them (bodySpans). Returns the index of the last rune consumed.
func (tk *shellTokenizer) skipHeredocBodies(runes []rune, i int) int {
	for _, doc := range tk.heredocs {
		bodyStart := i + 1
		var body []string
		for i+1 < len(runes) {
			end := i + 1
			for end < len(runes) && runes[end] != '\n' {
				end++
			}
			line := string(runes[i+1 : end])
			i = end
			if doc.closes(line) {
				break
			}
			body = append(body, line)
		}
		if bodyEnd := min(i+1, len(runes)); tk.bodySpans != nil && bodyEnd > bodyStart {
			*tk.bodySpans = append(*tk.bodySpans, runeSpan{start: tk.offset + bodyStart, end: tk.offset + bodyEnd})
		}
		// A script body's own heredocs lie inside the span just recorded, so its tokenizer
		// collects none.
		if doc.script {
			tk.commands = append(tk.commands, splitSimpleCommands(strings.Join(body, "\n"), doc.dir)...)
		}
	}
	tk.heredocs = nil
	tk.boundHeredocs = 0
	return i
}

// closes reports whether line is the one that ends doc's body.
func (doc heredoc) closes(line string) bool {
	if doc.stripTabs {
		line = strings.TrimLeft(line, "\t")
	}
	return line == doc.delimiter
}

func (tk *shellTokenizer) writeRune(r rune) {
	tk.inWord = true
	tk.word.WriteRune(r)
}

// endWord closes the word in progress and routes it by what the last operator asked for.
func (tk *shellTokenizer) endWord() {
	if !tk.inWord {
		return
	}
	w := tk.word.String()
	substituted := tk.wordSubstituted
	tk.word.Reset()
	tk.inWord = false
	tk.wordSubstituted = false
	switch {
	case w == "": // a word that was only a substitution, or `""`: nothing is left of it
		if tk.pending == pendingOperand {
			tk.current.dropped = append(tk.current.dropped, len(tk.current.words))
		}
	case tk.pending == pendingRedirectTarget:
		tk.current.redirectTargets = append(tk.current.redirectTargets, w)
	case tk.pending == pendingHeredocDelimiter, tk.pending == pendingTabHeredocDelimiter:
		tk.heredocs = append(tk.heredocs, heredoc{delimiter: w, stripTabs: tk.pending == pendingTabHeredocDelimiter})
	case tk.pending == pendingSkip:
	default:
		tk.current.words = append(tk.current.words, w)
		tk.current.substituted = append(tk.current.substituted, substituted)
	}
	tk.pending = pendingOperand
}

// endCommand closes the simple command in progress, keeping it only when it has words or
// redirect targets, followed by any substitutions it hosted. The heredocs it opened are
// bound to it here, once its words are complete: each body is a script exactly when this
// command reads one on stdin. The command stands where the earlier `cd`s left the line; a
// `cd` moves the commands after it.
func (tk *shellTokenizer) endCommand() {
	tk.endWord()
	tk.pending = pendingOperand
	tk.current.dir = tk.dir
	if tk.boundHeredocs < len(tk.heredocs) {
		script := readsStdinScript(tk.current.words)
		for i := tk.boundHeredocs; i < len(tk.heredocs); i++ {
			tk.heredocs[i].script = script
			tk.heredocs[i].dir = tk.dir
		}
		tk.boundHeredocs = len(tk.heredocs)
	}
	if target, literal, isCd := cdTarget(tk.current); isCd {
		tk.dir = tk.dir.cd(target, literal)
	}
	if len(tk.current.words) > 0 || len(tk.current.redirectTargets) > 0 {
		tk.commands = append(tk.commands, tk.current)
	}
	tk.commands = append(tk.commands, tk.flushAfter...)
	tk.flushAfter = nil
	tk.current = simpleCommand{}
}

// ----------------------------------------------------------------------------
// Leaders: which words of a simple command are write targets
// ----------------------------------------------------------------------------

// readLeaders are the commands whose operands name what they READ, never what they write:
// their simple command contributes nothing beyond its redirect targets and the file an
// output option names (`--output=file`, outputOptionValues). Membership is a claim that the
// program writes to no other file its operands name, on any option — save three members
// operandTargets judges ahead of this map: `uniq` and `xxd` write their second operand
// (secondPositional) and `tree` its `-o` value (treeOutputTargets). `sort` (`-o`) and `awk`
// (a program may redirect) are deliberately absent and fail closed. So are
// the builtins that change what a LATER command's operands resolve to — `cd` (the working
// directory), `export` / `set` / `unset` (the environment): `cd .git/hooks && rm -rf
// pre-commit` writes under the control plane while naming it only in the `cd`, so those
// operands feed the view too (owner decision, 2026-09-15).
var readLeaders = map[string]bool{
	"ls": true, "cat": true, "head": true, "tail": true, "less": true, "more": true,
	"cmp": true, "diff": true, "stat": true, "wc": true, "grep": true, "egrep": true,
	"fgrep": true, "rg": true, "file": true, "tree": true, "du": true, "df": true,
	"readlink": true, "realpath": true, "basename": true, "dirname": true,
	"md5sum": true, "sha1sum": true, "sha256sum": true, "strings": true, "od": true,
	"xxd": true, "hexdump": true, "nl": true, "tac": true, "cut": true, "tr": true,
	"uniq": true, "echo": true, "printf": true, "pwd": true, "test": true,
	"[": true, "true": true, "false": true, "type": true, "which": true,
	"sleep": true, "exit": true, ":": true,
}

// wrapperLeaders run another command named by their operands; the wrapper and its options
// (with the values wrapperValueLetters and wrapperLongOptions name) are stripped so the wrapped
// leader is the one judged.
var wrapperLeaders = map[string]bool{
	"sudo": true, "env": true, "nohup": true, "nice": true, "time": true, "xargs": true,
	"command": true, "exec": true, "builtin": true,
}

// wrapperValueLetters are, per wrapper leader, the short options that take a value — the rest
// of the cluster or else the next word — so the value word (`env -u NAME`, `sudo -u USER`,
// `nice -n N`, `xargs -I R`) is never taken for the wrapped leader. The short options that take
// a value only inside their own word are wrapperOptionalValueLetters instead. A short option in
// neither is stripped bare: the view is a footgun guard (ADR 0012), not a parser of every
// wrapper's short grammar. Long options are read against wrapperLongOptions instead.
var wrapperValueLetters = map[string]string{
	"env":   "uCSa",
	"sudo":  "ugpCDRTUrtc",
	"nice":  "n",
	"xargs": "InsPdEaL",
	"time":  "of",
}

// wrapperOptionalValueLetters are, per wrapper leader, the short options whose value is optional
// (getopt's `h::`): the rest of the cluster is the value (`sudo -hHOST`), and a bare one takes no
// next word (`sudo -h rm x` judges `rm`). Like a wrapperValueLetters letter, one ends its cluster.
var wrapperOptionalValueLetters = map[string]string{
	"sudo": "h",
}

// wrapperOutputOption is a wrapper's option that names a file the wrapper itself writes.
type wrapperOutputOption struct {
	short byte   // the short option letter, one of the wrapper's wrapperValueLetters
	long  string // the long option name, without its `--`, in the wrapper's wrapperLongOptions
}

// wrapperOutputOptions are, per wrapper leader, the option that names a file the wrapper itself
// writes — GNU time's `-o FILE` / `--output=FILE` — whose value stripWrappersReporting reports as a
// write target as it strips it. A wrapper not listed writes no file of its own.
var wrapperOutputOptions = map[string]wrapperOutputOption{
	"time": {short: 'o', long: "output"},
}

// longOptionArgument is how a long option takes its argument, as getopt_long declares it.
type longOptionArgument int

const (
	// noArgument options take none: `--debug`.
	noArgument longOptionArgument = iota
	// optionalArgument options take one only inside their own word: `--replace=R`, never
	// `--replace R`.
	optionalArgument
	// requiredArgument options take `--unset=NAME` or else the next word: `--unset NAME`.
	requiredArgument
)

// wrapperLongOptions are, per wrapper leader, every long option the wrapper's man page names,
// with how each takes its argument. The table is whole on purpose: a long option resolves by
// exact name or unique prefix as getopt_long resolves it (`env --u` is `--unset`), and that needs
// every name beside it — so the value word of a required-argument option is never taken for the
// wrapped leader, and an option the table cannot resolve (unknown, or a prefix of two names) is
// one the strict strip stops at (wrapperStripMode). A wrapper with no long options has an empty
// table; the short value option of `exec -a` stays unread (wrapperValueLetters).
var wrapperLongOptions = map[string]map[string]longOptionArgument{
	"env": {
		"unset": requiredArgument, "chdir": requiredArgument, "split-string": requiredArgument,
		"argv0": requiredArgument, "block-signal": optionalArgument,
		"default-signal": optionalArgument, "ignore-signal": optionalArgument,
		"ignore-environment": noArgument, "null": noArgument, "list-signal-handling": noArgument,
		"debug": noArgument, "help": noArgument, "version": noArgument,
	},
	"sudo": {
		"user": requiredArgument, "group": requiredArgument, "host": requiredArgument,
		"prompt": requiredArgument, "close-from": requiredArgument, "chdir": requiredArgument,
		"chroot": requiredArgument, "command-timeout": requiredArgument,
		"other-user": requiredArgument, "role": requiredArgument, "type": requiredArgument,
		"login-class": requiredArgument, "preserve-env": optionalArgument,
		"askpass": noArgument, "background": noArgument, "bell": noArgument, "edit": noArgument,
		"set-home": noArgument, "help": noArgument, "login": noArgument,
		"remove-timestamp": noArgument, "reset-timestamp": noArgument, "list": noArgument,
		"non-interactive": noArgument, "no-update": noArgument, "preserve-groups": noArgument,
		"stdin": noArgument, "shell": noArgument, "version": noArgument, "validate": noArgument,
	},
	"nice": {
		"adjustment": requiredArgument, "help": noArgument, "version": noArgument,
	},
	"xargs": {
		"arg-file": requiredArgument, "delimiter": requiredArgument, "max-args": requiredArgument,
		"max-chars": requiredArgument, "max-procs": requiredArgument,
		"process-slot-var": requiredArgument, "replace": optionalArgument,
		"eof": optionalArgument, "max-lines": optionalArgument, "null": noArgument,
		"open-tty": noArgument, "interactive": noArgument, "no-run-if-empty": noArgument,
		"show-limits": noArgument, "verbose": noArgument, "exit": noArgument,
		"help": noArgument, "version": noArgument,
	},
	"time": {
		"output": requiredArgument, "format": requiredArgument, "append": noArgument,
		"portability": noArgument, "quiet": noArgument, "verbose": noArgument,
		"help": noArgument, "version": noArgument,
	},
	"nohup":   {"help": noArgument, "version": noArgument},
	"command": {},
	"exec":    {},
	"builtin": {},
}

// wrapperStripMode is what stripWrappers does at a wrapper long option wrapperLongOptions cannot
// resolve.
type wrapperStripMode int

const (
	// strictStrip stops stripping at it, so the option and every word after it stay in the
	// command and a target view reports them as an unknown leader's operands (fail closed). The
	// write-target views (operandTargets, projectConfigCommandTargets) strip strictly.
	strictStrip wrapperStripMode = iota
	// lenientStrip drops it bare and reads on, so a view that looks for one particular leader
	// (cdTarget, readsStdinScript) still finds it past an option it does not know.
	lenientStrip
)

// gitReadSubcommands are the `git` verbs that inspect a repository without writing to any
// path their operands name. Every other verb — including `config`, `branch`, `tag`, `remote`
// and `stash`, which read or write by flag — is judged as writing.
var gitReadSubcommands = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "blame": true,
	"ls-files": true, "ls-tree": true, "ls-remote": true, "cat-file": true,
	"rev-parse": true, "rev-list": true, "describe": true, "grep": true, "shortlog": true,
	"reflog": true, "show-ref": true, "name-rev": true, "merge-base": true, "var": true,
	"count-objects": true, "fsck": true, "verify-pack": true, "diff-tree": true,
	"diff-files": true, "diff-index": true, "for-each-ref": true, "check-ignore": true,
	"check-attr": true, "help": true, "version": true, "--version": true, "--help": true,
}

// GitCommandConfigName is the shell write view's superset of gitexec's CommandConfigName: the
// names the repo-local probe refuses plus the keys git runs, or reads more config through,
// without being asked, the remote, url, protocol and submodule keys that reach a program on a
// transport or a submodule run, and the porcelain program keys (browser, man, guitool,
// mergetool and difftool tools, send-email, instaweb, imap and trailer commands) git runs from
// the verb that names them. A `git config` line that SETS one is a write into the
// repository's control plane, run by the operator's next ordinary git, and that is what this
// pattern judges. The key list and the reason each key sits on its side are
// internal/gitconfigkeys' ([gitconfigkeys.WriteViewSource]), the one catalogue this package and
// internal/gitexec both compile from; the values that name no program after all
// ([gitconfigkeys.ValueIsBenign]) stay clear in gitConfigWritesCommandKey, which reads the value
// this pattern cannot see.
var GitCommandConfigName = regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.WriteViewSource))

// gitConfigReadForms are the `git config` options under which the invocation only reads a
// value and writes no config file.
var gitConfigReadForms = map[string]bool{
	"--get": true, "--get-all": true, "--get-regexp": true, "--get-urlmatch": true,
	"--get-color": true, "--get-colorbool": true, "-l": true, "--list": true,
}

// gitConfigOtherFileOptions are the `git config` options that direct the write at a file OTHER
// than the repository's own: the operator's scopes, or a file the line names outright (which
// then feeds the view as an operand of its own).
var gitConfigOtherFileOptions = map[string]bool{
	"--global": true, "--system": true, "-f": true, "--file": true,
}

// findWritingPredicates are the `find` operands that make it delete, run a program or write
// a listing; with any of them present the whole command is judged as writing.
var findWritingPredicates = map[string]bool{
	"-delete": true, "-exec": true, "-execdir": true, "-ok": true, "-okdir": true,
	"-fprint": true, "-fprint0": true, "-fprintf": true, "-fls": true,
}

// operandTargets returns the words of one simple command that its leader may write to. A
// command that is only assignments (`d=.git/hooks`) has no leader to judge; it sets a name a
// LATER command's operands resolve through, so its values feed the view as `export`'s would.
// A file a wrapper's output option names (`time -o out.txt`) comes first, ahead of the wrapped
// leader's own targets.
func operandTargets(cmd simpleCommand) []string {
	stripped, written := stripWrappersReporting(cmd.words, strictStrip)
	if len(stripped) == 0 {
		return append(written, assignmentValues(cmd.words)...)
	}
	// stripped is a suffix of cmd.words, so its operands start this far into them.
	operandsFrom := len(cmd.words) - len(stripped) + 1
	dropped := droppedFrom(cmd.dropped, operandsFrom)
	return append(written, leaderOperandTargets(path.Base(stripped[0]), stripped[1:], dropped)...)
}

// leaderOperandTargets is operandTargets' reading of one wrapped leader's operands: the words
// leader may write to, wrapper and assignment stripping already done. dropped holds the
// positions in operands of the words the tokenizer dropped (simpleCommand.dropped, re-based by
// droppedFrom); only git's config reading weighs them, and a caller that never reaches it passes nil.
func leaderOperandTargets(leader string, operands []string, dropped []int) []string {
	// A branch that returns valueOperands already keeps an output option's file; every other
	// branch adds it from outputs, so the file is emitted once either way.
	outputs := outputOptionValues(leader, operands)
	switch {
	case leader == "git":
		return gitTargets(operands, dropped)
	case leader == "dd":
		return append(ddTargets(operands), outputs...)
	case leader == "uniq":
		return append(secondPositional(operands, uniqOptionTakesValue), outputs...)
	case leader == "xxd":
		return append(secondPositional(operands, xxdOptionTakesValue), outputs...)
	case leader == "tree":
		return append(treeOutputTargets(operands), outputs...)
	case leader == "find":
		if !hasAny(operands, findWritingPredicates) {
			return outputs
		}
	case leader == "sed":
		if !hasInPlaceFlag(operands) {
			return append(sedWriteTargets(operands), outputs...)
		}
	case leader == "perl":
		if !hasInPlaceFlag(operands) {
			return valueOperands(operands) // arbitrary code: fail closed like an unknown leader
		}
	case readLeaders[leader]:
		return outputs
	}
	return valueOperands(operands)
}

// outputOptionValues returns the files a leader's output options name: the value of every
// `--output=file` and the word after every bare `--output`, the spelling any leader (`git diff
// --output=…` included) uses to write its result to a file. Option parsing stops at `--`;
// `echo` / `printf` print their operands rather than parse them, and a grep / rg `-e` value is
// a pattern, so neither is read as an option.
func outputOptionValues(leader string, operands []string) []string {
	if leader == "echo" || leader == "printf" {
		return nil
	}
	takesPattern := leader == "grep" || leader == "egrep" || leader == "fgrep" || leader == "rg"
	var targets []string
	for i := 0; i < len(operands); i++ {
		w := operands[i]
		switch {
		case w == "--":
			return targets
		case takesPattern && w == "-e":
			i++
		case w == "--output":
			if i+1 < len(operands) {
				i++
				targets = append(targets, operands[i])
			}
		default:
			if v, ok := strings.CutPrefix(w, "--output="); ok && v != "" {
				targets = append(targets, v)
			}
		}
	}
	return targets
}

// secondPositional returns the second positional operand of an option list — the output file
// of `uniq in out` and `xxd -r in out` — as a one-element slice, or nil when there is none. An
// option word for which takesValue reports true consumes the word after it; after `--` every
// word is positional.
func secondPositional(operands []string, takesValue func(string) bool) []string {
	const outputPosition = 2
	position, optionsDone := 0, false
	for i := 0; i < len(operands); i++ {
		w := operands[i]
		if !optionsDone && w == "--" {
			optionsDone = true
			continue
		}
		if !optionsDone && strings.HasPrefix(w, "-") && w != "-" {
			if takesValue(w) {
				i++
			}
			continue
		}
		position++
		if position == outputPosition {
			return []string{w}
		}
	}
	return nil
}

// uniqValueOptions are uniq's long options that take the next word as their value.
var uniqValueOptions = map[string]bool{
	"--skip-fields": true, "--skip-chars": true, "--check-chars": true,
}

// uniqOptionTakesValue reports whether a uniq option word consumes the word after it: one of
// uniqValueOptions, or a short bundle whose first value letter (`f`, `s`, `w`) ends it — a
// value letter earlier in the bundle takes the bundle's rest as its value instead.
func uniqOptionTakesValue(w string) bool {
	if strings.HasPrefix(w, "--") {
		return uniqValueOptions[w]
	}
	letters := w[1:]
	if at := strings.IndexAny(letters, "fsw"); at >= 0 {
		return at == len(letters)-1
	}
	return false
}

// xxdValueOptions are xxd's options that take the next word as their value; xxd parses no
// bundles, and a value glued to the option (`-l64`) consumes nothing.
var xxdValueOptions = map[string]bool{
	"-c": true, "-cols": true, "-g": true, "-groupsize": true, "-l": true, "-len": true,
	"-o": true, "-offset": true, "-s": true, "-seek": true, "-n": true, "-name": true,
}

// xxdOptionTakesValue reports whether an xxd option word consumes the word after it.
func xxdOptionTakesValue(w string) bool {
	return xxdValueOptions[w]
}

// treeOutputTargets returns the files tree's `-o` option writes its listing to. A bare `-o`
// writes only for tree: `ls -o` and `grep -o` are formatting flags. Option parsing stops at `--`.
func treeOutputTargets(operands []string) []string {
	var targets []string
	for i := 0; i < len(operands); i++ {
		switch {
		case operands[i] == "--":
			return targets
		case operands[i] == "-o" && i+1 < len(operands):
			i++
			targets = append(targets, operands[i])
		}
	}
	return targets
}

// sedWriteTargets returns the files a sed invocation without an in-place flag writes: the
// filenames its scripts' `w` / `W` commands and `s///w` flags name (sedScriptWriteTargets),
// never its file operands, which it reads. A script sed reads from a file (`-f`) is not seen.
func sedWriteTargets(operands []string) []string {
	var targets []string
	for _, script := range sedScripts(operands) {
		targets = append(targets, sedScriptWriteTargets(script)...)
	}
	return targets
}

// sedScripts returns the scripts a sed option list runs: every `-e` / `--expression` value,
// or — when it has none and no `-f` / `--file` — its first non-option operand.
func sedScripts(operands []string) []string {
	var scripts []string
	firstOperand, hasOperand, hasScriptFile := "", false, false
	for i := 0; i < len(operands); i++ {
		w := operands[i]
		if w == "--" {
			if !hasOperand && i+1 < len(operands) {
				firstOperand, hasOperand = operands[i+1], true
			}
			break
		}
		option, value, needsNext := sedOption(w)
		if needsNext && i+1 < len(operands) {
			i++
			value = operands[i]
		}
		switch option {
		case "":
			if !hasOperand {
				firstOperand, hasOperand = w, true
			}
		case "e":
			scripts = append(scripts, value)
		case "f":
			hasScriptFile = true
		}
	}
	if len(scripts) > 0 || hasScriptFile || !hasOperand {
		return scripts
	}
	return []string{firstOperand}
}

// sedLongValueOptions maps sed's value-taking long options to their short letters.
var sedLongValueOptions = map[string]string{
	"--expression": "e", "--file": "f", "--line-length": "l",
}

// sedOption classifies one sed word: option "" for an operand, "e" / "f" / "l" for the
// value-taking `-e` (`--expression`), `-f` (`--file`) and `-l` (`--line-length`), and "-" for
// any other option. value is a value glued to the option (`-es/a/b/`, `--file=x`); needsNext
// says the value is the next word instead. In a short bundle (`-ne`) the first value letter
// takes the bundle's rest.
func sedOption(w string) (option, value string, needsNext bool) {
	if !strings.HasPrefix(w, "-") || w == "-" {
		return "", "", false
	}
	if strings.HasPrefix(w, "--") {
		name, rest, hasValue := strings.Cut(w, "=")
		short, takesValue := sedLongValueOptions[name]
		if !takesValue {
			return "-", "", false
		}
		return short, rest, !hasValue
	}
	letters := w[1:]
	at := strings.IndexAny(letters, "efl")
	if at < 0 {
		return "-", "", false
	}
	return letters[at : at+1], letters[at+1:], at == len(letters)-1
}

// sedScriptWriteTargets returns the filenames a sed script writes: the rest of the line after
// a `w` / `W` command or after an `s` command's `w` flag. Addresses, regexes, the `s` and `y`
// operands, labels and the text of `a` / `i` / `c` / `r` / `e` / `#` are skipped, so a `w`
// inside them (`/worktree/p`) is never read as a command.
func sedScriptWriteTargets(script string) []string {
	var targets []string
	runes := []rune(script)
	for i := skipSedAddresses(runes, 0); i < len(runes); i = skipSedAddresses(runes, i) {
		command := runes[i]
		i++
		switch command {
		case 'w', 'W':
			var file string
			file, i = sedRestOfLine(runes, i)
			targets = appendNonEmpty(targets, file)
		case 's':
			i = skipSedDelimited(runes, i, 2)
			var file string
			file, i = sedSubstituteFlags(runes, i)
			targets = appendNonEmpty(targets, file)
		case 'y':
			i = skipSedDelimited(runes, i, 2)
		case 'a', 'i', 'c', 'r', 'R', 'e', '#':
			_, i = sedRestOfLine(runes, i)
		case ':', 'b', 't', 'T':
			for i < len(runes) && runes[i] != ';' && runes[i] != '\n' {
				i++
			}
		}
	}
	return targets
}

// skipSedAddresses returns the index of the next sed command character at or after i,
// stepping over separators (blanks, `;`, `{`, `}`), negation and the addresses before a
// command: line numbers, `$`, `first~step`, `addr,+N`, and `/regex/` or `\cregexc`.
func skipSedAddresses(runes []rune, i int) int {
	for i < len(runes) {
		r := runes[i]
		switch {
		case unicode.IsSpace(r) || unicode.IsDigit(r) || strings.ContainsRune(";{}!,~+$", r):
			i++
		case r == '/':
			i = skipSedRegex(runes, i+1, '/')
		case r == '\\' && i+1 < len(runes):
			i = skipSedRegex(runes, i+2, runes[i+1])
		default:
			return i
		}
	}
	return i
}

// skipSedRegex returns the index just past the delimiter that closes a sed regex or
// replacement starting at i, honouring backslash escapes.
func skipSedRegex(runes []rune, i int, delimiter rune) int {
	for i < len(runes) && runes[i] != delimiter {
		if runes[i] == '\\' {
			i++
		}
		i++
	}
	return min(i+1, len(runes))
}

// skipSedDelimited steps over the delimiter at i and the parts of an `s` or `y` command it
// opens (`/re/repl/` is two parts), returning the index just past the last closing delimiter.
func skipSedDelimited(runes []rune, i, parts int) int {
	if i >= len(runes) {
		return i
	}
	delimiter := runes[i]
	i++
	for range parts {
		i = skipSedRegex(runes, i, delimiter)
	}
	return i
}

// sedSubstituteFlags reads the flags after an `s` command (`g`, `p`, a number, `i`, `m`, `e`,
// `w file`), returning the file a `w` flag names ("" for none) and the index past the flags.
func sedSubstituteFlags(runes []rune, i int) (string, int) {
	for i < len(runes) && (unicode.IsLetter(runes[i]) || unicode.IsDigit(runes[i])) {
		if runes[i] == 'w' {
			return sedRestOfLine(runes, i+1)
		}
		i++
	}
	return "", i
}

// sedRestOfLine returns the text from i to the end of the line, leading and trailing blanks
// trimmed, and the index of the newline that ends it; a backslash-escaped newline continues
// the text (`a\` then the appended line).
func sedRestOfLine(runes []rune, i int) (string, int) {
	start := i
	for i < len(runes) && runes[i] != '\n' {
		if runes[i] == '\\' {
			i++
		}
		i++
	}
	i = min(i, len(runes))
	return strings.TrimSpace(string(runes[start:i])), i
}

// appendNonEmpty appends w to words unless it is empty.
func appendNonEmpty(words []string, w string) []string {
	if w == "" {
		return words
	}
	return append(words, w)
}

// gitTargets judges a git command by its subcommand: a read verb contributes only the file an
// output option names (`git diff --output=file`; outputOptionValues), any other verb's operands (the global options before it included) are write targets. A `config`
// write of a GitCommandConfigName key into the repository's own config additionally names
// `.git/config`, the file it lands in — its operands alone (`filter.x.clean cmd`) never spell
// the control-plane path the write-git-control-plane rule matches, so the approval would not
// show what the line really touches (the git tools' probe re-reads a changed config on its own).
// dropped holds the positions in operands of the words the tokenizer dropped; the config
// reading counts each one as the word the shell still passes there.
func gitTargets(operands []string, dropped []int) []string {
	options, rest := gitGlobalOptions(operands)
	for _, option := range options {
		if strings.HasPrefix(option, "--") && gitReadSubcommands[option] {
			return outputOptionValues("git", operands)
		}
	}
	if len(rest) == 0 || gitReadSubcommands[rest[0]] {
		return outputOptionValues("git", operands)
	}
	targets := make([]string, 0, len(operands))
	for _, w := range operands {
		if w != rest[0] {
			targets = append(targets, w)
		}
	}
	targets = valueOperands(targets)
	if rest[0] == "config" {
		configFrom := len(operands) - len(rest) + 1
		if gitConfigWritesCommandKey(withDroppedWords(rest[1:], droppedFrom(dropped, configFrom))) {
			targets = append(targets, ".git/config")
		}
	}
	return targets
}

// gitGlobalOptionsTakingValue are git's global options that take their value as the next word
// when written without `=`: `-C <dir>`, `-c <k=v>`, `--git-dir <dir>`, `--work-tree <dir>`,
// `--namespace <name>`, `--super-prefix <path>`, `--config-env <name=envvar>` and
// `--attr-source <tree>`.
var gitGlobalOptionsTakingValue = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true,
	"--super-prefix": true, "--config-env": true, "--attr-source": true,
}

// gitGlobalOptions splits a git command's operands at its subcommand: options holds the global
// option words before it, their values left out, and rest the subcommand and every word after
// it. A gitGlobalOptionsTakingValue option takes a value as the next word; every other global
// option, and any option spelled with its `=value`, is one word. The write view (gitTargets),
// the network-verb reading (RunsGitNetworkVerb) and the move reading (RunsGitElsewhere) all
// find git's subcommand through it.
func gitGlobalOptions(operands []string) (options, rest []string) {
	rest = operands
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		options = append(options, rest[0])
		if gitGlobalOptionsTakingValue[rest[0]] && len(rest) > 1 {
			rest = rest[2:]
			continue
		}
		rest = rest[1:]
	}
	return options, rest
}

// droppedWord stands, in a word list withDroppedWords rebuilt, for a word the tokenizer
// dropped: the empty string, which no word it keeps ever is.
const droppedWord = ""

// droppedFrom re-bases dropped-word positions onto the words from index from on, leaving out
// the positions before it.
func droppedFrom(dropped []int, from int) []int {
	var rebased []int
	for _, p := range dropped {
		if p >= from {
			rebased = append(rebased, p-from)
		}
	}
	return rebased
}

// withDroppedWords returns words with a droppedWord back at each position in dropped
// (ascending, relative to words), so a reading that counts words sees every word the shell
// passes. words itself is left as it is.
func withDroppedWords(words []string, dropped []int) []string {
	if len(dropped) == 0 {
		return words
	}
	rebuilt := make([]string, 0, len(words)+len(dropped))
	next := 0
	for i := 0; i <= len(words); i++ {
		for next < len(dropped) && dropped[next] == i {
			rebuilt = append(rebuilt, droppedWord)
			next++
		}
		if i < len(words) {
			rebuilt = append(rebuilt, words[i])
		}
	}
	return rebuilt
}

// gitConfigWritesCommandKey reports whether the operands of a `git config` invocation write a
// command-valued key (GitCommandConfigName, matched on the lowered key — git canonicalises the
// name's case) into the repository's own config. It reads the invocation as git does: options
// first, then the key and the words after it. An option directs the write at another file
// (gitConfigOtherFileOptions) or makes the line a read (gitConfigReadForms); one that takes a
// value as the next word (gitConfigOptionsTakingValue) has that word skipped. The first word
// that is no option may name a subcommand: `get` or `list` reads, `set` writes and `unset`
// removes; anywhere else those words are a key or a value (`git config credential.helper get`
// sets the helper to `get`). After the key every word, dash-led or not, is a value: git stops
// reading options there. A key with no value word is read, not written, unless a removal form
// (gitConfigRemovalForms) or an add form (gitConfigAddForms) is present. A word the tokenizer
// dropped (droppedWord) is a value word whose content the view cannot see, so it writes; before
// the key it is passed over, as the view always has.
//
// A core.fsmonitor whose value word is a git boolean is no such write: `true` turns on git's
// builtin daemon and `false` turns the hook off, so neither names a program in the workspace.
// Likewise a protocol.allow or protocol.ext.allow set to `never` hardens the transport rather
// than opening it, a submodule.<n>.update set to a mode that does not start with `!` runs no
// command, and a sendemail.smtpServer that is not an absolute path names a host, not a program
// ([gitconfigkeys.ValueIsBenign]). A removal form carries a value-pattern, not a value, so those
// later exemptions never clear it: removing any such key stays a write.
func gitConfigWritesCommandKey(operands []string) bool {
	removal, adding := false, false
	subcommandOpen := true // the first word that is no option may still name a subcommand
	keyAt := -1
	for i := 0; i < len(operands) && keyAt < 0; i++ {
		w := operands[i]
		switch {
		case w == droppedWord: // passed over: only after the key does it count
		case strings.HasPrefix(w, "-"):
			option, _, glued := strings.Cut(w, "=")
			if gitConfigOtherFileOptions[option] || gitConfigReadForms[option] {
				return false
			}
			removal = removal || gitConfigRemovalForms[option]
			adding = adding || gitConfigAddForms[option]
			if !glued && gitConfigOptionsTakingValue[option] {
				i++
			}
		case subcommandOpen && gitConfigReadSubcommands[w]:
			return false
		case subcommandOpen && (w == "set" || gitConfigRemovalForms[w]):
			removal = removal || gitConfigRemovalForms[w]
			subcommandOpen = false
		default:
			keyAt = i
		}
	}
	if keyAt < 0 {
		return false
	}
	name := strings.ToLower(operands[keyAt])
	if !GitCommandConfigName.MatchString(name) {
		return false
	}
	if keyAt+1 == len(operands) {
		return removal || adding
	}
	value := operands[keyAt+1]
	return value == droppedWord || !gitconfigkeys.ValueIsBenign(name, value, removal)
}

// gitConfigReadSubcommands are the `git config` subcommands that only read: `get` prints a
// key's value and `list` every key's.
var gitConfigReadSubcommands = map[string]bool{"get": true, "list": true}

// gitConfigOptionsTakingValue are the `git config` options whose value, when not glued on with
// `=`, is the next word; locating the key skips that word.
var gitConfigOptionsTakingValue = map[string]bool{
	"-t": true, "--type": true, "--default": true, "--comment": true, "--value": true, "--blob": true,
}

// gitConfigAddForms are the `git config` options that write a key even when no value word
// follows it: git refuses such a line, and the view judges it as the write it asks for.
var gitConfigAddForms = map[string]bool{"--add": true, "--replace-all": true}

// gitConfigRemovalForms are the `git config` words that remove a key rather than set it: the
// --unset options and the `unset` subcommand. A word after the key is then a value-pattern.
var gitConfigRemovalForms = map[string]bool{
	"--unset": true, "--unset-all": true, "unset": true,
}

// ddTargets keeps only what dd writes: the values of its `of=` operands.
func ddTargets(operands []string) []string {
	var targets []string
	for _, w := range operands {
		if v, ok := strings.CutPrefix(w, "of="); ok {
			targets = append(targets, v)
		}
	}
	return targets
}

// hasInPlaceFlag reports whether a sed / perl option list edits its files in place: `-i`,
// `-i.bak`, a short bundle carrying `i` (`-pi`, `-ni`) or `--in-place`.
func hasInPlaceFlag(operands []string) bool {
	for _, w := range operands {
		switch {
		case w == "--":
			return false
		case strings.HasPrefix(w, "--in-place"):
			return true
		case strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--"):
			if strings.Contains(strings.TrimLeft(w, "-"), "i") {
				return true
			}
		}
	}
	return false
}

func hasAny(words []string, set map[string]bool) bool {
	for _, w := range words {
		if set[w] {
			return true
		}
	}
	return false
}

// stripWrappers drops a simple command's leading `NAME=value` assignments and wrapper
// leaders (with their options and those options' values), so the wrapped leader comes first;
// it returns nothing for a command that is only assignments. Under strictStrip a wrapper long
// option it cannot resolve stops the strip there, and that option comes first instead.
func stripWrappers(words []string, mode wrapperStripMode) []string {
	words, _ = stripWrappersReporting(words, mode)
	return words
}

// stripWrappersReporting is stripWrappers that also returns, in line order, the files the
// stripped wrappers' output options name (wrapperOutputOptions) — writes of the wrapper's own,
// which the write-target views report beside the wrapped leader's.
func stripWrappersReporting(words []string, mode wrapperStripMode) (stripped, written []string) {
	words = stripAssignments(words)
	for len(words) > 0 && wrapperLeaders[path.Base(words[0])] {
		var outputs []string
		words, outputs = stripBareOptions(words[1:], path.Base(words[0]), mode)
		words = stripAssignments(words)
		written = append(written, outputs...)
	}
	return words, written
}

// shellInterpreters are the leaders whose heredoc body, when it is the script they read on
// stdin, is shell the view reads for write targets (readsStdinScript).
var shellInterpreters = map[string]bool{
	"sh": true, "bash": true, "dash": true, "zsh": true, "ksh": true,
}

// interpreterLongOptionsTakingValue are the long options of the shell interpreters whose
// value is the next word, never a script-file operand.
var interpreterLongOptionsTakingValue = map[string]bool{
	"--rcfile": true, "--init-file": true, "--emulate": true,
}

// readsStdinScript reports whether a simple command, after wrapper and assignment stripping,
// is a shell interpreter (shellInterpreters) that reads its script from stdin: its operands
// are options only, or `-s` (whose following words are the script's arguments). A `-c`
// string or a script-file operand is the script instead, and the stdin a heredoc feeds is
// then the script's input, payload like any other. An `-o` / `+o` / `-O` / `+O` option and
// interpreterLongOptionsTakingValue consume the next word as their value.
func readsStdinScript(words []string) bool {
	words = stripWrappers(words, lenientStrip)
	if len(words) == 0 || !shellInterpreters[path.Base(words[0])] {
		return false
	}
	operands := words[1:]
	for i := 0; i < len(operands); i++ {
		w := operands[i]
		switch {
		case w == "--" || w == "-":
			return i == len(operands)-1
		case strings.HasPrefix(w, "--"):
			if interpreterLongOptionsTakingValue[w] {
				i++
			}
		case len(w) > 1 && (w[0] == '-' || w[0] == '+'):
			flags := w[1:]
			if w[0] == '-' && strings.ContainsRune(flags, 'c') {
				return false
			}
			if w[0] == '-' && strings.ContainsRune(flags, 's') {
				return true
			}
			if last := flags[len(flags)-1]; last == 'o' || last == 'O' {
				i++
			}
		default:
			return false
		}
	}
	return true
}

// stripAssignments drops the leading `NAME=value` words of a simple command — environment
// for the leader, not operands of it.
func stripAssignments(words []string) []string {
	for len(words) > 0 && isAssignment(words[0]) {
		words = words[1:]
	}
	return words
}

// assignmentValues returns the `value` half of every `NAME=value` word in words.
func assignmentValues(words []string) []string {
	var values []string
	for _, w := range words {
		if isAssignment(w) {
			_, v, _ := strings.Cut(w, "=")
			values = append(values, v)
		}
	}
	return values
}

func isAssignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if !(r == '_' || unicode.IsLetter(r) || (i > 0 && unicode.IsDigit(r))) {
			return false
		}
	}
	return true
}

// stripBareOptions drops the leading option words (`-u`, `--login`) of wrapper's operands, and
// with each one the next word when it is that option's value: a short option's per
// takesNextWordValue, a long one's per resolveLongOption. A `--opt=value` or an attached `-uroot`
// is one word either way. A bare `--` ends the options as getopt ends them: it is dropped and the
// word after it is the leader. A long option resolveLongOption cannot resolve is dropped bare
// under lenientStrip; under strictStrip the strip stops there and the option is the first word
// returned. It also returns written: the value of every wrapper output option it strips
// (wrapperOutputValue), in order.
func stripBareOptions(
	words []string,
	wrapper string,
	mode wrapperStripMode,
) (rest, written []string) {
	for len(words) > 0 && strings.HasPrefix(words[0], "-") && words[0] != "-" {
		option := words[0]
		if option == "--" {
			return words[1:], written
		}
		takesNextWord := takesNextWordValue(
			option, wrapperValueLetters[wrapper], wrapperOptionalValueLetters[wrapper],
		)
		if long, isLong := strings.CutPrefix(option, "--"); isLong {
			argument, isResolved := resolveLongOption(long, wrapperLongOptions[wrapper])
			if !isResolved && mode == strictStrip {
				return words, written
			}
			takesNextWord = argument == requiredArgument
		}
		value, isOutput := wrapperOutputValue(option, wrapper)
		words = words[1:]
		if len(words) > 0 && takesNextWord {
			if isOutput {
				value = words[0]
			}
			words = words[1:]
		}
		if isOutput && value != "" {
			written = append(written, value)
		}
	}
	return words, written
}

// wrapperOutputValue reports whether option is wrapper's output option (wrapperOutputOptions) —
// the short letter as the cluster's first value letter (`-o`, `-vo`, `-oFILE`), or the long name
// exactly or by unique prefix (`--output`, `--out=FILE`) — and returns the value the option word
// itself carries: the cluster's rest after the letter, or the `=` half. The value is empty when
// it is the next word instead.
func wrapperOutputValue(option, wrapper string) (value string, isOutput bool) {
	output, hasOutput := wrapperOutputOptions[wrapper]
	if !hasOutput {
		return "", false
	}
	if long, isLong := strings.CutPrefix(option, "--"); isLong {
		name, isResolved := longOptionName(long, wrapperLongOptions[wrapper])
		if !isResolved || name != output.long {
			return "", false
		}
		_, value, _ = strings.Cut(long, "=")
		return value, true
	}
	flags := option[1:]
	letter := strings.IndexAny(flags, wrapperValueLetters[wrapper])
	if letter < 0 || flags[letter] != output.short {
		return "", false
	}
	return flags[letter+1:], true
}

// takesNextWordValue reports whether a short option cluster's value is the next word: its first
// letter that is one of valueLetters or optionalLetters is a valueLetters letter, and is the
// cluster's last letter (`-u`, `-Eu`). A value letter earlier in the cluster takes the rest of
// the cluster as its value (`-uroot`); an optionalLetters letter takes only the rest of the
// cluster, never the next word (`-h`, `-hu`); a long option takes none here — its value is
// resolveLongOption's to find.
func takesNextWordValue(option, valueLetters, optionalLetters string) bool {
	if strings.HasPrefix(option, "--") {
		return false
	}
	flags := option[1:]
	letter := strings.IndexAny(flags, valueLetters+optionalLetters)
	if letter < 0 || strings.IndexByte(optionalLetters, flags[letter]) >= 0 {
		return false
	}
	return letter == len(flags)-1
}

// resolveLongOption resolves a long option word, spelled without its `--`, against a wrapper's
// options as getopt_long does: an exact name first, else the one name it is a prefix of. A word
// carrying its value after `=` takes nothing more, so it resolves as noArgument whatever it names.
// It reports false for a name that matches nothing, or is a prefix of more than one name.
func resolveLongOption(spelled string, options map[string]longOptionArgument) (longOptionArgument, bool) {
	if strings.Contains(spelled, "=") {
		return noArgument, true
	}
	name, isResolved := longOptionName(spelled, options)
	return options[name], isResolved
}

// longOptionName resolves a long option word, spelled without its `--` and cut at any `=`, to the
// name it stands for among options as getopt_long does: an exact name first, else the one name it
// is a prefix of. Unlike resolveLongOption it reads a word carrying an `=value` too. It reports
// false for a name that matches nothing, or is a prefix of more than one name.
func longOptionName(spelled string, options map[string]longOptionArgument) (string, bool) {
	name, _, _ := strings.Cut(spelled, "=")
	if _, isExact := options[name]; isExact {
		return name, true
	}
	var matched []string
	for candidate := range options {
		if strings.HasPrefix(candidate, name) {
			matched = append(matched, candidate)
		}
	}
	if len(matched) != 1 {
		return "", false
	}
	return matched[0], true
}

// valueOperands returns the operands that can name a path: every word that is not a bare
// option, with an option's `=value` reduced to the value.
func valueOperands(operands []string) []string {
	targets := make([]string, 0, len(operands))
	for _, w := range operands {
		if strings.HasPrefix(w, "-") && w != "-" {
			if _, v, ok := strings.Cut(w, "="); ok && v != "" {
				targets = append(targets, v)
			}
			continue
		}
		targets = append(targets, w)
	}
	return targets
}
