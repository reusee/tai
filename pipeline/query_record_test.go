package pipeline

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/pipeline/codetypes"
	"github.com/reusee/tai/records"
	"github.com/reusee/tai/tree"
)

// TestQueryRecordComponent verifies the query-record component: the block
// body becomes the records.RecordQuery xpath expression, the scope's query
// answers it, and the rendered result names the matched session and node; a
// malformed block is fed back as text, so the model can correct the block
// without a failed round. See records.TheoryOfRecordQuery.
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
					Query: query,
					Matches: []records.RecordQueryMatch{{
						SessionID: 3,
						Command:   "go_module",
						StartTime: "2026-01-01T00:00:00Z",
						Status:    "success",
						Kind:      "node",
						Name:      "run-error-1",
						Type:      tree.TypeRunError,
						Author:    tree.AuthorProgram,
						Time:      mustParseRecordTime(t, "2026-01-01T00:00:00Z"),
						Content:   "the build failed",
					}},
				}, nil
			}
		},
	).Get[CodesComponents]()

	comp := queryRecordComponent(t, comps)
	result := comp.Process(context.Background(), &components.ProcessContext{
		Blocks: []blocks.Block{{
			Kind: "query-record",
			Body: `//node[@type='event::run-error']`,
		}},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if got.XPath != `//node[@type='event::run-error']` {
		t.Fatalf("the block body did not reach the query: %+v", got)
	}
	if len(result.Parts) != 1 {
		t.Fatalf("expected one rendered part, got %d", len(result.Parts))
	}
	text := string(result.Parts[0].(generators.Text))
	for _, want := range []string{"session 3", "run-error-1", string(tree.TypeRunError), "the build failed"} {
		if !strings.Contains(text, want) {
			t.Fatalf("rendered result missing %q:\n%s", want, text)
		}
	}

	// An empty body is fed back, and the scope query never runs.
	got = records.RecordQuery{}
	result = comp.Process(context.Background(), &components.ProcessContext{
		Blocks: []blocks.Block{{
			Kind: "query-record",
		}},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	text = string(result.Parts[0].(generators.Text))
	if !strings.Contains(text, "xpath expression") {
		t.Fatalf("expected the empty-body fault, got %q", text)
	}
	if got.XPath != "" {
		t.Fatalf("a rejected block must not reach the scope query: %+v", got)
	}
}

// TestRenderRecordQueryResultOmittedSessions verifies that a query result
// whose load budget left sessions out names the count in the rendered
// header, and a complete document renders no such notice. See
// records.TheoryOfRecordDocuments.
func TestRenderRecordQueryResultOmittedSessions(t *testing.T) {
	omitted := renderRecordQueryResult(&records.RecordQueryResult{OmittedSessions: 2})
	if !strings.Contains(omitted, "most recent sessions that fit") ||
		!strings.Contains(omitted, "2 session(s) were left out") {
		t.Fatalf("expected the omitted-session notice, got %q", omitted)
	}
	if !strings.Contains(omitted, "record id") {
		t.Fatalf("an empty match with omitted sessions must point at the record id predicate, got %q", omitted)
	}
	complete := renderRecordQueryResult(&records.RecordQueryResult{})
	if strings.Contains(complete, "session(s) were left out") {
		t.Fatalf("a complete document must render no omitted-session notice, got %q", complete)
	}
}

// TestRenderRecordQueryResultScalarValue verifies that a scalar result
// carries its value without a misleading match count, and that the
// omitted-session notice still reaches the reader. See
// records.TheoryOfRecordQuery.
func TestRenderRecordQueryResultScalarValue(t *testing.T) {
	out := renderRecordQueryResult(&records.RecordQueryResult{
		IsValue:         true,
		Value:           "10",
		OmittedSessions: 2764,
	})
	if strings.Contains(out, "match(es)") {
		t.Fatalf("a scalar result must print no match count, got %q", out)
	}
	if !strings.Contains(out, "10") {
		t.Fatalf("expected the scalar value, got %q", out)
	}
	if !strings.Contains(out, "2764 session(s) were left out") {
		t.Fatalf("expected the omitted-session notice, got %q", out)
	}
}

// TestSystemPromptQueryRecordBlock verifies that the query-record kind is
// taught in the codes session and follows the stop-and-wait discipline.
// See records.TheoryOfRecordQuery and blocks.TheoryOfSummaryBlocks.
func TestSystemPromptQueryRecordBlock(t *testing.T) {
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	s := string(prompt)
	if !strings.Contains(s, "Query-Record Block Kind") {
		t.Fatal("system prompt must include the query-record block section")
	}
	if !strings.Contains(s, "query-record block is NOT a completion signal") {
		t.Fatal("system prompt must state that a query-record block is not a completion signal")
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

func mustParseRecordTime(t *testing.T, text string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
