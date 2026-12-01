package api

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadyzReportsStorage(t *testing.T) {
	fail := errors.New("nas down")
	var err error
	_, h, _ := routerEnvWith(t, func(d *Deps) { d.Ready = func(context.Context) error { return err } })
	if w := call(h, "GET", "/readyz", nil, false); w.Code != 200 {
		t.Fatalf("healthy readyz: %d", w.Code)
	}
	err = fail
	if w := call(h, "GET", "/readyz", nil, false); w.Code != 503 {
		t.Fatalf("failing readyz: %d", w.Code)
	}
	if w := call(h, "GET", "/healthz", nil, false); w.Code != 200 { // liveness never depends on storage
		t.Fatalf("healthz while storage fails: %d", w.Code)
	}
}

func TestReadyzWithoutCheck(t *testing.T) {
	_, h, _ := routerEnv(t)
	if w := call(h, "GET", "/readyz", nil, false); w.Code != 200 {
		t.Fatalf("readyz: %d", w.Code)
	}
}

func TestStorageCheck(t *testing.T) {
	dir := t.TempDir()
	if err := StorageCheck(dir, time.Second)(context.Background()); err != nil {
		t.Fatalf("writable dir: %v", err)
	}
	if err := StorageCheck(filepath.Join(dir, "missing"), time.Second)(context.Background()); err == nil {
		t.Fatal("missing dir passed")
	}
}

func TestProbeTimesOutAndDoesNotPileUp(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	check := probe(func() error { calls.Add(1); <-release; return nil }, 20*time.Millisecond)
	for i := 0; i < 3; i++ {
		if err := check(context.Background()); err == nil {
			t.Fatal("hung probe passed")
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("hung probe started %d times, want 1", n)
	}
	close(release)
	time.Sleep(10 * time.Millisecond)
	if err := check(context.Background()); err != nil {
		t.Fatalf("after recovery: %v", err)
	}
}
