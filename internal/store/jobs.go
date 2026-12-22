package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func jsonString(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func jsonUnmarshalString(s string, v any) error {
	if s == "" {
		return nil
	}
	return json.Unmarshal([]byte(s), v)
}

// ---- locks (one GC / retention run at a time, across processes) ----

func (s *Store) AcquireLock(ctx context.Context, name, holder string, ttl time.Duration) (bool, error) {
	now := time.Now()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO locks (name, holder, expires_at) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET holder = excluded.holder, expires_at = excluded.expires_at
		WHERE locks.expires_at < ? OR locks.holder = excluded.holder`,
		name, holder, now.Add(ttl).Unix(), now.Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Store) ReleaseLock(ctx context.Context, name, holder string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM locks WHERE name = ? AND holder = ?`, name, holder)
	return err
}

// ---- jobs (GC and retention run history) ----

type Job struct {
	ID         int64           `json:"id"`
	Kind       string          `json:"kind"`
	DryRun     bool            `json:"dry_run"`
	Status     string          `json:"status"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
	Summary    json.RawMessage `json:"summary"`
	Report     json.RawMessage `json:"report,omitempty"`
	Error      string          `json:"error,omitempty"`
}

func (s *Store) StartJob(ctx context.Context, kind string, dryRun bool) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO jobs (kind, dry_run, status, started_at) VALUES (?, ?, 'running', ?)`, kind, boolInt(dryRun), time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FinishJob(ctx context.Context, id int64, summary, report any, runErr error) error {
	sum, err := jsonString(summary)
	if err != nil {
		return err
	}
	rep, err := jsonString(report)
	if err != nil {
		return err
	}
	status, msg := "done", ""
	if runErr != nil {
		status, msg = "failed", runErr.Error()
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, finished_at = ?, summary = ?, report = ?, error = ? WHERE id = ?`,
		status, time.Now().Unix(), sum, rep, msg, id)
	return err
}

func scanJob(r rowScanner, withReport bool) (*Job, error) {
	var (
		j               Job
		dry             int
		started         int64
		finished        sql.NullInt64
		summary, report string
	)
	if err := r.Scan(&j.ID, &j.Kind, &dry, &j.Status, &started, &finished, &summary, &report, &j.Error); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	j.DryRun = dry != 0
	j.StartedAt = time.Unix(started, 0).UTC()
	j.FinishedAt = nullTime(finished)
	j.Summary = json.RawMessage(summary)
	if withReport {
		j.Report = json.RawMessage(report)
	}
	return &j, nil
}

const jobCols = `id, kind, dry_run, status, started_at, finished_at, summary, report, error`

func (s *Store) GetJob(ctx context.Context, id int64) (*Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id), true)
}

func (s *Store) ListJobs(ctx context.Context, kind string, limit int) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+jobCols+` FROM jobs WHERE kind = ? ORDER BY id DESC LIMIT ?`, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

// FailRunningJobs marks jobs left running by a crashed process as failed.
func (s *Store) FailRunningJobs(ctx context.Context, kind string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = 'failed', error = 'interrupted', finished_at = ? WHERE kind = ? AND status = 'running'`,
		time.Now().Unix(), kind)
	return err
}

// ---- GC candidates ----

// A candidate row older than this is ignored by the gateway guard (left by a crashed run).
const candidateStaleAfter = 6 * time.Hour

type Candidate struct {
	Digest string
	Size   int64
}

func (s *Store) ClearCandidates(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM gc_candidates`)
	return err
}

func (s *Store) MarkCandidates(ctx context.Context, runID int64, cs []Candidate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, c := range cs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO gc_candidates (digest, size, status, run_id, marked_at) VALUES (?, ?, 'deleting', ?, ?)
			 ON CONFLICT (digest) DO UPDATE SET status = 'deleting', run_id = excluded.run_id, marked_at = excluded.marked_at`,
			c.Digest, c.Size, runID, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CandidateStatus returns "deleting", "sweeping" or "" when the digest is not being collected.
func (s *Store) CandidateStatus(ctx context.Context, digest string) (string, error) {
	var status string
	err := s.db.QueryRowContext(ctx,
		`SELECT status FROM gc_candidates WHERE digest = ? AND marked_at > ?`,
		digest, time.Now().Add(-candidateStaleAfter).Unix()).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return status, err
}

// UnmarkCandidate rescues a blob that is being uploaded again. It returns false when the
// blob is already being swept (the caller must ask the client to retry).
func (s *Store) UnmarkCandidate(ctx context.Context, digest string) (bool, error) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM gc_candidates WHERE digest = ? AND status = 'deleting'`, digest); err != nil {
		return false, err
	}
	status, err := s.CandidateStatus(ctx, digest)
	return status != "sweeping", err
}

// BeginSweep claims a candidate for deletion; false means it was rescued meanwhile.
func (s *Store) BeginSweep(ctx context.Context, digest string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE gc_candidates SET status = 'sweeping' WHERE digest = ? AND status = 'deleting'`, digest)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Store) FinishSweep(ctx context.Context, digest string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM gc_candidates WHERE digest = ?`, digest); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM blobs WHERE digest = ?`, digest); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CandidateDigests(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT digest FROM gc_candidates WHERE status = 'deleting'`)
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
