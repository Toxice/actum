package errs

import (
	"encoding/json"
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
