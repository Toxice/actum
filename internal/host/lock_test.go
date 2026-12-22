package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/actum/internal/errs"
)

// lockedInc is one read-modify-write under the key's lock, as KV(k)...SAVE(k) does it.
func lockedInc(st Store, k string) error {
	unlock, err := st.Lock(context.Background(), k)
	if err != nil {
		return err
	}
	defer unlock()
	old, ok, err := st.Get(k)
	if err != nil {
		return err
	}
	v, err := inc(old, ok)
	if err != nil {
		return err
	}
	return st.Set(k, v)
}

// limits shortens the lock times for one test.
func limits(t *testing.T, stale, wait time.Duration) {
	s, w := keyStale, keyWait
	keyStale, keyWait = stale, wait
	t.Cleanup(func() { keyStale, keyWait = s, w })
}

func TestStoreLockExcludes(t *testing.T) {
	dir := t.TempDir()
	a, b := NewReal(dir, nil).Store(), NewReal(dir, nil).Store() // two hosts, as two processes
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		for _, st := range []Store{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := lockedInc(st, "n"); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	if v, _, _ := a.Get("n"); v != int64(100) {
		t.Errorf("n = %v, want 100", v)
	}
}

func TestStoreLockTwoProcesses(t *testing.T) {
	dir := t.TempDir()
	var cmds []*exec.Cmd
	for i := 0; i < 2; i++ {
		c := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		c.Env = append(os.Environ(), "ACTUM_HELPER=keylock", "ACTUM_HELPER_DIR="+dir)
		c.Stderr = os.Stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, c)
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal("helper failed:", err)
		}
	}
	if v, _, _ := NewReal(dir, nil).Store().Get("n"); v != int64(100) {
		t.Errorf("n = %v, want 100", v)
	}
}

func TestStoreLockHeartbeat(t *testing.T) {
	limits(t, 200*time.Millisecond, 100*time.Millisecond)
	dir := t.TempDir()
	unlock, err := NewReal(dir, nil).Store().Lock(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	other := NewReal(dir, nil).Store()
	_, err = other.Lock(context.Background(), "tasks")
	var e *errs.Error
	if !errors.As(err, &e) || !strings.Contains(e.Message, `"tasks"`) || !e.Retryable {
		t.Fatalf("a live lock was taken, or the error does not name the key: %v", err)
	}
	unlock()
	unlock() // twice is harmless
	again, err := other.Lock(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	again()
}

func writeLock(t *testing.T, dir, key, owner string, at time.Time) {
	t.Helper()
	b, _ := json.Marshal(map[string]keyEntry{key: {Owner: owner, At: at.UnixNano()}})
	if err := os.WriteFile(filepath.Join(dir, "store-locks.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStoreLockStale(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "tasks", "dead", time.Now().Add(-time.Minute))
	unlock, err := NewReal(dir, nil).Store().Lock(context.Background(), "tasks")
	if err != nil {
		t.Fatalf("a dead process's lock should be cleared: %v", err)
	}
	unlock()
}

// A process that slept past the stale limit must neither write over the new owner nor delete its entry.
func TestStoreLockLost(t *testing.T) {
	dir := t.TempDir()
	st := NewReal(dir, nil).Store()
	unlock, err := st.Lock(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	writeLock(t, dir, "tasks", "new-owner", time.Now())
	if err := st.Set("tasks", int64(1)); err == nil || !strings.Contains(err.Error(), `"tasks"`) {
		t.Errorf("a write with a lost lock must fail: %v", err)
	}
	unlock()
	if b, _ := os.ReadFile(filepath.Join(dir, "store-locks.json")); !strings.Contains(string(b), "new-owner") {
		t.Errorf("the new owner's entry is gone: %s", b)
	}
}

func TestStoreLockDeadline(t *testing.T) {
	for name, st := range map[string]Store{"file": NewReal(t.TempDir(), nil).Store(), "memory": memOnly{}} {
		t.Run(name, func(t *testing.T) {
			unlock, err := st.Lock(context.Background(), "tasks")
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err = st.Lock(ctx, "tasks")
			var e *errs.Error
			if !errors.As(err, &e) || e.Code != "timeout" || !strings.Contains(e.Message, `"tasks"`) || time.Since(start) > 2*time.Second {
				t.Fatalf("err = %v after %s", err, time.Since(start))
			}
			if other, err := st.Lock(context.Background(), "other"); err != nil {
				t.Error(err)
			} else {
				other()
			}
		})
	}
}

// memOnly is the lock of the in-memory test store, without the values.
type memOnly struct{ Store }

var mem KeyLocks

func (memOnly) Lock(ctx context.Context, k string) (func(), error) { return mem.Lock(ctx, k) }

func TestKeyLocksForgetFreeKeys(t *testing.T) {
	var l KeyLocks
	for i := 0; i < 3; i++ {
		unlock, err := l.Lock(context.Background(), "k")
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		unlock()
	}
	if len(l.m) != 0 {
		t.Errorf("free keys are kept: %v", l.m)
	}
}

// After the PC sleeps the 5 s wait and the call's deadline are both overdue; the call timed out, whichever
// timer wins. Both waits are tried: the queue inside this process and the entry of another one.
func TestStoreLockExpiredCallIsTimeout(t *testing.T) {
	limits(t, time.Minute, time.Nanosecond)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	dir := t.TempDir()
	writeLock(t, dir, "tasks", "other-process", time.Now())
	var queue KeyLocks
	keyWait = time.Second
	unlock, err := queue.Lock(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	keyWait = time.Nanosecond
	st := NewReal(dir, nil).Store()
	for i := 0; i < 100; i++ {
		for where, lock := range map[string]func(context.Context, string) (func(), error){"queue": queue.Lock, "file": st.Lock} {
			_, err := lock(ctx, "tasks")
			var e *errs.Error
			if !errors.As(err, &e) || e.Code != "timeout" {
				t.Fatalf("%s: %v", where, err)
			}
		}
	}
}
