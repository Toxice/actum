package interp

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/value"
)

// callKind says what an outgoing call is, because only some kinds are safe to repeat (design 5.4).
type callKind string

const (
	httpRead   callKind = "httpRead"  // GET, HEAD, OPTIONS
	httpWrite  callKind = "httpWrite" // POST, PUT, PATCH, DELETE
	mcpCall    callKind = "mcpCall"
	runCall    callKind = "runCall"
	llmCall    callKind = "llmCall"
	actionCall callKind = "actionCall"
	askCall    callKind = "askCall"
	grpcCall   callKind = "grpcCall"
)

const (
	backoffBase = 500 * time.Millisecond
	backoffCap  = 30 * time.Second
)

// retryPolicy is one step's retry option. Sleep and Jitter are injectable for tests; Log gets one JSON line per retry.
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
// (the host and the HTTP steps mark these Retryable), MCP transport errors, and LLM 408/429/5xx.
func transient(err error) bool {
	var ee *errs.Error
	if !errors.As(err, &ee) {
		return false
	}
	return ee.Retryable || ee.Code == "timeout" || ee.Code == "mcp_transport" ||
		(ee.Code == "llm_error" && (ee.Status == 408 || ee.Status == 429 || ee.Status >= 500))
}

// opt finds the option of s called name.
func (f *frame) opt(s *ast.Step, name string) (*ast.Step, bool) {
	for _, o := range s.Opts {
		if o.Name == name {
			return o, true
		}
	}
	return nil, false
}

// duration is the value of the step's timeout option, or 0 without one.
func (f *frame) duration(s *ast.Step) (time.Duration, *errs.Error) {
	o, ok := f.opt(s, "timeout")
	if !ok {
		return 0, nil
	}
	d, err := arg[time.Duration](f, o, 0, "a duration such as 30s")
	if err == nil && d <= 0 {
		err = errs.New("type_error", "timeout needs a duration longer than zero", "write timeout(30s)")
	}
	return d, err
}

// sending is one step's retry and timeout, read once: an option argument may have effects.
type sending struct {
	policy retryPolicy
	limit  time.Duration // for each try; 0: only the action's own limit
}

// sending reads the options of s. limit is what applies without a timeout(), as an api block's does.
func (f *frame) sending(s *ast.Step, limit time.Duration) (sending, *errs.Error) {
	o := sending{policy: retryPolicy{Sleep: f.rt.retrySleep, Jitter: f.rt.retryJitter, Log: f.rt.logLine}, limit: limit}
	if r, ok := f.opt(s, "retry"); ok {
		n, err := f.count(r)
		if err != nil {
			return o, err
		}
		o.policy.Max, o.policy.Safe = n, r.Safe
	}
	d, err := f.duration(s)
	if d > 0 {
		o.limit = d
	}
	return o, err
}

// attempt runs one outgoing call: the step's timeout covers each try, then retry applies.
func (f *frame) attempt(s *ast.Step, kind callKind, do func(ctx context.Context, n int) error) *errs.Error {
	o, err := f.sending(s, 0)
	if err != nil {
		return err
	}
	return f.send(s, o, kind, do)
}

// send is attempt with the options already read.
func (f *frame) send(s *ast.Step, o sending, kind callKind, do func(ctx context.Context, n int) error) *errs.Error {
	limit := o.limit
	err := withRetry(f.ctx, o.policy, kind, func(n int) error {
		if limit == 0 {
			return do(f.ctx, n)
		}
		ctx, cancel := context.WithTimeout(f.ctx, limit)
		defer cancel()
		err := do(ctx, n)
		if err != nil && ctx.Err() == context.DeadlineExceeded && f.ctx.Err() == nil { // this try's limit, not the action's
			var ee *errs.Error
			if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ee) && ee.Code == "timeout" {
				return errs.New("timeout", s.Name+" ran out of time (limit "+value.FormatDuration(limit)+")", "raise the limit with timeout(2m), or ask for less")
			}
		}
		return err
	})
	if err == nil {
		return nil
	}
	var ee *errs.Error
	if errors.As(err, &ee) {
		return ee
	}
	return f.hostErr(err)
}

// hostErr turns what a host call returned into an error record.
func (f *frame) hostErr(err error) *errs.Error {
	var ee *errs.Error
	switch {
	case errors.As(err, &ee):
		c := *ee // a host may hand out the same error again
		if c.Fix == "" {
			c.Fix = "check the call and try again"
		}
		return &c
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		if e := f.check(); e != nil {
			return e
		}
		return errs.New("timeout", "the call ran out of time", "raise the limit with timeout(2m), or ask for less")
	}
	return errs.New("internal_error", err.Error(), "report this as a bug in ostio")
}

// logLine writes one line to the runtime log (stderr by default, never stdout).
func (rt *Runtime) logLine(s string) {
	rt.logMu.Lock()
	defer rt.logMu.Unlock()
	fmt.Fprintln(rt.Log, s)
}

// LogLine writes one line, its secrets hidden, to Log.
func (rt *Runtime) LogLine(s string) { rt.logLine(rt.scrubText(s)) }
