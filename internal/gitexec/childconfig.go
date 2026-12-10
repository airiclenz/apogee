package gitexec

import (
	"context"
	"errors"
	"os/exec"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// ChildConfigReader returns the host-side git config read a confined spawn runs before its child
// starts, to learn what that child's own git would see (domain.Confinement.ReadGitConfig).
//
// git is resolved with the Host's Look and fenced against box exactly as [Host.Resolve] fences
// it (security.ResolveProgram with the box's workspace root), so a git the model could have
// written is never run; a git the resolution cannot find or refuses is no read at all, and a host
// without git starts no extra process.
//
// It is the package's one deliberate unhardened read. The child's git reads the operator's full
// config — the system scope included, where Git Credential Manager is often configured — so the
// read must too: git runs directly through os/exec with the caller's environ as its WHOLE
// environment, never through the Host's launchers, whose [SafeEnv] and GIT_CONFIG_NOSYSTEM would
// hide that scope. It is apogee's own read, never the model's command: it is neither confined nor
// counted. What git prints is held to subprocess.MaxSubprocessOutputBytes, and a listing that
// overran it is no read either, since a cut-off list cannot be replayed faithfully.
func (h Host) ChildConfigReader(box domain.ConfinementBox) domain.GitConfigReader {
	return func(ctx context.Context, dir string, environ []string, args []string) ([]byte, error) {
		git, err := security.ResolveProgram(h.Look, "git", box.WorkspaceRoot, &box)
		if err != nil {
			return nil, err
		}
		stdout := subprocess.CappedBuffer{Limit: subprocess.MaxSubprocessOutputBytes}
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
