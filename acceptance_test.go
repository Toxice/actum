package ostio_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/hub"
	"github.com/toxice/ostio-cli/internal/seal"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ostioacc")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin = filepath.Join(dir, "ostio.exe")
	if out, err := exec.Command("go", "build", "-o", bin, "./cmd/ostio").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	os.Setenv("OSTIO_HUB_DIR", filepath.Join(dir, "hub")) // never the real one
	// the tests may run inside an agent's session, where some commands are refused
	os.Unsetenv("CLAUDE_CODE_SESSION_ID")
	os.Unsetenv("ANTIGRAVITY_CONVERSATION_ID")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// cleanEnv is the process environment without the user's own settings of Ostio.
func cleanEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(k), "OSTIO_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

func ostio(t *testing.T, args ...string) (out, errOut string, code int) {
	t.Helper()
	return ostioEnv(t, nil, args...)
}

// ostioEnv is ostio with env added to the environment.
func ostioEnv(t *testing.T, env []string, args ...string) (out, errOut string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = cleanEnv(env...)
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

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// hubProc is an `ostio hub` process of a test. It is stopped when the test ends.
type hubProc struct {
	t      *testing.T
	port   int
	dir    string
	env    []string
	cmd    *exec.Cmd
	out    *watch
	exited chan struct{}
}

// watch is what a hub writes; ready is closed when the hub says it is outside: closed, which it says last.
type watch struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	ready chan struct{}
	once  sync.Once
}

func (w *watch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if bytes.Contains(w.buf.Bytes(), []byte("Outside: closed.")) {
		w.once.Do(func() { close(w.ready) })
	}
	return len(p), nil
}

func (w *watch) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// freePorts is a port p such that p and p+1 were free a moment ago: a hub takes both.
func freePorts(t *testing.T) int {
	t.Helper()
	for range 50 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p := l.Addr().(*net.TCPAddr).Port
		l.Close()
		if p >= 65534 {
			continue
		}
		if l2, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p+1)); err == nil {
			l2.Close()
			return p
		}
	}
	t.Fatal("no two free ports in a row")
	return 0
}

// launch starts `ostio hub` on port in dir. It reports false when the process ends before it is ready
// (a port that another program took), and the caller tries again.
func launch(t *testing.T, port int, dir string, env []string) (*hubProc, string, bool) {
	t.Helper()
	cmd := exec.Command(bin, "hub", "--port", strconv.Itoa(port))
	cmd.Env = cleanEnv(append(env, "OSTIO_HUB_DIR="+dir)...)
	out := &watch{ready: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &hubProc{t: t, port: port, dir: dir, env: env, cmd: cmd, out: out, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(h.exited)
	}()
	t.Cleanup(h.stop)
	select {
	case <-out.ready:
		return h, "", true
	case <-h.exited:
		return nil, out.String(), false
	case <-time.After(30 * time.Second):
		h.stop()
		t.Fatalf("the hub never said it was ready\n%s", out.String())
	}
	return nil, "", false
}

// startHub starts a hub in dir and waits until it is ready.
func startHub(t *testing.T, dir string, env []string) *hubProc {
	t.Helper()
	last := ""
	for range 5 {
		port := freePorts(t)
		h, out, ok := launch(t, port, dir, env)
		if ok {
			return h
		}
		last = out
	}
	t.Fatalf("the hub did not start on five pairs of ports\n%s", last)
	return nil
}

// stop ends the process: an interrupt where the system allows it, else a kill. It is safe to call twice.
func (h *hubProc) stop() {
	select {
	case <-h.exited:
		return
	default:
	}
	if err := h.cmd.Process.Signal(os.Interrupt); err != nil {
		_ = h.cmd.Process.Kill()
	}
	select {
	case <-h.exited:
	case <-time.After(15 * time.Second):
		_ = h.cmd.Process.Kill()
		<-h.exited
	}
}

func (h *hubProc) base() string { return fmt.Sprintf("http://127.0.0.1:%d", h.port) }
func (h *hubProc) door() string { return fmt.Sprintf("http://127.0.0.1:%d", h.port+1) }

// dial is a client of the hub in dir, with its control key.
func dial(t *testing.T, dir string) *hub.Client {
	t.Helper()
	c, e := hub.Dial(dir)
	if e != nil {
		t.Fatal(e)
	}
	return c
}

// waitUntil asks ok every 200 ms until it says yes, and fails the test after d.
func waitUntil(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// httpDo sends one request and reads at most 1 MB of the answer.
func httpDo(t *testing.T, method, url string, headers map[string]string, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw
}

// invites is the names of the invites in hub.json of dir, which is there from the first change on.
func invites(t *testing.T, dir string) (names []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "hub.json"))
	if os.IsNotExist(err) {
		return nil
	}
	var book struct {
		Invites []struct{ Name string } `json:"invites"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &book)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range book.Invites {
		names = append(names, i.Name)
	}
	return names
}

// joinSealed uses link as another hub would, with new keys, and gives the status inside the envelope.
func joinSealed(t *testing.T, link string) int {
	t.Helper()
	origin, rest, _ := strings.Cut(link, "/connect#")
	code, hubKey, _ := strings.Cut(rest, ".")
	ours, err := seal.LoadKey(filepath.Join(t.TempDir(), "hub_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	hash := func(s string) string { h := sha256.Sum256([]byte(ours.Public() + s)); return hex.EncodeToString(h[:]) }
	form := fmt.Sprintf(`{"invite":%q,"name":"x","address":"http://127.0.0.1:9","key_hash":%q,"session_hash":%q,"hub_key":%q}`, code, hash("k"), hash("s"), ours.Public())
	data, answerKey, err := seal.Request(hubKey, "/connect", seal.Head{Time: time.Now().Unix()}, []byte(form))
	if err != nil {
		t.Fatal(err)
	}
	status, got := httpDo(t, http.MethodPost, origin+"/connect", map[string]string{"Content-Type": seal.ContentType}, string(data))
	var inside struct{ Status int }
	plain, err := seal.OpenAnswer(answerKey, got)
	if err != nil || json.Unmarshal(plain, &inside) != nil {
		t.Fatalf("status %d, and the answer is not sealed: %v", status, err)
	}
	return inside.Status
}

// TestHubAttacks: each attack on the hub is refused, and what it aimed at did not happen.
func TestHubAttacks(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "hub")
	h := startHub(t, dir, nil)
	door := h.door()

	t.Run("the door takes no control route and no /mcp", func(t *testing.T) {
		for _, c := range []struct{ method, path, body string }{
			{http.MethodPost, "/api/invites", `{"name":"evil"}`},
			{http.MethodGet, "/api/state", ""},
			{http.MethodPost, "/mcp", `{}`},
		} {
			status, _ := httpDo(t, c.method, door+c.path, map[string]string{"Authorization": "Bearer key", "Content-Type": "application/json"}, c.body)
			if status != http.StatusNotFound {
				t.Errorf("%s %s on the door: status %d, want 404", c.method, c.path, status)
			}
		}
		if names := invites(t, dir); strings.Contains(strings.Join(names, ","), "evil") {
			t.Errorf("an invite named evil was made: %v", names)
		}
	})

	t.Run("an invite works once", func(t *testing.T) {
		inv, e := dial(t, h.dir).Invite("frank")
		if e != nil {
			t.Fatal(e)
		}
		if status := joinSealed(t, inv.Link); status != http.StatusAccepted {
			t.Fatalf("first use: status %d, want 202", status)
		}
		if status := joinSealed(t, inv.Link); status != http.StatusForbidden {
			t.Errorf("second use: status %d, want 403", status)
		}
		st, e := dial(t, h.dir).State()
		if e != nil {
			t.Fatal(e)
		}
		n := 0
		for _, r := range st.Requests {
			if r.Name == "frank" {
				n++
			}
		}
		if n != 1 {
			t.Errorf("requests named frank: %d, want 1", n)
		}
	})

	t.Run("an expired invite does not work", func(t *testing.T) {
		inv, e := dial(t, h.dir).Invite("gina")
		if e != nil {
			t.Fatal(e)
		}
		port := h.port
		h.stop()
		// the book keeps an invite for 24 hours: make this one older, while the hub is stopped
		raw, _ := os.ReadFile(filepath.Join(dir, "hub.json"))
		var book map[string]any
		if err := json.Unmarshal(raw, &book); err != nil {
			t.Fatal(err)
		}
		for _, i := range book["invites"].([]any) {
			m := i.(map[string]any)
			if m["name"] == "gina" {
				m["made"] = time.Now().Add(-25 * time.Hour).Format(time.RFC3339Nano)
			}
		}
		raw, _ = json.Marshal(book)
		if err := os.WriteFile(filepath.Join(dir, "hub.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		h, out, ok := launch(t, port, dir, nil)
		if !ok {
			t.Fatalf("the hub did not start again\n%s", out)
		}
		if status := joinSealed(t, inv.Link); status != http.StatusForbidden {
			t.Errorf("an expired invite: status %d, want 403", status)
		}
		st, e := dial(t, h.dir).State()
		if e != nil {
			t.Fatal(e)
		}
		for _, r := range st.Requests {
			if r.Name == "gina" {
				t.Errorf("a request from the expired invite was filed: %v", r)
			}
		}
	})
}
