package records

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/reusee/tai/tree"
)

// TheoryOfRecordDocuments documents the conceptual XML document the record
// store holds and how stored records fill it. See TheoryOfRecordQuery for
// the query over it.
const TheoryOfRecordDocuments = `
Record document theory:
- All recorded sessions form one conceptual XML document. Its root element
  is <records>; each recorded session is one <record> child, most recent
  first, carrying the session metadata as attributes — id, command,
  command_line, start, end, status, error, an empty attribute omitted.
  Inside a record, every node of the session tree is a <node> element
  nested under its parent, with name, type, author, and time attributes,
  the node content as its text, and the node's children nested inside.
- record_documents stores one record's document as one XML text row keyed
  by the record id, with the operation count it was built from. The
  recorder writes the row when a session closes, and every recorded
  session whose row is missing or older than its operation stream is
  converted from the stream when the database opens — a document another
  process materialized while the session still recorded is rebuilt once
  the stream grew past it — so records written before the document store
  existed join the same document with no second read path. A record whose
  document matches its stream is never read from the stream again. Opening
  the database upgrades a record_documents table an earlier build created,
  adding the operation count column without rewriting stored documents, so
  the upgrade stays cheap however large the store; a row that predates the
  column carries no recorded count and keeps its standing untouched, while
  later sessions write their documents again. A store that refuses the
  upgrade still serves queries and operation recording.
- The document is a bounded recent window: a query materializes record
  documents most recent first while the record document load budget
  allows, and the sessions the budget does not cover stay out of the
  document. No session is exempt, the newest included: a record that does
  not fit the remaining budget stays out without ending the load, so the
  memory bound holds and the records older than an oversized one stay
  reachable. The count of the sessions left out travels back with the
  document so the query result names it. The budget exists because
  recorded sessions accumulate without limit: materializing every
  document of a long-lived store exhausts the process's memory, and the
  process ends with no error to show for it. A session the query names by
  its id is the exception: the load takes that session regardless of the
  budget, because the query stated which session it needs.
- Queries run one at a time: several query-record blocks in one response
  cost the memory of one document, not one per block.
- The document is a materialized view of the operation stream, not its
  replacement: tree_ops keeps the applied history — deletes and rewrites
  included — that the transcript and the analysis pass read. A stream the
  tree cannot fully apply still yields a document built from the operations
  that applied (see tree.TheoryOfReplayTolerance).
`

type xmlKind uint8

const (
	xmlDocument xmlKind = iota
	xmlElement
	xmlText
	xmlAttribute
)

// xmlNode is one node of the records document: an element, a text node, an
// attribute node, or the virtual document node above the <records> root.
// See TheoryOfRecordDocuments.
type xmlNode struct {
	kind     xmlKind
	name     string
	text     string
	attrs    []*xmlNode
	children []*xmlNode
	parent   *xmlNode
	order    int
	// strBudget is the string-building budget shared by every node of the
	// document a query evaluates: a predicate that materializes the
	// subtree text of each candidate node charges it, and an expression
	// that spends the budget fails with a correction message instead of
	// exhausting the process's memory. See TheoryOfRecordXPath.
	strBudget *stringBudget
}

func newXMLElement(name string) *xmlNode {
	return &xmlNode{kind: xmlElement, name: name}
}

func (n *xmlNode) addAttr(name, value string) {
	n.attrs = append(n.attrs, &xmlNode{
		kind:      xmlAttribute,
		name:      name,
		text:      value,
		parent:    n,
		strBudget: n.strBudget,
	})
}

func (n *xmlNode) attr(name string) string {
	for _, a := range n.attrs {
		if a.name == name {
			return a.text
		}
	}
	return ""
}

func (n *xmlNode) addText(text string) {
	n.children = append(n.children, &xmlNode{
		kind:      xmlText,
		text:      text,
		parent:    n,
		strBudget: n.strBudget,
	})
}

func (n *xmlNode) appendChild(child *xmlNode) {
	child.parent = n
	child.setBudget(n.strBudget)
	n.children = append(n.children, child)
}

// setBudget stamps a node and every node beneath it with the shared
// string-building budget of the document they join. A document is
// assembled from parsed records before the budget exists, so the stamp
// walks each record's subtree once. See TheoryOfRecordXPath.
func (n *xmlNode) setBudget(b *stringBudget) {
	n.strBudget = b
	for _, a := range n.attrs {
		a.strBudget = b
	}
	for _, c := range n.children {
		c.setBudget(b)
	}
}

// stringValue returns the XPath string value of the node: the text of a
// text or attribute node, and the concatenation of all descendant text for
// an element or the document node. The concatenation charges the node's
// string budget, because a predicate that reads it once per candidate node
// multiplies the document text. See TheoryOfRecordXPath.
func (n *xmlNode) stringValue() string {
	if n.kind == xmlText || n.kind == xmlAttribute {
		return n.text
	}
	var b strings.Builder
	var walk func(*xmlNode)
	walk = func(x *xmlNode) {
		for _, c := range x.children {
			if c.kind == xmlText {
				b.WriteString(c.text)
				continue
			}
			walk(c)
		}
	}
	walk(n)
	s := b.String()
	if n.strBudget != nil {
		n.strBudget.used += int64(len(s))
	}
	return s
}

// assignDocumentOrder stamps every node with its document order position:
// an element precedes its attributes, and its attributes precede its
// children. See TheoryOfRecordXPath.
func assignDocumentOrder(n *xmlNode) {
	index := 0
	var walk func(*xmlNode)
	walk = func(node *xmlNode) {
		node.order = index
		index++
		for _, a := range node.attrs {
			a.order = index
			index++
		}
		for _, c := range node.children {
			walk(c)
		}
	}
	walk(n)
}

// serializeXMLNode renders one element node as XML text, escaping the
// attribute values and the text content so parseXMLDocument restores the
// node exactly. See TheoryOfRecordDocuments.
func serializeXMLNode(n *xmlNode) string {
	var b strings.Builder
	writeXMLNode(&b, n)
	return b.String()
}

func writeXMLNode(b *strings.Builder, n *xmlNode) {
	switch n.kind {
	case xmlText:
		b.WriteString(escapeXMLText(n.text))
		return
	case xmlAttribute, xmlDocument:
		return
	}
	b.WriteByte('<')
	b.WriteString(n.name)
	for _, a := range n.attrs {
		b.WriteByte(' ')
		b.WriteString(a.name)
		b.WriteString(`="`)
		b.WriteString(escapeXMLAttr(a.text))
		b.WriteByte('"')
	}
	if len(n.children) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	for _, c := range n.children {
		writeXMLNode(b, c)
	}
	b.WriteString("</")
	b.WriteString(n.name)
	b.WriteByte('>')
}

func escapeXMLText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			if c < 0x20 && c != '\n' && c != '\t' && c != '\r' {
				fmt.Fprintf(&b, "&#%d;", c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	return b.String()
}

func escapeXMLAttr(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\n':
			b.WriteString("&#10;")
		case '\t':
			b.WriteString("&#9;")
		case '\r':
			b.WriteString("&#13;")
		default:
			if c < 0x20 {
				fmt.Fprintf(&b, "&#%d;", c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	return b.String()
}

func decodeXMLEntities(s string) (string, error) {
	if !strings.Contains(s, "&") {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '&' {
			b.WriteByte(s[i])
			i++
			continue
		}
		end := strings.IndexByte(s[i:], ';')
		if end < 0 {
			return "", fmt.Errorf("unterminated entity in text %q", s)
		}
		entity := s[i+1 : i+end]
		i += end + 1
		switch entity {
		case "lt":
			b.WriteByte('<')
		case "gt":
			b.WriteByte('>')
		case "amp":
			b.WriteByte('&')
		case "quot":
			b.WriteByte('"')
		case "apos":
			b.WriteByte('\'')
		default:
			if !strings.HasPrefix(entity, "#") {
				return "", fmt.Errorf("unknown entity &%s;", entity)
			}
			digits := entity[1:]
			base := 10
			if strings.HasPrefix(digits, "x") || strings.HasPrefix(digits, "X") {
				base = 16
				digits = digits[1:]
			}
			value, err := strconv.ParseInt(digits, base, 32)
			if err != nil || value < 0 {
				return "", fmt.Errorf("bad character reference &%s;", entity)
			}
			b.WriteRune(rune(value))
		}
	}
	return b.String(), nil
}

type xmlParser struct {
	s   string
	pos int
}

// parseXMLDocument parses one stored record document — the XML text of one
// <record> element — into a document node holding the element as its root.
// See TheoryOfRecordDocuments.
func parseXMLDocument(text string) (*xmlNode, error) {
	p := &xmlParser{s: text}
	doc := &xmlNode{kind: xmlDocument}
	p.skipSpace()
	for p.pos < len(p.s) {
		el, err := p.parseElement()
		if err != nil {
			return nil, err
		}
		doc.appendChild(el)
		p.skipSpace()
	}
	if len(doc.children) != 1 {
		return nil, fmt.Errorf("expected one root element, got %d", len(doc.children))
	}
	return doc, nil
}

func (p *xmlParser) skipSpace() {
	for p.pos < len(p.s) {
		switch p.s[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *xmlParser) readName() string {
	start := p.pos
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '_' || c == '-' || c == '.' || c == ':' {
			p.pos++
			continue
		}
		break
	}
	return p.s[start:p.pos]
}

func (p *xmlParser) parseElement() (*xmlNode, error) {
	if p.pos >= len(p.s) || p.s[p.pos] != '<' {
		return nil, fmt.Errorf("expected '<' at position %d", p.pos)
	}
	p.pos++
	name := p.readName()
	if name == "" {
		return nil, fmt.Errorf("missing element name at position %d", p.pos)
	}
	el := newXMLElement(name)
	selfClosed := false
	for {
		p.skipSpace()
		if p.pos >= len(p.s) {
			return nil, fmt.Errorf("unclosed element <%s>", name)
		}
		c := p.s[p.pos]
		if c == '/' {
			p.pos++
			if p.pos >= len(p.s) || p.s[p.pos] != '>' {
				return nil, fmt.Errorf("malformed empty-element tag <%s>", name)
			}
			p.pos++
			selfClosed = true
			break
		}
		if c == '>' {
			p.pos++
			break
		}
		attrName := p.readName()
		if attrName == "" {
			return nil, fmt.Errorf("malformed attribute in <%s> at position %d", name, p.pos)
		}
		p.skipSpace()
		if p.pos >= len(p.s) || p.s[p.pos] != '=' {
			return nil, fmt.Errorf("attribute %q of <%s> has no '='", attrName, name)
		}
		p.pos++
		p.skipSpace()
		if p.pos >= len(p.s) || p.s[p.pos] != '"' && p.s[p.pos] != '\'' {
			return nil, fmt.Errorf("attribute %q of <%s> value is not quoted", attrName, name)
		}
		quote := p.s[p.pos]
		p.pos++
		start := p.pos
		for p.pos < len(p.s) && p.s[p.pos] != quote {
			p.pos++
		}
		if p.pos >= len(p.s) {
			return nil, fmt.Errorf("unterminated value of attribute %q", attrName)
		}
		value, err := decodeXMLEntities(p.s[start:p.pos])
		if err != nil {
			return nil, err
		}
		p.pos++
		el.addAttr(attrName, value)
	}
	if selfClosed {
		return el, nil
	}
	for {
		if p.pos >= len(p.s) {
			return nil, fmt.Errorf("unclosed element <%s>", name)
		}
		if p.s[p.pos] == '<' {
			if p.pos+1 < len(p.s) && p.s[p.pos+1] == '/' {
				p.pos += 2
				endName := p.readName()
				if endName != name {
					return nil, fmt.Errorf("closing tag </%s> does not match <%s>", endName, name)
				}
				p.skipSpace()
				if p.pos >= len(p.s) || p.s[p.pos] != '>' {
					return nil, fmt.Errorf("malformed closing tag </%s>", endName)
				}
				p.pos++
				return el, nil
			}
			child, err := p.parseElement()
			if err != nil {
				return nil, err
			}
			el.appendChild(child)
			continue
		}
		start := p.pos
		for p.pos < len(p.s) && p.s[p.pos] != '<' {
			p.pos++
		}
		text, err := decodeXMLEntities(p.s[start:p.pos])
		if err != nil {
			return nil, err
		}
		if text != "" {
			el.addText(text)
		}
	}
}

// buildNodeElement renders one session-tree node as a <node> element: the
// node's identity as attributes, its content as text, its child nodes
// nested inside. See TheoryOfRecordDocuments.
func buildNodeElement(n *tree.Node) *xmlNode {
	el := newXMLElement("node")
	el.addAttr("name", n.Name)
	el.addAttr("type", string(n.Type))
	el.addAttr("author", string(n.Author))
	if !n.InsertTime.IsZero() {
		el.addAttr("time", n.InsertTime.Format(time.RFC3339Nano))
	}
	if n.Content != "" {
		el.addText(n.Content)
	}
	for _, child := range n.Children() {
		el.appendChild(buildNodeElement(child))
	}
	return el
}

// buildRecordElement builds one record's <record> element from its stored
// session row and operation stream, and reports the stream's operation
// count so the document row can tell its age. A stream the tree cannot
// fully apply still yields a document of the operations that applied. See
// TheoryOfRecordDocuments and tree.TheoryOfReplayTolerance.
func buildRecordElement(recorder *Recorder, sessionID int64) (*xmlNode, int, error) {
	var command, commandLine, startTime, endTime, status, errMsg string
	err := recorder.db.QueryRow(
		`SELECT command, command_line, start_time, COALESCE(end_time, ''), status, COALESCE(error, '')
		 FROM sessions WHERE id = ?`,
		sessionID,
	).Scan(&command, &commandLine, &startTime, &endTime, &status, &errMsg)
	if err != nil {
		return nil, 0, err
	}
	ops, err := loadOps(recorder, sessionID)
	if err != nil {
		return nil, 0, err
	}
	tr, _ := tree.ReplayTolerant(ops)
	el := newXMLElement("record")
	el.addAttr("id", strconv.FormatInt(sessionID, 10))
	el.addAttr("command", command)
	if commandLine != "" {
		el.addAttr("command_line", commandLine)
	}
	el.addAttr("start", startTime)
	if endTime != "" {
		el.addAttr("end", endTime)
	}
	el.addAttr("status", status)
	if errMsg != "" {
		el.addAttr("error", errMsg)
	}
	for _, child := range tr.Root().Children() {
		el.appendChild(buildNodeElement(child))
	}
	return el, len(ops), nil
}

// writeRecordDocument materializes one record's document into
// record_documents, replacing an earlier row if one exists, and stores the
// operation count it was built from so a later open can tell a stale
// document from a current one. See TheoryOfRecordDocuments.
func writeRecordDocument(recorder *Recorder, sessionID int64) error {
	el, opCount, err := buildRecordElement(recorder, sessionID)
	if err != nil {
		return err
	}
	_, err = recorder.db.Exec(
		`INSERT OR REPLACE INTO record_documents (record_id, op_count, document) VALUES (?, ?, ?)`,
		sessionID, opCount, serializeXMLNode(el),
	)
	return err
}

// ensureRecordDocuments converts every recorded session whose document is
// missing or older than its operation stream, so records written before
// the document store existed join the document the query reads, and a
// document another process materialized while its session still recorded
// is rebuilt once the stream grew past it. A legacy row carries no
// recorded operation count (zero, written before the column existed), so
// it keeps its standing: rebuilding every legacy document would rewrite
// the whole store on open. The conversion is best effort, like recording
// itself. See TheoryOfRecordDocuments.
func ensureRecordDocuments(recorder *Recorder) {
	if recorder == nil || recorder.db == nil {
		return
	}
	rows, err := recorder.db.Query(`
SELECT s.id FROM sessions s
LEFT JOIN record_documents d ON d.record_id = s.id
WHERE d.record_id IS NULL
   OR (d.op_count != 0
       AND d.op_count != (SELECT COUNT(*) FROM tree_ops o WHERE o.session_id = s.id))
ORDER BY s.id`)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return
	}
	rows.Close()
	for _, id := range ids {
		_ = writeRecordDocument(recorder, id)
	}
}

// recordDocumentLoadBudget bounds the record document bytes one query
// materializes, so the records document cannot exhaust the process's
// memory: the document holds the most recent sessions that fit, and the
// query result names the sessions the budget left out. The parsed
// document tree and the strings its evaluation builds cost several times
// the document text, so the bound stays small. See
// TheoryOfRecordDocuments.
var recordDocumentLoadBudget int64 = 16 << 20

// loadRecordsDocument assembles the conceptual records document: the
// <records> root element holding stored <record> children, most recent
// record first, stamped with document order. The load takes the stored
// records most recent first while the record document load budget
// allows; a record the remaining budget does not cover stays out and
// the load goes on to the older ones, so the memory bound holds and the
// records before an oversized one stay reachable. A record the query
// names by its id joins the document regardless of the budget: the
// query stated which session it needs. The count of the sessions left
// out travels back with the document for the query result to name. A
// stored document the query cannot parse is an error naming the record,
// so a corrupt row never hides itself by silently dropping out of the
// result. See TheoryOfRecordDocuments.
func loadRecordsDocument(recorder *Recorder, pinned []int64) (*xmlNode, int, error) {
	var total int
	if err := recorder.db.QueryRow(
		`SELECT COUNT(*) FROM record_documents`).Scan(&total); err != nil {
		return nil, 0, err
	}
	pinnedSet := make(map[int64]bool, len(pinned))
	for _, id := range pinned {
		pinnedSet[id] = true
	}
	// The size read is the stored byte length, so the budget compares
	// against the bytes the document text holds, multi-byte content
	// included; the documents themselves are fetched only for the rows
	// the budget covers, so a store with huge records costs no more
	// reads than the budget allows.
	rows, err := recorder.db.Query(
		`SELECT record_id, LENGTH(CAST(document AS BLOB)) FROM record_documents ORDER BY record_id DESC`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var ids []int64
	var loaded int64
	for rows.Next() {
		var recordID, size int64
		if err := rows.Scan(&recordID, &size); err != nil {
			return nil, 0, err
		}
		// A record the remaining budget does not cover stays out — the
		// newest included — and the scan goes on: one oversized session
		// must not cost the query its memory bound or keep the older
		// records out of the document. The omitted count reports it.
		// A record the query names by its id is the exception: the query
		// asked for that session, so it joins the document even when the
		// budget would leave it out. See TheoryOfRecordDocuments.
		if !pinnedSet[recordID] && loaded+size > recordDocumentLoadBudget {
			continue
		}
		ids = append(ids, recordID)
		loaded += size
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	rows.Close()
	doc := &xmlNode{kind: xmlDocument}
	root := newXMLElement("records")
	doc.appendChild(root)
	for _, recordID := range ids {
		var text string
		if err := recorder.db.QueryRow(
			`SELECT document FROM record_documents WHERE record_id = ?`, recordID,
		).Scan(&text); err != nil {
			return nil, 0, err
		}
		parsed, err := parseXMLDocument(text)
		if err != nil {
			return nil, 0, fmt.Errorf("record %d document: %v", recordID, err)
		}
		root.appendChild(parsed.children[0])
	}
	assignDocumentOrder(doc)
	// The count and the scan are separate statements: a recorder that
	// inserts a record between them makes the loaded count outrun the
	// earlier total, so the omitted count never goes below zero.
	omitted := total - len(ids)
	if omitted < 0 {
		omitted = 0
	}
	return doc, omitted, nil
}
