package bridge

import "testing"

func TestMe(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ claude, antigravity, id, agent, code string }{
		{"c-1", "", "claude:c-1", "Claude Code", ""},
		{"", "a-1", "antigravity:a-1", "Antigravity", ""},
		{"", "", "", "", "no_session"},
		{"c-1", "a-1", "", "", "two_sessions"},
	} {
		id, agent, e := Me(func(k string) string {
			return map[string]string{"CLAUDE_CODE_SESSION_ID": c.claude, "ANTIGRAVITY_CONVERSATION_ID": c.antigravity}[k]
		})
		code := ""
		if e != nil {
			code = e.Code
		}
		if id != c.id || agent != c.agent || code != c.code {
			t.Errorf("%+v: got %q %q %v", c, id, agent, e)
		}
	}
}
