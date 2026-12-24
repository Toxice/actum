package hub

// Who may use the control page: one-use link codes, and the logins they are traded for (design 5.3).

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/toxice/actum/internal/disk"
	"github.com/toxice/actum/internal/errs"
)

const (
	linkLife     = 10 * time.Minute
	loginLife    = 30 * 24 * time.Hour // without use
	wrongAMinute = 10                  // codes, from everyone together
)

// Login is one device that is signed in.
type Login struct {
	ID     string    `json:"id"`
	Device string    `json:"device"`
	Made   time.Time `json:"made"`
	Used   time.Time `json:"used"` // saved at most once an hour
}

// savedLogin is one entry of logins.json.
type savedLogin struct {
	Login
	Hash string `json:"hash"`
}

// Logins is logins.json and the codes that wait to be used. It is safe for concurrent use.
type Logins struct {
	mu    sync.Mutex
	path  string
	now   func() time.Time
	list  []savedLogin
	codes map[string]time.Time // hash of a code, to when it was made
	wrong []time.Time
}

// OpenLogins reads dir/logins.json. Only a missing file is empty: a damaged one must not be written over.
func OpenLogins(dir string, now func() time.Time) (*Logins, error) {
	l := &Logins{path: filepath.Join(dir, "logins.json"), now: now, codes: map[string]time.Time{}}
	data, err := os.ReadFile(l.path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &l.list)
	}
	if err != nil {
		return nil, errs.New("internal_error", l.path+" cannot be read: "+err.Error(), "delete "+l.path+" and open the page with a new link")
	}
	return l, nil
}

// save keeps list only once it is in the file. The caller holds mu.
func (l *Logins) save(list []savedLogin) *errs.Error {
	data, err := json.Marshal(list)
	if err == nil {
		err = disk.Replace(l.path, data, 0o600)
	}
	if err != nil {
		return errs.New("internal_error", l.path+" cannot be saved: "+err.Error(), "check that its folder can be written, then try again")
	}
	l.list = list
	return nil
}

// live is the list without the logins that ended. The caller holds mu.
func (l *Logins) live() []savedLogin {
	now := l.now()
	return slices.DeleteFunc(slices.Clone(l.list), func(s savedLogin) bool { return now.Sub(s.Used) >= loginLife })
}

// Link is a new code that works once, for 10 minutes.
func (l *Logins) Link() string {
	code := token()
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	maps.DeleteFunc(l.codes, func(_ string, made time.Time) bool { return now.Sub(made) >= linkLife })
	l.codes[hash(code)] = now
	return code
}

// Trade gives a login for a code. A good code always passes, so that wrong ones cannot keep the user out.
func (l *Logins) Trade(code, device string) (login string, e *errs.Error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now, h, found := l.now(), hash(code), ""
	for k, made := range l.codes {
		if same(k, h) && now.Sub(made) < linkLife {
			found = k
		}
	}
	if found == "" {
		l.wrong = slices.DeleteFunc(l.wrong, func(at time.Time) bool { return now.Sub(at) >= time.Minute })
		if len(l.wrong) >= wrongAMinute {
			return "", errs.New("too_many_requests", "too many wrong login codes", "wait a minute, or make a new link: actum hub")
		}
		l.wrong = append(l.wrong, now)
		return "", errs.New("bad_code", "this login link cannot be used", "make a new one: it works once, for 10 minutes; run actum hub")
	}
	login = token()
	if e := l.save(append(l.live(), savedLogin{Login{ID: token(), Device: plainName(device), Made: now, Used: now}, hash(login)})); e != nil {
		return "", e
	}
	delete(l.codes, found)
	return login, nil
}

// Valid says whether login is signed in, and notes its use.
func (l *Logins) Valid(login string) bool {
	if login == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now, h := l.now(), hash(login)
	list := l.live()
	found := -1
	for i, s := range list {
		if same(s.Hash, h) {
			found = i
		}
	}
	if found < 0 {
		return false
	}
	if now.Sub(list[found].Used) >= time.Hour {
		list[found].Used = now
		if e := l.save(list); e != nil {
			log.Print(e)
		}
	}
	return true
}

// List is every login, oldest first.
func (l *Logins) List() []Login {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Login{}
	for _, s := range l.live() {
		out = append(out, s.Login)
	}
	return out
}

// End signs the login with id out.
func (l *Logins) End(id string) *errs.Error {
	l.mu.Lock()
	defer l.mu.Unlock()
	list := l.live()
	i := slices.IndexFunc(list, func(s savedLogin) bool { return s.ID == id })
	if i < 0 {
		return errs.New("not_found", "no login has this id", "reload the list of logins")
	}
	return l.save(slices.Delete(list, i, i+1))
}
