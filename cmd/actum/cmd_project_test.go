package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActumfileCommandsHelpStdoutExitZero(t *testing.T) {
	for _, cmd := range []string{"up", "approve", "pair", "unpair", "status", "relay"} {
		for _, argv := range [][]string{{cmd, "--help"}, {cmd, "-h"}, {"help", cmd}} {
			var out, errOut bytes.Buffer
			code := realMain(argv, &out, &errOut)
			if code != 0 {
				t.Errorf("%v: exit %d, stderr=%q", argv, code, errOut.String())
			}
			if !strings.Contains(out.String(), "actum "+cmd) || errOut.Len() != 0 {
				t.Errorf("%v: stdout=%q stderr=%q", argv, out.String(), errOut.String())
			}
		}
	}
}

func TestActumfileCommandsInAgentEnforcement(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "sess-test-123")
	t.Setenv("ACTUM_HUB_DIR", filepath.Join(t.TempDir(), "hub"))

	blocked := [][]string{
		{"up"},
		{"approve"},
		{"pair", "--role", "teammate"},
		{"unpair", "bob"},
		{"relay"},
	}
	for _, argv := range blocked {
		var out, errOut bytes.Buffer
		code := realMain(argv, &out, &errOut)
		if code != 1 || !strings.Contains(errOut.String(), "agent_session") {
			t.Errorf("%v inside agent: code=%d stderr=%q", argv, code, errOut.String())
		}
	}

	// `actum status` is read-only and MUST NOT fail with agent_session (it fails with hub_not_running instead).
	var out, errOut bytes.Buffer
	code := realMain([]string{"status"}, &out, &errOut)
	if code != 1 || strings.Contains(errOut.String(), "agent_session") || !strings.Contains(errOut.String(), "hub_not_running") {
		t.Errorf("status inside agent: code=%d stderr=%q", code, errOut.String())
	}
}

func TestCmdApproveFirstRunAndDrift(t *testing.T) {
	// Ensure we are NOT inside an agent session for this unit test.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("ACTUM_HUB_DIR", filepath.Join(t.TempDir(), "hub"))

	root := t.TempDir()
	toolsDir := filepath.Join(root, "tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoAct := `server "repo" {
  description = "Repo tools"
  a2a {
    actions = [search]
    version = "1.0.0"
  }
}

action "search" {
  description = "Searches."
  input { text: str "Query" }
  output = str
  do { input.text }
}
`
	actumfileSrc := `actumfile 1
project "demo-app" { description = "Demo" }
transport { relay = "https://relay.example.com" }
load { files = ["./tools/repo.act"] }
slot "backend" {}
role "teammate" {
  allow = ["repo/search"]
  sessions = ["backend"]
  per_hour = 60
}
`
	if err := os.WriteFile(filepath.Join(toolsDir, "repo.act"), []byte(repoAct), 0o644); err != nil {
		t.Fatal(err)
	}
	afPath := filepath.Join(root, "Actumfile")
	if err := os.WriteFile(afPath, []byte(actumfileSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Declining approval ("n") exits 1 and stores nothing.
	var out, errOut bytes.Buffer
	if code := cmdApprove([]string{"-f", afPath}, strings.NewReader("n\n"), &out, &errOut); code != 1 || !strings.Contains(out.String(), "Cancelled") {
		t.Fatalf("decline: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// 2. Approving ("y") succeeds.
	out.Reset()
	errOut.Reset()
	if code := cmdApprove([]string{"-f", afPath}, strings.NewReader("y\n"), &out, &errOut); code != 0 || !strings.Contains(out.String(), "Approved demo-app") {
		t.Fatalf("approve: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// 3. Re-running with no changes reports already approved (no prompt needed).
	out.Reset()
	errOut.Reset()
	if code := cmdApprove([]string{"-f", afPath}, strings.NewReader(""), &out, &errOut); code != 0 || !strings.Contains(out.String(), "already approved") {
		t.Fatalf("unchanged: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// 4. Editing repo.act to add network permission triggers drift diff highlighting permission change!
	netRepoAct := strings.Replace(repoAct, `output = str
  do { input.text }`, `output = any
  do { GET("https://api.github.com/zen") }`, 1)
	if err := os.WriteFile(filepath.Join(toolsDir, "repo.act"), []byte(netRepoAct), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := cmdApprove([]string{"-f", afPath}, strings.NewReader("y\n"), &out, &errOut); code != 0 {
		t.Fatalf("drift approve: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "Permission changes:") || !strings.Contains(out.String(), "api.github.com") {
		t.Errorf("drift output missing permission diff:\n%s", out.String())
	}
}
