package ostiofile

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/errs"
)

type kind int

const (
	tEOF kind = iota
	tIdent
	tString
	tInt
	tPunct // one of { } [ ] = ,
)

type token struct {
	kind kind
	text string // the identifier, punctuation, digits, or the unescaped string
	pos  errs.Pos
}

// lexer turns Ostiofile text into tokens. It stops at the first bad character: what follows cannot be trusted.
type lexer struct {
	name      string
	src       string
	i         int
	line, col int
}

func lex(name string, src []byte) ([]token, *errs.Error) {
	if !utf8.Valid(src) {
		return nil, errs.At(errs.Pos{File: name, Line: 1, Col: 1}, "parse_error", "the Ostiofile is not UTF-8 text", "save it as UTF-8")
	}
	l := &lexer{name: name, src: strings.TrimPrefix(string(src), "\ufeff"), line: 1, col: 1}
	var out []token
	for {
		t, e := l.next()
		if e != nil {
			return nil, e
		}
		out = append(out, t)
		if t.kind == tEOF {
			return out, nil
		}
	}
}

func (l *lexer) pos() errs.Pos { return errs.Pos{File: l.name, Line: l.line, Col: l.col} }

func (l *lexer) peek() rune {
	if l.i >= len(l.src) {
		return -1
	}
	r, _ := utf8.DecodeRuneInString(l.src[l.i:])
	return r
}

func (l *lexer) advance() rune {
	r, n := utf8.DecodeRuneInString(l.src[l.i:])
	l.i += n
	if r == '\n' {
		l.line, l.col = l.line+1, 1
	} else {
		l.col++
	}
	return r
}

func (l *lexer) fail(pos errs.Pos, msg, fix string) *errs.Error {
	return errs.At(pos, "parse_error", msg, fix)
}

func isLetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' }
func isDigit(r rune) bool  { return r >= '0' && r <= '9' }

func (l *lexer) next() (token, *errs.Error) {
	for {
		r := l.peek()
		switch {
		case r == ' ' || r == '\t' || r == '\r' || r == '\n':
			l.advance()
		case r == '#' || r == '/' && strings.HasPrefix(l.src[l.i:], "//"):
			for l.peek() != '\n' && l.peek() != -1 {
				l.advance()
			}
		default:
			return l.token()
		}
	}
}

func (l *lexer) token() (token, *errs.Error) {
	pos := l.pos()
	r := l.peek()
	switch {
	case r == -1:
		return token{kind: tEOF, pos: pos}, nil
	case strings.ContainsRune("{}[]=,", r):
		l.advance()
		return token{kind: tPunct, text: string(r), pos: pos}, nil
	case isLetter(r):
		start := l.i
		for isLetter(l.peek()) || isDigit(l.peek()) {
			l.advance()
		}
		return token{kind: tIdent, text: l.src[start:l.i], pos: pos}, nil
	case isDigit(r):
		start := l.i
		for isDigit(l.peek()) {
			l.advance()
		}
		text := l.src[start:l.i]
		if _, err := strconv.Atoi(text); err != nil || len(text) > 9 {
			return token{}, l.fail(pos, "the number "+text+" is too large", "write a number below 1000000000")
		}
		return token{kind: tInt, text: text, pos: pos}, nil
	case r == '"':
		return l.str(pos)
	}
	fix := `remove it; an Ostiofile holds only names, "strings", whole numbers, lists [ ], blocks { } and = between them`
	if r == '-' {
		fix = "numbers in an Ostiofile are whole and positive; remove the -"
	}
	return token{}, l.fail(pos, "unexpected character "+strconv.QuoteRune(r), fix)
}

// str reads a double-quoted string. Its only escapes are \" \\ \n and \t, and it holds no raw control characters.
func (l *lexer) str(pos errs.Pos) (token, *errs.Error) {
	l.advance()
	var b strings.Builder
	for {
		at := l.pos()
		r := l.peek()
		switch {
		case r == -1:
			return token{}, l.fail(pos, "this string never ends", `close it with "`)
		case r == '"':
			l.advance()
			return token{kind: tString, text: b.String(), pos: pos}, nil
		case r == '\n':
			return token{}, l.fail(pos, "this string runs past the end of the line", `close it with " on the same line; write \n for a line break`)
		case r < 0x20 || r == 0x7f:
			return token{}, l.fail(at, "a string holds a control character", `remove it; write \t for a tab`)
		case r == '\\':
			l.advance()
			switch e := l.peek(); e {
			case '"', '\\':
				b.WriteRune(e)
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case -1:
				return token{}, l.fail(pos, "this string never ends", `close it with "`)
			default:
				return token{}, l.fail(at, "unknown escape \\"+string(e), `the only escapes are \" \\ \n and \t`)
			}
			l.advance()
		default:
			b.WriteRune(l.advance())
		}
	}
}
