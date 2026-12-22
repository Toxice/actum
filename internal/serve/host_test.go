package serve

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const rebound = prog + `
action "ask" {
  description = "Ask."
  input { msg: str "Message" }
  output = str
  do { input.msg }
}
`

func hostStatus(t *testing.T, ts *httptest.Server, method, path, host, token string) int {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	io.Copy(io.Discard, res.Body)
	return res.StatusCode
}

// A web page whose DNS name is rebound to 127.0.0.1 reaches the server with its own name as Host.
func TestForeignHostIsRefusedWithoutToken(t *testing.T) {
	src := strings.Replace(rebound, `server "hooks" { description = "Hooks" }`, `server "hooks" {
  description = "Hooks"
  a2a { action = ask, version = "1.0.0", tags = ["x"], examples = ["hi"] }
}`, 1)
	routes := []struct{ method, path string }{{"POST", "/a2a"}, {"GET", "/.well-known/agent-card.json"}, {"POST", "/mcp"}, {"GET", "/healthz"}}
	open := newServer(t, newRT(t, src, nil), "127.0.0.1:0")
	for _, r := range routes {
		for _, h := range []string{"evil.example", "evil.example:8080", "localhost.evil.example", "127.0.0.1.nip.io:80", "10.0.0.1"} {
			if code := hostStatus(t, open, r.method, r.path, h, ""); code != 403 {
				t.Errorf("%s with Host %s: %d, want 403", r.path, h, code)
			}
		}
		for _, h := range []string{"localhost", "LocalHost:8080", "127.0.0.1", "127.9.9.9:1", "[::1]", "[::1]:8080"} {
			if code := hostStatus(t, open, r.method, r.path, h, ""); code != 200 {
				t.Errorf("%s with Host %s: %d, want 200", r.path, h, code)
			}
		}
	}
	// a webhook has its own token, which a foreign page does not know
	if code := hostStatus(t, open, "POST", "/hooks/ping", "evil.example", "hook-secret"); code != 200 {
		t.Errorf("webhook: %d", code)
	}
	locked := newServer(t, newRT(t, src, map[string]string{tokenEnv: "tok-123456", "HOOK_TOKEN": "hook-secret", "API_TOKEN": "api-s3cr3t"}), "127.0.0.1:0")
	for _, r := range routes {
		if code := hostStatus(t, locked, r.method, r.path, "agent.example", "tok-123456"); code != 200 {
			t.Errorf("with a token, %s: %d, want 200", r.path, code)
		}
	}
}
