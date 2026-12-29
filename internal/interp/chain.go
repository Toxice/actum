package interp

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/steps"
	"github.com/toxice/ostio-cli/internal/types"
	"github.com/toxice/ostio-cli/internal/value"
)

// effects holds the steps that do something outside; each effect file adds its steps in init().
var effects = map[string]func(f *frame, s *ast.Step) (any, *errs.Error){}

// scope holds the names .as() made in one chain. Only that chain writes it, so map items can share a parent.
type scope struct {
	parent *scope
	names  map[string]any
}

func (s *scope) lookup(name string) (any, bool) {
	for ; s != nil; s = s.parent {
		if v, ok := s.names[name]; ok {
			return v, true
		}
	}
	return nil, false
}

// place gives e a position when it has none. It copies: a mock hands out one error many times.
func place(e *errs.Error, pos errs.Pos) *errs.Error {
	if e.Where != "" {
		return e
	}
	c := *e
	c.Where = pos.String()
	return &c
}

func (f *frame) eval(x ast.Expr) (any, *errs.Error) {
	v, err := f.eval1(x)
	if err != nil {
		return nil, place(err, x.P())
	}
	return v, nil
}

func (f *frame) eval1(x ast.Expr) (any, *errs.Error) {
	switch x := x.(type) {
	case *ast.Chain:
		return f.chain(x)
	case *ast.Step:
		return f.step(x)
	case *ast.Ref:
		return f.ref(x)
	case *ast.Lit:
		return x.Value, nil
	case *ast.Str:
		var b strings.Builder
		for _, p := range x.Parts {
			text := p.Text
			if p.X != nil {
				v, err := f.eval(p.X)
				if err != nil {
					return nil, err
				}
				text = toStr(v)
			}
			if err := f.bytes(len(text)); err != nil {
				return nil, err
			}
			b.WriteString(text)
		}
		return b.String(), nil
	case *ast.List:
		out := make([]any, len(x.Items))
		for i, it := range x.Items {
			v, err := f.eval(it)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case *ast.Record:
		o := value.NewObject()
		for i, e := range x.Values {
			v, err := f.eval(e)
			if err != nil {
				return nil, err
			}
			o.Set(x.Keys[i], v)
		}
		return o, nil
	case *ast.Binary:
		return f.binary(x)
	case *ast.Not:
		v, err := f.eval(x.X)
		if err != nil {
			return nil, err
		}
		b, ok := v.(bool)
		if !ok {
			return nil, errs.New("type_error", "not needs a bool, got "+typeOf(v), "compare to get a bool, as in not (n > 0)")
		}
		return !b, nil
	case *ast.Block:
		g := *f
		g.names = &scope{parent: f.names, names: map[string]any{}}
		for _, l := range x.Lets {
			v, err := g.eval(l.Value)
			if err != nil {
				return nil, err
			}
			g.names.names[l.Name] = v
		}
		return g.eval(x.Body)
	}
	return nil, errs.New("internal_error", fmt.Sprintf("unknown expression %T", x), "report this as a bug in ostio")
}

// chain runs head.step().step(): each step gets the value before it as _, and names live in this chain.
func (f *frame) chain(c *ast.Chain) (any, *errs.Error) {
	g := *f
	g.names = &scope{parent: f.names}
	v, err := g.eval(c.Head)
	for _, s := range c.Steps {
		if err != nil {
			return nil, err
		}
		g.it = v
		v, err = g.step(s)
	}
	return v, err
}

type callerKey struct{}

// WithCaller says who is asking: what `caller` is in every action, script and test line run with this context.
func WithCaller(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, callerKey{}, name)
}

func (f *frame) ref(r *ast.Ref) (any, *errs.Error) {
	v, named := f.names.lookup(r.Name)
	switch {
	case r.Name == "_":
		v = f.it
	case r.Name == "input" && f.input != nil:
		v = f.input
	case named:
	case !f.codemode && f.rt.Prog.Settings[r.Name] != nil:
		if e := f.rt.settingErr[r.Name]; e != nil {
			return nil, e
		}
		v = f.rt.settings[r.Name]
	case !f.codemode && f.rt.Prog.Secrets[r.Name]:
		return nil, errs.New("secret_leak", "the secret "+r.Name+" would become a value that can be read",
			"name it only in auth("+r.Name+"), basic(), header(name, "+r.Name+"), env({KEY: "+r.Name+"}) or the auth of an api or mcp block")
	case r.Name == "caller" && !f.codemode && (f.act == nil || f.act.Kind != "hook"):
		var ok bool
		if v, ok = f.ctx.Value(callerKey{}).(string); !ok {
			v = "local"
		}
	case r.Name == "caller":
		return nil, errs.New("unknown_name", "there is no caller in a hook or a Code Mode script", "only actions, scripts and tests have a caller; call an action that reads it")
	default:
		return nil, errs.New("unknown_name", "unknown name "+r.Name, "name a value with .as("+r.Name+") before you use it")
	}
	var err *errs.Error
	for _, seg := range r.Path {
		if v, err = fieldAccess(v, seg); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// fieldAccess reads one field or list index from v, raising null_access on nil and type_error on primitives.
func fieldAccess(v any, seg string) (any, *errs.Error) {
	switch x := v.(type) {
	case nil:
		return nil, errs.New("null_access", "cannot read "+seg+" of null", "use .get("+strconv.Quote(seg)+"), which is null-safe")
	case *value.Object:
		val, _ := x.Get(seg)
		return val, nil
	case []any:
		return at(x, seg), nil
	default:
		return nil, errs.New("type_error", "a "+typeOf(x)+" has no field "+seg, "only records and maps have fields; use a step such as .len()")
	}
}

// at is the list item numbered seg, or nil.
func at(xs []any, seg string) any {
	if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(xs) {
		return xs[i]
	}
	return nil
}

// step runs one step, field access, or action call, then its catch.
func (f *frame) step(s *ast.Step) (any, *errs.Error) {
	if s.Field {
		v, err := fieldAccess(f.it, s.Name)
		if err != nil {
			return nil, place(err, s.Pos)
		}
		return v, nil
	}
	var before []string // the keys held before a step that may swallow its error
	if _, ok := f.opt(s, "catch"); ok {
		before = slices.Collect(maps.Keys(f.holds.m))
	}
	v, err := f.apply(s)
	if err == nil {
		return v, nil
	}
	err = place(err, s.Pos)
	if !f.catchable(err) {
		return nil, err
	}
	var handler ast.Expr // a catch with the error's code wins over the one without, wherever they are written
	for _, o := range s.Opts {
		if o.Name != "catch" || len(o.Args) == 0 {
			continue
		}
		if len(o.Args) == 1 {
			handler = o.Args[0].Value
			continue
		}
		code, cerr := f.eval(o.Args[0].Value)
		if cerr != nil {
			return nil, cerr
		}
		if code == err.Code {
			handler = o.Args[1].Value
			break
		}
	}
	if handler == nil {
		return nil, err
	}
	for key := range f.holds.m { // what the failed step took will never reach its SAVE
		if !slices.Contains(before, key) {
			f.holds.drop(key)
		}
	}
	g := *f
	g.it = errRecord(f.rt.scrub(err))
	return g.eval(handler) // an error in here is not caught by the other catches of this step
}

// catchable is false once the current call's own context is over (its deadline, or a cancel), and for its own
// item limit. A nested action's or a step's own timeout ends there, so the caller may catch it.
func (f *frame) catchable(e *errs.Error) bool {
	if f.ctx.Err() != nil {
		return false
	}
	switch e.Code {
	case "loop_limit":
		return atomic.LoadInt64(f.loops) <= loopLimit
	}
	return true
}

// errRecord is _ inside catch(...).
func errRecord(e *errs.Error) *value.Object {
	o := value.NewObject()
	o.Set("code", e.Code)
	o.Set("message", e.Message)
	o.Set("fix", e.Fix)
	o.Set("where", e.Where)
	o.Set("retryable", e.Retryable)
	if e.Status != 0 {
		o.Set("status", int64(e.Status))
	}
	return o
}

// shape refuses a built-in step or option with arguments it does not take. The checker says the same, but test
// lines and Code Mode scripts run without it, and the steps index their arguments.
func shape(s *ast.Step, spec steps.Spec) *errs.Error {
	n := 0
	for _, a := range s.Args {
		if a.Name == "" {
			n++
		} else if !slices.Contains(spec.Named, a.Name) {
			return errs.New("type_error", s.Name+" has no argument "+a.Name, "remove it")
		}
	}
	if n < spec.Min || spec.Max >= 0 && n > spec.Max {
		return errs.New("type_error", s.Name+" does not take "+strconv.Itoa(n)+" arguments", "check the step's arguments with: ostio guide")
	}
	for _, o := range s.Opts {
		if os, ok := steps.Lookup(o.Name); ok {
			if err := shape(&ast.Step{Name: o.Name, Args: o.Args}, os); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *frame) apply(s *ast.Step) (any, *errs.Error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	spec, ok := steps.Lookup(s.Name)
	if ok {
		if err := shape(s, spec); err != nil {
			return nil, err
		}
	}
	switch {
	case !ok:
		a := f.rt.Prog.Actions[s.Name]
		if a == nil {
			return nil, errs.New("unknown_name", "unknown step "+s.Name, "use a built-in step or the name of an action or script")
		}
		return f.callStep(a, s)
	case spec.Kind == steps.Option:
		return nil, errs.New("type_error", s.Name+" has no step to change", "put it after the step it changes, as in GET(url)."+s.Name+"(...)")
	case spec.Kind == steps.Pure:
		return f.pure(s)
	case f.codemode:
		return nil, errs.New("permission_denied", "a Code Mode script may not use "+s.Name, "a script can only call this server's actions and use lowercase steps")
	}
	fn := effects[s.Name]
	if fn == nil {
		return nil, errs.New("internal_error", s.Name+" is not built yet", "use a step this version of ostio has")
	}
	return fn(f, s)
}

func (f *frame) callStep(a *ast.Action, s *ast.Step) (any, *errs.Error) {
	switch {
	case f.codemode && a.Kind != "action":
		return nil, errs.New("permission_denied", "a Code Mode script may not call the "+a.Kind+" "+a.Name, "call this server's actions only")
	case a.Kind == "hook" && f.act != nil:
		return nil, errs.New("unknown_name", a.Name+" is a hook, and only a test can call a hook", "move the shared part into a script")
	}
	args := value.NewObject()
	for _, arg := range s.Args {
		if arg.Name == "" {
			return nil, errs.New("type_error", a.Name+" takes its arguments by name", "write "+a.Name+"(name: value)")
		}
		v, err := f.eval(arg.Value)
		if err != nil {
			return nil, err
		}
		args.Set(arg.Name, v)
	}
	var out any
	err := f.attempt(s, actionCall, func(ctx context.Context, _ int) error {
		g := *f
		g.ctx = ctx
		v, err := g.call(a, args)
		out = v
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if f.codemode {
		return f.rt.seen(out)
	}
	return out, nil
}

// call runs a in its own frame, with its own permissions and time limit, then checks its output.
func (f *frame) call(a *ast.Action, args *value.Object) (any, *errs.Error) {
	if f.depth >= maxDepth {
		return nil, errs.New("loop_limit", fmt.Sprintf("actions call each other more than %d deep", maxDepth), "check for an action that calls itself without an end")
	}
	in, err := f.bind(a, args)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(f.ctx, f.rt.limits[a.Name])
	defer cancel()
	g := &frame{rt: f.rt, ctx: ctx, act: a, perms: f.rt.perms[a.Name], it: in, input: in, loops: new(int64),
		depth: f.depth + 1, calls: f.calls, live: f.live, holds: &holds{parent: f.holds},
		inHook: f.inHook || a.Kind == "hook"}
	if a.Kind == "hook" {
		g.dec = &decisions{}
	}
	defer g.holds.release()
	if slices.Contains(f.calls, a.Name) { // recursion shares one budget, or it could grow without end
		g.loops = f.loops
	} else {
		g.calls = append(slices.Clip(f.calls), a.Name)
	}
	if err := g.charge(1); err != nil {
		return nil, err
	}
	v, err := g.eval(a.Body)
	if err != nil {
		return nil, err
	}
	if a.Kind == "hook" { // a hook answers with a decision, not with its chain's value
		return g.dec.record(), nil
	}
	if a.Output == nil {
		return v, nil
	}
	t, err := types.FromAST(a.Output, f.rt.Prog.Types)
	if err != nil {
		return nil, err
	}
	v, err = types.Validate(t, v, "$")
	if err != nil {
		err.Message = "output of " + a.Name + ": " + err.Message
		return nil, place(err, lastPos(a.Body))
	}
	return types.Project(t, v), nil
}

// lastPos is where the step that gives a body its value stands.
func lastPos(x ast.Expr) errs.Pos {
	if b, ok := x.(*ast.Block); ok {
		return lastPos(b.Body)
	}
	if c, ok := x.(*ast.Chain); ok {
		if n := len(c.Steps); n > 0 {
			return c.Steps[n-1].Pos
		}
		return c.Head.P()
	}
	return x.P()
}

var hookFields = []string{"tool", "args", "result", "session", "cwd"}

// bind checks the arguments against a's inputs and builds the input record.
func (f *frame) bind(a *ast.Action, args *value.Object) (*value.Object, *errs.Error) {
	if args == nil {
		args = value.NewObject()
	}
	names := hookFields
	if a.Kind != "hook" {
		names = make([]string, len(a.Input))
		for i, in := range a.Input {
			names[i] = in.Name
		}
	}
	keys, _ := args.Entries()
	for _, k := range keys {
		if !slices.Contains(names, k) {
			e := unknown("input", k, slices.Clone(names))
			e.Message = a.Kind + " " + a.Name + " has no input " + k
			return nil, e
		}
	}
	if a.Kind == "hook" {
		return args, nil
	}
	in := value.NewObject()
	for _, p := range a.Input {
		v, given := args.Get(p.Name)
		if !given {
			if p.Default == nil {
				if f.rt.Prog.IsOptional(p) {
					continue // left out stays left out, so a body built from input does not send null
				}
				return nil, errs.New("validation_error", fmt.Sprintf("%s %s: missing argument %q", a.Kind, a.Name, p.Name), "pass "+p.Name+": value")
			}
			d, err := f.eval(p.Default)
			if err != nil {
				return nil, err
			}
			v = d
		}
		t, err := types.FromAST(p.Type, f.rt.Prog.Types)
		if err != nil {
			return nil, err
		}
		v, err = types.Validate(t, v, "$."+p.Name)
		if err != nil {
			return nil, err
		}
		in.Set(p.Name, v)
	}
	return in, nil
}
