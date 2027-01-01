package records

import (
	"testing"

	"github.com/reusee/tai/tree"
)

func writeRecordTestNode(
	t *testing.T,
	tr *tree.Tree,
	parent, name string,
	typ tree.Type,
	author tree.Author,
	content string,
) *tree.Tree {
	t.Helper()
	next, err := tr.Write(parent, name, typ, author, content)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

// TestSearchRecordNodes verifies the global record search: it spans every
// recorded session, matches content and metadata case-insensitively, skips a
// deleted node, matches a rewritten node by its final content, and lists the
// most recent session first. See TheoryOfGlobalRecordSearch.
func TestSearchRecordNodes(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("older")
		tr := tree.New().WithOpSink(recorder.Sink())
		tr = writeRecordTestNode(t, tr, "root", "kept", tree.TypeModel, tree.AuthorModel, "the Widget needs a guard")
		tr = writeRecordTestNode(t, tr, "root", "gone", tree.TypeModel, tree.AuthorModel, "widget draft")
		tr = writeRecordTestNode(t, tr, "root", "rewritten", tree.TypeModel, tree.AuthorModel, "old widget text")
		if _, err := tr.Modify("rewritten", "new text"); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Delete("gone"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		recorder.StartSession("newer")
		tr = tree.New().WithOpSink(recorder.Sink())
		tr = writeRecordTestNode(t, tr, "root", "widget-plan", tree.TypeModel, tree.AuthorModel, "plan body")
		recorder.EndSession(nil)

		matches, err := searchRecordNodes(recorder, "WIDGET")
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) != 2 {
			t.Fatalf("expected 2 matches, got %d: %+v", len(matches), matches)
		}
		newer, kept := matches[0], matches[1]
		if newer.Command != "newer" || newer.NodeName != "widget-plan" ||
			newer.ContentLine != -1 || newer.Preview != "plan body" {
			t.Fatalf("expected the newer session's metadata match first, got %+v", newer)
		}
		if kept.Command != "older" || kept.NodeName != "kept" ||
			kept.ContentLine != 0 || kept.Preview != "the Widget needs a guard" {
			t.Fatalf("expected the older session's content match second, got %+v", kept)
		}
		if newer.StartTime == "" || newer.SessionID == kept.SessionID {
			t.Fatalf("expected the sessions' identities, got %+v and %+v", newer, kept)
		}

		none, err := searchRecordNodes(recorder, "  ")
		if err != nil {
			t.Fatal(err)
		}
		if len(none) != 0 {
			t.Fatalf("an empty keyword must match nothing, got %d", len(none))
		}
	})
}

// TestSearchRecordNodesEscapesLikeMetacharacters verifies that LIKE
// metacharacters match themselves rather than acting as wildcards.
func TestSearchRecordNodesEscapesLikeMetacharacters(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("escape")
		tr := tree.New().WithOpSink(recorder.Sink())
		tr = writeRecordTestNode(t, tr, "root", "literal", tree.TypeModel, tree.AuthorModel, "a_b")
		tr = writeRecordTestNode(t, tr, "root", "wildcard", tree.TypeModel, tree.AuthorModel, "axb")
		recorder.EndSession(nil)

		matches, err := searchRecordNodes(recorder, "a_b")
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) != 1 || matches[0].NodeName != "literal" {
			t.Fatalf("expected the literal underscore node alone, got %+v", matches)
		}
	})
}

func TestRecordSearchUnicodeCaseFolding(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("unicode")
		tr := tree.New().WithOpSink(recorder.Sink())
		tr = writeRecordTestNode(t, tr, "root", "unicode", tree.TypeModel, tree.AuthorModel, "Ärger")
		recorder.EndSession(nil)

		matches, err := searchRecordNodes(recorder, "ärger")
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) != 1 || matches[0].NodeName != "unicode" {
			t.Fatalf("Unicode case-folded search missed the node: %+v", matches)
		}
	})
}
