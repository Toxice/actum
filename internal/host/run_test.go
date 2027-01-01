package host

import (
	"context"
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

func TestGetenvFallsBackToDotEnv(t *testing.T) {
	h := NewReal(t.TempDir(), map[string]string{"ONLY_IN_DOTENV": "v"})
	if v, ok := h.Getenv("ONLY_IN_DOTENV"); !ok || v != "v" {
		t.Error("Getenv must fall back to .env")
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
