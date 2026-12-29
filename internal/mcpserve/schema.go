package mcpserve

import (
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/types"
	"github.com/toxice/ostio-cli/internal/value"
)

// inputSchema is the JSON Schema of an action's inputs: one with a default, or of type T?, is optional.
func inputSchema(p *program.Program, a *ast.Action) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, in := range a.Input {
		s := map[string]any{}
		if t, err := types.FromAST(in.Type, p.Types); err == nil {
			s = types.JSONSchema(t)
		}
		if in.Desc != "" {
			s["description"] = in.Desc
		}
		optional := p.IsOptional(in)
		if in.Default != nil {
			s["default"] = literal(in.Default)
		} else if !optional {
			required = append(required, in.Name)
		}
		props[in.Name] = s
	}
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// literal is the JSON value of a default, which the parser allows to be a constant only.
func literal(x ast.Expr) any {
	switch x := x.(type) {
	case *ast.Lit:
		if d, ok := x.Value.(time.Duration); ok {
			return value.FormatDuration(d)
		}
		return x.Value
	case *ast.Str:
		var b strings.Builder
		for _, p := range x.Parts {
			b.WriteString(p.Text)
		}
		return b.String()
	case *ast.List:
		out := []any{}
		for _, it := range x.Items {
			out = append(out, literal(it))
		}
		return out
	case *ast.Record:
		out := map[string]any{}
		for i, v := range x.Values {
			out[x.Keys[i]] = literal(v)
		}
		return out
	}
	return nil
}

// outputSchema is the schema of the output, wrapped as {result: ...} unless it is a record (MCP wants an object).
// wrap tells the handler to wrap the value the same way; `output = any` has no schema.
func outputSchema(p *program.Program, a *ast.Action) (schema map[string]any, wrap bool) {
	if a.Output == nil {
		return nil, true
	}
	t, err := types.FromAST(a.Output, p.Types)
	if err != nil || t == types.Any {
		return nil, true
	}
	if _, isRec := t.(*types.Record); isRec {
		return types.JSONSchema(t), false
	}
	return map[string]any{"type": "object", "properties": map[string]any{"result": types.JSONSchema(t)}, "required": []string{"result"}}, true
}

// ToolSchemas lists every action as the tool a client would see: name, signature, description, inputSchema and
// outputSchema (when there is one), sorted by name. `ostio types --json` prints it.
func ToolSchemas(p *program.Program) []map[string]any {
	out := []map[string]any{}
	for _, a := range p.Tools() {
		t := map[string]any{"name": a.Name, "signature": p.Signature(a), "description": a.Desc, "inputSchema": inputSchema(p, a)}
		if o, _ := outputSchema(p, a); o != nil {
			t["outputSchema"] = o
		}
		out = append(out, t)
	}
	return out
}
