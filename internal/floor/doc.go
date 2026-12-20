// Package floor is the Floor guards: the engine behaviour that changes only what the model sees
// after its own failure, or shapes the request without steering it. A guard needs no per-model
// proof and cannot regress Bypass, so — unlike a catalogued Mechanism — it is not a nudge the bench
// switches on for a small model but plain behaviour every model runs with (ADR 0071).
//
// The package is PURE POLICY. Each guard is a function over the values the engine already holds — a
// *domain.Response, a *domain.Request, a domain.LoopView and the tool call about to run — returning
// what should change and whether it should. It fires no hook, holds no state between calls, reads
// no clock and touches no filesystem; the seams that call it, the live on/off gate and the events a
// firing emits all live in internal/agent (floorguards.go). That split is internal/agent/prune.go
// over internal/context's: the wiring is the engine's, the decision is the package's.
//
// The floor is text-only: a guard reads a message's Content and tool calls, never its image parts
// (domain.Message.Images), so an image a user attached neither trips a guard nor feeds one.
//
// One deep module, one direction: internal/floor imports internal/domain for the values it reads
// and internal/context for the shared context arithmetic, and nothing else in the tree — never
// internal/agent, never internal/tools, never the root module path (ADR 0010).
//
// Every guard is opted out of individually through domain.FloorConfig, whose ZERO VALUE keeps all
// seven ON: the fields are Disable… bools, so an embedder that constructs a bare Config still gets
// the floor, and only a deliberate `<key>: false` in config.yaml takes one away.
//
// # The files, one line each
//
// The substrate. toolnames.go is the tool-name spelling families — the read family and the
// apogee-complete file-mutation superset — and the two predicates composed from them. The write
// predicate and the superset's member names also have exported faces (IsFileMutatingTool,
// FileMutatingToolNames), the seam the cross-package coverage test in internal/agent reads them
// through so this package can keep its no-internal/tools rule above; the engine's own question
// "has this conversation made a file-mutating call" goes through emptyreply.go's
// HasFileMutatingCall instead, and "did this reply make an intact one" through its
// HasIntactFileMutatingCall.
// conversation.go is the read-only history scans a guard asks its question with: the path a call
// targets, how many assistant messages there are, whether the model wrote recently, narrated last,
// ever used a tool at all, or is making progress. readerror.go answers whether a committed result
// was a FAILED read (the tool's own marker first, an anchored first-line sniff only for a record
// older than that marker) and canonicalises a path for cross-Turn comparison. intent.go is the
// lexical action-vs-analysis classifier the tool-use enforcer gates on. closingshape.go is the
// delegate report-shape classifier — a closing text read as a report or as one of four non-report
// shapes (tool-call markup, a file dump, a grep dump, narration) — kept here so internal/agent's
// capped path and the TUI read one judgment of the same text; it gates no guard. correction.go
// renders the model-facing correction a repair guard hands back with its retry. prompts.go embeds
// the guards' fixed prose from prompts/*.txt and loads one asset by name.
//
// The guards. repair.go is the tool-call repair guard — an unknown tool, malformed arguments or a
// missing required parameter answered with the correction the Turn re-streams with, a call naming a
// tool the engine has but the menu withdrew left to the mode that withdrew it. loopbreak.go is
// the tool-loop breaker — a response repeating the previous Turn's exact calls, or closing an exact
// A-B-A-B alternation on identical results, WITHIN THE CURRENT EXCHANGE, answered with the directive
// that names the repeat and steers at the remaining work. tooluse.go is the tool-use
// enforcer — a second narration where an action was asked for answered with the correction that
// lists the menu and tells the model to call one of it. emptyreply.go is the empty-response
// recovery — a reply carrying neither text nor a tool call answered with the completion-check
// nudge — and holds EmptyRetryLine, the context-aware line the Turn's later retries send instead
// under `empty-retry-ladder`. It also holds FirstWriteNote, the request-tail note the ship-off key
// `first-write-nudge` sends until the Agent's first file write: no Floor guard and no Reaction, since
// it steers before any failure, housed here beside the ladder's write line because both read the
// same write predicate and name the same tool. readcache.go is the read cache — a re-read of a file already read successfully, with no
// write to it and no non-read-only tool call since, capped to a header-only slice so the copy
// already in the conversation stands.
// resultcap.go is the tool-result cap — every older tool result that has outgrown its fraction of
// the Budget trimmed to the shared head/tail elision in the projected request, the conversation
// itself untouched. salvage.go is the tool-call salvage guard — a reply that carries no wire call
// but wrote one out as JSON in its text read back as the call the model meant, and the text handed
// on without the block it salvaged.
//
// And doc.go this map.
package floor
