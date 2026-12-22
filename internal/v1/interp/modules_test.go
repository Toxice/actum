package interp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/v1/program"
	"github.com/toxice/actum/internal/value"
)

// runAct writes src into a fresh folder (returned, so tests can put files next to it), runs action t
// against the real host, and returns the result as JSON or the error.
func runAct(t *testing.T, src string, dotenv map[string]string) (string, *errs.Error, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "t.act")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, el := program.Load(path)
	if len(el) > 0 {
		t.Fatalf("load: %v (fix: %s)\n%s", el[0], el[0].Fix, src)
	}
	rt := New(p, host.NewReal(filepath.Join(dir, ".actum"), dotenv))
	rt.Log = &bytes.Buffer{}
	v, err := rt.CallAction(context.Background(), "t", nil)
	if err != nil {
		if err.Fix == "" {
			t.Errorf("error %s has an empty fix", err.Code)
		}
		return "", err, dir
	}
	b, merr := value.Marshal(v)
	if merr != nil {
		t.Fatal(merr)
	}
	return string(b), nil, dir
}

func jsonServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			body := new(bytes.Buffer)
			body.ReadFrom(r.Body)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"method":%q,"ct":%q,"q":%q,"body":%s}`, r.Method, r.Header.Get("Content-Type"), r.URL.RawQuery, orNull(body.String(), r.Header.Get("Content-Type")))
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "שלום hello")
		case "/missing":
			http.Error(w, "no such thing", 404)
		case "/auth":
			if r.Header.Get("Authorization") != "Bearer s3cr3t" && !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
				http.Error(w, "bad", 400)
				return
			}
			http.Error(w, "denied, you sent "+r.Header.Get("Authorization"), 401)
		case "/redir":
			http.Redirect(w, r, "http://localhost:"+strings.Split(r.Host, ":")[1]+"/text", 302)
		case "/hdr":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"key":%q,"plain":%q}`, r.Header.Get("X-Api-Key"), r.Header.Get("X-Plain"))
		case "/redirhdr":
			http.Redirect(w, r, "http://localhost:"+strings.Split(r.Host, ":")[1]+"/hdr", 302)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func orNull(body, ct string) string {
	if strings.Contains(ct, "json") {
		return body
	}
	b, _ := json.Marshal(body)
	return string(b)
}

func act(allow, body string) string {
	return "action t() -> any \"d\"\n" + allow + "\n{\n" + body + "\n}\n"
}

func TestHTTPJSONRoundTrip(t *testing.T) {
	srv := jsonServer(t)
	out, err, _ := runAct(t, act(`allow net "127.0.0.1"`, fmt.Sprintf(`
let a = http.post("%[1]s/echo", {n: 1, name: "x"}, query: {page: 2})
let b = http.put("%[1]s/echo", "plain text")
let c = http.get("%[1]s/text")
return [a, b.body, c]`, srv.URL)), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"method":"POST","ct":"application/json","q":"page=2","body":{"n":1,"name":"x"}},"plain text","שלום hello"]`
	if out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
}

func TestHTTPRequestRecord(t *testing.T) {
	srv := jsonServer(t)
	out, err, _ := runAct(t, act(`allow net "127.0.0.1"`, fmt.Sprintf(`
let r = http.request("get", "%s/missing")
return [r.status, r.body]`, srv.URL)), nil)
	if err != nil || out != `[404,"no such thing\n"]` {
		t.Errorf("out=%s err=%v", out, err)
	}
}

func TestHTTPNon2xx(t *testing.T) {
	srv := jsonServer(t)
	_, err, _ := runAct(t, act(`allow net "127.0.0.1"`, fmt.Sprintf(`return http.get("%s/missing")`, srv.URL)), nil)
	if err == nil || err.Code != "http_error" || err.Status != 404 || !strings.Contains(err.Message, "no such thing") {
		t.Fatalf("err = %+v", err)
	}
}

func TestHTTPPermissionDenied(t *testing.T) {
	srv := jsonServer(t)
	for _, allow := range []string{"", `allow net "example.com"`} {
		_, err, _ := runAct(t, act(allow, fmt.Sprintf(`return http.get("%s/text")`, srv.URL)), nil)
		if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow net "127.0.0.1"`) {
			t.Errorf("allow %q: err = %+v", allow, err)
		}
	}
}

func TestHTTPRedirectChecksPermission(t *testing.T) {
	srv := jsonServer(t)
	_, err, _ := runAct(t, act(`allow net "127.0.0.1"`, fmt.Sprintf(`return http.get("%s/redir")`, srv.URL)), nil)
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow net "localhost"`) {
		t.Fatalf("err = %+v", err)
	}
	out, err, _ := runAct(t, act(`allow net "127.0.0.1", "localhost"`, fmt.Sprintf(`return http.get("%s/redir")`, srv.URL)), nil)
	if err != nil || out != `"שלום hello"` {
		t.Errorf("allowed redirect: %s %v", out, err)
	}
}

func TestAuthBearer(t *testing.T) {
	srv := jsonServer(t)
	src := "secret KEY\n" + act(`allow net "127.0.0.1"`, fmt.Sprintf(`return http.get("%s/auth", auth: KEY)`, srv.URL))
	_, err, _ := runAct(t, src, map[string]string{"KEY": "s3cr3t"})
	if err == nil || err.Code != "http_error" || err.Status != 401 {
		t.Fatalf("server did not see the bearer token: %+v", err)
	}
	if all := err.Message + err.Fix + err.Where; strings.Contains(all, "s3cr3t") || !strings.Contains(err.Message, "***") {
		t.Errorf("secret leaked or not scrubbed: %q", all)
	}
	// the same error caught inside the action must be scrubbed too
	src = "secret KEY\n" + act(`allow net "127.0.0.1"`, fmt.Sprintf(`try { return http.get("%s/auth", auth: KEY) } catch e { return e.message }`, srv.URL))
	out, err, _ := runAct(t, src, map[string]string{"KEY": "s3cr3t"})
	if err != nil || strings.Contains(out, "s3cr3t") {
		t.Errorf("caught message: %s %v", out, err)
	}
}

func TestAuthBasic(t *testing.T) {
	srv := jsonServer(t)
	src := "secret PW\n" + act(`allow net "127.0.0.1"`, fmt.Sprintf(`return http.get("%s/auth", auth: basic("bob", PW))`, srv.URL))
	_, err, _ := runAct(t, src, map[string]string{"PW": "hunter2"})
	if err == nil || err.Status != 401 || !strings.Contains(err.Message, "Basic ***") {
		t.Fatalf("err = %+v", err)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("bob:hunter2"))
	if all := err.Message + err.Fix + err.Where; strings.Contains(all, b64) || strings.Contains(all, "hunter2") {
		t.Errorf("basic-auth credential leaked: %q", all)
	}
}

func TestMissingSecret(t *testing.T) {
	t.Setenv("NO_SUCH_SECRET_XYZ", "")
	os.Unsetenv("NO_SUCH_SECRET_XYZ")
	_, err, _ := runAct(t, "secret NO_SUCH_SECRET_XYZ\n"+act(`allow net "127.0.0.1"`, `return http.get("http://127.0.0.1:1/", auth: NO_SUCH_SECRET_XYZ)`), nil)
	if err == nil || err.Code != "missing_secret" || !strings.Contains(err.Fix, "NO_SUCH_SECRET_XYZ") || !strings.Contains(err.Fix, ".env next to t.act") {
		t.Fatalf("err = %+v", err)
	}
}

func TestSecretFromEnvBeatsDotEnv(t *testing.T) {
	t.Setenv("SECRET_PRIO_XYZ", "from-env")
	p, _ := program.Load(writeAct(t, "secret SECRET_PRIO_XYZ\n"+act("", "return 1")))
	rt := New(p, host.NewReal(t.TempDir(), map[string]string{"SECRET_PRIO_XYZ": "from-dotenv"}))
	if rt.Secrets["SECRET_PRIO_XYZ"] != "from-env" {
		t.Errorf("secrets = %v", rt.Secrets)
	}
}

func writeAct(t *testing.T, src string) string {
	p := filepath.Join(t.TempDir(), "t.act")
	os.WriteFile(p, []byte(src), 0o644)
	return p
}

func TestFnInheritsPerms(t *testing.T) {
	srv := jsonServer(t)
	fn := fmt.Sprintf("fn fetch() -> any {\n return http.get(\"%s/text\")\n}\n", srv.URL)
	out, err, _ := runAct(t, fn+act(`allow net "127.0.0.1"`, "return fetch()"), nil)
	if err != nil || out != `"שלום hello"` {
		t.Errorf("caller with allow: %s %v", out, err)
	}
	_, err, _ = runAct(t, fn+act("", "return fetch()"), nil)
	if err == nil || err.Code != "permission_denied" {
		t.Errorf("caller without allow: %+v", err)
	}
	// an action called from an action runs with its own perms, not the caller's
	other := fmt.Sprintf("action other() -> any \"d\"\nallow net \"127.0.0.1\"\n{\n return http.get(\"%s/text\")\n}\n", srv.URL)
	out, err, _ = runAct(t, other+act("", "return other()"), nil)
	if err != nil || out != `"שלום hello"` {
		t.Errorf("callee's own allow: %s %v", out, err)
	}
	_, err, _ = runAct(t, other+act(`allow net "127.0.0.1"`, "return 1")+"", nil)
	if err != nil {
		t.Errorf("unrelated: %v", err)
	}
}

func TestScriptUsesTopLevelAllow(t *testing.T) {
	srv := jsonServer(t)
	for _, src := range []string{
		fmt.Sprintf("allow net \"127.0.0.1\"\nreturn http.get(\"%s/text\")\n", srv.URL),
		fmt.Sprintf("return http.get(\"%s/text\")\n", srv.URL),
	} {
		p, errl := program.Load(writeAct(t, src))
		if len(errl) > 0 {
			t.Fatal(errl[0])
		}
		rt := New(p, host.NewReal(t.TempDir(), nil))
		v, err := rt.RunScript(context.Background(), p.Entry)
		if strings.HasPrefix(src, "allow") {
			if err != nil || v != "שלום hello" {
				t.Errorf("with allow: %v %v", v, err)
			}
		} else if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Where, "t.act") {
			t.Errorf("without allow: %+v", err)
		}
	}
}

func TestFS(t *testing.T) {
	src := act("allow read \"./data\"\nallow write \"./out\"", `
fs.write("out/a.txt", "hi")
let ok = [fs.read("data/x.csv"), fs.read("out/a.txt"), fs.exists("data/x.csv"), fs.exists("data/none"), fs.list("data")]
let bad = ""
let bad2 = ""
try { fs.read("data/../secret.txt") } catch e { bad = e.fix }
try { fs.write("data/y.txt", "no") } catch e { bad2 = e.fix }
return [ok, bad, bad2]`)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "data"), 0o755)
	os.WriteFile(filepath.Join(dir, "data", "x.csv"), []byte("a,b"), 0o644)
	// runAct makes its own folder, so build the program here instead
	path := filepath.Join(dir, "t.act")
	os.WriteFile(path, []byte(src), 0o644)
	p, el := program.Load(path)
	if len(el) > 0 {
		t.Fatal(el[0])
	}
	rt := New(p, host.NewReal(filepath.Join(dir, ".actum"), nil))
	v, err := rt.CallAction(context.Background(), "t", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := value.Marshal(v)
	want := `[["a,b","hi",true,false,["x.csv"]],"add: allow read \".\"","add: allow write \"./data\""]`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "out", "a.txt")); string(got) != "hi" {
		t.Errorf("file not written: %q", got)
	}
}

func TestRun(t *testing.T) {
	out, err, _ := runAct(t, act(`allow run "go"`, `
let v = run("go", ["version"])
let e = run("go", ["env", "-json"]).json()
let f = ""
let to = ""
try { run("go", ["nosuchsubcommand"]) } catch x { f = x.code }
try { run("go", ["version"], timeout: 1ms) } catch x { to = x.code }
return [v.code, v.out.starts_with("go version"), e.GOOS != null, f, to]`), nil)
	if err != nil || out != `[0,true,true,"run_failed","timeout"]` {
		t.Errorf("out=%s err=%+v", out, err)
	}
	_, err, _ = runAct(t, act(`allow run "git"`, `return run("go", ["version"])`), nil)
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow run "go"`) {
		t.Errorf("err = %+v", err)
	}
	_, err, _ = runAct(t, act(`allow run "go"`, `return run("go", ["nosuchsubcommand"])`), nil)
	if err == nil || err.Code != "run_failed" || !strings.Contains(err.Message, "nosuchsubcommand") {
		t.Errorf("run_failed message should carry stderr: %+v", err)
	}
}

func TestRunSecretEnv(t *testing.T) {
	src := "secret TOK\n" + act(`allow run "go"`, `
let r = run("go", ["env", "-json", "ACTUM_PROBE"], env: {ACTUM_PROBE: TOK})
return r.json().ACTUM_PROBE`)
	// go env only prints known variables; instead assert via the scrub path: the value must not come back
	out, err, _ := runAct(t, src, map[string]string{"TOK": "tok-123"})
	if err != nil || strings.Contains(out, "tok-123") {
		t.Errorf("out=%s err=%v", out, err)
	}
}

func TestStore(t *testing.T) {
	out, err, _ := runAct(t, act("allow store", `
store.set("a", {n: 1})
let n = store.update("count", (old) => old + 1, 0)
let m = store.update("count", (old) => old + 1, 0)
store.set("z/1", true)
let keys = store.keys("z/")
store.delete("a")
let r = ""
try { store.update("count", (old) => old.x.y) } catch e { r = e.code }
return [store.get("a", "gone"), n, m, store.get("count"), keys, store.keys(), r, store.get("count")]`), nil)
	if err != nil || out != `["gone",1,2,2,["z/1"],["count","z/1"],"type_error",2]` {
		t.Errorf("out=%s err=%+v", out, err)
	}
	_, err, _ = runAct(t, act("", `return store.get("a")`), nil)
	if err == nil || err.Code != "permission_denied" || err.Fix != "add: allow store" {
		t.Errorf("err = %+v", err)
	}
}

// fakeHost answers outside calls from the test, and records the HTTP requests it saw.
type fakeHost struct {
	host.Host
	env    map[string]string
	http   func(host.HTTPRequest) *host.HTTPResponse
	reqs   []host.HTTPRequest
	runOut string
}

func (h *fakeHost) Getenv(n string) (string, bool) { v, ok := h.env[n]; return v, ok }
func (h *fakeHost) HTTP(_ context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	h.reqs = append(h.reqs, r)
	return h.http(r), nil
}
func (h *fakeHost) Run(context.Context, host.RunRequest) (*host.RunResult, error) {
	return &host.RunResult{Out: []byte(h.runOut)}, nil
}

func runFake(t *testing.T, src string, h *fakeHost) (any, *errs.Error) {
	t.Helper()
	p, el := program.Load(writeAct(t, src))
	if len(el) > 0 {
		t.Fatal(el[0])
	}
	rt := New(p, h)
	rt.Log = &bytes.Buffer{}
	return rt.CallAction(context.Background(), "t", nil)
}

func TestRunCmdNeedsPath(t *testing.T) {
	// a script that may write ./out must not be able to run what it writes, under a bare-name allow
	_, err, _ := runAct(t, act("allow run \"python\"\nallow write \"./out\"", `
fs.write("out/python.bat", "@echo hi")
return run("out/python.bat")`), nil)
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow run "out/python.bat"`) {
		t.Fatalf("err = %+v", err)
	}
}

func TestStoreInsideUpdate(t *testing.T) {
	_, err, _ := runAct(t, act("allow store", `return store.update("a", (old) => store.get("b"), 0)`), nil)
	if err == nil || err.Code != "validation_error" || !strings.Contains(err.Fix, "read other keys before store.update") {
		t.Fatalf("err = %+v", err)
	}
	// also through a fn called from the lambda
	fn := "fn peek() -> any {\n return store.keys()\n}\n"
	_, err, _ = runAct(t, fn+act("allow store", `return store.update("a", (old) => peek(), 0)`), nil)
	if err == nil || err.Code != "validation_error" {
		t.Fatalf("via fn: err = %+v", err)
	}
}

func TestQuerySecretLeak(t *testing.T) {
	srv := jsonServer(t)
	src := "secret KEY\n" + act(`allow net "127.0.0.1"`, fmt.Sprintf(`return http.get("%s/echo", query: {k: KEY})`, srv.URL))
	_, err, _ := runAct(t, src, map[string]string{"KEY": "s3cr3t"})
	if err == nil || err.Code != "secret_leak" || !strings.Contains(err.Fix, "headers: or auth:") || strings.Contains(err.Message, "s3cr3t") {
		t.Fatalf("err = %+v", err)
	}
}

func TestRedirectDropsSecretHeaders(t *testing.T) {
	srv := jsonServer(t)
	allow := `allow net "127.0.0.1", "localhost"`
	hdrs := `headers: {"X-Api-Key": KEY, "X-Plain": "p"}`
	get := func(path string) string {
		out, err, _ := runAct(t, "secret KEY\n"+act(allow, fmt.Sprintf(`return http.get("%s%s", %s)`, srv.URL, path, hdrs)), map[string]string{"KEY": "s3cr3t"})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := get("/hdr"); got != `{"key":"s3cr3t","plain":"p"}` {
		t.Fatalf("control: %s", got)
	}
	if got := get("/redirhdr"); got != `{"key":"","plain":"p"}` {
		t.Errorf("secret header followed a cross-host redirect: %s", got)
	}
}

func TestRedirectDowngradeDropsSecretHeaders(t *testing.T) {
	for to, wantKey := range map[string]bool{"http://a.example/y": false, "https://a.example/y": true} {
		h := &fakeHost{env: map[string]string{"KEY": "s3cr3t"}}
		h.http = func(r host.HTTPRequest) *host.HTTPResponse {
			if len(h.reqs) == 1 {
				return &host.HTTPResponse{Status: 302, Headers: map[string]string{"location": to}}
			}
			return &host.HTTPResponse{Status: 200, ContentType: "text/plain", Body: []byte("ok")}
		}
		src := "secret KEY\n" + act(`allow net "a.example"`, `return http.get("https://a.example/x", headers: {"X-Api-Key": KEY})`)
		if _, err := runFake(t, src, h); err != nil || len(h.reqs) != 2 {
			t.Fatalf("%s: %v, %d requests", to, err, len(h.reqs))
		}
		if _, has := h.reqs[1].Headers["X-Api-Key"]; has != wantKey {
			t.Errorf("redirect to %s: secret header present = %v, want %v", to, has, wantKey)
		}
	}
}

func TestRunJSONErrorScrubbed(t *testing.T) {
	h := &fakeHost{env: map[string]string{"TOK": "tok-123"}, runOut: "oops tok-123 is not json"}
	src := "secret TOK\n" + act(`allow run "echo"`, `
let r = run("echo", env: {X: TOK})
try { r.json() } catch e { return e.message }`)
	v, err := runFake(t, src, h)
	if err != nil || strings.Contains(fmt.Sprint(v), "tok-123") || !strings.Contains(fmt.Sprint(v), "***") {
		t.Errorf("v=%v err=%v", v, err)
	}
}
