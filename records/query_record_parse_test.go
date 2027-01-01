package records

import (
	"strings"
	"testing"
)

func TestParseRecordQuery(t *testing.T) {
	query, err := ParseRecordQuery(map[string]string{"parent": "root"}, `  SELECT COUNT(*) FROM record_trees;
`)
	if err != nil {
		t.Fatal(err)
	}
	if query.SQL != "SELECT COUNT(*) FROM record_trees;" {
		t.Fatalf("unexpected SQL: %q", query.SQL)
	}
	if _, err := ParseRecordQuery(nil, ""); err == nil || !strings.Contains(err.Error(), "one SQL SELECT") {
		t.Fatalf("empty body must be rejected with usage, got %v", err)
	}
	if _, err := ParseRecordQuery(map[string]string{"session": "12"}, "SELECT 1"); err == nil || !strings.Contains(err.Error(), "unknown parameter") {
		t.Fatalf("unknown parameter must be rejected, got %v", err)
	}
}

func TestQueryRecordRejectsWrites(t *testing.T) {
	withRecorder(t, true, func(recorder *Recorder) {
		for _, statement := range []string{
			"DELETE FROM sessions",
			"PRAGMA query_only = OFF",
			"SELECT 1; DELETE FROM sessions",
			"WITH x AS (SELECT 1) DELETE FROM sessions",
		} {
			if _, err := queryRecord(recorder, RecordQuery{SQL: statement}); err == nil {
				t.Fatalf("write or multiple statement was accepted: %s", statement)
			}
		}

		result, err := queryRecord(recorder, RecordQuery{SQL: `SELECT ';' AS semi`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Rows) != 1 || result.Rows[0][0] != ";" {
			t.Fatalf("a quoted semicolon must remain valid, got %+v", result.Rows)
		}
	})
}
