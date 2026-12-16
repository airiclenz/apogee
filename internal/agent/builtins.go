package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/floor"
	"github.com/airiclenz/apogee/internal/processing"
)

// The engine's builtin Reactions: the seven Floor guards (ADR 0071, ADR 0076 D1) and, behind its
// own switch, the context-fill notice (ADR 0077). The step-budget notice is NOT one of them: it
// is an engine note appendToolResult applies structurally (stepnotice.go). Each guard is a domain.Reaction of engine
// origin and shape-view class, holding a thin handler that calls the unchanged internal/floor
// policy function. The policy stays in internal/floor byte-for-byte; what lives here is only the
// engine's half — when the guard is consulted, what its firing is called, and what it books.
//
// They are built into Agent.builtins at construction and are never entries of Config.Reactions:
// a builtin fires FIRST at its Moment. A Floor guard is never switched off by Bypass, which is
// the whole difference between the floor a model always gets and everything armed above it; the
// fill notice is the builtin Bypass does switch off, because it is class advise — it steers the
// model rather than correcting what it sees — and Bypass is the promise that nothing of that
// class speaks (ADR 0077 D1, bypassSkips).
//
// The ladder is an ENABLE SET (ADR 0076 A8): a guard whose gate is off — or the notice while its
// switch is off — is ABSENT from the slice buildBuiltins returns rather than
// present-and-self-skipping, so no handler consults a Floor gate at fire time. The firing
// sequence is identical either way — a disabled guard booked nothing before — and the ladder is
// rebuilt from the live Generation whenever its Floor or a notice switch moves (SetReactions),
// so a guard switched off stops at the next Moment, one switched back on arms again, and nothing
// already corrected is undone.

// floorGuard is one row of the Floor-guard table: the guard's key (its config key and the id its
// builtin fires under, floorguards.go), the one Moment it is consulted at, the action its firing is
// booked under, and the handler that binds it to an Agent. The handler is a func of the Agent rather
// than a value because a package-level table cannot hold a bound *Agent method: each row is resolved
// against the Agent when the ladder is built (buildBuiltins). The gate that reads the row's opt-out
// off the live Floor is not a column here: it is joined on the key from internal/domain's id→field
// table (floorGates), the one place a guard's id is paired with its FloorConfig field.
type floorGuard struct {
	key     string
	moment  domain.Moment
	action  string
	handler func(*Agent) domain.Handler
}

// floorGuards is the engine's table of the seven Floor guards, in the order they fire. guardIDs
// (floorguards.go) and buildBuiltins are both derived from it, and its key set is held to
// internal/domain's Floor-guard table at init (floorGates) — the table the config keys and
// cmd/apogee's settings rows are derived from too — so a guard added or renamed here without its
// domain row stops the build's first run rather than going ungated.
//
// Within post-response the order is ratified (ADR 0071): tool-call salvage, then the tool-loop
// breaker, tool-call repair, empty-response recovery and the tool-use enforcer — the coarser "you
// are going in circles" judgment before the finer "this call is malformed" one, then the two
// recoveries for a Turn that produced no usable call at all.
//
// SALVAGE IS FIRST for a reason of its own: it does not correct the response, it COMPLETES it —
// a call the model wrote as JSON in its text is put back on the response as a call — so it asks
// for no retry and does not stop the leg. Running it first is what makes the four below judge
// the response the model MEANT, so a Turn whose only call was written into the text is answered
// by dispatching that call rather than by a retry the model did not need.
//
// The four retry guards share one adapter (detailedRetryGuard, which three of them reach through its
// detail-less form retryGuard) around their internal/floor policy:
//
//   - The tool-loop breaker (floor.ToolLoopBreak): a Turn repeating the previous Turn's tool calls
//     verbatim, or closing an exact A-B-A-B alternation on identical results, is re-streamed with
//     a directive naming what it has already tried.
//   - Tool-call repair (floor.ToolCallRepair): a malformed or hallucinated call is re-streamed with
//     a correction naming what was wrong with it. It judges against the whole registry
//     (registeredToolNames), not this Turn's menu, so a call the mode merely WITHDREW is left for
//     that mode to answer — which is why its row closes over the Agent where the loop breaker and
//     the enforcer take the policy function bare.
//   - Empty-response recovery (floor.RecoverEmpty): a Turn that produced neither text nor a call is
//     re-streamed with a nudge rather than faulting the Exchange — or, under `empty-retry-ladder`,
//     with a context-aware line on its later retries (recoverEmpty), which is why its row closes
//     over the Agent too. It is the one retry guard that books a Detail: the id of the text the
//     retry sent (floor.EmptyRetryNudge, floor.EmptyRetryLadderWrite or floor.EmptyRetryLadderAct).
//   - The tool-use enforcer (floor.EnforceToolUse): a model narrating a second consecutive
//     text-only Turn, having never called a tool, is re-streamed with a correction naming the
//     tools it was offered.
var floorGuards = []floorGuard{
	{
		key:    guardToolCallSalvage,
		moment: domain.MomentPostResponse,
		action: guardActionSalvage,
		handler: func(a *Agent) domain.Handler {
			return domain.PostResponseFunc(a.salvageToolCall)
		},
	},
	{
		key:    guardToolLoopBreaker,
		moment: domain.MomentPostResponse,
		action: guardActionRetry,
		handler: func(*Agent) domain.Handler {
			return retryGuard(floor.ToolLoopBreak)
		},
	},
	{
		key:    guardToolCallRepair,
		moment: domain.MomentPostResponse,
		action: guardActionRetry,
		handler: func(a *Agent) domain.Handler {
			return retryGuard(func(resp *domain.Response) (string, bool) {
				return floor.ToolCallRepair(resp, a.registeredToolNames())
			})
		},
	},
	{
		key:    guardEmptyResponseRecovery,
		moment: domain.MomentPostResponse,
		action: guardActionRetry,
		handler: func(a *Agent) domain.Handler {
			return detailedRetryGuard(a.recoverEmpty)
		},
	},
	{
		key:    guardToolUseEnforcer,
		moment: domain.MomentPostResponse,
		action: guardActionRetry,
		handler: func(*Agent) domain.Handler {
			return retryGuard(floor.EnforceToolUse)
		},
	},
	{
		key:    guardReadCache,
		moment: domain.MomentPreToolExec,
		action: guardActionIntercept,
		handler: func(a *Agent) domain.Handler {
			return domain.PreToolExecFunc(a.cacheRead)
		},
	},
	{
		key:    guardToolResultCap,
		moment: domain.MomentPreRequest,
		action: guardActionCap,
		handler: func(a *Agent) domain.Handler {
			return domain.PreRequestFunc(a.capToolResults)
		},
	},
}

// FloorGuardKeys lists the seven Floor guards' keys in the order they fire — the table's key set,
// exported so the composition root can pin its own key list (the settings rows it loops out of
// domain.FloorGuards) to it without importing the table. The slice is a fresh copy every call.
func FloorGuardKeys() []string {
	keys := make([]string, 0, len(floorGuards))
	for _, g := range floorGuards {
		keys = append(keys, g.key)
	}
	return keys
}

// floorGates joins the engine's guard table to internal/domain's on the guard id: each key maps to
// the accessor of the FloorConfig field that opts that guard out (domain.FloorGuards). The two tables
// must name the same seven ids — a guard here with no domain row would have no gate, and a domain
// row with no guard here would be a switch that switches nothing — so a mismatch panics at init: the
// tables are this build's own.
var floorGates = joinFloorGates()

// joinFloorGates builds floorGates, panicking when the engine's table and the domain's disagree on
// the set of guard ids.
func joinFloorGates() map[string]func(*domain.FloorConfig) *bool {
	domainGuards := domain.FloorGuards()
	gates := make(map[string]func(*domain.FloorConfig) *bool, len(domainGuards))
	for _, g := range domainGuards {
		gates[g.ID] = g.Gate
	}
	if len(gates) != len(floorGuards) {
		panic(fmt.Sprintf("agent: the domain names %d Floor guards, the engine's table %d", len(gates), len(floorGuards)))
	}
	for _, g := range floorGuards {
		if _, known := gates[g.key]; !known {
			panic("agent: Floor guard " + g.key + " has no row in domain.FloorGuards")
		}
	}
	return gates
}

// buildBuiltins returns this Agent's builtin Reactions — the guards gates leaves ON and, when its
// switch is, the context-fill notice — in the order they fire: the floorGuards table's order,
// whose doc gives the reasons, then the notice.
//
// gates is the enable set's input, read ONCE here: a guard whose opt-out is set is skipped over,
// which is the whole of how a Floor gate is honoured now. The relative order of the guards that
// survive is untouched, so switching one off never reshuffles the rest. notice is the
// context-fill notice's switch (Generation.ContextFillNotice, ADR 0077), read the same way: the
// notice belongs after the guards when it is on and is absent otherwise. It is the LAST builtin
// because it is the one that speaks rather than corrects: what it says is measured over the tool
// result as the guards ahead of it left it, since its line measures the result's size.
func (a *Agent) buildBuiltins(gates domain.FloorConfig, notice bool) []armedReaction {
	ladder := make([]armedReaction, 0, len(floorGuards)+1)
	enabled := func(off bool, r armedReaction) {
		if !off {
			ladder = append(ladder, r)
		}
	}
	for _, g := range floorGuards {
		enabled(*floorGates[g.key](&gates), engineBuiltin(g.key, g.action, g.moment, g.handler(a)))
	}
	enabled(!notice,
		classedBuiltin(contextFillNoticeID, actionNotice, domain.ClassAdvise, domain.MomentPostToolResult,
			domain.PostToolResultFunc(a.contextFillNotice)))
	return ladder
}

// retryGuard adapts one retry-shaped Floor policy — given the response, a correction and whether
// it fired — into the post-response handler the retry guards share: detailedRetryGuard for a
// policy that names nothing beside its correction, so its firing's Detail stays empty.
func retryGuard(policy func(*domain.Response) (string, bool)) domain.Handler {
	return detailedRetryGuard(func(resp *domain.Response) (string, string, bool) {
		correction, fired := policy(resp)
		return correction, "", fired
	})
}

// detailedRetryGuard is the one post-response handler the four retry guards share: a policy that
// fired asks for the Turn to be re-streamed with its correction injected, its detail booked as the
// firing's Detail (emitFiring copies it onto the reaction_fired event), and one that did not books
// nothing.
func detailedRetryGuard(policy func(*domain.Response) (correction, detail string, fired bool)) domain.Handler {
	return domain.PostResponseFunc(func(_ context.Context, resp *domain.Response) (domain.Outcome, error) {
		correction, detail, fired := policy(resp)
		if !fired {
			return domain.Outcome{}, nil
		}
		return domain.Outcome{Retry: true, Inject: correction, Detail: detail}, nil
	})
}

// recoverEmpty is the empty-response recovery's policy as the Agent runs it: floor.RecoverEmpty
// decides whether the guard fires, and what it carries is the completion-check nudge.
//
// Under the `empty-retry-ladder` accessor the Turn's later recovery retries carry a context-aware
// ladder line instead of the nudge (floor.EmptyRetryLine): write the first file now, or make the
// next tool call now. The first retry is unchanged either way. The accessor is read here, at fire
// time, so a Bypass switched on after construction stops the ladder at the next fire.
//
// id names the text sent — floor.EmptyRetryNudge or the ladder line's own id — and is booked as
// the firing's Detail, the unhonoured firing past the Turn's retry budget included, so a bench
// reading reaction_fired can tell which text every retry carried.
func (a *Agent) recoverEmpty(resp *domain.Response) (text, id string, fired bool) {
	nudge, fired := floor.RecoverEmpty(resp)
	if !fired {
		return "", "", false
	}
	if a.emptyRetryLadder() {
		if line, lineID, laddered := floor.EmptyRetryLine(resp); laddered {
			return line, lineID, true
		}
	}
	return nudge, floor.EmptyRetryNudge, true
}

// engineBuiltin builds one Floor guard: an engine-origin, shape-view Reaction on the single Moment
// named, booking its firings under action. Every Floor guard is shape-view because that is what
// a guard does — it edits what the model SEES, the response it is about to be judged on or the
// request it is about to be sent.
func engineBuiltin(id, action string, on domain.Moment, handler domain.Handler) armedReaction {
	return classedBuiltin(id, action, domain.ClassShapeView, on, handler)
}

// classedBuiltin builds one builtin of the class named: engineBuiltin's general form, which the
// context-fill notice — engine origin, class advise (ADR 0077) — is the caller of beside it.
//
// The Moment is passed rather than read off the handler because the handler's own seam is
// domain's seal, unexported outside it; Reaction.Validate re-checks the two agree, so a builtin
// wired to the wrong Moment fails the structural test rather than firing in the wrong place.
func classedBuiltin(id, action string, class domain.Class, on domain.Moment, handler domain.Handler) armedReaction {
	return armedReaction{
		spec: domain.Reaction{
			ID:      id,
			Origin:  domain.OriginEngine,
			Class:   class,
			On:      []domain.Moment{on},
			Handler: handler,
		},
		action: action,
	}
}

// salvageToolCall is the tool-call salvage guard (floor.SalvageToolCall): when the model wrote a
// call into its own text, it puts what it read back onto the response — the text stripped of the
// block that held the call, and one appended ToolCall per call written. It asks for no retry:
// salvage completes a response rather than correcting it.
//
// Two gates stand in front of it, both about whether reading the text as a call could be WRONG
// here rather than about whether the model stumbled:
//
//   - Only a NATIVE profile (processing.IsNative). A markdown-fenced or custom-regex profile
//     already extracts a call from the visible text at the parse seam (assembleResponse), so
//     salvaging the same text again would dispatch the call twice.
//   - Never on a tool-less WRAP-UP Turn (turnLifecycle.wrapUp). That Turn is offered no menu at all and
//     its reply is a closing report by construction: a call salvaged out of it would be a call
//     the delegation had already been told it could not make. A wrap-up that kept write_file
//     (wrapUpWriter) is offered exactly that menu, and salvages against it like any other Turn —
//     the one call it may still make is the one worth reading out of its text.
//
// The menu it salvages AGAINST is the REQUEST's — resp.View().Tools(), what this Turn was
// actually offered — and deliberately not registeredToolNames' whole registry, which is the
// repair guard's question. A name the menu withdrew is not a call to run: the mode that withdrew
// it owes the model its own answer, exactly as it does for a native call carrying that name.
//
// The history it salvages AGAINST is the request's conversation, resp.View().Conversation(): a
// block that reproduces a call-shaped object from a prior tool result — a README, a fetched page,
// a child's report — is content the model was shown, and the guard leaves it in the text.
//
// Each salvaged call is given a deterministic Turn-derived ID in the loop's own synthesized
// style (loop.go's text_call_<turn>), extended with the call's position because one Turn's text
// may hold several: snapshot, resume and tests stay stable across runs. The Detail is the
// salvaged tools' names, comma-joined and nothing else — the one fact the reaction's id cannot
// carry, and the value the TUI announces verbatim in every view (transcript.go's addReaction).
func (a *Agent) salvageToolCall(_ context.Context, resp *domain.Response) (domain.Outcome, error) {
	if (a.turns.wrappingUp() && a.wrapUpOutput() == "") || !processing.IsNative(a.textParser) {
		return domain.Outcome{}, nil
	}

	view := resp.View()
	calls, text, fired := floor.SalvageToolCall(resp, offeredToolNames(view), view.Conversation())
	if !fired {
		return domain.Outcome{}, nil
	}

	resp.SetText(text)
	names := make([]string, 0, len(calls))
	for i, call := range calls {
		call.ID = fmt.Sprintf("text_call_%d_%d", a.turns.index, i)
		resp.AppendToolCall(call)
		names = append(names, call.Tool)
	}
	return domain.Outcome{
		Edited: true,
		Detail: strings.Join(names, ", "),
	}, nil
}

// cacheRead is the read cache (floor.CacheRead): a re-read of a file this Exchange already read
// unchanged is narrowed in place, so the model spends its window on what it has not seen. It
// reshapes the pending call through the shared ToolCallEdit, the same wrapper every pre-tool-exec
// reaction writes through, so the loop executes what the cascade left behind.
func (a *Agent) cacheRead(_ context.Context, view domain.LoopView, call *domain.ToolCallEdit) (domain.Outcome, error) {
	if !floor.CacheRead(view, call) {
		return domain.Outcome{}, nil
	}
	return domain.Outcome{Edited: true}, nil
}

// capToolResults is the tool-result cap (floor.CapToolResults): oversized tool results in the
// outgoing request are elided so the request fits. It edits only the PROJECTED REQUEST — the
// conversation keeps every result whole, so a later Turn, a session snapshot and the rendered
// transcript are unaffected by what the model was spared reading again.
func (a *Agent) capToolResults(_ context.Context, req *domain.Request) (domain.Outcome, error) {
	if capped := floor.CapToolResults(req); capped == 0 {
		return domain.Outcome{}, nil
	}
	return domain.Outcome{Edited: true}, nil
}

// offeredToolNames lists the tool names THIS request's menu carried, in the order the model was
// shown them. It is the salvage guard's admissible-name set, for the reason its own doc gives, and
// it is read off the Response's LoopView rather than the registry so that a mode that narrowed the
// menu narrows what can be salvaged with it.
func offeredToolNames(view domain.LoopView) []string {
	tools := view.Tools()
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return names
}

// registeredToolNames lists every tool name the resolved registry holds, WHATEVER the current
// menu shows. It is the fact the tool-call repair guard needs to tell a hallucinated tool from one
// this request's menu withdrew — Plan mode offers only what Plan can run (toolMenu), and a
// delegate's wrap-up Turn is offered nothing at all — because a withdrawn tool's call belongs to
// the mode that withdrew it: the Plan refusal (resolution.go) or the wrap-up drop (step) is the
// answer the model must get, not a correction retry that pre-empts it.
//
// It reads a.tools on the worker goroutine, exactly as toolMenu does, and needs no lock for the
// same reason: a tool-set swap is idle-only (SwapTools). A tool-less Agent lists nothing, which
// leaves the guard its pre-2026-09-03 behaviour — every off-menu name reads as unknown.
func (a *Agent) registeredToolNames() []string {
	if a.tools == nil {
		return nil
	}
	all := a.tools.All()
	names := make([]string, 0, len(all))
	for _, t := range all {
		names = append(names, t.Name())
	}
	return names
}
