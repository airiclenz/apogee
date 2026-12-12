package tui

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
)

// ----------------------------------------------------------------------------
// /settings — the full-height configuration pane (ADR 0035)
// ----------------------------------------------------------------------------
//
// The picker's and the browser's third sibling, and the frame's first FULL-HEIGHT pane: a modal
// list of every config key with the value THIS run resolved for it, painted through the shared popup
// module (renderPopup) and claiming every keypress but the frame chords ctrl+c and ctrl+l while it
// is open (handleKey answers those first — frameChord — then routes to settingsKey). What it lists comes from the binary's declarative key registry across ONE
// seam ([SettingsHost.Rows]) — the renderer holds no schema, reads no file and knows no
// precedence, exactly as it holds no session format behind [Options.Sessions] (ADR 0011's thin
// renderer).
//
// The rows are DERIVED on every call, the picker's own posture: the provider is asked at each
// render and at each keypress, and the selection is clamped against what came back rather than
// against a list captured at open, so a list that changed under an open pane can never be indexed
// past its end. What the provider answers is the resolution THIS run made, which is why a row this
// pane has EDITED shows what the pane wrote rather than waiting for the provider to catch up — with a
// ` *` saying so: the pane holds no copy of the config that could disagree with the file, only a
// journal of what it changed itself.
//
// It is the one pane granted the WHOLE transcript row budget (frameRowPlan, layout.md): the registry's
// keys and their section headers are not a choice to scan but a screen to read, so the conversation gives
// way entirely rather than the list scrolling inside eight rows. Nothing else about the frame moves —
// the four-row pane floor, the thirteen-row window (twelve under a one-row footer) below which no
// pane is drawn, the status line, the input box and the footer are all where they were — and when
// the frame cannot seat the pane at all the fact goes on the status line (settingsGiveWayNote), the
// licence layout.md gives every surface that disappears.
//
// Everything the pane needs in order to say what a row IS — the effective value, the override
// marker, the mask, the read-only row's pointer — is already on the row (see [SettingRow]), so
// nothing here formats a config value or decides what may be written.
//
// What it does own is the SHAPE of the screen those rows are read on
// (docs/layout/settings-screen-layout.md): a fixed two-line description header naming what the key
// under the cursor is for (settingsBody), the sections set off by a blank line and labelled in white
// above the faint rows they open (settingsDisplayRows), and the row being typed into lit in the edit
// tone. All three are stated to the popup module rather than drawn here — the pane composes rows and
// a body, the module paints them (popupSpec.rowKinds, popupSpec.bodyLead) — so /settings looks like
// every other overlay in the frame and differs only where it says something the others do not.
//
// And it WRITES, one key per deliberate edit (ADR 0035): ⏎ on a bool row toggles it, ⏎ on an enum row
// opens the value sub-list, and what is committed goes out through [SettingsHost.Write] — the
// binary's comment-preserving splice writer, never this package's idea of YAML. The renderer's whole
// half of an edit is the ORDER (which key, which value) and what the row says afterwards. Nothing is
// re-read to find out: the pane records what it persisted ([Model.settingEdits]) and marks the row,
// because every other row is still showing the value THIS run resolved and a mid-session file read
// would leave one row disagreeing with its neighbours about which run it is describing.
//
// And what is persisted is APPLIED, on the same ⏎ (ADR 0037 decision 1): the pane routes the key to
// whatever puts it into effect — a field of its own for the keys whose effect is this screen, and
// [SettingsHost.Apply] for every key the engine or the composition root owns — so the session runs
// what the file says the moment the file says it. A key that can only land at a boundary the session
// will cross anyway says so on the row ("· applies at next clear"); a key that could only land at the
// next start does not exist. What a row keeps afterwards is a ` *` (settingsEditMarker), which says
// this session changed the key here rather than that anything is still pending.
//
// A string or an int is edited in a BUFFER on its own row (the /sessions rename idiom): ⏎ opens it,
// the row's value cell becomes what is being typed with a caret after it, ⏎ commits and esc
// abandons. What a commit is checked against is the BINARY's business, exactly as the file format is
// — [SettingsHost.Write] refuses a value the key cannot hold (a port outside its range, an
// endpoint with no host) and the refusal lands on the row with the buffer still open, so the human
// corrects what they typed rather than typing it again.
//
// And backspace UNSETS: it arms a reset on a row that has something to reset, the hint line asks for
// a confirming ⏎, and what that ⏎ sends is [SettingsHost.Reset] — the key's line REMOVED from the
// file rather than today's spelling of its default written into it (ADR 0035). The row then reports
// the default it went back to, on exactly the terms a write reports its value — and the default is
// APPLIED exactly as a written value is, so a reset cannot mean less to the session than a write.

// settingsKind is what the open pane is DOING: reading its key list, asking which value one enum key
// should take, holding the buffer a string or an int is being typed into, waiting for a reset to be
// confirmed, holding the multi-line field a text key's prose is written in, or asking which config
// file a project-capable key's commit lands in. It is the picker's own
// two-step idiom (pickerKind, /schedule's cycle-then-mode pair): one pane, one selection per step, and
// the step is a field rather than a second overlay — so there is no state in which two settings
// surfaces are open and no second give-way rule to write.
//
// One field for all six is also what makes them mutually exclusive by construction: a pane cannot be
// buffering a value and awaiting a reset confirmation at once, so no keypress has two meanings and no
// state pair has to be reasoned about.
type settingsKind int

const (
	settingsKeyList     settingsKind = iota // the key list — the pane's own screen
	settingsEnumList                        // the selected enum key's closed vocabulary, one value per row
	settingsValueBuffer                     // the selected string/int key's edit buffer, on its own row
	settingsResetArmed                      // backspace armed the selected row's reset; ⏎ confirms it
	settingsTextEditor                      // the selected text key's prose, in a multi-line field filling the pane
	settingsSaveTarget                      // a project-capable key's commit, asking which config file it lands in
)

// settingsPane is the overlay's inline state on the Model. Its zero value is "closed", so it lives
// inline in the value-copied Model like [picker] and [sessionBrowser] (ADR 0011): plain values only,
// never a self-referential type held by value. selected indexes the SETTING rows the provider returns
// — not the display rows the pane paints, which interleave unselectable section headers — and it is
// clamped rather than trusted, because the list underneath it is re-derived on every key and every
// frame.
//
// Everything on it dies with the overlay, which is exactly what opening and closing it assign. failure
// is the pane's memory of the last write it was REFUSED, and it is display-only: it says what a refusal
// said, never what the config now holds (the provider answers that, from the resolution this run made).
// The journal of what this surface has CHANGED is not here — it outlives the overlay and so lives a
// level up, on the Model ([Model.settingEdits]). sub is a sub-list's highlight, meaningful only while
// kind is [settingsEnumList] — the step that replaces the key list with a list of its own; editor is
// the field a string or an int is typed into, meaningful only while
// kind is [settingsValueBuffer]. Both selections are [listCursor]s: the clamp, the wrap rule and the
// verdict each key earns are the package's one answer to those questions (listsurface.go, ADR 0053),
// and what stays here is what only this pane knows — which row a ⏎ opens, and what backspace arms.
//
// The editor is a [lineEditor] behind a [copyOnWriteField]: the pane is a plain value on a Model that
// is copied every Update (ADR 0011), and a whole textarea held by value would be copied with it, so
// the pane holds a pointer and every write replaces the field rather than writing through it — a
// Model copy taken before a keystroke keeps the field it was taken with, as a value field would. Its
// zero value is the empty, unbuilt field, which answers "" and takes no keys, so a closed pane is still
// exactly the zero value, and no state outside the two typed states can type into anything.
//
// sel is a drag-selection inside that field, and it is the pane's own rather than the Model's
// ([Model.sel]): the prompt box is still drawn under this pane, so a span stored in the prompt's slot
// would be highlighted down there, on a box the pane's own modality keeps the human out of. It is a
// [fieldSel] because it IS one — the same two ends of the same kind of field — but only the two RUNE
// offsets are carried: the caret is a GLYPH inside the painted cell here (settingsCaret), so it moves
// the text under a drag, and a visual cell recorded at the press would name a different rune a moment
// later. The highlight derives its columns from the offsets at paint time instead
// ([Model.highlightSettingsField]).
type settingsPane struct {
	open bool
	kind settingsKind
	// listCursor is the KEY list's highlight and the key contract that walks it (listsurface.go,
	// ADR 0053), embedded rather than re-declared so `m.settings.selected` still reads as the pane's
	// own while there is one answer to what ↑/↓, ⏎ and esc do inside a modal list.
	listCursor
	// sub is a SUB-LIST's highlight, meaningful only while kind is [settingsEnumList]. It is a second
	// cursor rather than a second surface, and NAMED rather than embedded, because a pane cannot embed
	// two of anything and because the sub-list does not filter: a cursor is eight bytes where a
	// filtering surface would have brought a whole text widget with it (ADR 0053 decision 9). The
	// sub-list adds no field of its own: the pane's two (filter, editor) are the key list's.
	sub listCursor
	// filter is what the human has typed into the KEY list: the case-insensitive substring a row's
	// key path or its section heading must carry for the row to show (settingsRowMatches, ADR 0053
	// amend-1014). It narrows the list and never re-indexes it — selected still indexes the full row
	// slice, so every step's target is re-derived exactly as it was, and the one read that turns the
	// stored index into a row (settingsSelection) re-seats it into the filtered view. Behind a
	// [copyOnWriteField] for editor's reason; its zero value is the empty, unbuilt field a closing
	// whole-struct reset leaves, built on the first key that types into it (settingsTypeFilter). It
	// survives every second step: a step claims its keys first, so nothing typed inside one reaches
	// it, and no step's exit touches it.
	filter  copyOnWriteField
	editor  copyOnWriteField
	sel     fieldSel
	failure settingFailure
	answer  settingAnswer
	// pending is the commit the save-target question is about, meaningful only while kind is
	// [settingsSaveTarget] — the value, or the reset, a ProjectCapable row was committed with.
	pending settingsPendingSave
}

// settingsPendingSave is a project-capable key's commit held while the pane asks which file it lands
// in ([SettingTarget]): what was committed — a value, or a reset — the file the highlight is on, and
// the step the commit came from, which the question hands back to when it is cancelled or the save is
// refused, so a mistyped port is corrected in the buffer it was typed in rather than retyped. Plain
// values only, like the rest of [settingsPane] (ADR 0011).
type settingsPendingSave struct {
	value  string
	reset  bool
	target SettingTarget
	from   settingsKind
}

// settingEdit is one key this session PERSISTED and the value the file now yields for it — the fact
// behind a row's ` *` or ` ~` marker (ADR 0037 decision 8). It is not a cache of the config: the file is
// authoritative and the pane never reads it back, so this is only ever used to say "you changed this,
// here to what".
//
// reset marks the one edit that did not WRITE a value: a reset removed the key's line, so the value
// recorded is the DEFAULT the key went back to (empty when it defaults to unset) rather than anything
// the human typed. The row's marker needs the difference — a reset of a masked key has no secret to
// keep quiet about, and an empty value it returned to is spelled "unset" rather than as a blank.
//
// note is what the APPLY had to say about the value — the boundary sentence for a key that lands at
// the next session boundary rather than at once ("applies at next clear"), empty for a key already
// in force, which is almost all of them. It is carried on the edit rather than in a slot of its own
// because it describes THIS key's landing and stays true for as long as the edit does — bar the one
// in-progress note, `mcp-servers:`'s [MCPReconnectingNote], which the TUI words itself when the apply
// left a dial queued (settingsApplied) and the dials' outcome clears once they are committed
// (mcpreconnect.go).
//
// watched marks WHERE the edit came from: a save on disk this program had nothing to do with (the
// config watcher, ADR 0041 decision 5) rather than an in-pane commit or the pane's own editor round
// trip. It is on the edit rather than derived at paint time because the two sources land through one
// apply loop (applyReloaded) and only the caller knows which trigger it is serving — and because the
// journal keeps one entry per key ([Model.recordSettingEdit]), so the LAST source is what the row
// says about the key.
//
// reread marks an edit a re-read of the files applied — either trigger of applyReloaded, the watcher
// or the editor's return trip — whose value is therefore the LAYERED one the next start resolves,
// never a value written beneath a file that outranks it (settingsOutranksNote).
//
// unstated marks a re-read that found the key stated in no file ([AppliedSetting.Reset]): the value
// is the default it went back to, journaled as the re-read it is, and applied as the reset it amounts
// to (settingsApplyValue).
//
// target and source are a targeted save's (a [SettingRow.ProjectCapable] key, [SettingsHost.SaveTo]):
// the file the human chose, and the file that supplies the key once the save landed. The row's own
// [SettingRow.Source] agrees from the next paint, because the provider marks every row off the files
// as they stand now; source is the journal's copy of the same answer. Both are empty for every other
// edit. outranked is the same save's [SettingOutcome.Outranked]: the binary's answer that the source
// now supplying the key outranks the file chosen, false for every other edit.
type settingEdit struct {
	path      string
	value     string
	note      string
	reset     bool
	watched   bool
	reread    bool
	unstated  bool
	target    SettingTarget
	source    SettingSource
	outranked bool
}

// settingFailure is the last write this pane was REFUSED, and by what — a read-only config home, a
// key the registry will not let a surface write, a file shape the splice would not risk. One slot,
// not one per row: it describes the last attempt rather than a row's condition, and the next attempt
// replaces it whatever that attempt does. An empty path means the last write landed (or none was made).
type settingFailure struct {
	path string
	msg  string
}

// settingAnswer is the pane's other outcome slot: an act that LANDED and left the row exactly as it
// was. It is neither a change nor a refusal, so it can be neither of the two things a row already
// says — a ` *` claiming this session changed the key, or a ✗ claiming the act was refused.
//
// Three acts have that shape. One is the `server` row's: choosing the server the session is already on
// is answered rather than acted on ([Model.switchToServer]), and the answer goes to the TRANSCRIPT,
// which this full-height pane is covering, so a ⏎ that is honestly a no-op looks from inside the pane
// like a keypress that did nothing at all. Another is a detached editor launch, which moves no row
// either and whose window may not even be on this screen ([Model.foldDetachedEdit]). The third is the
// `mcp-servers` row's retry over an unchanged file ([Model.retryFailedMCP]), whose in-progress note
// the dials' outcome then clears. The row says it in each case, and that is all this slot is for.
//
// Its lifetime is settingFailure's: one slot describing the last act rather than a row's condition,
// replaced by the next landed edit (recordSettingEdit) or the next refusal (settingsFailed), and gone
// with the overlay.
type settingAnswer struct {
	path string
	msg  string
}

// settingsAlreadyOnNote opens the one answer this pane has, on the row that asked for it: the name of
// the server the session is already running against completes the sentence.
const settingsAlreadyOnNote = "already on "

// settingsTitle names the pane, and the hints are the one-line key legends at its foot — one per
// step, because the keys mean different things in each: in the key list ⏎ opens the selected row's
// edit idiom and esc leaves the pane, while in a value sub-list ⏎ COMMITS the highlighted value and
// esc backs out of the question without writing anything.
// The buffer's legend names the two keys that end it and nothing else — what a caret on a row already
// says is that the row is being typed into — and the reset's is the one line the pane ASKS anything:
// backspace armed something destructive, so the hint is where the confirmation is spelled out, which
// is the /sessions delete-confirm posture with ⏎ in place of y.
//
// The key list's own legend names the reset as well as the two keys that open and close the pane
// (docs/layout/settings-screen-layout.md's hint is a minimum, not an exhaustion): backspace is the
// only act of this pane that is not discoverable from the row it works on, and a key that removes a
// line from a file the human maintains by hand is exactly the one worth spelling out.
// On a row that takes no reset at all it names the two keys and stops (settingsNoResetHint): a legend
// is what the human reads backspace's meaning off, so advertising it over the one row where it does
// nothing is worse than saying nothing — they would press it and read the silence as a bug. The
// distinction is the KIND's and not the moment's: a row that merely has nothing to reset right now
// (settingsResettable) is one edit away from having something, and a legend flickering per value
// would be unreadable. A READ-ONLY row keeps the full legend for the reason the legend names the
// reset in the first place — its own cell already says where it is edited
// ([SettingRow.EditPointer]), so backspace doing nothing there is not the only thing saying so.
// The text editor's legend names the two keys that END it and nothing else, exactly as the buffer's
// does — and it has to be read, because they are not the keys every other step of this pane ends on:
// ⏎ belongs to the VALUE there (it inserts a newline in prose that has lines), so the commit moves to
// ctrl+s and the abandon stays on esc (ADR 0037 decision 10).
//
// The key list's legends are the EMPTY-filter ones, led by "type to filter" as every filtering pane's
// are (listFilterEntry, ADR 0053 amend-1014 rule 8); what a typed filter does to them is composed, not
// spelt per state (settingsFilterLegend).
const (
	settingsTitle       = "Settings"
	settingsHint        = listFilterEntry + listLegendJoin + "↑/↓ select · ⏎ edit · ⌫ reset · esc close"
	settingsNoResetHint = listFilterEntry + listLegendJoin + "↑/↓ select · ⏎ edit · esc close"
	settingsEnumHint    = "↑/↓ select · ⏎ set · esc back"
	settingsBufferHint  = "⏎ save · esc cancel"
	settingsResetHint   = "⏎ confirm reset · esc cancel"
	settingsTextHint    = "ctrl+s save · esc discard"
)

// The legends of an Allow rule's row ([SettingRule]): the key list's while one is selected — ⏎ adopts
// only an inert project rule, so a rule already in force drops it, and a built-in rule, in no file,
// drops the removal too — and the armed removal's, worded for the act it confirms rather than as a
// reset.
const (
	settingsRuleHint          = listFilterEntry + listLegendJoin + "↑/↓ select · ⏎ adopt · ⌫ remove · esc close"
	settingsRuleInForceHint   = listFilterEntry + listLegendJoin + "↑/↓ select · ⌫ remove · esc close"
	settingsRuleBuiltInHint   = listFilterEntry + listLegendJoin + "↑/↓ select · esc close"
	settingsRuleRemoveArmHint = "⏎ confirm remove · esc cancel"
)

// The legends of a repo entry's row ([SettingProposal]): ⏎ adopts a proposed or rejected entry, ⌫
// arms the rejection of a proposed one, and an adopted entry offers neither — it is taken back in
// the project file, not here — so its legend is the list's own moves alone. The armed rejection's
// legend names the act it confirms.
const (
	settingsProposalHint          = listFilterEntry + listLegendJoin + "↑/↓ select · ⏎ adopt · ⌫ reject · esc close"
	settingsProposalRejectedHint  = listFilterEntry + listLegendJoin + "↑/↓ select · ⏎ adopt · esc close"
	settingsProposalAdoptedHint   = listFilterEntry + listLegendJoin + "↑/↓ select · esc close"
	settingsProposalRejectArmHint = "⏎ confirm reject · esc cancel"
)

// The save-target question's legend: which file a project-capable key's commit lands in, the
// highlighted one bracketed, and the keys that answer. It is composed per paint (settingsTargetHint)
// because the bracket moves with the choice.
const (
	settingsTargetLead      = "Save to: "
	settingsTargetResetLead = "Reset in: "
	settingsTargetGlobal    = "global"
	settingsTargetProject   = "this project"
	settingsTargetKeys      = " · ←/→ choose · ⏎ save · esc back"
)

// The pane's description header: the label its first line opens with, and the number of lines the
// description itself is allowed to take under it. Two lines because a registry description is a
// sentence and a sentence rarely fits one at eighty columns — and no more than two because the
// region is FIXED (ADR 0037 decision 9): every row's description is composed to exactly this height,
// so moving the selection down the list moves nothing else on the screen. What a longer description
// loses is its tail, to an ellipsis in the painter's own measure (truncateToWidth), rather than the
// list losing a row to it.
const (
	settingsDescLabel = "Description:"
	settingsDescLines = 2
)

// settingsCaret is the glyph drawn AT the caret in an open edit buffer — the /sessions rename idiom's
// own, now standing wherever the caret does rather than always after the last rune: the value is
// edited in a real field ([lineEditor]), so there is a position to draw, and drawing it is how the row
// says where the next keystroke lands.
//
// It is a glyph in the cell rather than the terminal's own cursor because the pane paints through the
// popup module, whose cells are plain escape-free text it styles whole (doc.go) — there is no seat on
// a popup row for the real cursor the chat box gets (lineEditor.textWithCaret).
const settingsCaret = "▏"

// settingsValueColumn is which column of a row the VALUE is laid out in — the second, by the fixed
// schema settingRowCells composes ("key", "value", "(global)", "· note"). It is stated once because the
// MOUSE needs it: a click seating the caret in the edit field has to know which cell of the painted
// row that field is, and counting the schema out a second time is how the two come to disagree.
const settingsValueColumn = 1

// settingsUnsetValue is how the value cell spells a value that is not there — the state a reset
// returns a key with no built-in default to. "" would leave the marker floating after a blank cell,
// which is the one thing the row must not do after a deliberate act.
const settingsUnsetValue = "unset"

// settingsEditMarker is the suffix on the value cell of every key this session changed THROUGH THIS
// SURFACE — an in-pane edit or a reset — and the whole of what a row says about having been changed
// (ADR 0037 decision 8). It replaces the deferral markers this pane used to paint: an edit APPLIES on
// the ⏎ that persists it, so there is no pending value to point at and nothing to wait for, and what
// is left worth saying is which rows this session touched. It is cleared only by a relaunch, because
// the journal behind it is the SESSION's memory rather than the overlay's ([Model.settingEdits]): it
// survives every close and reopen of the pane, as the edit it stands for survives them.
//
// On the `mode` row the value beside it is always the LIVE rung — Shift+Tab moves the session
// without ever writing a journal entry — and the marker only says the session wrote the key once.
//
// It is the FIRST of a pair, and the pair divides by SOURCE: ` *` means "this session wrote it
// through this surface", settingsWatchMarker's ` ~` means "a save on disk moved it under this
// session". A key the journal holds carries exactly one of them, the one its last edit came in
// through ([settingEdit.watched]).
const settingsEditMarker = " *"

// settingsWatchMarker is the suffix on the value cell of a key that moved because somebody SAVED THE
// CONFIG FILE — the watcher's re-read applied it and journaled it, with no keypress in this program
// at all (ADR 0041 decision 5). It is a different character from settingsEditMarker because the two
// answer a different question about the same row: ` *` says the human changed it here, ` ~` says the
// file changed it under them, and a row that reads `false ~` is the only warning that the value on
// screen is not the one this session was launched with.
//
// The journal keeps one entry per key, so the LAST source wins the marker: an in-pane commit over a
// watched key flips the row back to ` *`, and a save over a key edited in the pane flips it to ` ~`.
const settingsWatchMarker = " ~"

// The value cells of a bool row, spelled as the config file spells them — the two strings ⏎ toggles
// between and hands [SettingsHost.Write], which is the whole of what "the value as the file would
// spell it" means for a bool (see [SettingRow.Value]).
const (
	settingTrue  = "true"
	settingFalse = "false"
)

// noSettingsWriterNote is what a row says when ⏎ has nothing to write with: a build or a Driver that
// composed [Options] without the write seam (ADR 0031). It sits where a write error would, because
// for the human it IS one — the edit did not happen and the reason is not theirs to fix — and it says
// it on the row rather than in the transcript, which a full-height pane is covering.
const noSettingsWriterNote = "cannot write config in this build"

// noSettingsNote is the one honest line /settings owes when there is nothing to show: no provider
// wired (a hand-built Options, or a Driver that composes the engine without the binary's registry —
// ADR 0031), or a provider that came back with no rows. Both are worded the same on purpose, the
// noServersNote posture: for the human they are ONE situation — this build cannot tell them what it
// resolved — and two sentences would only invite the two to drift. A note and no overlay, like every
// other degrade in this package: an empty pane would say less than the sentence explaining it.
const noSettingsNote = "settings are unavailable — no configuration is wired"

// noSettingsRow is what an open pane shows if the provider stops answering under it — the browser's
// empty-view row, one unselectable cell. Reaching it means the rows went away while the pane was up,
// which the degrade above keeps from ever being the opening state.
const noSettingsRow = "no configuration to show"

// settingsSourceMarker is the "(default)" | "(global)" | "(project)" | "(env)" | "(flag)" cell that
// says which source supplies a row's value ([SettingRow.Source]): a boot override, else the config
// file that states the key as it stands now, after every save and reload. It is a cell of its own
// rather than a suffix on the value, the currentRowCell posture: the popup module styles rows whole
// and aligns them by column, so every row's mark lands in one column — and that column collapses
// away only on rows whose provider reported no source at all.
func settingsSourceMarker(source SettingSource) string {
	if source == "" {
		return ""
	}
	return "(" + string(source) + ")"
}

// settingsOutranksBoth reports whether a row's source outranks both config files whichever one this
// pane writes — an override, an environment variable or a flag — by the binary's own answer
// ([SettingRow.OutranksGlobal], [SettingRow.OutranksProject]).
func settingsOutranksBoth(row SettingRow) bool {
	return row.OutranksGlobal && row.OutranksProject
}

// settingsOutranksNote is what an edited row says about a source that sits above the file its edit
// was written to, or "" when nothing does:
//
//   - a source that outranks both files (an override: env, flag) wins again at the next start, though
//     the edit applied now — "APOGEE_MODE outranks at next launch";
//   - a targeted save the binary answered as outranked ([SettingOutcome.Outranked]) — a save to the
//     GLOBAL file under a value the Project config sets — changes nothing in force: the pane applied
//     the layered value, which is still the project's (settingsSaveToTarget), so the note says where
//     the save went and what kept it from mattering;
//   - an untargeted in-pane write — which lands in the global file — of a row whose source outranks
//     the global file ([SettingRow.OutranksGlobal]: the Project config) is outranked at the next
//     start like an override's.
//
// Every precedence fact here is the binary's (config's rank order), carried on the row and the
// outcome: the pane ranks no [SettingSource] itself.
//
// A save to the file that now supplies the key, every edit of a default or global row, and every
// re-read of the files says nothing: the next start reads exactly what was written, and a re-read
// applied the layered value the next start resolves, whichever file the row's mark now names.
func settingsOutranksNote(row SettingRow, edit settingEdit) string {
	switch {
	case settingsOutranksBoth(row):
		return settingsSourceLabel(row) + " outranks at next launch"
	case edit.outranked:
		return settingsProjectOutranksNote
	case edit.target == "" && !edit.reread && row.OutranksGlobal:
		return settingsSourceLabel(row) + " outranks at next launch"
	}
	return ""
}

// settingsProjectOutranksNote is the row's note after a global save under a project value.
const settingsProjectOutranksNote = "saved to global; the project config outranks it"

// settingsSourceOf is the source mark a row paints: the source a targeted save left supplying the key
// (settingEdit.source) once one has landed, else the row's own — the provider's, read off the files
// as they stand now. The two agree once the provider has re-read; the journal's copy answers the same
// keypress. A source that outranks both files (an override) keeps its mark whatever was saved.
func (m *Model) settingsSourceOf(row SettingRow) SettingSource {
	if settingsOutranksBoth(row) {
		return row.Source
	}
	if edit, ok := m.settingEditOf(row.Path); ok && edit.source != "" {
		return edit.source
	}
	return row.Source
}

// runSettingsCommand drives the /settings verb: it opens the pane, or — with no rows to show —
// notes why not and opens nothing. Idle-only by the commandSpecs table and synchronous like
// /sessions: no upstream call, no worker, and no config read of its own (the provider is the
// binary's).
//
// The provider is called HERE as well as at render, and deliberately: "is there anything to show"
// is the one question the answer to which decides whether a modal that claims every key but the
// frame chords goes up at all, and asking it at open is what keeps the human from having to press
// esc to escape an empty pane.
func (m Model) runSettingsCommand() (tea.Model, tea.Cmd) {
	if len(m.settingRows()) == 0 {
		m.transcript.addNote(noSettingsNote)
		return m, nil
	}
	m.settings = settingsPane{open: true}
	return m, nil
}

// settingRows is the pane's rows as they stand RIGHT NOW: what [SettingsHost.Rows] answers, or
// nothing at all when no host is wired. Every reader goes through here — the open degrade, the
// key routing's clamp, the renderer — so the count the selection is clamped against and the list the
// pane paints are the same derivation asked twice rather than two guesses at it.
func (m Model) settingRows() []SettingRow {
	if m.opts.Settings == nil {
		return nil
	}
	return m.opts.Settings.Rows()
}

// settingsStep is one second step's arms — everything the pane does differently while that step is
// open, so that the router, the painter, the legend and the paste route each ask ONE table which
// step they are in rather than each carrying a switch over [settingsKind] that has to agree with the
// others. A column a step has no arm for is nil (or "" for the hint): the armed reset has no field to
// paste into, and the enum sub-list's legend is its own renderer's (renderSettingsEnum), not the
// pane's.
//
// target is the row the step is ABOUT, and whether there still is one. It is re-asked of the SELECTED
// row on every key and every frame rather than cached at the step's opening, because the rows are
// re-derived under an open step (settingsKey): a row that can no longer hold the step it opened — a
// list that shrank, a kind that changed, leave the registry withdrew — has nothing to edit, and the
// step abandons rather than act on whatever now sits at that index. That fallback is stated here
// ONCE for all four steps: the pane drops back to the key list and SWALLOWS the keypress that found
// the row gone (settingsAbandonStep) — a ⏎ aimed at a value must not land on a key, and the human's
// next press is aimed at a list they can see.
//
// key answers a keypress the target vouched for, and each step's spends its own verdict on its own
// cursor ([listCursor.key], ADR 0053 decision 3): the sub-list's on sub, the fields' on the editor,
// the reset's on nothing — the table routes, it never walks a list. The steps share the pane's
// EXISTING two slots for what they hold (sub, editor — [settingsPane], decision 9); no step carries
// state of its own here.
//
// paint is the step's OWN renderer, where it has one: the composed pane the step draws INSTEAD of the
// key list (the enum's menu, the text field), returning "" where the frame cannot seat it, exactly as
// renderSettings does. It is nil for the steps painted as a substitution of ONE ROW of the key list —
// the buffer and the armed reset are drawn by the key list's own painter, on the selected row
// (settingsEditing) — and that nil is what the mouse reads as "the key list is on the screen, a
// pointer can name a row" (settingsPaint): a step that paints for itself takes no pointer through the
// list it replaced. The renderers keep their own signatures (renderSettingsEnum takes the row,
// renderSettingsText the rows), so the column takes both and each arm spends the one it needs.
// hintOf is a legend that depends on the step's own state — the save-target question's, whose
// bracket follows the highlighted file — and stands in for hint where it is set.
// height is paint's height query — the rows that pane takes, answered without painting it
// ([Model.settingsHeight]) — set exactly where paint is set and nil exactly where it is nil.
type settingsStep struct {
	target    func(m Model, rows []SettingRow) (SettingRow, bool)
	key       func(m Model, msg tea.KeyPressMsg, row SettingRow) (tea.Model, tea.Cmd)
	hint      string
	hintOf    func(m Model) string
	editing   func(m Model, row SettingRow) bool
	editorMsg func(m Model, msg tea.Msg) (Model, tea.Cmd, bool)
	paint     func(m Model, row SettingRow, rows []SettingRow) string
	height    func(m Model, row SettingRow, rows []SettingRow) int
}

// settingsSteps is the pane's second steps, keyed by the [settingsKind] that names each. The key list
// is deliberately absent: it is the pane's own screen, and "no row" is what tells settingsKey the keys
// are the list's rather than a step's.
//
// It is filled in by init rather than by its declaration because the rows name Model methods that
// reach the painter (settingsEnumKey → the server switch → layout → renderSettings), and the painter
// reads the table (renderSettings, settingsEditing) — a reference loop the compiler refuses as an
// initialization cycle for a variable's initializer and permits for an init function, which runs after
// every declaration has been initialized. The table is written once, here, and never again.
var settingsSteps map[settingsKind]settingsStep

func init() {
	settingsSteps = map[settingsKind]settingsStep{
		settingsEnumList: {
			target: Model.settingsEnumTarget,
			key:    Model.settingsEnumKey,
			editing: func(m Model, row SettingRow) bool {
				return settingsPickable(row) && len(m.settingsVocabulary(row)) > 0
			},
			paint:  func(m Model, row SettingRow, _ []SettingRow) string { return m.renderSettingsEnum(row) },
			height: func(m Model, row SettingRow, _ []SettingRow) int { return m.listHeight(m.settingsEnumContent(row)) },
		},
		settingsValueBuffer: {
			target:    Model.settingsBufferTarget,
			key:       Model.settingsBufferKey,
			hint:      settingsBufferHint,
			editing:   func(_ Model, row SettingRow) bool { return settingsBufferable(row) },
			editorMsg: Model.settingsFieldMsg,
		},
		settingsTextEditor: {
			target:    Model.settingsTextTarget,
			key:       Model.settingsTextKey,
			hint:      settingsTextHint,
			editing:   func(_ Model, row SettingRow) bool { return settingsWritable(row) },
			editorMsg: Model.settingsFieldMsg,
			paint:     func(m Model, _ SettingRow, rows []SettingRow) string { return m.renderSettingsText(rows) },
			height:    func(m Model, _ SettingRow, rows []SettingRow) int { return m.settingsTextHeight(rows) },
		},
		settingsResetArmed: {
			target: Model.settingsResetTarget,
			key:    Model.settingsResetKey,
			hintOf: Model.settingsResetArmedHint,
		},
		settingsSaveTarget: {
			target:  Model.settingsSaveTargetRow,
			key:     Model.settingsSaveTargetKey,
			hintOf:  Model.settingsTargetHint,
			editing: func(_ Model, row SettingRow) bool { return settingsTargetable(row) },
		},
	}
}

// settingsKey routes a keypress while the pane is open (idle only, the verb's own policy): ↑/↓ move
// the highlight over the rows the filter leaves, wrapping at both ends (the pickerKey idiom), ⏎
// opens the selected row's edit idiom, every printable key types into the filter (settingsTypeFilter),
// backspace trims a set filter and arms the row's reset on an empty one, delete (⌦) arms the reset
// with or without a filter, and esc closes — filter and all (ADR 0053 amend-1014). Every other key —
// tab, a ctrl chord — is SWALLOWED, because the pane is modal: a keystroke that fell through to the
// input box would edit a draft the human cannot see behind a full-height pane. The frame chords
// ctrl+c and ctrl+l never arrive here: handleKey answers them ahead of the pane ([Model.frameChord]),
// which drops this field's drag-selection on their way past as this function does for every key.
//
// The row count is re-derived and the selection re-clamped on every key rather than once at open,
// the picker's posture: the provider answers from the binary's live resolution, so the list can
// legitimately change under an open pane (a persisted edit is exactly that), and a selection left
// pointing past the end of a shorter list would be an index panic one keypress later.
//
// A second step — a value sub-list, an edit buffer, an armed reset, a prose field — claims the keys
// FIRST, through its row of [settingsSteps]: its target row is re-derived with them, so the step is
// always about a row that is still there, and a step whose key went away under it falls back to the
// key list rather than committing a value to whatever now sits at that index.
func (m Model) settingsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Any keypress drops a drag-selection in the edit field, for handleKey's own reason one surface
	// down (model.go): typing past a span, committing it or walking away from it all move on from what
	// was selected, and clearing at the pane's one chokepoint keeps every branch below from having to
	// remember to. Backspace and Del are carved out of that meaning exactly as handleKey carves them —
	// they DELETE what is selected — so the span is stashed on the way past.
	sel := m.settings.sel
	m.settings.sel = fieldSel{}
	rows := m.settingRows()
	n := len(rows)
	m.settings.clampSelection(n)
	if step, ok := settingsSteps[m.settings.kind]; ok {
		if row, ok := step.target(m, rows); ok {
			if next, claimed := m.settingsDeleteSelection(step, sel, msg); claimed {
				return next, nil
			}
			return step.key(m, msg, row)
		}
		return m.settingsAbandonStep()
	}
	// The cursor walks the FILTERED view and lands back on the full slice, so ↑/↓ can only stop on a
	// row the human can see and selected keeps the index every step's target is derived by.
	view, cursor := m.settingsFilteredCursor(rows)
	verdict := cursor.key(msg, len(view.offering), listWrapsAround)
	m.settingsSeatFiltered(view, cursor)
	switch verdict {
	case listCloses:
		// The overlay goes whole — highlight, step, buffer, last refusal — and the session's edit
		// journal does NOT: it is on the Model, and the ` *` markers it carries describe a session that
		// is still running the values it recorded (ADR 0037 decision 8).
		m.settings = settingsPane{}
		return m, nil
	case listAccepts:
		return m.settingsEnter(rows)
	case listSwallowed:
		return m, nil // an arrow the cursor spent, or a ⏎ over a list with no rows to open
	case listUnclaimed:
	}
	// What the shared contract found no use for is the filter's or the reset's. backspace is both: it
	// trims a filter that holds text and, on an empty one, keeps the meaning it had before the pane
	// filtered — it UNSETS the row. delete (⌦) arms the reset whatever the filter holds, so a filtered
	// list keeps a key that resets. A key carrying Text is printable — a chord carries none
	// (bubbletea's contract) — and types. Everything else is swallowed: this is a full-height modal,
	// and a key falling through it would land in a chat box the human cannot see (handleKey's own
	// reason one surface down).
	switch {
	case msg.String() == "delete":
		return m.settingsArmReset(rows)
	case msg.String() == "backspace" && m.settings.filter.value() == "":
		return m.settingsArmReset(rows)
	case msg.String() == "backspace" || msg.Text != "":
		next, cmd := m.settingsTypeFilter(rows, func(f *lineEditor) tea.Cmd { return f.editKey(msg) })
		return next, cmd
	}
	return m, nil
}

// settingsTypeFilter hands one edit to the key list's filter and re-seats the highlight by the one
// rule every filtering list keeps (pickerView.reseatPosition, ADR 0053 amend-1014): on the row it
// stood on while that row still matches, else on the first match — and, with nothing matching, back
// at the top, so the first row that matches again takes it. It is [Model.typeIntoOverlayFilter] for
// the one list whose selection indexes its FULL rows: the row is read before the edit, through
// settingsSelection, and the re-seated position is taken back to the full slice through the view's
// offering. change is the edit — a printable key or backspace (settingsKey), or a paste
// (settingsPaste).
//
// The field is built here, on the first edit that reaches it, with the glyph every filtering pane
// draws (pickerFilterCursor) — the pane opens and closes as a whole-struct assignment, and a filter
// nobody typed into holds nothing and prunes nothing.
func (m Model) settingsTypeFilter(rows []SettingRow, change func(*lineEditor) tea.Cmd) (Model, tea.Cmd) {
	if !m.settings.filter.isBuilt() {
		m.settings.filter = newCopyOnWriteField(newPopupField(m.opts.CursorShape, m.th.surface, pickerFilterCursor, ""))
	}
	underlying := m.settingsSelection(rows)
	cmd := m.settings.filter.edit(change)
	view := m.settingsFilterView(rows)
	at, ok := view.offeringIndex(view.reseatPosition(underlying, underlying >= 0))
	if !ok {
		at = 0
	}
	m.settings.selected = at
	return m, cmd
}

// settingsDeleteSelection is the prompt box's selection delete (handleKey, model.go) in the pane's
// field: Backspace or Del over a span the human can SEE — the predicate the highlight paints by
// (fieldSel.nonEmpty) — takes exactly that span and seats the caret where it began
// ([lineEditor.deleteSelection]). It asks only of a step that types into the field, which is the
// table's to say ([settingsSteps] — the rows with an editorMsg arm); with no span standing, the key
// is left to the step, where Backspace and Del mean what they mean beside a caret.
//
// It is answered AHEAD of the step's own key route so neither step has to learn about spans, and
// after the step's target has been re-derived so a field whose row went away still falls back to
// the key list rather than editing a value nobody will commit. Nothing is laid out here: a cut in the
// multi-line field changes the rows the pane measures, and Update's repaint tail asks exactly that
// after every fold (settle's height half, model.go).
func (m Model) settingsDeleteSelection(step settingsStep, sel fieldSel, msg tea.KeyPressMsg) (Model, bool) {
	if step.editorMsg == nil || !sel.nonEmpty() {
		return m, false
	}
	switch msg.String() {
	case "backspace", "delete":
		m.settings.editor.edit(func(e *lineEditor) tea.Cmd {
			e.deleteSelection(sel)
			return nil
		})
		return m, true
	}
	return m, false
}

// settingsOwnsInput reports whether the pane is the surface the keyboard is on: open, at the one
// state its verb runs in. It is the gate [Model.handleKey] routes keypresses by, stated once because
// the two message kinds that are TEXT rather than keystrokes have to be routed by exactly the same
// rule (settingsPaste, settingsEditorMsg) — a paste that followed a different rule from the keys
// would land in the draft behind a pane the human cannot see past.
func (m Model) settingsOwnsInput() bool {
	return m.state == stateIdle && m.settings.open
}

// settingsPaste routes a bracketed paste while the pane owns the keyboard: into the field when one is
// open, into the key list's FILTER while the list is being browsed — a paste is typing there, folded
// onto the field's one line and re-seating the highlight as a keystroke does (settingsTypeFilter, ADR
// 0053 amend-1014) — and NOWHERE in a step with neither (the enum sub-list, the armed reset, the save
// target). The last half is the pane's modality applied to the one edit that does not arrive as a
// keypress — the pane is full-height, so a paste falling through to the chat box would fill a draft
// the human cannot see (handleKey's own reason for swallowing every key it does not act on).
func (m Model) settingsPaste(msg tea.PasteMsg) (Model, tea.Cmd, bool) {
	if next, cmd, claimed := m.settingsEditorMsg(msg); claimed {
		return next, cmd, true
	}
	if m.settingsOwnsInput() && m.settings.kind == settingsKeyList {
		next, cmd := m.settingsTypeFilter(m.settingRows(), func(f *lineEditor) tea.Cmd { return f.editMsg(msg) })
		return next, cmd, true
	}
	return m, nil, m.settingsOwnsInput()
}

// settingsEditorMsg hands a Msg that is TEXT to whichever field the pane has open — the terminal's
// bracketed paste, and the clipboard reply the widget's own ctrl+v asks for, which is a Msg of the
// widget package's own unexported type and can therefore be recognised by nothing but the route it
// took ([lineEditor.editMsg]). claimed is false wherever there is no field to type into, which leaves
// the chat box's own messages to the chat box. Which steps have a field is the table's to say
// ([settingsSteps]); this is the one route in.
func (m Model) settingsEditorMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	if !m.settingsOwnsInput() {
		return m, nil, false
	}
	if step, ok := settingsSteps[m.settings.kind]; ok && step.editorMsg != nil {
		return step.editorMsg(m, msg)
	}
	return m, nil, false
}

// settingsFieldMsg is the editorMsg arm of both steps that type into the pane's field — the value
// buffer and the multi-line prose. The two differ in what the field keeps of what arrives — the buffer
// flattens it and the prose field does not — and that is the field's own invariant, imposed where the
// text enters it (lineEditor.editMsg), so nothing about the route distinguishes them.
//
// The value is about to change under the highlight, so the span goes first — settingsKey's chokepoint
// rule for the edits that arrive as keystrokes, and the same one here.
func (m Model) settingsFieldMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	m.settings.sel = fieldSel{}
	return m, m.settings.editor.edit(func(e *lineEditor) tea.Cmd { return e.editMsg(msg) }), true
}

// settingsAbandonStep drops a second step whose row went away and swallows the keypress that found
// it gone — the fallback every row of [settingsSteps] shares. Nothing is written and nothing is kept:
// a buffer whose key is no longer there has nothing to save, a confirmation for a row that left
// cannot be confirmed, and a sub-list asks about no row. The editor slot is cleared along with the
// rest, which under the sub-list and the armed reset it already is — every exit from a field clears
// it — so one verb serves all four.
func (m Model) settingsAbandonStep() (tea.Model, tea.Cmd) {
	m.settings.kind, m.settings.sub, m.settings.editor = settingsKeyList, listCursor{}, copyOnWriteField{}
	m.settings.pending = settingsPendingSave{}
	return m, nil
}

// settingsEnter opens the selected row's edit idiom — the one place the pane decides what ⏎ MEANS,
// which is the row's kind and nothing else:
//
//   - a bool is toggled and persisted on the spot, because a two-value key has no question to ask;
//   - an enum asks which value, in a sub-list of its own (the /schedule two-step) — and so does the
//     `server` row, whose vocabulary is this config's own `servers:` block ([SettingServer]);
//   - a string or an int opens a buffer on the row, seeded with what the key holds;
//   - a text key's prose opens a multi-line field over the whole list, seeded with the same
//     ([SettingText]) — the one step whose ⏎ is the value's rather than the pane's; and
//   - an Allow rule's row adopts its rule when the rule is inert, and does nothing when it is already
//     in force ([SettingRule], settingsAdoptRule) — it is no config key, so none of the above apply;
//   - a repo entry's row adopts its entry when the entry is inert, the same way, and is never edited
//     here ([SettingProposal], settingsAdoptProposal);
//   - a row the registry does not let this surface write does nothing at all — its own cell already
//     says where it IS edited ([SettingRow.EditPointer]), so a refusal note here would only repeat it.
//
// rows is the list the keypress was clamped against, passed in rather than re-derived, so the row
// acted on is the row the frame the human pressed ⏎ at was showing.
func (m Model) settingsEnter(rows []SettingRow) (tea.Model, tea.Cmd) {
	sel := m.settingsSelection(rows)
	if sel < 0 {
		return m, nil
	}
	row := rows[sel]
	if row.Kind == SettingRule {
		return m.settingsAdoptRule(row)
	}
	if row.Kind == SettingProposal {
		return m.settingsAdoptProposal(row)
	}
	if !row.Editable {
		// A block this pane cannot hold on a row is edited where it CAN be edited: the human's own
		// editor, opened on the key's line (ADR 0037 decision 5). Every other read-only row still does
		// nothing at all — the confinement pair's cell already says where their interlock lives.
		if row.ExternalEdit {
			return m.settingsExternalEdit(row)
		}
		return m, nil
	}
	switch row.Kind {
	case SettingBool:
		return m.settingsWrite(row, toggledSetting(m.settingsPersistedValue(row)))
	case SettingEnum, SettingServer:
		values := m.settingsVocabulary(row)
		if len(values) == 0 {
			// Nothing to offer: an enum with no vocabulary (the registry pins this), or a `servers:`
			// block that names nothing to switch to (the noServersNote case, one pane over).
			return m, nil
		}
		// The sub-list opens ON the value the key holds, not at the top of the list: the human who
		// presses ⏎ twice has then confirmed what was already set — which config.SaveConfigSetting writes
		// nothing for — where a highlight reset to the first row would have silently changed the key.
		m.settings.kind = settingsEnumList
		m.settings.sub.selected = max(0, indexOfSetting(values, m.settingsCurrentValue(row)))
		return m, nil
	case SettingString, SettingInt:
		m.settings.kind = settingsValueBuffer
		field := newSettingsEditor(m.opts.CursorShape, m.th.surface, m.settingsBufferSeed(row))
		m.settings.editor = newCopyOnWriteField(field)
		return m, nil
	case SettingText:
		m.settings.kind = settingsTextEditor
		field := newSettingsTextEditor(m.opts.CursorShape, m.th.surface, m.settingsTextValue(row))
		m.settings.editor = newCopyOnWriteField(field)
		return m, nil
	case SettingStructured:
		return m, nil // never Editable; the registry terminates descent here
	}
	return m, nil // an unknown kind is read-only, the safe end ([SettingKind])
}

// settingsEnumKey routes a keypress in the value sub-list: ↑/↓ walk the vocabulary with the same wrap
// the key list uses, ⏎ persists the highlighted value, and esc backs out having written nothing —
// which is the whole reason the enum edit is two steps rather than a cycle in place.
//
// The sub-list closes on ⏎ whether the write lands or is refused: the question was answered, and a
// refusal belongs on the row that asked it (settingsNote), where it is still on the screen after the
// pane returns to its list.
//
// What ⏎ then DOES is the row's, not this function's: every enum is persisted and applied
// (settingsWrite), while the `server` row is switched (settingsSwitchServer) — the one row whose
// value is not written by this pane at all.
func (m Model) settingsEnumKey(msg tea.KeyPressMsg, row SettingRow) (tea.Model, tea.Cmd) {
	values := m.settingsVocabulary(row)
	switch m.settings.sub.key(msg, len(values), listWrapsAround) {
	case listCloses:
		m.settings.kind, m.settings.sub = settingsKeyList, listCursor{}
		return m, nil
	case listAccepts:
		// The cursor clamped itself against this composition of the vocabulary before it answered, so
		// the highlighted value is a value this list has.
		value := values[m.settings.sub.selected]
		m.settings.kind, m.settings.sub = settingsKeyList, listCursor{}
		if row.Kind == SettingServer {
			return m.settingsSwitchServer(row, value)
		}
		return m.settingsWrite(row, value)
	case listSwallowed, listUnclaimed:
	}
	return m, nil // swallowed, like every key the pane does not act on
}

// settingsSwitchServer answers the `server` row's popup, and what it does is the whole of `/server`
// (ADR 0037 decision 4): the session MOVES to the chosen entry, and the move records that entry as
// the one the next session starts on — which is this key's entire persistence, so no [SettingsHost.Write]
// call stands behind this row (ADR 0036 decision 2).
//
// Two of the outcomes are the picker's own and are delegated rather than restated, so a switch driven
// from this pane and one driven from `/server` cannot answer differently: a PRE-BOUND session
// constructs its engine instead of moving one ([Model.bindToServer]), and choosing the server the
// session is already on is answered rather than acted on. Neither is an edit of the key, so neither
// is journaled — the first is a first binding and the second changed nothing. The second does get its
// answer repeated on the ROW ([settingAnswer]), because the delegate says it in a transcript this
// full-height pane is covering.
//
// What this path owns is where a refusal goes. The seam is validate-then-commit, so an error means
// the session did not move, and the sentence belongs on the ROW that asked (settingsNote) rather
// than in a transcript this pane is covering. A move that landed is journaled, so the row shows the
// server now on the wire with the ` *` that says this session chose it; everything the human sees of
// the move itself — the restated start-up box, the switching note, the recording — is
// [Model.foldServerSwitch]'s, and this pane adds nothing to it.
func (m Model) settingsSwitchServer(row SettingRow, name string) (tea.Model, tea.Cmd) {
	choice, ok := serverNamed(m.servers(), name)
	if !ok {
		// The popup is fed from this very list, so this is a list that moved under an open question.
		return m.settingsFailed(row, "unknown server: "+stripEscapes(name))
	}
	if m.prebound() {
		return m.switchToServer(choice)
	}
	if choice.Name == m.opts.HostAlias {
		// The delegate's answer is a transcript note, and this pane is drawn over the transcript — so
		// from in here the ⏎ that confirmed the current server would look like a keypress that did
		// nothing. The same sentence lands on the row (settingAnswer), where the human who pressed it is
		// looking. It is not a failure and not an edit: nothing was refused and nothing changed, which is
		// why it clears the failure slot rather than filling it.
		m.settings.answer = settingAnswer{path: row.Path, msg: settingsAlreadyOnNote + stripEscapes(choice.Name)}
		m.settings.failure = settingFailure{}
		return m.switchToServer(choice)
	}
	if !m.serverActs().CanSwitch {
		return m.settingsFailed(row, noServerSwitchNote)
	}
	from := hostDisplay(m.opts) // the label the footer used for the old server, captured before it moves
	result, err := m.opts.Server.Switch(choice.Name)
	if err != nil {
		return m.settingsFailed(row, stripEscapes(err.Error()))
	}
	m = m.recordSettingEdit(settingEdit{path: row.Path, value: choice.Name})
	return m.foldServerSwitch(from, result, recordServerChoice(m.opts.Server, choice.Name))
}

// settingsFailed puts msg on row as this pane's one failure slot — the outcome shape
// every refused act in the pane ends in (settingsNote paints it, the next landed edit clears it).
func (m Model) settingsFailed(row SettingRow, msg string) (tea.Model, tea.Cmd) {
	m.settings.failure = settingFailure{path: row.Path, msg: msg}
	m.settings.answer = settingAnswer{} // the last act's outcome, replaced by this one's
	return m, nil
}

// noServerSwitchNote is what the `server` row says when the binary wired no switch seam — the
// nil-seam degrade noSettingsWriterNote gives every other row, worded for the act this one performs.
const noServerSwitchNote = "cannot switch server in this build"

// settingsBufferSeed is what a freshly opened edit buffer starts from: the value the pane believes the
// file holds, so a human correcting a port edits the port rather than retyping it — and NOTHING for a
// masked key, because the row carries a mask and not the secret ([SettingRow]). An api-key is
// therefore typed whole, which is the only honest offer a surface that never held the old one can
// make.
func (m Model) settingsBufferSeed(row SettingRow) string {
	if row.Masked {
		return ""
	}
	return m.settingsPersistedValue(row)
}

// newSettingsEditor is the field a string or an int row is typed into: this pane's naming of the
// popup-painted field every overlay here types into ([newPopupField], lineeditor.go — the chat box's
// own field, minus the chat), seeded with what the key holds and with the caret at the end of it,
// which is where a human correcting a port starts.
//
// Single-line is the whole configuration it needs: ⏎ then belongs to this pane (commit) rather than to
// the widget, and a scalar config value has no second line to walk to. shape is the `cursor-shape`
// key's selection, passed for the same reason the prompt takes it — the field is built the same way
// wherever it is built. settingsCaret is this pane's own caret glyph, and the field carries it from
// here on rather than being handed it again where the row is painted (settingsEditText).
func newSettingsEditor(shape tea.CursorShape, surface color.Color, seed string) lineEditor {
	return newPopupField(shape, surface, settingsCaret, seed)
}

// settingsEditKey routes the keys the pane's two typed states — the one-line value buffer
// (settingsBufferKey) and the multi-line prose field (settingsTextKey) — answer the SAME way: esc
// abandons the edit, and every other key goes to the FIELD (lineEditor.editKey), which is the whole of
// the editing this pane does not write itself. What the human gets there is what the chat box gives:
// insertion at the caret, backspace and delete around it, ←/→ and the word jumps, home/end (spec
// requirement 7).
//
// The COMMIT key is deliberately NOT here. It is the one key the two states disagree on — ⏎ for a
// scalar that has no second line to walk to, ctrl+s for a field where ⏎ means what it means in any
// editor (ADR 0037 decision 10) — so each state claims its own before reaching this, and the
// difference stays readable at the two call sites rather than as a parameter naming a keystroke.
//
// Neither state lays out from here. The multi-line field is the pane's row list, so a line added or
// removed changes how many rows the pane measures — and that is exactly what Update's repaint tail
// asks after every fold (settle's height half, model.go), where the one-line buffer is one cell of
// one row and changes nothing it measures.
//
// Backspace reaches the field in both states rather than arming a reset: inside an edit it means what
// it means in every other text field on the screen. That is exactly why the two idioms can share the
// key — the pane's kind says which of them is being typed at, and the field claims backspace only
// while it is open.
func (m Model) settingsEditKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		// An abandoned edit takes its refusal with it: the ✗ on this row is the reason THIS edit was
		// not accepted, and leaving it up after the human walked away from the edit would report a
		// failure against a row nobody is editing any more.
		m.settings.kind, m.settings.editor = settingsKeyList, copyOnWriteField{}
		m.settings.failure = settingFailure{}
		return m, nil
	}
	// Whatever Cmd the widget asks for is returned rather than dropped, exactly as the chat box
	// returns it (model.go) — a single-line field asks for none today (lineEditor.singleLine), and
	// swallowing one silently is how that stops being true unnoticed.
	cmd := m.settings.editor.editKey(msg)
	return m, cmd
}

// settingsCommitEdit persists what a typed state committed, and stays in the edit when the binary will
// not have it. That is the whole reason a commit reports its outcome: a refused value is still on the
// screen, with the reason beside it (settingsNote), so the human fixes a port they mistyped instead of
// typing it again from nothing.
//
// The value is checked by the BINARY, not here (ADR 0011's thin renderer): what a key may hold is the
// registry's business and it is the write seam that asks — this pane knows only that a refusal means
// the file is unchanged.
//
// The trim is the CALLER's and so is blank, its verdict that there is nothing to commit: the two
// states trim differently and therefore disagree about what "nothing" is (settingsCommitBuffer,
// settingsCommitText), and both verdicts are preserved exactly as they were written. A blank edit
// commits nothing at all and simply closes, the /sessions empty-rename posture: a field the human has
// just cleared is far more likely to be an abandoned edit than a request to persist emptiness, and the
// deliberate way to take a value away is the reset backspace arms.
func (m Model) settingsCommitEdit(row SettingRow, value string, blank bool) (tea.Model, tea.Cmd) {
	if blank {
		m.settings.kind, m.settings.editor = settingsKeyList, copyOnWriteField{}
		return m, nil
	}
	next, cmd, landed := m.settingsPersist(row, value)
	m = next
	if landed {
		m.settings.kind, m.settings.editor = settingsKeyList, copyOnWriteField{}
	}
	return m, cmd
}

// settingsBufferKey routes a keypress in the string/int edit buffer: ⏎ commits, and every other key is
// the shared edit contract's (settingsEditKey — esc abandons, the rest goes to the field). ⏎ is this
// state's commit because a scalar config value has no second line to walk to, so the widget's newline
// binding is free for it (newSettingsEditor).
//
// Nothing typed into it changes what the pane measures: the buffer is one cell of one row, so the
// repaint tail's height half finds nothing to lay out again on an edited character.
func (m Model) settingsBufferKey(msg tea.KeyPressMsg, row SettingRow) (tea.Model, tea.Cmd) {
	if msg.String() == "enter" {
		return m.settingsCommitBuffer(row)
	}
	return m.settingsEditKey(msg)
}

// settingsCommitBuffer commits the string/int buffer — the shared commit (settingsCommitEdit) against
// this state's own trim. TrimSpace, because a scalar value is a token (a port, a path, a model id) and
// the whitespace around one is never part of it: it is also what lets a path pasted with its line
// ending still on it commit as the path, since the widget folds that ending to a space
// ([lineEditor.flattenLine]). The buffer is therefore blank exactly when that trim leaves nothing.
func (m Model) settingsCommitBuffer(row SettingRow) (tea.Model, tea.Cmd) {
	value := stripEscapes(strings.TrimSpace(m.settings.editor.value()))
	return m.settingsCommitEdit(row, value, value == "")
}

// settingsTextValue is the prose a text row holds: what this pane last wrote for the key, else the
// value the run resolved ([SettingRow.Text] — the row's own cell carries a summary of it and nothing
// this can be seeded from). It is settingsPersistedValue for the one kind whose value is not what its
// row shows, and it is what the editor OPENS on, so an edit made twice in one session starts the
// second time from what the first one wrote.
//
// The trailing newline goes: a block scalar yields exactly one (the writer normalizes to it), and
// seeding a field with it would open the editor on a blank last line the human did not type and would
// have to delete to leave the prompt as it was.
func (m Model) settingsTextValue(row SettingRow) string {
	if edit, ok := m.settingEditOf(row.Path); ok {
		return edit.value
	}
	return strings.TrimRight(row.Text, "\n")
}

// newSettingsTextEditor is the field a text row's prose is written in: a [lineEditor] left MULTI-LINE
// — the one field in this package that keeps the widget's newline binding, because ⏎ here means what
// it means in any editor and the commit moves to ctrl+s (ADR 0037 decision 10).
//
// It is left at the widget's own width, which is what makes ↑/↓ walk the prompt's LOGICAL lines: the
// pane paints one line per line and wraps what does not fit (renderSettingsText), so a caret walking
// the widget's idea of visual rows would step through wraps the pane never drew. Multi-line is why it
// is not a [newPopupField]; the caret glyph it carries is the buffer field's own (settingsCaret),
// because both are painted into the same pane's rows.
func newSettingsTextEditor(shape tea.CursorShape, surface color.Color, seed string) lineEditor {
	e := newLineEditor(shape, surface, settingsCaret)
	e.setValue(seed)
	return e
}

// settingsTextTarget is the row an open text editor is writing, and whether there still IS one — the
// settingsEnumTarget contract for the third second-step, and what keeps a ctrl+s from committing a
// prompt into whatever key moved into that index.
func (m Model) settingsTextTarget(rows []SettingRow) (SettingRow, bool) {
	if m.settings.kind != settingsTextEditor {
		return SettingRow{}, false
	}
	row, ok := m.settingsSelectedRow(rows)
	if !ok || !settingsWritable(row) {
		return SettingRow{}, false
	}
	return row, true
}

// settingsWritable reports whether a row is edited in the multi-line field: the one kind whose value
// is prose, and only where the registry lets this surface write it (settingsBufferable's twin).
func settingsWritable(row SettingRow) bool {
	return row.Editable && row.Kind == SettingText
}

// settingsTextKey routes a keypress in the multi-line field: ctrl+s commits, and every other key is
// the shared edit contract's (settingsEditKey — esc abandons, the rest goes to the field, ⏎ among
// them, which is the whole difference between this step and the one-line buffer).
//
// esc discarding rather than committing is deliberate and is what the legend says (settingsTextHint):
// the field holds a page of prose, and the key that walks away from an edit must not be the one that
// persists it. An edited character DOES move what the pane measures, unlike the buffer's: this field
// is the pane's row list, so a line added or removed changes how many rows the pane takes, and the
// repaint tail lays out again when it does (settle's height half, model.go).
func (m Model) settingsTextKey(msg tea.KeyPressMsg, row SettingRow) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+s" {
		return m.settingsCommitText(row)
	}
	return m.settingsEditKey(msg)
}

// settingsCommitText commits the prose field — the shared commit (settingsCommitEdit) against this
// state's own trim. TrimRight of newlines and nothing else, because the spaces inside a prompt and the
// indentation of its lines ARE the prompt; what goes is the blank last line a trailing ⏎ leaves behind
// (the writer normalizes a block scalar to exactly one, settingsTextValue).
//
// "Nothing to commit" is therefore whitespace-only prose rather than the empty string, which is where
// this state parts from the buffer's verdict: a field cleared back to spaces is as abandoned as one
// cleared to nothing, and the deliberate way to take the prompt away is the reset backspace arms
// (which the binary's own validator says in as many words).
func (m Model) settingsCommitText(row SettingRow) (tea.Model, tea.Cmd) {
	value := strings.TrimRight(stripEscapes(m.settings.editor.value()), "\n")
	return m.settingsCommitEdit(row, value, strings.TrimSpace(value) == "")
}

// toggledSetting is the value ⏎ writes for a bool row: the other one. A row whose value is neither
// (an unset key with no default) toggles ON, because the human pressed ⏎ to change something and
// "false" is what an absent bool key already resolves to.
func toggledSetting(value string) string {
	if value == settingTrue {
		return settingFalse
	}
	return settingTrue
}

// indexOfSetting is where value sits in a closed vocabulary, or −1 when the vocabulary does not
// contain it — a key the user has set to something the registry does not offer, which the sub-list
// answers by opening at its first row rather than by refusing to open.
func indexOfSetting(values []string, value string) int {
	for i, v := range values {
		if v == value {
			return i
		}
	}
	return -1
}

// settingsPersistedValue is what the pane believes the FILE now holds for a row: the value it wrote
// itself if it wrote one, else the value this run resolved. It is the base every edit starts from, so
// two ⏎ presses on a bool return it to where it was and a sub-list re-opened after an edit opens on
// the value that edit set — rather than both starting again from a resolution that is now behind the file.
//
// `mode` is the one key with no persisted-value reading at all, so it is answered from the engine
// before the journal is consulted: Shift+Tab moves the rung without writing anything, which leaves a
// journal entry describing a session that has moved on, and the engine is the only authority on the
// rung a session is running (ADR 0037). Defence in depth — no caller reaches this for `mode` today
// ([Model.settingsCurrentValue] answers it first, and the reset path reads row.Default) — so that a
// later caller cannot quietly reintroduce the stale read.
func (m Model) settingsPersistedValue(row SettingRow) string {
	if row.Path == settingKeyMode {
		return m.settingsCurrentValue(row)
	}
	if edit, ok := m.settingEditOf(row.Path); ok {
		return edit.value
	}
	return row.Value
}

// settingsEnumTarget is the row an open value sub-list is asking about, and whether there still IS
// one. The sub-list is a view of the SELECTED row and the rows are re-derived under it, so a selection
// that no longer names an editable enum — a list that shrank, a row whose kind changed — has nothing
// to ask about, and both the key router and the renderer fall back to the key list on the same
// predicate rather than each guessing.
func (m Model) settingsEnumTarget(rows []SettingRow) (SettingRow, bool) {
	if m.settings.kind != settingsEnumList {
		return SettingRow{}, false
	}
	sel := m.settingsSelection(rows)
	if sel < 0 {
		return SettingRow{}, false
	}
	row := rows[sel]
	if !settingsPickable(row) || len(m.settingsVocabulary(row)) == 0 {
		return SettingRow{}, false
	}
	return row, true
}

// settingsPickable reports whether a row is edited in the value SUB-LIST: the two kinds that answer a
// ⏎ with a closed list of values, and only where the registry lets this surface act on the key at all.
func settingsPickable(row SettingRow) bool {
	return row.Editable && (row.Kind == SettingEnum || row.Kind == SettingServer)
}

// settingsVocabulary is the list a row's sub-list offers, however that row comes by one: the
// registry's own [SettingRow.EnumValues] for an enum, and the switchable Upstreams for the `server`
// row, whose vocabulary is what THIS config's `servers:` block names and therefore cannot live in a
// static table ([SettingServer]).
//
// The colour-scheme row is the `server` row's twin here and diverges the same way: its values are the
// built-ins plus whatever `*.yaml` files the human's schemes folder holds right now ([SchemeHost.List]),
// which no static table can name either. It reaches the pane as an ordinary enum (cmd/apogee's
// settingKind) because picking one is picking a value from a list — only where the list COMES from
// differs — so it is matched on its path rather than on a kind of its own.
//
// Every step of the sub-list asks this — the open, the walk, the accept, the paint — so a list that
// changed under an open question is one list wherever it is read, and the accept can only ever take a
// value the frame the human answered was showing.
func (m Model) settingsVocabulary(row SettingRow) []string {
	if row.Path == domain.UIKeyColorScheme {
		if m.opts.Schemes == nil {
			return nil // unwired: the row opens nothing rather than offering an empty list
		}
		return m.opts.Schemes.List()
	}
	if row.Kind != SettingServer {
		return row.EnumValues
	}
	servers := m.servers()
	names := make([]string, 0, len(servers))
	for _, choice := range servers {
		names = append(names, choice.Name)
	}
	return names
}

// settingsCurrentValue is the value a sub-list opens on and marks "(current)": what the pane believes
// the file holds (settingsPersistedValue) for every key but two.
//
// The `server` row is the first, and its honest answer is the entry the session is ON — identified by
// name, the picker's own comparison ([Model.currentServerRow]) — rather than the entry the key names:
// `/server` moves a session and rewrites the key without this pane ever hearing about it, so a value
// read off the launch resolution would mark the server the session has left. Name and not endpoint,
// so that a sibling entry sharing the bound one's URL is not marked as the one you are on.
//
// The `mode` row is the second, and for the same reason with a different mover: Shift+Tab cycles the
// rung without writing anything at all, so the journal and the file both go on describing a session
// that has moved. Its answer is the row's own value, which the host overlays from the live engine —
// so the sub-list opens on the rung the session is RUNNING, and ⏎ on the row marked "(current)"
// re-applies that rung rather than a stale one. [Model.settingsPersistedValue] hands `mode` straight
// back to this method rather than reading its own journal, and this branch — which answers without
// consulting it — is what keeps that deferral from turning back into a call.
func (m Model) settingsCurrentValue(row SettingRow) string {
	if row.Kind == SettingServer {
		for _, choice := range m.servers() {
			if choice.Name == m.opts.HostAlias {
				return choice.Name
			}
		}
	}
	if row.Path == settingKeyMode {
		return row.Value
	}
	return m.settingsPersistedValue(row)
}

// settingsSelectedRow is the highlighted row, and whether there is one — the read every second step
// starts from. It exists so the buffer and the reset ask the same question of the same clamp the enum
// sub-list does, rather than each indexing the slice on its own arithmetic.
func (m Model) settingsSelectedRow(rows []SettingRow) (SettingRow, bool) {
	sel := m.settingsSelection(rows)
	if sel < 0 {
		return SettingRow{}, false
	}
	return rows[sel], true
}

// settingsBufferTarget is the row an open edit buffer is typing into, and whether there still IS one —
// the settingsEnumTarget contract for the other second step, and the predicate that keeps a ⏎ from
// committing a buffer into whatever key moved into that index.
func (m Model) settingsBufferTarget(rows []SettingRow) (SettingRow, bool) {
	if m.settings.kind != settingsValueBuffer {
		return SettingRow{}, false
	}
	row, ok := m.settingsSelectedRow(rows)
	if !ok || !settingsBufferable(row) {
		return SettingRow{}, false
	}
	return row, true
}

// settingsResetTarget is the row an armed reset is about, and whether it is still there and still worth
// resetting. Re-asked on the confirming keypress rather than trusted from the arming one, so a ⏎ can
// never remove a line from a key the human did not arm.
func (m Model) settingsResetTarget(rows []SettingRow) (SettingRow, bool) {
	if m.settings.kind != settingsResetArmed {
		return SettingRow{}, false
	}
	row, ok := m.settingsSelectedRow(rows)
	if !ok || !m.settingsResettable(row) {
		return SettingRow{}, false
	}
	return row, true
}

// settingsBufferable reports whether a row is edited in the caret buffer: the two kinds with no closed
// vocabulary and more than two values, and only where the registry lets this surface write at all.
func settingsBufferable(row SettingRow) bool {
	return row.Editable && (row.Kind == SettingString || row.Kind == SettingInt)
}

// settingsResettable reports whether a row has anything for a reset to DO. Two ways it can: this pane
// wrote the key (so the file carries a line the pane put there), or the value the run resolved differs
// from the built-in default — the renderer's honest read of "the file, an environment variable or a
// flag is setting this", since a key nothing sets resolves to its default by definition.
//
// A row already showing its default therefore arms nothing. That is not a shortcut: reset means "remove
// the line", and for such a row there is either no line to remove or removing it changes nothing the
// human can see — so the keypress is better as a no-op than as a confirmation prompt for a no-op. An
// overridden row is still resettable: the FILE may well set it, and the row's own note says the
// override outranks what the file says.
//
// A kind that takes no reset AT ALL is refused before either question is asked (settingsResetKind).
// An Allow rule's row has something for it to do while its rule is in a file: its reset is the rule's
// removal, and a file rule is there for as long as the row is there to show it — but a built-in rule
// is in no file, so its row arms nothing (removable). A repo entry's row has something only
// while the entry is proposed: its "reset" is the rejection, and no entry is ever removed from here.
func (m Model) settingsResettable(row SettingRow) bool {
	if row.Kind == SettingRule {
		return row.RuleState.removable()
	}
	if row.Kind == SettingProposal {
		return row.RuleState.rejectable()
	}
	if !row.Editable || !settingsResetKind(row) {
		return false
	}
	if _, edited := m.settingEditOf(row.Path); edited {
		return true
	}
	return row.Value != row.Default
}

// settingsResetKind reports whether a row's KIND takes a reset at all. Every kind does but one: the
// `server` row ([SettingServer]), where backspace is inert.
//
// Its value is not a value this pane writes. `server:` is the RECORDING of a switch the session
// performed — written by the switch seam itself, which is this key's entire persistence (ADR 0036
// decision 2) — and the row is a second entrance to that seam and nothing else (ADR 0037 decision 5,
// ratified call 4). A reset would be a second door into the key that performs no rehome: it would
// splice the line away while the session went on running against the server it named, so the file and
// the wire would disagree with nothing journaled and nothing said. That is precisely the "second,
// less-informed flow" decision 5 refuses.
//
// Nor is there anything to reset TO. A reset REMOVES the line rather than freezing today's default
// (ADR 0035, restated by ADR 0037 decision 9), and this key's default is unset — which is not a server
// a session can run against but the state ADR 0036 decision 3 answers by ASKING at the next launch.
// Rendering that as the `default *` a reset shows (decision 8) would have the row claim the session is
// on nothing while the heartbeat says otherwise. The alternative shape — reset meaning "switch to some
// configured default and record it" — is the freezing the reset contract forbids, and it invents a
// default the schema does not have.
//
// So the row simply has no reset, the hint line stops advertising one on it (settingsPaneHint), and
// the way to change this key stays the one door it has: choose a server, and the session moves.
func settingsResetKind(row SettingRow) bool {
	return row.Kind != SettingServer
}

// settingsSelection is which SETTING row is highlighted, an index into rows: clamped to the list, then
// re-seated into the rows the filter leaves — the stored row while it matches, else the first match
// (pickerView.reseatPosition) — and −1 when no row shows, which is renderPopup's own "no highlight"
// convention. It is this pane's naming of the one clamp every list in the package answers through
// ([listCursor.highlight], listsurface.go), and the one place the stored index is turned into an
// index anything may be read by — so a stale selection cannot reach a slice, and it cannot be clamped
// one way here and another way in a sibling pane.
//
// The re-seat is HERE, not only where a key edits the filter, because every reader resolves through
// this one read — each step's target, the legend, the description header, the painter, a click and
// the armed reset — and the rows can move under a set filter: a rule removed under one leaves the
// stored index on whatever row slid into its place, and no frame may then read a row the filter
// hides.
func (m Model) settingsSelection(rows []SettingRow) int {
	sel := m.settings.highlight(len(rows))
	if sel < 0 || m.settings.filter.value() == "" {
		return sel
	}
	view := m.settingsFilterView(rows)
	at, ok := view.offeringIndex(view.reseatPosition(sel, true))
	if !ok {
		return -1
	}
	return at
}

// settingsRowMatches reports whether one row survives filter: a case-insensitive substring of its
// MATCHED TEXT, which for a /settings row is what it says it is — its key path, or the section
// heading it sits under, so a heading match keeps its whole section (ADR 0053 amend-1014). Never its
// value, its source or its note: those change under the open pane and name no key. The two are
// matched apart rather than joined, so a filter never spans a path and the heading after it.
func settingsRowMatches(row SettingRow, filter string) bool {
	return rowMatchesFilter(popupRow{row.Path}, matchLeadCell, filter) ||
		rowMatchesFilter(popupRow{row.Section}, matchLeadCell, filter)
}

// settingsFilterView is the key list's filtered view: for each row the filter leaves, its index in
// rows, in order — an empty filter is the identity view. Only the view's offering is filled: the key
// list paints its own display rows (settingsDisplayRows, which interleaves section headings), and
// what this view is for is the arithmetic every filtering list shares — the re-seat, the walk and
// the accept target (pickerView).
func (m Model) settingsFilterView(rows []SettingRow) pickerView {
	filter := m.settings.filter.value()
	view := pickerView{offering: make([]int, 0, len(rows))}
	for i, row := range rows {
		if settingsRowMatches(row, filter) {
			view.offering = append(view.offering, i)
		}
	}
	return view
}

// settingsFilteredCursor is the key list's highlight restated as a cursor over its FILTERED view —
// the position of the selected row among the rows the filter leaves — with that view beside it, so
// the keys and the wheel walk only rows the human can see by the package's one cursor
// ([listCursor.key], [listCursor.wheel]). settingsSeatFiltered takes the walked position back.
func (m Model) settingsFilteredCursor(rows []SettingRow) (pickerView, listCursor) {
	view := m.settingsFilterView(rows)
	sel := m.settingsSelection(rows)
	return view, listCursor{selected: view.reseatPosition(sel, sel >= 0)}
}

// settingsSeatFiltered stores a cursor walked over view back as the full-slice index the pane keeps,
// and leaves the selection where it was when the view shows no row to stand on.
func (m *Model) settingsSeatFiltered(view pickerView, cursor listCursor) {
	if at, ok := view.offeringIndex(cursor.selected); ok {
		m.settings.selected = at
	}
}

// ----------------------------------------------------------------------------
// Rendering
// ----------------------------------------------------------------------------

// settingsDisplay is the pane's row list as the popup module takes it — the setting rows with their
// section headers and the spacers above them interleaved — what each of those rows IS to the painter
// (popupRowKind), and where the selected KEY landed among them. The three travel together because
// they are one composition: inserting a header shifts every row after it, so a selection index or a
// kind list derived separately would decorate the wrong row the moment a section opened above it.
type settingsDisplay struct {
	rows     []popupRow
	kinds    []popupRowKind // parallel to rows: which are section headers, which is being edited
	keys     []int          // parallel to rows: which SETTING row each one shows; −1 for a header or a spacer
	selected int            // index into rows of the selected key row; −1 when nothing is highlighted
}

// settingsDisplayRows composes the row list the pane paints: a blank spacer and a single-cell
// header row wherever the section changes, then one four-cell row per key the filter leaves
// (settingsRowMatches) — every key while it is empty. selected indexes rows, the full slice, and keys
// carries full-slice indices too, so a click maps back to the row it names whatever the filter
// hides. Rows arrive in the
// provider's order, which is the config template's order (ADR 0035), so the pane reads in the order
// the file does and a key added to the registry appears where it was added.
//
// Headers and spacers are rows the popup module paints and NOT rows the selection can land on. That
// is why the selection indexes the setting rows and this method reports where the highlighted one
// ended up: ↑/↓ walks keys, the labels scroll past with them, and no keypress can leave the ❯ on a
// label there is nothing to do with. The keys list says the same thing for every display row rather
// than for the selected one alone — which is what a POINTER needs, since a click can land on any row
// of the list and has to be told the ones that are labels (settingsPaint.rowAt, mouse.go).
//
// The spacer is what makes the sections read as sections (docs/layout/settings-screen-layout.md) —
// a header flush against the last key of the section above it divides nothing — and the FIRST
// header is the one that goes without: the blank the description region closes with (settingsBody)
// IS this pane's breathing row above its block, the one every other boxed pane spends
// popupSpec.rowPadAbove on, so the pane does not ask for that pad and a second blank here would open
// it on a two-line gap. The t16-settings-rows frame holds both — that one blank above the first
// header, and the one over the key legend (popupRowStyle.padBelow).
func (m Model) settingsDisplayRows(rows []SettingRow, selected int) settingsDisplay {
	if len(rows) == 0 {
		return settingsDisplay{rows: singleCellRows([]string{noSettingsRow}), selected: -1}
	}
	out := make([]popupRow, 0, len(rows)+len(rows)/2) // a header and a spacer every few keys, at a guess
	kinds := make([]popupRowKind, 0, cap(out))
	keys := make([]int, 0, cap(out))
	add := func(row popupRow, kind popupRowKind, key int) {
		out, kinds, keys = append(out, row), append(kinds, kind), append(keys, key)
	}
	display := -1
	section := ""
	filter := m.settings.filter.value()
	for i, row := range rows {
		// A row the filter does not leave is not painted, and its heading only with a row that is:
		// the heading change is read across the rows SHOWN, so a section with no match draws neither
		// its label nor the spacer above it.
		if !settingsRowMatches(row, filter) {
			continue
		}
		if row.Section != "" && row.Section != section {
			if len(out) > 0 {
				add(popupRow{""}, popupRowPlain, -1) // the spacer, blank in every column
			}
			section = row.Section
			add(popupRow{stripEscapes(row.Section)}, popupRowHeading, -1)
		}
		if i == selected {
			display = len(out)
		}
		cells, kind := m.settingRowCells(row), popupRowPlain
		// An open edit buffer replaces the SELECTED row's value cell, in place: the key stays where it
		// was in the list and in its column, so the human types into the row they chose rather than
		// into a prompt that has covered it (the /sessions rename idiom, one column narrower — a
		// setting's row is a key and a value, and it is the value being typed).
		if i == selected && m.settingsEditing(row) {
			if m.settings.kind == settingsValueBuffer {
				cells = m.settingBufferCells(row)
			}
			if m.settings.kind == settingsSaveTarget {
				cells[1] = stripEscapes(m.settingsPendingValue(row))
			}
			kind = popupRowEditing
		}
		add(cells, kind, i)
	}
	if len(out) == 0 {
		// The filter matched nothing: one faint, unselectable row says so in this pane's noun (ADR
		// 0053 amend-1014 rule 7), the listZeroMatchNote every filtering list paints.
		add(popupRow{fmt.Sprintf(listZeroMatchNote, settingsFilterNoun, stripEscapes(filter))}, popupRowPlain, -1)
	}
	return settingsDisplay{rows: out, kinds: kinds, keys: keys, selected: display}
}

// settingsFilterNoun is what the key list calls one of its rows when a filter matches none of them
// (listZeroMatchNote): `no setting matches "zzz"`.
const settingsFilterNoun = "setting"

// settingKeyAt is the SETTING row display row i shows, and whether it shows one at all: a section
// label and the spacer above it show none. It is the one read of the keys list, so a display index
// from anywhere — a mouse click, a test — cannot index it out of range.
func (d settingsDisplay) settingKeyAt(i int) (int, bool) {
	if i < 0 || i >= len(d.keys) || d.keys[i] < 0 {
		return 0, false
	}
	return d.keys[i], true
}

// settingsEditing reports whether the pane is EDITING the given row — the state the row is painted
// in the edit tone for (popupRowEditing, docs/layout/settings-screen-layout.md requirement 2). Every
// second step that holds ONE row counts, because for the human they are the same fact: the buffer,
// which is typed into on the row itself, the enum sub-list, which is answering about it, and the
// multi-line field, which is writing its value. The last two draw a pane of their own
// (renderSettingsEnum, renderSettingsText) rather than a list with one row lit, so what this reports
// there is the pane's STATE rather than a row currently on the screen — the predicate is about which
// row is being edited, not about which renderer is up.
//
// The step's own conditions are re-asked here ([settingsStep.editing]: settingsBufferable, the enum's
// vocabulary) for the reason the targets re-ask them: the rows are re-derived under an open step, and
// a row that can no longer hold the step it opened is not being edited whatever the pane's field
// still says. The armed reset edits nothing, and says so by having no arm.
func (m Model) settingsEditing(row SettingRow) bool {
	if step, ok := settingsSteps[m.settings.kind]; ok && step.editing != nil {
		return step.editing(m, row)
	}
	return false
}

// settingBufferCells is the row being typed into: the same four columns, with the FIELD where the
// value goes — its text with the caret drawn in at the position the next keystroke will land
// (lineEditor.textWithCaret). The value the key HOLDS is deliberately not shown beside it — the field
// opened seeded with it (settingsBufferSeed), so what is on the row is what will be written, and a
// second copy of the old value would only make the human wonder which one the ⏎ takes.
//
// The field's text is escape-stripped here like every other cell: it is keystrokes, and a paste is
// keystrokes too — a bracketed paste carrying an OSC 8 opener would otherwise reach the popup module,
// which strips nothing (doc.go). The caret glyph is added before the strip because it is this
// package's own and has nothing to strip.
func (m *Model) settingBufferCells(row SettingRow) popupRow {
	return popupRow{
		stripEscapes(row.Path),
		m.settingsEditText(),
		stripEscapes(settingsSourceMarker(m.settingsSourceOf(row))),
		stripEscapes(m.settingsNote(row)),
	}
}

// settingsEditText is what the edit row's value cell HOLDS: the field's text with the caret glyph
// drawn in where the next keystroke lands (lineEditor.textWithCaret), escape-stripped like every
// other cell handed the popup module (doc.go).
//
// It is a derivation of its own because the mouse reads it too: a click's column is turned into a
// rune offset by measuring these very cells, and the highlight measures them back the other way
// (mouse.go). One string for the painter and the pointer, so the glyph the human clicks on is the
// glyph the caret lands at.
func (m Model) settingsEditText() string {
	return stripEscapes(m.settings.editor.textWithCaret())
}

// settingsPaneHint is the legend at the pane's foot: one per step ([settingsStep.hint]), because the
// keys mean different things in each — and the armed reset's is the one that ASKS, which is what
// makes backspace safe to give a destructive act (settingsResetHint). The enum sub-list has its own
// renderer and its own hint, so its row of the table carries none.
//
// In the key list the legend is the SELECTED row's: the one row this pane never resets drops the key
// that would do nothing on it (settingsResetKind), and rows is passed rather than re-derived so the
// legend is about the row the frame is highlighting. It is then stated for the filter's state
// (settingsFilterLegend) — the second steps keep their own legends whatever the filter holds, because
// typing does not reach the filter inside one.
func (m Model) settingsPaneHint(rows []SettingRow) string {
	if step, ok := settingsSteps[m.settings.kind]; ok && step.hintOf != nil {
		return step.hintOf(m)
	}
	if step, ok := settingsSteps[m.settings.kind]; ok && step.hint != "" {
		return step.hint
	}
	hint := settingsHint
	row, ok := m.settingsSelectedRow(rows)
	switch {
	case ok && row.Kind == SettingRule && row.RuleState.adoptable():
		hint = settingsRuleHint
	case ok && row.Kind == SettingRule && !row.RuleState.removable():
		hint = settingsRuleBuiltInHint
	case ok && row.Kind == SettingRule:
		hint = settingsRuleInForceHint
	case ok && row.Kind == SettingProposal:
		hint = settingsProposalHintOf(row.RuleState)
	case ok && !settingsResetKind(row):
		hint = settingsNoResetHint
	}
	return settingsFilterLegend(hint, m.settings.filter.value(), len(m.settingsFilterView(rows).offering))
}

// settingsFilterLegend is the key list's legend for the filter's state: every filtering pane's
// composition (filterLegend — "type to filter" drops, "⌫ trim" stands before the esc entry, and at
// zero matches only the trim and the esc entry stay), plus the one move only this pane makes. Its
// legend names a backspace VERB — the reset, or an Allow rule's removal — and with text typed
// backspace trims instead, so the verb moves to delete (⌦), which arms it whatever the filter holds
// (settingsKey), and stands just after the trim that took its key:
//
//	type to filter · ↑/↓ select · ⏎ edit · ⌫ reset · esc close
//	↑/↓ select · ⏎ edit · ⌫ trim · ⌦ reset · esc close
//
// filterLegend keeps the verb ahead of the trim it inserts before the esc entry, so the verb is met
// first and re-seated behind the trim. At zero matches filterLegend has already dropped it: there is
// no row to reset.
func settingsFilterLegend(hint, filter string, matches int) string {
	legend := filterLegend(hint, filter, matches)
	if filter == "" {
		return legend
	}
	entries := strings.Split(legend, listLegendJoin)
	out := make([]string, 0, len(entries))
	moved := ""
	for _, entry := range entries {
		switch {
		case entry == listTrimEntry:
			out = append(out, entry)
			if moved != "" {
				out = append(out, moved)
			}
		case strings.HasPrefix(entry, settingsBackspaceLead):
			moved = settingsDeleteLead + strings.TrimPrefix(entry, settingsBackspaceLead)
		default:
			out = append(out, entry)
		}
	}
	return strings.Join(out, listLegendJoin)
}

// The leads of a legend entry naming backspace and delete (⌦): settingsFilterLegend moves the key
// list's backspace verb to delete once a filter is typed.
const (
	settingsBackspaceLead = "⌫ "
	settingsDeleteLead    = "⌦ "
)

// settingsProposalHintOf is a repo entry's key-list legend for where the entry stands: every answer
// still open to it, and nothing it has no use for.
func settingsProposalHintOf(state SettingRuleState) string {
	switch {
	case state.rejectable():
		return settingsProposalHint
	case state.adoptable():
		return settingsProposalRejectedHint
	}
	return settingsProposalAdoptedHint
}

// settingsResetArmedHint is the armed reset's legend: the removal's wording on an Allow rule's row,
// the rejection's on a repo entry's, the reset's on every other.
func (m Model) settingsResetArmedHint() string {
	row, ok := m.settingsSelectedRow(m.settingRows())
	switch {
	case ok && row.Kind == SettingRule:
		return settingsRuleRemoveArmHint
	case ok && row.Kind == SettingProposal:
		return settingsProposalRejectArmHint
	}
	return settingsResetHint
}

// settingRowCells is one key's row in the pane's fixed column schema — ["key", "value", "(global)",
// "· use /confine"] — so the values line up in one column however long the keys beside them
// run, the source marks in the next, and the last carries whatever else is true of the row. A tier
// a key does not state is an EMPTY cell, which still pads, so a key with no note cannot slide the
// note of the row under it sideways; a tier NO key states collapses away entirely (layoutPopupRow),
// which is what keeps rows reported without a source from paying for a marker column.
//
// The last cell is one column and not two on purpose: a row either cannot be written here (its
// pointer) or can and this pane wrote it (its marker) — never both — so one column says whichever is
// true and a config with no read-only rows and no edits pays for neither.
//
// Every cell is escape-stripped here, at the producer, as the popup module's contract requires
// (doc.go): a value is the CONFIG FILE's text — a server name, a present command the human typed —
// and a file on this machine is no more trusted than a model's reply. The mask, the structured
// summary and the pointer wording all arrived decided ([SettingRow]); nothing here
// reformats a value or rules on what may be edited.
//
// It and the per-row readers under it (settingRowCellsPending, settingsValueCell, settingsSourceOf,
// settingsNote, settingEditOf) take a POINTER receiver though none of them writes: they run once per
// row, several times a frame, and a value receiver copies the whole Model — over a hundred KB — at
// every one of those calls, which under -race was most of what a keypress in the key list cost.
func (m *Model) settingRowCells(row SettingRow) popupRow {
	return m.settingRowCellsPending(row, settingEdit{})
}

// settingRowCellsPending is that row as it will stand once a PENDING edit — one landed on the file
// but not yet journaled — is recorded: the row the edit names carries the marker settingsValueCell
// appends only after recordSettingEdit has run (settingsEditedValueCell), and every other row is
// exactly what settingRowCells paints today. A zero settingEdit names no row and changes nothing,
// which is how the ordinary painter calls it.
//
// It exists for the one caller that measures the columns BEFORE the journal has the edit —
// settingsNoteWidth, asked by an apply to size a note against the value column its own edit is about
// to widen by the marker's two cells. The record-after-apply ordering that forces this is deliberate
// and documented at [Model.settingsApplied]; measuring the pending row is what pays for it.
func (m *Model) settingRowCellsPending(row SettingRow, pending settingEdit) popupRow {
	value := m.settingsValueCell(row)
	if pending.path != "" && pending.path == row.Path {
		value = settingsEditedValueCell(row, pending)
	}
	return popupRow{
		stripEscapes(row.Path),
		stripEscapes(value),
		stripEscapes(settingsSourceMarker(m.settingsSourceOf(row))),
		stripEscapes(m.settingsNote(row)),
	}
}

// settingsValueCell is the value column: what the SESSION is running for this key. That is the value
// the provider resolved, until this pane changes it — every edit and every reset applies on the ⏎
// that persists it (ADR 0037 decision 1), so what this pane wrote IS what the session runs, while the
// provider still answers with the resolution this run started from. Such a row carries the marker for
// where its last edit came IN through — ` *` for this surface (settingsEditMarker), ` ~` for a save on
// disk (settingsWatchMarker).
//
// `mode` is the row where that reasoning inverts: the rung moves from OUTSIDE this pane too
// (Shift+Tab), so the journal is not the last word on it and the provider is — the host overlays the
// row from the live engine. The cell therefore shows the row's value whatever the journal holds, and
// the journal decides only whether the marker is on it.
func (m *Model) settingsValueCell(row SettingRow) string {
	edit, ok := m.settingEditOf(row.Path)
	if !ok {
		return row.Value
	}
	return settingsEditedValueCell(row, edit)
}

// settingsEditedValueCell is that cell for a row an edit has reached — journaled already, or (at an
// apply measuring the columns its edit is about to widen) about to be. It is split out because the
// marker is two cells the value column has to be measured WITH, and the only caller that has to
// measure them has no journal to read them from yet (settingRowCellsPending).
func settingsEditedValueCell(row SettingRow, edit settingEdit) string {
	marker := settingsEditMarker
	if edit.watched {
		marker = settingsWatchMarker
	}
	if row.Path == settingKeyMode {
		return row.Value + marker
	}
	return settingsEditedValue(row, edit) + marker
}

// settingsEditedValue is what an edited row shows in its value column: what this pane wrote, or —
// after a reset — the default the key went back to, which for a key that defaults to nothing is the
// word for nothing rather than a blank the marker would float after.
//
// A TEXT row keeps a summary of what was written rather than the prose itself, which is what its cell
// showed before the edit and all a row has room for — the count is re-derived here because the value
// the pane wrote is newer than the one the provider resolved (settingsTextSummary).
//
// A masked row keeps the MASK it arrived with: the pane persisted a secret it never held and has
// nothing to show for it ([SettingRow]), so the marker beside the mask is the whole of what such a
// row says about having been written. A RESET of it is not a secret at all — a removed line left
// nothing to keep quiet about — so it reads like every other emptied key.
func settingsEditedValue(row SettingRow, edit settingEdit) string {
	switch {
	case edit.reset && row.Default == "":
		return settingsUnsetValue
	case edit.reset:
		return row.Default
	case row.Kind == SettingText:
		return settingsTextSummary(edit.value)
	case row.Masked:
		return row.Value
	case edit.value == "":
		return settingsUnsetValue
	}
	return edit.value
}

// settingsTextSummary is how many lines a text value holds — the whole of what a ROW says about prose,
// since a row is one line and a system prompt is a page of them. It is the pane's own spelling of the
// summary the binary projects into [SettingRow.Value] (settingsrows.go), and it exists because the two
// are needed at different times: the projection answers from the resolution the run started with, and
// this answers for a value the pane wrote a moment ago, which no provider has heard about.
func settingsTextSummary(text string) string {
	value := strings.TrimSuffix(text, "\n")
	if value == "" {
		return ""
	}
	if n := strings.Count(value, "\n") + 1; n > 1 {
		return strconv.Itoa(n) + " lines"
	}
	return "1 line"
}

// settingsNote is the row's last cell: what became of this pane's own writes to the key, else where a
// key it will not write IS edited. In precedence order, because each one outranks what it replaces:
//
//   - a refused write — or a write that landed on a key whose live apply then failed — because the
//     human's last act on this row failed and nothing else about the row matters as much;
//   - the answer to an act that landed and changed nothing ("· already on macStudio"), which is the
//     only thing this row has to show for a keypress that moved neither the file nor the session
//     ([settingAnswer]) — and which the value cell, showing what it showed before, cannot say;
//   - the apply's own boundary note for an edit that landed at a boundary rather than at once
//     ("· applies at next clear"), which is the only deferral wording this surface has;
//   - on a row an environment variable or a flag supplies, that the source will win again at the
//     next start (ADR 0037 decision 4) — the edit itself DID apply, a pane edit outranking an override
//     for the running session — and after a global save under a project value, that the Project
//     config outranks it (ADR 0096; settingsOutranksNote). A save to the file that supplies the key
//     says nothing: it lands in the very file the next start reads;
//   - nothing at all for every other edit, because settingsValueCell already shows what was written
//     and its ` *` already says this session wrote it; and
//   - the read-only row's pointer, which is the registry's own fact and the only one of these a pane
//     that has written nothing ever paints.
//
// A masked key has no note of its own: the marker on its still-masked value cell is the whole of what
// a row says about a secret it persisted and does not hold (settingsEditedValue).
func (m *Model) settingsNote(row SettingRow) string {
	if m.settings.failure.path == row.Path && m.settings.failure.msg != "" {
		return m.th.glyphs.failure + " " + m.settings.failure.msg
	}
	if m.settings.answer.path == row.Path && m.settings.answer.msg != "" {
		return "· " + m.settings.answer.msg
	}
	edit, edited := m.settingEditOf(row.Path)
	switch {
	case edited && edit.note != "":
		return "· " + edit.note // applied, at a boundary this session will cross (ADR 0037 decision 3)
	case edited && settingsOutranksNote(row, edit) != "":
		return "· " + settingsOutranksNote(row, edit)
	case edited:
		return "" // applied live: the value cell and its marker say it
	case row.EditPointer != "":
		return "· " + row.EditPointer
	}
	return ""
}

// settingsNoteMarkerCells is what the lead settingsNote puts on every note it paints ("· ", "✗ ")
// costs the sentence after it — the same two cells whichever marker the note earned.
const settingsNoteMarkerCells = 2

// settingsNoteWidth is how many cells the key list leaves a note's TEXT at this terminal width: the
// pane's inner width, less the marker column every row is led by (popupRowIndent), less each tier
// before the note with the gutter after it (the key tier measured over the section headings too) — a tier no row fills collapses away and costs nothing
// (layoutPopupRow) — less the note's own marker, and less the overflow bar and the blank column
// before it (popupScrollbarGutter) while the list overflows with the bar on (popupScrollbarShown):
// the painter composes an overflowing block that much narrower, and a note sized against the full
// width would end in the ellipsis this width exists to avoid.
//
// Its caller is an apply choosing between a sentence and its first clause (settingsApplyLive): the
// painter elides an over-wide cell from the right, so a note the column cannot hold ends in an
// ellipsis rather than in a full stop, and the whole point of a note that says what a rung costs is
// that it finishes saying it.
//
// `pending` is that apply's own edit, which the journal does not have yet (settingsApplied records
// after it applies). The rows are measured as they will stand once it does — the edited row's value
// cell carrying the ` *` the apply is about to append (settingRowCellsPending) — because a column
// measured two cells narrow than it ends up hands the note two cells it does not have. It only bites
// where the marked row is the widest in the value column (popupColumnWidths), which is why 80 and 160
// columns never showed it. A zero settingEdit measures the rows exactly as they stand.
func (m Model) settingsNoteWidth(rows []SettingRow, pending settingEdit) int {
	cells := make([]popupRow, 0, len(rows))
	section := ""
	for _, row := range rows {
		// The section headings the painter interleaves (settingsDisplayRows) are one-cell rows in the
		// key column, so they widen it there too: a heading wider than every key under it would
		// otherwise hand the note cells the painter spends on the heading.
		if row.Section != "" && row.Section != section {
			section = row.Section
			cells = append(cells, popupRow{stripEscapes(row.Section)})
		}
		cells = append(cells, m.settingRowCellsPending(row, pending))
	}
	widths := popupColumnWidths(m.th, cells)
	row := popupInnerWidth(m.th, m.slotWidth()) - popupRowIndent
	spec, _, seated := m.settingsKeyListSpec(rows)
	if seated {
		row = m.settingsRowWidth(spec)
	}
	// The value column is measured as the painter lays it out: no wider than the other cells leave it
	// (settingsFitValueColumn), however long the widest value is.
	if len(widths) > settingsValueColumn {
		widths[settingsValueColumn] = min(widths[settingsValueColumn], settingsValueLimit(m.th, widths, row))
	}
	width := row - settingsNoteMarkerCells
	for i := 0; i+1 < len(widths); i++ {
		if widths[i] == 0 {
			continue
		}
		width -= widths[i] + m.th.measure.Width(popupGutter)
	}
	return width
}

// settingsSourceLabel names the source that outranks the global file for a row — "APOGEE_MODE",
// "--mode", "project config" — for the outranks note to point at. An override that carries no name
// for itself falls back to the kind of source it was, so the sentence still says something true
// rather than trailing off.
func settingsSourceLabel(row SettingRow) string {
	switch {
	case row.SourceName != "":
		return row.SourceName
	case row.Source == SettingFromProject:
		return "project config"
	default:
		return "the " + string(row.Source)
	}
}

// settingsBody is the pane's DESCRIPTION HEADER: the "Description:" label, what the SELECTED key is
// for ([SettingRow.Desc]) beside it, and one blank line closing the region off from the key list
// under it (docs/layout/settings-screen-layout.md). It is the difference between a list of key names
// and a list the human can act on — a registry description is where a key says what setting it
// actually changes, and the pane has one row's worth of room to say it in.
//
// The region is a FIXED height (ADR 0037 decision 9) — settingsDescLines lines of description
// whatever the description measures, plus the blank — and that is the whole point of composing it
// here rather than handing the module a string to wrap: the header of a one-line description pads
// out to the same height as the header of a three-line one, so walking the list with ↑/↓ moves the
// highlight and nothing else. A list that re-flowed under every keypress would be a list nobody can
// read down.
//
// The overflow is an ELLIPSIS on the last line rather than the module's "… (+N more lines)" marker:
// the marker is honest about a body block whose tail the human may want, and a caption on the row
// under the cursor is not that — it would spend one of the two lines saying that there was a third.
// Truncation is in the painter's own measure (truncateToWidth, ADR 0030).
//
// With no row to show there is no header at all: the pane is then showing its own empty-list row
// (noSettingsRow), and a label over nothing would describe nothing. A filter that matches nothing is
// the one exception — the region stays, blank, over the zero-match row.
func (m Model) settingsBody(rows []SettingRow) string {
	sel := m.settingsSelection(rows)
	if sel < 0 && (len(rows) == 0 || m.settings.filter.value() == "") {
		return ""
	}
	// A filter that matched nothing leaves no row to describe, but the region STAYS, blank: it is
	// where the header sits on the frame before and after, so a keystroke that empties the list and
	// the one that trims it back move neither the header nor the title above it.
	var lines []string
	if sel >= 0 {
		inner := popupInnerWidth(m.th, m.slotWidth())
		lead := settingsDescLabel + " " + stripEscapes(rows[sel].Desc)
		lines = wrapText(m.th, strings.TrimRight(lead, " "), inner)
		if len(lines) > settingsDescLines {
			// What did not fit is folded back onto the last line the region has and elided there, so
			// the cut is stated where the text stops rather than by a line the region has not got.
			rest := strings.Join(lines[settingsDescLines-1:], " ")
			lines = append(lines[:settingsDescLines-1], truncateToWidth(m.th, rest, inner))
		}
	}
	for len(lines) < settingsDescLines {
		lines = append(lines, "")
	}
	// The blank line is the region's own: it is what sets the header off the list rather than
	// something the first section header has to pay for a second time (settingsDisplayRows).
	return strings.Join(append(lines, ""), "\n")
}

// renderSettings paints the open pane through the shared popup module: a titled, bordered pane
// spanning the transcript slot's width (slotWidth: the window's, flush with the input box below,
// unless the side panel's column stands beside it), the selected key's description as its header,
// the key rows under their spaced section labels, and the key legend. It returns "" when the pane is
// closed or when the frame cannot seat it, so View treats it exactly like the picker's slot.
//
// The row window is the SCREEN's to grant and there is no taste cap above it: this pane asks for
// every row it has and popupBudget answers with what the frame allotted it, which for this pane is
// the whole transcript budget (frameRowPlan). That is the one thing that differs from the picker's
// eight-row window — the browser and the picker cap themselves because they crowd a conversation
// they are read BESIDE, and this pane is read INSTEAD of one.
//
// A second step that paints for itself is asked FIRST, through its row of [settingsSteps]
// ([settingsStep.paint]): its target is re-derived with the rows of this frame, so a step whose row
// is gone paints the key list it fell back to rather than a menu about nothing — the same predicate
// the key router falls back on (settingsKey). A step with no paint arm is drawn as the key list with
// its selected row substituted (settingsEditing), and so falls through here.
func (m Model) renderSettings() string {
	if !m.settings.open {
		return ""
	}
	rows := m.settingRows()
	if step, ok := settingsSteps[m.settings.kind]; ok && step.paint != nil {
		if row, ok := step.target(m, rows); ok {
			return step.paint(m, row, rows)
		}
	}
	spec, display, ok := m.settingsKeyListSpec(rows)
	if !ok {
		return "" // the frame cannot seat this pane (settingsGiveWayNote says so on the status line)
	}
	view, place := renderPopupPlaced(m.th, spec, m.slotWidth())
	// The drag-selection is overlaid on the COMPOSED pane, the highlightInput idiom: the module takes
	// plain cells and styles rows whole (doc.go), so a shaded run cannot be handed to it as a cell.
	return m.highlightSettingsField(view, m.settingsFieldGeometry(place, &display, 0))
}

// settingsHeight is the rows renderSettings paints the pane in, answered without painting it
// (popupHeight): the same branch — a step that paints for itself asks its row's height arm, the key
// list its own spec — and 0 wherever renderSettings returns "". The drag-selection overlays shade
// cells of lines already composed, so they cost no row and are not asked. It is the pane's height
// query for the frame's transcript clamp ([Model.transcriptRows]).
func (m Model) settingsHeight() int {
	if !m.settings.open {
		return 0
	}
	rows := m.settingRows()
	if step, ok := settingsSteps[m.settings.kind]; ok && step.paint != nil {
		if row, ok := step.target(m, rows); ok {
			return step.height(m, row, rows)
		}
	}
	spec, _, ok := m.settingsKeyListSpec(rows)
	if !ok {
		return 0
	}
	return popupHeight(m.th, spec, m.slotWidth())
}

// settingsKeyListSpec composes the key list's [popupSpec] for THIS frame — the display rows, the
// description header and the row budget the frame granted the pane — with the display list it was
// built from. ok is false when the frame cannot seat the pane at all.
//
// It is a step of its own because the painter is not the composition's only reader: the MOUSE maps a
// click back through the very rows, the very header height and the very window that were drawn
// (settingsPaint, mouse.go). Composing once and spending the same numbers twice is what keeps a click
// naming the row under the pointer — a second derivation drifts the first time a description wraps to
// a different number of lines than it assumed.
func (m Model) settingsKeyListSpec(rows []SettingRow) (popupSpec, settingsDisplay, bool) {
	display := m.settingsDisplayRows(rows, m.settingsSelection(rows))
	body := m.settingsBody(rows)
	hint := m.settingsPaneHint(rows)
	// The blank over the key legend (popupRowStyle.padBelow) is BOOKED here, in the same arithmetic
	// that asks the frame for the rows: what popupBudget takes and returns is LINES, so a pane asking
	// for its rows alone would draw the blank out of the list's own window and show one key fewer than
	// it has room for (renderList books its pads the same way). The pane asks for no blank ABOVE its
	// block — the description region closes with one of its own (settingsBody) and a second would open
	// the list on a two-line gap (settingsDisplayRows).
	pad := popupRowPadLines(false, hint != "")
	// The body's own claim is its real height — the fixed description region and the blank under it
	// (settingsBody), or none when no row is highlighted — rather than a taste, exactly as the ask
	// prompt states its question's (popupFloor). Stating it is what seats the header ahead of the
	// list on every window the pane is drawn in: the claim comes off the top of the grant, bounded
	// only by the one line the rows keep for the row the window is anchored on, so it is the LIST
	// that scrolls and never the header that goes.
	maxBody, maxRows, seated := m.popupBudget(paneSettings, len(display.rows)+pad, len(display.rows)+pad,
		popupChrome, popupFloor{body: popupBodyLineCount(m.th, body, m.slotWidth())})
	if !seated {
		return popupSpec{}, settingsDisplay{}, false
	}
	// The filter rides the title row (overlayFilterTail), so typing claims no row: with its caret
	// while browsing, where the next key types into it, and as text alone while a step drawn over
	// this list — the value buffer, the armed reset, the save target — takes the keys instead. The
	// two steps that paint for themselves (the enum sub-list, the text editor) replace the list it
	// narrows and carry no tail.
	spec := popupSpec{
		title:       settingsTitle,
		titleTail:   overlayFilterTail(m.settings.filter, m.settings.kind == settingsKeyList),
		body:        body,
		bodyLead:    settingsDescLabel,
		maxBodyRows: maxBody,
		rows:        display.rows,
		rowKinds:    display.kinds,
		rowStyle:    popupRowStyle{padBelow: true},
		selected:    display.selected,
		hint:        hint,
		maxRows:     maxRows,
		scrollbar:   m.popupScrollbarOn(),
	}
	m.settingsFitValueColumn(rows, display, m.settingsRowWidth(spec))
	return spec, display, true
}

// settingsValueFloorCells is the narrowest the value column gives way to (settingsValueLimit): room
// for every word a vocabulary row holds (`allow-edits`, `ask-before`) and a summary such as
// `auto (session server)` whole, so a terminal too narrow for the row's every cell still reads the
// values before it reads the marks after them.
const settingsValueFloorCells = 24

// settingsRowWidth is how many cells a key-list row may compose to before the painter elides it: the
// pane's inner width, less the marker column every row is led by (popupRowIndent), and less the
// overflow bar and the blank column before it (popupScrollbarGutter) while the list overflows with
// the bar on (popupScrollbarShown). The rows never wrap, so whether the bar is up does not depend on
// what their cells say, and the spec can be asked before its value cells are fitted.
func (m Model) settingsRowWidth(spec popupSpec) int {
	inner := popupInnerWidth(m.th, m.slotWidth())
	width := inner - popupRowIndent
	if popupScrollbarShown(m.th, spec, inner) {
		width -= popupScrollbarGutter
	}
	return width
}

// settingsValueLimit is how wide the value column may be laid out in a row of the given width: what
// the other columns, measured whole (popupColumnWidths), and the gutters between the drawn columns
// leave it — never less than settingsValueFloorCells. The value column is the ELASTIC one because
// the cells after it are short and fixed — the source mark, and the note or pointer, which names
// where a row is edited (`⏎ opens $EDITOR`, `use /confine`) and is no use with its tail cut off —
// while a value can be as long as a config file makes it: a default such as
// `ui.side-panel.sections:` grew past the room a 140-column pane left, and the value column it
// widened took the pointers' tails with it.
func settingsValueLimit(th theme, widths []int, width int) int {
	used, drawn := 0, 0
	for i, w := range widths {
		if i == settingsValueColumn || w == 0 {
			continue // the value column is what is being sized; an empty tier collapses (layoutPopupRow)
		}
		used += w
		drawn++
	}
	// The value column and `drawn` others make drawn+1 columns, joined by `drawn` gutters.
	return max(width-used-drawn*th.measure.Width(popupGutter), settingsValueFloorCells)
}

// settingsFitValueColumn clips, in place, every value cell of the display rows wider than the value
// column may be (settingsValueLimit), so the source mark and the note after it are painted whole on
// every row a row of this width can hold them on. A clipped value loses its TAIL to an ellipsis in
// the painter's own measure (settingsClipValue) — the value is recognised from its start, and the
// row's own edit field and the description header show it whole.
//
// The row being edited is left as it stands: its value cell is the edit field (settingBufferCells)
// or the value a save is asking about, and the human typing into it or answering about it must see
// what they are writing, caret and all.
func (m *Model) settingsFitValueColumn(rows []SettingRow, display settingsDisplay, width int) {
	widths := popupColumnWidths(m.th, display.rows)
	if len(widths) <= settingsValueColumn {
		return
	}
	limit := settingsValueLimit(m.th, widths, width)
	if widths[settingsValueColumn] <= limit {
		return
	}
	for i, cells := range display.rows {
		key, ok := display.settingKeyAt(i)
		if !ok || len(cells) <= settingsValueColumn || display.kinds[i] == popupRowEditing {
			continue
		}
		cells[settingsValueColumn] = m.settingsClipValue(rows[key], cells[settingsValueColumn], limit)
	}
}

// settingsClipValue is a value cell cut to the given width, its tail going to the ellipsis
// (truncateToWidth). The ` *` or ` ~` an edit appended (settingsEditedValueCell) is not tail: it is
// the row's answer to "did this session change it", so it is kept, and the value before it gives up
// its cells instead.
func (m *Model) settingsClipValue(row SettingRow, cell string, width int) string {
	if m.th.measure.Width(cell) <= width {
		return cell
	}
	marker := ""
	if edit, ok := m.settingEditOf(row.Path); ok {
		marker = settingsEditMarker
		if edit.watched {
			marker = settingsWatchMarker
		}
	}
	value := strings.TrimSuffix(cell, marker)
	return truncateToWidth(m.th, value, width-m.th.measure.Width(marker)) + marker
}

// renderSettingsText paints the multi-line field a text key's prose is written in — the pane's third
// renderer, and the one that replaces the key LIST rather than one row of it. The frame around it does
// not move: the same border, the same title, and the same description header naming the key being
// written (settingsBody, which reads the SELECTED row and is therefore already about this key), so
// what changes between the list and the field is only what is inside the box.
//
// The field is painted as ROWS because that is what the popup module takes — plain, escape-free cells
// it styles whole (doc.go) — one row per line of the value, every one of them in the edit tone
// (popupRowEditing) so the block reads as the field it is. The caret is a GLYPH inside the line it
// stands on, for the reason it is one on a value row (settingsCaret): a popup row has no seat for the
// terminal's own cursor.
//
// Two things the list does not ask for, both because this is a field and not a list. The rows WRAP
// (popupSpec.wrapRows) — a prompt line longer than the pane must arrive whole, where a key row is
// recognised from its start and can afford the ellipsis — and the selection follows the CARET's line,
// which is what keeps the line being typed inside the scroll window on a prompt longer than the pane
// (popupRowWindow re-derives around it every frame).
func (m Model) renderSettingsText(rows []SettingRow) string {
	spec, ok := m.settingsTextSpec(rows)
	if !ok {
		return "" // the frame cannot seat this pane (settingsGiveWayNote says so on the status line)
	}
	view, place := renderPopupPlaced(m.th, spec, m.slotWidth())
	// The drag-selection is overlaid on the COMPOSED field, the key list's own idiom one state along:
	// the module takes plain cells and styles rows whole (doc.go), so a shaded run cannot be handed to
	// it as a cell.
	return m.highlightSettingsField(view, m.settingsFieldGeometry(place, nil, 0))
}

// settingsTextHeight is the rows renderSettingsText paints the field in, answered without painting it
// (popupHeight); 0 where the frame cannot seat it.
func (m Model) settingsTextHeight(rows []SettingRow) int {
	spec, ok := m.settingsTextSpec(rows)
	if !ok {
		return 0
	}
	return popupHeight(m.th, spec, m.slotWidth())
}

// settingsTextLines is the field as the pane PAINTS it: one string per LINE of the value, the caret
// drawn in as a glyph where the next keystroke lands ([lineEditor.textWithCaret]) and every line
// escape-stripped like any other cell handed the popup module (doc.go).
//
// It is a derivation of its own for settingsEditText's reason one state along: the MOUSE reads these
// very strings — a click's column is turned into a rune offset by measuring them, and the highlight
// measures them back the other way (mouse.go) — so the glyph the human clicks on is the glyph the
// caret lands at.
func (m Model) settingsTextLines() []string {
	lines := strings.Split(m.settings.editor.textWithCaret(), "\n")
	for i, line := range lines {
		lines[i] = stripEscapes(line)
	}
	return lines
}

// settingsTextSpec composes the multi-line field's [popupSpec] for THIS frame. It is a step of its own
// for settingsKeyListSpec's reason: the painter is not the composition's only reader, since a click
// maps back through the very rows, the very wrap and the very window that were drawn (settingsFieldPaint,
// mouse.go). ok is false when the frame cannot seat the pane at all.
func (m Model) settingsTextSpec(rows []SettingRow) (popupSpec, bool) {
	lines := m.settingsTextLines()
	text := make([]popupRow, 0, len(lines))
	kinds := make([]popupRowKind, 0, len(lines))
	for _, line := range lines {
		text = append(text, popupRow{line})
		kinds = append(kinds, popupRowEditing)
	}
	body := m.settingsBody(rows)
	// The claim is in painted LINES, and a wrapping row costs more than one — so it is measured with
	// the painter's own composition rather than counted off the value, which would ask for too few the
	// moment a line wrapped and hide the tail of a prompt the pane had room for.
	claim := popupRowBlockLines(popupRowHeights(popupRowBlocks(m.th, text, true, popupInnerWidth(m.th, m.slotWidth()))), 0, 0)
	hint := m.settingsPaneHint(rows)
	// The blank over the key legend, booked into the claim in LINES for the reason the key list books
	// it (settingsKeyListSpec) — the field breathes above its legend exactly as the list does, and no
	// blank above the block, the description region having closed with one.
	pad := popupRowPadLines(false, hint != "")
	maxBody, maxRows, seated := m.popupBudget(paneSettings, claim+pad, claim+pad, popupChrome,
		popupFloor{body: popupBodyLineCount(m.th, body, m.slotWidth())})
	if !seated {
		return popupSpec{}, false
	}
	return popupSpec{
		title:       settingsTitle,
		body:        body,
		bodyLead:    settingsDescLabel,
		maxBodyRows: maxBody,
		rows:        text,
		rowKinds:    kinds,
		rowStyle:    popupRowStyle{padBelow: true},
		wrapRows:    true,
		selected:    clampInt(m.settings.editor.caretLine(), 0, len(text)-1),
		hint:        hint,
		maxRows:     maxRows,
		scrollbar:   m.popupScrollbarOn(),
	}, true
}

// settingsSubListContent is a second-step sub-list in the pane the key list was read in; the enum
// vocabulary (renderSettingsEnum) is the one content it draws today. Everything that makes it that
// surface is stated once here: the pane it claims, the title over it, the body naming the key being
// answered (settingsEnumPrompt, because the list where the human read that name is what this
// replaced), the MENU shape (listContent.menuRows — choices a human takes in at once, not a scrolled
// offering), the window left to the row plan, and the highlight the sub-list's shared cursor clamps.
//
// What a content brings is its ROWS, its LEGEND and its CHOICE COUNT — the parts that are its own
// rather than the surface's — so those are the only three parameters.
//
// choices is what the shared cursor is clamped against, and it is the count of things a ⏎ could TAKE
// rather than the count of rows painted. The two are the same number for every list of choices, and
// they part company wherever a content paints PROSE — a row saying there is nothing to choose is not
// a row to highlight (listContent.selected's own convention, and [listCursor.highlight] answers −1
// for it by itself). Passing the choice count keeps that fact where the pane knows it rather than
// making this painter guess from the rows it was handed.
//
// It answers with the list surface's CONTENT rather than a paint, because the pane has two readers of
// it: the paint (renderSettingsEnum, through renderList) and the pane's height query
// ([Model.settingsHeight], through listHeight).
func (m Model) settingsSubListContent(row SettingRow, values []popupRow, hint string, choices int) listContent {
	return listContent{
		pane:     paneSettings,
		title:    settingsTitle,
		body:     truncateToWidth(m.th, stripEscapes(settingsEnumPrompt(row)), popupInnerWidth(m.th, m.slotWidth())),
		hint:     hint,
		rowCap:   len(values), // the whole content is the taste; popupBudget answers with the frame's
		rows:     values,
		menuRows: true,
		selected: m.settings.sub.highlight(choices),
	}
}

// renderSettingsEnum paints the value sub-list — the second step of an enum edit — in the SAME pane,
// as a MENU rather than as a list (settingsSubListContent): four values a human is choosing between,
// all of them on the screen at once, which is the approval prompt's shape and not the picker's
// scrolled offering. The pane it replaces is still the one the frame allocated, so nothing about the
// frame moves between the two steps except what is inside the border.
//
// It is SHORTER than the key list it replaced — a vocabulary is a handful of rows — and the rows it
// does not use go back to the transcript for as long as the question is open. That is the row plan
// working as written (frameRowPlan grants the pane the budget; the pane takes what it needs): the
// full-height rule is what /settings claims when it lists every key, not a height it holds empty.
//
// The body names the key being set and what it is for, because the list behind it — where the human
// read the key's name — is the thing this pane just replaced. The value the key already holds carries a
// "(current)" cell of its own, so the question can be answered without remembering the answer to it —
// and that cell is the whole of what this content brings to the shared painter.
func (m Model) renderSettingsEnum(row SettingRow) string {
	return m.renderList(m.settingsEnumContent(row))
}

// settingsEnumContent is the value sub-list renderSettingsEnum paints, as the list surface's content —
// the one composition that paint and the pane's height query ([Model.settingsHeight]) both read.
func (m Model) settingsEnumContent(row SettingRow) listContent {
	current := m.settingsCurrentValue(row)
	vocabulary := m.settingsVocabulary(row)
	width := m.settingsEnumCellWidth(row, vocabulary)
	values := make([]popupRow, 0, len(vocabulary))
	for _, value := range vocabulary {
		cell := m.settingsEnumValueCell(row, value)
		switch {
		case value == current && cell != "":
			cell = settingsEnumCurrentCell(m.th, cell, width)
		case value == current:
			cell = settingsEnumCurrentMarker
		}
		values = append(values, popupRow{stripEscapes(value), cell})
	}
	return m.settingsSubListContent(row, values, settingsEnumHint, len(values))
}

// settingsEnumValueCell is what the sub-list's right-hand column says about ONE value BEFORE the
// "(current)" marker joins it — nothing for a plain vocabulary, where the marker is the whole of the
// column.
//
// The `mode` row's `auto` is the exception: it carries the blast radius of the rung it offers
// (autoBlastRadiusLine, the same sentence /confine paints), so what an escalation costs is on the
// screen while the question is still open and not only in the note that follows the ⏎.
func (m Model) settingsEnumValueCell(row SettingRow, value string) string {
	if row.Path == settingKeyMode && domain.Mode(value) == domain.ModeAuto {
		return autoBlastRadiusLine(m.opts.Confinement, m.eng.ConfineToWorkspace())
	}
	return ""
}

// settingsEnumCurrentMarker is what the sub-list says about the value the key already holds — the one
// cell the enum content brings to the shared painter (renderSettingsEnum).
const settingsEnumCurrentMarker = "(current)"

// settingsEnumCurrentCell composes that marker with a value that ALREADY had something to say
// (settingsEnumValueCell: `mode`'s auto rung, and nothing else today).
//
// THE THRESHOLD: the marker follows the sentence — the reading order a human takes, "this is what the
// rung does, and it is the one you are on" — for as long as both fit the column
// (settingsEnumCellWidth). Past that width it LEADS instead, because the painter elides a row from
// the RIGHT (truncateToWidth, popup.go) and a trailing marker is the half that goes: an 80-column
// terminal painted "…without asking, fenced to the (curren…", which is a row that no longer answers
// which value the pane is holding. The sentence is the half that can afford the ellipsis — it is a
// description, and the marker is the answer to the question the sub-list is asking.
func settingsEnumCurrentCell(th theme, cell string, width int) string {
	if composed := cell + " " + settingsEnumCurrentMarker; th.measure.Width(composed) <= width {
		return composed
	}
	return settingsEnumCurrentMarker + " " + cell
}

// settingsEnumCellWidth is how many cells the sub-list leaves a value's right-hand cell at this
// terminal width: the pane's inner width, less the marker column every row is led by
// (popupRowIndent) and the value column with the gutter after it — the value column being as wide as
// the widest word in the vocabulary, which is what the painter will measure it at
// (popupColumnWidths) — and less the overflow bar and the blank column before it
// (popupScrollbarGutter) on a window too short for the whole vocabulary with the bar on.
//
// It is computed here rather than read back from the painter because the composition happens first:
// the cell has to know its budget while it is still two strings that can be ordered either way
// round, and by the time the painter has a line to truncate the ordering is already spent. Whether
// the sub-list overflows is asked of the same content with the value cells left out: its rows never
// wrap (listContent.menuRows), so what a row costs in lines does not depend on what its cell says.
func (m Model) settingsEnumCellWidth(row SettingRow, vocabulary []string) int {
	value := 0
	probe := make([]popupRow, 0, len(vocabulary))
	for _, v := range vocabulary {
		value = max(value, m.th.measure.Width(stripEscapes(v)))
		probe = append(probe, popupRow{stripEscapes(v)})
	}
	inner := popupInnerWidth(m.th, m.slotWidth())
	width := inner - popupRowIndent - value - m.th.measure.Width(popupGutter)
	content := m.settingsSubListContent(row, probe, settingsEnumHint, len(probe))
	if spec, seated := m.listSpec(content); seated && popupScrollbarShown(m.th, spec, inner) {
		width -= popupScrollbarGutter
	}
	return width
}

// settingsEnumPrompt is the sub-list's one-line question: the key, then what it is for. Two facts on
// one line because that is the whole budget a pane body is kept (settingsBody) — and the key's name
// first, because it is the one the human needs in order to know what they are answering.
func settingsEnumPrompt(row SettingRow) string {
	if row.Desc == "" {
		return row.Path
	}
	return row.Path + " — " + row.Desc
}

// settingsGiveWayNote is what the status line says for a settings pane the frame could not seat —
// under thirteen rows (twelve under a one-row footer), or under a window a long draft has taken the
// last of. It is the licence layout.md gives every surface that disappears (the band's "N queued"
// is the other), and here it carries the ONE fact the human cannot do without: the pane is open, it
// is claiming every key but the frame chords, and esc is the way out. Without it a short terminal
// would answer /settings with a frame that looked idle and a keyboard that did nothing.
const settingsGiveWayNote = "settings — esc close"

// settingsGiveWayPhrase is that note when it is owed and "" otherwise — the string statusLeft puts
// in the slot an idle frame otherwise leaves empty.
func (m Model) settingsGiveWayPhrase() string {
	if !m.settings.open || m.settingsSeated() {
		return ""
	}
	return m.th.statusBar.Render(settingsGiveWayNote)
}

// settingsSeated reports whether the frame's allocation leaves room to draw the pane at all. It asks
// popupBudget — the same seam renderSettings asks — with no rows, because "seated" turns on the
// pane's CHROME against its grant and never on how many rows it holds: one derivation, two callers,
// so the status line can never claim a give-way the pane did not take (or stay silent about one it
// did).
func (m Model) settingsSeated() bool {
	_, _, seated := m.popupBudget(paneSettings, 0, 0, popupChrome, popupFloor{})
	return seated
}
