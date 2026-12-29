package program

import (
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/types"
)

// Signature is the one-line typed API of an action, as `ostio types` prints it and Code Mode describes it.
func (p *Program) Signature(a *ast.Action) string {
	typeStr := func(te ast.TypeExpr) string {
		t, err := types.FromAST(te, p.Types)
		if err != nil {
			return "any"
		}
		return t.String()
	}
	ps := make([]string, len(a.Input))
	for i, in := range a.Input {
		ps[i] = in.Name + ": " + typeStr(in.Type)
		if in.Default != nil {
			ps[i] += " = ..."
		}
	}
	line := a.Name + "(" + strings.Join(ps, ", ") + ")"
	if a.Output != nil {
		line += " -> " + typeStr(a.Output)
	}
	if d := strings.Join(strings.Fields(a.Desc), " "); d != "" {
		line += "  // " + d
	}
	var tags []string
	unrestricted := false
	for _, perm := range p.PermissionList(a) {
		tags = append(tags, "["+perm+"]")
		unrestricted = unrestricted || strings.HasPrefix(perm, "run ")
	}
	if unrestricted { // a program's arguments are not checked
		tags = append(tags, "[unrestricted]")
	}
	if len(tags) > 0 {
		line += "  " + strings.Join(tags, " ")
	}
	return line
}
