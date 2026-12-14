---
title: A symlinked ~/.apogee lets a terminal command skip the control-plane guard by naming the target
status: done
type: bug
priority: 2
created: 2026-12-14T08:47:46Z
closed: 2026-12-14T11:31:37Z
reason: The write-apogee-control-plane look now matches every absolute spelling of ~/.apogee the host resolves (security.WithApogeeHomeSpellings, agent.apogeeHomeSpellings), and the session scratch dir is exempt under its resolved spelling too; covered by TestWithApogeeHomeSpellings* and TestControlPlaneLookFollowsASymlinkedHome.
---

When `~/.apogee` is a symlink to another directory, a terminal command that spells the
link's target runs without the `write-apogee-control-plane` forced approval, writes to
`config.yaml` included.

With `~/.apogee` linked to `/Users/<user>/<dir>/apogee`, the default dangerous-action
guard answers:

| command | outcome |
|---|---|
| `echo x > ~/.apogee/config.yaml` | forced approval |
| `echo x > /Users/<user>/<dir>/apogee/config.yaml` | allowed |

The rule in `internal/security/rules.go` matches only the text `<home>/.apogee`, and
`internal/security` reads no disk. The host would have to hand the guard the resolved
spelling, as the Project config rule does with `ProjectRootPaths.LinkedRoot` and
`FinalRoot`.

## Why

[ADR 0049](.capcom/knowledge/decisions/adr-0049.md) §4 puts a forced look on writes to the
control plane in every mode. Unconfined Auto has no other barrier. Keeping the home
directory in a linked dotfiles folder is a common setup.

## Acceptance

- A terminal write naming the link target of `~/.apogee` forces approval, as the `~/.apogee` spelling does.
- The session's own scratch dir stays exempt under both spellings.
- A test covers a symlinked home.
