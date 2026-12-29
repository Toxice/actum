package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// OldName is what this program was called until 0.5.1. What it left on the disk is taken over once.
const OldName = "actum"

// ErrOldHubRuns: its folder cannot be taken while it writes to it.
var ErrOldHubRuns = errors.New("the hub of the old version still runs")

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// DataDir is where the programs in dir keep their data. A folder of the old name is renamed; where that fails it
// is used as it is, so that no data seems lost.
func DataDir(dir string) string {
	to, old := filepath.Join(dir, ".ostio"), filepath.Join(dir, "."+OldName)
	if exists(to) || !exists(old) || os.Rename(old, to) == nil || exists(to) {
		return to
	}
	return old
}

// TakeOverHub moves the old version's hub folder in home to the folder to, when there is none yet.
func TakeOverHub(home, to string) error {
	old := filepath.Join(home, "."+OldName, "hub")
	if exists(to) || !exists(old) {
		return nil
	}
	lock, err := os.OpenFile(filepath.Join(old, "hub.lock"), os.O_RDWR, 0o600)
	if err == nil {
		free, err := TryLock(lock)
		if free {
			Unlock(lock)
		}
		lock.Close() // Windows moves no folder with an open file
		if err != nil {
			return err
		}
		if !free {
			return ErrOldHubRuns
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if err := os.Rename(old, to); err != nil && !exists(to) { // another start may have moved it
		return err
	}
	return nil
}
