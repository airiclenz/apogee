---
title: "Bench lab setup for the hard-task arms: the apogee build, the arm configs and the apogee-sim changes, as a checklist"
status: done
type: task
priority: 1
deps: [cutoff-reply-ends-run]
created: 2026-12-18T17:05:49Z
closed: 2026-12-19T13:30:23Z
reason: Steps 2 to 12 done and logged in apogee-sim hard-task-bench-setup; the family it prepared was cancelled on 2026-12-19, so nothing is left to set up.
---

The hard-task bench (`hard-task-arms-bundle` and its arm issues `first-write-retry-arm`,
`spec-test-bench-arm`, `reply-cap-bench-arm`) needs manual work in the
bench lab and code changes in apogee-sim before a single run can start. This issue is the record
of that work: an ordered checklist, each step with how to verify it. It is written for an agent
working in the apogee-sim checkout, with apogee checked out beside it at `../apogee`.

How to use it. This apogee issue is the single source; do not copy it. Step 1 files a short
issue in apogee-sim that points here, and every tick is logged there. apogee-sim was read for
this record at its commit of 2026-12-16 (`26eb4e8`); your checkout is newer. So every step states
a goal and "as of 2026-12-16" where things were: check the goal against your tree before you act,
and where the tree already meets it, tick the step with the evidence. Steps are marked [code]
(a change in apogee-sim, with tests, committed there), [lab] (manual work on the bench machine)
or [check] (prove something, change nothing). Do not start a bundle without the owner's OK
(apogee-sim Note `bench-running-dos-donts`).

## The arms and their complete config files

Every arm runs `apogee headless --format json --mode auto --no-save --config <home>/.apogee --
<prompt>`; all but `apogee-max-output-65536` also pass `--endpoint <the run's proxy URL>`.
The stock `config.yaml`, which every arm starts from:

```yaml
auto-title: false
tools:
  disabled: [web_search, web_fetch, http_request]
```

| Arm | Lines added to the stock config |
|---|---|
| `apogee` | none |
| `apogee-bypass` | `bypass: true` |
| `apogee-first-write-nudge` | `first-write-nudge: true` |
| `apogee-spec-tests` | the two lines below |
| `apogee-max-output-65536` | the block below, and no `--endpoint` flag |

`apogee-spec-tests` (the note's wording is ratified by the owner: not one character may change):

```yaml
first-write-nudge: true
reactions: [{id: spec-tests, on: [file-changed], advise: ["printf", "%s", "If this task comes with a written specification (a spec file or a list of numbered rules), keep one test file of your own for it, beside the project's other tests if it has any, with a small test for each rule as you implement it, and rerun it after you change the code. If the task has no written specification, ignore this note."]}]
```

`apogee-max-output-65536` (apogee reads `max-output-tokens:` only from a `servers:` entry, and
`--endpoint` replaces the entry list with a one-run entry that has no pin):

```yaml
server: bench
servers:
  - name: bench
    endpoint: <the run's proxy URL, exactly what --endpoint would have been given>
    max-output-tokens: 65536
```

## Checklist

1. [lab] File the apogee-sim issue. Goal: apogee-sim has an open issue (suggested id
   `hard-task-bench-setup`) whose body says only: what it is for, that the checklist is apogee
   issue `bench-lab-setup` (`cd ../apogee && capcom show bench-lab-setup`), and that the arms and
   their bars are apogee issues `hard-task-arms-bundle`, `first-write-retry-arm`,
   `spec-test-bench-arm`, `reply-cap-bench-arm`. Verify: `capcom show` of
   it in apogee-sim. Log every later tick there, with the evidence.

2. [check] The apogee commit. Goal: `../apogee` is at or past the commit this issue's log names
   as the last code commit of plan `2026-12-18 - 00 - hard-task-completion-plan.md`, and holds
   every change of that plan. Verify, in `../apogee`:
   - `git merge-base --is-ancestor <logged commit> HEAD` exits 0;
   - `ls .capcom/knowledge/decisions/adr-0046/ | grep amend-1218` lists the Note
     `adr-0046-amend-1218` (the cut-off reply fix);
   - `CHANGELOG.md` names the cut-off reply fix, under `[Unreleased]` or a release after v0.40.0.
   If the log names no commit yet, the plan has not finished: stop.

3. [code, reported done on 2026-12-18: verify and tick] Retire `apogee-retry-carries-reasoning`. Goal: no arm of that name; apogee ignores the
   key, so the arm runs stock under another name. As of 2026-12-16: an entry of
   `apogeeVariantSpecs` in `internal/agentbench/agent_apogee.go`, named in the `agentbench` Note
   and the variant tests. apogee `first-write-bench-arm` was closed on that report.

4. [code] One-line arms. Goal: `--arms` accepts `apogee-first-write-nudge`: stock plus its one line. As of
   2026-12-16: an entry of `apogeeVariantSpecs`; it may exist already (the arm ran on
   2026-12-17).

5. [code] An arm with more than one line: `apogee-spec-tests`. Goal: the arm writes the stock
   config plus the two lines above, byte for byte, and `agents.json` records the whole change.
   As of 2026-12-16: `Apogee.configChange` is documented as one line and `config()` appends it
   plus a newline; a two-line string works mechanically, but the comments, the `config_change`
   record, the resume comparison and `CheckConfigKeys` (which names ignored keys) must be checked
   for a multi-line value. Test: the prepared file equals the expected text exactly.

6. [code] An arm without `--endpoint`: `apogee-max-output-65536`. Goal: the arm's `Prepare`
   writes the block above with the run's own proxy URL as `endpoint:`, and its `Command` leaves
   `--endpoint` out; every other arm is unchanged. As of 2026-12-16: `Prepare(home, _ Endpoint)`
   already receives the endpoint and ignores it; `Command` always passes `--endpoint
   ep.BaseURL`. The recorded `config_change` must not hold the per-run URL (record the block
   with a placeholder), or a resume will refuse it. `CheckConfigKeys` runs a variant's config
   against `http://127.0.0.1:9`, where nothing answers: apogee then prints any `unknown key`
   notice and exits 2 ("never started") before it builds its engine, so that check proves the
   keys are known and nothing else. Make it run for this arm too, with `http://127.0.0.1:9` as
   the entry's `endpoint:`, and expect the same exit 2 there: an entry whose server does not
   answer is refused exactly like an `--endpoint` that does not.
   Tests: the prepared file, the argv without `--endpoint`, the stable `config_change`.

7. [lab] Build the image. Goal: image `apogee-sim/agentbench` holds apogee built from the
   commit of step 2, and the other agents as the owner wants them (only apogee arms run here).
   As of 2026-12-16: `make agentbench-image` (apogee cross-built from `APOGEE_SRC`, default
   `../apogee`). Verify: `docker run --rm apogee-sim/agentbench apogee --version` prints a
   version whose `g<hash>` is the commit of step 2 or later; `docker run --rm
   apogee-sim/agentbench sh -c 'command -v printf'` prints a path outside any workspace (the
   spec-test reaction runs `printf` inside apogee's confinement, and apogee refuses a program
   that resolves inside the workspace).

8. [check] Every arm's keys are known, and every arm starts. Two goals, two checks.
   (a) Keys: the image's apogee prints no `unknown key` notice for any arm's config. As of
   2026-12-16 `CheckConfigKeys` does this for every variant arm when a bundle is created and on
   resume, and the executor fails a run whose stderr carries the notice; there was a live test
   (`CheckConfigKeys_Live`). Run it for all arms of steps 4 to 6. It runs apogee against an
   address nothing answers on, so apogee exits 2 before its engine exists: exit 2 is expected
   there, and this check cannot show a refused `reactions:` entry or server entry.
   (b) Start: with a server that answers, each arm gets as far as a `run_started` line. That
   is what proves the `spec-tests` reaction and the named server entry are accepted. Step 10's
   smoke run is this check; do not count (b) as ticked before step 10 passed. apogee's side did
   both once with a plain build against its scripted stub server (this issue's log).

9. [check] One request body per arm. Goal: prove what each arm really sends. The proxy's
   `requests.jsonl` holds no request bodies (as of 2026-12-16), so capture one outside the
   bench: run the image's apogee once per arm, with the arm's config, against a local server that
   answers and shows the first chat request's body. It must answer apogee's start-up probe
   (`GET /v1/models`) as well as the chat request: apogee sends nothing to a server whose probe
   went unanswered and exits 2. A temporary body dump in the bench proxy in front of the real
   endpoint does it, or apogee's own stub (`cd ../apogee && go run ./cmd/stubllm serve --script
   cmd/apogee/testdata/stubllm/example.yaml --listen <addr>`) behind any logging proxy. Pass:
   - `apogee`, `apogee-bypass`: bodies
     identical to stock's;
   - `apogee-first-write-nudge` and `apogee-spec-tests`: identical to stock's except one fenced
     note on topic `first write` at the end of the last message, and identical to each other;
   - `apogee-max-output-65536`: identical to stock's except `"max_tokens":65536` (stock:
     32768). If anything else differs (the entry name `bench` can appear in the system message),
     log the difference and stop: the cap arm then needs a stock control that also runs on a
     named entry, which is the owner's call.

10. [lab] Smoke runs. Goal: one real run per arm on one easy task (`layered-config-loader`), in
    a throwaway bundle on the pin below, `--reps 1`. Pass, per run: a `run_finished` line; no
    `unknown key` on stderr; in `requests.jsonl` the first request's `prompt_tokens` equal
    stock's for the arms whose body equalled stock's in step 9, and are higher by the same small
    amount for the two arms with the first-write note. For `apogee-spec-tests`: the run's JSONL
    shows a `reaction_fired` line with `data.reaction` `spec-tests` and `data.action`
    `advise` (action `failed` is a failure, its reason in `data.detail`) right after its first successful
    file-writing tool call, and none before. The throwaway bundle is not part of the family.

11. [check] What each run must leave behind, for the measures the arm issues ask for. As of
    2026-12-16 a bundle keeps `runs.jsonl` (score, status, `no_edits`), `agent-usage.jsonl`,
    `requests.jsonl` (per request: `finish_reason`, `completion_tokens`, `prompt_tokens`,
    `status`), `agents.json` (versions, `config_change`) and `traces/<task>-<arm>-<rep>.stdout.log`
    (apogee's JSONL) and `.stderr.log`. From these:
    - edited run: `no_edits` is false in `runs.jsonl`. This is the definition the arm issues use;
    - how a run ended, aborts, faults: `run_finished` in the trace;
    - replies ending on `length`, with or without a tool call, visible text length, re-sends:
      `usage`, `token`, `tool_call` and `stream_reset` lines in the trace, and `requests.jsonl`.
      A `stream_reset` is a cap re-send only when the attempt before it ended on
      `finish_reason: length` (a re-stream after an upstream fault emits one too), and
      `requests.jsonl` marks a capped reply `empty_reply: false`;
    - empty-reply episodes and rescues: `reaction_fired` for `empty-response-recovery`;
    - spec-test note firings: `reaction_fired` for `spec-tests` with action `advise`; count
      action `failed` apart;
    - test-file writes, test runs, reads of a path: `tool_call` and `tool_result` lines;
    - prunes and folds: `prune` lines, `usage` lines with `maintenance`;
    - requests that carried the first-write note: no record holds request bodies. The
      2026-12-17 write-up reported such counts, so your checkout may already have a way; if not,
      count them from the trace: under `first-write-nudge`, every top-level model call before
      the first file-changing call. Say in the report which way was
      used.
    If a file or field named here is missing in your tree, fix that before any bundle.

12. [lab] Environment, recorded in the apogee-sim issue before the first bundle: hosted mode on
    OpenRouter `qwen/qwen4-35b-a3b`, provider Darkbloom, quantization int4, window 196,608 as the bench gives it to apogee (the endpoint itself
    reports 1,048,576 and has answered prompts of up to 288,280 tokens; the
    pin of bundle `openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827`; if it has moved,
    name the pin in force and ask the owner); the key from the owner's usual source, never
    written down; `--run-timeout 45m` for workflow-dsl-engine and the easy tasks, `90m` for the
    rule-deep tasks; `--parallel-arms` at the number of arms in the bundle if the endpoint
    allows it. For scale: on 2026-12-15/16 a workflow-dsl-engine run took about 40 minutes and
    an easy-task run about 12; the owner counts about an hour and 0.10 USD per rule-deep run.

13. [lab] The bundles. A bundle has one arm list, one task list and one `--reps`; `--reps` can
    be raised later with `agentbench run --id <bundle> --reps <n>` (as of 2026-12-16, used on
    2026-12-16 for a top-up). The family's unequal run counts are therefore reached with several
    bundles of the same image and pin, run back to back and pooled by hand. The split (owner, 2026-12-18);
    "three arms" is stock, Bypass and first-write-nudge, and "five" adds spec-tests and
    max-output-65536:

    | Bundle | Tasks | Arms | Reps | Runs |
    |---|---|---|---|---|
    | D1 | workflow-dsl-engine | five | 10 | 50 |
    | D2 | workflow-dsl-engine | three plus spec-tests | 10 | 40 |
    | D3 | workflow-dsl-engine | three | 20 | 60 |
    | E1 | the four easy tasks | five | 5 | 100 |
    | E2 | the four easy tasks | three | 5 | 60 |
    | R1 | the three rule-deep tasks | five | 6 | 90 |
    | R2 | rule-deep tasks still short | first-write-nudge, spec-tests | 2, raised by 2 at a time | up to 48 |

    Stage 1 is D1 to D3 and E1, E2 (310 runs); stage 2 is R1 and R2. (Seven bundles, where the
    split the owner chose on 2026-12-18 had eight: without the `first-write-after-empty` arm
    every rule-deep arm starts at 6 runs, so the old R1 and R2 are one bundle.) Check first
    whether a bundle may leave out the arm `apogee` (the analysis's fixed reference arm, as of
    2026-12-16); R2 does. If it may not, add `apogee` to R2 and report the extra stock runs.

    "Until 8 edited, at most 14" is manual: nothing in the harness stops on a count. After R1,
    and after each raise of R2, count per rule-deep task the runs with `no_edits` false in
    `apogee-first-write-nudge` and in `apogee-spec-tests`, over R1 and R2. A task is finished
    when both arms have 8, or both have 14 scored runs; continue R2 with the unfinished tasks
    only (a new bundle if the task list changes). Early stop, one rule for all three tasks at once: after R1, and after each
    raise of R2, if both arms have at least 4 edited runs on every one of the three tasks,
    compare their scores over edited runs (the mean of the three per-task means); if the
    spec-tests arm's is below, stop R2 for every task and record it (`spec-test-bench-arm`
    calls that a null). R1 is never cut short, so every arm keeps 6 scored runs per task.

    An `infra_failed` triple is not a scored run: top the bundle up as on 2026-12-16.
    `agentbench analyze` contrasts against `apogee` only; the contrasts the arm issues ask for
    (against Bypass, spec-tests against first-write-nudge, pooled controls) are computed by hand
    from `runs.jsonl`, and the write-up names the bundle of every run.

14. [lab] Write-up and hand-back. One diagnostics document in apogee-sim, as for earlier runs;
    per arm issue, a report text for the owner to post on the apogee issue. Results never go
    into this issue.

## If a step fails

- Step 2 fails: the apogee checkout is behind or the plan is unfinished. Do not build; tell the
  owner.
- Step 8 reports an unknown key: the image was built from the wrong commit. Rebuild; never run
  the arm.
- An arm exits 2 in step 9 or 10 (in step 8a that is expected): read its stderr. No server
  answered the start-up probe, or a config entry was refused.
- Step 10 shows a start-up refusal naming `reaction spec-tests`: the `reactions:` line was
  altered on the way into the file (quoting). Compare the prepared file with this issue byte for
  byte.
- Step 10 shows no `reaction_fired` for `spec-tests`, or one with action `failed`, although a
  file was written: look in `data.detail` and the
  run's stderr for the reaction's failure (a missing `printf`, a confinement refusal). Fix the
  image, not the wording.
- Step 9 shows a difference that is not listed: stop and log it; do not explain it away.
- Anything that would change an arm's config, the note's wording, the run counts or the pin: the
  owner's call, asked before, not reported after.

## Order of work

Steps 1 and 2, then the code steps 3 to 6 (one commit each, suite green), then 7 to 12, then the
owner's OK, then 13 and 14.

## Acceptance

- apogee-sim holds the pointer issue of step 1, and its log shows steps 2 to 12 ticked with
  their evidence (commands and results), on an image whose apogee is at or past the commit
  logged here.
- The arms of this issue exist in apogee-sim with exactly these configs, and
  `apogee-retry-carries-reasoning` is gone.
- The smoke runs of step 10 passed for every arm, and the environment of step 12 is recorded.
- This issue's log names the apogee commit and the result of loading every arm's config in a
  build of it.

## Log

- 2026-12-18 Airic Lenz: Last code commit of plan 2026-12-18 - 00 - hard-task-completion-plan.md: eb06b166bb6bf58596734ac53c2162a1e83b5c3e (apogee --version: v0.40.0+geb06b166bb6b). A plain build of that commit ran every arm's config file from this issue, word for word, against apogee's scripted stub server (headless, auto, --no-save). All five arms: exit 0, a run_started line, write_file with is_error false, run_finished not faulted, no unknown-key notice, no refused entry. Per arm: apogee passed; apogee-bypass passed (run_started shows bypass true); apogee-first-write-nudge passed; apogee-spec-tests passed, with one reaction_fired line, reaction spec-tests, action advise, its detail the ratified wording; apogee-max-output-65536 passed without --endpoint, on the server entry bench. For step 10: the reaction_fired line stands after the write's tool_call and audit lines and just before its tool_result line. Not checked here: request bodies (step 9), the image's own printf and confinement (steps 7 and 10).
