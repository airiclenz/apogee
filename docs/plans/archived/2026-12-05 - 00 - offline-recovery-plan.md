# Offline recovery: a returning server is picked up at once

**Goal:** a TUI session marked offline notices a server that has come back within seconds, not on the next 60 s beat. Pressing ⏎ while offline checks the server at once and sends the message if it answers; the background heartbeat re-checks every 10 s while offline. Going offline (the debounce that keeps a busy server from being called dead) is unchanged.
**Date:** 2026-12-05
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** bd7dfeff5
**Closes:** offline-recovery-slow

**Sources:**
- `capcom show offline-recovery-slow`
- `capcom know show "ADR 0024" --with-children` (D2 cadence and landed-beat re-arm; D7 offline debounce)
- `capcom know show heartbeat` (glossary)
- `docs/design/test-drivers.md` §Writing a new e2e test; `capcom know show adr-0062-amend-1118`

**Ratified design calls:**
- **⏎ while offline:** starts an immediate check and adds one `checking <endpoint>…` note; if the server answers, the message is sent at once, but only when the box still holds the exact text it held at ⏎; if the check fails, the usual offline refusal note follows; ⏎ again while a check is pending adds no note and no check. (owner, 2026-12-05)
- **Offline cadence:** while marked offline the heartbeat re-checks every 10 s, timed from the last landed beat; a named constant, not a config key; online cadence stays 60 s. (owner, 2026-12-05)
- **Scope of auto-send:** only a typed message (the submit path) is sent on recovery. `/continue`, `/compact` and `/model` while offline also start the immediate check but keep today's refusal and are not re-run. (writer, from the owner's call)

**Standing requirements:**
- skills: coding-standards
- Tests that need a model use `internal/stubllm` (+ `internal/tuitest` for the TUI); never an `httptest` upstream closure.
- On this Pi: run tests only narrowed, `GOMEMLIMIT=2GiB go test -race -count=1 -run TestX ./<pkg>/`; never a package pattern, never two runs at once.
- Durations in tests go through `internal/testtime`.

**Out of scope:**
- The going-offline debounce (`offlineFailureThreshold`, `foldBeatFailure` crossing rule) and `provider.DiscoveryTimeout`.
- Headless and daemon Firings (they take a fresh one-shot beat per Firing; no stale state).
- Making `heartbeat.Interval` or the offline cadence configurable.

**Regression check (2026-12-05, bd7dfeff5):**
- 1: guard folded (writer decision: the Init beat counts as in flight).
- 2: guard folded.
- 3: recast (writer decision: send on recovery in `foldBeatMsg` after item 1's follow-up; supersedes ADR 0024 D7's refusal at ⏎).
- 4: guard folded.
- 5: guard folded (the amendment names D2 and D7).
- 3 (re-check, regression-3): guard folded (writer decision: a send is proved by running the returned Cmd, never by fakeEngine counters after Update alone; plus the `TestE2EColdStartHeartbeat` fold and the stale-comment rule).

## 1. Single-flight on-demand beat in the TUI — ✅ DONE (2026-12-05)

**What:**
**Goal:** the TUI has one entry point that asks for a beat now; it never has two beats of the live chain in flight, and a request made while a beat is in flight is answered by that beat's landing (plus at most one immediate follow-up when that landing failed).
**Approach (assumed at the header base):** in `internal/tui/heartbeat.go` add `inFlight` and `wanted` fields to `heartbeatState`. Whatever issues a beat of the live chain (`beatCmd` from the tick fold in `model.go`'s `heartbeatTickMsg` case, and `armBeat`) sets `inFlight`; `foldBeatMsg` clears it only for `msg.gen == m.hb.gen` (a retired chain's landing must not clear the live chain's flag). New `requestBeat()` (pointer receiver, called in a statement of its own per ADR 0011): if `!observesUpstream()` → nil; if `inFlight` → set `wanted`, return nil; else `armBeat()` (the gen bump retires the pending tick, so the chain stays one chain). In `foldBeatMsg`, when `wanted` and the landed beat failed, clear `wanted` and issue one `armBeat` instead of the normal `beatTick`; when it succeeded, clear `wanted` and re-arm normally. Same shape as `refreshGit` (`gitstatus.go`) — reuse the idea, no shared helper.
**Regression guard.** The start-up (Init) beat counts as a beat in flight — the wired heartbeat's initial state marks inFlight, so a requestBeat before the first landing only sets wanted and never issues a second beat; fold regression-1's guards for items 1 and 3 together on this premise. Concretely: seed `hb.inFlight = true` in `newModel` beside `m.hb.gen = 1` whenever Init's `beatCmd` will be non-nil (`observesUpstream() && !prebound`), since Init's value receiver cannot mark it; every other issuing site sets `inFlight` only when the issued Cmd is non-nil (`inFlight = cmd != nil`, as `refreshGit` does).
**Files:** internal/tui/heartbeat.go; internal/tui/model.go; internal/tui/heartbeat_test.go
**Read first:** internal/tui/heartbeat.go — armBeat, beatCmd, foldBeatMsg, heartbeatState; internal/tui/model.go — newModel (hb.gen = 1), Init; internal/tui/gitstatus.go — refreshGit; internal/tui/heartbeat_test.go — fakeHeartbeat
**Tests:** in `heartbeat_test.go` with the `fakeHeartbeat` seam: `TestRequestBeatIssuesOneBeatNow`, `TestRequestBeatWhileInFlightIssuesNone`, `TestRequestBeatAfterFailedInFlightBeatFollowsUpOnce`, `TestRetiredBeatLandingKeepsInFlight`, `TestRequestBeatBeforeFirstLandingIssuesNone` (a fresh wired Model: requestBeat before Init's beat lands sets `wanted` and returns nil).
**Acceptance:**
- `go build ./internal/tui/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestRequestBeat|TestRetiredBeatLanding|TestBeatChain|TestBeatTick' ./internal/tui/`
**Commit:** `feat(tui): add a single-flight on-demand heartbeat beat`

## 2. Re-check every 10 s while offline — ✅ DONE (2026-12-05)

NOTES (2026-12-05): comments that name heartbeat.Interval for non-offline cadences were left as written — tui/heartbeat.go's offlineFailureThreshold window (going offline runs on the online cadence), the rebind-retry and pin comments (rebinds happen on reachable beats), the heartbeat package's TotalSlots/EffortSupport field comments, and cmd/apogee/delegation.go's observe comment (still true of Interval; the no-overlap rule holds offline by the landed-beat re-arm, which OfflineInterval's doc now states).

NOTES (2026-12-05): foldBeatMsg's doc comment ("Interval after the beat landed") also updated to name both cadences — a site the Finder's grep pattern missed.

**What:**
**Goal:** while the TUI is marked offline and no host interval is stated, the next beat is armed `heartbeat.OfflineInterval` (10 s) after the last landing; online it stays `heartbeat.Interval`; a host-stated `Options.BeatInterval` still wins in both states.
**Approach (assumed at the header base):** add `const OfflineInterval = 10 * time.Second` to `internal/heartbeat/heartbeat.go` with a comment that overlap stays impossible because the chain re-arms from the landed beat (ADR 0024 D2), so this constant need not outlast `provider.DiscoveryTimeout`. `beatInterval()` in `internal/tui/heartbeat.go` returns `opts.BeatInterval` when > 0, else `heartbeat.OfflineInterval` when `m.hb.offline`, else `heartbeat.Interval`. Update the `beatInterval` and `Interval` doc comments.
**Regression guard.** Every comment that names `heartbeat.Interval` (or "every Interval") as the TUI chain's cadence also names `OfflineInterval` — at base `tui.go` (re-arm and `Options.BeatInterval` comments), `messages.go` (`heartbeatTickMsg`), `heartbeat.go` (the "one line every heartbeat.Interval while a server is down" comment), `cmd/apogee/wire_live.go` and the `internal/heartbeat` package doc. Finder: `grep -rn 'heartbeat\.Interval\|every Interval\|fixed cadence' internal/tui internal/heartbeat cmd/apogee --include=*.go`; comments about other cadences stay.
**Files:** internal/heartbeat/heartbeat.go; internal/heartbeat/heartbeat_test.go; internal/tui/heartbeat.go; internal/tui/heartbeat_test.go; internal/tui/tui.go; internal/tui/messages.go; cmd/apogee/wire_live.go
**Read first:** internal/tui/heartbeat.go — beatInterval, beatTick; internal/heartbeat/heartbeat.go — Interval, package doc; internal/heartbeat/heartbeat_test.go — TestIntervalOutlastsOneDiscoveryProbe; internal/tui/heartbeat_test.go — TestBeatTickRunsOnTheStatedInterval; internal/tui/tui.go — Options.BeatInterval; internal/tui/messages.go — heartbeatTickMsg
**Tests:** `TestOfflineIntervalShorterThanInterval` (heartbeat pkg); `TestBeatIntervalOfflineUsesOfflineCadence` and `TestStatedBeatIntervalWinsWhileOffline` (tui).
**Acceptance:**
- `go build ./internal/heartbeat/ ./internal/tui/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/heartbeat/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestBeatInterval|TestStatedBeatInterval|TestOfflineDebounces' ./internal/tui/`
**Commit:** `feat(heartbeat): re-check every 10 s while the server is offline`
Depends on item 1.

## 3. ⏎ while offline checks now and sends on recovery — ✅ DONE (2026-12-05)

**What:** Recast at the regression check (2026-12-05).
**Goal:** a ⏎ on a typed message while the session is offline adds one `checking <endpoint>…` note and starts a beat at once; when that beat crosses online and the box still holds exactly the text it held at ⏎, the message is submitted as if ⏎ were pressed then; when it fails, the `upstreamBlockNote()` refusal is added; ⏎ again while the check is pending adds nothing. `/continue`, `/compact` and `/model` refused offline also call `requestBeat`, refusal unchanged. Fixes `offline-recovery-slow` (sends refused long after the server returned).
**Approach (assumed at the header base):** in `model.go`'s submit, the `blockedUpstream()` branch: when `m.hb.offline` (not the still-connecting or prebound case), if a pending send already exists return nil; else record `hb.pendingSend` = the box text, add the checking note, and `requestBeat()`. In `foldBeat`'s offline→online crossing, if a send is pending, only record whether the box text still equals it; `foldBeatMsg` then clears it and, on a match, runs the send (so `exchangeRefusal` and every other gate still apply); otherwise nothing. A failed landing resolves the pending send in `foldBeatMsg` as the guard below orders. A server move clears `pendingSend` (see the guard). `commandrun.go` (`opensExchange` refusal) and `picker.go` (`pickAdvertisedModel`, on a `modelSwitchBlocked` refusal) call `requestBeat()` beside their note. Update the submit comment that says ⏎ must be pressed again, and every other comment the guard below names. The checking note's wording lives beside `upstreamBlockNote` in `heartbeat.go`.
**Regression guard.** The send on recovery runs in foldBeatMsg after item 1's wanted/follow-up handling (a failed landing with wanted set issues the follow-up beat and keeps pendingSend; the refusal note is added only when that follow-up also fails or no follow-up was owed), and a refused verb reached while still connecting (not yet offline) only calls requestBeat, which by item 1 never stacks a beat.
Also binding (regression-1, folded with item 1 per that decision): `foldBeat` (returns only a Model) just records the matching crossing; `foldBeatMsg` returns `tea.Batch(sendCmd, next.beatTick())`. Send through `sendAtIdle`, not `submit`, and only when `m.state == stateIdle`, `!m.watch.isActive`, `!m.inRunView()` and no pane is up; otherwise drop the pending send and leave the box untouched. Track "a send is pending" with its own bool (or a pointer) apart from the text, so a ⏎ on an empty box with held rows or images pends once. Clear it only on a server move — `foldServerSwitch`'s wholesale `hb` reset, `followFallback`, `foldServerBind` — never in `armBeat` or `requestBeat`. In `picker.go`, `pickAdvertisedModel` batches `requestBeat`'s Cmd with `pickerNote`'s (`modelSwitchBlocked` is a value-receiver predicate). This supersedes ADR 0024 D7's refusal at ⏎ with the message kept in the box (`adr-0024-decision.md`, D7); item 5's amendment records it.
Also binding (regression-3, writer decision): a test proving a send did or did not happen asserts it by running the returned tea.Cmd until the worker's Submit reaches the fakeEngine (or by the model's own worker-started state), never by fakeEngine counters after Update alone — Engine Submit/Compact run inside the worker Cmd (internal/tui/worker.go), so a counter-only check cannot fail.
Also binding (regression-3): `TestE2EColdStartHeartbeat` (`e2e_test.go`) — while the server is still down, fold the ⏎'s returned beat (`firstBeat(t, cmd)`), then assert the refusal note and the kept input; the later up beat then finds no pending send and the rest of the test runs unchanged. Rewrite every comment claiming an offline typed send is simply refused, waits for a second ⏎, or that the verbs behave exactly as a typed message (finder: `grep -rn 'blockedUpstream\|exactly as a typed message\|sends the very same\|STAYS IN THE BOX' internal/tui --include=*.go`); comments about the hold, wake and flush gates stay.
**Files:** internal/tui/model.go; internal/tui/heartbeat.go; internal/tui/prebound.go; internal/tui/commandrun.go; internal/tui/command.go; internal/tui/doc.go; internal/tui/picker.go; internal/tui/heartbeat_test.go; internal/tui/e2e_test.go
**Read first:** internal/tui/model.go — submit; internal/tui/heartbeat.go — foldBeatMsg, foldBeat, foldBeatFailure; internal/tui/interject.go — sendAtIdle;
internal/tui/picker.go — pickAdvertisedModel; internal/tui/heartbeat_test.go — TestSubmitBlockedOfflineKeepsInput; internal/tui/e2e_test.go — TestE2EColdStartHeartbeat
**Tests:** `TestSubmitOfflineChecksAndSendsOnRecovery`, `TestSubmitOfflineEditedDraftNotSent`, `TestSubmitOfflineFailedCheckRefuses`, `TestSubmitOfflineRepeatEnterAddsNothing`, `TestSubmitOfflineSendsAfterFollowUpBeat` (in-flight beat fails, the owed follow-up lands online: sent, no refusal note), `TestSubmitOfflineNotSentFromRunViewOrWatch`, `TestSubmitOfflineHeldRowsOnlyPendsOnce`, `TestSubmitOfflineServerMoveDropsPending`, `TestContinueOfflineRequestsBeat` (with `/compact` and `/model` subcases), `TestContinueOfflineWhileConnectingStacksNoBeat` (each proving sent / not sent per the guard: by running the returned Cmd or by `m.state`); update `TestE2EColdStartHeartbeat` per the guard; keep `TestRecoveryNotesOnce` passing, and in `TestSubmitBlockedOfflineKeepsInput` assert no worker by `m.state` (or `eng.submitted` only after running the returned Cmd) rather than `cmd == nil`, fold a down beat before the refusal and endpoint assertions, and count the endpoint in the refusal note only.
**Acceptance:**
- `go build ./internal/tui/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestSubmitOffline|TestSubmitBlocked|TestRecoveryNotesOnce|TestContinueOffline|TestWakeWaitsWhileOffline|TestFailedOwedBeat|TestE2EColdStartHeartbeat' ./internal/tui/`
**Commit:** `fix(tui): check the server at once when a send is refused offline`
Depends on items 1, 2.

## 4. Driven e2e: server down, back up, ⏎ sends — ✅ DONE (2026-12-05)

NOTES (2026-12-05): owner decision — production fix in this item: resolvePendingSend no longer returns tea.Batch(send, beatTick()); it batches the send with a Cmd returning beatRearmMsg{gen}, whose fold (foldBeatRearm) arms beatTick() alone on the live chain and is inert on a retired one, so single-flight and the generation guard from item 1 hold. This resolves the run's FOLLOW-UP about resolvePendingSend batching the tick (bubbletea v2's batch goroutine waited on the hour-long tick, which tuitest.CheckLeaks flagged).

NOTES (2026-12-05): the equivalent the DECISION allows needs three files beyond heartbeat.go: internal/tui/messages.go (the beatRearmMsg type beside heartbeatTickMsg, plus its tea.Msg assertion), internal/tui/model.go (its Update case beside heartbeatTickMsg) and internal/tui/watch.go (routed to the owner with the other heartbeat Msgs, so a rearm landing after the human enters watch is not dropped and the chain does not stop).

NOTES (2026-12-05): new unit test TestSubmitOfflineRecoveryArmsTickUnbatched (heartbeat_test.go) pins it: the recovery landing's batch carries a beatRearmMsg on the live gen, its fold's Cmd yields heartbeatTickMsg directly (not a batch), and a stale-gen rearm arms nothing; confirmed failing against the old tea.Batch(send, tick) form.

NOTES (2026-12-05): TestE2EOfflineRecoverySendsOnEnter is not t.Parallel — the reserved port is released before stubllm.Serve binds it, and a parallel test's ephemeral listener could take it in between.

**What:**
**Goal:** a `tuitest` + `stubllm` test drives a session whose server is down at start (offline note), brings the server back on the same address, presses ⏎ on a typed message, and sees the reply rendered well before the session's stated beat interval elapses.
**Approach (assumed at the header base):** in `cmd/apogee/`, reserve an address, launch through the `launchTUIOnBeating` / `e2eSession` helpers in `e2e_support_test.go` with a long stated beat (`testtime.Fixed(time.Hour)`, see the guard) so only the on-demand check can explain recovery; "up" is `stubllm.Serve(ctx, addr, script)` on that address. Wait with `tuitest.Within(...)` sized well under the beat. No new stubllm feature, no `httptest` handler.
**Regression guard.** `testtime.Budget` scales with `APOGEE_TEST_TIME_SCALE`, so the stated beat is `testtime.Fixed(time.Hour)` (or derived as ≥10× the wait budget) and the test `t.Fatalf`s at its start if the budgeted wait is not well under the beat. `stubllm.Serve` registers no cleanup: call `t.Cleanup(stub.Close)` right after it, as `e2e_newcomer_test.go` does. Reserve the port with the package's `freePort` (`wire_settings_test.go`) and pass nil as `launchTUIOnBeating`'s stub.
**Files:** cmd/apogee/e2e_offline_recovery_test.go
**Read first:** cmd/apogee/e2e_support_test.go — launchTUIOnBeating, e2eGuards; internal/stubllm/server.go — Serve, Server.Close; cmd/apogee/wire_settings_test.go — freePort; cmd/apogee/e2e_smoke_test.go — submit, awaitPrompt; cmd/apogee/e2e_seat_test.go — awaitNotice
**Tests:** `TestE2EOfflineRecoverySendsOnEnter`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run TestE2EOfflineRecoverySendsOnEnter ./cmd/apogee/`
**Commit:** `test(tui): drive offline recovery on Enter end to end`
Depends on item 3.

## 5. Record the recovery rule in the ADR, glossary and manual — ✅ DONE (2026-12-05)

NOTES (2026-12-05): adr-0024.md's summary sentence said the heartbeat runs "on a fixed cadence"; reworded to "a named cadence (shorter while the server is offline)" beside the Status-line and reading-order additions, per the item's regression-guard sweep. adr-0024-decision.md (D2, D7) left as written: the amendment names both as superseded in part.

NOTES (2026-12-05): the amendment and internal/tui/doc.go describe the shipped beatRearmMsg re-arm (item 4): the landing that sends on recovery arms the next tick through beatRearmMsg rather than batching it beside the send.

NOTES (2026-12-05): no CHANGELOG entry: items 2 and 3 already carry the user-facing entries; this item is docs only.

**What:**
**Goal:** ADR 0024, the heartbeat glossary Note, the manual and the TUI package doc state the offline cadence (10 s), the on-demand check on ⏎ and the send-on-recovery rule; no doc or comment still says recovery waits for the next ~60 s beat or that a refused message must be sent again by hand.
**Approach (assumed at the header base):** add `adr-0024-amend-1205` (`capcom know add --id adr-0024-amend-1205 --parent adr-0024`) recording the three ratified calls; name it on ADR 0024's Status line and in its reading-order list. Amend the `heartbeat` Note (`.capcom/knowledge/glossary/glossary-probing/heartbeat.md`): "runs unasked" gains "and also at once when a refused send asks". Update `docs/manual/configuration.md` (the "about every 60 seconds … a minute or so later" passage) and `internal/tui/doc.go`'s heartbeat section. Rule for the sweep: every doc or comment stating the recovery wait or the re-press — find with `grep -rnE 'minute or so|every 60 seconds|heartbeat recovers|press(es)? ⏎ again|next beat' docs/manual internal/tui/*.go internal/heartbeat .capcom/knowledge/glossary` (exclude `_test.go`; historical text stays).
**Regression guard.** The sweep also covers every doc or comment that calls the cadence fixed or derived from `DiscoveryTimeout`, or says the beat runs only unasked: `grep -rnE 'fixed cadence|runs unasked|strictly shorter|by construction' internal/heartbeat .capcom/knowledge/glossary .capcom/knowledge/decisions/adr-0024` (the 10 s offline cadence is shorter than the 30 s `DiscoveryTimeout`). The amendment supersedes in part ADR 0024 D2 (its property now holds online only) and D7 (the refusal at ⏎ with the message kept in the box, `adr-0024-decision.md`), naming both.
**Files:** .capcom/knowledge/decisions/adr-0024.md; .capcom/knowledge/decisions/adr-0024/adr-0024-amend-1205.md; .capcom/knowledge/glossary/glossary-probing/heartbeat.md; docs/manual/configuration.md; internal/tui/doc.go; internal/heartbeat/heartbeat.go
**Read first:** .capcom/knowledge/decisions/adr-0024.md — Status line, reading-order paragraph; .capcom/knowledge/decisions/adr-0024/adr-0024-decision.md — D2 cadence, D7 offline blocks; .capcom/knowledge/glossary/glossary-probing/heartbeat.md — cadence sentence; docs/manual/configuration.md — servers: heartbeat passage; internal/tui/doc.go — upstream heartbeat section; internal/heartbeat/heartbeat.go — package doc
**Tests:** none (docs).
**Acceptance:**
- `capcom check`
- `capcom know show "ADR 0024" --with-children | grep -n 1205`
- `go build ./internal/tui/`
**Commit:** `docs: record the offline re-check cadence and send-on-recovery rule`
Depends on item 3.
