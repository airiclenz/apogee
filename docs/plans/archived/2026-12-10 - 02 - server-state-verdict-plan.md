# Server state verdict — plan

**Goal:** The heartbeat classifies each beat once into a `heartbeat.State` (up, loading, throttled, rejected, absent) and every consumer reads that state instead of composing raw Beat flags. On that state, a loading server is shown as loading with sends held, the Sub-agent server's unavailable notice is debounced in time, and every Driver refuses a Firing only when the server gave no HTTP reply.
**Date:** 2026-12-10
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** cdffc711e
**Sources:** `docs/reviews/architecture-review-2026-12-10.html` (card 5; suspected defects 1–3); `capcom know show adr-0024-decision`; `capcom know show adr-0024-amend-1205`; `capcom know show "Heartbeat"`; `docs/manual/commands.md` (`/schedule` row); `docs/manual/configuration.md` (server reachability paragraph)

**Ratified design calls** (owner, 2026-12-10, unless marked):
- **Beat shape:** one `State` field replaces `Reachable`, `Answered` and `Throttled`; the raw flags are deleted, no parallel shape.
- **Loading server in the TUI:** footer shows `loading`, not `offline`; a submitted message is held and goes out when a beat comes back up; beats run at `heartbeat.OfflineInterval` while loading.
- **Firing gate:** every Driver (in-session `/schedule`, headless, daemon) refuses a Firing only when the state is absent (no HTTP reply).
- **Sub-agent notice debounce:** in time — fires only once failures have persisted at least `heartbeat.Interval` since the first failed landing.
- **Loading strings and tone** (writer, 2026-12-10): footer word `loading` in the offline slot and glyph, painted in the footer's warning tone; crossing notice `server loading its model (<endpoint>) — a message sent now waits until it is up`; loading→up reuses `server back online`.
- **Loading Sub-agent server** (writer, 2026-12-10): a loading beat is not landed (like throttled): routing keeps its last target and no failure counts.

**Regression check (2026-12-10, cdffc711e):**
- 1: guard folded (exact loading error text, one `apogee: ` prefix).
- 3: guard folded (decision: literals mapped by their consumer; compile-error acceptance, prose grep rule).
- 4: guard folded (decision: bool-shaped publish, kindOffline reused, wake waits; beatMayCount gate, crossing rule, picker/busy/upstreamBlockNote, notice file).
- 5: guard folded (short beat, observable hold, footer-row assertion).
- 6: guard folded (cold-start exemption kept, debounce reachable from driven runs, fallover reset); supersedes ADR 0045's count debounce (adr-0045-decision, amended 2026-09-02), amendment owned by item 9.
- 7: recast (decision: publish on every idle-folded State change; unbound-session parity; prose rule).
- 8: guard folded (restoreNewestSession call site, first submit or golden capture, wider acceptance).
- 9: guard folded (decision: adr-0045-amend-1210, workflows.md wake sentence; acceptance patterns, layout.md in the grep rule, `--title` on `know add`).
- Re-check round (2026-12-10, cdffc711e):
- 7: guard folded (publish extra State changes only while the footer is offline or loading, below-threshold online failure stays silent; signature fallout in schedule/wire_firing tests and item 4's loading test, TUI acceptance widened; footer-says-offline prose grep); decision: last-published tracker starts unpublished via an explicit flag, never zero-value Absent; CHANGELOG.md `/schedule` entry's "three crossings" half superseded (docs by item 9), its debounce half kept.

**Standing requirements:**
- skills: coding-standards
- Bubble Tea v2 names only (`tea.KeyPressMsg`, `msg.String()`).
- Tests that need a model script `internal/stubllm`; durations go through `internal/testtime`.
- Any authorized deviation from item text lands as a dated NOTES line under the item.

**Out of scope:**
- `fold-skips-loading-wait` (owner call on ADR 0105 still open), `server-move-resets-scattered`.
- Unifying the TUI's `offlineFailureThreshold` count with the delegation debounce.
- Any change to `heartbeat.Interval` or `heartbeat.OfflineInterval` values.

## 1. Discovery recognises a loading server — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the loading mark rides on the existing discoveryStatusError (a `loading` field; `Unwrap` now returns `[]error` — the StatusError, plus ErrUpstreamLoading when loading) rather than a second error type, so the one-prefix rendering rule stays in one place.
NOTES (2026-12-10): the table test scripts internal/stubllm (Discovery.Status/Body) rather than an httptest closure, per the house test rule; the plain-503 row carries a non-loading JSON body.

**What:**
**Goal:** A models-route reply that `isLoadingReply` accepts makes `Discover` return an error for which `errors.Is(err, provider.ErrUpstreamLoading)` is true and which still unwraps to a `*provider.StatusError` with code 503; any other non-200 reply is unchanged.
**Approach (assumed at the header base):** In `internal/provider/discovery.go` `discoverModels`, before the `discoveryStatusError` return, call `isLoadingReply(resp)` (same package, `client.go`); on true return an error wrapping both the 503 `StatusError` and the new exported sentinel `ErrUpstreamLoading`, whose text reads `upstream is still loading its model (HTTP 503)`. One loading rule: reuse `isLoadingReply`, never restate its body match.
**Regression guard.** The error's `Error()` is exactly `apogee: model discovery: upstream is still loading its model (HTTP 503)` — one `apogee: ` prefix, the step name kept (the rule `discoveryStatusError` exists for) — because it becomes `Beat.Failure`, the probe report (`probe/discovery.go` `Discover`) and the headless/daemon refusal (`firingNoActiveModel`); a plain `fmt.Errorf("%w: %w", …)` is not acceptable.
**Files:** internal/provider/discovery.go, internal/provider/discovery_test.go
**Read first:** internal/provider/discovery.go — discoverModels, discoveryStatusError; internal/provider/client.go — isLoadingReply, StatusError; internal/provider/discovery_test.go — TestDiscoverNon200IsAStatusError;
internal/heartbeat/heartbeat.go — beatFailure; internal/probe/discovery.go — Discover; cmd/apogee/wire_firing.go — firingConfig
**Tests:** table test in `discovery_test.go`: loading 503 body → `errors.Is` sentinel and `errors.As` StatusError 503, and a row asserting `err.Error()` equals the exact text above (as `TestDiscoverNon200IsAStatusError` does for 429); plain 503 → not the sentinel; 429 and 401 unchanged.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/provider/`
**Commit:** `feat(provider): discovery recognises a server still loading its model`

## 2. Heartbeat classifies a beat into a State — ✅ DONE (2026-12-10)

Depends on item 1.

**What:**
**Goal:** `internal/heartbeat` exports `type State` with values `Absent` (the zero value), `Rejected`, `Throttled`, `Loading`, `Up`, a `String()` and `func (State) Answered() bool` (true for every state but `Absent`); `Beat` has a `State` field that `Monitor.Beat` sets on every beat. The raw flags stay in this item.
**Approach (assumed at the header base):** In `Monitor.Beat` classify once: success → `Up`; `errors.Is(err, provider.ErrUpstreamLoading)` → `Loading`; `StatusError` 429 → `Throttled`; `*provider.TransportError` → `Absent`; any other error (a non-200 reply, an undecodable 200) → `Rejected`. Each `State` value's doc states its rule; the `Beat` doc names `State` as the one verdict consumers read.
**Files:** internal/heartbeat/heartbeat.go, internal/heartbeat/heartbeat_test.go
**Read first:** internal/heartbeat/heartbeat.go — Monitor.Beat, Beat, beatFailure; internal/heartbeat/heartbeat_test.go — TestBeatMarksA429Throttled, TestBeatAnsweredSeparatesADeadBoxFromAnUnusableReply;
internal/stubllm/script.go — Discovery (Status, Body); internal/stubllm/server.go — handleModels; cmd/apogee/upstream.go — upstreamHolder.Beat (the zero Beat must read as Absent)
**Tests:** a stubllm-backed table in `heartbeat_test.go` covering 200, loading 503, plain 503, 429, 401, undecodable 200, connection refused → expected `State`; `Answered()` per value.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/heartbeat/`
**Commit:** `feat(heartbeat): classify each beat into one State`

## 3. Every consumer reads Beat.State; the raw flags go — ✅ DONE (2026-12-10)

NOTES (2026-12-10): cmd/apogee/wire_server_test.go's unbound-session check ("want the zero Beat") reads `beat.State != heartbeat.Absent` rather than the literal map's `== heartbeat.Up`, since the test asserts the zero Beat and Absent is its State.
NOTES (2026-12-10): the Throttled rationale formerly on the Beat.Throttled field (Sub-agent routing reads a 429 as silence) moved onto the heartbeat.Throttled State doc; the Answered field's Firing-gate rationale already lives on State.Answered.
NOTES (2026-12-10): the cmd/apogee and internal/tui Acceptance steps were run without -race (the harness refused -race over a multi-test pattern in a heavy package on this machine); the -run patterns were widened to cover every converted test (cmd/apogee adds Rank|Naming|KeyMigrate|WireServer|Raise, internal/tui adds Picker). Both passed.

Depends on item 2.

**What:**
**Goal:** `heartbeat.Beat` has no `Reachable`, `Answered` or `Throttled` field; every production and test site reads or sets `State`; behaviour is unchanged.
**Approach (assumed at the header base):** Pure refactor, behaviour-preserving map: `Reachable` → `State == heartbeat.Up`; `Answered` → `State.Answered()`; `Throttled` → `State == heartbeat.Throttled`. A loading beat therefore keeps today's treatment (not up, answered). The `/schedule` latch closure in `cmd/apogee/schedule.go` builds `Beat{State: heartbeat.Absent}` when the latch says offline, else `Up` (item 7 changes this). Sites: `internal/tui/heartbeat.go` (`foldBeat`, `foldBeatMsg`, `resolvePendingSend` call), `cmd/apogee` `delegation.go`, `fallback.go`, `schedule.go`, `wire_firing.go`, `headless.go`, `daemonfire.go`, and every test literal — find them all with `grep -rnE '\.(Reachable|Answered|Throttled)\b|(Reachable|Answered|Throttled):' --include=*.go .` (the field names, not unrelated identifiers). `firingRouting.Reachable` is out of this item (item 7).
**Regression guard.** map each converted test literal by what its consumer reads — Reachable:true → Up; Answered:true without Reachable → Rejected, or Throttled when Throttled:true; a zero literal stays Absent.
Done is proved by the compiler, not the grep: removing the fields makes every remaining reader a compile error (`go build ./... && go vet ./...`). Prose rule: every Go comment that names a raw Beat flag is rewritten to `State` (`grep -rnwE 'Reachable|Answered|Throttled' --include=*.go cmd internal`, setting aside `firingRouting.Reachable` and words unrelated to the Beat) — including `wire_firing.go`'s "(Failure, Answered, Throttled)" and `internal/provider/discovery.go`'s "heartbeat.Beat.Answered is that distinction"; `console_open_test.go` (`isRuleAnswered`) and `mouse_test.go` (`CanBeAnswered`) are false positives, not sites.
**Files:** internal/heartbeat/heartbeat.go, internal/heartbeat/heartbeat_test.go, internal/tui/heartbeat.go, internal/tui/heartbeat_test.go, internal/tui/picker_test.go, internal/provider/discovery.go, internal/provider/discovery_test.go, cmd/apogee/delegation.go, cmd/apogee/delegation_test.go, cmd/apogee/fallback.go, cmd/apogee/fallback_test.go, cmd/apogee/schedule.go, cmd/apogee/wire_firing.go, cmd/apogee/wire_firing_test.go, cmd/apogee/headless.go, cmd/apogee/headless_test.go, cmd/apogee/daemonfire.go, cmd/apogee/upstream_test.go, cmd/apogee/entryrank_test.go, cmd/apogee/dial_test.go, cmd/apogee/wire_server_test.go, cmd/apogee/naming_test.go, cmd/apogee/keymigrate_test.go
**Read first:** internal/heartbeat/heartbeat.go — Beat; internal/tui/heartbeat.go — Model.foldBeat, resolvePendingSend; cmd/apogee/delegation.go — delegationWiring.observe;
cmd/apogee/wire_firing.go — firingConfig, firingRouting; cmd/apogee/fallback.go — fallbackLander.arrive; cmd/apogee/schedule.go — latch beat closure
**Tests:** existing tests, converted by the literal map above; no new behaviour.
**Acceptance:** `go build ./... && go vet ./... && go test -race -count=1 ./internal/heartbeat/ ./internal/provider/` then `go test -race -count=1 -run 'Delegation|Fallback|Firing|Schedule|Headless|Daemon|Upstream|Dial' ./cmd/apogee/` then `go test -race -count=1 -run 'Beat|Offline|Heartbeat|Footer' ./internal/tui/`; and `grep -rnE 'Beat\.(Reachable|Answered|Throttled)\b' --include=*.go .` prints nothing.
**Closes:** beat-flags-composed
**Commit:** `refactor(heartbeat): consumers read one Beat.State instead of raw flags`

## 4. The TUI shows a loading server as loading and holds the send — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the footer's loading tone rides a new `offlineTone footerTone` field on footerInput/footerLayout (error for `offline`, warning for `loading`), painted by footerLeft through theme.footerToneStyle, rather than inside offlineRun, which returns only text.
NOTES (2026-12-10): before the first bind while loading, upstreamSegments drops the "connecting…" model stand-in entirely and the offline slot's `loading` is the footer's one word for the state, so the footer never shows `loading` twice.
NOTES (2026-12-10): upstreamBlockNote's loading branch (the refusal /continue, /compact and /model meet) is worded `cannot send — server loading its model (<endpoint>)`, inline in the TUI; the plan named the branch but not its words.
NOTES (2026-12-10): entering loading publishes ReportUpstream(false, "") on every entry, from online as well as from offline; leaving it for Up publishes through the existing crossing; leaving it for a failure publishes only if that failure crosses offline.
NOTES (2026-12-10): a ⏎ while loading reuses checkThenSend unchanged, so it writes the same `checking <endpoint>…` note an offline ⏎ writes before the hold.
NOTES (2026-12-10): consequential edit — internal/tui/doc.go: made necessary by the loading fold changing the package doc's offline/held-send narration.

Depends on item 3.

**What:** Fixes `loading-server-shown-offline` (the TUI shows a loading server as offline and refuses sends).
**Goal:** A `Loading` beat never counts toward the offline debounce; the footer shows `loading` in the offline slot in the warning tone; the crossing into loading writes the loading notice once; a submitted message while loading is held and sent when a beat returns `Up`, and refused with the usual offline note when one returns `Absent` or `Rejected`; beats run every `heartbeat.OfflineInterval` while loading; before the first bind the footer shows `loading`, not `connecting…`.
**Approach (assumed at the header base):** `heartbeatState` in `internal/tui/heartbeat.go` gains a `loading` flag set in `foldBeat` on `Loading` (clears `offline`, leaves `failures` untouched) and cleared on any other state. `beatInterval` returns `OfflineInterval` while loading. The submit path (`blockedUpstream`, `checkThenSend`, `resolvePendingSend`) reuses the offline-recovery held-send fields (`sendPending`, `sendDraft`, `sendDue`) — no second hold mechanism; a `Loading` resolution re-holds and arms the next beat. `footerInput` gains `loadingLabel = "loading"` beside `offlineLabel`, painted by `offlineRun` (`footerfit.go`) in the warning tone. New `notice.ServerLoading(endpoint)` in `internal/notice` holds the crossing sentence (Ratified design calls). `/continue`, `/compact` and `/model` while loading behave as they do while offline.
**Regression guard.** entering or leaving loading publishes through today's bool-shaped ReportUpstream as not offline (offline=false, empty failure), item 7 reshapes that publish; the loading crossing notice uses the same NoticeKind as the existing `server offline — <failure>` crossing notice (no new kind, noticekind.go untouched); a workflow wake that waits while the footer says offline (docs/manual/workflows.md, the wake-waits-while-offline sentence) also waits while loading — item 4 finds that gate in code and extends it, item 9 owns the docs sentence.
Also binding: a Loading beat folds only when `m.engineHolds().beatMayCount()` holds (as `foldBeatFailure` gates), else it is ignored, so nothing moves mid-Exchange or mid-actuation. The crossing back is `offline || loading` for `sendDue`, `onlineNote` and `reportUpstream` (loading→Up sends the held draft and says `server back online`). `blockedUpstream` includes loading, so the wake (`wakeIfIdle`, workflow.go) and the flush retry (interject.go) wait too; `upstreamBlockNote` gets a loading branch (never "still connecting"); `modelSwitchBlocked` (picker.go) gets a loading rung; `busyWait` (busy.go) excludes loading as it excludes offline.
A held send whose check fails composes `notice.ServerOffline(endpoint, failure)` directly from that beat, whether or not it crossed offline; Throttled refuses the same way. `ServerLoading` lives in `internal/notice/serveroffline.go` (tests in `serveroffline_test.go`), and `internal/notice/doc.go`'s family list is updated.
**Files:** internal/tui/heartbeat.go, internal/tui/model.go, internal/tui/footerfit.go, internal/tui/picker.go, internal/tui/busy.go, internal/tui/heartbeat_test.go, internal/notice/serveroffline.go, internal/notice/serveroffline_test.go, internal/notice/doc.go
**Read first:** internal/tui/heartbeat.go — foldBeat, foldBeatFailure, resolvePendingSend, blockedUpstream, upstreamBlockNote; internal/tui/footerfit.go — footerInput.offlineRun;
internal/tui/picker.go — modelSwitchBlocked; internal/tui/busy.go — busyWait
**Tests:** in `internal/tui/heartbeat_test.go`: loading beats at idle never cross offline; a loading beat during an Exchange is ignored; footer renders `loading`; submit while loading holds, then an `Up` beat sends the draft and writes `server back online`; on an `everOnline` session a `Rejected` and a `Throttled` beat after loading each refuse with `notice.ServerOffline`; offline→loading and loading→Up each call ReportUpstream with `(false, "")`; `/model` and the busy line while loading; a wake waits while loading; `beatInterval` is `OfflineInterval` while loading.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/notice/` and `go test -race -count=1 -run 'Loading|Offline|Footer|Submit' ./internal/tui/`
**Commit:** `fix(tui): show a loading server as loading and hold the send until it is up`

## 5. Driven test: a loading server holds the send end to end — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the session states no beat (launchTUIOn, the guard's "beat 0" option), so it runs on heartbeat.OfflineInterval while loading and the held send goes out on that beat; the test checks at its start that each testtime.Budget wait is at least three loading cadences.
NOTES (2026-12-10): besides the plan's asserts, the test checks the footer never says `offline` while loading and that the final frame carries neither `cannot send` nor `server offline`.

Depends on item 4.

**What:**
**Goal:** A driven e2e test launches the TUI on a stubllm whose models route answers llama-server's loading 503, asserts the footer shows `loading` and the transcript the exact `notice.ServerLoading` sentence, submits a message, rebinds the stub as up on the same address, and asserts the held message is answered without a refusal line.
**Approach (assumed at the header base):** New test `TestE2ELoadingServerHoldsSend` in `cmd/apogee/e2e_offline_recovery_test.go`, built like `TestE2EOfflineRecoverySendsOnEnter` (`launchTUIOnBeating`, `awaitNotice`); loading reply via `stubllm.Discovery{Status: 503, Body: <the loading body reliability_test.go uses>}`.
**Regression guard.** Never `offlineRecoveryBeat` (an hour; a stated beat wins over `OfflineInterval`): launch with a short stated beat (`testtime.Fixed`, a few seconds) or beat 0 (`OfflineInterval` while loading), each wait a `testtime.Budget` well over that cadence. Make the hold observable: after submit, wait for the check's probe (`stub.Probes()` count rises) and assert the loading stub's `Requests()` is empty, then `Close` and `Serve` at once so the next beat is a whole cadence away. Assert the footer on `footerRow(t, drv.Frame())` (`e2e_smoke_test.go`), not via `awaitNotice(..., "loading")`; retype the loading body (provider's `loadingReplyBody` is an unexported test const).
**Files:** cmd/apogee/e2e_offline_recovery_test.go
**Read first:** cmd/apogee/e2e_offline_recovery_test.go — TestE2EOfflineRecoverySendsOnEnter; cmd/apogee/e2e_support_test.go — launchTUIOnBeating; cmd/apogee/e2e_seat_test.go — awaitNotice; cmd/apogee/e2e_smoke_test.go — footerRow;
internal/stubllm/server.go — Serve, Server.Close; internal/stubllm/log.go — Server.Probes, Server.Requests
**Tests:** the test above, with the hold asserted (probe seen, no chat request) before the rebind.
**Acceptance:** `go test -race -count=1 -run TestE2ELoadingServerHoldsSend ./cmd/apogee/`
**Closes:** loading-server-shown-offline
**Commit:** `test(e2e): a loading server holds the send until it is up`

## 6. The Sub-agent server's unavailable notice is debounced in time — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the e2e case `TestE2ESeatDelegationsLineSurvivesATargetDownBeat` takes the plan's alternative: its wait is rebudgeted to `delegationNoticeDebounce + 2*seatBeat + DefaultTimeout` rather than shortening the debounce, because shortening it from a driven run needs a `rootDeps` → `rootWiring` → `wire_live.go` seam in files outside this item's Files list; the case therefore runs about a minute longer. The `noticeDebounce` field exists (zero ⇒ `heartbeat.Interval`) and only unit tests set it today.
NOTES (2026-12-10): `failures int` is replaced by `failing bool` + `firstFailure time.Time` (a bool rather than `firstFailure.IsZero()`, so an injected clock may start anywhere); relist and Retarget did not reset the old count and do not reset the new run either (unchanged behaviour, out of scope).
NOTES (2026-12-10): consequential edit — cmd/apogee/delegation_test.go: `TestDelegationOneUnusableBeatDoesNotUnroute`'s doc comment named `delegationFailureThreshold` and a second consecutive failure, made false by replacing the count constant.
NOTES (2026-12-10): consequential edit — cmd/apogee/e2e_seat_test.go: the `seatBeat` doc comment named "the two failed beats the notice owes", made false by the time debounce.

Depends on item 3.

**What:** Regression from the offline-recovery plan (869045be8, c5351553d): every session beat is also a Sub-agent beat, so while the session's server is offline the count-based `delegationFailureThreshold` fires the unavailable notice ~10 s after the first failure instead of ~`heartbeat.Interval`.
**Goal:** The `sub-agents: <name> unavailable` notice fires only on a failed landing at least `heartbeat.Interval` after the first failed landing of the current run of failures, however often beats come; a successful landing resets the run; a `Loading` or `Throttled` beat is not landed.
**Approach (assumed at the header base):** `delegationWiring` in `cmd/apogee/delegation.go` gains a `now func() time.Time` (nil → `time.Now`, as `statsRecorder.now` does) and a `firstFailure time.Time` under `d.mu`; `land` replaces the `failures >= delegationFailureThreshold` test with `now().Sub(firstFailure) >= delegationNoticeDebounce` (`= heartbeat.Interval`) and drops the count constant. `observe` skips landing on `Loading` as it does on `Throttled`. Update the `observe` comment that ties the debounce to `Interval`.
**Regression guard.** The debounce applies to an ALREADY-ROUTED server only: a never-routed server's first state is still said on its first landing (keep `!d.routed ||` in `land`, replace only the count half). Every site that resets the failure run (`land`'s success branch and `fallover`) also clears `firstFailure`. The debounce is a `delegationWiring` field a driven run can shorten (zero ⇒ `heartbeat.Interval`); `TestE2ESeatDelegationsLineSurvivesATargetDownBeat` shortens it (or its wait is rebudgeted to debounce + 2*seatBeat + DefaultTimeout), and its "TWO consecutive failed beats (delegationFailureThreshold)" comment is rewritten. Supersedes ADR 0045's recorded count debounce (`adr-0045-decision`, amended 2026-09-02: `delegationFailureThreshold` (2) consecutive unusable beats); item 9 records the amendment.
**Files:** cmd/apogee/delegation.go, cmd/apogee/delegation_test.go, cmd/apogee/e2e_seat_test.go
**Read first:** cmd/apogee/delegation.go — delegationWiring, land, observe, fallover; cmd/apogee/delegation_test.go — testDelegationWiring; cmd/apogee/e2e_seat_test.go — TestE2ESeatDelegationsLineSurvivesATargetDownBeat;
cmd/apogee/serverstats.go — statsRecorder.now; .capcom/knowledge/decisions/adr-0045/adr-0045-decision.md
**Tests:** in `delegation_test.go` via `testDelegationWiring` with an injected `now`: failed landings 10 s apart → no notice before 60 s, notice at the first landing ≥ 60 s; a success between resets; a loading beat neither counts nor unroutes; fallover then one failed landing → no notice; a never-routed server's first unusable landing is still noticed. `TestDelegationNoticesOnlyOnARoutingStateChange`, `TestDelegationTwoUnusableBeatsUnroute` and `TestDelegationThrottledBeatKeepsTheLastVerdict` are converted to the injected `now` (second failure ≥ `heartbeat.Interval` after the first), keeping their per-beat assertions; `TestDelegationNoticesTheFirstStateEvenWhenItIsUnusable` and `TestE2ESeatFallbackNoteRidesTheResultWhenTheTargetIsDown` stay green unchanged. Must fail on the pre-item tree.
**Acceptance:** `go test -race -count=1 -run 'Delegation' ./cmd/apogee/` and `go test -race -count=1 -run 'TestE2ESeatDelegationsLineSurvivesATargetDownBeat|TestE2ESeatFallbackNoteRidesTheResultWhenTheTargetIsDown' ./cmd/apogee/`
**Closes:** delegation-notice-debounce-shrunk
**Commit:** `fix(delegation): debounce the sub-agent unavailable notice in time, not beats`

## 7. Every Driver refuses a Firing only when the server is absent — ✅ DONE (2026-12-10)

NOTES (2026-12-10): publish rule placement — the State-change publish while the footer stays offline lives in foldBeatFailure's already-offline branch; an Up beat also publishes when the last published State is not Up (a loading server that then failed once below the threshold clears the footer to online without a publish, and the next Up beat corrects the latch). The `/server` reset publishes Up and then clears the tracker, so the new server's first idle-folded beat publishes whatever it finds.
NOTES (2026-12-10): the loading publish carries the beat's own Failure text (`(Loading, failure)`); the rewritten loading test uses a loading beat with failure text rather than the shared empty loadingBeat() helper. Test names TestReportUpstreamPublishesTheThreeCrossingsOnly and TestReportUpstreamLoadingPublishesNotOffline kept as the plan names them; new tests TestReportUpstreamFirstBeatPublishesItsState and TestScheduleFiringUnboundAnsweredRefusesNoActiveModel added.

Depends on item 4.

**What:** Recast at the regression check (2026-12-10). Fixes `firing-refusal-drivers-disagree`: the in-session `/schedule` latch turns the footer's offline verdict into an absent beat, refusing Firings on servers that answered (401, 429, loading 503) where headless and the daemon run. Also removes the dead `firingRouting.Reachable` (`firing-reachable-dead-field`).
**Goal:** In-session, headless and daemon Firings are refused (with `notice.ServerOffline`) exactly when the beat's `State` is `Absent`; `firingRouting` has no `Reachable` field and its doc names `Beat.State` as the gate. As intended headless/daemon parity, an unbound session (no model) against a latched `Rejected` or `Loading` server refuses with `firingNoActiveModel` instead of `notice.ServerOffline`.
**Approach (assumed at the header base):** `tui.Options.ReportUpstream` carries the published beat's `heartbeat.State` instead of a bare offline bool (TUI caller in `internal/tui/heartbeat.go`, including loading crossings from item 4); `upstreamLatch` in `cmd/apogee/schedule.go` stores that state (unset reads `Up`) and the `/schedule` beat closure returns it. `raise` and `firingConfig` in `wire_firing.go` gate on `!State.Answered()` — one predicate for every Driver. Wire-up in `cmd/apogee/wire_options.go`.
**Regression guard.** ReportUpstream carries heartbeat.State and publishes whenever an idle-folded beat's State differs from the last published one while the footer's verdict is offline or loading (offline→loading, Rejected→Absent, Absent→Rejected included), plus today's crossings unchanged (a back-online crossing landing mid-actuation, which is not idle-folded, included), so the latch never goes stale while the footer stays offline; a below-threshold failure while the footer is online publishes nothing — keep that pin in the rewritten TestReportUpstreamPublishesTheThreeCrossingsOnly (the debounce half of CHANGELOG.md's `/schedule` entry, "the footer's own debounced one", survives; its "at its three crossings" half is superseded on purpose, docs owned by item 9). The TUI's last-published State tracker starts as "nothing published yet" (an explicit published flag beside it, never the State zero value Absent), so the first idle-folded beat always publishes and a session that starts up never latches Absent by default. Signature fallout: in TestScheduleFiringRefusesWhenOffline map `latch.report(true, f)`→`(heartbeat.Absent, f)` and `(false, "")`→`(heartbeat.Up, "")`; drop TestFiringConfigCarriesItsPrimaryObservation's `wantReachable` column, its assertion and its doc sentence; rewrite item 4's loading publish test to `(Loading, failure)`/`(Up, "")`. It names item 4's loading publish sites as the ones it reshapes; add internal/tui/heartbeat_test.go to Files and rewrite TestReportUpstreamPublishesTheThreeCrossingsOnly to the new publish rule; What states as intended headless/daemon parity that an unbound session (no model) against a latched Rejected or Loading server refuses with firingNoActiveModel instead of notice.ServerOffline, pinned by a schedule_test.go case; prose guard by rule — every comment describing ReportUpstream or upstreamLatch as an offline pair or "three crossings" (`grep -rn 'ReportUpstream\|upstreamLatch\|three crossings' internal/tui cmd/apogee`) and every comment saying a Firing is refused because the footer says offline (`grep -rn "footer says\|footer that says\|liveness flags\|footer's own verdict" cmd/apogee/schedule*.go`, plus a read of fire()'s comment blocks), and add internal/tui/doc.go and cmd/apogee/wire_live.go to Files
**Files:** cmd/apogee/schedule.go, cmd/apogee/schedule_test.go, cmd/apogee/wire_options.go, cmd/apogee/wire_firing.go, cmd/apogee/wire_firing_test.go, cmd/apogee/wire_live.go, internal/tui/heartbeat.go, internal/tui/heartbeat_test.go, internal/tui/tui.go, internal/tui/doc.go
**Read first:** internal/tui/heartbeat.go — reportUpstream, foldBeatFailure, foldServerSwitch, heartbeatState; cmd/apogee/schedule.go — upstreamLatch.report, scheduleWiring.fire beat closure;
cmd/apogee/schedule_test.go — TestScheduleFiringRefusesWhenOffline; cmd/apogee/wire_firing_test.go — TestFiringConfigCarriesItsPrimaryObservation
**Tests:** `schedule_test.go`: footer offline on an absent server → in-session Firing refused with the exact `notice.ServerOffline` text; footer offline on a 401 server and on a loading server → the Firing runs; a 401 latch followed by the server going absent while the footer stays offline → refused with `notice.ServerOffline`; an unbound session (binding Model "") with a latched Rejected or Loading state → refused with `firingNoActiveModel`. `internal/tui/heartbeat_test.go`: `TestReportUpstreamPublishesTheThreeCrossingsOnly` rewritten to the State-change publish rule, still pinning that a below-threshold failure on an online session publishes nothing; a cold start's first idle-folded beat and the first one after `/server` each publish their State (an `Absent` one included); item 4's loading publish test rewritten to `(Loading, failure)`/`(Up, "")`. Keep `TestScheduleFiringRefusesWhenOffline` (its `latch.report` calls mapped to State) and `TestRaiseRefusesWhenOffline` green; `TestFiringConfigCarriesItsPrimaryObservation` loses its `wantReachable` column, assertion and doc sentence. New tests must fail on the pre-item tree.
**Acceptance:** `go build ./... && go test -race -count=1 -run 'Schedule|Firing|Raise' ./cmd/apogee/` and `go test -race -count=1 -run 'Offline|Upstream|Loading' ./internal/tui/`
**Closes:** firing-refusal-drivers-disagree; firing-reachable-dead-field
**Commit:** `fix(schedule): refuse an in-session Firing only when the server is absent, as every Driver does`

## 8. E2E goldens wait for the unknown-window line — ✅ DONE (2026-12-10)

NOTES (2026-12-10): cmd/apogee/e2e_outcome_test.go needed no edit — its only golden driver comes from restoreNewestSession, which now waits inside itself; the helper's wait text is the head of notice.WindowUnknown cut at " —" (the full sentence wraps across rows).

**What:**
**Goal:** One shared e2e helper waits for the `notice.WindowUnknown` line, and every e2e test whose golden under `cmd/apogee/testdata/frames/` shows that line calls it on each driver it frames (fresh launch, relaunch, restore) before its first submit.
**Approach (assumed at the header base):** Add `awaitWindowNote(t, drv)` beside `waitIdle` in `cmd/apogee/e2e_approval_test.go`, waiting on a prefix of `notice.WindowUnknown` taken from the constant, not retyped. Replace the inline wait in `TestE2EWorkflowStages`. Callers: `TestE2EPopupFramesLists` (incl. the `sess.Relaunch()` driver), `TestE2EPopupFramesPrompts`, `TestE2EDelegationStepCap`, `TestE2EOutcomeCancelledDelegationCarriesTheFailureTone` (the `restoreNewestSession` driver), `toolsFoldFrame`. Rule that finds every site: `grep -l "context window unknown" cmd/apogee/testdata/frames/*` — each golden it lists maps to a test that must call the helper.
**Regression guard.** The Goal's "before its first submit" binds as "before its first submit or golden capture, whichever comes first" — in practice straight after `waitIdle` / launch (popup-dropdown is captured after `drv.Type("/")` with no submit). For the restored driver the call site is INSIDE `restoreNewestSession`, between its `WaitText("Send a message")` and its `/sessions` submit (after resume `replaceFirstContactLines` re-places the line, so a wait after the helper returns proves nothing); all of its callers get the line.
**Files:** cmd/apogee/e2e_approval_test.go, cmd/apogee/e2e_workflow_stages_test.go, cmd/apogee/e2e_popups_test.go, cmd/apogee/e2e_delegation_test.go, cmd/apogee/e2e_outcome_test.go, cmd/apogee/e2e_toolsfold_test.go
**Read first:** cmd/apogee/e2e_approval_test.go — waitIdle; cmd/apogee/e2e_delegation_test.go — restoreNewestSession, TestE2EDelegationStepCap; cmd/apogee/e2e_popups_test.go — TestE2EPopupFramesLists;
cmd/apogee/e2e_toolsfold_test.go — toolsFoldFrame; cmd/apogee/e2e_workflow_stages_test.go — TestE2EWorkflowStages; internal/tui/model.go — replaceFirstContactLines; internal/notice/window.go — WindowUnknown
**Tests:** the listed tests, goldens unchanged, plus every test that runs through a changed helper (`toolsFoldFrame`, `restoreNewestSession`).
**Acceptance:** `go test -race -count=1 -run 'TestE2EWorkflowStages|TestE2EPopupFrames|TestE2EDelegationStepCap|TestE2EOutcomeCancelledDelegation|TestE2EToolsUmbrellaFolds|TestE2EToolsUmbrella|TestE2EToolsFold|TestE2EDelegationRecordSurvivesAKill' ./cmd/apogee/`
**Closes:** golden-window-notice-race
**Commit:** `test(e2e): goldens wait for the unknown-window line through one helper`

## 9. Docs: the state, the loading footer, the debounce and the Firing rule — ✅ DONE (2026-12-10)

NOTES (2026-12-10): configuration.md's launcher paragraph ("a load that timed out … can show offline briefly until the server answers") gained "then `loading` while it loads its model", and layout.md's busy-indicator `connecting…` sentence now names the loading session as one it never shows on; both are hits of the item's manual-site grep rule.

NOTES (2026-12-10): the manual's Sub-agent routing text never described the unavailable notice's count debounce, so the time debounce is recorded in the ADRs (adr-0045-amend-1210, adr-0024-amend-1210) only; commands.md's loud-notice list is unchanged (the loading notice reuses the offline kind's phrase). CHANGELOG.md's earlier `/schedule` "three crossings" wording is left to the closeout (shared record; item 7's entry supersedes it).

Depends on items 4, 6, 7.

**What:**
**Goal:** The glossary Note "Heartbeat" names `Beat.State` and its five values; ADR 0024 carries a dated amendment `adr-0024-amend-1210` (named on its Status line and in its reading-order list) recording the State, loading-is-not-offline, the time-based Sub-agent debounce and the absent-only Firing gate; `docs/manual/configuration.md` describes the `loading` footer and the held send; `docs/manual/commands.md`'s `/schedule` row states the absent-only rule for every Driver.
**Approach (assumed at the header base):** `capcom know add --id adr-0024-amend-1210 --parent adr-0024`; edit the glossary Note in place. Rule that finds every manual site: every sentence in `docs/manual/` describing the footer's offline marker, the beat cadence, or when a Firing is refused (`grep -rn "offline" docs/manual/`).
**Regression guard.** also amend ADR 0045 with a dated child Note adr-0045-amend-1210 recording that the Sub-agent unavailable notice's count debounce is now a time debounce of heartbeat.Interval (named on its Status line and reading-order list), and own the docs/manual/workflows.md wake-while-loading sentence
Also binding: `capcom know add` needs `--title` (e.g. `--title "ADR 0024 amendment of 2026-12-10: …"`, in the style of adr-0024-amend-1205; likewise for adr-0045-amend-1210). The manual-site rule extends to the TUI spec: `grep -rn "offline" docs/manual/ layout.md docs/layout/`, and every hit it changes joins Files (layout.md's footer `✦ offline` slot now also reads `loading` in the warning tone). The loading notice reuses the offline NoticeKind (item 4), so no new loud-kind doc phrase is owed.
**Files:** .capcom/knowledge/glossary/glossary-probing/heartbeat.md, .capcom/knowledge/decisions/adr-0024.md, .capcom/knowledge/decisions/adr-0024/adr-0024-amend-1210.md, .capcom/knowledge/decisions/adr-0045.md, .capcom/knowledge/decisions/adr-0045/adr-0045-amend-1210.md, docs/manual/configuration.md, docs/manual/commands.md, docs/manual/workflows.md, layout.md
**Read first:** .capcom/knowledge/glossary/glossary-probing/heartbeat.md — Beat, `Reachable: false` sentence; .capcom/knowledge/decisions/adr-0024.md — Status line, reading-order list; .capcom/knowledge/decisions/adr-0024/adr-0024-amend-1205.md — frontmatter shape;
docs/manual/configuration.md — server reachability paragraph (servers: entry `name`); docs/manual/commands.md — `/schedule` row, loud-notice list; internal/tui/noticekind_test.go — TestLoudKindsNamedInDocs, loudKindPhrases; layout.md — footer `✦ offline` marker
**Tests:** none (docs); drift tests stay green.
**Acceptance:** `capcom check` and `capcom know show adr-0024-amend-1210` and `capcom know show adr-0045-amend-1210` and `go test -race -count=1 -run 'Manual|Readme' ./internal/tools/` and `go test -race -count=1 -run 'ManualDocumentsEverySettingsKey|Docs' ./cmd/apogee/` and `go test -race -count=1 -run 'NoticeKind|LoudKindsNamedInDocs' ./internal/tui/`
**Commit:** `docs(heartbeat): record the beat State, the loading footer and the Firing rule`
