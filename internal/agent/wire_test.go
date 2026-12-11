package agent

// White-box test for the domain→provider wire projection. It lives in package agent so it
// can call the unexported toProviderRequest directly with a hand-built domain.Request —
// the projection is a pure mapping, so no Step, no fake responder, and no Upstream is needed.

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/processing"
	"github.com/airiclenz/apogee/internal/provider"
)

// TestProviderRequestOmitsInterjected pins the marker as process-local: an interjected user
// message projects onto the wire as an ordinary user message. The projection maps fields
// explicitly (wire.go), so the guarantee holds by construction — this test is what makes a
// future "just copy the struct" refactor fail loudly instead of leaking an Apogee-owned flag
// into a provider request.
func TestProviderRequestOmitsInterjected(t *testing.T) {
	t.Parallel()

	a := &Agent{cfg: domain.Config{Model: "test-model"}}
	msgs := []domain.Message{
		{Role: domain.RoleUser, Content: "the ask"},
		{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Tool: "read_file"}}},
		{Role: domain.RoleTool, ToolCallID: "c1", Content: "contents"},
		{Role: domain.RoleUser, Content: "also check the tests", Interjected: true},
	}
	req := domain.NewRequest("test-model", msgs, nil, domain.Budget{}, 0)

	got := a.toProviderRequest(req)

	want := []provider.Message{
		{Role: "user", Content: "the ask"},
		{Role: "assistant", ToolCalls: []provider.ToolCall{{
			ID:       "c1",
			Type:     "function",
			Function: provider.FunctionCall{Name: "read_file"},
		}}},
		{Role: "tool", ToolCallID: "c1", Content: "contents"},
		// The interjection: same shape as any other user message, no marker.
		{Role: "user", Content: "also check the tests"},
	}
	if !reflect.DeepEqual(got.Messages, want) {
		t.Errorf("projected messages = %+v, want %+v", got.Messages, want)
	}

	// The wire type has no carrier for the marker at all.
	for i := 0; i < reflect.TypeOf(provider.Message{}).NumField(); i++ {
		if name := reflect.TypeOf(provider.Message{}).Field(i).Name; strings.Contains(strings.ToLower(name), "interject") {
			t.Errorf("provider.Message grew field %q — the marker must never reach the wire", name)
		}
	}

	// Belt and braces: no trace of the marker anywhere in the serialized request.
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("Marshal provider request: %v", err)
	}
	if strings.Contains(strings.ToLower(string(encoded)), "interject") {
		t.Errorf("serialized provider request mentions the marker: %s", encoded)
	}
}

// TestProviderRequestCarriesResolvedEffort pins the resolution the projection applies — session
// override ▸ profile ▸ nothing (ADR 0050) — including the anchor at its foot: a session with
// neither asks for no effort at all, so the request stays byte-identical to the pre-effort loop. It
// covers toProviderEffort's whole widened vocabulary too (ADR 0060), the level names being all this
// mapping has to say.
func TestProviderRequestCarriesResolvedEffort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		profile  domain.ThinkingEffort
		override domain.ThinkingEffort
		want     provider.Effort
	}{
		{name: "neither: the anchor", want: ""},
		{name: "profile alone", profile: domain.EffortLow, want: provider.EffortLow},
		{name: "override alone", override: domain.EffortMedium, want: provider.EffortMedium},
		{name: "override beats profile", profile: domain.EffortLow, override: domain.EffortHigh, want: provider.EffortHigh},
		{name: "override off beats a thinking profile", profile: domain.EffortHigh, override: domain.EffortOff, want: provider.EffortOff},
		// The four levels ADR 0060 added to the vocabulary: the mapping is one conversion across the
		// whole eight-name union, so a widened level reaches the wire instead of degrading to "".
		{name: "widened: none", profile: domain.EffortNone, want: provider.EffortNone},
		{name: "widened: minimal", profile: domain.EffortMinimal, want: provider.EffortMinimal},
		{name: "widened: xhigh", profile: domain.EffortXHigh, want: provider.EffortXHigh},
		{name: "widened: max", override: domain.EffortMax, want: provider.EffortMax},
		// And the totality guard the widening must not lose: a level outside the union emits
		// nothing, so a value that slipped past the config loader's enum degrades to the model's own
		// template default rather than to a template error mid-Turn.
		{name: "unknown level emits nothing", profile: domain.ThinkingEffort("extreme"), want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := &Agent{cfg: domain.Config{Model: "test-model"}}
			a.cfg.Profile.Thinking.Effort = tt.profile
			a.SetEffortOverride(tt.override)

			got := a.toProviderRequest(effortTestRequest())
			if got.ThinkingEffort != tt.want {
				t.Errorf("projected effort = %q, want %q", got.ThinkingEffort, tt.want)
			}
		})
	}
}

// TestClearedEffortOverrideFallsBackToTheProfile is the other half of the override contract: the
// zero value is not a fifth level but the removal of the layer, so /effort auto hands the next
// request straight back to the bound model's profile.
func TestClearedEffortOverrideFallsBackToTheProfile(t *testing.T) {
	t.Parallel()

	a := &Agent{cfg: domain.Config{Model: "test-model"}}
	a.cfg.Profile.Thinking.Effort = domain.EffortLow

	a.SetEffortOverride(domain.EffortHigh)
	if got := a.toProviderRequest(effortTestRequest()).ThinkingEffort; got != provider.EffortHigh {
		t.Fatalf("effort under the override = %q, want %q", got, provider.EffortHigh)
	}

	a.SetEffortOverride("")
	if got := a.toProviderRequest(effortTestRequest()).ThinkingEffort; got != provider.EffortLow {
		t.Errorf("effort after clearing the override = %q, want the profile's %q", got, provider.EffortLow)
	}
}

// TestEffortHoldsUnderBypass pins the engine stance: effort is CONFIGURATION, not a Mechanism, so
// Bypass — Mechanisms off, structure on — leaves the emitted effort exactly where it was. Bypass is
// the floor the Mechanisms must beat, and a floor run that silently stopped thinking would not be
// the same agent minus the Mechanisms.
func TestEffortHoldsUnderBypass(t *testing.T) {
	t.Parallel()

	a := &Agent{cfg: domain.Config{Model: "test-model"}}
	a.cfg.Profile.Thinking.Effort = domain.EffortMedium
	a.SetEffortOverride(domain.EffortHigh)

	before := a.toProviderRequest(effortTestRequest()).ThinkingEffort
	swapBypass(t, a, true)
	after := a.toProviderRequest(effortTestRequest()).ThinkingEffort

	if before != provider.EffortHigh || after != before {
		t.Errorf("effort before/after Bypass = %q/%q, want %q both times", before, after, provider.EffortHigh)
	}
}

// effortTestRequest builds the minimal domain.Request the effort projection tests hand in: the
// resolution reads nothing off the request itself, so one user message is enough.
func effortTestRequest() *domain.Request {
	msgs := []domain.Message{{Role: domain.RoleUser, Content: "the ask"}}
	return domain.NewRequest("test-model", msgs, nil, domain.Budget{}, 0)
}

// TestProviderRequestReplaysSignedThinkingOnlyToItsModel pins the replay rule for an assistant
// message's signed reasoning blocks: they go back upstream verbatim only on the anthropic wire and
// only when the request names the model that produced them; for any other model, and on the
// openai wire (named or folded from ""), they are dropped from the request silently.
func TestProviderRequestReplaysSignedThinkingOnlyToItsModel(t *testing.T) {
	t.Parallel()

	blocks := []json.RawMessage{
		json.RawMessage(`{"type":"thinking","thinking":"","signature":"sig-1"}`),
		json.RawMessage(`{"type":"redacted_thinking","data":"opaque"}`),
	}
	resp := domain.NewResponse("the answer", "", nil, domain.FinishStop, nil)
	resp.SetThinkingBlocks("claude-a", blocks)
	msgs := []domain.Message{
		{Role: domain.RoleUser, Content: "the ask"},
		assistantMessage(resp, nil),
		{Role: domain.RoleUser, Content: "next"},
	}

	cases := []struct {
		name   string
		wire   string
		model  string
		replay bool
	}{
		{name: "replayed to the same model on the anthropic wire", wire: "anthropic", model: "claude-a", replay: true},
		{name: "dropped for another model on the anthropic wire", wire: "anthropic", model: "claude-b"},
		{name: "dropped on the openai wire", wire: "openai", model: "claude-a"},
		{name: "dropped on the unnamed wire, which folds to openai", wire: "", model: "claude-a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := &Agent{cfg: domain.Config{Model: tc.model, Dial: domain.Dial{Wire: tc.wire}}}
			req := domain.NewRequest(tc.model, msgs, nil, domain.Budget{}, 0)

			got := a.toProviderRequest(req)

			var want []json.RawMessage
			if tc.replay {
				want = blocks
			}
			if !reflect.DeepEqual(got.Messages[1].ThinkingBlocks, want) {
				t.Errorf("assistant ThinkingBlocks = %s, want %s", got.Messages[1].ThinkingBlocks, want)
			}
			for _, i := range []int{0, 2} {
				if got.Messages[i].ThinkingBlocks != nil {
					t.Errorf("user message %d carries ThinkingBlocks %s, want none", i, got.Messages[i].ThinkingBlocks)
				}
			}
		})
	}
}

// TestProviderRequestImageProjection pins the vision rule at the wire boundary: a server whose
// entry opts into vision gets every image beside the unchanged text, any other server gets one
// `[image omitted: <name>]` line per image in its place and no image at all, and a message
// without images projects identically either way.
func TestProviderRequestImageProjection(t *testing.T) {
	t.Parallel()

	png := domain.Image{Name: "shot.png", MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
	jpeg := domain.Image{Name: "photo.jpg", MediaType: "image/jpeg", Data: []byte{0xff, 0xd8}}
	cases := []struct {
		name   string
		vision bool
		msg    domain.Message
		want   provider.Message
	}{
		{
			name:   "a vision server gets the images beside the text",
			vision: true,
			msg:    domain.Message{Role: domain.RoleUser, Content: "what is this?", Images: []domain.Image{png, jpeg}},
			want: provider.Message{Role: "user", Content: "what is this?", Images: []provider.Image{
				{MediaType: "image/png", Data: png.Data},
				{MediaType: "image/jpeg", Data: jpeg.Data},
			}},
		},
		{
			name: "a server without vision gets one omission line per image",
			msg:  domain.Message{Role: domain.RoleUser, Content: "what is this?", Images: []domain.Image{png, jpeg}},
			want: provider.Message{
				Role:    "user",
				Content: "what is this?\n[image omitted: shot.png]\n[image omitted: photo.jpg]",
			},
		},
		{
			name: "an image-only message without vision is the omission line alone",
			msg:  domain.Message{Role: domain.RoleUser, Images: []domain.Image{png}},
			want: provider.Message{Role: "user", Content: "[image omitted: shot.png]"},
		},
		{
			name:   "a message without images is untouched on a vision server",
			vision: true,
			msg:    domain.Message{Role: domain.RoleUser, Content: "hi"},
			want:   provider.Message{Role: "user", Content: "hi"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := &Agent{cfg: domain.Config{Model: "test-model", Vision: tc.vision}}
			req := domain.NewRequest("test-model", []domain.Message{tc.msg}, nil, domain.Budget{}, 0)

			got := a.toProviderRequest(req)

			if !reflect.DeepEqual(got.Messages, []provider.Message{tc.want}) {
				t.Errorf("projected messages = %+v, want %+v", got.Messages, []provider.Message{tc.want})
			}
		})
	}
}

// TestProviderRequestAdvisedUserMessageIsOneMessage pins the session-start slot at the projection:
// a user message carrying leading advice goes to the provider as ONE user message whose content is
// the fence then the prompt — no added message, so the request prefix up to it is untouched (ADR
// 0076, 2026-10-19 amendment).
func TestProviderRequestAdvisedUserMessageIsOneMessage(t *testing.T) {
	t.Parallel()

	span := domain.AdviceSpan{
		Reaction: "orient",
		Origin:   domain.OriginEngine,
		Moment:   domain.MomentSessionStarted,
		Turn:     1,
		Leading:  true,
	}
	advised := domain.Message{Role: domain.RoleUser, Content: "fix the parser"}.WithAdvice(span, "read AGENTS.md")
	a := &Agent{cfg: domain.Config{Model: "test-model"}}
	req := domain.NewRequest("test-model", []domain.Message{advised}, nil, domain.Budget{}, 0)

	got := a.toProviderRequest(req)

	want := []provider.Message{{Role: "user", Content: domain.RenderAdvice(span, "read AGENTS.md") + "fix the parser"}}
	if !reflect.DeepEqual(got.Messages, want) {
		t.Errorf("projected messages = %+v, want %+v", got.Messages, want)
	}
}

// TestProviderRequestFoldsPastCallsIntoContent pins the "never double-tell" rule on the history:
// a prompted-format profile's past calls ride in their message's content in the profile's own
// format with no native tool calls — on an empty-menu request too, which renders no instruction
// block — while a native profile's calls stay native. The tool result is left to the codec.
func TestProviderRequestFoldsPastCallsIntoContent(t *testing.T) {
	t.Parallel()

	menu := []domain.ToolDef{{
		Name:   "read_file",
		Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"start_line":{"type":"integer"}}}`),
	}}
	call := domain.ToolCall{ID: "text_call_1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"a.go","start_line":3}`)}
	fenced := "```tool\nTOOL_NAME\nread_file\nBEGIN_ARG\npath\nEND_ARG\na.go\n\nBEGIN_ARG\nstart_line\nEND_ARG\n3\n```"
	cases := []struct {
		name    string
		profile domain.ModelProfile
		menu    []domain.ToolDef
		want    provider.Message
	}{
		{
			name:    "markdown-fenced with a menu",
			profile: domain.ModelProfile{ToolCallFormat: domain.FormatMarkdownFenced},
			menu:    menu,
			want:    provider.Message{Role: "assistant", Content: "Reading it.\n\n" + fenced},
		},
		{
			name:    "markdown-fenced on an empty-menu request",
			profile: domain.ModelProfile{ToolCallFormat: domain.FormatMarkdownFenced},
			want:    provider.Message{Role: "assistant", Content: "Reading it.\n\n" + fenced},
		},
		{
			name: "custom-regex",
			profile: domain.ModelProfile{
				ToolCallFormat: domain.FormatCustomRegex,
				Pattern:        `<call name="(?<name>\w+)">(?<args>.*?)</call>`,
			},
			menu: menu,
			want: provider.Message{Role: "assistant", Content: "Reading it.\n\n" + `<call name="read_file">{"path":"a.go","start_line":3}</call>`},
		},
		{
			name:    "native keeps its calls native",
			profile: domain.ModelProfile{ToolCallFormat: domain.FormatNative},
			menu:    menu,
			want: provider.Message{Role: "assistant", Content: "Reading it.", ToolCalls: []provider.ToolCall{{
				ID:       "text_call_1",
				Type:     "function",
				Function: provider.FunctionCall{Name: "read_file", Arguments: string(call.Arguments)},
			}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := wireTestAgent(t, tc.profile)
			msgs := []domain.Message{
				{Role: domain.RoleUser, Content: "the ask"},
				{Role: domain.RoleAssistant, Content: "Reading it.", ToolCalls: []domain.ToolCall{call}},
				{Role: domain.RoleTool, ToolCallID: call.ID, Content: "contents"},
			}
			req := domain.NewRequest("test-model", msgs, tc.menu, domain.Budget{}, 0)

			got := a.toProviderRequest(req)

			assistant := got.Messages[len(got.Messages)-2]
			if !reflect.DeepEqual(assistant, tc.want) {
				t.Errorf("assistant message = %+v, want %+v", assistant, tc.want)
			}
			if result := got.Messages[len(got.Messages)-1]; result.Role != "tool" || result.ToolCallID != call.ID {
				t.Errorf("tool result = %+v, want it untouched", result)
			}
		})
	}
}

// TestProviderRequestFoldsPastCallsRoundTrip pins the folded call as one the model's own format
// reads back: the fold's render, parsed by the profile's parser and decoded against the menu the
// way a recovered call is (decodeTextCallArgs), yields the very arguments history holds.
func TestProviderRequestFoldsPastCallsRoundTrip(t *testing.T) {
	t.Parallel()

	menu := []domain.ToolDef{{
		Name: "edit_file",
		Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},` +
			`"new_text":{"type":"string"},"line":{"type":"integer"}}}`),
	}}
	args := `{"line":12,"new_text":"\n\tfunc main() {}\n","path":"main.go"}`
	call := domain.ToolCall{ID: "text_call_4", Tool: "edit_file", Arguments: json.RawMessage(args)}
	profile := domain.ModelProfile{ToolCallFormat: domain.FormatMarkdownFenced}
	a := wireTestAgent(t, profile)
	msgs := []domain.Message{{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{call}}}

	folded := a.toProviderRequest(domain.NewRequest("test-model", msgs, menu, domain.Budget{}, 0)).Messages
	parsed, found := a.textParser.ParseToolCall(folded[len(folded)-1].Content)

	if !found || parsed.Tool != call.Tool {
		t.Fatalf("parsed call = %+v (found %v), want tool %s", parsed, found, call.Tool)
	}
	var got, want any
	if err := json.Unmarshal(decodeTextCallArgs(parsed, menu), &got); err != nil {
		t.Fatalf("decode round-tripped arguments: %v", err)
	}
	if err := json.Unmarshal([]byte(args), &want); err != nil {
		t.Fatalf("decode history arguments: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round-tripped arguments = %v, want %v", got, want)
	}
}

// wireTestAgent builds the minimal Agent the fold tests project through: profile bound with the
// text parser ParserFor selects for it, exactly as construction and SetProfile bind the pair.
func wireTestAgent(t *testing.T, profile domain.ModelProfile) *Agent {
	t.Helper()
	parser, _, err := processing.ParserFor(profile)
	if err != nil {
		t.Fatalf("ParserFor: %v", err)
	}
	return &Agent{cfg: domain.Config{Model: "test-model", Profile: profile}, textParser: parser}
}
