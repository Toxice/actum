package ast

import "github.com/toxice/ostio-cli/internal/errs"

// ---- expressions (design 5.3) ----

type Expr interface {
	P() errs.Pos
	exprNode()
}

// Chain is a head followed by steps: head.step().step().
type Chain struct {
	Pos   errs.Pos
	Head  Expr // *Ref *Lit *Str *List *Record *Step
	Steps []*Step
}

// Step is a built-in step, an option, an action call, or a .field/.0 access on the preceding value.
type Step struct {
	Pos   errs.Pos
	Name  string
	Args  []Arg
	Opts  []*Step // options that change this step
	Safe  bool    // retry(n, safe)
	Field bool    // .name or .0 field access on the preceding value, not a step call
}

type Arg struct {
	Pos   errs.Pos
	Name  string
	Value Expr
	Type  TypeExpr // only in check(T)
}

// Ref is "_", "input", a named step, or a secret or setting, with an optional field path.
type Ref struct {
	Pos  errs.Pos
	Name string
	Path []string
}

// Lit Value is nil, bool, int64, float64 or time.Duration.
type Lit struct {
	Pos   errs.Pos
	Value any
}

type Str struct {
	Pos   errs.Pos
	Parts []StrPart
}

// StrPart is literal text, or an interpolated pure expression.
type StrPart struct {
	Text string
	X    Expr
}

type List struct {
	Pos   errs.Pos
	Items []Expr
}

type Record struct {
	Pos    errs.Pos
	Keys   []string
	Values []Expr
}

// Binary Op is + - * / % == != < <= > >= and or
type Binary struct {
	Pos  errs.Pos
	Op   string
	L, R Expr
}

type Not struct {
	Pos errs.Pos
	X   Expr
}

// Let is an immutable binding inside a do block: let name = value.
type Let struct {
	Pos   errs.Pos
	Name  string
	Value Expr
}

// Block is a do body with one or more let bindings before its final expression.
type Block struct {
	Pos  errs.Pos
	Lets []Let
	Body Expr
}

func (n *Chain) P() errs.Pos  { return n.Pos }
func (n *Step) P() errs.Pos   { return n.Pos }
func (n *Ref) P() errs.Pos    { return n.Pos }
func (n *Lit) P() errs.Pos    { return n.Pos }
func (n *Str) P() errs.Pos    { return n.Pos }
func (n *List) P() errs.Pos   { return n.Pos }
func (n *Record) P() errs.Pos { return n.Pos }
func (n *Binary) P() errs.Pos { return n.Pos }
func (n *Not) P() errs.Pos    { return n.Pos }
func (n *Block) P() errs.Pos  { return n.Pos }

func (*Chain) exprNode()  {}
func (*Step) exprNode()   {}
func (*Ref) exprNode()    {}
func (*Lit) exprNode()    {}
func (*Str) exprNode()    {}
func (*List) exprNode()   {}
func (*Record) exprNode() {}
func (*Binary) exprNode() {}
func (*Not) exprNode()    {}
func (*Block) exprNode()  {}
