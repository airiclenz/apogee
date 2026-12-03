package gitconfigkeys

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
)

// CredentialHelperPattern is the `git config --get-regexp` pattern that lists every credential
// helper entry git consults: the plain credential.helper and every URL-scoped
// credential.<url>.helper, in the order git reads them across all scopes.
const CredentialHelperPattern = `^credential\..*helper$`

// The environment variables git reads its command-scope config entries from, and the one that
// stops it prompting on the terminal.
const (
	configCountVariable    = "GIT_CONFIG_COUNT"
	configKeyPrefix        = "GIT_CONFIG_KEY_"
	configValuePrefix      = "GIT_CONFIG_VALUE_"
	terminalPromptVariable = "GIT_TERMINAL_PROMPT"
)

// credentialManagerProgram is the program-name prefix of Git Credential Manager in every
// release: git-credential-manager, the older git-credential-manager-core, and either with .exe.
const credentialManagerProgram = "git-credential-manager"

// credentialManagerNames are the helper values git expands to a Git Credential Manager program
// (`git credential-<value>`).
var credentialManagerNames = []string{"manager", "manager-core"}

// CredentialHelper is one credential helper entry as git lists it: the key (credential.helper or
// credential.<url>.helper) and its value, which may be empty — an empty value clears the helper
// list git has built so far for the URLs the key applies to.
type CredentialHelper struct {
	Key   string
	Value string
}

// CredentialHelperListArgs returns the git argv (without the program) that lists the effective
// credential helper entries NUL-terminated, for [ParseCredentialHelpers]. git exits 1 when no
// entry matches; a caller reads that as an empty list.
func CredentialHelperListArgs() []string {
	return []string{"config", "--null", "--get-regexp", CredentialHelperPattern}
}

// ParseCredentialHelpers reads the output of [CredentialHelperListArgs] into entries, in the
// order git listed them. A record without a value (a bare key, which git itself rejects for a
// helper) is passed over.
func ParseCredentialHelpers(output []byte) []CredentialHelper {
	var helpers []CredentialHelper
	for record := range bytes.SplitSeq(output, []byte{0}) {
		key, value, hasValue := bytes.Cut(record, []byte{'\n'})
		if !hasValue || len(key) == 0 {
			continue
		}
		helpers = append(helpers, CredentialHelper{Key: string(key), Value: string(value)})
	}
	return helpers
}

// CredentialManagerOverride returns the "KEY=value" environment entries that make a git child
// skip every Git Credential Manager helper and keep every other helper, given the effective
// credential helper entries (in git's listing order) and the environment the child inherits.
// It returns nil when no entry names Git Credential Manager, so a caller appends nothing.
//
// The entries are git command-scope config (GIT_CONFIG_COUNT, GIT_CONFIG_KEY_n,
// GIT_CONFIG_VALUE_n), which git reads after every config file. git keeps one helper list per
// URL across the plain and URL-scoped keys, and an empty value clears all of it, so the override
// first empties every distinct key listed, then replays every listed entry in its original order
// minus the Git Credential Manager ones — listed empty values included, so a URL-scoped reset the
// operator wrote still drops the helpers before it. The new entries are numbered after the
// operator's own GIT_CONFIG_COUNT entries, which stay as they are, and the count is raised to
// cover both. GIT_TERMINAL_PROMPT=0 closes the list, so git fails at once where a login would
// otherwise prompt; askpass settings are left alone.
//
// An inherited GIT_CONFIG_COUNT git would reject as bogus (not a non-negative decimal) also
// yields nil: every git the child starts already fails on it, and the override must not hide it.
//
// The entries are meant to be APPENDED to the child's environment: os/exec resolves a duplicate
// key last-wins, so the raised count overrides the inherited one.
func CredentialManagerOverride(helpers []CredentialHelper, environ []string) []string {
	if !slices.ContainsFunc(helpers, CredentialHelper.isCredentialManager) {
		return nil
	}
	firstIndex, isCountValid := inheritedConfigCount(environ)
	if !isCountValid {
		return nil
	}
	pairs := overridePairs(helpers)
	env := make([]string, 0, 2*len(pairs)+2)
	for offset, pair := range pairs {
		index := strconv.Itoa(firstIndex + offset)
		env = append(env, configKeyPrefix+index+"="+pair.Key, configValuePrefix+index+"="+pair.Value)
	}
	return append(env,
		configCountVariable+"="+strconv.Itoa(firstIndex+len(pairs)),
		terminalPromptVariable+"=0",
	)
}

// overridePairs is the command-scope entry list: an empty value for each distinct key listed, in
// first-seen order, then every listed entry that is not Git Credential Manager, in order.
func overridePairs(helpers []CredentialHelper) []CredentialHelper {
	pairs := make([]CredentialHelper, 0, 2*len(helpers))
	seen := make(map[string]bool, len(helpers))
	for _, helper := range helpers {
		if seen[helper.Key] {
			continue
		}
		seen[helper.Key] = true
		pairs = append(pairs, CredentialHelper{Key: helper.Key})
	}
	for _, helper := range helpers {
		if !helper.isCredentialManager() {
			pairs = append(pairs, helper)
		}
	}
	return pairs
}

// inheritedConfigCount reads the GIT_CONFIG_COUNT the child inherits (the last entry wins, as
// os/exec resolves it) the way git does: unset or empty is 0, and anything but a non-negative
// decimal is bogus.
func inheritedConfigCount(environ []string) (int, bool) {
	count := ""
	for _, entry := range environ {
		if value, isCount := strings.CutPrefix(entry, configCountVariable+"="); isCount {
			count = value
		}
	}
	if count == "" {
		return 0, true
	}
	parsed, err := strconv.Atoi(count)
	if err != nil || parsed < 0 {
		return 0, false
	}
	return parsed, true
}

// isCredentialManager reports whether the entry's value names Git Credential Manager: its
// program word is `manager` or `manager-core` (which git expands to
// git-credential-manager[-core]), or a path whose base name starts git-credential-manager. The
// comparison ignores case, for the case-insensitive file systems of macOS and Windows. A shell
// helper (a value starting `!`) is never matched: what it runs is the shell's business.
func (h CredentialHelper) isCredentialManager() bool {
	program := strings.ToLower(programWord(h.Value))
	if program == "" || strings.HasPrefix(program, "!") {
		return false
	}
	if slices.Contains(credentialManagerNames, program) {
		return true
	}
	base := program[strings.LastIndexAny(program, `/\`)+1:]
	return strings.HasPrefix(base, credentialManagerProgram)
}

// programWord is the first word of a helper value — the program git runs — with one level of
// surrounding quotes removed, so a quoted path with spaces is read whole.
func programWord(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if quote := value[0]; quote == '"' || quote == '\'' {
		if end := strings.IndexByte(value[1:], quote); end >= 0 {
			return value[1 : end+1]
		}
	}
	return strings.Fields(value)[0]
}
