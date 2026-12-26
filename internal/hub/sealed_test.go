package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/seal"
)

func newSealKey(t *testing.T) *seal.Key {
	t.Helper()
	k, err := seal.LoadKey(filepath.Join(t.TempDir(), "hub_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// someHubKey is the public key of a hub that nobody runs.
const someHubKey = "3p7bfXt9wbTTW2HC7OQ1Nz-DQ8hbeGdNrfx-FG-IK08"

// sessionOf is the session key that the tests give next to an action key.
func sessionOf(key string) string { return "session of " + key }

// filed is Ask with the parts of the form that most tests do not care about.
func filed(b *Book, code, said, address, keyHash, back string) (id, wait string, e *errs.Error) {
	return b.Ask(joinForm{code, said, address, keyHash, back, hash("session" + keyHash), someHubKey}, someHubKey)
}

// joinBody is the body of /connect for a key.
func joinBody(code, key string) string {
	b, _ := json.Marshal(joinForm{Invite: code, KeyHash: hash(key), SessionHash: hash(sessionOf(key)), HubKey: someHubKey})
	return string(b)
}

// sealedDo posts body, sealed, as do does; what comes back is what was inside. An answer that is not sealed keeps its
// status and text.
func (d *doorRig) sealedDo(route, key, body string) reply {
	d.t.Helper()
	got, sealed, err := d.hub.toSealed(context.Background(), http.DefaultClient, d.s.URL, route, d.hub.seal.Public(), seal.Head{Key: key, Version: "1.0", Extensions: "x"}, []byte(body), 8<<20)
	if err != nil {
		d.t.Fatal(err)
	}
	if !sealed {
		d.t.Fatal("the answer is not sealed:", got.Status)
	}
	h := http.Header{}
	if got.Retry > 0 {
		h.Set("Retry-After", strconv.Itoa(got.Retry))
	}
	return reply{got.Status, h, string(got.Body)}
}

// fakeHub is a hub that we only play. It has a key of its own, so its answers are believed.
func fakeHub(t *testing.T, answer func(route string, head seal.Head, body string) sealedReply) (url, hubKey string) {
	t.Helper()
	k := newSealKey(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o, err := k.Open(r.URL.Path, r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := o.Body(r.Body, 8<<20)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		plain, _ := json.Marshal(answer(r.URL.Path, o.Head, string(body)))
		w.Write(seal.Answer(o.AnswerKey, plain))
	}))
	t.Cleanup(s.Close)
	return s.URL, k.Public()
}

func linkTo(url, code, hubKey string) string { return url + "/connect#" + code + "." + hubKey }

func TestSealedJoin(t *testing.T) {
	t.Parallel()
	a, b := newSide(t, "Alice", "api_work", "bob"), newSide(t, "Bob the Builder", "web_page", "alice")
	link := a.linkFor("bob")
	if e := b.hub.Connect(link, "alice", true); e != nil {
		t.Fatal(e)
	}
	asked := a.request()
	pending, _ := b.hub.loadPending()
	if len(pending) != 1 {
		t.Fatal(pending)
	}
	if e := a.hub.confirm(asked.ID, nil, nil, 0, false); e != nil {
		t.Fatal(e)
	}
	b.hub.askAll(context.Background())
	r, e := peers.Find(b.dir, "alice")
	if e != nil {
		t.Fatal(e)
	}
	if r.HubKey != a.hub.seal.Public() || r.SessionKey == "" || r.SessionKey == r.Key {
		t.Errorf("%+v", r)
	}
	_, code, _ := strings.Cut(link, "#")
	code, _, _ = strings.Cut(code, ".")
	wire := a.wire()
	for what, s := range map[string]string{"the invite": code, "the key's hash": hash(r.Key), "the session key's hash": hash(r.SessionKey),
		"the way back": asked.BackInvite, "the name": "Builder", "the waiting code": pending[0].Wait, "the yes": "confirmed"} {
		if s == "" || strings.Contains(wire, s) {
			t.Errorf("the tunnel can read %s", what)
		}
	}
	saved, _ := os.ReadFile(filepath.Join(a.dir, "hub.json"))
	if strings.Contains(string(saved), r.SessionKey) || !strings.Contains(string(saved), hash(r.SessionKey)) {
		t.Error("hub.json must hold the hash of the session key, and not the key")
	}
}

func TestCheckCode(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", false); e != nil {
		t.Fatal(e)
	}
	ours, theirs := a.request().Check, pendingShown(b.hub)[0].Check
	if ours != theirs || !regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}(-[0-9A-HJKMNP-TV-Z]{4}){2}$`).MatchString(ours) {
		t.Fatal(ours, theirs)
	}
	in := []string{"a", "b", "c", "d", "e"}
	code := func(x []string) string { return checkCode(x[0], x[1], x[2], x[3], x[4]) }
	for i := range in {
		other := slices.Clone(in)
		other[i] += "x"
		if code(other) == code(in) {
			t.Error("the code does not depend on part", i)
		}
	}
}

func TestThiefHasAnotherCode(t *testing.T) {
	t.Parallel()
	a, b, thief := linkRig(t, "Alice"), linkRig(t, "Bob"), linkRig(t, "Bob")
	link := a.linkFor("bob")
	if e := thief.hub.Connect(link, "alice", false); e != nil {
		t.Fatal(e)
	}
	if a.request().Check != pendingShown(thief.hub)[0].Check {
		t.Error("the owner sees another code than the one who asked")
	}
	if e := b.hub.Connect(link, "alice", false); code(e) != "bad_invite" || len(pendingShown(b.hub)) != 0 {
		t.Error("the friend has a code to read out:", e, pendingShown(b.hub))
	}
}

func TestRelayHasAnotherCode(t *testing.T) {
	t.Parallel()
	a, b, between := linkRig(t, "Alice"), linkRig(t, "Bob"), linkRig(t, "Bob")
	if e := between.hub.Connect(a.linkFor("bob"), "alice", false); e != nil {
		t.Fatal(e)
	}
	if e := b.hub.Connect(between.linkFor("bob"), "alice", false); e != nil {
		t.Fatal(e)
	}
	if a.request().Check == pendingShown(b.hub)[0].Check {
		t.Error("a hub in between is not noticed")
	}
}

func TestFakeHubLearnsNothing(t *testing.T) {
	t.Parallel()
	b := linkRig(t, "Bob the Builder")
	var saw bytes.Buffer
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saw.WriteString(r.URL.String())
		_ = r.Header.Write(&saw)
		_, _ = io.Copy(&saw, r.Body)
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, `{"id":"`+token()+`","wait":"`+token()+`"}`)
	}))
	defer fake.Close()
	invite := token()
	if e := b.hub.Connect(linkTo(fake.URL, invite, newSealKey(t).Public()), "alice", true); code(e) != "a2a_error" || states(b.hub) != "" {
		t.Error(e, states(b.hub))
	}
	if saw.Len() == 0 || strings.Contains(saw.String(), invite) || strings.Contains(saw.String(), "Builder") {
		t.Error("a fake hub can read the request")
	}
}

func TestConnectWrongClock(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	link := a.linkFor("bob")
	b.clock.add(11 * time.Minute)
	e := b.hub.Connect(link, "alice", false)
	if code(e) != "clock" || e.Message != "your clock and theirs differ by 11 minutes" || e.Fix != "set the clock on both computers, then use the same link again" {
		t.Fatal(e)
	}
	b.clock.add(-2 * time.Minute) // nine minutes are fine
	if e := b.hub.Connect(link, "alice", false); e != nil {
		t.Fatal("the link was used up:", e)
	}
}

func TestLinkParts(t *testing.T) {
	t.Parallel()
	b := linkRig(t, "Bob")
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer s.Close()
	c := token()
	for _, x := range []struct{ link, says string }{
		{s.URL + "/connect#" + c, "older ActumHub"},
		{linkTo(s.URL, c, someHubKey[:30]), "not a link"},
		{linkTo(s.URL, c, someHubKey+"."), "not a link"},
		{linkTo(s.URL, c, ""), "not a link"},
		{linkTo(s.URL, c[:20], someHubKey), "not a link"},
		{s.URL + "/connect#" + c[:20], "not a link"},
	} {
		e := b.hub.Connect(x.link, "alice", false)
		if code(e) != "validation_error" || !strings.Contains(e.Message, x.says) || !strings.Contains(e.Fix, "whole link") || strings.Contains(e.Error()+e.Fix, c[:20]) {
			t.Error(x.link, e)
		}
	}
	if hits.Load() != 0 {
		t.Error("something was sent")
	}
}

func TestOldHubConnects(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	invite := invited(t, d.hub.book, "dana")
	for _, route := range []string{"/connect", "/connect/status", "/connect/moved"} {
		if r := d.do("POST", route, "", joinBody(invite, "k")); r.status != 415 || !strings.Contains(r.body, "update ActumHub") {
			t.Error(route, r)
		}
	}
	if r := d.sealedDo("/connect", "", joinBody(invite, "k")); r.status != 202 {
		t.Error("the invite was used up:", r)
	}
}

func TestMovedLinkOtherKey(t *testing.T) {
	t.Parallel()
	a, b := connected(t)
	old, _ := peers.Find(b.dir, "alice")
	link, _ := again(t, a)
	origin, _, _ := strings.Cut(link, "/connect#")
	before := a.wire()
	if e := b.hub.Connect(linkTo(origin, token(), newSealKey(t).Public()), "alice", false); code(e) != "a2a_error" || !strings.Contains(e.Message, "alice") {
		t.Error(e)
	}
	if now, _ := peers.Find(b.dir, "alice"); now != old {
		t.Error(now)
	}
	if after := a.wire(); strings.Contains(after[len(before):], "/connect") {
		t.Error("something was sent to a hub with another key")
	}
}

func TestOldConnectionNeedsANewOne(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	peersPut(t, b.dir, "alice", "http://127.0.0.1:1")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", false); code(e) != "duplicate_name" || !strings.Contains(e.Fix, "forget alice first, then use the link again") {
		t.Error(e)
	}
}

func TestBackInviteIsMarked(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", true); e != nil {
		t.Fatal(e)
	}
	first := a.request()
	if first.Back {
		t.Error("the first request is no way back")
	}
	if e := a.hub.confirm(first.ID, nil, nil, 0, true); e != nil {
		t.Fatal(e)
	}
	if !b.request().Back {
		t.Error("the way back is not marked")
	}
}

func TestHubKeyDamaged(t *testing.T) { // not parallel: ACTUM_HUB_DIR
	dir := t.TempDir()
	t.Setenv("ACTUM_HUB_DIR", dir)
	path := filepath.Join(dir, "hub_key.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := Run(context.Background(), Options{Port: freePort(t)})
	if e == nil || !strings.Contains(e.Message, "hub_key.json") {
		t.Fatal(e)
	}
	if now, _ := os.ReadFile(path); string(now) != "{" {
		t.Error("written over")
	}
}

func TestAskChecksTheNewParts(t *testing.T) {
	t.Parallel()
	b := newDoorRig(t).hub.book
	c := invited(t, b, "dana")
	good := joinForm{Invite: c, KeyHash: hash("k"), SessionHash: hash("s"), HubKey: someHubKey}
	for what, f := range map[string]func(*joinForm){
		"no session hash":  func(f *joinForm) { f.SessionHash = "" },
		"one key for both": func(f *joinForm) { f.SessionHash = f.KeyHash },
		"no hub key":       func(f *joinForm) { f.HubKey = "" },
		"a bad hub key":    func(f *joinForm) { f.HubKey = "x" },
	} {
		bad := good
		f(&bad)
		if _, _, e := b.Ask(bad, someHubKey); code(e) != "validation_error" {
			t.Error(what, e)
		}
	}
	if _, _, e := b.Ask(good, someHubKey); e != nil {
		t.Fatal(e)
	}
	again := joinForm{Invite: invited(t, b, "eli"), KeyHash: hash("k2"), SessionHash: hash("s"), HubKey: someHubKey}
	if _, _, e := b.Ask(again, someHubKey); code(e) != "validation_error" {
		t.Error("a session key is used twice:", e)
	}
}
