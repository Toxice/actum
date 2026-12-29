package serve

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/value"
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

// StartSchedules runs rt's schedules until stop is called. stop ends new runs, gives the running ones a
// moment, then cancels them; it may be called twice. A program without schedules takes no lock.
func StartSchedules(rt *interp.Runtime, dataDir string) (stop func(), err *errs.Error) {
	if len(rt.Prog.Schedules) == 0 {
		return func() {}, nil
	}
	unlock, err := lockSchedules(rt, dataDir)
	if err != nil {
		return nil, err
	}
	s := newScheduler(rt, dataDir)
	s.calls = newCalls(rt)
	if err := s.add(s.calls.quit, rt.Prog.Schedules); err != nil {
		unlock()
		return nil, err
	}
	s.start()
	return sync.OnceFunc(func() {
		defer unlock()
		running := s.cron.Stop()
		select {
		case <-running.Done():
		case <-time.After(shutdownLimit):
			s.calls.stop()
			select {
			case <-running.Done():
			case <-time.After(3 * time.Second): // a program it runs may take this long to die
			}
		}
	}), nil
}

// lockSchedules keeps a second program from running the schedules of this file, so nothing runs twice. Each
// file has its own lock, as files in one folder share the data folder. The system frees it when we die.
func lockSchedules(rt *interp.Runtime, dataDir string) (unlock func(), e *errs.Error) {
	file := filepath.Join(rt.Prog.Dir, filepath.Base(rt.Prog.Entry.Path))
	key := file
	if runtime.GOOS == "windows" {
		key = strings.ToLower(file)
	}
	sum := sha256.Sum256([]byte(key))
	var f *os.File
	err := os.MkdirAll(dataDir, 0o755)
	if err == nil {
		f, err = os.OpenFile(filepath.Join(dataDir, fmt.Sprintf("schedules-%s-%x.lock", filepath.Base(file), sum[:4])), os.O_CREATE|os.O_RDWR, 0o644)
	}
	var free bool
	if err == nil {
		if free, err = disk.TryLock(f); !free {
			f.Close()
		}
	}
	if err != nil {
		return nil, errs.New("internal_error", rt.ScrubText("cannot lock the schedules of "+file+": "+err.Error()), "check that the data folder is writable")
	}
	if !free {
		return nil, errs.New("already_running", "the schedules of "+file+" are already running in another program", "stop the other `ostio serve` or hub that runs this file, then try again")
	}
	return func() {
		disk.Unlock(f)
		f.Close()
	}, nil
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
