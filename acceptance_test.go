package actum_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/actum/internal/guide"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "actumacc")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin = filepath.Join(dir, "actum.exe")
	if out, err := exec.Command("go", "build", "-o", bin, "./cmd/actum").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// cleanEnv is the process environment without anything that would change a run: a real token, key or data dir.
func cleanEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "ACTUM_TOKEN", "ACTUM_DATA_DIR", "ACTUM_MODEL", "ANTHROPIC_API_KEY":
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

func actum(t *testing.T, args ...string) (out, errOut string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = cleanEnv()
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return o.String(), e.String(), code
}

// TestExamplesCheckAndTest is design 8: each example passes check and test, with every outside call mocked.
func TestExamplesCheckAndTest(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("examples", "*.act"))
	want := []string{"codemode_script", "csv_clean", "daily_digest", "extract", "github", "guard", "mcp_proxy", "notes", "research_desk", "todo", "triage_agent", "webhook"}
	var got []string
	for _, f := range files {
		got = append(got, strings.TrimSuffix(filepath.Base(f), ".act"))
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("examples: want %v, found %v", want, got)
	}
	evals, _ := filepath.Glob(filepath.Join("evals", "expected", "*.act"))
	if len(evals) == 0 {
		t.Fatal("no eval programs in evals/expected")
	}
	files = append(files, evals...)
	passed := regexp.MustCompile(`(\d+) passed, 0 failed`)
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			if out, errOut, code := actum(t, "check", f); code != 0 {
				t.Fatalf("check exit %d\n%s%s", code, out, errOut)
			}
			out, errOut, code := actum(t, "test", f)
			m := passed.FindStringSubmatch(out)
			if code != 0 || m == nil || m[1] == "0" {
				t.Fatalf("test exit %d\n%s%s", code, out, errOut)
			}
		})
	}
}

func TestGuideWordLimit(t *testing.T) {
	if n := len(strings.Fields(guide.Short())); n > 1500 {
		t.Fatalf("guide.md has %d words, the limit is 1500", n)
	}
	if !strings.Contains(guide.Full(), "## 5. The language") || !strings.Contains(guide.Full(), "### 5.14 Code Mode") {
		t.Fatal("full.md is not a copy of spec section 5")
	}
}

func connectStdio(t *testing.T, file string) (*mcp.ClientSession, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.Command(bin, "serve", file)
	cmd.Env = cleanEnv("NOTION_KEY=unused")
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "acceptance", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, ctx
}

// TestNotesServesOverStdio is spec 8.2: tools with correct schemas, and a call that returns structured content.
func TestNotesServesOverStdio(t *testing.T) {
	cs, ctx := connectStdio(t, filepath.Join("examples", "notes.act"))
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool
	}
	add := byName["add_note"]
	if add == nil || byName["preview_note"] == nil {
		t.Fatalf("tools: %v", byName)
	}
	if !strings.Contains(add.Description, "Notion") {
		t.Fatalf("description: %q", add.Description)
	}
	in, _ := json.Marshal(add.InputSchema)
	for _, s := range []string{`"title"`, `"body"`, `"Note title"`} {
		if !strings.Contains(string(in), s) {
			t.Fatalf("inputSchema lacks %s: %s", s, in)
		}
	}
	var schema struct{ Required []string }
	if err := json.Unmarshal(in, &schema); err != nil {
		t.Fatal(err)
	}
	sort.Strings(schema.Required)
	if strings.Join(schema.Required, ",") != "body,title" {
		t.Fatalf("required: %v, want title and body", schema.Required)
	}
	if out, _ := json.Marshal(add.OutputSchema); !strings.Contains(string(out), `"id"`) {
		t.Fatalf("outputSchema: %s", out)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "preview_note", Arguments: map[string]any{"title": "Hi", "body": "there"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if m, _ := res.StructuredContent.(map[string]any); m["line"] != "Hi: there" {
		t.Fatalf("structured content: %+v", res.StructuredContent)
	}
}

// startHTTP runs `actum serve --http 127.0.0.1:0` and returns its base URL, read from the "listening" line on stderr.
func startHTTP(t *testing.T, file, data string, env ...string) string {
	t.Helper()
	cmd := exec.Command(bin, "serve", file, "--http", "127.0.0.1:0")
	cmd.Env = cleanEnv(append(env, "ACTUM_DATA_DIR="+data)...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	found := make(chan string, 1)
	exited := make(chan struct{}) // stderr closes when the child exits
	go func() {
		defer close(exited)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			var ev struct{ Event, Addr string }
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Event == "listening" {
				found <- ev.Addr
			}
		}
		io.Copy(io.Discard, stderr)
	}()
	select {
	case addr := <-found:
		return "http://" + addr
	case <-exited:
		t.Fatal("the server exited before it reported its address")
		return ""
	case <-time.After(30 * time.Second):
		t.Fatal("the server never reported its address")
		return ""
	}
}

func post(t *testing.T, url, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

const httpProg = `server "hooks" { description = "Hooks" }

secret HOOK_TOKEN

action "tick" {
  description = "Tick."
  output = int
  do { 1 }
}

action "hi" {
  description = "Say hi."
  input { who: str "Who" }
  output { msg: str }
  do { {msg: "hi {input.who}"} }
}

schedule "tick" { every = 1s, action = tick }
webhook "/hi" { token = HOOK_TOKEN, action = hi }
`

// TestHTTPAcceptance is spec 8.3: MCP over HTTP, a webhook and a schedule, against one real process.
func TestHTTPAcceptance(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	prog := filepath.Join(dir, "hooks.act")
	if err := os.WriteFile(prog, []byte(httpProg), 0o644); err != nil {
		t.Fatal(err)
	}
	base := startHTTP(t, prog, data, "HOOK_TOKEN=tok")

	if code, body := post(t, base+"/hooks/hi", "tok", `{"who":"x"}`); code != 200 || body != `{"msg":"hi x"}` {
		t.Fatalf("webhook: %d %s", code, body)
	}
	if code, _ := post(t, base+"/hooks/hi", "wrong", `{"who":"x"}`); code != 401 {
		t.Fatalf("a wrong token got %d, want 401", code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "acceptance", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 2 {
		t.Fatalf("tools over HTTP: %v %+v", err, tools)
	}

	deadline := time.Now().Add(15 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(data, "runs.jsonl"))
		if strings.Contains(string(b), `"ok":true`) && strings.Contains(string(b), `"action":"tick"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the 1 s schedule never wrote runs.jsonl: %q", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestWebhookExample serves the webhook example and calls it.
func TestWebhookExample(t *testing.T) {
	base := startHTTP(t, filepath.Join("examples", "webhook.act"), t.TempDir(), "ORDERS_TOKEN=tok")
	if code, body := post(t, base+"/hooks/orders", "tok", `{"id":"o1","total":12.5}`); code != 200 || !strings.Contains(body, `"count":1`) {
		t.Fatalf("webhook: %d %s", code, body)
	}
	if code, _ := post(t, base+"/hooks/orders", "", `{"id":"o2","total":1}`); code != 401 {
		t.Fatalf("no token got %d, want 401", code)
	}
	if code, _ := post(t, base+"/hooks/orders", "tok", `{"id":"o3"}`); code != 400 {
		t.Fatalf("a body missing a field got %d, want 400", code)
	}
}
