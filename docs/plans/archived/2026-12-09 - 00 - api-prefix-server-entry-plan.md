# Plan: `api-prefix:` — a server entry whose API has no `/v1`

**Goal:** a `servers:` entry can name the path prefix of its standard API (default `/v1`), so a server such as GitHub Copilot (`https://api.githubcopilot.com`, serving `/chat/completions` and `/models`) works for chat, discovery, the heartbeat, `apogee probe`, `/server`, fallback and delegations. Discovery reads Copilot's context-window field, and a 4xx with a JSON error body is shown as its message and code.

**Date:** 2026-12-09
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 8b58e291e
**Closes:** copilot-server-support

**Sources:**
- `.capcom/issues/copilot-server-support.md` (measured Copilot behaviour)
- ADR 0078 (wire as a per-entry codec; Decision 6 fixes discovery at `GET /v1/models`), ADR 0083 §4 (entry facts travel through `upstreamBinding` / `cmd/apogee/dial.go`), ADR 0021 (probe report), ADR 0085 (per-entry opaque options precedent)
- `docs/manual/configuration.md` §The servers you run models on

**Ratified design calls** (owner, 2026-12-09):
- **Key:** optional per-entry `api-prefix:`, default `/v1`; `api-prefix: /` means no prefix. No detection or 404 fallback.
- **Reach:** the prefix applies to the standard paths of both wires (`chat/completions`, `models`, `messages`). llama.cpp's `/props` is not prefixed and keeps today's join (endpoint + `/props`).
- **Error text:** for any server, a 4xx whose body is JSON with a non-empty string `error.message` renders as `<message> (<error.code>)` (the ` (<code>)` part only when `error.code` is a non-empty string) in place of the raw body; any other body renders as today.
- **Error metadata:** an error.metadata object is appended as ` (metadata: …)`, sanitised and capped (owner, 2026-12-09).

**Standing requirements:**
- skills: coding-standards
- This machine (Pi): never run `go test -race` over a whole package or pattern; narrow with `-run`, prefix `GOMEMLIMIT=2GiB`, never two test runs at once. Pass this on to every sub-agent.
- Model-facing tests script `internal/stubllm`; never an `httptest` upstream closure (`capcom know show adr-0062-amend-1118`).
- Any deviation from item text lands as a dated NOTES line under the item.

**Out of scope:** the Responses API (`unsupported_api_for_model` models); Copilot token exchange or extra request headers; a built-in Copilot login; the stubllm `Recorder` and capture proxy's `/v1`-only rule; the llama-launcher (its entries keep the default).

**Regression check (2026-12-09, 8b58e291e):**
- 1: recast (plan-wide zero-value rule: zero prefix = `/v1`, `/` = none; full-path constants kept); guard folded (Copilot window switch on `DiscoveredModel`, script.go added to Files)
- 2: recast (provider option maps ""→`/v1`, `/`→none; full-path constants kept); guard folded (`capabilities` decoded as raw JSON; prefix joined in `selectCodec`)
- 3: recast (no default filled into `ServerEntry`; `/` stored as `/`; legacy-key fold test)
- 4: guard folded (zero = `/v1`; Files corrected; prefix in `UpstreamSpec`/`DelegationTarget` bindings, not `RebindSpec`)
- 5: guard folded (heartbeat.go / heartbeat_test.go; `observeServer` and `firingInputs.beat`; dial_test `want` values)
- 6: guard folded (zero = `/v1` in `probe.Inputs`; `Discovery` path field; discovery_test.go and probemodel.go added)
- 7: guard folded (extract from raw then sanitise; metadata rendered as `wireError.render` does); supersedes the "byte-identical" doc comments of `StatusError.Error` and `upstreamStatusText` (internal/provider/client.go)
- 8: guard folded (`upstreamHome` untouched; home written as `wireHome` does; observable online marker)
- 9: guard folded (every manual `/v1/…` path sentence; probe.md added; amendment names ADR 0078 decisions 6 and 8)
- 1 (round 2): recast (Goal and Approach state the rule itself: unset/empty = `/v1`, `/` = none)
- 2 (round 2): recast (Goal and Approach: unset/"" → `/v1`, `/` → none, other values trailing-slash-trimmed; suffix constants added beside the kept full-path constants)
- 3 (round 2): recast (Goal and Approach: zero value = `/v1`, `/` stored as `/`, only trailing slashes trimmed; no `/` → "" normalisation); guard folded (tag `yaml:"api-prefix,omitempty"`, so a migrated entry renders no `api-prefix` line)
- 5 (round 2): guard folded (Acceptance `-run 'Prefix|Binding|TestDial_'` covers `TestDial_UpstreamSpecCarriesTheDialFields`)
- 7 (round 2): guard folded (owner-ratified metadata rendering: ` (metadata: <compact JSON>)` only for a present, non-null `error.metadata`; whole text sanitised and capped)

## 1. stubllm serves its routes under a configurable prefix — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the Copilot window "switch" is an int field `DiscoveredModel.MaxContextWindowTokens` (yaml `max_context_window_tokens`), a third window spelling beside `ContextLength`/`NCtxTrain`, rendered only under `capabilities.limits.max_context_window_tokens`; scripting it alone yields no `context_length`. `modelsReply.discovered()` reads it back too, so a recorded Copilot list keeps its window.
NOTES (2026-12-09): `WithAPIPrefix` also trims trailing slashes from a non-root prefix (`/api/` serves `/api/models`), matching the rule item 2 states for the provider.

**What:** Recast at the regression check (2026-12-09).
**Goal:** a `stubllm.Server` can be told an API prefix (unset or empty = `/v1`; `/` = none) and then answers `GET <prefix>/models`, `POST <prefix>/chat/completions` and `POST <prefix>/messages`, keeps `GET /props` at the root, and counts any other path as a stray; its models reply can report a model's window as Copilot does (`capabilities.limits.max_context_window_tokens`, no `context_length`).
**Approach (assumed at the header base):** add an option on the server (e.g. a field or functional option beside the existing constructor) read by `Server.Handler` when it registers routes; an unset or empty prefix means `/v1` and `/` means none, so the default keeps today's four routes byte-for-byte. Add a per-model switch to the models reply that emits the window only under `capabilities.limits.max_context_window_tokens`.
**Regression guard.** Plan-wide zero-value rule — the empty/zero prefix means `/v1` everywhere (stub, provider, ServerEntry, domain.Config, UpstreamSpec, DelegationTarget, upstreamBinding, probe inputs); "no prefix" is spelled `/` and never as the zero value. The stub's prefix option follows that rule (zero = `/v1`, `/` = none). Keep the existing exported/unexported path constants the recorder, capture proxy, replay and existing tests compare against meaning the full `/v1` paths; add new suffix names for composition.
Also: the Copilot window switch is a yaml field on `DiscoveredModel` (internal/stubllm/script.go), which `openAIModels` renders as `capabilities.limits.max_context_window_tokens` with `context_length` omitted.
**Files:** internal/stubllm/server.go, internal/stubllm/wire.go, internal/stubllm/script.go, internal/stubllm/server_test.go
**Read first:** internal/stubllm/server.go — Handler, settings, Option, modelsPath, handleModels; internal/stubllm/wire.go — openAIModels;
internal/stubllm/script.go — DiscoveredModel; internal/stubllm/log.go — Strays
**Tests:** a stub with prefix `/` answers `/models` and `/chat/completions`, 404s and records `/v1/models` as a stray; the default stub (no option) is unchanged and records no stray on `/v1/models`; the Copilot-shaped models reply carries the window only under `capabilities`.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/stubllm/`
**Commit:** `feat(stubllm): serve the standard routes under a configurable API prefix`

## 2. provider Client composes its paths from an API prefix and reads Copilot's window — ✅ DONE (2026-12-09)

NOTES (2026-12-09): consequential edit — internal/provider/wire_openai.go: made necessary by the chat path now defaulting to the API prefix joined to `/chat/completions` (the `openaiCodec.path` doc comment named `defaultChatPath` as the default)
NOTES (2026-12-09): `anthropicCodec.path()` falls back to `anthropicMessagesPath` when the codec was built without a Client-supplied path, so the bare `&anthropicCodec{}` the existing wire tests construct keeps its `/v1/messages` endpoint; `WithChatPath` now leaves `chatPath` empty unless set, and `selectCodec` fills it from the prefix

**What:** Recast at the regression check (2026-12-09). Depends on item 1.
**Goal:** `provider.Client` takes an API prefix option (unset or empty = `/v1`; `/` = none; a trailing slash is ignored) and every standard request — chat on both wires and model discovery — goes to `baseURL + prefix + <standard path>`; `/props` stays at `baseURL + /props`. Discovery takes a model's window from `capabilities.limits.max_context_window_tokens` when `context_length` and `meta.n_ctx_train` are absent.
**Approach (assumed at the header base):** in `internal/provider/client.go` add suffix constants beside the kept full-path `defaultChatPath`/`modelsPath`/`anthropicMessagesPath` (the last in `wire_anthropic.go`) and join them to the Client's prefix — unset or `""` maps to `/v1`, `/` to none, any other value trailing-slash-trimmed; `openaiCodec.path()` / `anthropicCodec.path()` and `discoverModels` use the joined path. `WithChatPath`, when set, still replaces the whole chat path. Extend `modelsResponse` and `toModelInfo` in `discovery.go` with the new fallback, after the existing two.
**Regression guard.** The provider option maps "" (or unset) to `/v1`, `/` to no prefix, any other value with its trailing slash trimmed. Keep `defaultChatPath`, `modelsPath` and `anthropicMessagesPath` meaning the full `/v1` paths for out-of-scope readers; add suffix constants for composing prefixed paths.
Also: decode `capabilities` as `json.RawMessage` (as `reasoning` is) and read the window in a pass of its own, so a malformed `capabilities` costs only the window, never the listing. Join prefix and suffix in `selectCodec` (it runs after all options; `NewClient` defaults `chatPath` before they run), and let only an explicit `WithChatPath` replace the chat path.
**Files:** internal/provider/client.go, internal/provider/wire_anthropic.go, internal/provider/discovery.go, internal/provider/client_test.go, internal/provider/discovery_test.go
**Read first:** internal/provider/client.go — NewClient, selectCodec, WithChatPath, defaultChatPath, modelsPath; internal/provider/wire_anthropic.go — anthropicMessagesPath;
internal/provider/discovery.go — modelsResponse, toModelInfo
**Tests:** over a stub from item 1: prefix `/` streams a chat and discovers models with no stray; default prefix unchanged; anthropic wire with prefix `/` posts to `/messages`; `/props` still asked at the root; a Copilot-shaped listing yields its window; a listing whose `capabilities` is an array or carries a string window still decodes (no window) — served raw by stubllm `Discovery{Status: 200, Body: …}` or the existing `modelsServer` helper; `WithChatPath` set before or after the prefix option still wins.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/provider/`
**Commit:** `feat(provider): build request paths from a per-client API prefix`

## 3. config: the `api-prefix` key on a server entry — ✅ DONE (2026-12-09)

NOTES (2026-12-09): canonicalAPIPrefix keeps a value made only of slashes (`//`) as `/` rather than trimming it to "" (which would silently mean `/v1`); validation checks run in the Goal's order (leading `/`, whitespace, `?`/`#`, `..` segment), so a value with several defects is refused for the first.

**What:** Recast at the regression check (2026-12-09).
**Goal:** `ServerEntry` carries `api-prefix` (`yaml:"api-prefix,omitempty"`); an absent or empty key — the stored zero value — means `/v1`; a bare `/` is stored as `/` and means none; only trailing slashes are trimmed. A value that does not start with `/`, or holds whitespace, `?`, `#` or a `..` segment, is refused at startup as `apogee: servers: entry <n> ("<name>"): api-prefix: <reason>`. The key is not reported as unknown.
**Approach (assumed at the header base):** add the field to `ServerEntry` in `internal/config/config.go`, tagged `yaml:"api-prefix,omitempty"`; validate in `ValidateServers` next to the `wire` / `effort-dialect` checks; trim trailing slashes in `canonicaliseServers`, keeping a bare `/` as `/` (`/v1/` → `/v1`); the zero value stays `""` and means `/v1`. Unknown-key detection is by yaml tag (`walkUnknownKeys`), so a tagged field suffices. `servers` is `ClassGlobalOnly`: no project-config work.
**Regression guard.** Never fill a default into ServerEntry: the zero value stays "" and means `/v1`; canonicaliseServers trims only trailing slashes and keeps a bare `/` as the stored "no prefix" spelling (so `api-prefix: /` is stored as `/`, `/api/v2/` as `/api/v2`). Add a test that folding a legacy-key config (foldLegacyKeys / serversAppended) still succeeds.
Also: tag the field `yaml:"api-prefix,omitempty"` like every other optional ServerEntry key, so `renderServerEntry` (configmigrate.go) — and the `launcherEntryBlock` refusal text — never writes `api-prefix: ""`; the byte-exact fold tests (`TestMigrateLegacyConfigFoldsTheQuadruple`, `TestMigrateLegacyConfigFoldsTheHooksBlock`) stay unchanged.
**Files:** internal/config/config.go, internal/config/config_test.go, internal/config/configmigrate_test.go
**Read first:** internal/config/config.go — ServerEntry, canonicaliseServers, ValidateServers; internal/config/configmigrate.go — foldLegacyKeys, renderServerEntry, launcherEntryBlock;
internal/config/configmigrate_test.go — TestMigrateLegacyConfigFoldsTheQuadruple; internal/config/unknownkeys.go — walkUnknownKeys
**Tests:** absent stays `""` (read as `/v1`); `/` stored as `/`; `/api/v2/` → `/api/v2`; each refused shape with its exact message; no unknown-key notice for `api-prefix`; folding a legacy-key config still succeeds and the migrated entry carries no `api-prefix` line.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/config/`
**Commit:** `feat(config): add the api-prefix key to a server entry`

## 4. engine: the prefix travels with the upstream into every dial — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the shared helper assertServedOnItsPrefix (one request served, no strays) lives in construct_test.go and is reused by the switch and routed-spawn tests; the routed test seeds the parent with prefix `/api/session`, so a child that inherited the parent's prefix would land in the target stub's Strays.

**What:** Depends on item 2.
**Goal:** `domain.Config`, `agent.UpstreamSpec`, `agent.DelegationTarget` and the agent's server binding carry the API prefix, and the engine's dial options pass it to `provider.NewClient`, so the session, a `/server` switch and a routed sub-agent all dial with the prefix of the server they are on.
**Approach (assumed at the header base):** add one field to each carrier; `serverBinding.applyTo` copies it; `dialOptions(cfg)` in `internal/agent/construct.go` adds the item-2 option. `rebind.go` and `subagent.go` reach it through `dialOptions`; check they build no Client by another route.
**Regression guard.** Apply the regression-2 guards: zero field = `/v1`, `/` = none, so dialOptions may forward the field unconditionally; Files are internal/agent/serverbinding.go, internal/agent/rebind.go, internal/agent/delegationtarget.go, internal/domain config file, internal/agent/construct.go and their tests (no internal/agent/upstream.go); the prefix is present ("" included) in UpstreamSpec.binding and DelegationTarget.binding and absent in RebindSpec.binding; Tests say "a SwitchUpstream and a routed delegation" (Rebind never dials), include a move off a `/` server back to a default one, and extend bindingCells/cellsOf in serverbinding_test.go for the new cell.
**Files:** internal/domain/config.go, internal/agent/construct.go, internal/agent/serverbinding.go, internal/agent/rebind.go, internal/agent/delegationtarget.go, internal/agent/construct_test.go, internal/agent/serverbinding_test.go, internal/agent/switchupstream_test.go, internal/agent/routedspawn_test.go
**Read first:** internal/agent/construct.go — dialOptions; internal/agent/serverbinding.go — serverBinding, applyTo, UpstreamSpec.binding, DelegationTarget.binding, RebindSpec.binding;
internal/agent/serverbinding_test.go — bindingCells, cellsOf
**Tests:** a SwitchUpstream and a routed delegation to a prefix-`/` server stub reach `/chat/completions` (stub strays empty); a move off a `/` server back to a default one reaches `/v1/chat/completions`; a default server is unchanged; `bindingCells`/`cellsOf` in serverbinding_test.go cover the new cell.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Prefix' ./internal/agent/`
**Commit:** `feat(agent): carry a server's API prefix into every dial`

## 5. host: the binding and the heartbeat take the entry's prefix — ✅ DONE (2026-12-09)

NOTES (2026-12-09): re-derived from the assumption that the firingInputs.beat test seams live in headless_test.go and daemon_test.go — neither holds one any more (both only name observeServer in comments); the seam's implementations are schedule.go (the session's own beat), entryrank_test.go, naming_test.go and wire_firing_test.go, so those take the new trailing `apiPrefix string` parameter and headless_test.go / daemon_test.go are untouched.
NOTES (2026-12-09): internal/heartbeat/heartbeat.go needed no code change — NewMonitor already takes a variadic option tail, and the guard puts provider.WithAPIPrefix in upstreamBinding.Monitor; only its doc comment now names the prefix among the per-server options.
NOTES (2026-12-09): probeDial and the discovery-only upstreamBinding literal in cmd/apogee/probemodel.go are left for item 6, which owns probe.Inputs' prefix field and lists probemodel.go in its Files.

**What:** Depends on items 3 and 4.
**Goal:** every host-side producer of an `upstreamBinding` (`bindingOfEntry`, `bindingOfTarget`, `bindingOfConfig`) carries the entry's prefix, and each projection — `Client()`, `Monitor()`, `fillDial`, `upstreamSpec`, `delegationTarget` — passes it on, so boot, the heartbeat, `/server`, fallback, delegations, firings, naming and title calls all use it.
**Approach (assumed at the header base):** add the field to `upstreamBinding` (cmd/apogee/upstream.go) and one line per projection in `cmd/apogee/dial.go` (ADR 0083 §4). `heartbeat.NewMonitor` gains the item-2 option in its options list. `liveSettings.firingBinding` copies the entry, so it follows the field.
**Regression guard.** NewMonitor lives in internal/heartbeat/heartbeat.go and its tests in heartbeat_test.go — correct Files and Tests; the zero-value rule of item 1 applies to upstreamBinding.
Also: the rule covers every `upstreamBinding` literal and every Monitor/Client built from entry facts (`grep -n 'upstreamBinding{' cmd/apogee/*.go`): thread the prefix through `observeServer` and `firingInputs.beat` (wire_firing.go) and their test seams in headless_test.go, daemon_test.go and wire_firing_test.go; the option goes in `upstreamBinding.Monitor`. Update the `want` values of `TestDial_BindingsOfEachSource` and `TestDial_UpstreamSpecCarriesTheDialFields` in the same commit.
**Files:** cmd/apogee/upstream.go, cmd/apogee/dial.go, cmd/apogee/wire_firing.go, internal/heartbeat/heartbeat.go, cmd/apogee/dial_test.go, cmd/apogee/wire_firing_test.go, cmd/apogee/headless_test.go, cmd/apogee/daemon_test.go, internal/heartbeat/heartbeat_test.go
**Read first:** cmd/apogee/dial.go — bindingOfEntry, bindingOfTarget, bindingOfConfig, Monitor; cmd/apogee/upstream.go — upstreamBinding;
cmd/apogee/wire_firing.go — observeServer, firingInputs.beat; internal/heartbeat/heartbeat.go — NewMonitor
**Tests:** a table test over every projection asserts the prefix survives (the `want` values of `TestDial_BindingsOfEachSource` and `TestDial_UpstreamSpecCarriesTheDialFields` carry it); a one-shot Firing beat (`observeServer`) on a prefix-`/` entry asks `/models`; a heartbeat (heartbeat_test.go) against a prefix-`/` stub reports online with the stub's model.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Prefix|Binding|TestDial_' ./cmd/apogee/` and `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/heartbeat/`
**Commit:** `feat(apogee): pass a server entry's API prefix to every client the host builds`

## 6. probe: discovery and its report follow the prefix — ✅ DONE (2026-12-09)

NOTES (2026-12-09): internal/provider/client.go gains a one-line exported accessor, `(*Client).ModelsPath()` (apiPath(modelsSuffix)); probe.Discover sets Discovery.ModelsPath from the client it dials with, so the report names the request the binary actually made instead of re-implementing provider's unexported resolveAPIPrefix rule in the probe package (a second owner of the prefix rule).
NOTES (2026-12-09): probe.Discover's new parameter is appended last — Discover(ctx, endpoint, apiKey, wire, apiPrefix) — and the new Discovery field is named ModelsPath; its zero value renders /v1/models through Discovery.modelsPath() and the defaultModelsPath constant in host.go.
NOTES (2026-12-09): the Tests line's command-level claims live in files the item's Files did not list — cmd/apogee/probe_test.go (TestProbeCommandDiscoversUnderTheEntrysAPIPrefix) and cmd/apogee/probemodel_test.go (TestProbeModelLabelDiscoveryAsksUnderTheEntrysAPIPrefix, plus an `api-prefix:` line in the writeProbeConfig helper); both script stubllm with WithAPIPrefix("/"). The probe model test ignores the command's outcome (no battery replies are scripted) and asserts the paths the stub saw; it fails with the probemodel.go change reverted.
NOTES (2026-12-09): cmd/apogee/dial_test.go's TestDial_ProbeDialCarriesTheDialFields now asserts the prefix too ("three" → "four" dial fields in its comment).
NOTES (2026-12-09): consequential edit — internal/probe/doc.go: made necessary by the models probe now asking GET <prefix>/models (its package map said GET /v1/models twice).

**What:** Depends on item 5.
**Goal:** `apogee probe` and `apogee probe model` discover on `<prefix>/models`, and the probe report names the path it asked: `GET /v1/models answered` for a default entry (unchanged) and `GET /models answered` for `api-prefix: /`, and the same for the `did not complete` line.
**Approach (assumed at the header base):** add the prefix to `probe.Inputs`, set by `upstreamBinding.probeDial`; `probe.Discover` (internal/probe/discovery.go) passes it to its own `NewClient`; the hard-coded `"GET /v1/models …"` strings in internal/probe/host.go take the joined path.
**Regression guard.** The zero-value rule of item 1 applies to probe.Inputs.
Also: `probe.Discover`'s two callers in internal/probe/discovery_test.go follow any signature change. `Host.upstreamLines` stays pure over `Host.Discovery`: add a `Discovery` field naming the path asked, whose zero renders `/v1/models`. Copy the binding's prefix into the label-discovery `upstreamBinding` literal in cmd/apogee/probemodel.go.
**Files:** internal/probe/discovery.go, internal/probe/host.go, internal/probe/host_test.go, internal/probe/discovery_test.go, cmd/apogee/dial.go, cmd/apogee/probemodel.go
**Read first:** internal/probe/discovery.go — Discover, Discovery; internal/probe/host.go — Inputs, Gather, Host.upstreamLines; cmd/apogee/dial.go — probeDial;
cmd/apogee/probemodel.go — label discovery; internal/probe/discovery_test.go — TestDiscoverSendsAPIKey
**Tests:** a probe against a prefix-`/` stub reports `GET /models answered`; the default report text is byte-identical to today's; `apogee probe model`'s label discovery on a prefix-`/` entry asks `/models`.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/probe/` and `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Probe' ./cmd/apogee/`
**Commit:** `feat(probe): discover and report on a server entry's API prefix`

## 7. A 4xx JSON error is shown as its message and code — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the extraction is a new function, `errorBodyText(f fault, raw []byte)` in internal/provider/client.go, called by both `statusError` and `statusDelta` before `sanitize`; `upstreamStatusText` stays the one renderer and receives the already-shaped text, so its signature is unchanged. The wire capture (`observeWire`) still records the sanitised raw body, not the shaped text.
NOTES (2026-12-09): a context-overflow 4xx keeps its raw body in the shown text ("apogee: context window exceeded: <raw body>"), since the item's goal names only the `upstream HTTP <status>:` form and internal/agent's overflow tests pin the raw-body text; classification reads the raw body in every case.
NOTES (2026-12-09): `StatusError.Body` now holds the shaped text for a JSON 4xx (its field comment says so); no caller outside internal/provider reads `Body`, and the in-package callers only check `strings.Contains` on the message, which the shaped text keeps.
NOTES (2026-12-09): verification on this box ran the two new tests plus TestRespond_StatusErrorCarriesCode, TestStatusError_EmptyBodyNamesTheStatus, TestErrorBody_MarkerPastCapNeverClassifies, TestRespond_SanitizesAPIKey and TestRespond_ContextOverflow under -race (all pass); the Acceptance command's whole-package race run was refused by the session's permission classifier, so the verifier must run it. A static sweep of every test that scripts a 4xx JSON `error` object body found none that asserts the raw JSON text.
NOTES (2026-12-09): discovery's non-200 (`discoveryStatusError`) is unchanged: it builds its StatusError without a body, so the new shaping does not reach it.

**What:**
**Goal:** a 4xx upstream answer whose body is JSON with a non-empty string `error.message` reads `apogee: upstream HTTP <status>: <message> (<code>) (metadata: <error.metadata as compact JSON>)` — ` (<code>)` only when `error.code` is a non-empty string, ` (metadata: …)` only when `error.metadata` is present and non-null — on the streamed and blocking paths alike; every other body, and every 5xx, reads exactly as today. Overflow detection (`isContextOverflow`) still sees the raw body.
**Approach (assumed at the header base):** extend `upstreamStatusText` in internal/provider (shared by `statusDelta` and `statusError`/`faultError`) to extract the two fields before sanitising and capping; classification keeps reading the raw body.
**Regression guard.** Extract from the raw bounded body in `statusError` and `statusDelta`, then `sanitize()` the extracted message (a key echoed in `error.message` stays `[REDACTED]`), keeping `upstreamStatusText` the one renderer for both surfaces. Owner ratified 2026-12-09: the rendering is `<message> (<code>) (metadata: <error.metadata as compact JSON>)`, the metadata part only when `error.metadata` is present and non-null, the whole text sanitised and capped as the raw body is today (cf. `wireError.render`, wirejson.go), so OpenRouter's `metadata.raw` is not lost. Supersedes the "byte-identical to the historical form" claim in the doc comments of `StatusError.Error` and `upstreamStatusText` (internal/provider/client.go): update both in the same commit.
**Files:** internal/provider/client.go, internal/provider/stream.go, internal/provider/reliability_test.go (or a new `_test.go`); internal/provider/doc.go only if a file is added
**Read first:** internal/provider/client.go — upstreamStatusText, StatusError.Error, statusError, faultError, sanitize; internal/provider/stream.go — statusDelta;
internal/provider/wirejson.go — wireError.render; internal/stubllm/script.go — HTTPReply
**Tests:** Copilot's `model_not_supported` body → `apogee: upstream HTTP 400: The requested model is not supported. (model_not_supported)`; a body without `code`; a non-JSON body and a 500 unchanged; an overflow 400 still classified as overflow; a key echoed in `error.message` renders `[REDACTED]`; an OpenRouter 429 with a numeric `code` and `metadata.raw` keeps its metadata. Bodies are scripted with stubllm `HTTPReply`, not an `httptest` closure.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/provider/`
**Commit:** `feat(provider): show a 4xx JSON error as its message and code`

## 8. A full Turn against an unprefixed server, end to end — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the smoke script drives only its first step (the list_dir Turn), so the test does not call AssertConsumed; it asserts the stub answered a chat request and logged no strays instead.
NOTES (2026-12-09): mutation check — the same test with `api-prefix: /v1` against the unprefixed stub fails (footer "offline", "server offline — … model discovery: upstream HTTP 404"), so the assertions discriminate.

**What:** Depends on items 5 and 6.
**Goal:** a driven TUI session on a `servers:` entry with `api-prefix: /` over a stub serving only unprefixed routes shows the server online, runs a Turn with a tool call to completion, and leaves the stub's strays empty.
**Approach (assumed at the header base):** model the test on `TestE2ESmokeInProcess` (cmd/apogee/e2e_smoke_test.go): `upstreamHome` writes the entry, the stub from item 1 is started with prefix `""`, and the `testdata/stubllm/smoke.yaml` script drives the tool call.
**Regression guard.** Leave `upstreamHome` alone (33 call sites); write the home in e2e_apiprefix_test.go the way `wireHome` (cmd/apogee/e2e_wire_anthropic_test.go) does and launch with `launchTUIOn`. "Online" is observed as a `GET /models` in `stub.Probes()`, then no `offline` footer label and no "server offline" note in the frame. Under item 1's zero-value rule the stub is started with prefix `/`, not `""`.
**Files:** cmd/apogee/e2e_apiprefix_test.go
**Read first:** cmd/apogee/e2e_wire_anthropic_test.go — wireHome; cmd/apogee/e2e_support_test.go — launchTUIOn, e2eHome; cmd/apogee/e2e_smoke_test.go — TestE2ESmokeInProcess;
cmd/apogee/testdata/stubllm/smoke.yaml; internal/stubllm/log.go — Server.Strays, Server.Probes; internal/tui/heartbeat.go — offlineNote
**Tests:** the new e2e test.
**Acceptance:** `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestE2EAPIPrefix' ./cmd/apogee/`
**Commit:** `test(apogee): drive a Turn on a server with no /v1 prefix`

## 9. Docs: `api-prefix`, a Copilot section, and ADR 0078's amendment — ✅ DONE (2026-12-09)

NOTES (2026-12-09): the manual's `/v1/…` path sentences now say `<api-prefix>/…` with `/v1/…` named as the default — configuration.md's effort-dial paragraph (two `/v1/models` mentions), the `wire:` sentence (`/v1/messages`, `/v1/models`) and the `model:` paragraph, and probe.md's opening report paragraph; `/props` is stated as never under the prefix.
NOTES (2026-12-09): the Copilot section's `model_not_supported` bullet says only that some listed models answer it (the issue's measurement does not establish why); the example model is `gpt-4.1`, the one the issue measured working on both seats.

**What:** Depends on items 6 and 7.
**Goal:** the manual documents `api-prefix` in the servers paragraph and has a `### GitHub Copilot notes` section beside `### OpenRouter notes`, and ADR 0078 carries a dated amendment saying discovery asks `<prefix>/models`.
**Approach (assumed at the header base):** in docs/manual/configuration.md, extend the paragraph starting "`endpoint` is required; `api-key` (or …" with `api-prefix`. The Copilot section shows `endpoint: https://api.githubcopilot.com`, `api-prefix: /`, `api-key-cmd: gh auth token` (with `--user <login>` for a second account), and a `model:` (the listing's first id may not be a chat model). It also says the window comes from the listing, that Responses-only models are refused with `unsupported_api_for_model`, and that whether a corporate seat may be used from another client is the user's call. Add the amendment as Note `adr-0078-amend-1209` under `adr-0078` (`capcom know add`), named on the record's Status line and its reading-order list.
**Regression guard.** Every manual sentence naming `/v1/models`, `/v1/messages` or `/v1/chat/completions` as the path apogee asks says `<api-prefix>/…` (default `/v1`); find them with `grep -rn '/v1/' docs/manual README.md` (configuration.md and probe.md today). `adr-0078-amend-1209` names decisions 6 and 8 and states the rule for all three standard paths (`chat/completions`, `models`, `messages`), with `/props` unprefixed.
**Files:** docs/manual/configuration.md, docs/manual/probe.md, .capcom/knowledge/decisions/adr-0078.md, .capcom/knowledge/decisions/adr-0078/adr-0078-amend-1209.md
**Read first:** docs/manual/configuration.md — servers `endpoint` paragraph, ### OpenRouter notes; docs/manual/probe.md — opening report paragraph;
.capcom/knowledge/decisions/adr-0078.md — Status line, reading-order sentence; .capcom/knowledge/decisions/adr-0078/adr-0078-decision.md — decisions 6, 8;
.capcom/knowledge/decisions/adr-0078/adr-0078-amend-1002b.md — amendment format
**Tests:** none (docs).
**Acceptance:** `capcom check` and `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Docs|Manual' ./cmd/apogee/`
**Commit:** `docs: document api-prefix and the GitHub Copilot setup`
