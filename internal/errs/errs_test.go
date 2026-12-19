package errs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPosString(t *testing.T) {
	if got := (Pos{File: "notes.act", Line: 12, Col: 15}).String(); got != "notes.act:12:15" {
		t.Fatalf("got %q", got)
	}
}

func TestAt(t *testing.T) {
	e := At(Pos{File: "a.act", Line: 1, Col: 2}, "parse_error", "bad", "fix it")
	if e.Where != "a.act:1:2" || e.Code != "parse_error" || e.Fix != "fix it" {
		t.Fatalf("got %+v", e)
	}
	var _ error = e
}

func TestScrub(t *testing.T) {
	e := New("http_error", "token abc123 rejected", "do not send abc123")
	s := Scrub(e, []string{"abc123", ""})
	if s.Message != "token *** rejected" || s.Fix != "do not send ***" {
		t.Fatalf("got %+v", s)
	}
	if !strings.Contains(e.Message, "abc123") {
		t.Fatal("Scrub must not mutate its input")
	}
	// the longer secret must win over a secret that is its prefix
	s = Scrub(New("x", "abcdef", "f"), []string{"abc", "abcdef"})
	if s.Message != "***" {
		t.Fatalf("got %q", s.Message)
	}
}

func TestErrorJSON(t *testing.T) {
	b, err := json.Marshal(New("c", "m", "f"))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"code":"c","message":"m","fix":"f","where":"","retryable":false}`
	if string(b) != want {
		t.Fatalf("got %s", b)
	}
}
