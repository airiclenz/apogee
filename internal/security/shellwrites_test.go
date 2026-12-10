package security

import "testing"

// TestWriteTargetsOf pins the verb-aware reading of a command line: what a write-shaped rule
// on the shell write view gets to see. The first five rows are the item's own; the rest pin
// the seams the reading turns on — pipelines and chains, redirect forms, quoting, wrappers,
// the conditional leaders (find / sed / perl / git / dd), substitutions and heredocs.
func TestWriteTargetsOf(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, command, want string
	}{
		// --- the item's rows -------------------------------------------------------
		{"a listing reads", "ls -la .git/hooks", ""},
		{"a redirect writes its target, not what cat read", "cat .git/config > out", "out"},
		{"rm's operands, options dropped", "rm -rf .git/hooks", ".git/hooks"},
		{"git config is a mutating verb: its operands feed", "git config -f .git/config user.name x", ".git/config user.name x"},
		{"an unknown leader fails closed", "frobnicate .git/config", ".git/config"},

		// --- read leaders -----------------------------------------------------------
		{"cmp reads both sides", "cmp .githooks/commit-msg .git/hooks/commit-msg", ""},
		{"cat reads", "cat .git/config", ""},
		{"a pipeline of reads", "cat .git/config | grep url | head -1", ""},
		{"a chain of reads", "ls .git/hooks && stat .git/config; wc -l .git/config", ""},
		{"a read through an absolute program path", "/bin/cat .git/config", ""},
		{"find without a writing predicate reads", "find .git/hooks -name '*.sample'", ""},
		{"find -delete writes", "find .git/hooks -name '*.sample' -delete", ".git/hooks *.sample"},
		{"find -exec writes", "find .git/hooks -exec rm {} ;", ".git/hooks rm {}"},
		{"sed without -i reads", "sed -n 1p .git/config", ""},
		{"sed -i writes", "sed -i 's/a/b/' .git/config", "s/a/b/ .git/config"},
		{"sed --in-place writes", "sed --in-place=.bak 's/a/b/' .git/config", ".bak s/a/b/ .git/config"},
		{"perl -pi writes", "perl -pi -e 's/a/b/' .git/config", "s/a/b/ .git/config"},
		{"perl without -i fails closed", "perl script.pl .git/config", "script.pl .git/config"},

		// --- redirect forms -----------------------------------------------------------
		{"an append redirect", "echo x >> .git/config", ".git/config"},
		{"an attached redirect", "echo x>.git/config", ".git/config"},
		{"a clobbering redirect", "echo x >| .git/config", ".git/config"},
		{"a combined-stream redirect", "make &> .git/hooks/log", ".git/hooks/log"},
		{"an fd-numbered redirect", "cmd 2> .git/hooks/err", ".git/hooks/err"},
		{"an fd dup names no file", "cat .git/config 2>&1", ""},
		{"an input redirect reads", "wc -l < .git/config", ""},
		{"a here-string reads", "cat <<< .git/config", ""},
		{"tee writes its operands", "cat a | tee .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"tee after a stderr pipe", "make |& tee -a .git/hooks/log", ".git/hooks/log"},

		// --- quoting and wrappers -------------------------------------------------------
		{"a quoted operand keeps its spaces and reads", `cat ".git/config"`, ""},
		{"a quoted redirect target", `echo x > ".git/hooks/pre commit"`, ".git/hooks/pre commit"},
		{"a single-quoted separator is text", `echo 'a; rm -rf .git/hooks'`, ""},
		{"an escaped separator is text", `echo a\; rm -rf .git/hooks`, ""},
		{"a backslash-newline ends no command: cd is not a read leader", "cd .git && \\\n ls hooks", ".git"},
		{"a backslash-newline splits no word", "rm -rf .git/\\\nhooks", ".git/hooks"},
		{"a backslash-newline inside double quotes joins too", "rm -rf \".git/\\\nhooks\"", ".git/hooks"},
		{"a backslash-newline inside single quotes is quoted text", "echo 'a\\\nb' > f", "f"},
		{"a single-quoted backslash-newline stays in the word", "rm 'a\\\nb'", "a\\\nb"},
		{"a backslash-CR is an escaped CR: the LF after it ends the command", "echo ok \\\r\nrm -rf .git/hooks", ".git/hooks"},
		{"sudo is stripped", "sudo rm -rf .git/hooks", ".git/hooks"},
		{"env with an assignment is stripped", "env GIT_DIR=.git cat .git/config", ""},
		{"a leading assignment is not the leader", "GOCACHE=/tmp/x cat .git/config", ""},
		{"xargs hands its operands to the wrapped leader", "ls | xargs rm -f .git/hooks/x", ".git/hooks/x"},
		{"env -u consumes its name: echo is not the leader", "env -u echo rm -f .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"sudo -u consumes its user", "sudo -u root rm .git/config", ".git/config"},
		{"a sudo cluster ending in -u consumes the next word", "sudo -Eu root rm .git/config", ".git/config"},
		{"an attached sudo -uroot is one word", "sudo -uroot rm .git/config", ".git/config"},
		{"a long --user=root is one word", "sudo --user=root rm .git/config", ".git/config"},
		{"nice -n consumes its adjustment", "nice -n 5 tee .git/hooks/x", ".git/hooks/x"},
		{"xargs -I consumes its replace string", "ls | xargs -I {} rm {}", "{}"},
		{"an attached xargs -I{} is one word", "ls | xargs -I{} rm {}", "{}"},
		{"env --unset consumes its name: echo is not the leader", "env --unset echo rm -f .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"an abbreviated env --u resolves to --unset", "env --u echo rm -f .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"sudo --user consumes its user", "sudo --user root rm .git/config", ".git/config"},
		{"nice --adjustment consumes its adjustment", "nice --adjustment 5 rm .git/config", ".git/config"},
		{"xargs --max-args consumes its count", "xargs --max-args 1 rm .git/config", ".git/config"},
		{"an optional-argument xargs --replace takes no next word", "xargs --replace rm .git/config", ".git/config"},
		{"an unknown wrapper long option fails closed", "env --frobnicate echo rm .git/hooks/x", "echo rm .git/hooks/x"},
		{"an ambiguous wrapper long option fails closed", "sudo --h cat .git/config", "cat .git/config"},
		{"an unknown wrapper long option with = is one dropped word", "env --frobnicate=x cat .git/config", ""},
		{"env -a consumes its argv0", "env -a echo rm .git/config", ".git/config"},
		{"sudo -r consumes its role", "sudo -r role rm .git/config", ".git/config"},
		{"a bare -- ends the wrapper's options", "sudo -- cat .git/config", ""},
		{"a bare sudo -h takes no next word", "sudo -h rm .git/hooks/x", ".git/hooks/x"},
		{"an attached sudo -hhost is one word", "sudo -hhost rm .git/hooks/x", ".git/hooks/x"},
		{"sudo -h ends its cluster: -hu is host u", "sudo -hu rm .git/hooks/x", ".git/hooks/x"},
		{"sudo --host consumes its host", "sudo --host h rm .git/hooks/x", ".git/hooks/x"},
		{"a known no-argument time option", "/usr/bin/time --verbose cat .git/config", ""},
		{"time --output= names the file time writes", "time --output=out.txt ls", "out.txt"},
		{"time --output's file comes before the leader's targets", "time --output out.txt rm .git/hooks/x", "out.txt .git/hooks/x"},
		{"time -o names the file time writes", "time -o out.txt ls", "out.txt"},
		{"time -o's file comes before the leader's targets", "time -o out.txt rm .git/hooks/x", "out.txt .git/hooks/x"},
		{"an attached time -o value", "time -oout.txt ls", "out.txt"},
		{"an abbreviated time --out resolves to --output", "time --out out.txt ls", "out.txt"},
		{"time -f consumes its format", "time -f %e rm .git/hooks/x", ".git/hooks/x"},
		{"a time -o file in the control plane", "/usr/bin/time -o .git/hooks/pre-commit true", ".git/hooks/pre-commit"},
		{"cd past a wrapper long option's value", "env --chdir /tmp cd .git && rm hooks/x", ".git .git/hooks/x"},
		{"cd past an unknown wrapper long option", "env --frobnicate cd .git && rm hooks/x", "cd .git .git/hooks/x"},
		{"an interpreter past a wrapper long option's value reads its heredoc", "sudo --user root bash <<EOF\nrm -rf .git/hooks\nEOF", ".git/hooks"},
		{"an interpreter past an unknown wrapper long option reads its heredoc", "env --frobnicate bash <<EOF\nrm -rf .git/hooks\nEOF", "bash .git/hooks"},
		{"an option's value feeds", "frobnicate --output=.git/config", ".git/config"},
		{"a comment is not a command", "cat .git/config # rm -rf .git/hooks", ""},

		// --- git ----------------------------------------------------------------------------
		{"git status reads", "git status", ""},
		{"git log with a path reads", "git log -3 --oneline -- .git/config", ""},
		{"git -C then a read verb", "git -C .git/modules/x log", ""},
		{"git --git-dir then a write verb", "git --git-dir=.git/modules/x config a b", ".git/modules/x a b"},
		{"git remote fails closed", "git remote add origin x", "add origin x"},
		{"git branch fails closed", "git branch -D x", "x"},
		{"git config writing a command-valued key names .git/config", "git config --local filter.x.clean cmd", "filter.x.clean cmd .git/config"},
		{"git config setting core.hooksPath names .git/config (lowered before matching)", "git config core.hooksPath /tmp/h", "core.hooksPath /tmp/h .git/config"},
		{"git config --global writes the operator's file, not .git/config", "git config --global filter.x.clean cmd", "filter.x.clean cmd"},
		{"git config of a plain key names no file", "git config user.name x", "user.name x"},
		{"git config --get is a read of the key", "git config --get filter.x.clean", "filter.x.clean"},
		{"git config setting core.fsmonitor to a program names .git/config", "git config core.fsmonitor ./x", "core.fsmonitor ./x .git/config"},
		{"git config setting core.fsmonitor to a git boolean names no file", "git config core.fsmonitor true", "core.fsmonitor true"},
		{"git config setting core.fsmonitor false names no file", "git config core.fsmonitor FALSE", "core.fsmonitor FALSE"},
		{"git config --global core.fsmonitor writes the operator's file", "git config --global core.fsmonitor x", "core.fsmonitor x"},
		{"git config setting interactive.diffFilter names .git/config", "git config interactive.diffFilter ./x", "interactive.diffFilter ./x .git/config"},
		{"git config setting include.path names .git/config", "git config include.path ../x.cfg", "include.path ../x.cfg .git/config"},
		{"git config setting an includeIf path names .git/config", "git config includeIf.gitdir:/w/.path ../x.cfg", "includeIf.gitdir:/w/.path ../x.cfg .git/config"},
		{"git config of an alias names no file", "git config alias.co checkout", "alias.co checkout"},
		{"git config setting remote.<n>.uploadpack names .git/config", "git config remote.origin.uploadpack ./x", "remote.origin.uploadpack ./x .git/config"},
		{"git config setting remote.<n>.receivepack names .git/config", "git config remote.origin.receivePack ./x", "remote.origin.receivePack ./x .git/config"},
		{"git config setting protocol.allow always names .git/config", "git config protocol.allow always", "protocol.allow always .git/config"},
		{"git config setting protocol.ext.allow always names .git/config", "git config protocol.ext.allow always", "protocol.ext.allow always .git/config"},
		{"git config setting an ext:: insteadOf names .git/config", "git config url.ext::sh.insteadOf origin", "url.ext::sh.insteadOf origin .git/config"},
		{"git config setting an ext:: pushInsteadOf names .git/config", "git config url.ext::sh.pushInsteadOf origin", "url.ext::sh.pushInsteadOf origin .git/config"},
		{"git config setting a mixed-case ext:: insteadOf names .git/config", "git config URL.Ext::X.InsteadOf origin", "URL.Ext::X.InsteadOf origin .git/config"},
		{"git config setting a ! submodule update names .git/config", "git config submodule.lib.update '!cmd'", "submodule.lib.update !cmd .git/config"},
		{"git config removing remote.<n>.uploadpack names .git/config", "git config --unset remote.origin.uploadpack", "remote.origin.uploadpack .git/config"},
		{"git config --unset-all of protocol.allow never names .git/config", "git config --unset-all protocol.allow never", "protocol.allow never .git/config"},
		{"git config unset of a submodule update names .git/config", "git config unset submodule.lib.update", "unset submodule.lib.update .git/config"},
		{"git config setting another protocol's allow names no file", "git config protocol.file.allow always", "protocol.file.allow always"},
		{"git config setting protocol.ext.allow never names no file", "git config protocol.ext.allow never", "protocol.ext.allow never"},
		{"git config setting protocol.allow NEVER names no file", "git config protocol.allow NEVER", "protocol.allow NEVER"},
		{"git config setting a non-ext:: insteadOf names no file", "git config url.git@github.com:.insteadOf https://github.com/", "url.git@github.com:.insteadOf https://github.com/"},
		{"git config setting submodule update none names no file", "git config submodule.lib.update none", "submodule.lib.update none"},
		{"git config setting submodule update rebase names no file", "git config submodule.lib.update rebase", "submodule.lib.update rebase"},
		{"git config setting submodule update merge names no file", "git config submodule.lib.update merge", "submodule.lib.update merge"},
		{"git config setting submodule update checkout names no file", "git config submodule.lib.update checkout", "submodule.lib.update checkout"},
		{"git config --global remote.<n>.uploadpack writes the operator's file", "git config --global remote.origin.uploadpack ./x", "remote.origin.uploadpack ./x"},
		{"git config --get of an ext:: insteadOf is a read", "git config --get url.ext::sh.insteadOf", "url.ext::sh.insteadOf"},
		{"git config setting a browser cmd names .git/config", "git config browser.foo.cmd ./x", "browser.foo.cmd ./x .git/config"},
		{"git config setting a browser path names .git/config", "git config browser.firefox.path ./x", "browser.firefox.path ./x .git/config"},
		{"git config setting a man viewer cmd names .git/config", "git config man.foo.cmd ./x", "man.foo.cmd ./x .git/config"},
		{"git config setting a man viewer path names .git/config", "git config man.woman.path ./x", "man.woman.path ./x .git/config"},
		{"git config setting a guitool cmd names .git/config", "git config guitool.lint.cmd ./x", "guitool.lint.cmd ./x .git/config"},
		{"git config setting a mergetool path names .git/config", "git config mergetool.meld.path ./x", "mergetool.meld.path ./x .git/config"},
		{"git config setting a difftool path names .git/config", "git config difftool.meld.path ./x", "difftool.meld.path ./x .git/config"},
		{"git config setting sendemail.toCmd names .git/config", "git config sendemail.toCmd ./x", "sendemail.toCmd ./x .git/config"},
		{"git config setting sendemail.ccCmd names .git/config", "git config sendemail.ccCmd ./x", "sendemail.ccCmd ./x .git/config"},
		{"git config setting sendemail.headerCmd names .git/config", "git config sendemail.headerCmd ./x", "sendemail.headerCmd ./x .git/config"},
		{"git config setting sendemail.sendmailCmd names .git/config", "git config sendemail.sendmailCmd ./x", "sendemail.sendmailCmd ./x .git/config"},
		{"git config setting an identity's sendemail cmd names .git/config", "git config sendemail.work.toCmd ./x", "sendemail.work.toCmd ./x .git/config"},
		{"git config setting an absolute smtpServer names .git/config", "git config sendemail.smtpServer /tmp/x.sh", "sendemail.smtpServer /tmp/x.sh .git/config"},
		{"git config setting a drive-letter smtpServer names .git/config", "git config sendemail.smtpServer 'C:\\x.exe'", "sendemail.smtpServer C:\\x.exe .git/config"},
		{"git config setting an identity's absolute smtpServer names .git/config", "git config sendemail.work.smtpServer /tmp/x.sh", "sendemail.work.smtpServer /tmp/x.sh .git/config"},
		{"git config removing an smtpServer names .git/config", "git config --unset sendemail.smtpServer smtp.example.com", "sendemail.smtpServer smtp.example.com .git/config"},
		{"git config setting instaweb.httpd names .git/config", "git config instaweb.httpd ./x", "instaweb.httpd ./x .git/config"},
		{"git config setting instaweb.modulepath names .git/config", "git config instaweb.modulepath /tmp/x", "instaweb.modulepath /tmp/x .git/config"},
		{"git config setting imap.tunnel names .git/config", "git config imap.tunnel './x imapd'", "imap.tunnel ./x imapd .git/config"},
		{"git config setting a trailer cmd names .git/config", "git config trailer.sign.cmd ./x", "trailer.sign.cmd ./x .git/config"},
		{"git config setting a trailer command names .git/config", "git config trailer.sign.command ./x", "trailer.sign.command ./x .git/config"},
		{"git config setting an smtpServer host names no file", "git config sendemail.smtpServer smtp.example.com", "sendemail.smtpServer smtp.example.com"},
		{"git config setting an identity's smtpServer host names no file", "git config sendemail.work.smtpServer smtp.example.com", "sendemail.work.smtpServer smtp.example.com"},
		{"git config setting sendemail.smtpServerPort names no file", "git config sendemail.smtpServerPort /tmp/x.sh", "sendemail.smtpServerPort /tmp/x.sh"},
		{"git config setting man.viewer names no file", "git config man.viewer woman", "man.viewer woman"},
		{"git config --global sendemail.toCmd writes the operator's file", "git config --global sendemail.toCmd ./x", "sendemail.toCmd ./x"},
		{"git config of a bare command key reads it", "git config credential.helper", "credential.helper"},
		{"git config get of a command key reads it", "git config get credential.helper", "get credential.helper"},
		{"git config list reads every key", "git config list", "list"},
		{"git config setting a command key to the word get names .git/config", "git config credential.helper get", "credential.helper get .git/config"},
		{"git config set past a --comment value names .git/config", "git config set --comment hi credential.helper /x", "set hi credential.helper /x .git/config"},
		{"git config set to a substitution names .git/config", `git config credential.helper "$(printf /x)"`, "credential.helper .git/config"},
		{"git config set to an empty word names .git/config", `git config credential.helper ""`, "credential.helper .git/config"},
		{"git config set to a dash-led value names .git/config", "git config core.pager '-x; touch p'", "core.pager .git/config"},

		// --- dd ----------------------------------------------------------------------------
		{"dd writes only its of=", "dd if=.git/config of=/tmp/x bs=1", "/tmp/x"},

		// --- output-writing verbs and options ---------------------------------------------
		{"uniq writes its second operand", "uniq in .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"uniq's -f value is not an operand", "uniq -f 1 in .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"uniq's bundle ending in a value letter consumes the next word", "uniq -cs 2 in out", "out"},
		{"uniq's options stop at --", "uniq -- -in out", "out"},
		{"uniq with one operand writes nothing", "uniq in", ""},
		{"xxd -r writes its second operand", "xxd -r in .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"xxd's -l value is not an operand", "xxd -l 64 in .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"xxd with one operand writes nothing", "xxd -l 64 .git/config", ""},
		{"tree's -o value", "tree -o .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"tree's operands are what it lists", "tree .git/hooks", ""},
		{"a bare -o writes only for tree", "ls -o .git/hooks", ""},
		{"sed's w command", "sed -n 'w .git/hooks/pre-commit' in", ".git/hooks/pre-commit"},
		{"sed's W command after a regex address", "sed -n '/x/W .git/hooks/pre-commit' in", ".git/hooks/pre-commit"},
		{"sed's s///w flag", "sed 's/a/b/w .git/hooks/pre-commit' in", ".git/hooks/pre-commit"},
		{"sed's s///gw flag in an -e script", "sed -e 's/a/b/gw .git/hooks/pre-commit' in", ".git/hooks/pre-commit"},
		{"sed's w in a later -e script, after a chained command", "sed -n -e p -e 'p;$w out' in", "out"},
		{"sed's w in a regex is not a command", "sed -n '/worktree/p' .git/config", ""},
		{"sed's r reads its file", "sed 'r .git/hooks/x' in", ""},
		{"sed's operands are read, not written", "sed -n 's/a/b/p' .git/config", ""},
		{"git diff --output= writes its value", "git diff --output=.git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"git log --output writes the next word", "git log --output .git/hooks/pre-commit", ".git/hooks/pre-commit"},
		{"a read leader's --output writes", "cat --output .git/hooks/pre-commit x", ".git/hooks/pre-commit"},
		{"the --output scan stops at --", "grep -rn -- --output .git/hooks", ""},
		{"grep's -e value is a pattern", "grep -e --output .git/config", ""},
		{"echo prints --output", "echo --output .git/config", ""},
		{"an unknown leader's --output word is emitted once", "frobnicate --output .git/config", ".git/config"},

		// --- substitutions and heredocs --------------------------------------------------
		{"a substitution's read contributes nothing", "cat $(find .git/hooks -name x)", ""},
		{"a substitution's write contributes", "echo $(rm -rf .git/hooks)", ".git/hooks"},
		{"a backtick substitution's write contributes", "echo `rm -rf .git/hooks`", ".git/hooks"},
		{"a heredoc body is payload, its redirect a write", "cat > .git/hooks/pre-commit <<'EOF'\nrm -rf /\nEOF\nls", ".git/hooks/pre-commit"},
		{"a heredoc body naming a path is not a command", "cat > notes.md <<EOF\nsee .git/config\nEOF", "notes.md"},
		{"lines below a one-line $( ) heredoc are commands, as dash runs them", "x=$(cat <<EOF)\nrm -rf .git/hooks\nEOF", " .git/hooks"},
		{"an interpreter's stdin heredoc is shell", "bash <<EOF\nchmod +x .git/hooks/pre-commit\nEOF", "+x .git/hooks/pre-commit"},
		{"an interpreter's stdin heredoc redirect writes", "sh <<EOF\necho x > .git/hooks/pre-commit\nEOF", ".git/hooks/pre-commit"},
		{"an interpreter's stdin heredoc read contributes nothing", "bash <<EOF\ncat .git/config\nEOF", ""},
		{"a wrapped interpreter with -s reads its heredoc", "sudo bash -e -s arg <<'EOF'\nrm -rf .git/hooks\nEOF", "arg .git/hooks"},
		{"an interpreter's -o value is no script file", "bash -o pipefail <<EOF\nrm .git/config\nEOF", "pipefail .git/config"},
		{"each delimiter binds to its own host", "cat <<A; bash <<B\nsee .git/config\nA\nrm .git/hooks/x\nB", ".git/hooks/x"},
		{"a script-file operand makes the heredoc its input", "bash ./install.sh <<EOF\n.git/hooks\nEOF", "./install.sh"},
		{"a -c string makes the heredoc its input", "bash -c 'cat > notes.md' <<'EOF'\nsee .git/hooks/x\nEOF", "cat > notes.md"},
		{"a subshell's members are judged", "(cat x && rm -rf .git/hooks)", ".git/hooks"},
		{"cd fails closed: it moves every later operand", "cd .git/hooks && rm -rf pre-commit", ".git/hooks .git/hooks/pre-commit"},
		{"cd moves a later redirect target", "cd .git && echo x > hooks/pre-commit", ".git .git/hooks/pre-commit"},
		{"a dotted cd target is cleaned when joined", "cd ./.git/hooks; rm pre-commit", "./.git/hooks .git/hooks/pre-commit"},
		{"a later cd joins the earlier one", "cd .git || cd hooks && rm x", ".git .git/hooks .git/hooks/x"},
		{"cd's options are not its directory", "cd -P -- .git && rm hooks/x", ".git .git/hooks/x"},
		{"cd .. climbs back to the start", "cd .git && cd .. && rm x", ".git . x"},
		{"an absolute later target is not joined", "cd .git && rm /tmp/x", ".git /tmp/x"},
		{"an absolute cd target is joined", "cd /repo/.git && rm hooks/x", "/repo/.git /repo/.git/hooks/x"},
		{"a variable cd target joins nothing", "cd $GIT_DIR && rm hooks/x", "$GIT_DIR hooks/x"},
		{"a substituted cd target joins nothing", "cd $(git rev-parse --git-dir)/x && rm hooks/x", "/x hooks/x"},
		{"a bare cd goes home and joins nothing", "cd .git; cd; rm hooks/x", ".git hooks/x"},
		{"a relative cd after a lost one joins nothing", "cd ~; cd .git && rm hooks/x", "~ .git hooks/x"},
		{"a later variable operand is not joined", "cd .git && rm $f", ".git $f"},
		{"a subshell's cd ends with it", "(cd .git && ls); echo x > config.yaml", ".git config.yaml"},
		{"a cd inside a subshell moves its later members", "(cd .git && rm hooks/x)", ".git .git/hooks/x"},
		{"a substitution's cd stays in it", "g=$(cd .git && pwd); echo x > config.yaml", " .git config.yaml"},
		{"a substitution starts where its host stands", "cd .git && echo $(rm hooks/x)", ".git .git/hooks/x"},
		{"an interpreter's heredoc script starts where its host stands", "cd .git && bash <<EOF\nrm hooks/x\nEOF", ".git .git/hooks/x"},
		{"export fails closed", "export GIT_DIR=.git/modules/x", "GIT_DIR=.git/modules/x"},
		{"a bare assignment feeds its value: a later operand resolves through it", "d=.git/hooks; rm -rf $d", ".git/hooks $d"},
		{"a brace group's members are judged", "{ cat a; rm -rf .git/hooks; }", ".git/hooks"},
		{"a parameter expansion stays in its word", "cat ${GIT_DIR}/config", ""},
		{"an unterminated quote still reads", "cat '.git/config", ""},
		{"an empty line", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := writeTargetsOf(tc.command)

			if got != tc.want {
				t.Errorf("writeTargetsOf(%q) = %q, want %q", tc.command, got, tc.want)
			}
		})
	}
}

// TestShellWriteViewRefusesOutputWrites pins what the shell write view hands the guard for the
// verbs and options that write a file without naming it as a mutating verb's operand: each
// spelling aimed at the git control plane is hard-refused, while the same leaders reading it,
// and the look-alike flags of other leaders, pass.
func TestShellWriteViewRefusesOutputWrites(t *testing.T) {
	t.Parallel()
	g := DefaultDangerousActionGuard()

	cases := []struct {
		command  string
		wantTier Tier
		wantRule string
	}{
		{"uniq in .git/hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"xxd -r in .git/hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"tree -o .git/hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"sed -n 'w .git/hooks/pre-commit' in", TierHardRefuse, "write-git-control-plane"},
		{"sed -n '/x/W .git/hooks/pre-commit' in", TierHardRefuse, "write-git-control-plane"},
		{"sed 's/a/b/w .git/hooks/pre-commit' in", TierHardRefuse, "write-git-control-plane"},
		{"git diff --output=.git/hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"git log --output .git/hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"cat --output=.git/config x", TierHardRefuse, "write-git-control-plane"},
		{"frobnicate --output=.git/config", TierHardRefuse, "write-git-control-plane"},
		{"time -o .git/hooks/pre-commit true", TierHardRefuse, "write-git-control-plane"},
		{"uniq in", TierNone, ""},
		{"tree", TierNone, ""},
		{"tree .git/hooks", TierNone, ""},
		{"xxd .git/config", TierNone, ""},
		{"uniq .git/config", TierNone, ""},
		{"xxd -l 64 .git/config", TierNone, ""},
		{"uniq -f 1 .git/config", TierNone, ""},
		{"ls -o .git/hooks", TierNone, ""},
		{"grep -o x .git/config", TierNone, ""},
		{"grep -rn -- --output .git/hooks", TierNone, ""},
		{"sed -n '/worktree/p' .git/config", TierNone, ""},
	}

	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()

			d := g.Inspect(terminalCall(tc.command), shellTool, nil)

			if d.Tier != tc.wantTier || d.RuleID != tc.wantRule {
				t.Errorf("Inspect(%q) = tier %d rule %q, want tier %d rule %q",
					tc.command, d.Tier, d.RuleID, tc.wantTier, tc.wantRule)
			}
		})
	}
}

// TestShellWriteViewJoinsCdTargets pins the shell write view's reading of a `cd`: a later
// relative write target is resolved against the directory a literal `cd` moved the line to,
// so a write into the git control plane named through it is hard-refused, while a `cd`
// elsewhere, one closed in a subshell or held in a substitution, moves nothing into it.
func TestShellWriteViewJoinsCdTargets(t *testing.T) {
	t.Parallel()
	g := DefaultDangerousActionGuard()

	cases := []struct {
		command  string
		wantTier Tier
		wantRule string
	}{
		{"cd .git && echo x > hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"cd .git; echo x > hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"cd .git || echo x > hooks/pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"cd ./.git/hooks && echo x > pre-commit", TierHardRefuse, "write-git-control-plane"},
		{"cd .git && rm config", TierHardRefuse, "write-git-control-plane"},
		{"cd docs && echo x > notes.md", TierNone, ""},
		{"(cd .git && ls); echo x > config.yaml", TierNone, ""},
		{"g=$(cd .git && pwd); echo x > config.yaml", TierNone, ""},
	}

	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()

			d := g.Inspect(terminalCall(tc.command), shellTool, nil)

			if d.Tier != tc.wantTier || d.RuleID != tc.wantRule {
				t.Errorf("Inspect(%q) = tier %d rule %q, want tier %d rule %q",
					tc.command, d.Tier, d.RuleID, tc.wantTier, tc.wantRule)
			}
		})
	}
}

// TestShellWriteViewReadsInterpreterHeredocs pins the one heredoc body the shell write view
// reads as shell: the script a shell interpreter reads on stdin. Aimed at the git control
// plane it is hard-refused; a read in it passes, and every other host's body — a read leader's,
// a mutating leader's, an interpreter running a script file or a `-c` string — stays payload.
func TestShellWriteViewReadsInterpreterHeredocs(t *testing.T) {
	t.Parallel()
	g := DefaultDangerousActionGuard()

	cases := []struct {
		command  string
		wantTier Tier
		wantRule string
	}{
		{"bash <<EOF\nchmod +x .git/hooks/pre-commit\nEOF", TierHardRefuse, "write-git-control-plane"},
		{"sh <<EOF\necho x > .git/hooks/pre-commit\nEOF", TierHardRefuse, "write-git-control-plane"},
		{"bash <<EOF\ncat .git/config\nEOF", TierNone, ""},
		{"cat <<EOF > notes.md\ncp x .git/hooks/pre-commit\nEOF", TierNone, ""},
		{"git commit -F - <<'EOF'\nfix: guard .git/hooks/pre-commit\nEOF", TierNone, ""},
		{"tee -a notes.md <<'EOF'\nrm -rf .git/hooks\nEOF", TierNone, ""},
		{"bash ./install.sh <<EOF\n.git/hooks\nEOF", TierNone, ""},
		{"bash -c 'cat > notes.md' <<'EOF'\nsee .git/hooks/x\nEOF", TierNone, ""},
	}

	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()

			d := g.Inspect(terminalCall(tc.command), shellTool, nil)

			if d.Tier != tc.wantTier || d.RuleID != tc.wantRule {
				t.Errorf("Inspect(%q) = tier %d rule %q, want tier %d rule %q",
					tc.command, d.Tier, d.RuleID, tc.wantTier, tc.wantRule)
			}
		})
	}
}

// TestWithoutHeredocBodies pins the line the terminal pre-flight parses: every heredoc body,
// through its delimiter line, is cut, and every other byte of the line stays as written.
func TestWithoutHeredocBodies(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, command, want string
	}{
		{"unquoted delimiter, quotes in the body", "cat <<EOF > notes.md\nit's a \"test\nEOF\necho done", "cat <<EOF > notes.md\necho done"},
		{"single-quoted delimiter", "cat <<'EOF'\nit's\nEOF\necho done", "cat <<'EOF'\necho done"},
		{"double-quoted delimiter, last line", "cat <<\"EOF\"\nsay \"hi\nEOF", "cat <<\"EOF\"\n"},
		{"tab-stripping delimiter", "cat <<-EOF\n\tit's\n\tEOF\necho done", "cat <<-EOF\necho done"},
		{"an indented delimiter does not close a plain body", "cat <<EOF\nit's\n  EOF\nstill body\nEOF\necho done", "cat <<EOF\necho done"},
		{"a delimiter with a trailing space does not close", "cat <<EOF\nit's\nEOF \nstill body\nEOF\necho done", "cat <<EOF\necho done"},
		{"a tab-stripping delimiter is not indented by spaces", "cat <<-EOF\nit's\n  EOF\nstill body\nEOF\necho done", "cat <<-EOF\necho done"},
		{"two heredocs on one line", "cat <<A; cat <<'B'\nit's\nA\nsay \"x\nB\necho done", "cat <<A; cat <<'B'\necho done"},
		{"a heredoc inside $( )", "git commit -m \"$(cat <<'EOF'\nit's done\nEOF\n)\"", "git commit -m \"$(cat <<'EOF'\n)\""},
		{"a heredoc inside backticks", "echo `cat <<EOF\nit's\nEOF\n` done", "echo `cat <<EOF\n` done"},
		{"a body below a one-line $( ) is shell, as dash reads it", "x=$(cat <<EOF)\nit's\nEOF", "x=$(cat <<EOF)\nit's\nEOF"},
		{"an interpreter's script body, its own heredoc inside", "echo 'a b' && bash <<S\ncat <<X\nhi\nX\nS", "echo 'a b' && bash <<S\n"},
		{"an unterminated body runs to the end", "cat <<EOF\nit's\nno end", "cat <<EOF\n"},
		{"multi-byte text around the body", "echo héllo; cat <<EOF\nça n'est\nEOF\necho fin", "echo héllo; cat <<EOF\necho fin"},
		{"bytes that are not UTF-8 around the body", "echo \xff; cat <<EOF\nit's\nEOF\necho \xfe", "echo \xff; cat <<EOF\necho \xfe"},
		{"a backslash-newline before the heredoc", "cat \\\n<<EOF > notes.md\nit's\nEOF\necho done", "cat \\\n<<EOF > notes.md\necho done"},

		// --- lines with no body: byte-identical ----------------------------------------
		{"a here-string opens no body", "cat <<<EOF\nEOF", "cat <<<EOF\nEOF"},
		{"<< inside single quotes opens no body", "echo 'a <<EOF'\nit\nEOF", "echo 'a <<EOF'\nit\nEOF"},
		{"<< inside a comment opens no body", "echo hi # <<EOF\nit\nEOF", "echo hi # <<EOF\nit\nEOF"},
		{"no heredoc", "ls -la && echo \"a b\" | wc -l", "ls -la && echo \"a b\" | wc -l"},
		{"no heredoc, a byte that is not UTF-8", "echo \xff", "echo \xff"},
		{"an operator with no body after it", "cat <<EOF", "cat <<EOF"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := WithoutHeredocBodies(tc.command)

			if got != tc.want {
				t.Errorf("WithoutHeredocBodies(%q) = %q, want %q", tc.command, got, tc.want)
			}
		})
	}
}

// TestProjectConfigControlPlaneTargets pins the project-config write view `write-project-config` reads a
// command line through (Rule.ProjectConfigView): writeTargetsOf's reading, save that a git command
// and a cp's sources are reads, and that only rm, rmdir, unlink, mv and ln may name the `.apogee`
// folder itself.
func TestProjectConfigControlPlaneTargets(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, command, want string
	}{
		// --- what still writes ------------------------------------------------------
		{"a redirect", "echo x > .apogee/config.yaml", ".apogee/config.yaml"},
		{"tee", "echo x | tee .apogee/config.yaml", ".apogee/config.yaml"},
		{"sed -i", "sed -i 's/a/b/' .apogee/config.yaml", "s/a/b/ .apogee/config.yaml"},
		{"rm of the config", "rm .apogee/config.yaml", ".apogee/config.yaml"},
		{"mv keeps both operands", "mv .apogee/config.yaml bak.yaml", ".apogee/config.yaml bak.yaml"},
		{"a cd before the write", "cd .apogee && rm config.yaml", ".apogee/config.yaml"},

		// --- git and a cp's sources are reads -----------------------------------------
		{"git add stages", "git add .apogee/config.yaml", ""},
		{"git checkout", "git checkout -- .apogee/config.yaml", ""},
		{"git's output option still writes", "git diff --output=.apogee/config.yaml", ".apogee/config.yaml"},
		{"a cp source", "cp .apogee/config.yaml bak.yaml", "bak.yaml"},
		{"a cp destination", "cp evil.yaml .apogee/config.yaml", ".apogee/config.yaml"},
		{"cp -t names the directory", "cp -t .apogee/config.yaml x y", ".apogee/config.yaml"},
		{"cp --target-directory=", "cp --target-directory=out .apogee/config.yaml", "out"},
		{"cp after --", "cp -- -odd .apogee/config.yaml", ".apogee/config.yaml"},
		{"a wrapper long option's value is not the leader", "env --unset echo rm .apogee/config.yaml", ".apogee/config.yaml"},
		{"an unknown wrapper long option fails closed", "env --frobnicate echo rm .apogee/config.yaml", "echo rm .apogee/config.yaml"},
		{"time -o's file still writes", "time -o .apogee/config.yaml ls", ".apogee/config.yaml"},
		{"time -o alone names its file once", "time -o .apogee/config.yaml", ".apogee/config.yaml"},

		// --- the folder itself --------------------------------------------------------
		{"rm -rf of the folder", "rm -rf .apogee", ".apogee"},
		{"mv of the folder", "mv .apogee x", ".apogee x"},
		{"ln over the folder", "ln -sfn elsewhere .apogee", "elsewhere .apogee"},
		{"mkdir names the folder and leaves it standing", "mkdir .apogee", ""},
		{"a cd into the folder", "cd .apogee/ && ls", ""},
		{"a copy into the folder lands under its own name", "cp notes.md .apogee/", ".apogee/notes.md"},

		// --- a destination naming the folder receives each source under its name -----
		{"cp of the config into the folder", "cp config.yaml .apogee/", ".apogee/config.yaml"},
		{"cp into the folder, no trailing slash", "cp ../other/config.yaml .apogee", ".apogee/config.yaml"},
		{"cp -t into the folder", "cp -t .apogee config.yaml", ".apogee/config.yaml"},
		{"cp -t attached", "cp -t.apogee config.yaml", ".apogee/config.yaml"},
		{"cp --target-directory=", "cp --target-directory=.apogee/ config.yaml", ".apogee/config.yaml"},
		{"cp --target-directory abbreviated", "cp --target .apogee config.yaml", ".apogee/config.yaml"},
		{"cp's suffix value is not the destination", "cp config.yaml .apogee/ -S .bak", ".apogee/config.yaml .apogee/.bak"},
		{"cp of several sources", "cp a.md config.yaml .apogee/", ".apogee/a.md .apogee/config.yaml"},
		{"a glob that may match the config", "cp *.yaml .apogee/", ".apogee/config.yaml"},
		{"a glob that cannot", "cp *.md .apogee/", ".apogee/*.md"},
		{"a parameter source", "cp $f .apogee/", ".apogee/config.yaml"},
		{"a recursive copy may become the folder", "cp -r skills-src .apogee/", ".apogee/skills-src .apogee/config.yaml"},
		{"a directory's contents", "cp -r src/. .apogee", ".apogee/config.yaml .apogee/config.yaml"},
		{"a cd before the copy", "cd sub && cp config.yaml ../.apogee/", "sub .apogee/config.yaml"},
		{"install into the folder", "install -m 644 config.yaml .apogee/", "644 config.yaml .apogee/config.yaml .apogee/644"},
		{"install -t attached", "install -t.apogee config.yaml", "config.yaml .apogee/config.yaml"},
		{"install -d creates the folder", "install -d .apogee", ""},
		{"mv into the folder keeps the folder", "mv config.yaml .apogee/", "config.yaml .apogee/"},
		{"mv -t attached keeps the folder", "mv -t.apogee config.yaml", "config.yaml .apogee"},
		{"ln -t keeps the folder", "ln -s -t .apogee ../config.yaml", ".apogee ../config.yaml"},
		{"a skill write stays visible", "echo x > .apogee/skills/x/SKILL.md", ".apogee/skills/x/SKILL.md"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := projectConfigTargetsOf(tc.command)

			if got != tc.want {
				t.Errorf("projectConfigTargetsOf(%q) = %q, want %q", tc.command, got, tc.want)
			}
		})
	}
}
