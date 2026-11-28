package doctext

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"crypto/md5"
	"crypto/rc4"
	"encoding/ascii85"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/adler32"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pdf "github.com/airiclenz/apogee/internal/doctext/pdfparse"
	"github.com/airiclenz/apogee/internal/testtime"
)

// readPDFFixture returns the bytes of a committed PDF under testdata. The fixtures are
// hand-built minimal documents rather than generated at test time, so what the parser is fed
// here is exactly the bytes a reviewer can read in the repository.
func readPDFFixture(t *testing.T, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

// TestIsPDF pins detection to the content sniff and nothing else: the signature decides, and a
// buffer too short to carry it is not a PDF rather than a panic.
func TestIsPDF(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		data []byte
		want bool
	}{
		{name: "real pdf fixture", data: readPDFFixture(t, "minimal.pdf"), want: true},
		{name: "signature alone", data: []byte("%PDF-"), want: true},
		{name: "plain text", data: []byte("Hello Apogee, this is not a PDF.\n"), want: false},
		{name: "empty input", data: nil, want: false},
		{name: "shorter than the marker", data: []byte("%PD"), want: false},
		{name: "signature not at the start", data: []byte(" %PDF-1.4"), want: false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := IsPDF(testCase.data)

			if got != testCase.want {
				t.Fatalf("IsPDF(%q) = %v, want %v", truncateForMessage(testCase.data), got, testCase.want)
			}
		})
	}
}

// TestExtractPDF_ReturnsTheTextWithAPageMarker is the success path: a one-page document
// comes back as its own text behind a single "[Page 1]" marker line, with the page count the
// header will quote.
func TestExtractPDF_ReturnsTheTextWithAPageMarker(t *testing.T) {
	t.Parallel()

	data := readPDFFixture(t, "minimal.pdf")

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != 1 {
		t.Errorf("pages = %d, want 1", pages)
	}
	if !strings.Contains(text, "Hello Apogee") {
		t.Errorf("text %q does not contain the fixture's words", text)
	}
	if got := strings.Count(text, "[Page 1]"); got != 1 {
		t.Errorf("text has %d [Page 1] markers, want 1 — text: %q", got, text)
	}
	if lines := strings.Split(text, "\n"); lines[0] != "[Page 1]" {
		t.Errorf("first line = %q, want the marker alone on its line", lines[0])
	}
}

// TestExtractPDF_ReportsAScannedDocument covers a document that parses cleanly and carries
// no text operators at all — the scan case, whose message must send the model to the user for a
// text version rather than leave it guessing.
func TestExtractPDF_ReportsAScannedDocument(t *testing.T) {
	t.Parallel()

	data := readPDFFixture(t, "notext.pdf")

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != pdfNoTextMessage {
		t.Fatalf("failMessage = %q, want the no-extractable-text message", failMessage)
	}
	if strings.Contains(failMessage, "may be corrupted or encrypted") {
		t.Errorf("failMessage = %q, want the scan message rather than the document-level failure", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
}

// TestExtractPDF_ReportsAZeroPageDocumentAsUnreadable covers the document the reader accepts
// and cannot walk: its page tree yields no pages at all. Nothing was read from the file, so the
// model must be told it is unreadable — telling it the document is a scan would send it to the
// user for a "text version" of a file that never parsed.
func TestExtractPDF_ReportsAZeroPageDocumentAsUnreadable(t *testing.T) {
	t.Parallel()

	data := readPDFFixture(t, "nopages.pdf")

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	// The cause is the guard's own literal, so this also pins that the guard is the path taken
	// rather than pdf.NewReader's error path, which words the same message with its own cause.
	if !strings.Contains(failMessage, "the document has no pages") {
		t.Fatalf("failMessage = %q, want the zero-page cause the guard supplies", failMessage)
	}
	if !strings.Contains(failMessage, "may be corrupted or encrypted") {
		t.Errorf("failMessage = %q, want the could-not-extract message", failMessage)
	}
	if strings.Contains(failMessage, "likely scanned images") {
		t.Errorf("failMessage = %q, want it NOT to report a scan", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
}

// TestExtractPDF_ReportsUnreadableBytes feeds the parser input it cannot make sense of. The
// parser's ancestor panics on malformed documents, so this asserts both halves of the contract:
// the model gets the could-not-extract sentence, and nothing escapes as a panic.
func TestExtractPDF_ReportsUnreadableBytes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		data []byte
	}{
		{name: "signature then garbage", data: []byte("%PDF-1.4\n\x00\x01\x02 not a document at all \xff\xfe")},
		{name: "signature alone", data: []byte("%PDF-")},
		{name: "truncated document", data: readPDFFixture(t, "minimal.pdf")[:120]},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			text, pages, failMessage := ExtractPDF(context.Background(), testCase.data, 0)

			if !strings.HasPrefix(failMessage, "could not extract text from this PDF:") {
				t.Fatalf("failMessage = %q, want the could-not-extract message", failMessage)
			}
			if !strings.Contains(failMessage, "ask the user for a text version") {
				t.Errorf("failMessage = %q, want it to name the way out", failMessage)
			}
			if text != "" || pages != 0 {
				t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
			}
		})
	}
}

// TestPDFAnnotation pins the header annotation's exact wording across the page count: exactly
// one page reads "1 page", every other count reads "N pages", and every count carries the
// read-only hint. Both headers that quote a document — read_file's [File: …] line and the @file
// block's Referenced file line — are built from this string, so these literals are what the
// model actually reads; zero is in the table because the function treats it as plural and
// nothing else asserts that branch.
func TestPDFAnnotation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		pages int
		want  string
	}{
		{name: "zero pages reads as plural", pages: 0, want: "PDF, 0 pages; extracted text, read-only"},
		{name: "one page reads as singular", pages: 1, want: "PDF, 1 page; extracted text, read-only"},
		{name: "two pages reads as plural", pages: 2, want: "PDF, 2 pages; extracted text, read-only"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := PDFAnnotation(testCase.pages)

			if got != testCase.want {
				t.Errorf("PDFAnnotation(%d) = %q, want %q", testCase.pages, got, testCase.want)
			}
		})
	}
}

// truncateForMessage keeps a failure message readable when the input under test is a whole
// document rather than a short literal.
func truncateForMessage(data []byte) string {
	const limit = 32

	if len(data) <= limit {
		return string(data)
	}
	return string(data[:limit]) + "…"
}

// hostilePDF assembles a syntactically correct PDF around the object BODIES it is given: the
// signature, one numbered object per body, a cross-reference table with real offsets, and a
// trailer naming object 1 as the catalog. It exists so a test can hand the parser a document
// whose CONTENT is hostile — a /Count no page tree could satisfy, a /Kids entry pointing at its
// own node, more pages than any bound allows — without the parser rejecting the file as
// malformed first, which would prove nothing about the bounds.
func hostilePDF(t *testing.T, objects ...string) []byte {
	t.Helper()

	var document bytes.Buffer
	document.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for index, body := range objects {
		offsets = append(offsets, document.Len())
		fmt.Fprintf(&document, "%d 0 obj\n%s\nendobj\n", index+1, body)
	}

	xref := document.Len()
	fmt.Fprintf(&document, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&document, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&document, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(objects)+1, xref)
	return document.Bytes()
}

// contentStream renders one page's text as a content-stream object body. /Length must be the
// stream's exact byte count or the parser reads the wrong span, so it is computed rather than
// written by hand.
func contentStream(text string) string {
	body := contentBody(text)
	return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(body), body)
}

// contentBody renders one page's text as the operators of a content stream.
func contentBody(text string) string {
	return "BT\n/F1 24 Tf\n72 720 Td\n(" + text + ") Tj\nET"
}

// deflatedStream renders body as a FlateDecode stream object body — the way every real producer
// writes page content — with the extra dictionary entries it is given spliced in before /Length.
func deflatedStream(t *testing.T, body string, entries ...string) string {
	t.Helper()

	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write([]byte(body)); err != nil {
		t.Fatalf("deflate the stream body: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the deflater: %v", err)
	}
	return flateStreamObject(compressed.Bytes(), entries...)
}

// deflatedZeros returns the deflated form of `inflated` zero bytes, streamed through the
// deflater in chunks so the test never holds the inflated bytes itself: eighty mebibytes of
// zeros deflate to about eighty kibibytes, which is exactly the shape of a decompression bomb.
//
// The deflate is done once per size and kept ([zeroBombs]): it is deterministic, it costs about
// fourteen seconds of CPU per eighty mebibytes under -race, and a dozen fixtures ask for the same
// two sizes. Every caller gets its own copy, so no fixture can reach another's bytes.
func deflatedZeros(t *testing.T, inflated int) []byte {
	t.Helper()

	entry, _ := zeroBombs.LoadOrStore(inflated, &zeroBomb{})
	bomb := entry.(*zeroBomb)
	bomb.once.Do(func() { bomb.deflated, bomb.err = deflateZeros(inflated) })
	if bomb.err != nil {
		t.Fatalf("deflate %d zero bytes: %v", inflated, bomb.err)
	}
	return bytes.Clone(bomb.deflated)
}

// zeroBombs holds [deflatedZeros]' fixtures by inflated size, each a *zeroBomb.
var zeroBombs sync.Map

// zeroBomb is one size's deflated zeros, made by whichever test asks for that size first. The error
// is kept beside the bytes rather than failed on inside the once, so every test asking for a size
// that could not be made fails on its own goroutine.
type zeroBomb struct {
	once     sync.Once
	deflated []byte
	err      error
}

// deflateZeros is [deflatedZeros]' deflate itself.
func deflateZeros(inflated int) ([]byte, error) {
	const chunk = 1 << 16

	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	zeros := make([]byte, chunk)
	for written := 0; written < inflated; written += chunk {
		if _, err := writer.Write(zeros[:min(chunk, inflated-written)]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close the deflater: %w", err)
	}
	return compressed.Bytes(), nil
}

// flateStreamObject wraps deflated bytes as a stream object body whose dictionary names
// /FlateDecode, with any extra entries — a /Type, a /Subtype, a /DecodeParms — written first.
func flateStreamObject(deflated []byte, entries ...string) string {
	dictionary := strings.Join(append(append([]string{}, entries...),
		fmt.Sprintf("/Length %d /Filter /FlateDecode", len(deflated))), " ")
	return fmt.Sprintf("<< %s >>\nstream\n%s\nendstream", dictionary, deflated)
}

// textObjectsStream renders one page whose text is written as one text object (BT … ET) per
// run — the shape a producer emits when it positions every word or every wrapped line itself,
// and the shape that hands the parser one fragment per line.
func textObjectsStream(runs ...string) string {
	var body strings.Builder
	for _, run := range runs {
		fmt.Fprintf(&body, "BT\n/F1 24 Tf\n72 720 Td\n(%s) Tj\nET\n", run)
	}
	return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", body.Len(), body.String())
}

// onePagePDF builds a one-page document around the content-stream object it is given.
func onePagePDF(t *testing.T, stream string) []byte {
	t.Helper()

	return hostilePDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]"+
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
		stream)
}

// textPagesPDF builds a document with one text-carrying page per string, behind a flat page
// tree. Flat is right for a handful of pages and wrong for thousands — see treePagesPDF.
func textPagesPDF(t *testing.T, pageTexts ...string) []byte {
	t.Helper()

	count := len(pageTexts)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	kids := make([]string, 0, count)
	streams := make([]string, 0, count)
	for index, text := range pageTexts {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+index))
		objects = append(objects, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]"+
			" /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 4+count+index))
		streams = append(streams, contentStream(text))
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), count)
	return hostilePDF(t, append(objects, streams...)...)
}

// treePagesPDF builds a document of count tiny text pages behind a NESTED page tree — the shape
// a real producer emits at this size, and the shape the PAGE CAP has to be tested against. A flat
// /Kids array of two thousand entries costs the parser a linear scan per page lookup, so the read
// budget would trip long before the page cap did and the test would pin the wrong bound.
//
// Object numbers: 1 the catalog, 2 the font, 3 the content stream every page shares, then the
// leaf pages and the internal nodes above them, root last — so the catalog names the root
// directly instead of the tree having to end up at a fixed number.
func treePagesPDF(t *testing.T, count int) []byte {
	t.Helper()

	const branching = 8

	if count < 2 {
		t.Fatalf("treePagesPDF needs at least two pages to have a tree, got %d", count)
	}

	parents := make(map[int]int)
	kids := make(map[int][]int)
	beneath := make(map[int]int)
	next := 4
	level := make([]int, 0, count)
	for range count {
		beneath[next] = 1
		level = append(level, next)
		next++
	}
	for len(level) > 1 {
		above := make([]int, 0, len(level)/branching+1)
		for start := 0; start < len(level); start += branching {
			chunk := level[start:min(start+branching, len(level))]
			parent := next
			next++
			for _, child := range chunk {
				parents[child] = parent
				beneath[parent] += beneath[child]
			}
			kids[parent] = chunk
			above = append(above, parent)
		}
		level = above
	}

	objects := make([]string, next-1)
	objects[0] = fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", level[0])
	objects[1] = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"
	objects[2] = contentStream("apogee")
	for object := 4; object < next; object++ {
		objects[object-1] = pageTreeObject(object, parents, kids, beneath)
	}
	return hostilePDF(t, objects...)
}

// pageTreeObject renders one node of treePagesPDF's page tree: an internal /Pages node when it
// has children, a leaf /Page otherwise. Only the root has no /Parent.
func pageTreeObject(object int, parents map[int]int, kids map[int][]int, beneath map[int]int) string {
	parent := ""
	if above, nested := parents[object]; nested {
		parent = fmt.Sprintf(" /Parent %d 0 R", above)
	}

	children, internal := kids[object]
	if !internal {
		return fmt.Sprintf("<< /Type /Page%s /MediaBox [0 0 612 792]"+
			" /Resources << /Font << /F1 2 0 R >> >> /Contents 3 0 R >>", parent)
	}

	refs := make([]string, 0, len(children))
	for _, child := range children {
		refs = append(refs, fmt.Sprintf("%d 0 R", child))
	}
	return fmt.Sprintf("<< /Type /Pages%s /Kids [%s] /Count %d >>",
		parent, strings.Join(refs, " "), beneath[object])
}

// TestExtractPDF_CapsAPhantomPageCount is the measured attack (audit 2026-08-25, C-07): 240 bytes
// declaring ten million pages behind an EMPTY page tree, which cost 51 s and ~142 GiB of churn
// before the walk was bounded. Every page lookup answers with a null page, so the page cap alone
// would still walk two thousand of them — it is the consecutive-blank run that stops this one.
//
// It does not run in parallel: testing.AllocsPerRun measures the whole process, so a concurrent
// test's allocations would be counted here.
func TestExtractPDF_CapsAPhantomPageCount(t *testing.T) {
	// A bounded walk of this document measures ~1 350 allocations, nearly all of them the parse
	// itself. The ceiling is loose on purpose: what it has to catch is the walk that believes the
	// /Count, which allocates by the million.
	const allocCeiling = 5000

	data := readPDFFixture(t, "phantompages.pdf")

	start := time.Now()
	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)
	elapsed := time.Since(start)

	if failMessage != pdfNoTextMessage {
		t.Fatalf("failMessage = %q, want the no-extractable-text message", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
	if elapsed > 2*time.Second {
		t.Errorf("extraction took %s on a 240-byte document, want it bounded", elapsed)
	}
	if allocs := testing.AllocsPerRun(3, func() {
		ExtractPDF(context.Background(), data, 0)
	}); allocs > allocCeiling {
		t.Errorf("allocations per extraction = %.0f, want at most %d: the walk sized itself off /Count",
			allocs, allocCeiling)
	}
}

// TestExtractPDF_RefusesAnAbsurdXrefSize pins the guard that runs BEFORE the parser (F-25) on a
// classic trailer: a document naming four billion objects is refused on the declared count alone.
// The fixture is a real, otherwise-readable document with only that number rewritten, so the
// refusal can come from nothing but the declared count.
//
// It asserts the refusal and nothing about allocation: a classic xref/trailer table is grown by
// append as its rows are read, so an UNREFUSED parse of this fixture allocates nothing
// proportional to /Size and a ceiling here could never fail. The allocation the guard prevents is
// measured where the parser does size a table from the declared count — the xref stream, in
// TestExtractPDF_RefusesAnAbsurdSizeInAnXrefStreamAllocation.
func TestExtractPDF_RefusesAnAbsurdXrefSize(t *testing.T) {
	t.Parallel()

	readable := readPDFFixture(t, "minimal.pdf")
	data := bytes.Replace(readable, []byte("/Size 6"), []byte("/Size 4000000000"), 1)
	if bytes.Equal(data, readable) {
		t.Fatalf("the fixture's trailer no longer spells /Size 6; the test rewrites nothing")
	}

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if !strings.HasPrefix(failMessage, "could not extract text from this PDF:") {
		t.Fatalf("failMessage = %q, want the could-not-extract message", failMessage)
	}
	if !strings.Contains(failMessage, "declares 4000000000 objects in") {
		t.Errorf("failMessage = %q, want it to name the declared object count", failMessage)
	}
	if !strings.Contains(failMessage, fmt.Sprintf("in %d bytes", len(data))) {
		t.Errorf("failMessage = %q, want it to name the file's own length beside the count", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
}

// xrefStreamPDF assembles a document whose ONLY cross-reference section is an xref stream
// declaring size objects: startxref points at the /Type /XRef stream object, so the parser takes
// the readXrefStream path, which allocates its table as make([]xref, size) before it reads a row.
// The stream is uncompressed with /W [1 2 1] and carries a single row, so neither the inflate
// budget nor the field-width bound in preflightPDF has anything to refuse — only the declared
// count can stop the parse.
func xrefStreamPDF(t *testing.T, size int) []byte {
	t.Helper()

	const crossReferenceRow = "\x00\x00\x00\x00"
	var document bytes.Buffer
	document.WriteString("%PDF-1.5\n")
	document.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	document.WriteString("2 0 obj\n<< /Type /Pages /Kids [] /Count 0 >>\nendobj\n")
	xref := document.Len()
	fmt.Fprintf(&document, "3 0 obj\n<< /Type /XRef /Size %d /W [1 2 1] /Root 1 0 R /Length %d >>"+
		"\nstream\n%s\nendstream\nendobj\n", size, len(crossReferenceRow), crossReferenceRow)
	fmt.Fprintf(&document, "startxref\n%d\n%%%%EOF\n", xref)
	return document.Bytes()
}

// TestExtractPDF_RefusesAnAbsurdSizeInAnXrefStreamAllocation MEASURES that the /Size guard runs
// before the parser allocates, on the one path where the declared count sizes an allocation up
// front: readXrefStream's make([]xref, size), about 32 bytes an entry. Two million entries is far
// above what this few-hundred-byte file could hold, so the guard refuses it, yet small enough that
// an unrefused parse allocates ~64 MB and still fits in memory — so the ceiling below fails if the
// guard ever stops running first, rather than passing because the parse could not have allocated.
//
// The allocation is measured in this serial test — no t.Parallel(), so no sibling's allocations
// land in the delta.
func TestExtractPDF_RefusesAnAbsurdSizeInAnXrefStreamAllocation(t *testing.T) {
	const (
		declared = 2000000
		// The refusal costs a couple of kibibytes; eight mebibytes is thousands of times that and
		// still an eighth of the ~64 MB table an unrefused parse would allocate, so the ceiling
		// stays true as the toolchain drifts and still bites if the guard is bypassed.
		allocCeiling = 8 << 20
	)

	data := xrefStreamPDF(t, declared)
	if len(data) >= declared {
		t.Fatalf("fixture is %d bytes, want it smaller than the %d objects it declares", len(data), declared)
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)
	runtime.ReadMemStats(&after)

	if !strings.Contains(failMessage, fmt.Sprintf("declares %d objects in", declared)) {
		t.Errorf("failMessage = %q, want the refusal naming the xref stream's declared count", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > allocCeiling {
		t.Errorf("refusing the xref stream allocated %d bytes, want under %d: the xref table was sized from the declared count",
			allocated, allocCeiling)
	}
}

// absurdSizeRefusal is the exact failMessage refuseAbsurdObjectCount returns for a document of
// data that declares the object count quoted.
func absurdSizeRefusal(quoted string, data []byte) string {
	return fmt.Sprintf(pdfUnreadableFormat, fmt.Sprintf(pdfAbsurdSizeFormat, quoted, len(data)))
}

// assertRefusedWithin extracts data and fails unless the result is exactly the want refusal and
// the extraction allocated no more than ceiling bytes. The allocation is measured across the
// call, so its caller must be serial — no t.Parallel() — or a sibling's allocations land in it.
func assertRefusedWithin(t *testing.T, data []byte, want string, ceiling uint64) {
	t.Helper()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)
	runtime.ReadMemStats(&after)

	if failMessage != want {
		t.Errorf("failMessage = %q, want %q", failMessage, want)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > ceiling {
		t.Errorf("refusing the document allocated %d bytes, want under %d: the xref table was grown first",
			allocated, ceiling)
	}
}

// TestExtractPDF_RefusesAnAbsurdXrefSubsection MEASURES that an xref-table subsection header is
// read beside /Size: the parser grows its table to a subsection's start+count before it reads an
// entry, so a header in a few-hundred-byte file can size the agent's memory as a /Size can. Each
// fixture rewrites only the minimal fixture's table — its /Size stays 6 — and the refusal quotes
// where the subsection ends. Two million objects is far beyond the file yet small enough that an
// unrefused table grows to ~64 MB and still fits, so the ceiling bites rather than the box.
//
// Serial: the allocation is measured, so no t.Parallel().
func TestExtractPDF_RefusesAnAbsurdXrefSubsection(t *testing.T) {
	const allocCeiling = 8 << 20

	readable := readPDFFixture(t, "minimal.pdf")
	cases := []struct {
		name     string
		rewrites [][2]string
		quoted   string
	}{
		{"a subsection starting past the file",
			[][2]string{{"xref\n0 6\n", "xref\n2000000 1\n"}}, "2000001"},
		{"a later subsection counting past the file",
			[][2]string{{"trailer\n", "6 2000000\ntrailer\n"}}, "2000006"},
		{"a start at the int64 limit",
			[][2]string{{"xref\n0 6\n", "xref\n9223372036854775807 1\n"}}, "9223372036854775808"},
		{"a start too long for int64",
			[][2]string{{"xref\n0 6\n", "xref\n99999999999999999999 1\n"}}, "99999999999999999999"},
		// The walk crosses the entries as tokens: a fixed 20-byte skip lands mid-line after
		// 19-byte lines and never reaches the second header.
		{"a later subsection after 19-byte entry lines",
			[][2]string{{" n \n", " n\n"}, {"trailer\n", "6 2000000\ntrailer\n"}}, "2000006"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := readable
			for _, rewrite := range tc.rewrites {
				rewritten := bytes.ReplaceAll(data, []byte(rewrite[0]), []byte(rewrite[1]))
				if bytes.Equal(rewritten, data) {
					t.Fatalf("the fixture no longer spells %q; the test rewrites nothing", rewrite[0])
				}
				data = rewritten
			}

			assertRefusedWithin(t, data, absurdSizeRefusal(tc.quoted, data), allocCeiling)
		})
	}
}

// xrefIndexPDF assembles xrefStreamPDF's document with a cross-reference stream whose /W and
// /Index are the ones given and whose /Size, 4, is possible — so only the /Index pairs can be
// refused. A /W of [1 2 1] carries xrefStreamPDF's single row; any other width carries none.
func xrefIndexPDF(t *testing.T, widths, index string) []byte {
	t.Helper()

	row := ""
	if widths == "[1 2 1]" {
		row = "\x00\x00\x00\x00"
	}
	var document bytes.Buffer
	document.WriteString("%PDF-1.5\n")
	document.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	document.WriteString("2 0 obj\n<< /Type /Pages /Kids [] /Count 0 >>\nendobj\n")
	xref := document.Len()
	fmt.Fprintf(&document, "3 0 obj\n<< /Type /XRef /Size 4 /W %s /Index %s /Root 1 0 R /Length %d >>"+
		"\nstream\n%s\nendstream\nendobj\n", widths, index, len(row), row)
	fmt.Fprintf(&document, "startxref\n%d\n%%%%EOF\n", xref)
	return document.Bytes()
}

// TestExtractPDF_RefusesAnAbsurdXrefIndex MEASURES the stream half of the subsection guard: an
// xref stream's /Index pairs grow the table exactly as table headers do, and with /W [0 0 0] the
// growth reads no row at all. The refusal quotes where the pair ends.
//
// Serial: the allocation is measured, so no t.Parallel().
func TestExtractPDF_RefusesAnAbsurdXrefIndex(t *testing.T) {
	const allocCeiling = 8 << 20

	cases := []struct {
		name, widths, index, quoted string
	}{
		{"an index counting past the file", "[1 2 1]", "[0 2000000]", "2000000"},
		{"an index with zero-width rows", "[0 0 0]", "[0 2000000]", "2000000"},
		{"a second pair starting at the int64 limit", "[1 2 1]", "[0 1 9223372036854775807 1]", "9223372036854775808"},
		{"a start too long for int64", "[1 2 1]", "[99999999999999999999 1]", "99999999999999999999"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := xrefIndexPDF(t, tc.widths, tc.index)

			assertRefusedWithin(t, data, absurdSizeRefusal(tc.quoted, data), allocCeiling)
		})
	}
}

// TestAbsurdObjectCount_RefusesOnlyPastTheBound pins the subsection and /Index reads at their
// edges: a declaration ending exactly at the bound is possible, one object more is not, and only
// what the lexer reads as an `xref` table or a /Type /XRef /Index is a declaration at all.
func TestAbsurdObjectCount_RefusesOnlyPastTheBound(t *testing.T) {
	t.Parallel()

	xrefStream := func(dictionary string) string {
		return "1 0 obj\n<< " + dictionary + " /Length 0 >>\nstream\n\nendstream\nendobj\n"
	}
	cases := []struct {
		name  string
		data  string
		bound int64
		want  string
	}{
		{"a subsection ending at the bound", "xref\n4 6\n", 10, ""},
		{"a subsection one past the bound", "xref\n4 6\n", 9, "10"},
		{"the tail of startxref", "startxref\n100 200\n", 50, ""},
		{"a name spelled xref", "/xref 100 200\n", 50, ""},
		{"a longer keyword", "xrefs\n100 200\n", 50, ""},
		{"an index ending at the bound", xrefStream("/Type /XRef /Size 1 /Index [4 6]"), 10, ""},
		{"an index one past the bound", xrefStream("/Type /XRef /Size 1 /Index [4 6]"), 9, "10"},
		{"an index outside an xref stream", xrefStream("/Type /Foo /Index [100 200]"), 50, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := absurdObjectCount([]byte(tc.data), tc.bound); got != tc.want {
				t.Errorf("absurdObjectCount(%q, %d) = %q, want %q", tc.data, tc.bound, got, tc.want)
			}
		})
	}
}

// incrementalPDF builds a two-revision document the way an incremental update writes one: the
// whole first revision, `startxref … %%EOF` included, then the update's objects, its own table
// and a trailer whose /Prev names the first table. The update adds object 1000 — a page content
// stream — and redefines page 4 to show it, so text from the update proves both tables were read.
//
// The update's first object is 1000, written straight after the first %%EOF, and the first
// revision's content stream pads the file so that its table sits more than 1000 bytes in but
// fewer than 1000 from the end: read as a subsection header, the tail of the first `startxref`
// — its offset, then 1000 — would reach past the file and refuse a valid document.
func incrementalPDF(t *testing.T) []byte {
	t.Helper()

	first := onePagePDF(t, contentStream(strings.Repeat("x", 2000)))
	firstTable := bytes.LastIndex(first, []byte("\nxref\n")) + 1

	document := bytes.NewBuffer(append([]byte(nil), first...))
	update := document.Len()
	fmt.Fprintf(document, "1000 0 obj\n%s\nendobj\n", contentStream("Second revision"))
	page := document.Len()
	document.WriteString("4 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]" +
		" /Resources << /Font << /F1 3 0 R >> >> /Contents 1000 0 R >>\nendobj\n")
	table := document.Len()
	fmt.Fprintf(document, "xref\n0 1\n0000000000 65535 f \n4 1\n%010d 00000 n \n1000 1\n%010d 00000 n \n",
		page, update)
	fmt.Fprintf(document, "trailer\n<< /Size 1001 /Root 1 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n",
		firstTable, table)

	data := document.Bytes()
	if firstTable+1000 <= len(data) || len(data) < 1001 {
		t.Fatalf("fixture is %d bytes with its first table at %d; want the startxref tail to reach past the file",
			len(data), firstTable)
	}
	return data
}

// TestExtractPDF_ExtractsAnIncrementallyUpdatedDocument pins what the subsection guard must not
// refuse: an incremental update, whose object after `startxref … %%EOF` a careless scan reads as a
// subsection, and tables whose entry lines are 19 or 21 bytes rather than 20, which a fixed-width
// walk misreads. Each still extracts.
func TestExtractPDF_ExtractsAnIncrementallyUpdatedDocument(t *testing.T) {
	t.Parallel()

	minimal := readPDFFixture(t, "minimal.pdf")
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"a two-revision update", incrementalPDF(t), "Second revision"},
		{"19-byte entry lines", bytes.ReplaceAll(bytes.ReplaceAll(minimal,
			[]byte(" n \n"), []byte(" n\n")), []byte(" f \n"), []byte(" f\n")), "Hello Apogee"},
		{"21-byte entry lines", bytes.ReplaceAll(bytes.ReplaceAll(minimal,
			[]byte(" n \n"), []byte(" n \r\n")), []byte(" f \n"), []byte(" f \r\n")), "Hello Apogee"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			text, pages, failMessage := ExtractPDF(context.Background(), tc.data, 0)

			if failMessage != "" {
				t.Fatalf("ExtractPDF failed: %s", failMessage)
			}
			if pages != 1 || !strings.Contains(text, tc.want) {
				t.Errorf("ExtractPDF = %q over %d pages, want %q on one page", text, pages, tc.want)
			}
		})
	}
}

// TestExtractPDF_ReadsAnAbsurdSizeInsideAStreamAsContent pins the other half of the guard above:
// a stream body is CONTENT, not a dictionary, so bytes that merely spell /Size in it size nothing
// and must not cost the document its extraction. A compressed image, an embedded font or a nested
// PDF can spell any byte sequence, so a whole-file scan would refuse valid documents at random.
func TestExtractPDF_ReadsAnAbsurdSizeInsideAStreamAsContent(t *testing.T) {
	t.Parallel()

	const hostileText = "/Size 4000000000"

	text, pages, failMessage := ExtractPDF(context.Background(), textPagesPDF(t, hostileText), 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != 1 {
		t.Errorf("pages = %d, want the document's single page", pages)
	}
	if !strings.Contains(text, hostileText) {
		t.Errorf("text = %q, want it to carry the page's own %q", text, hostileText)
	}
}

// TestExtractPDF_RefusesAnAbsurdSizeInAnXrefStreamDictionary pins the boundary the exclusion is
// drawn at: an xref stream's DICTIONARY always precedes its stream keyword, and that dictionary's
// /Size is exactly the number the parser allocates the cross-reference table from. Skipping stream
// bodies must not skip the dictionary that introduces one, or the guard would be evaded by moving
// the count out of the trailer and into an xref stream — the modern way to write one.
func TestExtractPDF_RefusesAnAbsurdSizeInAnXrefStreamDictionary(t *testing.T) {
	t.Parallel()

	const crossReferenceRow = "00000000"
	xrefStream := fmt.Sprintf("<< /Type /XRef /Size 4000000000 /W [1 2 1] /Root 1 0 R /Length %d >>"+
		"\nstream\n%s\nendstream", len(crossReferenceRow), crossReferenceRow)
	data := hostilePDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [] /Count 0 >>",
		xrefStream,
	)

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if !strings.Contains(failMessage, "declares 4000000000 objects in") {
		t.Fatalf("failMessage = %q, want the refusal naming the dictionary's declared count", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
}

// TestExtractPDF_BoundsAReferenceCycle covers F-26: a /Pages node whose /Kids names itself. The
// page-tree descent follows it forever and never returns a page at all, so no page-level bound
// can catch it — only the read budget can, because the parser keeps no value cache and each turn
// of the loop resolves the node again.
//
// The bound is on READS, not on time, and the test asserts it the same way: the budget's own
// cause in failMessage is written only once pdfMaxReads has been spent, so a call that returns
// with it has proven the walk finite. There is deliberately no wall-clock ceiling. The walk is
// ~2 s of pure CPU under the race detector on an idle box and stretched to 10-14 s on a 4-vCPU
// CI runner sharing the box with four other race-enabled shards — a ceiling only ever measured
// the machine, and a walk that did NOT terminate would be caught by go test's own timeout.
func TestExtractPDF_BoundsAReferenceCycle(t *testing.T) {
	t.Parallel()

	data := hostilePDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [2 0 R] /Count 1 >>",
	)

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	const wantCause = "extraction budget exhausted: the document needs more than 200000 reads" +
		" — it is very large or its object graph does not terminate"
	if want := fmt.Sprintf(pdfUnreadableFormat, wantCause); failMessage != want {
		t.Fatalf("failMessage = %q, want the budget's own cause %q", failMessage, want)
	}
	if !strings.Contains(failMessage, "ask the user for a text version") {
		t.Errorf("failMessage = %q, want it to name the way out", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
	// The cause spells pdfMaxReads out because a constant cannot format it; this holds the two
	// together, so raising the budget cannot leave the sentence quoting the old one.
	if !strings.Contains(pdfBudgetCause, fmt.Sprintf(" %d reads", pdfMaxReads)) {
		t.Errorf("pdfBudgetCause = %q does not quote pdfMaxReads (%d)", pdfBudgetCause, pdfMaxReads)
	}
}

// numberedPageTexts returns count page texts, each naming its own page, so a test can tell
// every page's text apart in the output.
func numberedPageTexts(count int) []string {
	texts := make([]string, count)
	for index := range texts {
		texts[index] = fmt.Sprintf("page%04d", index+1)
	}
	return texts
}

// TestExtractPDF_ExtractsAThousandPageFlatTree pins pdf-read-budget-refusal: a valid document of
// a thousand pages behind one flat /Kids array is read whole. The parser used to descend from the
// root again for every page, so a flat tree cost about N²/2 reads and a manual of a few hundred
// pages ran out of the read budget and was refused as a document that does not terminate.
func TestExtractPDF_ExtractsAThousandPageFlatTree(t *testing.T) {
	t.Parallel()

	const count = 1000
	data := textPagesPDF(t, numberedPageTexts(count)...)

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != count {
		t.Errorf("pages = %d, want %d", pages, count)
	}
	for number := 1; number <= count; number++ {
		marker, pageText := fmt.Sprintf("[Page %d]", number), fmt.Sprintf("page%04d", number)
		if !strings.Contains(text, marker) || !strings.Contains(text, pageText) {
			t.Fatalf("text is missing page %d (%q, %q); tail: %q", number, marker, pageText, text[max(0, len(text)-80):])
		}
	}
}

// TestExtractPDF_ReadsGrowLinearlyWithPages pins the cost model the read budget is sized by: the
// reads a flat-tree document charges grow linearly with its pages. Two and a half times the pages
// may cost at most two and a half times the reads — a fixed cost per document only lowers the
// ratio — where a walk that re-descends the tree per page costs about six times as many. Both
// sizes stay inside pdfMaxReads either way, so the ratio, not the budget, is what this measures.
func TestExtractPDF_ReadsGrowLinearlyWithPages(t *testing.T) {
	t.Parallel()

	reads := func(count int) int {
		t.Helper()
		data := textPagesPDF(t, numberedPageTexts(count)...)
		source := &budgetedReaderAt{ctx: context.Background(), source: bytes.NewReader(data)}
		_, pages, failMessage := extractPDF(source, data, 0)
		if failMessage != "" || source.exhausted {
			t.Fatalf("%d pages: extraction failed (exhausted %v): %s", count, source.exhausted, failMessage)
		}
		if pages != count {
			t.Fatalf("%d pages: extracted %d", count, pages)
		}
		return source.reads
	}

	small, large := reads(160), reads(400)

	if large*2 > small*5 {
		t.Errorf("reads(400) = %d, more than 2.5 × reads(160) = %d: reads grow faster than pages", large, small)
	}
}

// TestExtractPDF_PageWalkNeverResolvesPastThePageRead pins that the page list is built lazily: a
// walk the page cap stops after page 2000 never resolves page 2001's kid, so that kid's broken
// cross-reference entry — it points at another object — cannot fail the pages before it. A walk
// that listed every kid up front would resolve it and lose the whole document.
func TestExtractPDF_PageWalkNeverResolvesPastThePageRead(t *testing.T) {
	t.Parallel()

	const count = pdfMaxPages + 1
	// textPagesPDF numbers its page objects from 4, so the last page is object 3+count.
	data := withStaleXrefEntry(t, textPagesPDF(t, numberedPageTexts(count)...), 3+count)

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != pdfMaxPages {
		t.Errorf("pages = %d, want the page cap of %d", pages, pdfMaxPages)
	}
	if want := fmt.Sprintf("[Pages %d–%d not extracted: %s]", count, count, pdfStopPageCap); !strings.HasSuffix(text, want) {
		t.Errorf("text does not end with %q; tail: %q", want, text[max(0, len(text)-80):])
	}
}

// withStaleXrefEntry returns a hostilePDF document whose cross-reference entry for object points
// at object 1's offset instead of its own — a stale offset, as an incrementally updated file
// whose table was not rewritten carries. Resolving that object fails the parse.
func withStaleXrefEntry(t *testing.T, data []byte, object int) []byte {
	t.Helper()

	const entryLen = len("0000000000 00000 n \n")

	marker := bytes.LastIndex(data, []byte("startxref\n"))
	if marker < 0 {
		t.Fatal("document has no startxref")
	}
	rest := data[marker+len("startxref\n"):]
	xref, err := strconv.Atoi(string(rest[:bytes.IndexByte(rest, '\n')]))
	if err != nil {
		t.Fatalf("startxref offset: %v", err)
	}
	// The table is "xref\n0 N\n" and then one fixed-width entry per object, object 0 first.
	header := xref + len("xref\n")
	entries := header + bytes.IndexByte(data[header:], '\n') + 1
	entry := entries + object*entryLen
	if entry+entryLen > len(data) {
		t.Fatalf("object %d has no cross-reference entry", object)
	}
	stale := bytes.Clone(data)
	copy(stale[entry:], fmt.Sprintf("%010d", len("%PDF-1.4\n")))
	return stale
}

// TestExtractPDF_HonoursACancelledContext pins the caller's own bound: a cancelled Turn stops a
// document mid-walk. The context is checked on every read the parser makes, so cancellation
// lands whether it arrives before the parse or during it, and the model is told which of the
// bounds ended the walk rather than reading the parser's complaint about a truncated object.
func TestExtractPDF_HonoursACancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	text, pages, failMessage := ExtractPDF(ctx, textPagesPDF(t, "alpha", "beta", "gamma"), 0)

	if !strings.Contains(failMessage, pdfCancelledCause) {
		t.Fatalf("failMessage = %q, want the cancelled cause", failMessage)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
}

// countingContext is a context whose Err counts its calls and reports the context cancelled from
// its cancelAt-th call on. It lets a test cancel an extraction at a point counted in polls rather
// than in time, so where the cancellation lands is the same on any machine.
type countingContext struct {
	context.Context
	cancelAt int64
	calls    atomic.Int64
}

func (c *countingContext) Err() error {
	if c.calls.Add(1) >= c.cancelAt {
		return context.Canceled
	}
	return nil
}

const (
	// cancelPageShows is how many Tj operators the one page of cancelInsideAPagePDF shows.
	cancelPageShows = 20000
	// cancelPageCMapBlocks is how many 100-entry bfchar blocks its ToUnicode CMap holds.
	cancelPageCMapBlocks = 100
)

// cancelInsideAPagePDF is a one-page document whose deflated content stream shows
// cancelPageShows strings through a font with a large two-byte ToUnicode CMap: a page whose cost
// is all operators and decoding, with few reads of the document behind it.
func cancelInsideAPagePDF(t *testing.T) []byte {
	t.Helper()

	var cmap strings.Builder
	cmap.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	for block := range cancelPageCMapBlocks {
		cmap.WriteString("100 beginbfchar\n")
		for entry := range 100 {
			code := block*100 + entry
			fmt.Fprintf(&cmap, "<%04X> <%04X>\n", code, 0x4E00+code)
		}
		cmap.WriteString("endbfchar\n")
	}
	cmap.WriteString("endcmap\n")

	var content strings.Builder
	content.WriteString("BT\n/F1 24 Tf\n72 720 Td\n")
	for show := range cancelPageShows {
		fmt.Fprintf(&content, "<%04X%04X> Tj\n", show%10000, (show*7)%10000)
	}
	content.WriteString("ET")

	return nestingPDF(t, fontWithToUnicode, deflatedStream(t, content.String()),
		deflatedStream(t, cmap.String()))
}

// TestExtractPDF_CancelInsideAPageEndsPromptly pins that cancellation reaches inside a page: the
// page's content-stream interpreter polls the context on every operator, so a cancelled Turn
// stops a page of many operators within one of them. The context cancels itself on a counted
// poll that lies above every poll the extraction makes on its own — before the page, and on each
// read — and below the page's operator count, so only the per-operator poll can reach it: without
// it the page runs to its end and the extraction returns its text.
func TestExtractPDF_CancelInsideAPageEndsPromptly(t *testing.T) {
	t.Parallel()

	data := cancelInsideAPagePDF(t)
	ctx := &countingContext{Context: context.Background(), cancelAt: cancelPageShows / 2}

	text, pages, failMessage := ExtractPDF(ctx, data, 0)

	if !strings.Contains(failMessage, pdfCancelledCause) {
		t.Fatalf("failMessage = %q (text %d bytes, pages %d), want the cancelled cause:"+
			" the page ran past its cancellation", failMessage, len(text), pages)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text of %d bytes and pages %d, want both empty", len(text), pages)
	}
	if polls := ctx.calls.Load(); polls > cancelPageShows/2+16 {
		t.Errorf("the extraction polled its context %d times, want it to stop within a few polls"+
			" of the %dth", polls, cancelPageShows/2)
	}
}

// TestExtractPDF_StopsAtTheTextBudget pins the caller's output ceiling: the walk stops after the
// page that crosses it, and what comes back says how much document it is not. Extracting a
// thousand pages for a caller that will clamp the block to one is time and memory spent on bytes
// dropped on arrival.
func TestExtractPDF_StopsAtTheTextBudget(t *testing.T) {
	t.Parallel()

	data := textPagesPDF(t, "alpha", "beta", "gamma")

	text, pages, failMessage := ExtractPDF(context.Background(), data, 1)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != 1 {
		t.Errorf("pages = %d, want the single page the budget allowed", pages)
	}
	if !strings.Contains(text, "alpha") {
		t.Errorf("text %q lost the page the budget did allow", text)
	}
	if strings.Contains(text, "beta") || strings.Contains(text, "gamma") {
		t.Errorf("text %q carries pages past the budget", text)
	}
	if want := "[Pages 2–3 not extracted: content budget]"; !strings.HasSuffix(text, want) {
		t.Errorf("text %q does not end with %q", text, want)
	}
}

// TestExtractPDF_CapsThePageWalk pins the page cap on a document whose pages are all REAL: no
// blank run stops this one and nothing is malformed about it, so the cap is the only bound that
// can. The marker is the point as much as the cap is — a model that reads two thousand pages of
// a longer document must be told that is what happened.
func TestExtractPDF_CapsThePageWalk(t *testing.T) {
	t.Parallel()

	data := treePagesPDF(t, pdfMaxPages+1)

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != pdfMaxPages {
		t.Errorf("pages = %d, want the page cap of %d", pages, pdfMaxPages)
	}
	if !strings.Contains(text, fmt.Sprintf("[Page %d]", pdfMaxPages)) {
		t.Errorf("the last page inside the cap is missing from the text:\n%.200s", text)
	}
	if want := fmt.Sprintf("[Pages %d–%d not extracted: %s]", pdfMaxPages+1, pdfMaxPages+1, pdfStopPageCap); !strings.HasSuffix(text, want) {
		t.Errorf("text does not end with %q; tail: %q", want, text[max(0, len(text)-80):])
	}
}

// TestPageAccumulator_JoinsWrappedLines pins the join rule on the accumulator itself, fed the
// page text the parser hands it: a line carrying text that does not end a sentence is joined to
// the next text line with one space, a sentence end keeps its break, a paragraph break (a blank
// line) survives, and a blank line is never a join source — so a page whose text BEGINS with a
// newline, as minimal.pdf's does, keeps that blank verbatim and read_file's `[Page 1]`, blank,
// `Hello Apogee` pins hold.
func TestPageAccumulator_JoinsWrappedLines(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		page string
		want string
	}{
		{
			name: "one word per line joins into one sentence",
			page: "The\nquick\nbrown\nfox.",
			want: "[Page 1]\nThe quick brown fox.",
		},
		{
			name: "a sentence end keeps its break",
			page: "First sentence.\nSecond\nsentence?\nThird: a clause;\nand more!",
			want: "[Page 1]\nFirst sentence.\nSecond sentence?\nThird: a clause;\nand more!",
		},
		{
			name: "a paragraph break survives",
			page: "one\ntwo\n\nthree\nfour",
			want: "[Page 1]\none two\n\nthree four",
		},
		{
			name: "a leading blank line is kept verbatim",
			page: "\nHello Apogee",
			want: "[Page 1]\n\nHello Apogee",
		},
		{
			name: "whitespace around a joined break collapses into the one space",
			page: "wrapped \n  line",
			want: "[Page 1]\nwrapped line",
		},
		{
			name: "a whitespace-only line is neither joined nor a join target",
			page: "a\n   \nb",
			want: "[Page 1]\na\n   \nb",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			acc := pageAccumulator{}
			acc.record(1, c.page, nil)

			if got := strings.Join(acc.blocks, "\n\n"); got != c.want {
				t.Errorf("record(%q) rendered %q, want %q", c.page, got, c.want)
			}
		})
	}
}

// TestExtractPDF_JoinsOneTextObjectPerWord is the join seen end to end: a page written as one
// text object per word — which the parser renders one word per line — reads back as a sentence,
// and a page written as one object per sentence keeps its line per sentence.
func TestExtractPDF_JoinsOneTextObjectPerWord(t *testing.T) {
	t.Parallel()

	data := onePagePDF(t, textObjectsStream("Hello", "joined", "world.", "Next", "line"))

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != 1 {
		t.Errorf("pages = %d, want 1", pages)
	}
	if want := "[Page 1]\n\nHello joined world.\nNext line"; text != want {
		t.Errorf("text = %q, want %q", text, want)
	}
}

// TestExtractPDF_RefusesAnInflateBomb pins the pre-flight inflate budget (audit 2026-09-20, the
// PDF memory-bomb finding): a page whose untyped content stream inflates to eighty mebibytes from
// eighty kibibytes on disk is refused with the budget named, and refusing it costs the process
// nothing like the inflated size. The allocation is measured in this serial test — no
// t.Parallel(), so no sibling's allocations land in the delta — with a ceiling loose enough for
// the parse and the fixture and far below the bomb.
func TestExtractPDF_RefusesAnInflateBomb(t *testing.T) {
	const (
		inflated     = 80 << 20
		allocCeiling = 128 << 20
	)

	data := onePagePDF(t, flateStreamObject(deflatedZeros(t, inflated)))
	// Loose for the same reason the other fixture guard is: the compressed size is the Go
	// toolchain's deflate output and drifts between releases. A mebibyte against eighty
	// inflated still says everything this guard exists to say.
	if len(data) > 1<<20 {
		t.Fatalf("fixture is %d bytes, want a bomb far smaller than what it inflates to", len(data))
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)
	runtime.ReadMemStats(&after)

	if want := fmt.Sprintf(pdfInflatedCause, pdfMaxInflatedBytes>>20); !strings.Contains(failMessage, want) {
		t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > allocCeiling {
		t.Errorf("refusing the bomb allocated %d bytes, want under %d: the stream was materialised",
			allocated, allocCeiling)
	}
}

// TestExtractPDF_ReadsADeclaredSizeAsTheLexerDoes pins the /Size guard to the parser's own
// lexing: a NUL or a % comment between the key and its digits is whitespace to the lexer, so
// the number it allocates from is the same one the guard must read. Before this, the guard
// matched only ASCII whitespace and a NUL hid the count from it.
func TestExtractPDF_ReadsADeclaredSizeAsTheLexerDoes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		separator string
	}{
		{name: "a NUL between key and digits", separator: "\x00"},
		{name: "a comment between key and digits", separator: "%comment\n"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			readable := hostilePDF(t,
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Kids [] /Count 0 >>")
			data := bytes.Replace(readable, []byte("/Size 3"), []byte("/Size"+testCase.separator+"1000000"), 1)
			if bytes.Equal(data, readable) {
				t.Fatalf("the fixture's trailer no longer spells /Size 3; the test rewrites nothing")
			}

			_, _, failMessage := ExtractPDF(context.Background(), data, 0)

			if want := fmt.Sprintf(pdfAbsurdSizeFormat, "1000000", len(data)); !strings.Contains(failMessage, want) {
				t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
			}
		})
	}
}

// TestExtractPDF_RefusesAnAbsurdXrefFieldWidth pins the /W bound and its scope: a
// cross-reference stream's /W sizes the row the parser allocates and is refused when a field is
// wider than any integer, while a CIDFont's glyph-width /W — a different key in a different
// dictionary — is never read as one.
func TestExtractPDF_RefusesAnAbsurdXrefFieldWidth(t *testing.T) {
	t.Parallel()

	t.Run("an xref stream's /W is bounded", func(t *testing.T) {
		t.Parallel()

		const crossReferenceRow = "00000000"
		xrefStream := fmt.Sprintf("<< /Type /XRef /Size 4 /W [1 2000000000 1] /Root 1 0 R /Length %d >>"+
			"\nstream\n%s\nendstream", len(crossReferenceRow), crossReferenceRow)
		data := hostilePDF(t,
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [] /Count 0 >>",
			xrefStream)

		text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

		if want := fmt.Sprintf(pdfXrefWidthCause, "1 2000000000 1"); !strings.Contains(failMessage, want) {
			t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
		}
		if text != "" || pages != 0 {
			t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
		}
	})

	t.Run("a CIDFont's /W is not", func(t *testing.T) {
		t.Parallel()

		data := hostilePDF(t,
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
			"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]"+
				" /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
			contentStream("Glyph widths"),
			"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /Arial /W [32 126 600] >>")

		text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

		if failMessage != "" {
			t.Fatalf("ExtractPDF failed: %s", failMessage)
		}
		if pages != 1 || !strings.Contains(text, "Glyph widths") {
			t.Errorf("text = %q, pages = %d, want the page's own text", text, pages)
		}
	})
}

// TestExtractPDF_RefusesAnAbsurdPredictorWidth pins the /Columns bound: the parser's PNG
// predictor allocates two rows of /Columns bytes before it reads the stream, so a row of two
// billion columns is refused before it can.
func TestExtractPDF_RefusesAnAbsurdPredictorWidth(t *testing.T) {
	t.Parallel()

	data := onePagePDF(t, deflatedStream(t, contentBody("Predicted"),
		"/DecodeParms << /Predictor 12 /Columns 2000000000 >>"))

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if want := fmt.Sprintf(pdfPredictorCause, "2000000000"); !strings.Contains(failMessage, want) {
		t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
	}
	if text != "" || pages != 0 {
		t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
	}
}

// TestExtractPDF_ReadsADeflatedPage is the pre-flight's success path: a legitimately deflated
// content stream — the shape every real producer writes — is charged, stays within the budget
// and extracts exactly as an uncompressed one does.
func TestExtractPDF_ReadsADeflatedPage(t *testing.T) {
	t.Parallel()

	data := onePagePDF(t, deflatedStream(t, contentBody("Deflated Apogee")))

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != 1 {
		t.Errorf("pages = %d, want 1", pages)
	}
	if !strings.Contains(text, "Deflated Apogee") {
		t.Errorf("text = %q, want the page's own words", text)
	}
}

// TestExtractPDF_FailsOnlyThePageWhoseStackOverflows pins where the interpreter's stack bound
// lands: a content stream of more operands than pdf.MaxStack and no operator fails its own page,
// which keeps the failed marker, and the walk goes on to read the next page.
func TestExtractPDF_FailsOnlyThePageWhoseStackOverflows(t *testing.T) {
	t.Parallel()

	const secondPageText = "Second page survives"
	data := hostilePDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R 5 0 R] /Count 2 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]"+
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 6 0 R >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]"+
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 7 0 R >>",
		deflatedStream(t, strings.Repeat("1 ", pdf.MaxStack+10)),
		contentStream(secondPageText))

	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed the document: %s", failMessage)
	}
	if pages != 2 {
		t.Errorf("pages = %d, want 2", pages)
	}
	if !strings.Contains(text, fmt.Sprintf(pdfPageFailedFormat, 1)) {
		t.Errorf("text = %q, want page 1's failed marker", text)
	}
	if !strings.Contains(text, secondPageText) {
		t.Errorf("text = %q, want page 2's own words", text)
	}
}

// TestExtractPDF_LeavesUndecodedStreamsUncharged pins the charge rule's other half: a typed
// stream the text path never decodes — an image XObject, an attached file — inflates past the
// whole budget and costs the document nothing, because the parser never inflates it either.
func TestExtractPDF_LeavesUndecodedStreamsUncharged(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		entries []string
	}{
		{name: "an image XObject", entries: []string{
			"/Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceGray /BitsPerComponent 8"}},
		{name: "an attached file", entries: []string{"/Type /EmbeddedFile"}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			data := hostilePDF(t,
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
				"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
				"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]"+
					" /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
				contentStream("Beside a large stream"),
				flateStreamObject(deflatedZeros(t, 200<<20), testCase.entries...))
			// The window is deliberately loose. The only claim it makes is that the fixture
			// stays a cheap one — a few hundred kibibytes on disk against two hundred
			// mebibytes inflated — and its exact size is the Go toolchain's deflate output,
			// which drifts between releases (1.26 wrote ~206 KiB here, 1.27 ~412 KiB). A
			// window centred on one toolchain's number is a test that breaks on the next.
			if len(data) > 1<<20 {
				t.Fatalf("fixture is %d bytes, want a stream far smaller than what it inflates to", len(data))
			}

			text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

			if failMessage != "" {
				t.Fatalf("ExtractPDF failed: %s", failMessage)
			}
			if pages != 1 || !strings.Contains(text, "Beside a large stream") {
				t.Errorf("text = %q, pages = %d, want the page's own text", text, pages)
			}
		})
	}
}

// TestExtractPDF_ChargesAnXrefStreamWhateverItsLabel pins that the type wins over the label: an
// xref stream is decoded whatever else its dictionary says, so a /Subtype /Image written beside
// /Type /XRef exempts nothing and the bomb behind it is still caught.
func TestExtractPDF_ChargesAnXrefStreamWhateverItsLabel(t *testing.T) {
	t.Parallel()

	data := hostilePDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [] /Count 0 >>",
		flateStreamObject(deflatedZeros(t, 80<<20), "/Type /XRef /Subtype /Image /Size 4 /W [1 2 1] /Root 1 0 R"))

	_, _, failMessage := ExtractPDF(context.Background(), data, 0)

	if want := fmt.Sprintf(pdfInflatedCause, pdfMaxInflatedBytes>>20); !strings.Contains(failMessage, want) {
		t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
	}
}

// TestExtractPDF_ChargesAContentStreamWhateverItsLabel pins the reference half of the charge
// rule: a stream the page's /Contents names is page content whatever /Type or /Subtype it wears,
// because the parser decodes what /Contents points at and never reads the label — so the label
// exempts nothing and a bomb relabelled as an image is still caught.
func TestExtractPDF_ChargesAContentStreamWhateverItsLabel(t *testing.T) {
	t.Parallel()

	data := onePagePDF(t, flateStreamObject(deflatedZeros(t, 80<<20), "/Type /XObject /Subtype /Image"))

	_, _, failMessage := ExtractPDF(context.Background(), data, 0)

	if want := fmt.Sprintf(pdfInflatedCause, pdfMaxInflatedBytes>>20); !strings.Contains(failMessage, want) {
		t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
	}
}

// sharedArrayReferences and sharedArraySites size the quadratic-scan fixture: one array object of
// that many references, named by that many /Contents sites. Expanded once per site, the array
// costs the preflight twenty-five million reference reads; expanded once, ten thousand.
const (
	sharedArrayReferences = 5000
	sharedArraySites      = 5000
)

// sharedArrayPDF builds a one-page document beside an array object (object 6) of `references`
// references and `sites` further objects whose /Contents each names that array. The page tree
// reaches none of the sites, so the parser never reads them: only the preflight's raw scan does,
// which is exactly the work a hostile document can multiply.
func sharedArrayPDF(t *testing.T, references, sites int) []byte {
	t.Helper()

	array := "[" + strings.Repeat("5 0 R ", references) + "]"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]" +
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
		contentStream("Beside a shared array"),
		array,
	}
	for range sites {
		objects = append(objects, "<< /Contents 6 0 R >>")
	}
	return hostilePDF(t, objects...)
}

// TestExtractPDF_ScansASharedReferenceArrayOnce pins the preflight's cost to the document's size:
// an array object named by thousands of /Contents sites is expanded once, not once per site, so a
// hostile document of a few hundred kibibytes cannot stall a Turn quadratically before any read
// budget applies. The budget sits between the two costs as measured on a Raspberry Pi 5: the whole
// extraction takes ~10 ms (~100 ms under -race) once the array is expanded once, and the quadratic
// preflight alone took ~1.9 s without the race detector.
func TestExtractPDF_ScansASharedReferenceArrayOnce(t *testing.T) {
	t.Parallel()

	data := sharedArrayPDF(t, sharedArrayReferences, sharedArraySites)
	budget := testtime.Budget(time.Second)

	start := time.Now()
	text, pages, failMessage := ExtractPDF(context.Background(), data, 0)
	elapsed := time.Since(start)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != 1 || !strings.Contains(text, "Beside a shared array") {
		t.Errorf("text = %q, pages = %d, want the page's own text", text, pages)
	}
	if elapsed > budget {
		t.Errorf("extraction took %s, want at most %s: the shared array was expanded once per site",
			elapsed, budget)
	}
}

// TestDecodedReferences_ExpandsAnArrayFirstSeenAsAMember pins why an expanded array is tracked
// apart from a named number: object 4 is first reached as a member of the array object 3, which
// names it without resolving it, and a later /Contents naming 4 directly must still reach its own
// member, object 6.
func TestDecodedReferences_ExpandsAnArrayFirstSeenAsAMember(t *testing.T) {
	t.Parallel()

	data := hostilePDF(t,
		"<< /Type /Catalog >>",
		"<< /Contents 3 0 R >>",
		"[4 0 R]",
		"[6 0 R]",
		"<< /Contents 4 0 R >>",
		contentStream("Behind a nested array"))

	decoded, err := decodedReferences(context.Background(), data, indexPDFObjects(data))

	if err != nil {
		t.Fatalf("decodedReferences: %v", err)
	}
	for _, number := range []int64{3, 4, 6} {
		if !decoded[number] {
			t.Errorf("decoded = %v, want it to name object %d", decoded, number)
		}
	}
}

// TestDecodedReferences_HonoursACancelledContext pins the site loop's own cancellation check: a
// document with thousands of sites stops at the first one once the Turn is cancelled, and the
// context's error comes back for preflightPDF to report as pdfCancelledCause.
func TestDecodedReferences_HonoursACancelledContext(t *testing.T) {
	t.Parallel()

	data := sharedArrayPDF(t, sharedArrayReferences, sharedArraySites)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	decoded, err := decodedReferences(ctx, data, indexPDFObjects(data))

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if decoded != nil {
		t.Errorf("decoded = %v, want nil on cancellation", decoded)
	}
}

// bombInflated is how far every inflate-bomb fixture below inflates: past the whole budget, so a
// charge that sees the stream refuses it, and small enough that an unrefused parse still fits in
// a test's memory.
const bombInflated = 80 << 20

// decoyedZeros returns a zlib stream that inflates to a short decoy followed by `inflated` zero
// bytes, with the decoy — which spells `endstream` — written as a STORED deflate block, so its
// bytes appear verbatim in the compressed stream. A locator that ends a stream body at the first
// literal `endstream` cuts this stream off a few bytes in; the parser, which reads by /Length,
// inflates all of it.
func decoyedZeros(t *testing.T, decoy string, inflated int) []byte {
	t.Helper()

	const (
		zlibHeader         = "\x78\x01"
		storedNonFinalByte = 0x00
		chunk              = 1 << 16
	)

	var compressed bytes.Buffer
	compressed.WriteString(zlibHeader)
	compressed.WriteByte(storedNonFinalByte)
	length := uint16(len(decoy))
	compressed.Write(binary.LittleEndian.AppendUint16(nil, length))
	compressed.Write(binary.LittleEndian.AppendUint16(nil, ^length))
	compressed.WriteString(decoy)

	checksum := adler32.New()
	checksum.Write([]byte(decoy))
	deflater, err := flate.NewWriter(&compressed, flate.BestCompression)
	if err != nil {
		t.Fatalf("open the deflater: %v", err)
	}
	zeros := make([]byte, chunk)
	for written := 0; written < inflated; written += chunk {
		block := zeros[:min(chunk, inflated-written)]
		checksum.Write(block)
		if _, err := deflater.Write(block); err != nil {
			t.Fatalf("deflate the zeros: %v", err)
		}
	}
	if err := deflater.Close(); err != nil {
		t.Fatalf("close the deflater: %v", err)
	}
	compressed.Write(binary.BigEndian.AppendUint32(nil, checksum.Sum32()))
	return compressed.Bytes()
}

// ascii85Body encodes data the way the parser's ASCII85 filter can read it back: without the
// `z` shorthand for a zero group, which the parser's alphaReader drops rather than expands, and
// closed by the `~>` end-of-data marker.
func ascii85Body(data []byte) string {
	encoded := make([]byte, ascii85.MaxEncodedLen(len(data)))
	encoded = encoded[:ascii85.Encode(encoded, data)]
	return strings.ReplaceAll(string(encoded), "z", "!!!!!") + "~>"
}

// TestExtractPDF_RefusesABombBehindADecoyEndstream pins the first half of the audit 2026-09-26
// PDF finding: a stream body is located by its declared /Length, as the parser locates it, so a
// literal `endstream` smuggled into the compressed bytes cannot cut the charge short while the
// parser inflates the whole stream.
func TestExtractPDF_RefusesABombBehindADecoyEndstream(t *testing.T) {
	t.Parallel()

	data := onePagePDF(t, flateStreamObject(decoyedZeros(t, "\nendstream\n", bombInflated)))

	_, _, failMessage := ExtractPDF(context.Background(), data, 0)

	if want := fmt.Sprintf(pdfInflatedCause, pdfMaxInflatedBytes>>20); !strings.Contains(failMessage, want) {
		t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
	}
}

// TestExtractPDF_ChargesTheFilterTheDictionaryDeclares pins the second half of that finding: the
// decode layers are the /Filter entry the parser reads, never a count of the times the bytes
// spell /FlateDecode. A second spelling — in a comment, under another key, inside a string —
// once chained a bogus extra zlib layer that failed at once and charged the bomb nothing.
func TestExtractPDF_ChargesTheFilterTheDictionaryDeclares(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		extra string
	}{
		{name: "a second FlateDecode in a comment", extra: " % /FlateDecode\n"},
		{name: "a second FlateDecode under another key", extra: " /Alternate /FlateDecode"},
		{name: "a second FlateDecode inside a string", extra: " /Title (/FlateDecode)"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			deflated := deflatedZeros(t, bombInflated)
			stream := fmt.Sprintf("<< /Length %d /Filter /FlateDecode%s >>\nstream\n%s\nendstream",
				len(deflated), testCase.extra, deflated)
			data := onePagePDF(t, stream)

			_, _, failMessage := ExtractPDF(context.Background(), data, 0)

			if want := fmt.Sprintf(pdfInflatedCause, pdfMaxInflatedBytes>>20); !strings.Contains(failMessage, want) {
				t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
			}
		})
	}
}

// TestExtractPDF_DecodesAnASCII85WrappedChain pins the filter ORDER: the parser applies an
// ASCII85Decode ahead of a FlateDecode, so the charge must decode the ASCII85 text before it
// inflates — inflating the raw text fails at once and once charged a wrapped bomb nothing. The
// same chain on an ordinary page still reads.
func TestExtractPDF_DecodesAnASCII85WrappedChain(t *testing.T) {
	t.Parallel()

	wrapped := func(inflated string) string {
		var compressed bytes.Buffer
		writer := zlib.NewWriter(&compressed)
		if _, err := writer.Write([]byte(inflated)); err != nil {
			t.Fatalf("deflate the page: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close the deflater: %v", err)
		}
		return ascii85Body(compressed.Bytes())
	}
	streamOf := func(body string) string {
		return fmt.Sprintf("<< /Length %d /Filter [/ASCII85Decode /FlateDecode] >>\nstream\n%s\nendstream",
			len(body), body)
	}

	t.Run("a wrapped bomb is refused", func(t *testing.T) {
		t.Parallel()

		data := onePagePDF(t, streamOf(ascii85Body(deflatedZeros(t, bombInflated))))

		_, _, failMessage := ExtractPDF(context.Background(), data, 0)

		if want := fmt.Sprintf(pdfInflatedCause, pdfMaxInflatedBytes>>20); !strings.Contains(failMessage, want) {
			t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
		}
	})

	t.Run("a wrapped page reads", func(t *testing.T) {
		t.Parallel()

		data := onePagePDF(t, streamOf(wrapped(contentBody("Wrapped Apogee"))))

		text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

		if failMessage != "" {
			t.Fatalf("ExtractPDF failed: %s", failMessage)
		}
		if pages != 1 || !strings.Contains(text, "Wrapped Apogee") {
			t.Errorf("text = %q, pages = %d, want the page's own words", text, pages)
		}
	})
}

// TestExtractPDF_ChargesAnIndirectLengthThroughTheEnd pins the resolution order for an indirect
// /Length: the parser resolves `N G R` through the cross-reference table, which the raw bytes
// cannot see, so the preflight never looks the reference up in them and charges the body through
// the end of the file instead. The fixture plants the trap a raw lookup would fall into: object
// 5 is a stream whose own /Length is a forward reference, so its body is still unresolved when
// object 6 is read, and that body carries a decoy `endstream`, `endobj` and a `7 0 obj 10`
// definition. Object 6 — the page's bomb, itself behind a decoy `endstream` — declares
// `/Length 7 0 R`; the parser follows the xref to the real object 7 and inflates everything,
// while a lookup that trusted the decoy would charge ten bytes.
func TestExtractPDF_ChargesAnIndirectLengthThroughTheEnd(t *testing.T) {
	t.Parallel()

	const decoy = "endstream\nendobj\n7 0 obj\n10\nendobj\n"
	bomb := decoyedZeros(t, "\nendstream\n", bombInflated)
	data := hostilePDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]"+
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 6 0 R >>",
		fmt.Sprintf("<< /Length 8 0 R >>\nstream\n%s\nendstream", decoy),
		fmt.Sprintf("<< /Length 7 0 R /Filter /FlateDecode >>\nstream\n%s\nendstream", bomb),
		fmt.Sprint(len(bomb)),
		fmt.Sprint(len(decoy)))

	_, _, failMessage := ExtractPDF(context.Background(), data, 0)

	if want := fmt.Sprintf(pdfInflatedCause, pdfMaxInflatedBytes>>20); !strings.Contains(failMessage, want) {
		t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
	}
}

// pdfPasswordPad is the standard security handler's password padding (PDF 32000-1:2008,
// §7.6.3.3, Algorithm 2), which the parser keys an empty user password from.
var pdfPasswordPad = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56, 0xFF, 0xFA, 0x01, 0x08,
	0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80, 0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

// encryptedTrailerPlacement says where encryptedPDF writes the trailer that names /Encrypt.
type encryptedTrailerPlacement int

const (
	// trailerInTheOpen is the classic layout: the xref table and trailer after the last object.
	trailerInTheOpen encryptedTrailerPlacement = iota
	// trailerInsideAStreamBody puts the xref table and trailer inside the body of an otherwise
	// unreferenced stream object, with startxref pointing into that body — where a scan that
	// skips stream bodies never looks, and where the parser reads its trailer all the same.
	trailerInsideAStreamBody
)

// encryptedPDF builds a one-page document encrypted the way the parser decrypts one on its own:
// the standard security handler at revision 2 with a 40-bit RC4 key and an EMPTY user password,
// the page's content stream enciphered under its object key (read.go initEncrypt, cryptKey). The
// content stream carries body under the extra dictionary entries given, so a test can make the
// page plain text or a FlateDecode bomb. Object 6 is the /Encrypt dictionary the trailer names.
func encryptedPDF(t *testing.T, placement encryptedTrailerPlacement, body []byte, entries ...string) []byte {
	t.Helper()

	const (
		contentObject  = 5
		documentIDText = "apogee-fixture-1"
	)
	// The permission flags are a signed 32-bit integer in the dictionary and its unsigned bits in
	// the key hash; a variable, because a constant -4 does not convert to uint32.
	permissions := int32(-4)
	owner := bytes.Repeat([]byte{0x4f}, 32)
	documentID := []byte(documentIDText)

	keyHash := md5.New()
	keyHash.Write(pdfPasswordPad)
	keyHash.Write(owner)
	keyHash.Write(binary.LittleEndian.AppendUint32(nil, uint32(permissions)))
	keyHash.Write(documentID)
	fileKey := keyHash.Sum(nil)[:5]

	user := rc4Enciphered(t, fileKey, pdfPasswordPad)
	objectKey := md5.Sum(append(append([]byte{}, fileKey...), contentObject, 0, 0, 0, 0))
	cipherBody := rc4Enciphered(t, objectKey[:], body)

	dictionary := strings.Join(append(append([]string{}, entries...), fmt.Sprintf("/Length %d", len(cipherBody))), " ")
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]" +
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
		fmt.Sprintf("<< %s >>\nstream\n%s\nendstream", dictionary, cipherBody),
		fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /O <%x> /U <%x> /P %d >>", owner, user, permissions),
	}

	var document bytes.Buffer
	document.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects)+1)
	for index, object := range objects {
		offsets = append(offsets, document.Len())
		fmt.Fprintf(&document, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}

	// The trailer section's rows are fixed-width, so its length — and with it the hiding stream's
	// /Length — is known before the section is written.
	section := func(objectCount int) string {
		var rows strings.Builder
		fmt.Fprintf(&rows, "xref\n0 %d\n0000000000 65535 f \n", objectCount+1)
		for _, offset := range offsets {
			fmt.Fprintf(&rows, "%010d 00000 n \n", offset)
		}
		fmt.Fprintf(&rows, "trailer\n<< /Size %d /Root 1 0 R /Encrypt 6 0 R /ID [<%x> <%x>] >>\n",
			objectCount+1, documentID, documentID)
		return rows.String()
	}

	switch placement {
	case trailerInTheOpen:
		xref := document.Len()
		document.WriteString(section(len(objects)))
		fmt.Fprintf(&document, "startxref\n%d\n%%%%EOF\n", xref)
	case trailerInsideAStreamBody:
		offsets = append(offsets, document.Len())
		hidden := section(len(objects) + 1)
		header := fmt.Sprintf("%d 0 obj\n<< /Length %d >>\nstream\n", len(objects)+1, len(hidden))
		xref := document.Len() + len(header)
		document.WriteString(header + hidden + "\nendstream\nendobj\n")
		fmt.Fprintf(&document, "startxref\n%d\n%%%%EOF\n", xref)
	}
	return document.Bytes()
}

// rc4Enciphered returns plain enciphered under key, as the standard security handler does.
func rc4Enciphered(t *testing.T, key, plain []byte) []byte {
	t.Helper()

	cipher, err := rc4.NewCipher(key)
	if err != nil {
		t.Fatalf("rc4 key: %v", err)
	}
	enciphered := make([]byte, len(plain))
	cipher.XORKeyStream(enciphered, plain)
	return enciphered
}

// TestExtractPDF_EncryptedFixtureOpensWithTheEmptyPassword proves the fixtures below are real
// encrypted documents: the parser opens each one with no password asked of anyone and reads the
// page's text in the clear. That is the bypass the refusal closes — the parser decrypts and then
// inflates streams whose raw bytes the preflight could only see as ciphertext.
func TestExtractPDF_EncryptedFixtureOpensWithTheEmptyPassword(t *testing.T) {
	t.Parallel()

	const pageText = "Hello Apogee"
	for name, placement := range map[string]encryptedTrailerPlacement{
		"trailer in the open":          trailerInTheOpen,
		"trailer inside a stream body": trailerInsideAStreamBody,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			data := encryptedPDF(t, placement, []byte(contentBody(pageText)))
			reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatalf("the parser refused the fixture: %v", err)
			}
			text, err := reader.Page(1).GetPlainText(context.Background(), nil)
			if err != nil {
				t.Fatalf("read page 1: %v", err)
			}
			if !strings.Contains(text, pageText) {
				t.Errorf("page 1 text = %q, want the decrypted %q", text, pageText)
			}
		})
	}
}

// TestExtractPDF_RefusesAnEncryptedDocument pins the refusal: a document whose trailer — or
// whose cross-reference stream dictionary — names /Encrypt is refused before the parser sees it,
// with encryption named as the reason. The bomb case is the one the refusal exists for: the page's
// content inflates past the whole budget once decrypted, and the preflight, reading ciphertext,
// could never have charged it. The hidden case puts the trailer where the stream-free scan does
// not look; only the scan from startxref's offset finds it.
func TestExtractPDF_RefusesAnEncryptedDocument(t *testing.T) {
	t.Parallel()

	const crossReferenceRow = "\x00\x00\x00\x00"
	xrefStream := fmt.Sprintf("%%PDF-1.5\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"+
		"2 0 obj\n<< /Type /Pages /Kids [] /Count 0 >>\nendobj\n"+
		"3 0 obj\n<< /Type /XRef /Size 5 /W [1 2 1] /Root 1 0 R /Encr#79pt 4 0 R /Length %d >>"+
		"\nstream\n%s\nendstream\nendobj\n", len(crossReferenceRow), crossReferenceRow)
	xrefStream += fmt.Sprintf("startxref\n%d\n%%%%EOF\n", strings.Index(xrefStream, "3 0 obj"))

	cases := map[string]func(t *testing.T) []byte{
		"trailer": func(t *testing.T) []byte {
			return encryptedPDF(t, trailerInTheOpen, []byte(contentBody("Hello Apogee")))
		},
		"trailer inside a stream body": func(t *testing.T) []byte {
			return encryptedPDF(t, trailerInsideAStreamBody, []byte(contentBody("Hello Apogee")))
		},
		"cross-reference stream dictionary": func(*testing.T) []byte {
			return []byte(xrefStream)
		},
		"inflate bomb": func(t *testing.T) []byte {
			return encryptedPDF(t, trailerInTheOpen, deflatedZeros(t, bombInflated), "/Filter /FlateDecode")
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text, pages, failMessage := ExtractPDF(context.Background(), build(t), 0)

			if !strings.Contains(failMessage, pdfEncryptedCause) {
				t.Fatalf("failMessage = %q, want the refusal naming encryption", failMessage)
			}
			if text != "" || pages != 0 {
				t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
			}
		})
	}
}

// TestExtractPDF_ReadsEncryptSpelledInsideAStreamAsContent pins that the refusal leaves an
// unencrypted document alone even when its page text spells a trailer's /Encrypt entry: a stream
// body is content, and the trailer the parser reads carries no such key.
func TestExtractPDF_ReadsEncryptSpelledInsideAStreamAsContent(t *testing.T) {
	t.Parallel()

	const spelled = "/Encrypt 6 0 R"

	text, pages, failMessage := ExtractPDF(context.Background(), textPagesPDF(t, spelled), 0)

	if failMessage != "" {
		t.Fatalf("ExtractPDF failed: %s", failMessage)
	}
	if pages != 1 || !strings.Contains(text, spelled) {
		t.Errorf("text = %q, pages = %d, want the single page carrying %q", text, pages, spelled)
	}
}

// plainFont is the one font every nesting fixture's page uses, unless a case gives it a
// /ToUnicode CMap of its own.
const plainFont = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"

// nestingPDF builds a one-page document from the page's font object and content-stream object,
// with extras appended as objects 6 onward.
func nestingPDF(t *testing.T, font, content string, extras ...string) []byte {
	t.Helper()

	return hostilePDF(t, append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		font,
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]" +
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
		content,
	}, extras...)...)
}

// plainStream wraps body as a stream object body with its exact /Length and any further
// dictionary entries, the body itself written as given.
func plainStream(body string, entries ...string) string {
	dictionary := strings.Join(append([]string{fmt.Sprintf("/Length %d", len(body))}, entries...), " ")
	return fmt.Sprintf("<< %s >>\nstream\n%s\nendstream", dictionary, body)
}

// pngUpRows encodes data as the PNG Up predictor does, row by row of columns bytes: each row
// is the Up filter-type byte and the bytewise difference from the row above it.
func pngUpRows(data []byte, columns int) []byte {
	encoded := make([]byte, 0, len(data)+len(data)/columns+1)
	above := make([]byte, columns)
	for start := 0; start < len(data); start += columns {
		encoded = append(encoded, pdfPNGUpTag)
		for column := range columns {
			encoded = append(encoded, data[start+column]-above[column])
			above[column] = data[start+column]
		}
	}
	return encoded
}

// beyondParserDepth is how deep a fixture the preflight cannot see nests: a few hundred levels
// past the parser's own bound, never millions, so a broken bound fails the assertion instead of
// overflowing the stack.
const beyondParserDepth = pdf.MaxDepth + 300

// parserDeepArrays is beyondParserDepth balanced arrays, one inside the next.
var parserDeepArrays = strings.Repeat("[", beyondParserDepth) + strings.Repeat("]", beyondParserDepth)

// fontWithToUnicode is the page font of a nesting fixture whose /ToUnicode CMap is object 6.
const fontWithToUnicode = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>"

// predictedRows encodes data as PNG Up rows four bytes wide, padding it with spaces to a whole
// row: the bytes a stream carries under /DecodeParms << /Predictor 12 /Columns 4 >>.
func predictedRows(data string) string {
	const columns = 4

	padded := data + strings.Repeat(" ", (columns-len(data)%columns)%columns)
	return string(pngUpRows([]byte(padded), columns))
}

// forgeXrefOffset points the cross-reference entry of object at the first byte of the stream body
// that begins with body, the way a forged table sends the parser into the middle of a stream.
func forgeXrefOffset(t *testing.T, data []byte, object int, body string) []byte {
	t.Helper()

	header := bytes.Index(data, fmt.Appendf(nil, "\n%d 0 obj\n", object))
	target := bytes.Index(data, []byte("stream\n"+body))
	if header < 0 || target < 0 {
		t.Fatalf("object %d or the target body is missing from the document", object)
	}
	honest := fmt.Appendf(nil, "%010d 00000 n \n", header+1)
	forged := fmt.Appendf(nil, "%010d 00000 n \n", target+len("stream\n"))
	if !bytes.Contains(data, honest) {
		t.Fatalf("no cross-reference entry %q", honest)
	}
	return bytes.Replace(data, honest, forged, 1)
}

// compressedFontPDF builds nestingPDF's one-page document with its font, object 3, compressed
// into objectStream, which is object 6, and extras appended as objects 7 onward. The
// cross-reference is a stream, the one form that can say an object lives in an object stream.
func compressedFontPDF(t *testing.T, objectStream string, extras ...string) []byte {
	t.Helper()

	const compressedFont, fontStream = 3, 6
	bodies := append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [4 0 R] /Count 1 >>",
		"",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792]" +
			" /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
		contentStream("Shallow page"),
		objectStream,
	}, extras...)

	var document, rows bytes.Buffer
	row := func(kind byte, field, index int) {
		rows.WriteByte(kind)
		rows.Write(binary.BigEndian.AppendUint32(nil, uint32(field)))
		rows.Write(binary.BigEndian.AppendUint16(nil, uint16(index)))
	}
	document.WriteString("%PDF-1.5\n")
	row(0, 0, 65535)
	for index, body := range bodies {
		if index+1 == compressedFont {
			row(2, fontStream, 0)
			continue
		}
		row(1, document.Len(), 0)
		fmt.Fprintf(&document, "%d 0 obj\n%s\nendobj\n", index+1, body)
	}
	xref, xrefNumber := document.Len(), len(bodies)+1
	row(1, xref, 0)
	fmt.Fprintf(&document, "%d 0 obj\n<< /Type /XRef /Size %d /W [1 4 2] /Root 1 0 R /Length %d >>\nstream\n",
		xrefNumber, xrefNumber+1, rows.Len())
	document.Write(rows.Bytes())
	fmt.Fprintf(&document, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", xref)
	return document.Bytes()
}

// TestPDFMaxNesting_LiesBelowTheParserBound pins the order of the two nesting bounds: every
// document the preflight passes must still parse, so the parser's own bound lies above it.
func TestPDFMaxNesting_LiesBelowTheParserBound(t *testing.T) {
	t.Parallel()

	if parserBound, preflightBound := pdf.MaxDepth, pdfMaxNesting; parserBound <= preflightBound {
		t.Fatalf("pdf.MaxDepth = %d, want it above pdfMaxNesting = %d", parserBound, preflightBound)
	}
}

// TestExtractPDF_RefusesDeepNestingBeforeTheParserRecurses pins the nesting bound on every kind
// of syntax the parser recurses into: the object bytes it reads the trailer and every object
// from, a page's content stream however it is filtered, an object stream, and a font's
// /ToUnicode CMap wherever it is named. The preflight refuses most of them before the parser
// runs; the rows from the forged offset on are the ones it cannot see — syntax reached through a
// forged offset, a predictor named by reference, a chain of object definitions — and the parser's
// own bound (pdf.MaxDepth) refuses them, for the whole document even when a later page is fine.
func TestExtractPDF_RefusesDeepNestingBeforeTheParserRecurses(t *testing.T) {
	t.Parallel()

	deepArrays := strings.Repeat("[", 1<<20)
	definitionChain := strings.Repeat("3 0 obj ", beyondParserDepth) + plainFont +
		strings.Repeat(" endobj", beyondParserDepth)
	cases := []struct {
		name string
		data func(t *testing.T) []byte
	}{
		{name: "a trailer of five mebibytes of arrays", data: func(t *testing.T) []byte {
			data := nestingPDF(t, plainFont, contentStream("Shallow page"))
			deepTrailer := "trailer\n<< /Deep " + strings.Repeat("[", 5<<20) + " "
			return bytes.Replace(data, []byte("trailer\n<<"), []byte(deepTrailer), 1)
		}},
		{name: "an object of dictionaries whose >> is a value", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, contentStream("Shallow page"),
				strings.Repeat("<< /A >> /B ", 1<<10)+"null")
		}},
		{name: "a deflated page stream of arrays", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, deflatedStream(t, deepArrays))
		}},
		{name: "a deflated page stream of dictionaries", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, deflatedStream(t, strings.Repeat("<< /A ", 1<<18)))
		}},
		{name: "an unfiltered page stream of arrays", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, plainStream(deepArrays))
		}},
		{name: "a page stream one level past the bound", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, plainStream(strings.Repeat("[", pdfMaxNesting+1)))
		}},
		{name: "an object stream of arrays", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, contentStream("Shallow page"),
				deflatedStream(t, "9 0 "+deepArrays, "/Type /ObjStm /N 1 /First 4"))
		}},
		{name: "a ToUnicode CMap of arrays", data: func(t *testing.T) []byte {
			return nestingPDF(t, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>",
				contentStream("Shallow page"), deflatedStream(t, deepArrays))
		}},
		{name: "a ToUnicode CMap named only inside an object stream", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, contentStream("Shallow page"),
				deflatedStream(t, "9 0 << /ToUnicode 7 0 R >>", "/Type /ObjStm /N 1 /First 4"),
				deflatedStream(t, deepArrays))
		}},
		{name: "a ToUnicode CMap whose filter is a reference to null", data: func(t *testing.T) []byte {
			return nestingPDF(t, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>",
				contentStream("Shallow page"), plainStream(deepArrays, "/Filter 7 0 R"), "null")
		}},
		{name: "a ToUnicode CMap whose filter array holds a reference", data: func(t *testing.T) []byte {
			return nestingPDF(t, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>",
				contentStream("Shallow page"),
				plainStream(ascii85Body([]byte(deepArrays)), "/Filter [7 0 R]"), "/ASCII85Decode")
		}},
		{name: "an object stream whose filter is a reference to null", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, contentStream("Shallow page"),
				plainStream("9 0 "+deepArrays, "/Type /ObjStm /N 1 /First 4 /Filter 7 0 R"), "null")
		}},
		{name: "a ToUnicode CMap behind a PNG Up predictor", data: func(t *testing.T) []byte {
			// Balanced, so the case measures the nesting guard alone: an array left open at the end
			// of an interpreted stream is closed there by the parser, which
			// TestExtractPDF_EndsAtTheEndOfATruncatedStream pins.
			rows := pngUpRows([]byte(strings.Repeat("[", 1<<12)+strings.Repeat("]", 1<<12)), 4)
			return nestingPDF(t, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>",
				contentStream("Shallow page"),
				deflatedStream(t, string(rows), "/DecodeParms << /Predictor 12 /Columns 4 >>"))
		}},
		{name: "a font offset forged into an untyped stream of arrays", data: func(t *testing.T) []byte {
			data := nestingPDF(t, plainFont, contentStream("Shallow page"), plainStream(parserDeepArrays))
			return forgeXrefOffset(t, data, 3, parserDeepArrays)
		}},
		{name: "a ToUnicode CMap whose /DecodeParms is a reference", data: func(t *testing.T) []byte {
			return nestingPDF(t, fontWithToUnicode, contentStream("Shallow page"),
				deflatedStream(t, predictedRows(parserDeepArrays), "/DecodeParms 7 0 R"),
				"<< /Predictor 12 /Columns 4 >>")
		}},
		{name: "a ToUnicode CMap whose /Predictor is a reference", data: func(t *testing.T) []byte {
			return nestingPDF(t, fontWithToUnicode, contentStream("Shallow page"),
				deflatedStream(t, predictedRows(parserDeepArrays), "/DecodeParms << /Predictor 7 0 R /Columns 4 >>"),
				"12")
		}},
		{name: "an object stream whose /DecodeParms is a reference", data: func(t *testing.T) []byte {
			return compressedFontPDF(t,
				deflatedStream(t, predictedRows("3 0 "+parserDeepArrays), "/Type /ObjStm /N 1 /First 4",
					"/DecodeParms 7 0 R"),
				"<< /Predictor 12 /Columns 4 >>")
		}},
		{name: "an object stream whose /Predictor is a reference", data: func(t *testing.T) []byte {
			return compressedFontPDF(t,
				deflatedStream(t, predictedRows("3 0 "+parserDeepArrays), "/Type /ObjStm /N 1 /First 4",
					"/DecodeParms << /Predictor 7 0 R /Columns 4 >>"),
				"12")
		}},
		{name: "a chain of object definitions", data: func(t *testing.T) []byte {
			return nestingPDF(t, definitionChain, contentStream("Shallow page"))
		}},
		{name: "a too-deep page before a readable one", data: func(t *testing.T) []byte {
			return hostilePDF(t,
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Kids [4 0 R 6 0 R] /Count 2 >>",
				definitionChain,
				"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
				contentStream("Shallow page"),
				"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 7 0 R >> >> /Contents 8 0 R >>",
				plainFont,
				contentStream("Readable page"))
		}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			data := testCase.data(t)

			text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

			if want := fmt.Sprintf(pdfNestingCause, pdfMaxNesting); !strings.Contains(failMessage, want) {
				t.Fatalf("failMessage = %q, want it to carry %q", failMessage, want)
			}
			if text != "" || pages != 0 {
				t.Errorf("failure returned text %q and pages %d, want both empty", text, pages)
			}
		})
	}
}

// TestPageContentNesting_InflatesASharedStreamOnce pins the nesting check's per-document memo
// (pdf-page-reinflate-budget): fifty pages whose /Contents all name one stream inflate it once
// for the check, not once per page, and a too-deep shared stream still fails every page that uses
// it, each from the one recorded verdict.
func TestPageContentNesting_InflatesASharedStreamOnce(t *testing.T) {
	t.Parallel()

	const pageCount = 50
	tooDeep := strings.Repeat("[", pdfMaxNesting+1) + strings.Repeat("]", pdfMaxNesting+1)
	cases := []struct {
		name      string
		content   string
		wantCause string
	}{
		{name: "a shallow stream", content: contentBody("Shared page")},
		{name: "a too-deep stream", content: tooDeep, wantCause: fmt.Sprintf(pdfNestingCause, pdfMaxNesting)},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			data := sharedContentPDF(t, pageCount, plainStream(testCase.content))
			reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatalf("the parser refused the fixture: %v", err)
			}

			memo := newContentNesting()
			for number := 1; number <= pageCount; number++ {
				if cause := pageContentNesting(context.Background(), reader.Page(number), memo); cause != testCase.wantCause {
					t.Fatalf("page %d: cause = %q, want %q", number, cause, testCase.wantCause)
				}
			}
			if memo.inflations != 1 {
				t.Errorf("the shared stream was inflated %d times for %d pages, want once", memo.inflations, pageCount)
			}
		})
	}
}

// TestPageContentNesting_MeasuresEachDirectStream pins why the memo keys a stream by its body
// offset as well as its object: two DIRECT streams in one page's /Contents array report the
// page's own object as theirs, so a memo keyed by object alone would hand the second stream the
// first one's verdict. Here the first is shallow and the second too deep, and the page must fail.
func TestPageContentNesting_MeasuresEachDirectStream(t *testing.T) {
	t.Parallel()

	data := directStreamsPDF(t, "0", strings.Repeat("[", pdfMaxNesting+1)+strings.Repeat("]", pdfMaxNesting+1))
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("the parser refused the fixture: %v", err)
	}
	page := reader.Page(1)

	var streams []pdf.Value
	contents := page.V.Key("Contents")
	for index := range contents.Len() {
		if element := contents.Index(index); element.Kind() == pdf.Stream {
			streams = append(streams, element)
		}
	}
	if len(streams) != 2 {
		t.Fatalf("the page's /Contents holds %d streams, want the fixture's 2", len(streams))
	}
	firstID, firstGen := streams[0].ObjectID()
	secondID, secondGen := streams[1].ObjectID()
	if firstID != secondID || firstGen != secondGen {
		t.Fatalf("the direct streams report objects %d %d and %d %d, want one shared object",
			firstID, firstGen, secondID, secondGen)
	}

	memo := newContentNesting()
	if cause, want := pageContentNesting(context.Background(), page, memo), fmt.Sprintf(pdfNestingCause, pdfMaxNesting); cause != want {
		t.Errorf("cause = %q, want %q", cause, want)
	}
	if memo.inflations != 2 {
		t.Errorf("the page's two direct streams were inflated %d times, want each once (2)", memo.inflations)
	}
}

// sharedContentPDF builds a document of count pages behind one flat /Kids array, every page's
// /Contents naming the same stream, object 3, whose object body is content.
func sharedContentPDF(t *testing.T, count int, content string) []byte {
	t.Helper()

	const firstPage = 4
	kids := make([]string, 0, count)
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", content}
	for number := firstPage; number < firstPage+count; number++ {
		kids = append(kids, fmt.Sprintf("%d 0 R", number))
		objects = append(objects, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 3 0 R >>")
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), count)
	return hostilePDF(t, objects...)
}

// directStreamsPDF builds a one-page document whose /Contents array holds two DIRECT streams,
// first then second. The parser's lexer reads on through a direct stream's body as more of the
// enclosing array, so both bodies must lex as plain values — no `endstream` follows either, as a
// keyword there would fail the page object — and the first body's bytes end where the second
// stream's dictionary begins.
func directStreamsPDF(t *testing.T, first, second string) []byte {
	t.Helper()

	return hostilePDF(t,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents ["+
			"<< /Length %d >>\nstream\n%s\n<< /Length %d >>\nstream\n%s\n] >>",
			len(first), first, len(second), second))
}

// TestExtractPDF_ReadsBracketsThatAreNotDeepSyntax pins the other side of the nesting bound: it
// counts only what the parser reads as nested syntax. Nesting up to the bound itself reads, and
// so do brackets the parser never recurses into — a string's text, and a stream that is not
// syntax at all, such as an embedded font, whatever bytes it carries and whether or not it is
// deflated.
func TestExtractPDF_ReadsBracketsThatAreNotDeepSyntax(t *testing.T) {
	t.Parallel()

	const pageText = "Brackets elsewhere"
	binaryBrackets := strings.Repeat("[", 1<<20)
	cases := []struct {
		name string
		data func(t *testing.T) []byte
	}{
		{name: "a page stream nested exactly to the bound", data: func(t *testing.T) []byte {
			nested := strings.Repeat("[", pdfMaxNesting) + strings.Repeat("]", pdfMaxNesting) + " pop\n"
			return nestingPDF(t, plainFont, plainStream(nested+contentBody(pageText)))
		}},
		{name: "a string full of brackets", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, contentStream(pageText),
				"<< /Title ("+strings.Repeat("[", 1<<10)+") >>")
		}},
		{name: "an unfiltered untyped stream full of brackets", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, contentStream(pageText), plainStream(binaryBrackets))
		}},
		{name: "a deflated untyped font file full of brackets", data: func(t *testing.T) []byte {
			return nestingPDF(t, plainFont, contentStream(pageText),
				deflatedStream(t, binaryBrackets, fmt.Sprintf("/Length1 %d", len(binaryBrackets))))
		}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			data := testCase.data(t)

			text, pages, failMessage := ExtractPDF(context.Background(), data, 0)

			if failMessage != "" {
				t.Fatalf("ExtractPDF failed: %s", failMessage)
			}
			if pages != 1 || !strings.Contains(text, pageText) {
				t.Errorf("text = %q, pages = %d, want the page's own text", text, pages)
			}
		})
	}
}

// truncatedStreamDeadline bounds one ExtractPDF call on a truncated fixture. It is fixed, not
// scaled by the slow-box factor: the parser reads these tiny documents in milliseconds on any
// box, while a read loop that never ends allocates on every turn, so a longer wait only lets a
// regression eat more memory before it fails.
var truncatedStreamDeadline = testtime.Fixed(5 * time.Second)

// extractWithin runs ExtractPDF on data on a goroutine of its own and returns its result. When
// the call has not returned by truncatedStreamDeadline it panics, never t.Fatal: nothing stops
// the parsing goroutine, and only ending the test binary keeps a loop that never ends from
// allocating while the rest of the package runs.
func extractWithin(t *testing.T, data []byte) (text string, pages int, failMessage string) {
	t.Helper()

	type extraction struct {
		text        string
		pages       int
		failMessage string
	}
	done := make(chan extraction, 1)
	go func() {
		var finished extraction
		finished.text, finished.pages, finished.failMessage = ExtractPDF(context.Background(), data, 0)
		done <- finished
	}()

	select {
	case finished := <-done:
		return finished.text, finished.pages, finished.failMessage
	case <-time.After(truncatedStreamDeadline):
		panic(fmt.Sprintf("%s: ExtractPDF did not return within %v", t.Name(), truncatedStreamDeadline))
	}
}

// identityCMap is a /ToUnicode CMap body mapping every one-byte code to the Unicode code point
// of the same number, so a page shown through it reads as its own text.
const identityCMap = "/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
	"1 begincodespacerange\n<00> <FF>\nendcodespacerange\n" +
	"1 beginbfrange\n<00> <FF> <0000>\nendbfrange\n"

// truncatedTails are the shapes a stream can end inside, each left open at end of input.
var truncatedTails = []struct {
	name string
	tail string
}{
	{name: "an unclosed array", tail: "[ 1 2"},
	{name: "a dictionary inside an unclosed array", tail: "[ << /A 1"},
	{name: "an array inside an unclosed dictionary", tail: "<< /K [ 1"},
	{name: "an unterminated hex string", tail: "<41"},
	{name: "a literal string inside an unclosed array", tail: "[ (abc"},
}

// TestExtractPDF_EndsAtTheEndOfATruncatedStream pins that every read loop of the parser ends at
// the end of its input: a page content stream or a /ToUnicode CMap that ends inside open syntax
// still yields the page's text, and an object stream whose /N claims more entries than its body
// holds ends its header search there: the font it was searched for is not in it, so the page
// fails and the document is refused as holding no text — each promptly, through extractWithin.
func TestExtractPDF_EndsAtTheEndOfATruncatedStream(t *testing.T) {
	t.Parallel()

	const pageText = "Before the cut"
	type truncatedCase struct {
		name            string
		data            func(t *testing.T) []byte
		wantFailMessage string
	}
	var cases []truncatedCase
	for _, truncated := range truncatedTails {
		program := contentBody(pageText) + "\n" + truncated.tail
		cases = append(cases,
			truncatedCase{
				name: "a page content stream ending inside " + truncated.name,
				data: func(t *testing.T) []byte {
					return nestingPDF(t, plainFont, plainStream(program))
				},
			},
			truncatedCase{
				name: "a deflated page content stream ending inside " + truncated.name,
				data: func(t *testing.T) []byte {
					return nestingPDF(t, plainFont, deflatedStream(t, program))
				},
			},
			truncatedCase{
				name: "a ToUnicode CMap ending inside " + truncated.name,
				data: func(t *testing.T) []byte {
					return nestingPDF(t, fontWithToUnicode, contentStream(pageText),
						plainStream(identityCMap+truncated.tail))
				},
			},
		)
	}
	const endlessHeader = "/Type /ObjStm /N 1000000000000 /First 4"
	cases = append(cases,
		truncatedCase{
			name:            "an object stream whose /N exceeds its body",
			wantFailMessage: pdfNoTextMessage,
			data: func(t *testing.T) []byte {
				return compressedFontPDF(t, plainStream("9 0 "+plainFont, endlessHeader))
			},
		},
		truncatedCase{
			name:            "a deflated object stream whose /N exceeds its body",
			wantFailMessage: pdfNoTextMessage,
			data: func(t *testing.T) []byte {
				return compressedFontPDF(t, deflatedStream(t, "9 0 "+plainFont, endlessHeader))
			},
		},
	)

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			data := testCase.data(t)

			text, pages, failMessage := extractWithin(t, data)

			if failMessage != testCase.wantFailMessage {
				t.Fatalf("failMessage = %q, want %q", failMessage, testCase.wantFailMessage)
			}
			if testCase.wantFailMessage != "" {
				return
			}
			if pages != 1 || !strings.Contains(text, pageText) {
				t.Errorf("text = %q, pages = %d, want the page's text read before the cut", text, pages)
			}
		})
	}
}

// cmapWithBlock is a /ToUnicode CMap body with a one-byte codespace and the one bf block it is
// given, written the way a producer writes one.
func cmapWithBlock(block string) string {
	return "/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"1 begincodespacerange\n<00> <FF>\nendcodespacerange\n" +
		block + "endcmap\n"
}

// TestExtractPDF_RefusesACMapCountPastItsStack MEASURES that a bf block's declared count costs
// nothing per declared entry: readCmap used to pop and append one entry per count, so a block
// declaring two million entries and holding none appended ~64 MB (bfchar) or ~128 MB (bfrange)
// from a stream of a few dozen bytes. Two million, not four billion, so an unguarded parse still
// fits in memory and the ceiling below fails rather than the box running out of it.
//
// The allocation is measured in this serial test — no t.Parallel(), so no sibling's allocations
// land in the delta.
func TestExtractPDF_RefusesACMapCountPastItsStack(t *testing.T) {
	const (
		declared = 2000000
		// A whole one-page extraction costs well under a mebibyte; eight is still an eighth of
		// what one unguarded block appends, so the ceiling bites if the clamp is bypassed.
		allocCeiling = 8 << 20
	)

	for _, block := range []struct {
		name string
		body string
	}{
		{name: "bfchar", body: fmt.Sprintf("%d beginbfchar\nendbfchar\n", declared)},
		{name: "bfrange", body: fmt.Sprintf("%d beginbfrange\nendbfrange\n", declared)},
	} {
		t.Run(block.name, func(t *testing.T) {
			data := nestingPDF(t, fontWithToUnicode, contentStream("Counted page"),
				deflatedStream(t, cmapWithBlock(block.body)))

			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, pages, failMessage := ExtractPDF(context.Background(), data, 0)
			runtime.ReadMemStats(&after)

			if pages != 1 && failMessage == "" {
				t.Errorf("pages = %d with no failMessage, want the one page read", pages)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated > allocCeiling {
				t.Errorf("extracting a CMap declaring %d %s entries allocated %d bytes, want under %d:"+
					" the block was read by its declared count", declared, block.name, allocated, allocCeiling)
			}
		})
	}
}

// TestExtractPDF_DecodesACMapWhoseCountOverstatesItsEntries pins the other half of the clamp
// above: a block whose count is larger than the entries it holds still decodes those entries,
// as it did before the count was bounded by the stack.
func TestExtractPDF_DecodesACMapWhoseCountOverstatesItsEntries(t *testing.T) {
	t.Parallel()

	for _, block := range []struct {
		name string
		body string
	}{
		{name: "bfchar", body: "3 beginbfchar\n<41> <0058>\n<42> <0059>\nendbfchar\n"},
		{name: "bfrange", body: "3 beginbfrange\n<41> <41> <0058>\n<42> <42> <0059>\nendbfrange\n"},
	} {
		t.Run(block.name, func(t *testing.T) {
			t.Parallel()

			data := nestingPDF(t, fontWithToUnicode, contentStream("AB"),
				plainStream(cmapWithBlock(block.body)))

			text, pages, failMessage := extractWithin(t, data)

			if failMessage != "" {
				t.Fatalf("ExtractPDF failed: %s", failMessage)
			}
			if pages != 1 || !strings.Contains(text, "XY") {
				t.Errorf("text = %q, pages = %d, want the page's AB decoded through the CMap as XY", text, pages)
			}
		})
	}
}

// TestExtractPDF_DropsACMapWithANegativeCount pins that a bf block with a negative count, or an
// end operator with no begin before it, drops the CMap rather than failing the page: the font
// then decodes through no mapping at all, so the page reads as its raw bytes.
func TestExtractPDF_DropsACMapWithANegativeCount(t *testing.T) {
	t.Parallel()

	for _, block := range []struct {
		name string
		body string
	}{
		{name: "a negative bfchar count", body: "-1 beginbfchar\n<41> <0058>\nendbfchar\n"},
		{name: "a negative bfrange count", body: "-1 beginbfrange\n<41> <41> <0058>\nendbfrange\n"},
		{name: "an endbfchar with no beginbfchar", body: "<41> <0058>\nendbfchar\n"},
		{name: "an endbfrange with no beginbfrange", body: "<41> <41> <0058>\nendbfrange\n"},
	} {
		t.Run(block.name, func(t *testing.T) {
			t.Parallel()

			data := nestingPDF(t, fontWithToUnicode, contentStream("AB"),
				plainStream(cmapWithBlock(block.body)))

			text, pages, failMessage := extractWithin(t, data)

			if failMessage != "" {
				t.Fatalf("ExtractPDF failed: %s", failMessage)
			}
			if pages != 1 || !strings.Contains(text, "AB") || strings.Contains(text, "XY") {
				t.Errorf("text = %q, pages = %d, want the page's raw AB with the CMap dropped", text, pages)
			}
		})
	}
}
