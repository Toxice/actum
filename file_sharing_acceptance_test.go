package actum_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/files"
	"github.com/toxice/actum/internal/hub"
)

func runActumInDir(t *testing.T, dir string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = cleanEnv(env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return out.String(), errOut.String(), code
}

func dialHubWait(t *testing.T, hubDir string, timeout time.Duration) *hub.Client {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c, e := hub.Dial(hubDir); e == nil {
			if _, se := c.State(); se == nil {
				return c
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("hub in %s did not become reachable within %s", hubDir, timeout)
	return nil
}

func TestFileSharingLocalSameLaptopEndToEnd(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	workDir := t.TempDir()
	port := freePortPair(t)
	baseEnv := []string{"ACTUM_HUB_DIR=" + hubDir}

	_, _, hubW := startCmdLines(t, baseEnv, workDir, "hub", "--no-browser", "--port", fmt.Sprintf("%d", port))
	hubW.waitMatch(t, regexp.MustCompile(`Hub: http://127\.0\.0\.1:`), 10*time.Second)

	c := dialHubWait(t, hubDir, 10*time.Second)

	aliceEnv := append(append([]string{}, baseEnv...), "CLAUDE_CODE_SESSION_ID=sess-local-alice")
	bobEnv := append(append([]string{}, baseEnv...), "CLAUDE_CODE_SESSION_ID=sess-local-bob")

	if out, errOut, code := runActumInDir(t, workDir, aliceEnv, "share", "backend"); code != 0 {
		t.Fatalf("alice share: code=%d out=%q err=%q", code, out, errOut)
	}
	if out, errOut, code := runActumInDir(t, workDir, bobEnv, "share", "frontend"); code != 0 {
		t.Fatalf("bob share: code=%d out=%q err=%q", code, out, errOut)
	}
	// Mark frontend as non-asking so open Tier 1 messages deliver without holding.
	if e := c.Mark("claude:sess-local-bob", "idle", false); e != nil {
		t.Fatal(e)
	}

	// 1. Tier 3 hard-block: .env file MUST be rejected.
	envFile := filepath.Join(workDir, ".env")
	if err := os.WriteFile(envFile, []byte("API_SECRET=supersecretvalue12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runActumInDir(t, workDir, aliceEnv, "send", "--file", envFile, "frontend", "here is env"); code == 0 {
		t.Fatalf("expected .env send to fail, succeeded: out=%q err=%q", out, errOut)
	}

	// 2. Tier 1 local file transfer via compiled `actum send --file` and `actum read`.
	codeFile := filepath.Join(workDir, "api.go")
	codeContent := []byte("package api\n// shared locally\nfunc Ping() string { return \"pong\" }\n")
	if err := os.WriteFile(codeFile, codeContent, 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runActumInDir(t, workDir, aliceEnv, "send", "--file", codeFile, "frontend", "please review api.go")
	if code != 0 || !strings.Contains(out, "Waiting for your user") {
		t.Fatalf("Tier 1 first send: code=%d out=%q err=%q", code, out, errOut)
	}

	// Human approves the first conversation.
	st, e := c.State()
	if e != nil || len(st.Talks) != 1 || len(st.Talks[0].Messages) != 1 {
		t.Fatalf("unexpected state: %+v err=%v", st, e)
	}
	if e := c.Answer(st.Talks[0].ID, "allow", []string{st.Talks[0].Messages[0].ID}); e != nil {
		t.Fatal(e)
	}

	// Frontend runs `actum read` and gets the quarantined file path!
	readOut, readErr, readCode := runActumInDir(t, workDir, bobEnv, "read")
	if readCode != 0 {
		t.Fatalf("frontend read: code=%d out=%q err=%q", readCode, readOut, readErr)
	}
	re := regexp.MustCompile(`\[file\] api\.go \([^)]+\) -> (.+)`)
	m := re.FindStringSubmatch(readOut)
	if len(m) != 2 {
		t.Fatalf("actum read output missing file pointer:\n%s", readOut)
	}
	quarantinedPath := strings.TrimSpace(m[1])
	gotBytes, err := os.ReadFile(quarantinedPath)
	if err != nil || !bytes.Equal(gotBytes, codeContent) {
		t.Fatalf("quarantined file mismatch at %q: err=%v got=%q", quarantinedPath, err, string(gotBytes))
	}

	// 3. Tier 2 binary/script MUST still be held even though the conversation is now open!
	scriptFile := filepath.Join(workDir, "deploy.sh")
	if err := os.WriteFile(scriptFile, []byte("#!/bin/sh\necho deploy\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out2, errOut2, code2 := runActumInDir(t, workDir, aliceEnv, "send", "--file", scriptFile, "frontend", "check script")
	if code2 != 0 || !strings.Contains(out2, "Waiting for your user") {
		t.Fatalf("expected Tier 2 script to be held even in open talk: code=%d out=%q err=%q", code2, out2, errOut2)
	}
}

func TestFileSharingRemoteMultiChunkOverBlindRelayEndToEnd(t *testing.T) {
	// 1. Start real compiled `actum relay`.
	_, _, relayW := startCmdLines(t, nil, t.TempDir(), "relay", "--listen", "127.0.0.1:0")
	relayURL := relayW.waitMatch(t, regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`), 10*time.Second)

	afSrc := fmt.Sprintf(`actumfile 1
project "file-collab" { description = "File sharing acceptance" }
transport { relay = %q }
slot "backend" {}
slot "reviewer" {}
role "teammate" {
  sessions = ["backend", "reviewer"]
  per_hour = 120
}
`, relayURL)

	setupRepo := func() (repoDir, hubDir string) {
		repoDir = t.TempDir()
		hubDir = filepath.Join(t.TempDir(), "hub")
		if err := os.WriteFile(filepath.Join(repoDir, "Actumfile"), []byte(afSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		return repoDir, hubDir
	}

	aliceRepo, aliceHub := setupRepo()
	bobRepo, bobHub := setupRepo()
	aliceEnv := []string{"ACTUM_HUB_DIR=" + aliceHub}
	bobEnv := []string{"ACTUM_HUB_DIR=" + bobHub}

	// 2. Approve both Actumfiles.
	for _, x := range []struct {
		dir string
		env []string
	}{{aliceRepo, aliceEnv}, {bobRepo, bobEnv}} {
		cmd := exec.Command(bin, "approve", "--allow-insecure-local-relay")
		cmd.Dir = x.dir
		cmd.Env = cleanEnv(x.env...)
		cmd.Stdin = strings.NewReader("y\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("approve %s: %v\n%s", x.dir, err, out)
		}
	}

	// 3. Start `actum up` on Alice and Bob.
	alicePort := freePortPair(t)
	bobPort := freePortPair(t, alicePort)
	_, _, aliceUpW := startCmdLines(t, aliceEnv, aliceRepo, "up", "--allow-insecure-local-relay", "--port", fmt.Sprintf("%d", alicePort))
	_, _, bobUpW := startCmdLines(t, bobEnv, bobRepo, "up", "--allow-insecure-local-relay", "--port", fmt.Sprintf("%d", bobPort))
	aliceUpW.waitMatch(t, regexp.MustCompile(`file-collab up\.`), 15*time.Second)
	bobUpW.waitMatch(t, regexp.MustCompile(`file-collab up\.`), 15*time.Second)

	// 4. Pair Alice and Bob via `actum pair` subprocesses.
	alicePairCmd, aliceIn, alicePairW := startCmdLines(t, aliceEnv, aliceRepo, "pair", "--role", "teammate", "--as", "bob")
	pairCode := alicePairW.waitMatch(t, regexp.MustCompile(`actum-pair://v1/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), 10*time.Second)

	bobPairCmd, bobIn, bobPairW := startCmdLines(t, bobEnv, bobRepo, "pair", pairCode, "--as", "alice", "--role", "teammate")
	checkRe := regexp.MustCompile(`[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}`)
	bobCheck := bobPairW.waitMatch(t, checkRe, 10*time.Second)
	aliceCheck := alicePairW.waitMatch(t, checkRe, 10*time.Second)
	if aliceCheck != bobCheck {
		t.Fatalf("check code mismatch: alice=%q bob=%q", aliceCheck, bobCheck)
	}
	_, _ = io.WriteString(bobIn, "y\n")
	_, _ = io.WriteString(aliceIn, "y\n")
	if err := alicePairCmd.Wait(); err != nil {
		t.Fatalf("alice pair: %v", err)
	}
	if err := bobPairCmd.Wait(); err != nil {
		t.Fatalf("bob pair: %v", err)
	}

	// 5. Share agent sessions inside each project repo.
	aliceSessEnv := append(append([]string{}, aliceEnv...), "CLAUDE_CODE_SESSION_ID=sess-remote-alice")
	bobSessEnv := append(append([]string{}, bobEnv...), "CLAUDE_CODE_SESSION_ID=sess-remote-bob")
	if out, errOut, code := runActumInDir(t, aliceRepo, aliceSessEnv, "share", "backend"); code != 0 {
		t.Fatalf("alice share: code=%d out=%q err=%q", code, out, errOut)
	}
	if out, errOut, code := runActumInDir(t, bobRepo, bobSessEnv, "share", "reviewer"); code != 0 {
		t.Fatalf("bob share: code=%d out=%q err=%q", code, out, errOut)
	}

	aliceClient := dialHubWait(t, aliceHub, 10*time.Second)
	bobClient := dialHubWait(t, bobHub, 10*time.Second)
	_ = bobClient.Mark("claude:sess-remote-bob", "idle", false)

	// Wait for meet loop to propagate bob/reviewer to Alice.
	deadline := time.Now().Add(15 * time.Second)
	discovered := false
	for time.Now().Before(deadline) {
		st, e := aliceClient.State()
		if e == nil {
			for _, rp := range st.Remote {
				if rp.Name == "bob" {
					for _, s := range rp.Sessions {
						if s.Name == "reviewer" {
							discovered = true
						}
					}
				}
			}
		}
		if discovered {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !discovered {
		t.Fatalf("Alice never discovered bob/reviewer over blind relay")
	}

	// 6. Create a 3.2 MiB (4-chunk) PDF file and send via compiled `actum send --file`.
	pdfPath := filepath.Join(aliceRepo, "design.pdf")
	payload := make([]byte, 3*files.RelayChunkSize+200*1024)
	copy(payload, []byte("%PDF-1.7\n%"))
	if _, err := rand.Read(payload[10:]); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantHash[:])
	if err := os.WriteFile(pdfPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	sendOut, sendErr, sendCode := runActumInDir(t, aliceRepo, aliceSessEnv, "send", "--file", pdfPath, "bob/reviewer", "review v2")
	if sendCode != 0 || !strings.Contains(sendOut, "Choose how to send this file") {
		t.Fatalf("alice send --file: code=%d out=%q err=%q", sendCode, sendOut, sendErr)
	}

	// 7. Alice's human chooses native Actum relay transport.
	aliceState, e := aliceClient.State()
	if e != nil || len(aliceState.PendingSends) != 1 {
		t.Fatalf("expected 1 PendingSend on Alice, got %+v err=%v", aliceState.PendingSends, e)
	}
	if _, e := aliceClient.ChoosePendingSend(context.Background(), aliceState.PendingSends[0].ID, hub.SendChoice{Mode: "native"}); e != nil {
		t.Fatalf("ChoosePendingSend native: %v", e)
	}

	// 8. Wait for Bob's hub to receive the held attachment pointer (zero bytes downloaded yet!).
	var talkID, msgID string
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		bst, e := bobClient.State()
		if e == nil && len(bst.Talks) > 0 {
			for _, k := range bst.Talks {
				for _, m := range k.Messages {
					if m.State == "held" && len(m.Attachments) == 1 {
						if m.Attachments[0].LocalPath != "" {
							t.Fatalf("expected empty LocalPath before Bob approval, got %q", m.Attachments[0].LocalPath)
						}
						talkID, msgID = k.ID, m.ID
					}
				}
			}
		}
		if talkID != "" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if talkID == "" {
		t.Fatalf("Bob never received held attachment pointer over blind relay")
	}

	// 9. Bob's human approves -> pulls all 4 HPKE-sealed chunks via compiled `actum relay` `/files`.
	if e := bobClient.Answer(talkID, "allow", []string{msgID}); e != nil {
		t.Fatalf("Bob Answer allow: %v", e)
	}

	// 10. Bob's agent runs `actum read` and reads the verified quarantined file!
	readOut, readErr, readCode := runActumInDir(t, bobRepo, bobSessEnv, "read")
	if readCode != 0 {
		t.Fatalf("bob read: code=%d out=%q err=%q", readCode, readOut, readErr)
	}
	re := regexp.MustCompile(`\[file\] design\.pdf \([^)]+\) -> (.+)`)
	m := re.FindStringSubmatch(readOut)
	if len(m) != 2 {
		t.Fatalf("bob read missing file pointer:\n%s", readOut)
	}
	gotPath := strings.TrimSpace(m[1])
	gotData, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("read quarantined design.pdf at %q: %v", gotPath, err)
	}
	gotHash := sha256.Sum256(gotData)
	if hex.EncodeToString(gotHash[:]) != wantHex {
		t.Fatalf("3.2 MiB file SHA-256 mismatch: got %x want %s", gotHash, wantHex)
	}
}

func TestFileSharingStorageCLISecurityEndToEnd(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	workDir := t.TempDir()
	humanEnv := []string{"ACTUM_HUB_DIR=" + hubDir}
	agentEnv := []string{"ACTUM_HUB_DIR=" + hubDir, "CLAUDE_CODE_SESSION_ID=sess-sec-1"}

	// 1. Human adds an S3 profile outside an agent session.
	out, errOut, code := runActumInDir(t, workDir, humanEnv,
		"storage", "add", "s3",
		"--name", "team_r2",
		"--endpoint", "https://acct.r2.cloudflarestorage.com",
		"--bucket", "drops",
		"--access-key", "AKIA_SECRET_ACCESS_KEY",
		"--secret-key", "TOP_SECRET_VALUE_99999",
		"--default",
	)
	if code != 0 || !strings.Contains(out, "team_r2") {
		t.Fatalf("storage add s3: code=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(out, "TOP_SECRET_VALUE_99999") || strings.Contains(out, "AKIA_SECRET_ACCESS_KEY") {
		t.Fatalf("storage add leaked credentials in stdout: %q", out)
	}

	// 2. Inside an agent session: add & remove MUST be blocked (`agent_session`).
	if _, errOut, code := runActumInDir(t, workDir, agentEnv, "storage", "remove", "team_r2"); code != 1 || !strings.Contains(errOut, "agent_session") {
		t.Fatalf("storage remove inside agent: code=%d err=%q", code, errOut)
	}
	if _, errOut, code := runActumInDir(t, workDir, agentEnv, "storage", "add", "github", "--repo", "alice/drops"); code != 1 || !strings.Contains(errOut, "agent_session") {
		t.Fatalf("storage add inside agent: code=%d err=%q", code, errOut)
	}

	// 3. Read-only `actum storage list` inside agent session succeeds and redacts all credentials!
	listOut, listErr, listCode := runActumInDir(t, workDir, agentEnv, "storage", "list")
	if listCode != 0 || !strings.Contains(listOut, "team_r2") {
		t.Fatalf("storage list inside agent: code=%d out=%q err=%q", listCode, listOut, listErr)
	}
	if strings.Contains(listOut, "TOP_SECRET_VALUE_99999") || strings.Contains(listOut, "AKIA_SECRET_ACCESS_KEY") {
		t.Fatalf("storage list leaked credentials: %q", listOut)
	}
}
