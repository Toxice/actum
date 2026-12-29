package serve

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/host"
)

const nastySecret = `zz9&<>"\9qq`

// nastyProg echoes the secret through one and two .text(), so it is JSON-escaped up to three times in all.
const nastyProg = `server "s" {
  description = "S"
  codemode = true
  a2a { action = %a, version = "1.0.0", tags = ["x"], examples = ["hi"] }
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
webhook "/once" { token = HOOK_TOKEN, action = once }
webhook "/twice" { token = HOOK_TOKEN, action = twice }
`

type nastyHost struct{ fakeHost }

func (h *nastyHost) HTTP(context.Context, host.HTTPRequest) (*host.HTTPResponse, error) {
	b, _ := json.Marshal(map[string]string{"tok": nastySecret})
	return &host.HTTPResponse{Status: 200, Body: b, ContentType: "application/json"}, nil
}

func TestEscapedSecretStaysHidden(t *testing.T) {
	env := map[string]string{"API_TOKEN": nastySecret, "HOOK_TOKEN": "hook-secret"}
	for _, name := range []string{"once", "twice"} {
		h := &nastyHost{fakeHost{env: env}}
		rt := newRTHost(t, strings.Replace(nastyProg, "%a", name, 1), &h.fakeHost)
		rt.Host = h
		handler, _, e := build(context.Background(), rt, "127.0.0.1:0", t.TempDir())
		if e != nil {
			t.Fatal(e)
		}
		ts := httptest.NewServer(handler)
		defer ts.Close()
		check := func(what, body string) {
			if strings.Contains(body, "zz9") || strings.Contains(body, "9qq") || !strings.Contains(body, "***") {
				t.Errorf("%s %s: %s", what, name, body)
			}
		}
		_, body := do(t, "POST", ts.URL+"/hooks/"+name, "", map[string]string{"Authorization": "Bearer hook-secret"})
		check("webhook", body)
		_, body = post(t, ts.URL+"/a2a", "", send(`[{"text":"go"}]`))
		check("A2A", body)
	}
}
