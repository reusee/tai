package records

import (
	"testing"

	"github.com/reusee/tai/tree"
)

// TestQueryRecord verifies recursive SQL queries over JSONB current trees.
func TestQueryRecord(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		recorder.StartSession("older")
		tr := tree.New().WithOpSink(recorder.Sink())
		tr = writeRecordTestNode(t, tr, "root", "summary-1", tree.TypeSummary, tree.AuthorModel, "- did the work")
		tr = writeRecordTestNode(t, tr, "root", "run-error-1", tree.TypeRunError, tree.AuthorProgram, "the build failed")
		special := `<change a="1" b='2'>&amp; text</change>`
		tr = writeRecordTestNode(t, tr, "root", "model-1", tree.TypeModel, tree.AuthorModel, special)
		recorder.EndSession(nil)

		recorder.StartSession("newer")
		tr = tree.New().WithOpSink(recorder.Sink())
		tr = writeRecordTestNode(t, tr, "root", "summary-2", tree.TypeSummary, tree.AuthorModel, "- second")
		recorder.EndSession(nil)

		result, err := queryRecord(recorder, RecordQuery{SQL: `
WITH RECURSIVE walk(record_id, node) AS (
    SELECT record_id, json_extract(tree_json, '$.root') FROM record_trees
    UNION ALL
    SELECT w.record_id, child.value
    FROM walk w, json_each(w.node, '$.children') AS child
)
SELECT s.command, json_extract(w.node, '$.name'),
       json_extract(w.node, '$.type'), json_extract(w.node, '$.content')
FROM walk w JOIN sessions s ON s.id = w.record_id
ORDER BY w.record_id DESC`})
		if err != nil {
			t.Fatal(err)
		}
		contents := make(map[string]string)
		var summaries []string
		for _, row := range result.Rows {
			contents[row[1]] = row[3]
			if row[2] == string(tree.TypeSummary) {
				summaries = append(summaries, row[0]+"/"+row[1])
			}
		}
		if len(summaries) != 2 || summaries[0] != "newer/summary-2" || summaries[1] != "older/summary-1" {
			t.Fatalf("summaries mismatch: %+v", result.Rows)
		}
		if contents["run-error-1"] != "the build failed" || contents["model-1"] != special {
			t.Fatalf("content mismatch: %+v", result.Rows)
		}

		result, err = queryRecord(recorder, RecordQuery{SQL: `SELECT COUNT(*) FROM record_trees`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Rows) != 1 || result.Rows[0][0] != "2" {
			t.Fatalf("expected two records, got %+v", result.Rows)
		}

		result, err = queryRecord(recorder, RecordQuery{SQL: `SELECT record_id FROM record_trees WHERE record_id = 99999`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Rows) != 0 {
			t.Fatalf("expected no rows, got %+v", result.Rows)
		}
	})
}
