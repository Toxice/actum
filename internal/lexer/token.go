// Package lexer turns Actum source into tokens (spec section 5.2).
package lexer

import "github.com/toxice/actum/internal/errs"

type Kind int

const (
	Illegal Kind = iota
	Ident
	Int
	Float
	Str       // "..." raw body, escapes and {expr} parts untouched
	StrTriple // """...""" raw body
	Duration  // text such as "500ms"
	Newline
	EOF

	// keywords (spec 5.2)
	Server
	Type
	Secret
	Mcp
	Use
	Action
	Fn
	Let
	If
	Else
	For
	In
	While
	Return
	Fail
	Try
	Catch
	Test
	Expect
	Mock
	Every
	Webhook
	Do
	Allow
	Retry
	Safe
	Timeout
	As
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
	Arrow    // ->
	FatArrow // =>
	PipeGt   // |>
	QDot     // ?.
	QQ       // ??
	Assign   // =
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
	Bar // |
)

var keywords = map[string]Kind{
	"server": Server, "type": Type, "secret": Secret, "mcp": Mcp, "use": Use,
	"action": Action, "fn": Fn, "let": Let, "if": If, "else": Else, "for": For,
	"in": In, "while": While, "return": Return, "fail": Fail, "try": Try,
	"catch": Catch, "test": Test, "expect": Expect, "mock": Mock, "every": Every,
	"webhook": Webhook, "do": Do, "allow": Allow, "retry": Retry, "safe": Safe,
	"timeout": Timeout, "as": As, "and": And, "or": Or, "not": Not,
	"true": True, "false": False, "null": Null,
}

// punct holds the source text of punctuation kinds, for error messages.
var punct = map[Kind]string{
	LParen: "(", RParen: ")", LBrack: "[", RBrack: "]", LBrace: "{", RBrace: "}",
	Comma: ",", Dot: ".", Colon: ":", Arrow: "->", FatArrow: "=>", PipeGt: "|>",
	QDot: "?.", QQ: "??", Assign: "=", Eq: "==", Neq: "!=", Lt: "<", Le: "<=",
	Gt: ">", Ge: ">=", Plus: "+", Minus: "-", Star: "*", Slash: "/", Percent: "%",
	Question: "?", Bar: "|",
}

var names = map[Kind]string{
	Illegal: "illegal", Ident: "identifier", Int: "integer", Float: "number",
	Str: "string", StrTriple: "string", Duration: "duration", Newline: "newline", EOF: "end of file",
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
