package interp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
		{lit("x/users") + `.as(v).then(GET("/i/{v}"))`, "/base/i/x%2Fusers"},
		{lit("a?admin=1") + `.as(v).then(GET("/i/{v}"))`, "/base/i/a%3Fadmin=1"},
		{lit("a#b%c d") + `.as(v).then(GET("/i/{v}"))`, "/base/i/a%23b%25c%20d"},
		{lit("שלום") + `.as(v).then(GET("/i/{v}"))`, "/base/i/%D7%A9%D7%9C%D7%95%D7%9D"},
		{lit("%2e%2e") + `.as(v).then(GET("/i/{v}"))`, "/base/i/%252e%252e"},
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
		if err.Code != "validation_error" || err.Fix != "pass a name or an id without . or .." {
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

// Where a value lands is read from all that stands before it, and {...} is encoded on either side of "+".
func TestURLValuesLandWhereTheyAre(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	for _, c := range []struct{ chain, want string }{
		{lit("/s?k=1") + `.as(p).then("x&admin=1".as(v).then(GET(a, "{p}&q={v}")))`, "/base/s?k=1&q=x%26admin%3D1"},
		{lit(srv.URL+"/s?k=1") + `.as(p).then("x&admin=1".as(v).then(GET("{p}&q={v}")))`, "/s?k=1&q=x%26admin%3D1"},
		{lit(srv.URL+"/v1/") + `.as(p).then("a/b".as(v).then(GET("{p}{v}")))`, "/v1/a%2Fb"},
		{lit(srv.URL) + `.as(b).then("/r/s".as(p).then(GET("{b}{p}")))`, "/r/s"},
		{`"a/b".as(v).then(GET(a, "/i/" + "x" + "/v/{v}"))`, "/base/i/x/v/a%2Fb"},
		{lit(srv.URL+"/") + `.as(b).then("a/b".as(v).then(GET(b + "i/{v}")))`, "/i/a%2Fb"},
		{lit(srv.URL+"/") + `.as(b).then("a/b".as(v).then(GET(b + "{v}")))`, "/a%2Fb"},
		{`"a/b".as(v).then(GET(a, "/s?x=1" + "&q={v}"))`, "/base/s?x=1&q=a%2Fb"},
		{lit("../a") + `.as(v).then(GET(a, "/s?q={v}"))`, "/base/s?q=..%2Fa"},
		{lit("a/..b/c..") + `.as(v).then(GET(a, "/i/{v}"))`, "/base/i/a%2F..b%2Fc.."},
	} {
		call(t, realRT(t, api+web(srv, `allow { net = ["127.0.0.1"] }`, c.chain), nil), "t", "")
		if got := sent(); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: sent %q, want %q", c.chain, got, c.want)
		}
	}
}

// Some servers decode %2F before they route, or drop what follows ";".
func TestURLFolderStepInAValueIsRefused(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	for _, v := range []string{"../users", "a/../b", `..\x`, "a/.", "%2e%2e%2f", "..;p=1", "x/..;p"} {
		rt := realRT(t, api+web(srv, "", lit(v)+`.as(v).then(GET("/i/{v}"))`), nil)
		if _, err := rt.Call(context.Background(), "t", nil); err == nil || err.Code != "validation_error" {
			t.Errorf("%q: %v", v, err)
		}
	}
	rt := realRT(t, api+web(srv, "", `"..".as(v).then(GET("/i/{v};x"))`), nil)
	if err := callErr(t, rt); err.Code != "validation_error" {
		t.Errorf("segment with ;: %+v", err)
	}
	if got := sent(); len(got) != 0 {
		t.Errorf("sent %q", got)
	}
}

// An empty value that leaves a path segment empty would call another address, such as the whole list.
func TestURLEmptySegmentIsRefused(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	for _, chain := range []string{
		`"".as(v).then(DELETE("/items/{v}"))`,
		`"".as(v).then(GET("/items/{v}/notes"))`,
		`"".as(v).then(GET("/items/{v}?x=1"))`,
		`"".as(v).then(GET("/items/{v}#f"))`,
		`"".as(v).then(GET("/items/{v}{v}"))`,
		`"".as(v).then(GET(a, "/items/{v}"))`,
		`"".as(v).then(GET(a, "/items/" + "{v}"))`,
		`"".as(v).then(GET("/{v}"))`,
		`"".as(v).then(GET("` + srv.URL + `/items/{v}"))`,
		`"".as(v).then(DELETE("/items/{v};x=1"))`,
		`"".as(v).then(HEAD("/items/{v}"))`,
		`"".as(v).then(OPTIONS("/items/{v}"))`,
		`"".as(v).then(POST("/items/{v}", {}))`,
		`"".as(v).then(PUT("/items/{v}", {}))`,
		`"".as(v).then(PATCH("/items/{v}", {}))`,
	} {
		err := callErr(t, realRT(t, api+web(srv, `allow { net = ["127.0.0.1"] }`, chain), nil))
		if err.Code != "validation_error" || !strings.Contains(err.Message, "is empty") || !strings.Contains(err.Message, "/") ||
			strings.Contains(err.Message, "?x=1") || err.Fix != "pass a value that is not empty" {
			t.Errorf("%s: %+v", chain, err)
		}
	}
	if got := sent(); len(got) != 0 {
		t.Errorf("sent %q", got)
	}
}

// A password written in the url stays out of the message.
func TestURLEmptySegmentMessageHidesUserinfo(t *testing.T) {
	err := callErr(t, realRT(t, web(jsonServer(t), "", `"".as(v).then(GET("http://user:PASS@127.0.0.1:1/items/{v}"))`), nil))
	if err.Code != "validation_error" || !strings.Contains(err.Message, `"/items/"`) || strings.Contains(err.Message, "PASS") || strings.Contains(err.Message, "user") {
		t.Errorf("%+v", err)
	}
}

// null would be sent as the word "null", an address nobody meant.
func TestURLNullInThePathIsRefused(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	refused := func(src string) {
		t.Helper()
		_, err := realRT(t, api+src, nil).Call(context.Background(), "t", nil)
		if err == nil || err.Code != "validation_error" || !strings.Contains(err.Message, "url path is null") || err.Fix != "pass a value that is not null" || err.Where == "" {
			t.Errorf("%s: %+v", src, err)
		}
	}
	for _, chain := range []string{
		`then(null).as(v).then(GET("/items/{v}"))`,
		`then(null).as(v).then(DELETE("/items/{v}"))`,
		`then(null).as(v).then(GET("/items/x{v}"))`,
		`then(null).as(v).then(GET(a, "/items/{v}"))`,
		`then(null).as(v).then(GET("` + srv.URL + `/items/{v}"))`,
		`then(null).as(v).then(GET(a, "/items/" + "{v}"))`,
		`then({id: null}).as(r).then(GET("/items/{r.id}"))`,
		`"w".as(w).then(null.as(v).then(GET("/a/{w}/{v}/{w}")))`,
	} {
		refused(web(srv, `allow { net = ["127.0.0.1"] }`, chain))
	}
	refused("action \"t\" { description = \"d\", input { id: str? \"i\" }, output = any, do { DELETE(\"/items/{input.id}\") } }\n")
	if got := sent(); len(got) != 0 {
		t.Errorf("sent %q", got)
	}
}

// null outside the path, and values that only look like it, are sent as before.
func TestURLNullElsewhereIsSent(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	for _, c := range []struct{ chain, want string }{
		{`"null".as(v).then(GET("/items/{v}"))`, "/base/items/null"},
		{`then(false).as(v).then(GET("/items/{v}"))`, "/base/items/false"},
		{`then(0).as(v).then(GET("/items/{v}"))`, "/base/items/0"},
		{`then(null).as(v).then(GET("/items?q={v}"))`, "/base/items?q=null"},
		{`then(null).as(v).then(GET("/items#{v}"))`, "/base/items"},
		{lit(srv.URL+"/r") + `.as(b).then(null.as(v).then(GET("{v}{b}")))`, ""},
	} {
		rt := realRT(t, api+web(srv, `allow { net = ["127.0.0.1"] }`, c.chain), nil)
		if c.want == "" { // at the start of a url: goes in as it is, and is no url
			if err := callErr(t, rt); strings.Contains(err.Message, "is null") {
				t.Errorf("%s: %+v", c.chain, err)
			}
			continue
		}
		call(t, rt, "t", "")
		if got := sent(); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: sent %q, want %q", c.chain, got, c.want)
		}
	}
	// in the host: as before
	err := callErr(t, realRT(t, web(srv, "", `then(null).as(v).then(GET("http://{v}.invalid:x/i"))`), nil))
	if strings.Contains(err.Message, "is null") {
		t.Errorf("host: %+v", err)
	}
}

// Only a segment that a value left empty is refused.
func TestURLEmptyValueElsewhereIsSent(t *testing.T) {
	srv, sent := uriServer(t)
	api := fmt.Sprintf("api \"a\" { base = \"%s/base\" }\n", srv.URL)
	for _, c := range []struct{ chain, want string }{
		{`"".as(v).then(GET("/items{v}"))`, "/base/items"},
		{`"".as(v).then(GET("/items/x{v}"))`, "/base/items/x"},
		{`"".as(v).then(GET("/items?q={v}"))`, "/base/items?q="},
		{`"".as(v).then(GET("/items/?q={v}"))`, "/base/items/?q="},
		{`"".as(v).then(GET("/items#{v}"))`, "/base/items"},
		{`"1".as(v).then(GET("/items//{v}/"))`, "/base/items//1/"},
		{`"1".as(v).then(GET("/items/;{v}"))`, "/base/items/;1"},
		{`"".as(v).then(GET("/items/;x={v}"))`, "/base/items/;x="},
		{`"".as(v).then(GET(a, "/files/" + v))`, "/base/files/"},
		{lit(srv.URL+"/r") + `.as(b).then("".as(v).then(GET("{v}{b}")))`, "/r"},
	} {
		call(t, realRT(t, api+web(srv, `allow { net = ["127.0.0.1"] }`, c.chain), nil), "t", "")
		if got := sent(); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: sent %q, want %q", c.chain, got, c.want)
		}
	}
}

// Every way a url writes a secret is hidden.
func TestHideURLForms(t *testing.T) {
	const secret = "a b/c+d?é"
	for _, s := range []string{url.PathEscape(secret), url.QueryEscape(secret), "a%20b/c+d?%C3%A9", url.Values{"k": {secret}}.Encode()} {
		if got := Hide("x="+s+" end", []string{secret}); strings.Contains(got, "%") || !strings.Contains(got, "***") {
			t.Errorf("%q: %q", s, got)
		}
	}
}
