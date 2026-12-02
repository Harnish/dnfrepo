package api

import (
	"errors"
	"net/http"
	"time"

	"dnfrepo/internal/scan"
	"dnfrepo/internal/store"
)

// Scans serves security scan results and rescans. Scan is nil when no scanner is configured.
type Scans struct {
	Store *store.Store
	Scan  *scan.Service
}

func (a *Scans) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/scan", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"packages": a.Scan.PackagesEnabled(), "images": a.Scan.ImagesEnabled()})
	})
	mux.HandleFunc("GET /api/scans/{digest}", func(w http.ResponseWriter, r *http.Request) {
		sc, err := a.Store.ScanByDigest(r.Context(), r.PathValue("digest"))
		if errors.Is(err, store.ErrNotFound) {
			errJSON(w, 404, "not scanned")
			return
		}
		if err != nil {
			errJSON(w, 500, "internal error")
			return
		}
		var at *string
		if sc.ScannedAt != nil {
			s := sc.ScannedAt.UTC().Format(time.RFC3339)
			at = &s
		}
		writeJSON(w, 200, map[string]any{"digest": sc.Digest, "kind": sc.Kind, "image": sc.Image,
			"status": sc.Status, "output": sc.Output, "scanned_at": at})
	})
	// Rescan every package in the repo, or only {"filename": "..."}.
	mux.HandleFunc("POST /api/repos/{slug}/scan", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Filename string }
		if !decode(w, r, &in) {
			return
		}
		if !a.Scan.PackagesEnabled() {
			errJSON(w, 409, "package scanning is not configured (SCAN_COMMAND)")
			return
		}
		repo, err := a.Store.RepoBySlug(r.Context(), r.PathValue("slug"))
		if errors.Is(err, store.ErrNotFound) {
			errJSON(w, 404, "not found")
			return
		}
		if err != nil {
			errJSON(w, 500, "internal error")
			return
		}
		ps, err := a.Store.ListPackages(r.Context(), repo.ID)
		if err != nil {
			errJSON(w, 500, "internal error")
			return
		}
		seen, n := map[string]bool{}, 0
		for _, p := range ps {
			if (in.Filename != "" && p.Filename != in.Filename) || seen[p.SHA256] {
				continue
			}
			seen[p.SHA256] = true
			if _, err := a.Scan.Rescan(r.Context(), store.PackageDigest(p.SHA256), store.ScanPackage, ""); err != nil {
				errJSON(w, 500, "internal error")
				return
			}
			n++
		}
		if in.Filename != "" && n == 0 {
			errJSON(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]int{"queued": n})
	})
}
