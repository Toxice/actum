package ast

// Walk calls f for x and every expression under it, in source order: heads, steps, options, arguments, record
// values, list items and string interpolations.
func Walk(x Expr, f func(Expr)) {
	if x == nil {
		return
	}
	f(x)
	switch x := x.(type) {
	case *Chain:
		Walk(x.Head, f)
		for _, s := range x.Steps {
			Walk(s, f)
		}
	case *Step:
		for _, a := range x.Args {
			Walk(a.Value, f)
		}
		for _, o := range x.Opts {
			Walk(o, f)
		}
	case *Str:
		for _, p := range x.Parts {
			if p.X != nil {
				Walk(p.X, f)
			}
		}
	case *List:
		for _, it := range x.Items {
			Walk(it, f)
		}
	case *Record:
		for _, v := range x.Values {
			Walk(v, f)
		}
	case *Binary:
		Walk(x.L, f)
		Walk(x.R, f)
	case *Not:
		Walk(x.X, f)
	}
}
