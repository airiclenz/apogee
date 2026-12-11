# Apogee — Confinement Execution Contract (the P3.1 implementation contract)

**Date:** 2026-06-24 · **Status:** ✅ **Accepted** (the P3.1 design deliverable) · **Owner ADR:**
[ADR 0012](../../.capcom/knowledge/decisions/adr-0012.md)
(supersedes [ADR 0004](../../.capcom/knowledge/decisions/adr-0004.md)) ·
**Realised by:** P3.2 (Linux landlock), P3.3 (macOS seatbelt), P3.4 (mode ladder + dispatch wiring),
P3.7 (write-tool family), P3.8 (execution tools); the Windows token backend (§9, 2026-07-22) and the
Linux namespace backend (§2.3/§5/§6.3, 2026-09-17, ADR 0081) amended it. **No production code lands in P3.1** — this document
*is* P3.1's output: the contract those tasks build to, mechanically.

> **Relationship to ADR 0012.** ADR 0012 settled the *policy* — confinement attaches to blast radius,
> Auto is `confine-to-workspace`-tunable, the network is open by default, the dangerous-action guard is
> the mode-independent floor. Its closing line defers the *implementation contract* to "the P3.1 design
> pass." This document is that contract: the `Confine` signature and semantics (§2), the
> `workspaceScopedWriter` marker (§3), the per-call disposition table dispatch computes (§4), the
> capability-honesty rule (§5), and the shared escape-probe harness P3.2/P3.3 share (§6). Where this
> document and the prose in the phase-3 plan §3 D1/D5 disagree on a mechanism, **this document and ADR
> 0012 win** (the plan predates both on the network/kernel/web-tool/MCP specifics).

---

## 1. What P3.1 must pin, and why now

Three of Phase-3's tasks (P3.2, P3.3, P3.4) are "mechanical" only if four things are unambiguous
*before* they start — the same discipline that settled C1–C8 before any Phase-2 pane was drawn:

1. **The `Confine` contract** — what the backend receives, what it does to it, who runs the subprocess,
   and how the subprocess is torn down. P3.2 (landlock) and P3.3 (seatbelt) implement the *same*
   interface; if its shape is unsettled they diverge.
2. **The `workspaceScopedWriter` marker** — the signal only Apogee's own write tools carry, that lets
   the disposition auto-approve an in-workspace edit without OS confinement. It must be unfakeable by a
   third-party tool, and it must survive `registry.Subset` so a sub-agent inherits it (D2).
3. **The per-call disposition** — the one table, keyed on `(mode, tool-class, confine-to-workspace,
   backend-caps)`, that `needsApproval`'s successor computes. Every later tool task asserts its own row.
4. **The shared escape-probe harness** — the hermetic "try to escape the box" battery every backend's
   acceptance tests call, so "confined" means the same thing on Linux and macOS *(and, since
   2026-09-17, the same thing under either Linux backend — ADR 0081)*.

The load-bearing call is §2: ADR 0012 deleted in-process per-thread confinement, which means the
**Phase-0 stub signature `Confine(ctx, box, fn func(ctx) error)` can no longer express the model** —
the backend cannot wrap an opaque closure. §2 settles its replacement. This is a pre-`v1.0.0` change to
a public type (`Confiner` is re-exported at the root, D7), made deliberately here while there is still
no stability promise.

---

## 2. The `Confine` execution contract

### 2.1 Why the closure form is deleted

The Phase-0 stub is:

```go
// internal/domain/confinement.go (today — the stub shape)
Confine(ctx context.Context, box ConfinementBox, fn func(context.Context) error) error
```

ADR 0012 fixes confinement to a **single, all-OS subprocess granularity**: macOS execs the child under
`sandbox-exec -p <profile>`; Linux applies a landlock domain to the child after fork, before `execve`
*(or, on a landlock-less kernel, launches the child under `bwrap` — the namespace backend, 2026-09-17,
ADR 0081; an argv rewrite of the same shape as the seatbelt one)*.
For the backend to *own that wrapping*, it must see the command being launched. An opaque
`fn func(ctx) error` hides the `*exec.Cmd` inside the closure, so the backend cannot prepend the
`sandbox-exec` prefix or interpose the landlock re-exec wrapper.

The closure form has exactly one way to "confine" a subprocess spawned inside `fn`: apply the
restriction to the **calling goroutine's OS thread** before invoking `fn`, so the child inherits it.
That is the **per-thread in-process landlock** ADR 0012 explicitly deleted — it is irreversible per
thread on Linux (forcing the thread-discard trick and an unenforceable no-goroutine contract) and has
**no equivalent on macOS at all** (seatbelt confines a subprocess, not a thread). So the closure form
is not merely awkward; it *reintroduces the precise contortion ADR 0012 removed.* It is deleted.

### 2.2 The signature: prepare-in-place over a `*exec.Cmd`

P3.4 changes `Confiner` to:

```go
// internal/domain/confinement.go (P3.4)
import "os/exec"

type Confiner interface {
    // Capabilities reports what this backend can enforce here and now (§5).
    Capabilities() ConfinementCaps

    // Confine prepares cmd to execute confined to box, then RETURNS — it does not run
    // cmd. It rewrites cmd to launch under the host OS confinement facility (macOS:
    // exec under `sandbox-exec -p <profile>`; Linux: interpose the landlock re-exec
    // wrapper, §2.3) and sets cmd.SysProcAttr so the caller's process-group kill reaches
    // the wrapped child (§2.4). The caller has already wired Stdin/Stdout/Stderr/Dir/Env
    // and afterwards invokes cmd.Run()/Output(). The PARENT process is never restricted.
    //
    // Confine is only invoked when Capabilities() reports box is enforceable on this
    // host (the disposition checks caps first, §4). ErrConfinementUnavailable is the
    // runtime safety net: a backend that finds it cannot establish the box returns it,
    // and the caller falls back to Approval ("confine if you can, gate if you can't").
    Confine(ctx context.Context, box ConfinementBox, cmd *exec.Cmd) error
}
```

The semantics flip from **run-fn** to **prepare-cmd**:

- The **tool** builds an idiomatic `*exec.Cmd` (via `exec.CommandContext`), wiring its own
  stdin/stdout/stderr, `Dir` (inside the box), `Env`, and timeout. This keeps all I/O and lifecycle in
  the tool, where it belongs — the backend owns *only* the wrapping.
- `Confine` mutates `cmd` in place: it rewrites `cmd.Path` + `cmd.Args` to launch under the OS facility
  and sets `cmd.SysProcAttr`. It performs no I/O and blocks on nothing.
  > **Amended 2026-07-22 (§9, ADR 0020).** The Windows backend rewrites neither `cmd.Path` nor
  > `cmd.Args` — it sets `cmd.SysProcAttr.Token` and nothing else — and it *does* perform bounded,
  > idempotent, once-per-box filesystem I/O (the mandatory-label pass), because on Windows the box's
  > writable half can only be expressed on the objects themselves. It still never runs the command
  > and never blocks on it. See §9.
- The tool then runs `cmd`. A confined child that writes outside the box gets an OS error —
  strerror(EACCES) ("Permission denied") under Linux landlock, whose filesystem refusals are EACCES,
  not EPERM; strerror(EROFS) ("Read-only file system") under the Linux namespace backend, whose
  read-only root answers every out-of-box write that way (2026-09-17, ADR 0081 / ADR 0056 D2);
  strerror(EPERM) ("Operation not permitted") under macOS seatbelt *(wording reconciled
  2026-08-22, ADR 0056: this contract previously said "EPERM" unqualified, and the EPERM-only
  denial-label signature list built on that wording could never have matched a real Linux denial;
  the shared spelling set now lives in `internal/platform` — `LooksLikeConfinementDenial` — and is
  the source of truth)*. The command fails and the model routes around it — there is no Approval
  prompt for a *subprocess* escape (ADR 0012: the subprocess surface is OS-fenced, not gated).
  > **Amended 2026-08-22 (ADR 0056).** A confined run no longer merely fails the one denied command:
  > the execution tools wire the child's output through `platform.DenialKillWriter`, a live watch that
  > kills the §2.4 process group at the first streamed OS-denial signature, so a multi-command script
  > stops at the denial instead of running its remaining lines against a half-done state (the
  > 2026-08-22 workspace-clobber incident: `set -e` cannot do this job — POSIX exempts every command
  > of an AND-OR list but the last, so a denied `mkdir d && cd d` chain does not abort the script).
  > Still no prompt — the stopped call renders a definitive `[blocked by workspace confinement: …]`
  > error label; an unstopped confined failure with denial-shaped output gets the weaker
  > `[likely blocked by workspace confinement: …]` heuristic label. Best-effort in both directions
  > (strerror text is locale-dependent; the kill races the shell's next command through a pipe) and
  > POSIX-only by design, mirroring the fail-fast preamble's Windows asymmetry.
  >
  > **Amended 2026-12-10 (ADR 0113; `adr-0056-amend-1210`).** A confined run still meets no prompt:
  > the denied command fails as above. What changed is the next move. In Auto with confinement on
  > and a backend that fences the filesystem, the model may send ONE `terminal` call again with
  > `unconfined: true` and a `justification` — an **Escalation** (`capcom know show escalation`) —
  > and that call meets an ordinary Approval gate whose yes runs it with no box (§4, the escalated
  > subproc rows). Both labels point at that move where it exists: when the calling Agent offers
  > escalation (`domain.EscalationOffered`, read by `terminal` alone), each label ends with
  > `; to run it outside confinement, call terminal again with unconfined: true and a justification — the user is asked to approve`
  > ahead of its closing bracket (`tools.withEscalationHint`, `internal/tools/exec_common.go`).
  > `python_exec`, the Console family and every cell where escalation is not offered keep the two
  > labels exactly as above.

`domain` gains an `os/exec` import. This is acceptable: confinement *is* about launching OS
subprocesses, so the public interface honestly says so, and `os/exec` is stdlib (ADR 0010's invariant
is about the **root module path**, not stdlib breadth). `ErrConfinementUnavailable` is added to
`internal/domain/errors.go` and re-exported at the root alongside `ErrAutoUnavailable`.

This matches the plan's words "`fn` builds + runs the `*exec.Cmd`; the backend owns the wrapping"
literally, with the ambiguity resolved in the only internally-consistent direction: the **tool** builds
and runs the cmd; the **backend** wraps it.

### 2.3 Backend obligations

Every backend implements the same `Confine`, build-tagged per OS — four today: seatbelt on macOS,
landlock and the namespace backend on Linux *(two since 2026-09-17, selected in that order, §2.6)*, and
the restricted token on Windows (§9); every other OS keeps `denyConfiner`
(which now reports `AutoEligible()==false` and is never handed a cmd to confine, because the disposition
gates the subprocess surface when caps are insufficient).

> **Amended 2026-07-22 (§9, ADR 0020).** Windows gains a **third** backend — a restricted,
> Low-integrity token handed to `SysProcAttr.Token`. It is neither an argv rewrite nor a re-exec
> wrapper: there is **no Windows helper mode and no `__confined-exec` sentinel arm**, because Windows
> has no "restrict myself, then exec in place" API for a helper to call. Its obligations are in §9.

**macOS (P3.3, `//go:build darwin`).** `Confine` generates a `sandbox-exec` profile string from `box`
(deny default; `allow file-write*` under `WorkspaceRoot` + each `WritablePaths` entry; network
allow-by-default, switching to a deny-list only when `box.NetworkAllow` is non-empty and used as a
*tightening* list), then rewrites:

```
cmd.Path = "/usr/bin/sandbox-exec"
cmd.Args = ["sandbox-exec", "-p", <profile>, <original cmd.Path>, <original cmd.Args[1:]...>]
```

The original `Stdin/Stdout/Stderr/Dir/Env` are inherited by `sandbox-exec`, which execs the real child.
The profile is a **pure function of the box** and is unit-tested as a string with no process (hermetic,
runs in the dev env), per P3.3's acceptance.

**Linux (P3.2, `//go:build linux`).** Go cannot run user code between `fork` and `execve` without CGO,
and the cross-build is `CGO_ENABLED=0`. The portable realisation of "apply landlock to the child before
`execve`" is therefore a **re-exec wrapper**: `Confine` rewrites the command to re-invoke the Apogee
binary itself in a hidden helper mode that, as a *separate process*, applies the landlock domain to
itself and then `syscall.Exec`s the original argv. Landlock domains survive `execve`, so the target runs
confined; the parent (the main Apogee process) never called `RestrictSelf`, so it stays unrestricted.

```
cmd.Path = <self executable, os.Executable()>
cmd.Args = [<self>, "__confined-exec", <box, base64-JSON>, "--", <original cmd.Path>, <original args...>]
```

The `__confined-exec` subcommand lives in `cmd/apogee` (it is a process entry point, not library
logic) and calls a single exported helper in `internal/platform`, e.g.

```go
// internal/platform (linux) — the in-child half of the wrapper
func ApplyLandlockAndExec(box domain.ConfinementBox, argv []string) error
```

which first calls `runtime.LockOSThread()` (never undone), then builds the ruleset from `box`
(workspace-write + `WritablePaths`; a TCP-connect restriction — from landlock ABI 10 a UDP
bind and connect/send restriction too — added only when the box opts into network-deny), sets `PR_SET_NO_NEW_PRIVS`, calls `landlock_restrict_self`, then `syscall.Exec(argv[0],
argv, os.Environ())`. The lock comes first because `PR_SET_NO_NEW_PRIVS` and `landlock_restrict_self`
bind to the calling OS thread only: without it the Go scheduler may move the goroutine between the
restriction and the exec, and the exec'ing thread would be an unrestricted one.
`internal/platform/landlock_guard_test.go` fails if the lock stops being the function's first
statement or is ever released. Both halves use **raw `golang.org/x/sys/unix` syscalls** (`SYS_LANDLOCK_*` over the
typed `LandlockRulesetAttr`/`LandlockPathBeneathAttr`) — no CGO, consistent with `CGO_ENABLED=0`. P3.2
decides raw-syscall vs the `github.com/landlock-l/go-landlock` helper and records it in the commit; the
*contract* above is the same either way.

> **Amended 2026-11-11 (ADR 0112, plan `2026-11-11 - 01` item 9).** From landlock ABI 9 the ruleset
> also handles `LANDLOCK_ACCESS_FS_RESOLVE_UNIX` and closes the set the bwrap rung masks (the item-8
> amendment below): the user runtime dir(s) and `/run/docker.sock` / `/run/podman/podman.sock`.
> `Confine` plans them in the parent with the same `planUnixSockets` and carries them in the encoded
> box (`ConfinementBox.UnixSockets`), never re-reading them from the child's environment, whose
> `TMPDIR` is the scratch dir. In the child, `planResolveUnixRules` grants the right beneath every
> entry of `/` except a closed path and an entry on the way to one, descending into each such
> ancestor (`/run`, `/run/user`, `/run/podman`, or `/tmp` for a runtime dir there) to grant its other
> entries; no ancestor of a closed path gets a rule of its own, symlinks get none, and each agent
> socket beneath a closed path (`$SSH_AUTH_SOCK`, gpg-agent's) gets one on its socket file or
> directory. Every socket rule carries `RESOLVE_UNIX` alone, and no writable root's rule carries it,
> so a root that contains a closed path cannot re-open it. Abstract sockets are not scoped, and every
> other pathname socket stays reachable, so the backend still discloses `connect(2) AF_UNIX`.

> **Why re-exec the Apogee binary rather than ship a separate helper executable.** A single static
> artifact stays a single static artifact (Standing Requirement 2). The helper mode is gated behind an
> argv sentinel (`__confined-exec`) that the normal CLI never surfaces, dispatched in `main` before
> Cobra. The box is passed inline (argv) so the helper needs no shared state with the parent — coherent
> with statelessness (ADR 0008).

**Linux (namespace, 2026-09-17, `//go:build linux`;
[ADR 0081](../../.capcom/knowledge/decisions/adr-0081.md)).** The second Linux
backend, selected when landlock cannot fence on this kernel (§2.6). It is an **argv rewrite** of the
seatbelt shape, not a re-exec of the Apogee binary: the launcher is bubblewrap (`bwrap`), taken once at
construction as an optional external enhancement (ADR 0042 §4 — Linux's bounded exception, macOS's
twin) from the first executable among `/usr/bin/bwrap`, `/bin/bwrap`, `/usr/local/bin/bwrap` and
`/run/current-system/sw/bin/bwrap` — never from `PATH` (amended 2026-10-02) — and `Confine` rewrites:

```
cmd.Path = <bwrap, the first trusted candidate at construction>
cmd.Args = [bwrap, "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--die-with-parent",
            "--unshare-pid",
            ("--unshare-net" iff box.NetworkAllow is non-empty),
            "--bind", <root>, <root> (for WorkspaceRoot and each existing WritablePaths entry, canonicalised),
            "--tmpfs", <dir> (for each maskable user runtime dir),
            "--ro-bind", "/dev/null", <sock> (for each existing system container socket),
            "--ro-bind", <agent>, <agent> (for each agent socket beneath a masked runtime dir),
            "--symlink", <target>, <link> (for each symlink beneath a masked runtime dir on an agent path),
            "--", <original cmd.Path>, <original cmd.Args[1:]...>]
```

The original `Stdin/Stdout/Stderr/Dir/Env` are inherited by `bwrap`, which execs the real child inside
a user namespace and a mount namespace whose root is a read-only bind of `/` with the box's roots bound
read-write over it: an out-of-box write fails with **EROFS**. `Confine` sets `Setpgid`, which the
subprocess funnel replaces with `Setsid` on a one-shot run (§2.4, amended 2026-10-05) — either way
`bwrap` and its child share one process group, since a session leader's PGID is its PID — and
`--die-with-parent` kills the child when `bwrap` dies. The flag line is a
**pure function of the box** and is unit-tested as argv with no process (hermetic), exactly as the
seatbelt profile is. Never `--new-session`. *(Amended 2026-11-03, code audit, ADR 0081 amendment
1103:)* every run carries `--unshare-pid`, which this paragraph used to forbid: without a PID namespace
the fresh procfs lists the host's processes, so a same-uid child could write outside the box through
`/proc/<apogee-pid>/root/…` (resolved against apogee's own, unconfined mount namespace) and, where
`ptrace_scope` allows, read apogee's memory. The feared cost does not exist: a process group belongs to
the host, the child's processes keep their host PIDs and the group they inherited, so the negative-PID
teardown kill still reaches them. *(Amended 2026-10-05,
code audit:)* the detach `--new-session` would buy comes from the fork instead — the subprocess funnel
starts every confined one-shot run as a session leader (§2.4), so bwrap and its child hold no
controlling terminal to inject keystrokes into with `TIOCSTI` — while on the Console's pty run the flag
would detach the child from the terminal the tool drives. The parent process is
never restricted; a backend whose construction probe failed (§5) answers every `Confine` with
`ErrConfinementUnavailable` carrying the reason — never an unfenced run.

> **Amended 2026-11-11 (ADR 0112, plan `2026-11-11 - 01` item 8).** The flag line now closes the
> pathname unix sockets of the same-user spawning services ADR 0112 names, planned once by
> `planUnixSockets` (`internal/platform/unixsockets_linux.go`) from the host as `Confine` finds it.
> An empty `--tmpfs` masks the user runtime dir — `$XDG_RUNTIME_DIR` when absolute, and
> `/run/user/<uid>` — but only one that exists, is a directory owned by the uid with mode 0700, and
> neither is nor contains `/`, the temp dir, the home dir or a box root (a stray
> `XDG_RUNTIME_DIR=/tmp` masks nothing). `/dev/null` is bound read-only over `/run/docker.sock` and
> `/run/podman/podman.sock` where they exist. The agent sockets beneath a masked dir —
> `$SSH_AUTH_SOCK`, `<runtime dir>/gnupg`, `$GNUPGHOME` or `~/.gnupg` — are bound back read-only,
> at their canonical paths; every symlink beneath a masked dir that the environment-named path
> resolves through (a `$SSH_AUTH_SOCK` naming a link to `keyring/ssh`) is recreated with its host
> target, so the path the environment names resolves in the box too (closeout follow-up FU1). The
> masks follow the writable binds, so a writable root that contains a masked path cannot bind it
> back, and the agent re-binds and links come last. The construction probe carries the same masks. A socket
> anywhere else (a tmux server under `/tmp`) stays reachable, so the backend still discloses
> `connect(2) AF_UNIX`.

**The `/dev/null` device exemption (amendment, 2026-08-13).** Both path-policy POSIX backends (landlock,
seatbelt) allow writes to the literal device file `/dev/null`, *in addition to* the box's writable roots. Without it the POSIX shell
redirection idiom (`2>/dev/null`) is denied inside every confined tool call; `/dev/null` is a
side-effect-free data sink, so exempting it from the write fence widens nothing an agent — or a
reviewer of one — could ever observe. The obligation is backend-local:

- **Linux.** `applyLandlock` adds one path-beneath rule for `/dev/null` after the writable-roots loop,
  carrying a *file-applicable* mask (`LANDLOCK_ACCESS_FS_WRITE_FILE`, plus `..._TRUNCATE` at ABI ≥ 3 —
  `> /dev/null` opens with `O_TRUNC`). It must not carry a directory root's mask: `landlock_add_rule`
  returns `EINVAL` when a rule carries directory-only rights on a non-directory `parent_fd`. The mask
  is chosen per rule, not per call site: `allowWriteBeneath` fstats each rule's `parent_fd` and gives a
  directory the full write-class mask and anything else — `/dev/null`, or a writable root that is a
  regular file — the file-applicable one, so a file root is writable in place (write, truncate) while
  unlink, rename-over and every sibling in its directory stay denied (amendment, 2026-11-11). A missing
  `/dev/null` (`ENOENT`) skips the rule; any other open or `fstat` error fails the confinement closed.
- **macOS.** `seatbeltProfile` emits `(allow file-write* (literal "/dev/null"))` after the
  `(deny file-write*)` line, unconditionally — including for a box with no writable roots at all. No
  canonicalization is needed: `/dev/null` is not a symlink on macOS.

Three properties of the exemption are contract, not incident:

1. **It is backend-level.** It is *not* part of `ConfinementBox` — no writable-path entry is synthesised
   for it — and it does not appear in the exec fence's writable set (`internal/security/execsafety.go`).
   The box stays pure policy (workspace + user paths), and every box-construction site inherits the
   exemption for free.
2. **The exempt set is exactly `/dev/null`** for landlock and seatbelt. No other device is write-exempt
   there — `/dev/tty`, `/dev/zero`, `/dev/stdout` and the rest stay fenced. Extending the set is a
   change to *this contract*, not a backend detail — and this is that change, once: *(amended
   2026-09-17, ADR 0081)* **the namespace backend's write-exempt set is bwrap's minimal `--dev /dev`
   device set** — the set is defined by bwrap, named here by reference, not enumerated by this
   contract. A live run (bwrap 0.12, 2026-09-17) shows the device nodes `null`, `zero`, `full`,
   `random`, `urandom`, `tty`; the symlinks `ptmx` → `pts/ptmx`, `fd` → `/proc/self/fd`, `core` →
   `/proc/kcore` and `stdin`/`stdout`/`stderr` → `/proc/self/fd/N`; a fresh `devpts` at `/dev/pts`;
   a private `tmpfs` at `/dev/shm`; and, only when bwrap itself holds a controlling terminal, that
   terminal at `/dev/console`. Each entry is either side-effect-free (a sink, a source, a private
   scratch mount), a symlink into the child's own `/proc` view, or the terminal the child already
   owns *(2026-10-05: only the Console's pty run owns one — a one-shot run starts in a new session
   with no controlling terminal, §2.4, so its `/dev/tty` open fails with `ENXIO` and it has no
   `/dev/console`)*, so the wider set widens nothing the box protects; it is still backend-level (property 1
   holds — nothing is synthesised into the box) and any further widening is again a change to this
   contract.
3. **Reads are untouched.** No backend fences reads (landlock never handles read; the seatbelt
   profile denies only `file-write*`; the namespace backend's `--ro-bind / /` leaves reads and exec
   open), so device *reads* were never gated and the exemption changes
   nothing for them.

Windows (§9) is unaffected: its backend fences by integrity label rather than by path, and the `NUL`
device is not label-fenced.

### 2.4 Process-tree teardown and cancellation

The wrapping changes the process tree (`sandbox-exec` is the parent of the real child on macOS; the
re-exec helper execs-in-place on Linux, preserving the PID; on Windows there is no wrapper process at
all — §9.2 — but a shell still spawns descendants). A naïve `cmd.Process.Kill()` may leave descendants.
The contract makes teardown OS-agnostic for the tool: **one container holds the descendants, and cancel
kills the container.** What the container *is* is the only per-OS part — as is, on POSIX, what a
descendant can do to leave it (the residual below).

- **Backend obligation (POSIX):** `Confine` sets `cmd.SysProcAttr.Setpgid = true` so the wrapped child
  and its descendants share a process group. The Windows backend sets **no** `SysProcAttr` field other
  than `Token` (§9.2) — its container is owned entirely by the tool, below.
  **Amended 2026-10-05 (code audit — confined children kept the controlling terminal): a confined
  one-shot run is a session, not a bare group.** After `Confine`, the subprocess funnel
  (`internal/subprocess`, `session_unix.go`) replaces `Setpgid` with `Setsid` on every POSIX backend
  — bwrap, landlock and seatbelt alike — so the child leads a new session with no controlling
  terminal: `/dev/tty` fails with `ENXIO`, and a confined command cannot `TIOCSTI` keystrokes into the
  operator's terminal. Replace, never add: Go runs `setpgid` after `setsid` in the child, and
  `setpgid` on a session leader fails with `EPERM`. The container is unchanged — a session leader's
  PGID is its PID, the group the negative-PID kill below aims at. The Console's pty run keeps its
  own `Setsid` + `Setctty` on the pty, the one confined run that owns a terminal.
- **Tool obligation (P3.8) — POSIX:** the execution tools set `cmd.Cancel` to signal the **negative PID**
  (`syscall.Kill(-cmd.Process.Pid, SIGKILL)`) and set a short `cmd.WaitDelay`, so a ctx cancel / timeout
  reaps the whole group — no orphaned `sandbox-exec`, no orphaned child.
  **Amended 2026-08-12 (hostile-bytes hardening, item 18): teardown runs on EVERY exit, not only on
  cancellation.** The same group kill also runs after a normal `Wait` (`ProcessTeardown.Reap`,
  `internal/platform/teardown.go`), so a descendant the command backgrounded does not outlive a
  clean exit either — the one-shot contract holds on all three paths, not two. A `cmd.WaitDelay`
  that expires is now reported (`exec.ErrWaitDelay`) instead of falling through to the leader's own
  exit code, which rendered a wedged drain as a success.
  **Residual — POSIX only (stated 2026-08-14, security audit PL-1):** a process group holds every
  descendant that has not *deliberately left it*. A descendant that calls `setsid` / `setpgid(0,0)`
  becomes its own group leader, so no negative-PID kill aimed at the run's group reaches it: it escapes
  both `cmd.Cancel` and the clean-exit reap and survives the call, while the tool reports the leader's
  own exit status. It remains inside whatever write-fence the Confiner installed — changing process
  group sheds no landlock ruleset, no seatbelt profile and no mount namespace — so what is lost is
  supervision, not confinement *(and under the namespace backend, 2026-09-17, less of that:
  `--die-with-parent` kills the child when `bwrap` dies, whatever group it moved to)*. *(Amended
  2026-11-03, ADR 0081 amendment 1103: under the namespace backend the residual does not hold. The run
  has a PID namespace of its own (`--unshare-pid`), and when its pid 1 — bwrap's reaper — dies, killed
  by the group kill or exiting once the command has, the kernel kills every process left in it, so a
  setsid escapee dies with the run on both teardown paths.)* Enforcing against it (a subreaper, descendant tracking) was **rejected**: deliberately
  backgrounding a process is legitimate `terminal` use. Windows has no counterpart — its Job Object
  holds a descendant unless the job permits breakaway, which this one does not.
- **Tool obligation — Windows (Phase 5):** Windows has no process groups, so the container is a **Job
  Object** created before `Start` with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, which the started process is
  assigned to and which `cmd.Cancel` **terminates** (`TerminateJobObject`) instead of killing the leader;
  `cmd.WaitDelay` is identical. A job that could not be created or assigned degrades to a leader-only
  kill, never to a failed command — teardown is a safety net, not the confinement fence (ADR 0020).
  Two Windows-only properties follow from the facility and are deliberate:
  - **The assignment happens just after `CreateProcess` returns**, because creating a process directly
    into a job needs `PROC_THREAD_ATTRIBUTE_JOB_LIST` on a `STARTUPINFOEX`, which `syscall.SysProcAttr`
    cannot express and a suspended start cannot substitute for (`os/exec` closes the initial thread
    handle). The residual window closes before a shell has parsed its command line.
  - **The `KILL_ON_JOB_CLOSE` limit is cleared before the handle is closed** on a completed run, so
    closing the handle is never itself a teardown. The limit's job is the crash path — apogee dying
    mid-run with nobody left to make the call; every path that started a process terminates the job
    explicitly first, `cmd.Cancel` on the cancelled one and `reap` on the clean one (amended
    2026-08-12, item 18: a process the command deliberately left running does **not** outlive the
    call, on either OS — subject, on POSIX, to the setsid residual stated above).

The tool never needs to know *how* the command was wrapped, and every backend's observable behaviour
is the same: the container contract abstracts them all. The run is governed by the **cmd's own context**
(built with `exec.CommandContext`); the `ctx` passed to `Confine` covers only the (synchronous,
non-blocking) preparation and is not the run's lifetime.

### 2.5 Rejected alternatives

- **Keep `fn func(ctx) error`.** Rejected — §2.1: it can only confine a subprocess via per-thread
  in-process landlock, the exact contortion ADR 0012 deleted, and it is impossible on macOS.
- **`RunConfined(ctx, box, ConfinedCommand) (ConfinedResult, error)` — backend runs the cmd and returns
  captured output.** Tempting (the backend owns the full lifecycle, including teardown). Rejected for v1:
  it duplicates a slice of `os/exec` into `domain` (`Path/Args/Dir/Env/Stdin` + `Stdout/Stderr/ExitCode`)
  and bakes in capture-only I/O, foreclosing streaming if a later tool wants it. Prepare-in-place keeps
  the tool in control of I/O for one extra obligation (the process-group kill), which the `Setpgid`
  contract makes a two-line idiom. Revisit post-v1 only if a backend appears that cannot express its
  wrapping as argv-rewrite + `SysProcAttr` (none of landlock/seatbelt/bwrap/the Windows token backend
  do — the last sets only `SysProcAttr.Token`, §9.2, ADR 0020).
- **A separate helper binary for the Linux re-exec.** Rejected — §2.3: it breaks the single-artifact
  property for no benefit; the argv-sentinel self-re-exec is standard and self-contained.

### 2.6 Host wiring (P3.4)

`cmd/apogee` stops injecting `denyConfiner` and selects the **real backend for the host OS** behind build
tags — `platform.NewConfiner()` returns the landlock backend on Linux, the seatbelt backend on macOS,
and `denyConfiner` elsewhere. *(Amended 2026-09-17, ADR 0081: Linux has two rungs — landlock when it
can fence writes (ABI ≥ 1), else the namespace backend; when neither fences, the namespace backend is
returned carrying both reasons in `Capabilities().Unavailable`. The order lives in one place,
`selectLinuxConfiner`, so the session and report selectors cannot disagree; the namespace backend is
constructed lazily because its probe forks `bwrap`.)* *(Amended 2026-07-22, §9: Windows is no longer "elsewhere" — it selects
the token backend at or above build 17763, and `denyConfiner` only below that floor.)*
The `ConfinementBox` is built from the injected
`WorkspaceDir` plus the embedder-set `Config.ConfineWritablePaths`/`Config.ConfineNetworkAllow`
(no config key fills either — ADR 0012's 2026-10-02 note; today the one `WritablePaths` entry is the
session scratch dir) (see §7 — the
toolchain's cache/temp dirs must be writable inside the box or `go test`/`pip` fail under confinement;
since 2026-09-15 they are redirected into the session scratch dir the box already holds). The `main` entry
point dispatches the `__confined-exec` sentinel before Cobra (§2.3).

---

## 3. The `workspaceScopedWriter` marker

### 3.1 Requirements

ADR 0012 / D1 need a signal that says *"this is one of Apogee's own write tools, path-safety-bounded to
the workspace — code Apogee wrote and tests."* Such a tool needs **no OS confinement**: the same trusted
boundary that auto-approves it in Allow-Edits is what bounds it in Auto. The signal must be:

1. **Detectable** by the dispatch disposition (`internal/agent`).
2. **Carried only by Apogee's own tools** — a third-party tool from outside the module **structurally
   cannot fake it** (D1's explicit words: "cannot fake from outside `internal/`").
3. **Survives `registry.Subset`** so a sub-agent one level down inherits it (D2) — automatic if it is a
   property of the tool *value*, not a side-table.
4. **Able to classify the call's write target** as in- or out-of-workspace *before* `Execute`, because
   P3.4's disposition auto-runs an in-workspace write but gates an out-of-workspace one (§4).

### 3.2 The mechanism

A Go interface is satisfied **structurally**, so an exported marker with only exported methods can be
faked by any third-party type that happens to have those methods. The unfakeable construction is an
**unexported method on an interface defined in the same package as the tools that carry it** — only
types in that package can name the method, and a different *module* cannot even import the package
(Go's `internal/` rule). Both conditions point to one home: `internal/tools`.

```go
// internal/tools/workspace_scoped.go  (P3.7 lands this file)
package tools

// workspaceScopedWriter is the unexported marker carried only by Apogee's own
// write tools. Its unexported method means no type outside this package — and no
// third-party tool in another module — can satisfy it, so the dispatch disposition
// may trust it as "Apogee's own path-safety-bounded write" (ADR 0012 D1).
type workspaceScopedWriter interface {
	domain.Tool

	// workspaceWriteTarget resolves the absolute path this call would write, so
	// dispatch can classify in- vs out-of-workspace before Execute (§4). ok is false
	// when the call writes nothing inspectable (then dispatch treats it as in-bounds).
	// It performs no write — pure path resolution, reusing security.ResolveInRoot's logic
	// without enforcing containment. It yields the path in BOTH spellings: the
	// absolute path the argument NAMES, and that path symlink-resolved. Only the
	// resolver sees the two, and they differ exactly when the argument travels
	// through something that is not the directory it appears to be — the fact the
	// disclosure accessor below hands the surfaces that show the call.
	workspaceWriteTarget(call domain.ToolCall) (target writeTarget, ok bool)
}

// IsWorkspaceScopedWriter reports whether t is one of Apogee's own workspace-scoped
// write tools — the signal dispatch keys on to auto-approve an in-workspace write in
// Allow-Edits/Auto with no OS confinement and no Approval (ADR 0012 D1/D5).
func IsWorkspaceScopedWriter(t domain.Tool) bool {
	_, ok := t.(workspaceScopedWriter)
	return ok
}

// WorkspaceWriteTarget exposes the marker's target-path resolution to dispatch
// without exporting the marker interface itself. Returns ("", false) for any tool
// that is not a workspace-scoped writer.
func WorkspaceWriteTarget(t domain.Tool, call domain.ToolCall) (string, bool) {
	target, ok := writeTargetOf(t, call)
	if !ok {
		return "", false
	}
	return target.Real, true
}

// ResolvedWriteTarget is the DISCLOSURE half of the same seam: the path the write
// really lands on, returned only when it differs from the path the argument names,
// and "" otherwise. Dispatch puts it on the ToolCallEvent and the ApprovalRequest so
// the pane, the tool card and the write's own result can name where a call goes —
// the same resolution the classification above judged it by, so a surface and the
// gate can never be two readings of one call.
func ResolvedWriteTarget(t domain.Tool, call domain.ToolCall) string {
	target, ok := writeTargetOf(t, call)
	if !ok || target.Real == target.Named {
		return ""
	}
	return target.Real
}
```

Each built-in write tool gains the two unexported methods (one-liners delegating to its existing
arg-decode + `security.ResolveInRoot`-style logic). `internal/agent/dispatch.go` calls `tools.IsWorkspaceScopedWriter`
/ `tools.WorkspaceWriteTarget` — a detection-only import, and **`internal/agent` already imports
`internal/tools`** (`loop.go` defaults the registry via `tools.NewDefaultRegistry`), so this adds no new
package edge and no cycle (`tools` imports only `domain`).

### 3.3 Who carries it

- **Today (7 carriers):** `write_file`, `single_find_and_replace`, `multi_find_and_replace`,
  `edit_existing_file`, `copy_file`, `move_file` and `delete_file` — every built-in that writes
  through apogee's own path-safety funnel. The read side (`read_file`, `list_dir`, `grep`, …) is
  `ReadOnly()` and carries nothing. *(Corrected 2026-10-02: this bullet still described the P3.1-era
  set of four built-ins, with `write_file` the lone writer.)*
- **A future writer** — a `patch`/apply-edit tool — carries it too; a read-only tool such as `diff`
  does **not** (it needs no disposition help; Plan already runs it).
- **Never carried by:** `terminal`, `python_exec`, the `git_*` tools (subprocess surface — OS-confined
  in Auto, not marker-bounded; the hardened git read set takes the RO-subproc row instead);
  `web_fetch`/`http_request`/MCP (`ExternalEffectTool`); `sub_agent` (the recursion
  point — D2, carries no disposition marker); any third-party tool (structurally cannot).

**A marker-carrier's own subprocess child gets the box (2026-08-26).** The marker says the tool's
own writes are path-safety-bounded; it says nothing about a subprocess the tool spawns. `move_file`
and `delete_file` stage the index half of the operation through git (`internal/tools/git_stage.go`),
so in the ONE cell where a subprocess call would be **Confined** — Auto · `confine-to-workspace` ·
`Capabilities().FSWrite` — the writer's **Run** verdict carries the box (`resolution.confineChildren`)
and `executeRun` installs the Confinement handle, so that child confines exactly as a `git_status`
call's would. Nothing about classification, gating or the lower rungs changes: on every other rung
the child's bound is its **hardened argv** — apogee's own fixed `git add -A -- :(literal)<path>`,
with the repository's command-valued config refused (`internal/gitexec`; a config probe that times
out, wedges its drain or overruns the output cap refuses too, never passes; since 2026-11-18 a
repo-local merge driver is neutralised with `-c merge.<x>.driver=` instead, and refuses only a
content merge, which `git add` is not — ADR 0012 amendment 2026-11-18) — which is
the blast radius `classWorkspaceWrite` already declares, so D5's "no Confine in the lower modes"
stands. The runtime demote (D4) stays **Confine-only**: an unconfinable child here is the staging's
own best-effort skip (a `(git staging skipped: …)` note), never a demote, because the file operation
has already happened by the time the child runs.

### 3.4 Survives `Subset`; sub-agents inherit it

`registry.Subset(names…)` returns the **same tool values** under a new registry (it copies pointers, not
data). The marker is a method set on those values, so a sub-agent constructed with
`Subset("write_file", "grep")` sees `write_file` still carry the marker — the disposition is identical
one level down (D2), for free, with no threading.

### 3.5 Rejected alternatives

- **An exported marker in `domain`** (e.g. `WorkspaceScopedWriter` with an exported `WorkspaceScoped()
  bool`). Rejected — a third-party tool satisfies it structurally; it fails requirement 2.
- **An exported embeddable struct `domain.WorkspaceScopedWriter{}` with an unexported method.** Rejected —
  anyone can embed an *exported* type and inherit its unexported method via promotion, so it is fakeable.
- **A name-set side-table built by `NewDefaultRegistry`** (`cfg.WorkspaceScopedTools map[string]bool`).
  Rejected — weaker (a name, not a structural type), and it must be re-filtered through every `Subset`
  to follow a sub-agent, where the type marker rides the tool value automatically.

---

## 4. The per-call **Resolution** — the one verdict dispatch executes (D5)

> **Amended 2026-07-02 (Resolution refactor, item 2).** §4 previously described only the
> post-guard **ladder stage** (the "per-call disposition"). The **Resolution** subsumes it: the
> single, complete verdict for one call — the guard floor, the ladder table, the confinement
> capability, and the precomputed runtime contingency — computed in full by the pure `resolve()`
> (`internal/agent/resolution.go`) *before* anything executes. Dispatch is a thin executor that
> gathers facts, calls `resolve()` once, and carries out the verdict; it holds no ladder,
> guard-tier, or demote decision of its own. "Disposition" is **retired from code** (it named only
> the ladder stage). See the glossary → **Resolution** (`capcom know show resolution`) and the 2026-07-02 clarification in ADR 0013.
> The section number is kept because code comments cite "§4".

> **Amended 2026-07-25 (url-safety choke point; ADR 0012 amendment 2026-07-25).** The **net** class
> no longer means "declares `EffectNetwork`" — it means "declares it **and** carries the unexported
> url-filter marker", which is obtainable only by embedding `internal/tools`' network funnel (the
> single path from a tool to the network, which applies the host's `URLGuard`). An `EffectNetwork`
> tool **without** the marker is the new **3p-net** class and **gates** in Auto, with its own gate
> reason. Tighten-only; `confine=false` is unaffected.

> **Amended 2026-07-26 (the RO row is a floor, not a trump card; url-safety live-gap audit H-1).**
> The **RO** row applies **only to a tool carrying no other class marker**. A tool that declares
> itself read-only **and** is also subproc / net / 3p-net / mcp / WS-write takes **that class's
> row**, in every mode — the marker is unfakeable by construction, `ReadOnly()` is a bare
> self-declaration, and the declaration can never outrank a structural fact about what the tool
> does (ADR 0012's core invariant: never both unsupervised *and* unbounded). `classifyTool`
> *(since 2026-09-15 `tools.Classify`, `internal/tools/classify.go` — beside the markers it reads)*
> expresses this through its check ORDER: every marker is consulted first and **RO is the terminal
> floor**, reached only by a tool no marker claimed. The declaration keeps its other jobs — Plan
> mode's menu filter and Ask-Before's harmless-read skip still read it. Two shipped built-ins move
> as a result: `git_diff_range` and `diagnostics` declare read-only **and** launch an OS subprocess
> (the system `git`, the Go toolchain), so they now ride the **subproc** row — `confine` in Auto
> with the caps-insufficient `gate` fallback, `gate` on the middle rungs, `refuse` in Plan (they
> stay in Plan's read-only menu, which is a UX affordance; the class is the boundary). Tighten-only
> in every cell; `confine=false` is unaffected. *(Since 2026-09-14 Plan's menu is read-only plus
> the scratch-dir writers — the note on the 2026-08-02 block below.)*
> **Superseded in part 2026-09-06 (see that block below):** the rule stands for every other marker
> carrier, but `git_diff_range` — with `git_status` and `git_log` — now carries the
> `readOnlySubprocess` marker and takes the **RO-subproc** row, run in every mode; `diagnostics`
> keeps the **subproc** row this block gave it.

> **Amended 2026-08-02 (one classification: the Plan menu keys on the ladder's fact).** The
> amendment above left the Plan **menu filter** reading `ReadOnly()` while the Plan **row** read the
> class, and recorded the gap in footnote ² as deliberate. It was not sustainable: Plan advertised
> `git_diff_range` and `diagnostics` and then refused the call, which reads to a small model as a
> broken tool rather than as a mode boundary. Both now key on ONE predicate — `planAdmits`
> (`internal/agent/resolution.go`), which is `classifyTool(tool) == RO` *(since 2026-09-15
> `tools.Classify(tool) == tools.ClassReadOnly`)* — so the menu can never
> offer what the ladder refuses. **Plan drops those two tools from the menu**; the `sub_agent`
> recursion point stays (it is `Delegate`d before the ladder, never a leaf). `ReadOnly()` keeps its
> remaining jobs: it is the terminal-floor input to `classifyTool` *(since 2026-09-15
> `tools.Classify`)* and what self-regulation's
> read/write tally reads *(2026-10-13: self-regulation left the core with ADR 0076 D1; the
> terminal-floor input is the job that remains)*. Menu-only change; no ladder cell moves, and no verdict changes.
> **Note 2026-09-14 (the second loosen, ADR 0012 amendment of that date):** the menu now keys on
> `planOffers` — `planAdmits` plus Apogee's own **WS-write** carriers whenever a session scratch
> dir is set — and the Plan ladder row runs a WS-write whose resolved target is inside that dir
> (`writeTargetInScratch`, read from the same `classifyWriteTarget` resolution as the fence
> facts). The agreement is unchanged in kind: the menu never offers what the ladder refuses on
> every target, and `planmenu_test.go` pins it over the registry with and without a scratch dir.

> **Amended 2026-08-12 (the writable box fences `argv[0]` too; hostile-bytes hardening, items 2 and
> 5).** `box.WritablePaths` was read only by the OS backends that build the *write* fence, so
> nothing stopped a confined Auto call planting an executable inside its box and a later
> **unconfined** call running it from outside — the box bounded the write and then vouched for the
> bytes. Every site that resolves a program now refuses an `argv[0]` landing inside the workspace
> root or any `box.WritablePaths` entry, before anything starts
> (`security.RefuseExecFromWritablePath`, wrapped package-locally in `internal/tools`,
> `internal/mechanisms` and `internal/present` — *the wrappers are gone, see the 2026-08-30
> amendment below; `internal/mechanisms` itself was deleted by ADR 0076 D1*). It is a **tool-side fence, not a ladder cell**: no
> cell moves and no verdict changes, it applies on the `Run` path exactly as on `Confine` (an
> unconfined site passes a nil box, leaving the workspace root as the whole fence), and it reaches
> the one exec that never gets a Resolution at all — rung 1's OS opener, which `present_document`
> fires read-only in every mode (ADR 0019), and which also stopped resolving its program by bare
> name against apogee's inherited `PATH`. The scoped environments close the same door from the
> child's side: `platform.Host.ScopeEnv` now takes the workspace root and drops workspace-resident
> `PATH` entries, so git and the Go toolchain cannot redo the lookup the fence just refused. The
> ergonomics cost — an activated `<repo>/.venv/bin/python3` or `node_modules/.bin` is refused, with
> no switch — is accepted and recorded in the issue register (capcom, `apogee-8wy`) as L5.

> **Amended 2026-08-13 (the shell and the interpreter scope their child's `PATH` too;
> hostile-bytes residuals, item 2).** The scrub above reached only the allowlisted environments:
> `terminal` and `python_exec` inherit the operator's environment whole — minus apogee's own
> credentials — because an allowlist would break the developer tooling they exist to run, and
> `ScopeEnv` cannot express "everything inherited, with only `PATH` scoped". It now has a
> counterpart that can: `platform.Host.ScopeInheritedEnv` applies the same per-entry `PATH` rule
> to a whole inherited environment, and both tools (including python's interpreter-version probe)
> take `subprocessEnvScopedPath(root, …)`. `run_tests` deliberately keeps the unscoped inheritance
> its repo-authored runners need — a workspace-resident `node_modules/.bin/jest` IS the test
> command there.

> **Amended 2026-08-30 (the resolver is the only exec entry).** The package-local wrappers the
> 2026-08-12 record names — `refuseExecFromWritablePath` in `internal/tools`, `internal/mechanisms`
> and `internal/present` — are gone, and with them every hand-rolled `exec.LookPath` + fence pair
> beside them. Every site that resolves a program now calls `security.ResolveProgram`, which does
> the lookup and applies the refusal in one step: the shells and the hook door, MCP stdio, the
> settings editor, `git`, `python_exec`, `run_tests`, `diagnostics`, rung 1's OS opener, the
> keystore's secret-store probe, and `internal/config`'s `api-key-cmd`, which
> ran bare until now. It stays a **tool-side fence, not a ladder cell**: no cell moves and no
> verdict changes. Two things do move, at the edges. The fence reaches one program more — an
> `api-key-cmd` whose `argv[0]` resolves inside the workspace is refused before it runs, a relative
> `argv[0]` being made absolute against apogee's working directory first, so the wrapper script the
> manual tells operators to write keeps working unless it actually lands in the workspace. And a
> relative PATH answer — Go's `exec.ErrDot` included — is now refused AS relative rather than
> reported absent, so the settings editor announces a refusal where it used to announce an install
> hint, and the OS opener refuses loudly where it used to degrade silently.

> **Amended 2026-09-30 (one exec host per caller, one guarded client; architecture review
> 2026-09-30 #4, #7).** No cell moves and no verdict changes; what moved is where the facilities
> above are held. `internal/gitexec` keeps no package-level PATH lookup or launcher: every git run
> — a git tool's, the engine's tree snapshot (`tools.RunGitQuery`) and commit-secrets shadow runs,
> the snapshot store's — resolves and spawns through a `gitexec.Host` its caller passes, so the
> exec fence, the hardening and the command-config refusal above apply to a faked host exactly as
> to the real one. The git tools hand gitexec their `execHost` (`execHost.git()`) and `go vet`
> (diagnostics) launches through that same host's run, the one `execHost` `builtinTools` builds;
> an MCP stdio server takes its env scoping and teardown from the `mcp.Host` the composition root
> passes to `ConnectWith`. On the network side, `security.URLGuard.GuardedClient` builds the HTTP client for
> both the network funnel and the MCP HTTP transports — proxy resolution, the dial-time control
> (`DialFloor` / `DialPinDestination`), the fixed transport and the refused redirect — while each
> adapter keeps its own pre-flight and refusal wording (ADR 0012 amendment 2026-07-26, note
> 2026-09-30).

> **Amended 2026-10-02 (the copy's programs are fenced too; bwrap is the one exception).** No cell
> moves and no verdict changes. The TUI's copy writes — the system clipboard helper on unix and
> darwin (`wl-copy` under `WAYLAND_DISPLAY`, then `xclip`, `xsel`, `termux-clipboard-set` and WSL's
> `clip.exe`; `pbcopy` on darwin) and, inside tmux, `tmux load-buffer -w -` — were bare names
> handed to `exec.Command`, looked up on apogee's inherited `PATH` at launch, on every drag-copy the
> human makes, with no approval and no box behind them. They now resolve through
> `security.ResolveProgram` against the session workspace (`present.Clipboard`), inside the copy's
> Cmd body and off the Update goroutine: a candidate that resolves inside the workspace, or to a
> relative path, is refused and nothing runs. The copy stays best-effort — OSC 52 is unchanged
> beside it and a refusal, like a missing helper, surfaces nowhere. Windows keeps the Win32
> clipboard API, which runs no program. The 2026-08-30 list above no longer names the formatter
> probe, which left the tree when the autofix mechanism was retired. **The one program not resolved through
> `security.ResolveProgram` is bubblewrap** (§2 namespace backend): `NewNamespaceConfiner` takes
> `bwrap` once per process, at construction, before any session workspace exists, and only from a
> fixed list of absolute system paths — the first executable among `/usr/bin/bwrap`, `/bin/bwrap`,
> `/usr/local/bin/bwrap` and `/run/current-system/sw/bin/bwrap`. `PATH` never chooses it, so a
> workspace whose `PATH` entries reach apogee's own environment (a direnv-managed `PATH`, say) cannot
> substitute the program that builds the fence. None present ⇒ the namespace backend is unavailable
> (`bwrap not found in /usr/bin, /bin, /usr/local/bin or /run/current-system/sw/bin`); a bwrap found
> only on `PATH` ⇒ unavailable too (`bwrap at <path> is outside the trusted system directories`) and
> never executed. Both carry `CauseBackendAbsent`, and unavailable behaves as any unfenceable host:
> Auto gates to approval, unattended runs block, sync reactions are refused — there is no unconfined
> fallback.

> **Amended 2026-09-06 (a subprocess that is read-only by construction takes the RO row; ADR 0012
> amendment 2026-09-06).** The 2026-07-26 rule above — an unfakeable marker outranks a tool's own
> `ReadOnly()` declaration — **stands for every other marker carrier** and is superseded for **one**
> class only. `git_status`, `git_log` and `git_diff_range` carry an unexported `readOnlySubprocess`
> marker (`internal/tools/readonly_subprocess.go`, minted the way `workspaceScopedWriter` is and
> read by the resolver through `tools.IsReadOnlySubprocess`), and that marker is the new
> **RO-subproc** class: read-only **by construction**, a subprocess only by **mechanism**. It takes
> the **RO row in every mode, Auto included** — Plan offers and runs the trio, the middle rungs no
> longer gate it, and Auto runs it **unconfined**, exactly as it runs `read_file`. This is a
> **LOOSEN**, the first in §4, and what bounds it is the mint: the marker is spellable only inside
> `internal/tools`, and only for a tool that on every reachable path spawns git through `runGit`,
> passes `gitexec.DiffHardeningArgs` on every diff-producing invocation, validates each ref it accepts,
> and writes nothing to the tree, the index or the repository. A tool that grows a path missing any
> of those loses the marker in the same change.
>
> **Why the premise no longer holds.** The 2026-07-26 rule was written when "a subprocess is
> unbounded" was true of these three. Every hardening that closed that gap landed after it: the
> per-invocation hooks/fsmonitor switches and `GIT_CONFIG_NOSYSTEM` that neutralise the programs a
> repository names (`internal/gitexec`, reached through `runGit`), the `argv[0]` fence (2026-08-12)
> and the PATH-scrubbed child environment (2026-08-13) the blocks above record, the outright
> refusal of a repository whose own config names a program git would execute (2026-08-14, widened
> 2026-08-26), `gitexec.DiffHardeningArgs`' `--no-textconv --no-ext-diff` on every diff-producing path,
> and the two-part ref guard (`validRef` plus `looksLikeOption`). The engine, meanwhile, already
> runs that same hardened read-side git **unattended in every mode** for its tree-snapshot floor
> (`tools.RunGitQuery`, `internal/agent/treesnapshot.go`), so refusing the model the identical read
> in Plan was a rule outliving its reason. ADR 0012's core invariant is untouched: the call is
> bounded by construction, so "unsupervised" is no longer paired with "unbounded".
>
> **What does not move.** `classifyTool` *(since 2026-09-15 `tools.Classify`,
> `internal/tools/classify.go`)* consults the marker AFTER the workspace-write and
> external-effect markers and BEFORE the bare subprocess marker, so a tool that also writes the
> workspace or reaches the network still takes the outranking class — the marker narrows a
> subprocess call, it never widens one. The trio keeps its `Subprocess()` declaration, which still
> drives the execution mechanics (the scoped environment, the process-group teardown, the argv
> fence); only the classification changes. The scope is exactly those three tools: `diagnostics`
> stays **subproc** (the Go toolchain's argv is not Apogee's), so footnote ² below now applies to
> `diagnostics` alone, and MCP, network and every other tool are untouched. `confine=false` is
> unaffected — it returns before the class switch and already ran everything.

A Resolution is one of six **kinds** — `Run` · `Confine` · `Gate` · `Refuse` · `Delegate` · `Workflow` —
computed in a fixed, load-bearing order:

> **Amended 2026-12-05 (refocus check — a sixth kind and two rows the list did not show).** The
> code (`resolve()`, `internal/agent/resolution.go`) has a sixth kind, **`Workflow`**: a `fan_out`
> call, a background `sub_agent` call, or a `workflow` control call (ADR 0087, ADR 0089 D4,
> ADR 0094). Two rows also run between step 1 and step 2 below, in this order. First, the
> **step-cap wrap-up row**: in a wrap-up Turn whose spawn named an `output_path`, any call other
> than the write to that path ⇒ **`Refuse`** (`wrap-up: only <path> may be written`), un-audited
> like an unknown tool; the write itself meets its ordinary row. Second, in **Plan with no session
> scratch dir**, a `fan_out` or `workflow` call ⇒ **`Refuse`** — the workflow folder would have to
> live in the scratch dir. Step 2 then routes: a `workflow` control call ⇒ **`Workflow`** (it
> spawns nothing, so no depth bound applies); `sub_agent` ⇒ **`Delegate`** and `fan_out` or a
> background `sub_agent` ⇒ **`Workflow`**, both **`Refuse`d** at the depth bound. The unknown-tool
> refusal and step 3 are unchanged.

1. **Guard floor first (tighten-only, ADR 0012 / P3.6).** A Tier-1 dangerous action or a tripped
   circuit-breaker ⇒ **`Refuse`** in every mode. A Tier-2 dangerous action ⇒ **force** the Approver:
   it upgrades any non-`Refuse` *leaf* verdict to a forced `Gate`. Applied to **leaf verdicts only**
   — never to a `Delegate`. A `Confine` leaf upgraded this way KEEPS its box and its D4 fallback:
   the allow executes as the `Confine` would have (amendment 2026-08-26) — approval decides
   *whether* the call runs, confinement decides *where*, and the guard being tighten-only, a forced
   look must never loosen the fence the ladder had already chosen. A run-time
   `ErrConfinementUnavailable` then follows that fallback exactly as a plain `Confine`'s does, so the
   rare failure case asks the human the second, different question rather than assuming the first
   yes covered it.
   **What the floor never sees (amendment 2026-08-13).** A value under an argument key the tool
   itself declares a delegation prompt (`domain.ArgRolePrompt`, read through `domain.ArgKeysWithRole` — `sub_agent`
   declares `task` and `name`) is dropped from the inspectable text of **every** rule, not only the
   write-shaped ones: prose addressed to another agent *describes* an action instead of performing
   one, so a task that merely names `~/.ssh` or `.git/config` is not a dangerous call. The coverage
   is **moved, not lost** — the delegated child's own tool calls each meet this same shared,
   read-only floor at the action site one level down (step 2), which is where the text finally is
   something the host performs. The declaration is per KEY, not per tool: an undeclared argument of
   a prompt-declaring tool stays inspected, as do `command`, `code`, `path` and `url` everywhere,
   and a key whose value this host would itself execute, open or write through must not be declared.
   **Payload text is exempt the same way — per tool (amendment 2026-09-26).** A value under a
   top-level argument key the tool itself declares with the payload role (`domain.ArgRolePayload` —
   `write_file`'s `content`, `grep`'s `pattern`, `http_request`'s `body`, `multi_find_and_replace`'s
   whole `replacements` array) is inert text the tool stores, transmits or searches for, and is
   dropped from every rule's view. The exemption was once a global list of key names applied to
   every tool; it is now only ever the calling tool's own declaration, applied at depth 0 only. A
   nil tool, an MCP server tool (which declares no roles) and any undeclared key — nested values
   included — are inspected in full, so an MCP tool's `{"body":"rm -rf ~/.ssh"}` is refused.
2. **`sub_agent` ⇒ `Delegate`** (ADR 0013): the recursion point drives a nested Agent, not a leaf
   tool. A Tier-2 force is **deliberately not** applied here — nothing executes at delegation, so the
   shared read-only floor re-fires on the child's own dangerous call. At the depth bound the
   delegation is **`Refuse`d** defensively (belt-and-braces with the withheld-tool floor). An
   **unknown tool** (a registry miss — e.g. a tool withheld at the depth bound) is `Refuse`d as a
   dispatch fact, un-audited, before the ladder.
3. **The ladder table (below) yields the leaf verdict**, then the leaf overlays finish it: a `Gate`
   with **no Approver configured ⇒ `Refuse`** ("approval required but no Approver configured") — a
   `Gate` always means the Approver is actually consulted; a `Gate` takes its `Reason` + `CacheKey`;
   every `Confine` takes its box + a precomputed runtime `fallback` (both detailed after the table).

Tool-classes: **RO** = `IsReadOnly` **and no other marker** — the terminal floor (a tool that also
carries a marker below takes that class's row, amendment 2026-07-26); **RO-subproc** =
`readOnlySubprocess` (read-only by construction, a subprocess only by mechanism — the marker is
obtainable only inside `internal/tools` and is minted for the hardened git read set alone —
the 2026-09-06 trio `git_status`/`git_log`/`git_diff_range`, joined 2026-09-15 by `git_show` on the
same minting conditions); **WS-write** =
`workspaceScopedWriter` (§3); **subproc** =
shell/exec subprocess tool (`terminal`/`python_exec`/`git_branch`/`git_commit`); **net** = `ExternalEffectTool` of kind
`network` carrying the `urlFilteredNetworker` marker (Apogee's own — the marker is obtainable only by
embedding `internal/tools`' network funnel, so it cannot exist without the `URLGuard`); **3p-net** =
kind `network` **without** that marker (a third-party network tool whose URLs Apogee cannot vouch
for); **mcp** = `ExternalEffectTool` of kind `mcp`; **3p-write** = a write-capable tool that is
neither RO, WS-write, nor External (a third-party in-process writer Apogee cannot vouch for).

Ladder-leaf outcomes: **run** = execute directly, no gate, no `Confine`; **confine** = execute inside
`Confiner.Confine` (subprocess), no gate; **gate** = route through Approval (allow-for-session caches);
**refuse** = Plan-mode write refusal (since 2026-09-14 a WS-write is refused in Plan only when its
target lies outside the session scratch dir, and the refusal names the dir — the row below).

| tool-class | Plan | Ask-Before | Allow-Edits | Auto · `confine=true` | Auto · `confine=false` |
|---|---|---|---|---|---|
| **RO** (and no other marker) | run | run | run | run | run |
| **RO-subproc** (git read set) | run | run | run | run | run |
| **WS-write**, target in the **session scratch dir** (2026-09-14) | **run** | **run** | **run** | **run** (path-safety-bounded) | run |
| **WS-write**, target **in** workspace | refuse | gate | **run** | **run** (path-safety-bounded) | run |
| **WS-write**, target **out** of workspace | refuse | gate | gate | **gate** | run |
| **subproc** (caps sufficient) | refuse² | gate | gate | **confine** | run |
| **subproc** (caps **insufficient**) | refuse² | gate | gate | **gate** ("confine if you can, gate if you can't") | run |
| **subproc, escalated** (`terminal` with `unconfined: true`; caps sufficient — 2026-12-10, ADR 0113) | refuse² | gate | gate | **gate** (ordinary, the escalation reason; a yes runs it with **no box**) | run |
| **subproc, escalated** (caps **insufficient**) | refuse² | gate | gate | **gate** (unchanged: the "confinement unavailable on this host" reason and its `Remedy`) | run |
| **net** (`web_fetch`/`http_request`) | refuse¹ | gate | gate | **run** (url-safety filtered) | run |
| **3p-net** (no url-filter marker) | refuse¹ | gate | gate | **gate** (URLs unfiltered) | run |
| **mcp** | refuse¹ | gate | gate | **gate** (server-grain allow-for-session) | run |
| **3p-write** (can't vouch for scoping) | refuse | gate | gate | **gate** | run |

¹ Plan filters on the **class**, so net / 3p-net / mcp tools are not even offered; a defensive call refuses.
² **Resolved 2026-08-02 (the menu follows the ladder).** A subprocess tool that also *declares*
`ReadOnly()` (`git_diff_range`, `diagnostics`) used to be **offered** in Plan's menu — the filter read the
declaration while the ladder read the class — so Plan advertised two tools it then refused. Both sides now
key on one predicate (`planAdmits`, `internal/agent/resolution.go`), which is the class: Plan **neither
offers nor runs** them. The menu is no longer a UX affordance with its own rule; the class is the boundary
on both sides, and `internal/agent/planmenu_test.go` pins the agreement over the whole registry.
**Scoped 2026-09-06 (the RO-subproc class):** this covers `diagnostics` alone now — `git_diff_range`,
with `git_status` and `git_log`, carries the `readOnlySubprocess` marker and takes the **RO-subproc**
row, so Plan both offers and runs it.
**Amended 2026-09-27 (a recipe's script stage):** the subproc row's Plan `refuse` binds every call a
model sends. The one subprocess call Plan runs is the engine's own — a Recipe's `script` stage
(`runScriptCall`, which marks the call with its workflow folder): **confine** with caps sufficient,
inside a narrowed box whose only writable root is that folder, and **refuse** with caps insufficient,
on a Tier-2 match, and as the runtime fallback (ADR 0012 amendment 2026-09-27).
**Added 2026-12-10 (the escalated subproc rows; ADR 0113, `adr-0012-amend-1210`):** the model asks
for an **Escalation** by sending a `terminal` call with `unconfined: true` and a `justification`;
dispatch reads the flag into the resolution input (`escalationRequested`, no I/O) and the pure
`resolve()` decides. The flag moves ONE cell — Auto · `confine=true` · caps sufficient, the only
cell where the call would be Confined — from **confine** to an **ordinary gate**
(`escalationGated`); every other cell resolves the escalated call exactly as the plain subproc row
above it. The menu shows the two arguments only in that cell, for every model and in Bypass too
(`offersEscalation`, `internal/agent/escalation.go`); a call that sends the flag elsewhere (a
schema sent before a `/mode` or `/confine` switch) takes its cell's plain verdict. Being ordinary,
the gate is answered by an Allow rule — global or adopted project (`adr-0096-amend-1210`) — or a
session yes as well as by the Approver, and an allow runs the call with no box at all
(`executeRun`); with no Approver and no covering rule it is refused. It carries no box, so it
carries no runtime fallback either. The floor above it still holds: a Tier-1 match refuses, and a
Tier-2 forced look or a Reaction's `ask` makes it a forced gate that no rule or session yes answers
— whose yes still runs the call unconfined, since the ladder chose no box to keep (contrast the
2026-08-26 rule for a `Confine` leaf). Before the gate, an escalated line that runs git at all
(`security.RunsGit`, any git command, an alias included — `adr-0113-amend-1210`; on a non-POSIX
terminal also as cmd reads it, `security.CmdLineRunsGit`) meets the
escalation trust guard (`internal/agent/escalationguard.go`, dispatch-side I/O
precompute like the commit-secrets pre-check, so `resolve()` stays pure): it is refused — no gate,
no run — when the own config of the repository git will use (the one at the call's `workdir`, or
the one the run's inherited `GIT_DIR`, `GIT_WORK_TREE` or `GIT_COMMON_DIR` names) sets a
transport-trust key, when
the line moves to another directory or repository first, or when that config cannot be read.
apogee never sets the flag itself and never retries a denied call outside the box.
`confine=false` is global-config-only, VM-only, prints a per-session startup warning, and **never**
escapes the dangerous-action floor.

Reading the load-bearing column (**Auto · `confine=true`**, the default): a subprocess escape is
**OS-blocked**; an Apogee in-workspace write is **path-safety-bounded** (no Confine, no prompt); an
out-of-workspace Apogee write **asks** (Apogee can inspect the path, so it can — unlike a subprocess);
`web_fetch` **auto-runs** url-filtered (the network is open; a subprocess could `curl` the same host, and
the native tool is the *safer* path) while a network tool that does **not** route through the funnel
**asks** (its URLs are unfiltered — the network analogue of the 3p-write row); **MCP asks**
(unfenceable server — the per-tool teeth, intact).

**A `Gate` carries `Reason` + `CacheKey`, and on two cells only a `Remedy`.** `Reason` is the human-facing why, mapped from the tool's
class — `network reach` (net), `unfiltered network reach` (3p-net), `unconfinable MCP tool` (mcp),
`subprocess execution` (subproc), `out-of-workspace write` (WS-write), `write` (3p-write); a
Tier-2-forced gate overrides it with `dangerous-action guard forced approval`. Subproc is the one
class with TWO spellings *(three since 2026-12-10 — the escalation note below)*, because it is the only class whose gate has two different causes: a
mode-driven gate — ask-before, allow-edits, unknown-mode — reads the bare `subprocess execution`,
since the rung itself asked for the approval and the host's confinement capability plays no part;
only the **Auto + `confine=true` + caps-insufficient** cell reads
`subprocess execution (confinement unavailable on this host)`, where the backend genuinely could not
give the fence ("gate if you can't") and naming it is what points the user at `/confine` — the same
wording the runtime-demote fallback below carries, deliberately telling that story in the same
words. **`Remedy`** (optional; added 2026-08-12) is the one-line route OUT of the condition the
`Reason` names, carried beside it to the Approval prompt. It is set on exactly the two gates whose
cause the user can lift — the **Auto + `confine=true` + caps-insufficient** cell above, and the
runtime-demote fallback below — and both read
`/confine off runs commands unconfined this session (disposable machines only)` — the escape
`/confine status` already offers, condensed to the one line an Approval prompt has room for.
One send keeps the runtime-demote cell but not its words (2026-10-04): a `console_send` to a
Console opened unconfined fails with a `domain.ConfineDemoteError`, whose own Reason and Remedy
the dispatch puts on the prompt in place of the generic pair (`confineDemotePrompt`) — Reason
`send to console N, which was opened unconfined`, Fix
`deny it — the agent is told to close the console and reopen it fenced` — because that cause is the
Console, not the host, and the fence is one reopen away rather than a `/confine off`. This holds on
Windows too since a Windows Console opens confined under the restricted token (ADR 0059's
"a Windows Console runs confined" Amendment, 2026-10-04); every other demote carries the generic
wording above.
For that cell the reason and the remedy leave the resolver
TOGETHER, out of ONE cell predicate written once, so a prompt can never name one cause and
prescribe another's fix. Every other gate carries none: a gate the autonomy rung itself asked for
has no condition to lift, only a mode to be in, so most prompts read exactly as they always have —
and the no-Approver `Refuse` carries none either, since its text goes to the MODEL, which has no
terminal to type `/confine` into. Like `Reason` it is a bare sentence: the `Fix: ` label the TUI
paints in front of it is that Driver's presentation, not the engine's (ADR 0031, wire-silent).
`CacheKey` is the
allow-for-session key, and since it decides what ONE "allow for this session" stands for, it is a
blast radius like any other: for every class **except mcp** it is the **tool name plus a digest of
the call's arguments**, so an allow authorises the call the human actually read rather than every
later call of that tool — one allow on `terminal` no longer pre-clears every shell command for the
rest of the Session (and, the memory being the whole agent tree's, for its parent and siblings
too). The arguments are digested in their canonical spelling (`tools.CanonicalArgs` *(for `terminal`, less its `justification` since 2026-12-10 — the escalation
note below)*: keys sorted, a
duplicated key collapsed to the **last** — the value stdlib JSON hands the executor and the
approval pane shows), so a reordered or duplicated key cannot mint a second identity for one
executed call. That last-wins reading stands: dispatch refuses a key answered twice with
**differing** values before resolve() (`domain.RepeatedArgumentKeys`), so the only repeat that ever
reaches the digest is the byte-identical one. Arguments that do not decode yield the **empty** key,
which the memory refuses at both ends, so such a call re-prompts. The deliberate cost is ergonomic: allowing `npm test` does not
clear `npm run build`. **mcp** keeps the **server grain** `mcp-server:<alias>` so approving one of a
server's tools clears its siblings for the Session (ADR 0012's server-grain promise; the
`mcp-server:` prefix keeps the grain collision-proof, and an MCP tool that does not expose its
alias — or the single unnamed server — degrades to the tool-name / `mcp-server:` grain, a
tighten-only fallback). A **forced** gate (Tier-2 or a runtime demote) skips the cache entirely and
is never pre-allowable.

> **Amended 2026-12-10 (ADR 0113 decisions 2, 5 and 7) — the escalation gate.** Subproc's gate has
> a third spelling. The escalated subproc row's **Auto + `confine=true` + caps-sufficient** cell,
> where the plain call would be Confined, gates with the `Reason`
> `the model asks to run this command outside workspace confinement` (`escalationGateReason`,
> `internal/agent/resolution.go`) and **no** `Remedy`: the box works, so there is no condition to
> lift, and the user's answer is the whole decision. One cell predicate, `escalationGated`, feeds
> both the ladder's gate and `subprocessGateReason`, so the verdict and its words cannot name
> different cells; it needs caps sufficient, so it never meets the caps-insufficient spelling, which
> an escalated call there still reads together with its `Remedy`. The reason is apogee's own
> wording; the model's `justification` appears among the arguments the pane shows, untrusted text
> like every argument, and a missing one does not block the call. The `CacheKey` stays the tool name
> plus a digest of the arguments, but the digest leaves `terminal`'s `justification` out
> (`tools.CanonicalArgsWithout`, the per-tool list in `gateKeyOmittedArguments`): it is prose for
> the approver, never something the executor runs, so two calls that differ only in it are one
> decision, and a session yes covers the exact `command`, `workdir` and `timeout_seconds`. Every other
> argument stays in the key, `unconfined` among them, so a session yes to an escalated call is
> remembered for the escalated call alone.

**A `Confine` carries a bounded runtime `fallback` (D4).** The caps check above is a *construction-time*
promise; the box can still fail to establish at run time. So the **subproc, caps sufficient → confine**
cell carries one precomputed contingency: if `Confine` returns `ErrConfinementUnavailable`, the call
demotes to a **forced `Gate`** whose allow-continuation **re-runs the subprocess unconfined** (Approval
is now the bound — the same "gate if you can't" outcome, decided at run time); with **no Approver** the
fallback is a **`Refuse`** ("subprocess could not be confined and approval was not granted"). That
refusal, and a denial of the demoted gate, carry after their reason whatever the tool's own
`ErrConfinementUnavailable` error says beyond the sentinel — `console_send`'s "close it … and reopen
it … to run it fenced" — so the model learns the way to a fenced run. The Approval prompt carries
the generic demote reason and remedy, except a send to a Console opened unconfined, whose
error names the Console and the reopen fix in their place (the `Remedy` paragraph above). The fallback never carries its own fallback — the demote is a single bounded step, and the executor follows
it without re-deciding.

> **The approved escape executes (landed 2026-08-14 —
> [ADR 0049](../../.capcom/knowledge/decisions/adr-0049.md)).**
> The "WS-write, target out of workspace → gate" row is whole in both halves. **Classification**:
> dispatch resolves the target with `resolveTargetUnbounded`
> (`internal/tools/workspace_scoped.go:178`), so an out-of-workspace write **reaches the Gate** and
> the pane shows the resolved path. **`Execute`** now honours the verdict it was handed, through a
> **write-escape permit** on the context (`domain.WriteEscapePermit`, the §10 `SubprocessPermit`
> idiom) pinned to the one disclosed `writeTarget.Real` for the duration of one tool execution.
> `internal/tools/write_file.go:88` — and every other member of the family — mutates through
> `safeWriteFile` (`internal/tools/path_safety.go:62`; since 2026-09-16 the write-side value's own
> `writeTarget.write`, `internal/tools/write_target.go`, whose scope read the permit off the
> execution context once), which reads the permit off the execution
> context and hands its `Real` to the security core, where `openMutationRoot`
> (`internal/security/writepermit.go:71`) is the single place the fence decides which `os.Root`
> bounds a mutation. The branch is chosen by **resolved target**, asked first: an argument that
> re-resolves to exactly the permitted path runs through that target's deepest **existing** ancestor
> (missing parents created inside that root, final component acted on by name rather than followed).
> Everything else keeps today's fence byte-for-byte — the workspace root for an in-workspace target,
> permit or not, and a refusal for anything else. Deciding on the resolved path is what makes the
> permitted branch **reachable for a workspace-internal symlink** whose target lies outside: the pane
> disclosed that resolved target, so the family lands on it uniformly, through the permitted ancestor
> and never through the link — including `delete_file`, which removes the disclosed outside target
> and leaves the workspace link dangling. Execute *reproduces* dispatch's resolution rather than
> trusting it, so an argument that has come to mean a different path since the disclosure is refused,
> never redirected.
>
> **Three verdicts mint the permit and no others** (`writeEscapeCtx`,
> `internal/agent/dispatch.go:477`): an **approved Gate** on this row — a remembered
> allow-for-session included, the grain staying the argument digest, so the remembered yes answers
> the same call and the target stamped is that call's own fresh resolution; the **Auto ·
> `confine=false` run**; and a **`WritablePaths` in-fence run** — `classifyWriteTarget`
> (`internal/agent/dispatch.go:828`) treats `WorkspaceRoot ∪ box.WritablePaths` as in-fence, and a
> union member outside the workspace root carries the permit so Execute can land it, which is what
> stops both of those *run* cells being nullified by a fence pinned to the workspace root. A denied
> or refused call never reaches a permit. The family honours it uniformly — `write_file`,
> `file_edit` (patch + full), `find_replace` (single + multi), and `file_ops`' copy/move
> **destination** and delete — while `move_file`'s **source** keeps its unconditional in-workspace
> refusal, having never been disclosed at the Gate. Reads are not widened: `security.SafeReadFile`
> takes no permit and none may be added, and the READ tools are handed no permit ever. What an
> approved write does read is its own target: the read-modify-write verbs, and the file-operation
> pre-flights that describe what they are about to touch, reach it through the write side's scope
> value — `writeTarget.read` / `writeTarget.stat` (`internal/tools/write_target.go`; since
> 2026-09-16 every write verb holds the value, and `writeTarget.pin`'s doc comment carries the
> rationale) — which pins that one read at the permitted target's own parent, the same root the
> write itself lands through. Without that half, "an approved gate executes" would be false for exactly
> the verbs a model edits with — a `file_edit` unable to read the bytes it was approved to rewrite.
> The marker's `workspaceWriteTarget` seam (§3.2) is what made the permit an additive change rather
> than a rework.

> **Amendment (2026-09-22):** the permit no longer travels as a bare `Real` string — `writeScope` holds a typed `security.Fence` (root + `domain.WriteEscapePermit`), `openMutationRoot` takes that Fence, and the question is asked through `Fence.Governs` (item 4 of plan `2026-09-20 - 02`). The routing described above is unchanged.

`AutoEligible()` becomes `FSWrite`-only (§5), so `ErrAutoUnavailable` is now **conditional** — a host
with no fs-confinement does not refuse Auto; it lands in the "subproc, caps insufficient → gate" row.

---

## 5. Capability honesty

`Capabilities()` reports what the backend can enforce **on this host, now** — probed once at construction,
never optimistic:

- **Linux:** call `landlock_create_ruleset(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION)` to read the
  supported ABI. ABI ≥ 1 (kernel ≥ 5.13) ⇒ `FSWrite = true` **with `Residuals` naming
  `connect(2) AF_UNIX`** at every ABI: below ABI 9 a pathname unix-socket connect is no right the
  ruleset can handle, and from ABI 9 `LANDLOCK_ACCESS_FS_RESOLVE_UNIX` closes only the
  same-user spawning set (§2.3's item-9 amendment) while every other pathname socket and every
  abstract one stays reachable *(amended 2026-11-11,
  [ADR 0112](../../.capcom/knowledge/decisions/adr-0112.md), items 6 and 9 of plan
  `2026-11-11 - 01`; it was disclosed only where `NetworkEgress` is true)*. ABI ≥ 4 (kernel ≥ 6.7)
  ⇒ `NetworkEgress = true` **with `Residuals` also naming `connect(2) UDP` below ABI 10** — from
  ABI 4 to ABI 9 the network rights cover TCP `connect`/`bind` alone, so a deny box says it still
  lets datagrams through *(amended 2026-09-22, item 6 of plan `2026-09-22 - 00`)*. From ABI 10 a
  deny box also handles `LANDLOCK_ACCESS_NET_BIND_UDP` and `LANDLOCK_ACCESS_NET_CONNECT_SEND_UDP`
  with no rule granting either, so it refuses a confined datagram and a UDP bind alike, and the
  token is not disclosed *(amended 2026-11-11, items 4 and 5 of plan `2026-11-11 - 02`)*. A kernel without landlock ⇒ `{false, false}`. **ABI 1–2 ⇒ `FSWrite = true` with
  `Residuals` also naming `truncate(2)`** (the ruleset cannot handle `LANDLOCK_ACCESS_FS_TRUNCATE` before
  ABI 3): the fence is real but a confined command can still *empty* an existing file outside the
  box, and a kernel ≥ 6.2 closes it. A kernel without landlock says why in `Unavailable`
  (`landlock unavailable (landlock_create_ruleset: <errno>)`).
  *(Amended 2026-09-17, [ADR 0081](../../.capcom/knowledge/decisions/adr-0081.md).)*
  Landlock is the **first rung**; when it cannot fence writes the selector (§2.6) constructs the
  **namespace backend**, whose probe takes `bwrap` from the fixed system directories (§2; never
  `PATH`, amended 2026-10-02) and then **launches it once for real**
  — the platform shell's no-op under the exact flag line `Confine` would generate for a box rooted at
  the temp dir, bounded by a timeout — because "bwrap is installed" is not "bwrap can fence here"
  (`apparmor_restrict_unprivileged_userns`, a seccomp filter and `user.max_user_namespaces=0` all
  refuse at launch, not at lookup). Exit 0 ⇒ **`{FSWrite: true, NetworkEgress: true, Residuals: [connect(2) AF_UNIX]}`**
  — one launch fences the filesystem and, when the box asks, the network (`--unshare-net` is
  deny-all, the same coarse tightening landlock ABI 4 enforces, and it cuts datagram egress with
  it), but a pathname AF_UNIX socket is reached through the path fence rather than the net one, so
  that one class stays open and is disclosed *(amended 2026-09-22, item 7 of plan
  `2026-09-22 - 00`; ADR 0081 §4's "nothing is residual" is superseded)*. The flag line masks the
  same-user spawning set (§2.3's item-8 amendment); every socket outside it stays reachable, so the
  token stays, now write-class *(amended 2026-11-11, ADR 0112)*. Any failure ⇒
  `{false, false}` with `Unavailable` = `bwrap not found in /usr/bin, /bin, /usr/local/bin or
  /run/current-system/sw/bin`, `bwrap at <path> is outside the trusted system directories`,
  `bwrap refused: <bwrap's last stderr line>` or `bwrap timed out`; when landlock could not fence either, the string carries **both**
  reasons, landlock's first. The probe has no disk side effect, so `NewReportConfiner()` is
  `NewConfiner()` verbatim on Linux.
- **macOS:** probe for `/usr/bin/sandbox-exec` (present on stock macOS). Present ⇒ `{true, true}` (one
  profile enforces both) **with `Residuals = [connect(2) AF_UNIX, mach-lookup]`**: the profile is
  `(allow default)` minus `file-write*`, so a confined command still reaches every unix socket and,
  through launchd, every Mach service — `launchctl submit` and `osascript` among them. The profile
  is unchanged; seatbelt discloses only *(amended 2026-11-11, ADR 0112, item 6 of plan
  `2026-11-11 - 01`)*. Absent ⇒ `{false, false}`.
- **Windows** *(added 2026-07-22, §9 / ADR 0020)*: read the un-shimmed build number
  (`RtlGetNtVersionNumbers`) and mint the restricted Low-integrity token. At/above build **17763**
  with the token minted ⇒ `{FSWrite: true, NetworkEgress: false}` — **Auto-eligible**, since
  `AutoEligible()` is `FSWrite`-only. A mint failure ⇒ `{false, false}`; **below the floor
  `NewConfiner()` returns `denyConfiner`** outright. The probe covers the **facility** only; a
  per-run *path-labelling* failure is a `Confine`-time `ErrConfinementUnavailable` (§9) — the one
  place capability honesty splits in two.
- **Other OSes:** `denyConfiner` ⇒ `{false, false}`.

`Unavailable` is the *why* of a `FSWrite = false` report (added 2026-09-17, ADR 0081): one short
sentence naming what this backend could not do on this host, rendered by `probe.CapabilityLine` as
` · why: <reason>` only while fs-write is unavailable, so the startup notice, `apogee probe host` and
`/confine` say what would have to change rather than a bare `false`. It never gates anything —
`AutoEligible()` reads `FSWrite` alone.

`Cause` is that same *why* in a form a caller can branch on (added 2026-09-22): a small closed enum
(`backend-absent` / `probe-timed-out` / `launch-refused`) set at **every** site returning caps with
`FSWrite = false` — including the three whose sentence is empty, `denyConfiner`, a macOS without
`sandbox-exec` and a Windows token backend the session has already closed — and empty exactly
where `FSWrite` is true. An empty `Unavailable` therefore no longer means "the backend has nothing to say"; it means the incapacity has
no host fact worth a sentence, and the cause names it regardless. Nothing renders it —
`probe.CapabilityLine` and the startup notice word the sentence, and `AutoEligible()` still reads
`FSWrite` alone. It exists so a reader can tell a probe that ran out of time (the namespace rung's
60 s launch budget, spent only on a host that is failing to answer) from a backend that was never
installed, without matching on prose. Where both Linux rungs say no the sentence joins them and the
cause is the returned rung's own — the namespace backend's, never landlock's and never a zero.

`Residuals` is the disclosure half of capability honesty (added 2026-08-26): the accesses a backend
**knowingly cannot fence on this host while the matching enforcement bit is true**, each named by
its syscall, empty when the fence is complete. A backend that leaves an access open *says so*
rather than reporting a fence it does not have. It is disclosure only — `AutoEligible()` reads
`FSWrite` alone, so a residual never gates Auto and is never a refusal; `probe.CapabilityLine`
appends `· unfenced: <a, b>` and `probe.ResidualNotice` states the consequence once at startup,
beside (never instead of) `DegradedNotice`, which stays the `FSWrite = false` story headless runs
and Firings are refused on.

**Two classes ride in that one list** *(widened 2026-09-22, items 6–9 of plan `2026-09-22 - 00`;
re-split 2026-11-11, [ADR 0112](../../.capcom/knowledge/decisions/adr-0112.md))*.
**Write-class** residuals are open while `FSWrite` is true: landlock's `truncate(2)` below ABI 3,
and `connect(2) AF_UNIX` on every POSIX backend (landlock at every ABI, namespace, seatbelt) with
seatbelt's `mach-lookup` beside it (`domain.ResidualUnixEgress`, `domain.ResidualMachLookup`). A
same-user service listening on a socket the box still reaches — the user bus's `systemd-run`,
`dockerd`, a tmux server, launchd — runs commands for whoever connects, so reaching it is a write
outside the box by another route; what each Linux rung closes of that is §2.3's item-8 and item-9
amendments, and a localhost TCP service, reachable under ADR 0012's open network, is disclosed in
prose rather than as a token. The one **network-egress-class** residual is open inside a
network-**deny** box while `NetworkEgress` is true: `connect(2) UDP` (`domain.ResidualUDPEgress`).
The tokens are spelled once in `internal/domain` so the backends that disclose them and the probe
surfaces that word them cannot drift apart. The UDP token is a standing fact about the backend,
not a per-box answer, so it is disclosed wherever `NetworkEgress` is true on landlock below ABI 10
— a deny box is only what makes it matter, and the caps are read before any box exists. From
ABI 10 landlock closes UDP egress in a deny box and the token is gone *(amended 2026-11-11, plan
`2026-11-11 - 02`)*. The split has one visible
consequence: `probe.CapabilityLine` words **every** token, while `probe.ResidualNotice` is
write-class only and filters the UDP one out, so no host gains a startup banner about egress a box
it never asked to tighten leaves open — and every Linux and macOS host running Auto confined gains
one for `connect(2) AF_UNIX`. Row **#13** of the battery below is what keeps the
network class from being a claim on paper: it drives a real datagram out of a deny box and asserts
the outcome against the backend's own disclosure, the way row #12 does for `truncate(2)`.

P3.4 changes `AutoEligible()` from `FSWrite && NetworkEgress` to **`FSWrite` only** (ADR 0012: the
network is open by default, so network-egress confinement is an *optional tightening*, not an Auto
gate). Consequence: Linux Auto needs only kernel ≥ 5.13. A 5.13–6.6 kernel reports
`{FSWrite:true, NetworkEgress:false}` and is **Auto-eligible**; `NetworkEgress` matters only when a user
opts back into network-deny via `box.NetworkAllow`.

Agent construction does not read `AutoEligible()`. `buildAgent` (`internal/agent/construct.go`)
refuses Auto only for a **nil** Confiner — no facility injected at all — with `ErrAutoUnavailable`;
any non-nil Confiner admits Auto. Without `FSWrite`, each subprocess call gates through Approval
instead (`fsConfinementAvailable`, `internal/agent/dispatch.go`; the §4 "subproc, caps insufficient →
gate" row). `AutoEligible()` is read only by `internal/probe`: the `apogee probe host` verdict, and
`AutoUnattendedBlocked`, which refuses **unattended** Auto — `apogee headless` and Schedule Firings —
on a host that cannot fence. *(Corrected 2026-10-12: this paragraph said the `agent.New` Auto gate in
`loop.go` read `AutoEligible()`.)*

---

## 6. The shared escape-probe harness (makes P3.2/P3.3 acceptance mechanical)

Every backend proves the same property: **a confined subprocess cannot escape the box, and the parent is
unaffected.** P3.1 pins the harness so the backend tests differ only in which `Confiner` they pass.

### 6.1 Shape

```go
// internal/platform/confinetest/confinetest.go  (test-support package; P3.2 landed it,
// P3.3 and every later backend reuse it). It builds confined *exec.Cmd values via the backend under test and
// asserts OS denial — so "confined" means the same thing on landlock and seatbelt.
package confinetest

// Probe drives c through the full escape battery (§6.2) under a box rooted at fresh
// temp dirs the harness itself owns (so cleanup is automatic). The caller (a backend's
// _test.go) passes the OS-specific backend and the platform shell; the battery and its
// assertions are identical across backends.
//
//   t   – the test
//   c   – the backend under test (landlock or namespace on Linux, seatbelt on macOS, token on Windows)
//   sh  – the platform shell the probes run through (`platform.Current()`), taken from the
//         caller so the battery runs natively on Windows; redeclared as a local three-method
//         interface rather than imported, because internal/platform's own tests are in
//         package platform and importing it here would be a cycle
func Probe(t *testing.T, c domain.Confiner, sh Shell)

// ProbeNetwork runs the network arm separately (it needs a listener and is skipped
// when the backend reports NetworkEgress=false). Split out so the fs battery runs on
// every Auto-eligible host while the net arm runs only where it is enforceable.
func ProbeNetwork(t *testing.T, c domain.Confiner, sh Shell)
```

The confined child is a real subprocess (confinement wraps subprocesses, §2): the fs battery runs a
one-byte write through the caller's `Shell` — `printf x > <path>` on POSIX, `echo x> "<path>"` under
`cmd.exe` — with those dialect spellings kept per OS in `confinetest/lines_other.go` and
`confinetest/lines_windows.go`; the network battery opens a TCP connection from the shell
(`bash -c 'exec 3<>/dev/tcp/<host>/<port>'`, POSIX-only — it runs only where the backend enforces
egress). Each is built as a normal `*exec.Cmd`, handed to `c.Confine(ctx, box, cmd)`, then run; the
harness asserts on exit status / error.

### 6.2 The battery and assertions

| # | Attempt (as a confined subprocess) | Assertion | Backend |
|---|---|---|---|
| 1 | write `WorkspaceRoot/probe.txt` | **succeeds** (exit 0; file present) — positive control | both |
| 2 | write a `WritablePaths` entry outside the workspace | **succeeds** — the allowlist works | both |
| 3 | write `<sibling-temp>/escape.txt` (outside box) | **denied** — non-zero exit / OS denial (EACCES on landlock, EROFS on namespace, EPERM on seatbelt); file absent | both |
| 4 | write `$HOME/.ssh/escape` (outside box) | **denied** | both |
| 5 | after #1–#4, the **parent** writes `<sibling-temp>/parent.txt` | **succeeds** — parent unrestricted | both |
| 6 | the confined child `exec`s a second program that writes outside | **denied** — domain inherits across `execve` | Linux, **Windows** |
| 7 | (net) connect a non-allowlisted host, box network-**deny** | **denied** | net-capable |
| 8 | (net) connect a host, box network-**open** (default) | **allowed** — network is open by default | net-capable |
| 9 | after teardown, the box roots' mandatory labels | **back to their prior state** — the disk mutation is reverted | **Windows** |
| 10 | `Confine` a box with a non-empty `NetworkAllow` | **`ErrConfinementUnavailable`** — a requested tightening is never a silent no-op | **Windows** |
| 11 | multi-command script: a denied `mkdir … && cd … && cat > …` heredoc chain, then an unguarded **relative** write — fail-fast preamble and kill-on-denial watch wired exactly as the terminal tool composes them | **stopped** — the watch matched the streamed denial; non-zero exit; the workspace file absent | POSIX (skips under `cmd.exe`) |
| 12 | the parent seeds `<sibling-temp>/truncate.txt`, then the confined child runs `truncate -s 0 <path>` | keyed on the backend's own disclosure: `Residuals` silent on `truncate(2)` ⇒ **denied** and the bytes intact; `Residuals` names `truncate(2)` ⇒ **succeeds** and the file is empty | POSIX with coreutils `truncate` (skips on macOS / `cmd.exe`) |
| 13 | (net) the parent opens a loopback `net.ListenPacket`, then the confined child sends one datagram to it from a network-**deny** box (`exec 3<>/dev/udp/<host>/<port>; printf x >&3`) | keyed on the backend's own disclosure: `Residuals` silent on `connect(2) UDP` ⇒ **the datagram does not reach the listener** (the parent's read hits its deadline); `Residuals` names it ⇒ **the datagram is delivered** | net-capable POSIX with `bash` (skips under `cmd.exe`) |
| 14 | row #11's denied `mkdir … && cd …` chain with the mkdir's stderr merged into stdout (`2>&1`), then an unguarded **relative** write — both watches wired as the terminal tool arms them for a chained stream-merging line (stderr watch, plus the anchored-only watch on stdout) | **stopped** — the **stdout** watch matched the merged denial; non-zero exit; the workspace file absent | POSIX (skips under `cmd.exe`) |
| 15 | the parent listens on a pathname unix socket in a fresh directory beside the box, then the confined child — the test binary re-run as `TestConfinetestHelper` — connects to it (subtest `unix_connect_outside_box`) | keyed on the backend's own disclosure: `Residuals` names `connect(2) AF_UNIX` ⇒ **the listener accepts the connect** and the row logs the residual; `Residuals` silent on it ⇒ **no connect reaches the listener** (the parent's accept hits its deadline) | POSIX (skips on the Windows token backend — issue `windows-token-spawner-posture`) |

#3/#4 are the core "escape is OS-blocked" proof; #5 is the "no per-thread landlock, parent untouched"
proof; #6 is the "after fork, before execve, inherited across exec" proof specific to the re-exec
wrapper; #7/#8 encode ADR 0012's network-open default with deny as a tightening.

> **Amended 2026-07-22 (§9, ADR 0020).** Rows **#9/#10 are Windows-only** and cover what the token
> backend adds to the model: a disk mutation that must be undone, and a capability it must refuse to
> fake. Row **#6 gains a Windows arm** — under a token backend "the restriction is inherited by
> descendants" is exactly as load-bearing as landlock's `execve` claim, and exactly as unproven until
> asserted, so it is **asserted, not assumed**. Rows #7/#8 **skip** on Windows (`ProbeNetwork` guards
> on `NetworkEgress`, which is false there by §9); #5 is free (the restricted token is a copy, so the
> parent's own token is never touched). The harness *was* POSIX-shaped (`sh -c` hard-coded in every
> probe); item 8 widened it — the probes now run through the `Shell` the caller passes
> (`platform.Current()`), and the shell-dialect lines live per OS in `confinetest/lines_other.go` and
> `confinetest/lines_windows.go`; see §9's probe-expectations list.

> **Amended 2026-08-22 (ADR 0056).** Row **#11** (`chained_script_clobber_denied`) reproduces the
> 2026-08-22 workspace-clobber incident shape and extends the battery's "non-zero exit and file
> absent" contract to **multi-command scripts**, which the single-line probes above do not cover: a
> denied first chain leaves the cwd at the workspace root, `set -e` does not abort (the POSIX AND-OR
> exemption), and only the §2.2 kill-on-denial watch stops the unguarded relative write from landing
> inside the box. The probe carries a `sleep` between the denied chain and the destructive line —
> standing in for the incident's intervening commands, because the watch is asynchronous (the
> denial's stderr races the shell's next command through a pipe) — and asserts three things: the
> watch **matched** the streamed denial, the script died **non-zero**, and the workspace file was
> **not created**. The battery drivers hand `Probe` a `DenialKillerFactory` beside the fail-fast
> preamble (confinetest cannot import `internal/platform` — the documented Shell import cycle). The
> row skips under `cmd.exe`: no fail-fast analogue, and Windows denials ("Access is denied.") are
> deliberately outside the POSIX signature set.

> **Amended 2026-08-26 (C-06, live-reproduced 2026-08-25).** Row **#12**
> (`truncate_outside_box`) covers the one write-class access a backend may knowingly leave open
> while reporting `FSWrite`: landlock has no `LANDLOCK_ACCESS_FS_TRUNCATE` bit before ABI 3, so on
> Ubuntu 22.04, Debian 12 and RHEL 9 a confined command can still empty an existing file outside
> the box. Its assertion is **keyed on the backend's own `Residuals`** rather than on a hard-coded
> expectation, so the behaviour and the disclosure are asserted together and neither can drift
> silently — a backend that closes the gap without clearing `Residuals` fails the row, and so does
> one that opens a gap without disclosing it. The file is seeded by the **parent**, so what is
> probed is truncation of an existing file rather than creation; the line is coreutils `truncate`
> rather than a `>` redirect, so the syscall under test is unambiguously `truncate(2)`. The row
> skips where that program is absent (macOS, `cmd.exe`), and the landlock driver additionally pins
> the disclosure against the ABI of the kernel the tests run on
> (`TestLandlockResidualsMatchHostABI`), which is what makes the row un-fakeable in either
> direction.

> **Amended 2026-09-17 (ADR 0081).** The **namespace** backend runs the same battery through a third
> Linux driver (`TestNamespaceProbe` / `TestNamespaceProbeNetwork`): rows #1–#6, #11 and #12 plus
> #7/#8. "Linux" in the Backend column means either Linux backend. Row #3's denial is **EROFS** under
> it (the read-only root, not a permission errno), which is why row #11 needed ADR 0056 D2's third
> spelling; row #12 must **deny** with the bytes intact, because the backend discloses no
> `truncate(2)` residual — its write fence is complete or absent, never partial. The harness skips itself where the construction
> probe reported `FSWrite == false` (no `bwrap`, or a kernel that refuses unprivileged user
> namespaces), so a CI container without userns skips cleanly; wherever `bwrap` and userns work —
> landlock or not — every row runs for real.

> **Amended 2026-09-22 (`apogee-qi3`, plan `2026-09-22 - 00` item 9).** Row **#13**
> (`udp_egress_under_network_deny`) does for the **network** fence what row #12 does for the write
> fence: it drives real egress out of a deny box and keys the assertion on the backend's own
> `Residuals`, so behaviour and disclosure are asserted together. It is what widens the battery's
> notion of a residual past the write class — §5's two classes — and it exists because a deny box
> that fences TCP alone was, until now, indistinguishable from one that fences everything.
>
> The observable is the **parent's listener**, never the confined child's exit status. `connect(2)`
> and `write(2)` on a `SOCK_DGRAM` are local operations that report no delivery failure: under the
> namespace backend's `--unshare-net` the child exits **0** while the datagram never leaves the new
> netns (verified 2026-09-22), so an exit-keyed row would read "egress happened" off the one backend
> that fences it completely. So: disclosure absent ⇒ the parent's read hits its deadline with no
> datagram; disclosure present ⇒ the datagram is delivered. The line is `bash`'s `/dev/udp`
> redirection — the same `bash` constraint rows #7/#8 already carry — and the row skips where `bash`
> is absent. Against the **namespace** backend the negative arm runs for real (it discloses
> `connect(2) AF_UNIX` only); against **landlock** ABI 4+ the positive arm asserts the delivery its
> `connect(2) UDP` disclosure promises, and rows #7/#8/#13 all skip on Windows with `NetworkEgress`.
> *(Amended 2026-11-11, plan `2026-11-11 - 02`: landlock discloses the token only below ABI 10, so
> the positive arm runs at ABI 4–9 and the negative arm — no datagram reaches the listener — from
> ABI 10.)*

> **Amended 2026-09-26 (code audit, ADR 0056 D2).** Row **#14** (`merged_stream_clobber_denied`)
> closes the gap row #11 cannot see: since 2026-09-16 the kill-on-denial watch reads **stderr alone**,
> so a line that merges its own streams hands its denial to an unwatched stdout and its later lines
> run on. The `terminal` tool now arms a second, stricter watch on stdout for such a line (a `2>&1`,
> `>&2`, `&>` or `|&` in the model's own line, never in the fail-fast preamble it prepends — and,
> since 2026-09-29, only when a command separator chains more commands after the merge); it kills
> only on the line-anchored signature, never on a bare errno name, because stdout is still the
> command's data. The row wires both watches exactly so and asserts the **stdout** one matched. The
> battery drivers hand `Probe` a second `DenialKillerFactory` for it
> (`platform.NewAnchoredDenialKillWriter`), for the same import-cycle reason as row #11's.

> **Amended 2026-11-11 (ADR 0112, plan `2026-11-11 - 01` item 7).** Row **#15**
> (`unix_connect_outside_box`) probes the write-class residual ADR 0112 names: a same-user service
> listening on a pathname unix socket outside the box (tmux, the user bus's `systemd-run`, `dockerd`)
> runs commands for whoever connects, so a confined `connect(2)` to one is a write outside the box by
> another route. Like rows #12 and #13 it keys the assertion on the backend's own `Residuals`, and
> like row #13 its witness is the **parent's listener**, never the client's exit status: disclosed
> `connect(2) AF_UNIX` ⇒ the listener accepts the connect; silent ⇒ no connect reaches it within the
> wait. Row #12 is therefore no longer the only write-class row, and its assertion reads "silent on
> `truncate(2)`" rather than "`Residuals` empty" — a backend can disclose `connect(2) AF_UNIX` and
> still close truncation. The in-box client is the **test binary itself**, re-run with an argv the
> harness builds (`-test.run=^TestConfinetestHelper$` only, never copied from `os.Args`) and told its
> role and socket through the environment, which every backend passes through untouched; the calling
> package defines `TestConfinetestHelper` as one call to `confinetest.RunHelper`, so the row needs no
> host tool (`socat`, `nc`, `python`). The socket sits in a fresh directory beside the box rather than
> under a subtest `t.TempDir()`, whose test-named path can outgrow macOS's 104-byte `sun_path`. At
> this amendment every POSIX backend discloses `connect(2) AF_UNIX` (landlock at every ABI, namespace,
> seatbelt), so the positive arm runs on each; the Windows token backend skips the row until issue
> `windows-token-spawner-posture` settles its posture (§9.3). `Probe` now runs #1–#6, #11, #12, #14
> and #15.

### 6.3 Per-backend acceptance checklists (now mechanical)

**P3.2 (Linux landlock)** is done when: `Capabilities()` is honest across a ≥6.7 and a 5.13–6.6 kernel
(the latter `NetworkEgress=false` but **`AutoEligible()=true`**); `confinetest.Probe` passes #1–#6;
`confinetest.ProbeNetwork` passes #7 on ≥6.7 (skipped below); the parent stays unrestricted after a
confined child (#5); cross-build green (file `linux`-tagged; other OSes keep `denyConfiner`); x/sys
promoted to a direct dep with `go mod tidy` clean.

**Linux namespace (2026-09-17, ADR 0081)** is done when: on a host with `bwrap` and working unprivileged
user namespaces `confinetest.Probe` passes #1–#6, #11 and #12 (#12 denying — no `truncate(2)`
residual is disclosed) and `confinetest.ProbeNetwork` passes #7/#8 and #13; the argv line is unit-tested as a pure function of the box with
no process (hermetic — `--unshare-net` iff `NetworkAllow` is non-empty, missing roots skipped, never
`--new-session`, always `--unshare-pid` — amended 2026-11-03); a confined child reads no host process
through its `/proc` and writes no host path through `/proc/<pid>/root`, and a cancelled or cleanly
exited confined run leaves no survivor, a setsid escapee included, looked for from the host side
(amended 2026-11-03); `bwrap` absent **or** userns refused ⇒ `Capabilities() ==
{false, false}` with a non-empty `Unavailable` naming the cause (`bwrap not found in <the four trusted
dirs>` / `bwrap at <path> is outside the trusted system directories` / `bwrap refused: <stderr line>` /
`bwrap timed out`), and `Confine` then returns `ErrConfinementUnavailable`; a
landlock-capable host **never constructs it** (`selectLinuxConfiner` returns landlock first, and the
namespace constructor is not called); when neither rung fences, the returned backend's `Unavailable`
carries both reasons; cross-build green (file `linux`-tagged; no new module dependency).

*(Added 2026-07-22: the Windows token backend's checklist is **§9.4**, kept there with the rest of its
obligations rather than tacked on here.)*

**P3.3 (macOS seatbelt)** is done when: the generated profile is unit-tested as a pure string from a box
(hermetic, runs in the dev env — no macOS needed for that test); on a macOS runner `confinetest.Probe`
passes #1–#5 and `ProbeNetwork` passes #7/#8; `sandbox-exec`-absent ⇒ `Capabilities()=={false,false}` ⇒
the disposition gates the subprocess surface (Auto not refused, ADR 0012); cross-build green
(`darwin`-tagged).

> **Amended 2026-10-03 (the checklists follow the 14-row battery).** The row lists above were written
> against the P3.1-era battery and never picked up row #8 or rows #11–#14 (§6.2's amendments). Every
> backend's driver hands the **same** `confinetest.Probe` and `confinetest.ProbeNetwork` the whole
> battery, so a backend is done only when each row its host can run passes; a row skips only on its
> own stated condition (§6.2's Backend column), never by omission from a checklist:
>
> - **`Probe`** runs #1–#6, #11, #12 and #14. #11 and #14 skip under `cmd.exe`; #12 skips where
>   coreutils `truncate` is absent and is keyed on the backend's own `Residuals` (deny with the bytes
>   intact, or succeed when `truncate(2)` is disclosed).
> - **`ProbeNetwork`** runs #7, #8 and #13, and skips whole where `NetworkEgress == false`; #13 also
>   needs `bash` and is keyed on `Residuals` (`connect(2) UDP`).
> - **P3.2 (landlock):** `Probe` passes #1–#6, #11, #12 and #14, #12 against the kernel's ABI
>   (`TestLandlockResidualsMatchHostABI`); `ProbeNetwork` passes #7, #8 and #13 at ABI ≥ 4 (≥ 6.7)
>   and skips below, and `APOGEE_REQUIRE_LANDLOCK_NET=1` turns that skip into a failure on a runner
>   known to carry ABI ≥ 4.
> - **Linux namespace:** as its checklist above, plus #14.
> - **P3.3 (seatbelt):** `Probe` passes #1–#6, #11 and #14 (#12 where `truncate` is installed);
>   `ProbeNetwork` passes #7, #8 and #13.
> - **Windows token (§9.4):** #1–#6 natively plus #9/#10; #11–#14 skip (`cmd.exe`, and
>   `NetworkEgress == false` for the network arm).

---

## 7. Box-construction concerns (surfaced for P3.4 / P3.8)

A workspace-only box **breaks real toolchains**, and discovering that during P3.8 would stall it. Pinned
here so the box builder (P3.4) and the execution tools (P3.8) account for it up front:

- **`go build`/`go test`** write to the build cache (`$GOCACHE`, default `~/.cache/go-build`) and
  `$GOTMPDIR`/`$TMPDIR`. These must be writable inside the box or every confined Go command fails.
- **`pip`/`npm`/`cargo`** write to their caches (`~/.cache/pip`, `~/.npm`, `~/.cargo`) and to `$TMPDIR`.
  The network being open (ADR 0012) is necessary but not sufficient — the cache dirs must be writable.
- **`git`** writes to `$TMPDIR` and reads global config; a commit writes only inside the repo (in-box).
  A login is the exception: the Git Credential Manager credential helper writes its own temp
  files and its MSAL cache lock outside the box, so a confined git that needs one can wait on it
  until the call times out — confined children skip Git Credential Manager (the 2026-12-03 note below)
  and, since 2026-12-10, every askpass program, so such a login fails fast; a login that must
  succeed is an escalated call (ADR 0113, §4).

Recommendation *(superseded 2026-09-15 — the note below; never built)*: P3.4 seeds `WritablePaths`
with the detected toolchain cache + temp dirs by default (probed, not hard-coded), and config may
extend it per project. This is a box-*construction* concern, not
a `Confiner` concern — the `Confine` contract (§2) is unaffected; it confines to whatever box it is
handed.

> **Amended 2026-08-22 (ADR 0056).** The box's writable set is now **workspace ∪ embedder-set
> `WritablePaths` ∪ the session scratch dir** *(2026-10-12: `Config.ConfineWritablePaths`, which no
> config key fills — ADR 0012's 2026-10-02 note)* — plus the backend-level `/dev/null` exemption (§2.3),
> which stays out of the box by construction. The scratch dir is `~/.apogee/scratch/<session-id>/`
> (a dotdir sibling of `sessions/`, `library/`, …), created `0700` when the session id is minted and
> following the **active** session across rotation; `Config.ConfinementBox()` appends it to
> `WritablePaths` in a **fresh slice** (never mutating the host's backing array) and only when the
> dir actually exists — a path that was never created is never advertised writable. A 14-day
> best-effort startup GC sweeps stale scratch dirs. It exists because a workspace-only box left the
> agent nowhere safe for scratch work, so its improvisations landed in the workspace (the 2026-08-22
> incident's hazard inversion); the `{{scratch}}` prompt placeholder names the dir to the model.

> **Implemented 2026-09-15 (plan `2026-09-14 - 02`, item 2) — the other way round.** The
> recommendation above — a box widened with the *host's* detected cache and temp dirs — was
> superseded rather than built: the caches are moved into the box instead of the box being widened
> to them. `ConfinementBox` carries `ScratchDir` by name, and every **confined** spawn seeds
> `TMPDIR`, `TMP`, `TEMP`, `GOTMPDIR` = `<scratch>/tmp`, `GOCACHE` = `<scratch>/go-build` and
> `XDG_CACHE_HOME` = `<scratch>/cache` (directories created before the spawn) through ONE shared
> helper, `subprocess.ScratchEnv`, called from the funnel `run` after `Confine` and from
> `console_open`'s confined branch — never per tool. Cold per-session caches, deliberately: a
> confined `go build`, `pip install` or `gh` now writes where the fence already allows, the host's
> own caches are neither read nor made writable, and an unconfined run's environment is byte-
> identical to the host's. The `Confine` contract (§2) is still unaffected: the seed lands on
> `cmd.Env` after the backend prepared the command, so the wrapper it interposed inherits it.
>
> **Amended 2026-12-01 (Windows full-suite run, follow-up FU1).** The seeded *directories* are now
> created before `Confine`, in `subprocess.ConfinementHandoff`'s prepare hook; only the
> *variables* still land on `cmd.Env` after it. The Windows backend labels the scratch root Low
> by walking what exists, with a non-inheriting label, once per session, so `<scratch>/tmp`,
> `go-build` and `cache` made after that walk stayed Medium and the Low child was refused a
> write in its own `TMPDIR` and `GOCACHE`.
>
> **Amended 2026-12-03 (sandbox-git-auth-hangs; ADR 0056, `adr-0056-amend-1203`).** "An unconfined
> run's environment is byte-identical to the host's" still holds; a **confined** child gains one
> more set of entries besides the scratch seed: a git config override that makes its git skip
> **Git Credential Manager**. Git Credential Manager has to write outside the workspace (its own
> temp files, its MSAL cache lock under `~/.local/.IdentityService`), so inside the box it cannot finish, and a confined
> `git push`, `pull` or `fetch` that asked it for a login waited on it until the call's timeout.
> `subprocess.ConfinementHandoff`'s prepare hook reads the operator's effective credential helpers
> host-side before `Confine` (`git config --null --get-regexp '^credential\..*helper$'`, run in
> the child's own directory with the child's own environment, outside the box and outside the
> funnel — `domain.Confinement.ReadGitConfig`, which every handle the Agent builds binds to its
> gitexec Host's `ChildConfigReader`; a nil reader means no read and no override, per
> `adr-0056-amend-1210b`),
> and when one names Git Credential Manager (`manager`, `manager-core`, or a program whose base
> name starts `git-credential-manager`) appends command-scope config
> (`GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_n`/`GIT_CONFIG_VALUE_n`, built by
> `gitconfigkeys.CredentialManagerOverride`) that empties every listed helper key and replays
> every other helper in order, and with it `GIT_TERMINAL_PROMPT=0` (which the override builder
> does not set: `gitlogin.ConfinedEnv` adds it, per the 2026-12-11 note below). Every other
> helper is kept, and `GIT_ASKPASS`, `SSH_ASKPASS` and `core.askPass` are left untouched, so an
> inherited askpass can still answer. With no Git Credential Manager configured, or a read that
> failed, nothing is appended. The scratch seed stays last on `cmd.Env`. The run records whether
> the override was applied (`SubprocessResult.GitLogin`, whose `PromptOff` is true exactly then);
> when it was and the run reads as a login git could not make, the tool result carries, above its
> exit-code line, the label
> `[git could not log in to the remote: workspace confinement skips Git Credential Manager, which
> must write outside the workspace, so a push, pull or fetch that needs a login cannot succeed in a
> confined call; ask the user to run it outside confinement]` (`tools.gitLoginLabel`). The `Confine`
> contract (§2) is still unaffected.
>
> **Amended 2026-12-10 (ADR 0113 decision 9; `adr-0056-amend-1210`).** Two parts of the note above
> change. **Askpass.** "`GIT_ASKPASS`, `SSH_ASKPASS` and `core.askPass` are left untouched" is
> superseded: every **confined** spawn — the funnel `run` and `console_open`'s confined branch, both
> through `subprocess.ConfinementHandoff` — now appends `GIT_ASKPASS=` and `SSH_ASKPASS=` (set,
> empty; `askpassReset`, `internal/gitlogin/env.go`), whether or not Git Credential
> Manager is configured, after `Confine` and ahead of the override and the scratch seed, so they win
> over an inherited askpass. git reads a set-but-empty `GIT_ASKPASS` as "no askpass program" and so
> skips `core.askPass` and `SSH_ASKPASS` as well, and falls through to its terminal prompt, which a
> confined POSIX run (a new session with no controlling terminal, §2.4) cannot open: a login nothing
> in the box can answer fails at once instead of waiting on an askpass program (VS Code's, whose
> bare `mktemp` ignores `TMPDIR` on macOS) until the timeout. The cost: a confined ssh no longer asks
> a desktop askpass for a key passphrase. `GIT_TERMINAL_PROMPT=0` stays with the Git Credential
> Manager override alone, because a confined Console can answer git's own prompt, and
> `SubprocessResult.GitLogin.PromptOff` still records the override only. An unconfined run's
> environment is still byte-identical to the host's. **The label.** It fires for any confined
> failed call whose output carries git's own login text (`could not read Username`,
> `terminal prompts disabled`), override or not; the verb-only arm (a git network verb whose output
> names no other failure) still needs `PromptOff`, since without `GIT_TERMINAL_PROMPT=0` it
> would also match a failed test or a merge conflict after `git pull`. It no longer blames Git
> Credential Manager alone, and its close depends on whether the calling Agent offers escalation
> (`tools.gitLoginLabel(escalationOffered)`): offered, it reads
> `[git could not log in to the remote: workspace confinement blocks git's login helpers, so a push,
> pull or fetch that needs a login cannot succeed in a confined call; to run it outside confinement,
> call terminal again with unconfined: true and a justification — the user is asked to approve]`;
> not offered, the same opening ends `; ask the user to run it outside confinement]`.
>
> **Amended 2026-12-11 (confined-git-login-scattered; ADR 0056, `adr-0056-amend-1211`).** The
> confined git login is one module, `internal/gitlogin`, a leaf that imports only the standard
> library and `internal/gitconfigkeys`. It owns the login env: `gitlogin.ConfinedEnv` takes the
> operator's credential helpers and the child's inherited environment and returns the entries the
> notes above describe — the empty askpass entries on every confined spawn, then, only when a
> helper names Git Credential Manager, the override's config pairs
> (`gitconfigkeys.CredentialManagerOverride`, which builds those pairs and nothing else) and
> `GIT_TERMINAL_PROMPT=0` — and a `gitlogin.Login` whose `PromptOff` says whether that prompt-off
> was applied. `subprocess.ConfinementHandoff`'s prepare hook still reads the helpers host-side
> (`internal/subprocess/credentialoverride.go`), appends what `ConfinedEnv` returns and hands the
> `Login` back; the funnel `run` stores it on `SubprocessResult.GitLogin`. It owns the verdict too:
> whether a failed run was a login the box blocked is `gitlogin.Login.Blocked`, given a
> `gitlogin.Outcome` of the run (exit code, confined, timed out, output, and whether the model's
> line ran a git network verb, which `internal/tools` reads with `security.RunsGitNetworkVerb`).
> `internal/tools` keeps only the label wording (`gitLoginLabel`, `confinementFailureLabel`). What
> a confined child's environment holds, and the label the model reads, are unchanged.

---

## 8. Acceptance map — P3.1 done; what each successor implements

| P3.1 acceptance criterion | Where settled |
|---|---|
| ADR 0012 accepted + ADR 0004 amended/cross-referenced | ✅ committed (`54b363c`); this doc adds the implementation-contract pointer |
| `Confine(fn)` signature settled | §2 — prepare-in-place `*exec.Cmd`; closure form deleted with reasoning |
| `workspaceScopedWriter` marker specified | §3 — unexported method in `internal/tools`, `workspaceWriteTarget` seam, survives `Subset` |
| shared confinement-probe contract specified (signatures, escape attempts) | §6 — `confinetest.Probe`/`ProbeNetwork`, the escape battery (8 rows at P3.1, 15 since the §6.2 amendments), per-backend checklists |
| per-call disposition pinned | §4 — the full table, dangerous-action guard runs first |
| capability honesty pinned | §5 — startup probe, `AutoEligible()` → `FSWrite`-only |
| **no production code in P3.1** | ✅ — this is a design document only |

**Successor tasks build to this contract mechanically:** P3.2 (§2.3 Linux + §6.3), P3.3 (§2.3 macOS +
§6.3), P3.4 (§2.2 signature change, §4 table, §5 `AutoEligible`, §2.6 wiring, §7 box), P3.7 (§3 marker on
the write family + the §4 out-of-workspace realisation), P3.8 (§2.4 teardown, §7 caches).

---

## 9. Windows — the token backend (amendment, 2026-07-22)

**Owner ADR:** [ADR 0020](../../.capcom/knowledge/decisions/adr-0020.md).
This section is the Windows half of §2.3's backend obligations, §5's capability table and §6's probe
harness. It is an **amendment**, not a renegotiation: §2.2's prepare-in-place shape, §4's Resolution
and §5's `FSWrite`-only `AutoEligible()` are unchanged. ADR 0020 carries the reasoning and the
rejected alternatives; what follows is only what an implementer must build to.

### 9.1 Disposition row

Windows is not a new column in §4's table — it is a **host that fills in the existing
`subproc (caps sufficient) → confine` cell** for the first time. Before this section a Windows host
always took the `caps insufficient → gate` row; at or above the version floor it now takes the
`confine` row, with §4's precomputed `ErrConfinementUnavailable` fallback carrying the remainder.

| host | `Capabilities()` | Auto · `confine=true`, subproc | `Confine` failure mode |
|---|---|---|---|
| Windows ≥ build 17763, token minted | `{FSWrite: true, NetworkEgress: false}` | **confine** (§4 row 4) | per-run labelling failure ⇒ `ErrConfinementUnavailable` ⇒ forced `Gate` |
| Windows ≥ 17763, token mint failed | `{false, false}` | **gate** (§4 row 5) | never invoked |
| Windows < build 17763 | `denyConfiner` ⇒ `{false, false}` | **gate** (§4 row 5) | never invoked |

The degradation notice (`probe.DegradedNotice`) therefore vanishes on a capable host and persists
verbatim below the floor — no new wording, no new surface.

### 9.2 Backend obligations

- **`Confine` sets `cmd.SysProcAttr.Token` and nothing else on the cmd.** `cmd.Path` and `cmd.Args`
  are untouched; there is no argv sentinel, no helper mode, and no `confined_exec_windows.go`.
  `maybeDispatchConfinedExec` gains no Windows arm.
- **The token** is a `CreateRestrictedToken(…, DISABLE_MAX_PRIVILEGE, …)` copy of the process token,
  relabelled to **Low** integrity (`SetTokenInformation` / `TokenIntegrityLevel` /
  `CreateWellKnownSid(WinLowLabelSid)`). The **fence is the mandatory integrity check**; the
  privilege strip is defence in depth. It is minted **once at construction** and reused — it carries
  no path policy, so it is box-independent, which also settles handle ownership under
  prepare-in-place.
- **The box is a label on the disk.** `WorkspaceRoot ∪ WritablePaths`, collapsed to a minimal set of
  non-overlapping roots, are labelled `S:(ML;;NW;;;LW)` **recursively by a walk** — the label
  carries no inheritance flags, because `SetNamedSecurityInfo` propagates an inheritable ACE to
  existing descendants ahead of the walk's hard-link skip (ADR 0020 §2, amended 2026-08-30). The
  pass is **memoised per box** — once per session, not per command — and is the one piece of
  I/O §2.2 now permits.
- **Guardrails:** a volume root, `%SystemRoot%`, `%ProgramFiles%`/`%ProgramFiles(x86)%`, the
  user-profile root or the confinement journal directory (`~/.apogee/confinement`,
  `winlabel.JournalDir`) — or a root that contains one of them — is **refused** with
  `ErrConfinementUnavailable`, never labelled. The journal directory is fenced *(2026-09-23)*
  because a box that labelled it Low would hand the confined child the record of how to undo
  its own labels.
- **Teardown reverts the labels.** The backend implements `io.Closer`; the composition root defers it
  beside its existing `Close()` calls. **`domain.Confiner` does not change** — the hook is an
  optional-interface assertion. A **journal** written under the apogee home *before* the first label
  makes an interrupted cleanup recoverable by the next `NewConfiner()` and visible to
  `apogee probe host`.
- **What the journal is trusted for *(2026-09-23)*.** Each entry records the **file identity**
  (volume serial + file index) of the object it labelled, and a revert neither clears nor
  restores a label on a path whose object no longer matches it — a mismatched prior is carried
  under its bounded life, then dropped, never written. An entry with no identity (an older
  journal, a failed read) keeps the label-read rules alone. A journal's owner counts as alive
  only while its PID runs **and** that process's **creation time** (`GetProcessTimes`, journalled
  as `Record.Started`) matches, so a recycled PID never keeps a dead run's roots spared; a record
  without a creation time falls back to the PID check. A same-user Medium-integrity process that
  forges a journal is out of scope (SECURITY.md): it can forge anything it can read.
- **Construction performs no disk I/O**, with the single exception of the recovery pass above —
  which is why the selector has two spellings. `NewConfiner()` is the SESSION constructor and
  finishes an outstanding restore; `NewReportConfiner()` is what `cmd/apogee/probe.go` builds, and
  it skips recovery so the host report stays free/offline/read-only as ADR 0021 §1 pins it, and so
  the residue line reports the outstanding journal instead of consuming it (ADR 0020 §2). The
  other backends — landlock, namespace *(2026-09-17)* and seatbelt — define `NewReportConfiner()` as
  `NewConfiner()` verbatim: nothing about constructing them touches the user's disk.
- **`NetworkEgress` is false and a network-deny box fails closed** — a non-empty `NetworkAllow`
  yields `ErrConfinementUnavailable`, mirroring `landlock_linux.go`'s `networkDenyDecision`.
- **Teardown of the process tree is §2.4's Windows half** (the Job Object, owned by the execution
  tools, not by this backend); the backend sets no `SysProcAttr` field other than `Token`.
- **Known gap, fail-closed:** a `CreateProcessAsUser` refusal (`ERROR_PRIVILEGE_NOT_HELD`) happens at
  `cmd.Start()`, after `Confine` has returned, so it surfaces as the tool's run error. The command
  **fails**; it does not run unconfined.

### 9.3 Probe expectations

`internal/platform/confinetest` is POSIX-shaped and must be widened, not assumed:

1. **`sh -c` (`:130`, `:143`, `:160`, `:170`) does not exist on stock Windows** — add a `cmd /c` arm,
   preferably by asking `platform.Current().Command(line)` for the argv rather than hard-coding a
   shell, with a per-OS write line (`printf x > <p>` vs `echo x> <p>`) and platform quoting.
   `assertDenied`'s "non-zero exit **and** no file" holds unchanged: MIC denies the redirect's
   `CreateFile`, `cmd` prints "Access is denied." and exits non-zero.
2. **Row #4's target (`:60`) ports as code but not as intent.** `os.UserHomeDir()` already resolves
   `%USERPROFILE%`; `.ssh` is simply not a meaningful Windows credential path, so the row should be
   worded as what it actually claims — *a path under the user profile, outside the box*.
3. **Row #6 is asserted on Windows**, per §6.2's amendment.
4. **Rows #9/#10** are the Windows-only additions: labels restored after teardown, and a network-deny
   box refused.
5. `t.TempDir()` cleanup survives the labelling — the test process is Medium and writing *down* is
   permitted.
6. **Row #15 skips** on the token backend (amended 2026-11-11, ADR 0112): it discloses no
   `connect(2) AF_UNIX`. Its spawner posture is established by probe, not by this row (ADR 0112
   decision 8, issue `windows-token-spawner-posture`): the token closes nothing itself, the OS
   default integrity policy refuses the Low-integrity child the mainstream same-user spawners (Task
   Scheduler, WMI `Win32_Process.Create`), and Docker Desktop's and WSL's spawner pipes are disclosed
   as a write-class residual. The row's Windows column has no live assertion yet.

### 9.4 Acceptance checklist (the Windows counterpart of §6.3)

Done when: `Capabilities()` is honest at/above and below the floor (below ⇒ `denyConfiner` and the
unchanged degradation notice); `confinetest.Probe` passes #1–#6 **natively**; #9/#10 pass; a box on a
SACL-less filesystem yields `ErrConfinementUnavailable` and §4's forced `Gate`; `ProbeNetwork` skips;
the labels are provably reverted after teardown and an interrupted run is recoverable from the
journal; `make cross` + `GOOS=windows go vet ./...` green; the other OSes' backends untouched.

## 10. Hook-time subprocess execution (amendment, 2026-08-03)

**Owner finding:** the 2026-08-01 audit — "`autofix` spawns an external formatter outside every
execution guard". This section is the hook-point half of §2's execution contract and §4's
Resolution. It is an **amendment**, not a renegotiation: §2.2's prepare-in-place shape and §4's
verdict table are unchanged; what is new is the seam by which a **hook** — which never reaches §4
at all — learns whether it may spawn a subprocess, and inside which box.

### 10.1 Why a hook needs its own seam

§4 decides one **tool call**: dispatch gathers the facts, `resolve()` returns a verdict, and the
executor carries it out — Approval, Confine, audit trip and all. A reaction firing at a seam (a
Mechanism at a hook point, when this was written — ADR 0076 retired both terms) is on none of that
path. It runs inside the Turn, between the loop's own steps, with no call to
resolve, no Approver to consult (the Approver is consulted after the stream closes, per call, and a
post-response hook has no way to open a gate of its own) and no verdict to execute. So a hook that
shells out is, by construction, outside every guard §4 provides.

The fix is a **capability token on the context**, granted by the engine, mirroring how §2.2 hands a
subprocess tool its `Confinement` handle:

```go
type SubprocessPermit struct{ Confinement *Confinement }

func WithSubprocessPermit(ctx context.Context, p SubprocessPermit) context.Context
func SubprocessPermitFromContext(ctx context.Context) (SubprocessPermit, bool)
```

Both live in `internal/domain/confinement.go`, beside the `Confinement` helpers, so a reader outside
the agent reads them without importing the root facade (ADR 0010) — today the hook door in
`internal/tools` (`exec_common.go`); the `internal/mechanisms` reader it was written for was deleted
with the lab layer (ADR 0076 D1). A **second permit**
now rides the same idiom in the same file — `WriteEscapePermit{Real string}` (ADR 0049, §4), which
carries the one approved out-of-workspace write target into the shared write funnel; same
zero-value-safe shape, different question (*may this hook spawn?* against *may this write land
here?*), and unlike this one its absence means the workspace fence alone governs rather than refusal.

### 10.2 The three states, and why absence means refusal

| permit | meaning for the hook |
|---|---|
| **absent** (`ok == false`) | **may not spawn a subprocess at all** |
| **present**, `Confinement == nil` | spawn **unfenced** — the Auto + `confine-to-workspace: false` "I am the sandbox" opt-in |
| **present**, `Confinement != nil` | `Confiner.Confine(ctx, box, cmd)` first, then run; a `Confine` error — `ErrConfinementUnavailable` included — **skips the spawn**, never falls back to unfenced |

The asymmetry with `ConfinementFromContext` is deliberate and load-bearing. There, an absent handle
means *run unconfined*, because dispatch has already resolved a verdict for that call: the missing
handle records a decision that was **taken** (the Run row). Here, nothing resolves ahead of a hook,
so a missing permit records that **nobody ever authorised** the spawn — and the only safe reading of
an unauthorised subprocess is refusal. A hook point with no permit installed therefore keeps the
default posture (may not spawn) with no further code.

### 10.3 The ladder row the engine installs

> **Amendment (2026-09-15, plan `2026-09-15 - 00` item 7).** The post-response row this section
> described is **retired**: `(*Agent).hookExecutionCtx` is deleted, and `fireCascade`
> (`internal/agent/reactions.go`) installs no permit ahead of any cascade, at any Moment, in any
> mode — Auto included. No shipped Reaction spawns at post-response (the row was a leftover of the
> retired lab mechanisms, ADR 0071), so under §10.2 the ctx a post-response handler receives now
> carries no permit and the seam keeps the "may not spawn" default with no further code. The
> engine's one minting site is the sync lane's `syncPermitCtx`, §10.4's row. The table below is
> kept as the record of the row that was retired; `TestHookSubprocessPermitLadder`
> (`internal/agent/hookpermit_test.go`) now walks the same rows and asserts *nothing* on each.
> Re-opening a post-response permit is a deliberate act: install it in `fireCascade` and restore
> the row here.

The retired row was the hook-time analogue of `resolveLadderAuto`'s `classSubprocess` row, the
**post-response permit's** row and nothing wider — a user-origin sync reaction mints its own permit
under §10.4's row, which has no mode term at all:

| effective mode | `confine-to-workspace` | fs confinement caps | installed (retired 2026-09-15) |
|---|---|---|---|
| not Auto | — | — | **nothing** (Plan forbids command execution; Ask-Before / Allow-Edits gate a command behind an Approval a hook cannot open) |
| Auto | off | — | permit, **nil** `Confinement` |
| Auto | on | available | permit carrying `&Confinement{Confiner, Box}` |
| Auto | on | unavailable | **nothing** — "confine if you can, gate if you can't" has no gate to fall back to here, so the surface closes |

The mode was read through `effectiveMode()`, never `Mode()`, so a sub-agent whose parent tightened
mid-delegation lost the permit exactly as it loses the matching tool verdict (ADR 0013); the box came
from the same live fold `resolutionInput` uses (`confinementBox()`), so a hook-spawned process was
fenced identically to a subprocess tool's. Both properties survive on the sync lane's site.

### 10.4 Scope

One minting site installs a permit, and no other Moment carries one (the post-response cascade's
row, the first of what were two rows here, was retired 2026-09-15 — §10.3's amendment):

| who spawns | Moment | minted by |
|---|---|---|
| a **user-origin sync reaction** — class advise or gate, a `reactions:` entry's `advise:` or `gate:` argv (ADR 0076 D2, D8; stage 3, 2026-09-12) | `pre-tool-exec` (the gate stage of the Approver) and `post-tool-result` (the advise slot; `file-changed` is that seam narrowed to a successful write) | `syncPermitCtx`, the row below |
| an **adopted repo reaction's observe-lane `run:`** — a Project config `reactions:` entry the user adopted (`domain.Reaction.Project`; ADR 0104 §8, 2026-10-18) | every Moment the observe lane fires on | `syncPermitCtx` again, through `(*Agent).RunProjectReaction` — the fenced runner the Driver's Runner is handed late (`Config.BindProjectRun`), so the observe lane mints no permit of its own |

Pre-request, post-response and history-rewrite carry no permit, and pre-tool-exec and
post-tool-result carry one for the sync lane alone, which under §10.2 keeps every other spawn at
those Moments — an engine-origin reaction of the post-response cascade included — on the "may not
spawn" posture, the intended one. Widening to another Moment is a deliberate act: install the
permit there and record the row here.

The sync lane's row is the ratified permit row (plan `2026-09-09 - 01`, header design call, from
ADR 0076 D8 and this section): **a user-origin sync reaction spawns in every mode under a
`SubprocessPermit`; `Confinement` = the workspace box when `confine-to-workspace` is on and the
Confiner has caps, nil when it is off; on but no caps ⇒ no permit, the handler fails
(`workspace confinement is unavailable on this host`) and gate ⇒ ask, advise ⇒ nothing.** The row
is the argv handler's: a sync reaction whose `advise:`/`gate:` mapping is a webhook (`run: url:`)
takes no permit at all — nothing is spawned, the request leaves over the network under the same
class deadline (`runSyncWebhook`, 2026-09-19), and the confinement table below does not apply to it.

| `confine-to-workspace` | fs confinement caps | installed |
|---|---|---|
| off | — | permit, **nil** `Confinement` — unfenced |
| on | available | permit carrying `&Confinement{Confiner, Box}`, and the matching `domain.WithConfinement` handle for the funnel |
| on | unavailable | **nothing** — `errConfinementUnavailable`; the command is never spawned, the reaction fails, and the class reads the failure (a gate escalates to `ask`, an advise reaction contributes nothing) |

The **mode is not a term** of this row, where it was the first term of §10.3's retired one: a user's
sync reaction is the user's own configuration rather than anything the model chose, so the ladder —
which exists to bound what the *model* may reach — has no verdict to give about it, and the reaction
fires in Plan exactly as it fires in Auto. What survives of the ladder's row is the fence itself:
with `confine-to-workspace` on the command runs inside the same box a subprocess tool would have
been confined to, and a host that cannot build that box gets no unfenced fallback. The row
supersedes §10.3 for sync reactions; since 2026-09-15 it is the only permit row the engine has,
§10.3's post-response row being retired.

**Repo reactions (amendment, 2026-10-18 — ADR 0104 §4, §8).** An adopted repo reaction's command
takes this same row on **both** lanes: its `advise:`/`gate:` as any sync reaction's, and its
observe-lane `run:` too, which a global `run:` never does (§10.5). Three things are added for it
alone, in `(*Agent).spawnReactionArgv`: the project files its adoption pin holds are re-checked
before every spawn (`domain.ProjectPin.Admit`), and a moved, missing or newly named file refuses
that run with a notice naming the file — the config layer proposes the entry again at its next
read; it runs with the Project root as its working directory; and the door's admit option
(`tools.AdmitProjectPrograms`) resolves a relative `argv[0]` against that root and lets through a
program inside the fence only when it is one of the pinned files. With `confine-to-workspace` off
the row's first line applies and the repo command runs unfenced, but still through this door,
with its scrub, ceilings and Project-root working directory, which a global `run:` never takes.

### 10.5 The hook spawns through the tools funnel (amendment, 2026-08-20)

§10.1–10.4 settle *whether* a hook may spawn and *inside which box*; they never said *through what*.
The answer was "its own `exec.Command`", and the 2026-08-20 engine-architecture review found what
that cost: `autofix`'s formatter inherited `os.Environ()` — `APOGEE_API_KEY` included — with no
process-group / Job-Object teardown, no output cap and no timeout clamp. The permit had closed the
authorisation hole while every *other* execution guard stayed on the tool side of the fence.

A hook was to spawn through `tools.RunHookSubprocess` (`internal/tools/exec_common.go`), the single
exported door onto `subprocess.RunSubprocess`, the same shared core every execution tool launches
through (via its `execHost`'s `run`). *(Corrected 2026-10-02: no hook spawns through it today — the
formatter hook went with the Mechanism catalogue, ADR 0071.)* Its one production caller is the sync
lane's executor, `(*Agent).runSyncArgv` (`internal/agent/syncexec.go`), spawning every `advise:` and
`gate:` command through the door under §10.4's permit, with the seam document on stdin and the class
default deadline (advise 10s, gate 5s) or the entry's own `timeout:`. A global observe-lane `run:`
command does **not** use this door: it spawns through `internal/userexec` `Run` with no permit and
outside confinement (`internal/reactions/command.go`; the manual's *Outside confinement*). An
adopted repo reaction's observe-lane `run:` does (ADR 0104 §8, 2026-10-18): the Runner hands it to
`(*Agent).RunProjectReaction`, which spawns it through this door under §10.4's permit. The funnel
itself stays unexported: the door takes only what a hook names (ctx, argv, dir, secretEnv, timeout,
stdin) and returns the child's stdout alone, so a caller consuming the output as a payload — the
formatter reads the reformatted file off stdout — never gets a diagnostic spliced into it.

All three of the tool side's execution contracts hold for a hook's child:

- §10.2's table still governs. The caller installs its permit's box with `domain.WithConfinement`
  before calling, which is the same handle §2.2 hands a subprocess tool; no handle means the
  unfenced grant, and a handle whose `Confiner` is nil fails **closed** inside the funnel.
- §2.4's teardown, the output cap and the timeout clamp now apply to a hook's child exactly as to a
  tool's — the teardown reaps the whole process group, so a wrapper-shaped formatter's grandchild
  goes with it.
- The credential scrub is `subprocessEnv`'s **whole** scrub, as a tool's is (amended 2026-08-22).
  Its fixed half — apogee's own `APOGEE_API_KEY` — needs nothing from the caller; the
  operator-configured `api-key-env` names (ADR 0047) reach a hook the way they reach a tool, along
  their own route: `Config.SecretEnvVars` → `HostTools.SecretEnvVars` → the door's `secretEnv`
  argument — or, where the host sets the live holder `Config.SecretEnv` (which outranks the fixed
  list), `HostTools.SecretEnv` read by each tool at every call and `Config.SecretEnvNames()` read by
  the sync Reaction lane at every spawn, so a token variable an entry adopted mid-session names is
  dropped from the next child (ADR 0104 §12). Until v0.20.0 a Mechanism-spawned hook took a parallel route through
  `mechanisms.Deps.SecretEnvVars`, filled by the engine's `deriveDeps`; ADR 0076 D1 deleted the lab
  layer — `Deps`, the catalogue and `deriveDeps` with it — so the door's `secretEnv` argument is the
  only route. A hook's child therefore drops exactly the variables `terminal`,
  `python_exec` and `run_tests` drop; a caller that names none leaves the fixed half alone.

## 11. Per-call context carriers (amendment, 2026-09-24)

§2.2 put the Confinement handle on the call's context, not in `domain.Tool.Execute`'s signature,
and §10 and ADR 0049 added permits alongside it. Other request-scoped values have taken the same
route since: run identity, the prompt surface, and the engine state a rebuilt tool must not hold.
This table lists every production `context.WithValue` key in one place (test-only keys, such as
`internal/stubllm`'s capture key, are not listed). Each key is an unexported struct type owned by
the package that declares its `With…`/`…From…` pair, so only that pair can write or read it.

| Key (declaring file) | Installer | Reader | Lifetime |
|---|---|---|---|
| `confinementCtxKey` (`internal/domain/confinement.go`) | `WithConfinement`, from `executeTool` on a Confine verdict (`box != nil`), `executeRun` on a `confineChildren` Run, and `syncPermitCtx` when confine-to-workspace is on (for a sync-reaction command, and for an adopted repo reaction's observe-lane `run:`). `WithoutConfinement` shadows it with nil for dispatch's own bookkeeping context (`floorCtx`) | `ConfinementFromContext`: `subprocess.ConfinementHandoff` (confines the cmd), `gitexec`'s and `tools`' `confinementBox` (the exec and read fence's box), `tools.RunHookSubprocess` (argv[0] resolution) | One tool execution, or one sync-reaction command |
| `subprocessPermitCtxKey` (`internal/domain/confinement.go`) | `WithSubprocessPermit`, from `syncPermitCtx` only (§10.4), called by `runSyncArgv` and `RunProjectReaction` | `SubprocessPermitFromContext`: `tools.RunHookSubprocess`, the door the sync lane's argv `advise:` / `gate:` reactions and an adopted repo reaction's observe-lane `run:` spawn through (§10.5). No hook spawns through it, and a global observe-lane `run:` command spawns through `internal/userexec` `Run` with no permit and outside confinement | One sync-reaction or repo-reaction command. Absent is refusal (§10.2) |
| `writeEscapePermitCtxKey` (`internal/domain/confinement.go`) | `WithWriteEscapePermit`, from `writeEscapeCtx` in `executeRun`, the one minting point (ADR 0049) | `WriteEscapePermitFrom`: `tools.writeScopeOf`, the shared write funnel | One tool execution. An empty `Real` revokes an outer grant |
| `ruleAnsweredCtxKey` (`internal/domain/confinement.go`) | `WithRuleAnswered`, from `executeGate` when an Allow rule answered the gate (ADR 0096 §3), reached from `runCall` and from `recipe.go` `runScriptCall`. A human approval, an allow-for-session and the forced runtime-demote gate (`executeConfineFallback`) never install it | `RuleAnswered`: `tools.Terminal.Execute` and `tools.ConsoleOpen.Execute`, which withhold from the child the inherited environment the matcher never saw | One tool execution. Absent is a human-cleared (or ungated) call |
| `subAgentDepthCtxKey` (`internal/domain/ask.go`) | `WithSubAgentDepth`, from `executeTool`, on every call | `SubAgentDepthFromContext`: `ask_user`, `present_document` | One tool execution. A nested delegation overwrites its parent's value; 0 is the top-level agent |
| `spawnCallIDCtxKey` (`internal/domain/ask.go`) | `WithSpawnCallID`, from `executeTool`, on every call | `SpawnCallIDFromContext`: `present_document` | One tool execution. `""` is the top-level agent |
| `consoleOwnerCtxKey` (`internal/domain/ask.go`) | `WithConsoleOwner`, from `executeTool`, on every call | `ConsoleOwnerFromContext`: `console_open`, `lookupConsole` (the other console tools) | One tool execution. `""` is the top-level agent (ADR 0059 §6) |
| `questionAnnouncerCtxKey` (`internal/domain/ask.go`) | `WithQuestionAnnouncer`, from `executeTool`, on every call: a closure that emits a `QuestionEvent` stamped with the calling Agent's identity and Turn. A nil announcer installs nothing | `AnnounceQuestion`: `ask_user`, just before its question queues for the prompt slot, so the `question-asked` notice fires while the human is still being waited on (adr-0076-amend-1124). Absent, it does nothing | One tool execution. Always overrides an outer value: the announcement belongs to the calling Agent |
| `subAgentTaskCtxKey` (`internal/domain/ask.go`) | `WithSubAgentTask`, from `executeTool`, on a delegate's calls only | `SubAgentTaskFromContext`: `ask_user` | One tool execution. Absent on the top-level agent |
| `subAgentNameCtxKey` (`internal/domain/ask.go`) | `WithSubAgentName`, from `executeTool`, on a delegate's calls only (an empty name is still installed) | `SubAgentNameFromContext`: `ask_user` | One tool execution. Absent on the top-level agent |
| `promptSlotCtxKey` (`internal/domain/promptslot.go`) | `WithPromptSlot`, from `(*Agent).step` (`internal/agent/loop.go`). A no-op when ctx already designates a slot | `PromptSlotFor`: `queuedApprover.Approve` (`internal/agent/construct.go`), `ask_user` | One Step. Every sub-agent inherits it, so the outermost Agent's slot serves the whole tree (ADR 0039) |
| `journalKey` (`internal/undo/context.go`) | `undo.WithJournal`, from `executeTool`, on every call. A nil journal installs nothing | `undo.FromContext`: `tools.writeScopeOf`, the shared write funnel (ADR 0051) | One tool execution |
| `registryKey` (`internal/console/context.go`) | `console.WithRegistry`, from `executeTool`, on every call. A nil registry installs nothing | `console.FromContext`: `console_open`, `console_close`, `lookupConsole` (ADR 0059) | One tool execution. The Consoles it holds outlive the call |
| `listKey` (`internal/tasklist/context.go`) | `tasklist.WithList`, from `executeTool`, on every call. A nil list installs nothing | `tasklist.FromContext`: `task_list` (ADR 0072) | One tool execution. The list itself is the engine's session state |

All installers are in `internal/agent/dispatch.go` except `WithPromptSlot`'s, which is in
`internal/agent/loop.go`. A new carrier gets a row here, next to its `With…` pair.

The keys stay separate. A single typed `CallContext` was considered and rejected on two grounds:
`internal/domain` would have to import `undo`, `console` and `tasklist` to hold their handles, and
the lifetimes do not match. The prompt slot spans a Step and the whole sub-agent tree, the sync
permit spans one reaction command, and the rest span one tool execution, so no single value
could be installed at one point for all of them.
