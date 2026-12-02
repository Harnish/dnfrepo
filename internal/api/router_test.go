package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"dnfrepo/internal/adminauth"
	"dnfrepo/internal/config"
	"dnfrepo/internal/mirror"
	"dnfrepo/internal/pipeline"
	"dnfrepo/internal/serve"
	"dnfrepo/internal/sources"
	"dnfrepo/internal/store/storetest"
)

func routerEnv(t *testing.T) (*env, http.Handler, string) { return routerEnvWith(t, nil) }

// routerEnvWith is routerEnv with a chance to adjust the Deps (e.g. mount a registry stub).
func routerEnvWith(t *testing.T, tweak func(*Deps)) (*env, http.Handler, string) {
	t.Helper()
	e := newEnv(t)
	dir := t.TempDir()
	actor := func(r *http.Request) string { em, _ := e.Admin.Authenticate(r); return em }
	pl := &pipeline.Service{Store: e.St, Publisher: nopPub{dir}, MaxBytes: 1 << 20}
	d := Deps{
		Admin:     e.Admin,
		Repos:     &Repos{Store: e.St, DataDir: dir},
		RepoUsers: &RepoUsers{Store: e.St},
		Packages:  &Packages{Pipeline: pl, Actor: actor},
		Sources:   &Sources{Store: e.St, Scheduler: &sources.Scheduler{Store: e.St, Pipeline: pl}},
		Mirrors:   &Mirrors{Store: e.St, Syncer: &mirror.Syncer{Store: e.St, Pipeline: pl}, Actor: actor},
		Scans:     &Scans{Store: e.St},
		Serve: serve.Handler(serve.Deps{Store: e.St, RepoDir: func(s string) string { return filepath.Join(dir, "repos", s) },
			PublicKey: "KEY", BaseURL: "http://x", Trusted: []netip.Prefix{}}),
		Static: fstest.MapFS{
			"index.html":    {Data: []byte("<html>SPA</html>")},
			"assets/app.js": {Data: []byte("console.log(1)")},
		},
	}
	if tweak != nil {
		tweak(&d)
	}
	return e, Router(d), dir
}

func call(h http.Handler, method, path string, e *env, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	if e != nil {
		r.AddCookie(e.Cookie)
	}
	if csrf {
		r.Header.Set("X-Requested-With", "dnfrepo")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

var adminRoutes = []struct{ method, path string }{
	{"GET", "/api/auth/me"}, {"POST", "/api/auth/logout"}, {"GET", "/api/auth/tokens"}, {"POST", "/api/auth/tokens"}, {"DELETE", "/api/auth/tokens/1"},
	{"GET", "/api/repos"}, {"GET", "/api/usage"}, {"GET", "/api/scan"}, {"GET", "/api/scans/sha256:aa"}, {"POST", "/api/repos/dev/scan"}, {"POST", "/api/repos"}, {"GET", "/api/repos/dev"}, {"PATCH", "/api/repos/dev"},
	{"DELETE", "/api/repos/dev"}, {"PUT", "/api/repos/dev/ips"}, {"PUT", "/api/repos/dev/previous"},
	{"GET", "/api/repos/dev/users"}, {"PUT", "/api/repos/dev/users"},
	{"GET", "/api/repo-users"}, {"POST", "/api/repo-users"}, {"DELETE", "/api/repo-users/1"},
	{"GET", "/api/repos/dev/packages"}, {"POST", "/api/repos/dev/packages"},
	{"DELETE", "/api/repos/dev/packages/x.rpm"}, {"POST", "/api/repos/dev/promote"}, {"GET", "/api/repos/dev/audit"}, {"PUT", "/api/repos/dev/keep"},
	{"GET", "/api/repos/dev/sources"}, {"POST", "/api/repos/dev/sources"},
	{"DELETE", "/api/sources/1"}, {"POST", "/api/sources/1/run"}, {"GET", "/api/sources/github"},
	{"POST", "/api/mirror/parse-repo"}, {"GET", "/api/repos/dev/mirror"}, {"PUT", "/api/repos/dev/mirror"},
	{"DELETE", "/api/repos/dev/mirror"}, {"POST", "/api/repos/dev/mirror/sync"}, {"GET", "/api/repos/dev/batches"},
	{"GET", "/api/version"},
}

func TestAdminRoutesRequireSessionAndCSRFHeader(t *testing.T) {
	e, h, _ := routerEnv(t)
	for _, rt := range adminRoutes {
		if w := call(h, rt.method, rt.path, nil, true); w.Code != 401 {
			t.Errorf("anon %s %s: %d", rt.method, rt.path, w.Code)
		}
		if rt.method != "GET" {
			if w := call(h, rt.method, rt.path, e, false); w.Code != 403 {
				t.Errorf("no-CSRF %s %s: %d", rt.method, rt.path, w.Code)
			}
		}
	}
}

func TestOIDCEndpointsArePublic(t *testing.T) {
	_, h, _ := routerEnv(t)
	if w := call(h, "GET", "/api/auth/oidc/login", nil, false); w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "https://idp.test/") {
		t.Errorf("login: %d %q", w.Code, w.Header().Get("Location"))
	}
	// no flow cookie: reaches the handler (400), not the admin "login required" wall (401)
	if w := call(h, "GET", "/api/auth/oidc/callback?code=x&state=y", nil, false); w.Code != 400 {
		t.Errorf("callback: %d", w.Code)
	}
	// the old password endpoints are gone
	for _, p := range []string{"/api/auth/login", "/api/auth/verify", "/api/admins/invite"} {
		if w := call(h, "POST", p, nil, true); w.Code != 401 {
			t.Errorf("%s should now sit behind the admin wall, got %d", p, w.Code)
		}
	}
}

func TestRepoRoutesNotBehindAdminAuth(t *testing.T) {
	e, h, dir := routerEnv(t)
	if w := call(h, "POST", "/api/repos", e, true); w.Code == 401 {
		t.Fatal("admin create should be allowed with session")
	}
	// make a public repo through the admin API, then fetch its .repo anonymously
	r := httptest.NewRequest("POST", "/api/repos", strings.NewReader(`{"slug":"dev","name":"Dev","mode":"public"}`))
	r.AddCookie(e.Cookie)
	r.Header.Set("X-Requested-With", "dnfrepo")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	os.WriteFile(filepath.Join(dir, "repos", "dev", "a.rpm"), []byte("x"), 0o644)
	if w := call(h, "GET", "/r/dev/dev.repo", nil, false); w.Code != 200 {
		t.Fatalf(".repo anon: %d", w.Code)
	}
	if w := call(h, "GET", "/gpg.key", nil, false); w.Code != 200 || w.Body.String() != "KEY" {
		t.Fatalf("gpg.key: %d", w.Code)
	}
	if w := call(h, "GET", "/healthz", nil, false); w.Code != 200 {
		t.Fatalf("healthz: %d", w.Code)
	}
}

func TestSPAFallback(t *testing.T) {
	e, h, _ := routerEnv(t)
	if w := call(h, "GET", "/repos/dev", nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "SPA") {
		t.Fatalf("fallback: %d %q", w.Code, w.Body)
	}
	if w := call(h, "GET", "/assets/app.js", nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "console.log") {
		t.Fatalf("asset: %d %q", w.Code, w.Body)
	}
	if w := call(h, "GET", "/api/nope", nil, false); w.Code != 401 {
		t.Fatalf("unknown api path anon should be 401, got %d", w.Code)
	}
	if w := call(h, "GET", "/api/nope", e, false); w.Code != 404 || strings.Contains(w.Body.String(), "SPA") {
		t.Fatalf("unknown api path authed: %d", w.Code)
	}
}

func TestLocalLoginEndpointsArePublic(t *testing.T) {
	svc := adminauth.New(storetest.New(t), config.Config{BaseURL: "http://x", AdminEmail: "a@b.c", AdminPassword: "pw"}, fakeIDP)
	h := Router(Deps{Admin: svc, Repos: &Repos{}, RepoUsers: &RepoUsers{}, Packages: &Packages{}, Sources: &Sources{}, Mirrors: &Mirrors{}, Serve: http.NotFoundHandler(),
		Static: fstest.MapFS{"index.html": {Data: []byte("SPA")}}})
	r := httptest.NewRequest("GET", "/api/auth/methods", nil)
	if w := httptest.NewRecorder(); func() bool {
		h.ServeHTTP(w, r)
		return w.Code != 200 || !strings.Contains(w.Body.String(), `"local":true`)
	}() {
		t.Errorf("methods must be public and report local:true")
	}
	r = httptest.NewRequest("POST", "/api/auth/local", strings.NewReader(`{"email":"a@b.c","password":"pw"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("local login via router: %d %s", w.Code, w.Body)
	}
}

func TestBearerTokenSkipsCSRFHeaderAndReachesAdminAPI(t *testing.T) {
	e, h, _ := routerEnv(t)
	_, tok, err := e.Admin.CreateToken(context.Background(), "ci", "a@b.c")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/repos", strings.NewReader(`{"slug":"dev","name":"Dev","mode":"public"}`))
	r.Header.Set("Authorization", "Bearer "+tok) // no cookie, no X-Requested-With
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("bearer create repo: %d %s", w.Code, w.Body)
	}
	r = httptest.NewRequest("POST", "/api/repos", strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer dnfr_bad")
	r.AddCookie(e.Cookie) // valid cookie must not rescue a bad bearer
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("bad bearer: %d", w.Code)
	}
}

func TestRouterV2DoesNotShadowOthers(t *testing.T) {
	_, h, _ := routerEnvWith(t, func(d *Deps) {
		d.V2 = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("REGISTRY " + r.URL.Path)) })
	})
	for path, want := range map[string]string{
		"/v2/":                     "REGISTRY /v2/",
		"/v2/a/b/manifests/latest": "REGISTRY /v2/a/b/manifests/latest",
		"/healthz":                 "ok",
		"/":                        "SPA",
		"/some/spa/route":          "SPA",
		"/gpg.key":                 "KEY",
	} {
		w := call(h, "GET", path, nil, false)
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %q want %q", path, w.Code, w.Body, want)
		}
	}
	if w := call(h, "GET", "/api/auth/methods", nil, false); w.Code != 200 {
		t.Errorf("/api/auth/methods: %d", w.Code)
	}
	if w := call(h, "GET", "/api/repos", nil, false); w.Code != 401 {
		t.Errorf("admin API must still need a session: %d", w.Code)
	}
}

func TestRouterWithoutRegistryServesSPAForV2(t *testing.T) {
	_, h, _ := routerEnv(t)
	if w := call(h, "GET", "/v2/", nil, false); !strings.Contains(w.Body.String(), "SPA") {
		t.Fatalf("%d %q", w.Code, w.Body)
	}
}

func TestVersionForAdmins(t *testing.T) {
	e, h, _ := routerEnvWith(t, func(d *Deps) { d.Version = "v1.2.3 (build abc123)" })
	w := call(h, "GET", "/api/version", e, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"v1.2.3 (build abc123)"`) {
		t.Fatalf("version: %d %s", w.Code, w.Body.String())
	}
}
