package imagemirror

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"dnfrepo/internal/access"
	"dnfrepo/internal/registry"
	"dnfrepo/internal/registry/registrytest"
	"dnfrepo/internal/secretbox"
	"dnfrepo/internal/store"
	"dnfrepo/internal/store/storetest"
)

type env struct {
	m   *Mirrors
	f   *fakeUp
	st  *store.Store
	reg *registry.Registry
	now time.Time
}

func setup(t *testing.T) *env {
	t.Helper()
	st := storetest.New(t)
	reg, err := registry.New(context.Background(), registry.Config{Root: t.TempDir(), Policy: &registry.Policy{Store: st, Throttle: access.NewThrottle()}})
	if err != nil {
		t.Fatal(err)
	}
	f := newFake(t)
	f.bearer = true
	box, _ := secretbox.New("test-secret-key-test-secret-key!")
	e := &env{f: f, st: st, reg: reg, now: time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)}
	e.m = &Mirrors{Store: st, Reg: reg, Box: box, StagingDir: t.TempDir(), Scheme: "http", Now: func() time.Time { return e.now }}
	return e
}

func (e *env) add(t *testing.T, repo string, platforms []string, keep int) store.ImageMirror {
	t.Helper()
	r, err := ParseRef(e.f.host() + "/" + repo + ":latest")
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.st.AddImageMirror(context.Background(), store.ImageMirror{Upstream: r.Name(), Tag: r.Tag, LocalName: "mirror/" + repo, Platforms: platforms, Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *env) run(t *testing.T, id int64) store.ImageMirror {
	t.Helper()
	e.m.RunOne(context.Background(), id)
	m, err := e.st.ImageMirrorByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *env) tag(t *testing.T, name, tag string) string {
	t.Helper()
	d, err := e.reg.TagDigest(context.Background(), name, tag)
	if err != nil {
		t.Fatalf("%s:%s: %v", name, tag, err)
	}
	return d
}

func TestRunCopiesAllPlatformsDigestMatches(t *testing.T) {
	e := setup(t)
	up := e.f.fakeIndex(t, "plex/pms", "latest", "linux/amd64", "linux/arm64")
	m := e.run(t, e.add(t, "plex/pms", nil, 3).ID)
	if m.LastStatus != StatusDownloaded || m.LastError != "" || m.UpstreamDigest != up {
		t.Fatalf("%+v", m)
	}
	if got := e.tag(t, "mirror/plex/pms", "latest"); got != up {
		t.Fatalf("latest %s, upstream %s", got, up)
	}
	if got := e.tag(t, "mirror/plex/pms", "latest-20261123"); got != up {
		t.Fatalf("dated %s", got)
	}
	if r, _ := e.st.RegistryRepoByName(context.Background(), "mirror/plex/pms"); r.Mode != store.ModePublic || r.Listed {
		t.Fatalf("settings %+v", r)
	}
}

func TestRunSecondTimeUpToDate(t *testing.T) {
	e := setup(t)
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	id := e.add(t, "a/b", nil, 3).ID
	e.run(t, id)
	before := e.f.gets()
	if m := e.run(t, id); m.LastStatus != StatusUpToDate {
		t.Fatalf("%+v", m)
	}
	if e.f.gets() != before {
		t.Fatalf("blobs downloaded on an up-to-date run")
	}
}

func TestRunSubsetDropsAttestation(t *testing.T) {
	e := setup(t)
	up := e.f.fakeIndex(t, "a/b", "latest", "linux/amd64", "linux/arm64")
	m := e.run(t, e.add(t, "a/b", []string{"linux/amd64"}, 3).ID)
	if m.LastStatus != StatusDownloaded {
		t.Fatalf("%+v", m)
	}
	got := e.tag(t, "mirror/a/b", "latest")
	if got == up {
		t.Fatal("subset kept upstream digest")
	}
	ts, err := e.reg.Tags(context.Background(), "mirror/a/b")
	if err != nil || len(ts) == 0 || strings.Join(ts[0].Arches, ",") != "linux/amd64" {
		t.Fatalf("arches %+v %v", ts, err)
	}
}

func TestRunMissingPlatformFailsKeepsOld(t *testing.T) {
	e := setup(t)
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64", "linux/arm/v7")
	mr := e.add(t, "a/b", []string{"linux/amd64", "linux/arm/v7"}, 3)
	e.run(t, mr.ID)
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64") // upstream dropped arm/v7
	m := e.run(t, mr.ID)
	if m.LastStatus != "error" || !strings.Contains(m.LastError, "linux/arm/v7") {
		t.Fatalf("%+v", m)
	}
	vs, _ := e.st.ImageVersions(context.Background(), mr.ID)
	if len(vs) != 1 || e.tag(t, "mirror/a/b", "latest") != vs[0].Digest {
		t.Fatalf("old copy moved: %+v", vs)
	}
}

func TestRunRetentionAndSameDay(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, tok, err := e.st.CreatePushToken(ctx, "ci", "test")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(e.reg.FrontHandler())
	defer srv.Close()
	if _, st := registrytest.Push(t, srv.URL, "mirror/a/b", "latest-20260101", "ci", tok); st != 0 {
		t.Fatalf("push %d", st)
	}
	id := e.add(t, "a/b", nil, 2).ID
	for i := 0; i < 3; i++ {
		e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
		if m := e.run(t, id); m.LastStatus != StatusDownloaded {
			t.Fatalf("run %d: %+v", i, m)
		}
	}
	if _, err := e.reg.TagDigest(ctx, "mirror/a/b", "latest-20261123"); !errors.Is(err, registry.ErrNoSuchTag) {
		t.Fatalf("oldest not pruned: %v", err)
	}
	for _, tg := range []string{"latest-20261123-2", "latest-20261123-3", "latest-20260101"} {
		e.tag(t, "mirror/a/b", tg)
	}
	if vs, _ := e.st.ImageVersions(ctx, id); len(vs) != 2 || vs[0].Tag != "latest-20261123-3" {
		t.Fatalf("ledger %+v", vs)
	}
}

func TestRunRecopiesAfterPushOverTag(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	up := e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	id := e.add(t, "a/b", nil, 3).ID
	e.run(t, id)
	_, tok, _ := e.st.CreatePushToken(ctx, "ci", "test")
	srv := httptest.NewServer(e.reg.FrontHandler())
	defer srv.Close()
	if _, st := registrytest.Push(t, srv.URL, "mirror/a/b", "latest", "ci", tok); st != 0 {
		t.Fatalf("push %d", st)
	}
	if m := e.run(t, id); m.LastStatus != StatusDownloaded {
		t.Fatalf("%+v", m)
	}
	if got := e.tag(t, "mirror/a/b", "latest"); got != up {
		t.Fatalf("latest %s", got)
	}
}

func TestRunGCBusy(t *testing.T) {
	e := setup(t)
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	id := e.add(t, "a/b", nil, 3).ID
	e.reg.Gate().Close(time.Second)
	defer e.reg.Gate().Open()
	if m := e.run(t, id); m.LastStatus != "error" || !strings.Contains(m.LastError, "registry busy (garbage collection)") {
		t.Fatalf("%+v", m)
	}
}

func TestCredentialedMirrorDefaultsToUsers(t *testing.T) {
	e := setup(t)
	e.f.user, e.f.pass = "u", "pw"
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	mr := e.add(t, "a/b", nil, 3)
	sealed, _ := e.m.Box.Seal("pw")
	u := "u"
	if err := e.st.UpdateImageMirror(context.Background(), mr.ID, nil, 3, &u, sealed, false); err != nil {
		t.Fatal(err)
	}
	if m := e.run(t, mr.ID); m.LastStatus != StatusDownloaded {
		t.Fatalf("%+v", m)
	}
	if r, _ := e.st.RegistryRepoByName(context.Background(), "mirror/a/b"); r.Mode != store.ModeUsers {
		t.Fatalf("settings %+v", r)
	}
}

func TestStagingRemovedAfterRun(t *testing.T) {
	e := setup(t)
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	ok := e.add(t, "a/b", nil, 3)
	bad := e.add(t, "a/c", []string{"linux/s390x"}, 3) // a/c does not exist upstream
	e.run(t, ok.ID)
	e.run(t, bad.ID)
	if ents, _ := os.ReadDir(e.m.StagingDir); len(ents) != 0 {
		t.Fatalf("staging left: %v", ents)
	}
}

func TestInspectListsPlatforms(t *testing.T) {
	e := setup(t)
	up := e.f.fakeIndex(t, "a/b", "latest", "linux/amd64", "linux/arm/v7")
	dg, ps, err := e.m.Inspect(context.Background(), e.f.host()+"/a/b:latest", "", "")
	if err != nil || dg != up || strings.Join(ps, ",") != "linux/amd64,linux/arm/v7" {
		t.Fatalf("%s %v %v", dg, ps, err)
	}
	e.f.fakeSingle(t, "a/s", "latest")
	if _, ps, err := e.m.Inspect(context.Background(), e.f.host()+"/a/s", "", ""); err != nil || len(ps) != 0 {
		b, _ := json.Marshal(ps)
		t.Fatalf("single: %s %v", b, err)
	}
}

func TestCredentialedRowExistsEvenIfImportFails(t *testing.T) {
	e := setup(t)
	e.f.user, e.f.pass = "u", "pw"
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	mr := e.add(t, "a/b", nil, 3)
	sealed, _ := e.m.Box.Seal("pw")
	u := "u"
	e.st.UpdateImageMirror(context.Background(), mr.ID, nil, 3, &u, sealed, false)
	e.reg.Gate().Close(time.Second) // import refused: the settings row must already say users
	defer e.reg.Gate().Open()
	e.run(t, mr.ID)
	if r, _ := e.st.RegistryRepoByName(context.Background(), "mirror/a/b"); r.Mode != store.ModeUsers {
		t.Fatalf("settings %+v", r)
	}
}

func TestPlatformChangeDuringRunIsApplied(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64", "linux/arm64")
	mr := e.add(t, "a/b", nil, 3)
	once := false
	e.m.beforeImport = func() { // an admin's PUT lands while the run is staging
		if !once {
			once = true
			e.st.UpdateImageMirror(ctx, mr.ID, []string{"linux/arm64"}, 3, nil, nil, true)
		}
	}
	e.run(t, mr.ID)
	e.run(t, mr.ID)
	ts, err := e.reg.Tags(ctx, "mirror/a/b")
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range ts {
		if tg.Name == "latest" && strings.Join(tg.Arches, ",") != "linux/arm64" {
			t.Fatalf("latest still has %v", tg.Arches)
		}
	}
}

func TestTriggerRefusesWhileRunning(t *testing.T) {
	e := setup(t)
	mr := e.add(t, "a/b", nil, 3)
	e.m.claim(mr.ID)
	if err := e.m.Trigger(context.Background(), mr.ID); !errors.Is(err, ErrRunning) {
		t.Fatalf("%v", err)
	}
	e.m.release(mr.ID)
}

func TestStalledUpstreamTimesOutAndReleases(t *testing.T) {
	e := setup(t)
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	e.f.stall = true
	e.m.RunTimeout = 300 * time.Millisecond
	id := e.add(t, "a/b", nil, 3).ID
	done := make(chan error, 1)
	go func() { done <- e.m.RunOne(context.Background(), id) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("stalled run succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run hung on a stalled upstream")
	}
	if !e.m.claim(id) {
		t.Fatal("claim not released")
	}
}

func TestPruneKeepsRepushedDatedTag(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, tok, _ := e.st.CreatePushToken(ctx, "ci", "test")
	srv := httptest.NewServer(e.reg.FrontHandler())
	defer srv.Close()
	id := e.add(t, "a/b", nil, 1).ID
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	e.run(t, id)
	if _, st := registrytest.Push(t, srv.URL, "mirror/a/b", "latest-20261123", "ci", tok); st != 0 {
		t.Fatalf("push %d", st)
	}
	pushed := e.tag(t, "mirror/a/b", "latest-20261123")
	e.f.fakeIndex(t, "a/b", "latest", "linux/amd64")
	e.run(t, id)
	if got := e.tag(t, "mirror/a/b", "latest-20261123"); got != pushed {
		t.Fatalf("re-pushed dated tag changed: %s", got)
	}
}

func TestTagsNewestFirst(t *testing.T) {
	e := setup(t)
	e.f.bearer = true
	for _, tag := range []string{"latest", "1.9.2", "1.10.0", "1.10.0-beta1", "2.0"} {
		e.f.fakeSingle(t, "a/b", tag)
	}
	e.f.extraTags = []string{"../evil", "bad tag"}
	// The upstream's tag in the reference is ignored: listing is for picking one.
	got, err := e.m.Tags(context.Background(), e.f.host()+"/a/b:whatever", "", "")
	if err != nil || strings.Join(got, ",") != "2.0,1.10.0-beta1,1.10.0,1.9.2,latest" {
		t.Fatalf("%v %v", got, err)
	}
}
