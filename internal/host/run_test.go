package host

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

func code(err error) string {
	if e, ok := err.(*errs.Error); ok {
		return e.Code
	}
	return "other: " + err.Error()
}

func TestRunHugeOutput(t *testing.T) {
	_, err := NewReal(t.TempDir(), nil).Run(context.Background(), RunRequest{
		Cmd: os.Args[0], Args: []string{"-test.run=^TestHelperProcess$"}, Env: map[string]string{"OSTIO_HELPER": "big"},
	})
	if code(err) != "too_large" {
		t.Fatalf("err = %v, want too_large", err)
	}
}

func TestRunDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := NewReal(t.TempDir(), nil).Run(ctx, RunRequest{Cmd: os.Args[0], Args: []string{"-test.run=^TestSleepHelper$"}, Env: map[string]string{"OSTIO_HELPER_SLEEP": "1"}})
	if err != context.DeadlineExceeded {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}

func TestSleepHelper(t *testing.T) {
	if os.Getenv("OSTIO_HELPER_SLEEP") != "" {
		time.Sleep(30 * time.Second)
	}
}

func TestRunOutAndExit(t *testing.T) {
	r, err := NewReal(t.TempDir(), nil).Run(context.Background(), RunRequest{
		Cmd: os.Args[0], Args: []string{"-test.run=^TestSleepHelper$", "-test.v"}, Cwd: t.TempDir(),
	})
	if err != nil || r.Code != 0 || !strings.Contains(string(r.Out), "TestSleepHelper") {
		t.Fatalf("r=%+v err=%v", r, err)
	}
	if _, err := NewReal(t.TempDir(), nil).Run(context.Background(), RunRequest{Cmd: "no-such-program-xyz"}); code(err) != "run_failed" {
		t.Errorf("missing program: %v", err)
	}
}

func TestHTTPHugeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := []byte(strings.Repeat("x", 1<<20))
		for i := 0; i < 50; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	_, err := NewReal(t.TempDir(), nil).HTTP(context.Background(), HTTPRequest{Method: "GET", URL: srv.URL})
	if code(err) != "too_large" {
		t.Fatalf("err = %v, want too_large", err)
	}
}

func TestHTTPNoRedirectFollow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer srv.Close()
	r, err := NewReal(t.TempDir(), nil).HTTP(context.Background(), HTTPRequest{Method: "GET", URL: srv.URL})
	if err != nil || r.Status != 302 || r.Headers["location"] != "/other" {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}

func TestDotEnv(t *testing.T) {
	p := t.TempDir() + "/.env"
	os.WriteFile(p, []byte("\ufeff# comment\r\nA=1\r\nexport B=\"two words\"\nC='x=y'\n\nD = spaced # tail\nbad line\n"), 0o644)
	m, err := LoadDotEnv(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "1", "B": "two words", "C": "x=y", "D": "spaced"}
	if len(m) != len(want) {
		t.Fatalf("got %v", m)
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, want %q", k, m[k], v)
		}
	}
	if m, err := LoadDotEnv(p + "x"); err != nil || len(m) != 0 {
		t.Errorf("missing file should be empty, got %v %v", m, err)
	}
	h := NewReal(t.TempDir(), map[string]string{"ONLY_IN_DOTENV": "v"})
	if v, ok := h.Getenv("ONLY_IN_DOTENV"); !ok || v != "v" {
		t.Error("Getenv must fall back to .env")
	}
}

func TestDotEnvErrorHasFix(t *testing.T) {
	_, err := LoadDotEnv(t.TempDir()) // a folder opens but cannot be read
	var ee *errs.Error
	if !errors.As(err, &ee) || ee.Fix == "" {
		t.Errorf("err = %#v, want *errs.Error with a fix", err)
	}
}

// A program that ends well but leaves a child holding its output has still returned that output.
func TestRunChildHoldsTheOutput(t *testing.T) {
	r := NewReal(t.TempDir(), nil)
	defer time.Sleep(2 * time.Second) // the child outlives the call; let it end before the test binary is removed
	for _, code := range []int{0, 3} {
		res, err := r.Run(context.Background(), RunRequest{Cmd: os.Args[0], Args: []string{"-test.run=^TestHelperProcess$"},
			Env: map[string]string{"OSTIO_HELPER": "orphan", "OSTIO_HELPER_CODE": strconv.Itoa(code)}})
		if err != nil {
			t.Fatalf("exit %d: %v", code, err)
		}
		if res.Code != code || string(res.Out) != "done\n" {
			t.Errorf("exit %d: code %d, out %q", code, res.Code, res.Out)
		}
	}
}
