package hub

// A new link for someone who is connected already, when our address has changed (sessions design 9). The one who
// follows it sends no key until the hub at the new address has proven that it knows the key's fingerprint.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/peers"
)

// InviteMoved is a code for someone who is connected already. It works once, for 24 hours, and Ask refuses it.
func (b *Book) InviteMoved(name string) (code string, e *errs.Error) {
	code = token()
	if e := b.change(func(s *state, now time.Time) *errs.Error {
		if i := s.connection(name); i < 0 || s.Connections[i].Other {
			return unknown(name)
		}
		s.Invites = slices.DeleteFunc(s.Invites, func(i invite) bool { return i.Name == name && i.Moved })
		s.Invites = append(s.Invites, invite{Name: name, CodeHash: hash(code), Made: now, Moved: true})
		return nil
	}); e != nil {
		return "", e
	}
	return code, nil
}

// useMoved uses such a code up and gives the fingerprint of the key of the connection it was made for.
func (b *Book) useMoved(code string) (keyHash string, e *errs.Error) {
	e = b.change(func(s *state, _ time.Time) *errs.Error {
		h := hash(code)
		found := slices.IndexFunc(s.Invites, func(i invite) bool { return i.Moved && same(i.CodeHash, h) })
		if found >= 0 {
			if c := s.connection(s.Invites[found].Name); c >= 0 && !s.Connections[c].Other {
				keyHash = s.Connections[c].KeyHash
				s.Invites = slices.Delete(s.Invites, found, found+1)
				return nil
			}
		}
		return errs.New("bad_invite", "this invite cannot be used", "ask for a new invite")
	})
	return keyHash, e
}

// proof says, to who holds the key's fingerprint, that the hub at address does too.
func proof(keyHash, nonce, address string) string {
	m := hmac.New(sha256.New, []byte(keyHash))
	m.Write([]byte(nonce + "\n" + address))
	return hex.EncodeToString(m.Sum(nil))
}

type movedForm struct {
	Invite string `json:"invite"`
	Nonce  string `json:"nonce"`
}

// moved is POST /connect/moved. Failures count with those of /connect.
func (d *door) moved(w http.ResponseWriter, r *http.Request) {
	var f movedForm
	usable := false
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct == "application/json" {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, connectBody))
		usable = err == nil && json.Unmarshal(raw, &f) == nil && ourCode.MatchString(f.Nonce)
	}
	address := d.doorAddress() // ours, never one the caller says: so a hub in between proves nothing
	d.joins.Lock()
	var keyHash string
	var retry time.Duration
	e := errs.New("validation_error", "the request is not usable", "send a JSON object of at most 16 KB as application/json")
	if usable {
		keyHash, e = d.book.useMoved(f.Invite)
	}
	if e != nil {
		if retry = d.wait(); retry == 0 {
			d.failed = append(d.failed, d.now())
		}
	}
	d.joins.Unlock()
	switch {
	case retry > 0:
		tooMany(w, retry, "too many requests to connect have failed")
	case e == nil:
		answer(w, http.StatusOK, map[string]string{"proof": proof(keyHash, f.Nonce, address)})
	case e.Code == "validation_error":
		refuse(w, http.StatusBadRequest, e.Code, e.Message, e.Fix)
	case e.Code == "bad_invite":
		refuse(w, http.StatusForbidden, e.Code, e.Message, e.Fix)
	default: // its text names files of this computer
		log.Printf("a changed address cannot be confirmed: %v", e)
		refuse(w, http.StatusInternalServerError, "internal_error", "the request cannot be answered", "tell the owner of this hub")
	}
}

// newAddress follows a new link of someone we reach already: only the address changes.
func (h *Hub) newAddress(link string, old peers.Reach) *errs.Error {
	origin, code, e := parseLink(link)
	if e != nil {
		return e
	}
	nonce := token()
	body, err := json.Marshal(movedForm{code, nonce})
	if err != nil {
		return errs.New("internal_error", "the request cannot be written", "try again")
	}
	var got struct{ Proof string }
	status, err := toHub(context.Background(), "POST", origin+"/connect/moved", "", body, http.StatusOK, linkAnswer, &got)
	switch {
	case status == 0:
		return unreachable()
	case status == http.StatusForbidden:
		return errs.New("duplicate_name", "you are connected as "+strconv.Quote(old.Name)+" already",
			"ask them for a new link for a changed address, or choose another name for someone new; for the same name, forget them on the page first (o opens it), then connect again")
	case status == http.StatusTooManyRequests:
		return errs.New("too_many_requests", "the other hub takes no requests right now", "wait a minute and try again")
	case status != http.StatusOK || err != nil:
		return errs.New("a2a_error", "the address does not answer as a hub (status "+strconv.Itoa(status)+")", "check that both hubs are up to date")
	case !hmac.Equal([]byte(got.Proof), []byte(proof(hash(old.Key), nonce, origin))):
		return errs.New("a2a_error", "the hub at this link did not prove that it is "+old.Name+"'s",
			"nothing was changed and nothing was sent to it; ask them for a new link, over a way you trust")
	}
	h.links.Lock()
	defer h.links.Unlock()
	if now, e := peers.Find(h.dir, old.Name); e != nil || now != old { // forgotten or changed meanwhile
		return errs.New("not_found", "the connection to "+strconv.Quote(old.Name)+" changed meanwhile", "try the link again")
	}
	old.URL = origin
	if err := peers.Put(h.dir, old); err != nil {
		return asError(err)
	}
	h.note("moved", old.Name)
	return nil
}
