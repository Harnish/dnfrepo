package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	OffloadPending = "pending"
	OffloadReady   = "ready"
	OffloadError   = "error"
)

// OffloadObject is one content's state in the download bucket.
type OffloadObject struct {
	SHA256 string
	Size   int64
	Status string
}

// OffloadCount totals the objects in one status.
type OffloadCount struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

// SetRepoOffload turns bucket downloads on or off for a package repo (and a meta repo's releases).
func (s *Store) SetRepoOffload(ctx context.Context, id int64, on bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE repos SET offload=$2 WHERE id=$1 OR meta_id=$1`, id, on)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// OffloadPackages maps the sha256 of every package of at least min bytes in a repo with
// offload on to its size.
func (s *Store) OffloadPackages(ctx context.Context, min int64) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT p.sha256, p.size FROM packages p JOIN repos r ON r.id=p.repo_id
		WHERE r.offload AND p.size >= $1 AND p.sha256 ~ '^[0-9a-f]{64}$'`, min)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var sha string
		var n int64
		if err := rows.Scan(&sha, &n); err != nil {
			return nil, err
		}
		out[sha] = n
	}
	return out, rows.Err()
}

// OffloadImages lists the container images with offload on.
func (s *Store) OffloadImages(ctx context.Context) ([]string, error) {
	return s.strings(ctx, `SELECT name FROM registry_repos WHERE offload ORDER BY name`)
}

func (s *Store) strings(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// SetOffloadWanted makes want (sha256 to size) the content the bucket should hold: new content
// is queued, and rows no longer wanted get the time that was first noticed.
func (s *Store) SetOffloadWanted(ctx context.Context, want map[string]int64) error {
	shas, sizes := make([]string, 0, len(want)), make([]int64, 0, len(want))
	for k, v := range want {
		shas, sizes = append(shas, k), append(sizes, v)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO offload_objects(sha256, size) SELECT * FROM unnest($1::text[], $2::bigint[])
		ON CONFLICT (sha256) DO UPDATE SET unwanted_since=NULL WHERE offload_objects.unwanted_since IS NOT NULL`, shas, sizes); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE offload_objects SET unwanted_since=now() WHERE unwanted_since IS NULL AND sha256 <> ALL($1::text[])`, shas); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PendingOffload returns up to limit wanted objects still to upload.
func (s *Store) PendingOffload(ctx context.Context, limit int) ([]OffloadObject, error) {
	return s.offloadObjects(ctx, `WHERE status='pending' AND unwanted_since IS NULL ORDER BY sha256 LIMIT $1`, limit)
}

// OffloadObjects returns every row.
func (s *Store) OffloadObjects(ctx context.Context) ([]OffloadObject, error) {
	return s.offloadObjects(ctx, ``)
}

func (s *Store) offloadObjects(ctx context.Context, where string, args ...any) ([]OffloadObject, error) {
	rows, err := s.pool.Query(ctx, `SELECT sha256, size, status FROM offload_objects `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[OffloadObject])
}

// SetOffloadStatus records the result of an upload (or queues it again).
func (s *Store) SetOffloadStatus(ctx context.Context, sha, status, msg string) error {
	_, err := s.pool.Exec(ctx, `UPDATE offload_objects SET status=$2, error=$3,
		uploaded_at=CASE WHEN $2='ready' THEN now() ELSE uploaded_at END WHERE sha256=$1`, sha, status, msg)
	return err
}

// RetryOffloadErrors queues failed uploads again.
func (s *Store) RetryOffloadErrors(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `UPDATE offload_objects SET status='pending' WHERE status='error' AND unwanted_since IS NULL`)
	return err
}

// OffloadIsReady reports whether the bucket holds this content.
func (s *Store) OffloadIsReady(ctx context.Context, sha string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT status='ready' FROM offload_objects WHERE sha256=$1`, sha).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return ok, err
}

// TakeUnwantedOffload deletes the rows unwanted for longer than grace and returns their sha256s.
func (s *Store) TakeUnwantedOffload(ctx context.Context, grace time.Duration) ([]string, error) {
	return s.strings(ctx, `DELETE FROM offload_objects WHERE unwanted_since < now() - make_interval(secs => $1) RETURNING sha256`, grace.Seconds())
}

// OffloadStats totals wanted objects by status, plus the latest upload error, if any.
func (s *Store) OffloadStats(ctx context.Context) (map[string]OffloadCount, string, error) {
	out := map[string]OffloadCount{OffloadPending: {}, OffloadReady: {}, OffloadError: {}}
	rows, err := s.pool.Query(ctx, `SELECT status, count(*), coalesce(sum(size),0)::bigint FROM offload_objects WHERE unwanted_since IS NULL GROUP BY status`)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var c OffloadCount
		if err := rows.Scan(&st, &c.Count, &c.Bytes); err != nil {
			return nil, "", err
		}
		out[st] = c
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	var msg string
	err = s.pool.QueryRow(ctx, `SELECT error FROM offload_objects WHERE status='error' AND unwanted_since IS NULL ORDER BY sha256 LIMIT 1`).Scan(&msg)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return out, msg, err
}
