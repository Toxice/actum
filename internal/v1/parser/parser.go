// Package parser turns Actum source into the syntax tree (spec section 5).
// It is recursive descent; errors unwind with a panic that the entry points recover.
package parser

import (
	"strings"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/lexer"
)

type bail struct{ err *errs.Error }

type parser struct {
	file string
	toks []lexer.Token
	i    int

	inTest bool // inside a test body, where mock lines are allowed
	depth  int  // how deeply expressions, blocks and types nest right now
}

// maxNesting stops source such as [[[[...]]]] from overflowing the Go stack, which cannot be recovered.
const maxNesting = 500

// enter counts one more level of nesting; the caller defers p.leave().
func (p *parser) enter(pos errs.Pos) {
	if p.depth++; p.depth > maxNesting {
		p.fail(pos, "this is nested more than 500 levels deep", "flatten it: give inner parts a name with let, or split the value into smaller pieces")
	}
}

func (p *parser) leave() { p.depth-- }

func newParser(file, src string) (*parser, *errs.Error) {
	toks, err := lexer.Lex(file, []byte(src))
	if err != nil {
		return nil, err
	}
	return &parser{file: file, toks: toks}, nil
}

// run calls f and turns a parse bail-out into an error.
func (p *parser) run(f func()) (err *errs.Error) {
	defer func() {
		if r := recover(); r != nil {
			b, ok := r.(bail)
			if !ok {
				panic(r)
			}
			err = b.err
		}
	}()
	f()
	return nil
}

// ParseExpr parses src as one expression.
func ParseExpr(file, src string) (ast.Expr, *errs.Error) {
	p, err := newParser(file, src)
	if err != nil {
		return nil, err
	}
	var x ast.Expr
	err = p.run(func() {
		p.skipNewlines()
		x = p.expr()
		p.skipNewlines()
		p.expectEOF()
	})
	if err != nil {
		return nil, err
	}
	return x, nil
}

// ParseBlockBody parses src as the statements of a block, without the braces.
func ParseBlockBody(file, src string) (*ast.Block, *errs.Error) {
	p, err := newParser(file, src)
	if err != nil {
		return nil, err
	}
	var b *ast.Block
	err = p.run(func() {
		b = &ast.Block{Pos: p.peek().Pos}
		p.stmtsUntil(lexer.EOF, b)
		p.expectEOF()
	})
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (p *parser) peek() lexer.Token { return p.toks[p.i] }

func (p *parser) peekAt(n int) lexer.Token {
	if p.i+n >= len(p.toks) {
		return p.toks[len(p.toks)-1] // EOF
	}
	return p.toks[p.i+n]
}

func (p *parser) next() lexer.Token {
	t := p.toks[p.i]
	if t.Kind != lexer.EOF {
		p.i++
	}
	return t
}

func (p *parser) is(k lexer.Kind) bool { return p.toks[p.i].Kind == k }

func (p *parser) accept(k lexer.Kind) bool {
	if p.is(k) {
		p.next()
		return true
	}
	return false
}

// skipNewlines reports whether it skipped any.
func (p *parser) skipNewlines() bool {
	any := false
	for p.is(lexer.Newline) {
		p.next()
		any = true
	}
	return any
}

func (p *parser) fail(pos errs.Pos, msg, fix string) {
	panic(bail{errs.At(pos, "parse_error", msg, fix)})
}

// describe names a token for "found X" in an error message.
func describe(t lexer.Token) string {
	switch t.Kind {
	case lexer.Ident, lexer.Int, lexer.Float, lexer.Duration:
		return "'" + t.Text + "'"
	case lexer.Newline:
		return "the end of the line"
	}
	return t.Kind.String()
}

func (p *parser) expect(k lexer.Kind, fix string) lexer.Token {
	t := p.peek()
	if t.Kind != k {
		p.fail(t.Pos, "expected "+k.String()+", found "+describe(t), fix)
	}
	return p.next()
}

func (p *parser) expectEOF() {
	if t := p.peek(); t.Kind != lexer.EOF {
		p.fail(t.Pos, "unexpected "+describe(t), "remove it, or put it on its own line if it starts a new statement")
	}
}

// isWord reports whether t can be used as a field or key name: an identifier or a keyword.
func isWord(t lexer.Token) bool {
	return t.Kind == lexer.Ident || (t.Kind >= lexer.Server && t.Kind <= lexer.Null)
}

func (p *parser) word(what, fix string) lexer.Token {
	t := p.peek()
	if !isWord(t) {
		p.fail(t.Pos, "expected "+what+", found "+describe(t), fix)
	}
	return p.next()
}

func (p *parser) ident(what, fix string) lexer.Token {
	t := p.peek()
	if t.Kind != lexer.Ident {
		p.fail(t.Pos, "expected "+what+", found "+describe(t), fix)
	}
	return p.next()
}

// plainStr decodes a string token that may not hold {expr} parts (keys, descriptions).
func (p *parser) plainStr(t lexer.Token) string {
	s := p.strLit(t)
	var sb strings.Builder
	for _, part := range s.Parts {
		txt, ok := part.(*ast.StrText)
		if !ok {
			p.fail(part.P(), "this text cannot contain {expr}", `write \{ for a literal brace`)
		}
		sb.WriteString(txt.Text)
	}
	return sb.String()
}

// skipNewlinesBefore skips newlines only when the next real token is k, so `{a\n: 1}` works but `{a\n b}` still ends a shorthand field.
func (p *parser) skipNewlinesBefore(k lexer.Kind) {
	j := 0
	for p.peekAt(j).Kind == lexer.Newline {
		j++
	}
	if p.peekAt(j).Kind == k {
		p.i += j
	}
}
