package pipeline

import (
	"fmt"
	"strings"
	"testing"

	"github.com/reusee/tai/tree"
)

// TestTreeOutlineBounded verifies that a long loop's session-tree outline
// stays within the outline size limit: the newest top-level nodes stay
// whole, the earlier ones are left out with a note naming their count, so
// the round feedback's outline does not grow with the loop's length. See
// TheoryOfSessionTree.
func TestTreeOutlineBounded(t *testing.T) {
	tr := tree.New()
	var err error
	for i := range 300 {
		name := fmt.Sprintf("attempt-%d", i)
		tr, err = tr.Write("root", name, tree.TypeAttempt, tree.AuthorProgram, strings.Repeat("x", 200))
		if err != nil {
			t.Fatal(err)
		}
		tr, err = tr.Write(name, fmt.Sprintf("model-%d", i), tree.TypeModel, tree.AuthorModel, strings.Repeat("y", 200))
		if err != nil {
			t.Fatal(err)
		}
	}
	out := string(treeOutlinePart(tr, "root"))
	if len(out) > maxSessionOutlineBytes+256 {
		t.Fatalf("the outline outgrew its limit: %d bytes", len(out))
	}
	if !strings.Contains(out, "earlier node(s) omitted") {
		t.Fatalf("the outline must name the nodes it left out, got: %s", out)
	}
	if !strings.Contains(out, "attempt-299") {
		t.Fatal("the newest attempt must stay in the outline")
	}
	if strings.Contains(out, "attempt-0 ") {
		t.Fatal("the oldest attempt must be left out of the bounded outline")
	}
}
