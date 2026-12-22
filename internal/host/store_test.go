package host

import (
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/toxice/actum/internal/value"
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
	st.Set("k/2", int64(3))
	st.Set("z", true)
	if ks, _ := st.Keys("k/"); len(ks) != 2 || ks[0] != "k/1" {
		t.Errorf("keys = %v", ks)
	}
	st.Delete("k/1")
	if _, ok, _ := st.Get("k/1"); ok {
		t.Error("deleted key still there")
	}
}

func TestStoreUpdateConcurrent(t *testing.T) {
	st := NewReal(t.TempDir(), nil).Store()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.Update("n", inc); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if v, _, _ := st.Get("n"); v != int64(50) {
		t.Errorf("n = %v, want 50", v)
	}
}

// TestHelperProcess is not a test: the other tests start this binary again in a helper mode.
func TestHelperProcess(t *testing.T) {
	switch os.Getenv("ACTUM_HELPER") {
	case "store":
		st := NewReal(os.Getenv("ACTUM_HELPER_DIR"), nil).Store()
		for i := 0; i < 50; i++ {
			if err := st.Update("n", inc); err != nil {
				os.Stderr.WriteString(err.Error())
				os.Exit(1)
			}
		}
		os.Exit(0)
	case "keylock":
		st := NewReal(os.Getenv("ACTUM_HELPER_DIR"), nil).Store()
		for i := 0; i < 50; i++ {
			if err := lockedInc(st, "n"); err != nil {
				os.Stderr.WriteString(err.Error())
				os.Exit(1)
			}
		}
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

func TestStoreTwoProcesses(t *testing.T) {
	dir := t.TempDir()
	var cmds []*exec.Cmd
	for i := 0; i < 2; i++ {
		c := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		c.Env = append(os.Environ(), "ACTUM_HELPER=store", "ACTUM_HELPER_DIR="+dir)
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
