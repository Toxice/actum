package interp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/v1/program"
	"github.com/toxice/actum/internal/value"
)

// reqLog is a test server that records each request and answers with the next scripted status.
type reqLog struct {
	mu     sync.Mutex
	keys   []string // Idempotency-Key of each request
	method []string
	hdr    map[int]http.Header // extra response headers by request number (0-based)
	status []int               // status by request number; the last one repeats
}

func (l *reqLog) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		n := len(l.keys)
		l.keys = append(l.keys, r.Header.Get("Idempotency-Key"))
		l.method = append(l.method, r.Method)
		st := l.status[len(l.status)-1]
		if n < len(l.status) {
			st = l.status[n]
		}
		for k, v := range l.hdr[n] {
			w.Header()[k] = v
		}
		l.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(st)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (l *reqLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.keys)
}

// runRetry runs action t with sleeping and jitter replaced, and returns what it slept and logged.
func runRetry(t *testing.T, src string) (out string, err *errs.Error, slept []time.Duration, logs string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "t.act")
	if werr := os.WriteFile(path, []byte(src), 0o644); werr != nil {
		t.Fatal(werr)
	}
	p, el := program.Load(path)
	if len(el) > 0 {
		t.Fatalf("load: %v\n%s", el[0], src)
	}
	rt := New(p, host.NewReal(filepath.Join(dir, ".actum"), nil))
	var buf bytes.Buffer
	rt.Log = &buf
	rt.retrySleep = func(d time.Duration) { slept = append(slept, d) }
	rt.retryJitter = func() float64 { return 0.5 } // no jitter: factor 1
	v, err := rt.CallAction(context.Background(), "t", nil)
	if err == nil {
		b, _ := value.Marshal(v)
		out = string(b)
	}
	return out, err, slept, buf.String()
}

func TestRetrySameKey(t *testing.T) {
	l := &reqLog{status: []int{503, 503, 200}}
	srv := l.server(t)
	out, err, slept, logs := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 3 safe", fmt.Sprintf(`return http.post("%s/x", {a: 1})`, srv.URL)))
	if err != nil || out != `{"ok":true}` {
		t.Fatalf("out=%s err=%+v", out, err)
	}
	if l.count() != 3 {
		t.Fatalf("requests = %d, want 3", l.count())
	}
	if l.keys[0] == "" || l.keys[0] != l.keys[1] || l.keys[1] != l.keys[2] {
		t.Errorf("keys = %q, want one non-empty key reused", l.keys)
	}
	if len(slept) != 2 || slept[0] != 500*time.Millisecond || slept[1] != time.Second {
		t.Errorf("slept = %v, want [500ms 1s]", slept)
	}
	if !strings.Contains(logs, `{"event":"retry","call":"httpWrite","attempt":1,"error":"http_error"}`) ||
		!strings.Contains(logs, `"attempt":2`) {
		t.Errorf("log = %q", logs)
	}
}

func TestRetryKeepsUserKey(t *testing.T) {
	l := &reqLog{status: []int{503, 200}}
	srv := l.server(t)
	_, err, _, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2 safe", fmt.Sprintf(`return http.delete("%s/x", headers: {"idempotency-key": "mine"})`, srv.URL)))
	if err != nil || l.count() != 2 || l.keys[0] != "mine" || l.keys[1] != "mine" {
		t.Errorf("err=%+v keys=%q", err, l.keys)
	}
}

func TestRetryReadNeedsNoSafeAndNoKey(t *testing.T) {
	l := &reqLog{status: []int{500, 200}}
	srv := l.server(t)
	_, err, _, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2", fmt.Sprintf(`return http.get("%s/x")`, srv.URL)))
	if err != nil || l.count() != 2 || l.keys[0] != "" {
		t.Errorf("err=%+v keys=%q", err, l.keys)
	}
}

func TestRetryWholeRedirectChainIsOneAttempt(t *testing.T) {
	var hits []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		n := len(hits)
		mu.Unlock()
		switch {
		case r.URL.Path == "/start":
			http.Redirect(w, r, "/end", 307)
		case n < 4: // the first /end fails once
			http.Error(w, "busy", 503)
		default:
			fmt.Fprint(w, "done")
		}
	}))
	defer srv.Close()
	out, err, slept, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2 safe", fmt.Sprintf(`return http.post("%s/start", {a: 1})`, srv.URL)))
	if err != nil || out != `"done"` || len(slept) != 1 {
		t.Fatalf("out=%s err=%+v slept=%v hits=%v", out, err, slept, hits)
	}
	if strings.Join(hits, " ") != "/start /end /start /end" {
		t.Errorf("hits = %v: the retry must start again from the first URL", hits)
	}
}

func TestNoRetryOn400(t *testing.T) {
	l := &reqLog{status: []int{400}}
	srv := l.server(t)
	_, err, slept, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 3 safe", fmt.Sprintf(`return http.post("%s/x", {a: 1})`, srv.URL)))
	if err == nil || err.Status != 400 || l.count() != 1 || len(slept) != 0 {
		t.Errorf("err=%+v count=%d slept=%v", err, l.count(), slept)
	}
}

func TestUnsafeWriteNotRetried(t *testing.T) {
	l := &reqLog{status: []int{503}}
	srv := l.server(t)
	_, err, _, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 3", fmt.Sprintf(`return http.post("%s/x", {a: 1})`, srv.URL)))
	if err == nil || err.Status != 503 || l.count() != 1 || l.keys[0] != "" {
		t.Errorf("err=%+v count=%d keys=%q", err, l.count(), l.keys)
	}
}

func TestRetryGivesUpAfterMax(t *testing.T) {
	l := &reqLog{status: []int{503}}
	srv := l.server(t)
	_, err, _, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2", fmt.Sprintf(`return http.get("%s/x")`, srv.URL)))
	if err == nil || err.Status != 503 || l.count() != 3 {
		t.Errorf("err=%+v count=%d, want the 503 after 3 requests", err, l.count())
	}
}

func TestRetryAfter(t *testing.T) {
	l := &reqLog{status: []int{429, 200}, hdr: map[int]http.Header{0: {"Retry-After": {"2"}}}}
	srv := l.server(t)
	_, err, slept, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2", fmt.Sprintf(`return http.get("%s/x")`, srv.URL)))
	if err != nil || len(slept) != 1 || slept[0] != 2*time.Second {
		t.Errorf("err=%+v slept=%v, want [2s]", err, slept)
	}
}

func TestRetryRunNeedsSafe(t *testing.T) {
	// a missing program is not transient, so use a call timeout: transient, but only retried with safe
	body := `return run("go", ["version"], timeout: 1ms)`
	_, err, slept, _ := runRetry(t, act(`allow run "go"`+"\nretry 2", body))
	if err == nil || err.Code != "timeout" || len(slept) != 0 {
		t.Errorf("without safe: err=%+v slept=%v", err, slept)
	}
	_, err, slept, logs := runRetry(t, act(`allow run "go"`+"\nretry 2 safe", body))
	if err == nil || err.Code != "timeout" || len(slept) != 2 || !strings.Contains(logs, `"call":"runCall"`) {
		t.Errorf("with safe: err=%+v slept=%v logs=%q", err, slept, logs)
	}
}

func TestBackoffCap(t *testing.T) {
	var slept []time.Duration
	pol := retryPolicy{Max: 10, Sleep: func(d time.Duration) { slept = append(slept, d) }, Jitter: func() float64 { return 1 }} // +20%
	calls := 0
	err := withRetry(context.Background(), pol, httpRead, func(int) error {
		calls++
		e := errs.New("http_error", "busy", "wait")
		e.Retryable = true
		return e
	})
	if err == nil || calls != 11 || len(slept) != 10 {
		t.Fatalf("err=%v calls=%d slept=%d", err, calls, len(slept))
	}
	if slept[9] > 36*time.Second || slept[9] < 30*time.Second {
		t.Errorf("10th sleep = %v, want within 30s..36s", slept[9])
	}
	if slept[0] != 600*time.Millisecond {
		t.Errorf("first sleep = %v, want 0.5s +20%%", slept[0])
	}
}

func TestRetryStopsBeforeBackoffCrossesTimeout(t *testing.T) {
	l := &reqLog{status: []int{503}}
	srv := l.server(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "t.act")
	src := act(`allow net "127.0.0.1"`+"\nretry 9 safe\ntimeout 300ms", fmt.Sprintf(`return http.get("%s/x")`, srv.URL))
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, el := program.Load(path)
	if len(el) > 0 {
		t.Fatal(el[0])
	}
	rt := New(p, host.NewReal(filepath.Join(dir, ".actum"), nil)) // real sleeping: the first backoff is longer than the limit
	rt.Log = &bytes.Buffer{}
	start := time.Now()
	_, err := rt.CallAction(context.Background(), "t", nil)
	if err == nil || err.Code == "timeout" || !err.Retryable || !strings.Contains(err.Message, "503") { // the real, catchable cause
		t.Errorf("err = %+v, want the last 503 error, not the action's timeout", err)
	}
	if l.count() != 1 || time.Since(start) > 3*time.Second {
		t.Errorf("requests = %d after %v", l.count(), time.Since(start))
	}
}

func TestWithRetryStopsWhenCtxDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	pol := retryPolicy{Max: 5, Sleep: func(time.Duration) { cancel() }, Jitter: func() float64 { return 0.5 }}
	err := withRetry(ctx, pol, httpRead, func(int) error {
		calls++
		e := errs.New("timeout", "slow", "wait")
		return e
	})
	if calls != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("calls=%d err=%v", calls, err)
	}
}

func TestWithRetryPolicy(t *testing.T) {
	transient := func() error { e := errs.New("http_error", "x", "y"); e.Retryable = true; return e }
	cases := []struct {
		name string
		pol  retryPolicy
		kind callKind
		err  error
		want int // calls
	}{
		{"max 0", retryPolicy{Max: 0}, httpRead, transient(), 1},
		{"read unsafe", retryPolicy{Max: 1}, httpRead, transient(), 2},
		{"llm unsafe", retryPolicy{Max: 1}, llmCall, errs.New("timeout", "x", "y"), 2},
		{"write unsafe", retryPolicy{Max: 1}, httpWrite, transient(), 1},
		{"mcp unsafe", retryPolicy{Max: 1}, mcpCall, errs.New("mcp_transport", "x", "y"), 1},
		{"mcp safe", retryPolicy{Max: 1, Safe: true}, mcpCall, errs.New("mcp_transport", "x", "y"), 2},
		{"run safe", retryPolicy{Max: 1, Safe: true}, runCall, errs.New("timeout", "x", "y"), 2},
		{"llm 429", retryPolicy{Max: 1}, llmCall, &errs.Error{Code: "llm_error", Message: "x", Fix: "y", Status: 429}, 2},
		{"llm 529", retryPolicy{Max: 1}, llmCall, &errs.Error{Code: "llm_error", Message: "x", Fix: "y", Status: 529}, 2},
		{"llm 400", retryPolicy{Max: 1}, llmCall, &errs.Error{Code: "llm_error", Message: "x", Fix: "y", Status: 400}, 1},
		{"validation", retryPolicy{Max: 1, Safe: true}, runCall, errs.New("validation_error", "x", "y"), 1},
		{"run_failed", retryPolicy{Max: 1, Safe: true}, runCall, errs.New("run_failed", "x", "y"), 1},
	}
	for _, c := range cases {
		calls := 0
		c.pol.Sleep = func(time.Duration) {}
		c.pol.Jitter = func() float64 { return 0.5 }
		withRetry(context.Background(), c.pol, c.kind, func(int) error { calls++; return c.err })
		if calls != c.want {
			t.Errorf("%s: calls = %d, want %d", c.name, calls, c.want)
		}
	}
}

func TestRetryLogHasNoSecret(t *testing.T) {
	l := &reqLog{status: []int{503, 200}}
	srv := l.server(t)
	_, err, _, logs := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2", fmt.Sprintf(`return http.get("%s/x?token=abc")`, srv.URL)))
	if err != nil || strings.Contains(logs, "abc") || strings.Contains(logs, "127.0.0.1") {
		t.Errorf("err=%+v logs=%q: the log must hold the code only", err, logs)
	}
}

// ---- fix round 1 ----

func TestRetryAfterCapped(t *testing.T) {
	l := &reqLog{status: []int{429, 200}, hdr: map[int]http.Header{0: {"Retry-After": {"120"}}}}
	srv := l.server(t)
	_, err, slept, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2", fmt.Sprintf(`return http.get("%s/x")`, srv.URL)))
	if err != nil || len(slept) != 1 || slept[0] != 30*time.Second {
		t.Errorf("err=%+v slept=%v, want [30s]", err, slept)
	}
}

func TestRetryUnknownMethodIsAWrite(t *testing.T) {
	l := &reqLog{status: []int{503}}
	srv := l.server(t)
	call := fmt.Sprintf(`return http.request("PURGE", "%s/x")`, srv.URL)
	runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2", call))
	if l.count() != 1 {
		t.Errorf("without safe: requests = %d, want 1", l.count())
	}
	l.keys, l.method = nil, nil
	runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2 safe", call))
	if l.count() != 3 || l.keys[0] == "" || l.keys[0] != l.keys[2] {
		t.Errorf("with safe: requests = %d keys=%q, want 3 with one key", l.count(), l.keys)
	}
}

func TestRetryRawRequestStatus(t *testing.T) {
	l := &reqLog{status: []int{503, 503, 200}}
	srv := l.server(t)
	out, err, _, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 3", fmt.Sprintf(`return http.request("GET", "%s/x")`, srv.URL)))
	if err != nil || l.count() != 3 || !strings.Contains(out, `"status":200`) {
		t.Errorf("out=%s err=%+v requests=%d", out, err, l.count())
	}
	l2 := &reqLog{status: []int{503}}
	srv2 := l2.server(t)
	out, err, _, _ = runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 1", fmt.Sprintf(`return http.request("GET", "%s/x")`, srv2.URL)))
	if err != nil || l2.count() != 2 || !strings.Contains(out, `"status":503`) {
		t.Errorf("out=%s err=%+v requests=%d, want the last 503 record after 2 requests", out, err, l2.count())
	}
	l3 := &reqLog{status: []int{503}}
	srv3 := l3.server(t)
	_, err, _, _ = runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 3", fmt.Sprintf(`return http.request("POST", "%s/x", {a: 1})`, srv3.URL)))
	if err != nil || l3.count() != 1 {
		t.Errorf("unsafe raw POST: err=%+v requests=%d, want 1", err, l3.count())
	}
}

// runExitHost answers every run with one exit code.
type runExitHost struct {
	host.Host
	code  int
	calls int
}

func (h *runExitHost) Run(context.Context, host.RunRequest) (*host.RunResult, error) {
	h.calls++
	return &host.RunResult{Code: h.code, Err: []byte("boom")}, nil
}

func TestRetryRunExitCodes(t *testing.T) {
	for _, c := range []struct{ code, calls int }{{137, 3}, {1, 1}, {125, 1}, {126, 3}, {-1, 3}} {
		h := &runExitHost{Host: host.NewReal(t.TempDir(), nil), code: c.code}
		p, el := program.Load(writeAct(t, act(`allow run "tool"`+"\nretry 2 safe", `return run("tool")`)))
		if len(el) > 0 {
			t.Fatal(el[0])
		}
		rt := New(p, h)
		rt.Log = &bytes.Buffer{}
		rt.retrySleep = func(time.Duration) {}
		_, err := rt.CallAction(context.Background(), "t", nil)
		if err == nil || err.Code != "run_failed" || h.calls != c.calls {
			t.Errorf("exit %d: err=%+v calls=%d, want run_failed after %d", c.code, err, h.calls, c.calls)
		}
	}
}

func TestBackoffJitterAfterCap(t *testing.T) {
	for _, j := range []float64{0, 0.5, 1} {
		pol := retryPolicy{Jitter: func() float64 { return j }}
		d := pol.backoff(9)
		want := time.Duration(float64(30*time.Second) * (1 + 0.2*(2*j-1)))
		if d != want || d < 24*time.Second || d > 36*time.Second {
			t.Errorf("jitter %v: backoff(9) = %v, want %v", j, d, want)
		}
	}
	if pol := (retryPolicy{Jitter: func() float64 { return 0 }}); pol.backoff(100) != 24*time.Second {
		t.Errorf("backoff(100) = %v, want 24s and no overflow", pol.backoff(100))
	}
}

func TestRetryKeysDifferPerCall(t *testing.T) {
	l := &reqLog{status: []int{503, 200, 503, 200}}
	srv := l.server(t)
	_, err, _, _ := runRetry(t, act(`allow net "127.0.0.1"`+"\nretry 2 safe", fmt.Sprintf(`
http.post("%[1]s/a", {a: 1})
return http.post("%[1]s/b", {b: 2})`, srv.URL)))
	if err != nil || l.count() != 4 {
		t.Fatalf("err=%+v requests=%d", err, l.count())
	}
	if l.keys[0] == "" || l.keys[0] != l.keys[1] || l.keys[2] != l.keys[3] || l.keys[0] == l.keys[2] {
		t.Errorf("keys = %q, want two different keys, each reused by its own retry", l.keys)
	}
}
