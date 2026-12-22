package interp

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/value"
)

func (f *frame) eval(x ast.Expr, env *value.Env) (any, *errs.Error) {
	v, err := f.eval1(x, env)
	if err != nil && err.Where == "" {
		err.Where = x.P().String()
	}
	return v, err
}

func (f *frame) eval1(x ast.Expr, env *value.Env) (any, *errs.Error) {
	switch n := x.(type) {
	case *ast.IntLit:
		return n.Val, nil
	case *ast.FloatLit:
		return n.Val, nil
	case *ast.BoolLit:
		return n.Val, nil
	case *ast.NullLit:
		return nil, nil
	case *ast.DurationLit:
		return n.D, nil
	case *ast.StrText:
		return n.Text, nil
	case *ast.StrLit:
		var b strings.Builder
		for _, p := range n.Parts {
			v, err := f.eval(p, env)
			if err != nil {
				return nil, err
			}
			b.WriteString(toStr(v))
		}
		return b.String(), nil
	case *ast.ListLit:
		out := make([]any, 0, len(n.Items))
		for _, it := range n.Items {
			v, err := f.eval(it, env)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case *ast.RecordLit:
		o := value.NewObject()
		for _, fl := range n.Fields {
			v, err := f.eval(fl.Value, env)
			if err != nil {
				return nil, err
			}
			o.Set(fl.Key, v)
		}
		return o, nil
	case *ast.Ident:
		return f.ident(n, env)
	case *ast.Field:
		return f.field(n, env)
	case *ast.Index:
		return f.index(n, env)
	case *ast.Call:
		return f.evalCall(n, env, nil)
	case *ast.Pipe:
		l, err := f.eval(n.L, env)
		if err != nil {
			return nil, err
		}
		return f.evalCall(n.R, env, []any{l})
	case *ast.Unary:
		return f.unary(n, env)
	case *ast.Binary:
		return f.binary(n, env)
	case *ast.Lambda:
		names := make([]string, len(n.Params))
		for i, p := range n.Params {
			names[i] = p.Name
		}
		return &value.Func{Params: names, Body: n, Env: env, Name: "lambda", Kind: "lambda"}, nil
	case *ast.As:
		v, err := f.eval(n.X, env)
		if err != nil {
			return nil, err
		}
		t, terr := types.FromAST(n.T, f.rt.Prog.Types)
		if terr != nil {
			return nil, terr
		}
		return types.Validate(t, v, "$")
	case *ast.TypeArg: // the value of `as:`; llm.ask uses it in Task 8
		return types.FromAST(n.T, f.rt.Prog.Types)
	}
	return nil, errs.New("internal_error", fmt.Sprintf("unknown expression %T", x), "report this as a bug in actum")
}

func (f *frame) ident(n *ast.Ident, env *value.Env) (any, *errs.Error) {
	if v, ok := env.Lookup(n.Name); ok {
		return v, nil
	}
	p := f.rt.Prog
	if f.isolated {
		if a, ok := p.Actions[n.Name]; ok {
			return &value.Func{Params: paramNames(a.Params), Body: a, Name: a.Name, Kind: "action"}, nil
		}
		return nil, unknown("name", n.Name, append(env.Names(), mapKeys(p.Actions)...))
	}
	if p.Secrets[n.Name] {
		s, ok := f.rt.Secrets[n.Name]
		if !ok {
			return nil, errs.New("missing_secret", "the secret "+n.Name+" is not set", "set "+n.Name+" in the environment or in .env next to "+entryName(p))
		}
		return value.NewSecret(n.Name, s), nil
	}
	if fn, ok := p.Fns[n.Name]; ok {
		return &value.Func{Params: paramNames(fn.Params), Body: fn, Name: fn.Name, Kind: "fn"}, nil
	}
	if a, ok := p.Actions[n.Name]; ok {
		return &value.Func{Params: paramNames(a.Params), Body: a, Name: a.Name, Kind: "action"}, nil
	}
	cands := append(env.Names(), mapKeys(p.Secrets)...)
	cands = append(append(cands, mapKeys(p.Fns)...), mapKeys(p.Actions)...)
	return nil, unknown("name", n.Name, cands)
}

func paramNames(ps []ast.Param) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

func (f *frame) field(n *ast.Field, env *value.Env) (any, *errs.Error) {
	x, err := f.eval(n.X, env)
	if err != nil {
		return nil, err
	}
	switch o := x.(type) {
	case nil:
		if n.NullSafe {
			return nil, nil
		}
		return nil, errs.New("null_access", "cannot read field "+n.Name+" of null", "use ?. for null instead of an error: x?."+n.Name+", or give a default: x?."+n.Name+" ?? default")
	case *value.Object:
		v, _ := o.Get(n.Name)
		return v, nil
	}
	return nil, errs.New("type_error", "cannot read field "+n.Name+" of a "+typeOf(x), "fields exist on records only; to call a method write ."+n.Name+"(...)")
}

func (f *frame) index(n *ast.Index, env *value.Env) (any, *errs.Error) {
	x, err := f.eval(n.X, env)
	if err != nil {
		return nil, err
	}
	i, err := f.eval(n.I, env)
	if err != nil {
		return nil, err
	}
	switch b := x.(type) {
	case nil:
		return nil, nullOrType(x, "index into")
	case []any:
		idx, ok := i.(int64)
		if !ok {
			return nil, errs.New("type_error", "a list index must be an int, got "+typeOf(i), "use a whole number")
		}
		if idx < 0 || int(idx) >= len(b) {
			return nil, indexErr(idx, len(b))
		}
		return b[idx], nil
	case string:
		idx, ok := i.(int64)
		if !ok {
			return nil, errs.New("type_error", "a str index must be an int, got "+typeOf(i), "use a whole number")
		}
		r := []rune(b)
		if idx < 0 || int(idx) >= len(r) {
			return nil, indexErr(idx, len(r))
		}
		return string(r[idx]), nil
	case *value.Object:
		k, ok := i.(string)
		if !ok {
			return nil, errs.New("type_error", "a record key must be a str, got "+typeOf(i), "use a string key")
		}
		v, _ := b.Get(k)
		return v, nil
	}
	return nil, nullOrType(x, "index into")
}

func (f *frame) unary(n *ast.Unary, env *value.Env) (any, *errs.Error) {
	v, err := f.eval(n.X, env)
	if err != nil {
		return nil, err
	}
	if n.Op == "not" {
		b, ok := v.(bool)
		if !ok {
			return nil, errs.New("type_error", "not needs a bool, got "+typeOf(v), "compare explicitly, for example x == null")
		}
		return !b, nil
	}
	switch x := v.(type) {
	case int64:
		return -x, nil
	case float64:
		return -x, nil
	case time.Duration:
		return -x, nil
	}
	return nil, errs.New("type_error", "cannot negate a "+typeOf(v), "- works on numbers and durations")
}

func (f *frame) binary(n *ast.Binary, env *value.Env) (any, *errs.Error) {
	l, err := f.eval(n.L, env)
	if err != nil {
		return nil, err
	}
	switch n.Op {
	case "??":
		if l != nil {
			return l, nil
		}
		return f.eval(n.R, env)
	case "and", "or":
		lb, ok := l.(bool)
		if !ok {
			return nil, errs.New("type_error", n.Op+" needs bool operands, got "+typeOf(l), "compare explicitly, for example x != null")
		}
		if lb == (n.Op == "or") { // false and _, true or _
			return lb, nil
		}
		r, err := f.eval(n.R, env)
		if err != nil {
			return nil, err
		}
		if _, ok := r.(bool); !ok {
			return nil, errs.New("type_error", n.Op+" needs bool operands, got "+typeOf(r), "compare explicitly, for example x != null")
		}
		return r, nil
	}
	r, err := f.eval(n.R, env)
	if err != nil {
		return nil, err
	}
	return binop(n.Op, l, r)
}

func binop(op string, l, r any) (any, *errs.Error) {
	switch op {
	case "==":
		return deepEqual(l, r, 0), nil
	case "!=":
		return !deepEqual(l, r, 0), nil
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
			return nil, errs.New("type_error", "% works on int only, got "+typeOf(l)+" and "+typeOf(r), "use math on ints, or convert with a whole-number step first")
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
	_, ls := l.(string)
	_, rs := r.(string)
	if op == "+" && (ls || rs) {
		return nil, errs.New("type_error", fmt.Sprintf("cannot add %s and %s", typeOf(l), typeOf(r)), `build text with interpolation instead: "total: {n}"`)
	}
	return nil, errs.New("type_error", fmt.Sprintf("cannot use %s on %s and %s", op, typeOf(l), typeOf(r)), "both sides must be numbers (or both str, or both list for +)")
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

// compare orders two numbers, two strings or two durations.
func compare(l, r any) (int, *errs.Error) {
	if lf, ok := toFloat(l); ok {
		if rf, ok := toFloat(r); ok {
			li, lInt := l.(int64)
			ri, rInt := r.(int64)
			if lInt && rInt {
				return cmpOrd(li, ri), nil
			}
			return cmpOrd(lf, rf), nil
		}
	}
	switch a := l.(type) {
	case string:
		if b, ok := r.(string); ok {
			return cmpOrd(a, b), nil
		}
	case time.Duration:
		if b, ok := r.(time.Duration); ok {
			return cmpOrd(a, b), nil
		}
	}
	return 0, errs.New("type_error", fmt.Sprintf("cannot compare %s and %s", typeOf(l), typeOf(r)), "compare two numbers, two str or two durations")
}

func cmpOrd[T int64 | float64 | string | time.Duration](a, b T) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// deepEqual is the == of Actum: structural, and 1 == 1.0.
// tooLargeText stands in for a value whose JSON passes the 10 MB budget; %v would walk it path by path.
const tooLargeText = "<value larger than 10 MB>"

func deepEqual(a, b any, depth int) bool {
	switch a.(type) {
	case []any, *value.Object:
		return deepEq(a, b, depth, map[[2]any]bool{})
	}
	return deepEq(a, b, depth, nil)
}

// deepEq remembers the container pairs already proven equal, so two different values that share parts
// (a = [a, a] built twice) compare in linear time.
func deepEq(a, b any, depth int, proven map[[2]any]bool) bool {
	if depth > value.MaxDepth {
		return false // too deep, or a cycle
	}
	switch x := a.(type) {
	case nil:
		return b == nil
	case int64:
		switch y := b.(type) {
		case int64:
			return x == y
		case float64:
			return float64(x) == y
		}
		return false
	case float64:
		if y, ok := toFloat(b); ok {
			return x == y
		}
		return false
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		if len(x) == 0 || &x[0] == &y[0] {
			return true // the same list, or both empty
		}
		key := [2]any{&x[0], &y[0]} // relies on lists never sharing a backing array without being the same list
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
	case value.Secret:
		y, ok := b.(value.Secret)
		return ok && x.Reveal() == y.Reveal()
	case string, bool, time.Duration, *value.Func:
		return a == b
	}
	return false
}

// toStr is how a value reads inside "{...}" interpolation and join().
func toStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return fmtFloat(x)
	case bool:
		return strconv.FormatBool(x)
	case time.Duration:
		return value.FormatDuration(x)
	case value.Secret:
		return x.String()
	case *value.Func:
		return "<" + x.Kind + " " + x.Name + ">"
	}
	b, err := value.Marshal(v)
	if err != nil {
		if err == value.ErrTooLarge {
			return tooLargeText
		}
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func fmtFloat(x float64) string {
	if a := math.Abs(x); a != 0 && (a < 1e-6 || a >= 1e21) {
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	return strconv.FormatFloat(x, 'f', -1, 64)
}
