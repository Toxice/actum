package host

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/value"
)

// MCPServer says how to reach one declared server. Token is the revealed `auth` secret of an http server.
// The Host interface only gets a server name, so the interpreter puts this in the call's context.
type MCPServer struct {
	Kind, Target, Token string
	Hide                []string // environment variables a stdio server does not get
}

type mcpServerKey struct{}

func WithMCPServer(ctx context.Context, s MCPServer) context.Context {
	return context.WithValue(ctx, mcpServerKey{}, s)
}

// ToolInfo is one remote tool, for `ostio types --mcp`.
type ToolInfo struct {
	Name, Description string
	InputSchema       map[string]any
}

// mcpConn is one lazily opened session. dialing is held while connecting, so a server is dialed once, and a
// caller can stop waiting for it; mu guards cs and is never held over I/O.
type mcpConn struct {
	dialing chan struct{}
	quit    context.Context // ends when the host closes
	cut     context.CancelFunc
	mu      sync.Mutex
	cs      *mcp.ClientSession
}

func (c *mcpConn) session() *mcp.ClientSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cs
}

func closing() *errs.Error {
	return errs.New("internal_error", "the host is closing", "run it again")
}

// MCP calls tool on the server named server, which the context describes (WithMCPServer).
func (r *Real) MCP(ctx context.Context, server, tool string, args any) (any, error) {
	srv, ok := ctx.Value(mcpServerKey{}).(MCPServer)
	if !ok {
		return nil, errs.New("internal_error", "no description of mcp server "+server+" came with the call", "call it through the interpreter, which knows the mcp declaration")
	}
	cs, err := r.session(ctx, server, srv)
	if err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		var je *jsonrpc.Error
		switch {
		case errors.As(err, &je):
			return nil, errs.New("mcp_error", server+"."+tool+" failed: "+je.Message, "check the tool name and arguments with: ostio types --mcp "+server)
		case ctx.Err() != nil:
			return nil, ctx.Err()
		}
		r.drop(server, cs) // the link is broken: the next call, or the retry, opens a new one
		return nil, transport(server, err)
	}
	text := resultText(res)
	if res.IsError {
		return nil, errs.New("mcp_error", server+"."+tool+" reported an error: "+text, "check the arguments with: ostio types --mcp "+server)
	}
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err == nil {
			if v, err := value.Unmarshal(b); err == nil {
				return v, nil
			}
		}
	}
	return text, nil // text stays text (design 5.4); the caller decides whether to parse it
}

func resultText(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(t.Text)
		}
	}
	return sb.String()
}

func transport(server string, err error) *errs.Error {
	e := errs.New("mcp_transport", "cannot talk to mcp server "+server+": "+err.Error(), "check that the server starts (stdio) or is reachable (http), then try again")
	e.Retryable = true
	return e
}

func (r *Real) session(ctx context.Context, name string, srv MCPServer) (*mcp.ClientSession, error) {
	r.mcpMu.Lock()
	if r.mcpConns == nil {
		r.mcpConns = map[string]*mcpConn{}
	}
	c := r.mcpConns[name]
	if c == nil {
		c = &mcpConn{dialing: make(chan struct{}, 1)}
		c.quit, c.cut = context.WithCancel(context.Background())
		r.mcpConns[name] = c
	}
	r.mcpMu.Unlock()
	if cs := c.session(); cs != nil {
		return cs, nil
	}
	select {
	case c.dialing <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.quit.Done():
		return nil, closing()
	}
	defer func() { <-c.dialing }()
	if cs := c.session(); cs != nil {
		return cs, nil
	}
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.quit, cancel)()
	cs, err := dial(dctx, name, srv)
	c.mu.Lock()
	closed := c.quit.Err() != nil
	if err == nil && !closed {
		c.cs = cs
	}
	c.mu.Unlock()
	if closed {
		if cs != nil {
			cs.Close()
		}
		return nil, closing()
	}
	return cs, err
}

func (r *Real) drop(name string, cs *mcp.ClientSession) {
	r.mcpMu.Lock()
	c := r.mcpConns[name]
	r.mcpMu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.cs == cs {
		c.cs = nil
	}
	c.mu.Unlock()
	cs.Close()
}

// Close ends every open MCP session (and so stops the stdio servers this host started).
func (r *Real) Close() error {
	r.closeGRPC()
	r.mcpMu.Lock()
	conns := r.mcpConns
	r.mcpConns = nil
	r.mcpMu.Unlock()
	for _, c := range conns {
		c.cut() // a connect in progress gives up
		c.mu.Lock()
		cs := c.cs
		c.cs = nil
		c.mu.Unlock()
		if cs != nil {
			cs.Close()
		}
	}
	return nil
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// dial opens a session. The session outlives ctx (a later call reuses it), so connecting runs on a context
// without ctx's cancel, and ctx only stops the wait.
func dial(ctx context.Context, name string, s MCPServer) (*mcp.ClientSession, error) {
	var t mcp.Transport
	switch s.Kind {
	case "stdio":
		argv := splitCommand(s.Target)
		if len(argv) == 0 {
			return nil, transport(name, errors.New("the command is empty"))
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = ChildEnv(s.Hide)
		cmd.Stderr = os.Stderr // the server's own log lines go to stderr, never to our stdout
		t = &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}
	case "http":
		// no redirects: bearer would be re-added on every hop, so it could reach another host
		hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if s.Token != "" {
			hc.Transport = bearer{s.Token}
		}
		t = &mcp.StreamableClientTransport{Endpoint: s.Target, HTTPClient: hc}
	default:
		return nil, errs.New("internal_error", "unknown mcp kind "+s.Kind, "an mcp server is stdio or http")
	}
	type result struct {
		cs  *mcp.ClientSession
		err error
	}
	done := make(chan result, 1)
	// A server that never answers the handshake must not leak: cancelling dctx makes Connect give up and stop
	// the child. A session that did connect is not tied to dctx, so it outlives the call.
	dctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "ostio", Version: "1"}, nil).Connect(dctx, t, nil)
		done <- result{cs, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			cancel()
			return nil, transport(name, r.err)
		}
		_ = cancel // kept alive on purpose: cancelling dctx would end the session
		return r.cs, nil
	case <-ctx.Done():
		cancel()
		go func() {
			if r := <-done; r.cs != nil {
				r.cs.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// ListTools connects once, lists the remote tools and disconnects.
func ListTools(ctx context.Context, name string, s MCPServer) ([]ToolInfo, error) {
	cs, err := dial(ctx, name, s)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	var out []ToolInfo
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, transport(name, err)
		}
		ti := ToolInfo{Name: t.Name, Description: t.Description}
		if b, err := json.Marshal(t.InputSchema); err == nil {
			json.Unmarshal(b, &ti.InputSchema)
		}
		out = append(out, ti)
	}
	return out, nil
}

// splitCommand splits a command line on spaces like a shell would, minus the shell: "double" and 'single' quotes
// group words, and a backslash is an ordinary character, so Windows paths survive.
func splitCommand(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	started := false
	for _, c := range s {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteRune(c)
			}
		case c == '"' || c == '\'':
			quote, started = c, true
		case c == ' ' || c == '\t':
			if started {
				out = append(out, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(c)
			started = true
		}
	}
	if started {
		out = append(out, cur.String())
	}
	return out
}

// MCPServerFrom is what a host reads to learn how to reach the server a call names (see WithMCPServer).
func MCPServerFrom(ctx context.Context) (MCPServer, bool) {
	s, ok := ctx.Value(mcpServerKey{}).(MCPServer)
	return s, ok
}
