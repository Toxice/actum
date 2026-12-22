package interp

import (
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestProtectedShortNamesAndJunctions(t *testing.T) {
	rt, dir := protected(t)
	for _, name := range []string{".env", ".actum", "lib.act", "t.act"} {
		long, _ := syscall.UTF16PtrFromString(filepath.Join(dir, name))
		buf := make([]uint16, 1000)
		n, err := syscall.GetShortPathName(long, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			continue
		}
		short := filepath.Base(syscall.UTF16ToString(buf[:n]))
		t.Log(name, "->", short)
		if name == ".actum" {
			short = filepath.Join(short, "store.json")
		}
		refused(t, rt, "rd", short)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dir, "junc"), filepath.Join(dir, ".actum", "grpc")).CombinedOutput(); err != nil {
		t.Skipf("no junction: %v %s", err, out)
	}
	refused(t, rt, "rd", "junc/a.bin")
	refused(t, rt, "wr", "junc/new.txt")
}
