package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/check"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/serve"
)

const taskProg = `server "s" { description = "S" }

secret KEY

action "hi" {
  description = "Says hi."
  input { q: str = "x" "Q" }
  output = str
  do { caller }
}

action "slow" {
  description = "Waits, then saves."
  input { q: str = "x" "Q" }
  output = str
  do { GET("https://api.test/x").then("v").SAVE("k") }
}

action "echo" {
  description = "Gives back what it got."
  input { q: str = "x" "Q" }
  output = str
  do { input.q }
}

action "many" {
  description = "Waits in several map items at once."
  input { q: str = "x" "Q" }
  output = any
  do { range(3).map(GET("https://api.test/x")) }
}
`

// taskHost holds each GET until release is closed, or until the call's context ends unless deaf.
type taskHost struct {
	host.Host // only what the actions above use
	in        chan struct{}
	release   chan struct{}
	deaf      bool
	boom      bool

	mu    sync.Mutex
	saved []string
}

func (h *taskHost) Getenv(name string) (string, bool) { return "s3cr3t-key", name == "KEY" }

func (h *taskHost) HTTP(ctx context.Context, _ host.HTTPRequest) (*host.HTTPResponse, error) {
	h.mu.Lock()
	boom := h.boom
	h.mu.Unlock()
	if boom {
		panic("kaboom-detail")
	}
	h.in <- struct{}{}
	if h.deaf {
		<-h.release
	} else {
		select {
		case <-h.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &host.HTTPResponse{Status: 200, Body: []byte(`{}`), ContentType: "application/json"}, nil
}

func (h *taskHost) Store() host.Store { return h }

func (h *taskHost) Get(string) (any, bool, error)                { return nil, false, nil }
func (h *taskHost) Lock(context.Context, string) (func(), error) { return func() {}, nil }
func (h *taskHost) Set(k string, _ any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.saved = append(h.saved, k)
	return nil
}

type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type taskClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *taskClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *taskClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type events struct {
	mu  sync.Mutex
	all []Event
}

func (e *events) add(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.all = append(e.all, ev)
}

func (e *events) list() []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Event(nil), e.all...)
}

type rig struct {
	t     *testing.T
	dir   string
	clock *taskClock
	h     *taskHost
	rt    *interp.Runtime
	log   *logBuf
	ev    events
	tasks *Tasks
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "t.act")
	if err := os.WriteFile(path, []byte(taskProg), 0o600); err != nil {
		t.Fatal(err)
	}
	p, errList := program.Load(path)
	if len(errList) == 0 {
		for _, e := range check.Check(p) {
			if !e.Warning {
				errList = append(errList, e)
			}
		}
	}
	if len(errList) > 0 {
		t.Fatal(errList)
	}
	g := &rig{t: t, dir: dir, clock: &taskClock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}, log: &logBuf{},
		h: &taskHost{in: make(chan struct{}, 100), release: make(chan struct{})}}
	g.rt = interp.New(p, g.h)
	g.rt.Log = g.log
	g.open()
	return g
}

func (g *rig) open() {
	g.t.Helper()
	tasks, err := OpenTasks(g.dir, g.clock.now)
	if err != nil {
		g.t.Fatal(err)
	}
	g.tasks = tasks
	g.t.Cleanup(func() { tasks.Close(0) })
}

func (g *rig) of(action, conn string) serve.Backend {
	return g.tasks.For(g.rt, "cook", action, conn, yes, g.ev.add)
}

func yes() bool { return true }

func textMsg(s string) a2a.Message { return a2a.Message{Parts: []a2a.Part{{Text: &s}}} }

func req() *http.Request { return httptest.NewRequest("POST", "/a2a", nil) }

func (g *rig) send(b serve.Backend, now bool) a2a.Task {
	g.t.Helper()
	task, bad := b.Send(req(), textMsg("hello"), now)
	if bad != nil {
		g.t.Fatal(bad)
	}
	return task
}

// wait polls until cond holds.
func wait(t *testing.T, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
	}
}

func get(t *testing.T, b serve.Backend, id string) a2a.Task {
	t.Helper()
	task, ok := b.Get(id)
	if !ok {
		t.Fatalf("task %s not found", id)
	}
	return task
}

func said(task a2a.Task) string {
	b, _ := json.Marshal(task)
	return string(b)
}

func (g *rig) files() []string {
	got, err := filepath.Glob(filepath.Join(g.dir, "tasks", "*"))
	if err != nil {
		g.t.Fatal(err)
	}
	return got
}

func TestTaskSendAndGet(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("hi", "dana")
	done := g.send(b, false)
	if done.Status.State != "TASK_STATE_COMPLETED" || len(done.Artifacts) != 1 || *done.Artifacts[0].Parts[1].Text != "dana" {
		t.Fatalf("%s", said(done))
	}
	if got := get(t, b, done.ID); said(got) != said(done) {
		t.Fatalf("kept %s", said(got))
	}
	ev := g.ev.list()
	if len(ev) != 1 || ev[0].State != "COMPLETED" || ev[0].Conn != "dana" || ev[0].Agent != "cook" || ev[0].Action != "hi" || ev[0].Text != "hello" {
		t.Fatalf("%+v", ev)
	}

	slow := g.of("slow", "dana")
	task := g.send(slow, true)
	if task.Status.State != "TASK_STATE_WORKING" || g.tasks.Running("dana") != 1 {
		t.Fatalf("%s, running %d", said(task), g.tasks.Running("dana"))
	}
	close(g.h.release)
	wait(t, func() bool { return get(t, slow, task.ID).Status.State == "TASK_STATE_COMPLETED" })
	if got := get(t, slow, task.ID); len(got.Artifacts) != 1 {
		t.Fatalf("%s", said(got))
	}
	wait(t, func() bool { return len(g.ev.list()) == 2 })
	g.open() // the result outlives the hub
	if got := get(t, g.of("slow", "dana"), task.ID); got.Status.State != "TASK_STATE_COMPLETED" {
		t.Fatalf("%s", said(got))
	}
}

func TestTaskBelongsToItsOwner(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	task := g.send(g.of("slow", "dana"), true)
	others := []serve.Backend{g.of("slow", "eve"), g.of("hi", "dana"), g.tasks.For(g.rt, "maid", "slow", "dana", yes, g.ev.add)}
	for i, b := range others {
		if _, ok := b.Get(task.ID); ok {
			t.Errorf("%d: got another's task", i)
		}
		if _, bad := b.Cancel(task.ID); bad == nil || bad.Code != serve.RPCNoTask || bad.Message != "there is no task with this id" {
			t.Errorf("%d: cancel = %v", i, bad)
		}
		m := textMsg("x")
		m.ContextID = task.ContextID
		if _, bad := b.Send(req(), m, true); bad == nil || bad.Code != serve.RPCParams {
			t.Errorf("%d: another's context = %v", i, bad)
		}
	}
	if got := get(t, g.of("slow", "dana"), task.ID); got.Status.State != "TASK_STATE_WORKING" {
		t.Fatalf("%s", said(got))
	}
	for _, id := range []string{"../hub", "x.json", "", "..", strings.Repeat("a", 26)} {
		if _, ok := g.of("slow", "dana").Get(id); ok {
			t.Errorf("Get(%q)", id)
		}
		if _, bad := g.of("slow", "dana").Cancel(id); bad == nil || bad.Code != serve.RPCNoTask {
			t.Errorf("Cancel(%q) = %v", id, bad)
		}
	}
}

func TestTaskContextAndTaskID(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("hi", "dana")
	first := g.send(b, false)
	m := textMsg("again")
	m.ContextID = first.ContextID
	second, bad := b.Send(req(), m, false)
	if bad != nil || second.ContextID != first.ContextID || second.ID == first.ID {
		t.Fatalf("%v %s", bad, said(second))
	}
	g.open() // the index of contexts is filled from the files
	if _, bad := g.of("hi", "dana").Send(req(), m, false); bad != nil {
		t.Fatal(bad)
	}
	m.ContextID = "made-up"
	if _, bad := g.of("hi", "dana").Send(req(), m, false); bad == nil || bad.Code != serve.RPCParams {
		t.Fatalf("made up context = %v", bad)
	}
	var texts []string
	for _, id := range []string{first.ID, "nothing"} {
		m := textMsg("x")
		m.TaskID = id
		_, bad := g.of("hi", "dana").Send(req(), m, false)
		if bad == nil || bad.Code != serve.RPCUnsupported {
			t.Fatalf("taskId = %v", bad)
		}
		texts = append(texts, bad.Message)
	}
	if texts[0] != texts[1] {
		t.Fatal(texts)
	}
}

func TestTaskCancel(t *testing.T) {
	t.Parallel()
	for _, deaf := range []bool{false, true} {
		g := newRig(t)
		g.h.deaf = deaf
		b := g.of("slow", "dana")
		var waited a2a.Task
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			waited, _ = b.Send(req(), textMsg("hello"), false)
		}()
		<-g.h.in
		id := strings.TrimSuffix(filepath.Base(g.files()[0]), ".json")
		task, bad := b.Cancel(id)
		if bad != nil || task.Status.State != "TASK_STATE_CANCELED" {
			t.Fatalf("%v %s", bad, said(task))
		}
		<-returned // the waiting caller is answered even if the action does not stop
		if waited.Status.State != "TASK_STATE_CANCELED" {
			t.Fatalf("waited: %s", said(waited))
		}
		if _, bad := b.Cancel(id); bad == nil || bad.Code != serve.RPCNotCancelable {
			t.Fatalf("second cancel = %v", bad)
		}
		if deaf {
			close(g.h.release)
		}
		wait(t, func() bool { return g.tasks.Running("dana") == 0 })
		if got := get(t, b, id); got.Status.State != "TASK_STATE_CANCELED" || got.Artifacts != nil {
			t.Fatalf("%s", said(got))
		}
		if len(g.h.saved) != 0 {
			t.Errorf("deaf=%v: saved %v after the cancel", deaf, g.h.saved)
		}
		if ev := g.ev.list(); len(ev) != 1 || ev[0].State != "CANCELED" {
			t.Fatalf("%+v", ev)
		}
	}
}

func TestTaskLimits(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.h.deaf = true
	var first a2a.Task
	for i := range 4 {
		task := g.send(g.of("slow", "c0"), true)
		if i == 0 {
			first = task
		}
	}
	busy := func(conn string) {
		t.Helper()
		if _, bad := g.of("slow", conn).Send(req(), textMsg("x"), true); bad != ErrBusy {
			t.Fatalf("%s: %v, want busy", conn, bad)
		}
	}
	for range 4 { // a call that is cancelled before its action has begun ends at once
		<-g.h.in
	}
	busy("c0")
	if _, bad := g.of("slow", "c0").Cancel(first.ID); bad != nil {
		t.Fatal(bad)
	}
	busy("c0") // the cancelled action has not ended
	for _, conn := range []string{"c1", "c2", "c3"} {
		for range 4 {
			g.send(g.of("slow", conn), true)
		}
	}
	files := len(g.files())
	busy("c4")
	if got := len(g.files()); got != files || files != 16 {
		t.Fatalf("files %d then %d", files, got)
	}

	// through the protocol it is HTTP 429
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/a2a", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"text":"x"}]}}}`))
	r.Header.Set("Content-Type", "application/json")
	serve.A2AHandler(g.rt, g.of("slow", "c4"), 1<<20).ServeHTTP(w, r)
	if body, _ := io.ReadAll(w.Body); w.Code != http.StatusTooManyRequests || !strings.Contains(string(body), ErrBusy.Message) {
		t.Fatalf("%d %s", w.Code, body)
	}
	close(g.h.release)
	wait(t, func() bool { return g.tasks.Running("") == 0 })
	g.send(g.of("slow", "c0"), false)
}

func TestTaskLeftoversAndAge(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	folder := filepath.Join(g.dir, "tasks")
	put := func(id, state string, at time.Time, context string) {
		data, _ := json.Marshal(keptTask{Conn: "dana", Agent: "cook", Action: "slow", Task: a2a.Task{ID: id, ContextID: context,
			Status: a2a.Status{State: state, Timestamp: at.Format(time.RFC3339)}}})
		if err := os.WriteFile(filepath.Join(folder, id+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	id := func(c string) string { return strings.Repeat(c, 26) }
	put(id("A"), "TASK_STATE_WORKING", g.clock.now().Add(-time.Hour), "ctx")
	put(id("B"), "TASK_STATE_COMPLETED", g.clock.now().Add(-8*24*time.Hour), "old")
	put(id("C"), "TASK_STATE_COMPLETED", g.clock.now().Add(-6*24*time.Hour), "young")
	for name, data := range map[string]string{id("D") + ".json": `{"conn":`, id("E") + ".json": `null`, "notes.txt": "x",
		id("F") + ".json": `{"conn":"dana","agent":"cook","action":"slow","task":{"id":"` + id("A") + `"}}`, id("A") + ".json-1.tmp": "half"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(folder, id("G")+".json"), 0o700); err != nil {
		t.Fatal(err)
	}
	g.open()
	b := g.of("slow", "dana")
	got := get(t, b, id("A"))
	if got.Status.State != "TASK_STATE_FAILED" || !strings.Contains(said(got), "the hub was restarted") || len(g.h.in) != 0 {
		t.Fatalf("%s", said(got))
	}
	if data, _ := os.ReadFile(filepath.Join(folder, id("A")+".json")); !strings.Contains(string(data), "TASK_STATE_FAILED") {
		t.Fatalf("on disk: %s", data)
	}
	for _, c := range []string{"B", "D", "E", "F", "G"} {
		if _, ok := b.Get(id(c)); ok {
			t.Errorf("%s is served", c)
		}
	}
	gone := func(name string) bool {
		_, err := os.Stat(filepath.Join(folder, name))
		return os.IsNotExist(err)
	}
	if !gone(id("B")+".json") || gone(id("C")+".json") || !gone(id("A")+".json-1.tmp") {
		t.Fatal(g.files())
	}

	// while running, the next message cleans, but not a running task
	running := g.send(b, true)
	g.clock.add(8 * 24 * time.Hour)
	g.send(g.of("hi", "dana"), false)
	wait(t, func() bool { return gone(id("C")+".json") && gone(id("A")+".json") })
	if get(t, b, running.ID).Status.State != "TASK_STATE_WORKING" {
		t.Fatal("the running task was removed")
	}
}

func TestTaskPanic(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.h.boom = true
	for _, action := range []string{"slow", "many"} { // many panics on map's own goroutines
		b := g.of(action, "dana")
		task := g.send(b, false)
		if task.Status.State != "TASK_STATE_FAILED" || strings.Contains(said(task), "kaboom") || !strings.Contains(said(task), "internal_error") {
			t.Fatalf("%s: %s", action, said(task))
		}
	}
	if !strings.Contains(g.log.String(), "kaboom-detail") {
		t.Fatalf("log %q", g.log.String())
	}
	g.h.mu.Lock()
	g.h.boom = false
	g.h.mu.Unlock()
	close(g.h.release)
	if task := g.send(g.of("slow", "dana"), false); task.Status.State != "TASK_STATE_COMPLETED" {
		t.Fatalf("%s", said(task))
	}
}

func TestTaskSaveFails(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("slow", "dana")
	folder := filepath.Join(g.dir, "tasks")
	task := g.send(b, true)
	<-g.h.in
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if _, bad := b.Send(req(), textMsg("x"), true); bad == nil || bad.Code != serve.RPCInternal {
		t.Fatalf("unsaved start = %v", bad)
	}
	if g.tasks.Running("") != 1 {
		t.Fatal("a slot was kept for a task that never started")
	}
	close(g.h.release)
	wait(t, func() bool { got, ok := b.Get(task.ID); return ok && got.Status.State == "TASK_STATE_COMPLETED" })
	if len(g.h.in) != 0 {
		t.Fatal("the refused action ran")
	}
}

func TestTaskCancelAll(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	a := g.send(g.of("slow", "dana"), true)
	other := g.tasks.For(g.rt, "maid", "slow", "dana", yes, g.ev.add)
	c := g.send(other, true)
	d := g.send(g.of("slow", "eve"), true)
	g.tasks.CancelAll("dana", "cook")
	state := func(conn, id string) string { return get(t, g.of("slow", conn), id).Status.State }
	if state("dana", a.ID) != "TASK_STATE_CANCELED" || get(t, other, c.ID).Status.State != "TASK_STATE_WORKING" || state("eve", d.ID) != "TASK_STATE_WORKING" {
		t.Fatal("cancelled the wrong ones")
	}
	g.tasks.CancelAll("", "maid")
	g.tasks.CancelAll("eve", "")
	if get(t, other, c.ID).Status.State != "TASK_STATE_CANCELED" || state("eve", d.ID) != "TASK_STATE_CANCELED" || len(g.ev.list()) != 3 {
		t.Fatalf("%+v", g.ev.list())
	}
}

func TestTaskClose(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("slow", "dana")
	task := g.send(b, true)
	g.tasks.Close(10 * time.Millisecond)
	got := get(t, b, task.ID)
	if got.Status.State != "TASK_STATE_FAILED" || !strings.Contains(said(got), "the hub was stopped") || g.tasks.Running("") != 0 {
		t.Fatalf("%s", said(got))
	}
	if _, bad := b.Send(req(), textMsg("x"), true); bad == nil {
		t.Fatal("accepted after Close")
	}
	if ev := g.ev.list(); len(ev) != 1 || ev[0].State != "FAILED" {
		t.Fatalf("%+v", ev)
	}

	// a task that ends within the wait keeps its result
	g = newRig(t)
	b = g.of("slow", "dana")
	task = g.send(b, true)
	time.AfterFunc(10*time.Millisecond, func() { close(g.h.release) })
	g.tasks.Close(time.Second)
	if got := get(t, b, task.ID); got.Status.State != "TASK_STATE_COMPLETED" {
		t.Fatalf("%s", said(got))
	}
}

// Cancel and the end of the action meet: one decides, once.
func TestTaskCancelRacesTheEnd(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("hi", "dana")
	for range 30 {
		task, bad := b.Send(req(), textMsg("x"), true)
		if bad == ErrBusy {
			continue
		}
		cancelled, bad := b.Cancel(task.ID)
		wait(t, func() bool { return g.tasks.Running("") == 0 })
		wait(t, func() bool { return get(t, b, task.ID).Status.State != "TASK_STATE_WORKING" })
		want := "TASK_STATE_COMPLETED"
		if bad == nil {
			want = cancelled.Status.State
		}
		if got := get(t, b, task.ID).Status.State; got != want {
			t.Fatalf("%s, want %s", got, want)
		}
	}
	g.tasks.Close(time.Second)
	if n := len(g.ev.list()); n != len(g.files()) {
		t.Fatalf("%d events for %d tasks", n, len(g.files()))
	}
}

// The event's text is what was sent, without the runtime's secrets.
func TestTaskEventText(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("hi", "dana")
	if _, bad := b.Send(req(), textMsg("my s3cr3t-key"), false); bad != nil {
		t.Fatal(bad)
	}
	if _, bad := b.Send(req(), a2a.Message{Parts: []a2a.Part{{Data: json.RawMessage(`{"q": "s3cr3t-key"}`)}}}, false); bad != nil {
		t.Fatal(bad)
	}
	ev := g.ev.list()
	if ev[0].Text != "my ***" || ev[1].Text != `{"q":"***"}` {
		t.Fatalf("%+v", ev)
	}
}
