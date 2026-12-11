---
title: A git network call in confinement hangs until timeout when the credential helper cannot write
status: done
type: bug
priority: 2
plan: 2026-12-10 - 01 - confined-call-escalation-plan
created: 2026-12-03T16:39:31Z
closed: 2026-12-11T21:03:02Z
reason: "Verified 2026-12-11 on macOS with Git Credential Manager (Azure DevOps HTTPS remote, Auto mode, confined): the model asked for Escalation, the user approved, and git push ran unconfined and succeeded (f74af8b..768ada9). The fail-fast line is pinned by TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager and TestTerminal_ConfinedGitSkipsTheAskpassProgram, not hand-run: the model escalated without a confined attempt first."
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
- 2026-12-10 Airic Lenz: 2026-12-10 Seen again after the fix, session 20261209T195605Z-51d963a6 (claude-opus-5.5, Azure DevOps HTTPS remote, apogee v0.38.0+5873 which includes the fix). (1) The GCM override left NO helper: the global config lists osxkeychain, then an empty credential.helper reset, then GCM; replaying all minus GCM ends on the reset. (2) git then fell back to GIT_ASKPASS = VS Code's askpass.sh (apogee ran in a VS Code terminal). Its first line is a bare `mktemp`. (3) macOS mktemp with no template ignores TMPDIR and always uses the confstr user temp dir /var/folders/.../T, so the sandbox denied it (`mktemp: mkstemp failed ... Operation not permitted`); apogee's TMPDIR seeding and the model's own export TMPDIR could not help. (4) Two calls were stopped on the denial; the third (GIT_TERMINAL_PROMPT=0, output piped to tail) ran to the 60 s timeout with no login hint, likely because askpass.sh then runs `cat` with an empty file name and reads stdin. GIT_TERMINAL_PROMPT=0 does not stop an askpass program. (5) The same workspace pushed fine from VS Code Copilot, which runs unsandboxed. Owner direction: a confined push/pull/fetch should SUCCEED, not just fail fast; switching confinement off is not the wanted answer.
- 2026-12-10 Airic Lenz: 2026-12-10 Owner decision: HOLD plan '2026-12-10 - 00 - confined-git-sync-tool-plan' (not executed). The same failure hit pac (session 20261210T084123Z-1500e5da: MSAL lock file under ~/Library/Application Support/Microsoft/PowerAppsCli denied), so the fix must be general, not git-only. Direction: (1) in Auto, the model may ask to run ONE terminal call outside confinement and the user approves it (as Ask-before already runs approved calls unconfined); (2) existing allow rules (e.g. allow: git push, allow: pac env) can pre-answer that request, so it also works headless. Needs a new ADR superseding adr-0012-amend-0721 (c)/(d). Keep from the held plan: items 1-2 (keep non-GCM helpers; no askpass in confined git), the login hint pointing at the new path, and the repo-local transport-trust guard for unconfined git.
- 2026-12-10 Airic Lenz: 2026-12-10: direction settled by ADR 0113 (per-call Escalation). The askpass fix (GIT_ASKPASS= and SSH_ASKPASS= for every confined spawn) and the GCM-reset fix carry over from the held plan into the escalation plan; adr-0056-amend-1210 records the askpass change and the new login label.
- 2026-12-10 Airic Lenz: Plan 2026-12-10 - 01 - confined-call-escalation-plan (archived at eddf21b48, items 1, 2, 8 + escalation 3-7, 9-10): GCM-only reset keeps non-GCM helpers, confined spawns get GIT_ASKPASS= and SSH_ASKPASS= (TestTerminal_ConfinedGitSkipsTheAskpassProgram pins the fast failure), login label names escalation, and an escalated push runs unconfined. Left open: the first acceptance line (a real macOS + GCM run ends in seconds) is still the owner's hand check, out of the plan's scope.
- 2026-12-11 Airic Lenz: Build check: the footer's confined word printed in the success tone, a change that landed 2026-12-11 (tail-paint-bg-launch-footer-tone plan), so the Mac run used a binary at or past that work, which includes ADR 0113 Escalation.
