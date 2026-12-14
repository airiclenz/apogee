// Package tui is the Bubble Tea terminal UI: a thin renderer over the agent's
// typed Events that supplies the Approval delegate. It holds no agent logic — it
// only renders Events and sends user input (broad plan §4; phase-2 detail plan §1).
//
// It depends on the engine only through the narrow [Engine] interface and on the
// public types through internal/domain; it never imports the root module path, so the
// ADR-0010 invariant "internal/* never imports root" holds (phase-2 detail plan §3 C5).
//
// Phase 2 build order: P2.0 landed the seam boundary (the [Engine] interface, [Options],
// and the [Run] entry point). P2.1 landed the concurrency seam — the worker-goroutine
// engine driver ([startExchange]/[driveExchange]), the Event→Msg bridge ([teaSink]), and
// the approval rendezvous ([uiApprover]), all late-bound to the running program through
// the [Bridge] (phase-2 detail plan §3 C1–C5; ADR 0011) and proven under -race against a
// stub program. P2.2 lands the Bubble Tea skeleton that drives them: the [Model] with its
// four-state machine, the input box, the transcript viewport, and the status line, with
// [Run] now building the [tea.Program] and binding the [Bridge] to it. The Charm v2 stack
// (bubbletea/bubbles/lipgloss, all on the charm.land path) is taken over the v1 fallback.
// The rich event fold (P2.3) and the Approval UI keys (P2.4) build on this skeleton.
//
// P2.7 (the pre-Phase-3 TUI presentation pass) reshapes the look to layout.md and splits the
// rendering into reusable seams the Phase-3 tool fan-out and sub-agent work extend rather than
// rework: [theme] holds the palette, glyphs, and styles; toolview.go turns a tool call+result
// into a compact [toolView], keyed by an OPEN, name-keyed registry of presentation vocabulary
// (each later tool adds one entry; where a card's facts come from is the tool-summary paragraph
// below); render.go is the line-oriented renderer (the full-width user block, ✦ assistant/tool
// headers, ┝/┕ tool-detail branches, depth indenting, and the [userBlock] ranges the sticky
// header rides on so the owning prompt sticks to the top while a reply streams; its
// [transcript.tailView] lays only the blocks a tail-following window needs — a partial paint — and
// hands the prompt owning the top row to the sticky header on its own; paintdrain.go then draws the
// blocks above that tail into the paint cache a fixed chunk per message, [paintDrainMsg], and ends
// the chain in the full paint, [Model.completePaint], which finds them all cached; while the paint
// is partial the transcript's scroll bar sizes and places its thumb against an estimated total — the
// rows laid plus the tail paint's estimate of the rows above them, scaled from the average rows per
// laid block — and against the exact counts once the paint is complete, [Model.renderScrollbar]). The
// transcript now groups a tool call with its result by ToolCall ID, the input box is a rounded,
// auto-growing black field, and the chrome is a braille status line plus a footer bar — seven plain
// segments in reading order (host alias ✦ model ✦ effort ✦ workdir, the workspace's git state —
// `<branch> NΔ N↓ N↑`, [gitFooterSpans] — while a snapshot is held, the session's spend once a
// call was priced, plus an `✦ offline` marker while the upstream is unreachable), then the mode
// behind its own symbol ("◐ ask before", [modeMarker]) — the workspace written with the home
// directory as `~`, [workdirDisplay], resolved once as the session view's binding is seated
// ([viewBinding]). The row is composed TO the
// window by ONE priority fit ([footerFit], footerfit.go): the workdir and then the branch
// middle-elide before anything drops ([elidePath], [elideMiddle]), then the spend is given up, then the
// git segment, then the effort word, then the workdir, then the host, while the model, the offline
// marker and the mode marker are what the row never gives up — the model truncating before it
// goes, and the marker dropping only where it cannot seat whole. The live token gauge (reserved at P2.7) is now
// wired: the post-v1 track folds each top-level UsageEvent's total into the status-line
// context-fill gauge, measured against the discovered context window ([Model.contextGauge] /
// [Model.statusRight]) — which is why the window is stated THERE and no longer in the footer, since
// the gauge is the one place the number moves. The red/green diff detail reserved there has its
// producer: the Phase-3 view_diff tool (diffBody).
//
// P3.14 turns the Depth-tolerating renderer into a Depth-rendering one: a sub-agent (Depth > 0)
// run is framed as a vertical-ruled sub-section — each line carries one "│ " rail gutter per
// nesting level ([railLines]). The framing lives entirely in render.go (the value-copied Model holds
// no new state — the run boundary is derived from each entry's depth inside
// [transcript.renderView]), so the flat Depth==0 transcript renders byte-for-byte as before
// (ADR 0011 still holds — render only).
// The frame is CONTINUOUS across the one blank row layout.md puts between blocks (or the prompt
// block's ▄/▀ half row standing in for it, railed with its block): that separator is itself railed, at the JOIN — the min — of the depths of the two blocks it sits between
// ([railJoin], fed by a per-appended-block depth rather than the loop's per-entry one, since a block
// ending on an OPEN delegation reports the depth of the span that follows it). The min rule is the
// whole run-boundary logic: inside a run every join is ≥ 1 so the rail never breaks, a climb-out
// keeps only the rails both sides reach, and two consecutive sub_agent calls are never joined,
// because the second call's own tool-call block sits at the PARENT's depth — the join dips there and
// the first run's frame ends before the second opens one. The one separator that is not a spacer is
// the join climbing out of an expanded group member's span INTO the next row of that member's list:
// there it is the single ┊ closing the span. Every other climb-out keeps its spacer, because the
// spec draws the closer only where another grouped sub-agent follows the expanded one — a group's
// last member, the one member of a group of one included, closes against nothing and so shows none
// (docs/layout/tool-layout.md, "Grouped Sub-agents"); the rule is [railJoin]'s and stands. No
// DELEGATION opens such a span in place since ADR 0063, but a grouped SKILL fetch does — it expands
// INLINE, over a body the rail runs down — so the seam is drawn where the next row of that group
// follows the open member. Nothing announces a DESCENT,
// and nothing draws one either: a delegation's span is elided whole in the conversation and painted
// in its RUN VIEW, where [transcript.paintRoot] rebases every row to the top level and the rail
// goes with it. The whole frame —
// rail, corner and closer alike — is one style role (theme's subRail) in the tool-header gold (the
// scheme's `tool-header` role), coherent with the gold ✦ tool markers; the arm and tee reaching
// across to the delegation's branch stay in that row's own detail tone ([paintRowMarker]). A run's stretch stays CONTIGUOUS however its events
// arrive: a concurrent fan-out interleaves N children's events at one depth, and each entry is
// placed at the end of the run its run id names ([transcript.place], ADR 0039 — the spawning call id
// only for a record from before run ids, since call ids can collide) instead of
// at the end of the list — so every rule here reads adjacency off the entries exactly as it did
// while delegation was serial. A HOST note — a `· cancelled` line, a Firing block, anything the
// program says to the human rather than the conversation ([isHostNote]) — is worded at whatever
// moment it happens, which is routinely the middle of somebody's run, so it lands at the tail and
// the run's remaining entries slide in FRONT of it ([transcript.tailBeforeHostNotes]): the note
// keeps its depth-0 unrailed block and stands after the stretch it interrupted, and neither a run's
// span nor a fan-out group's adjacency is ever cut by one. That whole frame is what a COLLAPSED run elides: by
// default a sub_agent call block and the span of deeper entries behind it are ONE block ([subAgentSpan],
// [renderSubAgentRun]), its summary slot carrying the run's transitive tool-call count, the
// delegate's own context fill where it has reported one ([subAgentFill] — not transitive, since each
// agent fills a window of its own), and its gist ([subAgentGist]). While the run WORKS that cell is
// empty — count and fill are the whole line, and both hold still between one landing and the next —
// save for the single word `delegating`, which stands only while the span's MOST RECENT open call
// is itself a sub_agent: the one live fact the run's own blocks cannot stand in for, since opening
// that row shows a nested run that is itself collapsed. Once the report lands the gist
// becomes that report's own first line, the one durable thing it had to say. The head's own
// report body is elided with that frame, so a run reads as ONE summarised line in the conversation
// and never repeats in a body row what the summary slot just said. That row is the whole of the
// delegation's shape here: a run has TWO shapes and no third (ADR 0063), the collapsed row and its
// RUN VIEW, and expanding it opens the view rather than a rail in place ([Model.openRunAt],
// runview.go). The view is the framing and the full report — the span painted as a transcript
// rooted at that run, each inner block in its own state (layout.md, "Collapsed and expanded
// blocks"), opening on the prompt the delegate was handed as the user row it is, under the
// breadcrumb naming the way back. So the run reads as what was ASKED, then the work, then what came
// back, and the row it left behind says what the delegation IS and how the run went. Nothing is
// printed twice for it either: the body this head used to lay out open was that same report,
// unformatted, above the formatted copy the span already carried (the issue register, 2026-08-30).
// While anything behind a block's header is still waiting for a result, that header's ✦ blinks
// against a bare cell ([blockState.star]) on the STATUS SPINNER's half-second phase
// ([spinnerAnim.blink]) — the transcript keeps no clock of its own, and the spinner tick repaints
// the viewport only on the tick that flips that phase and only while [transcript.hasLiveStar]
// holds (an open tool call, or a workflow block whose Workflow has not ended), so an idle chain
// costs no repaints.
//
// The chat mini-language (post-v1 apogee-code feature-parity) adds a thin parse/route layer
// between the input box and the engine without thickening the renderer (ADR 0011 still holds):
// command.go is a pure [parseInput] that classifies a line as a local /command or an agent
// message and reads its @file and /skill references through internal/refs — the grammar itself
// lives there, below every Driver, and command.go keeps only skillTokenSpans, the render-typed
// adapter from a refs.Span to the byte range a sent block paints; autocomplete.go is the suggestion overlay (ONE merged menu
// of commands and skills on a "/" token, a bounded os.Root workspace-file listing on "@") rendered
// above the input like the approval-prompt slot. Every region is scoped to the TOKEN AT THE CARET
// (caretToken — the word it stands in or just after, found by scanning to the whitespace on either
// side), so neither a draft already in the box nor a caret sent back into the middle of it shuts the
// menu out, accept splices over that token's own range rather than to the end of the buffer (the
// caret re-seated after it through offsetToLineCol), and accepting a command row RUNS the command
// — [Model.acceptAutocomplete] cuts the verb out and leaves the rest of the draft standing, which
// is why [Model.runCommand] never touches the editor and its callers prepare it instead. A row
// that takes arguments is the carve-out: it COMPLETES to "/verb " and waits for them rather than
// firing unfinished, unless it also carries commandSpec.runsBareAtAccept — /model, /server and
// /sub-agents-server, whose bare form only opens a picker, and /skills, whose bare form only
// reports the catalog —
// which puts it back among the rows that run. The
// whole-input form keeps ownership of arguments ("/confine off --save"), so ⏎ on a finished token
// falls through to submit exactly there and executes at accept everywhere else. All three regions
// stay open while the model WORKS — the namespace is most wanted exactly where it used to vanish,
// on the message being composed for next — under the per-command policy the table carries
// (commandSpec.whileRunning, read off the parsed line by [parsedInput.safeWhileRunning] so
// "/confine" and "/confine off" can differ): the reporting verbs run mid-run, and so does /bg,
// whose launch the engine reads under the Agent's bind lock (queued only behind another launch, a
// git action or a queued command — engineHolds.canLaunchBg); every other row is
// TAGGED "— runs at idle" in the menu and is QUEUED instead of running ([Model.queueCommand] —
// a "queued command: /verb" row in the band above the box, drained FIFO at the next idle by
// [Model.runDeferredCommands] before any held message is sent; ADR 0025 D7 and D10, amended
// 2026-09-14), and skill and
// file tokens are simply message content that rides the interjection. /clear (aliased by /new) and
// /compact drive the engine's context seams ([Engine.ClearContext]/[Engine.Compact]); /version and
// /skills are pure reports written straight into the scrollback; /schedule and /schedule-stop drive
// the scheduler library through the [Scheduler] seam and are the first argument-taking verbs that
// are ALSO live mid-run, because a Schedule fires as a separate headless run and touches this
// session's engine at no point (schedule.go, ADR 0033); /confine reports and toggles
// Auto's blast radius through [Engine.SetConfineToWorkspace], one of the two argument-taking verbs
// with a grammar of its own (/color-scheme is the other): [parseConfine] reads "status | off
// [--save] | on" where the remaining rows are handed a plain token list (/schedule apart: its
// prompt form reads the line's raw tail, [parsedInput.rest], because a prompt is text the human
// wrote and not a token list to be re-spaced), and an argument it does not understand is a parse
// error carrying the usage line — never a silent no-op on the command that widens what Auto may
// touch; @file *resolution* stays in the agent loop (reusing the workspace
// fence), so the TUI only parses references — it never reads files itself. The settled questions
// behind all of it — one namespace, tokens not chips, accept-executes, caret-aware regions, the
// while-running policy, resolve-gated accents, the sole-token guard — are recorded in ADR 0027.
//
// confine.go is the routing half of that verb (ADR 0012, amendment 2026-07-21): [Model.runConfine]
// asserts the requested blast radius on the [Engine] and records a transcript note whose pure
// builders state the radius in plain words — never as repairing a malfunction, because a host that
// cannot fence is the ladder working as specified, not a fault. The diagnostic facts the status
// report names (which backend answered, what it can enforce, the host id an acknowledgement is
// recorded against) arrive as [Options.Confinement] from the composition root — the renderer never
// imports internal/platform — while the *effective* setting is read live off
// [Engine.ConfineToWorkspace], since the user can change it mid-session. `--save` delegates the
// config write to [ConfigHost.SaveHostAcknowledgement] for the same reason the session saver is a
// seam: file paths and formats are the binary's business, and a save that fails or is unwired
// never invalidates the session toggle that already happened.
//
// effort.go is the routing half of `/effort`, the session end of the Thinking-effort dial (ADR
// 0050, amended by ADR 0060): the verb reads no arguments — [Model.runEffortCommand] opens the
// shared picker over pickerEffort, whose rows [effortRows] derives from the levels the model itself
// reported (else the canonical fallback its wire dialect implies) with an `auto` row appended, and
// a model detection saw no dial on earns the one note saying so instead of a pane. [Model.runEffort]
// is the accept: it layers the picked level above the bound model profile's own `thinking.effort:`
// through [Engine.SetEffortOverride], clears it again on `auto` with the zero value, and either way
// closes with one note built by the pure [effortResolutionNote] stating the effective effort AND
// both layers behind it, because the same word means one thing as an override (it survives a model
// switch) and another as a profile setting (a switch replaces it). The layers are re-read off
// [Engine.ThinkingEffort] AFTER the write rather than taken from the picked row, the /confine
// posture. The file also words the footer's effort segment ([footerEffortLabel]), which reads the
// same resolution one layer deeper and is present exactly when the verb is. Nothing here persists:
// the override is session intent, the config key is the durable door, and the verb is safe
// mid-Exchange because the value is read when the next request is built.
//
// undo.go is the routing half of `/undo` and `/redo`, the human end of the engine's per-exchange
// undo journal (ADR 0051, widened to whole-tree snapshots by ADR 0074): [Model.runUndo] reads the
// top un-undone group off [Engine.UndoPreview] and records the note that DISCLOSES it — every
// recorded path at its resolved spelling, classified restore / delete / skip-with-reason — then
// `/undo confirm` hands [Engine.UndoRevert] the generation that preview carried, so a journal which
// moved in between refuses and earns a fresh preview instead of reverting a step nobody read
// ([Model.undoGeneration] is where that stamp waits). [Model.runRedo] is the same two steps over
// the stack a confirmed undo fills, with [Model.redoGeneration] as its own stamp. They are the two
// command verbs that write to the human's files, which is what makes them idle-only where
// /confine's report is not: the group they move is the one a running Step is still filling.
//
// The listing itself is NOT worded here — [undo.PreviewLines], [undo.ReportLines] and
// [undo.NothingLines] render it, so the TUI's two verbs and the unattended `apogee undo` show one
// set of rows. What this file words is the verb heading each note ([revertNote]) and the line that
// applies it, plus the reason [Engine.UndoNote] gives for a journal that is the funnel's alone:
// named in the same breath as "nothing to undo", because a narrower answer must not read as a
// broken one.
//
// The skill flow (post-v1 apogee-code feature-parity) is the mini-language's second half, and it
// is TEXT rather than state beside it: a skill is invoked by naming its id as a "/token" at a word
// boundary in the message — "/code-audit please check the parser" — exactly as an @path names a
// file. internal/refs collects the tokens the [SkillCatalog] confirms (any other /word inside a
// message is prose, so a path or a typo travels untouched), the token STAYS in the text the model
// reads, and the ids ride out as [domain.UserInput.SkillIDs] on a submitted message and on a staged
// interjection alike. Like @file, *resolution* (turning an ID into the prepended skill body) stays
// in the agent loop, through Config.Skills. The merged "/" menu offers the catalog beside the
// commands (marked with the theme's skill glyph, and accepting one writes its token), with commands SHADOWING a
// skill of the same id — the collision is settled menu-side, so the parse layer never has to know
// skills exist. A shadowed skill stays invocable by typing its "/id" token anywhere but at the head
// of the line, which is the only position the whole-input command rule claims.
// The one input that is neither command nor message is the SOLE-TOKEN guard (kindUnknownSlash): an
// input that is nothing but one /word naming no verb and no skill is refused with a note and left
// in the box ([Model.refuseUnknownSlash], at idle and mid-run alike), because a mistyped invocation
// silently sent to the model is the confusion the mini-language exists to remove.
//
// inputaccent.go is what makes all of that VISIBLE while it is typed: a post-render pass over the
// prompt block that accents a token exactly when it RESOLVES — a "/id" the catalog confirms, an
// "@path" the workspace listing holds — and leaves everything else plain, so a typo or a
// non-existent file fails to light up instead of failing at submit. Both grammars are located by
// the one scanner the parse layer reads (internal/refs), so what lights up is by construction
// what would be acted on; the byte ranges become visual cells through a mirror of the widget's own
// soft-wrap (wrapRowStarts, pinned against a real textarea), and [Model.inputView] composes the
// pass BEFORE the drag-selection so a selection wins over any accent it covers. The render path
// never walks the disk for it (fileCache.holds answers from the listing it already has).
//
// presenter.go supplies the last host delegate, and it is the one that decides rather than asks:
// [uiPresenter] is the Presenter present_document routes a finished deliverable to, and it walks
// the presentation ladder itself (ADR 0019). It shares [uiAsker]'s seam — called inside a Step, on
// the worker goroutine, through the same late-bound programRef — minus the rendezvous: it picks a
// rung from the [Presentation] the composition root installed ([Bridge.SetPresentation]), attempts
// it, sends a [presentedMsg] and returns, so a presentation can never park a Turn on the UI. The
// ladder gates rung 1 on LOCALITY only and lets internal/present answer whether this machine
// has anything to open into, so the desktop test lives in exactly one place and a configured
// present.command — which deliberately stands in for that test — is not second-guessed here.
// Rung 3 carries the one further gate: an execution-capable opener (a present.command on a local
// session) is WITHHELD from a document the model named unless present.command-on-model-documents
// is set (ADR 0019 §5's 2026-09-22 addendum), and the withholding rides out on the outcome so the
// tool result can name the key.
//
// The Update loop folds the message into a transcript entry of its own (entryPresented,
// renderPresentedBlock): the ▤ block that is deliberately not shaped like a tool card, whose path
// and URL are emitted as raw plain text because terminal linkification is the whole mechanism.
//
// Three files round out the renderer without touching the state machine. markdown.go turns the
// common markdown subset in assistant text (**bold**, <u>underline</u> — the one HTML pair, since
// markdown spells no underline of its own — # headings, `inline`/fenced code, bullet/
// numbered lists, GFM pipe tables) into styled physical lines — a spare, pure, lipgloss-only
// renderer matching toolregistry.go's posture, with render.go still owning the marker and depth
// framing. Tables are the one construct with a file of their own, mdtable.go: it parses the block
// and lays it out as aligned columns ruled by a faint │ and, horizontally, by one ─ under the header
// and another between each pair of adjacent body rows — every rule crossing every divider at a ┼,
// and no outer frame — measuring the RENDERED cell so markup and colour escapes never widen a column,
// WRAPPING a cell too wide for its column inside that column rather than cutting it — so a row is
// as many lines as its tallest cell and nothing is ever dropped — and falling back to plain
// paragraphs where the width cannot give every column its four-cell readable floor (layout.md is
// the visual contract). filecache.go
// backs the "@" overlay with a short-TTL, single-walk workspace listing filtered in memory, so a
// typing burst reuses one os.Root walk instead of re-scanning the disk per keystroke; the walk runs
// on a Cmd goroutine and lands as a filesListedMsg, never on the Update goroutine. mouse.go
// implements click-to-position caret and drag-to-select (with OSC52, system-clipboard and tmux copy) in TWO rectangles —
// apogee captures the mouse for transcript scrolling, which turns off the terminal's own click-drag
// selection, so both are re-implemented here, the prompt's in rune offsets into the textarea Value
// and the transcript's in content coordinates over the cached rendered lines ("copy what you see").
// A THIRD rectangle joins them while /settings is open: the pane's row list, where a click selects a
// key and the wheel walks the list ([Model.settingsPaint], whose geometry is the painter's own —
// renderPopupPlaced reports where the rows landed rather than the mouse re-deriving it) — and the open
// FIELD, the row being typed into or the multi-line prompt field that replaced the list, takes a caret
// seat, a drag and a highlight through ONE geometry for both ([Model.settingsFieldPaint], which reads
// the same placement plus the wrap the painter chose, and undoes the caret glyph through
// [lineEditor.caretGlyph]). A FOURTH, a FIFTH, a SIXTH, a SEVENTH and an
// EIGHTH join them while /usage, /inspect, /thinking, /advice and /mcp are open, and they are ONE
// rectangle written once (reportpane.go), not five: a report has
// nothing to select, so a click inside it is only swallowed, a click outside dismisses it and then
// goes on to whatever it named, and the wheel scrolls its rows ([Model.reportWindow], reading the
// same painter's placement). They are also the panes that can be up TOGETHER, so they are asked in
// the order the slot draws them — the report first, the raw-protocol pane next, the thinking pane,
// the advice pane, the /mcp report last. The five that were wheel-only close the set — the /sessions browser, the /model | /server
// picker, the ask prompt, the approval prompt and the "/" | "@" dropdown — and they are one
// rectangle written once as well: [popupPaneHit] maps a screen row through the painter's OWN
// placement (popup.go) for every boxed pane, so the row a click names is the row the painter drew
// and no handler re-derives geometry the painter already spent. What each pane DOES with a click or
// a notch is its row of the pane table (panes.go: the click and wheel funcs of [paneSpec]), and the
// order the two gestures ask the panes in is [pointerPanes] — a list of panes, not of funcs, derived
// from each row's pointer rank ([paneRank]) — so the click chain and the wheel chain are two walks over
// the same rows. On all five the pointer only ever
// does what the keyboard does: a click highlights the row it landed on, and a SECOND click on that
// same row is the ⏎ the highlight was offering — always two, because the row an activating click may
// take is the row the POINTER armed ([clickArm], model.go) and a pane's own default highlight is
// never one of those, which is what keeps a single stray click from granting an approval or running
// the /clear the dropdown opens on. What a click OUTSIDE a box means is ONE rule for the whole
// chain, stated on [Model.handleMouseClick]: no outside click ever cancels a question or stops a
// run, so the two DECISION panes leave it unclaimed and keep the caret seat and the transcript drag
// reachable under them, the two MODAL lists dismiss and claim, and the dropdown — which decides
// nothing and hangs over a box still being typed in — dismisses and lets the click travel on. The
// handlers arbitrate by region, so no two of them coexist. Scope is the owner's rule, not an
// accident of routing: the TRANSCRIPT selects in every state, while the PROMPT follows
// [Model.inputEditable] — idle, ask, running — and stays inert at approval/errored, where a/d/s and
// Enter-dismiss own the keyboard and the transcript covers copying. A transcript selection survives
// a repaint by the KEEP-IF-UNCHANGED rule ([transcriptSel.spanUnchanged], applied in
// [Model.refreshViewport] against the outgoing lines): it lives on exactly while every line it spans
// is identical before and after, so a drag over settled text keeps extending while the model streams
// beneath it, and it drops the moment the text under it moves (the streaming tail, a rewrap, a tool
// call joining its group). Freezing repaints under a held button was rejected — the stream must not
// visibly stall — and the release slices the very lines the rule protected, which is what makes copy
// equal sight by construction rather than by care. clipboard.go holds the second half of the copy
// itself: OSC52 stays the primary and SSH-safe channel, beside it a best-effort write to the
// host's own clipboard program covers the terminals that ignore the escape, and inside tmux a
// best-effort `tmux load-buffer -w` covers tmux's default `set-clipboard external`, which drops an
// application's OSC52 — each write behind its own injectable package-level seam so a test can
// watch what a copy actually hands over. It also holds the read the other way: ctrl+v probes the
// clipboard for an IMAGE (readClipboardImage, a seam of the same kind) before it falls back to the
// clipboard's text (readClipboardText, another), pasted through the bracketed paste's edit path,
// and an image it finds becomes a pending image on the prompt editor. mousereassert.go keeps
// that whole reach ALIVE across a tool run: bubbletea writes the mouse-tracking escapes only when
// the frame's MouseMode changes, so a tool child that reset tracking on its way out would leave
// clicks, drags and the wheel dead for the rest of the session — the model re-asserts the
// sequence itself after every tool result and on every resize.
//
// blockcursor.go is that same reach from the KEYBOARD: NAVIGATION MODE (ADR 0111), a modal cursor
// over two regions — the transcript (docs/layout/tool-layout.md, design call 7) and the side panel's
// column (docs/layout/side-panel-layout.md, "Keyboard"). ⌥↑/⌥↓ enter the walk and move it — in the
// transcript, or in the panel when the transcript has no stop — plain ↑/↓ move inside the region the
// cursor stands in, → and ← move it between the two, ⏎ acts on what it stands on, and esc — or
// typing, which ends the mode and still lands in the prompt — hands the keys back. The walk is one
// rule over two REGION ADAPTERS (navmode.go, [navRegion]; ADR 0111 D12 declines a third), and a key
// resolves the cursor once ([Model.navigation]) before either answers it. In the transcript
// ([transcriptRegion]) it walks the PAINT'S OWN click map ([lineTarget], blocktarget.go), collapsed
// to one stop per surface, so the levels a pointer can open are exactly the stops a cursor has and
// "deepest visible" needs no second rule; ⏎ goes through the mouse's own [Model.toggleBlockAt], so
// both ways in flip and anchor identically. In the panel ([panelRegion]) it walks the column's own
// stops ([Model.panelStops], panelstops.go) and ⏎ is the click on one ([panelRegion.activate]
// through [Model.followPanelTarget]). The state is plain fields on the value-copied Model — on/off,
// the region, the CONTENT line of the transcript place and the stop IDENTITY of the panel place,
// each region's place remembered while the cursor stands in the other — re-seated against every
// fresh paint in [Model.refreshViewport] ([blockCursor.clamp]) and, for the panel, before every key
// ([Model.navigation]); suspended (keys and mark together) while an approval or ask prompt
// owns ↑/↓/⏎; and painted only in the region it stands in, as [markCursorRow]: a ▌
// (glyphCursorMark) over the row's first cell, so a terminal painting no colour still shows it, and
// the theme's one selection field across the rest — on a side-panel header, which is two stops,
// across the pin cell or the title alone ([markPanelCursorRow]) — which the drag-selection it
// replaces on entry can therefore never be confused with.
//
// runview.go is where those two reaches ARRIVE when what they open is a delegation. A run has two
// shapes and no third (ADR 0063): the collapsed row it wears in the conversation, and its run VIEW —
// the whole transcript slot painted rooted at that one run ([transcript.setRoot], render.go) under
// the breadcrumb naming the way back. The file holds the stack of open levels ([runView], one entry
// per level, each remembering where the level BELOW it was parked), the two moves between them
// ([Model.openRun] and the [Model.openRunAt] redirect both reaches funnel through, [Model.upRun] for
// esc and for a click on the breadcrumb), the claimant that gives esc that meaning
// ([Model.runViewOwnsEsc] gating [Model.runViewKey] in [keyClaimOrder], above the block cursor and
// below every pane whose own esc means cancel), and the one rule the stack lives by across a session
// boundary ([Model.reseatViewStack]: a view stands exactly as long as the entries it names do, so
// /clear closes every one and a restore that replays the same spawn id keeps its own). It also holds
// what the box needs to ADDRESS the run on screen: the head that answers for it ([Model.viewedChild]),
// that run's life as the box needs it ([childPhase], [childPhaseOf]) and the legend derivation the
// paint reads ([Model.legend], with [Model.legendFor] as its view-aware half). Two gestures end
// work and they reach different things (ADR 0086 D5). `^x` stops ONE sub-agent's run: inside a view
// the run on screen, and on the block cursor the delegation whose row it stands on — a member row
// of a ✦ Sub-agents umbrella, a nested row inside a view, or a side-panel sub-agent row, which takes
// the key over the view's own run ([Model.runViewKey] steps aside for [Model.blockCursorKey]); both reach the engine through
// [Model.stopRun], which does nothing for a run that is not [stoppable] (over, or without a run
// id), and the row says `stopped by you` once the run reports. esc×2 CANCELS the whole Turn, and
// because the claimant swallows esc that cancel is unreachable from inside a view — the status line
// says "esc back · ^x stop" ([Model.backHint]; "esc back" once the viewed run can no longer be
// stopped, or where the slot cannot hold the long form, [fitBreadcrumbHint]) where it would
// otherwise offer "esc×2 cancel", and backing out first is the way to it. The status line's gauge
// inside a view is the VIEWED run's own fill, never the parent's ([Model.contextGauge], ADR 0063 D4
// as amended 2026-09-24); until that run has reported usage the slot is empty of a gauge and the
// back hint holds it.
//
// Module map — the input cluster has its own home (review candidate #3). prompteditor.go lifts the
// loose input-side concerns the architecture review called one coherent concept — the textarea, the
// autocomplete overlay (+ its skillRegion edge-trigger), the workspace file cache, and the prompt
// drag-selection — into a [promptEditor] type the [Model] embeds anonymously. Field and
// self-contained-method promotion keeps the value-copied Model idiom and every call site unchanged
// (m.input, m.autocomplete, m.caretTo(...) resolve through it). The lift is deliberately partial:
// only methods touching nothing but the editor's own fields move there (newPromptEditor,
// submitParse, reset, rows, and the caret re-seat family caretTo/reseatCaret for a VISUAL row and
// seatCaret — which caretToOffset and reseatInput both express — for a LOGICAL one, plus the offset
// pair caretByteOffset/caretToOffset a mid-draft completion splices by); methods that also read
// Model-owned state — theme, width/height, opts, lifecycle — stay on the Model rather than
// duplicate that state (computeAutocomplete, acceptAutocomplete, insertSkillToken, highlightInput,
// accentTokens, inputContentRect, the region-arbitrating mouse handlers). One level below it,
// lineeditor.go holds what a text FIELD is — the textarea and that whole caret family — as
// [lineEditor]: promptEditor embeds it, and every popup-painted surface that is typed into builds a
// single-line one of its own ([newPopupField] — the /settings value row and its key list's filter,
// the picker's filter and the /sessions browser's, the /sessions rename row), so a caret that moves correctly is written once,
// "what does backspace do" is answered once, and a config value never inherits the chat box's
// vocabulary (recall, submit, the "/" and "@" overlays). The string geometry that caret family
// stands on — where the widget wrapped a line, which rune a cell or a (row, column) names, the
// byte↔rune bridge — is editorgeometry.go's: free functions the line editor owns, which mouse.go's
// gestures and inputaccent.go's accent pass call by the same names. A field painted
// inside the popup module cannot use the widget's own View or the real terminal cursor — the module
// styles rows whole and takes plain cells — so it renders through textWithCaret, a caret glyph AT
// the offset, and the glyph is the FIELD's own ([lineEditor.caret]) because the surfaces disagree on
// it (the title-row filter's ▌, the rename row's and the value row's ▏). The Model stays the
// coordinator that owns the lifecycle state machine, the transcript + render cache, the
// stats/gauge, the theme, and the layout; the editor never touches the engine. The empty box's
// invitation is DERIVED at paint, never stored: [Model.legend] (runview.go) reads the lifecycle
// state, the view stack and the keyboard flag every frame, and inputView sets its answer on the
// frame's local copy of the textarea (a value receiver's move, as View sizes its local viewport —
// ADR 0011), so the Model's own widget carries no placeholder and no transition has a legend to
// forget. The derivation: the idle legend ("⏎ send") at idle and errored, runningPlaceholder
// ("⏎ queue · esc×2 cancel") while a worker runs, so the chrome names what ⏎ will actually do — and
// the idle legend again while an ask borrows the box for an answer. Inside a run view there is a
// third invitation, and it outranks both: the box addresses the child on screen (ADR 0063), so
// childLegend names that run and names esc as the way back — and only a RUNNING child is invited
// to, the other two lifecycles saying instead why they are not ([childPhaseOf]). [Model.legendFor]
// is the half that lets the view outrank the state's own legend, which is what keeps a transition
// in the conversation below a view from re-labelling a box that is addressing a delegate — and a
// child renamed or moved on by an Event is named as it stands now, because the head is read at
// paint. That third invitation yields to a BORROWED box, though: while an ask or an approval pane
// stands the box is the question's, and esc cancels the question rather than leaving the view
// ([Model.runViewOwnsEsc] steps aside for both states), so legend answers those two states without
// consulting the view until the question is away — answered, or dead with its Exchange. The idle
// side is two constants rather than one, because a key it names is not on every terminal: ⇧⏎
// reaches the program only where the enhanced keyboard protocol's key disambiguation was negotiated,
// and everywhere else the terminal folds the chord into a plain ⏎ — which is a SEND, so advertising
// it unconditionally promises a newline and delivers a sent message. idlePlaceholder therefore names
// ⌥⏎ alone and idleShiftPlaceholder names ⇧⏎/⌥⏎, idleLegend() picks between them off the editor's own
// keyDisambiguation flag, and the tea.KeyboardEnhancementsMsg fold in prompteditor.go sets that flag when the
// terminal answers bubbletea's query — the next frame's legend reflects it, since capable
// terminals answer a few frames after the first one is on screen. The startup default is the
// pessimistic form: a terminal that never answers keeps the ⌥⏎-only legend, which is the honest
// reading rather than a guess.
//
// Typing while the model works is that swap's substance, and it is a three-party split ADR 0025
// records: this package STAGES, the worker DELIVERS, the engine COMMITS. interject.go holds the
// TUI's two thirds — [interjectBox], the per-Exchange mutex-guarded FIFO the Update goroutine pushes
// into and the worker drains between Steps (held by POINTER, per the no-copy invariant below: a
// mutex copied by value would give each Model copy its own lock and unsynchronise the two goroutines
// silently rather than fail loudly), and the staging half around it — ⏎ turns the editor into a
// queued row, Backspace on an empty box pops the newest back into it (withdrawing it from the
// mailbox first, and giving up if the worker already took it, so a message cannot be sent twice),
// the delivery report moves exactly the rows that LANDED into the transcript as ⧖ blocks, and a
// terminal boundary rules on whatever is left: flushed as ONE joined message on a natural
// completion, HELD under a note after Esc or a fault, because esc×2 cancels everything. A cancel
// holds only what was never DELIVERED — the worker skips a drain whose ctx is already cancelled,
// and a row it did deliver is history: kept with the finished Turns the cancel fold's
// SettleExchange leaves in the conversation, or dropped with a lone opening, never re-staged (sent
// is sent, ADR 0025 decision 7 as amended). Keys reach
// the box wherever [Model.inputEditable] says so — the same predicate the mouse arbitrates by, which
// is what keeps the keyboard and the mouse from disagreeing about which states are live — and the
// cost is the deliberate one the plan named: single-key transcript scrolling while running, with
// PgUp/PgDn and the wheel keeping it in every state — the wheel everywhere but over an overflowing
// box, whose draft it scrolls (draftWheel, mouse.go).
//
// suggestband.go is the OTHER surface in that slot, and the only one nobody has to ask for: while
// the draft is being typed it is ranked against the skill catalog by the engine's own matcher
// ([SkillCatalog.Suggest], internal/skills) and the three closest skills are named as "/id" tokens
// in one row directly above the input box, with Tab opening the merged "/" menu on exactly those
// rows (ADR 0061). It is presentation and nothing else: the ranking is the engine's, and NO part of
// the catalog reaches the model either way — a skill is prompt text only when the human invokes it
// with a token. The row is scheduled on the edit path beside the overlay (recomputeAutocomplete
// folds it in) and re-ranked by a debounce tick once the draft has been still for skillHintDelay —
// one pending tick per keystroke burst: an edit moves the rank's due time (Model.skillHintDue)
// and arms a tick only when none is pending, the pending tick re-arms for the remainder while the
// burst runs on, a send drops the rank still owed, and a skillHintTickMsg from any arm but the
// pending one lands inert, the ctrlCResetMsg / flashClearMsg shape. It says nothing while a "/"
// or "@" menu is open, while the `ui.skill-suggestions` key is off, or at any state past the live pair — an approval, an ask or an
// error never crosses that edit path, so the row would be the last pause's — and it shares the
// staged band's row plan (bandShape) because it shares that band's block on the screen: it takes
// the group's lower framing row rather than adding a row of its own, and it is the first thing the
// frame's allocation drops — a staged message is a fact, a suggestion is advice.
//
// The caret under all that is the REAL terminal cursor. The bubbles textarea's virtual one is
// retired (SetVirtualCursor(false)) and View attaches textarea.Cursor(), translated by
// inputContentRect's content origin, onto tea.View.Cursor — but only where inputEditable holds, so
// at approval and errored the cursor is simply absent rather than blurred out of a still-focused
// widget. It never blinks, and its shape is the `cursor-shape` config key (block | underline | bar,
// parsed once here through [ParseCursorShape], the ParseSpinnerStyle posture): Bubble Tea's renderer
// must name a shape on every frame, so "inherit the terminal's own configured shape" is not
// expressible while the app runs and the key is the honest substitute. cursor_test.go pins the
// translation, the hidden states, and the shape.
//
// activity.go replaces the status line's turn index — which answered nothing the human was
// asking — with a live activity phrase and an elapsed clock ("thinking · 12s", "reading · 3s",
// "sub-agent · searching · 6s"). A tool's phrase is the presented VERB and nothing else: the target
// it used to carry restated the tool-call block one row beneath it and routinely pushed the context
// gauge off the row, so it stays with the block. No surface words verb and target together any
// more: a collapsed sub-agent run's gist was the last one that did, and it now says nothing while
// the child works (see the transcript section above). Dropping the target makes the elapsed clock's
// key a real question: back-to-back reads
// both word themselves "reading", so a clock restarted on a change of TEXT would count the first
// file's call straight through the second. A tool activity therefore carries the id of the call it
// describes (domain.ToolCall.ID) and restarts when that changes; every other kind keeps the
// phrase-change rule, since for those the text is what actually changed.
// There is one such phrase per RUN and not one per session ([Model.acts], runActivities): concurrent
// delegates (ADR 0039) used to overwrite each other in a single slot, so the row flipped to whichever
// child spoke last and restarted its clock doing so. Each run now owns a phrase and a clock, and the
// row composes the one sentence it has space for out of the board — the parent's own word when
// nothing is delegated, the delegate's under its own name when one runs, and "2 sub-agents · working"
// on the oldest child's clock when several do (Model.shownSlot). Slots close on the child's
// SubAgentFinished, on any depth-0 event (a child runs atomically inside the parent's Turn, ADR 0013
// D5) and wholesale in finishWorker.
// [Model.foldActivity] derives all of it from the same
// Event stream the transcript folds (including [domain.ReasoningEvent], the observability seam
// that makes "thinking" a fact rather than a guess), and the transitions no Event announces —
// submit, /compact, the stop key, the worker's terminal Msg — set it directly. It adds no
// lifecycle state: compacting and stopping are activities, not uiStates, so the ADR 0011 state
// machine is untouched and only statusLine's running branch consults it. The per-tool verb it
// renders comes from the same open registry toolregistry.go already keys by tool name.
//
// The same file carries the STALL GUARD, which answers the half of that question a phrase alone
// cannot: whether anything is still coming. [sessionView.lastEvent] is when the engine was last heard
// from — every Event stamps it, at any depth and of any variant, and so does an activity move to a
// kind the guard WATCHES, which is either an Event moving it or a worker just launched
// (moveActivity, gated by activityKind.isQuietWatched so the restamp can never outgrow what quiet
// reports), the seam that keeps a fresh Exchange from inheriting the silence of the one before it. Nothing on a timer touches it:
// a heartbeat or a spinner frame proves the TUI is alive, which was never the question. Once the
// gap to now passes the `ui.stall-after` threshold, statusLine qualifies the phrase with a bare
// amber " · quiet" in front of the activity's own clock — "thinking · quiet · 21:03s"
// ([Model.runningPhrase], activity.quiet holds the rule). One clock, not two: the silence and the
// activity are the same span in the case the guard was built for, so the qualifier says only THAT
// nothing is arriving. It is a FACT and never a verdict — a large prompt is legitimately silent
// for a minute or two, and the incident that motivated it (2026-08-14: a bare "thinking" for
// twenty minutes) ended in a normal completion — so the row stops at the fact, and drops the
// qualifier the moment an Event lands. It speaks only for thinking and responding: a silent tool call is the
// tool taking its time, a stopping worker already answers for itself, and the states waiting on the
// HUMAN never show it, because the silence there is the human's own. On a narrow row it is the
// second thing the left slot gives up, after the Exchange total ([Model.totalSuffix]), dropped
// whole rather than truncated (layout.md).
//
// thinking.go retains what that phrase is ABOUT — the session's thinking, which the /thinking pane
// reads and nothing else does. The "thinking" above still comes from the ARRIVAL of a
// [domain.ReasoningEvent] rather than from these bytes, which is why a status line needs none of
// this. [Model.thinking] is a BOARD: one record per agent per Turn, holding the escape-stripped
// chunks that agent revealed, completed records newest last beside the in-flight one for each run
// currently thinking. Four rules, and the pane lives by all of them. The chunk is escape-stripped
// at THIS seam (a ReasoningEvent's Text is raw model output that may carry ESC bytes — the
// invariant below, extended to thinking's one entrance). A record is BOUNDED to the last
// [thinkingRecordCap] bytes, dropped from the front on a rune boundary, and the board to the newest
// [maxThinkingRecords] completed records, because the Model is copied on every Update (ADR 0011)
// and a Turn may reason for an hour. A record holds ONE agent's thinking, keyed on the same
// depth-and-spawn identity the activity line uses, since a fan-out's delegates interleave their
// chunks in one stream and a concatenation of them is a sentence nobody wrote — which is also why
// the in-flight record is per RUN rather than one shared slot that each interleaved chunk would
// shred. And a record is one TURN's, so a chunk under a new Turn index commits the one before it.
// [Model.foldThinking] is the only writer among the folds, with a StreamResetEvent (that run's Turn
// is superseded, so its record is dropped) and a MessageEvent (that run's Turn is committed) each
// ending an in-flight record, beside the worker boundaries enterRunning and finishWorker, which
// commit every one of them: a stop or a fault sends no closing message, and what an agent thought
// before dying is the point of the pane. The one other writer is the session boundary
// (resetSessionBoards — /clear, /new, a /sessions resume, /fork), which empties the board, and the
// /advice board with it: what they hold was the closed conversation's. It succeeds the
// single-buffer reasoning tail this seam first landed as, whose stated purpose was to be the
// retention a reasoning display would be built on; the board is that retention and a strict
// superset of it, so the tail is retired rather than kept beside it.
//
// thinkingpane.go is the /thinking pane itself — the report that READS that board (usage.go and
// inspector.go each hold one pane the same way), keeping no state of its own: the rows are derived
// for the frame that asks for them. It is deliberately the opposite of /inspect: plain wrapped
// prose with no prefixes, no JSON, no tool-call passages and no ctrl+r toggle, one heading row per
// record naming the Turn (and the delegate, [Model.runLabel]) and the record's text beneath it. Two
// rules carry the weight. The rows are composed at the pane's REAL width for that frame
// ([Model.thinkingWrapColumn]: the inner width less the marker column and the overflow bar's two —
// its own and the blank gap before it — reserved whether or not the bar is drawn), because report
// rows are TRUNCATED to the inner width and never re-wrapped (popup.go) — a fixed column would cut text off a narrow terminal in the one
// pane with no raw rendering to recover it from, and the width-dependent row list is exactly the
// drift [Model.reportSpec]'s clamp already corrects each frame. And the SCOPE is the view's
// ([Model.inThinkingScope]): the main agent's thinking alone at the top level, the viewed
// delegation's alone under a run view, applied to the committed records and the in-flight one
// alike, with the live record at the TAIL — its own arrival position under the board's newest-last
// order, so a fan-out's partial text is never seated between records that completed after it began.
//
// advicepane.go is the /advice pane and the board behind it in one file: every advise firing the
// session's agents handed their model — a user `advise:` entry's capped fenced text, whether it
// trailed a tool result, led the session's first prompt or rode a request's tail, the context-fill notice's rung — folded off domain.ReactionFiredEvent by Action ("advise" and
// "notice" alone; a guard's retry or intercept is the debug view's, and the engine's structural
// notes fire no reaction and are absent), oldest first and bounded to the newest maxAdviceRecords
// ([Model.foldAdvice], [Model.advice]). The pane reads that board as /thinking reads its own: one
// heading per run of firings sharing a run and a Turn, in [Model.thinkingHeading]'s spelling, then
// per firing a `<reaction> (<origin> origin) @ <moment>` row and its Detail wrapped at the pane's
// real width ([Model.thinkingWrapColumn]). Whole session, every run, no scoping under a run view:
// what the model was TOLD is a question asked of the session.
//
// mcppane.go is the /mcp report (ADR 0111 decision 9): every MCP server in the MCP fold
// ([sessionView.mcpServers] — the watched process's own under a watch) as one row of a table —
// server, transport, source (`global` or `project`), state and tool count — with a failed or lost
// server's cause wrapped beneath its row, and `failed (previous connection kept)` where a failed reconnect
// left the earlier session serving. Read-only and derived at render, so it updates while open;
// reconnecting stays on the /settings `mcp-servers` row (mcpreconnect.go).
//
// spinner.go paints the glyph that phrase runs beside, and the animation is this package's own
// rather than a charm.land/bubbles/v2/spinner widget: the widget renders frames[i] through one
// fixed style, which leaves no room for a glyph CHOSEN per frame or a colour COMPUTED per frame,
// and the styles need both. Three animations live in one registry keyed by [SpinnerStyle] — snake
// (six dots walking the outer ring of the 4×4 dot grid two braille cells form side by side, a lap
// a second), glitter (the braille block sorted by density, re-rolled at 20 fps under a six-second
// breath), and classic, the eight-cell rotation apogee shipped before, which stays a first-class
// choice rather than a deprecated fallback — while the ten-second Oklch colour loop is a FLAG
// beside the style, never a property of one, so all six style × colour combinations render and
// [spinnerAnim.view] is the single place the two compose. cmd/apogee's file-only `ui:` block
// selects both ([Options.UI]: Spinner, SpinnerColor); theme.go keeps the field the glyph is
// painted on (spinnerBase) and the loop's colour stops ([theme.spinnerStops], so a scheme switch
// moves the loop with it), never the frames.
//
// Every frame is a pure function of a frame counter, and that is ADR 0011 rather than taste: the
// Model is copied on every Update, so the animation state may hold no RNG handle — a *rand.Rand
// would be shared across the copies and advance from the ones Update discards, so the same frame
// would paint differently depending on how often View ran — which is why glitter HASHES
// (frame, cell) into its density bucket instead of drawing from a generator, and why the state is
// plain ints and one flag. What the widget did give for free is chain safety: its TickMsg carried a tag,
// so re-arming while a tick was still in flight could not leave two chains running. [spinnerAnim]
// reproduces that as a generation counter — arm opens a new generation and the Update loop drops a
// tick carrying an older one — which is what keeps the frame rate from doubling after an approval
// prompt or an ask_user question re-arms the chain.
//
// busy.go turns that same chain for an IDLE session that is waiting on something slow — a launcher
// verb in flight, a footer git action, a /sessions record load, a bare /rename's naming call, a
// heartbeat that has not bound a model yet, an MCP server's dial ("reconnecting MCP…"):
// [Model.busyWait] derives the wait from those latches at call time (never a mirrored flag), the status line carries it in the running row's shape (glyph,
// the word apogee already shows for the wait, a clock from [busyClock]), and Update's tail
// arms the chain once when such a wait finds none alive (busyAfterFold). A pop-up still loading its
// listing (popupLoading) keeps the chain turning for its own loading row's glyph and adds no word to
// the status line. The transcript's live star
// blinks only under a running Turn ([Model.liveStarBlink]), so an idle wait's ticks never flip it.
//
// The upstream heartbeat is the package's SECOND tick chain, and it deliberately reuses the
// first one's shape. [ServerHost.Beat] is a narrow seam the binary backs with an
// internal/heartbeat monitor — this package imports that one for the Beat value and the two
// cadences ([Model.beatInterval]: Interval online, OfflineInterval while the footer says offline,
// so a returning server is noticed within seconds), and reads the effort-detection values a beat carries in the domain's spelling
// (domain.EffortSupport and its dialect, ADR 0060), so it never imports internal/provider at all:
// no request is built here and no HTTP is spoken here (ADR 0010) — and the Model owns only WHEN: [Model.Init] fires
// the first beat immediately, because startup discovery IS that beat now (the binary paints before
// the server has answered), and the beatMsg fold re-arms from the LANDED beat rather than off a
// fixed clock, so an observation and its wait are strictly sequential and two beats can never
// overlap. The spinner's generation counter guards it identically: a Msg from a retired chain is
// inert — and it is [Model.armBeat], not [Model.beatCmd], that every out-of-rhythm beat goes out
// through (a committed `/server` switch, a completed profile load), because opening a generation is
// what RETIRES the chain already running. A beat merely issued on the current generation would leave
// two live chains polling one server, which is the frame-rate doubling spinnerAnim.arm exists to
// prevent, one seam across. What a beat MEANS is [Model.foldBeat] — a failure while an Exchange is in flight is
// IGNORED (a streaming reply is stronger evidence that the server is there than a timed-out probe
// on a saturated one), a failure before any beat has ever landed is believed at once (a cold start
// against a stopped server should say so), so is the first idle failure after a launcher verb's
// release ([Model.primeOfflineCrossing]: the verb may have stopped the server), and otherwise the offline crossing waits for
// offlineFailureThreshold consecutive idle failures, each crossing noted exactly once (the
// saveFailing fail-once posture). The consequence is [Model.blockedUpstream]: the three paths a
// HUMAN opens an Exchange with — a message, /continue, /compact — are refused while there is
// nothing to send to, and the typed message stays in the box (a held interjection queue stays held
// for the same reason), while scrollback, /clear, /sessions, /version, /confine and Shift+Tab all
// stay live. While OFFLINE a typed message is not merely refused: its ⏎ checks the server at once
// ([Model.checkThenSend], a "checking <endpoint>…" note and one single-flight beat) and the message
// is sent when that check finds the server back with the box unchanged, or refused when it fails
// ([Model.resolvePendingSend]; the landing that sends arms the next tick through a [beatRearmMsg]
// rather than batching it beside the send, adr-0024-amend-1205); /continue, /compact and /model start the same check but keep their
// refusal. A beat the server answers with its "still loading the model" reply ([Model.foldBeatLoading])
// is no failure: it never counts toward the debounce, the footer says `loading` in offline's slot, the
// chain beats at heartbeat.OfflineInterval, and a typed message is held the same way and sent when a
// beat finds the server up — refused only when a beat finds it absent, rejecting or throttling. Each of them asks the refusing holds first ([Model.exchangeRefusal]), so
// when a hold and an absent server coincide the hold's note is the one said. The interjection
// auto-flush (ADR 0025) is a FOURTH opener, and its first try is ungated here: it runs inside a
// natural completion's own fold, where foldBeat's own rule — a failed beat during an in-flight
// Exchange is ignored — means the offline state cannot have moved since the Exchange that just
// completed was allowed to start. Its retry, after a refusing hold turned it away, is gated
// ([flushAfterFold], adr-0029-amend-1123): by then a launcher verb may have stopped the server, so
// the retry waits for a beat sent since the latch's release and for blockedUpstream to clear. A
// background workflow's wake ([Model.wakeIfIdle]) asks blockedUpstream too, and waits silently. An
// unwired seam arms no chain, folds nothing and blocks nothing, which is exactly the pre-heartbeat
// renderer.
//
// The footer's git state is the package's THIRD tick chain, on the heartbeat's shape. [GitStatusHost]
// is the seam the binary backs with its hardened git runner — this package imports internal/gitstatus
// for the Snapshot value and neither internal/gitexec nor internal/subprocess, so no git child is
// ever started here, and none on the render path: Update and View read only the git slot the folds
// keep in the session view ([gitSlot], [viewBinding]). [Model.Init] issues the first status read on the generation newModel armed, and the
// landing re-arms from HERE, max(5 s, 4 × the read's own duration) later, so reads never overlap
// and a slow repository is read less often rather than back to back. ONE LIVE CHAIN is the
// invariant, kept the armBeat way: a Turn end ([gitAfterTurn]) asks for a read now through
// [Model.refreshGit], which opens a fresh generation while the chain waits on its tick (retiring the
// tick) and only marks it dirty while a read is in flight, so the landing issues exactly one
// follow-up. A read the host refused ([GitRefusedError]) clears the snapshot and records the
// refusal sentence; any other failed read keeps the last snapshot and the recorded sentence; one
// that found no work tree clears both; all three wait out a long backoff, never the 5 s cadence.
// The chain reads the root the session view is bound to ([Model.gitRoot], [viewBinding]), so
// while a watch is active the same one chain reads the WATCHED session's workspace — entering and
// leaving each open a fresh generation at the new root ([Model.retargetGit]), leaving re-reads the
// host at once, a watch of an unknown workspace reads nothing, and a read that lands at a root the
// view is no longer bound to stores nothing ([Model.foldGitStatus]) — and a read folds into the git
// slot of the view in place, so a watched read lands in the watch's view and the parked view keeps
// the host's snapshot for esc. The chain's own state — generation, in-flight, fetch and action — is
// the host's and stays on the Model ([gitState]). The fetch chain is a second generation, live only
// while `ui.git-fetch` is on, the host snapshot names an upstream and no watch is active — armed by a landed read or the pref switched
// on, retired at its own next step when any of that goes away — and a fetch that lands asks for a
// status read. Every call runs under the program context [Build] derives and its cleanup
// cancels, so a git child still blocked at exit is cancelled with it. An unwired seam arms nothing.
//
// What a beat DOES about a changed upstream is the second act, [ServerHost.Rebind], and the split
// between the two is the design: the heartbeat seam observes, the rebind seam applies, and the
// binary owns everything in between — re-resolving the per-model system prompt (ADR 0023), the
// window pin and the compaction budget, then driving Agent.Rebind. This package decides only WHEN. [Model.observeBinding] measures each landed beat
// against the last OBSERVATION rather than against the binding — which is what lets a
// `context-window:` pin outrank the server's window forever without the renderer knowing a pin
// exists — and while the last rebind FAILED it treats every beat as a change, so a transient
// refusal is retried on the next beat (no backoff; a retry on a windowless beat keeps the last
// known window) and a failed first bind recovers without user action. A change is applied at once when the engine is idle, or stashed as a latest-wins
// pendingRebind and applied at the next quiescent boundary when something else owns the engine:
// finishWorker when a worker does (the boundary SettleExchange and the idle save use), and the
// actuation completion fold while a launcher verb owns the server the session talks to, since that
// completion may re-point the session itself, and foldBgStarted while a /bg launch reads the Agent
// off the loop (its launch-time snapshot must not meet an idle-only mutator). Each of those folds,
// and the close of a background prompt's pane, runs the one release transition
// [Model.releaseEngine], which applies the stash only when no other worker, actuation or /bg hold
// still stands — so with two at once it lands at the second release. [Model.applyRebind] then adopts what
// was actually BOUND
// (never merely what was observed), restates the start-up box in place (transcript.refreshStartup —
// its facts were frozen when it was seeded, and a late-bound session would otherwise keep a
// "connecting" box at the top of its scrollback), and words the change once: connected / model
// changed / context window changed, a refusal noted once per distinct target however many beats
// retry it, and nothing at all
// when a pin means nothing visible moved or when the session's FIRST beat lands clean (the restated
// box is already saying it). A host that cannot rebind is a display-frozen heartbeat — the offline state and the
// model list still live, no binding ever does.
//
// A SERVER switch (`/server`) is the same machinery one level up, and ADR 0024's "cold start, late
// seed and mid-session switch are ONE code path" is what makes it small. [ServerHost.Switch] is
// the binary's half — it re-points the provider client, swaps in a Monitor for the new server, and
// returns the display facts — while [Model.foldServerSwitch] is this package's: the Options adopt
// the endpoint, the alias and the surviving window pin, the model is UNBOUND (the footer says
// "connecting…" and blockedUpstream refuses a send, exactly as at a cold start), and the whole
// heartbeatState is replaced rather than patched. Every server move — this switch, a Server
// fallback, a pre-bound session's first bind — takes the state through [heartbeatState.leave],
// which alone decides what each keeps. The switch's replacement is the design: the fresh
// generation retires the old chain so every beat and tick still in flight lands inert, the offering
// empties with the server that advertised it, and the offline debounce returns to its cold-start
// posture, so a dead new server is believed on its first failed beat instead of being debounced
// against evidence about a different machine. The first beat of the new chain fires at once rather
// than one Interval later, and the ordinary rebind path binds whatever it reports. The one fact
// carried across the reset is heartbeatState.switched, which defeats the quiet first-contact seed:
// a launch stays silent because the start-up box a few rows above says it all, while a session that
// has moved says "connected: <model>" — the box is far up the scrollback by then, and the human
// asked.
//
// The /model picker (picker.go) is UI over that machinery and deliberately NOT a third way to bind.
// The offering every beat carries is already held in heartbeatState.models, so the overlay derives
// its rows from it at render time — a beat landing under an open picker refreshes the list in place,
// with the selection clamped — and an accepted row becomes a [rebindIntent] fed to the very same
// [Model.applyRebind]: one seam call, one set of words, one fail-once posture, whether the switch was
// observed or asked for. The one thing the accept adds is that it records the pick as the last
// OBSERVATION before calling the seam, exactly as [Model.observeBinding] records one, so the next
// beat on a multi-model server measures the picked model as "nothing new" instead of binding the
// session straight back off the config'd discovery hint. Everything the picker cannot do it SAYS: no
// monitor, an offline server, a nil rebind seam, an empty offering — each is one honest note and no
// overlay, and picking the row the session is already on is answered too (rebindNote's "" contract is
// about the observations nobody asked for, not about an explicit act). An explicit pick is also a
// CHOICE, the way a committed switch is: the id that BOUND goes to [ConfigHost.RecordModelChoice], which
// writes it as this server's `model:` key while `remember-model:` is on and skips it silently
// otherwise. It hangs off the accept path ([Model.bindPickedModel]) rather than off applyRebind,
// because that orchestration is shared with the heartbeat and a rebind the beat merely OBSERVED is
// news about the server rather than a choice — recording there would write config nobody asked for.
// /server is the SAME overlay
// over [ServerHost.List] (one pickerKind, no callback field on the value-copied state), with the
// current row marked by entry NAME rather than by id (the name is the entry's identity, ADR 0036
// decision 1, so a sibling entry sharing an endpoint is a switchable row of its own) and the accept
// calling Switch instead of
// applyRebind; both verbs also take their choice as an argument ("/model <id>", "/server <name>"),
// both are idle-only by the commandSpecs table, and /server's whole degrade ladder is one line —
// an unwired seam and an empty list are the same situation for the human. A committed switch is also
// a CHOICE (ADR 0036): the name goes to [ServerHost.RecordChoice], which writes it as the entry
// the next session starts on when the binary recognises it as a configured one and skips it silently
// otherwise — the renderer offers every name and believes the answer, stating the recording at the
// end of the move's own note and a failed write as a footnote under it (prebound.go).
//
// A session may also start with NO server, and that is the one state in which the renderer opens a
// pane nobody asked for (prebound.go, ADR 0036). The binary could not resolve which `servers:` entry
// this run starts on — none recorded, the recorded one gone, or nothing configured — and the TUI is
// the one Driver that can ASK rather than refuse, so [Options.Prebound] carries the reason and the
// same /server picker comes up under a notice saying why. Its accept goes one level lower than a
// switch's: [ServerHost.Bind] CONSTRUCTS the engine that does not exist yet
// ([Model.bindToServer]), the display adopts the result exactly as it adopts a move, and the name is
// handed to [ServerHost.RecordChoice] as the one the next session starts on. Nothing else about
// the state is a new surface: no beat goes out while there is nothing to observe, a typed message
// re-opens the ask instead of reaching the absent engine, the reason with nothing to pick opens
// /settings instead, and the status line carries the standing fact that outlives the esc closing
// either pane. One predicate ([Model.prebound]) is the whole of the state, and the single write that
// clears it — a committed bind — ends it everywhere at once.
//
// The second pane nobody asked for is the start-up key-migration offer (keymigration.go, ADR 0047),
// and it is the same overlay again: a `servers:` entry whose API key is a literal `api-key:` line in
// the config file, on a machine with a secret store apogee can both write to and read back from,
// earns one three-row question — move it, not now, never for this entry. [Options.KeyMigration]
// carries the entry NAMES and the store's human name and never a key; each answer is one call to
// [ConfigHost.MigrateKey] or [ConfigHost.KeepPlaintextKey], the SaveHostAcknowledgement contract, so the
// store, the read-back verification and the file format all stay the binary's business. A round of
// several entries rides the overlay's own queue — one pane each, the next opening where the last
// closed, esc ending the round with nothing persisted — and the whole offer gives way to the
// pre-bound ask above, because a session with no server has the more urgent question and "not now"
// is what this one already means. Each pane is LATCHED as the approval pane is
// ([Model.openDecisionLatch]): its ⏎ and its second click answer nothing until the terminal has
// answered the pane's drain marker, so a ⏎ already in flight when the pane rose — the one that
// answered the entry before it, above all — moves no key. Esc and the arrows stay live at once.
//
// A THIRD unasked pane sits behind that one in the same file (ADR 0045): a `servers:` entry still
// spelling the retired `sub-agents: true` flag earns a two-row question — move it, not now — and
// taking it calls [ConfigHost.MigrateSubAgentsServer], which rewrites the file onto the root
// `sub-agents-server:` key and re-points this session's delegations at the entry. It is one question
// rather than a round, because the answer is a single key naming a single entry, and it gives way to
// the key migration exactly as that gives way to the pre-bound ask. It is latched on the same terms.
//
// The FOURTH, adoption.go (ADR 0096 §4, ADR 0104 §11), is the same overlay over a different
// question: an entry in the Project config — an Allow rule, a repo MCP server or a repo reaction —
// that no adoption or rejection is recorded for is proposed — inert — and earns a three-row pane per
// entry, adopt, not now, reject, each answer one call to [ConfigHost.AdoptRules] or
// [ConfigHost.RejectRules]. A server's or reaction's pane shows what Adoption pins, verbatim, between
// its title and its rows; adoptionbody.go composes that body, wrapped under its own hangs and
// bounded per value as the approval pane bounds an argument. Because "adopt" makes a granting entry live, each pane opens on "not
// now", the answer that changes nothing, and is latched like the approval pane
// ([Model.openDecisionLatch]): a ⏎ in flight when it rose answers nothing, and the one that does
// get through after it arms costs nothing unless the human moved the highlight. It gives way to everything above and to any turn or pane, waiting for
// the Update tail (adoptAfterFold) to raise it at the first fold that finds the session idle with
// nothing else up — which is how an entry a watched change proposes ([ConfigHost.ProposedRules]) is
// asked about at the next turn boundary rather than in the middle of a turn.
//
// That fold has ONE owner (post-v0.8 architecture deepening, review candidate 06). fold.go's
// [Model.foldEvent] is the single door every engine Event enters the view through: the Update
// loop's eventMsg case hands it over and does nothing else with it, and foldEvent runs the five
// folds a view update is made of — [Model.foldStats] (which moved there out of model.go, a file it
// belonged to only because [Model] does), [Model.foldThinking], [Model.foldWire], transcript.apply,
// then [Model.foldActivity] — in the one order that works. That order used to be enforced by three comments in three files; it is now a
// data dependency, because foldEvent reads the open-tool-call fact transcript.apply establishes and
// PASSES it to foldActivity, which can no longer ask for it early. TestFoldEventCoversEveryEventVariant
// parses internal/domain/events.go and fails on a variant with no row in the fold table, so a new
// Event variant has to be answered for — including with "deliberately nothing".
//
// The tool-call layout pass (post-v1.5.0) tightens how a session reads without touching what the
// model sees: committed assistant text is trimmed of its leading and trailing blank lines
// (trimBlankLines) and interior blank runs collapse outside fenced code, so layout.md's "exactly
// one empty line between blocks" holds; a tool header drops its square brackets for a bold-gold
// label (the [theme] toolLabel role, styled before the wrap — the markdown.go posture); and
// consecutive groupable calls at the same depth — one standing alone included, as a group of one —
// fold under one umbrella (toolSuperGroup / groupable — blockshape.go is the one home of
// tool-block shape: the umbrella and Sub-agent/Skill group walks, the [blockShape] enum and the shape answer [toolBlockAt]) headed by its Group summary ("✦ Read 3 files, ran 4 commands"), one type row per run of a single label — a run of four
// terminals and a read followed by a terminal take that same shape (plan "2026-09-02 - 01"; the
// separate "✦ Label (N)" group it replaced is gone). Grouping is render-time only — the append-only
// entry list, the call/result pairing, and transcript.hasOpenToolCall are untouched, so a call
// arriving mid-stream joins its umbrella on the next repaint. What a call CARRIES has stopped
// mattering to it: a Terminal call and its output group like a batch of reads, each member held to
// one row with its body behind an
// indicator of its own (renderGroupMember), and a presenter that needs its block left alone says so
// outright (toolView.solo — the answered ask_user record, the one result-time verdict; and every
// registry row whose grouping class is not groupUmbrella, toolPresenter.grouping: the groupOwn
// sub_agent call whose block heads a whole run even when the run came to nothing and the groupOwn
// load_skill fetch, which folds into its own "✦ Skill (N)" list instead — the two calls that group
// with their OWN kind rather than with everyone — and the groupSolo fan_out, task_list and
// background sub-agent calls, which join no list at all).
//
// The shape a tool call takes is uniform, and one renderer draws it: [renderToolBlock] takes ONE
// [toolView] — a solo or targetless call, or the one call of an OPEN group of one, painted directly
// under its umbrella header with no type row — and emits
// a ✦ header carrying the **label alone, never a target**, then a ┝/┕ branch led by that call's
// target ([renderToolBranch]). A call's outcome is split in two, and that split — not any line count —
// is the grammar: the one-line [toolView] Summary fills the branch row's right-aligned outcome
// slot, a dotted ⋯ leader flexing between it and the target ("┕ main.go ⋯⋯⋯ 154 lines",
// "┕ main.go ⋯⋯⋯ +2 −2"; an in-flight call has none yet and lets the dots run to the row's edge),
// while the Details body lays out beneath at the branch marker's width
// ([renderSubDetails]) rather than sprouting branches of its own — a Terminal call's output, a
// diff's coloured lines under their diffstat. A call with no target at all is the one shape with no
// target line: its body, closed by its summary, is rendered as the branches themselves
// ([renderDetails] — the stray-result fallback and a registered call sent without its target). One grammar covers both
// counts — the reason the standalone and grouped paths were converged rather than kept in sync —
// and a body of one line lays out exactly like a body of ten. Where they part is the ROW BUDGET a
// group imposes and the STATE it hands out: a collapsed member is one line wearing its own ▶ at the
// block's right edge, and a member opens ALONE — the umbrella header carries no member's state, each
// member is painted by its own entry's expanded flag and every row it paints is marked back to that entry
// ([renderSuperGroup], [renderExpandedMember], [blockPaint.addFor]); the one state a header does
// carry is the umbrella's own fold, resolved by one rule ([transcript.blockFoldBy]): under
// `ui.tools-auto-collapse` an umbrella that is SETTLED ([transcript.blockSettled] — from the
// moment its run's reply text first shows past it) and that the reader has not touched folds to
// its header line whatever its size, and opens alone on a fold of its own — the reader's header
// act, every fold gesture being one act the fold module answers ([transcript.applyFoldAct]);
// otherwise a LARGE umbrella — more type rows than `ui.tools-fold-over`
// ([transcript.umbrellaIsLarge]) — folds under the shared `ui.tools-open` preference and back, a
// SMALL one on its head entry's session-only flag ([transcript.blockFolded]), the members' own
// state kept beneath it either way ([umbrellaFold], [Model.toggleToolsFold]). That one rule folds a
// group of one too — every groupable call standing alone is the umbrella of that one call,
// toolSuperGroup's floor being one — and a Sub-agent or Skill group, a delegation or fetch standing
// alone being a group of one there (ownGroup). A block the reader touched is never auto-folded
// again, and the touch is its head's, which a group of one shares with the group the next Turn's
// call grows it into: a group the reader opened stays open as it grows, and the reader folds it by
// its header — the touched-group-grows rule (adr-0035-amend-1120c), superseding
// adr-0035-amend-1120b (b)'s "The umbrella stays open until it settles by the earlier rule". A
// call painted as its own block, by contrast with a member row, spends up
// to three rows collapsed and toggles from ANY row it paints, header, leader row and body alike, the
// whole-surface rule the prompt block already followed. The `+N more lines` marker is the one row
// that does not: it belongs to the collapsed paint, so a click there only ever opens. Whichever
// shape it is, opening also lifts the block's TEXT a step out of the collapsed dim
// ([detailTone], the scheme's `muted-bright` role) while the chrome around it — indicator, marker,
// gutter — and the BAND a diff line sits on stay where they were, so what brightens is exactly what
// the reader opened the block to read.
// A scheduled Firing borrows that whole shape
// through the same painter under a leading glyph of its own — ⟳ rather than the star
// ([blockState]'s glyph override, whose zero value is the star; schedule.go, layout.md's "The firing
// block") — so the surface is one grammar while the MEANING stays a tool call's alone: the entry
// kind is entrySchedule, and grouping, the sub-agent span and the live status line go on keying on
// entryToolCall (ADR 0033). TestTranscriptLayoutGolden pins the whole rendered scrollback.
//
// A card's FACTS arrive as data; only its WORDING is this package's (post-v0.8 architecture
// deepening, review candidate 03). The tool presenter used to reconstruct what a tool had done by
// pattern-matching the free-text result the tool wrote for the MODEL — five regexes and the five
// extractors around them, over seven of the registry's 21 entries. That was a cross-package
// contract with no type (this package does not import internal/tools), so a wording change over
// there silently degraded a card here, with no compiler nudge and no failing test in the package
// that changed. A tool now attaches a sealed [domain.ToolSummary] beside its prose Content and
// the registry's per-tool stat hook words it, with [viewDiffRegions] cutting view_diff's printed
// diff into the numbered regions its coloured body paints beneath that stat ([diffBody] staying
// the plain floor for output that carries no diff tags to walk) and [gitDiffRangeRegions] doing the
// same for the diff git prints, one section per file it spans, over the plain output rendering that
// stays that block's own floor. What the registry keeps is presentation vocabulary — label,
// verb, target, stat — plus the detail extractor that stays the FLOOR for a result carrying no summary:
// a third-party tool, or any built-in that attaches none, still renders its first line exactly as
// before. What did NOT fully go is the READING: five stat hooks — testVerdictStat, foundFilesStat,
// commitCountStat, commitHashStat, diffLinesStat — still word their slot off the OUTPUT the tool
// printed rather than a summary it reported, because design call 14 rules out growing the engine
// for presentation. Four of them read a fixed header the tool writes into that output; the fifth,
// diffLinesStat, reads git's own diff grammar through the very walk the body beneath it is painted
// from ([gitDiffFileSections]), so a card's diffstat and its rows count one thing. That residue is a documented trade rather than an oversight, and
// toolregistry.go states it beside the hooks: each reading is anchored on a token the tool formats
// deliberately and each is TOTAL, so a shape it does not recognise returns false and leaves that
// tool's prose floor in the slot rather than a wrong number — a wording change over there degrades
// such a card to what it showed before this existed instead of lying in it.
// The wording stays the view's own; that several lines read like the tool's own header is
// what made "the rendered output does not change, byte for byte" a checkable oracle for the
// change, not a contract, and this package may reword without touching a tool.
// toolsummary_pin_test.go executes for real every summary-bearing tool that needs nothing but a
// temp workspace — eleven of the thirteen — and asserts the rendered line, the cross-package pin the
// old regexes never had; the other two, git_status and git_show, want a real repository and are
// pinned against one where they live (internal/tools/git_test.go). sub_agent reports a summary
// too — domain.DelegationOutcome, how the run ended — and reads it in a resultDetail hook as well as
// its stat, because the ending decides whether the report is promoted; it is pinned where the engine
// attaches it (internal/agent's subagent tests) and through the cmd/apogee delegation runs, and the
// one parser of a delegation's words (transcriptbridge.go's delegationVerdictFromWords, whose prose
// regexes over the engine's head and trailer lines are its private parts) is only the floor for a
// delegation result carrying none, and replay's reader of the words a record keeps. sub_agent is not the only resultDetail reader: terminal,
// python_exec and the four Console calls read a domain.ProcessEnding in theirs, and in their stat
// and failure hooks, to word the slot and take the line that stated the ending off the body, with
// the exit-code and Console-status markers only the floor for a result carrying none.
//
// The rest of the package, one line each, so this narration names every file in it: tui.go is the
// seam boundary the binary sees ([Run], [Options], and the [Engine], [SkillCatalog] and
// [SessionHost] interfaces); noticekind.go the [NoticeKind] enum beside the one table
// ([noticeKinds]) that declares each start-up notice kind's class — loud on its own line or routine
// in the session log — and its source (the launch, the ambient workspace, a rebind beat), plus the
// transcript wording of a kind the TUI words itself (the residual disclosure), so a producer names a
// kind and never decides its loudness or its transcript wording — and the loud kinds the docs list
// (layout.md, docs/manual/commands.md, the glossary Note session-log) are pinned to that table by
// TestLoudKindsNamedInDocs; startupchrome.go the start-up chrome — the session's start-up log
// open/closed state and the one rule ([destination]) that, from a kind's class and source, puts a
// start-up or heartbeat note in that log or on its own line, persisted or ephemeral, plus the two
// box operations ([Model.beginSession] at a session boundary, [Model.restateBox] when a fact the box
// shows moves); bridge.go the late-bound programRef every seam sends the running
// program through — including [Bridge.NotifySchedule], the composition root's own way in, which is
// how a Firing narrates from the scheduler's goroutine without the renderer knowing one exists, and
// [Bridge.NotifyRouting] beside it, the same way in for the Sub-agent server's routing state (ADR
// 0045); sink.go the Event→Msg [teaSink]; messages.go the plain values those sends carry
// into Update; approver.go and asker.go the two cross-goroutine rendezvous that park a Step on a
// human ([uiApprover] on an approval decision, [uiAsker] on a typed answer); parkedcall.go the ONE
// rendezvous body under both ([parkCall] — send, then block on a buffered reply until the human
// answers or ctx ends, with the abandoned verdict the two disagree on passed in rather than
// assumed), and the paragraph over it that names all three cross-goroutine idioms this package
// uses — rendezvous, mailbox ([interjectBox]), fire-and-forget ([uiPresenter],
// [Bridge.NotifySchedule], [Bridge.NotifyRouting]) — and separates them from ADR 0011's three
// legality classes for touching the ENGINE; worker.go the
// cancellable engine driver and the in-flight [worker] value the Model holds it as (the CancelFunc and
// the mailbox behind two verbs), whose between-Steps drain also
// commits a background workflow's finish note ([deliverWorkflowNotes]) and whose wake driver
// Steps the Exchange a wake opened ([startWake]); model.go the [Model] itself — the lifecycle state machine, the
// layout, the frame's one stacking order and the block spans View publishes while walking it
// ([frameSpans], read by every pane rectangle), the status line and the footer; footerfit.go the
// footer's FIT beside it — the pure composer ([footerFit]) that spends a window on the row's seven
// facts in priority order, so the painter and the pointer that addresses the mode marker, the git
// segment, the model segment and the host segment read one layout rather than two arithmetics;
// footercontrols.go those four as rows of one control table ([footerControls]) — the click handler and the pointer
// shape both ask [Model.footerControlAt], and the gate the controls share is stated once
// ([Model.footerControlsOpen]); sessionsave.go the record-write cluster lifted out of
// model.go (ADR 0043) — the assembled [savePayload], the per-Turn and idle saves, and the
// single-flight queue that orders every Save, Rename, Delete, Rotate and Activate against one
// another (the Model still owns the three fields it latches on); approval.go the approval-decision
// concern lifted out of model.go beside it (ADR 0043), both halves in one file — the [approvalMenu]
// the keys and the pane both read, the keypress half over it ([Model.approvalKey], the approval arm
// of the prompt's soft key rung [Model.promptKey], with [Model.resolveApproval] and [Model.sendApproval]) and the pane that paints it
// ([Model.approvalPrompt] with its Sub-agent identity line and its argument block), so a row can
// never be paintable and unreachable (the Model still owns the pending request and the menu
// selection), the "Always in this project…" row's rule field that saves an Allow rule through
// [ConfigHost.AddProjectRule] ([Model.projectRuleOffer], [Model.projectRuleKey]) — and the ARMING rule that makes the pane's keys answerable only after the human has
// seen it: the decision letters and the ⏎ that takes the highlighted row go live one
// when the terminal answers the SECOND drain marker, the one the answer to the fold's own asks from
// behind the pane's frame ([approvalDrainMarker], [Model.foldInputDrained]) — a cursor report written
// from behind the frame and every byte the human had already typed, so an input backlog can never answer a pane it outlived, with [approvalArmBackstop] as the
// backstop for a terminal that answers none ([Model.foldApprovalArmed]) — because the paint cannot
// write the Model (View is a value receiver, [Model.frameOverlays] is pure) so "the frame has been
// shown" is only knowable from Update. The same latch arms the ask_user pane below and every picker
// whose ⏎ answers a question the human must have read — the adoption pane and the two start-up
// migration offers, which raise themselves unasked (picker.latched); Esc
// stays live throughout, since the safe direction is never the one made harder to reach; ask.go the ask_user pane lifted out of model.go beside approval.go (ADR 0043) and
// shaped like it, both halves in one file — the fold that borrows the input box for a question
// ([Model.foldAskRequest]), the ask arm of the prompt's key rung ([Model.askKey]: ⏎, esc, and the
// keys the offering claims while that box is still empty, [Model.askChoiceKey]), the reply that sends the answer back and gives the box up
// ([Model.submitAnswer], [Model.checkedLabels], [Model.restoreAskDraft]) and the pane that paints
// the question with its choices ([Model.askPrompt], [askChoiceRows] and the row/line budgeting
// around them), so a choice can never be paintable and unreachable (the Model still owns the
// pending question, the highlight and the ticked set) — its sending ⏎ and click arming on the same
// latch as the approval pane's decision keys ([Model.openDecisionLatch]); notify.go what those two
// panes tell the terminal as they open, under `ui.notify` — a bell, an OSC 9 notification wrapped
// for tmux, both or nothing ([notifySequence]) — on the transition into awaiting only
// ([Model.notifyDecisionOpened]), and a Turn's end while the window is blurred
// ([Model.notifyTurnEnd]); commandrun.go the third cluster lifted out
// of model.go (ADR 0043) — what a
// recognised /command DOES ([Model.runCommand]'s three gates before the row's own
// commandSpec.run, the adapters a row names its verb through, the verbs with no file of their own
// — [Model.runContinue], [Model.runCompact], [Model.runVersion], [Model.runHelp] —
// [Model.startNewSession]'s session reset, [Model.launchExchange]'s worker start) beside the
// refusal an unknown line meets
// ([Model.refuseUnknownSlash]), the queue an idle-only line typed mid-run joins
// ([Model.queueCommand], drained by [Model.runDeferredCommands]) and the [Model.commandRunnable]
// gate both invocation routes share, while the parse that classifies the line and the table whose
// rows declare each verb stay in command.go and
// [Model.submit] stays with the input concern; engineholds.go who holds the engine — the
// [engineHold] set (worker, actuation, /bg launch, session load, record write, quitting, prebound,
// watching, git action),
// which overlap rather than exclude one another, the snapshot [Model.engineHolds] takes of it with
// the non-hold facts the gates also read, and the named questions asked of that snapshot
// (commandRunnable, canRunDeferred, canRebind, beatMayCount, canEditConfigExternally, canLaunchBg,
// quiescent, canResumeWorkflows, canWake, canStartMCPDials, canSwapTools, and the one Exchange hold
// question — refusingExchange over holdsRefusingExchange, with mayOpenExchange, canOpenWake and
// canRetryFlush — that all six Exchange openers ask at the head of their ladders: the typed message
// and the held-queue ⏎, /continue, /compact and the completion flush through
// [Model.exchangeRefusal], the wake through canOpenWake), and [Model.releaseEngine], the one release
// transition every fold that hands the engine back runs; heartbeat.go the fourth cluster lifted out of
// model.go beside them (ADR 0043) — the upstream heartbeat end to end (ADR 0024): the
// [heartbeatState] the footer and the send gate read, the tick chain that keeps it current
// ([Model.beatCmd], [Model.armBeat], [Model.beatTick]), the folds a beat, a failure or a
// /server switch lands in ([Model.foldBeat], [Model.foldBeatFailure], [Model.foldServerSwitch]),
// the re-binding an advertised model earns at a quiescent boundary ([rebindIntent],
// [Model.observeBinding], [Model.applyRebind], [Model.applyPendingRebind]) and the
// [Model.blockedUpstream] refusal the offline state is spent on (the Model still owns the
// [heartbeatState] field itself); gitstatus.go the footer's git poll — the [GitStatusHost] seam,
// the chain state the Model keeps ([gitState]), the git slot the session view holds ([gitSlot]), and
// the status and fetch chains that keep it current
// ([Model.refreshGit], [Model.armGitFetch], [Model.foldGitStatus], [Model.foldGitFetch]); gitactions.go
// the [GitActionsHost] seam the user's own fetch, pull, push, sync, switch and rebase run through (ADR 0108),
// and the git actions picker /git and a click on the footer's git segment open ([Model.openGitActions]):
// each action runs off the loop under holdGitAction and folds as [Model.foldGitActionDone]; mcpreconnect.go
// the [MCPHost] seam the live MCP servers reconnect through one by one (ADR 0109): Update's tail
// (mcpAfterFold, after wakeAfterFold and before busyAfterFold) runs each queued dial as a Cmd and
// commits the finished ones once the engine is free for a tool swap, writing each outcome's note and
// resolving the watched `mcp-servers` settings row (settleMCPRow), until a quit cancels the dials and
// stops both ([Model.stopMCP]);
// theme.go the palette, the
// marker glyphs, and the
// lipgloss styles, with colorscheme.go the routing half of the `/color-scheme` verb that swaps
// that palette under the running frame (status, pick, and the `export` that is the only way to
// get a built-in scheme onto disk to edit — internal/scheme owns what a scheme IS, ADR 0040);
// width.go the display-width authority the theme carries — one measure for the
// whole TUI, and it is whichever one the painter itself is using; inputaccent.go the
// resolve-gated inline accents the prompt box paints its
// "/id" and @file tokens with; editorgeometry.go the textarea mirrors ADR 0030 §6 exempts from
// that authority — [wrapRowStarts] and [runesWidth], [sanitizeInputLine], [cellToRuneOffset], and
// [inputContentRows], the row count the prompt box is sized to — beside the line editor's rune and
// byte offset arithmetic and [cellToRuneOffsetIn], the one painter-measured sibling;
// transcript.go the append-only scrollback model, blockfold.go the block-fold rule over it (the
// reader act each fold gesture states, [foldAct], answered by [transcript.applyFoldAct] alone; the
// one rule naming the fold that holds a block, [transcript.blockFoldBy]; and the setters under it),
// entrykind.go the
// [entryKind] enum beside the behaviour table every kind-keyed rule outside the paint switch reads
// — what a kind is called on the wire, whether it owns a block state, whether it is a host note,
// whether it may be cached, whether its header blinks, whether it heads a prompt — so a new kind is
// a const row and its table row, then a case in [renderEntryLines]; and transcriptbridge.go the
// projection between that scrollback and the neutral wire form a saved session record carries
// ([session.Entry] and its views, versioned in internal/session); sessions.go the /sessions history browser;
// fork.go the /fork verb — the picker over the prompts a session may be forked at, the cut it makes
// (the engine's state from the end, the scrollback prefix from the front) as one queued fork write
// behind the parent's idle Save, and the switch to the child through the browser's own resume fold
// when that write lands;
// schedule.go the /schedule surface — the status note, the cycle/mode/stop pickers and the notices
// the scheduler's own Events become, with every when-and-how decision left to internal/schedule,
// plus one of the two things this package publishes rather than renders: [Options.ReportActivity],
// the busy/idle fact the binary's Gate holds a due Firing on, computed by [Model.quiescent] (the
// hold set's question, which deliberately ignores the /bg launch and session-load holds — a Firing
// builds its own Agent, ADR 0033 decision 5) and sent from a defer in [Model.Update] so no fold
// can forget a transition (ADR 0033) — the other being [Options.ReportUpstream], the beat State
// behind the footer's verdict, which the binary refuses a due Firing on when it is absent, sent
// from heartbeat.go's crossings and its idle-folded State changes ([Model.reportUpstream]);
// autotitle.go the state machine behind a session's NAME — one cosmetic out-of-band completion
// ([Options.GenerateTitle]) fired at the first prompt's submit, in parallel with the Exchange it
// starts, which never reaches the Engine (ADR 0011), is not a Turn, enters no transcript, applies
// through Rename (the only writer of a stored title) or waits for the id that first Save mints, and
// is dropped without a word whenever it fails or a human has named the session first — plus /rename
// ([Model.runRename]), the human's half of that same machinery, which takes the name it is given or
// asks the model for one on demand and, being asked for rather than automatic, reports every
// outcome and outranks a title the human set a moment ago; sessionrule.go the session name the
// frame wears on its own top rule — the ▔ hairline above the status line, which carries the name
// centered in place of the rule runes it would otherwise draw there, and which is where
// [Model.topRule] gets both the name (the landed one, else the first prompt's heuristic, else none)
// and the cell arithmetic that centers and clips it; sidepanel.go the side panel's column (ADR 0110)
// — its width, the floors its gate keeps ([Model.panelShown]) and the rows it paints, hung off the
// rows above the session-name rule by View: docked beside the transcript slot, or, on a window under
// the gate, painted over the slot's right edge as the overlay ([Model.panelOverlaid], ADR 0111 D7)
// that navigation mode's panel region opens — by → or bare /panel — and every way out of that
// region closes; panelframe.go the column's horizontal geometry as one pure value
// ([newPanelGeometry]) — shown, overlayable or overlaid, docked and painted width, chrome, the
// slot's width, the cells a click and the grip land on and the width clamp — built from the window,
// the show mode, the width setting and the overlay request, never from the Model, which the
// sidepanel.go width helpers delegate to ([Model.panelGeometry]), and the column's one frame per
// View ([Model.newPanelFrame]) — that geometry, the sections painted once at its content width, their
// layout and the stops over it, which the paint and the cursor's row both read, and the column's one
// hit-test ([Model.panelHitAt], [panelFrame.at]) — cell, grip, pin and target — which the click and
// the hover ask off the gesture's snapshot, and the panel's paint memo ([panelMemo]) — the
// changed-files, tasks, MCP, sub-agents and usage sections, each repainted only when what it shows
// (a sub-agent's elapsed time as displayed, a running row's spinner frame, the usage fill) or its
// paint inputs move,
// and the two section settings' parses, held across frames; panelstops.go the column's stops ([Model.panelStops]) —
// the rows a click acts on, in paint order, each with its row span, its target and an identity
// (header, run, path, task card, usage, mcp) — through which the pointer resolves a body row and which
// navigation mode's cursor walks in the panel region (blockcursor.go); navmode.go that walk as one
// rule over two region adapters ([navRegion]: [transcriptRegion], [panelRegion]), resolved once per
// key ([Model.navigation]);
// recall.go prompt recall — the per-workspace list of sent inputs the box walks with ↑/↓, where
// this package owns only WHEN (one load at start-up, one fire-and-forget append per send) while
// internal/recall owns the file and cmd/apogee owns which directory and which workspace
// ([Options.Recall]); update_check.go the boot update notice — one [UpdateHost] question asked
// from Init off the Update loop, its answer kept on Options so every restatement of the start-up
// box keeps "<current> → <latest> · <command>" on the version row, while the lookup and the install
// detection stay in the binary (ADR 0031); picker.go the modal single-select overlay behind /model, /server and
// /sub-agents-server;
// listsurface.go the surface that overlay, the /sessions browser, the /settings key list with its
// two sub-lists and the "/" | "@" dropdown all ARE underneath their own wording — the [listCursor]
// value ({selected}) every one of them embeds and the key contract it carries (arrows by a per-pane
// wrap rule, esc, the ⏎ that lands on a row), which the two soft-modal DECISION panes (approval.go,
// ask.go) borrow the walk and the clamp of without the contract, the [listSurface] the picker and
// the browser FILTER through instead
// (that cursor plus the field typed into it, and the keys that type; the /settings key list filters
// with its cursor and a field side by side, its selection indexing its full rows), the filter that prunes the
// rows and maps a highlight back to what it names, and the one budget→render call behind every list
// pane — a pane's own body block, and the filter stated on its title row (ADR 0053) — and the WHEEL
// contract is the module's too ([listCursor.wheel], the package's one answer to what a notch does to
// a list overlay), where the clamp at the ends is unconditional however a pane answered [listWrap]
// for its keys, and the two panes that scroll a row WINDOW or a caret rather than a bare cursor
// (settingsWheel in mouse.go, reportWheel in reportpane.go) keep their own arithmetic;
// settings.go the /settings pane — the frame's one FULL-HEIGHT pane, listing every config key the
// binary resolved this run over one display seam ([SettingsHost.Rows]), claiming the whole
// transcript budget while it is open, and persisting ONE key per deliberate edit through
// [SettingsHost.Write] / [SettingsHost.Reset] — the renderer owning the idiom (⏎ toggles a bool,
// opens an enum's value sub-list or a string's caret buffer; backspace arms a reset a ⏎ confirms)
// while the binary owns the file AND what a key may hold: a value it refuses comes back as an error
// the row carries, with the buffer still open to correct. `mode` is the one edit that also applies
// live, through the Engine.SetMode seam Shift+Tab drives (ADR 0035);
// settingswatcher.go the two ways that same file changes from OUTSIDE the pane — a row's ⏎ opening
// the human's own editor on the key's line (foreground, which suspends the program; detached, which
// does not) and the binary's config watcher reporting a save made anywhere else — one round trip with
// two triggers, both re-reading through [ConfigHost.ReloadConfig] and both landing through the one apply
// loop, so a key edited in a terminal editor cannot take a different path from the same key edited in
// a GUI one (ADR 0041); settingsapply.go what a committed key then DOES — the armed reset (the one
// commit whose value is "remove the line"), the write, the live-apply router that turns a persisted
// value into an effect (the renderer-owned keys applied in-package because there is no engine on the
// other side of them, every other key out through the binary's dispatcher, which owns the schema —
// ADR 0037 decision 2), and the session's edit journal the row's edit marker and the value an edit
// starts from are both read off; uiprefapply.go the one module that applies a `ui.*` key on this
// screen — the value landed through domain.UIPrefs.Set, a follow-up row only for a key a widget must
// be told — the exported set of keys the renderer applies itself (AppliedSettingKeys), and the one
// door a screen gesture's change to a `ui.*` key is written back through (persistUIPref); and
// usage.go the /usage report — one row per agent of what this session has SPENT, read off the
// per-agent totals the folds already keep (the Model's for the main agent, each run head's for a
// delegate) rather than summed here, and the lightest pane in the frame: no filter, no selection,
// esc its only key; inspector.go the /inspect raw-protocol pane and the bounded ring behind it —
// the request bodies and response payloads the engine reports as domain.WireEvents while
// `ui.inspector` arms the capture, folded beside the transcript rather than into it (a wire record
// is not a conversation entry), shown in the /usage report's shape and paired request-to-reply
// within one run's wire stream (run id, depth, callID), since the one ring interleaves every run's traffic;
// reportpane.go the pane those two, /thinking, /advice and /mcp ARE — the reportPane value ({open, top,
// follow, raw}, the follow pinning /inspect, /thinking and /advice to the tail as the transcript
// is), the key contract, the dismiss, the budget→render path and the whole mouse family (rect,
// window, click, wheel), written once and named once — each kind one row of [reportRows] and one case of [Model.reportState] — with every rectangle in the transcript-side slot a
// lookup into the geometry View publishes while it stacks that slot (model.go) rather than a prefix
// sum of its own; panes.go the pane table — one [paneSpec] row per framePane ({name, slot, modal,
// open, render, key, keyOpen, text, click, wheel, hover, rank}, filled in init() and read at call time), which is
// what [Model.openPanes], the overlay builder and the transcript-side slot walk each iterate, and what
// the key precedence ([keyClaimOrder], through [paneClaimant]), the text walk ([Model.walkText]) and the pointer chain ([pointerPanes])
// read each pane's answers off — both chains derived in that same init() from each row's [paneRank] —
// so a pane is one row and the framePane order is the one order the frame both gives way and stacks in;
// pointershape.go the pointer-shape classifier — [Model.pointerShapeAt], which answers default, text or
// pointer for a frame point by walking the click chain's own order and asking each region the hit
// predicate its click handler decides by (a pane's hover, the footer controls' [Model.footerControlAt],
// the prompt's
// [Model.inputEditable] and [Model.pointInputRow], the transcript's [Model.pointTranscriptRow] and
// [Model.blockTargetAt]), never restating one; pointerprobe.go the OSC 22 capability probe — the
// query and its DA1 sentinel, the one verdict a session keeps — and the gate it opens with
// ui.pointer-shapes: [Model.mouseMode], all-motion tracking only while both hold; popup.go the one bordered pane every overlay — those five, the autocomplete
// dropdown, the ask and approval prompts — is painted through, and the [popupPlacement] it hands
// back with each paint is where the pointer READS that pane: which line the row block starts on and
// how many lines each row took, walked by [popupPlacement.rowAt], so the package holds one mapping
// from a painted line to a row and the click and the wheel cannot disagree about what is under the
// mouse; logo.go the embedded start-up wordmark;
// actuation.go the launcher-verb latch and the folds that close one out (ADR 0029) — at most one
// world-changing call in flight per address, narrated while it blocks, with the next Beat rather
// than the call's own return deciding what the world became, plus the start-up restore that enters
// that same latch with whatever Launch profile the binary says this server was left on
// ([LauncherHost.Restore], `remember-model:`); help.go the /help note — every verb of commandSpecs
// with its summary and the fixed key legend, spelled in the prompt box's vocabulary; skills.go the browsing half of the
// skill flow — the /skills report, and [Model.knownSkillID], the single predicate the parser, the
// inline accents and the merged "/" menu all resolve a token through, so the three can never
// disagree about what a skill is, with skillscmd.go the verb's own argument grammar beside it and
// the `export` form that writes a copy of a SHIPPED skill into the user's library, the only way one
// of the embedded four reaches an editor (ADR 0065); workspacepath.go the presentation-only shortening of the
// workspace root out of the paths a tool block NAMES (its target, and its own one-line summary)
// and out of nothing it QUOTES; paintcache.go the per-block paint memo that makes a streaming
// repaint cost the live tail instead of the whole scrollback — a VALIDATION cache nothing
// invalidates, safe exactly as long as [paintKey] keeps naming every input — which is why the
// painters take a stated record of what they may read ([paintInput]) and the key is derived from it,
// with the streaming preview's segment memo ([segmentMemo]) beside the block rows — the live buffer
// is no entry, so it is drawn markdown segment by segment and a frame draws only the segments a
// token moved, the memo emptied with the rows by every clear — and beside it the [frameKey] — every input of the WHOLE paint, stashed by refreshViewport and
// compared at the end of every Update ([Model.settle]) so a repaint is a consequence of a fold
// rather than a call each arm remembers, and the block-to-row index a paint keeps beside its lines
// ([paintedSegment], adr-0040-amend-1210) — which rows each block, the separator above it and every
// segment no block key names hold, partitioning the lines through the reserve — so a repaint can
// replace one segment's rows and keep the rest, as the stream-only splice replaces the preview's
// ([Model.splicedPaint]) and as every other repaint whose layout inputs, root, stage and paint cache
// stand re-lays only the blocks whose key moved, the separators beside them and the segments no key
// names, keeping every other block's rows ([Model.relayBase], [transcript.relayView]) — a cut to the
// cache ([paintCache.cuts]: a clear, or dropFrom's mid-list insertion) forcing the full walk;
// diagnostics.go the two hidden rendering-diagnostic seams (`--tui-trace`, which tees the
// renderer's exact bytes to a file as quoted strings a virtual terminal can replay, and
// `--tui-diag`, the log of what the terminal told the program about itself) — portable rather than
// Windows-only, off unless a path is named, and in the repo because the alternative was measuring a
// build against a patched bubbletea (ADR 0038);
// and the three Windows-only rules about the ground the painter stands on, each a `_windows.go`
// carrying the reasoning beside an `_other.go` no-op twin the six-target cross-build pins:
// environ_windows.go names the terminal (TERM=xterm-256color, COLORTERM=truecolor, into
// bubbletea's own environment slice and never the process's) because a Windows shell leaves TERM
// empty and an empty TERM hands ultraviolet noCaps, environ_other.go being the nil the rule
// collapses to wherever the shell names the terminal itself; syncoutput.go filters
// bubbletea's mode-2026 question out of the stream and carries the measurement behind declining
// it — ConPTY forwards the synchronized-output window EMPTY and re-serializes the frame outside
// it while the ask costs the cursor-hide flicker mitigation — with syncoutput_windows.go the
// real-terminal predicate that asks for the filter and syncoutput_other.go the false that leaves
// every other host on the mode it honours; and altscreen_windows.go sets
// DISABLE_NEWLINE_AUTO_RETURN on the
// primary buffer before [Run] claims the alternate one — the ghosting fix, since the console mode
// word is per screen buffer and a buffer without that flag rewrites the bare LF ultraviolet means
// "next row, same column" by into CR LF — returning the restore closure that gives the shell back
// the console mode it lent (ADR 0038), altscreen_other.go being the never-nil no-op restore that
// stands in where there is no console mode word to lend;
// toolview.go the tool CARD itself and the lifecycle that fills it (ADR 0043), beside
// toolregistry.go, which holds the presentation vocabulary the lifecycle reads — the [toolView] a
// call becomes, with the [detailLine]s a [detailKind] colours and the [toolBody] carrying them, built by [presentToolCall] the moment the call is seen (its body
// included, for the tools whose ARGUMENTS already say what the call will change) and completed by
// [toolView.enrichWithResult] when the result lands, both leaving through
// [toolView.finishDisplay] so the escape-strip ([toolView.sanitize]) and the workspace-relative
// spelling of the paths a card NAMES ([toolView.shortenPaths]) hold for every card rather than per
// producer, plus the run aggregation over them ([runAggregate]) that words what a whole GROUP of
// calls did by ADDING the typed stat values its members carry ([statValue]) rather than reading
// their wording back out of the slots they show;
// toolregistry.go that vocabulary itself, split off beside it (ADR 0043) — the OPEN, name-keyed
// [toolRegistry] whose one entry per tool carries its label, its active verb, the extractor that reads the target off the call's arguments, the prose detail
// extractor that stays the floor for a result carrying no typed summary, and the body renderers
// ([toolPresenter]), so a new tool is one entry rather than a control-flow statement to grow; and
// the per-tool hooks those entries point at — the stat that words the right-hand outcome slot, off
// the domain.ToolSummary the tool already reports where there is one and otherwise off the call's
// own arguments or off a fixed header in the tool's own output (the residue design call 14 leaves,
// stated beside the hooks), the target extractors that read the call's arguments, and the detail
// extractors that quote a summary-less result's first line;
// splitdiff.go the SPLIT reading of a diff body — the Edit regions a tool recorded
// (domain.EditRegion) arranged as two panes, each numbering its own file, with the width rule
// that says whether that reading fits at all ([splitDiffFits], splitPaneMinCols) and the gutter,
// wrap and padding that keep the two panes level (ADR 0052, docs/layout/split-diff-layout.md);
// it composes rows and paints no block, so WHICH reading a body gets — these panes or the
// stacked rows diffbody.go builds from the same regions — stays the painter's choice, made
// per paint against the width it holds;
// diffbody.go those bodies themselves — every row a change-shaped call renders (ADR 0043), beside
// that composer: the three edit tools' bodies derived from the call's own ARGUMENTS ([changedLines] over [editPair]s), with no file read and nothing guessed,
// and the two diff tools' regions walked back out of the output they print instead
// ([viewDiffRegions] through [diffRegionCutter]; [gitDiffRangeRegions] through [gitDiffWalk],
// which reads its numbers off the hunk headers git ELIDES the gaps between); plus
// [stackedDiffLines], the one builder of the narrow reading, so that reading cannot come to
// differ per tool, and [viewDiffBody], the coloured prose that is view_diff's floor once its
// output carries no tags at all;
// toolargs.go the ONE rendering of a call's own ARGUMENTS, which both surfaces that show them
// read rather than formatting the bytes themselves (ADR 0043) — [argumentDetails]' labelled
// lines, one `name:` per argument with the value's real lines hanging beneath it, showing a
// repeated key as the last-wins reading the executor will actually run ([orderedArgs],
// [lastWins]) instead of in wire order — a by-construction reading, since dispatch refuses a
// repeat whose two values DIFFER before the pane is ever asked (agent.prepareCall) — capping one value so a long `content` cannot evict the
// `path:` beside it and keeping that value's LAST line as well as its head ([argumentValueLines]),
// and hanging every argument-derived line at [argumentValueIndent] so nothing a model wrote can
// paint where a label of the surface's own lives; plus [resolvedPathNote], the one wording every
// decision surface discloses a redirected path with, and [parseArgs], the same bytes as the map
// the registry's target extractors read a field out of;
// wireargs.go the STORED reading of those same arguments, which no surface paints — [wireArgs],
// the bounded compact JSON a saved record keeps per tool call, dropping the write/edit tools'
// content keys (the card's own Regions already carry that edit, ADR 0052), spending a long value
// as its size rather than its bytes ([wireArgsFieldCap], [wireArgsCap]) and re-encoding through a
// map so the result is already what encodeTranscript's own Marshal would emit — sorted, escaped
// and byte-stable on the way to disk;
// textutil.go the generic helpers none of that display owns alone — [clipDetail] and
// [clipRunes], the flood bound they spend in runes rather than in the cells the screen bills
// ([detailClipRunes], which states why and names the probe that measured it), [plural]'s naive
// count, [firstLine] / [splitLines] and [clampInt], the range bound every caret, scroll and
// selection arithmetic in the package spends;
// sanitize.go the escape-stripping security seam every one of those surfaces passes untrusted text
// through before a cell of it is painted (ADR 0043) — [stripEscapes], the batch form
// [stripEscapesAll] a request's choices are sanitized in one call by, and [bidiControl], the
// reordering characters that go with the control ones, all three now one-line delegates onto
// internal/sanitize, which owns the set for the whole module; it is the invariant stated at the end
// of this file, given the file of its own that a seam referenced from two dozen call sites earns;
// the renderer itself is ten files rather than one, split along the seams the painters already
// had once the tool-display overhaul grew render.go past the house ~400-line guideline — a pure
// file move, nothing renamed and nothing reworded: render.go keeps the transcript walk
// ([transcript.renderView], [renderEntryLines]) and the [blockPaint] click-mark primitive under
// it; blocktarget.go the click map that primitive states — the kinds a line can be to a pointer
// ([targetKind]), the painter's own relative [lineMark] and the absolute [lineTarget] the walk
// resolves it to, given the file of its own that the one accounting the mouse and the block cursor
// both read had long earned (blocktarget_test.go is the suite named for it);
// subagentblock.go the run span, its railed frame and the collapsed sub-agent umbrella;
// workflowblock.go the block a launched Recipe's Workflow reports its run in (ADR 0087), folded
// from its WorkflowPhaseEvents and grown in place, which — like a fan_out call's card — heads the
// Workflow's item runs by the call they are bracketed under, each under a run head of its own
// (entryWorkflowItem) that opens as a delegation's — painted as a fan_out card's rows, and stood for
// by one row per stage under a Recipe block, live or resumed; workflow.go the session's background
// workflows (ADR 0089) — the rule that keeps their events out of the transcript, the activity board and the
// stall clock, the finish line their end writes, the wake that opens an Exchange on it once the
// session is idle, the status line's running and waiting readout, and the waiting approval or
// question it opens in the decision panes at idle and answers through the engine; workflows.go the
// /workflows view (ADR 0087 D5) — the session's workflows listed with their state and item counts,
// one opened to its stages and items, and an item opened read-only to its receipt, detail output and
// saved conversation, every read off the Update loop and refreshed on each workflow phase, with a
// workflow's detail answering ^x (stop it) and ^r (re-run its failed items); watch.go watch mode
// (ADR 0103) — another session painted live and read-only from its record's head and its Event
// journal, followed off the Update loop and folded through the eventMsg routing, behind an inert
// Engine, the parked session view and host every way out restores, the owner's own Msgs folded
// into that parked session meanwhile, the one allow-list gate every send, verb and engine
// setter meets while watching, and the owner's end — its hold probed on the follower's chain, the
// banner it shows, and ⏎ resuming a finished session of the watcher's own home;
// sessionview.go the sessionView the Model embeds — the whole session view a session boundary
// resets and a watch parks and swaps as one value through Model.swapSessionView;
// userblock.go the full-width prompt block and its skill-span accents; startupbox.go the startup
// banner beside the presented-block painter; toolblock.go the tool block and the super-group
// walk with the member rows they paint; groupsummary.go the umbrella's Group summary — the verb
// phrases, diffstat and failed/denied counts its header is worded from ([buildGroupSummary]), as
// styled segments a painter dresses; toolleader.go the leader row, the dotted leader and the
// promote-guard that flexes it; blockstate.go the [blockState] a painter is told and the
// predicates that decide what a collapsed block hides; toolbranch.go the ┝/┕ branch rows and the
// detail lines beneath them; toolbody.go the ONE painter those bodies are all drawn by — the
// [bodyFrame] value each of the five framing paths states its own frame in (what leads a detail
// line, what continues it, which tone it takes, how many rows one line may spend) and
// [bodyFrame.paint], which spends the wrap primitives per line in that shape; plus [paintToolBody],
// which puts ADR 0052's reading rule in front of that painter so the split-vs-stacked choice
// ([splitBody]) is made in ONE place rather than at each path that can reach it;
// wrap.go the hanging-wrap, clip and depth-rail primitives every
// painter above shares; boxdraw.go the box and join primitives beside it, lifted out of model.go
// (ADR 0043) — the width-authority squaring a painted row is finished with ([squareLine],
// [squareOnField]), the four-sided border the two boxed surfaces are drawn in ([drawBox],
// [drawTitledBox]), the two joins that stack the frame and hang the transcript's scrollbar in
// the painter's own measure rather than lipgloss's ([Model.joinFrame], [Model.joinScrollbar]) and
// the one thumb geometry both scroll bars are placed from ([scrollbarThumb]);
// and doc.go this narration.
//
// Invariant — the value-copied Model holds no self-referential no-copy type by value.
// [Model] is a value type with value-receiver Bubble Tea methods (ADR 0011), so the whole
// Model — every field it holds, recursively — is copied on every Update. A type that records
// a pointer to itself and checks it on use (strings.Builder, sync.Mutex/Once, bytes.Buffer's
// copyCheck-free but lock-like cousins) breaks under that copy: a strings.Builder held by
// value panics "illegal use of non-zero Builder copied by value" on the first write after a
// copy. Hold such a type by pointer, or use a plain value (the in-progress assistant buffer
// is a chunk list of plain strings — [streamBuf] — not a Builder, for exactly this reason;
// its appends are copy-on-write so a discarded copy leaves nothing behind either).
// TestModelNoBuilderByValue guards the
// strings.Builder case structurally — the behaviour is address-dependent and a behavioural
// test cannot reliably reproduce the panic.
//
// Invariant — a parallel subtest never shares a parent-built Model. The flip side of that copy:
// the Model's render memos (the prompt editor's rowCountMemo, the transcript's paint cache, …)
// are held by pointer so every copy shares them, and they carry no locks because production
// renders on the single Update goroutine. A test that builds a Model in the parent and hands it
// to subtests that call t.Parallel() — stepping it, rendering it or reading it through a method —
// writes those memos from several goroutines at once, and the race detector reports it. Each
// parallel subtest builds its own Model (a helper called inside the subtest, not a value closed
// over or carried in the case table); plain data a case only reads — paths, rows, strings — may
// still come from the parent.
//
// Invariant — the theme's styles are shared and immutable. The same copy that makes a Builder
// dangerous makes a large value expensive: every byte the Model holds by value is copied on every
// Update. The [theme]'s lipgloss styles are most of what it would otherwise hold, so they live in
// one [themeStyles] the theme reaches through an embedded pointer — `th.toolLabel` reads as it
// always did — and every copy of the Model shares that one value. Sharing is safe only because
// nothing writes it: [newTheme] builds it and no other code assigns a style field, takes a style's
// address or builds a themeStyles, while a scheme switch replaces the whole theme
// ([Model.applyColorScheme]) rather than editing the one the earlier copies still paint with. The
// by-value header keeps what moves at runtime — the width authority, the glyph set, the prompt
// padding — on each copy's own value. TestThemeStylesAreWrittenOnlyByNewTheme guards the writes,
// TestSchemeSwitchLeavesAnEarlierCopysStylesAlone the switch, and TestThemeHeaderFitsInAKilobyte the
// header's size. A zero theme (a Model{} literal in a test) holds a nil pointer and must reach no
// style.
//
// Invariant — the Model stays inside a 32 KiB by-value budget. Every byte the Model holds by value
// is copied on every Update, and past the compiler's 128 KiB stack-variable ceiling every inlined
// value-receiver call heap-allocates the whole copy; the budget keeps it well clear of both
// (TestModelFitsTheStack). Two rules keep it inside: exactly one textarea is held by value — the
// chat input's, on the embedded [promptEditor] — and no lipgloss.Style is held by value outside the
// two widgets that carry their own (the transcript's viewport and that one textarea's Styles);
// TestModelHoldsOneTextareaAndNoStyleByValue walks the Model's by-value type graph for both. A new
// style belongs in [themeStyles]. A new text field — a filter, a rename row, an editable value — is a
// [copyOnWriteField], never a [lineEditor] by value: the holder keeps the field's whole textarea
// behind one pointer and replaces it on every write ([copyOnWriteField.edit]), so each Model copy
// still has a field of its own, which is what a value field would have given it.
//
// Invariant — an arm mutates; Update's tail lays out and repaints. An Update arm writes the
// transcript, opens or closes a pane, writes the input box, and returns: it never calls
// [Model.layout] or [Model.refreshViewport] to make the frame agree with what it changed. That is
// the tail's job ([Model.settle], deferred by Update itself): a moved paint input — the transcript
// generation or its pure-append streamGen, the theme, the width, the scrollbar, a blink over an
// open call, the back hint ([frameKey]) — lays out, and under an unchanged paint a height gone stale — a pane's rows, the
// draft's rows — or the box's text width its overflow bar moved ([Model.freshenTranscriptClamp])
// lays out too, so every pane open and every editor write is carried by the tail rather than by a
// call each arm has to remember. An arm calls layout() (or refreshViewport) itself only when it
// READS geometry afterwards in the same arm — the offset, the widget's bottom, a placed pane's
// rows — and then says so beside the call, because what it reads has to be the frame it just made
// rather than the one the tail has yet to settle.
// Outside model.go "says so" is literal: a layout() or refreshViewport() call, on any receiver,
// carries a same-line "// geometry:" comment naming what the arm reads after it, and
// TestArmsLeaveLayoutToTail (settled_test.go) fails on one that does not.
// The positioning repaints keep their calls under that reading: a block toggle parks through
// [Model.parkAt] (an anchored block, whose fold writer always touched the generation, so the park
// finds its paint stale and repaints), the run view's [Model.pushView] (the one move in, which openRun lands
// through) and [Model.upRun] (a view landed or restored, runview.go), the child-addressed send's
// [Model.stageChildMessage] (follow-the-tail re-armed for the message just sent: a lay-out whose
// offset seat lands it at the tail, repainting only if the frame key moved, interject.go),
// and the claim walk's [Model.freshenTranscriptClamp] (a pane key answered with its height fresh
// for whatever the claimant reads next). A move that changes only where the reader stands — the
// block cursor following itself off the screen, a side-panel jump to a block — is no repaint at
// all: it parks through [Model.parkAt], which repaints only when the stored paint is stale
// ([Model.paintStale]), so a cursor step or a jump to an already-open block walks no scrollback
// (blockcursor.go, sidepanel.go). Everything else is a mutation and a return.
// TestMouseMotionNeverRepaints pins the one exemption the tail itself makes — mouse motion — and
// TestMouseMotionRepaintsADraggedSeparator how a side-panel separator drag keeps it: its motions
// move a target width and repaint nothing, and the settle Msg the first of them schedules lays the
// frame out at the latest, so the frame re-wraps once per settled burst (adr-0110-amend-1123).
//
// Invariant — untrusted text is escape-stripped at the SEAM it enters the view through, never
// at each producer. The frame is painted through ultraviolet's cell buffer, which drops most
// zero-width sequences but deliberately HONOURS OSC 8 hyperlinks and never resets the link state
// across cells or newlines — so one unterminated OSC 8 opener turns every remaining cell of the
// frame (the transcript below it, the input box, the footer) into a clickable link to an
// attacker's URL, which is aimed straight at ADR 0019's rung 0 ("cmd+click the path we print").
// The producers reaching those seams are the least trustworthy strings in the program: a hostile
// model owns every tool-call argument and message, a malicious repo owns file first lines, command
// output, filenames and SKILL.md front matter, and a session record on disk is sanitized by no
// codec on its Meta. Enumerating them per call site is exactly what failed before — several were
// missed — so the seams strip on every producer's behalf: [transcript.addNote],
// [transcript.addEphemeralNote], [transcript.addError], [transcript.addApproval] and
// [transcript.addToolResult]'s orphan branch for the scrollback, [toolView.sanitize] (run by
// [toolView.finishDisplay], which presentToolCall and enrichWithResult both leave through) for the
// tool card and everything derived from it (toolActivityVerb, the gist), each popupRow
// builder for the overlays, since the popup module strips
// nothing and truncates ANSI-preservingly, and [Model.footerContent] for the status footer, whose
// model id and effort default are the server's own text. The package's spelling of the strip lives in sanitize.go
// — [stripEscapes], its batch form [stripEscapesAll] and the [bidiControl] set they drop beside the
// control characters — but the strip ITSELF lives in internal/sanitize, a stdlib-only package the
// TUI, internal/title, internal/session and the headless CLI all call: the set was written out four
// times and the fourth copy had drifted, so it is now spelled once and a copy of it anywhere,
// this package included, is a bug. That package is where a seam that needs one goes to read the
// rule — an escape sequence goes whole, which characters go, which two stay, and why.
// stripEscapes is idempotent and allocation-free on text with nothing to rewrite — no escape
// sequence, no control character, no DEL, no bidi formatting character — so a producer that also
// strips costs nothing. TestTranscriptStripsTerminalEscapes and its siblings pin every
// one of those paths.
//
// The COMPOSER is that invariant's second door, and the "@" dropdown is what walks through it: an
// autocomplete row is not only shown, it is SPLICED, so an acItem carrying a stripped cell beside a
// raw value hands the escape to the input box on accept. What stops it there today is the bubbles
// textarea's own internal rune sanitizer rather than anything this package does — an undocumented
// third-party internal standing in for a seam — so fileSuggestions sanitizes the workspace path
// itself, once, before the row's value and cell are both derived from it. Nothing is lost to a second
// channel by that: an @ref resolves from the "@token" read back out of the composed text
// (refs.FileRefs → the loop's resolveFileRefs), never from the acItem, so display and resolution
// are one string and are sanitized once — which also keeps fileRefToken's promise that a row shows
// exactly what accepting it inserts, the property autocompleteExactMatch's ⏎-submits rule needs.
// A LINE or TAB break in that filename goes through the same door and is flattened at it
// (flattenField, the idiom skillRow already uses for its cells), because a kept "\n" is a dropdown
// row the workspace authored rather than the pane — in a pane whose rows are chosen with ⏎ — and a
// kept "\t" is re-expanded to spaces by the popup and again by the textarea, so the row would show
// one thing and insert another.
package tui
