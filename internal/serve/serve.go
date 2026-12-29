// Package serve exposes each repo over HTTP: files, browse page, .repo file, feed, public key.
package serve

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dnfrepo/internal/access"
	"dnfrepo/internal/offload"
	"dnfrepo/internal/store"
)

type Deps struct {
	Store     *store.Store
	RepoDir   func(slug string) string
	PublicKey string
	BaseURL   string // no trailing slash
	Trusted   []netip.Prefix
	// Fetch streams a cache repo's not-yet-cached package from upstream into w (and caches it);
	// nil makes cache misses 404. Wired to mirror.Syncer.Fetch.
	Fetch func(ctx context.Context, repo store.Repo, e store.CacheEntry, w io.Writer) error
	// StallTimeout bounds each write of a cache fill to its client, so a client that stops
	// reading cannot hold the fill; <= 0 means 60s. (There is no global write timeout.)
	StallTimeout time.Duration
	// Offload may redirect package downloads to the S3 bucket; nil serves everything locally.
	Offload *offload.Service
}

var (
	rpmRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+~^-]*\.rpm$`)
	repodataRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+~^-]*$`)
)

// Handler serves GET /r/{slug}/..., behind the repo's access guard, and GET /gpg.key.
func Handler(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /gpg.key", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pgp-keys")
		w.Write([]byte(d.PublicKey))
	})
	guard := access.Guard(d.Store, d.Trusted)
	mux.Handle("GET /r/{slug}/{path...}", guard(func(r *http.Request) string { return r.PathValue("slug") },
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { d.dispatch(w, r) })))
	return mux
}

func (d Deps) dispatch(w http.ResponseWriter, r *http.Request) {
	repo, err := d.Store.RepoBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p := r.PathValue("path")
	if repo.IsMeta() { // the guard has already applied the meta repo's rules, which are its releases' too
		d.meta(w, r, repo, p)
		return
	}
	d.repo(w, r, repo, p)
}

func (d Deps) repo(w http.ResponseWriter, r *http.Request, repo store.Repo, p string) {
	switch {
	case p == "":
		d.browse(w, r, repo)
	case p == "feed.xml":
		d.feed(w, r, repo)
	case p == repo.Slug+".repo" && repo.Kind != store.KindDeb:
		d.repoFile(w, r, repo)
	default:
		d.file(w, r, repo, p)
	}
}

// file serves only <name>.rpm and repodata/<name>, as regular files inside the repo dir.
func (d Deps) file(w http.ResponseWriter, r *http.Request, repo store.Repo, p string) {
	if strings.HasSuffix(p, ".rpm") || strings.HasSuffix(p, ".deb") {
		if cache, err := d.Store.IsCacheRepo(r.Context(), repo.ID); err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		} else if cache {
			d.cached(w, r, repo, p)
			return
		}
	}
	if repo.Kind == store.KindDeb {
		d.aptFile(w, r, repo, p)
		return
	}
	dir := d.RepoDir(repo.Slug)
	parts := strings.Split(p, "/")
	var full string
	switch {
	case len(parts) == 1 && rpmRe.MatchString(parts[0]):
		full = filepath.Join(dir, parts[0])
	case len(parts) == 2 && parts[0] == "repodata" && repodataRe.MatchString(parts[1]):
		full = filepath.Join(dir, "repodata", parts[1])
	default:
		http.NotFound(w, r)
		return
	}
	if st, err := os.Lstat(full); err != nil || !st.Mode().IsRegular() { // symlinks and dirs are not served
		http.NotFound(w, r)
		return
	}
	if len(parts) == 1 && d.redirected(w, r, repo, parts[0]) {
		return
	}
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	http.ServeContent(w, r, filepath.Base(full), st.ModTime(), f)
}

// redirected sends the client to the bucket's copy of a package, if offload applies to it.
func (d Deps) redirected(w http.ResponseWriter, r *http.Request, repo store.Repo, filename string) bool {
	u := d.Offload.PackageURL(r, repo, filename)
	if u == "" {
		return false
	}
	w.Header().Set("Cache-Control", "no-store") // the URL expires
	http.Redirect(w, r, u, http.StatusFound)
	return true
}
