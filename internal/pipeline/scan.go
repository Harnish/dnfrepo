package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dnfrepo/internal/store"
)

var (
	ErrScanFailed  = errors.New("security scan did not pass")
	ErrScanBlocked = errors.New("target repo accepts only packages whose security scan passed")
)

// admit reports whether a repo that blocks ingest may take this file: a known pass/fail
// result for the content is reused, otherwise the file is scanned now.
func (s *Service) admit(ctx context.Context, repo store.Repo, sha, path string) (bool, string) {
	if !repo.ScanBlockIngest || !s.Scan.PackagesEnabled() {
		return true, ""
	}
	if sc, err := s.Store.ScanByDigest(ctx, store.PackageDigest(sha)); err == nil && (sc.Status == store.ScanPass || sc.Status == store.ScanFail) {
		return sc.Status == store.ScanPass, sc.Status
	}
	sc := s.Scan.ScanFile(ctx, sha, path)
	return sc.Status == store.ScanPass, sc.Status
}

// unscanned returns the packages that may not enter a repo that blocks promotion,
// queueing scans for any with no result yet.
func (s *Service) unscanned(ctx context.Context, to store.Repo, pkgs []store.Package) ([]string, error) {
	if !to.ScanBlockPromotion {
		return nil, nil
	}
	digests := make([]string, len(pkgs))
	for i, p := range pkgs {
		digests[i] = store.PackageDigest(p.SHA256)
	}
	st, err := s.Store.ScanStatuses(ctx, digests)
	if err != nil {
		return nil, err
	}
	var bad []string
	for i, p := range pkgs {
		status := st[digests[i]]
		if status == store.ScanPass {
			continue
		}
		if status == "" {
			s.Scan.QueuePackage(ctx, p.SHA256)
			status = "not scanned"
		}
		bad = append(bad, fmt.Sprintf("%s (%s)", p.Filename, status))
	}
	return bad, nil
}

func scanBlockedErr(bad []string) error {
	return fmt.Errorf("%w: %s", ErrScanBlocked, strings.Join(bad, ", "))
}
