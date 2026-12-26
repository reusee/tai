package records

import (
	"strconv"
	"strings"
	"testing"

	"github.com/reusee/tai/tree"
)

// TestXPathStringBudget verifies that an XPath predicate which builds a
// subtree string per candidate node fails with the budget error instead of
// exhausting the process's memory: one such predicate over a large
// document would otherwise copy the document's entire text once per node.
// See TheoryOfRecordXPath.
func TestXPathStringBudget(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("big")
		tr := tree.New().WithOpSink(recorder.Sink())
		for i := range 8 {
			var err error
			tr, err = tr.Write("root", "model-"+strconv.Itoa(i), tree.TypeModel, tree.AuthorModel,
				strings.Repeat("word ", 100000))
			if err != nil {
				t.Fatal(err)
			}
		}
		recorder.EndSession(nil)

		savedBudget := recordDocumentLoadBudget
		recordDocumentLoadBudget = 32 << 20
		defer func() { recordDocumentLoadBudget = savedBudget }()

		savedStringBudget := xpathStringBudget
		xpathStringBudget = 2 << 20
		defer func() { xpathStringBudget = savedStringBudget }()

		_, err := queryRecord(recorder, RecordQuery{XPath: `count(//node[contains(lower-case(.), 'word')])`})
		if err == nil {
			t.Fatal("expected the string budget error")
		}
		if !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected a budget error, got %v", err)
		}
	})
}

// TestXPathStringBudgetNodeSetComparison verifies that a comparison with
// a node-set operand charges the shared string budget inside its
// comparison loop: the loop builds one subtree string per candidate node
// and must fail with the budget error once the budget is spent instead of
// running to the end of the loop. See TheoryOfRecordXPath.
func TestXPathStringBudgetNodeSetComparison(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("big")
		tr := tree.New().WithOpSink(recorder.Sink())
		for i := range 8 {
			var err error
			tr, err = tr.Write("root", "model-"+strconv.Itoa(i), tree.TypeModel, tree.AuthorModel,
				strings.Repeat("word ", 100000))
			if err != nil {
				t.Fatal(err)
			}
		}
		recorder.EndSession(nil)

		saved := xpathStringBudget
		xpathStringBudget = 2 << 20
		defer func() { xpathStringBudget = saved }()

		_, err := queryRecord(recorder, RecordQuery{XPath: `//node = 'zzz'`})
		if err == nil {
			t.Fatal("expected the string budget error")
		}
		if !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected a budget error, got %v", err)
		}
	})
}
