package hub

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/toxice/actum/internal/errs"
)

// Push describes how the hub writes directly to a push-delivered session.
// Driver defaults to "antigravity" when empty for compatibility with existing talks.json files.
// Address and Token are secrets for the Antigravity driver; Target is used by drivers such as tmux.
type Push struct {
	Driver       string `json:"driver,omitempty"`
	Address      string `json:"Address,omitempty"`
	Token        string `json:"Token,omitempty"`
	Conversation string `json:"Conversation,omitempty"`
	Target       string `json:"target,omitempty"`
}

// PushDriver implements validation, liveness checks, and message delivery for one push transport.
type PushDriver interface {
	Name() string
	Valid(p Push) bool
	Alive(p Push) bool
	Push(ctx context.Context, p Push, text string) error
	// MaxLine is the maximum Windows command-line length for a pushed frame, or 0 when unrestricted.
	MaxLine() int
}

var (
	pushDriversMu sync.RWMutex
	pushDrivers   = map[string]PushDriver{}
)

// RegisterPushDriver adds or replaces a push driver by its Name().
func RegisterPushDriver(d PushDriver) {
	if d == nil || d.Name() == "" {
		return
	}
	pushDriversMu.Lock()
	pushDrivers[d.Name()] = d
	pushDriversMu.Unlock()
}

// PushDriverFor returns the registered push driver for name (empty defaults to "antigravity").
func PushDriverFor(name string) PushDriver {
	if name == "" {
		name = "antigravity"
	}
	pushDriversMu.RLock()
	d := pushDrivers[name]
	pushDriversMu.RUnlock()
	return d
}

// PushDefault dispatches text to p using its registered PushDriver.
func PushDefault(ctx context.Context, p Push, text string) error {
	d := PushDriverFor(p.Driver)
	if d == nil {
		return errors.New("unknown push driver: " + p.driver())
	}
	return d.Push(ctx, p, text)
}

func (p Push) driver() string {
	if p.Driver == "" {
		return "antigravity"
	}
	return p.Driver
}

func (p Push) maxLine() int {
	if d := PushDriverFor(p.Driver); d != nil {
		return d.MaxLine()
	}
	return maxPushLine
}

// not starting with "-", or agy would read it as a flag
var conversationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// good says whether the hub may use p via its registered driver.
func (p Push) good() bool {
	d := PushDriverFor(p.Driver)
	return d != nil && d.Valid(p)
}

func (p Push) url() (*url.URL, error) {
	if !strings.Contains(p.Address, "://") {
		return url.Parse("//" + p.Address)
	}
	return url.Parse(p.Address)
}

// there says whether the session's push target is still alive.
func (p Push) there() bool {
	d := PushDriverFor(p.Driver)
	return d != nil && d.Alive(p)
}

type antigravityPushDriver struct{}

func (antigravityPushDriver) Name() string { return "antigravity" }
func (antigravityPushDriver) MaxLine() int { return maxPushLine }

func (antigravityPushDriver) Valid(p Push) bool {
	u, err := p.url()
	return err == nil && u.User == nil && loopback(u.Hostname()) && conversationID.MatchString(p.Conversation) &&
		p.Token != "" && !strings.ContainsRune(p.Token, 0)
}

func (antigravityPushDriver) Alive(p Push) bool {
	u, err := p.url()
	if err != nil || u.Port() == "" {
		return true
	}
	for range 2 { // twice, as a busy computer can miss one
		c, err := net.DialTimeout("tcp", u.Host, time.Second)
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

func (antigravityPushDriver) Push(ctx context.Context, p Push, text string) error {
	return pushAntigravity(ctx, p, text)
}

func init() {
	RegisterPushDriver(antigravityPushDriver{})
}

// lookEvery is how often watch looks whether the Antigravity sessions are still open.
const lookEvery = 10 * time.Second

// watch looks until Close: Antigravity has no hook for the end of a session.
func (t *Talks) watch() {
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-time.After(lookEvery):
			t.look()
		}
	}
}

// look makes the sessions away whose address no longer answers.
func (t *Talks) look() {
	t.mu.Lock()
	list := slices.Clone(t.s.sessions)
	t.mu.Unlock()
	for _, s := range list {
		if s.Push == nil || s.Status == "away" || s.Push.there() {
			continue
		}
		// one that cannot be saved is found again at the next look
		_ = t.change(func(st *talkState, _ time.Time) *errs.Error {
			if i := st.session(s.ID); i >= 0 && st.sessions[i].Push != nil && *st.sessions[i].Push == *s.Push && t.ctx.Err() == nil {
				st.sessions[i].Status, t.down[s.ID] = "away", true // else it was shared again meanwhile
			}
			return nil
		})
	}
}

// Agy is the program of Antigravity. On Windows only an .exe will do: cmd.exe, which runs a batch file, cuts a text
// at its first line break and reads commands in it.
func Agy() (string, error) {
	path, err := exec.LookPath("agy")
	if err != nil {
		return "", errors.New("the agy program of Antigravity is not installed")
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", errors.New("agy on the PATH is not an .exe (" + path + "), so ActumHub cannot use it: install Antigravity's own agy.exe")
	}
	return path, nil
}

// pushAntigravity writes text to a session with Antigravity's own program. Its output is dropped and the two secrets go
// only into its environment, so that no error can hold them.
func pushAntigravity(ctx context.Context, p Push, text string) error {
	agy, err := Agy()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, agy, "agentapi", "send-message", "--title=ActumHub", p.Conversation, text)
	cmd.Env = append(os.Environ(), "ANTIGRAVITY_LS_ADDRESS="+p.Address, "ANTIGRAVITY_CSRF_TOKEN="+p.Token)
	if cmd.Run() != nil {
		return errors.New("agy could not write to the session")
	}
	return nil
}
