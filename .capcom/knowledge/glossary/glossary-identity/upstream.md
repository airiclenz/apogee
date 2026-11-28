---
title: "Upstream: the LLM server that runs the model"
---

**Upstream**:
The LLM server that runs the model — Ollama, llama.cpp, LM Studio, vLLM, or any endpoint
speaking one of the two **Wires** (below) apogee has a codec for: the OpenAI chat-completions surface
(the default) or the Anthropic Messages API. Apogee reaches the Upstream directly through
its `internal/provider/` package; there is no intervening proxy. An `endpoint` host ending in `.local` that
the system resolver cannot find is resolved by apogee itself — an in-process IPv4 mDNS query
(`internal/mdns`), sent up to three times inside a three-second window and tried only after the
system lookup fails — so a release build, which has no cgo
and so no route to the OS's mDNS responder, still reaches a server named by its mDNS name
(ADR 0091). A session is not married to one: the
Heartbeat's Rebind half moves it to another configured server
mid-session (`/server`), unbound until that server's first Beat says what it serves.
The Upstreams apogee knows are exactly the entries of config's **`servers:` list — the single
definition of what servers exist** (one entry = a `name` and an `endpoint`, plus optional keys: an
`api-key` (or `api-key-cmd` / `api-key-env`), a `model` discovery hint, a `wire`, and the per-slot
keys an entry pins about its own server (`context-window`, `max-output-tokens`, `response-reserve`,
`working-window`, `stream-idle-timeout`, `llama-launcher` / `launch-profile`, `request-extra`,
`price`, `vision`, …). `config.ServerEntry` is the full list). The `name` is also the **host alias**
the footer shows, so no
standalone `host-alias:` key exists. A session starts on the entry the `server:` key names — the
last one a `/server` switch chose, recorded automatically — and asks with the picker when that key
is unset or names an entry that is gone; a raw `--endpoint`/`APOGEE_ENDPOINT` override builds an
unlisted, unpersisted entry for one run
(ADR 0036). An entry may also name **Server fallback** entries (`fallback:`), the servers a
seat moves to when that entry's server fails mid-Turn (ADR 0105); a one-run entry has none.
_Avoid_: "the model server", "the backend".
