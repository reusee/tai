package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/pipeline/codetypes"
	"github.com/reusee/tai/records"
)

// TestQueryRecordComponent verifies the query-record component: the block
// body becomes a SQL query, the scope's query answers it, and the generic
// column and row result reaches the model; an empty body is fed back as
// text without running the query. See records.TheoryOfRecordQuery.
func TestQueryRecordComponent(t *testing.T) {
	var got records.RecordQuery
	comps := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
		func() records.QueryRecord {
			return func(query records.RecordQuery) (*records.RecordQueryResult, error) {
				got = query
				return &records.RecordQueryResult{
					Query:   query,
					Columns: []string{"record_id", "name", "content"},
					Rows:    [][]string{{"3", "run-error-1", "the build failed"}},
				}, nil
			}
		},
	).Get[CodesComponents]()

	comp := queryRecordComponent(t, comps)
	result := comp.Process(context.Background(), &components.ProcessContext{
		Blocks: []blocks.Block{{
			Kind: "query-record",
			Body: `SELECT record_id, name, content FROM record_trees WHERE record_id = 3`,
		}},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if got.SQL != `SELECT record_id, name, content FROM record_trees WHERE record_id = 3` {
		t.Fatalf("the block body did not reach the query: %+v", got)
	}
	if len(result.Parts) != 1 {
		t.Fatalf("expected one rendered part, got %d", len(result.Parts))
	}
	text := string(result.Parts[0].(generators.Text))
	for _, want := range []string{
		"[record query result: 1 row(s)]", "record_id", "run-error-1", "the build failed",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("rendered result missing %q:\n%s", want, text)
		}
	}

	got = records.RecordQuery{}
	result = comp.Process(context.Background(), &components.ProcessContext{
		Blocks: []blocks.Block{{Kind: "query-record"}},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	text = string(result.Parts[0].(generators.Text))
	if !strings.Contains(text, "one SQL SELECT") {
		t.Fatalf("expected the empty-body fault, got %q", text)
	}
	if got.SQL != "" {
		t.Fatalf("a rejected block must not reach the scope query: %+v", got)
	}
}

// TestRenderRecordQueryResult verifies generic rows, empty results, the row
// bound, and the per-cell byte bound. See records.TheoryOfRecordQuery.
func TestRenderRecordQueryResult(t *testing.T) {
	out := renderRecordQueryResult(&records.RecordQueryResult{
		Columns: []string{"count"},
		Rows:    [][]string{{"10"}},
	})
	for _, want := range []string{"1 row(s)", "columns: count", "row 1:", "10"} {
		if !strings.Contains(out, want) {
			t.Fatalf("generic result missing %q:\n%s", want, out)
		}
	}

	out = renderRecordQueryResult(&records.RecordQueryResult{Columns: []string{"id"}})
	if !strings.Contains(out, "no rows returned") {
		t.Fatalf("an empty result must say so, got %q", out)
	}

	rows := make([][]string, maxRecordQueryRenderedRows+1)
	for i := range rows {
		rows[i] = []string{"x"}
	}
	out = renderRecordQueryResult(&records.RecordQueryResult{Rows: rows})
	if !strings.Contains(out, "rendering the first 200 of 201 rows") {
		t.Fatalf("the row bound must be reported, got %q", out)
	}

	out = renderRecordQueryResult(&records.RecordQueryResult{
		Rows: [][]string{{strings.Repeat("x", maxRecordQueryCellBytes+100)}},
	})
	if !strings.Contains(out, "more bytes") {
		t.Fatalf("the cell bound must be reported, got %q", out)
	}
}

// TestSystemPromptQueryRecordBlock verifies that the system prompt includes
// the SQL-only query-record section. The section itself carries the schema,
// JSON shape, recursive query example, and stop-and-wait rules.
func TestSystemPromptQueryRecordBlock(t *testing.T) {
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	if !strings.Contains(string(prompt), "Query-Record Block Kind") {
		t.Fatal("system prompt must include the query-record block section")
	}

	s := records.QueryRecordBlockPrompt
	for _, want := range []string{
		"SQLite", "record_trees", "json_extract", "json_each",
		"WITH RECURSIVE", "SELECT COUNT(*) FROM record_trees",
		"query-record block is NOT a completion signal",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("query-record prompt missing %q", want)
		}
	}
	for _, unwanted := range []string{"XPath", "xpath", "XML"} {
		if strings.Contains(s, unwanted) {
			t.Fatalf("query-record prompt must not mention %q", unwanted)
		}
	}
}

func queryRecordComponent(t *testing.T, comps CodesComponents) components.Component {
	t.Helper()
	for _, comp := range comps.Processable() {
		if comp.Kind == "query-record" {
			return comp
		}
	}
	t.Fatal("query-record component not found")
	return components.Component{}
}
