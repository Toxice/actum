package interp

import (
	"bytes"
	"context"
	"encoding/base64"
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

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
)

// realRT runs src against the real host; the .env values are dotenv.
func realRT(t *testing.T, src string, dotenv map[string]string) *Runtime {
	t.Helper()
	p := load(t, src)
	rt := New(p, host.NewReal(filepath.Join(p.Dir, ".ostio"), dotenv))
	rt.Log = &bytes.Buffer{}
	t.Cleanup(func() { rt.Close() })
	return rt
}

// callErr runs action t and gives the error, which must carry a fix.
func callErr(t *testing.T, rt *Runtime) *errs.Error {
	t.Helper()
	v, err := rt.Call(context.Background(), "t", nil)
	if err == nil {
		t.Fatalf("want an error, got %v", v)
	}
	if err.Fix == "" {
		t.Errorf("error %s has an empty fix", err.Code)
	}
	return err
}

func jsonServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		port := strings.Split(r.Host, ":")[1]
		switch r.URL.Path {
		case "/echo", "/base/echo":
			body := new(bytes.Buffer)
			body.ReadFrom(r.Body)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"method":%q,"path":%q,"ct":%q,"q":%q,"auth":%q,"key":%q,"plain":%q,"body":%q}`, r.Method, r.URL.Path,
				r.Header.Get("Content-Type"), r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.Header.Get("X-Plain"), body.String())
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "שלום hello")
		case "/missing":
			http.Error(w, "no such thing", 404)
		case "/auth":
			http.Error(w, "denied, you sent "+r.Header.Get("Authorization"), 401)
		case "/long":
			http.Error(w, strings.Repeat("x", 2040)+r.Header.Get("Authorization"), 400) // the secret straddles the cut
		case "/redir":
			http.Redirect(w, r, "http://localhost:"+port+"/text", 302)
		case "/redirecho":
			http.Redirect(w, r, "http://localhost:"+port+"/echo", 302)
		case "/slow":
			time.Sleep(300 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// web is an action t over chain, with $U replaced by the server URL.
func web(srv *httptest.Server, attrs, chain string) string {
	return "secret KEY\nsecret PW\naction \"t\" {\n description = \"d\"\n output = any\n " + attrs + "\n do {\n " +
		strings.ReplaceAll(chain, "$U", srv.URL) + "\n }\n}\n"
}

const (
	keyValue = "key-value-1"
	pwValue  = "pass-value-2"
)

var keys = map[string]string{"KEY": keyValue, "PW": pwValue}

func TestHTTPJSONRoundTrip(t *testing.T) {
	srv := jsonServer(t)
	rt := realRT(t, web(srv, "", `[
   POST("$U/echo", {n: 1, name: "x"}).query({page: 2, skip: null}).pick("method", "ct", "q", "body"),
   PUT("$U/echo", "plain text").pick("ct", "body"),
   PATCH("$U/echo", [1]).pick("method", "body"),
   DELETE("$U/echo").get("method"),
   OPTIONS("$U/echo").get("method"),
   HEAD("$U/text"),
   GET("$U/text")
 ]`), keys)
	want := `[{"method":"POST","ct":"application/json","q":"page=2","body":"{\"n\":1,\"name\":\"x\"}"},` +
		`{"ct":"text/plain; charset=utf-8","body":"plain text"},{"method":"PATCH","body":"[1]"},"DELETE","OPTIONS","","שלום hello"]`
	if got := call(t, rt, "t", ""); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestHTTPRawRecord(t *testing.T) {
	srv := jsonServer(t)
	rt := realRT(t, web(srv, "", `GET("$U/missing").raw().then([_.status, _.body])`), nil)
	if got := call(t, rt, "t", ""); got != `[404,"no such thing\n"]` {
		t.Errorf("got %s", got)
	}
}

func TestHTTPNon2xx(t *testing.T) {
	srv := jsonServer(t)
	err := callErr(t, realRT(t, web(srv, "", `GET("$U/missing")`), nil))
	if err.Code != "http_error" || err.Status != 404 || !strings.Contains(err.Message, "no such thing") || err.Where == "" {
		t.Fatalf("err = %+v", err)
	}
}

func TestHTTPPermissionDenied(t *testing.T) {
	srv := jsonServer(t)
	for _, allow := range []string{"", `allow { net = ["example.com"] }`} {
		err := callErr(t, realRT(t, web(srv, allow, `"$U/text".as(u).then(GET(u))`), nil))
		if err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow { net = ["127.0.0.1"] }`) {
			t.Errorf("allow %q: err = %+v", allow, err)
		}
	}
}

func TestHTTPRedirectChecksPermission(t *testing.T) {
	srv := jsonServer(t)
	err := callErr(t, realRT(t, web(srv, "", `GET("$U/redir")`), nil))
	if err.Code != "permission_denied" || !strings.Contains(err.Fix, `net = ["localhost"]`) {
		t.Fatalf("err = %+v", err)
	}
	rt := realRT(t, web(srv, `allow { net = ["localhost"] }`, `GET("$U/redir")`), nil)
	if got := call(t, rt, "t", ""); got != `"שלום hello"` {
		t.Errorf("allowed redirect: %s", got)
	}
}

func TestAPIBlock(t *testing.T) {
	srv := jsonServer(t)
	api := fmt.Sprintf("setting TAG = \"v1\"\napi \"gh\" { base = \"%s/base/\", auth = KEY, headers = {\"X-Plain\": TAG, \"X-Api-Key\": \"block\"}, timeout = 15s }\n", srv.URL)
	rt := realRT(t, api+web(srv, "", `[
   GET(gh, "/echo").then([_.path, _.auth.starts_with("Bearer "), _.plain, _.key]),
   GET(gh, "/echo").auth(basic("bob", PW)).header("x-api-key", "mine").then([_.auth.starts_with("Basic "), _.plain, _.key]),
   GET(gh, "/echo").header("X-Plain", "own").then([_.plain, _.key]),
   POST(gh, "/echo", {a: 1}).get("body")
 ]`), keys)
	want := `[["/base/echo",true,"v1","block"],[true,"v1","mine"],["own","block"],"{\"a\":1}"]`
	if got := call(t, rt, "t", ""); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// the block's timeout is used when the step has none
	slow := fmt.Sprintf("api \"s\" { base = %q, timeout = 50ms }\n", srv.URL)
	if err := callErr(t, realRT(t, slow+web(srv, "", `GET(s, "/slow")`), nil)); err.Code != "timeout" {
		t.Errorf("api timeout: %+v", err)
	}
	// and the step's own wins
	if got := call(t, realRT(t, slow+web(srv, "", `GET(s, "/slow").timeout(5s)`), nil), "t", ""); got != `""` {
		t.Errorf("step timeout: %s", got)
	}
}

func TestAPIPathIsRefused(t *testing.T) {
	l := &reqLog{status: []int{200}}
	srv := l.server(t)
	for _, path := range []string{"x", "", "//evil.com/x", "https://evil.com", "/a?u=http://evil.com"} {
		src := fmt.Sprintf("api \"a\" { base = %q }\n", srv.URL) + web(srv, "", fmt.Sprintf(`%q.as(p).then(GET(a, p))`, path))
		if err := callErr(t, realRT(t, src, nil)); err.Code != "permission_denied" {
			t.Errorf("%q: %+v", path, err)
		}
	}
	if l.count() != 0 {
		t.Errorf("%d requests were sent", l.count())
	}
}

func TestAuthBearer(t *testing.T) {
	srv := jsonServer(t)
	err := callErr(t, realRT(t, web(srv, "", `GET("$U/auth").auth(KEY)`), keys))
	if err.Code != "http_error" || err.Status != 401 {
		t.Fatalf("server did not see the bearer token: %+v", err)
	}
	if all := err.Message + err.Fix + err.Where; strings.Contains(all, keyValue) || !strings.Contains(err.Message, "***") {
		t.Errorf("secret leaked or not scrubbed: %q", all)
	}
	// the same error caught inside the action is scrubbed too
	got := call(t, realRT(t, web(srv, "", `GET("$U/auth").auth(KEY).catch(_.message)`), keys), "t", "")
	if strings.Contains(got, keyValue) || !strings.Contains(got, "***") {
		t.Errorf("caught message: %s", got)
	}
	// a secret that the message cut would split must not show in part
	err = callErr(t, realRT(t, web(srv, "", `GET("$U/long").auth(KEY)`), keys))
	if strings.Contains(err.Message, keyValue[:3]) {
		t.Errorf("part of a secret: %s", err.Message[len(err.Message)-60:])
	}
}

func TestAuthBasic(t *testing.T) {
	srv := jsonServer(t)
	err := callErr(t, realRT(t, web(srv, "", `GET("$U/auth").auth(basic("bob", PW))`), keys))
	if err.Status != 401 || !strings.Contains(err.Message, "Basic ***") {
		t.Fatalf("err = %+v", err)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("bob:" + pwValue))
	if all := err.Message + err.Fix + err.Where; strings.Contains(all, b64) || strings.Contains(all, pwValue) {
		t.Errorf("basic-auth credential leaked: %q", all)
	}
}

func TestMissingSecret(t *testing.T) {
	t.Setenv("KEY", "")
	os.Unsetenv("KEY")
	err := callErr(t, realRT(t, web(jsonServer(t), "", `GET("$U/text").auth(KEY)`), nil))
	if err.Code != "missing_secret" || !strings.Contains(err.Fix, "KEY") || !strings.Contains(err.Fix, ".env next to t.act") {
		t.Fatalf("err = %+v", err)
	}
}

func TestSecretFromEnvBeatsDotEnv(t *testing.T) {
	t.Setenv("KEY", "from-env")
	rt := realRT(t, "secret KEY\n"+one("then(1)"), map[string]string{"KEY": "from-dotenv"})
	if rt.Secrets["KEY"] != "from-env" {
		t.Errorf("secrets = %v", rt.Secrets)
	}
}

func TestQuerySecretLeak(t *testing.T) {
	err := callErr(t, realRT(t, web(jsonServer(t), "", `GET("$U/echo").query({k: KEY})`), keys))
	if err.Code != "secret_leak" || strings.Contains(err.Message, keyValue) {
		t.Fatalf("err = %+v", err)
	}
}

func TestRedirectDropsSecretHeaders(t *testing.T) {
	srv := jsonServer(t)
	get := func(path, opts string) string {
		rt := realRT(t, web(srv, `allow { net = ["localhost"] }`, `GET("$U`+path+`")`+opts+`.then([_.key == "", _.auth == ""])`), keys)
		return call(t, rt, "t", "")
	}
	for opts, control := range map[string]string{`.header("X-Api-Key", KEY)`: "[false,true]", `.auth(KEY)`: "[true,false]"} {
		if got := get("/echo", opts); got != control {
			t.Fatalf("control %s: %s", opts, got)
		}
		if got := get("/redirecho", opts); got != "[true,true]" {
			t.Errorf("%s: a secret followed a cross-host redirect: %s", opts, got)
		}
	}
}

// redirHost answers the first request with a redirect to loc, and records every request.
type redirHost struct {
	fakeHost
	loc  string
	reqs []host.HTTPRequest
}

func (h *redirHost) HTTP(_ context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	h.reqs = append(h.reqs, r)
	if len(h.reqs) == 1 {
		return &host.HTTPResponse{Status: 302, Headers: map[string]string{"location": h.loc}}, nil
	}
	return &host.HTTPResponse{Status: 200, ContentType: "text/plain", Body: []byte("ok")}, nil
}

func TestRedirectDowngradeDropsSecretHeaders(t *testing.T) {
	for to, wantKey := range map[string]bool{"http://a.example/y": false, "https://a.example/y": true} {
		h := &redirHost{fakeHost: fakeHost{env: keys}, loc: to}
		rt := newRT(t, "secret KEY\n"+one(`GET("https://a.example/x").header("X-Api-Key", KEY)`), h)
		if got := call(t, rt, "t", ""); got != `"ok"` || len(h.reqs) != 2 {
			t.Fatalf("%s: %s, %d requests", to, got, len(h.reqs))
		}
		if _, has := h.reqs[1].Headers["X-Api-Key"]; has != wantKey {
			t.Errorf("redirect to %s: secret header present = %v, want %v", to, has, wantKey)
		}
	}
	// a redirect to a host that is not allowed is never sent
	h := &redirHost{loc: "https://evil.example/y"}
	rt := newRT(t, one(`GET("https://a.example/x")`), h)
	if got := call(t, rt, "t", ""); got != "!permission_denied" || len(h.reqs) != 1 {
		t.Fatalf("%s after %d requests", got, len(h.reqs))
	}
}

func TestActionsUseTheirOwnPermissions(t *testing.T) {
	srv := jsonServer(t)
	other := fmt.Sprintf("action \"other\" { description = \"d\", output = any, do { GET(\"%s/text\") } }\n", srv.URL)
	if got := call(t, realRT(t, other+web(srv, "", `other()`), nil), "t", ""); got != `"שלום hello"` {
		t.Errorf("callee's own permissions: %s", got)
	}
	// and the caller's do not pass down
	blind := "script \"blind\" { input { u: str }, do { GET(input.u) } }\n"
	if got := call(t, realRT(t, blind+web(srv, `allow { net = ["127.0.0.1"] }`, `blind(u: "$U/text")`), nil), "t", ""); got != "!permission_denied" {
		t.Errorf("caller's permissions leaked: %s", got)
	}
}

type clockHost struct{ fakeHost }

func (*clockHost) Now() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
func (*clockHost) UUID() string   { return "id-1" }

func TestNowUUIDLog(t *testing.T) {
	rt := newRT(t, "secret KEY\n"+one(`[NOW(), UUID()].as(x).tap(LOG("key key-value-1 {x}")).tap(LOG({k: 1})).then(x)`), &clockHost{fakeHost{env: keys}})
	var buf bytes.Buffer
	rt.Log = &buf
	if got := call(t, rt, "t", ""); got != `["2026-01-02T03:04:05Z","id-1"]` {
		t.Errorf("got %s", got)
	}
	out := buf.String()
	if strings.Contains(out, keyValue) || !strings.Contains(out, `"message":"key *** [`) || !strings.Contains(out, `"message":"{\"k\":1}"`) || strings.Count(out, "\n") != 2 {
		t.Errorf("log lines: %q", out)
	}
}

// ---- retries ----

// reqLog is a test server that records each request and answers with the next scripted status.
type reqLog struct {
	mu     sync.Mutex
	keys   []string // Idempotency-Key of each request
	hdr    map[int]http.Header
	status []int // status by request number; the last one repeats
}

func (l *reqLog) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		n := len(l.keys)
		l.keys = append(l.keys, r.Header.Get("Idempotency-Key"))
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

// runRetry runs chain with sleeping and jitter replaced, and returns what it slept and logged.
func runRetry(t *testing.T, srv *httptest.Server, chain string) (out string, slept []time.Duration, logs string) {
	t.Helper()
	rt := realRT(t, web(srv, "", chain), keys)
	var buf bytes.Buffer
	rt.Log = &buf
	rt.retrySleep = func(d time.Duration) { slept = append(slept, d) }
	rt.retryJitter = func() float64 { return 0.5 } // no jitter: factor 1
	out = call(t, rt, "t", "")
	return out, slept, buf.String()
}

func TestRetrySameKey(t *testing.T) {
	l := &reqLog{status: []int{503, 503, 200}}
	out, slept, logs := runRetry(t, l.server(t), `POST("$U/x", {a: 1}).retry(3, safe)`)
	if out != `{"ok":true}` || l.count() != 3 {
		t.Fatalf("out=%s requests=%d", out, l.count())
	}
	if l.keys[0] == "" || l.keys[0] != l.keys[1] || l.keys[1] != l.keys[2] {
		t.Errorf("keys = %q, want one non-empty key reused", l.keys)
	}
	if len(slept) != 2 || slept[0] != 500*time.Millisecond || slept[1] != time.Second {
		t.Errorf("slept = %v, want [500ms 1s]", slept)
	}
	if !strings.Contains(logs, `{"event":"retry","call":"httpWrite","attempt":1,"error":"http_error"}`) || !strings.Contains(logs, `"attempt":2`) {
		t.Errorf("log = %q", logs)
	}
}

func TestRetryKeepsUserKey(t *testing.T) {
	l := &reqLog{status: []int{503, 200}}
	out, _, _ := runRetry(t, l.server(t), `DELETE("$U/x").header("idempotency-key", "mine").retry(2, safe)`)
	if out != `{"ok":true}` || l.count() != 2 || l.keys[0] != "mine" || l.keys[1] != "mine" {
		t.Errorf("out=%s keys=%q", out, l.keys)
	}
}

func TestRetryReadNeedsNoSafeAndNoKey(t *testing.T) {
	for _, verb := range []string{"GET", "HEAD", "OPTIONS"} {
		l := &reqLog{status: []int{500, 200}}
		runRetry(t, l.server(t), verb+`("$U/x").retry(2)`)
		if l.count() != 2 || l.keys[0] != "" {
			t.Errorf("%s: keys=%q", verb, l.keys)
		}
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
	out, slept, _ := runRetry(t, srv, `POST("$U/start", {a: 1}).retry(2, safe)`)
	if out != `"done"` || len(slept) != 1 {
		t.Fatalf("out=%s slept=%v hits=%v", out, slept, hits)
	}
	if strings.Join(hits, " ") != "/start /end /start /end" {
		t.Errorf("hits = %v: the retry must start again from the first URL", hits)
	}
}

func TestNoRetry(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		chain  string
	}{
		"a 400":              {400, `POST("$U/x", {a: 1}).retry(3, safe)`},
		"an unsafe write":    {503, `POST("$U/x", {a: 1}).retry(3)`},
		"no retry option":    {503, `GET("$U/x")`},
		"a caught error too": {400, `GET("$U/x").retry(3).catch("x")`},
	} {
		l := &reqLog{status: []int{c.status}}
		_, slept, _ := runRetry(t, l.server(t), c.chain)
		if l.count() != 1 || len(slept) != 0 || name == "an unsafe write" && l.keys[0] != "" {
			t.Errorf("%s: count=%d slept=%v keys=%q", name, l.count(), slept, l.keys)
		}
	}
}

func TestRetryGivesUpAfterMax(t *testing.T) {
	l := &reqLog{status: []int{503}}
	out, _, _ := runRetry(t, l.server(t), `GET("$U/x").retry(2)`)
	if out != "!http_error" || l.count() != 3 {
		t.Errorf("out=%s count=%d, want the 503 after 3 requests", out, l.count())
	}
}

func TestRetryAfter(t *testing.T) {
	for header, want := range map[string]time.Duration{"2": 2 * time.Second, "120": 30 * time.Second} {
		l := &reqLog{status: []int{429, 200}, hdr: map[int]http.Header{0: {"Retry-After": {header}}}}
		_, slept, _ := runRetry(t, l.server(t), `GET("$U/x").retry(2)`)
		if len(slept) != 1 || slept[0] != want {
			t.Errorf("Retry-After %s: slept=%v, want %v", header, slept, want)
		}
	}
}

func TestRetryLogHasNoURL(t *testing.T) {
	l := &reqLog{status: []int{503, 200}}
	out, _, logs := runRetry(t, l.server(t), `GET("$U/x?q=abc").retry(2)`)
	if out != `{"ok":true}` || strings.Contains(logs, "abc") || strings.Contains(logs, "127.0.0.1") {
		t.Errorf("out=%s logs=%q: the log must hold the code only", out, logs)
	}
}

func TestRetryRawStatus(t *testing.T) {
	l := &reqLog{status: []int{503, 503, 200}}
	out, _, _ := runRetry(t, l.server(t), `GET("$U/x").raw().retry(3).get("status")`)
	if out != `200` || l.count() != 3 {
		t.Errorf("out=%s requests=%d", out, l.count())
	}
	l = &reqLog{status: []int{503}}
	out, _, _ = runRetry(t, l.server(t), `GET("$U/x").retry(1).raw().get("status")`)
	if out != `503` || l.count() != 2 {
		t.Errorf("out=%s requests=%d, want the last 503 record after 2 requests", out, l.count())
	}
	l = &reqLog{status: []int{503}}
	out, _, _ = runRetry(t, l.server(t), `POST("$U/x", {a: 1}).raw().retry(3).get("status")`)
	if out != `503` || l.count() != 1 {
		t.Errorf("unsafe raw POST: out=%s requests=%d, want 1", out, l.count())
	}
}

func TestRetryKeysDifferPerCall(t *testing.T) {
	l := &reqLog{status: []int{503, 200, 503, 200}}
	runRetry(t, l.server(t), `POST("$U/a", {a: 1}).retry(2, safe).then(POST("$U/b", {b: 2}).retry(2, safe))`)
	if l.count() != 4 || l.keys[0] == "" || l.keys[0] != l.keys[1] || l.keys[2] != l.keys[3] || l.keys[0] == l.keys[2] {
		t.Errorf("keys = %q, want two different keys, each reused by its own retry", l.keys)
	}
}

func TestTimeoutPerTry(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()
	out, slept, _ := runRetry(t, srv, `GET("$U/x").timeout(50ms).retry(2)`)
	mu.Lock()
	defer mu.Unlock()
	if out != "!timeout" || hits != 3 || len(slept) != 2 {
		t.Errorf("out=%s tries=%d slept=%v", out, hits, slept)
	}
}

func TestActionCallRetryAndTimeout(t *testing.T) {
	for status, want := range map[int]int{503: 3, 400: 1} {
		l := &reqLog{status: []int{status}}
		srv := l.server(t)
		inner := fmt.Sprintf("action \"inner\" { description = \"d\", output = any, do { GET(\"%s/x\") } }\n", srv.URL)
		rt := realRT(t, inner+web(srv, "", `inner().retry(2, safe)`), nil)
		rt.retrySleep = func(time.Duration) {}
		if got := call(t, rt, "t", ""); got != "!http_error" || l.count() != want {
			t.Errorf("status %d: %s after %d requests, want %d", status, got, l.count(), want)
		}
	}
	srv := jsonServer(t)
	inner := fmt.Sprintf("action \"inner\" { description = \"d\", output = any, do { GET(\"%s/slow\") } }\n", srv.URL)
	rt := realRT(t, inner+web(srv, "", `inner().timeout(20ms).catch(_.code)`), nil)
	if got := call(t, rt, "t", ""); got != `"timeout"` {
		t.Errorf("call timeout: %s", got)
	}
}

func TestRetryStopsBeforeBackoffCrossesTimeout(t *testing.T) {
	l := &reqLog{status: []int{503}}
	srv := l.server(t)
	rt := realRT(t, web(srv, "timeout = 300ms", `GET("$U/x").retry(9)`), nil) // real sleeping: the first backoff is longer than the limit
	start := time.Now()
	err := callErr(t, rt)
	if err.Code == "timeout" || !err.Retryable || !strings.Contains(err.Message, "503") { // the real, catchable cause
		t.Errorf("err = %+v, want the last 503 error, not the action's timeout", err)
	}
	if l.count() != 1 || time.Since(start) > 3*time.Second {
		t.Errorf("requests = %d after %v", l.count(), time.Since(start))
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

func TestWithRetryStopsWhenCtxDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	pol := retryPolicy{Max: 5, Sleep: func(time.Duration) { cancel() }, Jitter: func() float64 { return 0.5 }}
	err := withRetry(ctx, pol, httpRead, func(int) error {
		calls++
		return errs.New("timeout", "slow", "wait")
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
		{"action unsafe", retryPolicy{Max: 1}, actionCall, transient(), 1},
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

// Another scheme, host or port is another service: it gets no secret. The default port is the same service.
func TestRedirectToAnotherOriginDropsSecretHeaders(t *testing.T) {
	for _, c := range []struct {
		from, to string
		kept     bool
	}{
		{"https://a.example/x", "https://a.example:443/y", true},
		{"https://a.example:443/x", "https://A.example/y", true},
		{"http://a.example/x", "http://a.example:80/y", true},
		{"https://a.example/x", "https://a.example:9999/y", false},
		{"https://a.example:8443/x", "https://a.example:9999/y", false},
		{"http://127.0.0.1:18080/x", "http://127.0.0.1:19999/y", false},
		{"http://a.example/x", "https://a.example/y", false},
	} {
		h := &redirHost{fakeHost: fakeHost{env: keys}, loc: c.to}
		rt := newRT(t, "secret KEY\n"+one(`GET("`+c.from+`").auth(KEY).header("X-Api-Key", KEY)`), h)
		if got := call(t, rt, "t", ""); got != `"ok"` || len(h.reqs) != 2 {
			t.Fatalf("%s: %s, %d requests", c.to, got, len(h.reqs))
		}
		_, key := h.reqs[1].Headers["X-Api-Key"]
		_, auth := h.reqs[1].Headers["Authorization"]
		if key != c.kept || auth != c.kept {
			t.Errorf("%s -> %s: key %v auth %v, want %v", c.from, c.to, key, auth, c.kept)
		}
	}
}

func TestAPIShortForm(t *testing.T) {
	srv := jsonServer(t)
	api := fmt.Sprintf("api \"gh\" { base = \"%s/base/\", auth = KEY, headers = {\"X-Plain\": \"v1\"} }\n", srv.URL)
	rt := realRT(t, api+web(srv, "", `[
   GET("/echo").then([_.path, _.auth.starts_with("Bearer "), _.plain]),
   "echo".as(p).then(POST("/{p}", {a: 1}).query({page: 2})).pick("path", "q", "body"),
   GET("/echo").auth(basic("bob", PW)).then(_.auth.starts_with("Basic "))
 ]`), keys)
	want := `[["/base/echo",true,"v1"],{"path":"/base/echo","q":"page=2","body":"{\"a\":1}"},true]`
	if got := call(t, rt, "t", ""); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// A url built at run time never gets the block's key, and an unclear path is not guessed: nothing is sent.
func TestAPIShortFormRefused(t *testing.T) {
	l := &reqLog{status: []int{200}}
	srv := l.server(t)
	one := fmt.Sprintf("api \"a\" { base = %q, auth = KEY }\n", srv.URL)
	two := one + fmt.Sprintf("api \"b\" { base = %q }\n", srv.URL)
	for _, c := range []struct{ apis, chain, code string }{
		{one, `"/x".as(p).then(GET(p))`, "validation_error"},
		{one, `"/x".as(p).then(GET("{p}"))`, "validation_error"},
		{two, `GET("/x")`, "validation_error"},
		{"", `GET("/x")`, "validation_error"},
		{one, `GET("//evil.com/x")`, "permission_denied"},
		{one, `"/evil.com".as(p).then(GET(a, "/" + p))`, "permission_denied"},
	} {
		if err := callErr(t, realRT(t, c.apis+web(srv, "", c.chain), keys)); err.Code != c.code {
			t.Errorf("%s: %+v", c.chain, err)
		}
	}
	// the refusal names the way out
	if err := callErr(t, realRT(t, two+web(srv, "", `GET("/x")`), keys)); !strings.Contains(err.Fix, `GET(a, "/x")`) {
		t.Errorf("fix: %s", err.Fix)
	}
	if l.count() != 0 {
		t.Errorf("%d requests were sent", l.count())
	}
}

func TestAPIShortFormTimeout(t *testing.T) {
	srv := jsonServer(t)
	slow := fmt.Sprintf("api \"s\" { base = %q, timeout = 50ms }\n", srv.URL)
	if err := callErr(t, realRT(t, slow+web(srv, "", `GET("/slow")`), nil)); err.Code != "timeout" {
		t.Errorf("api timeout: %+v", err)
	}
	if got := call(t, realRT(t, slow+web(srv, "", `GET("/slow").timeout(5s)`), nil), "t", ""); got != `""` {
		t.Errorf("step timeout: %s", got)
	}
}

// A path built at run time is refused with a way out that runs.
func TestBuiltPathRefusedNamesTheBlock(t *testing.T) {
	srv := jsonServer(t)
	api := fmt.Sprintf("api \"a\" { base = %q }\n", srv.URL)
	allow := `allow { net = ["127.0.0.1"] }`
	for chain, want := range map[string]string{
		`"echo".as(p).then(GET("/" + p))`: `GET("/items/{input.id}")`,
		`"/echo".as(p).then(GET(p))`:      `GET(a, ...)`,
	} {
		err := callErr(t, realRT(t, api+web(srv, allow, chain), nil))
		if err.Code != "validation_error" || !strings.Contains(err.Fix, want) || !strings.Contains(err.Fix, `GET(a, ...)`) {
			t.Errorf("%s: %+v", chain, err)
		}
	}
	if got := call(t, realRT(t, api+web(srv, "", `"/echo".as(p).then(GET(a, p)).get("path")`), nil), "t", ""); got != `"/echo"` {
		t.Errorf("named: %s", got)
	}
}
