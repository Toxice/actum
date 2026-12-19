// Package ast holds the syntax tree of an Actum file (spec section 5). Every node carries its Pos.
package ast

import (
	"time"

	"github.com/toxice/actum/internal/errs"
)

// ---- type expressions (spec 5.3) ----

type TypeExpr interface {
	P() errs.Pos
	typeNode()
}

// NameType is str int float bool null any duration secret, or a user type name.
type NameType struct {
	Pos  errs.Pos
	Name string
}

type ListType struct {
	Pos  errs.Pos
	Elem TypeExpr
}

type MapType struct {
	Pos  errs.Pos
	Elem TypeExpr
}

// FieldType is one field of a record type. For `age: int?` Type is OptionalType{int} and Optional is true.
type FieldType struct {
	Pos      errs.Pos
	Name     string
	Type     TypeExpr
	Optional bool
	Desc     string
}

type RecordType struct {
	Pos    errs.Pos
	Fields []FieldType
}

type OptionalType struct {
	Pos   errs.Pos
	Inner TypeExpr
}

// EnumType is a union of string literals: "draft" | "done".
type EnumType struct {
	Pos    errs.Pos
	Values []string
}

func (n *NameType) P() errs.Pos     { return n.Pos }
func (n *ListType) P() errs.Pos     { return n.Pos }
func (n *MapType) P() errs.Pos      { return n.Pos }
func (n *RecordType) P() errs.Pos   { return n.Pos }
func (n *OptionalType) P() errs.Pos { return n.Pos }
func (n *EnumType) P() errs.Pos     { return n.Pos }

func (*NameType) typeNode()     {}
func (*ListType) typeNode()     {}
func (*MapType) typeNode()      {}
func (*RecordType) typeNode()   {}
func (*OptionalType) typeNode() {}
func (*EnumType) typeNode()     {}

// ---- expressions (spec 5.6) ----

type Expr interface {
	P() errs.Pos
	exprNode()
}

type IntLit struct {
	Pos errs.Pos
	Val int64
}

type FloatLit struct {
	Pos errs.Pos
	Val float64
}

// StrLit is a string; Parts are StrText or interpolated expressions. An empty string has no parts.
type StrLit struct {
	Pos   errs.Pos
	Parts []Expr
}

// StrText is the literal text between interpolations, with escapes decoded.
type StrText struct {
	Pos  errs.Pos
	Text string
}

type BoolLit struct {
	Pos errs.Pos
	Val bool
}

type NullLit struct{ Pos errs.Pos }

type DurationLit struct {
	Pos errs.Pos
	D   time.Duration
}

type ListLit struct {
	Pos   errs.Pos
	Items []Expr
}

type RecordField struct {
	Pos   errs.Pos
	Key   string
	Value Expr
}

type RecordLit struct {
	Pos    errs.Pos
	Fields []RecordField
}

type Ident struct {
	Pos  errs.Pos
	Name string
}

type Field struct {
	Pos      errs.Pos
	X        Expr
	Name     string
	NullSafe bool
}

type Index struct {
	Pos errs.Pos
	X   Expr
	I   Expr
}

type NamedArg struct {
	Pos   errs.Pos
	Name  string
	Value Expr
}

type Call struct {
	Pos   errs.Pos
	Fn    Expr
	Args  []Expr
	Named []NamedArg
}

// Unary Op is "-" or "not".
type Unary struct {
	Pos errs.Pos
	Op  string
	X   Expr
}

// Binary Op is + - * / % == != < <= > >= and or ??
type Binary struct {
	Pos errs.Pos
	Op  string
	L   Expr
	R   Expr
}

type Param struct {
	Pos     errs.Pos
	Name    string
	Type    TypeExpr
	Desc    string
	Default Expr
}

// Lambda has either Body (an expression) or Block.
type Lambda struct {
	Pos    errs.Pos
	Params []Param
	Body   Expr
	Block  *Block
}

type Pipe struct {
	Pos errs.Pos
	L   Expr
	R   *Call
}

type As struct {
	Pos errs.Pos
	X   Expr
	T   TypeExpr
}

// TypeArg is the value of a named argument `as:`, which takes a type, as in llm.ask(p, as: list<Row>).
type TypeArg struct {
	Pos errs.Pos
	T   TypeExpr
}

func (n *TypeArg) P() errs.Pos     { return n.Pos }
func (*TypeArg) exprNode()         {}
func (n *IntLit) P() errs.Pos      { return n.Pos }
func (n *FloatLit) P() errs.Pos    { return n.Pos }
func (n *StrLit) P() errs.Pos      { return n.Pos }
func (n *StrText) P() errs.Pos     { return n.Pos }
func (n *BoolLit) P() errs.Pos     { return n.Pos }
func (n *NullLit) P() errs.Pos     { return n.Pos }
func (n *DurationLit) P() errs.Pos { return n.Pos }
func (n *ListLit) P() errs.Pos     { return n.Pos }
func (n *RecordLit) P() errs.Pos   { return n.Pos }
func (n *Ident) P() errs.Pos       { return n.Pos }
func (n *Field) P() errs.Pos       { return n.Pos }
func (n *Index) P() errs.Pos       { return n.Pos }
func (n *Call) P() errs.Pos        { return n.Pos }
func (n *Unary) P() errs.Pos       { return n.Pos }
func (n *Binary) P() errs.Pos      { return n.Pos }
func (n *Lambda) P() errs.Pos      { return n.Pos }
func (n *Pipe) P() errs.Pos        { return n.Pos }
func (n *As) P() errs.Pos          { return n.Pos }

func (*IntLit) exprNode()      {}
func (*FloatLit) exprNode()    {}
func (*StrLit) exprNode()      {}
func (*StrText) exprNode()     {}
func (*BoolLit) exprNode()     {}
func (*NullLit) exprNode()     {}
func (*DurationLit) exprNode() {}
func (*ListLit) exprNode()     {}
func (*RecordLit) exprNode()   {}
func (*Ident) exprNode()       {}
func (*Field) exprNode()       {}
func (*Index) exprNode()       {}
func (*Call) exprNode()        {}
func (*Unary) exprNode()       {}
func (*Binary) exprNode()      {}
func (*Lambda) exprNode()      {}
func (*Pipe) exprNode()        {}
func (*As) exprNode()          {}

// ---- statements (spec 5.6) ----

type Stmt interface {
	P() errs.Pos
	stmtNode()
}

type Block struct {
	Pos   errs.Pos
	Stmts []Stmt
}

type Let struct {
	Pos   errs.Pos
	Name  string
	Value Expr
}

// Assign Target is an Ident, Field or Index.
type Assign struct {
	Pos    errs.Pos
	Target Expr
	Value  Expr
}

type ExprStmt struct {
	Pos errs.Pos
	X   Expr
}

// If Else is nil, an *If (else if) or a *Block.
type If struct {
	Pos  errs.Pos
	Cond Expr
	Then *Block
	Else Stmt
}

// For has Key set only in the two-name form (`for i, item in xs`); Val is always set.
type For struct {
	Pos  errs.Pos
	Key  string
	Val  string
	Iter Expr
	Body *Block
}

type While struct {
	Pos  errs.Pos
	Cond Expr
	Body *Block
}

// Return Value is nil for a bare `return`.
type Return struct {
	Pos   errs.Pos
	Value Expr
}

// Fail Fix is nil when the `fix:` argument is left out.
type Fail struct {
	Pos  errs.Pos
	Code Expr
	Msg  Expr
	Fix  Expr
}

type Try struct {
	Pos     errs.Pos
	Body    *Block
	ErrName string
	Catch   *Block
}

type Expect struct {
	Pos  errs.Pos
	Cond Expr
}

func (n *Block) P() errs.Pos    { return n.Pos }
func (n *Let) P() errs.Pos      { return n.Pos }
func (n *Assign) P() errs.Pos   { return n.Pos }
func (n *ExprStmt) P() errs.Pos { return n.Pos }
func (n *If) P() errs.Pos       { return n.Pos }
func (n *For) P() errs.Pos      { return n.Pos }
func (n *While) P() errs.Pos    { return n.Pos }
func (n *Return) P() errs.Pos   { return n.Pos }
func (n *Fail) P() errs.Pos     { return n.Pos }
func (n *Try) P() errs.Pos      { return n.Pos }
func (n *Expect) P() errs.Pos   { return n.Pos }

func (*Block) stmtNode()    {}
func (*Let) stmtNode()      {}
func (*Assign) stmtNode()   {}
func (*ExprStmt) stmtNode() {}
func (*If) stmtNode()       {}
func (*For) stmtNode()      {}
func (*While) stmtNode()    {}
func (*Return) stmtNode()   {}
func (*Fail) stmtNode()     {}
func (*Try) stmtNode()      {}
func (*Expect) stmtNode()   {}

// ---- declarations (spec 5.4 to 5.17) ----

// File is one parsed .act file. Stmts and Allows are the top level of a script.
type File struct {
	Path      string
	Server    *Server
	Uses      []Use
	Types     []TypeDecl
	Secrets   []SecretDecl
	MCPs      []MCPDecl
	Consts    []Let // top-level `let` in a file with a server line; in a script (no server line) a top-level let is in Stmts
	Fns       []Fn
	Actions   []Action
	Schedules []Schedule
	Webhooks  []Webhook
	Tests     []Test
	Allows    []Allow
	Stmts     []Stmt
}

type Server struct {
	Pos      errs.Pos
	Name     string
	Desc     string
	CodeMode bool
}

type Use struct {
	Pos  errs.Pos
	Path string
}

type TypeDecl struct {
	Pos  errs.Pos
	Name string
	Type TypeExpr
}

type SecretDecl struct {
	Pos  errs.Pos
	Name string
}

// MCPDecl Kind is "stdio" or "http"; Target is the command line or the URL; Auth is a secret name or "".
type MCPDecl struct {
	Pos    errs.Pos
	Name   string
	Kind   string
	Target string
	Auth   string
}

type Fn struct {
	Pos    errs.Pos
	Name   string
	Params []Param
	Ret    TypeExpr
	Body   *Block
}

// Allow Kind is net run read write mcp llm or store. llm and store have no Values.
type Allow struct {
	Pos    errs.Pos
	Kind   string
	Values []string
}

// Action Timeout 0 means the default. Desc is "" when the header has no description (the checker reports it).
type Action struct {
	Pos       errs.Pos
	Name      string
	Params    []Param
	Ret       TypeExpr
	Desc      string
	Allows    []Allow
	Retry     int
	RetrySafe bool
	Timeout   time.Duration
	Body      *Block
}

// Schedule Spec is "5m" for a duration (then IsDuration is true and Dur is set) or the decoded text of a quoted spec.
type Schedule struct {
	Pos        errs.Pos
	Spec       string
	IsDuration bool
	Dur        time.Duration
	Call       *Call
}

// Webhook Token is the secret name, "" when the clause is missing (the checker reports it).
type Webhook struct {
	Pos    errs.Pos
	Path   string
	Action string
	Token  string
}

type Test struct {
	Pos  errs.Pos
	Name string
	Body *Block
}

// Mock is a statement allowed only inside a test body (spec 5.17).
// Target is http.<method>, run, mcp, llm, secret, time, uuid, env or fs.read.
// Pattern is the glob, command, "server.tool", secret/env name or path; "" for llm, time and uuid.
// Values holds the mocked value (one expression, or the list for uuid). When the mock fails instead, FailCode and FailMsg are set.
type Mock struct {
	Pos      errs.Pos
	Target   string
	Pattern  string
	Values   []Expr
	FailCode Expr
	FailMsg  Expr
}

func (n *Mock) P() errs.Pos { return n.Pos }
func (*Mock) stmtNode()     {}
