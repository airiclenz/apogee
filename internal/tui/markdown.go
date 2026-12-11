package tui

import (
	"strings"
)

// ----------------------------------------------------------------------------
// Markdown rendering for assistant chat text
// ----------------------------------------------------------------------------
//
// Assistant messages arrive as markdown source; this file turns the small, common subset the
// transcript needs into styled physical lines: **bold**, <u>underline</u> (the one HTML pair it
// knows, because markdown has no underline of its own), # headings (bold white), `inline code`
// and ``` fenced blocks ``` (the scheme's `code` role), bullet/numbered lists, and GFM pipe tables
// — the last dispatched from the walk below into its companion mdtable.go, which draws them as aligned
// columns ruled by a faint │ and by a ─ under the header and between adjacent body rows, wrapping
// an over-wide cell inside its column rather than cutting it and falling back to plain paragraphs
// below a readable column floor, all under the same absolute width cap. It is a deliberately spare, lipgloss-only renderer (no syntax highlighting, no
// external dependency) — pure and table-testable, matching toolregistry.go's posture; render.go
// owns the marker and depth framing.
//
// Two properties keep it safe inside the existing line-oriented renderer. The styling is baked
// into the text as ANSI before wrapping, and the wrap helpers are SGR-aware (they re-emit a
// style across a soft-wrap boundary), so word-wrap arithmetic is unperturbed (render.go:204);
// and every width measure here strips ANSI, so the sticky-header scroll math still measures
// visible columns. Unterminated markup (a ` or ** or <u> or fence still streaming in) degrades to
// literal text, so a partially-streamed message never leaks an escape or breaks the layout.

// renderMarkdownBody renders an assistant message's markdown into styled physical lines at the
// content width — the columns inside the ✦ marker gutter; the caller re-attaches the marker via
// withMarker. Runs of two or more blank lines are collapsed to one first, over the whole text
// (collapseBlankRuns), so a padded message never opens a two- or three-row gap inside its own
// block. The lines are then cut into independent segments (markdownSegments) and each segment is
// rendered on its own (renderMarkdownSegment): joined, their output is what one walk over the whole
// body draws, byte for byte, which is what lets a segment's paint stand for itself. An empty
// message yields one empty line so its marker still shows (matching the old wrapText("")
// behaviour for a just-opened assistant buffer) — a rule of the joined body, never of a segment.
func renderMarkdownBody(th theme, text string, width int) []string {
	return renderMarkdownBodyThrough(nil, th, text, width)
}

// renderMarkdownBodyThrough is renderMarkdownBody with each segment's paint asked of memo
// ([segmentMemo.render]), which draws only the segments it does not already hold and, once the body
// is drawn, drops the ones this body did not use ([segmentMemo.sweep]). A nil memo draws every
// segment, which is renderMarkdownBody. The streaming preview is the one caller with a memo
// (previewBlock): its body is a new text on every frame, but only its last segments moved.
func renderMarkdownBodyThrough(memo *segmentMemo, th theme, text string, width int) []string {
	if width < 1 {
		width = 1
	}
	lines := collapseBlankRuns(strings.Split(text, "\n"))
	var out []string
	for _, seg := range markdownSegments(th, lines, width) {
		out = append(out, memo.render(th, seg, width)...)
	}
	memo.sweep()
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// mdSegment is one independently renderable run of a markdown body's source lines: lines is a
// sub-slice of the body, and inFence says whether the walk over the whole body stands inside a
// fenced code block where the segment starts — the one piece of state a segment cannot read off
// its own lines.
type mdSegment struct {
	lines   []string
	inFence bool
}

// markdownSegments cuts a markdown body's (already blank-collapsed) lines into the segments
// renderMarkdownSegment renders one at a time. A cut is made only where the walk over the whole
// body starts a block — every line inside a fenced code body counts, since renderCodeBlock renders
// each code line on its own — and only where the line above the cut leaves nothing for the walk to
// look ahead from: the walk is inside a fence there, or the line above carries no unescaped pipe
// (no table can start on it or run through it) and is no delimiter row (no one-column table can
// continue below it). Cutting at every such boundary makes a segment's render a function of its
// own lines, its fence state and the width alone.
//
// The fence state is the walk's own, never a separate fence toggle: a fence-shaped line inside a
// table that fits is a table row, not a fence. Where a table fits therefore matters only when a
// fence-shaped line sits among the piped lines, so a run of piped or delimiter lines with no
// fence-shaped line among them is stepped over whole — every walk through it, fitting or not,
// starts its next block at the run's end, outside any fence, and no cut inside it is safe — and
// only a run that does carry a fence-shaped line asks renderTable whether its tables fit.
func markdownSegments(th theme, lines []string, width int) []mdSegment {
	var segs []mdSegment
	start, startInFence := 0, false
	inFence := false
	for i := 0; i < len(lines); {
		if i > start && safeSegmentCut(lines[i-1], inFence) {
			segs = append(segs, mdSegment{lines: lines[start:i], inFence: startInFence})
			start, startInFence = i, inFence
		}
		if !inFence {
			if end, ok := plainPipedRun(lines, i); ok {
				i = end
				continue
			}
		}
		i, inFence = markdownStep(th, lines, i, inFence, width)
	}
	if start < len(lines) {
		segs = append(segs, mdSegment{lines: lines[start:], inFence: startInFence})
	}
	return segs
}

// safeSegmentCut reports whether a segment may end after prev, the walk standing inside a fence
// (inFence) or outside one at the line below it.
func safeSegmentCut(prev string, inFence bool) bool {
	if inFence {
		return true
	}
	if hasUnescapedPipe(prev) {
		return false
	}
	_, delimiter := parseDelimiterRow(prev)
	return !delimiter
}

// plainPipedRun reports whether lines[i] opens a run of lines that each carry an unescaped pipe or
// parse as a delimiter row, none of them fence-shaped, and returns where that run ends.
func plainPipedRun(lines []string, i int) (int, bool) {
	j := i
	for ; j < len(lines); j++ {
		line := lines[j]
		if !hasUnescapedPipe(line) {
			if _, delimiter := parseDelimiterRow(line); !delimiter {
				break
			}
		}
		if isFence(line) {
			return 0, false
		}
	}
	return j, j > i
}

// markdownStep is one step of the walk renderMarkdownSegment takes, without the rendering: from
// lines[i], with the walk inside a fence or not, it returns the index of the next step and whether
// the walk is inside a fence there. Inside a fence each line is a step of its own.
func markdownStep(th theme, lines []string, i int, inFence bool, width int) (int, bool) {
	line := lines[i]
	switch {
	case inFence:
		return i + 1, !isFence(line) // a fence line closes the block; a code line stays inside it
	case isFence(line):
		return i + 1, true
	case isHeading(line):
		return i + 1, false
	}
	if tbl, span, ok := matchTableBlock(lines, i); ok {
		if _, fits := renderTable(th, tbl, width); fits {
			return i + span, false
		}
	}
	return i + 1, false
}

// renderMarkdownSegment renders one segment's lines at the content width. It walks them block by
// block: fenced code blocks, ATX headings, pipe tables, bullet/numbered list items, then plain
// paragraphs — a segment that starts inside a fence first renders its lines up to the closing
// fence as code. The table matcher is offered a line before the list matcher, which would
// otherwise read a delimiter row written without outer pipes ("- | -") as a bullet; a block that
// is no table — or is one the width cannot fit — falls through to the paragraph path, which is
// what it rendered as before tables existed.
func renderMarkdownSegment(th theme, seg mdSegment, width int) []string {
	lines := seg.lines
	var out []string
	i := 0
	if seg.inFence {
		code, next := fencedCode(lines, 0)
		out = append(out, renderCodeBlock(th, code, width)...)
		i = next
	}
	for ; i < len(lines); i++ {
		line := lines[i]
		switch {
		case isFence(line):
			// The body runs to the closing fence or EOF (an unterminated fence — mid-stream — still
			// renders what has arrived). The fence lines themselves are dropped.
			code, next := fencedCode(lines, i+1)
			out = append(out, renderCodeBlock(th, code, width)...)
			i = next - 1 // the loop's own i++ steps past the closing fence
		case isHeading(line):
			out = append(out, renderHeadingLine(th, headingText(line), width)...)
		default:
			if tbl, span, ok := matchTableBlock(lines, i); ok {
				if rendered, fits := renderTable(th, tbl, width); fits {
					out = append(out, rendered...)
					i += span - 1 // the loop's own i++ steps past the block's last line
					continue
				}
			}
			if li, ok := matchListItem(line); ok {
				out = append(out, renderListItem(th, li, width)...)
				continue
			}
			out = append(out, renderParagraphLine(th, line, width)...)
		}
	}
	return out
}

// fencedCode returns a fenced block's code lines from lines[from] up to the closing fence or EOF,
// and the index just past the closing fence (len(lines) at EOF, where there is none to skip).
func fencedCode(lines []string, from int) ([]string, int) {
	j := from
	for j < len(lines) && !isFence(lines[j]) {
		j++
	}
	if j < len(lines) {
		return lines[from:j], j + 1
	}
	return lines[from:j], j
}

// collapseBlankRuns returns lines with every run of two or more blank lines reduced to the first
// of them — a paragraph break is one empty row, never three. Fenced code blocks are exempt: a
// blank line between two statements is part of the code and survives verbatim, so the walk toggles
// on each fence line and copies the interior untouched (the same alternating fence boundaries
// renderMarkdownBody itself walks, including an unterminated fence still streaming in).
func collapseBlankRuns(lines []string) []string {
	out := make([]string, 0, len(lines))
	inFence, prevBlank := false, false
	for _, ln := range lines {
		switch {
		case isFence(ln):
			inFence = !inFence
			prevBlank = false
		case inFence:
			// code: verbatim, and it never arms the collapse for the line after the fence
		case blankLine(ln):
			if prevBlank {
				continue
			}
			prevBlank = true
		default:
			prevBlank = false
		}
		out = append(out, ln)
	}
	return out
}

// renderParagraphLine styles one ordinary line's inline spans and word-wraps it to width,
// preserving the line's own break. A blank line stays blank (one empty line).
func renderParagraphLine(th theme, line string, width int) []string {
	return wrapText(th, renderInline(th, line), width)
}

// renderHeadingLine renders a heading: its text bold white, word-wrapped to width. Inline markup
// inside a heading is not re-parsed — headings rarely carry it, and a nested span's reset would
// cut the heading's own SGR run short.
func renderHeadingLine(th theme, text string, width int) []string {
	wrapped := wrapText(th, text, width)
	out := make([]string, len(wrapped))
	for i, seg := range wrapped {
		out[i] = th.mdHeading.Render(seg)
	}
	return out
}

// renderListItem renders a list item: its marker (bullet glyph or source number) plus the
// inline-styled item text, word-wrapped with a hanging indent so continuation lines align under
// the text (hangingPrefixes leaves the marker unstyled and is ANSI-aware for the styled text).
func renderListItem(th theme, li listItem, width int) []string {
	return hangingPrefixes(th, li.indent+li.marker, renderInline(th, li.text), width)
}

// renderCodeBlock renders a fenced code block's body: each source line indented two columns and
// styled in the code colour, hard-wrapped (not reflowed) so the code's own line structure
// survives. A blank source line stays blank.
//
// Tabs are expanded before the wrap measures them, for the reason expandTabs (render.go) states:
// th.mdCodeBlock.Render rewrites a TAB into four spaces on its way past, after this wrap has
// counted it as nothing, so a tab-indented line — a Go snippet, a Makefile recipe — used to come
// back four cells per tab over the width the block was given, and the viewport folded it into two
// painted rows, breaking exactly the line structure the hard wrap is here to keep. This is the one
// wrapped surface that does not go through wrapText, which settles its own tabs; the hard wrap it
// uses instead is the whole point of the block, so the expansion is done here rather than by
// borrowing the reflow.
func renderCodeBlock(th theme, code []string, width int) []string {
	const indent = "  "
	cw := max(1, width-len(indent))
	var out []string
	for _, cl := range code {
		for _, seg := range strings.Split(th.measure.Hardwrap(expandTabs(cl), cw, true), "\n") {
			out = append(out, indent+th.mdCodeBlock.Render(seg))
		}
	}
	return out
}

// renderInline styles the inline spans in one logical line: `code` (the scheme's `code` role),
// **bold** and <u>underline</u>. Code spans win over both (no bold and no <u> is parsed inside a code span),
// matching CommonMark's code-span precedence. An unterminated ` or ** or <u> is emitted literally so a
// mid-stream line renders cleanly.
//
// <u> is the one HTML tag this renderer knows, and it is matched as exact lowercase bytes: markdown
// has no underline of its own (CommonMark spends __ on strong emphasis), so the tag is the only
// spelling a model reaches for. <U>, <u > and every other tag fall through to the literal default
// branch untouched — recognising one pair is not the start of an HTML parser.
func renderInline(th theme, s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		switch {
		case s[i] == '`':
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				b.WriteString(th.mdCode.Render(s[i+1 : i+1+end]))
				i += 1 + end + 1
				continue
			}
			b.WriteByte(s[i])
			i++
		case strings.HasPrefix(s[i:], "**"):
			if end := strings.Index(s[i+2:], "**"); end >= 0 {
				b.WriteString(th.mdBold.Render(s[i+2 : i+2+end]))
				i += 2 + end + 2
				continue
			}
			b.WriteString("**")
			i += 2
		case strings.HasPrefix(s[i:], "<u>"):
			if end := strings.Index(s[i+3:], "</u>"); end >= 0 {
				b.WriteString(th.mdUnderline.Render(s[i+3 : i+3+end]))
				i += 3 + end + 4
				continue
			}
			b.WriteString("<u>")
			i += 3
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

// withMarker re-attaches a leading marker to an already-rendered block: the marker leads the
// first line and a same-width blank indent leads the rest, so a multi-line assistant body stays
// aligned under its ✦ marker (the hanging indent of layout.md). It is hangingPrefixes for lines
// that are already wrapped and styled.
func withMarker(th theme, marker string, lines []string) []string {
	if len(lines) == 0 {
		lines = []string{""}
	}
	indent := strings.Repeat(" ", th.measure.Width(marker))
	out := make([]string, len(lines))
	for i, ln := range lines {
		if i == 0 {
			out[i] = marker + ln
		} else {
			out[i] = indent + ln
		}
	}
	return out
}

// ----------------------------------------------------------------------------
// Block matchers
// ----------------------------------------------------------------------------

// isFence reports whether line opens or closes a fenced code block: ``` (optionally followed by a
// language tag) after any leading spaces.
func isFence(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " "), "```")
}

// isHeading reports whether line is an ATX heading: one to six # then a space.
func isHeading(line string) bool {
	t := strings.TrimLeft(line, " ")
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	return n >= 1 && n <= 6 && n < len(t) && t[n] == ' '
}

// headingText returns a heading line's text with the # markers (and surrounding space) stripped.
func headingText(line string) string {
	return strings.TrimSpace(strings.TrimLeft(line, " #"))
}

// listItem is a parsed list line: any leading indentation, the marker to show ("• " for a bullet
// or the source number plus its "." / ")" for an ordered item), and the item's text.
type listItem struct {
	indent string
	marker string
	text   string
}

// matchListItem reports whether line is a bullet (- * +) or numbered (1. / 1)) item and returns
// its rendered marker and text. Leading whitespace is preserved so nested items keep their indent.
func matchListItem(line string) (listItem, bool) {
	rest := strings.TrimLeft(line, " ")
	indent := strings.Repeat(" ", len(line)-len(rest))
	// Bullet: a single - * or + followed by a space.
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && rest[1] == ' ' {
		return listItem{indent: indent, marker: glyphBullet + " ", text: strings.TrimLeft(rest[2:], " ")}, true
	}
	// Numbered: one or more digits, then . or ), then a space.
	d := 0
	for d < len(rest) && rest[d] >= '0' && rest[d] <= '9' {
		d++
	}
	if d > 0 && d+1 < len(rest) && (rest[d] == '.' || rest[d] == ')') && rest[d+1] == ' ' {
		return listItem{indent: indent, marker: rest[:d+1] + " ", text: strings.TrimLeft(rest[d+2:], " ")}, true
	}
	return listItem{}, false
}
