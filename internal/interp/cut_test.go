package interp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
)

// No text is cut before it is scrubbed: a cut through a secret leaves a part nothing can match.
func TestNoSecretPartSurvivesACut(t *testing.T) {
	const secret = "sk-made-up-abcdefghijklmnopqrstuvwxyz"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/messages" {
			w.WriteHeader(400)
			io.WriteString(w, strings.Repeat("y", 290)+secret)
			return
		}
		io.WriteString(w, "Authorization: "+r.Header.Get("Authorization"))
	}))
	defer ts.Close()
	for name, src := range map[string]string{
		"output type": "secret API_TOKEN\naction \"t\" {\n description = \"d\"\n output = int\n do { GET(\"" + ts.URL + "/echo\").auth(API_TOKEN) }\n}\n",
		"check(T)":    "secret API_TOKEN\n" + one(`GET("`+ts.URL+`/echo").auth(API_TOKEN).check(int)`),
		"LLM reply":   one(`LLM("hi")`),
	} {
		t.Setenv("OSTIO_ANTHROPIC_URL", ts.URL)
		rt := realRT(t, src, map[string]string{"API_TOKEN": secret, "ANTHROPIC_API_KEY": secret})
		_, err := rt.Call(context.Background(), "t", nil)
		if err == nil || strings.Contains(err.Message, "sk-made") || len(err.Message) > 2500 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An MCP server's error text is scrubbed whole and then kept short.
func TestLongMCPErrorIsShortened(t *testing.T) {
	h := &longMCP{fakeHost: fakeHost{}}
	rt := newRT(t, "mcp \"m\" { stdio = \"x\" }\n"+one(`TOOL("m/x", {})`), h)
	_, err := rt.Call(context.Background(), "t", nil)
	if err == nil || err.Code != "mcp_error" || len(err.Message) > 2500 {
		t.Errorf("got %d bytes, %v", len(err.Message), err.Code)
	}
}

type longMCP struct{ fakeHost }

func (*longMCP) MCP(context.Context, string, string, any) (any, error) {
	return nil, errs.New("mcp_error", strings.Repeat("z", 100_000), "f")
}

var _ host.Host = (*longMCP)(nil)
