package mirror

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"dnfrepo/internal/store"
)

// A cache download still running when its repo is destroyed must not write anything back.
func TestDestroyDuringFill(t *testing.T) {
	e, p, en := refreshed(t, fakeOpts{})
	e.up.Block = make(chan struct{})
	done := make(chan struct{})
	go func() { e.s.Fetch(context.Background(), e.repo, en, &bytes.Buffer{}); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); e.up.Hits(p.Href) < 1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("fetch never reached upstream")
		}
	}
	if err := e.s.Destroy(context.Background(), e.repo); err != nil {
		t.Fatal(err)
	}
	close(e.up.Block)
	<-done
	e.s.wg.Wait()
	if _, err := e.st.RepoByID(context.Background(), e.repo.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("repo row: %v", err)
	}
	if f := append(e.repoFiles(), e.stagedFiles()...); len(f) != 0 {
		t.Fatalf("files written back: %v", f)
	}
	if _, err := os.Stat(e.pub.RepoDir("m")); !os.IsNotExist(err) {
		t.Fatal("repo dir still there")
	}
}
