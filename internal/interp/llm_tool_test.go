package interp

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/value"
)

const testKey = "not-a-real-llm-key-0001"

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
	t.Setenv("OSTIO_ANTHROPIC_URL", srv.URL)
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

// llmRT is a runtime that talks to the fake API with the test key, whatever the machine's environment holds.
func llmRT(t *testing.T, l *llmServer, src string) *Runtime {
	t.Helper()
	l.start(t)
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	t.Setenv("OSTIO_MODEL", os.Getenv("OSTIO_TEST_MODEL"))
	rt := newRT(t, src, host.NewReal(t.TempDir(), nil))
	rt.SetRetrySleep(func(time.Duration) {})
	return rt
}

const rowType = "type Row = {name: str, n: int}\n"

// ask is an action t with the given output and chain.
func ask(output, chain string) string {
	return rowType + "action \"t\" { description = \"d\", output = " + output + ", do { " + chain + " } }\n"
}

func TestLLMText(t *testing.T) {
	l := &llmServer{replies: [][2]any{textReply("Shalom שלום")}}
	rt := llmRT(t, l, ask("str", `LLM("say hi").system("be brief").max_tokens(20)`))
	if got := call(t, rt, "t", ""); got != `"Shalom שלום"` {
		t.Fatalf("got %s", got)
	}
	r := l.reqs[0]
	if r["model"] != "claude-haiku-5-5" || r["system"] != "be brief" || r["max_tokens"] != float64(20) || r["tools"] != nil ||
		l.keys[0] != testKey || l.prompt(0) != "say hi" {
		t.Errorf("request = %v key=%s", r, l.keys[0])
	}
}

func TestLLMModelChoice(t *testing.T) {
	l := &llmServer{replies: [][2]any{textReply("x")}}
	t.Setenv("OSTIO_TEST_MODEL", "model-from-env")
	rt := llmRT(t, l, one(`[LLM("a"), LLM("b").model("model-from-arg")]`))
	call(t, rt, "t", "")
	if len(l.reqs) != 2 || l.reqs[0]["model"] != "model-from-env" || l.reqs[1]["model"] != "model-from-arg" || l.reqs[0]["max_tokens"] != float64(1024) {
		t.Errorf("requests = %v", l.reqs)
	}
}

func inputSchema(l *llmServer) map[string]any {
	return l.reqs[0]["tools"].([]any)[0].(map[string]any)["input_schema"].(map[string]any)
}

func TestLLMWithSchema(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":"Dana","n":3}`)}}
	rt := llmRT(t, l, ask("str", `LLM("who").check(Row).get("name")`))
	if got := call(t, rt, "t", ""); got != `"Dana"` {
		t.Fatalf("got %s", got)
	}
	if tc := l.reqs[0]["tool_choice"].(map[string]any); tc["name"] != "respond" || inputSchema(l)["type"] != "object" {
		t.Errorf("request = %v", l.reqs[0])
	}
}

func TestLLMList(t *testing.T) { // a Messages tool takes an object, so a list rides inside {"value": ...}
	l := &llmServer{replies: [][2]any{toolReply(`{"value":[{"name":"a","n":1},{"name":"b","n":2}]}`)}}
	rt := llmRT(t, l, ask("list<Row>", `LLM("rows")`))
	if got := call(t, rt, "t", ""); got != `[{"name":"a","n":1},{"name":"b","n":2}]` {
		t.Fatalf("got %s", got)
	}
	if inputSchema(l)["type"] != "object" {
		t.Errorf("schema is not an object: %v", l.reqs[0])
	}
}

func TestLLMValidationRetryOnce(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":"Dana","n":"three"}`), toolReply(`{"name":"Dana","n":3}`)}}
	rt := llmRT(t, l, ask("Row", `LLM("who")`))
	if got := call(t, rt, "t", ""); got != `{"name":"Dana","n":3}` {
		t.Fatalf("got %s", got)
	}
	if len(l.reqs) != 2 || !strings.Contains(l.prompt(1), "who") || !strings.Contains(l.prompt(1), "$.n") {
		t.Errorf("requests = %d, second prompt = %q", len(l.reqs), l.prompt(1))
	}
}

func TestLLMValidationFailsTwice(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":1}`)}}
	rt := llmRT(t, l, ask("Row", `LLM("who")`))
	if got := call(t, rt, "t", ""); got != "!llm_error" || len(l.reqs) != 2 {
		t.Fatalf("got %s after %d requests", got, len(l.reqs))
	}
}

func TestLLMWrappedAnswerNotObject(t *testing.T) { // used to panic (nil Object) and surface as internal_error
	for _, bad := range []string{"[1]", "null", "3"} {
		l := &llmServer{replies: [][2]any{toolReply(bad), toolReply(`{"value":[{"name":"a","n":1}]}`)}}
		rt := llmRT(t, l, ask("int", `LLM("rows").check(list<Row>).len()`))
		if got := call(t, rt, "t", ""); got != "1" || len(l.reqs) != 2 {
			t.Errorf("answer %s: got %s reqs=%d", bad, got, len(l.reqs))
		}
	}
	l := &llmServer{replies: [][2]any{toolReply("[1]")}}
	if got := call(t, llmRT(t, l, ask("list<Row>", `LLM("rows")`)), "t", ""); got != "!llm_error" || len(l.reqs) != 2 {
		t.Errorf("got %s reqs=%d", got, len(l.reqs))
	}
}

func llmErr(t *testing.T, rt *Runtime) *errs.Error {
	t.Helper()
	_, err := rt.Call(context.Background(), "t", nil)
	if err == nil {
		t.Fatal("want an error")
	}
	return err
}

func TestLLMMismatchErrorScrubbed(t *testing.T) {
	l := &llmServer{replies: [][2]any{toolReply(`{"name":"a","n":"` + testKey + `"}`)}}
	err := llmErr(t, llmRT(t, l, ask("Row", `LLM("who")`)))
	if err.Code != "llm_error" || strings.Contains(err.Message+err.Fix, testKey) {
		t.Fatalf("err = %+v", err)
	}
}

func TestLLMMissingKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	os.Unsetenv("ANTHROPIC_API_KEY")
	t.Setenv("OSTIO_ANTHROPIC_URL", "http://127.0.0.1:1") // never the real API
	err := llmErr(t, newRT(t, one(`LLM("hi")`), host.NewReal(t.TempDir(), nil)))
	if err.Code != "missing_secret" || !strings.Contains(err.Fix, "ANTHROPIC_API_KEY") {
		t.Fatalf("err = %+v", err)
	}
}

func TestLLMKeyNeverInError(t *testing.T) {
	l := &llmServer{replies: [][2]any{{401, `{"error":{"message":"bad key ` + testKey + ` given"}}`}}}
	rt := llmRT(t, l, one(`LLM("hi")`))
	err := llmErr(t, rt)
	if err.Code != "llm_error" || err.Status != 401 || strings.Contains(err.Message+err.Fix+err.Where, testKey) {
		t.Fatalf("err = %+v", err)
	}
	// nor in _ inside catch, nor in the log
	var log strings.Builder
	rt = llmRT(t, l, one(`LLM("hi").catch(_.message).tap(LOG(_))`))
	rt.Log = &log
	if got := call(t, rt, "t", ""); strings.Contains(got+log.String(), testKey) {
		t.Errorf("leaked: %s %s", got, log.String())
	}
}

func TestLLMRetriesOverload(t *testing.T) {
	l := &llmServer{replies: [][2]any{{529, `{"error":{"message":"overloaded"}}`}, {429, `{"error":{"message":"slow"}}`}, textReply("done")}}
	if got := call(t, llmRT(t, l, one(`LLM("hi").retry(3)`)), "t", ""); got != `"done"` || len(l.reqs) != 3 {
		t.Fatalf("got %s reqs=%d", got, len(l.reqs))
	}
	// without retry the 529 is an error at once
	l = &llmServer{replies: [][2]any{{529, `{}`}}}
	if err := llmErr(t, llmRT(t, l, one(`LLM("hi")`))); err.Status != 529 || len(l.reqs) != 1 {
		t.Fatalf("err=%+v reqs=%d", err, len(l.reqs))
	}
}

// ---- tool ----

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

const mcpDecls = `mcp "gh" { stdio = "some-server --flag" }
mcp "web" { http = "https://example.com/mcp", auth = WEB_KEY }
secret WEB_KEY
`

func TestToolTargetBuiltAtRunTimeNeedsAllow(t *testing.T) {
	h := &mcpHost{call: func(string, string, any) (any, error) { return "x", nil }}
	rt := newRT(t, mcpDecls+`script "t" { input { to: str }, do { TOOL(input.to, {a: 1}) } }
script "allowed" { input { to: str }, allow { mcp = ["gh"] }, do { TOOL(input.to, {}) } }
`, h)
	_, err := rt.Call(context.Background(), "t", obj(t, `{"to":"gh/create"}`))
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow { mcp = ["gh"] }`) || h.calls != 0 {
		t.Fatalf("err = %+v", err)
	}
	for to, want := range map[string]string{"gh/create": `"x"`, "web/create": "!permission_denied", "none/create": "!unknown_name", "gh": "!type_error", "gh/": "!type_error"} {
		if got := call(t, rt, "allowed", `{"to":"`+to+`"}`); got != want {
			t.Errorf("%s: got %s, want %s", to, got, want)
		}
	}
}

func TestToolArgsAndResult(t *testing.T) {
	var gotArgs []byte
	h := &mcpHost{call: func(server, tool string, args any) (any, error) {
		gotArgs, _ = value.Marshal(args)
		o := value.NewObject()
		o.Set("tool", server+"/"+tool)
		return o, nil
	}}
	rt := newRT(t, mcpDecls+one(`TOOL("gh/create_issue", {title: "t", n: 2})`), h)
	if got := call(t, rt, "t", ""); got != `{"tool":"gh/create_issue"}` || string(gotArgs) != `{"title":"t","n":2}` {
		t.Fatalf("got %s args=%s", got, gotArgs)
	}
	if got := call(t, newRT(t, mcpDecls+one(`TOOL("gh/ping", null)`), h), "t", ""); got != `{"tool":"gh/ping"}` {
		t.Errorf("no arguments: %s", got)
	}
	if got := call(t, newRT(t, mcpDecls+one(`TOOL("gh/ping", 1)`), h), "t", ""); got != "!type_error" {
		t.Errorf("a non-record argument: %s", got)
	}
	// text stays text; json() parses it
	h.call = func(string, string, any) (any, error) { return "[1]", nil }
	if got := call(t, newRT(t, mcpDecls+one(`[TOOL("gh/x", {}), TOOL("gh/x", {}).json()]`), h), "t", ""); got != `["[1]",[1]]` {
		t.Errorf("text: %s", got)
	}
}

func TestToolAuthSecret(t *testing.T) {
	h := &mcpHost{env: map[string]string{"WEB_KEY": "bearer-secret-value"}}
	h.call = func(string, string, any) (any, error) {
		return nil, errs.New("mcp_error", "failed with bearer-secret-value inside", "fix")
	}
	src := mcpDecls + one(`TOOL("web/search", {q: "x"})`)
	_, err := newRT(t, src, h).Call(context.Background(), "t", nil)
	if seen := h.srv; seen.Kind != "http" || seen.Target != "https://example.com/mcp" || seen.Token != "bearer-secret-value" {
		t.Errorf("server = %+v", seen)
	}
	if err == nil || err.Code != "mcp_error" || strings.Contains(err.Message, "bearer-secret-value") {
		t.Errorf("err = %+v", err)
	}
	// a missing auth secret fails before any call
	h2 := &mcpHost{call: func(string, string, any) (any, error) { return 1, nil }}
	if got := call(t, newRT(t, src, h2), "t", ""); got != "!missing_secret" || h2.calls != 0 {
		t.Errorf("got %s", got)
	}
}

func TestToolRetryNeedsSafe(t *testing.T) {
	flaky := func() *mcpHost {
		h := &mcpHost{}
		h.call = func(string, string, any) (any, error) {
			if h.calls < 3 {
				return nil, errs.New("mcp_transport", "link down", "try again")
			}
			return "ok", nil
		}
		return h
	}
	for _, c := range []struct {
		opts, want string
		calls      int
	}{{"", "!mcp_transport", 1}, {".retry(3, safe)", `"ok"`, 3}} {
		h := flaky()
		rt := newRT(t, mcpDecls+one(`TOOL("gh/t", {})`+c.opts), h)
		rt.SetRetrySleep(func(time.Duration) {})
		if got := call(t, rt, "t", ""); got != c.want || h.calls != c.calls {
			t.Errorf("%q: got %s after %d calls", c.opts, got, h.calls)
		}
	}
}

// TestMCPHelper is the child process of TestMCPStdioEndToEnd: a go-sdk server on stdio.
func TestMCPHelper(t *testing.T) {
	if os.Getenv("OSTIO_MCP_HELPER") != "1" {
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

func TestToolStdioEndToEnd(t *testing.T) {
	t.Setenv("OSTIO_MCP_HELPER", "1")
	exe := filepath.ToSlash(os.Args[0])
	src := fmt.Sprintf("mcp \"h\" { stdio = \"'%s' -test.run=^TestMCPHelper$\" }\n", exe) +
		one(`["Dana", "Avi"].map(TOOL("h/greet", {name: _}).get("greeting")).limit(1)`)
	rt := newRT(t, src, host.NewReal(t.TempDir(), nil))
	if got := call(t, rt, "t", ""); got != `["hello Dana","hello Avi"]` {
		t.Fatalf("got %s", got)
	}
}
