package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"dnfrepo/internal/adminauth"
	"dnfrepo/internal/store"
)

func (r *Registry) Gate() *Gate { return r.gate }

// FrontHandler is what dnfrepo mounts at /v2/: it serves the filtered catalog itself, rejects
// writes while the gate is closed, and hands everything else to the registry.
func (r *Registry) FrontHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/v2/_catalog" && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
			r.serveCatalog(w, req)
			return
		}
		if req.URL.Path == "/v2/" && req.Header.Get("Authorization") == "" {
			// The standard handshake: an unauthenticated ping gets a Basic challenge, which makes
			// docker, podman and containerd send saved credentials afterwards. Anonymous pulls
			// still work, because every later request is authorized on its own.
			w.Header().Set("WWW-Authenticate", `Basic realm="dnfrepo registry"`)
			w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if _, pass, _ := req.BasicAuth(); req.URL.Path == "/v2/" && strings.HasPrefix(pass, adminauth.TokenPrefix) {
			// Clients log in by probing /v2/. An admin API token can never push or pull here, so
			// refuse it now rather than on the first push.
			w.Header().Set("WWW-Authenticate", `Basic realm="dnfrepo registry"`)
			w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"errors":[{"code":"UNAUTHORIZED","message":"this is an admin API token; the registry needs a push token or a repo user's token"}]}`)
			return
		}
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			if !r.gate.Begin() {
				w.Header().Set("Retry-After", "60")
				http.Error(w, "registry is read-only for maintenance", http.StatusServiceUnavailable)
				return
			}
			defer r.gate.End()
		}
		if name, tag, ok := tagPush(req); ok {
			sw := &statusWriter{ResponseWriter: w}
			r.app.ServeHTTP(sw, req)
			if sw.status == http.StatusCreated {
				if dg := sw.Header().Get("Docker-Content-Digest"); dg != "" {
					if shaTag.MatchString(tag) {
						if err := r.autoLatest(context.WithoutCancel(req.Context()), name, tag); err != nil {
							log.Printf("registry: auto latest %s:%s: %v", name, tag, err) // the push itself succeeded
						}
					}
					if r.OnPush != nil {
						r.OnPush(name, dg)
					}
				}
			}
			return
		}
		r.app.ServeHTTP(w, req)
	})
}

// shaTag matches tags that name a git commit: 7 to 40 hex digits, optionally with the "sha-"
// prefix docker/metadata-action adds.
var shaTag = regexp.MustCompile(`^(sha-)?[0-9a-f]{7,40}$`)

// autoLatest points name's "latest" tag at what tag points at, if the image has that setting on.
// The caller holds the write gate, so garbage collection cannot run in between.
func (r *Registry) autoLatest(ctx context.Context, name, tag string) error {
	row, err := r.policy.Store.RegistryRepoByName(ctx, name)
	if err != nil || !row.AutoLatest {
		return err
	}
	rp, err := r.repository(ctx, name)
	if err != nil {
		return err
	}
	d, err := rp.Tags(ctx).Get(ctx, tag)
	if err != nil {
		return err
	}
	return rp.Tags(ctx).Tag(ctx, "latest", d)
}

// tagPush reports whether req pushes a manifest by tag (PUT /v2/<name>/manifests/<tag>), and
// the image name and tag. Pushes by digest (an index's platform images) are not reported on their own.
func tagPush(req *http.Request) (name, tag string, ok bool) {
	if req.Method != http.MethodPut || !strings.HasPrefix(req.URL.Path, "/v2/") {
		return "", "", false
	}
	i := strings.LastIndex(req.URL.Path, "/manifests/")
	if i < len("/v2/") {
		return "", "", false
	}
	ref := req.URL.Path[i+len("/manifests/"):]
	if ref == "" || strings.Contains(ref, ":") {
		return "", "", false
	}
	return req.URL.Path[len("/v2/"):i], ref, true
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// visibleRepos lists the repos the caller may see: everything for a push token; otherwise
// repos it can pull that are Listed, plus users-mode repos it proved a grant on. Unlisted
// public repos stay hidden from everyone but push tokens, whatever credentials are sent.
func (r *Registry) visibleRepos(req *http.Request) ([]string, Verdict, error) {
	c, v := r.policy.Identify(req)
	if v != Allow {
		return nil, v, nil
	}
	names, err := r.Repos(req.Context())
	if err != nil {
		return nil, Error, err
	}
	var out []string
	for _, n := range names {
		if c.Push {
			out = append(out, n)
			continue
		}
		row, err := r.policy.Store.RegistryRepoByName(req.Context(), n)
		if err != nil {
			return nil, Error, err
		}
		if !row.Listed && row.Mode != store.ModeUsers {
			continue
		}
		ok, err := r.policy.CanPull(req, c, n)
		if err != nil {
			return nil, Error, err
		}
		if ok {
			out = append(out, n)
		}
	}
	// No release here: the output depends on the credentials, so a wrong guess must stay counted.
	// A right push token or a granted user already reset the count.
	return out, Allow, nil
}

func (r *Registry) serveCatalog(w http.ResponseWriter, req *http.Request) {
	n := 100
	if v := req.URL.Query().Get("n"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 || n > 10000 {
			http.Error(w, "bad n", http.StatusBadRequest)
			return
		}
	}
	names, v, err := r.visibleRepos(req)
	switch v {
	case Throttled:
		w.Header().Set("Retry-After", "300")
		http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
		return
	case Error:
		http.Error(w, "internal error", http.StatusInternalServerError)
		_ = err
		return
	}
	if last := req.URL.Query().Get("last"); last != "" {
		i := sort.SearchStrings(names, last)
		if i < len(names) && names[i] == last {
			i++
		}
		names = names[i:]
	}
	more := len(names) > n
	if more {
		names = names[:n]
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if more {
		q := url.Values{"last": {names[len(names)-1]}, "n": {strconv.Itoa(n)}}
		w.Header().Set("Link", fmt.Sprintf(`</v2/_catalog?%s>; rel="next"`, q.Encode()))
	}
	if names == nil {
		names = []string{}
	}
	json.NewEncoder(w).Encode(map[string][]string{"repositories": names})
}
