package bridge

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
)

// DeliveryMode describes how messages from ActumHub reach a session.
type DeliveryMode string

const (
	// DeliveryPull means the session polls or is woken by a hook and reads via `actum read`.
	DeliveryPull DeliveryMode = "pull"
	// DeliveryPush means the hub writes messages directly to the session via a hub.PushDriver.
	DeliveryPush DeliveryMode = "push"
)

// HookResult is the normalized outcome of parsing one harness hook payload.
type HookResult struct {
	SessionID string
	Status    string // "working", "idle", "away", "failed", or ""
	Asks      bool
	WaitWake  bool   // block waiting for messages and exit 2 to wake the harness
	Stdout    string // printed to stdout before exiting (e.g. "{}\n")
}

// SetupSpec describes how `actum setup` installs and removes an adapter's plugin or skill files.
type SetupSpec struct {
	Program string
	Dir     string
	Install func(dir string) [][]string
	Remove  func(dir string) [][]string
	Check   func() error
	After   string
}

// Adapter integrates one coding-agent harness with ActumHub.
type Adapter interface {
	ID() string
	DisplayName() string
	EnvVars() []string
	// Fallback adapters (such as tmux) are used only when no primary adapter matches,
	// and do not count as an active agent session for InSession.
	Fallback() bool
	Detect(env func(string) string) (rawID string, matchedVar string, ok bool)
	Delivery() DeliveryMode
	DefaultBlind() bool
	SandboxFix() bool
	BuildPush(env func(string) string) (*hub.Push, *errs.Error)
	ShareNote() string
	ParseHook(event string, payload []byte) HookResult
	Setup() *SetupSpec
}

var (
	adaptersMu sync.RWMutex
	adapters   []Adapter
	adapterMap = map[string]Adapter{}
)

// Register adds or replaces a harness adapter in registration order.
func Register(a Adapter) {
	if a == nil || a.ID() == "" {
		return
	}
	adaptersMu.Lock()
	defer adaptersMu.Unlock()
	if _, exists := adapterMap[a.ID()]; exists {
		for i, cur := range adapters {
			if cur.ID() == a.ID() {
				adapters[i] = a
				break
			}
		}
	} else {
		adapters = append(adapters, a)
	}
	adapterMap[a.ID()] = a
}

// Adapters returns all registered adapters in registration order.
func Adapters() []Adapter {
	adaptersMu.RLock()
	defer adaptersMu.RUnlock()
	out := make([]Adapter, len(adapters))
	copy(out, adapters)
	return out
}

// AdapterByID returns the registered adapter for id, or nil.
func AdapterByID(id string) Adapter {
	adaptersMu.RLock()
	a := adapterMap[id]
	adaptersMu.RUnlock()
	return a
}

// AllEnvVars returns every environment variable inspected by primary (non-fallback) adapters.
func AllEnvVars() []string {
	adaptersMu.RLock()
	defer adaptersMu.RUnlock()
	var vars []string
	for _, a := range adapters {
		if !a.Fallback() {
			vars = append(vars, a.EnvVars()...)
		}
	}
	return vars
}

// InSession reports whether env belongs to a primary (non-fallback) coding-agent session.
func InSession(env func(string) string) bool {
	adaptersMu.RLock()
	defer adaptersMu.RUnlock()
	for _, a := range adapters {
		if a.Fallback() {
			continue
		}
		if _, _, ok := a.Detect(env); ok {
			return true
		}
	}
	return false
}

// Detect identifies the active coding-agent session from env.
// Primary adapters are checked first; if two primary adapters match, two_sessions is returned.
// Fallback adapters (such as tmux) are consulted only when no primary adapter matches.
func Detect(env func(string) string) (Adapter, string, *errs.Error) {
	adaptersMu.RLock()
	list := make([]Adapter, len(adapters))
	copy(list, adapters)
	adaptersMu.RUnlock()

	type hit struct {
		adapter Adapter
		rawID   string
		envVar  string
	}
	var primary, fallback []hit
	for _, a := range list {
		raw, v, ok := a.Detect(env)
		if !ok {
			continue
		}
		h := hit{a, raw, v}
		if a.Fallback() {
			fallback = append(fallback, h)
		} else {
			primary = append(primary, h)
		}
	}
	switch {
	case len(primary) > 1:
		var names []string
		for _, h := range primary {
			names = append(names, h.envVar)
		}
		return nil, "", errs.New("two_sessions",
			"both "+strings.Join(names, " and ")+" are set, so which session this is cannot be told",
			"run the command with the variable of the other program unset")
	case len(primary) == 1:
		h := primary[0]
		return h.adapter, h.adapter.ID() + ":" + h.rawID, nil
	case len(fallback) == 1:
		h := fallback[0]
		return h.adapter, h.adapter.ID() + ":" + h.rawID, nil
	default:
		return nil, "", errs.New("no_session",
			"this command works only in an agent's session",
			"run it inside a supported coding agent (Claude Code, Antigravity, Codex CLI, Gemini CLI, OpenCode, Cursor), or share a tmux pane with: actum share --tmux <name>")
	}
}

/* built-in adapters: Claude Code and Antigravity */

type claudeAdapter struct{}

func (claudeAdapter) ID() string          { return "claude" }
func (claudeAdapter) DisplayName() string { return "Claude Code" }
func (claudeAdapter) EnvVars() []string   { return []string{"CLAUDE_CODE_SESSION_ID"} }
func (claudeAdapter) Fallback() bool      { return false }
func (claudeAdapter) Delivery() DeliveryMode {
	return DeliveryPull
}
func (claudeAdapter) DefaultBlind() bool { return false }
func (claudeAdapter) SandboxFix() bool   { return false }
func (claudeAdapter) BuildPush(func(string) string) (*hub.Push, *errs.Error) {
	return nil, nil
}
func (claudeAdapter) ShareNote() string {
	return "Messages wake this session by themselves once the ActumHub plugin is installed: actum setup"
}

func (claudeAdapter) Detect(env func(string) string) (string, string, bool) {
	if v := env("CLAUDE_CODE_SESSION_ID"); v != "" {
		return v, "CLAUDE_CODE_SESSION_ID", true
	}
	return "", "", false
}

func (claudeAdapter) ParseHook(event string, payload []byte) HookResult {
	var f struct {
		Session string `json:"session_id"`
		Mode    string `json:"permission_mode"`
	}
	if json.Unmarshal(payload, &f) != nil || f.Session == "" {
		return HookResult{}
	}
	// only default and plan ask before acting; a mode that is new or not said may not
	asks := f.Mode != "default" && f.Mode != "plan"
	var status string
	switch event {
	case "UserPromptSubmit":
		status = "working"
	case "Stop", "Interrupt": // Stop does not run when the user presses Esc
		status = "idle"
	case "StopFailure": // an API error ends a turn without a Stop; its input says no permission mode
		status = "failed"
	case "SessionEnd":
		status = "away"
	}
	return HookResult{
		SessionID: f.Session,
		Status:    status,
		Asks:      asks,
		WaitWake:  event == "Stop",
	}
}

func (claudeAdapter) Setup() *SetupSpec {
	return &SetupSpec{
		Program: "claude",
		Dir:     "claude",
		Install: func(dir string) [][]string {
			return [][]string{{"plugin", "marketplace", "add", dir}, {"plugin", "install", "actum@actum"}}
		},
		Remove: func(string) [][]string {
			return [][]string{{"plugin", "uninstall", "actum@actum"}, {"plugin", "marketplace", "remove", "actum"}}
		},
		After: "Restart the Claude Code sessions that are open.",
	}
}

type antigravityAdapter struct{}

func (antigravityAdapter) ID() string          { return "antigravity" }
func (antigravityAdapter) DisplayName() string { return "Antigravity" }
func (antigravityAdapter) EnvVars() []string   { return []string{"ANTIGRAVITY_CONVERSATION_ID"} }
func (antigravityAdapter) Fallback() bool      { return false }
func (antigravityAdapter) Delivery() DeliveryMode {
	return DeliveryPush
}
func (antigravityAdapter) DefaultBlind() bool { return true }
func (antigravityAdapter) SandboxFix() bool   { return true }
func (antigravityAdapter) ShareNote() string  { return "" }

func (antigravityAdapter) Detect(env func(string) string) (string, string, bool) {
	if v := env("ANTIGRAVITY_CONVERSATION_ID"); v != "" {
		return v, "ANTIGRAVITY_CONVERSATION_ID", true
	}
	return "", "", false
}

func (antigravityAdapter) BuildPush(env func(string) string) (*hub.Push, *errs.Error) {
	p := hub.Push{
		Driver:       "antigravity",
		Address:      env("ANTIGRAVITY_LS_ADDRESS"),
		Token:        env("ANTIGRAVITY_CSRF_TOKEN"),
		Conversation: env("ANTIGRAVITY_CONVERSATION_ID"),
	}
	if p.Address == "" || p.Token == "" {
		return nil, errs.New("validation_error",
			"Antigravity did not give this command what the hub needs to write to the session",
			"run this command outside the sandbox, and check that actum hub runs")
	}
	return &p, nil
}

func (antigravityAdapter) ParseHook(event string, payload []byte) HookResult {
	res := HookResult{Stdout: "{}\n"}
	var f struct {
		Conversation string `json:"conversationId"`
	}
	if json.Unmarshal(payload, &f) != nil || f.Conversation == "" {
		return res
	}
	switch event {
	case "PreInvocation":
		res.Status = "working"
	case "Stop":
		res.Status = "idle"
	}
	res.SessionID = f.Conversation
	return res
}

func (antigravityAdapter) Setup() *SetupSpec {
	return &SetupSpec{
		Program: "agy",
		Dir:     "antigravity",
		Install: func(dir string) [][]string {
			return [][]string{{"plugin", "install", dir}}
		},
		Remove: func(string) [][]string {
			return [][]string{{"plugin", "uninstall", "actum"}}
		},
		Check: func() error {
			_, err := hub.Agy()
			return err
		},
		After: "Restart the Antigravity sessions that are open, and open /plugin there once to review the hooks.",
	}
}

func init() {
	Register(claudeAdapter{})
	Register(antigravityAdapter{})
}
