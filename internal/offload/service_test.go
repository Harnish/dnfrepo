package offload_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dnfrepo/internal/offload"
	"dnfrepo/internal/offload/s3test"
	"dnfrepo/internal/store"
	"dnfrepo/internal/store/storetest"
)

type fix struct {
	st   *store.Store
	s3   *s3test.Fake
	sv   *offload.Service
	dir  string
	repo store.Repo
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func key(sha string) string {
	return "p/sha256/" + sha[:2] + "/" + sha
}

func setup(t *testing.T) *fix {
	t.Helper()
	ctx := context.Background()
	f := &fix{st: storetest.New(t), s3: s3test.New(t), dir: t.TempDir()}
	f.sv = f.s3.Service(t, f.st)
	f.sv.RepoDir = func(string) string { return f.dir }
	f.repo, _ = f.st.CreateRepo(ctx, "r", "r", store.ModePublic, nil)
	if err := f.st.SetRepoOffload(ctx, f.repo.ID, true); err != nil {
		t.Fatal(err)
	}
	f.repo, _ = f.st.RepoBySlug(ctx, "r")
	return f
}

// add records a package whose file holds data but whose recorded content is want.
func (f *fix) add(t *testing.T, name, data, want string) string {
	t.Helper()
	os.WriteFile(filepath.Join(f.dir, name), []byte(data), 0o644)
	if _, err := f.st.AddPackage(context.Background(), store.Package{RepoID: f.repo.ID, Filename: name, Name: name, Version: "1", Release: "1",
		Arch: "noarch", SHA256: sum(want), Size: int64(len(want))}); err != nil {
		t.Fatal(err)
	}
	return sum(want)
}

func (f *fix) sync(t *testing.T) {
	t.Helper()
	if err := f.sv.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (f *fix) age(t *testing.T) {
	t.Helper()
	if _, err := f.st.Pool().Exec(context.Background(), `UPDATE offload_objects SET unwanted_since = unwanted_since - interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
}

func get(remote string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = remote + ":1"
	return r
}

func TestUploadThenRedirect(t *testing.T) {
	f := setup(t)
	f.sv.Local = []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16")}
	sha := f.add(t, "a.rpm", "package data", "package data")
	if u := f.sv.PackageURL(get("1.1.1.1"), f.repo, "a.rpm"); u != "" {
		t.Fatalf("redirected before upload: %s", u)
	}
	f.sync(t)
	if k := f.s3.Keys(); len(k) != 1 || k[0] != key(sha) {
		t.Fatalf("keys %v", k)
	}
	u := f.sv.PackageURL(get("1.1.1.1"), f.repo, "a.rpm")
	if u == "" || strings.Contains(u, "TOPSECRET") || !strings.Contains(u, "X-Amz-Expires=900") || !strings.Contains(u, "a.rpm") {
		t.Fatalf("url %q", u)
	}
	resp, err := f.s3.Srv.Client().Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); string(b) != "package data" {
		t.Fatalf("downloaded %q", b)
	}

	head := get("1.1.1.1")
	head.Method = "HEAD"
	off := f.repo
	off.Offload = false
	var none *offload.Service
	for name, got := range map[string]string{
		"HEAD":         f.sv.PackageURL(head, f.repo, "a.rpm"),
		"local client": f.sv.PackageURL(get("192.168.1.5"), f.repo, "a.rpm"),
		"offload off":  f.sv.PackageURL(get("1.1.1.1"), off, "a.rpm"),
		"unknown file": f.sv.PackageURL(get("1.1.1.1"), f.repo, "b.rpm"),
		"nil service":  none.PackageURL(get("1.1.1.1"), f.repo, "a.rpm"),
	} {
		if got != "" {
			t.Errorf("%s redirected", name)
		}
	}
	f.sync(t)
	if f.s3.Puts() != 1 {
		t.Fatalf("uploaded %d times", f.s3.Puts())
	}
}

func TestSmallFilesStayLocal(t *testing.T) {
	f := setup(t)
	f.sv.MinSize = 0 // the default, 1 MiB
	f.add(t, "a.rpm", "small", "small")
	f.sync(t)
	if k := f.s3.Keys(); len(k) != 0 {
		t.Fatalf("%v", k)
	}
}

func TestCorruptFileIsNotUploaded(t *testing.T) {
	f := setup(t)
	f.add(t, "bad.rpm", "bit rot!", "original")
	good := f.add(t, "good.rpm", "good", "good")
	f.sync(t)
	if k := f.s3.Keys(); len(k) != 1 || k[0] != key(good) {
		t.Fatalf("keys %v", k)
	}
	st, msg, err := f.st.OffloadStats(context.Background())
	if err != nil || st["error"].Count != 1 || st["ready"].Count != 1 || !strings.Contains(msg, "corrupt") {
		t.Fatalf("%v %q %v", st, msg, err)
	}
	os.WriteFile(filepath.Join(f.dir, "bad.rpm"), []byte("original"), 0o644)
	f.st.RetryOffloadErrors(context.Background())
	f.sync(t)
	if len(f.s3.Keys()) != 2 {
		t.Fatal("not retried")
	}
}

func TestOutageStopsRedirectsAndKeepsQueue(t *testing.T) {
	f := setup(t)
	f.add(t, "a.rpm", "aaa", "aaa")
	f.sync(t)
	f.add(t, "b.rpm", "bbb", "bbb")
	f.s3.SetDown(true)
	if err := f.sv.Sync(context.Background()); err == nil {
		t.Fatal("no error from a dead bucket")
	}
	if u := f.sv.PackageURL(get("1.1.1.1"), f.repo, "a.rpm"); u != "" {
		t.Fatal("redirected to a dead bucket")
	}
	if ok, msg := f.sv.Health(); ok || msg == "" || strings.Contains(msg, "TOPSECRET") {
		t.Fatalf("health %v %q", ok, msg)
	}
	f.s3.SetDown(false)
	f.sv.Check(context.Background())
	f.sync(t)
	if f.sv.PackageURL(get("1.1.1.1"), f.repo, "b.rpm") == "" {
		t.Fatal("queue lost in the outage")
	}
}

func TestUnwantedDeletedAfterADay(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.add(t, "a.rpm", "aaa", "aaa")
	keep := f.add(t, "b.rpm", "bbb", "bbb")
	f.sync(t)
	f.st.DeletePackage(ctx, f.repo.ID, "a.rpm")
	f.sync(t)
	if len(f.s3.Keys()) != 2 {
		t.Fatal("deleted at once")
	}
	f.age(t)
	f.sync(t)
	if k := f.s3.Keys(); len(k) != 1 || k[0] != key(keep) {
		t.Fatalf("keys %v", k)
	}
	// wanted again within the day: kept
	f.st.SetRepoOffload(ctx, f.repo.ID, false)
	f.sync(t)
	f.st.SetRepoOffload(ctx, f.repo.ID, true)
	f.age(t)
	f.sync(t)
	if len(f.s3.Keys()) != 1 || f.s3.Puts() != 2 {
		t.Fatalf("keys %v puts %d", f.s3.Keys(), f.s3.Puts())
	}
}

type badImages struct{}

func (badImages) Layers(context.Context, string) (map[string]int64, error) {
	return nil, errors.New("storage fault")
}
func (badImages) BlobPath(string) string { return "" }

func TestFailedListingChangesNothing(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.add(t, "a.rpm", "aaa", "aaa")
	f.sync(t)
	f.st.DeletePackage(ctx, f.repo.ID, "a.rpm")
	f.sync(t)
	f.age(t)
	f.st.SetRegistryRepo(ctx, store.RegistryRepo{Name: "img", Offload: true, Mode: store.ModePublic})
	f.sv.Images = badImages{}
	if err := f.sv.Sync(ctx); err == nil {
		t.Fatal("listing error swallowed")
	}
	if len(f.s3.Keys()) != 1 {
		t.Fatal("deleted after a failed listing")
	}
}

func TestReconcile(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	lost, damaged := f.add(t, "a.rpm", "aaa", "aaa"), f.add(t, "b.rpm", "bbb", "bbb")
	f.sync(t)
	old := time.Now().Add(-48 * time.Hour)
	f.s3.Delete(key(lost))
	f.s3.Set(key(damaged), []byte("b"), old)
	f.s3.Set(key(sum("orphan")), []byte("x"), old)
	f.s3.Set(key(sum("new orphan")), []byte("x"), time.Now())
	f.s3.Set("p/notes.txt", []byte("x"), old) // not ours
	f.s3.Set("p/sha256/zz/"+sum("odd"), []byte("x"), old)
	f.s3.Set("other/file", []byte("x"), old)
	if err := f.sv.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	f.sync(t)
	have := strings.Join(f.s3.Keys(), " ")
	for _, k := range []string{key(lost), key(damaged), key(sum("new orphan")), "p/notes.txt", "p/sha256/zz/" + sum("odd"), "other/file"} {
		if !strings.Contains(have, k) {
			t.Errorf("missing %s", k)
		}
	}
	if strings.Contains(have, sum("orphan")) {
		t.Error("old orphan kept")
	}
	if f.s3.Puts() != 4 {
		t.Errorf("puts %d, want 2 first uploads and 2 repairs", f.s3.Puts())
	}
}
