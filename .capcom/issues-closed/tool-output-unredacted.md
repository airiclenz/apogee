---
title: Tool output and gate answers are not redacted of secret values
status: done
type: task
priority: 3
plan: 2026-12-10 - 05 - output-redaction-and-repaint-plan.md
created: 2026-12-05T09:23:51Z
closed: 2026-12-11T07:24:10Z
reason: "Resolved by output-redaction-and-repaint-plan (archived 7a8a00403): ADR 0076 D8 amended (adr-0076-amend-1210), every tool result and gate answer redacted in dispatch from the Agent's live secret set (TestOnceRedactsASecretATerminalCommandPrints), SECURITY.md and reactions.md updated. The marker-write refusal not reaching the TUI/headless/daemon Drivers is tracked separately in composition-secret-feed-unseeded."
---

Today apogee hides secret values in exactly one place: an `advise:` reaction's answer. `tools.RedactSecrets` (`internal/tools/redact.go`) has a single caller, `internal/agent/reactions.go:678`. It replaces the values of the env vars named by `api-key-env:`, `headers-env:` and `client-secret-env:` with `[redacted]`.

Not redacted:

- **Tool output** (`terminal`, `python_exec`, `console_open`, `run_tests`, …) going to the model, session records and logs.
- **`gate:` answers** feeding the Approval prompt (`internal/agent/gate.go:248-277`).
- **Keys that never enter the environment:** a literal `api-key:`, an `api-key-cmd:` key, and `APOGEE_API_KEY` (stripped, but not redacted). `RedactSecrets` looks values up by env-var name only (`redact.go:41-46`).

This was a scope choice, not an oversight. ADR 0076 D8 scopes redaction to `advise` stdout. The archived stage-3 plan (`docs/plans/archived/2026-09-09 - 01 - reaction-core-stage-3-plan.md:103`) says "No change to the terminal tool or `subprocessEnv`". Only the code comment at `redact.go:19-23` calls the function the "OUTPUT-side half" of the subprocess scrub.

Open questions for the design:

- Should tool output be redacted before the model sees it, before it is persisted, or both?
- Should resolved keys from `api-key:` / `api-key-cmd:` / `APOGEE_API_KEY` join the value set?
- What about `gate:` answers?
- What is the cost on large outputs? Floor-invariant check: redaction must not make a model perform worse (a `[redacted]` token where a value was).

## Why

Stripping keys from a subprocess's environment does not stop a command from printing one (`cat .env`, `env`, a script that echoes its config). That output reaches the model, the session record and the logs unredacted. A model served remotely then receives the secret. SECURITY.md used to imply output was redacted; it was corrected on 2026-12-05 to state the real, narrower behaviour.

## Acceptance

- A decision is recorded: either redaction is extended (an ADR or a dated amendment to ADR 0076 D8 naming which outputs, which secret sources, and where in the pipeline) or it is ruled out with the reason, and this issue is closed either way
- If extended: a stubllm-driven test shows a configured secret value printed by a `terminal` command reaches neither the model request nor the session record
- If extended: SECURITY.md and docs/manual/reactions.md state the new coverage; if ruled out: SECURITY.md keeps saying tool output is not redacted
