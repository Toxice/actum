package check

import (
	"fmt"
	"sort"
	"strings"

	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
)

// The tables below mirror internal/interp (modules.go, call.go, methods.go): names, argument counts and named
// arguments. They give the checker the shape of every built-in, so a typo or a wrong call is caught before a run.

type bi struct {
	min, max int
	named    []string
	ret      types.Type
}

var (
	httpNamed = []string{"headers", "query", "auth"}
	// runResult is what run() returns: {code, out, err} plus .json().
	runResult = &types.Record{Fields: []types.Field{{Name: "code", T: types.Int}, {Name: "out", T: types.Str}, {Name: "err", T: types.Str}}}
	strList   = &types.List{Elem: types.Str}

	mods = map[string]map[string]bi{
		"http": {
			"get": {1, 2, httpNamed, types.Any}, "put": {1, 2, httpNamed, types.Any}, "post": {1, 2, httpNamed, types.Any},
			"patch": {1, 2, httpNamed, types.Any}, "delete": {1, 2, httpNamed, types.Any}, "request": {2, 3, httpNamed, types.Any},
		},
		"fs":    {"read": {1, 1, nil, types.Str}, "write": {2, 2, nil, types.Any}, "list": {1, 1, nil, strList}, "exists": {1, 1, nil, types.Bool}},
		"store": {"get": {1, 2, nil, types.Any}, "set": {2, 2, nil, types.Any}, "update": {2, 3, nil, types.Any}, "delete": {1, 1, nil, types.Any}, "keys": {0, 1, nil, strList}},
		"json":  {"parse": {1, 1, nil, types.Any}, "stringify": {1, 1, []string{"pretty"}, types.Str}},
		"time":  {"now": {0, 0, nil, types.Str}, "format": {2, 2, nil, types.Str}, "parse": {1, 1, nil, types.Str}, "add": {2, 2, nil, types.Str}},
		"llm":   {"ask": {1, 1, []string{"as", "model", "system", "max_tokens"}, types.Str}},
	}
	globalFns = map[string]bi{
		"env": {1, 2, nil, types.Any}, "log": {1, 2, nil, types.Any}, "uuid": {0, 0, nil, types.Str},
		"par": {2, 2, []string{"limit"}, &types.List{Elem: types.Any}}, "run": {1, 2, []string{"stdin", "env", "cwd", "timeout"}, runResult},
		"basic": {2, 2, nil, types.Secret},
	}

	// method name -> {min, max} arguments
	strM  = map[string][2]int{"len": {0, 0}, "lower": {0, 0}, "upper": {0, 0}, "trim": {0, 0}, "split": {1, 1}, "contains": {1, 1}, "starts_with": {1, 1}, "ends_with": {1, 1}, "replace": {2, 2}, "slice": {1, 2}, "to_int": {0, 0}, "to_float": {0, 0}}
	listM = map[string][2]int{"len": {0, 0}, "map": {1, 1}, "filter": {1, 1}, "find": {1, 1}, "any": {1, 1}, "all": {1, 1}, "sort_by": {1, 1}, "reverse": {0, 0}, "first": {0, 0}, "last": {0, 0}, "slice": {1, 2}, "join": {1, 1}, "contains": {1, 1}, "sum": {0, 0}, "unique": {0, 0}, "chunk": {1, 1}}
	objM  = map[string][2]int{"keys": {0, 0}, "values": {0, 0}, "has": {1, 1}, "get": {1, 2}, "merge": {1, 1}, "without": {1, 1}}
	anyM  = map[string][2]int{"to_json": {0, 0}, "type_name": {0, 0}}
)

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// namesInScope lists everything a bare name could mean here.
func (c *checker) namesInScope(sc *scope) []string {
	var out []string
	for s := sc; s != nil; s = s.parent {
		out = append(out, keysOf(s.m)...)
	}
	out = append(out, keysOf(mods)...)
	out = append(out, keysOf(globalFns)...)
	return append(out, keysOf(c.p.MCPs)...)
}

// ident resolves a bare name. A secret read from outside the current lambda is a capture.
func (c *checker) ident(n *ast.Ident, sc *scope) types.Type {
	if s := sc.lookup(n.Name); s != nil {
		if hasSecret(s.t) && s.depth < c.cx.lambda {
			c.add(n.Pos, "secret_leak", "the secret "+n.Name+" is captured by a lambda", "use for instead of a lambda, or pass it to a fn with a param typed secret: fn get(u: str, k: secret)")
		}
		return s.t
	}
	if _, ok := mods[n.Name]; ok {
		return types.Any
	}
	if _, ok := globalFns[n.Name]; ok {
		return types.Any
	}
	if _, ok := c.p.MCPs[n.Name]; ok {
		return types.Any
	}
	c.add(n.Pos, "unknown_name", "unknown name "+n.Name, didYouMean(n.Name, c.namesInScope(sc), "names in scope"))
	return types.Any
}

// call checks one call. pre is the left side of a pipe, which is the first argument.
func (c *checker) call(n *ast.Call, sc *scope, pre ast.Expr) types.Type {
	args := n.Args
	if pre != nil {
		args = append([]ast.Expr{pre}, args...)
	}
	switch fn := n.Fn.(type) {
	case *ast.Ident:
		if s := sc.lookup(fn.Name); s != nil {
			if s.sig != nil {
				return c.userCall(n, s.sig, args, sc)
			}
			return c.valueCall(n, c.ident(fn, sc), args, sc)
		}
		if b, ok := globalFns[fn.Name]; ok {
			return c.builtinCall(n, fn.Name, b, args, sc)
		}
		c.ident(fn, sc) // reports the unknown name
		return c.plainArgs(n, args, sc)
	case *ast.Field:
		if id, ok := fn.X.(*ast.Ident); ok && sc.lookup(id.Name) == nil {
			if m, ok := mods[id.Name]; ok {
				b, ok := m[fn.Name]
				if !ok {
					c.add(fn.Pos, "unknown_name", "unknown function "+id.Name+"."+fn.Name, didYouMean(fn.Name, keysOf(m), id.Name+" functions"))
					return c.plainArgs(n, args, sc)
				}
				return c.builtinCall(n, id.Name+"."+fn.Name, b, args, sc)
			}
			if _, ok := c.p.MCPs[id.Name]; ok {
				return c.mcpCall(n, id.Name, fn.Name, args, sc)
			}
		}
		return c.methodCall(n, fn, args, sc)
	}
	return c.valueCall(n, c.val(n.Fn, sc, "called"), args, sc)
}

// plainArgs checks the arguments of a call whose callee is unknown.
func (c *checker) plainArgs(n *ast.Call, args []ast.Expr, sc *scope) types.Type {
	for _, a := range args {
		c.argExpr(a, sc, "passed to a call", nil)
	}
	for _, nm := range n.Named {
		c.argExpr(nm.Value, sc, "passed to a call", nil)
	}
	return types.Any
}

// argExpr evaluates an argument that may be a lambda (given hints for its params). A secret is a leak.
func (c *checker) argExpr(e ast.Expr, sc *scope, how string, hints []types.Type) types.Type {
	if lam, ok := e.(*ast.Lambda); ok {
		return c.lambda(lam, sc, hints)
	}
	return c.val(e, sc, how)
}

func (c *checker) valueCall(n *ast.Call, ft types.Type, args []ast.Expr, sc *scope) types.Type {
	for _, a := range args {
		c.argExpr(a, sc, "passed to a call", nil)
	}
	for _, nm := range n.Named {
		c.argExpr(nm.Value, sc, "passed to a call", nil)
	}
	switch t := unwrap(ft).(type) {
	case *types.Func:
		if len(args) != len(t.Params) {
			c.add(n.Pos, "type_error", fmt.Sprintf("this function takes %d arguments, got %d", len(t.Params), len(args)), "match the parameter list")
		}
		return t.Ret
	default:
		if known(t) {
			c.add(n.Pos, "type_error", "cannot call a "+t.String(), "only fns, actions, lambdas and built-ins can be called")
		}
	}
	return types.Any
}

func paramIndex(ps []ast.Param, name string) int {
	for i, p := range ps {
		if p.Name == name {
			return i
		}
	}
	return -1
}

func (c *checker) userCall(n *ast.Call, s *sig, args []ast.Expr, sc *scope) types.Type {
	what := s.kind + " " + s.name
	if len(args) > len(s.params) {
		c.add(n.Pos, "type_error", fmt.Sprintf("%s takes %d arguments, got %d", what, len(s.params), len(args)), "remove the extra arguments")
	}
	got := map[string]bool{}
	for i, e := range args {
		var pt types.Type
		if i < len(s.params) {
			pt = s.types[i]
			got[s.params[i].Name] = true
		}
		c.userArg(e, pt, what, sc)
	}
	for _, nm := range n.Named {
		i := paramIndex(s.params, nm.Name)
		if i < 0 {
			names := make([]string, len(s.params))
			for j, p := range s.params {
				names[j] = p.Name
			}
			c.add(nm.Pos, "unknown_name", what+" has no param "+nm.Name, didYouMean(nm.Name, names, "params"))
			c.userArg(nm.Value, nil, what, sc)
			continue
		}
		if got[nm.Name] {
			c.add(nm.Pos, "type_error", what+" got "+nm.Name+" twice", "pass each argument once")
		}
		got[nm.Name] = true
		c.userArg(nm.Value, s.types[i], what, sc)
	}
	for _, p := range s.params {
		_, optional := p.Type.(*ast.OptionalType)
		if !got[p.Name] && p.Default == nil && !optional {
			c.add(n.Pos, "type_error", what+": missing argument "+p.Name, "pass "+p.Name+": <value>")
		}
	}
	return s.ret
}

// userArg checks one argument against its param. A param typed secret is the one place a secret may go.
func (c *checker) userArg(e ast.Expr, pt types.Type, what string, sc *scope) {
	if hasSecret(pt) {
		if t := c.expr(e, sc); !hasSecret(t) && known(t) {
			c.add(e.P(), "type_error", "the param of "+what+" is a secret, got "+t.String(), "pass a declared secret")
		}
		return
	}
	t := c.argExpr(e, sc, "passed to "+what+", whose param is not typed secret", nil)
	c.expect(e, t, pt, "the argument to "+what)
}

func (c *checker) builtinCall(n *ast.Call, name string, b bi, args []ast.Expr, sc *scope) types.Type {
	if len(args) < b.min || len(args) > b.max {
		want := fmt.Sprint(b.min)
		if b.min != b.max {
			want = fmt.Sprintf("%d to %d", b.min, b.max)
		}
		c.add(n.Pos, "type_error", fmt.Sprintf("%s takes %s arguments, got %d", name, want, len(args)), "check the call against the module list in the language guide")
	}
	how := "passed to " + name + ", which is not a place for a secret"
	switch {
	case name == "log":
		how = "logged"
	case name == "llm.ask":
		how = "sent to the LLM"
	case strings.HasPrefix(name, "store."):
		how = "stored"
	}
	isHTTP := strings.HasPrefix(name, "http.")
	ts := make([]types.Type, len(args))
	for i, e := range args {
		switch {
		case name == "basic":
			ts[i] = c.expr(e, sc) // basic(USER, PASS) is a place a secret may go
		case name == "par" && i == 1:
			var hints []types.Type
			if l, ok := unwrap(ts[0]).(*types.List); ok {
				hints = []types.Type{l.Elem}
			}
			ts[i] = c.argExpr(e, sc, how, hints)
		default:
			ts[i] = c.argExpr(e, sc, how, nil)
		}
	}
	var asT types.Type
	for _, nm := range n.Named {
		switch {
		case !contains(b.named, nm.Name):
			c.add(nm.Pos, "unknown_name", "unknown argument "+nm.Name+" for "+name, didYouMean(nm.Name, b.named, name+" arguments"))
			c.val(nm.Value, sc, how)
		case nm.Name == "as":
			if ta, ok := nm.Value.(*ast.TypeArg); ok {
				asT = c.typ(ta.T)
			}
		case isHTTP && nm.Name == "auth":
			if t := c.expr(nm.Value, sc); !hasSecret(t) && known(t) {
				c.add(nm.Value.P(), "type_error", "auth: needs a secret or basic(USER, PASS), got "+t.String(), "declare `secret NAME` and write auth: NAME")
			}
		case isHTTP && nm.Name == "headers", name == "run" && nm.Name == "env":
			c.sinkRecord(nm.Value, sc, how, true)
		case isHTTP && nm.Name == "query":
			c.sinkRecord(nm.Value, sc, "put into the URL", false)
		default:
			c.val(nm.Value, sc, how)
		}
	}
	c.checkPerms(n.Pos, name, args)
	if name == "env" && len(args) > 0 {
		if s, ok := litStr(args[0]); ok && (c.p.Secrets[s] || s == "ANTHROPIC_API_KEY") {
			c.leak(args[0].P(), "turned into plain text by env()")
		}
	}
	switch {
	case name == "llm.ask" && asT != nil:
		return asT
	case name == "par":
		if len(ts) == 2 {
			if f, ok := ts[1].(*types.Func); ok {
				return &types.List{Elem: f.Ret}
			}
		}
	}
	return b.ret
}

// sinkRecord evaluates a record literal given as headers: or env:, whose values may be secrets. Any other
// expression is checked as a plain value.
func (c *checker) sinkRecord(e ast.Expr, sc *scope, how string, allowSecret bool) {
	rec, ok := e.(*ast.RecordLit)
	if !ok {
		c.val(e, sc, how)
		return
	}
	for _, f := range rec.Fields {
		if allowSecret {
			c.expr(f.Value, sc)
		} else {
			c.val(f.Value, sc, how)
		}
	}
}

func (c *checker) mcpCall(n *ast.Call, server, tool string, args []ast.Expr, sc *scope) types.Type {
	call := server + "." + tool
	if len(args) > 1 || len(n.Named) > 0 {
		c.add(n.Pos, "type_error", call+" takes one record of arguments", "write "+call+"({name: value}), with no named arguments")
	}
	for _, a := range args {
		c.val(a, sc, "sent to an mcp tool")
	}
	for _, nm := range n.Named {
		c.val(nm.Value, sc, "sent to an mcp tool")
	}
	c.checkPerms(n.Pos, "mcp:"+server, args)
	return types.Any
}

// methodCall checks recv.name(args) against the built-in methods of the receiver's type (spec 5.7).
func (c *checker) methodCall(n *ast.Call, fn *ast.Field, args []ast.Expr, sc *scope) types.Type {
	rt := c.expr(fn.X, sc)
	if hasSecret(rt) {
		c.leak(fn.X.P(), "copied out by a method call")
		for _, a := range args {
			c.expr(a, sc)
		}
		return types.Any
	}
	recv := unwrap(rt)
	var tables []map[string][2]int
	kind := recv.String()
	switch recv.(type) {
	case *types.List:
		tables = []map[string][2]int{listM, anyM}
	case *types.Map, *types.Record:
		tables = []map[string][2]int{objM, anyM}
	case *types.Enum:
		tables, kind = []map[string][2]int{strM, anyM}, "str"
	default:
		switch recv {
		case types.Str:
			tables = []map[string][2]int{strM, anyM}
		case types.Any:
			tables, kind = []map[string][2]int{strM, listM, objM, anyM}, "any"
		default:
			tables = []map[string][2]int{anyM}
		}
	}
	arity, found := [2]int{}, false
	var names []string
	for _, t := range tables {
		names = append(names, keysOf(t)...)
		if a, ok := t[fn.Name]; ok && !found {
			arity, found = a, true
		}
	}
	if recv == runResult && fn.Name == "json" {
		arity, found = [2]int{0, 0}, true
	}
	if !found {
		if recv == runResult {
			names = append(names, "json")
		}
		c.add(fn.Pos, "unknown_name", "unknown method "+fn.Name+" on "+kind, didYouMean(fn.Name, names, kind+" methods"))
	} else if len(args) < arity[0] || len(args) > arity[1] {
		c.add(n.Pos, "type_error", fmt.Sprintf("%s.%s takes %d to %d arguments, got %d", kind, fn.Name, arity[0], arity[1], len(args)), "check the method list in the language guide")
	}
	var hints []types.Type
	if l, ok := recv.(*types.List); ok && contains([]string{"map", "filter", "find", "any", "all", "sort_by"}, fn.Name) {
		hints = []types.Type{l.Elem}
	}
	var fnRet types.Type = types.Any
	for _, a := range args {
		if f, ok := c.argExpr(a, sc, "passed to ."+fn.Name+"()", hints).(*types.Func); ok {
			fnRet = f.Ret
		}
	}
	for _, nm := range n.Named {
		c.val(nm.Value, sc, "passed to ."+fn.Name+"()")
	}
	if !found {
		return types.Any
	}
	return methodRet(recv, fn.Name, fnRet)
}

func methodRet(recv types.Type, name string, fnRet types.Type) types.Type {
	switch name {
	case "to_json", "type_name":
		return types.Str
	}
	switch r := recv.(type) {
	case *types.List:
		switch name {
		case "len":
			return types.Int
		case "map":
			return &types.List{Elem: fnRet}
		case "filter", "sort_by", "reverse", "slice", "unique":
			return r
		case "find", "first", "last":
			return &types.Optional{Inner: r.Elem}
		case "any", "all", "contains":
			return types.Bool
		case "join":
			return types.Str
		case "sum":
			if r.Elem == types.Int || r.Elem == types.Float {
				return r.Elem
			}
		case "chunk":
			return &types.List{Elem: r}
		}
	case *types.Map:
		switch name {
		case "keys":
			return strList
		case "values":
			return &types.List{Elem: r.Elem}
		case "has":
			return types.Bool
		case "get":
			return r.Elem
		case "merge", "without":
			return r
		}
	case *types.Record:
		switch name {
		case "keys":
			return strList
		case "has":
			return types.Bool
		}
	case *types.Enum:
		return methodRet(types.Str, name, fnRet)
	}
	if recv == types.Str {
		switch name {
		case "len", "to_int":
			return types.Int
		case "lower", "upper", "trim", "replace", "slice":
			return types.Str
		case "split":
			return strList
		case "contains", "starts_with", "ends_with":
			return types.Bool
		case "to_float":
			return types.Float
		}
	}
	return types.Any
}

func (c *checker) lambda(n *ast.Lambda, sc *scope, hints []types.Type) types.Type {
	saved, rets := c.cx.ret, c.cx.rets
	var seen []types.Type
	c.cx.ret, c.cx.rets = nil, &seen
	c.cx.lambda++
	defer func() { c.cx.lambda--; c.cx.ret, c.cx.rets = saved, rets }()
	ls := newScope(sc)
	pts := make([]types.Type, len(n.Params))
	for i, p := range n.Params {
		switch {
		case p.Type != nil:
			pts[i] = c.typ(p.Type)
		case i < len(hints) && hints[i] != nil:
			pts[i] = hints[i]
		default:
			pts[i] = types.Any
		}
		ls.declare(p.Name, pts[i], c.cx.lambda)
	}
	var ret types.Type = types.Any
	if n.Body != nil {
		ret = c.val(n.Body, ls, "returned from a lambda")
	} else {
		c.stmts(n.Block.Stmts, ls)
		ret = unify(seen)
	}
	return &types.Func{Params: pts, Ret: ret}
}
