package hub

import (
	"bufio"
	"encoding/json"
	"github.com/toxice/ostio-cli/internal/seal"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type doorRig struct {
	t     *testing.T
	dir   string
	clock *handClock
	hub   *Hub
	s     *httptest.Server
}

func newDoorRig(t *testing.T) *doorRig {
	t.Helper()
	clock := &handClock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	book, err := OpenBook(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	activity, err := OpenActivity(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{seal: newSealKey(t), book: book, activity: activity, now: clock.now}
	if h.talks, err = OpenTalks(dir, clock.now, nil); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h.door())
	t.Cleanup(func() { h.talks.Close(); s.Close() })
	return &doorRig{t, dir, clock, h, s}
}

// connected is the key of a new connection; sessionOf it opens the sessions.
func (d *doorRig) connected(name string, perHour int) string {
	d.t.Helper()
	key := token()
	id, _, e := filed(d.hub.book, invited(d.t, d.hub.book, name), "", "", fingerprint(key), "")
	if e != nil {
		d.t.Fatal(e)
	}
	if _, e := d.hub.book.Confirm(id, perHour); e != nil {
		d.t.Fatal(e)
	}
	return key
}

// free says whether the door takes one more request of the connection with this key now. It takes that place for a
// moment, so wait for the door to fill with doorHolds: this could turn away the request that fills it.
func (d *doorRig) free(key string) bool {
	d.t.Helper()
	r := d.sealedDo("/sessions", sessionOf(key), "")
	if r.status == 401 {
		d.t.Error("the key is not known:", r)
	}
	return r.status != 429
}

// stalled starts a sealed request to /sessions whose body does not end before finish. It takes a place.
func (d *doorRig) stalled(key, body string) (finish func() reply) {
	d.t.Helper()
	data, answerKey, err := seal.Request(d.hub.seal.Public(), "/sessions", seal.Head{Key: sessionOf(key), Time: d.hub.now().Unix(), Version: a2aVersion, Extensions: sessionsURI}, []byte(body))
	if err != nil {
		d.t.Fatal(err)
	}
	r, w := io.Pipe()
	got := make(chan reply, 1)
	go func() {
		resp, err := http.Post(d.s.URL+"/sessions", seal.ContentType, r)
		if err != nil {
			got <- reply{}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var inside sealedReply
		if plain, err := seal.OpenAnswer(answerKey, b); err == nil {
			_ = json.Unmarshal(plain, &inside)
		}
		got <- reply{inside.Status, resp.Header, string(inside.Body)}
	}()
	w.Write(data[:len(data)-4])
	d.t.Cleanup(func() { w.Close() })
	return func() reply { w.Write(data[len(data)-4:]); w.Close(); return <-got }
}

type reply struct {
	status int
	header http.Header
	body   string
}

func (d *doorRig) do(method, path, key, body string, headers ...string) reply {
	d.t.Helper()
	q, err := http.NewRequest(method, d.s.URL+path, strings.NewReader(body))
	if err != nil {
		d.t.Fatal(err)
	}
	if key != "" {
		q.Header.Set("Authorization", "Bearer "+key)
	}
	q.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		q.Header.Set(headers[i], headers[i+1])
	}
	r, err := http.DefaultClient.Do(q)
	if err != nil {
		d.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.Header.Get("Cache-Control") != "no-store" || r.Header.Get("X-Content-Type-Options") != "nosniff" || r.Header.Get("Access-Control-Allow-Origin") != "" {
		d.t.Error(method, path, r.Header)
	}
	return reply{r.StatusCode, r.Header, string(b)}
}

// The hub runs no programs: where hubs before 0.7 answered for them, there is nothing, whatever key is sent.
func TestDoorRunsNothing(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := d.connected("dana", 0)
	none := d.do("GET", "/", "", "")
	if none.status != 404 || !strings.HasPrefix(none.body, `{"error":{"code":"not_found"`) {
		t.Fatal(none)
	}
	for _, path := range []string{"/offers", "/rpc", "/agents/planner/plan", "/agents/planner/plan/.well-known/agent-card.json",
		"/mcp", "/api/state", "/agents", "/connect/x"} {
		for _, method := range []string{"GET", "POST"} {
			for _, k := range []string{"", "wrong", key, sessionOf(key)} {
				if r := d.do(method, path, k, "{}"); r.status != 404 || r.body != none.body {
					t.Error(method, path, r)
				}
			}
		}
	}
	if _, ok := (&door{Hub: d.hub}).sealedRouteFor("/rpc"); ok {
		t.Error("/rpc still answers over the relay")
	}
}

type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, io.EOF
}

func (d *doorRig) dial() (net.Conn, *bufio.Reader) {
	d.t.Helper()
	c, err := net.Dial("tcp", d.s.Listener.Addr().String())
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	return c, bufio.NewReader(c)
}

func answerOf(t *testing.T, br *bufio.Reader) reply {
	t.Helper()
	r, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Error(err)
		return reply{}
	}
	b, _ := io.ReadAll(r.Body)
	return reply{r.StatusCode, r.Header, string(b)}
}

func TestDoorOddPaths(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := d.connected("dana", 0)
	want := d.do("GET", "/", "", "").body
	for _, line := range []string{
		"POST /connect%2Fstatus", "POST /connect/%73tatus", "POST /connect/status%2F..", "POST /connect/../connect/status",
		"POST //connect/status", "POST /connect//status", "POST /connect/status/", "POST /connect/./status",
		"GET //.well-known/agent-card.json", "GET /.well-known/agent-card.json/", "GET /x/../.well-known/agent-card.json",
		"GET /.well-known/%61gent-card.json", "GET /%2e%2e/.well-known/agent-card.json", "GET http://x/../.well-known/agent-card.json",
		"GET /x/..%2f.well-known/agent-card.json", "CONNECT x:80",
	} {
		c, br := d.dial()
		io.WriteString(c, line+" HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer "+key+"\r\nContent-Type: application/json\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		if r := answerOf(t, br); r.status != 404 || r.body != want || r.header.Get("Location") != "" || r.header.Get("Cache-Control") != "no-store" {
			t.Error(line, r)
		}
	}
}

func TestDoorConnect(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	body := func(code, key string) string {
		return strings.Replace(joinBody(code, key), "{", `{"later":1,`, 1)
	}
	code := invited(t, d.hub.book, "dana")
	r := d.sealedDo("/connect", "", body(code, "k"))
	var asked struct{ ID, Wait string }
	if r.status != 202 || json.Unmarshal([]byte(r.body), &asked) != nil || asked.ID == "" || asked.Wait == "" {
		t.Fatal(r)
	}
	status := func(wait string) reply { return d.sealedDo("/connect/status", wait, `{"id":"`+asked.ID+`"}`) }
	if r := status(asked.Wait); r.status != 200 || r.body != `{"state":"waiting"}` {
		t.Error(r)
	}
	for _, w := range []string{"", "wrong"} {
		if r := status(w); r.status != 401 {
			t.Error(r)
		}
	}
	if _, e := d.hub.book.Confirm(asked.ID, 0); e != nil {
		t.Fatal(e)
	}
	if r := status(asked.Wait); !strings.Contains(r.body, "confirmed") {
		t.Error(r)
	}

	good := invited(t, d.hub.book, "yoav")
	for i, bad := range []string{"", "null", "[]", `{"invite":1}`, body(good, "k2") + strings.Repeat(" ", 16<<10), `{"invite":"` + good + `"}`} {
		if r := d.sealedDo("/connect", "", bad); r.status != 400 || !strings.HasPrefix(r.body, `{"error":{"code":"validation_error"`) || strings.Contains(r.body, good) {
			t.Error(i, r)
		}
	}
	if r := d.do("POST", "/connect", "", body(good, "k2"), "Content-Type", "text/plain"); r.status != 415 {
		t.Error(r)
	}
	for i := 6; i < 30; i++ {
		if r := d.sealedDo("/connect", "", body(code, "k3")); r.status != 403 || !strings.Contains(r.body, `"bad_invite"`) {
			t.Fatal(i, r)
		}
	}
	d.clock.add(500 * time.Millisecond)
	for _, b := range []string{body(code, "k3"), body(good, "k2") + strings.Repeat(" ", 16<<10), `{"invite":"` + good + `"}`, ""} {
		if r := d.sealedDo("/connect", "", b); r.status != 429 || r.header.Get("Retry-After") != "60" {
			t.Fatal(r)
		}
	}
	// a stranger's failures must not keep a friend out
	if r := d.sealedDo("/connect", "", body(good, "k2")); r.status != 202 {
		t.Fatal(r)
	}
	d.clock.add(time.Minute)
	if r := d.sealedDo("/connect", "", body(code, "k3")); r.status != 403 {
		t.Error(r)
	}
}

// Requests that are all on their way in at once are counted one by one.
func TestDoorConnectAtOnce(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	var all []func() reply
	for range 40 {
		all = append(all, func() reply { return d.sealedDo("/connect", "", joinBody("no", "k")) })
	}
	got := make(chan int, len(all))
	for _, finish := range all {
		go func() { got <- finish().status }()
	}
	count := map[int]int{}
	for range all {
		count[<-got]++
	}
	if count[403] != 30 || count[429] != 10 {
		t.Error(count)
	}
}

func TestDoorConnectCannotSave(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	code := invited(t, d.hub.book, "dana")
	d.hub.book.path = filepath.Join(d.dir, "no", "such", "hub.json")
	r := d.sealedDo("/connect", "", joinBody(code, "k"))
	if r.status != 500 || r.body != `{"error":{"code":"internal_error"}}` {
		t.Error(r)
	}
}

// The tests that use this are not parallel.
func shortWrite(t *testing.T, d time.Duration) {
	old := writeWait
	writeWait = d
	t.Cleanup(func() { writeWait = old }) // after the server of the test has closed
}

// pipes is a listener whose connections have no buffer, so an answer that nobody reads blocks as soon as it is
// longer than the server's own 4 KB.
type pipes chan net.Conn

func (p pipes) Accept() (net.Conn, error) {
	if c, ok := <-p; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}
func (p pipes) Close() error   { return nil }
func (p pipes) Addr() net.Addr { return &net.TCPAddr{} }

func TestDoorBodySize(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := sessionOf(d.connected("dana", 0))
	sized := func(n int) string { return emptyFetch + strings.Repeat(" ", n-len(emptyFetch)) }
	if r := d.sealedDo("/sessions", key, sized(callBody)); strings.Contains(r.body, "PARSE_ERROR") {
		t.Error(r)
	}
	if r := d.sealedDo("/sessions", key, sized(callBody+1)); !strings.Contains(r.body, "PARSE_ERROR") {
		t.Error(r)
	}
}

func TestDoorRequestsInProgress(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	var keys []string
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		keys = append(keys, d.connected(n, 100))
	}
	first := d.stalled(keys[0], emptyFetch)
	for range heldPerConn - 1 {
		d.stalled(keys[0], emptyFetch)
	}
	eventually(t, "one person has all their places", func() bool { return d.hub.doorHolds() == heldPerConn })
	if r := d.sealedDo("/sessions", sessionOf(keys[0]), ""); r.status != 429 || r.header.Get("Retry-After") == "" {
		t.Error(r)
	}
	if !d.free(keys[1]) {
		t.Error("another person has none")
	}
	for _, k := range keys[1:4] {
		for range heldPerConn {
			d.stalled(k, emptyFetch)
		}
	}
	eventually(t, "all places are taken", func() bool { return d.hub.doorHolds() == heldTotal })
	if d.free(keys[4]) {
		t.Error("a place beyond the last one")
	}
	if r := d.sealedDo("/sessions", "wrong", ""); r.status != 401 {
		t.Error(r)
	}
	first() // one ends, one place is free
	eventually(t, "one place is free", func() bool { return d.free(keys[4]) })
}

// A message of someone who is paused or removed while it is on its way in does not arrive.
func TestDoorLooksAgain(t *testing.T) {
	t.Parallel()
	d := newSide(t, "Alice", "api_work", "bob")
	yes := true
	for name, take := range map[string]func(conn string){
		"paused": func(c string) { d.hub.book.Update(c, nil, &yes) },
		"gone":   func(c string) { d.hub.book.Remove(c) },
	} {
		key := d.connected(name, 0)
		if e := d.hub.talks.Tick(name, []string{d.session}); e != nil {
			t.Fatal(e)
		}
		finish := d.stalled(key, d.messageBody(someHubKey, "abcdefgh01", "web_page", "api_work", "hi"))
		eventually(t, "the request is in", func() bool { return d.hub.doorHolds() == 1 })
		take(name)
		if r := finish(); r.status != 401 {
			t.Error(name, r)
		}
	}
	if _, talks := d.hub.talks.Snapshot(); len(talks) != 0 {
		t.Error(talks)
	}
}

// Who never reads an answer does not keep the connection.
func TestDoorUnreadAnswerEnds(t *testing.T) {
	shortWrite(t, 300*time.Millisecond)
	d := newDoorRig(t)
	conns := make(pipes)
	srv := &http.Server{Handler: d.s.Config.Handler}
	go srv.Serve(conns)
	t.Cleanup(func() { close(conns); srv.Close() })
	ours, theirs := net.Pipe()
	defer ours.Close()
	conns <- theirs
	io.WriteString(ours, "GET /.well-known/agent-card.json HTTP/1.1\r\nHost: x\r\n\r\n")
	if _, err := ours.Read(make([]byte, 1)); err != nil { // the answer has started; the rest is not read in time
		t.Fatal(err)
	}
	time.Sleep(2 * writeWait)
	ours.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(ours); err != nil || strings.Contains(string(b), "}") {
		t.Error("the whole answer came, or the connection is still open:", string(b), err)
	}
}

func TestDoorWriteWaitIsPerAnswer(t *testing.T) {
	shortWrite(t, 200*time.Millisecond)
	d := newSide(t, "Alice", "api_work", "bob")
	key := d.connected("bob", 0)

	// waiting for something to tell is not writing
	slow := make(chan reply, 1)
	go func() {
		slow <- d.rpc(key, `{"jsonrpc":"2.0","id":1,"method":"ostio/fetch","params":{"known":"`+digest([]RemoteSession{})+`"}}`)
	}()
	time.Sleep(2 * writeWait)
	d.tick(d.session)
	if r := <-slow; r.status != 200 || !strings.Contains(r.body, "api_work") {
		t.Error(r)
	}

	// and the next answer on the same socket has its own time
	c, br := d.dial()
	for range 3 {
		io.WriteString(c, "GET /.well-known/agent-card.json HTTP/1.1\r\nHost: x\r\n\r\n")
		if r := answerOf(t, br); r.status != 200 {
			t.Fatal(r)
		}
		time.Sleep(2 * writeWait)
	}
}
