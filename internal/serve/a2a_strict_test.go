package serve

import (
	"strings"
	"testing"
)

// What a gateway in front of /a2a reads must be what runs: nothing may hide a second value behind the first.
func TestA2ARefusesAmbiguousRequests(t *testing.T) {
	s := a2aServer(t, triage(t), "", `{"queue":"billing","urgent":true}`)
	text := `[{"kind":"text","text":"safe"}]`
	send10 := func(parts string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":` + parts + `}}}`
	}
	evil := `[{"kind":"text","text":"evil"}]`
	for _, body := range []string{
		send03(`[{"kind":"text","text":"safe","data":{"message":"evil"}}]`),
		send03(`[{"kind":"data","text":"safe","data":{"message":"evil"}}]`),
		send03(`[{"kind":"text","data":{"message":"evil"}}]`),
		send03(`[{"text":"no kind"}]`),
		send03(`[{"kind":"file","file":{"uri":""},"text":"evil"}]`),
		send10(`[{"text":"safe","data":{"message":"evil"}}]`),
		send10(`[{"text":"evil","url":""}]`),
		strings.Replace(send03(text), `"parts":`, `"Parts":`+evil+`,"parts":`, 1),
		strings.Replace(send03(text), `"parts":`+text, `"parts":`+text+`,"parts":`+evil, 1),
		strings.Replace(send03(text), `"params":{`, `"params":{"Message":{"kind":"message","messageId":"e","role":"user","parts":`+evil+`},`, 1),
		strings.Replace(send03(text), `"message":`, `"MESSAGE":`, 1),
		strings.Replace(send03(text), `"method":"message/send"`, `"method":"tasks/get","Method":"message/send"`, 1),
		send03(`[{"kind":"data","data":{"message":"safe","message":"evil"}}]`),
	} {
		_, got := post(t, s.URL+"/a2a", "", body)
		r := parse03(t, got)
		if r.Error == nil && r.Result.Status.State != "failed" && !strings.Contains(got, "TASK_STATE_FAILED") {
			t.Errorf("accepted %s\n got %s", body, got)
		}
	}
	// "content" is HTTP+JSON's word: a JSON-RPC request's parts are its parts
	body := strings.Replace(send03(`[{"kind":"data","data":{"message":"Charged twice"}}]`), `"parts":`, `"content":`+evil+`,"parts":`, 1)
	if _, got := post(t, s.URL+"/a2a", "", body); parse03(t, got).Result.Status.State != "completed" {
		t.Errorf("content beside parts: %s", got)
	}
	// data keys are the user's: two that differ only in case are two keys
	if _, got := post(t, s.URL+"/a2a", "", send03(`[{"kind":"data","data":{"message":"Charged twice","Message":"x"}}]`)); parse03(t, got).Error != nil {
		t.Errorf("case in data: %s", got)
	}
}
