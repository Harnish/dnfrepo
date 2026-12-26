package api

import (
	"net/http"

	"dnfrepo/internal/offload"
	"dnfrepo/internal/store"
)

// Offload reports the state of the download bucket. Svc is nil when none is configured.
type Offload struct {
	Store *store.Store
	Svc   *offload.Service
}

func (a *Offload) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/offload", func(w http.ResponseWriter, r *http.Request) {
		if !a.Svc.Enabled() {
			writeJSON(w, 200, map[string]any{"enabled": false})
			return
		}
		st, msg, err := a.Store.OffloadStats(r.Context())
		if err != nil {
			errJSON(w, 500, "internal error")
			return
		}
		ok, health := a.Svc.Health()
		if health != "" {
			msg = health
		}
		writeJSON(w, 200, map[string]any{"enabled": true, "healthy": ok, "error": msg,
			"pending": st[store.OffloadPending], "ready": st[store.OffloadReady], "failed": st[store.OffloadError]})
	})
}
