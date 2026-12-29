package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunHidesAnEscapedSecret(t *testing.T) {
	const secret = `zz9&<>"\9qq`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"tok": secret})
	}))
	defer ts.Close()
	file := write(t, `secret API_TOKEN

action "twice" {
  description = "Text of text."
  output = str
  do { GET("`+ts.URL+`/x").text().then({a: _}).text() }
}
`)
	stdout, stderr, code := run(t, []string{"API_TOKEN=" + secret}, "run", file, "twice")
	if out := stdout + stderr; code != 0 || strings.Contains(out, "zz9") || strings.Contains(out, "9qq") || !strings.Contains(out, "***") {
		t.Fatalf("exit %d: %s", code, out)
	}
}
