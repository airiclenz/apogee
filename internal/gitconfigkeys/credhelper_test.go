package gitconfigkeys_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/gitconfigkeys"
)

// helper is shorthand for one listed credential helper entry.
func helper(key, value string) gitconfigkeys.CredentialHelper {
	return gitconfigkeys.CredentialHelper{Key: key, Value: value}
}

const (
	plainKey  = "credential.helper"
	githubKey = "credential.https://github.com.helper"
	ghHelper  = "!gh auth git-credential"
)

func TestCredentialManagerOverride(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		helpers []gitconfigkeys.CredentialHelper
		environ []string
		want    []string
	}{
		{
			name: "no helpers",
			want: nil,
		},
		{
			name:    "only osxkeychain",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "osxkeychain")},
			want:    nil,
		},
		{
			name:    "GCM global plus store",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "manager"), helper(plainKey, "store")},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=store",
				"GIT_CONFIG_COUNT=2", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "URL-scoped GCM only",
			helpers: []gitconfigkeys.CredentialHelper{
				helper(plainKey, "store"),
				helper("credential.https://dev.azure.com.helper", "manager"),
			},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=credential.https://dev.azure.com.helper", "GIT_CONFIG_VALUE_1=",
				"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=store",
				"GIT_CONFIG_COUNT=3", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "gh setup-git keeps gh's helper for github.com",
			helpers: []gitconfigkeys.CredentialHelper{
				helper(plainKey, "manager"),
				helper(githubKey, ""),
				helper(githubKey, ghHelper),
			},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=" + githubKey, "GIT_CONFIG_VALUE_1=",
				"GIT_CONFIG_KEY_2=" + githubKey, "GIT_CONFIG_VALUE_2=",
				"GIT_CONFIG_KEY_3=" + githubKey, "GIT_CONFIG_VALUE_3=" + ghHelper,
				"GIT_CONFIG_COUNT=4", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "reset that only made way for GCM keeps osxkeychain",
			helpers: []gitconfigkeys.CredentialHelper{
				helper(plainKey, "osxkeychain"),
				helper(plainKey, ""),
				helper(plainKey, "manager"),
			},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=osxkeychain",
				"GIT_CONFIG_COUNT=2", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "only the reset that made way for GCM is dropped, the one before cache stays",
			helpers: []gitconfigkeys.CredentialHelper{
				helper(plainKey, "store"),
				helper(plainKey, ""),
				helper(plainKey, "manager"),
				helper(plainKey, ""),
				helper(plainKey, "cache"),
			},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=store",
				"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=",
				"GIT_CONFIG_KEY_3=credential.helper", "GIT_CONFIG_VALUE_3=cache",
				"GIT_CONFIG_COUNT=4", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "trailing reset with no later entry is kept",
			helpers: []gitconfigkeys.CredentialHelper{
				helper(plainKey, "osxkeychain"),
				helper(plainKey, ""),
				helper(plainKey, "manager"),
				helper(plainKey, ""),
			},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=osxkeychain",
				"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=",
				"GIT_CONFIG_COUNT=3", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "reset is kept when another key's helper follows it unreset",
			helpers: []gitconfigkeys.CredentialHelper{
				helper(plainKey, "store"),
				helper(plainKey, ""),
				helper(githubKey, "osxkeychain"),
				helper(plainKey, "manager"),
			},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=" + githubKey, "GIT_CONFIG_VALUE_1=",
				"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=store",
				"GIT_CONFIG_KEY_3=credential.helper", "GIT_CONFIG_VALUE_3=",
				"GIT_CONFIG_KEY_4=" + githubKey, "GIT_CONFIG_VALUE_4=osxkeychain",
				"GIT_CONFIG_COUNT=5", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name: "gh setup-git over osxkeychain and GCM drops the plain reset",
			helpers: []gitconfigkeys.CredentialHelper{
				helper(plainKey, "osxkeychain"),
				helper(plainKey, ""),
				helper(plainKey, "manager"),
				helper(githubKey, ""),
				helper(githubKey, ghHelper),
			},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_KEY_1=" + githubKey, "GIT_CONFIG_VALUE_1=",
				"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=osxkeychain",
				"GIT_CONFIG_KEY_3=" + githubKey, "GIT_CONFIG_VALUE_3=",
				"GIT_CONFIG_KEY_4=" + githubKey, "GIT_CONFIG_VALUE_4=" + ghHelper,
				"GIT_CONFIG_COUNT=5", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name:    "operator's own GIT_CONFIG_COUNT entries are kept and counted",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "manager-core")},
			environ: []string{
				"HOME=/home/someone", "GIT_CONFIG_COUNT=2",
				"GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=x",
				"GIT_CONFIG_KEY_1=user.email", "GIT_CONFIG_VALUE_1=y",
			},
			want: []string{
				"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=",
				"GIT_CONFIG_COUNT=3", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name:    "last inherited GIT_CONFIG_COUNT wins",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "manager")},
			environ: []string{"GIT_CONFIG_COUNT=5", "GIT_CONFIG_COUNT=1"},
			want: []string{
				"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=",
				"GIT_CONFIG_COUNT=2", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name:    "empty inherited GIT_CONFIG_COUNT counts as zero",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "manager")},
			environ: []string{"GIT_CONFIG_COUNT="},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_COUNT=1", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name:    "bogus inherited GIT_CONFIG_COUNT yields nothing",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "manager")},
			environ: []string{"GIT_CONFIG_COUNT=two"},
			want:    nil,
		},
		{
			name:    "negative inherited GIT_CONFIG_COUNT yields nothing",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "manager")},
			environ: []string{"GIT_CONFIG_COUNT=-1"},
			want:    nil,
		},
		{
			name:    "absolute GCM path is matched",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, "/usr/local/share/gcm-core/git-credential-manager")},
			want: []string{
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
				"GIT_CONFIG_COUNT=1", "GIT_TERMINAL_PROMPT=0",
			},
		},
		{
			name:    "shell function helper is not matched",
			helpers: []gitconfigkeys.CredentialHelper{helper(plainKey, `!f() { git-credential-manager "$@"; }; f`)},
			want:    nil,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := gitconfigkeys.CredentialManagerOverride(tt.helpers, tt.environ)

			if !slices.Equal(got, tt.want) {
				t.Errorf("override:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// TestCredentialManagerOverride_MatchesEveryGCMSpelling pins which helper values count as Git
// Credential Manager, each alone under credential.helper.
func TestCredentialManagerOverride_MatchesEveryGCMSpelling(t *testing.T) {
	t.Parallel()
	cases := []struct {
		value     string
		isMatched bool
	}{
		{"manager", true},
		{"manager-core", true},
		{"Manager", true},
		{" manager ", true},
		{"manager --no-ui", true},
		{"/usr/local/bin/git-credential-manager-core", true},
		{`C:\Program Files\Git\mingw64\bin\git-credential-manager.exe`, false},
		{`"C:\Program Files\Git\mingw64\bin\git-credential-manager.exe"`, true},
		{"'/opt/My Tools/git-credential-manager' get", true},
		{"store", false},
		{"cache --timeout 300", false},
		{"osxkeychain", false},
		{"managerial", false},
		{"/usr/bin/manager", false},
		{"!git-credential-manager", false},
		{"", false},
	}
	for _, tt := range cases {
		t.Run(tt.value, func(t *testing.T) {
			t.Parallel()

			got := gitconfigkeys.CredentialManagerOverride(
				[]gitconfigkeys.CredentialHelper{helper(plainKey, tt.value)}, nil,
			)

			if isMatched := got != nil; isMatched != tt.isMatched {
				t.Errorf("value %q matched = %v, want %v", tt.value, isMatched, tt.isMatched)
			}
		})
	}
}

func TestParseCredentialHelpers(t *testing.T) {
	t.Parallel()
	listing := []byte("credential.helper\nmanager\x00" +
		githubKey + "\n\x00" +
		githubKey + "\n" + ghHelper + "\x00" +
		"credential.bare.helper\x00")

	got := gitconfigkeys.ParseCredentialHelpers(listing)

	want := []gitconfigkeys.CredentialHelper{
		helper(plainKey, "manager"), helper(githubKey, ""), helper(githubKey, ghHelper),
	}
	if !slices.Equal(got, want) {
		t.Errorf("parsed:\n got %q\nwant %q", got, want)
	}
}

// isolatedGitEnv is the host environment with every git config and askpass variable removed,
// plus a global config file of the test's own and no system config, so only what the test
// writes reaches git.
func isolatedGitEnv(globalConfig string, extra ...string) []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.HasPrefix(name, "GIT_") || strings.HasSuffix(name, "ASKPASS")
	})
	env = append(env, "GIT_CONFIG_GLOBAL="+globalConfig, "GIT_CONFIG_NOSYSTEM=1")
	return append(env, extra...)
}

// TestCredentialManagerOverride_GitSkipsOnlyGCM runs the installed git's own credential lookup
// over configs naming a Git Credential Manager stand-in, and checks the override makes git run
// every helper but the stand-in, in the order and for the URLs it ran them before — except a
// reset that only made way for the stand-in, whose helpers before it git runs again.
func TestCredentialManagerOverride_GitSkipsOnlyGCM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helper stand-ins are POSIX shell scripts")
	}
	if _, err := exec.LookPath("git"); errors.Is(err, exec.ErrNotFound) {
		t.Skip("git is not installed")
	}
	t.Parallel()

	t.Run("GCM between two helpers and a URL-scoped reset", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		stand := writeLoggingHelper(t, dir, "git-credential-manager", "gcm")
		config := "[credential]\n" +
			"\thelper = \"!echo first >>\\\"$HELPER_LOG\\\"; true\"\n" +
			"\thelper = " + stand + "\n" +
			"[credential \"https://example.com\"]\n" +
			"\thelper =\n" +
			"\thelper = \"!echo scoped >>\\\"$HELPER_LOG\\\"; true\"\n"

		assertHelpersRunWithOverride(t, dir, config, []helperRuns{
			{"other.org", "first\ngcm\n", "first\n"},
			{"example.com", "scoped\n", "scoped\n"},
		})
	})

	t.Run("reset that only made way for GCM keeps the helper before it", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		stand := writeLoggingHelper(t, dir, "git-credential-manager", "gcm")
		keychain := writeLoggingHelper(t, dir, "git-credential-osxkeychain", "osxkeychain")
		config := "[credential]\n" +
			"\thelper = " + keychain + "\n" +
			"\thelper =\n" +
			"\thelper = " + stand + "\n"

		assertHelpersRunWithOverride(t, dir, config, []helperRuns{
			{"github.com", "gcm\n", "osxkeychain\n"},
		})
	})
}

// helperRuns is one host's expected helper log: without the override and with it.
type helperRuns struct {
	host       string
	withGCM    string
	withoutGCM string
}

// writeLoggingHelper writes an executable helper stand-in named name into dir that appends
// logName to $HELPER_LOG and answers nothing, and returns its path.
func writeLoggingHelper(t *testing.T, dir, name, logName string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\necho " + logName + " >>\"$HELPER_LOG\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write helper stand-in %s: %v", name, err)
	}
	return path
}

// assertHelpersRunWithOverride writes config as the global git config under dir, builds the
// override from git's own listing of it, and checks each host's helper log without the override
// and with it.
func assertHelpersRunWithOverride(t *testing.T, dir, config string, runs []helperRuns) {
	t.Helper()
	log := filepath.Join(dir, "helpers.log")
	global := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(global, []byte(config), 0o600); err != nil {
		t.Fatalf("write git config: %v", err)
	}
	baseEnv := isolatedGitEnv(global, "HELPER_LOG="+log, "GIT_CEILING_DIRECTORIES="+dir)
	listing := runGit(t, dir, baseEnv, gitconfigkeys.CredentialHelperListArgs()...)
	override := gitconfigkeys.CredentialManagerOverride(gitconfigkeys.ParseCredentialHelpers(listing), baseEnv)

	for _, tt := range runs {
		promptOff := append(slices.Clone(baseEnv), "GIT_TERMINAL_PROMPT=0")
		if got := helpersRun(t, dir, log, promptOff, tt.host); got != tt.withGCM {
			t.Errorf("%s without the override ran %q, want %q", tt.host, got, tt.withGCM)
		}
		withOverride := append(slices.Clone(baseEnv), override...)
		if got := helpersRun(t, dir, log, withOverride, tt.host); got != tt.withoutGCM {
			t.Errorf("%s with the override ran %q, want %q", tt.host, got, tt.withoutGCM)
		}
	}
}

// helpersRun asks git for a credential for host and returns the helper log it left: the names
// of the helpers git ran, one per line, in order. No helper answers, so git fails; that failure
// is the expected end of the lookup.
func helpersRun(t *testing.T, dir, log string, env []string, host string) string {
	t.Helper()
	if err := os.Remove(log); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clear helper log: %v", err)
	}
	cmd := exec.Command("git", "credential", "fill")
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
	if err := cmd.Run(); err == nil {
		t.Fatalf("git credential fill for %s succeeded with no helper answering", host)
	}
	out, err := os.ReadFile(log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read helper log: %v", err)
	}
	return string(out)
}

// runGit runs git with args in dir under env and returns its stdout, failing the test on error.
func runGit(t *testing.T, dir string, env []string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return out
}
