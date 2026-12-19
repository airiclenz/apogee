package eventjson

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
)

// lineVersion is the `v` every line carries (ADR 0075 decision 10). It is stamped per LINE rather
// than announced once in the opening frame because JSONL is tailed, split, grepped and merged
// across runs: in all four cases a version living in a frame the consumer never saw is no version
// at all. New kinds and new `data` members are additive within a version; a removal, a rename or a
// changed meaning bumps it — v:2 is that bump, folding the two retired firing kinds into the one
// reaction_fired kind (ADR 0076 D1).
const lineVersion = 2

// Options are the facts a Writer cannot derive from the stream it renders.
//
// Session is the run's id when the Driver already holds one at construction; a Driver that mints
// the id later leaves it empty and calls SetSession. Now supplies the `time` stamp and defaults to
// time.Now — a test pins it to make whole lines comparable. Report receives the FIRST write error
// and nothing after it, so a Driver spends exactly one stderr line on a closed pipe; it may be nil,
// which discards that report. Report is called while the Writer's own lock is held and must not
// call back into the Writer. Seams opts the stream INTO the seam_closed lines: off, the Writer
// forwards a domain.SeamClosedEvent to its inner sink and writes nothing for it, so the default
// stream is exactly what ADR 0076 A5 promised; on, each seam closure is one more line, at every
// depth — `pre-request` and `post-response` close once per streamed Turn and the two tool seams
// once per tool call, which is why a consumer asks for them rather than filtering them out.
//
// Currency is the run's configured `currency:` label (ADR 0093 decision 6), which every usage
// line's `currency` member states once a call behind its running sums was priced
// (FrameCurrency). An embedder that holds the label at construction sets it here; a Driver that
// resolves its configuration later leaves it empty and calls SetCurrency.
type Options struct {
	Session  string
	Now      func() time.Time
	Report   func(error)
	Seams    bool
	Currency string
}

// Writer renders the engine's Event stream as the Event lines — one JSON line per Event on the
// io.Writer the Driver owns, bracketed by the two frames (ADR 0075). It is a domain.EventSink, so
// a Driver installs it as Config.Events; Wrap gives it the sink it displaces, and every Event it
// receives is forwarded there whether or not a line was written for it.
//
// Its place in the sink chain is the OUTERMOST wrapper, never inside a reactions.Runner: writing is
// lossless and therefore blocking (decision 9), while a Runner's Report callback is documented
// must-not-block. The engine serializes emission for it (agent.serialEventSink), and the Writer
// takes its own lock anyway so that a frame written by the Driver's goroutine can never interleave
// with an Event line.
//
// Losslessness has one boundary: the FIRST write error stops the stream. Report is called once,
// every later line is dropped silently, and the run continues to its own end — a run that has
// already edited files is not half-killed because a reader closed its pipe. Forwarding to the
// inner sink survives that stop; the Driver's other observers are not collateral damage.
//
// A Writer is not safe to construct once and share across runs: seq is per-stream and starts at 1.
type Writer struct {
	out    *bufio.Writer
	now    func() time.Time
	report func(error)
	seams  bool

	mu       sync.Mutex
	session  string
	currency string
	seq      int
	stopped  bool

	inner domain.EventSink
}

// New builds a Writer over w. Nothing is written until the first Emit or frame, so a Driver may
// construct one before it knows whether the run will start.
func New(w io.Writer, o Options) *Writer {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &Writer{out: bufio.NewWriter(w), now: now, report: o.Report, seams: o.Seams, session: o.Session,
		currency: o.Currency}
}

// Wrap installs inner as the sink every Emit is forwarded to and returns the Writer itself, so a
// Driver reads the composition as one expression: cfg.Events = lines.Wrap(cfg.Events). Passing a
// nil inner is legal and means the lines are the only observer.
func (w *Writer) Wrap(inner domain.EventSink) domain.EventSink {
	w.inner = inner
	return w
}

// SetSession binds the run's session id to every line written from now on. Lines already written
// keep the null they were stamped with: the id is a fact that became true partway through the
// stream, and back-dating it would misreport when the run acquired an identity.
func (w *Writer) SetSession(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.session = id
}

// SetCurrency binds the run's currency label to every usage line written from now on — SetSession's
// twin, for a Driver that resolves its configuration only after it built the Writer. Lines already
// written keep the label they were stamped with.
func (w *Writer) SetCurrency(label string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.currency = label
}

// Emit writes one Event as a line and forwards it to the wrapped sink.
//
// A domain.WireEvent is forwarded only: it is raw provider protocol and is excluded from the
// contract (decision 2), and per the same decision it consumes no sequence number — a gap in seq
// means a lost line, never an Inspector event. A domain.SeamClosedEvent is forwarded only as well
// unless Options.Seams opted the stream in — and then its seam_closed line DOES consume a
// sequence number, like every line writeLine writes; only an Event that is forwarded and not
// encoded consumes none. The forward happens for every Event, including one whose line was
// dropped because the stream had already stopped: the reactions.Runner beneath this Writer builds
// the five seam-closing notices
// from the very SeamClosedEvent the default stream holds back, so the forward is never gated.
func (w *Writer) Emit(ev domain.Event) {
	if _, held := ev.(domain.SeamClosedEvent); !held || w.seams {
		w.mu.Lock()
		currency := w.currency
		w.mu.Unlock()
		if kind, base, data, ok := encode(ev, currency); ok {
			w.writeLine(kind, &base, data)
		}
	}

	if w.inner != nil {
		w.inner.Emit(ev)
	}
}

// RunStarted writes the opening frame. It is not an Event — no engine moment produces it — and it
// consumes a seq like every other line.
func (w *Writer) RunStarted(frame RunStarted) {
	w.writeLine(kindRunStarted, nil, frame)
}

// RunFinished writes the closing frame. Exactly one is written on every exit path (decision 5), so
// a consumer never has to interpret a stream that simply stopped.
func (w *Writer) RunFinished(frame RunFinished) {
	w.writeLine(kindRunFinished, nil, frame)
}

// envelope is the line itself. Field order IS the key order of the contract
// (`event, v, seq, time, session, turn, depth, call_id, run_id, data`), because encoding/json
// marshals a struct in declaration order — so this declaration is the thing a consumer's fixture
// pins.
//
// The pointers are how "always present, null where there is no value" is spelled: a frame belongs
// to no Turn and no agent, and an Event emitted at Depth 0 was spawned by no call and runs in no
// delegation. A consumer therefore tests for a null value and never for a missing key.
//
// RunID joined the envelope additively (ADR 0075 decision 10), right after the call_id it
// disambiguates: call_id names the call that spawned the emitting agent, and a model or server can
// repeat a call id across a fan-out, so run_id — the engine-minted id of the delegation the agent
// runs (domain.EventBase.RunID) — is what tells two delegations apart. It is null at Depth 0 and on
// frames, and null too on a delegated event recorded without one.
type envelope struct {
	Event   string  `json:"event"`
	V       int     `json:"v"`
	Seq     int     `json:"seq"`
	Time    string  `json:"time"`
	Session *string `json:"session"`
	Turn    *int    `json:"turn"`
	Depth   *int    `json:"depth"`
	CallID  *string `json:"call_id"`
	RunID   *string `json:"run_id"`
	Data    any     `json:"data"`
}

// writeLine stamps one envelope and writes it, flushing so a reader tailing the pipe sees the line
// the moment the moment happened. base is nil for the two frames, which carry turn, depth, call_id
// and run_id as null.
func (w *Writer) writeLine(kind string, base *domain.EventBase, data any) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stopped {
		return
	}

	w.seq++
	env := envelope{Event: kind, V: lineVersion, Seq: w.seq, Time: w.now().Format(time.RFC3339Nano), Data: data}
	if w.session != "" {
		session := w.session
		env.Session = &session
	}
	if base != nil {
		turn, depth := base.Turn, base.Depth
		env.Turn, env.Depth = &turn, &depth
		if base.CallID != "" {
			callID := base.CallID
			env.CallID = &callID
		}
		if base.RunID != "" {
			runID := base.RunID
			env.RunID = &runID
		}
	}

	line, err := json.Marshal(env)
	if err != nil {
		// The only member that can refuse to marshal is a verbatim argument blob the model
		// wrote (decision 11): a ToolCallEvent is emitted before anything parses those bytes,
		// so malformed JSON reaches here as a matter of course on a small model. Drop THIS
		// line's data rather than the rest of the run's stream — the envelope still lands, so
		// the moment, its seq and its identity are all still reported.
		env.Data = nil
		if line, err = json.Marshal(env); err != nil {
			w.fail(err)
			return
		}
	}

	if _, err := w.out.Write(append(line, '\n')); err != nil {
		w.fail(err)
		return
	}
	if err := w.out.Flush(); err != nil {
		w.fail(err)
	}
}

// fail records the first write error and silences the stream. The caller holds the lock, so the
// stopped flag and the single Report are indivisible: a concurrent emitter either reports nothing
// or sees a stopped stream.
func (w *Writer) fail(err error) {
	w.stopped = true
	if w.report != nil {
		w.report(err)
	}
}

// The two frames are not Events and are owned here rather than by the Driver: this package must
// not import internal/run (which may one day import it), so the frames are typed structs the
// Driver fills from whatever it holds.

// RunStarted is the `data` of the opening frame: what the run was asked to be, before it did
// anything. Session repeats the envelope's id because ADR 0075 decision 5 lists it among the
// frame's own members — a consumer reading only the frames reads one object, not an object plus
// its envelope.
//
// Every member is the Driver's to fill: this package never reaches into a Config to compose one,
// so it can stay free of internal/run (which may one day import it) and of the host's flag layer.
type RunStarted struct {
	Session   string `json:"session"`
	Workspace string `json:"workspace"`
	Model     string `json:"model"`
	Server    string `json:"server"`
	Mode      string `json:"mode"`
	Bypass    bool   `json:"bypass"`
	Confined  bool   `json:"confined"`
	Version   string `json:"version"`
}

// RunFinished is the `data` of the closing frame: the whole outcome, on every exit path.
//
// Error is a pointer because the run either failed or did not — an empty string would make a
// successful run and a run that failed with an unworded error read alike. FinalText duplicates the
// last top-level `message` line on purpose (both lines of a reply that was cut off and continued,
// joined): the simplest consumer of all reads `token`s, and
// without this it would have to implement both an accumulator and the stream_reset rule to reach
// the answer. Saved says whether a record was actually written, so a consumer never feeds the id
// of an unsaved run to `apogee undo`.
type RunFinished struct {
	ExitCode     int             `json:"exit_code"`
	Turns        int             `json:"turns"`
	Denied       int             `json:"denied"`
	Faulted      bool            `json:"faulted"`
	Fault        string          `json:"fault"`
	Error        *string         `json:"error"`
	Title        string          `json:"title"`
	FinalText    string          `json:"final_text"`
	Wrote        []string        `json:"wrote"`
	ContextFiles ContextFiles    `json:"context_files"`
	ContextCost  ContextCost     `json:"context_cost"`
	UndoNote     string          `json:"undo_note"`
	Saved        bool            `json:"saved"`
	Usage        Usage           `json:"usage"`
	SubAgents    []SubAgentUsage `json:"sub_agents"`
	// Turn1PromptTokens and Turn1CachedPromptTokens are the MEASURED Turn-1 context: what the
	// server charged for the run's first Depth-0 call, beside ContextCost's estimate of the same
	// content (ADR 0079). Both are 0 on a run that never reached its first call or whose server
	// reported no usage, so a consumer reads `turns` before treating a zero as a cost.
	Turn1PromptTokens       int `json:"turn1_prompt_tokens"`
	Turn1CachedPromptTokens int `json:"turn1_cached_prompt_tokens"`
	// BudgetStop names the headless budget that stopped the run at a Turn boundary, and is nil —
	// written `null` — on every other exit. It is a pointer for the reason Error is: a run either
	// stopped at a budget or did not, and a zero-valued object would read as a budget with no name.
	BudgetStop *BudgetStop `json:"budget_stop"`
	// CutOff says the run's last top-level reply ended at the output cap, so FinalText stops short of
	// its end; false on every other exit, a run that never got a reply included.
	CutOff bool `json:"cut_off"`
}

// BudgetStop is RunFinished's account of a budget stop: which budget ended the run ("max-turns" or
// "max-wall-time") and the limit it was set to: a whole count ("25") for the Turn budget, a Go
// duration ("30m0s") for the wall-time one.
// Both are strings the Driver fills from internal/run's own report, so this package names no
// budget itself (ADR 0075: the frames are the Driver's to fill).
type BudgetStop struct {
	Budget string `json:"budget"`
	Limit  string `json:"limit"`
}

// ContextFiles mirrors domain.ContextFilesReport: what the session's workspace context files
// contributed, measured at session construction.
type ContextFiles struct {
	Files          []ContextFileNote `json:"files"`
	StandingTokens int               `json:"standing_tokens"`
	SystemShare    int               `json:"system_share"`
}

// ContextCost mirrors domain.ContextCost (ADR 0079): what apogee itself put in front of the model
// at Turn 1 — the standing system content and the tool surface — one row per piece in wire order,
// the total bytes, and the token estimate over that total. Calibrated says whether the estimate's
// chars→token ratio had been folded toward a server's own count when the report was taken; it is
// taken idle, after construction and before the first Step, so on a headless run it is false and
// the number is an estimate a consumer labels `~`. It is a value rather than a pointer so a run
// that never constructed an Agent carries it zero-valued, exactly as context_files does.
type ContextCost struct {
	Rows       []ContextCostRow `json:"rows"`
	Bytes      int              `json:"bytes"`
	Tokens     int              `json:"tokens"`
	Calibrated bool             `json:"calibrated"`
}

// ContextCostRow mirrors domain.ContextCostRow: one piece of the Turn-1 context by name, the bytes
// apogee sends for it, and the token estimate over those bytes.
type ContextCostRow struct {
	Name   string `json:"name"`
	Bytes  int    `json:"bytes"`
	Tokens int    `json:"tokens"`
}

// ContextFileNote mirrors domain.ContextFileNote: one file's line of the session notice. Exactly
// one of Bytes and Err is meaningful.
type ContextFileNote struct {
	Name  string `json:"name"`
	Bytes int    `json:"bytes"`
	Err   string `json:"err"`
}

// Usage mirrors the Firing's own cumulative token accounting — the top-level agent's totals for
// the whole run, Compaction folds included. A delegated run's spend is its own and rides
// SubAgents.
//
// Cost, Currency and UnpricedCalls are the priced Spend (money) beside the tokens (ADR 0093),
// added under v:2's additive rule: Cost is the amount of the priced calls in Currency's units
// (CostAmount), Currency the configured label it was priced in, and UnpricedCalls how many of
// Calls ran on a server with no `price:` — so a Cost beside a non-zero UnpricedCalls covers only
// part of the run. A run with no priced call writes 0 and "" for the first two.
type Usage struct {
	Calls              int         `json:"calls"`
	PromptTokens       int         `json:"prompt_tokens"`
	CompletionTokens   int         `json:"completion_tokens"`
	TotalTokens        int         `json:"total_tokens"`
	CachedPromptTokens int         `json:"cached_prompt_tokens"`
	Cost               json.Number `json:"cost"`
	Currency           string      `json:"currency"`
	UnpricedCalls      int         `json:"unpriced_calls"`
}

// SubAgentUsage mirrors one finished sub-agent run's context fill and cumulative spend, in FINISH
// order on the frame. Limit is the CHILD's own window, which for a routed delegation is not the
// Firing's; 0 means no reading named one.
type SubAgentUsage struct {
	Used               int    `json:"used"`
	Limit              int    `json:"limit"`
	Task               string `json:"task"`
	Name               string `json:"name"`
	Model              string `json:"model"`
	Calls              int    `json:"calls"`
	PromptTokens       int    `json:"prompt_tokens"`
	CompletionTokens   int    `json:"completion_tokens"`
	TotalTokens        int    `json:"total_tokens"`
	CachedPromptTokens int    `json:"cached_prompt_tokens"`
	// Cost, Currency and UnpricedCalls are this run's priced Spend (money), on Usage's terms.
	Cost          json.Number `json:"cost"`
	Currency      string      `json:"currency"`
	UnpricedCalls int         `json:"unpriced_calls"`
}

// FrameCurrency is the label a usage reading states beside its cost: currency when at least one
// call behind the reading was priced, "" when none was — so an unpriced reading carries the zero
// values (0, "") rather than naming a currency for an amount nobody priced. It is the one rule the
// usage line and the closing frame's usage and sub_agents members all follow.
func FrameCurrency(u domain.Usage, currency string) string {
	if u.PricedCalls <= 0 {
		return ""
	}
	return currency
}

// CostAmount spells an amount held in millionths of the currency unit (domain.Usage.CostMicros) as
// the frame's `cost` number, in whole currency units. It is decimal text cut from the integer
// itself, never a float division, so the number a consumer parses is exactly the amount apogee
// summed (ADR 0093 decision 5) — trailing zeros dropped, and zero spelled "0". The display rounding
// of domain.FormatCost is deliberately NOT applied: the frame is data, not a display.
func CostAmount(micros int64) json.Number {
	sign := ""
	if micros < 0 {
		sign = "-"
		micros = -micros
	}
	const microsPerUnit = 1_000_000
	whole, frac := micros/microsPerUnit, micros%microsPerUnit
	if frac == 0 {
		return json.Number(sign + strconv.FormatInt(whole, 10))
	}
	digits := strings.TrimRight(fmt.Sprintf("%06d", frac), "0")
	return json.Number(sign + strconv.FormatInt(whole, 10) + "." + digits)
}
