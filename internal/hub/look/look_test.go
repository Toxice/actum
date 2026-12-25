package look

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestLogo(t *testing.T) {
	for _, color := range []bool{true, false} {
		lines := New(color, true).Logo()
		if len(lines) != 4 {
			t.Fatal(lines)
		}
		for _, l := range lines {
			if ansi.StringWidth(l) != 14 || color != strings.Contains(l, "\x1b") {
				t.Errorf("color %v: %q", color, l)
			}
		}
	}
	if got := ansi.Strip(New(true, false).Logo()[0]); got != "▀██▄          " {
		t.Errorf("first line: %q", got)
	}
}

func TestWidths(t *testing.T) {
	long := strings.Repeat("宽a ", 60)
	for _, l := range []Look{New(true, true), New(false, false)} {
		for _, w := range []int{80, 100} {
			for _, title := range []string{"", "Waits for you", long} {
				got := map[string]string{
					"rule": l.Rule(w, title, "12 of 60"), "long tail": l.Rule(w, title, long),
					"wire": l.Wire(w, "wait"), "keys": l.Keys(w, [2]string{"q", title}, [2]string{"p", "pause"}),
					"box": l.Box(w, title, []string{"", title, "text"}, true),
				}
				for name, s := range got {
					for _, line := range strings.Split(s, "\n") {
						if n := ansi.StringWidth(line); n != w {
							t.Errorf("%s at %d with %q: %d cells: %q", name, w, title, n, line)
						}
					}
				}
				if title == long && !strings.Contains(got["rule"], "…") {
					t.Error("not cut:", got["rule"])
				}
			}
		}
	}
	l := New(false, true)
	for status, want := range map[string]string{"working": "●", "idle": "○", "away": "·"} {
		if got := ansi.Strip(l.Dot(status)); got != want {
			t.Errorf("%s: %q", status, got)
		}
	}
	if got := ansi.Strip(l.Mark()); got != "❯_ ActumHub" {
		t.Error(got)
	}
}
