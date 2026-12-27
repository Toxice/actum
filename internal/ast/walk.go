package ast

// Walk calls f for x and every expression under it, in source order: heads, steps, options, arguments, record
// values, list items and string interpolations.
func Walk(x Expr, f func(Expr)) { walk(x, f, nil) }

// WalkAfter calls f in the order the code runs: a step after its arguments, and before its options.
func WalkAfter(x Expr, f func(Expr)) { walk(x, nil, f) }

func walk(x Expr, before, after func(Expr)) {
	if x == nil {
		return
	}
	visit := func(f func(Expr)) {
		if f != nil {
			f(x)
		}
	}
	visit(before)
	f := func(y Expr) { walk(y, before, after) }
	if s, ok := x.(*Step); ok {
		for _, a := range s.Args {
			f(a.Value)
		}
		visit(after)
		for _, o := range s.Opts {
			f(o)
		}
		return
	}
	defer visit(after)
	switch x := x.(type) {
	case *Chain:
		f(x.Head)
		for _, s := range x.Steps {
			f(s)
		}
	case *Str:
		for _, p := range x.Parts {
			if p.X != nil {
				f(p.X)
			}
		}
	case *List:
		for _, it := range x.Items {
			f(it)
		}
	case *Record:
		for _, v := range x.Values {
			f(v)
		}
	case *Binary:
		f(x.L)
		f(x.R)
	case *Not:
		f(x.X)
	case *Block:
		for _, l := range x.Lets {
			f(l.Value)
		}
		f(x.Body)
	}
}
