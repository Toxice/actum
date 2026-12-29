package serve

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/errs"
)

type fakeBackend struct{ now bool }

func (b *fakeBackend) Send(_ *http.Request, m a2a.Message, now bool) (a2a.Task, *RPCError) {
	b.now = now
	return NewTask(m.ContextID), nil
}

func (b *fakeBackend) Get(string) (a2a.Task, bool) { return a2a.Task{}, false }

func (b *fakeBackend) Cancel(id string) (a2a.Task, *RPCError) {
	return a2a.Task{ID: id, Status: a2a.Status{State: "TASK_STATE_CANCELED"}}, nil
}

func TestBackendGetsNow(t *testing.T) {
	t.Parallel()
	b := &fakeBackend{}
	s := httptest.NewServer(A2AHandler(newRT(t, twoInputs, nil), b, 1<<20))
	t.Cleanup(s.Close)
	for _, c := range []struct {
		body string
		want bool
	}{
		{send(`[{"text":"x"}]`), false},
		{strings.Replace(send(`[{"text":"x"}]`), `"params":{`, `"params":{"configuration":{"returnImmediately":true},`, 1), true},
		{strings.Replace(send03(`[{"kind":"text","text":"x"}]`), `"params":{`, `"params":{"configuration":{"blocking":false},`, 1), true},
		{strings.Replace(send03(`[{"kind":"text","text":"x"}]`), `"params":{`, `"params":{"configuration":{"blocking":true},`, 1), false},
		{send03(`[{"kind":"text","text":"x"}]`), false},
		{strings.Replace(send(`[{"text":"x"}]`), `"params":{`, `"params":{"configuration":7,`, 1), false}, // ignored, as before
	} {
		b.now = !c.want
		if _, body := post(t, s.URL, "", c.body); b.now != c.want || strings.Contains(body, `"error"`) {
			t.Errorf("%s: now=%v %s", c.body, b.now, body)
		}
	}

	_, body := post(t, s.URL, "", `{"jsonrpc":"2.0","id":1,"method":"CancelTask","params":{"id":"t1"}}`)
	if r := reply(t, body); r.Result.ID != "t1" || !strings.Contains(body, "TASK_STATE_CANCELED") {
		t.Errorf("cancel: %s", body)
	}
	_, body = post(t, s.URL, "", `{"jsonrpc":"2.0","id":1,"method":"tasks/cancel","params":{"id":"t1"}}`)
	if !strings.Contains(body, `"canceled"`) || !strings.Contains(body, `"kind":"task"`) {
		t.Errorf("cancel 0.3: %s", body)
	}
	code, body := post(t, s.URL, "", send(`[{"text":"`+strings.Repeat("a", 1<<20)+`"}]`))
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(body, "larger than 1 MB") {
		t.Errorf("large body: %d %s", code, body)
	}
}

func TestFinishWorkingTask(t *testing.T) {
	t.Parallel()
	rt := newRT(t, twoInputs, nil)
	rt.Secrets["API_TOKEN"] = "api-s3cr3t"
	w := NewTask("ctx")
	if w.ID == "" || w.ContextID != "ctx" || w.Status.State != "TASK_STATE_WORKING" || w.Status.Timestamp == "" {
		t.Fatalf("new task %+v", w)
	}
	done := Finish(rt, w, "key api-s3cr3t", nil)
	if done.ID != w.ID || done.Status.State != "TASK_STATE_COMPLETED" || *done.Artifacts[0].Parts[1].Text != "key ***" {
		t.Errorf("done %+v", done)
	}
	failed := Finish(rt, w, nil, errs.New("boom", "it saw api-s3cr3t", "fix"))
	p := failed.Status.Message.Parts
	if failed.ID != w.ID || failed.Status.State != "TASK_STATE_FAILED" || failed.Artifacts != nil || strings.Contains(*p[0].Text+string(p[1].Data), "s3cr3t") {
		t.Errorf("failed %+v", failed)
	}
}
