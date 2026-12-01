package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// StorageCheck reports whether dir can be written within timeout. Writing forces a round trip
// to the server on NFS, where a stat may be answered from cache.
func StorageCheck(dir string, timeout time.Duration) func(context.Context) error {
	f := filepath.Join(dir, ".readyz")
	return probe(func() error { return os.WriteFile(f, []byte("ok"), 0o600) }, timeout)
}

// probe runs fn at most once at a time. A call that hangs (a hard NFS mount blocks forever)
// fails each check after timeout, and later checks wait on that same call instead of
// starting another, so a dead mount never piles up blocked goroutines.
func probe(fn func() error, timeout time.Duration) func(context.Context) error {
	var mu sync.Mutex
	var done chan struct{}
	var res error
	return func(ctx context.Context) error {
		mu.Lock()
		if done == nil {
			d := make(chan struct{})
			done = d
			go func() {
				err := fn()
				mu.Lock()
				res = err
				mu.Unlock()
				close(d)
			}()
		}
		d := done
		mu.Unlock()
		t := time.NewTimer(timeout)
		defer t.Stop()
		select {
		case <-d:
			mu.Lock()
			defer mu.Unlock()
			if done == d {
				done = nil
			}
			return res
		case <-t.C:
			return fmt.Errorf("storage check timed out after %s", timeout)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
