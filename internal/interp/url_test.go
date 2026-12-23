package interp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// uriServer answers every request with 200 and keeps the address line it was sent.
func uriServer(t *testing.T) (*httptest.Server, func() []string) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.RequestURI)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := got
		got = nil
		return out
	}
}

// lit writes v as an Actum string literal.
func lit(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "{", `\{`).Replace(v) + `"`
}

func TestURLValuesStayOnePiece(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	host := strings.TrimPrefix(srv.URL, "http://")
	for _, c := range []struct{ chain, want string }{
		{lit("../users") + `.as(v).then(GET("/i/{v}"))`, "/base/i/..%2Fusers"},
		{lit("a?admin=1") + `.as(v).then(GET("/i/{v}"))`, "/base/i/a%3Fadmin=1"},
		{lit("a#b%c d") + `.as(v).then(GET("/i/{v}"))`, "/base/i/a%23b%25c%20d"},
		{lit("שלום") + `.as(v).then(GET("/i/{v}"))`, "/base/i/%D7%A9%D7%9C%D7%95%D7%9D"},
		{lit("%2e%2e") + `.as(v).then(GET("/i/{v}"))`, "/base/i/%252e%252e"},
		{lit("") + `.as(v).then(GET("/i/{v}"))`, "/base/i/"},
		{lit("...") + `.as(v).then(GET("/i/{v}"))`, "/base/i/..."},
		{`then(7).as(v).then(GET("/i/{v}"))`, "/base/i/7"},
		{lit("/evil.com") + `.as(v).then(GET("/{v}"))`, "/base/%2Fevil.com"},
		{lit("a b&c=d/#") + `.as(v).then(GET("/s?q={v}&n=1"))`, "/base/s?q=a+b%26c%3Dd%2F%23&n=1"},
		{lit("..") + `.as(v).then(GET("/s?q={v}"))`, "/base/s?q=.."},
		// named form, and a text that starts with a value
		{lit("x/y") + `.as(v).then(GET(a, "/i/{v}"))`, "/base/i/x%2Fy"},
		{lit("/i/j") + `.as(v).then(GET(a, "{v}"))`, "/base/i/j"},
		{lit("/i/j") + `.as(v).then("k/l".as(w).then(GET(a, "{v}/{w}")))`, "/base/i/j/k%2Fl"},
		// every verb, and map
		{lit("x/y") + `.as(v).then(DELETE("/i/{v}"))`, "/base/i/x%2Fy"},
		{lit("x/y") + `.as(v).then(POST("/i/{v}", {}))`, "/base/i/x%2Fy"},
		// + stays raw; the leftmost text's own values do not
		{lit("p/q") + `.as(v).then(GET(a, "/f/" + v))`, "/base/f/p/q"},
		{lit("p/q") + `.as(v).then(GET(a, "/f/{v}/" + v + "/z"))`, "/base/f/p%2Fq/p/q/z"},
		{lit("..") + `.as(v).then(GET(a, "/f/x/" + v))`, "/base/f/x/.."},
		// full URL: the host part is raw, the rest is not
		{lit("x/y") + `.as(v).then(GET("` + srv.URL + `/i/{v}"))`, "/i/x%2Fy"},
		{lit(host) + `.as(h).then("x/y".as(v).then(GET("http://{h}/i/{v}")))`, "/i/x%2Fy"},
		{lit(srv.URL) + `.as(b).then("x/y".as(v).then(GET("{b}/i/{v}")))`, "/i/x%2Fy"},
		{lit(srv.URL+"/r/s") + `.as(u).then(GET("{u}"))`, "/r/s"},
		// what url would not keep as written must not bring the "/" of a value back
		{lit("x/y") + `.as(v).then(GET("/my docs/é/{v}"))`, "/base/my%20docs/%C3%A9/x%2Fy"},
	} {
		call(t, realRT(t, api+web(srv, `allow { net = ["127.0.0.1"] }`, c.chain), nil), "t", "")
		if got := sent(); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: sent %q, want %q", c.chain, got, c.want)
		}
	}
	got := call(t, realRT(t, api+web(srv, "", `["x/y", "z"].map(GET("/m/{_}")).len()`), nil), "t", "")
	if paths := sent(); got != "2" || !strings.Contains(strings.Join(paths, " "), "/base/m/x%2Fy") {
		t.Errorf("map: %s %q", got, paths)
	}
}

func TestURLDotSegmentIsRefused(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	for _, chain := range []string{
		`"..".as(v).then(GET("/i/{v}/x"))`,
		`".".as(v).then(GET("/i/{v}"))`,
		`".".as(v).then(GET(a, "/i/{v}{v}"))`,
		`".".as(v).then(GET("/i/.{v}"))`,
		`".".as(v).then(GET("/i/%2E{v}"))`,
		`"".as(v).then(GET("/i/%2e{v}?q=1"))`,
		`".".as(v).then(GET(a, "/i/{v}" + "."))`,
		`"..".as(v).then(GET("` + srv.URL + `/i/{v}"))`,
	} {
		err := callErr(t, realRT(t, api+web(srv, "", chain), nil))
		if err.Code != "validation_error" || !strings.Contains(err.Fix, "+") {
			t.Errorf("%s: %+v", chain, err)
		}
	}
	if got := sent(); len(got) != 0 {
		t.Errorf("sent %q", got)
	}
}

// An encoded secret is hidden like the secret itself, in a message that quotes the url.
func TestURLEncodedSecretIsScrubbed(t *testing.T) {
	srv := jsonServer(t)
	err := callErr(t, realRT(t, web(srv, "", `GET("$U/echo").auth(KEY).get("auth").as(v).then(GET("http:///{v}"))`), map[string]string{"KEY": "ke/y+value", "PW": pwValue}))
	if err.Code != "validation_error" || strings.Contains(err.Message, "ke%2Fy") || !strings.Contains(err.Message, "***") {
		t.Errorf("%+v", err)
	}
}
