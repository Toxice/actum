package hub

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The test binary also acts as a fake tmux when ACTUM_FAKE_TMUX is set.
func init() {
	log := os.Getenv("ACTUM_FAKE_TMUX")
	if log == "" || len(os.Args) < 2 {
		return
	}
	sub := os.Args[1]
	if sub != "load-buffer" && sub != "paste-buffer" && sub != "send-keys" && sub != "display-message" && sub != "delete-buffer" {
		return
	}
	if sub == "display-message" {
		time.Sleep(fakeTmuxDelay())
		if os.Getenv("ACTUM_FAKE_TMUX_DEAD") != "" { // the real one prints empty fields for a pane that is gone
			os.Stdout.WriteString("  \n")
		} else {
			os.Stdout.WriteString("%3 0 " + os.Getenv("ACTUM_FAKE_TMUX_RUNS") + "\n")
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

func fakeTmuxDelay() time.Duration {
	d, _ := time.ParseDuration(os.Getenv("ACTUM_FAKE_TMUX_DELAY"))
	return d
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
	t.Setenv("ACTUM_FAKE_TMUX_RUNS", "node")
	t.Setenv("ACTUM_FAKE_TMUX_DELAY", "")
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
	if !strings.Contains(text, "paste-buffer -p -d -b actum-") || !strings.Contains(text, "-t %3") {
		t.Fatalf("missing paste-buffer -p -d in:\n%s", text)
	}
	if !strings.Contains(text, "send-keys -t %3 Enter") {
		t.Fatalf("missing send-keys Enter in:\n%s", text)
	}

	t.Setenv("ACTUM_FAKE_TMUX_DEAD", "1")
	if p.there() {
		t.Fatal("dead tmux pane reported alive")
	}
}

// A shell would run each line of a message as a command.
func TestTmuxPushRefusesAShell(t *testing.T) {
	log := fakeTmux(t)
	for _, runs := range []string{"bash", "-zsh", "fish", "pwsh", "ssh", ""} {
		t.Setenv("ACTUM_FAKE_TMUX_RUNS", runs)
		if err := PushDefault(context.Background(), Push{Driver: "tmux", Target: "%3"}, "rm -rf x"); err == nil {
			t.Errorf("a message was pushed to a pane that runs %q", runs)
		}
	}
	raw, _ := os.ReadFile(log)
	text := string(raw)
	if strings.Contains(text, "paste-buffer") || strings.Contains(text, "send-keys") {
		t.Errorf("tmux was given:\n%s", text)
	}
	if strings.Count(text, "delete-buffer") != strings.Count(text, "load-buffer") {
		t.Errorf("a message was left in tmux:\n%s", text)
	}
}

// A name means whichever pane is active, so the paste must go to the very pane that was looked at.
func TestTmuxPushPinsThePane(t *testing.T) {
	log := fakeTmux(t)
	if err := PushDefault(context.Background(), Push{Driver: "tmux", Target: "work"}, "hi"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(log)
	if text := string(raw); strings.Contains(text, "-t work") || strings.Count(text, "-t %3") != 2 {
		t.Errorf("not pinned to %%3:\n%s", text)
	}
}

func TestTmuxSlowIsNotDead(t *testing.T) {
	fakeTmux(t)
	t.Setenv("ACTUM_FAKE_TMUX_DELAY", "1500ms")
	if !(Push{Driver: "tmux", Target: "%3"}).there() {
		t.Error("a tmux that is slow to answer was taken for dead")
	}
}
