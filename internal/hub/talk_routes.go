package hub

// The routes for the sessions that agents share, and for the user's answers on the screens.

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

const talkShown = 100 // messages of each conversation in State

// lastShown is the last talkShown messages, or more: a screen has to show every held one to get a yes for it.
func lastShown(list []Message) []Message {
	from := max(0, len(list)-talkShown)
	if i := slices.IndexFunc(list[:from], func(m Message) bool { return m.State == "held" }); i >= 0 {
		from = i
	}
	return list[from:]
}

// waitSlice is how long one request waits for a message; the client then asks again. A var so that a test can
// shorten it. It must stay under the client's clientWait.
var waitSlice = 25 * time.Second

type markForm struct {
	Status string `json:"status"`
	Asks   bool   `json:"asks"`
}

type sendForm struct {
	To    string   `json:"to"`
	Text  string   `json:"text"`
	Files []string `json:"files,omitempty"`
	Via   string   `json:"via,omitempty"`
}

type ackForm struct {
	Messages []string `json:"messages"`
}

type claimForm struct {
	MaxBytes int  `json:"max_bytes,omitempty"`
	MidTask  bool `json:"mid_task,omitempty"`
}

type deliveryForm struct {
	AfterTurnOnly bool `json:"after_turn_only"`
}

type tickForm struct {
	Sessions []string `json:"sessions"`
}

type answerForm struct {
	Seen []string `json:"seen"`
}

type askForm struct {
	EachTime *bool `json:"each_time"` // a form without it must not stop the asking
}

type holdForm struct {
	On *bool `json:"on"` // a form without it must not release
}

type writeForm struct {
	Text string `json:"text"`
}

type waitAnswer struct {
	N     int  `json:"n"`
	Again bool `json:"again"`
}

// talkRoutes adds them behind keyed.
func (h *Hub) talkRoutes(keyed func(string, http.HandlerFunc)) {
	keyed("POST /api/sessions", func(w http.ResponseWriter, r *http.Request) {
		var f storedSession // a Session has no Push in JSON; this form carries it in, and nothing carries it out
		if body(w, r, &f) {
			f.Session.Push = f.Push
			respond(w, done, h.talks.Share(f.Session))
		}
	})
	keyed("DELETE /api/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, done, h.talks.Unshare(r.PathValue("id")))
	})
	keyed("POST /api/sessions/{id}/mark", func(w http.ResponseWriter, r *http.Request) {
		var f markForm
		if body(w, r, &f) {
			h.talks.Mark(r.PathValue("id"), f.Status, f.Asks)
			respond(w, done, nil)
		}
	})
	keyed("POST /api/sessions/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		var f sendForm
		if body(w, r, &f) {
			got, e := h.SendWithFiles(r.Context(), r.PathValue("id"), f.To, f.Text, f.Files, f.Via)
			respond(w, got, e)
		}
	})
	keyed("POST /api/sessions/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		var f ackForm
		if body(w, r, &f) {
			respond(w, done, h.talks.Ack(r.PathValue("id"), f.Messages))
		}
	})
	keyed("POST /api/sessions/{id}/claim", func(w http.ResponseWriter, r *http.Request) {
		var f claimForm
		if r.ContentLength != 0 && !body(w, r, &f) {
			return
		}
		respond(w, h.talks.Claim(r.PathValue("id"), f.MaxBytes, f.MidTask), nil)
	})
	keyed("GET /api/sessions/{id}/wait", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), waitSlice)
		defer cancel()
		n, again := h.talks.Wait(ctx, r.PathValue("id"))
		if h.stopping.Load() {
			refuse(w, http.StatusServiceUnavailable, "hub_not_running", "the hub is stopping", "start it again: ostio hub")
			return
		}
		respond(w, waitAnswer{n, again}, nil)
	})
	keyed("GET /api/sessions/{id}/messages", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]any{"messages": h.talks.Take(r.PathValue("id"))}, nil)
	})
	keyed("PUT /api/people/{name}/sessions", func(w http.ResponseWriter, r *http.Request) {
		var f tickForm
		if body(w, r, &f) {
			respond(w, done, h.talks.Tick(r.PathValue("name"), f.Sessions))
		}
	})
	keyed("POST /api/hold", func(w http.ResponseWriter, r *http.Request) {
		var f holdForm
		if !body(w, r, &f) {
			return
		}
		if f.On == nil {
			respond(w, nil, errs.New("validation_error", "the request does not say on or off", `send {"on": true} or {"on": false}`))
			return
		}
		respond(w, done, h.talks.SetHold(*f.On))
	})
	keyed("POST /api/talks/{id}/{op}", func(w http.ResponseWriter, r *http.Request) {
		id, op := r.PathValue("id"), r.PathValue("op")
		var e *errs.Error
		if op == "write" {
			var f writeForm
			if !body(w, r, &f) {
				return
			}
			e = h.talks.Write(id, f.Text)
		} else if op == "delivery" {
			var f deliveryForm
			if !body(w, r, &f) {
				return
			}
			e = h.talks.SetAfterTurnOnly(id, f.AfterTurnOnly)
		} else if op == "take_back" {
			e = h.talks.TakeBack(id)
		} else if op == "ask" {
			var f askForm
			if !body(w, r, &f) {
				return
			}
			if f.EachTime == nil {
				respond(w, nil, errs.New("validation_error", "the request does not say on or off", `send {"each_time": true} or {"each_time": false}`))
				return
			}
			e = h.talks.SetEachTime(id, *f.EachTime)
		} else {
			var f answerForm // only allow and each need it
			if r.ContentLength != 0 && !body(w, r, &f) {
				return
			}
			e = h.AnswerTalk(r.Context(), id, op, f.Seen)
		}
		respond(w, done, e)
	})
}
