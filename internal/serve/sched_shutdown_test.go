package serve

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runSchedule serves twoCallProg with one schedule every second, and returns after its first run is in flight.
func runSchedule(t *testing.T, limit time.Duration) (h *slowHost, dir string, stop context.CancelFunc, ran chan error) {
	old := shutdownLimit
	shutdownLimit = limit
	t.Cleanup(func() { shutdownLimit = old })
	h = &slowHost{fakeHost: fakeHost{env: map[string]string{"HOOK_TOKEN": "hook-secret"}},
		in: make(chan struct{}, 8), go_: make(chan struct{}), second: make(chan struct{}, 8)}
	rt := newRTHost(t, twoCallProg+"schedule \"s\" { every = 1s, action = two }\n", &h.fakeHost)
	rt.Host = h
	log := &syncBuf{}
	rt.Log = log
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	dir = filepath.Join(t.TempDir(), "data")
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	ran = make(chan error, 1)
	go func() { ran <- Run(ctx, rt, addr, dir) }()
	waitFor(t, "the server", func() bool { return strings.Contains(log.String(), "listening") })
	select {
	case <-h.in:
	case <-time.After(3 * time.Second):
		t.Fatal("the schedule never ran")
	}
	return h, dir, stop, ran
}

func ended(t *testing.T, ran chan error) {
	t.Helper()
	select {
	case err := <-ran:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end")
	}
}

// A running schedule gets the grace time of every other call, and no new one starts meanwhile.
func TestShutdownLetsAScheduleFinish(t *testing.T) {
	h, dir, stop, ran := runSchedule(t, 4*time.Second)
	stop()
	time.Sleep(1500 * time.Millisecond) // past the next tick
	close(h.go_)
	ended(t, ran)
	runs := readRuns(t, dir)
	if len(runs) != 1 || runs[0]["ok"] != true {
		t.Fatalf("want one run that finished, got %v", runs)
	}
}

func TestShutdownCutsAScheduleAndRecordsIt(t *testing.T) {
	_, dir, stop, ran := runSchedule(t, 1500*time.Millisecond)
	start := time.Now()
	stop()
	ended(t, ran)
	if d := time.Since(start); d < 1400*time.Millisecond {
		t.Errorf("the schedule was cut after %s, before the grace time ended", d)
	}
	runs := readRuns(t, dir)
	if len(runs) != 1 || runs[0]["ok"] != false {
		t.Fatalf("want one failed run, got %v", runs)
	}
}
