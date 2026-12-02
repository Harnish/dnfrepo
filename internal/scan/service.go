package scan

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dnfrepo/internal/store"
)

// Service queues scans and runs them in the background, one at a time.
// A nil *Service, or one without a Runner for a kind, scans nothing of that kind.
type Service struct {
	Store    *store.Store
	Packages *Runner // SCAN_COMMAND; nil = packages are not scanned
	Images   *Runner // IMAGE_SCAN_COMMAND; nil = images are not scanned
	RepoDir  func(slug string) string
	// Export writes image name@digest as a docker-archive tar (registry.ExportArchive).
	Export  func(ctx context.Context, name, digest string, w io.Writer) error
	TempDir string // where image archives are written while being scanned

	once sync.Once
	kick chan struct{}
}

func (s *Service) kickCh() chan struct{} {
	s.once.Do(func() { s.kick = make(chan struct{}, 1) })
	return s.kick
}

func (s *Service) PackagesEnabled() bool { return s != nil && s.Packages != nil }
func (s *Service) ImagesEnabled() bool   { return s != nil && s.Images != nil && s.Export != nil }

// QueuePackage schedules a scan of the package content with this sha256 hex, unless that
// content already has a result.
func (s *Service) QueuePackage(ctx context.Context, sha string) {
	if s.PackagesEnabled() {
		s.queue(ctx, store.PackageDigest(sha), store.ScanPackage, "", false)
	}
}

// QueueImage schedules a scan of image name's manifest digest.
func (s *Service) QueueImage(ctx context.Context, name, digest string) {
	if s.ImagesEnabled() {
		s.queue(ctx, digest, store.ScanImage, name, false)
	}
}

// Rescan re-queues digest even if it has a result. It reports whether that kind is scanned.
func (s *Service) Rescan(ctx context.Context, digest, kind, image string) (bool, error) {
	if (kind == store.ScanPackage && !s.PackagesEnabled()) || (kind == store.ScanImage && !s.ImagesEnabled()) {
		return false, nil
	}
	return true, s.queue(ctx, digest, kind, image, true)
}

func (s *Service) queue(ctx context.Context, digest, kind, image string, force bool) error {
	if err := s.Store.QueueScan(ctx, digest, kind, image, force); err != nil {
		log.Printf("scan: queue %s: %v", digest, err)
		return err
	}
	s.Kick()
	return nil
}

// Kick wakes the background worker.
func (s *Service) Kick() {
	select {
	case s.kickCh() <- struct{}{}:
	default:
	}
}

// Start runs the worker until ctx ends. Queued scans live in the database, so anything
// pending at a restart is picked up again.
func (s *Service) Start(ctx context.Context) {
	if !s.PackagesEnabled() && !s.ImagesEnabled() {
		return
	}
	kick := s.kickCh()
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			s.Drain(ctx)
			select {
			case <-ctx.Done():
				return
			case <-kick:
			case <-t.C:
			}
		}
	}()
}

// Drain scans everything pending.
func (s *Service) Drain(ctx context.Context) {
	for ctx.Err() == nil {
		p, err := s.Store.PendingScans(ctx, 20)
		if err != nil {
			log.Printf("scan: %v", err)
			return
		}
		if len(p) == 0 {
			return
		}
		for _, sc := range p {
			s.run(ctx, sc)
		}
	}
}

func (s *Service) run(ctx context.Context, sc store.Scan) {
	switch {
	case sc.Kind == store.ScanPackage && s.PackagesEnabled():
		sc.Status, sc.Output = s.scanPackage(ctx, sc.Digest)
	case sc.Kind == store.ScanImage && s.ImagesEnabled():
		sc.Status, sc.Output = s.scanImage(ctx, sc.Image, sc.Digest)
	default:
		sc.Status, sc.Output = store.ScanError, "scanning for "+sc.Kind+"s is not configured"
	}
	if ctx.Err() != nil {
		return // shutting down: leave it pending
	}
	if err := s.Store.SetScan(ctx, sc); err != nil {
		log.Printf("scan: record %s: %v", sc.Digest, err)
	}
}

func (s *Service) scanPackage(ctx context.Context, digest string) (string, string) {
	l, err := s.Store.PackageBySHA(ctx, digest[len("sha256:"):])
	if err != nil {
		return store.ScanError, "no package file with this content: " + err.Error()
	}
	return s.Packages.Run(ctx, filepath.Join(s.RepoDir(l.Slug), l.Filename))
}

func (s *Service) scanImage(ctx context.Context, name, digest string) (string, string) {
	f, err := os.CreateTemp(s.TempDir, "scan-*.tar")
	if err != nil {
		return store.ScanError, err.Error()
	}
	defer os.Remove(f.Name())
	err = s.Export(ctx, name, digest, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return store.ScanError, "export image: " + err.Error()
	}
	return s.Images.Run(ctx, f.Name())
}

// ScanFile scans a package file synchronously (repos that block ingest) and records the result.
func (s *Service) ScanFile(ctx context.Context, sha, path string) store.Scan {
	sc := store.Scan{Digest: store.PackageDigest(sha), Kind: store.ScanPackage}
	sc.Status, sc.Output = s.Packages.Run(ctx, path)
	if err := s.Store.SetScan(ctx, sc); err != nil {
		log.Printf("scan: record %s: %v", sc.Digest, err)
	}
	return sc
}
