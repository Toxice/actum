// Package lexer turns Ostio source into tokens (design 5.3).
package lexer

import "github.com/toxice/ostio-cli/internal/errs"

type Kind int

const (
	Illegal Kind = iota
	Ident
	Int
	Float
	Str          // "..." raw body, escapes and {ref} parts untouched
	StrTriple    // """...""" raw body
	StrRaw       // r"..." literal body, no escapes or {ref}
	StrRawTriple // r"""...""" literal body, no escapes or {ref}
	Duration     // text such as "500ms"
	Newline
	EOF

	// keywords: every other word is an Ident, and the parser decides by position
	And
	Or
	Not
	True
	False
	Null

	// punctuation
	LParen
	RParen
	LBrack
	RBrack
	LBrace
	RBrace
	Comma
	Dot
	Colon
	Assign // =
	Eq
	Neq
	Lt
	Le
	Gt
	Ge
	Plus
	Minus
	Star
	Slash
	Percent
	Question
	Bar   // |
	Arrow // =>
)

var keywords = map[string]Kind{"and": And, "or": Or, "not": Not, "true": True, "false": False, "null": Null}

// punct holds the source text of punctuation kinds, for error messages.
var punct = map[Kind]string{
	LParen: "(", RParen: ")", LBrack: "[", RBrack: "]", LBrace: "{", RBrace: "}",
	Comma: ",", Dot: ".", Colon: ":", Assign: "=", Eq: "==", Neq: "!=", Lt: "<", Le: "<=",
	Gt: ">", Ge: ">=", Plus: "+", Minus: "-", Star: "*", Slash: "/", Percent: "%",
	Question: "?", Bar: "|", Arrow: "=>",
}

var names = map[Kind]string{
	Illegal: "illegal", Ident: "identifier", Int: "integer", Float: "number",
	Str: "string", StrTriple: "string", StrRaw: "string", StrRawTriple: "string", Duration: "duration", Newline: "newline", EOF: "end of file",
}

// String is the kind as it should appear in an error message.
func (k Kind) String() string {
	if s, ok := names[k]; ok {
		return s
	}
	if s, ok := punct[k]; ok {
		return "'" + s + "'"
	}
	for s, kk := range keywords {
		if kk == k {
			return "'" + s + "'"
		}
	}
	return "?"
}

type Token struct {
	Kind Kind
	Text string
	Pos  errs.Pos
}
