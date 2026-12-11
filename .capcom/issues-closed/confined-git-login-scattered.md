---
title: "A confined git login is prepared and recognised in three packages (architecture review 2026-12-10 #1)"
status: done
type: task
priority: 3
labels: [architecture]
deps: [git-config-reader-duplicated]
plan: 2026-12-11 - 00 - architecture-review-1210-cleanup-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T23:06:50Z
reason: "Pursued as a plan: items 1-3 added internal/gitlogin as the one owner of the confined git login; resolved by plan 2026-12-11 - 00 - architecture-review-1210-cleanup-plan (archived at b9d90620e)"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 1, the review's top recommendation), read at c0b391cd1, not built or run.

"A confined child's git cannot log in, so it fails fast and says why" is one rule split across three packages:
- the cause in internal/gitconfigkeys/credhelper.go:62-104 (`CredentialManagerOverride` sets `GIT_TERMINAL_PROMPT=0`) and internal/subprocess/credentialoverride.go:30-60 (`askpassReset`);
- a bool that crosses the subprocess seam without subprocess ever reading it (`SubprocessResult.OverrideApplied`, internal/subprocess/subprocess.go:168-174);
- the recognition in internal/tools/exec_common.go:191-289 (`gitLoginFailureTexts` matches "terminal prompts disabled", a string that exists only because of that setting).

Five fix commits in eight days touched these packages together (f20585422, 91e2bf654, 18a232a48, e4ef7e566, c4c437442), two test-only fixes repeated the same exact-env assertion fix (dedbe850b, 67c64a18f), and ADR 0056 D3 was amended twice in a week. `sandbox-git-auth-hangs` sits on the same seam.

The review proposes one module that produces the confined git child's login env and reads a failed run's outcome as a box-blocked login; subprocess appends what it is given and tools asks for the verdict and keeps the wording. Keeps ADR 0056 D3 (with amendments 1203, 1210) and ADR 0113 D9. Waits for `git-config-reader-duplicated`, its port half.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
