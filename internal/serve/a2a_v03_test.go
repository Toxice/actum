package serve

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"context"

	"github.com/toxice/ostio-cli/internal/a2a"
)

func send03(parts string) string {
	return `{"jsonrpc":"2.0","id":7,"method":"message/send","params":{"message":{"kind":"message","messageId":"m","role":"user","parts":` + parts + `}}}`
}

type reply03 struct {
	ID     json.RawMessage
	Result struct {
		Kind, ID, ContextID string
		Status              struct{ State string }
		Artifacts           []struct {
			Parts []struct {
				Kind, Text string
				Data       json.RawMessage
			}
		}
	}
	Error *struct {
		Code    int
		Message string
	}
}

func parse03(t *testing.T, body string) reply03 {
	t.Helper()
	var r reply03
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return r
}

func TestA2AV03SendMessage(t *testing.T) {
	s := a2aServer(t, triage(t), "tok-123456", `{"queue":"billing","urgent":true}`)
	get := func(method, id string) string {
		_, body := post(t, s.URL+"/a2a", "tok-123456", `{"jsonrpc":"2.0","id":"g","method":"`+method+`","params":{"id":"`+id+`"}}`)
		return body
	}
	for _, parts := range []string{`[{"kind":"text","text":"Charged twice"}]`, `[{"kind":"data","data":{"message":"Charged twice"}}]`} {
		_, body := post(t, s.URL+"/a2a", "tok-123456", send03(parts), "A2A-Version", "0.3")
		r := parse03(t, body)
		if string(r.ID) != "7" || r.Result.Kind != "task" || r.Result.Status.State != "completed" || r.Result.ContextID == "" || len(r.Result.Artifacts) != 1 {
			t.Fatalf("%s: %s", parts, body)
		}
		p := r.Result.Artifacts[0].Parts
		if len(p) != 2 || p[0].Kind != "data" || string(p[0].Data) != `{"queue":"billing","urgent":true}` || p[1].Kind != "text" {
			t.Error(body)
		}
		if body := get("tasks/get", r.Result.ID); parse03(t, body).Result.ID != r.Result.ID || parse03(t, body).Result.Status.State != "completed" {
			t.Error("tasks/get:", body)
		}
		// each answer is in the version of its request
		if body := get("GetTask", r.Result.ID); !strings.Contains(body, "TASK_STATE_COMPLETED") || strings.Contains(body, `"kind"`) {
			t.Error("GetTask:", body)
		}
	}
	if code, _ := post(t, s.URL+"/a2a", "", send03(`[{"kind":"text","text":"x"}]`)); code != http.StatusUnauthorized {
		t.Error("no token:", code)
	}
	_, body := post(t, s.URL+"/a2a", "tok-123456", send03(`[{"kind":"data","data":{"message":5}}]`))
	if r := parse03(t, body); r.Result.Status.State != "failed" || !strings.Contains(body, `"role":"agent"`) {
		t.Error(body)
	}
}

func TestA2AV03Errors(t *testing.T) {
	s := a2aServer(t, triage(t), "", `{"queue":"billing","urgent":true}`)
	call := func(method string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":{"id":"x"}}`
	}
	cases := []struct {
		body    string
		version string
		code    int
	}{
		{call("tasks/get"), "", -32001},
		{call("tasks/cancel"), "0.3.0", -32004},
		{call("message/stream"), "", -32004},
		{call("tasks/resubscribe"), "", -32004},
		{call("SendStreamingMessage"), "1.0", -32004},
		{call("SubscribeToTask"), "", -32004},
		{call("tasks/pushNotificationConfig/set"), "", -32003},
		{call("tasks/pushNotificationConfig/list"), "", -32003},
		{call("CreateTaskPushNotificationConfig"), "1.0", -32003},
		{call("DeleteTaskPushNotificationConfig"), "", -32003},
		{call("tasks/list"), "", -32601},
		{call("tasks/get"), "1.0", -32600},
		{call("GetTask"), "0.3", -32009},
		{call("tasks/get"), "0.30", -32600},
		{send03(`[]`), "", -32602},
		{send03(`7`), "", -32602},
		{send03(`[7]`), "", -32602},
		{`{"jsonrpc":"2.0","id":1,"method":"message/send"}`, "", -32602},
		{`{"jsonrpc":"2.0","id":1,"method":"message/send","params":{"message":null}}`, "", -32602},
		{`{"jsonrpc":"2.0","id":1,"method":"message/send","params":{"message":"hi"}}`, "", -32602},
		{send03(`[{"kind":"file","file":{"uri":"http://x"}}]`), "", -32005},
		{send03(`[{"kind":"file","file":{"bytes":"aGk="}}]`), "", -32005},
		{send03(`[{"kind":"file","file":{}}]`), "", -32005},
		{send03(`[{"kind":"data","data":{"value":[1]},"metadata":{"data_part_compat":true}}]`), "", -32602},
		{strings.Replace(send03(`[{"kind":"text","text":"x"}]`), `"messageId"`, `"taskId":"t","messageId"`, 1), "", -32004},
	}
	for _, c := range cases {
		_, body := post(t, s.URL+"/a2a", "", c.body, "A2A-Version", c.version)
		if r := parse03(t, body); r.Error == nil || r.Error.Code != c.code {
			t.Errorf("%s %q: want %d, got %s", c.body, c.version, c.code, body)
		}
	}
}

// legacyOnly is the client as it sees a server whose card has only the 0.3 fields.
type legacyOnly struct{ sent *[]string }

func (l legacyOnly) Do(r *http.Request) (*http.Response, error) {
	resp, err := a2a.NoRedirect.Do(r)
	if err != nil || r.Method != http.MethodGet {
		*l.sent = append(*l.sent, r.Header.Get("A2A-Version"))
		return resp, err
	}
	var card map[string]any
	err = json.NewDecoder(resp.Body).Decode(&card)
	resp.Body.Close()
	delete(card, "supportedInterfaces")
	b, _ := json.Marshal(card)
	resp.Body = io.NopCloser(strings.NewReader(string(b)))
	return resp, err
}

func TestA2AV03RoundTrip(t *testing.T) {
	s := a2aServer(t, triage(t), "tok-123456", `{"queue":"billing","urgent":true}`)
	var sent []string
	v, err := a2a.Ask(context.Background(), legacyOnly{&sent}, a2a.Request{URL: s.URL, Text: "Charged twice", Token: "tok-123456", WantData: true,
		Allow: func(string) bool { return true }})
	b, _ := json.Marshal(v)
	if err != nil || string(b) != `{"queue":"billing","urgent":true}` || len(sent) != 1 || sent[0] != "0.3" {
		t.Errorf("%s %v %v", b, err, sent)
	}
}
