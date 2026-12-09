# Plan: skills from `.claude/skills` and `.copilot/skills`; a clickable footer model

**Goal:** apogee also discovers skills in the project's `.claude/skills/` and `.copilot/skills/`, labelled by their folder, with every id offered once. A click on the footer's model segment opens the picker bare `/model` opens.

**Date:** 2026-12-09
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** dfe7d65f8

**Regression check (2026-12-09, dfe7d65f8):**
- 1: guard folded (writer's decision: no new anchors when the project base is the home folder; reviewer guards: repo-skills test, anchor-list tests, `use-project-skills` texts, narrowed `-race` Acceptance)
- 2: guard folded (writer's decision: labels and empty-catalog lines only where item 1 scans; real-Load test turns the gate on)
- 3: guard folded (writer's decision: two sequential Acceptance commands; `docs/manual/workflows.md` added)
- 4: recast (writer's decision: busy gate covers every hold taking the Agent, note `switching model waits until apogee is idle`); comment-sweep guard folded
- 5: guard folded (locate the model on the footer row, never `f.Find`)
- 6: guard folded (writer's decision: two sequential Acceptance commands; grep acceptance; `README.md` added)
- 4 (re-check): guard folded (comment sweep widened to `git segment`; adds `pointerShapeAt`'s chain doc in `pointershape.go` and the footerfit.go paragraph in `doc.go`, the latter named outright because its `git`/`segment` wrap across a line break)

**Sources:**
- `.capcom/issues/foreign-skill-folders.md`, `.capcom/issues/footer-model-click.md`
- ADR 0032 (home library wins every id collision; every displaced copy recorded), ADR 0096 (Project root), ADR 0098 §2 (the `.claude/skills` pointer files)
- `docs/manual/configuration.md` §Skills a repository ships; `layout.md` §The footer's upstream slot

**Ratified design calls** (owner, 2026-12-09):
- **Scope:** project folders only; `~/.claude/skills` and `~/.copilot/skills` are never scanned.
- **Anchor:** both folders hang off the Project root (Workspace when none), like `.apogee/skills`.
- **Priority:** `~/.apogee/skills` > `skills/` > `.apogee/skills` > `.claude/skills` > `.copilot/skills`.
- **Gate:** both are scanned only while `use-project-skills:` is on; no new key.
- **No duplicates:** an id is offered once (menu, autocomplete, model catalog); every losing copy, the `.claude/skills` pointer files included, is reported as shadowed in `/skills`.
- **Labels:** a skill from `.claude/skills` is labelled `claude`, from `.copilot/skills` `copilot`.
- **Mid-Turn model click:** while apogee is busy (a running Turn, a git action, a /bg launch) or a decision is pending, the click shows a note (`switching model waits until apogee is idle`) and opens nothing, like the git segment.

**Standing requirements:**
- skills: coding-standards
- This machine (Pi): never run `go test -race` over a whole package or pattern; narrow with `-run`, prefix `GOMEMLIMIT=2GiB`, never two test runs at once. Pass this on to every sub-agent.
- Model-facing tests script `internal/stubllm`; TUI claims go through `internal/tuitest` (`capcom know show adr-0062-amend-1118`).
- Bubble Tea v2: `tea.MouseClickMsg`, `tea.KeyPressMsg`; v1 names do not exist.
- Any deviation from item text lands as a dated NOTES line under the item.

**Out of scope:** home-level foreign folders; `.github/skills`; translating Claude Code or Copilot frontmatter keys (unknown keys stay ignored); removing this repo's `.claude/skills` pointers; a model click on the side panel.

## 1. skills: discover `.claude/skills` and `.copilot/skills` under the Project root — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the home guard reads the user's home folder itself (`os.UserHomeDir`, compared symlink-resolved through `internal/realpath`, new helper `isUserHome` in internal/skills/load.go) rather than through a new `Sources` field, so no host can forget to pass it; the guard test points HOME/USERPROFILE at a temp dir (not parallel)
NOTES (2026-12-09): consequential edit — internal/skills/provider_test.go: made necessary by use-project-skills now gating the foreign folders too (two comment/message texts said only the bare skills/ folder is gated)
NOTES (2026-12-09): cmd/apogee/wire_firing.go is unchanged: its comments name no skill folder list (only `use-project-skills`), so nothing there became false
NOTES (2026-12-09): besides widening the "workspace skills/ is the symlink" case, TestLoadAnchorSymlinkRefused and TestReadRootsRefuseARelocatedWorkspaceAnchor each gained two cases (`.claude/skills` and `.copilot` as an escaping symlink)

**What:**
**Goal:** with `UseProjectSkills` on, `skills.Load` discovers skills in `<project base>/.claude/skills` and `<project base>/.copilot/skills` (project base = Project root, else Workspace), ranked after `.apogee/skills` in that order; with it off neither is scanned. Both are fenced at the project base (a symlink escaping it is neither loaded nor mounted) and appear in `SourceDirs` and `ReadRoots`. A skill id present in several sources loads once; every other copy is a `ShadowedError` skip.
**Approach (assumed at the header base):** append two untrusted `skillAnchor`s (`base: projectSkillsBase(src)`, `rel: ".claude/skills"` / `".copilot/skills"`) in `sourceAnchors` after the `.apogee/skills` anchor, inside a `src.UseProjectSkills` check. `sourceDirs` and `readRoots` follow the anchors; `Catalog.set` already dedups by id. Update the `sourceAnchors` and `Sources.UseProjectSkills` doc comments, and every comment that lists the skill dirs (grep `\.apogee/skills` in `internal/skills/` and `cmd/apogee/wire_boot.go`, `cmd/apogee/wire_firing.go`).
`TestRepoReleaseSkillsLoad` must keep passing on this repo: assert no failed skips and that the only shadowed skips are `.claude/skills/release-apogee` and `.claude/skills/release-notes-apogee`, each shadowed by its `.apogee/skills` copy.
**Regression guard.** The two new anchors are never added when the project base is the user's home folder (the case projectroot.go resolves ProjectRoot to "" for a workspace that is the home folder, so the Workspace fallback would otherwise scan ~/.claude/skills and ~/.copilot/skills, which the owner ruled out); a test pins that a workspace equal to the home folder scans neither.
`TestRepoReleaseSkillsLoad` sets `UseProjectSkills: true`, drops its `err != nil` fatal and sorts skips by cause (`skills.FailedLines` empty; `errors.As` `ShadowedError` on exactly the two `.claude/skills` paths); its doc comment stops saying only `skills/` is gated. The anchor-list pins widen to include the two new anchors, in order: `TestReadRootsListADirThatDoesNotExist`, `TestShippedSourceIsNeverRenderedAsAHostPath` (len 3 → 5), and the "workspace skills/ is the symlink" case of `TestReadRootsRefuseARelocatedWorkspaceAnchor`.
Every text describing what `use-project-skills` gates names the new folders (`grep -rn 'bare skills/' internal/config cmd/apogee internal/skills`): the `/settings` Desc (`internal/config/registry.go`), the seeded template (`internal/config/defaults/config.yaml`), `internal/config/config.go`, `internal/config/options.go`.
**Files:** internal/skills/load.go, internal/skills/load_test.go, internal/skills/repo_skills_test.go, cmd/apogee/wire_boot.go, cmd/apogee/wire_firing.go, internal/config/registry.go, internal/config/defaults/config.yaml, internal/config/config.go, internal/config/options.go
**Read first:** internal/skills/load.go — sourceAnchors, projectSkillsBase, readRoots; internal/skills/catalog.go — Catalog.set; internal/skills/repo_skills_test.go — TestRepoReleaseSkillsLoad;
internal/skills/load_test.go — TestReadRootsListADirThatDoesNotExist; internal/config/files.go — resolveProjectRoot; internal/config/registry.go — use-project-skills row
**Tests:** each new folder loads a skill (also from a session in a subfolder of the Project root); gate off scans neither; one id in all five folders (home, `skills/`, `.apogee/skills`, `.claude/skills`, `.copilot/skills`) loads the home copy with four shadowed skips; `.claude` beats `.copilot`; a `.claude/skills` symlink out of the Project root is neither loaded nor in `ReadRoots`; `ReadRoots` names both folders; a workspace equal to the home folder (ProjectRoot "") holding both folders scans neither; `TestRepoReleaseSkillsLoad` with the gate on and the three anchor-list tests widened as the guard says.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Load|ReadRoots|SourceDirs|Repo|Shipped|Provider|Shadow' ./internal/skills/`; `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Skill|ReadRoots' ./cmd/apogee/`
**Commit:** `feat(skills): discover skills in the project's .claude/skills and .copilot/skills`

## 2. tui: label skills from the new folders `claude` and `copilot` — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the home-folder guard is a new `skillRoots.userHome` field (filled from os.UserHomeDir in Options.skillRoots) and `skillRoots.foreignBase`, compared symlink-resolved like the loader's unexported `isUserHome`, which the item's file list kept out of reach; the label check is a new helper `foreignSkillSource` called after the library check and ahead of both workspace checks.

**What:** Depends on item 1.
**Goal:** `/skills`, the `/` menu and autocomplete label a skill from `<project base>/.claude/skills` as `claude` and from `<project base>/.copilot/skills` as `copilot`; the empty-catalog report lists all five folders in increasing precedence, the two new ones marked `(only when use-project-skills is on)`.
**Approach (assumed at the header base):** in `internal/tui/skills.go` add two source-label constants beside the existing ones and two checks in `skillSource` (via `underSkillRoot` against `projectBase`), ahead of the generic `workspace` checks; extend `emptyCatalogLines`. `autocomplete.go` reads `skillSource` and needs no change unless a label switch there is exhaustive.
**Regression guard.** The empty-catalog report and skillSource name the two new folders only where item 1 scans them (never under the user's home folder). The real-`skills.Load` `/skills` test sets `UseProjectSkills: true` and a non-empty `ProjectRoot`: its sibling `TestSkillSourceLabelsProjectRootSkillsWorkspace` leaves the gate off, which would load no `.claude/skills` skill.
**Files:** internal/tui/skills.go, internal/tui/skill_test.go
**Read first:** internal/tui/skills.go — skillSource, emptyCatalogLines, skillRoots.projectBase, underSkillRoot; internal/tui/autocomplete.go — skillRow;
internal/tui/skill_test.go — TestSkillSourceNamesTheRootItCameFrom, TestSkillsCommandWithNoCatalog, TestSkillSourceLabelsProjectRootSkillsWorkspace
**Tests:** extend `TestSkillSourceNamesTheRootItCameFrom` / `TestSkillRowsDiscloseTheirSource` for both labels; `TestSkillsCommandWithNoCatalog` pins the five paths; a `/skills` report over a real `skills.Load` catalog with one skill in `.claude/skills` shows its row with `claude`; with the project base the user's home folder, neither the labels nor the empty-catalog report name the two new folders.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Skill' ./internal/tui/`
**Commit:** `feat(tui): label skills from .claude/skills and .copilot/skills by their folder`

## 3. docs: the two new skill folders — ✅ DONE (2026-12-09)

NOTES (2026-12-09): docs/manual/commands.md left unchanged — its `/skills` row names no sources ("where each came from"), so the Approach's "if it names sources" condition does not hold.
NOTES (2026-12-09): the label lists in configuration.md, layout.md and the glossary Note also name the pre-existing `shipped` label (and the glossary `elsewhere`), so each list is complete rather than naming only the two new labels.
NOTES (2026-12-09): docs/manual/building.md's release-apogee pointer paragraph stays true as written (apogee loads the canonical copy; the pointer now shows as shadowed), so it was not edited; the shadowing is recorded in configuration.md and adr-0032-amend-1209.
NOTES (2026-12-09): no CHANGELOG entry — the user-facing change is already covered by items 1 and 2's entries; this item only documents it.

**What:** Depends on items 1 and 2.
**Goal:** the manual, layout spec, glossary and ADR 0032 state the five skill folders, their order, the `use-project-skills:` gate and the `claude`/`copilot` labels.
**Approach (assumed at the header base):** rewrite `docs/manual/configuration.md` §Skills a repository ships (folder list, order, gate, fencing paragraph); update the `/skills` row in `docs/manual/commands.md` if it names sources; add the two labels to `layout.md`'s skill-row labels; update the glossary Note `skill` (`.capcom/knowledge/glossary/glossary-context/skill.md`); add the dated amendment `adr-0032-amend-1209` (`capcom know add --id adr-0032-amend-1209 --parent adr-0032`) recording the new order and the owner's calls, and name it on ADR 0032's Status line and reading-order list. Rule for stale prose: every doc sentence counting or listing the skill folders (`grep -rn '\.apogee/skills' docs layout.md .capcom/knowledge/glossary`).
**Regression guard.** Acceptance runs the two packages as two separate commands, one after the other (`GOMEMLIMIT=2GiB go test -count=1 -run 'Drift|Doc' ./cmd/apogee/` then the same for ./internal/tui/), never one multi-package go test. `docs/manual/workflows.md` §Recipes ("It lives where any skill does") lists the skill folders and falls under the stale-prose rule.
**Files:** docs/manual/configuration.md, docs/manual/commands.md, layout.md, .capcom/knowledge/glossary/glossary-context/skill.md, .capcom/knowledge/decisions/adr-0032.md, .capcom/knowledge/decisions/adr-0032/adr-0032-amend-1209.md, docs/manual/workflows.md
**Read first:** docs/manual/configuration.md — §Skills a repository ships; docs/manual/commands.md — /skills row; layout.md — "A skill row says where the skill came from"; .capcom/knowledge/glossary/glossary-context/skill.md;
.capcom/knowledge/decisions/adr-0032.md — Status line, reading order; docs/manual/workflows.md — recipe "lives where any skill does"; docs/manual/building.md — release-apogee pointer paragraph
**Closes:** foreign-skill-folders
**Tests:** none (docs).
**Acceptance:** `capcom check`; `GOMEMLIMIT=2GiB go test -count=1 -run 'Drift|Doc' ./cmd/apogee/`, then `GOMEMLIMIT=2GiB go test -count=1 -run 'Drift|Doc' ./internal/tui/`
**Commit:** `docs: document the .claude/skills and .copilot/skills skill folders`

## 4. tui: a click on the footer's model segment opens the model picker — ✅ DONE (2026-12-09)

**What:** Recast at the regression check (2026-12-09).
**Goal:** a left click on any painted cell of the footer's model segment, on whichever row it stands, opens what bare `/model` opens (launcher profiles when a launcher is wired, else the advertised models), or the note `/model` would print instead. While a hold takes the Agent (a running Turn, a git action, a /bg launch) or a decision is pending it prints `switching model waits until apogee is idle` and opens nothing; during a watch it flashes the watch refusal; with a profile load in flight it prints `actuationBlockNote()`. The click is not a hit (no pointer, no action) in the errored state, with a picker open, under the `/sessions` browser or the `/settings` pane, or where the footer shows no model span. The pointer shape over the segment is the click's own predicate.
**Approach (assumed at the header base):** add `footerModelSpan` beside `footerGitSpan` in `model.go` (loop rows, `m.footerRow(i, w).span(footerSegModel)`); in `mouse.go` add `footerModelHit` (gate as `footerGitHit` minus the GitActions check) and `handleFooterModelClick`, called after `handleFooterGitClick` in `handleMouseClick`; one opener in `picker.go` (`openModelPicker`: watch flash, busy note when `!m.commandRunnable` for `/model` or a decision is pending, `actuationBlockNote` when `m.actuation.inFlight`, else `runModelCommand(nil)`), with the note as a named constant beside `gitActionsBusyNote`'s pattern. Add `footerModelHit` to `pointerShapeAt`'s footer `||` and its doc comment.
**Regression guard.** The busy gate covers every hold that takes the Agent (a running Turn, a git action, a /bg launch — `!commandRunnable` for /model) and a pending decision, and the note reads `switching model waits until apogee is idle` (writer's call, 2026-12-09, within the owner's "note, like git" decision; update the header's "Mid-Turn model click" line to this wording).
Every comment naming the footer's click controls, their hit predicates or spans gains the model (`grep -n 'footerGitHit\|handleFooterGitClick\|footerGitSpan\|git segment' internal/tui/*.go`, non-test): `handleMouseClick`'s doc and its "two CHROME controls" comment in `mouse.go`, the predicate list in `doc.go`, `footerfit.go`'s two-readers paragraph, `footerRow`'s doc in `model.go`, `pointerShapeAt`'s chain doc in `pointershape.go` ("the footer's mode marker and its git segment"), and `doc.go`'s footerfit.go paragraph ("the pointer that addresses the mode marker and the git segment", wrapped so the grep misses it).
**Files:** internal/tui/model.go, internal/tui/mouse.go, internal/tui/picker.go, internal/tui/pointershape.go, internal/tui/mouse_test.go, internal/tui/pointershape_test.go, internal/tui/doc.go, internal/tui/footerfit.go
**Read first:** internal/tui/mouse.go — handleMouseClick, handleFooterGitClick, footerGitHit; internal/tui/model.go — footerGitSpan; internal/tui/picker.go — runModelCommand;
internal/tui/engineholds.go — engineHolds.commandRunnable; internal/tui/pointershape.go — pointerShapeAt; internal/tui/mouse_test.go — TestClickOnTheFooterGitSegmentOpensTheGitActionsPicker
**Tests:** in `mouse_test.go`, modelled on the git-segment tests: click opens `pickerModel` (two models advertised, `seededPicker`) and `pickerLoad` (`fakeLauncherHost`); click on a cut (`…`) model still opens; a layout with no `model` row names nothing; busy (a running Turn, and a git action with no Turn), pending-approval, watch and actuation clicks give their note/flash and open nothing; errored/picker-open/settings clicks are not hits; pointer shape agrees in each case.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Footer|PointerShape|Picker' ./internal/tui/`
**Commit:** `feat(tui): open the model picker from a click on the footer's model`

## 5. e2e: the footer model click, driven — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the advertised case's home names no model hint (upstreamHome without one), so the footer reads "connecting…" until the first beat binds the first advertised model — the same fold that hands the picker its rows — and the click waits on the bound model on the footer row, so it never lands before the list has arrived
NOTES (2026-12-09): the stubs are scripted inline (stubllm.Script, as e2e_copy_test.go does) rather than as testdata YAML fixtures; the launcher case passes the one stub as both of installFakeLauncher's servers, since no profile is ever loaded

**What:** Depends on item 4.
**Goal:** driven tests show a click on the footer model segment opening the launcher-profile picker and the advertised-model picker, and a mid-Turn click printing the busy note.
**Approach (assumed at the header base):** a new `cmd/apogee/e2e_footer_model_test.go`: find the model text with `f.Find` on the `footerUpstream` row (`footerRowIndex`), `click(drv, x, y)`, `drv.WaitText(modelPaneMarker)`. Launcher case via `installFakeLauncher` (not `t.Parallel`); advertised case with a stub advertising two models; busy case holds a stub reply open while clicking.
**Regression guard.** Locate the model's column on the footer row itself: walk `f.StyleRuns(footerRowIndex(f, footerUpstream))` (`Run.X` plus the prefix's cell width) or scan `f.Cell` along that row; never `f.Find` for the model text (overriding the Approach) — the start-up box paints the same model above (`internal/tui/startupbox.go`), and `Find` answers the first row holding it.
**Files:** cmd/apogee/e2e_footer_model_test.go
**Read first:** cmd/apogee/e2e_gitstatus_test.go — runGitActionFromTheFooter; cmd/apogee/e2e_hostile_test.go — footerRowIndex, footerUpstream, assertModelSegmentIsNotRed;
cmd/apogee/e2e_livestate_test.go — installFakeLauncher, modelPaneMarker; cmd/apogee/e2e_popups_test.go — click; internal/tuitest/frame.go — Frame.StyleRuns
**Tests:** the three cases above.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestE2EFooterModel' ./cmd/apogee/`
**Commit:** `test(e2e): drive the footer model click`

## 6. docs: the clickable model segment — ✅ DONE (2026-12-09)

NOTES (2026-12-09): no CHANGELOG entry — item 4's sidecar already carries the user-facing entry for the model click; this item only documents it.
NOTES (2026-12-09): layout.md's "While you watch" paragraph also gains the model segment (it names the git segment's click during a watch), per the stale-prose rule's grep.

**What:** Depends on item 4.
**Goal:** `layout.md` and `docs/manual/commands.md` name the model segment as a click target beside the mode marker and git segment, with its mid-Turn note.
**Approach (assumed at the header base):** `layout.md`: the pointer table rows naming the mode marker and git segment, and the model's "**What it carries.**" paragraph under §The footer's upstream slot gain the click. `docs/manual/commands.md`: the intro paragraph on footer clicks and the `/model` row. Rule: every sentence listing the footer's click targets (`grep -rn 'git segment' layout.md docs/manual`).
**Regression guard.** Acceptance runs the two packages as two separate commands, one after the other (`GOMEMLIMIT=2GiB go test -count=1 -run 'Drift|Doc' ./cmd/apogee/` then the same for ./internal/tui/), never one multi-package go test. No Drift/Doc test reads the click sentences, so Acceptance adds a grep that shows them. The stale-prose rule's grep widens to `layout.md docs/manual docs/layout README.md`: `README.md`'s "Mouse everywhere" bullet names the clickable footer controls.
**Files:** layout.md, docs/manual/commands.md, README.md
**Read first:** layout.md — the mouse table (approval/ask prompt row; pointer-shape row), §The footer's upstream slot "What it carries", §While you watch, git actions picker paragraph;
docs/manual/commands.md — mode-marker click paragraph, `/model` row, `/git` row; README.md — "Mouse everywhere" bullet
**Closes:** footer-model-click
**Tests:** none (docs).
**Acceptance:** `GOMEMLIMIT=2GiB go test -count=1 -run 'Drift|Doc' ./cmd/apogee/`, then `GOMEMLIMIT=2GiB go test -count=1 -run 'Drift|Doc' ./internal/tui/`; `grep -n 'model segment' layout.md docs/manual/commands.md` shows a sentence naming the model segment as a click target in each file.
**Commit:** `docs: the footer's model segment opens the model picker`
