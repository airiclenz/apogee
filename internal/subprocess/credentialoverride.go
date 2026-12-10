package subprocess

import (
	"context"
	"errors"
	"os/exec"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitconfigkeys"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
)

// credentialManagerOverride returns the environment entries that make a confined child's git
// skip Git Credential Manager (gitconfigkeys.CredentialManagerOverride), or nil when the
// operator's effective git config names no such helper or the helpers could not be read.
//
// Git Credential Manager has to write outside the workspace (its own temp files, the OS
// credential store), so inside the box it cannot finish, and a confined git that asked it for a
// login can wait on it until the call's timeout. With the override git skips it, keeps every
// other helper, and with GIT_TERMINAL_PROMPT=0 fails at once where a login would otherwise
// prompt. No askpass program answers either: every confined spawn also carries [askpassReset],
// with or without this override.
//
// The helpers are read host-side, with the child's own working directory and environment (cmd.Dir
// and cmd.Environ(), before anything is appended): Git Credential Manager is often configured in
// the system scope, which the hardened gitexec environment does not read. The read runs on ctx
// with the handle stripped, so a reader that spawns through the funnel cannot confine it, and
// ctx's own deadline bounds it — a cancelled or failed read yields no override.
func credentialManagerOverride(ctx context.Context, handle domain.Confinement, cmd *exec.Cmd) []string {
	read := handle.ReadGitConfig
	if read == nil {
		read = hostGitConfigReader(handle.Box)
	}
	environ := cmd.Environ()
	output, err := read(domain.WithoutConfinement(ctx), cmd.Dir, environ, gitconfigkeys.CredentialHelperListArgs())
	if err != nil {
		return nil
	}
	return gitconfigkeys.CredentialManagerOverride(gitconfigkeys.ParseCredentialHelpers(output), environ)
}

// askpassReset returns the environment entries every confined spawn carries, whether or not Git
// Credential Manager is configured: GIT_ASKPASS and SSH_ASKPASS set to the empty string.
//
// An askpass program (an IDE's askpass script, a desktop passphrase dialog) runs inside the box
// like any other child, so it is denied its temp files or waits on a window the operator never
// sees, and the confined call waits with it until its timeout. git asks GIT_ASKPASS first, then
// core.askPass, then SSH_ASKPASS, and a set-but-empty GIT_ASKPASS ends that search with no
// program at all, so git falls through to its terminal prompt — which a confined POSIX run,
// started in a new session with no controlling terminal (session_unix.go), cannot open — and
// fails at once. SSH_ASKPASS is emptied too, for an ssh the child starts itself. The cost: a confined ssh, scp, rsync or
// git-over-ssh no longer asks a desktop askpass for a key passphrase, and a token-echo
// GIT_ASKPASS that answered a confined push no longer does.
//
// The entries are meant to be APPENDED to the child's environment, so they win os/exec's
// last-wins duplicate resolution over an inherited askpass.
func askpassReset() []string {
	return []string{gitAskpassVariable + "=", sshAskpassVariable + "="}
}

// The askpass variables [askpassReset] empties.
const (
	gitAskpassVariable = "GIT_ASKPASS"
	sshAskpassVariable = "SSH_ASKPASS"
)

// hostGitConfigReader is the reader a handle without its own uses: git resolved on apogee's PATH
// and fenced against the box exactly as gitexec.Host.Resolve fences it (security.ResolveProgram),
// then run directly through os/exec — never through the funnel, so the read is neither confined
// nor counted as the model's command. A git the resolution cannot find or refuses is no read at
// all, so a host without git starts no extra process. What git prints is held to
// MaxSubprocessOutputBytes, like every other output this package captures — a listing that
// overran it is no read either, since a cut-off list cannot be replayed faithfully.
func hostGitConfigReader(box domain.ConfinementBox) domain.GitConfigReader {
	return func(ctx context.Context, dir string, environ []string, args []string) ([]byte, error) {
		git, err := security.ResolveProgram(nil, "git", box.WorkspaceRoot, &box)
		if err != nil {
			return nil, err
		}
		stdout := CappedBuffer{Limit: MaxSubprocessOutputBytes}
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Dir = dir
		cmd.Env = environ
		cmd.Stdout = &stdout
		cmd.WaitDelay = platform.ProcessWaitDelay
		if err := cmd.Run(); err != nil {
			return nil, err
		}
		if stdout.Overran() {
			return nil, errors.New("git config listing overran the output cap")
		}
		return []byte(stdout.String()), nil
	}
}
