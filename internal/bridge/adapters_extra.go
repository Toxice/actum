package bridge

import (
	"encoding/json"
	"slices"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub"
)

// pullHarnessAdapter is a data-driven Adapter for pull-based coding-agent harnesses.
type pullHarnessAdapter struct {
	id            string
	displayName   string
	envVars       []string
	stdout        string
	sessionFields []string
	workingEvents []string
	idleEvents    []string
	awayEvents    []string
	shareNote     string
	setup         *SetupSpec
}

func (a *pullHarnessAdapter) ID() string          { return a.id }
func (a *pullHarnessAdapter) DisplayName() string { return a.displayName }
func (a *pullHarnessAdapter) EnvVars() []string   { return slices.Clone(a.envVars) }
func (a *pullHarnessAdapter) Fallback() bool      { return false }
func (a *pullHarnessAdapter) Delivery() DeliveryMode {
	return DeliveryPull
}
func (a *pullHarnessAdapter) DefaultBlind() bool { return true }
func (a *pullHarnessAdapter) SandboxFix() bool   { return false }
func (a *pullHarnessAdapter) BuildPush(func(string) string) (*hub.Push, *errs.Error) {
	return nil, nil
}
func (a *pullHarnessAdapter) ShareNote() string                   { return a.shareNote }
func (a *pullHarnessAdapter) MidTaskLimit() int                   { return 0 }
func (a *pullHarnessAdapter) FormatMidTask(string, string) string { return "" }
func (a *pullHarnessAdapter) Setup() *SetupSpec                   { return a.setup }

func (a *pullHarnessAdapter) Detect(env func(string) string) (string, string, bool) {
	for _, k := range a.envVars {
		if v := env(k); v != "" {
			return v, k, true
		}
	}
	return "", "", false
}

func (a *pullHarnessAdapter) ParseHook(event string, payload []byte) HookResult {
	res := HookResult{Stdout: a.stdout}
	var fields map[string]any
	if json.Unmarshal(payload, &fields) != nil {
		return res
	}
	for _, k := range a.sessionFields {
		if s, ok := fields[k].(string); ok && s != "" {
			res.SessionID = s
			break
		}
	}
	if res.SessionID == "" {
		return res
	}
	switch {
	case slices.Contains(a.workingEvents, event):
		res.Status = "working"
	case slices.Contains(a.idleEvents, event):
		res.Status = "idle"
	case slices.Contains(a.awayEvents, event):
		res.Status = "away"
	}
	return res
}

func init() {
	Register(&pullHarnessAdapter{
		id:            "codex",
		displayName:   "Codex CLI",
		envVars:       []string{"CODEX_THREAD_ID", "CODEX_SESSION_ID"},
		sessionFields: []string{"thread_id", "session_id"},
		workingEvents: []string{"UserPromptSubmit", "SessionStart"},
		idleEvents:    []string{"Stop", "AfterAgent"},
		awayEvents:    []string{"SessionEnd"},
		shareNote:     "Check for messages with: ostio read",
		setup: &SetupSpec{
			Program: "codex",
			Dir:     "codex",
			After:   "Load ~/.ostio/plugins/codex/skills/share/SKILL.md and hooks.json in Codex CLI, then restart open sessions.",
		},
	})

	Register(&pullHarnessAdapter{
		id:            "gemini",
		displayName:   "Gemini CLI",
		envVars:       []string{"GEMINI_CLI_SESSION_ID", "GEMINI_SESSION_ID"},
		stdout:        "{}\n",
		sessionFields: []string{"session_id", "sessionId"},
		workingEvents: []string{"BeforeAgent"},
		idleEvents:    []string{"AfterAgent", "Stop"},
		awayEvents:    []string{"SessionEnd"},
		shareNote:     "Check for messages with: ostio read",
		setup: &SetupSpec{
			Program: "gemini",
			Dir:     "gemini",
			After:   "Merge ~/.ostio/plugins/gemini/hooks.json into ~/.gemini/settings.json and load skills/share/SKILL.md, then restart Gemini CLI.",
		},
	})

	Register(&pullHarnessAdapter{
		id:            "opencode",
		displayName:   "OpenCode",
		envVars:       []string{"OPENCODE_SESSION_ID"},
		sessionFields: []string{"session_id", "sessionID"},
		workingEvents: []string{"session.busy", "BeforeTurn"},
		idleEvents:    []string{"session.idle", "Stop"},
		awayEvents:    []string{"session.deleted", "SessionEnd"},
		shareNote:     "Check for messages with: ostio read",
		setup: &SetupSpec{
			Program: "opencode",
			Dir:     "opencode",
			After:   "Add ~/.ostio/plugins/opencode/skills/share/SKILL.md to your OpenCode skills folder, then restart OpenCode.",
		},
	})

	Register(&pullHarnessAdapter{
		id:            "cursor",
		displayName:   "Cursor",
		envVars:       []string{"CURSOR_SESSION_ID"}, // not CURSOR_TRACE_ID, which the user's own terminals in Cursor have too
		stdout:        "{}\n",
		sessionFields: []string{"conversation_id", "session_id"},
		workingEvents: []string{"beforeSubmitPrompt"},
		idleEvents:    []string{"stop"},
		awayEvents:    []string{"sessionEnd"},
		shareNote:     "Check for messages with: ostio read",
		setup: &SetupSpec{
			Program: "cursor",
			Dir:     "cursor",
			After:   "Merge ~/.ostio/plugins/cursor/hooks.json into ~/.cursor/hooks.json and load skills/share/SKILL.md, then restart Cursor.",
		},
	})

	Register(&pullHarnessAdapter{
		id:            "windsurf",
		displayName:   "Windsurf",
		envVars:       []string{"WINDSURF_SESSION_ID"},
		sessionFields: []string{"session_id", "conversation_id"},
		workingEvents: []string{"pre_user_prompt"},
		idleEvents:    []string{"post_cascade_response", "stop"},
		awayEvents:    []string{"session_end"},
		shareNote:     "Check for messages with: ostio read",
	})

	Register(&pullHarnessAdapter{
		id:            "acp",
		displayName:   "ACP",
		envVars:       []string{"ACP_SESSION_ID"},
		sessionFields: []string{"session_id", "sessionId"},
		workingEvents: []string{"prompt"},
		idleEvents:    []string{"idle", "stop"},
		awayEvents:    []string{"end"},
		shareNote:     "Check for messages with: ostio read",
	})
}
