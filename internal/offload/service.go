package offload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dnfrepo/internal/access"
	"dnfrepo/internal/store"
)

const (
	// DefaultMinSize: below this, the extra round trip of a redirect costs more than it saves.
	DefaultMinSize = 1 << 20
	unwantedGrace  = 24 * time.Hour // downloads in progress finish before an object is deleted
	uploadTimeout  = 6 * time.Hour
	uploadsPerPass = 50 // then look again at what is wanted
)

// Images is what the worker needs from the container registry.
type Images interface {
	// Layers maps the sha256 hex of every layer of every tag (all platforms) to its size.
	Layers(ctx context.Context, image string) (map[string]int64, error)
	// BlobPath is the local file of a blob.
	BlobPath(sha string) string
}

// Service decides which downloads are redirected to the bucket and keeps the bucket filled.
// A nil *Service redirects nothing.
type Service struct {
	Store   *store.Store
	Bucket  *Bucket
	RepoDir func(slug string) string
	Images  Images         // nil: no container registry
	Trusted []netip.Prefix // proxies whose X-Forwarded-For counts
	Local   []netip.Prefix // clients always served locally
	MinSize int64          // <= 0 means DefaultMinSize

	mu      sync.Mutex
	healthy bool
	lastErr string

	once sync.Once
	kick chan struct{}
}

func (s *Service) Enabled() bool { return s != nil }

func (s *Service) minSize() int64 {
	if s.MinSize > 0 {
		return s.MinSize
	}
	return DefaultMinSize
}

// Health reports whether the bucket passed its last check, and why not.
func (s *Service) Health() (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.healthy, s.lastErr
}

// Check tests the bucket. Until it has passed once, and whenever it fails, nothing is redirected.
func (s *Service) Check(ctx context.Context) bool {
	err := s.Bucket.check(ctx)
	if err != nil && ctx.Err() != nil {
		return false // shutting down
	}
	s.mu.Lock()
	was := s.healthy
	s.healthy, s.lastErr = err == nil, ""
	if err != nil {
		s.lastErr = err.Error()
	}
	s.mu.Unlock()
	if err != nil && was {
		log.Printf("offload: bucket check failed, serving downloads locally: %v", err)
	} else if err == nil && !was {
		log.Printf("offload: bucket reachable")
	}
	return err == nil
}

// PackageURL returns where to redirect the download of a package, or "" to serve it locally.
// The caller has already checked access.
func (s *Service) PackageURL(r *http.Request, repo store.Repo, filename string) string {
	if !repo.Offload || !s.mayRedirect(r) {
		return ""
	}
	p, err := s.Store.PackageByFilename(r.Context(), repo.ID, filename)
	if err != nil {
		return ""
	}
	return s.url(r.Context(), p.SHA256, filename)
}

// BlobURL is PackageURL for a blob of a container image.
func (s *Service) BlobURL(r *http.Request, image, sha string) string {
	if !s.mayRedirect(r) {
		return ""
	}
	if row, err := s.Store.RegistryRepoByName(r.Context(), image); err != nil || !row.Offload {
		return ""
	}
	return s.url(r.Context(), sha, "")
}

func (s *Service) mayRedirect(r *http.Request) bool {
	if s == nil || r.Method != http.MethodGet { // a presigned URL is only good for its own method
		return false
	}
	if ok, _ := s.Health(); !ok {
		return false
	}
	ip := access.ClientIP(r, s.Trusted)
	for _, p := range s.Local {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func (s *Service) url(ctx context.Context, sha, filename string) string {
	if !shaRe.MatchString(sha) {
		return ""
	}
	if ok, err := s.Store.OffloadIsReady(ctx, sha); err != nil || !ok {
		return ""
	}
	u, err := s.Bucket.presign(ctx, sha, filename)
	if err != nil {
		log.Printf("offload: sign %s: %v", sha, err)
		return ""
	}
	return u
}

func (s *Service) kickCh() chan struct{} {
	s.once.Do(func() { s.kick = make(chan struct{}, 1) })
	return s.kick
}

// Kick wakes the worker: content or settings changed.
func (s *Service) Kick() {
	if s == nil {
		return
	}
	select {
	case s.kickCh() <- struct{}{}:
	default:
	}
}

// Start runs the health check and the worker until ctx ends.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		return
	}
	go func() {
		for t := time.NewTicker(time.Minute); ; {
			s.Check(ctx)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	}()
	go func() {
		tick := time.NewTicker(5 * time.Minute)
		defer tick.Stop()
		var reconciled time.Time
		for {
			if s.Check(ctx) {
				if time.Since(reconciled) > 24*time.Hour {
					if err := s.Reconcile(ctx); err != nil {
						log.Printf("offload: reconcile: %v", err)
					} else {
						reconciled = time.Now()
					}
				}
				if err := s.Sync(ctx); err != nil {
					log.Printf("offload: %v", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-s.kickCh():
			case <-tick.C:
				if err := s.Store.RetryOffloadErrors(ctx); err != nil {
					log.Printf("offload: %v", err)
				}
			}
		}
	}()
}

// wanted is everything the bucket should hold. Any error must stop the pass: a partial answer
// would mark live content unwanted.
func (s *Service) wanted(ctx context.Context) (map[string]int64, error) {
	want, err := s.Store.OffloadPackages(ctx, s.minSize())
	if err != nil {
		return nil, err
	}
	if s.Images == nil {
		return want, nil
	}
	imgs, err := s.Store.OffloadImages(ctx)
	if err != nil {
		return nil, err
	}
	for _, name := range imgs {
		ls, err := s.Images.Layers(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("list layers of %s: %w", name, err)
		}
		for sha, n := range ls {
			if n >= s.minSize() && shaRe.MatchString(sha) {
				want[sha] = n
			}
		}
	}
	return want, nil
}

// Sync works out what the bucket should hold, uploads what is missing (one file at a time) and
// deletes what has been unwanted for a day. Only the worker calls it, never concurrently.
func (s *Service) Sync(ctx context.Context) error {
	for ctx.Err() == nil {
		want, err := s.wanted(ctx)
		if err != nil {
			return err
		}
		if err := s.Store.SetOffloadWanted(ctx, want); err != nil {
			return err
		}
		gone, err := s.Store.TakeUnwantedOffload(ctx, unwantedGrace)
		if err != nil {
			return err
		}
		for _, sha := range gone {
			if err := s.Bucket.remove(ctx, sha); err != nil {
				log.Printf("offload: delete %s: %v (the daily check retries)", sha, err)
			}
		}
		todo, err := s.Store.PendingOffload(ctx, uploadsPerPass)
		if err != nil {
			return err
		}
		if len(todo) == 0 {
			return nil
		}
		for _, o := range todo {
			status, msg := store.OffloadReady, ""
			if err := s.upload(ctx, o); err != nil {
				if ctx.Err() != nil {
					return nil // shutting down: it stays pending
				}
				if !s.Check(ctx) {
					return fmt.Errorf("bucket unreachable: %w", err) // it stays pending
				}
				log.Printf("offload: upload %s: %v", o.SHA256, err)
				status, msg = store.OffloadError, err.Error()
			}
			if err := s.Store.SetOffloadStatus(ctx, o.SHA256, status, msg); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) open(ctx context.Context, sha string) (*os.File, error) {
	l, err := s.Store.PackageBySHA(ctx, sha)
	if err == nil {
		return os.Open(filepath.Join(s.RepoDir(l.Slug), l.Filename))
	}
	if errors.Is(err, store.ErrNotFound) && s.Images != nil {
		return os.Open(s.Images.BlobPath(sha))
	}
	return nil, err
}

func (s *Service) upload(ctx context.Context, o store.OffloadObject) error {
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	f, err := s.open(ctx, o.SHA256)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != o.SHA256 || n != o.Size {
		return fmt.Errorf("local file is corrupt: %d bytes with sha256 %s, want %d bytes", n, got, o.Size)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return s.Bucket.put(ctx, o.SHA256, f, n)
}

// Reconcile compares the bucket with the database: lost or damaged objects are uploaded again,
// and objects nothing knows about are deleted once they are a day old.
func (s *Service) Reconcile(ctx context.Context) error {
	have, err := s.Bucket.list(ctx)
	if err != nil {
		return err
	}
	rows, err := s.Store.OffloadObjects(ctx)
	if err != nil {
		return err
	}
	for _, o := range rows {
		if got, ok := have[o.SHA256]; o.Status == store.OffloadReady && (!ok || got.size != o.Size) {
			if err := s.Store.SetOffloadStatus(ctx, o.SHA256, store.OffloadPending, ""); err != nil {
				return err
			}
		}
		delete(have, o.SHA256)
	}
	for sha, o := range have {
		if time.Since(o.modified) > unwantedGrace {
			if err := s.Bucket.remove(ctx, sha); err != nil {
				return err
			}
		}
	}
	return nil
}
