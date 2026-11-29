package doctext

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/testtime"
)

// fuzzExtractionBudget is how long one fuzzed extraction may run before the target calls it a
// hang. It is generous on purpose: the slowest seed — the inflate bomb, whose preflight inflates
// pdfMaxInflatedBytes before refusing — takes seconds under -race, and a slow box scales it
// further through testtime.Budget. A document that outlives it has escaped every bound the
// extractor documents, which is the finding this target exists to make.
const fuzzExtractionBudget = 2 * time.Minute

// FuzzExtractPDF feeds arbitrary bytes and an arbitrary text budget to the extractor and holds
// it to the result shape it documents, whatever the bytes are:
//
//   - nothing panics out of it (extractPDF recovers the parser's panics into a failMessage);
//   - a failure returns no text and no pages;
//   - a success returns text and between 1 and pdfMaxPages pages — a success needs a page that
//     carried text, and the walk never goes past pdfMaxPages;
//   - the parser never makes more than pdfMaxReads reads;
//   - a positive text budget never yields MORE pages than no budget at all, when both succeed:
//     the budgeted walk is a prefix of the unbudgeted one, and the last kept page only grows.
//
// The byte bound itself is not asserted: walkPages tests the running byte count only after a
// page is kept, so the text overshoots the budget by up to one page, and the page comparison is
// the computable form of that guarantee.
//
// The seed corpus under testdata/fuzz/FuzzExtractPDF/ is the five testdata/*.pdf fixtures and
// the hostile documents pdf_test.go builds (an inflate bomb, a reference cycle, nesting past the
// bound, an absurd xref /Size, an unterminated hex string), each with a text budget.
func FuzzExtractPDF(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte, maxTextBytes int) {
		text, pages, failMessage := checkedExtraction(t, data, maxTextBytes)

		if failMessage != "" {
			if text != "" || pages != 0 {
				t.Errorf("failure %q returned text %q and pages %d, want both empty", failMessage, text, pages)
			}
		} else {
			if text == "" {
				t.Errorf("success returned no text and no failMessage")
			}
			if pages < 1 || pages > pdfMaxPages {
				t.Errorf("success returned pages = %d, want 1..%d", pages, pdfMaxPages)
			}
		}

		if maxTextBytes <= 0 || failMessage != "" {
			return
		}
		_, unbudgetedPages, unbudgetedFailure := checkedExtraction(t, data, 0)
		if unbudgetedFailure == "" && pages > unbudgetedPages {
			t.Errorf("budget %d yielded %d pages, more than the %d pages with no budget",
				maxTextBytes, pages, unbudgetedPages)
		}
	})
}

// checkedExtraction runs one extraction under the hang budget and fails the input if the
// extraction outlived it or charged more reads than pdfMaxReads. It returns extractPDF's results.
func checkedExtraction(t *testing.T, data []byte, maxTextBytes int) (string, int, string) {
	t.Helper()

	budget := testtime.Budget(fuzzExtractionBudget)
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	source := &budgetedReaderAt{ctx: ctx, source: bytes.NewReader(data)}
	text, pages, failMessage := extractPDF(source, data, maxTextBytes)

	if ctx.Err() != nil {
		t.Fatalf("extraction (budget %d) did not finish within %v: the document escaped every bound",
			maxTextBytes, budget)
	}
	if source.reads > pdfMaxReads {
		t.Errorf("extraction (budget %d) made %d reads, past pdfMaxReads = %d",
			maxTextBytes, source.reads, pdfMaxReads)
	}
	return text, pages, failMessage
}
