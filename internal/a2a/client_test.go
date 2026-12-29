package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/value"
)

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// agent is a local A2A agent. replies are the results it gives, one per request, the last one repeating.
type agent struct {
	*httptest.Server
	bindings []string
	ifaceURL string // "" means this server
	replies  []string
	drop     bool

	mu   sync.Mutex
	seen []string // "METHOD path body"
	auth []string
}

func newAgent(t *testing.T, a *agent) *agent {
	t.Helper()
	if a.bindings == nil {
		a.bindings = []string{"JSONRPC"}
	}
	a.Server = httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(a.Close)
	return a
}

func (a *agent) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/.well-known/agent-card.json" {
		base := a.ifaceURL
		if base == "" {
			base = a.URL
		}
		var list []map[string]string
		for i, b := range a.bindings {
			list = append(list, map[string]string{"url": base + "/a" + string(rune('0'+i)), "protocolBinding": b, "protocolVersion": "1.0"})
		}
		json.NewEncoder(w).Encode(map[string]any{"name": "partner", "description": "d", "version": "1", "supportedInterfaces": list,
			"skills": []map[string]any{{"id": "sum", "name": "Summarize", "description": "Sums\nup", "tags": []string{"web"}}}})
		return
	}
	a.mu.Lock()
	n := len(a.seen)
	a.seen = append(a.seen, r.Method+" "+r.URL.Path+" "+string(body))
	a.auth = append(a.auth, r.Header.Get("Authorization")+"|"+r.Header.Get("A2A-Version"))
	a.mu.Unlock()
	if a.drop {
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
		return
	}
	reply := a.replies[min(n, len(a.replies)-1)]
	var rpc struct{ ID, Method string }
	if json.Unmarshal(body, &rpc) == nil && rpc.Method != "" {
		if rpc.Method == "GetTask" { // GetTask's result is the task itself
			reply = strings.TrimSuffix(strings.TrimPrefix(reply, `{"task":`), `}`)
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":"`+rpc.ID+`","result":`+reply+`}`)
		return
	}
	if r.Method == "GET" {
		reply = strings.TrimSuffix(strings.TrimPrefix(reply, `{"task":`), `}`)
	}
	io.WriteString(w, reply)
}

func allow(string) bool { return true }

func ask(a *agent, r Request) (string, *errs.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r.URL, r.Text = a.URL, "hi"
	if r.Allow == nil {
		r.Allow = allow
	}
	v, err := Ask(ctx, noRedirect, r)
	if err != nil {
		var e *errs.Error
		if errors.As(err, &e) {
			return "", e
		}
		return "", errs.New("go_error", err.Error(), "")
	}
	b, _ := value.Marshal(v)
	return string(b), nil
}

const (
	msg  = `{"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":"one"},{"data":{"n":1}},{"text":"two"}]}}`
	work = `{"task":{"id":"t/1","status":{"state":"TASK_STATE_WORKING"}}}`
	done = `{"task":{"id":"t/1","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"a","parts":[{"text":"done"}]}]}}`
)

func TestBindings(t *testing.T) {
	for _, c := range []struct {
		bindings []string
		first    string
	}{
		{[]string{"GRPC", "HTTP+JSON", "JSONRPC"}, "POST /a1/message:send "},
		{[]string{"JSONRPC", "HTTP+JSON"}, "POST /a0 "},
	} {
		a := newAgent(t, &agent{bindings: c.bindings, replies: []string{msg}})
		got, err := ask(a, Request{Token: "tok"})
		if err != nil || got != `"one\ntwo"` {
			t.Fatalf("%v: %s %v", c.bindings, got, err)
		}
		if !strings.HasPrefix(a.seen[0], c.first) || a.auth[0] != "Bearer tok|1.0" || !strings.Contains(a.seen[0], `"role":"ROLE_USER"`) ||
			!strings.Contains(a.seen[0], `"parts":[{"text":"hi"}]`) {
			t.Errorf("%v: sent %q auth %q", c.bindings, a.seen[0], a.auth[0])
		}
	}
	a := newAgent(t, &agent{bindings: []string{"GRPC"}, replies: []string{msg}})
	if _, err := ask(a, Request{}); err == nil || err.Code != "a2a_error" || len(a.seen) != 0 {
		t.Errorf("no supported binding: %v", err)
	}
}

func TestOutputShapes(t *testing.T) {
	a := newAgent(t, &agent{replies: []string{msg}})
	if got, err := ask(a, Request{WantData: true}); err != nil || got != `{"n":1}` {
		t.Errorf("data: %s %v", got, err)
	}
	if got, err := ask(a, Request{Raw: true}); err != nil || !strings.HasPrefix(got, `{"messageId":"m"`) {
		t.Errorf("raw: %s %v", got, err)
	}
	if got, err := ask(a, Request{Basic: "dTpw"}); err != nil || a.auth[len(a.auth)-1] != "Basic dTpw|1.0" {
		t.Errorf("basic: %s %v %v", got, err, a.auth)
	}
}

func TestTaskIsPolled(t *testing.T) {
	for _, binding := range []string{"JSONRPC", "HTTP+JSON"} {
		a := newAgent(t, &agent{bindings: []string{binding}, replies: []string{work, done}})
		got, err := ask(a, Request{})
		if err != nil || got != `"done"` || len(a.seen) != 2 {
			t.Fatalf("%s: %s %v %v", binding, got, err, a.seen)
		}
		if binding == "HTTP+JSON" && !strings.HasPrefix(a.seen[1], "GET /a0/tasks/t%2F1 ") && !strings.HasPrefix(a.seen[1], "GET /a0/tasks/t/1 ") {
			t.Errorf("get: %s", a.seen[1])
		}
		if binding == "JSONRPC" && !strings.Contains(a.seen[1], `"method":"GetTask","params":{"id":"t/1"}`) {
			t.Errorf("get: %s", a.seen[1])
		}
	}
	a := newAgent(t, &agent{replies: []string{work}})
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	if _, err := Ask(ctx, noRedirect, Request{URL: a.URL, Text: "x", Allow: allow}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a poll past the time limit: %v", err)
	}
}

func TestBadStates(t *testing.T) {
	for _, state := range []string{"FAILED", "REJECTED", "CANCELED", "INPUT_REQUIRED", "AUTH_REQUIRED"} {
		a := newAgent(t, &agent{replies: []string{`{"task":{"id":"1","status":{"state":"TASK_STATE_` + state + `","message":{"parts":[{"text":"why"}]}}}}`}})
		_, err := ask(a, Request{})
		if err == nil || err.Code != "a2a_error" || !strings.Contains(err.Message, state) || !strings.Contains(err.Message, "why") || err.Fix == "" {
			t.Errorf("%s: %v", state, err)
		}
	}
}

// The token goes only to hosts the action may call, whatever the card says.
func TestInterfaceOnAnotherHost(t *testing.T) {
	a := newAgent(t, &agent{replies: []string{msg}})
	a.ifaceURL = strings.Replace(a.URL, "127.0.0.1", "localhost", 1)
	only := func(h string) bool { return h == "127.0.0.1" }
	_, err := ask(a, Request{Token: "tok", Allow: only})
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow { net = ["localhost"] }`) || len(a.seen) != 0 {
		t.Fatalf("%v, sent %v", err, a.seen)
	}
	named := func(h string) bool { return h == "localhost" }
	if got, err := ask(a, Request{Token: "tok", Named: named}); err != nil || a.auth[0] != "Bearer tok|1.0" {
		t.Errorf("allowed: %s %v %v", got, err, a.auth)
	}
}

func TestSendMessageOnce(t *testing.T) {
	a := newAgent(t, &agent{replies: []string{msg}, drop: true})
	if _, err := ask(a, Request{}); err == nil || err.Code != "a2a_error" {
		t.Errorf("dropped: %v", err)
	}
	a.mu.Lock() // the dropped connection sends no answer that would order this read after the server's write
	defer a.mu.Unlock()
	if len(a.seen) != 1 {
		t.Errorf("sent %d times, want 1", len(a.seen))
	}
}

func TestOddAndHostileAnswers(t *testing.T) {
	for _, reply := range []string{`null`, `{}`, `[1]`, `"x"`, `{"task":null}`, `{"task":{}}`, `{"task":{"status":{"state":"TASK_STATE_WORKING"}}}`,
		`{"task":{"id":"1","status":{"state":"WHAT"}}}`, `{"task":{"id":1}}`, `{"message":{"parts":7}}`, `{"message":{"parts":[7]}}`,
		`{"task":{},"message":{}}`, `{"message":{"parts":[{"data":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + `}]}}`} {
		a := newAgent(t, &agent{replies: []string{reply}})
		if _, err := ask(a, Request{WantData: true}); err == nil || err.Code != "a2a_error" {
			t.Errorf("%.40s: %v", reply, err)
		}
	}
	a := newAgent(t, &agent{replies: []string{`{"message":{"parts":[{"text":"` + strings.Repeat("a", maxBody) + `"}]}}`}})
	if _, err := ask(a, Request{}); err == nil || err.Code != "too_large" {
		t.Errorf("large: %v", err)
	}
}

func TestRedirectsAndCardErrors(t *testing.T) {
	hits := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	_, err := FetchCard(context.Background(), noRedirect, s.URL, "")
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != "a2a_error" || hits != 1 {
		t.Errorf("%v after %d requests", err, hits)
	}
}

// The runtime scrubs an agent's words and then cuts them, so the client passes them on whole.
func TestLongStateTextIsNotCut(t *testing.T) {
	long := strings.Repeat("x", 70_000) + "THE END"
	a := newAgent(t, &agent{replies: []string{`{"task":{"id":"1","status":{"state":"TASK_STATE_FAILED","message":{"parts":[{"text":"` + long + `"}]}}}}`}})
	if _, err := ask(a, Request{}); err == nil || !strings.Contains(err.Message, "THE END") {
		t.Errorf("err = %v bytes", len(err.Message))
	}
}

// Credentials follow a card to another host only when the program's allow names that very host.
func TestCredentialsNeedANamedHost(t *testing.T) {
	a := newAgent(t, &agent{replies: []string{msg}})
	a.ifaceURL = strings.Replace(a.URL, "127.0.0.1", "localhost", 1)
	for _, r := range []Request{{Token: "tok"}, {Basic: "dXNlcjpwdw=="}} {
		for _, named := range []func(string) bool{nil, func(h string) bool { return h == "127.0.0.1" }} {
			r.Allow, r.Named = allow, named // the host is permitted, as by an inferred or "*." entry
			_, err := ask(a, r)
			if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow { net = ["localhost"] }`) || len(a.seen) != 0 {
				t.Fatalf("%v, sent %v", err, a.seen)
			}
		}
	}
	if _, err := ask(a, Request{Token: "tok", Allow: allow, Named: func(h string) bool { return h == "localhost" }}); err != nil {
		t.Errorf("named: %v", err)
	}
	if _, err := ask(a, Request{Allow: allow}); err != nil { // nothing secret to send
		t.Errorf("no credentials: %v", err)
	}
}
