package store

import (
	"context"
	"database/sql"
	"time"
)

// ManifestInfo is a manifest with its references, as retention needs it.
type ManifestInfo struct {
	Digest       string
	MediaType    string
	Size         int64
	PushedAt     time.Time
	LastPulledAt *time.Time
	RefsParsed   bool
	Refs         []Ref
}

// RepoSnapshot is everything the database knows about one repository.
type RepoSnapshot struct {
	Repository string
	Tags       []Tag
	Manifests  map[string]*ManifestInfo
}

func (s *Store) Snapshot(ctx context.Context, repo string) (*RepoSnapshot, error) {
	snap := &RepoSnapshot{Repository: repo, Manifests: map[string]*ManifestInfo{}}
	rows, err := s.db.QueryContext(ctx,
		`SELECT digest, media_type, size, pushed_at, last_pulled_at, refs_parsed FROM manifests WHERE repository = ?`, repo)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			m      ManifestInfo
			pushed int64
			pulled sql.NullInt64
			parsed int
		)
		if err := rows.Scan(&m.Digest, &m.MediaType, &m.Size, &pushed, &pulled, &parsed); err != nil {
			rows.Close()
			return nil, err
		}
		m.PushedAt, m.LastPulledAt, m.RefsParsed = time.Unix(pushed, 0).UTC(), nullTime(pulled), parsed != 0
		snap.Manifests[m.Digest] = &m
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = s.db.QueryContext(ctx,
		`SELECT manifest_digest, ref_digest, ref_kind, media_type, size FROM manifest_refs WHERE repository = ?`, repo)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var md string
		var r Ref
		if err := rows.Scan(&md, &r.Digest, &r.Kind, &r.MediaType, &r.Size); err != nil {
			rows.Close()
			return nil, err
		}
		if m := snap.Manifests[md]; m != nil {
			m.Refs = append(m.Refs, r)
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	if snap.Tags, err = s.ListTags(ctx, repo); err != nil {
		return nil, err
	}
	return snap, nil
}

// AllRepositories lists every repository the database knows about.
func (s *Store) AllRepositories(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT repository FROM manifests UNION SELECT repository FROM tags ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// StoredManifest is one manifest found in storage during reconciliation.
type StoredManifest struct {
	Digest    string
	MediaType string
	Size      int64
	Refs      []Ref
}

// ReplaceRepoState makes the database match what storage holds for one repository.
// Known manifests and unchanged tags keep their timestamps; new ones get now.
func (s *Store) ReplaceRepoState(ctx context.Context, repo string, manifests []StoredManifest, tags map[string]string, now time.Time) (added, removed int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	existing := map[string]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT digest FROM manifests WHERE repository = ?`, repo)
	if err != nil {
		return 0, 0, err
	}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return 0, 0, err
		}
		existing[d] = true
	}
	rows.Close()

	stored := map[string]bool{}
	for _, m := range manifests {
		stored[m.Digest] = true
		if existing[m.Digest] {
			continue
		}
		added++
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO manifests (repository, digest, media_type, size, refs_parsed, pushed_at) VALUES (?, ?, ?, ?, 1, ?)`,
			repo, m.Digest, m.MediaType, m.Size, now.Unix()); err != nil {
			return 0, 0, err
		}
		for _, r := range m.Refs {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO manifest_refs (repository, manifest_digest, ref_digest, ref_kind, media_type, size)
				 VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				repo, m.Digest, r.Digest, r.Kind, r.MediaType, r.Size); err != nil {
				return 0, 0, err
			}
		}
	}
	for d := range existing {
		if stored[d] {
			continue
		}
		removed++
		for _, q := range []string{
			`DELETE FROM manifest_refs WHERE repository = ? AND manifest_digest = ?`,
			`DELETE FROM manifests WHERE repository = ? AND digest = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, repo, d); err != nil {
				return 0, 0, err
			}
		}
	}

	// Tags: drop the ones storage no longer has, then upsert the rest.
	rows, err = tx.QueryContext(ctx, `SELECT tag FROM tags WHERE repository = ?`, repo)
	if err != nil {
		return 0, 0, err
	}
	var gone []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if _, ok := tags[t]; !ok {
			gone = append(gone, t)
		}
	}
	rows.Close()
	for _, t := range gone {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE repository = ? AND tag = ?`, repo, t); err != nil {
			return 0, 0, err
		}
	}
	for t, d := range tags {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO tags (repository, tag, digest, pushed_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT (repository, tag) DO UPDATE SET digest = excluded.digest, pushed_at = excluded.pushed_at, last_pulled_at = NULL
			 WHERE tags.digest <> excluded.digest`, repo, t, d, now.Unix()); err != nil {
			return 0, 0, err
		}
	}
	return added, removed, tx.Commit()
}

// DropRepository forgets a repository that no longer exists in storage.
func (s *Store) DropRepository(ctx context.Context, repo string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM tags WHERE repository = ?`,
		`DELETE FROM manifest_refs WHERE repository = ?`,
		`DELETE FROM manifests WHERE repository = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, repo); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TagDigest returns the digest a tag points at.
func (s *Store) TagDigest(ctx context.Context, repo, tag string) (string, error) {
	var d string
	err := s.db.QueryRowContext(ctx, `SELECT digest FROM tags WHERE repository = ? AND tag = ?`, repo, tag).Scan(&d)
	if err == sql.ErrNoRows {
		return "", ErrNotFound
	}
	return d, err
}

// TagsForDigest lists the tags pointing at a manifest.
func (s *Store) TagsForDigest(ctx context.Context, repo, digest string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tag FROM tags WHERE repository = ? AND digest = ?`, repo, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ParentIndexes lists manifests in the repository that reference digest as a child.
func (s *Store) ParentIndexes(ctx context.Context, repo, digest string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT manifest_digest FROM manifest_refs WHERE repository = ? AND ref_digest = ? AND ref_kind = 'manifest'`, repo, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ChildManifests lists the platform manifests of an index.
func (s *Store) ChildManifests(ctx context.Context, repo, digest string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT ref_digest FROM manifest_refs WHERE repository = ? AND manifest_digest = ? AND ref_kind = 'manifest'`, repo, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
