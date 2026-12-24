package disk

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Replace writes b to a temp file beside path, sets perm and renames it over path in one step.
// The temp file is removed on every failure. A failed rename is an *os.LinkError, so callers can tell it apart.
// On Windows a virus scanner can hold the file for a moment, so the rename is tried 5 times, 10 ms apart.
func Replace(path string, b []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(tmp.Name(), perm)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	for i := 0; ; i++ {
		if err = os.Rename(tmp.Name(), path); err == nil {
			return nil
		}
		if i == 4 {
			os.Remove(tmp.Name())
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
