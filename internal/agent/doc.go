// Package agent is the embeddable agent loop: it builds requests, calls the
// Upstream, parses responses, dispatches tools, and fires Reactions at the
// loop's seam Moments. It owns the Turn/Step state machine, the serializable
// conversation state, and typed Event emission, and holds no ambient process or
// filesystem state — every state root is injected via Config. Sub-agent
// orchestration (privileges ≤ parent) and the Plan / Ask-Before / Auto modes live
// here too.
//
// In the ADR-0010 layout it is the engine layer: it imports internal/domain for the
// public types and internal/provider for the Responder seam, and never imports the
// root apogee package. The root facade re-exports the Agent handle and forwards New /
// Resume here. See ADR 0001 (embeddable, steppable loop) and ADR 0007 (Step/Turn and
// the quiescent boundary). The real loop body, sub-agents, and modes land in Phase 1;
// P0.6 seeded the single-Turn slice this package now hosts.
//
// # The files, one line each
//
// Thirty files: the handle and its lifecycle, the loop proper, the tool path, and the
// mid-session doors a host opens without tearing the session down.
//
// The handle. agent.go is the Agent type and the surface a Driver holds — New, Resume (and the
// Dialer seam their WithDialer option replaces: the one crossing every provider dial makes), Close,
// Submit, Step, Run, AbortExchange, Snapshot, the one live-generation swap (SetReactions) the
// Bypass and Floor setters wrap, and the setters for mode, compaction,
// context files and the parallel-agent cap. construct.go is newAgent and newDelegateAgent over
// one buildAgent: the validation order every construction path shares — required fields, then
// the ordering-cycle, incompatibility and requirements gates, then the Auto/Confinement gate
// (ADR 0012) — and the two seeders that tell a session root from a delegate built from a
// delegation value. state.go is agentState,
// the v1 payload inside domain's Session envelope, with the encode and the restore that
// rebuilds a quiescent loop from it.
//
// The loop. loop.go is the Step body: arming and building the request, the standing system
// content, file and skill reference resolution, the streamed upstream call, response assembly
// and tool-call parsing, and the post-response retry cap. collect.go is the one consumer of the
// provider's Delta stream — the completion a Turn's reply and the summarizer's call both read,
// with the inline thinking already lifted out — and the observer hook the Turn streams live
// through. reasoningcut.go ends a reply that only reasons once it passes its model's limit: when the
// limit applies, how a streamed reply is weighed against it, and the re-send with reasoning off
// (ADR 0050, amendment 2026-12-24). turn.go is turnLifecycle, the
// Turn/Exchange state between quiescent boundaries (ADR 0007) and the exits that mutate the
// conversation, the settled Exchange's cut note among them (prompts/cancelled-note.txt). floorguards.go is what the Floor guards keep outside internal/floor
// (ADR 0071): the reserved guard ids and the config keys and action labels a guard is known
// by. reactions.go is the Reaction dispatcher that succeeded the
// two ladders it replaced (ADR 0076): the one fire every seam calls, its two legs, the Bypass
// gate, the recover boundary, the revision bracket and the ReactionFiredEvent a firing books.
// builtins.go is the engine's own Reactions — the Floor guards the live generation leaves ON, as
// domain.Reaction values calling the unchanged internal/floor policy (the enable set,
// ADR 0076 A8), and behind its own switch the context-fill notice. fillnotice.go is that
// notice (ADR 0077): the engine's first advise builtin, which tells the model at three rungs how
// far its history has climbed toward the compaction line, as the trailer on the closing tool
// result (prompts/context-fill-notice.txt, prompts/context-fill-wrap-up.txt); stepnotice.go is
// the step-budget notice and its token- and time-budget twins — no Reaction but engine notes,
// structural for every delegate — which tell a child once at three quarters of its step cap, once
// at three quarters of its token budget and once at three quarters of its time limit, to write its
// output, fenced on the closing tool result by appendToolResult (prompts/step-notice.txt,
// prompts/token-notice.txt, prompts/time-notice.txt); delegatelimits.go is the
// delegate's bounds as one table — a row per bound (steps, tokens, time) that every per-bound fact
// reads: which bound tripped, its words on every surface, its snapshot word and its notice. syncexec.go is the SYNC lane's out-of-process executor — the one door a user's
// advise or gate command is spawned through while the loop waits on it, owning the permit, the
// class default deadline, the payload document and the failure report so the seams that call it
// see only (stdout, err). redact.go is the one secret value set output redaction replaces —
// secretValues builds it per use from the scrub's env values, the bound key, the Delegation
// target's key and a delegate's parent set, leaving out (and reporting once) any value under eight
// characters, and liveSecretValues is the read the tools' feed (Config.SecretValues) answers and
// the dispatch redacts every tool result, delegation report and tool-error text with (dispatch.go's
// redactResult).
// sessionadvise.go is the session-start and compaction advise lanes (ADR
// 0076 D6): the advise runs a Session boundary or a fold starts in the background and the join that
// fences their answers ahead of the next user-role message's text — the next Exchange opening, or a
// mid-Exchange fold's overflow bridge. briefing.go is sessionBriefing, which owns a Session
// boundary's pre-first-prompt window, both advise lanes and their joins, and makes the observe
// Runner's session-started and compaction-finished calls. heldledger.go is heldLedger, the pending → delivered record
// the advise lanes keep their runs in. wire.go is the
// translation onto the provider seam: the domain request drained into a domain-free
// provider.Request (ADR 0010). compact.go is conversation compaction — the explicit Compact,
// the auto-compaction trigger and its allocation arithmetic, the emergency fold, the user bridge
// that fold appends and the marker a summary cut at the output cap carries
// (prompts/overflow-bridge.txt, prompts/summary-truncated.txt), and the summarizer's own fixed
// sampling. prune.go is its cheap, non-generative twin: the Turn-boundary trigger that drives
// internal/context.Prune over the committed history and reports the reclaim as a PruneEvent.
// requestroom.go is requestRoom, the one module for a request's measure, the room it leaves, a
// fresh tool result's share of that room, the predictive guard's window check and the elision
// both structural clamps render through.
//
// The tool path. resolution.go computes the per-call Resolution — the complete verdict before
// anything executes: the guardrail floor, the ladder-by-blast-radius table, the confinement
// capability check, and the precomputed fallback for what only run time can reveal.
// dispatch.go executes it: the per-call prepare/run/commit pipeline with width as its one parameter
// (1 for leaves and inline delegations, the Parallel agents cap for a depth-0 group), the
// run/gate/confine/delegate/refuse arms, Approval, result clamping, and the audit records.
// escalation.go is the one answer to whether this Agent offers escalation (ADR 0113): the cell
// predicate — effective Auto, confinement on, a fencing backend — that the tool menu, the
// ignored-argument note and the tool's context all read, and the schema each tool publishes for
// that answer. gate.go is the user's stage of
// that Approver — the gate reactions asked after resolve() and before anything runs, their
// allow/deny/ask protocol, and the fold that lets them tighten the ladder's verdict and never
// loosen it (ADR 0076 D2). secretsguard.go is the commit-secrets pre-check dispatch runs before
// a git_commit resolves: the call's staging replayed into a shadow index and diffed, the pure
// scanner's findings tightening the guard verdict to a forced approval (ADR 0080).
// escalationguard.go is its twin for an escalated terminal call that runs git at all
// (ADR 0113 decision 8, adr-0113-amend-1210): the trust guard that reads the repository's own
// config at the call's workdir and refuses — before any gate — a line that moves first, a config
// it could not read, or a repo-local transport-trust key. builtinrules.go is the stricter matcher
// a built-in Allow rule (ADR 0115) covers a gated `terminal` line by — the built-in `git fetch`
// rule's words, configured remote and step-aside keys, read through the same repo-local config
// read.
// treesnapshot.go is the
// tracked-file mutation floor around subprocess calls — the git-status snapshots taken before
// and after each run and the warning line naming what changed (always on, ADR 0006 class).
// subagent.go is the sub-agent
// orchestrator — a nested Agent whose privileges are the parent's verbatim or stricter, with a
// tool set that is a subset and never an expansion (ADR 0013), composed per spawn as one
// delegation value the constructor copies once. workflowspawn.go is that same recursion point for
// a Workflow's items (ADR 0087): the workflow.Spawner whose children report through a checked
// `finish` receipt, carry the finish block in the delegate report block's place, close a capped
// run on finish alone, and book no ledger row, retention entry or generated name — all but an item
// on the sub_agent path (ADR 0094), which runs the blocking sub_agent path itself (runDelegate,
// subagent.go) and is retained on the top-level Agent like a blocking child. workflowcall.go
// is the blocking fan_out call that runs them: the call's arguments made a checked plan, run over
// the session's workflow store at the dispatch width, and answered with one line per item — or,
// under a cancel, with how many finished and the listing written so far (ADR 0088 D3) — or, where
// the Driver offers the switch, handed to the background manager and answered at once with its id
// and status path; it also answers the `workflow` control call — status, stop, and a message to a
// running background item (ADR 0089 D4). launch.go is the one launch builder a Workflow is wired
// by: a workflowLaunch value — its source a plan, a recipe and its inputs, or a folder to resume,
// its mode blocking or background — built into the Runner, spawner, observer and asker it runs
// under. recipe.go is
// the recipe launch: a leading "/<recipe>" or StartRecipe binds a Recipe's inputs and runs it as a
// Workflow on the opening Step, its script stages through the terminal's own Resolution, and the
// opening message carries the user's line plus the result lines (ADR 0087 D6). background.go is
// the background workflow manager (ADR 0089): the Workflows that run outside any Turn at the
// server's width minus one, one per server at a time with the rest queued, each running off a
// snapshot of the Agent taken at launch (backgroundHost) so the idle-only mutators never race it,
// their gates and questions waiting in its queue, stopped by StopWorkflow and Close — and by a
// ClearContext or RestoreSession unless KeepWorkflows kept them across that boundary — a finished
// one's blocked and faulted items run again — and a failed one resumed — by RerunFailed, and
// carried across a session snapshot as identifiers that ResumeWorkflows starts again; it holds each ended
// one's finish note — one line, or a background sub_agent's lead line and report — until a
// Driver's drain, the Wake that opens an Exchange on it, or the next opening message takes it (ADR
// 0089 D3), and a note still held rides the snapshot too.
// approvalcache.go is the Session's
// allow-for-session memory: the guarded set of cleared keys the approver seam in construct.go owns,
// one per agent tree, so an allow granted anywhere in it is remembered everywhere.
//
// The mid-session doors. interject.go commits the human's remark into the OPEN Exchange at a
// between-Steps boundary, and TakeWorkflowNotes hands a Driver the held finish notes to commit
// there the same way. children.go is that same door one level down: the registry a parent
// publishes its RUNNING sub-agents in, the mailbox each child drains at its own between-Steps
// boundaries, and InterjectChild and InterjectChildNow, which address a child by its run id (ADR
// 0063, ADR 0086) — the second as a message sent now, which skips the child's unstarted
// grandchildren while it waits (ADR 0025, amended 2026-10-05).
// childrun.go is the one lifecycle a child's run goes through on that registry — register, arm,
// Run, disarm, the stop verdict and an optional fold of a stopped child — its teardown, reapChild,
// and the bracket a delegation is booked under around it (childBracket: run id, phase pair,
// recover boundary, ending and ledger row); sub_agent delegation (runSubAgent) runs its child on
// it with fold on, the workflow spawner its item children with fold off, each in a ledger-less
// bracket of its own. childending.go is the one value a delegation's ending is decided as — a
// child's run read through one run switch, a refusal, or a delegation settled before its child
// started — and every word that ending is spelled in elsewhere projects from it:
// the ledger row, the workflow Ending, why undelivered mail never landed, and the typed summary of
// the rendered result. rebind.go swaps every per-model binding together when
// the Upstream's loaded model changes, and moves the session to another server (ADR 0024);
// sharedupstream.go is the one holder an Agent reads its Upstream through, shared by handle between
// a parent and its unrouted children so an Upstream put into it reaches all of them; serverbinding.go is
// the one presence-typed value a model change, a server switch or a routed target states its
// bindings as, with the one pure projection onto a Config. setprofile.go is
// the separate, explicit door for changing the model PROFILE, which Rebind deliberately leaves
// alone (ADR 0037). swaptools.go is the single door for handing the engine a freshly built
// tool registry, so no second registry-mutation path has to exist. delegationtarget.go is the
// Delegation-target latch: the never-idle-gated door a host's second heartbeat pushes the
// Sub-agent server through, held by one handle for a whole agent tree (ADR 0045).
// delegationseat.go is that same server's DISPLAY half — the seat facts the orientation block
// names it by, moved only where the human moves the key (ADR 0069). delegationwidth.go is the one
// module every delegation width is answered from: the width stated to the model, the width a
// batch runs at (seat-aware), the fan-out ceiling, and the far-width stickiness those two doors
// move (ADR 0039, ADR 0069 decision 6). delegationoffer.go is the one value every seat, context and
// background reader asks what the live roster's sub_agent and fan_out offer, read per call through
// tools.OfferOf and never cached. delegationrequest.go is the one decoder of a sub_agent call's
// arguments: the request every seat, step-cap, label and background reader of a call parses once
// against that offer, with its decode, empty-task and seat checks exposed for each path to answer
// in its own order.
// standingblocks.go is the standing system message as one ordered table — each block's render,
// its forgery fences and whether it rides along — that standingSystem composes from and the
// context-file fence is derived from, and the one ride-along-gated walk of it both the seed and
// the Context cost report take. contextcost.go is that report's producer, Agent.ContextCost:
// the Turn-1 standing blocks and the tool surface, wire-faithfully, one row per piece with its
// bytes and token estimate (ADR 0079) — and of the live estimate beside it: ContextEstimate, and
// the between-readings contextReading behind each tool-result append's ContextEstimateEvent.
// contextfiles.go owns the workspace context files' discovery half — the session-scoped cache,
// its loader, and the construction-time name gate. orientation.go composes the engine-owned
// orientation block that rides directly after the prompt on that same standing system message,
// ahead of those files' fenced blocks (prompts/orientation.txt). delegatereport.go is the
// engine-owned block a DELEGATED agent additionally carries between the two — what its final
// reply is for — and the forgery fence that keeps a repo file from spelling it.
// tasklistblock.go is the last engine-owned block on that message: the model's own checklist
// (internal/tasklist), the one part of the standing content that changes within a session —
// left in its tool result, or carried on the request's tail once that is gone, under
// `stable-system-message` (stableSystem, which `auto` answers per server from the endpoint).
//
// And doc.go this map.
package agent
