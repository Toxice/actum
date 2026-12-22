package check

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/steps"
)

// scope holds the names .as() made in one chain. A chain nested in it sees them; nothing outside does.
type scope struct {
	parent *scope
	names  map[string]bool
}

func newScope(p *scope) *scope { return &scope{parent: p, names: map[string]bool{}} }

func (s *scope) has(name string) bool {
	for ; s != nil; s = s.parent {
		if s.names[name] {
			return true
		}
	}
	return false
}

func (c *checker) expr(x ast.Expr, sc *scope) {
	switch x := x.(type) {
	case *ast.Chain:
		c.chain(x, newScope(sc))
	case *ast.Step:
		c.step(x, sc, true)
	case *ast.Ref:
		c.ref(x, sc)
	case *ast.Str:
		for _, p := range x.Parts {
			if p.X != nil {
				c.expr(p.X, sc)
			}
		}
	case *ast.List:
		for _, it := range x.Items {
			c.expr(it, sc)
		}
	case *ast.Record:
		for _, v := range x.Values {
			c.expr(v, sc)
		}
	case *ast.Binary:
		c.expr(x.L, sc)
		c.expr(x.R, sc)
	case *ast.Not:
		c.expr(x.X, sc)
	}
}

func (c *checker) chain(ch *ast.Chain, sc *scope) {
	prev := ""
	if s, ok := ch.Head.(*ast.Step); ok {
		c.step(s, sc, true)
		prev = s.Name
	} else {
		c.expr(ch.Head, sc)
	}
	for _, s := range ch.Steps {
		if s.Name == "when" && prev == "when" {
			c.add(s.Pos, "parse_error", "when cannot follow when: the second would test the first one's result", "merge them into one: when(cond, X, cond2, Y, else: Z)")
		}
		c.step(s, sc, false)
		prev = s.Name
	}
}

func (c *checker) ref(r *ast.Ref, sc *scope) {
	switch {
	case r.Name == "_", r.Name == "input" && c.in != "test" && c.in != "config":
		return
	case sc.has(r.Name), c.p.Secrets[r.Name], c.p.Settings[r.Name] != nil:
		return
	}
	var fix string
	switch a := c.p.Actions[r.Name]; {
	case a != nil:
		fix = "call it with its arguments: " + example(a)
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
func example(a *ast.Action) string {
	var args []string
	for _, f := range a.Input {
		if required(f) {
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

func (c *checker) basic(s *ast.Step, sc *scope) {
	if len(s.Args) != 2 || len(positional(s)) != 2 || len(s.Opts) > 0 {
		c.add(s.Pos, "type_error", "basic takes a user and a password", "write basic(USER, PASS)")
	}
	for _, a := range s.Args {
		c.expr(a.Value, sc)
	}
}

// step checks one step or action call, then its options. isHead says it starts its chain.
func (c *checker) step(s *ast.Step, sc *scope, isHead bool) {
	spec, ok := steps.Lookup(s.Name)
	switch a := c.p.Actions[s.Name]; {
	case ok && spec.Kind == steps.Option:
		c.add(s.Pos, "bad_option", s.Name+" has no step to change", "put it after the step it changes, as in GET(url)."+s.Name+"(...)")
		c.args(s, sc)
		for _, o := range s.Opts {
			c.args(o, sc)
		}
		return
	case ok:
		c.builtin(s, spec, sc, isHead)
	case s.Name == "basic":
		c.add(s.Pos, "unknown_name", "basic is not a step", "basic(USER, PASS) works only inside auth(...) or an api's auth =")
		c.args(s, sc)
	case a != nil:
		c.call(s, a, sc)
	default:
		names := steps.Names(steps.Effect, steps.Decision, steps.Pure)
		for n := range c.p.Actions {
			names = append(names, n)
		}
		c.add(s.Pos, "unknown_name", "unknown step "+s.Name, didYouMean(s.Name, names, "use a built-in step or the name of an action or script"))
		c.args(s, sc)
	}
	c.options(s, sc)
}

func (c *checker) args(s *ast.Step, sc *scope) {
	for _, a := range s.Args {
		c.expr(a.Value, sc)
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

func (c *checker) builtin(s *ast.Step, spec steps.Spec, sc *scope, isHead bool) {
	pos := positional(s)
	min, max := spec.Min, spec.Max
	args := s.Args
	if slices.Contains([]string{"GET", "HEAD", "OPTIONS", "DELETE", "POST", "PUT", "PATCH"}, s.Name) {
		max-- // the url form has no api name
		if len(pos) > 0 {
			if r, ok := pos[0].(*ast.Ref); ok && len(r.Path) == 0 {
				switch {
				case c.p.APIs[r.Name] != nil:
					min, max = min+1, max+1
					args = args[1:] // the api name is not a value
				case !c.known(r.Name, sc):
					max = -1 // the unknown name is the one thing to report
				}
			}
		}
	}
	c.counts(s, spec, min, max)
	switch s.Name {
	case "as":
		c.as(s, sc)
		return
	case "check":
		for _, a := range s.Args {
			c.typ(a.Type)
		}
		return
	case "range":
		if !isHead {
			c.add(s.Pos, "parse_error", "range cannot follow a dot", "range(n) can only start a chain, as in range(3).map(...)")
		}
	case "when":
		if len(pos) >= 2 && len(pos)%2 != 0 {
			c.add(s.Pos, "type_error", "a condition of when has no value", "give pairs of condition and value, then else: for the rest")
		}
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
	}
	if slices.Contains(decisions, s.Name) && c.in != "hook" {
		c.add(s.Pos, "bad_hook", s.Name+" is a hook decision", "use it in a hook block; in an action raise an error with FAIL(code, message)")
	}
	for _, a := range args {
		c.expr(a.Value, sc)
	}
}

func (c *checker) known(name string, sc *scope) bool {
	return name == "_" || name == "input" || sc.has(name) || c.p.Secrets[name] || c.p.Settings[name] != nil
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
func (c *checker) as(s *ast.Step, sc *scope) {
	if len(s.Args) != 1 {
		return // counts reported it
	}
	r, ok := s.Args[0].Value.(*ast.Ref)
	if !ok || len(r.Path) > 0 || s.Args[0].Name != "" {
		c.add(s.Args[0].Pos, "type_error", "as needs a bare name", "write .as(name)")
		return
	}
	_, isStep := steps.Lookup(r.Name)
	switch {
	case isStep || r.Name == "_" || r.Name == "input" || c.p.Actions[r.Name] != nil || c.p.APIs[r.Name] != nil ||
		c.p.Secrets[r.Name] || c.p.Settings[r.Name] != nil:
		c.add(r.Pos, "bad_name", r.Name+" already means something else", "choose another name")
	case sc.names[r.Name]:
		c.add(r.Pos, "duplicate_name", "the name "+r.Name+" is already used in this chain", "use a new name, or keep one .as("+r.Name+")")
	}
	sc.names[r.Name] = true
}

// call checks a call of an action, script or hook: every argument is named.
func (c *checker) call(s *ast.Step, a *ast.Action, sc *scope) {
	if a.Kind == "hook" && c.in != "test" {
		c.add(s.Pos, "unknown_name", a.Name+" is a hook, and only a test can call a hook", "a hook runs on the harness's events; move the shared part into a script")
		c.args(s, sc)
		return
	}
	params, byName := []string{}, map[string]bool{}
	for _, f := range a.Input {
		params = append(params, f.Name)
	}
	if a.Kind == "hook" {
		params = hookInput
	}
	write := "write " + example(a)
	bad := func(pos errs.Pos, msg, fix string) {
		if !c.anyArgs {
			c.add(pos, "type_error", msg, fix)
		}
	}
	for _, arg := range s.Args {
		c.expr(arg.Value, sc)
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
	if len(positional(s)) > 0 {
		return // the missing names are those positional arguments
	}
	for _, f := range a.Input {
		if required(f) && !byName[f.Name] {
			bad(s.Pos, a.Name+": missing argument "+f.Name, write)
		}
	}
}

var effectsWithRetry = "an effect step such as GET or an action call"

// options checks the options hung on s: each one once, and only where it works.
func (c *checker) options(s *ast.Step, sc *scope) {
	if len(s.Opts) == 0 {
		return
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
		switch {
		case seen[o.Name]:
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
		seen[o.Name] = true
		c.option(o, os, sc)
	}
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

// option checks the arguments of one option.
func (c *checker) option(o *ast.Step, spec steps.Spec, sc *scope) {
	c.counts(o, spec, spec.Min, spec.Max)
	pos := positional(o)
	switch o.Name {
	case "retry":
		if len(pos) > 1 {
			c.add(o.Pos, "type_error", "the second argument of retry can only be safe", "write retry(n) or retry(n, safe)")
			return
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
	case "auth":
		if len(pos) == 1 {
			if b, ok := basicCall(pos[0]); ok {
				c.basic(b, sc)
				return
			}
		}
	}
	for _, a := range o.Args {
		c.expr(a.Value, sc)
	}
}
