package types

// JSONSchema describes t for MCP tool schemas. Every call returns fresh maps, so callers may edit the result.
func JSONSchema(t Type) map[string]any {
	switch t := t.(type) {
	case *basic:
		switch t {
		case Int:
			return map[string]any{"type": "integer"}
		case Float:
			return map[string]any{"type": "number"}
		case Bool:
			return map[string]any{"type": "boolean"}
		case Null:
			return map[string]any{"type": "null"}
		case Any:
			return map[string]any{}
		}
		return map[string]any{"type": "string"} // str, duration ("30s") and secret
	case *List:
		return map[string]any{"type": "array", "items": JSONSchema(t.Elem)}
	case *Map:
		return map[string]any{"type": "object", "additionalProperties": JSONSchema(t.Elem)}
	case *Enum:
		vals := make([]any, len(t.Values))
		for i, v := range t.Values {
			vals[i] = v
		}
		return map[string]any{"type": "string", "enum": vals}
	case *Optional:
		return nullable(JSONSchema(t.Inner))
	case *Record:
		props := map[string]any{}
		required := []string{}
		for _, f := range t.Fields {
			s := JSONSchema(f.T)
			if f.Desc != "" {
				s["description"] = f.Desc
			}
			props[f.Name] = s
			if !f.Optional {
				required = append(required, f.Name)
			}
		}
		s := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	return map[string]any{} // a type with no JSON form
}

// nullable adds null to a schema's type list (and to its enum). A schema with no type, such as any, already allows null.
func nullable(s map[string]any) map[string]any {
	typ, ok := s["type"].(string)
	if !ok || typ == "null" {
		return s
	}
	s["type"] = []any{typ, "null"}
	if e, ok := s["enum"].([]any); ok {
		s["enum"] = append(e, nil)
	}
	return s
}
