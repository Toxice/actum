package hub

import (
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
)

// The control handler of these tests answers as if it listened on this port; nothing listens.
const (
	testPort   = 4100
	testHost   = "127.0.0.1:4100"
	testOrigin = "http://127.0.0.1:4100"
)

type controlRig struct {
	*doorRig
	h http.Handler
}

func newControlRig(t *testing.T) *controlRig {
	d := linkRig(t, "Me")
	d.hub.port, d.hub.key = testPort, token()
	return &controlRig{doorRig: d, h: d.hub.control()}
}

// ask sends a request as the app does: with the control key and the right Host. headers replace them, and
// an empty value takes one away.
func (c *controlRig) ask(method, path, body string, headers ...string) reply {
	c.t.Helper()
	q := httptest.NewRequest(method, "http://"+testHost+path, strings.NewReader(body))
	q.Header.Set("X-Ostio-Hub", c.hub.key)
	if body != "" {
		q.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			q.Host = headers[i+1]
		} else if headers[i+1] == "" {
			q.Header.Del(headers[i])
		} else {
			q.Header.Set(headers[i], headers[i+1])
		}
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, q)
	h := w.Header()
	if h.Get("Content-Security-Policy") != "default-src 'self'; frame-ancestors 'none'" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Referrer-Policy") != "no-referrer" || h.Get("Set-Cookie") != "" || h.Get("Access-Control-Allow-Origin") != "" {
		c.t.Error(method, path, h)
	}
	if cache := h.Get("Cache-Control"); cache != "no-store" {
		c.t.Error(method, path, w.Code, "Cache-Control", cache)
	}
	return reply{w.Code, h, w.Body.String()}
}

func (c *controlRig) want(status int, method, path, body string, headers ...string) string {
	c.t.Helper()
	r := c.ask(method, path, body, headers...)
	if r.status != status {
		c.t.Errorf("%s %s %v: %d %s, want %d", method, path, headers, r.status, r.body, status)
	}
	return r.body
}

var changing = [][2]string{
	{"POST", "/api/invites"}, {"POST", "/api/connect"}, {"POST", "/api/requests/x/confirm"}, {"POST", "/api/requests/x/refuse"},
	{"PATCH", "/api/connections/dana"}, {"DELETE", "/api/connections/dana"}, {"DELETE", "/api/reach/dana"},
	{"DELETE", "/api/pending/dana"},
}

func TestControlNeedsAKey(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	reads := [][2]string{{"GET", "/api/state"}, {"GET", "/api/nothing"}, {"GET", "/%61pi/state"}, {"OPTIONS", "/api/state"}}
	for _, r := range append(reads, changing...) {
		c.want(401, r[0], r[1], "{}", "X-Ostio-Hub", "")
		c.want(401, r[0], r[1], "{}", "X-Ostio-Hub", "wrong")
		c.want(401, r[0], r[1], "{}", "X-Ostio-Hub", "", "Cookie", "X-Ostio-Hub="+c.hub.key)
		// the key is looked at before anything else but Host
		c.want(401, r[0], r[1], "{}", "X-Ostio-Hub", "", "Origin", "http://evil.example")
	}
	c.want(401, "GET", "/api/state?X-Ostio-Hub="+c.hub.key, "", "X-Ostio-Hub", "")
	c.want(401, "GET", "/api/state", "", "X-Ostio-Hub", "", "Authorization", "Bearer "+c.hub.key)
	c.want(200, "GET", "/api/state", "")
}

func TestControlHostAndOrigin(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	// no web page is ours, not even one at our own address
	for _, r := range append([][2]string{{"GET", "/api/state"}}, changing...) {
		for _, origin := range []string{"null", "http://evil.example", "http://localhost:4100", testOrigin} {
			c.want(403, r[0], r[1], "{}", "Origin", origin)
		}
		for _, host := range []string{"evil.example", "evil.example:4100", "127.0.0.1", "127.0.0.1:4101", "localhost:4100", "[::1]:4100"} {
			c.want(403, r[0], r[1], "{}", "Host", host)
		}
	}
	c.want(403, "GET", "/", "", "Host", "evil.example")
}

func TestControlNoPageAndBodies(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	for _, path := range []string{"/", "/index.html", "/api/login/trade", "/api/logins", "/api/desk"} {
		c.want(404, "GET", path, "")
	}
	if h := c.ask("GET", "/", "").header; h.Get("Ostio-Hub") != "1" {
		t.Error("a second hub cannot tell what has its port:", h)
	}
	c.want(404, "GET", "/nothing.js", "")
	c.want(404, "GET", "/../control.go", "")
	c.want(404, "GET", "/%2e%2e/control.go", "")
	c.want(404, "GET", "/api/nothing", "")
	c.want(400, "PATCH", "/api/connections/dana", `{"paused":true}`, "Content-Type", "text/plain")
	c.want(400, "PATCH", "/api/connections/dana", `{"paused":true`)
	c.want(400, "PATCH", "/api/connections/dana", `{"paused":true} {}`)
	c.want(400, "PATCH", "/api/connections/dana", `{"x":"`+strings.Repeat("a", 1<<20)+`"}`)
	body := c.want(404, "PATCH", "/api/connections/dana", `{"paused":true}`)
	var got struct{ Error doorError }
	if json.Unmarshal([]byte(body), &got) != nil || got.Error.Code != "not_found" || got.Error.Message == "" || got.Error.Fix == "" {
		t.Error(body)
	}
}

func (c *controlRig) state() State {
	c.t.Helper()
	var s State
	if err := json.Unmarshal([]byte(c.want(200, "GET", "/api/state", "")), &s); err != nil {
		c.t.Fatal(err)
	}
	return s
}

func TestControlWatched(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	if c.hub.watchedNow() {
		t.Error("nothing was asked yet")
	}
	c.state()
	c.clock.add(9 * time.Second)
	if !c.hub.watchedNow() {
		t.Error("open")
	}
	c.clock.add(time.Second)
	if c.hub.watchedNow() {
		t.Error("closed")
	}
}

func TestControlStateWithDamagedFiles(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	if s := c.state(); s.Problems == nil || len(s.Problems) != 0 {
		t.Fatalf("%+v", s.Problems)
	}
	for _, f := range []string{"reach.json", "pending.json"} {
		os.WriteFile(filepath.Join(c.dir, f), []byte("{broken"), 0o600)
	}
	body := c.want(200, "GET", "/api/state", "")
	var s State
	json.Unmarshal([]byte(body), &s)
	if len(s.Problems) != 2 || s.Reach == nil || s.Pending == nil {
		t.Fatal(body)
	}
	for i, f := range []string{"pending.json", "reach.json"} {
		if p := s.Problems[i]; p.Code != "internal_error" || !strings.Contains(p.Message, f) || p.Fix == "" {
			t.Error(p)
		}
	}
}

func TestControlRefusesChangesWhileStopping(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	c.hub.stopping.Store(true)
	for _, r := range changing {
		if body := c.want(503, r[0], r[1], "{}"); !strings.Contains(body, "the hub is stopping") {
			t.Error(r, body)
		}
	}
	c.want(401, "POST", "/api/invites", "{}", "X-Ostio-Hub", "")
	c.state()
}

// freePort is a port that is free, as the one after it. It is a random one rather than the next that the system
// gives out, which another test's server or connection takes a moment later.
func freePort(t *testing.T) int {
	t.Helper()
	for range 200 {
		p := 2000 + 2*rand.IntN(4000)
		a, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			continue
		}
		b, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p+1))
		a.Close()
		if err == nil {
			b.Close()
			return p
		}
	}
	t.Fatal("no two free ports")
	return 0
}

type running struct {
	t      *testing.T
	out    *logBuf
	cancel context.CancelFunc
	err    chan *errs.Error
	dir    string
}

// hubDir points the hub folder at a new temp folder.
func hubDir(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "hub")
	t.Setenv("OSTIO_HUB_DIR", dir)
	return dir
}

// start runs a hub and waits until it serves.
func start(t *testing.T, dir string, o Options) *running {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{t: t, out: &logBuf{}, cancel: cancel, err: make(chan *errs.Error, 1), dir: dir}
	o.Out = r.out
	if o.Port == 0 {
		o.Port = freePort(t)
	}
	go func() { r.err <- Run(ctx, o) }()
	t.Cleanup(r.stop)
	for end := time.Now().Add(10 * time.Second); !strings.Contains(r.out.String(), "Outside:"); time.Sleep(5 * time.Millisecond) {
		select {
		case e := <-r.err:
			r.err <- nil
			t.Fatal(e)
		default:
		}
		if time.Now().After(end) {
			t.Fatal("the hub does not start:", r.out)
		}
	}
	return r
}

func (r *running) stop() {
	r.cancel()
	select {
	case e := <-r.err:
		r.err <- nil
		if e != nil {
			r.t.Error(e)
		}
	case <-time.After(8 * time.Second):
		r.t.Error("the hub does not end within 8 seconds")
	}
}

func (r *running) client() *Client {
	r.t.Helper()
	c, e := Dial(r.dir)
	if e != nil {
		r.t.Fatal(e)
	}
	return c
}

func TestRunPortInUse(t *testing.T) {
	dir := hubDir(t)
	for _, offset := range []int{0, 1} {
		port := freePort(t)
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port+offset))
		if err != nil {
			t.Fatal(err)
		}
		e := Run(context.Background(), Options{Port: port, Out: io.Discard})
		ln.Close()
		if e == nil || e.Code != "port_in_use" || !strings.Contains(e.Message, strconv.Itoa(port+offset)) || !strings.Contains(e.Fix, "--port") {
			t.Error(e)
		}
		if _, err := os.Stat(filepath.Join(dir, "hub.json")); !os.IsNotExist(err) {
			t.Error("something was loaded first")
		}
	}
	// another hub, of another folder, has the port
	r := start(t, dir, Options{})
	port := strings.Fields(strings.Split(r.out.String(), "127.0.0.1:")[1])[0]
	n, _ := strconv.Atoi(port)
	t.Setenv("OSTIO_HUB_DIR", filepath.Join(t.TempDir(), "second"))
	e := Run(context.Background(), Options{Port: n, Out: io.Discard})
	if e == nil || e.Code != "port_in_use" || !strings.Contains(e.Message, "port "+port+" is used by another hub") {
		t.Error(e)
	}
}

func TestListenOnThisComputerOnly(t *testing.T) {
	t.Parallel()
	port := freePort(t)
	a, b, e := listen(port)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	defer b.Close()
	for _, l := range []net.Listener{a, b} {
		if ip := l.Addr().(*net.TCPAddr).IP.String(); ip != "127.0.0.1" {
			t.Error(ip)
		}
	}
}

// The limit on a slow body must not cut a request that is held for longer than it.
func TestServerLimits(t *testing.T) { // not parallel: it changes bodyWait
	old := bodyWait
	bodyWait = 200 * time.Millisecond
	defer func() { bodyWait = old }()
	d := newSide(t, "Alice", "api_work", "bob")
	key := d.connected("bob", 0)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server(d.hub.door())
	go srv.Serve(ln)
	defer srv.Close()
	d.s.URL = "http://" + ln.Addr().String()
	go func() {
		time.Sleep(3 * bodyWait)
		d.tick(d.session)
	}()
	began := time.Now()
	r := d.rpc(key, `{"jsonrpc":"2.0","id":1,"method":"ostio/fetch","params":{"known":"`+digest([]RemoteSession{})+`"}}`)
	if r.status != 200 || !strings.Contains(r.body, "api_work") || time.Since(began) < 2*bodyWait {
		t.Fatal(r, time.Since(began))
	}
	// a body that never comes ends
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "POST /connect HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(conn); err != nil {
		t.Error("the connection is still held:", err)
	}
	if !srv.DisableGeneralOptionsHandler || srv.ReadHeaderTimeout == 0 || srv.IdleTimeout == 0 || srv.MaxHeaderBytes == 0 || srv.ErrorLog == nil {
		t.Error("limits")
	}
}

func TestServerLogHidesPanicText(t *testing.T) {
	t.Parallel()
	var out logBuf
	w := quiet{&out}
	io.WriteString(w, "http: panic serving 127.0.0.1:5: key-s3cr3t\nmore\ngoroutine 7 [running]:\nmain.x()")
	if s := out.String(); strings.Contains(s, "s3cr3t") || strings.Contains(s, "more") || !strings.Contains(s, "goroutine 7") {
		t.Error(s)
	}
}

func TestRunPortRange(t *testing.T) {
	hubDir(t)
	for _, port := range []int{-1, 1, 80, 1023, 65535} {
		e := Run(context.Background(), Options{Port: port, Out: io.Discard})
		if e == nil || e.Code != "validation_error" || !strings.Contains(e.Fix, "1024 to 65534") {
			t.Error(port, e)
		}
	}
}

// A first hub that fails to start, or ends, lets go of the lock: the one that waits takes over.
func TestRunTakesOverAFreedLock(t *testing.T) {
	dir := hubDir(t)
	os.MkdirAll(dir, 0o700)
	lock, err := os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ok, err := disk.TryLock(lock); !ok || err != nil {
		t.Fatal(ok, err)
	}
	freed := make(chan struct{})
	go func() { time.Sleep(300 * time.Millisecond); disk.Unlock(lock); close(freed) }()
	defer func() { <-freed }()
	r := start(t, dir, Options{})
	if strings.Contains(r.out.String(), "already") {
		t.Error(r.out)
	}
}

// The control.json of a crashed hub goes before anything that can fail.
func TestRunRemovesAnOldControlFile(t *testing.T) {
	dir := hubDir(t)
	os.MkdirAll(dir, 0o700)
	control := filepath.Join(dir, "control.json")
	os.WriteFile(control, []byte(`{"port":1,"key":"old"}`), 0o600)
	port := freePort(t)
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if e := Run(context.Background(), Options{Port: port, Out: io.Discard}); e == nil || e.Code != "port_in_use" {
		t.Fatal(e)
	}
	if _, err := os.Stat(control); !os.IsNotExist(err) {
		t.Error("the old control.json is left")
	}
}

// While someone looks, a request we sent is asked about often, not once a minute.
func TestRunWatchedAsksOften(t *testing.T) {
	dir := hubDir(t)
	old := watchedPause
	watchedPause = 20 * time.Millisecond
	t.Cleanup(func() { watchedPause = old }) // after the hub has stopped
	port := freePort(t)
	r := start(t, dir, Options{Port: port})
	c := r.client()
	invite, e := c.Invite("me_in")
	if e != nil {
		t.Fatal(e)
	}
	if e := c.Connect(invite.Link, "me_out", false); e != nil {
		t.Fatal(e)
	}
	time.Sleep(300 * time.Millisecond) // the ask that Connect itself sets off is over
	s, _ := c.State()
	if len(s.Requests) != 1 {
		t.Fatal(s)
	}
	if e := c.Confirm(s.Requests[0].ID, nil, 0, false); e != nil {
		t.Fatal(e)
	}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s, e := c.State()
		if e != nil {
			t.Fatal(e)
		}
		if len(s.Reach) == 1 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("not asked about while someone looks", s.Pending)
		}
	}
}

// The folder of the old version moves over with everything in it, once its hub has stopped.
func TestRunTakesOverTheOldFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("OSTIO_HUB_DIR", "")
	t.Chdir(t.TempDir())
	old := filepath.Join(home, "."+disk.OldName, "hub")
	r := start(t, filepath.Join(home, ".ostio", "hub"), Options{})
	if _, e := r.client().Invite("dana"); e != nil {
		t.Fatal(e)
	}
	key, err := os.ReadFile(filepath.Join(r.dir, "hub_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.stop()
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(r.dir, old); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(old, "hub.lock"), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if free, err := disk.TryLock(lock); !free || err != nil {
		t.Fatal(free, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e := Run(ctx, Options{Port: freePort(t)}); e == nil || e.Code != "already_running" || !strings.Contains(e.Fix, "stop it") {
		t.Fatal("the old hub still runs:", e)
	}
	disk.Unlock(lock)
	lock.Close()
	r = start(t, r.dir, Options{})
	if now, err := os.ReadFile(filepath.Join(r.dir, "hub_key.json")); err != nil || string(now) != string(key) {
		t.Fatal("another key:", err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("the old folder is still there")
	}
}

func TestControlConnections(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	var link struct{ Link string }
	json.Unmarshal([]byte(c.want(200, "POST", "/api/invites", `{"name":"dana"}`)), &link)
	origin, code, _, e := parseLink(link.Link)
	if e != nil || origin != c.hub.address {
		t.Fatal(link, e)
	}
	key := token()
	if _, _, e := filed(c.hub.book, code, "Dana", "http://127.0.0.1:9", hash(key), token()); e != nil {
		t.Fatal(e)
	}
	s := c.state()
	if len(s.Requests) != 1 || s.Requests[0].Name != "dana" || s.Requests[0].SaidName != "Dana" || !s.Requests[0].BackInvite {
		t.Fatalf("%+v", s.Requests)
	}
	id := s.Requests[0].ID
	if body := c.want(400, "POST", "/api/requests/"+id+"/confirm", `{"allowed":["cook/echo"]}`); !strings.Contains(body, "update the Ostio app") {
		t.Error(body)
	}
	c.want(200, "POST", "/api/requests/"+id+"/confirm", `{"per_hour":5}`)
	c.want(400, "PATCH", "/api/connections/dana", `{"per_hour":0}`)
	c.want(200, "PATCH", "/api/connections/dana", `{"paused":true}`)
	s = c.state()
	if len(s.Connections) != 1 || s.Connections[0].Name != "dana" || s.Connections[0].PerHour != 5 || !s.Connections[0].Paused ||
		len(s.Events) != 1 || s.Events[0].Kind != "confirmed" {
		t.Fatalf("%+v %+v", s.Connections, s.Events)
	}

	// nothing secret in the state
	if err := peers.Put(c.dir, peers.Reach{Name: "noa", URL: "http://127.0.0.1:9", Key: "reach-secret"}); err != nil {
		t.Fatal(err)
	}
	if e := c.hub.savePending([]pending{{Name: "yo", Address: "http://127.0.0.1:9", ID: "i", Wait: "wait-secret", Key: "key-secret", State: "waiting"}}); e != nil {
		t.Fatal(e)
	}
	body := c.want(200, "GET", "/api/state", "")
	for _, secret := range []string{"reach-secret", "wait-secret", "key-secret", code, hash(key), c.hub.key, "hash"} {
		if strings.Contains(body, secret) {
			t.Error("the state holds", secret)
		}
	}
	for _, path := range []string{"/api/connections/dana", "/api/pending/yo", "/api/reach/noa"} {
		c.want(200, "DELETE", path, "")
		c.want(404, "DELETE", path, "")
	}
}

// What the desktop app 0.1.0 and 0.2.0 send to confirm a friend still connects them.
func TestOldAppConfirms(t *testing.T) {
	t.Parallel()
	c := newControlRig(t)
	if e := c.hub.talks.Share(Session{ID: "claude:s1", Agent: "Claude Code", Name: "api_work"}); e != nil {
		t.Fatal(e)
	}
	id, _, e := filed(c.hub.book, invited(t, c.hub.book, "dana"), "", "", fingerprint("k"), "")
	if e != nil {
		t.Fatal(e)
	}
	c.want(200, "POST", "/api/requests/"+id+"/confirm", `{"allowed":[],"sessions":["claude:s1"],"per_hour":60,"back":false}`)
	if s := c.state(); len(s.Connections) != 1 || len(s.Sessions) != 1 || len(s.Sessions[0].People) != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestRunLifeAndClient(t *testing.T) {
	dir := hubDir(t)
	t.Chdir(t.TempDir())
	if err := os.WriteFile("here.act", []byte("server \"here\" {"), 0o600); err != nil { // a hub before 0.7 ran it
		t.Fatal(err)
	}
	watched, idle := watchedPause, idlePause
	watchedPause, idlePause = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { watchedPause, idlePause = watched, idle }) // after the hubs have stopped
	if _, e := Dial(dir); e == nil || e.Code != "hub_not_running" {
		t.Fatal(e)
	}
	port := freePort(t)
	r := start(t, dir, Options{Port: port})
	if got, want := r.out.String(), "Hub: http://127.0.0.1:"+strconv.Itoa(port)+"\nOutside: closed.\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	c := r.client()
	s, e := c.State()
	if e != nil {
		t.Fatal(e)
	}
	if s.Door != "http://127.0.0.1:"+strconv.Itoa(port+1) {
		t.Error(s.Door)
	}
	// the client, route by route: connect and confirm, this hub with itself
	invite, e := c.Invite("me_in")
	if e != nil {
		t.Fatal(e)
	}
	if e := c.Connect(invite.Link, "me_out", false); e != nil {
		t.Fatal(e)
	}
	s, _ = c.State()
	if len(s.Requests) != 1 || len(s.Pending) != 1 {
		t.Fatalf("%+v", s)
	}
	if e := c.Confirm(s.Requests[0].ID, nil, 0, false); e != nil {
		t.Fatal(e)
	}
	five := 5
	if e := c.Update("me_in", Change{PerHour: &five}); e != nil {
		t.Error(e)
	}
	for end := time.Now().Add(5 * time.Second); len(s.Reach) == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s, _ = c.State()
	}
	if len(s.Reach) != 1 || s.Connections[0].PerHour != 5 {
		t.Fatalf("%+v", s)
	}
	if e := c.Forget("me_out"); e != nil {
		t.Error(e)
	}
	if e := c.Remove("me_in"); e != nil {
		t.Error(e)
	}
	if e := c.Refuse("nothing"); e == nil || e.Code != "not_found" {
		t.Error(e)
	}
	if e := c.ForgetPending("nothing"); e == nil || e.Code != "not_found" {
		t.Error(e)
	}

	// a second hub says where the first one is
	var out logBuf
	if e := Run(context.Background(), Options{Port: freePort(t), Out: &out}); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(out.String(), "already running.\nHub: http://127.0.0.1:"+strconv.Itoa(port)+"\n") {
		t.Error(out.String())
	}
	if info, err := os.Stat(filepath.Join(dir, "control.json")); err != nil || info.Size() == 0 {
		t.Fatal(err)
	}
	r.stop()
	if _, err := os.Stat(filepath.Join(dir, "control.json")); !os.IsNotExist(err) {
		t.Error("control.json is left")
	}

	// a control.json left by a crash is not believed
	os.WriteFile(filepath.Join(dir, "control.json"), []byte(`{"port":1,"key":"old"}`), 0o600)
	if _, e := Dial(dir); e == nil || e.Code != "hub_not_running" {
		t.Fatal(e)
	}
	if _, e := start(t, dir, Options{}).client().State(); e != nil {
		t.Fatal(e)
	}
}

// Ctrl+C ends the hub while a request hangs; no change is taken from then on, and the next hub takes over.
func TestRunStopsWhileARequestHangs(t *testing.T) {
	dir := hubDir(t)
	r := start(t, dir, Options{})
	c := r.client()
	s, e := c.State()
	if e != nil {
		t.Fatal(e)
	}
	conn, err := net.Dial("tcp", strings.TrimPrefix(s.Door, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "POST /connect HTTP/1.1\r\nHost: x\r\nContent-Type: application/ostio-sealed\r\nContent-Length: 100\r\n\r\n{")
	time.Sleep(50 * time.Millisecond)
	began := time.Now()
	r.cancel()
	control := filepath.Join(dir, "control.json")
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(control); os.IsNotExist(err) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("control.json stays while the hub stops")
		}
	}
	if _, e := c.Invite("late"); e == nil {
		t.Error("a change was taken while stopping")
	}
	next := start(t, dir, Options{})
	if strings.Contains(next.out.String(), "already") {
		t.Error(next.out)
	}
	r.stop()
	if d := time.Since(began); d > 9*time.Second {
		t.Error(d)
	}
}

func TestStopWhateverHangs(t *testing.T) { // not parallel: it changes the limit
	old := stopLimit
	stopLimit = 200 * time.Millisecond
	defer func() { stopLimit = old }()
	c := newControlRig(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	never := make(chan struct{}) // what follows our requests does not end
	defer close(never)
	go func() { c.hub.stop(server(c.h), server(c.hub.door()), ln, never); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the stop hangs")
	}
}
