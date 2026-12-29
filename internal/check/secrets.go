package check

import (
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
)

// A secret is a leak wherever it is named, except in the places design 5.6 lists: auth(), basic(), header()'s
// value, an env() record written in place, and the auth of api, mcp and llm blocks. Those places never call ref(),
// so no value can ever hold a secret and nothing else needs following.

func (c *checker) leak(pos errs.Pos, name string) {
	c.add(pos, "secret_leak", "the secret "+name+" would become a value that can be read",
		"name it only in auth("+name+"), basic(), header(name, "+name+"), env({KEY: "+name+"}) or the auth of an api, mcp or llm block")
}

// isSecret reports that x is a declared secret named directly.
func (c *checker) isSecret(x ast.Expr) bool {
	r, ok := x.(*ast.Ref)
	return ok && len(r.Path) == 0 && c.p.Secrets[r.Name]
}

// sink checks a value in a place a secret may go.
func (c *checker) sink(x ast.Expr, e env) {
	if !c.isSecret(x) {
		c.expr(x, e)
	}
}

func (c *checker) basic(s *ast.Step, e env) {
	if len(s.Args) != 2 || len(positional(s)) != 2 || len(s.Opts) > 0 {
		c.add(s.Pos, "type_error", "basic takes a user and a password", "write basic(USER, PASS)")
	}
	for _, a := range s.Args {
		c.sink(a.Value, e)
	}
}

// auth checks the argument of auth(): a secret or basic(), nothing else.
func (c *checker) auth(x ast.Expr, e env) {
	if c.isSecret(x) {
		return
	}
	if b, ok := basicCall(x); ok {
		c.basic(b, e)
		return
	}
	before := len(c.out)
	c.expr(x, e)
	if len(c.out) == before {
		c.add(x.P(), "type_error", "auth needs a secret", "declare `secret NAME` and write auth(NAME), or auth(basic(USER, PASS))")
	}
}
