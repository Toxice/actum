package check

import (
	"github.com/toxice/ostio-cli/internal/ast"
)

// allowExample is what stands in the allow line of each kind.
var allowExample = map[string][2]string{
	"net": {"api.example.com", "host it may call"}, "run": {"program", "program it may start"}, "mcp": {"server", "MCP server it may call"},
	"read": {"./folder", "folder it may read"}, "write": {"./folder", "folder it may write"},
	"peer": {"dana", "connection it may ask"},
	"ask":  {"dana", "connection it may ask, or allow { net = [...] } for a web address"},
}

// unreachable reports a step whose target is built at run time in a block that has no permission of that kind:
// no run of it can succeed.
func (c *checker) unreachable(a *ast.Action) {
	set := c.p.Permissions(a)
	has := map[string]bool{
		"net": len(set.Net) > 0, "run": len(set.Run) > 0, "mcp": len(set.MCP) > 0,
		"read":  len(set.Read)+len(set.ReadFiles)+len(set.Write)+len(set.WriteFiles) > 0, // write also reads
		"write": len(set.Write)+len(set.WriteFiles) > 0,
		"peer":  len(set.Peer) > 0, "ask": len(set.Peer)+len(set.Net) > 0,
	}
	ast.Walk(a.Body, func(x ast.Expr) {
		s, ok := x.(*ast.Step)
		if !ok || s.Field {
			return
		}
		if kind := c.p.Built(s); kind != "" && !has[kind] {
			e := allowExample[kind]
			key, what := kind, kind
			if kind == "ask" {
				key, what = "peer", "peer or net"
			}
			fix := "add: allow { " + key + " = [\"" + e[0] + "\"] } naming the " + e[1]
			if a.Kind == "hook" { // a hook takes no allow
				fix = "write the target as text in the code, or move the call into a script with that allow and call the script from the hook"
			}
			if byName, path := c.p.NameFix(s); path {
				fix = byName // allow would not help: a path has no host
			} else if byName != "" {
				fix = byName + "; if it is a full URL, " + fix
			}
			c.add(s.Pos, "permission_denied", a.Kind+" "+a.Name+" has no "+what+" permission, and the target of "+s.Name+" is built at run time, so this step can never run", fix)
		}
	})
}
