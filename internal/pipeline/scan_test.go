package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dnfrepo/internal/scan"
	"dnfrepo/internal/store"
)

// scanner fails any file whose content contains "other" (other-2.0-1.noarch.rpm).
func withScanner(s *Service, fp *fakePub) {
	s.Scan = &scan.Service{Store: s.Store, RepoDir: fp.RepoDir,
		Packages: scan.NewRunner(`sh -c "if grep -q other $0; then echo CVE-9; exit 1; fi" {file}`, 5*time.Second)}
}

func blockIngest(t *testing.T, s *Service, slug string, ingest, promotion bool) {
	t.Helper()
	r, _ := s.Store.RepoBySlug(context.Background(), slug)
	if err := s.Store.SetRepoScan(context.Background(), r.ID, ingest, promotion); err != nil {
		t.Fatal(err)
	}
}

func scanStatus(t *testing.T, s *Service, b []byte) string {
	t.Helper()
	h := sha256.Sum256(b)
	sc, err := s.Store.ScanByDigest(context.Background(), store.PackageDigest(hex.EncodeToString(h[:])))
	if errors.Is(err, store.ErrNotFound) {
		return ""
	}
	return sc.Status
}

func TestUploadBlockedByFailingScan(t *testing.T) {
	s, fp := newSvc(t)
	withScanner(s, fp)
	mkRepo(t, s, fp, "dev", nil)
	blockIngest(t, s, "dev", true, false)
	ctx := context.Background()
	if _, err := s.Upload(ctx, "dev", "other-2.0-1.noarch.rpm", bytes.NewReader(rpmFile(t, "other-2.0-1.noarch.rpm")), "a"); !errors.Is(err, ErrScanFailed) {
		t.Fatalf("failing upload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fp.RepoDir("dev"), "other-2.0-1.noarch.rpm")); !os.IsNotExist(err) {
		t.Fatal("rejected file was placed")
	}
	if pk, _ := s.Store.ListPackages(ctx, 1); len(pk) != 0 {
		t.Fatalf("rows: %v", pk)
	}
	up(t, s, "dev", "hello-1.2.3-4.noarch.rpm") // clean package goes in
	if got := scanStatus(t, s, rpmFile(t, "hello-1.2.3-4.noarch.rpm")); got != store.ScanPass {
		t.Fatalf("clean upload scan %q", got)
	}
}

func TestUploadWithoutBlockingQueuesScan(t *testing.T) {
	s, fp := newSvc(t)
	withScanner(s, fp)
	mkRepo(t, s, fp, "dev", nil)
	up(t, s, "dev", "other-2.0-1.noarch.rpm") // not blocking: stored, scanned later
	if got := scanStatus(t, s, rpmFile(t, "other-2.0-1.noarch.rpm")); got != store.ScanPending {
		t.Fatalf("queued scan %q", got)
	}
}

func TestIngestBatchSkipsFailingFiles(t *testing.T) {
	s, fp := newSvc(t)
	withScanner(s, fp)
	r := mirrorRepo(t, s, fp, "m")
	blockIngest(t, s, "m", true, false)
	ctx := context.Background()
	b, _ := s.Store.CreateBatch(ctx, r.ID)
	dir := t.TempDir()
	files := []StagedFile{stageFile(t, dir, "hello-1.2.3-4.noarch.rpm"), stageFile(t, dir, "other-2.0-1.noarch.rpm")}
	got, err := s.IngestBatch(ctx, "m", b, files, "sync")
	if err != nil || len(got) != 1 || got[0].Filename != "hello-1.2.3-4.noarch.rpm" {
		t.Fatalf("%v %v", got, err)
	}
	// every file rejected: an error, so a cache fill doesn't look like success
	b2, _ := s.Store.CreateBatch(ctx, r.ID)
	if _, err := s.IngestBatch(ctx, "m", b2, []StagedFile{stageFile(t, t.TempDir(), "other-2.0-1.noarch.rpm")}, "sync"); !errors.Is(err, ErrScanFailed) {
		t.Fatalf("all rejected: %v", err)
	}
}

func TestPromotionNeedsPassingScan(t *testing.T) {
	s, fp := newSvc(t)
	withScanner(s, fp)
	dev := mkRepo(t, s, fp, "dev", nil)
	mkRepo(t, s, fp, "prod", &dev.ID)
	blockIngest(t, s, "prod", false, true)
	ctx := context.Background()
	up(t, s, "dev", "hello-1.2.3-4.noarch.rpm")
	if _, err := s.Promote(ctx, "dev", []string{"hello-1.2.3-4.noarch.rpm"}, "a"); !errors.Is(err, ErrScanBlocked) {
		t.Fatalf("pending scan promoted: %v", err)
	}
	s.Scan.Drain(ctx)
	if _, err := s.Promote(ctx, "dev", []string{"hello-1.2.3-4.noarch.rpm"}, "a"); err != nil {
		t.Fatalf("passed scan: %v", err)
	}
	up(t, s, "dev", "other-2.0-1.noarch.rpm")
	s.Scan.Drain(ctx)
	if _, err := s.Promote(ctx, "dev", []string{"other-2.0-1.noarch.rpm"}, "a"); !errors.Is(err, ErrScanBlocked) {
		t.Fatalf("failed scan promoted: %v", err)
	}
}

func stageFile(t *testing.T, dir, name string) StagedFile {
	t.Helper()
	b := rpmFile(t, name)
	p := filepath.Join(dir, name)
	os.WriteFile(p, b, 0o600)
	h := sha256.Sum256(b)
	return StagedFile{Path: p, Filename: name, SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))}
}
