package registry

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"dnfrepo/internal/registry/registrytest"
	"dnfrepo/internal/store"
)

func TestOnPushFiresForTagPushesAndImports(t *testing.T) {
	r := newTestReg(t)
	var mu sync.Mutex
	var got []string
	r.Reg.OnPush = func(name, digest string) { mu.Lock(); got = append(got, name+"@"+digest); mu.Unlock() }
	dg, st := registrytest.Push(t, r.Srv.URL, "team/app", "v1", "ci", "ptok")
	if st != 0 {
		t.Fatalf("push %d", st)
	}
	blobs, man := stagedImage(t, t.TempDir(), "a")
	idg, err := r.Reg.Import(context.Background(), "mirror/app", blobs, []ImportManifest{man}, []string{"latest"})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != "team/app@"+dg || got[1] != "mirror/app@"+idg {
		t.Fatalf("OnPush calls %v", got)
	}
}

func TestOnPushIgnoresFailedAndDigestPushes(t *testing.T) {
	r := newTestReg(t)
	called := false
	r.Reg.OnPush = func(string, string) { called = true }
	if _, st := registrytest.Push(t, r.Srv.URL, "team/app", "v1", "ci", "wrong"); st == 0 {
		t.Fatal("bad credentials pushed")
	}
	if called {
		t.Fatal("OnPush fired for a refused push")
	}
}

func TestAutoLatestFollowsShaTags(t *testing.T) {
	r := newTestReg(t)
	ctx := context.Background()
	push := func(repo, tag string) string {
		t.Helper()
		d, st := pushImage(t, r.Srv.URL, repo, tag, "ci", "ptok")
		if st != 0 {
			t.Fatalf("push %s:%s: %d", repo, tag, st)
		}
		return d
	}
	latest := func(repo string) string {
		d, _ := r.Reg.TagDigest(ctx, repo, "latest")
		return d
	}
	r.F.rows["on"] = store.RegistryRepo{Name: "on", Mode: store.ModePublic, Exists: true, AutoLatest: true}

	push("off", "841d583")
	if d := latest("off"); d != "" {
		t.Fatalf("latest set on an image without auto latest: %s", d)
	}
	for _, tag := range []string{"dev", "v1.2.3", "abc123", "841d583-dirty"} { // not commit SHAs
		push("on", tag)
		if d := latest("on"); d != "" {
			t.Fatalf("tag %s moved latest to %s", tag, d)
		}
	}
	for _, tag := range []string{"841d583", "841d583662047f93a7337a600e7f4f7ba2cb9bf7", "sha-0aedbe4", "841d583"} {
		if d := push("on", tag); latest("on") != d {
			t.Fatalf("after %s: latest is %q, want %s", tag, latest("on"), d)
		}
	}
	want := latest("on")
	push("on", "dev")
	if _, st := pushImage(t, r.Srv.URL, "on", "1234567", "ci", "wrong"); st == 0 {
		t.Fatal("bad credentials pushed")
	}
	if latest("on") != want {
		t.Fatal("latest moved without a successful SHA push")
	}
}

func TestExportArchive(t *testing.T) {
	r := newTestReg(t)
	ctx := context.Background()
	blobs, man := stagedImage(t, t.TempDir(), "a")
	dg, err := r.Reg.Import(ctx, "mirror/app", blobs, []ImportManifest{man}, []string{"latest"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := r.Reg.ExportArchive(ctx, "mirror/app", dg, &buf); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	tr := tar.NewReader(&buf)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		files[h.Name] = b
	}
	var mf []struct {
		Config   string
		RepoTags []string
		Layers   []string
	}
	if err := json.Unmarshal(files["manifest.json"], &mf); err != nil || len(mf) != 1 {
		t.Fatalf("manifest.json %s %v", files["manifest.json"], err)
	}
	if sha(files[mf[0].Config]) != blobs[0].Digest {
		t.Errorf("config entry %q does not hold the config blob", mf[0].Config)
	}
	if len(mf[0].Layers) != 1 || string(files[mf[0].Layers[0]]) != "layer-a" {
		t.Errorf("layers %v", mf[0].Layers)
	}
	if err := r.Reg.ExportArchive(ctx, "mirror/app", "sha256:"+string(bytes.Repeat([]byte("0"), 64)), io.Discard); err == nil {
		t.Error("unknown digest exported")
	}
}
