package interp

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// LOG writes one line each time it is evaluated, so the log counts how often an option argument is.
func TestOptionArgumentsAreEvaluatedOncePerStep(t *testing.T) {
	const opts = `.retry(LOG("opt-retry").then(1), safe).timeout(LOG("opt-timeout").then(5s))`
	counts := func(t *testing.T, rt *Runtime) {
		t.Helper()
		logs := rt.Log.(interface{ String() string }).String()
		if r, d := strings.Count(logs, "opt-retry"), strings.Count(logs, "opt-timeout"); r != 1 || d != 1 {
			t.Errorf("retry evaluated %d times, timeout %d times, want 1 and 1; log:\n%s", r, d, logs)
		}
	}
	for _, verb := range []string{"GET", "POST", "DELETE"} {
		l := &reqLog{status: []int{503, 200}}
		rt := realRT(t, web(l.server(t), "", verb+`("$U/x")`+opts), keys)
		rt.SetRetrySleep(func(time.Duration) {})
		if got := call(t, rt, "t", ""); got != `{"ok":true}` || l.count() != 2 {
			t.Errorf("%s: %s after %d requests", verb, got, l.count())
		}
		counts(t, rt)
	}
	// an answer that does not fit is asked for again within the same step
	l := &llmServer{replies: [][2]any{toolReply(`{"name":"Dana","n":"three"}`), toolReply(`{"name":"Dana","n":3}`)}}
	rt := llmRT(t, l, ask("Row", `LLM("who")`+opts))
	rt.Log = &bytes.Buffer{}
	if got := call(t, rt, "t", ""); got != `{"name":"Dana","n":3}` {
		t.Errorf("LLM: %s", got)
	}
	counts(t, rt)
}
