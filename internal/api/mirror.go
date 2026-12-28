package api

import (
	"context"
	"errors"
	"log"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"dnfrepo/internal/mirror"
	"dnfrepo/internal/secretbox"
	"dnfrepo/internal/store"
)

// Mirrors serves mirror configuration, manual sync, and sync batches.
// Upstream credentials are write-only: the token is sealed with Box and never returned.
type Mirrors struct {
	Store    *store.Store
	Syncer   *mirror.Syncer
	Box      *secretbox.Box // nil when SECRET_KEY is unset: credentials are then refused
	Client   *http.Client   // resolves metalink/mirrorlist/gpgkey on PUT; default 30s timeout
	Actor    func(*http.Request) string
	OnChange func(slug string) // rebuild after deb settings change or a cache mirror is removed; wired to Publisher.Rebuild
}

var resolveClient = &http.Client{Timeout: 30 * time.Second}

func (a *Mirrors) client() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	return resolveClient
}

type scheduleJSON struct {
	Frequency  string `json:"frequency"`
	TimeOfDay  string `json:"time_of_day"`
	Timezone   string `json:"timezone"`
	Weekdays   []int  `json:"weekdays"`
	DayOfMonth int    `json:"day_of_month"`
	Paused     bool   `json:"paused"`
}

type mirrorJSON struct {
	UpstreamURL      string       `json:"upstream_url"`
	Username         string       `json:"username"`
	HasCredentials   bool         `json:"has_credentials"`
	GPGKey           string       `json:"gpg_key"`
	GPGKeyURL        string       `json:"gpg_key_url,omitempty"` // meta repos: fetched for each release
	RequireSignature bool         `json:"require_signature"`
	Arches           []string     `json:"arches"`
	Include          []string     `json:"include"`
	Exclude          []string     `json:"exclude"`
	KeepLatest       int          `json:"keep_latest"`
	Mode             string       `json:"mode"`
	Schedule         scheduleJSON `json:"schedule"`
	State            string       `json:"state"`
	LastRun          *string      `json:"last_run"`
	LastStatus       string       `json:"last_status"`
	LastError        string       `json:"last_error"`
	NextRun          *string      `json:"next_run"`
}

func ts(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

func toMirrorJSON(m store.Mirror) mirrorJSON {
	sc := m.Schedule
	return mirrorJSON{
		UpstreamURL: m.UpstreamURL, Username: m.Username, HasCredentials: m.Username != "" || len(m.TokenEnc) > 0,
		GPGKey: m.GPGKey, GPGKeyURL: m.KeyURL, RequireSignature: m.RequireSig,
		Arches: nn(m.Arches), Include: nn(m.Include), Exclude: nn(m.Exclude), KeepLatest: m.KeepLatest, Mode: m.Mode,
		Schedule: scheduleJSON{sc.Frequency, sc.TimeOfDay, sc.Timezone, nn(sc.Weekdays), sc.DayOfMonth, sc.Paused},
		State:    m.State, LastRun: ts(m.LastRun), LastStatus: m.LastStatus, LastError: m.LastError, NextRun: ts(m.NextRun),
	}
}

func nn[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// sectionURL is the section's upstream URL and its kind: baseurl wins over metalink over mirrorlist.
func sectionURL(s mirror.RepoSection) (string, string) {
	switch {
	case s.BaseURL != "":
		return s.BaseURL, "baseurl"
	case s.Metalink != "":
		return s.Metalink, "metalink"
	}
	return s.MirrorList, "mirrorlist"
}

// keyURL is the first http(s) entry of a section's gpgkey list ("" if none; file:// keys are local to the client).
func keyURL(s mirror.RepoSection) string {
	for _, f := range strings.Fields(strings.ReplaceAll(s.GPGKey, ",", " ")) {
		if strings.HasPrefix(f, "http://") || strings.HasPrefix(f, "https://") {
			return f
		}
	}
	return ""
}

// httpURL accepts only http(s) URLs with a host and no embedded credentials.
func httpURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Host != "" && p.User == nil
}

func (a *Mirrors) aptSources(ctx context.Context, s string) ([]mirror.AptSource, error) {
	if mirror.IsPPA(s) {
		return mirror.ResolvePPA(ctx, a.client(), s)
	}
	text, err := mirror.RepoText(ctx, a.client(), s)
	if err != nil {
		return nil, err
	}
	return mirror.ParseAptSources(text)
}

func (a *Mirrors) Routes(mux *http.ServeMux) {
	// repo_file is the file's text or its URL; for kind "deb" also ppa:user/name.
	mux.HandleFunc("POST /api/mirror/parse-repo", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RepoFile string `json:"repo_file"`
			Kind     string `json:"kind"`
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Kind == store.KindDeb {
			srcs, err := a.aptSources(r.Context(), in.RepoFile)
			if err != nil {
				errJSON(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"sources": srcs})
			return
		}
		text, err := mirror.RepoText(r.Context(), a.client(), in.RepoFile)
		if err != nil {
			errJSON(w, 400, err.Error())
			return
		}
		secs, err := mirror.ParseRepoFile(text)
		if err != nil {
			errJSON(w, 400, err.Error())
			return
		}
		out := []map[string]any{}
		for _, s := range secs {
			u, kind := sectionURL(s)
			out = append(out, map[string]any{"id": s.ID, "name": s.Name, "url_kind": kind,
				"variables": mirror.Variables(u + " " + keyURL(s)), "has_credentials": s.Username != "" || s.Password != ""})
		}
		writeJSON(w, 200, map[string]any{"sections": out})
	})
	mux.HandleFunc("GET /api/repos/{slug}/mirror", func(w http.ResponseWriter, r *http.Request) {
		repo, err := a.Store.RepoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			errJSON(w, 404, "not found")
			return
		}
		m, err := a.Store.MirrorByRepo(r.Context(), repo.ID)
		if err != nil {
			mirrorErr(w, err)
			return
		}
		a.writeMirror(w, r.Context(), repo, m)
	})
	mux.HandleFunc("PUT /api/repos/{slug}/mirror", a.put)
	mux.HandleFunc("POST /api/repos/{slug}/releases", a.addReleases)
	mux.HandleFunc("DELETE /api/repos/{slug}/releases", a.destroyReleases)
	mux.HandleFunc("DELETE /api/repos/{slug}/mirror", func(w http.ResponseWriter, r *http.Request) {
		repo, err := a.Store.RepoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			errJSON(w, 404, "not found")
			return
		}
		if locked(w, repo) {
			return
		}
		if repo.IsMeta() {
			errJSON(w, 409, "a meta repo stays a mirror; destroy its releases, then delete it")
			return
		}
		wasCache, err := a.Store.IsCacheRepo(r.Context(), repo.ID)
		if err != nil {
			mirrorErr(w, err)
			return
		}
		if err := a.Store.DeleteMirror(r.Context(), repo.ID); err != nil {
			mirrorErr(w, err)
			return
		}
		a.audit(r, repo.ID, "mirror-removed", "")
		if wasCache && a.OnChange != nil { // replace upstream's index with one of the cached files
			a.OnChange(repo.Slug)
		}
		writeJSON(w, 200, map[string]string{"status": "deleted"})
	})
	// Sync writes are attributed to mirror:<slug> (as scheduled runs are); the admin who
	// asked for the run is recorded as a sync-requested event.
	mux.HandleFunc("POST /api/repos/{slug}/mirror/sync", func(w http.ResponseWriter, r *http.Request) {
		repo, err := a.Store.RepoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			errJSON(w, 404, "not found")
			return
		}
		if err := a.Syncer.Trigger(r.Context(), repo.ID, "mirror:"+repo.Slug); err != nil {
			mirrorErr(w, err)
			return
		}
		a.audit(r, repo.ID, "sync-requested", "")
		writeJSON(w, 202, map[string]string{"status": "started"})
	})
	mux.HandleFunc("GET /api/repos/{slug}/batches", func(w http.ResponseWriter, r *http.Request) {
		repo, err := a.Store.RepoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			errJSON(w, 404, "not found")
			return
		}
		bs, err := a.Store.ListBatches(r.Context(), repo.ID)
		if err != nil {
			errJSON(w, 500, "internal error")
			return
		}
		out := []map[string]any{}
		for _, b := range bs {
			out = append(out, map[string]any{"id": b.ID, "started_at": ts(&b.StartedAt), "finished_at": ts(b.FinishedAt),
				"status": b.Status, "added": b.AddedCount, "error": b.Error})
		}
		writeJSON(w, 200, out)
	})
}

func mirrorErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		errJSON(w, 404, "not a mirror")
	case errors.Is(err, store.ErrBusy), errors.Is(err, store.ErrNotEligible), errors.Is(err, store.ErrModeChange),
		errors.Is(err, store.ErrMetaRepo), errors.Is(err, store.ErrInChain):
		errJSON(w, 409, err.Error())
	default:
		log.Printf("mirror api: %v", err)
		errJSON(w, 500, "internal error")
	}
}

func (a *Mirrors) audit(r *http.Request, repoID int64, action, detail string) {
	if err := a.Store.AddAudit(r.Context(), repoID, a.Actor(r), action, detail); err != nil {
		log.Printf("mirror api: audit %s: %v", action, err)
	}
}

// put creates or replaces the mirror config. Every field is replaced except the
// credentials: an omitted token (and username) keeps the stored one. Error
// messages never echo request values, so a token can't leak back through them.
func (a *Mirrors) put(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, err := a.Store.RepoBySlug(ctx, r.PathValue("slug"))
	if err != nil {
		errJSON(w, 404, "not found")
		return
	}
	if locked(w, repo) {
		return
	}
	var in struct {
		UpstreamURL      string            `json:"upstream_url"`
		RepoFile         string            `json:"repo_file"`
		Section          string            `json:"section"`
		Vars             map[string]string `json:"vars"`
		Username         *string           `json:"username"`
		Token            *string           `json:"token"`
		ClearCredentials bool              `json:"clear_credentials"`
		GPGKey           string            `json:"gpg_key"`
		RequireSignature bool              `json:"require_signature"`
		Arches           []string          `json:"arches"`
		Suite            string            `json:"suite"`
		Components       []string          `json:"components"`
		Include          []string          `json:"include"`
		Exclude          []string          `json:"exclude"`
		KeepLatest       int               `json:"keep_latest"`
		Mode             *string           `json:"mode"` // omitted keeps the stored mode
		Schedule         scheduleJSON      `json:"schedule"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Mode != nil && *in.Mode != store.ModeSync && *in.Mode != store.ModeCache {
		errJSON(w, 400, `mode must be "sync" or "cache"`)
		return
	}
	isDeb := repo.Kind == store.KindDeb
	var debOld *store.DebRepo
	deb := store.DebRepo{RepoID: repo.ID, Suite: in.Suite, Components: in.Components, Arches: in.Arches}
	if isDeb {
		if in.RepoFile != "" {
			errJSON(w, 400, "deb mirrors take upstream_url, suite, components and arches, not a .repo file")
			return
		}
		if err := deb.Validate(); err != nil {
			errJSON(w, 400, err.Error())
			return
		}
		// a populated repo keeps its suite and components: a change would orphan or mix packages
		cur, err := a.Store.DebRepoByID(ctx, repo.ID)
		if err != nil {
			mirrorErr(w, err)
			return
		}
		debOld = &cur
		if pk, err := a.Store.ListPackages(ctx, repo.ID); err != nil {
			mirrorErr(w, err)
			return
		} else if len(pk) > 0 && (cur.Suite != deb.Suite || slices.ContainsFunc(cur.Components, func(c string) bool { return !slices.Contains(deb.Components, c) })) {
			errJSON(w, 409, "a deb mirror that already has packages keeps its suite and components; components can only be added")
			return
		}
	} else if in.Suite != "" || len(in.Components) > 0 {
		errJSON(w, 400, "suite and components are for deb repos")
		return
	}
	if (in.UpstreamURL == "") == (in.RepoFile == "") {
		errJSON(w, 400, "give exactly one of upstream_url or repo_file")
		return
	}

	// upstream URL, gpgkey URL and credentials from the URL or the chosen .repo section
	rawURL, kind, rawKey, user, pass, requireSig := in.UpstreamURL, "baseurl", "", "", "", in.RequireSignature
	if in.RepoFile != "" {
		text, err := mirror.RepoText(ctx, a.client(), in.RepoFile)
		if err != nil {
			errJSON(w, 400, err.Error())
			return
		}
		secs, err := mirror.ParseRepoFile(text)
		if err != nil {
			errJSON(w, 400, err.Error())
			return
		}
		ids := []string{}
		for _, s := range secs {
			ids = append(ids, s.ID)
		}
		i := slices.IndexFunc(secs, func(s mirror.RepoSection) bool { return s.ID == in.Section })
		if in.Section == "" && len(secs) == 1 {
			i = 0
		}
		if i < 0 {
			writeJSON(w, 400, map[string]any{"error": "choose one section of the .repo file", "sections": ids})
			return
		}
		s := secs[i]
		rawURL, kind = sectionURL(s)
		rawKey, user, pass, requireSig = keyURL(s), s.Username, s.Password, requireSig || s.RepoGPGCheck
	}
	// $releasever, $basearch and $arch stay in the URL of a meta repo, which has one repo per
	// value; any other variable is filled in now.
	var vary []string
	if !isDeb {
		vary = metaVars(rawURL)
	}
	if repo.IsMeta() && len(vary) == 0 {
		errJSON(w, 400, "a meta repo's URL must use $releasever, $basearch or $arch")
		return
	}
	fixed := maps.Clone(in.Vars)
	maps.DeleteFunc(fixed, func(k, _ string) bool { return perRelease(vary, k) })
	u, missing := mirror.ResolveVars(rawURL, fixed)
	keyU, missingKey := mirror.ResolveVars(rawKey, fixed)
	missing = slices.DeleteFunc(append(missing, missingKey...), func(v string) bool { return perRelease(vary, v) })
	var want []release // to create on a first import
	if len(vary) > 0 && !repo.IsMeta() {
		var vers, arches []string
		for _, v := range vary {
			vals, err := metaValues(in.Vars[v])
			if err != nil {
				errJSON(w, 400, err.Error())
				return
			}
			if len(vals) == 0 {
				missing = append(missing, v)
			}
			if isArchVar(v) {
				arches = vals
			} else {
				vers = vals
			}
		}
		want = combos(vary, vers, arches)
	}
	slices.Sort(missing)
	if missing = slices.Compact(missing); len(missing) > 0 {
		writeJSON(w, 400, map[string]any{"error": "values needed for variables: " + strings.Join(missing, ", "), "missing_vars": missing})
		return
	}
	if !httpURL(u) {
		errJSON(w, 400, "upstream URL must be http or https, with credentials in username/token rather than the URL")
		return
	}

	sc := store.Schedule{Frequency: in.Schedule.Frequency, TimeOfDay: in.Schedule.TimeOfDay, Timezone: in.Schedule.Timezone,
		Weekdays: in.Schedule.Weekdays, DayOfMonth: in.Schedule.DayOfMonth, Paused: in.Schedule.Paused}
	if sc.Frequency == "" {
		sc.Frequency = "manual"
	}
	if err := mirror.ValidateSchedule(sc); err != nil {
		errJSON(w, 400, "schedule: "+err.Error())
		return
	}
	if in.KeepLatest < 0 {
		errJSON(w, 400, "keep_latest must be 0 (all) or more")
		return
	}
	for _, g := range slices.Concat(in.Arches, in.Include, in.Exclude) {
		if _, err := path.Match(g, ""); err != nil || g == "" {
			errJSON(w, 400, "invalid pattern in arches/include/exclude")
			return
		}
	}

	// credentials: start from what is stored, clear if asked, then apply new values
	old, err := a.Store.MirrorByRepo(ctx, repo.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		mirrorErr(w, err)
		return
	}
	username, tokenEnc := old.Username, old.TokenEnc
	mode := old.Mode
	if in.Mode != nil {
		mode = *in.Mode
	}
	if in.ClearCredentials {
		username, tokenEnc = "", nil
	}
	if user != "" {
		username = user
	}
	if in.Username != nil {
		username = *in.Username
	}
	if in.Token != nil {
		pass = *in.Token
		if pass == "" {
			tokenEnc = nil
		}
	}
	if a.Box == nil && pass == "" && len(tokenEnc) > 0 {
		errJSON(w, 400, "keeping the stored upstream credentials needs SECRET_KEY to be set on the server; send clear_credentials to drop them")
		return
	}
	if pass != "" {
		if a.Box == nil {
			errJSON(w, 400, "upstream credentials need SECRET_KEY to be set on the server")
			return
		}
		if tokenEnc, err = a.Box.Seal(pass); err != nil {
			errJSON(w, 500, "internal error")
			return
		}
	}

	if len(vary) > 0 {
		if repo.IsMeta() && in.RepoFile == "" && u == old.UpstreamURL { // the form sends the stored URL back
			kind, keyU = old.URLKind, old.KeyURL
		}
		a.putMeta(w, r, repo, old, store.Mirror{RepoID: repo.ID, UpstreamURL: u, URLKind: kind, KeyURL: keyU, MetaVars: vary, Username: username,
			TokenEnc: tokenEnc, GPGKey: in.GPGKey, RequireSig: requireSig, Arches: in.Arches, Include: in.Include, Exclude: in.Exclude,
			KeepLatest: in.KeepLatest, Mode: mode, Schedule: sc}, want)
		return
	}

	// network calls last, after every cheap check
	if u, err = a.resolveURL(ctx, kind, u); err != nil {
		errJSON(w, 400, err.Error())
		return
	}
	key, err := a.signingKey(ctx, in.GPGKey, keyU, requireSig)
	if err != nil {
		errJSON(w, 400, err.Error())
		return
	}
	next, err := mirror.NextRun(sc, time.Now()) // stored so saving a schedule never triggers an immediate run
	if err != nil {
		errJSON(w, 400, "schedule: "+err.Error())
		return
	}

	m := store.Mirror{RepoID: repo.ID, UpstreamURL: u, Username: username, TokenEnc: tokenEnc, GPGKey: key, RequireSig: requireSig,
		Arches: in.Arches, Include: in.Include, Exclude: in.Exclude, KeepLatest: in.KeepLatest, Mode: mode, Schedule: sc, NextRun: next}
	if err := a.Store.SetMirror(ctx, m); err != nil {
		mirrorErr(w, err)
		return
	}
	if isDeb { // after SetMirror's eligibility check; settings were validated above
		if err := a.Store.SetDebRepo(ctx, repo.ID, deb); err != nil {
			mirrorErr(w, err)
			return
		}
		if a.OnChange != nil && (debOld.Suite != deb.Suite || !slices.Equal(debOld.Components, deb.Components) || !slices.Equal(debOld.Arches, deb.Arches)) {
			a.OnChange(repo.Slug) // dists/<suite> must match the new settings
		}
	}
	a.audit(r, repo.ID, "mirror-configured", mirror.Redact(u))
	saved, err := a.Store.MirrorByRepo(ctx, repo.ID)
	if err != nil {
		mirrorErr(w, err)
		return
	}
	a.writeMirror(w, ctx, repo, saved)
}

// writeMirror renders a mirror; deb mirrors also carry their suite and components (arches is mirrors.arches).
func (a *Mirrors) writeMirror(w http.ResponseWriter, ctx context.Context, repo store.Repo, m store.Mirror) {
	out := toMirrorJSON(m)
	if repo.Kind != store.KindDeb {
		writeJSON(w, 200, out)
		return
	}
	d, err := a.Store.DebRepoByID(ctx, repo.ID)
	if err != nil {
		mirrorErr(w, err)
		return
	}
	writeJSON(w, 200, struct {
		mirrorJSON
		Suite      string   `json:"suite"`
		Components []string `json:"components"`
	}{out, d.Suite, nn(d.Components)})
}
