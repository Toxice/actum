package check

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/ast"
)

// litStr is the text of a string literal with no interpolation.
func litStr(e ast.Expr) (string, bool) {
	s, ok := e.(*ast.StrLit)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for _, p := range s.Parts {
		t, ok := p.(*ast.StrText)
		if !ok {
			return "", false
		}
		b.WriteString(t.Text)
	}
	return b.String(), true
}

// literalHost is the host of an http(s) URL written as a literal, also when an interpolation comes after the
// host: "https://api.x.com/items/{id}". It is "" when the host is not known before the run.
func literalHost(e ast.Expr) string {
	s, ok := e.(*ast.StrLit)
	if !ok {
		return ""
	}
	var b strings.Builder
	full := true
	for _, p := range s.Parts {
		t, ok := p.(*ast.StrText)
		if !ok {
			full = false
			break
		}
		b.WriteString(t.Text)
	}
	pre := b.String()
	i := strings.Index(pre, "://")
	if i < 0 || (pre[:i] != "http" && pre[:i] != "https") {
		return ""
	}
	rest := pre[i+3:]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		if !full {
			return ""
		}
		end = len(rest)
	}
	u, err := url.Parse("http://" + rest[:end])
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// checkPerms reports a call whose literal host, program, path, mcp server, llm or store use is not allowed here,
// with the clause to add. A fn, test or constant has no perms of its own (it runs with its caller's), so it is
// not checked. The tests use the same perms.Set as the runtime, so both agree.
func (c *checker) checkPerms(pos errs.Pos, callee string, args []ast.Expr) {
	method := strings.TrimPrefix(callee, "http.")
	switch {
	case callee == "http.request":
		m, lit := "", false
		if len(args) > 0 {
			m, lit = litStr(args[0])
		}
		if m = strings.ToUpper(m); !lit || (m != "GET" && m != "HEAD") {
			c.cx.write = true
		}
	case callee == "run" || strings.HasPrefix(callee, "mcp:"):
		c.cx.write = true
	case strings.HasPrefix(callee, "http.") && method != "get":
		c.cx.write = true
	}
	ps := c.cx.perms
	if ps == nil {
		return
	}
	deny := func(what, clause string) {
		c.add(pos, "permission_denied", c.cx.who+" may not "+what, "add: "+clause)
	}
	arg := func(i int) ast.Expr {
		if i < len(args) {
			return args[i]
		}
		return nil
	}
	switch {
	case strings.HasPrefix(callee, "http."):
		i := 0
		if callee == "http.request" {
			i = 1
		}
		if u := arg(i); u != nil {
			if h := literalHost(u); h != "" && !ps.Host(h) {
				deny("call "+h, `allow net "`+h+`"`)
			}
		}
	case callee == "run":
		if cmd, ok := litStr(arg(0)); ok && !ps.Cmd(cmd) {
			name := filepath.Base(strings.ReplaceAll(cmd, `\`, "/"))
			clause := strings.TrimSuffix(name, filepath.Ext(name))
			if strings.ContainsAny(cmd, `/\`) { // a program given by path needs that path in the allow
				clause = filepath.ToSlash(cmd)
			}
			deny("run "+name, `allow run "`+clause+`"`)
		}
	case strings.HasPrefix(callee, "fs."):
		p, ok := litStr(arg(0))
		if !ok {
			return
		}
		if callee == "fs.write" && !ps.CanWrite(p) {
			deny("write "+filepath.ToSlash(p), c.dirClause("write", ps.Abs(p)))
		} else if callee != "fs.write" && !ps.CanRead(p) {
			deny("read "+filepath.ToSlash(p), c.dirClause("read", ps.Abs(p)))
		}
	case callee == "llm.ask":
		if !ps.LLM {
			deny("call the LLM", "allow llm")
		}
	case strings.HasPrefix(callee, "store."):
		if !ps.Store {
			deny("use the store", "allow store")
		}
	case strings.HasPrefix(callee, "mcp:"):
		if name := strings.TrimPrefix(callee, "mcp:"); !contains(ps.MCP, name) {
			deny("call mcp server "+name, `allow mcp "`+name+`"`)
		}
	}
}

// dirClause is the allow clause to add for a path: its folder, written relative to the .act file when it can be
// (the same text the runtime gives).
func (c *checker) dirClause(kind, abs string) string {
	dir := filepath.Dir(abs)
	if base := c.cx.perms.Base; base != "" {
		if rel, err := filepath.Rel(base, dir); err == nil && !strings.HasPrefix(rel, "..") {
			dir = "./" + rel
			if rel == "." {
				dir = "."
			}
		}
	}
	return "allow " + kind + ` "` + filepath.ToSlash(dir) + `"`
}
