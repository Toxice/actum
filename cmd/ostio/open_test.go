package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/seal"
)

func TestOpenCommand(t *testing.T) {
	c := testHub(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut lockedBuffer
	code := make(chan int, 1)
	// .invalid never resolves, and the hub looks at it only after 10 seconds
	go func() { code <- openUntil(ctx, []string{"--url", "https://hub.invalid"}, &out, &errOut) }()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), "Ctrl+C closes it."); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not opened:", out.String(), errOut.String())
		}
	}
	for _, want := range []string{"https://hub.invalid", "A new address can take a minute to work."} {
		if !strings.Contains(out.String(), want) {
			t.Error(want, out.String())
		}
	}
	if s, e := c.State(); e != nil || s.Door != "https://hub.invalid" {
		t.Fatal(s.Door, e)
	}
	cancel()
	if got := <-code; got != 0 {
		t.Fatal(got, errOut.String())
	}
	if s, e := c.State(); e != nil || strings.HasPrefix(s.Door, "https://") {
		t.Fatal("still open:", s.Door, e)
	}
}

// Closing it from elsewhere ends the command, which would otherwise claim to be open.
func TestOpenCommandSeesItClosed(t *testing.T) {
	c := testHub(t)
	var out, errOut lockedBuffer
	code := make(chan int, 1)
	go func() {
		code <- openUntil(context.Background(), []string{"--url", "https://hub.invalid"}, &out, &errOut)
	}()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), "Ctrl+C closes it."); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not opened:", out.String(), errOut.String())
		}
	}
	if e := c.Shut(); e != nil {
		t.Fatal(e)
	}
	select {
	case got := <-code:
		if got != 1 || !strings.Contains(out.String(), "Closed.") {
			t.Fatal(got, out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting")
	}
}

func TestConnectSavesANewAddress(t *testing.T) {
	testHub(t)
	theirKey, err := seal.LoadKey(filepath.Join(t.TempDir(), "hub_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	their := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o, err := theirKey.Open(r.URL.Path, r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		body, _ := o.Body(r.Body, 16<<10)
		var f struct{ Nonce string }
		json.Unmarshal(body, &f)
		m := hmac.New(sha256.New, []byte(fmt.Sprintf("%x", sha256.Sum256([]byte("our-key")))))
		m.Write([]byte(f.Nonce + "\n" + "http://" + r.Host))
		w.Write(seal.Answer(o.AnswerKey, fmt.Appendf(nil, `{"status":200,"body":{"proof":"%x"}}`, m.Sum(nil))))
	}))
	defer their.Close()
	dir := os.Getenv("OSTIO_HUB_DIR")
	if err := peers.Put(dir, peers.Reach{Name: "dana", URL: "http://127.0.0.1:1", Key: "our-key", HubKey: theirKey.Public()}); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := cmdConnect([]string{their.URL + "/connect#" + strings.Repeat("a", 43) + "." + theirKey.Public(), "--as", "dana"}, &out, &errOut)
	if code != 0 || out.String() != "Saved the new address of dana.\n" {
		t.Fatal(code, out.String(), errOut.String())
	}
	if r, e := peers.Find(dir, "dana"); e != nil || r.URL != their.URL {
		t.Fatal(r.URL, e)
	}
}

func TestOpenRefused(t *testing.T) {
	t.Setenv("OSTIO_HUB_DIR", t.TempDir())
	if _, errOut, code := run(t, nil, "open"); code != 1 || !strings.Contains(errOut, "hub_not_running") {
		t.Error(code, errOut)
	}
	for _, args := range [][]string{{"open", "x"}, {"open", "--port", "1"}} {
		if _, _, code := run(t, nil, args...); code != 2 {
			t.Error(args, code)
		}
	}
	if !strings.Contains(usage, "open [--url https://...]") {
		t.Error(usage)
	}
}

func TestOpenInAnAgent(t *testing.T) {
	c := testHub(t)
	for _, env := range [][]string{sessionEnv("c-1", ""), sessionEnv("", "ab-1")} {
		_, errOut, code := session(t, t.TempDir(), env, "", "open", "--url", "https://hub.invalid")
		if code != 1 || !strings.Contains(errOut, "agent_session") {
			t.Error(code, errOut)
		}
	}
	if s, e := c.State(); e != nil || strings.HasPrefix(s.Door, "https://") {
		t.Error(s.Door, e)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// openFake is a hub whose answers the test decides.
type openFake struct {
	mu     sync.Mutex
	calls  []string
	door   string
	states int           // looks that still work
	broken int           // looks that fail after them; -1 for all
	opens  chan struct{} // Open answers once this is closed
}

func (f *openFake) call(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *openFake) did() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, " ")
}

func (f *openFake) Open(string) (string, *errs.Error) {
	if f.opens != nil {
		<-f.opens
	}
	f.call("opened")
	return f.door, nil
}

func (f *openFake) Shut() *errs.Error { f.call("shut"); return nil }

func (f *openFake) State() (hub.State, *errs.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.states > 0 {
		f.states--
	} else if f.broken != 0 {
		f.broken--
		return hub.State{}, errs.New("hub_not_running", "the hub does not answer", "start it again: ostio hub")
	}
	return hub.State{Door: f.door, Checked: true}, nil
}

func quick(t *testing.T) {
	a, b, c := lookEvery, lookFor, openWait
	lookEvery, lookFor, openWait = 10*time.Millisecond, 200*time.Millisecond, 2*time.Second
	t.Cleanup(func() { lookEvery, lookFor, openWait = a, b, c })
}

func TestOpenClosesOnEveryWayOut(t *testing.T) {
	if !slices.Contains(openSignals, os.Signal(syscall.SIGHUP)) {
		t.Error("a closed terminal leaves the hub open")
	}
	quick(t)

	// Ctrl+C while it opens: the close may overtake the open, so it is closed again after the answer
	f := &openFake{door: "https://hub.invalid", opens: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut lockedBuffer
	code := make(chan int, 1)
	go func() { code <- keepOpen(ctx, f, "", &out, &errOut) }()
	for end := time.Now().Add(5 * time.Second); f.did() != "shut"; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(f.did())
		}
	}
	close(f.opens)
	if got := <-code; got != 0 || f.did() != "shut opened shut" {
		t.Fatal(got, f.did(), errOut.String())
	}

	// one look that fails is not the end
	f = &openFake{door: "https://hub.invalid", states: 1, broken: 2}
	ctx, cancel = context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, errOut = lockedBuffer{}, lockedBuffer{}
	if got := keepOpen(ctx, f, "", &out, &errOut); got != 0 || f.did() != "opened shut" || strings.Contains(out.String(), "own tunnel") {
		t.Fatal(got, f.did(), errOut.String(), out.String())
	}

	// looks that go on failing: it is closed if it can be, and the user hears that it may not be
	f = &openFake{door: "https://hub.invalid", states: 1, broken: -1}
	out, errOut = lockedBuffer{}, lockedBuffer{}
	got := keepOpen(context.Background(), f, "", &out, &errOut)
	if got != 1 || f.did() != "opened shut" || !strings.Contains(errOut.String(), "may still be open") || !strings.Contains(errOut.String(), "stop the hub to be sure") {
		t.Fatal(got, f.did(), errOut.String())
	}

	// an address of the user's own: their tunnel is not ours to end
	f = &openFake{door: "https://hub.invalid"}
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	out = lockedBuffer{}
	if got := keepOpen(ctx, f, "https://hub.invalid", &out, &errOut); got != 0 || !strings.Contains(out.String(), "Closed.\nYour own tunnel may still lead here; end it too.") {
		t.Fatal(got, out.String())
	}
}
