package security

import "testing"

// TestCmdLineRunsGit pins the cmd reading of a line: which lines run git at all, and which of
// those run it in another directory or repository — the cmd escapes, word splits, git spellings
// and move words, and the POSIX reading it is united with.
func TestCmdLineRunsGit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, command          string
		wantGit, wantElsewhere bool
	}{
		{"a caret-escaped git", "g^it push", true, false},
		{"a double-quoted git", `"git" push`, true, false},
		{"git.exe", "git.exe fetch", true, false},
		{"git.exe by its Windows path", `C:\Program Files\Git\cmd\git.exe push`, true, false},
		{"an upper-case GIT.EXE", "GIT.EXE push", true, false},
		{"a leading semicolon", ";git push", true, false},
		{"a leading at sign", "@git push", true, false},
		{"git after a block parenthesis", "(git push)", true, false},
		{"a substring expansion that spells git", "g%PATH:~0,0%it push", true, false},
		{"git -c is no move", "git -c http.sslVerify=true push", true, false},
		{"an unrelated assignment", "set GIT_TERMINAL_PROMPT=0 & git fetch", true, false},

		{"a cd before git", "cd x & git push", true, true},
		{"a cd glued to its dots", "cd..&git push", true, true},
		{"a cd glued to a backslash", `cd\other & git push`, true, true},
		{"an upper-case CHDIR", "CHDIR x & git push", true, true},
		{"a caret-escaped cd", "c^d x & git push", true, true},
		{"a popd", "popd & git push", true, true},
		{"a bare drive word", "D: & git push", true, true},
		{"start /D", "start /D x git push", true, true},
		{"start /d in lower case", "start /dx git push", true, true},
		{"git -C", "git -C x push", true, true},
		{"git --bare", "git --bare push", true, true},
		{"git --git-dir in its = form", "git --git-dir=x push", true, true},
		{"set GIT_DIR", "set GIT_DIR=x & git push", true, true},
		{"a quoted set of a lower-case git_work_tree", `set "git_work_tree=x" & git push`, true, true},
		{"env --chdir, read by the POSIX reading", "env --chdir=x git push", true, true},
		{"a cd spelled through a substring expansion", "c%PATH:~0,0%d sub & git push", true, true},
		{"a command word held in a variable", "%X% sub & git push", true, true},
		{"a command word held in a delayed variable", "!X! sub & git push", true, true},
		{"a delayed variable after cmd /c", `cmd /v:on /c "!X! sub & git push"`, true, true},
		{"an if command holding an expansion", "if 1==1 %X% sub & git push", true, true},
		{"a variable after call", "call %X% sub & git push", true, true},
		{"a variable after a leading redirection", ">nul %X% sub & git push", true, true},
		{"a variable after a leading handle redirection", "2>&1 %X% sub & git push", true, true},
		{"a variable after start's switches", "start /b %X% sub & git push", true, true},
		{"a variable before a substring-expansion git", "%X% sub & g%PATH:~0,0%it push", true, true},
		{"start /D before a substring-expansion git", `start /D ..\other g%PATH:~0,0%it push`, true, true},

		{"a variable among git's arguments", "git push origin %BRANCH%", true, false},
		{"a variable in a quoted git argument", `git commit -m "%DATE%"`, true, false},
		{"a variable among echo's arguments", "echo %CD% & git push", true, false},
		{"git by an expanded path", `"%ProgramFiles%\Git\cmd\git.exe" push`, true, false},
		{"git by an expanded path twice", `"%ProgramFiles%\Git\cmd\git.exe" add -A & "%ProgramFiles%\Git\cmd\git.exe" commit -m x`, true, false},
		{"a handle redirection opens no segment", "echo x 2>&1 & git push", true, false},
		{"a variable after git", "git push & %X% sub", true, false},
		{"an if command whose expansion runs with git", `if "%X%"=="y" git push`, true, false},

		{"no git", "dir", false, false},
		{"an expanded command word with no git", `%windir%\system32\robocopy.exe a b`, false, false},
		{"a move with no git", "cd x & dir", false, false},
		{"a drive word that is no bare drive", "dir C:x", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gotGit, gotElsewhere := CmdLineRunsGit(tc.command)

			if gotGit != tc.wantGit || gotElsewhere != tc.wantElsewhere {
				t.Errorf("CmdLineRunsGit(%q) = (%v, %v), want (%v, %v)",
					tc.command, gotGit, gotElsewhere, tc.wantGit, tc.wantElsewhere)
			}
		})
	}
}
