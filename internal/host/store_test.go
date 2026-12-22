package host

import (
	"os"
	"os/exec"
	"strconv"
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
}

// TestHelperProcess is not a test: the other tests start this binary again in a helper mode.
func TestHelperProcess(t *testing.T) {
	switch os.Getenv("ACTUM_HELPER") {
	case "store":
		st := NewReal(os.Getenv("ACTUM_HELPER_DIR"), nil).Store()
		for i := 0; i < 50; i++ { // its own keys: each write rewrites the whole file
			if err := st.Set(os.Getenv("ACTUM_HELPER_KEY")+strconv.Itoa(i), int64(i)); err != nil {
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
		c.Env = append(os.Environ(), "ACTUM_HELPER=store", "ACTUM_HELPER_DIR="+dir, "ACTUM_HELPER_KEY="+strconv.Itoa(i)+"-")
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
	st := NewReal(dir, nil).Store()
	for i := 0; i < 100; i++ {
		k := strconv.Itoa(i/50) + "-" + strconv.Itoa(i%50)
		if _, ok, err := st.Get(k); !ok || err != nil {
			t.Errorf("%s was lost: %v", k, err)
		}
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
