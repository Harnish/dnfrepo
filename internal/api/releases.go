package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"dnfrepo/internal/mirror"
	"dnfrepo/internal/store"
)

// probeTimeout bounds the upstream checks made for one release before it is created.
const probeTimeout = 45 * time.Second

var metaValueRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._]*$`) // one path segment, safe in URLs and file names

type releaseJSON struct {
	Slug    string `json:"slug,omitempty"`
	Release string `json:"release"`
	Arch    string `json:"arch"`
	Error   string `json:"error,omitempty"`
}

// release is a release/arch pair of a meta repo; m is its mirror config once checked upstream.
type release struct {
	ver, arch string
	m         store.Mirror
}

func (v release) String() string { return strings.TrimSpace(v.ver + " " + v.arch) }

// locked refuses a settings change on a meta repo's release, which follows its meta repo.
func locked(w http.ResponseWriter, rp store.Repo) bool {
	if rp.MetaID == nil {
		return false
	}
	errJSON(w, 409, store.ErrRelease.Error())
	return true
}

// metaVars lists the variables of an upstream URL that make it a meta repo, in client URL
// order: releasever, then basearch or arch.
func metaVars(rawURL string) []string {
	used, out := mirror.Variables(rawURL), []string{}
	for _, v := range []string{"releasever", "basearch", "arch"} {
		if slices.Contains(used, v) && !(v == "arch" && slices.Contains(out, "basearch")) {
			out = append(out, v)
		}
	}
	return out
}

func isArchVar(v string) bool { return v == "basearch" || v == "arch" }

// perRelease reports whether variable v gets its value from each release of a meta repo with vars.
func perRelease(vars []string, v string) bool {
	return slices.Contains(vars, v) || isArchVar(v) && slices.ContainsFunc(vars, isArchVar)
}

// metaValues splits a list of values given as "44 45" or "44, 45".
func metaValues(s ...string) ([]string, error) {
	var out []string
	for _, v := range strings.FieldsFunc(strings.Join(s, " "), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		if !metaValueRe.MatchString(v) {
			return nil, errors.New("releases and architectures may use only letters, digits, dots and underscores")
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// combos pairs every release with every arch; a dimension the meta repo does not use is "".
func combos(vars, vers, arches []string) []release {
	if !slices.Contains(vars, "releasever") {
		vers = []string{""}
	}
	if !slices.ContainsFunc(vars, isArchVar) {
		arches = []string{""}
	}
	var out []release
	for _, v := range vers {
		for _, a := range arches {
			out = append(out, release{ver: v, arch: a})
		}
	}
	return out
}

// resolveURL turns a section's URL into a base URL, following a metalink or mirrorlist.
func (a *Mirrors) resolveURL(ctx context.Context, kind, u string) (string, error) {
	var err error
	switch kind {
	case "metalink":
		u, err = mirror.ResolveMetalink(ctx, a.client(), u)
	case "mirrorlist":
		u, err = mirror.ResolveMirrorList(ctx, a.client(), u)
	}
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", kind, err) // errors carry only the redacted URL
	}
	if !httpURL(u) {
		return "", fmt.Errorf("resolved %s URL must be http or https without embedded credentials", kind)
	}
	return u, nil
}

// signingKey is the pasted key, or the one at keyURL ("" when neither is given).
func (a *Mirrors) signingKey(ctx context.Context, key, keyURL string, required bool) (string, error) {
	if key == "" && keyURL != "" {
		var err error
		if key, err = mirror.FetchKey(ctx, a.client(), keyURL); err != nil {
			return "", fmt.Errorf("fetch gpgkey: %w", err)
		}
	}
	if key != "" && !strings.Contains(key, "-----BEGIN PGP PUBLIC KEY BLOCK-----") {
		return "", errors.New("gpg_key must be an ASCII-armored public key")
	}
	if required && key == "" {
		return "", errors.New("require_signature (or repo_gpgcheck=1) needs a gpg_key")
	}
	return key, nil
}

// forRelease is the mirror config of one release: the template with its variables filled in.
func (a *Mirrors) forRelease(ctx context.Context, tmpl store.Mirror, v release) (store.Mirror, error) {
	vars := map[string]string{}
	if v.ver != "" {
		vars["releasever"] = v.ver
	}
	if v.arch != "" {
		vars["basearch"], vars["arch"] = v.arch, v.arch
	}
	m := tmpl
	m.URLKind, m.KeyURL, m.MetaVars = "", "", nil
	u, missing := mirror.ResolveVars(tmpl.UpstreamURL, vars)
	keyURL, missingKey := mirror.ResolveVars(tmpl.KeyURL, vars)
	if missing = append(missing, missingKey...); len(missing) > 0 {
		return m, errors.New("values needed for variables: " + strings.Join(missing, ", "))
	}
	var err error
	if m.UpstreamURL, err = a.resolveURL(ctx, tmpl.URLKind, u); err != nil {
		return m, err
	}
	if m.GPGKey, err = a.signingKey(ctx, tmpl.GPGKey, keyURL, tmpl.RequireSig); err != nil {
		return m, err
	}
	m.NextRun, err = mirror.NextRun(tmpl.Schedule, time.Now())
	return m, err
}

// probe checks each wanted release upstream (index present, signature valid) and splits them.
func (a *Mirrors) probe(ctx context.Context, tmpl store.Mirror, want []release) (ok []release, failed []releaseJSON) {
	failed = []releaseJSON{}
	for _, v := range want {
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		m, err := a.forRelease(pctx, tmpl, v)
		if err == nil {
			err = a.Syncer.Probe(pctx, m)
		}
		cancel()
		if err != nil {
			failed = append(failed, releaseJSON{Release: v.ver, Arch: v.arch, Error: err.Error()})
			continue
		}
		v.m = m
		ok = append(ok, v)
	}
	return ok, failed
}

// create makes the repos of checked releases and starts their first sync.
func (a *Mirrors) create(r *http.Request, meta store.Repo, rels []release, failed []releaseJSON) (created, bad []releaseJSON) {
	created = []releaseJSON{}
	fail := func(v release, err error) {
		if !errors.Is(err, store.ErrExists) && !errors.Is(err, store.ErrBadSlug) {
			log.Printf("mirror api: add release %s %s: %v", meta.Slug, v, err)
			err = errors.New("internal error")
		}
		failed = append(failed, releaseJSON{Release: v.ver, Arch: v.arch, Error: err.Error()})
	}
	for _, v := range rels {
		rp, err := a.Store.AddRelease(r.Context(), meta, v.ver, v.arch, v.m)
		if err != nil {
			fail(v, err)
			continue
		}
		if err := os.MkdirAll(a.Syncer.Pipeline.Publisher.RepoDir(rp.Slug), 0o755); err != nil {
			if derr := a.Syncer.Destroy(r.Context(), rp); derr != nil {
				log.Printf("mirror api: undo release %s: %v", rp.Slug, derr)
			}
			fail(v, err)
			continue
		}
		if a.OnChange != nil {
			a.OnChange(rp.Slug) // valid empty metadata until the first sync is done
		}
		a.audit(r, meta.ID, "release-added", v.String())
		if err := a.Syncer.Trigger(r.Context(), rp.ID, "mirror:"+rp.Slug); err != nil {
			log.Printf("mirror api: first sync of %s: %v", rp.Slug, err)
		}
		created = append(created, releaseJSON{Slug: rp.Slug, Release: v.ver, Arch: v.arch})
	}
	return created, failed
}

func releasesFailed(w http.ResponseWriter, status int, failed []releaseJSON) {
	msg := []string{}
	for _, f := range failed {
		msg = append(msg, strings.TrimSpace(f.Release+" "+f.Arch)+": "+f.Error)
	}
	writeJSON(w, status, map[string]any{"error": "nothing was created. " + strings.Join(msg, "; "), "failed": failed})
}

// putMeta saves a meta repo's template and applies it to every release. On a first import it
// also creates the wanted releases, and saves nothing unless at least one exists upstream.
func (a *Mirrors) putMeta(w http.ResponseWriter, r *http.Request, repo store.Repo, old, tmpl store.Mirror, want []release) {
	ctx := r.Context()
	if len(tmpl.Arches) > 0 && slices.ContainsFunc(tmpl.MetaVars, isArchVar) {
		errJSON(w, 400, "leave arches empty: each architecture has its own upstream URL here")
		return
	}
	if _, err := a.signingKey(ctx, tmpl.GPGKey, "", tmpl.RequireSig && tmpl.KeyURL == ""); err != nil {
		errJSON(w, 400, err.Error())
		return
	}
	rels, err := a.Store.Releases(ctx, repo.ID)
	if err != nil {
		mirrorErr(w, err)
		return
	}
	if len(rels) > 0 && !slices.Equal(repo.MetaVars, tmpl.MetaVars) {
		errJSON(w, 409, "the URL must keep using $"+strings.Join(repo.MetaVars, " and $")+" while the meta repo has releases")
		return
	}
	// Prepare every release before saving anything. Upstream is asked only when its URL or key
	// changed, so a schedule can be edited while upstream is down.
	same := tmpl.UpstreamURL == old.UpstreamURL && tmpl.URLKind == old.URLKind && tmpl.KeyURL == old.KeyURL && tmpl.GPGKey == old.GPGKey
	next := make([]store.Mirror, len(rels))
	for i, rel := range rels {
		if same {
			cur, err := a.Store.MirrorByRepo(ctx, rel.ID)
			if err != nil {
				mirrorErr(w, err)
				return
			}
			if tmpl.RequireSig && cur.GPGKey == "" {
				errJSON(w, 400, "require_signature needs a gpg_key")
				return
			}
			next[i] = tmpl
			next[i].UpstreamURL, next[i].GPGKey, next[i].URLKind, next[i].KeyURL, next[i].MetaVars = cur.UpstreamURL, cur.GPGKey, "", "", nil
			next[i].NextRun, _ = mirror.NextRun(tmpl.Schedule, time.Now()) // the schedule was validated by put
		} else if next[i], err = a.forRelease(ctx, tmpl, release{ver: rel.Release, arch: rel.Arch}); err != nil {
			errJSON(w, 400, rel.Slug+": "+err.Error())
			return
		}
		next[i].RepoID = rel.ID
	}
	ok, failed := a.probe(ctx, tmpl, want)
	if len(want) > 0 && len(ok) == 0 {
		releasesFailed(w, 400, failed)
		return
	}
	if err := a.Store.SetMirror(ctx, tmpl); err != nil {
		mirrorErr(w, err)
		return
	}
	for _, m := range next {
		if err := a.Store.SetMirror(ctx, m); err != nil {
			mirrorErr(w, err)
			return
		}
	}
	a.audit(r, repo.ID, "mirror-configured", mirror.Redact(tmpl.UpstreamURL))
	if repo, err = a.Store.RepoByID(ctx, repo.ID); err != nil {
		mirrorErr(w, err)
		return
	}
	created, failed := a.create(r, repo, ok, failed)
	saved, err := a.Store.MirrorByRepo(ctx, repo.ID)
	if err != nil {
		mirrorErr(w, err)
		return
	}
	writeJSON(w, 200, struct {
		mirrorJSON
		Created []releaseJSON `json:"created"`
		Failed  []releaseJSON `json:"failed"`
	}{toMirrorJSON(saved), created, failed})
}

// metaBySlug answers 404/409 itself and returns false unless the path names a meta repo.
func (a *Mirrors) metaBySlug(w http.ResponseWriter, r *http.Request) (store.Repo, []store.Repo, bool) {
	repo, err := a.Store.RepoBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		errJSON(w, 404, "not found")
		return repo, nil, false
	}
	if !repo.IsMeta() {
		errJSON(w, 409, "not a meta repo: only a mirror whose URL uses $releasever, $basearch or $arch has releases")
		return repo, nil, false
	}
	rels, err := a.Store.Releases(r.Context(), repo.ID)
	if err != nil {
		mirrorErr(w, err)
		return repo, nil, false
	}
	return repo, rels, true
}

// addReleases creates releases x arches; an omitted list means every value already in use.
func (a *Mirrors) addReleases(w http.ResponseWriter, r *http.Request) {
	repo, rels, ok := a.metaBySlug(w, r)
	if !ok {
		return
	}
	var in struct{ Releases, Arches []string }
	if !decode(w, r, &in) {
		return
	}
	vers, err := metaValues(in.Releases...)
	arches, err2 := metaValues(in.Arches...)
	if err = errors.Join(err, err2); err != nil {
		errJSON(w, 400, err.Error())
		return
	}
	if len(vers)+len(arches) == 0 {
		errJSON(w, 400, "give a release or an architecture to add")
		return
	}
	have := map[string]bool{}
	var usedVers, usedArches []string
	for _, rel := range rels {
		have[release{ver: rel.Release, arch: rel.Arch}.String()] = true
		usedVers, usedArches = append(usedVers, rel.Release), append(usedArches, rel.Arch)
	}
	for _, d := range []struct {
		vals *[]string
		used []string
		is   func(string) bool
	}{{&vers, usedVers, func(v string) bool { return v == "releasever" }}, {&arches, usedArches, isArchVar}} {
		i := slices.IndexFunc(repo.MetaVars, d.is)
		if i < 0 && len(*d.vals) > 0 {
			errJSON(w, 400, "this meta repo's URL only varies by $"+strings.Join(repo.MetaVars, " and $"))
			return
		}
		if i >= 0 && len(*d.vals) == 0 {
			slices.Sort(d.used)
			if *d.vals = slices.Compact(d.used); len(*d.vals) == 0 {
				errJSON(w, 400, "no release exists yet, so a value for $"+repo.MetaVars[i]+" is needed too")
				return
			}
		}
	}
	want := slices.DeleteFunc(combos(repo.MetaVars, vers, arches), func(v release) bool { return have[v.String()] })
	if len(want) == 0 {
		errJSON(w, 409, "already added")
		return
	}
	tmpl, err := a.Store.MirrorByRepo(r.Context(), repo.ID)
	if err != nil {
		mirrorErr(w, err)
		return
	}
	found, failed := a.probe(r.Context(), tmpl, want)
	created, failed := a.create(r, repo, found, failed)
	if len(created) == 0 {
		releasesFailed(w, 400, failed)
		return
	}
	writeJSON(w, 201, map[string]any{"created": created, "failed": failed})
}

// destroyReleases removes the releases matching ?release= and/or ?arch=, with their files.
func (a *Mirrors) destroyReleases(w http.ResponseWriter, r *http.Request) {
	repo, rels, ok := a.metaBySlug(w, r)
	if !ok {
		return
	}
	ver, arch := r.URL.Query().Get("release"), r.URL.Query().Get("arch")
	if ver == "" && arch == "" {
		errJSON(w, 400, "give release, arch or both")
		return
	}
	rels = slices.DeleteFunc(rels, func(rel store.Repo) bool {
		return ver != "" && rel.Release != ver || arch != "" && rel.Arch != arch
	})
	if len(rels) == 0 {
		errJSON(w, 404, "no such release")
		return
	}
	for _, rel := range rels { // refuse before removing any of them
		m, err := a.Store.MirrorByRepo(r.Context(), rel.ID)
		if err != nil {
			mirrorErr(w, err)
			return
		}
		next, err := a.Store.NextRepo(r.Context(), rel.ID)
		if err != nil {
			mirrorErr(w, err)
			return
		}
		if m.State == "running" {
			errJSON(w, 409, rel.Slug+": "+store.ErrBusy.Error())
			return
		}
		if next != nil {
			errJSON(w, 409, rel.Slug+" is promoted to "+next.Slug+"; unlink that first")
			return
		}
	}
	gone := []string{}
	for _, rel := range rels {
		if err := a.Syncer.Destroy(r.Context(), rel); err != nil { // e.g. a sync started meanwhile
			mirrorErr(w, fmt.Errorf("%s (destroyed so far: %s): %w", rel.Slug, strings.Join(gone, ", "), err))
			return
		}
		a.audit(r, repo.ID, "release-destroyed", release{ver: rel.Release, arch: rel.Arch}.String())
		gone = append(gone, rel.Slug)
	}
	writeJSON(w, 200, map[string]any{"destroyed": gone})
}
