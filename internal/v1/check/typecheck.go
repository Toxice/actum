package check

import (
	"fmt"

	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
)

func unwrap(t types.Type) types.Type {
	if o, ok := t.(*types.Optional); ok {
		return o.Inner
	}
	return t
}

// hasSecret reports whether t is secret or wraps it (secret?, list<secret>, map<secret>, a record with one).
func hasSecret(t types.Type) bool {
	switch x := t.(type) {
	case *types.Optional:
		return hasSecret(x.Inner)
	case *types.List:
		return hasSecret(x.Elem)
	case *types.Map:
		return hasSecret(x.Elem)
	case *types.Record:
		for _, f := range x.Fields {
			if hasSecret(f.T) {
				return true
			}
		}
		return false
	}
	return t == types.Secret
}

func known(t types.Type) bool { return t != nil && t != types.Any }

func isNum(t types.Type) bool { return t == types.Int || t == types.Float }

func isStr(t types.Type) bool {
	_, enum := t.(*types.Enum)
	return t == types.Str || enum
}

// unify is the one type of a list of types, or any when they differ.
func unify(ts []types.Type) types.Type {
	if len(ts) == 0 {
		return types.Any
	}
	for _, t := range ts[1:] {
		if t.String() != ts[0].String() {
			return types.Any
		}
	}
	return ts[0]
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

// expect reports a type_error when e (of type got) cannot go where want is expected. Any never fails.
func (c *checker) expect(e ast.Expr, got, want types.Type, what string) {
	if want == nil || got == nil {
		return
	}
	if s, ok := e.(*ast.StrLit); ok {
		if en, ok := unwrap(want).(*types.Enum); ok {
			if v, lit := litStr(s); lit && !contains(en.Values, v) {
				c.add(e.P(), "type_error", fmt.Sprintf("%s should be one of %s, got %q", what, en, v), "use one of the listed values")
				return
			}
		}
	}
	if !types.Assignable(got, loosen(want)) {
		c.add(e.P(), "type_error", what+" should be "+want.String()+", got "+got.String(),
			"pass a "+want.String()+" value; convert it first, or use `as` to check an any value")
	}
}

// val evaluates e where a secret must not go: a secret is reported and the value becomes any.
func (c *checker) val(e ast.Expr, sc *scope, how string) types.Type {
	t := c.expr(e, sc)
	if hasSecret(t) {
		c.leak(e.P(), how)
		return types.Any
	}
	return t
}

func (c *checker) expr(e ast.Expr, sc *scope) types.Type {
	switch n := e.(type) {
	case *ast.IntLit:
		return types.Int
	case *ast.FloatLit:
		return types.Float
	case *ast.StrLit:
		for _, p := range n.Parts {
			if _, text := p.(*ast.StrText); !text {
				c.val(p, sc, "interpolated into a string")
			}
		}
		return types.Str
	case *ast.StrText:
		return types.Str
	case *ast.BoolLit:
		return types.Bool
	case *ast.NullLit:
		return types.Null
	case *ast.DurationLit:
		return types.Duration
	case *ast.ListLit:
		ts := make([]types.Type, len(n.Items))
		for i, it := range n.Items {
			ts[i] = c.argExpr(it, sc, "put in a list", nil)
		}
		return &types.List{Elem: unify(ts)}
	case *ast.RecordLit:
		r := &types.Record{}
		for _, f := range n.Fields {
			r.Fields = append(r.Fields, types.Field{Name: f.Key, T: c.argExpr(f.Value, sc, "put in a record or map", nil)})
		}
		return r
	case *ast.Ident:
		return c.ident(n, sc)
	case *ast.Field:
		return c.field(n, sc)
	case *ast.Index:
		return c.index(n, sc)
	case *ast.Call:
		return c.call(n, sc, nil)
	case *ast.Pipe:
		return c.call(n.R, sc, n.L)
	case *ast.Unary:
		return c.unary(n, sc)
	case *ast.Binary:
		return c.binary(n, sc)
	case *ast.Lambda:
		return c.lambda(n, sc, nil)
	case *ast.As:
		c.val(n.X, sc, "converted with as")
		return c.typ(n.T)
	}
	return types.Any
}

func (c *checker) field(n *ast.Field, sc *scope) types.Type {
	if id, ok := n.X.(*ast.Ident); ok && sc.lookup(id.Name) == nil { // http.get or github.tool used as a value
		if m, ok := mods[id.Name]; ok {
			if _, ok := m[n.Name]; !ok {
				c.add(n.Pos, "unknown_name", "unknown function "+id.Name+"."+n.Name, didYouMean(n.Name, keysOf(m), id.Name+" functions"))
			}
			return types.Any
		}
		if _, ok := c.p.MCPs[id.Name]; ok {
			return types.Any
		}
	}
	xt := unwrap(c.val(n.X, sc, "read with .field"))
	switch t := xt.(type) {
	case *types.Record:
		for _, f := range t.Fields {
			if f.Name == n.Name {
				if _, opt := f.T.(*types.Optional); f.Optional && !opt {
					return &types.Optional{Inner: f.T}
				}
				return f.T
			}
		}
		// Extra fields are kept (spec 5.3), so a field a declared record lacks may still exist. Only a near miss
		// is reported, and run()'s result is closed.
		names := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			names[i] = f.Name
		}
		if Closest(n.Name, names) != "" || t == runResult {
			c.add(n.Pos, "unknown_name", "no field "+n.Name+" on "+t.String(), didYouMean(n.Name, names, "fields"))
		}
		return types.Any
	case *types.Map:
		return t.Elem
	}
	if known(xt) && xt != types.Null {
		c.add(n.Pos, "type_error", "cannot read ."+n.Name+" on a "+xt.String(), "only records and maps have fields; use a method such as .len() for lists and strings")
	}
	return types.Any
}

func (c *checker) index(n *ast.Index, sc *scope) types.Type {
	xt := unwrap(c.val(n.X, sc, "indexed"))
	c.val(n.I, sc, "used as an index")
	switch t := xt.(type) {
	case *types.List:
		return t.Elem
	case *types.Map:
		return t.Elem
	case *types.Record:
		return types.Any
	}
	if xt == types.Str {
		return types.Str
	}
	if known(xt) && xt != types.Null {
		c.add(n.Pos, "type_error", "cannot index into a "+xt.String(), "only lists, maps, records and strings can be indexed")
	}
	return types.Any
}

func (c *checker) unary(n *ast.Unary, sc *scope) types.Type {
	t := unwrap(c.val(n.X, sc, "used in an expression"))
	if n.Op == "not" {
		return types.Bool
	}
	if known(t) && !isNum(t) && t != types.Duration {
		c.add(n.Pos, "type_error", "cannot negate a "+t.String(), "- works on numbers and durations")
		return types.Any
	}
	return t
}

func (c *checker) binary(n *ast.Binary, sc *scope) types.Type {
	how := "used in an expression"
	if n.Op == "+" {
		how = "joined with +"
	}
	lt, rt := c.val(n.L, sc, how), c.val(n.R, sc, how)
	l, r := unwrap(lt), unwrap(rt)
	switch n.Op {
	case "==", "!=", "and", "or":
		return types.Bool
	case "??":
		if known(l) && known(r) && l.String() == r.String() {
			return l
		}
		return types.Any
	}
	if !known(l) || !known(r) {
		return types.Any
	}
	bad := func(fix string) types.Type {
		c.add(n.Pos, "type_error", fmt.Sprintf("cannot use %s on %s and %s", n.Op, l, r), fix)
		return types.Any
	}
	switch n.Op {
	case "<", "<=", ">", ">=":
		if (isNum(l) && isNum(r)) || (isStr(l) && isStr(r)) || (l == types.Duration && r == types.Duration) {
			return types.Bool
		}
		bad("compare numbers with numbers, or str with str")
		return types.Bool
	case "+":
		switch {
		case isStr(l) && isStr(r):
			return types.Str
		case isNum(l) && isNum(r):
		case l == types.Duration && r == types.Duration:
			return types.Duration
		default:
			ll, lok := l.(*types.List)
			rl, rok := r.(*types.List)
			switch {
			case lok && rok && ll.String() == rl.String():
				return ll
			case lok && rok:
				return &types.List{Elem: types.Any}
			case isStr(l) || isStr(r):
				return bad(`build text with interpolation instead: "total: {n}"`)
			}
			return bad("both sides must be numbers (or both str, or both list for +)")
		}
	default: // - * / %
		switch {
		case isNum(l) && isNum(r):
			if n.Op == "%" && (l == types.Float || r == types.Float) {
				return bad("% works on int only")
			}
		case l == types.Duration && r == types.Duration && n.Op == "-":
			return types.Duration
		default:
			return bad("both sides must be numbers")
		}
	}
	if l == types.Int && r == types.Int {
		return types.Int
	}
	return types.Float
}
