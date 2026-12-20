package interp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/value"
)

// flow is what a statement leaves behind: ret is set once a `return` ran.
type flow struct {
	ret bool
	val any
}

var snake = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

func (f *frame) execBlock(b *ast.Block, env *value.Env) (flow, *errs.Error) {
	return f.execStmts(b.Stmts, value.NewEnv(env))
}

func (f *frame) execStmts(ss []ast.Stmt, env *value.Env) (flow, *errs.Error) {
	for _, s := range ss {
		fl, err := f.exec(s, env)
		if err != nil || fl.ret {
			return fl, err
		}
	}
	return flow{}, nil
}

func (f *frame) exec(s ast.Stmt, env *value.Env) (flow, *errs.Error) {
	fl, err := func() (flow, *errs.Error) {
		if err := f.check(); err != nil {
			return flow{}, err
		}
		return f.exec1(s, env)
	}()
	if err != nil && err.Where == "" {
		err.Where = s.P().String()
	}
	return fl, err
}

func (f *frame) exec1(s ast.Stmt, env *value.Env) (flow, *errs.Error) {
	switch n := s.(type) {
	case *ast.Block:
		return f.execBlock(n, env)
	case *ast.Let:
		v, err := f.eval(n.Value, env)
		if err != nil {
			return flow{}, err
		}
		env.Declare(n.Name, v)
	case *ast.Assign:
		return flow{}, f.assign(n, env)
	case *ast.ExprStmt:
		_, err := f.eval(n.X, env)
		return flow{}, err
	case *ast.If:
		c, err := f.cond(n.Cond, env, "if")
		if err != nil {
			return flow{}, err
		}
		if c {
			return f.execBlock(n.Then, env)
		}
		if n.Else != nil {
			return f.exec(n.Else, env)
		}
	case *ast.While:
		for {
			if err := f.turn(); err != nil {
				return flow{}, err
			}
			c, err := f.cond(n.Cond, env, "while")
			if err != nil || !c {
				return flow{}, err
			}
			if fl, err := f.execBlock(n.Body, env); err != nil || fl.ret {
				return fl, err
			}
		}
	case *ast.For:
		return f.forLoop(n, env)
	case *ast.Return:
		if n.Value == nil {
			return flow{ret: true}, nil
		}
		v, err := f.eval(n.Value, env)
		return flow{ret: true, val: v}, err
	case *ast.Fail:
		return flow{}, f.fail(n, env)
	case *ast.Try:
		fl, err := f.execBlock(n.Body, env)
		if err == nil || f.uncatchable(err) {
			return fl, err
		}
		cenv := value.NewEnv(env)
		cenv.Declare(n.ErrName, errObject(err))
		return f.execBlock(n.Catch, cenv)
	case *ast.Expect:
		if err := f.expect(n, env); err != nil {
			return flow{}, err
		}
	case *ast.Mock:
		return flow{}, errs.New("internal_error", "a mock must sit at the top level of a test block, not inside if, for or try", "move the mock line out to the top of the test block")
	default:
		return flow{}, errs.New("internal_error", fmt.Sprintf("unknown statement %T", s), "report this as a bug in actum")
	}
	return flow{}, nil
}

func (f *frame) cond(x ast.Expr, env *value.Env, what string) (bool, *errs.Error) {
	v, err := f.eval(x, env)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, errs.At(x.P(), "type_error", what+" needs a bool condition, got "+typeOf(v), "compare explicitly, for example x != null or list.len() > 0")
	}
	return b, nil
}

func (f *frame) forLoop(n *ast.For, env *value.Env) (flow, *errs.Error) {
	it, err := f.eval(n.Iter, env)
	if err != nil {
		return flow{}, err
	}
	body := func(key, val any) (flow, *errs.Error) {
		if err := f.turn(); err != nil {
			return flow{}, err
		}
		lenv := value.NewEnv(env)
		if n.Key != "" {
			lenv.Declare(n.Key, key)
		}
		lenv.Declare(n.Val, val)
		return f.execBlock(n.Body, lenv)
	}
	switch x := it.(type) {
	case []any:
		for i, item := range x {
			if fl, err := body(int64(i), item); err != nil || fl.ret {
				return fl, err
			}
		}
	case *value.Object:
		ks, vs := x.Entries()
		for i, k := range ks {
			var fl flow
			var err *errs.Error
			if n.Key != "" {
				fl, err = body(k, vs[i])
			} else {
				fl, err = body(nil, k) // one name over a record walks the keys
			}
			if err != nil || fl.ret {
				return fl, err
			}
		}
	case nil:
		return flow{}, errs.New("null_access", "cannot loop over null", "loop over (x ?? []) to treat null as an empty list")
	default:
		return flow{}, errs.New("type_error", "cannot loop over a "+typeOf(it), "for needs a list or a record")
	}
	return flow{}, nil
}

func (f *frame) assign(n *ast.Assign, env *value.Env) *errs.Error {
	v, err := f.eval(n.Value, env)
	if err != nil {
		return err
	}
	switch t := n.Target.(type) {
	case *ast.Ident:
		found, ro := env.Assign(t.Name, v)
		if !found {
			e := unknown("variable", t.Name, env.Names())
			e.Fix += "; declare a new variable with: let " + t.Name + " = ..."
			return e
		}
		if ro {
			return errs.New("type_error", "cannot assign to the constant "+t.Name, "constants never change; copy it into a new variable with let")
		}
	case *ast.Field:
		x, err := f.eval(t.X, env)
		if err != nil {
			return err
		}
		o, ok := x.(*value.Object)
		if !ok {
			return nullOrType(x, "set field "+t.Name+" on")
		}
		if value.IsFrozen(o) {
			return frozenErr()
		}
		o.Set(t.Name, v)
	case *ast.Index:
		x, err := f.eval(t.X, env)
		if err != nil {
			return err
		}
		i, err := f.eval(t.I, env)
		if err != nil {
			return err
		}
		if value.IsFrozen(x) {
			return frozenErr()
		}
		switch b := x.(type) {
		case []any:
			idx, ok := i.(int64)
			if !ok {
				return errs.New("type_error", "a list index must be an int, got "+typeOf(i), "use a whole number")
			}
			if idx < 0 || int(idx) >= len(b) {
				return indexErr(idx, len(b))
			}
			b[idx] = v
		case *value.Object:
			k, ok := i.(string)
			if !ok {
				return errs.New("type_error", "a record key must be a str, got "+typeOf(i), "use a string key")
			}
			b.Set(k, v)
		default:
			return nullOrType(x, "set an index on")
		}
	default:
		return errs.New("type_error", "cannot assign to this expression", "assign to a variable, a field (a.b) or an index (a[0])")
	}
	return nil
}

func frozenErr() *errs.Error {
	return errs.New("type_error", "constants cannot be changed", "copy it first, then change the copy: let c = CONFIG.merge({}) for a record, let c = LIST.slice(0) for a list")
}

func indexErr(i int64, n int) *errs.Error {
	return errs.New("index_error", fmt.Sprintf("index %d is out of range for %d items", i, n), "check .len() first, or use .first() and .last()")
}

// nullOrType is the error for using a non-container as one: null_access for null, else type_error.
func nullOrType(x any, doing string) *errs.Error {
	if x == nil {
		return errs.New("null_access", "cannot "+doing+" null", "use ?. for a null-safe read, or ?? to give a default")
	}
	return errs.New("type_error", "cannot "+doing+" a value of type "+typeOf(x), "use a record or a list here")
}

func (f *frame) fail(n *ast.Fail, env *value.Env) *errs.Error {
	str := func(x ast.Expr, what string) (string, *errs.Error) {
		v, err := f.eval(x, env)
		if err != nil {
			return "", err
		}
		s, ok := v.(string)
		if !ok {
			return "", errs.New("type_error", "fail "+what+" must be a str, got "+typeOf(v), "write fail(\"my_code\", \"what went wrong\", fix: \"what to do\")")
		}
		return s, nil
	}
	code, err := str(n.Code, "code")
	if err != nil {
		return err
	}
	if !snake.MatchString(code) {
		return errs.New("type_error", fmt.Sprintf("fail code %q is not snake_case", code), "use lowercase words joined by underscores, like bad_input")
	}
	msg, err := str(n.Msg, "message")
	if err != nil {
		return err
	}
	fix := "see the message for what to change"
	if n.Fix != nil {
		if fix, err = str(n.Fix, "fix"); err != nil {
			return err
		}
	}
	return errs.New(code, msg, fix)
}

// errObject is the `e` of a catch block (spec 5.16).
func errObject(e *errs.Error) *value.Object {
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

// uncatchable is true for the current action's own deadline and own loop limit (spec 5.16). A nested
// action's timeout, or a call-level timeout, ends in that call and may be caught by the caller.
func (f *frame) uncatchable(e *errs.Error) bool {
	switch e.Code {
	case "timeout":
		return f.ctx.Err() == context.DeadlineExceeded
	case "loop_limit":
		return atomic.LoadInt64(f.loops) > loopLimit
	}
	return false
}

var cmpOps = map[string]bool{"==": true, "!=": true, "<": true, "<=": true, ">": true, ">=": true}

// expect checks one `expect` line. A failed comparison names its source and both sides (spec 5.17).
func (f *frame) expect(n *ast.Expect, env *value.Env) *errs.Error {
	const fix = "check the values the condition compares; log() them to see what they are"
	b, isCmp := n.Cond.(*ast.Binary)
	if !isCmp || !cmpOps[b.Op] {
		c, err := f.cond(n.Cond, env, "expect")
		if err != nil || c {
			return err
		}
		return errs.At(n.Pos, "expect_failed", "expect "+f.rt.sourceAfter(n.Pos, "expect"), fix)
	}
	l, err := f.eval(b.L, env)
	if err != nil {
		return err
	}
	r, err := f.eval(b.R, env)
	if err != nil {
		return err
	}
	res, err := binop(b.Op, l, r)
	if err != nil {
		return err
	}
	if res == true {
		return nil
	}
	return errs.At(n.Pos, "expect_failed", fmt.Sprintf("expect %s (left: %s, right: %s)", f.rt.sourceAfter(n.Pos, "expect"), show(l), show(r)), fix)
}

func show(v any) string {
	b, err := value.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// sourceAfter is the rest of the line at pos after the keyword, for messages that quote the code.
// shortcut: one line only and no // handling; multi-line expects show their first line.
func (rt *Runtime) sourceAfter(pos errs.Pos, kw string) string {
	name := filepath.FromSlash(pos.File)
	if !filepath.IsAbs(name) {
		name = filepath.Join(rt.Prog.Dir, name)
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return "(source not available)"
	}
	lines := strings.Split(string(b), "\n")
	if pos.Line < 1 || pos.Line > len(lines) {
		return "(source not available)"
	}
	r := []rune(strings.TrimRight(lines[pos.Line-1], "\r"))
	if pos.Col >= 1 && pos.Col-1 <= len(r) {
		r = r[pos.Col-1:]
	}
	s := strings.TrimSpace(strings.TrimPrefix(string(r), kw))
	for strings.HasSuffix(s, "}") && strings.Count(s, "}") > strings.Count(s, "{") { // one-line test { expect ... }
		s = strings.TrimSpace(strings.TrimSuffix(s, "}"))
	}
	return s
}
