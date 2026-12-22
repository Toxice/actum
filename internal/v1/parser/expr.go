package parser

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/lexer"
)

// binLevels are the binary operators, loosest first. `not` sits between `and` and the comparisons.
var binLevels = [][]lexer.Kind{
	{lexer.QQ},
	{lexer.Or},
	{lexer.And},
	{lexer.Eq, lexer.Neq, lexer.Lt, lexer.Le, lexer.Gt, lexer.Ge},
	{lexer.Plus, lexer.Minus},
	{lexer.Star, lexer.Slash, lexer.Percent},
}

const notLevel = 3

// expr parses an expression; |> is the loosest operator (spec 5.6).
func (p *parser) expr() ast.Expr {
	p.enter(p.peek().Pos)
	defer p.leave()
	l := p.binary(0)
	for p.is(lexer.PipeGt) {
		p.next()
		r := p.binary(0)
		call, ok := r.(*ast.Call)
		if !ok {
			p.fail(r.P(), "the right side of |> must be a call",
				"write x |> f() or x |> f(arg); to combine a pipe with other operators wrap it in parentheses: (x |> f()) ?? 1")
		}
		l = &ast.Pipe{Pos: l.P(), L: l, R: call}
	}
	return l
}

func (p *parser) binary(lv int) ast.Expr {
	if lv == len(binLevels) {
		return p.unary()
	}
	if lv == notLevel && p.is(lexer.Not) {
		pos := p.next().Pos
		p.enter(pos)
		defer p.leave()
		return &ast.Unary{Pos: pos, Op: "not", X: p.binary(lv)}
	}
	l := p.binary(lv + 1)
	for slices.Contains(binLevels[lv], p.peek().Kind) {
		op := p.next()
		l = &ast.Binary{Pos: l.P(), Op: op.Text, L: l, R: p.binary(lv + 1)}
	}
	return l
}

func (p *parser) unary() ast.Expr {
	if !p.is(lexer.Minus) {
		return p.postfix()
	}
	pos := p.next().Pos
	p.enter(pos)
	defer p.leave()
	switch x := p.unary().(type) {
	case *ast.IntLit: // -3 is a literal
		return &ast.IntLit{Pos: pos, Val: -x.Val}
	case *ast.FloatLit:
		return &ast.FloatLit{Pos: pos, Val: -x.Val}
	default:
		return &ast.Unary{Pos: pos, Op: "-", X: x}
	}
}

func (p *parser) postfix() ast.Expr {
	x := p.primary()
	for {
		switch t := p.peek(); t.Kind {
		case lexer.Dot, lexer.QDot:
			p.next()
			name := p.word("a field name after '"+t.Text+"'", "write a name, as in user.name")
			x = &ast.Field{Pos: x.P(), X: x, Name: name.Text, NullSafe: t.Kind == lexer.QDot}
		case lexer.LBrack:
			p.next()
			i := p.expr()
			p.expect(lexer.RBrack, "close the index with ]")
			x = &ast.Index{Pos: x.P(), X: x, I: i}
		case lexer.LParen:
			p.next()
			args, named := p.callArgs()
			x = &ast.Call{Pos: x.P(), Fn: x, Args: args, Named: named}
		case lexer.As:
			p.next()
			x = &ast.As{Pos: x.P(), X: x, T: p.typeExpr()}
		default:
			return x
		}
	}
}

// callArgs parses the arguments after '(' up to and including ')'.
func (p *parser) callArgs() ([]ast.Expr, []ast.NamedArg) {
	var args []ast.Expr
	var named []ast.NamedArg
	for {
		p.skipNewlines()
		if p.accept(lexer.RParen) {
			return args, named
		}
		if t := p.peek(); isWord(t) && p.peekAt(1).Kind == lexer.Colon {
			p.next()
			p.next()
			var v ast.Expr
			if t.Kind == lexer.As { // `as:` takes a type, as in llm.ask(p, as: list<Row>)
				v = &ast.TypeArg{Pos: p.peek().Pos, T: p.typeExpr()}
			} else {
				v = p.expr()
			}
			named = append(named, ast.NamedArg{Pos: t.Pos, Name: t.Text, Value: v})
		} else {
			if len(named) > 0 {
				p.fail(t.Pos, "a positional argument cannot follow a named one", "put the positional arguments first, then name: value arguments")
			}
			args = append(args, p.expr())
		}
		p.skipNewlines()
		if !p.accept(lexer.Comma) && !p.is(lexer.RParen) {
			p.fail(p.peek().Pos, "expected ',' or ')' in the arguments, found "+describe(p.peek()),
				"separate arguments with commas and close the call with )")
		}
	}
}

func (p *parser) primary() ast.Expr {
	t := p.peek()
	switch t.Kind {
	case lexer.Int:
		p.next()
		v, err := strconv.ParseInt(t.Text, 10, 64)
		if err != nil {
			p.fail(t.Pos, "integer "+t.Text+" is too large", "integers are 64-bit, at most 9223372036854775807; for a larger number use a float with a decimal point, as in 1e19 written 10000000000000000000.0")
		}
		return &ast.IntLit{Pos: t.Pos, Val: v}
	case lexer.Float:
		p.next()
		v, _ := strconv.ParseFloat(t.Text, 64)
		return &ast.FloatLit{Pos: t.Pos, Val: v}
	case lexer.Duration:
		p.next()
		return &ast.DurationLit{Pos: t.Pos, D: p.duration(t)}
	case lexer.Str, lexer.StrTriple:
		p.next()
		return p.strLit(t)
	case lexer.True, lexer.False:
		p.next()
		return &ast.BoolLit{Pos: t.Pos, Val: t.Kind == lexer.True}
	case lexer.Null:
		p.next()
		return &ast.NullLit{Pos: t.Pos}
	case lexer.Ident:
		p.next()
		return &ast.Ident{Pos: t.Pos, Name: t.Text}
	case lexer.LParen:
		if p.isLambda() {
			return p.lambda()
		}
		p.next()
		x := p.expr()
		p.expect(lexer.RParen, "close the parenthesis with )")
		return x
	case lexer.LBrack:
		return p.listLit()
	case lexer.LBrace:
		return p.recordLit()
	case lexer.Not:
		p.fail(t.Pos, "'not' cannot be used here", "wrap it in parentheses, as in a == (not b)")
	}
	p.fail(t.Pos, "expected a value, found "+describe(t),
		"write a value, a name, a list [..], a record {..} or a call f(..)")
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

// isLambda reports whether the '(' at the cursor opens a lambda parameter list: its matching ')' is followed by '=>'.
func (p *parser) isLambda() bool {
	depth := 0
	for j := p.i; j < len(p.toks); j++ {
		switch p.toks[j].Kind {
		case lexer.LParen, lexer.LBrack, lexer.LBrace:
			depth++
		case lexer.RParen, lexer.RBrack, lexer.RBrace:
			if depth--; depth == 0 {
				return j+1 < len(p.toks) && p.toks[j+1].Kind == lexer.FatArrow
			}
		case lexer.EOF:
			return false
		}
	}
	return false
}

func (p *parser) lambda() ast.Expr {
	lam := &ast.Lambda{Pos: p.next().Pos}
	for !p.accept(lexer.RParen) {
		name := p.ident("a parameter name", "lambda parameters are plain names, as in (x) => x + 1")
		lam.Params = append(lam.Params, ast.Param{Pos: name.Pos, Name: name.Text})
		if !p.accept(lexer.Comma) && !p.is(lexer.RParen) {
			p.fail(p.peek().Pos, "expected ',' or ')' in the parameters, found "+describe(p.peek()), "separate parameters with commas, as in (a, b) => a + b")
		}
	}
	p.expect(lexer.FatArrow, "write => after the parameters")
	if p.is(lexer.LBrace) {
		lam.Block = p.block()
	} else {
		lam.Body = p.expr()
	}
	return lam
}

func (p *parser) listLit() ast.Expr {
	l := &ast.ListLit{Pos: p.next().Pos}
	for {
		p.skipNewlines()
		if p.accept(lexer.RBrack) {
			return l
		}
		l.Items = append(l.Items, p.expr())
		p.skipNewlines()
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrack) {
			p.fail(p.peek().Pos, "expected ',' or ']' in the list, found "+describe(p.peek()), "separate items with commas and close the list with ]")
		}
	}
}

// recordLit parses {k: v, name}. The lexer keeps newlines inside braces, so they are skipped here.
func (p *parser) recordLit() ast.Expr {
	r := &ast.RecordLit{Pos: p.next().Pos}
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
		case kt.Kind == lexer.Str:
			p.next()
			key = p.plainStr(kt)
		default:
			p.fail(kt.Pos, "expected a field name in the record, found "+describe(kt),
				`write fields as name: value, as in {name: "Ada", age: 36}`)
		}
		f := ast.RecordField{Pos: kt.Pos, Key: key}
		p.skipNewlinesBefore(lexer.Colon)
		if p.accept(lexer.Colon) {
			p.skipNewlines()
			f.Value = p.expr()
		} else if kt.Kind == lexer.Ident {
			f.Value = &ast.Ident{Pos: kt.Pos, Name: key} // shorthand {title}
		} else {
			p.fail(kt.Pos, "expected ':' and a value after '"+key+"'", "write "+key+": value; shorthand {name} works only for variable names")
		}
		r.Fields = append(r.Fields, f)
		sawNL := p.skipNewlines()
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrace) && !sawNL {
			p.fail(p.peek().Pos, "expected ',' or '}' in the record, found "+describe(p.peek()), "separate fields with commas and close the record with }")
		}
	}
}

// ---- strings ----

// cursor follows a source position byte by byte, as the lexer does (columns count characters).
type cursor struct{ line, col int }

func (c *cursor) adv(b byte) {
	if b == '\n' {
		c.line++
		c.col = 1
	} else if b&0xC0 != 0x80 {
		c.col++
	}
}

// strLit decodes the raw body of a Str or StrTriple token: escapes, and {expr} parts parsed as expressions.
func (p *parser) strLit(t lexer.Token) *ast.StrLit {
	lit := &ast.StrLit{Pos: t.Pos}
	quote := 1
	if t.Kind == lexer.StrTriple {
		quote = 3
	}
	cur := cursor{t.Pos.Line, t.Pos.Col + quote}
	body := t.Text
	var text strings.Builder
	textPos := errs.Pos{}
	flush := func() {
		if text.Len() > 0 {
			lit.Parts = append(lit.Parts, &ast.StrText{Pos: textPos, Text: text.String()})
			text.Reset()
		}
	}
	here := func() errs.Pos { return errs.Pos{File: p.file, Line: cur.line, Col: cur.col} }
	for i := 0; i < len(body); {
		c := body[i]
		if text.Len() == 0 && c != '{' {
			textPos = here()
		}
		switch c {
		case '\\':
			// the lexer has checked the escape
			text.WriteByte(map[byte]byte{'n': '\n', 't': '\t', '"': '"', '\\': '\\', '{': '{'}[body[i+1]])
			cur.adv(c)
			cur.adv(body[i+1])
			i += 2
		case '{':
			end := interpEnd(body, i)
			if end < 0 {
				p.fail(t.Pos, "unterminated string", `close every { in the string with }, or write \{ for a literal brace`)
			}
			flush()
			cur.adv('{')
			src := body[i+1 : end-1]
			if strings.TrimSpace(src) == "" {
				p.fail(here(), "empty {} in a string", `put an expression inside the braces, as in "{name}", or write \{ for a literal brace`)
			}
			lit.Parts = append(lit.Parts, p.subExpr(src, here()))
			for j := i + 1; j < end; j++ {
				cur.adv(body[j])
			}
			i = end
		default:
			text.WriteByte(c)
			cur.adv(c)
			i++
		}
	}
	flush()
	return lit
}

// subExpr parses the text of an interpolation. It is padded so that positions match the file.
func (p *parser) subExpr(src string, at errs.Pos) ast.Expr {
	padded := strings.Repeat("\n", at.Line-1) + strings.Repeat(" ", at.Col-1) + src
	sub, err := newParser(p.file, padded)
	if err != nil {
		panic(bail{err})
	}
	sub.depth = p.depth
	sub.skipNewlines()
	x := sub.expr()
	sub.skipNewlines()
	sub.expectEOF()
	return x
}

// interpEnd returns the index just past the } that closes the { at s[i], or -1.
func interpEnd(s string, i int) int {
	depth := 0
	for i < len(s) {
		switch s[i] {
		case '{':
			depth++
			i++
		case '}':
			depth--
			i++
			if depth == 0 {
				return i
			}
		case '"':
			if i = strEnd(s, i); i < 0 {
				return -1
			}
		default:
			i++
		}
	}
	return -1
}

// strEnd returns the index just past the string that starts with the quote at s[i], or -1.
func strEnd(s string, i int) int {
	triple := strings.HasPrefix(s[i:], `"""`)
	if triple {
		i += 3
	} else {
		i++
	}
	for i < len(s) {
		switch s[i] {
		case '\\':
			i += 2
		case '"':
			if !triple {
				return i + 1
			}
			if strings.HasPrefix(s[i:], `"""`) {
				return i + 3
			}
			i++
		case '{':
			if i = interpEnd(s, i); i < 0 {
				return -1
			}
		default:
			i++
		}
	}
	return -1
}
