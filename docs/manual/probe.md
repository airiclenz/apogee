# apogee probe — diagnose confinement, config, model and terminal

This page covers the `apogee probe` family: the host report (confinement and Auto eligibility,
roots, endpoint reachability), `probe model`'s capability battery, `probe terminal`, `probe
config`, `probe context`'s Turn-1 context cost, and the hidden `--tui-trace` / `--tui-diag` flags
for rendering bug reports.

## What Auto can do on this machine — `apogee probe`

`apogee probe` answers "what would Auto do on this machine?" without running an agent.
It reads `config.yaml` and the `APOGEE_*` environment exactly as a session would, and
reports the OS/arch, the confinement backend and what it can *actually* enforce here,
the Auto verdict, the effective `confine-to-workspace` after any host acknowledgement,
the workspace root and config home, and whether the configured endpoint answers
(`<api-prefix>/models` — `/v1/models` unless the entry sets
[`api-prefix:`](configuration.md#the-servers-you-run-models-on) — plus llama.cpp's `/props`,
never under the prefix, on the `openai` wire; an entry with `wire: anthropic` is asked only
`<api-prefix>/models`, under that wire's own headers, and the
`/props` line says so). It is free, offline and **read-only** — no
model is called, no starter config is seeded, nothing is written. `apogee probe host`
is the same report under a named child, for scripts. Both take `--endpoint`, `--workspace`
and `--config`, so the report can describe a server, a tree or a home other than the ones the
current directory and `~/.apogee` would give.

```console
$ apogee probe
apogee probe — host report
  (no agent runs, no model is called, nothing is written)

host
  os/arch:       windows/arm64
  ...
confinement (ADR 0012)
  backend:       token (fs-write: available · network: unavailable)
  auto:          eligible — the backend can fence terminal commands, so auto runs them confined
```

The `backend:` line gains a third field where a fence is real but incomplete —
`landlock (fs-write: available · network: unavailable · unfenced: truncate(2), connect(2) AF_UNIX)`
— naming each access the backend knows it cannot cover on this host, comma-separated when there
is more than one. On Linux one of them is truncation on a kernel
older than 6.2 (landlock ABI 1–2: Ubuntu 22.04, Debian 12, RHEL 9), where a confined command
cannot create or write outside the workspace but can still *empty* a file that is already there.
Every Linux and macOS backend that fences writes names `connect(2) AF_UNIX`, and seatbelt
`mach-lookup` beside it: a confined command can still reach a same-user service that runs
commands for it outside the box, so both are write-class and Auto names them at startup
([ADR 0112](../../.capcom/knowledge/decisions/adr-0112.md)). bwrap, and landlock from ABI 9,
close the user runtime directory and the docker and podman sockets, but other unix sockets stay
reachable, so the token stays; [Auto mode's blast radius](configuration.md#auto-modes-blast-radius)
says what each backend closes. One more belongs to network **deny**: a landlock backend below
ABI 10 that can claim it still discloses `connect(2) UDP` — datagram egress its network rights
leave open, so it is named rather than implied away. From ABI 10 a deny box refuses UDP sends
and binds as well, and the token is gone.
Auto stays eligible; the field exists so the report never claims a fence it does not have.
Where fs-write is `unavailable`, a backend that knows why appends a ` · why: <reason>` field
instead — `namespace (fs-write: unavailable · network: unavailable · why: bwrap not found in /usr/bin, /bin, /usr/local/bin or /run/current-system/sw/bin)` —
naming the host fact that stands between you and a confined Auto. bwrap is only ever taken
from those four system directories; one found only on `PATH` is never run and reads
`why: bwrap at <path> is outside the trusted system directories`.

## Test a model's tool calling — `apogee probe model`

`apogee probe model` is the other half, and it is deliberately an **explicit act**
rather than something the bare noun triggers, because it costs live model calls *and*
writes. It runs a three-part capability battery — a native tool call, JSON/structured
output, and a multi-step tool chain, plus one extra request when the native call did not
arrive (see how the tool-call format is picked, below) — then prints what it observed, an ordinal
capability tier, and the `model-profiles:` entry the findings suggest — keyed by the
model it probed, and paste-ready as YAML
(your `config.yaml` is never edited). It also records a **behavioral fingerprint**: the
model keeps its advertised name — probing never renames it, so `model-profiles:` overrides
keyed on that name keep matching — and the signature it observed is stored so the next
`probe model` of the same server and model can compare against it; a signature that differs
reports that the model behind the label changed since the earlier record's date. The signature
hashes the *set* of top candidate tokens, not their order, so two near-tied tokens swapping rank
is not reported as a changed model. A record an earlier build wrote under another record schema
or capability battery version (the battery is v2 today) is skipped with a warning that names the
re-run, never compared. That
comparison is all the record buys — nothing reads it at startup and it switches nothing on.
`--no-save` runs the whole battery and records nothing; when the battery completed, the
record's path is printed either way, so deleting that file undoes it. A battery that did not
complete derives no identity, records nothing and prints no path — its `record` block reads
`written: no — an incomplete battery derives no identity to record`. It takes `--endpoint`, `--model`,
`--timeout` and `--config` as well, so you can point the battery at a server and a model this host has
never been configured for — with no `--model` the server is asked which one it is
serving. `--timeout` bounds ONE attempt at a battery call — not the command, and not the call,
since a timed-out attempt is retried and the wait before the call itself gives up is that figure
times the attempt budget. It defaults to five minutes, which one short exchange ordinarily costs a
30B-class model quantised onto a CPU; raise it on a slower box (`--timeout 10m`). There is no
unbounded setting: `--timeout 0`, like any negative value, keeps the five-minute default.

**How the suggested `tool-call-format:` is picked.** The probe suggests a format only when the
battery saw that format carry the model's call, and a `tool-call format` line in the report says
which case applied:

- **A native call arrived.** The suggestion is `native`, and no line is printed.
- **The model wrote its call as JSON in the reply text.** The suggestion is `native`: the
  tool-call salvage guard runs such a call, and it runs only under `native`.
- **Anything else** costs **one extra request**: the native question again, with no tools on the
  wire and the `markdown-fenced` format taught in the system message, the way a session under that
  format would teach it. If the reply parses to a call to the probe's tool, the suggestion is
  `markdown-fenced`. If it does not, the suggestion is `native` and the line says no listed format
  parses this model's call, quoting the call the model wrote in the native probe (on one line, cut
  at 120 characters). If the extra request itself fails, the suggestion is `native` and the line
  quotes the call the same way.
- **The native probe never completed.** No format was tested and no extra request is sent; the
  suggestion is `native` and the line says so.

The extra request is not a capability: it never moves the tier, the fingerprint or the record.
The probe never suggests `custom-regex`, and never writes a `tool-call-pattern:` or a
`tool-call-example:` for you — the quoted call is the material you write both from (see
[model profiles](configuration.md#model-profiles--model-profiles)). The pattern's `args` group must
capture JSON arguments, so a call written any other way — `probe_echo(text="apogee")` — is never
converted for you.

Both `apogee probe` and `apogee probe model` resolve the entry's API key before
they look at the server, and a source that refuses — an `api-key-cmd:` that fails, an
`api-key-env:` naming a variable that is not set — fails the command with that source's own
message rather than probing unauthenticated: *unreachable* would be the wrong finding.

## Measure your terminal — `apogee probe terminal`

`apogee probe terminal` is the third subject, and it is free like the host report. It
**measures** the terminal instead of trusting it: it writes real escape sequences to your
terminal and reads the answers back, then prints what it found — how it answers about
synchronized output and grapheme clustering (modes 2026 and 2027), how many cells it
really advances for an emoji or a combining sequence with that mode off and on, where its
tab stops are and whether a tab erases what it passes over, what happens when a glyph
lands in the last column (a pending wrap or an immediate one), and the capabilities it
actually has beside the ones apogee's renderer assumes from `TERM`. A section whose answer
disagrees with what was assumed is marked `MISMATCH` and
sets the exit status, so the report can be checked by a script and not only read. It needs
a real terminal on both stdin and stdout — a redirect or a pipe leaves nobody to answer —
and it calls no model and writes nothing.

```console
$ apogee probe terminal
apogee probe terminal — measured, not assumed
  (nothing is written; the screen is restored)

  size:          120 columns × 30 rows
  TERM:          (unset)
  ...
last-column wrap
    step                    cursor (CPR)  console API  deferred wrap would be
    wrote the final column  6,120         6,120        6,120 (pending)
    wrote one more          7,2           7,2          7,2
  OK — the terminal holds a pending wrap at the last column — the semantics the renderer emits against
```

## Show the resolved config — `apogee probe config`

`apogee probe config` is the fourth subject, free like the host report: it answers "what do the
config files say?" — `config.yaml` with the Project config of the current directory's Project
root (`<root>/.apogee/config.yaml`, see [configuration](configuration.md)) layered over it, and
nothing else: the values it reports take in none of the flags, `APOGEE_*` variables and host
acknowledgement that `apogee probe` layers on top — save `APOGEE_CONFIG`, which names the config home to read when `--config` is not
given, as it does for every command. It reads the files the way a **live reload** reads them (the re-read a saved
file triggers), never the way startup does, so it never migrates or rewrites a file it
describes. The report has three sections: `notices` lists everything a startup would announce
about the files, each once — an unknown key it ignored, spelled exactly as the startup notice
spells it, a global-only key the project file may not set, a project file it had to skip, an
`unconfined-hosts` entry it skips — or `(none)`; `migration` says whether
the global file is still written in a retired shape (the old top-level
`endpoint:`/`api-key:`/`host-alias:`/`model:` keys, or a `hooks:` block) that a startup would
fold for you, quoting the same refusal a live reload gives; and `resolved` lists every key of the
configuration at the value the two files resolve it to — the project file's value for a key it
may set, the global file's own value where it states one, the built-in default where neither
does — spelled the way the files spell it and in the order the starter file presents them. A
structured block reads as a summary (`servers: 2 servers`), so no `api-key` ever reaches the
report. When the global file awaits migration the `resolved` section is replaced by `(start
apogee once to migrate the file, then re-run)`. It takes `--config` only — or, without it, the
home `APOGEE_CONFIG` names; the Project root is the directory you run it in. Anything else a
startup would refuse fails the command with startup's own sentence — a malformed global file, a
value a key rejects, a `sessions:` age that is not a length of time, a `servers:` entry with no
endpoint, a `sessions:` share group this machine lacks. A project file
that cannot be read at all is a notice, and the report then reads the global file alone. A
config that names no startup server is not refused: an interactive session starts on it and asks
which server to use, so the report resolves it as usual.

```console
$ apogee probe config
apogee probe — config report
  (nothing is written; the files are read the way a live reload reads them)

notices
  apogee: config /home/me/.apogee/config.yaml: unknown key "auto-compct" at line 12 is ignored

migration
  (none)

resolved
  servers:                 1 server
  server:                  local
  mode:                    ask-before
  ...
```

## What apogee sends the model first — `apogee probe context`

`apogee probe context` is the fifth subject, free like the host report by default: it answers
"what does apogee itself put in front of the model at Turn 1?" — the
[**Context cost**](../../.capcom/knowledge/glossary/glossary-context/context-cost.md)
([ADR 0079](../../.capcom/knowledge/decisions/adr-0079.md)). It
composes the configuration a session on this host would start with, under the mode the session
would start in (`--mode` picks another — the mode matters, since Plan filters the tool menu and
adds a bullet to the orientation), constructs an idle agent from it and reads what that agent
would send before your first message: one row per piece — the system prompt, the orientation
block, the workspace context files when the tree has any, the tool menu (or the tool-instruction
block on a profile without native tool calling) — with its bytes and its tokens, and a total. The
bytes are exact; the tokens are an **estimate** through the default chars-per-token ratio, which
is why every token figure is spelled with a `~` and the header names the ratio. Nothing is sent
and nothing is written. The total is the same number a headless run in the same mode reports on
`run_finished.context_cost` — the probe reads the engine's own report off an agent built the way
`apogee headless` builds one, so the two cannot disagree. It takes `--endpoint`, `--model`,
`--mode`, `--workspace` and `--config`.

```console
$ apogee probe context
Context cost — what apogee puts in front of the model at Turn 1 (mode ask-before; estimate, ~4.0 chars/token)
  prompt              2,457 B   ~615
  orientation           658 B   ~165
  tool menu          23,850 B  ~5963
  total              26,965 B  ~6742
```

`--live` is the paid side of the same report, and like `probe model` it is an explicit act
([ADR 0021](../../.capcom/knowledge/decisions/adr-0021.md)): it sends **one** fixed one-word request
(`Reply with the single word OK.`, the reply capped at 8 tokens) to the configured endpoint and
adds a `measured` column — the server's own `prompt_tokens` for that Turn 1, with the share it
answered from its prefix cache in brackets when it reported one — while the estimate rows are
re-rendered through the ratio that measurement calibrated, which the header then labels
`calibrated`. It says so on stderr before the call, and it still writes nothing. Advise and shape
Reactions add their directives only once a request is in flight, so an idle estimate cannot see
them: with none armed the table ends on the total row; with one or more armed the offline report
adds a line saying so, and `--live` sends **twice** — as configured, then under
[Bypass](configuration.md#environment-overrides) (`--bypass`: advise and shape Reactions of user or
bench origin off) — and prints both counts as `as configured` and `bypass` columns, with the line `Reactions add N tokens
at Turn 1` stating their difference. Of your own `advise:` entries, one on `session-started` or
`pre-request` answers before Turn 1 is sent: `--live` runs a `session-started` one at the session
boundary and a `pre-request` one on the request, as a session would, and their fences ride the
`as configured` request; one on `post-tool-result`, `file-changed`, `compaction-finished` or
`post-response` fires later and adds nothing there. On a stock install nothing is armed, so
`--live` costs one request.

## Reports strip terminal control characters

All five reports are printed with terminal control characters and bidi overrides removed: a
server you are probing *because* you distrust it — a terminal that answers the measurement
with escape sequences, or a config file whose text the report quotes — must not be able to
repaint the diagnostic that judges it.

## Record a rendering bug — `--tui-trace` and `--tui-diag`

**When a frame comes out wrong**, two hidden flags on `apogee` itself —
they sit on the root command, not on `apogee probe` — record the evidence a rendering bug is
argued from — `--tui-trace <file>` writes the exact bytes the renderer emitted, one quoted
string per write, so a corrupted frame can be replayed rather than only described, and
`--tui-diag <file>` writes what the terminal told apogee about itself: the environment the
renderer read, the width method it started on, the window size, the colour profile,
every mode report the terminal sent, the kind of each mouse event it delivered
(`mouse-kind`: `press`, `motion`, `release`, `wheel`), every re-assertion of mouse
tracking apogee sent after a tool child (`mouse-reassert`, a running count) and, while
`ui.pointer-shapes` is on, whether the terminal answered apogee's OSC 22 pointer-shape query
(`pointer-probe`: `supported`, `unsupported (answered …)` with the answer it gave, or
`unsupported (no answer before DA1)`) — each written
once and again only when it changes, so the file stays short enough to paste into a bug
report. A terminal that stopped reporting the mouse shows as `mouse-kind: press` with no
`motion` or `release` line ever following it.
Both default off and cost nothing unless you name a file, both work on every OS, and
neither appears in `--help`: they are for a bug report, not for a session. `⌃l` is the
in-session counterpart — it forces a full repaint and is usually all a smeared frame needs.

