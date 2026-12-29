package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/seal"
)

// linkRig is a door rig that can also ask other hubs.
func linkRig(t *testing.T, account string) *doorRig {
	d := newDoorRig(t)
	d.hub.dir, d.hub.address, d.hub.myName = d.dir, d.s.URL, account
	return d
}

// linkFor is a link with a new invite for name.
func (d *doorRig) linkFor(name string) string {
	return d.hub.link(invited(d.t, d.hub.book, name))
}

// request is the one request that waits at d.
func (d *doorRig) request() Request {
	d.t.Helper()
	_, requests, _ := d.hub.book.Snapshot()
	for _, r := range requests {
		if r.State == "waiting" {
			return r
		}
	}
	d.t.Fatal("no request is waiting")
	return Request{}
}

func reached(t *testing.T, dir string) string {
	t.Helper()
	list, err := peers.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range list {
		out = append(out, r.Name+" "+r.URL)
	}
	return strings.Join(out, ",")
}

func states(h *Hub) string {
	var out []string
	list, _ := h.Pending()
	for _, p := range list {
		out = append(out, p.Name+":"+p.State)
	}
	return strings.Join(out, ",")
}

func TestLinkBothWays(t *testing.T) { // not parallel: ASK reads OSTIO_HUB_DIR
	ctx := context.Background()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", true); e != nil {
		t.Fatal(e)
	}
	r := a.request()
	if r.Name != "bob" || r.SaidName != "Bob" || r.Address != b.s.URL || r.BackInvite == "" {
		t.Fatalf("%+v", r)
	}
	b.hub.askAll(ctx)
	if got := states(b.hub); got != "alice:waiting" || reached(t, b.dir) != "" {
		t.Fatal(got, reached(t, b.dir))
	}
	if e := a.hub.confirm(r.ID, []string{"cook/echo"}, nil, 0, true); e != nil {
		t.Fatal(e)
	}
	b.hub.askAll(ctx)
	if states(b.hub) != "" || reached(t, b.dir) != "alice "+a.s.URL {
		t.Fatal(states(b.hub), reached(t, b.dir))
	}
	back := b.request()
	if back.Name != "alice" || back.SaidName != "Alice" || back.BackInvite != "" {
		t.Fatalf("%+v", back)
	}
	if e := b.hub.confirm(back.ID, []string{"cook/echo"}, nil, 0, false); e != nil {
		t.Fatal(e)
	}
	a.hub.askAll(ctx)
	if states(a.hub) != "" || reached(t, a.dir) != "bob "+b.s.URL {
		t.Fatal(states(a.hub), reached(t, a.dir))
	}
	for dir, target := range map[string]string{b.dir: "alice/cook/echo", a.dir: "bob/cook/echo"} {
		t.Setenv("OSTIO_HUB_DIR", dir)
		if v, err := (&host.Real{}).Ask(ctx, host.AskRequest{Peer: target, Text: "soup?"}); err != nil || v != "soup?" {
			t.Error(target, v, err)
		}
	}
	if e := b.hub.Connect(a.linkFor("bob2"), "alice", false); code(e) != "duplicate_name" { // connected
		t.Error(e)
	}
}

// Asking to reach someone leaves the link we already sent them working, whether or not their hub answers.
func TestLinkKeepsOurInvite(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	ours := invited(t, b.hub.book, "alice")
	for range 2 {
		if e := b.hub.Connect(linkTo("http://127.0.0.1:1", token(), someHubKey), "alice", true); e == nil {
			t.Fatal("nobody answers there")
		}
	}
	if n := len(b.hub.book.s.Invites); n != 2 { // ours, and one to reach us back: a new one replaces the last
		t.Fatal(n, "invites")
	}
	if e := b.hub.Connect(a.linkFor("bob"), "alice", true); e != nil {
		t.Fatal(e)
	}
	back := a.request().BackInvite
	if _, _, e := filed(b.hub.book, ours, "Alice", "", fingerprint("k"), ""); e != nil {
		t.Fatal("our invite was cancelled:", e)
	}
	// the name is taken now, so the other invite of that name ends
	if _, _, e := filed(b.hub.book, back, "Alice", "", fingerprint("k2"), ""); code(e) != "bad_invite" {
		t.Fatal(e)
	}
}

// A name that reaches us is a person already: the user cannot connect to another one under it.
func TestLinkNoBackInviteForAConnection(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	connect(t, b.hub.book, "alice", 0)
	if e := b.hub.Connect(a.linkFor("bob"), "alice", true); code(e) != "duplicate_name" || !strings.Contains(e.Fix, "remove that connection") {
		t.Fatal(e)
	}
	if e := b.hub.connect(a.linkFor("bob"), "alice", true); e != nil { // as when we confirm them and ask to reach back
		t.Fatal(e)
	}
	r := a.request()
	if r.BackInvite != "" {
		t.Fatal("a back invite was sent")
	}
	if e := a.hub.confirm(r.ID, nil, nil, 0, true); code(e) != "validation_error" {
		t.Error(e)
	}
	a.request() // still waiting: nothing was confirmed
}

func TestLinkBad(t *testing.T) {
	t.Parallel()
	b := linkRig(t, "Bob")
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(target.Close)
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	t.Cleanup(redirect.Close)
	c := token() + "." + someHubKey
	for _, link := range []string{
		"", "nonsense", "http://example.com/connect#" + c, "https://example.com/connect", "https://example.com/connect#",
		"https://example.com/connect#short", "https://example.com/#" + c, "https://example.com//connect#" + c,
		"https://u@example.com/connect#" + c, "https://example.com/x/connect#" + c, "https://example.com/connect?a=1#" + c,
	} {
		if e := b.hub.Connect(link, "alice", true); code(e) != "validation_error" || !strings.Contains(e.Fix, "https://") || strings.Contains(e.Error(), c) {
			t.Error(link, e)
		}
	}
	e := b.hub.Connect(redirect.URL+"/connect#"+c, "alice", false)
	if e == nil || strings.Contains(e.Error(), c) || hits.Load() != 0 {
		t.Error(e, hits.Load())
	}
	if e := b.hub.Connect(redirect.URL+"/connect#"+c, "Dana Cohen", false); code(e) != "bad_name" {
		t.Error(e)
	}
	if states(b.hub) != "" {
		t.Error(states(b.hub))
	}
}

func TestLinkRefused(t *testing.T) {
	t.Parallel()
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", false); e != nil {
		t.Fatal(e)
	}
	if e := b.hub.Connect(a.linkFor("bob2"), "alice", false); code(e) != "duplicate_name" { // pending
		t.Error(e)
	}
	list, e := b.hub.loadPending()
	if e != nil || len(list) != 1 || list[0].Key == "" || list[0].Wait == "" {
		t.Fatal(list, e)
	}
	secrets := []string{list[0].Key, list[0].Wait}
	if shown := fmt.Sprint(states(b.hub), pendingShown(b.hub)); strings.Contains(shown, secrets[0]) || strings.Contains(shown, secrets[1]) {
		t.Error("Pending shows a secret")
	}
	if e := a.hub.book.Refuse(a.request().ID); e != nil {
		t.Fatal(e)
	}
	b.hub.askAll(context.Background())
	if states(b.hub) != "alice:refused" || reached(t, b.dir) != "" {
		t.Fatal(states(b.hub), reached(t, b.dir))
	}
	saved, err := os.ReadFile(filepath.Join(b.dir, "pending.json"))
	if err != nil || strings.Contains(string(saved), secrets[0]) || strings.Contains(string(saved), secrets[1]) {
		t.Error("the secrets are kept", err)
	}
	if e := b.hub.forgetPending("alice"); e != nil || states(b.hub) != "" {
		t.Error(e, states(b.hub))
	}
	if e := b.hub.forgetPending("alice"); code(e) != "not_found" {
		t.Error(e)
	}
}

func TestLinkAnswers(t *testing.T) {
	t.Parallel()
	b := linkRig(t, "Bob")
	var status atomic.Int32
	var reply atomic.Value
	url, hubKey := fakeHub(t, func(string, seal.Head, string) sealedReply {
		return sealedReply{Status: int(status.Load()), Body: json.RawMessage(reply.Load().(string))}
	})
	link := func() string { return linkTo(url, token(), hubKey) }
	for n, want := range map[int]string{202: "a2a_error", 403: "bad_invite", 429: "too_many_requests", 400: "validation_error", 404: "a2a_error", 500: "a2a_error", 409: "a2a_error"} {
		status.Store(int32(n))
		reply.Store(`{"id":"x","wait":"y"}`)
		if n != 202 {
			reply.Store(`{"error":{"code":"x","message":"THEIR TEXT","fix":"THEIR TEXT"}}`)
		}
		if e := b.hub.Connect(link(), "alice", false); code(e) != want || strings.Contains(e.Error()+e.Fix, "THEIR") {
			t.Error(n, e)
		}
	}
	good := func() {
		status.Store(202)
		reply.Store(`{"id":"` + token() + `","wait":"` + token() + `"}`)
		if e := b.hub.Connect(link(), "alice", false); e != nil {
			t.Fatal(e)
		}
	}
	good()
	ctx := context.Background()
	for _, n := range []int{429, 500, 503, 302, 200} { // 200 with no state we know
		status.Store(int32(n))
		reply.Store(`{"state":"THEIR TEXT"}`)
		b.hub.askAll(ctx)
		if states(b.hub) != "alice:waiting" {
			t.Fatal(n, states(b.hub))
		}
	}
	status.Store(401)
	b.hub.askAll(ctx)
	if states(b.hub) != "alice:failed" {
		t.Fatal(states(b.hub))
	}
	// no answer of their hub at all, then 7 days
	if e := b.hub.forgetPending("alice"); e != nil {
		t.Fatal(e)
	}
	good()
	list, _ := b.hub.loadPending()
	forged := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized) // the tunnel can say this; it ends nothing
		fmt.Fprint(w, `{"state":"refused"}`)
	}))
	defer forged.Close()
	list[0].Address = forged.URL
	if e := b.hub.savePending(list); e != nil {
		t.Fatal(e)
	}
	b.hub.askAll(ctx)
	b.clock.add(requestLife)
	b.hub.askAll(ctx)
	if states(b.hub) != "alice:waiting" {
		t.Fatal(states(b.hub))
	}
	b.clock.add(time.Second)
	b.hub.askAll(ctx)
	if states(b.hub) != "alice:failed" {
		t.Fatal(states(b.hub))
	}
}

func TestLinkRestart(t *testing.T) { // not parallel: shortens the pauses
	was, wasIdle := watchedPause, idlePause
	watchedPause, idlePause = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { watchedPause, idlePause = was, wasIdle })
	a, b := linkRig(t, "Alice"), linkRig(t, "Bob")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", false); e != nil {
		t.Fatal(e)
	}
	again := &Hub{dir: b.dir, now: b.clock.now, book: b.hub.book, talks: b.hub.talks}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { again.follow(ctx); close(done) }()
	defer func() { stop(); <-done }()
	if _, e := a.hub.book.Confirm(a.request().ID, nil, 0); e != nil {
		t.Fatal(e)
	}
	wait(t, func() bool { return states(again) == "" })
	if reached(t, b.dir) != "alice "+a.s.URL {
		t.Error(reached(t, b.dir))
	}
}

func TestLinkLoopback(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		ours, theirs string
		want         bool
	}{
		{"", "https://b.example", false},
		{"http://127.0.0.1:7718", "https://b.example", false},
		{"http://127.0.0.1:7718", "http://localhost:7720", true},
		{"https://a.example", "https://b.example", true},
		{"https://a.example", "http://[::1]:1", true},
	} {
		if got := usable(c.ours, c.theirs); got != c.want {
			t.Error(c, got)
		}
	}
	a := linkRig(t, "Alice")
	a.hub.address = "https://a.example"
	for i, address := range []string{"http://127.0.0.1:1", "https://localhost"} {
		id, _, e := filed(a.hub.book, invited(t, a.hub.book, fmt.Sprintf("bob%d", i)), "", address, fingerprint(token()), token())
		if e != nil {
			t.Fatal(e)
		}
		if e := a.hub.confirm(id, nil, nil, 0, true); code(e) != "validation_error" {
			t.Error(address, e)
		}
		if e := a.hub.book.Refuse(id); e != nil { // it was still waiting
			t.Error(e)
		}
	}
}

// When only the way back fails, the connection stays.
func TestLinkWayBackFails(t *testing.T) {
	t.Parallel()
	a := linkRig(t, "Alice")
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	id, _, e := filed(a.hub.book, invited(t, a.hub.book, "bob"), "", gone.URL, fingerprint(token()), token())
	if e != nil {
		t.Fatal(e)
	}
	e = a.hub.confirm(id, []string{"cook/echo"}, nil, 0, true)
	if code(e) != "a2a_error" || !strings.HasPrefix(e.Message, "bob is connected and may reach you, but ") {
		t.Fatal(e)
	}
	if conns, _, _ := a.hub.book.Snapshot(); len(conns) != 1 || states(a.hub) != "" {
		t.Error(conns, states(a.hub))
	}
}

func TestLinkDamagedAndName(t *testing.T) {
	t.Parallel()
	b := linkRig(t, "Bob")
	path := filepath.Join(b.dir, "pending.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := linkTo("http://127.0.0.1:1", token(), someHubKey)
	if e := b.hub.Connect(link, "alice", false); code(e) != "internal_error" {
		t.Error(e)
	}
	if e := b.hub.forgetPending("alice"); code(e) != "internal_error" {
		t.Error(e)
	}
	if got, _ := os.ReadFile(path); string(got) != "{" {
		t.Error("written over")
	}
	got := plainName("Da\x00na\u202e " + strings.Repeat("é", 200) + "\xff")
	if !strings.HasPrefix(got, "Dana é") || utf8.RuneCountInString(got) != 100 {
		t.Error(got)
	}
	for in, want := range map[string]string{`MOR\Mor`: "Mor", "corp.example.com\\dana": "dana", "dana@corp.example.com": "dana",
		`AzureAD\Dana Cohen`: "Dana Cohen", "Dana Cohen": "Dana Cohen", `PC\`: ""} {
		if got := personName(in); got != want {
			t.Errorf("personName(%q) = %q, want %q", in, got, want)
		}
	}
	if n := accountName(); n != plainName(n) || strings.ContainsAny(n, `\@`) {
		t.Error(n)
	}
}

func pendingShown(h *Hub) []Pending {
	list, _ := h.Pending()
	return list
}
