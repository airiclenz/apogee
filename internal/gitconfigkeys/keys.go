package gitconfigkeys

import (
	"slices"
	"strings"
)

// MergeDriverSource names a merge driver key, merge.<x>.driver. It is a member of [Source] that
// internal/gitexec answers differently from the rest: a merge driver runs only on a content
// merge, so the runner empties it on every call and refuses only a merge-capable argv instead of
// the whole repository. Which of the names it matches a `-c` override can empty is the runner's
// rule and stays there.
const MergeDriverSource = `merge\..*\.driver`

// Source is the one source string behind every "config name whose VALUE is a program git
// executes" pattern: an sshCommand, an editor, a pager, an askpass, a filter or merge or diff
// driver, a credential helper, a gpg.program, an ssh signing-key command, the upload-pack
// pack-objects hook (uploadpack.packobjectshook), the auto-gc recent-objects hook
// (gc.recentobjectshook, run by the gc a `git commit` may start), a config-defined hook
// (hook.<name>.command, git 2.54 and later: git runs it for the events hook.<name>.event names,
// beside the hooks directory's hook, so the hardening `-c core.hooksPath=` does not reach it), a
// proxy command, a remote helper (remote.<name>.vcs). internal/gitexec anchors it as its CommandConfigName — the
// repo-local probe that refuses a repository's git calls — and its tests hand that string to
// git's --get-regexp verbatim, so it must stay POSIX-ERE compatible: plain ( ) groups, no (?:
// and no (?i). A name it matches is spelled lowercase, so a caller lowers what it matches first.
const Source = `core\.(sshcommand|editor|pager|askpass|gitproxy|alternaterefscommand)|sequence\.editor|diff\.external|diff\..*\.(command|textconv)|` + MergeDriverSource + `|mergetool\..*\.cmd|difftool\..*\.cmd|filter\..*\.(clean|smudge|process)|credential\.helper|credential\..*\.helper|gpg\.program|gpg\..*\.program|gpg\.ssh\.defaultkeycommand|uploadpack\.packobjectshook|gc\.recentobjectshook|hook\..*\.command|remote\..*\.(proxy|vcs)|pager\..*`

// WriteViewSuffix is what the shell write view (internal/security's GitCommandConfigName) adds
// to [Source]: the keys git runs, or reads more config through, without being asked — the hooks
// directory (core.hookspath), the fsmonitor hook (core.fsmonitor), the interactive diff filter
// (interactive.difffilter) and the include paths (include.path, includeif.<cond>.path). The
// probe leaves them out on purpose — gitexec's hardening options neutralise the first two on
// every call and its --includes listing already reads what an include names, so refusing them
// there would cost a repository its git tools for a key that reaches no program of apogee's —
// but a `git config` line that SETS one is a write into the repository's control plane all the
// same, run by the operator's next ordinary git. alias.* stays out: git runs an alias only when
// it is typed.
//
// It also names the remote, url, protocol and submodule keys that reach a program on a
// transport or a submodule run: remote.<n>.uploadpack and remote.<n>.receivepack (the program
// run on the far side of a local or ssh transport), protocol.allow and protocol.ext.allow (which
// open the ext:: transport, whose URL is a command line), a url.<base>.insteadof or
// url.<base>.pushinsteadof whose base is an ext:: URL (the only rewrite that names a program —
// a URL-form helper name cannot carry a slash), and submodule.<n>.update (a `!` value is a
// command). They stay out of [Source] because the git hosts neutralise each per verb —
// `-c protocol.ext.allow=never`, `--upload-pack=git-upload-pack`, `--receive-pack=git-receive-pack`,
// `-c submodule.recurse=false` with `--recurse-submodules=no` — but the operator's next ordinary
// git honours them. Other protocol.<x>.allow names and non-ext:: rewrites never match.
//
// Last, it names the porcelain program keys: the browser, man viewer and gui tool commands
// (browser.<tool>.cmd and .path, man.<tool>.cmd and .path, guitool.<name>.cmd), the mergetool
// and difftool paths (mergetool.<tool>.path, difftool.<tool>.path — their .cmd keys are already
// [Source]'s), the send-email programs (every sendemail.*cmd key and sendemail.smtpserver, an
// absolute-path value of which git runs as a sendmail; each also in its identity form
// sendemail.<identity>.<key>), the instaweb web server (instaweb.httpd) and the module directory
// an Apache instaweb loads its modules from (instaweb.modulepath), the imap tunnel (imap.tunnel)
// and the trailer commands (trailer.<key>.cmd and .command). git runs each only from the
// porcelain verb that names it — none of apogee's own git calls is one — so the probe leaves
// them out, but a `git config` line that sets one plants a program for the operator's next
// `git mergetool`, `git send-email`, `git instaweb` or `git commit --trailer` all the same. The
// values that name no program after all are [ValueIsBenign]'s.
//
// It is [WriteViewKeys]' patterns joined with `|`, in their order.
var WriteViewSuffix = joinPatterns(WriteViewKeys)

// WriteViewSource is [Source] widened by [WriteViewSuffix]: every key a `git config` line can
// set to reach a program.
var WriteViewSource = Source + `|` + WriteViewSuffix

// The [WriteViewSuffix] patterns a [Neutraliser] names, each spelled once.
const (
	hooksPathKey       = `core\.hookspath`
	fsmonitorKey       = `core\.fsmonitor`
	remotePackKey      = `remote\..*\.(uploadpack|receivepack)`
	extURLKey          = `url\.ext::.*\.(insteadof|pushinsteadof)`
	protocolAllowKey   = `protocol\.allow`
	extAllowKey        = `protocol\.ext\.allow`
	submoduleUpdateKey = `submodule\..*\.update`
)

// porcelainOnly is why no git host neutralises a porcelain program key.
const porcelainOnly = "a porcelain program key: git runs it only from the porcelain verb that names it, " +
	"and none of apogee's own git calls is one"

// WriteViewKey is one top-level alternative of [WriteViewSuffix].
type WriteViewKey struct {
	// Pattern is the alternative, POSIX-ERE compatible like [Source].
	Pattern string
	// Unneutralised says why no git host of apogee's carries a neutraliser for the key. It is
	// empty exactly when a [Neutraliser] names Pattern.
	Unneutralised string
}

// WriteViewKeys are [WriteViewSuffix]'s alternatives in order, each either neutralised by a
// [Neutralisers] row or carrying the reason it needs none. The package's tests fail on a key
// with neither, or with both.
var WriteViewKeys = []WriteViewKey{
	{Pattern: hooksPathKey},
	{Pattern: fsmonitorKey},
	{Pattern: `interactive\.difffilter`, Unneutralised: "git runs it only in an interactive add, " +
		"checkout or reset -p, and none of apogee's own git calls is interactive"},
	{Pattern: `include\.path`, Unneutralised: "it names more config, not a program: gitexec's --includes " +
		"listing reads what an include names, so the probe judges the included keys"},
	{Pattern: `includeif\..*\.path`, Unneutralised: "it names more config, not a program: gitexec's --includes " +
		"listing reads what a conditional include names, so the probe judges the included keys"},
	{Pattern: remotePackKey},
	{Pattern: extURLKey},
	{Pattern: protocolAllowKey},
	{Pattern: extAllowKey},
	{Pattern: submoduleUpdateKey},
	{Pattern: `(browser|man)\..*\.(cmd|path)`, Unneutralised: porcelainOnly},
	{Pattern: `guitool\..*\.cmd`, Unneutralised: porcelainOnly},
	{Pattern: `(difftool|mergetool)\..*\.path`, Unneutralised: porcelainOnly},
	{Pattern: `sendemail\.(.*\.)?(smtpserver|[a-z]*cmd)`, Unneutralised: porcelainOnly},
	{Pattern: `instaweb\.httpd`, Unneutralised: porcelainOnly},
	{Pattern: `instaweb\.modulepath`, Unneutralised: porcelainOnly},
	{Pattern: `imap\.tunnel`, Unneutralised: porcelainOnly},
	{Pattern: `trailer\..*\.(cmd|command)`, Unneutralised: porcelainOnly},
}

// joinPatterns joins keys' patterns with `|`, in order.
func joinPatterns(keys []WriteViewKey) string {
	patterns := make([]string, 0, len(keys))
	for _, key := range keys {
		patterns = append(patterns, key.Pattern)
	}
	return strings.Join(patterns, `|`)
}

// Carrier names the part of a git host's argv a [Neutraliser] rides on.
type Carrier int

const (
	// EveryCall is internal/gitexec's global options, ahead of the subcommand of every git call
	// through it.
	EveryCall Carrier = iota + 1
	// NetworkCall is the -c set of every cmd/apogee git call that reaches a remote: the footer's
	// background fetch and every git action.
	NetworkCall
	// ActionCall is the -c set every cmd/apogee git action carries ahead of its verb.
	ActionCall
	// FetchVerb is the flags of every cmd/apogee fetch, after the subcommand.
	FetchVerb
	// PushVerb is the flags of every cmd/apogee push, after the subcommand.
	PushVerb
)

// Neutraliser is the argv that keeps a git host's own call from reaching the program a
// [WriteViewSuffix] key names, whatever the repository set it to.
type Neutraliser struct {
	// Keys are the [WriteViewKeys] patterns the argv neutralises.
	Keys []string
	// Args is the argv itself: a `-c key=value` pair or a verb flag.
	Args []string
	// On is where Args rides.
	On Carrier
}

// Neutralisers is the one table every git host builds its per-call neutralisers from. It is a
// slice, not a map, because a carrier's argv is its rows' Args in this order. Settings that
// neutralise no program key — gc.auto=0, maintenance.auto=false, fetch.writeFetchHead=false,
// protocol.git.allow=never — stay with the hosts that set them.
var Neutralisers = []Neutraliser{
	{Keys: []string{hooksPathKey}, Args: []string{"-c", "core.hooksPath="}, On: EveryCall},
	{Keys: []string{fsmonitorKey}, Args: []string{"-c", "core.fsmonitor=false"}, On: EveryCall},
	// A protocol.<name>.allow outranks protocol.allow, and every ext:: rewrite lands on the ext
	// transport, so one pair closes all three keys.
	{Keys: []string{extAllowKey, protocolAllowKey, extURLKey}, Args: []string{"-c", "protocol.ext.allow=never"}, On: NetworkCall},
	{Keys: []string{submoduleUpdateKey}, Args: []string{"-c", "submodule.recurse=false"}, On: ActionCall},
	{Keys: []string{submoduleUpdateKey}, Args: []string{"--recurse-submodules=no"}, On: FetchVerb},
	{Keys: []string{remotePackKey}, Args: []string{"--upload-pack=git-upload-pack"}, On: FetchVerb},
	{Keys: []string{submoduleUpdateKey}, Args: []string{"--recurse-submodules=no"}, On: PushVerb},
	{Keys: []string{remotePackKey}, Args: []string{"--receive-pack=git-receive-pack"}, On: PushVerb},
}

// NeutraliserArgs returns the Args of every [Neutralisers] row that rides on, in table order, as
// a new slice the caller may append to.
func NeutraliserArgs(on Carrier) []string {
	var args []string
	for _, row := range Neutralisers {
		if row.On == on {
			args = append(args, row.Args...)
		}
	}
	return args
}

// Anchored wraps a source string so the compiled pattern matches a whole config name, never a
// part of one.
func Anchored(source string) string {
	return `^(` + source + `)$`
}

// ValueIsBenign reports whether setting the [WriteViewSuffix] key name to value names no
// program: a git-boolean core.fsmonitor (`true` turns on git's builtin daemon and `false` turns
// the hook off), a protocol.allow or protocol.ext.allow of `never` (which hardens the transport
// rather than opening it), a submodule.<n>.update mode without a leading `!`, or a
// sendemail.smtpserver (identity form included) that is not an absolute path — git send-email
// runs an absolute-path value as a sendmail and reads any other as a host name. Under a removal
// form value is a value-pattern, so only the core.fsmonitor exemption — which predates the
// removal rule — still reads it. name is spelled lowercase.
func ValueIsBenign(name, value string, removal bool) bool {
	if name == "core.fsmonitor" {
		return gitBooleans[strings.ToLower(value)]
	}
	if removal {
		return false
	}
	if name == "protocol.allow" || name == "protocol.ext.allow" {
		return strings.ToLower(value) == "never"
	}
	if strings.HasPrefix(name, "submodule.") && strings.HasSuffix(name, ".update") {
		return !strings.HasPrefix(strings.TrimSpace(value), "!")
	}
	if strings.HasPrefix(name, "sendemail.") && strings.HasSuffix(name, ".smtpserver") {
		return !isAbsolutePath(strings.TrimSpace(value))
	}
	return false
}

// isAbsolutePath reports whether value is an absolute path on either host git send-email runs
// on: a POSIX `/…`, a Windows rooted `\…` (a UNC `\\host\share` among them) or a drive-letter
// `C:\…` / `C:/…`. It reads the spelling, not the running OS, because a repository's config
// travels between hosts; a host name never starts with any of them.
func isAbsolutePath(value string) bool {
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\`) {
		return true
	}
	if len(value) < 3 || value[1] != ':' || (value[2] != '/' && value[2] != '\\') {
		return false
	}
	drive := value[0]
	return ('a' <= drive && drive <= 'z') || ('A' <= drive && drive <= 'Z')
}

// gitBooleans are the value spellings git reads as a boolean (git-config(1), "boolean"), lowered:
// git compares them case-insensitively.
var gitBooleans = map[string]bool{
	"true": true, "false": true, "yes": true, "no": true, "on": true, "off": true, "1": true, "0": true,
}

// Exempt names the keys of the program-key family that name no program after all, each with
// the reason. The family is every key `git help --config` lists whose last segment ends in a
// program-ish word (a command, path, helper, update, allow, …) — the selection lives in this
// package's tests, which fail on a family key that is in none of [Source], [WriteViewSuffix]
// and Exempt. A key is spelled as git lists it, lowered, with git's own <placeholder> standing
// for any one name. A key that reaches a program only for one spelling of its placeholder
// (url.<base>.insteadof, with an ext:: base) is exempt here for every other spelling; the
// guard's own pattern names that one.
var Exempt = map[string]string{
	"advice.ignoredhook":              "a boolean: whether git warns about a hook that is not executable",
	"advice.pushrefneedsupdate":       "a boolean advice switch",
	"advice.updatesparsepath":         "a boolean advice switch",
	"advice.waitingforeditor":         "a boolean advice switch; the editor itself is core.editor",
	"alias.*.command":                 "an alias in its subsection form (git 2.54 and later): git runs an alias only when it is typed, and one cannot shadow a builtin apogee runs",
	"color.pager":                     "a boolean: whether colour reaches the pager; the pager itself is core.pager",
	"clone.rejectshallow":             "a boolean: whether git clone refuses a shallow source",
	"column.clean":                    "a column layout for git clean -i",
	"core.quotepath":                  "a boolean: how git quotes unusual path names",
	"credential.usehttppath":          "a boolean: whether a credential lookup matches on the URL path",
	"diff.<driver>.cachetextconv":     "a boolean: whether textconv output is cached; the program is diff.<driver>.textconv",
	"fsck.gitmodulespath":             "an fsck message severity (error, warn, ignore)",
	"fsck.gitmodulesupdate":           "an fsck message severity (error, warn, ignore)",
	"gitcvs.dbdriver":                 "the Perl DBI driver module git cvsserver stores its database through, not a command",
	"help.htmlpath":                   "where git help -w finds the HTML pages; the browser is web.browser or help.browser",
	"http.proxy":                      "a proxy URL git's HTTP transport connects through, not a command (core.gitproxy is the command form)",
	"http.sslcapath":                  "a directory of CA certificates",
	"protocol.<name>.allow":           "a transport policy; only protocol.ext.allow opens the command-line ext:: transport, and the guard names it",
	"receive.fsck.gitmodulespath":     "an fsck message severity (error, warn, ignore)",
	"receive.fsck.gitmodulesupdate":   "an fsck message severity (error, warn, ignore)",
	"receive.shallowupdate":           "a boolean: whether a push may update .git/shallow",
	"remote.<name>.skipdefaultupdate": "a boolean: whether git remote update skips the remote",
	"rerere.autoupdate":               "a boolean: whether rerere stages what it resolves",
	"sendemail.smtpsslcertpath":       "a CA certificate file or directory for send-email's SMTP connection",
	"uploadpackfilter.allow":          "a boolean: whether upload-pack accepts object filters",
	"uploadpackfilter.<filter>.allow": "a boolean: whether upload-pack accepts one object filter",
	"url.<base>.insteadof":            "a URL rewrite; only an ext:: base names a program, and the guard names that form",
	"url.<base>.pushinsteadof":        "a URL rewrite; only an ext:: base names a program, and the guard names that form",
}

// Supplement names the program keys `git help --config` does not list, or lists only behind a
// wildcard (credential.<url>.*), each with where git reads it. The family test adds them to the
// selected keys, so each must sit in [Source] or [WriteViewSuffix]. Spelled like [Exempt]. A key
// a newer git lists stays here while an older git apogee still runs on does not list it, so the
// test checks it on that git too.
var Supplement = map[string]string{
	"credential.<url>.helper":         "a credential helper for one URL; git lists only credential.<url>.*",
	"filter.<driver>.process":         "a long-running filter process (gitattributes(5)); git lists only .clean and .smudge",
	"sendemail.<identity>.smtpserver": "the identity form of sendemail.smtpserver; git lists only sendemail.<identity>.*",
	"sendemail.<identity>.tocmd":      "the identity form of a send-email command; git lists only sendemail.<identity>.*",
	"sendemail.sendmailcmd":           "the sendmail command git send-email runs (git-send-email(1))",
	"trailer.<key>.cmd":               "the command git interpret-trailers runs for a trailer (git-interpret-trailers(1)); listed by git 2.56, not by 2.47",
	"trailer.<key>.command":           "the deprecated spelling of trailer.<key>.cmd; listed by git 2.56, not by 2.47",
}

// LineEndingKey is one key of the system config scope internal/gitexec carries past
// GIT_CONFIG_NOSYSTEM. The hardening drops the system config whole, which also drops Git for
// Windows' own `core.autocrlf=true`, so a CRLF checkout made by the operator's git reads as
// modified to apogee's. The keys carried back are the line-ending ones alone: each names how git
// converts line endings, a closed set of words, and never a program.
type LineEndingKey struct {
	// Name is the key as git lists it, lowered.
	Name string
	// Values are the key's documented values, lowered: git reads them case-insensitively. A value
	// outside them is never carried.
	Values []string
	// Reason says why carrying the key reaches no program.
	Reason string
}

// lineEndingData is why no [LineEndingKeys] row can reach a program.
const lineEndingData = "a line-ending conversion setting: its value is one word from a closed set, never a command"

// LineEndingKeys are the system-scope keys internal/gitexec carries as `-c key=value` pairs, in
// the order it emits them. It is a table of its own, never a [Neutralisers] row: a neutraliser
// overrides what the repository set, and these pass the effective value through unchanged.
var LineEndingKeys = []LineEndingKey{
	{Name: "core.autocrlf", Values: []string{"true", "false", "yes", "no", "on", "off", "1", "0", "input"}, Reason: lineEndingData},
	{Name: "core.eol", Values: []string{"lf", "crlf", "native"}, Reason: lineEndingData},
	{Name: "core.safecrlf", Values: []string{"true", "false", "yes", "no", "on", "off", "1", "0", "warn"}, Reason: lineEndingData},
}

// LineEndingSource matches exactly the [LineEndingKeys] names, POSIX-ERE compatible like [Source]
// because internal/gitexec hands it to `git config --get-regexp` through [Anchored].
var LineEndingSource = lineEndingSource(LineEndingKeys)

// lineEndingSource joins keys' names with `|`, each dot escaped.
func lineEndingSource(keys []LineEndingKey) string {
	names := make([]string, 0, len(keys))
	for _, key := range keys {
		names = append(names, strings.ReplaceAll(key.Name, ".", `\.`))
	}
	return strings.Join(names, `|`)
}

// LineEndingValueIsDocumented reports whether value is one of the documented values of the
// [LineEndingKeys] key name, compared case-insensitively. A name the table does not hold has none.
func LineEndingValueIsDocumented(name, value string) bool {
	row := slices.IndexFunc(LineEndingKeys, func(key LineEndingKey) bool { return key.Name == name })
	return row >= 0 && slices.ContainsFunc(LineEndingKeys[row].Values, func(documented string) bool {
		return strings.EqualFold(documented, value)
	})
}
