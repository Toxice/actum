package interp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/value"
)

const (
	snippetMax  = 2048
	maxRedirect = 5
)

func init() {
	for _, verb := range []string{"GET", "HEAD", "OPTIONS", "DELETE", "POST", "PUT", "PATCH"} {
		effects[verb] = httpStep
	}
}

// request is one HTTP step after its arguments and options are read.
type request struct {
	method  string
	url     *url.URL
	headers map[string]string
	secret  []string // headers that must not follow a redirect to another host
	body    []byte
	raw     bool
	limit   time.Duration // the api block's timeout
}

// secretValue evaluates x, which may name a secret directly: only auth, header and env read it.
func (f *frame) secretValue(x ast.Expr) (any, *errs.Error) {
	r, ok := x.(*ast.Ref)
	if !ok || len(r.Path) > 0 || !f.rt.Prog.Secrets[r.Name] {
		return f.eval(x)
	}
	v, err := f.rt.secret(r.Name)
	if err != nil {
		return nil, place(err, r.Pos)
	}
	return value.NewSecret(r.Name, v), nil
}

// plain is a header or env value as text; a secret is revealed only here, on its way to the host.
func plain(what string, v any) (string, *errs.Error) {
	switch x := v.(type) {
	case value.Secret:
		return x.Reveal(), nil
	case string:
		return x, nil
	case int64, float64, bool:
		return toStr(x), nil
	}
	return "", errs.New("type_error", what+" must be a str or a secret, got "+typeOf(v), "pass text")
}

// authorization is the Authorization header for auth(SECRET) or auth(basic(U, P)).
func (f *frame) authorization(x ast.Expr) (string, *errs.Error) {
	if c, ok := x.(*ast.Chain); ok && len(c.Steps) == 0 {
		x = c.Head
	}
	if s, ok := x.(*ast.Step); ok && s.Name == "basic" && len(s.Args) == 2 {
		var part [2]string
		hidden := false
		for i, a := range s.Args {
			v, err := f.secretValue(a.Value)
			if err != nil {
				return "", err
			}
			_, secret := v.(value.Secret)
			hidden = hidden || secret
			if part[i], err = plain("basic()", v); err != nil {
				return "", err
			}
		}
		token := base64.StdEncoding.EncodeToString([]byte(part[0] + ":" + part[1]))
		if hidden {
			f.rt.addScrub(token) // a server may echo it
		}
		return "Basic " + token, nil
	}
	v, err := f.secretValue(x)
	if err != nil {
		return "", err
	}
	s, ok := v.(value.Secret)
	if !ok {
		return "", errs.New("type_error", "auth needs a secret or basic(USER, PASS), got "+typeOf(v), "declare `secret NAME` and write auth(NAME)")
	}
	return "Bearer " + s.Reveal(), nil
}

// setHeader replaces a header whatever its case.
func setHeader(m map[string]string, name, v string) {
	for k := range m {
		if strings.EqualFold(k, name) {
			delete(m, k)
		}
	}
	m[name] = v
}

// header reads one header() option. seen holds the step's names so far, in lower case: a name built at run
// time cannot be checked, so a second one is refused here instead of silently winning (design 5.2a).
func (f *frame) header(o *ast.Step, seen map[string]bool) (name, text string, secret bool, err *errs.Error) {
	if name, err = arg[string](f, o, 0, "the header name as a str"); err != nil {
		return
	}
	if seen[strings.ToLower(name)] {
		err = errs.New("bad_option", "header "+strconv.Quote(f.short(name, 80))+" is given twice on one step", "give each header once; names ignore case")
		return
	}
	seen[strings.ToLower(name)] = true
	v, err := f.secretValue(o.Args[1].Value)
	if err != nil {
		return
	}
	_, secret = v.(value.Secret)
	text, err = plain("header "+name, v)
	return
}

// span is where one encoded value sits in a url. climbs marks a path value that holds a folder step itself.
type span struct {
	from, to int
	climbs   bool
}

// urlValue is the url argument of an HTTP step, or the part of it that follows before, with the places of the
// values it encoded. A {...} in a text written in the argument stays one piece of the address: it is encoded for
// where it lands, except at the very start of the url and in the scheme and host. host says that the url begins
// with those, which an api path does not. Any other operand of + is taken as it is: that is how several segments
// are passed.
func (f *frame) urlValue(x ast.Expr, before string, host bool) (any, []span, *errs.Error) {
	if c, ok := x.(*ast.Chain); ok && len(c.Steps) == 0 {
		x = c.Head
	}
	switch x := x.(type) {
	case *ast.Binary:
		if x.Op != "+" {
			break
		}
		l, filled, err := f.urlValue(x.L, before, host)
		if err != nil {
			return nil, nil, err
		}
		ls, _ := l.(string)
		r, more, err := f.urlValue(x.R, before+ls, host)
		if err != nil {
			return nil, nil, err
		}
		v, err := f.operate(x.Op, l, r)
		if err != nil {
			return nil, nil, place(err, x.P())
		}
		for _, s := range more {
			filled = append(filled, span{s.from + len(ls), s.to + len(ls), s.climbs})
		}
		return v, filled, nil
	case *ast.Str:
		var b strings.Builder
		var filled []span
		for i, p := range x.Parts {
			text := p.Text
			if p.X != nil {
				v, err := f.eval(p.X)
				if err != nil {
					return nil, nil, err
				}
				text = toStr(v)
				if at := landing(before+b.String(), host); at != 'h' && (i > 0 || before != "") {
					if v == nil && at == 'p' { // else it goes as the word "null"
						return nil, nil, place(errs.New("validation_error", "a value put into the url path is null", "pass a value that is not null"), x.P())
					}
					raw := text
					if at == 'q' {
						text = url.QueryEscape(raw)
					} else {
						text = url.PathEscape(raw)
					}
					filled = append(filled, span{b.Len(), b.Len() + len(text), at == 'p' && climbs(raw)})
				}
			}
			if err := f.bytes(len(text)); err != nil {
				return nil, nil, place(err, x.P())
			}
			b.WriteString(text)
		}
		return b.String(), filled, nil
	}
	v, err := f.eval(x)
	return v, nil, err
}

// landing says which part of a url what follows s is in: the scheme or 'h'ost, the 'p'ath, the 'q'uery or the
// 'f'ragment.
func landing(s string, host bool) byte {
	if host { // it ends at the first "/", "?" or "#" after "://"
		_, rest, ok := strings.Cut(s, "://")
		i := strings.IndexAny(rest, "/?#")
		if !ok || i < 0 {
			return 'h'
		}
		s = rest[i:]
	}
	switch {
	case strings.Contains(s, "#"):
		return 'f'
	case strings.Contains(s, "?"):
		return 'q'
	}
	return 'p'
}

// isDot reports a segment that reads as "." or "..": some servers drop what follows ";" first.
func isDot(seg string) bool {
	seg, _, _ = strings.Cut(seg, ";")
	return seg == "." || seg == ".."
}

// climbs reports that v, decoded once, is more than one plain name and holds a "." or "..": some servers decode
// %2F before they route. A value with no separator is left to the check of the whole segment.
func climbs(v string) bool {
	if d, err := url.PathUnescape(v); err == nil {
		v = d
	}
	return strings.ContainsAny(v, `/\;`) && slices.ContainsFunc(strings.FieldsFunc(v, func(r rune) bool { return r == '/' || r == '\\' }), isDot)
}

// badSegment finds a filled-in value, or a path segment holding one, that would send the call to another address:
// one a server reads as a folder step (seg is the text), or a segment name a value left empty (seg is "").
func badSegment(target string, filled []span) (string, bool) {
	for _, s := range filled {
		if s.climbs {
			return target[s.from:s.to], true
		}
	}
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		target = target[:i]
	}
	from := 0
	for _, seg := range strings.Split(target, "/") {
		to := from + len(seg)
		read := strings.ReplaceAll(strings.ToLower(seg), "%2e", ".")
		// emptied: no name before any ";", and an empty value stood where the name starts
		if (seg == "" || seg[0] == ';') && slices.Contains(filled, span{from: from, to: from}) {
			return "", true
		}
		if isDot(read) && slices.ContainsFunc(filled, func(s span) bool { return s.from >= from && s.to <= to }) {
			return seg, true
		}
		from = to + 1
	}
	return "", false
}

// keepEscapes percent-encodes what url would not keep as written in a path, such as a space. Else url writes the
// whole path again from its decoded form, and the encoded "/" of a value comes back as a separator.
func keepEscapes(target string) string {
	start := 0
	if i := strings.Index(target, "://"); i >= 0 {
		start = i + 3
	}
	i := strings.IndexAny(target[start:], "/?#")
	if i < 0 {
		return target
	}
	start += i
	end := len(target)
	if i := strings.IndexAny(target[start:], "?#"); i >= 0 {
		end = start + i
	}
	return target[:start] + escapeKept(target[start:end]) + target[end:]
}

// escapeKept percent-encodes only what url would not keep as written.
func escapeKept(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		// control characters stay, so that url refuses them as before
		if c == ' ' || c >= 0x80 || strings.IndexByte("\"<>\\^`{|}", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// build reads the arguments and options of an HTTP step. A step's own option wins over the api block's.
func (f *frame) build(s *ast.Step) (*request, *errs.Error) {
	q := &request{method: s.Name, headers: map[string]string{}, secret: []string{"Authorization"}}
	args := s.Args
	api, named, apiErr := f.rt.Prog.APIFor(s)
	if apiErr != nil {
		return nil, apiErr
	}
	if named {
		if len(args) > 1 {
			args = args[1:]
		} else {
			api = nil // a name alone is not a path
		}
	}
	first, filled, err := f.urlValue(args[0].Value, "", api == nil)
	if err != nil {
		return nil, err
	}
	target, ok := first.(string)
	if !ok {
		return nil, errs.New("type_error", s.Name+" needs the url as a str, got "+typeOf(first), "pass a str")
	}
	if seg, bad := badSegment(target, filled); bad {
		if seg == "" {
			path := target // only the path is quoted: a full url may hold a password, a query a token
			if i := strings.IndexAny(path, "?#"); i >= 0 {
				path = path[:i]
			}
			if _, rest, full := strings.Cut(path, "://"); full {
				path = rest[max(strings.IndexByte(rest, '/'), 0):]
			}
			return nil, errs.New("validation_error", "a value put into the url is empty, so the call would go to another address: "+strconv.Quote(f.short(path, 80)), "pass a value that is not empty")
		}
		return nil, errs.New("validation_error", "a value put into the url would be read as a folder step: "+strconv.Quote(f.short(seg, 80)), "pass a name or an id without . or ..")
	}
	if api != nil {
		// the path may not move the call to another host
		if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.Contains(target, "://") {
			return nil, errs.New("permission_denied", "the path of api "+api.Name+" must start with one / and hold no scheme, got "+strconv.Quote(f.short(target, 80)),
				`write a path such as "/items"; send a URL as a value with .query({...})`)
		}
		target = strings.TrimRight(api.Base, "/") + target
		q.limit = api.Timeout
		if api.Headers != nil {
			for i, x := range api.Headers.Values {
				v, err := f.eval(x)
				if err != nil {
					return nil, err
				}
				text, err := plain("header "+api.Headers.Keys[i], v)
				if err != nil {
					return nil, err
				}
				setHeader(q.headers, api.Headers.Keys[i], text)
			}
		}
		if api.Auth != nil {
			if _, own := f.opt(s, "auth"); !own {
				a, err := f.authorization(api.Auth)
				if err != nil {
					return nil, err
				}
				setHeader(q.headers, "Authorization", a)
			}
		}
	}
	if len(filled) > 0 {
		target = keepEscapes(target)
	}
	u, perr := url.Parse(target)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		fix := "write the full URL, for example https://api.example.com/items"
		if byName, _ := f.rt.Prog.NameFix(s); byName != "" && api == nil && strings.HasPrefix(target, "/") {
			fix = byName
		}
		return nil, errs.New("validation_error", "cannot use "+strconv.Quote(f.short(target, 80))+" as an http or https URL", fix)
	}
	q.url = u
	seen := map[string]bool{}
	for _, o := range s.Opts {
		switch o.Name {
		case "header":
			name, text, secret, err := f.header(o, seen)
			if err != nil {
				return nil, err
			}
			setHeader(q.headers, name, text)
			if secret {
				q.secret = append(q.secret, name)
			}
		case "query":
			m, err := arg[*value.Object](f, o, 0, "a record")
			if err != nil {
				return nil, err
			}
			params := u.Query()
			ks, vs := m.Entries()
			for i, k := range ks {
				if vs[i] != nil {
					text, err := plain("query "+k, vs[i])
					if err != nil {
						return nil, err
					}
					params.Set(k, text)
				}
			}
			u.RawQuery = params.Encode()
		case "raw":
			q.raw = true
		}
	}
	if o, ok := f.opt(s, "auth"); ok { // after header(), whatever order they were written in
		a, err := f.authorization(o.Args[0].Value)
		if err != nil {
			return nil, err
		}
		setHeader(q.headers, "Authorization", a)
	}
	if len(args) > 1 {
		if q.body, err = f.body(args[1].Value, q.headers); err != nil {
			return nil, err
		}
	}
	return q, nil
}

// body turns a value into the request body, and sets Content-Type unless a header already does.
func (f *frame) body(x ast.Expr, headers map[string]string) ([]byte, *errs.Error) {
	v, err := f.eval(x)
	if err != nil || v == nil {
		return nil, err
	}
	ct := "application/json"
	var b []byte
	switch v := v.(type) {
	case string:
		b, ct = []byte(v), "text/plain; charset=utf-8"
	case *value.Object, []any:
		var merr error
		if b, merr = value.Marshal(v); merr != nil {
			return nil, value.AsErr(merr, errs.New("type_error", "the body cannot be turned into JSON: "+merr.Error(), "send plain values only"))
		}
	default:
		return nil, errs.New("type_error", "the body must be a record, list or str, got "+typeOf(v), "wrap the value in a record")
	}
	for k := range headers {
		if strings.EqualFold(k, "content-type") {
			return b, nil
		}
	}
	headers["Content-Type"] = ct
	return b, nil
}

// allowed refuses a host the action has no permission for; it is asked before every request and redirect.
func (f *frame) allowed(u *url.URL) *errs.Error {
	if f.testing || f.perms.Host(u.Hostname()) {
		return nil
	}
	who := "this script"
	if f.act != nil {
		who = f.act.Kind + " " + f.act.Name
	}
	return errs.New("permission_denied", who+" may not call "+u.Hostname(), f.allowFix(`add: allow { net = ["`+u.Hostname()+`"] }`))
}

func httpStep(f *frame, s *ast.Step) (any, *errs.Error) {
	q, err := f.build(s)
	if err != nil {
		return nil, err
	}
	if err := f.allowed(q.url); err != nil {
		return nil, err
	}
	h, err := f.host()
	if err != nil {
		return nil, err
	}
	kind := httpRead
	switch s.Name {
	case "POST", "PUT", "PATCH", "DELETE":
		kind = httpWrite
		hasKey := false
		for k := range q.headers {
			hasKey = hasKey || strings.EqualFold(k, "Idempotency-Key")
		}
		if r, ok := f.opt(s, "retry"); ok && r.Safe && !hasKey {
			q.headers["Idempotency-Key"] = rand.Text() // once per logical call, so every retry reuses it
		}
	}
	var out any
	o, err := f.sending(s, q.limit)
	if err != nil {
		return nil, err
	}
	err = f.send(s, o, kind, func(ctx context.Context, _ int) error { // one try is the whole redirect chain
		v, e, after := f.exchange(ctx, h, q)
		out = v
		if e != nil && after > 0 {
			return &afterErr{e, after}
		}
		if e != nil {
			return e
		}
		return nil
	})
	if err != nil && err.Status != 0 && out != nil { // raw: out of retries on a transient status, so give back the last response
		return out, nil
	}
	return out, err
}

// exchange sends the request and follows its redirects. It returns how long the server asked us to wait, if it did.
func (f *frame) exchange(ctx context.Context, h host.Host, q *request) (any, *errs.Error, time.Duration) {
	method, u, headers, body := q.method, q.url, q.headers, q.body
	var resp *host.HTTPResponse
	for hop := 0; ; hop++ {
		r, e := h.HTTP(ctx, host.HTTPRequest{Method: method, URL: u.String(), Headers: headers, Body: body})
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
		if err := f.allowed(next); err != nil { // a redirect may not leave the allowed hosts
			return nil, err, 0
		}
		if origin(next) != origin(u) {
			headers = without(headers, q.secret...)
		}
		if r.Status != 307 && r.Status != 308 && method != "GET" && method != "HEAD" {
			method, body = "GET", nil
			headers = without(headers, "Content-Type")
		}
		u = next
	}
	transientStatus := resp.Status == 408 || resp.Status == 425 || resp.Status == 429 || resp.Status >= 500
	if q.raw && !transientStatus {
		v, e := f.response(resp)
		return v, e, 0
	}
	if resp.Status < 200 || resp.Status > 299 || q.raw {
		e := errs.New("http_error", fmt.Sprintf("%s %s returned %d: %s", method, u.Hostname(), resp.Status, f.short(string(resp.Body), snippetMax)), httpFix(resp.Status))
		e.Status = resp.Status
		e.Retryable = transientStatus
		var after time.Duration
		if s, err := strconv.Atoi(strings.TrimSpace(resp.Headers["retry-after"])); err == nil && s > 0 {
			after = time.Duration(s) * time.Second
		}
		if q.raw { // the caller gets the response itself once the retries are used up
			v, _ := f.response(resp)
			return v, e, after
		}
		return nil, e, after
	}
	v, e := f.parsed(resp)
	return v, e, 0
}

// shortened is err with a message of bounded length: scrubbed whole first, then cut.
func (f *frame) shortened(err *errs.Error) *errs.Error {
	c := *err
	c.Message = f.short(c.Message, snippetMax)
	return &c
}

// origin is the scheme, host and port a request goes to; a default port is the same as none.
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// allowFix is fix, unless the block is a hook, which takes no allow.
func (f *frame) allowFix(fix string) string {
	if f.act != nil && f.act.Kind == "hook" {
		return "a hook takes no allow block: write the target as text in the code, or move the call into a script with its own allow and call that script"
	}
	return fix
}

// short is s for a message: secrets are hidden before the cut, which could otherwise split one.
func (f *frame) short(s string, max int) string {
	s = f.rt.scrubText(s)
	if len(s) <= max {
		return strings.ToValidUTF8(s, "?")
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.ToValidUTF8(s[:cut], "?") + "...[trimmed]"
}

func without(m map[string]string, keys ...string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if !slices.ContainsFunc(keys, func(key string) bool { return strings.EqualFold(k, key) }) {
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
		return "the service is busy or failing; wait and try again, or add .retry(n) to the step"
	}
	return "read the response text in the message, then check the URL, the body and the headers"
}

// parsed gives a record, list or scalar for a JSON response, else the text.
func (f *frame) parsed(r *host.HTTPResponse) (any, *errs.Error) {
	if !strings.Contains(strings.ToLower(r.ContentType), "json") {
		return strings.ToValidUTF8(string(r.Body), "?"), nil
	}
	if len(strings.TrimSpace(string(r.Body))) == 0 {
		return nil, nil
	}
	v, err := value.Unmarshal(r.Body)
	if err != nil {
		return nil, errs.New("validation_error", "the response says it is JSON but is not: "+err.Error()+" (starts: "+f.short(string(r.Body), 80)+")", "check that the URL is the API endpoint and not a web page")
	}
	return v, nil
}

// response is what raw() returns.
func (f *frame) response(r *host.HTTPResponse) (any, *errs.Error) {
	body, err := f.parsed(r)
	if err != nil {
		return nil, err
	}
	headers := value.NewObject()
	keys := make([]string, 0, len(r.Headers))
	for k := range r.Headers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		headers.Set(k, r.Headers[k])
	}
	o := value.NewObject()
	o.Set("status", int64(r.Status))
	o.Set("headers", headers)
	o.Set("body", body)
	return o, nil
}
