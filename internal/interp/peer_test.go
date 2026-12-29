package interp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/peers"
)

const doorKey = "Zm9yLWRhbmEtb25seS1ub3QtaW4tYW55LWZpbGU_123"

// realAsk sends ASK through the real host.
type realAsk struct{ host.Host }

func (realAsk) Getenv(string) (string, bool) { return "", false }

func (realAsk) Ask(ctx context.Context, q host.AskRequest) (any, error) {
	return (&host.Real{}).Ask(ctx, q)
}

// door is another hub's door, stored as the peer "dana" in a hub folder of its own.
type door struct {
	mu      sync.Mutex
	seen    []string // "path|authorization|body"
	status  int      // of the message, when not 200
	after   string   // Retry-After
	reply   string   // the result
	cardURL string   // "" is the door itself
}

func newDoor(t *testing.T) *door {
	d := &door{reply: `{"message":{"parts":[{"text":"free"}]}}`}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		d.seen = append(d.seen, r.URL.Path+"|"+r.Header.Get("Authorization")+"|"+string(b))
		if at, ok := strings.CutSuffix(r.URL.Path, "/.well-known/agent-card.json"); ok {
			base := d.cardURL
			if base == "" {
				base = "http://" + r.Host
			}
			io.WriteString(w, `{"supportedInterfaces":[{"url":"`+base+at+`","protocolBinding":"JSONRPC","protocolVersion":"1.0"}]}`)
			return
		}
		if d.status != 0 {
			w.Header().Set("Retry-After", d.after)
			w.WriteHeader(d.status)
			io.WriteString(w, "no, "+doorKey)
			return
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":"1","result":`+d.reply+`}`)
	}))
	t.Cleanup(s.Close)
	dir := t.TempDir()
	t.Setenv("OSTIO_HUB_DIR", dir)
	if err := peers.Put(dir, peers.Reach{Name: "dana", URL: s.URL, Key: doorKey}); err != nil {
		t.Fatal(err)
	}
	return d
}

const peerSrc = `script "text" { do { ASK("dana/planner/ask_calendar", "Is Tuesday free?") } }
script "data" { do { ASK("dana/planner/ask_calendar", {day: "tue", n: 2}) } }
script "list" { do { ASK("dana/planner/ask_calendar", [1]) } }
script "built" { input { who: str }, do { ASK(input.who, "q") } }
script "allowed" { input { who: str }, allow { peer = ["dana", "nobody"] }, do { ASK(input.who, "q") } }
`

func TestAskPeer(t *testing.T) {
	d := newDoor(t)
	rt := newRT(t, peerSrc, realAsk{})
	if got := call(t, rt, "text", ""); got != `"free"` {
		t.Fatal(got)
	}
	const at = "/agents/planner/ask_calendar"
	if len(d.seen) != 2 || d.seen[0] != at+"/.well-known/agent-card.json|Bearer "+doorKey+"|" || !strings.HasPrefix(d.seen[1], at+"|Bearer "+doorKey+"|") {
		t.Fatal(d.seen)
	}
	if !strings.Contains(d.seen[1], `"parts":[{"text":"Is Tuesday free?"}]`) || !strings.Contains(d.seen[1], `"returnImmediately":true`) {
		t.Error(d.seen[1])
	}
	call(t, rt, "data", "")
	if last := d.seen[len(d.seen)-1]; !strings.Contains(last, `"parts":[{"data":{"day":"tue","n":2}}]`) {
		t.Error(last)
	}
	if got := call(t, rt, "list", ""); got != "!type_error" {
		t.Error(got)
	}
	if got := call(t, rt, "allowed", `{"who":"dana/planner/ask_calendar"}`); got != `"free"` {
		t.Error(got)
	}
	d.reply = `{"message":{"parts":[{"text":"your key is ` + doorKey + `"},{"data":{"` + doorKey + `":["` + doorKey + `"]}}]}}`
	if got := call(t, rt, "text", ""); got != `"your key is ***"` {
		t.Error(got)
	}
}

func TestAskPeerRefused(t *testing.T) {
	d := newDoor(t)
	rt := newRT(t, peerSrc, realAsk{})
	for status, fix := range map[int]string{401: "ostio hub", 403: "ostio hub", 404: "ostio hub", 429: "wait 120 seconds and try again"} {
		d.status, d.after = status, "120"
		_, err := rt.Call(context.Background(), "text", nil)
		if err == nil || err.Code != "peer_refused" || !strings.Contains(err.Fix, fix) || !strings.HasPrefix(err.Message, "dana ") {
			t.Errorf("%d: %+v", status, err)
		}
	}
	d.status = 500 // the door's own words, in which it repeats the key
	if _, err := rt.Call(context.Background(), "text", nil); err == nil || strings.Contains(err.Message, doorKey) || !strings.Contains(err.Message, "***") {
		t.Errorf("500: %+v", err)
	}
	d.status, d.after = 429, "Thu, 24 Dec 2026 10:00:00 GMT"
	if _, err := rt.Call(context.Background(), "text", nil); err == nil || strings.Contains(err.Fix, "2026") {
		t.Errorf("date: %+v", err)
	}
	d.status = 500
	if _, err := rt.Call(context.Background(), "text", nil); err == nil || err.Code != "a2a_error" {
		t.Errorf("500: %+v", err)
	}
}

func TestAskPeerCardElsewhere(t *testing.T) {
	d := newDoor(t)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the other port was called") }))
	defer other.Close()
	rt := newRT(t, peerSrc, realAsk{})
	for _, u := range []string{"https://evil.example", other.URL} {
		d.cardURL, d.seen = u, nil
		_, err := rt.Call(context.Background(), "text", nil)
		if err == nil || err.Code != "a2a_error" || !strings.Contains(err.Message, "another address") || len(d.seen) != 1 {
			t.Errorf("%s: %+v, %v", u, err, d.seen)
		}
	}
}

func TestAskPeerTargets(t *testing.T) {
	d := newDoor(t)
	rt := newRT(t, peerSrc+`script "auth" { do { ASK("dana/planner/ask_calendar", "q").auth(basic("u", "p")) } }`, realAsk{})
	fails := func(name, args, code, fix string) {
		t.Helper()
		if _, err := rt.Call(context.Background(), name, obj(t, args)); err == nil || err.Code != code || !strings.HasPrefix(err.Fix, fix) {
			t.Errorf("%s %s: %+v", name, args, err)
		}
	}
	fails("built", `{"who":"dana/planner/ask_calendar"}`, "permission_denied", `add: allow { peer = ["dana"] }`)
	fails("allowed", `{"who":"dana/x"}`, "validation_error", `write "name/agent/action"`)
	fails("allowed", `{"who":"other/planner/ask_calendar"}`, "permission_denied", `add: allow { peer = ["other"] }`)
	fails("allowed", `{"who":"nobody/planner/ask_calendar"}`, "unknown_peer", "connect to it in the hub: ostio hub")
	fails("auth", `{}`, "validation_error", "remove .auth")
	if len(d.seen) != 0 {
		t.Error("sent", d.seen)
	}
}

func TestHubFolderIsClosed(t *testing.T) {
	root := t.TempDir()
	hub := filepath.Join(root, "myhub") // not named .ostio
	t.Setenv("OSTIO_HUB_DIR", hub)
	src := `script "read" { input { p: str }, allow { read = ["` + filepath.ToSlash(root) + `"] }, do { READ(input.p) } }
script "write" { input { p: str }, allow { write = ["` + filepath.ToSlash(root) + `"] }, do { WRITE(input.p, "x") } }
script "literal" { do { READ("` + filepath.ToSlash(hub) + `/reach.json") } }
`
	rt := newRT(t, src, &host.Real{})
	closed := func(name, p string) {
		t.Helper()
		args := ""
		if p != "" {
			args = `{"p":"` + filepath.ToSlash(p) + `"}`
		}
		if got := call(t, rt, name, args); got != "!permission_denied" {
			t.Errorf("%s %s: %s", name, p, got)
		}
	}
	// before the folder exists
	linkDir(t, root, filepath.Join(root, "above"))
	closed("write", filepath.Join(root, "above", "myhub", "reach.json"))
	closed("write", filepath.Join(hub, "reach.json"))
	closed("write", hub)
	os.MkdirAll(filepath.Join(hub, "tasks"), 0o700)
	os.WriteFile(filepath.Join(hub, "reach.json"), []byte("{}"), 0o600)
	closed("literal", "")
	for _, p := range []string{hub, filepath.Join(hub, "reach.json"), filepath.Join(hub, "new", "x")} {
		closed("read", p)
		closed("write", p)
	}
	if runtime.GOOS == "windows" {
		closed("read", filepath.Join(root, "MYHUB.", "reach.json::$DATA"))
	}
	for name, to := range map[string]string{"link": hub, "inside": filepath.Join(hub, "tasks"), "above": root} {
		link := filepath.Join(root, name)
		if name != "above" {
			linkDir(t, to, link)
		}
		p := filepath.Join(link, "new.json")
		if name == "above" {
			p = filepath.Join(link, "myhub", "reach.json")
		}
		closed("read", p)
		closed("write", p)
	}
	ok := filepath.Join(root, "myhub-notes.txt")
	if got := call(t, rt, "write", `{"p":"`+filepath.ToSlash(ok)+`"}`); got != `"x"` {
		t.Error("a neighbour:", got)
	}
}

func TestHubFolderIsClosedToProto(t *testing.T) {
	rt := newRT(t, `script "g" { do { GRPC("grpcs://h.example:443/p.S/M", {}).proto("hub/x.proto") } }`, nil)
	t.Setenv("OSTIO_HUB_DIR", filepath.Join(rt.Prog.Dir, "hub"))
	if got := call(t, rt, "g", ""); got != "!permission_denied" {
		t.Error(got)
	}
}

// linkDir makes link lead to the folder to: a symbolic link, or a junction where Windows allows no other.
func linkDir(t *testing.T, to, link string) {
	t.Helper()
	if err := os.Symlink(to, link); err != nil {
		if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", link, to).Run() != nil {
			t.Skip("cannot make a link here: ", err)
		}
	}
}

// A folder with a hub.lock is a hub's, also when this process was not told of it (OSTIO_HUB_DIR points elsewhere).
func TestAnyHubFolderIsClosed(t *testing.T) {
	root := t.TempDir()
	hub := filepath.Join(root, "otherhub")
	t.Setenv("OSTIO_HUB_DIR", filepath.Join(root, "mine"))
	os.MkdirAll(filepath.Join(hub, "tasks"), 0o700)
	for _, f := range []string{"hub.lock", "control.json"} {
		os.WriteFile(filepath.Join(hub, f), []byte("{}"), 0o600)
	}
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("n"), 0o600)
	src := `script "read" { input { p: str }, allow { read = ["` + filepath.ToSlash(root) + `"] }, do { READ(input.p) } }
script "write" { input { p: str }, allow { write = ["` + filepath.ToSlash(root) + `"] }, do { WRITE(input.p, "x") } }
script "literal" { do { READ("` + filepath.ToSlash(hub) + `/control.json") } }
`
	rt := newRT(t, src, &host.Real{})
	closed := func(name, p string) {
		t.Helper()
		args := ""
		if p != "" {
			args = `{"p":"` + filepath.ToSlash(p) + `"}`
		}
		if got := call(t, rt, name, args); got != "!permission_denied" {
			t.Errorf("%s %s: %s", name, p, got)
		}
	}
	closed("literal", "")
	for _, p := range []string{hub, filepath.Join(hub, "control.json"), filepath.Join(hub, "tasks", "new.json")} {
		closed("read", p)
		closed("write", p)
	}
	if runtime.GOOS == "windows" {
		closed("read", filepath.Join(root, "OTHERHUB.", "control.json::$DATA"))
	}
	linkDir(t, filepath.Join(hub, "tasks"), filepath.Join(root, "inside"))
	linkDir(t, hub, filepath.Join(root, "link"))
	closed("read", filepath.Join(root, "link", "control.json"))
	closed("write", filepath.Join(root, "inside", "new.json"))
	if got := call(t, rt, "read", `{"p":"`+filepath.ToSlash(filepath.Join(root, "notes.txt"))+`"}`); got != `"n"` {
		t.Error("a neighbour:", got)
	}
	proto := newRT(t, `script "g" { do { GRPC("grpcs://h.example:443/p.S/M", {}).proto("other/x.proto") } }`, nil)
	os.MkdirAll(filepath.Join(proto.Prog.Dir, "other"), 0o700)
	os.WriteFile(filepath.Join(proto.Prog.Dir, "other", "hub.lock"), nil, 0o600)
	if got := call(t, proto, "g", ""); got != "!permission_denied" {
		t.Error("proto:", got)
	}
}

// A file of this name makes its folder a hub's, so one written by an action would close that folder for good.
func TestWriteRefusesHubLock(t *testing.T) {
	root := t.TempDir()
	t.Setenv("OSTIO_HUB_DIR", filepath.Join(root, "mine"))
	rt := newRT(t, `script "write" { input { p: str }, allow { write = ["`+filepath.ToSlash(root)+`"] }, do { WRITE(input.p, "x") } }
`, &host.Real{})
	names := []string{"hub.lock", "sub/HUB.LOCK"}
	if runtime.GOOS == "windows" {
		names = append(names, "hub.lock. ", "hub.lock::$DATA")
	}
	for _, n := range names {
		p := filepath.ToSlash(root) + "/" + n
		if got := call(t, rt, "write", `{"p":"`+p+`"}`); got != "!permission_denied" {
			t.Error(n, got)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "hub.lock")); err == nil {
		t.Error("hub.lock was written")
	}
}
