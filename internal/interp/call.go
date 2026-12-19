package interp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/value"
)

type namedVal struct {
	name string
	v    any
}

// builtin is a module function or global function. named lists the named arguments it accepts.
type builtin struct {
	min, max int
	named    []string
	fn       func(f *frame, a []any, n map[string]any) (any, *errs.Error)
}

var (
	globals = map[string]builtin{}
	modules = map[string]map[string]builtin{}
	// hostModules need the Host layer, which Task 6 adds.
	hostModules = map[string]bool{"http": true, "fs": true, "store": true, "llm": true, "run": true}
)

func init() {
	globals["env"] = builtin{1, 2, nil, fnEnv}
	globals["log"] = builtin{1, 2, nil, fnLog}
	globals["uuid"] = builtin{0, 0, nil, fnUUID}
	globals["par"] = builtin{2, 2, []string{"limit"}, fnPar}
	modules["json"] = map[string]builtin{
		"parse":     {1, 1, nil, fnJSONParse},
		"stringify": {1, 1, []string{"pretty"}, fnJSONStringify},
	}
	modules["time"] = map[string]builtin{
		"now":    {0, 0, nil, fnTimeNow},
		"format": {2, 2, nil, fnTimeFormat},
		"parse":  {1, 1, nil, fnTimeParse},
		"add":    {2, 2, nil, fnTimeAdd},
	}
}

func (f *frame) evalArgs(c *ast.Call, env *value.Env, pre []any) ([]any, []namedVal, *errs.Error) {
	args := append([]any(nil), pre...)
	for _, a := range c.Args {
		v, err := f.eval(a, env)
		if err != nil {
			return nil, nil, err
		}
		args = append(args, v)
	}
	var named []namedVal
	for _, a := range c.Named {
		v, err := f.eval(a.Value, env)
		if err != nil {
			return nil, nil, err
		}
		named = append(named, namedVal{a.Name, v})
	}
	return args, named, nil
}

// evalCall runs a call. pre holds a value already computed for the first argument (the left side of a pipe).
func (f *frame) evalCall(c *ast.Call, env *value.Env, pre []any) (any, *errs.Error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	switch fn := c.Fn.(type) {
	case *ast.Ident:
		if _, local := env.Lookup(fn.Name); !local {
			p := f.rt.Prog
			_, isFn := p.Fns[fn.Name]
			_, isAct := p.Actions[fn.Name]
			if b, ok := globals[fn.Name]; ok && !isFn && !isAct {
				args, named, err := f.evalArgs(c, env, pre)
				if err != nil {
					return nil, err
				}
				return f.callBuiltin(fn.Name, b, args, named)
			}
			if hostModules[fn.Name] && !isFn && !isAct {
				return nil, hostUnavailable(fn.Name)
			}
		}
	case *ast.Field:
		if id, ok := fn.X.(*ast.Ident); ok {
			if _, local := env.Lookup(id.Name); !local && !f.rt.Prog.Secrets[id.Name] {
				if mod, ok := modules[id.Name]; ok {
					b, ok := mod[fn.Name]
					if !ok {
						return nil, unknown("function "+id.Name+".", fn.Name, mapKeys(mod))
					}
					args, named, err := f.evalArgs(c, env, pre)
					if err != nil {
						return nil, err
					}
					return f.callBuiltin(id.Name+"."+fn.Name, b, args, named)
				}
				if _, isMCP := f.rt.Prog.MCPs[id.Name]; hostModules[id.Name] || isMCP {
					return nil, hostUnavailable(id.Name)
				}
			}
		}
		recv, err := f.eval(fn.X, env)
		if err != nil {
			return nil, err
		}
		if recv == nil && fn.NullSafe {
			return nil, nil
		}
		args, named, err := f.evalArgs(c, env, pre)
		if err != nil {
			return nil, err
		}
		return f.callMethod(recv, fn.Name, args, named)
	}
	callee, err := f.eval(c.Fn, env)
	if err != nil {
		return nil, err
	}
	fv, ok := callee.(*value.Func)
	if !ok {
		return nil, errs.New("type_error", "cannot call a value of type "+typeOf(callee), "only lambdas, fns and actions can be called")
	}
	args, named, err := f.evalArgs(c, env, pre)
	if err != nil {
		return nil, err
	}
	return f.callFunc(fv, args, named)
}

func hostUnavailable(name string) *errs.Error {
	return errs.New("internal_error", name+" is not available in this build yet", "use only json, time, env, log, uuid and par for now")
}

func (f *frame) callBuiltin(name string, b builtin, args []any, named []namedVal) (any, *errs.Error) {
	if len(args) < b.min || len(args) > b.max {
		return nil, errs.New("type_error", fmt.Sprintf("%s takes %s arguments, got %d", name, arity(b.min, b.max), len(args)), "check the call against the module list in the language guide")
	}
	n := map[string]any{}
	for _, nv := range named {
		if !contains(b.named, nv.name) {
			return nil, unknown("argument "+nv.name+" for "+name+";", nv.name, b.named)
		}
		n[nv.name] = nv.v
	}
	return b.fn(f, args, n)
}

func arity(min, max int) string {
	if min == max {
		return fmt.Sprint(min)
	}
	return fmt.Sprintf("%d to %d", min, max)
}

// callFunc calls a lambda, fn or action value. Fns and lambdas run in the caller's frame (same action,
// same loop counter); an action gets its own frame and timeout, bounded by the caller's ctx.
func (f *frame) callFunc(fv *value.Func, args []any, named []namedVal) (any, *errs.Error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	if f.depth >= maxDepth {
		return nil, errs.New("loop_limit", fmt.Sprintf("calls are nested more than %d deep", maxDepth), "check for a fn that calls itself without an end")
	}
	nf := *f
	nf.depth++
	switch fv.Kind {
	case "lambda":
		lam := fv.Body.(*ast.Lambda)
		if len(named) > 0 {
			return nil, errs.New("type_error", "a lambda takes positional arguments only", "drop the argument name")
		}
		if len(args) != len(lam.Params) {
			return nil, errs.New("type_error", fmt.Sprintf("this lambda takes %d arguments, got %d", len(lam.Params), len(args)), "match the lambda's parameter list")
		}
		env := value.NewEnv(fv.Env)
		for i, p := range lam.Params {
			env.Declare(p.Name, args[i])
		}
		if lam.Body != nil {
			return nf.eval(lam.Body, env)
		}
		fl, err := nf.execBlock(lam.Block, env)
		return fl.val, err
	case "fn":
		fn := fv.Body.(*ast.Fn)
		obj, err := argsObject("fn", fn.Name, fn.Params, args, named)
		if err != nil {
			return nil, err
		}
		env := value.NewEnv(f.rt.root)
		if err := nf.bindObject("fn", fn.Name, fn.Params, obj, env); err != nil {
			return nil, err
		}
		return nf.runBody(fn.Body, fn.Ret, env)
	case "action":
		a := fv.Body.(*ast.Action)
		obj, err := argsObject("action", a.Name, a.Params, args, named)
		if err != nil {
			return nil, err
		}
		return f.rt.runAction(f.ctx, a, obj)
	}
	return nil, errs.New("internal_error", "unknown function kind "+fv.Kind, "report this as a bug in actum")
}

// argsObject joins positional and named arguments into one record keyed by param name.
func argsObject(kind, name string, params []ast.Param, args []any, named []namedVal) (*value.Object, *errs.Error) {
	if len(args) > len(params) {
		return nil, errs.New("type_error", fmt.Sprintf("%s %s takes %d arguments, got %d", kind, name, len(params), len(args)), "remove the extra arguments")
	}
	o := value.NewObject()
	for i, a := range args {
		o.Set(params[i].Name, a)
	}
	for _, nv := range named {
		if _, dup := o.Get(nv.name); dup {
			return nil, errs.New("type_error", fmt.Sprintf("%s %s got %s twice", kind, name, nv.name), "pass each argument once")
		}
		o.Set(nv.name, nv.v)
	}
	return o, nil
}

// ---- global functions and pure modules ----

func fnEnv(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	name, ok := a[0].(string)
	if !ok {
		return nil, errs.New("type_error", "env needs the variable name as a str, got "+typeOf(a[0]), `write env("NAME", default)`)
	}
	if f.rt.Prog.Secrets[name] || name == "ANTHROPIC_API_KEY" {
		return nil, errs.New("secret_leak", "env("+name+") would turn a secret into plain text", "use the secret "+name+" directly, not env(\""+name+"\")")
	}
	if v, ok := os.LookupEnv(name); ok {
		return v, nil
	}
	if len(a) == 2 {
		return a[1], nil
	}
	return nil, nil
}

func fnLog(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	line := value.NewObject()
	line.Set("time", time.Now().UTC().Format(time.RFC3339Nano))
	line.Set("message", toStr(a[0]))
	if len(a) == 2 {
		if _, ok := a[1].(*value.Object); !ok {
			return nil, errs.New("type_error", "log fields must be a record, got "+typeOf(a[1]), `write log("message", {key: value})`)
		}
		line.Set("fields", a[1])
	}
	b, err := value.Marshal(line)
	if err != nil {
		return nil, errs.New("type_error", "log fields cannot be turned into JSON: "+err.Error(), "log plain values only")
	}
	s := f.rt.scrubText(string(b))
	f.rt.logMu.Lock()
	defer f.rt.logMu.Unlock()
	fmt.Fprintln(f.rt.Log, s)
	return nil, nil
}

func fnUUID(*frame, []any, map[string]any) (any, *errs.Error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, errs.New("internal_error", "no random numbers available: "+err.Error(), "try again")
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func fnPar(f *frame, a []any, n map[string]any) (any, *errs.Error) {
	items, ok := a[0].([]any)
	if !ok {
		return nil, errs.New("type_error", "par needs a list first, got "+typeOf(a[0]), "write par(list, (x) => ..., limit: 8)")
	}
	fn, ok := a[1].(*value.Func)
	if !ok {
		return nil, errs.New("type_error", "par needs a function second, got "+typeOf(a[1]), "write par(list, (x) => ..., limit: 8)")
	}
	limit := int64(8)
	if l, has := n["limit"]; has {
		if limit, ok = l.(int64); !ok || limit < 1 {
			return nil, errs.New("type_error", "par limit must be a whole number of at least 1", "write limit: 8")
		}
	}
	cctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	nf := *f
	nf.ctx = cctx
	out := make([]any, len(items))
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first *errs.Error
	)
	sem := make(chan struct{}, limit)
	for i, item := range items {
		sem <- struct{}{}
		if cctx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			v, err := guard(func() (any, *errs.Error) { return nf.callFunc(fn, []any{item}, nil) })
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if first == nil {
					first = err
					cancel()
				}
				return
			}
			out[i] = v
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := f.check(); err != nil { // the whole call ran out of time while the loop stopped early
		return nil, err
	}
	return out, nil
}

func fnJSONParse(_ *frame, a []any, _ map[string]any) (any, *errs.Error) {
	s, ok := a[0].(string)
	if !ok {
		return nil, errs.New("type_error", "json.parse needs a str, got "+typeOf(a[0]), "pass the JSON text")
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	bad := func(err error) *errs.Error {
		return errs.New("validation_error", "invalid JSON: "+err.Error(), "check the text is complete JSON, for example by looking at its first characters")
	}
	v, err := decodeJSON(dec, 0)
	if err != nil {
		return nil, bad(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, bad(fmt.Errorf("extra text after the first value"))
	}
	return v, nil
}

// decodeJSON reads one value and keeps object keys in order. Whole numbers become int, others float.
func decodeJSON(dec *json.Decoder, depth int) (any, error) {
	if depth > value.MaxDepth {
		return nil, fmt.Errorf("nested more than %d levels deep", value.MaxDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			o := value.NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := decodeJSON(dec, depth+1)
				if err != nil {
					return nil, err
				}
				o.Set(kt.(string), v)
			}
			_, err := dec.Token()
			return o, err
		}
		list := []any{}
		for dec.More() {
			v, err := decodeJSON(dec, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.Token()
		return list, err
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i, nil
		}
		x, err := t.Float64()
		return x, err
	}
	return tok, nil // string, bool, nil
}

func fnJSONStringify(_ *frame, a []any, n map[string]any) (any, *errs.Error) {
	b, err := value.Marshal(a[0])
	if err != nil {
		return nil, errs.New("type_error", "cannot turn this value into JSON: "+err.Error(), "remove functions from the value first")
	}
	if p, ok := n["pretty"]; ok {
		pb, isBool := p.(bool)
		if !isBool {
			return nil, errs.New("type_error", "pretty must be true or false", "write pretty: true")
		}
		if pb {
			var buf bytes.Buffer
			if err := json.Indent(&buf, b, "", "  "); err == nil {
				b = buf.Bytes()
			}
		}
	}
	return string(b), nil
}

// ---- time: values are ISO-8601 (RFC 3339) strings in UTC ----

func fnTimeNow(*frame, []any, map[string]any) (any, *errs.Error) {
	return time.Now().UTC().Format(time.RFC3339), nil // Task 6 reads the clock from the Host when one is set
}

var timeForms = []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"}

func parseTime(v any, fn string) (time.Time, *errs.Error) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, errs.New("type_error", fn+" needs a time as a str, got "+typeOf(v), "times are ISO-8601 strings such as 2026-12-19T10:00:00Z; time.now() gives one")
	}
	for _, form := range timeForms {
		if t, err := time.Parse(form, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errs.New("validation_error", `cannot read "`+s+`" as a time`, "use ISO-8601 such as 2026-12-19T10:00:00Z or 2026-12-19")
}

var layoutTokens = strings.NewReplacer("YYYY", "2006", "MM", "01", "DD", "02", "HH", "15", "mm", "04", "ss", "05")

func fnTimeFormat(_ *frame, a []any, _ map[string]any) (any, *errs.Error) {
	t, err := parseTime(a[0], "time.format")
	if err != nil {
		return nil, err
	}
	layout, ok := a[1].(string)
	if !ok {
		return nil, errs.New("type_error", "time.format needs a layout str, got "+typeOf(a[1]), `write time.format(t, "YYYY-MM-DD HH:mm")`)
	}
	return t.Format(layoutTokens.Replace(layout)), nil // a Go layout such as 2006-01-02 also works
}

func fnTimeParse(_ *frame, a []any, _ map[string]any) (any, *errs.Error) {
	t, err := parseTime(a[0], "time.parse")
	if err != nil {
		return nil, err
	}
	return t.Format(time.RFC3339), nil
}

func fnTimeAdd(_ *frame, a []any, _ map[string]any) (any, *errs.Error) {
	t, err := parseTime(a[0], "time.add")
	if err != nil {
		return nil, err
	}
	d, ok := a[1].(time.Duration)
	if !ok {
		return nil, errs.New("type_error", "time.add needs a duration second, got "+typeOf(a[1]), "write time.add(t, 2h); durations look like 30s, 5m, 2h, 1d")
	}
	return t.Add(d).Format(time.RFC3339), nil
}
