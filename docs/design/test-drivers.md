# Test drivers

**Date:** 2026-08-27 · **Status:** ✅ **Current** — the kit is built (its plan was archived as completed)
and this document is kept in step with it as the kit grows · **Owner ADR:**
[ADR 0062](../../.capcom/knowledge/decisions/adr-0062.md) ("test drivers are Drivers") ·
**Realised by:** `docs/plans/archived/2026-08-27 - 02 - test-drivers-kit-plan.md`

> **How to read this file.** It is the practical counterpart to ADR 0062: the ADR says *why* the
> kit exists and what it may not do, this document says *how to use it*. If you are about to write
> a test — or about to write a numbered human step — start at
> [Which driver observes which claim](#which-driver-observes-which-claim).

## Why

Before this kit, a claim about apogee's screen had no assertion form. The TUI had no driver, so
tests reached `tui.Model` with a `fakeEngine` and proved the reducer rather than the program;
every upstream was a hand-rolled `httptest` closure, so streaming, tool calls, usage and failure
modes were re-invented per test; and claims about wording or shape had no observer at all. The
result was a release checklist with 19 of 25 items marked manual — most of them mechanical claims
that only *looked* subjective because nothing could look at them.

The kit closes that gap with three packages and one rule. `internal/stubllm` is the single scripted
upstream, `internal/tuitest` drives the real composition and reconstructs what the terminal shows,
and `internal/judge` renders binding verdicts on the judgment halves. The rule is ADR 0062's: a
test step may be **manual** only where the table below says no driver observes its claim.

## stubllm

`internal/stubllm` is the ONE scripted upstream apogee's tests talk to (ADR 0062). A test names
the replies it wants as a `Script` and gets an HTTP server that plays them back on either of the
wires apogee speaks (see [Wires](#wires)) through the shapes a real endpoint uses — on the
chat-completions wire, SSE content deltas, a reasoning channel in either of its two wire
spellings, two-fragment tool calls, a terminal usage object with the cached-prompt breakdown,
plain HTTP failures, and a stall. The package imports nothing of apogee's: the code under test
reaches it through `internal/provider` exactly as it reaches a real server.

```go
server := stubllm.New(t, stubllm.Script{
	Model: "stub-model",
	Turns: []stubllm.Turn{
		{ToolCalls: []stubllm.ToolCall{{Name: "list_dir", Arguments: `{"path":"."}`}}},
		{When: &stubllm.Match{ToolResult: "list_dir"}, Text: "There are three files."},
	},
})
// server.URL is what provider.NewClient — or apogee's own `servers:` config — is pointed at.
```

`stubllm.New(t, script, opts...)` starts the server on a loopback port and closes it on
`t.Cleanup`; `stubllm.Serve(ctx, addr, script, opts...)` is the same server for a binary (see
[`cmd/stubllm`](#the-binary-cmdstubllm)); `stubllm.InProcess(t, script, opts...)` is the same
server on no port at all — its `Handler()` served over a pipe by `Transport()`, which a test
hands the real provider client as `provider.WithHTTPClient(&http.Client{Transport:
server.Transport()})`. That is how `internal/agent`'s engine tests play a Script: one decoder,
the same bytes a listening stub would send, and no loopback socket per fake. Options: `WithRequestLog(bool)` (on by default), `WithAPIKey(key)` (401s a
request carrying neither `Authorization: Bearer key` nor `x-api-key: key`), `WithLatency(d)`
(time-to-first-token for every reply).

### Wires

One `Script`, two routes. `POST /v1/chat/completions` is the OpenAI chat-completions wire and
`POST /v1/messages` the Anthropic Messages wire — the two `internal/provider` codecs a server
entry's `wire:` key selects (ADR 0078). Each route decodes its own request shape into the same
neutral `Request` the log records and the matcher reads, so a `when:` block, a capture and a
`LastMessage` assertion are written once: on the Messages route the top-level `system` lands as
a leading role-`system` message, a `tool_result` block as a role-`tool` message carrying its
`tool_use_id`, a `tool_use` block as a `ToolCall`, and `output_config.effort` on
`Effort.OutputEffort`. The log's `Wire` member (`"openai"` / `"anthropic"`) says which route a
request arrived on. Each route then renders the Turn it took in its own reply shape — on the
Messages wire, `message_start`, one `content_block_start`/`delta`/`stop` run per channel
(thinking, text, one `tool_use` per call with `input_json_delta` fragments) — or, for a `blocks`
turn, one run per scripted block in the scripted interleaved order (a signed `thinking` block's
`thinking_delta` fragments then one `signature_delta`, a `redacted_thinking` block whole on its
start), `message_delta`
with the mapped `stop_reason` (`end_turn` / `tool_use` / `max_tokens`) and `message_stop`; a
whole message on the non-streamed path; the `{"type":"error","error":{…}}` body for an
`error` turn, its scripted code rendered as the API's class slug (the default 502 is
`overloaded_error`, so it stays retryable); a `cut` kills the connection where `message_delta`
would go. `GET /v1/models` serves discovery for both, in the list shape of the wire that asked
(see [Discovery](#discovery)); `GET /props` serves llama.cpp's launch facts on both. The recorder
(`stubllm record`) stays a chat-completions proxy.

### The script format

A `Script` is a model id, what the server advertises to the discovery probes (the optional
`discovery:` block — see [Discovery](#discovery)) and an ordered list of `Turn`s. The Go structs
carry `yaml:"…"` tags, so a fixture on disk and a `Script` built in a test are one format;
`stubllm.Load(path)` / `stubllm.Parse(data)` read it and `stubllm.Marshal` writes it. Parsing is
strict — an unknown key is an error, because a misspelled `chunk_rune:` would otherwise stream
with the default chunking and the test would pass for the wrong reason.

```yaml
model: stub-model
discovery:
  models:
    - id: stub-model
      context_length: 32768
  props:
    n_ctx: 8192
    total_slots: 2
turns:
  - reasoning: "The user wants the file list."
    tool_calls:
      - name: list_dir
        arguments: '{"path":"."}'
  - when:
      tool_result: list_dir
    text: "There are three files: a.txt, b.txt and c.txt."
    chunk_runes: 3
    token_delay: 1ms
    usage: {prompt: 812, completion: 14, cached: 640}
  - repeat: true
    http: {status: 503, body: "upstream busy"}
```

That script is loaded and parsed by `internal/stubllm/script_test.go`, so it cannot rot away from
the format it documents.

### Discovery

Before its first completion apogee probes a server twice — `GET /v1/models` for the model list
and the active model, then llama.cpp's `GET /props` for the runtime window, the slot count and
the chat template's thinking-effort tell (`internal/provider/discovery.go`). The `discovery:`
block scripts what those probes see, so a test about what apogee makes of a server's
self-description — a window, a fan-out width, an effort dial, a server that is still loading —
scripts the upstream like every other test instead of a handler of its own (ADR 0062).

- `models:` — the list `/v1/models` advertises. Each entry carries exactly the members the client
  reads: `id`, `name`, `display_name`, `context_length`, `n_ctx_train` and the per-model
  `reasoning:` object (`supported_efforts`, `default_effort`, `mandatory`), OpenRouter's shape,
  whose keys — not its presence — are the effort tell (ADR 0060, amendment of 2026-11-02): naming
  `supported_efforts` or `default_effort` scripts OpenRouter's dial, and `reasoning: {}` scripts an
  object that tells nothing, so the `/props` template decides. Rendered in the OpenAI list
  shape (`{object: list, data: [{id, object: model, name, context_length, meta: {n_ctx_train},
  reasoning}]}`), or — when the probe carries the `anthropic-version` header every Messages
  client sends — in the Messages list shape (`{data: [{type: model, id, display_name}], has_more:
  false}`), so one Script serves both wires. Empty means the one entry the Script's `model:` names,
  which is what every fixture written before the block existed advertised.
- `props:` — `n_ctx`, `total_slots`, `chat_template`, served on `GET /props` as
  `{default_generation_settings: {n_ctx}, total_slots, chat_template}`; all three are written even
  when zero, as a real llama.cpp writes them. Absent, `/props` 404s — what every server that is
  not llama.cpp answers, and what the client tolerates.
- `status:` and `body:` — answer `GET /v1/models` with that status and body instead of the list:
  the 503 a loading server gives, the 401 a wrong key gets. `status:` is an HTTP status, so a
  value below 100 is a parse error.
- `hang: true` — hold `GET /v1/models` until the client gives up, writing nothing; refused beside
  `status:`. The probe is logged before it blocks (see [The request log](#the-request-log)).
- `until: <label>` — end that `status:` or `hang:` failure when the test calls
  `server.Release("<label>")` (the same gates as [`await:`](#turn-kinds)): the failure answers
  while the gate is shut, the list answers from then on, and a probe held when the gate opens is
  freed into the list. It is the server that finishes loading its model on its own address, with
  no gap where nothing listens (`TestE2ELoadingServerHoldsSend`). Refused without `status:` or
  `hang:`.

A Script with a non-zero `discovery:` block may carry no `turns:` at all — a discovery-only
fixture drives a probe, never a completion — while a Script that scripts nothing is still refused
with "a script needs at least one turn". The heartbeat Monitor's tests (`internal/heartbeat`) and
`apogee probe`'s discovery and report tests (`internal/probe`) are written this way: the window, the
slot count, the effort tell and a 429 are all a `Discovery{…}` block, a keyed server is
`WithAPIKey`, a dead box is `Close()` before the beat, and what the probe was sent under is read
from `Probes()`. The one hand-rolled
discovery handler that stays is `internal/provider/discovery_test.go` — the parser's own wire
contract, which has to see payload bytes the stub would never write.

```yaml
discovery:
  models:
    - id: qwen3-30b
      n_ctx_train: 40960
      reasoning: {supported_efforts: [low, medium, high], default_effort: medium}
  props: {n_ctx: 32768, total_slots: 4, chat_template: "{% if enable_thinking %}…"}
```

### Turn kinds

A Turn is **exactly one** kind — a completion, `http` or `hang`. Setting two is a validation
error; setting none is the **empty-reply** turn — the thing a real model produces when it
abandons a reply mid-flight, and the only way to script it. A completion is `text` (or `chunks`),
`tool_calls`, or both together: a model that narrates before it calls a tool streams its content
deltas first and the call's head/tail fragments after them, ending on `tool_calls`, and one turn
scripts that shape.

| Key | What it plays |
| --- | --- |
| `text` | assistant content, streamed in `chunk_runes` (default 4) rune deltas with `token_delay` between them |
| `chunks` | the content with its stream boundaries placed BY HAND — one delta per element, in order; set instead of `text` and `chunk_runes`, no element empty. For a test about what happens AT a boundary (a `<think>` tag in a delta of its own). `reasoning_chunks` is the same for the thinking channel |
| `tool_calls` | one or more calls, each split into the id-bearing head and an argument tail real servers send; with `text` on the same turn, streamed after the content |
| `blocks` | the reply as Messages content blocks in the exact order given — `{type: thinking, thinking, signature}` (signature required), `{type: redacted_thinking, data}`, `{type: text, text}`, `{type: tool_use, id, name, arguments}` — interleaved however the test needs (text, thinking, text; text after a call), whole and streamed, a `tool_use` block ending the reply on `tool_use`. Set instead of `text`, `chunks`, `reasoning`, `reasoning_chunks` and `tool_calls`, and with no captures. Only the anthropic route renders it; the chat-completions route ignores it. A `cut` on such a turn streams every block and kills in the terminator's place |
| `http` | a raw HTTP reply — `status` (required), `body`, `location`, `content_type` — and not one SSE event |
| `hang` | stalls for the duration, then answers as the empty-reply turn does; a cancelled request context releases it at once |
| *(none of the above)* | the empty-reply turn |
| `cut: {after_runes: N}` | *terminator* — streams the reasoning and the first N runes of the `text`, then KILLS the TCP connection without a terminal chunk, so the client reads `io.ErrUnexpectedEOF` (never a handler return, whose clean EOF the provider would commit as a finished reply); N at or past the end of the text streams every delta, tool-call fragments included, and kills in the terminator's place |
| `error: {code, message}` | *terminator* — streams the leading deltas, then an in-band `{"error": {"code": N, "message": "..."}}` object on the 200 response in the terminator's place (then `[DONE]`); `code` defaults to 502, the retryable class; on the non-streamed path the object is a member of the JSON body |

`cut` and `error` are **terminators, not kinds**: each rides a completion or empty turn and only
changes how its stream ends, so the one-kind rule above is untouched. A turn sets at most one of
them; either with `http` or `hang` — which never start a stream — is a parse error, as is `usage` or
`finish_reason` on such a turn, which never reaches the terminator that would carry them. A
non-streamed `cut` turn kills the connection after the 200 header, before any body.

`reasoning` (the thinking channel, streamed before the content) and `usage` accompany a
completion turn; they are refused on an `http` or `hang` turn, which never reach the
completion shape at all. `reasoning_field` names the WIRE SPELLING that channel goes out in —
either `reasoning_content`, which is what llama.cpp, vLLM and LM Studio send and what an unset key
means, or the bare `reasoning` that Ollama and OpenRouter send for the very same channel. Exactly
one of the two reaches the wire, so a turn that does not set it streams the bytes it always did;
any other value, and the key on a turn with no `reasoning` or on an `http` or `hang` turn, is a
parse error naming the key. It exists because apogee has to decode both spellings, and a decoder
is only proven by a server that writes both. `usage.cached` reaches the wire as `prompt_tokens_details.cached_tokens`
**only above zero** — an absent breakdown means "this server does not report caching" while a
present zero means "nothing was cached", and both shapes have to be scriptable.
`finish_reason` defaults to `stop`, or to `tool_calls` when the turn emits any.

`await: <label>` withholds a turn's reply until the test calls `server.Release("<label>")`. It is
how a fixture states an ORDER when apogee has **two requests in flight at once** — a delegation's
child and the out-of-band call that names it, say — where a test that asserts what the first
answer changed is otherwise a coin toss. The gate is opened by the test rather than by another
turn on purpose: what such a test waits for is apogee having ACTED on the earlier answer (a frame
that has painted it, an Event that has been folded), and a server can only see when it wrote the
bytes, not when the client was done with them. So the release point is an assertion the test can
already make — `drv.WaitText(…)`, or an Event observed on the run's own sink — and the ordering
stops being a matter of who wins.

It holds the ANSWER, never the request: every request is matched and logged as it arrives, and
only the reply waits. `Release` is idempotent and may be called before the held request arrives.
A gate nobody opens fails the held request with a 500 naming the label after ten seconds, rather
than hanging the suite.

### Matching

A request takes **the first unconsumed turn whose `when:` matches it**, and failing that **the
next unconsumed turn with no `when:` at all**. Ordered turns are therefore the script's spine —
request 1 takes turn 0, request 2 takes turn 1 — while a `when:` turn is an interrupt that jumps
the queue for the requests it recognises, which is what lets a fixture answer a sub-agent without
knowing where in the run its question lands. `repeat: true` keeps a turn available forever: it is
never consumed.

A `when:` block sets `last_message` (a regexp over the text of the request's last message,
whatever its role), `tool_result` (a tool NAME — resolved by following the last message's
`tool_call_id` back to the assistant turn that issued the call, because the wire shape of a tool
result carries no name), `system` (a regexp over the request's system messages, concatenated in
wire order exactly as a `from: system` capture reads them), or any combination, in which case
every member set must match. A `when:` that sets none is refused: an always-true matcher is an
ordered turn written the confusing way.

`system` is the discriminator for a request whose distinguishing mark is the directive the engine
announced on it rather than anything in the conversation. A request sent with an EMPTY tool menu
is the case that needs it: the provider renders such a request with `hasTools=false`, which
degrades the preceding tool result to a plain `user` message, so `tool_result` cannot match it at
all and `last_message` sees text identical to the round before.

**The stub is strict.** A request no turn answers is an HTTP 500 (`stubllm: no turn for request
N`) and a logged entry with `Unmatched` set — never a plausible improvised reply. A silent
fallback would turn the most interesting failure a driver test can surface, "the agent asked
something the test did not anticipate", into a green run.

### Captures

A turn can echo text the request itself carried. `captures:` is a list of `{name, from, pattern}`,
and every `{{name}}` in that turn's `text` and in each of its `tool_calls[].arguments` is replaced
by what the capture lifted out of the request the turn answers.

```yaml
model: stub-model
turns:
  - captures:
      - {name: scratch, from: system, pattern: 'scratch directory[^\n]*?(/\S+)'}
    tool_calls:
      - name: terminal
        arguments: '{"command":"mkdir -p {{scratch}}/tmp && echo ok"}'
```

This is how a fixture scripts **"the model uses exactly what it was told"**: the path in the tool
call is the one apogee announced on that very request — an orientation line, a skill header's
`files:` path — rather than one the fixture guessed and would silently stop testing the day the
announcement changed. `from: system` reads the request's system messages' text concatenated in
wire order with a newline; `from: last_message` reads the same text `when.last_message` matches.
The value is group 1 of the pattern's first match.

The value lands raw in `text` and `chunks`, but JSON-string-escaped in `tool_calls[].arguments`,
because those are JSON: a Windows path's `C:\Users\…` or a captured `"` would otherwise make the
call malformed. So a placeholder in `arguments` sits **inside** a JSON string, as in the example
above — never as a bare JSON value.

Captures are strict, for the reason the rest of the stub is — a fixture that quietly substituted
nothing would send `mkdir -p /tmp` and fail far from the missing announcement that caused it:

- a `pattern` that does not compile, or that has anything other than **exactly one** capture
  group, is a parse error;
- a `{{name}}` naming no capture on the same turn is a parse error, so there is no way to put a
  literal `{{x}}` on the wire;
- two captures with one name on a turn is a parse error, and `captures` on an `http` or `hang`
  turn is refused as `reasoning` is;
- a capture that matches nothing in the request is an HTTP 500 (`stubllm: capture <name>
  unmatched for request N`) and a logged entry with `Unmatched` set — and the turn is **not**
  spent, so it still answers the next request.

The recorder never writes captures: a recorded fixture is a transcript of what a real server
said, while a capture is something a test author adds.

### The request log

Every served request lands in the log, which is the stub's half of an assertion: what the agent
actually sent, in order, and which turn answered it.

- `server.Requests() []Request` — `N`, `Wire`, `Model`, `Messages`, `Tools`, `Stream`,
  `Sampling`, `Effort`, `Body`, `Unmatched`, `TurnIndex`, `At`. `Sampling` is the `max_tokens` and
  `temperature` the body carried (nil where it carried none); `Effort` is the thinking-effort
  key it carried, in whichever dialect the provider spoke — `chat_template_kwargs`, `reasoning`,
  `reasoning_effort` or the Messages wire's `output_config.effort`, recorded verbatim — so a
  test about "what did the engine ask the sampler for" reads the log instead of a fake that
  captured the request before the client shaped it. `Body` is the request body exactly as it
  arrived, on either wire — the witness for keys no decoded member names, such as a server
  entry's `request-extra:` passthrough (ADR 0085) merged over the body.
- `server.Probes() []Probe` — the discovery GETs (`/v1/models`, `/props`), each with its `Path`,
  the `Header`s it carried and `At`. They are logged apart from completions: `Requests()`, its
  numbering and `LastMessage` stay about what the agent asked the model, so a test counting a
  run's requests never sees discovery among them, while a test about discovery reads the headers
  apogee probed under (the key, the `anthropic-version`) and sees a `hang: true` probe arrive
  while it is still held.
- `server.LastMessage(n)` — the text of request *n*'s last message; the shortest way to assert
  what was asked.
- `server.Unmatched()` — the requests the script did not anticipate.
- `server.AssertConsumed(t)` — fails when a non-repeat turn never played, which is how a run that
  stopped early is caught by a test that would otherwise only look at the final frame.

### The binary: `cmd/stubllm`

`internal/stubllm` is a library; `cmd/stubllm` is the thin binary around it, for the things a
human does at a command line: serve or record a script fixture, and replay or capture a cassette
(see [Cassettes](#cassettes-replay-and-capture)). `make stubllm` builds it to `./stubllm` — it is a dev tool, so
`make dist` never ships it and `make build` never mentions it.

```console
$ stubllm serve --script cmd/apogee/testdata/stubllm/example.yaml --listen 127.0.0.1:8080
listening http://127.0.0.1:8080
```

`serve` plays a fixture at a real address until it is interrupted (Ctrl-C exits 0), so a fixture can
be driven by hand — `apogee --endpoint http://127.0.0.1:8080` — or by a shell test. The
`listening <url>` line is the contract: it is printed once the listener is up, which is what makes
`--listen 127.0.0.1:0` usable, because an ephemeral port has no other way of being found. A bad
command line exits **2** with the usage text; a run that started and failed — an unreadable script,
a taken port — exits **1** with just the error. The `listening <url>` line — like `recording …` and
`capturing …` — is printed on **stderr** (cobra's `cmd.Printf` falls back to stderr, and the binary
sets no output writer), so a script that waits for it reads stderr, not stdout; the photon demo rig
waits on the fixed port instead (`ready: {tcp: true}` on 18181) (2026-10-17,
docs/plans/archived/2026-10-17 - 01 - photon-adoption-prep-plan.md).

Keeping that exit-code split is a matter of where a check runs: `runE` marks every error returned
from a command's body as a run failure (exit 1), so a usage check the tool makes itself — parsing a
flag's value, a rule between flags, an environment default — belongs in `PreRunE`, which exits 2
like Cobra's own flag errors. Cobra checks required flags only after `PreRunE`, so a `PreRunE` calls
`cmd.ValidateRequiredFlags()` first, or a missing flag is reported as the empty value it leaves;
`cmd/sessionexpect`, built on the same shape, does both (2026-10-17, docs/plans/archived/2026-10-17
- 01 - photon-adoption-prep-plan.md).

### Recording a fixture

A fixture is something you **capture**, not something you write. `record` stands between a client
and a real server, forwards `/v1/*` verbatim — plus llama.cpp's `/props`, the one path off `/v1/`
it lets through, because apogee probes it — and writes everything it saw as a Script. One header
is not forwarded: the client's `Accept-Encoding` is dropped, so the proxy's own transport asks for
gzip and decodes the reply itself — a compressing upstream records exactly as an uncompressed one:

```console
$ stubllm record --upstream http://127.0.0.1:1111 --out smoke.yaml
listening http://127.0.0.1:41234
recording http://127.0.0.1:1111 -> smoke.yaml
$ apogee --endpoint http://127.0.0.1:41234        # in another terminal: drive the run you want
^C                                                 # back here: the fixture is written on the way out
```

Every other request header is forwarded as the client sent it, `Authorization` and `x-api-key` included, so recording a hosted model needs the client to carry its key — and the key reaches that upstream. It never reaches the fixture: a Script keeps no request headers. What the fixture does keep is the upstream URL in its header comment, each request's last message (regexp-quoted) as its turn's `when:` matcher, and an error reply's body verbatim, so read a capture of a real session for prompt content before committing it. (Learned 2026-10-08; source: `docs/handoffs/archived/2026-10-08 - 01 - deepseek capture and next-work queue.md`.)

Each completed `/v1/chat/completions` request becomes one turn, carrying what the reply actually
did: the content and reasoning deltas re-joined — with `reasoning_field` set when the channel
arrived in the bare `reasoning` spelling, so the fixture replays as the server wrote it — the
tool-call fragments reassembled into whole
calls, the `usage` object including `cached_tokens`, the measured pacing (the **median** gap
between deltas as `token_delay`, the median delta size as `chunk_runes`), and a non-2xx reply as
an `http` turn. A non-streamed reply is recorded as a text turn with no `token_delay` — there were
no chunks to space out. `model` is taken from the first request. Every turn gets a `when:`
matcher over that request's last message, regexp-quoted, so the fixture answers the same question
in the same way even when a replayed run reorders its requests. What the upstream answered the
two discovery probes with lands in the `discovery:` block — a 200 from `/v1/models` as `models:`,
any other status as `status:`/`body:`, a 200 from `/props` as `props:` (a 404 leaves it unset) —
so the replay advertises what the recorded server did.

The medians are the point: they make one recording reproduce the server's *behaviour* rather than
one run's jitter. A recorded delay is rounded to 10 µs, because `token_delay: 10.37ms` reads as a
decision and `token_delay: 10.372413ms` reads as a mistake.

Closing the recorder waits for the replies still in flight, and that wait is load-bearing. A
streaming client stops at the `[DONE]` event and hands control straight back to its caller, while
the proxy is still one `Read` short of the EOF that files the turn — so a fixture written the
instant the last client returned would be short its last turn, with nothing in the file to say so.
`Close` holds until every begun request has filed or given up, with a two-second backstop for a
request whose reply is never coming.

A streamed `data:` event the recorder cannot decode is left out of the turn — the fixture can only
replay what it read — and said so rather than dropped silently: when the fixture is written, each
turn that lost events gets one line on stderr, `turn N: K undecodable stream events dropped`, where
`N` is the turn's 1-based place in the fixture. A clean recording prints nothing, and the fixture
itself carries no trace of the loss.

A reply the upstream drops mid-stream is recorded as the fault it was: when a 2xx body ends on an error that is neither EOF nor a cancel and no `[DONE]` arrived, the turn is written as `cut: {after_runes: N}` — the content runes that did arrive — with no `usage` or `finish_reason`, which a cut never carries. A reply that reached `[DONE]`, or that the client stopped reading or cancelled, is recorded clean (2026-10-14, docs/plans/archived/2026-10-14 - 01 - architecture-review-defects-plan.md).

Two fixtures in `cmd/apogee/testdata/stubllm/` are hand-written anyway, and say so at the top of the
file: one documents the format (`example.yaml`), and `cached-usage.yaml` reports a prefix-cache
share the recorder can only capture from a server that has prefix caching switched on. Re-record it
with `stubllm record` the day such a server is at hand — the numbers in it are what the T-06 test's
expectations are computed from, so a re-recording is a fixture change and a test change together.

Recording is always an explicit human act at a command line, never something a `go test` run does
(ADR 0062): a test that silently re-records its own fixture cannot fail. A recording a real server
answered in a shape the format refuses — content alongside tool calls, say — is still written and
then reported as an error naming the turn, because a fixture a human can fix by hand beats a
deleted one.

**Where fixtures live.** Under `cmd/apogee/testdata/stubllm/`, named `<server>-<what>.yaml` — the
server they were recorded from and the run they pin, e.g. `qwen3-smoke.yaml`. The one exception is
`example.yaml`, the hand-written worked example of the format that this document shows and that
`cmd/stubllm`'s own test serves.

### Cassettes: replay and capture

A **cassette** is the other recording format: where a script fixture re-renders a server's
behaviour, a cassette keeps a live model's raw reply bytes and their arrival offsets, filed under a
key naming the conversation the request carried (`internal/stubllm/capture.go` documents the key).
It is what the demo rig plays apogee's hero session from, so the replayed clip is the captured
model, pacing included. Two subcommands drive it:

```console
$ stubllm capture --upstream https://openrouter.ai/api --key-env OPENROUTER_API_KEY --out hero.cassette
listening http://127.0.0.1:41234
capturing https://openrouter.ai/api -> hero.cassette
^C                                                 # after the session: written on the way out
cassette: hero.cassette
$ stubllm replay --cassette hero.cassette --listen 127.0.0.1:18181
listening http://127.0.0.1:18181
```

`capture` proxies `/v1/*` (and `/props`) to `--upstream`, adding the key held in the variable
`--key-env` names — a keyless capture records a cassette of 401s, so a `--key-env` naming an unset
or empty variable is refused, and an empty `--key-env` sends none. It writes the cassette to `--out`
when it is interrupted (SIGINT or SIGTERM), and `--out`'s directory is checked before the port
opens, so a session run against a live model is never lost to an unwritable path. `replay` serves a
cassette at the captured pace until it is interrupted; a request the cassette holds no exchange for
is answered HTTP 500 naming its key, so a replayed session that drifted from the captured one stops
where it drifted. Both print `listening <url>` once bound, default to `--listen 127.0.0.1:0`, and
keep `serve`'s exit codes: **2** for a bad command line, **1** for a run that started and failed.

A cassette is never hand-written: its keys are a digest only the recorder computes, so a
hand-keyed exchange is refused at replay. A test that needs one captures it first.

## tuitest

`internal/tuitest` is the driver kit: it launches the terminal UI, types into it, and answers the
question every "manual" checklist step was really asking — *what did the terminal show?*

### Frame

The answer is a `Frame`: one immutable snapshot of a terminal, reconstructed by a real VT emulator
(`github.com/charmbracelet/x/vt`, pinned at pseudo-version
`v0.0.0-20260823001701-96af6d2cb5f6` because it holds this repo's exact `x/ansi v0.11.7`). Both
drivers — in-process and PTY — feed their bytes to the same emulator and get the same `Frame` type
back, so an assertion means the same thing whichever one produced it (ADR 0062).

One behaviour of that emulator is ours rather than its. `Screen` clamps the margins a program asks
for — DECSTBM, DECSLRM — to the size the buffer actually has. A resize is the one moment the
renderer is behind the terminal: the frame still on the wire carries the scroll region of the size
it was laid out for, `x/vt` applies that bottom margin without clamping it, and the next delete-line
then indexes past the end of a buffer that has already shrunk, panicking whichever goroutine was
painting. `Screen` registers its own CSI handlers ahead of `x/vt`'s, lowers an out-of-range margin
in place and lets the real handler apply it — the margin a real terminal would have given — so
`Screen.Resize` is safe over its whole input range, a height shrink under live output included.

```go
scr := tuitest.NewScreen(100, 30)   // the terminal the renderer paints into
defer scr.Close()                   // stops the answer pump; CheckLeaks counts it
_, _ = scr.Write(rendererBytes)

f := scr.Snapshot()
f.String()          // the whole picture, plain, trailing spaces trimmed
f.Row(3)            // one row
f.Find("Deny")      // the COLUMN and row of some text, or ok=false
f.PromptBox()       // the input box's content rows (borders excluded), or ok=false — the LOWEST
                    // `╭…╰` pair, so a pop-up or the palette sharing the glyph above it is skipped
f.Cell(12, 3).Width // how many columns that grapheme occupies — the emulator's answer
f.StyleRuns(3)      // the row split into maximal spans sharing one Style
f.Cursor()          // where the caret is
```

**Cells, not strings.** A `Frame` is a grid of `Cell{Style, Rune, Width}`, and every accessor above
is derived from it. That is the whole reason the emulator is in the loop: a claim about the screen
is a claim about *columns*, and a Go string does not have columns. `len("世界")` is 6, its rune count
is 2, and the terminal gives it 4 — only the last number can settle whether a box drawn beside it
lines up (T-20). The same goes for colour: `View()` returns a string with SGR sequences in it, and
asking whether the error tone is red by searching for `\x1b[31m` proves only that the renderer
*emitted* something. `StyleRuns` reports what the terminal *ended up showing*, in spans with real
bounds, after every reset, overwrite and re-paint in between.

`Style` carries the two colours and the three attributes apogee's scheme actually uses (bold,
faint, reverse). Colours compare by resolved RGBA (`tuitest.SameColor`), so an indexed colour and
the literal it resolves to are one style — a renderer may spell a colour either way and no test
should care. A nil colour is "the terminal's own default", which is a real value: leaving the
foreground alone and painting it grey are different decisions.

`Screen` also counts what it was told to do: `BytesWritten()` and `FullRepaints()` (writes carrying
a full-screen erase or a cursor-home) are the T-24 flicker proxy, and `Quiet(d)` is the settle rule
— no bytes for `d` — that a test waits on before pinning a frame. `Answers()` is the other
direction: a renderer asks the terminal questions (DA1, DECRQM for mode 2027, DSR/CPR) and the
emulator answers them, which a driver pumps back into the program's input. That pump is not
optional — an undrained answer blocks the emulator mid-write and with it the program painting into
it — so `Screen` drains it always and `Close()` is what stops the drain.

**A terminal that measures in graphemes.** By default the emulator answers the mode-2027 (Unicode
core) query with "not recognized", which is the honest answer for a terminal that has not been told
otherwise — and it leaves apogee's width authority on `ansi.WcWidth` for the whole run
(`internal/tui/width.go`). A test about wide-rune layout has to move it, and the way to move it is
the way any program moves it: write `\x1b[?2027h` into the `Screen` before the launch.

```go
drv := tuitest.NewDriver(t, size)
_, _ = drv.Screen().Write([]byte("\x1b[?2027h")) // a Ghostty, not an Apple Terminal
```

Two things follow, and a width test needs both: the emulator measures graphemes the way it measures
them, and it answers bubbletea's start-up DECRQM with "set", which moves the *painter* — and with it
apogee's authority — onto `ansi.GraphemeWidth`. Pass `--tui-diag` and the run says so in its own log
(`mode 2027: 1 (set)`, `width-method: grapheme`); `TestE2EWidthSurvivesAColourSchemeSwitch` asserts
those two lines before it asserts anything about columns, because on a terminal that never answered
the query the layout cannot move and a green test would mean nothing. The checklist says the same
thing to a human (T-20's preconditions: on such a terminal, record step 5 as *not covered* rather
than as a pass).

### Waiting

A driver test never sleeps. `WaitFor(t, cond, opts...)` polls at 20 ms against `DefaultTimeout` —
`testtime.Budget(60 * time.Second)`, generous on purpose, since a wait returns the instant its
condition holds and only a failure ever spends it — and,
when it gives up, prints the last frame *plain and styled*, so a colour bug is visible in the
failure output rather than only in a rerun. `WaitText`, `WaitGone` and `WaitQuiet` are the
shorthands almost every test uses. Options: `On(screen)` (which screen to print — pass it),
`Within(d)`, `Awaiting("the approval pane")`. Set `TUITEST_ARTIFACTS=<dir>` and a failure also
writes `<dir>/<test name>.{txt,ansi}`, for a CI run nobody is watching live.

**Every duration in a test says what it is** (`internal/testtime`, the whole module's tests, not
only this kit's). A *budget* — a deadline, or a wait that ends on a condition — is written
`testtime.Budget(d)`, which multiplies it by `APOGEE_TEST_TIME_SCALE` (default 1;
`APOGEE_TEST_SLOW=1` sets it to 2 unless it is set explicitly), because a loaded or throttled box
needs more of it and a healthy run spends only what it needs. A *semantic* duration — pacing, a
"nothing happens within" window, a timeout meant to expire, a fixture's age — is written
`testtime.Fixed(d)` and never scales, because its length is the claim. A poll outside this kit's
waits is `testtime.Eventually(t, budget, cond, what)`, or `testtime.Expiry(budget)` where running
out is an answer rather than a failure; neither scales its argument, so the value passed is
already a `Budget` or `Fixed` one (`DefaultTimeout`, say) and a budget is scaled exactly once,
where it is written. `TestNoFixedTimingInTests` (`internal/testtime/guard_test.go`) enforces it:
it parses every `_test.go` file, and this kit's non-test files, and fails on a timed call
(`time.Sleep`, `time.After`, `context.WithTimeout`, `Within`, `Eventually`, …) whose duration is a
raw literal, and on a hand-rolled wall-clock deadline loop. The exception is marked at the call
site with `Fixed`, never in an allowlist in the guard.

Four cases the rule meets in practice. An elapsed-time bound that checks a wait returned early stays
raw: `elapsed > 1500*time.Millisecond` inside a 2000 ms window
(`internal/tools/console_read_test.go`) would pass the very window it guards if it were scaled, and
the guard does not judge comparisons, only timed calls. A duration fed to a virtual-time fake stays
raw too: `cmd/release`'s `testTagTimeout` and `testPollPause` drive a counting sleep, and scaling
them would turn the pinned "after 30s" into "after 1m0s" under `APOGEE_TEST_SLOW=1`. A count
multiplying a duration is a literal like any other, so the guard flags
`Within(2*seatBeat + DefaultTimeout)`; the multiple goes inside the wrapper,
`Within(testtime.Fixed(2*seatBeat) + DefaultTimeout)`. A production constant is wrapped where the
test uses it (`testtime.Budget(titleRequestTimeout)`), and the production code stays as it is.
(2026-10-12, source: docs/plans/archived/2026-10-12 - 02 - test-suite-stability-plan.md, NOTES at
:185, :253, :345 and Regression guard at :426.)

**`WaitQuiet` is for "the frame has settled", before a capture — never for readiness.** A quiet
screen is not a ready program: a pane whose keys arm paints nothing, a turn's save lands after its
last frame, and a screen that has not answered a key yet has been quiet since before the key was
sent. Readiness waits on its own signal: the paint the key caused (`WaitText` on what it was
supposed to produce, or the byte counter moving), the cursor answers a pane arms on
(`WaitCursorAnswers(PaneArmAnswers)`), the idle prompt, or the backend state the next assertion
reads (the session record, a file on disk). `WaitQuiet(settled)` stays only where a golden or a
whole-frame read is about to pin the picture, and only after a content wait — a screen that has
not started painting yet is quiet too. In `cmd/apogee`'s e2e tests these signals have house helpers in `e2e_approval_test.go`: `awaitArmed` before a key that answers a pane, `waitIdle` for the idle prompt, and `awaitRecorded` for text reaching the session record. Wait on one before `Quit()`: a quit while a turn is busy cancels the turn, and an idle prompt does not yet mean the record is written, because the idle save is a Cmd queued behind the turn's last frame (`saveAtIdle`). Use `waitIdle` when only idleness matters, and `awaitRecorded` when the test reads the record afterwards. (2026-10-12, source: docs/plans/archived/2026-10-12 - 02 - test-suite-stability-plan.md :496, :502, :517; docs/plans/archived/2026-10-13 - 00 - open-bugs-sweep-plan.md:88.)

`CheckLeaks(t)` is the other guard: called FIRST in a driver test, it fails the test if a goroutine
from `internal/tui`, bubbletea, `internal/tuitest`, `internal/filewatch`, `internal/heartbeat` or
`internal/reactions` is still running when `leakGrace` (`DefaultTimeout` itself, scale and all, and
generous for the same reason) runs out after it ends. Only goroutines the test itself started:
the call labels the test goroutine with a per-call pprof label (`tuitest.leakcheck`), every
goroutine started from it — the program's included — inherits the label, and the cleanup reads the
goroutine profile and reports the stacks still carrying it, so a parallel neighbour's straggler is
never charged to whichever cleanup looks next. The reach is goroutines started from the test
goroutine: one a `time.AfterFunc` timer starts (the sink's `closeWindow`) carries no label and is
outside the check, and a bubbletea `Tick` parked on its timer is skipped on purpose. A driver test
starts real workers; the interesting failure is not one that crashes but one that never stops and
makes some *later* test flaky.

### Goldens

`Golden(t, name, frame, redactions...)` compares `frame.String()` against
`testdata/frames/<name>.txt` in the calling package and prints a line diff on mismatch;
`go test ./cmd/apogee -update` records them. Goldens are for **rendering surfaces only** (ratified
call 13): the transcript pane, hostile rows, the fold, outcome slots, settings rows — surfaces
whose whole point is how they look. Everything else is asserted semantically with `WaitFor`,
because a golden that pins behaviour fails on every unrelated wording change and is then updated
without being read, which is worse than no test.

`GoldenText(t, path, text, redactions...)` is the same machinery for text that is not a frame: the
golden's path carries its own directory and its own extension, so it reaches files the frames
directory and `.txt` cannot name. It exists for one superseding case (ADR 0075 §14): the Event
lines of `apogee headless --format json` are a documented machine-readable protocol whose key
order, `null` members and per-line member set a consumer parses byte for byte, and
`cmd/apogee/testdata/eventlines/*.jsonl` is what pins them. The warrant is that narrow — a
documented wire format, never prose, a log line or a summary, which stay semantic assertions for
the reason above.

Redactions are not optional for a frame that carries a `t.TempDir()` path, the build version, a
session title with today's date in it, a relative age, or the live star: without them the golden
churns on every run. `Redact(pattern, with)` builds one; `-update` records the **redacted** text, so
what is on disk is what a later comparison sees. The in-process driver supplies the default set
(plan item 5).

The live star is the one volatile fact the default set leaves to the test: a tool block still
holding an open call blinks its `✦` against a bare cell twice a second (`layout.md`, "The live
star"), and while an approval or ask pane is up the phase freezes wherever it was when the request
arrived — so which phase a pane golden caught says nothing about the view. Every golden taken
while a pane is up passes `liveStarRedaction(label)` (`cmd/apogee/e2e_support_test.go`) for the
block the pane answers for — `"Terminal"` or `"Ask User"` — which rewrites that header row to its
`✦` phase in place, so the recorded frame and its columns are unchanged. It is label-specific on
purpose: a bare `^[✦ ] ` would rewrite every row a two-space body indent begins.

A value the surface pads a column out to takes `RedactPadded(pattern, with)` instead: it swallows
the run of spaces behind the value along with it and pads the token back out to the same width, so
the redacted line holds its columns whatever the value's own width is. The build version is the
case that named it — it sits in the start-up card's info column, and `v0.18.9` → `v0.18.10` moved
the card's border one column left in every golden the card appears in, reddening three frames on a
diff that was nothing but whitespace. Use plain `Redact` for a value followed by a single
separating space and then more text: `RedactPadded` would swallow that space too.

### The composition seam: `tui.Build`

Drivers are Drivers in the ADR 0031 sense — they enter through the composition, not beside it.
`tui.Run` is split for exactly that:

```go
func Build(ctx context.Context, eng Engine, br *Bridge, opts Options,
	out io.Writer, extra ...tea.ProgramOption) (*tea.Program, func(), error)
```

`Build` is everything `Run` did between `newModel` and `tea.NewProgram` — the event flush, the
`--tui-diag` log, the program options, `br.Bind` — and it stops one step short of running the
program. `Run` is now the terminal half: claim the alternate screen, `Build(…, nil)`, run, clean up.

`out` is the whole of the difference between the two callers. `nil` is the binary's path and is
byte-for-byte what it was before the split: `--tui-trace` and the Windows sync-query stripper wrap
`os.Stdout` exactly as they always have. A non-nil `out` is a driver's: the output half is skipped
entirely and `tea.WithOutput(out)` installed instead. A `--tui-trace` path alongside a driver output
is **refused**, not honoured — the trace wraps `os.Stdout`, which the driver's own output wins over,
so honouring it would hand back an empty file that looks exactly like a run that painted nothing.
The PTY driver, which does drive a real stdout, is where the trace seam is exercised.

`extra` options are appended last, so a caller's `WithInput` / `WithWindowSize` /
`WithColorProfile` / `WithEnvironment` beats anything built inside.

### In-process Driver

`tuitest.Driver` is a terminal for a Bubble Tea program running inside the test binary. It owns the
[`Screen`](#frame) the renderer paints into and the input the key parser reads, and nothing else —
what program it drives is the caller's business, which is what lets the same driver serve
`cmd/apogee`'s real composition and a three-line probe model.

```go
drv := tuitest.NewDriver(t, tuitest.Size{W: 100, H: 30})
program, cleanup, err := tui.Build(ctx, eng, br, opts, drv.Output(), drv.ProgramOptions()...)
drv.Attach(program, cancel)          // the Send target for Resize, the cancel for Kill
go func() { _, err := program.Run(); drv.Finished(err) }()
```

- `ProgramOptions()` — `WithInput` (the pipe), `WithWindowSize`, `WithoutSignals`,
  `WithoutSignalHandler`, `WithColorProfile(TrueColor)`, `WithEnvironment(TERM/COLORTERM)`. The
  OUTPUT is deliberately not among them: it is `tui.Build`'s own `out` argument, `drv.Output()`.
- `Type(text)`, `Press(key)` — bytes, not `tea.KeyPressMsg` values. The `Key` constants are the
  sequences a real xterm sends, each pinned by `TestKeysDecodeAsIntended` against a live program.
- `Paste(text)` — the text inside a bracketed paste (`ESC[200~ … ESC[201~`), which the program
  reads as one `tea.PasteMsg` and no key press, so it bypasses every key claim (pinned by
  `TestDriverPasteArrivesAsOnePaste`). The e2e `submit`/`submitNow` helpers paste their prompt;
  `typeSubmit` types it, for the tests whose claim is about keys.
- `Resize(w, h)` — resizes the emulator, sends the `WindowSizeMsg`, and waits for the repaint.
- `Frame()`, `Screen()`, `WaitText`, `WaitGone`, `WaitQuiet`, `WaitFor` — the assertion surface.
- `Quit()` — Ctrl+C twice, then the run's error. `Kill()` — the context, and nothing tidied.
- `Done()` / `Finished(err)` — how the run's result reaches whoever is waiting for it.

Four things about it are decisions rather than details, and each of them was a bug first:

- **The input is one `os.Pipe`.** Bubble Tea wraps its input in a cancel reader, and the
  epoll-backed one is only available for an `*os.File`; anything else falls back to a reader it
  cannot cancel, costing every quit 500 ms and a leaked goroutine.
- **The output maps LF to CR LF.** With a non-tty input Bubble Tea puts the renderer in
  map-newline mode (`tea.go:1075`, a workaround for emulated ptys left in cooked mode): it then
  moves the cursor down with a bare LF *and assumes the column reset to 0*. A raw terminal does no
  such thing, so the driver is the terminal Bubble Tea thinks it is talking to — a line discipline
  with ONLCR. The PTY driver must NOT do this, which is one reason the two drivers' byte counters
  are not comparable. Nor does the in-process driver on Windows: Bubble Tea's rule is
  `mapNl := runtime.GOOS != "windows" && p.ttyInput == nil`, so there the renderer assumes no
  translation and `Driver.Output` hands it the bare screen.
- **A lone `Esc` is followed by a 70 ms gap.** No terminal can tell the Escape KEY from the start
  of an escape SEQUENCE by looking; every reader resolves it on a timeout (ultraviolet's is 50 ms).
  Press `Esc` and type `/` five milliseconds later and the program is handed one `alt+/`. This is
  the only place a driver waits on a clock instead of on the screen.
- **Teardown joins the read loop.** Ending the input is not enough: Bubble Tea's read loop parks in
  its cancel reader's `EpollWait`, and the reader is closed out from under it — a KILLED program
  skips `waitForReadLoop` altogether (`tea.go:1249-1255`) and a graceful one gives it 500 ms.
  Closing an epoll descriptor does not wake the `EpollWait` already parked on it, so a loop still
  parked when the reader closes is parked for the life of the process. `Close()` and `Kill()` end
  the input, wait for the loop to actually take the EOF, and only then let the cancel or the close
  proceed. Without the wait, the straggler is left running for the rest of the process, and
  `CheckLeaks` fails the test that stranded it rather than the driver teardown that should have
  joined it.

`cmd/apogee/e2e_support_test.go` is the half that cannot live in `internal/tuitest`, because the
launcher seam is in package `main`: `launchTUI(t, drv, stub, args...)` builds a temp home and a temp
workspace, runs `newRootCommand(launch)` with `--config` and `--workspace` pointing at them, and
returns an `e2eSession` — `Relaunch()` (same home, fresh driver), `Quit()`, `Workspace()`,
`Redactions()` (the default golden redaction set), and the screen's repaint counters.
`launchTUIConfigured(t, drv, stub, extraConfig, args...)` is the same launch with lines appended to
the home's `config.yaml` first, which is the only way to reach a **file-only** key: `delegate-max-steps`
(T-04) has no flag and no environment variable and the Agent reads it when it is CONSTRUCTED, so a
test that needs one cannot set it once the run is up.
`e2eSession.RelaunchWith(extra...)` is `Relaunch()` with arguments added for this launch and every
one after it — the shape a REOPEN takes, since `--continue` names the record the first run wrote and
so cannot be passed at the launch that creates it (T-06 step 8).
`launchTUIIn(t, drv, stub, ws, extraConfig, args...)` takes a WORKSPACE the caller built (T-12's
hostile tree names its escape in the root's own name, and a root is named when it is created), and
`launchTUIOn(t, drv, stub, home, ws, args...)` takes a HOME the caller wrote — the only way to reach
a key that sits INSIDE the `servers:` entry, since nothing appended to the file afterwards can get
in there. `llama-launcher:` is that key (T-16 step 11).
`launchTUIRecorded(t, drv, stub, rec, args...)` is `launchTUI` with every byte each launch of the
session writes to the terminal teed into `rec` — the raw stream, before the driver's ONLCR
translation — for the escape sequences the emulator consumes without a trace on the frame: the OSC 52
a copy writes is the case (`e2e_copy_test.go`). The recorder is held on the session, so a
`RelaunchWith` records into the same writer, and it is supplied at the launch rather than attached
after, because the launch waits for the first frame and a late recorder would miss it.
`launchTUIOnBeating(t, drv, stub, home, ws, beat)` is `launchTUIOn` on a heartbeat cadence of `beat`
instead of `heartbeat.Interval`: the launcher closure sets `tui.Options.BeatInterval` on every launch
of that session. It is for the claim that is about what a run of beats leads to — the seat suite's
two failed beats before "unavailable" (`TestE2ESeatDelegationsLineSurvivesATargetDownBeat`) — which
at the production minute a beat cost two minutes of wall clock. It is per session rather than a
`TestMain` package var, so no other run's footer, notices or probe log move with it.
`launchTUIInGitPolling(t, drv, stub, ws, every)` is the same shape for the footer's git segment: it
runs both git chains — `tui.Options.GitStatusInterval` and `GitFetchInterval` — on `every` instead of
the 5 s and 5 min defaults, in a workspace the caller built, so a commit pushed to the upstream
reaches `↓` without minutes of wall clock (`TestE2EGitStatusFollowsTheUpstream`).

`openerLookPath` (`cmd/apogee/wire_present.go`) is the same family of seam as `tuiScheduleClock`,
`liveLauncherOps` and `configWatchTiming`: a package var that is nil in production. It becomes
`present.Opener.LookPath`, the resolver the Opener hands to `security.ResolveProgram`, which falls
back to `exec.LookPath` when it is nil. It exists because the Opener is built inside
`presentationRungs` and installed into the TOOL layer through `livePresentation.install`, so the
launcher closure a driver enters through never sees it. A test swaps it for a resolver that answers
with a script of its own, one that appends its argv to a log — the ratified proxy for the desktop hand-off (T-19): what an OS handler does with
a file is not observable from a test process, but WHICH program apogee handed WHICH path to is, and
that is the whole of rung 1's allow-list claim.

The worked example is `TestE2ESmokeInProcess` (`cmd/apogee/e2e_smoke_test.go`), which is checklist
item T-25 — "the one pass a human makes over the most-used path end to end" — step for step: the
first frame and its footer, a prompt answered with a tool call, an approval pane and the `a` that
takes it, the file on disk, `/settings` walked a whole lap, `/usage`, `/skills`, `/version`, a
resize narrower and wider, Ctrl+C twice, a relaunch, `/sessions`, the restored transcript, and one
more prompt that makes the record on disk grow.

Between it and `TestE2ESmokePTY` below, **checklist item T-25 is covered end to end and has no
manual step left**: steps 1–9 and 11–13 are asserted in process, step 10's "the terminal is not
left in a broken state" is the black-box test's — a property of the terminal rather than of any
frame — and the streamed-reply half that T-25 shares with T-24 (a long answer arriving, a resize
landing mid-stream, a cancel) is `cmd/apogee/e2e_stream_test.go`.

### PTYDriver

`tuitest.PTYDriver` runs the **shipped binary** under a real pseudo-terminal
(`github.com/creack/pty`) and reads it back through the same [`Screen`](#frame). Nothing about the
program under test is arranged for the test: no launcher seam, no injected program options, no
in-process anything. It is the binary, in a terminal.

```go
sess := launchPTY(t, stub)          // cmd/apogee/e2e_support_test.go
drv := sess.drv                     // *tuitest.PTYDriver
drv.WaitText("Send a message")
drv.Resize(60, 20)                  // TIOCSWINSZ + SIGWINCH, for real
code := drv.Quit()                  // Ctrl+C twice, then the child's exit status
echo, canonical := drv.TTYState()   // the line discipline the shell gets back
```

The surface mirrors the in-process driver — `Type`, `Paste` (bracketed paste, one `PasteMsg`,
bypasses key claims), `Press`, `Resize`, `Frame`, `Screen`, the four waits — and adds the four things only a real terminal has:

- `Bytes()` — every byte the child wrote to the terminal, unconsumed. Frames are the picture; this
  is the wire, and the teardown claims are about sequences no frame can show: the alternate-screen
  release, the cursor-show, the final SGR reset. It is complete once `Quit()`, `Kill()` or `Close()`
  has returned — on every road out, including a `Kill()` on a child that already exited by itself:
  the exit status and the last bytes arrive by different roads (wait(2) and the pty), so the driver
  waits for the output pump to drain before it reports the child gone. That wait is one bounded
  clock, `DefaultTimeout` from the moment the child was reaped, shared by every caller — a slave a
  grandchild keeps open never yields the pump its EOF, and running the clock out once is the answer
  there, not a hang and not a second wait at `Close()`.
- `TTYState()` — echo and canonical mode, read off the pty. This is "no `stty sane` needed" as a
  mechanical fact. It is read through the MASTER fd, because `pty.StartWithAttrs` closes the slave
  once the child holds it; a pty pair has one line discipline, and a mode ioctl on the master is
  answered for the pair.
- `Pid()`, `Exited()`, `Kill()` — a real pid, a real exit status, and `SIGKILL` to the child's whole
  session. `Kill` is the black-box half of "reopen after an abrupt end" (T-03); the in-process
  driver cancels a context for the other half.
- `Resize(w, h)` — `pty.Setsize` **and** an explicit `SIGWINCH`, then a wait for the repaint that
  answers it. The in-process driver sends a `WindowSizeMsg`; here the kernel does it.

**When to use it.** Colour and wide runes (the child negotiates `TERM=xterm-256color` itself), a
resize that has to be a signal, the state the terminal is left in on exit, a real pid to kill, and
anything about the binary's own argv, environment or exit code. Everything else belongs in the
in-process driver, which is roughly seven times cheaper per step.

**The binary is built once per suite run.** `make test` (`scripts/test-shards.sh`) builds
`./cmd/apogee` once, beside its `go test -c` builds and without `-race`, because what the black-box
driver drives is the binary as it ships, and names the file to every chunk in
`APOGEE_TEST_E2E_BINARY`. `cmd/apogee`'s `TestMain` — the one that redirects `HOME` to a suite temp
dir — takes the binary from that variable when it is set, and exits non-zero before any test runs,
naming the variable and the path, when the variable names no file: a runner that built nothing is
not a reason to skip every PTY test green. With the variable unset — a plain `go test` — `TestMain`
builds the binary itself, `go build -o <suiteTempHome>/apogee .`, as the script does. That build
uses the DEVELOPER's `HOME` rather than the suite's throwaway one, or it would miss the module and
build caches and recompile the world on every run. On failure `e2eBinary` stays empty,
`e2eBuildErr` says why, and `launchPTY` skips with it: a test that cannot build the binary has not
found a bug in it. The build is unconditional for an ordinary run of the suite — one cached
`go build` is cheaper than a second thing to get wrong — with two exceptions: a `-test.list` run,
which runs nothing, and `keysource_test.go`'s re-invocations of the test binary as an
`api-key-cmd:` program, several per run, where a child that only prints a key never drives the
binary. Building there multiplies one build by every re-exec (+10 s on the package, measured), so
`TestMain` recognises the fixture's marker argument and skips it.

**The environment is stated, not inherited.** `launchPTY` gives the child `HOME` and `USERPROFILE` (both the suite's temp home), `PATH`, and `APOGEE_NO_UPDATE_CHECK=1`, and nothing else, plus the `TERM`/`COLORTERM` the driver appends (`ptyEnv`). An `APOGEE_*` variable in the developer's shell cannot reach a driven run. The update-check switch is the one variable the suite sets rather than clears: `TestMain` sets it for every in-process launch too, so no driven run asks the real release server for a newer version (ADR 0097), and `TestSuiteEnvironmentTurnsTheUpdateCheckOff` pins both. A new launch helper or env list must carry it; a test of the enabled path clears it with `t.Setenv(config.EnvNoUpdateCheck, "")` and stays serial. (2026-10-10, docs/plans/archived/2026-10-10 - 00 - windows-channels-and-update-notice-plan.md)

**`ptySession.Relaunch()`** starts the binary again on the same home and workspace under a fresh
pty — the black-box twin of `e2eSession.Relaunch()`, and the reopen half of every "what did the
killed run leave behind?" claim. The new run gets a trace file of its own: appending two runs'
paint into one stream would leave `TraceBytes()` answering about neither.

**The settle rule is the same** — no bytes for `settled` (250 ms) means the frame is final —
because it is a property of the picture, not of how the bytes arrived. The two drivers' **byte counters are not**:
a real pty in raw mode does no newline translation and the in-process driver's output does (on every OS but Windows), so a
flicker ceiling is pinned per driver.

**`--tui-trace` is exercised here and nowhere else.** `tui.Build` refuses a trace beside a driver
output (it would wrap an `os.Stdout` nothing paints into), so `launchTUI` never passes the flag and
`launchPTY` always does. `tuitest.ReplayTrace(t, path, size)` feeds the trace's quoted writes back
through a `Screen`, which gives the picture the terminal ended on and the two counters for free;
`ptySession.TraceBytes()` / `TraceFullRepaints()` are that, read fresh on every call.

`launchPTYConfigured(t, stub, extraConfig, args...)` is `launchPTY` with lines appended to the
home's `config.yaml` before the binary is spawned — the black-box twin of `launchTUIConfigured`, and
the only way a PTY run reaches a file-only key. The Console family is why it exists: it ships OFF
(ADR 0057), a `tools.enabled:` list is what lifts it, and the tool registry is built once at
startup, so a run that has Consoles is a run whose config said so before it launched (T-14).

`launchPTYWithEnv(t, stub, extraConfig, env, args...)` is the same helper with entries appended to
the child's whole environment (`ptyEnv`). It exists for the one class of setting no in-process
driver can reach: a variable the standard library reads ONCE per process. `HTTP_PROXY` /
`HTTPS_PROXY` / `NO_PROXY` are that class — `net/http.ProxyFromEnvironment` memoises the environment
on first use — and other tests in the `cmd/apogee` binary have already made requests through it, so
a `t.Setenv` there would be silently ignored and an egress test would pass without apogee ever
proxying anything. A variable of that class reaches a program only by being in its environment
before it starts, which is a child, which is this driver (T-18).

**The network a driven run is allowed to have** is `internal/tuitest/netfix.go`:
`ForwardProxy(t, routes)` is a real forward proxy on loopback with an access log, `PageServer(t,
body)` a page with a hit counter, and `MCPEcho(t)` a streamable-http MCP server exposing one `echo`
tool. Two mechanics make them enough for T-18. The proxy is a REAL one — addressed by absolute
request URI, and refusing anything else — because a fake that only counted calls would pass whether
or not apogee ever set `http.Transport.Proxy`. And its `routes` table is what lets a driven run
reach a PUBLIC destination without a packet leaving the machine: the SSRF floor refuses a private
destination in the pre-flight, before the proxy question is asked at all and with no seam in the
composition to relax it, so the destinations are public-but-unroutable literals (`240.0.0.0/4`,
reserved and in none of `floorDeniedV4Nets`) that the proxy dials loopback for. A hit counter on the
stand-in server is what makes "the redirect target got no request" a claim rather than a hope.

**Windows.** `pty.go` is `//go:build !windows`; `pty_windows.go` provides the same type with a
`t.Skip` in every entry point, so a black-box test file compiles there and skips. The driver is
deliberately unix-only — a ConPTY stand-in would be a different mechanism asserting different
things under the same test's name — and the in-process driver, which has no platform gate, keeps
Windows covered for frames, keys, waits and goldens.

The second worked example is `TestE2EStreamPTY` (`cmd/apogee/e2e_stream_test.go`): the 400-line
reply of T-24 through the binary, with a genuine `TIOCSWINSZ` and `SIGWINCH` landing while it is
still arriving, and the flicker measure read back out of the `--tui-trace` file that only this
driver can write.

The first worked example is `TestE2ESmokePTY` (`cmd/apogee/e2e_smoke_test.go`): T-25 again, through the
binary, deliberately shorter than the in-process walk — the first frame and its footer, a prompt
answered with a tool call, the approval pane and the `a` that takes it, the file on disk,
`/version`, a real SIGWINCH resize, and then step 10 as a property of the terminal: exit code 0,
the last alternate-screen sequence is the leave, the last cursor sequence is the show, the last SGR
is a reset, and echo and canonical mode are back.

## judge

`internal/judge` is the oracle for the halves a cell cannot settle: whether a pane READS right,
whether a tone carries, whether a sentence a human will act on says what it meant to. Everything
else is settled by a cell — a rubric asking "is `Fix:` on row 4" is a rubric written in the wrong
package (ADR 0062, decision 4).

### The gate

Judge calls need a model, so they are opt-in exactly as the live tests are:

| Variable | Meaning |
| --- | --- |
| `APOGEE_JUDGE_ENDPOINT` | the OpenAI-compatible server the judge talks to; **this is the gate** |
| `APOGEE_LIVE_ENDPOINT` | used as the endpoint when the judge one is unset, so one variable turns both on |
| `APOGEE_JUDGE_MODEL` | the judging model; falls back to `APOGEE_LIVE_MODEL`, then to the endpoint's first advertised model |
| `APOGEE_API_KEY` | the bearer token, when the server is keyed |

`judge.Enabled()` reports the gate and `judge.Skip(t)` skips with the line that says how to turn it
on. A plain `go test` never sets it, so an ungated run **skips** and never passes silently.
`make live-eval` sets it from `JUDGE_ENDPOINT` (default: the same `LIVE_ENDPOINT` the live tests
use) and runs `./internal/judge/` **first**, so a broken judge is reported as a broken judge rather
than as twenty rubric failures further down the run.

### A rubric, beside its test

```go
func TestE2EOutcomeSlotReadsAsOneRow(t *testing.T) {
	drv := tuitest.NewDriver(t, e2eSize)
	launchTUI(t, drv, stub)
	// … drive the TUI, then take the frame the claim is about.
	frame := drv.Frame()

	judge.Require(t, t.Context(), judge.Rubric{
		Item:     "T-15",
		Claim:    "the outcome slot reads as one row, in the tone the result deserves",
		PassWhen: "each finished step shows one outcome line whose wording matches what happened",
		FailsIf:  "an outcome line contradicts the step above it, or a failure reads as a success",
		Extra:    []string{"row 0 is the header; the run had no network"},
	}, judge.FrameArtifact("the transcript", frame, true, judge.Tone{Name: "red", Color: scheme.Error}))
}
```

`Rubric` has four fields for one reason: `PassWhen` and `FailsIf` are copied **verbatim** from the
checklist step the test replaces. A rubric paraphrased in the test drifts from the thing the
release actually promises, and the drift is invisible — both texts still read fine. `Extra` carries
what the artifacts do not: which row is the header, that the run was offline, that the model was a
stub.

**One claim per call.** Two claims in one rubric produce a verdict that cannot say which of them
failed and a reason list nobody can act on. Two claims are two `Require` calls.

### Artifacts

A verdict is rendered on named texts, never on a screenshot and never on the raw bytes:

```go
judge.Artifact{Name: "the approval pane", Kind: judge.KindFrame, Text: frame.String()}
```

`Kind` is one of `KindFrame`, `KindStdout`, `KindFile`, `KindTranscript`, `KindTrace`; the `Name` is
what a reason will point at, so `"the outcome slot"` beats `"frame2"`.
`judge.FrameArtifact(name, frame, withStyles, tones…)` serialises a `tuitest.Frame`: plain text
without styles, and with them, every style run wrapped in named tags — `⟨red⟩failed⟨/red⟩`,
`⟨bold⟩Fix:⟨/bold⟩`. The tone names come from the CALLER, because only the caller knows which
scheme is loaded; a colour no `Tone` matches is left unnamed rather than given an invented name the
rubric could then assert against.

### The API

| Call | What it does |
| --- | --- |
| `judge.Enabled() bool` | is a judge endpoint configured |
| `judge.Skip(t)` | skip with the line that says how to enable it |
| `judge.Require(t, ctx, rubric, artifacts…)` | the assertion: skips when ungated, `t.Fatal` when the judge could not answer, `t.Errorf` with the reasons when the verdict is fail |
| `judge.Ask(ctx, rubric, artifacts…) (Verdict, error)` | the verdict without the assertion, for a test that wants both directions |
| `judge.Pairwise(ctx, rubric, before, after) (Verdict, error)` | "is `after` no worse than `before` under this rubric" |
| `judge.Client(ctx) (*provider.Client, string, error)` | the same client, key and model the gate resolves, for a test that needs the judge model as an AGENT rather than as an assessor; the caller owns it and must `Close` it |

One round-trip, temperature 0, one vote. A majority of local votes costs N× the wall clock and buys
agreement rather than accuracy.

`Client` is the one exception to "the judge assesses, it does not act". `TestNewcomerFollowsTheDocs`
(checklist T-23) has to put the model in the reader's chair: it drives a `run` tool over
`docker exec` inside a clean `debian:stable-slim` container that holds ONLY `README.md`,
`docs/manual/` and one release archive, for at most twenty steps, and the model's report of what did
not work as written is then handed back to `Require` for the actual verdict. Both gates must be
open — `docker` on PATH and a judge endpoint — and the test is outside the suite's wall-clock budget.

Use `Pairwise` where no absolute oracle exists but a comparison does — "nothing regressed since
v0.17.1", "the reworded pane is no worse than the shipped one". Give it the two artifacts and let
the rubric describe the property; a difference that is not *worse* is a pass.

### The verdict is binding

With the gate set, a `fail` **fails the Go test** and prints the model's reasons. An advisory judge
is a judge nobody reads. Two consequences follow, and both are deliberate.

**A weak local judge is a reason to sharpen the rubric, not to soften the verdict.** If a small
model cannot settle a claim, the claim is usually under-specified — say which row, say what "reads
right" means here, move the mechanical half into a cell assertion and leave the judgment half to
the judge. Every one of those edits makes the test better; making the verdict advisory makes it
disappear.

**A single fail is not yet a fail.** Temperature 0 on a local server is *not* bit-reproducible —
the sampler seed and the batch the request lands in both move the sampled token — so a judge
failure is re-run ONCE by hand before it is believed:

```
go test -run TestE2EOutcomeSlotReadsAsOneRow -count=1 -v ./cmd/apogee/
```

Two fails in a row are a real fail. The failure message says so itself, because the person reading
it is mid-release. `-count=1` is load-bearing: the model behind the endpoint is not a Go-visible
input, so a cached PASS would survive a model swap.

`TestJudgeSelfCheck` is the kit's own probe of the configured judge — the rubric "the text says
hello" put to the real model against `hello` and against `goodbye`. A judge that passes both, or
fails both, is reported there.

## Which driver observes which claim

This table is the answer to "how do I test this?" — and it is also the gate on the word *manual*.
A claim is manual ONLY when its class sits in the **Not observable** column; everything else has a
driver, and the test gets written. The rows below cover every claim class
`docs/test-checklists/2026-08-27 - 00 - since-v0.17.1.md` needed a human for, including the proxies
ratified for the irreducible halves (ADR 0062, decision 5). Every example-test name in it was
re-checked against `go test -list` on 2026-08-28 and resolves to a real function.

Read the **Not observable** column knowing it carries two kinds of cell, and that neither kind is
an open gap.

A **pointer** cell names the instrument that asserts the claim INSTEAD of the driver on that row —
the session record, the stub's request log, a unit test. The claim is covered, just not where the
row's own driver could see it: a hostile listing's rows read out of the stub's request log (T-12),
the record standing as the completeness authority behind a paged walk (T-24), the 2 MiB body cap
held in `internal/tools/network_funnel_test.go` (T-18), the moved session's re-follow covered in
`upstream_test.go` (T-16).

A **limit** cell names something the suite has decided not to chase, together with the proxy it
pins instead. Whether a deliberate press is *felt* (T-13 — a millisecond ceiling on the paint is
the proxy); whether the reader's own terminal theme renders a role legibly (T-15 — the assertion is
on the scheme's role, never on a colour); traffic to a real remote host, and what a third-party MCP
server does with a call (T-18 — nothing in the suite leaves loopback, so the proxies are "no
loopback traffic went through the proxy" and an in-test server of the shape `internal/mcp`'s own
fixture uses); whether the user's shell prompt looks right after exit (T-25 — the tty state read
back through `PTYDriver.TTYState()`); the Landlock residual itself (T-11 — the negative direction
on a modern kernel); a live tool-capable endpoint (T-22 — the env-gated `make live-eval` run); and
whether the prose READS well (T-23 — a grep pins the claim, not the sentence around it). Each of
those is an accepted limit, and its cell says so.

Four of the limit cells are irreducible, the claim leaving the machine altogether: font tofu
(T-20), felt flicker (T-24), what a real desktop application does with the file (T-19), and
`brew upgrade` before its release exists together with the newcomer walk's Homebrew and OpenRouter
steps (T-21, T-23). Those four are recorded in the issue register (capcom, `apogee-n6z`) as
accepted proxies with no open work.

| Claim class | Driver | Example test | Not observable by any driver |
| --- | --- | --- | --- |
| Stream order and completeness (T-24) | in-process — the committed transcript, read from the frame and from the session record; stubllm sets the chunking (`ChunkRunes`, `TokenDelay`) | `TestE2EStreamCommitsCompleteAndInOrder` | Every line of a long answer by ⇞ paging alone: the sticky prompt header covers the top row of each window (layout.md), so a page-at-a-time walk leaves one line per window unseen. The record is the completeness authority; the walk's own claim is that no *run* of lines is missing |
| Streamed text belongs to one block (T-24) | in-process — the session record's own `depth` and `spawnCallID` per entry, with the frame as the second reading; each child streams a marker word the other never uses | `TestE2EDelegationsStreamIntoTheirOwnBlocks` | — |
| A cancelled reply (T-24) | in-process — the frame at the moment of the cancel, and the record afterwards for "the next prompt starts a new entry" | `TestE2EStreamCancelKeepsWhatArrived` | — |
| Pane and block text, and its wording (T-04, T-10, T-12, T-13) | in-process — `Frame.Find` / `Frame.Row` for the text, `Golden` for a whole surface, a judge rubric for the wording half only | `TestE2EDelegationStepCap`; `TestE2EApprovalForcesALookAtTheControlPlane`; `TestE2EHostileWrapsUnderItsOwnIndent`; `TestJudgeForcedApprovalPaneReadsAsHelp` | — |
| Untrusted text on a rendering surface (T-12) | in-process — the fixture is hostile file and skill names on a REAL filesystem, and the claim is made on CELLS: `StyleRuns` for the colour a leaked sequence would have painted, row indents for the rows a section authored, `Golden` for the block. `apogee probe`'s report is asserted on its bytes | `TestE2EHostileSurfacesKeepTheirOwnRows`; `TestE2EHostileProbeKeepsItsOwnRows`; `TestJudgeHostileRowsReadAsOneRow` | A listing's own rows: the transcript paints a `list_dir`/`grep`/`find_files` block's target and outcome slot and never its result body, so the rows are the ones the MODEL is handed and are asserted out of the stub's request log (`TestE2EHostileToolResultsKeepOneRowPerEntry`) |
| Token accounting across surfaces (T-06) | in-process — the `/usage` pane's rows and the `/sessions` spend cell, split back into cells and asserted against the counts the FIXTURE told the server to report; stubllm's `usage:` carries the `cached` share that no live server can be relied on to produce | `TestE2EUsageReportsCachedTokensAndDelegateSpend`; `TestE2EUsageHidesTheCachedColumnWithoutABreakdown` | — |
| A decision key that arrives too early (T-13) | PTY only — the key is written into the terminal from the moment the prompt is sent until the pane is on screen, and the `--tui-trace` file is the evidence that the pane was PAINTED before anything removed it; an in-process run has no trace (item 4) | `TestE2EApprovalKeysAreArmedAfterPaint` | Whether the latency of a deliberate press is *felt* — the test pins a ceiling in milliseconds instead |
| An ask_user question's ⏎ or sending click that arrives too early (T-13) | in-process — the Model is stepped directly: the fold's own Cmds carry the drain marker, the terminal's answers are delivered as `tea.CursorPositionMsg`, and the backstop as its arming message, so an ⏎ and a second click before either are asserted swallowed while typing, ↑/↓, ␣ and esc stay live | `TestModelAskEnterIsDeadUntilArmed`; `TestModelAskArmsOnTheDrainedInputPosition`; `TestModelAskStaleArmDoesNotArmTheNextPane`; `TestAskClickSendsNothingUntilThePaneArms` | A key written into a real terminal before the question is painted — no PTY test drives the ask pane; it arms on the same latch as the approval pane (`openDecisionLatch`), so `TestE2EApprovalKeysAreArmedAfterPaint` is the proxy |
| An adoption pane's ⏎ that arrives too early, and the row it opens on (T-13) | in-process, driven through the real composition — ⏎ is held at an idle prompt while the Project config is written, the suite's fast config watcher raises the pane mid-hold, and the frame and the adoption record are read back: the pane still stands with no answer note and the rule still proposed, then an armed ⏎ takes `not now`. The arm is reached by pressing again only while the pane stands, bounded past the latch's backstop, because a program-raised pane gives `awaitArmed` no key to count from. The Model-level latch is stepped directly in `internal/tui` | `TestE2EAdoptionKeysAreArmedAfterPaint`; `TestAdoptionEnterIsDeadUntilArmed`; `TestAdoptionOpensOnNotNow` | No `--tui-trace` evidence that the pane was painted before the held keys landed — the in-process run has no trace; the approval pane's PTY test is the proxy for that half |
| Colour and tone of a run (T-15) | PTY for the real terminal's SGR, or in-process `Frame.StyleRuns` — assert the run, never the raw escape. The scheme's own role is the comparand (`scheme.Default().Error`), so "painted red" means the failure role and not any red | `TestE2EOutcomeTonePTY`; `TestE2EOutcomeSlotsCarryTheToolsVerdict`; `TestE2EOutcomeCancelledDelegationCarriesTheFailureTone` | Whether the reader's own terminal theme renders that colour legibly |
| A diff body's elision rule (T-15) | in-process — the rule is a ROW that is nothing but `⋯`, counted across a paged walk of the expanded block, since a twelve-line file's diff is taller than the terminal. The leader every tool row runs to its outcome slot is the same glyph and is not a rule: it has text either side of it | `TestE2EOutcomeSlotsCarryTheToolsVerdict` | — |
| The rung, the blast radius and the rows that read them (T-16) | in-process — the footer's mode marker (`footerRow` + `StyleRuns` for the `unconfined` tone), the `/confine` notes, and the `/settings` `mode` and `confine-to-workspace` rows walked to by registry path. The word the host earns is read from `apogee probe`, never assumed | `TestE2ELiveStateFollowsTheRunningSession` | — |
| A launcher profile move (T-16) | in-process — the package var `liveLauncherOps` takes the bridge's own `fakeLauncher` behind the REAL wiring, so the picker's rows, the load and the rebind through `sessionMover` all run; a second stubllm server IS the profile's address, and its request log is what says the session moved | `TestE2ELiveStateLauncherMoveKeepsTheSessionWorking` | More than one delegation live at once after the move: the fan-out width resolves from the entry's pin and the server's `total_slots`, which a `discovery: {props: {total_slots: N}}` block on the second server could now script — the test does not yet, so a moved session's cap is 1. The re-follow itself is unit-covered (`upstream_test.go`) |
| Wide-rune and glyph alignment (T-20) | `tuitest` — the emulator's cell width is the authority; assert `Frame` cells, never rune counts. A layout claim needs a terminal in Unicode-core mode (see *Frame*) or the two measures cannot disagree | `TestE2EWidthTicksMultiSelectChoices`; `TestE2EWidthSurvivesAColourSchemeSwitch` | Font tofu — whether the reader's font has the glyph at all |
| Resize and reflow (T-24, T-25) | in-process `Driver.Resize` (emulator resize + a `tea.WindowSizeMsg`, then a wait for the repaint it caused); PTY `PTYDriver.Resize` = `pty.Setsize` + a real `SIGWINCH` | `TestE2EStreamPTY` | — |
| tty state on the way out (T-25) | PTY only — `PTYDriver.TTYState()` after `Quit()`: echo and canonical mode restored, no dangling SGR, exit code 0 | `TestE2ESmokePTY` | Whether the user's own shell prompt looks right afterwards — no shell runs inside the PTY |
| Real process lifetime, SIGKILL, exit code (T-03, T-07, T-14) | PTY only — `PTYDriver.Pid()`, `Kill()` (a real `SIGKILL`), `Exited()`, and the same for a Console's own children; the in-process driver has no process to kill | `TestE2EDelegationRecordSurvivesSIGKILL`; `TestE2EConsolesDieWithTheirOwner` | — |
| Session record on disk (T-03, T-06, T-19) | either driver — read the run's own `sessions/` records under its temp home; the record, not the frame, is the authority on what was persisted | `TestE2ESmokeInProcess` | — |
| What a killed run left behind (T-03) | either driver — a stubllm turn that `hang`s holds the run mid-delegation for as long as the test needs, then `Kill()` and a relaunch on the SAME home; the reopened frame is where "closed as interrupted" is read | `TestE2EDelegationRecordSurvivesAKill`; `TestE2EDelegationRecordSurvivesSIGKILL` | — |
| A scheduled Firing and its block (T-07) | in-process — the package var `tuiScheduleClock` (the daemon's `daemonClock`, one Driver over) puts the Scheduler on a clock the test ticks, so the thirty-second `MinCycle` floor costs a microsecond | `TestE2EFiringMarksAnAbandonedFinalTurn` | — |
| Config file watch and live apply (T-16) | in-process — write the key into the run's temp-home `config.yaml` and wait for the transcript line; the package var `configWatchTiming`, set once in `TestMain`, shortens the poll to 50 ms for every driven launch, so a watcher step costs a tenth of a second rather than the production second-and-a-quarter | `TestE2ELiveStateFollowsTheRunningSession` | — |
| Daemon and headless output (T-07) | no driver needed — run the binary against stubllm and assert stdout, the record and the exit code | `TestHeadlessExitCodes`; `TestDaemonFaultedVerbColumn` | — |
| Network egress: proxy honoured, url-safety live, a stream nothing deadlines (T-18) | PTY only — the proxy variables reach a program only in the environment it STARTS with (`launchPTYWithEnv`); an in-test forward proxy with a route table onto loopback servers (`internal/tuitest/netfix.go`) is the instrument, and its access log is the evidence. The 2 MiB body cap is the one claim of this row that stays unit-covered (`internal/tools/network_funnel_test.go`): a driven run would have to carry two megabytes through the conversation to say the same thing | `TestE2EEgress`; `TestE2EEgressLongStreamIsNotDeadlined` | Traffic to a real remote host — nothing in the suite leaves loopback, so a `NO_PROXY` host dialling DIRECT has no hermetic form; what is asserted instead is that no loopback traffic, the model conversation included, ever went through the proxy |
| MCP server behaviour (T-18) | an in-test streamable-http MCP server with one `echo` tool (`tuitest.MCPEcho`, the shape `internal/mcp`'s own fixture uses) reached at a proxied endpoint; a url-safety edit that closes the endpoint is read off the tool DISAPPEARING (the live connection follows the new host lists, so the server is dropped and its calls come back as an unknown tool), the reconnect that is then refused off nothing coming back, and the denied ENDPOINT off the raw pty stream of a launch that never reached a frame | `TestE2EEgress`; `TestE2EEgressDeniedMCPEndpointStopsTheLaunch` | What a third-party MCP server actually does with a call |
| Flicker during streaming (T-24) | `--tui-trace` counters: bytes written and full-frame repaints per streamed token, pinned against a ceiling | `TestE2EStreamRepaintCeiling` | Felt flicker — the repaint ceiling is the accepted proxy |
| Desktop hand-off (T-19) | a logging fake opener installed through the `openerLookPath` package var, which becomes `present.Opener.LookPath`, the resolver `security.ResolveProgram` calls; assert argv and wording. The refused half is the log's ABSENCE of a launch | `TestE2EPresentOpensOnlyTheAllowedFormats`; `TestE2EPresentServesWithoutLeakingTheToken` | What a real desktop application does with the file |
| Upgrade path of an installed apogee (T-21) | post-release `make release-smoke` — archives, `SHA256SUMS`, `--version`, `brew upgrade` when `brew` is present | `make release-smoke` | `brew upgrade` before the release it upgrades to exists |
| Tag job and action pins (T-21) | `actionlint` plus `scripts/check-pins.sh`, both run from `make check`; the same gate turns the two module-wide checks on the tree itself — `golangci-lint` under `.golangci.yml` (`make lint`) and `govulncheck` over the dependency graph (`make vulncheck`) | `make check` | A vulnerability the Go vulnerability database does not yet carry, and any defect the standard linter set does not model |
| Landlock residual honesty on an older ABI (T-11) | the negative direction only — the `ubuntu-26.04` check job asserts `probe` discloses no residual on a modern kernel | CI job `check` | The residual itself: it needs a 5.13–6.1 kernel, and GitHub offers no runner in that window (the `ubuntu-22.04` image runs the 6.8 HWE kernel) |
| Behaviour against a real model (T-22) | stays env-gated under `make live-eval`; unset means skip, never a silent pass | `TestE2ELiveModel` | — (needs a live tool-capable endpoint) |
| A claim the manual makes about the environment (T-23) | no driver needed — read the manual's own section and the source that ANSWERS it. The read set is `internal/config`'s `Env… = "APOGEE_…"` constants widened by whatever `cmd/apogee` spells out; the drift is asserted in BOTH directions, and the section's own count word with it | `TestManualListsEveryEnvironmentOverride` | — |
| A documented flag, root or refusal (T-23) | the shape that owns the claim: headless for a value that cannot parse, PTY for the hidden `--tui-trace`/`--tui-diag` files (an in-process launch supplies its own output and `tui.Build` refuses a trace beside it), in-process for `APOGEE_CONFIG`/`APOGEE_WORKSPACE` — launched by hand, since every helper passes both as FLAGS and refuses the variables | `TestDocsEnvBadValuesNameTheVariableAndTheValue`; `TestDocsEnvTraceFlagsWriteFilesAndStayOutOfHelp`; `TestDocsEnvRootsMoveTheHomeAndTheFence`; `TestDocsEnvURLSafetyProseIsLiveAndCoversMCP` | Whether the prose READS well — a grep pins the claim, not the sentence around it |
| The docs work for a newcomer (T-23) | judge-driven agent in a clean container with only `README.md` + `docs/manual/`, driving apogee against stubllm | `TestNewcomerFollowsTheDocs` | The Homebrew and OpenRouter steps — they need a published release and a real API key |

## Writing a new e2e test

A new end-to-end test is `cmd/apogee/e2e_<topic>_test.go`, and it follows this checklist.

1. **Pick the driver from the table above.** In-process unless the claim is about a real terminal,
   a real process, or the tty state on the way out.
2. **Script stubllm; never write a handler.** The fixture goes in `cmd/apogee/testdata/stubllm/`.
   Match on `when:` rather than on order wherever the conversation has a shape — apogee makes calls
   of its own (the session title, a compaction summary), and an ordered script silently hands
   one of them the turn meant for the user's prompt. End the fixture with one `repeat: true` turn
   for those, and let `AssertConsumed` prove the scripted turns fired.
   To drive an emergency fold, script three things: a tool-call turn before the overflow, so the
   tail past the protected prefix holds the two messages `minCompactTail` asks for and the fold is
   not skipped; an HTTP 400 turn whose body carries a marker the provider's `isContextOverflow`
   reads (`exceeds the available context` and the rest); and the summary turn, matched on
   `when: system: "compacting a conversation"`. The internal/agent overflow helpers sit in
   `_test.go` files and cannot be imported; copy `rebriefScript` in
   `cmd/apogee/e2e_reactions_test.go`. (2026-10-21, docs/plans/archived/2026-10-21 - 00 -
   user-session-advice-plan.md)
3. **Own the home and the workspace.** `launchTUI` — and `launchPTY` for the black-box driver —
   gives the run a `t.TempDir()` home and a `t.TempDir()` workspace and passes both as flags; both
   refuse to run with `APOGEE_CONFIG` set. No test may read or write the real `~/.apogee`.
4. **Wait for the thing, never for a duration.** `WaitText` / `WaitGone` / `WaitFor` are bounded and
   print the failing frame; any duration of your own goes through `testtime.Budget` or
   `testtime.Fixed` ([Waiting](#waiting)). A settle (`WaitQuiet`) is for a frame you are about to
   capture whole — a golden, a whole-frame read — never a readiness check, and only ever after a
   content wait, because a screen that has not started painting yet is quiet too.
   In `cmd/apogee` the readiness waits already have names: `waitIdle` (`e2e_approval_test.go`) waits
   for the idle prompt, and with it for no pane standing — the wait after an applied note, an
   approval, a resume or an Esc; `pickerDown` (`e2e_support_test.go`) steps a popup list and returns
   once the highlight has moved, told by its frame row as well as its text, because two rows can
   read the same (two sessions under one title); `openLastRun` returns on the run view's breadcrumb
   (`runViewCrumbHead`). Reuse them rather than writing a text-only cursor check, which never
   resolves on identical rows. (2026-10-13, source: docs/handoffs/archived/2026-10-13 - 02 -
   after-test-readiness-and-model-size.md:40-43)
5. **Assert on cells.** `Frame.Find`, `Frame.Row`, `Frame.Cell(...).Width`, `Frame.StyleRuns`. A
   `Golden` is for a rendering surface whose whole layout is the claim, and always with
   `sess.Redactions()...` — a golden carrying a temp path or today's date churns on every run. The
   footer needs one redaction of its own on top: it truncates the workdir cell from the left to the
   room it has and drops the mode marker beside it when there is none, so how long the machine's
   temp root happens to be decides what survives on that row (`goldenRedactions`,
   `cmd/apogee/e2e_delegation_test.go`).
6. **Open a block before asserting inside it.** A delegation and a firing block are COLLAPSED by
   default (layout.md): the child's cards, its error lines and the result handed back to the parent
   are all elided until the block is opened, and a test asserting on them against the default paint
   asserts on nothing. `⌥↑` enters the block cursor on the last stop and `⏎` toggles it
   (`expandLastBlock`) — then LEAVE the cursor with Esc, because while it is active every repaint
   re-anchors the view on the line it stands on and a `⇟` scrolls only to be yanked back. An
   expanded block is usually taller than the terminal, so a line near its end is read by walking
   pages (`scrollTranscript`), waiting for each press to actually PAINT before reading the next.
7. **Close what you open.** Press Esc and then WAIT for the pane to be gone. A test that carries on
   after a pane that never closed types its next command into that pane and fails somewhere else.
   A transcript note is not a pane: `/skills`, for one, records its catalog as a note
   (`noteSkillCatalog`), and its text stays in scrollback after Esc, so a `WaitGone` on it never
   returns. After Esc from a note wait on the idle prompt (`waitIdle`) alone; `WaitGone` on a marker
   (`closePane`) is for a real pane or a run view's crumb. (2026-10-13, source:
   docs/plans/archived/2026-10-13 - 01 - test-readiness-and-model-size-plan.md:119)
8. **Add a judge rubric only for a judgment half** — wording, tone, "reads as one row". Everything
   a cell can settle is settled by a cell.
9. **Stay inside the budget below, and stay parallel.** Every wait bounded, and `t.Parallel()`
   the first statement of every e2e test — a driven launch writes nothing the process shares.
   The exceptions are the tests that reach `t.Setenv` or swap a package-var seam
   (`liveLauncherOps`, `tuiScheduleClock`, `openerLookPath`, …), directly or through a helper
   (`guardHome`, `presentRemote`, `useFakeScheduleClock`, …): those stay serial, every swapped
   var restored via `t.Cleanup`, and a new helper that swaps one makes every test reaching it
   serial too. The runner and the Confiner constructor are not seams to swap: every Driver takes
   them as injected dependencies (`headlessDeps`, `daemonDeps`, `rootDeps`, and
   `scheduleWiring.runner` for a session-raised Firing), stated on the command or the wiring a
   test builds — `newHeadlessCommandWith`, `runDaemonWith`, `launchTUIInWith` — so a test that
   only injects them swaps nothing and stays parallel.

## Gates and budgets

**Measured 2026-08-28, the final pass over the whole kit.** These figures are that day's and were
not re-measured: `go test -race -count=1 -run 'TestE2E' ./cmd/apogee/` — **36 tests** (2026-08-28),
**all PASS, 121.7 s** of package wall clock (**89.3 s** without `-race`). Roughly 120 s of that is
test time; the rest is the one-off `go build` every run of the package now pays. The set has grown
since: the count was **153** `TestE2E` tests in `cmd/apogee` on 2026-11-04
(`grep -h '^func TestE2E' cmd/apogee/*_test.go | wc -l`). Per file, under `-race`, on 2026-08-28:

| File | s | File | s |
| --- | --- | --- | --- |
| `e2e_egress_test.go` | 31.6 | `e2e_console_test.go` | 5.8 |
| `e2e_stream_test.go` | 20.7 | `e2e_width_test.go` | 5.4 |
| `e2e_livestate_test.go` | 11.2 | `e2e_hostile_test.go` | 5.2 |
| `e2e_outcome_test.go` | 9.4 | `e2e_usage_test.go` | 4.9 |
| `e2e_smoke_test.go` | 8.5 | `e2e_approval_test.go` | 4.6 |
| `e2e_delegation_test.go` | 8.3 | `e2e_present_test.go` | 3.2 |
|  |  | `e2e_schedule_test.go` | 1.4 |

`e2e_egress_test.go` is three-quarters one test — `TestE2EEgressLongStreamIsNotDeadlined`, **25.7 s**,
whose twenty-five seconds ARE the claim (see below).

| Set | Runs in a plain `go test` | Ways it does not run |
| --- | --- | --- |
| in-process e2e | yes, every platform | — |
| PTY e2e | yes | Windows; a failed `TestMain` build of the binary under test (both say so in the skip) |
| judge | no | always, unless `APOGEE_JUDGE_ENDPOINT` / `APOGEE_LIVE_ENDPOINT` is set — it joins `make live-eval` |
| newcomer container | no | needs BOTH `docker` on PATH and the judge gate, and Linux (the host can bind on the docker bridge gateway there only, which is where the stub upstream listens); local-only, outside the budget |
| workflow gates | not a Go test | `scripts/check-pins.sh` and `actionlint` run from `make check` and from the CI check job |
| lint and dependency vulnerabilities | not a Go test | `golangci-lint` (`.golangci.yml`) and `govulncheck` run from `make lint` and `make vulncheck`, which `make check` and the CI check job both call; `govulncheck` needs the network and fails offline by design |
| release smoke | not a Go test | the last step of `go run ./cmd/release publish`, or `make release-smoke [VERSION=vX.Y.Z]` by hand, only once the release is published |

No build tags and no `-short`: a test that only runs when someone remembers a flag is a test nobody
runs. The in-process e2e set runs in **every plain `go test`**, on every platform, with no gate at
all — it needs no terminal, no model and no network beyond loopback.

The PTY set runs in every plain `go test` too, and has exactly two ways not to run, both of which
say so: it skips on Windows (the driver is unix-only) and it skips when `TestMain` could not build
the binary, with the build error in the skip message. A prebuilt binary that is missing is neither:
it fails the run (see "The binary is built once per suite run"). It needs no terminal of its own — it makes
one — and no model beyond the same loopback stub.

The e2e tests are **parallel by default** (2026-09-13): `t.Parallel()` is the first statement of
every test that launches through the kit, because a driven launch writes nothing the process
shares — `tuitest.CheckLeaks` attributes goroutines to the test that started them (pprof labels,
`internal/tuitest/leak.go`), `assertNoAmbientApogeeConfig` only reads what `TestMain` cleared, and
the config watcher's fast cadence is set once in `TestMain` rather than swapped per launch. What
stays serial is exactly the set that reaches `t.Setenv` (the testing package panics on the pair)
or swaps a package-var seam — the tests that reach `guardHome`, `presentDesktop`,
`presentRemote`, `installFakeLauncher`, `useFakeScheduleClock` or a `t.Setenv` of their own — and
the testing package runs those to completion before it releases the
parallel ones, so a swapped seam is never read across tests; every swap is still restored through
`t.Cleanup`. The rule is transitive: a helper that starts to `t.Setenv` or swap a seam makes every
test reaching it serial, and `t.Parallel()` after such a helper is a panic, not a slow test. The
sweep took `go test -race -count=1 ./cmd/apogee/` from **202 s** serial to **66 s** on the same
9-core box (three consecutive `-count=3` runs green at ≈ 62 s each), and it is what tipped the
one wait that was already marginal at its default — the in-process 400-line reply, whose bound
is now the named `streamReplyWait` its pty twin and the judge share (the streamed-fixture
paragraph below has the arithmetic). That figure is the isolated package run. Under `make test`
the lanes already spend the box. `scripts/test-shards.sh` runs the package as chunks of about two
minutes each, a fresh process per chunk, and passes each process a `-parallel` bound: its share
of the process budget, 1 at the default sizing. A process runs its parallel tests that many at a
time. The alternative, `go test`'s GOMAXPROCS-wide default in every process at once, put up to
thirty-six driven tests on the 9-core box and turned the split suite red on load alone (waits
timing out, leak checks, PTY frames). The kit's waits stay sized for a process that has its share
of the box, not for one competing with six others' fan-out. Which is also why `make test` is the
supported way to run this package: a raw multi-package `go test` (`./...`, or
`./cmd/apogee/... ./internal/tui/...` on one line) has no plan bounding it at all, and the driven
tests report that load as a failure. One package at a time, narrowed with `-run`, is the
debugging shape.

The per-test figures that follow are test time under `-race` on an idle box, not wall clock, and
they still add up to roughly the **≈ 122 s** the serial measurement above recorded, on top of the
5.5 s the package cost before this work. That is well past the ~15 s the kit's first slice
budgeted for itself, and the excess is not waste — it is nine later sets, each measured and narrated
below, plus one test whose twenty-five seconds are its assertion. Nothing has been moved behind an
env flag to buy the number down, and the rule two paragraphs up is why: a test that runs only when
someone remembers a flag is a test nobody runs. Gating the single slowest one would delete the only
observation that the provider client sets no response-wide timeout and still leave ~96 s of test
time. The knobs that genuinely trade time for fidelity are named per set below, and the first to
reach for is the streamed fixture's `chunk_runes`. The per-set figures below were each taken when
that set landed; the table above is the authority when they disagree. `TestE2ESmokeInProcess` —
thirteen checklist steps, two launches and a restore — measures **≈ 7.5 s** of that under `-race`,
and `TestE2ESmokePTY` **≈ 1 s** on top of the one-off `go build` (**≈ 1.5 s**) every run of the
package now pays.

A **streamed** e2e test is the expensive kind, and the reason is arithmetic rather than waste: a
fixture that streams the checklist's 400-line answer three runes at a time with a millisecond
between deltas spends ~2 s of scripted delay before the composition and the renderer are paid for
at all, and ~5 s of wall clock under `-race`. The millisecond is a floor, not a pace: a 1 ms Go
timer fires on the box's next timer tick, ~3 ms on the 9-core dev VM (500 × `time.NewTimer(1ms)`
measured 1.48 s, 2026-09-14), so the stub alone plays the 1,928 deltas in ≈ 5.8 s there — playback
a flat budget has to cover before any load is added, and more of it on a box with fewer cores.
Which is why every wait for the reply's last line (in process, through the pty, under the judge)
shares the one named bound `streamReplyWait`: `DefaultTimeout` plus an allowance per streamed
rune, so the playback the wait must outlast is priced rather than guessed — the stopwatch
arithmetic behind its previous flat 15 s held only for the nine-core box it was taken on. The T-24
set (`cmd/apogee/e2e_stream_test.go`) runs three near-complete passes over that answer — in
process, through the pty, and once more for the repaint ceiling — and measures **≈ 20 s** under
`-race`, ≈ 16 s without it. Two knobs trade fidelity for time if that becomes the package's
problem: the fixture's `chunk_runes` (3 is what cuts most lines mid-word, which is the point of
the fixture) and how far into the answer the ceiling test's last mark sits.

`TestE2EEgressLongStreamIsNotDeadlined` is the one test in the package that is deliberately allowed
past that norm: it measures **≈ 26 s**, and the twenty-five of them are the claim. The provider
client sets no client-level `Timeout` because `http.Client.Timeout` bounds the whole response
INCLUDING the body and so would cut a healthy stream at its own duration — a bound that is only
absent in a comment is a bound somebody re-adds — and the only way to observe its absence is a
stream that outlives every plausible value of it. It stands as its own test rather than inside
`TestE2EEgress` (**≈ 5 s** on top of the shared build) so that cost is attributable and skippable by
name.

Two mechanics belong with those tests. **Resize mid-stream changes the WIDTH only.** Reflow is a
claim about width, so width is what the claim needs — but the resize started out width-only for a
second reason, a fragility of the emulator underneath both drivers: a scroll region the program set
straight after the resize (DECSTBM, which bubbletea uses for its scrolling area) could name a row
past the end of a buffer that had already shrunk, and `x/vt` indexed it without clamping. `Screen`
now clamps it at the source ([Frame](#frame)), so the height shrink is safe and the width-only
resize rests on the claim alone. T-25's own 60×20 resize is asserted where the session is idle and
nothing is in flight. And **a
live frame is asserted by waiting, not by snapping**: a repaint takes more than one write, so any
single snapshot of a streaming terminal may catch a row half-written. What a reflow must not do is
LEAVE one, so the assertion is that the picture converges within a bounded wait
(`waitWholeStreamRows`) rather than that it was never briefly torn.

The T-03/T-04/T-07 set (`e2e_delegation_test.go`, `e2e_schedule_test.go`) measures **≈ 9.5 s**
under `-race` across five launches, and two of its costs are worth naming because every later block
test inherits them. Reading a line near the END of an expanded block means walking pages, and each
page costs a settle; and the walk only learns it has reached the bottom by pressing once more and
finding nothing painted, which spends `repaintBudget` in full once per walk — forty times `settled`,
ten seconds, a `testtime.Fixed` window because a tighter one ends a walk early on a loaded box and
reads half a block as the whole. A `hang` turn costs nothing — the
stub sleeps until the request's context ends, and killing the program ends it.

The T-06/T-10/T-13 set (`e2e_usage_test.go`, `e2e_approval_test.go`) measures **≈ 9.5 s** under
`-race` across six launches, and its one avoidable cost is worth naming: a subprocess that actually
RUNS under Auto's confinement box costs about five seconds under the race detector, so the Auto half
of T-10 asserts the rung from the footer's mode marker and cancels its pane rather than running the
command. Where a test needs the same prompt more than once — T-13 sends one line five times — one
exchange is told from the next by waiting for the prompt box's idle placeholder, never by waiting
for reply TEXT, which the exchange before it already put on the screen.

The T-12/T-20 set (`e2e_hostile_test.go`, `e2e_width_test.go`) measures **≈ 12 s** under `-race`
across six launches, and the settings pane is most of it: a value two-thirds of the way down the key
registry is reached one arrow at a time, each press waiting for the selection to move, and the width
item opens that pane twice (there and back, T-20 step 7).

The T-15/T-16 set (`e2e_outcome_test.go`, `e2e_livestate_test.go`) measures **≈ 25 s** under
`-race` across seven launches, and the settings pane is again most of it — which is why this set
walks the key list DOWNWARDS (`settingsGoDown`): the rows it wants sit near the top, and the shared
`settingsGoTo` walks up for rows that sit near the bottom. One cost here is not avoidable: the
verdict a CANCELLED delegation's outcome slot carries is written by the replay that closes it, so the
claim costs a relaunch and a `/sessions` restore.

Two rules keep it there. Every wait is a bounded `WaitFor` (`DefaultTimeout`, 60 s at the default
`APOGEE_TEST_TIME_SCALE`) on a condition, never a sleep; and a settle is `settled` — a
`testtime.Fixed` 250 ms — of no bytes, taken only when a frame is about to be captured whole. The second rule has a corollary worth stating, because it is the quiet
way a driver test lies: **`WaitQuiet` is not a wait for a keypress to land**. The screen has been
quiet since before the key was sent, so the check passes at once, on a frame the program has not
answered yet. Wait for the paint the key caused (`awaitRepaint`, or a `WaitText` on what the key
was supposed to produce) and settle after that.

## Test traps

Traps a test author meets that no guard test names. Each was hit for real.

**A test that runs a file it just wrote.** A parallel neighbour that forks while the file is still open for writing hands that fd to its child, which keeps it until it execs (CLOEXEC closes at exec, not at fork); exec'ing the file in that window fails with ETXTBSY, "text file busy" (Go issue 22315). Either plant the file without opening it for writing — a hard link to the test binary, a copy only where the link fails (`plantKeyCommand` in `internal/config` and `cmd/apogee`) — and stay parallel, or write it and run the test serially (`cmd/apogee/update_test.go`'s archive-swap tests). (2026-10-10, docs/plans/archived/2026-10-10 - 00 - windows-channels-and-update-notice-plan.md)

**Assert a child's environment on the captured spec, not on `env`.** A tool test that pins what environment a subprocess gets (the Allow-rule scrub of `CDPATH`, `BASH_ENV`, `ENV`, `BASH_FUNC_*`; PATH scoping) records the spec with `capturedRunHost` (`internal/tools/exec_host_test.go`) and reads it with `envValue`. Running `env` through the shell instead would pass vacuously on a Debian-family host: its `sh` is dash, which drops `BASH_FUNC_*` from its own children's environment whatever apogee passed it. (2026-10-11, docs/plans/archived/2026-10-11 - 00 - allow-rule-hardening-plan.md)

**A path's announced spelling needs a symlink fixture.** A test of how a tool treats a path's announced spelling versus its real path — a scratch dir or a library root reached through a dotfiles-linked home — needs an explicit symlink in its fixture. On Linux `t.TempDir()` is normally already a real path, so a test built on it alone passes there whatever the code does with the spelling; only macOS's symlinked `/tmp` would catch it. Build the link yourself, as `internal/tools`' `TestReadScopeScratchRootIsLive` does with its `dotfiles-home` link (and the `dotfiles-managed ~/.apogee/skills` fixtures beside it), and take the workspace from `tempRoot`, which resolves `t.TempDir()` to its real path so the fence's own spelling is what the assertions compare against. (2026-10-12, docs/plans/archived/2026-10-12 - 00 - regression-and-doc-truth-plan.md)

**A background workflow in an engine test.** Every approval raised inside a background workflow waits in that workflow's own queue, never at a Driver's prompt, and an `internal/agent` test has no Driver to answer it — so a test that runs a background script stage under ask-before hangs on the queued approval. Run it in `domain.ModeAuto` with `&fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}}`, which runs the stage confined with no approval (`TestBackground_RerunFailedRerunsAScriptStageTheTallyDoesNotCount`) (2026-10-14, docs/plans/archived/2026-10-14 - 01 - architecture-review-defects-plan.md).
