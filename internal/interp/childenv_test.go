package interp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// A child process gets no secret it was not handed: not a declared one, a webhook token, ACTUM_TOKEN or the
// LLM key (design 5.6).
func TestRunChildGetsNoSecrets(t *testing.T) {
	for _, n := range []string{"STRIPE_KEY", "FORM_TOKEN", "ACTUM_TOKEN", "ANTHROPIC_API_KEY", "TOK"} {
		t.Setenv(n, "value-of-"+n)
	}
	t.Setenv("PLAIN_VAR", "kept")
	if runtime.GOOS == "windows" {
		t.Setenv("Mixed_Case_Key", "value-of-mixed")
	}
	bare := `RUN(` + strconv.Quote(filepath.ToSlash(os.Args[0])) + `, ["-test.run=^TestLocalHelper$"])`
	rt, _ := folder(t, `secret STRIPE_KEY
secret FORM_TOKEN
secret TOK
secret MIXED_CASE_KEY
webhook "/form" { token = FORM_TOKEN, action = t }
`+one(`[`+bare+`.env({ACTUM_HELPER: "env"}), `+bare+`.env({ACTUM_HELPER: "env", STRIPE_KEY: TOK})]`), nil)
	rt.Log = io.Discard
	got := call(t, rt, "t", "")
	if want := `["set: PLAIN_VAR","set: STRIPE_KEY PLAIN_VAR"]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// with no env(...) at all
	rt, _ = folder(t, "secret STRIPE_KEY\n"+one(bare), nil)
	t.Setenv("ACTUM_HELPER", "env")
	v, err := rt.Call(context.Background(), "t", nil)
	if s, _ := v.(string); err != nil || strings.Contains(s, "STRIPE_KEY") || strings.Contains(s, "ACTUM_TOKEN") {
		t.Errorf("bare RUN: %v %v", v, err)
	}
}
