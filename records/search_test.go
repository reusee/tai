package records

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/tree"
)

// TestSearchRecordNodes verifies the global record search: it spans every
// recorded session, matches content and metadata case-insensitively, reports
// the node rather than the substring, skips a node the session deleted,
// matches a rewritten node by its final content, and lists the most recent
// session first. See TheoryOfGlobalRecordSearch.
func TestSearchRecordNodes(t *testing.T) {
	scope := dscope.New(
		modes.ForTest(t),
		new(Module),
		stubGetDefaultGenerator,
		stubBuildGenerate,
	).Fork(
		func() DBPath {
			return DBPath(filepath.Join(t.TempDir(), "test.db"))
		},
		func() Enabled {
			return Enabled(true)
		},
	)
	recorder := scope.Get[*Recorder]()
	search := scope.Get[SearchRecordNodes]()

	// The older session: a kept node, a deletion, and a rewrite.
	recorder.StartSession("older")
	tr := tree.New().WithOpSink(recorder.Sink())
	var err error
	tr, err = tr.Write("root", "kept", tree.TypeModel, tree.AuthorModel, "the Widget needs a guard")
	if err != nil {
		t.Fatal(err)
	}
	tr, err = tr.Write("root", "gone", tree.TypeModel, tree.AuthorModel, "widget draft")
	if err != nil {
		t.Fatal(err)
	}
	tr, err = tr.Write("root", "rewritten", tree.TypeModel, tree.AuthorModel, "old widget text")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Modify("rewritten", "new text"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Delete("gone"); err != nil {
		t.Fatal(err)
	}
	recorder.EndSession(nil)

	// The newer session matches through the node's name.
	recorder.StartSession("newer")
	tr = tree.New().WithOpSink(recorder.Sink())
	if _, err := tr.Write("root", "widget-plan", tree.TypeModel, tree.AuthorModel, "plan body"); err != nil {
		t.Fatal(err)
	}
	recorder.EndSession(nil)

	matches, err := search("WIDGET")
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

	// An empty keyword searches nothing.
	none, err := search("  ")
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("an empty keyword must match nothing, got %d", len(none))
	}
}

// TestSearchRecordNodesEscapesLikeMetacharacters verifies that the LIKE
// metacharacters of a keyword match themselves: the underscore in "a_b"
// selects the node that holds the literal text and not a node where it would
// stand for any character, so the ESCAPE clause and escapeLikePattern agree.
// See TheoryOfGlobalRecordSearch.
func TestSearchRecordNodesEscapesLikeMetacharacters(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("escape")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "literal", tree.TypeModel, tree.AuthorModel, "a_b"); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Write("root", "wildcard", tree.TypeModel, tree.AuthorModel, "axb"); err != nil {
			t.Fatal(err)
		}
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
	scope := dscope.New(
		modes.ForTest(t),
		new(Module),
		stubGetDefaultGenerator,
		stubBuildGenerate,
	).Fork(
		func() DBPath {
			return DBPath(filepath.Join(t.TempDir(), "test.db"))
		},
		func() Enabled {
			return Enabled(true)
		},
	)
	recorder := scope.Get[*Recorder]()
	recorder.StartSession("unicode")
	tr := tree.New().WithOpSink(recorder.Sink())
	if _, err := tr.Write("root", "unicode", tree.TypeModel, tree.AuthorModel, "Ärger"); err != nil {
		t.Fatal(err)
	}
	recorder.EndSession(nil)

	matches, err := scope.Get[SearchRecordNodes]()("ärger")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].NodeName != "unicode" {
		t.Fatalf("Unicode case-folded search missed the node: %+v", matches)
	}
	result, err := scope.Get[QueryRecord]()(RecordQuery{XPath: `//node[contains(lower-case(.), 'ärger')]`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 1 || result.Matches[0].Name != "unicode" {
		t.Fatalf("Unicode case-folded query missed the node: %+v", result.Matches)
	}
}

// TestQueryRecord verifies the xpath record query: one expression selects
// nodes from the records document by type, content, session, and position,
// most recent session first, and a scalar expression yields its value.
// See TheoryOfRecordQuery.
func TestQueryRecord(t *testing.T) {
	scope := dscope.New(
		modes.ForTest(t),
		new(Module),
		stubGetDefaultGenerator,
		stubBuildGenerate,
	).Fork(
		func() DBPath {
			return DBPath(filepath.Join(t.TempDir(), "test.db"))
		},
		func() Enabled {
			return Enabled(true)
		},
	)
	recorder := scope.Get[*Recorder]()
	query := scope.Get[QueryRecord]()

	recorder.StartSession("older")
	tr := tree.New().WithOpSink(recorder.Sink())
	var err error
	tr, err = tr.Write("root", "summary-1", tree.TypeSummary, tree.AuthorModel, "- did the work")
	if err != nil {
		t.Fatal(err)
	}
	tr, err = tr.Write("root", "run-error-1", tree.TypeRunError, tree.AuthorProgram, "the build failed")
	if err != nil {
		t.Fatal(err)
	}
	recorder.EndSession(nil)

	recorder.StartSession("newer")
	tr = tree.New().WithOpSink(recorder.Sink())
	if _, err := tr.Write("root", "summary-2", tree.TypeSummary, tree.AuthorModel, "- second"); err != nil {
		t.Fatal(err)
	}
	recorder.EndSession(nil)

	// A type predicate selects one kind across sessions, most recent
	// session first.
	result, err := query(RecordQuery{XPath: `//node[@type='block::summary']`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 2 {
		t.Fatalf("expected 2 summary nodes, got %+v", result.Matches)
	}
	if result.Matches[0].Command != "newer" || result.Matches[1].Command != "older" {
		t.Fatalf("expected the most recent session first, got %+v", result.Matches)
	}
	if result.Matches[0].Name != "summary-2" || result.Matches[0].Type != tree.TypeSummary {
		t.Fatalf("expected the summary node identity, got %+v", result.Matches[0])
	}

	// A content predicate matches the node text, case-insensitively, and
	// the match carries the node's content.
	result, err = query(RecordQuery{XPath: `//node[contains(lower-case(.), 'build')]`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 1 || result.Matches[0].Name != "run-error-1" {
		t.Fatalf("expected the run-error node, got %+v", result.Matches)
	}
	if result.Matches[0].Content != "the build failed" {
		t.Fatalf("expected the node content, got %q", result.Matches[0].Content)
	}

	// A record predicate selects one session's nodes; an unknown record id
	// matches nothing.
	sessionID := result.Matches[0].SessionID
	result, err = query(RecordQuery{XPath: fmt.Sprintf(`//record[@id='%d']//node`, sessionID)})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 2 {
		t.Fatalf("expected the session's 2 nodes, got %+v", result.Matches)
	}
	for _, m := range result.Matches {
		if m.SessionID != sessionID {
			t.Fatalf("session predicate leaked a node of session %d", m.SessionID)
		}
	}
	result, err = query(RecordQuery{XPath: `//record[@id='99999']//node`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 0 {
		t.Fatalf("expected no match for an unknown record id, got %+v", result.Matches)
	}

	// A positional predicate narrows to the newest record; a scalar
	// expression yields its value.
	result, err = query(RecordQuery{XPath: `//record[1]//node`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 1 || result.Matches[0].Name != "summary-2" {
		t.Fatalf("expected the newest record's single node, got %+v", result.Matches)
	}
	result, err = query(RecordQuery{XPath: `count(//record)`})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsValue || result.Value != "2" {
		t.Fatalf("expected the record count, got %+v", result)
	}

	// Attribute selection yields the attribute nodes, and a union merges
	// node-sets in document order.
	result, err = query(RecordQuery{XPath: `//record[@command='newer']//node/@name`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 1 || result.Matches[0].Kind != "attribute" ||
		result.Matches[0].Name != "name" || result.Matches[0].Content != "summary-2" ||
		result.Matches[0].Command != "newer" {
		t.Fatalf("expected the newer record's node name attribute, got %+v", result.Matches)
	}
	result, err = query(RecordQuery{XPath: `//record[@command='older']//node | //record[@command='newer']//node`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 3 || result.Matches[0].Command != "newer" ||
		result.Matches[1].Command != "older" || result.Matches[2].Command != "older" {
		t.Fatalf("expected all 3 nodes in document order, got %+v", result.Matches)
	}
}

// TestRecordQueryLegacyRecordConversion verifies the compatibility rule for
// records written before the document store existed: a session whose
// operation stream is recorded and whose document row is missing is converted
// when the database opens, and the converted record shares one document with
// the records materialized at session close, most recent first.
// See TheoryOfRecordDocuments.
func TestRecordQueryLegacyRecordConversion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy := (Module{}).Recorder(DBPath(path), Enabled(true))
	if legacy == nil {
		t.Fatal("expected a recorder")
	}
	legacy.StartSession("legacy")
	tr := tree.New().WithOpSink(legacy.Sink())
	if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "old question"); err != nil {
		t.Fatal(err)
	}
	legacy.EndSession(nil)
	// An old record holds its operation stream and no document row.
	if _, err := legacy.db.Exec(`DELETE FROM record_documents`); err != nil {
		t.Fatal(err)
	}

	// Opening the database converts the record from its operation stream.
	recorder := (Module{}).Recorder(DBPath(path), Enabled(true))
	if recorder == nil {
		t.Fatal("expected to reopen the database")
	}
	recorder.StartSession("current")
	tr = tree.New().WithOpSink(recorder.Sink())
	if _, err := tr.Write("root", "user-2", tree.TypeUser, tree.AuthorUser, "new question"); err != nil {
		t.Fatal(err)
	}
	recorder.EndSession(nil)

	result, err := queryRecord(recorder, RecordQuery{XPath: `//node[@type='message::user']`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 2 {
		t.Fatalf("expected the legacy and the new user node, got %+v", result.Matches)
	}
	if result.Matches[0].Command != "current" || result.Matches[1].Command != "legacy" {
		t.Fatalf("expected the newest record first, got %+v", result.Matches)
	}
	if result.Matches[1].Content != "old question" {
		t.Fatalf("the converted legacy node must keep its content, got %q", result.Matches[1].Content)
	}
	result, err = queryRecord(recorder, RecordQuery{XPath: `count(//record)`})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsValue || result.Value != "2" {
		t.Fatalf("expected both records in one document, got %+v", result)
	}
}

// TestRecordDocumentStaleStreamReconversion verifies the compatibility rule
// for a document another process materialized while its session still
// recorded: when the operation stream grew past the document, opening the
// database converts the record again, so the query sees the whole stream.
// See TheoryOfRecordDocuments.
func TestRecordDocumentStaleStreamReconversion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stale.db")
	first := (Module{}).Recorder(DBPath(path), Enabled(true))
	if first == nil {
		t.Fatal("expected a recorder")
	}
	first.StartSession("stale")
	tr := tree.New().WithOpSink(first.Sink())
	if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "first"); err != nil {
		t.Fatal(err)
	}
	first.EndSession(nil)
	sessionID, err := latestSessionID(first)
	if err != nil {
		t.Fatal(err)
	}
	// The stream grew past the materialized document, as when another
	// process converted the record while this session still recorded and
	// the recording process then stopped without closing the session.
	if _, err := first.db.Exec(
		`INSERT INTO tree_ops (session_id, seq, time, kind, parent, name, type, author, content)
		 VALUES (?, 2, '2026-01-01T00:00:00Z', 'write', 'root', 'user-2', 'message::user', 'user', 'second')`,
		sessionID,
	); err != nil {
		t.Fatal(err)
	}

	second := (Module{}).Recorder(DBPath(path), Enabled(true))
	if second == nil {
		t.Fatal("expected to reopen the database")
	}
	result, err := queryRecord(second, RecordQuery{XPath: `//node[@name='user-2']`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 1 || result.Matches[0].Content != "second" {
		t.Fatalf("expected the grown stream to reach the query, got %+v", result.Matches)
	}
}

// TestRecordDocumentOldSchemaMigration verifies that a record_documents
// table an earlier build created without the op_count column is upgraded
// when the database opens: the legacy row keeps its standing untouched —
// the upgrade must not rewrite stored documents — and a session recorded
// after the upgrade writes its document again. See TheoryOfRecordDocuments.
func TestRecordDocumentOldSchemaMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	first := (Module{}).Recorder(DBPath(path), Enabled(true))
	if first == nil {
		t.Fatal("expected a recorder")
	}
	first.StartSession("old")
	tr := tree.New().WithOpSink(first.Sink())
	if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "from old schema"); err != nil {
		t.Fatal(err)
	}
	first.EndSession(nil)
	var recordID int64
	var document string
	if err := first.db.QueryRow(
		`SELECT record_id, document FROM record_documents`).Scan(&recordID, &document); err != nil {
		t.Fatal(err)
	}
	// Replace the table with the shape an earlier build created: no
	// op_count column. The document text is tampered with, so a rebuild
	// of the legacy row would show as the original text coming back.
	if _, err := first.db.Exec(`DROP TABLE record_documents`); err != nil {
		t.Fatal(err)
	}
	if _, err := first.db.Exec(
		`CREATE TABLE record_documents (record_id INTEGER PRIMARY KEY, document TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := first.db.Exec(
		`INSERT INTO record_documents (record_id, document) VALUES (?, ?)`,
		recordID, strings.Replace(document, "from old schema", "legacy untouched", 1)); err != nil {
		t.Fatal(err)
	}

	second := (Module{}).Recorder(DBPath(path), Enabled(true))
	if second == nil {
		t.Fatal("expected to reopen the database")
	}
	second.StartSession("new")
	tr = tree.New().WithOpSink(second.Sink())
	if _, err := tr.Write("root", "user-2", tree.TypeUser, tree.AuthorUser, "after upgrade"); err != nil {
		t.Fatal(err)
	}
	second.EndSession(nil)

	result, err := queryRecord(second, RecordQuery{XPath: `//node[@type='message::user']`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matches) != 2 ||
		result.Matches[0].Content != "after upgrade" ||
		result.Matches[1].Content != "legacy untouched" {
		t.Fatalf("expected both user nodes, got %+v", result.Matches)
	}
}

// TestParseRecordQuery verifies the query-record block parsing: the block
// body is the xpath expression, the session-tree parent parameter is
// ignored, an empty body and any query parameter are rejected.
// See TheoryOfRecordQuery.
func TestParseRecordQuery(t *testing.T) {
	query, err := ParseRecordQuery(map[string]string{"parent": "root"}, "  //node[@type='block::summary']\n")
	if err != nil {
		t.Fatal(err)
	}
	if query.XPath != `//node[@type='block::summary']` {
		t.Fatalf("unexpected xpath: %q", query.XPath)
	}

	// An empty body is rejected with the required shape.
	if _, err := ParseRecordQuery(nil, " \n"); err == nil {
		t.Fatal("expected an error for an empty body")
	} else if !strings.Contains(err.Error(), "xpath expression") {
		t.Fatalf("the error must state what the body holds, got %v", err)
	}

	// A header parameter is rejected: the block carries no query parameter.
	if _, err := ParseRecordQuery(map[string]string{"session": "12"}, `//node`); err == nil {
		t.Fatal("expected an error for a query parameter")
	} else if !strings.Contains(err.Error(), "body") {
		t.Fatalf("the error must point at the block body, got %v", err)
	}
}

// TestQueryRecordNestedNodeContent verifies that a matched node element
// carries its own text as content, not the text of the nodes nested inside
// it, so a match reads like the node the session wrote.
// See TheoryOfRecordQuery.
func TestQueryRecordNestedNodeContent(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("nested")
		tr := tree.New().WithOpSink(recorder.Sink())
		var err error
		tr, err = tr.Write("root", "parent-1", tree.TypeModel, tree.AuthorModel, "parent text")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Write("parent-1", "child-1", tree.TypeSummary, tree.AuthorModel, "child text"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		result, err := queryRecord(recorder, RecordQuery{XPath: `//node[@name='parent-1']`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Content != "parent text" {
			t.Fatalf("expected the node's own text, got %+v", result.Matches)
		}
	})
}

// TestRecordDocumentEscaping verifies that a record whose node content
// carries XML metacharacters round-trips through the document store: the
// query reads the original text back, not a truncated or malformed element.
// See TheoryOfRecordDocuments.
func TestRecordDocumentEscaping(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("escape")
		tr := tree.New().WithOpSink(recorder.Sink())
		content := `<change a="1" b='2'>&amp; text</change>`
		if _, err := tr.Write("root", "model-1", tree.TypeModel, tree.AuthorModel, content); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)
		result, err := queryRecord(recorder, RecordQuery{XPath: `//node[@name='model-1']`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Content != content {
			t.Fatalf("the document round trip must keep the content, got %+v", result.Matches)
		}
	})
}

// TestXPathMatchesDocumentRoot verifies that node() matches the document
// node, so a descendant-or-self step reaches the records root element:
// //records selects it and //* counts it. See TheoryOfRecordXPath.
func TestXPathMatchesDocumentRoot(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("root")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "hello"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		result, err := queryRecord(recorder, RecordQuery{XPath: `//records`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Name != "records" {
			t.Fatalf("expected the records root element, got %+v", result.Matches)
		}

		result, err = queryRecord(recorder, RecordQuery{XPath: `count(//*)`})
		if err != nil {
			t.Fatal(err)
		}
		// The records root, the record element, and the user node.
		if !result.IsValue || result.Value != "3" {
			t.Fatalf("expected 3 elements including the root, got %+v", result)
		}

		// A bare slash selects the document node, which the match view
		// names instead of leaving its role empty.
		result, err = queryRecord(recorder, RecordQuery{XPath: `/`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Kind != "document" {
			t.Fatalf("expected the document node, got %+v", result.Matches)
		}
	})
}

// TestQueryRecordReportsCorruptDocument verifies that a stored document the
// query cannot parse surfaces as an error instead of silently dropping the
// record from the result. See TheoryOfRecordQuery.
func TestQueryRecordReportsCorruptDocument(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("corrupt")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "hello"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)
		sessionID, err := latestSessionID(recorder)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := recorder.db.Exec(
			`UPDATE record_documents SET document = '<record>' WHERE record_id = ?`, sessionID); err != nil {
			t.Fatal(err)
		}
		if _, err := queryRecord(recorder, RecordQuery{XPath: `//record`}); err == nil {
			t.Fatal("expected the corrupt document to surface as an error")
		}
	})
}

// TestQueryRecordLoadBudget verifies that the records document holds the
// most recent sessions that fit the query load budget: a store whose
// documents exceed the budget yields a bounded document instead of
// exhausting the process's memory, and the result names the sessions the
// budget left out. See TheoryOfRecordDocuments.
func TestQueryRecordLoadBudget(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		content := strings.Repeat("x", 8<<10)
		for _, name := range []string{"older", "newer"} {
			recorder.StartSession(name)
			tr := tree.New().WithOpSink(recorder.Sink())
			if _, err := tr.Write("root", "model-1", tree.TypeModel, tree.AuthorModel, content); err != nil {
				t.Fatal(err)
			}
			recorder.EndSession(nil)
		}

		saved := recordDocumentLoadBudget
		recordDocumentLoadBudget = 10 << 10
		defer func() { recordDocumentLoadBudget = saved }()

		result, err := queryRecord(recorder, RecordQuery{XPath: `//record`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Command != "newer" {
			t.Fatalf("expected the newest record alone, got %+v", result.Matches)
		}
		if result.OmittedSessions != 1 {
			t.Fatalf("expected one omitted session, got %d", result.OmittedSessions)
		}
	})
}

// TestQueryRecordOversizedRecordOmitted verifies that a record whose
// document alone exceeds the load budget stays out of the document and is
// counted as omitted: one oversized session cannot cost the query its
// memory bound. See TheoryOfRecordDocuments.
func TestQueryRecordOversizedRecordOmitted(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("big")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "model-1", tree.TypeModel, tree.AuthorModel,
			strings.Repeat("x", 8<<10)); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		saved := recordDocumentLoadBudget
		recordDocumentLoadBudget = 4 << 10
		defer func() { recordDocumentLoadBudget = saved }()

		result, err := queryRecord(recorder, RecordQuery{XPath: `//record`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 0 {
			t.Fatalf("a record over the budget must stay out, got %+v", result.Matches)
		}
		if result.OmittedSessions != 1 {
			t.Fatalf("the oversized session must be counted as omitted, got %d", result.OmittedSessions)
		}
		result, err = queryRecord(recorder, RecordQuery{XPath: `count(//record)`})
		if err != nil {
			t.Fatal(err)
		}
		if !result.IsValue || result.Value != "0" {
			t.Fatalf("expected an empty document, got %+v", result)
		}
	})
}

// TestQueryRecordOversizedRecordDoesNotHideOlderRecords verifies that an
// oversized session stays out of the document without ending the load:
// the older sessions that fit the remaining budget still join it, so one
// huge record cannot make the whole history unreachable. See
// TheoryOfRecordDocuments.
func TestQueryRecordOversizedRecordDoesNotHideOlderRecords(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("oldest")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "summary-1", tree.TypeSummary, tree.AuthorModel, "- short"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		recorder.StartSession("huge")
		tr = tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "model-1", tree.TypeModel, tree.AuthorModel,
			strings.Repeat("x", 8<<10)); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		saved := recordDocumentLoadBudget
		recordDocumentLoadBudget = 4 << 10
		defer func() { recordDocumentLoadBudget = saved }()

		result, err := queryRecord(recorder, RecordQuery{XPath: `//record`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Command != "oldest" {
			t.Fatalf("expected the older record to survive the oversized one, got %+v", result.Matches)
		}
		if result.OmittedSessions != 1 {
			t.Fatalf("expected one omitted session, got %d", result.OmittedSessions)
		}
	})
}

// TestQueryRecordNamedRecordBeyondWindow verifies that a record the query
// names by its id joins the document even when the load budget window
// leaves it out, so a specific old session stays reachable however deep
// the store grows. See TheoryOfRecordDocuments.
func TestQueryRecordNamedRecordBeyondWindow(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("target")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "summary-1", tree.TypeSummary, tree.AuthorModel,
			strings.Repeat("y", 1000)); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)
		targetID, err := latestSessionID(recorder)
		if err != nil {
			t.Fatal(err)
		}

		recorder.StartSession("newer")
		tr = tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "summary-2", tree.TypeSummary, tree.AuthorModel,
			strings.Repeat("x", 3000)); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		saved := recordDocumentLoadBudget
		recordDocumentLoadBudget = 4 << 10
		defer func() { recordDocumentLoadBudget = saved }()

		// The budget window holds the newer record and leaves the older
		// one out.
		result, err := queryRecord(recorder, RecordQuery{XPath: `//record`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Command != "newer" {
			t.Fatalf("expected only the newer record inside the budget, got %+v", result.Matches)
		}
		if result.OmittedSessions != 1 {
			t.Fatalf("expected the older record to be omitted, got %d", result.OmittedSessions)
		}

		// Naming the older record loads it into the document.
		result, err = queryRecord(recorder, RecordQuery{
			XPath: fmt.Sprintf(`//record[@id='%d']//node`, targetID),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 1 || result.Matches[0].Content != strings.Repeat("y", 1000) {
			t.Fatalf("expected the named record's node, got %+v", result.Matches)
		}
		if result.OmittedSessions != 0 {
			t.Fatalf("the named record must join the document, got %d omitted", result.OmittedSessions)
		}
	})
}

// TestXpNamedRecordIDs verifies that the record-id extraction reaches an
// equality against a record's id attribute wherever the expression holds
// it — a plain predicate, a disjunction, a union, a function argument — and
// ignores every other comparison, so the load pins exactly the sessions the
// query names. See TheoryOfRecordQuery.
func TestXpNamedRecordIDs(t *testing.T) {
	cases := []struct {
		xpath string
		want  []int64
	}{
		{`//record[@id='12']//node`, []int64{12}},
		{`//record[@id=12]`, []int64{12}},
		{`//record[@id='12' or @id='34']`, []int64{12, 34}},
		{`//record[@id='12'] | //record[@id='34']`, []int64{12, 34}},
		{`count(//record[@id='12'])`, []int64{12}},
		{`//record[@id!='12']`, nil},
		{`//record[@status='error']`, nil},
		{`//node[@name='id']`, nil},
	}
	for _, c := range cases {
		expr, err := parseXPath(c.xpath)
		if err != nil {
			t.Fatalf("parse %q: %v", c.xpath, err)
		}
		got := xpNamedRecordIDs(expr)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%q: got %v, want %v", c.xpath, got, c.want)
		}
	}
}

// TestQueryRecordQueriesAreSerialized verifies that a query waits for the
// recorder's query lock: several query-record blocks in one response are
// prefetched at parse time, and serializing them keeps the memory of one
// records document instead of one per block. See TheoryOfRecordDocuments.
func TestQueryRecordQueriesAreSerialized(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("serial")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "hello"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		recorder.queryMu.Lock()
		done := make(chan error, 1)
		go func() {
			_, err := queryRecord(recorder, RecordQuery{XPath: `//node`})
			done <- err
		}()
		select {
		case err := <-done:
			recorder.queryMu.Unlock()
			t.Fatalf("the query passed the held query lock: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		recorder.queryMu.Unlock()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

// TestXPathAttributeHasNoSiblings verifies that the sibling axes see no
// siblings of an attribute node: an attribute is not among its element's
// children, so preceding-sibling from it matches nothing. See
// TheoryOfRecordXPath.
func TestXPathAttributeHasNoSiblings(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("siblings")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "hello"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		result, err := queryRecord(recorder, RecordQuery{XPath: `//node/@name/preceding-sibling::node()`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 0 {
			t.Fatalf("an attribute node has no preceding siblings, got %+v", result.Matches)
		}
	})
}

// TestXPathBooleanComparisonConvertsNodeSetAsWhole verifies the XPath 1.0
// comparison rule: a boolean operand converts a node-set to a boolean as a
// whole, so an empty node-set equals false() and a non-empty one equals
// true(), instead of comparing node strings to the boolean one by one.
// See TheoryOfRecordXPath.
func TestXPathBooleanComparisonConvertsNodeSetAsWhole(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("bool")
		tr := tree.New().WithOpSink(recorder.Sink())
		if _, err := tr.Write("root", "user-1", tree.TypeUser, tree.AuthorUser, "hello"); err != nil {
			t.Fatal(err)
		}
		recorder.EndSession(nil)

		result, err := queryRecord(recorder, RecordQuery{XPath: `//node[@name='missing'] = false()`})
		if err != nil {
			t.Fatal(err)
		}
		if !result.IsValue || result.Value != "true" {
			t.Fatalf("an empty node-set must equal false(), got %+v", result)
		}
		result, err = queryRecord(recorder, RecordQuery{XPath: `//node = true()`})
		if err != nil {
			t.Fatal(err)
		}
		if !result.IsValue || result.Value != "true" {
			t.Fatalf("a non-empty node-set must equal true(), got %+v", result)
		}
	})
}
