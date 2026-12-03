---
title: A git network call in confinement hangs until timeout when the credential helper cannot write
status: open
type: bug
priority: 2
plan: 2026-12-03 - 00 - git-config-read-and-confined-auth-plan.md
created: 2026-12-03T16:39:31Z
---

In a confined `terminal` call on macOS, a git command that needs a login to the remote
(`git ls-remote`, `git push`) never fails fast: it hangs until the call's timeout ends it.

Observed 2026-12-03 in session `20261203T161541Z-f7b2e83a` (model `z-ai/glm-5.3-flash`, workspace on an
Azure DevOps remote over HTTPS). The operator's credential helper is Git Credential Manager
(`git config --global credential.helper` = `/usr/local/share/gcm-core/git-credential-manager`).
Four network calls each ran until the timeout (60–135 s); together they took ~6m50s of an 11-minute
session. The output of the last ones shows why:

    fatal: Could not get access to the shared lock file.
    fatal: Access to the path '/Users/<user>/.local/.IdentityService/msal.cache.lockfile' is denied.
    mktemp: mkstemp failed on /var/folders/.../T/tmp.XXXX: Operation not permitted
    Missing or invalid credentials.
    Missing pipe

The sandbox allows writes only inside the workspace. GCM must write its MSAL cache lock under
`~/.local/.IdentityService` and a temp file under `$TMPDIR`. Both are denied, GCM does not exit, and
git waits on it. `GIT_TERMINAL_PROMPT=0` (which the agent set) does not stop GCM.

Two more things made it worse:
- The first call sent stderr to `/dev/null`, so the result said only "command timed out", with no
  confinement hint. The agent retried the same call twice before the hint appeared.
- Even with the hint, nothing tells the agent that a push can never succeed inside confinement, so
  it tried the push too.

Not in scope: apogee's own host-side git actions (ADR 0108), which run the operator's credential
helpers on purpose.

## Why

The push could never work, yet it cost minutes per try. On a slow box with a slow model this is the
largest single waste in a session, and the model learns nothing from "timed out".

## Acceptance

- A confined `git ls-remote` or `git push` whose credential helper is refused by the sandbox ends in seconds, not at the call's timeout, on macOS with Git Credential Manager.
- The result tells the model that the call failed because confinement blocks the credential helper, and that it cannot succeed inside confinement, also when the command sends stderr to /dev/null.
- A test reproduces a credential helper that blocks on a refused write and asserts the fast failure and the message.

## Log

- 2026-12-03 Airic Lenz: Fix landed via plan 2026-12-03 - 00 - git-config-read-and-confined-auth-plan (archived at 6ef3ad5eb, items 2-6): confined children skip Git Credential Manager, git network verbs recognised, login label shown to the model, TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager pins the fast failure. Left open: the first acceptance line (a real macOS + GCM run ends in seconds) is the owner's hand check, out of the plan's scope.
