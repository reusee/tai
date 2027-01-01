package records

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reusee/tai/tree"
)

// TheoryOfRecordQuery documents the xpath query model over the recorded
// sessions. See TheoryOfRecordDocuments for the document and
// TheoryOfRecordXPath for the evaluator.
const TheoryOfRecordQuery = `
Record query theory:
- A query is one XPath expression over the recorded sessions: the
  conceptual XML document whose <records> root holds one <record> element
  per recorded session and whose <node> elements nest each session's tree
  (see TheoryOfRecordDocuments). XPath replaces the structured filters:
  session selection, keyword matching, and type, author, and name
  selection are predicates of the expression.
- The query is answered from the record_documents store alone; it never
  replays an operation stream. Records converted from the operation stream
  when the database opened and records materialized when a session closed
  share one document, so the query cannot tell the two apart.
- The query sees the window the load budget allows: the stored records
  most recent first while the budget holds, where a record that does not
  fit is left out without ending the load, so the memory bound holds and
  the sessions older than an oversized one stay reachable. A result
  carries the count of the sessions the budget left out, so the model
  knows the limit of what it has read. Queries run one at a time: several
  query blocks in one response cost the memory of one document, not one
  per block. A query that names a session by its id reaches it: the load
  takes that session regardless of the budget, so a specific session
  stays reachable however deep the store grows.
- A node-set result carries one match per selected node in document order —
  most recent session first — with the session metadata of the record that
  holds it; a scalar result (string, number, boolean) carries its value
  instead.
- The query-record block delivers the same query inside a generation: the
  block body is the expression, the header carries no query parameter.
  QueryRecordBlockPrompt lists the document shape and the XPath subset the
  parser accepts; the prompt and the parser are maintained together.
`

// QueryRecordBlockPrompt teaches the query-record block kind: the block
// body is one xpath expression over the records document, the results
// arrive in the next round, and the summary-first stop discipline every
// stop-and-wait kind follows. See TheoryOfRecordQuery and
// blocks.TheoryOfSummaryBlocks.
const QueryRecordBlockPrompt = `
Query-Record Block Kind:

Use the "query-record" kind to query the recorded interaction sessions. The block body is one XPath expression; the opening header carries no query parameter. The expression is evaluated over the records document: the root element <records> holds one <record> element per recorded session, most recent first, and every node of a session is a nested <node> element.

**The records document:**
- <records> is the root. Its children are the <record> elements, most recent session first.
- A <record> carries the session's metadata as attributes: id, command, command_line, start, end, status, error; an empty attribute is omitted. Its children are the session tree's top-level nodes.
- A <node> is one session-tree node, nested under its parent node. It carries name, type, author, and time attributes; its text is the node's content, and its child nodes are nested inside it.
- A session the expression names by its id joins the document even when the load budget window leaves it out, so a specific session stays reachable however deep the store grows.

**XPath subset:**
- Location paths: step/step, /records/record, //node (descendant-or-self), ., .., @attr, @*.
- Axes: child:: (default), attribute:: (@), descendant::, descendant-or-self:: (//), self::, parent:: (..), ancestor::, ancestor-or-self::, following-sibling::, preceding-sibling::.
- Node tests: a name, *, text(), node().
- Predicates: [expr], several per step.
- Operators: = != < <= > >=, and, or, | (union; both operands must be node-sets).
- Functions: last(), position(), count(nodes), contains(s, sub), starts-with(s, prefix), ends-with(s, suffix), string-length(s?), normalize-space(s?), string(x?), number(x?), boolean(x), not(x), true(), false(), name(nodes?), local-name(nodes?), concat(a, b, ...), lower-case(s), upper-case(s).
- A predicate keeps a node when its value is true, or when its value is a number equal to the node's position: [1] keeps the first node of the axis result.

**Examples:**
- //record[@status='error'] - the sessions that failed.
- //record[1]//node[@type='block::summary'] - the summary nodes of the most recent session.
- //record[@id='12']//node[@type='message::user'] - the user input nodes of one session by id.
- //node[contains(lower-case(.), 'widget')] - every node whose text mentions widget.
- //node[@author='user' and @type='message::user']/text() - the text of the user input nodes.
- count(//record) - the number of recorded sessions in the document.

**Rules:**
- The query reads the records document. Use it to learn what earlier sessions did — the errors they hit, the summaries they wrote, the changes they applied — and to read one session's details by its record id.
- The document holds the most recent sessions that fit the query load budget; a session whose record alone exceeds the budget stays out, and the load goes on to older sessions that fit. Naming a session by its id overrides the window: that session joins the document even when the budget would leave it out. When sessions were left out, the result header names the count, and the query matches only what the document holds.
- The block body is the xpath expression. An empty body or an invalid expression is fed back as an error in the next round.
- Query results are NOT available in the current response: they arrive as user content at the start of the NEXT round.
- Do NOT emit change blocks whose content depends on the query result: the results have not arrived yet.
- After the last query-record block's closing line, emit the summary block IMMEDIATELY, then end the response and wait for the results.
- Never end a response on a query-record block, and never stop at its closing line: stopping there omits the mandatory summary block, the response is treated as incomplete, and it is discarded and retried — its blocks are discarded, so the query never runs unless it is re-emitted with the summary.
- The query-record block is NOT a completion signal. MUST still emit a summary block in the same round, after the query-record block. Every round must end with a summary block.
`

// QueryRecord answers one xpath query over the recorded sessions, most
// recent session first. The recorder is bound from the dscope scope, so
// callers pass only the query. See TheoryOfRecordQuery.
type QueryRecord func(query RecordQuery) (*RecordQueryResult, error)

// RecordQuery selects nodes of the records document with one XPath
// expression. See TheoryOfRecordQuery.
type RecordQuery struct {
	// XPath is the expression evaluated over the records document.
	XPath string
}

// RecordQueryMatch is one document node the query selected: the record
// that holds it, the node's document role, and the values the role
// carries. See TheoryOfRecordQuery.
type RecordQueryMatch struct {
	SessionID int64
	Command   string
	StartTime string
	Status    string
	// Kind is the match's document role: "document" for the document node,
	// "record" for a record element, "node" for a session-tree node
	// element, "text" for a text node, "attribute" for an attribute node,
	// and "element" for any other element.
	Kind    string
	Name    string
	Type    tree.Type
	Author  tree.Author
	Time    time.Time
	Content string
}

// RecordQueryResult is one query's outcome: the matched nodes in document
// order, or the value of a scalar expression. See TheoryOfRecordQuery.
type RecordQueryResult struct {
	Query   RecordQuery
	Matches []RecordQueryMatch
	// IsValue reports that the expression yielded a string, number, or
	// boolean rather than a node-set; Value carries it.
	IsValue bool
	Value   string
	// OmittedSessions counts the recorded sessions the query load budget
	// kept out of the document, so the result states the limit of what the
	// query read. See TheoryOfRecordDocuments.
	OmittedSessions int
}

// ParseRecordQuery interprets one query-record block: the block body is
// the xpath expression, and the header carries no query parameter — the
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
			"unknown parameter %q; the query-record block takes one xpath expression as its body and no query parameter",
			key,
		)
	}
	xpath := strings.TrimSpace(body)
	if xpath == "" {
		return RecordQuery{}, fmt.Errorf("the query-record block body must hold one xpath expression")
	}
	return RecordQuery{XPath: xpath}, nil
}

// queryRecord is the package-level implementation behind the QueryRecord
// dscope function type, so a test calls it directly. See
// TheoryOfRecordQuery.
func queryRecord(recorder *Recorder, query RecordQuery) (*RecordQueryResult, error) {
	if recorder == nil || recorder.db == nil {
		return nil, fmt.Errorf("session database not available")
	}
	expr, err := parseXPath(query.XPath)
	if err != nil {
		return nil, fmt.Errorf("invalid xpath: %v", err)
	}
	// One document at a time: a response that emits several query-record
	// blocks prefetches them all, and without the lock every block would
	// materialize its own records document at the same moment. The lock
	// covers the evaluation too: the document stays live while its query
	// evaluates, so a load that starts beside a running evaluation costs
	// the memory of two documents. See TheoryOfRecordQuery.
	recorder.queryMu.Lock()
	defer recorder.queryMu.Unlock()
	doc, omitted, err := loadRecordsDocument(recorder, xpNamedRecordIDs(expr))
	if err != nil {
		return nil, err
	}
	// The string-building budget is shared by every node of the document
	// this query evaluates: a predicate that materializes the subtree text
	// of every candidate node would otherwise build one copy per node and
	// exhaust the process's memory. See TheoryOfRecordXPath.
	budget := &stringBudget{limit: xpathStringBudget}
	doc.setBudget(budget)
	value, err := evalXPath(expr, &xpEvalContext{node: doc, position: 1, size: 1, doc: doc, budget: budget})
	if err != nil {
		if errors.Is(err, errXPathBudgetExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("invalid xpath: %v", err)
	}
	result := &RecordQueryResult{Query: query, OmittedSessions: omitted}
	if value.kind != xpKindNodeSet {
		result.IsValue = true
		result.Value = value.toString()
		return result, nil
	}
	for _, n := range value.nodes {
		result.Matches = append(result.Matches, recordQueryMatchOf(n))
	}
	return result, nil
}

// recordQueryMatchOf maps one selected document node to the query's match
// view of it: the record metadata of the record that holds it and the
// values its document role carries. A node element's content is its own
// text, not the text of the nodes nested inside it, so a match reads like
// the node the session wrote. See TheoryOfRecordQuery.
func recordQueryMatchOf(n *xmlNode) RecordQueryMatch {
	var match RecordQueryMatch
	for p := n; p != nil; p = p.parent {
		if p.kind != xmlElement || p.name != "record" {
			continue
		}
		match.SessionID, _ = strconv.ParseInt(p.attr("id"), 10, 64)
		match.Command = p.attr("command")
		match.StartTime = p.attr("start")
		match.Status = p.attr("status")
		break
	}
	switch n.kind {
	case xmlDocument:
		match.Kind = "document"
	case xmlText:
		match.Kind = "text"
		match.Content = n.text
	case xmlAttribute:
		match.Kind = "attribute"
		match.Name = n.name
		match.Content = n.text
	case xmlElement:
		match.Name = n.name
		switch n.name {
		case "record":
			match.Kind = "record"
		case "node":
			match.Kind = "node"
			match.Name = n.attr("name")
			match.Type = tree.Type(n.attr("type"))
			match.Author = tree.Author(n.attr("author"))
			if t := n.attr("time"); t != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
					match.Time = parsed
				}
			}
			var b strings.Builder
			for _, c := range n.children {
				if c.kind == xmlText {
					b.WriteString(c.text)
				}
			}
			match.Content = b.String()
		default:
			match.Kind = "element"
		}
	}
	return match
}

// QueryRecord provider: the query answers from the record documents the
// recorder's database holds. See TheoryOfRecordQuery.
func (Module) QueryRecord(recorder *Recorder) QueryRecord {
	return func(query RecordQuery) (*RecordQueryResult, error) {
		return queryRecord(recorder, query)
	}
}
