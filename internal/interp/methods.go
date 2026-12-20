package interp

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/value"
)

// method is one built-in method (spec 5.7). min and max count the arguments after the receiver.
type method struct {
	min, max int
	fn       func(f *frame, recv any, a []any) (any, *errs.Error)
}

var strMethods, listMethods, objMethods, anyMethods map[string]method

func init() {
	strMethods = map[string]method{
		"len": {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) {
			return int64(utf8.RuneCountInString(r.(string))), nil
		}},
		"lower":       {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) { return strings.ToLower(r.(string)), nil }},
		"upper":       {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) { return strings.ToUpper(r.(string)), nil }},
		"trim":        {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) { return strings.TrimSpace(r.(string)), nil }},
		"split":       {1, 1, strSplit},
		"contains":    {1, 1, strTest("contains", strings.Contains)},
		"starts_with": {1, 1, strTest("starts_with", strings.HasPrefix)},
		"ends_with":   {1, 1, strTest("ends_with", strings.HasSuffix)},
		"replace":     {2, 2, strReplace},
		"slice":       {1, 2, strSlice},
		"to_int":      {0, 0, strToInt},
		"to_float":    {0, 0, strToFloat},
	}
	listMethods = map[string]method{
		"len":      {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) { return int64(len(r.([]any))), nil }},
		"map":      {1, 1, listMap},
		"filter":   {1, 1, listFilter},
		"find":     {1, 1, listFind},
		"any":      {1, 1, listAnyAll(true)},
		"all":      {1, 1, listAnyAll(false)},
		"sort_by":  {1, 1, listSortBy},
		"reverse":  {0, 0, listReverse},
		"first":    {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) { return listEnd(r, true), nil }},
		"last":     {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) { return listEnd(r, false), nil }},
		"slice":    {1, 2, listSlice},
		"join":     {1, 1, listJoin},
		"contains": {1, 1, listContains},
		"sum":      {0, 0, listSum},
		"unique":   {0, 0, listUnique},
		"chunk":    {1, 1, listChunk},
	}
	objMethods = map[string]method{
		"keys":    {0, 0, objKeys},
		"values":  {0, 0, objValues},
		"has":     {1, 1, objHas},
		"get":     {1, 2, objGet},
		"merge":   {1, 1, objMerge},
		"without": {1, 1, objWithout},
	}
	anyMethods = map[string]method{
		"to_json": {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) {
			b, err := value.Marshal(r)
			if err != nil {
				return nil, value.AsErr(err, errs.New("type_error", "cannot turn this value into JSON: "+err.Error(), "remove functions from the value first"))
			}
			return string(b), nil
		}},
		"type_name": {0, 0, func(_ *frame, r any, _ []any) (any, *errs.Error) { return typeOf(r), nil }},
	}
}

func (f *frame) callMethod(recv any, name string, args []any, named []namedVal) (any, *errs.Error) {
	if recv == nil {
		return nil, errs.New("null_access", "cannot call ."+name+"() on null", "use ?. for a null-safe call: x?."+name+"(), or give a default: (x ?? [])."+name+"()")
	}
	var table map[string]method
	switch recv.(type) {
	case string:
		table = strMethods
	case []any:
		table = listMethods
	case *value.Object:
		table = objMethods
		if o := recv.(*value.Object); o.Kind == "run" && name == "json" {
			return f.runJSON(o)
		}
	}
	m, ok := table[name]
	if !ok {
		m, ok = anyMethods[name]
	}
	if !ok {
		cands := append(mapKeys(table), mapKeys(anyMethods)...)
		e := unknown("method", name, cands)
		e.Message = typeOf(recv) + " has no method " + name
		return nil, e
	}
	if len(named) > 0 {
		return nil, errs.New("type_error", "."+name+"() takes positional arguments only", "drop the argument name")
	}
	if len(args) < m.min || len(args) > m.max {
		return nil, errs.New("type_error", fmt.Sprintf(".%s() takes %s arguments, got %d", name, arity(m.min, m.max), len(args)), "check the method list in the language guide")
	}
	return m.fn(f, recv, args)
}

// ---- argument helpers ----

func argErr(m, want string, got any) *errs.Error {
	return errs.New("type_error", fmt.Sprintf(".%s() needs %s, got %s", m, want, typeOf(got)), "pass a "+want)
}

func argFn(m string, v any) (*value.Func, *errs.Error) {
	fn, ok := v.(*value.Func)
	if !ok {
		return nil, argErr(m, "a function", v)
	}
	return fn, nil
}

// slicePoints turns slice(i[, j]) arguments into rune/item bounds, clamped to 0..n.
func slicePoints(m string, a []any, n int) (int, int, *errs.Error) {
	i, ok := a[0].(int64)
	if !ok {
		return 0, 0, argErr(m, "a whole number", a[0])
	}
	j := int64(n)
	if len(a) == 2 {
		if j, ok = a[1].(int64); !ok {
			return 0, 0, argErr(m, "a whole number", a[1])
		}
	}
	clamp := func(x int64) int { return int(max(0, min(x, int64(n)))) }
	lo, hi := clamp(i), clamp(j)
	return lo, max(lo, hi), nil
}

// ---- str ----

func strSplit(_ *frame, r any, a []any) (any, *errs.Error) {
	sep, ok := a[0].(string)
	if !ok {
		return nil, argErr("split", "a str", a[0])
	}
	var parts []string
	if sep == "" {
		for _, c := range r.(string) {
			parts = append(parts, string(c))
		}
	} else {
		parts = strings.Split(r.(string), sep)
	}
	out := make([]any, len(parts))
	for i, p := range parts {
		out[i] = p
	}
	return out, nil
}

func strTest(name string, test func(s, sub string) bool) func(*frame, any, []any) (any, *errs.Error) {
	return func(_ *frame, r any, a []any) (any, *errs.Error) {
		sub, ok := a[0].(string)
		if !ok {
			return nil, argErr(name, "a str", a[0])
		}
		return test(r.(string), sub), nil
	}
}

func strReplace(_ *frame, r any, a []any) (any, *errs.Error) {
	from, ok1 := a[0].(string)
	to, ok2 := a[1].(string)
	if !ok1 || !ok2 {
		return nil, argErr("replace", "two str values", a[0])
	}
	return strings.ReplaceAll(r.(string), from, to), nil
}

func strSlice(_ *frame, r any, a []any) (any, *errs.Error) {
	rs := []rune(r.(string))
	lo, hi, err := slicePoints("slice", a, len(rs))
	if err != nil {
		return nil, err
	}
	return string(rs[lo:hi]), nil
}

func strToInt(_ *frame, r any, _ []any) (any, *errs.Error) {
	s := strings.TrimSpace(r.(string))
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, errs.New("validation_error", `cannot read "`+s+`" as an int`, "check the text with a try/catch, or clean it first with .trim() or .replace()")
	}
	return n, nil
}

func strToFloat(_ *frame, r any, _ []any) (any, *errs.Error) {
	s := strings.TrimSpace(r.(string))
	x, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, errs.New("validation_error", `cannot read "`+s+`" as a float`, "check the text with a try/catch, or clean it first with .trim() or .replace()")
	}
	return x, nil
}

// ---- list ----

func listMap(f *frame, r any, a []any) (any, *errs.Error) {
	fn, err := argFn("map", a[0])
	if err != nil {
		return nil, err
	}
	xs := r.([]any)
	out := make([]any, len(xs))
	for i, x := range xs {
		if out[i], err = f.callFunc(fn, []any{x}, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// test calls a predicate lambda and insists on a bool.
func (f *frame) test(m string, fn *value.Func, x any) (bool, *errs.Error) {
	v, err := f.callFunc(fn, []any{x}, nil)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, errs.New("type_error", fmt.Sprintf(".%s() needs a function that returns a bool, got %s", m, typeOf(v)), "compare explicitly, for example (x) => x != null")
	}
	return b, nil
}

func listFilter(f *frame, r any, a []any) (any, *errs.Error) {
	fn, err := argFn("filter", a[0])
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, x := range r.([]any) {
		ok, err := f.test("filter", fn, x)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, x)
		}
	}
	return out, nil
}

func listFind(f *frame, r any, a []any) (any, *errs.Error) {
	fn, err := argFn("find", a[0])
	if err != nil {
		return nil, err
	}
	for _, x := range r.([]any) {
		ok, err := f.test("find", fn, x)
		if err != nil {
			return nil, err
		}
		if ok {
			return x, nil
		}
	}
	return nil, nil
}

// listAnyAll builds any (stop at the first true) and all (stop at the first false).
func listAnyAll(isAny bool) func(*frame, any, []any) (any, *errs.Error) {
	name := map[bool]string{true: "any", false: "all"}[isAny]
	return func(f *frame, r any, a []any) (any, *errs.Error) {
		fn, err := argFn(name, a[0])
		if err != nil {
			return nil, err
		}
		for _, x := range r.([]any) {
			ok, err := f.test(name, fn, x)
			if err != nil {
				return nil, err
			}
			if ok == isAny {
				return isAny, nil
			}
		}
		return !isAny, nil
	}
}

func listSortBy(f *frame, r any, a []any) (any, *errs.Error) {
	fn, err := argFn("sort_by", a[0])
	if err != nil {
		return nil, err
	}
	xs := r.([]any)
	keys := make([]any, len(xs))
	for i, x := range xs {
		if keys[i], err = f.callFunc(fn, []any{x}, nil); err != nil {
			return nil, err
		}
	}
	idx := make([]int, len(xs))
	for i := range idx {
		idx[i] = i
	}
	var cerr *errs.Error
	sort.SliceStable(idx, func(i, j int) bool {
		c, err := compare(keys[idx[i]], keys[idx[j]])
		if err != nil && cerr == nil {
			cerr = err
		}
		return c < 0
	})
	if cerr != nil {
		cerr.Fix = "sort_by needs a function that returns numbers, or strings, or durations"
		return nil, cerr
	}
	out := make([]any, len(xs))
	for i, k := range idx {
		out[i] = xs[k]
	}
	return out, nil
}

func listReverse(_ *frame, r any, _ []any) (any, *errs.Error) {
	xs := r.([]any)
	out := make([]any, len(xs))
	for i, x := range xs {
		out[len(xs)-1-i] = x
	}
	return out, nil
}

func listEnd(r any, first bool) any {
	xs := r.([]any)
	if len(xs) == 0 {
		return nil
	}
	if first {
		return xs[0]
	}
	return xs[len(xs)-1]
}

func listSlice(_ *frame, r any, a []any) (any, *errs.Error) {
	xs := r.([]any)
	lo, hi, err := slicePoints("slice", a, len(xs))
	if err != nil {
		return nil, err
	}
	return append([]any{}, xs[lo:hi]...), nil
}

func listJoin(_ *frame, r any, a []any) (any, *errs.Error) {
	sep, ok := a[0].(string)
	if !ok {
		return nil, argErr("join", "a str separator", a[0])
	}
	xs := r.([]any)
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = toStr(x)
	}
	return strings.Join(parts, sep), nil
}

func listContains(_ *frame, r any, a []any) (any, *errs.Error) {
	for _, x := range r.([]any) {
		if deepEqual(x, a[0], 0) {
			return true, nil
		}
	}
	return false, nil
}

func listSum(_ *frame, r any, _ []any) (any, *errs.Error) {
	var si int64
	var sf float64
	isFloat := false
	for _, x := range r.([]any) {
		switch n := x.(type) {
		case int64:
			si += n
			sf += float64(n)
		case float64:
			sf += n
			isFloat = true
		default:
			return nil, errs.New("type_error", "sum needs a list of numbers, found a "+typeOf(x), "map the list to numbers first: xs.map((x) => x.price).sum()")
		}
	}
	if isFloat {
		return sf, nil
	}
	return si, nil
}

func listUnique(_ *frame, r any, _ []any) (any, *errs.Error) {
	out := []any{}
	for _, x := range r.([]any) {
		dup := false
		for _, y := range out {
			if deepEqual(x, y, 0) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, x)
		}
	}
	return out, nil
}

func listChunk(_ *frame, r any, a []any) (any, *errs.Error) {
	n, ok := a[0].(int64)
	if !ok || n < 1 {
		return nil, errs.New("type_error", "chunk needs a whole number of at least 1", "write xs.chunk(10)")
	}
	xs := r.([]any)
	out := []any{}
	for i := 0; i < len(xs); i += int(n) {
		out = append(out, append([]any{}, xs[i:min(i+int(n), len(xs))]...))
	}
	return out, nil
}

// ---- map / record ----

func objKeys(_ *frame, r any, _ []any) (any, *errs.Error) {
	o := r.(*value.Object)
	ks, _ := o.Entries()
	out := make([]any, len(ks))
	for i, k := range ks {
		out[i] = k
	}
	return out, nil
}

func objValues(_ *frame, r any, _ []any) (any, *errs.Error) {
	o := r.(*value.Object)
	_, vs := o.Entries()
	return vs, nil
}

func objHas(_ *frame, r any, a []any) (any, *errs.Error) {
	k, ok := a[0].(string)
	if !ok {
		return nil, argErr("has", "a str key", a[0])
	}
	_, has := r.(*value.Object).Get(k)
	return has, nil
}

func objGet(_ *frame, r any, a []any) (any, *errs.Error) {
	k, ok := a[0].(string)
	if !ok {
		return nil, argErr("get", "a str key", a[0])
	}
	if v, has := r.(*value.Object).Get(k); has {
		return v, nil
	}
	if len(a) == 2 {
		return a[1], nil
	}
	return nil, nil
}

func objMerge(_ *frame, r any, a []any) (any, *errs.Error) {
	other, ok := a[0].(*value.Object)
	if !ok {
		return nil, argErr("merge", "a record", a[0])
	}
	o := r.(*value.Object)
	out := value.NewObject()
	for _, o := range []*value.Object{o, other} {
		ks, vs := o.Entries()
		for i, k := range ks {
			out.Set(k, vs[i])
		}
	}
	return out, nil
}

func objWithout(_ *frame, r any, a []any) (any, *errs.Error) {
	drop, ok := a[0].(string)
	if !ok {
		return nil, argErr("without", "a str key", a[0])
	}
	o := r.(*value.Object)
	out := value.NewObject()
	ks, vs := o.Entries()
	for i, k := range ks {
		if k != drop {
			out.Set(k, vs[i])
		}
	}
	return out, nil
}
