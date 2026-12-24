package serve

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSchedulesLock(t *testing.T) {
	t.Parallel()
	rt := newRT(t, tickProg, nil)
	dir := filepath.Join(t.TempDir(), "data")
	stop, e := StartSchedules(rt, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	if _, e := StartSchedules(rt, dir); e == nil || e.Code != "already_running" || !strings.Contains(e.Message, "t.act") ||
		!strings.Contains(e.Fix, "actum serve") || !strings.Contains(e.Fix, "hub") {
		t.Fatalf("second start: %v", e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := Run(ctx, rt, "127.0.0.1:0", dir); err == nil || !strings.Contains(err.Error(), "already_running") {
		t.Fatalf("serve beside it: %v", err)
	}
	other := newRT(t, tickProg, nil) // another file in the same data folder
	stopOther, e := StartSchedules(other, dir)
	if e != nil {
		t.Fatal(e)
	}
	stopOther()
	stop()
	stop() // twice is fine
	again, e := StartSchedules(rt, dir)
	if e != nil {
		t.Fatal(e)
	}
	again()
}
