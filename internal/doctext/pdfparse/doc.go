// Package pdfparse is apogee's in-tree copy of the PDF parser github.com/ledongthuc/pdf, itself
// a fork of rsc.io/pdf. It is the parser internal/doctext extracts text with, and nothing else
// imports it.
//
// # Provenance
//
// The files ascii85.go, lex.go, name.go, page.go, ps.go, read.go and text.go are the root
// package of github.com/ledongthuc/pdf at v0.0.0-20250511090121-5959a4027728 (upstream commit
// 5959a4027728), copied verbatim apart from the package clause and gofmt; the upstream
// examples/ and pdfpasswd/ directories were not copied. The code is the Go Authors' and stays
// under its BSD-style licence, kept beside it in LICENSE.
//
// The parser lives here rather than as a module dependency so it can be fixed at the root: it
// was written for well-formed documents, and apogee feeds it whatever a user or a download hands
// over.
//
// # Lint
//
// golangci-lint skips this directory (.golangci.yml) so the copy stays diffable against
// upstream: restyling it to apogee's gate would bury the local patches below in churn. gofmt
// still holds over it, and `make lint` runs a plain `go vet ./internal/doctext/pdfparse/` after
// golangci-lint, so CI vets it too. The hostile-input class a linter would not catch anyway —
// panics, unbounded loops and allocations on malformed documents — is covered by fuzzing:
// FuzzExtractPDF in internal/doctext drives this parser through doctext's extraction.
//
// # Local patches
//
// Every change made to the copied files after the copy is listed here, one entry per patch, so
// the distance from upstream is readable without a diff.
//
//   - Recursion bound (lex.go, read.go, page.go): MaxDepth bounds both ways the parser recurses —
//     buffer.readArray, buffer.readDict and readObject's `N G obj` definition each enter a level
//     of a per-buffer count, and Reader.resolve enters a level of a per-Reader count for every
//     object it loads — and a level past it panics with ErrTooDeep, both counts restored by
//     defer. The three recovers in page.go (Page.GetPlainText, GetTextByColumn, GetTextByRow)
//     re-panic ErrTooDeep instead of returning it as the page's error, so it fails the document,
//     and Reader.GetPlainText panics with it where it returned a page error. The per-Reader count
//     makes a Reader unsafe for concurrent use.
//   - End of input (lex.go, read.go): every read loop ends at the end of its input. Where
//     allowEOF lets a content stream, CMap or object stream end, readToken returns io.EOF and
//     readByte a space on every later call, so a loop waiting for its closer never ended:
//     buffer.readArray now closes an unclosed array there, as readDict already closed a
//     dictionary, buffer.readHexString closes an unterminated hex string, and the header loop
//     of an object stream in Reader.resolve stops there whatever its /N claims. Beside them,
//     buffer.readLiteralString no longer keeps that stand-in space as the last byte of an
//     unterminated string.
//   - Odd-digit hex string (lex.go): buffer.readHexString reads a closed hex string with an odd
//     number of digits as if a final 0 followed its last digit (`<414>` reads "A@"), as the PDF
//     reference specifies, where it took the closing `>` as a digit and panicked with a
//     malformed hex string; a digit that is not hex still does.
//   - Silent dictionary reader (lex.go): buffer.readDict no longer prints a DEBUG line to
//     stdout before it panics on a key that is not a name. The print ran whatever DebugOn said
//     and wrote the document's own bytes, escape sequences included, to the terminal; the panic
//     still carries the key in its message, so a dictionary with a non-name key fails as before.
//   - Stack bound (ps.go, page.go): Stack.Push panics with ErrStackOverflow once the stack holds
//     MaxStack operands, so every push of an Interpret call counts — its own and an operator
//     callback's, such as readCmap's pushes at findresource, begincmap and defineresource. A CMap
//     keeps 2 (bfchar) or 3 (bfrange) operands per entry on the stack until the block's end
//     operator, so one bf block of more than MaxStack/2 bfchar or MaxStack/3 bfrange entries fails
//     its page; a conforming block holds at most 100. The three recovers in page.go return
//     ErrStackOverflow as the page's error (pageError) rather than re-panicking it as they do
//     ErrTooDeep, so a stack past the bound fails only the page whose content stream or font CMap
//     it is.
//   - CMap entry count (page.go): readCmap loops over a bfchar or bfrange block's declared count
//     only as far as the operands on the stack reach — stk.Len()/2 pairs at endbfchar,
//     stk.Len()/3 triples at endbfrange — where it popped and appended an entry per declared
//     count, so `2000000 beginbfchar endbfchar` allocated an entry for each. An overstated count
//     still decodes the block's real entries, as before; a negative count, or an end operator
//     with no begin before it, drops the CMap (readCmap returns nil, so the font decodes through
//     nopEncoder) where it panicked and failed the page. The count is reset after each block.
//   - CMap lookup index (page.go): cmap.Decode looks a character up in an index readCmap builds
//     once the CMap is read — bfchar as a map keyed by the code's bytes, bfrange per code width as
//     sorted bounds, each slot between them holding its winning range, found by binary search —
//     where it scanned every bfchar and then every bfrange for each character, so a page's cost
//     grew with the CMap's entry count. Where entries overlap or repeat, the first in append order
//     still wins, as in the scan, and bounds still compare as strings. readCmap drops a CMap
//     (returns nil, so the font decodes through nopEncoder) that declares more than
//     maxCmapEntries bfchar and bfrange entries together, or more than maxCmapCodespaceRanges
//     codespace ranges, which bounds the codespace scan Decode still makes for each character.
//   - Cancellable page text (page.go): Page.GetPlainText takes a context.Context, and its
//     Interpret callback checks ctx.Err() before every content-stream operator, panicking with it
//     (wrapped in pageCancelled) once it is cancelled; the page's recover returns the context's
//     own error as the page's error. A page saw its caller's cancellation only through the reads
//     beneath it, so a short deflated stream of many text operators over a large CMap ran to its
//     end whatever its caller wanted. Reader.GetPlainText takes a ctx too and passes it to each
//     page; GetTextByColumn and GetTextByRow, which apogee does not call, take none.
//   - Xref subsection bound (read.go): readXrefTableData refuses a classic table's subsection,
//     and readXrefStreamData a stream's /Index pair, whose start or count is negative or whose
//     start plus count passes a bound — the document's size in bytes for a table, the newest
//     stream's /Size for every stream in the Prev chain, since that /Size sized the table and a
//     Prev stream's own is often absent — before the entry loop, compared without adding so the
//     sum cannot wrap. Each grew the table to whatever a subsection named, so `xref 2000000 1` in
//     a few hundred bytes grew it to two million entries, and a stream /Index past /Size read
//     rows (from nothing, under /W [0 0 0]) until it indexed past the table and panicked.
//   - Value object identity (read.go): Value.ObjectID returns the number and generation of the
//     indirect object a Value was resolved from, and Value.StreamOffset a stream's body offset,
//     so a caller can tell one stream of a document from another: doctext checks a content
//     stream's nesting once per document however many pages share it. Upstream exposes neither.
//   - Page list (page.go, read.go): Reader.Page finds its page in a list of the page tree's /Page
//     leaves the Reader keeps, built by one walk of /Kids in document order that each call
//     extends only as far as the page it asks for and the next resumes, where every call
//     descended from the root again, so reading a flat tree's N pages resolved about N²/2 kids.
//     No kid past the page asked for is resolved, as before. A page is now numbered by its place
//     among the leaves rather than by the /Count of the /Pages nodes before it, so a node whose
//     /Count lies no longer shifts the pages after it, and a leaf past the root's /Count is still
//     found if a caller asks for it. A /Kids array that names its own ancestor is still
//     followed until the Reader's source stops it. Font.Encoder and Font.getEncoder take pointer
//     receivers, so a Font's encoder — a parsed ToUnicode CMap — is built once per Font where a
//     value receiver dropped it and every Tf parsed the CMap again.
package pdfparse
