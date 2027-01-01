package disk

import (
	"errors"
	"os"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
)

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
}

func TestDotEnvErrorHasFix(t *testing.T) {
	_, err := LoadDotEnv(t.TempDir()) // a folder opens but cannot be read
	var ee *errs.Error
	if !errors.As(err, &ee) || ee.Fix == "" {
		t.Errorf("err = %#v, want *errs.Error with a fix", err)
	}
}
