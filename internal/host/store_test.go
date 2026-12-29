package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/value"
)

func inc(old any, ok bool) (any, error) {
	if !ok {
		return int64(1), nil
	}
	return old.(int64) + 1, nil
}

func TestStoreBasics(t *testing.T) {
	st := NewReal(t.TempDir(), nil).Store()
	o := value.NewObject()
	o.Set("b", int64(2))
	o.Set("a", "x")
	if err := st.Set("k/1", o); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Get("k/1")
	if err != nil || !ok {
		t.Fatalf("get: %v %v", ok, err)
	}
	if b, _ := value.Marshal(got); string(b) != `{"b":2,"a":"x"}` {
		t.Errorf("order or numbers lost: %s", b)
	}
}

// TestHelperProcess is not a test: the other tests start this binary again in a helper mode.
func TestHelperProcess(t *testing.T) {
	switch os.Getenv("OSTIO_HELPER") {
	case "store":
		st := NewReal(os.Getenv("OSTIO_HELPER_DIR"), nil).Store()
		for i := 0; i < 50; i++ { // its own keys: each write rewrites the whole file
			if err := st.Set(os.Getenv("OSTIO_HELPER_KEY")+strconv.Itoa(i), int64(i)); err != nil {
				os.Stderr.WriteString(err.Error())
				os.Exit(1)
			}
		}
		os.Exit(0)
	case "keylock":
		st := NewReal(os.Getenv("OSTIO_HELPER_DIR"), nil).Store()
		for i := 0; i < 50; i++ {
			if err := lockedInc(st, "n"); err != nil {
				os.Stderr.WriteString(err.Error())
				os.Exit(1)
			}
		}
		os.Exit(0)
	case "hold":
		if _, err := NewReal(os.Getenv("OSTIO_HELPER_DIR"), nil).Store().(*fileStore).lock(); err != nil {
			os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		os.Stdout.WriteString("x")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "orphan":
		c := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		c.Env = append(os.Environ(), "OSTIO_HELPER=sleep")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			os.Exit(1)
		}
		os.Stdout.WriteString("done\n")
		code, _ := strconv.Atoi(os.Getenv("OSTIO_HELPER_CODE"))
		os.Exit(code)
	case "sleep":
		time.Sleep(3 * time.Second)
		os.Exit(0)
	case "big":
		buf := make([]byte, 1<<20)
		for i := range buf {
			buf[i] = 'x'
		}
		for i := 0; i < 50; i++ {
			if _, err := os.Stdout.Write(buf); err != nil {
				os.Exit(0)
			}
		}
		os.Exit(0)
	}
}

// helpers starts n copies of this binary in a helper mode, each with its own OSTIO_HELPER_KEY, and waits for them.
func helpers(t *testing.T, n int, mode, dir string) {
	t.Helper()
	var cmds []*exec.Cmd
	for i := 0; i < n; i++ {
		c := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		c.Env = append(os.Environ(), "OSTIO_HELPER="+mode, "OSTIO_HELPER_DIR="+dir, "OSTIO_HELPER_KEY="+strconv.Itoa(i)+"-")
		c.Stderr = os.Stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, c)
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Error("helper failed:", err)
		}
	}
}

// oldLockFile is a store.lock as an older ostio left it when it was killed.
func oldLockFile(t *testing.T, dir string, age time.Duration) {
	t.Helper()
	path := filepath.Join(dir, "store.lock")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestStoreManyProcesses(t *testing.T) {
	dir := t.TempDir()
	oldLockFile(t, dir, time.Minute)
	helpers(t, 4, "store", dir)
	st := NewReal(dir, nil).Store()
	for p := 0; p < 4; p++ {
		for i := 0; i < 50; i++ {
			k := strconv.Itoa(p) + "-" + strconv.Itoa(i)
			if _, ok, err := st.Get(k); !ok || err != nil {
				t.Errorf("%s was lost: %v", k, err)
			}
		}
	}
}

// Every round starts with a left-over lock file, which every writer finds at once.
func TestStoreNoLostUpdateAfterOldLock(t *testing.T) {
	for round := 0; round < 40; round++ {
		dir := t.TempDir()
		oldLockFile(t, dir, time.Minute)
		hosts := []Store{NewReal(dir, nil).Store(), NewReal(dir, nil).Store()}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := hosts[i%2].Set(strconv.Itoa(i), int64(i)); err != nil {
					t.Error(err)
				}
			}()
		}
		close(start)
		wg.Wait()
		for i := 0; i < 16; i++ {
			if _, ok, err := hosts[0].Get(strconv.Itoa(i)); !ok || err != nil {
				t.Fatalf("round %d: key %d was lost: %v", round, i, err)
			}
		}
	}
}

// A lock file of a process that died a moment ago, or of an older ostio, holds nothing; and the file stays.
func TestStoreLeftoverLockFileDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	oldLockFile(t, dir, 0)
	start := time.Now()
	if err := NewReal(dir, nil).Store().Set("a", int64(1)); err != nil || time.Since(start) > 2*time.Second {
		t.Fatalf("after %s: %v", time.Since(start), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "store.lock")); err != nil {
		t.Error("store.lock must never be deleted:", err)
	}
}

// The operating system releases the lock of a process that is killed while it holds it.
func TestStoreLockOfKilledProcess(t *testing.T) {
	dir := t.TempDir()
	c := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	c.Env = append(os.Environ(), "OSTIO_HELPER=hold", "OSTIO_HELPER_DIR="+dir)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	if _, err := out.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	st := NewReal(dir, nil).Store()
	defer func(w time.Duration) { fileWait = w }(fileWait)
	fileWait = 200 * time.Millisecond
	if err := st.Set("a", int64(1)); err == nil || !strings.Contains(err.Error(), "locked by another process") {
		t.Fatalf("a held lock was taken: %v", err)
	}
	c.Process.Kill()
	c.Wait()
	fileWait = lockWait
	if err := st.Set("a", int64(1)); err != nil {
		t.Fatalf("after the holder died: %v", err)
	}
}

func TestStoreStaleLock(t *testing.T) {
	dir := t.TempDir()
	st := NewReal(dir, nil).Store()
	if err := os.WriteFile(dir+"/store.lock", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-60 * time.Second)
	os.Chtimes(dir+"/store.lock", old, old)
	if err := st.Set("a", int64(1)); err != nil {
		t.Fatalf("a stale lock should be removed: %v", err)
	}
}
