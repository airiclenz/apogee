package subprocess

import (
	"context"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitconfigkeys"
)

// credentialManagerOverride reads the operator's effective credential helper entries host-side —
// the input gitlogin.ConfinedEnv builds the Git Credential Manager override from — or returns nil
// when the helpers could not be read or the handle carries no reader at all. dir and environ are
// the child's own working directory and environment (cmd.Dir and cmd.Environ(), before anything
// is appended).
//
// The read is the handle's own reader (domain.Confinement.ReadGitConfig — every handle the Agent
// builds binds gitexec.Host.ChildConfigReader), with the child's dir and environ: Git Credential
// Manager is often configured in the system scope, which the hardened gitexec environment does
// not read. It runs on ctx with the handle stripped, so a reader that spawns through the funnel
// cannot confine it, and ctx's own deadline bounds it — a cancelled or failed read yields no
// helpers, and so no override. A handle without a reader runs no read: this package never starts
// a git of its own, so a spawn's environment never depends on a host git config nobody asked it
// to read.
func credentialManagerOverride(ctx context.Context, handle domain.Confinement, dir string, environ []string) []gitconfigkeys.CredentialHelper {
	read := handle.ReadGitConfig
	if read == nil {
		return nil
	}
	output, err := read(domain.WithoutConfinement(ctx), dir, environ, gitconfigkeys.CredentialHelperListArgs())
	if err != nil {
		return nil
	}
	return gitconfigkeys.ParseCredentialHelpers(output)
}
