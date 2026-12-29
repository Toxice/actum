package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/serve"
)

func TestTaskNotAllowed(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.tasks.For(g.rt, "cook", "slow", "dana", func() bool { return false }, g.ev.add)
	_, bad := b.Send(req(), textMsg("x"), true)
	if bad == nil || bad.Status != http.StatusUnauthorized {
		t.Fatalf("%v", bad)
	}
	if len(g.files()) != 0 || g.tasks.Running("") != 0 || len(g.h.in) != 0 {
		t.Fatal("a refused call left something")
	}
}

// slowDisk holds the first write of a task of dana until release is closed, then returns err or writes.
type slowDisk struct {
	id      chan string
	release chan struct{}
	err     error
	once    sync.Once
}

func (g *rig) slowDisk(err error) *slowDisk {
	d := &slowDisk{id: make(chan string, 1), release: make(chan struct{}), err: err}
	g.tasks.replace = func(path string, b []byte, perm os.FileMode) error {
		var first bool
		if strings.Contains(string(b), `"conn":"dana"`) {
			d.once.Do(func() { first = true })
		}
		if first {
			d.id <- strings.TrimSuffix(filepath.Base(path), ".json")
			<-d.release
			if d.err != nil {
				return d.err
			}
		}
		return disk.Replace(path, b, perm)
	}
	return d
}

type sent struct {
	task a2a.Task
	bad  *serve.RPCError
}

func sendAsync(b serve.Backend) chan sent {
	out := make(chan sent, 1)
	go func() {
		task, bad := b.Send(req(), textMsg("x"), true)
		out <- sent{task, bad}
	}()
	return out
}

// A slow write holds up nobody else, and a task that ends before it was saved never runs.
func TestTaskSlowSave(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stop  func(*Tasks)
		state string
	}{
		"cancel all": {func(x *Tasks) { x.CancelAll("dana", "") }, "TASK_STATE_CANCELED"},
		"close":      {func(x *Tasks) { x.Close(0) }, "TASK_STATE_FAILED"},
	} {
		g := newRig(t)
		d := g.slowDisk(nil)
		b := g.of("slow", "dana")
		out := sendAsync(b)
		id := <-d.id
		other := g.send(g.of("hi", "eve"), false)
		get(t, g.of("hi", "eve"), other.ID)
		if g.tasks.Running("dana") != 1 {
			t.Fatal(name, "no slot reserved")
		}
		stopped := make(chan struct{})
		go func() { c.stop(g.tasks); close(stopped) }()
		// the decision is visible while the disk is still busy
		wait(t, func() bool { g.tasks.mu.Lock(); defer g.tasks.mu.Unlock(); return g.tasks.live[id] == nil })
		if got := get(t, b, id); got.Status.State != c.state {
			t.Fatal(name, said(got))
		}
		close(d.release)
		got := <-out
		<-stopped
		if got.bad != nil || got.task.Status.State != c.state {
			t.Fatalf("%s: %v %s", name, got.bad, said(got.task))
		}
		wait(t, func() bool { return g.tasks.Running("") == 0 })
		data, _ := os.ReadFile(filepath.Join(g.dir, "tasks", id+".json"))
		if len(g.h.in) != 0 || !strings.Contains(string(data), c.state) {
			t.Fatalf("%s: ran=%d file=%s", name, len(g.h.in), data)
		}
	}
}

// A hub closed during the save, before Close has failed anything, still does not run the action.
func TestTaskClosedDuringSave(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	d := g.slowDisk(nil)
	out := sendAsync(g.of("slow", "dana"))
	<-d.id
	stopped := make(chan struct{})
	go func() { g.tasks.Close(time.Second); close(stopped) }()
	wait(t, func() bool { g.tasks.mu.Lock(); defer g.tasks.mu.Unlock(); return g.tasks.closed })
	close(d.release)
	got := <-out
	<-stopped
	if got.bad != nil || got.task.Status.State != "TASK_STATE_FAILED" || len(g.h.in) != 0 {
		t.Fatalf("%v %s", got.bad, said(got.task))
	}
}

func TestTaskFailedSaveIsRolledBack(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	d := g.slowDisk(errors.New("disk full"))
	b := g.of("slow", "dana")
	out := sendAsync(b)
	id := <-d.id
	close(d.release)
	if got := <-out; got.bad == nil || got.bad.Code != serve.RPCInternal {
		t.Fatalf("%v", got.bad)
	}
	if _, ok := b.Get(id); ok || g.tasks.Running("") != 0 || len(g.files()) != 0 || len(g.h.in) != 0 {
		t.Fatal("something is left")
	}
	g.tasks.Close(time.Second) // nothing to wait for
}

// Get has the final state before anyone is told of the end.
func TestTaskFinalIsSeenBeforeDone(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	var b serve.Backend
	seen := make(chan string, 1)
	ids := make(chan string, 1)
	b = g.tasks.For(g.rt, "cook", "slow", "dana", yes, func(Event) {
		got, _ := b.Get(<-ids)
		seen <- got.Status.State
	})
	task := g.send(b, true)
	ids <- task.ID
	close(g.h.release)
	if s := <-seen; s != "TASK_STATE_COMPLETED" {
		t.Fatal(s)
	}
}

func TestTaskFileIsNotHTMLEscaped(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	if _, bad := g.of("echo", "dana").Send(req(), textMsg("<a&b>"), false); bad != nil {
		t.Fatal(bad)
	}
	data, _ := os.ReadFile(g.files()[0])
	if !strings.Contains(string(data), `"text":"<a&b>"`) {
		t.Fatalf("%s", data)
	}
}

func TestTaskSizeLimit(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	var ids []string
	for range 3 {
		ids = append(ids, g.send(g.of("hi", "dana"), false).ID)
		g.clock.add(time.Second)
	}
	eve := g.send(g.of("hi", "eve"), false)
	info, err := os.Stat(filepath.Join(g.dir, "tasks", ids[0]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	g.open() // sizes come from the files
	g.tasks.maxBytes = info.Size()*3 + info.Size()/2
	b := g.of("hi", "dana")
	has := func(id string) bool {
		_, ok := b.Get(id)
		_, err := os.Stat(filepath.Join(g.dir, "tasks", id+".json"))
		if ok != (err == nil) {
			t.Fatalf("%s: served %v, file %v", id, ok, err)
		}
		return ok
	}
	ids = append(ids, g.send(b, false).ID)
	if has(ids[0]) || !has(ids[1]) || !has(ids[2]) || !has(ids[3]) {
		t.Fatal("not the oldest alone")
	}
	g.tasks.maxBytes = 1
	g.clock.add(time.Second)
	last := g.send(b, false)
	if !has(last.ID) || has(ids[3]) || len(g.files()) != 2 {
		t.Fatal(g.files())
	}
	get(t, g.of("hi", "eve"), eve.ID)
}

func TestTaskForget(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	done := g.send(g.of("hi", "dana"), false)
	running := g.send(g.of("slow", "dana"), true)
	eve := g.send(g.of("hi", "eve"), false)
	<-g.h.in
	g.tasks.Forget(func(conn string) bool { return conn == "dana" })
	for _, id := range []string{done.ID, running.ID} {
		if _, ok := g.of("hi", "dana").Get(id); ok {
			t.Error("still served")
		}
		if _, ok := g.of("slow", "dana").Get(id); ok {
			t.Error("still served")
		}
	}
	wait(t, func() bool { return g.tasks.Running("") == 0 })
	if len(g.files()) != 1 || len(g.h.saved) != 0 {
		t.Fatal(g.files(), g.h.saved)
	}
	get(t, g.of("hi", "eve"), eve.ID)
	if ev := g.ev.list(); len(ev) != 3 || ev[2].State != "CANCELED" {
		t.Fatalf("%+v", ev)
	}
}

// A result that could not be saved is saved again at the hourly clean, and at Close.
func TestTaskUnsavedIsSavedAgain(t *testing.T) {
	t.Parallel()
	for _, atClose := range []bool{false, true} {
		g := newRig(t)
		var mu sync.Mutex
		held := true
		g.tasks.replace = func(path string, b []byte, perm os.FileMode) error {
			mu.Lock()
			defer mu.Unlock()
			if held && strings.Contains(string(b), "COMPLETED") {
				return errors.New("held by a scanner")
			}
			return disk.Replace(path, b, perm)
		}
		b := g.of("hi", "dana")
		task := g.send(b, false)
		file := filepath.Join(g.dir, "tasks", task.ID+".json")
		on := func() bool { data, _ := os.ReadFile(file); return strings.Contains(string(data), "COMPLETED") }
		if on() || get(t, b, task.ID).Status.State != "TASK_STATE_COMPLETED" || !strings.Contains(g.log.String(), "cannot be saved") {
			t.Fatal("want it in memory only")
		}
		mu.Lock()
		held = false
		mu.Unlock()
		if atClose {
			g.tasks.Close(time.Second)
		} else {
			g.clock.add(time.Hour)
			g.send(b, false)
		}
		wait(t, on)
	}
}

func TestTaskReadIsTriedAgain(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("hi", "dana")
	task := g.send(b, false)
	fails := 3
	g.tasks.readFile = func(path string) ([]byte, error) {
		if fails > 0 {
			fails--
			return nil, errors.New("held")
		}
		return os.ReadFile(path)
	}
	get(t, b, task.ID)
	fails = 100
	if _, ok := b.Get(task.ID); ok || fails != 95 {
		t.Fatal("want 5 tries, then no task; left", fails)
	}
}

func TestTaskTooOldIsNotServed(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("hi", "dana")
	task := g.send(b, false)
	g.clock.add(taskLife + time.Second)
	if _, ok := b.Get(task.ID); ok {
		t.Fatal("served")
	}
	if _, bad := b.Cancel(task.ID); bad == nil || bad.Code != serve.RPCNoTask {
		t.Fatal(bad)
	}
}

func TestTaskHangUp(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	b := g.of("slow", "dana")
	ctx, hangUp := context.WithCancel(context.Background())
	out := make(chan a2a.Task, 1)
	go func() {
		task, _ := b.Send(req().WithContext(ctx), textMsg("x"), false)
		out <- task
	}()
	<-g.h.in
	hangUp()
	task := <-out // the handler is let go
	if task.Status.State != "TASK_STATE_WORKING" || g.tasks.Running("dana") != 1 {
		t.Fatalf("%s", said(task))
	}
	close(g.h.release)
	wait(t, func() bool { return get(t, b, task.ID).Status.State == "TASK_STATE_COMPLETED" })
}

func TestTaskFileOfAnotherID(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	id, other := strings.Repeat("A", 26), strings.Repeat("B", 26)
	data, _ := json.Marshal(keptTask{Conn: "dana", Agent: "cook", Action: "hi",
		Task: a2a.Task{ID: other, Status: a2a.Status{State: "TASK_STATE_COMPLETED", Timestamp: stamp(g.clock.now())}}})
	if err := os.WriteFile(filepath.Join(g.dir, "tasks", id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	g.open()
	for _, x := range []string{id, other} {
		if _, ok := g.of("hi", "dana").Get(x); ok {
			t.Error(x, "is served")
		}
	}
}
