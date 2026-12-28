package serve

import (
	"context"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dnfrepo/internal/store"
)

func (f *fixture) meta(t *testing.T, slug string, vars []string, releases ...[2]string) store.Repo {
	t.Helper()
	ctx := context.Background()
	r, err := f.st.CreateRepo(ctx, slug, "Proton", store.ModePublic, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetMirror(ctx, store.Mirror{RepoID: r.ID, UpstreamURL: "https://u/$x/", MetaVars: vars}); err != nil {
		t.Fatal(err)
	}
	r, _ = f.st.RepoBySlug(ctx, slug)
	for _, v := range releases {
		m, err := f.st.AddRelease(ctx, r, v[0], v[1], store.Mirror{UpstreamURL: "https://u/"})
		if err != nil {
			t.Fatal(err)
		}
		rd := repoDir(f.dir)(m.Slug)
		os.MkdirAll(filepath.Join(rd, "repodata"), 0o755)
		os.WriteFile(filepath.Join(rd, "repodata", "repomd.xml"), []byte("md "+v[0]+v[1]), 0o644)
		os.WriteFile(filepath.Join(rd, "a.rpm"), []byte("rpm "+v[0]+v[1]), 0o644)
	}
	return r
}

func TestMetaServesReleases(t *testing.T) {
	f := newFixture(t)
	f.meta(t, "pv", []string{"releasever"}, [2]string{"44", ""}, [2]string{"45", ""})
	f.meta(t, "multi", []string{"releasever", "basearch"}, [2]string{"44", "x86_64"})
	for path, want := range map[string]string{
		"/r/pv/44/repodata/repomd.xml":           "md 44",
		"/r/pv/45/a.rpm":                         "rpm 45",
		"/r/pv-45/a.rpm":                         "rpm 45",
		"/r/multi/44/x86_64/repodata/repomd.xml": "md 44x86_64",
	} {
		if w := f.get(path, "1.1.1.1:1", nil); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d %q", path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/r/pv/46/repodata/repomd.xml", "/r/pv/a.rpm", "/r/pv/repodata/repomd.xml", "/r/multi/44/aarch64/a.rpm",
		"/r/multi/44/", "/r/pv/44/..%2f45%2fa.rpm", "/r/pv/44/SECRET.txt"} {
		if w := f.get(path, "1.1.1.1:1", nil); w.Code != 404 {
			t.Errorf("%s: %d %q", path, w.Code, w.Body)
		}
	}
	if w := f.get("/r/pv/44", "1.1.1.1:1", nil); w.Code != 301 || w.Header().Get("Location") != "/r/pv/44/" {
		t.Errorf("no slash: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := f.get("/r/pv/44/", "1.1.1.1:1", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "pv-44.repo") {
		t.Errorf("browse release: %d %s", w.Code, w.Body)
	}
	w := f.get("/r/multi/", "1.1.1.1:1", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `href="44/x86_64/"`) || !strings.Contains(w.Body.String(), "multi.repo") {
		t.Errorf("list: %d %s", w.Code, w.Body)
	}
}

func TestMetaRepoFile(t *testing.T) {
	f := newFixture(t)
	f.meta(t, "pv", []string{"releasever", "basearch"})
	b := f.get("/r/pv/pv.repo", "1.1.1.1:1", nil).Body.String()
	for _, want := range []string{"[pv]\n", "baseurl=https://repo.example.org/r/pv/$releasever/$basearch/\n", "skip_if_unavailable=1\n", "repo_gpgcheck=1\n"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q in\n%s", want, b)
		}
	}
	if b := f.get("/r/pub/pub.repo", "1.1.1.1:1", nil).Body.String(); strings.Contains(b, "skip_if_unavailable") {
		t.Errorf("plain repo changed:\n%s", b)
	}
}

// The meta repo's rules cover both URLs of a release, and a caller without access cannot
// tell which releases exist.
func TestMetaAccessCoversReleases(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.meta(t, "pv", []string{"releasever"}, [2]string{"44", ""})
	urls := []string{"/r/pv/44/a.rpm", "/r/pv-44/a.rpm"}

	f.st.UpdateRepo(ctx, r.ID, "Proton", store.ModeIPs)
	f.st.SetRepoIPs(ctx, r.ID, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})
	for _, u := range append(urls, "/r/pv/99/a.rpm", "/r/pv/", "/r/pv/pv.repo") {
		if w := f.get(u, "1.1.1.1:1", nil); w.Code != 403 {
			t.Errorf("ips, outside, %s: %d", u, w.Code)
		}
	}
	for _, u := range urls {
		if w := f.get(u, "10.1.1.1:1", nil); w.Code != 200 {
			t.Errorf("ips, inside, %s: %d", u, w.Code)
		}
	}

	f.st.UpdateRepo(ctx, r.ID, "Proton", store.ModeUsers)
	id, tok, _ := f.st.CreateRepoUser(ctx, "bob")
	f.st.GrantRepoUser(ctx, id, r.ID)
	for _, u := range append(urls, "/r/pv/99/a.rpm") {
		if w := f.get(u, "2.2.2.2:1", nil); w.Code != 401 {
			t.Errorf("users, anonymous, %s: %d", u, w.Code)
		}
	}
	for _, u := range urls {
		if w := f.get(u, "2.2.2.2:1", func(r *http.Request) { r.SetBasicAuth("bob", tok) }); w.Code != 200 {
			t.Errorf("users, granted, %s: %d", u, w.Code)
		}
		if w := f.get(u, "2.2.2.2:1", func(r *http.Request) { r.SetBasicAuth("alice", f.token) }); w.Code != 401 {
			t.Errorf("users, not granted, %s: %d", u, w.Code)
		}
	}
}
