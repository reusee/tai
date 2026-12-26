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
  document matches its stream is never read from the stream again.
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
}

func newXMLElement(name string) *xmlNode {
	return &xmlNode{kind: xmlElement, name: name}
}

func (n *xmlNode) addAttr(name, value string) {
	n.attrs = append(n.attrs, &xmlNode{
		kind:   xmlAttribute,
		name:   name,
		text:   value,
		parent: n,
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
		kind:   xmlText,
		text:   text,
		parent: n,
	})
}

func (n *xmlNode) appendChild(child *xmlNode) {
	child.parent = n
	n.children = append(n.children, child)
}

// stringValue returns the XPath string value of the node: the text of a
// text or attribute node, and the concatenation of all descendant text for
// an element or the document node. See TheoryOfRecordXPath.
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
	return b.String()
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
// missing or older than its operation stream, so records written before the
// document store existed join the document the query reads, and a document
// another process materialized while its session still recorded is rebuilt
// once the stream grew past it. The conversion is best effort, like
// recording itself. See TheoryOfRecordDocuments.
func ensureRecordDocuments(recorder *Recorder) {
	if recorder == nil || recorder.db == nil {
		return
	}
	rows, err := recorder.db.Query(`
SELECT s.id FROM sessions s
LEFT JOIN record_documents d ON d.record_id = s.id
WHERE d.record_id IS NULL
   OR d.op_count != (SELECT COUNT(*) FROM tree_ops o WHERE o.session_id = s.id)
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

// loadRecordsDocument assembles the conceptual records document: the
// <records> root element holding every stored <record> child, most recent
// record first, stamped with document order. A stored document the query
// cannot parse is an error naming the record, so a corrupt row never hides
// itself by silently dropping out of the result. See TheoryOfRecordDocuments.
func loadRecordsDocument(recorder *Recorder) (*xmlNode, error) {
	rows, err := recorder.db.Query(
		`SELECT record_id, document FROM record_documents ORDER BY record_id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	doc := &xmlNode{kind: xmlDocument}
	root := newXMLElement("records")
	doc.appendChild(root)
	for rows.Next() {
		var recordID int64
		var text string
		if err := rows.Scan(&recordID, &text); err != nil {
			return nil, err
		}
		parsed, err := parseXMLDocument(text)
		if err != nil {
			return nil, fmt.Errorf("record %d document: %v", recordID, err)
		}
		root.appendChild(parsed.children[0])
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	assignDocumentOrder(doc)
	return doc, nil
}
