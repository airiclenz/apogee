# Side panel context gauge: painted track, full width, coloured by type — plan

**Goal:** the usage section of the side panel draws its context bar on a row of its own, as wide as the panel's text, over a painted track, and colours the filled part by what fills the window: system, tools, history. The status line's gauge and `/usage` stay exactly as they are.
**Date:** 2026-12-28
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** e191a856e
**Closes:** context-gauge-paint-width

**Sources:**
- Issue `context-gauge-paint-width`; spec `docs/layout/side-panel-layout.md` (the `usage` row of the section table)
- ADR 0110 (decision 13: "the context-fill bar and what fills it (system, tools, history)"); ADR 0040 with `adr-0040-amend-1105`, `adr-0040-amend-1105c`

**Ratified design calls** (owner, 2026-12-28; they stand in for the grill the issue asks for):
- **Layout:** the figures keep their row; the bar gets the next row, as wide as the row's text room.
- **Types:** system, tools, history, from the figures the section already has. No engine change.
- **Colours:** history keeps the `gauge` role; two new scheme roles, `gauge-system` and `gauge-tools`. The words `sys`, `tools`, `hist` in the split row wear the same colours, as a legend.
- **Scope:** side panel only.

**Derived calls** (writer, from the constraints):
- **Values:** dark `gauge-system` `#ffb454`, `gauge-tools` `#2ec4b6`; light `#a84300`, `#0f766e`. Checked for contrast against the track and for separation under simulated red-green-weak vision.
- **Width:** no maximum; under 10 cells of room the bar row is left out and the figures stay.
- **Track:** the `chrome` role, as in the status line. This supersedes the "no background" call for the panel's bar in `docs/plans/archived/2026-11-09 - 04 - side-panel-visual-alignment-plan.md`.
- **Order and rounding:** system, tools, history from the left. The fill's right end keeps eighth-cell steps; borders between types fall on whole cells.

**Standing requirements:**
- skills: coding-standards
- The status line's gauge stays byte-identical to the base's.
- Tests run one package and one `-run` pattern at a time; TUI claims go through a painted frame.

**Out of scope:**
- The status line's gauge, `/usage`, the sub-agent rows' fill figure.
- Splitting history further, any new Event or engine figure.
- The usage section's 50% live threshold.

**Regression check (2026-12-28, e191a856e):**
- 2: guard folded (overflow row, status bar cells pinned by a test, width comparison, comment grep).
- 4: guard folded (Acceptance checks the Status line and the reading order separately).

## 1. Add the `gauge-system` and `gauge-tools` scheme roles — ✅ DONE (2026-12-28)

**What:**
**Goal:** A colour scheme has the roles `gauge-system` and `gauge-tools`; both built-in schemes state them with the header's values, a scheme file that omits them inherits `dark`'s, and the theme carries an ink style for each.
**Approach (assumed at the header base):**
- Add `GaugeSystem` and `GaugeTools` to `scheme.Scheme` directly after `Gauge`, and the keys after `gauge:` in both scheme files, each with a comment saying what it colours. Reword `gauge`'s comments: it is the status line's bar and the panel's history share.
- `newTheme` gains `gaugeSystem` and `gaugeTools`, foreground only, beside `gaugeFill`.
- New built-in test: in every built-in scheme `gauge`, `gauge-system`, `gauge-tools` and `chrome` (the track) are pairwise different.
- The role count goes from 30 to 32. Update every place that states it as current: find them with `grep -rnE '\b30\b.*(role|key|of them)|(role|key).*\b30\b' internal layout.md docs/manual .capcom/knowledge/glossary`. Decision records and `CHANGELOG.md` keep their old counts (item 4 records the new one).

**Files:** `internal/scheme/scheme.go`, `internal/scheme/schemes/dark.yaml`, `internal/scheme/schemes/light.yaml`, `internal/scheme/scheme_test.go`, `internal/scheme/builtins_test.go`, `internal/tui/theme.go`, `internal/tui/theme_test.go`, `layout.md`, `.capcom/knowledge/glossary/glossary-safety/color-scheme.md`
**Read first:** internal/scheme/scheme.go — Scheme, roleKeys, RoleNames; internal/scheme/scheme_test.go — roleTable, wantRoleCount in TestRoleTableCoversEveryRole, TestParseOmittedFooterAccentInheritsDark; internal/scheme/builtins_test.go — builtinScheme, TestBuiltinSchemesKeepFooterAccentDistinct; internal/tui/theme.go — newTheme, gaugeFill, gaugeTrack; internal/tui/theme_test.go — TestNewThemeTakesItsColoursFromTheScheme; internal/config/config.go — footerColorRoles; layout.md — "What colour means everywhere below"

**Tests:** `TestRoleTableCoversEveryRole` at 32; a test that a scheme file omitting both keys inherits `dark`'s without a warning; the new distinctness test; both styles sampled in `TestNewThemeTakesItsColoursFromTheScheme`.

**Acceptance:**
- `go test -count=1 ./internal/scheme/`
- `go test -count=1 -run 'Theme|Scheme' ./internal/tui/`
- `go vet ./internal/scheme/ ./internal/tui/`

**Commit:** `feat(scheme): add the gauge-system and gauge-tools roles`

## 2. Give the panel's context bar its own full-width row and a painted track — ✅ DONE (2026-12-28)

NOTES (2026-12-28): `TestSidePanelUsageBarPaintsNoBackground` is replaced by `TestSidePanelUsageBarPaintsItsTrack`; the status line's new painted-frame test is `TestStatusLineGaugePaintsItsGroove` (in model_test.go), run green on the base tree before `paintGaugeBar` changed.
NOTES (2026-12-28): the `squeezedPanelModel` test comment said the sections need "one row more" than the column has; it now says "more rows" and counts the usage section at 4 rows. Its assertions are unchanged.

**What:** Fixes the defect in issue `context-gauge-paint-width`: the empty part of the panel's bar is unpainted, so the bar has no visible length.
**Regression guard.** The bar's row counts as a body row in the overflow: the usage section needs one row more than before, or it folds to its header (`○ Usage (62%)`). The bar row is not dropped to save the section; say so in the spec's `usage` row and pin it with a test.
The status line's bar cells get a painted-frame test whose name contains `Gauge`, green on the base tree before `paintGaugeBar` changes; item 3 keeps it unchanged. Today's tests pass with those cells recoloured.
**Goal:** In the side panel's usage section the figures (`20k/32k 62%`, `~` before an estimate) stand alone on their row and the bar fills the whole text room of the next row, every empty cell and the partial cell's paper painted in the scheme's `chrome`. With fewer than 10 cells of room there is no bar row. The status line's gauge keeps its colours: the fill in `gauge` ink on `surface`, the partial cell in `gauge` on `chrome`, the track `chrome`.
**Approach (assumed at the header base):**
- `paintGaugeBar` stays the one painter for both surfaces and takes its width as an argument; `renderGaugeBar` passes `gaugeWidth`.
- `renderGaugeInk` goes. Its replacement for the panel paints full cells as ink with no background, the partial cell on `chrome`, the empty rest with `gaugeTrack`.
- `panelUsageRows` appends two rows, figures then bar. The bar's width is `panelTextRoomIn` for the row's lead, so it follows a drag of the separator and `/panel width`. `gaugeWidth` is also the bar's minimum.
- Correct every comment that says the panel's bar has no background or shares the figures' row: `grep -rnE 'no background|figures then bar|ink alone|renderGaugeInk|bar after it|with the bar|and the bar' internal/tui`. The rule is the scope, not the hits: most of them are about other bars.
- Spec and manual: the `usage` row of the section table in `docs/layout/side-panel-layout.md`, its frame sketch (the bar on its own row, at the painted width), and the `usage` row in `docs/manual/configuration.md`.

**Files:** `internal/tui/model.go`, `internal/tui/sidepanel.go`, `internal/tui/sidepanel_test.go`, `internal/tui/model_test.go`, `docs/layout/side-panel-layout.md`, `docs/manual/configuration.md`
**Read first:** internal/tui/model.go — paintGaugeBar, renderGaugeBar, renderGaugeInk, gaugeWidth; internal/tui/sidepanel.go — panelUsageRows, panelFillRow, panelTextRoomIn, panelRow; internal/tui/panelframe.go — panelUsageKey; internal/tui/sidepanel_test.go — panelModel, panelUsageReading, panelRowY, columnText, TestSidePanelUsageBarPaintsNoBackground; internal/tui/background_test.go — paintedFrame, TestBottomChromePaintsOneBackground; internal/tui/boxdraw.go — sealRowEdges (track reaches the window edge at width 24)

**Tests:**
- `TestSidePanelUsageBarPaintsNoBackground` becomes its opposite, in dark and light: on a painted frame the bar row runs the full text room and each empty cell and the partial cell carry `chrome`.
- The bar is exactly `panelTextRoom(lead, "")` cells wide at every width tried, among them 24, 30, 44 and 54 (below 30 the text room does not grow with the panel, because the chrome yields first); at `MinSidePanelWidth` it is still drawn whole. A direct call with 9 cells of room gives no bar row.
- Re-pin `TestSidePanelPaintsEachSection`, `TestSidePanelUsageHeaderClampsOverfullFill`, `TestSidePanelUsageRowsSpeakUsageWords` and `TestSidePanelUsageFillRowKeepsFiguresOnANarrowColumn` to the new rows.
- Overflow, with `columnText`: a usage section with figures, split, tokens and cached share paints whole in 7 rows and folds to its header alone in 6.
- The status line's gauge on a painted frame, in dark and light: fill ink `gauge` on `surface`, partial cell `gauge` on `chrome`, track `chrome`.
- `TestContextGaugeBarRendering` and `TestBottomChromePaintsOneBackground` pass unchanged.

**Acceptance:**
- `go test -count=1 -run 'SidePanel|Panel' ./internal/tui/`
- `go test -count=1 -run 'Gauge|BottomChrome' ./internal/tui/`
- `go vet ./internal/tui/`

**Commit:** `fix(tui): paint the side panel's context bar at full width over a track`

## 3. Colour the panel's context bar by system, tools and history — ✅ DONE (2026-12-28)

NOTES (2026-12-28): the manual's colour-scheme section names no gauge role, so the two new roles are not added there; only the `usage` row changed.

**What:** Depends on items 1 and 2.
**Goal:** Where the usage section has a split, the filled part of the panel's bar is divided into system (`gauge-system`), tools (`gauge-tools`) and history (`gauge`) from the left, in proportion to the figures the split row states, and the words `sys`, `tools` and `hist` in that row wear the same colours. Without a split, or with every figure zero, the fill is all `gauge`.
**Approach (assumed at the header base):**
- One pure function beside `paintGaugeBar` divides the filled cells, the partial end cell included, over the three counts by largest remainder. A type with a count above zero gets at least one cell while there are cells enough, taken from the type with the most; with fewer cells than such types, the largest counts get them. The cells always add up to the filled cells.
- The shares are of the three counts' own sum, never of the fill: the standing estimate can exceed a server reading, and then history is 0.
- `paintGaugeBar` takes the fill as a list of (cells, style) segments; the status line passes one. The partial cell wears the last segment's colour on `chrome`.
- The split row colours the label only, the counts keep their tone. Its text, its zero rule and the place `…` cuts it stay as they are.
- Spec: the `usage` row of the section table gains the types, their order, the one-cell minimum and the legend. Manual: one sentence in the `usage` row, and the two roles where the colour-scheme section speaks of roles by name, if it lists any gauge role.

**Files:** `internal/tui/model.go`, `internal/tui/sidepanel.go`, `internal/tui/sidepanel_test.go`, `internal/tui/model_test.go`, `docs/layout/side-panel-layout.md`, `docs/manual/configuration.md`
**Read first:** internal/tui/sidepanel.go — panelUsageRows, panelParts, panelFigure, panelRow; internal/tui/model.go — paintGaugeBar, renderGaugeBar; internal/sidepanel/sidepanel.go — UsageView, WithFill, splitStanding; internal/tui/panelframe.go — panelUsageKey, panelMemo.clear; internal/tui/sidepanel_test.go — standingCost, runUsage, openViewOf, liveRowsMemoModel, TestSidePanelRunViewUsageMatchesTheGauge, TestSidePanelDefaultWidthPaintsWholeRows; internal/tui/background_test.go — paintedFrame, sameColor

**Tests:**
- Table test of the dividing function: proportional case; a tiny type still gets one cell; fewer cells than types; one type only; all zero; standing above the fill; the sum holds for every row.
- Painted frames in dark and light: segment order and colours, the partial cell's ink and paper, the label colours. A `/color-scheme` switch repaints the bar and the labels in the new scheme.
- No cost report: the fill is all `gauge`. In Run view the bar divides the viewed run's figures.
- The status line's gauge stays one colour with a split present.

**Acceptance:**
- `go test -count=1 -run 'SidePanel|Panel' ./internal/tui/`
- `go test -count=1 -run 'Gauge|BottomChrome' ./internal/tui/`
- `go vet ./internal/tui/`

**Commit:** `feat(tui): colour the side panel's context bar by system, tools and history`

## 4. Record the decisions in ADR 0110 and ADR 0040 — ✅ DONE (2026-12-28)

**What:** Depends on items 1 to 3.
**Regression guard.** Each parent names its amendment in both places: on its `Status:` line and, separately, in the reading order. A parent that names it in only one of them fails Acceptance.
**Goal:** ADR 0110 has a dated amendment stating the bar's own row, its width rule, its painted track, its three types with their order and rounding, and that the status line and `/usage` do not follow. ADR 0040 has one stating the two new roles, their values and the count of 32. Each parent names its amendment on its Status line and in its reading order.
**Approach (assumed at the header base):**
- `capcom know add --id adr-NNNN-amend-MMDD --parent adr-NNNN`, with the day the item runs as MMDD and a letter if that id is taken. Follow the shape of `adr-0040-amend-1105`.
- Take the facts from the header's design calls and the landed code. Links inside a Note are relative to the Note's own file.
- Say in the ADR 0110 Note that the archived 2026-11-09 plan's "no background" call for the panel's bar is superseded.

**Files:** `.capcom/knowledge/decisions/adr-0110.md`, `.capcom/knowledge/decisions/adr-0110/`, `.capcom/knowledge/decisions/adr-0040.md`, `.capcom/knowledge/decisions/adr-0040/`
**Read first:** .capcom/knowledge/decisions/adr-0110.md — Status line, reading order; .capcom/knowledge/decisions/adr-0040.md — Status line, reading order; .capcom/knowledge/decisions/adr-0040/adr-0040-amend-1105.md — shape to follow, "30 keys"; .capcom/knowledge/decisions/adr-0040/adr-0040-amend-1105c.md — gauge track keeps `chrome`; .capcom/knowledge/decisions/adr-0110/adr-0110-decision.md — decision 13

**Tests:** none (records only).

**Acceptance:**
- `capcom check`
- Prints nothing: `for p in 0110 0040; do d=.capcom/knowledge/decisions/adr-$p; f=$(grep -l gauge-system $d/*-amend-*.md) && id=$(basename "$f" .md) && grep '^Status:' $d.md | grep -q "$id" && grep -v '^Status:' $d.md | grep -q "$id" || echo "MISSING $p"; done`

**Commit:** `docs(adr): record the typed side panel gauge and its two scheme roles`
