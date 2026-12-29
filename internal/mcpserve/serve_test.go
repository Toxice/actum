package mcpserve

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/ostio-cli/internal/check"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
)

// fakeHost answers every HTTP call with {"id":"p1"}; a URL holding "boom" panics inside the host, "slow" waits
// for the call to end, and RUN prints a secret.
type fakeHost struct {
	host.Host
	calls atomic.Int32
}

func (h *fakeHost) HTTP(ctx context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	h.calls.Add(1)
	if strings.Contains(r.URL, "boom") {
		panic("host exploded")
	}
	if strings.Contains(r.URL, "slow") {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &host.HTTPResponse{Status: 200, Body: []byte(`{"id":"p1","tok":"s3cr3t-token"}`), ContentType: "application/json"}, nil
}
func (h *fakeHost) Run(context.Context, host.RunRequest) (*host.RunResult, error) {
	h.calls.Add(1)
	return &host.RunResult{Out: []byte("key=s3cr3t-token\n")}, nil
}
func (h *fakeHost) Getenv(n string) (string, bool) {
	switch n {
	case "API_TOKEN":
		return "s3cr3t-token", true
	case "NUM_SECRET":
		return "1234", true
	}
	return "", false
}

const notesSrc = `server "notes" { description = "Notes tools" }

secret API_TOKEN
secret NUM_SECRET

action "add_note" {
  description = "Add a note."
  input {
    title: str "Note title"
    body: str "Note text"
    n: int = 1 "How many"
  }
  output { id: str }
  do { GET("https://api.test/{input.title}") }
}

action "nums" {
  description = "Two numbers."
  output = list<int>
  do { [1, 2] }
}

action "greet" {
  description = "Say hello."
  output = str
  do { "שלום" }
}

action "bad" {
  description = "Always fails."
  output = any
  do { FAIL("nope", "it failed", fix: "do not call bad") }
}

action "crash" {
  description = "Panics in the host."
  output = any
  do { GET("https://api.test/boom") }
}

action "leak" {
  description = "Returns a secret."
  output = str
  do { GET("https://api.test/x").get("tok") }
}
`

func newRuntime(t *testing.T, src string) (*interp.Runtime, *fakeHost) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.act")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, errList := program.Load(path)
	if len(errList) == 0 {
		for _, e := range check.Check(p) {
			if !e.Warning {
				errList = append(errList, e)
			}
		}
	}
	if len(errList) > 0 {
		t.Fatalf("load: %v", errList[0])
	}
	h := &fakeHost{}
	rt := interp.New(p, h)
	t.Cleanup(func() { rt.Close() })
	return rt, h
}

func connect(t *testing.T, rt *interp.Runtime) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := Build(rt).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func newClient(t *testing.T, src string) (*mcp.ClientSession, *fakeHost) {
	t.Helper()
	rt, h := newRuntime(t, src)
	return connect(t, rt), h
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func tools(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		m[tl.Name] = tl
	}
	return m
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestListTools(t *testing.T) {
	cs, _ := newClient(t, `server "s" { description = "S" }
action "add_note" {
  description = "Add a note."
  input {
    title: str "Note title"
    body: str "Note text"
    n: int = 1 "How many"
  }
  output { id: str }
  do { POST("https://api.test/n", input) }
}
action "peek" {
  description = "Pure."
  output = int
  do { 1 }
}
`)
	got := tools(t, cs)
	if len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	if !got["peek"].Annotations.ReadOnlyHint {
		t.Error("peek should be read-only")
	}
	add := got["add_note"]
	if add == nil || add.Description != "Add a note." || add.Annotations.ReadOnlyHint {
		t.Fatalf("add_note = %+v", add)
	}
	var in struct {
		Required   []string
		Properties map[string]struct{ Description string }
	}
	b := asJSON(add.InputSchema)
	json.Unmarshal([]byte(b), &in)
	if strings.Join(in.Required, ",") != "title,body" || in.Properties["title"].Description != "Note title" {
		t.Errorf("input schema: %s", b)
	}
}

func TestSchemas(t *testing.T) {
	cs, _ := newClient(t, `server "s" { description = "S" }
type Row = {name: str "The row name"}
action "choose" {
  description = "Pick."
  input {
    mode: "a" | "b" = "a" "Which one"
    tags: list<str> = ["x"] "Tags"
    note: str? "Optional note"
  }
  output { rows: list<Row> "The rows", total: int "How many" }
  do { {rows: [], total: 0} }
}
action "open" {
  description = "Anything."
  output = any
  do { {a: 1} }
}
action "row" {
  description = "One row."
  output = Row
  do { {name: "r", extra: 1} }
}
`)
	got := tools(t, cs)
	var in struct {
		Required   []string
		Properties map[string]map[string]any
	}
	json.Unmarshal([]byte(asJSON(got["choose"].InputSchema)), &in)
	mode := in.Properties["mode"]
	if len(in.Required) != 0 || mode["default"] != "a" || mode["description"] != "Which one" || asJSON(mode["enum"]) != `["a","b"]` ||
		asJSON(in.Properties["tags"]["default"]) != `["x"]` || in.Properties["note"]["description"] != "Optional note" {
		t.Errorf("input schema: %s", asJSON(got["choose"].InputSchema))
	}
	out := asJSON(got["choose"].OutputSchema)
	for _, want := range []string{`"description":"The rows"`, `"description":"How many"`, `"description":"The row name"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output schema lacks %s: %s", want, out)
		}
	}
	if got["open"].OutputSchema != nil {
		t.Errorf("output = any must send no outputSchema: %s", asJSON(got["open"].OutputSchema))
	}
	if res := callTool(t, cs, "open", nil); asJSON(res.StructuredContent) != `{"result":{"a":1}}` || text(res) != `{"result":{"a":1}}` {
		t.Errorf("any: %s / %s", asJSON(res.StructuredContent), text(res))
	}
	if res := callTool(t, cs, "row", nil); text(res) != `{"name":"r"}` || asJSON(res.StructuredContent) != `{"name":"r"}` {
		t.Errorf("row: %s", text(res))
	}
}

func TestReadOnlyFollowsCalls(t *testing.T) {
	cs, _ := newClient(t, `server "s" { description = "S" }
script "write_it" { do { POST("https://api.test/n") } }
action "indirect" {
  description = "Writes through a script."
  output = any
  do { write_it() }
}
action "reader" {
  description = "Reads."
  output = any
  do { GET("https://api.test/n") }
}
action "via" {
  description = "Reads through an action."
  output = any
  do { reader() }
}
`)
	got := tools(t, cs)
	if got["indirect"].Annotations.ReadOnlyHint || !got["via"].Annotations.ReadOnlyHint {
		t.Errorf("indirect %v, via %v", got["indirect"].Annotations.ReadOnlyHint, got["via"].Annotations.ReadOnlyHint)
	}
}

func TestScriptsAndHooksAreNotTools(t *testing.T) {
	cs, _ := newClient(t, `server "s" {
  description = "S"
  codemode = true
}
script "private_helper" { do { 1 } }
hook "guard_shell" {
  on = before_tool
  match = "Bash"
  do { DENY("no") }
}
action "peek" {
  description = "Pure."
  output = int
  do { private_helper().then(1) }
}
`)
	got := tools(t, cs)
	if len(got) != 2 || got["peek"] == nil || got["run_script"] == nil {
		t.Fatalf("tools: %v", got)
	}
	if d := got["run_script"].Description; strings.Contains(d, "private_helper(") || strings.Contains(d, "guard_shell") {
		t.Errorf("description names a script or hook:\n%s", d)
	}
}

func TestCallStructured(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	res := callTool(t, cs, "add_note", map[string]any{"title": "a", "body": "b"})
	m, _ := res.StructuredContent.(map[string]any)
	if res.IsError || m["id"] != "p1" || !strings.Contains(text(res), `"id":"p1"`) {
		t.Fatalf("res: %+v text %s", res.StructuredContent, text(res))
	}
}

func TestListReturnWrapped(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	res := callTool(t, cs, "nums", nil)
	b := asJSON(res.StructuredContent)
	if b != `{"result":[1,2]}` || text(res) != `{"result":[1,2]}` {
		t.Fatalf("got %s / %s", b, text(res))
	}
	if ob := asJSON(tools(t, cs)["nums"].OutputSchema); !strings.Contains(ob, `"result"`) {
		t.Errorf("output schema not wrapped: %s", ob)
	}
}

func TestToolErrorIsError(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	res := callTool(t, cs, "bad", nil)
	var e struct{ Code, Fix string }
	if err := json.Unmarshal([]byte(text(res)), &e); !res.IsError || err != nil || e.Code != "nope" || e.Fix == "" {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
	if r := callTool(t, cs, "add_note", map[string]any{"title": 5}); !r.IsError || !strings.Contains(text(r), "validation_error") {
		t.Errorf("bad args: %s", text(r))
	}
}

func TestPanicDoesNotKillServer(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	res := callTool(t, cs, "crash", nil)
	if !res.IsError || !strings.Contains(text(res), "internal_error") {
		t.Fatalf("panic result: %v %s", res.IsError, text(res))
	}
	if r := callTool(t, cs, "nums", nil); r.IsError {
		t.Fatalf("server died: %s", text(r))
	}
}

func TestHebrewRoundTrip(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	res := callTool(t, cs, "greet", nil)
	m, _ := res.StructuredContent.(map[string]any)
	if m["result"] != "שלום" || !strings.Contains(text(res), "שלום") {
		t.Fatalf("got %v / %s", res.StructuredContent, text(res))
	}
}

func TestSecretScrubbedFromResult(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	res := callTool(t, cs, "leak", nil)
	b := asJSON(res.StructuredContent)
	if strings.Contains(text(res), "s3cr3t-token") || strings.Contains(b, "s3cr3t-token") || !strings.Contains(text(res), "***") {
		t.Fatalf("secret leaked: %s / %s", text(res), b)
	}
}

func TestScrubKeepsResultValid(t *testing.T) {
	cs, _ := newClient(t, strings.Replace(notesSrc, `action "greet"`, `action "num" {
  description = "A number equal to a secret."
  output { n: int }
  do { {n: 1234} }
}

action "greet"`, 1))
	res := callTool(t, cs, "num", nil)
	if res.IsError || res.StructuredContent != nil || strings.Contains(text(res), "1234") || !strings.Contains(text(res), "***") {
		t.Fatalf("res: %v %v %s", res.IsError, res.StructuredContent, text(res))
	}
}

func TestRunOutputScrubbed(t *testing.T) {
	cs, _ := newClient(t, `server "s" { description = "S" }
secret API_TOKEN
action "show" {
  description = "Prints the key."
  output = str
  do { RUN("printenv").env({KEY: API_TOKEN}) }
}
`)
	res := callTool(t, cs, "show", nil)
	if res.IsError || strings.Contains(text(res), "s3cr3t") || strings.Contains(asJSON(res.StructuredContent), "s3cr3t") || !strings.Contains(text(res), "key=***") {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
}

func TestHTTPHandlerServes(t *testing.T) {
	if HTTPHandler(mcp.NewServer(&mcp.Implementation{Name: "x", Version: "1"}, nil), false) == nil {
		t.Fatal("nil handler")
	}
}
