package ostio_test

import (
	"bufio"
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

func TestOstiofileEndToEndOverBlindRelay(t *testing.T) {
	// 1. Start a real compiled `ostio relay` process on an ephemeral loopback port.
	_, _, relayW := startCmdLines(t, nil, t.TempDir(), "relay", "--listen", "127.0.0.1:0")
	relayURL := relayW.waitMatch(t, regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`), 10*time.Second)

	// 2. Create Alice's and Bob's separate repo clones pointing to the same blind relay.
	afSrc := fmt.Sprintf(`ostiofile 1
project "payments-api" { description = "Payments backend" }
transport { relay = %q }
slot "backend" {}
role "teammate" {
  sessions = ["backend"]
  per_hour = 120
}
`, relayURL)

	setupRepo := func() (repoDir, hubDir string) {
		repoDir = t.TempDir()
		hubDir = filepath.Join(t.TempDir(), "hub")
		if err := os.WriteFile(filepath.Join(repoDir, "Ostiofile"), []byte(afSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		return repoDir, hubDir
	}

	aliceRepo, aliceHub := setupRepo()
	bobRepo, bobHub := setupRepo()
	aliceEnv := []string{"OSTIO_HUB_DIR=" + aliceHub}
	bobEnv := []string{"OSTIO_HUB_DIR=" + bobHub}

	// 3. Approve both repos via `ostio approve`.
	approveRepo := func(repoDir string, env []string) {
		cmd := exec.Command(bin, "approve", "--allow-insecure-local-relay")
		cmd.Dir = repoDir
		cmd.Env = cleanEnv(env...)
		cmd.Stdin = strings.NewReader("y\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ostio approve in %s failed: %v\n%s", repoDir, err, out)
		}
	}
	approveRepo(aliceRepo, aliceEnv)
	approveRepo(bobRepo, bobEnv)

	// 4. Start `ostio up` on both Alice and Bob (distinct ports, already approved -> zero prompt).
	alicePort := freePortPair(t)
	bobPort := freePortPair(t, alicePort)
	_, _, aliceUpW := startCmdLines(t, aliceEnv, aliceRepo, "up", "--allow-insecure-local-relay", "--port", fmt.Sprintf("%d", alicePort))
	_, _, bobUpW := startCmdLines(t, bobEnv, bobRepo, "up", "--allow-insecure-local-relay", "--port", fmt.Sprintf("%d", bobPort))
	aliceUpW.waitMatch(t, regexp.MustCompile(`payments-api up\.`), 15*time.Second)
	bobUpW.waitMatch(t, regexp.MustCompile(`payments-api up\.`), 15*time.Second)

	// 5. Mutual pairing ceremony via `ostio pair` subprocesses!
	alicePairCmd, aliceIn, alicePairW := startCmdLines(t, aliceEnv, aliceRepo, "pair", "--role", "teammate", "--as", "bob")
	pairCode := alicePairW.waitMatch(t, regexp.MustCompile(`ostio-pair://v1/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), 10*time.Second)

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

	// 6. `ostio status` on Alice shows the project, the relay, and bob, who comes online only through sealed
	// requests over the relay.
	status := func() string {
		t.Helper()
		out, errOut, code := ostioEnv(t, aliceEnv, "status")
		if code != 0 {
			t.Fatalf("ostio status failed (%d): %s", code, errOut)
		}
		return out
	}
	online := regexp.MustCompile(`bob +role=teammate +online \(120/hr\)`)
	waitUntil(t, 20*time.Second, "bob to be online", func() bool { return online.MatchString(status()) })
	for _, want := range []string{"payments-api", "connected"} {
		if out := status(); !strings.Contains(out, want) || strings.Contains(out, "Tools:") {
			t.Errorf("ostio status must have %q and no tools:\n%s", want, out)
		}
	}

	// 7. `ostio unpair bob` ends it: Alice's hub knows bob no more.
	uOut, uErr, uCode := ostioEnv(t, aliceEnv, "unpair", "bob")
	if uCode != 0 || !strings.Contains(uOut, "Unpaired bob") {
		t.Fatalf("ostio unpair: code=%d out=%q err=%q", uCode, uOut, uErr)
	}
	if out := status(); strings.Contains(out, "bob") {
		t.Errorf("bob is still there after unpair:\n%s", out)
	}
}
