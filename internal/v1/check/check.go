// Package check is the static checker behind `actum check` (spec section 6): names, gradual types,
// permissions, secret leaks and style rules. It never runs anything.
package check

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/perms"
	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/program"
)

type sym struct {
	t     types.Type
	depth int  // lambda depth where it was declared; a secret read from a shallower depth is captured
	sig   *sig // set for a global fn or action
}

type scope struct {
	parent *scope
	m      map[string]*sym
}

func newScope(p *scope) *scope { return &scope{parent: p, m: map[string]*sym{}} }

func (s *scope) lookup(name string) *sym {
	for ; s != nil; s = s.parent {
		if v, ok := s.m[name]; ok {
			return v
		}
	}
	return nil
}

func (s *scope) declare(name string, t types.Type, depth int) { s.m[name] = &sym{t: t, depth: depth} }

// sig is a fn or action as callers see it.
type sig struct {
	kind, name string
	params     []ast.Param
	types      []types.Type
	ret        types.Type
}

// ctx is the body being checked.
type ctx struct {
	who    string
	perms  *perms.Set    // nil: permissions are not checked (fn, test, constant)
	ret    types.Type    // declared return type; nil when unknown (script, lambda)
	rets   *[]types.Type // return types seen inside a lambda
	lambda int
	write  bool // a write call was seen
}

type checker struct {
	p      *program.Program
	out    []*errs.Error
	seen   map[string]bool
	global *scope
	cx     *ctx
}

// Check returns every finding for p, sorted by file, line and column. Warnings have Warning set.
func Check(p *program.Program) (out []*errs.Error) {
	defer func() {
		if r := recover(); r != nil {
			out = []*errs.Error{panicError(r)}
		}
	}()
	c := &checker{p: p, seen: map[string]bool{}, cx: &ctx{who: "this program"}}
	c.global = newScope(nil)
	for name := range p.Secrets {
		c.global.declare(name, types.Secret, 0)
	}
	c.sigs()
	for _, k := range p.Consts {
		t := c.expr(k.Value, c.global)
		if t == types.Null {
			t = types.Any
		}
		c.global.declare(k.Name, t, 0)
	}
	c.rules()
	for _, f := range p.Files {
		c.file(f)
	}
	sort.SliceStable(c.out, func(i, j int) bool {
		a, b := parseWhere(c.out[i].Where), parseWhere(c.out[j].Where)
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
	return c.out
}

func parseWhere(w string) errs.Pos {
	i := strings.LastIndex(w, ":")
	if i < 0 {
		return errs.Pos{File: w}
	}
	col, _ := strconv.Atoi(w[i+1:])
	rest := w[:i]
	j := strings.LastIndex(rest, ":")
	if j < 0 {
		return errs.Pos{File: rest, Line: col}
	}
	line, _ := strconv.Atoi(rest[j+1:])
	return errs.Pos{File: rest[:j], Line: line, Col: col}
}

func (c *checker) addErr(e *errs.Error) {
	if e.Fix == "" {
		e.Fix = "check the spelling and the language guide"
	}
	key := e.Where + "|" + e.Code + "|" + e.Message
	if !c.seen[key] {
		c.seen[key] = true
		c.out = append(c.out, e)
	}
}

func (c *checker) add(pos errs.Pos, code, msg, fix string) {
	c.addErr(errs.At(pos, code, msg, fix))
}

func (c *checker) warn(pos errs.Pos, code, msg, fix string) {
	e := errs.At(pos, code, msg, fix)
	e.Warning = true
	c.addErr(e)
}

// typ resolves a written type; an unknown name is reported and becomes any.
func (c *checker) typ(te ast.TypeExpr) types.Type {
	if te == nil {
		return types.Any
	}
	t, err := types.FromAST(te, c.p.Types)
	if err != nil {
		c.addErr(err)
		return types.Any
	}
	return t
}

// sigs resolves the params and return type of every fn and action once, and declares them globally.
func (c *checker) sigs() {
	mk := func(kind, name string, params []ast.Param, ret ast.TypeExpr) {
		s := &sig{kind: kind, name: name, params: params, ret: c.typ(ret)}
		pts := make([]types.Type, len(params))
		for i, pr := range params {
			pts[i] = c.typ(pr.Type)
		}
		s.types = pts
		c.global.m[name] = &sym{t: &types.Func{Params: pts, Ret: s.ret}, sig: s}
	}
	for name, f := range c.p.Fns {
		mk("fn", name, f.Params, f.Ret)
	}
	for name, a := range c.p.Actions {
		mk("action", name, a.Params, a.Ret)
	}
}

// fileDir is the folder relative `allow read/write` paths resolve against: the folder of the file that holds the action.
func (c *checker) fileDir(name string) string {
	n := filepath.FromSlash(name)
	if !filepath.IsAbs(n) {
		n = filepath.Join(c.p.Dir, n)
	}
	return filepath.Dir(n)
}

func (c *checker) file(f *ast.File) {
	for i := range f.Fns {
		if fn := &f.Fns[i]; c.p.Fns[fn.Name] == fn {
			c.fn(fn)
		}
	}
	for i := range f.Actions {
		if a := &f.Actions[i]; c.p.Actions[a.Name] == a {
			c.action(a)
		}
	}
	if f != c.p.Entry {
		return
	}
	for _, s := range c.p.Schedules {
		c.cx = &ctx{who: "this schedule"}
		if s.Call != nil {
			c.call(s.Call, c.global, nil)
		}
	}
	for _, t := range c.p.Tests {
		c.cx = &ctx{who: "this test"}
		c.stmts(t.Body.Stmts, newScope(c.global))
	}
	if f.Server == nil {
		ps := perms.FromAllows(f.Allows, c.fileDir(f.Path))
		c.cx = &ctx{who: "this script", perms: &ps}
		c.stmts(f.Stmts, newScope(c.global))
	}
}

func (c *checker) params(params []ast.Param, types []types.Type, sc *scope) {
	for i, pr := range params {
		if pr.Default != nil {
			if hasSecret(types[i]) { // fn f(k: secret = KEY)
				c.expr(pr.Default, sc)
			} else {
				c.expect(pr.Default, c.val(pr.Default, sc, "used as a default"), types[i], "the default of "+pr.Name)
			}
		}
		sc.declare(pr.Name, types[i], 0)
	}
}

func (c *checker) fn(fn *ast.Fn) {
	s := c.global.m[fn.Name].sig
	sc := newScope(c.global)
	c.cx = &ctx{who: "fn " + fn.Name, ret: s.ret}
	c.params(fn.Params, s.types, sc)
	c.stmts(fn.Body.Stmts, sc)
}

func (c *checker) action(a *ast.Action) {
	s := c.global.m[a.Name].sig
	sc := newScope(c.global)
	ps := perms.FromAllows(a.Allows, c.fileDir(a.Pos.File))
	c.cx = &ctx{who: "action " + a.Name, perms: &ps, ret: s.ret}
	c.actionRules(a, s)
	c.params(a.Params, s.types, sc)
	c.stmts(a.Body.Stmts, sc)
	if a.Retry > 0 && !a.RetrySafe && c.cx.write {
		c.warn(a.Pos, "unsafe_retry_hint", fmt.Sprintf("action %s has retry %d but makes write calls, and those are not retried", a.Name, a.Retry),
			fmt.Sprintf("write retry %d safe if repeating the writes is harmless, or remove the retry", a.Retry))
	}
}

func (c *checker) stmts(list []ast.Stmt, sc *scope) {
	for _, s := range list {
		c.stmt(s, sc)
	}
}

func (c *checker) block(b *ast.Block, sc *scope) {
	if b != nil {
		c.stmts(b.Stmts, newScope(sc))
	}
}

func (c *checker) stmt(s ast.Stmt, sc *scope) {
	switch n := s.(type) {
	case *ast.Let:
		t := c.expr(n.Value, sc) // a secret keeps its type, so an alias is still followed
		if t == types.Null {
			t = types.Any // `let best = null` is filled in later
		}
		sc.declare(n.Name, t, c.cx.lambda)
	case *ast.Assign:
		c.assign(n, sc)
	case *ast.ExprStmt:
		c.expr(n.X, sc)
	case *ast.If:
		c.val(n.Cond, sc, "used as a condition")
		c.block(n.Then, sc)
		switch e := n.Else.(type) {
		case *ast.If:
			c.stmt(e, sc)
		case *ast.Block:
			c.block(e, sc)
		}
	case *ast.For:
		c.forStmt(n, sc)
	case *ast.While:
		c.val(n.Cond, sc, "used as a condition")
		c.block(n.Body, sc)
	case *ast.Return:
		c.ret(n, sc)
	case *ast.Fail:
		c.failStmt(n, sc)
	case *ast.Try:
		c.block(n.Body, sc)
		cs := newScope(sc)
		cs.declare(n.ErrName, types.Any, c.cx.lambda)
		c.stmts(n.Catch.Stmts, cs)
	case *ast.Expect:
		c.val(n.Cond, sc, "used in expect")
	case *ast.Mock:
		for _, v := range n.Values {
			c.expr(v, sc)
		}
		if n.FailCode != nil {
			c.expr(n.FailCode, sc)
			c.expr(n.FailMsg, sc)
		}
	case *ast.Block:
		c.block(n, sc)
	}
}

func (c *checker) forStmt(n *ast.For, sc *scope) {
	it := unwrap(c.val(n.Iter, sc, "looped over"))
	key, val := types.Type(types.Any), types.Type(types.Any)
	switch t := it.(type) {
	case *types.List:
		key, val = types.Int, t.Elem
	case *types.Map:
		key, val = types.Str, t.Elem
	case *types.Record:
		key = types.Str
	default:
		if known(it) {
			c.add(n.Iter.P(), "type_error", "cannot loop over a "+it.String(), "loop over a list, or a map or record with: for key, value in x")
		}
	}
	bs := newScope(sc)
	if n.Key != "" {
		bs.declare(n.Key, key, c.cx.lambda)
	}
	bs.declare(n.Val, val, c.cx.lambda)
	c.stmts(n.Body.Stmts, bs)
}

func (c *checker) assign(n *ast.Assign, sc *scope) {
	vt := c.expr(n.Value, sc)
	id, isIdent := n.Target.(*ast.Ident)
	if !isIdent {
		c.expr(n.Target, sc)
		if hasSecret(vt) {
			c.leak(n.Value.P(), "assigned into a field or list slot")
		}
		return
	}
	tt := c.ident(id, sc)
	switch {
	case hasSecret(vt) && !hasSecret(tt):
		c.leak(n.Value.P(), "assigned to a place that is not a secret")
	case !hasSecret(vt) && !hasSecret(tt) && !types.Assignable(vt, loosen(tt)) && !types.Assignable(tt, loosen(vt)):
		// either direction fits: `let total = 0` then `total = total + 1.5` is fine at run time
		c.add(n.Value.P(), "type_error", "cannot assign a "+vt.String()+" to "+id.Name+", which holds a "+tt.String(), "assign a "+tt.String()+" value, or use a new name with let")
	}
}

func (c *checker) ret(n *ast.Return, sc *scope) {
	if n.Value == nil {
		return
	}
	t := c.val(n.Value, sc, "returned")
	if c.cx.rets != nil {
		*c.cx.rets = append(*c.cx.rets, t)
	}
	if c.cx.ret != nil && c.cx.lambda == 0 {
		c.expect(n.Value, t, c.cx.ret, "the return value")
	}
}

// panicError turns a checker panic into one error, so `actum check` never crashes on a program it cannot follow.
func panicError(r any) *errs.Error {
	return errs.New("internal_error", fmt.Sprint("the checker failed: ", r), "this is a bug in actum; please report it with the program")
}
