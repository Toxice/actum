// Package parser turns Ostio source into the syntax tree (design 5.3).
// It is recursive descent; errors unwind with a panic that the entry points recover.
package parser

import (
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/lexer"
)

type bail struct{ err *errs.Error }

type parser struct {
	file  string
	toks  []lexer.Token
	i     int
	depth int      // how deeply expressions and types nest right now
	lines []string // the source, for test-line text; nil for a lone chain
}

// maxNesting stops source such as [[[[...]]]] from overflowing the Go stack, which cannot be recovered.
const maxNesting = 200

// enter counts one more level of nesting; the caller defers p.leave().
func (p *parser) enter(pos errs.Pos) {
	if p.depth++; p.depth > maxNesting {
		p.fail(pos, "this is nested more than "+strconv.Itoa(maxNesting)+" levels deep",
			"flatten it: name inner parts with .as(...), or move them into a script")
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

// acceptAfterNewlines takes k even when it starts a later line; otherwise the newlines stay.
func (p *parser) acceptAfterNewlines(k lexer.Kind) bool {
	j := 0
	for p.peekAt(j).Kind == lexer.Newline {
		j++
	}
	if p.peekAt(j).Kind != k {
		return false
	}
	p.i += j + 1
	return true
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

const lambdaFix = "there are no lambdas: write a chain that starts with a step, as in map(when(_.id == 1, x))"

func (p *parser) expect(k lexer.Kind, fix string) lexer.Token {
	t := p.peek()
	if t.Kind != k {
		if t.Kind == lexer.Arrow {
			p.fail(t.Pos, "unexpected '=>'", lambdaFix)
		}
		p.fail(t.Pos, "expected "+k.String()+", found "+describe(t), fix)
	}
	return p.next()
}

func (p *parser) expectEOF() {
	if t := p.peek(); t.Kind != lexer.EOF {
		if t.Kind == lexer.Arrow {
			p.fail(t.Pos, "unexpected '=>'", lambdaFix)
		}
		p.fail(t.Pos, "unexpected "+describe(t), "remove it, or join it to the chain before it with a dot")
	}
}

// isWord reports whether t can be used as a field, key or step name: an identifier or a keyword.
func isWord(t lexer.Token) bool {
	return t.Kind == lexer.Ident || (t.Kind >= lexer.And && t.Kind <= lexer.Null)
}

func (p *parser) word(what, fix string) lexer.Token {
	t := p.peek()
	if !isWord(t) {
		p.fail(t.Pos, "expected "+what+", found "+describe(t), fix)
	}
	return p.next()
}

// isStr reports whether k is a single-line string token (regular or raw).
func isStr(k lexer.Kind) bool { return k == lexer.Str || k == lexer.StrRaw }

// isAnyStr reports whether k is any string token (single-line or triple-quoted, regular or raw).
func isAnyStr(k lexer.Kind) bool {
	return k == lexer.Str || k == lexer.StrTriple || k == lexer.StrRaw || k == lexer.StrRawTriple
}

// plainStr decodes a string token that may not hold {ref} parts (keys, descriptions).
func (p *parser) plainStr(t lexer.Token) string {
	var sb strings.Builder
	for _, part := range p.strLit(t).Parts {
		if part.X != nil {
			p.fail(part.X.P(), "this text cannot contain {...}", `write \{ for a literal brace`)
		}
		sb.WriteString(part.Text)
	}
	return sb.String()
}
