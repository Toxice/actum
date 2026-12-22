package interp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/toxice/actum/internal/v1/program"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/value"
)

const testKey = "sk-ant-test-0123456789"

// llmServer is a fake Anthropic API: reply i answers request i (the last one repeats).
type llmServer struct {
	mu      sync.Mutex
	replies [][2]any // status, body
	reqs    []map[string]any
	keys    []string
}

func (l *llmServer) start(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		l.mu.Lock()
		n := len(l.reqs)
		l.reqs, l.keys = append(l.reqs, m), append(l.keys, r.Header.Get("x-api-key"))
		rep := l.replies[min(n, len(l.replies)-1)]
		l.mu.Unlock()
		w.WriteHeader(rep[0].(int))
		io.WriteString(w, rep[1].(string))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ACTUM_ANTHROPIC_URL", srv.URL)
}

func textReply(s string) [2]any {
	b, _ := json.Marshal(s)
	return [2]any{200, `{"content":[{"type":"text","text":` + string(b) + `}]}`}
}

func toolReply(json string) [2]any {
	return [2]any{200, `{"content":[{"type":"tool_use","name":"respond","input":` + json + `}]}`}
}

func (l *llmServer) prompt(i int) string {
	return l.reqs[i]["messages"].([]any)[0].(map[string]any)["content"].(string)
}

var keyEnv = map[string]string{"ANTHROPIC_API_KEY": testKey}

func TestLLMAskText(t *testing.T) {
	l := &llmServer{replies: [][2]any{textReply("Shalom שלום")}}
	l.start(t)
	out, err, _ := runAct(t, act("allow llm", `return llm.ask("say hi", system: "be brief", max_tokens: 20)`), keyEnv)
	if err != nil || out != `"Shalom שלום"` {
		t.Fatalf("out=%s err=%+v", out, err)
	}
	r := l.reqs[0]
	if r["model"] != "claude-haiku-5-5" || r["system"] != "be brief" || r["max_tokens"] != float64(20) || l.keys[0] != testKey || l.prompt(0) != "say hi" {
		t.Errorf("request = %v key=%s", r, l.keys[0])
	}
}

func TestLLMModelChoice(t *testing.T) {
	l := &llmServer{replies: [][2]any{textReply("x")}}
	l.start(t)
	env := map[string]string{"ANTHROPIC_API_KEY": testKey, "ACTUM_MODEL": "model-from-env"}
	runAct(t, act("allow llm", `return llm.ask("a")`), env)
	runAct(t, act("allow llm", `return llm.ask("b", model: "model-from-arg")`), env)
	if l.reqs[0]["model"] != "model-from-env" || l.reqs[1]["model"] != "model-from-arg" || l.reqs[0]["max_tokens"] != float64(1024) {
		t.Errorf("requests = %v", l.reqs)
	}
}

const rowType = "type Row = {name: str, n: int}\n"

func TestLLMAskAs(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":"Dana","n":3}`)}}
	l.start(t)
	out, err, _ := runAct(t, rowType+act("allow llm", `
let r = llm.ask("who", as: Row)
return r.name`), keyEnv)
	if err != nil || out != `"Dana"` {
		t.Fatalf("out=%s err=%+v", out, err)
	}
	tc := l.reqs[0]["tool_choice"].(map[string]any)
	schema := l.reqs[0]["tools"].([]any)[0].(map[string]any)["input_schema"].(map[string]any)
	if tc["name"] != "respond" || schema["type"] != "object" {
		t.Errorf("request = %v", l.reqs[0])
	}
}

func TestLLMAskAsList(t *testing.T) { // a Messages tool takes an object, so a list rides inside {"value": ...}
	l := &llmServer{replies: [][2]any{toolReply(`{"value":[{"name":"a","n":1},{"name":"b","n":2}]}`)}}
	l.start(t)
	out, err, _ := runAct(t, rowType+act("allow llm", `return llm.ask("rows", as: list<Row>).len()`), keyEnv)
	if err != nil || out != `2` {
		t.Fatalf("out=%s err=%+v", out, err)
	}
	if l.reqs[0]["tools"].([]any)[0].(map[string]any)["input_schema"].(map[string]any)["type"] != "object" {
		t.Errorf("schema is not an object: %v", l.reqs[0])
	}
}

func TestLLMValidationRetryOnce(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":"Dana","n":"three"}`), toolReply(`{"name":"Dana","n":3}`)}}
	l.start(t)
	out, err, _ := runAct(t, rowType+act("allow llm", `return llm.ask("who", as: Row)`), keyEnv)
	if err != nil || out != `{"name":"Dana","n":3}` {
		t.Fatalf("out=%s err=%+v", out, err)
	}
	if len(l.reqs) != 2 || !strings.Contains(l.prompt(1), "who") || !strings.Contains(l.prompt(1), "$.n") {
		t.Errorf("requests = %d, second prompt = %q", len(l.reqs), l.prompt(1))
	}
}

func TestLLMValidationFailsTwice(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":1}`)}}
	l.start(t)
	_, err, _ := runAct(t, rowType+act("allow llm", `return llm.ask("who", as: Row)`), keyEnv)
	if err == nil || err.Code != "llm_error" || err.Fix == "" || len(l.reqs) != 2 {
		t.Fatalf("err=%+v requests=%d", err, len(l.reqs))
	}
}

func TestLLMWrappedAnswerNotObject(t *testing.T) { // used to panic (nil Object) and surface as internal_error
	for _, bad := range []string{"[1]", "null", "3"} {
		l := &llmServer{replies: [][2]any{toolReply(bad), toolReply(`{"value":[{"name":"a","n":1}]}`)}}
		l.start(t)
		out, err, _ := runAct(t, rowType+act("allow llm", `return llm.ask("rows", as: list<Row>).len()`), keyEnv)
		if err != nil || out != "1" || len(l.reqs) != 2 {
			t.Errorf("answer %s: out=%s err=%+v reqs=%d", bad, out, err, len(l.reqs))
		}
	}
	l := &llmServer{replies: [][2]any{toolReply("[1]")}}
	l.start(t)
	_, err, _ := runAct(t, rowType+act("allow llm", `return llm.ask("rows", as: list<Row>)`), keyEnv)
	if err == nil || err.Code != "llm_error" || len(l.reqs) != 2 {
		t.Errorf("err=%+v reqs=%d", err, len(l.reqs))
	}
}

func TestLLMMismatchErrorScrubbed(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":"a","n":"` + testKey + `"}`)}}
	l.start(t)
	_, err, _ := runAct(t, rowType+act("allow llm", `return llm.ask("who", as: Row)`), keyEnv)
	if err == nil || err.Code != "llm_error" || strings.Contains(err.Message+err.Fix, testKey) {
		t.Fatalf("err = %+v", err)
	}
}

func TestLLMNeedsAllow(t *testing.T) {
	l := &llmServer{replies: [][2]any{textReply("x")}}
	l.start(t)
	_, err, _ := runAct(t, act("", `return llm.ask("hi")`), keyEnv)
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, "allow llm") || len(l.reqs) != 0 {
		t.Fatalf("err = %+v", err)
	}
}

func TestLLMMissingKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	os.Unsetenv("ANTHROPIC_API_KEY")
	_, err, _ := runAct(t, act("allow llm", `return llm.ask("hi")`), nil)
	if err == nil || err.Code != "missing_secret" || !strings.Contains(err.Fix, "ANTHROPIC_API_KEY") {
		t.Fatalf("err = %+v", err)
	}
}

func TestLLMKeyNeverInError(t *testing.T) {
	l := &llmServer{replies: [][2]any{{401, `{"error":{"message":"bad key ` + testKey + ` given"}}`}}}
	l.start(t)
	_, err, _ := runAct(t, act("allow llm", `return llm.ask("hi")`), keyEnv)
	if err == nil || err.Code != "llm_error" || err.Status != 401 || strings.Contains(err.Message+err.Fix+err.Where, testKey) {
		t.Fatalf("err = %+v", err)
	}
}

func TestLLMRetriesOverload(t *testing.T) {
	l := &llmServer{replies: [][2]any{{529, `{"error":{"message":"overloaded"}}`}, {429, `{"error":{"message":"slow"}}`}, textReply("done")}}
	l.start(t)
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	out, err, slept, _ := runRetry(t, act("allow llm\nretry 3", `return llm.ask("hi")`))
	if err != nil || out != `"done"` || len(l.reqs) != 3 || len(slept) != 2 {
		t.Fatalf("out=%s err=%+v reqs=%d slept=%v", out, err, len(l.reqs), slept)
	}
	// without a retry clause the 529 is an error at once
	l2 := &llmServer{replies: [][2]any{{529, `{}`}}}
	l2.start(t)
	_, err, _, _ = runRetry(t, act("allow llm", `return llm.ask("hi")`))
	if err == nil || err.Status != 529 || len(l2.reqs) != 1 {
		t.Fatalf("err=%+v reqs=%d", err, len(l2.reqs))
	}
}

// ---- mcp ----

// mcpHost answers MCP calls from the test and records the server description it got.
type mcpHost struct {
	host.Host
	env   map[string]string
	call  func(server, tool string, args any) (any, error)
	calls int
	srv   host.MCPServer // what the last call's context said about the server
}

func (h *mcpHost) Getenv(n string) (string, bool) { v, ok := h.env[n]; return v, ok }
func (h *mcpHost) MCP(ctx context.Context, server, tool string, args any) (any, error) {
	h.calls++
	h.srv, _ = host.MCPServerFrom(ctx)
	return h.call(server, tool, args)
}

const mcpDecls = "mcp gh = stdio \"some-server --flag\"\nmcp web = http \"https://example.com/mcp\" auth WEB_KEY\nsecret WEB_KEY\n"

func TestMCPNeedsAllow(t *testing.T) {
	h := &mcpHost{call: func(string, string, any) (any, error) { return "x", nil }}
	_, err := runFake2(t, mcpDecls+act(`allow mcp "web"`, `return gh.create({a: 1})`), h)
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow mcp "gh"`) || h.calls != 0 {
		t.Fatalf("err = %+v", err)
	}
}

func TestMCPCallArgsAndResult(t *testing.T) {
	var gotArgs []byte
	h := &mcpHost{call: func(server, tool string, args any) (any, error) {
		gotArgs, _ = value.Marshal(args)
		o := value.NewObject()
		o.Set("tool", server+"."+tool)
		return o, nil
	}}
	v, err := runFake2(t, mcpDecls+act(`allow mcp "gh"`, `return gh.create_issue({title: "t", n: 2})`), h)
	b, _ := value.Marshal(v)
	if err != nil || string(b) != `{"tool":"gh.create_issue"}` || string(gotArgs) != `{"title":"t","n":2}` {
		t.Fatalf("v=%s err=%+v args=%s", b, err, gotArgs)
	}
	if _, err = runFake2(t, mcpDecls+act(`allow mcp "gh"`, `return gh.ping()`), h); err != nil {
		t.Errorf("no arguments: %+v", err)
	}
	if _, err = runFake2(t, mcpDecls+act(`allow mcp "gh"`, `return gh.ping(1)`), h); err == nil || err.Code != "type_error" {
		t.Errorf("a non-record argument: %+v", err)
	}
}

func TestMCPAuthSecret(t *testing.T) {
	h := &mcpHost{env: map[string]string{"WEB_KEY": "bearer-secret-value"}}
	h.call = func(string, string, any) (any, error) {
		return nil, errs.New("mcp_error", "failed with bearer-secret-value inside", "fix")
	}
	_, err := runFake2(t, mcpDecls+act(`allow mcp "web"`, `return web.search({q: "x"})`), h)
	if seen := h.srv; seen.Kind != "http" || seen.Target != "https://example.com/mcp" || seen.Token != "bearer-secret-value" {
		t.Errorf("server = %+v", seen)
	}
	if err == nil || err.Code != "mcp_error" || strings.Contains(err.Message, "bearer-secret-value") {
		t.Errorf("err = %+v", err)
	}
	// a missing auth secret fails before any call
	h2 := &mcpHost{call: func(string, string, any) (any, error) { return 1, nil }}
	_, err = runFake2(t, mcpDecls+act(`allow mcp "web"`, `return web.search({})`), h2)
	if err == nil || err.Code != "missing_secret" || h2.calls != 0 {
		t.Errorf("err = %+v", err)
	}
}

func TestMCPRetryNeedsSafe(t *testing.T) {
	flaky := func(h *mcpHost) {
		h.call = func(string, string, any) (any, error) {
			if h.calls < 3 {
				return nil, errs.New("mcp_transport", "link down", "try again")
			}
			return "ok", nil
		}
	}
	h := &mcpHost{}
	flaky(h)
	_, err := runFake2(t, mcpDecls+act("allow mcp \"gh\"\nretry 3", `return gh.t()`), h)
	if err == nil || err.Code != "mcp_transport" || h.calls != 1 {
		t.Fatalf("without safe: err=%+v calls=%d", err, h.calls)
	}
	h = &mcpHost{}
	flaky(h)
	v, err := runFake2(t, mcpDecls+act("allow mcp \"gh\"\nretry 3 safe", `return gh.t()`), h)
	if err != nil || v != "ok" || h.calls != 3 {
		t.Fatalf("with safe: v=%v err=%+v calls=%d", v, err, h.calls)
	}
}

func runFake2(t *testing.T, src string, h host.Host) (any, *errs.Error) {
	t.Helper()
	p, el := program.Load(writeAct(t, src))
	if len(el) > 0 {
		t.Fatal(el[0])
	}
	rt := New(p, h)
	rt.Log = &bytes.Buffer{}
	rt.retrySleep = func(time.Duration) {}
	return rt.CallAction(context.Background(), "t", nil)
}

// TestMCPHelper is the child process of TestMCPStdioEndToEnd: a go-sdk server on stdio.
func TestMCPHelper(t *testing.T) {
	if os.Getenv("ACTUM_MCP_HELPER") != "1" {
		t.Skip("child process of the MCP test")
	}
	type in struct {
		Name string `json:"name"`
	}
	type out struct {
		Greeting string `json:"greeting"`
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "helper", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "greet"}, func(_ context.Context, _ *mcp.CallToolRequest, a in) (*mcp.CallToolResult, out, error) {
		return nil, out{"hello " + a.Name}, nil
	})
	s.Run(context.Background(), &mcp.StdioTransport{})
}

func TestMCPStdioEndToEnd(t *testing.T) {
	t.Setenv("ACTUM_MCP_HELPER", "1")
	exe := filepath.ToSlash(os.Args[0])
	src := fmt.Sprintf("mcp h = stdio \"'%s' -test.run=^TestMCPHelper$\"\n", exe) + act(`allow mcp "h"`, `
let a = h.greet({name: "Dana"})
let b = h.greet({name: "Avi"})
return [a.greeting, b.greeting]`)
	p, el := program.Load(writeAct(t, src))
	if len(el) > 0 {
		t.Fatal(el[0])
	}
	rt := New(p, host.NewReal(t.TempDir(), nil))
	rt.Log = &bytes.Buffer{}
	defer rt.Close()
	v, err := rt.CallAction(context.Background(), "t", nil)
	b, _ := value.Marshal(v)
	if err != nil || string(b) != `["hello Dana","hello Avi"]` {
		t.Fatalf("out=%s err=%+v", b, err)
	}
}
