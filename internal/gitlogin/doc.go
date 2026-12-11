// Package gitlogin owns the login env of a confined git child: the environment entries every
// confined spawn appends so a git it runs fails at once where it would otherwise wait on a login
// it cannot finish inside the box.
//
// [ConfinedEnv] builds those entries from the operator's effective credential helpers and the
// environment the child inherits: the empty askpass entries on every spawn, then — only when Git
// Credential Manager is configured — the config pairs that make git skip it
// (gitconfigkeys.CredentialManagerOverride) and GIT_TERMINAL_PROMPT=0. Its [Login] says whether
// that prompt-off was applied. internal/subprocess reads the helpers host-side and appends what
// ConfinedEnv returns (ConfinementHandoff); this package starts no git and reads no config of
// its own.
//
// [Login.Blocked] decides, from what the login env applied and an [Outcome] of the finished run,
// whether a failed run was a git login the box blocked; internal/tools renders the label the
// model reads from that verdict.
//
// The package is a leaf: it imports the standard library and internal/gitconfigkeys and nothing
// else — never internal/subprocess, internal/gitexec, internal/security or internal/tools.
package gitlogin
