package mcpserve

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
)

const nastySecret = `zz9&<>"\9qq`

// nastyProg echoes the secret through one and two .text(), so it is JSON-escaped up to three times in all.
const nastyProg = `server "s" {
  description = "S"
  codemode = true
}

secret API_TOKEN
secret HOOK_TOKEN

action "once" {
  description = "Text of an answer."
  input { q: str = "x" "Q" }
  output = str
  do { GET("https://api.test/x").text() }
}

action "twice" {
  description = "Text of text."
  input { q: str = "x" "Q" }
  output = str
  do { GET("https://api.test/x").text().then({a: _}).text() }
}
`

type nastyHost struct{ host.Host }

func (nastyHost) Getenv(n string) (string, bool) {
	return nastySecret, n == "API_TOKEN" || n == "HOOK_TOKEN"
}
func (nastyHost) HTTP(context.Context, host.HTTPRequest) (*host.HTTPResponse, error) {
	b, _ := json.Marshal(map[string]string{"tok": nastySecret})
	return &host.HTTPResponse{Status: 200, Body: b, ContentType: "application/json"}, nil
}

func TestEscapedSecretStaysHidden(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.act")
	if err := os.WriteFile(path, []byte(nastyProg), 0o644); err != nil {
		t.Fatal(err)
	}
	p, errList := program.Load(path)
	if len(errList) > 0 {
		t.Fatal(errList[0])
	}
	cs := connect(t, interp.New(p, nastyHost{}))
	check := func(what string, v any) {
		b, _ := json.Marshal(v)
		if s := string(b); strings.Contains(s, "zz9") || strings.Contains(s, "9qq") || !strings.Contains(s, "***") {
			t.Errorf("%s: %s", what, s)
		}
	}
	for _, name := range []string{"once", "twice"} {
		check(name, callTool(t, cs, name, map[string]any{}))
		check("Code Mode "+name, callScript(t, cs, name+"()"))
		check("Code Mode "+name+" as text", callScript(t, cs, name+"().then({b: _}).text()"))
	}
}
