package serve

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dnfrepo/internal/store"
)

func TestCaretFilenameServed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const name = "hello-2.0^20260702git-14.noarch.rpm"
	os.WriteFile(filepath.Join(repoDir(f.dir)("pub"), name), []byte("caret"), 0o644)
	r, _ := f.st.CreateRepo(ctx, "c", "c", store.ModePublic, nil)
	f.st.SetMirror(ctx, store.Mirror{RepoID: r.ID, UpstreamURL: "https://u/", Mode: store.ModeCache})
	f.st.ReplaceCacheEntries(ctx, r.ID, []store.CacheEntry{{Path: "Packages/h/" + name, Href: "Packages/h/" + name, Filename: name, Name: "hello", SHA256: "x", Size: 5}})
	os.MkdirAll(repoDir(f.dir)("c"), 0o755)
	os.WriteFile(filepath.Join(repoDir(f.dir)("c"), name), []byte("caret"), 0o644)
	for _, p := range []string{"/r/pub/" + name, "/r/pub/hello-2.0%5E20260702git-14.noarch.rpm", "/r/c/Packages/h/" + name, "/r/c/Packages/h/hello-2.0%5e20260702git-14.noarch.rpm"} {
		if w := f.get(p, "1.1.1.1:1", nil); w.Code != 200 || w.Body.String() != "caret" {
			t.Errorf("%s: %d %q", p, w.Code, w.Body)
		}
	}
}
