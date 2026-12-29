package program

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // zone names such as Asia/Jerusalem must work on a machine without a zoneinfo folder

	"github.com/robfig/cron/v3"
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
)

var clockSpec = regexp.MustCompile(`^(\d{1,2}):(\d{2})\s+(\S+)$`)

// CronSpec turns a schedule into the text robfig/cron reads, so check and serve accept the same schedules.
func CronSpec(s *ast.Schedule) (string, *errs.Error) {
	bad := func(msg string) (string, *errs.Error) {
		return "", errs.At(s.Pos, "bad_schedule", msg,
			`use every = 5m, at = "09:00 Asia/Jerusalem" or cron = "0 9 * * 1" (cron is UTC unless it starts TZ=Asia/Jerusalem)`)
	}
	switch {
	case s.At != "":
		m := clockSpec.FindStringSubmatch(strings.TrimSpace(s.At))
		if m == nil {
			return bad(fmt.Sprintf("cannot read the time %q", s.At))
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
	case s.Cron != "":
		spec := strings.TrimSpace(s.Cron)
		if tz, ok := strings.CutPrefix(spec, "TZ="); ok {
			spec = "CRON_TZ=" + tz
		}
		if _, err := cron.ParseStandard(spec); err != nil {
			return bad(fmt.Sprintf("cannot read the cron text %q: %v", s.Cron, err))
		}
		return spec, nil
	}
	if s.Every <= 0 {
		return bad("the schedule interval must be longer than zero")
	}
	return "@every " + max(s.Every, time.Second).String(), nil // cron ticks once a second at best
}
