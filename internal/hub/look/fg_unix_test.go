//go:build linux || darwin

package look

import (
	"os"
	"testing"
)

func TestForegroundNeedsATerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if foreground(f.Fd()) {
		t.Error("the null device is no terminal to be in front of")
	}
}
