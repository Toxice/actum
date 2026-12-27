package actum_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func freePortPair(t *testing.T, avoid ...int) int {
	t.Helper()
	tooClose := func(p int) bool {
		for _, a := range avoid {
			if p >= a-1 && p <= a+1 {
				return true
			}
		}
		return false
	}
	for range 100 {
		l1, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := l1.Addr().(*net.TCPAddr).Port
		if port < 1024 || port >= 65534 || tooClose(port) {
			l1.Close()
			continue
		}
		l2, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port+1))
		if err != nil {
			l1.Close()
			continue
		}
		l2.Close()
		l1.Close()
		return port
	}
	t.Fatal("could not find a free consecutive port pair")
	return 0
}

type lineWatcher struct {
	mu    sync.Mutex
	lines []string
	ch    chan string
}

func startCmdLines(t *testing.T, env []string, dir string, args ...string) (*exec.Cmd, io.WriteCloser, *lineWatcher) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = cleanEnv(env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := &lineWatcher{ch: make(chan string, 128)}
	pump := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			line := sc.Text()
			w.mu.Lock()
			w.lines = append(w.lines, line)
			w.mu.Unlock()
			select {
			case w.ch <- line:
			default:
			}
		}
	}
	go pump(stdout)
	go pump(stderr)
	t.Cleanup(func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	return cmd, stdin, w
}

func (w *lineWatcher) waitMatch(t *testing.T, re *regexp.Regexp, timeout time.Duration) string {
	t.Helper()
	deadline := time.After(timeout)
	for {
		w.mu.Lock()
		for _, l := range w.lines {
			if m := re.FindString(l); m != "" {
				w.mu.Unlock()
				return m
			}
		}
		w.mu.Unlock()
		select {
		case l := <-w.ch:
			if m := re.FindString(l); m != "" {
				return m
			}
		case <-deadline:
			w.mu.Lock()
			all := strings.Join(w.lines, "\n")
			w.mu.Unlock()
			t.Fatalf("timed out waiting for %s; output:\n%s", re.String(), all)
		}
	}
}

func TestActumfileEndToEndOverBlindRelay(t *testing.T) {
	// 1. Start a real compiled `actum relay` process on an ephemeral loopback port.
	_, _, relayW := startCmdLines(t, nil, t.TempDir(), "relay", "--listen", "127.0.0.1:0")
	relayURL := relayW.waitMatch(t, regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`), 10*time.Second)

	// 2. Create Alice's and Bob's separate repo clones pointing to the same blind relay.
	repoAct := `server "repo" {
  description = "Shared repo search tool"
  a2a {
    actions = [search]
    version = "1.0.0"
  }
}

action "search" {
  description = "Searches the repo."
  input { text: str "Query" }
  output = str
  do { "found:{input.text}" }
}
`
	callerAct := `action "ask_alice" {
  description = "Asks Alice over the blind relay."
  input { q: str "Query" }
  output = str
  allow { peer = ["alice"] }
  do { ASK("alice/repo/search", input.q) }
}
`
	afSrc := fmt.Sprintf(`actumfile 1
project "payments-api" { description = "Payments backend" }
transport { relay = %q }
load { files = ["./tools/repo.act"] }
slot "backend" {}
role "teammate" {
  allow = ["repo/search"]
  sessions = ["backend"]
  per_hour = 120
}
`, relayURL)

	setupRepo := func(withCaller bool) (repoDir, hubDir string) {
		repoDir = t.TempDir()
		hubDir = filepath.Join(t.TempDir(), "hub")
		if err := os.MkdirAll(filepath.Join(repoDir, "tools"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "Actumfile"), []byte(afSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "tools", "repo.act"), []byte(repoAct), 0o644); err != nil {
			t.Fatal(err)
		}
		if withCaller {
			if err := os.WriteFile(filepath.Join(repoDir, "tools", "caller.act"), []byte(callerAct), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return repoDir, hubDir
	}

	aliceRepo, aliceHub := setupRepo(false)
	bobRepo, bobHub := setupRepo(true)
	aliceEnv := []string{"ACTUM_HUB_DIR=" + aliceHub}
	bobEnv := []string{"ACTUM_HUB_DIR=" + bobHub}

	// 3. Approve both repos via `actum approve`.
	approveRepo := func(repoDir string, env []string) {
		cmd := exec.Command(bin, "approve", "--allow-insecure-local-relay")
		cmd.Dir = repoDir
		cmd.Env = cleanEnv(env...)
		cmd.Stdin = strings.NewReader("y\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("actum approve in %s failed: %v\n%s", repoDir, err, out)
		}
	}
	approveRepo(aliceRepo, aliceEnv)
	approveRepo(bobRepo, bobEnv)

	// 4. Start `actum up` on both Alice and Bob (distinct ports, already approved -> zero prompt).
	alicePort := freePortPair(t)
	bobPort := freePortPair(t, alicePort)
	_, _, aliceUpW := startCmdLines(t, aliceEnv, aliceRepo, "up", "--allow-insecure-local-relay", "--port", fmt.Sprintf("%d", alicePort))
	_, _, bobUpW := startCmdLines(t, bobEnv, bobRepo, "up", "--allow-insecure-local-relay", "--port", fmt.Sprintf("%d", bobPort))
	aliceUpW.waitMatch(t, regexp.MustCompile(`payments-api up\.`), 15*time.Second)
	bobUpW.waitMatch(t, regexp.MustCompile(`payments-api up\.`), 15*time.Second)

	// 5. Mutual pairing ceremony via `actum pair` subprocesses!
	alicePairCmd, aliceIn, alicePairW := startCmdLines(t, aliceEnv, aliceRepo, "pair", "--role", "teammate", "--as", "bob")
	pairCode := alicePairW.waitMatch(t, regexp.MustCompile(`actum-pair://v1/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), 10*time.Second)

	bobPairCmd, bobIn, bobPairW := startCmdLines(t, bobEnv, bobRepo, "pair", pairCode, "--as", "alice", "--role", "teammate")
	checkRe := regexp.MustCompile(`[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}`)
	bobCheck := bobPairW.waitMatch(t, checkRe, 10*time.Second)
	aliceCheck := alicePairW.waitMatch(t, checkRe, 10*time.Second)
	if aliceCheck != bobCheck {
		t.Fatalf("check codes did not match: alice=%q bob=%q", aliceCheck, bobCheck)
	}

	// Both humans confirm "y" out of band.
	_, _ = io.WriteString(bobIn, "y\n")
	_, _ = io.WriteString(aliceIn, "y\n")

	if err := alicePairCmd.Wait(); err != nil {
		t.Fatalf("alice pair failed: %v", err)
	}
	if err := bobPairCmd.Wait(); err != nil {
		t.Fatalf("bob pair failed: %v", err)
	}

	// 6. Verify `actum status` on Alice shows payments-api, connected relay, paired bob, and repo tool.
	stOut, stErr, stCode := actumEnv(t, aliceEnv, "status")
	if stCode != 0 {
		t.Fatalf("actum status failed (%d): %s", stCode, stErr)
	}
	for _, want := range []string{"payments-api", "connected", "bob", "teammate", "repo"} {
		if !strings.Contains(stOut, want) {
			t.Errorf("actum status output missing %q:\n%s", want, stOut)
		}
	}

	// 7. Run `actum run` on Bob invoking ASK("alice/repo/search") directly over the blind E2E relay!
	runCmd := exec.Command(bin, "run", filepath.Join(bobRepo, "tools", "caller.act"), "ask_alice", "q=hello_over_relay")
	runCmd.Dir = bobRepo
	runCmd.Env = cleanEnv(bobEnv...)
	var runOut, runErr bytes.Buffer
	runCmd.Stdout, runCmd.Stderr = &runOut, &runErr
	if err := runCmd.Run(); err != nil {
		t.Fatalf("actum run ASK over blind relay failed: %v\nstdout=%s\nstderr=%s", err, runOut.String(), runErr.String())
	}
	if !strings.Contains(runOut.String(), "found:hello_over_relay") {
		t.Fatalf("ASK output = %q, want found:hello_over_relay", runOut.String())
	}

	// 8. Revoke Bob on Alice via `actum unpair bob`, and confirm Bob's next ASK is refused!
	uOut, uErr, uCode := actumEnv(t, aliceEnv, "unpair", "bob")
	if uCode != 0 || !strings.Contains(uOut, "Unpaired bob") {
		t.Fatalf("actum unpair: code=%d out=%q err=%q", uCode, uOut, uErr)
	}
	runCmd2 := exec.Command(bin, "run", filepath.Join(bobRepo, "tools", "caller.act"), "ask_alice", "q=after_unpair")
	runCmd2.Dir = bobRepo
	runCmd2.Env = cleanEnv(bobEnv...)
	if out2, err := runCmd2.CombinedOutput(); err == nil {
		t.Fatalf("ASK succeeded after unpair! output=%s", out2)
	}
}
