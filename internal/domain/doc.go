// Package domain is the ubiquitous language (the glossary) rendered as Go: every
// type, interface, enum, sentinel error, and reaction working-value in Apogee's public
// surface, plus the pure logic intrinsic to those types (Reaction.Validate,
// ConfinementCaps.AutoEligible, the Session envelope and its versioning).
//
// It is the foundational layer of the package layout decided in ADR 0010: the engine
// (internal/agent), the provider (internal/provider), and the platform backends
// (internal/platform) all import domain for these types and never import the root
// apogee package; the root facade re-exports the public ones as aliases. Domain
// depends only on the standard library, so the language has a dependency-free home
// and the invariant "internal/* never imports root" holds at the bottom of the graph.
//
// Naming: "domain", not "core" — the retired "Apogee Core" library term
// (the glossary's "Retired terms") is unrelated to this internal package.
//
// # The files, one line each
//
// Twenty-eight files, grouped by which part of the language each one carries.
//
// The construction surface and the session envelope. config.go is Config, the whole
// construction surface (ADR 0001), plus the mode ladder it opens on — Mode, ParseMode,
// ModeLadder, NextMode, TighterMode — the UserInput a Driver submits, the StepResult it gets back, the
// SkillResolver seam, and the ModelProfile with its three axes: tool-call format, thinking
// channel, and the ToolRosterDelta a profile equips a model with (ADR 0057). uivocab.go is the presentation vocabulary a Driver is CONFIGURED
// with — the spinner styles with their parse, the cursor-shape NAMES with their validator, and
// the PreboundStart a session begins unbound with — homed here for ParseMode's reason, so the
// config layer validates a spelling without importing a renderer (ADR 0043). uiprefs.go is the
// `ui:` block as ONE value — UIPrefs with its defaults, its key names and template-list sweep, the
// glyph-set, notify-mode, stall-after and tools-fold-over parsers, Validate, and the one Set every layer that carries the
// block lands a key through. uikeys.go is that block's key table, every key declared once in
// template order — its landing, spelling, default text and refusal — which UIKeys, AllUIKeys,
// DefaultUIPrefs, Set, Validate and the one-key ValidateUIKey derive from. sidepanelprefs.go is the side panel's share of that vocabulary
// — the show modes, the sections and their modes, the ordered section list's parse and
// canonical spelling, and the width's default, minimum and parser (ADR 0110). stablesystem.go is
// StableSystemMode, the `stable-system-message` key's three states and their parser. session.go is the
// Session envelope, its SessionVersion and DecodeSession; the opaque State payload inside it
// belongs to the engine. errors.go is the sentinel errors the root facade re-exports as vars,
// each carrying the condition that raises it.
//
// The host delegates. approval.go is Approver with its request and decision pair — the
// human-in-the-loop gate on one tool call (ADR 0004, ADR 0012). ask.go is Asker, the
// free-text question delegate ask_user routes to, plus the sub-agent task and name context
// carriers a prompt is labelled with. present.go is Presenter and the presentation ladder's
// request, outcome and method types (ADR 0019). promptslot.go is PromptSlot — the ONE prompt
// a Driver draws, handed to one asking Agent at a time so a depth-0 fan-out cannot orphan a
// human's reply (ADR 0039). naming.go is DelegationNamer and the DelegationNaming the engine
// hands it — the out-of-band naming of a delegation the model left unnamed (ADR 0068).
// events.go is EventSink and every typed Event the loop emits: tokens and reasoning, messages,
// tool calls and results, approvals, delegation lifecycle and naming, Reaction firings, usage,
// audit. usage.go is Usage, the five cumulative counters one agent's accounting travels in on
// every surface that restates a spend, with the Sum a caller rolls agents up by on purpose and
// the latest-wins Adopt every reader of a cumulative stream folds by.
//
// The loop's working values. hooks.go is the substrate a reaction actually touches — Message and
// its wire JSON, Role, ToolDef, Budget, the LoopView / ConversationView interfaces, and the
// message-slice helpers the working values share. request.go is the method-only Request the
// pre-request reactions shape, with NewRequest, RequestState, SamplingParams and MergeSystem;
// response.go is the method-only Response a post-response reaction inspects, with NewResponse
// and FinishReason; conversation.go is the method-only, serializable Conversation a
// history-rewrite reaction edits, with NewConversation and its wire JSON. hookview.go is the unexported read-only
// views backing those interfaces, so a reaction reading loop state can never mutate it.
// exchange.go derives the current Exchange's boundary from the conversation instead of
// caching it, skipping the Interjection that is deliberately not an opening. budget.go is
// the Budget's pure token arithmetic — the ONE chars-to-token conversion every estimator and
// token-gated reader delegates to. advice.go is the advise slot's substrate — the AdviceSpan
// of the provenance ledger a Message carries, the fence rendered from that provenance rather
// than from handler output, the 8 KiB cap, the engine note the engine fences onto a tool
// result under its own header on the same ledger, and the strip that keeps every row out of
// every session record (ADR 0076 D6 and its 2026-09-19 addendum).
//
// The Reaction core. reaction.go is the one vocabulary every seam speaks
// (ADR 0076): the Moment set with its seam and notice halves, the Origin and Class axes of
// the Reaction surface matrix, the Reaction itself with its Validate, the one Outcome shape every
// seam folds to, the sealed Handler in both its kinds — the per-seam Go funcs and the async argv
// and webhook handlers that react to notices — the Generation one live swap carries, and the two
// seam payloads that carry a revision the dispatcher can bracket. seampayload.go is the ONE
// document every fired out-of-process Reaction reads, on either lane — the identity block, the
// per-Moment observe members, the pending call's arguments and the tool result — with the
// ScheduleRef a Firing carries and the APOGEE_REACTION_* variables a one-line script reads
// instead of parsing it.
//
// Tools and confinement. tools.go is the open Tool extension point (ADR 0002) with ToolCall,
// ToolResult, the ToolRegistry, and the marker interfaces the dispatch disposition reads —
// ReadOnlyTool, SubprocessTool, ExternalEffectTool — plus ArgRoleTool, the one per-tool
// argument-role declaration (ArgRole: payload, read-source, prompt, shell-command) the
// dangerous-action guard reads through ArgKeysWithRole, ApprovalScoper, read on the approval
// path rather than by the dispatch disposition, and
// DefaultOffTool, read by the registry assembly when it composes the default menu. It also holds
// FoldArgumentKey, CollidingArgumentKeys and RepeatedArgumentKeys — the one fold every reader of
// an argument object agrees on (the executor's decode matches keys case-insensitively), the check
// that refuses an object naming one parameter under two spellings, and the check that refuses an
// object answering one parameter twice with differing values.
// tooledit.go is the tool stage's pair of reaction working values — ToolCallEdit and
// ToolResultEdit, the revision-bearing wrappers the two tool-stage reactions reshape a pending
// call and a returned result through. toolsummary.go is ToolSummary and its ten variants,
// the structured half of an outcome, written for a host rather than for the model. cwdline.go
// is CwdLinePrefix and StripCwdLine — the shape of the `cwd:` line a subprocess tool opens its
// result with, and the one strip every host-side reader of that result shares, so a host reads
// it without importing internal/tools. readmounts.go is ReadMounts — the read-only trees (disk
// roots, the session scratch dir, virtual mounts) a read tool resolves a path over beside its
// workspace root, and the one contract they share. secretenv.go is SecretEnv — the credential
// scrub as a live, widen-only list the execution tools and the sync Reaction lane read per call —
// and Config.SecretEnvNames, the one reading of it beside the fixed SecretEnvVars. confinement.go
// is the Confiner interface, its capability and box value types, the per-call Confinement / SubprocessPermit context
// carriers (ADR 0012), and the WriteEscapePermit that carries one approved out-of-workspace
// write target (ADR 0049). Those carriers, the ask.go and promptslot.go ones, and the undo,
// console and tasklist keys are listed with their installers, readers and lifetimes in
// docs/design/confinement-execution-contract.md §11, "Per-call context carriers".
//
// The remaining facts about a session. contextfile.go is the workspace context files' report
// — one note per file and the Oversize predicate over their standing cost against the
// window. contextcost.go is the Context cost report — the Turn-1 standing content and tool
// surface, one row per piece with its bytes and token estimate (ADR 0079). workspacename.go
// is the machine-independent rule for whether a configured context-file NAME can only ever
// resolve inside the workspace root, spoken identically by the host's config gate and the
// engine's construction gate (ADR 0023). fingerprint.go is
// ModelFingerprint and its confidence tiers — the identity `apogee probe model` earns a model.
//
// And doc.go this map.
package domain
