package parser

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/lexer"
	"github.com/toxice/ostio-cli/internal/steps"
)

// ParseChain parses src as one chain, the whole of a Code Mode script.
func ParseChain(file string, src []byte) (*ast.Chain, *errs.Error) {
	p, err := newParser(file, string(src))
	if err != nil {
		return nil, err
	}
	var x ast.Expr
	err = p.run(func() {
		p.skipNewlines()
		x = p.chain()
		p.skipNewlines()
		p.expectChainEnd()
		p.expectEOF()
	})
	if err != nil {
		return nil, err
	}
	if c, ok := x.(*ast.Chain); ok {
		return c, nil
	}
	return &ast.Chain{Pos: x.P(), Head: x}, nil
}

// expectChainEnd explains a calculation where one chain was wanted.
func (p *parser) expectChainEnd() {
	t := p.peek()
	if t.Kind == lexer.Arrow {
		p.fail(t.Pos, "unexpected '=>'", lambdaFix)
	}
	for _, lv := range binLevels {
		if slices.Contains(lv, t.Kind) {
			p.fail(t.Pos, "a chain cannot continue with "+describe(t), "wrap a calculation in then(...), as in then(a + b)")
		}
	}
}

// binLevels are the binary operators, loosest first. `not` sits between `and` and the comparisons.
var binLevels = [][]lexer.Kind{
	{lexer.Or},
	{lexer.And},
	{lexer.Eq, lexer.Neq, lexer.Lt, lexer.Le, lexer.Gt, lexer.Ge},
	{lexer.Plus, lexer.Minus},
	{lexer.Star, lexer.Slash, lexer.Percent},
}

const (
	notLevel     = 2
	compareLevel = 2
)

func (p *parser) expr() ast.Expr {
	p.enter(p.peek().Pos)
	defer p.leave()
	return p.binary(0)
}

func (p *parser) binary(lv int) ast.Expr {
	if lv == len(binLevels) {
		return p.chain()
	}
	if lv == notLevel && p.is(lexer.Not) {
		pos := p.next().Pos
		p.enter(pos)
		defer p.leave()
		return &ast.Not{Pos: pos, X: p.binary(lv)}
	}
	l := p.binary(lv + 1)
	defer func(d int) { p.depth = d }(p.depth)
	for slices.Contains(binLevels[lv], p.peek().Kind) {
		op := p.next()
		p.enter(op.Pos) // a + b + c + ... is a deep tree too
		l = &ast.Binary{Pos: l.P(), Op: op.Text, L: l, R: p.binary(lv + 1)}
		if lv == compareLevel && slices.Contains(binLevels[lv], p.peek().Kind) {
			p.fail(p.peek().Pos, "comparisons cannot be chained", "join two comparisons with and, as in a < b and b < c")
		}
	}
	return l
}

// negative reads -3, a literal: '-' is allowed only in front of a number.
func (p *parser) negative() ast.Expr {
	pos := p.next().Pos
	switch t := p.peek(); t.Kind {
	case lexer.Int, lexer.Float:
		lit := p.head().(*ast.Lit)
		lit.Pos = pos
		if v, ok := lit.Value.(int64); ok {
			lit.Value = -v
		} else {
			lit.Value = -lit.Value.(float64)
		}
		return lit
	}
	p.fail(pos, "'-' works only in front of a number", "write 0 - x to negate a value")
	return nil
}

// chain parses a head and the .step() parts after it. Newlines before '.' are free.
func (p *parser) chain() ast.Expr {
	x := p.head()
	var c *ast.Chain
	for p.acceptAfterNewlines(lexer.Dot) {
		p.skipNewlines()
		var name lexer.Token
		if p.is(lexer.Int) {
			name = p.next()
		} else {
			name = p.word("a step or field name after '.'", "write .step(...) or a field name")
		}
		if name.Kind != lexer.Int && p.is(lexer.LParen) {
			s := p.step(name)
			if c == nil {
				c = &ast.Chain{Pos: x.P(), Head: x}
			}
			attach(c, s)
			continue
		}
		if name.Kind != lexer.Int && name.Text == "when" && p.is(lexer.LBrace) {
			s := p.whenBlock(name)
			if c == nil {
				c = &ast.Chain{Pos: x.P(), Head: x}
			}
			attach(c, s)
			continue
		}
		if ref, ok := x.(*ast.Ref); ok && c == nil {
			ref.Path = append(ref.Path, name.Text)
			continue
		}
		if c == nil {
			c = &ast.Chain{Pos: x.P(), Head: x}
		}
		c.Steps = append(c.Steps, &ast.Step{Pos: name.Pos, Name: name.Text, Field: true})
	}
	if p.is(lexer.Bar) {
		p.fail(p.peek().Pos, "there is no | operator", "add the next step with a dot; for either of two conditions write or")
	}
	if c != nil {
		return c
	}
	if s, ok := x.(*ast.Step); ok {
		return &ast.Chain{Pos: s.Pos, Head: s}
	}
	return x
}

// attach adds s to the chain; an option hangs on the step before it, and stays a step when there is none, so the
// checker can report it.
func attach(c *ast.Chain, s *ast.Step) {
	if spec, ok := steps.Lookup(s.Name); ok && spec.Kind == steps.Option {
		target, _ := c.Head.(*ast.Step)
		if n := len(c.Steps); n > 0 {
			target = c.Steps[n-1]
		}
		if target != nil && !target.Field {
			target.Opts = append(target.Opts, s)
			return
		}
	}
	c.Steps = append(c.Steps, s)
}

// step parses the arguments of the step named name; the cursor is at '('.
func (p *parser) step(name lexer.Token) *ast.Step {
	s := &ast.Step{Pos: name.Pos, Name: name.Text}
	p.next()
	named := false
	for {
		p.skipNewlines()
		if p.accept(lexer.RParen) {
			break
		}
		a := ast.Arg{Pos: p.peek().Pos}
		if t := p.peek(); isWord(t) && p.peekAt(1).Kind == lexer.Colon {
			p.next()
			p.next()
			p.skipNewlines()
			a.Name, named = t.Text, true
		} else if named {
			p.fail(t.Pos, "a positional argument cannot follow a named one", "put the positional arguments first, then name: value arguments")
		}
		if s.Name == "check" {
			a.Type = p.typeExpr()
		} else {
			a.Value = p.expr()
		}
		s.Args = append(s.Args, a)
		p.skipNewlines()
		if p.is(lexer.Arrow) {
			p.fail(p.peek().Pos, "unexpected '=>'", lambdaFix)
		}
		if !p.accept(lexer.Comma) && !p.is(lexer.RParen) {
			p.fail(p.peek().Pos, "expected ',' or ')' in the arguments, found "+describe(p.peek()),
				"separate arguments with commas and close the call with )")
		}
	}
	if s.Name == "retry" && len(s.Args) == 2 && s.Args[1].Name == "" {
		if r, ok := s.Args[1].Value.(*ast.Ref); ok && r.Name == "safe" && len(r.Path) == 0 {
			s.Safe, s.Args = true, s.Args[:1]
		}
	}
	return s
}

// whenBlock parses when { cond => value, else => value } and desugars it to the same *ast.Step as when(...).
func (p *parser) whenBlock(name lexer.Token) *ast.Step {
	p.enter(name.Pos)
	defer p.leave()
	s := &ast.Step{Pos: name.Pos, Name: "when"}
	p.next() // '{'
	hasElse := false
	arms := 0
	for {
		p.skipNewlines()
		if p.accept(lexer.RBrace) {
			break
		}
		if t := p.peek(); t.Kind == lexer.Ident && t.Text == "else" {
			if hasElse {
				p.fail(t.Pos, "when block already has an else arm", "keep one else => ... arm at the end")
			}
			hasElse = true
			p.next()
			if p.is(lexer.Colon) {
				p.fail(p.peek().Pos, "expected '=>' after else in a when block, found ':'", "use => in a when block, as in else => value")
			}
			p.expect(lexer.Arrow, "use => in a when block, as in else => value")
			p.skipNewlines()
			val := p.expr()
			s.Args = append(s.Args, ast.Arg{Pos: t.Pos, Name: "else", Value: val})
		} else {
			if hasElse {
				p.fail(p.peek().Pos, "a condition cannot follow else in a when block", "put else => ... as the last arm of when { }")
			}
			cond := p.expr()
			p.expect(lexer.Arrow, "write condition => value in a when block")
			p.skipNewlines()
			val := p.expr()
			s.Args = append(s.Args, ast.Arg{Pos: cond.P(), Value: cond}, ast.Arg{Pos: val.P(), Value: val})
			arms++
		}
		sawNL := p.skipNewlines()
		if p.is(lexer.Arrow) {
			p.fail(p.peek().Pos, "unexpected '=>'", lambdaFix)
		}
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrace) && !sawNL {
			p.fail(p.peek().Pos, "expected ',', a new line or '}' in the when block, found "+describe(p.peek()),
				"put each arm on its own line, or separate arms with commas, and close with }")
		}
	}
	if arms == 0 {
		if hasElse {
			p.fail(name.Pos, "when block has only else", "add at least one condition => value arm before else")
		}
		p.fail(name.Pos, "when block is empty", "add at least one condition => value arm")
	}
	return s
}

// head parses the start of a chain: a call, a name or a literal.
func (p *parser) head() ast.Expr {
	t := p.peek()
	switch t.Kind {
	case lexer.Int:
		p.next()
		v, err := strconv.ParseInt(t.Text, 10, 64)
		if err != nil {
			p.fail(t.Pos, "integer "+t.Text+" is too large", "integers are 64-bit, at most 9223372036854775807")
		}
		return &ast.Lit{Pos: t.Pos, Value: v}
	case lexer.Float:
		p.next()
		v, _ := strconv.ParseFloat(t.Text, 64)
		return &ast.Lit{Pos: t.Pos, Value: v}
	case lexer.Duration:
		p.next()
		return &ast.Lit{Pos: t.Pos, Value: p.duration(t)}
	case lexer.Str, lexer.StrTriple, lexer.StrRaw, lexer.StrRawTriple:
		p.next()
		return p.strLit(t)
	case lexer.True, lexer.False:
		p.next()
		return &ast.Lit{Pos: t.Pos, Value: t.Kind == lexer.True}
	case lexer.Null:
		p.next()
		return &ast.Lit{Pos: t.Pos}
	case lexer.Ident:
		p.next()
		if p.is(lexer.LParen) {
			return p.step(t)
		}
		if t.Text == "when" && p.is(lexer.LBrace) {
			return p.whenBlock(t)
		}
		return &ast.Ref{Pos: t.Pos, Name: t.Text}
	case lexer.LParen:
		p.next()
		p.skipNewlines()
		x := p.expr()
		p.skipNewlines()
		p.expect(lexer.RParen, "close the parenthesis with )")
		return x
	case lexer.Minus:
		return p.negative()
	case lexer.Or: // or(...) is also a step
		p.next()
		if p.is(lexer.LParen) {
			t.Text = "or"
			return p.step(t)
		}
	case lexer.LBrack:
		return p.list()
	case lexer.LBrace:
		return p.record()
	case lexer.Not:
		p.fail(t.Pos, "'not' cannot be used here", "wrap it in parentheses, as in a == (not b)")
	case lexer.Arrow:
		p.fail(t.Pos, "unexpected '=>'", lambdaFix)
	}
	p.fail(t.Pos, "expected a value, found "+describe(t),
		"write a step, a name, a list [..] or a record {..}")
	return nil
}

func (p *parser) duration(t lexer.Token) time.Duration {
	units := map[string]time.Duration{"ms": time.Millisecond, "s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}
	i := len(t.Text)
	for t.Text[i-1] < '0' || t.Text[i-1] > '9' {
		i--
	}
	n, err := strconv.ParseInt(t.Text[:i], 10, 64)
	u := units[t.Text[i:]]
	if err != nil || n > int64(math.MaxInt64/u) {
		p.fail(t.Pos, "duration "+t.Text+" is too large", "use a smaller duration, for example 30d")
	}
	return time.Duration(n) * u
}

func (p *parser) list() ast.Expr {
	l := &ast.List{Pos: p.next().Pos}
	for {
		p.skipNewlines()
		if p.accept(lexer.RBrack) {
			return l
		}
		l.Items = append(l.Items, p.expr())
		p.skipNewlines()
		if p.is(lexer.Arrow) {
			p.fail(p.peek().Pos, "unexpected '=>'", lambdaFix)
		}
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrack) {
			p.fail(p.peek().Pos, "expected ',' or ']' in the list, found "+describe(p.peek()), "separate items with commas and close the list with ]")
		}
	}
}

// record parses {k: v}. The lexer keeps newlines inside braces, so they are skipped here.
func (p *parser) record() *ast.Record {
	r := &ast.Record{Pos: p.next().Pos}
	seen := map[string]bool{}
	for {
		p.skipNewlines()
		if p.accept(lexer.RBrace) {
			return r
		}
		kt := p.peek()
		var key string
		switch {
		case isWord(kt):
			key = kt.Text
			p.next()
		case isStr(kt.Kind):
			p.next()
			key = p.plainStr(kt)
		default:
			p.fail(kt.Pos, "expected a field name in the record, found "+describe(kt),
				`write fields as name: value, as in {name: "Ada", age: 36}`)
		}
		if seen[key] {
			p.fail(kt.Pos, "the record has '"+key+"' twice", "keep one of them")
		}
		seen[key] = true
		if !p.acceptAfterNewlines(lexer.Colon) {
			p.fail(p.peek().Pos, "expected ':' and a value after '"+key+"'", "write "+key+": "+key)
		}
		p.skipNewlines()
		r.Keys = append(r.Keys, key)
		r.Values = append(r.Values, p.expr())
		sawNL := p.skipNewlines()
		if p.is(lexer.Arrow) {
			p.fail(p.peek().Pos, "unexpected '=>'", lambdaFix)
		}
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrace) && !sawNL {
			p.fail(p.peek().Pos, "expected ',' or '}' in the record, found "+describe(p.peek()), "separate fields with commas and close the record with }")
		}
	}
}

// ---- strings ----

const interpFix = `name the value with .as(...) first, or write \{ for a literal brace`

// strLit decodes the raw body of a Str, StrTriple, StrRaw or StrRawTriple token.
func (p *parser) strLit(t lexer.Token) *ast.Str {
	lit := &ast.Str{Pos: t.Pos}
	if t.Kind == lexer.StrRaw || t.Kind == lexer.StrRawTriple {
		if t.Text != "" {
			lit.Parts = []ast.StrPart{{Text: t.Text}}
		}
		return lit
	}
	line, col := t.Pos.Line, t.Pos.Col+1
	if t.Kind == lexer.StrTriple {
		col += 2
	}
	adv := func(b byte) { // columns count characters, as in the lexer
		if b == '\n' {
			line, col = line+1, 1
		} else if b&0xC0 != 0x80 {
			col++
		}
	}
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			lit.Parts = append(lit.Parts, ast.StrPart{Text: text.String()})
			text.Reset()
		}
	}
	body := t.Text
	for i := 0; i < len(body); {
		switch c := body[i]; c {
		case '\\': // the lexer has checked the escape
			text.WriteByte(map[byte]byte{'n': '\n', 't': '\t', '"': '"', '\\': '\\', '{': '{'}[body[i+1]])
			adv(c)
			adv(body[i+1])
			i += 2
		case '{':
			end := i + strings.IndexByte(body[i:], '}') // the lexer found it
			flush()
			adv('{')
			lit.Parts = append(lit.Parts, ast.StrPart{X: p.interp(body[i+1:end], errs.Pos{File: p.file, Line: line, Col: col})})
			for j := i + 1; j <= end; j++ {
				adv(body[j])
			}
			i = end + 1
		default:
			text.WriteByte(c)
			adv(c)
			i++
		}
	}
	flush()
	return lit
}

// interp parses the text of a {...} part: a pure expression referencing at least one value.
func (p *parser) interp(src string, at errs.Pos) ast.Expr {
	bad := func() {
		p.fail(at, "{"+src+"} is not a pure expression", interpFix)
	}
	toks, err := lexer.Lex(p.file, []byte(src))
	if err != nil || len(toks) == 0 || toks[0].Kind == lexer.EOF {
		bad()
	}
	for i := range toks {
		toks[i].Pos.Line, toks[i].Pos.Col = at.Line, at.Col+toks[i].Pos.Col-1
	}
	sub := &parser{file: p.file, toks: toks, depth: p.depth}
	var x ast.Expr
	if sub.run(func() { sub.skipNewlines(); x = sub.expr(); sub.skipNewlines(); sub.expectEOF() }) != nil || x == nil {
		bad()
	}
	hasRef := false
	impure := false
	ast.Walk(x, func(n ast.Expr) {
		switch n := n.(type) {
		case *ast.Ref:
			hasRef = true
		case *ast.Step:
			if n.Field {
				return
			}
			spec, builtin := steps.Lookup(n.Name)
			if !builtin || spec.Kind != steps.Pure || len(n.Opts) > 0 {
				impure = true
			}
		}
	})
	if !hasRef || impure {
		bad()
	}
	return x
}
