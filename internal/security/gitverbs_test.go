package security

import "testing"

// TestRunsGitNetworkVerb pins which shell lines run a git verb that reaches a remote: the
// network verbs in any simple command of the line, read past wrappers, assignments and git's
// global options, and never a word that only spells one.
func TestRunsGitNetworkVerb(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, command string
		want          bool
	}{
		{"a bare push", "git push", true},
		{"a fetch after a cd, past -C", "cd x && git -C y fetch origin", true},
		{"an ls-remote under env with an assignment", "env GIT_TERMINAL_PROMPT=0 git ls-remote o", true},
		{"a pull in a subshell chain", "(git pull || true)", true},
		{"remote update", "git remote update", true},
		{"submodule update with an option after it", "git submodule update --remote", true},
		{"a clone past -c", "git -c http.extraHeader=x clone https://example.com/r.git", true},
		{"a leading assignment", "GIT_TERMINAL_PROMPT=0 git fetch", true},
		{"a submodule option before its subcommand", "git submodule --quiet update", true},
		{"a network verb in a later pipeline member", "git status | cat; git push origin main", true},

		{"status reads locally", "git status", false},
		{"remote -v lists without a remote call", "git remote -v", false},
		{"echo only spells git push", "echo git push", false},
		{"push as an option value", "git log --grep push", false},
		{"remote add is local", "git remote add origin https://example.com/r.git", false},
		{"a -c value that spells push", "git -c push.default=x status", false},
		{"no git at all", "ls -la", false},
		{"an empty line", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RunsGitNetworkVerb(tc.command); got != tc.want {
				t.Errorf("RunsGitNetworkVerb(%q) = %v, want %v", tc.command, got, tc.want)
			}
		})
	}
}
