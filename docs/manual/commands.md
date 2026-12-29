# apogee commands and keys — slash commands, skills and @file references

The reference for apogee's terminal UI: every slash command, the keys and mouse gestures, the
start-up session log, the status line, approvals, how tool answers read, suggested skills,
`/undo` and `/redo`, the footer's git actions and the `/settings` screen.

Typing `/` in the prompt opens **one menu of commands and skills**; `@` completes a
workspace file path, and an `@path` in a message hands that file to the model. A path
containing spaces is written quoted — `@"docs/my plan.md"` (single quotes are accepted
too) — and the autocomplete keeps completing across the spaces and inserts the quotes
for you.

Both work **anywhere in the line and at any time**:

- **The menu completes the token your cursor is on**, so you can start typing a message and reach
  for a command halfway through, or go back and fix a misspelled name.
- **Accepting a command from the menu runs it and keeps the rest of your draft.** A command that
  takes arguments is completed to `/command ` instead, and waits for you to type them. `/model`,
  `/server`, `/sub-agents-server` and `/skills` are the exception to that exception and run straight
  away, since bare they only open a picker or print a report.
- **The menu stays open while the model is working.** Commands that need a quiet engine wear a
  `— runs at idle` tag for as long as the engine is busy, and picking one anyway **queues** it: it
  shows as a `queued command: /…` row above the box and runs as soon as the model is done. Once the
  engine is idle that tag is gone from the menu entirely — there is nothing left for it to warn
  about.
- **Some commands answer at once, even mid-run:** `/version`, `/help`, `/usage`, `/inspect`,
  `/thinking`, `/advice`, `/mcp`, `/workflows`, `/effort`, `/schedule`, `/schedule-stop`,
  `/sub-agents-server`, `/skills`' listing, `/panel`'s report and `/confine`'s status report — and
  so does `/git`, though while the model works its answer is the note that git actions wait for the
  Turn to end. `/bg` starts its background workflow beside the running Turn, and queues only behind
  another launch, a git action or a queued command. The table's last column says which is which.
- **A token lights up in the box exactly when it resolves** — the `skill` role for a skill your
  catalog has, the `file-ref` role for a file your workspace has (violet and green under `dark`) —
  so a typo is visible before you send.

## Slash commands

Every command, what it does, and whether it runs while the model is working:

| What you type | Does | While the model works (✅ runs now; ⧖ queued, runs at idle) |
|---|---|---|
| `/<skill-id>` | Invoke a skill — type its id anywhere in your message | ✅ rides the queued message |
| `@<path>` | Hand a workspace file to the model | ✅ rides the queued message |
| `/skills` | List the discovered skills — id, name, summary, any declared `triggers:`, and where each came from; `/skills export <id>` copies a skill apogee [ships](configuration.md#skills-apogee-ships--use-shipped-skills) into `~/.apogee/skills/<id>/` so you can edit it. With no skill found it lists every folder discovery reads, lowest precedence first, so the last line wins an id clash; the three read only with [`use-project-skills`](configuration.md#skills-a-repository-ships--use-project-skills) on are marked `(only when use-project-skills is on)`, and the project's `.claude/skills` and `.copilot/skills` lines are left out when the project root is your home folder | ✅ listing only |
| `/version` | Show the apogee version | ✅ |
| `/help` | List every command with its one-line summary, then the key legend — `⏎ send`, `ctrl+g send now`, the newline chord your terminal delivers (`⌥⏎`, or `⇧⏎/⌥⏎` once the enhanced keyboard protocol is negotiated), `↑/↓ recall`, `esc×2 cancel`, `^x stop`, `⌃c quit`, `⇧⇥ mode`, `PgUp/PgDn scroll`, `⌥↑/⌥↓ navigate (←/→ region, ⏎ act, ^x stop, esc leave)` — as a transcript note | ✅ |
| `/usage` | What this session has spent — one row for the main agent, one per sub-agent, one per workflow (named for it; a `fan_out`, a recipe or a background workflow, its item runs and the runs they spawned summed), and a session total; a `cached` column joins them when the server reports how much of a prompt it answered from its own cache, a `cost` column joins them once a call ran on a server with a `price:` — the amount in your `currency:` label (in a resumed session priced under another label, that session's own label, and the calls it makes after the resume count as unpriced, since their price was reckoned in yours), `—` on a row whose calls were all unpriced, and `≥` before an amount that covers only some of its calls — and a `served:` line above the rows names the models the server actually answered with once a reply has carried one | ✅ |
| `/inspect` | The request and response traffic of the recent model calls, **readable** by default — each request summarised as `N messages · N tools · model …` (`system + N messages` when the wire hoists the system prompt), each response as the passages its stream spells, thinking and reply as wrapped prose and every tool call named — on the anthropic wire also the served model, the stop reason and the token counts, which arrive as events of their own; `ctrl+r` flips the pane to the raw pretty-printed protocol and back. It opens on the newest record and follows it, so traffic arriving while the pane is open is shown until you scroll up off the end. With a sub-agent's run view open the pane shows that run's traffic alone and names it in its title — close the view for the whole ring. Above the traffic it lists every model call's upstream attempts, one row per HTTP attempt under the request they share — `#1 · box · ttfb 90ms · ttft 1.2s · total 3.4s · 42 tok/s · ok`: attempt index, server, time to first byte and to first token, whole attempt, rate and outcome. The attempts are always listed; only capturing the traffic is armed, by `ui.inspector` (off by default) | ✅ |
| `/thinking` | The model's thinking as plain text — the reasoning it streams beside its answer, one record per completed turn, newest last, with no protocol and no prefixes. Opens on the newest record and follows it, so reasoning arriving while the pane is open is shown until you scroll up off the end; with a sub-agent's run view open it shows that run's thinking alone and names it in its title, and at the top level the main agent's alone. Always recorded, nothing to arm, nothing saved with the session — emptied at `/clear`, `/new`, a `/sessions` resume and `/fork` | ✅ |
| `/advice` | What advice the model saw, by Turn — every `advise:` reaction's fenced text — trailing a tool result, ahead of a user message at a session's start or after a compaction fold, or on a request's tail before a request or after a reply — and the context-fill notice's rung the engine handed the model inside a tool result, which the transcript never shows. The whole session, every run's firings in arrival order, grouped under a `turn N` heading (`<run label> · turn N` for a sub-agent's), each firing named `<reaction> (<origin> origin) @ <moment>` with its text below; the newest 256 firings are kept. Opens on the newest firing and follows it, so advice arriving while the pane is open is shown until you scroll up off the end; a second `/advice` re-opens it on the newest rather than closing it — `esc` or a click outside closes. Engine notes (the step, token and time budget notices, the delegations ledger) fire no reaction and are not shown — `/inspect` has the bytes. Always recorded, nothing to arm, nothing saved with the session — emptied at `/clear`, `/new`, a `/sessions` resume and `/fork` | ✅ |
| `/mcp` | The MCP servers this apogee is connected to — one row per [configured server](configuration.md#external-mcp-servers--mcp-servers) with its transport, its source (`global` or `project`), its state (`dialling`, `connected`, `failed`, `disconnected (denied)` once a `url-safety` edit closed its endpoint, or `disconnected (lost)` once its session ended on its own — the server exited or crashed, or its connection dropped or broke; a removed server leaves the list) and its tool count, and under a failed or lost one the cause. A lost server's tools are withdrawn and it is never reconnected on its own — the `/settings` `mcp-servers` row re-dials it — and the transcript notes the loss in one line, `mcp server <name> disconnected (lost): <cause>`. A `streamable-http` server without a standalone stream is noticed lost only on its next call. A reconnect that fails while the earlier connection still serves reads `failed (previous connection kept)` and keeps that connection's tool count. The pane updates while it is open, `no MCP servers configured` when there are none, and while [watching](sessions.md#watching-a-live-session) a session it shows the watched session's servers. It only reports: reconnecting a failed server stays on the `/settings` `mcp-servers` row. A second `/mcp` re-opens it at the top; `esc` or a click outside closes. Because `/mcp` shares the `/m` prefix with `/model`, `/m` plus `⇥` or `⏎` now completes to `/mcp` — type `/mo` for `/model` — and a skill named `mcp` is reachable only mid-line, since `/mcp` at the start of the line is this command | ✅ |
| `/workflows` | The session's [workflows](workflows.md) — every `fan_out` and recipe run, background or not, and every [background `sub_agent`](workflows.md#a-background-sub_agent), named for its delegation and ending on `· sub_agent` — one row each with its state (`running`, `waiting for you` while an approval or a question of it waits on you, `queued`, or the phase it ended in) and its items done of all. `⏎` opens one to its stages and their items, each by its short name with its status and summary; `⏎` on an item opens it read-only: its receipt, the detail output it wrote and its whole conversation. In a workflow's detail `^a` answers what it waits on: the pane closes and its oldest waiting approval or question opens — one `esc` sent back included — only while the agent is idle (mid-turn it notes `a question opens only while the agent is idle — press ^a again once it is`); `^x` stops it and keeps its finished items, and `^r` re-runs its blocked and faulted items as a new run of the same finished workflow, in the background and at once — mid-turn too, beside the running Turn, the way a `/bg` launch starts; while another launch is still starting, a git action runs or a command is queued it notes `a re-run waits for the /bg launch, git action or queued command ahead of it — press ^r again once it lands` and starts nothing — every item that ended `ok` or `partial` is kept, not run again; a `failed` workflow — one a stage error ended — is resumed the same way, its unreached items run too. `^s` saves a `fan_out`'s workflow as a recipe skill: it asks for a name and writes `~/.apogee/skills/<name>/SKILL.md`, whose recipe runs the same stages — the path the items came from (a `files`, `lines` or `split` source) becomes its `scope` input, defaulting to that path — and `/<name>` runs it at once; a name a skill or a command already answers to, or a folder already there, is refused, never overwritten. A background `sub_agent`'s workflow is one delegation, not a recipe: its legend offers no `^s`, pressing it notes why, and `⏎` on its one stage opens its one item. `esc` goes one level up and closes the pane from the list; the pane re-reads as the workflows move | ✅ |
| `/confine` | Report or change Auto's blast radius — `/confine [status]`, `/confine off [--save]`, `/confine on`; `--save` records the choice for later sessions too — see [configuration](configuration.md#auto-modes-blast-radius) | ✅ report only |
| `/panel` | Set the side panel — `/panel on`, `/panel off` or `/panel auto` sets `ui.side-panel.show`; `/panel pin <section>`, `/panel unpin <section>` (back to `auto`) or `/panel hide <section>` sets that section's mode in `ui.side-panel.sections`, where `<section>` is `sub-agents`, `tasks`, `changed-files`, `usage` or `mcp`; `/panel width <n>` sets `ui.side-panel.width` to `<n>` columns (24 or more; a window too narrow for it draws the panel narrower without changing the setting) and `/panel width reset` returns it to the default 44. Each is saved to your global config, as a pin-glyph click or a drag of the panel's separator is, and takes effect at once. Bare `/panel` reports the mode and every section's mode, and says so when the window is too narrow to dock the panel — and on such a window opens the panel over the conversation's right edge, in navigation mode on its first row, when it has a row to stand on (`←`, `esc` or a click outside closes it). A resumed session's panel shows its stored task list, changed files and usage; its sub-agents section starts empty. While [watching](sessions.md#watching-a-live-session) a session only `/panel width <n>` and `/panel width reset` are available | ✅ report only |
| `/effort` | Set how hard the model thinks this session — opens a picker of the levels this model supports, plus `auto` (back to the profile); the resolved effort reads in the footer, and the command is hidden when the model reports no dial — see [configuration](configuration.md#how-hard-a-model-thinks--effort) | ✅ |
| `/schedule` | Run a prompt on a cycle — bare lists what is live, `/schedule <prompt>` asks for the cycle and mode, `/schedule <cycle> [auto] <prompt>` creates one outright. A firing that comes due while the footer says the server is **not there at all** — the dial refused, the name unresolvable, the connection timed out — is refused before the prompt is sent, with the same sentence a send earns: `cannot send — server offline (<endpoint>)`, no record written and no tokens spent. That is the only reason a firing is refused for its server, in a session as in `apogee headless` and the daemon: a server that answers anything at all — a refused key, a 429, a model still loading — still runs it, even while the footer says `offline` or `loading` over it | ✅ |
| `/schedule-stop` | Take a schedule off the clock — the only one straight away, a picker when several are live | ✅ |
| `/git` | Git actions on the workspace — a picker of fetch, pull, push, sync, switch branch and rebase onto upstream, the same one a click on the footer's git segment opens; each runs as your own act and lands as a note — see [below](#git-actions--git-and-the-footers-git-segment) | ✅ answers now — mid-run it notes that git actions wait for the Turn to end |
| `/clear` (or `/new`) | Close this session into history and start a fresh one. With a background workflow running it first asks `stop running workflows? (y/n)`: `y` stops them and keeps their finished items, `n` keeps them running and their finish notes go to the new conversation, `esc` clears nothing. While the question is up, commands and messages queued behind the `/clear` wait for the answer | ⧖ |
| `/compact` | Summarise the conversation to reclaim context — the summary is written under fixed headings (Goal, Constraints & preferences, Progress, Key decisions, Relevant files, Next steps), see [compaction](configuration.md#keeping-the-window-from-overflowing--compaction-and-pruning) | ⧖ |
| `/continue` | Ask the model to keep going | ⧖ |
| `/bg` | Start a [recipe](workflows.md#recipes) in the background — `/bg /<recipe> <text>`, e.g. `/bg /audit internal/`. Its inputs bind from the text alone: a required one the text leaves out is refused as `missing input: <name>` rather than asked. On start it notes `started <id> in the background`, and the conversation goes on while the workflow runs; its finish note reaches the agent when it ends. Typed while the model works it starts at once, beside the running Turn, rather than waiting for idle: the launch copies what it reads of the agent under the agent's own lock, so the Turn's steps go on undisturbed. Until a launch has started it holds the engine the way a `/sessions` load does — other commands that need a quiet engine are queued, a message sent at idle notes `still starting a /bg launch — send once it has started`, and a Turn that ends meanwhile keeps its queued messages until the launch has started. A `/bg` typed while another launch is still starting (a `/bg` or a [`/workflows`](workflows.md#the-workflows-view--workflows) `^r` re-run), while a git action runs, or behind a command already queued is queued as a `queued command: /bg` row instead and runs in its turn at the next idle. While it runs the status line reads `1 workflow running` (`N workflows running`), and `· 1 workflow waiting for you` when it needs an approval or an answer: that question opens in the approval or answer pane as soon as you are idle and no pane is open, and `esc` puts it back to wait until your next exchange ends — or until you open it yourself with `^a` in its [`/workflows`](workflows.md#the-workflows-view--workflows) detail. Quitting apogee stops every running workflow and keeps its finished items; a session whose only work is a background workflow is still saved. Resuming the session — `--resume`, `--continue` or `/sessions` — starts its workflows again from their folders, finished items skipped, and a finish note that had not reached the agent yet rides its next message. A resumed workflow never asks a question you already answered, nor re-runs a script stage that already produced a result. A line whose first word is not a recipe skill's `/<id>` is refused with the recipe skills named | ✅ starts beside the running Turn — queued behind another launch, a git action or a queued command |
| `/undo` | Put back what the last exchange changed — every write to your workspace, apogee's own file tools and a `terminal`, Python or MCP write alike; bare previews it, `/undo confirm` applies it, and the record survives a relaunch — see [below](#undoing-the-agents-file-writes--undo-and-redo) | ⧖ |
| `/redo` | Put back what the last `/undo confirm` took away — same two steps, bare previews, `/redo confirm` applies it — see [below](#undoing-the-agents-file-writes--undo-and-redo) | ⧖ |
| `/sessions` | Browse saved sessions — resume, rename, or delete. Resuming one with a background workflow running asks `stop running workflows? (y/n)` first, as `/clear` does. A `● live` row — a session another apogee is running — opens in read-only [watch mode](sessions.md#watching-a-live-session) instead, and asks nothing | ⧖ |
| `/fork` | Branch a new session from one of this session's prompts — a picker lists them, ⏎ keeps the history through the chosen one and switches to the new session (the one you were in stays saved, and the browser tags the fork with its parent). With a background workflow running it asks `stop running workflows? (y/n)` first, as `/clear` does | ⧖ |
| `/rename` | Rename this session — `/rename <name>` sets it, bare `/rename` asks the model for one | ⧖ |
| `/model` | Switch model — the Launch profiles [llama-launcher](configuration.md#local-servers--llama-launcher) defines when one is configured, what this server serves when not; picker, or `/model <name>`; a click on the footer's model segment opens the same picker | ⧖ |
| `/server` | Move this session to another server you configured — picker, or `/server <name>`; each picker row ends on how fast that server has been answering, `· ttft 1.8s · 42 tok/s · 2/20 failed`, or `· no data` under five attempts — see [the picker summary](configuration.md#how-fast-each-server-answers--the-picker-summary) (`server-stats: off` drops it); a click on the footer's host opens the same picker | ⧖ |
| `/sub-agents-server` | Pick the `servers:` entry this session's delegations run on — picker, or `/sub-agents-server <name>`; the choice is recorded and the next delegation goes there. Each row names that entry's endpoint and, where it has one, its `description:`, then the same [speed summary](configuration.md#how-fast-each-server-answers--the-picker-summary) `/server` shows. The picker's last row is `auto`, and taking it — or `/sub-agents-server auto` — clears the recorded key and runs delegations on this session's own server — see [configuration](configuration.md#the-servers-you-run-models-on) | ✅ |
| `/unload-model` | Free the model of the server this session is on — see [configuration](configuration.md#local-servers--llama-launcher) | ⧖ |
| `/stop-server` | Stop the server this session is on — see [configuration](configuration.md#local-servers--llama-launcher) | ⧖ |
| `/color-scheme` | Recolour the screen — bare lists what you can switch to, `/color-scheme <name>` switches and saves, `/color-scheme export <name>` writes an editable copy of a built-in to `~/.apogee/schemes/` | ⧖ |
| `/settings` | Browse and change every setting, live — see [below](#the-settings-screen--settings) | ⧖ |

A lone `/word` that names neither a command nor a skill is **not** sent to the model:
apogee says `unknown command or skill: /… — nothing sent` and leaves your line in the box to fix.
Anywhere else in a message a slash is just text, so paths like `/usr/bin` travel
untouched.

## Giving the model a file — `@path` (text, PDFs, large files)

An `@` reference hands the model what the file **says**, not its bytes. A PDF is read for
its text — page by page, with a `[Page N]` marker before each — and the header above it
says as much: `(PDF, 27 pages; extracted text, read-only)`, so the model knows it is
looking at a transcription and not at something it can edit in place. A scanned PDF has no
text to read: apogee says so, sends your message without that reference, and the turn goes
ahead — ask for a text version of that one. An encrypted PDF is refused the same way, even
one that opens without a password: its streams cannot be checked for size before they are
decrypted, so apogee does not read it — ask for an unencrypted copy. A very large reference is not dropped either.
The model is shown its head and its tail with a note in between saying the middle was cut
to fit the context budget, and it can pull back the parts it needs with `read_file` on the
same path. Several references in one message share that room between them, so a message
full of files still fits — and no single reference ever takes more than 32k tokens, however
large the window, so a megabyte file cannot spend the context on one message. When a
reference is clipped you see a note (`@notes.md clipped to 32k tokens — read_file ranges for
the rest`), not an error: the message went ahead. A PDF's text is joined back into sentences
where the document broke a line at every word, so the model reads prose rather than a
column of words; paragraph breaks are kept.

### Images — `@shot.png` and `⌃v` paste

An `@` reference to an image — a PNG, JPEG, GIF or WebP file — sends the model the
image itself, on a server whose entry has
[`vision: true`](configuration.md#images--vision). apogee goes by what the file
contains, not its name: a text file called `notes.png` is sent as text, and a
screenshot saved without an extension is still sent as an image. On a server without
`vision: true` the image is not sent: you see
`@shot.png could not be resolved and was ignored: server "workstation" does not accept images: set vision: true on its servers: entry`,
and the rest of your message goes ahead. On a server you started with `--endpoint` there is no
entry to edit, so the refusal reads
`server "<host>" does not accept images: an --endpoint server cannot turn vision on — add a servers: entry for it with vision: true and start with --server <name>`
instead ([configuration](configuration.md#images--vision)). An image over 5 MiB, or one that would bring
the message's images past 5 MiB together, is left out the same way, with the file and
the limit named.

You can also attach an image without typing its name. `⌃v` reads an image off the
clipboard when it holds one (through `wl-paste` or `xclip` on Linux, `pngpaste` on macOS,
PowerShell under WSL) and pastes the clipboard's text when it does not; a clipboard image is
named `clipboard-1.png`, `clipboard-2.png`, and so on. Pasting text that is exactly the path
of an image file — what dropping a file onto most terminals does — attaches that file instead
of typing its path, on a server with `vision: true`; on any other server the path is typed as
before. Attached images wait on one line above the prompt box
(`attached: shot.png (412.0 KiB) · clipboard-1.png (88.3 KiB)`) and go out with the next
message you send — on their own, if the box is empty. Once sent, the line goes and your message's
block in the transcript ends with the same `attached:` row, so the scrollback says which images went
out with it. The row is saved with the session and comes back when you resume it — the names and
sizes only, never the images themselves. A message queued while the model works
does not take them; they wait for the next send at idle. An image over the limits above is
refused in the status line, and a clipboard image on a server without `vision: true` is
refused there too, with the same reason an `@` reference to an image gives.

## Keys, the mouse and sub-agent run views

The keys are few, and the empty prompt box advertises them: `⏎` sends — *queues*, while
the model works, and a queued message waits for a running group of sub-agents to finish, the ones
still waiting for a slot included, then lands; while one is still waiting the status line reads
`1 queued · after the wave · ctrl+g sends now`. `ctrl+g` sends **now** instead: the sub-agents that
have not started yet are skipped — their rows read `not started · your message` — the model is told
so, and your message lands once the running ones finish. At idle `ctrl+g` sends exactly as `⏎` does.
A command that needs a quiet engine queues the same way — `⏎` on `/clear` mid-run stages a
`queued command: /clear` row above the box, below any queued messages, and the queued commands
run in the order you typed them the moment the model is idle, **before** any queued message is
sent, so a `/clear` typed ahead of a message clears first. If the run ends while `/model <profile>`,
`/unload-model` or `/stop-server` is restarting the server, or while a `/sessions` load, a `/bg` launch or a git
action is still running, queued messages stay queued: the note naming what they wait for shows
once, and they are sent on their own when it finishes — after a launcher command, once the next
heartbeat has also seen the server. Messages held back by a cancel or an error still wait for `⏎`.
`⌫` on an empty box takes the newest
row back into the editor — a queued command first, then a queued message — and with nothing
queued it drops the newest attached image. Cancelling the run does
not drop a queued command: it runs at that idle, while queued messages are held for your next
`⏎` — `⇧⏎`/`⌥⏎` opens a new line, `↑`/`↓` walk back and forward through the
prompts you have already sent in this workspace, `esc` twice cancels a run, `⌃c` quits.
Cancelling is a double-tap, like quitting: the first `esc` arms the gesture for about a second —
the status line says `press esc again to cancel` for as long as it is armed — and a second
`esc` while it is armed cancels the run. The window closes only when the gesture's own disarm
timer is handled, after every key you pressed before it fired, so a second `esc` typed in time
cancels even when a busy apogee gets to it late. Let the window lapse and the gesture disarms
itself, so a stray `esc` never kills a turn that is under way; a run that ends on its
own inside the window disarms it too, so the hint never outlives what it offered to
cancel. A cancel stops and keeps finished work; undo file changes with git or `/undo`. It
never rewinds: the steps completed before it — the tool calls and their results — stay in the
conversation and in the saved session, and so does the step under way once the model's reply had
asked for tools. A call in it that had finished keeps its result, one still running ends with
`cancelled by the user while it ran`, and one that had not started yet gets `not run: cancelled by
the user`. The model is told at its next request that you cut the run short there, so it neither
redoes that work nor mistakes its silence for an answer. Delegations are kept the same way: a
sub-agent that had already finished keeps its report, one still working is stopped exactly as `^x`
stops it (see the run view below) and its row reads `stopped by you`, and one still waiting for a
slot is told it was never started and its row reads `stopped by you` too. Stopping a working sub-agent means apogee summarizes what it had
done, for up to 20 seconds per sub-agent — one that cannot be summarized in time is kept with
`[engine summary unavailable — …]` — and a second `esc` twice while those summaries run skips the
rest at once. Nothing a cancel does reverts a file: what the run wrote stays written. While a group
of delegations is running the first `esc`'s hint says what the second would do and names the
alternative — `press esc again to cancel — keeps 3 finished delegations, stops the rest` (or
`1 finished delegation`), or, when none has finished yet and some are still waiting for a
slot, `press esc again to cancel — ctrl+g a message instead skips the 5 queued`. Either long form
shows only where the status line has room for the whole sentence; on a row too narrow for it
the hint falls back to the plain `press esc again to cancel`, never a truncated half. Sending a message
with `ctrl+g` instead of the second `esc` lets the running sub-agents finish: the ones not yet
started are skipped and the model is told so, and your message lands once the running ones
finish — the queue rule above. To end **one** delegation and let the rest of the turn go on,
stop it with `^x` instead (see the run view below). A cancel that lands before the model's first
reply has finished arriving leaves nothing behind instead: no step of the run had begun, so the
prompt itself comes back out of the conversation, as if it had never been sent.
Only `/clear` throws a cancelled exchange away. The box
advertises `⇧⏎` only on terminals that negotiated the enhanced (kitty) keyboard
protocol — the thing that makes that chord arrive as anything other than a plain `⏎`;
everywhere else the legend names `⌥⏎` alone, which works on every terminal. Beyond
the box, `⇧⇥` cycles the autonomy mode — Plan (read-only, except for the session's own
scratch directory and a recipe's script stages, which run sandboxed into their own workflow
folder) → Ask-Before → Allow-Edits → Auto — at any time, mid-run included, and `PgUp`/`PgDn` scroll the transcript. A draft too long for the
prompt box shows a scroll bar on the box's right edge, and the mouse wheel over the box scrolls the
draft rather than the transcript. Clicking the mode
marker in the footer — the glyph, the word, and on Auto its blast-radius word, all one
target — opens a picker listing the four rungs, so you can name the one you want instead
of cycling to it; the picker takes the rung through exactly the path `⇧⇥` does. The
footer's git segment, its model segment and its host segment are the other click targets
there: clicking the git segment opens the
[git actions](#git-actions--git-and-the-footers-git-segment) picker, as `/git` does, clicking
the model segment opens what bare `/model` opens, and clicking the host opens what bare
`/server` opens — the host is clickable only where `/server` would open its picker, so with no
`servers:` configured (an `--endpoint` start, say) it is plain text. None of the four
answers a click while another picker, the `/sessions` browser, the `/workflows` view or the
`/settings` screen is up, or while a run's error waits for `⏎` to dismiss it, and while you are
watching another session every one of them opens nothing and flashes
`read-only — you are watching this session; esc goes back`. Past that, the mode marker
answers only when its picker could actually be answered: at idle or mid-run, but not while a
call is awaiting approval or a question from the model is up — and `⇧⇥` stays the route that
works in every state. The git, model and host segments do answer there, with a note instead
of a picker: while a run is under way or a call awaits approval or a question is up, the git
click notes `git actions wait for the Turn to end`, the model click notes `switching model waits
until apogee is idle` and the host click notes `switching server waits until apogee is idle` (a
switch of model or server also waits out a git action or a `/bg` launch). While
a launcher command is still restarting the server — `/model <profile>`, `/unload-model` or
`/stop-server` — the model click opens nothing either and names that command instead
(`profile load in flight — <profile>`).
When a mode gates a
call, the approval prompt's decision keys — `a`, `s`, `d`, and the `⏎` that takes the
highlighted row — take effect a moment after the prompt appears, so a keystroke already
in flight cannot answer a call you have not read; `esc` is live from the instant the
prompt is up, and cancels the run on the second press while the gesture is armed, exactly as it does
anywhere else while the model works — the pane's own `[esc]` Cancel row is the one-press
spelling of the same cancel. A question from the model is the one carve-out: there a single `esc`
cancels — the pane's hint reads `esc cancel` — because backing out of a question is not
abandoning a turn you lost track of; and on a multi-select question `space` ticks and un-ticks
the highlighted row. A question's `⏎` arms exactly as an approval's decision keys do — it takes
effect a moment after the question appears, so a keystroke already in flight cannot send an
answer you have not read — while typing an answer, `↑`/`↓`, `space` and `esc` are live at once.
The panes apogee raises without being asked — the start-up offers to move a plaintext key and a
retired `sub-agents: true` flag, and the pane asking whether to adopt a rule, an MCP server or a
reaction the project proposes
(see [a project's own config](configuration.md#a-projects-own-config--apogeeconfigyaml)) — arm the same way: their `⏎` takes effect a moment after
the pane appears, so the `⏎` that answered the pane before it cannot answer the next one, while
`↑`/`↓` and `esc` are live at once. The adoption pane opens on `not now`, the answer that
changes nothing. `⌥↑`/`⌥↓` start **navigation mode**: they light a
bar on the transcript — or on the side panel, when the transcript has nothing to stand on — and
hand the arrows to it, the bar's row marked with a `▌` at its left edge as well as in colour:
`↑`/`↓` walk from one foldable block to
the next — a tool call, a group member, a type row — `⏎` opens or closes the one under
the bar, and `esc`, or simply typing your next message, gives the keys back. While the
[side panel](configuration.md#the-side-panel) shows, `→` moves the bar into it and `←` back to
the transcript row it left; there `↑`/`↓` walk the panel's headers and rows, and `⏎` does what a
click on the row would — on a header's pin glyph it toggles the section's pin, on its title it
folds or opens the section, and the bar stays, while
opening a sub-agent's run view, the task-list card, a changed file's tool block, `/usage` or `/mcp`
ends the mode, the keys going back to the prompt. `^x` on a
delegation's row — a member of a `✦ Sub-agents (N)` group, a nested delegation inside a run
view, or a sub-agent row in the side panel — stops that one run, and leaves the bar where it was so the row can say how it ended. `⏎` on a
**sub-agent** does something else: it opens that delegation's **run view**, which gives the
whole transcript area over to that one run — its task at the top, its own tool calls and
its answer below, following its latest line as it works. A click on the run's row opens the
same thing, and a workflow's stage rows and item rows open their helpers' runs the same way
([watching a workflow](workflows.md#watching-a-workflow-in-the-tui)). The black band at the top of the view is the way back: `← main › scout` in its
middle row, and `esc` — or a click anywhere on the band — goes one level up, one press per
level. While a view is open the status line's right end shows **that run's** context
gauge once it has reported usage — never the main agent's — and `esc back` until then
(`esc back · ^x stop` while the run can still be stopped), in place of the cancel hint, because
cancelling is the whole run's and belongs to the top level: back out first, then `esc` twice.
What a view does have is **`^x`**, which stops the run on screen — that one delegation and any
sub-agent it started in turn — while the rest of the turn goes on. It asks for no confirmation,
because nothing is rolled back: files the sub-agent already wrote stay written, apogee summarizes
what it had done, and your agent receives that as the delegation's result under
`[stopped by the user — engine summary follows]`, followed by the sub-agent's last words and
the line that lets your agent [continue it](configuration.md#delegated-sub-agents--what-one-may-spend). A
delegation still waiting for a slot is stopped before it starts: it runs nothing, and your agent
is told it was never started. The run's row then reads `stopped by you`, and a message you had
sent it that never landed is noted as `<name> was stopped by you before your message landed`.
On a run that is already over, `^x` does nothing, and the header drops the `^x stop` hint.
Inside the view of a run that is
still working the prompt box addresses **that sub-agent** — the box reads
`Message scout…` and `⏎` sends your message to the delegate, which picks it up between its
own steps, exactly as a message to the main agent is picked up between its — after the delegate's
own sub-agents still waiting for a slot have run, unless you send it with `ctrl+g`, which skips them. A run that has
already finished (or has not started yet) opens read-only and says so in the box. Nothing
else changes: the sub-agent keeps the tools, the mode and the confinement it was given, and
a message to it never widens any of that. When a reply asked for more delegations than
the server's width allowed ([several sub-agents at
once](configuration.md#the-servers-you-run-models-on)), the last result of that group
carries one extra line for the parent model — `[1 of this group's 3 delegations ran
after the others finished — the width is 2]` — saying the results did not all arrive at
once and what the width was; the delegations' own rows and run views are unchanged. `⌃l` is the
readline redraw: it forces a full repaint, which is the way back from a terminal that
has smeared or eaten part of the frame. It sends nothing, edits nothing and interrupts
nothing — the only thing it takes with it is a mouse drag-selection's highlight, which
every keypress drops. Releasing a drag-selection copies it — over the terminal's OSC 52
escape and through your system clipboard program — and inside tmux the copy also goes
through `tmux load-buffer -w`, which tmux forwards to your terminal's clipboard on its
default `set-clipboard external`, where it drops the escape; `set-clipboard off` blocks
that route too.

## The start-up session log

The routine notes a session starts with do not each take a line of the transcript. They gather
into one block below the start-up card, collapsed to its counted header —
`✦ Session log (3 notes) ▶`, `(1 note)` for one. The log holds the context files the session
loaded, Auto's disclosed fence residuals
([Auto mode's blast radius](configuration.md#auto-modes-blast-radius)), and the notes of the
first heartbeat against the server: the model profile it matched, the tools that profile adds or
removes, a model that always reasons, a model the server did not list but your config named. It
also holds the note explaining a `git refused` footer marker: a git refusal is routine. A
click on the header opens it, as does `⌥↑` into navigation mode and `⏎` on it; the `▶` turns `▼`
and every note is its own `· ` row beneath it, word for word. The fold is the log's own: it moves
no task card and saves nothing.

**A notice that needs you is never folded away.** Auto running unconfined, Auto degraded on a host
that cannot fence writes, a skipped MCP server, an MCP server whose tool list was cut short, a
config file other members of your `sessions.share-group` can read, an unreadable context file,
standing content over its Budget share, a colour-scheme warning, a rebind the server refused, a
profile roster that could not be applied, an unknown context window, an effort level the new model
dropped, the server going offline or coming back, every `sub-agents: …` routing notice, a server
fallback the display could not follow, and a choice that could not be saved to config.yaml keep
their own line, exactly as before. Which notices are loud and which routine is defined once, in
`internal/tui/noticekind.go`. A start with no routine note shows no log at all.

Each session boundary — launch, `/clear`, `/new`, a `/sessions` restore — opens a fresh log, and
it takes notes until the session's first Exchange starts: a prompt you send, `/continue`, a
workflow waking, `/compact`. A note that arrives after that prints as its own line, as it always
has. A `/model` pick, a `/server` move and a server fallback are news you asked for or need to
see, so their notes keep their own line even before the first prompt. The log is display-only:
it is never written into the session record, and a resumed session builds a fresh one. What
apogee prints on stderr at launch, and every `apogee headless` and `apogee daemon` line, are
unchanged.

## The status line — what a live run reports

The dark row just above the prompt box is the status line, and while the model works its left
slot answers one question: what is happening *right now*. It reads as an activity phrase and an
elapsed clock — `thinking · 4s`, and past a minute `thinking · 01:12s`. Seven phrases cover
everything a run does: **thinking** while a request is in flight or reasoning is arriving,
**responding** while the visible reply streams, the **tool's own label** while a call is open
(`reading`, `writing`, `searching`, `running` — the verb alone, since the tool-call block a line
above already names what it is working on), **retrying** when the turn is being re-streamed from
the top, **compacting** while `/compact` folds the conversation, **stopping** between the second
`esc` and the worker actually unwinding, and **working**, which belongs to delegations.

With delegations running the row is **theirs, not the parent's** — a parent sitting inside a
delegation is doing nothing of its own to report. Exactly one live delegate keeps its own phrase
under its own name: `repo-scout · reading`. Two or more merge into a single count,
`2 sub-agents · working`, because the row has space for one sentence and naming whichever
delegate spoke last only made it flicker. That merged clock counts from the **oldest** live
child, so the number you are reading never restarts when a sibling emits. Open a delegation's
run view and the row speaks for that one run again, as above.

After the clock comes the Exchange's total, `[total 03:15s]`: how long the whole run has gone
since your message went out — or, in [watch mode](sessions.md#watching-a-live-session), since
the watched session's message did, both clocks counting that session's own time. The activity
clock restarts whenever the work changes; the total keeps counting across every phrase,
delegation and run view until the run ends. It is the first thing the row drops when it is
tight, ahead of `quiet` and of any key hint on the right.

After the total comes the throughput readout, `· N tok/s`: the last completion's server-reported
token count over that turn's generation window, shown as a whole number. Below one token per
second it is hidden entirely — which is also how an unmeasurably short window reads. Such a
window is dominated by scheduling jitter rather than by generation, so it is shown as no reading
at all rather than as an invented one.

A run that goes silent for longer than `ui.stall-after` adds a `quiet` qualifier to whatever
phrase the row is holding; see [the effort dial](configuration.md#how-hard-a-model-thinks--effort).

Outside a run the row also speaks for a slow wait, so a slow box never looks frozen: a `/model`
load (`loading qwen3…`), `/unload-model` or `/stop-server`, a session still `connecting…` to a
server that has not answered yet, a `/sessions` resume (`loading session…`), a footer git action
(`git pull…`), a bare `/rename` (`naming this session…`) and an MCP dial (`reconnecting MCP…`)
each show the `ui.spinner` glyph turning beside the word and a clock counting from when the wait
began (`⠶ loading qwen3… · 01:04s`).

## Approving a call — how far an approval reaches

An ordinary gated call offers the same four rows — `Allow`, `Always allow this session`, `Deny` and
`Cancel` — and the decision keys behind them arm a moment after the prompt appears, exactly as the
keys above describe. Where a saved Allow rule could answer the call — a `terminal` line the rule
matcher can read, or a named MCP server — a fifth row, `Always in this project…` (`p`), sits above
`Deny`: it opens a line holding the suggested rule (`go test` for `go test ./...`) to edit, and `⏎`
saves it to the project's `.apogee/config.yaml` and allows the call (`esc` goes back to the menu);
for an MCP server it reads ``Always allow server `<alias>` in this project`` and saves the server at
once. A rule saved this way is adopted as it is written, so it answers the next matching call
without a prompt, and the transcript names it in place of your answer
(``approval allowed by project rule `go test`: terminal``); the
[Allow rules](configuration.md#commands-that-run-without-asking--allow) section of the configuration
page says what such a rule matches, and that allowing `go test` runs whatever the repository's
tests do. What that second row actually remembers is worth knowing before you press `s`
— and which prompts never offer it at all (the last paragraph of this section).

**The mouse answers it too, in two clicks.** A click on one of the rows moves the `❯` onto it,
the way `↑`/`↓` do; a **second** click on that same row takes it, the way `⏎` does. It is always two,
and the row a second click can take is the row *you* clicked onto — the `Allow` the prompt opens on
is never one press away from being granted, and the arming latch gates the deciding click exactly as
it gates `⏎` — on a question from the model as on an approval, and on the panes apogee raises
without being asked. The same two-click rule runs every other pane that asks you something: the `/sessions`
browser, the `/model` and `/server` pickers, a question from the model, and the `/` | `@` menu, where
the second click completes the token the way `⇥` does. A click **outside** one of these boxes never
answers or cancels it — that stays `esc`'s job. It closes the pickers and the browser, closes the `/`
menu, and leaves a question or an approval standing, so while one is up you can still click into the
prompt or drag a selection out of the transcript behind it.

**It is scoped to the call, not the tool.** apogee remembers the answer under the tool's name *plus a
digest of that call's arguments*, so it authorises the call you actually read and nothing wider:
allowing `npm test` leaves `npm run build` still asking. That is deliberate. Keying on the tool name
alone would let one answer stand for every later call of the same tool — an "always allow" on `terminal`
would pre-clear every shell command for the rest of the session — so the arguments are part of the
identity, and the price is a prompt you will sometimes answer twice for what looks like one tool.
One argument is left out of that digest: the `justification` a `terminal` call carries when the
model asks to run it outside Auto's fence (an
[escalation](configuration.md#one-call-may-leave-the-fence--escalation)). It is the model's prose
reason, not something that runs, so a session yes to an escalated call answers the same command,
`workdir` and timeout again whatever reason the model gives next time. The `unconfined` flag stays
in the key, so that yes clears the escalated call and nothing else.

**It is honoured across the whole sub-agent tree.** There is one such memory per agent tree, hanging
off the approver a parent and all its delegates share, so an allow granted inside a sub-agent clears
that same call for its parent and its siblings, and outlives the child that earned it. The memory
lives in the process and is never written to disk — it survives a `/clear`, but a session you resume
from the store starts with an empty memory of its own. The direction that costs you is always the
safe one: a prompt too many, never an unapproved call.

**An MCP grant is server-grain.** Approving one tool of an [MCP
server](configuration.md#external-mcp-servers--mcp-servers) clears its siblings on that same server
for the rest of the session — the server, not the tool and not the arguments, is the grain an
external tool surface is granted at. The pane discloses that on the frame, in its own words, wherever
it applies:

```
Note: "Always allow" covers every tool of MCP server "github" for this session
```

**A forced look offers no `Always allow`.** A prompt the [dangerous-action
guard](configuration.md#the-dangerous-action-guard) forced, a runtime demote, or a gate a Reaction
asked for is remembered nowhere — a yes authorises that one call — so the pane paints three rows,
`Allow`, `Deny` and `Cancel`, with no `s` behind them, and closes on one faint line under the menu:
`a forced look is asked every time`. The next call that trips the same rule asks again.

## Reading a tool's answer — diffs and near misses

Some tool blocks answer with a **diff**, and which ones do is a rule rather than a list: every block
whose tool recorded or printed the regions it changed paints one. That is the four writing tools —
`write_file`, `edit_existing_file`, `single_find_and_replace` and `multi_find_and_replace`, which
attach those regions as they apply the change — plus `view_diff` and `git_diff_range`, which cut
them out of the diff they printed. An overwrite or a fresh create through `write_file` therefore
reads exactly the way an edit does, and `view_diff` on a path that does not exist yet diffs against
empty, so the preview of a new file is every line added.

What `view_diff` hands the model opens with two header lines naming which side is which:
`--- current: <path>` (the path as the model passed it) and `+++ proposed: newContent`. Lines marked
`-` are the file's current content and lines marked `+` the proposed `newContent`, so a model that
swapped the two reads the swap in the output itself. A pair too large to diff gets a one-line
diffstat that names both sides the same way, and identical content still answers "No changes
detected" with no header. The header is for the model only: the block's own row already names the
file, so the diff body paints no row for it.

The same regions paint **two ways**. Given room they go side by side: before on the left with its
own line numbers, after on the right with its own. Below that room they stack instead, each region's
removed lines above its added ones in a single column. The information is identical — the same
lines, the same numbers, the same markers — and only the arrangement differs. The room is measured
per pane: the two panes appear when each one can still give the code about 40 columns after its
number gutter and its marker, which in practice means a terminal around 100 columns wide. The
question is asked again at every paint, of *this* body at *this* width — a diff deep in a long file
spends more of the row on its line numbers than a diff near the top of a short one — so two diffs on
the same screen can genuinely read differently, and widening or narrowing the terminal can flip a
block from one reading to the other under you. What never happens is a mixture: a body paints whole
in one reading or whole in the other, never half of each.

Removed rows wear `-` on a red band, added rows `+` on a turquoise band. Turquoise rather than green
is deliberate — paired with red it survives red-green-weak vision — and in any case the **marker is
what says which way a line went**, never the colour alone; the bands are there to find the change
quickly, not to carry it. In the side-by-side reading a line wider than its pane wraps onto further
rows rather than being clipped, so nothing is hidden off the right edge, and a continuation row
carries no number and no marker, which is how you tell it from a line of its own. The stacked
reading clips instead: a row is cut at 160 characters with a `…`, its number and marker kept. The full layout — the alignment of the two
sides, the `⋯` rule between regions that do not touch, the per-file headers a multi-file diff paints
— is specified in [`docs/layout/split-diff-layout.md`](../layout/split-diff-layout.md).

**How much a read returns.** A `read_file` call that names no end — no `end_line` and no
`max_lines` — comes back bounded: the first 400 lines, or the first 40 KiB of them, whichever runs
out first (always whole lines, never a line cut in the middle), and when that bound bit, the body
ends with a tail saying so and how to get the rest:

```
[showing lines 1-400 of 1180 — pass start_line/end_line for the rest]
```

The header names both the file's length and the lines that actually came back
(`[File: src/main.go, 1180 lines total, showing lines 1-400]`); the block's line count is the
latter, not the file's length. A `start_line` on its own is still open-ended and is bounded from where it starts, so
"the rest" is paged the same way; an explicit `end_line` or `max_lines` is honoured as written,
however large. Two ranges are refused rather than answered with nothing: an `end_line` before its
`start_line` (`read_file: end_line (2) is before start_line (3)`) and a `start_line` past the
file's last line (`read_file: start_line (500) is past the end of the file (120 lines)`). A
`locate` with no range does not return the whole file beneath its `Located …` line: the content
is the ten lines around each hit, windows that overlap merged, and a lone `…` line between windows
that do not meet — a term that occurs nowhere renders the bounded body as a plain read would. Those
windows are bounded the same way: as many as fit the 400-line / 40 KiB cap come back, in file
order and never cut in the middle, and when some were dropped the body ends with
`[showing the windows around 18 of 80 hits — pass start_line/end_line for the rest]`; a single
window that alone runs past the cap (hits every twenty lines or fewer merge into one) is cut like a
plain read, with the plain read's tail. The `Located …` line itself spells out the first 40 line
numbers and counts the rest (`… and 40 more`). A
file whose leading bytes hold a NUL — an executable, an archive, an image — is refused in one line
(`read_file: build/apogee is a binary file (10094249 bytes)`) rather than served as text; `grep`
walks past such a file on the same test. A PDF is the one exception: it is detected by its content
and returned as extracted text.

**A file at a revision reads the same way.** `git_show` reads one file as it was at a commit,
branch or tag — the committed version beside your edits, an older one, or a file a later commit
deleted — and renders it exactly as `read_file` would: the same header (`[File: README.md @ HEAD~1,
…]`), the same `start_line`/`end_line`/`max_lines`/`locate` arguments, the same 400-line default
bound and tail, and a one-line refusal of its own for a binary (`git_show: build/apogee at HEAD is
a binary file (10094249 bytes)`). A path that does not exist at that
revision is refused naming both (`git_show: cannot read docs/old.md at HEAD~5: …`). Its companions
in the read-only git set: `git_log` takes an optional `path` to list only the commits that touched
it, and `git_branch`'s list marks every remote-tracking branch ` (remote)`.

**A wide match row is clipped.** A `grep` hit on a minified bundle or a `.jsonl` record can sit on
a line thousands of characters wide, and the match is worth its neighbourhood, not the whole row:
a matched line wider than 512 characters comes back as the 512 characters around its first match,
with `…` marking each cut end, and the header counts what it clipped —
`[2 total matches in the workspace, showing 1-2 (1 rows clipped at 512 chars)]`. A line within the
bound is untouched, and `read_file` still serves the whole row. A search that hits the 1000-match
cap says how to get under it: its header ends `— narrow with include, exclude or path`.

**A search can name several paths, skip names and count instead of listing.** `grep` takes a
`paths` list beside the single `path` — `paths: ["src", "docs"]`, or an absolute path under a
read-only root alongside a workspace one — and searches them together: the header names each
(`[5 total matches in src, docs, showing 1-5]`), every row is prefixed with the path it came from
as it was spelled — once more than one target resolves; a `paths` list of one reads exactly as the
single form does — and a path that is refused refuses the call with the same wording the single
form gives. `exclude` is a comma-separated list of file-name or directory-name globs to skip
(`exclude: "*_test.go,vendor"`) on top of the directories a search never enters (`node_modules`,
`.git`, `dist`, `build`, `.next`, `coverage`, `__pycache__`); it narrows that one call and nothing
else. `include` stays a file-name filter, and a glob with a slash in it is refused rather than
silently matching nothing (`grep: include matches file names only — use paths or exclude for
directories`). `count_only: true` returns one `file:count` row per matching file and
`files_only: true` one path per matching file, both under a header that carries the match total
and the file count (`[12 total matches in src across 3 files, showing 1-3]`) — the page is counted
in files then, and `count_only` wins when both are set.

**A fetched page arrives as text.** `web_fetch` renders an HTML response — by its `Content-Type`,
or by its own doctype when the server sends none — as the page's readable text: `<script>`,
`<style>` and `<noscript>` bodies and comments are dropped, each paragraph, heading, list item and
table row is a line of its own, a `<pre>` keeps its lines and indentation, and every other tag
becomes a space. The status line and `Content-Type` header still come first. To see the markup
itself — to find a link's `href`, a form's fields, a meta tag — pass `raw: true`; a non-HTML body
(plain text, JSON, a raw file) is never touched either way.

**A near miss gets a suggestion.** When a tool is handed a path that is not there — the read tools
(`read_file`, `list_dir`, `grep`, `find_files`), the editing tools (`edit_existing_file`,
`single_find_and_replace`, `multi_find_and_replace`), a `copy_file` or `move_file` source,
`delete_file`, `diagnostics`, `present_document` or a `run_tests` path — the refusal does not stop
at saying so: it adds a `did you mean:` clause naming up to five entries of the named parent
directory whose names begin with the name that is missing. Matching ignores case, the suggestions
come back sorted, a directory carries a trailing `/`, several are joined with `; `, and each is
spelled onto the parent the call named, so one can be handed straight back as the next call —
`read_file` alone spells them onto the root it actually looked in, the symlink-resolved one, since
its refusal quotes the path it examined:

```
file not found: docs/manual/conf — did you mean: docs/manual/configuration.md
```

A refusal from the workspace fence — a path outside the roots apogee may read — never gains that
clause. A suggestion there would read as absence, as though the file were simply not present, and
hide the fact that the answer was *not allowed* rather than *not found*. A path under a shipped
mount (`shipped:…`) has no host directory to list, so a miss there keeps the bare refusal.

The same courtesy reaches a tool *name*: with the tool-call repair guard switched off, a call to
a tool that is not on the menu is answered `unknown tool "read_fil" — did you mean: read_file`
when a registered name begins with what was written or sits within three edits of it. Nothing is
re-routed; the model re-issues the call.

**An argument a tool does not take is named, not silently dropped.** A built-in tool called with an
argument its schema does not declare still runs, and its result ends with one line saying what was
ignored and what the tool takes —
`note: ignored unknown argument "line" — read_file takes path, start_line, end_line, max_lines, locate`
— so the model learns the argument had no effect. MCP tools validate their own arguments and get no
such line.

**A failed edit says nothing landed.** `single_find_and_replace` and `multi_find_and_replace` apply
their replacements atomically, and every refusal they give after reading the file — old text not
found, found more than once, a multi-edit that would push the file past the size cap — is prefixed
`no changes were written — `, so a failure at replacement #2 is never taken for a file that already
carries #1. `write_file` handed a directory answers `write_file: target is a directory: <path>`
rather than the filesystem's own rename error.

**`terminal` runs `sh`, not bash.** The command goes to the platform's POSIX shell — `dash` on
Debian and Ubuntu — so a bash-only construct (`${var//x/y}`, `<(cmd)`, `arr=(a b)`, `shopt`) fails
with the shell's own complaint, `Bad substitution` or `Syntax error: "(" unexpected`, and the failed
result gains one line above its exit code, `hint: the shell is sh, not bash`, so the model rewrites
the line rather than retrying it.

**How long a command may run.** `terminal` and `python_exec` stop a command after 120 seconds
unless the call names its own `timeout_seconds`. `run_tests` takes the same argument for the whole
run, and an absent or zero one means 900 seconds — room for a full suite with a cold build cache on
a slow single-board box. A longer request is honoured up to a ceiling of 3600 seconds and quietly
cut back to it beyond that, and a timed-out run names the budget it actually had (`FAIL (go test)
— timed out after 15m0s`). The git tools take no such argument: every git call they make — a read,
a write, or the staging `move_file` and `delete_file` do — is bounded only by a 10-minute backstop
that reaps a git that will never finish. A staging `git add` that times out or is cancelled says so
in the result, and names `.git/index.lock` when that file was left behind; apogee never deletes it,
so remove it yourself once no git process is running.

**Which files a command changed.** After every tool call that runs a program — `terminal`,
`python_exec`, `run_tests` and the rest — apogee compares `git status` before and after it, and when
workspace files changed the result ends with a line the model reads:
`[warning: this command changed workspace files: …]`, naming up to ten paths and `… and N more`
beyond them. A failed command gets the line too, since it may have written before it failed. It
works in every mode and only reports; outside a git repository, or when git errors, the check is
skipped for that call without a word. Each `git status` gets 30 seconds. When one does not answer
in time, the session says once `workspace-change check skipped: git status did not answer in 30 s`,
and after three such misses the check is off for the rest of the session, sub-agents included.

**Where `run_tests` runs.** `run_tests` picks its runner from the project markers (`go.mod`, then
`pytest.ini` or a pytest section in `pyproject.toml`, then a `package.json` test script) at its
`path` or the nearest directory above it, up to the workspace root — never below `path`, and a
file `path` starts the search at the file's directory. The runner runs from the directory holding
the marker and is handed `path` relative to it, so `path=checkouts/tool` with its own `go.mod`
runs `go test ./...` inside `checkouts/tool`, and a nested Go module is tested as itself rather than
from an outer root that cannot build it. A Go file `path` runs that file's package, so
`path=internal/foo/foo_test.go` runs `go test ./internal/foo`. A run off the root ends its condensed result with
``run `<command>` with terminal (workdir <dir>) for the full log``.

When no directory on the way up holds a marker, `run_tests` looks for JavaScript test files at
`path` itself (only there, never above or below it): files named `*.test.js`, `*.test.mjs` or
`*_test.js`, and the `.js` files in a `test/` directory. Finding any, it runs `node --test` from that
directory on exactly those files, with a filter passed as `--test-name-pattern`. A file `path` runs
only when that file is one of them. A marker still wins wherever it sits on the way up, and a
`package.json` there or above that names jest, vitest or mocha keeps node out, because those
suites need their own runner.

Python test files at `path` itself — `test_*.py` or `*_test.py`, again only there — run under
`pytest`, handed exactly those files, when `pytest` is on your PATH. Without it they run under the
standard library's unittest: `python3 -m unittest discover -s . -p 'test*.py'` (or `-p '*_test.py'`,
whichever naming the files use; one run each when both appear, and a file `path` is its own
pattern), on the first of `python3` and `python` that answers a version check — the same choice
`python_exec` makes. A filter is passed as `-k` to either. A unittest run that reports
`Ran 0 tests` is not a pass: the result says no tests were collected.

With neither markers nor test files, the refusal names each directory it searched, nearest first,
and sends the model to terminal. When it can see test files it will not run — a file `path` that
is not one of them, or a suite on jest, vitest or mocha — it names the terminal command for those
files instead, such as `npx jest a.test.js`.

**What the read tools may read.** The roots those tools accept are the workspace, the session's
scratch directory, the skill libraries, and — when `go` is on your PATH — the Go toolchain's own two
trees: `GOROOT` and the module cache (`GOMODCACHE`). apogee asks `go env` for the two once per
run, in the system's temp directory rather than your project and with `GOTOOLCHAIN=local`,
`GOWORK=off` and `GOFLAGS=-mod=readonly` pinned (so neither a `go.mod` asking for a newer
toolchain nor an exported `GOTOOLCHAIN` can make the question download one, and nothing it does
edits a `go.mod`) and off the start-up path, and lists whichever of them exist
on the orientation's `Read-only library roots:` line beside the skill folders — so a model asked
about a standard-library function or a dependency's source can `read_file`, `grep`, `list_dir`,
`find_files` or `copy_file` it rather than being refused the very trees its `go build` had just
read. Both are mounted read-only; nothing under them is writable through any tool. A `go env` that
has not answered after five minutes — a slow box's first start of the toolchain — is asked again, up
to three times in all; if none of them answers, apogee says once
`toolchain: go env did not answer in three attempts; GOROOT and GOMODCACHE are not readable this run`
(a transcript note in the TUI, a stderr line for `apogee headless`, the daemon and
`apogee probe context`, which waits for the answer and so can take up to fifteen minutes on such a
box). A missing or failing `go` says nothing: the two trees are simply not offered.

## Suggested skills

A library you cannot recall is a library you do not use, so apogee ranks your skills against the
message you are typing and names the skills that clearly fit, up to three, in **one row directly
above the input box**:

```
  ✦ skills: /grill-me · /code-audit · /handoff   tab to pick
```

At most three, each written as the `/id` that invokes it. The row appears as soon as the draft holds
enough words for the ranking to mean anything — one or two words get no row rather than a guess —
and it goes again the moment the draft no longer does.

The band is apogee talking to **you**, never to the model. The ranking runs here, over the catalog
apogee already loaded; no part of your library travels with a request, and a skill becomes prompt
text only when you put its `/id` in a message, exactly as before
([ADR 0061](../../.capcom/knowledge/decisions/adr-0061.md)). A message
sent with the row on screen is sent unchanged — the band never takes `⏎`.

**`⇥` picks one.** With the row showing and no `/` or `@` menu open, Tab opens the menu you already
know, filtered to exactly those skills, titled `suggested skills`, top match highlighted. `⏎` (or
`⇥` again) takes the highlighted row and **inserts** its `/id ` where the cursor stands, leaving the
rest of the draft untouched on both sides; `esc` closes the menu, and so does typing the next
character. With nothing suggested, Tab keeps whatever meaning it has today.

**Each skill is offered once.** The skills on the row when a message goes out — a plain send, or a
message staged while the model works — are spent for the rest of the session and are not suggested
again; one the draft already invokes is never suggested at all. `/clear` (or `/new`) starts a new
session and a clean slate. The band is `ui.skill-suggestions:`, on by default and switchable live
from `/settings` — see [Skill suggestions](configuration.md#the-terminal-ui--ui).
Off, the row never paints and Tab stays inert.

**What a skill author can steer.** The ranking reads a skill's id, display name, summary and its
optional `triggers:` — a top-level frontmatter list of the phrases the author expects in a prompt
this skill fits. A body is never read:

```yaml
triggers:
  - cut a release
  - publish to homebrew
```

A comma-separated string does the same (`triggers: cut a release, publish to homebrew`), and
`/skills` lists back what each skill declared under its row. Authoring advice is in
[configuration](configuration.md#the-terminal-ui--ui).

## `{{SKILL_DIR}}` in skill bodies

A skill's SKILL.md may write the literal token `{{SKILL_DIR}}` anywhere in its body; when
the skill is attached, apogee replaces every occurrence with the skill's **directory
address** — the folder holding the SKILL.md and the files bundled beside it. That lets a
skill's instructions name exact paths ("read `{{SKILL_DIR}}/prompts/recon.md`") instead of
asking the model to find the folder first. The expansion happens only when apogee knows the
skill's directory — a skill resolved without one keeps the token as written. Other hosts
leave the token literal too, so a skill meant to travel should not lean on it exclusively:
phrase the surrounding text so it still reads sensibly unexpanded.

For a skill on disk that address is the absolute path of its folder. For one apogee
[ships](configuration.md#skills-apogee-ships--use-shipped-skills) there is no folder on your
machine, so the address is `shipped:<id>` — `shipped:debugging/checklist.md` names a file
inside the binary. Both spellings work in `read_file`, `list_dir`, `grep`, `find_files` and as
the **source** of a `copy_file`, which is how you take a bundled file out into your project —
one file at a time: directories under a shipped mount are not supported as a `copy_file` source
(a folder on disk copies whole — recursively, up to 2000 files, journalled so `/undo` takes the
copy back as one step, and with `overwrite: true` merged into an existing destination, replacing
the files it already holds under the same names and leaving the rest; `/skills export` is the way
to take a whole shipped skill out).
Neither is writable: `shipped:` is refused by every write, and the skill folders on disk are
mounted read-only. To edit a shipped skill, take a copy of it first: `/skills export <id>` writes
the whole folder — SKILL.md and everything bundled beside it — to `~/.apogee/skills/<id>/`, and
from the next scan on that copy is what `/<id>` resolves to, since your library outranks the
shipped source. It never overwrites: if the folder is already there apogee says so and changes
nothing, so a copy you have been editing is safe.

## Undoing the agent's file writes — `/undo` and `/redo`

`/undo` takes back what the agent changed, **one exchange at a time** — one instruction
you gave, however many tool calls it took, sub-agents included. Bare `/undo` only
**previews**: it names the exchange and every file the revert would touch, at its full
resolved path, each marked *restore*, *delete* (the agent created it, so putting things
back means removing it) or *skip*; `/undo confirm` then applies exactly the step you just
read, and anything else leaves your files alone. Repeat it to walk further back. A file
you edited yourself after the agent wrote it is **skipped**, not overwritten — your edit
wins, the rest of the exchange is still put back, and the note says which files were left
and why.

**`/redo` puts back what an undo took away.** It is `/undo`'s mirror in every respect —
bare previews, `/redo confirm` applies it, and a file you have edited in between is
skipped the same way. The stack holds exactly what `/undo confirm` has taken back, and
the next exchange that actually changes a file clears it: a redo reaching across newer
work would lay an old tree over the work you just asked for.

**It covers the whole workspace, not just apogee's own writes.** Around every exchange
apogee images your workspace into a small object database of that session's own under
`<home>/snapshots/` — the apogee home being the one `--config` or `APOGEE_CONFIG` chooses
(default `~/.apogee`) — and the revert reaches every path those two images disagree on.
So a file a `terminal` command wrote, what a `python_exec` script left behind, the
working-tree changes a git checkout made and a write by an MCP server are all inside
`/undo`'s reach, alongside the writes apogee's own file tools make. Four kinds of change
are the residue: paths your workspace's own `.gitignore` excludes and anything else git's
own `add` will not take (a nested repository, a path a filter driver rewrites); a file over
64 MiB, which the image leaves out rather than copy — and a file that grows past 64 MiB, or
shrinks below it, during an exchange is not reverted either, since one of the two images
lacks it; a write outside the workspace that you approved, which stays covered only for the
run that made it; and everything that never was a file — a `terminal` command that dropped a
database table dropped it for real, and no revert here brings it back.

**A file over 64 MiB is named, once.** The image leaves out every regular file larger than
64 MiB — the same bound at which apogee's edit tools refuse a file — so a workspace holding a disk
image or a database dump costs the store nothing for it. The first time an image leaves a file
out, apogee says so in a note: `the undo snapshot leaves out 2 files over 64 MiB: data/dump.sql,
vm/disk.img`, the first five sorted and the rest counted (`and 3 more`). Each path is named once
per session, so the same files are not listed again before every write; a file that only crosses
the bound later is named when it does. `/undo` cannot put such a file back, unless a `delete_file`,
`move_file` or `copy_file` call removed or replaced it: those keep their own copy of what they
take away.

**It survives a relaunch.** The images and the small index beside them live on disk under
the session's own id, so a session you resume can still put back what an earlier process
wrote, and an unattended run can be reverted from a fresh process with [`apogee
undo`](headless.md). The store is keyed to the workspace it imaged: resume the same
session against a different tree and apogee loads none of it and says so.

**Without the store, undo is narrower — and says which.** With
[`undo-snapshots: false`](configuration.md#keeping-the-session-store-bounded--sessions),
or on a host with no `git` on its PATH, apogee keeps the record of its own file tools'
writes that it has always kept — this process's alone, held in memory — and `/undo` still
works on those. One write is left out of that record: when `write_file` overwrites a file over
64 MiB, it keeps no copy of the old content and its result says so — and since the store's image
leaves out a file that large too, `/undo` cannot put that file back with or without the store.
When there is nothing to take back it names the reason in the same breath,
so the narrower answer never reads as a broken one. If an image cannot be taken — a wedged or very
slow git — apogee warns once for that exchange and tries again at the next, rather than retrying
before every write.

**A slow image says so.** A file-changing tool call waits for the image taken before it runs.
When that image is still being taken after about two seconds — a delay before anything is said,
never a time limit — a note appears in the transcript: `taking the undo snapshot of the workspace —
esc twice stops the run`, then `undo snapshot taken (4.2s)` once it is done, so a large or slow
workspace reads as a snapshot in progress rather than a hung tool call. Stopping the run there
(`esc` twice) ends the wait and the call does not run; no undo error is reported for it. An image
cut short leaves git temporary files in the store, and apogee removes them rather than let them
pile up: the stopped image clears its own, the next image of that session clears any left before
it starts, and every start of apogee removes, from every session's store, any older than an hour
and a half.

The image that closes an exchange is taken when the exchange ends, and apogee waits for git as long
as the snapshot store allows — a slow box gets a slow snapshot, not a lost one. Cancelling the run
(`esc` twice) ends that wait, and closing an exchange you stopped waits at most two minutes for its
image. A closing image that does not complete says so in one line:
`undo: this Exchange's workspace snapshot did not complete — /undo covers only the edits apogee's file tools made: <cause>`
— and that exchange's `/undo` falls back to those edits.

Both verbs **run at idle** — typed while the model works, they queue and run once it has finished.

## Git actions — `/git` and the footer's git segment

In a git workspace the footer shows the branch and its counts — `main 5Δ 0↓ 4↑`: changed paths,
commits behind the upstream, commits ahead. **Click that segment, or run `/git`, for a picker of
git actions on the workspace**, titled `git actions — <branch>`:

| Action | Does |
|---|---|
| `fetch` | Updates the remote-tracking refs from the default remote |
| `pull` | Fetches, then fast-forwards the branch to its upstream (`--ff-only`) — a branch that has diverged is refused, never merged |
| `push` | Pushes the branch, never forced. A branch with no upstream is pushed to `origin` and set to track it; with no remote named `origin` it is refused, and the note names the remotes there are |
| `sync` | Pull, then push — it stops at the first failure |
| `switch branch` | Lists your local branches (the one you are on left out) in a second picker and checks out the one you choose; a tree with uncommitted changes is refused |
| `rebase onto upstream` | Asks first — `rebase` or `cancel`, opening on `cancel` — then rebases the branch onto its upstream as last fetched. A tree with uncommitted changes is refused, and a rebase that hits a conflict is aborted, leaving the branch and the tree as they were, with the note naming the conflicting files |

`pull`, `sync` and `rebase onto upstream` are listed only while the branch has an upstream. Type
to filter the list, as in every picker. Each action notes `git <verb>…` when it starts and its
result when it lands — `git pull: fast-forwarded 1 commit`, or `git push failed — ` followed by
git's own message — and the footer's counts are read again at once, so they show what it did.

**They are your own acts.** Like `/undo`, a git action runs outside the approval prompt and the
mode — choosing it is the approval — but through the same hardened git runner every other git apogee
runs goes through: it never prompts (an ssh key not in your agent, or a remote that wants a typed
password, fails with git's message in the note), and a repository apogee's git tools refuse — one
whose own config names a command to run — stays refused: the footer's git segment reads
`git refused` in the footer's error colour instead of the branch, the first time apogee sees the
refusal it notes the refusal sentence, which names the key, followed by `Move the key to your
global git config if you trust it.`, and `/git` (or a click on the marker) answers with that
sentence instead of opening the picker. Moving the key to your global git config (`git config --global …`, then
`git config --unset …` in the repository) lifts the refusal, since your global config is yours and
still applies. A repository whose own config names only a merge driver (`merge.<x>.driver`, such
as capcom's `capcom-log`) is not refused: apogee neutralises the driver on every git call, so the
segment and every action work, and only `rebase onto upstream` — the one action that runs a
content merge — is refused, with a note naming the key. Outside any git repository `/git` answers
`no git here — git actions need a workspace in a git repository apogee can act on`.
**Repository hooks never run** on these acts, so no `pre-push` runs on a push (a git-lfs upload
included), no `post-merge` on a pull and no `post-checkout` on a switch; when you rely on a hook,
run that git in a shell. A repository whose own config defines a hook (`hook.<name>.command`, git
2.54 and later) is refused like any other key above. Your global git config still applies,
including a hook it defines with `hook.<name>.command`. **The system git config
(`/etc/gitconfig`, or Git for Windows' own) is never read** — every call through that hardened
runner carries `GIT_CONFIG_NOSYSTEM=1` — so no system credential helper or any other system key
applies. The one exception is the line-ending keys `core.autocrlf`, `core.eol` and `core.safecrlf`:
apogee passes on the value git itself would use, system file included and your global or repository
value winning over it as usual, so a Windows checkout's line endings compare the way plain `git`
sees them. This covers apogee's own git calls, not a `git` command the model runs through `terminal`.

**They wait for a quiet moment, and the session waits for them.** The picker opens only while the
agent is idle: mid-run, or with an approval or a question waiting on you, the click and `/git`
answer `git actions wait for the Turn to end`. While an action runs, a message you send waits for it
to finish, a second action is refused with `git <verb> is still running`, and quitting waits for it
to land. A slow push or pull is bounded only by a generous backstop, never by a short deadline.
The git actions exist in the interactive TUI only — not in `apogee daemon` or `apogee headless`.

## The settings screen — `/settings`

`/settings` opens a **full-height pane** over your whole configuration: one row per setting,
in registry order — roughly the order the starter `config.yaml` documents them — and grouped under section headings,
each row showing the value **this run resolved** for it and where that value comes from —
`(default)`, `(global)` for `~/.apogee/config.yaml`, `(project)` for the project's
`.apogee/config.yaml`, or `(env)` / `(flag)` for an override — so a key that reads one way in the
file and another on screen explains itself. The mark follows the files: a save or reset from the
pane, or a save to either file that apogee reloads, moves it at once, while an `(env)` or `(flag)`
override keeps its mark for the whole run. Saving a key a project may set — the context files, the
project-skills switch, `tools.disabled`, `url-safety.deny-hosts` — asks **Save to: global / this
project** (`←/→` choose — `↑/↓`, `tab` and `shift+tab` swap it too — `⏎` save, `esc` back), opening on the file that supplies the key now; every
other key is written to the global file as before. The row then shows what the two files resolve
to together — a list saved to the project still carries the global entries, and a global save
under a project value notes `· saved to global; the project config outranks it`. A row the project
sets that the pane cannot write there points at it (`· set in the project config`). Two rows answer from the **running session**
instead of that resolution — `mode:` and `confine-to-workspace:` show what apogee is running
right now — and the rows are re-derived at every paint, not read once when the pane opens, so a
`shift+tab` or a `/confine off` is already on the row whenever the pane paints, and
the `mode:` list opens on the rung you are actually on. The conversation gives way
entirely while the pane is up, because some ninety keys are a screen to read rather
than a choice to scan: `↑/↓` move the `❯`, a fixed two-line `Description:` header above the
list says what the key under the cursor is for, and `esc` closes the pane and hands the
transcript back. Section labels stand in white above the rows they open, the row being typed
into is lit, and the mouse works where the keys do — a click selects a row, the wheel walks
the list one row per notch. The list scrolls under a window that follows the `❯`, the section
labels scrolling away with their rows, and a scroll bar runs down its right-hand edge while it
overflows (`ui.show-scrollbar`). It needs a quiet engine, so typed mid-run it queues and **opens at idle**.

**Type to filter.** Every letter you type narrows the list — there is no search key to press first,
and a paste does the same, folded onto one line. The filter shows on the pane's title row
(`Settings · filter: mode▌`) and matches the **key path** or its **section heading**, case-insensitively:
a heading match keeps its whole section, and a key's value, source mark and note are never matched.
The `❯` stays on its row while that row still matches, else it jumps to the first match, and `↑/↓`
walk only the matches. `backspace` trims the filter, `esc` closes the pane — filter and all — and a
filter that matches nothing says so (`no setting matches "zzz"`) with the legend down to
`⌫ trim · esc close`. The filter outlasts an edit: `⏎` on a filtered row opens its step, the keys
inside that step are the step's, and you come back to the same filtered list. It is the one filter
every pop-up that lists things keeps: the `/model`, `/server`, `/sub-agents-server`, `/effort`,
`/fork`, `/schedule` and mode pickers and the [`/sessions` browser](sessions.md) filter the same
way, each matching what its rows name — a model's id, a server's name, a fork point's prompt — and
never a mark or a measured figure beside it. A pane that asks a question with fixed answers
(`stop running workflows? (y/n)`, the start-up offers, the offer to adopt a proposed rule) does not
filter.

**Editing writes one key, when you ask.** `⏎` on a true/false row toggles it, `⏎` on a row
with a fixed set of values — such as `mode:`, `server:`, `ui.spinner:` or `cursor-shape:` — opens that list to pick from, `⏎` on a
string or a number opens a buffer on the row itself, and `⏎` on the inline system prompt
opens a multi-line field over the list, where `⏎` makes a new line, `ctrl+s` saves and `esc`
discards. A buffer is a real field: the arrow keys, `home`/`end` and word jumps move the
caret, and the mouse seats it and drags a selection exactly as it does in the prompt box —
`backspace` or `delete` over a selection removes the selected text and leaves the caret where it
began. Each committed edit is spliced straight into `~/.apogee/config.yaml` — or into the project's
`.apogee/config.yaml`, when you chose **this project** — your
comments, your layout and every other key untouched, the result re-parsed and compared
against the original before it replaces the file — and a top-level key that was still one of the
commented examples lands directly below it; a nested key joins the end of its block when the
block is there, and lands below the whole commented example block when it is not. A value the
key cannot hold is refused before anything is written, with the reason on the row and your text
still in the buffer. The file is written only on your own act — a pane edit, a verb that records
its choice such as `/server`, `/sub-agents-server` or `/color-scheme`, the click that folds or
opens the task-list card (`ui.task-list-open`) or a large Tools umbrella (`ui.tools-open`), a
side-panel pin or fold, a drag or double-click of the panel's separator, or a writing `/panel`
form — never on one you did not ask for.

**And what is saved is applied — to the session you are in.** The `⏎` that persists a key
also puts it into effect, so as a rule a setting does not wait for a restart: change `mode:`, `bypass:`, the
web-search endpoint, the presentation keys or the model profile and the next thing apogee does
uses it. The row keeps a ` *` after its value — `false *` — which says
*you changed this here, this session*; it is cleared only by a relaunch. A ` ~` in that same
place — `false ~` — says the other thing: *a save of the config file moved this key under this
session*, with no keypress here at all, and whichever of the two happened last is the one the row
wears. A save that moved anything also leaves one line in the transcript naming the keys it
applied (`config changed on disk — applied: ui.spinner, auto-title`), because the pane is very
likely not open when it happens; a re-read that found nothing changed says nothing. One pair
lands at a boundary the session crosses anyway rather than mid-conversation, and says so on
the row: the `context-files:` keys are part of the prefix every request is cached against, so they take
effect at the next `/clear` — `· applies at next clear`. A few keys are read only while apogee
starts — `ui.inspector`, `undo-snapshots`, `working-window`, `response-reserve`, the five
delegation bounds (`delegate-max-steps`, `delegate-fanout-rounds`, `delegate-max-depth`,
`delegate-max-tokens`, `delegate-timeout`), `stream-idle-timeout`, `re-stream-budget`, the two
headless run budgets (`headless-max-turns`, `headless-max-wall-time`), `sessions.max-age` and
`sessions.max-count` — so an edit there is written and takes effect at the
next start (the three workflow keys and `sub-agents-context` wait for it too, but their rows are read-only; the full list is
in [configuration.md](configuration.md)); the row's
`Description:` says so, and the value cell shows what was written. On a key an environment variable or
a flag is overriding, the edit still applies and is still written, and the row adds that the
override will win again the next time apogee starts — startup precedence is unchanged. If a
write lands but the live apply refuses it, the row says exactly that
(`saved — live apply failed: …`) rather than leaving you to guess which half happened.

**`backspace` unsets.** On a row you have set, `backspace` arms a reset — or, while a filter holds
text and `backspace` is trimming it, `delete` (`⌦`) does, which it also does with no filter — the hint
line asks for a confirming `⏎`, and what that sends **removes the key's line** from the file rather than
writing today's default into it — so the key goes back to following the built-in default
instead of being pinned to a copy of it. The default is applied on the same keypress, and the
row reports it with the same marker: `default *`. Neither key does anything on a row already at
its default, on a read-only row (such as one that points at `/confine` or opens your editor), or on
`server:`, whose line records a switch rather than a value — that one row's legend leaves the reset
out.

**What no row can write opens your editor.** `servers:`, `sub-agents-server:`, `mcp-servers:`,
`reactions:`, `system-prompt-models:`, `system-prompt-layers:`, `tools.enabled:` and the model
profile render as a summary with an `· ⏎ opens $EDITOR` pointer, and that is what `⏎` does — in the
editor the
[four-rung ladder](configuration.md) `editor:` heads, with the cursor on that key's line where the
editor takes a line argument. A **terminal** editor (`vi`, `vim`, `nvim`, `nano`, `pico`,
`emacs`, `micro`, `hx`, `kak`) has to own the terminal, so apogee suspends into it and re-reads
the file when it exits; a non-zero exit (`:cq`) discards that re-read. Anything else — a GUI
editor, your desktop's opener — is started **detached**: the pane stays up, nothing waits on the
window that opened somewhere else, and the row says `· opened in your editor`. Either way the
edit lands the same way, because what applies it is the file being **saved**, not the editor
exiting. Every key that changed is applied the way an in-pane edit is — a changed `mcp-servers:`
**reconnects server by server**: only the servers the edit adds or changes are dialled, in the
background, so the pane stays live and the row reads `· reconnecting MCP…` while they dial. Each
server's tools join at the next idle moment and its outcome arrives as a transcript note
(`mcp docs reconnected`); a server that will not come back keeps its old connection serving, and
the row reads `✗ saved — live apply failed: docs: …` if the pane is still open. A removed server's
tools are refused at once, and a round trip that changes nothing re-dials every server whose last
dial failed. A changed `model-profiles:` swaps the parser and re-composes the tool set under the bound model's
`tools:` roster. The jump is offered between runs only — mid-run the
row asks you to wait, while in-pane edits stay open. The confinement keys are the one pair that
goes nowhere near it: they carry `· use /confine`, because switching Auto's fence off asks for an
acknowledgement that belongs with [that verb](configuration.md#auto-modes-blast-radius). And the `server:` row
**moves the session** — the same switch `/server` performs, chosen from the same list, recorded
the same way. A hand edit of `server:` in the file does not: a re-read never moves that key, nor
`sub-agents-server:`, and the edit names where the next session starts
([configuration](configuration.md)).

**The seven [Floor guards](configuration.md) are ordinary rows.** They are not switches you arm —
they are on already — so each is an `on`/`off` row in the pane's **Session** section, edited in place
like any other boolean and applied to the running session: `tool-call-repair`, `tool-call-salvage`,
`tool-loop-breaker`, `empty-response-recovery`, `tool-use-enforcer`, `read-cache` and
`tool-result-cap`. The [`context-fill-notice`](configuration.md#context-fill-notice) row beside
them is the same kind of row — `on`/`off`, applied to the running session the moment you commit it
— but it is not a Floor guard and starts `off`. So do four of the five
[ship-off keys](configuration.md#the-ship-off-keys) after it: `git-tools-need-repo`,
`empty-retry-ladder`, `first-write-nudge` and `reasoning-off-after-stall`. The fifth,
`stable-system-message`, takes `auto`, `true` or `false` and starts at `auto`, which is on only while
the session's server is a local one.

**Allow rules have a section of their own.** Below `Model profiles` comes `Allow rules`, one row per
[Allow rule](configuration.md#commands-that-run-without-asking--allow) the session knows — the rules
in force first, then the project's proposed and rejected ones — keyed by list and text
(`terminal: go test`), with where the rule stands as its value (`live` for one of your global rules,
`adopted`, `proposed`, `rejected`) and the file it came from as its source mark. `⏎` on a proposed or
rejected rule adopts it; `backspace` (or `⌦`) arms the rule's removal from the file that holds it and `⏎`
confirms (`⏎ confirm remove · esc cancel`). While
[`builtin-allow-rules`](configuration.md#commands-that-run-without-asking--allow) is on, the rules in
force end with apogee's built-in rule, ``built-in rule `git fetch` ``, valued `built-in`, marked
`(default)` and pointing at `switch in Tools`, the section that holds the key: it is in no file, so
`⏎`, `backspace` and `⌦` do nothing on it — the key's own row is where you switch it off, and the rule's row then
leaves the section. A session with no rule to list — none of its own, and the built-in one switched
off — shows no such section. Rules
the project proposes are also asked about on their own, at start-up and from a shell with
`apogee project adopt` — see [A project's own config](configuration.md#a-projects-own-config--apogeeconfigyaml).

**A project's MCP servers and reactions are rows under their keys.** Each `mcp-servers:` and
`reactions:` entry the Project config states gets a read-only row right below the `mcp-servers` or
`reactions` row — `mcp-servers: wiki`, `reactions: fmt` — marked `(project)`, with where it stands
as its value (`adopted`, `proposed` or `rejected`) and `set in the project config` beside it, since
what an entry runs is edited in that file and never from the pane. A proposed row's description
says what changed since you adopted it, when something did. `⏎` on a proposed or rejected entry
adopts it; `backspace` (or `⌦`) on a proposed one arms its rejection and `⏎` confirms
(`⏎ confirm reject · esc cancel`). Either answer is recorded exactly as the adoption pane records
it, so an adopted server connects and an adopted reaction arms at once, and the rows follow every
answer and every save to the Project config or the adoption record — this session's or another
terminal's — without a restart.
