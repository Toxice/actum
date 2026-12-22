package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/interp"
	_ "time/tzdata" // zone names such as Asia/Jerusalem must work on a machine without a zoneinfo folder
)

var clockSpec = regexp.MustCompile(`^(\d{1,2}):(\d{2})\s+(\S+)$`)

// cronSpec turns a schedule into the text robfig/cron reads (spec 5.13).
func cronSpec(s ast.Schedule) (string, *errs.Error) {
	bad := func(msg string) (string, *errs.Error) {
		return "", errs.At(s.Pos, "bad_schedule", msg, `use every 5m, every "09:00 Asia/Jerusalem" or every "cron 0 9 * * 1" (cron is UTC unless "cron TZ=Asia/Jerusalem 0 9 * * 1")`)
	}
	if s.IsDuration {
		if s.Dur <= 0 {
			return bad("the schedule interval must be longer than zero")
		}
		d := max(s.Dur, time.Second) // cron ticks once a second at best, so a shorter interval means every second
		return "@every " + d.String(), nil
	}
	text := strings.TrimSpace(s.Spec)
	if rest, ok := strings.CutPrefix(text, "cron "); ok {
		rest = strings.TrimSpace(rest)
		if tz, ok := strings.CutPrefix(rest, "TZ="); ok {
			rest = "CRON_TZ=" + tz
		}
		return rest, nil
	}
	m := clockSpec.FindStringSubmatch(text)
	if m == nil {
		return bad(fmt.Sprintf("cannot read the schedule %q", s.Spec))
	}
	h, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	if h > 23 || min > 59 {
		return bad(fmt.Sprintf("%q is not a time of day", m[1]+":"+m[2]))
	}
	if _, err := time.LoadLocation(m[3]); err != nil {
		return bad(fmt.Sprintf("unknown time zone %q", m[3]))
	}
	return fmt.Sprintf("CRON_TZ=%s %d %d * * *", m[3], min, h), nil
}

// scheduler runs the program's `every` declarations. Missed runs are not caught up; a run that is still going is skipped.
type scheduler struct {
	rt      *interp.Runtime
	dataDir string
	now     func() time.Time // stamps start and end in runs.jsonl
	log     io.Writer
	eval    func(context.Context, *ast.Call) (any, *errs.Error)
	cron    *cron.Cron
	mu      sync.Mutex // guards runs.jsonl and the log
}

func newScheduler(rt *interp.Runtime, dataDir string) *scheduler {
	s := &scheduler{rt: rt, dataDir: dataDir, now: time.Now, log: rt.Log, cron: cron.New(cron.WithLocation(time.UTC))}
	s.eval = func(ctx context.Context, c *ast.Call) (any, *errs.Error) { return rt.Eval(ctx, c) }
	return s
}

// add parses every schedule up front, so a typo stops the start-up instead of failing silently later.
func (s *scheduler) add(ctx context.Context, all []ast.Schedule) *errs.Error {
	for _, sc := range all {
		spec, e := cronSpec(sc)
		if e != nil {
			return e
		}
		sch, err := cron.ParseStandard(spec)
		if err != nil {
			return errs.At(sc.Pos, "bad_schedule", fmt.Sprintf("cannot read the schedule %q: %v", sc.Spec, err), `use five cron fields, for example every "cron 0 9 * * 1"`)
		}
		s.cron.Schedule(sch, cron.FuncJob(s.job(ctx, sc)))
	}
	return nil
}

func (s *scheduler) start() { s.cron.Start() }

// stop ends new runs and waits for those still going.
func (s *scheduler) stop() { <-s.cron.Stop().Done() }

func actionName(c *ast.Call) string {
	if id, ok := c.Fn.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// job returns the function cron calls. It skips when the previous run is still going.
func (s *scheduler) job(ctx context.Context, sc ast.Schedule) func() {
	var busy atomic.Bool
	action := actionName(sc.Call)
	return func() {
		if !busy.CompareAndSwap(false, true) {
			s.logJSON(map[string]any{"event": "schedule_skipped", "schedule": sc.Spec, "action": action})
			return
		}
		defer busy.Store(false)
		start := s.now().UTC()
		_, err := s.eval(ctx, sc.Call) // Eval already scrubs err
		s.record(runRecord{Schedule: sc.Spec, Action: action, Start: start, End: s.now().UTC(), OK: err == nil, Error: err})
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
