package pipeline

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/nets"
	"github.com/reusee/tai/records"
)

const (
	// maxRecordQueryRenderedNodes bounds the nodes one query result
	// prints, so a broad query cannot flood the context; a leading note
	// names the cut. See records.TheoryOfRecordQuery.
	maxRecordQueryRenderedNodes = 200
	// maxRecordQueryContentBytes bounds one node's printed content: a
	// recorded node can hold a whole file, and a trailing note names the
	// bytes left out. See records.TheoryOfRecordQuery.
	maxRecordQueryContentBytes = 4000
)

// NewQueryRecordComponent returns the query-record block component: the model
// queries the recorded interaction sessions with one xpath expression in the
// block body, the scope's records.QueryRecord answers it, and the result is
// fed back as user content for the next generation. The component is
// read-only context fetching, so it declares a per-block Compute and the
// generation loop prefetches the query at parse time; its Process consumes
// the prefetched outcomes in block order. A malformed block or a query fault
// is fed back as a text part, so the model can correct the block in the next
// round. See records.TheoryOfRecordQuery and
// components.TheoryOfReadOnlyPrefetch.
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

// computeRecordQueryBlock computes the user-content parts of one query-record
// block without side effects: the block body becomes a records.RecordQuery,
// the scope's query evaluates it over the records document, and the result is
// rendered for the model. A parameter or query fault yields a text part rather
// than an error, so the model corrects the block in the next round. The
// per-block shape is what makes the query prefetchable at parse time. See
// records.TheoryOfRecordQuery and components.TheoryOfReadOnlyPrefetch.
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

// renderRecordQueryResult renders one query result for the model: a header
// with the match count, or the value label for a scalar expression, one
// session header per session the matches belong to, and one line per match
// — the document line for the document node, the matched node's identity
// for a node element, the record line for a record element, the text or
// attribute value otherwise — with the node content indented below.
// Rendering is bounded in both directions, so one broad query cannot flood
// the context. See records.TheoryOfRecordQuery.
func renderRecordQueryResult(result *records.RecordQueryResult) string {
	var b strings.Builder
	if result.IsValue {
		b.WriteString("[record query result: value]\n")
	} else {
		fmt.Fprintf(&b, "[record query result: %d match(es)]\n", len(result.Matches))
	}
	if result.OmittedSessions > 0 {
		fmt.Fprintf(&b, "the records document holds the most recent sessions that fit the query load budget; %d session(s) were left out\n",
			result.OmittedSessions)
	}
	if result.IsValue {
		fmt.Fprintf(&b, "%s\n\n", result.Value)
		return b.String()
	}
	matches := result.Matches
	if len(matches) > maxRecordQueryRenderedNodes {
		fmt.Fprintf(&b, "rendering the first %d matches of %d; narrow the xpath\n",
			maxRecordQueryRenderedNodes, len(matches))
		matches = matches[:maxRecordQueryRenderedNodes]
	}
	if len(matches) == 0 {
		b.WriteString("no recorded node matched the xpath; check the expression against the document shape\n")
		if result.OmittedSessions > 0 {
			b.WriteString("a session the load budget left out is reachable one at a time: add a predicate on the record id, for example //record[@id='12']//node, and the load takes that session\n")
		}
		b.WriteString("\n")
		return b.String()
	}
	header := make(map[int64]bool, len(matches))
	for _, m := range matches {
		if m.SessionID != 0 && !header[m.SessionID] {
			header[m.SessionID] = true
			fmt.Fprintf(&b, "session %d: command=%s start=%s status=%s\n",
				m.SessionID, m.Command, m.StartTime, m.Status)
		}
		switch m.Kind {
		case "document":
			b.WriteString("- document node\n")
		case "record":
			fmt.Fprintf(&b, "- record %d command=%s start=%s status=%s\n",
				m.SessionID, m.Command, m.StartTime, m.Status)
		case "node":
			fmt.Fprintf(&b, "- %s %s %s %s\n", m.Name, m.Type, m.Author, m.Time.Format(time.RFC3339))
			writeRecordQueryContent(&b, m.Content)
		case "text", "attribute":
			label := "text"
			if m.Kind == "attribute" {
				label = "@" + m.Name
			}
			fmt.Fprintf(&b, "- %s\n", label)
			writeRecordQueryContent(&b, m.Content)
		default:
			fmt.Fprintf(&b, "- <%s>\n", m.Name)
		}
	}
	b.WriteString("\n")
	return b.String()
}

// writeRecordQueryContent writes one match's content indented below its
// line, cut at the print bound. See records.TheoryOfRecordQuery.
func writeRecordQueryContent(b *strings.Builder, content string) {
	if content == "" {
		return
	}
	for _, line := range recordQueryContentLines(content) {
		fmt.Fprintf(b, "    %s\n", line)
	}
}

// truncateRecordQueryContent cuts one node's printed content at
// maxRecordQueryContentBytes on a rune boundary and notes the bytes left out.
// See records.TheoryOfRecordQuery.
func truncateRecordQueryContent(content string) string {
	if len(content) <= maxRecordQueryContentBytes {
		return content
	}
	cut := maxRecordQueryContentBytes
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	return content[:cut] + fmt.Sprintf("\n[... %d more bytes]", len(content)-cut)
}

// recordQueryContentLines returns one printed node's content lines: the
// content cut at the print bound, with leading blank lines dropped so a prompt
// constant's opening newline does not hide the text.
// See records.TheoryOfRecordQuery.
func recordQueryContentLines(content string) []string {
	lines := strings.Split(strings.TrimRight(truncateRecordQueryContent(content), "\n"), "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	return lines[i:]
}
