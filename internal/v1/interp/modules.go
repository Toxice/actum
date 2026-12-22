package interp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/program"
	"github.com/toxice/actum/internal/value"
)

const (
	snippetMax  = 2048
	maxRedirect = 5
	runDefault  = 60 * time.Second
)

func init() {
	globals["run"] = builtin{1, 2, []string{"stdin", "env", "cwd", "timeout"}, fnRun}
	globals["basic"] = builtin{2, 2, nil, fnBasic}
	httpNamed := []string{"headers", "query", "auth"}
	modules["http"] = map[string]builtin{"request": {2, 3, httpNamed, func(f *frame, a []any, n map[string]any) (any, *errs.Error) {
		m, ok := a[0].(string)
		if !ok {
			return nil, errs.New("type_error", "http.request needs the method as a str, got "+typeOf(a[0]), `write http.request("GET", url)`)
		}
		return f.doHTTP(strings.ToUpper(m), a[1], a[2:], n, true)
	}}}
	for _, m := range []string{"get", "put", "post", "patch", "delete"} {
		method := strings.ToUpper(m)
		modules["http"][m] = builtin{1, 2, httpNamed, func(f *frame, a []any, n map[string]any) (any, *errs.Error) {
			return f.doHTTP(method, a[0], a[1:], n, false)
		}}
	}
	modules["fs"] = map[string]builtin{
		"read":   {1, 1, nil, fnFSRead},
		"write":  {2, 2, nil, fnFSWrite},
		"list":   {1, 1, nil, fnFSList},
		"exists": {1, 1, nil, fnFSExists},
	}
	modules["store"] = map[string]builtin{
		"get":    {1, 2, nil, fnStoreGet},
		"set":    {2, 2, nil, fnStoreSet},
		"update": {2, 3, nil, fnStoreUpdate},
		"delete": {1, 1, nil, fnStoreDelete},
		"keys":   {0, 1, nil, fnStoreKeys},
	}
}

func entryName(p *program.Program) string {
	if p.Entry == nil {
		return "the entry file"
	}
	return filepath.Base(p.Entry.Path)
}

// ---- shared helpers ----

func (f *frame) host() (host.Host, *errs.Error) {
	if f.rt.Host == nil {
		return nil, errs.New("internal_error", "this run has no host for outside calls", "run the file with the actum command, or give the Runtime a host")
	}
	return f.rt.Host, nil
}

func (f *frame) who() string {
	if f.action != nil {
		return "action " + f.action.Name
	}
	return "this script"
}

func (f *frame) denied(what, clause string) *errs.Error {
	return errs.New("permission_denied", f.who()+" may not "+what, "add: "+clause)
}

// dirClause is the allow clause to add for a path: its folder, written relative to the .act file when it can be.
func (f *frame) dirClause(kind, abs string) string {
	dir := filepath.Dir(abs)
	if f.perms.Base != "" {
		if rel, err := filepath.Rel(f.perms.Base, dir); err == nil && !strings.HasPrefix(rel, "..") {
			dir = "./" + rel
			if rel == "." {
				dir = "."
			}
		}
	}
	return fmt.Sprintf("allow %s %q", kind, filepath.ToSlash(dir))
}

// hostErr turns what a host call returned into the error record the language shows.
func (f *frame) hostErr(err error) *errs.Error {
	var ee *errs.Error
	switch {
	case errors.As(err, &ee):
		if ee.Fix == "" {
			ee.Fix = "check the call and try again"
		}
		return ee
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		if e := f.check(); e != nil {
			return e
		}
		return errs.New("timeout", "the call ran out of time", "raise the limit with timeout:, or ask for less")
	}
	return errs.New("internal_error", err.Error(), "report this as a bug in actum")
}

func snippet(b []byte, max int) string {
	if len(b) <= max {
		return strings.ToValidUTF8(string(b), "?")
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return strings.ToValidUTF8(string(b[:cut]), "?") + "...[trimmed]"
}

func strArg(fn, what string, v any) (string, *errs.Error) {
	s, ok := v.(string)
	if !ok {
		return "", errs.New("type_error", fmt.Sprintf("%s needs %s as a str, got %s", fn, what, typeOf(v)), "pass a str")
	}
	return s, nil
}

// revealed is a header or env value: a str or a secret, shown as plain text only to the host.
func revealed(fn, name string, v any) (string, *errs.Error) {
	switch x := v.(type) {
	case value.Secret:
		return x.Reveal(), nil
	case string:
		return x, nil
	case int64, float64, bool:
		return toStr(x), nil
	}
	return "", errs.New("type_error", fmt.Sprintf("%s: %s must be a str or a secret, got %s", fn, name, typeOf(v)), "pass text")
}

func stringMap(fn, what string, v any) (map[string]string, *errs.Error) {
	o, ok := v.(*value.Object)
	if !ok {
		return nil, errs.New("type_error", fmt.Sprintf("%s: %s: needs a record, got %s", fn, what, typeOf(v)), `write {"Name": "value"}`)
	}
	ks, vs := o.Entries()
	out := make(map[string]string, len(ks))
	for i, k := range ks {
		s, err := revealed(fn, what+"."+k, vs[i])
		if err != nil {
			return nil, err
		}
		out[k] = s
	}
	return out, nil
}

// ---- http ----

func fnBasic(_ *frame, a []any, _ map[string]any) (any, *errs.Error) {
	for i, v := range a {
		switch v.(type) {
		case string, value.Secret:
		default:
			return nil, errs.New("type_error", fmt.Sprintf("basic argument %d must be a str or a secret, got %s", i+1, typeOf(v)), "write auth: basic(USER, PASS)")
		}
	}
	o := value.NewObject()
	o.Kind = "basic"
	o.Set("user", a[0])
	o.Set("pass", a[1])
	return o, nil
}

func authHeader(v any) (string, *errs.Error) {
	switch x := v.(type) {
	case value.Secret:
		return "Bearer " + x.Reveal(), nil
	case *value.Object:
		if x.Kind == "basic" {
			u, _ := x.Get("user")
			p, _ := x.Get("pass")
			us, _ := revealed("auth", "user", u)
			ps, _ := revealed("auth", "pass", p)
			return "Basic " + base64.StdEncoding.EncodeToString([]byte(us+":"+ps)), nil
		}
	}
	return "", errs.New("type_error", "auth: needs a secret or basic(USER, PASS), got "+typeOf(v), "declare `secret NAME` and write auth: NAME")
}

// scrubBasic hides the base64 form of user:pass, which a server may echo, when either part is a secret.
func (rt *Runtime) scrubBasic(o *value.Object) {
	u, _ := o.Get("user")
	p, _ := o.Get("pass")
	_, us := u.(value.Secret)
	_, ps := p.(value.Secret)
	if us || ps {
		a, _ := revealed("auth", "user", u)
		b, _ := revealed("auth", "pass", p)
		rt.addScrub(base64.StdEncoding.EncodeToString([]byte(a + ":" + b)))
	}
}

func encodeBody(body []any, headers map[string]string) ([]byte, *errs.Error) {
	if len(body) == 0 || body[0] == nil {
		return nil, nil
	}
	ct := "application/json"
	var b []byte
	switch x := body[0].(type) {
	case string:
		b, ct = []byte(x), "text/plain; charset=utf-8"
	case *value.Object, []any:
		var err error
		if b, err = value.Marshal(x); err != nil {
			return nil, errs.New("type_error", "the body cannot be turned into JSON: "+err.Error(), "send plain values only")
		}
	default:
		return nil, errs.New("type_error", "the body must be a record, list or str, got "+typeOf(x), "wrap the value in a record")
	}
	for k := range headers {
		if strings.EqualFold(k, "content-type") {
			return b, nil
		}
	}
	headers["Content-Type"] = ct
	return b, nil
}

func (f *frame) doHTTP(method string, urlv any, body []any, n map[string]any, raw bool) (any, *errs.Error) {
	us, err := strArg("http."+strings.ToLower(method), "the url", urlv)
	if err != nil {
		return nil, err
	}
	u, perr := url.Parse(us)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errs.New("validation_error", "cannot use "+snippet([]byte(us), 80)+" as an http or https URL", "write the full URL, for example https://api.example.com/items")
	}
	if !f.perms.Host(u.Hostname()) {
		return nil, f.denied("call "+u.Hostname(), `allow net "`+u.Hostname()+`"`)
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	headers := map[string]string{}
	secretHdr := []string{"Authorization"} // headers that must not follow a redirect to another host
	if v, ok := n["headers"]; ok {
		if headers, err = stringMap("http", "headers", v); err != nil {
			return nil, err
		}
		ks, vs := v.(*value.Object).Entries() // stringMap accepted v, so it is a record
		for i, k := range ks {
			if _, isSecret := vs[i].(value.Secret); isSecret {
				secretHdr = append(secretHdr, k)
			}
		}
	}
	if v, ok := n["auth"]; ok {
		a, err := authHeader(v)
		if err != nil {
			return nil, err
		}
		headers["Authorization"] = a
		if o, isObj := v.(*value.Object); isObj && o.Kind == "basic" {
			f.rt.scrubBasic(o)
		}
	}
	if v, ok := n["query"]; ok {
		o, isObj := v.(*value.Object)
		if !isObj {
			return nil, errs.New("type_error", "query: needs a record, got "+typeOf(v), `write query: {"page": 2}`)
		}
		q := u.Query()
		ks, vs := o.Entries()
		for i, k := range ks {
			if _, isSecret := vs[i].(value.Secret); isSecret {
				return nil, errs.New("secret_leak", "query."+k+" would put a secret into the URL", "send it in headers: or auth:")
			}
			if vs[i] != nil {
				s, err := revealed("http", "query."+k, vs[i])
				if err != nil {
					return nil, err
				}
				q.Set(k, s)
			}
		}
		u.RawQuery = q.Encode()
	}
	b, err := encodeBody(body, headers)
	if err != nil {
		return nil, err
	}
	kind := httpWrite // only GET and HEAD are known to be safe to repeat
	switch method {
	case "GET", "HEAD":
		kind = httpRead
	default:
		if f.action != nil && f.action.RetrySafe && !hasHeader(headers, "Idempotency-Key") {
			headers["Idempotency-Key"] = h.UUID() // once per logical call, so every retry reuses it
		}
	}
	var out any
	rerr := f.retry(kind, func(int) error { // one attempt is the whole redirect chain
		v, e, after := f.httpAttempt(h, method, u, headers, secretHdr, b, raw)
		out = v
		if e != nil && after > 0 {
			return &afterErr{e, after}
		}
		if e != nil {
			return e
		}
		return nil
	})
	if rerr != nil && rerr.Status != 0 && out != nil { // raw: out of retries on a transient status, so give back the last response
		return out, nil
	}
	return out, rerr
}

// httpAttempt sends the request and follows its redirects. It returns how long the server asked us to wait, if it did.
func (f *frame) httpAttempt(h host.Host, method string, u *url.URL, headers map[string]string, secretHdr []string, b []byte, raw bool) (any, *errs.Error, time.Duration) {
	var resp *host.HTTPResponse
	for hop := 0; ; hop++ {
		r, e := h.HTTP(f.ctx, host.HTTPRequest{Method: method, URL: u.String(), Headers: headers, Body: b})
		if e != nil {
			return nil, f.hostErr(e), 0
		}
		resp = r
		loc := r.Headers["location"]
		if r.Status < 300 || r.Status > 399 || r.Status == 304 || loc == "" {
			break
		}
		if hop == maxRedirect {
			return nil, errs.New("http_error", fmt.Sprintf("%s %s was redirected more than %d times", method, u.Hostname(), maxRedirect), "check the URL; it may redirect in a loop"), 0
		}
		next, perr := u.Parse(loc)
		if perr != nil || (next.Scheme != "http" && next.Scheme != "https") {
			break
		}
		if !f.perms.Host(next.Hostname()) { // a redirect may not leave the allowed hosts
			return nil, f.denied("follow a redirect to "+next.Hostname(), `allow net "`+next.Hostname()+`"`), 0
		}
		if next.Hostname() != u.Hostname() || (u.Scheme == "https" && next.Scheme == "http") {
			headers = copyWithout(headers, secretHdr...)
		}
		if r.Status != 307 && r.Status != 308 && method != "GET" && method != "HEAD" {
			method, b = "GET", nil
			headers = copyWithout(headers, "Content-Type")
		}
		u = next
	}
	transientStatus := resp.Status == 408 || resp.Status == 425 || resp.Status == 429 || resp.Status >= 500
	if raw && !transientStatus {
		v, e := httpRecord(resp)
		return v, e, 0
	}
	if resp.Status < 200 || resp.Status > 299 || raw {
		e := errs.New("http_error", fmt.Sprintf("%s %s returned %d: %s", method, u.Hostname(), resp.Status, snippet(resp.Body, snippetMax)), httpFix(resp.Status))
		e.Status = resp.Status
		e.Retryable = transientStatus
		var after time.Duration
		if s, err := strconv.Atoi(strings.TrimSpace(resp.Headers["retry-after"])); err == nil && s > 0 {
			after = time.Duration(s) * time.Second
		}
		if raw { // the caller gets the response itself once the retries are used up
			v, _ := httpRecord(resp)
			return v, e, after
		}
		return nil, e, after
	}
	v, e := parseBody(resp)
	return v, e, 0
}

func hasHeader(m map[string]string, name string) bool {
	for k := range m {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

func copyWithout(m map[string]string, keys ...string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		drop := false
		for _, key := range keys {
			drop = drop || strings.EqualFold(k, key)
		}
		if !drop {
			out[k] = v
		}
	}
	return out
}

func httpFix(status int) string {
	switch {
	case status == 401 || status == 403:
		return "check that the key or token is set and valid, and that it may use this endpoint"
	case status == 404:
		return "check the URL and the ids in it"
	case status == 429 || status >= 500:
		return "the service is busy or failing; wait and try again, or add retry N to the action"
	}
	return "read the response text in the message, then check the URL, the body and the headers"
}

// parseBody gives a record, list or scalar for a JSON response, else the text.
func parseBody(r *host.HTTPResponse) (any, *errs.Error) {
	if !strings.Contains(strings.ToLower(r.ContentType), "json") {
		return strings.ToValidUTF8(string(r.Body), "?"), nil
	}
	if len(strings.TrimSpace(string(r.Body))) == 0 {
		return nil, nil
	}
	v, err := value.Unmarshal(r.Body)
	if err != nil {
		return nil, errs.New("validation_error", "the response says it is JSON but is not: "+err.Error()+" (starts: "+snippet(r.Body, 80)+")", "check that the URL is the API endpoint and not a web page")
	}
	return v, nil
}

func httpRecord(r *host.HTTPResponse) (any, *errs.Error) {
	body, err := parseBody(r)
	if err != nil {
		return nil, err
	}
	hs := value.NewObject()
	keys := make([]string, 0, len(r.Headers))
	for k := range r.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		hs.Set(k, r.Headers[k])
	}
	o := value.NewObject()
	o.Set("status", int64(r.Status))
	o.Set("headers", hs)
	o.Set("body", body)
	return o, nil
}

// ---- run ----

func fnRun(f *frame, a []any, n map[string]any) (any, *errs.Error) {
	cmd, err := strArg("run", "the program", a[0])
	if err != nil {
		return nil, err
	}
	if !f.perms.Cmd(cmd) {
		name := filepath.Base(strings.ReplaceAll(cmd, `\`, "/"))
		clause := strings.TrimSuffix(name, filepath.Ext(name))
		if strings.ContainsAny(cmd, `/\`) { // a program given by path needs that path in the allow
			clause = filepath.ToSlash(cmd)
		}
		return nil, f.denied("run "+name, `allow run "`+clause+`"`)
	}
	req := host.RunRequest{Cmd: cmd}
	if len(a) == 2 {
		list, ok := a[1].([]any)
		if !ok {
			return nil, errs.New("type_error", "run needs the arguments as a list, got "+typeOf(a[1]), `write run("git", ["status"])`)
		}
		for _, x := range list {
			switch x.(type) {
			case string, int64, float64, bool:
				req.Args = append(req.Args, toStr(x))
			default:
				return nil, errs.New("type_error", "a run argument must be a str or a number, got "+typeOf(x), "a secret can only go to env:")
			}
		}
	}
	if v, ok := n["stdin"]; ok && v != nil {
		s, err := strArg("run", "stdin:", v)
		if err != nil {
			return nil, err
		}
		req.Stdin = []byte(s)
	}
	if v, ok := n["env"]; ok {
		if req.Env, err = stringMap("run", "env", v); err != nil {
			return nil, err
		}
	}
	if v, ok := n["cwd"]; ok {
		s, err := strArg("run", "cwd:", v)
		if err != nil {
			return nil, err
		}
		req.Cwd = f.perms.Abs(s)
	}
	limit := runDefault
	if v, ok := n["timeout"]; ok {
		if limit, ok = v.(time.Duration); !ok || limit <= 0 {
			return nil, errs.New("type_error", "timeout: needs a duration such as 30s", "write timeout: 30s")
		}
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	var res *host.RunResult
	if rerr := f.retry(runCall, func(int) error {
		cctx, cancel := context.WithTimeout(f.ctx, limit)
		defer cancel()
		r, e := h.Run(cctx, req)
		if e != nil {
			if errors.Is(e, context.DeadlineExceeded) && f.ctx.Err() == nil { // this call's own limit, not the action's
				return errs.New("timeout", "run "+filepath.Base(cmd)+" ran out of time (limit "+value.FormatDuration(limit)+")", "raise the limit with timeout: 2m, or make the work smaller")
			}
			return f.hostErr(e)
		}
		res = r
		if r.Code == 0 {
			return nil
		}
		tail := r.Err
		if len(tail) > snippetMax {
			tail = tail[len(tail)-snippetMax:]
		}
		fe := errs.New("run_failed", fmt.Sprintf("%s exited with code %d: %s", filepath.Base(cmd), r.Code, strings.ToValidUTF8(strings.TrimSpace(string(tail)), "?")), "read the program's error text above, then check its arguments and input")
		fe.Retryable = r.Code > 125 || r.Code < 0 // 1-125 is the program's own verdict; above that, or a negative code (a signal-killed child on Unix), it was killed or could not start
		return fe
	}); rerr != nil {
		return nil, rerr
	}
	o := value.NewObject()
	o.Kind = "run"
	o.Set("code", int64(res.Code))
	o.Set("out", strings.ToValidUTF8(string(res.Out), "?"))
	o.Set("err", strings.ToValidUTF8(string(res.Err), "?"))
	return o, nil
}

func (f *frame) runJSON(o *value.Object) (any, *errs.Error) {
	out, _ := o.Get("out")
	s, _ := out.(string)
	v, err := value.Unmarshal([]byte(s))
	if err != nil {
		return nil, f.rt.scrub(errs.New("validation_error", "the program's output is not JSON: "+err.Error()+" (starts: "+snippet([]byte(s), 80)+")", "check that the program prints JSON only, or read .out as text"))
	}
	return v, nil
}

// ---- fs ----

func (f *frame) path(fn string, v any, write bool) (string, *errs.Error) {
	p, err := strArg(fn, "the path", v)
	if err != nil {
		return "", err
	}
	abs := f.perms.Abs(p)
	if write && !f.perms.CanWrite(p) {
		return "", f.denied("write "+filepath.ToSlash(p), f.dirClause("write", abs))
	}
	if !write && !f.perms.CanRead(p) {
		return "", f.denied("read "+filepath.ToSlash(p), f.dirClause("read", abs))
	}
	return abs, nil
}

func fnFSRead(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	p, err := f.path("fs.read", a[0], false)
	if err != nil {
		return nil, err
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	b, e := h.ReadFile(p)
	if e != nil {
		return nil, f.hostErr(e)
	}
	return strings.ToValidUTF8(string(b), "?"), nil
}

func fnFSWrite(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	p, err := f.path("fs.write", a[0], true)
	if err != nil {
		return nil, err
	}
	text, err := strArg("fs.write", "the text", a[1])
	if err != nil {
		return nil, err
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	if e := h.WriteFile(p, []byte(text)); e != nil {
		return nil, f.hostErr(e)
	}
	return nil, nil
}

func fnFSList(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	p, err := f.path("fs.list", a[0], false)
	if err != nil {
		return nil, err
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	names, e := h.ListDir(p)
	if e != nil {
		return nil, f.hostErr(e)
	}
	sort.Strings(names)
	out := make([]any, len(names))
	for i, s := range names {
		out[i] = s
	}
	return out, nil
}

func fnFSExists(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	p, err := f.path("fs.exists", a[0], false)
	if err != nil {
		return nil, err
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	return h.Exists(p), nil
}

// ---- store ----

type inStoreUpdate struct{}

func (f *frame) store(fn string, key any) (host.Store, string, *errs.Error) {
	if !f.perms.Store {
		return nil, "", f.denied("use the store", "allow store")
	}
	if f.ctx.Value(inStoreUpdate{}) != nil {
		return nil, "", errs.New("validation_error", fn+" cannot run inside a store.update lambda: the store is locked while it runs", "read other keys before store.update, then use them inside the lambda")
	}
	h, err := f.host()
	if err != nil {
		return nil, "", err
	}
	k := ""
	if key != nil {
		if k, err = strArg(fn, "the key", key); err != nil {
			return nil, "", err
		}
	}
	return h.Store(), k, nil
}

func fnStoreGet(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	st, k, err := f.store("store.get", a[0])
	if err != nil {
		return nil, err
	}
	v, ok, e := st.Get(k)
	if e != nil {
		return nil, f.hostErr(e)
	}
	if !ok && len(a) == 2 {
		return a[1], nil
	}
	return v, nil
}

func fnStoreSet(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	st, k, err := f.store("store.set", a[0])
	if err != nil {
		return nil, err
	}
	if e := st.Set(k, a[1]); e != nil {
		return nil, f.hostErr(e)
	}
	return nil, nil
}

func fnStoreDelete(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	st, k, err := f.store("store.delete", a[0])
	if err != nil {
		return nil, err
	}
	if e := st.Delete(k); e != nil {
		return nil, f.hostErr(e)
	}
	return nil, nil
}

func fnStoreKeys(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	var prefix any
	if len(a) == 1 {
		prefix = a[0]
	}
	st, p, err := f.store("store.keys", prefix)
	if err != nil {
		return nil, err
	}
	ks, e := st.Keys(p)
	if e != nil {
		return nil, f.hostErr(e)
	}
	out := make([]any, len(ks))
	for i, s := range ks {
		out[i] = s
	}
	return out, nil
}

// fnStoreUpdate runs the lambda under the store's lock, so two writers never lose an update.
// The lambda must not call store itself (it would wait for the lock it is already inside): the ctx marks it, so
// a fn or action called from the lambda is caught too.
func fnStoreUpdate(f *frame, a []any, _ map[string]any) (any, *errs.Error) {
	st, k, err := f.store("store.update", a[0])
	if err != nil {
		return nil, err
	}
	fn, err := argFn("update", a[1])
	if err != nil {
		return nil, err
	}
	var def any
	if len(a) == 3 {
		def = a[2]
	}
	var result any
	var inner *errs.Error
	g := *f
	g.ctx = context.WithValue(f.ctx, inStoreUpdate{}, true)
	e := st.Update(k, func(old any, ok bool) (any, error) {
		if !ok {
			old = def
		}
		nv, ierr := g.callFunc(fn, []any{old}, nil)
		if ierr != nil {
			inner = ierr
			return nil, ierr
		}
		result = nv
		return nv, nil
	})
	if inner != nil {
		return nil, inner
	}
	if e != nil {
		return nil, f.hostErr(e)
	}
	return result, nil
}

// ---- llm ----

const (
	llmKeyName   = "ANTHROPIC_API_KEY"
	llmDefault   = "claude-haiku-5-5"
	llmMaxTokens = 1024
)

func init() {
	modules["llm"] = map[string]builtin{"ask": {1, 1, []string{"as", "model", "system", "max_tokens"}, fnLLMAsk}}
}

func fnLLMAsk(f *frame, a []any, n map[string]any) (any, *errs.Error) {
	prompt, err := strArg("llm.ask", "the prompt", a[0])
	if err != nil {
		return nil, err
	}
	if !f.perms.LLM {
		return nil, f.denied("call the LLM", "allow llm")
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	key, ok := f.rt.Secrets[llmKeyName]
	if !ok {
		return nil, errs.New("missing_secret", "the secret "+llmKeyName+" is not set", "set "+llmKeyName+" in the environment or in .env next to "+entryName(f.rt.Prog))
	}
	req := host.LLMRequest{Prompt: prompt, MaxTokens: llmMaxTokens, APIKey: key, Model: llmDefault}
	if m, ok := h.Getenv("ACTUM_MODEL"); ok && m != "" {
		req.Model = m
	}
	for _, o := range []struct {
		name string
		dst  *string
	}{{"model", &req.Model}, {"system", &req.System}} {
		if v, ok := n[o.name]; ok && v != nil {
			if *o.dst, err = strArg("llm.ask", o.name+":", v); err != nil {
				return nil, err
			}
		}
	}
	if v, ok := n["max_tokens"]; ok && v != nil {
		if i, isInt := v.(int64); !isInt || i < 1 {
			return nil, errs.New("type_error", "max_tokens: needs a positive int, got "+typeOf(v), "write max_tokens: 500")
		} else {
			req.MaxTokens = int(i)
		}
	}
	var t types.Type
	wrap := false // a Messages tool takes an object, so any other shape travels as {"value": ...}
	if v, ok := n["as"]; ok && v != nil {
		if t, ok = v.(types.Type); !ok {
			return nil, errs.New("type_error", "as: needs a type, got "+typeOf(v), "write as: Row or as: list<Row>")
		}
		req.Schema = types.JSONSchema(t)
		if req.Schema["type"] != "object" {
			wrap = true
			req.Schema = map[string]any{"type": "object", "properties": map[string]any{"value": req.Schema}, "required": []string{"value"}}
		}
	}
	for attempt := 0; ; attempt++ {
		var raw string
		if rerr := f.retry(llmCall, func(int) error {
			s, e := h.LLM(f.ctx, req)
			raw = s
			return e
		}); rerr != nil {
			return nil, f.rt.scrub(rerr)
		}
		if t == nil {
			return raw, nil
		}
		v, verr := decodeAs(t, raw, wrap)
		if verr == nil {
			return v, nil
		}
		if attempt == 1 { // the one automatic retry is used up
			return nil, f.rt.scrub(errs.New("llm_error", "the model's answer does not match "+t.String()+" after one retry: "+verr.Message, "ask for something simpler, loosen the type, or use a stronger model: model:"))
		}
		req.Prompt = prompt + "\n\nYour previous answer was:\n" + raw + "\n\nIt was rejected: " + verr.Message + "\nAnswer again and fix that."
	}
}

func decodeAs(t types.Type, raw string, wrap bool) (any, *errs.Error) {
	v, err := value.Unmarshal([]byte(raw))
	if err != nil {
		return nil, errs.New("validation_error", "the answer is not JSON: "+err.Error(), "answer with JSON only")
	}
	if wrap {
		o, ok := v.(*value.Object)
		if ok {
			v, _ = o.Get("value")
		}
		if !ok || v == nil {
			return nil, errs.New("validation_error", `the answer has no "value" field`, `put the answer in {"value": ...}`)
		}
	}
	return types.Validate(t, v, "$")
}

// ---- mcp ----

// callMCP runs name.tool(args) for an `mcp name = ...` declaration. It gives the host the server's address and
// the revealed token through the context, because the Host interface only carries the server name.
func (f *frame) callMCP(d *ast.MCPDecl, tool string, args []any, named []namedVal) (any, *errs.Error) {
	call := d.Name + "." + tool
	if len(named) > 0 || len(args) > 1 {
		return nil, errs.New("type_error", call+" takes one record of arguments", "write "+call+"({name: value}), with no named arguments")
	}
	if !contains(f.perms.MCP, d.Name) {
		return nil, f.denied("call mcp server "+d.Name, `allow mcp "`+d.Name+`"`)
	}
	var a any
	if len(args) == 1 && args[0] != nil {
		if _, ok := args[0].(*value.Object); !ok {
			return nil, errs.New("type_error", call+" needs its arguments as a record, got "+typeOf(args[0]), "write "+call+"({name: value})")
		}
		a = args[0]
	}
	h, herr := f.host()
	if herr != nil {
		return nil, herr
	}
	srv := host.MCPServer{Kind: d.Kind, Target: d.Target}
	if d.Auth != "" {
		tok, ok := f.rt.Secrets[d.Auth]
		if !ok {
			return nil, errs.New("missing_secret", "the secret "+d.Auth+" is not set", "set "+d.Auth+" in the environment or in .env next to "+entryName(f.rt.Prog))
		}
		srv.Token = tok
	}
	ctx := host.WithMCPServer(f.ctx, srv)
	var out any
	if rerr := f.retry(mcpCall, func(int) error {
		v, e := h.MCP(ctx, d.Name, tool, a)
		out = v
		return e
	}); rerr != nil {
		return nil, f.rt.scrub(rerr)
	}
	if text, ok := out.(string); ok { // v1 reads JSON text as a value
		if v, err := value.Unmarshal([]byte(text)); err == nil {
			return v, nil
		}
	}
	return out, nil
}
