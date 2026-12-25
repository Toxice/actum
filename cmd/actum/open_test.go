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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/actum/internal/peers"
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
	their := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var f struct{ Nonce string }
		json.NewDecoder(r.Body).Decode(&f)
		m := hmac.New(sha256.New, []byte(fmt.Sprintf("%x", sha256.Sum256([]byte("our-key")))))
		m.Write([]byte(f.Nonce + "\n" + "http://" + r.Host))
		fmt.Fprintf(w, `{"proof":"%x"}`, m.Sum(nil))
	}))
	defer their.Close()
	dir := os.Getenv("ACTUM_HUB_DIR")
	if err := peers.Put(dir, peers.Reach{Name: "dana", URL: "http://127.0.0.1:1", Key: "our-key"}); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := cmdConnect([]string{their.URL + "/connect#" + strings.Repeat("a", 43), "--as", "dana"}, &out, &errOut)
	if code != 0 || out.String() != "Saved the new address of dana.\n" {
		t.Fatal(code, out.String(), errOut.String())
	}
	if r, e := peers.Find(dir, "dana"); e != nil || r.URL != their.URL {
		t.Fatal(r.URL, e)
	}
}

func TestOpenRefused(t *testing.T) {
	t.Setenv("ACTUM_HUB_DIR", t.TempDir())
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
