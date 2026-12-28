package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"dnfrepo/internal/store"
	"dnfrepo/internal/store/storetest"
)

// metaRepo makes meta repo "pv" with $releasever and $basearch, and one release 44/x86_64.
func metaRepo(t *testing.T, s *store.Store) (store.Repo, store.Repo) {
	t.Helper()
	ctx := context.Background()
	r := mustRepo(t, s, "pv", nil)
	if err := s.SetMirror(ctx, store.Mirror{RepoID: r.ID, UpstreamURL: "https://u/$releasever/$basearch/", MetaVars: []string{"releasever", "basearch"},
		Schedule: store.Schedule{Frequency: "daily", TimeOfDay: "03:00", Timezone: "UTC"}}); err != nil {
		t.Fatal(err)
	}
	r, _ = s.RepoBySlug(ctx, "pv")
	rel, err := s.AddRelease(ctx, r, "44", "x86_64", store.Mirror{UpstreamURL: "https://u/44/x86_64/", Schedule: store.Schedule{Frequency: "manual"}})
	if err != nil {
		t.Fatal(err)
	}
	return r, rel
}

func TestMetaRepoReleases(t *testing.T) {
	s := storetest.New(t)
	ctx := context.Background()
	meta, rel := metaRepo(t, s)
	if !meta.IsMeta() || meta.MetaID != nil {
		t.Fatalf("meta: %+v", meta)
	}
	if rel.Slug != "pv-44-x86-64" || rel.IsMeta() || rel.MetaID == nil || *rel.MetaID != meta.ID || rel.Release != "44" || rel.Arch != "x86_64" {
		t.Fatalf("release: %+v", rel)
	}
	if m, err := s.MirrorByRepo(ctx, rel.ID); err != nil || m.UpstreamURL != "https://u/44/x86_64/" {
		t.Fatalf("release mirror: %+v %v", m, err)
	}
	if _, err := s.AddRelease(ctx, meta, "44", "x86_64", store.Mirror{UpstreamURL: "https://u/"}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}
	if got, err := s.ReleaseRepo(ctx, meta.ID, "44", "x86_64"); err != nil || got.ID != rel.ID {
		t.Fatalf("lookup: %+v %v", got, err)
	}
	if _, err := s.ReleaseRepo(ctx, meta.ID, "45", "x86_64"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := s.DeleteRepo(ctx, meta.ID); !errors.Is(err, store.ErrHasReleases) {
		t.Fatalf("delete meta with releases: %v", err)
	}
	if err := s.DeleteRepo(ctx, rel.ID); err != nil {
		t.Fatal(err)
	}
	if rs, _ := s.Releases(ctx, meta.ID); len(rs) != 0 {
		t.Fatalf("releases left: %+v", rs)
	}
	if err := s.DeleteRepo(ctx, meta.ID); err != nil {
		t.Fatal(err)
	}
}

func TestMetaRepoIsNeverSyncedOrLinked(t *testing.T) {
	s := storetest.New(t)
	ctx := context.Background()
	meta, rel := metaRepo(t, s)
	if err := s.ClaimMirror(ctx, meta.ID); !errors.Is(err, store.ErrMetaRepo) {
		t.Fatalf("claim meta: %v", err)
	}
	if m, err := s.ClaimDueMirror(ctx, time.Now().Add(48*time.Hour)); err != nil || m != nil {
		t.Fatalf("scheduler claimed the meta repo: %+v %v", m, err)
	}
	if _, err := s.CreateRepo(ctx, "test", "test", store.ModePublic, &meta.ID); !errors.Is(err, store.ErrChain) {
		t.Fatalf("create behind meta: %v", err)
	}
	other := mustRepo(t, s, "other", nil)
	if err := s.SetPrevious(ctx, other.ID, &meta.ID); !errors.Is(err, store.ErrChain) {
		t.Fatalf("link behind meta: %v", err)
	}
	if err := s.SetPrevious(ctx, other.ID, &rel.ID); err != nil { // a release can be promoted from
		t.Fatal(err)
	}
}

func TestMetaRepoNeedsAnEmptyUnlinkedRepo(t *testing.T) {
	s := storetest.New(t)
	ctx := context.Background()
	m := store.Mirror{UpstreamURL: "https://u/$releasever/", MetaVars: []string{"releasever"}}
	full := mustRepo(t, s, "full", nil)
	if err := s.SetMirror(ctx, store.Mirror{RepoID: full.ID, UpstreamURL: "https://u/"}); err != nil {
		t.Fatal(err)
	}
	s.AddPackage(ctx, store.Package{RepoID: full.ID, Filename: "a.rpm", Name: "a", Version: "1", Release: "1", Arch: "noarch", SHA256: "x", Size: 1})
	dev := mustRepo(t, s, "dev", nil)
	mustRepo(t, s, "next", &dev.ID)
	for _, id := range []int64{full.ID, dev.ID} {
		m.RepoID = id
		if err := s.SetMirror(ctx, m); !errors.Is(err, store.ErrNotEligible) {
			t.Fatalf("repo %d: %v", id, err)
		}
		if r, _ := s.RepoByID(ctx, id); r.IsMeta() {
			t.Fatal("became a meta repo anyway")
		}
	}
}

func TestMetaSettingsReachReleases(t *testing.T) {
	s := storetest.New(t)
	ctx := context.Background()
	meta, rel := metaRepo(t, s)
	other := mustRepo(t, s, "other", nil)
	for _, err := range []error{
		s.UpdateRepo(ctx, meta.ID, "Proton", store.ModeUsers),
		s.SetRepoScan(ctx, meta.ID, true, true),
		s.SetRepoOffload(ctx, meta.ID, true),
		s.SetRepoKeep(ctx, meta.ID, 3, map[string]int{"kernel": 5}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	added, err := s.AddRelease(ctx, meta, "45", "x86_64", store.Mirror{UpstreamURL: "https://u/45/x86_64/"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{rel.ID, added.ID} { // existing and later releases alike
		r, _ := s.RepoByID(ctx, id)
		keep, ov, _ := s.RepoKeep(ctx, id)
		if r.Mode != store.ModeUsers || !r.ScanBlockIngest || !r.Offload || keep != 3 || ov["kernel"] != 5 {
			t.Fatalf("release did not follow: %+v keep %d %v", r, keep, ov)
		}
	}
	if r, _ := s.RepoByID(ctx, rel.ID); r.Name == "Proton" {
		t.Fatal("release renamed")
	}
	if r, _ := s.RepoByID(ctx, other.ID); r.Mode != store.ModePublic || r.Offload || r.Keep != 0 {
		t.Fatalf("unrelated repo changed: %+v", r)
	}
	// the mode is locked once any release has packages
	s.AddPackage(ctx, store.Package{RepoID: rel.ID, Filename: "a.rpm", Name: "a", Version: "1", Release: "1", Arch: "noarch", SHA256: "x", Size: 1})
	if err := s.SetMirror(ctx, store.Mirror{RepoID: meta.ID, UpstreamURL: "https://u/$releasever/$basearch/", MetaVars: []string{"releasever", "basearch"}, Mode: store.ModeCache}); !errors.Is(err, store.ErrModeChange) {
		t.Fatalf("mode change: %v", err)
	}
}
