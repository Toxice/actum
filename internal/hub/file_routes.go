package hub

import (
	"net/http"
)

func (h *Hub) fileRoutes(keyed func(string, http.HandlerFunc)) {
	keyed("POST /api/files/pending/{id}/choose", func(w http.ResponseWriter, r *http.Request) {
		var f SendChoice
		if !body(w, r, &f) {
			return
		}
		rec, e := h.ChoosePendingSend(r.Context(), r.PathValue("id"), f)
		respond(w, rec, e)
	})
	keyed("GET /api/storage", func(w http.ResponseWriter, r *http.Request) {
		ov, e := h.StorageOverview(r.URL.Query().Get("folder"))
		respond(w, ov, e)
	})
	keyed("POST /api/storage", func(w http.ResponseWriter, r *http.Request) {
		var f StorageAddRequest
		if !body(w, r, &f) {
			return
		}
		prof, e := h.StorageAdd(r.Context(), f)
		respond(w, prof, e)
	})
	keyed("DELETE /api/storage/{name}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, done, h.StorageRemove(r.PathValue("name")))
	})
}
