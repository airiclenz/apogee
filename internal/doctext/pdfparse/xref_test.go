package pdfparse

import (
	"bytes"
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
)

// absurdSubsectionEnd is far past what any fixture here can hold, yet small enough that an
// unbounded parse grows the cross-reference table to ~64 MB and still fits in memory — so the
// allocation ceiling fails when the bound breaks, rather than the box.
const absurdSubsectionEnd = 2000000

// previousXrefOffset is a stand-in a cross-reference stream's dictionary writes for the offset
// of the stream before it, for its /Prev; xrefStreamsPDF replaces it once the offset is known.
const previousXrefOffset = "{previous}"

// catalogPDFHeader opens every fixture here: a header, then the catalog, object 1 0, at offset 9.
const catalogPDFHeader = "%PDF-1.5\n1 0 obj\n<< /Type /Catalog >>\nendobj\n"

// xrefTablePDF returns a document holding the catalog and the classic cross-reference section
// section: everything from `xref` up to `startxref`.
func xrefTablePDF(t *testing.T, section string) []byte {
	t.Helper()

	var document bytes.Buffer
	document.WriteString(catalogPDFHeader)
	xref := document.Len()
	document.WriteString(section)
	fmt.Fprintf(&document, "startxref\n%d\n%%%%EOF\n", xref)
	return padForTrailerScan(t, document.Bytes())
}

// xrefStream is one cross-reference stream of a fixture: the dictionary entries beside /Type,
// /Root and /Length, and the stream's body.
type xrefStream struct {
	dictionary string
	body       string
}

// xrefStreamsPDF returns a document holding the catalog and streams, oldest first, numbered from
// 2; startxref names the last. A dictionary's previousXrefOffset names the stream before it.
func xrefStreamsPDF(t *testing.T, streams ...xrefStream) []byte {
	t.Helper()

	var document bytes.Buffer
	document.WriteString(catalogPDFHeader)
	previous, newest := 0, 0
	for index, stream := range streams {
		newest = document.Len()
		dictionary := strings.ReplaceAll(stream.dictionary, previousXrefOffset, fmt.Sprint(previous))
		fmt.Fprintf(&document, "%d 0 obj\n<< /Type /XRef /Root 1 0 R %s /Length %d >>\nstream\n%s\nendstream\nendobj\n",
			index+2, dictionary, len(stream.body), stream.body)
		previous = newest
	}
	fmt.Fprintf(&document, "startxref\n%d\n%%%%EOF\n", newest)
	return padForTrailerScan(t, document.Bytes())
}

// padForTrailerScan fails a fixture shorter than the 100 bytes NewReader reads its trailer from.
func padForTrailerScan(t *testing.T, document []byte) []byte {
	t.Helper()

	if len(document) < 100 {
		t.Fatalf("fixture is %d bytes, want at least 100: NewReader reads the last 100", len(document))
	}
	return document
}

// xrefTableEndingPast returns a document whose classic table ends with a one-entry subsection
// reaching past objects beyond the document's size in bytes: 0 ends it exactly there.
func xrefTableEndingPast(t *testing.T, past int) []byte {
	t.Helper()

	build := func(start int) []byte {
		return xrefTablePDF(t, fmt.Sprintf("xref\n0 2\n0000000000 65535 f \n0000000009 00000 n \n"+
			"%d 1\n0000000009 00000 n \ntrailer\n<< /Size 999 /Root 1 0 R >>\n", start))
	}
	size := len(build(100))
	document := build(size - 1 + past)
	if len(document) != size {
		t.Fatalf("fixture is %d bytes once its subsection start is written, want %d", len(document), size)
	}
	return document
}

// xrefRow encodes one /W [1 4 1] cross-reference stream row.
func xrefRow(kind byte, field2 int, field3 byte) string {
	return string([]byte{kind, byte(field2 >> 24), byte(field2 >> 16), byte(field2 >> 8), byte(field2), field3})
}

// TestNewReader_RefusesAnXrefSubsectionPastItsBound MEASURES that a subsection reaching past its
// bound — the document's size for a classic table, /Size for a stream's /Index — is refused
// before the table grows to it, by the subsection bound and not by some later error. Unbounded,
// a table fixture's parse reads its one well-formed entry and grows the table to the subsection's
// far end, and the stream fixture reads rows from nothing until it indexes past the table it
// sized from /Size and panics.
//
// The allocation is measured in this serial test — no t.Parallel(), so no sibling's allocations
// land in the delta.
func TestNewReader_RefusesAnXrefSubsectionPastItsBound(t *testing.T) {
	const (
		// A refusal costs a few kibibytes; eight mebibytes is thousands of times that and still
		// an eighth of the ~64 MB table an unbounded parse grows, so the ceiling bites.
		allocCeiling = 8 << 20
	)

	cases := []struct {
		name     string
		document []byte
	}{
		{
			name: "a table subsection starting past the document's size",
			document: xrefTablePDF(t, fmt.Sprintf("xref\n%d 1\n0000000009 00000 n \n"+
				"trailer\n<< /Size 1 /Root 1 0 R >>\n", absurdSubsectionEnd)),
		},
		{
			// The count, not the start, is absurd: a compare that adds wraps 1+MaxInt64 negative
			// and lets the subsection through, yet the parse then fails on the missing second
			// entry instead of growing the table toward MaxInt64, so the case bites safely.
			name: "a table subsection whose start plus count wraps int64",
			document: xrefTablePDF(t, fmt.Sprintf("xref\n1 %d\n0000000009 00000 n \n"+
				"trailer\n<< /Size 2 /Root 1 0 R >>\n", int64(math.MaxInt64))),
		},
		{
			name: "a zero-width stream /Index far past /Size",
			document: xrefStreamsPDF(t, xrefStream{
				dictionary: fmt.Sprintf("/Size 1 /W [0 0 0] /Index [0 %d]", absurdSubsectionEnd),
			}),
		},
		{
			name:     "a table subsection ending one object past the document's size",
			document: xrefTableEndingPast(t, 1),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var reader *Reader
			var err error
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			recovered := panicOf(func() {
				reader, err = NewReader(bytes.NewReader(testCase.document), int64(len(testCase.document)))
			})
			runtime.ReadMemStats(&after)

			if recovered != nil {
				t.Fatalf("NewReader panicked with %v, want an error", recovered)
			}
			if err == nil || !strings.Contains(err.Error(), "reaches past") {
				t.Errorf("NewReader returned reader %v and error %v, want the subsection refused", reader != nil, err)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated > allocCeiling {
				t.Errorf("refusing the subsection allocated %d bytes, want under %d: the table grew to it",
					allocated, allocCeiling)
			}
		})
	}
}

func TestNewReader_ReadsXrefSubsectionsWithinTheirBound(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		document []byte
	}{
		{
			name: "a table of several subsections",
			document: xrefTablePDF(t, "xref\n0 2\n0000000000 65535 f \n0000000009 00000 n \n"+
				"5 1\n0000000009 00000 n \ntrailer\n<< /Size 6 /Root 1 0 R >>\n"),
		},
		{
			name:     "a table subsection ending exactly at the document's size",
			document: xrefTableEndingPast(t, 0),
		},
		{
			// The older stream declares no /Size, which reads as 0: its rows are bounded by the
			// newest stream's /Size, which sized the table, not by its own.
			name: "a Prev stream without /Size whose /Index lies within the newest /Size",
			document: xrefStreamsPDF(t,
				xrefStream{
					dictionary: "/W [1 4 1] /Index [0 2]",
					body:       xrefRow(0, 0, 255) + xrefRow(1, 9, 0),
				},
				xrefStream{
					dictionary: "/Size 4 /W [1 4 1] /Index [2 2] /Prev " + previousXrefOffset,
					body:       xrefRow(0, 0, 0) + xrefRow(0, 0, 0),
				}),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			reader, err := NewReader(bytes.NewReader(testCase.document), int64(len(testCase.document)))
			if err != nil {
				t.Fatalf("NewReader returned %v, want the document opened", err)
			}
			if got := reader.Trailer().Key("Root").Key("Type").Name(); got != "Catalog" {
				t.Errorf("Root /Type = %q, want Catalog: the cross-reference entry for object 1 was lost", got)
			}
		})
	}
}

// TestXrefSubsectionFits_ComparesWithoutAdding pins the bound's arithmetic over the numbers a
// fixture cannot safely hand the parser: a start near MaxInt64 that slipped past would grow the
// table toward it.
func TestXrefSubsectionFits_ComparesWithoutAdding(t *testing.T) {
	t.Parallel()

	const bound = 100
	cases := []struct {
		name     string
		start, n int64
		want     bool
	}{
		{name: "a subsection ending at the bound", start: 99, n: 1, want: true},
		{name: "an empty subsection at the bound", start: bound, n: 0, want: true},
		{name: "a subsection one past the bound", start: 100, n: 1},
		{name: "a start at MaxInt64", start: math.MaxInt64, n: 1},
		{name: "a count at MaxInt64", start: 1, n: math.MaxInt64},
		{name: "a negative start", start: -1, n: 1},
		{name: "a negative count", start: 0, n: -1},
		{name: "a start at MinInt64 with a count at MaxInt64", start: math.MinInt64, n: math.MaxInt64},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if got := xrefSubsectionFits(testCase.start, testCase.n, bound); got != testCase.want {
				t.Errorf("xrefSubsectionFits(%d, %d, %d) = %v, want %v",
					testCase.start, testCase.n, bound, got, testCase.want)
			}
		})
	}
}
