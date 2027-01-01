package hub

import (
	"bytes"
	"sync"
	"time"
)

// logBuf is a buffer that a hub may write to while a test reads it.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// handClock is a clock that a test sets, safe for a running hub.
type handClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *handClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *handClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// doorHolds is how many requests with a key are in progress at the door.
func (h *Hub) doorHolds() int {
	h.projMu.Lock()
	d := h.doorInst
	h.projMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.total
}
