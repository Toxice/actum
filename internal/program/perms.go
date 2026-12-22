package program

import (
	"math"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/perms"
)

// grant is one permission the code of an action shows. file marks a read or write of exactly one file.
type grant struct {
	kind, value string
	file        bool
}

var httpVerbs = []string{"GET", "HEAD", "OPTIONS", "DELETE", "POST", "PUT", "PATCH"}

// infer lists what a's own code needs (design 5.7). A target built at run time gives nothing: it needs allow.
func (p *Program) infer(a *ast.Action) []grant {
	var out []grant
	ast.Walk(a.Body, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok {
			if g := p.grantOf(s); g.value != "" || g.kind == "store" || g.kind == "llm" {
				out = append(out, g)
			}
		}
	})
	return out
}

// grantOf is what one step needs. For a step with a target, value is empty when the code does not fix it.
func (p *Program) grantOf(s *ast.Step) grant {
	var first ast.Expr
	if len(s.Args) > 0 {
		first = s.Args[0].Value
	}
	switch s.Name {
	case "GET", "HEAD", "OPTIONS", "DELETE", "POST", "PUT", "PATCH":
		if api := p.apiRef(first); api != nil {
			if u, err := url.Parse(api.Base); err == nil {
				return grant{kind: "net", value: strings.ToLower(u.Hostname())}
			}
			return grant{}
		}
		return grant{kind: "net", value: literalHost(first, "http", "https")}
	case "ASK":
		return grant{kind: "net", value: literalHost(first, "http", "https")}
	case "GRPC":
		return grant{kind: "net", value: literalHost(first, "grpc", "grpcs")}
	case "RUN":
		if t, whole := literalPrefix(first); whole {
			return grant{kind: "run", value: t}
		}
		return grant{kind: "run"}
	case "READ", "WRITE":
		v, file := literalPath(first)
		return grant{kind: strings.ToLower(s.Name), value: v, file: file}
	case "TOOL":
		t, _ := literalPrefix(first)
		if server, _, ok := strings.Cut(t, "/"); ok {
			return grant{kind: "mcp", value: server}
		}
		return grant{kind: "mcp"}
	case "KV", "SAVE":
		return grant{kind: "store"}
	case "LLM":
		return grant{kind: "llm"}
	}
	return grant{}
}

func (p *Program) apiRef(x ast.Expr) *ast.API {
	if r, ok := x.(*ast.Ref); ok && len(r.Path) == 0 {
		return p.APIs[r.Name]
	}
	return nil
}

// Built gives the allow key a step needs when its target is built at run time, so that only allow, or another
// step's literal, can permit it. Else "".
func (p *Program) Built(s *ast.Step) string {
	g := p.grantOf(s)
	if g.value != "" || g.kind == "" || g.kind == "store" || g.kind == "llm" || len(s.Args) == 0 || p.apiRef(s.Args[0].Value) != nil {
		return ""
	}
	if _, whole := literalPrefix(s.Args[0].Value); whole {
		return ""
	}
	return g.kind
}

// literalPrefix is the text of a string before its first {...}; whole reports that the string has none.
func literalPrefix(x ast.Expr) (text string, whole bool) {
	s, ok := x.(*ast.Str)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for _, part := range s.Parts {
		if part.X != nil {
			return b.String(), false
		}
		b.WriteString(part.Text)
	}
	return b.String(), true
}

// literalHost is the host of a URL whose text fixes it: "https://h/{x}" does, "https://h{x}" does not,
// because x = "@evil.com" would change the host.
func literalHost(x ast.Expr, schemes ...string) string {
	text, whole := literalPrefix(x)
	scheme, rest, ok := strings.Cut(text, "://")
	if !ok || !slices.Contains(schemes, strings.ToLower(scheme)) {
		return ""
	}
	if !whole && !strings.Contains(rest, "/") {
		return ""
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	u, err := url.Parse("http://" + rest)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// literalPath is the file a literal path names, or the folder the text before its first {...} fixes. A bare
// root, or text with no folder in it, fixes nothing.
func literalPath(x ast.Expr) (p string, file bool) {
	text, whole := literalPrefix(x)
	text = strings.ReplaceAll(text, `\`, "/")
	if !whole {
		i := strings.LastIndex(text, "/")
		if i < 0 {
			return "", false
		}
		text = text[:i+1]
	}
	if text == "" {
		return "", false
	}
	c := path.Clean(text)
	unc := strings.HasPrefix(text, "//")
	// "/", "C:" and "//server/share" would open a whole disk or share
	if c == "/" || (len(c) == 2 && c[1] == ':') || (unc && strings.Count(c, "/") <= 2) {
		return "", false
	}
	if unc {
		c = "/" + c // Clean drops one of the two leading slashes
	}
	drive := len(c) > 1 && c[1] == ':'
	if c != "." && c != ".." && !drive && !strings.HasPrefix(c, "/") && !strings.HasPrefix(c, "../") {
		c = "./" + c
	}
	return c, whole
}

// Permissions is what a may do: what its code shows plus its allow block. Calls keep their own.
func (p *Program) Permissions(a *ast.Action) perms.Set {
	set := perms.FromAllows(a.Allows, p.FileDir(a.Pos.File))
	for _, g := range p.infer(a) {
		switch g.kind {
		case "net":
			set.Net = append(set.Net, g.value)
		case "run":
			set.Run = append(set.Run, g.value)
		case "mcp":
			set.MCP = append(set.MCP, g.value)
		case "read":
			if g.file {
				set.ReadFiles = append(set.ReadFiles, set.Abs(g.value))
			} else {
				set.Read = append(set.Read, set.Abs(g.value))
			}
		case "write":
			if g.file {
				set.WriteFiles = append(set.WriteFiles, set.Abs(g.value))
			} else {
				set.Write = append(set.Write, set.Abs(g.value))
			}
		case "llm":
			set.LLM = true
		case "store":
			set.Store = true
		}
	}
	return set
}

// PermissionList is Permissions as sorted text for a person: "net api.x.com", "read ./docs", "store".
func (p *Program) PermissionList(a *ast.Action) []string {
	var out []string
	for _, g := range p.infer(a) {
		out = append(out, strings.TrimSpace(g.kind+" "+g.value))
	}
	for _, al := range a.Allows {
		for _, v := range al.Values {
			out = append(out, al.Kind+" "+v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Calls lists the actions and scripts a calls itself, in the order they first appear.
func (p *Program) Calls(a *ast.Action) []string {
	var out []string
	ast.Walk(a.Body, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok {
			if c := p.Actions[s.Name]; c != nil && c.Kind != "hook" && !slices.Contains(out, s.Name) {
				out = append(out, s.Name)
			}
		}
	})
	return out
}

var writeSteps = []string{"POST", "PUT", "PATCH", "DELETE", "GRPC", "RUN", "WRITE", "TOOL", "SAVE", "ASK"}

// ReadOnly reports that neither a nor anything it calls can change something (design 5.7).
func (p *Program) ReadOnly(a *ast.Action) bool {
	seen := map[string]bool{}
	var clean func(a *ast.Action) bool
	clean = func(a *ast.Action) bool {
		seen[a.Name] = true
		ok := true
		ast.Walk(a.Body, func(x ast.Expr) {
			if s, is := x.(*ast.Step); is && slices.Contains(writeSteps, s.Name) {
				ok = false
			}
		})
		for _, name := range p.Calls(a) {
			if ok && !seen[name] {
				ok = clean(p.Actions[name])
			}
		}
		return ok
	}
	return clean(a)
}

// Limit is how long one call of a may take: its timeout, else 60 s or the sum of the timeouts written on its
// steps, each times its tries, whichever is larger.
func (p *Program) Limit(a *ast.Action) time.Duration {
	if a.Timeout > 0 {
		return a.Timeout
	}
	const top = time.Duration(math.MaxInt64)
	var sum time.Duration
	ast.Walk(a.Body, func(x ast.Expr) {
		s, ok := x.(*ast.Step)
		if !ok {
			return
		}
		var d time.Duration
		tries := int64(1)
		for _, o := range s.Opts {
			if len(o.Args) == 0 {
				continue
			}
			lit, ok := o.Args[0].Value.(*ast.Lit)
			if !ok {
				continue
			}
			switch v := lit.Value.(type) {
			case time.Duration:
				if o.Name == "timeout" {
					d = v
				}
			case int64:
				if o.Name == "retry" && v > 0 {
					tries = min(v, math.MaxInt64-1) + 1
				}
			}
		}
		if d > 0 {
			if int64(d) > int64(top)/tries || d*time.Duration(tries) > top-sum {
				sum = top
			} else {
				sum += d * time.Duration(tries)
			}
		}
	})
	return max(sum, time.Minute)
}
