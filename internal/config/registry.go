package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/prompt"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/tools"
)

// The declarative key registry: ONE table describing every key of the on-disk config
// schema (fileConfig), so the surfaces that need to talk ABOUT a key — the /settings
// screen's rows, resolution's env-var and flag names, the scalar splice writer's target
// paths — all read the same description instead of restating it. Before this table each
// of those facts lived wherever it was needed (a string literal in the resolution loop, a
// sentence in the template's comments, nothing at all for the screen), which is exactly
// how a config surface drifts from its schema.
//
// The anti-drift guarantee is mechanical rather than editorial: the bijection guard
// (TestRegistryIsBijectionWithFileConfig) walks fileConfig's yaml tags with reflection and
// fails when a leaf key has no row, or a row names a path the schema does not have. Adding
// a key to fileConfig therefore breaks the test gate until the key is described here too.

// Kind is what a key HOLDS, which is what decides how it is displayed and whether
// the settings surface can edit it in place. It is deliberately coarser than the Go type:
// enum is a string with a closed vocabulary (the parse site owns the set — see EnumValues),
// and structured is the terminator — a map, a nested block, or a list of blocks, whose editor
// is a separate concern (no field on a row can express one, so the surface opens the file).
type Kind string

const (
	KindBool       Kind = "bool"
	KindInt        Kind = "int"
	KindString     Kind = "string"
	KindEnum       Kind = "enum"
	KindStructured Kind = "structured"
	// KindFloat is a fractional number written on one line — `response-reserve: 0.2`, the schema's
	// one SHARE. It is a kind of its own rather than an int because rounding it to a whole number
	// is the same as deleting it, and rather than a string because the value has a range the
	// surface must refuse outside of (the row's Validate); the pane edits it in the same caret
	// buffer an int uses, since a share is typed rather than picked.
	KindFloat Kind = "float"
	// KindText is a multi-line text value — prose, not a setting written on a line: the system
	// prompt is the one the schema has. It is a kind of its own rather than structured because the
	// surface DOES have an editor for it (a multi-line field replacing the pane's key list, ADR 0037
	// decision 10), and rather than a string because no single line holds it — the writer carries it
	// as a block scalar (`system-prompt-text: |` and the indented lines under it) and replaces that
	// whole block, where every other kind replaces the one line its key sits on.
	KindText Kind = "text"
	// KindStringList is a list of plain names written on ONE line as a flow sequence
	// (`names: [AGENTS.md, CLAUDE.md]`). It is a kind of its own rather than structured because a
	// single-line text field CAN express it — the surface edits the line as the comma-separated text
	// it reads as, and the writer renders the list back through the YAML marshaller. Only a list of
	// SCALARS qualifies; a list of blocks (`servers:`, `unconfined-hosts:`) stays structured.
	KindStringList Kind = "string-list"
	// KindServer is a string whose vocabulary is this config's OWN `servers:` block: a closed set
	// like an enum's, but one no static table can hold, so EnumValues stays empty and the surface
	// asks the session for the list (tui.SettingServer). It is the writer's KindString in every
	// respect — one name on one line — and it is declared apart from it so a surface can offer the
	// choice as a picker rather than as a text field.
	KindServer Kind = "server"
	// KindScheme is a colour-scheme NAME, and KindServer's twin in every respect that matters here:
	// a closed vocabulary no static table can hold, because it is the built-ins plus whatever
	// `*.yaml` files the user has put in `<apogee-home>/schemes/` right now. So EnumValues stays
	// empty and the surface asks the session for the list, it is the writer's KindString (one name
	// on one line), and it is declared apart from KindString so a surface can offer the choice as a
	// picker rather than as a text field.
	//
	// It is NOT KindEnum for the reason KindServer is not: the enum kind means a vocabulary this
	// table lists, and the writer refuses anything outside it (renderSettingValue) — which would
	// refuse every user scheme ever written.
	KindScheme Kind = "scheme"
)

// KeyClass is what a Project config (ADR 0096 §6) may do with a key — the one question a layered
// load asks of a row before it lets the project file's value stand. The zero value is
// ClassGlobalOnly, so a key added to the table without a thought for the project layer is fenced
// out of it until someone marks it otherwise: the safe answer is the one nobody has to remember.
type KeyClass int

const (
	// ClassGlobalOnly keys are read from the global config alone; a project file that states one is
	// ignored with a notice. Everything that widens what a session may do lives here — mode,
	// Bypass, confinement, servers, editor, the system prompt's file — as does every key nobody has
	// yet argued belongs to a project.
	ClassGlobalOnly KeyClass = iota
	// ClassProjectParam keys describe the project and widen nothing (context-file names, the
	// project's skills, workflow limits), so the project file's value outranks the global one and
	// is live as written.
	ClassProjectParam
	// ClassTightenOnly keys may only be narrowed by a project: its entries are unioned with the
	// global layer's rather than replacing them, so a repo can switch a tool off or deny a host but
	// never switch one back on.
	ClassTightenOnly
	// ClassGranting keys widen what runs unasked — the Allow rules, and the MCP servers and
	// reactions a project would launch, dial or run — so a project's entries for one are live only
	// once the user has Adopted their pinned content.
	ClassGranting
)

// String names the class the way ADR 0096 spells it, so a test failure or a diagnostic reads as the
// decision does rather than as a number.
func (c KeyClass) String() string {
	switch c {
	case ClassGlobalOnly:
		return "global-only"
	case ClassProjectParam:
		return "project-param"
	case ClassTightenOnly:
		return "tighten-only"
	case ClassGranting:
		return "granting"
	default:
		return fmt.Sprintf("KeyClass(%d)", int(c))
	}
}

// Key describes one key of the config schema: what it is, where it may be set from,
// and whether a surface may edit it.
//
// Path is the yaml path with `.` between levels (`ui.spinner`), which is both the display
// key and the identity every other surface addresses the key by. Default is the key's
// built-in default rendered AS THE FILE WOULD SPELL IT ("true", "ask-before", "0"), with
// the empty string meaning the key defaults to unset — so a caller can show it and a
// writer can write it without a second table of literals. EnumValues is non-empty exactly
// for KindEnum and lists the vocabulary in the order the parse site lists it.
//
// EnvVar and FlagName are the higher-precedence sources for the key, empty when there is
// none: most keys are file-only on purpose (a per-machine or per-model fact does not
// belong to one invocation), and api-key has an env var but deliberately no flag — a
// secret typed on a command line lands in shell history and in `ps` output.
//
// Class is what a Project config may do with the key (ADR 0096 §6): global-only — the zero value,
// so an unmarked key is fenced to the global file — project-param, tighten-only or granting.
//
// Interlocked marks the confinement pair ADR 0012 fences behind its acknowledgement interlock: no
// flag, no env and no project config may set them, because a hostile repo's invocation environment
// must not be able to loosen Auto's blast radius, and no settings surface writes them either — the
// interlock stays single-homed in /confine. It is a narrower fact than global-only, which most keys
// are: an interlocked key is also global-only, never the reverse.
//
// Editable is whether the settings surface may write the key at all — false for every structured kind, and false for the confinement keys, whose
// acknowledgement interlock stays single-homed in /confine — and, since ADR 0037, it is also
// whether that surface APPLIES it: a key it writes takes effect in the running session on the
// same keypress, except the few read only while a session is wired, whose rows say they take
// effect at the next start. Masked
// says the value must not be rendered in full — no row carries it today (the schema's one
// secret is a `servers:` entry's api-key, nested inside a structured block). Desc is the
// one-line description a surface shows, condensed from the template's own comments.
//
// Gesture marks a key a GESTURE writes rather than a settings row — the side panel's pin, hide
// and fold toggles, which persist `ui.side-panel.sections` and `ui.side-panel.folded`. It is the
// second half of who may write a key, beside Editable and read by the same one admission test
// (writableKey): a key is written by the setting writer when it is Editable or gesture-written,
// and the pane still edits only the Editable ones. The footer's structured keys carry neither —
// they are edited in the file. A gesture-written key whose kind no plain render holds (a
// structured list) carries the writer's hooks beside it, render and readBack, and merge where the
// gesture changes one part of the value rather than the whole.
//
// Validate is the key's own admission test, run on a value a SURFACE offers before it is
// written (SaveConfigSetting) — the check the kind alone cannot make: a URL that has no host,
// a port outside 0-65535, a launcher path written as a URL. It is nil for the keys whose kind
// is the whole of their contract (a bool, a plain name), and where a validator already exists
// for the same key at startup it is THAT function this points at, so a value refused at a
// settings surface and a value refused at launch are refused by one implementation. Startup
// resolution reaches it only through Set: at the env pass, and for the checked-text keys the file
// pass lands that way (checkedField, keyfield.go); every other key it validates on the parsed block it already builds — so
// this is the write path's guard rather than a second schema.
//
// Read, Text and Structure are the row's three projections of a RESOLVED config ([Options]) —
// what the key is holding right now, as against everything above, which says what the key is.
// A surface that renders a key therefore reads its value off the same row it reads the key's
// name, kind and default off, instead of restating the schema in a table of its own; the guard
// is mechanical (TestRegistryRowsProjectEveryValue), so a key added here is rendered by the act
// of being described rather than the day somebody remembers a second table:
//
//   - Read is the value SPELLED THE WAY THE FILE SPELLS IT ("true", "[AGENTS.md]", "1m30s"), so a
//     row and the file read alike and the string a surface seeds an edit field with is one the
//     writer takes back unchanged. Every row has one. A structured block is the exception it
//     cannot be: no row holds a list of servers, so those rows answer with a summary of how much
//     is in the block ("3 servers"), empty when it holds nothing.
//   - Text is the RAW value of a key whose Read is only a summary of it — the prose behind
//     "12 lines", which an editor opens on. Non-nil for exactly the KindText rows, which is the
//     one key of the schema whose value no row can hold.
//   - Structure is the LOSSLESS value behind a structured summary, non-nil for exactly the
//     KindStructured rows. It is what a re-read DIFFS a block by, because two different blocks
//     summarize alike: repoint the one `mcp-servers:` entry at another machine and the row still
//     reads "1 server". Its values are compared, never rendered — a `servers:` entry carries an
//     api-key, and it stays as far from a row as it has always been.
//   - ReadOffer and StructureOffer are Read and Structure for a key part of whose value is no
//     Options field but the Project config's offer read beside it ([ProjectOffer]): `allow`, whose
//     summary counts the proposed rules ("2 rules, 1 proposed") and whose lossless value carries
//     the proposed and rejected rules, so a re-read that only adds a proposal still moves the key.
//     A surface that holds the offer beside the options reads through [Key.ReadOf] and
//     [Key.StructureOf], which prefer them where the row carries them. Nil for every other row,
//     which keeps its Read and Structure all the same.
//
// Set is the INVERSE of Read: it takes a value spelled the way the file spells it and lands it on
// the same Options field Read answers from, so for every row that has one, Set(Read(o), &o2)
// leaves o2 holding what o holds (TestRegistrySetIsTheInverseOfRead). It is the row's whole
// admission in one call — the key's validate hook first, then the kind's own parse
// (renderSettingValue: a bool is true or false, an enum is one of its values), then the landing —
// so a value Set refuses is exactly a value the settings writer refuses, in the writer's own
// sentence: the hook's where the row has one, the kind's where the kind is the whole contract. A
// site that lands a value from a source of its own adds its lead AROUND that sentence (the env pass:
// "apogee: invalid APOGEE_BYPASS "x": …") rather than restating it. A key that shares a carrier
// with its neighbours (`ui.*`, `present.*`, `sessions.*`) edits its one field of the block and
// re-runs the block's own validator before the block is written back, so a Set that fails has
// touched nothing. Nil for the rows that have no spelled inverse: the structured rows, whose Read
// is a summary; `context-files.enable`, whose Read derives from the resolved list and owns no field;
// and `sub-agents-server`, whose Read shows a word for the empty value. Every other row — editable
// or not — has one, because what a key's value looks like written down is a fact about the key,
// and who may write it is Editable's question.
//
// Copy moves the key's value from one Options to another and touches nothing else. It is how a
// value Set landed on a scratch Options is mirrored onto a holder that carries every other key,
// so the caller never names the key's field a second time. A key of a block (`ui.*`, `present.*`,
// `sessions.*`) copies its own field of the block, never the whole block: the scratch's other
// fields are zero values, and copying them would overwrite the holder's. bindRows derives it for
// a row that carries a field; it is nil for every other row, whose value is not one typed field.
//
// In the table each row writes its LANDING alone (land, or landIn for a block's field: the
// canonical text onto the typed field) and bindRows, run once when the table is built, binds
// that landing under the admission the row already carries — the row cannot name itself inside
// its own literal, and the hook and the kind it would restate are two fields up.
//
// A row may instead carry a FIELD (keyfield.go): one typed declaration of the Options field the
// key lives in and the fileConfig field that states it, from which bindRows derives the row's
// Read, its landing and resolution's file, env and flag projections, so a row that has one writes
// none of them by hand. Every row whose value is one scalar or one name list carries one — every
// bool, count, share, duration, name, word and list — but `context-files.enable`, which owns no
// field, `sub-agents-server`, whose Read shows a word for the empty value, and the system-prompt
// and context-files keys, which resolve with their block; those and the structured rows write
// their file projection on the row by hand (fromFile).
//
// The row is also the whole of how resolution carries its key: the file, env and flag passes
// (applyFile, applyEnv, applyFlags) and the override marker (overrideSources) range over this
// table and call the row's own projections, so a key described here is a key resolution reads by
// the act of being described, and the variable and flag NAMES (EnvVar, FlagName) have one home.
// One override is the exception to ADR 0043's one-table rule: APOGEE_NO_UPDATE_CHECK forces
// `update-check` off without spelling its value, so it is applied and marked by hand
// (applyNoUpdateCheck, overrideSources) and the row names no EnvVar.
type Key struct {
	Path        string
	Kind        Kind
	Default     string
	EnumValues  []string
	EnvVar      string
	FlagName    string
	Class       KeyClass
	Interlocked bool
	Editable    bool
	Gesture     bool
	Masked      bool
	Validate    func(value string) error
	Desc        string
	Read        func(o Options) string
	Text        func(o Options) string
	Structure   func(o Options) any
	Set         func(value string, o *Options) error
	Copy        func(dst, src *Options)

	ReadOffer      func(o Options, offer ProjectOffer) string
	StructureOffer func(o Options, offer ProjectOffer) any

	// field is the row's typed descriptor, nil for a row that writes its projections by hand.
	field fieldSpec
	// fromFile is resolution's file pass for the key: what the key resolves to from the FILE ALONE —
	// the file's value where the file states the key, its built-in default where it does not.
	// Every row has one, and the write is unconditional, so a full pass resets every field the
	// schema owns rather than leaving a stale one standing. bindRows derives it for a field row; a
	// row without a field writes it in the table.
	fromFile func(o *Options, fc fileConfig) error
	// fromEnv projects a variable's text and fromFlag the already-parsed flag value onto the key's
	// field. bindRows derives both for a field row — the env projection is the row's bound Set, the
	// flag projection an unjudged typed copy — and only where the row names the source (EnvVar,
	// FlagName). Nil for a key with no source of that kind, which is most of the schema: a
	// per-machine or per-model fact does not belong to one invocation, and ADR 0012 fences two keys
	// to the global file outright. A nil projection IS that fence — the pass skips the row.
	fromEnv  func(o *Options, text string) error
	fromFlag func(o *Options, flags Options)
	// render and readBack are the setting writer's two hooks for a gesture-written key whose value
	// no plain kind renders (Gesture, KindStructured): render turns a value spelled as the file
	// spells it into the one-line text the file will carry, refusing one the key's own parser
	// refuses, and readBack reads the key back out of a parsed config in that same spelling,
	// reporting whether the file states it at all — the read the writer's gate verifies against
	// where a dotted-path read sees a list of maps as nothing (scalarAtPath). Both reuse the key's
	// existing parser and speller rather than adding a parse of their own. Nil for every other row.
	render   func(value string) (string, error)
	readBack func(fc fileConfig) (string, bool)
	// merge is the setting writer's third hook for such a key, for the gesture that changes one
	// part of the value rather than the whole of it (the side panel's pin, hide and fold): it takes
	// the config as the file holds it under the edit lock and the gesture's delta, and answers the
	// text the key's line will carry and landed — the key's canonical text as the file then
	// resolves it. A key with a merge hook is written by delta alone (SaveConfigSetting): its value
	// is merged against the file's own list, never handed over whole, so a hand-kept partial list
	// stays partial and two gestures racing each other both land. Nil for every other row.
	merge func(before fileConfig, delta string) (text, landed string, err error)
}

// The closed vocabularies of the three enum keys, in the order their parse sites list them.
// They are restated here — as the plain strings a config FILE carries — rather than derived
// from the typed vocabularies internal/domain owns (the autonomy ladder, SpinnerStyle, the
// caret names), so this table stays one readable literal. What keeps them honest is not the
// spelling but the gate: TestRegistryEnumValuesMatchParseSites pins these lists to those parse
// sites, so a divergence is a test failure, not a silent one.
var (
	modeValues        = []string{string(domain.ModePlan), string(domain.ModeAskBefore), string(domain.ModeAllowEdits), string(domain.ModeAuto)}
	spinnerValues     = []string{"snake", "glitter", "classic"}
	glyphsValues      = []string{string(domain.GlyphsUnicode), string(domain.GlyphsSafe)}
	notifyValues      = []string{string(domain.NotifyOff), string(domain.NotifyBell), string(domain.NotifyOSC9), string(domain.NotifyBoth)}
	sidePanelValues   = []string{string(domain.SidePanelShowAuto), string(domain.SidePanelShowOn), string(domain.SidePanelShowOff)}
	cursorShapeValues = []string{"block", "underline", "bar"}
	// The one vocabulary internal/domain does not own: who picks a delegation's seat is a fact about
	// the CONFIG rather than about the agent loop, so the two words live here (options.go) and this
	// list is spelled out of them.
	subAgentsChoiceValues = []string{string(SubAgentsChoiceFixed), string(SubAgentsChoiceModel)}
	// workflow-wake's two words, which live beside Options for sub-agents-choice's reason.
	workflowWakeValues = []string{WorkflowWakeOn, WorkflowWakeOff}
	// sub-agents-context's two words, likewise; the default comes first, as sub-agents-choice's does.
	subAgentsContextValues = []string{SubAgentsContextOff, SubAgentsContextOn}
	// stable-system-message's three words, the default first.
	stableSystemValues = []string{string(domain.StableSystemAuto), string(domain.StableSystemOn), string(domain.StableSystemOff)}
)

// KeyRegistry is the table: one row per leaf key of fileConfig, plus one row per structured
// block, in the order the seeded template (internal/config/defaults/config.yaml) presents them —
// so a surface that renders the registry top to bottom reads like the file the user edits.
// model-profiles is the template's closing block, so it sits last here too.
var KeyRegistry = bindRows([]Key{
	{
		Path: "servers", Kind: KindStructured,
		Desc:      "The servers you run models on — name, endpoint, and what each one needs.",
		Read:      func(o Options) string { return countSummary(len(o.Servers), "server") },
		Structure: func(o Options) any { return o.Servers },
		fromFile:  fileServers,
	},
	{
		// File-only and not editable, like the list it labels: the rates on every entry are stated in
		// this currency, so changing the label alone would re-denominate them all without touching a
		// number — an edit belongs in the file beside the rates. No validate hook, since a
		// non-editable row runs none; the file pass judges the label instead (currencyField).
		Path: "currency", Kind: KindString, Default: DefaultCurrency,
		Desc:  "The label every server's price: rates are stated in, printed beside each cost; a label only — nothing is converted.",
		field: currencyField(),
	},
	{
		// A kind of its own rather than an enum, even though its values ARE a closed set: EnumValues
		// is static and TestRegistryEnumValuesMatchParseSites recovers each vocabulary from its parse
		// site, while the names this key takes are whatever THIS config's `servers:` list spells. A
		// name that matches no entry is therefore refused where the list is known — at selection —
		// rather than by a vocabulary this table cannot hold.
		//
		// Editable, and the edit is the `/server` SWITCH itself (ADR 0037 decision 4): the surface
		// offers the configured entries, the session moves to the one chosen, and the move records it
		// as the entry the next session starts on (ADR 0036 decision 2) — which is why nothing writes
		// this key through SaveConfigSetting on the surface's behalf.
		Path: "server", Kind: KindServer,
		EnvVar: EnvServer, FlagName: "server",
		Editable: true,
		Desc:     "Which servers: entry a session starts on; /server records the last one chosen.",
		field: stringField(func(o *Options) *string { return &o.StartupServer },
			func(fc fileConfig) *string { return nonEmpty(fc.Server) }),
	},
	{
		// KindServer for its neighbour's reason — the names it takes are whatever THIS config's
		// `servers:` list spells — but NOT editable, and that is deliberate: the settings pane routes
		// ⏎ by a row's Kind and never by its Path, so an editable KindServer row would call the
		// `/server` switch and move the SESSION's upstream instead of the delegation target. A
		// read-only row leaves ADR 0037 decision 4 exactly as it stands one row up, and
		// /sub-agents-server is the single way this key changes.
		Path: "sub-agents-server", Kind: KindServer,
		Desc: "Which servers: entry takes delegations; /sub-agents-server records the choice.",
		Read: func(o Options) string {
			if o.SubAgentsServer == "" {
				return "auto (session server)"
			}
			return o.SubAgentsServer
		},
		fromFile: fileSubAgentsServer,
	},
	{
		// The gate over the row above (ADR 0069), and EDITABLE where that one is not: this key's
		// vocabulary is two words THIS table holds rather than the names a `servers:` list happens to
		// spell, so the pane picks between them in place and moves nothing but the gate. File-only for
		// the target's reason — who gets to choose is a config act rather than an invocation one.
		Path: "sub-agents-choice", Kind: KindEnum, Default: string(SubAgentsChoiceFixed),
		EnumValues: subAgentsChoiceValues,
		Editable:   true,
		Validate:   validateSubAgentsChoice,
		Desc: "Who picks where a delegation runs: fixed = the sub-agents-server key; model = the " +
			"top-level model may say run_on per delegation.",
		// Landed through the row at the file pass, so a word outside the two the key takes is refused
		// there, by the registry's own validator, rather than carried raw for the startup pass to
		// refuse later: resolving it silently to `fixed` would leave the file reading as configured
		// while the model was never offered the choice.
		field: checkedField(ParseSubAgentsChoice, spelled[SubAgentsChoice],
			func(o *Options) *SubAgentsChoice { return &o.SubAgentsChoice },
			func(fc fileConfig) *string { return nonEmpty(fc.SubAgentsChoice) }),
	},
	{
		// The gate over sub_agent's `context` argument — a model-facing surface, so it ships off (ADR
		// 0087 D8). It copies workflow-wake's row rather than the one above: not Editable, since the
		// published schema is settled when the tool set is built and nothing applies a live edit, and
		// so no Validate hook either. A word outside the two is refused by the row's enum check at the
		// file pass. No Class: who is offered a model-facing argument is the global config's to say.
		Path: "sub-agents-context", Kind: KindEnum, Default: SubAgentsContextOff,
		EnumValues: subAgentsContextValues,
		Desc: "Whether sub_agent offers the context argument: on = a delegation may name files apogee " +
			"reads once and hands the child; off = it does not; takes effect at the next start.",
		field: checkedField(ParseSubAgentsContext, subAgentsContextValue,
			func(o *Options) *bool { return &o.SubAgentsContext },
			func(fc fileConfig) *string { return nonEmpty(fc.SubAgentsContext) }),
	},
	{
		Path: "mode", Kind: KindEnum, Default: string(domain.ModeAskBefore), EnumValues: modeValues,
		EnvVar: EnvMode, FlagName: "mode",
		Editable: true, // Shift+Tab drives the same seam this key's live apply does
		Validate: validateSettingMode,
		Desc:     "Autonomy mode: how tool calls are gated, from least to most autonomous.",
		// The file's mode is copied across unjudged, as the flag's is: a mode outside the ladder is
		// the Driver's own ParseMode's to refuse once every source is in, so `mode: fast` in the file
		// under `--mode plan` still starts. Only the variable lands through the row (the env pass).
		field: stringField(func(o *Options) *string { return &o.Mode },
			func(fc fileConfig) *string { return nonEmpty(fc.Mode) }),
	},
	{
		// Prose rather than a value on a line, so it is the one key the pane edits in a field of its
		// own: ⏎ replaces the key list with a multi-line editor and ctrl+s commits it (ADR 0037
		// decision 10). The write persists the block and the apply RE-READS it with its two siblings,
		// for the reason system-prompt-file's does — these three keys are one prompt (ADR 0023).
		Path: "system-prompt-text", Kind: KindText,
		Editable: true,
		Validate: validateSystemPromptText,
		Desc:     "The system prompt written inline — the standing instructions sent ahead of your first message.",
		// The row shows how MUCH prose there is, since no row holds prose; Text carries the prose
		// itself, which is what the editor opens on. Blank when nothing is set inline — the answer
		// every row whose value seeds a field gives, since "none" would be a word standing where the
		// prompt goes. Blank is also what the FILE says, and this projection answers for the file:
		// the embedded default an unset key resolves to (ADR 0064 §1) is pre-filled into the editor
		// by the pane's own row feed, one layer up, so that the diff two reads of config.yaml are
		// compared in never reads a default nobody wrote as somebody's prompt.
		Read: func(o Options) string { return countSummary(lineCount(o.SystemPrompt.Global.Text), "line") },
		Text: func(o Options) string { return o.SystemPrompt.Global.Text },
		// Landed AS GIVEN, where every other landing takes the kind's canonical text: the writer's
		// trailing-newline normalisation is a block scalar's chomp, and what a reader takes out of the
		// file is what this lands, whichever way the file spelt it — so the prose Text reports is the
		// prose Set puts back, newline for newline.
		Set:      land(asIs, func(o *Options) *string { return &o.SystemPrompt.Global.Text }),
		fromFile: fileSystemPrompt,
	},
	{
		// A plain path on a plain line, so the pane types it like any other string. What it names is
		// still the whole system prompt: the write persists the path and the apply RE-READS the block
		// and re-resolves it per model (the dispatcher's system-prompt entry), because these three keys
		// are one prompt and only the file can spell all of it (ADR 0023).
		Path: "system-prompt-file", Kind: KindString,
		Editable: true,
		Validate: validateSystemPromptFile,
		Desc:     "A file to read the system prompt from instead of writing it inline.",
		// The path AS WRITTEN, blank when the key names no file: this value SEEDS an edit field, so a
		// word standing in for emptiness would be a word the next commit persisted as a path, and a row
		// reading "none" against a blank default would arm a reset for a key with no line to remove.
		Read:     func(o Options) string { return o.SystemPrompt.Global.File },
		Set:      land(asIs, func(o *Options) *string { return &o.SystemPrompt.Global.File }),
		fromFile: fileSystemPrompt,
	},
	{
		// The last rung of the prompt ladder (ADR 0064 §2), sitting where the template spells it:
		// under the two global keys, ahead of the per-model map. It changes nothing while any rung
		// above it hits — the row says so rather than pretending an effect it does not have.
		Path: "use-default-prompt", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Fall back to apogee's built-in system prompt when none of the keys above sets one.",
		field: boolField(func(o *Options) *bool { return &o.UseDefaultPrompt },
			func(fc fileConfig) *bool { return fc.UseDefaultPrompt }),
	},
	{
		Path: "system-prompt-models", Kind: KindStructured,
		Desc:      "Per-model system prompts, keyed by resolved model name; a match replaces the global prompt whole.",
		Read:      func(o Options) string { return countSummary(len(o.SystemPrompt.Models), "model") },
		Structure: func(o Options) any { return o.SystemPrompt.Models },
		fromFile:  fileSystemPrompt,
	},
	{
		// The additive channel (ADR 0067): a LIST of prose fragments, so it is structured like
		// `system-prompt-models` and edited the same way — in the human's own editor, which is the
		// only surface that can write a list of blocks. The row answers with the count, because a
		// list of prompts has no one-line value to show.
		Path: "system-prompt-layers", Kind: KindStructured,
		Desc:      "Prompt fragments appended, in listed order, to whichever system prompt is selected.",
		Read:      func(o Options) string { return countSummary(len(o.SystemPrompt.Layers), "layer") },
		Structure: func(o Options) any { return o.SystemPrompt.Layers },
		fromFile:  fileSystemPrompt,
	},
	{
		Path: "context-files.enable", Kind: KindBool, Default: "true",
		Class:    ClassProjectParam,
		Editable: true,
		Desc:     "Fold the workspace context files below into the system prompt at session start.",
		// Answered from the resolved LIST rather than from the switch: the block resolves to the names
		// in force (nil when the feature is off, however it got there — `enable: false`, or an empty
		// `names:`), and the effective outcome is what the row is asked about.
		Read:     func(o Options) string { return boolValue(len(o.ContextFiles) > 0) },
		fromFile: fileContextFiles,
	},
	{
		// The one list the file writes on a single line, and therefore the one a text field can edit
		// (KindStringList): the row is typed as the comma-separated names it shows, and the writer
		// renders them back as the flow sequence the template documents.
		Path: "context-files.names", Kind: KindStringList, Default: "[AGENTS.md]",
		Class:    ClassProjectParam,
		Editable: true,
		Validate: validateContextFileNames, // the startup check itself: contextFilesSettings.validate
		Desc:     "Workspace-root file names folded into the system prompt, in list order.",
		Read:     func(o Options) string { return listValue(o.ContextFiles) },
		Set:      land(parseList, func(o *Options) *[]string { return &o.ContextFiles }),
		fromFile: fileContextFiles,
	},
	{
		// The field carries what the FILE says — an absent key states what an explicit `true` does;
		// the EFFECTIVE value is resolveConfineToWorkspace's, because only it holds this machine's
		// identity.
		Path: "confine-to-workspace", Kind: KindBool, Default: "true",
		Interlocked: true,
		Editable:    false, // the acknowledgement interlock stays single-homed in /confine (ADR 0012)
		Desc:        "Auto's blast radius: filesystem writes fenced to the workspace under OS confinement.",
		field: boolField(func(o *Options) *bool { return &o.ConfineToWorkspace },
			func(fc fileConfig) *bool { return fc.ConfineToWorkspace }),
	},
	{
		Path: "unconfined-hosts", Kind: KindStructured,
		Interlocked: true,
		Desc:        "Machines acknowledged as disposable, where auto mode runs unconfined.",
		Read:        func(o Options) string { return countSummary(len(o.UnconfinedHosts), "host") },
		Structure:   func(o Options) any { return o.UnconfinedHosts },
		fromFile:    fileUnconfinedHosts,
	},
	{
		Path: "web-search-endpoint", Kind: KindString,
		Editable: true,
		Validate: validateSearchEndpoint,
		Desc:     "Search endpoint the web_search tool queries; unset uses DuckDuckGo, off disables it.",
		// Landed through the row at the file pass, delegate-timeout's reason: an endpoint the tool
		// can make nothing of is refused at load in the hook's sentence, so startup, a live re-read
		// and `apogee probe config` all refuse it — rather than a session starting on it and every
		// search failing at call time. Blank text states nothing: the built-in provider lands.
		field: checkedField(asIs, spelled[string], func(o *Options) *string { return &o.WebSearchEndpoint },
			func(fc fileConfig) *string { return nonEmpty(strings.TrimSpace(fc.WebSearch)) }),
	},
	{
		// Granting since ADR 0104 §1: a Project config's entries are carried apart from the layered
		// merge (execlayer.go) and connect only once the user has adopted their pin; the global
		// file's are live as written.
		Path: "mcp-servers", Kind: KindStructured,
		Class:     ClassGranting,
		Desc:      "External MCP servers connected at startup; their tools always ask in auto; a project config's servers connect only once adopted.",
		Read:      func(o Options) string { return countSummary(len(o.MCPServers), "server") },
		Structure: func(o Options) any { return o.MCPServers },
		fromFile:  fileMCPServers,
	},
	{
		// The roster switch, a name list on one line like context-files.names — so the pane edits it
		// in a field and the writer renders it back as the flow sequence the template documents. No
		// validate hook, deliberately: a name matching no tool is a startup NOTICE rather than a
		// refusal (unknownToolNotice), and a hook here would make the settings surface stricter than
		// the file it writes.
		Path: "tools.disabled", Kind: KindStringList,
		Class:    ClassTightenOnly,
		Editable: true,
		Desc:     "Built-in tools to take off the menu, by name; the model is neither offered nor able to call them.",
		// The NAMES rather than a count: the list is short, which tools are off is the whole of what
		// the row is asked, and the value seeds the edit field — blank when nothing is disabled.
		field: listField(func(o *Options) *[]string { return &o.ToolsDisabled },
			func(fc fileConfig) []string {
				if fc.Tools == nil {
					return nil
				}
				return fc.Tools.Disabled
			}),
	},
	{
		// The switch's ADD direction (ADR 0057 decision 3), beside it here because the template puts
		// the two keys in one `tools:` block and the pane reads the registry top to bottom.
		//
		// NOT editable, unlike the list above it: the pane's roster edit is a tool-set SWAP, and the
		// enable direction only reaches a tool the build registers default-off — a state no tool
		// ships in yet, so the row would offer a live edit with nothing to move. It reads its value
		// and sends ⏎ to the file, which is where a default-off tool is lifted today.
		Path: "tools.enabled", Kind: KindStringList,
		Desc: "Built-in tools to put back on the menu — for a tool this build leaves off by default.",
		// The names, for the roster row's reason above; "[]" for a list nobody has set, since adding
		// nothing back is the default rather than an unanswered row.
		field: listField(func(o *Options) *[]string { return &o.ToolsEnabled },
			func(fc fileConfig) []string {
				if fc.Tools == nil {
					return nil
				}
				return fc.Tools.Enabled
			}),
	},
	{
		// The host layer over the network tools' url-safety guard, a name list on one line like the
		// roster above it — same kind, same field editor, and no validate hook for a reason of its own:
		// an entry is normalized permissively where the guard is built (trim, surrounding brackets of an
		// IPv6 literal stripped, IDNA, lowercase, trailing root dot stripped), so what a hook here would
		// refuse is a host spelling the guard itself accepts.
		Path: "url-safety.allow-hosts", Kind: KindStringList,
		Editable: true,
		Desc:     "Hosts the network tools may reach, with their subdomains; empty means every host.",
		// The names, for the roster's reason above — and "[]" for a list nobody has set, since an empty
		// allow list means every host rather than none.
		field: listField(func(o *Options) *[]string { return &o.URLAllowHosts },
			func(fc fileConfig) []string {
				if fc.URLSafety == nil {
					return nil
				}
				return fc.URLSafety.AllowHosts
			}),
	},
	{
		Path: "url-safety.deny-hosts", Kind: KindStringList,
		Class:    ClassTightenOnly,
		Editable: true,
		Desc:     "Hosts the network tools may never reach, with their subdomains; deny wins over the allow list.",
		field: listField(func(o *Options) *[]string { return &o.URLDenyHosts },
			func(fc fileConfig) []string {
				if fc.URLSafety == nil {
					return nil
				}
				return fc.URLSafety.DenyHosts
			}),
	},
	{
		// Tighten-only, and not by the list union the two neighbours above take: a project's `add:`
		// is carried apart from the layered merge (layer.go) to the seam that judges it
		// (security.MergeDangerousRules — a project rule stands only as a new id, or beside the
		// rule it tightens at a strictly higher tier), and its `remove:` is dropped with a notice.
		// Structured and file-only, summarized by what the file changes about the shipped set.
		Path: "dangerous-rules", Kind: KindStructured,
		Class:     ClassTightenOnly,
		Desc:      "Rules the dangerous-action guard adds, or shipped rules it drops by id; a project config may only add.",
		Read:      func(o Options) string { return dangerousRulesSummary(o.DangerousRules) },
		Structure: func(o Options) any { return o.DangerousRules },
		fromFile:  fileDangerousRules,
	},
	{
		// Granting, the one class whose project entries the layered merge never applies: a project
		// rule is carried apart (layer.go) and grants only once the user has adopted its exact text
		// (allow.go, internal/adoption); a global rule is live as written. Structured and file-only,
		// summarized by how many rules are live and how many wait on an answer. The offered read —
		// the one every surface shows — also names the built-in rules riding beside them (ADR 0115);
		// the bare Read is the `allow:` key's own field alone, so it moves with no other key's Copy.
		Path: "allow", Kind: KindStructured,
		Class: ClassGranting,
		Desc:  "Commands and MCP servers that run without asking at an ordinary gate; a project config's rules count only once adopted.",
		Read: func(o Options) string {
			return allowRulesSummary(OfferedAllowRules{Rules: o.AllowRules.Rules})
		},
		Structure: func(o Options) any { return o.AllowRules },
		ReadOffer: func(o Options, offer ProjectOffer) string {
			return allowRulesSummary(offeredAllowRules(o, offer))
		},
		StructureOffer: func(o Options, offer ProjectOffer) any { return offeredAllowRules(o, offer) },
		fromFile:       fileAllowRules,
	},
	{
		Path: "builtin-allow-rules", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Run the Allow rules apogee ships (a plain `git fetch` of a configured remote) without asking.",
		field: boolField(func(o *Options) *bool { return &o.BuiltInAllowRules },
			func(fc fileConfig) *bool { return fc.BuiltInAllowRules }),
	},
	{
		Path: "use-project-skills", Kind: KindBool, Default: "true",
		Class:    ClassProjectParam,
		Editable: true,
		Desc:     "Discover skills from the project's skills/, .claude/skills and .copilot/skills folders as well as the libraries.",
		field: boolField(func(o *Options) *bool { return &o.UseProjectSkills },
			func(fc fileConfig) *bool { return fc.UseProjectSkills }),
	},
	{
		Path: "use-shipped-skills", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Offer the skills apogee ships with, below every skill folder on disk.",
		field: boolField(func(o *Options) *bool { return &o.UseShippedSkills },
			func(fc fileConfig) *bool { return fc.UseShippedSkills }),
	},
	{
		Path: "auto-compact", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Fold older turns into a compact brief before the context window overflows.",
		field: boolField(func(o *Options) *bool { return &o.AutoCompact },
			func(fc fileConfig) *bool { return fc.AutoCompact }),
	},
	{
		Path: "prune-tool-results", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Collapse stale tool results to one-line stubs when history outgrows its budget share.",
		field: boolField(func(o *Options) *bool { return &o.PruneToolResults },
			func(fc fileConfig) *bool { return fc.PruneToolResults }),
	},
	{
		Path: "tool-use-enforcer", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Floor guard: retry a turn that narrated where the model was asked to act.",
		field: boolField(func(o *Options) *bool { return &o.ToolUseEnforcer },
			func(fc fileConfig) *bool { return fc.ToolUseEnforcer }),
	},
	{
		Path: "empty-response-recovery", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Floor guard: retry an empty reply with a completion-check nudge.",
		field: boolField(func(o *Options) *bool { return &o.EmptyResponseRecovery },
			func(fc fileConfig) *bool { return fc.EmptyResponseRecovery }),
	},
	{
		Path: "tool-call-repair", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Floor guard: correct an unknown or malformed tool call and retry it.",
		field: boolField(func(o *Options) *bool { return &o.ToolCallRepair },
			func(fc fileConfig) *bool { return fc.ToolCallRepair }),
	},
	{
		Path: "tool-loop-breaker", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Floor guard: break an identical repeated tool call, or an exact A-B-A-B alternation, with a directive naming the repeat.",
		field: boolField(func(o *Options) *bool { return &o.ToolLoopBreaker },
			func(fc fileConfig) *bool { return fc.ToolLoopBreaker }),
	},
	{
		Path: "tool-result-cap", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Floor guard: trim an older oversized tool result to its budget share in the request.",
		field: boolField(func(o *Options) *bool { return &o.ToolResultCap },
			func(fc fileConfig) *bool { return fc.ToolResultCap }),
	},
	{
		Path: "read-cache", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Floor guard: cap a re-read of a file unchanged since apogee last read it.",
		field: boolField(func(o *Options) *bool { return &o.ReadCache },
			func(fc fileConfig) *bool { return fc.ReadCache }),
	},
	{
		Path: "tool-call-salvage", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Floor guard: run a tool call the model wrote as JSON in its text instead of on the wire.",
		field: boolField(func(o *Options) *bool { return &o.ToolCallSalvage },
			func(fc fileConfig) *bool { return fc.ToolCallSalvage }),
	},
	{
		Path: "context-fill-notice", Kind: KindBool, Default: "false",
		Editable: true,
		Desc: "Tell the model how close it is to automatic compaction (50/75/90) on its tool " +
			"results. Not a Floor guard: off until bench evidence turns it on.",
		field: boolField(func(o *Options) *bool { return &o.ContextFillNotice },
			func(fc fileConfig) *bool { return fc.ContextFillNotice }),
	},
	{
		Path: "stable-system-message", Kind: KindEnum, Default: string(domain.DefaultStableSystemMode),
		EnumValues: stableSystemValues,
		Editable:   true,
		Validate:   validateStableSystemMessage,
		Desc: "Keep the system message byte-identical within a session, so a server can cache " +
			"it. auto = only on a local server. Not a Floor guard: --bypass turns it off.",
		field: checkedField(domain.ParseStableSystemMode, domain.StableSystemMode.Text,
			func(o *Options) *domain.StableSystemMode { return &o.StableSystemMessage },
			func(fc fileConfig) *string { return (*string)(fc.StableSystemMessage) }),
	},
	{
		Path: "git-tools-need-repo", Kind: KindBool, Default: "false",
		Editable: true,
		Desc: "Leave the git tools off the menu when the workspace is not a git repository. Not " +
			"a Floor guard: off until bench evidence turns it on.",
		field: boolField(func(o *Options) *bool { return &o.GitToolsNeedRepo },
			func(fc fileConfig) *bool { return fc.GitToolsNeedRepo }),
	},
	{
		Path: "empty-retry-ladder", Kind: KindBool, Default: "false",
		Editable: true,
		Desc: "Make the second and third empty-reply retries ask for the next step (write the " +
			"first file, or make the next tool call) instead of repeating the first nudge. Not a " +
			"Floor guard: off until bench evidence turns it on.",
		field: boolField(func(o *Options) *bool { return &o.EmptyRetryLadder },
			func(fc fileConfig) *bool { return fc.EmptyRetryLadder }),
	},
	{
		Path: "first-write-nudge", Kind: KindBool, Default: "false",
		Editable: true,
		Desc: "Until the first file write, end every request with a note asking the model to " +
			"write a small first file now rather than plan the whole solution first. Not a Floor " +
			"guard: off until bench evidence turns it on.",
		field: boolField(func(o *Options) *bool { return &o.FirstWriteNudge },
			func(fc fileConfig) *bool { return fc.FirstWriteNudge }),
	},
	{
		Path: "reasoning-off-after-stall", Kind: KindBool, Default: "false",
		Editable: true,
		Desc: "After a reply of reasoning only, or one cut off at the output cap that showed little " +
			"else and no complete tool call, ask for reasoning off " +
			"until the next file-changing tool call or the end of the exchange, where the server " +
			"can switch it off. Not a Floor guard: off until bench evidence turns it on.",
		field: boolField(func(o *Options) *bool { return &o.ReasoningOffAfterStall },
			func(fc fileConfig) *bool { return fc.ReasoningOffAfterStall }),
	},
	{
		Path: "delegate-max-steps", Kind: KindInt, Default: strconv.Itoa(defaultDelegateMaxSteps),
		Editable: true,
		Validate: validateDelegateMaxSteps,
		Desc: "Turns a delegated sub-agent may take before apogee ends it; 0 lets it run " +
			"unbounded; takes effect at the next start.",
		// A pointer on disk, unlike context-window below: 0 is a VALUE here ("no cap"), not the
		// absence of one. Landed through the row at the file pass, delegate-max-depth's reason: a
		// negative cap is refused there in the row's own sentence — a cap that quietly resolved to
		// the default would leave the file reading as configured under a bound nobody set.
		field: checkedField(strconv.Atoi, strconv.Itoa, func(o *Options) *int { return &o.DelegateMaxSteps },
			func(fc fileConfig) *string { return countText(fc.DelegateMaxSteps) }),
	},
	{
		Path: "delegate-fanout-rounds", Kind: KindInt, Default: strconv.Itoa(defaultDelegateFanOutRounds),
		Editable: true,
		Validate: validateDelegateFanOutRounds,
		Desc: "Rounds of the server's parallel-agents width one reply may fan out (calls past " +
			"rounds × width are refused and must be delegated again); 0 switches the ceiling off; " +
			"takes effect at the next start.",
		// A pointer on disk, delegate-max-steps's reason: 0 is a VALUE here ("no ceiling"); landed
		// through the row at the file pass, so a negative ceiling is refused in the row's sentence.
		field: checkedField(strconv.Atoi, strconv.Itoa, func(o *Options) *int { return &o.DelegateFanOutRounds },
			func(fc fileConfig) *string { return countText(fc.DelegateFanOutRounds) }),
	},
	{
		Path: "delegate-max-depth", Kind: KindInt, Default: strconv.Itoa(defaultDelegateMaxDepth),
		Editable: true,
		Validate: validateDelegateMaxDepth,
		Desc: "How deep delegation may nest: 1 lets the session delegate and its delegates not; " +
			"at least 1; takes effect at the next start.",
		// Landed through the row at the file pass, re-stream-budget's reason: a 0 or a negative
		// bound is refused there in the row's own sentence — a depth that quietly resolved to the
		// default would leave the file reading as configured under a bound nobody set. A pointer on
		// disk, so an absent key still resolves to the default.
		field: checkedField(strconv.Atoi, strconv.Itoa, func(o *Options) *int { return &o.DelegateMaxDepth },
			func(fc fileConfig) *string { return countText(fc.DelegateMaxDepth) }),
	},
	{
		Path: "delegate-max-tokens", Kind: KindInt, Default: strconv.Itoa(defaultDelegateMaxTokens),
		Editable: true,
		Validate: validateDelegateMaxTokens,
		Desc: "Prompt tokens a delegated sub-agent may spend in all before apogee ends it; 0 lets " +
			"it run unbounded; takes effect at the next start.",
		// A pointer on disk, delegate-max-steps's reason: 0 is a VALUE here ("no bound"); landed
		// through the row at the file pass, so a negative bound is refused in the row's sentence.
		field: checkedField(strconv.Atoi, strconv.Itoa, func(o *Options) *int { return &o.DelegateMaxTokens },
			func(fc fileConfig) *string { return countText(fc.DelegateMaxTokens) }),
	},
	{
		// A length of time, so the writer's plain string with a hook that parses it — `ui.stall-after`'s
		// posture, for its reason: the kind carries the shape, the hook carries the contract.
		Path: "delegate-timeout", Kind: KindString, Default: defaultDelegateTimeoutText,
		Editable: true,
		Validate: validateDelegateTimeout,
		Desc: "Wall-clock time a delegated sub-agent may run before apogee ends it; 0 lets it run " +
			"unbounded; takes effect at the next start.",
		// The limit as a DURATION prints itself (`2h0m0s`), a spelling the key takes back — so the
		// value seeding an edit field is one the next commit persists unchanged.
		//
		// The file's text lands through the row: an absent key resolves to the default, an explicit
		// `0` is off, and text no duration can be made of is refused at the file pass in the sentence
		// that quotes it — a bound that quietly resolved to the default would leave the file reading
		// as configured while a delegation ran under a limit nobody set, and refusing at the pass
		// rather than at startup alone is what makes a bad value in a LIVE-edited file refuse on the
		// re-read too.
		field: checkedField(ParseDelegateTimeout, time.Duration.String,
			func(o *Options) *time.Duration { return &o.DelegateTimeout },
			func(fc fileConfig) *string { return fc.DelegateTimeout }),
	},
	{
		// A length of time, delegate-timeout's posture exactly: the kind carries the shape, the hook
		// carries the contract, and `0` is a VALUE (off) rather than an absent key.
		Path: "stream-idle-timeout", Kind: KindString, Default: defaultStreamIdleTimeoutText,
		Editable: true,
		Validate: validateStreamIdleTimeout,
		Desc: "How long a streamed reply may stay silent before apogee cuts it and re-sends the " +
			"request; 0 waits for as long as the server takes; takes effect at the next start.",
		// Landed through the row at the file pass, delegate-timeout's reason: a silence bound that
		// quietly resolved to the default would cut a slow server's stream under a limit nobody set.
		field: checkedField(ParseStreamIdleTimeout, time.Duration.String,
			func(o *Options) *time.Duration { return &o.StreamIdleTimeout },
			func(fc fileConfig) *string { return fc.StreamIdleTimeout }),
	},
	{
		// A count, delegate-fanout-rounds's posture: 0 is a VALUE (never re-stream) rather than an
		// absent key, and a negative one is refused at the row.
		Path: "re-stream-budget", Kind: KindInt, Default: strconv.Itoa(defaultRestreamBudget),
		Editable: true,
		Validate: validateRestreamBudget,
		Desc: "How many times one Turn re-sends a request after a transient upstream fault before " +
			"the Turn fails; 0 never re-streams; takes effect at the next start.",
		// Landed through the row at the file pass rather than copied, stream-idle-timeout's reason:
		// a negative budget is refused there in the row's own sentence — a Turn whose budget quietly
		// resolved to the default would ride out faults nobody asked it to.
		field: checkedField(strconv.Atoi, strconv.Itoa, func(o *Options) *int { return &o.RestreamBudget },
			func(fc fileConfig) *string {
				if fc.RestreamBudget == nil {
					return nil
				}
				text := strconv.Itoa(int(*fc.RestreamBudget))
				return &text
			}),
	},
	{
		// A count, delegate-fanout-rounds's posture on disk — a pointer, because 0 is a VALUE here
		// (never restart) — but FILE-ONLY, so no Validate hook (a non-editable row runs none): the
		// row's parse (parseWorkflowRetries) refuses a negative count at the file pass instead,
		// workflow-wake's posture, in a sentence naming the key. A project file stating one skips
		// the whole project layer with a notice rather than stopping the start. Its default is the
		// engine's own (domain.DefaultWorkflowRetries), so the host's and an embedder's zero Config
		// agree.
		Path: "workflow-retries", Kind: KindInt, Default: strconv.Itoa(domain.DefaultWorkflowRetries),
		Class: ClassProjectParam,
		Desc: "How many times a workflow restarts an item with a fresh sub-agent after a fault, a " +
			"missing receipt, or a cap its continuations did not clear; 0 never restarts one; takes " +
			"effect at the next start.",
		field: checkedField(parseWorkflowRetries, strconv.Itoa, func(o *Options) *int { return &o.WorkflowRetries },
			func(fc fileConfig) *string { return countText(fc.WorkflowRetries) }),
	},
	{
		// workflow-retries's posture exactly, for the continuation bound.
		Path: "workflow-continuations", Kind: KindInt,
		Default: strconv.Itoa(domain.DefaultWorkflowContinuations),
		Class:   ClassProjectParam,
		Desc: "How many times a workflow continues a capped sub-agent within one attempt, each " +
			"continuation seeded with the rounds before it; 0 never continues one; takes effect at " +
			"the next start.",
		field: checkedField(parseWorkflowContinuations, strconv.Itoa,
			func(o *Options) *int { return &o.WorkflowContinuations },
			func(fc fileConfig) *string { return countText(fc.WorkflowContinuations) }),
	},
	{
		// A two-word enum, sub-agents-choice's pattern, landed through the row at the file pass so
		// a word outside `on` | `off` — a YAML `true` among them — is refused there by the key's own
		// admission (the kind's vocabulary, then ParseWorkflowWake) rather than read as a switch
		// nobody spelled. File-only, so no Validate hook: a non-editable row carries none.
		Path: "workflow-wake", Kind: KindEnum, Default: WorkflowWakeOn,
		EnumValues: workflowWakeValues,
		Class:      ClassProjectParam,
		Desc: "Whether a background workflow's end wakes the agent: on = it takes a turn to read " +
			"the result; off = the note waits for your next message; takes effect at the next start.",
		field: checkedField(ParseWorkflowWake, workflowWakeValue,
			func(o *Options) *bool { return &o.WorkflowWake },
			func(fc fileConfig) *string { return nonEmpty(fc.WorkflowWake) }),
	},
	{
		// A count with all four layers, the first key past server/mode/bypass to carry them: a budget
		// is a fact about one invocation as much as about a host, so `--max-turns` and the variable
		// sit above the file. Landed through the row at the file pass, re-stream-budget's reason — a
		// negative count is refused in the row's sentence rather than read as "no budget", which
		// would let run on a job somebody meant to bound. Editable, with the hook the file and env
		// passes refuse through, and startup-only like the delegate-* bounds: only `apogee headless`
		// reads the key, once per run, so a pane edit reaches the next headless start. The flag pass
		// copies its value unjudged, so headless refuses a negative flag itself after resolution.
		Path: "headless-max-turns", Kind: KindInt, Default: "0",
		EnvVar: EnvHeadlessMaxTurns, FlagName: "max-turns",
		Editable: true,
		Validate: validateHeadlessMaxTurns,
		Desc: "Turns one apogee headless run may take before it stops at a Turn boundary; 0 sets " +
			"no budget; read by apogee headless only; takes effect at the next start.",
		field: checkedField(parseHeadlessMaxTurns, strconv.Itoa,
			func(o *Options) *int { return &o.HeadlessMaxTurns },
			func(fc fileConfig) *string {
				if fc.HeadlessMaxTurns == nil {
					return nil
				}
				text := strconv.Itoa(int(*fc.HeadlessMaxTurns))
				return &text
			}),
	},
	{
		// A length of time with all four layers, headless-max-turns's posture, spelled the way
		// delegate-timeout is: a duration prints itself (`1h30m0s`), a spelling the key takes back.
		Path: "headless-max-wall-time", Kind: KindString, Default: "0",
		EnvVar: EnvHeadlessMaxWallTime, FlagName: "max-wall-time",
		Editable: true,
		Validate: validateHeadlessMaxWallTime,
		Desc: "Wall-clock time one apogee headless run may take before it stops at a Turn " +
			"boundary; 0 sets no budget; read by apogee headless only; takes effect at the next start.",
		field: checkedField(parseHeadlessMaxWallTime, time.Duration.String,
			func(o *Options) *time.Duration { return &o.HeadlessMaxWallTime },
			func(fc fileConfig) *string { return fc.HeadlessMaxWallTime }),
	},
	{
		// A switch, undo-snapshots's shape — but live: the per-server stats store is opened or
		// stopped the moment the pane commits the edit (ADR 0037 decision 8), because nothing about
		// it is wired into the engine; the Driver's recorder holds it (ADR 0085).
		Path: "server-stats", Kind: KindBool, Default: "true",
		Editable: true,
		Desc: "Record how fast and how reliably each server answers into " +
			"~/.apogee/server-stats.jsonl; off neither writes nor reads the file.",
		field: boolField(func(o *Options) *bool { return &o.ServerStats },
			func(fc fileConfig) *bool { return fc.ServerStats }),
	},
	{
		// server-stats's shape and as live: the Driver's gate over the recall store is all it moves.
		// It names no Class, so a Project config cannot set it: whether the user's own prompts are
		// kept is not a repository's to say.
		Path: "prompt-recall", Kind: KindBool, Default: "true",
		Editable: true,
		Desc: "Keep the prompts you send in ~/.apogee/prompts/ so ↑ recalls them in later sessions; " +
			"off neither writes nor reads the files, and deletes none.",
		field: boolField(func(o *Options) *bool { return &o.PromptRecall },
			func(fc fileConfig) *bool { return fc.PromptRecall }),
	},
	{
		Path: "undo-snapshots", Kind: KindBool, Default: "true",
		Editable: true,
		Desc: "Snapshot the workspace around each exchange so /undo survives a relaunch and " +
			"covers subprocess and MCP writes; takes effect at the next start.",
		field: boolField(func(o *Options) *bool { return &o.UndoSnapshots },
			func(fc fileConfig) *bool { return fc.UndoSnapshots }),
	},
	{
		Path: "auto-title", Kind: KindBool, Default: "true",
		Editable: true,
		Desc: "Name a new session from its first prompt, and an unnamed delegation from its " +
			"task, with one small extra completion each.",
		field: boolField(func(o *Options) *bool { return &o.AutoTitle },
			func(fc fileConfig) *bool { return fc.AutoTitle }),
	},
	{
		// On unless the file says otherwise, the value the starter template ships as an active line —
		// so a config that omits the key and one seeded on first run come back the same way.
		Path: "remember-model", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Record the model you pick into its servers: entry and come back on it next start.",
		field: boolField(func(o *Options) *bool { return &o.RememberModel },
			func(fc fileConfig) *bool { return fc.RememberModel }),
	},
	{
		// Read once, at the interactive TUI's boot (ADR 0097), so the pane does not write it. It names
		// no EnvVar on purpose: APOGEE_NO_UPDATE_CHECK only forces it off and is applied by hand
		// (applyNoUpdateCheck) — the one override ADR 0043 lets bypass this row.
		Path: "update-check", Kind: KindBool, Default: "true",
		Desc: "On each TUI start, ask github.com once whether a newer release is out and name the " +
			"upgrade command on the version row.",
		field: boolField(func(o *Options) *bool { return &o.UpdateCheck },
			func(fc fileConfig) *bool { return fc.UpdateCheck }),
	},
	{
		Path: "context-window", Kind: KindInt, Default: "0",
		Editable: true,
		Validate: validateContextWindow,
		Desc:     "Pin the model context window in tokens; 0 discovers it from the server, live.",
		// A whole count rather than a pointer on disk, so PRESENCE is the positive value: 0 and absent
		// both mean unpinned, and the heartbeat's live observation stands (ADR 0024). A fractional or
		// negative value never gets this far — TokenCount refuses it at the decode.
		field: intField(func(o *Options) *int { return &o.ContextWindow },
			func(fc fileConfig) *int {
				n := int(fc.ContextWindow)
				return atLeast(1, &n)
			}),
	},
	{
		// Editable, and the edit is honoured at the NEXT start, for `response-reserve`'s reason below:
		// the room is read off the file into the Budget the session opens with, and no seam behind it
		// can be re-pointed. The description says so out loud so a row that took the write without
		// changing the session reads as the key's contract rather than as a failure.
		Path: "working-window", Kind: KindInt, Default: "0",
		Editable: true,
		Validate: validateWorkingWindow,
		Desc: "Bound the room the Budget works in to this many tokens; 0 uses the whole " +
			"window; takes effect at the next start.",
		// Presence is the positive value here too, for context-window's reason: 0 and absent both
		// mean "this run bounds nothing of its own". Landed through the row at the file pass,
		// delegate-max-steps's reason: a negative room is refused there in the row's own sentence
		// rather than read as the whole window.
		field: checkedField(strconv.Atoi, strconv.Itoa, func(o *Options) *int { return &o.WorkingWindow },
			func(fc fileConfig) *string { return countText(fc.WorkingWindow) }),
	},
	{
		// Editable, and the edit is honoured at the NEXT start — the share is read off the file into
		// the budget the session opens with and no seam behind it can be re-pointed — which the
		// description says out loud for `ui.inspector`'s reason: a row that took the write without
		// changing the session must read as the key's contract rather than as a failure.
		Path: "response-reserve", Kind: KindFloat, Default: "0",
		Editable: true,
		Validate: validateResponseReserve,
		Desc: "Share of the window held back for the reply, above 0 and below 1; " +
			"0 takes apogee's own 0.20; takes effect at the next start.",
		// The share in the SHORTEST spelling that reads back as the same number, which is the spelling
		// the writer persists too — so the value seeding an edit field is one the next commit writes
		// back unchanged.
		//
		// Presence is the positive value, for context-window's reason: the loader accepts nothing but
		// 0 and the open range (0, 1), so 0 is "unset" and apogee's built-in share stands.
		field: floatField(func(o *Options) *float64 { return &o.ResponseReserve },
			func(fc fileConfig) *float64 {
				if fc.ResponseReserve <= 0 {
					return nil
				}
				return &fc.ResponseReserve
			}),
	},
	{
		Path: "present.auto-open", Kind: KindBool, Default: "true",
		Editable: true,
		Desc:     "Open a presented document in its application on a local desktop run.",
		field: presentBool(func(p *PresentSettings) *bool { return &p.AutoOpen },
			func(p *presentConfig) *bool { return p.AutoOpen }),
	},
	{
		Path: "present.command", Kind: KindString,
		Editable: true,
		Desc:     "Open presented documents with this application instead of the OS default ({path} = the file).",
		field: presentField(asIs, spelled[string], func(p *PresentSettings) *string { return &p.Command },
			func(p *presentConfig) *string { return &p.Command }),
	},
	{
		Path: "present.command-on-model-documents", Kind: KindBool, Default: "false",
		// NOT editable here, and it is the one `present.` key that is not: this is the opt-in that
		// lets present.command run on a path the MODEL chose, so it is turned on in the config file
		// beside the prose that says what that means, never by one keypress next to the command it
		// arms. The pane still shows it and ⏎ still opens the file on it (editPointer), which is the
		// whole of "file-only" here.
		Editable: false,
		Desc:     "Let present.command run on a document the model named; off = the path is shown instead.",
		// A plain bool on disk, not a pointer: its default is off, so the absent key and `false` are
		// one answer, and the file states the key whenever it carries the block.
		field: presentBool(func(p *PresentSettings) *bool { return &p.CommandOnModelDocuments },
			func(p *presentConfig) *bool { return &p.CommandOnModelDocuments }),
	},
	{
		Path: "present.port", Kind: KindInt, Default: "0",
		Editable: true,
		Validate: validatePresentPort,
		Desc:     "The built-in document server's port; 0 picks a free one per session.",
		field: presentField(strconv.Atoi, strconv.Itoa, func(p *PresentSettings) *int { return &p.Port },
			func(p *presentConfig) *int { return &p.Port }),
	},
	{
		Path: "present.host", Kind: KindString,
		Editable: true,
		Desc:     "Address the printed document URL advertises; empty is detected from the SSH connection.",
		field: presentField(asIs, spelled[string], func(p *PresentSettings) *string { return &p.Host },
			func(p *presentConfig) *string { return &p.Host }),
	},
	{
		Path: "ui.spinner", Kind: KindEnum, Default: domain.UIDefaultText(domain.UIKeySpinner),
		EnumValues: spinnerValues,
		Editable:   true,
		Validate:   uiKeyValidator(domain.UIKeySpinner),
		Desc:       "The status-line spinner animation shown while a turn runs.",
		// Copied across as the file names it: UIPrefs.Validate judges the name at ResolveOptions, so
		// an unknown one reaches startup as an error rather than being quietly dropped at the load.
		field: uiField(domain.UIKeySpinner, named[domain.SpinnerStyle], spelled[domain.SpinnerStyle],
			func(u *domain.UIPrefs) *domain.SpinnerStyle { return &u.Spinner },
			func(u *uiConfig) *domain.SpinnerStyle { return nonEmptyName[domain.SpinnerStyle](u.Spinner) }),
	},
	{
		Path: "ui.spinner-color", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeySpinnerColor),
		Editable: true,
		Desc:     "Run the ten-second colour loop over the spinner glyph.",
		field: uiBool(domain.UIKeySpinnerColor, func(u *domain.UIPrefs) *bool { return &u.SpinnerColor },
			func(u *uiConfig) *bool { return u.SpinnerColor }),
	},
	{
		Path: "ui.glyphs", Kind: KindEnum, Default: domain.UIDefaultText(domain.UIKeyGlyphs),
		EnumValues: glyphsValues,
		Editable:   true,
		Validate:   uiKeyValidator(domain.UIKeyGlyphs),
		Desc:       "The symbols the screen is drawn with; safe swaps the ones a terminal font may lack.",
		// Copied across as the file names it, ui.spinner's posture: UIPrefs.Validate judges the name
		// at ResolveOptions, so an unknown one reaches startup as an error.
		field: uiField(domain.UIKeyGlyphs, named[domain.GlyphSet], spelled[domain.GlyphSet],
			func(u *domain.UIPrefs) *domain.GlyphSet { return &u.Glyphs },
			func(u *uiConfig) *domain.GlyphSet { return nonEmptyName[domain.GlyphSet](u.Glyphs) }),
	},
	{
		Path: "ui.show-scrollbar", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeyShowScrollbar),
		Editable: true,
		Desc:     "Paint the scroll bar on the transcript, on any overflowing popup and on an overflowing prompt box, and reserve its column.",
		field: uiBool(domain.UIKeyShowScrollbar, func(u *domain.UIPrefs) *bool { return &u.ShowScrollbar },
			func(u *uiConfig) *bool { return u.ShowScrollbar }),
	},
	{
		// A dynamic vocabulary (KindScheme), so EnumValues is empty and the surface asks the session
		// which schemes exist — the built-ins plus every `*.yaml` in <apogee-home>/schemes/, where a
		// user file shadows a built-in of the same name.
		Path: "ui.color-scheme", Kind: KindScheme, Default: domain.UIDefaultText(domain.UIKeyColorScheme),
		Editable: true,
		Validate: validateColorSchemeName,
		Desc:     "Palette the screen is drawn in; ~/.apogee/schemes/<name>.yaml shadows a built-in.",
		// Copied across unjudged: an unresolvable name is answered with a warning and the default
		// palette where wire.go resolves it, never with a load error (ADR 0040).
		field: uiField(domain.UIKeyColorScheme, asIs, spelled[string],
			func(u *domain.UIPrefs) *string { return &u.ColorScheme },
			func(u *uiConfig) *string { return nonEmpty(u.ColorScheme) }),
	},
	{
		// A length of time, which this table has no kind for — and one key is not a vocabulary, so it
		// is the writer's plain string with a hook that parses it, the posture present.port takes with
		// its range: the kind carries the shape, and the hook carries the contract the kind cannot.
		Path: "ui.stall-after", Kind: KindString, Default: domain.UIDefaultText(domain.UIKeyStallAfter),
		Editable: true,
		Validate: uiKeyValidator(domain.UIKeyStallAfter),
		Desc:     "Engine silence after which a running turn is marked quiet on the status line; 0 turns it off.",
		// The threshold as a DURATION prints itself (`1m30s`), a spelling the key takes back — so the
		// value seeding an edit field is one the next commit persists unchanged.
		field: uiStallAfter(),
	},
	{
		// No validate hook and none possible: a bool's kind IS its whole contract. Editable, and the
		// edit is honoured at the NEXT start — the observer is installed while the engine is
		// constructed — which the description says out loud so a row that took the write without
		// changing the session reads as the key's contract rather than as a failure.
		Path: "ui.inspector", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeyInspector),
		Editable: true,
		Desc:     "Capture raw request/response traffic for /inspect; takes effect at the next start.",
		// What this RUN is capturing, which for a startup-only key is what the file said when it
		// started: a row edited mid-session goes on reporting the armed state until the next start,
		// the same fact the description states.
		field: uiBool(domain.UIKeyInspector, func(u *domain.UIPrefs) *bool { return &u.Inspector },
			func(u *uiConfig) *bool { return u.Inspector }),
	},
	{
		// A bool like ui.spinner-color beside it, and applied the same way: its whole effect is on
		// THIS screen, so the renderer applies it to itself and the binary's dispatcher never sees it
		// (internal/tui's settingsApplyLocal).
		Path: "ui.skill-suggestions", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeySkillSuggestions),
		Editable: true,
		Desc: "Show the skills that fit the message you are typing in a band above the input box; " +
			"Tab opens the / menu on them.",
		field: uiBool(domain.UIKeySkillSuggestions, func(u *domain.UIPrefs) *bool { return &u.SkillSuggestions },
			func(u *uiConfig) *bool { return u.SkillSuggestions }),
	},
	{
		// A bool like ui.skill-suggestions beside it, applied the same way (the renderer's own
		// settingsApplyLocal) — and the one `ui:` key the program writes as well as reads: the fold
		// gesture on a task-list card records the flip here silently, so the choice outlives the
		// session (ADR 0035 addendum).
		Path: "ui.task-list-open", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeyTaskListOpen),
		Editable: true,
		Desc: "Start with the task-list cards in the transcript open; a click on one folds them all " +
			"and records the choice here.",
		field: uiBool(domain.UIKeyTaskListOpen, func(u *domain.UIPrefs) *bool { return &u.TaskListOpen },
			func(u *uiConfig) *bool { return u.TaskListOpen }),
	},
	{
		// ui.task-list-open's twin for the Tools umbrella: a bool the renderer applies to itself and
		// the fold gesture on a large umbrella writes back silently (ADR 0035 addendum). It defaults
		// OFF, unlike its twin — a large umbrella is a finished burst of calls, and folding it out of
		// the box is the point; what "large" means is the row below.
		Path: "ui.tools-open", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeyToolsOpen),
		Editable: true,
		Desc: "Large Tools umbrellas (more type rows than `ui.tools-fold-over`) start open; " +
			"a click on one folds them all and records the choice here. An umbrella " +
			"`ui.tools-auto-collapse` folded as settled ignores it.",
		field: uiBool(domain.UIKeyToolsOpen, func(u *domain.UIPrefs) *bool { return &u.ToolsOpen },
			func(u *uiConfig) *bool { return u.ToolsOpen }),
	},
	{
		// A count, and the range is the whole contract — sessions.max-count's shape with a floor and
		// no ceiling: how many type rows an umbrella may show before it is "large" is the user's
		// call, and only a negative one is meaningless. 0 is the documented "never": no umbrella can
		// have fewer than zero rows, so none is ever large.
		Path: "ui.tools-fold-over", Kind: KindInt, Default: domain.UIDefaultText(domain.UIKeyToolsFoldOver),
		Editable: true,
		Validate: uiKeyValidator(domain.UIKeyToolsFoldOver),
		Desc: "Type rows a Tools umbrella may show before it is large and obeys `ui.tools-open` " +
			"(unless `ui.tools-auto-collapse` folds it settled); 0 makes none large.",
		// A pointer on disk: the explicit `0` ("never") is told from an absent key, which keeps the
		// default; a negative count is UIPrefs.Validate's to refuse, not the load's.
		field: uiField(domain.UIKeyToolsFoldOver, strconv.Atoi, strconv.Itoa,
			func(u *domain.UIPrefs) *int { return &u.ToolsFoldOver },
			func(u *uiConfig) *int { return countPtr(u.ToolsFoldOver) }),
	},
	{
		// The size rule's override for finished tool work: a bool the renderer applies to itself,
		// read but never written back — a block the reader opens stays open as view state only. It
		// reaches every Tools umbrella, a group of one included, and Sub-agent or Skill group (ADR 0035
		// amendment of 2026-11-20). It defaults ON: finished work is history, and its one-row Group
		// summary or group header is what is worth reading.
		Path: "ui.tools-auto-collapse", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeyToolsAutoCollapse),
		Editable: true,
		Desc: "Fold settled tool work the reader has not touched to one row: a Tools umbrella, a " +
			"single call's group of one included, to its summary, whatever its size, a Sub-agents or " +
			"Skill group to its header; false leaves every umbrella to `ui.tools-open` and " +
			"`ui.tools-fold-over`, so a single call's group starts open.",
		field: uiBool(domain.UIKeyToolsAutoCollapse, func(u *domain.UIPrefs) *bool { return &u.ToolsAutoCollapse },
			func(u *uiConfig) *bool { return u.ToolsAutoCollapse }),
	},
	{
		// A bool like ui.show-scrollbar, applied the same way (the renderer's own
		// settingsApplyLocal): its whole effect is the pointer over THIS screen. Off by default, and
		// on it still waits for the terminal to answer an OSC 22 query (ADR 0106) — which the
		// description says, so a row reading true over an unchanged pointer reads as the terminal's
		// answer rather than a failed write.
		Path: "ui.pointer-shapes", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeyPointerShapes),
		Editable: true,
		Desc: "Show a text or hand mouse pointer over what a click does; " +
			"only on a terminal that answers an OSC 22 query.",
		field: uiBool(domain.UIKeyPointerShapes, func(u *domain.UIPrefs) *bool { return &u.PointerShapes },
			func(u *uiConfig) *bool { return u.PointerShapes }),
	},
	{
		Path: "ui.notify", Kind: KindEnum, Default: domain.UIDefaultText(domain.UIKeyNotify),
		EnumValues: notifyValues,
		Editable:   true,
		Validate:   uiKeyValidator(domain.UIKeyNotify),
		Desc:       "How the terminal is told apogee waits on you: the bell, an OSC 9 desktop notification, both, or off.",
		// Copied across as the file names it, ui.spinner's posture: UIPrefs.Validate judges the name
		// at ResolveOptions. An absent key keeps the shipped bell — nonEmptyName leaves the default
		// standing — though a zero UIPrefs.Notify reads as off.
		field: uiField(domain.UIKeyNotify, named[domain.NotifyMode], spelled[domain.NotifyMode],
			func(u *domain.UIPrefs) *domain.NotifyMode { return &u.Notify },
			func(u *uiConfig) *domain.NotifyMode { return nonEmptyName[domain.NotifyMode](u.Notify) }),
	},
	{
		// A bool like ui.skill-suggestions, applied the same way (the renderer's own
		// settingsApplyLocal): the poll chain that runs the fetch is the renderer's, so a flip is
		// live. The one `ui:` key whose effect leaves the screen — a fetch touches the network and
		// writes remote-tracking refs — which the manual says out loud.
		Path: "ui.git-fetch", Kind: KindBool, Default: domain.UIDefaultText(domain.UIKeyGitFetch),
		Editable: true,
		Desc:     "Run a periodic `git fetch` so the footer's ↓ count sees new upstream commits.",
		field: uiBool(domain.UIKeyGitFetch, func(u *domain.UIPrefs) *bool { return &u.GitFetch },
			func(u *uiConfig) *bool { return u.GitFetch }),
	},
	{
		// A word of the nested `side-panel:` block, applied by the renderer itself (settingsApplyLocal)
		// since its whole effect is the column on THIS screen. Copied across as the file names it,
		// ui.spinner's posture: UIPrefs.Validate judges the name at ResolveOptions. The path is three
		// segments deep, which the scalar writer reaches; the host still routes a write of it
		// through the `side-panel:` block's own writer, with the rest of that block.
		Path: "ui.side-panel.show", Kind: KindEnum, Default: domain.UIDefaultText(domain.UIKeySidePanelShow),
		EnumValues: sidePanelValues,
		Editable:   true,
		Validate:   uiKeyValidator(domain.UIKeySidePanelShow),
		Desc: "When the side panel is drawn right of the transcript: auto on a wide window, on down to " +
			"its floor width, or off.",
		field: uiField(domain.UIKeySidePanelShow, named[domain.SidePanelShow], spelled[domain.SidePanelShow],
			func(u *domain.UIPrefs) *domain.SidePanelShow { return &u.SidePanelShow },
			func(u *uiConfig) *domain.SidePanelShow {
				if u.SidePanel == nil {
					return nil
				}
				return nonEmptyName[domain.SidePanelShow](u.SidePanel.Show)
			}),
	},
	{
		// A count of the nested `side-panel:` block, applied by the renderer itself (settingsApplyLocal)
		// as ui.side-panel.show is, and written through the same setting writer. The floor is the whole
		// contract — ui.tools-fold-over's shape with a floor of 24 — and the window's own limit is the
		// layout's clamp, never a rewrite of the value. A pointer on disk: a stated `0` is refused at
		// the load by domain.ParseSidePanelWidth rather than read as an absent key. An absent key
		// resolves to the unset width (uiSidePanelWidth); Default is the width that reads as.
		Path: "ui.side-panel.width", Kind: KindInt, Default: domain.UIDefaultText(domain.UIKeySidePanelWidth),
		Editable: true,
		Validate: uiKeyValidator(domain.UIKeySidePanelWidth),
		Desc:     "The side panel's width in columns, 24 or more; a narrow window draws it narrower.",
		field:    uiSidePanelWidth(),
	},
	{
		// An ordered list of section/mode pairs, so structured — global-only by the zero class, like
		// every `ui:` key — and gesture-written: the panel's pin, unpin and hide persist it, so no
		// row edits it but the setting writer admits it (Gesture), rendering and reading it back
		// through the key's own speller (render, readBack); a gesture sends one section's change,
		// merged into the file's own list (merge). Its Read is the canonical spelling, every
		// section named, a text domain.ParseSidePanelSections reads back (UIPrefs.Set lands it), so a
		// live re-read lands through the parse the file does. No Default: the default lives in
		// domain.DefaultUIPrefs and the starter template. Judged by fileSidePanelSections at the load.
		Path: "ui.side-panel.sections", Kind: KindStructured, Gesture: true,
		Desc: "The side panel's sections in display order, each pinned, auto or hidden: " +
			"sub-agents, tasks, changed-files, usage, mcp.",
		Read:      func(o Options) string { return string(o.UI.SidePanelSections) },
		Structure: func(o Options) any { return o.UI.SidePanelSections },
		fromFile:  fileSidePanelSections,
		render:    renderSidePanelSections,
		readBack:  readBackSidePanelSections,
		merge:     mergeSidePanelSections,
	},
	{
		// A list of section names, so structured — ui.side-panel.sections' posture, global-only by the
		// same zero class — and written by the panel's own fold toggle (a delta, merge) rather than
		// a row, so gesture-written as sections is (Gesture, render, readBack, merge). Its Read is the
		// canonical spelling, a text domain.ParseSidePanelFolded reads back
		// (UIPrefs.Set lands it); the zero value folds nothing and reads `[]`, a list row's empty
		// spelling. No Default: nothing folded is domain.UIPrefs' zero value and the starter
		// template's commented line. Judged by fileSidePanelFolded at the load.
		Path: "ui.side-panel.folded", Kind: KindStructured, Gesture: true,
		Desc: "The side panel's folded sections, their bodies hidden under the header; " +
			"a section's fold toggle writes it.",
		Read:      func(o Options) string { return sidePanelFoldedText(o.UI.SidePanelFolded) },
		Structure: func(o Options) any { return o.UI.SidePanelFolded },
		fromFile:  fileSidePanelFolded,
		render:    renderSidePanelFolded,
		readBack:  readBackSidePanelFolded,
		merge:     mergeSidePanelFolded,
	},
	{
		// A list of lists, so structured — sessions.watch-homes' shape: no one-line row holds it,
		// and it is edited in the file. Global-only by the zero class, like every `ui:` key. Its
		// Read is the canonical spelling rather than a summary, a text domain.ParseFooterRows reads
		// back (UIPrefs.Set lands it), so a live re-read lands through the parse the file does. No
		// Default: the default lives in domain.DefaultUIPrefs and the starter template. The shape is
		// judged by UIPrefs.Validate at ResolveOptions, an explicit empty list by fileFooterRows.
		Path: "ui.footer.rows", Kind: KindStructured,
		Desc: "The footer's rows, top to bottom, and the segments each shows, left to right: " +
			"host, model, effort, mode, workdir, git, spend.",
		Read:      func(o Options) string { return string(o.UI.FooterRows) },
		Structure: func(o Options) any { return o.UI.FooterRows },
		fromFile:  fileFooterRows,
	},
	{
		// A map of segment to role, so structured and edited in the file — ui.footer.rows' posture,
		// global-only by the same zero class. Its Read is the canonical spelling
		// (domain.FooterColors.String), a text domain.ParseFooterColors reads back (UIPrefs.Set lands
		// it), so a live re-read lands through the parse the file does; `{}` is no overrides, the
		// default. The segments are judged by fileFooterColors, the roles at ResolveOptions
		// (footerColorRoles) — refused at load, not forgiven, since the role set is compiled in.
		Path: "ui.footer.colors", Kind: KindStructured,
		Desc: "A scheme role to paint a footer segment in, by segment: host, model, effort, workdir, " +
			"branch, spend.",
		Read:      func(o Options) string { return o.UI.FooterColors.String() },
		Structure: func(o Options) any { return o.UI.FooterColors },
		fromFile:  fileFooterColors,
	},
	{
		// A length of time, so the writer's plain string with a hook that parses it — `ui.stall-after`'s
		// posture above, for the same reason: one key is not a vocabulary, and the kind carries the
		// shape while the hook carries the contract the kind cannot.
		Path: "sessions.max-age", Kind: KindString, Default: "0s",
		Editable: true,
		Validate: validateSessionsMaxAge,
		Desc: "Discard saved sessions older than this at startup; 0 keeps them for ever. " +
			"Takes effect at the next start.",
		// The age as a DURATION prints itself (`720h0m0s`), a spelling the key takes back — so the
		// value seeding an edit field is one the next commit persists unchanged.
		field: sessionsMaxAge(),
	},
	{
		// A count, and the range is the whole contract — present.port's shape with a floor and no
		// ceiling: how many records are too many is the user's call, and only a negative one is
		// meaningless.
		Path: "sessions.max-count", Kind: KindInt, Default: "0",
		Editable: true,
		Validate: validateSessionsMaxCount,
		Desc: "Keep at most this many saved sessions, newest first; 0 keeps every one. " +
			"Takes effect at the next start.",
		field: sessionsMaxCount(),
	},
	{
		// A map of label → home path, so structured: no one-line row holds it, and the row counts the
		// homes. Global-only by the zero class — a repository must not be able to point this apogee at
		// homes to read — and not editable: which other users' sessions this one reads belongs in the
		// file, beside the label that says whose they are.
		Path: "sessions.watch-homes", Kind: KindStructured,
		Desc:      "Other users' apogee homes whose live sessions /sessions lists, read-only, by label.",
		Read:      func(o Options) string { return countSummary(len(o.Sessions.WatchHomes), "home") },
		Structure: func(o Options) any { return o.Sessions.WatchHomes },
		fromFile:  fileWatchHomes,
	},
	{
		// A group name, global-only for watch-homes' reason turned around: a repository must not be
		// able to widen who reads your sessions. Not editable either — the group is judged against
		// this machine (SessionSettings.ValidateHost) at startup, and the file is where a change of
		// who may read your sessions belongs.
		Path: "sessions.share-group", Kind: KindString,
		Desc:  "The group your session files are made readable by, so its members can watch them; empty keeps them yours.",
		field: sessionsShareGroup(),
	},
	{
		Path: "cursor-shape", Kind: KindEnum, Default: "block", EnumValues: cursorShapeValues,
		Editable: true,
		Validate: validateCursorShapeName,
		Desc:     "The shape the prompt's caret is drawn with; it is always steady.",
		// Carried as the NAME, never parsed into a shape — what each name is drawn as is the
		// renderer's business — but judged at the file pass, through the row, against the vocabulary
		// internal/domain owns. The empty value is the request for the default and stays empty
		// (zeroWhenUnstated), as it does everywhere else.
		field: checkedField(asIs, spelled[string], func(o *Options) *string { return &o.CursorShape },
			func(fc fileConfig) *string { return nonEmpty(fc.CursorShape) }).zeroWhenUnstated(),
	},
	{
		// Free text with no validate hook, like present.command: the value is a command LINE, and
		// whether this machine has that program is answered at launch, not at the field.
		Path: "editor", Kind: KindString,
		Editable: true,
		Desc:     "Command an external edit opens in; unset falls back to $VISUAL, $EDITOR, the OS opener.",
		// The command AS WRITTEN, blank when the key names none: the value seeds an edit field, so a
		// word standing in for emptiness ("$EDITOR", "the OS opener") would be a word the next commit
		// persisted as a command.
		field: stringField(func(o *Options) *string { return &o.Editor },
			func(fc fileConfig) *string { return nonEmpty(fc.Editor) }),
	},
	{
		Path: "bypass", Kind: KindBool, Default: "false",
		EnvVar: EnvBypass, FlagName: "bypass",
		Editable: true,
		Desc:     "Run with advise and shape Reactions of user or bench origin off; Floor guards and structural reducers stay on.",
		field: boolField(func(o *Options) *bool { return &o.Bypass },
			func(fc fileConfig) *bool { return fc.Bypass }),
	},
	{
		// Structured because an entry is a block of its own — a Moment list, an argv command or a URL
		// with headers — and no field on a one-line row could write it, so the row counts what is
		// armed and ⏎ opens the file. It sits
		// directly under `bypass`, which opens the pane's Reactions section: the off-switch first,
		// then the list it switches off. Read-only, and NOT Interlocked: apogee has one config file,
		// and the flag would take the row out of the live reload diff that keeps a session's
		// Reactions following the file. Granting since ADR 0104 §1: a Project config's entries are
		// carried apart from the layered merge (execlayer.go) and fire only once the user has adopted
		// their pin; the global file's are live as written.
		Path: "reactions", Kind: KindStructured,
		Class:     ClassGranting,
		Editable:  false,
		Desc:      "Commands run when a Moment closes or a seam fires; advise text reaches the model fenced, a gate answers before the Approver does.",
		Read:      func(o Options) string { return countSummary(distinctReactionIDs(o.Reactions), "reaction") },
		Structure: func(o Options) any { return o.Reactions },
		fromFile:  projectReactions,
	},
	{
		// Summarized by its COUNT, like every other block of entries no row can hold. What the summary
		// does not say — which model each pattern matches, and what shape it gives it — is deliberate:
		// a profile is per-model (ADR 0044), so no single line can name the one in force without
		// knowing which model is bound.
		Path: "model-profiles", Kind: KindStructured,
		Desc:      "How apogee equips and speaks to a model — tool-call format, thinking style, tool roster — per name pattern.",
		Read:      func(o Options) string { return countSummary(len(o.ModelProfiles), "model profile") },
		Structure: func(o Options) any { return o.ModelProfiles },
		fromFile:  fileModelProfiles,
	},
})

// ----------------------------------------------------------------------------
// The rows' validate hooks
// ----------------------------------------------------------------------------
//
// One function per key whose kind is not the whole of its contract (Key.Validate). Each is
// the check the STARTUP path already makes for that key, called with the value as the file would
// spell it: domain.UIPrefs.Validate for the spinner name, ParseCursorShape for the caret, domain.ParseMode for
// the ladder, PresentSettings.Validate for the port.
// Reusing them is the point — a value refused when it is typed at a surface and the same value
// refused at launch are refused by one implementation, so the surface can never persist a config
// the next run will not start on.
//
// Their messages read as this package's errors do ("apogee: invalid <key> …") and are worded to be
// read on a narrow row: they name the key, the value, and what the key takes, in that order, with
// no file path in front — the settings pane shows them inline, where a prefix would push the reason
// out of the cell.

// validateSearchEndpoint refuses a `web-search-endpoint:` the web_search tool could make nothing of.
// The rule is the tool's own, read through tools.ParseSearchEndpoint rather than restated here:
// blank text is the built-in provider, the off/none/disabled sentinels (any case) disable web
// search, and anything else must be — after the tool's heal of a scheme-less value to https:// —
// an http or https URL with a host. Text that is none of those is refused.
func validateSearchEndpoint(value string) error {
	if _, _, err := tools.ParseSearchEndpoint(value); err != nil {
		return fmt.Errorf("apogee: invalid web-search-endpoint %q: it is not a URL web search can "+
			"reach — give an http or https search endpoint, or off to disable web search", value)
	}
	return nil
}

// validateSystemPromptFile refuses a `system-prompt-file:` the next launch could not read. Two
// refusals and no third:
//
//   - EMPTY, which is not how this key is cleared. An empty string is a SET of nothing, and the
//     deliberate way to take the prompt file away is the reset backspace arms, which removes the
//     line (ADR 0035) and hands the key back to the commented example that documents it.
//   - a named file that is not there, or that cannot be opened — the check ResolveSystemPrompt makes
//     when it selects the prompt, moved ahead of the write so a path typed with a finger-slip is
//     refused on the row rather than at the next launch.
//
// The existence half runs only on a path this function can resolve ON ITS OWN: an absolute one, or a
// `~` one, which ExpandUserPath makes absolute. A RELATIVE path is resolved against the apogee home —
// the directory config.yaml lives in, so a prompt file travels with the configuration
// (ResolveSystemPrompt) — which a validator holding nothing but the value cannot know. Such a value is
// accepted here and answered by the APPLY a moment later, whose failure lands on the same row: better
// than refusing a path that is perfectly good, and better than resolving it against a second base.
func validateSystemPromptFile(value string) error {
	v := strings.TrimSpace(value)
	if v == "" {
		return errors.New(`apogee: invalid system-prompt-file "": name a file to read the prompt from, ` +
			"or reset the key to take the file away")
	}
	path, err := ExpandUserPath(v)
	if err != nil || !filepath.IsAbs(path) {
		return nil // resolved against the apogee home, which this check does not hold
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("apogee: invalid system-prompt-file %q: there is no such file", value)
		}
		return fmt.Errorf("apogee: invalid system-prompt-file %q: it cannot be read", value)
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err == nil && info.IsDir() {
		return fmt.Errorf("apogee: invalid system-prompt-file %q: it is a directory, not a prompt file", value)
	}
	return nil
}

// validateSystemPromptText refuses an inline prompt the next launch could not send. Two refusals, the
// two validateSystemPromptFile makes for the other spelling of the same prompt:
//
//   - EMPTY, which is not how this key is cleared. A prompt of nothing is a SET of nothing, and the
//     deliberate way to send no prompt at all is the reset backspace arms, which removes the block
//     (ADR 0035) and hands the key back to the commented paragraph that documents it.
//   - a template carrying a placeholder that is not one of the known four — the check
//     ResolveSystemPrompt makes when it selects the prompt (prompt.Validate), moved ahead of the
//     write so a mistyped `{{ workspace }}` is refused on the row rather than at the next launch.
//
// The value is deliberately NOT quoted into either message, where every other validator quotes what
// it refused: a prompt is many lines of prose and the pane renders this sentence on one row.
func validateSystemPromptText(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("apogee: invalid system-prompt-text: write the prompt inline, " +
			"or reset the key to send none")
	}
	if err := prompt.Validate(value); err != nil {
		return fmt.Errorf("apogee: invalid system-prompt-text: %w", err)
	}
	return nil
}

// validateContextFileNames refuses a `context-files.names:` list the next launch would refuse, through
// the startup check itself (contextFilesSettings.validate): an empty entry, a name that is not
// workspace-relative, one that climbs out with "..", and the same name listed twice.
//
// The value arrives as the FILE spells it — the one-line flow sequence — so it is read back into a
// list by the same parse the writer renders from (ParseSettingList), and what is checked is therefore
// the list a reader takes out of the file rather than a second reading of the keystrokes. An EMPTY
// list is a value, not an error: `names: []` is the second documented spelling of "off".
func validateContextFileNames(value string) error {
	return contextFilesSettings{names: ParseSettingList(value)}.validate()
}

// validateContextWindow refuses a negative token pin. Zero is the default and means "follow the
// server's own window, live" (ADR 0024), and a positive value pins it; a negative one would reach
// the Budget as a window no context fits in, where every Turn is over budget before it starts.
func validateContextWindow(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return fmt.Errorf("apogee: invalid context-window %q: want a token count of 0 or more "+
			"(0 — the default — follows the window the server reports)", value)
	}
	return nil
}

// validateWorkingWindow refuses a negative working room, in validateContextWindow's shape and for
// its reason one key over. Zero is the default and means "work in the whole advertised window" —
// what every session did before this key existed — and a positive value bounds the Budget and the
// reducers that read it; a negative one would reach them as a room no request fits in. A value
// ABOVE the window is not refused here: the top-level key describes no particular server, and the
// engine already takes the smaller of the two.
func validateWorkingWindow(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return fmt.Errorf("apogee: invalid working-window %q: want a token count of 0 or more "+
			"(0 — the default — works in the whole window the model advertises)", value)
	}
	return nil
}

// defaultDelegateMaxSteps is the built-in bound on a CHILD agent's one Exchange, in Turns. It is
// the value the registry row advertises and the value the loader resolves an unstated key to, so
// the two cannot drift apart.
const defaultDelegateMaxSteps = 80

// validateDelegateMaxSteps refuses a negative Turn bound. Zero is the documented spelling of
// "unbounded" — what a delegation cost before the cap existed — and a positive value is the number
// of Turns a child may take before the engine ends it and hands the parent what it has; a negative
// one would reach the loop as a cap every delegation has already exceeded before its first Turn.
func validateDelegateMaxSteps(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return fmt.Errorf("apogee: invalid delegate-max-steps %q: want a Turn count of 0 or more "+
			"(0 lets a delegation run unbounded; %d is the default)", value, defaultDelegateMaxSteps)
	}
	return nil
}

// defaultDelegateFanOutRounds is the built-in bound on how many delegations ONE reply may fan out,
// counted in rounds of the server's parallel-agents width: at width 4 a reply may spawn 8, and the
// ninth is refused and must be delegated again once the first eight have reported. The registry
// row advertises it and the loader resolves an unstated key to it, so the two cannot drift apart.
const defaultDelegateFanOutRounds = 2

// validateDelegateFanOutRounds refuses a negative round count. Zero is the documented spelling of
// "no ceiling" — what a reply could fan out before the key existed — and a positive value is the
// number of width-sized rounds a reply may fill before its remaining sub_agent calls are refused;
// a negative one would reach the loop as a ceiling every reply has already exceeded.
func validateDelegateFanOutRounds(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return fmt.Errorf("apogee: invalid delegate-fanout-rounds %q: want a round count of 0 or more "+
			"(0 switches the fan-out ceiling off; %d is the default)", value, defaultDelegateFanOutRounds)
	}
	return nil
}

// defaultDelegateMaxDepth is the built-in bound on how deep delegation nests: the session delegates
// and its delegates do not. The registry row advertises it and the loader resolves an unstated key
// to it, so the two cannot drift apart; the engine reads a zero Config field as the same 1.
const defaultDelegateMaxDepth = 1

// validateDelegateMaxDepth refuses a bound below 1. Unlike the step cap there is no "unbounded"
// spelling and no "off": 0 would mean the session itself may not delegate, which is not what a
// depth bound is for — a session that wants no delegation disables the tool.
func validateDelegateMaxDepth(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return fmt.Errorf("apogee: invalid delegate-max-depth %q: must be at least 1 "+
			"(%d is the default: the session delegates, its delegates do not)", value, defaultDelegateMaxDepth)
	}
	return nil
}

// defaultDelegateMaxTokens is the built-in bound on what a CHILD agent's one Exchange may spend, in
// cumulative prompt tokens: twenty million, which a delegation re-reading a swollen history reaches
// long before its Turn count says anything is wrong, and which no bounded task needs. The registry
// row advertises it and the loader resolves an unstated key to it, so the two cannot drift apart.
const defaultDelegateMaxTokens = 20_000_000

// validateDelegateMaxTokens refuses a negative token bound. Zero is the documented spelling of
// "unbounded", so it is accepted here as it is on disk (validateDelegateMaxSteps's posture).
func validateDelegateMaxTokens(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return fmt.Errorf("apogee: invalid delegate-max-tokens %q: want a token count of 0 or more "+
			"(0 lets a delegation run unbounded; %d is the default)", value, defaultDelegateMaxTokens)
	}
	return nil
}

// defaultDelegateTimeoutText is the built-in bound on how long a CHILD agent's one Exchange may run,
// as the config file spells it; defaultDelegateTimeout is the same bound resolved. Two hours is
// longer than any bounded task needs on a local model and shorter than a night nobody watched.
const defaultDelegateTimeoutText = "2h"

var defaultDelegateTimeout = mustParseDuration(defaultDelegateTimeoutText)

// mustParseDuration resolves a duration the package itself spells; a misspelt default is a defect
// in this file, so it panics at init rather than resolving to some other bound.
func mustParseDuration(text string) time.Duration {
	d, err := time.ParseDuration(text)
	if err != nil {
		panic("config: " + err.Error())
	}
	return d
}

// ParseDelegateTimeout reads a `delegate-timeout:` value into the duration it bounds: the empty
// value is the default (an absent key's reading), `0` is off, and text no duration can be made of
// — or a negative one — is refused with the key named. It is the ONE reading of the key: the
// loader's accessor resolves through it, the registry's validate hook judges through it and the
// live apply a Driver runs after a write lands through it, so what startup accepts, what the
// settings pane writes and what the running session then holds are one answer. Exported for that
// third caller, which lives outside this package.
func ParseDelegateTimeout(value string) (time.Duration, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return defaultDelegateTimeout, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("apogee: invalid delegate-timeout %q: want a length of time like 2h or 30m, "+
			"or 0 to let a delegation run unbounded", value)
	}
	if d < 0 {
		return 0, fmt.Errorf("apogee: invalid delegate-timeout %s: want 0 or more, where 0 lets a "+
			"delegation run unbounded", d)
	}
	return d, nil
}

// currencyField is the descriptor of the root `currency:` label. The file's text lands through
// ParseCurrency, so a blank, over-long or control-character label is refused at the file pass — on
// a live re-read too — rather than printed beside every amount. Set lands its value as written:
// the row is file-only, so no surface or source but the file ever lands one, and a Set stricter
// than its absent hook would refuse what the writer's own kind check accepts.
func currencyField() scalarField[string] {
	at := func(o *Options) *string { return &o.Currency }
	return scalarField[string]{
		at:       at,
		fileText: func(fc fileConfig) *string { return fc.Currency },
		fileLand: land(ParseCurrency, at),
		parse:    asIs, format: spelled[string],
	}
}

// validateDelegateTimeout refuses a `delegate-timeout:` that is not a length of time to allow,
// through the loader's own reading (ParseDelegateTimeout) rather than a second time.ParseDuration.
func validateDelegateTimeout(value string) error {
	_, err := ParseDelegateTimeout(value)
	return err
}

// defaultStreamIdleTimeoutText is the built-in bound on how long a streamed reply may stay SILENT —
// before its headers or between two chunks — before the engine cuts it and re-sends the request,
// as the config file spells it; defaultStreamIdleTimeout is the same bound resolved. Ten minutes
// clears every remote provider's keep-alive cadence and most local prefills, and a reasoning model
// that is still thinking is not silent: its reasoning deltas count as activity. The registry row
// advertises it and the loader resolves an unstated key to it, so the two cannot drift apart; the
// provider client's own default is the same ten minutes, which the host folds in rather than
// relies on (a zero engine Config field DISABLES the cut).
const defaultStreamIdleTimeoutText = "10m"

var defaultStreamIdleTimeout = mustParseDuration(defaultStreamIdleTimeoutText)

// ParseStreamIdleTimeout reads a `stream-idle-timeout:` value into the duration it bounds, on
// ParseDelegateTimeout's contract: the empty value is the default (an absent key's reading), `0`
// is off — the stream then waits for as long as the server takes, which is what a local server
// whose prefill outruns the default wants — and text no duration can be made of, or a negative
// one, is refused with the key named. It is the ONE reading of the key, shared by the loader's
// accessor, the registry's validate hook and the live apply; exported for that third caller.
func ParseStreamIdleTimeout(value string) (time.Duration, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return defaultStreamIdleTimeout, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("apogee: invalid stream-idle-timeout %q: want a length of time like 10m or 30s, "+
			"or 0 to wait for as long as the server takes", value)
	}
	if d < 0 {
		return 0, fmt.Errorf("apogee: invalid stream-idle-timeout %s: want 0 or more, where 0 waits for "+
			"as long as the server takes", d)
	}
	return d, nil
}

// parseHeadlessMaxTurns reads a `headless-max-turns:` value into the Turn budget of one headless
// run: the empty value and `0` set no budget, and text that is not a whole number — or a negative
// one — is refused with the key named. It is the ONE reading of the key at the file and env passes;
// a negative budget would stop the run before its first Turn could begin.
func parseHeadlessMaxTurns(value string) (int, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("apogee: invalid headless-max-turns %q: want a Turn count of 0 or more "+
			"(0, the default, sets no Turn budget)", value)
	}
	return n, nil
}

// parseWorkflowRetries reads a `workflow-retries:` value into how many times a workflow restarts an
// item: `0` never restarts one, and text that is not a whole number — or a negative one — is refused
// with the key named. The row is file-only, so this parse is where the file pass refuses; a negative
// bound would reach the engine as a restart budget every item had spent before its first attempt.
func parseWorkflowRetries(value string) (int, error) {
	return parseWorkflowCount("workflow-retries", value, "0 never restarts an item", domain.DefaultWorkflowRetries)
}

// parseWorkflowContinuations reads a `workflow-continuations:` value on parseWorkflowRetries's
// contract: `0` never continues a capped sub-agent, and a negative count is refused with the key named.
func parseWorkflowContinuations(value string) (int, error) {
	return parseWorkflowCount("workflow-continuations", value, "0 never continues a capped sub-agent",
		domain.DefaultWorkflowContinuations)
}

// parseWorkflowCount is the one reading of the two workflow counts: a whole number of 0 or more,
// refused otherwise in a sentence naming the key, what its 0 means and its default.
func parseWorkflowCount(key, value, zeroMeans string, def int) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("apogee: invalid %s %q: want a count of 0 or more (%s; %d is the default)",
			key, value, zeroMeans, def)
	}
	return n, nil
}

// validateHeadlessMaxTurns refuses a `headless-max-turns:` that is not a Turn count of 0 or more,
// through the key's one reading (parseHeadlessMaxTurns).
func validateHeadlessMaxTurns(value string) error {
	_, err := parseHeadlessMaxTurns(value)
	return err
}

// parseHeadlessMaxWallTime reads a `headless-max-wall-time:` value into the wall-clock budget of one
// headless run, on ParseDelegateTimeout's contract save the default: the empty value and `0` set no
// budget, and text no duration can be made of — or a negative one — is refused with the key named.
func parseHeadlessMaxWallTime(value string) (time.Duration, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("apogee: invalid headless-max-wall-time %q: want a length of time like 90m "+
			"or 2h, or 0 to set no wall-time budget", value)
	}
	if d < 0 {
		return 0, fmt.Errorf("apogee: invalid headless-max-wall-time %s: want 0 or more, where 0 sets "+
			"no wall-time budget", d)
	}
	return d, nil
}

// validateHeadlessMaxWallTime refuses a `headless-max-wall-time:` that is not a length of time of 0
// or more, through the key's one reading (parseHeadlessMaxWallTime).
func validateHeadlessMaxWallTime(value string) error {
	_, err := parseHeadlessMaxWallTime(value)
	return err
}

// validateStreamIdleTimeout refuses a `stream-idle-timeout:` that is not a length of time to allow,
// through the loader's own reading (ParseStreamIdleTimeout) rather than a second time.ParseDuration.
func validateStreamIdleTimeout(value string) error {
	_, err := ParseStreamIdleTimeout(value)
	return err
}

// defaultRestreamBudget is the built-in count of how many times one Turn re-sends its request after
// a transient upstream fault — an in-band 5xx/429, a mid-stream cut, a stream-idle-timeout cut —
// before the Turn fails: three, with the hold-off doubling between attempts (1 s, 2 s, 4 s), so a
// dead upstream costs a Turn a bounded number of idle windows rather than one blip's worth of
// patience. The registry row advertises it and the loader resolves an unstated key to it, so the
// two cannot drift apart; the engine's own default (internal/agent defaultRestreamBudget) is the
// same three, read when the host folds no value in.
const defaultRestreamBudget = 3

// validateRestreamBudget refuses a negative count. Zero is the documented spelling of "never
// re-stream" — the first transient fault fails the Turn — and a positive value is how many faults
// one Turn rides out; a negative one would reach the loop as a budget every Turn has already spent.
func validateRestreamBudget(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return fmt.Errorf("apogee: invalid re-stream-budget %q: want a count of 0 or more "+
			"(0 never re-streams; %d is the default)", value, defaultRestreamBudget)
	}
	return nil
}

// validateResponseReserve refuses a reply share the Budget could not spend, through the same check
// the loader makes on the parsed file (validateResponseReserveFraction) rather than a second range
// literal. Zero is the default and means "hold apogee's own share back"; anything else has to sit
// strictly between 0 and 1, and a value that is not a number at all fails the parse below before
// the range is ever asked about.
func validateResponseReserve(value string) error {
	fraction, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return fmt.Errorf("apogee: invalid response-reserve %q: want a share of the context window "+
			"above 0 and below 1 (0 — the default — holds apogee's own 0.20 back)", value)
	}
	return validateResponseReserveFraction(fraction)
}

// validatePresentPort refuses a port the document server could not bind, through the same check
// startup makes on the parsed block (PresentSettings.Validate) rather than a second range literal.
func validatePresentPort(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("apogee: invalid present.port %q: want a TCP port in 0-65535 "+
			"(0 — the default — takes an ephemeral port)", value)
	}
	return PresentSettings{Port: n}.Validate()
}

// uiKeyValidator is the Validate hook of the `ui.*` row for key: the domain table's own judgment of
// that key's text alone (domain.ValidateUIKey) — the parser the file pass and UIPrefs.Set land the
// key with, and the refusal startup's block check (UIPrefs.Validate) makes — so the hook, the load
// and the landing give one answer in one sentence, and the empty value that means "the default" is
// the table's call, not this hook's.
func uiKeyValidator(key string) func(string) error {
	return func(value string) error { return domain.ValidateUIKey(key, value) }
}

// renderSidePanelSections is `ui.side-panel.sections`' render hook: the value read by the parser the
// load reads the key with (domain.ParseSidePanelSections), spelled back as the whole list it
// resolves to, every section named — the canonical one-line text the file carries and the row reads.
func renderSidePanelSections(value string) (string, error) {
	entries, err := domain.ParseSidePanelSections(value)
	if err != nil {
		return "", err
	}
	return string(domain.SpellSidePanelSections(entries)), nil
}

// readBackSidePanelSections is the key's read-back hook: the entries a parsed config writes, spelled
// as written (writtenSidePanelSections), and whether it names a list at all.
func readBackSidePanelSections(fc fileConfig) (string, bool) {
	written := writtenSidePanelSections(fc)
	if written == nil {
		return "", false
	}
	return string(domain.SpellSidePanelSections(written)), true
}

// renderSidePanelFolded is `ui.side-panel.folded`' render hook: the value read by the key's own
// parser (domain.ParseSidePanelFolded) and spelled in its canonical text, `[]` for nothing folded
// (sidePanelFoldedText).
func renderSidePanelFolded(value string) (string, error) {
	folded, err := domain.ParseSidePanelFolded(value)
	if err != nil {
		return "", err
	}
	return sidePanelFoldedText(domain.SpellSidePanelFolded(folded)), nil
}

// readBackSidePanelFolded is the key's read-back hook: the names a parsed config writes, spelled as
// written (writtenSidePanelFolded) — `[]` for a list that names none — and whether it names a list
// at all.
func readBackSidePanelFolded(fc fileConfig) (string, bool) {
	written := writtenSidePanelFolded(fc)
	if written == nil {
		return "", false
	}
	return sidePanelFoldedText(domain.SpellSidePanelFolded(written)), true
}

// writtenSidePanelSections is the `ui.side-panel.sections` entries a parsed config writes, as
// written, or nil when it names no list.
func writtenSidePanelSections(fc fileConfig) []domain.SidePanelEntry {
	if fc.UI == nil || fc.UI.SidePanel == nil {
		return nil
	}
	return fc.UI.SidePanel.Sections
}

// writtenSidePanelFolded is the `ui.side-panel.folded` names a parsed config writes, as written, or
// nil when it names no list.
func writtenSidePanelFolded(fc fileConfig) []domain.SidePanelSection {
	if fc.UI == nil || fc.UI.SidePanel == nil {
		return nil
	}
	return fc.UI.SidePanel.Folded
}

// sidePanelFoldedText is the `ui.side-panel.folded` line's value for a list in its canonical
// spelling: the list itself, or `[]` for the zero value, which folds nothing — a text the key
// reads back as the zero value, and the one the registry row reads.
func sidePanelFoldedText(folded domain.SidePanelFolded) string {
	if folded == "" {
		return "[]"
	}
	return string(folded)
}

// withSectionMode is the file's written entries with section's mode set to mode: changed in place
// where the list names the section, and otherwise the whole resolved list with that one mode
// changed. written is never modified.
func withSectionMode(written []domain.SidePanelEntry, section domain.SidePanelSection,
	mode domain.SidePanelMode) ([]domain.SidePanelEntry, error) {
	named := func(e domain.SidePanelEntry) bool { return e.Section == section }
	next := slices.Clone(written)
	if !slices.ContainsFunc(next, named) {
		resolved, err := domain.ParseSidePanelSections(string(domain.SpellSidePanelSections(written)))
		if err != nil {
			return nil, err
		}
		next = resolved
	}
	next[slices.IndexFunc(next, named)].Mode = mode
	return next, nil
}

// The deltas a side-panel gesture writes through the merge hooks below: one section's change, as
// `<section>: <state>` — for `ui.side-panel.sections` the state is the section's mode, and for
// `ui.side-panel.folded` it is sidePanelFoldedState or sidePanelOpenState.
const (
	sidePanelFoldedState = "folded"
	sidePanelOpenState   = "open"
	// sidePanelSectionsDeltaForm and sidePanelFoldedDeltaForm are the deltas' spellings as a
	// refusal names them.
	sidePanelSectionsDeltaForm = `"<section>: <mode>"`
	sidePanelFoldedDeltaForm   = `"<section>: ` + sidePanelFoldedState + `" or "<section>: ` + sidePanelOpenState + `"`
)

// splitSidePanelDelta cuts a side-panel gesture's delta into its section and its state, refusing —
// naming the delta's form — anything that is not one `section: state` pair: a whole bracketed list,
// several entries, or a pair with no section or no colon. Neither half is judged here.
func splitSidePanelDelta(key, form, delta string) (string, string, error) {
	text := strings.TrimSpace(delta)
	section, state, ok := strings.Cut(text, ":")
	section, state = strings.TrimSpace(section), strings.TrimSpace(state)
	if !ok || section == "" || strings.ContainsAny(text, "[]{},") {
		return "", "", fmt.Errorf("apogee: %s is written one section at a time, as %s, not %q", key, form, delta)
	}
	return section, state, nil
}

// mergeSidePanelSections is `ui.side-panel.sections`' merge hook — what a pin, unpin or hide
// persists. The delta `<section>: <mode>` is judged as the one-entry list the load would read
// (domain.ParseSidePanelSections), then set in the file's own list (withSectionMode): the entries the
// file writes keep their order and their modes, and a section the file does not name brings in the
// whole list as the session resolves it. The text is that list as it will be written; landed is the
// list it resolves to, every section named. A list in the file that no longer parses is refused.
func mergeSidePanelSections(before fileConfig, delta string) (string, string, error) {
	section, mode, err := splitSidePanelDelta(domain.UIKeySidePanelSections, sidePanelSectionsDeltaForm, delta)
	if err != nil {
		return "", "", err
	}
	asked := domain.SidePanelEntry{Section: domain.SidePanelSection(section), Mode: domain.SidePanelMode(mode)}
	if _, err := domain.ParseSidePanelSections(string(domain.SpellSidePanelSections(
		[]domain.SidePanelEntry{asked}))); err != nil {
		return "", "", err
	}
	entries, err := withSectionMode(writtenSidePanelSections(before), asked.Section, asked.Mode)
	if err != nil {
		return "", "", err
	}
	text := domain.SpellSidePanelSections(entries)
	resolved, err := domain.ParseSidePanelSections(string(text))
	if err != nil {
		return "", "", err
	}
	return string(text), string(domain.SpellSidePanelSections(resolved)), nil
}

// mergeSidePanelFolded is `ui.side-panel.folded`' merge hook — what a section's fold toggle
// persists. The delta `<section>: folded` or `<section>: open` names a section the load would read
// (domain.ParseSidePanelFolded); the file's other folded sections stay folded, and the named one is
// added or dropped. The text is the list in its canonical spelling, `[]` for nothing folded
// (sidePanelFoldedText); landed is that list as the session holds it, `""` for nothing folded. A
// list in the file that no longer parses is refused.
func mergeSidePanelFolded(before fileConfig, delta string) (string, string, error) {
	name, state, err := splitSidePanelDelta(domain.UIKeySidePanelFolded, sidePanelFoldedDeltaForm, delta)
	if err != nil {
		return "", "", err
	}
	if state != sidePanelFoldedState && state != sidePanelOpenState {
		return "", "", fmt.Errorf("apogee: %s is written one section at a time, as %s, not %q",
			domain.UIKeySidePanelFolded, sidePanelFoldedDeltaForm, delta)
	}
	section := domain.SidePanelSection(name)
	if _, err := domain.ParseSidePanelFolded(string(domain.SpellSidePanelFolded(
		[]domain.SidePanelSection{section}))); err != nil {
		return "", "", err
	}
	kept := slices.DeleteFunc(slices.Clone(writtenSidePanelFolded(before)),
		func(s domain.SidePanelSection) bool { return s == section })
	if state == sidePanelFoldedState {
		kept = append(kept, section)
	}
	folded, err := domain.ParseSidePanelFolded(string(domain.SpellSidePanelFolded(kept)))
	if err != nil {
		return "", "", err
	}
	landed := domain.SpellSidePanelFolded(folded)
	return sidePanelFoldedText(landed), string(landed), nil
}

// validateSessionsMaxAge refuses a `sessions.max-age:` that is not a length of time to keep a
// record for, through the startup path itself: the yaml seam that reads the text
// (toSessionSettings) and the check that judges what it made of it (SessionSettings.Validate).
// Going through the seam rather than calling time.ParseDuration a second time is what keeps the
// two answers one answer, so the empty value that means "the default" and the `0` that means
// "for ever" are the seam's calls rather than this hook's.
func validateSessionsMaxAge(value string) error {
	return sessionsConfig{MaxAge: &value}.toSessionSettings().Validate()
}

// validateSessionsMaxCount refuses a `sessions.max-count:` that is not a number of records to keep,
// through the same check startup makes on the parsed block (SessionSettings.Validate) rather than a
// second range literal — validatePresentPort's shape.
func validateSessionsMaxCount(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("apogee: invalid sessions.max-count %q: want a number of sessions to keep "+
			"(0 — the default — keeps every one)", value)
	}
	return SessionSettings{MaxCount: n}.Validate()
}

// validateColorSchemeName refuses a name that could not be a scheme's file name — empty, or one
// carrying a path separator. It deliberately does NOT check that the scheme EXISTS: the load is
// forgiving by design (ADR 0040 design call 8 — an unresolvable name costs a warning and the
// default palette), and a pane that refused to write a name the loader would happily warn about
// would be stricter than the thing it configures. What it does refuse is a name that is really a
// path, because the resolver joins it onto the schemes folder and a `../` would reach out of it.
// What counts as a name is [scheme.ValidName]'s call — the resolver's own rule, asked here so a bad
// name is refused at the keystroke instead of surviving in the file until the next start; the
// wording is this pane's, because only this pane knows the key it is about to write.
func validateColorSchemeName(value string) error {
	if value == "" {
		return fmt.Errorf("apogee: invalid ui.color-scheme: name a scheme, e.g. %q", scheme.DefaultName)
	}
	if !scheme.ValidName(value) {
		return fmt.Errorf("apogee: invalid ui.color-scheme %q: a scheme is named, not a path — "+
			"put the file in the schemes folder and name it without its .yaml", value)
	}
	return nil
}

// validateCursorShapeName refuses a caret shape no terminal cursor has, judged against the
// vocabulary internal/domain owns rather than by discarding a renderer parse — the config layer
// checks a SPELLING, and what each name is drawn as is the renderer's business alone. The empty
// value is the request for the default and is accepted, as it is everywhere else. The refusal
// itself is the domain's sentence ([domain.UnknownCursorShapeError]), wrapped with the key this
// pane is about to write; the file pass lands the key through the row's Set (checkedField), so the
// startup refusal, the live re-read's and the one this pane writes are the same sentence, and so
// is the renderer's parse.
func validateCursorShapeName(value string) error {
	if value == "" || domain.ValidCursorShapeName(value) {
		return nil
	}
	return fmt.Errorf("apogee: invalid cursor-shape: %w", domain.UnknownCursorShapeError(value))
}

// validateSubAgentsChoice refuses a `sub-agents-choice:` outside the two words the key takes, through
// the same parse the file pass and the live apply both go through ([ParseSubAgentsChoice]) — the
// file pass lands the key through the row's Set (checkedField) — so a value refused at the
// /settings pane and a value refused at launch are refused by one implementation in one wording. The empty string is not a defect: it is the key left out, and the
// parse answers it with the same `fixed` the row's default declares.
func validateSubAgentsChoice(value string) error {
	_, err := ParseSubAgentsChoice(value)
	return err
}

// validateStableSystemMessage refuses a value outside `auto`, true and false.
func validateStableSystemMessage(value string) error {
	_, err := domain.ParseStableSystemMode(value)
	return err
}

// validateSettingMode refuses a mode outside the autonomy ladder, through the same parse the --mode
// flag goes through. The kind check above it already refuses anything outside EnumValues, so what
// this catches is the drift between the two: a vocabulary in this table that the ladder does not
// have (it is the write-path twin of TestRegistryEnumValuesMatchParseSites).
func validateSettingMode(value string) error {
	_, err := domain.ParseMode(value)
	return err
}

// ----------------------------------------------------------------------------
// The rows' value projections
// ----------------------------------------------------------------------------
//
// The spellings Key.Read answers in, shared by the rows that answer alike. They live beside the
// table for the reason the validate hooks do: what a key's value LOOKS like written down is a fact
// about the key, and a surface that had to spell it would be a second, quietly diverging schema —
// which is also why the two spellings the WRITER already owned are borrowed rather than restated
// here ([listValue], [lineCount]), so a value shown and the same value written are one string.
// A display SURFACE still owns everything about how a row is drawn — its sections, the mask over a
// secret, the word an empty structured row shows — and none of that is here (ADR 0011).

// boolValue spells a bool the way the config file spells it.
func boolValue(v bool) string { return strconv.FormatBool(v) }

// distinctReactionIDs counts the ENTRIES a `reactions:` block spells, not the Reactions they
// resolved to. One entry contributes one Reaction per action key it carries, all under its own id
// (ADR 0076 — the resolved list is both lanes in one), so counting the list would answer "2
// reactions" for the single block the human wrote and read as a miscount of their own file.
func distinctReactionIDs(list []domain.Reaction) int {
	ids := make(map[string]struct{}, len(list))
	for _, r := range list {
		ids[r.ID] = struct{}{}
	}
	return len(ids)
}

// dangerousRulesSummary summarizes `dangerous-rules:` by what it changes about the shipped set —
// "2 rules added, 1 removed" — counting both files' additions; empty when it changes nothing.
func dangerousRulesSummary(set DangerousRuleSet) string {
	parts := make([]string, 0, 2)
	if added := len(set.Add) + len(set.ProjectAdd); added > 0 {
		parts = append(parts, countSummary(added, "rule")+" added")
	}
	if removed := len(set.Remove); removed > 0 {
		parts = append(parts, strconv.Itoa(removed)+" removed")
	}
	return strings.Join(parts, ", ")
}

// countSummary summarizes a structured block by how much is in it ("3 servers"). Zero returns
// EMPTY rather than "0 servers", so a surface's own rule for an empty block ("none") is what the
// reader sees, in the one wording every empty structured row shows. The plural is the naive one
// because every noun the rows count ("server", "model", "host", "line", "alias")
// takes a bare s.
func countSummary(n int, noun string) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 " + noun
	default:
		return strconv.Itoa(n) + " " + noun + "s"
	}
}

// ----------------------------------------------------------------------------
// The rows' landings, and the binding that makes a Set of one
// ----------------------------------------------------------------------------
//
// A row's Set is written in the table as its LANDING alone — which typed field the canonical text
// goes onto, and through which parse — because the two halves in front of the landing are already
// on the row (the validate hook, the kind) and a literal cannot name itself. A row that carries a
// field writes not even that: the landing, the Read and the file projection are its field's.
// bindRows binds the three into the one call Key.Set documents, once, as the table is built.

// bindRows derives every field row's Read and landing from its field, binds every landing the
// table holds under the admission its row carries, derives a field row's file, env and flag
// projections over that bound Set (the checked-text keys and the env pass land through it), and
// hands the table back; a row with no landing keeps its nil Set. It panics — at init, since the
// registry is a package-level table — on the two ways a row can half-describe its key: a field row
// that hand-writes a Read, a Set or a projection as well (two answers for one key, and nothing
// would say which the surfaces or the passes read), and a row with neither a field nor a
// hand-written fromFile (a key the file pass would never read). It is called on the literal itself
// so LookupKey and every pass over the registry see the bound rows from the first read — an
// init-time pass would run after any package-level table built over the rows had copied them.
func bindRows(rows []Key) []Key {
	for i := range rows {
		field := rows[i].field
		switch {
		case field != nil && (rows[i].Read != nil || rows[i].Set != nil || rows[i].Copy != nil):
			panic("apogee: config registry row " + rows[i].Path +
				" carries a field and a hand-written Read, Set or Copy — the field derives all three")
		case field != nil && (rows[i].fromFile != nil || rows[i].fromEnv != nil || rows[i].fromFlag != nil):
			panic("apogee: config registry row " + rows[i].Path + " derives its file, env and flag " +
				"projections from its field, and hand-writes one as well")
		case field == nil && rows[i].fromFile == nil:
			panic("apogee: config registry row " + rows[i].Path + " has neither a field nor a " +
				"hand-written fromFile, so the file pass would never read it")
		case field != nil:
			rows[i].Read = field.read
			rows[i].Set = field.landing()
			rows[i].Copy = field.copy
		}
		if landing := rows[i].Set; landing != nil {
			row := rows[i]
			rows[i].Set = func(value string, o *Options) error {
				canonical, err := row.admit(value)
				if err != nil {
					return err
				}
				return landing(canonical, o)
			}
		}
		if field != nil {
			rows[i].fromFile = field.fileProjection(rows[i].Path, rows[i].Default, rows[i].Set)
			if rows[i].EnvVar != "" {
				set := rows[i].Set
				rows[i].fromEnv = func(o *Options, text string) error { return set(text, o) }
			}
			if rows[i].FlagName != "" {
				rows[i].fromFlag = field.flagCopy()
			}
		}
	}
	return rows
}

// ProjectSettable reports whether a Project config may state k at all (ADR 0096 §6): a
// project-param key, which the project file states outright, or a tighten-only list, whose project
// entries are unioned with the global ones. Every other class is the global file's alone, or — a
// granting key — live only by Adoption and written by its own seam.
func (k Key) ProjectSettable() bool {
	return k.Class == ClassProjectParam || k.Class == ClassTightenOnly
}

// ReadOf is the row's value read with the Project config's offer beside the options: ReadOffer
// where the row carries one, Read otherwise, and the empty value for a row with neither.
func (k Key) ReadOf(o Options, offer ProjectOffer) string {
	switch {
	case k.ReadOffer != nil:
		return k.ReadOffer(o, offer)
	case k.Read != nil:
		return k.Read(o)
	}
	return ""
}

// StructureOf is the row's lossless value with the Project config's offer beside the options:
// StructureOffer where the row carries one, Structure otherwise, and nil for a row with neither.
func (k Key) StructureOf(o Options, offer ProjectOffer) any {
	switch {
	case k.StructureOffer != nil:
		return k.StructureOffer(o, offer)
	case k.Structure != nil:
		return k.Structure(o)
	}
	return nil
}

// offeredAllowRules is the `allow` key's whole value with the offer beside the options: the
// effective rules the options hold, the proposed and rejected rules the offer holds, and the
// built-in rules the options put in force.
func offeredAllowRules(o Options, offer ProjectOffer) OfferedAllowRules {
	return OfferedAllowRules{
		Rules: o.AllowRules.Rules, Proposed: offer.Proposed, Rejected: offer.Rejected,
		BuiltIn: LiveBuiltInAllowRules(o),
	}
}

// admit is the row's admission: the validate hook first — the startup check itself, whose sentence
// names the key and what it takes — then the kind's own parse (renderSettingValue), which is the
// writer's refusal for a row whose kind is the whole of its contract and the drift guard for one
// whose hook accepts a spelling the kind's vocabulary lacks. What comes back is the CANONICAL text
// the landing parses ("true", "7", "[a, b]"): trimmed, as the file would spell it, which is why a
// value refused here and one refused at the settings pane are refused by one implementation in
// one sentence. A text row is the exception both ways — its value is prose, so nothing is trimmed
// and what was given is what is landed.
func (k Key) admit(value string) (string, error) {
	text := value
	if k.Kind != KindText {
		text = strings.TrimSpace(value)
	}
	if k.Validate != nil {
		if err := k.Validate(text); err != nil {
			return "", err
		}
	}
	_, canonical, err := renderSettingValue(k, text)
	if err != nil {
		return "", fmt.Errorf("apogee: %w", err)
	}
	if k.Kind == KindText {
		return value, nil
	}
	return canonical, nil
}

// land is the landing of a row whose value is one Options field of its own: the canonical text
// through parse, onto the field at names. The parse runs on text the row's kind has already
// accepted, so its error is a defect in this table rather than a value anybody typed — and it is
// returned rather than discarded, because a landing that swallowed one would be one refactor away
// from writing a zero nobody asked for.
func land[T any](parse func(string) (T, error), at func(*Options) *T) func(string, *Options) error {
	return func(canonical string, o *Options) error {
		v, err := parse(canonical)
		if err != nil {
			return err
		}
		*at(o) = v
		return nil
	}
}

// landUI is the landing of a `ui.*` row: the canonical text through the block's own parser,
// domain.UIPrefs.Set, which trims, parses per key, judges the edited copy and writes it back only
// on success — landIn's contract, kept by the value itself rather than restated here, so the pane,
// the file pass and the live apply read one parser (ADR 0043). The row names its key a second time
// because it cannot name itself inside its own literal; TestUIRowsLandThroughUIPrefsSet holds the
// two spellings together.
func landUI(key string) func(string, *Options) error {
	return func(canonical string, o *Options) error { return o.UI.Set(key, canonical) }
}

// landIn is the landing of a row that shares a carrier with its neighbours — one field of a block
// the Options holds whole (`present.*`, `sessions.*`). The edit runs on a COPY of the block,
// the block's own validator judges the copy — the same check startup makes on the parsed block, so
// a field that is fine alone but wrong beside its siblings is refused here too — and only a copy
// it accepts is written back: a Set that fails has touched nothing.
func landIn[B, T any](
	block func(*Options) *B,
	validate func(B) error,
	parse func(string) (T, error),
	at func(*B) *T,
) func(string, *Options) error {
	return func(canonical string, o *Options) error {
		edited := *block(o)
		v, err := parse(canonical)
		if err != nil {
			return err
		}
		*at(&edited) = v
		if err := validate(edited); err != nil {
			return err
		}
		*block(o) = edited
		return nil
	}
}

// The two blocks a landIn row edits, named once so the rows read alike.
func presentOf(o *Options) *PresentSettings  { return &o.Present }
func sessionsOf(o *Options) *SessionSettings { return &o.Sessions }

// asIs is the parse of a row whose canonical text IS its value: a name, a path, a command line.
func asIs(canonical string) (string, error) { return canonical, nil }

// parseFloat reads the one fractional key's canonical text (KindFloat) back into the share it is.
func parseFloat(canonical string) (float64, error) { return strconv.ParseFloat(canonical, 64) }

// parseList reads a name list's canonical text (`[a, b]`) back through the one list parse
// (ParseSettingList), answering NIL for an empty list: that is what the file pass resolves an
// absent or empty list to, and Set is its inverse, so `[]` and "nothing set" land alike.
func parseList(canonical string) ([]string, error) {
	names := ParseSettingList(canonical)
	if len(names) == 0 {
		return nil, nil
	}
	return names, nil
}

// parseSessionsMaxAge reads a `sessions.max-age:` value through its startup seam
// (toSessionSettings) — so the empty value that means "the default" and the `0` that means "for
// ever" are the seam's calls here as they are there — refusing, in the block validator's own
// sentence, the text the seam could make nothing of.
func parseSessionsMaxAge(value string) (time.Duration, error) {
	settings := sessionsConfig{MaxAge: &value}.toSessionSettings()
	if err := settings.Validate(); err != nil {
		return 0, err
	}
	return settings.MaxAge, nil
}

// LookupKey returns the registry row for a yaml path. A linear scan is the right shape at
// this size — the table is a few dozen rows and every caller looks a key up once per render
// or once per write — and it keeps the table a plain ordered literal with no index to keep
// in step with it.
func LookupKey(path string) (Key, bool) {
	for _, k := range KeyRegistry {
		if k.Path == path {
			return k, true
		}
	}
	return Key{}, false
}

// mustKey returns the registry row for a path and panics when the table has none. It exists for
// the tests that name a row by its path, where a missing row is a defect in this package's own
// literals rather than anything an input can cause — exactly the regexp.MustCompile-on-a-
// literal-pattern case.
func mustKey(path string) Key {
	k, ok := LookupKey(path)
	if !ok {
		panic("apogee: no config registry row for " + path + " (a table built over the registry names it)")
	}
	return k
}
