package interp

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/value"
)

func init() { effects["TOOL"] = toolStep }

func toolStep(f *frame, s *ast.Step) (any, *errs.Error) {
	target, err := arg[string](f, s, 0, `"server/tool"`)
	if err != nil {
		return nil, err
	}
	args, err := f.eval(s.Args[1].Value)
	if err != nil {
		return nil, err
	}
	return f.callTool(s, target, args)
}

// callTool is the one way a TOOL call leaves the runtime, so the hooks of design 5.13 guard it here.
func (f *frame) callTool(s *ast.Step, target string, args any) (any, *errs.Error) {
	server, tool, _ := strings.Cut(target, "/")
	if server == "" || tool == "" {
		return nil, errs.New("type_error", "TOOL needs a target like server/tool, got "+strconv.Quote(f.short(target, 80)), `write TOOL("files/read_file", {path: p})`)
	}
	d := f.rt.Prog.MCPs[server]
	if d == nil {
		return nil, errs.New("unknown_name", "there is no mcp server "+strconv.Quote(f.short(server, 80)), `declare it: mcp "name" { stdio = "command" }`)
	}
	if !slices.Contains(f.perms.MCP, server) {
		return nil, f.denied("call the mcp server "+server, "mcp", server)
	}
	if _, ok := args.(*value.Object); args != nil && !ok {
		return nil, errs.New("type_error", "TOOL needs its arguments as a record, got "+typeOf(args), "write TOOL("+strconv.Quote(target)+", {name: value})")
	}
	h, err := f.host()
	if err != nil {
		return nil, err
	}
	// the Host interface only carries the server's name, so its address and token go in the context
	srv := host.MCPServer{Kind: d.Kind, Target: d.Target, Hide: f.rt.Prog.SecretEnv()}
	if d.Auth != "" {
		tok, ok := f.rt.Secrets[d.Auth]
		if !ok {
			return nil, errs.New("missing_secret", "the secret "+d.Auth+" is not set", "set "+d.Auth+" in the environment or in .env next to "+f.rt.entryName())
		}
		srv.Token = tok
	}
	if args, err = f.guardTool("before_tool", target, args, nil); err != nil {
		return nil, err
	}
	var out any
	err = f.attempt(s, mcpCall, func(ctx context.Context, _ int) error {
		v, e := h.MCP(host.WithMCPServer(ctx, srv), server, tool, args)
		out = v
		return e
	})
	if err != nil {
		return nil, f.shortened(err) // the server's own words
	}
	if _, err := f.guardTool("after_tool", target, args, out); err != nil {
		return nil, err
	}
	return out, nil
}
