package mirror

import (
	"bytes"
	"context"
	"testing"
)

const caretPkg = "hello-2.0^20260702git-14^git1.fc45.noarch"

// "^" is valid in rpm versions (snapshots after a release); RPM Fusion and Fedora use it.
func TestCaretVersionSyncs(t *testing.T) {
	e := newSyncEnv(t, fakeOpts{}, nil)
	e.add(caretPkg)
	if _, err := e.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := e.rows(); len(r) != 1 || r[0].Filename != caretPkg+".rpm" || r[0].Version != "2.0^20260702git" {
		t.Fatalf("rows: %+v", r)
	}
}

func TestCaretVersionCached(t *testing.T) {
	e := newSyncEnv(t, fakeOpts{}, cacheMode)
	p := e.add(caretPkg)
	if _, err := e.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	en, err := e.st.CacheEntryByPath(context.Background(), e.repo.ID, p.Href)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := e.s.Fetch(context.Background(), e.repo, en, &b); err != nil || !bytes.Equal(b.Bytes(), p.Body) {
		t.Fatalf("fetch: %v, %d bytes", err, b.Len())
	}
	e.s.wg.Wait()
	if len(e.rows()) != 1 {
		t.Fatal("not stored")
	}
}

func TestSafeHrefStillRejects(t *testing.T) {
	for _, h := range []string{"../a^1.rpm", "a/../b.rpm", "a%5e.rpm", `a\b.rpm`, "a?b.rpm", "a#b.rpm", "http://h/a.rpm", "/a.rpm", "a b.rpm", "a$b.rpm"} {
		if safeHref(h) {
			t.Errorf("accepted %q", h)
		}
	}
}
