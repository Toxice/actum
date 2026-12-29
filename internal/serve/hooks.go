package serve

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/value"
)

const maxBody = 10 << 20 // 10 MB, like every other read limit

// tokenOK compares in constant time. Hashing first hides the length of the real token too. An empty want never matches.
func tokenOK(got, want string) bool {
	if want == "" {
		return false
	}
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// bearer reads the token from the Authorization header, or from ?token= when allowQuery is set.
func bearer(r *http.Request, allowQuery bool) string {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") { // the scheme is case-insensitive (RFC 7235)
		return strings.TrimSpace(h[7:])
	}
	if allowQuery {
		return r.URL.Query().Get("token")
	}
	return ""
}

// Bearer is the bearer token of the Authorization header, or "".
func Bearer(r *http.Request) string { return bearer(r, false) }

// writeJSON sends body (already JSON) scrubbed of secrets. If scrubbing breaks the JSON (a numeric secret,
// say), it sends the scrubbed text as a JSON string instead.
func writeJSON(rt *interp.Runtime, w http.ResponseWriter, status int, body []byte) {
	s := rt.ScrubText(string(body))
	if !json.Valid([]byte(s)) {
		b, _ := json.Marshal(s)
		s = string(b)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, s)
}

func writeErr(rt *interp.Runtime, w http.ResponseWriter, status int, e *errs.Error) {
	b, _ := json.Marshal(e)
	writeJSON(rt, w, status, b)
}

func statusOf(e *errs.Error) int {
	switch e.Code {
	case "validation_error":
		return http.StatusBadRequest
	case "permission_denied":
		return http.StatusForbidden
	}
	return http.StatusInternalServerError
}

// hooks serves POST /hooks/<path> for each webhook block (design 5.6).
func hooks(c *calls, all []*ast.Webhook) http.Handler {
	rt := c.rt
	byPath := map[string]*ast.Webhook{}
	for _, w := range all {
		byPath[strings.Trim(w.Path, "/")] = w
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w, ok := byPath[strings.Trim(strings.TrimPrefix(r.URL.Path, "/hooks"), "/")]
		if !ok {
			writeErr(rt, rw, http.StatusNotFound, errs.New("not_found", "no webhook at "+r.URL.Path, "check the path against the webhook blocks of the program"))
			return
		}
		if r.Method != http.MethodPost {
			rw.Header().Set("Allow", "POST")
			writeErr(rt, rw, http.StatusMethodNotAllowed, errs.New("method_not_allowed", "webhooks accept POST only", "send a POST request with a JSON body"))
			return
		}
		if !tokenOK(bearer(r, true), rt.Secrets[w.Token]) {
			writeErr(rt, rw, http.StatusUnauthorized, errs.New("unauthorized", "missing or wrong webhook token", "send Authorization: Bearer <token> or ?token=<token>"))
			return
		}
		args, e := readArgs(rw, r)
		if e != nil {
			status := http.StatusBadRequest
			if e.Code == "too_large" {
				status = http.StatusRequestEntityTooLarge
			}
			writeErr(rt, rw, status, e)
			return
		}
		args = onlyParams(rt.Prog.Actions[w.Action], args)
		v, e := c.run(r, w.Action, args)
		if e != nil {
			writeErr(rt, rw, statusOf(e), e)
			return
		}
		b, err := value.Marshal(v)
		if err != nil {
			writeErr(rt, rw, http.StatusInternalServerError, value.AsErr(err, errs.New("internal_error", "cannot encode the result: "+err.Error(), "return plain values (str, int, list, record)")))
			return
		}
		writeJSON(rt, rw, http.StatusOK, b)
	})
}

// onlyParams drops the body fields the action has no input for. Real webhooks send many more fields than any
// action wants (GitHub even sends a key called action), and extra fields are not errors.
func onlyParams(a *ast.Action, body *value.Object) *value.Object {
	if a == nil {
		return body
	}
	out := value.NewObject()
	for _, p := range a.Input {
		if v, ok := body.Get(p.Name); ok {
			out.Set(p.Name, v)
		}
	}
	return out
}

// readArgs reads the JSON object body. An empty body means no arguments.
func readArgs(w http.ResponseWriter, r *http.Request) (*value.Object, *errs.Error) {
	const fix = "send a JSON object keyed by the action's input names, or no body"
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return nil, errs.New("too_large", "the request body is larger than 10 MB", "send less data in the body")
	}
	if err != nil {
		return nil, errs.New("validation_error", "cannot read the request body (it was cut off)", fix)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return value.NewObject(), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := value.DecodeJSON(dec, 0)
	o, isObj := v.(*value.Object)
	if _, tail := dec.Token(); err != nil || !isObj || tail != io.EOF { // nothing but whitespace may follow the object
		return nil, errs.New("validation_error", "the request body must be one JSON object", fix)
	}
	return o, nil
}
