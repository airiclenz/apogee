---
title: "Thinking effort (how hard a model thinks): the emit-side dial on the Model profile's thinking axis"
---

**Thinking effort** (how hard a model thinks):
The **emit-side dial** on the Model profile's thinking axis — `off | low |
medium | high`, widened by the levels real servers report to `minimal`, `xhigh` and `max` (and
`none`, which the OpenRouter dialect spells for `off`) — carried to the server in whichever
**wire dialect** that endpoint speaks: llama.cpp's `chat_template_kwargs`, OpenRouter's
`reasoning` object, or OpenAI/Groq's top-level `reasoning_effort` — and, on a `wire: anthropic`
entry, the Messages API's `output_config.effort`, a spelling that wire fixes (no `effort-dialect:`
may stand beside it; ADR 0078). **Absent means send nothing**:
the request stays byte-identical, and a model whose template reads no dial simply ignores a sent
one. The anthropic wire is the exception: no effort there still sends the no-effort thinking shape
its model accepts (`thinking: disabled`, or the lowest rung for a model that refuses disabled).
Whether the dial exists at all is **detected passively**, from the discovery payloads the
heartbeat already fetches — a `/props` chat template that mentions the kwarg, or a `/v1/models`
`reasoning` object naming the model's own levels, whose **shape**, not its presence, picks the
dialect: OpenRouter's keys (`supported_efforts`, `default_effort`) its `reasoning` object, Splash's
(`thinks`, `efforts`, `default`) the template kwargs, `thinks: false` no dial, and any other
object no tell (ADR 0060's 2026-11-02 amendment) — never by probing; a `servers:` entry's
`effort-dialect:` key forces the dialect for a provider that advertises no such tell. What the
next request will actually carry reads in the **footer**, and `/effort` opens a **picker** of
the levels this model reports; on a model with no dial the footer segment and the menu row are
both absent. The dial resolves as its **own half of the thinking axis**: a profile entry that
spells only `effort:` keeps the channel style the layer below carries, so dialling a shipped
model's effort never drops its parsing
(ADR 0058).
A session can overlay the resolved profile with the **`/effort` override** — the human's "keep it
brief" intent, which rides above whatever profile each model switch resolves, is never persisted,
and is dropped only when a switch binds a model whose reported levels exclude it. Effort is
**configuration, not a Reaction** — it holds under Bypass. One engine rule can stand over it for a
while: under `reasoning-off-after-stall` (off by default, taken away by Bypass) a reply of reasoning
only — a **stall**, which also covers a reply cut off at the output cap that showed little but
reasoning and no complete tool call — makes the Agent's requests ask for `off` until its next
file-changing tool call or the Exchange's end, without touching either layer (`adr-0050-amend-1220`,
`adr-0050-amend-1221`). With `reasoning-off-until-exchange-end` on as well (also off by default),
a file-changing call no longer ends it, only the Exchange's end does. A server that refuses `off` ends
it under either key. Under the same `reasoning-off-after-stall`, a profile's
`thinking: cut-tokens` starts a stall early: a reply that reasons up to that many tokens, by apogee's own
estimate, and has shown no text is **cut**, and the same request is sent again asking for `off`, at most
once per Turn (`adr-0050-amend-1224`). The deliberate contrast is the
Thinking channel: the channel says what the reasoning stream *is* and how
apogee parses it; effort says how much of it to ask for. See
ADR 0050 and
ADR 0060.
_Avoid_: "reasoning effort" as the term (that is a wire kwarg's spelling, not the concept),
"thinking budget" (llama.cpp's `--reasoning-budget` is a launch flag — launcher territory, not
this per-request dial; `cut-tokens` is no budget either, since no server is told of it),
"/thinking" for the command (that verb opens the Thinking pane; `/effort` is this dial's).
