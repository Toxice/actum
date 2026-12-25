package hub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/toxice/actum/internal/peers"
)

// move brings a's hub back at another address.
func (s *side) move() {
	s.t.Helper()
	s.stop()
	front := httptest.NewServer(s.front.Config.Handler)
	s.t.Cleanup(front.Close)
	s.front.Close()
	s.front, s.hub.address = front, front.URL
	s.run(s.t)
}

// again is a new link of a for bob, who is connected.
func again(t *testing.T, a *side) (link, code string) {
	t.Helper()
	got, e := a.hub.invite(inviteForm{Name: "bob"})
	if e != nil {
		t.Fatal(e)
	}
	_, code, e = parseLink(got.Link)
	if e != nil {
		t.Fatal(e)
	}
	return got.Link, code
}

func TestMovedLink(t *testing.T) {
	t.Parallel()
	a, b := connected(t)
	b.send(a, "before")
	b.allow("before")
	a.allow("before")
	a.gets("before")
	old, _ := peers.Find(b.dir, "alice")
	a.move()
	link, _ := again(t, a)
	if e := b.hub.Connect(link, "alice", true); e != nil {
		t.Fatal(e)
	}
	now, _ := peers.Find(b.dir, "alice")
	if now.URL != a.front.URL || now.Key != old.Key {
		t.Fatal(now.URL, a.front.URL)
	}
	if _, requests, _ := a.hub.book.Snapshot(); len(requests) != 1 || states(b.hub) != "" { // the first one only
		t.Fatal(requests, states(b.hub))
	}
	if e := b.hub.Connect(link, "alice", false); code(e) != "duplicate_name" { // used
		t.Fatal(e)
	}
	b.send(a, "after") // the conversation is open: no yes is asked again
	a.gets("after")
	a.send(b, "back")
	b.gets("back")
}

// A connection that we reach too gets a moved link, and Connect under its name is not refused for the connection.
func TestMovedLinkBothWays(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	key := a.connected("bob", 0)
	a.connected("carol", 0)
	peersPut(t, a.dir, "bob", b.s.URL)
	// b reaches a with the key that a knows
	if err := peers.Put(b.dir, peers.Reach{Name: "alice", URL: "http://127.0.0.1:1", Key: key}); err != nil {
		t.Fatal(err)
	}
	b.connected("alice", 0)
	got, e := a.hub.invite(inviteForm{Name: "bob"})
	if e != nil {
		t.Fatal(e)
	}
	if e := b.hub.Connect(got.Link, "alice", false); e != nil {
		t.Fatal(e)
	}
	if now := reached(t, b.dir); now != "alice "+a.s.URL {
		t.Fatal(now)
	}
	// with "other", or for an agent that is not Actum, as before
	if _, e := a.hub.invite(inviteForm{Name: "carol", Other: true}); code(e) != "duplicate_name" {
		t.Fatal(e)
	}
	if _, e := a.hub.book.AddOther("bot"); e != nil {
		t.Fatal(e)
	}
	if _, e := a.hub.invite(inviteForm{Name: "bot"}); code(e) != "duplicate_name" {
		t.Fatal(e)
	}
}

func peersPut(t *testing.T, dir, name, address string) {
	t.Helper()
	if err := peers.Put(dir, peers.Reach{Name: name, URL: address, Key: token()}); err != nil {
		t.Fatal(err)
	}
}

func TestMovedLinkForged(t *testing.T) {
	t.Parallel()
	a, b := connected(t)
	old, _ := peers.Find(b.dir, "alice")
	link, moved := again(t, a)
	var sawKey atomic.Bool
	forged := func(answer func(w http.ResponseWriter, r *http.Request, body string)) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			head, _ := json.Marshal(r.Header)
			if strings.Contains(string(head)+string(body)+r.URL.String(), old.Key) {
				sawKey.Store(true)
			}
			answer(w, r, string(body))
		}))
		t.Cleanup(s.Close)
		return s.URL + "/connect#" + moved
	}
	wrong := forged(func(w http.ResponseWriter, _ *http.Request, _ string) {
		io.WriteString(w, `{"proof":"`+strings.Repeat("0", 64)+`"}`)
	})
	between := forged(func(w http.ResponseWriter, r *http.Request, body string) { // passes it on to the real hub
		resp, err := http.Post(a.front.URL+r.URL.Path, "application/json", strings.NewReader(body))
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	})
	for _, bad := range []string{wrong, between} {
		if e := b.hub.Connect(bad, "alice", true); code(e) != "a2a_error" {
			t.Fatal(e)
		}
		time.Sleep(10 * time.Millisecond)
		if now, _ := peers.Find(b.dir, "alice"); now != old || sawKey.Load() {
			t.Fatal(now.URL, sawKey.Load())
		}
	}
	// the code went through the hub in between, so it is used now
	if e := b.hub.Connect(link, "alice", false); code(e) != "duplicate_name" || !strings.Contains(e.Fix, "changed address") || !strings.Contains(e.Fix, "forget them on the page first (o opens it), then connect again") {
		t.Fatal(e)
	}
}

func TestMovedCodes(t *testing.T) {
	t.Parallel()
	a := linkRig(t, "Alice")
	key := a.connected("bob", 0)
	nonce := token()
	post := func(code, nonce string) reply {
		return a.do("POST", "/connect/moved", "", `{"invite":"`+code+`","nonce":"`+nonce+`"}`)
	}
	invite := func() string {
		c, e := a.hub.book.InviteMoved("bob")
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	if _, e := a.hub.book.InviteMoved("nobody"); code(e) != "not_found" {
		t.Fatal(e)
	}
	// Ask refuses it, and it stays good
	moved := invite()
	if _, _, e := a.hub.book.Ask(moved, "", "", fingerprint("k"), ""); code(e) != "bad_invite" {
		t.Fatal(e)
	}
	if r := a.do("POST", "/connect", "", `{"invite":"`+moved+`","key_hash":"`+fingerprint("k")+`"}`); r.status != 403 {
		t.Fatal(r.status, r.body)
	}
	for _, bad := range []reply{post(moved, "x"), a.do("POST", "/connect/moved", "", `nonsense`)} {
		if bad.status != 400 {
			t.Fatal(bad.status, bad.body)
		}
	}
	paused := true
	if e := a.hub.book.Update("bob", nil, nil, &paused); e != nil {
		t.Fatal(e)
	}
	r := post(moved, nonce)
	m := hmac.New(sha256.New, []byte(fingerprint(key)))
	m.Write([]byte(nonce + "\n" + a.s.URL))
	if r.status != 200 || r.body != `{"proof":"`+hex.EncodeToString(m.Sum(nil))+`"}`+"\n" {
		t.Fatal(r.status, r.body)
	}
	if r := post(moved, nonce); r.status != 403 {
		t.Fatal("used:", r.status)
	}
	// a normal invite is not one for a changed address
	if r := post(invited(t, a.hub.book, "carol"), nonce); r.status != 403 {
		t.Fatal(r.status)
	}
	old := invite()
	a.clock.add(inviteLife + time.Minute)
	if r := post(old, nonce); r.status != 403 {
		t.Fatal("old:", r.status)
	}
	// removed and made anew: the old code is gone
	gone := invite()
	if e := a.hub.book.Remove("bob"); e != nil {
		t.Fatal(e)
	}
	a.connected("bob", 0)
	if r := post(gone, nonce); r.status != 403 {
		t.Fatal("removed:", r.status)
	}
	// failures count with those of /connect
	for range failsAMinute {
		post(token(), nonce)
	}
	if r := post(token(), nonce); r.status != 429 {
		t.Fatal(r.status)
	}
	if r := a.do("POST", "/connect", "", `{"invite":"`+token()+`","key_hash":"`+fingerprint("k")+`"}`); r.status != 429 {
		t.Fatal(r.status)
	}
	if r := post(invite(), nonce); r.status != 200 {
		t.Fatal("a good one is always taken:", r.status)
	}
}

func TestInvitationSaysMoved(t *testing.T) {
	t.Parallel()
	a, _ := connected(t)
	for name, moved := range map[string]bool{"bob": true, "noa": false} {
		if got, e := a.hub.invite(inviteForm{Name: name}); e != nil || got.Moved != moved {
			t.Error(name, got.Moved, e)
		}
	}
}
