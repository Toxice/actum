package hub

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The test program is also the fake agy: it writes down how it was run.
func init() {
	if out := os.Getenv("ACTUM_FAKE_AGY"); out != "" {
		got := append(os.Args[1:], os.Getenv("ANTIGRAVITY_LS_ADDRESS"), os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
		if os.WriteFile(out, []byte(strings.Join(got, "\x00")), 0o600) != nil || os.Getenv("ACTUM_FAKE_AGY_FAIL") != "" {
			os.Stderr.WriteString(os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func TestPushAntigravity(t *testing.T) {
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "agy"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(dst, src)
	if cerr := dst.Close(); err != nil || cerr != nil {
		t.Fatal(err, cerr)
	}
	out := filepath.Join(dir, "got")
	t.Setenv("PATH", dir)
	t.Setenv("ACTUM_FAKE_AGY", out)
	p := Push{Address: "127.0.0.1:5555", Token: "very-secret-token", Conversation: "ab-12"}
	if err := pushAntigravity(context.Background(), p, "[x] hello\nthere"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agentapi", "send-message", "--title=ActumHub", "ab-12", "[x] hello\nthere", p.Address, p.Token}
	if string(got) != strings.Join(want, "\x00") {
		t.Fatalf("got %q", got)
	}
	if os.Getenv("ANTIGRAVITY_CSRF_TOKEN") == p.Token {
		t.Fatal("the hub's own environment was changed")
	}
	t.Setenv("ACTUM_FAKE_AGY_FAIL", "1")
	err = pushAntigravity(context.Background(), p, "x")
	if err == nil || strings.Contains(err.Error(), p.Token) || strings.Contains(err.Error(), p.Address) {
		t.Fatalf("error %v", err)
	}
}
