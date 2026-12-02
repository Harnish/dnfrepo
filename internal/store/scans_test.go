package store_test

import (
	"context"
	"testing"

	"dnfrepo/internal/store"
	"dnfrepo/internal/store/storetest"
)

func TestScanQueueAndResults(t *testing.T) {
	s := storetest.New(t)
	ctx := context.Background()
	if err := s.QueueScan(ctx, "sha256:aa", store.ScanPackage, "", false); err != nil {
		t.Fatal(err)
	}
	s.QueueScan(ctx, "sha256:bb", store.ScanImage, "lib/app", false)
	p, err := s.PendingScans(ctx, 10)
	if err != nil || len(p) != 2 {
		t.Fatalf("pending %v %v", p, err)
	}
	if err := s.SetScan(ctx, store.Scan{Digest: "sha256:aa", Kind: store.ScanPackage, Status: store.ScanFail, Output: "CVE-1"}); err != nil {
		t.Fatal(err)
	}
	// queueing known content again keeps its result; force re-queues it
	s.QueueScan(ctx, "sha256:aa", store.ScanPackage, "", false)
	if sc, _ := s.ScanByDigest(ctx, "sha256:aa"); sc.Status != store.ScanFail || sc.Output != "CVE-1" || sc.ScannedAt == nil {
		t.Fatalf("after re-queue: %+v", sc)
	}
	st, err := s.ScanStatuses(ctx, []string{"sha256:aa", "sha256:bb", "sha256:zz"})
	if err != nil || st["sha256:aa"] != store.ScanFail || st["sha256:bb"] != store.ScanPending || st["sha256:zz"] != "" {
		t.Fatalf("statuses %v %v", st, err)
	}
	s.QueueScan(ctx, "sha256:aa", store.ScanPackage, "", true)
	if sc, _ := s.ScanByDigest(ctx, "sha256:aa"); sc.Status != store.ScanPending {
		t.Fatalf("forced: %+v", sc)
	}
	if _, err := s.ScanByDigest(ctx, "sha256:zz"); err != store.ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
}

func TestRepoScanPolicy(t *testing.T) {
	s := storetest.New(t)
	ctx := context.Background()
	r := mustRepo(t, s, "dev", nil)
	if r.ScanBlockIngest || r.ScanBlockPromotion {
		t.Fatalf("defaults %+v", r)
	}
	if err := s.SetRepoScan(ctx, r.ID, true, false); err != nil {
		t.Fatal(err)
	}
	got, _ := s.RepoByID(ctx, r.ID)
	if !got.ScanBlockIngest || got.ScanBlockPromotion {
		t.Fatalf("after set %+v", got)
	}
}
