package mcpserve

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/v1/interp"
	"github.com/toxice/actum/internal/v1/program"
)

// fakeHost answers every HTTP call with {"id":"p1"}; a URL holding "boom" panics inside the host.
type fakeHost struct {
	host.Host
	calls int
}

func (h *fakeHost) HTTP(_ context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	h.calls++
	if strings.Contains(r.URL, "boom") {
		panic("host exploded")
	}
	return &host.HTTPResponse{Status: 200, Body: []byte(`{"id":"p1","tok":"s3cr3t-token"}`), ContentType: "application/json"}, nil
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

const notesSrc = `server notes "Notes tools"

secret API_TOKEN
secret NUM_SECRET

action add_note(title: str "Note title", body: str, n: int = 1) -> {id: str}
  "Add a note."
  allow net "api.test"
{
  let r = http.get("https://api.test/" + title)
  return {id: r.id}
}

action nums() -> list<int>
  "Two numbers."
{ return [1, 2] }

action greet() -> str
  "Say hello."
{ return "שלום" }

action bad() -> null
  "Always fails."
{ fail("nope", "it failed", fix: "do not call bad") }

action crash() -> null
  "Panics in the host."
  allow net "api.test"
{ http.get("https://api.test/boom") }

action leak() -> str
  "Returns a secret."
  allow net "api.test"
{ return http.get("https://api.test/x").tok }
`

func newClient(t *testing.T, src string) (*mcp.ClientSession, *program.Program) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.act")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, errList := program.Load(path)
	if len(errList) > 0 {
		t.Fatalf("load: %v", errList[0])
	}
	rt := interp.New(p, &fakeHost{})
	t.Cleanup(func() { rt.Close() })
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
	return cs, p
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

func TestListTools(t *testing.T) {
	cs, _ := newClient(t, `server s "S"
action add_note(title: str "Note title", body: str, n: int = 1) -> {id: str}
  "Add a note."
  allow net "api.test"
{ return {id: title} }
action peek() -> int
  "Pure."
{ return 1 }
`)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 2 {
		t.Fatalf("tools: %v %v", res, err)
	}
	var add *mcp.Tool
	for _, tl := range res.Tools {
		if tl.Name == "add_note" {
			add = tl
		}
		if tl.Name == "peek" && !tl.Annotations.ReadOnlyHint {
			t.Error("peek should be read-only")
		}
	}
	if add == nil || add.Description != "Add a note." || add.Annotations.ReadOnlyHint {
		t.Fatalf("add_note = %+v", add)
	}
	b, _ := json.Marshal(add.InputSchema)
	var in struct {
		Required   []string
		Properties map[string]struct{ Description string }
	}
	json.Unmarshal(b, &in)
	if strings.Join(in.Required, ",") != "title,body" || in.Properties["title"].Description != "Note title" {
		t.Errorf("input schema: %s", b)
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
	b, _ := json.Marshal(res.StructuredContent)
	if string(b) != `{"result":[1,2]}` || text(res) != `{"result":[1,2]}` {
		t.Fatalf("got %s / %s", b, text(res))
	}
	tools, _ := cs.ListTools(context.Background(), nil)
	for _, tl := range tools.Tools {
		if tl.Name == "nums" {
			ob, _ := json.Marshal(tl.OutputSchema)
			if !strings.Contains(string(ob), `"result"`) {
				t.Errorf("output schema not wrapped: %s", ob)
			}
		}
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
	b, _ := json.Marshal(res.StructuredContent)
	if strings.Contains(text(res), "s3cr3t-token") || strings.Contains(string(b), "s3cr3t-token") || !strings.Contains(text(res), "***") {
		t.Fatalf("secret leaked: %s / %s", text(res), b)
	}
}

func TestScrubKeepsResultValid(t *testing.T) {
	cs, _ := newClient(t, strings.Replace(notesSrc, "action greet", "action num() -> {n: int}\n  \"A number equal to a secret.\"\n{ return {n: 1234} }\n\naction greet", 1))
	res := callTool(t, cs, "num", nil)
	if res.IsError || res.StructuredContent != nil || strings.Contains(text(res), "1234") || !strings.Contains(text(res), "***") {
		t.Fatalf("res: %v %v %s", res.IsError, res.StructuredContent, text(res))
	}
}

func TestHTTPHandlerServes(t *testing.T) {
	if HTTPHandler(mcp.NewServer(&mcp.Implementation{Name: "x", Version: "1"}, nil)) == nil {
		t.Fatal("nil handler")
	}
}
