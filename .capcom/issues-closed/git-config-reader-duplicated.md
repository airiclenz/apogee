---
title: "The host-side git config read has no production adapter (architecture review 2026-12-10 #2)"
status: done
type: task
priority: 3
labels: [architecture]
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T19:04:44Z
reason: "Pursued: item 3 of plan 2026-12-10 - 03 - git-trust-guard-plan (archived 941a81d37) builds every Confinement handle in one Agent constructor with the gitexec Host's reader"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 2), read at c0b391cd1, not built or run.

`domain.Confinement.ReadGitConfig` (internal/domain/confinement.go:232-243) is set only by tests: production leaves it nil, so `credentialManagerOverride` falls back to `hostGitConfigReader` (internal/subprocess/credentialoverride.go:68-95), a second git runner that restates "fenced exactly as gitexec.Host.Resolve fences it" and passes a nil lookup instead of the Host's `Look` (internal/gitexec/gitexec.go:225). The Agent hand-builds Confinement handles at three sites (internal/agent/dispatch.go:1111, :1151, :1774). This is the cause of `confined-test-host-gitconfig`.

The review proposes: the Agent builds every Confinement handle in one place and binds the reader to its `gitexec.Host`; a nil reader means "no read", so tests are hermetic by default. Two adapters (gitexec in production, a stub in tests) make the seam real. Keeps ADR 0012 (the read stays host-side and fenced) and ADR 0031.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
