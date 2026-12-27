package look

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestLogo(t *testing.T) {
	want := [4]string{
		"  ▀█▄         ",
		"    ██   ▄█▀  ",
		"  ▄█▀   ██    ",
		"         ▀█▄  ",
	}
	for _, color := range []bool{true, false} {
		lines := New(color, true).Logo()
		if len(lines) != 4 {
			t.Fatal(lines)
		}
		for i, l := range lines {
			if ansi.StringWidth(l) != 14 || color != strings.Contains(l, "\x1b") {
				t.Errorf("color %v line %d: %q", color, i, l)
			}
			if got := ansi.Strip(l); got != want[i] {
				t.Errorf("color %v line %d: got %q, want %q", color, i, got, want[i])
			}
		}
	}
}

func TestPaletteTokens(t *testing.T) {
	dark := New(true, true)
	light := New(true, false)
	if dark.Accent.GetForeground() == nil || light.Accent.GetForeground() == nil {
		t.Fatal("expected Accent foreground colors")
	}
	if dark.Selected.GetBackground() == nil || light.Selected.GetBackground() == nil {
		t.Fatal("expected Selected background colors")
	}
	// Verify no legacy AI-purple hex remains in rendered output.
	for _, s := range append(dark.Logo(), dark.Mark(), dark.Accent.Render("x"), light.Accent.Render("x")) {
		if strings.Contains(s, "176;124;236") || strings.Contains(s, "133;59;206") {
			t.Errorf("legacy purple color leaked in %q", s)
		}
	}
}

func TestKeysPriorityDrop(t *testing.T) {
	l := New(false, true)
	pairs := [][2]string{
		{"↑↓", "select"},
		{"Enter", "write"},
		{"p", "pause"},
		{"i", "invite"},
		{"Tab", "next"},
		{"?", "keys"},
		{"q", "detach"},
	}
	for _, w := range []int{44, 52, 58, 64, 80} {
		got := ansi.Strip(l.Keys(w, pairs...))
		if n := ansi.StringWidth(got); n != w {
			t.Fatalf("width %d: got %d cells: %q", w, n, got)
		}
		if strings.Contains(got, "…") {
			t.Errorf("width %d: Keys clipped mid-word: %q", w, got)
		}
		if !strings.Contains(got, "? keys") || !strings.Contains(got, "q detach") {
			t.Errorf("width %d: pinned ?/q hints missing: %q", w, got)
		}
	}
	// When everything fits, all pairs appear in order.
	wide := ansi.Strip(l.Keys(90, pairs...))
	for _, p := range pairs {
		if !strings.Contains(wide, p[0]+" "+p[1]) {
			t.Errorf("wide line missing %v: %q", p, wide)
		}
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
					"box":     l.Box(w, title, []string{"", title, "text"}, true),
					"callout": l.Callout(w, title, []string{"", title, "text"}, true),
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
	if got := ansi.Strip(l.Mark()); got != "❯❮ Actum" {
		t.Errorf("Mark() = %q, want %q", got, "❯❮ Actum")
	}
}
