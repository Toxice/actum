package hub

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fakeAddress = "https://made-up-name.trycloudflare.com"

// The test program is also the fake cloudflared: it writes down how it was called, listens on a port for as long as
// it lives, and behaves as ACTUM_FAKE_MODE says.
func init() {
	checkFirst = time.Hour // or a test would look up an address outside this computer
	log := os.Getenv("ACTUM_FAKE_CLOUDFLARED")
	if log == "" || strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") != "cloudflared" {
		return
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(1)
	}
	data, _ := json.Marshal(fakeRun{os.Args[1:], l.Addr().String()})
	if os.WriteFile(log+".tmp", data, 0o600) != nil || os.Rename(log+".tmp", log) != nil {
		os.Exit(1)
	}
	mode := os.Getenv("ACTUM_FAKE_MODE")
	os.Stderr.WriteString("2026-12-25T10:00:00Z INF Requesting new quick Tunnel on trycloudflare.com...\n")
	switch mode {
	case "api":
		os.Stderr.WriteString("2026-12-25T10:00:01Z ERR Post \"https://api.trycloudflare.com/tunnel\": dial \x1b[31mfailed " + strings.Repeat("x", 500) + "\n")
		os.Exit(1)
	case "silent":
	default:
		os.Stderr.WriteString("2026-12-25T10:00:01Z ERR retrying https://api.trycloudflare.com/tunnel\n")
		os.Stderr.WriteString("2026-12-25T10:00:02Z INF |  " + fakeAddress + "  |\n")
		if mode == "dies" {
			os.Exit(0)
		}
		if mode == "dies-soon" {
			time.Sleep(500 * time.Millisecond)
			os.Exit(0)
		}
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

type fakeRun struct {
	Args []string
	Addr string
}

// fakeCloudflared puts the fake on the PATH and returns the file it writes to.
func fakeCloudflared(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(me)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name), data, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "ran")
	t.Setenv("PATH", dir)
	t.Setenv("ACTUM_FAKE_CLOUDFLARED", log)
	t.Setenv("ACTUM_FAKE_MODE", mode)
	return log
}

func ran(t *testing.T, log string) (r fakeRun) {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil || json.Unmarshal(data, &r) != nil {
		t.Fatal("cloudflared did not run:", err)
	}
	return r
}

func gone(t *testing.T, r fakeRun) {
	t.Helper()
	eventually(t, "cloudflared is gone", func() bool {
		c, err := net.DialTimeout("tcp", r.Addr, 100*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err != nil
	})
}

func opener(t *testing.T) *doorRig {
	d := linkRig(t, "Alice")
	t.Cleanup(d.hub.Shut)
	return d
}

func TestOpenAndShut(t *testing.T) {
	log := fakeCloudflared(t, "")
	d := opener(t)
	address, e := d.hub.Open("")
	if e != nil || address != fakeAddress {
		t.Fatal(address, e)
	}
	r := ran(t, log)
	config := filepath.Join(d.dir, "cloudflared.yml")
	want := "--config " + config + " tunnel --no-autoupdate --url " + d.s.URL
	if got := strings.Join(r.Args, " "); got != want {
		t.Fatalf("%q, not %q", got, want)
	}
	if data, err := os.ReadFile(config); err != nil || len(data) != 0 {
		t.Fatal(data, err)
	}
	if s := d.hub.state(); s.Door != fakeAddress || s.Checked {
		t.Fatal(s.Door, s.Checked)
	}
	got, e := d.hub.invite(inviteForm{Name: "bob"})
	if e != nil || !strings.HasPrefix(got.Link, fakeAddress+"/connect#") {
		t.Fatal(got, e)
	}
	d.hub.Shut()
	gone(t, r)
	if s := d.hub.state(); s.Door != d.s.URL || !s.Checked {
		t.Fatal(s.Door, s.Checked)
	}
}

func TestOpenEndsWithTheHub(t *testing.T) {
	dir, _ := hubDir(t)
	log := fakeCloudflared(t, "")
	t.Chdir(t.TempDir())
	r := start(t, dir, Options{})
	c := r.client()
	address, e := c.Open("")
	if e != nil || address != fakeAddress {
		t.Fatal(address, e)
	}
	if s, e := c.State(); e != nil || s.Door != fakeAddress || s.Checked {
		t.Fatal(s.Door, s.Checked, e)
	}
	if e := c.Shut(); e != nil {
		t.Fatal(e)
	}
	gone(t, ran(t, log))
	if _, e := c.Open(""); e != nil {
		t.Fatal(e)
	}
	again := ran(t, log)
	r.stop()
	gone(t, again)
}

func TestOpenFails(t *testing.T) {
	for _, x := range []struct{ mode, code, text string }{
		{"missing", "tunnel_missing", "cloudflared"},
		{"api", "tunnel_failed", "failed xxx"},
		{"silent", "tunnel_failed", "no address"},
	} {
		t.Run(x.mode, func(t *testing.T) {
			log := ""
			if x.mode == "missing" {
				t.Setenv("PATH", t.TempDir())
			} else {
				log = fakeCloudflared(t, x.mode)
			}
			if x.mode == "silent" {
				old := tunnelWait
				tunnelWait = 2 * time.Second
				t.Cleanup(func() { tunnelWait = old })
			}
			d := opener(t)
			address, e := d.hub.Open("")
			if address != "" || code(e) != x.code || !strings.Contains(e.Message+e.Fix, x.text) {
				t.Fatal(address, e)
			}
			if x.mode == "missing" && !strings.HasSuffix(e.Fix, "then start the hub again from a new terminal") {
				t.Error(e.Fix)
			}
			if strings.ContainsRune(e.Message, 0x1b) || len(e.Message) > 300 || strings.Contains(e.Message, "Requesting") {
				t.Fatalf("shown: %q", e.Message)
			}
			if s := d.hub.state(); s.Door != d.s.URL {
				t.Fatal(s.Door)
			}
			if log != "" {
				gone(t, ran(t, log))
			}
		})
	}
	for _, mode := range []string{"dies", "dies-soon"} { // ends right after the address
		t.Run(mode, func(t *testing.T) {
			fakeCloudflared(t, mode)
			d := opener(t)
			d.hub.Open("") // may or may not be in time to answer with the address
			eventually(t, "closed again", func() bool { return d.hub.state().Door == d.s.URL })
		})
	}
}

func TestOpenOwnAddress(t *testing.T) {
	log := fakeCloudflared(t, "")
	d := opener(t)
	for _, bad := range []string{"http://hub.invalid", "https://hub.invalid/x", "https://localhost", "https://127.0.0.1:8", "https://[::1]", "https://0.0.0.0", "https://a.localhost", "hub.invalid", "http://127.0.0.1:8"} {
		if _, e := d.hub.Open(bad); code(e) != "validation_error" {
			t.Error(bad, e)
		}
	}
	address, e := d.hub.Open("https://hub.invalid:8443/")
	if e != nil || address != "https://hub.invalid:8443" || d.hub.state().Door != address {
		t.Fatal(address, e)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("it started a program")
	}
}

func TestOpenWhileOpen(t *testing.T) {
	log := fakeCloudflared(t, "")
	d := opener(t)
	got := make(chan string, 3)
	for range 3 {
		go func() { a, _ := d.hub.Open(""); got <- a }()
	}
	for range 3 {
		if a := <-got; a != fakeAddress {
			t.Fatal(a)
		}
	}
	first := ran(t, log)
	os.Remove(log)
	if a, e := d.hub.Open(""); a != fakeAddress || e != nil {
		t.Fatal(a, e)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("it started another one, after", first.Addr)
	}
}

func TestShutDuringOpen(t *testing.T) {
	log := fakeCloudflared(t, "silent")
	d := opener(t)
	got := make(chan string, 1)
	go func() { _, e := d.hub.Open(""); got <- code(e) }()
	eventually(t, "it runs", func() bool { _, err := os.Stat(log); return err == nil })
	d.hub.Shut()
	gone(t, ran(t, log))
	select {
	case c := <-got:
		if c == "" {
			t.Fatal("it opened")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Open still waits")
	}
}

type rewrite func(*http.Request) (*http.Response, error)

func (f rewrite) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenNeedsToReachItself(t *testing.T) {
	fakeCloudflared(t, "")
	d, other := opener(t), opener(t)
	oldFirst, oldEvery, oldHTTP := checkFirst, checkEvery, checkHTTP
	t.Cleanup(func() { checkFirst, checkEvery, checkHTTP = oldFirst, oldEvery, oldHTTP }) // after the Shuts below
	checkFirst, checkEvery = 10*time.Millisecond, 10*time.Millisecond
	target := make(chan string, 1)
	target <- other.s.URL // first another hub answers there
	asked := make(chan string, 100)
	checkHTTP = &http.Client{Transport: rewrite(func(r *http.Request) (*http.Response, error) {
		to := <-target
		target <- to
		select {
		case asked <- r.URL.String():
		default:
		}
		u, _ := url.Parse(to)
		r.URL.Scheme, r.URL.Host, r.Host = u.Scheme, u.Host, u.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
	t.Cleanup(d.hub.Shut)
	t.Cleanup(other.hub.Shut)
	if w := d.do("GET", "/hello", "", ""); w.status != 404 {
		t.Fatal("closed:", w.status, w.body)
	}
	other.hub.Open("https://other.invalid")
	d.hub.Open("")
	if got := <-asked; got != fakeAddress+"/hello" && got != "https://other.invalid/hello" {
		t.Fatal(got)
	}
	time.Sleep(50 * time.Millisecond)
	if d.hub.state().Checked {
		t.Fatal("another hub answered")
	}
	<-target
	target <- d.s.URL
	eventually(t, "checked", func() bool { return d.hub.state().Checked })
	if w := d.do("GET", "/hello", "", ""); w.status != 200 || strings.Count(w.body, ":") != 1 || !strings.HasPrefix(w.body, `{"hello":"`) {
		t.Fatal(w.status, w.body)
	}
}

func TestOpenNeedsALogin(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	c.want(401, "POST", "/api/open", `{"url":"https://hub.invalid"}`, "X-Actum-Login", "")
	c.want(401, "DELETE", "/api/open", "", "X-Actum-Login", "")
	c.want(403, "POST", "/api/open", `{"url":"https://hub.invalid"}`, "Origin", "https://evil.example")
	if c.state().Door != c.hub.address {
		t.Fatal(c.state().Door)
	}
}

// A wrapper's children would go on after the hub has closed: only the program itself is started.
func TestOpenWrapper(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("wrappers that are not an .exe are a thing of Windows")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cloudflared.cmd"), []byte("@echo off\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	d := opener(t)
	_, e := d.hub.Open("")
	if code(e) != "tunnel_missing" || !strings.Contains(e.Message, "not an .exe") || !strings.Contains(e.Fix, "winget") {
		t.Fatal(e)
	}
}
