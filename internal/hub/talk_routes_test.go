package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var talkRoutes = [][2]string{
	{"POST", "/api/sessions"}, {"DELETE", "/api/sessions/claude:a"}, {"POST", "/api/sessions/claude:a/mark"},
	{"POST", "/api/sessions/claude:a/send"}, {"POST", "/api/sessions/claude:a/ack"}, {"POST", "/api/sessions/claude:a/claim"}, {"GET", "/api/sessions/claude:a/wait"},
	{"GET", "/api/sessions/claude:a/messages"}, {"POST", "/api/talks/x/allow"}, {"POST", "/api/talks/x/each"},
	{"POST", "/api/talks/x/refuse"}, {"POST", "/api/talks/x/pause"}, {"POST", "/api/talks/x/go_on"}, {"POST", "/api/talks/x/write"}, {"POST", "/api/talks/x/delivery"}, {"POST", "/api/hold"},
	{"POST", "/api/talks/x/take_back"}, {"POST", "/api/talks/x/ask"},
}

func TestTalkRoutesNeedTheKey(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	key := c.connected("dana", 0, "echo")
	for _, r := range talkRoutes {
		c.want(401, r[0], r[1], "{}", "X-Ostio-Hub", "")
		c.want(401, r[0], r[1], "{}", "X-Ostio-Hub", "wrong")
		if got := c.do(r[0], r[1], key, "{}"); got.status != 404 {
			t.Error("the agents' door:", r, got.status, got.body)
		}
	}
}

// servedRig is a control rig on a real port, with a client of it, and what was pushed to Antigravity sessions.
func servedRig(t *testing.T) (*controlRig, *Client, chan string) {
	t.Helper()
	c := newControlRig(t)
	pushed := make(chan string, 16)
	c.hub.talks.push = func(_ context.Context, _ Push, text string) error { pushed <- text; return nil }
	s := httptest.NewUnstartedServer(nil)
	_, port, _ := strings.Cut(s.Listener.Addr().String(), ":")
	c.hub.port, _ = strconv.Atoi(port)
	s.Config.Handler = c.hub.control()
	s.Start()
	t.Cleanup(s.Close)
	t.Cleanup(c.hub.talks.Close) // first, so that no held wait keeps the server open
	return c, &Client{s.URL, c.hub.key, noRedirect(clientWait)}, pushed
}

// A screen shows its button only when the state has the field, so it is there also while nothing is on hold.
func TestHoldRoute(t *testing.T) {
	t.Parallel()
	_, c, _ := servedRig(t)
	hold := func() any {
		t.Helper()
		var v map[string]any
		if e := c.call("GET", "/api/state", nil, &v); e != nil {
			t.Fatal(e)
		}
		return v["hold"]
	}
	if got := hold(); got != false {
		t.Fatal(got)
	}
	if e := c.call("POST", "/api/hold", map[string]any{"on": true}, nil); e != nil || hold() != true {
		t.Fatal(e, hold())
	}
	for _, bad := range []map[string]any{{}, {"on": nil}, {"on": "no"}} { // a form that says nothing must not release
		if e := c.call("POST", "/api/hold", bad, nil); code(e) != "validation_error" || hold() != true {
			t.Fatal(bad, e, hold())
		}
	}
	if e := c.call("POST", "/api/hold", map[string]any{"on": false}, nil); e != nil || hold() != false {
		t.Fatal(e, hold())
	}
}

func TestTakeBackAndAskRoutes(t *testing.T) {
	t.Parallel()
	rig, c, _ := servedRig(t)
	tt := talkTest{Talks: rig.hub.talks, t: t}
	a := tt.claude("a")
	tt.claude("b")
	r := tt.asked(a, "b", "hello")
	tt.answer(r.Talk, "allow")
	path := "/api/talks/" + r.Talk
	talk := func() map[string]any {
		t.Helper()
		var v struct{ Talks []map[string]any }
		if e := c.call("GET", "/api/state", nil, &v); e != nil {
			t.Fatal(e)
		}
		return v.Talks[0]
	}
	if k := talk(); k["allowed"] != true || k["allowed_at"] == nil {
		t.Fatal(k)
	}
	if e := c.call("POST", path+"/ask", map[string]any{"each_time": true}, nil); e != nil || talk()["each_time"] != true {
		t.Fatal(e, talk())
	}
	if e := c.call("POST", path+"/ask", map[string]any{}, nil); code(e) != "validation_error" || talk()["each_time"] != true {
		t.Fatal(e, talk())
	}
	if e := c.call("POST", path+"/take_back", map[string]any{}, nil); e != nil {
		t.Fatal(e)
	}
	if k := talk(); k["allowed"] != false || k["allowed_at"] != nil || k["state"] != "asked" {
		t.Fatal(k)
	}
}

// The app finds its own terminal again by this id, whatever name the agent shared itself under.
func TestStateNamesTheTerminalOfASession(t *testing.T) {
	t.Parallel()
	_, c, _ := servedRig(t)
	terminal := func() any {
		t.Helper()
		var v struct{ Sessions []map[string]any }
		if e := c.call("GET", "/api/state", nil, &v); e != nil {
			t.Fatal(e)
		}
		return v.Sessions[0]["terminal"]
	}
	s := Session{ID: "claude:a", Agent: "Claude Code", Name: "one", Terminal: "term-1\x1b"}
	if e := c.Share(s); e != nil || terminal() != "term-1" {
		t.Fatal(e, terminal())
	}
	s.Terminal = "" // shared again from somewhere else
	if e := c.Share(s); e != nil || terminal() != nil {
		t.Fatal(e, terminal())
	}
}

func TestTalkOverTheClient(t *testing.T) {
	t.Parallel()
	rig, c, pushed := servedRig(t)
	state := func() State {
		t.Helper()
		s, e := c.State()
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	raw := func() string {
		t.Helper()
		var v json.RawMessage
		if e := c.call("GET", "/api/state", nil, &v); e != nil {
			t.Fatal(e)
		}
		return string(v)
	}
	if s := raw(); !strings.Contains(s, `"sessions":[]`) || !strings.Contains(s, `"talks":[]`) {
		t.Fatal(s)
	}

	const a, b = "claude:a b", "claude:two"
	for _, s := range []Session{{ID: a, Agent: "Claude Code", Name: "one"}, {ID: b, Agent: "Claude Code", Name: "two"}} {
		if e := c.Share(s); e != nil {
			t.Fatal(e)
		}
		if e := c.Mark(s.ID, "idle", false); e != nil {
			t.Fatal(e)
		}
	}
	if s := state(); len(s.Sessions) != 2 || s.Sessions[0].Status != "idle" || len(s.Talks) != 0 {
		t.Fatalf("%+v", s)
	}

	r, e := c.SendMessage(a, "two", "hello")
	if e != nil || r.State != "waiting" || r.Talk == "" || r.Message == "" {
		t.Fatal(r, e)
	}
	if e := c.call("POST", "/api/talks/"+r.Talk+"/take_back", nil, nil); e != nil {
		t.Fatal(e)
	}
	if s := state(); len(s.Talks) != 1 || s.Talks[0].State != "asked" || s.Talks[0].Messages[0].State != "held" {
		t.Fatalf("%+v", s.Talks)
	}
	if e := c.Answer(r.Talk, "allow", []string{r.Message}); e != nil {
		t.Fatal(e)
	}
	if s := state(); s.Talks[0].State != "open" || s.Talks[0].Messages[0].State != "waiting" {
		t.Fatalf("%+v", s.Talks)
	}
	n, again, e := c.WaitMessage(context.Background(), b)
	if e != nil || n != 1 || again {
		t.Fatal(n, again, e)
	}
	list, e := c.Take(b)
	if e != nil || len(list) != 1 || list[0].Text != "hello" || list[0].From != "one" {
		t.Fatal(list, e)
	}
	if e := c.Ack(b, []string{list[0].ID}); e != nil {
		t.Fatal(e)
	}
	if s := state(); s.Talks[0].Messages[0].State != "read" {
		t.Fatalf("%+v", s.Talks)
	}
	if list, e := c.Take(b); e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	if e := c.Write(r.Talk, "from me"); e != nil {
		t.Fatal(e)
	}
	if list, e := c.Take(a); e != nil || len(list) != 1 || list[0].From != "" {
		t.Fatal(list, e)
	}
	if e := c.Answer(r.Talk, "pause", nil); e != nil {
		t.Fatal(e)
	}

	// each refusal has its code and its status
	status := func(code string, want int, method, path, body string) {
		t.Helper()
		var send io.Reader
		if body != "" {
			send = strings.NewReader(body)
		}
		q, _ := http.NewRequest(method, c.base+path, send)
		q.Header.Set("X-Ostio-Hub", c.key)
		q.Header.Set("Content-Type", "application/json")
		resp, err := c.http.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want || !strings.Contains(string(got), `"`+code+`"`) {
			t.Error(method, path, resp.StatusCode, string(got), "want", want, code)
		}
	}
	status("talk_paused", 409, "POST", "/api/sessions/claude:two/send", `{"to":"one","text":"x"}`)
	status("unknown_session", 404, "POST", "/api/sessions/claude:two/send", `{"to":"nobody","text":"x"}`)
	status("not_shared", 404, "DELETE", "/api/sessions/claude:nobody", "")
	status("validation_error", 400, "POST", "/api/talks/"+r.Talk+"/nonsense", "")
	if e := c.Answer(r.Talk, "refuse", nil); e != nil {
		t.Fatal(e)
	}
	status("talk_refused", 409, "POST", "/api/sessions/claude:two/send", `{"to":"one","text":"x"}`)

	// what the hub writes to an Antigravity session with never comes back
	secret := Push{Address: "127.0.0.1:9", Token: "tok-s3cr3t", Conversation: "conv1"}
	if e := c.Share(Session{ID: "antigravity:conv1", Agent: "Antigravity", Name: "gravity", Push: &secret}); e != nil {
		t.Fatal(e)
	}
	r2, e := c.SendMessage(a, "gravity", "look")
	if e != nil {
		t.Fatal(e)
	}
	if e := c.Answer(r2.Talk, "allow", []string{r2.Message}); e != nil {
		t.Fatal(e)
	}
	select {
	case text := <-pushed:
		if !strings.Contains(text, "look") {
			t.Error(text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing is pushed")
	}
	if s := raw(); strings.Contains(s, secret.Token) || strings.Contains(s, secret.Address+`"`) { // the quote: the door can have a port that starts with 9
		t.Error("a secret is shown:", s)
	}
	bad := secret
	bad.Address = "evil.example:9"
	if e := c.Share(Session{ID: "antigravity:conv2", Name: "gravity_two", Push: &bad}); e == nil || strings.Contains(e.Error()+e.Fix, secret.Token) || strings.Contains(e.Error()+e.Fix, "evil") {
		t.Error(e)
	}

	if e := c.Unshare(a); e != nil {
		t.Fatal(e)
	}
	if s := state(); len(s.Sessions) != 2 {
		t.Fatalf("%+v", s.Sessions)
	}
	if _, err := os.Stat(filepath.Join(rig.dir, "talks.json")); err != nil {
		t.Error(err)
	}
}

func TestStateShowsTheLastMessages(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	for _, name := range []string{"one", "two"} {
		if e := c.hub.talks.Share(Session{ID: "claude:" + name, Name: name}); e != nil {
			t.Fatal(e)
		}
	}
	r, e := c.hub.talks.Send("claude:one", "two", "first")
	if e != nil {
		t.Fatal(e)
	}
	if e := c.hub.talks.TakeBack(r.Talk); e != nil {
		t.Fatal(e)
	}
	for i := range 105 {
		if e := c.hub.talks.Write(r.Talk, "m"+strconv.Itoa(i)); e != nil {
			t.Fatal(e)
		}
	}
	// a yes releases every held message before the one it names, so a held one is never cut off
	if list := c.hub.state().Talks[0].Messages; len(list) != 106 || list[0].State != "held" {
		t.Fatal(len(list), list[0].Text)
	}
	if e := c.hub.talks.Answer(r.Talk, "allow", []string{r.Message}); e != nil {
		t.Fatal(e)
	}
	list := c.hub.state().Talks[0].Messages
	if len(list) != 100 || list[0].Text != "m5" || list[99].Text != "m104" {
		t.Fatal(len(list), list[0].Text)
	}
}

// setWaitSlice must come before servedRig: its cleanup then runs after the server has closed, and nothing reads
// waitSlice while it changes. The test must not be parallel.
func setWaitSlice(t *testing.T, d time.Duration) {
	old := waitSlice
	t.Cleanup(func() { waitSlice = old })
	waitSlice = d
}

func TestWaitAsksAgain(t *testing.T) {
	setWaitSlice(t, 10*time.Millisecond)
	rig, c, _ := servedRig(t)
	talks := rig.hub.talks
	for _, name := range []string{"one", "two"} {
		if e := talks.Share(Session{ID: "claude:" + name, Name: name}); e != nil {
			t.Fatal(e)
		}
		talks.Mark("claude:"+name, "idle", false)
	}
	// several slices pass before there is something to get
	go func() {
		time.Sleep(5 * waitSlice)
		r, e := talks.Send("claude:one", "two", "hello")
		if e == nil {
			e = talks.Answer(r.Talk, "allow", []string{r.Message})
		}
		if e != nil {
			t.Error(e)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if n, again, e := c.WaitMessage(ctx, "claude:two"); n != 1 || again || e != nil {
		t.Fatal(n, again, e)
	}
	if n, again, e := c.WaitMessage(ctx, "claude:nobody"); n != 0 || !again || e != nil {
		t.Fatal(n, again, e)
	}
	// the end of ctx ends the wait, and the hub forgets it
	short, stop := context.WithTimeout(context.Background(), 5*waitSlice)
	defer stop()
	if n, again, e := c.WaitMessage(short, "claude:one"); n != 0 || again || e != nil {
		t.Fatal(n, again, e)
	}
}

func TestWaitLetsGo(t *testing.T) {
	setWaitSlice(t, time.Minute) // only the caller's leaving can end the wait
	rig, c, _ := servedRig(t)
	talks := rig.hub.talks
	if e := talks.Share(Session{ID: "claude:one", Name: "one"}); e != nil {
		t.Fatal(e)
	}
	talks.Mark("claude:one", "idle", false)
	gone, leave := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); _, _, _ = c.WaitMessage(gone, "claude:one") }()
	attached := func(want bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			talks.mu.Lock()
			has := talks.waits["claude:one"] != nil
			talks.mu.Unlock()
			if has == want {
				return
			}
			if time.Now().After(end) {
				t.Fatal("attached:", has)
			}
		}
	}
	attached(true)
	leave()
	<-ended
	attached(false)
}

func TestWaitEndsWithTheHub(t *testing.T) {
	dir := hubDir(t)
	t.Chdir(t.TempDir())
	r := start(t, dir, Options{})
	c := r.client()
	if e := c.Share(Session{ID: "claude:a", Name: "one"}); e != nil {
		t.Fatal(e)
	}
	got := make(chan string, 1)
	go func() {
		n, again, e := c.WaitMessage(context.Background(), "claude:a")
		if e == nil {
			got <- "no error: " + strconv.Itoa(n) + " " + strconv.FormatBool(again)
			return
		}
		got <- e.Code
	}()
	time.Sleep(200 * time.Millisecond) // until the hub holds it
	began := time.Now()
	r.cancel()
	select {
	case code := <-got:
		if code != "hub_not_running" || time.Since(began) > stopLimit {
			t.Fatal(code, time.Since(began))
		}
	case <-time.After(stopLimit):
		t.Fatal("the wait goes on")
	}
}

func TestHubWithoutAgents(t *testing.T) {
	dir := hubDir(t)
	t.Chdir(t.TempDir())
	r := start(t, dir, Options{})
	s, e := r.client().State()
	if e != nil || s.Agents == nil || len(s.Agents) != 0 || !strings.Contains(r.out.String(), "Agents: none") {
		t.Fatal(s, e, r.out)
	}
	r.stop()
	// a named folder without an agent is still a mistake
	empty := t.TempDir()
	if e := Run(context.Background(), Options{Files: []string{empty}, Port: freePort(t), Out: io.Discard}); e == nil || e.Code != "not_found" || !strings.Contains(e.Message, empty) {
		t.Fatal(e)
	}
}

func TestClaimAndDeliveryOverClient(t *testing.T) {
	t.Parallel()
	_, c, _ := servedRig(t)
	const a, b = "claude:a", "claude:b"
	for _, s := range []Session{{ID: a, Agent: "Claude Code", Name: "one"}, {ID: b, Agent: "Claude Code", Name: "two"}} {
		if e := c.Share(s); e != nil {
			t.Fatal(e)
		}
		if e := c.Mark(s.ID, "idle", false); e != nil {
			t.Fatal(e)
		}
	}
	r, e := c.SendMessage(a, "two", "first")
	if e != nil {
		t.Fatal(e)
	}
	if e := c.Answer(r.Talk, "allow", []string{r.Message}); e != nil {
		t.Fatal(e)
	}
	if e := c.Ack(b, []string{r.Message}); e != nil {
		t.Fatal(e)
	}
	if e := c.SetAfterTurnOnly(r.Talk, true); e != nil {
		t.Fatal(e)
	}
	if _, e := c.SendMessage(a, "two", "second"); e != nil {
		t.Fatal(e)
	}
	if got, e := c.Claim(context.Background(), b, 0, true); e != nil || len(got.Messages) != 0 {
		t.Fatalf("expected empty mid-task claim when AfterTurnOnly=true: %+v %v", got, e)
	}
	if e := c.SetAfterTurnOnly(r.Talk, false); e != nil {
		t.Fatal(e)
	}
	got, e := c.Claim(context.Background(), b, 0, true)
	if e != nil || got.Session != "two" || len(got.Messages) != 1 || got.Messages[0].Text != "second" {
		t.Fatalf("expected mid-task claim after toggle: %+v %v", got, e)
	}
	// Second concurrent claim gets nothing
	if again, e := c.Claim(context.Background(), b, 0, true); e != nil || len(again.Messages) != 0 {
		t.Fatalf("expected second claim empty while leased: %+v %v", again, e)
	}
	if e := c.Ack(b, []string{got.Messages[0].ID}); e != nil {
		t.Fatal(e)
	}
}
