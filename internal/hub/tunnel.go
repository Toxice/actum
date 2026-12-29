package hub

// Open makes the door reachable from outside: through cloudflared, or at an address the user brings. Everything about
// cloudflared is here.

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub/clean"
)

// Vars so that the tests can shorten them; they are set before a hub opens.
var (
	tunnelWait = 30 * time.Second // for cloudflared to say its address
	// an address that is looked up too early stays "not found" at the provider for a minute
	checkFirst = 10 * time.Second
	checkEvery = 10 * time.Second
	checkFor   = 90 * time.Second
	checkHTTP  = a2a.NoRedirect
)

// opening is one time the hub is open, from the call of Open until it is closed again.
type opening struct {
	cancel  context.CancelFunc
	ready   chan struct{} // closed once address or e is set
	gone    chan struct{} // closed once nothing of it runs
	hello   string        // what GET /hello answers, so that the check knows it reached this hub
	address string        // "" until it is known; under outside, as checked is
	checked bool
	e       *errs.Error
}

// doorAddress is our door as others see it: the public address while the hub is open, else the one on this computer.
func (h *Hub) doorAddress() string {
	address, _ := h.doorState()
	return address
}

// doorState is doorAddress, and whether there is nothing left to check: closed, or the check reached us.
func (h *Hub) doorState() (address string, checked bool) {
	h.outside.Lock()
	defer h.outside.Unlock()
	if o := h.out; o != nil && o.address != "" {
		return o.address, o.checked
	}
	return h.address, true
}

// ownAddress is the address a user brings for --url.
func ownAddress(address string) (string, *errs.Error) {
	clean, e := checkAddress(address)
	host := ""
	if e == nil {
		host = strings.ToLower(strings.TrimSuffix(clean[strings.Index(clean, "//")+2:], "."))
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
	}
	if ip := net.ParseIP(host); e != nil || !strings.HasPrefix(clean, "https://") || onThisComputer(clean) ||
		strings.HasSuffix(strings.TrimSuffix(host, "."), ".localhost") || ip != nil && ip.IsUnspecified() {
		return "", errs.New("validation_error", "the address is not usable", `give "https://host" or "https://host:port" that reaches this hub from outside`)
	}
	return clean, nil
}

// Open makes the hub reachable from outside and returns the address: own, or with "" one from cloudflared. While it
// is open or opening, it gives that address and starts nothing.
func (h *Hub) Open(own string) (address string, e *errs.Error) {
	if own != "" {
		if own, e = ownAddress(own); e != nil {
			return "", e
		}
	}
	h.outside.Lock()
	if h.stopping.Load() {
		h.outside.Unlock()
		return "", errs.New("hub_stopping", "the hub is stopping", "start it again: ostio hub")
	}
	o := h.out
	if o == nil {
		ctx, cancel := context.WithCancel(context.Background())
		o = &opening{cancel: cancel, ready: make(chan struct{}), gone: make(chan struct{}), hello: token()}
		h.out = o
		go h.opened(ctx, o, own)
	}
	h.outside.Unlock()
	<-o.ready
	if o.e != nil {
		return "", o.e
	}
	return o.address, nil
}

// Shut closes the hub to other computers again and ends cloudflared, also while it is opening.
func (h *Hub) Shut() {
	h.outside.Lock()
	o := h.out
	h.out = nil
	h.outside.Unlock()
	if o != nil {
		o.cancel()
		<-o.gone
	}
}

// opened lives as long as the opening o.
func (h *Hub) opened(ctx context.Context, o *opening, own string) {
	defer close(o.gone)
	defer o.cancel() // which ends cloudflared
	address, e := own, (*errs.Error)(nil)
	var ended <-chan struct{} // nil, so never, with an address of the user's own
	if own == "" {
		address, ended, e = h.tunnel(ctx)
	}
	h.outside.Lock()
	if h.out != o {
		e = errs.New("tunnel_failed", "the hub was closed while it was opening", "open it again: ostio open")
	}
	if e == nil {
		o.address = address
	} else {
		o.e = e
		if h.out == o {
			h.out = nil
		}
	}
	h.outside.Unlock()
	close(o.ready)
	if e == nil {
		h.check(ctx, o, ended)
		select {
		case <-ctx.Done():
		case <-ended:
			log.Print("cloudflared ended; the hub is closed to other computers")
		}
	}
	h.outside.Lock()
	if h.out == o {
		h.out = nil
	}
	h.outside.Unlock()
	o.cancel()
	if ended != nil {
		<-ended
	}
}

// check looks at our own public address until it answers as this hub, for checkFor.
func (h *Hub) check(ctx context.Context, o *opening, ended <-chan struct{}) {
	last, next := time.After(checkFor), time.After(checkFirst)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ended:
			return
		case <-last:
			log.Print("warning: " + o.address + " did not answer as this hub yet; a friend may not reach it")
			return
		case <-next:
		}
		if reachesUs(ctx, o.address, o.hello) {
			h.outside.Lock()
			o.checked = true
			h.outside.Unlock()
			return
		}
		next = time.After(checkEvery)
	}
}

func reachesUs(ctx context.Context, address, hello string) bool {
	ctx, cancel := context.WithTimeout(ctx, linkWait)
	defer cancel()
	var got struct{ Hello string }
	status, err := askJSON(ctx, checkHTTP, "GET", address+"/hello", "", nil, http.StatusOK, linkAnswer, &got)
	return status == http.StatusOK && err == nil && same(got.Hello, hello)
}

// hello is GET /hello of the door. It is there only while the hub is open, and says nothing else.
func (d *door) hello(w http.ResponseWriter, _ *http.Request) {
	d.outside.Lock()
	o := d.out
	d.outside.Unlock()
	if o == nil {
		notFound(w)
		return
	}
	answer(w, http.StatusOK, map[string]string{"hello": o.hello})
}

var tunnelName = regexp.MustCompile(`https://([a-z0-9-]+)\.trycloudflare\.com`)

// printed reads what cloudflared prints: the address, and the last error line. None of it is passed on.
type printed struct {
	rest    []byte
	found   chan string // the first address, once
	lastErr string      // read once the program has ended
}

func (p *printed) Write(b []byte) (int, error) {
	p.rest = append(p.rest, b...)
	for {
		line, rest, whole := bytes.Cut(p.rest, []byte("\n"))
		if !whole {
			break
		}
		p.rest = rest
		if bytes.Contains(line, []byte(" ERR ")) {
			p.lastErr = string(line)
		}
		for _, m := range tunnelName.FindAllSubmatch(line, -1) {
			if string(m[1]) == "api" { // the service's own address, which its errors name
				continue
			}
			select {
			case p.found <- string(m[0]):
			default:
			}
		}
	}
	if len(p.rest) > 64<<10 {
		p.rest = nil
	}
	return len(b), nil
}

func installHint() string {
	switch runtime.GOOS {
	case "windows":
		return "install it: winget install --id Cloudflare.cloudflared"
	case "darwin":
		return "install it: brew install cloudflared"
	}
	return "install the cloudflared package from https://pkg.cloudflare.com"
}

// tunnel starts cloudflared for our door. It gives the address, and ended, which is closed when the program is gone.
// Ending ctx ends the program.
// shortcut: a hub that is killed leaves cloudflared running; use a job object or a process group if that is seen.
func (h *Hub) tunnel(ctx context.Context) (address string, ended <-chan struct{}, e *errs.Error) {
	program, err := exec.LookPath("cloudflared")
	fix := "use an address of your own: ostio open --url https://..., or " + installHint() + ", then start the hub again from a new terminal"
	if err != nil {
		return "", nil, errs.New("tunnel_missing", "the program cloudflared is not installed", fix)
	}
	// a wrapper's own children would go on, with the address, after the hub has closed
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(program), ".exe") {
		return "", nil, errs.New("tunnel_missing", "cloudflared on the PATH is not an .exe ("+program+"), so Ostio could not end it", fix)
	}
	// ours and empty: with a config of the user's own, every request is answered "not found"
	config := filepath.Join(h.dir, "cloudflared.yml")
	if err := disk.Replace(config, nil, 0o600); err != nil {
		return "", nil, errs.New("internal_error", config+" cannot be saved: "+err.Error(), "check that the hub folder can be written")
	}
	out := &printed{found: make(chan string, 1)}
	ctx, kill := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, program, "--config", config, "tunnel", "--no-autoupdate", "--url", h.address)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second
	fail := func(why string) (string, <-chan struct{}, *errs.Error) {
		kill()
		return "", nil, errs.New("tunnel_failed", why, "check your connection, then try again; or use an address of your own: ostio open --url https://...")
	}
	if err := cmd.Start(); err != nil {
		return fail("cloudflared cannot be started: " + plain(err.Error(), 200))
	}
	done := make(chan struct{})
	go func() { defer close(done); defer kill(); _ = cmd.Wait() }()
	select {
	case a := <-out.found:
		return a, done, nil
	case <-done:
	case <-ctx.Done():
	case <-time.After(tunnelWait):
	}
	kill()
	<-done
	select {
	case a := <-out.found: // it ended right after the address: the hub closes again at once
		return a, done, nil
	default:
	}
	why := "cloudflared gave no address"
	if out.lastErr != "" {
		why += ": " + plain(clean.Text(out.lastErr), 200)
	}
	return fail(why)
}
