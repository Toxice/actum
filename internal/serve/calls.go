package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/value"
)

// calls runs the actions that webhooks and A2A ask for. A caller that hangs up does not stop its action
// halfway; only the action's own time limit does, and a shutdown once its limit ends. MCP is different: there
// a cancel is a request to stop.
type calls struct {
	rt      *interp.Runtime
	quit    context.Context
	cut     context.CancelFunc
	running atomic.Int32
}

func newCalls(rt *interp.Runtime) *calls {
	c := &calls{rt: rt}
	c.quit, c.cut = context.WithCancel(context.Background())
	return c
}

func (c *calls) run(r *http.Request, action string, args *value.Object) (any, *errs.Error) {
	c.running.Add(1)
	defer c.running.Add(-1)
	ctx, cancel := context.WithCancel(interp.WithCaller(context.WithoutCancel(r.Context()), "outside")) // never "local": that is the user
	defer cancel()
	defer context.AfterFunc(c.quit, cancel)()
	v, e := c.rt.Call(ctx, action, args)
	if e != nil && r.Context().Err() != nil { // the answer reaches nobody
		b, _ := json.Marshal(map[string]any{"event": "call_failed", "action": action, "path": r.URL.Path, "error": e})
		c.rt.LogLine(string(b))
	}
	return v, e
}

// stop cancels the calls still running and gives them a moment to end and log.
func (c *calls) stop() {
	c.cut()
	for end := time.Now().Add(time.Second); c.running.Load() > 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
}
