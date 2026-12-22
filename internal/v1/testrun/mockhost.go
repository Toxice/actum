// Package testrun runs the `test` blocks of a program against a mock host (spec 5.17).
package testrun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/perms"
	"github.com/toxice/actum/internal/value"
)

// mock is one `mock` line with its value computed: a result, or a failure to raise.
type mock struct {
	kind, pattern string
	val           any
	fail          *errs.Error
}

// MockHost answers every outgoing call from the test's mocks and raises not_mocked for the rest.
// Files are real (spec 5.17), the store is in memory, and Calls lists each call it received, in order.
type MockHost struct {
	Calls []string

	mu    sync.Mutex
	dir   string
	mocks []mock
	files host.Host // real file access
	store *memStore
	now   time.Time
	uuids []string
	next  int
	env   map[string]string
}

func newMockHost(dir string) *MockHost {
	return &MockHost{dir: dir, files: host.NewReal(dir, nil), store: &memStore{m: map[string]json.RawMessage{}}, env: map[string]string{}}
}

func (h *MockHost) record(call string) {
	h.mu.Lock()
	h.Calls = append(h.Calls, call)
	h.mu.Unlock()
}

// find returns the first mock of the kind whose pattern matches. found is false when none does.
func (h *MockHost) find(kind string, match func(pattern string) bool) (m mock, found bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.mocks {
		if m.kind == kind && match(m.pattern) {
			return m, true
		}
	}
	return mock{}, false
}

func notMocked(what, add string) *errs.Error {
	return errs.New("not_mocked", "the test called "+what+" but did not mock it", "add: mock "+add)
}

// glob matches s against a pattern where * matches any run of characters, "/" included.
func glob(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	ok, _ := regexp.MatchString("^"+strings.Join(parts, ".*")+"$", s)
	return ok
}

func (h *MockHost) HTTP(_ context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, errs.New("validation_error", "cannot read the URL "+r.URL, "write the full URL")
	}
	target := "http." + strings.ToLower(r.Method)
	hp := u.Host + u.Path
	h.record(target + " " + hp)
	m, ok := h.find(target, func(p string) bool { return glob(p, hp) })
	if !ok {
		return nil, notMocked(r.Method+" "+hp, fmt.Sprintf("%s %q", target, hp))
	}
	if m.fail != nil {
		return nil, m.fail
	}
	if s, isStr := m.val.(string); isStr {
		return &host.HTTPResponse{Status: 200, Body: []byte(s), ContentType: "text/plain"}, nil
	}
	b, err := value.Marshal(m.val)
	if err != nil {
		return nil, errs.New("type_error", "cannot use this mock value as a body: "+err.Error(), "mock plain data only")
	}
	return &host.HTTPResponse{Status: 200, Body: b, ContentType: "application/json"}, nil
}

func (h *MockHost) Run(_ context.Context, r host.RunRequest) (*host.RunResult, error) {
	base := r.Cmd[strings.LastIndexAny(r.Cmd, `/\`)+1:] // both separators, on every OS
	h.record("run " + base)
	m, ok := h.find("run", func(p string) bool { return perms.ProgName(p) == perms.ProgName(base) })
	if !ok {
		return nil, notMocked("run "+base, fmt.Sprintf("run %q", base))
	}
	if m.fail != nil {
		return nil, m.fail
	}
	o, isObj := m.val.(*value.Object)
	if !isObj {
		return nil, errs.New("type_error", "a run mock needs a record like {code: 0, out: \"\", err: \"\"}", `write mock run "cmd" -> {code: 0, out: "text", err: ""}`)
	}
	res := &host.RunResult{}
	if c, ok := o.Get("code"); ok {
		if n, isInt := c.(int64); isInt {
			res.Code = int(n)
		}
	}
	for _, f := range []struct {
		key string
		dst *[]byte
	}{{"out", &res.Out}, {"err", &res.Err}} {
		if v, ok := o.Get(f.key); ok {
			s, isStr := v.(string)
			if !isStr {
				return nil, errs.New("type_error", "in a run mock, "+f.key+" must be text", `write mock run "cmd" -> {code: 0, out: "text", err: ""}`)
			}
			*f.dst = []byte(s)
		}
	}
	return res, nil
}

func (h *MockHost) LLM(context.Context, host.LLMRequest) (string, error) {
	h.record("llm")
	m, ok := h.find("llm", func(string) bool { return true })
	if !ok {
		return "", notMocked("llm", "llm -> value")
	}
	if m.fail != nil {
		return "", m.fail
	}
	if s, isStr := m.val.(string); isStr {
		return s, nil
	}
	b, err := value.Marshal(m.val)
	return string(b), err
}

func (h *MockHost) MCP(_ context.Context, server, tool string, _ any) (any, error) {
	name := server + "." + tool
	h.record("mcp " + name)
	m, ok := h.find("mcp", func(p string) bool { return p == name })
	if !ok {
		return nil, notMocked("mcp "+name, "mcp "+name+" -> value")
	}
	if m.fail != nil {
		return nil, m.fail
	}
	b, err := value.Marshal(m.val) // a fresh copy per call, so in-place changes never leak into the next call
	if err != nil {
		return nil, errs.New("type_error", "cannot use this mock value: "+err.Error(), "mock plain data only")
	}
	return value.Unmarshal(b)
}

// fileKey makes two spellings of one path equal.
func (h *MockHost) fileKey(p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(h.dir, filepath.FromSlash(p))
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func (h *MockHost) ReadFile(path string) ([]byte, error) {
	key := h.fileKey(path)
	if m, ok := h.find("fs.read", func(p string) bool { return h.fileKey(p) == key }); ok {
		if m.fail != nil {
			return nil, m.fail
		}
		s, isStr := m.val.(string)
		if !isStr {
			return nil, errs.New("type_error", "a fs.read mock must be text", `write mock fs.read "path" -> "text"`)
		}
		return []byte(s), nil
	}
	return h.files.ReadFile(path)
}

func (h *MockHost) WriteFile(path string, b []byte) error { return h.files.WriteFile(path, b) }
func (h *MockHost) ListDir(path string) ([]string, error) { return h.files.ListDir(path) }
func (h *MockHost) Exists(path string) bool               { return h.files.Exists(path) }
func (h *MockHost) Store() host.Store                     { return h.store }

func (h *MockHost) Now() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.now.IsZero() {
		return time.Now()
	}
	return h.now
}

// UUID returns the mocked ids in order, then cycles. Without a mock it makes a real one.
func (h *MockHost) UUID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.uuids) == 0 {
		return host.NewReal(h.dir, nil).UUID()
	}
	id := h.uuids[h.next%len(h.uuids)]
	h.next++
	return id
}

func (h *MockHost) Getenv(name string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.env[name]
	return v, ok
}

// memStore is the per-test store. Values are kept as JSON so a stored record is never shared with the code.
type memStore struct {
	host.KeyLocks // unused by v1, which has no key locks

	mu sync.Mutex
	m  map[string]json.RawMessage
}

func (s *memStore) get(k string) (any, bool, error) {
	raw, ok := s.m[k]
	if !ok {
		return nil, false, nil
	}
	v, err := value.Unmarshal(raw)
	return v, err == nil, err
}

func (s *memStore) put(k string, v any) error {
	b, err := value.Marshal(v)
	if err != nil {
		return errs.New("type_error", "cannot store this value: "+err.Error(), "store plain data only: no functions, no cycles")
	}
	s.m[k] = b
	return nil
}

func (s *memStore) Get(k string) (any, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(k)
}

func (s *memStore) Set(k string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.put(k, v)
}

func (s *memStore) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
	return nil
}

func (s *memStore) Keys(prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sortStrings(out)
	return out, nil
}

func (s *memStore) Update(k string, f func(old any, ok bool) (any, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok, err := s.get(k)
	if err != nil {
		return err
	}
	nv, err := f(old, ok)
	if err != nil {
		return err
	}
	return s.put(k, nv)
}
