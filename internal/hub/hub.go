package hub

// Run puts the parts together: the files, the two listeners, and the stop (design 5.1).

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
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/toxice/actum/internal/check"
	"github.com/toxice/actum/internal/disk"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/files"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/program"
	"github.com/toxice/actum/internal/relay"
	"github.com/toxice/actum/internal/seal"
)

// Hub is what the routes share.
type Hub struct {
	book     *Book
	tasks    *Tasks
	agents   *Agents
	activity *Activity
	seal     *seal.Key // opens what other hubs send; its public half is in every link
	talks    *Talks
	now      func() time.Time

	dir     string      // the hub folder
	address string      // our door on this computer; others see doorAddress
	myName  string      // the name we give when we ask to connect; "" is the computer account's
	watched func() bool // is someone looking
	exe     string      // what the icon starts; "" is this program

	links    sync.Mutex // pending.json and asking
	asking   map[string]bool
	wakeOnce sync.Once
	wakeUp   chan struct{}

	// the control page's side
	logins *Logins
	port   int
	key    string // the control key, in control.json while we run
	seenMu sync.Mutex
	seen   time.Time // when a signed-in page last asked for the state

	badKeyMu sync.Mutex
	badKey   time.Time // when a wrong key was last noted

	clockMu sync.Mutex
	clocks  map[string]int  // minutes that the clock of a person's hub is off, when it is
	strange map[string]bool // people whose messages do not fit our connection: a hub has another key than before

	stopping atomic.Bool // the control page takes no more changes

	outside sync.Mutex
	out     *opening // nil while we are closed to other computers

	// Active Actumfile project + blind relay state (single active project at a time).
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

// The whole stop takes stopLimit at most, whatever hangs; of it the agents get agentsStop, as a drain takes 5
// seconds and 1 more when it cancels. Vars so that a test can shorten them.
var agentsStop, stopLimit = 6 * time.Second, 7500 * time.Millisecond

// bodyWait is how long a request may take to arrive; a var so that a test can shorten it.
var bodyWait = 30 * time.Second

// Options of Run. Port is the control page's, and the door has the next one; 0 is 7717.
type Options struct {
	Files []string
	Port  int
	Open  bool
	Out   io.Writer
	// NoLink keeps the sign-in link out of Out: an agent that reads it could answer for the user
	NoLink bool
	// Version is shown beside the name, in a terminal
	Version string
}

// shown is what Out says after "Hub: " for a link, and the line that follows it.
func (o Options) shown(link string) (address, note string) {
	if !o.NoLink {
		return link, ""
	}
	address, _, _ = strings.Cut(link, "#")
	return address, "The sign-in link is not shown inside an agent's session. Open Actum from a terminal of your own: actum hub\n"
}

// Run serves the hub until ctx ends. With a hub already running for this folder, it gives that one's page.
func Run(ctx context.Context, o Options) *errs.Error {
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Port == 0 {
		o.Port = defaultPort
	}
	// below 1024 the system may refuse, and a browser leaves 80 out of Host, which we compare
	if o.Port < 1024 || o.Port > 65534 {
		return errs.New("validation_error", "the port cannot be "+strconv.Itoa(o.Port), "choose --port from 1024 to 65534: the next one is used too")
	}
	given, empty, e := actFiles(o.Files)
	if e != nil {
		return e
	}
	// or the agents of last time would run for a mistyped folder
	if len(empty) > 0 {
		return errs.New("not_found", "no agent (an .act file with a server block) in "+strings.Join(empty, ", "), "name your agents' files or their folder, for example: actum hub planner.act")
	}
	dir, err := peers.Dir()
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	var lock *os.File
	if err == nil {
		lock, err = os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	}
	if err != nil {
		return errs.New("internal_error", "the hub folder cannot be used: "+err.Error(), "check that it can be written, or set ACTUM_HUB_DIR")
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
	h.watched = h.pageOpen
	if e := h.open(given); e != nil {
		return e
	}
	served := false
	defer func() {
		if !served { // after stop, an agent that hangs must not be waited for again
			h.talks.Close()
			h.agents.Close()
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
		return errs.New("internal_error", "the hub stopped serving: "+broke.Error(), "start it again: actum hub")
	}
	return nil
}

// open reads the hub folder and loads the agents.
func (h *Hub) open(given []string) *errs.Error {
	var err error
	if h.book, err = OpenBook(h.dir, h.now); err != nil {
		return asError(err)
	}
	if h.tasks, err = OpenTasks(h.dir, h.now); err != nil {
		return asError(err)
	}
	if h.activity, err = OpenActivity(h.dir); err != nil {
		return asError(err)
	}
	if h.logins, err = OpenLogins(h.dir, h.now); err != nil {
		return asError(err)
	}
	files := given
	if len(files) == 0 {
		files = h.book.Files()
	}
	if len(files) == 0 {
		cwd, err := os.Getwd()
		if err != nil {
			return asError(err)
		}
		var e *errs.Error
		if files, _, e = actFiles([]string{cwd}); e != nil {
			return e
		}
	}
	if e := h.book.SetFiles(files); e != nil {
		return e
	}
	// after all that can fail, as it may start to push at once
	if h.talks, err = OpenTalks(h.dir, h.now, PushDefault); err != nil {
		return asError(err)
	}
	go h.talks.watch()
	h.agents = NewAgents(files, openFile)
	h.agents.forget, h.agents.drain = h.book.Forget, h.tasks.Drain
	h.agents.forgetRemoved()
	conns, _, _ := h.book.Snapshot()
	h.tasks.Forget(func(conn string) bool {
		return !slices.ContainsFunc(conns, func(c Connection) bool { return c.Name == conn })
	})
	return nil
}

var serverBlock = regexp.MustCompile(`(?m)^\x{feff}?\s*server\s+"([^"\n]*)`) // the group is the name

// actFiles is the given paths, absolute, with each folder replaced by its .act files that have a server block;
// empty names the paths that hold none.
// The text is searched rather than parsed, so that a file with errors is listed as broken and not left out.
func actFiles(paths []string) (out, empty []string, e *errs.Error) {
	missing := func(err error) *errs.Error {
		return errs.New("not_found", "cannot read "+err.Error(), "give .act files or folders that exist")
	}
	agent := func(file string) bool {
		src, err := os.ReadFile(file)
		return err != nil || serverBlock.Match(src) // unreadable: listed as broken
	}
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, nil, missing(err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, nil, missing(err)
		}
		found := []string{abs}
		if info.IsDir() {
			entries, err := os.ReadDir(abs)
			if err != nil {
				return nil, nil, missing(err)
			}
			found = nil
			for _, f := range entries {
				if !f.IsDir() && strings.EqualFold(filepath.Ext(f.Name()), ".act") {
					found = append(found, filepath.Join(abs, f.Name()))
				}
			}
		}
		found = slices.DeleteFunc(found, func(file string) bool { return !agent(file) })
		if len(found) == 0 {
			empty = append(empty, abs)
		}
		out = append(out, found...)
	}
	return out, empty, nil
}

// openFile loads one file as `actum serve` does: checked, with its own .env, host and data folder.
func openFile(file string) (*interp.Runtime, string, []*errs.Error) {
	p, list := program.Load(file)
	if len(list) == 0 {
		list = check.Check(p)
	}
	if slices.ContainsFunc(list, func(e *errs.Error) bool { return !e.Warning }) {
		return nil, "", list
	}
	h, data, err := host.ForDir(p.Dir)
	if err != nil {
		return nil, "", []*errs.Error{asError(err)}
	}
	return interp.New(p, h), data, nil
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
			message = "port " + strconv.Itoa(p) + " is used by another hub; its page is http://127.0.0.1:" + strconv.Itoa(p)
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

// isHub says whether the program on the port answers as a hub's page does.
func isHub(port int) bool {
	resp, err := noRedirect(time.Second).Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.Header.Get("Actum-Hub") != ""
}

// takeLock takes hub.lock. While another process holds it, that hub is asked for a login link: done says it gave
// one, and there is nothing left to do. A hub that is starting or stopping does not answer, so both are tried
// again until the lock is free.
func takeLock(ctx context.Context, lock *os.File, dir string, o Options) (done bool, e *errs.Error) {
	for end := time.Now().Add(takeWait); ; time.Sleep(50 * time.Millisecond) {
		free, err := disk.TryLock(lock)
		if err != nil {
			return false, errs.New("internal_error", "the hub folder cannot be locked: "+err.Error(), "set ACTUM_HUB_DIR to a folder on this computer's own disk")
		}
		if free {
			return false, nil
		}
		c, e := Dial(dir)
		if e == nil {
			c.http.Timeout = probeWait
			var link string
			if link, e = c.Login(); e == nil {
				if l, print, ok := look.Of(o.Out); ok {
					s, _ := c.State() // zero when that hub did not say
					startScreen(o, l, print, link, s, true)
					return true, nil
				}
				address, note := o.shown(link)
				io.WriteString(o.Out, "Actum hub is already running.\nHub: "+address+"\n"+note)
				if len(o.Files) > 0 {
					io.WriteString(o.Out, "The files you named were not added. To add them, stop the running hub and start it with them.\n")
				}
				openPage(o, link)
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

// openBrowser is a variable so that no test opens one.
var openBrowser = func(link string) error {
	name, args := "xdg-open", []string{link}
	switch runtime.GOOS {
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", link}
	case "darwin":
		name = "open"
	}
	c := exec.Command(name, args...)
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	return nil
}

// OpenBrowser opens a link to the page as `actum hub` does.
func OpenBrowser(link string) error { return openBrowser(link) }

func openPage(o Options, link string) {
	if o.Open {
		if err := openBrowser(link); err != nil {
			advice := ". Open the link manually."
			if o.NoLink {
				advice = "."
			}
			io.WriteString(o.Out, "Couldn't open a browser"+advice+"\n")
		}
	}
}

// report prints the start of a hub as design 3 shows it, and opens the page.
func (h *Hub) report(o Options) {
	link := h.loginLink()
	if l, print, ok := look.Of(o.Out); ok {
		s := State{Agents: []AgentState{}}
		s.Door, s.Checked = h.doorState()
		for _, a := range h.agents.List() {
			s.Agents = append(s.Agents, AgentState{Name: a.Name, File: a.File, Status: a.Status, Problems: a.Problems})
		}
		startScreen(o, l, print, link, s, false)
		return
	}
	var names []string
	var broken strings.Builder
	for _, a := range h.agents.List() {
		if a.Status != "broken" {
			names = append(names, a.Name)
			continue
		}
		broken.WriteString("Broken: " + a.Name)
		if len(a.Problems) > 0 {
			p := a.Problems[0]
			broken.WriteString(": " + p.Error() + " (fix: " + p.Fix + ")")
		}
		broken.WriteString("\n")
	}
	if len(names) == 0 {
		names = []string{"none"}
	}
	opens := ""
	if o.Open {
		opens = "   (opens in your browser)"
	}
	address, note := o.shown(link)
	io.WriteString(o.Out, "Hub: "+address+opens+"\n"+note+"Agents: "+strings.Join(names, ", ")+"\n"+broken.String()+"Outside: closed.\n")
	openPage(o, link)
}

// server is an http.Server with the limits both listeners need. ReadTimeout ends a slow body; net/http lifts
// it once the body is read, so an action that takes longer is not cut (TestServerLimits).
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

// stop ends the door, then every agent at once, the tasks and the control page, within stopLimit.
func (h *Hub) stop(page, door *http.Server, doorLn net.Listener, followed <-chan struct{}) {
	limit, cancel := context.WithTimeout(context.Background(), stopLimit)
	defer cancel()
	// first: from here on a new `actum hub` waits for us, and the page takes no change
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
		stopped := make(chan struct{})
		go func() { defer close(stopped); h.agents.Close() }()
		select {
		case <-stopped:
		case <-time.After(agentsStop):
		}
		h.tasks.Close(0)
		<-followed
		short, cancel := context.WithTimeout(limit, 500*time.Millisecond)
		defer cancel()
		select {
		case <-answered: // the callers that waited have their tasks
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
