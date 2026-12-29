package serve

// The tasks behind the A2A protocol: the interface the protocol calls, and what serve does with it.

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/value"
)

// RPCError is the error of a JSON-RPC answer.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"-"` // the HTTP status of the answer; 0 is 200

	RetryAfter time.Duration `json:"-"` // sent as the Retry-After header; 0 sends none
}

// Backend runs and keeps the tasks of one action, for one caller.
type Backend interface {
	Send(r *http.Request, m a2a.Message, now bool) (a2a.Task, *RPCError) // now: answer before the task is finished
	Get(id string) (a2a.Task, bool)
	Cancel(id string) (a2a.Task, *RPCError)
}

// NewTask is a task that is working, with new ids; a context id the caller sent is kept.
func NewTask(contextID string) a2a.Task {
	if contextID == "" || len(contextID) > 200 {
		contextID = rand.Text()
	}
	return a2a.Task{ID: rand.Text(), ContextID: contextID, Status: status("TASK_STATE_WORKING")}
}

func status(state string) a2a.Status {
	return a2a.Status{State: state, Timestamp: time.Now().UTC().Format(time.RFC3339)}
}

// Finish gives t the result v of its action, or the error e. Secrets are hidden in the result before it is put
// into a string, where a second escaping would carry them past the scrubber.
func Finish(rt *interp.Runtime, t a2a.Task, v any, e *errs.Error) a2a.Task {
	var b []byte
	if e == nil {
		var err error
		if b, err = value.Marshal(v); err != nil {
			e = value.AsErr(err, errs.New("internal_error", "cannot encode the result", "return plain values (str, int, list, record)"))
		}
	}
	if e != nil {
		data, _ := json.Marshal(e)
		text := rt.ScrubText(e.Code + ": " + e.Message + " (fix: " + e.Fix + ")")
		t.Status = status("TASK_STATE_FAILED")
		t.Status.Message = &a2a.Message{MessageID: rand.Text(), Role: "ROLE_AGENT", Parts: []a2a.Part{{Text: &text}, {Data: scrubJSON(rt, data)}}}
		return t
	}
	data := scrubJSON(rt, b)
	text := rt.ScrubText(string(b))
	if s, ok := v.(string); ok {
		text = rt.ScrubText(s)
	}
	t.Status = status("TASK_STATE_COMPLETED")
	t.Artifacts = []a2a.Artifact{{ArtifactID: rand.Text(), Parts: []a2a.Part{{Data: data, MediaType: "application/json"}, {Text: &text, MediaType: "text/plain"}}}}
	return t
}

// scrubJSON hides secrets in b and gives JSON still.
func scrubJSON(rt *interp.Runtime, b []byte) []byte {
	s := []byte(rt.ScrubText(string(b)))
	if !json.Valid(s) { // hiding a numeric secret broke the JSON
		s, _ = json.Marshal(string(s))
	}
	return s
}

// memBackend runs a task before it answers, so it ignores now and has nothing to continue or cancel.
type memBackend struct {
	c      *calls
	action *ast.Action
	kept   *tasks
}

func newMemBackend(c *calls) *memBackend {
	return &memBackend{c: c, action: c.rt.Prog.Actions[c.rt.Prog.Server.A2A.Actions[0]], kept: &tasks{byID: map[string][]byte{}}} // build refuses a longer list
}

func (m *memBackend) Send(r *http.Request, msg a2a.Message, _ bool) (a2a.Task, *RPCError) {
	if msg.TaskID != "" {
		return a2a.Task{}, &RPCError{Code: RPCUnsupported, Message: "a task here is finished when it is returned; send a new message without taskId"}
	}
	args, bad := MessageArgs(m.c.rt, m.action, msg.Parts)
	if bad != nil {
		return a2a.Task{}, bad
	}
	task := NewTask(msg.ContextID)
	v, e := m.c.run(r, m.action.Name, args)
	task = Finish(m.c.rt, task, v, e)
	b, err := json.Marshal(task)
	if err != nil {
		return a2a.Task{}, &RPCError{Code: RPCInternal, Message: "cannot encode the task"}
	}
	m.kept.put(task.ID, b)
	return task, nil
}

func (m *memBackend) Get(id string) (a2a.Task, bool) {
	var t a2a.Task
	b := m.kept.get(id)
	return t, b != nil && json.Unmarshal(b, &t) == nil
}

func (m *memBackend) Cancel(string) (a2a.Task, *RPCError) {
	return a2a.Task{}, &RPCError{Code: RPCUnsupported, Message: "a task here is finished when it is returned, so there is nothing to cancel"}
}

const (
	keptTasks = 1000
	keptBytes = 100 << 20
)

// tasks remembers the finished tasks for GetTask.
// shortcut: they are in memory and lost on restart; keep them in the store if a client needs them later.
type tasks struct {
	mu    sync.Mutex
	byID  map[string][]byte
	order []string
	size  int
}

func (t *tasks) put(id string, task []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.byID[id], t.order, t.size = task, append(t.order, id), t.size+len(task)
	for len(t.order) > keptTasks || t.size > keptBytes && len(t.order) > 1 {
		t.size -= len(t.byID[t.order[0]])
		delete(t.byID, t.order[0])
		t.order = t.order[1:]
	}
}

func (t *tasks) get(id string) []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.byID[id]
}
