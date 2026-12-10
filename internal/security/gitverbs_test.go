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
		{"a push past --git-dir in its space form", "git --git-dir /x push", true},
		{"a fetch past --work-tree and --namespace in their space forms", "git --work-tree w --namespace n fetch", true},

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

// TestRunsGit pins which shell lines run git at all — the escalation trust guard's trigger: any
// simple command whose first word, read past wrappers and assignments, is git by base name,
// whatever subcommand (an alias included) follows, and never a word that only spells git.
func TestRunsGit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, command string
		want          bool
	}{
		{"a plain local command", "git status", true},
		{"an alias", "git x", true},
		{"a bare git", "git", true},
		{"under a wrapper", "nohup git log", true},
		{"under env with an assignment", "env GIT_TERMINAL_PROMPT=0 git status", true},
		{"a leading assignment", "GIT_PAGER=cat git diff", true},
		{"by absolute path", "/usr/bin/git status", true},
		{"in a later pipeline member", "ls | cat; git status", true},
		{"in a subshell", "(git status || true)", true},

		{"echo only spells git", "echo git push", false},
		{"a name that only starts with git", "gitk --all", false},
		{"git as an argument", "ls git", false},
		{"no git at all", "ls -la", false},
		{"an empty line", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RunsGit(tc.command); got != tc.want {
				t.Errorf("RunsGit(%q) = %v, want %v", tc.command, got, tc.want)
			}
		})
	}
}

// TestRunsGitElsewhere pins the escalation trust guard's move detector: any word that changes
// the directory or repository a git simple command of the line runs against, on any git command
// of the line, and never a line whose git runs where the line starts.
func TestRunsGitElsewhere(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, command string
		want          bool
	}{
		{"a cd before the push", "cd x && git push", true},
		{"git -C", "git -C x fetch", true},
		{"a GIT_DIR assignment", "GIT_DIR=x git pull", true},
		{"--work-tree in its = form", "git --work-tree=x push", true},
		{"--git-dir in its space form", "git --git-dir x push", true},
		{"--git-dir in its = form", "git --git-dir=x push", true},
		{"--bare", "git --bare fetch", true},
		{"env -C", "env -C x git push", true},
		{"env --chdir in its = form", "env --chdir=x git push", true},
		{"env --chdir by a unique prefix", "env --ch x git push", true},
		{"env with -C late in its cluster", "env -iC x git push", true},
		{"sudo -D", "sudo -D x git push", true},
		{"an exported GIT_DIR before the push", "export GIT_DIR=x; git push", true},
		{"GIT_WORK_TREE under env", "env GIT_WORK_TREE=x git push", true},
		{"a pushd before the push", "pushd x && git push", true},
		{"a cd that names no literal directory", "cd $(mktemp -d) && git fetch", true},
		{"a cd inside the subshell that runs git", "(cd x && git push)", true},
		{"a move on a git command that runs no network verb", "git fetch && git -C x status", true},

		{"a plain push", "git push origin main", false},
		{"a cd in a subshell that closes before the push", "(cd x && make); git push", false},
		{"a cd after the push", "git push && cd x", false},
		{"git -c is no move", "git -c http.extraHeader=x clone https://example.com/r.git", false},
		{"an unrelated assignment", "GIT_TERMINAL_PROMPT=0 git fetch", false},
		{"env options that are no move", "env -u HOME git push", false},
		{"a cd with no git on the line", "cd x && make", false},
		{"no git at all", "ls -la", false},
		{"an empty line", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RunsGitElsewhere(tc.command); got != tc.want {
				t.Errorf("RunsGitElsewhere(%q) = %v, want %v", tc.command, got, tc.want)
			}
		})
	}
}
