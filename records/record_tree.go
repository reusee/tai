package records

import (
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"time"

	"github.com/reusee/tai/tree"
)

// TheoryOfRecordTrees documents the JSONB current-tree store and its
// relationship to the operation stream. See TheoryOfRecordQuery for SQL
// queries over it.
const TheoryOfRecordTrees = `
Record tree theory:
- record_trees stores one current session tree per record as SQLite JSONB.
  Its root value is an object with one field "root". Every node object
  carries name, type, author, time, content, and children; children is
  always an array, possibly empty.
- tree_ops keeps the applied operation history, including modifies and
  deletes, for transcripts and analysis. record_trees is the current tree
  queried through SQLite JSON functions, not a second operation history.
- The recorder writes record_trees when a session closes or stops on a
  failed write. Opening an existing database converts stored records into
  record_trees and rebuilds missing or stale trees from their operation
  streams, so existing sessions remain queryable without a manual step.
- SQL queries join record_trees to sessions for session metadata. A
  recursive CTE with json_each walks descendant nodes; json_extract reads
  one node's fields. The query-record prompt carries the schema and a
  complete recursive query.
`

type recordTreeJSON struct {
	Root recordNodeJSON `json:"root"`
}

type recordNodeJSON struct {
	Name     string           `json:"name"`
	Type     string           `json:"type"`
	Author   string           `json:"author"`
	Time     string           `json:"time"`
	Content  string           `json:"content"`
	Children []recordNodeJSON `json:"children"`
}

func buildRecordNodeJSON(n *tree.Node) recordNodeJSON {
	children := n.Children()
	out := recordNodeJSON{
		Name:     n.Name,
		Type:     string(n.Type),
		Author:   string(n.Author),
		Content:  n.Content,
		Children: make([]recordNodeJSON, 0, len(children)),
	}
	if !n.InsertTime.IsZero() {
		out.Time = n.InsertTime.Format(time.RFC3339Nano)
	}
	for _, child := range children {
		out.Children = append(out.Children, buildRecordNodeJSON(child))
	}
	return out
}

func buildRecordTree(recorder *Recorder, sessionID int64) (recordTreeJSON, int, error) {
	ops, err := loadOps(recorder, sessionID)
	if err != nil {
		return recordTreeJSON{}, 0, err
	}
	tr, _ := tree.ReplayTolerant(ops)
	return recordTreeJSON{Root: buildRecordNodeJSON(tr.Root())}, len(ops), nil
}

func writeRecordTreeJSON(
	recorder *Recorder,
	sessionID int64,
	value recordTreeJSON,
	opCount int,
) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = recorder.db.Exec(
		`INSERT OR REPLACE INTO record_trees (record_id, op_count, tree_json)
		 VALUES (?, ?, jsonb(?))`,
		sessionID, opCount, string(content),
	)
	return err
}

func writeRecordTree(recorder *Recorder, sessionID int64) error {
	value, opCount, err := buildRecordTree(recorder, sessionID)
	if err != nil {
		return err
	}
	return writeRecordTreeJSON(recorder, sessionID, value, opCount)
}

// recordDocumentsLayout reports whether the legacy XML table exists and
// whether it carries the op_count column introduced by a later build.
func recordDocumentsLayout(db *sql.DB) (exists, hasOpCount bool, err error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info('record_documents')`)
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, false, err
		}
		if name == "record_id" {
			exists = true
		}
		if name == "op_count" {
			hasOpCount = true
		}
	}
	return exists, hasOpCount, rows.Err()
}

type legacyRecordXML struct {
	XMLName xml.Name        `xml:"record"`
	Nodes   []legacyNodeXML `xml:"node"`
}

type legacyNodeXML struct {
	Name     string          `xml:"name,attr"`
	Type     string          `xml:"type,attr"`
	Author   string          `xml:"author,attr"`
	Time     string          `xml:"time,attr"`
	Content  string          `xml:",chardata"`
	Children []legacyNodeXML `xml:"node"`
}

func legacyChildrenJSON(children []legacyNodeXML) []recordNodeJSON {
	out := make([]recordNodeJSON, 0, len(children))
	for _, child := range children {
		out = append(out, recordNodeJSON{
			Name:     child.Name,
			Type:     child.Type,
			Author:   child.Author,
			Time:     child.Time,
			Content:  child.Content,
			Children: legacyChildrenJSON(child.Children),
		})
	}
	return out
}

func parseLegacyRecordTree(text string) (recordTreeJSON, error) {
	var legacy legacyRecordXML
	if err := xml.Unmarshal([]byte(text), &legacy); err != nil {
		return recordTreeJSON{}, err
	}
	return recordTreeJSON{Root: recordNodeJSON{
		Name:     "root",
		Type:     string(tree.TypeRoot),
		Author:   string(tree.AuthorProgram),
		Children: legacyChildrenJSON(legacy.Nodes),
	}}, nil
}

func countRecordOps(recorder *Recorder, sessionID int64) (int, error) {
	var count int
	err := recorder.db.QueryRow(
		`SELECT COUNT(*) FROM tree_ops WHERE session_id = ?`, sessionID,
	).Scan(&count)
	return count, err
}

// convertLegacyRecordDocuments converts each old XML row to JSONB. A stale
// op_count with an available operation stream prefers that stream. Otherwise
// the XML document is preserved; unreadable XML falls back to the stream when
// available. If neither source can preserve a record, conversion fails and the
// caller leaves the old table untouched. See migrateRecordTrees.
func convertLegacyRecordDocuments(recorder *Recorder, hasOpCount bool) error {
	selectSQL := `SELECT record_id, document, 0 FROM record_documents ORDER BY record_id`
	if hasOpCount {
		selectSQL = `SELECT record_id, document, op_count FROM record_documents ORDER BY record_id`
	}
	rows, err := recorder.db.Query(selectSQL)
	if err != nil {
		return err
	}
	type legacyRow struct {
		id       int64
		document string
		opCount  int
	}
	var legacyRows []legacyRow
	for rows.Next() {
		var row legacyRow
		if err := rows.Scan(&row.id, &row.document, &row.opCount); err != nil {
			rows.Close()
			return err
		}
		legacyRows = append(legacyRows, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, row := range legacyRows {
		currentCount, err := countRecordOps(recorder, row.id)
		if err != nil {
			return err
		}
		stale := hasOpCount && row.opCount != 0 && row.opCount != currentCount
		var value recordTreeJSON
		if stale && currentCount > 0 {
			value, _, err = buildRecordTree(recorder, row.id)
		} else {
			value, err = parseLegacyRecordTree(row.document)
			if err != nil && currentCount > 0 {
				value, _, err = buildRecordTree(recorder, row.id)
			}
		}
		if err != nil {
			return fmt.Errorf("record %d conversion: %w", row.id, err)
		}
		if err := writeRecordTreeJSON(recorder, row.id, value, currentCount); err != nil {
			return err
		}
	}
	return nil
}

// ensureRecordTrees rebuilds missing and stale current trees from the
// operation streams after legacy conversion.
func ensureRecordTrees(recorder *Recorder) error {
	rows, err := recorder.db.Query(`
SELECT s.id FROM sessions s
LEFT JOIN record_trees t ON t.record_id = s.id
WHERE t.record_id IS NULL
   OR t.op_count != (SELECT COUNT(*) FROM tree_ops o WHERE o.session_id = s.id)
ORDER BY s.id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range ids {
		if err := writeRecordTree(recorder, id); err != nil {
			return err
		}
	}
	return nil
}

// migrateRecordTrees converts the old XML document store before dropping
// it, then ensures every session has a current JSONB tree. A conversion
// failure leaves record_documents untouched so no recorded data is lost.
func migrateRecordTrees(recorder *Recorder) error {
	exists, hasOpCount, err := recordDocumentsLayout(recorder.db)
	if err != nil {
		return err
	}
	if exists {
		if err := convertLegacyRecordDocuments(recorder, hasOpCount); err != nil {
			return err
		}
		if _, err := recorder.db.Exec(`DROP TABLE record_documents`); err != nil {
			return err
		}
	}
	return ensureRecordTrees(recorder)
}
