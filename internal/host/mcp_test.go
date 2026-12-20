package host

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/actum/internal/value"
)

type echoIn struct {
	Text string `json:"text"`
	N    int    `json:"n"`
}
type echoOut struct {
	Text string `json:"text"`
	N    int    `json:"n"`
}

// TestMCPHelper is the child process of the MCP tests: a tiny go-sdk server on stdio (it is skipped in a normal run).
func TestMCPHelper(t *testing.T) {
	if os.Getenv("ACTUM_MCP_HELPER") != "1" {
		t.Skip("child process of the MCP tests")
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "helper", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "echo", Description: "echoes"}, func(_ context.Context, _ *mcp.CallToolRequest, in echoIn) (*mcp.CallToolResult, echoOut, error) {
		return nil, echoOut{Text: in.Text, N: in.N + 1}, nil
	})
	s.AddTool(&mcp.Tool{Name: "boom", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "it broke"}}}, nil
	})
	s.AddTool(&mcp.Tool{Name: "json_text", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"a": [1, 2]}`}}}, nil
	})
	s.AddTool(&mcp.Tool{Name: "plain_text", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "just words"}}}, nil
	})
	s.Run(context.Background(), &mcp.StdioTransport{})
}

func helperServer(t *testing.T) context.Context {
	t.Setenv("ACTUM_MCP_HELPER", "1")
	return WithMCPServer(context.Background(), MCPServer{Kind: "stdio", Target: `"` + os.Args[0] + `" -test.run=^TestMCPHelper$`})
}

func TestMCPCallStdio(t *testing.T) {
	r := NewReal(t.TempDir(), nil).(*Real)
	defer r.Close()
	ctx := helperServer(t)
	obj := value.NewObject()
	obj.Set("text", "héllo שלום")
	obj.Set("n", int64(4))
	got, err := r.MCP(ctx, "h", "echo", obj)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := value.Marshal(got)
	if string(b) != `{"n":5,"text":"héllo שלום"}` {
		t.Errorf("structured = %s", b)
	}
	// a second call reuses the session
	if _, err := r.MCP(ctx, "h", "echo", obj); err != nil || len(r.mcpConns) != 1 {
		t.Errorf("second call: %v, conns=%d", err, len(r.mcpConns))
	}
	got, _ = r.MCP(ctx, "h", "json_text", nil)
	if b, _ := value.Marshal(got); string(b) != `{"a":[1,2]}` {
		t.Errorf("json text = %s", b)
	}
	if got, _ = r.MCP(ctx, "h", "plain_text", nil); got != "just words" {
		t.Errorf("plain text = %v", got)
	}
}

func TestMCPIsError(t *testing.T) {
	r := NewReal(t.TempDir(), nil).(*Real)
	defer r.Close()
	_, err := r.MCP(helperServer(t), "h", "boom", nil)
	if code(err) != "mcp_error" || !strings.Contains(err.Error(), "it broke") {
		t.Fatalf("err = %v", err)
	}
	_, err = r.MCP(helperServer(t), "h", "no_such_tool", nil)
	if code(err) != "mcp_error" {
		t.Fatalf("unknown tool: err = %v", err)
	}
}

func TestMCPTransportError(t *testing.T) {
	r := NewReal(t.TempDir(), nil).(*Real)
	defer r.Close()
	ctx := WithMCPServer(context.Background(), MCPServer{Kind: "stdio", Target: "actum-no-such-program-xyz"})
	_, err := r.MCP(ctx, "gone", "x", nil)
	if code(err) != "mcp_transport" {
		t.Fatalf("err = %v", err)
	}
	if _, err = r.MCP(context.Background(), "unconfigured", "x", nil); code(err) != "internal_error" {
		t.Fatalf("no server in ctx: err = %v", err)
	}
}

func TestListTools(t *testing.T) {
	ts, err := ListTools(helperServer(t), "h", MCPServer{Kind: "stdio", Target: `"` + os.Args[0] + `" -test.run=^TestMCPHelper$`})
	if err != nil || len(ts) != 4 {
		t.Fatalf("tools = %+v, %v", ts, err)
	}
	var echo *ToolInfo
	for i := range ts {
		if ts[i].Name == "echo" {
			echo = &ts[i]
		}
	}
	if echo == nil || echo.Description != "echoes" || echo.InputSchema["type"] != "object" {
		t.Errorf("echo = %+v", echo)
	}
}

func TestSplitCommand(t *testing.T) {
	for in, want := range map[string]string{
		`npx -y server`:           "npx|-y|server",
		`"C:\a b\x.exe" -f "a b"`: `C:\a b\x.exe|-f|a b`,
		`  one   two `:            "one|two",
		`say 'it is' ""`:          "say|it is|",
	} {
		if got := strings.Join(splitCommand(in), "|"); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
