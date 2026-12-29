package check

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/types"
)

// The checker is gradual: any is never reported, and a value that may be null is left to the run.

// typeOf resolves a written type; an unknown name is any here (typ reports it).
func (c *checker) typeOf(te ast.TypeExpr) types.Type {
	if te == nil {
		return types.Any
	}
	t, err := types.FromAST(te, c.p.Types)
	if err != nil {
		return types.Any
	}
	return t
}

// hookShape is what every harness gives a hook (design 5.13).
var hookShape = &types.Record{Fields: []types.Field{
	{Name: "tool", T: types.Str}, {Name: "args", T: types.Any}, {Name: "result", T: types.Any},
	{Name: "session", T: types.Str}, {Name: "cwd", T: types.Str},
}}

// inputType is the record a block's chain starts with: closed, so an unknown field is surely a typo.
func (c *checker) inputType(a *ast.Action) types.Type {
	if a.Kind == "hook" {
		return hookShape
	}
	r := &types.Record{}
	for _, f := range a.Input {
		r.Fields = append(r.Fields, types.Field{Name: f.Name, T: c.typeOf(f.Type)})
	}
	return r
}

// alternatives lists what a value can be, leaving null aside.
func alternatives(t types.Type) []types.Type {
	switch x := t.(type) {
	case *types.Optional:
		return alternatives(x.Inner)
	case *types.Union:
		return x.Alts
	}
	return []types.Type{t}
}

func class(t types.Type) string {
	switch t.(type) {
	case *types.List:
		return "list"
	case *types.Map:
		return "map"
	case *types.Record:
		return "record"
	case *types.Enum:
		return "str"
	}
	return t.String()
}

// unknownClass reports a class that says nothing about the run-time value.
func unknownClass(c string) bool { return c == "any" || c == "never" || c == "null" }

// can reports that t may be one of the classes in want.
func can(t types.Type, want string) bool {
	return slices.ContainsFunc(alternatives(t), func(a types.Type) bool {
		return unknownClass(class(a)) || slices.Contains(strings.Fields(want), class(a))
	})
}

// receivers says what each pure step works on.
var receivers = func() map[string]string {
	m := map[string]string{}
	for names, classes := range map[string]string{
		"map filter find any all sort_by reverse first last take sum min max unique append join": "list",
		"trim lower upper split starts_with ends_with matches replace json":                      "str",
		"contains": "str list", "len": "str list record map", "pick omit merge keys values": "record map",
	} {
		for _, n := range strings.Fields(names) {
			m[n] = classes
		}
	}
	return m
}()

func elem(t types.Type) types.Type {
	var out []types.Type
	for _, a := range alternatives(t) {
		if l, ok := a.(*types.List); ok {
			out = append(out, l.Elem)
		} else {
			return types.Any
		}
	}
	return types.NewUnion(out...)
}

// present is t as far as a written value goes: optional parts are taken as set.
func present(t types.Type) types.Type {
	switch x := t.(type) {
	case *types.Optional:
		return present(x.Inner)
	case *types.List:
		return &types.List{Elem: present(x.Elem)}
	case *types.Map:
		return &types.Map{Elem: present(x.Elem)}
	case *types.Record:
		r := &types.Record{}
		for _, f := range x.Fields {
			f.T, f.Optional = present(f.T), false
			r.Fields = append(r.Fields, f)
		}
		return r
	case *types.Union:
		alts := make([]types.Type, len(x.Alts))
		for i, a := range x.Alts {
			alts[i] = present(a)
		}
		return types.NewUnion(alts...)
	}
	return t
}

// loosen turns every enum in a wanted type into str. A str value cannot be told from an enum member before
// the run, so only a literal is checked (see expect).
func loosen(t types.Type) types.Type {
	switch x := t.(type) {
	case *types.Enum:
		return types.Str
	case *types.List:
		return &types.List{Elem: loosen(x.Elem)}
	case *types.Map:
		return &types.Map{Elem: loosen(x.Elem)}
	case *types.Optional:
		return &types.Optional{Inner: loosen(x.Inner)}
	case *types.Record:
		r := &types.Record{}
		for _, f := range x.Fields {
			f.T = loosen(f.T)
			r.Fields = append(r.Fields, f)
		}
		return r
	}
	return t
}

// expect reports a type_error when x, of type got, cannot go where want is expected.
func (c *checker) expect(x ast.Expr, got, want types.Type, what string) {
	if c.lenient {
		return
	}
	if s, ok := x.(*ast.Str); ok {
		opt := want
		if o, ok := opt.(*types.Optional); ok {
			opt = o.Inner
		}
		if en, ok := opt.(*types.Enum); ok {
			if v, whole := literal(s); whole && !slices.Contains(en.Values, v) {
				c.add(s.Pos, "type_error", what+" cannot be "+strconv.Quote(v), "use one of: "+en.String())
				return
			}
		}
	}
	if !types.Assignable(present(got), loosen(want)) {
		c.add(x.P(), "type_error", what+" is "+got.String()+", but it should be "+want.String(),
			"give a "+want.String()+" value; .check(T) validates a value whose type is not known")
	}
}

// field follows one path segment from a value of type t.
func (c *checker) field(t types.Type, seg string, pos errs.Pos) types.Type {
	if o, ok := t.(*types.Optional); ok {
		t = o.Inner
	}
	_, numberErr := strconv.Atoi(seg)
	switch x := t.(type) {
	case *types.Record:
		var names []string
		for _, f := range x.Fields {
			if f.Name == seg {
				if _, opt := f.T.(*types.Optional); f.Optional && !opt {
					return &types.Optional{Inner: f.T}
				}
				return f.T
			}
			names = append(names, f.Name)
		}
		// a record read from outside may hold more than its type says, so only input and a near miss are sure
		closed := t == c.input
		if closed || (len(seg) > 3 && Closest(seg, names) != "") {
			c.add(pos, "unknown_name", "there is no field "+seg+" in "+t.String(),
				didYouMean(seg, slices.Clone(names), "the fields are: "+strings.Join(names, ", ")))
		}
	case *types.Map:
		return &types.Optional{Inner: x.Elem}
	case *types.List:
		if numberErr == nil {
			return &types.Optional{Inner: x.Elem}
		}
	default:
		if s := class(t); s == "str" || s == "int" || s == "float" || s == "bool" {
			c.add(pos, "type_error", "a "+t.String()+" has no field "+seg, "only records and maps have fields; use a step such as .len()")
		}
	}
	return types.Any
}

// shadowed warns when an inner chain reads a field its own value lacks but an outer value has.
func (c *checker) shadowed(r *ast.Ref, e env) bool {
	if r.Name != "_" || len(r.Path) == 0 || len(e.outer) == 0 {
		return false
	}
	has := func(t types.Type) (isRecord, found bool) {
		for _, a := range alternatives(t) {
			if rec, ok := a.(*types.Record); ok {
				isRecord = true
				found = found || slices.ContainsFunc(rec.Fields, func(f types.Field) bool { return f.Name == r.Path[0] })
			}
		}
		return
	}
	if isRecord, found := has(e.it); !isRecord || found {
		return false
	}
	for _, t := range append(slices.Clone(e.outer), c.input) {
		if t == nil {
			continue
		}
		if _, found := has(t); found {
			c.warn(r.Pos, "shadowed_value", "_ is the item here, and it has no field "+r.Path[0],
				"name the outer value with .as(name) before this step, then read name."+r.Path[0])
			return true
		}
	}
	return false
}

// binary types one operator. ok reports that the two sides can be used with it.
func binary(op string, l, r types.Type) (types.Type, bool) {
	a, b := class(l), class(r)
	free := unknownClass(a) || unknownClass(b)
	num := func(s string) bool { return s == "int" || s == "float" }
	switch op {
	case "<", "<=", ">", ">=":
		return types.Bool, free || num(a) && num(b) || a == b && (a == "str" || a == "duration")
	}
	if free {
		return types.Any, true
	}
	switch {
	case num(a) && num(b):
		if a == "int" && b == "int" {
			return types.Int, true
		}
		return types.Float, op != "%"
	case a == "duration" && b == "duration" && (op == "+" || op == "-"):
		return types.Duration, true
	case op == "+" && a == "str" && b == "str":
		return types.Str, true
	case op == "+" && a == "list" && b == "list":
		return &types.List{Elem: types.NewUnion(elem(l), elem(r))}, true
	}
	return types.Any, false
}

func (c *checker) binaryExpr(x *ast.Binary, e env) types.Type {
	l, r := c.expr(x.L, e), c.expr(x.R, e)
	switch x.Op {
	case "==", "!=":
		return types.Bool
	case "and", "or":
		for i, t := range []types.Type{l, r} {
			if !can(t, "bool") && !c.lenient {
				c.add([]ast.Expr{x.L, x.R}[i].P(), "type_error", x.Op+" needs a bool, not "+t.String(),
					`use .or() to replace a null, as in name.or("x"); compare to get a bool, as in n > 0`)
				break
			}
		}
		return types.Bool
	}
	var out []types.Type
	for _, a := range alternatives(l) {
		for _, b := range alternatives(r) {
			if t, ok := binary(x.Op, a, b); ok {
				out = append(out, t)
			}
		}
	}
	compare := strings.ContainsAny(x.Op, "<>")
	if len(out) == 0 && !c.lenient {
		fix := "both sides must be numbers (+ also joins two str or two lists); build text as \"total: {n}\""
		if compare {
			fix = "compare numbers with numbers, or str with str"
		}
		c.add(x.Pos, "type_error", fmt.Sprintf("cannot use %s on %s and %s", x.Op, l, r), fix)
	}
	if compare {
		return types.Bool
	}
	if len(out) == 0 {
		return types.Any
	}
	return types.NewUnion(out...)
}
