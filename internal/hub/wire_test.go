package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/seal"
)

// messageBody is a SendMessage as the hub with the key hubKey sends it to d.
func (d *doorRig) messageBody(hubKey, id, from, to, text string) string {
	return rpcBody("SendMessage", messageForm{messageOf(Parcel{ID: id, From: from, To: to, Text: text}, "ROLE_USER", contextID(hubKey, from, d.hub.seal.Public(), to))})
}

func rpcBody(method string, params any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	return string(b)
}

type rpcSaid struct {
	ID     int
	Result json.RawMessage
	Error  *struct {
		Code int
		Data []struct {
			Type   string `json:"@type"`
			Reason string
			Domain string
		}
	}
}

// says sends body with the head's version and extensions and gives the JSON-RPC answer.
func (d *doorRig) says(key, version, extensions, body string) (out rpcSaid) {
	d.t.Helper()
	got, sealed, err := d.hub.toSealed(d.t.Context(), http.DefaultClient, d.s.URL, "/sessions", d.hub.seal.Public(),
		seal.Head{Key: key, Version: version, Extensions: extensions}, []byte(body), 1<<20)
	if err != nil || !sealed || json.Unmarshal(got.Body, &out) != nil {
		d.t.Fatal(sealed, err, string(got.Body))
	}
	return out
}

func TestA2AMethods(t *testing.T) {
	t.Parallel()
	d := newSide(t, "Alice", "api_work", "bob")
	key := sessionOf(d.connected("bob", 0))
	d.tick(d.session)
	task := map[string]string{"id": "t1"}
	send := func(to, id string) string { return d.messageBody(someHubKey, id, "web_page", to, "hi") }
	for _, x := range []struct {
		what, version, extensions, body string
		code                            int
		reason, domain                  string
	}{
		{"no version", "", sessionsURI, emptyFetch, -32009, "VERSION_NOT_SUPPORTED", "a2a-protocol.org"},
		{"another version", "0.3", sessionsURI, emptyFetch, -32009, "VERSION_NOT_SUPPORTED", "a2a-protocol.org"},
		{"the version comes first", "2.0", "", rpcBody("Nothing", nil), -32009, "VERSION_NOT_SUPPORTED", "a2a-protocol.org"},
		{"no extension", "1.0", "", emptyFetch, -32008, "EXTENSION_SUPPORT_REQUIRED", "a2a-protocol.org"},
		{"a later version of it", "1.0", strings.Replace(sessionsURI, "/v1", "/v2", 1), rpcBody("Nothing", nil), -32008, "EXTENSION_SUPPORT_REQUIRED", "a2a-protocol.org"},
		{"GetTask", "1.0", sessionsURI, rpcBody("GetTask", task), -32001, "TASK_NOT_FOUND", "a2a-protocol.org"},
		{"CancelTask", "1.0", sessionsURI, rpcBody("CancelTask", task), -32001, "TASK_NOT_FOUND", "a2a-protocol.org"},
		{"SendStreamingMessage", "1.0", sessionsURI, rpcBody("SendStreamingMessage", nil), -32004, "UNSUPPORTED_OPERATION", "a2a-protocol.org"},
		{"SubscribeToTask", "1.0", sessionsURI, rpcBody("SubscribeToTask", task), -32004, "UNSUPPORTED_OPERATION", "a2a-protocol.org"},
		{"GetExtendedAgentCard", "1.0", sessionsURI, rpcBody("GetExtendedAgentCard", nil), -32004, "UNSUPPORTED_OPERATION", "a2a-protocol.org"},
		{"CreateTaskPushNotificationConfig", "1.0", sessionsURI, rpcBody("CreateTaskPushNotificationConfig", nil), -32003, "PUSH_NOTIFICATION_NOT_SUPPORTED", "a2a-protocol.org"},
		{"GetTaskPushNotificationConfig", "1.0", sessionsURI, rpcBody("GetTaskPushNotificationConfig", nil), -32003, "PUSH_NOTIFICATION_NOT_SUPPORTED", "a2a-protocol.org"},
		{"ListTaskPushNotificationConfigs", "1.0", sessionsURI, rpcBody("ListTaskPushNotificationConfigs", nil), -32003, "PUSH_NOTIFICATION_NOT_SUPPORTED", "a2a-protocol.org"},
		{"DeleteTaskPushNotificationConfig", "1.0", sessionsURI, rpcBody("DeleteTaskPushNotificationConfig", nil), -32003, "PUSH_NOTIFICATION_NOT_SUPPORTED", "a2a-protocol.org"},
		{"an unknown method", "1.0", "x, " + sessionsURI, rpcBody("Nothing", nil), -32601, "METHOD_NOT_FOUND", "a2a-protocol.org"},
		{"no message", "1.0", sessionsURI, rpcBody("SendMessage", nil), -32602, "validation_error", "ostio"},
		{"bad fetch", "1.0", sessionsURI, rpcBody("ostio/fetch", []int{1}), -32602, "validation_error", "ostio"},
		{"a file", "1.0", sessionsURI, strings.Replace(send("api_work", "abcdefgh04"), `"text":"hi"`, `"url":"https://x.example/a.png"`, 1), -32005, "CONTENT_TYPE_NOT_SUPPORTED", "a2a-protocol.org"},
		{"no such session", "1.0", sessionsURI, send("no_such", "abcdefgh01"), -32050, "not_found", "ostio"},
		{"not JSON", "1.0", sessionsURI, `{`, -32700, "PARSE_ERROR", "a2a-protocol.org"},
		{"not JSON-RPC", "1.0", sessionsURI, `{"method":"SendMessage"}`, -32600, "INVALID_REQUEST", "a2a-protocol.org"},
	} {
		got := d.says(key, x.version, x.extensions, x.body)
		if got.Error == nil || got.Error.Code != x.code || len(got.Error.Data) != 1 || got.Error.Data[0].Type != "type.googleapis.com/google.rpc.ErrorInfo" ||
			got.Error.Data[0].Reason != x.reason || got.Error.Data[0].Domain != x.domain || got.Result != nil {
			t.Errorf("%s: %+v", x.what, got)
		}
	}

	if got := d.says(key, "1.0", sessionsURI, rpcBody("ListTasks", nil)); string(got.Result) != `{"nextPageToken":"","pageSize":0,"tasks":[],"totalSize":0}` {
		t.Errorf("ListTasks: %s", got.Result)
	}
	got := d.says(key, "1.0", sessionsURI, send("api_work", "abcdefgh02"))
	var m messageForm
	if json.Unmarshal(got.Result, &m) != nil || got.ID != 7 || m.Message.Role != "ROLE_AGENT" || m.Message.ID == "" || m.Message.ID == "abcdefgh02" ||
		m.Message.ContextID != contextID(d.hub.seal.Public(), "api_work", someHubKey, "web_page") || len(m.Message.Parts) != 1 {
		t.Errorf("SendMessage: %+v %s", got, got.Result)
	}
	_, talks := d.hub.talks.Snapshot()
	if e := d.hub.talks.Answer(talks[0].ID, "refuse", nil); e != nil {
		t.Fatal(e)
	}
	if got := d.says(key, "1.0", sessionsURI, send("api_work", "abcdefgh03")); got.Error == nil || got.Error.Code != -32051 || got.Error.Data[0].Reason != "talk_refused" {
		t.Errorf("refused: %+v", got)
	}
}

func TestContextID(t *testing.T) {
	t.Parallel()
	one := contextID("keyA", "api_work", "keyB", "web_page")
	if len(one) != 32 || one != contextID("keyB", "web_page", "keyA", "api_work") {
		t.Error("the two ends have different ids")
	}
	for _, x := range [][4]string{{"keyA", "api", "keyB", "web_page"}, {"keyC", "api_work", "keyB", "web_page"}, {"keyA", "web_page", "keyB", "api_work"}} {
		if contextID(x[0], x[1], x[2], x[3]) == one {
			t.Error("another conversation has the same id", x)
		}
	}

	d := newSide(t, "Alice", "api_work", "bob")
	key := sessionOf(d.connected("bob", 0))
	d.tick(d.session)
	good := messageOf(Parcel{ID: "abcdefgh01", From: "web_page", To: "api_work", Text: "hi"}, "ROLE_USER", contextID(someHubKey, "web_page", d.hub.seal.Public(), "api_work"))
	for what, change := range map[string]func(*wireMessage){
		"no id":                    func(m *wireMessage) { m.ContextID = "" },
		"another id":               func(m *wireMessage) { m.ContextID = one },
		"the extension not listed": func(m *wireMessage) { m.Extensions = nil },
		"a task":                   func(m *wireMessage) { m.TaskID = "t1" },
	} {
		bad := good
		change(&bad)
		if got := d.says(key, "1.0", sessionsURI, rpcBody("SendMessage", messageForm{bad})); got.Error == nil || what != "a task" && got.Error.Code != -32602 || what == "a task" && got.Error.Code != -32001 {
			t.Errorf("%s: %+v", what, got.Error)
		}
	}
	if _, talks := d.hub.talks.Snapshot(); len(talks) != 0 {
		t.Error("something was stored:", talks)
	}
}

// Both people reach each other, so a message can go either way: all of them belong to one conversation.
func TestOneContextInBothDirections(t *testing.T) {
	t.Parallel()
	a, b := newSide(t, "Alice", "api_work", "bob"), newSide(t, "Bob", "web_page", "alice")
	if e := b.hub.Connect(a.linkFor("bob"), "alice", true); e != nil {
		t.Fatal(e)
	}
	if e := a.hub.confirm(a.request().ID, nil, nil, 0, true); e != nil {
		t.Fatal(e)
	}
	b.hub.askAll(t.Context())
	if e := b.hub.confirm(b.request().ID, nil, nil, 0, false); e != nil {
		t.Fatal(e)
	}
	a.hub.askAll(t.Context())
	a.tick(a.session)
	b.tick(b.session)
	eventually(t, "both see the other", func() bool { return a.sees("web_page") && b.sees("api_work") })
	for i, from := range []*side{a, b, a, b} {
		to, text := b, "text "+string(rune('a'+i))
		if from == b {
			to = a
		}
		from.send(to, text)
		if i == 0 {
			a.allow(text)
			b.allow(text)
		}
		to.gets(text)
	}
	if _, talks := a.hub.talks.Snapshot(); len(talks) != 1 || len(talks[0].Messages) != 4 {
		t.Error(talks)
	}
}

func TestSessionCard(t *testing.T) {
	t.Parallel()
	d := newSide(t, "Alice the Owner", "api_work", "bob")
	d.connected("bob", 0)
	resp, err := http.Get(d.s.URL + "/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var c struct {
		Name, Description, Version string
		SupportedInterfaces        []struct{ URL, ProtocolBinding, ProtocolVersion string }
		Capabilities               struct {
			Streaming  bool
			Extensions []struct {
				URI, Description string
				Required         bool
			}
		}
		DefaultInputModes, DefaultOutputModes []string
		Skills                                []struct {
			ID, Name, Description string
			Tags                  []string
		}
	}
	if resp.StatusCode != 200 || json.Unmarshal(raw, &c) != nil {
		t.Fatal(resp.StatusCode, string(raw))
	}
	if c.Name != "Ostio" || c.Description == "" || c.Version == "" || len(c.DefaultInputModes) != 1 || len(c.DefaultOutputModes) != 1 ||
		len(c.Skills) != 1 || c.Skills[0].ID == "" || c.Skills[0].Name == "" || c.Skills[0].Description == "" || len(c.Skills[0].Tags) == 0 {
		t.Errorf("a required field is missing: %s", raw)
	}
	if len(c.SupportedInterfaces) != 1 || c.SupportedInterfaces[0].URL != d.hub.doorAddress()+"/sessions" ||
		c.SupportedInterfaces[0].ProtocolBinding != bindingURI || c.SupportedInterfaces[0].ProtocolVersion != "1.0" {
		t.Errorf("%+v", c.SupportedInterfaces)
	}
	if c.Capabilities.Streaming || len(c.Capabilities.Extensions) != 1 || c.Capabilities.Extensions[0].URI != sessionsURI || !c.Capabilities.Extensions[0].Required {
		t.Errorf("%+v", c.Capabilities)
	}
	for _, private := range []string{"Alice", "bob", "api_work", "cook", "Claude"} {
		if strings.Contains(string(raw), private) {
			t.Error("the public card tells", private)
		}
	}
}
