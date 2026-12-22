// Package types holds the Actum type model (spec 5.3): FromAST resolves written types, Validate checks runtime
// values against them, Assignable compares two types, JSONSchema describes a type for MCP.
package types

import (
	"sort"
	"strings"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
)

type Type interface{ String() string }

type basic struct{ name string }

func (b *basic) String() string { return b.name }

// The scalar and special types. Compare them with ==.
var (
	Str      Type = &basic{"str"}
	Int      Type = &basic{"int"}
	Float    Type = &basic{"float"}
	Bool     Type = &basic{"bool"}
	Null     Type = &basic{"null"}
	Any      Type = &basic{"any"}
	Duration Type = &basic{"duration"}
	Secret   Type = &basic{"secret"}
	Never    Type = &basic{"never"} // what FAIL gives; it cannot be written in source
)

var builtin = map[string]Type{"str": Str, "int": Int, "float": Float, "bool": Bool, "null": Null, "any": Any, "duration": Duration, "secret": Secret}

type List struct{ Elem Type }
type Map struct{ Elem Type }
type Optional struct{ Inner Type }
type Enum struct{ Values []string }

type Field struct {
	Name     string
	T        Type
	Optional bool // the field may be left out; a `T?` field is also Optional
	Desc     string
}

type Record struct{ Fields []Field }

// Union is a value that is one of several types, as when() gives. Build it with NewUnion.
type Union struct{ Alts []Type }

func (t *Union) String() string {
	s := make([]string, len(t.Alts))
	for i, a := range t.Alts {
		s[i] = a.String()
	}
	return strings.Join(s, " | ")
}

// NewUnion joins types: nested unions are flattened, Never and repeats are dropped, null makes the rest
// optional, and any wins.
func NewUnion(ts ...Type) Type {
	var alts []Type
	seen := map[string]bool{}
	null, any_ := false, false
	var add func(t Type)
	add = func(t Type) {
		switch x := t.(type) {
		case *Union:
			for _, a := range x.Alts {
				add(a)
			}
			return
		case *Optional:
			null = true
			add(x.Inner)
			return
		}
		switch {
		case t == Never:
		case t == Null:
			null = true
		case t == Any:
			any_ = true
		case !seen[t.String()]:
			seen[t.String()] = true
			alts = append(alts, t)
		}
	}
	for _, t := range ts {
		add(t)
	}
	var out Type
	switch {
	case any_:
		return Any
	case len(alts) == 0 && null:
		return Null
	case len(alts) == 0:
		return Never
	case len(alts) == 1:
		out = alts[0]
	default:
		out = &Union{Alts: alts}
	}
	if null {
		return &Optional{Inner: out}
	}
	return out
}

// Func is the type of a fn or lambda. It cannot be written in source.
type Func struct {
	Params []Type
	Ret    Type
}

func (t *List) String() string { return "list<" + t.Elem.String() + ">" }
func (t *Map) String() string  { return "map<" + t.Elem.String() + ">" }
func (t *Optional) String() string {
	switch t.Inner.(type) {
	case *Enum, *Union:
		return "(" + t.Inner.String() + ")?"
	}
	return t.Inner.String() + "?"
}
func (t *Enum) String() string {
	q := make([]string, len(t.Values))
	for i, v := range t.Values {
		q[i] = `"` + v + `"`
	}
	return strings.Join(q, " | ")
}
func (t *Record) String() string {
	fs := make([]string, len(t.Fields))
	for i, f := range t.Fields {
		fs[i] = f.Name + ": " + f.T.String()
		if _, ok := f.T.(*Optional); f.Optional && !ok {
			fs[i] += "?"
		}
	}
	return "{" + strings.Join(fs, ", ") + "}"
}
func (t *Func) String() string {
	ps := make([]string, len(t.Params))
	for i, p := range t.Params {
		ps[i] = p.String()
	}
	return "fn(" + strings.Join(ps, ", ") + ") -> " + t.Ret.String()
}

// FromAST resolves a written type. named holds the user types declared so far (it may be nil).
func FromAST(te ast.TypeExpr, named map[string]Type) (Type, *errs.Error) {
	switch n := te.(type) {
	case *ast.NameType:
		if t, ok := builtin[n.Name]; ok {
			return t, nil
		}
		if t, ok := named[n.Name]; ok {
			return t, nil
		}
		cands := []string{}
		for k := range builtin {
			cands = append(cands, k)
		}
		for k := range named {
			cands = append(cands, k)
		}
		sort.Strings(cands) // map order is random; a stable choice keeps messages the same on every run
		fix := "declare it with: type " + n.Name + " = {...}, or use one of str, int, float, bool, null, any, duration, secret"
		if c := Closest(n.Name, cands); c != "" {
			fix = `did you mean "` + c + `"?`
		}
		return nil, errs.At(n.Pos, "unknown_name", "unknown type "+n.Name, fix)
	case *ast.ListType:
		e, err := FromAST(n.Elem, named)
		if err != nil {
			return nil, err
		}
		return &List{Elem: e}, nil
	case *ast.MapType:
		e, err := FromAST(n.Elem, named)
		if err != nil {
			return nil, err
		}
		return &Map{Elem: e}, nil
	case *ast.OptionalType:
		in, err := FromAST(n.Inner, named)
		if err != nil {
			return nil, err
		}
		if o, ok := in.(*Optional); ok { // T?? is T?
			return o, nil
		}
		return &Optional{Inner: in}, nil
	case *ast.EnumType:
		return &Enum{Values: append([]string(nil), n.Values...)}, nil
	case *ast.RecordType:
		r := &Record{}
		for _, f := range n.Fields {
			ft, err := FromAST(f.Type, named)
			if err != nil {
				return nil, err
			}
			_, isOpt := ft.(*Optional)
			r.Fields = append(r.Fields, Field{Name: f.Name, T: ft, Optional: f.Optional || isOpt, Desc: f.Desc})
		}
		return r, nil
	}
	return nil, errs.New("internal_error", "unknown type expression", "report this as a bug in actum")
}

// Closest returns the candidate nearest to name (edit distance 2 or less, counted in runes), or "" when none is that close.
// The first of equally near candidates wins.
func Closest(name string, candidates []string) string {
	best, bestD := "", 3
	for _, c := range candidates {
		if d := distance([]rune(name), []rune(c)); d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

func distance(a, b []rune) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
