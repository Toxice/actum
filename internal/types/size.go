package types

// Size counts the fields of t written out in full: a type used twice counts twice, as its text, its schema and
// its checks do. memo keeps the count itself cheap; the result is capped well above any limit.
func Size(t Type, memo map[Type]int) int {
	if n, ok := memo[t]; ok {
		return n
	}
	const top = 1 << 30
	n := 0
	switch x := t.(type) {
	case *Record:
		for _, f := range x.Fields {
			n = min(top, n+1+Size(f.T, memo))
		}
	case *List:
		n = Size(x.Elem, memo)
	case *Map:
		n = Size(x.Elem, memo)
	case *Optional:
		n = Size(x.Inner, memo)
	case *Union:
		for _, a := range x.Alts {
			n = min(top, n+Size(a, memo))
		}
	}
	memo[t] = n
	return n
}
