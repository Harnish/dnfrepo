package scan

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dnfrepo/internal/store"
	"dnfrepo/internal/store/storetest"
)

func TestServiceScansQueuedPackagesAndImages(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	dir := t.TempDir()
	repo, _ := st.CreateRepo(ctx, "dev", "dev", store.ModePublic, nil)
	os.MkdirAll(filepath.Join(dir, "dev"), 0o755)
	os.WriteFile(filepath.Join(dir, "dev", "bad-1-1.x86_64.rpm"), []byte("x"), 0o644)
	st.AddPackage(ctx, store.Package{RepoID: repo.ID, Filename: "bad-1-1.x86_64.rpm", Name: "bad", Version: "1", Release: "1", Arch: "x86_64", SHA256: "aa", Size: 1})

	var exported string
	s := &Service{
		Store:    st,
		Packages: NewRunner(`sh -c "case $0 in *bad*) echo CVE; exit 1;; esac" {file}`, time.Second),
		Images:   NewRunner(`sh -c "grep -q IMAGE $0" {file}`, time.Second),
		RepoDir:  func(slug string) string { return filepath.Join(dir, slug) },
		Export: func(_ context.Context, name, digest string, w io.Writer) error {
			exported = name + "@" + digest
			_, err := io.WriteString(w, "IMAGE")
			return err
		},
		TempDir: t.TempDir(),
	}
	s.QueuePackage(ctx, "aa")
	s.QueueImage(ctx, "lib/app", "sha256:img")
	s.QueuePackage(ctx, "gone") // no file anywhere: error, not stuck pending
	s.Drain(ctx)

	for d, want := range map[string]string{"sha256:aa": store.ScanFail, "sha256:img": store.ScanPass, "sha256:gone": store.ScanError} {
		sc, err := st.ScanByDigest(ctx, d)
		if err != nil || sc.Status != want {
			t.Errorf("%s: %+v %v, want %s", d, sc, err, want)
		}
	}
	if sc, _ := st.ScanByDigest(ctx, "sha256:aa"); !strings.Contains(sc.Output, "CVE") {
		t.Errorf("output %q", sc.Output)
	}
	if exported != "lib/app@sha256:img" {
		t.Errorf("exported %q", exported)
	}
	if ents, _ := os.ReadDir(s.TempDir); len(ents) != 0 {
		t.Errorf("temp files left: %d", len(ents))
	}
}

func TestDisabledKindsAreNotQueued(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	var s *Service // no scanning at all
	s.QueuePackage(ctx, "aa")
	if s.PackagesEnabled() || s.ImagesEnabled() {
		t.Fatal("nil service enabled")
	}
	s = &Service{Store: st}
	s.QueuePackage(ctx, "aa")
	s.QueueImage(ctx, "a", "sha256:b")
	if p, _ := st.PendingScans(ctx, 10); len(p) != 0 {
		t.Fatalf("queued with no scanner: %v", p)
	}
}

func TestScanFileRecordsResult(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()
	s := &Service{Store: st, Packages: NewRunner(`false`, time.Second)}
	f := filepath.Join(t.TempDir(), "a.rpm")
	os.WriteFile(f, []byte("x"), 0o644)
	sc := s.ScanFile(ctx, "bb", f)
	got, _ := st.ScanByDigest(ctx, "sha256:bb")
	if sc.Status != store.ScanFail || got.Status != store.ScanFail {
		t.Fatalf("%+v %+v", sc, got)
	}
}
