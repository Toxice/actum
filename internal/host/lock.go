package host

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

// Per-key locks (design 5.9). Variables so that tests can shorten them.
var (
	keyWait  = lockWait  // how long a call waits for a key
	keyStale = lockStale // an entry not refreshed for this long belonged to a dead process
)

// KeyLocks is one lock per key inside this process. The zero value is ready. It is the lock of the in-memory
// store, the queue in front of the file store, and what siblings under one holder take turns on.
type KeyLocks struct {
	mu sync.Mutex
	m  map[string]*gate
}

type gate struct {
	ch chan struct{}
	n  int // holders and waiters; the last one out removes the gate
}

func (l *KeyLocks) Lock(ctx context.Context, key string) (func(), error) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*gate{}
	}
	g := l.m[key]
	if g == nil {
		g = &gate{ch: make(chan struct{}, 1)}
		l.m[key] = g
	}
	g.n++
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if g.n--; g.n == 0 {
			delete(l.m, key)
		}
	}
	t := time.NewTimer(keyWait)
	defer t.Stop()
	select {
	case g.ch <- struct{}{}:
		return sync.OnceFunc(func() { <-g.ch; leave() }), nil
	case <-ctx.Done():
		leave()
		return nil, endedErr(ctx, key)
	case <-t.C:
		leave()
		return nil, waitedOut(ctx, key)
	}
}

// waitedOut is the error when the wait for a key ran out. After the PC sleeps the call's own deadline is overdue
// too, maybe before its timer has fired, and then that is what happened.
func waitedOut(ctx context.Context, key string) *errs.Error {
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		<-ctx.Done()
	}
	if ctx.Err() != nil {
		return endedErr(ctx, key)
	}
	return busyErr(key)
}

func endedErr(ctx context.Context, key string) *errs.Error {
	if ctx.Err() != context.DeadlineExceeded {
		return errs.New("internal_error", "the call was cancelled while it waited for the store key "+strconv.Quote(key), "run it again")
	}
	return errs.New("timeout", "ran out of time waiting for the store key "+strconv.Quote(key), "raise timeout on the action, or find what holds "+strconv.Quote(key)+" for so long")
}

func busyErr(key string) *errs.Error {
	return storeErr("the store key "+strconv.Quote(key)+" is locked by another call",
		"wait and try again; do slow calls before KV(k)...SAVE(k), and take two keys in the same order everywhere")
}

// keyEntry is one line of store-locks.json. Owner tells a process whether the entry is still its own.
type keyEntry struct {
	Owner string `json:"owner"`
	At    int64  `json:"at"` // last refresh, Unix nanoseconds
}

// table runs f on store-locks.json under store.lock, which is held only for this short moment.
func (s *fileStore) table(f func(t map[string]keyEntry) (changed bool)) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	t, err := s.entries()
	if err != nil || !f(t) {
		return err
	}
	return s.write("store-locks.json", t)
}

func (s *fileStore) entries() (map[string]keyEntry, error) {
	raw, err := s.read("store-locks.json")
	t := map[string]keyEntry{}
	for k, v := range raw {
		var e keyEntry
		if json.Unmarshal(v, &e) == nil {
			t[k] = e
		}
	}
	return t, err
}

// Lock takes key for this process, in store-locks.json next to store.json, and refreshes the entry until the
// returned func is called.
func (s *fileStore) Lock(ctx context.Context, key string) (func(), error) {
	deadline := time.Now().Add(keyWait)
	release, err := s.queue.Lock(ctx, key)
	if err != nil {
		return nil, err
	}
	id := rand.Text()
	for {
		taken := false
		if err := s.table(func(t map[string]keyEntry) bool {
			if e, held := t[key]; held && time.Since(time.Unix(0, e.At)) < keyStale {
				return false
			}
			t[key], taken = keyEntry{Owner: id, At: time.Now().UnixNano()}, true
			return true
		}); err != nil {
			release()
			return nil, storeErr("cannot lock the store key "+strconv.Quote(key)+": "+err.Error(), "wait and try again")
		}
		if taken {
			break
		}
		if time.Now().After(deadline) {
			release()
			return nil, waitedOut(ctx, key)
		}
		select {
		case <-ctx.Done():
			release()
			return nil, endedErr(ctx, key)
		case <-time.After(lockRetry):
		}
	}
	s.held.Store(key, id)
	stop, done := make(chan struct{}), make(chan struct{})
	go s.heartbeat(key, id, keyStale/3, stop, done)
	return sync.OnceFunc(func() {
		close(stop)
		<-done
		// if this fails the entry is no longer refreshed, so others clear it after keyStale
		s.table(func(t map[string]keyEntry) bool {
			if t[key].Owner != id {
				return false
			}
			delete(t, key)
			return true
		})
		s.held.Delete(key)
		release()
	}), nil
}

// heartbeat keeps a live lock from looking stale. It ends when stop closes, or when the entry is no longer ours.
func (s *fileStore) heartbeat(key, id string, every time.Duration, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for lost := false; !lost; {
		select {
		case <-stop:
			return
		case <-tick.C:
			s.table(func(t map[string]keyEntry) bool { // an error leaves it to the next tick
				if t[key].Owner != id {
					lost = true
					return false
				}
				t[key] = keyEntry{Owner: id, At: time.Now().UnixNano()}
				return true
			})
		}
	}
}

// stillOwned refuses a write under a key lock that another process took over, say after the machine slept: the
// value was computed from an old read. Call it under store.lock.
func (s *fileStore) stillOwned(k string) error {
	id, ok := s.held.Load(k)
	if !ok {
		return nil
	}
	t, err := s.entries()
	if err != nil || t[k].Owner == id {
		return err
	}
	return storeErr("the lock on the store key "+strconv.Quote(k)+" was lost, so nothing was saved", "run the call again")
}
