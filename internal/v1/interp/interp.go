// Package interp is the tree-walking interpreter of Actum (spec 5.5 to 5.8, 5.16).
package interp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/perms"
	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/program"
	"github.com/toxice/actum/internal/value"
)

const (
	loopLimit      = 1_000_000
	maxDepth       = 1000
	defaultTimeout = 60 * time.Second
)

// Runtime runs the actions of one Program. Host may be nil until Task 6.
type Runtime struct {
	Prog    *program.Program
	Host    host.Host
	Secrets map[string]string // secret name -> value
	Log     io.Writer         // stderr by default; log() writes here, never to stdout

	retrySleep  func(time.Duration) // tests replace these two; nil means real sleeping and math/rand
	retryJitter func() float64

	logMu    sync.Mutex
	scrubMu  sync.Mutex
	extra    []string // derived forms of secrets (e.g. base64 of basic auth) that scrubText also hides
	initOnce sync.Once
	root     *value.Env // module constants, read-only
	initErr  *errs.Error
}

func New(p *program.Program, h host.Host) *Runtime {
	rt := &Runtime{Prog: p, Host: h, Secrets: map[string]string{}, Log: os.Stderr}
	if h != nil {
		rt.LoadSecrets()
	}
	return rt
}

// LoadSecrets fills Secrets for every declared secret that the host's environment (then .env) has.
// A missing one stays out of the map and raises missing_secret at its first use.
func (rt *Runtime) LoadSecrets() {
	if rt.Host == nil {
		return
	}
	names := []string{llmKeyName} // `allow llm` declares the key implicitly
	for name := range rt.Prog.Secrets {
		names = append(names, name)
	}
	for _, name := range names {
		if v, ok := rt.Host.Getenv(name); ok {
			rt.Secrets[name] = v
		}
	}
}

// LLMKeyName is the implicit secret `allow llm` reads; the test runner gives it a placeholder.
const LLMKeyName = llmKeyName

// SetRetrySleep replaces the backoff wait; the test runner passes a no-op. nil restores real sleeping.
func (rt *Runtime) SetRetrySleep(f func(time.Duration)) { rt.retrySleep = f }

// Eval evaluates one expression among the module constants (the test runner uses it for mock values).
func (rt *Runtime) Eval(ctx context.Context, x ast.Expr) (any, *errs.Error) {
	v, err := guard(func() (any, *errs.Error) {
		if e := rt.init(); e != nil {
			return nil, e
		}
		return rt.newFrame(ctx, nil, 0).eval(x, rt.root)
	})
	return v, rt.scrub(err)
}

// Close releases what the host keeps open, such as MCP sessions. Call it when the runtime is done.
func (rt *Runtime) Close() error {
	if c, ok := rt.Host.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

// frame is the state of one action call (or script). Copies made for fns, lambdas and par share loops.
type frame struct {
	rt       *Runtime
	ctx      context.Context
	action   *ast.Action // the action we are inside (nil in a script)
	perms    perms.Set   // what this frame may do: the action's allows, or the script's; a fn shares its caller's
	timeout  time.Duration
	loops    *int64
	depth    int
	isolated bool // a Code Mode script: names resolve to actions and builtins only, not the program's fns, consts or secrets
}

func (rt *Runtime) newFrame(ctx context.Context, a *ast.Action, timeout time.Duration) *frame {
	f := &frame{rt: rt, ctx: ctx, action: a, timeout: timeout, loops: new(int64)}
	if a != nil {
		f.perms = perms.FromAllows(a.Allows, rt.fileDir(a.Pos.File))
	}
	return f
}

// fileDir is the folder of a source file, whose name is as the loader shows it: relative to the entry file's folder.
func (rt *Runtime) fileDir(name string) string {
	if name == "" {
		return rt.Prog.Dir
	}
	n := filepath.FromSlash(name)
	if !filepath.IsAbs(n) {
		n = filepath.Join(rt.Prog.Dir, n)
	}
	return filepath.Dir(n)
}

// guard turns a Go panic into an internal_error, so one bad call never crashes the process.
func guard(fn func() (any, *errs.Error)) (v any, err *errs.Error) {
	defer func() {
		if r := recover(); r != nil {
			v, err = nil, errs.New("internal_error", fmt.Sprintf("internal panic: %v", r), "this is a bug in actum; report it together with the code that caused it")
		}
	}()
	return fn()
}

func (rt *Runtime) scrub(e *errs.Error) *errs.Error {
	if e == nil || len(rt.Secrets) == 0 {
		return e
	}
	c := *e
	c.Message, c.Fix, c.Where = rt.scrubText(c.Message), rt.scrubText(c.Fix), rt.scrubText(c.Where)
	return &c
}

// ScrubText hides every secret value (and derived form) in s; the CLI uses it on what it prints.
func (rt *Runtime) ScrubText(s string) string { return rt.scrubText(s) }

func (rt *Runtime) addScrub(s string) {
	rt.scrubMu.Lock()
	defer rt.scrubMu.Unlock()
	for _, e := range rt.extra { // basic-auth calls repeat the same value; keep the list from growing for ever
		if e == s {
			return
		}
	}
	rt.extra = append(rt.extra, s)
}

// scrubText hides every secret value in s, longest first so "abcdef" is not left as "***def".
// It also hides the JSON-escaped and Go-quoted spellings, which differ for a secret holding " \ < > & or control characters.
func (rt *Runtime) scrubText(s string) string {
	var vals []string
	for _, v := range rt.Secrets {
		if v != "" {
			vals = append(vals, v)
		}
	}
	rt.scrubMu.Lock()
	vals = append(vals, rt.extra...)
	rt.scrubMu.Unlock()
	sort.Slice(vals, func(i, j int) bool {
		return len(vals[i]) > len(vals[j]) || len(vals[i]) == len(vals[j]) && vals[i] < vals[j]
	})
	for _, v := range vals {
		jb, _ := json.Marshal(v)
		q := strconv.Quote(v)
		for _, form := range []string{string(jb[1 : len(jb)-1]), q[1 : len(q)-1], v} {
			s = strings.ReplaceAll(s, form, "***")
		}
	}
	return s
}

// init evaluates the module constants once, in file order (dependencies first).
func (rt *Runtime) init() *errs.Error {
	rt.initOnce.Do(func() {
		rt.root = value.NewEnv(nil)
		f := rt.newFrame(context.Background(), nil, 0)
		for _, c := range rt.Prog.Consts {
			v, err := f.eval(c.Value, rt.root)
			if err != nil {
				rt.initErr = err
				break
			}
			value.Freeze(v)
			rt.root.Declare(c.Name, v)
		}
		rt.root.RO = true
	})
	return rt.initErr
}

// CallAction validates args, runs the action under its timeout, and validates the result.
func (rt *Runtime) CallAction(ctx context.Context, name string, args *value.Object) (any, *errs.Error) {
	v, err := guard(func() (any, *errs.Error) {
		if e := rt.init(); e != nil {
			return nil, e
		}
		a, ok := rt.Prog.Actions[name]
		if !ok {
			return nil, unknown("action", name, mapKeys(rt.Prog.Actions))
		}
		return rt.runAction(ctx, a, args)
	})
	return v, rt.scrub(err)
}

// RunScript runs the top-level statements of a script file and returns its last `return` value, or nil.
func (rt *Runtime) RunScript(ctx context.Context, file *ast.File) (any, *errs.Error) {
	return rt.runScript(ctx, file, false)
}

// RunCodeModeScript is RunScript for a model-written script: it sees this program's actions and the builtins,
// but not its private fns, constants or secrets.
func (rt *Runtime) RunCodeModeScript(ctx context.Context, file *ast.File) (any, *errs.Error) {
	return rt.runScript(ctx, file, true)
}

func (rt *Runtime) runScript(ctx context.Context, file *ast.File, isolated bool) (any, *errs.Error) {
	v, err := guard(func() (any, *errs.Error) {
		if e := rt.init(); e != nil {
			return nil, e
		}
		f := rt.newFrame(ctx, nil, 0)
		f.perms = perms.FromAllows(file.Allows, rt.fileDir(file.Path))
		parent := rt.root
		if isolated {
			f.isolated, parent = true, nil
		}
		fl, err := f.execStmts(file.Stmts, value.NewEnv(parent))
		if err != nil {
			return nil, err
		}
		return fl.val, nil
	})
	return v, rt.scrub(err)
}

// CallValue calls a lambda, fn or action value with positional arguments.
func (rt *Runtime) CallValue(ctx context.Context, fn any, args []any) (any, *errs.Error) {
	v, err := guard(func() (any, *errs.Error) {
		if e := rt.init(); e != nil {
			return nil, e
		}
		fv, ok := fn.(*value.Func)
		if !ok {
			return nil, errs.New("type_error", "cannot call a value of type "+typeOf(fn), "call a lambda, fn or action")
		}
		return rt.newFrame(ctx, nil, 0).callFunc(fv, args, nil)
	})
	return v, rt.scrub(err)
}

func (rt *Runtime) runAction(ctx context.Context, a *ast.Action, args *value.Object) (any, *errs.Error) {
	if args != nil {
		_, vals := args.Entries()
		fn, cyclic := hasFunc(vals, map[any]bool{}, map[any]bool{})
		if cyclic {
			return nil, errs.New("type_error", "action "+a.Name+" was given a value that is nested too deeply, or contains itself", "build the value without a record or list that contains itself")
		}
		if fn {
			return nil, errs.New("type_error", "action "+a.Name+" was given a function; actions take data, not functions", "actions take data, not functions: call the function first and pass its result, or use a fn")
		}
	}
	timeout := a.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	f := rt.newFrame(cctx, a, timeout)
	env := value.NewEnv(rt.root)
	if err := f.bindObject("action", a.Name, a.Params, args, env); err != nil {
		return nil, err
	}
	return f.runBody(a.Body, a.Ret, env)
}

// hasFunc reports whether any value is, or holds inside lists and records, a lambda, fn or action.
// cyclic is true when a record or list contains itself (a.me = a); the walk stops there instead of overflowing the stack.
// onPath holds the containers being walked now: a hit means a cycle. done holds the ones already found clean,
// so a value shared many times (a DAG) is walked once, not once per path.
func hasFunc(vs []any, onPath, done map[any]bool) (fn, cyclic bool) {
	for _, v := range vs {
		var key any
		var kids []any
		switch x := v.(type) {
		case *value.Func:
			return true, false
		case []any:
			if len(x) == 0 {
				continue
			}
			key, kids = &x[0], x
		case *value.Object:
			key = x
			_, kids = x.Entries()
		default:
			continue
		}
		if onPath[key] {
			return false, true
		}
		if done[key] {
			continue
		}
		onPath[key] = true
		fn, cyclic = hasFunc(kids, onPath, done)
		delete(onPath, key)
		if fn || cyclic {
			return fn, cyclic
		}
		done[key] = true
	}
	return false, false
}

// runBody runs a body block and validates what it returns against ret (nil ret: no check).
func (f *frame) runBody(body *ast.Block, ret ast.TypeExpr, env *value.Env) (any, *errs.Error) {
	fl, err := f.execBlock(body, env)
	if err != nil {
		return nil, err
	}
	if ret == nil {
		return fl.val, nil
	}
	t, terr := types.FromAST(ret, f.rt.Prog.Types)
	if terr != nil {
		return nil, terr
	}
	v, verr := types.Validate(t, fl.val, "$")
	if verr != nil {
		verr.Message = "return value: " + verr.Message
	}
	return v, verr
}

// bindObject checks args against params (types, defaults, unknown names) and declares them in env.
func (f *frame) bindObject(kind, name string, params []ast.Param, args *value.Object, env *value.Env) *errs.Error {
	if args == nil {
		args = value.NewObject()
	}
	names := make([]string, len(params))
	for i, p := range params {
		names[i] = p.Name
	}
	argKeys, _ := args.Entries()
	for _, k := range argKeys {
		if !contains(names, k) {
			e := unknown("param", k, names)
			e.Message = kind + " " + name + " has no param " + k
			return e
		}
	}
	for _, p := range params {
		v, ok := args.Get(p.Name)
		if !ok {
			if _, optional := p.Type.(*ast.OptionalType); optional && p.Default == nil {
				env.Declare(p.Name, nil) // a T? param may be left out
				continue
			}
			if p.Default == nil {
				return errs.New("validation_error", fmt.Sprintf("%s %s: missing argument %q", kind, name, p.Name), fmt.Sprintf("pass %s: <value>", p.Name))
			}
			d, err := f.eval(p.Default, f.rt.root)
			if err != nil {
				return err
			}
			v = d
		}
		if p.Type != nil {
			t, terr := types.FromAST(p.Type, f.rt.Prog.Types)
			if terr != nil {
				return terr
			}
			c, verr := types.Validate(t, v, "$."+p.Name)
			if verr != nil {
				return verr
			}
			v = c
		}
		env.Declare(p.Name, v)
	}
	return nil
}

// check stops a call whose context ended: timeout for a deadline, internal_error for a cancel.
func (f *frame) check() *errs.Error {
	err := f.ctx.Err()
	if err == nil {
		return nil
	}
	if err == context.DeadlineExceeded {
		who, lim := "the script", ""
		if f.action != nil {
			who = "action " + f.action.Name
			lim = " (limit " + value.FormatDuration(f.timeout) + ")"
		}
		return errs.New("timeout", who+" ran out of time"+lim, "raise the limit with a timeout clause, for example timeout 2m, or make the work smaller")
	}
	return errs.New("internal_error", "the call was cancelled", "run it again")
}

// turn counts one loop turn.
func (f *frame) turn() *errs.Error {
	if atomic.AddInt64(f.loops, 1) > loopLimit {
		return errs.New("loop_limit", fmt.Sprintf("more than %d loop turns in one action call", loopLimit), "make sure the while condition becomes false, or loop over a smaller list")
	}
	return f.check()
}

func unknown(what, name string, cands []string) *errs.Error {
	sort.Strings(cands) // map order is random; keep messages stable
	fix := "check the spelling, or declare it first"
	if c := types.Closest(name, cands); c != "" {
		fix = `did you mean "` + c + `"?`
	}
	return errs.New("unknown_name", "unknown "+what+" "+name, fix)
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// typeOf names the runtime type of v, as type_name() shows it.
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
	case *value.Func:
		return "fn"
	}
	return fmt.Sprintf("%T", v)
}
