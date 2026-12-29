package interp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/host"
)

// real is a runtime on a real file store in a temp folder; nothing here reaches outside the machine.
func real(t *testing.T, src string) *Runtime {
	t.Helper()
	return newRT(t, src, host.NewReal(t.TempDir(), nil))
}

// free fails the test if a key is still locked after the call that used it.
func free(t *testing.T, rt *Runtime, keys ...string) {
	t.Helper()
	for _, k := range keys {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		unlock, err := rt.Host.Store().Lock(ctx, k)
		if err != nil {
			t.Errorf("%q is still locked: %v", k, err)
			continue
		}
		unlock()
	}
}

const addItem = `script "add" { input { n: int }, do { KV("items", []).append(input.n).SAVE("items") } }
`

func TestKVDefault(t *testing.T) {
	rt := real(t, one(`[KV("no", 5), KV("no"), KV("no", [1]).len()]`)+
		`script "put" { do { then(7).SAVE("k").then([KV("k", 1), then(null).SAVE("k"), KV("k", 9)]) } }`)
	if got := call(t, rt, "t", ""); got != "[5,null,1]" {
		t.Errorf("got %s", got)
	}
	if got := call(t, rt, "put", ""); got != "[7,null,null]" { // a stored null is a stored value
		t.Errorf("got %s", got)
	}
}

func TestParallelMapKeepsUpdates(t *testing.T) {
	rt := real(t, addItem+one(`range(20).map(add(n: _)).then(KV("items")).len()`))
	if got := call(t, rt, "t", ""); got != "20" {
		t.Errorf("got %s", got)
	}
	rt = real(t, one(`range(20).map(KV("items", []).append(_).SAVE("items")).then(KV("items")).len()`))
	if got := call(t, rt, "t", ""); got != "20" {
		t.Errorf("inline: got %s", got)
	}
	free(t, rt, "items")
}

func TestNestedActionNoDeadlock(t *testing.T) {
	rt := real(t, addItem+one(`KV("items", []).as(old).tap(add(n: 1)).then(KV("items")).SAVE("items").len()`))
	start := time.Now()
	if got := call(t, rt, "t", ""); got != "1" || time.Since(start) > 3*time.Second {
		t.Errorf("got %s after %s", got, time.Since(start))
	}
	free(t, rt, "items")
}

func TestSiblingsUnderHolder(t *testing.T) {
	rt := real(t, addItem+one(`KV("items", []).tap(range(20).map(add(n: _))).then(KV("items")).SAVE("items").len()`))
	if got := call(t, rt, "t", ""); got != "20" {
		t.Errorf("got %s", got)
	}
	// two levels: each item holds the key and calls a script that takes it again
	rt = real(t, addItem+`script "two" { input { n: int }, do { KV("items", []).tap(add(n: input.n)).then(KV("items")).SAVE("items") } }
`+one(`KV("items", []).tap(range(10).map(two(n: _))).then(KV("items")).SAVE("items").len()`))
	if got := call(t, rt, "t", ""); got != "10" {
		t.Errorf("nested: got %s", got)
	}
	free(t, rt, "items")
}

// The SAVE is in a called script: the caller's KV must still hold the key, or parallel callers lose updates.
func TestSaveInCalleeLocksTheCaller(t *testing.T) {
	rt := real(t, `script "put" { input { v: int }, do { input.v.SAVE("n") } }
script "bump" { do { KV("n", 0).then(put(v: _ + 1)) } }
`+one(`range(20).map(bump()).then(KV("n"))`))
	if got := call(t, rt, "t", ""); got != "20" {
		t.Errorf("got %s", got)
	}
	free(t, rt, "n")
}

func TestReadOnlyKVTakesNoLock(t *testing.T) {
	rt := real(t, one(`KV("k", "free")`))
	unlock, err := rt.Host.Store().Lock(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	start := time.Now()
	if got := call(t, rt, "t", ""); got != `"free"` || time.Since(start) > time.Second {
		t.Errorf("got %s after %s", got, time.Since(start))
	}
}

func TestLockWaitNamesTheKey(t *testing.T) {
	rt := real(t, `action "t" { description = "d", output = any, timeout = 200ms, do { KV("tasks", []).SAVE("tasks").catch("caught") } }`)
	rt = real(t, `action "t" { description = "d", output = any, timeout = 200ms, do { KV("tasks", []).SAVE("tasks") } }`)
	unlock, err := rt.Host.Store().Lock(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	start := time.Now()
	_, e := rt.Call(context.Background(), "t", nil)
	if e == nil || e.Code != "timeout" || !strings.Contains(e.Message, `"tasks"`) || e.Where == "" || time.Since(start) > 2*time.Second {
		t.Fatalf("err = %+v after %s", e, time.Since(start))
	}
}

// Every way out of a scope releases what it holds.
func TestHoldsAreReleased(t *testing.T) {
	for name, c := range map[string]struct{ chain, want string }{
		"error":             {`KV("k", 0).then(FAIL("boom", "m")).SAVE("k")`, "!boom"},
		"caught":            {`then(KV("k", 0).then(FAIL("boom", "m"))).catch(1).SAVE("z")`, "1"},
		"no SAVE":           {`KV("k", 0).when(false, _.SAVE("k"))`, "0"},
		"item without SAVE": {`range(3).map(KV("k", 0).when(false, _.SAVE("k")))`, "[0,0,0]"},
		"item error":        {`range(3).map(KV("k", 0).then(FAIL("boom", "m")).SAVE("k"))`, "!boom"},
		"callee error":      {`bad().catch(2)`, "2"},
	} {
		t.Run(name, func(t *testing.T) {
			rt := real(t, `script "bad" { do { KV("k", 0).then(FAIL("boom", "m")).SAVE("k") } }`+"\n"+one(c.chain))
			start := time.Now()
			if got := call(t, rt, "t", ""); got != c.want || time.Since(start) > 3*time.Second {
				t.Errorf("got %s after %s, want %s", got, time.Since(start), c.want)
			}
			free(t, rt, "k")
		})
	}
}

// probeHost runs probe inside an HTTP call, to look at the locks in the middle of a chain.
type probeHost struct {
	host.Host
	probe func(ctx context.Context) (*host.HTTPResponse, error)
}

func (h probeHost) HTTP(ctx context.Context, _ host.HTTPRequest) (*host.HTTPResponse, error) {
	return h.probe(ctx)
}

func TestHoldsOnCatchPanicAndTimeout(t *testing.T) {
	ok := &host.HTTPResponse{Status: 200, Body: []byte("free"), ContentType: "text/plain"}
	h := &probeHost{Host: host.NewReal(t.TempDir(), nil)}
	try := func(k string) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		unlock, err := h.Store().Lock(ctx, k)
		if err == nil {
			unlock()
		}
		return err == nil
	}
	rt := newRT(t, `action "caught" { description = "d", output = any, do {
  KV("outer", 0).then(KV("inner", 0).then(FAIL("boom", "m")).SAVE("inner")).catch(null).then(GET("https://x.com/")).SAVE("outer") } }
action "slow" { description = "d", output = any, timeout = 100ms, do { KV("k", 0).then(GET("https://x.com/")).SAVE("k") } }`, h)

	// catch drops the holds of the step it swallowed, and keeps the ones taken before it
	h.probe = func(context.Context) (*host.HTTPResponse, error) {
		if !try("inner") {
			t.Error("inner is still held after catch")
		}
		if try("outer") {
			t.Error("outer was released by catch")
		}
		return ok, nil
	}
	if got := call(t, rt, "caught", ""); got != `"free"` {
		t.Errorf("got %s", got)
	}
	h.probe = func(context.Context) (*host.HTTPResponse, error) { panic("boom") }
	if got := call(t, rt, "slow", ""); got != "!internal_error" || !try("k") {
		t.Errorf("after a panic: %s, free = %v", got, try("k"))
	}
	h.probe = func(ctx context.Context) (*host.HTTPResponse, error) { <-ctx.Done(); return nil, ctx.Err() }
	if got := call(t, rt, "slow", ""); got != "!timeout" || !try("k") {
		t.Errorf("after a timeout: %s", got)
	}
}
