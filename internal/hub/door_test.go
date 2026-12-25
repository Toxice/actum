package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/a2a"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/value"
)

const doorProg = `server "cook" {
  description = "Cooks secretly"
  a2a { actions = [echo, hi, slow], version = "1.0.0" }
}
secret KEY
action "echo" {
  description = "Gives back what it got. s3cr3t-key"
  input { q: str = "x" "Q" }
  output = str
  do { input.q }
}
action "hi" {
  description = "Says hi."
  input { q: str = "x" "Q" }
  output = str
  do { "hi" }
}
action "slow" {
  description = "Waits."
  input { q: str = "x" "Q" }
  output = str
  do { GET("https://api.test/x").then("v") }
}
`

type doorRig struct {
	t     *testing.T
	dir   string
	clock *taskClock
	hub   *Hub
	g     *agentRig
	s     *httptest.Server
}

func newDoorRig(t *testing.T) *doorRig {
	t.Helper()
	g := newAgentRig(t)
	clock := &taskClock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	book, err := OpenBook(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := OpenTasks(dir, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	activity, err := OpenActivity(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{book: book, tasks: tasks, agents: g.agents(g.write("cook.act", doorProg)), activity: activity, now: clock.now}
	if h.talks, err = OpenTalks(dir, clock.now, nil); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h.door())
	t.Cleanup(func() { h.talks.Close(); s.Close(); tasks.Close(0) })
	return &doorRig{t, dir, clock, h, g, s}
}

// connected is the key of a new connection that may call the actions of cook.
func (d *doorRig) connected(name string, perHour int, actions ...string) string {
	d.t.Helper()
	key := token()
	id, _, e := d.hub.book.Ask(invited(d.t, d.hub.book, name), "", "", fingerprint(key), "")
	if e != nil {
		d.t.Fatal(e)
	}
	var allowed []string
	for _, a := range actions {
		allowed = append(allowed, "cook/"+a)
	}
	if _, e := d.hub.book.Confirm(id, allowed, perHour); e != nil {
		d.t.Fatal(e)
	}
	return key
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

const sendBody = `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"text":"hello"}]}}}`

func TestDoorAuth(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key, paused := d.connected("dana", 0, "echo"), d.connected("yoav", 0, "echo")
	yes := true
	if e := d.hub.book.Update("yoav", nil, nil, &yes); e != nil {
		t.Fatal(e)
	}
	var first reply
	for i, c := range []struct{ path, key string }{
		{"/agents/cook/echo", ""}, {"/agents/cook/nothing", ""}, {"/agents/cook/echo", "wrong"}, {"/agents/no/such", "wrong"},
		{"/agents/cook/echo", paused}, {"/agents/cook/nothing", paused}, {"/offers", ""}, {"/offers", paused},
	} {
		method := "POST"
		if c.path == "/offers" {
			method = "GET"
		}
		r := d.do(method, c.path, c.key, sendBody)
		if i == 0 {
			first = r
		}
		if r.status != 401 || r.body != first.body || r.header.Get("WWW-Authenticate") != "Bearer" || !strings.HasPrefix(r.body, `{"error":{"code":"unauthorized","message":`) {
			t.Error(c, r)
		}
	}
	none := d.do("POST", "/agents/cook/hi", key, sendBody) // real, not ticked
	if none.status != 404 || !strings.HasPrefix(none.body, `{"error":{"code":"not_found"`) {
		t.Fatal(none)
	}
	same := func(method, path, key string) {
		t.Helper()
		if r := d.do(method, path, key, sendBody); r.status != 404 || r.body != none.body {
			t.Error(method, path, r)
		}
	}
	same("POST", "/agents/cook/nothing", key)
	same("GET", "/agents/cook/hi", key)
	for _, p := range []string{"/", "/mcp", "/api/state", "/hooks/x", "/agents", "/agents/cook", "/agents/cook/echo/x", "/connect/x"} {
		same("GET", p, "")
		same("POST", p, key)
	}
	same("POST", "/offers", key)
	same("GET", "/connect", "")
	same("POST", "/agents/Cook/echo", "")
	same("POST", "/agents/cook/ec-ho", "")
	same("POST", "/agents/cook/echo/.well-known/agent-card.json", key)
	if e := d.hub.agents.Stop("cook"); e != nil {
		t.Fatal(e)
	}
	same("POST", "/agents/cook/echo", key)
}

type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, io.EOF
}

func TestDoorReadsNoBodyBeforeKeyAndTick(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := d.connected("dana", 0, "echo")
	door := d.hub.door()
	for _, c := range []struct{ path, key string }{{"/agents/cook/echo", "wrong"}, {"/agents/cook/hi", key}} {
		q := httptest.NewRequest("POST", c.path, unread{t})
		q.Header.Set("Authorization", "Bearer "+c.key)
		q.Header.Set("Content-Type", "application/json")
		door.ServeHTTP(httptest.NewRecorder(), q)
	}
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
	key := d.connected("dana", 0, "echo")
	want := d.do("GET", "/", "", "").body
	for _, line := range []string{
		"POST /agents/cook%2Fecho", "POST /agents/cook/%65cho", "POST /agents/cook/echo%2F..", "POST /agents/cook/../cook/echo",
		"POST /agents//cook/echo", "POST /agents/cook//echo", "POST /agents/cook/echo/", "POST /agents/cook/./echo",
		"GET //offers", "GET /offers/", "GET /x/../offers", "GET /%6Fffers", "GET /%2e%2e/offers", "GET http://x/../offers",
		"GET /agents/cook/echo/..%2f.well-known/agent-card.json", "GET /agents//echo/.well-known/agent-card.json", "CONNECT x:80",
	} {
		c, br := d.dial()
		io.WriteString(c, line+" HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer "+key+"\r\nContent-Type: application/json\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		if r := answerOf(t, br); r.status != 404 || r.body != want || r.header.Get("Location") != "" || r.header.Get("Cache-Control") != "no-store" {
			t.Error(line, r)
		}
	}
}

func TestDoorCards(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := d.connected("dana", 0, "echo")
	card := func(action, key string, headers ...string) string {
		t.Helper()
		r := d.do("GET", "/agents/cook/"+action+"/.well-known/agent-card.json", key, "", headers...)
		if r.status != 200 || r.header.Get("Content-Type") != "application/json" {
			t.Fatal(r)
		}
		return r.body
	}
	bare := card("echo", "")
	for _, other := range []string{card("echo", "wrong"), strings.ReplaceAll(card("hi", key), "cook/hi", "cook/echo"), strings.ReplaceAll(card("nothing", ""), "cook/nothing", "cook/echo")} {
		if other != bare {
			t.Error(other, bare)
		}
	}
	var m map[string]any
	json.Unmarshal([]byte(bare), &m)
	for _, f := range []string{"name", "description", "version", "supportedInterfaces", "capabilities", "defaultInputModes", "defaultOutputModes", "skills", "url", "protocolVersion", "securitySchemes", "securityRequirements", "security"} {
		if m[f] == nil {
			t.Error("missing", f)
		}
	}
	if !strings.Contains(bare, `"skills":[]`) || m["name"] != "cook/echo" || m["url"] != d.s.URL+"/agents/cook/echo" {
		t.Error(bare)
	}
	for _, leak := range []string{"Cooks", "Gives back", `"q"`} {
		if strings.Contains(bare, leak) {
			t.Error(leak, bare)
		}
	}
	full := card("echo", key, "X-Forwarded-Proto", "https")
	if !strings.Contains(full, "Cooks secretly") || !strings.Contains(full, "Gives back") || !strings.Contains(full, `"url":"https://`) {
		t.Error(full)
	}
}

func TestDoorOffers(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key, nothing := d.connected("dana", 0, "echo"), d.connected("yoav", 0)
	r := d.do("GET", "/offers", key, "")
	if r.status != 200 || !strings.HasPrefix(r.body, `{"actions":[{"agent":"cook","action":"echo","description":"Gives back what it got. ***","input":{`) || strings.Contains(r.body, "Says hi") {
		t.Error(r)
	}
	full := d.do("GET", "/agents/cook/echo/.well-known/agent-card.json", key, "")
	for _, body := range []string{r.body, full.body} {
		if strings.Contains(body, "s3cr3t-key") || !strings.Contains(body, "got. ***") {
			t.Error(body)
		}
	}
	if r := d.do("GET", "/offers", nothing, ""); r.body != `{"actions":[]}`+"\n" {
		t.Error(r)
	}
}

func TestDoorSendLimitAndActivity(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := d.connected("dana", 2, "echo")
	body := strings.Replace(sendBody, "hello", "my key is "+key, 1)
	r := d.do("POST", "/agents/cook/echo", key, body)
	var out struct{ Result struct{ Task a2a.Task } }
	if r.status != 200 || json.Unmarshal([]byte(r.body), &out) != nil || out.Result.Task.Status.State != "TASK_STATE_COMPLETED" {
		t.Fatal(r)
	}
	wait(t, func() bool { return len(d.hub.activity.Last(10)) == 1 })
	if e := d.hub.activity.Last(1)[0]; e.Conn != "dana" || e.Action != "echo" || e.Text != "my key is ***" {
		t.Error(e)
	}
	if b, _ := os.ReadFile(filepath.Join(d.dir, "activity.jsonl")); len(b) == 0 || strings.Contains(string(b), key) {
		t.Error(string(b))
	}
	d.clock.add(time.Minute)
	d.do("POST", "/agents/cook/echo", key, sendBody)
	d.clock.add(time.Millisecond)
	r = d.do("POST", "/agents/cook/echo", key, sendBody)
	if r.status != 429 || r.header.Get("Retry-After") != "3540" || !strings.Contains(r.body, `"jsonrpc":"2.0"`) {
		t.Fatal(r)
	}
	get := `{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"` + out.Result.Task.ID + `"}}`
	for range 3 {
		if r := d.do("POST", "/agents/cook/echo", key, get); r.status != 200 || !strings.Contains(r.body, "COMPLETED") {
			t.Fatal(r)
		}
		if r := d.do("GET", "/offers", key, ""); r.status != 200 {
			t.Fatal(r)
		}
	}
}

func TestDoorBodySize(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := d.connected("dana", 0, "echo")
	sized := func(n int) string { return sendBody + strings.Repeat(" ", n-len(sendBody)) }
	if r := d.do("POST", "/agents/cook/echo", key, sized(1<<20)); r.status != 200 {
		t.Error(r)
	}
	if r := d.do("POST", "/agents/cook/echo", key, sized(1<<20+1)); r.status != 413 {
		t.Error(r)
	}
}

// held starts a request whose body is not sent yet. It has its place once the server asks for the body.
func (d *doorRig) held(path, key, body string) (finish func() reply) {
	d.t.Helper()
	c, br := d.dial()
	io.WriteString(c, "POST "+path+" HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer "+key+"\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: "+strconv.Itoa(len(body))+"\r\n\r\n")
	for _, want := range []string{"HTTP/1.1 100 Continue\r\n", "\r\n"} {
		if line, err := br.ReadString('\n'); err != nil || line != want {
			d.t.Fatal(line, err)
		}
	}
	return func() reply {
		io.WriteString(c, body)
		return answerOf(d.t, br)
	}
}

func TestDoorRequestsInProgress(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	var keys []string
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		keys = append(keys, d.connected(n, 100, "echo"))
	}
	var all []func() reply
	for range 16 {
		all = append(all, d.held("/agents/cook/echo", keys[0], sendBody))
	}
	if r := d.do("GET", "/offers", keys[0], ""); r.status != 429 || r.header.Get("Retry-After") == "" || !strings.HasPrefix(r.body, `{"error":`) {
		t.Error(r)
	}
	if r := d.do("GET", "/offers", keys[1], ""); r.status != 200 {
		t.Error(r)
	}
	for _, k := range keys[1:4] {
		for range 16 {
			all = append(all, d.held("/agents/cook/echo", k, sendBody))
		}
	}
	if r := d.do("GET", "/offers", keys[4], ""); r.status != 429 {
		t.Error("65th:", r)
	}
	if r := d.do("GET", "/offers", "wrong", ""); r.status != 401 {
		t.Error(r)
	}
	all[0]() // one ends, one place is free
	wait(t, func() bool { return d.do("GET", "/offers", keys[4], "").status == 200 })
}

// What is taken back while a request is on its way in is not run.
func TestDoorLooksAgain(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	yes, none := true, []string{}
	for name, take := range map[string]func(conn string){
		"tick":   func(c string) { d.hub.book.Update(c, &none, nil, nil) },
		"paused": func(c string) { d.hub.book.Update(c, nil, nil, &yes) },
		"gone":   func(c string) { d.hub.book.Remove(c) },
		"reload": func(string) { d.hub.agents.Reload("cook") },
	} {
		finish := d.held("/agents/cook/echo", d.connected(name, 0, "echo"), sendBody)
		take(name)
		if r := finish(); r.status != 401 || d.hub.tasks.Running("") != 0 {
			t.Error(name, r)
		}
	}
	if got := d.hub.activity.Last(10); len(got) != 0 {
		t.Error(got)
	}
}

func TestDoorConnect(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	body := func(code, key string) string {
		return `{"invite":"` + code + `","name":"Dana","address":"","key_hash":"` + fingerprint(key) + `","back_invite":"","later":1}`
	}
	code := invited(t, d.hub.book, "dana")
	r := d.do("POST", "/connect", "", body(code, "k"))
	var asked struct{ ID, Wait string }
	if r.status != 202 || json.Unmarshal([]byte(r.body), &asked) != nil || asked.ID == "" || asked.Wait == "" {
		t.Fatal(r)
	}
	status := func(wait string) reply { return d.do("GET", "/connect/status?id="+asked.ID, wait, "") }
	if r := status(asked.Wait); r.status != 200 || r.body != `{"state":"waiting"}`+"\n" {
		t.Error(r)
	}
	for _, w := range []string{"", "wrong"} {
		if r := status(w); r.status != 401 || r.header.Get("WWW-Authenticate") != "Bearer" {
			t.Error(r)
		}
	}
	if _, e := d.hub.book.Confirm(asked.ID, nil, 0); e != nil {
		t.Fatal(e)
	}
	if r := status(asked.Wait); !strings.Contains(r.body, "confirmed") {
		t.Error(r)
	}

	good := invited(t, d.hub.book, "yoav")
	for i, bad := range []string{"", "null", "[]", `{"invite":1}`, body(good, "k2") + strings.Repeat(" ", 16<<10), `{"invite":"` + good + `"}`} {
		if r := d.do("POST", "/connect", "", bad); r.status != 400 || !strings.HasPrefix(r.body, `{"error":{"code":"validation_error"`) || strings.Contains(r.body, good) {
			t.Error(i, r)
		}
	}
	if r := d.do("POST", "/connect", "", body(good, "k2"), "Content-Type", "text/plain"); r.status != 400 {
		t.Error(r)
	}
	for i := 7; i < 30; i++ {
		if r := d.do("POST", "/connect", "", body(code, "k3")); r.status != 403 || !strings.Contains(r.body, `"bad_invite"`) {
			t.Fatal(i, r)
		}
	}
	d.clock.add(500 * time.Millisecond)
	for _, b := range []string{body(code, "k3"), body(good, "k2") + strings.Repeat(" ", 16<<10), `{"invite":"` + good + `"}`, ""} {
		if r := d.do("POST", "/connect", "", b); r.status != 429 || r.header.Get("Retry-After") != "60" {
			t.Fatal(r)
		}
	}
	// a stranger's failures must not keep a friend out
	if r := d.do("POST", "/connect", "", body(good, "k2")); r.status != 202 {
		t.Fatal(r)
	}
	d.clock.add(time.Minute)
	if r := d.do("POST", "/connect", "", body(code, "k3")); r.status != 403 {
		t.Error(r)
	}
}

// Requests that are all on their way in at once are counted one by one.
func TestDoorConnectAtOnce(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	var all []func() reply
	for range 40 {
		all = append(all, d.held("/connect", "", `{"invite":"no","key_hash":"`+fingerprint("k")+`"}`))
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
	r := d.do("POST", "/connect", "", `{"invite":"`+code+`","key_hash":"`+fingerprint("k")+`"}`)
	if r.status != 500 || r.body != `{"error":{"code":"internal_error","message":"the request cannot be filed","fix":"tell the owner of this hub"}}`+"\n" {
		t.Error(r)
	}
}

// The real client of ASK, with the key and the address it stores in reach.json.
func TestDoorAsk(t *testing.T) {
	d := newDoorRig(t)
	key := d.connected("dana", 0, "echo")
	dir := t.TempDir()
	t.Setenv("ACTUM_HUB_DIR", dir)
	if err := peers.Put(dir, peers.Reach{Name: "me", URL: d.s.URL, Key: key}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ask := func(q host.AskRequest) (any, error) { return (&host.Real{}).Ask(ctx, q) }
	if v, err := ask(host.AskRequest{Peer: "me/cook/echo", Text: "soup?"}); err != nil || v != "soup?" {
		t.Error(v, err)
	}
	v, err := ask(host.AskRequest{Peer: "me/cook/echo", Data: json.RawMessage(`{"q":"bread"}`), WantData: true})
	if b, _ := value.Marshal(v); err != nil || string(b) != `"bread"` {
		t.Error(string(b), err)
	}
	if _, err := ask(host.AskRequest{Peer: "me/cook/hi", Text: "hello"}); err == nil || !strings.HasPrefix(err.Error(), "peer_refused") {
		t.Error(err)
	}
}

// A friend's key is their own choice: a short one must not choose what the log hides.
func TestDoorShortKeyIsNotHidden(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	id, _, e := d.hub.book.Ask(invited(t, d.hub.book, "dana"), "", "", fingerprint("e"), "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := d.hub.book.Confirm(id, []string{"cook/echo"}, 0); e != nil {
		t.Fatal(e)
	}
	d.do("POST", "/agents/cook/echo", "e", sendBody)
	wait(t, func() bool { return len(d.hub.activity.Last(1)) == 1 })
	if got := d.hub.activity.Last(1)[0].Text; got != "hello" {
		t.Error(got)
	}
}

// A call that is refused because others are running has run nothing, so it costs nothing.
func TestDoorBusy(t *testing.T) {
	t.Parallel()
	d := newDoorRig(t)
	key := d.connected("dana", 5, "slow", "echo")
	async := strings.Replace(sendBody, `"params":{`, `"params":{"configuration":{"returnImmediately":true},`, 1)
	for range 4 {
		if r := d.do("POST", "/agents/cook/slow", key, async); r.status != 200 {
			t.Fatal(r)
		}
	}
	for range 6 {
		if r := d.do("POST", "/agents/cook/echo", key, sendBody); r.status != 429 || r.header.Get("Retry-After") != "2" || !strings.Contains(r.body, "running") {
			t.Fatal(r)
		}
	}
	close(d.g.h.release)
	wait(t, func() bool { return d.hub.tasks.Running("") == 0 })
	if r := d.do("POST", "/agents/cook/echo", key, sendBody); r.status != 200 {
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

func TestDoorUnreadAnswerGivesThePlaceBack(t *testing.T) {
	shortWrite(t, time.Second) // long enough to fill every place on a busy computer
	d := newDoorRig(t)
	key := d.connected("dana", 100, "echo")
	r := d.do("POST", "/agents/cook/echo", key, strings.Replace(sendBody, "hello", strings.Repeat("a", 20<<10), 1))
	var out struct{ Result struct{ Task a2a.Task } }
	if r.status != 200 || json.Unmarshal([]byte(r.body), &out) != nil {
		t.Fatal(r.status)
	}
	get := `{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"` + out.Result.Task.ID + `"}}`
	conns := make(pipes)
	srv := &http.Server{Handler: d.s.Config.Handler} // the same door: it counts the places
	go srv.Serve(conns)
	t.Cleanup(func() { close(conns); srv.Close() })
	for range heldPerConn {
		ours, theirs := net.Pipe()
		t.Cleanup(func() { ours.Close() })
		conns <- theirs
		io.WriteString(ours, "POST /agents/cook/echo HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer "+key+"\r\nContent-Type: application/json\r\nContent-Length: "+strconv.Itoa(len(get))+"\r\n\r\n"+get)
		if _, err := ours.Read(make([]byte, 1)); err != nil { // the answer has started; the rest is never read
			t.Fatal(err)
		}
	}
	if r := d.do("GET", "/offers", key, ""); r.status != 429 {
		t.Fatal(r)
	}
	wait(t, func() bool { return d.do("GET", "/offers", key, "").status == 200 })
}

func TestDoorWriteWaitIsPerAnswer(t *testing.T) {
	shortWrite(t, 200*time.Millisecond)
	d := newDoorRig(t)
	key := d.connected("dana", 0, "echo", "slow")

	// waiting for a slow action is not writing
	slow := make(chan reply, 1)
	go func() { slow <- d.do("POST", "/agents/cook/slow", key, sendBody) }()
	<-d.g.h.in
	time.Sleep(2 * writeWait)
	close(d.g.h.release)
	if r := <-slow; r.status != 200 || !strings.Contains(r.body, "COMPLETED") {
		t.Error(r)
	}

	// and the next answer on the same socket has its own time, also the server's "100 Continue"
	c, br := d.dial()
	head := "POST /agents/cook/echo HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer " + key + "\r\nContent-Type: application/json\r\nContent-Length: " + strconv.Itoa(len(sendBody)) + "\r\n"
	for range 2 {
		io.WriteString(c, head+"\r\n"+sendBody)
		if r := answerOf(t, br); r.status != 200 {
			t.Fatal(r)
		}
		time.Sleep(2 * writeWait)
	}
	io.WriteString(c, head+"Expect: 100-continue\r\n\r\n")
	for _, want := range []string{"HTTP/1.1 100 Continue\r\n", "\r\n"} {
		if line, err := br.ReadString('\n'); err != nil || line != want {
			t.Fatal(line, err)
		}
	}
	io.WriteString(c, sendBody)
	if r := answerOf(t, br); r.status != 200 {
		t.Error(r)
	}
}
