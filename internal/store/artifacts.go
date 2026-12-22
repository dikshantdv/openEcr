package store

import (
	"context"
	"database/sql"
	"time"
)

// Ref is something a manifest points at. Kind is config, layer, manifest or subject.
type Ref struct {
	Digest    string
	MediaType string
	Kind      string
	Size      int64
}

type Manifest struct {
	Repository string
	Digest     string
	MediaType  string
	Size       int64
	Refs       []Ref
	RefsParsed bool
}

type EventRecord struct {
	ID         string
	At         time.Time
	Action     string
	Repository string
	Digest     string
	MediaType  string
	Tag        string
	Size       int64
	Addr       string
	UserAgent  string
}

type Tag struct {
	Repository   string     `json:"repository"`
	Tag          string     `json:"tag"`
	Digest       string     `json:"digest"`
	MediaType    string     `json:"media_type"`
	Size         int64      `json:"size"` // manifest + config + layers for single-platform images
	PushedAt     time.Time  `json:"pushed_at"`
	LastPulledAt *time.Time `json:"last_pulled_at"`
}

func (s *Store) EventSeen(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

func (s *Store) MarkEvent(ctx context.Context, e EventRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO events (id, at, action, repository, digest, media_type, tag, size, addr, user_agent)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		e.ID, e.At.Unix(), e.Action, e.Repository, e.Digest, e.MediaType, e.Tag, e.Size, e.Addr, e.UserAgent)
	return err
}

func (s *Store) HasManifest(ctx context.Context, repo, digest string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM manifests WHERE repository = ? AND digest = ?`, repo, digest).Scan(&n)
	return n > 0, err
}

// RecordManifestPush stores a pushed manifest, its references and (optionally) the tag that now points at it.
// Pushing the same digest again keeps the original push time; moving a tag to a new digest resets the tag's times.
func (s *Store) RecordManifestPush(ctx context.Context, m Manifest, tag string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := at.Unix()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO manifests (repository, digest, media_type, size, refs_parsed, pushed_at)
		 VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (repository, digest) DO NOTHING`,
		m.Repository, m.Digest, m.MediaType, m.Size, boolInt(m.RefsParsed), ts); err != nil {
		return err
	}
	for _, r := range m.Refs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO manifest_refs (repository, manifest_digest, ref_digest, ref_kind, media_type, size)
			 VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			m.Repository, m.Digest, r.Digest, r.Kind, r.MediaType, r.Size); err != nil {
			return err
		}
		if r.Kind == "config" || r.Kind == "layer" {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO blobs (digest, size, first_seen_at) VALUES (?, ?, ?) ON CONFLICT (digest) DO NOTHING`,
				r.Digest, r.Size, ts); err != nil {
				return err
			}
		}
	}
	if tag != "" {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO tags (repository, tag, digest, pushed_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT (repository, tag) DO UPDATE
			   SET digest = excluded.digest, pushed_at = excluded.pushed_at, last_pulled_at = NULL
			   WHERE tags.digest <> excluded.digest`,
			m.Repository, tag, m.Digest, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) RecordPull(ctx context.Context, repo, digest, tag string, at time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE manifests SET last_pulled_at = ? WHERE repository = ? AND digest = ?`,
		at.Unix(), repo, digest); err != nil {
		return err
	}
	if tag == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE tags SET last_pulled_at = ? WHERE repository = ? AND tag = ?`, at.Unix(), repo, tag)
	return err
}

// RecordManifestDelete removes a manifest, the tags pointing at it and its references.
// Blob rows stay: GC decides whether they are still referenced elsewhere.
func (s *Store) RecordManifestDelete(ctx context.Context, repo, digest string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM tags WHERE repository = ? AND digest = ?`,
		`DELETE FROM manifest_refs WHERE repository = ? AND manifest_digest = ?`,
		`DELETE FROM manifests WHERE repository = ? AND digest = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, repo, digest); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) RecordTagDelete(ctx context.Context, repo, tag string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM tags WHERE repository = ? AND tag = ?`, repo, tag)
	return err
}

// ListTags lists tags, newest push first within each repository. An empty repo lists all.
func (s *Store) ListTags(ctx context.Context, repo string) ([]Tag, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.repository, t.tag, t.digest, COALESCE(m.media_type, ''),
		       COALESCE(m.size, 0) + COALESCE((
		           SELECT SUM(r.size) FROM manifest_refs r
		           WHERE r.repository = t.repository AND r.manifest_digest = t.digest
		             AND r.ref_kind IN ('config', 'layer')), 0),
		       t.pushed_at, t.last_pulled_at
		FROM tags t
		LEFT JOIN manifests m ON m.repository = t.repository AND m.digest = t.digest
		WHERE ? = '' OR t.repository = ?
		ORDER BY t.repository, t.pushed_at DESC, t.tag`, repo, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tag
	for rows.Next() {
		var (
			t      Tag
			pushed int64
			pulled sql.NullInt64
		)
		if err := rows.Scan(&t.Repository, &t.Tag, &t.Digest, &t.MediaType, &t.Size, &pushed, &pulled); err != nil {
			return nil, err
		}
		t.PushedAt = time.Unix(pushed, 0).UTC()
		t.LastPulledAt = nullTime(pulled)
		out = append(out, t)
	}
	return out, rows.Err()
}
