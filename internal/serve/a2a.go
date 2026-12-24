package serve

// The A2A server of design 5.12: the card, and JSON-RPC at POST /a2a in versions 1.0 and 0.3. It runs the
// a2a block's action and nothing else. It is here, not in package a2a, because the interpreter's host imports that package.

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/toxice/actum/internal/a2a"
	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/value"
)

// The JSON-RPC and A2A error codes this server answers with.
const (
	rpcParse       = -32700
	rpcRequest     = -32600
	rpcMethod      = -32601
	rpcParams      = -32602
	rpcNoTask      = -32001
	rpcNoPush      = -32003
	rpcUnsupported = -32004
	rpcContent     = -32005
	rpcVersion     = -32009
)

const (
	keptTasks = 1000
	keptBytes = 100 << 20
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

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

// agentCard serves the card, without a token. The interface URL is the address the client reached, so it is
// right behind a proxy too.
func agentCard(rt *interp.Runtime, needsToken bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if p := r.Header.Get("X-Forwarded-Proto"); r.TLS != nil || strings.EqualFold(p, "https") {
			scheme = "https"
		}
		b, err := json.Marshal(a2a.BuildCard(rt.Prog, rt.Prog.Server.A2A.Actions[0], scheme+"://"+r.Host+"/a2a", needsToken))
		if err != nil {
			writeErr(rt, w, http.StatusInternalServerError, errs.New("internal_error", "cannot build the agent card", "this is a bug in actum"))
			return
		}
		writeJSON(rt, w, http.StatusOK, b)
	}
}

func a2aEndpoint(c *calls) http.Handler {
	rt := c.rt
	action := rt.Prog.Actions[rt.Prog.Server.A2A.Actions[0]] // build refuses a longer list
	kept := &tasks{byID: map[string][]byte{}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id json.RawMessage // echoed; null until the request is read
		answer := func(status int, key string, v any) {
			b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, key: v})
			if err != nil {
				status, b = http.StatusInternalServerError, []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"cannot encode the answer"}}`)
			}
			writeJSON(rt, w, status, b)
		}
		refuse := func(code int, msg string) { answer(http.StatusOK, "error", rpcError{code, msg}) }

		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			answer(http.StatusMethodNotAllowed, "error", rpcError{rpcRequest, "send a POST"})
			return
		}
		// a web page can POST text/plain to localhost unasked, but not application/json
		if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
			answer(http.StatusUnsupportedMediaType, "error", rpcError{rpcContent, "send Content-Type: application/json"})
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			status := http.StatusBadRequest
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				status = http.StatusRequestEntityTooLarge
			}
			answer(status, "error", rpcError{rpcRequest, "the request body is cut off or larger than 10 MB"})
			return
		}
		if !json.Valid(raw) {
			refuse(rpcParse, "the body is not JSON")
			return
		}
		if !a2a.OneReading(raw) {
			refuse(rpcRequest, "a key is repeated, or a protocol field is written in another case")
			return
		}
		var req struct {
			Version string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &req) != nil || req.Version != "2.0" || req.Method == "" {
			refuse(rpcRequest, "not a JSON-RPC 2.0 request")
			return
		}
		id = req.ID
		// the method's name says which version this is, and the answer is in it; 0.3 methods hold a slash
		old := strings.Contains(req.Method, "/")
		switch v := r.Header.Get("A2A-Version"); {
		case v == "":
		case old && v != "0.3" && !strings.HasPrefix(v, "0.3."):
			refuse(rpcRequest, "this method is A2A 0.3; send A2A-Version: 0.3 or none") // 0.3 has no code for a wrong version
			return
		case !old && !strings.HasPrefix(v, "1."):
			refuse(rpcVersion, "this method is A2A 1.0; send A2A-Version: 1.0 or none")
			return
		}
		switch req.Method {
		case "SendMessage", "message/send":
			var p struct{ Message json.RawMessage }
			var m *a2a.Message
			err := json.Unmarshal(req.Params, &p)
			if err == nil && !a2a.OneContent(p.Message, old) {
				refuse(rpcParams, "each part holds one of text, data, raw, url or file; in 0.3 its kind names which")
				return
			}
			if old {
				p.Message = a2a.MessageFrom03(p.Message, true)
			}
			if err != nil || json.Unmarshal(p.Message, &m) != nil || m == nil {
				refuse(rpcParams, "params needs a message with parts")
				return
			}
			if m.TaskID != "" {
				refuse(rpcUnsupported, "a task here is finished when it is returned; send a new message without taskId")
				return
			}
			args, bad := messageArgs(rt, action, m.Parts)
			if bad != nil {
				refuse(bad.Code, bad.Message)
				return
			}
			task := runTask(c, r, action.Name, args, m.ContextID)
			b, err := json.Marshal(task)
			if err != nil {
				refuse(-32603, "cannot encode the task")
				return
			}
			kept.put(task.ID, b)
			if old {
				answer(http.StatusOK, "result", a2a.TaskToV03(task))
				return
			}
			answer(http.StatusOK, "result", map[string]json.RawMessage{"task": b})
		case "GetTask", "tasks/get":
			var p struct{ ID string }
			if json.Unmarshal(req.Params, &p) != nil || p.ID == "" {
				refuse(rpcParams, "params needs the task id")
				return
			}
			b := kept.get(p.ID)
			if b == nil {
				refuse(rpcNoTask, "there is no task with this id")
				return
			}
			var task a2a.Task
			switch {
			case !old:
				answer(http.StatusOK, "result", json.RawMessage(b))
			case json.Unmarshal(b, &task) != nil:
				refuse(-32603, "cannot read the task")
			default:
				answer(http.StatusOK, "result", a2a.TaskToV03(task))
			}
		case "CancelTask", "tasks/cancel":
			refuse(rpcUnsupported, "a task here is finished when it is returned, so there is nothing to cancel")
		case "SendStreamingMessage", "SubscribeToTask", "message/stream", "tasks/resubscribe":
			refuse(rpcUnsupported, "this agent does not stream")
		case "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig", "ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig",
			"tasks/pushNotificationConfig/set", "tasks/pushNotificationConfig/get", "tasks/pushNotificationConfig/list", "tasks/pushNotificationConfig/delete":
			refuse(rpcNoPush, "this agent sends no push notifications")
		default:
			refuse(rpcMethod, "unknown method; this agent has SendMessage and GetTask, or message/send and tasks/get")
		}
	})
}

// messageArgs maps the parts to the action's inputs: a data part by field name, else the text to the single
// str input. Call then validates them as it does a tool's.
func messageArgs(rt *interp.Runtime, a *ast.Action, parts []a2a.Part) (*value.Object, *rpcError) {
	var text []string
	var data []json.RawMessage
	for _, p := range parts {
		switch {
		case p.Raw != "" || p.URL != "" || p.File != nil:
			return nil, &rpcError{rpcContent, "this agent takes text or data parts only"}
		case len(p.Data) > 0:
			data = append(data, p.Data)
		case p.Text != nil:
			text = append(text, *p.Text)
		}
	}
	switch {
	case len(data) == 1:
		v, err := value.Unmarshal(data[0])
		o, ok := v.(*value.Object)
		if err != nil || !ok {
			return nil, &rpcError{rpcParams, "the data part must be a JSON object keyed by input name"}
		}
		return o, nil
	case len(data) > 1:
		return nil, &rpcError{rpcParams, "send one data part"}
	case text == nil:
		return nil, &rpcError{rpcParams, "the message has no text or data part"}
	}
	var str, fields []string
	required := 0
	for _, in := range a.Input {
		t, err := types.FromAST(in.Type, rt.Prog.Types)
		if err != nil {
			continue
		}
		fields = append(fields, in.Name+": "+t.String())
		optional := rt.Prog.IsOptional(in)
		if o, ok := t.(*types.Optional); ok {
			t = o.Inner
		}
		if t == types.Str {
			str = append(str, in.Name)
		}
		if in.Default == nil && !optional {
			required++
			if t != types.Str {
				required++ // text cannot fill it
			}
		}
	}
	if len(str) != 1 || required > 1 || required == 1 && !slices.ContainsFunc(a.Input, func(in ast.Field) bool {
		optional := rt.Prog.IsOptional(in)
		return in.Name == str[0] && in.Default == nil && !optional
	}) {
		return nil, &rpcError{rpcParams, "text cannot be mapped to " + a.Name + "; send a data part with " + strings.Join(fields, ", ")}
	}
	o := value.NewObject()
	o.Set(str[0], strings.Join(text, "\n"))
	return o, nil
}

// runTask runs the action and gives the finished task. Secrets are hidden in the result before it is put
// into a string, where a second escaping would carry them past the scrubber.
func runTask(c *calls, r *http.Request, action string, args *value.Object, contextID string) a2a.Task {
	rt := c.rt
	if contextID == "" || len(contextID) > 200 {
		contextID = rand.Text()
	}
	task := a2a.Task{ID: rand.Text(), ContextID: contextID, Status: a2a.Status{State: "TASK_STATE_COMPLETED", Timestamp: time.Now().UTC().Format(time.RFC3339)}}
	v, e := c.run(r, action, args)
	var b []byte
	if e == nil {
		var err error
		if b, err = value.Marshal(v); err != nil {
			e = value.AsErr(err, errs.New("internal_error", "cannot encode the result", "return plain values (str, int, list, record)"))
		}
	}
	if e != nil {
		data, _ := json.Marshal(e) // Call has scrubbed it
		text := rt.ScrubText(e.Code + ": " + e.Message + " (fix: " + e.Fix + ")")
		task.Status.State = "TASK_STATE_FAILED"
		task.Status.Message = &a2a.Message{MessageID: rand.Text(), Role: "ROLE_AGENT", Parts: []a2a.Part{{Text: &text}, {Data: data}}}
		return task
	}
	data := []byte(rt.ScrubText(string(b)))
	text := string(data)
	if s, ok := v.(string); ok {
		text = rt.ScrubText(s)
	}
	if !json.Valid(data) { // hiding a numeric secret broke the JSON
		data, _ = json.Marshal(string(data))
	}
	task.Artifacts = []a2a.Artifact{{ArtifactID: rand.Text(), Parts: []a2a.Part{{Data: data, MediaType: "application/json"}, {Text: &text, MediaType: "text/plain"}}}}
	return task
}
