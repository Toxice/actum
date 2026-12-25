//go:build !linux && !darwin

package look

// foreground: only Linux and macOS stop a background job that touches the terminal.
func foreground(uintptr) bool { return true }
