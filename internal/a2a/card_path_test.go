package a2a

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

// A card under the URL's path is asked for with the credentials; the host's root is the fallback, without them.
func TestFetchCardUnderAPath(t *testing.T) {
	const card = `{"name":"p","supportedInterfaces":[{"url":"http://x/a","protocolBinding":"JSONRPC"}]}`
	for name, c := range map[string]struct {
		path  string
		under int // status of the card under the path
		body  string
		want  []string
	}{
		"found":      {"/a/b", 200, card, []string{"/a/b" + cardPath + " Bearer k"}},
		"404":        {"/a/b", 404, "", []string{"/a/b" + cardPath + " Bearer k", cardPath + " "}},
		"401":        {"/a2a", 401, "", []string{"/a2a" + cardPath + " Bearer k", cardPath + " "}},
		"not a card": {"/a2a", 200, "<html>", []string{"/a2a" + cardPath + " Bearer k", cardPath + " "}},
		"empty":      {"/a2a", 200, "{}", []string{"/a2a" + cardPath + " Bearer k", cardPath + " "}},
		"no path":    {"", 200, card, []string{cardPath + " "}},
		"only slash": {"/", 200, card, []string{cardPath + " "}},
	} {
		var seen []string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.URL.Path+" "+r.Header.Get("Authorization"))
			if r.URL.Path != cardPath {
				w.WriteHeader(c.under)
				io.WriteString(w, c.body)
				return
			}
			io.WriteString(w, card)
		}))
		got, err := FetchCard(context.Background(), noRedirect, s.URL+c.path, "Bearer k")
		s.Close()
		if err != nil || got.Name != "p" || !slices.Equal(seen, c.want) {
			t.Errorf("%s: %v, asked %v", name, err, seen)
		}
	}
}

func TestFetchCardNetworkFailureIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer s.Close()
	// a POST-less GET may be sent twice by net/http on a reused connection, so this client keeps none
	do := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	if _, err := FetchCard(context.Background(), do, s.URL+"/a2a", ""); err == nil || calls.Load() != 1 {
		t.Errorf("err %v, %d calls", err, calls.Load())
	}
}
