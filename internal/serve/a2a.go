package serve

// The A2A server of design 5.12: the card, and JSON-RPC at POST /a2a in versions 1.0 and 0.3. The tasks are
// a Backend's. It is here, not in package a2a, because the interpreter's host imports that package.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/types"
	"github.com/toxice/ostio-cli/internal/value"
)

// The JSON-RPC and A2A error codes this server and its backends answer with.
const (
	rpcParse         = -32700
	rpcRequest       = -32600
	rpcMethod        = -32601
	RPCParams        = -32602
	RPCNoTask        = -32001
	RPCNotCancelable = -32002
	rpcNoPush        = -32003
	RPCUnsupported   = -32004
	rpcContent       = -32005
	rpcVersion       = -32009
	RPCInternal      = -32603
)

// agentCard serves the card, without a token. The interface URL is the address the client reached, so it is
// right behind a proxy too.
func agentCard(rt *interp.Runtime, needsToken bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := json.Marshal(a2a.BuildCard(rt.Prog, rt.Prog.Server.A2A.Actions[0], BaseURL(r)+"/a2a", needsToken))
		if err != nil {
			writeErr(rt, w, http.StatusInternalServerError, errs.New("internal_error", "cannot build the agent card", "this is a bug in ostio"))
			return
		}
		writeJSON(rt, w, http.StatusOK, b)
	}
}

// BaseURL is the scheme and host the client reached, behind a proxy too.
func BaseURL(r *http.Request) string {
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

// Seconds is d in whole seconds, rounded up, as Retry-After has it.
func Seconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

// SetRetryAfter tells the client to come back after d.
func SetRetryAfter(w http.ResponseWriter, d time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(Seconds(d)))
}

// A2AHandler answers A2A requests of at most maxBody bytes; b runs and keeps the tasks.
func A2AHandler(rt *interp.Runtime, b Backend, maxBody int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id json.RawMessage // echoed; null until the request is read
		answer := func(status int, key string, v any) {
			b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, key: v})
			if err != nil {
				status, b = http.StatusInternalServerError, []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"cannot encode the answer"}}`)
			}
			writeJSON(rt, w, status, b)
		}
		refuse := func(code int, msg string) { answer(http.StatusOK, "error", RPCError{Code: code, Message: msg}) }
		failed := func(e *RPCError) { // a backend's refusal
			status := e.Status
			if status == 0 {
				status = http.StatusOK
			}
			if e.RetryAfter > 0 {
				SetRetryAfter(w, e.RetryAfter)
			}
			answer(status, "error", e)
		}

		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			answer(http.StatusMethodNotAllowed, "error", RPCError{Code: rpcRequest, Message: "send a POST"})
			return
		}
		// a web page can POST text/plain to localhost unasked, but not application/json
		if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
			answer(http.StatusUnsupportedMediaType, "error", RPCError{Code: rpcContent, Message: "send Content-Type: application/json"})
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			status := http.StatusBadRequest
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				status = http.StatusRequestEntityTooLarge
			}
			answer(status, "error", RPCError{Code: rpcRequest, Message: fmt.Sprintf("the request body is cut off or larger than %g MB", float64(maxBody)/(1<<20))})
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
		task := func(t a2a.Task) { // a task by itself, as GetTask and CancelTask answer
			if old {
				answer(http.StatusOK, "result", a2a.TaskToV03(t))
				return
			}
			answer(http.StatusOK, "result", t)
		}
		switch req.Method {
		case "SendMessage", "message/send":
			var p struct{ Message, Configuration json.RawMessage }
			var m *a2a.Message
			err := json.Unmarshal(req.Params, &p)
			if err == nil && !a2a.OneContent(p.Message, old) {
				refuse(RPCParams, "each part holds one of text, data, raw, url or file; in 0.3 its kind names which")
				return
			}
			if old {
				p.Message = a2a.MessageFrom03(p.Message, true)
			}
			if err != nil || json.Unmarshal(p.Message, &m) != nil || m == nil {
				refuse(RPCParams, "params needs a message with parts")
				return
			}
			var conf struct {
				ReturnImmediately bool  // 1.0
				Blocking          *bool // 0.3
			}
			_ = json.Unmarshal(p.Configuration, &conf) // one that cannot be read asks for nothing
			now := conf.ReturnImmediately
			if old {
				now = conf.Blocking != nil && !*conf.Blocking
			}
			t, bad := b.Send(r, *m, now)
			switch {
			case bad != nil:
				failed(bad)
			case old:
				answer(http.StatusOK, "result", a2a.TaskToV03(t))
			default:
				answer(http.StatusOK, "result", map[string]a2a.Task{"task": t})
			}
		case "GetTask", "tasks/get":
			var p struct{ ID string }
			if json.Unmarshal(req.Params, &p) != nil || p.ID == "" {
				refuse(RPCParams, "params needs the task id")
				return
			}
			t, ok := b.Get(p.ID)
			if !ok {
				refuse(RPCNoTask, "there is no task with this id")
				return
			}
			task(t)
		case "CancelTask", "tasks/cancel":
			var p struct{ ID string }
			_ = json.Unmarshal(req.Params, &p) // without an id the backend finds no task
			t, bad := b.Cancel(p.ID)
			if bad != nil {
				failed(bad)
				return
			}
			task(t)
		case "SendStreamingMessage", "SubscribeToTask", "message/stream", "tasks/resubscribe":
			refuse(RPCUnsupported, "this agent does not stream")
		case "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig", "ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig",
			"tasks/pushNotificationConfig/set", "tasks/pushNotificationConfig/get", "tasks/pushNotificationConfig/list", "tasks/pushNotificationConfig/delete":
			refuse(rpcNoPush, "this agent sends no push notifications")
		default:
			refuse(rpcMethod, "unknown method; this agent has SendMessage and GetTask, or message/send and tasks/get")
		}
	})
}

// MessageArgs maps the parts to the action's inputs: a data part by field name, else the text to the single
// str input. Call then validates them as it does a tool's.
func MessageArgs(rt *interp.Runtime, a *ast.Action, parts []a2a.Part) (*value.Object, *RPCError) {
	var text []string
	var data []json.RawMessage
	for _, p := range parts {
		switch {
		case p.Raw != "" || p.URL != "" || p.File != nil:
			return nil, &RPCError{Code: rpcContent, Message: "this agent takes text or data parts only"}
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
			return nil, &RPCError{Code: RPCParams, Message: "the data part must be a JSON object keyed by input name"}
		}
		return o, nil
	case len(data) > 1:
		return nil, &RPCError{Code: RPCParams, Message: "send one data part"}
	case text == nil:
		return nil, &RPCError{Code: RPCParams, Message: "the message has no text or data part"}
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
		return nil, &RPCError{Code: RPCParams, Message: "text cannot be mapped to " + a.Name + "; send a data part with " + strings.Join(fields, ", ")}
	}
	o := value.NewObject()
	o.Set(str[0], strings.Join(text, "\n"))
	return o, nil
}
