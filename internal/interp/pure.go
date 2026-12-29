package interp

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/steps"
	"github.com/toxice/ostio-cli/internal/types"
	"github.com/toxice/ostio-cli/internal/value"
)

func init() { effects["FAIL"] = fail }

func fail(f *frame, s *ast.Step) (any, *errs.Error) {
	var code, msg string
	fix := "check the inputs of the call"
	targets := map[string]*string{"": &code, "fix": &fix}
	for _, a := range s.Args {
		v, err := f.eval(a.Value)
		if err != nil {
			return nil, err
		}
		text, ok := v.(string)
		if !ok {
			return nil, errs.New("type_error", "FAIL needs text, got "+typeOf(v), `write FAIL("code", "message", fix: "...")`)
		}
		*targets[a.Name] = text
		targets[""] = &msg // the second positional argument
	}
	if !errs.Snake.MatchString(code) {
		return nil, errs.New("type_error", "the error code of FAIL must be snake_case, got "+strconv.Quote(code), `write FAIL("not_found", "message")`)
	}
	return nil, errs.New(code, msg, fix)
}

// item runs x with v as _.
func (f *frame) item(x ast.Expr, v any) (any, *errs.Error) {
	g := *f
	g.it = v
	return g.eval(x)
}

// test is item for a condition, which must be a bool.
func (f *frame) test(step string, x ast.Expr, v any) (bool, *errs.Error) {
	got, err := f.item(x, v)
	if err != nil {
		return false, err
	}
	b, ok := got.(bool)
	if !ok {
		return false, place(errs.New("type_error", "a condition of "+step+" must be a bool, got "+typeOf(got), "compare to get a bool, as in _ != null or _ > 0"), x.P())
	}
	return b, nil
}

// wrong is the error of a step used on the wrong kind of value.
func wrong(step, want string, got any) *errs.Error {
	fix := "use " + step + " on a " + want
	if got == nil {
		fix = "replace a null first, as in .or([]) or .or(\"\")"
	}
	return errs.New("type_error", step+" needs a "+want+", got "+typeOf(got), fix)
}

// on is _ as the type a step needs.
func on[T any](f *frame, step, want string) (T, *errs.Error) {
	v, ok := f.it.(T)
	if !ok {
		return v, wrong(step, want, f.it)
	}
	return v, nil
}

// arg evaluates argument i of s as the type the step needs.
func arg[T any](f *frame, s *ast.Step, i int, want string) (T, *errs.Error) {
	v, err := f.eval(s.Args[i].Value)
	if err != nil {
		var zero T
		return zero, err
	}
	x, ok := v.(T)
	if !ok {
		return x, errs.New("type_error", s.Name+" needs "+want+" as its argument, got "+typeOf(v), "pass "+want)
	}
	return x, nil
}

// count is a whole argument that is not negative.
func (f *frame) count(s *ast.Step) (int, *errs.Error) {
	n, err := arg[int64](f, s, 0, "a whole number")
	if err == nil && n < 0 {
		err = errs.New("type_error", s.Name+" needs a number that is 0 or more, got "+strconv.FormatInt(n, 10), "pass 0 or more")
	}
	return int(min(n, math.MaxInt32)), err
}

// stringList makes parts a list value, counting its items.
func (f *frame) stringList(parts []string) (any, *errs.Error) {
	if err := f.charge(len(parts)); err != nil {
		return nil, err
	}
	out := make([]any, len(parts))
	for i, p := range parts {
		out[i] = p
	}
	return out, nil
}

// pure runs a lowercase step on _. It never changes _: a step that builds a list or record makes a new one.
func (f *frame) pure(s *ast.Step) (any, *errs.Error) {
	spec, _ := steps.Lookup(s.Name)
	if len(s.Args) < spec.Min || spec.Max >= 0 && len(s.Args) > spec.Max+len(spec.Named) {
		return nil, errs.New("type_error", fmt.Sprintf("%s does not take %d arguments", s.Name, len(s.Args)), "check the step list in the language guide")
	}
	switch s.Name {
	case "then":
		return f.eval(s.Args[0].Value)
	case "tap":
		_, err := f.eval(s.Args[0].Value)
		return f.it, err
	case "as":
		r, ok := s.Args[0].Value.(*ast.Ref)
		if !ok {
			return nil, errs.New("type_error", "as needs a bare name", "write .as(name)")
		}
		if f.names.names == nil {
			f.names.names = map[string]any{}
		}
		f.names.names[r.Name] = f.it
		return f.it, nil
	case "when":
		return f.when(s)
	case "check":
		t, err := types.FromAST(s.Args[0].Type, f.rt.Prog.Types)
		if err != nil {
			return nil, err
		}
		return types.Validate(t, f.it, "$")
	case "or":
		if f.it != nil {
			return f.it, nil
		}
		return f.eval(s.Args[0].Value)
	case "range":
		n, err := f.count(s)
		if err != nil {
			return nil, err
		}
		if err := f.charge(n); err != nil {
			return nil, err
		}
		out := make([]any, n)
		for i := range out {
			out[i] = int64(i)
		}
		return out, nil
	case "map", "filter", "find", "any", "all", "sort_by", "reverse", "first", "last", "take", "sum", "min", "max", "unique", "append", "join":
		return f.listStep(s)
	case "len":
		switch x := f.it.(type) {
		case string:
			return int64(utf8.RuneCountInString(x)), nil
		case []any:
			return int64(len(x)), nil
		case *value.Object:
			return int64(x.Len()), nil
		}
		return nil, wrong("len", "str, list or record", f.it)
	case "get":
		path, err := arg[string](f, s, 0, "a path in quotes")
		if err != nil {
			return nil, err
		}
		v := f.it
		for _, seg := range strings.Split(path, ".") {
			switch x := v.(type) {
			case *value.Object:
				v, _ = x.Get(seg)
			case []any:
				v = at(x, seg)
			default:
				v = nil
			}
		}
		return v, nil
	case "pick", "omit", "merge", "keys", "values":
		return f.recordStep(s)
	case "json":
		text, err := on[string](f, "json", "str")
		if err != nil {
			return nil, err
		}
		if err := f.bytes(len(text)); err != nil {
			return nil, err
		}
		v, jerr := value.Unmarshal([]byte(text))
		if jerr != nil {
			return nil, errs.New("validation_error", "the text is not JSON: "+jerr.Error(), "check that the text is complete JSON")
		}
		return v, nil
	case "text":
		if x, ok := f.it.(string); ok {
			return x, nil
		}
		b, merr := value.Marshal(f.it)
		if merr != nil {
			return nil, value.AsErr(merr, errs.New("type_error", "cannot turn this value into JSON: "+merr.Error(), "use plain values"))
		}
		return string(b), f.bytes(len(b))
	case "contains":
		if xs, ok := f.it.([]any); ok {
			want, err := f.eval(s.Args[0].Value)
			if err != nil {
				return nil, err
			}
			return slices.ContainsFunc(xs, func(x any) bool { return deepEqual(x, want) }), nil
		}
	}
	return f.textStep(s)
}

func (f *frame) textStep(s *ast.Step) (any, *errs.Error) {
	text, err := on[string](f, s.Name, "str")
	if err != nil {
		return nil, err
	}
	args := make([]string, len(s.Args))
	for i := range s.Args {
		if args[i], err = arg[string](f, s, i, "a str"); err != nil {
			return nil, err
		}
	}
	size := len(text)
	if s.Name == "replace" { // a short text can grow huge: count before building
		size += strings.Count(text, args[0]) * len(args[1])
	}
	if err := f.bytes(size); err != nil {
		return nil, err
	}
	switch s.Name {
	case "trim":
		return strings.TrimSpace(text), nil
	case "lower":
		return strings.ToLower(text), nil
	case "upper":
		return strings.ToUpper(text), nil
	case "split":
		if len(args) == 0 {
			return f.stringList(strings.Fields(text))
		}
		return f.stringList(strings.Split(text, args[0]))
	case "contains":
		return strings.Contains(text, args[0]), nil
	case "starts_with":
		return strings.HasPrefix(text, args[0]), nil
	case "ends_with":
		return strings.HasSuffix(text, args[0]), nil
	case "replace":
		return strings.ReplaceAll(text, args[0], args[1]), nil
	case "matches":
		re, rerr := regexp.Compile(args[0])
		if rerr != nil {
			return nil, errs.New("validation_error", "bad pattern: "+rerr.Error(), "fix the regular expression")
		}
		return re.MatchString(text), nil
	}
	return nil, errs.New("internal_error", s.Name+" is not built", "report this as a bug in ostio")
}

// when tries its pairs in order, all with the same _.
func (f *frame) when(s *ast.Step) (any, *errs.Error) {
	var pairs []ast.Expr
	var otherwise ast.Expr
	for _, a := range s.Args {
		if a.Name == "else" {
			otherwise = a.Value
		} else {
			pairs = append(pairs, a.Value)
		}
	}
	if len(pairs)%2 != 0 {
		return nil, errs.New("type_error", "a condition of when has no value", "give pairs of condition and value, then else: for the rest")
	}
	for i := 0; i < len(pairs); i += 2 {
		ok, err := f.test("when", pairs[i], f.it)
		if err != nil {
			return nil, err
		}
		if ok {
			return f.eval(pairs[i+1])
		}
	}
	if otherwise != nil {
		return f.eval(otherwise)
	}
	return f.it, nil
}

func (f *frame) listStep(s *ast.Step) (any, *errs.Error) {
	xs, err := on[[]any](f, s.Name, "list")
	if err != nil {
		return nil, err
	}
	var x ast.Expr
	if len(s.Args) > 0 {
		x = s.Args[0].Value
	}
	switch s.Name {
	case "map":
		return f.mapStep(s, xs)
	case "filter", "find", "any", "all":
		out := []any{}
		for _, v := range xs {
			if err := f.charge(1); err != nil {
				return nil, err
			}
			ok, err := f.test(s.Name, x, v)
			if err != nil {
				return nil, err
			}
			switch {
			case s.Name == "all" && !ok:
				return false, nil
			case s.Name == "any" && ok:
				return true, nil
			case s.Name == "find" && ok:
				return v, nil
			case s.Name == "filter" && ok:
				out = append(out, v)
			}
		}
		switch s.Name {
		case "filter":
			return out, nil
		case "find":
			return nil, nil
		}
		return s.Name == "all", nil
	case "sort_by":
		return f.sortBy(x, xs)
	case "first":
		if len(xs) == 0 {
			return nil, nil
		}
		return xs[0], nil
	case "last":
		if x == nil {
			if len(xs) == 0 {
				return nil, nil
			}
			return xs[len(xs)-1], nil
		}
		n, err := f.count(s)
		if err != nil {
			return nil, err
		}
		return f.copied(xs[len(xs)-min(n, len(xs)):])
	case "take":
		n, err := f.count(s)
		if err != nil {
			return nil, err
		}
		return f.copied(xs[:min(n, len(xs))])
	case "reverse":
		out, err := f.copied(xs)
		if err == nil {
			slices.Reverse(out)
		}
		return out, err
	case "append":
		v, err := f.eval(x)
		if err != nil {
			return nil, err
		}
		if err := f.charge(len(xs) + 1); err != nil {
			return nil, err
		}
		return append(append(make([]any, 0, len(xs)+1), xs...), v), nil
	case "join":
		sep, err := arg[string](f, s, 0, "a str separator")
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		for i, v := range xs {
			part := toStr(v)
			if i > 0 {
				part = sep + part
			}
			if err := f.bytes(len(part)); err != nil {
				return nil, err
			}
			b.WriteString(part)
		}
		return b.String(), nil
	case "sum":
		var total any = int64(0)
		for _, v := range xs {
			if _, ok := toFloat(v); !ok {
				return nil, wrong("sum", "list of numbers", v)
			}
			if total, err = binop("+", total, v); err != nil {
				return nil, err
			}
		}
		return total, nil
	case "min", "max":
		var best any
		for i, v := range xs {
			if i == 0 {
				best = v
			}
			c, err := compare(v, best)
			if err != nil {
				return nil, err
			}
			if s.Name == "min" && c < 0 || s.Name == "max" && c > 0 {
				best = v
			}
		}
		return best, nil
	case "unique":
		seen, out := map[string]bool{}, []any{}
		for _, v := range xs {
			var b strings.Builder
			if !canon(&b, v, 0) {
				return nil, errs.New("too_large", "an item is larger than 10 MB, or nested too deeply", "compare smaller values, for example map to an id first")
			}
			if err := f.charge(1 + b.Len()/100); err != nil {
				return nil, err
			}
			if !seen[b.String()] {
				seen[b.String()] = true
				out = append(out, v)
			}
		}
		return out, nil
	}
	return nil, errs.New("internal_error", s.Name+" is not built", "report this as a bug in ostio")
}

// copied is a new list with the items of xs, so no two lists share memory.
func (f *frame) copied(xs []any) ([]any, *errs.Error) {
	if err := f.charge(len(xs)); err != nil {
		return nil, err
	}
	return append([]any{}, xs...), nil
}

// hasEffect reports that x does something outside, so map runs its items in parallel.
func (f *frame) hasEffect(x ast.Expr) bool {
	found := false
	ast.Walk(x, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok && !s.Field {
			spec, builtin := steps.Lookup(s.Name)
			found = found || builtin && spec.Kind == steps.Effect || !builtin && f.rt.Prog.Actions[s.Name] != nil
		}
	})
	return found
}

func (f *frame) limit(s *ast.Step) (int, *errs.Error) {
	for _, o := range s.Opts {
		if o.Name == "limit" && len(o.Args) == 1 {
			n, err := arg[int64](f, o, 0, "a whole number of at least 1")
			if err == nil && n < 1 {
				err = errs.New("type_error", "limit must be at least 1", "write limit(8)")
			}
			return int(min(n, maxLive)), err
		}
	}
	return 8, nil
}

// mapStep runs the items in order, up to limit at once. After a failure no new item starts, the running ones
// finish, and the lowest item that failed gives the error.
func (f *frame) mapStep(s *ast.Step, xs []any) (any, *errs.Error) {
	x := s.Args[0].Value
	limit, err := f.limit(s)
	if err != nil {
		return nil, err
	}
	if err := f.charge(len(xs)); err != nil {
		return nil, err
	}
	// each item is its own scope: a key it takes is free again when it ends
	each := func(v any) (any, *errs.Error) {
		g := *f
		g.holds = &holds{parent: f.holds}
		defer g.holds.release()
		return g.item(x, v)
	}
	out := make([]any, len(xs))
	if !f.hasEffect(x) || f.ordered() {
		for i, v := range xs {
			if err := f.check(); err != nil {
				return nil, err
			}
			if out[i], err = each(v); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	var (
		wg     sync.WaitGroup
		failed atomic.Bool
		stop   *errs.Error
	)
	fails := make([]*errs.Error, len(xs))
	sem := make(chan struct{}, limit)
	for i, v := range xs {
		sem <- struct{}{}
		if stop = f.check(); stop != nil || failed.Load() {
			break
		}
		one := func() {
			defer func() { <-sem }()
			out[i], fails[i] = guard(func() (any, *errs.Error) { return each(v) })
			if fails[i] != nil {
				failed.Store(true)
			}
		}
		if f.live.Add(1) > maxLive { // nested maps must not multiply goroutines without end
			one()
			f.live.Add(-1)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer f.live.Add(-1)
			one()
		}()
	}
	wg.Wait()
	for _, e := range fails {
		if e != nil {
			return nil, e
		}
	}
	if stop != nil {
		return nil, stop
	}
	return out, nil
}

// rank orders values of different kinds: null, false and true, numbers, durations, strings.
func rank(v any) int {
	switch v.(type) {
	case nil:
		return 0
	case bool:
		return 1
	case int64, float64:
		return 2
	case time.Duration:
		return 3
	case string:
		return 4
	}
	return -1
}

func (f *frame) sortBy(x ast.Expr, xs []any) (any, *errs.Error) {
	type pair struct{ key, v any }
	ps := make([]pair, len(xs))
	for i, v := range xs {
		if err := f.charge(1); err != nil {
			return nil, err
		}
		key, err := f.item(x, v)
		if err != nil {
			return nil, err
		}
		if rank(key) < 0 {
			return nil, errs.New("type_error", "sort_by cannot order a "+typeOf(key), "sort by a number, a str or a bool, as in sort_by(_.name)")
		}
		ps[i] = pair{key, v}
	}
	slices.SortStableFunc(ps, func(a, b pair) int {
		if r := cmp.Compare(rank(a.key), rank(b.key)); r != 0 {
			return r
		}
		if t, ok := a.key.(bool); ok {
			return cmp.Compare(toStr(t), toStr(b.key)) // "false" < "true"
		}
		c, _ := compare(a.key, b.key) // same rank: only null cannot be compared, and it equals itself
		return c
	})
	out := make([]any, len(ps))
	for i, p := range ps {
		out[i] = p.v
	}
	return out, nil
}

// canon writes v so that two values are == exactly when their text is the same. false means too big or deep.
func canon(b *strings.Builder, v any, depth int) bool {
	if depth > value.MaxDepth || b.Len() > value.MaxJSONBytes {
		return false
	}
	switch x := v.(type) {
	case []any:
		b.WriteByte('[')
		for _, e := range x {
			if !canon(b, e, depth+1) {
				return false
			}
			b.WriteByte(',')
		}
		b.WriteByte(']')
	case *value.Object:
		ks, _ := x.Entries()
		slices.Sort(ks)
		b.WriteByte('{')
		for _, k := range ks {
			b.WriteString(strconv.Quote(k))
			e, _ := x.Get(k)
			if !canon(b, e, depth+1) {
				return false
			}
			b.WriteByte(',')
		}
		b.WriteByte('}')
	case string:
		b.WriteString(strconv.Quote(x))
	case time.Duration:
		fmt.Fprintf(b, "d%d", x)
	case float64:
		if x == math.Trunc(x) && x >= -(1<<63) && x < 1<<63 { // as the int it equals; -0.0 is 0
			b.WriteString(strconv.FormatInt(int64(x), 10))
		} else {
			b.WriteString(toStr(x))
		}
	default:
		b.WriteString(toStr(x))
	}
	return true
}

func (f *frame) recordStep(s *ast.Step) (any, *errs.Error) {
	o, err := on[*value.Object](f, s.Name, "record")
	if err != nil {
		return nil, err
	}
	if err := f.charge(o.Len()); err != nil {
		return nil, err
	}
	ks, vs := o.Entries()
	switch s.Name {
	case "keys":
		return f.stringList(ks)
	case "values":
		return vs, nil
	}
	out := value.NewObject()
	if s.Name == "merge" {
		other, err := arg[*value.Object](f, s, 0, "a record")
		if err != nil {
			return nil, err
		}
		for i, k := range ks {
			out.Set(k, vs[i])
		}
		oks, ovs := other.Entries()
		if err := f.charge(len(oks)); err != nil {
			return nil, err
		}
		for i, k := range oks {
			out.Set(k, ovs[i])
		}
		return out, nil
	}
	named := map[string]bool{}
	for i := range s.Args {
		k, err := arg[string](f, s, i, "a field name in quotes")
		if err != nil {
			return nil, err
		}
		named[k] = true
	}
	for i, k := range ks {
		if named[k] == (s.Name == "pick") {
			out.Set(k, vs[i])
		}
	}
	return out, nil
}

// ---- operators ----

func (f *frame) binary(x *ast.Binary) (any, *errs.Error) {
	l, err := f.eval(x.L)
	if err != nil {
		return nil, err
	}
	if x.Op == "and" || x.Op == "or" {
		lb, ok := l.(bool)
		if ok && lb == (x.Op == "or") { // false and _, true or _
			return lb, nil
		}
		var r any = l
		if ok {
			if r, err = f.eval(x.R); err != nil {
				return nil, err
			}
		}
		if _, isBool := r.(bool); !isBool {
			return nil, errs.New("type_error", x.Op+" needs bool operands, got "+typeOf(r), `compare to get a bool, as in x != null; use .or() to replace a null`)
		}
		return r, nil
	}
	r, err := f.eval(x.R)
	if err != nil {
		return nil, err
	}
	return f.operate(x.Op, l, r)
}

// operate is binop with what + builds counted first: joining a value to itself doubles it.
func (f *frame) operate(op string, l, r any) (any, *errs.Error) {
	var err *errs.Error
	if op == "+" {
		switch a := l.(type) {
		case string:
			if b, ok := r.(string); ok {
				err = f.bytes(len(a) + len(b))
			}
		case []any:
			if b, ok := r.([]any); ok {
				err = f.charge(len(a) + len(b))
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return binop(op, l, r)
}

// Binary applies an operator other than and/or to two values; the test runner uses it to show both sides.
func Binary(op string, l, r any) (any, *errs.Error) { return binop(op, l, r) }

func binop(op string, l, r any) (any, *errs.Error) {
	switch op {
	case "==":
		return deepEqual(l, r), nil
	case "!=":
		return !deepEqual(l, r), nil
	case "<", "<=", ">", ">=":
		c, err := compare(l, r)
		if err != nil {
			return nil, err
		}
		switch op {
		case "<":
			return c < 0, nil
		case "<=":
			return c <= 0, nil
		case ">":
			return c > 0, nil
		}
		return c >= 0, nil
	}
	if op == "+" {
		switch a := l.(type) {
		case string:
			if b, ok := r.(string); ok {
				return a + b, nil
			}
		case []any:
			if b, ok := r.([]any); ok {
				return append(append(make([]any, 0, len(a)+len(b)), a...), b...), nil
			}
		}
	}
	if a, ok := l.(time.Duration); ok {
		if b, ok := r.(time.Duration); ok && (op == "+" || op == "-") {
			if op == "+" {
				return a + b, nil
			}
			return a - b, nil
		}
	}
	li, lInt := l.(int64)
	ri, rInt := r.(int64)
	if lInt && rInt {
		switch op {
		case "+":
			return li + ri, nil
		case "-":
			return li - ri, nil
		case "*":
			return li * ri, nil
		case "/", "%":
			if ri == 0 {
				return nil, errs.New("type_error", "division by zero", "check the divisor before dividing")
			}
			if op == "/" {
				return li / ri, nil
			}
			return li % ri, nil
		}
	}
	lf, lok := toFloat(l)
	rf, rok := toFloat(r)
	if lok && rok {
		switch op {
		case "%":
			return nil, errs.New("type_error", "% works on int only, got "+typeOf(l)+" and "+typeOf(r), "use % on two int values")
		case "+":
			return lf + rf, nil
		case "-":
			return lf - rf, nil
		case "*":
			return lf * rf, nil
		case "/":
			if rf == 0 {
				return nil, errs.New("type_error", "division by zero", "check the divisor before dividing")
			}
			return lf / rf, nil
		}
	}
	return nil, errs.New("type_error", fmt.Sprintf("cannot use %s on %s and %s", op, typeOf(l), typeOf(r)),
		`both sides must be numbers (+ also joins two str or two lists); build text as "total: {n}"`)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

// cmpIntFloat compares exactly: float64(i) alone would round an int past 2^53. Rounding never changes the
// order, so only when the two are equal after it is there more to ask, and then f is a whole number.
func cmpIntFloat(i int64, f float64) int {
	if c := cmp.Compare(float64(i), f); c != 0 {
		return c
	}
	if f >= 1<<63 {
		return -1
	}
	return cmp.Compare(i, int64(f))
}

// compare orders two numbers, two strings or two durations.
func compare(l, r any) (int, *errs.Error) {
	li, lInt := l.(int64)
	ri, rInt := r.(int64)
	if lInt && rInt {
		return cmp.Compare(li, ri), nil
	}
	if lf, ok := toFloat(l); ok {
		if rf, ok := toFloat(r); ok {
			switch {
			case lInt:
				return cmpIntFloat(li, rf), nil
			case rInt:
				return -cmpIntFloat(ri, lf), nil
			}
			return cmp.Compare(lf, rf), nil
		}
	}
	switch a := l.(type) {
	case string:
		if b, ok := r.(string); ok {
			return cmp.Compare(a, b), nil
		}
	case time.Duration:
		if b, ok := r.(time.Duration); ok {
			return cmp.Compare(a, b), nil
		}
	}
	return 0, errs.New("type_error", fmt.Sprintf("cannot compare %s and %s", typeOf(l), typeOf(r)), "compare two numbers, two str or two durations")
}

// deepEqual is ==: structural, and 1 == 1.0.
func deepEqual(a, b any) bool {
	switch a.(type) {
	case []any, *value.Object:
		return deepEq(a, b, 0, map[[2]any]bool{})
	}
	return deepEq(a, b, 0, nil)
}

// deepEq remembers the container pairs already proven equal, so two different values that share parts
// compare in linear time. A list is told apart by its first element and length: no step shares a backing array.
func deepEq(a, b any, depth int, proven map[[2]any]bool) bool {
	if depth > value.MaxDepth {
		return false
	}
	switch x := a.(type) {
	case nil:
		return b == nil
	case int64:
		if y, ok := b.(int64); ok {
			return x == y
		}
		y, ok := b.(float64)
		return ok && cmpIntFloat(x, y) == 0
	case float64:
		if y, ok := b.(int64); ok {
			return cmpIntFloat(y, x) == 0
		}
		y, ok := b.(float64)
		return ok && x == y
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		if len(x) == 0 || &x[0] == &y[0] {
			return true
		}
		key := [2]any{&x[0], &y[0]}
		if proven[key] {
			return true
		}
		for i := range x {
			if !deepEq(x[i], y[i], depth+1, proven) {
				return false
			}
		}
		proven[key] = true
		return true
	case *value.Object:
		y, ok := b.(*value.Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		if x == y || proven[[2]any{x, y}] {
			return true
		}
		ks, vs := x.Entries()
		for i, k := range ks {
			yv, has := y.Get(k)
			if !has || !deepEq(vs[i], yv, depth+1, proven) {
				return false
			}
		}
		proven[[2]any{x, y}] = true
		return true
	case string, bool, time.Duration:
		return a == b
	}
	return false
}

// toStr is how a value reads inside "{...}" and join().
func toStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		if a := math.Abs(x); a != 0 && (a < 1e-6 || a >= 1e21) {
			return strconv.FormatFloat(x, 'g', -1, 64)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case time.Duration:
		return value.FormatDuration(x)
	case value.Secret:
		return x.String()
	}
	b, err := value.Marshal(v)
	if err != nil {
		return "<value larger than 10 MB>" // %v would walk a repeating value path by path
	}
	return string(b)
}

// typeOf names the runtime type of v.
func typeOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case int64:
		return "int"
	case float64:
		return "float"
	case string:
		return "str"
	case []any:
		return "list"
	case *value.Object:
		return "record"
	case time.Duration:
		return "duration"
	case value.Secret:
		return "secret"
	}
	return fmt.Sprintf("%T", v)
}
