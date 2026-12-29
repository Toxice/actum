package serve

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/interp"
)

const twoCallProg = `server "s" {
  description = "S"
  a2a { action = two, version = "1.0.0", tags = ["x"], examples = ["hi"] }
}

secret HOOK_TOKEN

action "two" {
  description = "Two calls in a row."
  input { q: str = "x" "Q" }
  output = str
  do { GET("https://api.test/first").then(GET("https://api.test/second")).then("done") }
}

action "fails" {
  description = "Fails after its first call."
  input { q: str = "x" "Q" }
  output = str
  do { GET("https://api.test/first").then(FAIL("boom", "it failed")) }
}

webhook "/two" { token = HOOK_TOKEN, action = two }
webhook "/fails" { token = HOOK_TOKEN, action = fails }
`

// slowHost holds the first call until release, or until the caller's context ends.
type slowHost struct {
	fakeHost
	in, go_ chan struct{}
	second  chan struct{}
}

func (h *slowHost) HTTP(ctx context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	if strings.HasSuffix(r.URL, "/first") {
		h.in <- struct{}{}
		select {
		case <-h.go_:
		case <-ctx.Done():
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasSuffix(r.URL, "/second") {
		h.second <- struct{}{}
	}
	return &host.HTTPResponse{Status: 200, Body: []byte(`{}`), ContentType: "application/json"}, nil
}

func slowRT(t *testing.T) (*interp.Runtime, *slowHost, *syncBuf) {
	h := &slowHost{fakeHost: fakeHost{env: map[string]string{"HOOK_TOKEN": "hook-secret"}},
		in: make(chan struct{}, 8), go_: make(chan struct{}), second: make(chan struct{}, 8)}
	rt := newRTHost(t, twoCallProg, &h.fakeHost)
	rt.Host = h
	log := &syncBuf{}
	rt.Log = log
	return rt, h, log
}

// hangUp sends a request, and drops it while the action is in its first call.
func hangUp(t *testing.T, h *slowHost, url, body string) {
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer hook-secret")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	<-h.in
	cancel()
	<-done
	time.Sleep(200 * time.Millisecond) // the server notices the closed connection
	close(h.go_)
}

func TestHangUpDoesNotStopTheAction(t *testing.T) {
	for _, c := range []struct{ name, path, body string }{
		{"webhook", "/hooks/two", ""},
		{"a2a", "/a2a", send(`[{"text":"go"}]`)},
	} {
		rt, h, log := slowRT(t)
		handler, _, e := build(context.Background(), rt, "127.0.0.1:0", t.TempDir())
		if e != nil {
			t.Fatal(e)
		}
		ts := httptest.NewServer(handler)
		hangUp(t, h, ts.URL+c.path, c.body)
		select {
		case <-h.second:
		case <-time.After(3 * time.Second):
			t.Errorf("%s: the action stopped halfway", c.name)
		}
		ts.Close()
		if strings.Contains(log.String(), "call_failed") {
			t.Errorf("%s: a call that worked was logged as failed: %s", c.name, log.String())
		}
	}
}

func TestFailureNobodyHearsIsLogged(t *testing.T) {
	rt, h, log := slowRT(t)
	handler, _, e := build(context.Background(), rt, "127.0.0.1:0", t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()
	hangUp(t, h, ts.URL+"/hooks/fails", "")
	waitFor(t, "the log line", func() bool { return strings.Contains(log.String(), "\n") })
	line := strings.TrimSpace(log.String())
	if strings.Contains(line, "\n") || !strings.HasPrefix(line, "{") || !strings.Contains(line, `"call_failed"`) || !strings.Contains(line, `"fails"`) || !strings.Contains(line, `"boom"`) {
		t.Errorf("log = %q", line)
	}
}

// A call still running when the shutdown limit ends is cancelled, and Run returns.
func TestShutdownCutsACallNobodyWaitsFor(t *testing.T) {
	old := shutdownLimit
	shutdownLimit = 300 * time.Millisecond
	defer func() { shutdownLimit = old }()
	rt, h, log := slowRT(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, stop := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- Run(ctx, rt, addr, t.TempDir()) }()
	waitFor(t, "the server", func() bool { return strings.Contains(log.String(), "listening") })
	go func() {
		req, _ := http.NewRequest("POST", "http://"+addr+"/hooks/two", nil)
		req.Header.Set("Authorization", "Bearer hook-secret")
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	<-h.in
	stop()
	select {
	case err := <-ran:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not end within its limit")
	}
	if !strings.Contains(log.String(), "call_failed") {
		t.Errorf("the cut call was not logged: %s", log.String())
	}
}
