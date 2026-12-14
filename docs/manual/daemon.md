# apogee daemon — run prompts on a schedule, unattended

This page covers `apogee daemon`: the `schedules.yaml` file it runs, what each firing leaves
behind, how it binds to a server, starting and stopping it, its log, and `apogee daemon install`
for running it under systemd, launchd or Task Scheduler.

`/schedule` keeps a prompt on a cycle for as long as apogee is open. `apogee daemon`
is the same idea with the TUI taken away: a foreground process that reads
`~/.apogee/daemon/schedules.yaml`, puts every entry in it on the clock, and runs each
one's prompt through the same shared runner a `/schedule` firing and `apogee headless`
run through. Same binary, same engine — a third front-end onto it, not a second agent —
and every firing is saved to `~/.apogee/sessions`, so `/sessions` inside apogee is the
results window.

It never detaches. The daemon stays in the foreground and writes plain timestamped
lines to stdout; the host's own supervisor owns restarts and log retention, and
[`apogee daemon install`](#running-the-daemon-as-a-service--apogee-daemon-install) writes the unit
that does it.

## Defining schedules — `schedules.yaml`

`~/.apogee/daemon/schedules.yaml` says what runs: there is no `apogee daemon add` and no
hidden state. The first run of `apogee daemon` creates it from a commented template
compiled into the binary — every line commented out, which is a valid *empty* file, so a
fresh daemon starts, says it has 0 schedules and watches — and an existing file is never
overwritten.

```yaml
# ~/.apogee/daemon/schedules.yaml
shutdown-grace: 10m            # optional; 10m is the default

schedules:
  - name: nightly-audit        # required, and unique in this file
    on:
      cycle: 24h               # required; a Go duration, 30s floor
    run:
      prompt: "/code-review internal/tui" # required, unless workflow: below replaces it —
                                          # what you would type into apogee; @file and /skill
                                          # references resolve as in a session
      workspace: ~/repos/apogee           # required; `~` expands, must exist
      mode: plan                          # optional: plan (default) or auto
      server: workstation                 # optional: a `servers:` entry by name
      model: qwen3-coder-30b              # optional; only where that server serves several
                                          # (never on one llama-launcher fronts)
```

An entry can run a **recipe** in place of a prompt — a skill whose header declares the stages
the engine runs as a workflow, like the shipped `audit`:

```yaml
  - name: weekly-audit
    on:
      cycle: 168h
    run:
      workflow:
        recipe: audit            # required: the recipe skill's id, without the slash
        inputs: internal/        # optional: the text its inputs bind from, in order or as key=value
      workspace: ~/repos/apogee
```

`prompt:` and `workflow:` are mutually exclusive — an entry naming both is refused. A firing
runs the recipe exactly as [`apogee headless --recipe`](headless.md) does: the workflow runs to
its end before the model is asked anything, an `ask` stage takes its declared default (the result
lines say `(default taken: no one to ask)`), and a recipe no skill answers to, or a required
input the text leaves unbound, fails the firing before anything is sent. A workflow that did not
run, was stopped, failed or blocked on every fan-out item fails the firing too — the same judgement
headless exits 1 on — and the log's failed line says which. The items are the ones the workflow's
finish note counts: each fan-out item on the receipt its latest round ended on; a verify or merge
receipt is not an item. The log's fired line names the recipe as you would type it —
`fired     weekly-audit — /audit internal/`.

The daemon watches the file and picks up every saved edit within a second or two — no
restart. Entries are matched across an edit by their `name:`, so a schedule you did not
touch is left strictly alone and keeps its place in its own cycle; only what actually
changed is stopped and re-added, and a renamed entry counts as a new one. An edit that
does not parse, or that breaks any rule above, is refused **whole**: every defect is
logged and the schedules already on the clock keep running. Nothing is half-applied.

`cycle:` is how often an entry runs, and its first run lands one full cycle after the
daemon adopts it — nothing fires the moment the daemon starts, so a supervisor's restart
loop can never become a firing storm, and restarting the daemon restarts every cycle.
If a run is still going when the next tick comes due, that tick is skipped, not queued.

## What each scheduled run leaves behind

A firing is an unattended run, so it never asks: every gated action is refused rather
than parked, `ask_user` and `present_document` are not registered, and no MCP server is
contacted. Only the two modes that need nobody are accepted — `ask-before` and
`allow-edits` exist to consult a human, so no schedule may use them.

| `mode:` | What the run leaves behind |
|---|---|
| `plan` (the default) | read-only except for the run's own scratch directory (a recipe's script stages run sandboxed, writing only their workflow folder there): the deliverable **is** the recorded answer — open the run in `/sessions` to read it. Reviews, audits, digests. |
| `auto` | confined and unattended: the deliverable is the **state of the workspace** afterwards. Point it at a git repository, so you can read the diff and throw it away. |

`auto` is refused outright on a host whose confinement backend cannot fence the
filesystem — there the interactive fallback is approval, and a firing has nobody to
approve (see [Auto mode's blast radius](configuration.md#auto-modes-blast-radius), and `apogee probe`
for what this host reports). Because the file is all-or-nothing, one ineligible `auto`
entry rejects the whole file, naming that entry in the log.

The daemon's log narrates each firing as well: what resolving the schedule's binding had to
say — a model the server does not advertise, say — as the firing starts, and afterwards only
what the run found *wrong* with the workspace's context files: a file that is present but
unreadable, or standing content that has outgrown its share of the window. The plain list of
what loaded stays off the log; it is in the record. A `SKILL.md` that failed to load is named
in the log before the firing runs, with the reason and the file to fix, in the same words
`/skills` uses in a session — once per project, and again only when that report changes.

Afterwards the log names what the firing **changed**: a `changed — 2 file(s) this run:` header and
one indented path per file, in the order the run first touched each — everything its writes touched,
deletions and the source side of a move included, which is why the header says *changed*. Under it,
on the same terms `apogee headless` offers it, the log names the command that puts the firing's
last exchange back — `  undo with: apogee undo <session-id>` — so a supervisor reading the log days
later has somewhere to go: the session's snapshots outlive the process that wrote them, and the
[verb](headless.md#undoing-a-headless-run--apogee-undo) previews before it reverts. The offer is left
off where there is nothing behind it — an unsaved record, or a firing whose undo was the narrower in-memory one. A `plan` firing
changes nothing and logs no such block.

**While a firing runs it can be watched.** Each firing writes an **Event journal** beside its
record, `~/.apogee/sessions/<id>.events.jsonl` — the coalesced Event lines described under
[`apogee headless`](headless.md#the-event-journal--what-a-watcher-reads) — so `/sessions` in a TUI
shows the running firing as a `● live` row, and `⏎` on it (or `apogee --resume <id>`) follows it
live and read-only in [watch mode](sessions.md#watching-a-live-session)
([ADR 0103](../../.capcom/knowledge/decisions/adr-0103.md)). The journal lives exactly as long as
the firing's hold on its record: it is removed after the firing's final save, and one a killed
daemon left behind is swept at the next startup once its lock is free. The record is still the only
thing a firing leaves behind. A journal that cannot be written is said once in the log as
`session journal stopped — <reason>`, and the firing goes on. To watch a daemon that runs under an
account of its own, see [watching another user's sessions](sessions.md#watching-another-users-sessions).

An `auto` firing running with `confine-to-workspace: false` says so too, in the same words an
unconfined interactive launch prints: switching confinement off is the one blanket loosen in the
system, so it is stated rather than assumed remembered. It is said once per daemon start, however
many `auto` schedules fire afterwards — the posture is the host's, and no firing changes it.

A firing whose server does not answer at all — a refused connection, a timeout, a name
that does not resolve — leaves nothing behind: it is refused before the prompt is sent,
so no tokens are spent and no record is written, and the log reports it as a failed
firing naming the endpoint. A server that answers *something* still runs, even when the
answer is an error: a rate limit or a rejected key is the server saying "not now", not
"not here".

Every request a firing sends is timed into `~/.apogee/server-stats.jsonl`, the same file a
session and a headless run append to, so the server pickers' speed summaries count the
daemon's traffic too. `server-stats: off` in `config.yaml` stops it — the file is then
neither written nor read (see [configuration](configuration.md)).

## Which server a schedule talks to

A schedule binds to a server **by name**, out of the `servers:` list in
`~/.apogee/config.yaml` — so the endpoint and its key stay in one file and the schedules
file carries no secrets. Leave `server:` out and the schedule runs on whatever `server:`
in `config.yaml` names as the startup default.

`config.yaml` is read **once**, at startup: changing your servers means restarting the
daemon. The folder the daemon starts in is not the workspace its firings run in, so it starts
on `config.yaml` alone; each firing then layers its own workspace's
[Project config](configuration.md#a-projects-own-config--apogeeconfigyaml) over it, read afresh at
that firing — an edit to a project's file reaches its next firing without a restart, and two
schedules in two repositories never see each other's file. A project file the firing skips, or a
global-only key in it, is one line in the daemon's log the first time, not one per firing. A
firing, like a headless run, reaches the ordinary prompt an
[Allow rule](configuration.md#commands-that-run-without-asking--allow) answers in one case only: a
fenced `auto` firing whose model sends a `terminal` call with `unconfined: true` and a
`justification`, asking to run that one call outside the fence (an
[escalation](configuration.md#one-call-may-leave-the-fence--escalation)). No one is there to
approve it, so the call runs — unfenced — only when an Allow rule, global or adopted in the
firing's workspace, covers its command line; otherwise it is refused and does not run. A rule the
Project config proposes stays proposed, and nothing is said about it. A firing fires the
[Reactions](reactions.md) its workspace's Project config proposes once you have adopted them, under
the rules a project reaction always runs by, and never asks about one: a project reaction still
proposed is skipped, with one line in the log naming it the first time — again only when the set
of skipped reactions changes — and pointing at `apogee project adopt`. No firing contacts an MCP
server, adopted or not, so a reaction whose handler is `mcp:` does nothing, with one log line
saying so — except an `mcp:` `gate:`, which stays armed and refuses every call it gates. `schedules.yaml` is the
only file the daemon watches. The seven Floor guards are on for every firing, exactly as they are
in a session.

The daemon **never loads a model**. On a server llama-launcher fronts, `model:` would be
a request to *load* that model, so it is refused there — drop the key and the firing
sends to whatever that server is already serving. If nothing is serving, the firing
fails visibly in its own record and the next cycle behaves normally.

## Starting and stopping

`apogee daemon` takes one flag, `--config <dir>`: the apogee home to read (default `~/.apogee`,
or the one `APOGEE_CONFIG` names). Everything else comes from `config.yaml` and
`schedules.yaml`.

Only one daemon may run per apogee home. An advisory OS lock on
`~/.apogee/daemon/schedules.lock` is held for the process's lifetime and a second daemon
refuses to start, because two daemons over one schedules file would double-fire every
entry in it; the kernel drops the lock with the process, so a crash leaves no stale
state to clean up.

The first `SIGTERM` or `Ctrl-C` stops the clock and gives a firing already in flight up
to `shutdown-grace` (10m by default) to finish; a second one cancels it immediately, and
whatever the run completed is still saved. Either way the daemon exits `0`.

A daemon that refuses to start — another daemon holds the lock, the configuration does
not resolve, or `schedules.yaml` is invalid when it starts — prints why on stderr and
exits `1`, with nothing scheduled: fix the cause and start it again. A supervisor that
restarts on failure meets the same refusal on every restart until the cause is fixed.

A daemon that does start says once on stderr, never in its log, what an interactive session would
offer to fix in `config.yaml`: an `api-key:` stored in plain text (unless the entry carries
`plaintext-key-ok: true`) and a retired `sub-agents: true` flag. The daemon never prompts, so
these are notices only — the same ones `apogee headless` prints, described in
[configuration](configuration.md). It also says once on stderr what the confinement backend cannot
fence for an `auto` firing — `apogee: auto mode fences terminal commands, but <backend> cannot
fence:` with one line per write-class access, such as `connect(2) AF_UNIX` (see
[`apogee probe`](probe.md)). A second daemon refused by the lock prints none of these.

```console
$ apogee daemon
2026-08-22T21:00:00+02:00 created   nightly-audit — on the clock
2026-08-22T21:00:00+02:00 watching /home/you/.apogee/daemon/schedules.yaml — 1 schedule on the clock
2026-08-23T21:00:00+02:00 fired     nightly-audit — /code-review internal/tui
2026-08-23T21:07:41+02:00 completed nightly-audit in 7m41s — 9 turns, 0 denied, 41k tokens, 2 sub-agents, saved as 20260823-210000-3b7d
```

The completed line names what the run cost after the counts: the tokens the whole firing spent —
its own plus every sub-agent's — and how many runs it delegated. Each is dropped when it is zero,
so a firing that delegated nothing, or one whose server reports no usage, logs the counts alone.

A firing whose final turn the engine **abandoned** logs `faulted` in place of `completed` and
names the reason ahead of the counts — `faulted   nightly-audit in 7m41s — final turn abandoned
(upstream returned an empty reply); 9 turns, 0 denied, 41k tokens, saved as 20260823-210000-3b7d`. It is
saved like any other firing, and the record holds what the run last said rather than an answer to
its prompt. The daemon keeps running and still exits `0`; only `apogee headless` turns that into
an exit code (`3`).

A firing bound to a `servers:` entry with a `fallback:` list survives that server failing mid-run
(see [configuration](configuration.md)). When the run moves to a fallback, the log says so the
moment it happens, one line per switch: `switched  nightly-audit — apogee: primary failed
(connection refused); continuing on backup (backup-model) after waiting 2m0s`. A switch of the
sub-agents server's seat is marked `nightly-audit (sub-agents)`. The saved record names the model
the run finished on — the fallback's after a session switch, never after a sub-agents one — and
resuming it starts on the entry's configured server again, not on the fallback.

A firing whose server is still loading its model waits the load out (see
[configuration](configuration.md#moving-to-another-server-when-one-fails--fallback)), and the log
says so as each model call starts waiting: `loading   nightly-audit — workstation is still loading
its model (HTTP 503) — waiting up to 10m`.

A firing's file-changing tool call waits on the undo snapshot taken before it runs. When that
snapshot takes more than a moment the log says so — `snapshot  nightly-audit — taking the undo
snapshot of the workspace`, then `snapshot  nightly-audit — undo snapshot taken (3.2s)` — and a
snapshot that leaves out files over 64 MiB names them once per session per file: `snapshot
nightly-audit — the undo snapshot leaves out 1 file over 64 MiB: data/dump.sql`.

## Running the daemon as a service — `apogee daemon install`

`apogee daemon install` writes the unit that makes this host run `apogee daemon` for
you, then prints the one command that activates it. It never runs that command itself:
putting a standing process on a machine is the machine owner's sentence to type, and a
generated unit is worth reading before it is trusted.

| OS | What is written | Activate it with |
|---|---|---|
| Linux | a systemd **user** unit, `~/.config/systemd/user/apogee-daemon.service` | `systemctl --user enable --now apogee-daemon` |
| macOS | a launchd agent, `~/Library/LaunchAgents/com.airiclenz.apogee.daemon.plist` | `launchctl load -w <that path>` |
| Windows | a Task Scheduler definition, `~/.apogee/daemon/apogee-daemon-task.xml` | `schtasks /create /tn "apogee-daemon" /xml "<that path>"` |

The unit names the absolute path of the apogee binary that generated it and derives the
supervisor's stop timeout — how long it waits before it kills — from `shutdown-grace` (grace + 30s), so the supervisor
never kills a firing the daemon is still letting finish. Re-run `apogee daemon install`
after changing `shutdown-grace` or moving the binary: it regenerates the file and says
whether anything changed. `--config` is the only apogee home a unit records — a home set
through `APOGEE_CONFIG` is the shell's, not the supervisor's, so pass it as a flag here
if the daemon should use it.

