// Package ast holds the syntax tree of an Ostio v2 file (design 5.3). Every node carries its Pos.
package ast

import "github.com/toxice/ostio-cli/internal/errs"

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

// Allow Kind is net run read write mcp llm or store. llm and store have no Values.
type Allow struct {
	Pos    errs.Pos
	Kind   string
	Values []string
}
