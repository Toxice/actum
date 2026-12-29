package testrun

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/perms"
	"github.com/toxice/ostio-cli/internal/value"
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
	dir   string            // relative paths of READ and WRITE mocks start here
	files map[string]string // what WRITE wrote
	now   time.Time
	uuids []string
	next  int
}

func newMockHost(dir string) *MockHost {
	return &MockHost{dir: dir, files: map[string]string{}, store: &memStore{m: map[string]json.RawMessage{}, fail: map[string]*errs.Error{}}}
}

// find records the call and returns the first mock of the target whose pattern matches.
func (h *MockHost) find(target, name string) (mock, bool) {
	return h.findBy(target, name, func(pattern string) bool { return glob(pattern, name) })
}

func (h *MockHost) findBy(target, name string, match func(pattern string) bool) (mock, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Calls = append(h.Calls, strings.TrimSpace(target+" "+name))
	for _, m := range h.mocks {
		if m.target == target && match(m.pattern) {
			return m, true
		}
	}
	return mock{}, false
}

func notMocked(what, add string) *errs.Error {
	return errs.New("not_mocked", "the test called "+what+" but did not mock it", "add: mock "+add)
}

var percent = regexp.MustCompile(`%[0-9a-fA-F]{2}`)

func upperHex(s string) string { return percent.ReplaceAllStringFunc(s, strings.ToUpper) }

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
	// the path is read decoded, except that a "/" or "%" which was sent encoded stays so: it is not a separator
	parts := strings.Split(u.EscapedPath(), "/")
	for i, part := range parts {
		if d, err := url.PathUnescape(part); err == nil {
			parts[i] = strings.NewReplacer("%", "%25", "/", "%2F").Replace(d)
		}
	}
	at, sent := u.Host+strings.Join(parts, "/"), u.Host+u.EscapedPath()
	sent = upperHex(sent)
	m, ok := h.findBy(r.Method, at, func(pattern string) bool {
		pattern = upperHex(pattern) // %2f and %2F are the same
		return glob(pattern, at) || glob(pattern, sent)
	})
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

// Run answers a mocked program: text is its stdout, any other value is stdout as JSON. A mock names the
// program the way allow does.
func (h *MockHost) Run(_ context.Context, r host.RunRequest) (*host.RunResult, error) {
	prog := func(p string) string { return perms.ProgName(path.Base(strings.ReplaceAll(p, `\`, "/"))) }
	name := prog(r.Cmd)
	m, ok := h.findBy("RUN", name, func(pattern string) bool { return glob(prog(pattern), name) })
	if !ok {
		return nil, notMocked("RUN "+name, "RUN "+strconv.Quote(name)+` = "..."`)
	}
	if m.fail != nil {
		return nil, m.fail
	}
	out, isStr := m.val.(string)
	if !isStr {
		b, err := value.Marshal(m.val)
		if err != nil {
			return nil, errs.New("type_error", "cannot use this mock value as output: "+err.Error(), "mock plain data only")
		}
		out = string(b)
	}
	return &host.RunResult{Out: []byte(out)}, nil
}

// LLM answers with the mocked value: text as it is, anything else as JSON, which is what a shaped answer is.
func (h *MockHost) LLM(_ context.Context, q host.LLMRequest) (string, error) {
	m, ok := h.find("LLM", "")
	if !ok {
		return "", notMocked("LLM", "LLM = ...")
	}
	if m.fail != nil {
		return "", m.fail
	}
	if s, isStr := m.val.(string); isStr && (q.Schema == nil || json.Valid([]byte(s))) {
		return s, nil
	}
	b, err := value.Marshal(m.val)
	if err != nil {
		return "", errs.New("type_error", "cannot use this mock value: "+err.Error(), "mock plain data only")
	}
	return string(b), nil
}

// MCP answers a mocked tool: a text stands for the tool's text, any other value for its structured content.
func (h *MockHost) MCP(_ context.Context, server, tool string, _ any) (any, error) {
	name := server + "/" + tool
	m, ok := h.find("TOOL", name)
	if !ok {
		return nil, notMocked("TOOL "+name, "TOOL "+strconv.Quote(name)+" = ...")
	}
	if m.fail != nil {
		return nil, m.fail
	}
	b, err := value.Marshal(m.val) // a fresh copy per call
	if err != nil {
		return nil, errs.New("type_error", "cannot use this mock value: "+err.Error(), "mock plain data only")
	}
	return value.Unmarshal(b)
}

// Ask answers a mocked agent, named by its host, or a connected one by its whole target: a text is its text, any other value its data part.
func (h *MockHost) Ask(_ context.Context, q host.AskRequest) (any, error) {
	name := q.Peer
	if name == "" {
		u, err := url.Parse(q.URL)
		if err != nil {
			return nil, errs.New("validation_error", "cannot read the agent's URL", "write the full URL")
		}
		name = u.Host
	}
	m, ok := h.find("ASK", name)
	if !ok {
		return nil, notMocked("ASK "+name, "ASK "+strconv.Quote(name)+` = "..."`)
	}
	if m.fail != nil {
		return nil, m.fail
	}
	if s, isStr := m.val.(string); isStr && !q.Raw {
		return s, nil
	}
	b, merr := value.Marshal(m.val) // a fresh copy per call
	if merr != nil {
		return nil, errs.New("type_error", "cannot use this mock value: "+merr.Error(), "mock plain data only")
	}
	if !q.Raw && !q.WantData {
		return string(b), nil
	}
	return value.Unmarshal(b)
}

// fileKey makes two spellings of one path equal.
func (h *MockHost) fileKey(p string) string {
	p = filepath.FromSlash(strings.ReplaceAll(p, `\`, "/"))
	if !filepath.IsAbs(p) {
		p = filepath.Join(h.dir, p)
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// file finds the mock of a READ or WRITE of p, and gives the name to show for p.
func (h *MockHost) file(target, p string) (mock, string, bool) {
	key := h.fileKey(p)
	name := p
	if rel, err := filepath.Rel(h.dir, p); err == nil {
		name = filepath.ToSlash(rel)
	}
	m, ok := h.findBy(target, name, func(pattern string) bool { return glob(h.fileKey(pattern), key) })
	return m, name, ok
}

// ReadFile gives what the test wrote earlier, else the mock. A test never reads the real disk.
func (h *MockHost) ReadFile(p string) ([]byte, error) {
	m, name, ok := h.file("READ", p)
	h.mu.Lock()
	text, written := h.files[h.fileKey(p)]
	h.mu.Unlock()
	switch {
	case ok && m.fail != nil:
		return nil, m.fail
	case written:
		return []byte(text), nil
	case !ok:
		return nil, notMocked("READ "+name, "READ "+strconv.Quote(name)+` = "..."`)
	}
	s, isStr := m.val.(string)
	if !isStr {
		return nil, errs.New("type_error", "a READ mock must be text", `write mock READ "path" = "text"`)
	}
	return []byte(s), nil
}

func (h *MockHost) WriteFile(p string, b []byte) error {
	m, name, ok := h.file("WRITE", p)
	switch {
	case !ok:
		return notMocked("WRITE "+name, "WRITE "+strconv.Quote(name))
	case m.fail != nil:
		return m.fail
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[h.fileKey(p)] = string(b)
	return nil
}

func (h *MockHost) Store() host.Store { return h.store }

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

// GRPC answers a mocked method, named "host/pkg.Service/Method" with or without the port.
func (h *MockHost) GRPC(_ context.Context, r host.GRPCRequest) (any, error) {
	method := "/" + r.Service + "/" + r.Method
	hostname, _, err := net.SplitHostPort(r.Addr)
	if err != nil {
		hostname = r.Addr
	}
	m, ok := h.findBy("GRPC", hostname+method, func(pattern string) bool { return glob(pattern, hostname+method) || glob(pattern, r.Addr+method) })
	if !ok {
		return nil, notMocked("GRPC "+hostname+method, "GRPC "+strconv.Quote(hostname+method)+" = {...}")
	}
	if err := host.CheckGRPC(r); err != nil { // the request, as the real call checks it
		return nil, err
	}
	if m.fail != nil {
		return nil, m.fail
	}
	b, merr := value.Marshal(m.val) // a fresh copy per call
	if merr != nil {
		return nil, errs.New("type_error", "cannot use this mock value: "+merr.Error(), "mock plain data only")
	}
	return value.Unmarshal(b)
}
