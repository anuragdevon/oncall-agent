package logql

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// Parse reads a query. An empty query matches every line. The window resolves clock times and
// SINCE, because a snapshot is frozen and has no "now" other than its end.
func Parse(input string, w Window) (*Query, error) {
	if len(input) > maxLength {
		return nil, errAt(maxLength, "the query is longer than %d characters", maxLength)
	}
	tokens, serr := tokenise(input)
	if serr != nil {
		return nil, serr
	}
	q := &Query{}
	if tokens[0].kind == tokEOF {
		return q, nil
	}
	p := &parser{tokens: tokens, window: w}
	root, serr := p.or(0)
	if serr != nil {
		return nil, serr
	}
	if t := p.cur(); t.kind != tokEOF {
		return nil, errAt(t.pos, "expected AND, OR or the end of the query, found %s", t.describe())
	}
	q.root, q.fields = root, p.fields
	return q, nil
}

type parser struct {
	tokens []token
	pos    int
	window Window
	fields []string
}

func (p *parser) cur() token { return p.tokens[p.pos] }

func (p *parser) next() token {
	t := p.tokens[p.pos]
	if t.kind != tokEOF {
		p.pos++
	}
	return t
}

func (p *parser) accept(keyword string) bool {
	if !p.cur().is(keyword) {
		return false
	}
	p.next()
	return true
}

func (p *parser) or(depth int) (node, *SyntaxError) {
	left, err := p.and(depth)
	for err == nil && p.accept("OR") {
		var right node
		right, err = p.and(depth)
		left = &orNode{left, right}
	}
	return left, err
}

func (p *parser) and(depth int) (node, *SyntaxError) {
	left, err := p.unary(depth)
	for err == nil && p.accept("AND") {
		var right node
		right, err = p.unary(depth)
		left = &andNode{left, right}
	}
	return left, err
}

func (p *parser) unary(depth int) (node, *SyntaxError) {
	t := p.cur()
	if depth > maxDepth {
		return nil, errAt(t.pos, "nested more than %d levels deep; use fewer brackets", maxDepth)
	}
	switch {
	case p.accept("NOT"):
		inner, err := p.unary(depth + 1)
		if err != nil {
			return nil, err
		}
		return &notNode{inner}, nil
	case t.kind == tokLParen:
		p.next()
		inner, err := p.or(depth + 1)
		if err != nil {
			return nil, err
		}
		if c := p.next(); c.kind != tokRParen {
			return nil, errAt(c.pos, `expected ")" to close the "(" at character %d, found %s`, t.pos+1, c.describe())
		}
		return inner, nil
	case p.accept("EXISTS"):
		field, err := p.field()
		if err != nil {
			return nil, err
		}
		return &existsNode{field}, nil
	}
	field, err := p.field()
	if err != nil {
		return nil, err
	}
	return p.predicate(field, t)
}

func (p *parser) field() (string, *SyntaxError) {
	t := p.next()
	if t.kind != tokWord && t.kind != tokString {
		return "", errAt(t.pos, "expected a field name such as level or msg, found %s", t.describe())
	}
	if !slices.Contains(p.fields, t.text) {
		p.fields = append(p.fields, t.text)
	}
	return t.text, nil
}

func (p *parser) predicate(field string, fieldTok token) (node, *SyntaxError) {
	negate := p.accept("NOT")
	t := p.next()
	var n node
	var err *SyntaxError
	switch {
	case t.is("IN"):
		n, err = p.in(field)
	case t.is("CONTAINS"):
		var v token
		v, err = p.value("CONTAINS")
		n = &containsNode{field, v.text}
	case negate:
		return nil, errAt(t.pos, "expected IN or CONTAINS after NOT, found %s", t.describe())
	case t.is("SINCE"):
		return p.since(field, t)
	case t.kind == tokOp:
		return p.compare(field, t)
	case t.kind == tokEOF || t.is("AND") || t.is("OR") || t.kind == tokRParen:
		return nil, errAt(fieldTok.pos, "%s is not a condition; to search for text write msg CONTAINS %s",
			fieldTok.describe(), quote(clip(field, 40)))
	default:
		return nil, errAt(t.pos, "expected an operator (= != < > <= >= IN CONTAINS) after %q, found %s",
			clip(field, 40), t.describe())
	}
	if err != nil {
		return nil, err
	}
	if negate {
		n = &notNode{n}
	}
	return n, nil
}

func (p *parser) compare(field string, op token) (node, *SyntaxError) {
	v, err := p.value(op.text)
	if err != nil {
		return nil, err
	}
	if !isTimeField(field) {
		return &compareNode{field, op.text, v.text}, nil
	}
	ref, terr := p.window.ParseTime(v.text)
	if terr != nil {
		return nil, errAt(v.pos, "%s", terr)
	}
	return &timeNode{field, op.text, ref}, nil
}

func (p *parser) value(after string) (token, *SyntaxError) {
	t := p.next()
	switch t.kind {
	case tokWord, tokString:
		return t, nil
	case tokKeyword:
		return t, errAt(t.pos, "%s is a keyword; put it in quotes to use it as a value", t.text)
	}
	return t, errAt(t.pos, "expected a value after %s, found %s", after, t.describe())
}

func (p *parser) in(field string) (node, *SyntaxError) {
	if t := p.next(); t.kind != tokLParen {
		return nil, errAt(t.pos, "expected a bracketed list after IN, such as (warn, error), found %s", t.describe())
	}
	n := &inNode{field: field}
	for {
		v, err := p.value("IN (")
		if err != nil {
			return nil, err
		}
		n.values = append(n.values, v.text)
		switch t := p.next(); t.kind {
		case tokComma:
		case tokRParen:
			return n, nil
		default:
			return nil, errAt(t.pos, `expected "," or ")" in the IN list, found %s`, t.describe())
		}
	}
}

func (p *parser) since(field string, kw token) (node, *SyntaxError) {
	if !isTimeField(field) {
		return nil, errAt(kw.pos, "SINCE only works on time, as in: time SINCE 10m AGO")
	}
	t := p.next()
	d, ok := parseAge(t.text)
	if !ok {
		return nil, errAt(t.pos, "expected a duration such as 30s, 10m or 1h after SINCE, found %s", t.describe())
	}
	if a := p.cur(); !p.accept("AGO") {
		return nil, errAt(a.pos, "expected AGO after the duration, found %s", a.describe())
	}
	return &timeNode{field, ">=", p.window.End.Add(-d)}, nil
}

// parseAge reads 30s, 10m, 1h30m, 2d, or a bare number of minutes.
func parseAge(s string) (time.Duration, bool) {
	unit := time.Minute
	num := s
	if days, ok := strings.CutSuffix(s, "d"); ok {
		num, unit = days, 24*time.Hour
	}
	if f, err := strconv.ParseFloat(num, 64); err == nil {
		// The bound also rejects NaN and anything that would overflow a Duration.
		if d := f * float64(unit); d >= 0 && d < float64(1<<62) {
			return time.Duration(d), true
		}
		return 0, false
	}
	d, err := time.ParseDuration(s)
	return d, err == nil && d >= 0
}
