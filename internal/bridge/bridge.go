// Package bridge is what runs inside an agent's session.
package bridge

import "github.com/toxice/actum/internal/errs"

// Me finds the session from CLAUDE_CODE_SESSION_ID or ANTIGRAVITY_CONVERSATION_ID; both set or none is an error.
func Me(env func(string) string) (id, agent string, e *errs.Error) {
	claude, antigravity := env("CLAUDE_CODE_SESSION_ID"), env("ANTIGRAVITY_CONVERSATION_ID")
	switch {
	case claude != "" && antigravity != "": // one was started from inside the other, and which is the inner one cannot be told
		return "", "", errs.New("two_sessions", "both CLAUDE_CODE_SESSION_ID and ANTIGRAVITY_CONVERSATION_ID are set, so which session this is cannot be told",
			"run the command with the variable of the other program unset")
	case claude != "":
		return "claude:" + claude, "Claude Code", nil
	case antigravity != "":
		return "antigravity:" + antigravity, "Antigravity", nil
	}
	return "", "", errs.New("no_session", "this command works only in an agent's session", "run it inside Claude Code or Antigravity")
}
