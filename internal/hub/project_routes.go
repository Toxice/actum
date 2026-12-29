package hub

import (
	"context"
	"net/http"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/ostiofile"
)

type mountProjectForm struct {
	Path                    string `json:"path"`
	AllowInsecureLocalRelay bool   `json:"allow_insecure_local_relay,omitempty"`
}

type pairCreateForm struct {
	Role string `json:"role"`
	As   string `json:"as,omitempty"`
}

type pairConfirmInviterForm struct {
	LocalName string `json:"local_name,omitempty"`
	Confirm   bool   `json:"confirm"`
}

type pairProposeControlForm struct {
	Code string `json:"code"`
	As   string `json:"as"`
	Role string `json:"role"`
}

type pairCommitJoinerForm struct {
	Confirm bool `json:"confirm"`
}

func (h *Hub) projectRoutes(keyed func(string, http.HandlerFunc)) {
	keyed("GET /api/project/status", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, h.ProjectOverview(), nil)
	})
	keyed("POST /api/project/mount", func(w http.ResponseWriter, r *http.Request) {
		var f mountProjectForm
		if !body(w, r, &f) {
			return
		}
		if f.Path == "" {
			respond(w, nil, errs.New("validation_error", "Ostiofile path is required", "run ostio up from a repository with an Ostiofile"))
			return
		}
		m, es := ostiofile.Load(f.Path, ostiofile.Options{AllowInsecureLocalRelay: f.AllowInsecureLocalRelay})
		if len(es) > 0 {
			respond(w, nil, es[0])
			return
		}
		gate := ostiofile.NewGate(ostiofile.NewFileStore(h.dir), h.now)
		v, e := gate.Verify(m)
		if e != nil {
			respond(w, nil, e)
			return
		}
		if v.State != ostiofile.Unchanged {
			respond(w, nil, errs.New("approval_required",
				"this Ostiofile or its .act files have not been approved yet",
				"review and approve changes with: ostio approve"))
			return
		}
		// Use a background context independent of the HTTP request lifecycle so the relay mailbox
		// stays alive after POST /api/project/mount returns, until UnmountProject or hub stop.
		if e := h.MountProject(context.Background(), m); e != nil {
			respond(w, nil, e)
			return
		}
		respond(w, h.ActiveProject(), nil)
	})
	keyed("POST /api/project/unmount", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, done, h.UnmountProject())
	})
	keyed("DELETE /api/project/peers/{name}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, done, h.UnpairProject(r.PathValue("name")))
	})

	keyed("POST /api/pair/create", func(w http.ResponseWriter, r *http.Request) {
		var f pairCreateForm
		if !body(w, r, &f) {
			return
		}
		inv, e := h.PairCreate(f.Role, f.As)
		respond(w, inv, e)
	})
	keyed("GET /api/pair/{id}", func(w http.ResponseWriter, r *http.Request) {
		v, e := h.PairWatch(r.PathValue("id"))
		respond(w, v, e)
	})
	keyed("POST /api/pair/{id}/confirm", func(w http.ResponseWriter, r *http.Request) {
		var f pairConfirmInviterForm
		if !body(w, r, &f) {
			return
		}
		v, e := h.PairConfirmInviter(r.PathValue("id"), f.LocalName, f.Confirm)
		respond(w, v, e)
	})
	keyed("POST /api/pair/propose", func(w http.ResponseWriter, r *http.Request) {
		var f pairProposeControlForm
		if !body(w, r, &f) {
			return
		}
		v, e := h.PairPropose(r.Context(), f.Code, f.As, f.Role)
		respond(w, v, e)
	})
	keyed("POST /api/pair/{id}/commit", func(w http.ResponseWriter, r *http.Request) {
		var f pairCommitJoinerForm
		if !body(w, r, &f) {
			return
		}
		v, e := h.PairConfirmJoiner(r.Context(), r.PathValue("id"), f.Confirm)
		respond(w, v, e)
	})
	keyed("GET /api/pair/{id}/poll", func(w http.ResponseWriter, r *http.Request) {
		v, e := h.PairPollJoiner(r.Context(), r.PathValue("id"))
		respond(w, v, e)
	})
}
