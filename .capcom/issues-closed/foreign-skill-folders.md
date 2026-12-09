---
title: Load skills from .claude/skills and .copilot/skills as well
status: done
type: task
priority: 3
plan: 2026-12-09 - 01 - skill-folders-and-footer-model-click-plan.md
created: 2026-12-09T16:26:36Z
closed: 2026-12-09T18:02:40Z
reason: "Resolved by plan '2026-12-09 - 01 - skill-folders-and-footer-model-click-plan' items 1-3 (archived at 7077ef21b): .claude/skills and .copilot/skills discovered under the Project root behind use-project-skills, labelled claude/copilot, deduped by id with shadowed copies in /skills, fenced and mounted read-only, documented."
---

apogee looks for skills (folders holding a `SKILL.md`) in only three places, from highest priority to lowest: `~/.apogee/skills/`, the workspace's bare `skills/` (when `use-project-skills:` is on) and `<project root>/.apogee/skills/` (`sourceAnchors`, `internal/skills/load.go`). Skills that a repository or the user already keep for Claude Code (`.claude/skills/`) or GitHub Copilot (`.copilot/skills/`) do not appear in apogee. To use them, the user has to copy them or point to them from `.apogee/skills/`, as this repo does the other way round for Claude Code.

Wanted: apogee also loads skills from the workspace's `.claude/skills/` and `.copilot/skills/`. Workspace only, decided by the owner (2026-12-09): the home-folder copies (`~/.claude/skills`, `~/.copilot/skills`) are out of scope.

**No duplicates (owner, 2026-12-09).** A skill defined in more than one folder (any mix of `~/.apogee/skills`, `skills/`, `.apogee/skills/`, `.claude/skills/` and `.copilot/skills/`) is offered once: one entry in the `/` menu, the autocomplete and the model's skill catalog. Only the highest-priority copy is offered. The others are listed only in `/skills`, as shadowed. Today `Catalog.set` keeps the first copy by id; the new folders must go through it too, not around it.

Open design questions:

- **Anchor.** Whether the folders hang off the Workspace (like the bare `skills/`) or off the Project root (like `.apogee/skills`, so a session started in a subfolder still finds them).
- **Priority.** Where the new folders sit among the workspace ones (`skills/`, `.apogee/skills/`). ADR 0032 still binds: the user's own `~/.apogee/skills` wins every id collision, and a repository may add a new id but never replace one silently.
- **Trust and gating.** These folders are prompt text written by someone else, the same as the bare `skills/`. Whether they sit behind `use-project-skills:` or a setting of their own needs a decision. Either way they must get the same fencing as today: mounted read-only by resolved real path, and a symlink pointing out of the project root is neither loaded nor mounted.
- **Format drift.** A Claude Code or Copilot `SKILL.md` may use frontmatter keys apogee does not know, or lack ones it requires. It should load, or be reported as skipped in `/skills`, never fail silently.

Touches: `internal/skills/load.go` (`sourceAnchors`, `sourceDirs`), the read mounts in `cmd/apogee/wire_config.go`, the `/skills` source labels in `internal/tui/skills.go` (`skillSource`, `underSkillRoot`, the source list), the protected-path rules in `internal/security/rules.go`, and `docs/manual/configuration.md` §"Skills a repository ships".

## Why

Users and repositories already keep skills for Claude Code and Copilot; apogee should pick them up without copying or pointer files.

## Acceptance

- A skill in each new folder appears in the / menu and in /skills, labelled with the folder it came from
- A skill present in two or more folders, home included, is offered once in the `/` menu, the autocomplete and the model's catalog; a test covers a copy in each folder
- ~/.apogee/skills still wins every id collision (ADR 0032); a displaced copy is shown as shadowed in /skills
- The new folders are mounted read-only, and a symlink pointing out of its fence is neither loaded nor mounted (tests cover both)
- docs/manual/configuration.md lists the new folders, their priority and any setting that gates them
