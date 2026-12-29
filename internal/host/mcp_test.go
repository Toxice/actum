package host

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/ostio-cli/internal/value"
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
	mode := os.Getenv("OSTIO_MCP_HELPER")
	if mode == "" {
		t.Skip("child process of the MCP tests")
	}
	if mode == "hang" { // never answers the handshake; leaves a heartbeat so the test can tell when it is dead
		for {
			f, _ := os.OpenFile(os.Getenv("OSTIO_MCP_BEAT"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			f.WriteString(".")
			f.Close()
			time.Sleep(50 * time.Millisecond)
		}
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
	s.AddTool(&mcp.Tool{Name: "getenv", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "[" + os.Getenv("STRIPE_KEY") + "|" + os.Getenv("PLAIN_VAR") + "]"}}}, nil
	})
	s.AddTool(&mcp.Tool{Name: "long", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("x", 5000) + "THE END"}}}, nil
	})
	s.Run(context.Background(), &mcp.StdioTransport{})
}

func helperServer(t *testing.T) context.Context {
	t.Setenv("OSTIO_MCP_HELPER", "1")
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
	if text, ok := got.(string); !ok || !strings.HasPrefix(text, "{") {
		t.Errorf("json text = %v, want the text as it came", got)
	}
	if got, _ = r.MCP(ctx, "h", "plain_text", nil); got != "just words" {
		t.Errorf("plain text = %v", got)
	}
}

func TestMCPDialTimeoutKillsChild(t *testing.T) {
	beat := filepath.Join(t.TempDir(), "beat")
	t.Setenv("OSTIO_MCP_HELPER", "hang")
	t.Setenv("OSTIO_MCP_BEAT", beat)
	r := NewReal(t.TempDir(), nil).(*Real)
	defer r.Close()
	ctx, cancel := context.WithTimeout(WithMCPServer(context.Background(), MCPServer{Kind: "stdio", Target: `"` + os.Args[0] + `" -test.run=^TestMCPHelper$`}), time.Second)
	defer cancel()
	if _, err := r.MCP(ctx, "h", "echo", nil); err != context.DeadlineExceeded {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	size := func() int64 {
		st, _ := os.Stat(beat)
		if st == nil {
			return 0
		}
		return st.Size()
	}
	if size() == 0 {
		t.Fatal("the child never started")
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(600 * time.Millisecond) {
		a := size()
		time.Sleep(600 * time.Millisecond)
		if a == size() {
			return // the heartbeat stopped: the child is gone
		}
	}
	t.Fatal("the child process is still running after the call timed out")
}

func TestMCPBearerNotSentToRedirectTarget(t *testing.T) {
	var gotAuth []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		w.WriteHeader(500)
	}))
	defer other.Close()
	var firstAuth string
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstAuth = r.Header.Get("Authorization")
		http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
	}))
	defer home.Close()
	r := NewReal(t.TempDir(), nil).(*Real)
	defer r.Close()
	ctx, cancel := context.WithTimeout(WithMCPServer(context.Background(), MCPServer{Kind: "http", Target: home.URL, Token: "tok-123"}), 3*time.Second)
	defer cancel()
	_, err := r.MCP(ctx, "web", "x", nil)
	if err == nil || firstAuth != "Bearer tok-123" {
		t.Fatalf("err=%v firstAuth=%q", err, firstAuth)
	}
	for _, a := range gotAuth {
		if a != "" {
			t.Errorf("the redirect target got Authorization %q", a)
		}
	}
	if len(gotAuth) != 0 {
		t.Errorf("the redirect was followed (%d requests)", len(gotAuth))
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
	ctx := WithMCPServer(context.Background(), MCPServer{Kind: "stdio", Target: "ostio-no-such-program-xyz"})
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
	if err != nil || len(ts) != 6 {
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

func TestMCPStdioChildGetsNoHiddenVariables(t *testing.T) {
	t.Setenv("STRIPE_KEY", "made-up")
	t.Setenv("PLAIN_VAR", "kept")
	r := NewReal(t.TempDir(), nil).(*Real)
	defer r.Close()
	srv, _ := helperServer(t).Value(mcpServerKey{}).(MCPServer)
	srv.Hide = []string{"STRIPE_KEY"}
	got, err := r.MCP(WithMCPServer(context.Background(), srv), "h", "getenv", nil)
	if err != nil || got != "[|kept]" {
		t.Errorf("got %v, %v", got, err)
	}
}

// The runtime scrubs an error before it cuts it, so the host must not cut first.
func TestMCPErrorIsNotCutByTheHost(t *testing.T) {
	r := NewReal(t.TempDir(), nil).(*Real)
	defer r.Close()
	_, err := r.MCP(helperServer(t), "h", "long", nil)
	if err == nil || !strings.Contains(err.Error(), "THE END") {
		t.Errorf("err = %.80v", err)
	}
}

// A connect that hangs holds up neither another caller past its own deadline nor Close.
func TestMCPSlowConnectDoesNotHoldOthers(t *testing.T) {
	var hits atomic.Int32
	in := make(chan struct{}, 8)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		in <- struct{}{}
		<-release
	}))
	defer srv.Close()
	defer close(release)
	r := NewReal(t.TempDir(), nil).(*Real)
	base := WithMCPServer(context.Background(), MCPServer{Kind: "http", Target: srv.URL})
	long, cancel := context.WithTimeout(base, 8*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := r.MCP(long, "h", "echo", nil)
		first <- err
	}()
	<-in
	short, stop := context.WithTimeout(base, 200*time.Millisecond)
	defer stop()
	start := time.Now()
	if _, err := r.MCP(short, "h", "echo", nil); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Errorf("the second caller: %v after %s", err, time.Since(start))
	}
	if hits.Load() != 1 {
		t.Errorf("%d connects at once, want 1", hits.Load())
	}
	start = time.Now()
	r.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Close took %s", d)
	}
	select {
	case err := <-first:
		if err == nil {
			t.Error("the connect that Close cut reported no error")
		}
	case <-time.After(2 * time.Second):
		t.Error("the first caller is still waiting after Close")
	}
}
