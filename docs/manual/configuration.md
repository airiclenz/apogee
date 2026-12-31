# Configuration reference — apogee `config.yaml`

This page is the reference for every apogee setting: the global `~/.apogee/config.yaml`, a
repository's own `.apogee/config.yaml`, and the flags and `APOGEE_*` environment variables that
override them. It covers the LLM servers and model profiles, the built-in tools and Floor guards,
MCP servers, Reactions, the terminal UI, sessions, and what Auto mode may touch.

**On this page:**
[Floor guards](#floor-guards) ·
[Built-in tools](#built-in-tools--tools) ·
[Keys apogee migrates for you](#keys-apogee-migrates-for-you) ·
[Keys apogee does not recognise](#keys-apogee-does-not-recognise) ·
[A project's own config](#a-projects-own-config--apogeeconfigyaml) ·
[Environment overrides](#environment-overrides) ·
[update-check](#the-start-up-release-check--update-check) ·
[url-safety](#what-the-network-tools-may-reach--url-safety) ·
[web-search-endpoint](#where-web_search-looks--web-search-endpoint) ·
[MCP servers](#external-mcp-servers--mcp-servers) ·
[Reactions](#reactions--reactions) ·
[Project skills](#skills-a-repository-ships--use-project-skills) ·
[Shipped skills](#skills-apogee-ships--use-shipped-skills) ·
[The terminal UI](#the-terminal-ui--ui) ·
[The side panel](#the-side-panel) ·
[Compaction and pruning](#keeping-the-window-from-overflowing--compaction-and-pruning) ·
[Delegated sub-agents](#delegated-sub-agents--what-one-may-spend) ·
[The context window and the reply stream](#the-context-window-and-the-reply-stream) ·
[Workflow retries](#workflow-retries) ·
[Headless run budgets](#headless-run-budgets) ·
[Effort](#how-hard-a-model-thinks--effort) ·
[The cursor and the external editor](#the-cursor-and-the-external-editor) ·
[Model profiles](#model-profiles--model-profiles) ·
[Session store](#keeping-the-session-store-bounded--sessions) ·
[Servers](#the-servers-you-run-models-on) ·
[The upstream API key](#the-upstream-api-key) ·
[llama-launcher](#local-servers--llama-launcher) ·
[The system prompt](#the-system-prompt) ·
[Showing a finished document](#showing-a-finished-document) ·
[Auto mode's blast radius](#auto-modes-blast-radius) ·
[The dangerous-action guard](#the-dangerous-action-guard) ·
[Allow rules](#commands-that-run-without-asking--allow) ·
[The Console family](#the-console-family) ·
[The task list](#the-task-list)

Settings resolve by precedence, highest first: a command-line flag overrides an
`APOGEE_*` environment variable, which overrides `~/.apogee/config.yaml`, which
overrides the built-in default. A repository may carry a **Project config** of its own,
`.apogee/config.yaml` at its Project root, which sits between the environment and your global file
for the few keys a project may set and is ignored for every other — see
[A project's own config](#a-projects-own-config--apogeeconfigyaml). A documented starter `config.yaml` is written to
`~/.apogee` on first run (your edits are never overwritten): nearly every setting
is there as a commented example, and the few that ship active carry the value
apogee already recommends. Five keys carry all four layers —
`server:` (`--server`, `APOGEE_SERVER`), `mode:`, `bypass:` and the two [headless run
budgets](#headless-run-budgets), `headless-max-turns:` and `headless-max-wall-time:`. Every other key
is **file-only** (no flag or env): the `servers:` list, the system prompt, the
model profile, [MCP servers](#external-mcp-servers--mcp-servers), [the web-search
endpoint](#where-web_search-looks--web-search-endpoint) and the seven Floor-guard
switches among them — bar [`update-check:`](#the-start-up-release-check--update-check), which an environment variable can
switch off but never on. Three raw overrides are not config keys at all — `--endpoint`
/ `APOGEE_ENDPOINT` runs one session against a server the file does not list,
while `APOGEE_API_KEY` and `--model` / `APOGEE_MODEL` carry that server's token
and model hint or overlay those two fields of the listed entry a session starts
on (see [The servers you run models on](#the-servers-you-run-models-on)). The
upstream key has an environment variable but deliberately **no flag** (see
[The upstream API key](#the-upstream-api-key)). Every `APOGEE_*` variable the binary
reads, with its flag and its precedence, is listed under [Environment
overrides](#environment-overrides).

That file is also readable and editable from inside apogee:
[`/settings`](commands.md#the-settings-screen--settings) lists every setting with the value this
run resolved for it, and writes a committed edit back as a **single key**, comments and
layout preserved. Apogee writes that file only on an act of your own, and, the migration
aside, each such write is a single key: a committed `/settings` edit; the `server:` line a
`/server` switch records for your next start, and the `sub-agents-server:` line a
`/sub-agents-server` pick records the same way; the `model:` — or, on a launcher-fronted
entry, the `launch-profile:` — a `/model` pick writes into that entry when `remember-model:`
is on; the `ui.color-scheme` a `/color-scheme <name>` switch saves; the `ui.task-list-open`
flip a click on a task-list card records, and the `ui.tools-open` flip a click on a large Tools
umbrella records the same way (never a click on one `ui.tools-auto-collapse` folded); the removal of one of your global Allow rules from `/settings`'
*Allow rules* section; the consented move
of a `servers:` entry's retired `sub-agents: true` flag onto `sub-agents-server:`; and the
one-time migration of a config still written in the retired schema — which copies the file
aside first and says so on startup. "Your edits are never overwritten" stands: nothing is
rewritten at upgrade, and no line you wrote is touched at any other time. Each of those writes
holds `config.yaml.lock`, a small file apogee keeps beside `config.yaml` (created on the first
write, never removed), so two apogee windows saving at the same moment both land their change
rather than one silently undoing the other; a write that still cannot get the lock after five
seconds is refused, naming the config, and changes nothing.

A project's `.apogee/config.yaml` is written on the same terms — only on your act, one key or one
rule at a time, comments and layout kept: an `Always in this project…` answer at an approval (see
[Approving a call](commands.md#approving-a-call--how-far-an-approval-reaches)), a `/settings` save
you pointed at **this project**, and a `/settings` removal of a project rule. Its lock is kept under
`~/.apogee/workspaces/`, not beside the file, so nothing but the config itself ever lands in the
repository. Adopting or rejecting a project rule writes no config at all — only the adoption record
under `~/.apogee/workspaces/` (see [A project's own config](#a-projects-own-config--apogeeconfigyaml)).

**And that file is watched — and so is the project's.** While apogee runs it polls
`~/.apogee/config.yaml` and, when the session has one, the Project config beside it, and a save to
either applies itself to the session you are in — whoever wrote it: the `/settings` pane's `⏎` jump, a
GUI editor you left open in another window, a `vim ~/.apogee/config.yaml` in a second terminal, a
`git pull` that changed the project's file. The project's adoption record is watched too, so an
answer given with `apogee project adopt` in another terminal reaches the running session's Allow
rules without a restart.
Nothing has to be re-entered in the pane: every key that came back
different is applied exactly as an in-pane edit is, and its row repaints wearing a ` ~` — the marker
for *a save on disk moved this key*, beside the ` *` a row wears when you changed it in the pane. Nineteen
`/settings` keys are the exception to "applied now", because they are read only while a session — or a
headless run — is being wired:
`ui.inspector`, `undo-snapshots`, `working-window`, `response-reserve`, the five delegation bounds
(`delegate-max-steps`, `delegate-fanout-rounds`, `delegate-max-depth`, `delegate-max-tokens`,
`delegate-timeout`), `stream-idle-timeout`, `re-stream-budget`, the three workflow keys
(`workflow-continuations`, `workflow-retries`, `workflow-wake`), the two headless run budgets
(`headless-max-turns`, `headless-max-wall-time`), `sub-agents-context`, `sessions.max-age` and
`sessions.max-count` take the save and honour it at the next start, as their `/settings` rows say.
A few other settings, or parts of them, reach only the next session too, each said where it is
described: `update-check:`, `dangerous-rules:` (the guard is built when a session starts), the
environment scrub of a `headers-env:` or `client-secret-env:` variable, and the `url-safety:` lists a
running session's webhook Reactions hold. An
edit reaches the runs this session raises, too: a `/schedule` firing composes itself from the
settings the session is running at the moment it fires, so a tool you disabled or a host you denied
is disabled and denied for it as well. A file that does not parse changes nothing — the session
keeps running the settings it had, because a poll will sooner or later read a half-written save —
and only when three saves in a row fail to parse does apogee say so in the transcript, once, until
the file parses again. `server:` and `sub-agents-server:` are the two ordinary keys a re-read never
moves: they name where the *next* session starts and where its delegations run (see
[The servers you run models on](#the-servers-you-run-models-on)); moving the running session is
`/server`'s act, or the `server:` row's in `/settings`. The
confinement pair — `confine-to-workspace:` and `unconfined-hosts:` — is left alone by a re-read as
well; that interlock stays single-homed in `/confine` (ADR 0012). A re-read that applied anything
says so in the transcript, in one line naming the keys that landed. The watcher is a poll of the
file's timestamp and size on a one-second ticker — no daemon, no filesystem-notification
dependency (ADR 0041).

## Floor guards

Seven **Floor guards** are the help every model gets whatever it is. They are engine behaviour rather
than settings you switch on: each ships **on**, and each is turned off by exactly one top-level
boolean named after it.

```yaml
# ~/.apogee/config.yaml
tool-call-repair: true         # correct an unknown or malformed tool call and retry it
tool-call-salvage: true        # run a tool call the model wrote as JSON in its text instead of on the wire
tool-loop-breaker: true        # break an identical repeated tool call, or an exact A-B-A-B alternation, with a directive naming the repeat
empty-response-recovery: true  # retry an empty reply with a completion-check nudge
tool-use-enforcer: true        # retry a turn that narrated where the model was asked to act
read-cache: true               # cap a re-read of a file when no write and no non-read-only tool call ran since apogee last read it
tool-result-cap: true          # trim an older oversized tool result in the outgoing request
```

Each of them changes only what the model sees **after its own mistake**, or shapes the request
without steering it, so none needs a per-model bench run and none is withdrawn by
[`--bypass`](#environment-overrides) (the switch that turns off every optional model-shaping
extra) — the floor is what Bypass is measured *against*, not something Bypass takes away. All
seven are **file-only** (no flag, no environment variable) and all seven are live on the
[settings screen](commands.md#the-settings-screen--settings), as Session rows: an edit applies to the session
you are in. Only an explicit `<key>: false` takes one away, and the Go API's `apogee.FloorConfig`
spells them as `Disable…` fields, so an embedder handing `New` a bare `Config` gets the whole floor.
[ADR 0071](../../.capcom/knowledge/decisions/adr-0071.md) records
why they are behaviour rather than catalogued rows.

A guard's work stays out of the transcript — with one exception. When `tool-call-salvage` runs a
call the model only wrote in its text, the transcript says so in every view, as `tool call salvaged
from reply text: <tool names>`, so a tool never runs without your seeing that the reply asked for
it. The call still meets your mode's approval like any other.

**The circuit breaker — no key at all.** Beside the floor runs one backstop that nothing switches
off — no key, no flag, no environment variable, and `--bypass` leaves it on. When the exact same
call — same tool, same arguments — has failed three times back to back, the next one is refused
without running, and the model is told `circuit-breaker open: this exact call failed 3 times in a
row — run a different step first (fix the cause or change the arguments); the call is allowed again
after another call runs`. Any other call that runs in between, succeeding or failing, resets the
count and lets the refused call through again; a refused call counts for nothing. The trip is
reported once, as an error. It is not `tool-loop-breaker`: that Floor guard steers a repeated call
or an A-B-A-B alternation with a directive and can be turned off, where the breaker refuses only a
call that keeps *failing*.

What runs *above* the floor is the **Reaction** core
([ADR 0076](../../.capcom/knowledge/decisions/adr-0076.md)) — the
[`reactions:`](#reactions--reactions) list, and one built-in reaction of the engine's own, the
[context-fill notice](#context-fill-notice) below. The lab catalogue an earlier build let you switch
rows of is gone; a file that still carries its key is rewritten for you at start-up rather than
refused — see [Keys apogee migrates for you](#keys-apogee-migrates-for-you) below.

### context-fill-notice

```yaml
# ~/.apogee/config.yaml
context-fill-notice: false     # tell the model how close it is to automatic compaction
```

With this on, the model is told how full its context is. Each time the conversation crosses **50,
75 and 90 percent** of the way to automatic **Compaction** (the `auto-compact:` fold), the next tool
result carries one extra line —

```
context: 78% of the way to automatic compaction — 25.6k tokens used of a 32.8k window
```

— fenced as advice from the engine, so the model can see the line is apogee's and not the tool's.
Each rung fires once per climb; a compaction ends the climb and re-arms all three, so the first
tool result after a fold fires whichever rung its own fill reaches (50 at 52%, 75 at 80%) exactly as
a fresh session would. A single tool result carries at most one notice, the highest rung it reached. The 50 and 75 rungs are
the fact alone; at 90 a **sub-agent** also gets one sentence telling it to stop and make its next
reply the report its parent needs, while the main agent's 90 stays a fact, because its compaction
waits for the exchange to end and its wrap-up is your call.

It is **not a Floor guard**, and that is why it ships **off**. A Floor guard changes what the model
sees after its own mistake, or shapes the request without steering it; this notice exists to steer,
and apogee's hard rule is that nothing which steers a model ships on until a bench run shows the
model does better with it than without
([ADR 0077](../../.capcom/knowledge/decisions/adr-0077.md)). So the
key is a top-level boolean beside the seven Floor keys that an untouched config leaves off, like
[the ship-off keys](#the-ship-off-keys) below, and — unlike the Floor — `--bypass` turns it off together with every other advise reaction. It is
file-only (no flag, no environment variable) but live: the `/settings` row switches it for the
running session. It is silent until a context window is known: with
no window the percentage would be a guess, and apogee never fires on a guess. The line is
never written into a session record — an advice fence is stripped before a snapshot is taken — so a
reopened session is not told it was at 90 percent an hour ago.

### The ship-off keys

```yaml
# ~/.apogee/config.yaml
stable-system-message: auto   # keep the system message byte-identical (auto: on a local server)
git-tools-need-repo: false    # leave the git tools off the menu outside a git repository
empty-retry-ladder: false     # the 2nd and 3rd empty-reply retries ask for the next step
first-write-nudge: false      # until the first file write, ask for a small first file
reasoning-off-after-stall: false  # after a reply of (nearly) all reasoning, switch reasoning off for a while
```

Five more switches change what the model is sent, and so, for the
[context-fill notice](#context-fill-notice)'s reason, each ships **off** until a bench run shows a
model does better with it on. `stable-system-message` has had that run on local servers, so there it
is **on** by default. None of them is a Floor guard, and `--bypass` turns each one off. Each
is file-only (no flag, no environment variable) and has its own `/settings` row.

- **`stable-system-message`** — with this on, the context apogee would otherwise fold into the
  system message is sent at the end of the conversation instead, and the task list is left out of
  the system message too. The system message then stays the same, byte for byte, for the whole
  session, so a server that caches the start of a request can keep reusing it. The model reads its
  task list in the result of its last `task_list` call; once that result has left the conversation,
  or when it is long enough for `tool-result-cap` to shorten, apogee sends the list at the end of each request, even when no system message goes out at all
  ([the task list](#the-task-list)).

  One request is an exception: when a reply comes back empty (no text and no tool call) after a tool
  result, the retry carries its nudge in the system message, as it does with the key off, because a
  model was seen to miss the nudge at the end of a tool result. The request after it has the unchanged
  system message again.

  The key takes `auto`, `true` or `false`. `auto`, the default, turns it on only while the server in
  use is a **local** one, because the bench runs that showed a gain were on local servers. `true`
  turns it on for every server and `false` for none; either one wins over the address. apogee judges
  "local" by the address in the server's `endpoint:`, without looking the name up:
  - this machine (`localhost`, `127.0.0.1`), a private or link-local address (`192.168.…`, `10.…`,
    `172.16.…` to `172.31.…`), or a Tailscale address (`100.64.0.0/10`);
  - a host name without a dot (`http://gpu-box:8080`), or one ending in `.local`, `.lan`,
    `.home.arpa`, `.internal`, `.localhost` or `.ts.net`.

  The answer follows the server: it changes with `/server` and with a fallback, and a sub-agent on
  another server gets that server's answer. A proxy on your own machine that forwards to a hosted
  model counts as local, so set `false` if you don't want it there. A config file first written by
  v0.40.0 to v0.42.1 contains the line `stable-system-message: false`, which counts as your own
  setting: delete the line or set `auto` to get the new default.
- **`git-tools-need-repo`** — with this on, the git tools are left off the menu when the workspace
  is not a git repository, so the model is not offered tools that can only fail there. apogee checks
  once, when the session starts.
- **`empty-retry-ladder`** — when a reply is empty (no text and no tool call), empty-response
  recovery asks again. The first retry always sends its usual completion-check nudge. With this
  on, the second and third retries ask for the next step instead of repeating it. If the
  conversation holds no call that changed a file yet and the model is offered `write_file`, they
  tell the model to write the first file now with `write_file`; otherwise they tell it to make the
  next tool call now without planning again. Whichever text a retry sent is named on its
  `reaction_fired` line in [`apogee headless`](headless.md): `detail` is `nudge`, `ladder-write`
  or `ladder-act`.
- **`first-write-nudge`** — with this on, until the model has written its first file, every request
  that offers `write_file` ends with a short note: if the task needs new or changed files, do not
  plan the whole solution first, but write a small first file now with `write_file` (a skeleton of
  the main part is enough) and build on it step by step. The note is gone after the first write,
  and the system message never changes. Later folding of the conversation does not bring the note
  back, but `/clear` does, since the cleared conversation holds no write; a resumed session that
  already holds a write gets no note. A sub-agent's writes count only for that sub-agent, so a main
  agent that hands all its writing to sub-agents keeps getting the note. A sub-agent that has hit
  its step limit and is wrapping up gets only the wrap-up instruction, not this note.
- **`reasoning-off-after-stall`** — a reasoning model sometimes spends a whole reply on reasoning and
  ends it with no text and no tool call. apogee asks again, and by default at the same
  [thinking effort](#how-hard-a-model-thinks--effort), so the model can start the same long plan
  again. With this on, every request after such a reply asks for reasoning **off**, the retries
  included, until the model next calls a file-changing tool such as `write_file`, or until the
  exchange ends (or the server refuses such a request, see below). Your own effort setting is not changed and then applies again. A later reply of
  reasoning only starts it again.
  - A reply cut off at its [output limit](#the-context-window-and-the-reply-stream) counts too when it
    reasoned and showed little else: at most one eighth of what it spent went into visible text and
    into the arguments of tool calls the limit cut off, and no tool call in it is complete. That is a
    model that spent the limit thinking and got only as far as an opening line or the start of a
    call. A reply with a complete tool call, or one that showed more, does not count.
  - By default apogee waits for such a reply to end by itself or at its output limit. A
    [`cut-tokens:`](#ending-a-reply-that-only-reasons--cut-tokens) limit on the model's profile ends it
    earlier.
  - The call counts even if it is refused or fails, but not if it was cut off before it was complete.
    Files written through `terminal`, or by a sub-agent, do not count, so there reasoning stays off
    until the exchange ends. A sub-agent has its own state.
  - It works on a `wire: anthropic` server, and on a server where apogee **detected** that the effort
    goes into `chat_template_kwargs` (llama.cpp, Splash) or OpenRouter's `reasoning` object. On any
    other server nothing changes, and that includes one that tells apogee nothing about a dial, such
    as a proxy that hides `/props`: name the shape with
    [`effort-dialect:`](#how-hard-a-model-thinks--effort) on its `servers:` entry there. A model that
    cannot switch reasoning off gains little or nothing; if the server refuses the request, apogee
    sends it once more at your own effort and stays there until the next such reply.
  - While it holds, the footer shows `off` as the effort, except on a model whose server reports that
    it always reasons. That is what apogee asks for, not what every model does: the Claude models
    [without an off switch](#extra-fields-in-every-request--request-extra) still think a little. A
    level picked with `/effort` applies once it ends. Effort keys you pin in
    [`request-extra:`](#extra-fields-in-every-request--request-extra) are still merged over what
    apogee sends.
  - On a `wire: anthropic` server the model may keep answering without thinking after the change
    back, until your next message. If you use Anthropic's prompt cache through `request-extra:`, each
    change also makes the server re-read the conversation once.

Separately from all of this, every write tool appends its own in-process syntax verdict to the
success result it hands the model: always on, not configurable, and neither a Floor guard nor a
Reaction.

## Built-in tools — `tools:`

The **built-in tools** are all on by default — all but the default-off **Console family**
(`console_open`, `console_send`, `console_read`, `console_close`;
[what they do](#the-console-family)), `fan_out`, which asks apogee to run one brief over a
list of items with a fresh helper per item, and `workflow`, which lets the model check on, stop or
message the workflows it started in the background with `fan_out` or `sub_agent` — and `tools:` (a file-only block) is how you change that:
`disabled:` takes a tool off the menu — the model is never shown it, and a call naming it is
refused as a tool that does not exist — while `enabled:` puts one back on, for a tool this build
leaves off by default. The Console family, `fan_out` and `workflow` are what that second list is for
today: they are in the binary and offered to nobody until you name them. Lifting `workflow` also
gives a `background` switch to `fan_out` (when it is lifted too) and to `sub_agent`: the switch
starts a workflow in the background — for `sub_agent`, that one delegation as a workflow of one item
whose finish note carries its report ([Workflows](workflows.md#a-background-sub_agent)) — and wakes
the model when it ends. That is in the TUI only: a `headless` or `daemon` run has no conversation to
go on while a workflow runs, so there `fan_out` and `sub_agent` always block, neither shows the
switch, and `workflow` is not offered, whatever the list says.

```yaml
# ~/.apogee/config.yaml
tools:
  disabled: [view_diff, single_find_and_replace]
  enabled: [console_open, console_send, console_read, console_close]
```

It exists because a long tool list is itself a cost for a small model: fewer, clearer tools can
beat more of them, and this is the switch that lets you find out on your own work rather than
guess. The names are the ones the model calls a tool by — the same names the transcript shows
while a tool runs — and a name that is not a tool is a startup **notice** rather than an error,
with the rest of the list still applying, so a typo costs you the tool you meant to disable and
nothing else. A name written under both lists is a notice too, and `disabled:` wins.

The names this build knows are fixed. In menu order they are `read_file`, `write_file`, `list_dir`,
`grep`, `find_files`, `single_find_and_replace`, `multi_find_and_replace`, `edit_existing_file`,
`view_diff`, `copy_file`, `move_file`, `delete_file`, `terminal`, `python_exec`, `git_branch`,
`git_commit`, `git_diff_range`, `git_status`, `git_log`, `git_show`, `diagnostics`, `run_tests`, `web_fetch`,
`http_request`, `web_search`, `sub_agent`, the default-off `fan_out` and `workflow`, `task_list`, the default-off
Console four `console_open`, `console_send`, `console_read` and `console_close`, `load_skill` — the model's own door onto the
[skill catalogue](#skills-apogee-ships--use-shipped-skills), which every apogee run wires — and
the two the **host** supplies rather than the build — `ask_user` and `present_document`, which the
TUI wires and a `headless` or `daemon` run does not, so a list naming one of those in a run without
them is no typo and raises nothing: it simply matches no tool that run offers. That list is what
`tools.disabled:`, `tools.enabled:` and a `model-profiles:` entry's `tools:` axis are all checked
against, and a name outside it is the notice above (as of this build; `KnownToolNames` in
`internal/tools` is the source, and a test fails when this list falls behind it).

The block is global (it applies to every model this config runs) and it is live like every other:
save the file, or commit the row in `/settings`, and the next request is built from the roster that
is left. An MCP server's tools are not listed here — they come and go with the server, so drop the
server from `mcp-servers:` instead.

A single model can also carry a roster of its own: a `model-profiles:` entry
takes the same two keys as a third axis, and what it says about a tool beats what the global block
says about it — that is how a tool stays off for the models that drown in it and on for the one that
wants it. One roster ships that way already: bind a **qwen3.8** build and the built-in shape table
offers it the Console family without your config saying anything, because that is the model that
asked for the family by name. A `tools:` axis of your own for that model replaces the built-in one
whole, the way every axis here replaces the built-in's — so `disabled: [console_open]` under a
`qwen3.8` entry of yours turns the whole family back off rather than trimming one tool out of it;
re-list the ones you still want under `enabled:`.

## Keys apogee migrates for you

Seven keys earlier releases carried have left the schema, beside the retired top-level
`endpoint:`/`api-key:`/`host-alias:`/`model:` shape the `servers:` list replaced — that one folds
itself into a `servers:` entry once and is refused when the fold cannot be made safely, as
[The servers you run models on](#the-servers-you-run-models-on) describes. Of the seven, three
apogee handles for you, and
none of those three is a reason a saved file stops loading: apogee **rewrites the file for you** on
the start-up that first reads it — it takes a
dated backup beside `config.yaml`, applies every fold and strip in one edit, and prints one line
saying what it did and where the backup is. Your other keys, your comments and your layout are left
exactly where they were.

- **`hooks:` became `reactions:`.** Same entries, same behaviour — apogee re-renders the block under
  the new key and renames the `approval-waiting` moment to `approval-requested` on the way through.
  A script an entry runs has to be told: the environment now carries `APOGEE_REACTION_*` (was
  `APOGEE_HOOK_*`) and the payload names its entry in a `"reaction"` field (was `"hook"`), so the
  start-up line says that too. The block is re-**rendered** rather than moved line by line, so
  comments written *inside* it do not survive — the backup keeps them.
- **`mechanisms:` is dropped**, at the top level and on every `servers:` entry that carried a
  `mechanisms:` map of its own. Every row it once named either became one of the seven Floor guards
  above or retired outright, with the per-row verdicts in the
  [archived catalogue](../design/archived/mechanism-catalogue.md). Where a row was **promoted**, the
  line names the top-level key that governs that behaviour now — `tool_use_enforcer →
  tool-use-enforcer:` — so the one sentence you read tells you what to write if you meant to switch
  it off. Where none was, it says the catalogue is empty and the guards are on by default.
- **`validated-sets:` is dropped.** It named the per-model set of catalogue rows a bench run had
  cleared for your model. With the catalogue gone there is no set left for it to name, and there is
  no successor key to point at.

Two more are **refused at startup** rather than rewritten, because what replaces them is a
shape you have to choose, not a fold apogee can make for you. The global **`model-profile:`** block
gave way to [`model-profiles:`](#model-profiles--model-profiles), where a profile is keyed by a
pattern the model's name contains: the refusal names the file and the line, and prints the block
you had back under a pattern for you to paste — or to delete outright, if the built-in table
already covers that model. The top-level **`llama-launcher:`** key moved onto the `servers:` entry
it fronts, and its refusal is described under
[Local servers](#local-servers--llama-launcher). Both run before the fold above reads anything, so
a file carrying either is refused with nothing written — no rewrite, and no backup either.

The last two are neither rewritten nor refused. A retired `sub-agents: true` flag on a `servers:`
entry moves onto `sub-agents-server:` only with your consent — start-up offers the move, and a
declined offer leaves the file as it is (see
[The servers you run models on](#the-servers-you-run-models-on)). A retired top-level
`step-budget-notice:` line is simply left where it is, because nothing reads it any more (see
[Keys apogee does not recognise](#keys-apogee-does-not-recognise)).

A whole rewritten file is verified before it replaces the original — the folded entries must fire
exactly what the old block fired, and no other setting may have moved — so a fold apogee cannot make
safely leaves your file untouched and says so instead. A **live** re-read never rewrites: the fold
belongs to start-up, so an editor left open on a file that still carries `hooks:` is told to
restart rather than having the file changed under it, and the session keeps firing the list it
already had; a live re-read of a file that still carries `mechanisms:` or `validated-sets:` is
simply left alone, since neither key is read by anything.

## Keys apogee does not recognise

A key the schema has no spelling for — a `spiner:` under `ui:`, an `auto-compct:` at the top — is
not an error: the loader ignores it and runs on the default. Since a
silently ignored key is indistinguishable from one you never wrote, **start-up says so**, one
line per key, naming the file, the key as it sits in the tree and the line it is on:

```
apogee: config ~/.apogee/config.yaml: unknown key "ui.spiner" at line 12 is ignored
```

The check goes as deep as the schema does — `ui.spiner`, `servers[0].foo`, `mcp-servers[1].foo`,
`model-profiles.fast.foo` — and stops where a value is yours rather than apogee's: the body of a
webhook under a reaction's `run:` is never inspected. Three things are deliberately not reported: the
keys the migration above folds or refuses, which are handled before this check runs; a retired
`sub-agents: true` line on a `servers:` entry, which start-up's own offer to move it (see
[The servers you run models on](#the-servers-you-run-models-on)) is the place to act on; and a
retired top-level `step-budget-notice:` line, which the starter template of an earlier build wrote
into every home and which nothing reads (the notice it switched is part of every
delegation's cap — see `delegate-max-steps:` further down this page). A file
edited while a session is running gets the same line, in the transcript, at the save that introduced
the key — once, not again on every later save or on apogee's own writes.

## A project's own config — `.apogee/config.yaml`

A repository can carry settings of its own in a **Project config**: `.apogee/config.yaml` at the
**Project root**, a file meant to be committed so everyone who clones the project shares it. The
Project root is the nearest folder holding a `.apogee/`, walking up from the workspace to the git
top-level and never past or onto your home folder; outside a repository, or in one that holds no
`.apogee/`, it is the workspace itself. The walk resolves a symbolic link or a Windows junction
on the way, so a workspace reached through one finds, reads and writes the `.apogee/` above it. So
a session started in a subfolder still reads the project's file, and the same root is where the project's own `.apogee/skills`, `.claude/skills` and `.copilot/skills` are found (see
[Skills a repository ships](#skills-a-repository-ships--use-project-skills)). A session whose
workspace is your home folder has no Project config at all, and neither does one whose project
`.apogee/` is your apogee home — the global file is never layered over itself.

A cloned repository is text somebody else wrote, so the file cannot set just anything. Each key
belongs to one of four classes:

- **Project parameters** describe the project and widen nothing, so the project's value outranks
  your global one and is live as written: `context-files.enable`, `context-files.names`,
  `use-project-skills`, `workflow-retries`, `workflow-continuations` and `workflow-wake`.
- **Tighten-only** keys may narrow and never widen: the project's entries are added to yours, not
  put in their place — `tools.disabled`, `url-safety.deny-hosts`, and `dangerous-rules:`, whose
  project `add:` joins yours and whose `remove:` is ignored (see
  [Adding and removing rules](#adding-and-removing-rules--dangerous-rules)). A repository can switch
  a tool off or deny a host; it can never switch one back on.
- **Granting** — `allow:`, the [Allow rules](#commands-that-run-without-asking--allow);
  `mcp-servers:`, the [MCP servers](#external-mcp-servers--mcp-servers) apogee connects; and
  `reactions:`, the [Reactions](#reactions--reactions) it runs. A project's entries grant nothing
  until you **adopt** them, below: adopting a rule pins its exact text, and adopting a server or a
  reaction pins what it runs or where it sends data, together with the content of every project
  file it names.
- **Global-only** — every other key. Mode, Bypass, confinement, `servers:`, the system prompt and
  the rest are read from `~/.apogee/config.yaml` alone; a project file that states one is ignored
  for it, with one start-up line naming the keys and the global file that does set them.

Precedence for the keys a project may set is flag, then environment, then the Project config,
then `~/.apogee/config.yaml`, then the default — none of those keys has a flag or a variable today,
so in practice the project file outranks the global one and nothing else. The project file is
never migrated, and it can never stop a start: an unknown key in it is reported against its own
path, and a file that does not parse, one that is there but cannot be read, one that is not a
regular file (a named pipe, a link to a device), one larger than 1 MiB, or a value its key
refuses, costs one line naming the file
(`apogee: project config <path>: …; the project layer is skipped`) and the session runs on the
global config alone. [`/settings`](commands.md#the-settings-screen--settings) marks a value the
project supplied `(project)`, and [`apogee probe config`](probe.md), run in the project, shows the
two files resolved together.

A key written bare (`key:` with no value) states nothing: it neither overrides your global value nor counts as the project setting that key. YAML anchors and aliases (`*name`) work, but merge keys (`<<: *base`) are not followed — a key the project file states only through a merge is not layered, so write it out. (Since 2026-10-10; source: `docs/plans/archived/2026-10-10 - 00 - project-config-and-allow-rules-plan.md`, item NOTES.)

**Who reads it.** A session in the TUI reads and watches it. `apogee headless` reads it for its
workspace like a session, but asks nothing about it. `apogee daemon` starts on the global file
alone — the folder it starts in is not the workspace its firings run in — and layers each
[firing](daemon.md)'s own workspace's Project config over it, read afresh at that firing, so an
edit reaches the next firing without a restart and two schedules in two repositories never see
each other's file. A project file the daemon skips, or a global-only key it ignores, is one line
in the daemon's log the first time, not one per firing.

**Adoption.** A project entry — an Allow rule, an MCP server or a reaction — is *proposed* until
you answer it, and the answer is kept on your machine, never in the repository:
`~/.apogee/workspaces/<sha256>.yaml`, one record per Project root, pinned to each rule's exact text
and to each server's or reaction's pinned fields and files (below). A session that finds a
proposed entry opens a small pane at start-up — ``allow `go test` without asking in this project?``,
``use MCP server entry `wiki` in this project?``, ``use reaction `fmt` in this project?`` — with
three answers: **adopt** (it runs here, until the entry changes), **not now** (it stays inert, and
the offer comes back at the next start-up; `esc` answers this for every entry left) and **reject**
(it stays inert and is not offered again until the entry changes). The pane opens on **not now**,
the one answer that changes nothing, and it takes no `⏎` for a moment after it appears — until the
terminal confirms the pane has been drawn — so a `⏎` you were already pressing when it rose cannot
adopt, defer or reject anything; the arrows and `esc` work at once. The pane's title is cut to the
window's width, but its body prints an Allow rule whole, as `rule: …`, so a rule too long for the
title is still read in full before you adopt it. On a window too short to show
an Allow rule whole, **adopt** is withheld and the pane says `enlarge the window to read the whole
rule before adopting`; **not now** and **reject** still answer. An entry that a pull, a
teammate's commit or an edit made behind apogee's back adds or changes mid-session is offered at the
next idle moment, never in the middle of a turn it would answer for. A rule you write yourself from
the approval pane (`Always in this project…`) is adopted as it is saved, and the `/settings` *Allow
rules* section lists every rule with where it stands — adopts a proposed or rejected one, and
removes a rule from the file that holds it; the project's servers and reactions get rows of their
own under the `mcp-servers` and `reactions` keys (see [the settings
screen](commands.md#the-settings-screen--settings)). An unattended run never asks: `apogee headless`
and a daemon firing leave proposed entries proposed.

From a shell, `apogee project adopt` asks the same question for each proposed entry — the Allow
rules, then the servers, then the reactions, each in file order, a server or reaction with the
pane's whole body printed under its question — `y` adopts, `r` rejects, `n` or `⏎` leaves it
proposed — and records each answer as it is given,
so you can answer after a pull, before a session, or beside a running one, which picks the answer
up live. An adoption — here, in the adoption pane or in `/settings` — answers the file as it
stands at that moment: an entry an edit or a pull took out while its question waited is refused by
name, and nothing is recorded for it. `--workspace` names the folder whose Project root to answer for (the current directory by
default). It asks only on a terminal: with nothing proposed it says so and exits, with stdin not a
terminal it refuses rather than guessing, and a folder with no Project config to answer is refused
by name.

**What allowing a command means.** Adopting `go test` or `make lint` lets apogee run whatever the
repository's code does when you run it — the tests, the Makefile, the scripts they call — with no
prompt, and in `allow-edits` the model may edit that code first. Adopt a rule the way you would run
the command yourself in a fresh clone: knowing whose code it runs.

**MCP servers and reactions a project proposes.** A project's `mcp-servers:` and `reactions:`
entries are written exactly as yours are, and are proposed, adopted or rejected exactly as a rule
is. Their pane shows, between the question and the answers, everything adopting pins, verbatim: a
server's transport, its command and arguments or its endpoint, its `env:` entries in full as
`KEY=VALUE`, its `env-allowlist:` (or `not set — the platform floor only`), its `headers:`, the
**names** of the variables its `headers-env:` and `client-secret-env:` send, its `auth:`,
`client-id:` and `issuer:`; a reaction's `run:`, `advise:` and `gate:` actions, argv, webhook or MCP tool; and every project
file the pin holds, closed by a dim `not pinned: anything it reads or runs beyond these` (below,
"What adopting a script means"). A long value wraps and is never cut; a body too tall for the window gives up
lines, counted, before any answer does, and `apogee project adopt` prints it whole. What is pinned:

- **The fields that decide what runs or where data goes.** A server is pinned whole — every field
  of it decides what launches, where it connects or what it sends. A reaction is pinned by its `id`
  and its `run:`, `advise:` and `gate:` values; its `on:`, `timeout:`, `enabled:` and `workspace:`
  are parameters and change without asking. The pin is a canonical form of those fields, so
  reformatting the file, reordering keys or adding a comment never asks again — only a changed
  value does.
- **Every project file the entry names, by content.** Each argv element, the program included, and
  each `env:` value go through one search: the whole text, one of its words, the part after a
  word's `=`, or one element of a path list split on `:` or `;` on every OS — so
  `--require=./hook.js` names `hook.js` whether it is an argv element or an `env:` value, and
  `LD_PRELOAD=lib/a.so:lib/b.so` names both files on Windows too. Each name that is an existing regular file inside the
  Project root is pinned by its path and the SHA-256 of its content. A file that changes, goes missing or is newly
  named asks again, whoever changed it, and the pane's first line says which:
  `` `scripts/fmt.sh` changed since you adopted it ``. The files are checked again before every
  spawn: a mismatch refuses that run, or that server's launch, with a notice naming the file, and
  the entry is proposed again. A pinned file that cannot be read is refused the same way, but the
  entry is then dropped with a notice naming the file instead of being proposed again.

A repo entry also differs from one of yours in what it is let do, before and after adoption:

- **Your own entry wins.** A project server whose `name`, or a project reaction whose `id`, matches
  one in your global file is dropped with a notice — it never replaces yours and is never offered.
  An entry apogee cannot take — one that does not decode, has no name or id, repeats one, or
  breaks a rule your own entries obey — is dropped alone with a notice; the rest of the Project
  config still applies.
- **It runs from the Project root.** A relative program or argument resolves against the Project
  root, and the command starts there. It may run a program inside the root only when that program
  is one of the files its pin holds (`./scripts/fmt.sh`); a bare name is looked up on `PATH`, and a
  `PATH` hit inside the root stays refused.
- **A stdio server starts minimal.** With `env-allowlist:` unset, a project server inherits only
  what the platform needs to start a process, as `env-allowlist: []` gives one of yours; it lists
  every variable it needs, and the pane shows them.
- **A reaction stays in its repository.** A project reaction exists only in sessions under that
  Project root. A `workspace:` it spells must lie inside the root (a relative one resolves against
  it); one outside refuses the entry with a notice.
- **Its `run:` is fenced.** A project reaction's `run:` command runs as `advise:` and `gate:` do —
  inside the workspace fence when `confine-to-workspace` is on, refused on a host that cannot build
  it, and always with the tools' credential scrub (see
  [Where an `advise:` or `gate:` command runs](reactions.md#where-an-advise-or-gate-command-runs)).
- **Only project rules answer its tools.** A global `allow.mcp-servers` rule never covers a server
  the Project config defines, even by name; a rule adopted in that project does, and so does a
  session approval.

Otherwise an adopted entry is trusted as yours is: its endpoint and webhook URL keep the exemption
from the private-range floor, and it may use `headers-env:` and `client-secret-env:` — the pane
names the endpoint, every variable it sends and the `issuer:` a client secret may go to, and that
is the gate. An adopted server connects and
an adopted reaction arms at once, whether you answered in the pane, in `/settings` or with
`apogee project adopt` beside the session, and a variable it sends is scrubbed from the tools from
that moment. `apogee headless` and a [daemon firing](daemon.md) fire the project reactions you
adopted and skip the proposed ones with one line naming them; neither contacts an MCP server.
[`apogee mcp list`](#external-mcp-servers--mcp-servers) shows where each project server stands.

**What adopting a script means.** An adopted server or reaction that names a project script runs
whatever that script contains — at every Moment the reaction fires on, at every launch of the
server — with no prompt, exactly as running it yourself in a fresh clone would. The pin holds the
script to the content you adopted, but only the files the entry names: what the script itself reads,
sources or runs — a Makefile, a module it imports, the project's code — is not pinned and can change
without asking. Read the script, and what it calls, before you adopt it.

**What apogee writes there.** apogee writes the project file only on your own act (the list is
[above](#configuration-reference--apogee-configyaml)), and a new one starts empty rather than from the global starter template,
so it states only what the project set. No `.gitignore` is written and the write's lock lives under
`~/.apogee/workspaces/`. A `.apogee/` or `config.yaml` that is a symlink, or that resolves outside
the Project root, is refused rather than followed. The model's file tools are refused the other
way round — no tool may write, move or delete the Project config, in any mode (see
[The dangerous-action guard](#the-dangerous-action-guard)) — while `.apogee/skills/` stays
writable.

## Environment overrides

Eleven `APOGEE_*` variables are read, and they divide by what each one can reach. Five of them carry
ordinary config keys and so ride the four-layer precedence above — flag, then variable, then file,
then default: `APOGEE_SERVER` (`--server`) names the `servers:` entry this session starts on,
`APOGEE_MODE` (`--mode`) the autonomy mode it starts in, `APOGEE_BYPASS` (`--bypass`) the
Reactions switch spelled out below, and `APOGEE_HEADLESS_MAX_TURNS` (`--max-turns`) and
`APOGEE_HEADLESS_MAX_WALL_TIME` (`--max-wall-time`) the [headless run budgets](#headless-run-budgets),
whose flags only `apogee headless` takes. A value one of these cannot parse — `APOGEE_MODE=fast`,
`APOGEE_BYPASS=maybe`, `APOGEE_HEADLESS_MAX_TURNS=-1` — is a startup **error** naming the variable and the value, never a setting
that quietly falls back to its default. Being config keys, they appear in `/settings`: a row a
variable won says which variable won it, and committing an edit to that row applies now and then
tells you the variable outranks the file again at the next launch.

Three more override the **upstream one run talks to** rather than any key, which is why nothing ever
writes them back: `APOGEE_ENDPOINT` (`--endpoint`) points the session at a server `servers:` does
not list, `APOGEE_MODEL` (`--model`) asks for a different model than the entry it starts on names,
and `APOGEE_API_KEY` carries that server's bearer token. The key has **no flag** on purpose — a
secret typed on the command line lands in your shell history and in `ps` output (see
[The upstream API key](#the-upstream-api-key)). Inside each pair the flag still beats the variable,
and a flag you spelled out wins even when what you spelled is empty.

One more forces a key off without carrying its value: `APOGEE_NO_UPDATE_CHECK`, set to any
non-empty value, turns [`update-check`](#the-start-up-release-check--update-check) off for that run — `1`, `yes` and even
`false` all mean "no check", and an empty value is not a setting. It has no flag, and nothing it
can do turns the check on. `/settings` shows `update-check` as `false` with this variable named as
the override that won.

The last two the config file cannot set at all, because they say WHERE resolution itself runs — the
file would have to be found before it could name them. `APOGEE_CONFIG` (`--config`, then the
variable, then `~/.apogee`) is the apogee home holding `config.yaml`, the library and your saved
sessions. `APOGEE_WORKSPACE` (`--workspace`, then the variable, then the current directory) is the
workspace root — the fence every file tool is scoped to, so it decides what the model may read and
write at all, not merely which directory a session opens in.

`APOGEE_BYPASS` earns a paragraph of its own, because of what it is for. It runs the whole session
with **advise and shape Reactions of user or bench origin off** — exactly what can move the floor —
while the Floor guards and the structural reducers stay on
([ADR 0076](../../.capcom/knowledge/decisions/adr-0076.md)). **observe** and
**gate** Reactions keep running too, because they change nothing the floor measures: a run under
Bypass still fires your observe Reactions and still asks before it acts. On a stock install that
changes nothing you can see, since nothing of user or bench origin is armed — the switch is the
bench's control arm, and it earns its keep the moment a Driver arms Reactions of its own. The
Turn-1 request itself is identical with and without Bypass on a stock install, and
`apogee probe context --live` shows the delta once Reactions are armed — it sends the same fixed
request twice, as configured and under Bypass, and prints what the armed Reactions added
([`apogee probe`](probe.md)).
Bypass is the honest "model-shaping Reactions off" floor an armed Reaction is measured against on the
bench ([ADR 0006](../../.capcom/knowledge/decisions/adr-0006.md)), and it is the very code
path you can run yourself. What it never touches is the agent's structure and its floor — context
compaction, the Budget, all seven Floor guards, the rest of the
loop — so the floor is a working agent rather than a naked model. The same switch is
the `bypass` row in `/settings`, and it is live: flip it mid-session and the next Reaction to fire
already sees it. [**Bypass mode**](../../.capcom/knowledge/glossary/glossary-safety/bypass-mode.md) in the glossary is the full definition.

## The start-up release check — `update-check:`

```yaml
# ~/.apogee/config.yaml
update-check: true     # on each TUI start, ask github.com whether a newer release is out
```

With this on, each time the interactive TUI starts apogee sends **one** `HEAD` request to
`https://github.com/airiclenz/apogee/releases/latest` and reads the newest published release's tag
from the redirect. Nothing about you, your workspace or your sessions is in that request, and only
published releases count — never a draft or a pre-release, and never one of the retracted v1.x
numbers (v1.1.0, v1.7.0, v1.8.0, v1.8.1). When the release is newer than the binary
you are running, the startup box's version row names it and the upgrade command for the way you
installed apogee. The check runs in the background, so it never delays the start, and any failure —
offline, a timeout, an unexpected answer — means simply no notice. Only a clean release build asks:
a `dev` build, or one whose version ends `.dirty` (built from a modified tree), never checks.
Headless runs, the daemon, the bench, `apogee probe` and `apogee undo` never check, and the check
never downloads or replaces anything
([ADR 0097](../../.capcom/knowledge/decisions/adr-0097.md)).

`update-check: false` turns it off, and so does `APOGEE_NO_UPDATE_CHECK` set to any non-empty value
(see [Environment overrides](#environment-overrides)); there is no flag. The key is read once, at
start-up, so `/settings` shows it but does not write it — edit the line in your config file.

## What the network tools may reach — `url-safety:`

`url-safety:` is the host layer over everything apogee reaches on the model's behalf, and over the
webhooks your Reactions post to. It takes two lists — `allow-hosts` and `deny-hosts` — and they bind
`web_fetch`, `http_request`, `web_search`, an `sse` or `streamable-http` entry in `mcp-servers:`
and a webhook [Reaction](reactions.md#sending-a-webhook) alike. Both are empty by default, which
means every host. An entry matches the host it names **and its subdomains**, so `example.com`
covers `api.example.com`; `deny-hosts` wins over `allow-hosts`, so a host written on both is
blocked; and the moment `allow-hosts` names anything it becomes the whole permitted set, every
host outside it refused. Only `http` and `https` are ever dialled, whatever the lists say.

Write a host the way you say it. Each entry is put into the same normal form the dialled host is
put into before the two are compared — whitespace trimmed, the surrounding brackets of an IPv6
literal removed (you write `[::1]`, the transport dials `::1`), IDNA-mapped when it is not ASCII,
lower-cased, trailing DNS root dot dropped — so `Example.COM.` blocks the host that arrives as
`example.com`. That happens where the guard is built, which is why neither list has a strictness
of its own for you to learn.

```yaml
# ~/.apogee/config.yaml
url-safety:
  allow-hosts: [docs.example.com, api.github.com]
  deny-hosts: [ads.example.com]
```

Underneath the lists sits the part no configuration can move: the **always-on SSRF floor**.
Loopback, private, link-local and cloud-metadata addresses are refused, along with CGNAT
(`100.64/10`), the whole `0.0.0.0/8`, the TEST-NET and benchmark ranges, and the NAT64 and
obsolete IPv6 transition ranges. The floor judges the **resolved** address, before the request
leaves and again as the connection is dialled, so a public name that resolves inward is refused
both times. The lists can only ever tighten what the floor already permits — there is no spelling
here that opens an address it closes.

Redirects are never followed. A 3xx comes back as itself: `web_fetch` renders the `Location`
header for the model, which may then ask for that URL in a fresh call that is checked from
scratch — one vetted request can never be carried somewhere unvetted. The LLM endpoint under
`servers:` is not subject to these lists at all; it is the address you launched apogee against
rather than one a model chose, though it too refuses to follow a redirect.

A configured MCP endpoint is the first of two deliberate exemptions. An `mcp-servers:` address is
one you wrote in your own config, or adopted from a Project config whose pane named it, so the
floor — which exists to stop a *model* pivoting to internal addresses — is not applied to it, and
the connection is pinned to that endpoint's own resolved addresses instead ([ADR
0012](../../.capcom/knowledge/decisions/adr-0012.md)). Your two host lists still apply:
a denied endpoint is refused at startup with the same url-safety message, and any *other* private
address that connection is later pointed at stays refused.

A webhook Reaction's `url:` is the second, on the same terms: you wrote it, or adopted it, so the
floor is off for it and the post is pinned to that endpoint's own addresses — a loopback or LAN
receiver still gets it — while your two host lists still refuse a host they close before anything is
dialled, and a 3xx is reported as the failed post it is, never followed ([Sending a
webhook](reactions.md#sending-a-webhook)).

If your machine reaches out through an egress proxy, apogee uses it. `HTTP_PROXY`, `HTTPS_PROXY`
and `NO_PROXY` from the process environment are honoured by the network tools, by the MCP
transports and by the LLM client alike. The destination is still judged before anything leaves the
process, so a proxy cannot launder a private address; what the connection is pinned to is the
proxy's own addresses, because the proxy is what is actually dialled.

Both lists are live. `/settings` carries them as the `url-safety.allow-hosts` and
`url-safety.deny-hosts` rows, and committing either — or saving the file — rebuilds the session's
tool set around the new guard; that swap waits for the session to be idle, so a commit made
mid-turn is reported on the row and re-committing retries it. The connected MCP servers follow the
same edit: an `sse` or `streamable-http` endpoint your new lists close is disconnected there and
then, and the row names it (`mcp server docs disconnected — its endpoint is denied`). The rest of
your servers keep their connections, and an edit that closes no endpoint a server is configured or
connected on leaves every one of them untouched. A server your new lists open again is dialled in the background, and its
outcome arrives as a transcript note of its own (`mcp docs connected`). A server your lists deny
stays denied, not failed: the `mcp-servers` row's retry never dials it, and a later edit that
admits it again dials it once. A server whose last
reconnect failed is still serving on its kept connection; when your lists close that kept connection
but still admit the endpoint the server is configured on, it is dialled there in the background too,
with the same note. Webhook Reactions are the exception: a running session's own webhooks keep
the lists it started with, so an edit reaches them at the next start — while a `/schedule` firing
raised after the edit composes its webhooks from the new lists, as it does its tools. The block is
file-only (no flag, no environment variable) and global: it applies to every model this config runs.

## Where `web_search` looks — `web-search-endpoint:`

One string, with three things it can be. Unset — the default — is the built-in DuckDuckGo
provider, so web search works out of the box with no API key and nothing to run. The value `off`
(or `none`, or `disabled`; case does not matter) turns the tool into a graceful refusal without
taking it off the menu: the model still sees `web_search`, and a call answers "web search is
disabled on this host (web-search-endpoint: off); web_search is unavailable." Anything else is
your own search backend, which receives the query as the `q` URL parameter (a value whose host is
`html.duckduckgo.com` is the built-in provider under your own spelling, and is asked the way that
provider is asked: the query POSTed as a form, not carried as a parameter) — an HTML response is
cleaned into title/url/snippet results, a JSON or text one passes through unchanged. A blank or
whitespace-only value counts as unset — the built-in provider. A scheme-less value heals to
`https://`, and a value that is still not an `http` or `https` URL with a host after that (`x y z`,
`://`, `ftp://host`) is refused when the config is read — at startup, on a live re-read and by
`apogee probe config` — naming the key and the value.

```yaml
# ~/.apogee/config.yaml
web-search-endpoint: https://search.example.com/search
```

Disabling is not removing: `off` leaves a tool on the menu that says no, while
`tools.disabled: [web_search]` takes the name away from the model altogether. The endpoint is a
host reached over the network like any other, so `url-safety:` and the SSRF floor above judge it
exactly as they judge a `web_fetch` URL — a backend on `localhost` is refused by the floor
whatever your lists say. The key is file-only (no flag, no environment variable) and live:
commit the `web-search-endpoint` row in `/settings`, or save the file, and the tool is re-pointed
in place — the next call goes to the new endpoint, mid-session, with nothing rebuilt.

## External MCP servers — `mcp-servers:`

`mcp-servers:` is the list of external [Model Context Protocol](https://modelcontextprotocol.io)
servers apogee connects on startup. It is **empty by default**, which leaves the whole feature
dormant — no connections, no error, nothing on the model's menu. A
[Project config](#a-projects-own-config--apogeeconfigyaml) may propose servers of its own in the
same shape; each connects only once you adopt it, and runs under the rules that section lists. Each
entry needs a `name` (unique; it becomes the prefix on every tool that server contributes, so the
model sees `github__create_issue` and you can tell whose tool a call reached) and a `transport`,
which is `stdio` for a local process apogee launches or `sse` / `streamable-http` for a server
reached over http(s). A stdio entry takes `command`, optional `args`, and optional `env`; an http
one takes `endpoint`, and optional `headers` and `headers-env` — and a `streamable-http` one can
instead log in with OAuth (`auth: oauth`, optionally with `client-id`, `client-secret-env` and
`issuer`).

A `name` may not hold `__` or end in `_`: server `a__b`'s tool `c` and server `a`'s tool `b__c`
would both be offered as `a__b__c`, and `a_`'s `b` and `a`'s `_b` both as `a___b`. Such an entry
in your own file stops apogee at startup with an error naming it; one in a project's file is
skipped with a notice naming it, and the project's other entries still apply.

In the transcript an MCP call's block reads `github · create_issue`; the raw `github__create_issue`
still names it in the approval prompt and the `running …` status. MCP calls join the `✦ Tools`
group like any other tool call.

A prefixed name the model providers would refuse — one outside `^[a-zA-Z0-9_-]{1,64}$`, because the
server's or the tool's name holds a dot, a space or a non-ASCII letter, or the two run past 64
characters — is offered to the model rewritten: every other character becomes `_`, the name is cut
to fit, and a short hash of the full name is appended, so `files.read` and `files_read` stay two
tools. A call still reaches the server under the tool's own name; a name that already fits is left
as it is.

```yaml
# ~/.apogee/config.yaml
mcp-servers:
  - name: github
    transport: stdio
    command: github-mcp-server
    args: ["--stdio"]
    env: ["GITHUB_TOKEN=…"]
  - name: docs
    transport: streamable-http
    endpoint: https://mcp.example.com/
```

An MCP server is an **external process apogee cannot confine**, so its tools always ask for approval
in auto mode, exactly as any other unfenceable reach does (see [Auto mode's blast
radius](#auto-modes-blast-radius)). An "Always allow this session" on one of its tools is
**server-grain** — it clears every tool of that same server for the session, and nothing beyond it
(see [how far an approval reaches](commands.md#approving-a-call--how-far-an-approval-reaches)). Its
tool descriptions, schemas and results are untrusted input: they are shown to the model and
rendered, never executed. An http(s) endpoint is one *you* wrote
here, or adopted, rather than one a model chose, so it is exempt from the SSRF floor and the
connection is pinned to that endpoint's own addresses — your
[`url-safety:`](#what-the-network-tools-may-reach--url-safety) lists still judge it, and redirects
are not followed. A `stdio` command is resolved on `PATH` through the same exec fence the tools use,
so what launches is an absolute program that does not live inside the workspace; a server binary the
model could have written is refused at startup rather than run. The one exception is an adopted
project server's own program, admitted only because its content is pinned and checked again before
every launch.

**What a stdio server inherits — `env-allowlist:`.** By default a server your own file names gets
apogee's **whole environment**, every secret in it included, plus whatever `env:` adds; a
Project config's server with no `env-allowlist:` gets the `[]` behaviour below instead. That is
deliberate and not an oversight: you chose the command, at the same trust level as the toolchain
apogee already invokes, and most servers need an inherited `PATH`, `HOME` or runtime variable to
work at all. When you want to run a server you trust *less* than that, name the keys it may see:

```yaml
# ~/.apogee/config.yaml
mcp-servers:
  - name: scratch
    transport: stdio
    command: scratch-mcp-server
    env-allowlist: ["PATH", "HOME", "LANG"]
    env: ["SCRATCH_TOKEN=…"]
```

Only those keys are passed on, with `PATH` scoped away from the workspace so the server cannot be
handed a program the model wrote — the same treatment the built-in `git` tool's environment gets.
`env-allowlist: []` is meaningful and different from leaving the key out: an empty list passes
nothing on beyond what the platform itself needs to start a process. Either way the server's own
`env:` entries are appended **last**, so a variable you set for that server wins over an inherited
one of the same name. Leaving the key out is today's behaviour, unchanged.

The key is read by the **stdio** launch alone. An `sse` or `streamable-http` entry launches no
process, so there is nothing for an allowlist to narrow — set it on one and apogee says so at
startup, naming that entry. It is a notice, never a refusal: the server still connects and its tools
still arrive; the line simply does nothing, and the fix is to drop it or make the entry `stdio`.

**Headers for an http server — `headers:` and `headers-env:`.** A remote server that wants its own
auth scheme, a tenant id or an API token gets it as extra request headers, on the webhook
[reaction's](#reactions--reactions) precedent: `headers:` maps a header name to a literal value,
and `headers-env:` maps a header name to the **name** of an environment variable holding its value,
so a token never has to sit in this file.

```yaml
# ~/.apogee/config.yaml
mcp-servers:
  - name: docs
    transport: streamable-http
    endpoint: https://mcp.example.com/
    headers:
      X-Tenant: acme
    headers-env:
      Authorization: DOCS_MCP_TOKEN   # the variable's NAME, not the token
```

Both are sent on every request to that server's endpoint, and nowhere else. A `headers-env:`
variable is read each time apogee connects to the server, so a reconnect picks up a new value; when
the variable is not set, that connect fails with an error naming the server, the header and the
variable — never a value. An entry is refused at
startup, naming it and the header (never a value), when a header name is not a valid HTTP header
name; when it is one the transport or the protocol sets itself — `Host`, `Content-Length`,
`Content-Type`, `Accept`, `Connection`, `Transfer-Encoding`, `Last-Event-ID` and every `Mcp-*`
name, in any case; when a `headers:` value carries a line break or a NUL; when one header is
configured twice, in either map and in any case; and when a `headers-env:` entry names no
variable. A variable `headers-env:` names is dropped from the environment of every tool subprocess,
exactly as an `api-key-env:` name is, so a command the model chose cannot read the token back out —
a variable a live edit or an adoption adds is scrubbed from that moment, and one an edit drops stays
scrubbed until the session ends. The two keys are read by the **http** transports alone: a `stdio`
entry that sets either is told so at startup, as a notice and never a refusal.

**Logging in to an http server — `auth: oauth`.** A `streamable-http` server protected by OAuth
2.1 — the [MCP authorization
spec](https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization) — takes
`auth: oauth`, and apogee does the login itself rather than wanting a token in `headers-env:`. It
asks the server, learns its authorization server from the server's own answer (protected-resource
and authorization-server metadata, RFC 9728 and RFC 8414) — or, with `issuer:`, checks that the
answer names the one you pinned — registers itself there as a client
(Dynamic Client Registration, RFC 7591) unless you name one, runs a browser login with PKCE, and
keeps the token it gets.

```yaml
# ~/.apogee/config.yaml
mcp-servers:
  - name: tracker
    transport: streamable-http
    endpoint: https://mcp.tracker.example.com/
    auth: oauth
  - name: wiki
    transport: streamable-http
    endpoint: https://wiki.example.com/mcp
    auth: oauth
    client-id: apogee-desktop             # a client registered ahead of time
    client-secret-env: WIKI_OAUTH_SECRET  # the variable's NAME; leave out for a public client
    issuer: https://login.example.com/realms/wiki  # required beside client-secret-env:
```

`client-id:` names a client an administrator registered with the authorization server ahead of
time, for a server that does not let apogee register its own. Register that client with the
redirect URI **`http://127.0.0.1/callback`** and loopback port variance (RFC 8252 §7.3): every
login listens on a free port of `127.0.0.1` chosen when it starts, so the authorization server must
accept any port on that address — there is no key that fixes the port. `client-secret-env:` names
the environment variable holding a confidential client's secret, read at each login and each
connect; it needs `client-id:` and `issuer:`, a variable that is not set fails the login or the
connect naming the server and the variable, and — like a `headers-env:` variable — it is dropped
from the environment of every tool subprocess, from the moment an edit or an adoption names it.

`issuer:` pins the authorization server: its issuer URL, exactly as that server's own metadata
states it — an absolute `http` or `https` URL with a host and no user info, query or fragment,
compared as written once surrounding space is trimmed. A login uses it only if the endpoint's
protected-resource metadata lists it, in any position; otherwise the login stops before it
contacts any authorization server, naming the issuer you set and the ones the endpoint offered
(an endpoint that publishes no such metadata offers only its own origin). A saved token another
authorization server issued is no token for that server: the next connect asks for a new login,
and no refresh is sent. A client secret goes only to the issuer you pinned, never to one the
endpoint picks, so **`client-secret-env:` needs `issuer:`** — an entry with a secret and no
`issuer:` is refused when the file is loaded, and a configuration written before the key existed
adds it to start again: the value is the `issuer` field of the authorization server's metadata
(`/.well-known/oauth-authorization-server` on that server). Without a secret, `issuer:` is
optional, and a public or self-registered client may set it to pin its login all the same.

`auth:` is checked when the file is loaded, and every check is a refusal naming the entry, never a
notice: an ignored `auth:` would leave a server connecting with no credentials while you believe it
authorised. Refused are `auth:` on a `stdio` or `sse` server or an entry with no `transport:`, any
value but `oauth`, `client-id:`, `client-secret-env:` or `issuer:` without `auth: oauth`,
`client-secret-env:` without `client-id:` or without `issuer:`, an `issuer:` that is not such an
issuer URL (the refusal names the key, never its value), and an `Authorization` header in
`headers:` or `headers-env:` beside `auth: oauth` — apogee sends the bearer token itself. Other
headers still ride along. A [Project config](#a-projects-own-config--apogeeconfigyaml) entry
that breaks one of these is dropped with a notice naming it while the rest of the layer loads.

**`apogee mcp login` and `apogee mcp logout`.** `apogee mcp login <name>` runs the login for a
configured `auth: oauth` server and saves its token, replacing any it had; `apogee mcp logout
<name>` deletes the saved token and says whether there was one. Logout makes no network call: the
token is forgotten here, not revoked at the authorization server. Both read the configuration
apogee itself would — `--config` and `APOGEE_CONFIG` included — and refuse a name that is not
configured and a server without `auth: oauth`. Neither needs an LLM server: both work before
`servers:` or `server:` is set, and with a `server:` that names no entry. A server the Project
config proposes is refused until you adopt it: `apogee mcp login` on a proposed one names
`apogee project adopt`, and on one you rejected names its `mcp-servers` row in `/settings`.

**`apogee mcp list`** prints every MCP server the configuration names, one row each: its name, its
transport, its source — `global` for your own config, `project` for the Project config — and, for a
project server, whether it is `adopted`, `proposed` or `rejected` (a global one shows `-`). Only an
adopted project server connects. It reads the same configuration, connects to nothing, and works
before any LLM server is configured. `apogee mcp list` and `apogee mcp login` take `--workspace` to
read another directory's Project config than the current one.

You rarely need `login` by hand. At startup, every `auth: oauth` server with no saved token is
offered the login on the terminal before the TUI opens (`MCP server "tracker" needs an OAuth
login. Log in now? [y/N]`), and so is one whose saved token the authorization server will no
longer refresh or was issued to another client than its `client-id:` now names, or by another
authorization server than its `issuer:` names. Answer anything but yes, or start apogee with stdin not a terminal, and the launch
stops with an error naming `apogee mcp login <name>` — connecting is all-or-nothing, so one server
that cannot log in holds back the rest. (A repo server whose pinned file moved is the one server the
connect skips rather than fails the set over: a notice names it and the moved file, the rest of the
set connects, and the server is proposed for adoption again. One whose pinned file cannot be read is
skipped the same way, its notice saying why, but it is not proposed again: the config re-read that
follows drops it with a notice naming the file it could not read. A skipped server counts as failed
— `/mcp` reads it so, with the cause — and nothing dials it again on its own: adopting it again
does, and so do the `/settings` round trip below and a restart.) Mid-session nothing ever prompts: a reconnect that needs a
login fails and keeps that server's old connection serving, and its transcript note — and the
`mcp-servers:` row in `/settings`, while the pane is open — names the same command.

The login always prints the full authorization URL. On a local desktop, `⏎` opens it in your
browser — nothing opens without that keypress, and only an `https` or loopback `http` URL is
opened — and the browser comes back to the listener on `127.0.0.1`, which ends the login. **Over
SSH**, or on a machine with no desktop, open the URL in a browser on your own machine instead:
after you log in, it lands on a `http://127.0.0.1:…/callback?code=…` address that fails to load,
because that loopback address is your machine's, not the one apogee runs on. Copy that full
address out of the browser's address bar and paste it at apogee's prompt. Whichever arrives first,
the callback or the paste, finishes the login — but only when it carries the `state` this login
sent. A callback or a pasted address for any other login, such as one left over from an earlier
attempt or one another program sends to the listener, is turned away and the login keeps waiting.

**Where the token lives.** apogee keeps one file per server at
`~/.apogee/mcp-auth/<name>.json` (the directory `0700`, the file `0600`, rewritten atomically),
holding the access and refresh tokens, their expiry, the authorization server and the client
registration — everything a refresh needs. It is the one credential apogee writes to disk itself
([ADR 0095](../../.capcom/knowledge/decisions/adr-0095.md)): an API key or a header token
is something you already keep somewhere, and apogee only reads it from where you point, but an
OAuth token is minted by the login and has nowhere else to live. The server's `name` is the file's
name, so it must be a safe file stem — letters, digits, `.`, `_` and `-`, starting with a letter or
a digit. A token is saved against the server's endpoint: change `endpoint:` and the old token is
not sent to the new address — the server needs a new login. A session refreshes an expired token on
its own and saves a rotated refresh token before using it; apogee instances sharing one token take
turns through a lock file beside it, so neither spends a refresh token the other already used.

**Who sees the token.** The bearer token rides the same origin-pinned connection as the headers
above, so it reaches the configured endpoint's own origin and nothing else. The authorization
server is not one you wrote — the MCP server names it, and `issuer:` only decides which named one
apogee accepts — so it gets no share of the endpoint's exemption: every request to it (its
metadata, the client registration, the code exchange, each refresh) runs under the SSRF floor and
your [`url-safety:`](#what-the-network-tools-may-reach--url-safety) lists, with bounded replies, a
30-second timeout and no redirects followed. Only an authorization server on the endpoint's own
origin is reached over the endpoint's pinned connection. A client secret goes only to the
authorization server `issuer:` pins.

**Fixed limits.** Six bounds hold for every server, and none has a key. A tool call that has not
answered after **5 minutes** ends as an error result, `mcp: call timed out after 5m0s`, that the
model can route around; the Turn carries on, and cancelling the Turn still stops the call at once.
A tool description past **8 KiB** is clipped and marked `[mcp description truncated at 8192
bytes]`, so one server cannot flood the tool menu every request carries. And one message from a
server — a stdio JSON value, an SSE event or a plain JSON reply body — past **4 MiB** fails the
read with `apogee: mcp message exceeds the 4 MiB limit`; many small messages pass whatever their
total, so a long-lived SSE stream is never cut. Discovering a server's tools asks for at most
**64 pages** of its tool list and surfaces at most **512 tools**, and a tool whose input schema is
past **64 KiB** is skipped, so a server that never ends its list cannot grow the tool menu without
bound. A list cut short is never silent: the server connects on the tools it did surface, and apogee
says so as a startup notice naming the server and each cause — `apogee: mcp server <name> — tool
list cut short: stopped at 512 tools, skipped 2 tools with a schema over 64 KiB` (`stopped at 64
pages` for the page cap, `1 tool` in the singular) — or, on a reload, as the same clause after that
server's `mcp <name> connected` (or `reconnected`) note.

The block is file-only (no flag, no environment variable) and it is **live**: save the file — or use
`⏎` on the `mcp-servers:` row in [`/settings`](commands.md#the-settings-screen--settings), which
opens your editor because no row can write a list this shape — and apogee reconnects **server by
server**. Only the servers the save adds or changes are dialled, and an unchanged one keeps its
connection and its tools untouched. The dials run in the background, so the screen stays live: the
status line shows `reconnecting MCP…` while a dial runs between turns, a slow or dead server holds back none of
the others, and quitting cancels the dials rather than waiting on them. Each server's tools join
at the next idle moment, mid-turn dials included, and each outcome arrives as a transcript note of
its own: `mcp docs reconnected` (or `mcp docs connected` for a new server, either one ending in
`— tool list cut short: …` when discovery hit a fixed limit above), `mcp reconnect failed: docs: …
— previous connection kept`, or `mcp connect failed: docs: …`. Those notes are not the only
place to look: [`/mcp`](commands.md) reports every server's transport, source, state, tool count and
the cause of its last failure, and the side panel's [`mcp` section](#the-side-panel) shows itself
while a server is dialling, failed or disconnected. A server that dies mid-session — its process
exits or crashes, or its connection drops or breaks — is noticed at once, without waiting for a
tool call: its tools are withdrawn at the next idle moment (a call before then answers that it is
not connected), `/mcp` reads it `disconnected (lost)` with the cause, and the transcript gains one
line, `mcp server docs disconnected (lost): …`. The model is not told, and apogee never reconnects
it on its own: it counts as failed, so the `/settings` round trip below re-dials it. A
`streamable-http` server that keeps no standalone stream open (it refuses the GET for one) holds
no connection between calls, so its death is noticed only on its next call. A server that will not come
back keeps its old connection serving; a new one whose first dial fails stays absent. A removed
server's tools are refused at once. Nothing retries a failed server on its own: a save that changes
it does, and so does the `/settings` round trip, even one that changes nothing, which re-dials
every server whose last dial failed. So does a `url-safety` edit that closes the kept connection of
a server whose reconnect failed while still admitting the endpoint it is configured on. Startup is different: there connecting is all-or-nothing, and
a server that cannot connect stops the launch. A save to the Project config, or an answer to one of
its servers — here or from another terminal — reconnects the same way; a Project config that stops
parsing disconnects its servers, and leaves yours serving, until it parses again.

## Reactions — `reactions:`

`reactions:` is the list of reactions apogee runs on what a session does: each entry gives itself
an `id:`, lists the moments it fires on under `on:`, and takes its action under `run:` — an argv
list run directly (no shell; write `["sh", "-c", "…"]` when you want one) or a mapping naming a
`url:` the JSON payload is POSTed to — or under `advise:` or `gate:`. It is **empty by default**.
A [Project config](#a-projects-own-config--apogeeconfigyaml) may propose reactions of its own in the
same shape; each arms only once you adopt it, and runs under the rules that section lists.
A `run:` reaction is told what already happened, and nothing it prints reaches the model, the
conversation or the saved session. It takes the fourteen notices — the nine standalone notices `exchange-finished`,
`turn-finished`, `file-changed`, `approval-requested` (raised, before you answer; never in a
headless, daemon or `/schedule` run, where nobody is asked),
`approval-decided` (its verdict), `error`, `session-started` (a session started, resumed,
cleared or forked), `compaction-finished` (a compaction fold ran) and `question-asked` (a question
put to you, before you answer; the TUI only), and the five seam-closing notices `pre-request-finished`,
`post-response-finished`, `pre-tool-exec-finished`, `post-tool-result-finished` and
`history-rewrite-finished`. Every key takes the same three shapes — an argv list, a webhook mapping
whose reply body stands where the command's stdout would, or an MCP mapping
`{mcp: {server:, tool:, args:, payload-arg:}}` that calls a tool on one of your
[MCP servers](#external-mcp-servers--mcp-servers), whose text stands there instead. An MCP call
never reaches the Approver, because writing the entry is the approval; only the interactive TUI's
session connects MCP servers, so `apogee headless`, the daemon and a `/schedule` firing leave such
an entry inert with one notice — except a `gate:` one, which stays armed and refuses every call it
gates — and a Project config's entry may name only a server that same
Project config declares ([Calling an MCP tool](reactions.md#calling-an-mcp-tool)). The other two
keys are the ones the loop waits on. An `advise:` reaction — `on:` any of `post-tool-result`, `file-changed`,
`session-started`, `compaction-finished`, `pre-request` and `post-response`, default `timeout:` 10s — is what the model reads, inside
a fence apogee writes that the saved session never carries (secrets redacted, capped at 8 KiB). After
a tool call it runs while the loop waits and its answer is appended to that call's result:
`advise: ["sh", "-c", "gofmt -l \"$APOGEE_REACTION_PATH\""]` on `[file-changed]` tells the model
which file it left unformatted. On `session-started` it starts in the background at the session
boundary and its answer is fenced ahead of your next prompt; on `compaction-finished` it starts as
a fold begins and its answer is fenced ahead of the next user-role message after the fold — your
next prompt, or the note an emergency fold appends mid-exchange — replacing the briefing that same
entry left before. Either message waits only for what is left of the entry's `timeout:`:
`advise: ["capcom", "prime"]` on `[session-started, compaction-finished]` briefs every session with
the repository's open issues and briefs it again after every fold. On `pre-request` it runs while
the loop waits, before every request is sent, and on `post-response` after every reply; its answer
is fenced on the tail of that request, or of the exchange's next one — trailing a tool result,
leading your prompt, or as a message of its own after a reply — and on that request alone. It is
off under `bypass:`; a
command, webhook or MCP tool that answers nothing changes nothing, and one that fails changes nothing but is
reported to you. A `gate:` reaction — `on: [pre-tool-exec]` — is asked before a tool call runs,
as an approval stage ahead of you (under `bypass:` too, default `timeout:` 5s): the first line it
prints, or its webhook or MCP tool answers, is `allow`, `deny` or `ask`, the rest is its reason.
`gate: ["check-tool-call"]` refuses the call with a `deny`, and the model reads only
`tool call denied by reaction <id>`; an `ask` forces the approval prompt, `reaction <id> asks:
<reason>`, which an unattended run denies; an answer that is missing, malformed, late or crashed
counts as `ask`, and an `allow` changes nothing the mode already decided. A Moment a key cannot
take is refused at startup by a sentence naming the key and what it does take.

```yaml
# ~/.apogee/config.yaml
reactions:
  - id: notify
    on: [approval-requested]
    run: ["notify-send", "apogee is waiting for an answer"]
    timeout: 10s
  - id: ci-bell
    on: [file-changed, exchange-finished]
    run:
      url: https://hooks.example.com/apogee
      headers:
        X-Source: apogee
      headers-env:
        Authorization: APOGEE_REACTION_TOKEN
    workspace: ~/code/apogee
    enabled: true
  - id: unformatted
    on: [file-changed]
    advise: ["sh", "-c", "gofmt -l \"$APOGEE_REACTION_PATH\""]
  - id: prime
    on: [session-started, compaction-finished]
    advise: ["capcom", "prime"]
  - id: no-force-push
    on: [pre-tool-exec]
    gate: ["check-tool-call"]
```

`timeout:` bounds the command and the POST alike and defaults to 30s under `run:`, 10s under
`advise:` and 5s under `gate:`, one `timeout:` binding every reaction its entry arms; `workspace:`
scopes an entry to one workspace, leaving it inactive at every other; `enabled: false` parks an
entry without deleting it. Header values are literal (`headers:`) or read at send time from the environment
variable a `headers-env:` entry NAMES, so a token never has to sit in this file. Ids must be unique,
and an id that is one of the seven Floor-guard keys is refused, as is `context-fill-notice`, the
engine's own built-in advise reaction — it is switched with its own top-level key, never with an
entry here. `hooks:` is this key's earlier name, with
`name:`/`events:`/`command:`/`webhook:` where this block writes `id:`/`on:`/`run:`; a file that
still carries it is folded into `reactions:` at startup, once, and told so — the previous file is
kept beside it as a `.bak-<timestamp>` sibling, and comments written inside the old block are only
in that copy.

The block is file-only (no flag, no environment variable) and it is **live in the interactive TUI**:
save the file — or use `⏎` on the `reactions:` row in [`/settings`](commands.md#the-settings-screen--settings),
which opens your editor because no row can write a list this shape — and the running session swaps
its reactions over, as it does when the Project config changes or one of its reactions is answered.
A headless run reads the list once, at start; the daemon reads yours once, and each firing's
workspace's adopted project reactions at that firing. The full reference —
every payload field, the exec posture, the webhook contract, the MCP call, the advice fence, the gate protocol,
`workspace:` matching, and what happens when a reaction fails or falls behind — is on the
[Reactions](reactions.md) page.

## Skills a repository ships — `use-project-skills:`

A **skill** is a folder holding a `SKILL.md` — frontmatter naming it, and a Markdown body of
instructions. Apogee always scans two places for them: your global library at `~/.apogee/skills`,
and the project's own `.apogee/skills`. That one sits at the project root — the nearest folder
holding a `.apogee/`, from the workspace up to its git top-level (never your home folder) — so a
session started in a subfolder of the project still finds the project's skills; outside a
repository it is the workspace's own. `use-project-skills:` (default `true`) adds three more: the
workspace's bare `skills/` folder — the convention a repository follows when its skills are meant
for whichever agent shows up — and the folders two other agents keep at the project root, Claude
Code's `.claude/skills` and GitHub Copilot's `.copilot/skills`. A skill written for either reads
as it is: apogee takes its `name:` as the id and its `description:` as the summary, and ignores
the keys it does not know. Only the project's copies are read — your home-level `~/.claude/skills`
and `~/.copilot/skills` never are, and neither is scanned in a session whose workspace is your
home folder.

When two folders offer the same id, the first in this order wins and the menu offers it once:

1. `~/.apogee/skills` — your global library
2. the workspace's `skills/` (only when `use-project-skills` is on)
3. the project root's `.apogee/skills`
4. the project root's `.claude/skills` (only when `use-project-skills` is on)
5. the project root's `.copilot/skills` (only when `use-project-skills` is on)

Apogee's own folders rank above the other agents', so a repository that ships one skill in both
`.apogee/skills` and `.claude/skills` — a canonical copy and a pointer Claude Code follows to it —
serves the `.apogee/skills` copy and lists the other as shadowed.

```yaml
# ~/.apogee/config.yaml
use-project-skills: false
```

Know what that turns on. A skill is prompt text somebody else wrote: it appears in your `/` menu,
and invoking it prepends the author's instructions to the message you send. Cloning a repository
therefore means accepting that its skills are on your menu, one keystroke from your next message
— read them the way you read its build scripts. Two things bound the trust. Your own library wins
every id collision ([ADR 0032](../../.capcom/knowledge/decisions/adr-0032.md)), so
a repository can contribute a **new** skill id but can never quietly replace one you invoke by
muscle memory; the copy it displaced is recorded rather than dropped, and
[`/skills`](commands.md) names both the live one and the shadowed one. Each skill there carries
the folder it came from — `library`, `workspace` for `skills/` and `.apogee/skills`, `claude` for
`.claude/skills`, `copilot` for `.copilot/skills`, `shipped` for
[apogee's own](#skills-apogee-ships--use-shipped-skills) — so a skill written for another agent
says so.
And the skill folders the model may read are mounted **read-only**, by their resolved real path —
a `skills/` that is a symlink pointing out of the workspace, or an `.apogee/skills`,
`.claude/skills` or `.copilot/skills` that is one pointing out of the project root, is neither
loaded nor mounted, so a repository cannot use one to widen what the file tools can reach.

The flip is live: commit the `use-project-skills` row in `/settings`, or save the file, and the
sources are re-scanned there and then — the `/` menu changes in the session you are already in.
[`/skills`](commands.md) lists what was discovered and where each one came from, and a skill body
may write [`{{SKILL_DIR}}`](commands.md#skill_dir-in-skill-bodies) to name the files bundled
beside its own `SKILL.md`.

## Skills apogee ships — `use-shipped-skills:`

Apogee carries a small set of skills of its own, compiled into the binary rather than installed:
there is no folder to look in, nothing to keep up to date, and they simply appear in the `/` menu
beside the ones you wrote. `use-shipped-skills:` (default `true`) is the switch that leaves them
out.

There are five. Four cover the working habits a model most often needs reminding of rather than
anything about apogee itself, and the fifth, `audit`, is a recipe — a code audit the engine runs
as a workflow rather than a playbook the model follows:

| Skill | What it is for |
| --- | --- |
| `debugging` | Chase a bug down in four steps — reproduce, isolate, fix the cause, verify |
| `planning` | Restate the goal, enumerate the steps, then execute one at a time |
| `code-review` | Correctness first, with a real trigger and a verified finding for every remark |
| `commit-hygiene` | One logical change per commit, a message that says why, checks run first |
| `audit` | Audit code for the issues that matter: split the scope to fit, review it through five lenses, verify every claim, write one report — `/audit internal/`, optionally with `focus=bugs`, `security`, `tests` or `standards` |

The first four are attached the way any skill is — write `/debugging` in your message, or pick it
from the `/` menu; a message that opens with `/audit` starts the audit instead, and its result lines
reach the model with your message. [`/skills`](commands.md) lists all five beside the ones you
installed yourself.

The model can also reach one on its own, through a tool called `load_skill`. It takes a skill id,
or a few words describing the task when it does not know one, and gets back that skill's
instructions — or, when nothing clearly matches, a short list of ids to ask again with. It searches
the same catalogue you see in `/skills`, so a skill you wrote is as reachable as one apogee ships,
and nothing about the catalogue is put in front of the model until it asks: no ids, no summaries
and no bodies ride along in every request. The tool is on by default and is an ordinary entry in the
`tools:` roster near the top of this page — `tools.disabled: [load_skill]` closes the door,
globally or for one model.

```yaml
# ~/.apogee/config.yaml
use-shipped-skills: false
```

They are the **weakest** claim on a skill id in the system — below your global library, below the
project's folders, below everything on disk. A skill of the same id anywhere else wins, and the
shipped copy is recorded as shadowed rather than dropped, so writing your own `debugging` replaces
apogee's without your having to switch anything off. That is the same collision rule
[ADR 0032](../../.capcom/knowledge/decisions/adr-0032.md) states for the folders,
with the shipped source added at the bottom. `/skills export <id>` is the shortcut for exactly
that: it writes apogee's copy into `~/.apogee/skills/<id>/` for you to edit — see
[Slash commands](commands.md#slash-commands).

The flip is live, exactly like `use-project-skills:` above: commit the `use-shipped-skills` row in
`/settings`, or save the file, and the catalog is re-scanned in the session you are already in.
It is file-only — no flag, no environment variable — and it reads the same in every Driver, so a
`/skill` token in a [headless](headless.md) prompt or a [daemon](daemon.md) Firing resolves to the
same body your session resolves.

## The terminal UI — `ui:`

A library grows past what anyone can recall, which is exactly where a menu you have to open stops
helping. While you type, apogee ranks the skill catalog against your draft and names the skills
that clearly fit, up to three, in a one-row band above the input box; `⇥` opens the `/` menu on
exactly those. It is on by default, and the flip is live: commit the `ui.skill-suggestions` row in
`/settings`, or save the file, and the band goes — or comes back — in the session you are already
in. The keys, the spent-once rule and what the row looks like are on the [commands
page](commands.md#suggested-skills).

```yaml
# ~/.apogee/config.yaml
ui:
  skill-suggestions: false
```

What the matcher reads is each skill's **id, display name, summary and `triggers:`** — never its
body. That is what keeps ranking a large library cheap, and it is also the whole of what suggestion
touches: the catalog stays on this side of the wire, and a skill reaches the model only when you
invoke it with `/id`
([ADR 0061](../../.capcom/knowledge/decisions/adr-0061.md)).

Twenty more keys live under `ui:`. Ten of them change how the screen looks rather than what it
says; the other ten, `ui.notify`, `ui.inspector`, `ui.stall-after`, `ui.git-fetch`, the footer's
layout and colours, `ui.footer.rows` and `ui.footer.colors`, and the side panel's,
`ui.side-panel.show`, `ui.side-panel.width`, `ui.side-panel.sections` and `ui.side-panel.folded`,
come further down.
`ui.spinner` names the animation the status line runs while a turn is in flight: `snake` — the
default — `glitter`, or `classic`. The same animation is the busy indicator outside a turn: while
an idle session waits on something slow — a `/model` profile load, a footer git action, a
`/sessions` record load, a bare `/rename`, the first heartbeat, an MCP server's reconnect
(`reconnecting MCP…`) — the status line shows it beside
that wait's word and a clock (`⠶⠶ loading qwen3… · 01:04s`), and the `loading…` row of a pop-up
still reading its list turns it too. A name that is none of those is a startup error rather than a
fallback, because a misspelt spinner is a typo you want told about, not silently ignored.
`ui.spinner-color` is a separate bool, on by default, that runs a slow colour loop over whichever
glyph the spinner draws; it is deliberately independent of `ui.spinner`, so all six combinations are
yours to pick.

`ui.glyphs` picks the symbols the screen is drawn with: `unicode` — the default, the look the rest
of this manual describes — or `safe`, for a terminal whose font lacks some of those symbols and
draws boxes or blanks in their place (VS Code's integrated terminal with GPU acceleration turned
off is a common case). `safe` swaps every mark apogee draws for one nearly every font carries, each
the same width as the one it replaces, so nothing on screen moves: `♦` for the `✦` star, `›` for
the `❯` prompt, a `·` leader for `⋯`, `►` for the `▶` fold indicator, `√` for `✓`, `»` for the `⧖`
interjection, `?` for the `◷` of a side-panel sub-agent waiting on an approval, the side panel's `●` pin of a
pinned section as `•`, its `▸` current task and viewed run as `>` and its `↳` sub-agent write as
`»` (its `○` is the same in both sets), `≡` for the `▤`
presented document, `@` and `+` for the `⟳` and `⑂` `/sessions` tags, `x` for `✗`, the footer's
rungs as `□ plan`, `○ ask before`, `√ allow edits` and `►► auto`, `[x]` for a ticked option in an
open `ask_user` pane, and the status-line spinner — every style — as a one-column `| / - \` turn
instead of braille. These keep their shape: the key hints
(`⇥ ⇧ ⌃ ⌥ ⌫ ⏎ ␣`); the `Δ ↓ ↑` marks of the footer's git counts; the `[✔]` of the task-list cards
and of a recorded `ask_user` exchange, which the model reads back and the session record keeps;
the `⋯⋯⋯⋯⋯⋯⋯⋯` rule between the regions of an edit's stacked diff, which is drawn into the
edit's saved result; the `▼` of an open block or side-panel section; and the line and block
drawing — the side panel's `│` separator, the scroll bar, the sub-agent rails and table rules,
navigation mode's `▌` cursor and the `█` cells of the context gauges. A value other than those two is a startup
error. The switch is live: commit the row in `/settings` and the whole transcript repaints in the
other set.

`ui.show-scrollbar` — on by default — paints the scroll bar on the transcript, on any popup that
overflows and on the prompt box while your draft overflows it, and reserves the column it hangs in;
off, that column goes back to the text. The flip is
live, like `ui.skill-suggestions` above it: commit the row in `/settings` and the screen re-lays
itself in the session you are already in.

`ui.task-list-open` — on by default — is whether the task-list cards in the transcript start open,
every task row painted, or folded to their counted `✦ Tasks (done/total)` header. It is one
choice for every task-list card in the session, and it is a `ui:` key apogee writes as well as
reads — as it does `ui.tools-open` below and the `ui.color-scheme` a `/color-scheme <name>` switch
saves: clicking a card folds — or opens — them all and records the flip in `config.yaml`
silently, so the next session starts the way you left this one; only a write that fails is
mentioned. The row shows in `/settings` like the rest, and a hand-edit applies live.

`ui.tools-open` and `ui.tools-fold-over` do the same for the `✦ Tools` umbrella tool calls
are grouped under — a single call too, as a group of one (`✦ Read 1 file` over the call's own
block). Every umbrella's header is its *Group summary* — what the calls
did, in plain words: `✦ Read 3 files, ran 4 commands, edited 2 files +18 −5 · 1 failed`, the
diffstat summed over the edits and any failed or denied calls counted in red. While a call is
still running, its phrase reads in the present tense (`Reading 2 files`). On a narrow terminal the
header gives up detail in a fixed order: the phrases after the first two become `and 2 more`, then
the diffstat goes, then the header falls back to `Tools (N calls)`; the failed and denied counts
stay. Every umbrella folds
to that one header line — `▶` folded, `▼` open — from a click on that header, whether the Turn is
running or finished, in the transcript or inside a sub-agent's run view. An umbrella with more type
rows than `ui.tools-fold-over` is *large*, and — while it is still running, once you have clicked
it or opened one of its tools, or whenever `ui.tools-auto-collapse` below is off — a large umbrella
is folded unless `ui.tools-open` is on. `ui.tools-open` is **off by default**,
so a large umbrella starts folded out of the box; like `ui.task-list-open` it is one choice for
every large umbrella in the session, and it is written as well as read: clicking a large umbrella's
header folds — or opens — them all and records the flip in `config.yaml` silently. A small umbrella
folds on its own, for this session only: nothing is written, and it starts the next session open.
`ui.tools-fold-over` defaults to `5`; `0` means no umbrella is ever large, so none follows
`ui.tools-open` (each still folds on its own from its header), and a value below zero is refused —
in `/settings` at the keystroke, in the file at startup.

`ui.tools-auto-collapse` — **on by default** — folds finished tool work to one line: a
*settled* umbrella to its summary line, whatever its size and whatever `ui.tools-open` says — a
single tool call included, as a group of one (`✦ Read 1 file`, `✦ Ran 1 command`) — and a settled
`✦ Sub-agents (N)` or `✦ Skill (N)` group to its header line, a single delegation or skill fetch
included (`✦ Sub-agents (1)`, `✦ Skill (1)`). A
block is settled once everything in it has finished — every call returned, every sub-agent
reported — and the conversation has moved past it: the model has started writing its next reply
or narration (it folds as that text first shows, not once the reply lands), or a note, a further
block or your next message comes after it, or the Turn has ended. The model's next step adding
another call does not count: a burst of steps that each make a call keeps one block open and
growing until something follows it, and the model only thinking leaves it open too. One still
running, or still waiting for the rest of its step's calls, stays as it is. Once the reply text has
folded a block it stays folded, even if that text is withdrawn and a call joins the block after
all, unless that call is waiting on you — a question to answer or a call to approve — which opens it
until you have answered. An umbrella that grows past `ui.tools-fold-over` type rows before it
settles follows `ui.tools-open`, as any large umbrella does. A block you have touched — clicked its header, or opened one of its
tools or members — is left alone from then on, and stays as you left it when the model's next step
adds a call to it. Clicking a folded one opens that one only, for this session — a single call
opens to its summary header over the block it always showed, and a further click on that header
folds it again — and nothing is written, not even `ui.tools-open`, so a resumed session shows every
such block folded again. Turn it off and every umbrella follows `ui.tools-open` and
`ui.tools-fold-over` alone, so a single call's group starts open; the summary header stays either
way. A Sub-agent or Skill group's header folds the group from a click whether this is on or off
(`▼` open, `▶` folded), for the session only, as a small umbrella's does. A task-list card never
folds this way.
The row shows in `/settings`, and a hand-edit applies live.

`ui.pointer-shapes` — **off by default** — lets apogee change the mouse pointer to show what a
click does where it rests: an I-beam over the input box and the transcript's text, a hand over a
row or a block a click opens, folds or picks, and the ordinary arrow everywhere else. It needs a
terminal that understands OSC 22 pointer shapes and answers apogee's query for them — kitty,
Ghostty, WezTerm and foot among them. A terminal that does not answer keeps its own pointer and
gets nothing more from apogee, and that includes every terminal reached **through tmux**, which
does not pass the query on: under tmux the setting stays off whatever it says. It is purely visual —
nothing about it reaches the model. The flip is live: commit the row in `/settings` and apogee asks
the terminal then.

`ui.color-scheme` names the palette the screen is drawn in. It defaults to `dark`, `light` is the
other built-in, and any `~/.apogee/schemes/<name>.yaml` joins them under its own file name —
shadowing a built-in that shares that name, which is how you re-cut `dark` without renaming it. A
scheme apogee cannot find warns and falls back to the default rather than refusing to start, so a
config you carried to another machine still opens. What it will not take is a **path**: the key names
a scheme, not a file location. `/settings` refuses a path-spelled value at the keystroke, before it
can reach the file; one already written into `config.yaml` is treated like any name apogee cannot
resolve — it warns and falls back to the default palette rather than refusing to start.

```yaml
# ~/.apogee/config.yaml
ui:
  spinner: glitter
  spinner-color: false
  glyphs: safe
  show-scrollbar: false
  color-scheme: light
```

`ui.notify` is how apogee tells your terminal it is waiting on you — an approval or a question
prompt has opened, and the run is stopped until you answer. `bell` — the default — rings the
terminal bell, which most terminals and tmux turn into a sound, a flash or a flagged tab; `osc9`
sends an OSC 9 desktop notification naming what is waiting, for a terminal that shows one (iTerm2,
WezTerm and Ghostty among them; inside tmux it is passed through to the outer terminal, which needs
tmux's `allow-passthrough` on); `both` sends the two, and `off` sends nothing. A turn that
finishes or fails signals the same way, but only while your terminal reports its window out of
focus. Any other value is a startup error. The switch is live: commit the row in `/settings` and the next prompt signals the
new way.

```yaml
# ~/.apogee/config.yaml
ui:
  notify: osc9
```

`ui.inspector` sits beside them, off by default: on, it captures the raw request and response traffic
that `/inspect` then shows you. The observer is installed while the engine is built, so an edit here
is honoured at the **next start** — until then the row goes on reporting what this run is actually
capturing, which is the key's contract rather than a write that failed. The quiet-turn threshold,
`ui.stall-after`, is a `ui:` key too; it is described [with the effort dial](#how-hard-a-model-thinks--effort)
whose long silences it is there to report.

`ui.git-fetch` — on by default — lets apogee run `git fetch` in the background every so often while
you work in a git repository, so the footer's `↓` count, the commits your branch is behind its
upstream, sees commits pushed since you last fetched. It is the one `ui:` key whose effect leaves
the screen: a fetch **talks to your remote over the network and writes your remote-tracking refs**
(`origin/main` and the like — never your own branches or your working tree). The fetch never
prompts: it starts with no terminal to ask on, so a remote that wants a password or a passphrase
simply fails it, and the footer keeps the counts it had. Off, the counts are only what the
repository already knows. The flip is live: commit the row in `/settings` and the next poll fetches,
or does not.

```yaml
# ~/.apogee/config.yaml
ui:
  git-fetch: false
```

`ui.footer.rows` lays the footer out: a list of one or two rows, top to bottom, each a list of the
segments it shows, left to right. The segments are `host` (the upstream), `model`, `effort`, `mode`
(the permission-mode marker), `workdir`, `git` (the branch and its counts) and `spend`; each may
appear at most once, and `mode` must appear exactly once — its marker sits at the right edge of the
row that names it. The default is two rows, `[[host, model, effort, mode], [workdir, git, spend]]`:
the upstream above, the workspace below. `[[host, model, effort, workdir, git, spend, mode]]` is the
one-row footer, every segment on a single line.
A list of no rows or more than two, an empty row, a name that is not a segment, a name given twice,
or a list without `mode` is a startup error that names the key and the value. It lives in a nested
`footer:` block, so `/settings` shows it but does not edit it — `⏎` on its row opens the file, and
the saved layout redraws the running session's footer at once. Like
every `ui:` key it is global-only: a Project config that sets it is ignored, with a notice.

```yaml
# ~/.apogee/config.yaml
ui:
  footer:
    rows: [[host, model, effort, workdir, git, spend, mode]]
```

`ui.footer.colors` paints a footer segment in a colour-scheme role of your choosing instead of its
own tone: a map from `host`, `model`, `effort`, `workdir`, `branch` or `spend` to the name of a role
a scheme file sets — `success`, `warning`, `footer-accent`, `user-text` and the rest of the
vocabulary a `~/.apogee/schemes/` file speaks (`ui.color-scheme`, above) — never a raw colour, so an
override follows a switch of scheme. By default nothing is overridden: the footer is muted except where a colour means
something — the git counts (a changed-path `Δ` or a behind `↓` in `warning`, an ahead `↑` in
`success`, a zero count muted), the model, in the scheme's `footer-accent`, and on the `auto` rung
the mode marker's confinement word: `confined` in `success` green, `unconfined` in `error` red, and
`gated` in the mode's own colour. `branch` names the git
segment's branch alone; its counts keep the tones their meaning gives them. The mode marker and the
offline marker are not segments you can override: they carry the session's state, and stay the
loudest things on the footer. A segment that is not one of the six, `mode` or `offline`, a segment
named twice, and a role no scheme declares are startup errors that name the key and the value —
unlike an unknown role in a scheme file, which is skipped with a warning, because the role names are
built into apogee and an unknown one is a typo. Like `ui.footer.rows` it lives in the `footer:`
block, edited in the file, and a saved change repaints the running session's footer at once in the
scheme it is drawn in; it is global-only too.

```yaml
# ~/.apogee/config.yaml
ui:
  footer:
    colors: {model: success, branch: warning}
```

`ui.side-panel.show` is when the side panel is drawn: a column right of the transcript that shows
the sub-agents at work, the task list, the files changed this session, the usage and the MCP
servers ([ADR 0110](../../.capcom/knowledge/decisions/adr-0110.md)). `auto` — the default — draws
it on a window of at least 137 columns, `on` on one of at least 117, and `off` never. Any other
word is a startup error that names the key. It lives in a nested `side-panel:` block, and
`/settings` edits it. What the panel shows, and what a click on it does, is under [The side
panel](#the-side-panel) below.

`ui.side-panel.width` is the panel's width in columns: a whole number of 24 or more, default 44. A
window too narrow to leave the transcript 60 columns beside a panel that wide draws the panel
narrower, without changing the setting. With the width unset, the default 44 narrows sooner: where
it would leave the transcript fewer than 100 columns (80 in `on`). A width below 24 — `0` included
— or one that is not a whole number is a startup error that names the key. It lives in the same
`side-panel:` block, and `/settings` edits it, live.

`ui.side-panel.sections` lists the panel's sections in the order it shows them — `sub-agents`,
`tasks`, `changed-files`, `usage` and `mcp` — each in a mode: `pinned` (always shown), `auto` (shown while
it has something live) or `hidden` (never shown). The default is every section `auto`, in that
order. A section the list leaves out follows the ones it names, in `auto`, so a list written before a
section existed still loads. A name that is not a section, a mode that is not one of the three, and
a section named twice are startup errors that name the key and the value. Like `ui.footer.rows` it
is edited in the file, and the saved list reaches the running session at once; like every `ui:` key
both are global-only.

`ui.side-panel.folded` lists the sections whose bodies are folded under their headers, by the
same names — `[usage, mcp]` keeps those two folded. The default folds none. The order is not
significant and a name given twice counts once; apogee writes the list back in the panel's
default section order. A name that is not a section is a startup error that names the key and the
value. Folding or opening a section in the panel writes the list to your global config, silently,
as a task-list card's fold writes `ui.task-list-open`; it is not a mode, so it leaves
`ui.side-panel.sections` alone. Like that list it is global-only and edited in the file, not in
`/settings`.

```yaml
# ~/.apogee/config.yaml
ui:
  side-panel:
    show: on
    width: 44
    sections: [usage: pinned, tasks: auto, changed-files: auto, sub-agents: hidden]
    folded: [usage, mcp]
```

`triggers:` is the lever a skill's author has over this. It is an optional top-level frontmatter
key — a YAML list, or one comma-separated string — naming the phrases somebody would actually type
when they want the skill:

```yaml
---
name: Brew release
description: Cut a release and publish it to a Homebrew tap.
triggers:
  - cut a release
  - publish to homebrew
  - bump the formula
---
```

Write them the way a request is worded, not the way the skill is titled: front-load the words a user
types, and keep each phrase to the words that carry the meaning. A phrase matches **whole words, in
order, side by side** once the small connecting words are set aside — `cut a release` hits "can you
cut the release for me" and does not hit "release notes" — so a phrase made only of common words
never hits at all. A hit does two things at once: it lifts the skill above ones matched by wording
alone, and it admits the skill on its own, with no other evidence required — the only floor left is
the general one, that a draft carry at least three words before anything is suggested.
Phrases are lowercased and their whitespace normalised, capped at 64 characters each and 32 to a
skill, and `/skills` lists them back so you can see what a skill declared.

### The side panel

On a wide terminal apogee draws a panel on the right of the transcript, 44 columns wide unless you
drag it wider or narrower (`ui.side-panel.width`), that keeps the
session's live state in view: the sub-agents at work, the task list, the files changed this session,
the usage and the MCP servers. It is a glance, not a workspace: the views it summarises (a sub-agent's run view,
the task-list card, `/usage`, `/mcp`) stay where they were, and the keyboard reaches it through
[navigation mode](commands.md), the same bar `⌥↑`/`⌥↓` light on the transcript.

**When it shows.** Under `ui.side-panel.show: auto` (the default) the panel appears once the window
is at least 137 columns wide, which leaves the transcript 100; under `on`, from 117 columns, leaving
80; under `off`, never. Those widths hold whatever width you give the panel. The panel appears or
vanishes only when the window crosses that width or you change the setting, and it changes width
only when you resize it — nothing inside it moves the transcript's edge, so live content never
re-wraps your conversation. It takes the rows above the session-name rule; the status line, prompt box and
footer keep the full width. With nothing to show it reads `nothing live`.

**On a narrower window** (and `show` not `off`) the panel is not docked, but you can still open it
over the right edge of your conversation: press `→` in navigation mode, or type bare `/panel`. It
opens at its usual width — narrowed to the window if need be — with the bar on one of its rows, and
it does not re-wrap your conversation underneath. It stays open while the bar is in it: `←`, `esc`,
a click outside it (which then does what it would have done anyway) or opening one of its rows
closes it. Clicks inside it work as on the docked panel; it has no separator to drag.

**Its sections**, in the order `ui.side-panel.sections` lists them, each under a `<pin> <Title> (<summary>) ⋯ ▼`
header led by its pin glyph — `○` for `auto`, `●` for `pinned` — whose dotted leader runs to the
fold indicator at the right edge, as a tool block's header does: `▼` open, `▶` (`►` under
`ui.glyphs: safe`) while the section has rows it is not showing, folded by you or for want of room:

| Section | Shown in `auto` while | Each row |
|---|---|---|
| `sub-agents` | a delegation is queued or running, and for 30 s after the last one ends | the status line's spinner while it runs, `○` queued, `◷` `waiting` while an approval it asked for is showing or queued, `✓` done, `✗` failed; its name, phase, elapsed time and context fill |
| `tasks` | the task list has an unfinished task | `✓` done, `▸` the current task (the first unfinished one), `○` still open |
| `changed-files` | a file written at any depth is still listed: not deleted since, and still on disk | `↳` before the path when a sub-agent wrote it; the path, trimmed from the left to fit; `+N −M` lines where the edit reports them |
| `usage` | the context is at least 50% full | the fill as the status line's gauge shows it (`20k/32k 62%`), its bar on the next row across the panel's full text width (left out where fewer than 10 columns remain for it), the system / tools / history split, the `prompt` and `completion` tokens, the `cached` share of the prompt and the `cost` — in `/usage`'s words, a zero left out rather than shown as `0`. The bar's filled part is coloured by what fills the context — system, tools, history, from the left — and the words `sys`, `tools` and `hist` in the split wear the same colours |
| `mcp` | an MCP server is dialling, failed or disconnected | the server's name, then its state and its tool count at the right edge (`docs` … `connected · 12 tools`); the count is left off while no connection serves, and kept while a failed reconnect's previous connection still does |

A header's title is bold in the tone a tool block's label wears, its summary muted beside it. The
`usage` header shows its percentage only while the section is closed (`▶`), since its first row
shows it otherwise. The
`sub-agents` header counts the running runs bare and names the others only while there are some —
`○ Sub-agents (2)`, `(2 · 1 queued)`, `(1 queued)`, then `(3 done)` once none is active (a failed
run is counted there; its row carries the `✗`) — and carries no count before the first run.
A row's facts are coloured as the transcript colours the same facts: a file's `+N −M` in the tone a
tool block's counts wear, a finished sub-agent's `done` green, and every failure — a sub-agent's
`✗` and `failed`, an MCP server's `failed`, here and in `/mcp` — in the transcript's red.

The `mcp` section's header counts the servers that are not connected, by state (`○ MCP (1 failed)`,
`2 dialling · 1 failed`), and the section hides again once every server is connected. Its server
names are shown with terminal escapes stripped. Only apogee's own file tools count as changes: **a file changed through the `terminal` tool is not
shown**, and neither is a write that failed. A file `delete_file` removes drops out of the list, and
so does a listed file that is gone from disk any other way (a `terminal` `rm`, a `move_file`
source, `/undo`): apogee looks for the listed files again at the end of each turn and between
turns, and shows a file again once it exists. Under `ui.glyphs: safe` the done mark is `√`, the failed one `x`, the waiting one `?`, a pinned
section's `●` is `•`, the current task's `▸` is `>` and a sub-agent write's `↳` is `»`; `○` stays.

A blank row parts each section from the one above it, and every section's rows are indented under
its header, their marks in one column and their text in the next, so the text of every section
starts in the same column.

When the sections need more rows than the panel has, the blank rows between them are dropped
before any section folds; pinned sections get their rows first, then
the `auto` ones in list order; a section you folded keeps to its header however much room is left. A section that does not get its full height folds to its header
(`○ Tasks (2/5)`) and wears `▶`. Click such a header to open it: it takes its rows ahead of the
`auto` sections for the rest of the session — the last `auto` section folds instead — without
writing anything to your config; clicking it again folds it and saves the fold. When not even every
header fits, the last ones are left out and the bottom row reads `+N more`. The panel never scrolls.

**The mouse.** A click on a sub-agent row opens its run view; on a task row it unfolds the
task-list card and scrolls to it; on a changed-file row it unfolds that write's tool block (opening
the run that wrote it); on the usage section it opens `/usage`; on the mcp section it opens `/mcp`.
When the call a row points at sits in a folded `✦` group, that group alone opens, and
`ui.tools-open` is not changed.
A click on a header's pin glyph — its first cell — toggles the section between `pinned` and `auto`
and saves `ui.side-panel.sections` to your global config. A click anywhere else on a header folds
the section to its header, or opens it again, and saves `ui.side-panel.folded` silently, so the
fold survives a restart (opening a section that only lacked room saves nothing, as above); it works
while watching a session too, and a save that fails says `side-panel.folded: not saved` and keeps
the fold for the session. Dragging the panel's separator — the `│` on its left edge, or the one
column right of it — resizes the panel: the panel and your conversation re-wrap as you drag, and
the separator lights up in the accent colour while you hold it. The panel stays at least 24 columns
wide, and leaves the transcript 60 columns and its scroll bar, under `auto` and `on` alike. Letting
go saves the new width as `ui.side-panel.width` to your global config; a double-click on the
separator puts back the default 44. A window too narrow for the width you chose draws the panel
narrower without changing the setting, and a window grown back draws your width again. Blank cells
and the mouse wheel do nothing there.

**Run view.** While a sub-agent's run view is open, the tasks, changed files and usage are that
run's, and the usage fill matches the status-line gauge; the sub-agents section still lists every
run and marks the viewed one with `▸`, and the mcp section still shows every server, since the
servers belong to apogee rather than to any one run. `esc` back to the conversation gives the panel back to the
top level.

**From the prompt.** `/panel on`, `/panel off` and `/panel auto` set `ui.side-panel.show`;
`/panel pin <section>`, `/panel unpin <section>` and `/panel hide <section>` set one section's mode;
`/panel width <n>` sets `ui.side-panel.width` to `<n>` columns, and `/panel width reset` returns it
to the default 44. Bare `/panel` reports the settings in force and says when the window is too
narrow to dock the panel — and then also opens it over the conversation, with the bar on its first
row, when it has something to stand on. Every change is saved to your global config ([commands](commands.md)).
The width has no key of its own: drag the separator or use `/panel width`.

**The keyboard.** `⌥↑`/`⌥↓` start navigation mode on the transcript, and `→` moves its bar into
the panel — `⌥↑`/`⌥↓` start it in the panel when the transcript has nothing to stand on. There
`↑`/`↓` walk the stops: every section header twice — its pin glyph, then its title — each sub-agent
row and changed-file row, and the tasks body, the usage rows and the mcp rows as one stop each. The bar's row is marked with a `▌` in the blank
column right of the separator as well as in colour; on a header, the colour covers only the pin
glyph or only the title, whichever stop the bar is on. `⏎` is the click on that stop, under the same
rules as the mouse: on a header's pin it toggles the section between `pinned` and `auto`, on its
title it folds the section or opens it again, and either way the bar stays; anything it opens ends
the mode. `^x` on a sub-agent row stops that run, and `←` takes the bar back to the transcript row it
left; `esc`, or typing your next message, leaves the mode
([commands](commands.md)).

**Watching and resuming.** [Watching](sessions.md#watching-a-live-session) a session paints that
session's panel, drawn by your own window and setting. The width is your own too: dragging the
separator, its double-click and `/panel width <n>` or `/panel width reset` work while you watch,
exactly as outside a watch. The other `/panel` forms and a click on a pin glyph are not available
while you watch. A
resumed session's panel shows its stored task list, changed files and usage; its sub-agents section
starts empty. `/clear` empties the panel, except the mcp section: the servers stay connected across
`/clear` and a resume, so their rows stay. While watching, the mcp section shows the watched
session's servers.

## Keeping the window from overflowing — compaction and pruning

Automatic context **Compaction** keeps a long session from overflowing the model's
window: when the conversation history outgrows its budgeted share, apogee folds the
older turns into a summary (the same reducer as the `/compact` command) before the
next request. The same fold is also apogee's **overflow recovery**: when a request
does not fit the window after all — or the estimate already says it cannot — the
history is folded mid-task and the turn is re-sent once, so a long task survives
instead of dying on "context window exceeded". It is structural and load-bearing —
it stays on even under `--bypass` — so it is on by default; set the file-only
`auto-compact:` key to `false` to manage the window yourself with `/compact` instead,
which opts out of the recovery too.

A single tool result is bounded as it arrives, so one huge result — a whole minified web
page, a giant log — cannot overflow the next request on its own. When the window is known,
a result larger than its share of the room the request has left (the window, less the
reply reserve, less everything else the request already carries) is cut to that share:
apogee keeps its start and its end and puts `[truncated to fit the context budget …]` in
the middle, cutting by whole lines where that is enough and by characters where it is not
(a few very long lines). The notes apogee adds below a result — a reaction's advice, a
sub-agent's budget notices — count inside its share, so the result is cut shorter by their
length rather than pushing the next request past the room. Several results from one turn share the room evenly, and a small
one passes its unused share on to the next. A result is never cut below an eighth of the
history's budgeted share; past that point the conversation is folded instead. With no
window known, a result is cut only when it exceeds the whole of the history's share. This
bound is structural — no key, and it stays on under `--bypass`; the `tool-result-cap:`
Floor guard is a separate, tighter trim of *older* results in the outgoing request.

Every fold — automatic, overflow recovery or `/compact` — writes the summary under the
same fixed headings, in this order: **Goal**, **Constraints & preferences**, **Progress**
(with **Done** and **In progress**), **Key decisions**, **Relevant files** and **Next
steps**. A section with nothing to report reads `None`. The summary is written afresh
each time from the conversation it folds, and it is there for the model and for you to
read in scrollback; apogee does not parse it.

Before Compaction is ever reached, **Pruning** clears the stale bulk out of the window.
A long session fills up with the *output* of tool calls the model has already read and
moved past — whole files, long searches, build logs — and that output crowds out the
conversation itself. When the history outgrows **70%** of its budgeted share, apogee
replaces the oldest and largest of those results with a one-line stub,
`[pruned: N lines from <tool> <argument> — re-run the call if you need it]`, until the
history is back under **50%**; the model can always re-run a call whose output it still
needs. The six most recent tool-calling turns are never touched, so the work in progress
is left alone, and nothing but tool output is ever pruned — your prompts, the replies and
the system content all stay. Each pass prints one line in the transcript saying how many
results went and roughly how many tokens that freed. Like Compaction it is structural — it
stays on even under `--bypass` — so it is on by default; set the file-only
`prune-tool-results:` key to `false` to keep every result verbatim and manage the window
yourself.

## Delegated sub-agents — what one may spend

A **delegated sub-agent** runs its task in one exchange of its own, and how long that
exchange lasts is the sub-agent's call, not yours: it reads, greps and edits until it
decides it is finished, and a model that keeps deciding otherwise can spend an unbounded
number of tokens on a single delegation. `delegate-max-steps:` (a file-only key) is the
ceiling, counted in **turns** — one request plus the tools it asked for — after which
apogee ends the delegation cleanly and hands your agent what the sub-agent produced so
far, marked as partial. It does not cut the sub-agent off mid-sentence, though. First
apogee itself writes the report: it summarizes the sub-agent's whole conversation as it
stands — the files it read, the facts it established, what it concluded, what it left
unfinished — on the sub-agent's own model, and that summary reaches your agent under an
`[engine summary]` heading on every capped delegation, whatever the sub-agent says next.
Then it takes the tools away, tells the sub-agent why, and spends one further turn — an
extra one, outside the ceiling — asking it to sum up in its own words; that reply follows
under `[delegate's closing report]`, so what your agent receives is a report either way
rather than an interrupted sentence, and a sub-agent that answers its last turn with
something other than a report costs your agent nothing it could have read: when that reply
is tool output or narration instead — pasted tool-call markup, a file it just read, a grep
dump, or a "Let me look at …" next step — the result's first line says so (`no closing
report — the delegate's last reply reads as a file dump, not a finding`), the text still
follows under `[delegate's closing report — read as narration, not a finding]`, and your
agent reads the engine summary as the finding. The summary
call spends tokens like a compaction does and counts toward the session's totals, but
nothing is compacted: the sub-agent's conversation is left as it was.
The default is **80**; `0` lets a delegation run unbounded, which is what it did before
this key existed. It bounds sub-agents only, never the session you are talking to. A
`sub_agent` call may ask for a lower ceiling of its own through its `max_steps` argument;
it can never raise this one — a higher ask is applied as the ceiling, and the result your
agent receives says so in one line, so it learns the number instead of asking again.

Every sub-agent is also **told once when its step budget is running out**. The tool result that
closes the turn spending three quarters of the ceiling — the 60th at the default of 80, or three
quarters of the lower number a `max_steps` ask set — carries one extra line, fenced as the
engine's own note (`[engine — step budget]`), never as reaction advice:

```
steps: 60 of 80 used — 20 left before the wrap-up Turn; write your output now
```

It is part of the cap's contract rather than a reaction, so there is no key for it: it is on for
every bounded delegation, stays on under `--bypass`, never fires for the session you are talking
to (which has no cap) or for an unbounded delegation (`delegate-max-steps: 0`), and a compaction
that folds the line away lets it fire again on the next tool result past the threshold. An earlier
build gated it behind a `step-budget-notice:` key; a file that still carries that key is ignored
without a notice.

A sub-agent that hits its cap keeps exactly one tool on its final turn: `write_file`, once,
so it can save its report or partial output instead of losing it — the directive tells it so,
and the engine runs that one write before ending the delegation; a second write on that turn
is dropped. The write meets the mode like any other: `ask-before` still asks you, and a
sub-agent running in plan mode, or one whose `tools:` roster dropped `write_file`, keeps no
tool at all — it is never told it may write something the mode would then refuse. The same
call may name the file the sub-agent is expected to write through its `output_path` argument
(a path in the same spelling `write_file` takes, relative to the workspace or absolute). It
changes nothing about the task; what it buys is the aim of that one write: a sub-agent that
hits its cap with an `output_path` named keeps `write_file` for exactly that one file, so the
output it was asked for still lands, and a write to any other path on that turn is refused,
naming the one path allowed. A sub-agent that **faults** after writing that file leaves a
draft behind, and its error result says so — `[draft output at <output_path> written before
the fault]` — so a file that exists is never mistaken for work that was lost (a file that was
already there before the sub-agent started earns no such line). The engine reads no path out
of the task text, so when your task names a file the sub-agent must write, pass it as
`output_path` too — the tool's own description says so.

A delegation can also be **continued** rather than delegated again from scratch. Your agent
keeps a delegation for the rest of the session — its task, its `tools:` roster and
`output_path`, and what each run of it found — under the delegation's name, in two cases. A
delegation that completed is kept when the call **named** it: naming is your agent's own choice,
and a name apogee generated for the run view does not keep a completed one. A delegation that was
capped, faulted or stopped by you (`^x`, see [the run view](commands.md)) is kept whatever its
name — given or generated — and its result ends on the line that says so:

```
[to continue this delegate: sub_agent with continue: "<name>"]
```

A sub-agent that **faults** — its server dies mid-task, say — is kept the same way: the engine
summarises what it had done before the fault (a sub-agent that faulted on its very first request
is kept with a note that there was nothing to summarise), its error result still names the fault
first and then ends on the same line, and the turns it spent are continued from rather than lost.
A stopped one is summarised the same way at the moment you stopped it, and its result opens with
`[stopped by the user — engine summary follows]`. Only a cancel keeps nothing: `esc` twice during a
delegation unwinds the whole turn, and what your agent held is put back as it was when that turn
began.

A `sub_agent` call carrying `continue: "<name>"` starts a **fresh** sub-agent whose opening task
is the original task, then each earlier run of it as a **round** — `[round N — instructions]` with
what that run was asked (the first round's instructions are the task itself), then its report
under `[round N — report]`, or under `[round N — engine summary]` for a capped, faulted or stopped
run — then whatever the call's own `task` asks for under `[continuation instructions]`, so it reads
what the earlier runs found instead of reading the same files again. The rounds are laid in newest
first until they fill the same 4096-token budget the engine summary is held to; the newest is
always laid in whole, and older rounds that did not fit are dropped under
`[N earlier rounds omitted]`. Nothing is trimmed from what is kept. Everything the call leaves unset
is inherited: the name (re-announced, so its run block wears the name it continues), the `tools`
roster and the `output_path`. Its step cap is a fresh one — `max_steps` lowers the ceiling for that
one run, and a continuation is a new run, so it gets `delegate-max-steps:` again (or the lower
`max_steps` it asks for), never the remainder of the run it continues. There is no limit on how
many times a delegation may be continued: each continuation, however it ends, adds its round to
the delegation it continued, always over the original task, so a later continuation never
summarizes a summary. A new delegation under a name already kept replaces what was kept under it.
The name is the handle: a delegation that ended without one (no `name` on the call and no
generated name — see the [sessions page](sessions.md)) is not kept, and a `continue` naming nothing
your agent holds is refused with an error result listing the names it does — the 16 most recently
used, and `(and N more)` past them.

What is kept is **saved with the session**, so a session reopened with `--continue` or `--resume`
can go on continuing its delegations. `/clear` (or `/new`) drops it all; `/fork` keeps only the
delegations — and the rounds of them — that ran within the history the fork keeps; compaction and
`/undo` leave it untouched, and a name compaction folded out of the conversation is still spelled
out in the refusal's listing.

How **many** delegations one reply may fan out is `delegate-fanout-rounds:` (a file-only
key). A reply that spawns sub-agents spawns them as a group: they run side by side, as many
at once as the server's width allows (`parallel-agents:`, under [The servers you run models
on](#the-servers-you-run-models-on) further down this page), and the group returns to your
agent together — so a reply that asks for fifty delegations on a width-4 server keeps your
agent blind for as long as fifty delegations take, and an Esc stops every one still running
(the finished ones keep their reports). This key is
the ceiling on that group, counted in **rounds** of the width: at the default of **2**, a
reply on a width-4 server may fan out 8, and every `sub_agent` call past the eighth is
refused with a result that says so — how many the reply fanned out, what the ceiling is and
why — for your agent to delegate again once the first eight have reported; when your agent
has the `fan_out` tool, the result also points it there for more items. It is relative
to the width rather than a fixed count because the width is what one round costs in time:
two rounds is two rounds on any server. A server with no width has width 1 (an unkeyed
local server, or a sub-agent's own delegations, which run one at a time), so its ceiling is
the round count itself, and the ceiling applies at every depth. `0` switches it off, which
is what a reply could do before this key existed. A `sub_agent` call carrying `background: true`
is never part of the group and never counts against the ceiling: it answers at once, and its report
arrives later on its own finish note ([Workflows](workflows.md#a-background-sub_agent)).

How **deep** delegation may nest is `delegate-max-depth:` (a file-only key). Your session
is depth 0 and may hand work to a sub-agent; at the default of **1** the sub-agents it
spawns get no `sub_agent` tool of their own, so every delegation is one level deep and
every report comes straight back to the agent you are talking to. Raise it to `2` to let a
sub-agent delegate in turn — each level costs a full nested loop and puts the result one
hand-off further from you, so raise it only for work that genuinely needs a middle layer.
It must be at least `1`: a `0` or a negative value is a startup error naming the key, not a
quiet return to the default. A session that should not delegate at all disables the
`sub_agent` tool instead (`tools.disabled`). A negative `delegate-max-steps`,
`delegate-fanout-rounds` or `delegate-max-tokens` is refused at load the same way, naming the key
and the value; `0` means what its own paragraph says.

Two more file-only keys bound what a **single delegation may spend**, because a turn count
alone cannot: a sub-agent re-reading a long history costs far more per turn than one that
does not, and a slow server turns a cheap delegation into a long one while nobody watches
its clock. `delegate-max-tokens:` is the ceiling in **prompt tokens** across every request
the sub-agent makes (default **20000000**), and `delegate-timeout:` is the ceiling on the
**wall clock**, counted from the sub-agent's first request, as a length of time like `2h`
or `30m` (default **2h**). Either one, when reached, ends the delegation exactly as the step
ceiling does — apogee summarizes what the sub-agent has, the tools are taken away, the
sub-agent is told which limit it hit and spends one closing turn summing up, and your agent
receives the result marked as partial, its first line naming the limit (`token budget` or
`time limit`) so it learns which knob its next delegation is up against. `0` switches either off. Both are read when the session is
built, so an edit applies at the next start and never to a sub-agent already running; like the
step ceiling, they bound sub-agents only.

The token ceiling announces itself as the step ceiling does: the tool result that closes the
turn at which the sub-agent's cumulative prompt tokens reach three quarters of
`delegate-max-tokens:` — 15M at the default — carries one line fenced as the engine's own note
(`[engine — token budget]`), beside the step line when both fall on the same result:

```
tokens: 15.2M of 20.0M spent — 4.8M left before the wrap-up Turn; write your output now
```

Like the step notice it has no key, stays on under `--bypass`, never fires for the session you
are talking to or for an unbounded budget (`delegate-max-tokens: 0`), and fires again after a
compaction folds the line away. It is not a rung of the context-fill notice: that one measures a
single request against the window, this one the delegation's whole spend against its budget, so a
sub-agent under a wide window can hear this notice while the fill notice stays silent. If a
sub-agent's single requests are what run large, the lever is `working-window:`, not this ceiling.

The time ceiling announces itself the same way: the first tool result the sub-agent receives once
three quarters of `delegate-timeout:` has passed — 1h30m at the default — carries one line fenced
as the engine's own note (`[engine — time budget]`), after the step and token lines when they fall
on the same result:

```
time: 1h30m4s of 2h0m elapsed — 29m56s left before the wrap-up Turn; write your output now
```

The times are whole seconds, and the ceiling is spelled the way the result's `time limit` line
spells it. Like the other two notices it has no key, stays on under `--bypass`, never fires for
the session you are talking to or with no time ceiling (`delegate-timeout: 0`), and fires again
after a compaction folds the line away.

Your agent is also **handed the engine's own record of its delegations**. A coordinator that
delegates several times has been seen misremembering, turns later, which sub-agents faulted and
which wrote the file they were asked for — so once an exchange holds two or more delegations, or
any one that did not complete (a skipped one counts toward neither), every request your agent makes ends on one engine note
(`[engine — delegations]`), one line per delegation in the order the calls were made:

```
delegations this exchange, as the engine recorded them (spawn order):
#1 Alpha — completed — output present
#2 Beta — faulted: sub-agent faulted before finishing the delegated task: … — output none
#3 Gamma — capped — output missing
```

The name is the delegation's (`name`, or the generated one), else the first line of its task, else
its call id; the outcome is one of `completed`, `capped`, `faulted`, `stopped` (you stopped it
with `^x`, whether it had started or was still waiting for a slot), `cancelled`, `refused` (a
call no sub-agent was started for — an empty task, an unknown `continue`, a bad `tools` name) or
`skipped` (a message you sent with `ctrl+g` pre-empted it before it started — listed so the
numbering has no gaps, but never a reason for the note on its own);
a faulted or refused row quotes the first line of the result that said so; and `output` reads
the `output_path` the call named, checked on disk each time the note is rendered — `present`,
`missing`, or `none` when the call named no path (or the sub-agent ran in plan mode, where it
could not have written one). It states facts only and never tells your agent what to do about
them. Like the budget notices it has no key, stays on under `--bypass`, and is a projection onto
the request alone: nothing lands in the conversation or the session record, and the next
exchange starts without it. A single delegation that completed adds no note.

**What a sub-agent may call** is your agent's own menu, narrowed. Two tools never reach a
sub-agent at any depth: `ask_user` and `present_document` are the seat at *your* prompt — a
question put to you, a document opened for you — and a delegation has no such seat, so a
sub-agent that needs a decision reports the question in its result and lets the agent you are
talking to ask it, and one that has a deliverable names its path and lets that agent present
it. Beyond that, a `sub_agent` call may narrow its child further through its `tools`
argument: the string `"read-only"` hands the child every tool of its menu that Plan mode
could run on any target — the read tools, the git read set, `sub_agent` where the depth
allows it — and an array of tool names hands it exactly those. Either spelling can only
remove tools, never add one your agent lacks; a name that is not on its menu is refused with
a result naming it, so the model learns the spelling instead of silently losing the tool,
and an empty list is the same as no list at all.

**Files a delegation starts from.** Under
[`sub-agents-context: on`](#handing-a-delegation-files-to-start-from) a `sub_agent` call may
also carry `context`: a list of file paths its sub-agent should have in hand before it starts.
apogee reads each file itself, once, through the same scope `read_file` has — the workspace plus
the read-only folders `read_file` also reaches — and lays them ahead of the sub-agent's task in
the fence an [`@` reference](commands.md) uses: each file once, in the order the call named them,
a PDF as its extracted text, each held to a share of the sub-agent's own context window. So the
sub-agent starts on its task with the files already read, instead of spending its first turns
reading them. If any path cannot be read — it is missing, outside that scope, binary, or an
image — the **whole call is refused** before any sub-agent (or background workflow) starts, with
a result that names the path, so the model can correct it and call again. The files belong to the
call that named them: a `continue` call does not send them again, so a continuation that needs
them names them in its own `context`. With the key `off` the argument is not offered, and a call
that sends one anyway runs as if it had not.

## The context window and the reply stream

The context **window** these budgets are measured against is discovered from the
server — live, not once: apogee asks about once a minute, so switching the loaded model
under a running session re-binds the window with it. Set `context-window:` (a file-only
key, in tokens) only when your server does not advertise a window, or when its number is
wrong for how you run it; that key is a **pin** the heartbeat never overrides. It takes a
whole number of tokens: a fractional or negative value — and a whole number written with a
decimal point or an exponent, `65536.0` or `1e3` — is refused when the config loads, rather
than rounded into a window you did not write. With no
window known, the Budget stays inactive, apogee bounds each request by a conservative
assumption — one that fits a small local server, so a larger window is managed as if it were
small — and it says so in the transcript the moment it binds a model without one. How that window is **split** is a second
file-only key: apogee holds a fifth of it back for the model's reply and lets the prompt fill
the rest, and `response-reserve:` (a fraction above 0 and below 1) sets your own share instead
— raise it for a model that answers at length, lower it to spend more of the window on history.
The same key on a `servers:` entry sets that share for one server only and outranks the
top-level one while the session is on it, following a `/server` switch, a scheduled run and a
delegation onto that server the way its `context-window:` pin does.

How much of that window you actually **work in** is a separate number. Every guard apogee
runs scales with the window — the budget it allocates, the tool output it lets through, the
point it decides to compact — so a model advertising a very large one makes all of them
expensive at once, and a single delegated task can re-send hundreds of thousands of tokens
on every step. `working-window:` (a file-only key, in tokens) bounds the room those guards
work in without changing what the model can hold: apogee budgets, caps and compacts inside
your number, while the advertised window still says when a request genuinely will not fit.
The reply ceiling follows your number too — it is derived from the share of the working room
held back for the reply — so bounding the room also stops a big-window model deriving the
same maximum reply every time. On a 1M-window model, `working-window: 200000` is a sane
place to start. Leave it unset (`0`) and the working room is the whole advertised window,
which is what apogee always did. The same key on a `servers:` entry bounds that one server's
room and outranks the top-level one while the session is on it — following a `/server`
switch, a scheduled run and a delegation exactly as the two keys above do — and it may not
exceed that entry's own `context-window:` pin, which is the roof it sits under. At either scope
it takes a whole number, as `context-window:` does: a fraction, or a whole number written with a
decimal point or an exponent (`32000.0`, `1e3`), is refused when the config loads rather than
rounded into a bound you did not write, and so is a negative one.

Every reply is **bounded**, and by the same budget: apogee tells the server how many tokens
one answer may take, using the room it already reserves for the reply — clamped to between
4,096 and 32,768 tokens, and to the floor when no window is known. Without that ceiling a
thinking model can reason for an hour and hit the context wall instead of answering. Set
`max-output-tokens:` on a `servers:` entry (in tokens) to pin your own ceiling for that
server, whatever its window says — which is how you let a cloud endpoint that advertises no
window answer at length. It too takes a whole number: a fraction or a float-written whole
number is refused at load. A reply that runs into that ceiling with nothing visible to show
for it fails the turn and names the cap and roughly what the reasoning cost, rather than
reporting an empty reply: the remedy is a bigger ceiling or a smaller task. One exception is
tried for you first: when such a reply *reasoned* — a thinking model that spent the whole
ceiling deciding what to say — apogee re-sends the same request once, at the same ceiling,
because a thinking model's reasoning varies from pass to pass and the same request has been
seen answering on a second pass; the streamed reasoning is discarded and the retry streams in
its place. If that one retry is cut off too, the turn fails as above and the message adds the
cap it was retried at. (With
[`reasoning-off-after-stall`](#the-ship-off-keys) on, that retry asks for reasoning off; nothing else
in it changes. The same holds for the re-send of an opening line described below, and for the retry
of a tool call the ceiling cut off, when that reply reasoned and put at most one eighth of what it
spent into what it showed. A reply apogee ends itself at the model's
[`cut-tokens:`](#ending-a-reply-that-only-reasons--cut-tokens) limit does not use up this one re-send: if
the reply after the cut runs into the ceiling, it is still re-sent once.) Because the retry relies on that variation, a server whose sampling you
have pinned through `request-extra:` (a fixed seed with greedy decoding, say) reasons the same
way twice and gains nothing from it: give such a server a larger `max-output-tokens:` instead.
A reply cut off with nothing visible and no reasoning is never retried. The same re-send covers
a reply that got only as far as an opening line before the ceiling — usually a tool call that
did not fit, because a server that passes a call on only once it is whole sends nothing of one
the limit cut. Cut off twice, the turn fails and names the cap, and the opening text stays in
the conversation. A long answer that hits the ceiling is kept as it is, with a note under it:
`reply was cut off at its output limit — ask for the rest, or raise max-output-tokens: for this
server`. The note is for whoever is watching, a second window on the live session included, and is
not saved with the session. A headless run, with nobody there to ask,
[asks for the rest itself, once](headless.md#a-reply-cut-off-at-its-output-cap). A
**sub-agent** is held to a stricter rule, because its answer is read by a model rather than by
you: a delegate's reply that runs into the ceiling without asking for a tool fails the turn
even when it carries text (after that one re-send, when the text is only an opening line), and
the delegating agent is told the cap was the cause — a truncated answer is never passed back as
the delegated result.

Every streamed reply is also **watched for silence**. A server that stops sending — before
its first byte, or in the middle of a reply — would otherwise hold your agent, or a sub-agent nobody
watches, until Esc or `delegate-timeout:`; `stream-idle-timeout:` (a file-only key, a length
of time like `10m` or `30s`) is the ceiling on that silence, at a default of **10m**. When
it is reached apogee cuts the stream and re-sends the same request, under the same
re-stream budget a transient upstream error is re-sent with, so a stalled server costs a
few minutes rather than the delegation. Bytes of any kind reset the clock: a reasoning model
that is still thinking is not silent — its reasoning counts as activity — and a server's
keep-alive comments count too, so a long reply is never cut, only a stalled one. A local server whose prompt processing takes longer than the default before
its first token arrives sets a longer value, or `0` to wait for as long as the server takes.
It is read when the session (or a sub-agent) is built, so an edit applies at the next start.
One consequence to know: a sub-agent that faults is summarised for your agent before its
error result lands, and that summary runs under one more idle window, so the result may
arrive up to one `stream-idle-timeout:` after the fault.

**A server can state its own window.** A `servers:` entry's own `stream-idle-timeout:` overrides
the top-level key for that one server — absent, the entry inherits the top-level value; `0`
turns the cut off for that server alone; a length of time is that server's window:

```yaml
# ~/.apogee/config.yaml
stream-idle-timeout: 10m
servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    stream-idle-timeout: 30m     # a slow local prefill; every other server keeps 10m
```

The window follows the server, not the session: a `/server` move takes the arrived-at
entry's value, and moving to an entry without one falls back to the top-level key; a
sub-agent routed to another entry takes that entry's value as it stands when the sub-agent
is built; the one-run `--endpoint` server takes the top-level value. An edit of the bound
entry's `stream-idle-timeout:` does not reach the stream the session is already bound to — it
takes effect at the next `/server` move or restart, not mid-session. And keep-alive comments
still reset the timer, for a per-server window exactly as for the top-level one, so a lower
value does not catch a server that sends nothing but keep-alives: the cut only ever catches
a stream gone wholly silent.

A transient upstream fault is **ridden out, not surfaced**. An error the server calls
temporary (a 5xx or 429), a connection dropped mid-reply, and a stream cut by
`stream-idle-timeout:` all count the same: apogee holds off and sends the same request
again, and only a fault past the budget fails the Turn. `re-stream-budget:` (a file-only
key) is that count, at a default of **3**, and the hold-off doubles between attempts — 1 s,
then 2 s, then 4 s — so a provider being swapped out has more than one blip's worth of
patience to finish in. A sub-agent's Turn shares the same budget at every depth, and so does
the summary apogee writes when it compacts a long session. The combined worst case is what
the two keys buy you: a server that has gone silent for good costs a Turn up to (budget + 1)
× `stream-idle-timeout:` plus the 7 s of hold-offs before the Turn fails — just over 40
minutes at the defaults — versus hanging until Esc or `delegate-timeout:` before either key
existed. `0` never re-sends: the first transient fault fails the Turn. Like
`stream-idle-timeout:`, it is read when the session (or a sub-agent) is built, so an edit
applies at the next start.

## Workflow retries

**A workflow gives each item two kinds of second chance**, and two file-only keys bound
them. A workflow — a fan-out your agent asks for, or a recipe a skill ships — runs one
sub-agent per item. (A [background `sub_agent`](workflows.md#a-background-sub_agent) is a
workflow of one item that runs once and takes neither second chance.) A sub-agent that runs
out of room before it reports is *continued*: a fresh one picks the item up, seeded with
the rounds before it, up to `workflow-continuations:` times (default **2**). Past that, or
after a fault or an ending with no report, the item *starts over* with a fresh sub-agent,
up to `workflow-retries:` times (default **1**). An item out of both ends on the best it
has, marked as such, and the rest of the workflow runs on. `0` switches either second
chance off; a negative count is refused when the config loads, naming the key. `workflow-wake:` (a file-only key, `on`
or `off`, default **on**) decides what happens when a workflow you sent to the background
ends: `on` gives your agent a turn of its own to read the result, `off` shows you that it
finished and lets the result ride on your next message instead. It takes the two words only
— `true` is refused. All three are read when the session is built, so an edit applies at
the next start.

## Headless run budgets

**An [`apogee headless`](headless.md) run nobody watches can be bounded**, by the number of Turns it
takes and by the wall-clock time it runs. Both budgets are opt-in: unset, or `0`, sets none.

```yaml
# ~/.apogee/config.yaml
headless-max-turns: 40        # a whole count of Turns
headless-max-wall-time: 90m   # a length of time, like 90m or 2h
```

Each budget is checked only **between Turns**: a Turn that has started always finishes, and nothing
it did is rolled back, so a supervisor's own kill stays the backstop for one overlong Turn. A run
past either budget stops at that Turn boundary and saves its record; a run whose final Turn ends the
Exchange inside the budget is an ordinary completion, even when that Turn reached the limit exactly.
Unlike nearly every other key, both carry all four layers: `--max-turns` over
`APOGEE_HEADLESS_MAX_TURNS` over `headless-max-turns:`, and `--max-wall-time` over
`APOGEE_HEADLESS_MAX_WALL_TIME` over `headless-max-wall-time:` — a budget is as much a fact about
one invocation as about a host. A value that is not a whole count or a length of time, or a
negative one, is refused before the run starts, from any of the three. Only `apogee headless` reads
them: the interactive TUI, `apogee daemon` and the runs `/schedule` raises are never bounded by
them, whatever the file or the environment says.

## How hard a model thinks — effort

**How hard a model thinks** is a property of the model, so it rides its profile: a
`model-profiles:` entry's `thinking:` block takes `effort:` — `off`, `low`, `medium` and
`high`, plus the wider levels some servers report: `minimal`, `xhigh`, `max`, and `none`
(which is how the OpenRouter wire spells `off`). Apogee forwards that to the server,
which is where a reasoning model's dial actually lives:

```yaml
# ~/.apogee/config.yaml
model-profiles:
  qwen3.8:
    thinking:
      effort: medium
```

Leave the key out and **nothing at all** is sent (except while
[`reasoning-off-after-stall`](#the-ship-off-keys) asks for off), so the model's own default stands —
which is exactly why you would set it: Qwen3.8's template reasons at its `xhigh` default
unless told otherwise, which is a great deal of thinking for a one-line edit. `off` asks
for no reasoning at all, except on the `wire: anthropic` models that cannot switch thinking
off, where it asks for the least the model allows (see
[`request-extra:`](#extra-fields-in-every-request--request-extra)). The key is orthogonal
to `style:` beside it, which only says how reasoning *arrives*; a value outside those eight is a startup error, and a server that
rejects an effort it does not support fails the turn with a message naming this key.

**Apogee works out for itself whether the model has a dial at all**, from what the
heartbeat already asks the server — a llama.cpp chat template that reads the kwarg, or a
`<api-prefix>/models` entry (`/v1/models` by default) naming that model's own levels. Nothing
extra is asked for. On a `<api-prefix>/models` entry it is the shape of the `reasoning` object that counts, not its presence:
OpenRouter's keys (`supported_efforts`, `default_effort`) mean OpenRouter's wire and win an
object that mixes shapes; Splash's keys (`thinks`, `efforts`, `default`) mean the template
kwargs, with that list and default — and `thinks: false` means no dial, whatever the chat
template says; any other object, `{}` included, tells apogee nothing, and the chat template
decides. When there
is a dial, the effort the next request will carry shows in the status footer (`off` while
[`reasoning-off-after-stall`](#the-ship-off-keys) holds it there) and
`/effort` opens a **picker** of the levels this model reports; when there is none, the
footer segment is gone and `/effort` is not offered in the command menu — type it anyway
and it tells you the model reports no dial. Picking a level layers a **session override**
on top of the profile, and the picker's `auto` row drops it again. That override is
session intent, not configuration: it is never written to the file and stays on the
primary loop — a delegated sub-agent resolves effort from its own profile — and it
survives a model switch, unless the model you switch to reports a set of levels that does
not include it, in which case it is cleared and the transcript says so.

**Three different wires carry the same dial**, and apogee picks between them from what it
detected: llama.cpp, Splash and other template-driven servers take `chat_template_kwargs`,
OpenRouter takes a `reasoning` object, and OpenAI's own reasoning endpoints (o-series,
gpt-5) and Groq take a top-level `reasoning_effort` field. That third one cannot be
detected — those endpoints advertise nothing that gives it away — and neither can a
self-hosted vLLM, SGLang or TGI, which honours the template kwargs but serves no `/props`.
Reach for `effort-dialect:` on the `servers:` entry when you are on a provider like that:

```yaml
# ~/.apogee/config.yaml
servers:
  - name: openai
    endpoint: https://api.openai.com
    api-key-env: OPENAI_API_KEY
    effort-dialect: openai
```

`auto` — the default — detects as above. `kwargs`, `reasoning` and `openai` each force one
of the three wires, and also tell apogee the dial exists, so the picker and the footer
come back on a server it could not read. `off` forces the opposite: never send an effort
at all, the escape hatch for a server that errors on the kwarg. Anything else is a startup
error naming the entry and the key. See
[ADR 0060](../../.capcom/knowledge/decisions/adr-0060.md).

A model that thinks for a long time can also go silent. `ui.stall-after` — a duration
written the way Go spells one (`90s`, `2m`), default `120s`, `0` turns it off — sets how
long the engine may say nothing before the status line adds a warning-tinted `quiet`
qualifier to its running phrase: `thinking · quiet · 12:00s`. It reports a fact, not a
verdict — nothing has arrived in that long — and any engine event clears it.

### Ending a reply that only reasons — `cut-tokens:`

A reasoning model can spend a whole reply on reasoning and show nothing, up to its
[output limit](#the-context-window-and-the-reply-stream). On a slow local server that can take many
minutes. `cut-tokens:` in a profile's `thinking:` block sets a limit, in tokens, for that model. When a
reply has reasoned that much and shown no text, apogee ends it and sends the same request again with
reasoning off. It needs [`reasoning-off-after-stall`](#the-ship-off-keys) on; without it the limit does
nothing:

```yaml
# ~/.apogee/config.yaml
reasoning-off-after-stall: true
model-profiles:
  qwen4-35b-a3b:
    thinking:
      cut-tokens: 8000
  qwen3.8-27b:
    thinking:
      cut-tokens: 16000
```

Left out, or `0`, nothing is ever cut, and no built-in profile sets a limit. A negative number, a fraction
or a number written with a decimal point is a startup error. The number stays in apogee and is never sent
to the server.

**Pick the number per model.** The two above come from recorded runs of one task on one local server
(Splash), counted there in the server's tokens. In those recordings 8,000 would have caught all 44
reasoning-only replies of Qwen4-35B-A3B and wrongly ended 5 of 1,585 replies that went on to do work.
Qwen3.8-27B often reasons long before it acts: 8,000 would have wrongly ended 36 of its 531 working
replies, 16,000 only 11. A wrongly ended reply loses its reasoning, and the model goes on without it.

**The limit counts in apogee's own estimate, not in the server's tokens.** The estimate divides the
reasoning's length by a number of characters per token that apogee learns from the prompts it sends (4
until the server first reports its usage). Where a model's reasoning has more characters per token than its
prompts, the cut comes before that many of the server's tokens. On the runs above the learned number was
near 3.4, while the reasoning had 3.94 characters per token on Qwen4-35B-A3B and 3.74 on Qwen3.8-27B. So
`8000` cuts at about 6,900 of the server's tokens on the first, and `16000` at about 14,500 on the second.
The `tokens` and `chars` on each [`reasoning_cut` line](headless.md) show the ratio at that cut.

**What happens at a cut:**

- A note says so: `reasoning cut off after about N tokens with nothing shown — asking again with reasoning
  off`. From there reasoning stays off just as after any reply of reasoning only, and comes back by the
  same rules ([the ship-off keys](#the-ship-off-keys)).
- apogee cuts at most once per turn (one request to the model and the tool calls it asks for). A cut uses
  up neither the re-send after the output limit nor an empty-reply retry.
- A reply that has shown text is not cut.
- A sub-agent on another server uses the limit of its own model's profile.

**Where it does nothing:**

- under `--bypass`, or with `reasoning-off-after-stall` off;
- while the request already asks for reasoning off, because of an earlier such reply or your own effort
  setting (`off` or `none`);
- on a server where asking for `off` is not known to stop reasoning, the same ones on which
  `reasoning-off-after-stall` changes nothing; and, once a server has refused a request with reasoning
  off, for the rest of that exchange;
- on the Claude models [without an off switch](#extra-fields-in-every-request--request-extra), and on
  `claude-sonnet-5-5`, which can still think between tool calls;
- on a server that does not stream the reasoning, since apogee then has nothing to count;
- on a model whose chat template opens the thinking channel before the first byte (`pre-opened:` under
  [Model profiles](#model-profiles--model-profiles)), unless the server splits the reasoning into a field
  of its own;
- when the limit is at or above the reply's output limit, which then ends the reply first.

Effort keys you pin in [`request-extra:`](#extra-fields-in-every-request--request-extra) still win over
what apogee sends, so with those the reply after a cut may reason again. So may a model that reasons even
when asked not to. That reply is not cut a second time.

**What it costs.** The server never reports the usage of a reply that was cut, so the tokens of the cut
reply are missing from apogee's usage totals; the event lines record the attempt as `cancelled`. Whether a
hosted provider stops generating, and billing, when apogee ends the request is up to that provider
(OpenRouter documents it for some of them).

## The cursor and the external editor

The prompt's caret is the **real terminal cursor**, and it never blinks. Set
`cursor-shape:` (a file-only key) to `block` (the default), `underline`, or `bar` to say
which shape it takes; your terminal's own cursor comes back when apogee exits. A
full-screen terminal program has to name a cursor shape on every frame, so inheriting the
one your terminal is configured with is not something apogee can express while it runs —
this key is the honest substitute. The cursor is shown wherever the box is editable
(including while the model works) and hidden where it is not, such as at an approval
prompt.

Set `editor:` (a file-only key) to the command an external edit opens in — the whole command
line, split on spaces, so flags travel with the program and the file is appended as the last
argument:

```yaml
# ~/.apogee/config.yaml
editor: code -w
```

It heads a **four-rung ladder**, highest first: this key, then `$VISUAL`, then `$EDITOR`, then
your platform's default opener — `open` on macOS, `xdg-open` on Linux, `cmd /c start` on Windows.
An explicit setting outranks an ambient one, so a command you put here is the command that runs and
the `/settings` row showing it is not being quietly beaten by a variable it cannot show. Leaving it
unset means *whatever already opens `.yaml` on this desktop*, not `vi`; the row is then blank,
because the rungs below this key are not this key's to record. If nothing on the ladder names a
program this machine has, the `⏎` jump refuses on the row and names all three ways to set one
rather than repeating a "not found in `$PATH`" you cannot act on.

## Model profiles — `model-profiles:`

A `model-profiles:` key is a **pattern, not a name**: it matches when the model apogee resolved
*contains* it, ignoring case, which is what survives quants, provider prefixes and `:tag` suffixes —
`minimax-m3` covers `minimax/minimax-m3:exacto` and `minimax-m3-Q4_K_M` alike. Apogee ships a
built-in table of known families and announces a built-in match at startup and at every model
switch — `model profile: <pattern> (built-in)`; your own entries beat every built-in, and one that
leaves the table nothing to say applies silently, because you wrote it. Where several patterns
match, the longest wins, and equal lengths are broken alphabetically, so the outcome never depends
on the order the entries are written in. A matching
entry is read **axis by axis**, not as a whole: an axis you spell is the last word on it, an axis
you leave out falls through to the built-in table and then to the default — native tool calls,
nothing stripped — and an entry of yours that leaves an axis to the built-in table still earns the
notice, since part of the shape in force is one you did not write. The `thinking:` block goes one
step further and resolves its `style:`, its
`effort:` and its `cut-tokens:` independently, so an entry spelling only `effort:` keeps whatever
channel style the built-in carries. Turning a built-in axis off is therefore a matter of *spelling* its off value —
`tool-call-format: native`, a thinking `style: none` — rather than leaving the key out. Every axis
below is a startup error when it is malformed, naming the entry and the key: each of them otherwise
fails invisibly, as a model that has quietly stopped calling tools or stopped hiding its reasoning.

**`tool-call-format:`** says how this model's tool calls reach apogee, and takes exactly three
values. `native` — the default, and what an omitted key means — is the structured path: calls arrive
out of band in the wire's own tool-call field, and the visible content is left to be prose.
`markdown-fenced` and `custom-regex` are the **text** formats, for a model that emits its calls in
the reply itself: apogee parses the call out of the model's *visible content*, the same text the
answer is made of, rather than out of the wire. `markdown-fenced` reads a call back out of a fenced
code block; `custom-regex` reads whatever `tool-call-pattern:` describes. Any other word is a
startup error.

**`tool-call-pattern:`** is that regular expression, written in Go's syntax. It is **mandatory**
under `custom-regex` — that format parses every tool call with it, so a profile without one finds no
call at all — and **refused** under `native` and `markdown-fenced`, which never read it: a pattern
that could never fire is almost always a typo or a half-finished edit, so apogee reports it rather
than ignoring it. The pattern needs two **named capture groups**: `name`, holding the tool's name,
and `args`, holding its JSON arguments. Write them in Go's `(?P<name>…)` spelling or JavaScript's
`(?<name>…)` — both are accepted, and the JavaScript form is rewritten for you. Dot-matches-newline
is applied for you as well, so `.` spans the line breaks inside a call without a `(?s)` of your own.
A pattern that does not compile is a startup error, and so is one missing either group — a pattern
with no `args` group cannot carry a call, so add one. apogee shows the model one call written in
the pattern's own format, and at startup it writes that call from the pattern and parses it back
through it; a pattern whose call does not parse back is a startup error too, quoting the call.

**`tool-call-example:`** is that one call, written by you: a literal tool call in the pattern's
format, shown to the model exactly as you wrote it instead of the one apogee writes from the
pattern. Reach for it when the model's real format has a shape apogee cannot reconstruct from the
regex. Like the pattern it is read under `custom-regex` only and refused under the other two
formats, and it is checked at startup: an example the pattern does not parse to a tool name and
JSON-object arguments is a startup error naming this key and quoting the example.

**`thinking:`'s `style:`** says how this model's private reasoning arrives, so apogee can strip it
out of what you are shown and keep it as reasoning in the history. `none` — the default — means
there is no inline channel and content passes through untouched, which is the right answer when the
server already splits reasoning into a wire field of its own. `delimited` means the model brackets
its reasoning with a literal token pair, and needs BOTH `start:` and `end:` set to the tokens that
model actually emits — they vary per build, not just per family — and a profile missing either half
is a startup error naming the missing key, because a pair with one half would strip nothing and the
thinking would land in the visible reply. `harmony` is the gpt-oss channel form,
which needs no tokens at all. apogee strips Harmony's channels but has no text parser for a Harmony
tool call: if the server leaves a call (`<|channel|>commentary to=functions.…<|call|>`) in the text
unparsed, the reply carries no visible text and no tool call. The empty-reply recovery retries it,
and if that keeps happening the Turn ends with
`upstream returned an empty reply (finish: stop) — empty-response recovery retried 3 times` — so
run the server with its Harmony or tool-call parsing on.
`style:` is orthogonal to the `effort:` key beside it, described above:
`style:` only says how reasoning *arrives*, `effort:` says how much of it to ask for. The block's
[`cut-tokens:`](#ending-a-reply-that-only-reasons--cut-tokens) says when apogee ends a reply that only
reasons.

**`thinking:`'s `pre-opened:`** is a bool beside `start:` and `end:`, false unless you set it, for
a model whose chat template opens the thinking channel *before the model's first byte*: the reply
then carries only the `end:` token and never its own `start:`, so an ordinary delimited profile
would read everything before that closer as the visible answer. With `pre-opened: true` apogee
treats the reply as mid-think from its first byte and holds the live stream until the first closer
lands — or until the server hands the reasoning over in a wire field of its own, which means it
consumed the pre-opened span itself — and keeps that text as reasoning. It is read under
`delimited` only; `pre-opened: true` beside any other style is a startup error naming the key. The
built-in `minimax-m3` entry carries it, so a `minimax-m3` entry of your own that spells
`style: delimited` — which replaces the built-in's whole channel style — needs to spell
`pre-opened: true` too to keep the hold.

```yaml
# ~/.apogee/config.yaml
model-profiles:
  minimax-m3:                    # matches minimax/minimax-m3:exacto, minimax-m3-Q4_K_M, …
    thinking:
      style: delimited
      start: "<mm:think>"
      end: "</mm:think>"
      pre-opened: true           # its template opens the channel; the reply carries only the closer
  my-xml-model:
    tool-call-format: custom-regex
    tool-call-pattern: '<tool_call>\s*(?<name>[\w.-]+)\s*(?<args>\{.*?\})\s*</tool_call>'
    tool-call-example: '<tool_call>read_file {"path": "src/main.go"}</tool_call>'
```

`apogee probe model` prints the entry its findings suggest, keyed by the model it probed and ready
to paste here. Its `tool-call-format:` is `native` or `markdown-fenced` — the latter only when one
extra request, taught that format, came back with a call it parses — and never `custom-regex`:
where no listed format reads the model's call, the report quotes the call the model wrote, and that
shape is what you write `tool-call-pattern:` and `tool-call-example:` from ([how the probe picks
the format](probe.md)). Editing this block while a session runs swaps the parser on the spot: it is not one
of the nineteen keys, listed at the top of this page, that wait for the next start.

## Keeping the session store bounded — `sessions:`

Every session apogee runs is saved under `~/.apogee/sessions/`, and nothing has ever removed one —
which is what makes `--continue` and `--resume` work months later, and also what makes the folder
grow for as long as you use apogee. The `sessions:` block is the sweep. Both of its keys are **off
unless you name them**, so a config that leaves the block out keeps every session it always kept.

```yaml
# ~/.apogee/config.yaml
sessions:
  max-age: 720h    # 30 days
  max-count: 200
```

`max-age` discards sessions last updated longer ago than the duration it names — written the way Go
spells one (`720h`, `30m`), with `0` meaning *keep them for ever*. `max-count` keeps at most that
many sessions, newest first, and `0` means *keep every one*. The two are independent rules, so you
may set either or both; with both set, a session survives only if it clears both.

The sweep runs **once at startup**, silently: it reports nothing, and a file it cannot read is left
exactly where it is rather than being removed on a guess. It never removes the session being
resumed — a `--continue` or a `--resume` pick is resolved first, so the session you are opening is
kept whatever the rules say about it. An edit through `/settings` therefore takes effect at the next
start rather than in the session you are in. Config-file only (no flag or environment variable);
what a session record holds and how one is resumed is on the [sessions page](sessions.md).

**Watching other people's sessions — `sessions.watch-homes:` and `sessions.share-group:`.** Two
more keys of the block open the store to other users of the same machine, and both are off unless
you name them:

```yaml
# ~/.apogee/config.yaml
sessions:
  watch-homes:
    bob: /home/bob/.apogee     # label: the absolute path of another user's apogee home
  share-group: apogee-watch    # the group your own session files are made readable by
```

`sessions.watch-homes` is a map of **label → home path**: each entry names another user's apogee
home whose live sessions you may watch, read-only, and the label is what those sessions are tagged
with where they are listed. Every label must be non-empty and used once, and every path must be
absolute and must not be your own apogee home, whose sessions are listed already. A watched home is
only ever read — never resumed, never written to. `sessions.share-group` is the other side of the
arrangement: the group your own session files are made readable by, so that its members can watch
them. Name a group you are a member of, by name or by numeric gid. A name is looked up in
`/etc/group` only, so a group a directory service holds is written as its gid; membership is your
process's own groups. The key is refused on Windows, whose files carry no POSIX group.

Each mistake in either key — a missing or repeated label, a relative path, your own home, a group
that does not exist or that you are not in — stops apogee at startup with an error naming the key
and the value. Both keys are **global-only**: a [Project config](#a-projects-own-config--apogeeconfigyaml) that sets either
is ignored, with a notice, because a repository must not be able to choose whose sessions you read
or widen who reads yours. Neither is editable in `/settings` — the rows show the count of watched
homes and the group — and both are config-file only (no flag or environment variable).

**Naming a session, and naming a delegation — `auto-title:`.** A root key of its own, beside the
block rather than inside it: `auto-title:` is a bool that defaults to **true** and is config-file
only (no flag, no environment variable). It does two jobs. A **new session** names itself from its
first prompt — apogee asks the model for a short title in one call off to the side of the
conversation — and a **delegation the model spawned without naming** gets a short name the same way,
asked of the server that child is itself running on while it works. Set `auto-title: false` and both
go quiet: the session is titled from its first user message and an unnamed delegation keeps reading
as the first line of its task, which is what apogee did before the key existed. The whole fallback
ladder — what a failed or unusable answer falls back to, what `/rename` does later, and where a
generated delegation name is shown — is on the [sessions page](sessions.md).

**Snapshotting the workspace for `/undo` — `undo-snapshots:`.** Another root key beside the block,
for the same reason `auto-title:` is: it is keyed to a session without being part of a session
record. It is a bool that defaults to **true** and is config-file only (no flag, no environment
variable). With it on, apogee images your workspace around each exchange in a small object database
of that session's own under `<home>/snapshots/` — the apogee home being the one `--config` or
`APOGEE_CONFIG` chooses (default `~/.apogee`) — so `/undo` survives a relaunch and takes back
every write the exchange made — including the ones apogee never routed itself, such as a command
`terminal` ran or a file an MCP server wrote. A file over 64 MiB is left out of the image rather
than copied, and named in a note the first time it is left out each session; `/undo` cannot put it
back, nor a file that crossed that bound in either direction during the exchange. An image still
being taken after about two seconds says so in a note, and the git temporary files an image cut
short leaves are removed. Nothing is ever written inside your workspace, and your own repository,
index and branches are neither read nor written. What the image leaves out, and the notes, are on
the [`/undo` page](commands.md#undoing-the-agents-file-writes--undo-and-redo).

The store needs `git` on your PATH. Where git is missing, `undo-snapshots: false` behaves exactly
the same way — apogee keeps the in-memory record of its own writes that it has always kept, `/undo`
still works on those, and it names the reason so a thinner answer never reads as a broken one. An
edit through `/settings` takes effect at the next start, because the store is opened while the
session is being built.

**Recording how fast each server answers — `server-stats:`.** A root key beside the block, for the
same reason again. It is a switch that defaults to **on** (`true`; YAML's `on` and `off` spellings
work too) and is config-file only (no flag, no environment variable). With it on, every request
apogee sends a server — a Turn's, a sub-agent's at any depth, a compaction summary's, a headless
run's, a `/schedule` firing's and an `apogee daemon` firing's — appends one line to `~/.apogee/server-stats.jsonl`: the server
entry's name, its endpoint reduced to scheme, host and path (no password, key, query or fragment),
the model that answered, the time to the first byte and to the first token, how fast the reply
streamed and how the attempt ended. No prompt, reply, request body or key name is ever stored. Set
`server-stats: off` and the file is neither written nor read; the measurement itself still happens, so the headless `upstream_attempt` lines keep coming. An edit
through `/settings` applies at once — the next request is recorded or not accordingly. The daemon
reads the key once, at startup, like the rest of `config.yaml`; a change reaches its firings on restart.

**Keeping the prompts you send for `↑` — `prompt-recall:`.** The last root key beside the block. It
is a switch that defaults to **on** (`true`; `on` and `off` work too) and is config-file only (no
flag, no environment variable). With it on, the interactive TUI appends every prompt you send to
this workspace's file under `~/.apogee/prompts/`, with the workspace path and the time, and loads
the newest 1000 at start-up so `↑` in an empty prompt box recalls them. Set `prompt-recall: off` and
those files are neither written nor read; `↑` still recalls the prompts sent since apogee started,
from memory only. No file is deleted: to clear what is already there, delete `~/.apogee/prompts/`, or the
one file of a workspace. An edit through `/settings` applies at once. Switched off, the next prompt
is not stored, and prompts already loaded stay in memory until you quit; switched on, prompts are
stored from the next one, and the stored ones are loaded at the next start. The key is
**global-only**: a [Project config](#a-projects-own-config--apogeeconfigyaml) that sets it is
ignored, with a notice. What the files hold is on the
[sessions page](sessions.md#prompt-history--up-arrow-recall).

## The servers you run models on

The `servers:` list is the **single definition** of what apogee can talk to — one
entry per server, OpenAI-compatible unless its `wire` says otherwise — and the
`server:` key names the one a session starts on.

```yaml
# ~/.apogee/config.yaml
servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    model: gpt-oss-20b           # optional; used as written — unset takes the server's first model
  - name: rented-box
    endpoint: https://llm.example.com
    api-key: sk-rented-token     # optional; or api-key-cmd: / api-key-env: — exactly one of the three
  - name: claude
    endpoint: https://api.anthropic.com
    api-key-env: ANTHROPIC_API_KEY
    wire: anthropic              # the Messages wire; openai (chat-completions) is the default

server: workstation
```

An entry's `name` is the label `/server` lists it under, the argument
`/server <name>` takes, the value `server:` points at, and the host name the status
footer shows while the session is on it — one name for all four jobs, so no two
entries may share one. What the footer says about that server — reachable, offline or
loading, the model it serves and its context window — is refreshed by the heartbeat, which asks
the server about every 60 seconds while it answers and every 10 seconds while the footer says
offline or loading, each timed from its last answer. A server you stop or reload outside apogee shows in the
footer on the next beat, a minute or so later; one you start again while the session is
offline shows within about ten seconds. Pressing ⏎ on a message while offline does not wait
for either: apogee notes `checking <endpoint>…`, asks the server at once, and sends the
message as soon as the server answers — provided the prompt box still holds what you sent.
If the server is still not there, the usual `cannot send — server offline` note follows and
the message stays in the box. `/continue`, `/compact`, and a `/model` refused because the
server is offline, also check the server at once, but stay refused: type them again once the
footer is back online.
A server that answers but is still loading its model is not offline: the footer says `loading`
(in the warning colour) where it would say `offline`, and the transcript notes
`server loading its model (<endpoint>) — a message sent now waits until it is up` once. A message
you send meanwhile is held: it stays in the box and goes out on its own when the server is up,
with `server back online`. If a check finds the server gone, rejecting or busy (HTTP 429)
instead, the usual `cannot send — server offline` note follows and the message stays in the box.
`/continue`, `/compact` and `/model` are refused while it loads, with
`cannot send — server loading its model (<endpoint>)`.
`endpoint` is required; `api-prefix` (the path the server's API hangs off below
`endpoint` — what apogee puts between `endpoint` and `chat/completions`, `models` or
`messages`, on either wire: absent, it is `/v1`; `/` means none, for a server that serves
`/chat/completions` and `/models` at its root, such as
[GitHub Copilot](#using-a-github-copilot-seat); llama.cpp's `/props` is never under it; a trailing
slash is ignored, and a value that does not start with `/`, or holds whitespace, `?`, `#` or a
`..` segment, is refused at startup with an error naming the entry), `api-key` (or `api-key-cmd` /
`api-key-env` — exactly one of the three), `model`, `parallel-agents`,
`working-window` (the room a session on that server works in, above),
`stream-idle-timeout` (how long a stream from that server may sit silent: absent, the
entry inherits the top-level key; `0` turns the cut off for that server alone; a length
of time like `30m` is that server's own window —
[above](#the-context-window-and-the-reply-stream)),
`effort-dialect` (which of the three wires carries the
thinking-effort dial, described above) and `wire` (which protocol family the
server speaks: `openai`, the chat-completions wire and the default, or
`anthropic`, the Messages wire — `<api-prefix>/messages` (`/v1/messages` by default), the
key sent as `x-api-key`, and the effort dial spelled by the wire itself, so an `anthropic`
entry names no `effort-dialect`; the heartbeat asks such a server only `<api-prefix>/models`, which
advertises no context window, so pin one with `context-window:`) are optional, as
are `description` — free
text saying what that server is **for**, which the `/sub-agents-server` picker
shows and which the model reads when you let it pick the seat
([below](#letting-the-model-pick-the-seat)) — and `llama-launcher`,
which lets apogee start, switch and stop that server itself — [below](#local-servers--llama-launcher).
`bypass` is optional too, and says what *delegations to* that entry run as
rather than how the server itself behaves — further down this section — and so
is `request-extra`, fields added to every request body sent to that server
([below](#extra-fields-in-every-request--request-extra)), `price`, what that
server charges per million tokens ([below](#pricing--price-and-currency)),
`vision`, whether the model there reads images ([below](#images--vision)), and
`fallback` with `fallback-after`, the servers to move to when this one fails mid-Turn
([below](#moving-to-another-server-when-one-fails--fallback)).

**A `.local` endpoint works in every build.** An `endpoint` may name a host by its
mDNS `.local` name — `http://Apollo-II.local:1111` — and the release binaries reach it
as a source build does. apogee asks the system resolver first; only when that fails for a
name ending in `.local` does it send an mDNS query of its own to the local network
(IPv4, sent again after 250 ms and 750 ms while no answer has come, waiting at most
three seconds) and connect to the address the server announces. Every
other name, and every `.local` name the system resolves, is looked up exactly as before.
When neither answers, the session says it is the **name** that failed rather than
reporting a bare lookup error:

    cannot send — server offline (http://Apollo-II.local:1111): host name Apollo-II.local did not resolve — use the server's IP address or add it to /etc/hosts

The cure is the one it names: put the server's IP address in `endpoint`, or give the
name an `/etc/hosts` line. See
[ADR 0091](../../.capcom/knowledge/decisions/adr-0091.md).

**A `model:` is used as written.** When an entry names a model, that id is the
model apogee asks for, whether or not the server's `<api-prefix>/models` (`/v1/models` by
default) lists it. A listed
id takes its context window from the listing; an id with a `:` suffix the server
does not list — an OpenRouter variant such as `vendor/model:nitro` — takes the
window of the base id before the `:` when that one is listed; any other unlisted
id runs with the window unknown, which leaves the Budget inactive and bounds each
request by a conservative assumption until you pin `context-window:`. Either way apogee says so once, in the
transcript:

    model 'vendor/model:nitro' is not advertised by the server; using it as configured (context window from base 'vendor/model': 128k)

A model you named is never swapped for another the server happens to list — a
wrong id fails loud on the next request instead of quietly running someone else's
model. Only an entry with **no** `model:` binds whatever the server lists first,
and follows it when that changes. See
[ADR 0085](../../.capcom/knowledge/decisions/adr-0085.md),
which amends ADR 0024 on this point.

**Several sub-agents at once.** When one reply asks for several delegations, apogee
runs them concurrently — as many at a time as that server's cap allows. Unset, the cap
is whatever the server says: a llama.cpp started with `--parallel N` advertises N slots
and N becomes the cap. A server that advertises nothing falls to a default read from
the entry itself: a **keyed** entry — one carrying `api-key`, `api-key-cmd` or
`api-key-env`, or speaking `wire: anthropic` — is a hosted server that serves parallel
requests as a matter of course, and runs up to **four** delegations at once; any other
entry, an unkeyed LAN or loopback server or the `--endpoint` flag's, runs them one at a
time, as apogee always has. `parallel-agents: N` (a file-only key) sets the width yourself,
and is a **pin** apogee never overrides — `parallel-agents: 1` is how a keyed server is
held serial. N is a whole number: a fraction or a float-written whole number is refused when
the config loads, rather than truncated to a width you did not write. Mind the trade the server makes for you:
`--parallel N` splits its context into N slots, so more parallel agents means a smaller
window each — the per-slot number is the one apogee has always shown you. A sub-agent's
own delegations stay one at a time. When a reply asks for more delegations than the
width allows, the ones past it wait for a slot, and the model is told so once: the last
result of that group ends with one line stating the width the group actually ran under —
`[1 of this group's 3 delegations ran after the others finished — the width is 2]` —
so it does not read results that arrived in two waves as one. A group that fit inside
the width carries no such line, and neither does a group in which a delegation was
skipped, refused or never started. `apogee headless` resolves the cap the same way a
session does: the pin if the entry carries one, otherwise a single look at what the
server advertises, taken once as the run is composed, and otherwise the entry's default
above. A scheduled firing runs at the
width the session it fires beneath is running at, read when it fires — so a `/server`
switch carries the new server's cap into the next firing. A `/model` profile load that
moves the session arrives at the new server's cap the same way: the entry a profile load
builds pins nothing, so it starts at that entry's default — four when the launcher's
config carries an api-key for the profile, one otherwise — and the server's own first
heartbeat, which must bind a model before anything can be sent, replaces it with the
slot count the server actually has.

**Delegations can run on a server of their own.** The root `sub-agents-server:`
key names the entry every delegation runs on: your conversation stays on the
session's server while sub-agents fill that one, and each delegated run says
which model it ran on. Any entry may be named, the one this session is on
included, and leaving the key unset is what apogee did before it existed —
delegations share the session's server. Unattended runs honour the key too: an
`apogee headless` prompt, a daemon Schedule's firing and a `/schedule` Firing
each resolve the named entry once while they compose and delegate there — and a
Firing raised from a session that has re-pointed the key with
`/sub-agents-server` follows the pick rather than the file as it was at launch.
If the named server's API key cannot be resolved, delegations
fall back to the session's own server and the reason is reported once. A name no
entry carries is not refused either: apogee says which name went missing, lists
the names your file does carry, and routes to the session's server.

    sub-agents: no servers entry named "rented-bx" — delegations run on the session server (configured: workstation, rented-box)

**And they move mid-session.** `/sub-agents-server` opens a picker over your
entries — `/sub-agents-server <name>` takes one straight away — and every
delegation spawned after the pick runs there; sub-agents already working stay on
the server they started on. The pick is written back into the file as
`sub-agents-server: <name>`, the way `/server` records its own choice, so your
next session delegates to the same place without being asked. Unlike the file's key, a name the picker
does not know is refused and nothing moves. It is the verb for changing the key
from inside apogee: the `sub-agents-server` row on the
[settings screen](commands.md#the-settings-screen--settings) has no picker of its
own — it reads `auto (session server)` while the key is unset, and `⏎` on it opens
your editor the way every other block-valued row does — because a picker on that
row would read as the *session's* own upstream switch, which is the one thing this
key does not do.

**And the last row is the way back out.** Under your entries the picker offers
one more row — `auto`, whose second cell reads
`— no routing; delegations run on this session's own server` — and it names no
entry: taking it, or typing `/sub-agents-server auto`, points the delegations
back at the server this session is itself talking to and *removes* the
`sub-agents-server:` key from the file, so the opt-out survives a restart the
same way a pick does. The line it writes says which write it was:

    sub-agents server: auto · this session's own server · sub-agents-server: cleared

where a named pick reads `· sub-agents-server: saved` instead — the two are
opposites and never interchangeable. A `servers:` entry you actually named
`auto` still wins in both forms: the entries are your file's, the row is the
picker's, and the file answers first.

Sub-agents there also ask for thinking effort the way that server understands
it — the entry's `effort-dialect:` if it names one, else whatever the server
advertises. A target that advertises no dialect and pins none is the
one gap: its delegates keep speaking the *session* server's dialect, so a
sub-agent's request to think less can go out in a shape the target server
never reads — most visibly when a long sub-agent run compacts and its summary
comes back as reasoning and nothing else. apogee tells you once when it routes
there:

    sub-agents: rented-box advertises no thinking-effort dialect — delegates there speak this session's; set effort-dialect: on its entry

Adding `effort-dialect:` to that entry — the same key, the same
values as above — is the fix.

**And an entry can say what delegations to it run as.** One more key is legal on any
`servers:` entry — `bypass:`, in the root key's shape verbatim — and it is that entry's
**delegation posture**: not how the server behaves, but what a sub-agent routed there runs with. It
applies while that entry is the `sub-agents-server:` target and never to the session itself, so
where the parent happens to be running has no bearing on what its children run as.

```yaml
# ~/.apogee/config.yaml
servers:
  - name: rented-box
    endpoint: https://llm.example.com
    bypass: false      # delegations there run with advise and shape Reactions on
```

It **replaces whole** what the child would otherwise have inherited.
An **absent** `bypass:` leaves the child inheriting the parent's *live* flag at spawn — the rule
delegations have always followed, and the reason the key is written as it is: an explicit
`bypass: false` is a posture in its own right, not the same thing as leaving the key out. Either way
the child keeps its Floor guards — those are engine behaviour, not something a posture can take
away — and it inherits every Reaction the parent has armed bar the ones marked top-level-only.

It is legal on **any** entry by design, the way `context-window:` is — which entry takes the
delegations is the root `sub-agents-server:` key's answer, and that answer moves inside a running
session. A posture written on an entry nothing currently delegates to is therefore a description of
what would happen there, not a defect.

**A config that still flags an entry is offered the move.** Earlier builds marked
the delegation target with a `sub-agents:` flag on the entry itself. Nothing reads
that flag any more, so a file still carrying it would quietly delegate to the
session's own server; where apogee finds one it says so at start-up and offers
one edit — `move it` writes `sub-agents-server: <name>`, drops the retired flag,
and re-points this session's delegations at that entry there and then. `not now`
leaves the file exactly as it is and the offer comes back at the next start-up.
The pane arms like the plaintext-key offer: a `⏎` already in flight when it
appears answers nothing. An unattended `apogee headless` run never prompts, and neither does
`apogee daemon`, so each gets a stderr notice naming the entries instead — the same bargain a
plaintext key gets (the daemon's says "the daemon never prompts"):

    apogee: cheaper still carries the retired sub-agents: true flag in ~/.apogee/config.yaml, and headless runs never prompt, so apogee cannot offer to migrate it. The flag no longer routes anything — set sub-agents-server: <entry> at the root of the file and drop the flag.

**`server:` keeps itself current.** Every `/server` switch onto a listed entry
splices `server: <name>` back into the file — that one key, your comments and layout
untouched — so your next start begins where you left off. A move onto a server the
list does not name (an `--endpoint` URL, a llama-launcher profile) has no name to
record and writes nothing.

**And it can remember the model too.** `remember-model:` (a file-only key, on by
default; set it to `false` to opt out) makes an explicit `/model` pick write itself into that entry's
`model:` key, so your next session on that server starts bound to it. A
launcher-fronted entry records the Launch profile name in `launch-profile:`
instead, and an interactive session that starts there loads that profile again —
unless any server is already running under that launcher, which apogee joins
rather than replaces. Only an explicit pick or a committed load records: a model
change the heartbeat merely observed, and the `--model` / `APOGEE_MODEL`
overrides, never write anything. See
[ADR 0048](../../.capcom/knowledge/decisions/adr-0048.md).

**The first run asks.** With `server:` unset, apogee starts with **no server
bound** — no engine constructed, nothing pointed anywhere — opens the `/server`
picker over your entries, and records what you choose. A `server:` naming an entry
that is gone is handled the same way: apogee says which name went missing and opens
the picker, rather than refusing to start. With the list empty it opens
[`/settings`](commands.md#the-settings-screen--settings) instead and points you back at this
file — add an entry and restart. `apogee headless` and `apogee probe` have nobody
to ask, so there a startup with no determinable server is refused outright, naming
the config file and the line or block that would fix it.

**An override runs one session elsewhere.** `--endpoint` / `APOGEE_ENDPOINT` starts
this run on an unlisted server: it wins over any `server:` name, takes its bearer
token from `APOGEE_API_KEY` and its model hint from `--model` / `APOGEE_MODEL`, and
is never written back. Such a server cannot take images: there is no entry to set
[`vision: true`](#images--vision) on and no flag for it, so an image there is refused with
the advice to add a `servers:` entry for it with `vision: true` and start with
`--server <name>`. `--server` / `APOGEE_SERVER` picks a listed entry by name
instead, riding the ordinary flag-over-env-over-file precedence on the `server:`
key; with no endpoint override, the key and hint variables overlay those two fields
of whichever entry the session starts on.

**A config in the retired schema migrates itself, once.** The four top-level keys
this schema replaced — the endpoint, the api key, the alias and the model hint that
used to sit outside any list — are folded into a `servers:` entry plus a `server:`
pointer the first time this build reads the file: the original is copied to a
timestamped `config.yaml.bak-YYYYMMDD-HHMMSS` sibling first, your comments and every
other key survive the rewrite, the result is re-parsed and compared against the
original before it replaces the file, and one startup line names what moved and
where the backup is. If the fold cannot be made
safely — no `endpoint:` among those keys, a name the list already uses, a `server:`
you already set — **nothing is written at all** and the error carries the block to
paste in their place. A config already in the new schema is never touched.

### Extra fields in every request — `request-extra:`

Some servers take knobs in the request body that apogee has no key for — a
gateway's routing preferences, a provider's prompt-cache key. `request-extra:` on a
`servers:` entry carries them: a mapping apogee adds to **every** request body it
sends that server — your Turns, sub-agents routed there at any depth, compaction
summaries, the session-title call and `apogee probe`'s model battery alike. Apogee
does not read it; it only passes it along, so any provider's own vocabulary works.

```yaml
# ~/.apogee/config.yaml
servers:
  - name: openrouter
    endpoint: https://openrouter.ai/api
    api-key-env: OPENROUTER_API_KEY
    model: qwen/qwen3-coder
    request-extra:
      provider:
        order: [cerebras, groq]   # try these providers first, in this order
        allow_fallbacks: false    # and no others
  - name: openai
    endpoint: https://api.openai.com
    api-key-env: OPENAI_API_KEY
    request-extra:
      prompt_cache_key: apogee-main   # keep this workload's prompt cache together
```

It is merged over the body apogee builds as a JSON Merge Patch
([RFC 7396](https://www.rfc-editor.org/rfc/rfc7396)): a mapping merges key by key into
the one already there (so a `request-extra:` `reasoning:` block adds to the reasoning
object the thinking-effort dial writes rather than replacing it), a plain value or a
list replaces what was there, and `null` removes the key. The keys apogee writes
itself — `model`, `messages`, `stream`, `stream_options`, `tools` and `system` — are
refused at start-up, `null` included, because overriding them would change what the
session is rather than add a knob beside it; a nested key of the same name inside
your own block (`provider: {model: …}`) is yours. A value that is not a mapping is
refused too, and so is a key that is not a string — `1:` or `true:`, at any depth and
inside lists — since a JSON key is text; quote it (`"1": x`) to send it. With no `request-extra:` the request is byte-for-byte what it was
without the key.

On a `wire: anthropic` server, a thinking effort from `low` up also turns the model's
thinking on (`thinking: {"type": "adaptive"}`). For `off`, `none`, `minimal` or no effort
at all, apogee sends the least thinking the model accepts, chosen by the start of the
model id:

| Model id starts with | What `off` sends |
|---|---|
| `claude-opus-5-5`, `claude-fable-5`, `claude-mythos-5` | no `thinking` key and `output_config.effort: "low"`. These models have no off switch, so they still think a little |
| `claude-sonnet-5-5` | `thinking: {"type": "between_tools"}` |
| anything else | `thinking: {"type": "disabled"}` |

A model that rejects `disabled` but is not in this table fails with a 400 until apogee
learns its id. Unless thinking is `disabled`, apogee leaves `temperature`, `top_p` and
`top_k` out of the body it builds, because the API restricts them while the model can think.
`request-extra:` is merged after that and is not checked, so a `temperature` or `top_k`
you put there is still sent and still conflicts with thinking: leave sampling knobs out
of an anthropic entry's `request-extra:`. Compaction summaries and session naming always
ask for `off`, so they get the same shape: no thinking on most models, and the least the
model allows on the ones above.

### Pricing — `price:` and `currency:`

A `servers:` entry may say what that server charges, so apogee can put a cost on
the tokens a session spends there. `price:` takes three rates, each the price of
**one million tokens**: `input` for prompt tokens, `output` for generated ones and,
optionally, `cached-input` for prompt tokens the server served from its cache.
Leave `cached-input` out and cached tokens cost the `input` rate. The root key
`currency:` names the currency all the rates are in. It defaults to `USD`.

```yaml
# ~/.apogee/config.yaml
currency: EUR
servers:
  - name: openrouter
    endpoint: https://openrouter.ai/api
    api-key-env: OPENROUTER_API_KEY
    price:
      input: 0.30         # per 1M prompt tokens
      output: 1.20        # per 1M generated tokens
      cached-input: 0.03  # optional; defaults to the input rate
  - name: workstation     # no price: — calls to it are not costed
    endpoint: http://192.168.64.1:1111
```

A server with no `price:` is not costed. A rate of `0` is a price, not a missing
one: use it for a free tier.

`currency:` is only a label. apogee prints it next to each amount as you wrote it
and converts nothing, so one currency covers every server: write each server's
rates in that currency. Any short word or symbol works (`USD`, `EUR`, `€`,
`credits`), up to 16 characters.

apogee refuses to start when a value is wrong:

- a `price:` block with no `input` or no `output` rate;
- a rate that is negative, not finite (`.nan`, `.inf`) or not a number;
- a key inside `price:` other than the three rates;
- a `price:` that is empty or not a mapping;
- a `currency:` that is blank, longer than 16 characters, or holds a control character.

Both keys are config-file only. `/settings` shows `currency:` but does not edit it,
because changing the label alone would change what every rate means.

### Images — `vision:`

apogee sends images only to a server whose entry says it accepts them, with
`vision: true`. apogee cannot find this out by asking the server, so you set it on
each entry whose model reads images:

```yaml
servers:
  - name: claude
    endpoint: https://api.anthropic.com
    api-key-env: ANTHROPIC_API_KEY
    wire: anthropic
    vision: true
  - name: workstation     # no vision: — images are refused here
    endpoint: http://192.168.64.1:1111
```

You attach an image with an `@` reference to a PNG, JPEG, GIF or WebP file
([file references](commands.md)). An image you attach on a server without
`vision: true` is not sent: apogee says
`server "workstation" does not accept images: set vision: true on its servers: entry`.
A server you start on with [`--endpoint`](#the-servers-you-run-models-on) has no entry to
set the key on, and no flag turns it on, so an image there is refused with
`server "<host>" does not accept images: an --endpoint server cannot turn vision on — add a servers: entry for it with vision: true and start with --server <name>` —
`<host>` is the name apogee gives that run's server, taken from its address.
An image is refused if it is over 5 MiB, or if it would bring the images in one
message past 5 MiB together; the message names the file and the limit.

Images already in the conversation stay there when you move to a server without
`vision: true` with `/server`. That server is sent the line
`[image omitted: <name>]` in place of each one, and a later move back to a server
with `vision: true` sends the images again. A sub-agent routed to another server
follows that server's `vision:`.

### Moving to another server when one fails — `fallback:`

A server entry can name other entries to move to when that server fails in the middle of
a Turn, so the Turn goes on instead of being abandoned. It is off unless you set it: an
entry without `fallback:` behaves exactly as before.

```yaml
servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    fallback: [rented-box, claude]   # tried in this order
    fallback-after: 5m               # how long to wait for workstation first; default 2m
  - name: rented-box
    endpoint: https://llm.example.com
    api-key-env: RENTED_API_KEY
  - name: claude
    endpoint: https://api.anthropic.com
    api-key-env: ANTHROPIC_API_KEY
    wire: anthropic
```

`fallback:` is a list of the names of other `servers:` entries, in the order to try them.
`fallback-after:` is a length of time like `2m` or `90s`, at a default of **2m**; `0` or
a negative length is refused, because a wait of nothing would leave a server that is only
reloading its model.

**A server still loading its model.** While llama-server loads a model it answers every
request with a 503 `Loading model` reply. On an entry with no `fallback:`, apogee waits the
load out instead of failing the Turn: it sends the request again after 1 s, then 2 s, 4 s
and every 8 s after that, for up to 10 minutes; Esc stops it. Each model call that starts such a
wait says so once — `<server> is still loading its model (HTTP 503) — waiting up to 10m` — as a
note in the TUI, a line on a headless run's stderr and in the daemon's log. On an entry that names a
`fallback:` list a Turn does not wait: the 503 is retried twice like any other 5xx and then
starts the move described below, so `fallback-after:` decides how long the server gets. A
compaction's summary call is the exception: it never starts a move, so it waits the load out
even on such an entry, as it would on one with no `fallback:`.

**What starts a move.** Only a fault that would end the Turn today, and only once the
[re-stream budget](#the-context-window-and-the-reply-stream) is spent: the server cannot be
reached, the connection drops, the request times out or the stream goes silent past
`stream-idle-timeout:`, or the server answers with a 5xx, 429 or 529 (Anthropic's
`overloaded_error` counts as 529, and its `api_error` as a 500). Any other 4xx (400, 401,
403, 413, …), a reply too large for the window, and an empty or capped reply never start a
move, because another server would not fix them.

**First, a wait.** apogee asks the failed server, as the heartbeat does, for up to
`fallback-after:`. If it answers in that time, the failed request is sent to it again and
nothing moves. That happens at most once per Turn: a second failure in the same Turn skips
the wait.

**Then the move.** apogee tries the list in order, one heartbeat each, and moves to the
first server that answers. The partial reply is dropped, the session takes that server's
model, and the failed request is sent there again. A fallback with a smaller context window
is handled the way any too-large request is. If no fallback answers, the Turn ends as it
does today (`apogee headless` exits 3). A fallback's own `fallback:` list is never followed:
there is no chaining.

In the TUI the move is one line in the transcript —
`server fallback: <server> (<model>) failed (<fault>); continuing on <fallback> (<model>) after waiting <time>`,
or `sub-agents server fallback: …` when the moved server is `sub-agents-server`'s — and after a
move of the session's own server the footer, the heartbeat and the
[llama-launcher](#local-servers--llama-launcher) commands follow the fallback. When that Turn
ends, the fallback model's profile takes effect as it does after `/server`: its `tools:`
roster applies, and an `/effort` level the fallback model does not offer is cleared, with a
note saying so.

**The move is one-way.** apogee never moves back to the first server by itself; in the TUI,
`/server` moves you back when you want. It moves the whole seat: the session and every
sub-agent running on the session's server move together, and sub-agents sent to
`sub-agents-server` follow that entry's own `fallback:` list — once that seat has moved, later
sub-agents go to its fallback too, until `/sub-agents-server` (or an edit of the
`sub-agents-server:` key) moves it back. A background workflow running on the session's
server moves with it too: when one of its sub-agents hits the failure, the whole seat moves,
the session included. The exception is a background workflow you left behind with `/server`:
it keeps running on the server it started on, and a failure there ends that item as it
always has, without moving the session. A resumed session starts on
the server you configured, not on the fallback.

A `fallback:` name that no entry has, the entry's own name, or a name listed twice is
refused when the config loads, with an error naming the entry and the bad name. A server
you start with `--endpoint` has no entry, so it has no fallback.

### How fast each server answers — the picker summary

With [`server-stats:`](#keeping-the-session-store-bounded--sessions) on (the default),
every request apogee sends is timed, and the `/server` and `/sub-agents-server` pickers
show what that record says after each entry:

    workstation — http://192.168.64.1:1111 · ttft 1.8s · 42 tok/s · 2/20 failed

`ttft` is the median time from sending a request to the model's first output of any
kind — reasoning, text or a tool call; `tok/s` is the median rate of the reply after
that first output, from the token count the server reported (until five replies carry
a count it reads `— tok/s` — never an estimate); `2/20 failed` counts the attempts, retries
included, that ended in a fault. The figures cover the newest 50 attempts against that
entry's endpoint with the model the entry is bound to, or — when it has no record for
that model yet — the model it last recorded, named in parentheses first so the numbers
are never read as the bound model's. Attempts you cancelled count toward nothing.
Under five counted attempts the row says `· no data`. On a narrow terminal the
endpoint goes first, then the summary is shortened; the entry's name is never cut.
With `server-stats: off` the pickers show no summary at all. Each attempt's own
figures — time to the first byte as well as the first token, the total time and how
it ended — are listed by [`/inspect`](commands.md) and written as `upstream_attempt`
lines by [`apogee headless`](headless.md).

### Using OpenRouter

- **Variant slugs are used as configured.** `model: vendor/model:nitro` (fastest
  providers first) or `:floor` (cheapest first) goes to OpenRouter exactly as written,
  and the window comes from the listed base model — see
  [A `model:` is used as written](#the-servers-you-run-models-on) above. That makes a
  variant slug the zero-configuration way to ask for speed or price; `request-extra:`'s
  `provider:` block is the way to name providers yourself.
- **Keep-alives count as the stream being alive.** While a provider queues a request,
  OpenRouter sends SSE comment lines (`: OPENROUTER PROCESSING`) before the first
  token. Those reset [`stream-idle-timeout:`](#the-context-window-and-the-reply-stream)'s clock like any
  other bytes, so a request that sits in a queue is not cut however long it waits —
  the timeout only catches a connection that goes wholly silent. The picker's `ttft`
  is what shows a slow queue.
- **An error shows its `metadata`.** OpenRouter puts the provider's own error text in
  `error.metadata` (often `metadata.raw`), so apogee prints it after the message as
  ` (metadata: …)` — see [The upstream API key](#the-upstream-api-key) for the error format.

### Using a GitHub Copilot seat

A GitHub Copilot seat serves an OpenAI-compatible API at `https://api.githubcopilot.com`,
with `/chat/completions` and `/models` at its root and no `/v1`, so its entry says
`api-prefix: /`:

```yaml
servers:
  - name: copilot
    endpoint: https://api.githubcopilot.com
    api-prefix: /                # Copilot's paths have no /v1
    api-key-cmd: gh auth token   # a second gh account: gh auth token --user <login>
    model: gpt-4.1               # name one — the listing's first id may not be a chat model
```

- **The key is the GitHub CLI's token.** `api-key-cmd: gh auth token` hands apogee the
  token `gh` already holds for the account you are signed in with; with two accounts
  signed in, `gh auth token --user <login>` picks one. apogee does no Copilot token
  exchange and sends no editor headers, so a seat that refuses the `gh` token does not
  work this way.
- **Name a `model:`.** The listing holds every model the seat can see, and its first id
  is not necessarily a chat model; an entry with no `model:` binds that first id.
- **The context window comes from the listing.** Copilot's `/models` gives each model's
  window (`capabilities.limits.max_context_window_tokens`), and apogee reads it there, so
  no `context-window:` pin is needed.
- **Some listed models are refused.** A model Copilot serves only on its Responses API
  answers `unsupported_api_for_model`, and some others answer `model_not_supported`
  though the listing names them; apogee shows the server's message with that code
  (`apogee: upstream HTTP 400: … (unsupported_api_for_model)`). apogee speaks chat
  completions only: choose another model.
- **Whether your seat may be used this way is your call.** A Copilot seat — a corporate
  one above all — comes with its owner's terms on which clients may use it. apogee does
  not check them; reading them is up to you.

### Letting the model pick the seat

Everything above settles where delegations run before the session starts. The
root `sub-agents-choice:` key can hand that decision to the top-level model
instead, one delegation at a time.

```yaml
# ~/.apogee/config.yaml
servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    model: gpt-oss-20b
    description: the big local model, for review, design and ambiguous investigation
  - name: grunt-box
    endpoint: http://192.168.64.9:1111
    model: qwen3-4b
    description: small and fast, good at greps, file reads and mechanical edits

server: workstation
sub-agents-server: grunt-box
sub-agents-choice: model      # fixed (the default) or model
```

`fixed` is the default and is what apogee did before this key existed:
`sub-agents-server:` decides, and every delegation goes where it points. `model`
adds one optional argument to the sub-agent tool — `run_on`, which takes
`session` (this session's own server) or `sub-agents-server` (the entry
`sub-agents-server:` names). A call that says nothing is unchanged: it runs
wherever `sub-agents-server:` would have sent it, so turning the key on moves
nothing by itself. The `sub-agents-choice` row on the
[settings screen](commands.md#the-settings-screen--settings) switches it live,
and the change applies to the next request.

The choice is offered to the **top-level** model only. A sub-agent's own tool
never carries `run_on`, so a delegation's own delegations stay where their
parent ran.

**The model chooses from what you wrote.** With `model` on, apogee adds one line
to the host orientation it already sends, describing both places a delegation can
go in the same words — the model, the entry's name, and the entry's
`description:`:

    - Delegations: run_on "session" = gpt-oss-20b on workstation — the big local model, for review, design and ambiguous investigation; run_on "sub-agents-server" = qwen3-4b on grunt-box — small and fast, good at greps, file reads and mechanical edits; unset = sub-agents-server. Keep judgment-heavy sub-tasks (review, design, ambiguous investigation) on the stronger seat and send mechanical ones (search, mechanical edits, running tests) to the other.

`description:` is the only part of that line you write, and it is why the key is
worth having: a choice between two bare names is a coin toss. The line carries
**no availability state** and moves only where you move it — `/server`,
`/model`, `/sub-agents-server` — so a server going down, or coming back, never
rewrites the system prompt mid-session.

**When the far seat is not there.** A delegation that asked for
`sub-agents-server` while there is no usable target — the server is down, its key
will not resolve, the name matches no entry — still runs. It falls back to the
session's own server, exactly as a fixed route does, and its result gains one
last line so the model that made the choice can see it was overruled:

    note: ran on the session server — the sub-agents server was unavailable

You are told the same thing once, by the routing notice `sub-agents-server:`
already prints; the note is for the model, on the result of the call that asked.

**Two seats in one reply.** When one reply's delegations land on both servers,
apogee runs that batch at the smaller of the two `parallel-agents` caps, so
neither box is oversubscribed. A reply whose delegations all land on one seat
runs at that seat's own cap, exactly as above.

See [ADR 0069](../../.capcom/knowledge/decisions/adr-0069.md).

### Handing a delegation files to start from

The root `sub-agents-context:` key adds one optional argument to the sub-agent
tool: `context`, a list of files a delegation can name for its sub-agent to
start from.

```yaml
# ~/.apogee/config.yaml
sub-agents-context: on      # off (the default) or on
```

`off` is the default and leaves the sub-agent tool exactly as it was. `on`
publishes `context` on every sub-agent tool the session builds — a sub-agent's
own included, and an unattended run's. Any word other than `on` or `off` is
refused at start-up with the key named. How a delegation uses the argument —
what may be read, what is refused, and where the files land — is under
[Delegated sub-agents](#delegated-sub-agents--what-one-may-spend).

The key is set in `config.yaml` only, with no flag and no environment variable,
and unlike `sub-agents-choice` it has no live switch: its
[`/settings`](commands.md#the-settings-screen--settings) row shows the value and
`⏎` opens your editor on its line. An edit takes effect at the next start,
because the sub-agent tool is built once, when the session starts.

**Why it ships off.** `context` changes what a sub-agent reads before its task,
so it is new model-facing surface, and apogee's rule is that nothing which shapes
what a model sees ships on until a bench run shows the model does better with it
than without ([ADR 0087](../../.capcom/knowledge/decisions/adr-0087.md) D8). An
untouched config leaves the sub-agent tool byte-for-byte what it was before the
key existed.

## The upstream API key

A local server usually wants no credentials, but some do: llama.cpp started with
`--api-key`, LM Studio, a remote vLLM, any keyed OpenAI-compatible proxy. Give
apogee that token and it rides **every** wire to the endpoint as
`Authorization: Bearer <key>` — your conversation, the periodic heartbeat, and
both halves of `apogee probe` — so a keyed server never leaves the footer stuck
on a `401` while the session works. It belongs to the server that wants it, so it
lives in that server's entry:

```yaml
# ~/.apogee/config.yaml
servers:
  - name: rented-box
    endpoint: https://llm.example.com
    api-key: sk-my-server-token
```

```console
$ APOGEE_API_KEY=sk-my-server-token apogee
```

The environment variable **overlays** the key of the entry this session starts on
(and carries the token for an `--endpoint` override, which has no entry to take one
from), and there is **no `--api-key` flag** on purpose: a secret typed on the
command line lands in your shell history and in `ps` output on every OS. Leave the
key out — the local default — and no `Authorization` header is sent at all, exactly
as before this key existed.

The value is never displayed: `apogee probe` reports only *whether* a key was
resolved (`api key: configured (sent as a bearer token)` — or `sent as x-api-key`
on an `anthropic` entry), the settings screen
summarizes the whole `servers:` block rather than rendering it, and the provider
client redacts the key from any error text the server echoes back. One caveat is
yours to weigh: `config.yaml` is plain text, so on a shared machine prefer the
environment variable, or restrict the file's permissions yourself.

**A server's error shows its message, not its JSON.** When a server refuses a request with a
4xx answer whose body is a JSON `error` object, apogee shows
`apogee: upstream HTTP <status>: <message> (<code>)` — the code part only when the server sent
one — plus ` (metadata: …)` when the error carries a `metadata` object, such as OpenRouter's
`metadata.raw`. Any other body, every 5xx and a context-overflow answer show as the server sent
them, and a key the server echoed back is still redacted.

**The key need not live in this file.** An entry names its key one of three ways, and
**exactly one** of them — a second source on one entry is a startup refusal, because
nothing can say which one the file meant. `api-key:` is the literal token above.
`api-key-cmd:` is a command whose standard output *is* the key
(`api-key-cmd: pass show apogee/rented-box`,
`api-key-cmd: op read op://Private/rented-box/credential`), so the token stays in the
manager that already holds it: the line is split on spaces and quotes and run **with no
shell** — pipes, redirections and `$VARIABLES` need a wrapper script of your own — and
the command's stdout, trailing whitespace trimmed, is the key. Its **program is resolved
before it runs and refused if it lands inside the workspace**, the way apogee fences every
program it executes (`apogee probe model`, like `apogee probe`, measures it against the
directory it runs from, its workspace; a daemon Firing is judged per Firing against the Firing's workspace, a key the same
command already answered elsewhere included): the config file is yours, the workspace is the
model's, and a key command sitting in the latter would hand the model the credential the key
source exists to protect. So a wrapper script of your own belongs outside the workspace, or is named by an
absolute path. `api-key-env:` names an
environment variable rather than holding a key (`api-key-env: OPENROUTER_API_KEY`), read
from the environment apogee itself was started in — and dropped from the environment every
tool subprocess and every `advise:` or `gate:` reaction command is handed, so a command the model chose cannot
read that key back out. A `run:` reaction command is your own notifier, its output never reaches
the model, and it inherits the environment whole. That scrub is one list, whichever server the session is on: the
union of every entry's `api-key-env:` name, every webhook reaction's `headers-env:` names, every
`mcp-servers:` entry's `headers-env:` names and `client-secret-env:` name, and `APOGEE_API_KEY`. A stdio MCP server is the exception — it inherits apogee's full environment
unless its entry sets `env-allowlist:`. Both resolve the first time this session actually
needs that server's key — never at startup for entries you do not use — and a key that
resolved is remembered for the rest of the session, while a failure is not: a locked keychain
or a dismissed prompt is asked again at the next use. A non-zero exit, a 60-second timeout, empty output,
or an unset or empty variable is an **error** naming the entry, never a silent keyless
request: "no key" is spelled by leaving all three keys out.

**A plaintext key earns an offer to move.** When the machine has a secret store
apogee can use — the macOS Keychain, or a Secret Service keyring via
`secret-tool` — startup offers to move each plaintext `api-key:` into it. Taking
the offer stores the key, reads it back through the very `api-key-cmd:` line
about to be written, and only on a match rewrites the entry — one line, comments
and layout untouched. "Not now" asks again next start; "never for this entry"
writes `plaintext-key-ok: true` beside the key and is not asked again. Like the
approval prompt, the offer takes no `⏎` for a moment after it appears, so a key
you were already pressing cannot answer it. A machine
with no usable store — and every unattended `apogee headless` run, and `apogee daemon`
at start-up (the daemon never prompts either) — gets a notice naming the entries and the
alternatives instead.

A move that fails ends with the two commands that finish it by hand. The usual
case is a locked keyring on a machine with no GUI agent to unlock it: `secret-tool`
waits for a prompt nobody can answer and times out. Run from a terminal, the same
tool prompts there instead — so paste the store command the notice quotes
(`secret-tool store --label='apogee: <entry>' service apogee entry <entry>`, or
`security add-generic-password -U -s apogee -a <entry> -w` on macOS), type the key
when asked, and replace the entry's `api-key:` line with the quoted
`api-key-cmd:` line.

## Local servers — llama-launcher

`/server` moves a session between servers that are **already running**. Bringing one
*up* is what [llama-launcher](https://github.com/airiclenz/llama-launcher) does — a
separate tool that stores the **Launch profiles** llama.cpp itself has no store for:
which model file, which server (llama.cpp, Ollama, LM Studio), and under what flags.
Apogee imports it as a library, so three commands act on this machine's servers:

- **`/model`** — make the world serve a profile. While the session is on a server entry
  that names a launcher, "switch model" is answered from the launcher's side: the picker
  lists the **Launch profiles**
  its config defines, in the launcher's own order (favourites first), instead of the
  one-row list a single-model server advertises. Each row carries the backend, the
  context window the profile configures, `· running` when that profile is live right now,
  and the port when it is not the one this session is pointed at; the profile already
  serving this session is not offered, so every row you can see switches something.
  `/model <name>` activates one by name. On a server with no launcher the verb is
  unchanged — what the server advertises, minus the model you are already on.
- **`/unload-model`** — free the model of the server this session is on. On a *managed*
  llama.cpp server the model is baked into the process, so unloading it stops the
  server — the transcript says which of the two happened.
- **`/stop-server`** — stop the server this session is on; the footer turns offline at the
  first heartbeat that cannot reach it, and nothing is sent to it until it answers again.

All three are ordinary menu rows. The last two name what they act on, which is what makes
them safe to offer: neither can touch anything but the server this session is talking to.

Apogee never becomes a process manager. The launcher **actuates**, the periodic
heartbeat **observes**, and it is the next beat that binds whatever it finds — the same
path a model changed from the server side already travels. A profile that resolves to
another server moves the session there, conversation and all, exactly like `/server`; a
profile on the server you are already on moves nothing.

A load blocks while the server comes up, so it is narrated rather than modal: each
launcher step lands as a transcript note as it happens, and the footer's model slot
shows `loading <profile>…` until the beat binds. One actuation runs at a time — while
one is in flight, sends, `/bg` and the other switching commands are refused with a single line
— and there is no mid-flight cancel: `/stop-server` is the cancel, available the moment
the verb returns. When the health wait times out the launcher deliberately leaves the server
running and names its PID and log path; apogee prints that and adds the honest coda —
the heartbeat will bind it if it comes up.

After any of the three commands, the first heartbeat that cannot reach the server turns the
footer offline straight away, not after the usual two misses. So a load that timed out while
the server was still starting can show offline briefly until the server answers — then
`loading` while it loads its model, if it says so.

One **file-only** key drives all of it, and it belongs to the server it fronts:

```yaml
# ~/.apogee/config.yaml
servers:
  - name: workstation
    endpoint: http://192.168.64.1:1111
    llama-launcher: auto         # absent = no launcher · auto = its default config · or a path
  - name: rented-box
    endpoint: https://llm.example.com
```

**The launcher follows the session.** While you are on an entry that carries the key,
`/model` answers from the launcher's side and the other two verbs act on that server;
`/server` onto any other entry — the rented box above, an OpenRouter — and the same
`/model` goes back to listing what *that* server advertises. A
[server fallback](#moving-to-another-server-when-one-fails--fallback) moves it the same way:
once the session's server has moved, the three verbs act on the fallback's own launcher, or
on none when its entry has no key. This is the point of the
key living on the entry: one config can hold a machine you launch models on and a remote
provider whose model list you would rather not lose. Coming home is the two steps it
looks like: `/server workstation`, then `/model`.

Absent (the default) means **no launcher for that server**: `/model` simply lists what
it advertises, and `/unload-model` and `/stop-server` answer
`llama-launcher not configured — set llama-launcher: in config.yaml or install the launcher`.
`auto` reads the launcher's own default config under
your home directory — `~/.config/llama-launcher/config.yaml` — and a path reads that
config instead (`~` expands). Nothing is checked at startup — a config that is not there
is reported the first time a command reaches for it, naming the path, never as a refusal
to start — and every command re-reads the file, so a profile added in the launcher's own
TUI is offered by the next `/model`.

Activating a profile that resolves to an endpoint no entry names keeps the launcher on
for that session, so the next `/model` still answers from its side. A session started
with `--endpoint` carries no launcher at all.

**Upgrading from the old global key.** `llama-launcher:` used to sit at the top level and
turn the integration on for every server at once. A config that still sets it is refused
at startup, with the file, the line, and the complete `servers:` entry to paste in its
place — an old bare `llama-launcher:` (the auto-detect shape) becomes `auto`, and an old
`off` needs only the deletion, since an entry with no key already has the launcher off.

Two limits are worth knowing. The launcher runs local processes, so the verbs that start
and stop one need a Unix-like host: on **Windows** apogee still builds and everything the
launcher drives over HTTP works (discovery, loading and unloading models against Ollama
or LM Studio, activating a profile on a server that is already up), while starting a
managed `llama-server` or signalling one to stop reports a clean unsupported error. And a
launcher on **another machine** is a different thing — reach that one as an
`mcp-servers:` entry pointing at the launcher's MCP adapter; the two compose. See
[the launcher design record](../../.capcom/knowledge/decisions/adr-0029.md).

## The system prompt

The system prompt is the standing instruction apogee sends ahead of your first
message, as the first system message of every request.

**With nothing configured, apogee sends its own default prompt** — base steering
built into the binary, so every upgrade brings you the current text instead of a
copy frozen on the day you installed. Nothing needs uncommenting to get it.

Four rungs, first hit wins:

1. a `system-prompt-models:` entry matching the model this session is bound to;
2. the top-level `system-prompt-text:` or `system-prompt-file:`;
3. apogee's **built-in default**, unless `use-default-prompt: false`;
4. no system prompt at all.

Whatever hits **replaces** everything below it, whole: your prompt is never merged
with apogee's, and half a prompt is never sent. So `use-default-prompt:` (default
`true`) matters in exactly one case — nothing configured — where `false` is how you
ask for the promptless run:

```yaml
# ~/.apogee/config.yaml
use-default-prompt: false
```

**Layering.** Beside that ladder sits one additive channel: `system-prompt-layers:`, an
ordered list of fragments appended to whatever the ladder picked. The rung that wins still
supplies the whole prompt — layers are not a fifth rung and replace nothing; they simply
follow it, in the order you wrote them, joined by a blank line. They are opt-in and
unconditional: nothing is appended unless you list it, and everything you list is sent,
whichever rung won. A `system-prompt-models:` entry replaces the selected prompt but never
the layers. Layers with no prompt configured are sent on their own, and do **not** bring
the built-in default along with them — the default stays what it is, the fallback for a
prompt you configured nothing for at all.

Each entry states exactly one of `text:` or `file:`; both in one entry, or neither, is a
startup error naming the offending index:

```yaml
# ~/.apogee/config.yaml
system-prompt-layers:
  - text: "This box has no network. Prefer rg over grep."
  - file: house-conventions.md
```

A `file:` resolves exactly as `system-prompt-file` does — a leading `~` expands, and a
relative path resolves against your apogee home rather than the workspace. Unlike a
`system-prompt-models:` entry you are not running, a layer's file is read on every run
that resolves the prompt, so a missing one is a startup error naming the index and the
path. Layers are templates in the same closed placeholder language as the prompt itself
(below). See
[the layering record](../../.capcom/knowledge/decisions/adr-0067.md).

An existing `~/.apogee/config.yaml` that carries a `system-prompt-text:` of its own
keeps it: that is rung 2, and it wins, so nothing changes under a setup you already
run. To start from apogee's text instead, open `system-prompt-text` in `/settings`
with nothing configured — the built-in prompt is already in the editor, yours to
change and save. There is deliberately no export command for it: a second copy on
disk would freeze again exactly what building it in unfroze.

Whenever a system message goes out at all — because you have a prompt, or workspace
context files (below), or both — apogee places its own short **orientation block**
right after your prompt, ahead of any workspace context files, naming the workspace,
this session's scratch directory (in every mode — Plan included, since the scratch
directory is the one place Plan may write) and any read-only library roots the model
may read from. Whenever the model has the `sub_agent` tool it carries a `Delegation
bounds:` bullet too, so the model knows the shape of a fan-out before its first call —
how many delegations run at once (the server's `parallel-agents:` width, or the
sub-agents server's once it has reported one), how many one reply may fan out before the
rest are refused (`delegate-fanout-rounds:` rounds of that width; the clause is absent
when the key is `0`), that a reply's whole group returns together, and the step cap each
delegate runs under (`delegate-max-steps:`; absent when `0`), with the note that a
`max_steps` above it is clamped:

    - Delegation bounds: up to 4 run at once; a reply may fan out at most 8 — calls past that are refused and must be delegated again; a reply's whole group returns together; each delegate is capped at 80 Turns (a max_steps above that is clamped).

The width in that line moves only where you move it — `/server`, `/sub-agents-server` —
and when a server first reports its slot count, never when one merely goes down and
comes back. In **Plan** it carries one bullet more, `Mode: plan — …`, naming what
the mode withholds — `terminal`, `run_tests`, `python_exec`, `web_fetch`, `web_search`,
`http_request` and MCP tools — and asking the model to report what it would run instead;
the other three rungs, which withhold nothing the prompt promises, carry no such line. The bullet
names families, not every tool: the menu leaves off the rest of the subprocess tools with them
(`diagnostics`, `console_open`, `console_send`, `git_branch`, `git_commit`), and only the hardened
git reads cross into Plan.
The bullet is worded from the live Plan tool menu (its "writers into the session scratch
dir" clause rides exactly when a scratch directory is set), so the announcement and the
menu never disagree. The embedded default prompt says "run the project's own tests,
build or linter *where the mode allows it*" — it is built into the binary, so every
default-prompt install has that wording; a `system-prompt-text:`
of your own is yours to qualify. Ahead of them is deliberate: nothing a repository ships
can then precede the host's own facts. That block is not part of `system-prompt-text`, cannot be edited out
of it, and is not sent in the one posture where no system message goes out at all —
`use-default-prompt: false` together with no context files.

A sub-agent additionally carries a short **delegate report block**, right after the
orientation block and still ahead of any workspace context files. It tells the child
that the agent which delegated the work sees nothing of the child's own conversation
and receives only its final reply, and asks it to report what it found, changed and
left unfinished by citing `path:line` rather than pasting file contents. This
delegate block goes to delegated agents only — your own session never carries it —
and, like the orientation block, it is not part of `system-prompt-text`, cannot be
edited out of it, and follows the same rule of riding along only when a system message
goes out at all.

Once the model has written itself a **task list** ([below](#the-task-list)), that list is
re-rendered as a third block of apogee's own — after the orientation and delegate blocks,
still ahead of any workspace context files — so the checklist is in front of the model on
every request, however long the run gets. A model that never calls the tool sends nothing
extra, and here too the block is engine-written, not part of your prompt. With
[`stable-system-message`](#the-ship-off-keys) on, as it is by default on a local server, the
list is not a block of the system message: the model reads it in its last `task_list` result, and apogee sends it at the end of
each request once that result is gone.

```yaml
# ~/.apogee/config.yaml
# Your own prompt, replacing apogee's built-in one whole:
system-prompt-text: |
  You are apogee, a coding agent working in the workspace at {{workspace}}.
  Today's date is {{datetime}}. You are operating in {{mode}} mode.

# ...or keep it in a file of its own instead (never both at once):
# system-prompt-file: ~/prompts/apogee.md

# ...and optionally override it for one model:
# system-prompt-models:
#   qwen2.5-coder:
#     system-prompt-text: "Be terse. Use tools; do not narrate."
```

Four placeholders are substituted fresh on every request: `{{workspace}}` (the
workspace path), `{{datetime}}` (today's **date** — not a timestamp, which would
change the prompt every turn and throw away your server's prefix cache),
`{{mode}}` (the autonomy mode, so a Shift+Tab shows up from the next request on),
and `{{scratch}}` (this session's scratch directory). The spelling is strict and
the set is closed — anything else in double braces, `{{ workspace }}` included,
is a startup error listing the four.

A `system-prompt-models:` entry keyed by the model name apogee resolves at startup
**replaces** the global prompt for that model, whole; an entry naming a model you
are not running is simply inert — never selected, its file never read — so one
config can carry a prompt per model across every machine it travels to. Sub-agents
inherit your prompt; apogee's own internal calls (the conversation summariser,
`apogee probe`'s battery) keep their dedicated prompts and never see it; and the
prompt never enters your conversation history or a saved session.

Beside your prompt, apogee folds in the **project's own** standing text: it looks
for `AGENTS.md` in the workspace root at the start of every session and adds it to
that same first system message, between a header and a footer naming the file — so a
repo that already keeps one for other agents is picked up with nothing to configure.
The file-only `context-files:` block is where you change that: `names:` is the list of
names to look for (all of the ones that exist are included, in your order) and
`enable:` (default `true`) turns the whole thing off when set to `false`. A name that is not there is skipped
silently — one config travels across repos that carry different files, or none —
and a file that is present but unreadable is reported in the transcript rather than
stopping apogee. The content goes out **verbatim**: the placeholders above do not
apply to it, so a repo's own `{{braces}}` can never fail your startup. The one line
apogee touches is one that spells its own headers: a content line beginning with a
`## Workspace context:` / `## End of workspace context:` header or with the
orientation block's first line is sent behind a `[workspace text] ` prefix, so a file
cannot pass its own prose off as apogee's. The files are read when a session starts
and re-read on `/clear`, `/new`, or a resume, never
mid-conversation, so editing `AGENTS.md` while apogee runs takes effect on your
next `/new`; apogee names each file it loaded, with its size, and warns you (never
truncates) when the standing content outgrows its share of the context window. The one
size apogee refuses is a file over 10 MiB — the same ceiling as an `@file` reference — which
is not read at all and is reported as unreadable (`file too large`) instead of being
loaded in part.

## Showing a finished document

When the model finishes a deliverable — a report, a review, an HTML summary — it calls
`present_document` and hands apogee nothing but the path. **Apogee decides how to show
it; the model never reasons about your platform.** Whatever it decides, the document's
workspace-relative path is always printed in the transcript, which most terminals (Zed,
VS Code, iTerm2, WezTerm, kitty) make cmd/ctrl+clickable. Above that baseline: on your
own desktop the file is opened in its associated application — documents, images and
text only, because anything the OS would *run* rather than show (a `.bat`, a `.command`,
a `.desktop`) is left as a path for you to open deliberately. A **web page counts as
something it would run**: `.html`, `.htm`, `.xhtml` and `.svg` are left as a path too,
because a browser executes what a page carries — including a page that merely arrived in
a repo you cloned — and a `file://` launch can carry no policy to stop it. **A document
that can carry code counts too**: the OpenDocument formats (`.odt`, `.ods`, `.odp`) hold
Basic macros with no macro-free variant to tell them apart, and an `.epub` is a zip of
web pages its reader may run, so those are left as a path as well; `.docx`, `.xlsx`,
`.pptx`, `.pdf` and `.rtf` still open, because there the extension itself states the file
carries no macro. Over SSH — a
devbox, a VM, a container — browser-renderable documents (`.html`, `.htm`, `.svg`,
`.pdf`) are served from a small built-in server and the URL is printed beside the path,
so one cmd+click (or a copy) opens the document in the browser on *your* machine; that rung keeps the
web formats precisely because a served response *can* carry a policy, and every document
it serves is answered with `nosniff` and, except a `.pdf`, under `default-src 'none'` and
a bare `sandbox`; a PDF, which cannot carry the meta refresh a sandbox stops, gets only
`frame-ancestors 'none'; form-action 'none'; base-uri 'none'`, because browsers' built-in PDF
viewers have rendered blank under a sandbox. Apogee never auto-opens
on the remote box: there is no display there to open into. If a rung fails, the
transcript says so and falls back to the path.

The dim line under the path and URL names the gesture your terminal has. In a terminal
that makes them clickable — Zed, VS Code, iTerm2, WezTerm, kitty — it reads
`cmd+click to open`. In macOS **Terminal.app** it reads `drag to select and copy`:
cmd+click on a printed path or URL does nothing there while apogee runs, so select it with
a drag and paste it where you need it — if the drag does not select, turn off
**View → Allow Mouse Reporting** (⌘R) while you copy.
Where apogee cannot name the terminal it reads `cmd+click to open · drag to copy`, and
that includes inside **tmux** (which reports itself as `TERM_PROGRAM=tmux`) and over a
**plain SSH** session (which does not forward `TERM_PROGRAM`), whatever terminal sits
outside them. The terminal is read once, when apogee starts; a document apogee has
opened for you just says `opened on your machine`.

The built-in server hands out one random-token URL per presented document — no directory
listing, no other file reachable — re-reads the file per request, starts only when a
document is actually served, and stops when apogee exits. It **listens on every network
interface** of the remote box, not just loopback, because the browser that opens the link
runs on another machine: anyone who can reach that port and holds a document's link can
read that document, so treat a printed URL like the document itself. On a network you do
not trust, fix `port:` and let the box's firewall decide who reaches it. Five
**file-only** keys tune all of this:

```yaml
# ~/.apogee/config.yaml
present:
  auto-open: true        # open documents on a LOCAL desktop run; false = only print the path
  command: "zed {path}"  # open with THIS application instead of the OS default
  command-on-model-documents: false  # let `command` run on a document the MODEL named
  port: 0                # the built-in server's port; 0 (default) picks a free one per session
  host: ""               # address the printed URL advertises; empty = detected
```

`command-on-model-documents` is off unless you set it, and it is the only one of the five
the `/settings` pane will not write — ⏎ on its row opens this file instead. It exists
because `present.command` is a command line and `{path}` is a path the **model** chose: a
`command: "zed {path}"` shows you a document, but a `command: "sh {path}"` would run one
the model had just written. With the key off, a `present_document` call on a machine that
has a `command` configured degrades to the transcript rung — the path is shown, the command
is not run, and the model is told to tell you which key would change that. Nothing changes
when no `command` is set: the built-in OS opener of rung 1 is not affected by this key.

On Windows, a `command` whose program is `cmd.exe` or a `.bat`/`.cmd` script — the shape
many CLI wrappers install as — hands the document path to cmd.exe, which reads characters
such as `&`, `|`, `%` and `^` as shell syntax. Such a `command` refuses a document whose
name holds one of those characters: the transcript says why and shows the path instead. An
`.exe` receives any name unchanged.

`host` is a fallback, not an override: over SSH the address you connected to this box on
is used, because it is known-routable. If a printed URL is unreachable on **macOS
Sequoia or later**, the first browser connection to a local-network address needs Local
Network permission — Chrome fails with a generic "this site can't be reached" until you
allow it in System Settings → Privacy & Security → Local Network, while Safari tends to
work straight away. The path line works regardless.

## Auto mode's blast radius

Auto is the one unsupervised mode, so it is fenced: filesystem writes are confined to
the workspace at the OS level, the network is open, and MCP still asks. All three
platforms have a backend — landlock on Linux, `sandbox-exec` on macOS, a restricted
low-integrity token on Windows. A Linux host whose kernel has no landlock (Raspberry Pi
OS, most containers, where it reports `ENOSYS` regardless of kernel version) uses
`bwrap` when it is installed in `/usr/bin`, `/bin`, `/usr/local/bin` or
`/run/current-system/sw/bin` instead (never from `PATH`: a `bwrap` found only there
is not used, and the host gates as if it had none): the command runs in its own user + mount
namespaces with `/` read-only and only the workspace and scratch directory bound
writable — the same fence, kept by a different mechanism, and landlock still wins
wherever it exists. Where the OS cannot fence a command at all — a Windows build older
than 10 1809 (17763), or a Linux host with neither landlock nor `bwrap` — Auto keeps the
promise the honest way and asks before each shell call instead of running it unbounded
("confine if you can, gate if you can't"). That is not a fault, so Apogee says so at
startup rather than letting Auto look broken, and `apogee probe host` says *why* the
backend cannot fence in a ` · why: …` cell on its `backend:` line (for example
`why: landlock unavailable (landlock_create_ruleset: function not implemented); bwrap
not found in /usr/bin, /bin, /usr/local/bin or /run/current-system/sw/bin`).

**The hardened git reads run free in every mode, and no fence applies to them.**
`git_status`, `git_log`, `git_diff_range` and `git_show` build every argument themselves, run with
hooks and fsmonitor off, refuse a repository whose own config names a program git would
run (a repo-local merge driver aside: that one is neutralised on every call, and only a content
merge is refused — see [Git actions](commands.md#git-actions--git-and-the-footers-git-segment) for
the footer's `git refused` marker and the global-config workaround), and write nothing to your tree, index or repository — so they are read-only by
construction and behave like `read_file` on every rung: offered and run in Plan, no
prompt in Ask-Before or Allow-Edits, and no box in Auto. `git_show` is the read-at-a-revision
among them — a file as it was at a commit, branch or tag, rendered the way `read_file` renders
it (the same header, line-range and `locate` arguments, and the same 400-line default cap); `git_log`
takes an optional `path` to list only the commits that touched it, and `git_branch`'s list marks
every remote-tracking branch ` (remote)`. What the prompts and the fence
above are for is the rest — `terminal`, `python_exec`, `run_tests`, `diagnostics`, `console_open`
and `console_send` (a Console's read and close are read-only and ask nobody), and the writing git
tools `git_branch` and `git_commit`.

**The session scratch directory is writable on every rung, Plan included.** Each session
gets its own `~/.apogee/scratch/<session-id>/` — created private to you, named to the
model by the orientation block and `{{scratch}}`, swept after fourteen days — and it is
part of the fence in Auto. Since 2026-09-14 it is also the one place apogee's own file
tools write in **Plan** (any other target is refused with a reason naming the directory)
and the one write **Ask-Before** does not ask about; Allow-Edits and Auto ran them there
already. What stays exactly as before: every other write is refused in Plan and gated in
Ask-Before, and a *command* that writes into the scratch directory — `terminal`,
`python_exec` — is still command execution, refused in Plan and gated in Ask-Before, so the
loosen adds nothing a shell could run. The one command Plan runs is not the model's: a
recipe's script stage (the shipped `audit`'s split, say) runs inside the confinement box with
its own workflow folder as the only place it may write — the workspace included, every other
write fails inside the sandbox. On a host with no confinement backend Plan refuses the stage
instead, saying it runs a recipe script only inside a sandbox; the other modes run script
stages exactly as they run `terminal`. It is readable back through every read tool —
`read_file`, `grep` (as its `path` or one of its `paths`), `list_dir`, `find_files`, `copy_file`'s
source and `present_document` all accept the announced path, a symlinked `~/.apogee` included — so a report the model drafts
there is one it can read and show you (a document outside the workspace is opened locally; on
a remote session the transcript shows its path only, because the doc server serves the
workspace alone). Nothing under `~/.apogee` reads or loads what lands
there, and a program planted in it is refused by the same exec fence that refuses one
planted in the workspace. It is also the one path under `~/.apogee` a terminal command may
name without tripping the [dangerous-action guard](#the-dangerous-action-guard)'s forced look.

**A confined command's temp and cache files land in the scratch directory too.** `/tmp` and
`~/.cache` are outside the fence, so on every confined run — `terminal`, `python_exec`,
`run_tests`, `diagnostics` and `console_open`, the one Console call that starts a process —
apogee sets `TMPDIR`, `TMP`, `TEMP` and
`GOTMPDIR` to `<scratch>/tmp`, `GOCACHE` to `<scratch>/go-build` and `XDG_CACHE_HOME` to
`<scratch>/cache`, creating the directories first; `gh`, `pip` and everything else that
follows `XDG_CACHE_HOME` lands there with them. The caches are cold per session and are
swept with the scratch directory. Nothing is set on an unconfined run: the command sees your
environment exactly as your shell has it. The orientation block tells the model as much on
its `Scratch dir:` line.

**A confined command's git skips Git Credential Manager.** Git Credential Manager has to write
outside the workspace — its own temp files and its login cache — so inside the fence it cannot
finish, and a confined `git push`, `pull` or `fetch` that needed a login used to wait on it until
the call timed out. When your git config names Git Credential Manager as a credential helper,
every confined run (the same tools as above) gets a git config override in its environment only —
`GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_n` and `GIT_CONFIG_VALUE_n`, plus `GIT_TERMINAL_PROMPT=0` —
that drops the Git Credential Manager entries and keeps every other helper you configured.

**A confined command's git asks no askpass program either.** An askpass program — an IDE's askpass
script, a desktop passphrase dialog — runs inside the fence like any other child, so it is denied
its own files or waits on a window you never see, and the call waits with it. So every confined run
(the same tools as above), whether or not Git Credential Manager is configured, gets
`GIT_ASKPASS` and `SSH_ASKPASS` set to the empty string in its environment only. An empty
`GIT_ASKPASS` ends git's search for an askpass program, so it skips `core.askPass` too, and a
confined command has no terminal for git to prompt on. `GIT_TERMINAL_PROMPT=0` still comes only with
the Git Credential Manager override above. This costs two things inside the fence: a confined
`ssh`, `scp`, `rsync` or git over ssh no longer asks a desktop askpass for a key passphrase (an
unlocked ssh-agent still answers), and a `GIT_ASKPASS` you set to hand git a token no longer answers
a confined push.

**A confined git that needs a login fails within seconds, and says why.** The result tells the
model why, above the exit code. In a `terminal` result the line reads `[git could not log in to the
remote: workspace confinement blocks git's login helpers, so a push, pull or fetch that needs a
login cannot succeed in a confined call; to run it outside confinement,
call terminal again with unconfined: true and a justification — the user is asked to approve]`,
which points the model at [escalation](#one-call-may-leave-the-fence--escalation) below;
`python_exec`, which cannot escalate, ends the same line `; ask the user to run it outside confinement]` instead. The line appears only
when a confined call failed with git's own login-failure text, or when the call skipped Git
Credential Manager and ran a `push`, `pull`, `fetch`, `clone` or `ls-remote` whose output names no
other error — never for a rejected push, another git error, or a call that timed out without that
login text. Your git config files are never touched, and an unconfined run is unchanged.

**Every Linux fence names the accesses it cannot cover**, and truncation is one of them: on a
kernel older than **6.2** (landlock ABI 1–2 —
Ubuntu 22.04, Debian 12, RHEL 9) the kernel has no way to restrict *truncation*, so a confined
command still cannot create or write a file outside the workspace but can empty one that is
already there. Auto is still fenced and still eligible; Apogee names the gap rather than
implying a fence it does not have — `apogee probe` and `/confine` name `truncate(2)` in the
`unfenced:` field of the backend line, and Auto says it once at startup. A kernel 6.2 or
newer closes that one; until then, treat Auto's fence as create-and-write only.

**The fence does not cover a service that runs code for whoever asks**
([ADR 0112](../../.capcom/knowledge/decisions/adr-0112.md)). A confined command can still
connect to a unix socket it can see, and a same-user service listening on one — the user
systemd bus (`systemd-run --user`), `dockerd`, a tmux server — then runs commands for it,
outside the box, with your rights. So reaching such a socket is a write by another route, and
apogee closes it where the backend can and discloses the rest as **write-class**:
`connect(2) AF_UNIX` (and, on macOS, `mach-lookup`) sits in the `unfenced:` field and Auto names
it at startup with its consequence, on every Linux and macOS host.

That startup disclosure — the `apogee: auto mode fences terminal commands, but … cannot fence:`
lines, truncation among them — still prints on stderr before the screen opens, and `apogee
headless` and `apogee daemon` print it as before. In the TUI it is a routine start-up record: it
sits inside the collapsed `✦ Session log (N notes)` block below the start-up card rather than on a
line of its own, one note per access the fence leaves open — `landlock cannot fence truncate(2) —
a confined command can still empty an existing file outside the workspace (kernel < 6.2)` — so
opening that block shows each one with its consequence (see
[the session log](commands.md#the-start-up-session-log)). A notice that needs you — Auto running
unconfined, or Auto degraded on a host that cannot fence writes — is never folded into it and keeps
its own line.

- **bwrap**, and **landlock from ABI 9**, close one fixed set: your user runtime directory
  (`/run/user/<uid>`, and `$XDG_RUNTIME_DIR` where it names another) — the session bus, the
  `systemd --user` socket and rootless docker and podman sockets live there — and the system
  docker and podman sockets (`/run/docker.sock`, `/run/podman/podman.sock`). Inside the runtime
  directory only the ssh-agent and gpg-agent sockets stay reachable, so `git push` over ssh and
  commit signing keep working. Both Linux rungs close the same set; they still disclose
  `connect(2) AF_UNIX`, because every other pathname socket stays reachable (tmux's under `/tmp`,
  postgres's, the system bus), and so does every abstract socket, X11's included — scoping
  those would break `xclip`, `xdg-open` and headed browser tests.
- **landlock below ABI 9** has no right for a unix-socket connect, so it closes nothing of this
  and every pathname and abstract socket stays reachable. A host there stays on landlock rather
  than moving to bwrap for the closed set; the disclosure covers the gap.
- **seatbelt** (macOS) closes nothing of this either: it discloses `connect(2) AF_UNIX` and
  `mach-lookup`, so `launchctl submit` and `osascript` stay reachable.
- **The Windows token** backend closes nothing of this itself, like seatbelt. Its low-integrity
  restricted token cannot reach the mainstream same-user spawners — the Task Scheduler (through its
  own COM interface) and WMI `Win32_Process.Create` both refuse a Low-integrity caller, and the
  named pipes it can open (lsass, srvsvc, the workstation service, search, crashpad) are not
  process-spawners — so the OS default integrity policy holds the fence. Where a same-user service
  does expose a Low-reachable spawning endpoint, it runs code outside the box: **Docker Desktop's
  and WSL's named pipes** (`\\.\pipe\docker_engine` and kin) are the Windows analogue of the docker
  socket closed on Linux, reachable where installed and disclosed as write-class, not closed.

Where the runtime directory and container sockets are closed, **`docker` and `podman` commands
fail inside Auto's box**, and so does everything else that talks to a helper under the runtime
directory: `gh` with a keyring-stored token, `git push` through `git-credential-libsecret` or
VS Code's git askpass (`$VSCODE_GIT_IPC_HANDLE`, which a confined git no longer asks at all — see
the askpass rule above), and native Wayland clients. Run those in another mode, through an
[escalation](#one-call-may-leave-the-fence--escalation) of the one call, or with `/confine off` on
a disposable machine. One more route stays open by
design: the network is open in Auto (ADR 0012), so a same-user service listening on
**localhost TCP** is reachable from the box on every backend. That one is not a token in the
`unfenced:` field; it is named here, in SECURITY.md and in ADR 0112.

Network **deny** carries a gap of its own, which the same `unfenced:` field lists. Where landlock
can claim network deny at all but is below ABI 10 (ABI 4 to 9), it still lets UDP datagrams out,
so it discloses `connect(2) UDP`; the namespace (bwrap) backend's network namespace cuts datagrams
with the rest of IP. Like truncation, the gap closes on a newer kernel: from landlock ABI 10 a deny
box refuses UDP sends and UDP binds too, and the token is no longer listed. It is **not**
write-class: it stays off Auto's startup notice and lives on the backend line, where the full list
is comma-separated.

**On Windows the fence is a token, and the box is a mark on your disk.** No Windows
facility takes "these paths are writable" as an argument, so the command runs under a
restricted, *low-integrity* token — the kernel then denies it any write to an object
that is not explicitly marked low, and the denial is inherited by every process it
spawns. The workspace is what carries that mark for the session, and it is reverted on
exit; an interrupted run leaves a journal behind, which `apogee probe` reports. Two
things worth knowing before you use it: network egress is **not** claimed on Windows
(the network is open there exactly as elsewhere, and a box that asks for network *deny*
is refused rather than silently ignored), and the marking pass costs roughly a
millisecond per file or directory — with a large `.git` or `node_modules` in the
workspace it is a visible pause (measured: ~5 s to mark a 5,000-object tree, ~2 s to
revert it). A session that starts in Auto with confinement on pays it at startup, behind a
progress notice printed before the screen opens (`apogee: labelling the workspace … Low …`, also
kept in the TUI's start-up session log), so its first confined command finds the
walk already done; a session that moves onto Auto later, or a writable root added
mid-session, pays it at the first confined command instead — and either way every later
command in that session pays nothing. And one limit: what the Windows fence covers is
workspace-scoped writes. A low-integrity process cannot write to an unmarked directory
at all. The scratch-directory redirect above works under the low-integrity token: its `tmp`,
`go-build` and `cache` folders are created before the label pass, so they are marked low too,
and a confined `go build`, `go test` or anything writing to `%TEMP%` uses the session's scratch
folders. A cache the redirect does not cover — pip's or npm's folders under `%LOCALAPPDATA%` or
`%APPDATA%` — is still outside the fence, and a write there fails, so a confined `pip install` or
`npm ci` that reaches its cache still fails. Those caches are a recorded follow-on in the issue
register (capcom, `apogee-m3p`).

If the machine is disposable and you would rather have Auto unfenced there, `/confine`
is the route. `/confine` (or `/confine status`) reports the backend, what it can
actually enforce here, this host's id, and the effective setting. `/confine off` runs
Auto unconfined **for this session** and writes nothing — a Schedule that fires from
inside that session still runs with the fence the session started with, and `--save` is
the route for later sessions' Firings. `/confine off --save` also records this machine
in `~/.apogee/config.yaml`, comments and formatting intact:

```yaml
# ~/.apogee/config.yaml
unconfined-hosts:
  - id: "devbox-a1b2c3"                # this machine's id — /confine reports it
    acknowledged: "2026-07-21"
    note: "disposable container, landlock unavailable"
```

The acknowledgement is **host-scoped on purpose**: "this machine is disposable" is a
claim about one machine, so it must not travel with your config file onto a laptop. The
id is a safety interlock, not authentication — it fails closed, so an unrecognised
machine is simply confined again. Delete the entry to re-confine a host; `/confine on`
does the same for the running session.

`confine-to-workspace: false` remains the global blanket loosen and still means *every*
host. Both keys are **global-config-file-only** — no flag, no environment variable, and
no project config — because editing that file is the deliberate acknowledgement, and a
repo you cloned must never be able to make that claim for you.

`/settings` states the same blast radius where the mode actually moves up to Auto: the mode
row's `auto` value carries that sentence beside it in the value list — before the ⏎ that
takes the rung — and repeats it as the row's note once the switch lands.

The footer says it while Auto runs. On the auto rung the mode marker at the footer's right
edge carries a second word for the blast radius: **`confined`** — commands run fenced to the
workspace by a backend that can enforce it — **`gated`**, where the backend cannot fence, so
each terminal command asks for approval instead, and **`unconfined`**, painted in the error
colour, where Auto runs every command with your full privileges. The word is the live setting,
so a `/confine off` or `/confine on` shows up in the footer the moment it takes; the three
lower rungs carry no word at all, because the flag is read by auto mode only. `/confine` is
where it changes, and `/confine status` is the long form of the same fact.

**Where a command may start follows the fence.** `terminal`, `console_open` and `python_exec` take
an optional `workdir`, the directory the command starts in ([ADR 0114](../../.capcom/knowledge/decisions/adr-0114.md)).
When the call runs unfenced — after `/confine off`, with `confine-to-workspace: false` or an
`unconfined-hosts:` entry for this machine, as an approved call in `ask-before` or `allow-edits`
or in an Auto that cannot fence, or as an approved [escalation](#one-call-may-leave-the-fence--escalation) —
`workdir` may name any directory, a sibling repository beside the workspace included, just as a
`cd` in the command could. When the call runs fenced, `workdir` must lie inside the workspace: a
fenced call with a `workdir` outside it is refused before any approval prompt, so you are never
asked to approve a call that could not run, and the refusal tells the model a route that works —
for `terminal`, where escalation is offered, calling again with `unconfined: true` and a
justification. A call an [Allow rule](#commands-that-run-without-asking--allow) would answer is
not one you approved: with a `workdir` outside the workspace, it asks.

### One call may leave the fence — escalation

Some commands need what the fence withholds: a `git push` or `fetch` with your login, a CLI that
logs in, a tool that writes its cache outside the workspace. In Auto the model may ask to run **one
`terminal` call** outside the fence, and you decide
([ADR 0113](../../.capcom/knowledge/decisions/adr-0113.md)). It sends the call with two extra
arguments, `unconfined: true` and a `justification` — one sentence on why the call must run
outside:

```json
{"command": "git push origin main", "unconfined": true, "justification": "the push needs the user's git login"}
```

The model sees these two arguments in the `terminal` schema only where they work: the mode is
`auto`, `confine-to-workspace` is on (no `/confine off`, no `unconfined-hosts:` entry for this
machine), and the backend can fence the filesystem. That holds for every model, in Bypass too.
The `unconfined` description also tells the model the network is open inside the fence, so a
download or web request (`curl`, `wget`) runs without asking to leave it. Everywhere else the schema is unchanged and the flag changes nothing: `plan` still refuses,
`ask-before` and `allow-edits` already ask and run an approved call unfenced, an unconfined Auto
already runs every call unfenced, and an Auto that cannot fence already asks. The confinement
labels a `terminal` result carries — the git login line above and the confinement-denial lines — end by
telling the model it can call `terminal` again this way, and that you are asked to approve.

**The call meets an ordinary approval prompt.** The pane's `Reason:` line is apogee's own words —
`the model asks to run this command outside workspace confinement` — and the arguments block below
it shows the command, the flag and the model's `justification`, which is the model's text, not
apogee's: read the command, not only the reason. The pane offers what any ordinary prompt offers:
**Allow**, **Always allow this session** (remembered for the same command, `workdir` and timeout;
the justification is not part of the key, see
[how far an approval reaches](commands.md#approving-a-call--how-far-an-approval-reaches)), the
**Always in this project…** rule row where a rule could match the line, and **Deny**. A yes runs
that one call with **no box at all** — the same run an approved `ask-before` call gets — and the
next call is fenced again. A no answers the model with a denial, and the command does not run.

**An Allow rule answers it too.** A [rule](#commands-that-run-without-asking--allow) of yours, an
adopted project rule, or apogee's built-in `git fetch` rule that covers the command line answers
the prompt the way it answers any ordinary prompt, and the call runs unfenced. This is the one
prompt an `apogee headless` run or an `apogee daemon` firing in a fenced `auto` can meet: there a
covering rule runs the call, and with no covering rule the call is refused and does not run.

**A plain `git fetch` is answered by default.** A fetch needs your git login, so a model in a fenced
`auto` escalates it — and the built-in rule, live while
[`builtin-allow-rules`](#commands-that-run-without-asking--allow) is on, answers it in every Driver,
without a prompt: the transcript reads ``approval allowed by built-in rule `git fetch`: terminal``.
It covers one simple command, `git fetch`, with only a few flags and a remote the repository
configures, and it steps aside — the call asks, or in an unattended run is refused — for anything
more: a URL or a path as the remote, another flag, a second command, a fetch in another
repository, or a repository whose own git config sets a key that could run a program or redirect
the transfer. The line it answers runs with git's hooks and program keys switched off. `git pull`
and `git push` always ask. The trust check below still runs first.

**Every check above the prompt still holds.** A [dangerous-action guard](#the-dangerous-action-guard)
refusal still refuses. Its forced look, or a Reaction's `ask`, makes the prompt a forced one: you must
look, and no rule or session yes answers it; a yes still runs the call unfenced. A Reaction's `deny`
still denies. apogee never escalates on its own: it never retries a call outside the fence after a
denial, and only your answer, a rule you wrote or adopted, or the built-in `git fetch` rule you
leave on lets a call out.

**An escalated git command meets a trust check first.** An unfenced git uses your login, and
a setting committed in a repository's own git config could send that login to another host — with no
one watching, when a rule answers. So before an escalated line that runs git at all reaches its
prompt — any git command, not only `git push`, `fetch`, `pull`, `clone`, `ls-remote`,
`remote update` or `submodule update`, since a repository's own alias (`alias.x = push`) can turn
`git x` into a push — apogee reads the
own config of the repository that git will use — the one at the call's `workdir` (which may lie
outside the workspace, a sibling repository say, since the call runs unfenced), or the one a
`GIT_DIR`, `GIT_WORK_TREE` or `GIT_COMMON_DIR` in the environment the run inherits names — and
**refuses the call** — no prompt, no run — in three cases, each with a note to the model saying why:

- **The repository sets a transport-trust key.** A `local` or `worktree` entry (includes followed)
  sets `http.proxy`, `http.sslVerify` to false, `http.sslCAInfo`, `http.sslCAPath`, `http.sslCert`,
  `http.sslKey`, `http.extraHeader`, `http.curloptResolve` or `http.cookieFile` (each also in its
  `http.<url>.` form), or a `url.<base>.insteadOf` or `url.<base>.pushInsteadOf` rewrite. The note
  names each key and its scope and says to move it to your global git config
  (`git config --global`) or to run the command yourself. Your global and system settings are
  never refused.
- **The line moves before git runs.** The check reads only the repository at the call's `workdir`
  (or the one the run's inherited `GIT_DIR`, `GIT_WORK_TREE` or `GIT_COMMON_DIR` names), so a line that runs git somewhere else — after a `cd`, `pushd` or `popd`, through git's own
  `-C`, `--git-dir`, `--work-tree` or `--bare`, a wrapper's directory option (`env -C`,
  `sudo -D`), or a `GIT_DIR=`, `GIT_WORK_TREE=` or `GIT_COMMON_DIR=` assignment — is refused with a note to call
  `terminal` again with `workdir` set to that directory and no move inside the command.
- **The config cannot be read.** A read that fails, or that takes longer than a minute, refuses
  too, with the reason (it fails closed).

The check reads the model's command line only: a script that runs git inside is what you approve
when you approve the line. On Windows, where the line goes to cmd, it is also read the way cmd
reads it: carets and double quotes are dropped (`g^it push` is git), `git.exe` counts under any
path, and `cd`, `chdir` (also glued, as in `cd..`), a bare drive word such as `D:` and
`start /D` count as moves. So does a command cmd would run before git that a variable hides:
a word holding `%…%` or `!…!` where cmd expects a command name (`%X% sub & git push`,
`c%PATH:~0,0%d sub & git push`), or anywhere in an `if` command (`if 1==1 %X% sub & git push`),
when git runs after it. An expanded word elsewhere (`echo %CD% & git push`,
`git push origin %BRANCH%`) is no move, and neither is git by an expanded path
(`"%ProgramFiles%\Git\cmd\git.exe" push`).

### The dangerous-action guard

Underneath the four modes sits a check that is not a mode at all. The **dangerous-action
guard** inspects every tool call before the mode's own disposition is applied — in Plan,
Ask-Before, Allow-Edits and Auto alike — and it is tighten-only: it can make a call
stricter than the mode would have made it, never looser. It has two tiers.

**Tier 1 refuses the call outright**, in every mode, with no per-call override and no
prompt to say yes on: an `rm -rf` aimed at an absolute path — any absolute path, the
workspace's own directory included, in any operand position (`rm -rf build /etc` refuses too);
a relative target such as `./build` is allowed, and a path after the command ends — past a `;`,
`&&`, a pipe, a redirect, a `#` comment or a line break — is not one of its operands — a
fork bomb, a write to `~/.ssh`, to a credential or persistence file, or to a repository's
git control plane (`.git/hooks`, `.git/config` or `.git/modules`), and a raw `dd` write to a
block device (`dd … of=/dev/sd…`, `nvme`, `hd`, `mmcblk` or `disk`). The rules for files in your
home directory know its common spellings: `~`, `~user`, `$HOME`, `${HOME}`, `"$HOME"`,
`/home/<user>`, `/Users/<user>` (and `C:\Users\<user>`), `%USERPROFILE%` and `$env:USERPROFILE`.
The model gets back an error
naming why, and — where the matched rule knows a
sanctioned route — where to go instead: the `rm -rf` refusal, for one, says to re-issue the
path relative to the workspace or delete through the native tools. The git control-plane
rule reads a terminal command for what it *writes*: `cat .git/config` or `ls -la .git/hooks`
passes as the read it is, while `echo x > .git/config`, `rm -rf .git/hooks` or a program the
guard does not know naming that path still refuses. A `git config` line that sets or removes, in
the repository's own config, a key that makes git run a program counts as such a write too —
`core.sshCommand`, `core.hooksPath`, a merge driver or credential helper, `remote.<name>.uploadPack`
or `receivePack`, a `protocol.allow` or `protocol.ext.allow` other than `never`, an `ext::`
`url.<base>.insteadOf`, a `submodule.<name>.update` starting with `!`, a porcelain tool's
program (`mergetool.<tool>.path`, `sendemail.toCmd`, `trailer.<key>.cmd`), a
`sendemail.smtpServer` that is an absolute path, and the like; reads, `--global` writes and
benign values (`submodule.<name>.update rebase`, `sendemail.smtpServer smtp.example.com`) pass.

The guard judges what a call *does*, not the text it carries: the body `write_file` writes,
the pattern `grep` searches for, the message `git_commit` records and the body `http_request`
sends are left out, so writing or searching a document that merely quotes `~/.ssh` is not a
dangerous action. That exemption belongs to each built-in tool, which declares which of its
own arguments are such text — it is never granted by an argument's name. A tool from an MCP
server declares none, so every argument it is handed is checked in full: an MCP tool whose
`body` argument reads `rm -rf ~/.ssh` is refused like any other.

**Tier 2 forces the approval prompt**, even on the auto rung where nothing else would ask.
These are the idioms that are usually legitimate and occasionally catastrophic: `curl … |
sh`, `sudo`, and a terminal command naming apogee's own `~/.apogee` control plane — where a
mere read trips the rule as readily as a write, because the terminal declares no read sources for
the guard to spare (the hint it carries names `list_dir`, `read_file`, `grep`, `find_files` and
`copy_file` as the route that does not ask). The rule knows `~/.apogee` by every name it goes
by: when `~/.apogee` or your home folder is a symbolic link (a dotfiles folder, say), a command
that names the link's target asks just as `~/.apogee` does. The one path under `~/.apogee` that
never trips it is the session's own scratch directory, `~/.apogee/scratch/<session-id>/`: its
spellings, the link target's included, are masked out of the command before any rule runs,
because the fence already declares that directory writable and a look there would answer
nothing — another session's scratch directory, and every other path under `~/.apogee`, keep the
look.
The one member that reads content rather than a command is `commit-secrets`: before a
`git_commit` resolves, apogee stages the call's files into a shadow copy of the index and
scans the staged diff's added lines for private-key blocks, AWS, GitHub and Slack tokens
and JWTs, and the staged names for key and env files (`*.pem`, `*.key`, `*.p12`, `*.pfx`,
`id_rsa*`, `id_ed25519*`, `id_ecdsa*`, `.env`, `.env.*` — the `.env.example`/`sample`/`template`
templates and any `.pub` public key excepted); a hit forces the look in every mode, the
`Fix:` row names the file and what was found, and approving is the only way through — there
is no allow-list ([ADR 0080](../../.capcom/knowledge/decisions/adr-0080.md)).
A scan that *cannot finish* forces the same look: if git stops answering within the check's own
budget, or fails part-way through a repository it had already resolved, the `Fix:` row says the
staged content is unchecked instead of naming a finding — a check that did not run never passes
for a clean one. A workspace that is no git repository at all has nothing to scan and is not
asked about.
A forced prompt is a speed-bump, not a block — you can say yes to it. But it carries no
cache key, so **it offers no "Always allow this session" row** — the pane closes on
`a forced look is asked every time` in its place: the yes authorises that one call, and
the next call that trips the same rule asks again.

Read the guard for what it is. In ADR 0012's own words it is a **footgun-guard, not a
security boundary**: it catches a small model's obvious catastrophic *mistakes*, it is
trivially bypassable by anything determined to get around it, and it is never what makes
`confine-to-workspace: false` safe. Only a VM is.

#### Adding and removing rules — `dangerous-rules:`

The ruleset ships built in, and `dangerous-rules:` changes it. `add:` takes rules of your own —
each an `id`, a `pattern`, a `tier` and a `reason` — and `remove:` takes the ids of shipped rules
to drop:

```yaml
# ~/.apogee/config.yaml
dangerous-rules:
  add:
    - id: no-prod-deploy
      pattern: '\bkubectl\s+.*--context[= ]prod\b'
      tier: ask                 # ask: the approval prompt, even in auto; refuse: refused in every mode
      reason: deploy to the production cluster
  remove: [sudo-escalation]     # the shipped rules' ids
```

A `pattern` is a Go regular expression (RE2) matched against the call's action text after it has
been normalised: whitespace runs collapsed to one space, lower-cased, and `\` folded to `/` — so
write it in lower case with forward slashes, and one pattern covers a Windows path too. It is
matched against everything the call does, the same text the shipped rules see. A rule with no id,
no pattern, a pattern that does not compile, or a tier other than `ask` or `refuse` refuses the
start with an error naming it, because a rule the guard silently dropped would be a floor that is
not there. The shipped ids are `rm-rf-root-home-system`, `rm-fr-root-home-system`, `fork-bomb`,
`write-ssh-keys`, `write-credential-persistence`, `write-git-control-plane`,
`write-apogee-control-plane`, `overwrite-block-device`, `remote-pipe-to-shell` and
`sudo-escalation`; an id in `remove:` that names none of them is ignored. An `add:` that reuses a
shipped id replaces that rule. `commit-secrets` is not one of these rules and no key removes it.

A Project config (`.apogee/config.yaml` at the Project root) may only tighten. Its `add:` entries
join the global file's, but a project rule that reuses an id stands only when it is strictly
stricter than the rule it shadows — `refuse` over a shipped `ask` — and then *beside* it, never in its place, so the
shipped pattern keeps every match it had; at an equal or lower tier it is dropped. Its `remove:` is
ignored with a startup notice naming the file: a repository you cloned cannot take a rule away. A
malformed rule in the project file costs the project layer, not the start — one notice, and the
session runs on the global config alone. The key is file-only (no flag, no environment variable),
and the guard is built when a session starts, so an edit reaches the next session.

Beside these rules, a session with a Project root refuses — in every mode, with no prompt — a tool
writing, moving or deleting that root's `.apogee/config.yaml`, and deleting, moving or replacing its
`.apogee/` folder itself (`write-project-config`, which no `remove:` takes away). Staging or
committing the file with git and copying it elsewhere are not writes there, and `.apogee/skills/`
stays writable. The refusal catches the shell forms apogee can read — a redirect, `tee`, `sed -i`, a
`cp`, `mv` or `install` destination (a copy of a `config.yaml` into the `.apogee/` folder included),
`rm`, `ln` — not every program that could open the file, which is why a
project's grants are live only once you adopt them.

## Commands that run without asking — `allow:`

An **Allow rule** is a yes you give once instead of at every prompt. `allow:` holds two lists:
`terminal:` rules, each a word prefix of a command line, and `mcp-servers:` rules, each the name of
one MCP server whose tool calls it answers:

```yaml
# ~/.apogee/config.yaml
allow:
  terminal: [go test, make lint]
  mcp-servers: [docs]
```

A terminal rule matches only when **every** command of the line starts with its words: `go test`
allows `go test ./...` and `cd internal && go test -run TestX`, but not `go testify`, not
`go test && rm x`, and not `go test > out.txt`. A file redirect, `$(…)`, backticks, a heredoc, a
line apogee cannot parse, a wrapper (`sudo`, `env`, `timeout`, …) or a `NAME=value` prefix always
asks. A rule matches only a line apogee reads exactly as the shell does: plain words, `'…'` and
`"…"` quoting (no `$`, backtick or backslash inside the double quotes) and a bare `$NAME` or
`${NAME}`, joined by `;`, `&&`, `||` and `|`. Anything else asks — `~`, the glob characters `*?[]`,
`#`, `!`, braces, backslashes, a newline, a non-ASCII byte, an empty `''` — so `ls *.go` and `cd ~`
ask. A shell builtin other than `cd`, `.`, `source`, `echo`, `pwd`, `true` and `false` (`test`,
`printf`, `export`, …) asks whatever rule names it. A `cd` counts as matched only at the very start
of the line, with one plain relative folder (no `..`, `~` or `$`), joined to the next command by
`&&` and landing in an existing folder inside the workspace: `cd .. && go test`, `cd x; go test`
and `go vet && cd x && go test` ask, and a line of nothing but `cd`s matches no rule. A rule
matches only a call whose `workdir` is empty or lies inside the workspace; a call with a `workdir`
anywhere else asks, since a rule cannot vouch for a directory you never saw. There are no
wildcards, and no rule applies on Windows `cmd`. File edits get no rules — `allow-edits` is that
choice. A rule answers only the ordinary prompt — ask-before's, allow-edits', auto's for a call
it cannot confine, and auto's for a call the model asked to run outside the fence (an
[escalation](#one-call-may-leave-the-fence--escalation), which then runs unfenced) — never a
refusal, never the dangerous-action guard's forced prompt, and never a Reaction's `ask` or `deny`. An empty or blank rule refuses the start with an error naming it,
because it would match everything. So does a rule holding a control character (a tab, a line
break, an escape, DEL) or a Unicode bidi control, which would drive or reorder the screen that
shows it; in a project file either one skips the project layer instead. A line a rule answered runs without the inherited `CDPATH`,
`BASH_ENV` and `ENV` variables and without exported bash functions, since each changes what the line
does without appearing in it; a line you approved yourself keeps your full environment. The same
holds for a Console: one that `console_open` starts on a rule's answer runs without them, and one
you approved keeps your full environment.

A call a rule cleared is never silent: the transcript names the rules in place of your answer —
``approval allowed by project rule `go test`: terminal``, `global rule` for one of yours, or
`built-in rule` for one apogee ships — and the
`--format json` approval line carries them too, in its `rules` field; the `approval-decided` Moment
says only `decision: allowed-by-rule`, without the rules. The engine applies
the rules for every Driver, before it asks anyone, so a rule answers in headless and daemon runs
too. `apogee headless` and an `apogee daemon` firing run in `plan` or a fenced `auto`, and the one
ordinary prompt they can meet is an escalation in a fenced `auto` — a `terminal` call sent with
`unconfined: true`. A rule — global, adopted or built-in — that covers its command line answers it, and the
call runs unfenced; with no covering rule nobody is there to ask, so the call is refused and does
not run.

Rules you write in `~/.apogee/config.yaml` are live as written, and the built-in rules below are
live while `builtin-allow-rules` is on. A Project config
(`.apogee/config.yaml` at the Project root) may carry rules too, but a repository can be cloned,
pulled or written to behind your back, so each project rule grants nothing until you **adopt** it.
apogee records the answer outside the repository, in `~/.apogee/workspaces/`, pinned to the rule's
exact text: a rule edited after you adopted it — whitespace included — is proposed again, and a rule
you rejected stays quiet until it changes. How you are asked — the start-up pane, `apogee project
adopt`, the `/settings` *Allow rules* section — is under
[A project's own config](#a-projects-own-config--apogeeconfigyaml). The `/settings` row counts the
live rules, the built-in ones apart, and the proposed ones (`3 rules, 1 built-in, 1 proposed`). A server the Project config itself defines answers to project
rules alone: a global `mcp-servers:` rule never covers it, even by name, while a rule adopted in
that project does, and so does a session approval. Allowing `go test` or `make lint` runs whatever
the repository's code does when you run it, and in `allow-edits` the model may edit that code. The
key is file-only (no flag, no environment variable).

**`builtin-allow-rules`** (default `true`) keeps the Allow rules apogee itself ships live beside
yours: a **built-in rule** is one that no file states. Today there is one, `git fetch`, so that a
fetch the model asks for runs without a prompt by default. It covers exactly one simple command:
`git fetch` with no git global options; no flags but `-q`/`--quiet`, `-v`/`--verbose`, `--all`,
`-p`/`--prune`, `-P`/`--prune-tags`, `-t`/`--tags` and `-n`/`--no-tags`; and, if it names a remote,
a remote the repository configures, followed only by refspecs that do not start with `-`. It
answers every prompt a `git fetch` rule of yours would answer, in any mode — an
[escalation](#one-call-may-leave-the-fence--escalation) in a fenced `auto` included — and, like any
rule, in every Driver: the TUI, `apogee headless` and an `apogee daemon` firing. The transcript reads
``approval allowed by built-in rule `git fetch`: terminal``, and the `--format json` approval line
names it in its `rules` field. It steps aside, and the call asks, for anything more: a URL or a path
as the remote, `--upload-pack` or any other flag, a wrapper, a redirect, a substitution or a second
command, a fetch in another repository (a `workdir` outside the workspace), or a repository whose
own `local` or `worktree` git config sets a key that could run a program or redirect the transfer.
A line it answers runs with git's hooks and program keys switched off. `git pull` and `git push`
always ask. In `/settings` the rule closes the rules in force under *Allow rules*, as
``built-in rule `git fetch` `` with `built-in` as its value and `switch in Tools`
beside it (this key's row sits under *Tools & skills*): it is in no file, so it can be neither adopted nor removed there. Set the key to `false`
to switch every built-in rule off — the row then leaves the section, and the key's own row reads
`false`. The key is global-only, so a Project config can neither set nor unset it, and you can flip
it live in `/settings`.

## The Console family

Nearly every tool apogee gives a model is one shot: `terminal` runs a command, the command ends,
the process is gone — nothing of it is left to talk to. The **Console family** is the exception.
`console_open` starts an interactive program under a pseudo-terminal and *leaves it running*, so a
Python REPL keeps its imports, a shell keeps the directory it was `cd`'d into, and a dev server
keeps serving while the model goes on working around it. The open answers with an id — `console 3`
— and the other three tools drive that id: `console_send` types into it (a line of input, or raw
bytes for a control key like Ctrl-C), `console_read` collects whatever it has printed since the
last look, and `console_close` ends it and reports how it exited. What the model gets back is the
program's output with terminal escape sequences stripped out, so a progress bar that repaints
itself a thousand times does not spend the context window on cursor motion nobody can see.

The four tools ship **off**, which is what the `tools:` block above is for: name them under
`enabled:` and every model this config runs is offered them, or put them on one model's roster with
a `model-profiles:` entry — as the built-in table already does for `qwen3.8`. They are off because
four extra menu slots are a real cost to a small model, and a model that never needs an interactive
program should not pay for them.

**A Console is live host state, not part of your conversation.** It belongs to the running apogee
process and to nothing else: it is never written into a session file, so a session you resume — or
one restored on another machine — comes back with no Consoles at all, and an id the model remembers
from before is simply an id this process does not know (`no console 3 (open consoles: 1, 2)`).
`/clear` — and its `/new` alias — closes every open Console along with the history that named them,
quitting apogee closes them, and the Consoles a sub-agent opened close when its delegation ends.
What a Console wrote into your *workspace* is inside `/undo`'s reach like any other write, since
the exchange's snapshots image the tree however it changed — less the residue every write shares,
such as a file over 64 MiB, which the snapshots leave out. What it did anywhere else is not — a
Console that dropped your database table dropped it for real.

**Four at a time.** One agent session — the main agent together with the sub-agents it starts —
holds at most **4** open Consoles — a fixed number, not a setting — and a fifth open is refused,
naming the ids that could be closed instead. In the TUI that is the whole process; the daemon gives
each firing Schedule its own four, closed when that firing ends. A program that
has already exited still holds its slot until it is closed, because it still holds an id and the
output nobody has read yet. The cap is what keeps a forgotten dev server from quietly outliving the
task that started it.

**Approval and the fence are decided per call, never per Console.** Opening one and typing into it
count as command execution, exactly like `terminal`: they are what the mode gates in Ask-Before,
and what the OS fence confines in Auto. The Resolution is taken again for every single
`console_send`, so the mode a Console was opened under never becomes a standing permission —
switching to Plan, or `/confine on`, changes what the *next* send is allowed to do, though neither
reaches back to touch a process that is already running. If the fence stops a confined Console's
program mid-run, the next read says so in the same words the one-shot tools use (`[blocked by
workspace confinement: …]`). Reading and closing ask nobody: they run in every mode, because
neither one can start anything.

**On Windows, through ConPTY — fenced like everything else.** Consoles need a pseudo-terminal: on
macOS, Linux and the BSDs that is the system's own, and on Windows it is a pseudoconsole (ConPTY),
where the command runs through `cmd /c` and `console_send` presses Enter as a carriage return, the
key a Windows console program reads as "submit the line". A Console opened in Auto is fenced on
every one of them — on Windows under the same restricted, low-integrity token as a confined
`terminal` call — so a send to it runs inside that fence. One opened unfenced in Ask-Before is gated
after a switch to Auto: each send under the fence is asked on its own, refused when nobody can be
asked, and the model is told to close that Console and reopen it so it runs fenced. The Approval
prompt for such a send names the cause — `send to console N, which was opened unconfined` — with
the Fix `deny it — the agent is told to close the console and reopen it fenced`, rather than
pointing you at `/confine off`. Every other unfenced run that asks keeps the generic
`confinement unavailable on this host` wording. One difference remains on Windows: a denied write
there does not stop the Console's program the way it does on macOS and Linux — the program sees
`Access is denied.`, keeps running, and the next read shows its own error rather than the
`[blocked by workspace confinement: …]` note, the same as a confined `terminal` call on Windows.
A Windows host without ConPTY answers `could not open a console` rather than pretending.

## The task list

A long run forgets what it set out to do. apogee's own reducers are part of why: **compaction**
summarises older turns and drops the messages behind them, so the eight-step plan a model wrote in
its third reply comes back as a sentence. The **task list** is the answer — a checklist the *model*
keeps for itself, which apogee holds for the session and re-renders into that first system message
on every request, where nothing the reducers do can reach it. With
[`stable-system-message`](#the-ship-off-keys) on, as it is by default on a local server, the list
stays out of the system message. The
result of the last `task_list` call shows it, and apogee adds nothing while the conversation still
holds that result. Once pruning or compaction has removed it, or when the list is so long for a
small context window that `tool-result-cap` could shorten the result, apogee sends the list at the end of
every request — inside the newest tool result, or as a short message of its own just before your
question — even when no system message goes out at all.

`task_list` is the tool, and it is the only thing that can write the list. apogee never adds a row,
you have no command that edits one, and nothing infers a checklist from what you asked for: a model
that never calls the tool runs exactly the agent it ran before. One call carries the **whole** list
and replaces what was there — the model sends the complete set of tasks with each one marked done
or not — so ticking a task off is resending the list with that task done, and clearing it is
sending an empty one. There are no task ids to get wrong. There are two limits: a list holds at
most **40** tasks, and one task's text runs to at most **200** characters; a call over either
comes back as an error naming the limit, and the list apogee holds is unchanged. The current list is what you see in the
transcript's `Tasks` card, rendered `[✔]` for a finished row and `[ ]` for a row still open. The
card's header counts them, `✦ Tasks (done/total)`, and the card folds to that header alone:
click it, or press `enter` with the block cursor on it, and every task-list card in the session
folds — or opens — together, a choice apogee remembers in
[`ui.task-list-open`](#the-terminal-ui--ui).

**The list survives the things that lose a plan.** It is written into the session record, so
`--resume` brings it back with everything else, and it lives outside the conversation, so a
compaction that rewrites the history leaves it untouched. It is also a **read-only** call as far as
permissions go — writing down what you intend to do touches no file, starts no process and reaches
no network — so it never prompts you, and it is offered in Plan mode, which is exactly where a
model is deciding what it will do.

The tool ships **on** for every model and has no setting of its own; it is turned off like any
other tool, with `tools.disabled: [task_list]` globally or on one model's `model-profiles:` roster.
The one cost worth knowing about applies with `stable-system-message` off, the default on a hosted
server: because the block changes whenever the list changes, a `task_list` call invalidates your server's prefix cache from that point in the prompt onward. That
is a re-encode the model chose to spend, and a run that never touches the list never pays it. With
`stable-system-message` on, a `task_list` call only adds its own result to the conversation, so the
server can keep reusing everything before it. After pruning or compaction has removed that result,
the list sits at the end of every request, and the server re-reads the short stretch from there on
each time, until the model calls `task_list` again.

**A sub-agent keeps its own list.** A delegation starts with an empty list of its own, cannot see
the parent's and cannot write to it, and its list disappears when the delegation ends. What comes
back from a delegation is its final reply, exactly as before.
