package program

import (
	"math"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/perms"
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
		if s, ok := x.(*ast.Step); ok && !s.Field {
			if g := p.grantOf(s); g.value != "" || g.kind == "store" || g.kind == "llm" {
				out = append(out, g)
			}
		}
	})
	return out
}

// grantOf is what one step needs. For a step with a target, value is empty when the code does not fix it.
func (p *Program) grantOf(s *ast.Step) grant {
	if s.Field {
		return grant{}
	}
	var first ast.Expr
	if len(s.Args) > 0 {
		first = s.Args[0].Value
	}
	switch s.Name {
	case "GET", "HEAD", "OPTIONS", "DELETE", "POST", "PUT", "PATCH":
		if api, _, _ := p.APIFor(s); api != nil {
			if u, err := url.Parse(api.Base); err == nil {
				return grant{kind: "net", value: plainHost(u)}
			}
			return grant{}
		}
		return grant{kind: "net", value: literalHost(first, "http", "https")}
	case "ASK":
		text, whole := literalPrefix(first)
		if strings.Contains(text, "://") {
			return grant{kind: "net", value: literalHost(first, "http", "https")}
		}
		if name, _, ok := strings.Cut(text, "/"); ok && errs.Snake.MatchString(name) { // the connection is fixed
			if _, _, _, three := peers.Split(text); three || !whole {
				return grant{kind: "peer", value: name}
			}
		}
		return grant{kind: "ask"} // a web address or a connected agent: only the run knows
	case "GRPC":
		return grant{kind: "net", value: literalHost(first, "grpc", "grpcs")}
	case "RUN":
		if t, whole := literalPrefix(first); whole {
			return grant{kind: "run", value: t}
		}
		return grant{kind: "run"}
	case "READ", "WRITE":
		v, file := literalPath(first)
		if v != "" { // where it leads from the file's own folder, however it is spelled
			abs := perms.Set{Base: p.FileDir(s.Pos.File)}.Abs(v)
			if filepath.Dir(abs) == abs { // a disk or share root
				return grant{kind: strings.ToLower(s.Name)}
			}
		}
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

// APIFor is the one decision on which api block an HTTP step uses, so that permissions, check and run agree:
// the one its first argument names, or, for a url written in the code that starts with "/", the only api block of
// the step's own file. A url built only at run time never gets a block, so a caller cannot aim the block's key.
// err says why a written path has no single block. All three results are zero for any other step.
func (p *Program) APIFor(s *ast.Step) (api *ast.API, named bool, err *errs.Error) {
	if !slices.Contains(httpVerbs, s.Name) || len(s.Args) == 0 {
		return nil, false, nil
	}
	if r, ok := s.Args[0].Value.(*ast.Ref); ok && len(r.Path) == 0 {
		return p.APIs[r.Name], p.APIs[r.Name] != nil, nil
	}
	path, whole := literalPrefix(s.Args[0].Value)
	if !strings.HasPrefix(path, "/") {
		return nil, false, nil
	}
	names := p.apiNames(s.Pos.File)
	if len(names) == 1 {
		return p.APIs[names[0]], false, nil
	}
	if !whole {
		path += "..."
	}
	pos := s.Args[0].Value.P()
	rest := ")"
	if len(s.Args) > 1 {
		rest = ", ...)"
	}
	if len(names) == 0 {
		fix := "add an api block with a base, or write the full URL"
		if used := p.apiNames(""); len(used) > 0 {
			fix += ", or name one: " + s.Name + "(" + used[0] + ", " + strconv.Quote(path) + rest
		}
		return nil, false, errs.At(pos, "validation_error", strconv.Quote(path)+" has no host, and this file has no api block", fix)
	}
	return nil, false, errs.At(pos, "validation_error", "this file has more than one api block: "+strings.Join(names, ", "),
		"name the one to use, for example "+s.Name+"("+names[0]+", "+strconv.Quote(path)+rest)
}

// apiNames lists, sorted, the api blocks of one file, or all of them for "".
func (p *Program) apiNames(file string) []string {
	var names []string
	for name, a := range p.APIs {
		if file == "" || a.Pos.File == file {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// NameFix says how the url of an HTTP step, built at run time, can still reach an api block. It is "" for any
// other step, for a url that starts as a full one, and when there is no block to name. path reports that the url
// starts with "/" in the code, so that no full URL can come of it.
func (p *Program) NameFix(s *ast.Step) (fix string, path bool) {
	if !slices.Contains(httpVerbs, s.Name) || len(s.Args) == 0 {
		return "", false
	}
	x := s.Args[0].Value
	for {
		if c, ok := x.(*ast.Chain); ok && len(c.Steps) == 0 {
			x = c.Head
		} else if b, ok := x.(*ast.Binary); ok && b.Op == "+" {
			x = b.L
		} else {
			break
		}
	}
	lead, _ := literalPrefix(x)
	if strings.Contains(lead, "://") {
		return "", false
	}
	path = strings.HasPrefix(lead, "/")
	rest := ")"
	if len(s.Args) > 1 {
		rest = ", ...)"
	}
	oneText := "write the path as one text, as in " + s.Name + `("/items/{input.id}"` + rest
	own := p.apiNames(s.Pos.File)
	names := own
	if len(names) == 0 {
		names = p.apiNames("")
	}
	switch {
	case len(names) == 0 && path:
		return "add an api block with a base and " + oneText, path
	case len(names) == 0:
		return "", path
	}
	fix = "name the api block, as in " + s.Name + "(" + names[0] + ", ...)"
	if path && len(own) == 1 {
		fix = oneText + ", or " + fix
	}
	return fix, path
}

// Built gives the allow key a step needs when its target is built at run time, so that only allow, or another
// step's literal, can permit it. Else "". "ask" is an ASK that net or peer may permit.
func (p *Program) Built(s *ast.Step) string {
	g := p.grantOf(s)
	api, _, err := p.APIFor(s) // err is its own report
	if g.value != "" || g.kind == "" || g.kind == "store" || g.kind == "llm" || len(s.Args) == 0 || api != nil || err != nil {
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
	return plainHost(u)
}

// plainHost is u's host, or "" for one holding "*": only allow may write a wildcard.
func plainHost(u *url.URL) string {
	if h := strings.ToLower(u.Hostname()); !strings.Contains(h, "*") {
		return h
	}
	return ""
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
	if text == "" || climbsDrive(text) {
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

// climbsDrive reports a ".." at or after a drive prefix: path.Clean takes "C:" for a folder and would undo it.
func climbsDrive(text string) bool {
	drive := false
	for _, part := range strings.Split(text, "/") {
		drive = drive || len(part) > 1 && part[1] == ':'
		if drive && strings.Contains(part, "..") {
			return true
		}
	}
	return false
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
		case "peer":
			set.Peer = append(set.Peer, g.value)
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

// PermissionList is everything a can reach, itself or through the scripts and actions it calls, as sorted text
// for a person: "net api.x.com", "read ./docs", "store". Each block still runs with its own Permissions only.
func (p *Program) PermissionList(a *ast.Action) []string {
	var out []string
	seen := map[string]bool{}
	var add func(a *ast.Action)
	add = func(a *ast.Action) {
		seen[a.Name] = true
		for _, g := range p.infer(a) {
			out = append(out, strings.TrimSpace(g.kind+" "+g.value))
		}
		for _, al := range a.Allows {
			for _, v := range al.Values {
				out = append(out, al.Kind+" "+v)
			}
		}
		for _, name := range p.Calls(a) {
			if !seen[name] {
				add(p.Actions[name])
			}
		}
	}
	add(a)
	slices.Sort(out)
	return slices.Compact(out)
}

// Calls lists the actions and scripts a calls itself, in the order they first appear.
func (p *Program) Calls(a *ast.Action) []string {
	var out []string
	ast.Walk(a.Body, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok && !s.Field {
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
			if s, is := x.(*ast.Step); is && !s.Field && slices.Contains(writeSteps, s.Name) {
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
