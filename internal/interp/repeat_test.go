package interp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A coded catch wins over the general one, wherever it is written, and a sibling catches nothing from X.
func TestRepeatedCatch(t *testing.T) {
	srv := jsonServer(t)
	for _, c := range []struct{ chain, out, code string }{
		{`then(FAIL("b", "m")).catch(9).catch("a", 1).catch("b", 2)`, "2", ""},
		{`then(FAIL("c", "m")).catch("a", 1).catch(9).catch("b", 2)`, "9", ""},
		{`then(FAIL("c", "m")).catch("a", 1).catch("b", 2)`, "", "c"},
		{`then(FAIL("a", "m")).catch("a", FAIL("z", "m")).catch(9)`, "", "z"},
		{`then(FAIL("a", "m")).catch(9).catch("a", FAIL("b", "m")).catch("b", 1)`, "", "b"},
	} {
		rt := realRT(t, web(srv, "", c.chain), keys)
		if c.code != "" {
			if e := callErr(t, rt); e.Code != c.code {
				t.Errorf("%s: %v", c.chain, e)
			}
		} else if got := call(t, rt, "t", ""); got != c.out {
			t.Errorf("%s: got %s, want %s", c.chain, got, c.out)
		}
	}
}

func TestRetriesEndBeforeAnyCatch(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(500)
	}))
	defer srv.Close()
	out, _, _ := runRetry(t, srv, `GET("$U").catch("x", 1).retry(2).catch("http_error", "h")`)
	if out != `"h"` || hits != 3 {
		t.Errorf("%s after %d requests", out, hits)
	}
}

// A name built at run time cannot be checked, so the run refuses the second one before anything is sent.
func TestHeaderTwiceAtRunTime(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	for _, chain := range []string{
		`then(7).as(n).then(GET("$U").header("X-{n}", "a").header("x-{n}", "b"))`,
		`then(7).as(n).then(GRPC("grpc://127.0.0.1:1/p.S/M", {}).header("x-{n}", "a").header("X-{n}", KEY))`,
	} {
		if e := callErr(t, realRT(t, web(srv, "", chain), keys)); e.Code != "bad_option" || e.Fix == "" {
			t.Errorf("%s: %v", chain, e)
		}
	}
	if hits != 0 {
		t.Errorf("%d requests were sent", hits)
	}
}
