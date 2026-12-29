package lexer

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/errs"
)

type lexer struct {
	file      string
	src       []byte
	i         int
	line, col int
	toks      []Token
	open      []byte // stack of ( [ { still open
}

func (l *lexer) last() Kind {
	if len(l.toks) == 0 {
		return Illegal
	}
	return l.toks[len(l.toks)-1].Kind
}

// Lex splits src into tokens. CRLF and LF sources give the same tokens.
// Str and StrTriple tokens keep the raw body between the quotes: escapes and
// {ref} parts are left for the parser to decode.
func Lex(file string, src []byte) ([]Token, *errs.Error) {
	src = bytes.TrimPrefix(src, []byte("\xEF\xBB\xBF")) // UTF-8 BOM, written by Windows PowerShell
	l := &lexer{file: file, src: bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n")), line: 1, col: 1}
	if err := l.run(); err != nil {
		return nil, err
	}
	return l.toks, nil
}

func (l *lexer) pos() errs.Pos { return errs.Pos{File: l.file, Line: l.line, Col: l.col} }

func (l *lexer) at(n int) byte {
	if l.i+n < len(l.src) {
		return l.src[l.i+n]
	}
	return 0
}

// adv consumes one byte. Col counts characters: UTF-8 continuation bytes do not count.
func (l *lexer) adv() {
	b := l.src[l.i]
	l.i++
	if b == '\n' {
		l.line++
		l.col = 1
	} else if b&0xC0 != 0x80 {
		l.col++
	}
}

func (l *lexer) emit(k Kind, text string, p errs.Pos) {
	l.toks = append(l.toks, Token{Kind: k, Text: text, Pos: p})
}

func (l *lexer) errf(p errs.Pos, msg, fix string) *errs.Error {
	return errs.At(p, "parse_error", msg, fix)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isLetter(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// newline emits one Newline per run of blank lines; inside ( and [ there are none.
func (l *lexer) newline() {
	if k := l.last(); k == Illegal || k == Newline {
		return
	}
	if n := len(l.open); n > 0 && l.open[n-1] != '{' {
		return
	}
	l.emit(Newline, "\n", l.pos())
}

func (l *lexer) run() *errs.Error {
	for l.i < len(l.src) {
		c := l.src[l.i]
		var err *errs.Error
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.adv()
		case c == '\n':
			l.newline()
			l.adv()
		case c == '/' && l.at(1) == '/':
			for l.i < len(l.src) && l.src[l.i] != '\n' {
				l.adv()
			}
		case c == 'r' && l.at(1) == '"':
			err = l.rawStr()
		case isLetter(c):
			p, start := l.pos(), l.i
			for l.i < len(l.src) && (isLetter(l.src[l.i]) || isDigit(l.src[l.i])) {
				l.adv()
			}
			word := string(l.src[start:l.i])
			if k, ok := keywords[word]; ok {
				l.emit(k, word, p)
			} else {
				l.emit(Ident, word, p)
			}
		case isDigit(c):
			err = l.number()
		case c == '"':
			err = l.str()
		default:
			err = l.punct(c)
		}
		if err != nil {
			return err
		}
	}
	l.newline()
	l.emit(EOF, "", l.pos())
	return nil
}

func (l *lexer) digits() {
	for l.i < len(l.src) && (isDigit(l.src[l.i]) || l.src[l.i] == '_') {
		l.adv()
	}
}

func (l *lexer) number() *errs.Error {
	p, start := l.pos(), l.i
	afterDot := l.last() == Dot // _.0.1 is two path parts, not the float 0.1
	l.digits()
	kind := Int
	if !afterDot && l.at(0) == '.' && isDigit(l.at(1)) {
		l.adv()
		l.digits()
		kind = Float
	}
	raw := string(l.src[start:l.i])
	if strings.HasSuffix(raw, "_") || strings.Contains(raw, "__") {
		return l.errf(p, "malformed number "+raw, "put digits on both sides of each _, as in 1_000")
	}
	text := strings.ReplaceAll(raw, "_", "")
	if isLetter(l.at(0)) {
		ustart := l.i
		for l.i < len(l.src) && (isLetter(l.src[l.i]) || isDigit(l.src[l.i])) {
			l.adv()
		}
		unit := string(l.src[ustart:l.i])
		switch unit {
		case "ms", "s", "m", "h", "d":
			if kind == Int {
				l.emit(Duration, text+unit, p)
				return nil
			}
		}
		return l.errf(p, "malformed number "+raw+unit,
			"durations are a whole number plus ms, s, m, h or d, as in 500ms or 5m")
	}
	l.emit(kind, text, p)
	return nil
}

func (l *lexer) str() *errs.Error {
	p := l.pos()
	triple := l.at(1) == '"' && l.at(2) == '"'
	n := 1
	if triple {
		n = 3
	}
	for i := 0; i < n; i++ {
		l.adv()
	}
	start := l.i
	if err := l.strBody(triple, p); err != nil {
		return err
	}
	end := l.i - n // strBody consumed the closing quotes
	if triple {
		l.emit(StrTriple, string(l.src[start:end]), p)
	} else {
		l.emit(Str, string(l.src[start:end]), p)
	}
	return nil
}

// strBody consumes up to and including the closing quote(s). start is where the string began.
func (l *lexer) strBody(triple bool, start errs.Pos) *errs.Error {
	unterminated := func() *errs.Error {
		return l.errf(start, "unterminated string",
			`close the string with a matching ", use \" for a quote inside it, or use """ for text over several lines`)
	}
	for l.i < len(l.src) {
		switch c := l.src[l.i]; c {
		case '\\':
			ep := l.pos()
			l.adv()
			if l.i >= len(l.src) {
				return unterminated()
			}
			switch l.src[l.i] {
			case 'n', 't', '"', '\\', '{':
				l.adv()
			default:
				return l.errf(ep, `unknown escape \`+string(l.src[l.i]),
					`the escapes are \n \t \" \\ and \{ (write \{ for a literal brace)`)
			}
		case '"':
			if !triple {
				l.adv()
				return nil
			}
			if l.at(1) == '"' && l.at(2) == '"' {
				l.adv()
				l.adv()
				l.adv()
				return nil
			}
			l.adv()
		case '\n':
			if !triple {
				return unterminated()
			}
			l.adv()
		case '{':
			if err := l.interp(); err != nil {
				return err
			}
		default:
			l.adv()
		}
	}
	return unterminated()
}

func (l *lexer) rawStr() *errs.Error {
	p := l.pos()
	triple := l.at(1) == '"' && l.at(2) == '"' && l.at(3) == '"'
	l.adv() // 'r'
	n := 1
	if triple {
		n = 3
	}
	for i := 0; i < n; i++ {
		l.adv()
	}
	start := l.i
	if err := l.rawStrBody(triple, p); err != nil {
		return err
	}
	end := l.i - n // rawStrBody consumed the closing quotes
	if triple {
		l.emit(StrRawTriple, string(l.src[start:end]), p)
	} else {
		l.emit(StrRaw, string(l.src[start:end]), p)
	}
	return nil
}

// rawStrBody consumes verbatim bytes up to and including the closing quote(s), with no escapes or interpolation.
func (l *lexer) rawStrBody(triple bool, start errs.Pos) *errs.Error {
	unterminated := func() *errs.Error {
		return l.errf(start, "unterminated string",
			`close the raw string with a matching ", or use r""" for text over several lines or containing quotes`)
	}
	for l.i < len(l.src) {
		switch l.src[l.i] {
		case '"':
			if !triple {
				l.adv()
				return nil
			}
			if l.at(1) == '"' && l.at(2) == '"' {
				l.adv()
				l.adv()
				l.adv()
				return nil
			}
			l.adv()
		case '\n':
			if !triple {
				return unterminated()
			}
			l.adv()
		default:
			l.adv()
		}
	}
	return unterminated()
}

// interp consumes a {ref} part. It ends at the next } and holds no quote or newline, so strings never nest.
func (l *lexer) interp() *errs.Error {
	p := l.pos()
	for ; l.i < len(l.src); l.adv() {
		switch l.src[l.i] {
		case '}':
			l.adv()
			return nil
		case '"', '\n':
			return l.errf(p, "a {...} part of a string cannot hold a quote or a new line",
				`name the value with .as(...) first, or write \{ for a literal brace`)
		}
	}
	return l.errf(p, "unterminated string", `close every { in the string with }, or write \{ for a literal brace`)
}

var twoChar = map[string]Kind{"==": Eq, "!=": Neq, "<=": Le, ">=": Ge, "=>": Arrow}

// gone holds v1 operators, so their error says what replaced them.
var gone = map[string]string{
	"??": "use .or(value) to replace a null, as in name.or(\"x\")",
	"?.": "use .get(\"a.b\"), which is null-safe",
	"->": "write output = Type or an output { } block",
	"|>": "there is no pipe: add the next step with a dot",
}

var oneChar = map[byte]Kind{
	'(': LParen, ')': RParen, '[': LBrack, ']': RBrack, '{': LBrace, '}': RBrace,
	',': Comma, '.': Dot, ':': Colon, '=': Assign, '<': Lt, '>': Gt, '+': Plus,
	'-': Minus, '*': Star, '/': Slash, '%': Percent, '?': Question, '|': Bar,
}

func (l *lexer) punct(c byte) *errs.Error {
	p := l.pos()
	if l.i+1 < len(l.src) {
		if fix, ok := gone[string(l.src[l.i:l.i+2])]; ok {
			return l.errf(p, "unexpected '"+string(l.src[l.i:l.i+2])+"'", fix)
		}
		if k, ok := twoChar[string(l.src[l.i:l.i+2])]; ok {
			l.emit(k, string(l.src[l.i:l.i+2]), p)
			l.adv()
			l.adv()
			return nil
		}
	}
	k, ok := oneChar[c]
	if !ok {
		if c == '!' {
			return l.errf(p, "unexpected '!'", "write 'not x' instead of '!x'; '!=' is the not-equal operator")
		}
		ch := string(c)
		if c >= 0x80 {
			r, _ := utf8.DecodeRune(l.src[l.i:])
			ch = string(r)
		}
		return l.errf(p, "unexpected character "+ch, "remove it; outside strings and comments only ASCII letters, digits and operators are allowed")
	}
	switch k {
	case LParen, LBrack, LBrace:
		l.open = append(l.open, c)
	case RParen, RBrack, RBrace:
		if n := len(l.open); n > 0 {
			l.open = l.open[:n-1]
		}
	}
	l.emit(k, string(c), p)
	l.adv()
	return nil
}
