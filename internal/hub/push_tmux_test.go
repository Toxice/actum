package hub

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The test binary also acts as a fake tmux when ACTUM_FAKE_TMUX is set.
func init() {
	log := os.Getenv("ACTUM_FAKE_TMUX")
	if log == "" || len(os.Args) < 2 {
		return
	}
	sub := os.Args[1]
	if sub != "load-buffer" && sub != "paste-buffer" && sub != "send-keys" && sub != "list-panes" && sub != "delete-buffer" {
		return
	}
	if sub == "list-panes" {
		if os.Getenv("ACTUM_FAKE_TMUX_DEAD") != "" {
			os.Exit(1)
		}
		os.Exit(0)
	}
	line := strings.Join(os.Args[1:], " ")
	if sub == "load-buffer" {
		data, _ := io.ReadAll(os.Stdin)
		line += "\tSTDIN=" + string(data)
	}
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(1)
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
	if os.Getenv("ACTUM_FAKE_TMUX_FAIL") == sub {
		os.Exit(1)
	}
	os.Exit(0)
}

func fakeTmux(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "tmux"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	data, err := os.ReadFile(self)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name), data, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "tmux.log")
	t.Setenv("PATH", dir)
	t.Setenv("ACTUM_FAKE_TMUX", log)
	t.Setenv("ACTUM_FAKE_TMUX_DEAD", "")
	t.Setenv("ACTUM_FAKE_TMUX_FAIL", "")
	return log
}

func TestTmuxPushValidation(t *testing.T) {
	t.Parallel()
	for _, good := range []string{"%0", "%42", "work", "work:0.1", "my-dev_1:main.2"} {
		p := Push{Driver: "tmux", Target: good}
		if !p.good() {
			t.Errorf("target %q should be valid", good)
		}
	}
	for _, bad := range []string{"", "-", "-t", "-evil", "%1;rm", "foo bar", "a\nb", "%1\x00", strings.Repeat("a", 129)} {
		p := Push{Driver: "tmux", Target: bad}
		if p.good() {
			t.Errorf("target %q must be rejected", bad)
		}
	}
}

func TestTmuxPushDeliveryAndLiveness(t *testing.T) {
	log := fakeTmux(t)
	p := Push{Driver: "tmux", Target: "%3"}
	if !p.there() {
		t.Fatal("alive tmux pane reported dead")
	}
	payload := "hello C-c\nEnter literal"
	if err := PushDefault(context.Background(), p, payload); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "load-buffer -b actum-") || !strings.Contains(text, "\tSTDIN="+payload) {
		t.Fatalf("missing load-buffer stdin in:\n%s", text)
	}
	if !strings.Contains(text, "paste-buffer -d -b actum-") || !strings.Contains(text, "-t %3") {
		t.Fatalf("missing paste-buffer -d in:\n%s", text)
	}
	if !strings.Contains(text, "send-keys -t %3 Enter") {
		t.Fatalf("missing send-keys Enter in:\n%s", text)
	}

	t.Setenv("ACTUM_FAKE_TMUX_DEAD", "1")
	if p.there() {
		t.Fatal("dead tmux pane reported alive")
	}
}
