package serve

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dnfrepo/internal/offload/s3test"
	"dnfrepo/internal/store"
)

const (
	shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func ready(t *testing.T, st *store.Store, sha string) {
	t.Helper()
	ctx := context.Background()
	if err := st.SetOffloadWanted(ctx, map[string]int64{sha: 10}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOffloadStatus(ctx, sha, store.OffloadReady, ""); err != nil {
		t.Fatal(err)
	}
}

func TestOffloadRedirectsAfterAccessCheck(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	usr, _ := f.st.RepoBySlug(ctx, "usr")
	f.st.AddPackage(ctx, store.Package{RepoID: usr.ID, Filename: "a.rpm", Name: "alpha", Version: "1.0", Release: "1", Arch: "x86_64", SHA256: shaA, Size: 10})
	f.st.SetRepoOffload(ctx, usr.ID, true)
	ready(t, f.st, shaA)
	f.h = Handler(Deps{Store: f.st, RepoDir: repoDir(f.dir), BaseURL: "https://x", Offload: s3test.New(t).Service(t, f.st)})
	auth := func(r *http.Request) { r.SetBasicAuth("alice", f.token) }

	if w := f.get("/r/usr/a.rpm", "1.1.1.1:1", nil); w.Code != 401 || w.Header().Get("Location") != "" {
		t.Fatalf("anonymous: %d %q", w.Code, w.Header().Get("Location"))
	}
	w := f.get("/r/usr/a.rpm", "1.1.1.1:1", auth)
	if l := w.Header().Get("Location"); w.Code != 302 || !strings.Contains(l, shaA) || strings.Contains(l, f.token) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("granted: %d %v", w.Code, w.Header())
	}
	if w := f.get("/r/usr/a.rpm", "1.1.1.1:1", func(r *http.Request) { auth(r); r.Method = "HEAD" }); w.Code != 200 {
		t.Fatalf("HEAD: %d", w.Code)
	}
	if w := f.get("/r/usr/repodata/repomd.xml", "1.1.1.1:1", auth); w.Code != 200 {
		t.Fatalf("metadata: %d", w.Code)
	}
	if w := f.get("/r/pub/a.rpm", "1.1.1.1:1", nil); w.Code != 200 { // offload off
		t.Fatalf("pub: %d", w.Code)
	}
}

func TestOffloadCacheRepoStillRecordsPull(t *testing.T) {
	f := newCacheFix(t, store.ModePublic, false)
	ctx := context.Background()
	const name = "a-1-1.noarch.rpm"
	f.entry(t, "Packages/a/"+name, name)
	os.WriteFile(filepath.Join(repoDir(f.dir)("c"), name), []byte("LOCAL"), 0o644)
	if err := f.st.AddMirrorPackages(ctx, f.repo.ID, 0, []store.Package{{RepoID: f.repo.ID, Filename: name, Name: "a",
		Version: "1", Release: "1", Arch: "noarch", SHA256: shaB, Size: 5}}, "t"); err != nil {
		t.Fatal(err)
	}
	f.st.SetRepoOffload(ctx, f.repo.ID, true)
	ready(t, f.st, shaB)
	f.h = Handler(Deps{Store: f.st, RepoDir: repoDir(f.dir), BaseURL: "https://x", Offload: s3test.New(t).Service(t, f.st)})
	p0, _ := f.st.PackageByFilename(ctx, f.repo.ID, name)
	time.Sleep(5 * time.Millisecond)
	if w := f.get("/r/c/Packages/a/"+name, "1.1.1.1:1"); w.Code != 302 {
		t.Fatalf("%d", w.Code)
	}
	if p1, _ := f.st.PackageByFilename(ctx, f.repo.ID, name); !p1.LastPulled.After(p0.LastPulled) {
		t.Fatal("last_pulled not advanced by a redirected pull")
	}
}

func TestOffloadDebPool(t *testing.T) {
	f := newAptFixture(t)
	ctx := context.Background()
	repos, _ := f.st.ListRepos(ctx)
	repo := repos[0]
	f.st.SetRepoOffload(ctx, repo.ID, true)
	const name = "off_1.0_amd64.deb"
	os.WriteFile(filepath.Join(repoDir(f.dir)(repo.Slug), name), []byte("DEB"), 0o644)
	if _, err := f.st.AddPackage(ctx, store.Package{RepoID: repo.ID, Filename: name, Name: "off", Version: "1.0", Arch: "amd64", Component: "main", SHA256: shaA, Size: 3}); err != nil {
		t.Fatal(err)
	}
	ready(t, f.st, shaA)
	f.h = Handler(Deps{Store: f.st, RepoDir: repoDir(f.dir), BaseURL: "https://x", Offload: s3test.New(t).Service(t, f.st)})
	if w := f.get("/r/"+repo.Slug+"/pool/main/"+name, "1.1.1.1:1"); w.Code != 302 || !strings.Contains(w.Header().Get("Location"), shaA) {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
}
