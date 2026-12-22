package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/value"
)

const (
	lockRetry = 20 * time.Millisecond
	lockWait  = 5 * time.Second
	lockStale = 30 * time.Second
)

// fileStore is dataDir/store.json guarded by dataDir/store.lock, so several processes may share it (spec 5.8).
// shortcut: one JSON file, rewritten whole on each change; move to SQLite or bbolt past a few MB.
type fileStore struct {
	dir   string
	queue KeyLocks // one waiter per key and process goes to the lock table
	held  sync.Map // key -> owner id of the lock this process holds
}

func (s *fileStore) lock() (func(), error) {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, storeErr("cannot create the data folder "+s.dir+": "+err.Error(), "check that the folder is writable, or set ACTUM_DATA_DIR")
	}
	path := filepath.Join(s.dir, "store.lock")
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if st, serr := os.Stat(path); serr == nil && time.Since(st.ModTime()) > lockStale {
			if os.Remove(path) == nil { // left behind by a process that died
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, storeErr("the store is locked by another process", "wait and try again; if no other actum is running, delete "+path)
		}
		time.Sleep(lockRetry)
	}
}

func storeErr(msg, fix string) *errs.Error {
	e := errs.New("internal_error", msg, fix)
	e.Retryable = true
	return e
}

// read is a JSON object file of the data folder; a missing or empty file is an empty object.
func (s *fileStore) read(name string) (map[string]json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if os.IsNotExist(err) || (err == nil && len(bytes.TrimSpace(b)) == 0) {
		return m, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		return nil, storeErr(name+" cannot be read: "+err.Error(), "fix or delete "+filepath.Join(s.dir, name))
	}
	return m, nil
}

// write replaces a file of the data folder in one step.
func (s *fileStore) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return storeErr("cannot write the store: "+err.Error(), "report this as a bug in actum")
	}
	tmp, err := os.CreateTemp(s.dir, "store-*.tmp")
	if err != nil {
		return storeErr("cannot write the store: "+err.Error(), "check that the data folder is writable")
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return storeErr("cannot write the store: "+errors.Join(werr, cerr).Error(), "check the free disk space")
	}
	dst := filepath.Join(s.dir, name)
	for i := 0; ; i++ { // on Windows a virus scanner can hold the file for a moment
		if err = os.Rename(tmp.Name(), dst); err == nil {
			return nil
		}
		if i == 4 {
			os.Remove(tmp.Name())
			return storeErr("cannot replace "+name+": "+err.Error(), "check that the file is not open in another program")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// do runs f on the current contents under the lock; changed says whether to write the result back.
func (s *fileStore) do(f func(m map[string]json.RawMessage) (changed bool, err error)) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	m, err := s.read("store.json")
	if err != nil {
		return err
	}
	changed, err := f(m)
	if err != nil || !changed {
		return err
	}
	return s.write("store.json", m)
}

func encode(v any) (json.RawMessage, error) {
	b, err := value.Marshal(v)
	if err != nil {
		return nil, errs.New("type_error", "cannot store this value: "+err.Error(), "store plain data only: no functions, no cycles")
	}
	return b, nil
}

func (s *fileStore) Get(k string) (v any, ok bool, err error) {
	err = s.do(func(m map[string]json.RawMessage) (bool, error) {
		raw, found := m[k]
		if !found {
			return false, nil
		}
		v, err = value.Unmarshal(raw)
		ok = err == nil
		return false, err
	})
	return
}

func (s *fileStore) Set(k string, v any) error {
	raw, err := encode(v)
	if err != nil {
		return err
	}
	return s.do(func(m map[string]json.RawMessage) (bool, error) {
		if err := s.stillOwned(k); err != nil {
			return false, err
		}
		m[k] = raw
		return true, nil
	})
}

func (s *fileStore) Delete(k string) error {
	return s.do(func(m map[string]json.RawMessage) (bool, error) {
		_, had := m[k]
		delete(m, k)
		return had, nil
	})
}

func (s *fileStore) Keys(prefix string) (out []string, err error) {
	err = s.do(func(m map[string]json.RawMessage) (bool, error) {
		for k := range m {
			if strings.HasPrefix(k, prefix) {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return false, nil
	})
	return
}

// Update reads, calls f and writes under one lock. If f returns an error nothing is written.
func (s *fileStore) Update(k string, f func(old any, ok bool) (any, error)) error {
	return s.do(func(m map[string]json.RawMessage) (bool, error) {
		var old any
		raw, found := m[k]
		if found {
			var err error
			if old, err = value.Unmarshal(raw); err != nil {
				return false, err
			}
		}
		nv, err := f(old, found)
		if err != nil {
			return false, err
		}
		if m[k], err = encode(nv); err != nil {
			return false, err
		}
		return true, nil
	})
}
