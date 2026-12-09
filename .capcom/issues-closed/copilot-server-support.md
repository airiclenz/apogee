---
title: "A server entry cannot reach GitHub Copilot: apogee always prefixes /v1"
status: done
type: feature
priority: 2
plan: 2026-12-09 - 00 - api-prefix-server-entry-plan
created: 2026-12-09T09:24:08Z
closed: 2026-12-09T15:23:04Z
reason: "Resolved by plan '2026-12-09 - 00 - api-prefix-server-entry-plan' (archived at 19fb7edfc): per-entry api-prefix for chat, discovery, heartbeat and probe; Copilot context window read from /models; 4xx JSON errors shown as message and code; unprefixed stubllm Turn test; Copilot section in configuration.md."
---

apogee cannot use GitHub Copilot's chat API (`https://api.githubcopilot.com`, OpenAI-compatible) as a `servers:` entry, because the request paths do not match. apogee always appends `/v1/chat/completions` and `/v1/models` to `endpoint` (`internal/provider/client.go` `defaultChatPath`, `modelsPath`). Copilot serves `/chat/completions` and `/models` and answers `404` on the `/v1/...` paths.

Measured 2026-12-09 with the token `gh auth token` holds (a probe script, no apogee):

| Request | Result |
|---|---|
| `GET /models`, bearer = `gh` token, no other header | 200, 43 chat models with context windows |
| `POST /chat/completions`, streamed, with a tool, `gpt-4.1` | 200, the model called the tool |
| same, with no `Copilot-Integration-Id` / editor headers | 200 |
| `GET /v1/models`, `POST /v1/chat/completions` | 404 |
| `GET api.github.com/copilot_internal/v2/token` with the `gh` token | 403 (the token exchange is not needed on this path) |
| `claude-fable-5.1` chat | 400 `model_not_supported` though `/models` lists it |
| corporate seat (a second `gh` account): `claude-sonnet-5.5`, `claude-opus-5.5`, `gpt-4.1` | 200, streamed, tool call made |
| corporate seat: `gpt-6.2-sol`, `gpt-5.3-codex` | 400 `unsupported_api_for_model`: served only on the Responses API, not `/chat/completions` |

So, for an account the `gh` token works for, the only missing piece is the path: `api-key-cmd: gh auth token` already supplies a long-lived key. Other seats (a token from the Copilot editor device login, data-residency `ghe.com` enterprises) may still need the 30-minute token exchange plus extra headers. That is the larger fallback, out of scope until a seat proves to need it.

## Why

Owner request (2026-12-09): use a GitHub Copilot seat as an apogee server without running a translating proxy.

## Design questions

- Shape of the fix: an optional per-entry path base (e.g. `api-path: /`, default `/v1`), or treating a path in `endpoint` as the full API base. It must cover chat, `/models` discovery, the heartbeat and `apogee probe` together.
- `/models` here advertises the window as `capabilities.limits.max_context_window_tokens`. Discovery should read it, or the manual should say to pin `context-window:`.
- A listed model can still be refused (`model_not_supported`, or `unsupported_api_for_model` for Responses-only models; Responses-API support is a separate, larger question, out of scope here). The error should say so plainly, not read like an outage.
- The manual names the policy caveat: whether a corporate seat permits third-party clients is the user's matter.

## Acceptance

- A `servers:` entry pointed at an API without the `/v1` prefix gets chat, model discovery, the heartbeat and `apogee probe` on the right paths. A stubllm test serves only unprefixed paths and shows a full Turn with a tool call.
- An entry that sets nothing keeps today's `/v1` paths, and existing tests pass unchanged.
- `docs/manual/configuration.md` shows a Copilot entry (`endpoint: https://api.githubcopilot.com`, `api-key-cmd: gh auth token`), the context-window note and the policy caveat.
