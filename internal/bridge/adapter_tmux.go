package bridge

import (
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub"
)

type tmuxAdapter struct{}

func (tmuxAdapter) ID() string          { return "tmux" }
func (tmuxAdapter) DisplayName() string { return "tmux" }
func (tmuxAdapter) EnvVars() []string   { return []string{"TMUX_PANE"} }
func (tmuxAdapter) Fallback() bool      { return true }
func (tmuxAdapter) Delivery() DeliveryMode {
	return DeliveryPush
}
func (tmuxAdapter) DefaultBlind() bool { return true }
func (tmuxAdapter) SandboxFix() bool   { return false }
func (tmuxAdapter) ShareNote() string {
	return "Messages are pasted into this tmux pane by Ostio."
}
func (tmuxAdapter) ParseHook(string, []byte) HookResult { return HookResult{} }
func (tmuxAdapter) MidTaskLimit() int                   { return 0 }
func (tmuxAdapter) FormatMidTask(string, string) string { return "" }
func (tmuxAdapter) Setup() *SetupSpec                   { return nil }

func (tmuxAdapter) Detect(env func(string) string) (string, string, bool) {
	if pane := env("TMUX_PANE"); pane != "" {
		return pane, "TMUX_PANE", true
	}
	return "", "", false
}

func (tmuxAdapter) BuildPush(env func(string) string) (*hub.Push, *errs.Error) {
	pane := env("TMUX_PANE")
	if pane == "" {
		return nil, errs.New("validation_error",
			"TMUX_PANE is not set",
			"run inside a tmux pane or pass --target <pane>")
	}
	return &hub.Push{Driver: "tmux", Target: pane}, nil
}

func init() {
	Register(tmuxAdapter{})
}
