package program

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/types"
)

// LLMType is the shape one LLM step of a asks the model for (design 5.4): the type of the next .check(T),
// skipping .as and .tap, or a's output when nothing but those follows the step in a's body. False means the
// answer is text. The checker and the evaluator share it.
func (p *Program) LLMType(a *ast.Action, s *ast.Step) (types.Type, bool) {
	if a == nil {
		return nil, false
	}
	var want ast.TypeExpr
	body := a.Body
	var letVal ast.Expr // if Body is a bare ref to a let binding, that let's RHS
	if b, ok := body.(*ast.Block); ok {
		body = b.Body
		if r, ok := body.(*ast.Ref); ok && len(r.Path) == 0 {
			for _, l := range b.Lets {
				if l.Name == r.Name {
					letVal = l.Value
				}
			}
		}
	}
	if body == ast.Expr(s) || letVal == ast.Expr(s) {
		want = a.Output
	}
	following(a, s, func(c *ast.Chain, rest []*ast.Step) {
		switch {
		case len(rest) > 0 && !rest[0].Field && rest[0].Name == "check" && len(rest[0].Args) == 1:
			want = rest[0].Args[0].Type
		case len(rest) == 0 && (body == ast.Expr(c) || letVal == ast.Expr(c)):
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

// Checked reports a .check(T) right after s, skipping .as and .tap: ASK then gives the agent's data, not its text.
func (p *Program) Checked(a *ast.Action, s *ast.Step) bool {
	found := false
	if a != nil {
		following(a, s, func(_ *ast.Chain, rest []*ast.Step) {
			found = len(rest) > 0 && !rest[0].Field && rest[0].Name == "check"
		})
	}
	return found
}

// following calls f with each chain of a that holds s, and the steps after s but for .as and .tap.
func following(a *ast.Action, s *ast.Step, f func(c *ast.Chain, rest []*ast.Step)) {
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
		for len(rest) > 0 && !rest[0].Field && (rest[0].Name == "as" || rest[0].Name == "tap") {
			rest = rest[1:]
		}
		f(c, rest)
	})
}

// LLMKeys are the environment variables that hold the built-in vendors' keys.
var LLMKeys = []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"}

// Vendor is where a model lives. Base "" is Anthropic's own format, any other is OpenAI's; Key "" needs none.
type Vendor struct{ Name, Base, Key string }

var builtinVendors = map[string]Vendor{
	"claude": {"claude", "", "ANTHROPIC_API_KEY"},
	"openai": {"openai", "https://api.openai.com/v1", "OPENAI_API_KEY"},
	"gemini": {"gemini", "https://generativelanguage.googleapis.com/v1beta/openai", "GEMINI_API_KEY"},
	"ollama": {"ollama", "http://localhost:11434/v1", ""},
}

// Vendor splits a model such as "openai/x" at its first "/" into the vendor and the vendor's model name;
// without a "/" it is a Claude model.
func (p *Program) Vendor(model string) (Vendor, string, *errs.Error) {
	vendor, name, ok := strings.Cut(model, "/")
	if !ok {
		vendor, name = "claude", model
	}
	v, known := builtinVendors[vendor]
	if d := p.LLMs[vendor]; !known && d != nil {
		v, known = Vendor{vendor, strings.TrimRight(d.Base, "/"), d.Auth}, true
	}
	if !known {
		names := append([]string{"claude", "openai", "gemini", "ollama"}, slices.Sorted(maps.Keys(p.LLMs))...)
		return v, "", errs.New("unknown_name", "there is no LLM vendor "+strconv.Quote(vendor),
			"the vendors are "+strings.Join(names, ", ")+`; declare another with llm "`+vendor+`" { base = "https://host/v1" }`)
	}
	if name == "" {
		return v, "", errs.New("validation_error", "there is no model after "+strconv.Quote(model), "write the vendor and its model, as in "+vendor+"/MODEL")
	}
	return v, name, nil
}
