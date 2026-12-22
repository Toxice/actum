package program

import (
	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/types"
)

// LLMType is the shape one LLM step of a asks the model for (design 5.4): the type of the next .check(T),
// skipping .as and .tap, or a's output when nothing but those follows the step in a's body. False means the
// answer is text. The checker and the evaluator share it.
func (p *Program) LLMType(a *ast.Action, s *ast.Step) (types.Type, bool) {
	if a == nil {
		return nil, false
	}
	var want ast.TypeExpr
	if a.Body == ast.Expr(s) {
		want = a.Output
	}
	ast.Walk(a.Body, func(x ast.Expr) {
		c, ok := x.(*ast.Chain)
		if !ok {
			return
		}
		rest, found := c.Steps, c.Head == ast.Expr(s)
		for i, step := range c.Steps {
			if step == s {
				rest, found = c.Steps[i+1:], true
			}
		}
		if !found {
			return
		}
		for len(rest) > 0 && (rest[0].Name == "as" || rest[0].Name == "tap") {
			rest = rest[1:]
		}
		switch {
		case len(rest) > 0 && rest[0].Name == "check" && len(rest[0].Args) == 1:
			want = rest[0].Args[0].Type
		case len(rest) == 0 && a.Body == x:
			want = a.Output
		}
	})
	if want == nil {
		return nil, false
	}
	t, err := types.FromAST(want, p.Types)
	if err != nil {
		return nil, false
	}
	inner := t
	if o, ok := t.(*types.Optional); ok {
		inner = o.Inner
	}
	if inner == types.Str || inner == types.Any {
		return nil, false
	}
	return t, true
}
