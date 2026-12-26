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

func TestAdapterRegistryAndInSession(t *testing.T) {
	t.Parallel()
	claude := AdapterByID("claude")
	agy := AdapterByID("antigravity")
	if claude == nil || agy == nil {
		t.Fatalf("missing built-in adapters: claude=%v antigravity=%v", claude, agy)
	}
	if claude.Delivery() != DeliveryPull || claude.DefaultBlind() || claude.SandboxFix() {
		t.Errorf("unexpected claude adapter props")
	}
	if agy.Delivery() != DeliveryPush || !agy.DefaultBlind() || !agy.SandboxFix() {
		t.Errorf("unexpected antigravity adapter props")
	}

	envClaude := func(k string) string {
		if k == "CLAUDE_CODE_SESSION_ID" {
			return "c-99"
		}
		return ""
	}
	a, id, e := Detect(envClaude)
	if e != nil || a == nil || a.ID() != "claude" || id != "claude:c-99" {
		t.Fatalf("Detect claude: %v %q %v", a, id, e)
	}
	if !InSession(envClaude) {
		t.Error("InSession should be true for Claude Code")
	}
	if InSession(func(string) string { return "" }) {
		t.Error("InSession should be false when no env vars are set")
	}
}
