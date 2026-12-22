//go:build !windows

package host

import "os/exec"

// prepare has work to do on Windows only.
func prepare(*exec.Cmd, string) error { return nil }
