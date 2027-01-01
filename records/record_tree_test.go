package records

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/reusee/tai/tree"
)

func requireRecordDocumentsDropped(t *testing.T, recorder *Recorder) {
	t.Helper()
	var count int
	err := recorder.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
        WHERE type = 'table' AND name = 'record_documents'`).Scan(&count)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("record_documents must be dropped after conversion")
	}
}

// TestRecordTreeLegacyXMLWithoutOperations verifies that a valid legacy
// document is preserved even when no operation stream exists for it.
func TestRecordTreeLegacyXMLWithoutOperations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	recorder := (Module{}).Recorder(DBPath(path), Enabled(true))
	if recorder == nil {
		t.Fatal("expected a recorder")
	}
	result, err := recorder.db.Exec(`INSERT INTO sessions (command, start_time)
        VALUES ('legacy', '2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	_, err = recorder.db.Exec(`CREATE TABLE record_documents (
        record_id INTEGER PRIMARY KEY,
        document TEXT NOT NULL,
        op_count INTEGER NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	document := `<record><node name="user-1" type="message::user" author="user" time="2026-01-01T00:00:00Z">old question</node></record>`
	_, err = recorder.db.Exec(`INSERT INTO record_documents
        (record_id, document, op_count) VALUES (?, ?, 1)`, id, document)
	if err != nil {
		t.Fatal(err)
	}
	if err := recorder.db.Close(); err != nil {
		t.Fatal(err)
	}

	recorder = (Module{}).Recorder(DBPath(path), Enabled(false))
	if recorder == nil {
		t.Fatal("valid legacy XML must survive when no operation stream exists")
	}
	var content string
	err = recorder.db.QueryRow(`SELECT json_extract(tree_json, '$.root.children[0].content')
        FROM record_trees WHERE record_id = ?`, id).Scan(&content)
	if err != nil {
		t.Fatal(err)
	}
	if content != "old question" {
		t.Fatalf("legacy content was not preserved: %q", content)
	}
	requireRecordDocumentsDropped(t, recorder)
}

// TestRecordTreeStaleDocumentRebuild verifies that a stale legacy document
// is rebuilt from the complete operation stream.
func TestRecordTreeStaleDocumentRebuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stale.db")
	recorder := (Module{}).Recorder(DBPath(path), Enabled(true))
	if recorder == nil {
		t.Fatal("expected a recorder")
	}
	recorder.StartSession("stale")
	tr := tree.New().WithOpSink(recorder.Sink())
	tr = writeRecordTestNode(t, tr, "root", "user-1", tree.TypeUser, tree.AuthorUser, "first")
	tr = writeRecordTestNode(t, tr, "root", "user-2", tree.TypeUser, tree.AuthorUser, "second")
	recorder.EndSession(nil)
	id, err := latestSessionID(recorder)
	if err != nil {
		t.Fatal(err)
	}

	_, err = recorder.db.Exec(`CREATE TABLE record_documents (
        record_id INTEGER PRIMARY KEY,
        document TEXT NOT NULL,
        op_count INTEGER NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	document := `<record><node name="user-1" type="message::user" author="user">legacy stale</node></record>`
	_, err = recorder.db.Exec(`INSERT INTO record_documents
        (record_id, document, op_count) VALUES (?, ?, 1)`, id, document)
	if err != nil {
		t.Fatal(err)
	}
	if err := recorder.db.Close(); err != nil {
		t.Fatal(err)
	}

	recorder = (Module{}).Recorder(DBPath(path), Enabled(false))
	if recorder == nil {
		t.Fatal("expected to reopen the database")
	}
	var children string
	err = recorder.db.QueryRow(`SELECT json_extract(tree_json, '$.root.children')
        FROM record_trees WHERE record_id = ?`, id).Scan(&children)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(children, "second") || strings.Contains(children, "legacy stale") {
		t.Fatalf("stale document must be rebuilt from operations: %s", children)
	}
	requireRecordDocumentsDropped(t, recorder)
}
