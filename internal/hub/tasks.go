package hub

// The tasks of the agents' door: each runs on its own goroutine, is kept as a file, and is seen only by its
// owner (design 9).

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/toxice/actum/internal/a2a"
	"github.com/toxice/actum/internal/disk"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/serve"
	"github.com/toxice/actum/internal/value"
)

const (
	runningPerConn = 4
	runningTotal   = 16
	taskLife       = 7 * 24 * time.Hour
	stopWait       = time.Second // for cancelled actions to end
	working        = "TASK_STATE_WORKING"
)

// ErrBusy refuses a call over the limit of running ones.
var ErrBusy = &serve.RPCError{Code: serve.RPCInternal, Message: "too many calls are running; try again when one has finished", Status: http.StatusTooManyRequests}

// Event is one ended task, for the activity log.
type Event struct {
	At                               time.Time
	Conn, Agent, Action, State, Text string
	Took                             time.Duration
}

type owner struct{ conn, agent, action string }

// keptTask is what tasks/<id>.json holds.
type keptTask struct {
	Conn   string   `json:"conn"`
	Agent  string   `json:"agent"`
	Action string   `json:"action"`
	Task   a2a.Task `json:"task"`
}

// entry is what memory keeps of a task; the task itself is in its file.
type entry struct {
	owner
	context string
	at      time.Time // of the last change of state
	unsaved *a2a.Task // the state the file does not have, because saving it failed
}

// job is a task with no final state yet. final is set before over is closed.
type job struct {
	owner
	task, final a2a.Task
	text        string
	began       time.Time
	cancel      context.CancelFunc
	done        func(Event)
	rt          *interp.Runtime
	over        chan struct{}
}

// Tasks runs and keeps the tasks. It is safe for concurrent use.
type Tasks struct {
	dir string
	now func() time.Time

	// mu also covers every read and write of a task file, so a reader never blocks the rename of a writer.
	// shortcut: one lock for all the disk work; lock per task if many callers poll large results.
	mu      sync.Mutex
	kept    map[string]*entry
	live    map[string]*job
	slots   map[string]int // goroutines that have not ended, per connection
	total   int
	cleaned time.Time
	closed  bool
	wg      sync.WaitGroup
}

var taskID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// OpenTasks reads dir/tasks, drops what is old and marks what was running as failed.
func OpenTasks(dir string, now func() time.Time) (*Tasks, error) {
	t := &Tasks{dir: filepath.Join(dir, "tasks"), now: now, kept: map[string]*entry{}, live: map[string]*job{}, slots: map[string]int{}, cleaned: now()}
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(t.dir)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if !f.Type().IsRegular() {
			continue
		}
		path := filepath.Join(t.dir, f.Name())
		if strings.HasSuffix(f.Name(), ".tmp") { // a write that a crash cut off
			os.Remove(path)
			continue
		}
		id, isJSON := strings.CutSuffix(f.Name(), ".json")
		if !isJSON || !taskID.MatchString(id) {
			continue
		}
		k, err := t.read(id)
		var at time.Time
		if err == nil {
			at, err = time.Parse(time.RFC3339, k.Task.Status.Timestamp)
		}
		if err != nil { // damaged: never served, removed once old
			if info, e := f.Info(); e == nil && now().Sub(info.ModTime()) > taskLife {
				os.Remove(path)
			}
			continue
		}
		if now().Sub(at) > taskLife {
			os.Remove(path)
			continue
		}
		en := &entry{owner: owner{k.Conn, k.Agent, k.Action}, context: k.Task.ContextID, at: at}
		t.kept[id] = en
		if s := k.Task.Status.State; s != "TASK_STATE_COMPLETED" && s != "TASK_STATE_FAILED" && s != "TASK_STATE_CANCELED" {
			t.store(id, en, failed(k.Task, "the hub was restarted"))
		}
	}
	return t, nil
}

func (t *Tasks) path(id string) string { return filepath.Join(t.dir, id+".json") }

// read is the file of id; one that does not hold that task is an error.
func (t *Tasks) read(id string) (keptTask, error) {
	var k keptTask
	b, err := os.ReadFile(t.path(id))
	if err == nil {
		err = json.Unmarshal(b, &k)
	}
	if err == nil && (k.Task.ID != id || k.Conn == "" || k.Agent == "" || k.Action == "") {
		err = errors.New("not a task")
	}
	return k, err
}

// store gives the task of id the state of task, on disk or else in memory. The caller holds mu.
func (t *Tasks) store(id string, en *entry, task a2a.Task) error {
	task.Status.Timestamp = t.now().UTC().Format(time.RFC3339)
	en.at, en.unsaved = t.now(), nil
	b, err := json.Marshal(keptTask{en.conn, en.agent, en.action, task})
	if err == nil {
		err = disk.Replace(t.path(id), b, 0o600)
	}
	if err != nil {
		en.unsaved = &task
	}
	return err
}

// failed is task, failed for a reason of the hub's own.
func failed(task a2a.Task, why string) a2a.Task {
	text := "internal_error: " + why + " (fix: send the message again)"
	task.Status = a2a.Status{State: "TASK_STATE_FAILED", Message: &a2a.Message{MessageID: rand.Text(), Role: "ROLE_AGENT", Parts: []a2a.Part{{Text: &text}}}}
	task.Artifacts = nil
	return task
}

// end gives j its final state, unless it has one already: whoever gets here first decides.
func (t *Tasks) end(j *job, final a2a.Task) {
	t.mu.Lock()
	if t.live[j.task.ID] != j {
		t.mu.Unlock()
		return
	}
	delete(t.live, j.task.ID)
	en := t.kept[j.task.ID]
	err := t.store(j.task.ID, en, final)
	j.final, j.final.Status.Timestamp = final, en.at.UTC().Format(time.RFC3339)
	at := en.at
	t.mu.Unlock()

	if err != nil {
		j.rt.LogLine("the result of task " + j.task.ID + " cannot be saved: " + err.Error())
	}
	j.cancel()
	j.done(Event{At: at, Conn: j.conn, Agent: j.agent, Action: j.action, State: strings.TrimPrefix(final.Status.State, "TASK_STATE_"), Text: j.text, Took: at.Sub(j.began)})
	close(j.over)
}

// jobs are the running tasks that match; an empty conn or agent matches any.
func (t *Tasks) jobs(conn, agent string) []*job {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*job
	for _, j := range t.live {
		if (conn == "" || j.conn == conn) && (agent == "" || j.agent == agent) {
			out = append(out, j)
		}
	}
	return out
}

func cancelled(task a2a.Task) a2a.Task {
	task.Status = a2a.Status{State: "TASK_STATE_CANCELED"}
	return task
}

// CancelAll cancels the running tasks of a connection, of an agent, or of both.
func (t *Tasks) CancelAll(conn, agent string) {
	for _, j := range t.jobs(conn, agent) {
		t.end(j, cancelled(j.task))
	}
}

// Running counts the calls of conn that have not ended, or all of them when conn is empty.
func (t *Tasks) Running(conn string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if conn == "" {
		return t.total
	}
	return t.slots[conn]
}

// Close refuses new messages, gives the running tasks wait to finish, then fails the rest.
func (t *Tasks) Close(wait time.Duration) {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	gone := make(chan struct{})
	go func() { t.wg.Wait(); close(gone) }()
	select {
	case <-gone:
		return
	case <-time.After(wait):
	}
	for _, j := range t.jobs("", "") {
		t.end(j, failed(j.task, "the hub was stopped"))
	}
	select {
	case <-gone:
	case <-time.After(stopWait):
	}
}

// clean removes the tasks that ended more than a week ago.
func (t *Tasks) clean() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, en := range t.kept {
		if t.live[id] != nil || t.now().Sub(en.at) <= taskLife {
			continue
		}
		if err := os.Remove(t.path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("an old task cannot be removed: %v", err) // the next clean tries again
			continue
		}
		delete(t.kept, id)
	}
}

// For is the backend of one action of an agent, for one connection. done hears of each task that ends.
func (t *Tasks) For(rt *interp.Runtime, agent, action, conn string, done func(Event)) serve.Backend {
	return &backend{t: t, rt: rt, owner: owner{conn, agent, action}, done: done}
}

type backend struct {
	t    *Tasks
	rt   *interp.Runtime
	done func(Event)
	owner
}

func noTask() *serve.RPCError {
	return &serve.RPCError{Code: serve.RPCNoTask, Message: "there is no task with this id"}
}

// Send saves the task as working and runs the action. A caller that hangs up does not stop it.
func (b *backend) Send(r *http.Request, m a2a.Message, now bool) (a2a.Task, *serve.RPCError) {
	if m.TaskID != "" {
		return a2a.Task{}, &serve.RPCError{Code: serve.RPCUnsupported, Message: "a task here cannot be continued; send a new message without taskId"}
	}
	a := b.rt.Prog.Actions[b.action]
	if a == nil {
		return a2a.Task{}, &serve.RPCError{Code: serve.RPCUnsupported, Message: "this agent no longer has this action"}
	}
	args, bad := serve.MessageArgs(b.rt, a, m.Parts)
	if bad != nil {
		return a2a.Task{}, bad
	}
	j, ctx, bad := b.start(m, b.text(m, args))
	if bad != nil {
		return a2a.Task{}, bad
	}
	t := b.t
	go func() {
		defer t.wg.Done()
		final := func() a2a.Task {
			defer t.release(b.conn) // the action has ended, also after a cancel
			return b.run(ctx, j, args)
		}()
		t.end(j, final)
	}()
	if !now {
		select {
		case <-j.over:
			return j.final, nil
		case <-r.Context().Done(): // nobody is left to answer
		}
	}
	return j.task, nil
}

// text is what was sent, for the activity log.
func (b *backend) text(m a2a.Message, args *value.Object) string {
	var text []string
	for _, p := range m.Parts {
		if len(p.Data) > 0 {
			data, _ := value.Marshal(args) // read from JSON, so it can be written
			return b.rt.ScrubText(string(data))
		}
		if p.Text != nil {
			text = append(text, *p.Text)
		}
	}
	return b.rt.ScrubText(strings.Join(text, "\n"))
}

// start reserves a slot and saves a new working task, both or neither.
// The action gets a context of its own, with the connection as its caller.
func (b *backend) start(m a2a.Message, text string) (*job, context.Context, *serve.RPCError) {
	t := b.t
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, nil, &serve.RPCError{Code: serve.RPCInternal, Message: "the hub is stopping", Status: http.StatusServiceUnavailable}
	}
	if m.ContextID != "" && !t.hasContext(b.owner, m.ContextID) {
		return nil, nil, &serve.RPCError{Code: serve.RPCParams, Message: "this contextId is not one of yours here; send a message without it"}
	}
	if t.slots[b.conn] >= runningPerConn || t.total >= runningTotal {
		return nil, nil, ErrBusy
	}
	now := t.now()
	task := serve.NewTask(m.ContextID)
	task.Status.Timestamp = now.UTC().Format(time.RFC3339)
	en := &entry{owner: b.owner, context: task.ContextID}
	if err := t.store(task.ID, en, task); err != nil {
		b.rt.LogLine("a task cannot be saved: " + err.Error())
		return nil, nil, &serve.RPCError{Code: serve.RPCInternal, Message: "the task cannot be saved, so it was not run"}
	}
	ctx, cancel := context.WithCancel(interp.WithCaller(context.Background(), b.conn))
	j := &job{owner: b.owner, task: task, text: text, began: now, cancel: cancel, done: b.done, rt: b.rt, over: make(chan struct{})}
	t.kept[task.ID], t.live[task.ID] = en, j
	t.slots[b.conn]++
	t.total++
	t.wg.Add(1) // under mu with closed checked, so never during Close's Wait
	if now.Sub(t.cleaned) >= time.Hour {
		t.cleaned = now
		t.wg.Add(1)
		go func() { defer t.wg.Done(); t.clean() }()
	}
	return j, ctx, nil
}

func (t *Tasks) hasContext(o owner, id string) bool {
	for _, en := range t.kept {
		if en.context == id && en.owner == o {
			return true
		}
	}
	return false
}

func (t *Tasks) release(conn string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.total--
	if t.slots[conn]--; t.slots[conn] == 0 {
		delete(t.slots, conn)
	}
}

// run is the finished task of the action. A panic's text is for the log only.
func (b *backend) run(ctx context.Context, j *job, args *value.Object) (final a2a.Task) {
	inside := func(why string) a2a.Task {
		b.rt.LogLine("task " + j.task.ID + " of " + b.agent + "/" + b.action + ": " + why)
		return serve.Finish(b.rt, j.task, nil, errs.New("internal_error", "the action failed inside the hub", "tell the owner of this agent; the hub's log has the reason"))
	}
	defer func() {
		if r := recover(); r != nil {
			final = inside(interp.PanicPrefix + fmt.Sprint(r))
		}
	}()
	v, e := b.rt.Call(ctx, b.action, args)
	if e != nil && strings.HasPrefix(e.Message, interp.PanicPrefix) {
		return inside(e.Message)
	}
	return serve.Finish(b.rt, j.task, v, e)
}

// mine is the entry of id when this backend owns it. The caller holds mu. An id that was never made here has
// no entry, so it never reaches the disk.
func (b *backend) mine(id string) *entry {
	if en := b.t.kept[id]; en != nil && en.owner == b.owner {
		return en
	}
	return nil
}

func (b *backend) Get(id string) (a2a.Task, bool) {
	b.t.mu.Lock()
	defer b.t.mu.Unlock()
	en := b.mine(id)
	if en == nil {
		return a2a.Task{}, false
	}
	if en.unsaved != nil {
		return *en.unsaved, true
	}
	k, err := b.t.read(id)
	return k.Task, err == nil
}

func (b *backend) Cancel(id string) (a2a.Task, *serve.RPCError) {
	b.t.mu.Lock()
	en, j := b.mine(id), b.t.live[id]
	b.t.mu.Unlock()
	if en == nil {
		return a2a.Task{}, noTask()
	}
	if j != nil {
		b.t.end(j, cancelled(j.task))
		// the action may have ended first; end has then decided, and over says when
		<-j.over
		if j.final.Status.State == "TASK_STATE_CANCELED" {
			return j.final, nil
		}
	}
	return a2a.Task{}, &serve.RPCError{Code: serve.RPCNotCancelable, Message: "the task has already ended, so it cannot be canceled"}
}
