// Package mcpserve serves an Ostio program as an MCP server (design 5.6, 5.14): one tool per action, plus run_script in Code Mode.
package mcpserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/value"
)

// Build makes the MCP server for rt's program. Every result and error text goes through rt.ScrubText.
func Build(rt *interp.Runtime) *mcp.Server {
	name := "ostio"
	if s := rt.Prog.Server; s != nil && s.Name != "" {
		name = s.Name
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: name, Version: "0.6.1"}, nil)
	for _, a := range rt.Prog.Tools() { // scripts and hooks are not tools
		out, wrap := outputSchema(rt.Prog, a)
		tool := &mcp.Tool{
			Name:        a.Name,
			Description: a.Desc,
			InputSchema: inputSchema(rt.Prog, a),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: rt.Prog.ReadOnly(a)},
		}
		if out != nil {
			tool.OutputSchema = out
		}
		srv.AddTool(tool, handler(rt, func(ctx context.Context, args *value.Object) (any, *errs.Error) {
			return rt.Call(ctx, a.Name, args)
		}, wrap))
	}
	if rt.Prog.Server != nil && rt.Prog.Server.CodeMode {
		addRunScript(srv, rt)
	}
	return srv
}

// handler decodes the arguments, runs call, and builds the result. A panic becomes an internal_error result.
func handler(rt *interp.Runtime, call func(context.Context, *value.Object) (any, *errs.Error), wrap bool) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (res *mcp.CallToolResult, _ error) {
		defer func() {
			if r := recover(); r != nil {
				res = errorResult(rt, errs.New("internal_error", fmt.Sprintf("internal panic: %v", r), "this is a bug in ostio; report it together with the call that caused it"))
			}
		}()
		args, err := decodeArgs(req.Params.Arguments)
		if err != nil {
			return errorResult(rt, err), nil
		}
		v, err := call(ctx, args)
		if err != nil {
			return errorResult(rt, err), nil
		}
		return okResult(rt, v, wrap), nil
	}
}

func decodeArgs(raw json.RawMessage) (*value.Object, *errs.Error) {
	if len(raw) == 0 || string(raw) == "null" {
		return value.NewObject(), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := value.DecodeJSON(dec, 0)
	o, isObj := v.(*value.Object)
	if err != nil || !isObj {
		return nil, errs.New("validation_error", "the tool arguments must be a JSON object", "send the arguments as an object keyed by param name")
	}
	return o, nil
}

func okResult(rt *interp.Runtime, v any, wrap bool) *mcp.CallToolResult {
	if wrap {
		o := value.NewObject()
		o.Set("result", v)
		v = o
	}
	b, err := value.Marshal(v)
	if err != nil {
		return errorResult(rt, value.AsErr(err, errs.New("internal_error", "cannot encode the result: "+err.Error(), "return plain values (str, int, list, record)")))
	}
	s := rt.ScrubText(string(b))
	if !json.Valid([]byte(s)) { // scrubbing a value such as a numeric secret broke the JSON: send text only
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}, StructuredContent: json.RawMessage(s)}
}

func errorResult(rt *interp.Runtime, e *errs.Error) *mcp.CallToolResult {
	b, _ := json.Marshal(e)
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: rt.ScrubText(string(b))}}}
}

// ServeStdio serves s on stdin and the original stdout. os.Stdout then points at stderr, so a stray print from
// Go code cannot corrupt the protocol.
func ServeStdio(ctx context.Context, s *mcp.Server) error {
	out := os.Stdout
	os.Stdout = os.Stderr
	return s.Run(ctx, &mcp.IOTransport{Reader: os.Stdin, Writer: out})
}

// HTTPHandler serves s over streamable HTTP; package serve mounts it at /mcp. anyHost: a token guards it, so the
// SDK's DNS rebinding check, which refuses a proxy's Host on a loopback address, is off.
func HTTPHandler(s *mcp.Server, anyHost bool) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{DisableLocalhostProtection: anyHost})
}
