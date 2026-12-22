package program

import (
	"strings"

	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
)

// Signature is the one-line typed API of an action, as `actum types` prints it and Code Mode describes it.
func (p *Program) Signature(a *ast.Action) string {
	typeStr := func(te ast.TypeExpr) string {
		t, err := types.FromAST(te, p.Types)
		if err != nil {
			return "any"
		}
		return t.String()
	}
	ps := make([]string, len(a.Params))
	for i, par := range a.Params {
		ps[i] = par.Name + ": " + typeStr(par.Type)
		if par.Default != nil {
			ps[i] += " = ..."
		}
	}
	line := a.Name + "(" + strings.Join(ps, ", ") + ")"
	if a.Ret != nil {
		line += " -> " + typeStr(a.Ret)
	}
	if d := strings.Join(strings.Fields(a.Desc), " "); d != "" {
		line += "  // " + d
	}
	var tags []string
	unrestricted := false
	for _, al := range a.Allows {
		switch {
		case al.Kind == "run":
			unrestricted = true
		case len(al.Values) > 0:
			tags = append(tags, "["+al.Kind+": "+strings.Join(al.Values, ", ")+"]")
		default:
			tags = append(tags, "["+al.Kind+"]")
		}
	}
	if unrestricted {
		tags = append(tags, "[unrestricted]")
	}
	if len(tags) > 0 {
		line += "  " + strings.Join(tags, " ")
	}
	return line
}
