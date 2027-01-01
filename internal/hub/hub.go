package hub

// Run puts the parts together: the state, the two listeners, and the stop (design 5.1).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/files"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
)

// Hub is what the routes share.
type Hub struct {
	book     *Book
	activity *Activity
	seal     *seal.Key // opens what other hubs send; its public half is in every link
	talks    *Talks
	now      func() time.Time

	dir     string      // the hub folder
	address string      // our door on this computer; others see doorAddress
	myName  string      // the name we give when we ask to connect; "" is the computer account's
	watched func() bool // is someone looking

	links    sync.Mutex // pending.json and asking
	asking   map[string]bool
	wakeOnce sync.Once
	wakeUp   chan struct{}

	// the control side
	port   int
	key    string // the control key, in control.json while we run
	seenMu sync.Mutex
	seen   time.Time // when the app or a command last asked for the state

	badKeyMu sync.Mutex
	badKey   time.Time // when a wrong key was last noted

	clockMu sync.Mutex
	clocks  map[string]int  // minutes that the clock of a person's hub is off, when it is
	strange map[string]bool // people whose messages do not fit our connection: a hub has another key than before

	stopping atomic.Bool // the control side takes no more changes

	outside sync.Mutex
	out     *opening // nil while we are closed to other computers

	// Active Ostiofile project + blind relay state (single active project at a time).
	projMu       sync.Mutex
	proj         *mountedProject
	relaySender  relay.Sender
	doorInst     *door
	meetWakeOnce sync.Once
	meetWake     chan struct{}
	pairOnce     sync.Once
	pairSt       *pairStore

	// File sharing, quarantine, and Shared Space state.
	filesMu      sync.Mutex
	quarantine   *files.Quarantine
	inspector    files.Inspector
	storage      *files.StorageStore
	blobFactory  func(files.StorageProfile) (files.BlobStore, *errs.Error)
	pendingSends map[string]*pendingSendEntry
	remembered   map[string]rememberedChoice
	fileGrants   map[string]fileGrant
	grantsLoaded bool
}

const (
	defaultPort = 7717
	headerWait  = 10 * time.Second
	idleWait    = 2 * time.Minute
	headerBytes = 16 << 10
	takeWait    = 9 * time.Second // for a hub that is starting or stopping; more than stopLimit
	probeWait   = 2 * time.Second // for one answer of that hub
)

// The whole stop takes stopLimit at most, whatever hangs; a var so that a test can shorten it.
var stopLimit = 7500 * time.Millisecond

// bodyWait is how long a request may take to arrive; a var so that a test can shorten it.
var bodyWait = 30 * time.Second

// Options of Run. Port is the control port, and the door has the next one; 0 is 7717.
type Options struct {
	Port int
	Out  io.Writer
}

// Run serves the hub until ctx ends. With a hub already running for this folder, it says where that one is.
func Run(ctx context.Context, o Options) *errs.Error {
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Port == 0 {
		o.Port = defaultPort
	}
	// below 1024 the system may refuse
	if o.Port < 1024 || o.Port > 65534 {
		return errs.New("validation_error", "the port cannot be "+strconv.Itoa(o.Port), "choose --port from 1024 to 65534: the next one is used too")
	}
	dir, err := peers.Dir()
	if home, homeErr := os.UserHomeDir(); err == nil && homeErr == nil && dir == filepath.Join(home, ".ostio", "hub") {
		err = disk.TakeOverHub(home, dir)
		if errors.Is(err, disk.ErrOldHubRuns) {
			return errs.New("already_running", err.Error(), "stop it, then start again: your conversations and connections move over by themselves")
		}
	}
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	var lock *os.File
	if err == nil {
		lock, err = os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	}
	if err != nil {
		return errs.New("internal_error", "the hub folder cannot be used: "+err.Error(), "check that it can be written, or set OSTIO_HUB_DIR")
	}
	defer lock.Close()
	if done, e := takeLock(ctx, lock, dir, o); done || e != nil {
		return e
	}
	defer disk.Unlock(lock)
	control := filepath.Join(dir, "control.json")
	if err := os.Remove(control); err != nil && !errors.Is(err, fs.ErrNotExist) { // of a hub that crashed
		return errs.New("internal_error", control+" cannot be removed: "+err.Error(), "delete it, then start again")
	}
	path := filepath.Join(dir, "hub_key.json")
	sealKey, err := seal.LoadKey(path)
	if err != nil {
		return errs.New("internal_error", path+" cannot be used: "+err.Error(), "repair it; or delete it, then remove everyone on both sides and connect again")
	}
	ctl, doorLn, e := listen(o.Port)
	if e != nil {
		return e
	}
	defer ctl.Close()
	defer doorLn.Close()

	h := &Hub{dir: dir, seal: sealKey, port: o.Port, key: token(), now: time.Now, address: "http://127.0.0.1:" + strconv.Itoa(o.Port+1)}
	h.watched = h.watchedNow
	if e := h.open(); e != nil {
		return e
	}
	served := false
	defer func() {
		if !served {
			h.talks.Close()
		}
	}()

	data, err := json.Marshal(controlFile{o.Port, h.key})
	if err == nil {
		err = disk.Replace(control, data, 0o600)
	}
	if err != nil {
		return errs.New("internal_error", control+" cannot be saved: "+err.Error(), "check that the hub folder can be written")
	}
	defer os.Remove(control)

	page, door := server(h.control()), server(h.door())
	failed := make(chan error, 2)
	go func() { failed <- page.Serve(ctl) }()
	go func() { failed <- door.Serve(doorLn) }()
	following, stopFollowing := context.WithCancel(ctx)
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		met := make(chan struct{})
		go func() { defer close(met); h.meet(following) }()
		h.follow(following)
		<-met
	}()

	served = true
	h.report(o)
	var broke error
	select {
	case <-ctx.Done():
	case broke = <-failed:
	}
	stopFollowing()
	h.stop(page, door, doorLn, followed)
	if broke != nil {
		return errs.New("internal_error", "the hub stopped serving: "+broke.Error(), "start it again: ostio hub")
	}
	return nil
}

// open reads the hub folder.
func (h *Hub) open() *errs.Error {
	var err error
	if h.book, err = OpenBook(h.dir, h.now); err != nil {
		return asError(err)
	}
	if h.activity, err = OpenActivity(h.dir); err != nil {
		return asError(err)
	}
	// after all that can fail, as it may start to push at once
	if h.talks, err = OpenTalks(h.dir, h.now, PushDefault); err != nil {
		return asError(err)
	}
	go h.talks.watch()
	return nil
}

// listen takes both ports, on this computer only.
func listen(port int) (control, door net.Listener, e *errs.Error) {
	one := func(p int) (net.Listener, *errs.Error) {
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err == nil {
			return l, nil
		}
		message := "port " + strconv.Itoa(p) + " cannot be used: " + err.Error()
		if p == port && isHub(p) {
			message = "port " + strconv.Itoa(p) + " is used by another hub"
		}
		return nil, errs.New("port_in_use", message, "stop the program that uses it, or pick another pair with --port N (the hub uses N and N+1)")
	}
	if control, e = one(port); e != nil {
		return nil, nil, e
	}
	if door, e = one(port + 1); e != nil {
		control.Close()
		return nil, nil, e
	}
	return control, door, nil
}

// noRedirect is a client for this computer: no proxy, and a key is never carried on to another address.
func noRedirect(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// isHub says whether the program on the port answers as a hub does.
func isHub(port int) bool {
	resp, err := noRedirect(time.Second).Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.Header.Get("Ostio-Hub") != ""
}

// takeLock takes hub.lock. While another process holds it, that hub is asked for its state: done says it gave
// it, and there is nothing left to do. A hub that is starting or stopping does not answer, so both are tried
// again until the lock is free.
func takeLock(ctx context.Context, lock *os.File, dir string, o Options) (done bool, e *errs.Error) {
	for end := time.Now().Add(takeWait); ; time.Sleep(50 * time.Millisecond) {
		free, err := disk.TryLock(lock)
		if err != nil {
			return false, errs.New("internal_error", "the hub folder cannot be locked: "+err.Error(), "set OSTIO_HUB_DIR to a folder on this computer's own disk")
		}
		if free {
			return false, nil
		}
		c, e := Dial(dir)
		if e == nil {
			c.http.Timeout = probeWait
			if _, e = c.State(); e == nil {
				io.WriteString(o.Out, "Ostio hub is already running.\nHub: "+c.base+"\n")
				return true, nil
			}
		}
		if ctx.Err() != nil {
			return true, nil // Ctrl+C while we waited
		}
		if time.Now().After(end) {
			return false, errs.New("already_running", "a hub runs for "+dir+" but does not answer: "+e.Message, "stop it, then start again")
		}
	}
}

// report prints the start of a hub.
func (h *Hub) report(o Options) {
	io.WriteString(o.Out, "Hub: "+h.origin()+"\nOutside: closed.\n")
}

// server is an http.Server with the limits both listeners need. ReadTimeout ends a slow body; net/http lifts
// it once the body is read, so an answer that takes longer is not cut (TestServerLimits).
func server(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, DisableGeneralOptionsHandler: true, ReadHeaderTimeout: headerWait, ReadTimeout: bodyWait,
		IdleTimeout: idleWait, MaxHeaderBytes: headerBytes, ErrorLog: log.New(quiet{os.Stderr}, "", log.LstdFlags)}
}

// quiet is the servers' error log without the text of a panic, which could hold anything, a key too.
type quiet struct{ w io.Writer }

func (q quiet) Write(p []byte) (int, error) {
	line := string(p)
	if at := strings.Index(line, "panic serving"); at >= 0 {
		_, stack, _ := strings.Cut(line, "\ngoroutine ")
		line = "a request failed inside the hub (panic)\ngoroutine " + stack
	}
	_, err := io.WriteString(q.w, line)
	return len(p), err
}

// stop ends the door, then the conversations and the control side, within stopLimit.
func (h *Hub) stop(page, door *http.Server, doorLn net.Listener, followed <-chan struct{}) {
	limit, cancel := context.WithTimeout(context.Background(), stopLimit)
	defer cancel()
	// first: from here on a new `ostio hub` waits for us, and no change is taken
	h.stopping.Store(true)
	if err := os.Remove(filepath.Join(h.dir, "control.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Print(err)
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		doorLn.Close() // no new caller from here on
		_ = h.UnmountProject()
		h.Shut()        // cloudflared too
		h.talks.Close() // ends the held waits and the pushes, so that nothing waits for them
		answered := make(chan struct{})
		go func() { defer close(answered); _ = door.Shutdown(limit) }()
		<-followed
		short, cancel := context.WithTimeout(limit, 500*time.Millisecond)
		defer cancel()
		select {
		case <-answered:
		case <-short.Done():
		}
		_ = page.Shutdown(short)
	}()
	select {
	case <-gone:
	case <-limit.Done():
		log.Print("the hub did not stop in time; it ends now")
	}
	door.Close()
	page.Close()
}
