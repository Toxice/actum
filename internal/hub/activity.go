package hub

// The activity log: one JSON object per line in activity.jsonl (design 5.2).

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
)

const (
	activityBytes = 10 << 20
	activityKept  = 200 // events in memory
	activityText  = 500 // characters
)

// Event is one line of the log: what happened with a person. Agent, Action, State, Text and Took are of the calls of
// actions that hubs before 0.7 ran.
type Event struct {
	At     time.Time     `json:"at"`
	Conn   string        `json:"conn"`
	Agent  string        `json:"agent"`
	Action string        `json:"action"`
	State  string        `json:"state"`
	Text   string        `json:"text"`
	Took   time.Duration `json:"took_ns"`
	Kind   string        `json:"kind,omitempty"` // empty for a call, else what note was told
}

// Activity is the log. It is safe for concurrent use.
type Activity struct {
	mu   sync.Mutex
	path string
	max  int64   // a field so that a test can lower it
	last []Event // oldest first
}

// OpenActivity reads the end of dir/activity.jsonl.
func OpenActivity(dir string) (*Activity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	l := &Activity{path: filepath.Join(dir, "activity.jsonl"), max: activityBytes}
	f, err := os.OpenFile(l.path, os.O_RDWR, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	at, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	var tail []byte
	for at > 0 && bytes.Count(tail, []byte("\n")) <= activityKept {
		chunk := make([]byte, min(at, 64<<10))
		at -= int64(len(chunk))
		if _, err := f.ReadAt(chunk, at); err != nil {
			return nil, err
		}
		tail = append(chunk, tail...)
	}
	if len(tail) > 0 && tail[len(tail)-1] != '\n' { // cut off by a crash: the next line must not join it
		if _, err := f.Seek(0, io.SeekEnd); err != nil {
			return nil, err
		}
		if _, err := f.WriteString("\n"); err != nil {
			return nil, err
		}
	}
	lines := bytes.Split(tail, []byte("\n"))
	if at > 0 {
		lines = lines[1:] // the start of this one was not read
	}
	for _, line := range lines {
		var e Event
		if json.Unmarshal(line, &e) == nil {
			l.keep(e)
		}
	}
	return l, nil
}

func (l *Activity) keep(e Event) {
	l.last = append(l.last, e)
	if len(l.last) > activityKept {
		l.last = l.last[1:]
	}
}

// Add records e, whose Text has its secrets hidden already. A failed write is logged and stops nothing.
func (l *Activity) Add(e Event) {
	if r := []rune(e.Text); len(r) > activityText {
		e.Text = string(r[:activityText])
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keep(e)
	if err := l.write(e); err != nil {
		log.Printf("the activity log cannot be written: %v", err)
	}
}

func (l *Activity) write(e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(b, '\n'))
	info, serr := f.Stat()
	if err := errors.Join(werr, serr, f.Close()); err != nil || info.Size() <= l.max {
		return err
	}
	all, err := os.ReadFile(l.path)
	if err != nil {
		return err
	}
	half := all[len(all)/2:]
	return disk.Replace(l.path, half[bytes.IndexByte(half, '\n')+1:], 0o600)
}

// note records what happened with a person: asked, confirmed, refused, removed, moved (their address), or bad_key,
// where nobody is known and one line a minute is enough.
func (h *Hub) note(kind, person string) {
	now := h.now()
	if kind == "bad_key" {
		h.badKeyMu.Lock()
		defer h.badKeyMu.Unlock()
		if !h.badKey.IsZero() && now.Sub(h.badKey) < time.Minute {
			return
		}
		h.badKey = now
	}
	h.activity.Add(Event{At: now, Conn: person, Kind: kind})
}

// Last is the newest n events, newest first.
func (l *Activity) Last(n int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := slices.Clone(l.last[len(l.last)-max(0, min(n, len(l.last))):])
	slices.Reverse(out)
	return out
}
