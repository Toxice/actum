//go:build !windows

package disk

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// TryLock takes an exclusive lock on f without waiting; false with no error means another holder has it.
// The kernel drops the lock when the file closes, also when the process is killed.
func TryLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
		return false, nil
	}
	return err == nil, err
}

// Unlock releases a lock taken by TryLock.
func Unlock(f *os.File) { unix.Flock(int(f.Fd()), unix.LOCK_UN) }
