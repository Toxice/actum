package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// tmuxTarget accepts a pane id (%0, %42) or session[:window[.pane]] without flags or shell characters.
var tmuxTarget = regexp.MustCompile(`^(%[0-9]+|[A-Za-z0-9_.][A-Za-z0-9_.-]*(:[A-Za-z0-9_.-]+(\.[0-9]+)?)?)$`)

type tmuxPushDriver struct{}

func (tmuxPushDriver) Name() string { return "tmux" }
func (tmuxPushDriver) MaxLine() int { return 0 }

func (tmuxPushDriver) Valid(p Push) bool {
	return p.Target != "" && len(p.Target) <= 128 && !strings.HasPrefix(p.Target, "-") && tmuxTarget.MatchString(p.Target)
}

func (tmuxPushDriver) Alive(p Push) bool {
	if !tmuxPushDriver.Valid(tmuxPushDriver{}, p) {
		return false
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tmux, "list-panes", "-t", p.Target, "-F", "#{pane_id}").Run() == nil
}

// Push writes text via an ephemeral named tmux paste buffer fed over stdin (never a shell or key names),
// deletes the buffer immediately with -d, and presses Enter to submit.
func (tmuxPushDriver) Push(ctx context.Context, p Push, text string) error {
	if !(tmuxPushDriver{}).Valid(p) {
		return errors.New("tmux target is not usable")
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return errors.New("tmux is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var raw [6]byte
	_, _ = rand.Read(raw[:])
	buf := "actum-" + hex.EncodeToString(raw[:])

	load := exec.CommandContext(ctx, tmux, "load-buffer", "-b", buf, "-")
	load.Stdin = strings.NewReader(text)
	if load.Run() != nil {
		return errors.New("tmux could not load message buffer")
	}

	paste := exec.CommandContext(ctx, tmux, "paste-buffer", "-d", "-b", buf, "-t", p.Target)
	if paste.Run() != nil {
		_ = exec.CommandContext(ctx, tmux, "delete-buffer", "-b", buf).Run()
		return errors.New("tmux could not paste to pane " + p.Target)
	}

	if exec.CommandContext(ctx, tmux, "send-keys", "-t", p.Target, "Enter").Run() != nil {
		return errors.New("tmux could not submit message to pane " + p.Target)
	}
	return nil
}

func init() {
	RegisterPushDriver(tmuxPushDriver{})
}
