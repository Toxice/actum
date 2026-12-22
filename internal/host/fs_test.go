package host

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A device is not a file: reading one can block for ever, and writing to one leaves no file.
func TestDevicesAreNotFiles(t *testing.T) {
	r := NewReal(t.TempDir(), nil).(*Real)
	if runtime.GOOS != "windows" {
		if _, err := r.ReadFile(os.DevNull); err == nil {
			t.Error("read " + os.DevNull)
		}
		return
	}
	dir := t.TempDir()
	for _, name := range []string{"NUL", "nul.md", "aux .txt", "sub/Com1", "LPT9.a.b", "conout$"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := r.WriteFile(p, []byte("x")); err == nil || code(err) != "validation_error" {
			t.Errorf("write %s: %v", name, err)
		}
		if _, err := r.ReadFile(p); err == nil || code(err) != "validation_error" {
			t.Errorf("read %s: %v", name, err)
		}
	}
	for _, name := range []string{"console.md", "nullable.txt", "com.txt", "a.nul"} {
		if err := r.WriteFile(filepath.Join(dir, name), []byte("x")); err != nil {
			t.Errorf("write %s: %v", name, err)
		}
	}
}
