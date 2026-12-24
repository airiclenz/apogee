package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/processing"
	"github.com/airiclenz/apogee/internal/provider"
)

// toProviderRequest drains the post-hook req onto the provider seam's wire shape — the
// translation boundary between the loop's domain state and the domain-free provider.Request
// (ADR 0010). It carries messages (with tool calls + tool-call IDs, load-bearing for a
// multi-Turn tool exchange, and an assistant message's signed reasoning blocks under the replay
// rule — replayedThinking, and a user message's images under the vision rule — projectedImages),
// the tool menu, the sampling a pre-request hook shaped, and the resolved Thinking effort
// (requestEffort — override ▸ profile ▸ nothing, or off while a stall holds) in the wire dialect the bound SERVER reads it in
// (a.effortDialect, committed by Rebind — ADR 0060), and whether the call yields a loading
// server's wait to the seat's fallback resolver (yieldsLoadingWait); the provider wire has no
// carrier for SetExtra fields yet (response_format is a Phase-4 concern).
func (a *Agent) toProviderRequest(req *domain.Request) provider.Request {
	st := req.State()
	msgs := st.Messages
	tools := toProviderTools(st.Tools)

	// A non-native tool-call format learns its tools from a text menu + emission instructions,
	// not the wire tools array (D2/D3/D4): render the block over THIS request's (mode-filtered)
	// menu, fold it into the system channel (domain.MergeSystem — one merged system message, the
	// same shape the Request's own injections take), and suppress the native array — sending both
	// would double-tell the model in two formats, and a template without tool support can error
	// on the array. The block is wire-only: it never enters domain history, the snapshot, or any
	// event — the merge runs on State()'s copy of the messages, ahead of the projection below, and
	// the Request itself is untouched. A native/zero profile renders "" (processing.InstructionsFor),
	// so the request is byte-identical — no injection, no suppression.
	if block := a.toolInstructions(st.Tools); block != "" {
		msgs = domain.MergeSystem(msgs, block)
		tools = nil
	}
	// The same rule covers the history: a non-native profile's past calls ride in their message's
	// content in the profile's own format (foldedToolCalls), never as native tool calls the
	// request offers no tools for. It is keyed on the profile format, not on the block above — an
	// empty-menu request (a wrap-up Turn) renders no block yet still carries its history's calls.
	foldCalls := !processing.IsNative(a.textParser)

	messages := make([]provider.Message, 0, len(msgs))
	for _, m := range msgs {
		if foldCalls {
			m = a.foldedToolCalls(m)
		}
		content, images := a.projectedImages(m)
		messages = append(messages, provider.Message{
			Role:           string(m.Role),
			Content:        content,
			ToolCalls:      toProviderToolCalls(m.ToolCalls),
			ToolCallID:     m.ToolCallID,
			ThinkingBlocks: a.replayedThinking(m, st.Model),
			Images:         images,
		})
	}

	return provider.Request{
		Model:          st.Model,
		Messages:       messages,
		Tools:          tools,
		Sampling:       toProviderSampling(st.Sampling),
		ThinkingEffort: toProviderEffort(a.requestEffort()),
		EffortDialect:  a.effortDialect,
		// Per call, so a seat that moved onto an entry with or without a `fallback:` list answers
		// for the entry it is on now (yieldsLoadingWait).
		SkipLoadingWait: a.yieldsLoadingWait(),
	}
}

// imageOmittedFormat is the text an image becomes on a request to a server without vision: one
// line per image, naming it, so the model still learns an image was attached.
const imageOmittedFormat = "[image omitted: %s]"

// projectedImages returns the content and wire images m goes out with, under the vision rule:
// a message without images is its content alone; on a server whose entry opts into vision
// (a.cfg.Vision) every image rides the wire beside the unchanged content; on any other server no
// image is sent and each is replaced by an imageOmittedFormat line appended to the content. The
// replacement is wire-only — history keeps the images, so a later request to a vision server
// still sends them.
func (a *Agent) projectedImages(m domain.Message) (string, []provider.Image) {
	if len(m.Images) == 0 {
		return m.Content, nil
	}
	if a.cfg.Vision {
		images := make([]provider.Image, 0, len(m.Images))
		for _, img := range m.Images {
			images = append(images, provider.Image{MediaType: img.MediaType, Data: img.Data})
		}
		return m.Content, images
	}
	lines := make([]string, 0, len(m.Images)+1)
	if m.Content != "" {
		lines = append(lines, m.Content)
	}
	for _, img := range m.Images {
		lines = append(lines, fmt.Sprintf(imageOmittedFormat, img.Name))
	}
	return strings.Join(lines, "\n"), nil
}

// thinkingBlocksExtra is the Extra key a committed assistant message keeps the reply's signed
// reasoning blocks under (assistantMessage), beside reasoning_content; its value is a
// signedThinking. Like every Extra it rides the session snapshot as a top-level sibling.
const thinkingBlocksExtra = "thinking_blocks"

// signedThinking is the value stored under thinkingBlocksExtra: the reply's opaque reasoning
// blocks, verbatim and in reply order, and the model the request that produced them named — the
// one model a replay may go to.
type signedThinking struct {
	Model  string            `json:"model"`
	Blocks []json.RawMessage `json:"blocks"`
}

// replayedThinking returns the signed reasoning blocks m carries for a request naming model, under
// the replay rule: only on the anthropic wire (a.cfg.Wire, "" folding to openai), and only when
// model is the very model that produced them — a signature is bound to its model, so another
// model would refuse the block, and the openai wire has no carrier for it. Anything else — no
// blocks, a non-assistant message, another model or wire, a value that does not decode — returns
// nil: the blocks stay in history and are dropped from the request silently, which is the rule,
// not a fault to surface.
func (a *Agent) replayedThinking(m domain.Message, model string) []json.RawMessage {
	if m.Role != domain.RoleAssistant || provider.WireFor(a.cfg.Wire) != provider.WireAnthropic {
		return nil
	}
	raw, ok := m.Extra(thinkingBlocksExtra)
	if !ok {
		return nil
	}
	var stored signedThinking
	if err := json.Unmarshal(raw, &stored); err != nil || stored.Model != model {
		return nil
	}
	return stored.Blocks
}

// resolvedEffort resolves the Thinking effort the USER asks for (requestEffort is what a request
// carries, which a stall can hold at off), in the one order ADR 0050
// fixes: the session override (SetEffortOverride) when a user stated one, else the bound model's
// profile, else nothing at all. The last rung is the wire anchor — no override and no profile
// entry means no effort key is emitted, so an out-of-the-box request stays byte-identical to the
// pre-effort loop. It is resolved per request rather than latched at construction, so a mid-run
// /effort lands on the next request, and it is deliberately blind to Bypass: how hard the model
// thinks is configuration, not a Reaction (SetEffortOverride).
func (a *Agent) resolvedEffort() domain.ThinkingEffort {
	if override := a.effortOverrideValue(); override != "" {
		return override
	}
	return a.cfg.Profile.Thinking.Effort
}

// requestEffort is the Thinking effort the next request carries: the user's (resolvedEffort), except
// that it is off while a stall holds (ReasoningPaused — ADR 0050, amendment 2026-12-20). The override
// is read per request and stored nowhere, so the user's setting is never touched and applies again
// on the first request after the stall ends.
func (a *Agent) requestEffort() domain.ThinkingEffort {
	if a.ReasoningPaused() {
		return domain.EffortOff
	}
	return a.resolvedEffort()
}

// ReasoningPaused reports whether this Agent's requests ask for reasoning off because a reply of the
// open Exchange was reasoning only, cut off at the output cap having shown little else, or ended past
// its model's reasoning limit: the stall latch is set (turnLifecycle.reasoningStalled),
// `reasoning-off-after-stall` is on and Bypass off, and the bound server reads the off rung as no
// reasoning (offMeansOff). The user's effort stands untouched beside it (ThinkingEffort), so a
// Driver showing the effort in force asks both.
//
// It is safe to call from another goroutine while a Step runs: the latch is atomic, and the two
// locks are taken one after the other, never nested.
func (a *Agent) ReasoningPaused() bool {
	if !a.turns.stalled() || !a.reasoningOffAfterStall() {
		return false
	}
	a.bindMu.RLock()
	defer a.bindMu.RUnlock()
	return a.offMeansOff()
}

// ReasoningPausedUntilExchangeEnd reports whether reasoning is off (ReasoningPaused) and a
// file-changing call will not bring it back, because `reasoning-off-until-exchange-end` is on. A
// Driver that says when the user's effort applies again asks this. Safe to call from another
// goroutine, as ReasoningPaused is.
func (a *Agent) ReasoningPausedUntilExchangeEnd() bool {
	return a.ReasoningPaused() && a.reasoningOffUntilExchangeEnd()
}

// toProviderEffort maps the domain effort onto the provider's own vocabulary at this translation
// boundary — the provider package holds no domain import (ADR 0010) — exactly as toProviderSampling
// maps the sampling knobs. The two vocabularies are the same eight names spelled twice, one per
// side of the boundary (ADR 0060's widened set), so the mapping is a conversion under a guard
// rather than a table.
//
// It is TOTAL: anything outside the named levels maps to "", which emits nothing on the wire, so a
// value that somehow slipped past the config loader's enum degrades to the model's own template
// default rather than to a template error mid-Turn.
func toProviderEffort(e domain.ThinkingEffort) provider.Effort {
	switch e {
	case domain.EffortOff, domain.EffortNone, domain.EffortMinimal, domain.EffortLow,
		domain.EffortMedium, domain.EffortHigh, domain.EffortXHigh, domain.EffortMax:
		return provider.Effort(e)
	default:
		return ""
	}
}

// toProviderDialect maps the domain effort dialect onto the provider's own vocabulary at this
// translation boundary, the mirror of toProviderEffort above and for the same reason: the provider
// package holds no domain import (ADR 0010), so the two vocabularies are the same five words
// spelled twice, one per side.
//
// It is TOTAL: anything outside the named dialects maps to the zero provider.EffortDialectNone,
// which is the historical chat_template_kwargs shape — so a value that somehow slipped past the
// config loader's enum degrades to the wire apogee spoke before the dialect seam existed rather
// than to an unknown shape mid-Turn.
func toProviderDialect(d domain.EffortDialect) provider.EffortDialect {
	switch d {
	case domain.EffortDialectKwargs, domain.EffortDialectReasoning,
		domain.EffortDialectOpenAI, domain.EffortDialectOff:
		return provider.EffortDialect(d)
	default:
		return provider.EffortDialectNone
	}
}

// toDomainDialect maps a provider effort dialect back onto the domain's vocabulary — the inverse of
// toProviderDialect above, and the direction Rebind needs: a RebindSpec states the newly bound
// server's dialect in the provider's words, and the Config it is mirrored onto is spelled in the
// domain's.
//
// It is TOTAL for the same reason its inverse is: anything outside the named dialects maps to the
// zero domain.EffortDialectNone, so the Config field this feeds stays one the enum recognises
// (EffortDialect.Valid) whatever reaches it.
func toDomainDialect(d provider.EffortDialect) domain.EffortDialect {
	switch d {
	case provider.EffortDialectKwargs, provider.EffortDialectReasoning,
		provider.EffortDialectOpenAI, provider.EffortDialectOff:
		return domain.EffortDialect(d)
	default:
		return domain.EffortDialectNone
	}
}

// toolInstructions renders the non-native profile's wire-only tool menu + emission instructions
// for menu (this request's mode-filtered tool menu) — the emit-side mirror of the parse seam's
// ParserFor (processing.InstructionsFor). A native/zero profile or an empty menu renders "". The
// error path is unreachable at runtime: an unknown tool-call format fails construction via
// ParserFor before any request is built, so a defensively-caught error degrades to no injection
// (the request keeps the native array) rather than propagating up the no-error wire seam.
func (a *Agent) toolInstructions(menu []domain.ToolDef) string {
	block, err := processing.InstructionsFor(a.cfg.Profile, menu)
	if err != nil {
		return ""
	}
	return block
}

// toolSurface is what a request's tool surface sends and weighs: on a native profile the tools
// array, on a text-tool profile the rendered instruction block toProviderRequest folds into the
// system channel in the array's place (the array is then never sent). chars is the one figure
// every request measure counts for the surface — the request room's weight and left, the fresh
// share, the predictive guard (requestRoom, requestroom.go), calibration (streamResponse) and
// ContextCost's one tool row — so no two measures disagree on what the menu weighs.
type toolSurface struct {
	chars  int  // the characters the surface sends
	isText bool // the surface is the text-tool instruction block, not the native tools array
}

// nativeToolSurface is menu sent as the native tools array, measured PromptChars-style (name,
// description and schema per tool).
func nativeToolSurface(menu []domain.ToolDef) toolSurface {
	return toolSurface{chars: domain.PromptChars(nil, menu)}
}

// toolSurfaceOf is the tool surface a request offering menu sends under this Agent's profile: the
// rendered instruction block when toolInstructions renders one (a non-native profile with a
// non-empty menu), else the native tools array.
func (a *Agent) toolSurfaceOf(menu []domain.ToolDef) toolSurface {
	if block := a.toolInstructions(menu); block != "" {
		return toolSurface{chars: len(block), isText: true}
	}
	return nativeToolSurface(menu)
}

// foldedToolCalls returns m with its tool calls written into its content in the bound profile's
// format (processing.RenderToolCall), one call after another and a blank line apart from the
// text, and its ToolCalls cleared — the projection the "never double-tell" rule asks of a
// prompted-format request, whose model learned its calls as text and is offered no native tools.
// The fold is wire-only: it works on the State() copy, so history keeps the calls. A message
// without calls, or a profile that renders nothing (native or zero — a defensively-caught render
// error included, unreachable once ParserFor accepted the profile), comes back unchanged.
func (a *Agent) foldedToolCalls(m domain.Message) domain.Message {
	if len(m.ToolCalls) == 0 {
		return m
	}
	parts := make([]string, 0, len(m.ToolCalls)+1)
	if m.Content != "" {
		parts = append(parts, m.Content)
	}
	for _, call := range m.ToolCalls {
		text, err := processing.RenderToolCall(a.cfg.Profile, call)
		if err != nil || text == "" {
			return m
		}
		parts = append(parts, text)
	}
	m.Content = strings.Join(parts, foldedCallSeparator)
	m.ToolCalls = nil
	return m
}

// foldedCallSeparator is the blank line foldedToolCalls sets a folded call apart from the
// message's text and from the call before it.
const foldedCallSeparator = "\n\n"

// toProviderToolCalls maps domain tool calls onto the provider's "function" wire shape so
// an assistant message's tool calls survive the round-trip back to the Upstream (nil ⇒ nil).
func toProviderToolCalls(calls []domain.ToolCall) []provider.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]provider.ToolCall, 0, len(calls))
	for _, c := range calls {
		out = append(out, provider.ToolCall{
			ID:       c.ID,
			Type:     "function",
			Function: provider.FunctionCall{Name: c.Tool, Arguments: string(c.Arguments)},
		})
	}
	return out
}

// toProviderTools maps the domain tool menu onto provider tool specs (nil ⇒ nil).
func toProviderTools(defs []domain.ToolDef) []provider.ToolSpec {
	if len(defs) == 0 {
		return nil
	}
	specs := make([]provider.ToolSpec, 0, len(defs))
	for _, d := range defs {
		specs = append(specs, provider.ToolSpec{
			Name:        d.Name,
			Description: d.Description,
			Parameters:  d.Schema,
		})
	}
	return specs
}

// toProviderSampling maps the two sampling knobs a hook may set onto the provider shape;
// the provider's other knobs (TopP/TopK/RepeatPenalty) stay unset (server default).
func toProviderSampling(p domain.SamplingParams) provider.Sampling {
	return provider.Sampling{Temperature: p.Temperature, MaxTokens: p.MaxTokens}
}
