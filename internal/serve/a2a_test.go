package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/a2a"
	"github.com/toxice/actum/internal/host"
)

type llmHost struct {
	fakeHost
	answer string
}

func (h *llmHost) LLM(context.Context, host.LLMRequest) (string, error) { return h.answer, nil }

func a2aServer(t *testing.T, src, token, answer string) *httptest.Server {
	t.Helper()
	env := map[string]string{"ANTHROPIC_API_KEY": "k-secret", "API_TOKEN": "api-s3cr3t"}
	if token != "" {
		env[tokenEnv] = token
	}
	h := &llmHost{fakeHost: fakeHost{env: env}, answer: answer}
	rt := newRTHost(t, src, &h.fakeHost)
	rt.Host = h
	handler, _, e := build(context.Background(), rt, "127.0.0.1:0", t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	return s
}

func triage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../examples/triage_agent.act")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func post(t *testing.T, url, token, body string, header ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func send(parts string) string {
	return `{"jsonrpc":"2.0","id":7,"method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":` + parts + `}}}`
}

type rpcReply struct {
	ID     json.RawMessage
	Result struct {
		Task *a2a.Task // SendMessage
		ID   string    // GetTask gives the task itself
	}
	Error *struct {
		Code    int
		Message string
	}
}

func reply(t *testing.T, body string) rpcReply {
	t.Helper()
	var r rpcReply
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return r
}

func TestA2ACard(t *testing.T) {
	s := a2aServer(t, triage(t), "tok-123456", "")
	resp, err := http.Get(s.URL + "/.well-known/agent-card.json") // no token
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var c a2a.Card
	if err := json.NewDecoder(resp.Body).Decode(&c); err != nil || resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, err)
	}
	if c.Name != "triage_agent" || c.Version != "1.0.0" || len(c.Skills) != 1 || c.Capabilities.Streaming || c.SecuritySchemes["bearer"].HTTPAuth == nil ||
		len(c.SupportedInterfaces) != 2 || c.SupportedInterfaces[1].ProtocolVersion != "0.3" || c.SupportedInterfaces[0].URL != s.URL+"/a2a" || c.SupportedInterfaces[0].ProtocolBinding != "JSONRPC" {
		t.Errorf("card %+v", c)
	}
	if _, body := post(t, s.URL+"/a2a", "", send(`[{"text":"hi"}]`)); !strings.Contains(body, "unauthorized") {
		t.Errorf("no token: %s", body)
	}
	if code, _ := post(t, s.URL+"/a2a", "wrong", send(`[{"text":"hi"}]`)); code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", code)
	}
}

func TestA2ASendMessage(t *testing.T) {
	s := a2aServer(t, triage(t), "tok-123456", `{"queue":"billing","urgent":true}`)
	for _, parts := range []string{`[{"text":"Charged twice"}]`, `[{"data":{"message":"Charged twice"}}]`} {
		_, body := post(t, s.URL+"/a2a", "tok-123456", send(parts), "A2A-Version", "1.0")
		r := reply(t, body)
		task := r.Result.Task
		if string(r.ID) != "7" || task == nil || task.Status.State != "TASK_STATE_COMPLETED" || len(task.Artifacts) != 1 || len(task.Artifacts[0].Parts) != 2 {
			t.Fatalf("%s: %s", parts, body)
		}
		p := task.Artifacts[0].Parts
		if string(p[0].Data) != `{"queue":"billing","urgent":true}` || *p[1].Text != `{"queue":"billing","urgent":true}` {
			t.Errorf("parts %s %s", p[0].Data, *p[1].Text)
		}
		_, body = post(t, s.URL+"/a2a", "tok-123456", `{"jsonrpc":"2.0","id":"g","method":"GetTask","params":{"id":"`+task.ID+`"}}`)
		if got := reply(t, body).Result.Task; got != nil || reply(t, body).Result.ID != task.ID || !strings.Contains(body, "TASK_STATE_COMPLETED") {
			t.Errorf("GetTask: %s", body)
		}
	}
}

func TestA2AErrors(t *testing.T) {
	s := a2aServer(t, triage(t), "", `{"queue":"billing","urgent":true}`)
	for _, c := range []struct {
		body string
		code int
		want string
	}{
		{`{`, -32700, ""},
		{`[]`, -32600, ""},
		{`{"id":1,"method":"SendMessage"}`, -32600, ""},
		{`{"jsonrpc":"2.0","id":1,"method":"message/unknown"}`, -32601, ""},
		{`{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"none"}}`, -32001, ""},
		{`{"jsonrpc":"2.0","id":1,"method":"CancelTask","params":{"id":"none"}}`, -32004, ""},
		{`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":7}`, -32602, ""},
		{send(`[]`), -32602, ""},
		{send(`[{"url":"http://x"}]`), -32005, ""},
		{send(`[{"data":[1]}]`), -32602, ""},
		{send(`[{"data":{}},{"data":{}}]`), -32602, ""},
	} {
		_, body := post(t, s.URL+"/a2a", "", c.body)
		if r := reply(t, body); r.Error == nil || r.Error.Code != c.code || !strings.Contains(r.Error.Message, c.want) {
			t.Errorf("%s: %s", c.body, body)
		}
	}
	if _, body := post(t, s.URL+"/a2a", "", send(`[{"text":"x"}]`), "A2A-Version", "0.3"); reply(t, body).Error == nil {
		t.Errorf("version: %s", body)
	}
	if code, _ := post(t, s.URL+"/a2a", "", send(`[{"text":"`+strings.Repeat("a", maxBody)+`"}]`)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("large body: %d", code)
	}
	// a page in a browser may send text/plain to localhost without asking first
	if code, _ := post(t, s.URL+"/a2a", "", send(`[{"text":"x"}]`), "Content-Type", "text/plain"); code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d", code)
	}
	for _, parts := range []string{`[{"data":{"message":5}}]`, `[{"data":{"message":"x","extra":1}}]`} { // as a tool call
		_, body := post(t, s.URL+"/a2a", "", send(parts))
		if task := reply(t, body).Result.Task; task == nil || task.Status.State != "TASK_STATE_FAILED" {
			t.Errorf("%s: %s", parts, body)
		}
	}
}

const twoInputs = `server "s" {
  a2a { action = add, version = "1" }
}
secret API_TOKEN
action "add" {
  description = "Add."
  input { a: int "A", b: int "B" }
  output { sum: str }
  do { {sum: GET("https://api.example.com/x").auth(API_TOKEN).get("tok")} }
}
action "other" {
  description = "Not served."
  output = int
  do { 1 }
}
`

func TestA2ATextNeedsOneStrInputAndAnswersAreScrubbed(t *testing.T) {
	s := a2aServer(t, twoInputs, "", "")
	_, body := post(t, s.URL+"/a2a", "", send(`[{"text":"hi"}]`))
	if r := reply(t, body); r.Error == nil || !strings.Contains(r.Error.Message, "a: int") || !strings.Contains(r.Error.Message, "b: int") {
		t.Errorf("text for two inputs: %s", body)
	}
	_, body = post(t, s.URL+"/a2a", "", send(`[{"data":{"a":1,"b":2}}]`))
	if strings.Contains(body, "s3cr3t") || !strings.Contains(body, `***`) || !strings.Contains(body, "TASK_STATE_COMPLETED") {
		t.Errorf("scrub: %s", body)
	}
	resp, _ := http.Get(s.URL + "/.well-known/agent-card.json")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(b), "other") {
		t.Errorf("card shows another action: %s", b)
	}
}

// Task 19's client against this server.
func TestA2ARoundTrip(t *testing.T) {
	s := a2aServer(t, triage(t), "tok-123456", `{"queue":"billing","urgent":true}`)
	ask := func(r a2a.Request) (any, error) {
		r.URL, r.Token, r.Allow = s.URL, "tok-123456", func(string) bool { return true }
		return a2a.Ask(context.Background(), a2a.NoRedirect, r)
	}
	v, err := ask(a2a.Request{Text: "Charged twice"})
	if err != nil || v != `{"queue":"billing","urgent":true}` {
		t.Errorf("text: %v %v", v, err)
	}
	v, err = ask(a2a.Request{Text: "Charged twice", WantData: true})
	b, _ := json.Marshal(v)
	if err != nil || string(b) != `{"queue":"billing","urgent":true}` {
		t.Errorf("data: %s %v", b, err)
	}
}

func TestNoA2ABlockNoEndpoint(t *testing.T) {
	s := a2aServer(t, "action \"one\" {\n  description = \"d\"\n  output = int\n  do { 1 }\n}\n", "", "")
	for _, path := range []string{"/.well-known/agent-card.json", "/a2a"} {
		if code, _ := post(t, s.URL+path, "", send(`[{"text":"x"}]`)); code != http.StatusNotFound {
			t.Errorf("%s: %d", path, code)
		}
	}
}

func TestOldTasksAreForgotten(t *testing.T) {
	k := &tasks{byID: map[string][]byte{}}
	for i := range keptTasks + 1 {
		k.put(strconv.Itoa(i), []byte("x"))
	}
	if k.get("0") != nil || k.get("1") == nil || len(k.byID) != keptTasks {
		t.Errorf("kept %d", len(k.byID))
	}
	k.put("big", make([]byte, keptBytes))
	if len(k.byID) != 1 || k.get("big") == nil {
		t.Errorf("after a large task: %d", len(k.byID))
	}
}
