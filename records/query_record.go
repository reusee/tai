package records

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// TheoryOfRecordQuery documents the SQL query model over the recorded
// sessions. See TheoryOfRecordTrees for the stored tree shape.
const TheoryOfRecordQuery = `
Record query theory:
- SQL is the only query interface. One read-only SQLite SELECT, or a WITH
  clause ending in SELECT, reads the sessions, tree_ops, and record_trees
  tables. Session metadata comes from sessions; the operation history stays
  in tree_ops; the current tree is the JSONB value in record_trees.
- A recursive CTE with json_each walks descendant nodes, and json_extract
  reads one node's fields. Queries join record_trees.record_id to
  sessions.id for session metadata and order by sessions.id DESC for the
  newest session first.
- The result is generic: column names plus rows of text values. SQL NULL
  renders as an empty string, byte slices as strings, and time values as
  RFC3339Nano. The SQL LIMIT clause and the result renderer bound the
  context cost; no document window or operation replay is involved.
- Each query uses a dedicated connection with query_only enabled and
  rejects multiple statements, so a query cannot write through a pragma or
  a second statement.
`

// QueryRecordBlockPrompt teaches the query-record block kind: the block
// body is one SQLite SELECT statement; the schema, the JSON shape, and the
// common field values are stated, and the results arrive in the next
// round. See TheoryOfRecordQuery and blocks.TheoryOfSummaryBlocks.
const QueryRecordBlockPrompt = `
Query-Record Block Kind:

Use the "query-record" kind to query the recorded interaction sessions with SQLite. The block body is one SELECT statement, or a WITH clause ending in SELECT. The opening header carries no query parameter. The statement runs read-only on the session database.

**Database schema:**
- sessions(id, command, command_line, start_time, end_time, status, error): one row per recorded session.
- tree_ops(id, session_id, seq, time, kind, parent, name, type, author, content): the ordered operation history.
- record_trees(record_id, op_count, tree_json JSONB): the current session tree. Join record_trees.record_id = sessions.id for session metadata. Order by sessions.id DESC for the newest session first.

**tree_json shape:**
- The root value is {"root": node}.
- Every node is an object with string fields name, type, author, time, content and an array field children. children is always present and may be empty.
- Example node: {"name":"summary-1","type":"block::summary","author":"model","time":"2026-01-01T00:00:00Z","content":"- done","children":[]}.

**Common values:**
- author: user, model, program.
- type: message::user, message::model, message::thoughts, message::system; block::<kind> for one recorded block, such as block::summary, block::change, block::ingest, block::go-test; structure::run, structure::loop, structure::attempt, structure::loop-note; event::<name> for one recorded event, such as event::usage, event::run-error; error::error; decision::task.
- tree_ops.kind: write, modify, delete.

**SQL examples:**
- List the newest sessions:
  SELECT id, command, start_time, status FROM sessions ORDER BY id DESC LIMIT 20;
- Read root names and operation counts:
  SELECT s.id, s.command, t.op_count, json_extract(t.tree_json, '$.root.name') AS root_name
  FROM record_trees t JOIN sessions s ON s.id = t.record_id
  ORDER BY s.id DESC LIMIT 20;
- Walk every descendant node and select summary nodes:
  WITH RECURSIVE walk(record_id, node) AS (
      SELECT record_id, json_extract(tree_json, '$.root') FROM record_trees
      UNION ALL
      SELECT w.record_id, child.value
      FROM walk w, json_each(w.node, '$.children') AS child
  )
  SELECT w.record_id, s.command,
         json_extract(w.node, '$.name') AS name,
         json_extract(w.node, '$.type') AS type,
         json_extract(w.node, '$.content') AS content
  FROM walk w JOIN sessions s ON s.id = w.record_id
  WHERE json_extract(w.node, '$.type') = 'block::summary'
  ORDER BY w.record_id DESC
  LIMIT 50;
- Count records:
  SELECT COUNT(*) FROM record_trees;

**Rules:**
- Use json_extract(node, '$.field') for one field and json_each(node, '$.children') for child nodes. Use LIMIT to bound broad results.
- The body must contain one statement. An optional trailing semicolon is allowed; semicolons inside quoted strings are allowed. Write statements and multiple statements are rejected.
- SQL NULL is rendered as an empty string. Other values are rendered as text.
- Query results are NOT available in the current response: they arrive as user content at the start of the NEXT round.
- Do NOT emit change blocks whose content depends on the query result: the results have not arrived yet.
- After the last query-record block's closing line, emit the summary block IMMEDIATELY, then end the response and wait for the results.
- Never end a response on a query-record block. The query-record block is NOT a completion signal. MUST still emit a summary block in the same round, after the query-record block. Every round must end with a summary block.
`

// QueryRecord answers one SQLite SELECT query over the recorded sessions.
// The recorder is bound from the dscope scope, so callers pass only the
// query. See TheoryOfRecordQuery.
type QueryRecord func(query RecordQuery) (*RecordQueryResult, error)

// RecordQuery selects rows with one SQLite SELECT statement. See
// TheoryOfRecordQuery.
type RecordQuery struct {
	SQL string
}

// RecordQueryResult is one query's outcome: column names and rows of text
// values. See TheoryOfRecordQuery.
type RecordQueryResult struct {
	Query   RecordQuery
	Columns []string
	Rows    [][]string
}

// ParseRecordQuery interprets one query-record block: the block body is
// the SQL statement, and the header carries no query parameter — the
// session-tree parameter parent is ignored because the pipeline owns it.
// An empty body or an unknown parameter is an error that states the
// block's shape, so a model can correct the block in the next round.
// See TheoryOfRecordQuery.
func ParseRecordQuery(attrs map[string]string, body string) (RecordQuery, error) {
	keys := make([]string, 0, len(attrs))
	for key := range attrs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.ToLower(key) == "parent" {
			continue
		}
		return RecordQuery{}, fmt.Errorf(
			"unknown parameter %q; the query-record block takes one SQL statement as its body and no query parameter",
			key,
		)
	}
	sqlText := strings.TrimSpace(body)
	if sqlText == "" {
		return RecordQuery{}, fmt.Errorf("the query-record block body must hold one SQL SELECT statement")
	}
	return RecordQuery{SQL: sqlText}, nil
}

// selectStatement validates the one-statement SELECT/WITH shape before the
// query runs. A trailing semicolon is removed; any other separator outside
// a quoted string is rejected. See TheoryOfRecordQuery.
func selectStatement(text string) (string, error) {
	stmt := strings.TrimSpace(text)
	if stmt == "" {
		return "", fmt.Errorf("empty SQL statement")
	}
	if strings.HasSuffix(stmt, ";") {
		stmt = strings.TrimSpace(strings.TrimSuffix(stmt, ";"))
	}
	fields := strings.Fields(stmt)
	if len(fields) == 0 || (strings.ToUpper(fields[0]) != "SELECT" && strings.ToUpper(fields[0]) != "WITH") {
		return "", fmt.Errorf("the query-record body must be one SELECT or WITH ... SELECT statement")
	}
	if hasStatementSeparator(stmt) {
		return "", fmt.Errorf("the query-record body must contain one SQL statement")
	}
	return stmt, nil
}

// hasStatementSeparator reports whether text contains a semicolon outside
// single-quoted strings, double-quoted identifiers, or backtick-quoted
// identifiers. See selectStatement.
func hasStatementSeparator(text string) bool {
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(text) && text[i+1] == quote {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if c == ';' {
			return true
		}
	}
	return false
}

// sqlValueString converts one SQLite value to the text used in a result
// row. See TheoryOfRecordQuery.
func sqlValueString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case []byte:
		return string(v)
	case time.Time:
		return v.Format(time.RFC3339Nano)
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// queryRecord is the package-level implementation behind the QueryRecord
// dscope function type, so a test calls it directly. See
// TheoryOfRecordQuery.
func queryRecord(recorder *Recorder, query RecordQuery) (*RecordQueryResult, error) {
	if recorder == nil || recorder.db == nil {
		return nil, fmt.Errorf("session database not available")
	}
	stmt, err := selectStatement(query.SQL)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	conn, err := recorder.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		return nil, err
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `PRAGMA query_only = OFF`)
	}()
	rows, err := conn.QueryContext(ctx, stmt)
	if err != nil {
		return nil, fmt.Errorf("SQL query failed: %w", err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := &RecordQueryResult{Query: query, Columns: columns}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		row := make([]string, len(columns))
		for i, value := range values {
			row[i] = sqlValueString(value)
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// QueryRecord provider: the query answers from the recorder's SQLite
// database. See TheoryOfRecordQuery.
func (Module) QueryRecord(recorder *Recorder) QueryRecord {
	return func(query RecordQuery) (*RecordQueryResult, error) {
		return queryRecord(recorder, query)
	}
}
