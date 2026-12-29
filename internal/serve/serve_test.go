package serve

import (
	"context"
	"encoding/json"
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
	"github.com/robfig/cron/v3"
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/check"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
)

// fakeHost answers every HTTP call with a body that holds the API_TOKEN value, and reads env from a map.
type fakeHost struct {
	host.Host
	env     map[string]string
	entered chan struct{} // when set, an HTTP call signals here and then waits for release
	release chan struct{}
}

func (h *fakeHost) HTTP(_ context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	if h.release != nil {
		select {
		case h.entered <- struct{}{}:
		default:
		}
		<-h.release
	}
	return &host.HTTPResponse{Status: 200, Body: []byte(`{"tok":"api-s3cr3t"}`), ContentType: "application/json"}, nil
}
func (h *fakeHost) Getenv(n string) (string, bool) { v, ok := h.env[n]; return v, ok }

const prog = `server "hooks" { description = "Hooks" }

secret HOOK_TOKEN
secret API_TOKEN

action "echo" {
  description = "Echo."
  input { msg: str "Message" }
  output { msg: str }
  do { {msg: input.msg} }
}

action "ping" {
  description = "Ping."
  output = int
  do { 1 }
}

action "leak" {
  description = "Returns a secret."
  output = str
  do { GET("https://api.test/x").get("tok") }
}

action "nonet" {
  description = "No permission."
  output = any
  allow { net = ["other.test"] }
  do { "https://api.test/x".then(GET(_)) }
}

action "boom" {
  description = "Fails."
  output = any
  do { FAIL("boom", "it failed") }
}

webhook "/echo" { token = HOOK_TOKEN, action = echo }
webhook "/leak" { token = HOOK_TOKEN, action = leak }
webhook "/nonet" { token = HOOK_TOKEN, action = nonet }
webhook "/boom" { token = HOOK_TOKEN, action = boom }
webhook "/ping" { token = HOOK_TOKEN, action = ping }
`

func newRT(t *testing.T, src string, env map[string]string) *interp.Runtime {
	t.Helper()
	if env == nil {
		env = map[string]string{"HOOK_TOKEN": "hook-secret", "API_TOKEN": "api-s3cr3t"}
	}
	return newRTHost(t, src, &fakeHost{env: env})
}

func newRTHost(t *testing.T, src string, h *fakeHost) *interp.Runtime {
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
	rt := interp.New(p, h)
	t.Cleanup(func() { rt.Close() })
	return rt
}

func newServer(t *testing.T, rt *interp.Runtime, addr string) *httptest.Server {
	t.Helper()
	h, _, e := build(context.Background(), rt, addr, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func do(t *testing.T, method, url, body string, hdr map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

var good = map[string]string{"Authorization": "Bearer hook-secret"}

func TestHealthz(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	if code, body := do(t, "GET", ts.URL+"/healthz", "", nil); code != 200 || body != `{"ok":true}` {
		t.Fatalf("%d %s", code, body)
	}
}

func TestWebhookOK(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	code, body := do(t, "POST", ts.URL+"/hooks/echo", `{"msg":"שלום"}`, good)
	if code != 200 || body != `{"msg":"שלום"}` {
		t.Fatalf("%d %s", code, body)
	}
	if code, body = do(t, "POST", ts.URL+"/hooks/ping", "", good); code != 200 || body != "1" { // empty body = {}
		t.Fatalf("empty body: %d %s", code, body)
	}
	if code, _ = do(t, "POST", ts.URL+"/hooks/echo?token=hook-secret", `{"msg":"x"}`, nil); code != 200 { // ?token= works
		t.Fatalf("query token: %d", code)
	}
}

func TestWebhookBadToken(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	for _, h := range []map[string]string{nil, {"Authorization": "Bearer nope"}, {"Authorization": "Bearer "}} {
		if code, body := do(t, "POST", ts.URL+"/hooks/ping", "", h); code != 401 || !strings.Contains(body, `"unauthorized"`) || strings.Contains(body, "hook-secret") {
			t.Fatalf("%v: %d %s", h, code, body)
		}
	}
}

func TestWebhookBadBody(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	for _, body := range []string{`{not json`, `[1,2]`, `"str"`, `{"msg":"a"} {"x":1}`, `{"msg":"a"} }`, `{"msg":"a"} ]`, `{}`, `{"msg":5}`} {
		code, out := do(t, "POST", ts.URL+"/hooks/echo", body, good)
		if code != 400 || !strings.Contains(out, `"validation_error"`) || !strings.Contains(out, `"fix"`) {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
}

func TestWebhookRoutes(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	if code, _ := do(t, "GET", ts.URL+"/hooks/echo", "", good); code != 405 {
		t.Errorf("GET: %d", code)
	}
	if code, _ := do(t, "POST", ts.URL+"/hooks/unknown", "", good); code != 404 {
		t.Errorf("unknown: %d", code)
	}
}

func TestBearerSchemeIsCaseInsensitive(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	for _, h := range []string{"bearer hook-secret", "BEARER hook-secret"} {
		if code, body := do(t, "POST", ts.URL+"/hooks/ping", "", map[string]string{"Authorization": h}); code != 200 {
			t.Errorf("%q: %d %s", h, code, body)
		}
	}
}

func TestWebhookBodyTooLarge(t *testing.T) {
	rt := newRT(t, prog, nil)
	rec := httptest.NewRecorder()
	big := `{"msg":"` + strings.Repeat("a", maxBody+1) + `"}`
	req := httptest.NewRequest("POST", "/hooks/echo", strings.NewReader(big))
	req.Header.Set("Authorization", "Bearer hook-secret")
	hooks(newCalls(rt), rt.Prog.Webhooks).ServeHTTP(rec, req)
	if rec.Code != 413 || !strings.Contains(rec.Body.String(), `"too_large"`) || !strings.Contains(rec.Body.String(), `"fix"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestWebhookErrorStatuses(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	if code, body := do(t, "POST", ts.URL+"/hooks/nonet", "", good); code != 403 || !strings.Contains(body, "permission_denied") {
		t.Errorf("permission: %d %s", code, body)
	}
	if code, body := do(t, "POST", ts.URL+"/hooks/boom", "", good); code != 500 || !strings.Contains(body, `"boom"`) {
		t.Errorf("other: %d %s", code, body)
	}
}

func TestWebhookScrubsResult(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	code, body := do(t, "POST", ts.URL+"/hooks/leak", "", good)
	if code != 200 || strings.Contains(body, "api-s3cr3t") || !strings.Contains(body, "***") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestWebhookScrubFallsBackToJSONString(t *testing.T) {
	// the secret "1" turns the JSON number 1 into ***, which is not JSON
	rt := newRT(t, prog, map[string]string{"HOOK_TOKEN": "hook-secret", "API_TOKEN": "1"})
	ts := newServer(t, rt, ":0")
	code, body := do(t, "POST", ts.URL+"/hooks/ping", "", good)
	var s string
	if code != 200 || json.Unmarshal([]byte(body), &s) != nil || s != "***" {
		t.Fatalf("%d %s", code, body)
	}
}

func TestMissingWebhookSecretStopsStartup(t *testing.T) {
	rt := newRT(t, prog, map[string]string{"API_TOKEN": "x"})
	_, _, e := build(context.Background(), rt, ":0", t.TempDir())
	if e == nil || e.Code != "missing_secret" || e.Fix == "" || !strings.Contains(e.Message, "HOOK_TOKEN") {
		t.Fatalf("%v", e)
	}
}

// mcpClient connects the go-sdk client over streamable HTTP, with the given Authorization header.
func mcpClient(t *testing.T, url, auth string) (*mcp.ClientSession, error) {
	t.Helper()
	hc := &http.Client{Transport: headerTransport{auth}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url + "/mcp", HTTPClient: hc}, nil)
}

type headerTransport struct{ auth string }

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if h.auth != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", h.auth)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestMCPOverHTTPRoundTrip(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), "127.0.0.1:0")
	cs, err := mcpClient(t, ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 5 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"msg": "hi"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if m, _ := res.StructuredContent.(map[string]any); m["msg"] != "hi" {
		t.Fatalf("result: %+v", res.StructuredContent)
	}
}

func TestHTTPMCPRequiresTokenOffLocalhost(t *testing.T) {
	rt := newRT(t, prog, nil)
	err := Run(context.Background(), rt, "0.0.0.0:0", t.TempDir())
	if e, ok := err.(*errs.Error); !ok || e.Code != "missing_secret" || !strings.Contains(e.Fix, "OSTIO_TOKEN") {
		t.Fatalf("want missing_secret, got %v", err)
	}

	env := map[string]string{"HOOK_TOKEN": "hook-secret", "API_TOKEN": "api-s3cr3t", "OSTIO_TOKEN": "srv-token"}
	ts := newServer(t, newRT(t, prog, env), "0.0.0.0:0")
	if code, body := do(t, "POST", ts.URL+"/mcp", "{}", nil); code != 401 || strings.Contains(body, "srv-token") {
		t.Fatalf("no header: %d %s", code, body)
	}
	if code, _ := do(t, "POST", ts.URL+"/mcp?token=srv-token", "{}", nil); code != 401 {
		t.Fatalf("?token= must not open /mcp: %d", code)
	}
	if code, _ := do(t, "GET", ts.URL+"/healthz", "", nil); code != 200 { // healthz stays open
		t.Fatalf("healthz: %d", code)
	}
	if _, err := mcpClient(t, ts.URL, "Bearer wrong"); err == nil {
		t.Fatal("a wrong token must not connect")
	}
	cs, err := mcpClient(t, ts.URL, "Bearer srv-token")
	if err != nil {
		t.Fatal(err)
	}
	cs.Close()
}

func TestLocalTokenStillRequiredWhenSet(t *testing.T) {
	env := map[string]string{"HOOK_TOKEN": "hook-secret", "API_TOKEN": "x", "OSTIO_TOKEN": "srv-token"}
	ts := newServer(t, newRT(t, prog, env), "127.0.0.1:0")
	if code, _ := do(t, "POST", ts.URL+"/mcp", "{}", nil); code != 401 {
		t.Fatalf("%d", code)
	}
}

func TestBadAddress(t *testing.T) {
	if _, _, e := build(context.Background(), newRT(t, prog, nil), "8080", t.TempDir()); e == nil || e.Code != "bad_address" {
		t.Fatalf("%v", e)
	}
}

func TestScheduleParse(t *testing.T) {
	for _, c := range []struct {
		s    ast.Schedule
		want string
	}{
		{ast.Schedule{Every: 5 * time.Minute}, "@every 5m0s"},
		{ast.Schedule{Every: 500 * time.Millisecond}, "@every 1s"}, // under a second rounds up to a second
		{ast.Schedule{At: "09:00 Asia/Jerusalem"}, "CRON_TZ=Asia/Jerusalem 0 9 * * *"},
		{ast.Schedule{At: "7:05 UTC"}, "CRON_TZ=UTC 5 7 * * *"},
		{ast.Schedule{Cron: "0 9 * * 1"}, "0 9 * * 1"},
		{ast.Schedule{Cron: "TZ=Asia/Jerusalem 0 9 * * 1"}, "CRON_TZ=Asia/Jerusalem 0 9 * * 1"},
	} {
		got, e := program.CronSpec(&c.s)
		if e != nil || got != c.want {
			t.Errorf("%+v: got %q %v, want %q", c.s, got, e, c.want)
		}
	}
	sch, err := cron.ParseStandard("@every 1s")
	if now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); err != nil || sch.Next(now).Sub(now) != time.Second {
		t.Errorf("the rounded schedule must tick every second: %v", err)
	}
	for _, s := range []ast.Schedule{{At: "25:00 UTC"}, {At: "09:00 Mars/Base"}, {At: "tomorrow"}, {Cron: "0 9 *"}, {Cron: "61 9 * * *"}} {
		_, _, e := build(context.Background(), schedRT(t, s), ":0", t.TempDir())
		if e == nil || e.Code != "bad_schedule" || e.Fix == "" {
			t.Errorf("%+v: %v", s, e)
		}
	}
}

// schedRT is a runtime whose program carries sc as its only schedule.
func schedRT(t *testing.T, sc ast.Schedule) *interp.Runtime {
	rt := newRT(t, tickProg, nil)
	sc.Action = rt.Prog.Schedules[0].Action
	rt.Prog.Schedules = []*ast.Schedule{&sc}
	return rt
}

const tickProg = `server "s" { description = "S" }

secret API_TOKEN

action "tick" {
  description = "Tick."
  output = int
  do { 1 }
}

action "bad" {
  description = "Fails with a secret in the message."
  output = any
  do { GET("https://api.test/x").then(FAIL("bad", "token {_.tok}")) }
}

schedule "1s" { every = 1s, action = tick }
`

func readRuns(t *testing.T, dir string) []map[string]any {
	b, err := os.ReadFile(filepath.Join(dir, "runs.jsonl"))
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad line %q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

func TestScheduleRunsAndLogs(t *testing.T) {
	rt := newRT(t, tickProg, nil)
	dir := filepath.Join(t.TempDir(), "missing", "data") // the data folder is created on demand
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, sc, e := build(ctx, rt, ":0", dir)
	if e != nil {
		t.Fatal(e)
	}
	sc.start()
	deadline := time.Now().Add(4 * time.Second)
	for len(readRuns(t, dir)) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	sc.stop()
	runs := readRuns(t, dir)
	if len(runs) == 0 {
		t.Fatal("the schedule never ran")
	}
	r := runs[0]
	if r["ok"] != true || r["schedule"] != "1s" || r["action"] != "tick" || r["start"] == nil || r["end"] == nil || r["error"] != nil {
		t.Fatalf("record: %v", r)
	}
}

func TestScheduleFailureIsLoggedScrubbed(t *testing.T) {
	rt := newRT(t, tickProg, nil)
	dir := t.TempDir()
	sc := newScheduler(rt, dir)
	sc.job(context.Background(), &ast.Schedule{Name: "1s", Action: "tick"})() // tick: ok
	sc.job(context.Background(), &ast.Schedule{Name: "1s", Action: "bad"})()
	runs := readRuns(t, dir)
	if len(runs) != 2 || runs[0]["ok"] != true || runs[1]["ok"] != false {
		t.Fatalf("runs: %v", runs)
	}
	b, _ := json.Marshal(runs[1]["error"])
	if strings.Contains(string(b), "api-s3cr3t") || !strings.Contains(string(b), `"bad"`) {
		t.Fatalf("error: %s", b)
	}
}

type syncBuf struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.Write(p)
}
func (b *syncBuf) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.sb.String() }

func TestScheduleSkipOverlap(t *testing.T) {
	rt := newRT(t, tickProg, nil)
	dir := t.TempDir()
	sc := newScheduler(rt, dir)
	var log syncBuf
	sc.log = &log
	entered, release := make(chan struct{}, 2), make(chan struct{})
	sc.eval = func(context.Context, *ast.Schedule) (any, *errs.Error) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-time.After(3 * time.Second): // a broken skip must fail the test, not hang it
		}
		return nil, nil
	}
	job := sc.job(context.Background(), rt.Prog.Schedules[0])
	done := make(chan struct{})
	go func() { job(); close(done) }()
	<-entered
	job() // the first run is still going: this one must return at once, without calling eval
	if !strings.Contains(log.String(), `"event":"schedule_skipped"`) {
		t.Fatalf("log: %q", log.String())
	}
	close(release)
	<-done
	job() // after the first finished, a new run starts again
	if runs := readRuns(t, dir); len(runs) != 2 {
		t.Fatalf("want 2 recorded runs (the skipped one is not recorded), got %v", runs)
	}
}

func TestRunStampsRunsInUTC(t *testing.T) {
	rt := newRT(t, tickProg, nil)
	dir := t.TempDir()
	sc := newScheduler(rt, dir)
	zone := time.FixedZone("X", 2*3600)
	clock := time.Date(2026, 1, 2, 3, 4, 5, 0, zone)
	sc.now = func() time.Time { c := clock; clock = clock.Add(7 * time.Second); return c }
	sc.job(context.Background(), rt.Prog.Schedules[0])()
	runs := readRuns(t, dir)
	if len(runs) != 1 || runs[0]["start"] != "2026-01-02T01:04:05Z" || runs[0]["end"] != "2026-01-02T01:04:12Z" {
		t.Fatalf("runs: %v", runs)
	}
}

func TestRunsLogFailureNamesTheCause(t *testing.T) {
	rt := newRT(t, tickProg, nil)
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sc := newScheduler(rt, filepath.Join(file, "sub")) // a data folder below a plain file cannot be created
	var log syncBuf
	sc.log = &log
	sc.job(context.Background(), rt.Prog.Schedules[0])()
	var m map[string]any
	if err := json.Unmarshal([]byte(log.String()), &m); err != nil || m["event"] != "runs_log_failed" || m["error"] == "" || m["error"] == nil {
		t.Fatalf("log: %q %v", log.String(), err)
	}
}

func TestIsLocal(t *testing.T) {
	for addr, want := range map[string]bool{":8080": true, "localhost:1": true, "LocalHost:1": true, "127.0.0.1:1": true, "127.0.0.2:1": true, "[::1]:1": true, "0.0.0.0:1": false, "10.0.0.5:1": false, "example.com:1": false, "[::]:1": false} {
		if got, e := isLocal(addr); e != nil || got != want {
			t.Errorf("%s: got %v %v, want %v", addr, got, e, want)
		}
	}
}

// waitFor polls until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; !cond(); i++ {
		if i > 200 {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRunWithEmptyHostListensOnLoopbackOnly(t *testing.T) {
	rt := newRT(t, tickProg, nil)
	var log syncBuf
	rt.Log = &log
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	go func() { res <- Run(ctx, rt, ":0", t.TempDir()) }()
	waitFor(t, "the listening line", func() bool { return strings.Contains(log.String(), `"event":"listening"`) })
	cancel()
	if err := <-res; err != nil {
		t.Fatal(err)
	}
	var m struct{ Addr string }
	if err := json.Unmarshal([]byte(strings.SplitN(log.String(), "\n", 2)[0]), &m); err != nil || !strings.HasPrefix(m.Addr, "127.0.0.1:") {
		t.Fatalf("listening line %q: %v", log.String(), err)
	}
}

const slowProg = `server "s" { description = "S" }

action "slow" {
  description = "Waits on the host."
  output = any
  do { GET("https://api.test/x") }
}

schedule "slow" { every = 1s, action = slow }
`

// Run must return only after a running schedule has finished (spec ruling: stop cron, wait for jobs).
func TestRunWaitsForRunningJob(t *testing.T) {
	h := &fakeHost{env: map[string]string{}, entered: make(chan struct{}, 4), release: make(chan struct{})}
	rt := newRTHost(t, slowProg, h)
	var log syncBuf
	rt.Log = &log
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	go func() { res <- Run(ctx, rt, "127.0.0.1:0", t.TempDir()) }()
	waitFor(t, "the listening line", func() bool { return strings.Contains(log.String(), `"event":"listening"`) })
	select {
	case <-h.entered: // the job is now inside the host call
	case <-time.After(5 * time.Second):
		t.Fatal("the schedule never started")
	}
	cancel()
	select {
	case err := <-res:
		t.Fatalf("Run returned while a job was still running: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	close(h.release)
	select {
	case err := <-res:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop after the job finished")
	}
}

func TestWebhookIgnoresExtraBodyFields(t *testing.T) {
	ts := newServer(t, newRT(t, prog, nil), ":0")
	body := `{"msg":"hi","action":"opened","repository":{"id":1,"name":"x"},"sender":null,"n":[1,2]}`
	if code, out := do(t, "POST", ts.URL+"/hooks/echo", body, good); code != 200 || out != `{"msg":"hi"}` {
		t.Fatalf("extra fields: %d %s", code, out)
	}
	if code, out := do(t, "POST", ts.URL+"/hooks/echo", `{"action":"opened","repository":{}}`, good); code != 400 || !strings.Contains(out, `"validation_error"`) {
		t.Fatalf("missing param stays a 400: %d %s", code, out)
	}
	if code, out := do(t, "POST", ts.URL+"/hooks/ping", `{"action":"opened"}`, good); code != 200 || out != "1" {
		t.Fatalf("no params: %d %s", code, out)
	}
}

// A schedule's with is the action's input, and runs.jsonl records the block's name.
func TestScheduleWithReachesTheAction(t *testing.T) {
	rt := newRT(t, `action "note" {
  description = "Fails with its input, so the run record shows it."
  input { note: str "Text" }
  output = any
  do { FAIL("got", input.note) }
}
schedule "daily_note" { every = 1s, action = note, with = {note: "daily"} }
`, nil)
	dir := t.TempDir()
	sc := newScheduler(rt, dir)
	sc.job(context.Background(), rt.Prog.Schedules[0])()
	runs := readRuns(t, dir)
	b, _ := json.Marshal(runs)
	if len(runs) != 1 || runs[0]["schedule"] != "daily_note" || runs[0]["action"] != "note" || !strings.Contains(string(b), `"message":"daily"`) {
		t.Fatalf("runs: %s", b)
	}
}

func TestEveryKindOfScheduleStarts(t *testing.T) {
	rt := newRT(t, `action "tick" {
  description = "Tick."
  output = int
  do { 1 }
}
schedule "a" { at = "09:00 Asia/Jerusalem", action = tick }
schedule "b" { cron = "0 9 * * 1", action = tick }
schedule "c" { cron = "TZ=Asia/Jerusalem 0 9 * * 1", action = tick }
`, nil)
	_, sc, e := build(context.Background(), rt, ":0", t.TempDir())
	if e != nil || len(sc.cron.Entries()) != 3 {
		t.Fatalf("%v", e)
	}
}

func TestMissingSettingStopsStartup(t *testing.T) {
	err := Run(context.Background(), newRT(t, "setting SKU\n", nil), "127.0.0.1:0", t.TempDir())
	if e, ok := err.(*errs.Error); !ok || e.Code != "missing_setting" || !strings.Contains(e.Message, "SKU") {
		t.Fatalf("want missing_setting, got %v", err)
	}
}
