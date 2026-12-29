package interp

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/host"
)

// askHost sends ASK over a client that reaches one local server whatever the URL says.
type askHost struct {
	host.Host
	env    map[string]string
	client *http.Client
}

func (h askHost) Getenv(n string) (string, bool) { v, ok := h.env[n]; return v, ok }
func (h askHost) Ask(ctx context.Context, r host.AskRequest) (any, error) {
	return a2a.Ask(ctx, h.client, r)
}

func partner(t *testing.T, reply func() string, sent *[]string) askHost {
	t.Helper()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "agent-card.json") {
			io.WriteString(w, `{"name":"p","supportedInterfaces":[{"url":"https://research.partner.example/a2a","protocolBinding":"JSONRPC","protocolVersion":"1.0"}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		*sent = append(*sent, r.Host+" "+r.Header.Get("Authorization")+" "+string(b))
		result := reply()
		if strings.Contains(string(b), `"GetTask"`) { // GetTask's result is the task itself
			result = strings.TrimSuffix(strings.TrimPrefix(result, `{"task":`), `}`)
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":"1","result":`+result+`}`)
	}))
	t.Cleanup(s.Close)
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, s.Listener.Addr().String())
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return askHost{env: map[string]string{"PARTNER_KEY": "sekret-token"}, client: &http.Client{Transport: tr}}
}

func TestResearchDeskEndToEnd(t *testing.T) {
	var sent []string
	h := partner(t, func() string {
		return `{"message":{"parts":[{"text":"A summary. You sent sekret-token."}]}}`
	}, &sent)
	rt := New(loadFile(t, "../../examples/research_desk.act"), h)
	defer rt.Close()
	v, err := rt.Call(context.Background(), "summarize_url", obj(t, `{"url":"https://news.example/a"}`))
	if got := result(t, v, err); got != `{"summary":"A summary. You sent sekret-token."}` {
		t.Fatal(got)
	}
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "research.partner.example Bearer sekret-token ") || !strings.Contains(sent[0], "Summarize https://news.example/a in three sentences.") {
		t.Fatalf("sent %v", sent)
	}
}

func TestAskSteps(t *testing.T) {
	reply := `{"message":{"parts":[{"text":"txt"},{"data":{"n":2}}]}}`
	var sent []string
	h := partner(t, func() string { return reply }, &sent)
	src := `secret PARTNER_KEY
script "text" { do { ASK("https://research.partner.example", "q") } }
script "data" { do { ASK("https://research.partner.example", "q").as(a).check({n: int}) } }
script "raw" { do { ASK("https://research.partner.example", "q").raw().get("parts.0.text") } }
script "basic" { do { ASK("https://research.partner.example", "q").auth(basic("u", PARTNER_KEY)) } }
script "slow" { do { ASK("https://research.partner.example", "q").timeout(1s) } }
script "built" { input { to: str }, do { ASK(input.to, "q") } }
script "bad" { do { ASK("ftp://research.partner.example", "q").catch(_.code) } }
`
	rt := newRT(t, src, h)
	for name, want := range map[string]string{"text": `"txt"`, "data": `{"n":2}`, "raw": `"txt"`, "basic": `"txt"`} {
		if got := call(t, rt, name, ""); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
	if !strings.Contains(strings.Join(sent, "\n"), "Basic dTpzZWtyZXQtdG9rZW4=") {
		t.Errorf("basic auth not sent: %v", sent)
	}
	before := len(sent)
	if got := call(t, rt, "built", `{"to":"https://other.example"}`); got != "!permission_denied" || len(sent) != before {
		t.Errorf("built target: %s", got)
	}
	reply = `{"task":{"id":"1","status":{"state":"TASK_STATE_WORKING"}}}`
	_, err := rt.Call(context.Background(), "slow", nil)
	if err == nil || err.Code != "timeout" || !strings.Contains(err.Message, "ASK") {
		t.Errorf("slow: %v", err)
	}
	reply = `{"task":{"id":"1","status":{"state":"TASK_STATE_FAILED","message":{"parts":[{"text":"` + strings.Repeat("x", 5000) + ` sekret-token"}]}}}}`
	_, err = rt.Call(context.Background(), "text", nil)
	if err == nil || err.Code != "a2a_error" || len(err.Message) > 2200 || strings.Contains(err.Message, "sekret") {
		t.Errorf("failed task: %v", err)
	}
}
