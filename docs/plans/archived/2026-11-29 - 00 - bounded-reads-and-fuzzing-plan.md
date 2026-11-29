# Plan — bounded reads behind one lint rule, and fuzz targets for the untrusted parsers

**Goal:** every whole-body read and JSON decoder in the module goes through one leaf package of size-limited readers, and `make lint` refuses a new one outside it. Every parser apogee feeds model, server or workspace bytes into has a native Go fuzz target with a committed seed corpus, fuzzed nightly by its own CI workflow.
**Date:** 2026-11-29
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 37402f993
**Closes:** untrusted-parsers-unfuzzed

**Sources:**
- `.capcom/issues/unbounded-reads-unlinted.md`, `.capcom/issues/untrusted-parsers-unfuzzed.md`
- `.golangci.yml`; golangci-lint v2.15.0 `.golangci.reference.yml` (forbidigo section, module cache)
- `internal/doctext/pdfparse/doc.go`; `docs/manual/building.md` §Testing
- Size-cap precedents: ADR 0026 amend 1128 (10 MiB), ADR 0051 amend 1128 (64 MiB), ADR 0111 amend 1109 (MCP 4 MiB)

**Ratified design calls** (owner, 2026-11-29):
- **Helper home:** new leaf package `internal/boundedio` (imports no internal package); every already-capped read moves onto it and the per-package copies are deleted.
- **Decoder rule:** `json.NewDecoder` is forbidden outside `internal/boundedio`; network and file decoders use `boundedio.NewJSONDecoder`; decoders over bytes already in memory carry `//nolint:forbidigo // decodes in-memory bytes`.
- **Uncapped reads:** stubllm request bodies capped at 64 MiB; the `apogee headless` stdin prompt capped at 16 MiB with an error past it; the `apogee watch` journal read keeps its file-size bound under a `nolint` reason.
- **pdfparse lint:** the fork stays out of golangci-lint; `make lint` gains a plain `go vet` over it; the decision is written in `pdfparse/doc.go`.
- **Fuzz scope** (writer, from the survey): PDF, both SSE codecs, tool-call salvage and the `processing` text parsers, MCP framing, mDNS replies, the edit-tool patch format, HTML-to-text, `sanitize`, skill frontmatter, `workflow.ParseCond`. Deferred: `encoding/json`-only decoders, `internal/tui` markdown, git-output parsers, user config.
- **Fuzz CI:** `.github/workflows/fuzz.yml`, nightly cron plus `workflow_dispatch`, every target in sequence for 2 minutes each; never part of `ci.yml`, so it never gates a release (`cmd/release/gate.go` reads `ci.yml` only).

**Standing requirements:**
- skills: coding-standards
- This box: run tests as `GOMEMLIMIT=2GiB go test -race -count=1 -run '<TestX>' ./<one package>/`; never `-race` over `./internal/tui/` or `./cmd/apogee/` whole or over a pattern; never two test runs at once.
- Fuzzing: one target at a time, no `-race`, `GOMEMLIMIT=2GiB`, `-parallel 1`, `-fuzztime 30s` in Acceptance.
- A crasher a fuzz run finds is fixed in the same item and its input committed under `testdata/fuzz/<Target>/`.
- Seed corpora are files in Go's `go test fuzz v1` format under `<pkg>/testdata/fuzz/<FuzzName>/`, not only `f.Add` calls.

**Out of scope:**
- Changing any existing cap value (each keeps its current number and overflow behaviour unless an item says otherwise).
- `SafeReadFile` / `SafeReadFileCapped` in `internal/security` (already a fenced, capped API; stays).
- MCP's `lineBoundedReader` and `boundedBodyTransport` (streaming per-message caps; they stay in `internal/mcp`).
- Streaming `bufio.Scanner` readers (SSE scanner, terminal prompts) and `cmd/apogee/update.go` stdin `ReadString`.
- Reading the `apogee watch` journal incrementally instead of whole.

**Regression check (2026-11-29, 37402f993):**
- 1: guard folded (decision: the probe byte past the cap never surfaces an error; partial body kept on an earlier error; docmap test)
- 2: guard folded (isLoadingReply probe behind a limiter; positional error-body test; "no error kind" comments rewritten — supersedes the CHANGELOG `[Unreleased]` "no new error kind" entry)
- 3: guard folded (decision: `boundedio.ErrTooLarge` mapped in `escapeOrMessage`; `path_read_test.go`; scope to package-level funcs; size fallback)
- 4: guard folded (decision: Acceptance grep; `readWorkspaceFileBounded` wording; download and refresh tests)
- 5: guard folded (decision: Acceptance grep; workflow-output cap test; Goal reworded)
- 6: guard folded (decision: Acceptance grep; `headless.md`; 413 path through `begin`/`beginExchange`)
- 7: guard folded (Goal names the pdfparse exclusion; "standard set" prose fixed — supersedes the `.golangci.yml` "standard set only" comment)
- 8: guard folded (decision: invariants as the code guarantees them; `testtime.Budget` deadline; computable budget check; two-value corpus)
- 9: guard folded (decision: depends on item 7; Acceptance greps with bite; Makefile vet comment and `make lint` row)
- 10: guard folded (decision: invariants as the code guarantees them; terminal set includes `DeltaContextOverflow`)
- 11: guard folded (decision: invariants as the code guarantees them; overlapping-salvage panic fixed — supersedes the salvage.go "cannot overlap" comment; no-growth on `Visible` only)
- 12: guard folded (decision: invariants as the code guarantees them; trip-prefix verdict; mDNS oracle; tool-name bound)
- 13: guard folded (decision: invariants as the code guarantees them; patch identity, script, sentinel and error clauses restated)
- 14: guard folded (decision: invariants as the code guarantees them; caps are rune counts)
- 15: guard folded (anchored `-run '^$'` fuzz invocation; `FUZZPARALLEL`; root-module discovery; `make fuzz` row and fuzz.yml in §Releasing)

## 1. Add the `internal/boundedio` leaf package — ✅ DONE (2026-11-29)

NOTES (2026-11-29): a negative cap panics in all three funcs (caps are named constants, so it is a programming error, never an input condition); `ReadAll` returns a nil slice with the `ErrTooLarge` error, and surfaces a read error on the probe past a full cap alongside the max bytes (as `io.ReadAll` over `io.LimitReader(max+1)` does today); `ReadPrefix` never surfaces the probe error, per the regression guard.
NOTES (2026-11-29): `ErrTooLarge` reads "input too large" and the wrapped error "input too large: more than N bytes"; `ReadAll` and `NewJSONDecoder` share one sticky capped reader (no `max+1` overflow at `math.MaxInt64`). No CHANGELOG entry: the package has no user-visible effect until items 2–6 move reads onto it.

**What:**
**Goal:** `internal/boundedio` exists, imports no `github.com/airiclenz/apogee/...` package, and exports `ReadAll`, `ReadPrefix`, `NewJSONDecoder` and `ErrTooLarge`, each tested at the cap boundary.
**Approach (assumed at the header base):**
- `ReadAll(r io.Reader, max int64) ([]byte, error)` — reads at most `max` bytes; one byte more returns an error wrapping `ErrTooLarge` that names the cap.
- `ReadPrefix(r io.Reader, max int64) (data []byte, truncated bool, err error)` — returns the first `max` bytes, `truncated` true when more followed; a read error before the cap is returned.
- `NewJSONDecoder(r io.Reader, max int64) *json.Decoder` — a decoder over a reader that fails with `ErrTooLarge` once more than `max` bytes are consumed (not a bare `io.LimitReader`, which would surface as an unexpected EOF).
- `doc.go` states the sizing rule: each caller owns its cap as a named constant beside its call, sized so the largest legitimate input on the smallest supported box (Raspberry Pi 4/5, `docs/manual/building.md`) fits, citing the ADR precedents in the header. List the package files in `doc.go` as `internal/docmap` requires.
- One deep module: callers pass the cap, never a policy enum.

**Regression guard.** ReadPrefix reads at most one byte past the cap only to set `truncated`; an error from that extra read is never surfaced — it returns the max bytes, truncated reflecting whether a byte arrived, and a nil error. A read error before the cap returns the bytes read so far alongside the error, as `io.ReadAll` over `io.LimitReader` does today (`statusError`, `statusDelta`, `isLoadingReply` keep the partial body). `docmap.Check` only checks the package whose own test calls it: add `internal/boundedio/docmap_test.go` calling it, and drop `./internal/docmap/` from Acceptance.

**Files:** internal/boundedio/doc.go, internal/boundedio/boundedio.go, internal/boundedio/boundedio_test.go, internal/boundedio/docmap_test.go
**Read first:** internal/tools/network.go — readCappedBody; internal/tools/path_read.go — readAllBounded, readOpenedBounded; internal/skills/load.go — readBounded; internal/provider/client.go — isLoadingReply, statusError; internal/security/safeio.go — ErrTooLarge; internal/docmap/docmap.go — Check
**Tests:** table tests for `max-1`, `max`, `max+1` bytes on each func; a reader error before the cap returns the bytes read with the error; on `ReadPrefix`, a reader error on the probe byte past the cap returns `max` bytes, `truncated` false and a nil error; `NewJSONDecoder` on a value larger than the cap returns an error satisfying `errors.Is(err, ErrTooLarge)`; `max == 0`; `docmap_test.go` runs `docmap.Check`.
**Acceptance:**
- `go build ./internal/boundedio/ && GOMEMLIMIT=2GiB go test -race -count=1 ./internal/boundedio/`
- `go list -deps ./internal/boundedio/ | grep -c airiclenz/apogee/` prints `1` (itself only)
**Commit:** `feat(boundedio): add size-limited read and decode helpers`

## 2. Move `internal/provider` reads onto `boundedio` — ✅ DONE (2026-11-29)

**What:**
**Goal:** `internal/provider` has no `io.ReadAll` and no `json.NewDecoder` outside a `//nolint:forbidigo // decodes in-memory bytes` line, and every cap keeps its value and overflow behaviour.
**Approach (assumed at the header base):** Depends on item 1.
- `isLoadingReply`, `(*Client).statusError` (client.go) and `(*Client).statusDelta` (stream.go) read error bodies with `boundedio.ReadPrefix(body, maxErrorBodyBytes)` — truncated silently, as now.
- `decodeWhole` in `wire_openai.go` and `wire_anthropic.go` decode through `boundedio.NewJSONDecoder(body, maxResponseBodyBytes)`; the caller in client.go drops its own `io.LimitReader`.
- `discoverModels` / `discoverProps` (discovery.go) use `NewJSONDecoder` with the existing 16 MiB cap.
- `mergepatch.go` decoders are in-memory: `nolint` line.
- Any pinned error wording for an oversized body stays as the tests pin it.

**Regression guard.** `isLoadingReply` calls `boundedio.ReadPrefix(io.LimitReader(resp.Body, maxErrorBodyBytes), maxErrorBodyBytes)`, so the probe hits the limiter's EOF and `restoredBody` still hands the next reader the whole body. The error-body test is positional — a classifying marker past 64 KiB never classifies, as `TestRespond_ErrorBodyIsCapped` / `TestStream_ErrorBodyIsCapped` are — scripted via stubllm `Turn.HTTP` (the rendered text is capped at `maxErrorLength`, 500, whatever is read). Rewrite every comment and test message in `internal/provider` saying the body cap "adds no error kind" or that a cut body fails as "the existing decode error" (`grep -rn 'error kind' internal/provider/`; the `Respond` and `discoverModels`/`discoverProps` doc comments); the "decode response"/"decode models" substrings the tests pin stay. This supersedes the CHANGELOG.md `[Unreleased]` entry "A body cut at the non-streamed limit fails the decode … — no new error kind" (historical, stays as written).

**Files:** internal/provider/client.go, internal/provider/stream.go, internal/provider/wire_openai.go, internal/provider/wire_anthropic.go, internal/provider/discovery.go, internal/provider/mergepatch.go, internal/provider/boundedio_test.go, internal/provider/client_test.go, internal/provider/discovery_test.go
**Read first:** internal/provider/client.go — Respond, isLoadingReply, restoredBody, statusError, maxResponseBodyBytes; internal/provider/stream.go — statusDelta; internal/provider/wire_openai.go — openaiCodec.decodeWhole; internal/provider/discovery.go — discoverModels, discoverProps;
internal/provider/client_test.go — TestRespond_BodyIsCapped, TestRespond_ErrorBodyIsCapped; internal/provider/discovery_test.go — paddedJSON, TestDiscover_ModelsBodyIsCapped, TestDiscover_PropsBodyIsCapped; internal/stubllm/script.go — Turn.HTTP, HTTPReply
**Tests:** a stubllm-scripted reply over 16 MiB fails with an error satisfying `errors.Is(err, boundedio.ErrTooLarge)`; a classifying marker past 64 KiB of a stubllm-scripted (`Turn.HTTP`) error body never classifies; a 503 body over 64 KiB reaches `statusError` whole after `isLoadingReply`'s peek.
**Acceptance:**
- `go build ./... && GOMEMLIMIT=2GiB go test -race -count=1 ./internal/provider/`
- `grep -n 'io.ReadAll\|json.NewDecoder' internal/provider/*.go | grep -v _test.go | grep -v 'nolint:forbidigo'` prints nothing
**Commit:** `refactor(provider): read bodies through boundedio`

## 3. Move `internal/tools` and `internal/skills` reads onto `boundedio` — ✅ DONE (2026-11-29)

NOTES (2026-11-29): readOpenedBounded intercepts boundedio.ErrTooLarge itself (it alone has the handle for the fresh fstat) and renders read_file's existing "file too large: N bytes (max M)" message before readFileErrorMessage runs; escapeOrMessage also gained a boundedio.ErrTooLarge branch beside security.ErrTooLarge, so any other bounded-read error renders in its own words, never as "file not found" (pinned by TestEscapeOrMessage_TooLargeIsNotAbsence).
NOTES (2026-11-29): TestReadAllBounded recast as TestReadOpenedBounded_GrowthBackstop: a fake fs.File whose read outgrows its first Stat drives the exact-cap, grown-past-cap (fresh fstat size) and failed-re-fstat (cap+1) cases through readOpenedBounded and asserts the exact model-facing message and the cap+1 drain bound.
NOTES (2026-11-29): skills.readBounded replaced by readSkillFile(fsys, p) (Open + boundedio.ReadAll, ErrTooLarge mapped to the unchanged "file exceeds the %d-byte skill limit" wording); TestLoadOversizeSkillFileRefused now asserts that wording.
NOTES (2026-11-29): added TestWebFetch_MarksABodyPastTheCap in internal/tools/web_fetch_test.go (not in the item's Files) — exact-cap body served whole with no marker, cap+1 cut to the cap with "[response truncated at 2097152 bytes]"; no existing test pinned that model-facing text.
NOTES (2026-11-29): behaviour edge from ReadPrefix's ratified probe rule (item 1): a web body of exactly the 2 MiB cap whose connection then errors used to report "was cut short"; it now reads as a complete untruncated body. Bodies that fail before the cap still report "cut short".

**What:**
**Goal:** `internal/tools` and `internal/skills` have no `io.ReadAll`, `readCappedBody`, `readAllBounded` or `readBounded` of their own, and the web/http tool, `read_file` and the skill loader keep their caps (2 MiB truncate, 10 MiB refuse, 1 MiB refuse) and their user-visible messages.
**Approach (assumed at the header base):** Depends on item 1.
- `readCappedBody` (network.go) → `boundedio.ReadPrefix(r, maxNetworkResponseBytes)` at its one caller `networkTool.do`.
- `readAllBounded` (path_read.go) → `boundedio.ReadAll`, mapping `ErrTooLarge` to today's `within == false` result.
- `readBounded` (skills/load.go) → `boundedio.ReadAll` after its `fs.FS` open.
- `tools/ignoredargs.go` decoder is in-memory: `nolint` line.

**Regression guard.** tools' `escapeOrMessage` (path_read.go) maps `boundedio.ErrTooLarge` to read_file's existing too-large message before `readFileErrorMessage` runs, so an oversized file never renders as "file not found"; a test pins the exact message. The Goal's deletions are the package-level funcs `skills.readBounded`, `tools.readAllBounded` and `tools.readCappedBody`; the methods `readScope.readBounded` (path_read.go) and `virtualTarget.readBounded` (path_virtual.go) stay. On `ErrTooLarge`, `readOpenedBounded`'s failed-re-fstat fallback reports `maxFileReadBytes+1`, not `len(data)`; skills keeps its "file exceeds the %d-byte skill limit" wording, not `ErrTooLarge`'s text. `TestReadAllBounded` (path_read_test.go) calls the deleted func: recast it against the `ErrTooLarge`→refusal mapping, or retire it naming where its cover now lives.

**Files:** internal/tools/network.go, internal/tools/path_read.go, internal/tools/path_read_test.go, internal/tools/ignoredargs.go, internal/skills/load.go
**Read first:** internal/tools/path_read.go — readOpenedBounded, readAllBounded, escapeOrMessage, readScope.readBounded; internal/tools/path_read_test.go — TestReadAllBounded, TestReadWorkspaceFileBounded_RefusesOversizeFile; internal/tools/network.go — readCappedBody, networkTool.do; internal/tools/network_funnel_test.go — TestNetworkFunnel_DoCapsBody;
internal/tools/path_virtual.go — virtualTarget.readBounded; internal/skills/load.go — readBounded, loadSkillFile; internal/skills/load_test.go — TestLoadOversizeSkillFileRefused
**Tests:** existing truncation and too-large tests for web fetch, `read_file` and skills pass, with `TestReadAllBounded` recast or retired as the guard says; add one where missing that feeds `max+1` bytes and asserts the exact message the tool returns to the model, including read_file's too-large message for an `ErrTooLarge` from the read.
**Acceptance:**
- `go build ./... && GOMEMLIMIT=2GiB go test -race -count=1 ./internal/tools/ && GOMEMLIMIT=2GiB go test -race -count=1 ./internal/skills/`
- `grep -rn 'func readCappedBody\|func readAllBounded\|func readBounded' internal/` prints nothing
**Commit:** `refactor(tools): read bodies and files through boundedio`

## 4. Move `session`, `agent`, `update` and `mcpauth` reads onto `boundedio` — ✅ DONE (2026-11-29)

NOTES (2026-11-29): the Acceptance grep `grep -n 'io.ReadAll\|json.NewDecoder' … | grep -v 'nolint:forbidigo'` cannot print nothing once the plan's own `boundedio.ReadAll` calls land: `boundedio.ReadAll` contains `io.ReadAll` as a substring (unanchored `.` too). Verified instead with the word-anchored form `grep -nw 'io\.ReadAll\|json\.NewDecoder' <the six Files paths> | grep -v 'nolint:forbidigo'`, which prints nothing; the only remaining unanchored hits are the five `boundedio.ReadAll` lines (store.go x2 incl. one comment, loop.go, stage.go, handler.go).
NOTES (2026-11-29): mcpauth `requestRefresh` maps `boundedio.ErrTooLarge` to `&http.MaxBytesError{Limit: maxAuthResponseBytes}`, so the refusal keeps today's "read the refresh answer: http: request body too large" text and `*http.MaxBytesError` type over both clients `routeClient` picks (the auth client's `authTransport` MaxBytesReader still trips first there and passes through unchanged); pinned by the new TestHandlerRefreshRefusesAnAnswerPastTheBodyBound.
NOTES (2026-11-29): `readMetaHeader` now decodes through `boundedio.NewJSONDecoder(bufio.NewReader(f), maxRecordBytes)`; a header decode cut at the cap reads as "no header" (decodeMetaHeader swallows decode errors) and the whole-decode fallback refuses the file with ErrRecordTooLarge, as the LimitReader cut did before. `readWorkspaceFileBounded`'s failed-re-fstat fallback size is now `maxRefFileBytes+1` (boundedio returns no data on ErrTooLarge), the same bytes-drained figure as before.
NOTES (2026-11-29): new tests TestDownload_BodyAtTheLimit_ReturnsItWhole and TestDownload_BodyOneBytePastTheLimit_FailsNamingTheLimit (stage_test.go) use a local httptest asset server like the file's existing download tests, not stubllm: the update download is not a model upstream.

**What:**
**Goal:** these four packages have no `io.ReadAll` and no unexempted `json.NewDecoder`; every cap and overflow error (`ErrRecordTooLarge`, the update download limit error, the OAuth 1 MiB refusal, the webhook reply caps) keeps its value and wording.
**Approach (assumed at the header base):** Depends on item 1.
- `readRecordFile` and `readMetaHeader` (session/store.go): `boundedio.ReadAll` / `NewJSONDecoder` at 256 MiB, `ErrTooLarge` mapped to `ErrRecordTooLarge`.
- `(*Agent).runSyncWebhook` (agent/syncexec.go): `boundedio.ReadPrefix(body, replyCap)`; advise keeps its `AdviceCap+1` overflow detection.
- `readWorkspaceFileBounded` (agent/loop.go): `boundedio.ReadAll` after its fstat check.
- `agent/workflowcall.go` decoder is in-memory: `nolint` line.
- `download` (update/stage.go): `boundedio.ReadAll(r, limit)`, its error mapped to today's message.
- `(*Handler).requestRefresh` (mcpauth/handler.go): `boundedio.ReadAll` at 1 MiB; `authTransport`'s `MaxBytesReader` stays.

**Regression guard.** Add Acceptance `grep -n 'io.ReadAll\|json.NewDecoder' <each Files path> | grep -v 'nolint:forbidigo'` prints nothing. `readWorkspaceFileBounded` maps `errors.Is(err, boundedio.ErrTooLarge)` to the same "file too large: %d bytes (max %d)" with the re-fstat size, so a file that grows past 10 MiB between fstat and read keeps today's @file/context-file wording. No existing test pins the update download limit or the refresh wording: add a `download` test at `limit+1` asserting "larger than <limit> bytes" (and `limit` exact succeeding), and a `requestRefresh` test over 1 MiB asserting today's "read the refresh answer: http: request body too large" text.

**Files:** internal/session/store.go, internal/agent/syncexec.go, internal/agent/loop.go, internal/agent/workflowcall.go, internal/update/stage.go, internal/update/stage_test.go, internal/mcpauth/handler.go, internal/mcpauth/handler_test.go
**Read first:** internal/agent/loop.go — readWorkspaceFileBounded, maxRefFileBytes; internal/agent/syncexec.go — runSyncWebhook; internal/agent/reactions.go — adviseReplyCap; internal/agent/gate.go — gateReplyCap; internal/session/store.go — readRecordFile, readMetaHeader, decodeMetaHeader, ErrRecordTooLarge;
internal/update/stage.go — download, stallResetReader; internal/mcpauth/handler.go — requestRefresh; internal/agent/loop_cleanup_test.go — TestReadFileRefRefusesOversizeRef
**Tests:** existing too-large tests in each package pass unchanged; new: `download` at `limit+1` and at `limit`; `requestRefresh` over 1 MiB.
**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/session/`, then `./internal/update/`, then `./internal/mcpauth/`, then `-run 'Webhook|ContextFile|Workspace|ReadFileRef' ./internal/agent/` (one run at a time)
- `grep -n 'io.ReadAll\|json.NewDecoder' internal/session/store.go internal/agent/syncexec.go internal/agent/loop.go internal/agent/workflowcall.go internal/update/stage.go internal/mcpauth/handler.go | grep -v 'nolint:forbidigo'` prints nothing
**Commit:** `refactor(session,agent,update,mcpauth): read through boundedio`

## 5. Move `tui`, `run`, `workflow`, `domain` and `processing` reads onto `boundedio` — ✅ DONE (2026-11-29)

NOTES (2026-11-29): readCapped's os.Open is inlined into workflowOutputLines (open, then boundedio.ReadPrefix under the existing switch), so the missing-file and read-error rows keep their wording; the cap stays 64 KiB and the cut line is unchanged.
NOTES (2026-11-29): the new test TestWorkflowOutputLinesCutsAtTheReadCap calls workflowOutputLines directly over workflowsFixture's output.md rather than driving the pane, covering the cap, cap+1 and missing-file rows.

**What:**
**Goal:** these packages have no `io.ReadAll` and no unexempted `json.NewDecoder`; the workflow output panel keeps its 64 KiB truncation.
**Approach (assumed at the header base):** Depends on item 1.
- `readCapped` (tui/workflows.go) → `boundedio.ReadPrefix` over the opened file; the helper is deleted.
- `readJournal` (tui/watch.go) keeps its `io.NewSectionReader` read with `//nolint:forbidigo // apogee's own journal, bounded by its size at stat time`.
- In-memory decoders get the `nolint` line: `tui/toolargs.go`, `tui/wireargs.go`, `run/transcript.go`, `workflow/store.go`, `domain/tools.go` (three), `processing/args.go`, `processing/instructions.go`.

**Regression guard.** The Goal reads "no `io.ReadAll` or `json.NewDecoder` without a `//nolint:forbidigo` reason" (`readJournal` keeps its `io.ReadAll`). Add Acceptance `grep -n 'io.ReadAll\|json.NewDecoder' <each Files path> | grep -v 'nolint:forbidigo'` prints nothing. No test reaches the 64 KiB cut today: add a `workflows_test.go` case writing `workflowOutputReadCap` and `workflowOutputReadCap+1` bytes to the item's `output.md`, asserting the "… output cut at 64 KiB" line only for the latter, plus the missing-file `workflowOutputMissing` row (the `os.Open` moves).

**Files:** internal/tui/workflows.go, internal/tui/workflows_test.go, internal/tui/watch.go, internal/tui/toolargs.go, internal/tui/wireargs.go, internal/run/transcript.go, internal/workflow/store.go, internal/domain/tools.go, internal/processing/args.go, internal/processing/instructions.go
**Read first:** internal/tui/workflows.go — workflowOutputLines, readCapped, workflowOutputReadCap; internal/tui/watch.go — readJournal; internal/tui/workflows_test.go — TestWorkflowsViewWalksDownToAnItemAndEscGoesBackUp; internal/tui/toolargs.go; internal/tui/wireargs.go; internal/domain/tools.go; internal/processing/args.go, instructions.go
**Tests:** a new `workflows_test.go` case (name carries `Workflow`) at `workflowOutputReadCap` and `workflowOutputReadCap+1` bytes, plus the missing-file row.
**Acceptance:**
- `go build ./...`
- `grep -n 'io.ReadAll\|json.NewDecoder' internal/tui/workflows.go internal/tui/watch.go internal/tui/toolargs.go internal/tui/wireargs.go internal/run/transcript.go internal/workflow/store.go internal/domain/tools.go internal/processing/args.go internal/processing/instructions.go | grep -v 'nolint:forbidigo'` prints nothing
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Workflow' ./internal/tui/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/run/`, then `./internal/workflow/`, then `./internal/domain/`, then `./internal/processing/` (one at a time)
**Commit:** `refactor(tui): read workflow output through boundedio`

## 6. Cap the stubllm request bodies and the headless stdin prompt — ✅ DONE (2026-11-29)

NOTES (2026-11-29): the Acceptance grep `grep -n 'io.ReadAll\|json.NewDecoder' … | grep -v 'nolint:forbidigo'` cannot print nothing once the plan's own `boundedio.ReadAll` calls land (`boundedio.ReadAll` contains `io.ReadAll` as a substring), as in items 4 and 5; verified with the word-anchored `grep -nw 'io\.ReadAll\|json\.NewDecoder' <the five paths> | grep -v 'nolint:forbidigo'`, which prints nothing; the unanchored hits are the five `boundedio.ReadAll` lines.
NOTES (2026-11-29): the stubllm 413 test, TestOversizedRequestBodyIsRefusedWith413, goes in internal/stubllm/record_test.go (not in the item's Files list, which names no stubllm test file) and covers the Recorder, the CassetteRecorder on both wires and the Replayer, asserting 413, the body "stubllm: request body over the 64 MiB cap" and zero upstream hits. The 413 is written by one shared helper, refuseOversizedBody (server.go, beside maxRecordedBodyBytes).
NOTES (2026-11-29): a non-size read error in `begin`/`beginExchange` still forwards the partial body unrecorded with ok=true, as before; only ErrTooLarge returns ok=false. `decodeRequest` past 8 MiB still answers 400, now "stubllm: read request: input too large: more than 8388608 bytes" instead of an "undecodable request" error from the truncated body.
NOTES (2026-11-29): headless also gains TestHeadlessPromptAtTheStdinCapIsAccepted (exactly 16 MiB is taken whole) beside the required TestHeadlessRefusesAnOversizedStdinPrompt; golangci-lint is not installed on this box, so only gofmt and go vet were run over the changed packages.

**What:**
**Goal:** stubllm's recorder, cassette recorder and replayer refuse a request body over 64 MiB, and `apogee headless` refuses a stdin prompt over 16 MiB with an error naming the cap; neither has an `io.ReadAll` left.
**Approach (assumed at the header base):** Depends on item 1.
- `(*Recorder).begin` (record.go), `(*CassetteRecorder).beginExchange` (capture.go), `(*Replayer).serveExchange` (replay.go): `boundedio.ReadAll(r.Body, maxRecordedBodyBytes)` (64 MiB, one constant beside `decodeRequest`'s); an oversized body answers HTTP 413. Update the doc comments that call the read unbounded on purpose.
- `decodeRequest` (server.go) moves to `boundedio.ReadAll` at its 8 MiB cap.
- `resolveHeadlessPrompt` (cmd/apogee/headless.go): `boundedio.ReadAll(stdin, maxHeadlessPromptBytes)` (16 MiB); past it, the headless run fails with an error naming the cap. `headless.go`'s in-memory decoder gets the `nolint` line.

**Regression guard.** Add Acceptance `grep -n 'io.ReadAll\|json.NewDecoder' <each Files path> | grep -v 'nolint:forbidigo'` prints nothing. `(*Recorder).begin` and `(*CassetteRecorder).beginExchange` return `(request, ok)`, and both `ServeHTTP` methods answer 413 and return without proxying when `!ok`. `docs/manual/headless.md` ("the whole of stdin is the prompt") states the 16 MiB stdin cap and that the run does not start past it.

**Files:** internal/stubllm/record.go, internal/stubllm/capture.go, internal/stubllm/replay.go, internal/stubllm/server.go, cmd/apogee/headless.go, cmd/apogee/headless_test.go, docs/manual/headless.md
**Read first:** cmd/apogee/headless.go — resolveHeadlessPrompt, errHeadlessNoPrompt, notStarted; cmd/apogee/headless_test.go — TestHeadlessPromptResolution, newHeadlessCommandWith, cmd.SetIn; internal/stubllm/record.go — (*Recorder).ServeHTTP, begin; internal/stubllm/capture.go — (*CassetteRecorder).ServeHTTP, beginExchange;
internal/stubllm/replay.go — serveExchange; internal/stubllm/server.go — decodeRequest, maxRequestBytes; docs/manual/headless.md
**Tests:** a headless test pipes 16 MiB + 1 byte on stdin and asserts the exact error text the command prints; a stubllm recorder test posts 64 MiB + 1 and gets 413.
**Acceptance:**
- `go build ./... && GOMEMLIMIT=2GiB go test -race -count=1 ./internal/stubllm/`
- `grep -n 'io.ReadAll\|json.NewDecoder' internal/stubllm/record.go internal/stubllm/capture.go internal/stubllm/replay.go internal/stubllm/server.go cmd/apogee/headless.go | grep -v 'nolint:forbidigo'` prints nothing
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Headless.*Prompt' ./cmd/apogee/`
**Commit:** `fix(headless): cap the stdin prompt and stubllm request bodies`

## 7. Refuse new unbounded reads in `make lint` — ✅ DONE (2026-11-29)

NOTES (2026-11-29): the run reported no remaining finding — items 2–6 had already moved or `nolint`-marked every site, so no source file changed; the issue's close reason should correct its count to 18 sites in 17 files, as the plan's Approach asks.
NOTES (2026-11-29): canary verified beyond the Acceptance one — `ioutil.ReadAll` and a renamed `stdio "io"` import are both caught (analyze-types), and `json.NewDecoder` is caught; canary files deleted.

**What:**
**Goal:** `make lint` passes on the tree and fails on any new non-test `io.ReadAll`, `ioutil.ReadAll` or `json.NewDecoder` outside `internal/boundedio` that carries no `//nolint:forbidigo // <reason>`.
**Approach (assumed at the header base):** Depends on items 2–6.
- `.golangci.yml`: `linters.enable: [forbidigo]`; `settings.forbidigo.analyze-types: true`; `forbid` entries for `^(io|ioutil)\.ReadAll$` (pkg `^(io|io/ioutil)$`) and `^json\.NewDecoder$` (pkg `^encoding/json$`), each `msg` naming `internal/boundedio`; `exclusions.rules` exempting `_test\.go` and `internal/boundedio/` from forbidigo. A comment states why the decoder rule is name-wide (forbidigo cannot see arguments).
- Fix every remaining finding the run reports (any `cmd/` tool or package the survey missed) by moving it to `boundedio` or a `nolint` naming why the source is bounded; a `nolint` citing `SafeReadFile` alone is not a reason (it applies no size bound).
- Correct the issue body's site count (18 sites in 17 files) in the close reason.

**Regression guard.** The Goal's "outside `internal/boundedio`" reads "outside `internal/boundedio` and the golangci-excluded `internal/doctext/pdfparse/` fork (covered by item 8's fuzz target)"; the exclusion is not dropped to satisfy it. Fix every hit of `grep -rn 'standard set\|standard linter' Makefile .golangci.yml docs/manual/` so it names forbidigo's read rule; this supersedes the `.golangci.yml` comment "The standard set only — no gosec/revive/...".

**Files:** .golangci.yml, Makefile, docs/manual/building.md, plus each file a finding names
**Read first:** .golangci.yml — linters.default, exclusions.paths; Makefile — lint, GOLANGCI_LINT; docs/manual/building.md — make targets table, §Releasing lint paragraph; internal/stubllm/server.go — maxRequestBytes; cmd/apogee/headless.go — stdin io.ReadAll; internal/tui/watch.go — journal ReadAll
**Closes:** unbounded-reads-unlinted
**Tests:** none beyond the lint run.
**Acceptance:**
- `GOMEMLIMIT=2GiB make lint` exits 0
- canary: add `internal/provider/zz_canary.go` with `var _, _ = io.ReadAll(nil)`; `GOMEMLIMIT=2GiB make lint` exits non-zero naming forbidigo; delete the file
**Commit:** `build(lint): refuse unbounded reads outside boundedio`

## 8. Fuzz PDF text extraction — ✅ DONE (2026-11-29)

NOTES (2026-11-29): the plan's "odd hex" seed has no named fixture in pdf_test.go; it is the `truncatedTails` unterminated hex string (`<41`, odd-length hex at end of a page content stream), built with `nestingPDF`/`plainStream`.
NOTES (2026-11-29): the inflate-bomb seed inflates to pdfMaxInflatedBytes + 1 MiB (65 MiB) instead of the test's 80 MiB — still past the cap, a smaller corpus file (~180 KB) and cheaper mutations.
NOTES (2026-11-29): seed corpus files were generated once by a throwaway in-package test (deleted) from the pdf_test.go builders; they are plain `go test fuzz v1` files, two lines each (bytes, int budget).
NOTES (2026-11-29): the 30 s fuzz run shows long `0/sec` stretches: that is Go's minimisation of each new interesting input (default -fuzzminimizetime 60s), slow here because mutations of the inflate-bomb seed inflate ~64 MiB each — confirmed by capturing inputs mid-stall (they kept changing, no hang); item 15's nightly workflow may want `-fuzzminimizetime` set low.

**What:**
**Goal:** `FuzzExtractPDF` in `internal/doctext` runs on any bytes without a panic escaping, and asserts the documented result shape; its seed corpus is committed.
**Approach (assumed at the header base):**
- Drive the in-package `extractPDF` under a context with a generous deadline. Assert: `failMessage != ""` or `pages <= pdfMaxPages`; with `maxTextBytes > 0`, `len(text) <= maxTextBytes` plus one page's slack as the extractor documents it; `source.reads <= pdfMaxReads`.
- Seeds: the five `testdata/*.pdf` fixtures plus the inline hostile PDFs `pdf_test.go` builds (inflate bomb, reference cycle, deep nesting, absurd xref, odd hex), written as corpus files under `internal/doctext/testdata/fuzz/FuzzExtractPDF/`.

**Regression guard.** Every asserted invariant must hold on the code as documented at the base (seeds replay under `make test`, so a false invariant turns `make check` red) — state each invariant as the code actually guarantees it; a property the code does not hold by design is dropped or restated, never "fixed" in production code; only a panic, hang or cap breach counts as a crasher to fix. The deadline is `context.WithTimeout(ctx, testtime.Budget(…))` (a bare duration fails `TestNoFixedTimingInTests`), or none (`context.Background()`). The "one page's slack" byte check is replaced by a computable one — when both runs succeed, pages under budget n ≤ pages under budget 0 — or dropped (`walkPages` tests `textBytes` only after a page is kept). The target is `f.Fuzz(func(t *testing.T, data []byte, maxTextBytes int))`, and every corpus file carries one line per argument (the PDF bytes, then an int budget).

**Files:** internal/doctext/fuzz_test.go, internal/doctext/testdata/fuzz/FuzzExtractPDF/*
**Read first:** internal/doctext/pdf.go — extractPDF, walkPages, pageAccumulator.keep, budgetedReaderAt.ReadAt; internal/doctext/pdf_test.go — readPDFFixture, hostilePDF, onePagePDF, deflatedZeros, TestExtractPDF_RefusesAnInflateBomb, TestExtractPDF_BoundsAReferenceCycle; internal/testtime/guard_test.go — TestNoFixedTimingInTests; internal/testtime/testtime.go — Budget
**Tests:** the target itself; its seeds replay under `make test`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run FuzzExtractPDF ./internal/doctext/`
- `GOMEMLIMIT=2GiB go test -run '^$' -fuzz '^FuzzExtractPDF$' -fuzztime 30s -parallel 1 ./internal/doctext/`
**Commit:** `test(doctext): fuzz PDF text extraction`

## 9. Make `go vet` cover the pdfparse fork, and record the lint decision — ✅ DONE (2026-11-29)

NOTES (2026-11-29): `go vet ./internal/doctext/pdfparse/` was already clean at the base, so no vet-fix patch entry was added to doc.go's Local patches list; the decision went into a new `# Lint` section of doc.go, replacing the one-sentence mention in Provenance.

**What:**
**Goal:** `make lint` runs a plain `go vet ./internal/doctext/pdfparse/`; `pdfparse/doc.go` and the `.golangci.yml` exclusion comment both state the decision: the fork stays out of golangci-lint to stay diffable against upstream, `go vet` runs over it, and fuzzing (item 8) covers the hostile-input class.
**Approach (assumed at the header base):** add the vet line to the Makefile `lint` target (so CI's `make lint` runs it too); fix any vet finding as a listed patch in `doc.go`.

**Regression guard.** Depends on item 7 — it builds on the `.golangci.yml` and Makefile lint comments item 7 rewrites rather than rewriting them again. The `go vet` grep already matches both files at the base, so Acceptance greps for the new content instead. Rewrite the Makefile comment "Plain `go vet ./...` has no step of its own: golangci-lint's standard set runs govet" and the `docs/manual/building.md` `make lint` row to name the pdfparse vet step.

**Files:** Makefile, .golangci.yml, internal/doctext/pdfparse/doc.go, docs/manual/building.md
**Read first:** Makefile — lint, check (the `go vet` comment and the GOOS=windows vet step); .golangci.yml — exclusions.paths comment; internal/doctext/pdfparse/doc.go — Provenance paragraph, Local patches list; docs/manual/building.md — make targets table
**Tests:** none.
**Acceptance:**
- `GOMEMLIMIT=2GiB make lint` exits 0 and its output shows the vet step
- `grep -n 'fuzz' internal/doctext/pdfparse/doc.go .golangci.yml` matches in both, and `grep -n 'go vet ./internal/doctext/pdfparse/' Makefile` matches
**Commit:** `build(lint): vet the pdfparse fork and record why it skips golangci-lint`

## 10. Fuzz the OpenAI and Anthropic stream readers — ✅ DONE (2026-11-29)

NOTES (2026-11-29): seeds are every distinct SSE body this package's tests feed either parser (85 openai, 66 anthropic), captured once by a throwaway TeeReader hook in both parseSSE functions (removed; production files untouched) and written as one-line `go test fuzz v1` []byte files named by sha256 prefix.
NOTES (2026-11-29): bodies past 64 KiB are left out of the corpus — the 8 MiB text-cap, 1 MiB tool-byte-cap and over-long-line bodies (about 1-8.5 MiB each); the small cap bodies stay (65-call tool-count cap, 257-block reasoning-count cap, ~25-37 KB).
NOTES (2026-11-29): the tool-call bound is asserted per call (≤ maxToolCallBytes), not as a sum: the anthropic epilogue turns each input-less call into "{}" after the byte cap is charged, so the yielded sum can exceed maxToolCallBytes by 2 bytes per such call by design.
NOTES (2026-11-29): the 30 s anthropic fuzz run spends most of its time in minimisation (0/sec stretches, ~4.4k execs) — same effect item 8 noted; no crasher found on either target.

**What:**
**Goal:** `FuzzOpenAISSE` and `FuzzAnthropicSSE` in `internal/provider` drive each codec's `parseSSE` from a byte reader and assert the stream invariants; seed corpora committed.
**Approach (assumed at the header base):** in package `provider`, `NewClient("http://unused.invalid", "m")` (and `WithWire(WireAnthropic)`), then `client.codec.parseSSE(bytes.NewReader(b), sentRequest{}, nil, yield)` as `wire_anthropic_stream_test.go` does. Assert: no panic; exactly one terminal Delta (done or error) and none after it; total text plus thinking ≤ `maxReplyTextBytes`; ≤ `maxOpenToolCalls` calls, each argument ≤ `maxToolCallBytes`. Seeds: the SSE bodies the existing stream tests script.

**Regression guard.** Every asserted invariant must hold on the code as documented at the base (seeds replay under `make test`, so a false invariant turns `make check` red) — state each invariant as the code actually guarantees it; a property the code does not hold by design is dropped or restated, never "fixed" in production code; only a panic, hang or cap breach counts as a crasher to fix. The terminal set is {`DeltaDone`, `DeltaError`, `DeltaContextOverflow`}, as `stream_test.go` already treats it: `parseSSE` ends an in-band overflow with `DeltaContextOverflow`, and the existing terminal-path seeds do exactly that.

**Files:** internal/provider/fuzz_test.go, internal/provider/testdata/fuzz/FuzzOpenAISSE/*, internal/provider/testdata/fuzz/FuzzAnthropicSSE/*
**Read first:** internal/provider/terminal_paths_test.go — parseOpenAITerminal, parseAnthropicTerminal, terminalPathDeltas; internal/provider/reply_accumulator.go — run, finish, charge, foldCall; internal/provider/stream.go — inBandErrorDelta, openToolCalls.flush, DeltaContextOverflow; internal/provider/wire_openai.go — openaiCodec.parseSSE;
internal/provider/wire_anthropic_stream.go — anthropicCodec.parseSSE; internal/provider/client.go — maxReplyTextBytes, maxToolCallBytes, maxOpenToolCalls
**Tests:** the targets; seeds replay under `make test`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'FuzzOpenAISSE|FuzzAnthropicSSE' ./internal/provider/`
- `GOMEMLIMIT=2GiB go test -run '^$' -fuzz '^FuzzOpenAISSE$' -fuzztime 30s -parallel 1 ./internal/provider/`, then the same for `FuzzAnthropicSSE`
**Commit:** `test(provider): fuzz the SSE stream readers`

## 11. Fuzz tool-call salvage and the text tool-call parsers — ✅ DONE (2026-11-29)

NOTES (2026-11-29): seeds are every input this package's tests hand each target, captured once by a throwaway record hook in SalvageToolCall, ParseToolCall/StripToolCall, StripThinking, StripHarmony and DecodeSchemaTypedArgs (removed; production files otherwise untouched), named by sha256 prefix; the fix's crasher is the named seed overlapping-tag-and-fence, and FuzzDecodeSchemaTypedArgs gains six hand-written pairs (anyOf/oneOf/type lists, folded and duplicate keys, a shared fold, non-object args, trailing data, malformed schema) since its tests use one schema only.
NOTES (2026-11-29): the overlap fix drops the later block after quote filtering (withoutOverlaps, applied to dropReproduced's result), so a quoted earlier block does not knock out the model's own later one; the SalvageToolCall doc comment now names the exception. FuzzStripThinking varies both tokens and asserts the empty-token pass-through too; FuzzStripHarmony also asserts Reasoning/Commentary empty without HasReasoning. No crasher found in any 30 s run; FuzzStripHarmony runs slowest (~21k execs in 30 s, regex per message).

**What:**
**Goal:** fuzz targets cover `floor.SalvageToolCall` (tool_call-tag, fenced and whole-text shapes) and the `processing` text parsers, each asserting its invariants; seed corpora committed.
**Approach (assumed at the header base):**
- `FuzzSalvageToolCall`: wrap the input as a text-only `domain.Response`, a fixed `offered` list, empty history. Assert: every call's name is in `offered`, its arguments are a JSON object, `fired == (len(calls) > 0)`, `len(text) <= len(input)`, same output on a second call.
- `FuzzMarkdownFenced` (`ParseToolCall` / `StripToolCall`), `FuzzStripThinking`, `FuzzStripHarmony`, `FuzzDecodeSchemaTypedArgs` in `internal/processing`: no panic, Strip never grows the input, `DecodeSchemaTypedArgs` output is valid JSON whenever its input was.

**Regression guard.** Every asserted invariant must hold on the code as documented at the base (seeds replay under `make test`, so a false invariant turns `make check` red) — state each invariant as the code actually guarantees it; a property the code does not hold by design is dropped or restated, never "fixed" in production code; only a panic, hang or cap breach counts as a crasher to fix. `SalvageToolCall` panics today: on `<tool_call>{"name":"read_file","arguments":{},"x":"FENCE{"}</tool_call>{": 1, "name":"read_file","arguments":{}}FENCE` (FENCE = three backticks) the tag and fence blocks overlap and `textWithout` slices backwards. Fix it in salvage.go (drop a block that starts before the previous block's end), commit the input as a seed plus a regression test, and correct the "cannot overlap" comment above `textWithout`, which this supersedes. "Strip never grows the input" applies to `StripThinking`'s `Visible` only (its `Reasoning` `\n\n` join can exceed the input with a 1-byte `EndToken`).

**Files:** internal/floor/fuzz_test.go, internal/floor/testdata/fuzz/*, internal/floor/salvage.go, internal/floor/salvage_test.go, internal/processing/fuzz_test.go, internal/processing/testdata/fuzz/*
**Read first:** internal/floor/salvage.go — SalvageToolCall, salvageFromContainers, textWithout, parseSalvagedCall, normalizeSalvagedArguments; internal/floor/salvage_test.go — salvageOffered, textResponse; internal/processing/markdown_fenced.go — NewMarkdownFencedParser, ParseToolCall, StripToolCall; internal/processing/thinking.go — StripThinking;
internal/processing/harmony.go — StripHarmony; internal/processing/args.go — DecodeSchemaTypedArgs, objectMembers, encodeMembers
**Tests:** the targets; seeds replay under `make test`; a salvage_test.go regression test for the overlapping-blocks input.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run Fuzz ./internal/floor/`, then `./internal/processing/`
- each target once: `GOMEMLIMIT=2GiB go test -run '^$' -fuzz '^<Target>$' -fuzztime 30s -parallel 1 ./<pkg>/`
**Commit:** `test(floor,processing): fuzz tool-call salvage and text parsers`

## 12. Fuzz MCP message framing and mDNS replies — ✅ DONE (2026-11-29)

NOTES (2026-11-29): FuzzLineBoundedReader also asserts two invariants the plan did not list but the code guarantees: a plain HTTP body (frameWholeBody) trips exactly when longer than the bound, and the only failure the reader reports is errMCPMessageTooLarge; FuzzModelToolName also asserts a name already inside the providers' pattern comes back unchanged (documented on modelToolName).
NOTES (2026-11-29): FuzzParseReply asserts the returned addresses are an in-order subsequence of an oracle walk that steps past a matching record whose body fails to parse (where parseReply stops), so the oracle is never shorter than parseReply's walk. No crasher found in 30s per target.

**What:**
**Goal:** `FuzzLineBoundedReader` and `FuzzModelToolName` in `internal/mcp`, and `FuzzParseReply` in `internal/mdns`, assert their invariants; seed corpora committed.
**Approach (assumed at the header base):**
- `FuzzLineBoundedReader(data []byte, split uint16, framing uint8)`: read the input through `lineBoundedReader` with a small `max`, once whole and once split at `split`; assert same verdict and same bytes either way, never more than `max` bytes between boundaries, error sticky.
- `FuzzModelToolName`: output passes `isModelToolNameRune`, respects the length bound, and is idempotent.
- `FuzzParseReply(packet []byte)`: no panic; only addresses from A/AAAA answers for the asked name come back.

**Regression guard.** Every asserted invariant must hold on the code as documented at the base (seeds replay under `make test`, so a false invariant turns `make check` red) — state each invariant as the code actually guarantees it; a property the code does not hold by design is dropped or restated, never "fixed" in production code; only a panic, hang or cap breach counts as a crasher to fix. `lineBoundedReader.Read` withholds the tripping chunk whole, so "same bytes" holds only without a trip: assert the same verdict both ways; with no trip both reads yield exactly `data`; on a trip each yields a prefix of `data` (lengths may differ) that passes a fresh `lineBoundedReader` with the same `max` and framing. `FuzzParseReply` fixes the fqdn and asserts every returned addr is an A/AAAA record in the answer or additional section whose `class&0x7fff` is IN and whose name `EqualFold`s the fqdn, in a Response packet. `FuzzModelToolName` asserts `len(out) <= 64`, and non-empty output only for non-empty input.

**Files:** internal/mcp/fuzz_test.go, internal/mcp/testdata/fuzz/*, internal/mdns/fuzz_test.go, internal/mdns/testdata/fuzz/*
**Read first:** internal/mcp/bounded.go — lineBoundedReader.Read, exceedsJSONLines, exceedsSSE, messageFraming; internal/mcp/bounded_test.go — TestLineBoundedReader_ChunkingDoesNotMatter, TestLineBoundedReader_ErrorIsSticky, countingReader; internal/mcp/tool.go — modelToolName, isModelToolNameRune, maxModelToolNameLen;
internal/mcp/tool_test.go — TestModelToolName; internal/mdns/mdns.go — parseReply, collectAddrs, classMask; internal/mdns/mdns_test.go — buildResponse, record, cacheFlushIN
**Tests:** the targets; seeds replay under `make test`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run Fuzz ./internal/mcp/`, then `./internal/mdns/`
- each target once with `-fuzz '^<Target>$' -fuzztime 30s -parallel 1`
**Commit:** `test(mcp,mdns): fuzz message framing and mDNS replies`

## 13. Fuzz the edit-tool patch format, HTML-to-text and `sanitize` — ✅ DONE (2026-11-29)

NOTES (2026-11-29): seeds are every input this package's tests hand each target, captured once by a throwaway record hook in parsePatchHunks, applyPatch, the edit tool's patch path, cleanHTMLText and strip (removed; production files untouched), named by sha256 prefix; a hunk a test builds directly is spelled as '-'/'+' lines. Hand-written seeds add five page-mode pages (pre, skipped elements, unclosed script, sentinels raw and as entities), a fragment with sentinels, three context-only patches (mixed endings with an in-line "\r", trailing blank context, Add File) and one mixed sanitize string.
NOTES (2026-11-29): invariants restated as the code holds them: the context-only identity compares lines split at "\n" with every trailing "\r" stripped (a block's first-line ending can turn "b\r\r\n" into "b\r\n"); FuzzApplyPatch also recasts the patch's own hunks as context only so the identity is reached from any input. The script-body check appends `<script>\x00fuzz-script-body</script>` and is skipped when the input holds a NUL, since an entity can decode into any other mark but never into NUL (U+0000 decodes to U+FFFD). FuzzStripEscapes also asserts no added runes and, on valid UTF-8, that the line form is the body form with breaks folded. No crasher found in 30 s per target; the apparent stalls in FuzzStripEscapes are new-input minimisation (gone with -fuzzminimizetime 1s), not a hang.

**What:**
**Goal:** fuzz targets cover `parsePatchHunks` + `applyPatch` and `cleanHTMLText` in `internal/tools`, and `StripEscapes` / `StripEscapesToLine` in `internal/sanitize`; seed corpora committed.
**Approach (assumed at the header base):**
- `FuzzApplyPatch(original, patch string)`: no panic; an error leaves `original` unchanged; a patch of context lines only returns `original` or an error.
- `FuzzCleanHTMLText(s string, mode uint8)`: no panic; the internal sentinel runes never reach the output; page mode leaves no `<script` body.
- `FuzzStripEscapes`: output holds no ESC, C1 or bidi control; idempotent; the ToLine variant holds no `\n` or `\t`.

**Regression guard.** Every asserted invariant must hold on the code as documented at the base (seeds replay under `make test`, so a false invariant turns `make check` red) — state each invariant as the code actually guarantees it; a property the code does not hold by design is dropped or restated, never "fixed" in production code; only a panic, hang or cap breach counts as a crasher to fix. `FuzzApplyPatch`: on error assert `out == ""` (applyPatch is pure, so "original unchanged" cannot fail); the context-only identity check compares line contents with endings stripped (a block takes its first line's ending) and skips hunks under `*** Add File`. `FuzzCleanHTMLText`: the sentinel invariant holds in page mode only (fragment mode passes U+E000/U+E001 through, pinned byte-for-byte) — in fragment mode assert no panic and a single line; the no-script-body check applies only to a closed `<script>MARK</script>` the target appends (skipped when the input already holds MARK).

**Files:** internal/tools/fuzz_test.go, internal/tools/testdata/fuzz/*, internal/sanitize/fuzz_test.go, internal/sanitize/testdata/fuzz/*
**Read first:** internal/tools/file_edit.go — parsePatchHunks, applyPatch, appendLines, trimTrailingEmptyContext, splitTextLines, lineEndingAt; internal/tools/file_edit_test.go — TestApplyPatch_WholeLinesAndNewlines, TestApplyPatch_EndingOutlivesAnEarlierHunk; internal/tools/htmltext.go — cleanHTMLText, htmlTextMode, htmlBreak, htmlPreSpace, protectPreformatted;
internal/tools/web_search_test.go — TestCleanHTMLText_FragmentFormIsUnchanged; internal/sanitize/sanitize.go — StripEscapes, StripEscapesToLine, strip, isDropped, BidiControl; internal/sanitize/sanitize_test.go — TestStripEscapes, TestStripEscapesToLineFoldsBreaks
**Tests:** the targets; seeds replay under `make test`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run Fuzz ./internal/tools/`, then `./internal/sanitize/`
- each target once with `-fuzz '^<Target>$' -fuzztime 30s -parallel 1`
**Commit:** `test(tools,sanitize): fuzz patch, HTML and escape parsers`

## 14. Fuzz skill frontmatter and workflow conditions — ✅ DONE (2026-11-29)

NOTES (2026-11-29): seeds were extracted once by a throwaway go/ast generator (outside the repo, not committed), named by sha256 prefix in the go test fuzz v1 format: FuzzParseSkill takes every SKILL.md literal this package's parse tests hand parseSkill (content fields, direct arguments, the validRecipeSkill const) plus the five shipped SKILL.md files (36 seeds); FuzzParseCond takes every condition cond_test.go parses plus every stage When: in the package's tests (81 seeds).
NOTES (2026-11-29): invariants beyond the plan's "never panics, caps hold": accepted skill fields non-empty, id passes badIDRune, Dir unset, triggers unique and non-empty, and Summary a prefix of Description whenever Description is valid UTF-8 (ClampRunes rewrites a raw invalid byte to U+FFFD only on the side it clips, so the two may differ only then); cond errors quote their token at Offset, a refused Cond evaluates false, and not(…) negates on three receipts. No crasher in 30 s per target; the FuzzParseSkill stalls of up to 60 s are new-input minimisation of the ~5 KB shipped-skill seeds (they vanish with -fuzzminimizetime 2s), not a hang — worth knowing for item 15's 2-minute budget.

**What:**
**Goal:** `FuzzParseSkill` in `internal/skills` and `FuzzParseCond` in `internal/workflow` assert their invariants; seed corpora committed.
**Approach (assumed at the header base):**
- `FuzzParseSkill(content string)`: `parseSkill(content, "fuzz")` never panics; on success the documented caps (description length, trigger count) hold.
- `FuzzParseCond(input string)`: `workflow.ParseCond` returns a `Cond` or an error, never panics.
- Seeds: the skill files and `when:` expressions the existing tests use.

**Regression guard.** Every asserted invariant must hold on the code as documented at the base (seeds replay under `make test`, so a false invariant turns `make check` red) — state each invariant as the code actually guarantees it; a property the code does not hold by design is dropped or restated, never "fixed" in production code; only a panic, hang or cap breach counts as a crasher to fix. The skill caps are rune counts (`sanitize.ClampRunes`), not bytes.

**Files:** internal/skills/fuzz_test.go, internal/skills/testdata/fuzz/*, internal/workflow/fuzz_test.go, internal/workflow/testdata/fuzz/*
**Read first:** internal/skills/parse.go — parseSkill, parseWithFrontmatter, parseFallback, normalizeTriggers, maxDescriptionLen, maxSummaryLen, maxTriggers, maxTriggerLen, validate; internal/skills/parse_test.go — existing SKILL.md fixtures (seed source); internal/workflow/cond.go — ParseCond, lexCond, condParser.parseOr, CondError;
internal/workflow/cond_test.go — TestParseCondQuotesTheOffendingToken, TestCondEvaluatesComparisonsAndPrecedence (seed source); internal/workflow/validate_test.go — TestWorkflowStaysOffTheLoopAndItsDrivers (skips dirs and _test.go, so testdata/fuzz is safe)
**Tests:** the targets; seeds replay under `make test`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run Fuzz ./internal/skills/`, then `./internal/workflow/`
- each target once with `-fuzz '^<Target>$' -fuzztime 30s -parallel 1`
**Commit:** `test(skills,workflow): fuzz skill frontmatter and conditions`

## 15. Run every fuzz target nightly in CI — ✅ DONE (2026-11-29)

NOTES (2026-11-29): -fuzzminimizetime applied per the dispatch DECISION — scripts/fuzz.sh passes `-fuzzminimizetime "${FUZZMINIMIZETIME:-2s}"` (Go's default 60s held FuzzExtractPDF, FuzzCleanHTMLText, FuzzStripEscapes and FuzzParseSkill at 0 execs/sec for most of a budget); overridable, documented in the script header, the Makefile comment and building.md §Testing.
NOTES (2026-11-29): the script runs every target even after one fails and exits 1 at the end with the failures listed, rather than stopping at the first crasher, so one crasher never hides another.
NOTES (2026-11-29): no `-timeout` flag is passed — the testing package stops its -test.timeout alarm before fuzzing starts (testing.go M.Run), so a long FUZZTIME is never cut at 10m; the workflow's `timeout-minutes: 120` is the backstop.
NOTES (2026-11-29): fuzz.yml sets FUZZPARALLEL=4 on the hosted runner (the item allows CI to raise it); actions/upload-artifact pinned at v7.0.2 (cf430e030ddbb5b0abf93d22962f4752f3646cd9, a lightweight tag, resolved with git ls-remote; latest release per the GitHub API).
NOTES (2026-11-29): the new-inputs collection step uploads only untracked files under */testdata/fuzz/ (`git ls-files --others --exclude-standard`), not the committed seed corpora; checked locally with a planted untracked file.
NOTES (2026-11-29): Acceptance's `sh scripts/check-pins.sh` fails on this box with a syntax error before any check because the script is bash (arrays) and /bin/sh is dash — pre-existing and unrelated to this item; ran `bash scripts/check-pins.sh` (as `make check` and ci.yml run it, via its shebang) instead: 19 references pinned in 5 files.

**What:**
**Goal:** `scripts/fuzz.sh` finds every `func Fuzz…` in the module's test files and fuzzes each in turn for `FUZZTIME` (default `2m`), one at a time; `make fuzz` runs it; `.github/workflows/fuzz.yml` runs it nightly and on `workflow_dispatch`, fails on a crasher and uploads the new `testdata/fuzz` inputs; `docs/manual/building.md` §Testing documents both.
**Approach (assumed at the header base):** Depends on items 8 and 10–14.
- The script discovers targets itself (grep over `*_test.go`), so a new target needs no edit.
- The workflow copies `latest-go.yml`'s setup (`permissions: contents: read`, `persist-credentials: false`, `setup-go` with `go-version-file: go.mod` and its own cache key), adds `actions/upload-artifact` on failure, every action pinned as `scripts/check-pins.sh` requires.
- The doc states the small-box rule: one target at a time with `GOMEMLIMIT`.

**Regression guard.** The script runs `go test -run '^$' -fuzz "^${name}\$" -fuzztime "$FUZZTIME" -parallel "${FUZZPARALLEL:-1}" "./${dir}/"` per target, so no ordinary test reruns and no target name prefixes another (CI may raise `FUZZPARALLEL`). It discovers targets with an anchored `^func Fuzz[A-Za-z0-9_]*\(` over the root module only, skipping dirs under a nested `go.mod` (`graphics/demo/stage/`) and `testdata/`. `docs/manual/building.md` gains a `make fuzz` row in the targets table and names `fuzz.yml` beside `latest-go.yml`/`macos.yml` in §Releasing as a workflow that never gates a cut.

**Files:** scripts/fuzz.sh, Makefile, .github/workflows/fuzz.yml, docs/manual/building.md
**Read first:** .github/workflows/latest-go.yml — setup steps, cache-dependency-path; scripts/check-pins.sh — pinned regex; cmd/release/gate.go — ciWorkflow, hasGreenRun; Makefile — actionlint, help; docs/manual/building.md — make targets table, §Testing, §Releasing workflow paragraph; scripts/test-shards.sh — Fuzz listing in go test -list
**Tests:** none beyond the commands.
**Acceptance:**
- `sh scripts/check-pins.sh && make actionlint`
- `FUZZTIME=5s FUZZPARALLEL=1 GOMEMLIMIT=2GiB make fuzz` fuzzes every target and exits 0
- `grep -h '^func Fuzz' <the root-module *_test.go files the script scans> | wc -l` equals the number of targets the script reports
**Commit:** `ci(fuzz): fuzz every target nightly`
