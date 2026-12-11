package gitlogin

import "github.com/airiclenz/apogee/internal/gitconfigkeys"

// The environment variables a confined git child's login env sets.
const (
	gitAskpassVariable     = "GIT_ASKPASS"
	sshAskpassVariable     = "SSH_ASKPASS"
	terminalPromptVariable = "GIT_TERMINAL_PROMPT"
)

// Login is what a confined spawn's login env applied, for a caller's git login rendering.
type Login struct {
	// PromptOff reports that the env carries GIT_TERMINAL_PROMPT=0, which it does exactly when it
	// carries the Git Credential Manager override — the operator's effective git config named
	// such a helper. The empty askpass entries every confined spawn carries do not set it.
	PromptOff bool
}

// ConfinedEnv returns the "KEY=value" entries that make a confined git child ask no one for a
// login, given the operator's effective credential helper entries (in git's listing order; nil
// when they could not be read) and the environment the child inherits, and the [Login] saying
// what they applied. In order:
//
//   - the empty askpass entries ([askpassReset]), always;
//   - the config pairs that make git skip Git Credential Manager and keep every other helper
//     (gitconfigkeys.CredentialManagerOverride), when a helper names it;
//   - GIT_TERMINAL_PROMPT=0, only with that override, so git fails at once where a login would
//     otherwise prompt — Login.PromptOff is true exactly then.
//
// Git Credential Manager has to write outside the workspace (its own temp files, the OS
// credential store), so inside the box it cannot finish, and a confined git that asked it for a
// login would wait on it until the call's timeout. An inherited GIT_CONFIG_COUNT git would reject
// as bogus yields no override and so no prompt-off: every git the child starts already fails on
// it, and the override must not hide it.
//
// The entries are meant to be APPENDED to the child's environment, so they win os/exec's
// last-wins duplicate resolution over an inherited askpass, config count or prompt setting.
func ConfinedEnv(helpers []gitconfigkeys.CredentialHelper, environ []string) ([]string, Login) {
	env := askpassReset()
	override := gitconfigkeys.CredentialManagerOverride(helpers, environ)
	if override == nil {
		return env, Login{}
	}
	env = append(env, override...)
	return append(env, terminalPromptVariable+"=0"), Login{PromptOff: true}
}

// askpassReset returns the entries every confined spawn carries, whether or not Git Credential
// Manager is configured: GIT_ASKPASS and SSH_ASKPASS set to the empty string.
//
// An askpass program (an IDE's askpass script, a desktop passphrase dialog) runs inside the box
// like any other child, so it is denied its temp files or waits on a window the operator never
// sees, and the confined call waits with it until its timeout. git asks GIT_ASKPASS first, then
// core.askPass, then SSH_ASKPASS, and a set-but-empty GIT_ASKPASS ends that search with no
// program at all, so git falls through to its terminal prompt — which a confined POSIX run,
// started in a new session with no controlling terminal (internal/subprocess, session_unix.go),
// cannot open — and fails at once. SSH_ASKPASS is emptied too, for an ssh the child starts
// itself. The cost: a confined ssh, scp, rsync or git-over-ssh no longer asks a desktop askpass
// for a key passphrase, and a token-echo GIT_ASKPASS that answered a confined push no longer
// does.
func askpassReset() []string {
	return []string{gitAskpassVariable + "=", sshAskpassVariable + "="}
}
