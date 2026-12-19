# apogee, June to December 2026: what was done, what it brought, what next

State: apogee `25e06f6bc`, apogee-sim `6552bc6`, 2026-12-19. Paths start with the repository name. Nothing was built, run or changed for this report.

**Labels.** *Measured*: a benefit or harm was counted or benched. *Tested*: it works, its benefit was never measured. *Judgement*: an opinion, with its owner. "Counted here" means counted for this report from git or from the bench traces on the owner's Mac. No bench verdict is proven; every December figure is a hint (apogee-sim `bench-results`).

**Terms.**
- **Reaction**: a script or built-in step that acts at a fixed moment of apogee's loop. Its predecessor was called a Mechanism.
- **Floor guard**: one of seven built-in repairs that are always on, such as the retry after an empty reply.
- **Bypass**: the setting that switches off steering Reactions but keeps the Floor guards.
- **Stock**: apogee as shipped. **Arm**: one configuration in a bench run.
- **bwrap**, **landlock**: the two Linux tools the fence uses.
- **Empty reply**: reasoning only, no text and no tool call. **Abort**: apogee gives up after its retries of one. **Stall**: a run that ends before it wrote anything.

## 1. The picture in short

1. In six months: 6,127 commits, 457 archived plans, 697 closed issues and 59 releases since v0.8.0 (counted here).
2. apogee works: a fence on three systems, sessions, undo, sub-agents, a fast screen, headless runs. Almost all of that is tested, not measured.
3. The founding idea, small nudges that lift small models, has no measured benefit inside apogee so far. The full set failed its gate twice on gemma-4-e4b, and 14 of 20 Mechanisms were retired (apogee `docs/design/archived/mechanism-catalogue.md:120-157`, `:360-376`, `:451-484`).
4. In December five new steering settings were benched. None ships on; one was removed.
5. apogee's clearest edge is persistence: on 11 local tasks it stalled in 0 of 11 runs, five rivals in 17 of 55 (apogee-sim `arm-apogee`, run `20261212-205439`). Observed, not an on/off test.
6. Its largest measured loss is the same fault: 66 of 234 hosted runs on `workflow-dsl-engine`, all apogee arms together, wrote nothing (counted here).
7. On three hard specification tasks its code is also wrong or unfinished. At 90 minutes, four edited stock runs (runs that wrote code) ended before the limit and scored 0.103 to 0.355, the best of them on a cut-off reply; a fifth timed out at 0.000. At 45 minutes, four of five edited runs timed out (apogee-sim runs `20261217-203241`, `20261218-101827`, `20261218-194101`).
8. In the default configuration stock and Bypass are the same agent. The reported gap between them has no cause in apogee, and two gates of the planned bench family split one control in two.
9. All agent-bench results come from one model, Qwen4-35B-A3B at 4 bit. Every apogee run used reasoning effort high.
10. Next: cancel the planned family, read the data that exists, then test less reasoning instead of more wording.

## 2. What was done

| Month | Commits | Plans | Closed issues | Releases | Main themes |
|---|---|---|---|---|---|
| June (from 22nd) | 102 | 26 undated, June and July | not tracked | 1.0.0 | Two older projects merged into one Go program: loop, tools, fence, MCP, first TUI |
| July | 655 | 41 | not tracked | 1.1 to 1.7, then v0.8.0 | 20 Mechanisms ported, first campaigns, Windows fence, sessions; version numbers restarted |
| August | 1,729 | 149 | not tracked | 11 | TUI, settings, daemon, headless, parallel sub-agents, first audits |
| September | 1,455 | 91 | 219 | 6 | Mechanisms out, Reactions in, undo on git, session mining, workflows |
| October | 848 | 50 | 124 | 13 | Project config, MCP login, watch mode, own release pipeline, stable tests |
| November | 978 | 78 | 269 | 20 | Fallback servers, side panel, screen speed, audit clean-up |
| December (19 days) | 360 | 22 | 85 | 8 | Full Windows tests, one-call fence exit, agent bench, empty-reply work |

Commits are from `git log`; plans and issues by the dates in their names and headers.

**Before v0.8.0.** Version 1.0.0 came three days after the first commit and was withdrawn after 28 days, because the 1.x numbers "overstated maturity" (apogee `CHANGELOG.md:16754`). The clean-up of the old tags ran until November (apogee ADR 0107).

**By theme**

| Theme | What happened | Where it stands |
|---|---|---|
| Helping the model | 20 Mechanisms, then Floor guards, then Reactions, then five December settings | Seven guards on; four steering settings and one notice off |
| Safety | Fence on Linux, macOS, Windows; guard for dangerous commands; secret scan | Kept; known gaps are disclosed |
| TUI | 28 % of all Go lines (222,806 of 784,556, counted here) | Kept; seven small open issues |
| Delegation | Sub-agents, limits, recipes, workflow engine | `sub_agent` on; `fan_out` and `workflow` off |
| Servers and sessions | Retries, fallback, loading models, resume, watch | Kept |
| Quality | Nine code audits, test kit, fuzzing, release tool | Kept |

## 3. What was good

| What | Label | Model | Source |
|---|---|---|---|
| Retrying empty replies. 54 of 74 episodes recovered, but the first retry does most: 57 %, then 31 %, then 9 % | measured, no on/off test | Qwen4-35B, hosted | apogee issue `empty-recovery-gives-up` |
| Reading 130 real sessions on 2026-09-14. Worst find: Go tools broken by the fence, 105 denials in 21 sessions. Most of September's fixes came from it | measured (faults); fixes tested | mostly deepseek-v4-flash and glm-5.3-flash | apogee `docs/reviews/archived/session-mining-2026-09-14.md:14-23` |
| Bench traces exposed faults nobody had seen: a guard whose retry got HTTP 400 and killed the run (3 of 3), recovery that stood down too early (2 runs), `run_tests` refusing 26 of 65 calls | measured (faults); fixes tested | Qwen4-35B | apogee issues `unanswered-tool-calls-400`, `empty-recovery-terminal-reads`, `run-tests-markerless-projects` |
| "Off until shown". `retry-carries-reasoning` looked best at 5 runs, came out worst at 26 and was removed before it was ever a default | measured, hint | Qwen4-35B, hosted | apogee-sim `arm-retry-carries-reasoning` |
| Removing 14 unproven Mechanisms, about 4,400 production lines net | judgement (owner) | none | apogee ADR 0071; `git diff 8c8d66bf 14bad1a31` |
| The slot for user advice passed a gate fixed beforehand: not worse within 0.188. Second attempt; the first was stopped at its checkpoint, before any verdict (apogee-sim `admission-arm-cli-surface`) | measured, not worse only | gemma-4-e4b | apogee-sim campaign `…-20260912-advise-admission-v2` |
| A question answered from logs instead of an arm (pruning and re-reads) | measured, two runs | Qwen4-35B, hosted | apogee issue `prune-off-bench-arm` |
| Screen speed: a key press at 300 blocks from 16.2 to 1.9 ms | measured, Raspberry Pi 5, no model | none | apogee `docs/reviews/tui-perf-audit-2026-11-23-results.md:20-34` |
| The fence blocks ordinary writes outside the workspace on three systems. Two ways out for a confined command shipped: one is fixed, one only partly closed. `present.command` also ran outside the fence; fixed (section 4) | tested | none | apogee ADR 0012, ADR 0112 |
| Recovery from slow, loading or lost servers | tested | none | apogee issues `upstream-stream-stall`, `loading-server-shown-offline`, `midrun-model-fallback` |
| Test stability work: failed CI runs fell from 26 % to 3 % until late November (docs-only pushes also stopped starting runs). With the full Windows suite they rose to about a third; the latest runs are green | measured (CI history) | none | `gh run list`; apogee `docs/reviews/archived/2026-10-12 - test-suite-stability-speed-memory.md` |

## 4. What was bad

**Undone work**

- **The Mechanism layer**: ported in July, reviewed three times in three days, deleted in September. The 1,190-run, 133-hour test of single Mechanisms convicted none (apogee `mechanism-catalogue.md:451-484`). *Measured*, gemma-4-e4b.
- **The per-model sets built on it**: one entry ever shipped, then voided with the stack it was measured on (`mechanism-catalogue.md:542-574`). *Judgement* (owner).
- **Task splitting by the engine** (`guided_decomposition`): built, hardened, retired; its gate never ran (apogee ADR 0071). *Judgement* (owner).
- **The one gate the Mechanisms passed**: without `truncate_history` the set was not worse than Bypass (p = 0.0003), but not better either (`mechanism-catalogue.md`, Probe 20260714). *Measured*, gemma-4-e4b.
- **Undo** was built in memory, replaced after three weeks, then repaired until December (apogee ADR 0074). *Tested*.

**Harm from parts that were on by default**

| Part | Harm | State | Label |
|---|---|---|---|
| Loop breaker | Every firing on a strict provider ended the run, 3 of 3 | fixed, v0.40.0 | measured |
| Read cache | Hid file content the model needed | fixed three times, 09-26 to 11-03 (commits `b41c11e6c`, `d14ffd712`, `5c2ee9cff`) | tested |
| System-message changes: task list and empty-reply retries | About 242,000 tokens processed again, about 530 s, in one local run set | open: `system-message-cache-break` | measured |
| Fence and `/tmp` | 157 of 587 hosted runs hit a `/tmp` block, against 8 of 200 local ones (counted here) | parked: `scratch-dir-friction` | measured (friction, not score) |
| Pruning | Began too early and stubbed work in progress | retuned after 19 days (ADR 0084) | judgement, one session |

**Security holes that shipped.** Found by the project's own audits; no reported use of one was found. *Tested*.

- A confined command can ask a service of the same user (systemd, docker, launchd) to start a process outside the fence. Linux closes part of it; macOS and Windows only disclose it (apogee ADR 0112). **Still open in part.**
- Under bwrap a confined command could write outside the box (apogee `docs/reviews/archived/code-audit-2026-11-03.md`). Fixed.
- `present.command` ran a program the model chose, without approval or fence. Fixed (apogee `present-command-unconfined`).
- The MCP client had four security findings (apogee plan `2026-09-29 - 00`), and a hostile PDF could crash the process. Fixed.

**Repeated rework.** All *tested*; counts are from git, plans and issues.

- Guard for dangerous commands and git settings: 49 fix commits. The audits name the cause: one case is fixed, its siblings are not (apogee `docs/reviews/archived/code-audit-2026-09-26.md`).
- Tool-block folding: four plans in six days. v0.35.7 hid live work; v0.35.9 undid it (apogee ADR 0035 amendments 1118 to 1123).
- PDF reading: findings in six of nine audits, and the parser taken into the repository seven weeks after "no fork" was decided (apogee plans `2026-09-21 - 01`, `2026-11-11 - 00`).
- Windows: the full test suite first ran on 2026-11-30, four months after the fence shipped there, and showed real defects (apogee `windows-full-suite-failures`).

**What still hurts**

- **Stalls.** 77 of 78 hosted apogee runs without an edit had already been retried (counted here). Nothing acts after the last retry, and no open issue owns that (log of apogee `reasoning-only-first-reply`). *Measured*.
- **Wrong or unfinished code on hard specifications.** Five of ten edited stock runs hit the time limit. In one run set, two of three edited runs passed their own checks in full and scored 0.290 and 0.233. codex reached 0.931 and 0.966 on one task and 0.871 on another, but stalled in its other three runs (apogee-sim `run-20261218-101827`). *Measured*, hint; p = 0.50.
- **Cost.** On 24 easy tasks apogee took 77.5 s a run, pi 0.79.8 took 56.7 s, for the same score (apogee `agentbench-efficiency-findings`). *Measured*, local.
- **Delegation.** Sub-agents used 13.8 times the prompt tokens of their parents (session mining, before 2026-09-14). *Measured* as cost; benefit unknown.

## 5. What is unknown

| Ships on | Evidence today | What would tell |
|---|---|---|
| Built-in system prompt | None. It is on in Bypass too; ADR 0064 says only a run with `use-default-prompt: false` can show harm | that arm |
| Tool menu, about 6,100 tokens per request | Seven arms planned in August, none run | use counts first, then a slim-menu arm |
| Seven Floor guards | No on/off run in apogee. Only the read cache has a figure, from the older proxy | a guard-off arm. For empty replies the answer is nearly known: 88 of 104 runs met one before their first edit (`run-20261215-130657`) |
| Pruning, compaction, 32,768-token reply cap | Suspected harm of pruning not found; the rest unmeasured | arms, only if traces show a loss |
| `sub_agent`, its limits and notices | 0 calls in 787 bench runs (counted here) | tasks where delegation is needed |
| "The network is open" wording, all models | Shipped before its arm | counts from real sessions |
| Reasoning effort | apogee sends none by default; every apogee bench run used high | a low-against-high run (step 4) |
| Skills list, AGENTS.md loading, orientation block, fail-fast shell, syntax and argument notes, the bound on `read_file`, Console tools for qwen3.8 | None | reading traces first; an arm only where they show a loss |
| Auto-fold, side panel, colour schemes | Tested; use not counted | asking users |

**What one setup cannot tell**

- Nothing is known about a dense model of about 27B, the owner's other size class. Its only campaign was stopped at 56 of 140 runs because the tasks did not vary (apogee-sim `docs/plans/archived/qwen36-27b-first-aggregate-campaign-plan.md`).
- Only one task, `workflow-dsl-engine`, has separated apogee arms. It measures stalls first and code second (apogee-sim `tasks-workflow-dsl`).
- The bench is headless, in small repositories, without web tools. It says nothing about the TUI, approval or daily use.
- **No stock-against-Bypass run can show harm from anything that is on in both.** ADR 0071 decision 2 says a harmful guard "would show up in the control arm itself". Without an arm that lacks the guard there is nothing to compare it with.

## 6. What next

### Is more benching of small steering changes worth it?

Mostly not. The evidence:

- **Yield.** Fourteen retired Mechanisms and five December settings gave no default.
- **Power.** The abort rate of the unchanged agent is about 32 % (37 of 115). If a change halves it, 40 runs against 40 find that with a chance of about 0.3; against 80, about 0.4 (calculated here). Only very large effects show.
- **What did change apogee** came from reading: the HTTP 400, the recovery gate, the refused tests and the broken Go caches were found in traces and sessions, not in score contrasts.
- **Changing the retry's text has been tried twice** without a gain. Retries still run under the same conditions as the reply that failed.

So: read traces, change conditions instead of words, and check a second model. At most one more nudge run, and only if stalls remain after that.

### Ranked steps

**1. Cancel the 436-run family and repair the bench design.** Correct and close `stock-below-bypass-aborts`: stock and Bypass are one agent. Keep both labels in a run but pool them as one control: the pair shows how much two equal arms differ by chance, and two labels run side by side. Fix `agentbench-timeout-void`. Why: of the family's pass rules, G1 compares with stock alone and G2 with Bypass alone, so each reads half of one control. The void rule discards long runs for one failed request and keeps short stalls.

**2. Read what already exists.** Start with the ten edited runs on the hard specification tasks: why did they fail or time out, and why did two of them pass their own checks? Then mine sessions a second time with September's method. Did the September fixes work? Which tools are used? What do the `/tmp` blocks cost? Why: reading was the source of most kept fixes, and nobody has re-counted them.

**3. Ship two small fixes users will notice.** An off switch for prompt history (`prompt-recall-undocumented`) and a visible mark on cut-off answers (`cutoff-answer-unmarked`). Why: prompts can hold pasted secrets and outlive a deleted session. Deleting them with the session is a larger change: the stored prompts carry no session id, so old ones cannot be matched.

**4. Change the conditions, not the words.** The same apogee at reasoning effort low against high: 40 runs each on `workflow-dsl-engine`, and 10 each on easy tasks to watch for harm. Why: the empty reply is thousands of tokens of reasoning, often 12,000 to 34,000. Claude Code with reasoning off scored 0.907 on this task where apogee scored 0.019, two runs each; both apogee runs hit the time limit after long reasoning. With reasoning on, Claude Code's one run there wrote nothing (apogee-sim `arm-claude-code`). Its version and the bench build differed too, so this is a hint. The hosted provider appears to honour effort: 74 against 295 reasoning tokens, one sample each (apogee-sim `agentbench-openrouter-upstream`).

**5. Run the control on a dense 27B model.** 20 stock runs on `workflow-dsl-engine`, on the local server; the owner's launcher already has a Qwen3.8-27B profile. Why: a default ships to every model, and every December conclusion rests on one. If stalls are as common there as on the 35B model, 20 runs show at least two with 99 % certainty. No stall in 20 puts the rate below 14 %.

**6. Only if stalls remain: one last run for `first-write-nudge`.** Write the bar down first and include the hard specification tasks. For it: 2 aborts in 27 runs against 16 in 53 for both controls (p = 0.024, calculated afterwards). Against it: on the hard specification tasks 4 of 6 attempts with the nudge wrote nothing, 3 of 13 without (p = 0.13; apogee `reasoning-only-first-reply`). If it fails, or if step 4 removes the stalls, remove the key.

**7. Measure the two texts that ride on every request:** `use-default-prompt: false`, and a menu without the tools that step 2 shows unused. Why: they touch every request of every user; the December settings touched rare moments.

**8. The run against the other agents** (`agentbench-opponents-run`), after `agentbench-subagent-capability`. Its issue also waits for `apogee-codex-lessons`; drop that dependency, because it waits for new runs on the hard tasks. Why last: it shows where apogee stands, not what to fix, and most rivals still stall.

| Step | Cost | Depends on | What would make it wrong |
|---|---|---|---|
| 1 | Issue edits and one code fix with tests; size unknown | the owner's yes | full request bodies that differ between the two arms |
| 2 | Reading only, no model server. September took ten sub-agents for 130 sessions | nothing | too few or too similar records |
| 3 | No estimate in any source | owner decision 3 | nobody uses prompt history |
| 4 | About 7 USD for the 80 runs at 0.09 USD each, a lower bound; the 20 easy runs come on top, price not calculated. Plus a bench option | a change to apogee-sim ADR 0017, which strips effort | see below |
| 5 | Local machine time only; not estimated | a free local server | few comparable local runs of the 35B model on this task, so it shows whether stalls exist, not which model is better |
| 6 | Unknown until its size is set | steps 4 and 5 | the gain belongs to one task |
| 7 | Unknown | steps 1 and 2 | easy tasks hide harm that only long work shows |
| 8 | At least 210 runs; the issue gives no price | sub-agent check, a time limit | most rivals stall again, so it measures stalling a second time |

**What step 4 can and cannot show.** It is a search for a large effect. If high effort aborts 13 of 40 runs, low must abort 4 or fewer for p < 0.05. It finds a halving with a chance of only about 0.3, and a fall to 5 % with about 0.87. Among runs that wrote code it sees only a score drop of about 0.20 or more, so it cannot show that low effort writes equally good code.

### Stop, or do not do

- Do not start the 436-run family (`hard-task-arms-bundle`). Close `first-write-retry-arm` with it; step 6 replaces it. Hold `spec-test-bench-arm` and `reply-cap-bench-arm`: the claim behind the first was corrected, and of seven replies beyond the old cap three were still empty.
- Leave the `/tmp` alias parked (`scratch-dir-friction`) until step 2 shows what the blocks cost. It suits bwrap on Linux; the macOS fence only allows or denies, so it cannot redirect a path.
- No third change to the retry's text. Remove `empty-retry-ladder`: it missed its bar and no run is planned.
- No score arms for the seven tool-menu questions. Count use first (step 2).
- Close `context-fill-bench-arm`, unless step 2 shows runs lost to a full window.
- No new workflow features until someone uses the engine: 5,995 production lines, an experiment that never ran, no call in the kept sessions.

### Where this differs from the handoff

The handoff wants the family held until empty replies and `agentbench-timeout-void` are fixed. I agree on holding and on the void, not on the first condition: the family tests the candidate fix, so it cannot wait for it. The stronger reasons are the split control, the size, and that less reasoning is the better first test. On the cut-off reply I agree, with a limit: continue once, then end as faulted. That rests on one case.

### Only the owner can decide

1. **First:** cancel the 436-run family? I recommend yes.
2. May the bench vary reasoning effort, for about 7 USD plus 20 easy runs that are not priced (step 4)? I recommend yes.
3. Prompt history: an off switch now? I recommend yes. Deletion with the session is a second, larger question.
4. A headless run whose last reply was cut off: continue, or end as faulted? I recommend continuing once. The mark in step 3 does not wait for this.
5. What "never worse than the bare loop" means now that stock is the bare loop. My proposal: what is on in both arms needs an arm without it, or a note that it is unmeasured.
6. Version 1.0.0: pay for signing; say whether the Windows caches block it, and whether the last open child of `phase5-owner-verification` does (`v1-release-criteria`).
7. Whether the old proxy in apogee-sim is still a product. Two P0 issues rest on results from May; its request path has had almost only test work since September.
8. The time limit for the run against the other agents (only for step 8).
9. Push, and keep or delete the spare worktree and the branch `failure-catalogue-harness`.

### Where the other open issues go

| Group | Issues | Proposal |
|---|---|---|
| Bench lab | apogee `bench-lab-setup`; apogee-sim `hard-task-bench-setup`, `agentbench-bundle-facts`, `agentbench-resume-hint-reps`, `agentbench-turn-counts`, `agentbench-ttft-first-byte`, two flaky-test issues | with step 1; close the two setup issues, since their family is cancelled |
| Answered by reading | `needless-network-escalation`, `network-escalation-bench-arm`, `terminal-git-outside-repo`, `batched-exploration`, `unpruned-file-rereads`, `verification-depth-hard-tasks` | step 2 |
| Small engine faults | `capped-tool-call-wording`, `pinned-cap-exceeds-window`, `repair-e2e-correction-unpinned`, `macos-user-temp-confined`, `builtin-switch-journals-allow`, `tidy-reorders-retract-block`, `win-input-batch-overwrite` (waits for upstream), the untracked flaky fallback test | any time; file the last |
| Tracked nowhere (from the handoff) | bench helper scripts outside the repository; a voided timed-out attempt shows only as a higher count in `report.md`; two leftovers in `agentbench facts`; four lab facts (OrbStack start, Docker memory, `python3` on PATH, one rate-limit window) | file the first two with step 1 and the lab facts as Notes; drop the rest |
| No remedy once the retries run out | no issue yet | file one; steps 4 to 6 decide what it should ask for |
| Prompt cache | `system-message-cache-break` | after step 7; the remedy leans worse on 4 to 5 runs |
| TUI | `context-gauge-paint-width`, `paint-drain-view-churn`, `tail-paint-rowcap-alloc`, `settings-pane-idle-only`, `session-log-side-panel`, `safe-commands-queued`; `tui-perf-leftovers` | low; close the last, its children are done |
| New features | `serve-http-driver`, `lsp-symbol-navigation`, `custom-completion-lists`, `user-view-reaction-cell` | wait for a user who asks |
| Campaign rig | `advise-admission-arm` and children, `acceptance-total-*`, `leave-one-out-closeout`, two quality-scorer bugs | write down the passed result and close the epic; fix the scorers only if letter grades are used |
| Rivals in the bench | apogee-sim `agentbench-harder-tasks`, `agentbench-pi-output-cap`, `agentbench-responses-provider-check` | with step 8 |
| Proxy era | about 30 issues in apogee-sim, among them `test-pass-rate` (P0) | decide owner decision 7, then close or keep as a block |
| Parked, and `project-license` | apogee: the other 20 parked issues, such as `tool-mode-matrix` and `model-schedule-tool` | leave parked; the licence is the owner's call |

## 7. Conflicts between sources and how they were settled

**a. Stock against Bypass: the same agent, so most likely chance.**
- *Code.* I listed every non-test read of `.Bypass` at the four commits these runs used (`1c726e1d1`, `2fd84250c`, `ae9e125c0`, `8dd9998c1`). It acts in two places: on settings that ship off (now apogee `internal/domain/reaction.go:861-870`), and on advise and shape Reactions (`internal/agent/reactions.go:401`, `:804`). The only built-in advise Reaction is the context-fill notice, which is off (`internal/config/registry.go:760`). The bench config adds none (apogee-sim `internal/agentbench/agent_apogee.go:27-33`).
- *The project's own words.* The glossary Note `bypass-mode` says control arm and shipped default are "literally the same agent unless a bench arm arms something". Issue `stock-below-bypass-aborts` says the opposite and is wrong.
- *Traces.* The median first request is 7,268 tokens in both arms of both large runs. Both got the same sampler, provider and effort, and ran side by side in the same hours, so order and provider drift do not explain the gap. Only Floor guards fired. A lab check found the first two requests equal (apogee-sim `hard-task-bench-setup`, step 9).
- *Figures.* 22 of 52 against 11 of 53, p = 0.021; with the third run, which leans the other way, 23 of 57 against 14 of 58, p = 0.074. Two equal arms give such a gap about once in 50 looks; this one was noticed afterwards, not planned. Pooled, the rate is steady: 17 of 52, then 16 of 53.
- *Left open.* The request log keeps no bodies, so "equal" rests on code and samples. Stock had more voided attempts, 17 against 11, which can shift shares a little.
- *Meaning.* Bypass is a duplicate control today, useful only as a check on chance. It becomes a real contrast again only when the other arm has user Reactions on. `first-write-nudge` may be judged against stock, better against both together. The worry that it "only brings stock up to Bypass" falls away, but so does part of its lead: 11 of 26 was a high draw.

**b. Evidence before the agent bench.** Both statements are true of different programs. Inside apogee, usable verdicts exist only for gemma-4-e4b. The gpt-oss-20b figure (help rate 0.73) was measured on 2026-05-26 in the older proxy, before apogee's first commit, without a same-day control, and the number of turns did not change (apogee-sim `docs/catalogue.md:288`). ADR 0071's "one row carries a real measurement" is therefore loose: the July test had measured 15 rows inside apogee and found nothing. The proxy also has one good result for its whole pipeline: 54.7 % against 32.0 % good runs, p = 0.008, on one task with gpt-oss-20b (apogee-sim `docs/catalogue.md:149`). It does not carry over to apogee.

**c. `prune-off-bench-arm`.** Never run. It had a rule: close without a run if under 25 % of re-reads followed a prune. The logs gave 2 of 144 and 0 of 41, so the rule closed it. The close reason says "under the 25 % bound on every way of counting"; the issue's own log has one count, ignoring edits, at 24.3 % and 36.6 %. The suspected harm is unlikely, shown on two runs only. Whether pruning helps is still unmeasured.

**d. Empty-reply recovery.** The numbers count different things.

| Figure | Unit | Covers |
|---|---|---|
| 54 of 74 recovered | episodes: the retries at one turn | all apogee arms, five tasks, runs `20261213-213250` and `20261214-135839` |
| 243 of 587 | runs in which recovery fired at least once | all kept hosted apogee traces, every arm and task |
| 77 of those 243 | runs that ended without an edit | 66 on `workflow-dsl-engine`, 11 on the hard specification tasks, 0 on easier ones |

The last two were recounted and hold. A run can recover once and abort later. No figure comes from a run with the guard off.

**e. Others**

- **`/tmp` blocks:** the parked issue says "small" (3 in 95 local runs). The six larger hosted bundles show 22 to 33 % of runs. Both counts are right; the hosted ones are newer.
- **Rivals:** pi 1.10.0, Claude Code, opencode and Copilot carry the verdict "worse" than apogee, all as hints, mostly because they stalled (apogee-sim `bench-arms`).
- **Closed without a run:** the bench gate for session-start advice, retired on 2026-10-21 (apogee `session-advise-admission-arm`).
- **"The stack hurts gemma":** the gate shows only "not shown to be no worse" (p = 0.2087). The lean was seen twice. It is a hint, not a proven harm.
- **Voided gemma evidence:** the per-model set is void because its stack is gone. The campaign results stand. The one withdrawn reading is qwen25-coder-14b, where no tool ever ran (`mechanism-catalogue.md:403-427`).
- **No aborts locally, many hosted:** only four of 194 local stock runs were on `workflow-dsl-engine`, so this does not blame the provider. The local server gave the same empty replies (apogee-sim `agentbench-upstream-empty-reply`).
- **Plan headers** often say "unexecuted" for finished plans. Item marks and close reasons were used instead.

## 8. What this report did not cover

- **Not read:** most of `CHANGELOG.md`, most plan bodies, most of the code. Themes rest on release notes, decisions and close reasons.
- **Not recomputed:** campaigns from before December. Their raw bundles are not on this Mac.
- **Sessions:** tool names and counts only, no content. Use on other machines is unknown.
- **Development cost** in tokens, money or hours: not found in the sources read.
- **Checked by a second reader:** the stock and Bypass code, the p-values and chances, the trace counts, the price per run, and most measured rows.
- **Not checked a second time:** releases per month, the counts for PDF, undo and folding, and most of the table of other open issues.
