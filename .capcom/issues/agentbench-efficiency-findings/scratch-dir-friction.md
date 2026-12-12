---
title: Throwaway checks hit the /tmp confinement block and the long scratch path, costing turns
status: parked
type: task
priority: 2
created: 2026-12-11T05:15:52Z
---

Confinement blocks `/tmp`. When apogee wants a throwaway check (a smoke program or a scratch
test), it tries `/tmp`, hits `blocked by workspace confinement`, and falls back to the session
scratch dir (`/home/bench/.apogee/scratch/<timestamp>-<id>/...`). It then often needs a
`mkdir -p` of a subdirectory, and the long path gets retyped or mistyped. On
`topo-sort-deterministic` rep 0, turns 9–13 were spent on this. Pi wrote its check to `/tmp`
in one `bash` heredoc. The prompt already names the scratch dir (`{{scratch}}`), so the model
is told about it and still reaches for `/tmp` first.

Options: map or allow `/tmp` inside the confinement box as an alias of the scratch dir; make
the prompt's scratch guidance stronger or shorter; give the scratch dir a short stable alias.

## Run 2 evidence (2026-12-12)

Small on the second benchmark run (the parent issue describes the setup): 7 events in 95 runs.
- 3 `/tmp` writes blocked by confinement (`cannot create /tmp/dbg.js: Permission denied [blocked
  by workspace confinement…]`).
- 3 refusals by the dangerous-action guard of `rm -rf` on an absolute path, 2 of them on paths
  inside the workspace (`/work/...`), which suggests the rule (`security/rules.go:117`) is wider
  than it needs to be.
- 1 new form: a mistyped scratch path (`…T202534Z` where the directory was `…T200534Z`) fell under
  the `~/.apogee` approval rule and was denied (`a terminal command naming ~/.apogee needs
  approval`).

**Parked:** small effect. Pull forward only when the owner decides to.
