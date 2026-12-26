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

// Alive says whether the pane is there, not whether a message may go to it: a pane may be shared before its agent starts.
func (d tmuxPushDriver) Alive(p Push) bool {
	if !d.Valid(p) {
		return false
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, _ := tmuxPane(ctx, tmux, p.Target)
	return id != ""
}

// tmuxPane gives the id of the pane that target means now, and the program in front in it. id is "" if it is gone.
func tmuxPane(ctx context.Context, tmux, target string) (id, runs string) {
	out, err := exec.CommandContext(ctx, tmux, "display-message", "-p", "-t", target, "#{pane_id} #{pane_dead} #{pane_current_command}").Output()
	f := strings.SplitN(strings.TrimRight(string(out), "\r\n"), " ", 3)
	if err != nil || len(f) != 3 || f[0] == "" || f[1] == "1" { // for a pane that is gone tmux prints empty fields
		return "", ""
	}
	return f[0], f[2]
}

// takesCommands says whether a program would run the lines of a message as commands: a shell, or one that may show a
// shell that tmux cannot see. A program that is not known counts too.
// shortcut: a list of names, so another program that runs what is typed (python, a new shell) is not caught; to close
// that, keep the agent's program when the pane is shared and push only to that one.
func takesCommands(program string) bool {
	switch strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(program), "-"), ".exe") {
	case "", "sh", "bash", "zsh", "fish", "dash", "ash", "busybox", "ksh", "mksh", "csh", "tcsh", "nu", "elvish", "xonsh", "pwsh", "powershell", "cmd",
		"ssh", "mosh-client", "tmux", "screen", "su", "sudo", "docker", "podman", "kubectl":
		return true
	}
	return false
}

// Push writes text via an ephemeral named tmux paste buffer fed over stdin (never a shell or key names),
// deletes the buffer immediately with -d, and presses Enter to submit. With -p a program that knows bracketed paste
// gets the lines as one text; without it every line would be sent on its own.
func (d tmuxPushDriver) Push(ctx context.Context, p Push, text string) error {
	if !d.Valid(p) {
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
	drop := func() { _ = exec.CommandContext(ctx, tmux, "delete-buffer", "-b", buf).Run() }

	// looked at last, right before the paste, as the agent may end at any time
	pane, runs := tmuxPane(ctx, tmux, p.Target)
	if pane == "" {
		drop()
		return errors.New("tmux pane " + p.Target + " is gone")
	}
	if takesCommands(runs) {
		drop()
		return errors.New("no agent runs in tmux pane " + p.Target + ", and a shell would run the message")
	}
	if exec.CommandContext(ctx, tmux, "paste-buffer", "-p", "-d", "-b", buf, "-t", pane).Run() != nil {
		drop()
		return errors.New("tmux could not paste to pane " + p.Target)
	}
	if exec.CommandContext(ctx, tmux, "send-keys", "-t", pane, "Enter").Run() != nil {
		return errors.New("tmux could not submit message to pane " + p.Target)
	}
	return nil
}

func init() {
	RegisterPushDriver(tmuxPushDriver{})
}
