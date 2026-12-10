package gitconfigkeys_test

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/gitconfigkeys"
)

// The literals below are hand-spelled copies of the strings internal/security held before the
// catalogue moved here (commit 1f9f5369). They are not built from the package's constants on
// purpose: a change to which keys are refused or judged a write must fail here first.
const (
	pinnedSource = `core\.(sshcommand|editor|pager|askpass|gitproxy|alternaterefscommand)|sequence\.editor|diff\.external|diff\..*\.(command|textconv)|merge\..*\.driver|mergetool\..*\.cmd|difftool\..*\.cmd|filter\..*\.(clean|smudge|process)|credential\.helper|credential\..*\.helper|gpg\.program|gpg\..*\.program|gpg\.ssh\.defaultkeycommand|uploadpack\.packobjectshook|gc\.recentobjectshook|hook\..*\.command|remote\..*\.(proxy|vcs)|pager\..*`

	pinnedWriteViewSuffix = `core\.hookspath|core\.fsmonitor|interactive\.difffilter|include\.path|includeif\..*\.path|remote\..*\.(uploadpack|receivepack)|url\.ext::.*\.(insteadof|pushinsteadof)|protocol\.allow|protocol\.ext\.allow|submodule\..*\.update|(browser|man)\..*\.(cmd|path)|guitool\..*\.cmd|(difftool|mergetool)\..*\.path|sendemail\.(.*\.)?(smtpserver|[a-z]*cmd)|instaweb\.httpd|instaweb\.modulepath|imap\.tunnel|trailer\..*\.(cmd|command)`
)

func TestSourceIsUnchanged(t *testing.T) {
	if gitconfigkeys.Source != pinnedSource {
		t.Errorf("Source changed:\n got %s\nwant %s", gitconfigkeys.Source, pinnedSource)
	}
	if gitconfigkeys.WriteViewSuffix != pinnedWriteViewSuffix {
		t.Errorf("WriteViewSuffix changed:\n got %s\nwant %s", gitconfigkeys.WriteViewSuffix, pinnedWriteViewSuffix)
	}
	if got, want := gitconfigkeys.Anchored(gitconfigkeys.Source), `^(`+pinnedSource+`)$`; got != want {
		t.Errorf("anchored probe pattern changed:\n got %s\nwant %s", got, want)
	}
	wantWriteView := `^(` + pinnedSource + `|` + pinnedWriteViewSuffix + `)$`
	if got := gitconfigkeys.Anchored(gitconfigkeys.WriteViewSource); got != wantWriteView {
		t.Errorf("anchored write-view pattern changed:\n got %s\nwant %s", got, wantWriteView)
	}
}

func TestMergeDriverSourceMatchesOnlyDriverKeys(t *testing.T) {
	pattern := regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.MergeDriverSource))
	cases := []struct {
		name string
		want bool
	}{
		{"merge.x.driver", true},
		{"merge.a.b.driver", true},
		{"merge.x.name", false},
		{"merge.x.recursive", false},
		{"merge.driver", false},
		{"xmerge.x.driver", false},
		{"merge.x.driver.extra", false},
	}
	for _, c := range cases {
		if got := pattern.MatchString(c.name); got != c.want {
			t.Errorf("merge-driver pattern on %q = %v, want %v", c.name, got, c.want)
		}
	}
	if !regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.Source)).MatchString("merge.x.driver") {
		t.Error("Source no longer names a merge driver key")
	}
}

func TestValueIsBenign(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		removal bool
		want    bool
	}{
		{"core.fsmonitor", "true", false, true},
		{"core.fsmonitor", "FALSE", false, true},
		{"core.fsmonitor", "0", false, true},
		{"core.fsmonitor", "off", true, true},
		{"core.fsmonitor", "./hook.sh", false, false},
		{"protocol.allow", "never", false, true},
		{"protocol.ext.allow", "Never", false, true},
		{"protocol.ext.allow", "always", false, false},
		{"protocol.allow", "never", true, false},
		{"submodule.lib.update", "rebase", false, true},
		{"submodule.lib.update", "none", false, true},
		{"submodule.lib.update", "!./run.sh", false, false},
		{"submodule.lib.update", "  !./run.sh", false, false},
		{"submodule.lib.update", "rebase", true, false},
		{"sendemail.smtpserver", "smtp.example.com", false, true},
		{"sendemail.smtpserver", "localhost", false, true},
		{"sendemail.smtpserver", "relative/sendmail", false, true},
		{"sendemail.smtpserver", "/usr/sbin/sendmail", false, false},
		{"sendemail.smtpserver", "  /tmp/x.sh", false, false},
		{"sendemail.smtpserver", `C:\bin\x.exe`, false, false},
		{"sendemail.smtpserver", "c:/bin/x.exe", false, false},
		{"sendemail.smtpserver", `\\host\share\x.exe`, false, false},
		{"sendemail.smtpserver", "smtp.example.com", true, false},
		{"sendemail.work.smtpserver", "smtp.example.com", false, true},
		{"sendemail.work.smtpserver", "/tmp/x.sh", false, false},
		{"sendemail.tocmd", "smtp.example.com", false, false},
		{"core.hookspath", "false", false, false},
		{"core.sshcommand", "never", false, false},
	}
	for _, c := range cases {
		if got := gitconfigkeys.ValueIsBenign(c.name, c.value, c.removal); got != c.want {
			t.Errorf("ValueIsBenign(%q, %q, removal=%v) = %v, want %v", c.name, c.value, c.removal, got, c.want)
		}
	}
}

// TestImportsStandardLibraryOnly keeps the package a leaf: internal/security and internal/gitexec
// both import it, so an import of either — or of anything that reaches them — is a cycle.
func TestImportsStandardLibraryOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list package files: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no Go files found in the package directory")
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: import path %s: %v", file, spec.Path.Value, err)
			}
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") {
				t.Errorf("%s imports %q: the package imports the standard library only", file, path)
			}
		}
	}
}

// familyWords are the endings that put a listed key in the program-key family: a key whose last
// segment ends with one of them may name a program, so the tables must classify it. Matching the
// ending, not the whole segment, is what reaches core.sshcommand, gpg.ssh.defaultkeycommand and
// sendemail.tocmd.
var familyWords = []string{
	"program", "command", "cmd", "askpass", "editor", "pager", "proxy", "helper", "driver",
	"textconv", "hook", "hookspath", "fsmonitor", "external", "clean", "smudge", "process", "tunnel",
	"httpd", "uploadpack", "receivepack", "vcs", "update", "insteadof", "pushinsteadof", "difffilter",
	"path", "allow", "smtpserver",
}

// placeholder is git's spelling of a name a key leaves open (`<driver>`, `<vimdiff variant>`).
var placeholder = regexp.MustCompile(`<[^>]*>`)

// placeholderToken stands for every placeholder when a key is matched: the guard's patterns
// match any name there, so one fixed name is enough.
const placeholderToken = "x"

// concrete is key as a config name the guard judges: lowered, each placeholder a fixed name.
func concrete(key string) string {
	return placeholder.ReplaceAllString(strings.ToLower(key), placeholderToken)
}

// selectFamily returns the program-key family out of a `git help --config` listing: every listed
// key, lowered with its placeholders kept, whose last segment ends with one of familyWords or
// which starts with "pager.". A line that is no key — git's closing "'git help config' for more
// information" — is dropped.
func selectFamily(listing string) []string {
	var family []string
	for _, line := range strings.Split(listing, "\n") {
		key := strings.ToLower(strings.TrimSpace(line))
		name := concrete(key)
		if name == "" || strings.ContainsAny(name, " \t'") || !strings.Contains(name, ".") {
			continue
		}
		last := name[strings.LastIndex(name, ".")+1:]
		if strings.HasPrefix(name, "pager.") || slices.ContainsFunc(familyWords, func(word string) bool {
			return strings.HasSuffix(last, word)
		}) {
			family = append(family, key)
		}
	}
	return family
}

// tableMatcher reports whether a concrete config name is one of table's keys, each placeholder
// matching any name.
func tableMatcher(table map[string]string) func(string) bool {
	patterns := make([]*regexp.Regexp, 0, len(table))
	for key := range table {
		parts := placeholder.Split(strings.ToLower(key), -1)
		for i, part := range parts {
			parts[i] = regexp.QuoteMeta(part)
		}
		patterns = append(patterns, regexp.MustCompile(`^`+strings.Join(parts, `.+`)+`$`))
	}
	return func(name string) bool {
		return slices.ContainsFunc(patterns, func(pattern *regexp.Regexp) bool { return pattern.MatchString(name) })
	}
}

// guarded reports whether the guard itself names a concrete config name: the probe's [Source]
// or the write view's [WriteViewSuffix], compiled as the guard compiles them.
var guarded = func() func(string) bool {
	source := regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.Source))
	suffix := regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.WriteViewSuffix))
	return func(name string) bool { return source.MatchString(name) || suffix.MatchString(name) }
}()

// unclassified returns the keys of family that neither the guard nor exempt names.
func unclassified(family []string, exempt map[string]string) []string {
	isExempt := tableMatcher(exempt)
	var missing []string
	for _, key := range family {
		if name := concrete(key); !guarded(name) && !isExempt(name) {
			missing = append(missing, key)
		}
	}
	return missing
}

// unlisted returns the keys of table that match no key of listed, sorted.
func unlisted(table map[string]string, listed []string) []string {
	var gone []string
	for key := range table {
		matches := tableMatcher(map[string]string{key: ""})
		if !slices.ContainsFunc(listed, func(other string) bool { return matches(concrete(other)) }) {
			gone = append(gone, key)
		}
	}
	slices.Sort(gone)
	return gone
}

// readGitConfigListing returns what run — `git help --config` — printed, or why the family test
// cannot run on this machine: no git, or a git without the --config listing.
func readGitConfigListing(run func() ([]byte, error)) (listing, skip string) {
	out, err := run()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "", "git is not installed, so there is no key list to check the tables against"
	case err != nil:
		return "", fmt.Sprintf("this git has no `git help --config` key list: %v", err)
	case len(selectFamily(string(out))) == 0:
		return "", "`git help --config` listed no program keys, so this git has no usable key list"
	}
	return string(out), ""
}

// TestTablesClassifyGitProgramKeyFamily checks the tables against the installed git's own key
// list: every listed key that may name a program, and every [gitconfigkeys.Supplement] key, must
// be one the guard names or one [gitconfigkeys.Exempt] clears. A newer git that lists a new
// program key fails here on purpose, until the key is classified.
func TestTablesClassifyGitProgramKeyFamily(t *testing.T) {
	listing, skip := readGitConfigListing(func() ([]byte, error) {
		return exec.Command("git", "help", "--config").Output()
	})
	if skip != "" {
		t.Skip(skip)
	}
	listed := strings.Split(strings.ToLower(listing), "\n")
	family := selectFamily(listing)
	t.Logf("git help --config: %d program-family keys", len(family))

	for _, key := range unclassified(family, gitconfigkeys.Exempt) {
		t.Errorf("git lists %s, a program-family key in none of Source, WriteViewSuffix and Exempt: "+
			"classify it in Source (apogee's own git can reach it), WriteViewSuffix (only a write of it is judged) "+
			"or Exempt (it names no program, with the reason)", key)
	}
	supplement := make([]string, 0, len(gitconfigkeys.Supplement))
	for key := range gitconfigkeys.Supplement {
		supplement = append(supplement, key)
	}
	slices.Sort(supplement)
	for _, key := range unclassified(supplement, nil) {
		t.Errorf("Supplement names %s, which neither Source nor WriteViewSuffix names: a supplement key is a program key", key)
	}
	for key := range gitconfigkeys.Exempt {
		if guarded(concrete(key)) {
			t.Errorf("Exempt names %s, which the guard names too: drop one of them", key)
		}
	}
	for _, key := range unlisted(gitconfigkeys.Exempt, family) {
		t.Logf("Exempt names %s, which this git no longer lists as a program-family key", key)
	}
	for _, key := range supplement {
		if len(unlisted(map[string]string{key: ""}, listed)) == 0 {
			t.Logf("Supplement names %s, which this git lists too: drop it from Supplement once no git apogee runs on lacks it", key)
		}
	}
}

// familySample is a fixed excerpt of git 2.47's `git help --config` listing, closing line
// included.
const familySample = `add.ignoreErrors
advice.waitingForEditor
alias.*
core.sshCommand
core.hooksPath
credential.<url>.*
diff.<driver>.command
diff.tool
fetch.fsck.<msg-id>
gpg.ssh.defaultKeyCommand
mergetool.<vimdiff variant>.layout
pager.<cmd>
sendemail.toCmd
url.<base>.insteadOf

'git help config' for more information
`

func TestFamilySelector(t *testing.T) {
	t.Run("selects the keys whose last segment ends with a program word", func(t *testing.T) {
		want := []string{
			"advice.waitingforeditor", "core.sshcommand", "core.hookspath", "diff.<driver>.command",
			"gpg.ssh.defaultkeycommand", "pager.<cmd>", "sendemail.tocmd", "url.<base>.insteadof",
		}
		if got := selectFamily(familySample); !slices.Equal(got, want) {
			t.Errorf("selectFamily = %q, want %q", got, want)
		}
	})
	t.Run("reports a selected key no table names", func(t *testing.T) {
		family := selectFamily(familySample + "core.newcommand\n")
		exempt := map[string]string{"advice.waitingforeditor": "", "url.<base>.insteadof": ""}
		if got, want := unclassified(family, exempt), []string{"core.newcommand"}; !slices.Equal(got, want) {
			t.Errorf("unclassified = %q, want %q", got, want)
		}
	})
	t.Run("reports an exempt key git no longer lists", func(t *testing.T) {
		exempt := map[string]string{"advice.waitingforeditor": "", "http.proxy": "", "url.<base>.insteadof": ""}
		if got, want := unlisted(exempt, selectFamily(familySample)), []string{"http.proxy"}; !slices.Equal(got, want) {
			t.Errorf("unlisted = %q, want %q", got, want)
		}
	})
	t.Run("skips without git", func(t *testing.T) {
		_, skip := readGitConfigListing(func() ([]byte, error) {
			return nil, &exec.Error{Name: "git", Err: exec.ErrNotFound}
		})
		if !strings.Contains(skip, "git is not installed") {
			t.Errorf("skip reason = %q, want it to say git is not installed", skip)
		}
	})
	t.Run("skips a git without --config", func(t *testing.T) {
		_, skip := readGitConfigListing(func() ([]byte, error) {
			return []byte("error: unknown option `config'\n"), errors.New("exit status 129")
		})
		if !strings.Contains(skip, "no `git help --config`") {
			t.Errorf("skip reason = %q, want it to name the missing --config listing", skip)
		}
		_, skip = readGitConfigListing(func() ([]byte, error) { return []byte("usage: git help [<command>]\n"), nil })
		if !strings.Contains(skip, "listed no program keys") {
			t.Errorf("skip reason = %q, want it to say the listing held no program keys", skip)
		}
	})
	t.Run("runs with a usable listing", func(t *testing.T) {
		listing, skip := readGitConfigListing(func() ([]byte, error) { return []byte(familySample), nil })
		if skip != "" || listing != familySample {
			t.Errorf("readGitConfigListing = %q, %q; want the listing and no skip", listing, skip)
		}
	})
}

// git256Sample is a fixed excerpt of git 2.56.1's key list: the keys git 2.54 to 2.56 added to
// the program-key family and their hook.* siblings, spelled as git v2.56.1's
// Documentation/config/*.adoc headers spell them, which is what `git help --config` prints.
const git256Sample = `alias.*
alias.*.command
clone.rejectShallow
core.hooksPath
hook.<event>.enabled
hook.<event>.jobs
hook.<friendly-name>.command
hook.<friendly-name>.enabled
hook.<friendly-name>.event
hook.<friendly-name>.parallel
hook.jobs
trailer.<key-alias>.cmd
trailer.<key-alias>.command
trailer.<key-alias>.key
`

// TestTablesClassifyGit256ProgramKeys runs the family check on git 2.56.1's new program keys
// whatever git is installed, so a box with an older git still answers for them.
func TestTablesClassifyGit256ProgramKeys(t *testing.T) {
	family := selectFamily(git256Sample)
	for _, want := range []string{"alias.*.command", "clone.rejectshallow", "hook.<friendly-name>.command"} {
		if !slices.Contains(family, want) {
			t.Errorf("selectFamily(git256Sample) lacks %s, so the check below does not reach it", want)
		}
	}
	for _, key := range unclassified(family, gitconfigkeys.Exempt) {
		t.Errorf("git 2.56.1 lists %s, a program-family key in none of Source, WriteViewSuffix and Exempt", key)
	}
	// A config-defined hook runs on apogee's own commit, push and switch whatever core.hooksPath
	// says, so the probe must refuse it, not only the write view judge it.
	if !regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.Source)).MatchString("hook.lint.command") {
		t.Error("Source does not name hook.<friendly-name>.command, so the probe would let git run a repo-local hook")
	}
}

// TestWriteViewKeysAreNeutralisedOrReasoned fails on a [gitconfigkeys.WriteViewSuffix] key that
// no git host neutralises and no reason clears, on one that has both, and on a neutraliser row
// that names no write-view key.
func TestWriteViewKeysAreNeutralisedOrReasoned(t *testing.T) {
	neutralised := map[string]bool{}
	for _, row := range gitconfigkeys.Neutralisers {
		if len(row.Args) == 0 || row.On == 0 || len(row.Keys) == 0 {
			t.Errorf("neutraliser row %+v lacks its argv, its carrier or its keys", row)
		}
		for _, key := range row.Keys {
			neutralised[key] = true
		}
	}
	patterns := map[string]bool{}
	for _, key := range gitconfigkeys.WriteViewKeys {
		if patterns[key.Pattern] {
			t.Errorf("WriteViewKeys lists %s twice", key.Pattern)
		}
		patterns[key.Pattern] = true
		switch {
		case neutralised[key.Pattern] && key.Unneutralised != "":
			t.Errorf("write-view key %s has a neutraliser and a reason it needs none: drop one", key.Pattern)
		case !neutralised[key.Pattern] && key.Unneutralised == "":
			t.Errorf("write-view key %s has neither a neutraliser nor a reason it needs none: "+
				"add a Neutralisers row or say why none is needed", key.Pattern)
		}
	}
	for key := range neutralised {
		if !patterns[key] {
			t.Errorf("a neutraliser names %s, which is no WriteViewKeys pattern", key)
		}
	}
}

// TestNeutraliserArgsArePinned pins each carrier's argv, in order, as the git hosts emitted it
// before the table: a change to what a host passes git must fail here first.
func TestNeutraliserArgsArePinned(t *testing.T) {
	cases := []struct {
		name string
		on   gitconfigkeys.Carrier
		want string
	}{
		{"every call", gitconfigkeys.EveryCall, "-c core.hooksPath= -c core.fsmonitor=false"},
		{"network call", gitconfigkeys.NetworkCall, "-c protocol.ext.allow=never"},
		{"action call", gitconfigkeys.ActionCall, "-c submodule.recurse=false"},
		{"fetch verb", gitconfigkeys.FetchVerb, "--recurse-submodules=no --upload-pack=git-upload-pack"},
		{"push verb", gitconfigkeys.PushVerb, "--recurse-submodules=no --receive-pack=git-receive-pack"},
	}
	for _, c := range cases {
		if got := strings.Join(gitconfigkeys.NeutraliserArgs(c.on), " "); got != c.want {
			t.Errorf("%s neutralisers = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestNeutraliserArgsIsACopy pins that a caller appending to one carrier's argv cannot write
// into the table.
func TestNeutraliserArgsIsACopy(t *testing.T) {
	args := gitconfigkeys.NeutraliserArgs(gitconfigkeys.EveryCall)
	args[1] = "core.hooksPath=/tmp/hooks"
	if got := gitconfigkeys.NeutraliserArgs(gitconfigkeys.EveryCall)[1]; got != "core.hooksPath=" {
		t.Errorf("writing a returned argv reached the table: now %q", got)
	}
}

// TestLineEndingSourceIsPinned pins the line-ending key list as internal/gitexec hands it to git:
// a key added to what apogee carries past GIT_CONFIG_NOSYSTEM must fail here first.
func TestLineEndingSourceIsPinned(t *testing.T) {
	if want := `core\.autocrlf|core\.eol|core\.safecrlf`; gitconfigkeys.LineEndingSource != want {
		t.Errorf("LineEndingSource = %q, want %q", gitconfigkeys.LineEndingSource, want)
	}
	pattern := regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.LineEndingSource))
	for _, name := range []string{"core.autocrlf", "core.eol", "core.safecrlf"} {
		if !pattern.MatchString(name) {
			t.Errorf("LineEndingSource misses %s", name)
		}
	}
	for _, name := range []string{"core.autocrlfx", "xcore.eol", "core_eol", "credential.helper", "core.sshcommand"} {
		if pattern.MatchString(name) {
			t.Errorf("LineEndingSource matches %s, want only the line-ending keys", name)
		}
	}
}

// TestLineEndingKeysReachNoProgram pins that every carried key is data: none is a key the probe
// refuses or the write view names, none is a neutraliser's, and each says why it is safe.
func TestLineEndingKeysReachNoProgram(t *testing.T) {
	programKey := regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.WriteViewSource))
	for _, key := range gitconfigkeys.LineEndingKeys {
		if programKey.MatchString(key.Name) {
			t.Errorf("%s is a program key; it must never be carried past GIT_CONFIG_NOSYSTEM", key.Name)
		}
		for _, row := range gitconfigkeys.Neutralisers {
			if slices.ContainsFunc(row.Args, func(arg string) bool { return strings.HasPrefix(strings.ToLower(arg), key.Name+"=") }) {
				t.Errorf("%s is a Neutralisers row's key; the line-ending table stays separate", key.Name)
			}
		}
		if key.Reason == "" || len(key.Values) == 0 {
			t.Errorf("%s carries no reason or no documented values", key.Name)
		}
	}
}

// TestLineEndingValueIsDocumented pins the documented value sets: git's booleans and `input` for
// core.autocrlf, lf/crlf/native for core.eol, git's booleans and `warn` for core.safecrlf, each
// case-insensitive; anything else, and any key outside the table, is dropped.
func TestLineEndingValueIsDocumented(t *testing.T) {
	cases := []struct {
		name, value string
		want        bool
	}{
		{"core.autocrlf", "true", true},
		{"core.autocrlf", "TRUE", true},
		{"core.autocrlf", "input", true},
		{"core.autocrlf", "off", true},
		{"core.autocrlf", "0", true},
		{"core.autocrlf", "", false},
		{"core.autocrlf", "2", false},
		{"core.autocrlf", "warn", false},
		{"core.eol", "lf", true},
		{"core.eol", "CRLF", true},
		{"core.eol", "native", true},
		{"core.eol", "true", false},
		{"core.eol", "cr", false},
		{"core.safecrlf", "warn", true},
		{"core.safecrlf", "false", true},
		{"core.safecrlf", "input", false},
		{"credential.helper", "true", false},
	}
	for _, c := range cases {
		if got := gitconfigkeys.LineEndingValueIsDocumented(c.name, c.value); got != c.want {
			t.Errorf("LineEndingValueIsDocumented(%q, %q) = %v, want %v", c.name, c.value, got, c.want)
		}
	}
}
