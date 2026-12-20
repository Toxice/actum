package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/types"
)

func cmdTypes(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("types", flag.ContinueOnError)
	mcpName := fs.String("mcp", "", "list the tools of this declared mcp server instead")
	asJSON := fs.Bool("json", false, "print errors as JSON")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "types needs one file")
	}
	p, ok := loadChecked(pos[0], false, *asJSON, stderr)
	if !ok {
		return 1
	}
	if *mcpName != "" {
		return typesMCP(*mcpName, p.MCPs, p.Dir, *asJSON, stdout, stderr)
	}
	names := make([]string, 0, len(p.Actions))
	for n := range p.Actions {
		names = append(names, n)
	}
	sort.Strings(names)
	typeStr := func(te interface{ String() string }, err *errs.Error) string {
		if err != nil {
			return "any"
		}
		return te.String()
	}
	for _, n := range names {
		a := p.Actions[n]
		ps := make([]string, len(a.Params))
		for i, par := range a.Params {
			t, err := types.FromAST(par.Type, p.Types)
			ps[i] = par.Name + ": " + typeStr(t, err)
			if par.Default != nil {
				ps[i] += " = ..."
			}
		}
		line := a.Name + "(" + strings.Join(ps, ", ") + ")"
		if a.Ret != nil {
			t, err := types.FromAST(a.Ret, p.Types)
			line += " -> " + typeStr(t, err)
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
		fmt.Fprintln(stdout, line)
	}
	return 0
}

func typesMCP(name string, decls map[string]*ast.MCPDecl, dir string, asJSON bool, stdout, stderr io.Writer) int {
	d, ok := decls[name]
	if !ok {
		names := make([]string, 0, len(decls))
		for n := range decls {
			names = append(names, n)
		}
		sort.Strings(names)
		printErrs(stderr, []*errs.Error{errs.New("unknown_name", "no mcp server named "+name+" is declared", "declare it with: mcp "+name+` = stdio "cmd" or http "url"; declared: `+strings.Join(names, ", "))}, nil, asJSON)
		return 1
	}
	srv := host.MCPServer{Kind: d.Kind, Target: d.Target}
	var secrets []string
	if d.Auth != "" {
		dotenv, err := host.LoadDotEnv(filepath.Join(dir, ".env"))
		if err != nil {
			printErrs(stderr, []*errs.Error{asErr(err)}, nil, asJSON)
			return 1
		}
		tok, found := os.LookupEnv(d.Auth)
		if !found {
			tok, found = dotenv[d.Auth]
		}
		if !found {
			printErrs(stderr, []*errs.Error{errs.New("missing_secret", "the secret "+d.Auth+" is not set", "set "+d.Auth+" in the environment or in .env next to the .act file")}, nil, asJSON)
			return 1
		}
		srv.Token, secrets = tok, []string{tok}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tools, err := host.ListTools(ctx, name, srv)
	if err != nil {
		e, isErr := err.(*errs.Error)
		if !isErr {
			e = errs.New("mcp_error", err.Error(), "check that the server runs and that its address and auth are right")
		}
		printErrs(stderr, []*errs.Error{e}, scrubber(secrets), asJSON)
		return 1
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	for _, t := range tools {
		line := t.Name + "(" + schemaParams(t.InputSchema) + ")"
		if d := strings.Join(strings.Fields(t.Description), " "); d != "" {
			line += "  // " + d
		}
		fmt.Fprintln(stdout, scrubber(secrets)(line))
	}
	return 0
}

// schemaParams renders a JSON-schema object as `a: str, b?: int`.
func schemaParams(s map[string]any) string {
	props, _ := s["properties"].(map[string]any)
	req := map[string]bool{}
	if r, ok := s["required"].([]any); ok {
		for _, x := range r {
			if n, ok := x.(string); ok {
				req[n] = true
			}
		}
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, len(keys))
	for i, k := range keys {
		q := ""
		if !req[k] {
			q = "?"
		}
		out[i] = k + q + ": " + schemaType(props[k])
	}
	return strings.Join(out, ", ")
}

func schemaType(v any) string {
	m, _ := v.(map[string]any)
	switch m["type"] {
	case "string":
		return "str"
	case "integer":
		return "int"
	case "number":
		return "float"
	case "boolean":
		return "bool"
	case "array":
		if it, ok := m["items"]; ok {
			return "list<" + schemaType(it) + ">"
		}
		return "list<any>"
	case "object":
		if _, ok := m["properties"]; ok {
			return "{" + schemaParams(m) + "}"
		}
		return "map<any>"
	}
	return "any"
}
