package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/toxice/actum/internal/a2a"
	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/mcpserve"
)

func cmdTypes(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("types", flag.ContinueOnError)
	mcpName := fs.String("mcp", "", "list the tools of this declared mcp server instead")
	agentURL := fs.String("a2a", "", "list the skills on the agent card at this URL instead")
	grpcURL := fs.String("grpc", "", "fetch and cache the schema of this gRPC server (grpc[s]://host:port)")
	auth := fs.String("auth", "", "with --grpc: send this secret as the bearer token")
	refresh := fs.Bool("refresh", false, "with --grpc: fetch again")
	asJSON := fs.Bool("json", false, "print JSON schemas instead of text; errors as JSON too")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if *agentURL != "" {
		return typesA2A(*agentURL, *asJSON, stdout, stderr)
	}
	if *grpcURL != "" {
		if len(pos) > 1 {
			return usageErr(stderr, "usage: actum types [file.act] --grpc <grpcs://host:port> [--auth SECRET] [--refresh] [--json]")
		}
		return typesGRPC(*grpcURL, *auth, *refresh, pos, *asJSON, stdout, stderr)
	}
	if len(pos) != 1 {
		return usageErr(stderr, "usage: actum types <file.act> [--mcp name] [--json]")
	}
	p, ok := loadChecked(pos[0], false, *asJSON, stderr)
	if !ok {
		return 1
	}
	if *mcpName != "" {
		return typesMCP(*mcpName, p.MCPs, p.Dir, p.MCPEnv(), *asJSON, stdout, stderr)
	}
	if *asJSON {
		b, _ := json.Marshal(mcpserve.ToolSchemas(p))
		fmt.Fprintln(stdout, string(b))
		return 0
	}
	for _, a := range p.Tools() {
		printTypeLine(stdout, p.Signature(a))
	}
	return 0
}

// printTypeLine styles a single tool/skill/method signature on TTY while keeping piped stdout plain.
func printTypeLine(w io.Writer, sig string) {
	l, print, styled := look.Of(w)
	if !styled {
		fmt.Fprintln(w, sig)
		return
	}
	head, comment, hasComment := strings.Cut(sig, "  // ")
	var styledHead string
	if name, rest, hasParen := strings.Cut(head, "("); hasParen {
		styledHead = l.Bold.Render(name) + "(" + rest
	} else if name, rest, hasColon := strings.Cut(head, ": "); hasColon {
		styledHead = l.Bold.Render(name) + ": " + l.Dim.Render(rest)
	} else {
		styledHead = l.Bold.Render(head)
	}
	if hasComment {
		print(styledHead + "  " + l.Dim.Render("// "+comment) + "\n")
		return
	}
	print(styledHead + "\n")
}

// typesA2A prints a remote agent's skills. The card is another party's text, so control characters are dropped.
func typesA2A(url string, asJSON bool, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	card, err := a2a.FetchCard(ctx, a2a.NoRedirect, url, "")
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, asJSON)
		return 1
	}
	if asJSON {
		b, _ := json.Marshal(card.Skills) // Marshal escapes control characters
		fmt.Fprintln(stdout, string(b))
		return 0
	}
	line := func(s string) string {
		return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && !unicode.IsSpace(r) {
				return -1
			}
			return r
		}, s)), " ")
	}
	printTypeLine(stdout, line(card.Name)+" "+line(card.Version)+"  // "+line(card.Description))
	for _, s := range card.Skills {
		out := line(s.ID) + ": " + line(s.Description)
		if len(s.Tags) > 0 {
			out += " [" + line(strings.Join(s.Tags, ", ")) + "]"
		}
		printTypeLine(stdout, out)
	}
	return 0
}

func typesMCP(name string, decls map[string]*ast.MCP, dir string, hide []string, asJSON bool, stdout, stderr io.Writer) int {
	d, ok := decls[name]
	if !ok {
		names := make([]string, 0, len(decls))
		for n := range decls {
			names = append(names, n)
		}
		sort.Strings(names)
		printErrs(stderr, []*errs.Error{errs.New("unknown_name", "no mcp server named "+name+" is declared", "declare it with: mcp \""+name+`" { stdio = "command" } or { http = "https://..." }; declared: `+strings.Join(names, ", "))}, nil, asJSON)
		return 1
	}
	srv := host.MCPServer{Kind: d.Kind, Target: d.Target, Hide: hide}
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
		c := *e
		c.Message = short(scrubber(secrets)(c.Message)) // the server's own words: scrubbed whole, then cut
		printErrs(stderr, []*errs.Error{&c}, scrubber(secrets), asJSON)
		return 1
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	if asJSON {
		list := []map[string]any{}
		for _, t := range tools {
			list = append(list, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema})
		}
		b, _ := json.Marshal(list)
		fmt.Fprintln(stdout, scrubber(secrets)(string(b))) // the whole text: a name or a schema may echo it too
		return 0
	}
	for _, t := range tools {
		line := t.Name + "(" + schemaParams(t.InputSchema) + ")"
		if d := strings.Join(strings.Fields(t.Description), " "); d != "" {
			line += "  // " + d
		}
		printTypeLine(stdout, scrubber(secrets)(line))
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
