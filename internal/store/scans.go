package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	ScanPackage = "package"
	ScanImage   = "image"

	ScanPending = "pending"
	ScanPass    = "pass"
	ScanFail    = "fail"  // the scanner reported findings (non-zero exit)
	ScanError   = "error" // the scanner could not run or timed out
)

// Scan is one content digest's scan state.
type Scan struct {
	Digest, Kind, Image, Status, Output string
	ScannedAt                           *time.Time
}

// PackageDigest is the scan key of a package file with this sha256 hex.
func PackageDigest(sha256hex string) string { return "sha256:" + sha256hex }

// QueueScan marks digest for a background scan. Content that already has a row keeps its
// result unless force (a rescan).
func (s *Store) QueueScan(ctx context.Context, digest, kind, image string, force bool) error {
	q := `INSERT INTO scans(digest, kind, image, status) VALUES($1,$2,$3,'pending') ON CONFLICT (digest) DO NOTHING`
	if force {
		q = `INSERT INTO scans(digest, kind, image, status) VALUES($1,$2,$3,'pending')
			ON CONFLICT (digest) DO UPDATE SET status='pending', image=CASE WHEN $3='' THEN scans.image ELSE $3 END`
	}
	_, err := s.pool.Exec(ctx, q, digest, kind, image)
	return err
}

// SetScan records a finished scan.
func (s *Store) SetScan(ctx context.Context, sc Scan) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO scans(digest, kind, image, status, output, scanned_at) VALUES($1,$2,$3,$4,$5,now())
		ON CONFLICT (digest) DO UPDATE SET status=$4, output=$5, scanned_at=now(), image=CASE WHEN $3='' THEN scans.image ELSE $3 END`,
		sc.Digest, sc.Kind, sc.Image, sc.Status, sc.Output)
	return err
}

func (s *Store) ScanByDigest(ctx context.Context, digest string) (Scan, error) {
	var sc Scan
	err := s.pool.QueryRow(ctx, `SELECT digest, kind, image, status, output, scanned_at FROM scans WHERE digest=$1`, digest).
		Scan(&sc.Digest, &sc.Kind, &sc.Image, &sc.Status, &sc.Output, &sc.ScannedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return sc, ErrNotFound
	}
	return sc, err
}

// PendingScans returns up to limit queued scans.
func (s *Store) PendingScans(ctx context.Context, limit int) ([]Scan, error) {
	rows, err := s.pool.Query(ctx, `SELECT digest, kind, image, status, output, scanned_at FROM scans WHERE status='pending' ORDER BY digest LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scan
	for rows.Next() {
		var sc Scan
		if err := rows.Scan(&sc.Digest, &sc.Kind, &sc.Image, &sc.Status, &sc.Output, &sc.ScannedAt); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// ScanStatuses maps each known digest to its status; unknown digests are absent.
func (s *Store) ScanStatuses(ctx context.Context, digests []string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT digest, status FROM scans WHERE digest = ANY($1)`, digests)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var d, st string
		if err := rows.Scan(&d, &st); err != nil {
			return nil, err
		}
		out[d] = st
	}
	return out, rows.Err()
}

// SetRepoScan sets a repo's scan policy, and that of a meta repo's releases.
func (s *Store) SetRepoScan(ctx context.Context, id int64, blockIngest, blockPromotion bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE repos SET scan_block_ingest=$2, scan_block_promotion=$3 WHERE id=$1 OR meta_id=$1`, id, blockIngest, blockPromotion)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
