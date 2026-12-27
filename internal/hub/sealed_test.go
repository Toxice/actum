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
	"sync"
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
func sessionOf(key string) string { return "session" + hash(key) }

// filed is Ask with the parts of the form that most tests do not care about.
func filed(b *Book, code, said, address, keyHash, back string) (id, wait string, e *errs.Error) {
	return b.Ask(joinForm{code, said, address, keyHash, back, hash("session" + keyHash), someHubKey}, someHubKey, "")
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
	got, sealed, err := d.hub.toSealed(context.Background(), http.DefaultClient, d.s.URL, route, d.hub.seal.Public(), seal.Head{Key: key, Version: a2aVersion, Extensions: sessionsURI}, []byte(body), 8<<20)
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
	in := []string{"a", "b", "c", "d", "e", "f"}
	code := func(x []string) string { return checkCode(x[0], x[1], x[2], x[3], x[4], x[5]) }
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
	b.clock.add(-22 * time.Minute) // and behind
	if e := b.hub.Connect(link, "alice", false); code(e) != "clock" {
		t.Fatal(e)
	}
	b.clock.add(20 * time.Minute) // nine minutes are fine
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
		{s.URL + "/connect#" + c, "older version of Actum"},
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
		if r := d.do("POST", route, "", joinBody(invite, "k")); r.status != 415 || !strings.Contains(r.body, "update Actum") {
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
	if e := b.hub.Connect(a.linkFor("bob"), "alice", false); code(e) != "duplicate_name" || !strings.Contains(e.Fix, "ask them to remove you and send a new link; forget alice on the page first") {
		t.Error(e)
	}
}

// Somebody changes only the address in a link on its way, and passes everything on.
func TestRelayWithTheRealKeyHasAnotherCode(t *testing.T) {
	t.Parallel()
	a, b := newSide(t, "Alice", "api_work", "bob"), newSide(t, "Bob", "web_page", "alice")
	relay := httptest.NewServer(a.front.Config.Handler) // the same hub, at an address that is not Alice's
	defer relay.Close()
	link := strings.Replace(a.linkFor("bob"), a.front.URL, relay.URL, 1)
	if e := b.hub.Connect(link, "alice", false); e != nil {
		t.Fatal(e)
	}
	if ours, theirs := a.request().Check, pendingShown(b.hub)[0].Check; ours == theirs || ours == "" {
		t.Error("both see", ours, "although the link leads somewhere else")
	}
}

// A link that was swapped takes the way back to a stranger, so that request needs its own comparison.
func TestWayBackHasACodeToo(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", true); e != nil {
		t.Fatal(e)
	}
	if e := a.hub.confirm(a.request().ID, nil, nil, 0, true); e != nil {
		t.Fatal(e)
	}
	if ours, theirs := b.request().Check, pendingShown(a.hub)[0].Check; ours == "" || ours != theirs {
		t.Error(ours, theirs)
	}
}

// One of two connected hubs lost its key and made a new one. Nothing gets through, and nothing is lost: both sides
// say what to do.
func TestNewHubKey(t *testing.T) {
	t.Parallel()
	a, b := connected(t)
	b.send(a, "hello")
	b.allow("hello")
	a.allow("hello")
	a.gets("hello")
	b.stop()
	b.hub.seal = newSealKey(t)
	b.run(t)
	b.send(a, "to alice")
	a.send(b, "to bob")
	eventually(t, "both sides say it", func() bool { return a.hub.state().Connections[0].Again && b.hub.state().Reach[0].Again })
	time.Sleep(100 * time.Millisecond)
	for s, text := range map[*side]string{b: "to alice", a: "to bob"} {
		if n, state := s.count(text); n != 1 || state != "waiting" {
			t.Error(text, n, state)
		}
	}
	if _, e := a.hub.invite(inviteForm{Name: "bob"}); code(e) != "duplicate_name" || !strings.Contains(e.Fix, "remove bob") {
		t.Error("a link that cannot work:", e)
	}
	reconnect(t, a, b)
	a.tick(a.session)
	b.tick(b.session)
	eventually(t, "both see the other again", func() bool { return a.sees("web_page") && b.sees("api_work") })
	b.send(a, "again")
	b.allow("again")
	a.allow("again")
	a.gets("again")
	if a.hub.state().Connections[0].Again || b.hub.state().Reach[0].Again {
		t.Error("it still says connect again")
	}
}

// reconnect does what the screens say: both remove each other, then a new link.
func reconnect(t *testing.T, a, b *side) {
	t.Helper()
	if w := a.control("DELETE", "/api/connections/bob"); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := b.control("DELETE", "/api/reach/alice"); w.Code != 200 {
		t.Fatal(w.Body)
	}
	join(t, a, b)
}

func TestReconnectAnOldConnection(t *testing.T) {
	t.Parallel()
	a, b := newSide(t, "Alice", "api_work", "bob"), newSide(t, "Bob", "web_page", "alice")
	if e := a.hub.book.change(func(s *state, _ time.Time) *errs.Error {
		s.Connections = append(s.Connections, Connection{Name: "bob", KeyHash: hash("k"), PerHour: 60, Allowed: []string{}})
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	peersPut(t, b.dir, "alice", a.front.URL)
	if _, e := a.hub.invite(inviteForm{Name: "bob"}); code(e) != "duplicate_name" || !strings.Contains(e.Fix, "remove bob on the page first (o opens it), then invite again") {
		t.Error("a link that cannot work:", e)
	}
	reconnect(t, a, b)
	if a.hub.state().Connections[0].Again || b.hub.state().Reach[0].Again {
		t.Error("still old")
	}
}

// The tunnel can say 429 itself. It may slow us, not silence us for an hour.
func TestTunnelCannotSilenceUs(t *testing.T) {
	t.Parallel()
	d := linkRig(t, "Me")
	tunnel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer tunnel.Close()
	var out any
	got := d.hub.ask(t.Context(), peers.Reach{Name: "x", URL: tunnel.URL, HubKey: someHubKey, SessionKey: "k"}, fetchMethod, fetchForm{}, time.Second, &out)
	if got.retry <= 0 || got.retry > time.Minute {
		t.Error(got.retry)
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
		if _, _, e := b.Ask(bad, someHubKey, ""); code(e) != "validation_error" {
			t.Error(what, e)
		}
	}
	if _, _, e := b.Ask(good, someHubKey, ""); e != nil {
		t.Fatal(e)
	}
	again := joinForm{Invite: invited(t, b, "eli"), KeyHash: hash("k2"), SessionHash: hash("s"), HubKey: someHubKey}
	if _, _, e := b.Ask(again, someHubKey, ""); code(e) != "validation_error" {
		t.Error("a session key is used twice:", e)
	}
}

// The tunnel, or whoever got the address of a hub, answers in its place.
func TestFakeServerAtTheAddress(t *testing.T) {
	t.Parallel()
	a, b := connected(t)
	b.send(a, "hello")
	b.allow("hello")
	a.allow("hello")
	a.gets("hello")
	r, _ := peers.Find(b.dir, "alice")

	var mu sync.Mutex
	var saw bytes.Buffer
	for _, status := range []int{200, 401, 404} {
		forge := func(w http.ResponseWriter, r *http.Request, body []byte) {
			mu.Lock()
			_ = r.Header.Write(&saw)
			saw.Write(body)
			mu.Unlock()
			w.WriteHeader(status)
			io.WriteString(w, `{"status":200,"body":{"jsonrpc":"2.0","id":1,"result":{"digest":"d","sessions":[{"name":"api_work","agent":"Claude Code","status":"idle"}],"messages":[{"id":"parcel-0001","from":"api_work","to":"web_page","text":"INJECTED"}]}},
				"jsonrpc":"2.0","id":1,"result":{"digest":"d","sessions":[{"name":"api_work","agent":"Claude Code","status":"idle"}],"messages":[{"id":"parcel-0002","from":"api_work","to":"web_page","text":"INJECTED"}]}}`)
		}
		a.forge.Store(&forge)
		text := "precious " + strconv.Itoa(status)
		b.send(a, text)
		eventually(t, "alice is away", func() bool { return b.offered("api_work") == "away" })
		time.Sleep(100 * time.Millisecond)
		if n, state := b.count(text); n != 1 || state != "waiting" {
			t.Error(status, "the message was settled:", n, state)
		}
		if strings.Contains(stateOf(t, b), "INJECTED") {
			t.Error(status, "the server spoke as the friend")
		}
		a.forge.Store(nil)
		a.gets(text)
	}
	mu.Lock()
	defer mu.Unlock()
	for what, s := range map[string]string{"the session key": r.SessionKey, "the action key": r.Key, "the text": "precious"} {
		if strings.Contains(saw.String(), s) {
			t.Errorf("the server can read %s", what)
		}
	}
	if saw.Len() == 0 {
		t.Error("nothing was asked there")
	}
}

const emptyFetch = `{"jsonrpc":"2.0","id":1,"method":"actum/fetch","params":{}}`

func TestSessionsNeedTheSessionKey(t *testing.T) {
	t.Parallel()
	d := newSide(t, "Alice", "api_work", "bob")
	key := d.connected("bob", 0, "echo")
	for _, k := range []string{key, sessionOf(key)} {
		if r := d.do("POST", "/sessions", k, emptyFetch); r.status != 415 {
			t.Error("not sealed:", r)
		}
	}
	for _, k := range []string{"", "wrong", key} {
		if r := d.sealedDo("/sessions", k, emptyFetch); r.status != 401 || strings.Contains(r.body, "api_work") {
			t.Error(k == key, r)
		}
	}
	if r := d.sealedDo("/sessions", sessionOf(key), emptyFetch); r.status != 200 {
		t.Error(r)
	}
	if r := d.do("GET", "/offers", sessionOf(key), ""); r.status != 401 {
		t.Error("the session key opens the actions:", r)
	}
	if r := d.do("POST", "/agents/cook/echo", sessionOf(key), sendBody); r.status != 401 {
		t.Error("the session key opens an action:", r)
	}
}

func TestSessionsReadNoBodyOfAStranger(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	data, _, err := seal.Request(d.hub.seal.Public(), "/sessions", seal.Head{Key: "wrong", Time: d.hub.now().Unix()}, []byte("body"))
	if err != nil {
		t.Fatal(err)
	}
	head := data[:len(data)-len("body")-16]
	q := httptest.NewRequest("POST", "/sessions", io.MultiReader(bytes.NewReader(head), unread{t}))
	q.Header.Set("Content-Type", seal.ContentType)
	w := httptest.NewRecorder()
	d.hub.door().ServeHTTP(w, q)
	if w.Code != 200 { // the 401 is inside
		t.Error(w.Code)
	}
}

func TestRepeatedRequest(t *testing.T) {
	t.Parallel()
	d := newSide(t, "Alice", "api_work", "bob")
	key := d.connected("bob", 0)
	d.tick(d.session)
	data, answerKey, err := seal.Request(d.hub.seal.Public(), "/sessions", seal.Head{Key: sessionOf(key), Time: d.hub.now().Unix(), Version: a2aVersion, Extensions: sessionsURI},
		[]byte(d.messageBody(someHubKey, "abcdefgh12", "web_page", "api_work", "once")))
	if err != nil {
		t.Fatal(err)
	}
	post := func(door http.Handler) sealedReply {
		t.Helper()
		q := httptest.NewRequest("POST", "/sessions", bytes.NewReader(data))
		q.Header.Set("Content-Type", seal.ContentType)
		w := httptest.NewRecorder()
		door.ServeHTTP(w, q)
		plain, err := seal.OpenAnswer(answerKey, w.Body.Bytes())
		var r sealedReply
		if err != nil || json.Unmarshal(plain, &r) != nil {
			t.Fatal(err, w.Code)
		}
		return r
	}
	door := d.hub.door()
	if r := post(door); r.Status != 200 {
		t.Fatal(r.Status, string(r.Body))
	}
	if r := post(door); r.Status != 409 || !strings.Contains(string(r.Body), "repeated") {
		t.Error(r.Status, string(r.Body))
	}
	if r := post(d.hub.door()); r.Status != 200 { // after a restart the id of the message stops the copy
		t.Error(r.Status, string(r.Body))
	}
	if n, _ := d.count("once"); n != 1 {
		t.Error("the message is there", n, "times")
	}
	d.clock.add(21 * time.Minute)
	if r := post(door); r.Status != 409 || !strings.Contains(string(r.Body), "clock") {
		t.Error(r.Status, string(r.Body))
	}
}

func TestMemoryOfRequests(t *testing.T) {
	t.Parallel()
	var s seenRequests
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for i := range maxSeen {
		if again, full := s.add("dana", strconv.Itoa(i), now); again || full {
			t.Fatal(i, again, full)
		}
	}
	if again, _ := s.add("dana", "7", now); !again {
		t.Error("a repeated request is not known")
	}
	if _, full := s.add("dana", "new", now); !full {
		t.Error("one person can fill the memory")
	}
	if again, full := s.add("eli", "7", now); again || full {
		t.Error("another person is affected")
	}
	if again, full := s.add("dana", "new", now.Add(2*clockSlack+time.Second)); again || full {
		t.Error("what is too old to be repeated is kept")
	}

	rig := newDoorRig(t)
	d := &door{Hub: rig.hub, held: map[string]int{}}
	for range 3 {
		o := &seal.Opened{Head: seal.Head{Key: "wrong", Time: rig.hub.now().Unix()}, ID: "x"}
		if r := d.opened(httptest.NewRequest("POST", "/", nil), o, sealedRoute{who: func(h seal.Head) (Connection, bool) { return rig.hub.book.WhoSession(h.Key) }, once: true}); r.Status != 401 {
			t.Error(r.Status)
		}
	}
	if len(d.seen.by) != 0 {
		t.Error("a stranger takes memory")
	}
}

// A request can be late: a computer sleeps while it is on its way. Nothing is lost.
func TestLateRequestAndClock(t *testing.T) {
	t.Parallel()
	a, b := connected(t)
	b.send(a, "hello")
	b.allow("hello")
	a.allow("hello")
	a.gets("hello")
	off := func() int { return b.hub.state().Reach[0].Clock }
	if off() != 0 {
		t.Fatal(off())
	}
	a.clock.add(14 * time.Minute)
	b.send(a, "late")
	eventually(t, "the clocks", func() bool { return off() == 14 })
	time.Sleep(50 * time.Millisecond)
	if n, state := b.count("late"); n != 1 || state != "waiting" {
		t.Error(n, state)
	}
	b.clock.add(14 * time.Minute)
	b.hub.talks.Mark(b.session, "idle", false)
	a.hub.talks.Mark(a.session, "idle", false)
	a.gets("late")
	eventually(t, "the clocks are right again", func() bool { return off() == 0 })
}

func TestOldConnectionHasNoSessions(t *testing.T) {
	t.Parallel()
	d := newSide(t, "Alice", "api_work", "bob")
	var asked atomic.Int32
	old := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer old.Close()
	peersPut(t, d.dir, "bob", old.URL)
	if e := d.hub.book.change(func(s *state, _ time.Time) *errs.Error {
		s.Connections = append(s.Connections, Connection{Name: "bob", KeyHash: hash("k"), PerHour: 60, Allowed: []string{}})
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	time.Sleep(100 * time.Millisecond)
	s := d.hub.state()
	if asked.Load() != 0 || !s.Reach[0].Again || !s.Connections[0].Again {
		t.Error(asked.Load(), s.Reach, s.Connections)
	}
	if r := d.do("GET", "/offers", "k", ""); r.status != 200 {
		t.Error("its actions stopped working:", r)
	}
	if r := d.sealedDo("/sessions", "", emptyFetch); r.status != 401 {
		t.Error("no key opens a connection without one:", r)
	}
}
