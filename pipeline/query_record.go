package pipeline

import (
	"context"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/nets"
	"github.com/reusee/tai/records"
)

const (
	// maxRecordQueryRenderedRows bounds the rows one query result prints,
	// so a broad query cannot flood the context; a leading note names the
	// cut. See records.TheoryOfRecordQuery.
	maxRecordQueryRenderedRows = 200
	// maxRecordQueryCellBytes bounds one printed SQL value: a recorded node
	// can hold a whole file, and a trailing note names the bytes left out.
	// See records.TheoryOfRecordQuery.
	maxRecordQueryCellBytes = 4000
)

// NewQueryRecordComponent returns the query-record block component: the
// model queries the recorded interaction sessions with one read-only SQLite
// SELECT statement in the block body, the scope's records.QueryRecord
// answers it, and the result is fed back as user content for the next
// generation. The component is read-only context fetching, so it declares
// a per-block Compute and the generation loop prefetches the query at parse
// time; its Process consumes the prefetched outcomes in block order. A
// malformed block or a query fault is fed back as a text part, so the model
// can correct the block in the next round. See
// records.TheoryOfRecordQuery and components.TheoryOfReadOnlyPrefetch.
func NewQueryRecordComponent(queryRecord records.QueryRecord) components.Component {
	computeOne := func(
		ctx context.Context,
		block blocks.Block,
		root *os.Root,
		httpClient nets.HTTPClient,
	) ([]generators.Part, error) {
		return computeRecordQueryBlock(ctx, block, queryRecord)
	}
	return components.Component{
		Kind:          "query-record",
		PromptSection: records.QueryRecordBlockPrompt,
		Compute:       computeOne,
		Process: func(ctx context.Context, pctx *components.ProcessContext) components.ProcessResult {
			parts, err := components.ConsumePrefetchedBlockParts(ctx, pctx,
				func(ctx context.Context, block blocks.Block) ([]generators.Part, error) {
					return computeRecordQueryBlock(ctx, block, queryRecord)
				})
			return components.ProcessResult{Parts: parts, Err: err}
		},
	}
}

// computeRecordQueryBlock computes the user-content parts of one
// query-record block without side effects: the block body becomes a
// records.RecordQuery, the scope's query executes it, and the generic result
// is rendered for the model. A parameter or query fault yields a text part
// rather than an error, so the model corrects the block in the next round.
// The per-block shape is what makes the query prefetchable at parse time.
// See records.TheoryOfRecordQuery and components.TheoryOfReadOnlyPrefetch.
func computeRecordQueryBlock(
	ctx context.Context,
	block blocks.Block,
	queryRecord records.QueryRecord,
) ([]generators.Part, error) {
	query, err := records.ParseRecordQuery(block.Attributes, block.Body)
	if err != nil {
		return []generators.Part{generators.Text(fmt.Sprintf(
			"[query-record: %v]\n\n", err))}, nil
	}
	result, err := queryRecord(query)
	if err != nil {
		return []generators.Part{generators.Text(fmt.Sprintf(
			"[query-record: %v]\n\n", err))}, nil
	}
	return []generators.Part{generators.Text(renderRecordQueryResult(result))}, nil
}

// renderRecordQueryResult renders one generic SQL result: the row count,
// column names, and each row's values. Rendering is bounded in both
// directions, so one broad query cannot flood the context. See
// records.TheoryOfRecordQuery.
func renderRecordQueryResult(result *records.RecordQueryResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[record query result: %d row(s)]\n", len(result.Rows))
	if len(result.Columns) > 0 {
		fmt.Fprintf(&b, "columns: %s\n", strings.Join(result.Columns, ", "))
	}
	rows := result.Rows
	if len(rows) > maxRecordQueryRenderedRows {
		fmt.Fprintf(&b, "rendering the first %d of %d rows; narrow the SELECT or add LIMIT\n",
			maxRecordQueryRenderedRows, len(rows))
		rows = rows[:maxRecordQueryRenderedRows]
	}
	if len(rows) == 0 {
		b.WriteString("no rows returned; check the SELECT and the record_trees join\n\n")
		return b.String()
	}
	for i, row := range rows {
		fmt.Fprintf(&b, "row %d:\n", i+1)
		for j, value := range row {
			label := fmt.Sprintf("column %d", j+1)
			if j < len(result.Columns) {
				label = result.Columns[j]
			}
			fmt.Fprintf(&b, "  %s: %s\n", label, truncateRecordQueryCell(value))
		}
	}
	b.WriteString("\n")
	return b.String()
}

// truncateRecordQueryCell cuts one printed SQL value at
// maxRecordQueryCellBytes on a rune boundary and notes the bytes left out.
// See records.TheoryOfRecordQuery.
func truncateRecordQueryCell(content string) string {
	if len(content) <= maxRecordQueryCellBytes {
		return content
	}
	cut := maxRecordQueryCellBytes
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	return content[:cut] + fmt.Sprintf("\n[... %d more bytes]", len(content)-cut)
}
