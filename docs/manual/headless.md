# apogee headless — run one prompt unattended from scripts and CI

This page covers `apogee headless`: its flags and exit codes, the stderr narration and summary,
the run budgets, `apogee undo` for putting a run back, and the `--format json` Event lines — the
JSONL contract a script, CI job or watcher reads.

`apogee headless` runs a single prompt to completion with nobody watching and prints
the answer to stdout. By default it runs in read-only `plan` mode; pass `--mode auto` to let it
edit files and run commands inside the OS confinement fence (see
[Choosing the server and mode](#choosing-the-server-and-mode)). It is the same unattended run a
`/schedule` firing performs, over the same shared runner — the second front-end onto the engine
rather than a second agent.

```console
$ apogee headless "list the exported types in apogee.go, one per line"
Agent
Config
...
session: 20260805-141233-7f2a · turns: 3 · denied: 0
```

The prompt is the single **quoted** argument; with no argument the whole of stdin is
the prompt, so `cat task.md | apogee headless` works too. Empty from both is a usage
error, and so is a stdin prompt over 16 MiB: the run does not start (exit 2), and the
refusal names the cap. `@path` tokens in the prompt are **file references** — bare or quoted
(`@"a b.md"`) — read from the workspace and attached to the message as in a session. A
missing or unreadable ref is skipped and the run goes on with the rest: the engine reports it
as an error event, which under `--format text` nothing prints — the live narration carries no
error line — and under `--format json` arrives as an `error` line; the saved record keeps it
either way. `/id` tokens are
**skill references** on the same terms: a token naming a skill in this run's catalog
attaches that skill's instructions to the message exactly as typing it into a session
would, and any other slash word — a path, a typo — stays plain text. A `SKILL.md` that
failed to load is named on stderr before the model is asked anything, with the reason and
the file to fix, in the same words `/skills` uses in a session.

`--recipe <id>` runs a **recipe** skill — one whose header declares the stages the engine
runs as a workflow, like the shipped `audit` — instead of a prompt: `apogee headless
--recipe audit internal/`. The argument, when given, is the text the recipe's inputs bind
from, in order or as `key=value`; with none the text is empty, which suits a recipe whose
inputs are all optional, and stdin is never read. The workflow runs to its end before the
model is asked anything (never in the background), then the model answers over its result
lines exactly as it would after `/<id>` in a session. Nobody is there to ask, so a required
input the text leaves unbound refuses the run before anything is sent — `missing input:
<name>`, exit `2` — and every `ask` stage takes its declared default, which its result line
records as `(default taken: no one to ask)`. Under `--format json` the workflow's progress
arrives as `workflow_phase` lines. A workflow that could not run, was stopped, failed, or
ended with every item blocked exits `1` whatever the model then said. The items are the ones the
workflow's finish note counts — its fan-out items, each on the receipt its latest round ended on;
a verify or merge receipt is not an item.

Nothing a headless run (or a [`daemon`](daemon.md) firing) starts goes to the background: with no
conversation to go on, the model's `fan_out` and `sub_agent` calls always block until their work
ends, neither shows its `background` switch, and the `workflow` tool is not offered, whatever the
roster lifts — see [Background workflows](workflows.md#background-workflows).

## Choosing the server and mode

`--endpoint`, `--model`, `--server`, `--bypass`, `--workspace` and `--config` resolve exactly as a
session's do — flag over `APOGEE_*` environment over `config.yaml`, with the workspace's
[Project config](configuration.md#a-projects-own-config--apogeeconfigyaml) layered over that file
for the keys a project may set — so the run has the
shape a session on this host would have; which listed entry it starts on comes from
`--server`, `APOGEE_SERVER` or the `server:` key, in that order, with `--endpoint`
overriding all three.
Nobody is there to answer a picker, so a run those sources leave with no server to start
on is refused before anything is composed — the config file and the fix named, exit `2`.
A run whose server is **not there at all** — the dial refused, the name unresolvable, the
connection timed out — is refused the same way, before the prompt is sent: `cannot send —
server offline (<endpoint>)`, exit `2`, no record written and no tokens spent. A server that
answers anything at all still runs: a rate-limited or unreadable model list is not a dead
server, and an endpoint that serves completions without advertising a list never was one.
A run whose bound entry has no context window — the server did not advertise one and no
`context-window:` pins it — says so once on stderr, `context window unknown — apogee
bounds each request by a conservative assumption and the Budget is inactive; set context-window:
in config.yaml` (for a model the server does not list, the same fact rides the not-advertised
notice as a clause), and runs on with the Budget inactive and every request held to that
assumption.
The run is saved to
`~/.apogee/sessions` and shows up in `/sessions` like any other — while it runs, as a `● live` row
you can [watch](#the-event-journal--what-a-watcher-reads); `--no-save` runs it and
records nothing — no session record, no Event journal, and no undo snapshot store either, since a store filed
under a record nothing keeps is one `apogee undo` could never reach: run on such a run's id, it
finds neither a record nor an undo index and answers with its unknown-id message,
`no session <id> under <home> — check the id, or pass --config / APOGEE_CONFIG for the home the run used`.
Either way the startup sweep still applies whatever bound the `sessions:`
block names — `--no-save` drops this run's own record, not the retention policy, so a host
driven only headlessly still keeps its store within `max-age` / `max-count`.

`--mode` takes `plan` (the default — read-only, except for the run's own scratch directory,
where a `--recipe`'s script stages run sandboxed into their workflow folder)
or `auto` — the two modes that never need a human. `--mode ask-before` and `--mode allow-edits` are refused, and so is `auto` on a host whose
confinement backend cannot fence the filesystem: there the interactive fallback is
approval, and an unattended run has nobody to approve (see
[Auto mode's blast radius](configuration.md#auto-modes-blast-radius)). The two modes that
need a human are not treated alike when they come from `APOGEE_MODE` or the `mode:` key
rather than the flag: `ask-before` from either — the interactive ladder's own default, which
a host that never spelled a mode out would otherwise carry — is silently replaced by `plan`,
while `allow-edits` from either is refused exactly as the flag is. An `auto` run that starts says
on stderr what its fence leaves open: the same `apogee: auto mode fences terminal commands, but
<backend> cannot fence:` notice an interactive Auto start gives, one line per write-class access
the backend discloses (`connect(2) AF_UNIX`, a same-user socket service that can run commands
outside the fence; `truncate(2)` on an older kernel; `mach-lookup` on macOS — see
[`apogee probe`](probe.md)), and, under `confine-to-workspace: false`, the unconfined-Auto
warning. Neither stops the run. Whatever the mode, every gated
action is refused rather than parked — the refusals are the `denied:` count — `ask_user`
and `present_document` are not registered, and no MCP server is contacted. An
[Allow rule](configuration.md#commands-that-run-without-asking--allow) answers an ordinary prompt.
`plan` never reaches one, and a fenced `auto` reaches one only when the model asks to run a
`terminal` call outside the fence (`unconfined: true` — an
[escalation](configuration.md#one-call-may-leave-the-fence--escalation)): a rule — global or
adopted — that covers the command line answers it, and the call runs unfenced; with no covering
rule it is refused like every other gated action. A rule the Project config proposes is never asked
about: it stays proposed until you answer it in a
session or with `apogee project adopt`. The same holds for the Project config's
[Reactions](reactions.md): the run fires the ones you adopted, under the rules a project reaction
always runs by, and skips any still proposed, saying so in one stderr line before the run —
``apogee: project config <path> proposes reaction `fmt`; this run skips it until it is adopted —
answer with `apogee project adopt` in that project``. Its MCP servers, adopted or not, are never
contacted, like every other. So a reaction whose handler is `mcp:` does nothing here, with one
stderr line saying so — except an `mcp:` `gate:`, which stays armed and refuses every call it gates
([Calling an MCP tool](reactions.md#calling-an-mcp-tool)).

## What goes to stdout and stderr

Under the default `--format text`, only the model's answer goes to **stdout**, once, when
the run is done; everything else — resolution notices, the live narration below, and the
one-line summary — goes to **stderr**, so a pipeline reads the text and nothing else.
`--format json` replaces that stdout wholesale with the machine-readable
Event lines; the section at the foot of this page is their contract, and everything said
about stderr here holds under both formats bar the lines that section names as
suppressed.

While the run works, stderr **narrates it live**, one line per event as it happens, so a
ten-minute run never looks hung: `→ <tool> <summary>` when the model calls a tool — the
summary is the call's first string argument, the path or the command, clipped to one
line — then `← <tool> ok` or `← <tool> error: <first line of the failure>` when its result
comes back, and `sub-agent <name>: started` / `finished` as each delegation crosses those
boundaries — a delegation your cancel reaches prints `finished` like any other — named as
the delegating call named it (or as apogee named it while it ran, the moment that name lands).
A delegation's own calls are not narrated — its `sub-agent` lines stand in for them. A
pruning pass mid-run prints `pruned N tool results (~T tokens)` in the same stream, at every
depth, and a model reply that ended successfully but skipped stream chunks it could not decode
prints `the reply dropped N malformed stream chunks — text may be missing`, at every depth too.
A reply apogee ended because it only reasoned past its model's limit prints
`reasoning cut off after about N tokens with nothing shown — asking again with reasoning off`,
again at every depth.
An `@file` or attached skill that entered the conversation clipped to its bound prints
`<ref> clipped to N tokens — read_file ranges for the rest` (or, when its share of the
context window bound it, `<ref> clipped to N tokens (its share of the context window) —
read_file ranges for the rest`) in the same stream. A server that fails mid-run and moves the
run to one of its entry's
[fallback servers](configuration.md#moving-to-another-server-when-one-fails--fallback) prints
`apogee: <server> failed (<fault>); continuing on <fallback> (<model>) after waiting <time>`
once, however many agents shared that server. A model call that finds its server still loading
its model, and waits the load out, prints
`<server> is still loading its model (HTTP 503) — waiting up to 10m` (`this server …` where no
`servers:` entry names it) once, as the wait starts, at every depth. A file-changing tool call
whose [undo snapshot](commands.md#undoing-the-agents-file-writes--undo-and-redo) takes more than
a moment prints `taking the undo snapshot of the workspace` while it waits and
`undo snapshot taken (<time>)` once it is done, and a snapshot that leaves out files too large to
keep a copy of names them, once per session per file:
`the undo snapshot leaves out N files over 64 MiB: <the first five, sorted> and M more`. These
print at every depth too.
None of this is the run's outcome: the block described next is still composed after
the run, from what it reported, in the wording and order it has always had.

Where the workspace carries context files, that
stderr stream opens with what they contributed: one `context:` line naming every file that
loaded and its size, one `context: <name> unreadable — <reason>` line per file that is present
but could not be read, and — when the standing system content has outgrown its share of the
Budget — the advisory line that says so. Those lines print even for a run that never started,
because the files were read before the refusal; a workspace carrying none of the configured
names prints none of them. A run that delegated
adds one stderr line per sub-agent run just ahead of that summary —
`sub-agent: 12k/32k · <the name it was given, else the task>`, in the order the runs
finished — because
each child fills a context window of its own that the run's own figures say nothing
about; a run that delegated nothing prints none. That name is the one the delegating
call supplied, else the short one apogee generated for an unnamed run while it worked
(the `auto-title:` switch, on by default), else the delegated task's first line. A
delegation that ran on a model other than the run's own adds a trailing `· <model>` column
naming it; one on the same model adds nothing.
Beside those, and on the same terms,
comes what the run **spent**: `usage: calls 3 · prompt 18k · completion 1k · total 19k`
for the run itself and one such line per delegated run (labelled the same way), counting
every model call the agent made — the compaction folds included, which no context reading
shows. They are the addends and never a sum: an agent that made no call prints no line.
A server that reports how much of a prompt it answered from its own prefix cache adds a
`· cached 12k` column to that agent's line — a subset of the prompt count, never a
replacement for it; a server that says nothing about caching leaves the column off rather
than printing a zero that would read as a cache miss.
When any of that agent's calls ran on a server with a `price:`, the line also carries what
those calls cost in the configured `currency:` — `· spend 0.42 USD`, led by `≥ ` when some of
the agent's calls ran on an unpriced server, so the amount covers only part of them. An agent
with no priced call has no `spend` column: an unpriced call is never shown as free.
Below the usage lines comes what apogee itself put in front of the model at Turn 1, before
the prompt: `context cost: ~812 tokens (prompt 640 · orientation 90 · tool menu 82)` — the
estimate over the standing system content and the tool menu, one column per piece present —
and, once the server has counted the first call, that count leads and the estimate follows:
`context cost: 1234 tokens measured at turn 1 (estimate ~812)`. It is the same report
`run_finished.context_cost` carries under `--format json`; a run that never built a session
prints no such line.
A run that **changed files** says which — on **stderr**, like every other narration in
headless mode, just below the answer: a
`changed — 2 file(s) this run:` header and one indented path per file, in the order the run
first touched each. The list names everything the run's writes touched — files it deleted and
the source side of a move as much as files it created — which is why the header says *changed*
rather than *wrote*. A run that changed nothing prints no such line. The block ends with the
offer — `  undo with: apogee undo <session-id>` — naming the exact command that puts the run's
last exchange back. That line is printed only when there is something behind it: the run changed
files, its record was saved, and the session's snapshots were taken. A run whose undo was the
narrower in-memory one — `undo-snapshots: false`, or no `git` on the host — prints the changed
list and no offer, because nothing outlived the process to revert from.

## Undoing a headless run — `apogee undo`

**`apogee undo <session-id>` puts a run's file changes back — the revert the `undo with:` line
offers — from any directory and long after the run.** It is
the same two steps as `/undo` inside a session: `apogee undo <session-id>` previews, listing
every recorded path with what the revert would do to it — *restore*, *delete*, or *skip* with
the reason — and closes with the exact line that applies it,
`apogee undo <session-id> confirm <generation>`, where the generation is the journal's stamp at
the moment of the preview. Run that line and it applies exactly that step and reports what it
did. The stamp is required — a bare `confirm` answers `preview first: apogee undo <id>, then
run the line it prints` — and it is what ties the confirm to the listing you read: a journal
that has moved since (another exchange recorded, an earlier confirm applied) refuses the stale
stamp, touches nothing and prints the fresh preview with the line that now applies. Run it
again to walk further back; each `confirm` takes one more exchange. A file that no longer holds
what the agent left is skipped rather than overwritten, so your own edits since the run are
safe. The verb holds the session for its run, so a session that is open in a live apogee is
refused with `session <id> is open in another apogee (pid N) — fork it to work alongside` (the
pid omitted when it is not known) rather than rewritten under it — and so is a headless or daemon
run still in flight, which holds its session the same way until it finishes. There
is no `--workspace` flag and it is refused as unknown: the tree the revert belongs to is
recorded in the session's own snapshot index, and a workspace given on the command line could
only disagree with it. An empty answer names its cause, and each is an error (exit non-zero),
since a revert was asked for and none was made. A session recorded without snapshots
(`undo-snapshots: false`, or no `git` when it ran) has nothing to revert here and answers
`session <id> was recorded without undo snapshots (undo-snapshots off, or no git when it ran) —
nothing under <home>/snapshots`, `<home>` being the apogee home the verb read — the one `--config`
or `APOGEE_CONFIG` chooses (default `~/.apogee`), which must be the home the run used. An id with
no session under that home answers `no session <id> under <home> — check the id, or pass --config
/ APOGEE_CONFIG for the home the run used`, and a journal already walked back to its start (or a
run that wrote nothing) answers `session <id>: nothing to undo — no agent file writes are recorded
for this session`. The full account of what undo covers is on the
[commands page](commands.md#undoing-the-agents-file-writes--undo-and-redo).

## Exit codes

The exit status says which kind of thing happened:

| Exit | Means |
|---|---|
| `0` | the run completed |
| `1` | the run started — at least one Turn was driven — and failed: a model or tool error, cancellation (Ctrl-C), a record that would not save, a `--recipe` workflow that did not run, was stopped, failed or blocked on every fan-out item |
| `2` | the run never started — nothing was sent and nothing saved: a usage mistake (an unknown flag, a second argument, an empty prompt, an unknown `--format`, a recipe input left unbound), a configuration that would not load or left no server to start on, a refused mode (`ask-before` or `allow-edits`, or `auto` on a host that cannot confine it), an engine that would not construct or a model that would not bind, a server that did not answer at all |
| `3` | the run started and reached its boundary, but its final turn was abandoned (a model or upstream fault the loop could not recover) — stdout holds the run's last text, not an answer; the record is saved. A final reply cut off at its output cap after only an opening line, and cut off again on its one re-send, is such a fault; under `--format json` its `message` line is still written, ahead of the `error` line. So is an answer cut off there whose [one continuation](#a-reply-cut-off-at-its-output-cap) was cut off too, or failed for another reason: stdout holds what arrived |
| `4` | the run started and was stopped between Turns at its `--max-turns` or `--max-wall-time` budget — every finished Turn stands and the record is saved. A run whose answer was cut off and whose budget left no room to [continue it](#a-reply-cut-off-at-its-output-cap) ends here too |

A run whose final turn was **abandoned** also says so on the one-line stderr summary — the stats
segment ends `· faulted` — so the one line a script greps reports it even where the exit
status is not read. A run whose last reply was **cut off** at its output cap ends that segment
`· cut off`, after `· faulted` when it is both.

## A reply cut off at its output cap

Every reply is bounded ([`max-output-tokens:`](configuration.md#the-context-window-and-the-reply-stream)), and an answer that
runs into that ceiling stops mid-sentence. In a session you would ask for the rest. A headless run
has nobody to ask, so it does that itself, **once**: when its final reply was cut off there, it
sends one more user message —

> Your last reply was cut off at the output limit. Continue from where it stopped; do not repeat it.

— and goes on until the model is done. Both parts are the answer: stdout prints them in order, with
a line break between them unless the reply already had whitespace there. This is on for every
headless run, `--bypass`, `--recipe` and `--no-save` ones included, and no key or flag turns it off.

- **When it does not happen.** Only an answer is continued, and only on a run nothing else ended: a
  run that faulted, was cancelled or was stopped by a budget ends as it did before. The re-send of
  a reply that got only [as far as an opening line](configuration.md#the-context-window-and-the-reply-stream) is a different
  thing and stays as it is — cut off twice, that run is faulted and is not continued on top.
- **Cut off again.** There is no second continuation. The run exits `3`, the error naming the cap
  and `max-output-tokens:`, with both parts printed and the record saved.
- **Budgets** cover the whole run: the continuation's Turns count on from the ones before it, and
  the clock keeps running. With no room left for another Turn nothing is sent, and the run ends on
  its budget, exit `4`, its reply still cut off.
- **The record** holds the extra message as a user message, so a resumed session shows what was
  asked and `/sessions` counts two.
- **Undo** treats the run as one step: the `apogee undo` line it prints takes back what was written
  before and after the cut together.
- **Reactions** see two exchanges, because there are two: `exchange-finished` and the other
  exchange- and turn-level moments fire again for the continuation. When the continuation is cut
  off too, the `error` notice carries the fault; that exchange's own `exchange-finished` does not
  say `faulted`, since the model did finish its turn.

Only `apogee headless` continues a reply by itself. An `apogee daemon` firing and a run `/schedule`
raises end on the cut reply, as they always did, and a delegate's cut-off report is the
delegation's failure. In a session a note under the reply
[tells you](configuration.md#the-context-window-and-the-reply-stream) instead.

## Run budgets — `--max-turns` and `--max-wall-time`

A run nobody watches can be bounded. `--max-turns 20` stops it once it has taken 20 Turns, and
`--max-wall-time 90m` once it has run for 90 minutes of wall-clock time (any Go duration: `45s`,
`2h`). Both are opt-in — unset, or `0`, sets no budget — and each also comes from
`APOGEE_HEADLESS_MAX_TURNS` / `APOGEE_HEADLESS_MAX_WALL_TIME` or the `headless-max-turns:` /
`headless-max-wall-time:` keys, flag over environment over file
([Headless run budgets](configuration.md#headless-run-budgets)). A negative or malformed value is
refused before the run starts, exit `2`.

Each budget is checked only **between Turns**: a Turn that has started always finishes and nothing
it did is rolled back, so an outer supervisor's kill stays the backstop for one overlong Turn. A
run past either budget stops at that Turn boundary, saves its record, prints what it has so far as
any run does, and ends with one stderr line naming the budget and its limit —
`apogee: run stopped at its max-turns budget (20) (partial run saved as <id>)`, the wall-time
limit written as a Go duration (`1h30m0s`), and without the saved clause under `--no-save` —
then exits `4`. Under `--format json` the closing frame carries `exit_code: 4` and the
[`budget_stop`](#the-opening-and-closing-lines--run_started-and-run_finished) member. A run whose
final Turn ends the Exchange inside the budget is an ordinary completion, exit `0`, even when that
Turn reached the limit exactly — unless its reply was [cut off](#a-reply-cut-off-at-its-output-cap)
and the limit leaves no room to continue it; and a run whose final Turn was abandoned exits `3` whatever budget it also reached. Only `apogee headless` reads
these budgets: the TUI, `apogee daemon` and the runs `/schedule` raises are never bounded by them.

## Machine-readable output — `--format json`

`--format` decides what **stdout** carries, and nothing else about the run: `text` is the default
and is exactly the output described above, byte for byte. `--format json` replaces that stdout with
the **Event lines** — the engine's own event stream rendered one JSON object per line, JSONL, no
answer and no prose among them. stderr keeps every notice, warning and summary it prints under
`text`, with one exception: the prune, malformed-chunk, reasoning-cut and reference-clip notices
and the live narration go quiet, because the `prune`, `malformed_chunks`, `reasoning_cut`,
`ref_clipped`, `tool_call`, `tool_result` and `sub_agent_phase` lines on stdout already carry the
same facts. The
contract is
[ADR 0075](../../.capcom/knowledge/decisions/adr-0075.md).

```json
{"event":"tool_call","v":2,"seq":3,"time":"2026-09-07T14:12:33.884201Z","session":"20260907-141233-7f2a","turn":0,"depth":0,"call_id":null,"run_id":null,"data":{"call":{"id":"call_1","tool":"read_file","arguments":{"path":"a.txt"}},"resolved_path":"","spawn_run_id":""}}
```

### The envelope

Every line is that same envelope — ten members, the variant's own content nested under `data`
rather than flattened beside it:

| Member | What it carries |
|---|---|
| `event` | the line kind: one of the thirty-three names below |
| `v` | the contract version — `2` today, on **every** line |
| `seq` | 1-based, counting every line the run wrote, the two frames included |
| `time` | RFC3339Nano, stamped as the line is written |
| `session` | the run's session id, `null` on a line written before the run had one |
| `turn` | the Turn the event belongs to, `null` on the frames |
| `depth` | `0` for the run itself, `1` and deeper for a delegated run, `null` on the frames |
| `call_id` | the id of the `sub_agent` call that spawned the emitting agent, `null` when there is none. It is the model's or the server's id and may repeat — two delegations of one fan-out can share it — so it names a call, never a run |
| `run_id` | the delegated run the event came from: an id apogee mints once per delegation, unique however the call ids repeat, `null` at depth `0`, on the frames and on a delegated event recorded without one. This is the key that tells two sub-agents' lines apart |
| `data` | the kind's own members, snake_case, an object on every line |

Every member is **always present**, and is `null` where the line has no value for it, so a consumer
never has to test for a missing key. `depth` is what separates the run's own events from a
sub-agent's: the lines carry every depth, not just the top. `run_id` is what separates one
sub-agent from another, and the parent's `tool_call` and `tool_result` for a delegation carry the
same id as `data.spawn_run_id` (`""` on any other call), which is how a delegated run is paired with
the call that spawned it.

### The thirty-three line kinds

Thirty-one of them are events, and the two frames are not. All but `mcp_server` come from the
engine; that one comes from the interactive session's MCP wiring, so `--format json` never carries
it. Nor does it carry `question`, though the engine writes it: a question is put to a human, and a
headless run has nobody to ask. The names are snake_case on
purpose — a [Reaction notice](reactions.md)'s kebab-case name for a neighbouring moment is a *different*
moment, and the case difference is the signal.

| `event` | What it marks |
|---|---|
| `token` | one streamed chunk of the assistant's text |
| `reasoning` | one newly revealed chunk of the model's reasoning channel |
| `stream_reset` | the text streamed so far was discarded — an accumulator starts again here |
| `message` | a completed assistant message. `data.finish_reason` is why the reply ended, in the server's word: `stop`, or `length` for one cut off at its output cap, whose text stops short (`""` when the server gave none) |
| `tool_call` | a tool call the model requested, with its arguments and any resolved path. `data.call.malformed` is `null` for a well-formed call; for one whose arguments were not a JSON object (its `arguments` then read `{}`) it carries `err`, the parse failure's text, and `raw`, the argument text exactly as the model sent it |
| `tool_result` | that call's outcome after execution, with `data.tool` — the tool it ran under, as the pre-tool-exec Reactions left the call — and `data.write_target`, the resolved path the call wrote (the same resolution `tool_call`'s `resolved_path` comes from; `""` for a call that is not a write, and a value that is a *changed* file only together with `is_error: false`). `data.result.summary` is the result's [tool summary](#the-tool-summary) — the structured facts the tool reported beside its prose — or `null` when it reported none. `data.estimated_tokens` is apogee's estimate of the tokens that result's content adds to the emitting agent's context, `0` where it made none |
| `sub_agent_phase` | one delegation crossing a lifecycle boundary; a `finished` carries the delegation's result, a cancelled run's included (a finished child's report, a running one's stopped summary, a queued one's not-started result). `data.result.summary` is that result's [tool summary](#the-tool-summary) — a `delegation_outcome` for a run that started and for one that never did — pre-empted, refused past the fan-out ceiling, or cancelled or stopped while queued, its `unstarted` naming why — or `null`. `data.cancelled` is always `false` — a cancel no longer rolls a delegation back — and stays on the line only so its shape is unchanged. A `started` carries the step cap the delegation runs under as `data.step_cap` (`0` when unbounded) and, as `data.cap_requested`, the `max_steps` its call asked for when that was above the configured cap and clamped to it (`0` otherwise); both are `0` on a `finished`. Both phases carry `data.at`, the moment the delegation crossed the phase (RFC3339Nano; `null` when the event carries none), so a reader computes a run's elapsed time from its `started` and `finished` without a clock of its own |
| `sub_agent_named` | the name a delegated run was given |
| `child_interjection` | input steered into a running delegation, whether it landed, and — as `data.reason` on one that did not — why: `completed`, `capped`, `faulted`, `stopped` or `cancelled` (the child ended that way before the boundary the message waited for — `stopped` is a child a stop found running — the human's stop of that one child while the parent's turn went on, or the cancel of the whole turn; `cancelled` is one that ended cancelled without a stop finding it running) or `refused` (the child refused it at the boundary, or never ran); `""` on a landed message. The set is open: read an unknown value as `completed`. `data.input` is the message: `text`, `file_refs`, `skill_ids`, `images` (name, media type and size — never the bytes), `recipe` — the recipe launch it carries (`skill_id`, `text`, `background`) or `null` — and `recipe_inputs`, the launch's inputs already bound, or `null` |
| `approval` | an approval request: its phase, the request, the decision — and, as `data.rules`, the allow rules that answered it when the decision is `allowed-by-rule` (`null` otherwise) |
| `turn` | a Turn boundary, at every depth: its status, whether it faulted, whether it hit the step cap |
| `reaction_fired` | a Reaction acted: an engine builtin (a Floor guard or the context-fill notice) or armed Reaction, at which Moment, and what it did. `data.detail` is optional supporting text, `""` where the reaction set none; for `empty-response-recovery` it names the text that retry sent: `nudge` (the completion-check nudge), `ladder-write` or `ladder-act` (the two [`empty-retry-ladder`](configuration.md#the-ship-off-keys) lines: write the first file, make the next tool call) — on every firing, including the last one, booked after the turn's retries ran out |
| `error` | something failed, named by its source |
| `prune` | the context was pruned: how many results, how many tokens |
| `ref_clipped` | an `@file` or attached skill entered the conversation clipped to its bound: which reference, the bound in tokens, whether the absolute per-reference cap or its share of the window bound it |
| `usage` | one model call's token accounting and the run's cumulative totals; `data.model` is the id the call asked for and `data.served_model` the id the server answered with (empty when it named none). The priced spend rides beside the tokens, every key always present: `data.cost` is this call's amount and `data.priced` whether its server had a `price:` at all, `data.cumulative_cost` and `data.cumulative_unpriced_calls` the emitting agent's running amount and how many of its `cumulative_calls` went unpriced, and `data.currency` the configured `currency:` label — stated only once a call behind those sums was priced, `""` before. Amounts are exact decimals in whole currency units, as on the closing frame; an unpriced call writes `cost` `0` and `priced` `false`. `data.cumulative_priced_calls` counts how many of `cumulative_calls` were priced. `data.maintenance` marks a call that was not a turn's reply — compaction's summary call — and `data.delegate_fold` the one such call that compacted nothing: the fold of a capped sub-agent's conversation into the summary its parent reads. `data.finish_reason` is the reason the server gave for ending that call's reply — `stop`, `length` (the reply ran into its output cap), `tool_calls`, or whatever else the server named — and `""` where it named none |
| `audit` | a tool call's allow/deny decision and its reason |
| `seam_closed` | one in-loop seam finished passing: `data.seam` is its closing notice's name (`post-response-finished`, …) and `data.fired` the reactions that acted there, in order — **opt-in**, absent from the stream unless `--seams` asks for it |
| `upstream_attempt` | one HTTP attempt a model call made against its server, at every depth and for compaction's summary call too — a retried, failed or cancelled attempt is a line of its own: `data.server` (the server entry's name), `data.endpoint` (scheme, host and path only — no credentials, no query), `data.model` (the id the server answered with, else the one asked for), `data.request_id` (shared by every attempt of one call) and `data.index` (0-based within it), the clocks `ttfb_ms` (send → first body byte), `ttft_ms` (send → first model delta), `last_ms` (send → last model delta) and `duration_ms` (send → the attempt's end) in whole milliseconds, `0` where not reached, `data.output_tokens` (`0` when the server reported none), `data.outcome` — `ok`, a fault class (`http_<code>`, `overflow`, `in_band`, `transport`, `idle`, `stream_fault`) or `cancelled` — and `data.finish_reason`, the reason the server gave for ending the reply (`stop`, `length`, `tool_calls`, …) on an `ok` attempt and `""` on any other |
| `workflow_phase` | one workflow — the work a `fan_out` call or a `--recipe` launch hands the engine — crossing a lifecycle boundary: `data.phase` is `started`, `stage_started`, `item_started` (one run of an item began), `item_finished`, `stage_finished`, `waiting` (an `ask` stage's question is out; `data.detail` carries it), then exactly one of `finished`, `stopped` (a cancel ended it; the finished items are kept) or `failed` (`data.detail` says why). `data.workflow` is the workflow's id — its folder under the session's scratch `workflows/` — and `data.name` its name; `data.stage` names the stage on the stage and item phases; an `item_finished` carries the item's label as `data.item`, its 0-based `data.index` in the stage, `data.resumed` (an earlier run of the same workflow had finished it) and `data.receipt` — `status` (`ok`, `partial`, `blocked`), `summary` and `fields`, each field as text. `data.call` is on every phase: the call the workflow's items run under — the `fan_out` call's own id, or the `recipe-…` call a recipe launch stands in for — which every line of an item carries as its envelope's `call_id`. The envelope's `depth`, `call_id` and `run_id` are the agent that runs the workflow; each item's own lines carry its child's. The members that follow describe the workflow's shape, each the zero value (or `null`) on the phases it does not describe: `data.stages` and `data.stage_kinds` (the plan's stage names and each one's kind, on `started`), `data.items` (a stage's item count, on `stage_started`), `data.round` (the stage's 1-based round, on the stage and item phases) and `data.rounds` (the most rounds a repeated stage can run), `data.outcome` (`done`, `failed`, `stopped` or `skipped`, on `stage_finished`), `data.item_name` (the item's short name), `data.run` (the item child's run id) and `data.attempt` (the 1-based run of the item, on `item_started`), `data.background` (a background workflow, which only an interactive session starts), `data.origin` (`sub_agent` for a background sub-agent's one-item workflow, `""` otherwise), `data.resume` (on a recipe launch's `started`, how to resume it should it stop) and `data.tally` (`ok`, `partial`, `blocked` and `unfinished` item counts, on `finished` and `stopped`; `null` elsewhere) |
| `malformed_chunks` | a model reply that still ended successfully skipped stream chunks it could not decode: `data.count` is how many. The reply was used as delivered, but text or a tool call those chunks carried may be missing from it. A reply that faulted names the count in its `error` line instead and writes no `malformed_chunks` line |
| `sub_agent_group` | a reply's group of two or more delegations, announced before the first of them is prepared: `data.size` is how many will run and `data.width` the pool width they run at (`1` when they run one at a time). The envelope is the agent whose reply holds the group |
| `context_estimate` | apogee's estimate of the emitting agent's context fill after a tool result joined its conversation, written after that result's `tool_result` line at the same depth: `data.tokens` is the last `usage` reading at that depth (its prompt plus completion tokens, a `maintenance` reading skipped) plus the estimated tokens of everything appended since — where the reply the result answers reported no usage, apogee's own estimate of the whole context — and `data.calibrated` whether the estimate had yet been calibrated against a real reading (`false` means it rests on a rough characters-per-token default). It is an estimate, never a reading: the next `usage` line at the same depth supersedes it, and it adds nothing to the cumulative totals |
| `upstream_switched` | a server failed and its seat moved to a fallback server named in that `servers:` entry's `fallback:` list, after the entry's `fallback-after:` grace window went by without the server recovering: `data.from_server` and `data.from_model` name the entry and model the seat was on, `data.to_server` and `data.to_model` the fallback it continues on, `data.fault` the fault that triggered the switch, `data.waited_ms` how long the grace window ran first, in whole milliseconds, and `data.seat` which seat moved — `session` (the session's own server, whether the top-level agent or a sub-agent sharing it hit the fault) or `sub-agents` (the server the `sub-agents-server:` setting routes delegations to). A seat switches once and never moves back by itself |
| `task_list` | the emitting agent's task list as a successful `task_list` tool call left it, written after that call's `context_estimate` line at the same depth: `data.items` is the whole list in the model's order — each row's `text` and whether it is `done` — and `[]` for a list the call cleared. Each call replaces the whole list, so a reader replaces its copy rather than merging. Every agent keeps its own list, so a sub-agent's line carries its own `depth` and `run_id` and its own list, never its parent's. Clearing the conversation and resuming a session write no `task_list` line |
| `context_cost` | the emitting agent's standing context cost at the end of each Turn, written right after that Turn's `turn` line at the same depth: `data` is the shape `run_finished.context_cost` carries — `rows` (one `{name, bytes, tokens}` per piece of the standing system content and the tool menu, in wire order, `[]` for an agent that seeds nothing), the total `bytes`, the token estimate `tokens` over that total, and `calibrated`. It is an estimate, never a reading, and adds nothing to the cumulative totals: subtracting its `tokens` from the latest context fill at the same depth leaves what the conversation history holds. Every agent reports its own, so a sub-agent's line carries its own `depth` and `run_id` |
| `mcp_server` | one MCP server's connection changed: `data.server` names it, `data.transport` is its transport (`stdio`, `sse`, …) and `data.project` says whether it came from the project config. `data.phase` is `dialling` when a connection attempt starts, `connected` when it succeeds (`data.tools` is the server's tool count), `failed` when it does not (`data.cause` is the error text, and `data.kept` is `true` when an earlier connection still serves and its tools stay available), and `disconnected` when a live connection ended (`data.reason` is `removed` for a server taken out of the config, `denied` for one whose endpoint a `url-safety:` change now refuses, `lost` for one whose connection ended on its own — the server exited or crashed, or the connection dropped or broke — with `data.cause` saying why; a lost server is never reconnected on its own, and a `streamable-http` server without a standalone stream is noticed lost only on its next call). A reconnect is `dialling` then `connected` or `failed`, with no `disconnected` between. The envelope's `turn`, `depth`, `call_id` and `run_id` are always zero or `""`: a server belongs to the session, not to an agent. Only the interactive session's [Event journal](#the-event-journal--what-a-watcher-reads) writes this kind; the server name, transport and cause are untrusted text |
| `upstream_loading` | a model call found its server still loading its model — the HTTP 503 `Loading model` reply llama-server sends while it loads — and is waiting the load out rather than failing (see [configuration](configuration.md#moving-to-another-server-when-one-fails--fallback)): `data.server` names the `servers:` entry, `""` when none names it, and `data.model` the model the call asked for. One line per model call, written as its wait starts, at every depth and for a compaction summary's call as well as a Turn's. A Turn's call on an entry that names a `fallback:` list never waits, so it writes none; a compaction summary's call waits there too, and writes one |
| `question` | a question was put to the human and is waiting on the answer — the model's `ask_user` call, a recipe's prompt for a required input its launch text left unbound, or a workflow's `ask` stage: `data.question` is its text, `data.choices` the answers offered beside the free-text box (always an array, `[]` for a free-text question) and `data.multi_select` whether several may be picked. Written before the answer, the way an `approval` line's requested phase is; the answer is the asking call's own result. A background workflow's question carries the Turn that launched the workflow. Only a run that can ask — an interactive session's [Event journal](#the-event-journal--what-a-watcher-reads), or an embedder that configures an Asker — writes this kind; the question text is untrusted text |
| `snapshot` | the undo snapshot a file-changing call waits on before it runs (see [`/undo`](commands.md#undoing-the-agents-file-writes--undo-and-redo)): `data.tool_call_id` names the pending call and `data.phase` says what happened. `capturing` means the capture is still running after a short grace — a delay before anything is said, never a time limit — so a capture that finishes quickly writes no line; `captured` follows it once that capture finished and succeeded, with `data.took_ms` how long it ran (`0` on every other phase); a cancelled or failed capture writes no `captured`. `skipped` means the capture left out files larger than `data.bound_bytes` (64 MiB), which undo cannot restore: `data.paths` names the ones newly left out this session, each named once, and is `[]` on every other phase. Observation only: nothing in it reaches the model. The paths are workspace file names — untrusted text |
| `reasoning_cut` | a reply had only reasoned, with no visible text, when its reasoning reached the model's limit, so apogee ended it and asks again with reasoning off: `data.tokens` is apogee's own estimate of the reasoning streamed so far (not the server's count), `data.chars` the same reasoning in bytes, and `data.limit` the limit in tokens it reached. The `stream_reset` that discards the cut reply follows it. The cut request writes no `usage` line, so its tokens are in no total, and its `upstream_attempt` line reads `data.outcome` `cancelled` |
| `run_started` | the opening frame — not an event |
| `run_finished` | the closing frame — not an event |

One thing the engine reports is never written here: the Inspector's raw provider protocol, kept
off because putting a wire format on a documented stdout contract would make it a public surface.

### The tool summary

A tool result's `summary` is an object whose `kind` names what the tool reported, followed by that
kind's facts — or `null` when the tool reported nothing structured, which is always the case for an
embedder's own tool. Like every enum here, `kind` is an open set.

| `kind` | Tool | Facts |
|---|---|---|
| `read_span` | `read_file` | `start` and `end`, the 1-based inclusive lines returned; `total`, the file's line count; `locate`, the locate term (`""` when none was asked for); `located_on`, the lines it was found on across the whole file (`null` when there are none — a set `locate` with none matched nothing) |
| `listed_entries` | `list_dir` | `total` entries in the directory; `skipped`, the pagination offset before the first one shown |
| `matched_lines` | `grep` | `total` matching lines, `0` included |
| `diff_stat` | `view_diff` | `added` and `removed` lines |
| `changed_files` | `git_status` | `staged`, `unstaged` and `untracked` path counts, full even where the printed list was capped |
| `edit_regions` | the writing tools | `regions`, in file order: each with `before_start` and `after_start` (1-based, leading context included) and the `leading`, `removed`, `inserted` and `trailing` lines |
| `search_hits` | `web_search` | `count` of results |
| `fetched_body` | `web_fetch`, `http_request` | `status`, the status text the result's first line names (`200 OK`); `truncated`, whether the body hit the response cap |
| `delegation_outcome` | `sub_agent` | `bound` (`step_cap`, `token_budget`, `time_limit`, or `""` when no bound stopped the run), `stopped_by_user`, `has_no_report` and `steered_messages`; `unstarted`, why the delegation never started — `skipped` (pre-empted), `refused` (past the fan-out ceiling), `cancelled` (the turn's cancel reached it while queued) or `stopped_queued` (stopped while queued) — and `""` for a run that started, when the four before it say how it ended (a line from an older apogee may lack the key; read it as `""`) |
| `process_ending` | `terminal`, `python_exec`, and `console_open`, `console_send`, `console_read` and `console_close` on a result that shows a Console's tail | `state` (`running`, `exited` or `killed`); `code`, the exit code the result's exit marker states (`-1` for a killed or timed-out run, `0` when it states none); `timed_out`, a run stopped at its time limit; `denial_stopped`, a run the kill-on-denial watch stopped |

### `--seams` — the seam closures, on request

`--format json --seams` adds the `seam_closed` lines: one per in-loop seam that finished passing,
named by the seam's closing notice — `pre-request-finished`, `post-response-finished`,
`pre-tool-exec-finished`, `post-tool-result-finished` and `history-rewrite-finished` — with the
reactions that acted there under `data.fired`. They are off by default for two reasons. Volume:
the request and response seams close once per streamed Turn and the two tool seams once per tool
call, at every depth, so a run that used tools has more seam lines than tool lines. And the
default stream is what [ADR 0076](../../.capcom/knowledge/decisions/adr-0076.md)
A5 promised: the seam closures are sink-only there, so a consumer that never asked sees exactly
the stream it saw before the kind existed. `--seams` reaches only the Event lines; given without
`--format json` it is a usage error — `apogee headless: --seams needs --format json`, exit `2`,
no run started.

### The opening and closing lines — `run_started` and `run_finished`

`run_started` says what the run was asked to **be**, once every refusal is behind it and before it
has done anything: `session`, `workspace`, `model`, `server`, `mode`, `bypass`, `confined`,
`version` (the full build string `apogee --version` prints, so a stream read back later names the
binary that wrote it).

`run_finished` is the whole outcome: `exit_code`, `turns`, `denied`, `faulted`, `fault`, `error`
(the run's error text, `null` when there was none), `title`, `final_text`, `wrote`,
`context_files`, `context_cost`, `undo_note`, `saved`, `usage`, `sub_agents`,
`turn1_prompt_tokens`, `turn1_cached_prompt_tokens`, `budget_stop` and `cut_off`.

`budget_stop` is `null` unless the run stopped at a budget, when it is
`{"budget":"max-turns"|"max-wall-time","limit":"<value>"}` — the budget that ended the run between
Turns and the limit it was set to, a whole count for `max-turns` and a Go duration (`30m0s`) for
`max-wall-time`.

`cut_off` is always present, and `true` when the run's last reply ended at its output cap, so
`final_text` stops short of its end. It is `false` when [the continuation](#a-reply-cut-off-at-its-output-cap)
completed the answer. The other members say how the run ended: `cut_off` beside `faulted` is a reply
that was cut off and whose continuation did not complete it — cut off as well, or failed for another
reason, which `fault` names; beside a `budget_stop` it is one the budget left no room to finish. The continuation has no
line kind of its own: it shows as a `message` whose `finish_reason` is `length`, the `turn` that
closes that exchange, and then more lines under the next `turn` number.

`usage` and each `sub_agents` entry carry the token counters — `calls`, `prompt_tokens`,
`completion_tokens`, `total_tokens`, `cached_prompt_tokens` — and the priced spend beside them:
`cost`, the amount of that agent's priced calls in whole currency units, exact to the millionth
(`0.0022`, never rounded for display); `currency`, the configured `currency:` label it was priced
in; and `unpriced_calls`, how many of `calls` ran on a server with no `price:`. A non-zero
`unpriced_calls` beside a `cost` means the amount covers only part of that agent's calls. An agent
with no priced call writes `cost` `0` and `currency` `""` — the members are always present.

`context_cost` is what apogee itself put in front of the model at Turn 1, before the prompt — the
standing system content and the tool menu — as `rows` (one `{name, bytes, tokens}` per piece, in
wire order), the total `bytes`, the token estimate `tokens` over that total, and `calibrated`,
which is `false` on a headless run: the estimate is taken once the session is built and before
anything is sent, so it is a `~` number. `turn1_prompt_tokens` and `turn1_cached_prompt_tokens`
are the measured twin — the server's own count for the run's first call, prompt included — and
stay `0` when the run never made one or the server reported no usage. A run refused before its
session existed carries the zero report, `rows` `null`.

The rule is **exactly one `run_finished` on every exit path** but one, the deliberate escape hatch
of a [second Ctrl-C](#a-slow-or-closed-reader-stalls-the-run) — so stdout is never empty for
a consumer to interpret. A run refused before it started writes that frame **alone**, with the exit
code the prose path would have given it; a run cancelled by Ctrl-C writes it too, with exit `1`.

Two members are worth reading together with `apogee undo` above: `session` is present exactly
when the run minted an id — which `--no-save` does as well — and `saved` says whether a record was
actually written. Feed `apogee undo` the id of a run whose `saved` is `false` and there is nothing
behind it: such a run opened no snapshot store, and its `undo_note` says so as `no record kept`.
`undo_note` is otherwise the reason the run's undo was the narrower in-memory one
(`undo-snapshots is off`, `git not found`, …) and empty when the session's snapshots were taken.

`final_text` duplicates the last top-level `message` on purpose. For a run that
[continued a cut-off reply](#a-reply-cut-off-at-its-output-cap) it is both parts joined — that
`message` and the cut one before it — exactly as `--format text` prints them. A consumer reading `message` lines
needs no accumulator; but the simplest consumer of all reads `token`s, and that one would otherwise
have to implement both an accumulator and the `stream_reset` rule to reach the answer.

### Versioning — `v` is `2`, new fields are additive

The version rides every line, because JSONL is tailed, split, grepped and merged across runs — a
version living only in a frame is invisible in all four. Within a version, new line kinds and new
`data` members may appear in any release, and today's enum values (a Turn's status, an approval's
phase, a delegation's phase) are open sets. **A consumer must ignore names, members and values it
does not recognise.** A removal, a rename or a changed meaning bumps `v` and is a CHANGELOG entry.
v 2 (since 0.22.0) folded `mechanism_fired` and `floor_guard` into `reaction_fired`.

### The stream is not scrubbed

The lines are full fidelity and are **not** scrubbed: `tool_call`'s arguments are the model's own
argument JSON and `tool_result`'s content is the whole result the model was handed. Bounding either
would make the live stream strictly worse than the transcript already on disk. The one thing a
result no longer holds is a configured secret's value: every tool result carries it as
`[redacted]` before the model, the record or this stream sees it (see
[SECURITY.md](../../SECURITY.md) for which values count); every other byte a file or a command
gave back is there. It is the same trust
posture the rest of `apogee headless` takes — the stream goes to your own pipe — but the pipe is the
thing to watch: **redirect `--format json` into a CI log and that log publishes every file the run
read.**

### A slow or closed reader stalls the run

A line is written as its event happens and is never dropped: a lost `token` costs a character, a
lost `tool_result` silently corrupts what the consumer believes the run did. The cost of that
choice is that a reader which stops draining **stalls the run**, so two behaviours exist to keep
that survivable:

- A write to stdout that fails — the classic `apogee headless --format json | head -1` — is
  reported once on stderr as `apogee headless: event lines stopped — <reason>`, after which nothing
  more is emitted and **the run continues to its own end** with its own exit code. A run that has
  already edited files is not half-killed because a reader closed the pipe; on Unix `SIGPIPE` is
  ignored for the duration of a `--format json` run so that the write returns an error instead of
  ending the process.
- The first Ctrl-C is the polite stop: the run unwinds, its record is saved and its closing frame
  is written. A Ctrl-C that lands **before the run starts** — while the server is still being
  asked whether it is there — is the offline refusal instead: `cannot send — server offline
  (<endpoint>): …`, its suffix the discovery error verbatim and so ending in `context canceled`,
  exit `2`, the closing frame written and nothing sent. A
  **second** interrupt is taken literally — one stderr line, `apogee headless: second
  interrupt — exiting without waiting for the run`, and the process ends with exit `1` and **no
  `run_finished`**. It is the escape hatch for a stream nobody is draining, and the one path on
  which the closing frame is not written.

### The Event journal — what a watcher reads

Whether or not `--format json` is given, a run that keeps a record also writes its Event lines to a
file beside that record while it runs: `~/.apogee/sessions/<id>.events.jsonl`, the **Event journal**
that [watch mode](sessions.md#watching-a-live-session) follows from another terminal
([ADR 0103](../../.capcom/knowledge/decisions/adr-0103.md)). It is the same `v:2` envelope and the
same line kinds as stdout, with five differences that make it a coalesced variant of them:

- **Deltas are merged.** The `token` and `reasoning` deltas that arrive within one window of about
  30 ms are written as one line whose text is exactly their concatenation, so a fast stream costs a
  line per window on disk rather than a line per token. Nothing is lost, and no other line kind is
  merged.
- **The opening frame is the journal's own**: its `data` holds `session` and `workspace`, as
  stdout's does, then `title`, the session's title; `entries`, the number of transcript entries the
  record held when the journal began — where a watcher stops painting the record and starts
  following the journal; and `model` and `context_window`, the model and window the run was bound
  to when the journal began, so a watcher measures the watched run against its own binding from the
  first frame. Both are always written, with `""` and `0` meaning unknown, and a later model or
  server change is not re-stamped there: the run's next usage reading carries it. stdout's
  `server`, `mode`, `bypass`, `confined` and `version` are not in it.
- **A `prompt` line** is written for each top-level prompt and each Interjection — `data.text` is
  what was submitted and `data.interjection` says which it was — because a prompt is not an Event
  and a watcher would otherwise see answers with no question. This kind is the journal's own and
  never reaches stdout.
- **`mcp_server` lines** are written only by an interactive session's journal, since only the
  interactive session reports its MCP servers' connections as events. A watcher reads them to show
  the same per-server state the watched session shows.
- **`question` lines** are written only by an interactive session's journal too, since only an
  interactive session has somebody to ask: a headless run registers no `ask_user`, refuses a
  recipe input its text leaves unbound, and lets each `ask` stage take its default.

A journal holds exactly one `run_started` and one `run_finished`. Its **lifetime is the run's hold
on the record**: it is born once the run holds its record and has its prompt, and it is removed
after the final save and before the hold is released, so a finished run leaves only its record.
A run killed before that leaves its journal behind; the next start of the TUI, `apogee headless` or `apogee daemon` sweeps
an orphan journal whose lock is free, with or without a `sessions:` retention bound. The journal is
not a log to keep — for a lasting stream of a run, redirect `--format json`. It is written as the
lines happen; if a write fails, `session journal stopped — <reason>` is said once on stderr, the
journal stops, and the run goes on to its own end.

A run that holds the same session again (a resume, or a second run of that id) truncates the journal
in place and writes it again from the start; the file is the same one, not a new file. A tool that
follows a journal therefore cannot detect the restart from the file's identity, or from its size
dropping below the follower's offset, since the new run can write past that offset between two
reads. Keep the journal's first line, its `run_started`, which differs on every open through its
`time`. Start again from byte 0 when that line has changed or can no longer be read in full. A
journal path that names nothing means the run is ending and removed its journal; it is not a
restart. (Learned 2026-10-18, docs/plans/archived/2026-10-18 - 00 - watch-mode-fixes-plan.md.)

Like stdout and the record, the journal is **not scrubbed**: it holds every tool argument and result
the run saw, a configured secret's value excepted, which a result already carries as `[redacted]`. It is written owner-private (`0600`) unless
[`sessions.share-group`](configuration.md#keeping-the-session-store-bounded--sessions) shares it
with a group (see [SECURITY.md](../../SECURITY.md)).

### Where `--format` reaches

Here and nowhere else. [`apogee daemon`](daemon.md) keeps its prose log — its stdout multiplexes
many Firings, which needs a per-stream identity this envelope has no field for — and
[`apogee probe`](probe.md) stays a prose report; neither takes `--format`. A `--format` value that
is neither `text` nor `json` is refused in prose, exit `2`: no stream exists yet to carry the news,
and a JSONL stream whose single line said *that is not a format* would be the worse answer.
The [Event journal](#the-event-journal--what-a-watcher-reads) is not a `--format`: every front-end (TUI,
headless, daemon) writes one beside the record it holds — a daemon firing and an interactive session included —
whatever its stdout carries.
