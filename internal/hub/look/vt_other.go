//go:build !windows

package look

// escapesOn: outside Windows a terminal always reads them.
func escapesOn(uintptr) bool { return true }
