package mcpserve

import (
	"sort"

	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/program"
)

// inputSchema is the JSON Schema of an action's params: a param with a default, or of type T?, is optional.
func inputSchema(p *program.Program, a *ast.Action) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, par := range a.Params {
		s := map[string]any{}
		if t, err := types.FromAST(par.Type, p.Types); err == nil {
			s = types.JSONSchema(t)
		}
		if par.Desc != "" {
			s["description"] = par.Desc
		}
		props[par.Name] = s
		_, optional := par.Type.(*ast.OptionalType)
		if par.Default == nil && !optional {
			required = append(required, par.Name)
		}
	}
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// outputSchema is the schema of the return type, wrapped as {result: ...} unless it is a record (MCP wants an object).
// wrap tells the handler to wrap the value the same way; an action with no return type has no schema.
func outputSchema(p *program.Program, a *ast.Action) (schema map[string]any, wrap bool) {
	if a.Ret == nil {
		return nil, true
	}
	t, err := types.FromAST(a.Ret, p.Types)
	if err != nil {
		return nil, true
	}
	if _, isRec := t.(*types.Record); isRec {
		return types.JSONSchema(t), false
	}
	return map[string]any{"type": "object", "properties": map[string]any{"result": types.JSONSchema(t)}, "required": []string{"result"}}, true
}

// ToolSchemas lists every action as the tool a client would see: name, signature, description, inputSchema and
// outputSchema (when there is a return type), sorted by name. `actum types --json` prints it.
func ToolSchemas(p *program.Program) []map[string]any {
	names := make([]string, 0, len(p.Actions))
	for n := range p.Actions {
		names = append(names, n)
	}
	sort.Strings(names)
	out := []map[string]any{}
	for _, n := range names {
		a := p.Actions[n]
		t := map[string]any{"name": n, "signature": p.Signature(a), "description": a.Desc, "inputSchema": inputSchema(p, a)}
		if o, _ := outputSchema(p, a); o != nil {
			t["outputSchema"] = o
		}
		out = append(out, t)
	}
	return out
}

// readOnly is true when the action has no allow net, run, write, mcp or store.
func readOnly(a *ast.Action) bool {
	for _, al := range a.Allows {
		switch al.Kind {
		case "net", "run", "write", "mcp", "store":
			return false
		}
	}
	return true
}
