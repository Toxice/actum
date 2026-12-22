package testrun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/value"
)

// mock is one `mock` line with its value computed: a result, or a failure to raise.
type mock struct {
	target, pattern string
	val             any
	fail            *errs.Error
}

// MockHost answers every outside call from the test's mocks and raises not_mocked for the rest.
// The store is in memory, and Calls lists each call it received, in order.
type MockHost struct {
	Calls []string

	mu    sync.Mutex
	mocks []mock
	store *memStore
	now   time.Time
	uuids []string
	next  int
}

func newMockHost() *MockHost {
	return &MockHost{store: &memStore{m: map[string]json.RawMessage{}, fail: map[string]*errs.Error{}}}
}

// find records the call and returns the first mock of the target whose pattern matches.
func (h *MockHost) find(target, name string) (mock, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Calls = append(h.Calls, strings.TrimSpace(target+" "+name))
	for _, m := range h.mocks {
		if m.target == target && glob(m.pattern, name) {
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

// Unmocked is what the NOW and UUID steps ask before they call Now or UUID, which cannot fail.
func (h *MockHost) Unmocked(step string) *errs.Error {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.mocks, func(m mock) bool { return m.target == step })
	if i < 0 {
		example := `"2026-01-01T09:00:00Z"`
		if step == "UUID" {
			example = `["id-1", "id-2"]`
		}
		return notMocked(step, step+" = "+example)
	}
	return h.mocks[i].fail
}

// Ordered makes map run its items one at a time, so that mocked ids are handed out in item order.
func (h *MockHost) Ordered() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.uuids) > 1
}

func (h *MockHost) HTTP(_ context.Context, r host.HTTPRequest) (*host.HTTPResponse, error) {
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, errs.New("validation_error", "cannot read the URL "+r.URL, "write the full URL")
	}
	at := u.Host + u.Path
	m, ok := h.find(r.Method, at)
	if !ok {
		return nil, notMocked(r.Method+" "+at, fmt.Sprintf("%s %s = {...}", r.Method, strconv.Quote(at)))
	}
	if m.fail != nil {
		return nil, m.fail
	}
	if s, isStr := m.val.(string); isStr {
		return &host.HTTPResponse{Status: 200, Body: []byte(s), ContentType: "text/plain"}, nil
	}
	b, merr := value.Marshal(m.val) // a fresh copy per call
	if merr != nil {
		return nil, errs.New("type_error", "cannot use this mock value as a body: "+merr.Error(), "mock plain data only")
	}
	return &host.HTTPResponse{Status: 200, Body: b, ContentType: "application/json"}, nil
}

// The steps below are built in later tasks, which give them their mocks.
func later(what string) error { return notMocked(what, what) }

func (h *MockHost) Run(context.Context, host.RunRequest) (*host.RunResult, error) {
	return nil, later("RUN")
}
func (h *MockHost) LLM(context.Context, host.LLMRequest) (string, error) { return "", later("LLM") }
func (h *MockHost) MCP(context.Context, string, string, any) (any, error) {
	return nil, later("TOOL")
}
func (h *MockHost) ReadFile(string) ([]byte, error) { return nil, later("READ") }
func (h *MockHost) WriteFile(string, []byte) error  { return later("WRITE") }
func (h *MockHost) ListDir(string) ([]string, error) {
	return nil, later("READ")
}
func (h *MockHost) Exists(string) bool { return false }
func (h *MockHost) Store() host.Store  { return h.store }

func (h *MockHost) Now() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

// UUID returns the mocked ids in order, then starts again.
func (h *MockHost) UUID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.uuids) == 0 {
		return ""
	}
	id := h.uuids[h.next%len(h.uuids)]
	h.next++
	return id
}

// Getenv gives nothing: a test sees only the secrets and settings it mocks, never the machine's.
func (h *MockHost) Getenv(string) (string, bool) { return "", false }

// memStore is the per-test store. Values are kept as JSON so a stored record is never shared with the code.
type memStore struct {
	host.KeyLocks // the same locking as the file store, inside one process

	mu   sync.Mutex
	m    map[string]json.RawMessage
	fail map[string]*errs.Error // mock KV "key" fails "code"
}

func (s *memStore) get(k string) (any, bool, error) {
	if e := s.fail[k]; e != nil {
		c := *e
		return nil, false, &c
	}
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
		return errs.New("type_error", "cannot store this value: "+err.Error(), "store plain data only")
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
	slices.Sort(out)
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
