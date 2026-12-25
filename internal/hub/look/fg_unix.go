//go:build linux || darwin

package look

import "golang.org/x/sys/unix"

// foreground says whether this process may change the mode of the terminal fd without being stopped.
func foreground(fd uintptr) bool {
	group, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	return err == nil && group == unix.Getpgrp()
}
