package records

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// TheoryOfRecordXPath documents the self-contained XPath evaluator behind
// the query-record block. See TheoryOfRecordQuery.
const TheoryOfRecordXPath = `
XPath theory:
- The evaluator implements the XPath 1.0 data model over the records
  document: a virtual document node above the <records> root, element,
  text, and attribute nodes, document order, and node-sets. No third-party
  XPath library is involved; the parser and the evaluator are this file.
- A location path walks one axis at a time; a predicate filters the axis
  result of ONE context node and sees that result's position and size,
  which makes [n], position(), and last() positional. A predicate value
  that is a number keeps the node whose position equals it; any other
  value keeps the node when its boolean is true.
- Expressions follow XPath 1.0 value semantics: a comparison with a
  node-set holds when any node of the set satisfies it, comparing by the
  node string value; a boolean operand converts a node-set as a whole to
  true or false by emptiness; an equality with a boolean operand compares
  booleans first; relational comparisons compare numbers.
- An evaluation builds subtree strings: a predicate that reads the string
  value of a candidate node materializes that node's whole subtree text,
  so a predicate evaluated once per node copies the document's text once
  per node and grows quadratically on a deep tree. Every evaluation
  charges one shared string budget — xpathStringBudget — and fails with a
  budget error once the budget is spent, so the query yields a correction
  message instead of exhausting the process's memory.
- The subset is deliberate: the query-record block prompt lists exactly
  the constructs the parser accepts, and any other construct is a parse
  error that names the fault, so a model can correct the expression in the
  next round.
`

type xpTokenKind uint8

const (
	xpTokEOF xpTokenKind = iota
	xpTokName
	xpTokString
	xpTokNumber
	xpTokSlash
	xpTokDoubleSlash
	xpTokDot
	xpTokDotDot
	xpTokAt
	xpTokStar
	xpTokLParen
	xpTokRParen
	xpTokLBracket
	xpTokRBracket
	xpTokComma
	xpTokPipe
	xpTokAxisSep
	xpTokEq
	xpTokNeq
	xpTokLt
	xpTokLe
	xpTokGt
	xpTokGe
)

type xpToken struct {
	kind xpTokenKind
	text string
	pos  int
}

func isXPNameStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

func isXPNameChar(c byte) bool {
	return isXPNameStart(c) || c >= '0' && c <= '9' || c == '-' || c == '.'
}

func lexXPath(source string) ([]xpToken, error) {
	var tokens []xpToken
	emit := func(kind xpTokenKind, text string, pos int) {
		tokens = append(tokens, xpToken{kind: kind, text: text, pos: pos})
	}
	i := 0
	for i < len(source) {
		c := source[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(':
			emit(xpTokLParen, "(", i)
			i++
		case c == ')':
			emit(xpTokRParen, ")", i)
			i++
		case c == '[':
			emit(xpTokLBracket, "[", i)
			i++
		case c == ']':
			emit(xpTokRBracket, "]", i)
			i++
		case c == ',':
			emit(xpTokComma, ",", i)
			i++
		case c == '|':
			emit(xpTokPipe, "|", i)
			i++
		case c == '@':
			emit(xpTokAt, "@", i)
			i++
		case c == '*':
			emit(xpTokStar, "*", i)
			i++
		case c == '/':
			if i+1 < len(source) && source[i+1] == '/' {
				emit(xpTokDoubleSlash, "//", i)
				i += 2
			} else {
				emit(xpTokSlash, "/", i)
				i++
			}
		case c == '.':
			if i+1 < len(source) && source[i+1] == '.' {
				emit(xpTokDotDot, "..", i)
				i += 2
			} else {
				emit(xpTokDot, ".", i)
				i++
			}
		case c == '=':
			emit(xpTokEq, "=", i)
			i++
		case c == '!':
			if i+1 < len(source) && source[i+1] == '=' {
				emit(xpTokNeq, "!=", i)
				i += 2
			} else {
				return nil, fmt.Errorf("unexpected '!' at position %d; '!=' is its only use", i)
			}
		case c == '<':
			if i+1 < len(source) && source[i+1] == '=' {
				emit(xpTokLe, "<=", i)
				i += 2
			} else {
				emit(xpTokLt, "<", i)
				i++
			}
		case c == '>':
			if i+1 < len(source) && source[i+1] == '=' {
				emit(xpTokGe, ">=", i)
				i += 2
			} else {
				emit(xpTokGt, ">", i)
				i++
			}
		case c == ':' && i+1 < len(source) && source[i+1] == ':':
			emit(xpTokAxisSep, "::", i)
			i += 2
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(source) && source[j] != c {
				j++
			}
			if j >= len(source) {
				return nil, fmt.Errorf("unterminated string literal at position %d", i)
			}
			emit(xpTokString, source[i+1:j], i)
			i = j + 1
		case isXPNameStart(c):
			j := i + 1
			for j < len(source) && isXPNameChar(source[j]) {
				j++
			}
			emit(xpTokName, source[i:j], i)
			i = j
		case c >= '0' && c <= '9':
			j := i + 1
			for j < len(source) && (source[j] >= '0' && source[j] <= '9' || source[j] == '.') {
				j++
			}
			emit(xpTokNumber, source[i:j], i)
			i = j
		default:
			return nil, fmt.Errorf("unexpected character %q at position %d", string(c), i)
		}
	}
	emit(xpTokEOF, "", len(source))
	return tokens, nil
}

type xpathExpr interface {
	xpathExprNode()
}

type xpLiteral struct{ value string }

func (*xpLiteral) xpathExprNode() {}

type xpNumberLiteral struct{ value float64 }

func (*xpNumberLiteral) xpathExprNode() {}

type xpFunctionCall struct {
	name string
	args []xpathExpr
}

func (*xpFunctionCall) xpathExprNode() {}

type xpUnion struct{ parts []xpathExpr }

func (*xpUnion) xpathExprNode() {}

type xpBinary struct {
	op          string
	left, right xpathExpr
}

func (*xpBinary) xpathExprNode() {}

type xpLocationPath struct {
	absolute bool
	steps    []xpStep
}

func (*xpLocationPath) xpathExprNode() {}

type xpAxis uint8

const (
	xpAxisChild xpAxis = iota
	xpAxisAttribute
	xpAxisDescendant
	xpAxisDescendantOrSelf
	xpAxisSelf
	xpAxisParent
	xpAxisAncestor
	xpAxisAncestorOrSelf
	xpAxisFollowingSibling
	xpAxisPrecedingSibling
)

func xpAxisByName(name string) (xpAxis, bool) {
	switch name {
	case "child":
		return xpAxisChild, true
	case "attribute":
		return xpAxisAttribute, true
	case "descendant":
		return xpAxisDescendant, true
	case "descendant-or-self":
		return xpAxisDescendantOrSelf, true
	case "self":
		return xpAxisSelf, true
	case "parent":
		return xpAxisParent, true
	case "ancestor":
		return xpAxisAncestor, true
	case "ancestor-or-self":
		return xpAxisAncestorOrSelf, true
	case "following-sibling":
		return xpAxisFollowingSibling, true
	case "preceding-sibling":
		return xpAxisPrecedingSibling, true
	}
	return 0, false
}

type xpNodeTestKind uint8

const (
	xpTestName xpNodeTestKind = iota
	xpTestStar
	xpTestText
	xpTestNode
)

type xpNodeTest struct {
	kind xpNodeTestKind
	name string
}

type xpStep struct {
	axis       xpAxis
	test       xpNodeTest
	predicates []xpathExpr
}

type xpArity struct {
	min int
	max int // -1: variadic
}

var xpFunctionArities = map[string]xpArity{
	"last":            {0, 0},
	"position":        {0, 0},
	"count":           {1, 1},
	"contains":        {2, 2},
	"starts-with":     {2, 2},
	"ends-with":       {2, 2},
	"string-length":   {0, 1},
	"normalize-space": {0, 1},
	"string":          {0, 1},
	"number":          {0, 1},
	"boolean":         {1, 1},
	"not":             {1, 1},
	"true":            {0, 0},
	"false":           {0, 0},
	"name":            {0, 1},
	"local-name":      {0, 1},
	"concat":          {2, -1},
	"lower-case":      {1, 1},
	"upper-case":      {1, 1},
}

type xpParser struct {
	tokens []xpToken
	pos    int
}

func (p *xpParser) tok() xpToken { return p.tokens[p.pos] }

func (p *xpParser) peek() xpToken {
	if p.pos+1 < len(p.tokens) {
		return p.tokens[p.pos+1]
	}
	return p.tokens[len(p.tokens)-1]
}

func (p *xpParser) advance() xpToken {
	t := p.tokens[p.pos]
	if p.pos < len(p.tokens)-1 {
		p.pos++
	}
	return t
}

// xpRecordIDEquality reports whether one comparison operand is the bare
// @id attribute path and the other is a constant that parses as a record
// id, and returns that id. Any other comparison yields false.
// See TheoryOfRecordQuery.
func xpRecordIDEquality(attrExpr, literalExpr xpathExpr) (int64, bool) {
	path, ok := attrExpr.(*xpLocationPath)
	if !ok || path.absolute || len(path.steps) != 1 {
		return 0, false
	}
	step := path.steps[0]
	if step.axis != xpAxisAttribute || step.test.kind != xpTestName ||
		step.test.name != "id" || len(step.predicates) != 0 {
		return 0, false
	}
	var text string
	switch lit := literalExpr.(type) {
	case *xpLiteral:
		text = lit.value
	case *xpNumberLiteral:
		text = strconv.FormatFloat(lit.value, 'f', -1, 64)
	default:
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// parseXPath parses one XPath expression into its evaluation tree.
func parseXPath(source string) (xpathExpr, error) {
	tokens, err := lexXPath(source)
	if err != nil {
		return nil, err
	}
	p := &xpParser{tokens: tokens}
	expr, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if p.tok().kind != xpTokEOF {
		return nil, fmt.Errorf("unexpected %q at position %d", p.tok().text, p.tok().pos)
	}
	return expr, nil
}

// xpNamedRecordIDs returns the record ids the expression names in an
// equality comparison against a record's id attribute, so the query load
// reaches those records even when the budget window leaves them out.
// See TheoryOfRecordQuery.
func xpNamedRecordIDs(expr xpathExpr) []int64 {
	var ids []int64
	var walk func(xpathExpr)
	walk = func(e xpathExpr) {
		switch x := e.(type) {
		case *xpBinary:
			if x.op == "=" {
				if id, ok := xpRecordIDEquality(x.left, x.right); ok {
					ids = append(ids, id)
				} else if id, ok := xpRecordIDEquality(x.right, x.left); ok {
					ids = append(ids, id)
				}
			}
			walk(x.left)
			walk(x.right)
		case *xpUnion:
			for _, part := range x.parts {
				walk(part)
			}
		case *xpFunctionCall:
			for _, arg := range x.args {
				walk(arg)
			}
		case *xpLocationPath:
			for _, step := range x.steps {
				for _, pred := range step.predicates {
					walk(pred)
				}
			}
		}
	}
	walk(expr)
	return ids
}

func (p *xpParser) parseExpr() (xpathExpr, error) { return p.parseOr() }

func (p *xpParser) parseOr() (xpathExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.tok().kind == xpTokName && p.tok().text == "or" {
		p.advance()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &xpBinary{op: "or", left: left, right: right}
	}
	return left, nil
}

func (p *xpParser) parseAnd() (xpathExpr, error) {
	left, err := p.parseComparison()
	if err != nil {
		return nil, err
	}
	for p.tok().kind == xpTokName && p.tok().text == "and" {
		p.advance()
		right, err := p.parseComparison()
		if err != nil {
			return nil, err
		}
		left = &xpBinary{op: "and", left: left, right: right}
	}
	return left, nil
}

func (p *xpParser) parseComparison() (xpathExpr, error) {
	left, err := p.parseUnion()
	if err != nil {
		return nil, err
	}
	for {
		var op string
		switch p.tok().kind {
		case xpTokEq:
			op = "="
		case xpTokNeq:
			op = "!="
		case xpTokLt:
			op = "<"
		case xpTokLe:
			op = "<="
		case xpTokGt:
			op = ">"
		case xpTokGe:
			op = ">="
		default:
			return left, nil
		}
		p.advance()
		right, err := p.parseUnion()
		if err != nil {
			return nil, err
		}
		left = &xpBinary{op: op, left: left, right: right}
	}
}

func (p *xpParser) parseUnion() (xpathExpr, error) {
	left, err := p.parsePathOrPrimary()
	if err != nil {
		return nil, err
	}
	for p.tok().kind == xpTokPipe {
		p.advance()
		right, err := p.parsePathOrPrimary()
		if err != nil {
			return nil, err
		}
		left = &xpUnion{parts: []xpathExpr{left, right}}
	}
	return left, nil
}

func (p *xpParser) parsePathOrPrimary() (xpathExpr, error) {
	tok := p.tok()
	switch tok.kind {
	case xpTokString:
		p.advance()
		return &xpLiteral{value: tok.text}, nil
	case xpTokNumber:
		p.advance()
		value, err := strconv.ParseFloat(tok.text, 64)
		if err != nil {
			return nil, fmt.Errorf("bad number %q at position %d", tok.text, tok.pos)
		}
		return &xpNumberLiteral{value: value}, nil
	case xpTokLParen:
		p.advance()
		expr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.tok().kind != xpTokRParen {
			return nil, fmt.Errorf("expected ')' at position %d", p.tok().pos)
		}
		p.advance()
		return expr, nil
	case xpTokName:
		if p.peek().kind == xpTokLParen && tok.text != "text" && tok.text != "node" {
			return p.parseFunctionCall()
		}
		return p.parseLocationPath()
	case xpTokSlash, xpTokDoubleSlash, xpTokDot, xpTokDotDot, xpTokAt, xpTokStar:
		return p.parseLocationPath()
	}
	return nil, fmt.Errorf("unexpected %q at position %d", tok.text, tok.pos)
}

func (p *xpParser) parseFunctionCall() (xpathExpr, error) {
	name := p.advance().text
	p.advance() // '('
	call := &xpFunctionCall{name: name}
	if p.tok().kind == xpTokRParen {
		p.advance()
	} else {
		for {
			arg, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			call.args = append(call.args, arg)
			if p.tok().kind == xpTokComma {
				p.advance()
				continue
			}
			if p.tok().kind == xpTokRParen {
				p.advance()
				break
			}
			return nil, fmt.Errorf("expected ',' or ')' in the call of %s at position %d", name, p.tok().pos)
		}
	}
	arity, ok := xpFunctionArities[name]
	if !ok {
		return nil, fmt.Errorf("unknown xpath function %q", name)
	}
	if len(call.args) < arity.min || arity.max >= 0 && len(call.args) > arity.max {
		return nil, fmt.Errorf("wrong number of arguments to the xpath function %q", name)
	}
	return call, nil
}

func (p *xpParser) startsStep() bool {
	switch p.tok().kind {
	case xpTokName, xpTokDot, xpTokDotDot, xpTokAt, xpTokStar:
		return true
	}
	return false
}

func xpDescendantOrSelfStep() xpStep {
	return xpStep{axis: xpAxisDescendantOrSelf, test: xpNodeTest{kind: xpTestNode}}
}

func (p *xpParser) parseLocationPath() (xpathExpr, error) {
	path := &xpLocationPath{}
	switch p.tok().kind {
	case xpTokSlash:
		p.advance()
		path.absolute = true
		if !p.startsStep() {
			return path, nil
		}
	case xpTokDoubleSlash:
		p.advance()
		path.absolute = true
		path.steps = append(path.steps, xpDescendantOrSelfStep())
	}
	first, err := p.parseStep()
	if err != nil {
		return nil, err
	}
	path.steps = append(path.steps, first)
	for {
		switch p.tok().kind {
		case xpTokSlash:
			p.advance()
		case xpTokDoubleSlash:
			p.advance()
			path.steps = append(path.steps, xpDescendantOrSelfStep())
		default:
			return path, nil
		}
		next, err := p.parseStep()
		if err != nil {
			return nil, err
		}
		path.steps = append(path.steps, next)
	}
}

func (p *xpParser) parseStep() (xpStep, error) {
	var step xpStep
	switch p.tok().kind {
	case xpTokDot:
		p.advance()
		step.axis = xpAxisSelf
		step.test = xpNodeTest{kind: xpTestNode}
	case xpTokDotDot:
		p.advance()
		step.axis = xpAxisParent
		step.test = xpNodeTest{kind: xpTestNode}
	case xpTokAt:
		p.advance()
		step.axis = xpAxisAttribute
		switch p.tok().kind {
		case xpTokStar:
			p.advance()
			step.test = xpNodeTest{kind: xpTestStar}
		case xpTokName:
			step.test = xpNodeTest{kind: xpTestName, name: p.advance().text}
		default:
			return step, fmt.Errorf("expected an attribute name after '@' at position %d", p.tok().pos)
		}
	case xpTokStar:
		p.advance()
		step.axis = xpAxisChild
		step.test = xpNodeTest{kind: xpTestStar}
	case xpTokName:
		axis := xpAxisChild
		if p.peek().kind == xpTokAxisSep {
			axisName := p.advance().text
			p.advance() // "::"
			found, ok := xpAxisByName(axisName)
			if !ok {
				return step, fmt.Errorf("unknown axis %q", axisName)
			}
			axis = found
		}
		step.axis = axis
		switch {
		case p.tok().kind == xpTokStar:
			p.advance()
			step.test = xpNodeTest{kind: xpTestStar}
		case p.tok().kind == xpTokName && p.peek().kind == xpTokLParen &&
			(p.tok().text == "text" || p.tok().text == "node"):
			name := p.advance().text
			p.advance() // '('
			if p.tok().kind != xpTokRParen {
				return step, fmt.Errorf("expected ')' after %s( at position %d", name, p.tok().pos)
			}
			p.advance()
			if name == "text" {
				step.test = xpNodeTest{kind: xpTestText}
			} else {
				step.test = xpNodeTest{kind: xpTestNode}
			}
		case p.tok().kind == xpTokName:
			step.test = xpNodeTest{kind: xpTestName, name: p.advance().text}
		default:
			return step, fmt.Errorf("expected a node test at position %d", p.tok().pos)
		}
	default:
		return step, fmt.Errorf("expected a location step at position %d", p.tok().pos)
	}
	for p.tok().kind == xpTokLBracket {
		p.advance()
		pred, err := p.parseExpr()
		if err != nil {
			return step, err
		}
		if p.tok().kind != xpTokRBracket {
			return step, fmt.Errorf("expected ']' at position %d", p.tok().pos)
		}
		p.advance()
		step.predicates = append(step.predicates, pred)
	}
	return step, nil
}

type xpValueKind uint8

const (
	xpKindNodeSet xpValueKind = iota
	xpKindString
	xpKindNumber
	xpKindBoolean
)

type xpValue struct {
	kind    xpValueKind
	nodes   []*xmlNode
	str     string
	num     float64
	boolean bool
}

func xpNodeSet(nodes []*xmlNode) xpValue { return xpValue{kind: xpKindNodeSet, nodes: nodes} }
func xpString(s string) xpValue          { return xpValue{kind: xpKindString, str: s} }
func xpNumber(f float64) xpValue         { return xpValue{kind: xpKindNumber, num: f} }
func xpBoolean(b bool) xpValue           { return xpValue{kind: xpKindBoolean, boolean: b} }

func (v xpValue) toBool() bool {
	switch v.kind {
	case xpKindNodeSet:
		return len(v.nodes) > 0
	case xpKindBoolean:
		return v.boolean
	case xpKindNumber:
		return v.num != 0 && !math.IsNaN(v.num)
	default:
		return v.str != ""
	}
}

func (v xpValue) toString() string {
	switch v.kind {
	case xpKindNodeSet:
		if len(v.nodes) == 0 {
			return ""
		}
		return v.nodes[0].stringValue()
	case xpKindBoolean:
		if v.boolean {
			return "true"
		}
		return "false"
	case xpKindNumber:
		return formatXPathNumber(v.num)
	default:
		return v.str
	}
}

func (v xpValue) toNumber() float64 {
	switch v.kind {
	case xpKindNumber:
		return v.num
	case xpKindBoolean:
		if v.boolean {
			return 1
		}
		return 0
	case xpKindString:
		return parseXPathNumber(v.str)
	default:
		return parseXPathNumber(v.toString())
	}
}

func parseXPathNumber(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

func formatXPathNumber(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == math.Trunc(f) && math.Abs(f) < 1e15:
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// xpathStringBudget bounds the total string bytes one query builds while
// evaluating XPath over the records document. A predicate that calls
// stringValue on the subtree of every candidate node allocates one copy
// of that subtree text per node, which grows quadratically on a deeply
// nested document; the evaluation charges every subtree string it builds
// and fails with errXPathBudgetExceeded once the budget runs out, so a
// model gets an error to narrow the query instead of a dead process. See
// TheoryOfRecordXPath.
var xpathStringBudget int64 = 256 << 20

// errXPathBudgetExceeded reports that one query built more string bytes
// than xpathStringBudget allows. See TheoryOfRecordXPath.
var errXPathBudgetExceeded = errors.New("xpath evaluation built more string bytes than its budget allows; narrow the expression")

// stringBudget is the string-building budget shared by every node of the
// one document a query evaluates. See TheoryOfRecordXPath.
type stringBudget struct {
	limit int64
	used  int64
}

type xpEvalContext struct {
	node     *xmlNode
	position int
	size     int
	doc      *xmlNode
	// budget is shared by every context of one query's evaluation, so
	// the string bytes an expression builds across nodes are counted
	// against one limit. See TheoryOfRecordXPath.
	budget *stringBudget
}

// checkBudget reports that the query's string-building budget is spent.
// See TheoryOfRecordXPath.
func (ctx *xpEvalContext) checkBudget() error {
	if ctx.budget != nil && ctx.budget.used > ctx.budget.limit {
		return fmt.Errorf("%w (built %d bytes, budget %d)",
			errXPathBudgetExceeded, ctx.budget.used, ctx.budget.limit)
	}
	return nil
}

func evalXPath(expr xpathExpr, ctx *xpEvalContext) (xpValue, error) {
	if err := ctx.checkBudget(); err != nil {
		return xpValue{}, err
	}
	switch e := expr.(type) {
	case *xpLiteral:
		return xpString(e.value), nil
	case *xpNumberLiteral:
		return xpNumber(e.value), nil
	case *xpLocationPath:
		nodes, err := evalXPathLocationPath(e, ctx)
		if err != nil {
			return xpValue{}, err
		}
		return xpNodeSet(nodes), nil
	case *xpUnion:
		var nodes []*xmlNode
		for _, part := range e.parts {
			v, err := evalXPath(part, ctx)
			if err != nil {
				return xpValue{}, err
			}
			if v.kind != xpKindNodeSet {
				return xpValue{}, fmt.Errorf("both operands of | must be node-sets")
			}
			nodes = append(nodes, v.nodes...)
		}
		return xpNodeSet(sortXPathNodes(nodes)), nil
	case *xpBinary:
		return evalXPathBinary(e, ctx)
	case *xpFunctionCall:
		return evalXPathFunction(e, ctx)
	}
	return xpValue{}, fmt.Errorf("unsupported xpath expression")
}

func evalXPathBinary(e *xpBinary, ctx *xpEvalContext) (xpValue, error) {
	switch e.op {
	case "or":
		left, err := evalXPath(e.left, ctx)
		if err != nil {
			return xpValue{}, err
		}
		if left.toBool() {
			return xpBoolean(true), nil
		}
		right, err := evalXPath(e.right, ctx)
		if err != nil {
			return xpValue{}, err
		}
		return xpBoolean(right.toBool()), nil
	case "and":
		left, err := evalXPath(e.left, ctx)
		if err != nil {
			return xpValue{}, err
		}
		if !left.toBool() {
			return xpBoolean(false), nil
		}
		right, err := evalXPath(e.right, ctx)
		if err != nil {
			return xpValue{}, err
		}
		return xpBoolean(right.toBool()), nil
	}
	left, err := evalXPath(e.left, ctx)
	if err != nil {
		return xpValue{}, err
	}
	right, err := evalXPath(e.right, ctx)
	if err != nil {
		return xpValue{}, err
	}
	matched, err := compareXPathValues(e.op, left, right, ctx)
	if err != nil {
		return xpValue{}, err
	}
	return xpBoolean(matched), nil
}

// compareXPathValues evaluates one comparison over XPath values. A
// node-set operand compares node by node by string value, so every node
// the comparison visits charges the shared string budget, and a
// comparison that spends the budget fails instead of running through
// every node pair. See TheoryOfRecordXPath.
func compareXPathValues(op string, l, r xpValue, ctx *xpEvalContext) (bool, error) {
	// XPath 1.0: a boolean operand converts the other operand as a whole.
	// A node-set becomes true when it holds any node, not node by node.
	// See TheoryOfRecordXPath.
	if (l.kind == xpKindBoolean || r.kind == xpKindBoolean) &&
		(l.kind == xpKindNodeSet || r.kind == xpKindNodeSet) {
		return compareXPathScalars(op, xpBoolean(l.toBool()), xpBoolean(r.toBool())), nil
	}
	switch {
	case l.kind == xpKindNodeSet && r.kind == xpKindNodeSet:
		for _, a := range l.nodes {
			for _, b := range r.nodes {
				if compareXPathScalars(op, xpString(a.stringValue()), xpString(b.stringValue())) {
					return true, nil
				}
				if err := ctx.checkBudget(); err != nil {
					return false, err
				}
			}
		}
		return false, nil
	case l.kind == xpKindNodeSet:
		for _, a := range l.nodes {
			if compareXPathScalars(op, xpString(a.stringValue()), r) {
				return true, nil
			}
			if err := ctx.checkBudget(); err != nil {
				return false, err
			}
		}
		return false, nil
	case r.kind == xpKindNodeSet:
		for _, b := range r.nodes {
			if compareXPathScalars(op, l, xpString(b.stringValue())) {
				return true, nil
			}
			if err := ctx.checkBudget(); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	return compareXPathScalars(op, l, r), nil
}

func compareXPathScalars(op string, l, r xpValue) bool {
	switch op {
	case "=", "!=":
		var equal bool
		switch {
		case l.kind == xpKindBoolean || r.kind == xpKindBoolean:
			equal = l.toBool() == r.toBool()
		case l.kind == xpKindNumber || r.kind == xpKindNumber:
			equal = l.toNumber() == r.toNumber()
		default:
			equal = l.toString() == r.toString()
		}
		if op == "=" {
			return equal
		}
		return !equal
	}
	ln, rn := l.toNumber(), r.toNumber()
	if math.IsNaN(ln) || math.IsNaN(rn) {
		return false
	}
	switch op {
	case "<":
		return ln < rn
	case "<=":
		return ln <= rn
	case ">":
		return ln > rn
	case ">=":
		return ln >= rn
	}
	return false
}

func xpathContextNodeValue(ctx *xpEvalContext) xpValue {
	return xpNodeSet([]*xmlNode{ctx.node})
}

func xpOptionalArg(e *xpFunctionCall, ctx *xpEvalContext) (xpValue, error) {
	if len(e.args) == 0 {
		return xpathContextNodeValue(ctx), nil
	}
	return evalXPath(e.args[0], ctx)
}

func evalXPathFunction(e *xpFunctionCall, ctx *xpEvalContext) (xpValue, error) {
	arg := func(i int) (xpValue, error) {
		return evalXPath(e.args[i], ctx)
	}
	// charge records a transient copy's bytes against the shared budget:
	// a function called once per candidate node that builds a copy of the
	// node's text multiplies the allocations the same way stringValue
	// does. See TheoryOfRecordXPath.
	charge := func(s string) {
		if ctx.budget != nil {
			ctx.budget.used += int64(len(s))
		}
	}
	switch e.name {
	case "last":
		return xpNumber(float64(ctx.size)), nil
	case "position":
		return xpNumber(float64(ctx.position)), nil
	case "count":
		v, err := arg(0)
		if err != nil {
			return xpValue{}, err
		}
		if v.kind != xpKindNodeSet {
			return xpValue{}, fmt.Errorf("count() expects a node-set")
		}
		return xpNumber(float64(len(v.nodes))), nil
	case "contains", "starts-with", "ends-with":
		a, err := arg(0)
		if err != nil {
			return xpValue{}, err
		}
		b, err := arg(1)
		if err != nil {
			return xpValue{}, err
		}
		sa, sb := a.toString(), b.toString()
		switch e.name {
		case "contains":
			return xpBoolean(strings.Contains(sa, sb)), nil
		case "starts-with":
			return xpBoolean(strings.HasPrefix(sa, sb)), nil
		default:
			return xpBoolean(strings.HasSuffix(sa, sb)), nil
		}
	case "string-length":
		v, err := xpOptionalArg(e, ctx)
		if err != nil {
			return xpValue{}, err
		}
		return xpNumber(float64(utf8.RuneCountInString(v.toString()))), nil
	case "normalize-space":
		v, err := xpOptionalArg(e, ctx)
		if err != nil {
			return xpValue{}, err
		}
		normalized := normalizeXPathSpace(v.toString())
		charge(normalized)
		return xpString(normalized), nil
	case "string":
		v, err := xpOptionalArg(e, ctx)
		if err != nil {
			return xpValue{}, err
		}
		return xpString(v.toString()), nil
	case "number":
		v, err := xpOptionalArg(e, ctx)
		if err != nil {
			return xpValue{}, err
		}
		return xpNumber(v.toNumber()), nil
	case "boolean":
		v, err := arg(0)
		if err != nil {
			return xpValue{}, err
		}
		return xpBoolean(v.toBool()), nil
	case "not":
		v, err := arg(0)
		if err != nil {
			return xpValue{}, err
		}
		return xpBoolean(!v.toBool()), nil
	case "true":
		return xpBoolean(true), nil
	case "false":
		return xpBoolean(false), nil
	case "name", "local-name":
		v, err := xpOptionalArg(e, ctx)
		if err != nil {
			return xpValue{}, err
		}
		if v.kind != xpKindNodeSet || len(v.nodes) == 0 {
			return xpString(""), nil
		}
		n := v.nodes[0]
		if n.kind == xmlElement || n.kind == xmlAttribute {
			return xpString(n.name), nil
		}
		return xpString(""), nil
	case "concat":
		var b strings.Builder
		for i := range e.args {
			v, err := arg(i)
			if err != nil {
				return xpValue{}, err
			}
			b.WriteString(v.toString())
		}
		return xpString(b.String()), nil
	case "lower-case":
		v, err := arg(0)
		if err != nil {
			return xpValue{}, err
		}
		lowered := strings.ToLower(v.toString())
		charge(lowered)
		return xpString(lowered), nil
	case "upper-case":
		v, err := arg(0)
		if err != nil {
			return xpValue{}, err
		}
		uppered := strings.ToUpper(v.toString())
		charge(uppered)
		return xpString(uppered), nil
	}
	return xpValue{}, fmt.Errorf("unknown xpath function %q", e.name)
}

// normalizeXPathSpace implements the XPath normalize-space function in
// one pass: leading and trailing whitespace is dropped and every interior
// run collapses to one space. XPath 1.0 counts the four XML whitespace
// characters — space, tab, carriage return, and line feed — which one
// pass tests without the intermediate slice strings.Fields allocates on a
// large subtree text. See TheoryOfRecordXPath.
func normalizeXPathSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	started := false
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r':
			if started {
				pendingSpace = true
			}
		default:
			if pendingSpace {
				b.WriteByte(' ')
				pendingSpace = false
			}
			b.WriteRune(r)
			started = true
		}
	}
	return b.String()
}

func evalXPathLocationPath(path *xpLocationPath, ctx *xpEvalContext) ([]*xmlNode, error) {
	var current []*xmlNode
	if path.absolute {
		current = []*xmlNode{ctx.doc}
	} else {
		current = []*xmlNode{ctx.node}
	}
	for _, step := range path.steps {
		var next []*xmlNode
		for _, n := range current {
			var matched []*xmlNode
			for _, c := range xpAxisNodes(n, step.axis) {
				if xpMatchNodeTest(c, step.test, step.axis) {
					matched = append(matched, c)
				}
			}
			for _, pred := range step.predicates {
				var kept []*xmlNode
				for i, c := range matched {
					pctx := &xpEvalContext{node: c, position: i + 1, size: len(matched), doc: ctx.doc, budget: ctx.budget}
					v, err := evalXPath(pred, pctx)
					if err != nil {
						return nil, err
					}
					keep := false
					if v.kind == xpKindNumber {
						keep = v.num == float64(i+1)
					} else {
						keep = v.toBool()
					}
					if keep {
						kept = append(kept, c)
					}
				}
				matched = kept
			}
			next = append(next, matched...)
		}
		current = sortXPathNodes(next)
		if len(current) == 0 {
			break
		}
	}
	return current, nil
}

func xpAxisNodes(n *xmlNode, axis xpAxis) []*xmlNode {
	switch axis {
	case xpAxisChild:
		return n.children
	case xpAxisAttribute:
		return n.attrs
	case xpAxisSelf:
		return []*xmlNode{n}
	case xpAxisParent:
		if n.parent == nil {
			return nil
		}
		return []*xmlNode{n.parent}
	case xpAxisDescendant, xpAxisDescendantOrSelf:
		var out []*xmlNode
		if axis == xpAxisDescendantOrSelf {
			out = append(out, n)
		}
		var walk func(*xmlNode)
		walk = func(x *xmlNode) {
			for _, c := range x.children {
				out = append(out, c)
				walk(c)
			}
		}
		walk(n)
		return out
	case xpAxisAncestor, xpAxisAncestorOrSelf:
		var out []*xmlNode
		if axis == xpAxisAncestorOrSelf {
			out = append(out, n)
		}
		for p := n.parent; p != nil; p = p.parent {
			out = append(out, p)
		}
		return out
	case xpAxisFollowingSibling:
		// An attribute is not among its element's children, so it has no
		// siblings on either sibling axis. See TheoryOfRecordXPath.
		if n.parent == nil || n.kind == xmlAttribute {
			return nil
		}
		var out []*xmlNode
		found := false
		for _, c := range n.parent.children {
			if found {
				out = append(out, c)
				continue
			}
			if c == n {
				found = true
			}
		}
		return out
	case xpAxisPrecedingSibling:
		if n.parent == nil || n.kind == xmlAttribute {
			return nil
		}
		var out []*xmlNode
		for _, c := range n.parent.children {
			if c == n {
				break
			}
			out = append(out, c)
		}
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		return out
	}
	return nil
}

// xpMatchNodeTest reports whether one axis node passes a node test. On the
// attribute axis a name test matches attributes by name and the wildcards
// match attributes only; on every other axis node() matches any node — the
// document node included, so a descendant-or-self step reaches the root
// element —, * matches elements, a name matches elements by name, and
// text() matches text nodes. See TheoryOfRecordXPath.
func xpMatchNodeTest(n *xmlNode, test xpNodeTest, axis xpAxis) bool {
	if axis == xpAxisAttribute {
		switch test.kind {
		case xpTestStar, xpTestNode:
			return n.kind == xmlAttribute
		case xpTestName:
			return n.kind == xmlAttribute && n.name == test.name
		}
		return false
	}
	switch test.kind {
	case xpTestNode:
		return true
	case xpTestStar:
		return n.kind == xmlElement
	case xpTestName:
		return n.kind == xmlElement && n.name == test.name
	case xpTestText:
		return n.kind == xmlText
	}
	return false
}

func sortXPathNodes(nodes []*xmlNode) []*xmlNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]*xmlNode, 0, len(nodes))
	seen := make(map[*xmlNode]bool, len(nodes))
	for _, n := range nodes {
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}
