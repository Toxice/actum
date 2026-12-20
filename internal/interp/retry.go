package interp

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"time"

	"github.com/toxice/actum/internal/errs"
)

// callKind says what an outgoing call is, because only some kinds are safe to repeat (spec 5.11).
// MCP and LLM calls arrive in Task 8; their kinds are defined here so the rules live in one place.
type callKind string

const (
	httpRead  callKind = "httpRead"  // GET, HEAD
	httpWrite callKind = "httpWrite" // POST, PUT, PATCH, DELETE
	mcpCall   callKind = "mcpCall"
	runCall   callKind = "runCall"
	llmCall   callKind = "llmCall"
)

const (
	backoffBase = 500 * time.Millisecond
	backoffCap  = 30 * time.Second
)

// retryPolicy is one action's retry line. Sleep and Jitter are injectable for tests; Log gets one JSON line per retry.
type retryPolicy struct {
	Max    int
	Safe   bool
	Sleep  func(time.Duration) // nil: wait on a timer that the ctx can cut short
	Jitter func() float64      // in [0,1); nil: math/rand
	Log    func(line string)
}

// afterErr is a transient error whose server asked for a wait (Retry-After).
type afterErr struct {
	err   *errs.Error
	after time.Duration
}

func (e *afterErr) Error() string { return e.err.Error() }
func (e *afterErr) Unwrap() error { return e.err }

// withRetry runs do until it succeeds, fails for good, or the retries run out. attempt counts from 0.
func withRetry(ctx context.Context, pol retryPolicy, kind callKind, do func(attempt int) error) error {
	for attempt := 0; ; attempt++ {
		err := do(attempt)
		if err == nil || attempt >= pol.Max || !pol.allows(kind) || !transient(err) || ctx.Err() != nil {
			return err
		}
		d := pol.backoff(attempt)
		var ra *afterErr
		if errors.As(err, &ra) && ra.after > 0 {
			d = min(ra.after, backoffCap)
		}
		if dl, ok := ctx.Deadline(); ok && time.Now().Add(d).After(dl) {
			return err // the wait would end past the action's deadline: report the real cause, not an uncatchable timeout
		}
		if pol.Log != nil {
			var ee *errs.Error
			errors.As(err, &ee)
			pol.Log(fmt.Sprintf(`{"event":"retry","call":%q,"attempt":%d,"error":%q}`, kind, attempt+1, ee.Code))
		}
		if pol.Sleep != nil {
			pol.Sleep(d)
		} else {
			t := time.NewTimer(d)
			select {
			case <-t.C:
			case <-ctx.Done():
			}
			t.Stop()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// allows: without `safe`, only calls that are safe to repeat are retried.
func (p retryPolicy) allows(k callKind) bool {
	return p.Safe || k == httpRead || k == llmCall
}

// backoff is 0.5s x 2^n, capped at 30s, then +-20% jitter (so late waits spread over 24s..36s).
func (p retryPolicy) backoff(n int) time.Duration {
	d := backoffCap // 0.5s << 6 is already past the cap; stopping there keeps the shift from overflowing
	if n < 6 {
		d = backoffBase << n
	}
	j := rand.Float64
	if p.Jitter != nil {
		j = p.Jitter
	}
	return time.Duration(float64(d) * (1 + 0.2*(2*j()-1)))
}

// transient is a failure that may go away by itself: network errors, call timeouts, 408/425/429/5xx
// (the host and doHTTP mark these Retryable), MCP transport errors, and LLM 429/529.
func transient(err error) bool {
	var ee *errs.Error
	if !errors.As(err, &ee) {
		return false
	}
	return ee.Retryable || ee.Code == "timeout" || ee.Code == "mcp_transport" ||
		(ee.Code == "llm_error" && (ee.Status == 429 || ee.Status == 529))
}

// policy is the retry line of the action we are in. A fn inherits its caller's, and a script has none.
func (f *frame) policy() retryPolicy {
	p := retryPolicy{Sleep: f.rt.retrySleep, Jitter: f.rt.retryJitter, Log: f.rt.logLine}
	if f.action != nil {
		p.Max, p.Safe = f.action.Retry, f.action.RetrySafe
	}
	return p
}

// retry runs one outgoing call under the frame's policy and gives back the error record.
func (f *frame) retry(kind callKind, do func(attempt int) error) *errs.Error {
	err := withRetry(f.ctx, f.policy(), kind, do)
	if err == nil {
		return nil
	}
	var ee *errs.Error
	if errors.As(err, &ee) {
		return ee
	}
	return f.hostErr(err)
}

// logLine writes one line to the runtime log (stderr by default, never stdout).
func (rt *Runtime) logLine(s string) {
	rt.logMu.Lock()
	defer rt.logMu.Unlock()
	fmt.Fprintln(rt.Log, s)
}
