package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/program"
	"github.com/toxice/actum/internal/value"
)

// scheduler runs the program's schedule blocks. Missed runs are not caught up; a run that is still going is skipped.
type scheduler struct {
	rt      *interp.Runtime
	dataDir string
	now     func() time.Time // stamps start and end in runs.jsonl
	log     io.Writer
	eval    func(context.Context, *ast.Schedule) (any, *errs.Error)
	cron    *cron.Cron
	mu      sync.Mutex // guards runs.jsonl and the log
	calls   *calls     // the running webhook and A2A calls
}

func newScheduler(rt *interp.Runtime, dataDir string) *scheduler {
	s := &scheduler{rt: rt, dataDir: dataDir, now: time.Now, log: rt.Log, cron: cron.New(cron.WithLocation(time.UTC))}
	s.eval = s.call
	return s
}

// call runs the action of a schedule with its with record as input. Errors come back scrubbed.
func (s *scheduler) call(ctx context.Context, sc *ast.Schedule) (any, *errs.Error) {
	var args *value.Object
	if sc.With != nil {
		v, err := s.rt.Eval(ctx, sc.With)
		if err != nil {
			return nil, err
		}
		args, _ = v.(*value.Object)
	}
	return s.rt.Call(ctx, sc.Action, args)
}

// add parses every schedule up front, so a typo stops the start-up instead of failing silently later.
func (s *scheduler) add(ctx context.Context, all []*ast.Schedule) *errs.Error {
	for _, sc := range all {
		spec, e := program.CronSpec(sc)
		if e != nil {
			return e
		}
		sch, err := cron.ParseStandard(spec)
		if err != nil {
			return errs.At(sc.Pos, "bad_schedule", fmt.Sprintf("cannot read the schedule %q: %v", spec, err), `use five cron fields, for example cron = "0 9 * * 1"`)
		}
		s.cron.Schedule(sch, cron.FuncJob(s.job(ctx, sc)))
	}
	return nil
}

func (s *scheduler) start() { s.cron.Start() }

// stop ends new runs and waits for those still going.
func (s *scheduler) stop() { <-s.cron.Stop().Done() }

// job returns the function cron calls. It skips when the previous run is still going.
func (s *scheduler) job(ctx context.Context, sc *ast.Schedule) func() {
	var busy atomic.Bool
	return func() {
		if !busy.CompareAndSwap(false, true) {
			s.logJSON(map[string]any{"event": "schedule_skipped", "schedule": sc.Name, "action": sc.Action})
			return
		}
		defer busy.Store(false)
		start := s.now().UTC()
		_, err := s.eval(ctx, sc)
		s.record(runRecord{Schedule: sc.Name, Action: sc.Action, Start: start, End: s.now().UTC(), OK: err == nil, Error: err})
	}
}

type runRecord struct {
	Schedule string      `json:"schedule"`
	Action   string      `json:"action"`
	Start    time.Time   `json:"start"`
	End      time.Time   `json:"end"`
	OK       bool        `json:"ok"`
	Error    *errs.Error `json:"error,omitempty"`
}

func (s *scheduler) record(r runRecord) {
	b, _ := json.Marshal(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.MkdirAll(s.dataDir, 0o755)
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(filepath.Join(s.dataDir, "runs.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, err = f.Write(append(b, '\n'))
			f.Close()
		}
	}
	if err != nil {
		msg, _ := json.Marshal(s.rt.ScrubText(err.Error()))
		fmt.Fprintf(s.log, `{"event":"runs_log_failed","error":%s,"fix":"check that the data folder is writable"}`+"\n", msg)
	}
}

func (s *scheduler) logJSON(m map[string]any) {
	b, _ := json.Marshal(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintln(s.log, string(b))
}
