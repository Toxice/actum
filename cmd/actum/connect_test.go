package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/disk"
	"github.com/toxice/actum/internal/hub/look"
)

// fakeHub is a control page that says yes to everything, as far as Dial can tell.
func fakeHub(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ACTUM_HUB_DIR", dir)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "{}") }))
	t.Cleanup(s.Close)
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := disk.TryLock(lock); !ok || err != nil {
		t.Fatal(ok, err)
	}
	t.Cleanup(func() { disk.Unlock(lock); lock.Close() })
	if err := os.WriteFile(filepath.Join(dir, "control.json"), []byte(`{"port":`+u.Port()+`,"key":"k"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReportPlain(t *testing.T) {
	fakeHub(t)
	var o, e strings.Builder
	code := realMain([]string{"connect", "https://dana.example/connect#x", "--as", "dana"}, &o, &e)
	out, errOut := o.String(), e.String()
	if code != 0 || out != "Request sent. Waiting for approval; check status in actum hub --terminal.\n" {
		t.Errorf("%d %q %q", code, out, errOut)
	}
}

func TestReportStyled(t *testing.T) {
	fakeHub(t)
	old := look.Of
	look.Of = func(w io.Writer) (look.Look, func(string), bool) {
		return look.New(true, true), func(s string) { io.WriteString(w, s) }, true
	}
	t.Cleanup(func() { look.Of = old })
	var o, e strings.Builder
	code := realMain([]string{"connect", "https://dana.example/connect#x", "--as", "dana"}, &o, &e)
	out, errOut := o.String(), e.String()
	if got := ansi.Strip(out); code != 0 || got != "\n  ✓ Requested connection to dana's hub.\n    Waiting for approval. Check status with: actum hub --terminal\n" {
		t.Errorf("%d %q %q", code, got, errOut)
	}
}

func TestConnectInAnAgent(t *testing.T) {
	c := testHub(t)
	for _, env := range [][]string{sessionEnv("c-1", ""), sessionEnv("", "ab-1")} {
		_, errOut, code := session(t, t.TempDir(), env, "", "connect", "http://127.0.0.1:1/connect#"+strings.Repeat("a", 43), "--as", "dana")
		if code != 1 || !strings.Contains(errOut, "agent_session") {
			t.Error(code, errOut)
		}
	}
	if s, e := c.State(); e != nil || len(s.Pending) != 0 {
		t.Error(s.Pending, e)
	}
}

func TestConnectShowsTheCheckCode(t *testing.T) {
	c := testHub(t)
	// the hub can ask itself: that is a connection like any other
	got, e := c.Invite("me", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	var o, errOut strings.Builder
	if code := realMain([]string{"connect", got.Link, "--as", "myself"}, &o, &errOut); code != 0 {
		t.Fatal(code, errOut.String())
	}
	s, e := c.State()
	if e != nil || len(s.Pending) != 1 || len(s.Requests) != 1 || s.Pending[0].Check == "" || s.Pending[0].Check != s.Requests[0].Check {
		t.Fatal(s.Pending, s.Requests, e)
	}
	if want := "Check code: " + s.Pending[0].Check + ". Verify this code out of band.\n"; !strings.Contains(o.String(), want) {
		t.Errorf("%q, want %q", o.String(), want)
	}
}
