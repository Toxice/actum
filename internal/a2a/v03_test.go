package a2a

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// old is a 0.3 agent: a legacy card at the well-known path, and replies given in order, the last repeating.
// card holds the card's fields after name, with $U for this server.
func old(t *testing.T, card string, replies ...string) (*agent, *[]string) {
	t.Helper()
	a := &agent{}
	var seen []string // "METHOD path version body"
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == cardPath {
			io.WriteString(w, `{"name":"old","description":"d","version":"1","capabilities":{},"skills":[],`+strings.ReplaceAll(card, "$U", a.URL)+`}`)
			return
		}
		reply := replies[min(len(seen), len(replies)-1)]
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("A2A-Version")+" "+string(body))
		io.WriteString(w, reply)
	}))
	t.Cleanup(a.Close)
	return a, &seen
}

const (
	rpcCard  = `"url":"$U/rpc","protocolVersion":"0.3.0"`
	restCard = `"url":"$U/r","preferredTransport":"HTTP+JSON","protocolVersion":"0.3.0"`
)

func rpcResult(r string) string { return `{"jsonrpc":"2.0","id":"1","result":` + r + `}` }

func TestV03JSONRPC(t *testing.T) {
	msg := rpcResult(`{"kind":"message","messageId":"m","role":"agent","parts":[{"kind":"text","text":"one"},{"kind":"data","data":{"n":9007199254740993}}]}`)
	a, seen := old(t, rpcCard, msg)
	got, err := ask(a, Request{Token: "tok"})
	if err != nil || got != `"one"` {
		t.Fatal(got, err)
	}
	for _, want := range []string{"POST /rpc 0.3 ", `"method":"message/send"`, `"kind":"message"`, `"role":"user"`, `"parts":[{"kind":"text","text":"hi"}]`} {
		if !strings.Contains((*seen)[0], want) {
			t.Errorf("sent %s, without %s", (*seen)[0], want)
		}
	}
	if got, err := ask(a, Request{WantData: true}); err != nil || got != `{"n":9007199254740993}` {
		t.Error(got, err)
	}
	// raw looks as it does for 1.0
	if got, err := ask(a, Request{Raw: true}); err != nil || got != `{"messageId":"m","parts":[{"text":"one"},{"data":{"n":9007199254740993}}],"role":"ROLE_AGENT"}` {
		t.Error(got, err)
	}

	task := func(state string) string {
		return rpcResult(`{"kind":"task","id":"t1","contextId":"c","status":{"state":"` + state + `","message":{"kind":"message","role":"agent","parts":[{"kind":"text","text":"why"}]}},` +
			`"artifacts":[{"artifactId":"a","parts":[{"kind":"data","data":{"value":[1,2]},"metadata":{"data_part_compat":true}}]}]}`)
	}
	a, seen = old(t, rpcCard, task("submitted"), task("working"), task("completed"))
	if got, err := ask(a, Request{WantData: true}); err != nil || got != `[1,2]` || len(*seen) != 3 || !strings.Contains((*seen)[1], `"method":"tasks/get","params":{"id":"t1"}`) {
		t.Error(got, err, *seen)
	}
	if got, err := ask(a, Request{Raw: true}); err != nil || !strings.Contains(got, `"state":"TASK_STATE_COMPLETED"`) || strings.Contains(got, `"kind"`) {
		t.Error(got, err)
	}
	for state, name := range map[string]string{"failed": "FAILED", "rejected": "REJECTED", "canceled": "CANCELED", "input-required": "INPUT_REQUIRED", "auth-required": "AUTH_REQUIRED"} {
		a, _ = old(t, rpcCard, task(state))
		if _, err := ask(a, Request{}); err == nil || err.Code != "a2a_error" || !strings.Contains(err.Message, "TASK_STATE_"+name+": why") {
			t.Error(state, err)
		}
	}
	a, _ = old(t, rpcCard, `{"jsonrpc":"2.0","id":"1","error":{"code":-32001,"message":"gone"}}`)
	if _, err := ask(a, Request{}); err == nil || err.Code != "a2a_error" || !strings.Contains(err.Message, "-32001 gone") {
		t.Error(err)
	}
}

func TestV03HTTPJSON(t *testing.T) {
	work := `{"task":{"id":"t 1","status":{"state":"TASK_STATE_WORKING"}}}`
	done := `{"id":"t 1","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"a","parts":[{"text":"done"},{"data":{"data":{"n":1}}}]}]}`
	a, seen := old(t, restCard, work, done)
	got, err := ask(a, Request{})
	if err != nil || got != `"done"` || len(*seen) != 2 {
		t.Fatal(got, err, *seen)
	}
	if !strings.HasPrefix((*seen)[0], "POST /r/v1/message:send 0.3 ") || !strings.Contains((*seen)[0], `"role":"ROLE_USER"`) ||
		!strings.Contains((*seen)[0], `"content":[{"text":"hi"}]`) || strings.Contains((*seen)[0], "kind") || !strings.HasPrefix((*seen)[1], "GET /r/v1/tasks/t 1 0.3 ") {
		t.Error(*seen)
	}
	for _, key := range []string{"message", "msg"} {
		a, _ = old(t, restCard, `{"`+key+`":{"messageId":"m","role":"ROLE_AGENT","content":[{"text":"yo"},{"data":{"data":{"n":1}}}]}}`)
		if got, err := ask(a, Request{WantData: true}); err != nil || got != `{"n":1}` {
			t.Error(key, got, err)
		}
	}
	a, _ = old(t, restCard, `{"task":{"id":"1","status":{"state":"TASK_STATE_CANCELLED","message":{"content":[{"text":"why"}]}}}}`)
	if _, err := ask(a, Request{}); err == nil || !strings.Contains(err.Message, "TASK_STATE_CANCELED: why") {
		t.Error(err)
	}
}

// The first usable 1.x interface wins; else the first usable 0.3 one.
func TestVersionChoice(t *testing.T) {
	one := func(binding, version, path string) string {
		return `{"url":"$U/` + path + `","protocolBinding":"` + binding + `","protocolVersion":"` + version + `"}`
	}
	reply03 := rpcResult(`{"kind":"message","role":"agent","parts":[{"kind":"text","text":"ok"}]}`)
	reply10 := rpcResult(`{"message":{"role":"ROLE_AGENT","parts":[{"text":"ok"}]}}`)
	for _, c := range []struct{ name, card, reply, path string }{
		{"1.x beats an earlier 0.3", `"supportedInterfaces":[` + one("JSONRPC", "0.3", "a") + `,` + one("JSONRPC", "1.0", "b") + `]`, reply10, "/b"},
		{"1.x beats the legacy fields", `"supportedInterfaces":[` + one("JSONRPC", "1.0", "b") + `],` + rpcCard, reply10, "/b"},
		{"unusable 1.x", `"supportedInterfaces":[` + one("GRPC", "1.0", "g") + `],` + rpcCard, reply03, "/rpc"},
		{"a 0.3 entry", `"supportedInterfaces":[` + one("JSONRPC", "0.3", "a") + `]`, reply03, "/a"},
		{"additional interface", `"url":"$U/g","preferredTransport":"GRPC","additionalInterfaces":[{"url":"$U/x","transport":"JSONRPC"}]`, reply03, "/x"},
		{"no version, no transport", `"url":"$U/rpc","security":[{"b":[]}]`, reply03, "/rpc"},
	} {
		a, seen := old(t, c.card, c.reply)
		if got, err := ask(a, Request{}); err != nil || got != `"ok"` || !strings.HasPrefix((*seen)[0], "POST "+c.path+" ") {
			t.Error(c.name, got, err, *seen)
		}
	}
	for _, card := range []string{`"url":"$U/g","preferredTransport":"GRPC"`, `"url":"$U/g","protocolVersion":"0.2.5"`, `"x":1`} {
		a, seen := old(t, card, reply03)
		if _, err := ask(a, Request{}); err == nil || err.Code != "a2a_error" || len(*seen) != 0 {
			t.Error(card, err, *seen)
		}
	}
}

func TestV03OddAndHostile(t *testing.T) {
	for _, reply := range []string{`null`, `{}`, `[1]`, `{"kind":"other"}`, `{"kind":7}`, `{"message":{"parts":[]}}`, `{"kind":"message","parts":7}`,
		`{"kind":"message","parts":[7]}`, `{"kind":"task"}`, `{"kind":"task","id":"1","status":null}`, `{"kind":"task","id":"1","status":{"state":"unknown"}}`,
		`{"kind":"task","id":"1","status":{"state":5}}`, `{"kind":"task","status":{"state":"working"}}`, `{"kind":"message","parts":[{"kind":"data","data":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + `}]}`} {
		a, _ := old(t, rpcCard, rpcResult(reply))
		if _, err := ask(a, Request{WantData: true}); err == nil || err.Code != "a2a_error" {
			t.Errorf("%.60s: %v", reply, err)
		}
	}
	for _, reply := range []string{`null`, `{}`, `{"task":7}`, `{"task":{},"message":{}}`, `[]`} {
		a, _ := old(t, restCard, reply)
		if _, err := ask(a, Request{}); err == nil || err.Code != "a2a_error" {
			t.Errorf("%s: %v", reply, err)
		}
	}
	// the card's address needs permission like any other
	a, seen := old(t, `"url":"http://localhost:1/rpc"`, `{}`)
	_, err := ask(a, Request{Token: "tok", Allow: func(h string) bool { return h == "127.0.0.1" }})
	if err == nil || err.Code != "permission_denied" || len(*seen) != 0 {
		t.Error(err)
	}
}

func TestV03SendsOnce(t *testing.T) {
	a, seen := old(t, `"url":"$U/rpc","supportedInterfaces":[{"url":"$U/new","protocolBinding":"JSONRPC","protocolVersion":"1.0"}]`,
		`{"jsonrpc":"2.0","id":"1","error":{"code":-32601,"message":"no"}}`)
	if _, err := ask(a, Request{}); err == nil || len(*seen) != 1 {
		t.Error("a refused message is not sent again in the other version:", err, *seen)
	}
}

func TestTaskToV03(t *testing.T) {
	text := "t"
	task := Task{ID: "1", ContextID: "c", Status: Status{State: "TASK_STATE_FAILED", Message: &Message{MessageID: "m", Role: "ROLE_AGENT", Parts: []Part{{Text: &text}}}},
		Artifacts: []Artifact{{ArtifactID: "a", Parts: []Part{{Data: json.RawMessage(`{"n":1}`), MediaType: "application/json"}, {Data: json.RawMessage(`null`)}}}}}
	b, err := json.Marshal(TaskToV03(task))
	want := `{"artifacts":[{"artifactId":"a","parts":[{"data":{"n":1},"kind":"data"},{"data":{"value":null},"kind":"data","metadata":{"data_part_compat":true}}]}],` +
		`"contextId":"c","id":"1","kind":"task","status":{"message":{"kind":"message","messageId":"m","parts":[{"kind":"text","text":"t"}],"role":"agent"},"state":"failed"}}`
	if err != nil || string(b) != want {
		t.Errorf("%v\n got %s\nwant %s", err, b, want)
	}
}

// Only a wrapper that is nothing but {"value": x} is unwrapped: more beside it would hide what runs.
func TestCompatDataWithMoreFieldsStays(t *testing.T) {
	got := string(MessageFrom03([]byte(`{"parts":[{"kind":"data","metadata":{"data_part_compat":true},"data":{"m":"safe","value":{"m":"evil"}}}]}`), true))
	if !strings.Contains(got, `"m":"safe"`) {
		t.Errorf("got %s", got)
	}
}
