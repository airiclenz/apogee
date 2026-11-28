package pdfparse

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/testtime"
)

// maxBlockEntries is the most entries a fixture puts in one codespace, bfchar or bfrange block:
// the most a conforming CMap holds, and far inside what one block may keep on the stack
// (MaxStack/3 bfrange entries).
const maxBlockEntries = 100

// linearDecode is cmap.Decode as it was before the lookup index: a scan of every bfchar, then
// every bfrange, in append order. It is the oracle the indexed Decode must agree with.
func linearDecode(m *cmap, raw string) string {
	var r []rune
Parse:
	for len(raw) > 0 {
		for n := 1; n <= 4 && n <= len(raw); n++ {
			for _, space := range m.space[n-1] {
				if space.low <= raw[:n] && raw[:n] <= space.high {
					text := raw[:n]
					raw = raw[n:]
					for _, bfchar := range m.bfchar {
						if len(bfchar.orig) == n && bfchar.orig == text {
							r = append(r, []rune(utf16Decode(bfchar.repl))...)
							continue Parse
						}
					}
					for _, bfrange := range m.bfrange {
						if len(bfrange.lo) == n && bfrange.lo <= text && text <= bfrange.hi {
							if bfrange.dst.Kind() == String {
								s := bfrange.dst.RawString()
								if bfrange.lo != text {
									b := []byte(s)
									b[len(b)-1] += text[len(text)-1] - bfrange.lo[len(bfrange.lo)-1]
									s = string(b)
								}
								r = append(r, []rune(utf16Decode(s))...)
								continue Parse
							}
							if bfrange.dst.Kind() == Array {
								n := text[len(text)-1] - bfrange.lo[len(bfrange.lo)-1]
								v := bfrange.dst.Index(int(n))
								if v.Kind() == String {
									r = append(r, []rune(utf16Decode(v.RawString()))...)
									continue Parse
								}
							}
							r = append(r, noRune)
							continue Parse
						}
					}
					r = append(r, noRune)
					continue Parse
				}
			}
		}
		r = append(r, noRune)
		raw = raw[1:]
	}
	return string(r)
}

// cmapBlock returns one `N beginX … endX` block of a CMap program, X being codespacerange,
// bfchar or bfrange.
func cmapBlock(operator string, entries ...string) string {
	return fmt.Sprintf("%d begin%s\n%s\nend%s\n", len(entries), operator, strings.Join(entries, "\n"), operator)
}

// cmapBlocks splits entries into blocks of at most maxBlockEntries.
func cmapBlocks(operator string, entries []string) []string {
	var blocks []string
	for start := 0; start < len(entries); start += maxBlockEntries {
		blocks = append(blocks, cmapBlock(operator, entries[start:min(start+maxBlockEntries, len(entries))]...))
	}
	return blocks
}

// cmapProgram returns a ToUnicode CMap program made of blocks.
func cmapProgram(blocks ...string) string {
	return "begincmap\n" + strings.Join(blocks, "") + "endcmap\n"
}

// fourByteCodes returns count entries built by entry from the four-byte codes first, first+1, ….
func fourByteCodes(first, count int, entry func(code string) string) []string {
	entries := make([]string, count)
	for i := range entries {
		entries[i] = entry(fmt.Sprintf("<%08X>", first+i))
	}
	return entries
}

// mustReadCmap reads program as a ToUnicode CMap and fails the test when readCmap drops it.
func mustReadCmap(t *testing.T, program string) *cmap {
	t.Helper()

	m := readCmap(programStream(t, program))
	if m == nil {
		t.Fatal("readCmap dropped the CMap")
	}
	return m
}

func TestCmapDecode_MatchesTheLinearScan(t *testing.T) {
	t.Parallel()

	// readCmap pops a block's entries last first, so within one block the LAST listed entry
	// comes first in append order, and across blocks the earlier block does.
	m := mustReadCmap(t, cmapProgram(
		cmapBlock("codespacerange", "<0000> <FFFF>"),
		cmapBlock("bfchar", "<0001> <0061>", "<0002> <0062>", "<0001> <0078>"), // a duplicate inside a block
		cmapBlock("bfchar", "<0002> <0079>"),                                   // a duplicate across blocks
		cmapBlock("bfrange",
			"<0010> <0012> <0041>", "<0013> <0015> <0044>", // adjacent ranges
			"<0020> <002F> [<0030> <0031> <0032>]", // an array shorter than its range
			"<0181> <0182> <0070>",                 // nested inside a later, outer range
		),
		cmapBlock("bfrange", "<0100> <01FF> <0100>"),                         // the outer range
		cmapBlock("bfrange", "<0141> <0141> <0061>"),                         // nested inside an earlier, outer range
		cmapBlock("bfrange", "<0300> <0305> <0041>", "<0300> <0305> <0061>"), // duplicate ranges inside a block
		cmapBlock("bfrange", "<0600> <05FF> <0041>"),                         // hi below lo: covers nothing
		cmapBlock("bfrange", "<0041> <42> <0061>"),                           // a hi narrower than its lo
	))

	var input strings.Builder
	for code := 0; code < 0x0700; code++ {
		input.WriteString(string([]byte{byte(code >> 8), byte(code)}))
	}
	input.WriteString("\x41\x00\x41\xFF\x42\x00\xFF\xFF")
	input.WriteString("\x07") // a trailing byte no codespace range is wide enough for

	if got, want := m.Decode(input.String()), linearDecode(m, input.String()); got != want {
		t.Errorf("Decode disagrees with the linear scan:\n got %q\nwant %q", got, want)
	}
	if got := m.Decode("\x00\x50"); got != "p" {
		t.Errorf("Decode(<0050>) through the narrow-hi range = %q, want %q", got, "p")
	}
}

func TestCmapDecode_CostIndependentOfEntryCount(t *testing.T) {
	// Serial: the claim is a wall-clock bound, so no parallel test shares the CPU with it.
	const entries = 100_000
	const half = entries / 2
	// inputBytes is sized so the linear scan this test bites on — every one of the 100 000 entries
	// compared for each four-byte character — takes about ten times the budget under -race on a
	// Raspberry Pi 5 (about 20 s; about 4 s without -race), while the index takes milliseconds.
	// A 1 MiB input would keep the linear scan running past the go test timeout.
	const inputBytes = 16 << 10
	budget := testtime.Budget(2 * time.Second)

	blocks := []string{cmapBlock("codespacerange", "<00000000> <FFFFFFFF>")}
	blocks = append(blocks, cmapBlocks("bfchar", fourByteCodes(0, half, func(code string) string {
		return code + " <0041>"
	}))...)
	blocks = append(blocks, cmapBlocks("bfrange", fourByteCodes(half, half, func(code string) string {
		return code + " " + code + " <0042>"
	}))...)
	m := mustReadCmap(t, cmapProgram(blocks...))

	// Every character is a code no entry maps, the linear scan's worst case.
	input := strings.Repeat("\xFF", inputBytes)
	start := time.Now()
	got := m.Decode(input)
	elapsed := time.Since(start)

	if want := strings.Repeat(string(noRune), inputBytes/4); got != want {
		t.Errorf("Decode of %d unmapped codes = %d bytes, want %d noRune characters", inputBytes/4, len(got), inputBytes/4)
	}
	if elapsed > budget {
		t.Errorf("Decode of %d bytes through %d entries took %v, past the %v budget", inputBytes, entries, elapsed, budget)
	}
}

func TestReadCmap_DropsACMapPastTheEntryCap(t *testing.T) {
	t.Parallel()

	codespace := cmapBlock("codespacerange", "<00000000> <FFFFFFFF>")
	// bfAndRangeEntries returns a program of chars bfchar and ranges bfrange entries.
	bfAndRangeEntries := func(chars, ranges int) string {
		blocks := []string{codespace}
		blocks = append(blocks, cmapBlocks("bfchar", fourByteCodes(0, chars, func(code string) string {
			return code + " <0041>"
		}))...)
		blocks = append(blocks, cmapBlocks("bfrange", fourByteCodes(chars, ranges, func(code string) string {
			return code + " " + code + " <0042>"
		}))...)
		return cmapProgram(blocks...)
	}
	// codespaceRanges returns a program of count one-code codespace ranges and one bfchar entry.
	codespaceRanges := func(count int) string {
		blocks := cmapBlocks("codespacerange", fourByteCodes(0, count, func(code string) string {
			return code + " " + code
		}))
		return cmapProgram(append(blocks, cmapBlock("bfchar", "<00000000> <0041>"))...)
	}

	const ranges = 72 // the bfrange entries beside the bfchar ones, so blocks span both kinds
	cases := []struct {
		name        string
		program     string
		wantDropped bool
	}{
		{name: "bfchar and bfrange at maxCmapEntries",
			program: bfAndRangeEntries(maxCmapEntries-ranges, ranges), wantDropped: false},
		{name: "bfchar and bfrange one past maxCmapEntries",
			program: bfAndRangeEntries(maxCmapEntries-ranges, ranges+1), wantDropped: true},
		{name: "codespace ranges at maxCmapCodespaceRanges",
			program: codespaceRanges(maxCmapCodespaceRanges), wantDropped: false},
		{name: "codespace ranges one past maxCmapCodespaceRanges",
			program: codespaceRanges(maxCmapCodespaceRanges + 1), wantDropped: true},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			m := readCmap(programStream(t, testCase.program))
			if isDropped := m == nil; isDropped != testCase.wantDropped {
				t.Errorf("readCmap dropped the CMap = %v, want %v", isDropped, testCase.wantDropped)
			}
		})
	}
}
