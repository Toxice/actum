package hub

// The tasks of the agents' door: each runs on its own goroutine, is kept as a file, and is seen only by its
// owner (design 9).

import (
	"bytes"
	"cmp"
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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/serve"
	"github.com/toxice/ostio-cli/internal/value"
)

const (
	runningPerConn = 4
	runningTotal   = 16
	taskLife       = 7 * 24 * time.Hour
	connBytes      = 100 << 20   // of ended tasks that one connection keeps
	stopWait       = time.Second // for cancelled actions to end
)

// ErrBusy refuses a call over the limit of running ones.
var ErrBusy = &serve.RPCError{Code: serve.RPCInternal, Message: "too many calls are running; try again when one has finished", Status: http.StatusTooManyRequests, RetryAfter: 2 * time.Second}

// Event is one ended task, for the activity log.
type Event struct {
	At     time.Time     `json:"at"`
	Conn   string        `json:"conn"`
	Agent  string        `json:"agent"`
	Action string        `json:"action"`
	State  string        `json:"state"`
	Text   string        `json:"text"`
	Took   time.Duration `json:"took_ns"`
	Kind   string        `json:"kind,omitempty"` // empty for a call, else what note was told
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
	seq     uint64    // orders tasks that ended at the same moment
	size    int64     // of the file
	unsaved *a2a.Task // the final state, until the file has it

	file    sync.Mutex // held for every read, write and removal of the file; taken before Tasks.mu, never under it (but for a new one)
	dropped bool       // under file: the task is forgotten, nothing writes it again
}

// job is a task with no final state yet. final is set before over is closed.
type job struct {
	owner
	entry       *entry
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
	dir      string
	now      func() time.Time
	maxBytes int64
	readFile func(string) ([]byte, error) // tests replace these two, to make the disk slow or failing
	replace  func(string, []byte, os.FileMode) error

	mu      sync.Mutex // the maps and the counts; no disk work under it
	kept    map[string]*entry
	live    map[string]*job
	slots   map[string]int // goroutines that have not ended, per connection
	total   int
	busy    map[*interp.Runtime]int // the same goroutines, per runtime
	seq     uint64
	cleaned time.Time
	closed  bool
	wg      sync.WaitGroup
}

var taskID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// OpenTasks reads dir/tasks, drops what is old and marks what was running as failed.
func OpenTasks(dir string, now func() time.Time) (*Tasks, error) {
	t := &Tasks{dir: filepath.Join(dir, "tasks"), now: now, maxBytes: connBytes, readFile: os.ReadFile, replace: disk.Replace,
		kept: map[string]*entry{}, live: map[string]*job{}, slots: map[string]int{}, busy: map[*interp.Runtime]int{}, cleaned: now()}
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(t.dir)
	if err != nil {
		return nil, err
	}
	conns := map[string]bool{}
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
		info, ierr := f.Info()
		if !isJSON || !taskID.MatchString(id) || ierr != nil {
			continue
		}
		b, err := t.read(id)
		if err != nil { // held by another program: it stays for the next start
			log.Printf("a task cannot be read: %v", err)
			continue
		}
		k, err := decode(id, b)
		var at time.Time
		if err == nil {
			at, err = time.Parse(time.RFC3339, k.Task.Status.Timestamp)
		}
		if err != nil { // damaged: never served, removed once old
			if now().Sub(info.ModTime()) > taskLife {
				os.Remove(path)
			}
			continue
		}
		if now().Sub(at) > taskLife {
			os.Remove(path)
			continue
		}
		en := &entry{owner: owner{k.Conn, k.Agent, k.Action}, context: k.Task.ContextID, at: at, size: info.Size()}
		t.kept[id], conns[k.Conn] = en, true
		if s := k.Task.Status.State; s != "TASK_STATE_COMPLETED" && s != "TASK_STATE_FAILED" && s != "TASK_STATE_CANCELED" {
			task := failed(k.Task, "the hub was restarted")
			en.at, task.Status.Timestamp = now(), stamp(now())
			en.unsaved = &task
			if err := t.save(id, en); err != nil {
				log.Printf("a task cannot be saved: %v", err)
			}
		}
	}
	for conn := range conns {
		t.trim(conn)
	}
	return t, nil
}

func (t *Tasks) path(id string) string { return filepath.Join(t.dir, id+".json") }

func stamp(at time.Time) string { return at.UTC().Format(time.RFC3339) }

// read is the file of id. Another program can hold a file for a moment, so it is tried 5 times, 10 ms apart.
func (t *Tasks) read(id string) (b []byte, err error) {
	for i := 0; ; i++ {
		if b, err = t.readFile(t.path(id)); err == nil || i == 4 || errors.Is(err, fs.ErrNotExist) {
			return b, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// decode is the task in b; a file that does not hold the task of id is an error.
func decode(id string, b []byte) (keptTask, error) {
	var k keptTask
	err := json.Unmarshal(b, &k)
	if err == nil && (k.Task.ID != id || k.Conn == "" || k.Agent == "" || k.Action == "") {
		err = errors.New("not a task")
	}
	return k, err
}

// write puts the task into its file and says how long it is, also when saving it failed. The caller holds en.file.
func (t *Tasks) write(id string, en *entry, task a2a.Task) (int64, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // each <, > and & would take 6 bytes
	if err := enc.Encode(keptTask{en.conn, en.agent, en.action, task}); err != nil {
		return 0, err
	}
	return int64(b.Len()), t.replace(t.path(id), b.Bytes(), 0o600)
}

// save writes the final state that is only in memory, if there is one.
func (t *Tasks) save(id string, en *entry) error {
	en.file.Lock()
	defer en.file.Unlock()
	t.mu.Lock()
	task := en.unsaved
	t.mu.Unlock()
	if task == nil || en.dropped {
		return nil
	}
	n, err := t.write(id, en, *task)
	t.mu.Lock()
	defer t.mu.Unlock()
	en.size = n
	if err == nil {
		en.unsaved = nil
	}
	return err
}

// saveLeft tries again to save the final states that could not be saved.
func (t *Tasks) saveLeft() {
	t.mu.Lock()
	left := map[string]*entry{}
	for id, en := range t.kept {
		if en.unsaved != nil {
			left[id] = en
		}
	}
	t.mu.Unlock()
	for id, en := range left {
		if err := t.save(id, en); err != nil {
			log.Printf("a task cannot be saved: %v", err)
		}
	}
}

// remove deletes the files of tasks that are no longer in kept.
func (t *Tasks) remove(gone map[string]*entry) {
	for id, en := range gone {
		en.file.Lock()
		en.dropped = true
		if err := os.Remove(t.path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("a task cannot be removed: %v", err) // the next start finds it again
		}
		en.file.Unlock()
	}
}

// trim drops the oldest ended tasks of conn while they are over the limit; the newest one stays.
func (t *Tasks) trim(conn string) {
	t.mu.Lock()
	var ids []string
	var size int64
	for id, en := range t.kept {
		if en.conn == conn && t.live[id] == nil {
			ids, size = append(ids, id), size+en.size
		}
	}
	gone := map[string]*entry{}
	if size > t.maxBytes {
		slices.SortFunc(ids, func(a, b string) int {
			x, y := t.kept[a], t.kept[b]
			return cmp.Or(x.at.Compare(y.at), cmp.Compare(x.seq, y.seq))
		})
		for _, id := range ids[:len(ids)-1] {
			if size <= t.maxBytes {
				break
			}
			gone[id], size = t.kept[id], size-t.kept[id].size
			delete(t.kept, id)
		}
	}
	t.mu.Unlock()
	t.remove(gone)
}

// failed is task, failed for a reason of the hub's own.
func failed(task a2a.Task, why string) a2a.Task {
	text := "internal_error: " + why + " (fix: send the message again)"
	task.Status = a2a.Status{State: "TASK_STATE_FAILED", Message: &a2a.Message{MessageID: rand.Text(), Role: "ROLE_AGENT", Parts: []a2a.Part{{Text: &text}}}}
	task.Artifacts = nil
	return task
}

// decide gives j its final state, unless it has one already: whoever gets here first decides, and then calls
// finish. The caller holds mu. Get sees the state from here on.
func (t *Tasks) decide(j *job, final a2a.Task) bool {
	if t.live[j.task.ID] != j {
		return false
	}
	delete(t.live, j.task.ID)
	t.seq++
	en := j.entry
	en.at, en.seq = t.now(), t.seq
	final.Status.Timestamp = stamp(en.at)
	en.unsaved, j.final = &final, final
	return true
}

// finish does what follows a decision, outside mu.
func (t *Tasks) finish(j *job) {
	j.cancel()
	t.mu.Lock()
	at := j.entry.at
	t.mu.Unlock()
	if err := t.save(j.task.ID, j.entry); err != nil {
		j.rt.LogLine("the result of task " + j.task.ID + " cannot be saved: " + err.Error())
	}
	t.trim(j.conn)
	j.done(Event{At: at, Conn: j.conn, Agent: j.agent, Action: j.action, State: strings.TrimPrefix(j.final.Status.State, "TASK_STATE_"), Text: j.text, Took: at.Sub(j.began)})
	close(j.over)
}

func (t *Tasks) end(j *job, final a2a.Task) {
	t.mu.Lock()
	ok := t.decide(j, final)
	t.mu.Unlock()
	if ok {
		t.finish(j)
	}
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

// Forget cancels and deletes the tasks of every connection for which gone is true. gone is asked under the
// lock of Tasks, so it follows the rule of allowed in For.
func (t *Tasks) Forget(gone func(conn string) bool) {
	t.mu.Lock()
	out := map[string]*entry{}
	var cut []*job
	for id, en := range t.kept {
		if !gone(en.conn) {
			continue
		}
		if j := t.live[id]; j != nil && t.decide(j, cancelled(j.task)) {
			cut = append(cut, j)
		}
		out[id] = en
		delete(t.kept, id)
	}
	t.mu.Unlock()
	t.remove(out) // first, so finish writes nothing
	for _, j := range cut {
		t.finish(j)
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

// Drain waits until no action runs on rt, cancels what is left after wait, and then waits a moment more.
func (t *Tasks) Drain(rt *interp.Runtime, wait time.Duration) {
	idle := func(limit time.Duration) bool {
		for end := time.Now().Add(limit); ; time.Sleep(10 * time.Millisecond) {
			t.mu.Lock()
			n := t.busy[rt]
			t.mu.Unlock()
			if n == 0 || !time.Now().Before(end) {
				return n == 0
			}
		}
	}
	if idle(wait) {
		return
	}
	for _, j := range t.jobs("", "") {
		if j.rt == rt {
			t.end(j, failed(j.task, "the agent was stopped or reloaded"))
		}
	}
	idle(stopWait)
}

// Close refuses new messages, gives the running tasks wait to finish, then fails the rest.
func (t *Tasks) Close(wait time.Duration) {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	defer t.saveLeft()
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

func (t *Tasks) expired(id string, en *entry) bool {
	return t.live[id] == nil && t.now().Sub(en.at) > taskLife
}

// clean removes the tasks that ended more than a week ago, and saves what could not be saved.
func (t *Tasks) clean() {
	t.mu.Lock()
	old := map[string]*entry{}
	for id, en := range t.kept {
		if t.expired(id, en) {
			old[id] = en
			delete(t.kept, id)
		}
	}
	t.mu.Unlock()
	t.remove(old)
	t.saveLeft()
}

// For is the backend of one action of an agent, for one connection. allowed says whether the connection may
// still call it; done hears of each task that ends.
//
// allowed is asked under the lock that CancelAll takes, so after a removal a call is either refused or
// cancelled. It may take the book's lock, so the book must never call Tasks while it holds its own lock.
func (t *Tasks) For(rt *interp.Runtime, agent, action, conn string, allowed func() bool, done func(Event)) serve.Backend {
	return &backend{t: t, rt: rt, owner: owner{conn, agent, action}, allowed: allowed, done: done}
}

type backend struct {
	t       *Tasks
	rt      *interp.Runtime
	allowed func() bool
	done    func(Event)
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
	if ctx == nil { // cancelled or stopped before it was saved: nothing runs
		<-j.over
		return j.final, nil
	}
	go func() {
		defer t.wg.Done()
		final := func() a2a.Task {
			defer t.release(b.conn, b.rt) // the action has ended, also after a cancel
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

// start reserves a slot and saves a new working task, both or neither. The action gets a context of its own,
// with the connection as its caller; it is nil when the task ended before it was saved, and must not run.
func (b *backend) start(m a2a.Message, text string) (*job, context.Context, *serve.RPCError) {
	t := b.t
	j, ctx, bad := b.reserve(m, text) // j.entry.file is held
	if bad != nil {
		return nil, nil, bad
	}
	id := j.task.ID
	n, err := t.write(id, j.entry, j.task)
	t.mu.Lock()
	j.entry.size = n
	if err != nil {
		j.entry.dropped = true
		delete(t.kept, id)
		delete(t.live, id)
	}
	closed, waiting := t.closed, t.live[id] == j
	t.mu.Unlock()
	j.entry.file.Unlock()
	if err == nil && waiting && !closed {
		return j, ctx, nil
	}
	j.cancel()
	t.release(b.conn, b.rt)
	defer t.wg.Done()
	if err != nil {
		b.rt.LogLine("a task cannot be saved: " + err.Error())
		return nil, nil, &serve.RPCError{Code: serve.RPCInternal, Message: "the task cannot be saved, so it was not run"}
	}
	t.end(j, failed(j.task, "the hub was stopped")) // nothing when it is cancelled already
	return j, nil, nil
}

// reserve registers the task, so that from here CancelAll and Close see it, and locks its file.
func (b *backend) reserve(m a2a.Message, text string) (*job, context.Context, *serve.RPCError) {
	t := b.t
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, nil, &serve.RPCError{Code: serve.RPCInternal, Message: "the hub is stopping", Status: http.StatusServiceUnavailable}
	}
	if !b.allowed() {
		return nil, nil, &serve.RPCError{Code: serve.RPCUnsupported, Message: "this connection may not call this action", Status: http.StatusUnauthorized}
	}
	if m.ContextID != "" && !t.hasContext(b.owner, m.ContextID) {
		return nil, nil, &serve.RPCError{Code: serve.RPCParams, Message: "this contextId is not one of yours here; send a message without it"}
	}
	if t.slots[b.conn] >= runningPerConn || t.total >= runningTotal {
		return nil, nil, ErrBusy
	}
	now := t.now()
	task := serve.NewTask(m.ContextID)
	task.Status.Timestamp = stamp(now)
	en := &entry{owner: b.owner, context: task.ContextID, at: now}
	en.file.Lock() // new, so nobody holds it
	ctx, cancel := context.WithCancel(interp.WithCaller(context.Background(), b.conn))
	j := &job{owner: b.owner, entry: en, task: task, text: text, began: now, cancel: cancel, done: b.done, rt: b.rt, over: make(chan struct{})}
	t.kept[task.ID], t.live[task.ID] = en, j
	t.slots[b.conn]++
	t.total++
	t.busy[b.rt]++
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

func (t *Tasks) release(conn string, rt *interp.Runtime) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.total--
	if t.busy[rt]--; t.busy[rt] == 0 {
		delete(t.busy, rt)
	}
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

// mine is the entry of id when this backend owns it and it is not too old. The caller holds mu. An id that
// was never made here has no entry, so it never reaches the disk.
func (b *backend) mine(id string) *entry {
	if en := b.t.kept[id]; en != nil && en.owner == b.owner && !b.t.expired(id, en) {
		return en
	}
	return nil
}

func (b *backend) Get(id string) (a2a.Task, bool) {
	t := b.t
	t.mu.Lock()
	en := b.mine(id)
	var unsaved *a2a.Task
	if en != nil {
		unsaved = en.unsaved
	}
	t.mu.Unlock()
	if unsaved != nil {
		return *unsaved, true
	}
	if en == nil {
		return a2a.Task{}, false
	}
	en.file.Lock()
	var data []byte
	err := fs.ErrNotExist
	if !en.dropped {
		data, err = t.read(id)
	}
	en.file.Unlock()
	if err != nil {
		return a2a.Task{}, false
	}
	k, err := decode(id, data)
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
