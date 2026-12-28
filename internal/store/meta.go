package store

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

var (
	ErrMetaRepo    = errors.New("this is a meta repo; its releases hold the packages")
	ErrRelease     = errors.New("this release takes its settings from its meta repo; change them there")
	ErrHasReleases = errors.New("the meta repo still has releases; destroy them first")
)

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// ReleaseSlug is the slug of a meta repo's release: pv, 44, x86_64 -> pv-44-x86-64.
func ReleaseSlug(meta, release, arch string) string {
	s := meta
	for _, v := range []string{release, arch} {
		if v != "" {
			s += "-" + notSlug.ReplaceAllString(strings.ToLower(v), "-")
		}
	}
	return s
}

// AddRelease creates the repo for one release and/or arch of a meta repo, with the meta repo's
// current settings and mirror config m (m.RepoID is ignored), in one transaction.
func (s *Store) AddRelease(ctx context.Context, meta Repo, release, arch string, m Mirror) (Repo, error) {
	slug := ReleaseSlug(meta.Slug, release, arch)
	if !ValidSlug(slug) {
		return Repo{}, ErrBadSlug
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Repo{}, err
	}
	defer tx.Rollback(ctx)
	name := strings.TrimSpace(strings.Join(strings.Fields(meta.Name+" "+release+" "+arch), " "))
	// FOR SHARE: a settings change on the meta repo either is seen here or updates this row after
	r, err := scanRepo(tx.QueryRow(ctx, `
		INSERT INTO repos(slug, name, mode, kind, keep, scan_block_ingest, scan_block_promotion, offload, meta_id, meta_release, meta_arch)
		SELECT $2, $3, mode, kind, keep, scan_block_ingest, scan_block_promotion, offload, id, $4, $5
		FROM (SELECT * FROM repos WHERE id=$1 AND meta_vars <> '{}' FOR SHARE) meta RETURNING `+repoCols, meta.ID, slug, name, release, arch))
	if pgCode(err) == "23505" {
		return Repo{}, ErrExists
	}
	if err != nil {
		return Repo{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO repo_keep_overrides(repo_id, package, keep)
		SELECT $2, package, keep FROM repo_keep_overrides WHERE repo_id=$1`, meta.ID, r.ID); err != nil {
		return Repo{}, err
	}
	m.RepoID, m.MetaVars = r.ID, nil
	if err := setMirror(ctx, tx, m); err != nil {
		return Repo{}, err
	}
	return r, tx.Commit(ctx)
}

// Releases lists a meta repo's releases, newest slug last.
func (s *Store) Releases(ctx context.Context, metaID int64) ([]Repo, error) {
	return s.queryRepos(ctx, `WHERE meta_id=$1 ORDER BY slug`, metaID)
}

// ReleaseRepo is the repo behind one release/arch of a meta repo.
func (s *Store) ReleaseRepo(ctx context.Context, metaID int64, release, arch string) (Repo, error) {
	return scanRepo(s.pool.QueryRow(ctx, `SELECT `+repoCols+` FROM repos WHERE meta_id=$1 AND meta_release=$2 AND meta_arch=$3`, metaID, release, arch))
}
