package check

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/steps"
	"github.com/toxice/ostio-cli/internal/types"
)

// scope holds the names .as() made in one chain. A chain nested in it sees them; nothing outside does.
type scope struct {
	parent *scope
	names  map[string]types.Type
}

func newScope(p *scope) *scope { return &scope{parent: p, names: map[string]types.Type{}} }

func (s *scope) lookup(name string) (types.Type, bool) {
	for ; s != nil; s = s.parent {
		if t, ok := s.names[name]; ok {
			return t, true
		}
	}
	return nil, false
}

// env is what a part of a chain sees: the names, the type of _, and the values of _ outside the inner chains.
type env struct {
	sc    *scope
	it    types.Type
	outer []types.Type
}

// with is e with another _.
func (e env) with(it types.Type) env {
	e.it = it
	return e
}

// expr checks x and gives its type.
func (c *checker) expr(x ast.Expr, e env) types.Type {
	switch x := x.(type) {
	case *ast.Chain:
		e.sc = newScope(e.sc)
		return c.chain(x, e)
	case *ast.Step:
		return c.step(x, e, true)
	case *ast.Ref:
		return c.ref(x, e)
	case *ast.Lit:
		switch x.Value.(type) {
		case nil:
			return types.Null
		case bool:
			return types.Bool
		case int64:
			return types.Int
		case float64:
			return types.Float
		case time.Duration:
			return types.Duration
		}
	case *ast.Str:
		for _, p := range x.Parts {
			if p.X != nil {
				c.expr(p.X, e)
			}
		}
		return types.Str
	case *ast.List:
		items := make([]types.Type, len(x.Items))
		for i, it := range x.Items {
			items[i] = c.expr(it, e)
		}
		return &types.List{Elem: types.NewUnion(items...)}
	case *ast.Record:
		r := &types.Record{}
		for i, v := range x.Values {
			r.Fields = append(r.Fields, types.Field{Name: x.Keys[i], T: c.expr(v, e)})
		}
		return r
	case *ast.Binary:
		return c.binaryExpr(x, e)
	case *ast.Not:
		if t := c.expr(x.X, e); !can(t, "bool") && !c.lenient {
			c.add(x.X.P(), "type_error", "not needs a bool, not "+t.String(), "compare to get a bool, as in not (n > 0)")
		}
		return types.Bool
	case *ast.Block:
		e.sc = newScope(e.sc)
		for _, l := range x.Lets {
			t := c.expr(l.Value, e)
			c.bind(l.Pos, l.Name, t, e.sc)
		}
		if ch, ok := x.Body.(*ast.Chain); ok {
			return c.chain(ch, e)
		}
		return c.expr(x.Body, e)
	}
	return types.Any
}

func (c *checker) chain(ch *ast.Chain, e env) types.Type {
	var t types.Type
	prev := ""
	if s, ok := ch.Head.(*ast.Step); ok {
		t, prev = c.step(s, e, true), s.Name
	} else {
		t = c.expr(ch.Head, e)
	}
	for _, s := range ch.Steps {
		if !s.Field && s.Name == "when" && prev == "when" {
			c.add(s.Pos, "parse_error", "when cannot follow when: the second would test the first one's result", "merge them into one: when(cond, X, cond2, Y, else: Z)")
		}
		t = c.step(s, e.with(t), false)
		if s.Field {
			prev = ""
		} else {
			prev = s.Name
		}
	}
	return t
}

func (c *checker) ref(r *ast.Ref, e env) types.Type {
	var t types.Type
	named, isName := e.sc.lookup(r.Name)
	switch {
	case r.Name == "_":
		if c.shadowed(r, e) {
			return types.Any
		}
		t = e.it
	case r.Name == "input" && c.input != nil:
		t = c.input
	case isName:
		t = named
	case c.p.Secrets[r.Name]:
		c.leak(r.Pos, r.Name)
		return types.Any
	case c.p.Settings[r.Name] != nil:
		t = settingType(c.p.Settings[r.Name])
	case r.Name == "caller" && c.in != "hook" && c.in != "config":
		t = types.Str
	default:
		c.unknownRef(r, e.sc)
		return types.Any
	}
	for _, seg := range r.Path {
		t = c.field(t, seg, r.Pos)
	}
	return t
}

func settingType(s *ast.Setting) types.Type {
	switch s.Default.(type) {
	case int64:
		return types.Int
	case float64:
		return types.Float
	case bool:
		return types.Bool
	case time.Duration:
		return types.Duration
	}
	return types.Str
}

func (c *checker) unknownRef(r *ast.Ref, sc *scope) {
	var fix string
	switch a := c.p.Actions[r.Name]; {
	case r.Name == "caller":
		fix = "only actions, scripts and tests have a caller, not a hook or an api block; a script they call has one"
	case a != nil:
		fix = "call it with its arguments: " + c.example(a)
	case c.p.APIs[r.Name] != nil:
		fix = "an api name is only the first argument of GET, POST and the other HTTP steps, as in GET(" + r.Name + `, "/path")`
	default:
		var names []string
		for s := sc; s != nil; s = s.parent {
			for n := range s.names {
				names = append(names, n)
			}
		}
		for n := range c.p.Secrets {
			names = append(names, n)
		}
		for n := range c.p.Settings {
			names = append(names, n)
		}
		fix = didYouMean(r.Name, names, "name a value with .as("+r.Name+") before you use it")
	}
	c.add(r.Pos, "unknown_name", "unknown name "+r.Name, fix)
}

// example shows how to call a, with its required arguments.
func (c *checker) example(a *ast.Action) string {
	var args []string
	for _, f := range a.Input {
		if c.required(f) {
			args = append(args, f.Name+": value")
		}
	}
	if a.Kind == "hook" {
		args = []string{"tool: value"}
	}
	return a.Name + "(" + strings.Join(args, ", ") + ")"
}

// positional returns the unnamed arguments of s.
func positional(s *ast.Step) []ast.Expr {
	var out []ast.Expr
	for _, a := range s.Args {
		if a.Name == "" {
			out = append(out, a.Value) // nil for check(T)
		}
	}
	return out
}

// basicCall finds basic(U, P), which parses as an ordinary step call.
func basicCall(x ast.Expr) (*ast.Step, bool) {
	if ch, ok := x.(*ast.Chain); ok && len(ch.Steps) == 0 {
		x = ch.Head
	}
	s, ok := x.(*ast.Step)
	return s, ok && s.Name == "basic"
}

// step checks one step, field access, or action call with its options, and gives the type that flows on.
func (c *checker) step(s *ast.Step, e env, isHead bool) types.Type {
	if s.Field {
		return c.field(e.it, s.Name, s.Pos)
	}
	spec, ok := steps.Lookup(s.Name)
	out := types.Type(types.Any)
	switch a := c.p.Actions[s.Name]; {
	case ok && spec.Kind == steps.Option:
		c.add(s.Pos, "bad_option", s.Name+" has no step to change", "put it after the step it changes, as in GET(url)."+s.Name+"(...)")
		c.args(s, e)
		for _, o := range s.Opts {
			c.args(o, e)
		}
		return out
	case ok:
		out = c.builtin(s, spec, e, isHead)
	case s.Name == "basic":
		c.add(s.Pos, "unknown_name", "basic is not a step", "basic(USER, PASS) works only inside auth(...) or an api's auth =")
		c.args(s, e)
	case a != nil:
		out = c.call(s, a, e)
	default:
		names := steps.Names(steps.Effect, steps.Decision, steps.Pure)
		for n := range c.p.Actions {
			names = append(names, n)
		}
		c.add(s.Pos, "unknown_name", "unknown step "+s.Name, didYouMean(s.Name, names, "use a built-in step or the name of an action or script"))
		c.args(s, e)
	}
	return c.options(s, e, out)
}

func (c *checker) args(s *ast.Step, e env) {
	for _, a := range s.Args {
		c.expr(a.Value, e)
	}
}

// signature is how a built-in step or option is written, for a fix.
func signature(spec steps.Spec) string {
	form := map[string]string{
		"GET": "GET(url) or GET(api, path)", "HEAD": "HEAD(url) or HEAD(api, path)",
		"OPTIONS": "OPTIONS(url) or OPTIONS(api, path)", "DELETE": "DELETE(url) or DELETE(api, path)",
		"POST": "POST(url, body) or POST(api, path, body)", "PUT": "PUT(url, body) or PUT(api, path, body)",
		"PATCH": "PATCH(url, body) or PATCH(api, path, body)",
		"GRPC":  "GRPC(target, body)", "ASK": "ASK(url, message)", "TOOL": `TOOL("server/tool", args)`,
		"RUN": "RUN(program, [args])", "WRITE": "WRITE(path, text)", "KV": "KV(key, default)", "FAIL": `FAIL(code, message, fix: "...")`,
		"when": "when(condition, value, ..., else: value)", "header": "header(name, value)", "replace": "replace(old, new)",
		"retry": "retry(n) or retry(n, safe)", "catch": `catch(value) or catch("code", value)`,
	}
	if f, ok := form[spec.Name]; ok {
		return f
	}
	switch {
	case spec.Max == 0:
		return spec.Name + "()"
	case spec.Max < 0:
		return spec.Name + "(a, b, ...)"
	}
	return spec.Name + "(x)"
}

// counts checks the names and number of the arguments of a built-in step or option.
func (c *checker) counts(s *ast.Step, spec steps.Spec, min, max int) {
	for _, a := range s.Args {
		if a.Name != "" && !slices.Contains(spec.Named, a.Name) {
			c.add(a.Pos, "type_error", s.Name+" takes no argument named "+a.Name, "write "+signature(spec))
			return // the count would only repeat it
		}
	}
	if n := len(positional(s)); n < min || (max >= 0 && n > max) {
		c.add(s.Pos, "type_error", fmt.Sprintf("%s does not take %d arguments", s.Name, n), "write "+signature(spec))
	}
}

var decisions = steps.Names(steps.Decision)

// inner are the pure steps whose argument sees each item of a list as _.
var inner = []string{"map", "filter", "find", "any", "all", "sort_by"}

// conditions are the steps whose argument must be a bool, besides when's odd arguments.
var conditions = []string{"filter", "find", "any", "all"}

var httpVerbs = []string{"GET", "HEAD", "OPTIONS", "DELETE", "POST", "PUT", "PATCH"}

// builtin checks a built-in step and gives the type of its result.
func (c *checker) builtin(s *ast.Step, spec steps.Spec, e env, isHead bool) types.Type {
	pos := positional(s)
	min, max := spec.Min, spec.Max
	args := s.Args
	api, named, apiErr := c.p.APIFor(s)
	if apiErr != nil && !c.lenient {
		c.addErr(apiErr)
	}
	if slices.Contains(httpVerbs, s.Name) {
		max-- // the url form has no api name
		if named {
			min, max = min+1, max+1
			args = args[1:] // the api name is not a value
		} else if len(pos) > 0 {
			if r, ok := pos[0].(*ast.Ref); ok && len(r.Path) == 0 && !c.known(r.Name, e.sc) {
				max = -1 // the unknown name is the one thing to report
			}
		}
	}
	c.counts(s, spec, min, max)
	// a bare step starts from _, so the same rule covers a head
	if want := receivers[s.Name]; want != "" && !can(e.it, want) && !c.lenient {
		c.add(s.Pos, "type_error", s.Name+" cannot work on "+e.it.String(), s.Name+" needs a value that is "+strings.Join(strings.Fields(want), " or "))
	}
	if slices.Contains(decisions, s.Name) && c.in != "hook" {
		c.add(s.Pos, "bad_hook", s.Name+" is a hook decision", "use it in a hook block; in an action raise an error with FAIL(code, message)")
	}
	if slices.Contains(decisions, s.Name) && c.in == "hook" {
		if ok := decisionsOf[c.act.On]; ok != nil && !slices.Contains(ok, s.Name) {
			c.add(s.Pos, "bad_hook", s.Name+" cannot be decided on "+c.act.On, "use "+strings.Join(ok, " or ")+" in this hook")
		}
	}
	switch s.Name {
	case "as":
		c.as(s, e)
		return e.it
	case "check":
		var t types.Type = types.Any
		for _, a := range s.Args {
			c.typ(a.Type)
			t = c.typeOf(a.Type)
		}
		return t
	case "TOOL":
		if len(pos) == 2 {
			c.toolTarget(pos[0])
		}
	case "range":
		if !isHead {
			c.add(s.Pos, "parse_error", "range cannot follow a dot", "range(n) can only start a chain, as in range(3).map(...)")
		}
	}
	argEnv := e
	if slices.Contains(inner, s.Name) {
		argEnv = env{sc: e.sc, it: elem(e.it), outer: append(slices.Clone(e.outer), e.it)}
	}
	got := make([]types.Type, 0, len(args))
	var otherwise types.Type
	for _, a := range args {
		t := c.expr(a.Value, argEnv)
		if a.Name == "else" {
			otherwise = t
		} else if a.Name == "" {
			// a truthy guess would hide bugs, so a condition is a bool or nothing
			cond := s.Name == "when" && len(got)%2 == 0 && len(positional(s)) > 1 || slices.Contains(conditions, s.Name)
			if cond && !can(t, "bool") && !c.lenient {
				c.add(a.Value.P(), "type_error", "a condition of "+s.Name+" must be a bool, not "+t.String(), "compare to get a bool, as in _ != null or _ > 0")
			}
			got = append(got, t)
		}
	}
	i := 0
	for _, a := range args {
		if a.Name == "" && i < len(got) {
			c.argument(s.Name, i, a.Value, got[i])
			i++
		} else if a.Name == "fix" && s.Name == "FAIL" && !c.lenient {
			if x, ok := bare(a.Value).(*ast.Lit); ok {
				c.add(x.P(), "type_error", "FAIL needs text for fix", `write fix: "..."`)
			}
		}
	}
	if api != nil && len(args) > 0 {
		c.apiPath(args[0].Value)
	}
	arg := func(i int) types.Type {
		if i < len(got) {
			return got[i]
		}
		return types.Any
	}

	switch s.Name {
	case "GRPC":
		if len(pos) == 2 && len(got) >= 2 {
			return c.grpc(s, pos, got, e)
		}
		return types.Any
	case "LLM":
		if t, ok := c.p.LLMType(c.act, s); ok {
			return t
		}
		return types.Str
	case "then":
		return arg(0)
	case "tap", "SAVE", "LOG":
		return e.it
	case "when":
		if len(got) >= 2 && len(got)%2 != 0 {
			c.add(s.Pos, "type_error", "a condition of when has no value", "give pairs of condition and value, then else: for the rest")
		}
		if otherwise == nil {
			otherwise = e.it
		}
		results := []types.Type{otherwise}
		for i := 1; i < len(got); i += 2 {
			results = append(results, got[i])
		}
		return types.NewUnion(results...)
	case "matches":
		if len(pos) == 1 {
			if str, ok := pos[0].(*ast.Str); ok {
				if text, whole := literal(str); whole {
					if _, err := regexp.Compile(text); err != nil {
						c.add(str.Pos, "validation_error", "bad pattern: "+err.Error(), "fix the regular expression")
					}
				}
			}
		}
		return types.Bool
	case "map":
		return &types.List{Elem: arg(0)}
	case "filter", "sort_by", "reverse", "unique", "take":
		return &types.List{Elem: elem(e.it)}
	case "find", "first", "min", "max":
		return types.NewUnion(elem(e.it), types.Null)
	case "last":
		if len(got) > 0 {
			return &types.List{Elem: elem(e.it)}
		}
		return types.NewUnion(elem(e.it), types.Null)
	case "sum":
		if t := elem(e.it); t == types.Int || t == types.Float {
			return t
		}
	case "append":
		if can(e.it, "list") {
			return &types.List{Elem: types.NewUnion(elem(e.it), arg(0))}
		}
	case "or":
		left := e.it
		if o, ok := left.(*types.Optional); ok {
			left = o.Inner
		} else if left == types.Null {
			left = types.Never
		}
		return types.NewUnion(left, arg(0))
	case "range":
		return &types.List{Elem: types.Int}
	case "keys", "split":
		return &types.List{Elem: types.Str}
	case "values":
		if m, ok := e.it.(*types.Map); ok {
			return &types.List{Elem: m.Elem}
		}
		return &types.List{Elem: types.Any}
	case "len":
		return types.Int
	case "any", "all", "contains", "starts_with", "ends_with":
		return types.Bool
	case "join", "text", "trim", "lower", "upper", "replace", "RUN", "READ", "WRITE", "NOW", "UUID":
		return types.Str
	case "FAIL":
		for i := 0; i < len(pos) && i < 2; i++ {
			if str, ok := pos[i].(*ast.Str); ok {
				if code, whole := literal(str); i == 0 && whole && !errs.Snake.MatchString(code) && !c.lenient {
					c.add(str.Pos, "type_error", "the error code of FAIL must be snake_case, got "+strconv.Quote(code), `write FAIL("not_found", "message")`)
				}
			} else if i < len(got) && !fits(got[i], []string{"str"}) && !c.lenient {
				c.add(pos[i].P(), "type_error", "FAIL needs text, got "+got[i].String(), `write FAIL("code", "message")`)
			}
		}
		return types.Never
	}
	return types.Any // what comes from outside, or depends on a path
}

func (c *checker) known(name string, sc *scope) bool {
	_, named := sc.lookup(name)
	return name == "_" || name == "input" || name == "caller" || named || c.p.Secrets[name] || c.p.Settings[name] != nil
}

// toolTarget checks what the text of a TOOL target already says (design 5.4).
func (c *checker) toolTarget(x ast.Expr) {
	str, ok := x.(*ast.Str)
	if !ok || len(str.Parts) == 0 || str.Parts[0].X != nil {
		return
	}
	text, whole := literal(str)
	if !whole {
		text = str.Parts[0].Text
	}
	server, tool, cut := strings.Cut(text, "/")
	switch {
	case whole && (server == "" || tool == ""):
		c.add(str.Pos, "type_error", "TOOL needs a target like server/tool", `write TOOL("files/read_file", {path: p})`)
	case cut && c.p.MCPs[server] == nil:
		var names []string
		for n := range c.p.MCPs {
			names = append(names, n)
		}
		c.add(str.Pos, "unknown_name", "there is no mcp server "+strconv.Quote(server), didYouMean(server, names, `declare it: mcp "`+server+`" { stdio = "command" }`))
	}
}

// literal is the text of a string with no {...}.
func literal(s *ast.Str) (string, bool) {
	var b strings.Builder
	for _, p := range s.Parts {
		if p.X != nil {
			return "", false
		}
		b.WriteString(p.Text)
	}
	return b.String(), true
}

// as adds a name to the chain's scope.
func (c *checker) as(s *ast.Step, e env) {
	if len(s.Args) != 1 {
		return // counts reported it
	}
	r, ok := s.Args[0].Value.(*ast.Ref)
	if !ok || len(r.Path) > 0 || s.Args[0].Name != "" {
		c.add(s.Args[0].Pos, "type_error", "as needs a bare name", "write .as(name)")
		return
	}
	c.bind(r.Pos, r.Name, e.it, e.sc)
}

// bind validates and records a name bound by .as(name) or let name = expr in sc.
func (c *checker) bind(pos errs.Pos, name string, t types.Type, sc *scope) {
	spec, isStep := steps.Lookup(name)
	_, taken := sc.names[name]
	switch {
	case (isStep && (spec.Kind == steps.Effect || spec.Kind == steps.Decision)) || name == "_" || name == "input" || name == "caller" || c.p.Actions[name] != nil || c.p.APIs[name] != nil ||
		c.p.Secrets[name] || c.p.Settings[name] != nil:
		c.add(pos, "bad_name", name+" already means something else", "choose another name")
		return
	case taken:
		c.add(pos, "duplicate_name", "the name "+name+" is already used in this chain", "use a new name, or keep one "+name)
	}
	sc.names[name] = t
}

// call checks a call of an action, script or hook: every argument is named.
func (c *checker) call(s *ast.Step, a *ast.Action, e env) types.Type {
	if a.Kind == "hook" && c.in != "test" {
		c.add(s.Pos, "unknown_name", a.Name+" is a hook, and only a test can call a hook", "a hook runs on the harness's events; move the shared part into a script")
		c.args(s, e)
		return types.Any
	}
	params, byName := []string{}, map[string]bool{}
	want := map[string]types.Type{}
	for _, f := range a.Input {
		params = append(params, f.Name)
		want[f.Name] = c.typeOf(f.Type)
	}
	if a.Kind == "hook" {
		params = hookInput
	}
	write := "write " + c.example(a)
	bad := func(pos errs.Pos, msg, fix string) {
		if !c.anyArgs {
			c.add(pos, "type_error", msg, fix)
		}
	}
	for _, arg := range s.Args {
		got := c.expr(arg.Value, e)
		if t := want[arg.Name]; t != nil {
			c.expect(arg.Value, got, t, "the input "+arg.Name+" of "+a.Name)
		}
		switch {
		case arg.Name == "":
			bad(arg.Pos, a.Name+" takes its arguments by name", write)
		case !slices.Contains(params, arg.Name):
			bad(arg.Pos, a.Name+" has no input "+arg.Name, didYouMean(arg.Name, slices.Clone(params), write))
		case byName[arg.Name]:
			bad(arg.Pos, a.Name+" got "+arg.Name+" twice", "pass "+arg.Name+" once")
		}
		byName[arg.Name] = true
	}
	if len(positional(s)) == 0 { // else the missing names are those positional arguments
		for _, f := range a.Input {
			if c.required(f) && !byName[f.Name] {
				bad(s.Pos, a.Name+": missing argument "+f.Name, write)
			}
		}
	}
	if a.Kind == "hook" {
		return types.Any
	}
	return c.typeOf(a.Output)
}

var effectsWithRetry = "an effect step such as GET or an action call"

// options checks the options hung on s: each one once (see optionKey), and only where it works.
func (c *checker) options(s *ast.Step, e env, out types.Type) types.Type {
	if len(s.Opts) == 0 {
		return out
	}
	spec, builtin := steps.Lookup(s.Name)
	allowed := spec.Options
	if !builtin {
		if c.p.Actions[s.Name] == nil {
			allowed = steps.Names(steps.Option) // an unknown step is already reported
		} else {
			allowed = []string{"retry", "timeout", "catch"}
		}
	}
	seen := map[string]bool{}
	for _, o := range s.Opts {
		os, _ := steps.Lookup(o.Name)
		key := optionKey(o)
		switch {
		case seen[key]:
			c.add(o.Pos, "bad_option", o.Name+" is given twice on "+s.Name, "give "+o.Name+" once")
		case !slices.Contains(allowed, o.Name):
			c.add(o.Pos, "bad_option", s.Name+" takes no "+o.Name, optionFix(s.Name, o.Name))
		case o.Name == "retry" && !o.Safe && builtin && !spec.Plain, o.Name == "retry" && !o.Safe && !builtin:
			n := "n"
			if args := positional(o); len(args) > 0 {
				if l, ok := args[0].(*ast.Lit); ok {
					if v, ok := l.Value.(int64); ok {
						n = strconv.FormatInt(v, 10)
					}
				}
			}
			if len(positional(o)) < 2 {
				c.add(o.Pos, "bad_option", "a plain retry could repeat the writes of "+s.Name, "write retry("+n+", safe) if repeating it is harmless, or remove it")
			}
		}
		seen[key] = key != ""
		switch t := c.option(o, os, e); {
		case o.Name == "catch":
			out = types.NewUnion(out, t)
		case o.Name == "raw":
			out = types.Any
		}
	}
	return out
}

// optionKey is what may stand only once on a step: the option, but for header each name and for catch each
// code (design 5.2a). It is "" when the text does not say which, as for a header name built at run time.
func optionKey(o *ast.Step) string {
	pos := positional(o)
	if o.Name != "header" && (o.Name != "catch" || len(pos) != 2) {
		return o.Name // catch(X) without a code too
	}
	if len(pos) == 2 {
		if str, ok := pos[0].(*ast.Str); ok {
			if text, whole := literal(str); whole {
				if o.Name == "header" {
					text = strings.ToLower(text)
				}
				return o.Name + " " + text
			}
		}
	}
	return ""
}

func optionFix(step, option string) string {
	switch option {
	case "retry":
		if step == "ASK" || step == "KV" || step == "SAVE" {
			return "remove retry: " + step + " cannot be repeated safely or has nothing to retry"
		}
		return "put retry directly after the effect step it repeats, as in map(GET(_).retry(2))"
	case "timeout":
		return "timeout follows " + effectsWithRetry + "; wrap a longer chain in a script and put timeout on its call"
	case "catch":
		return "catch follows " + effectsWithRetry + ", then or map"
	}
	var on []string
	for _, n := range steps.Names(steps.Effect, steps.Pure) {
		if sp, _ := steps.Lookup(n); slices.Contains(sp.Options, option) {
			on = append(on, n)
		}
	}
	return option + " works only after " + strings.Join(on, ", ")
}

// option checks the arguments of one option, and gives the type a catch can produce.
func (c *checker) option(o *ast.Step, spec steps.Spec, e env) types.Type {
	c.counts(o, spec, spec.Min, spec.Max)
	pos := positional(o)
	switch o.Name {
	case "retry":
		if len(pos) > 1 {
			c.add(o.Pos, "type_error", "the second argument of retry can only be safe", "write retry(n) or retry(n, safe)")
			return types.Any
		}
	case "catch":
		if len(pos) == 2 {
			str, ok := pos[0].(*ast.Str)
			if ok {
				_, ok = literal(str)
			}
			if !ok {
				c.add(pos[0].P(), "type_error", "the error code of catch must be a literal", `write catch("code", value)`)
			}
		}
		var t types.Type = types.Any
		for _, a := range o.Args {
			t = c.expr(a.Value, e.with(types.Any)) // _ is the error record
		}
		return t
	case "auth":
		if len(pos) == 1 {
			c.auth(pos[0], e)
			return types.Any
		}
	case "header":
		if len(pos) == 2 {
			if t := c.expr(pos[0], e); !fits(t, []string{"str"}) && !c.lenient {
				c.add(pos[0].P(), "type_error", "header needs the name as a str, got "+t.String(), `write header("X-Name", value)`)
			}
			c.headerValue(pos[1])
			c.sink(pos[1], e)
			return types.Any
		}
	case "env":
		if len(pos) == 1 {
			if r, ok := pos[0].(*ast.Record); ok {
				for _, v := range r.Values {
					c.headerValue(v)
					c.sink(v, e)
				}
				return types.Any
			}
		}
	}
	for i, a := range o.Args {
		c.argument(o.Name, i, a.Value, c.expr(a.Value, e))
	}
	return types.Any
}
