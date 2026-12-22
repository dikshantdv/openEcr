package store

import (
	"context"
	"time"
)

// SettingRow is one saved settings section.
type SettingRow struct {
	Section   string
	Value     string
	UpdatedAt time.Time
	UpdatedBy string
}

func (s *Store) ListSettings(ctx context.Context) ([]SettingRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT section, value, updated_at, updated_by FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SettingRow
	for rows.Next() {
		var r SettingRow
		var at int64
		if err := rows.Scan(&r.Section, &r.Value, &at, &r.UpdatedBy); err != nil {
			return nil, err
		}
		r.UpdatedAt = time.Unix(at, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) PutSetting(ctx context.Context, section, value, by string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (section, value, updated_at, updated_by) VALUES (?, ?, ?, ?)
		ON CONFLICT (section) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		section, value, time.Now().Unix(), by)
	return err
}

func (s *Store) DeleteSetting(ctx context.Context, section string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE section = ?`, section)
	return err
}

// ProjectsUsingCache names the proxy projects that pull through cache.
func (s *Store) ProjectsUsingCache(ctx context.Context, cache string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM projects WHERE kind = 'proxy' AND proxy_cache = ? ORDER BY name`, cache)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Stats are the registry-wide counters on the overview page.
type Stats struct {
	Repositories int   `json:"repositories"`
	Tags         int   `json:"tags"`
	Manifests    int   `json:"manifests"`
	Pulls24h     int   `json:"pulls_24h"`
	Pushes24h    int   `json:"pushes_24h"`
	ScanCritical int   `json:"scan_critical"` // tagged images whose latest scan has a CRITICAL finding
	ScanHigh     int   `json:"scan_high"`     // ... a HIGH finding (and no CRITICAL)
	ScanClean    int   `json:"scan_clean"`
	Unscanned    int   `json:"unscanned"`
	ScanQueue    int   `json:"scan_queue"` // pending + running
	ScanFailed   int   `json:"scan_failed"`
	GCPending    int   `json:"gc_pending"` // blobs hidden by a GC run in progress
	GCPendingSz  int64 `json:"gc_pending_bytes"`
}

// Stats counts across all repositories, or only those in projects when projects is non-nil.
func (s *Store) Stats(ctx context.Context, projects []string) (*Stats, error) {
	where, args := "1 = 1", []any{}
	if projects != nil {
		if len(projects) == 0 {
			return &Stats{}, nil
		}
		where = "("
		for i, p := range projects {
			if i > 0 {
				where += " OR "
			}
			w, a := projectFilter("repository", p)
			where += w
			args = append(args, a...)
		}
		where += ")"
	}
	st := &Stats{}
	day := time.Now().Add(-24 * time.Hour).Unix()
	q := func(dst any, query string, extra ...any) error {
		return s.db.QueryRowContext(ctx, query, append(append([]any{}, args...), extra...)...).Scan(dst)
	}
	if err := q(&st.Repositories, `SELECT COUNT(DISTINCT repository) FROM manifests WHERE `+where); err != nil {
		return nil, err
	}
	if err := q(&st.Manifests, `SELECT COUNT(*) FROM manifests WHERE `+where); err != nil {
		return nil, err
	}
	if err := q(&st.Tags, `SELECT COUNT(*) FROM tags WHERE `+where); err != nil {
		return nil, err
	}
	if err := q(&st.Pushes24h, `SELECT COUNT(*) FROM manifests WHERE `+where+` AND pushed_at >= ?`, day); err != nil {
		return nil, err
	}
	if err := q(&st.Pulls24h, `SELECT COUNT(*) FROM tags WHERE `+where+` AND last_pulled_at >= ?`, day); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(sc.status, ''), COALESCE(sc.critical, 0), COALESCE(sc.high, 0)
		FROM (SELECT DISTINCT digest FROM tags WHERE `+where+`) t
		LEFT JOIN scans sc ON sc.digest = t.digest`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var status string
		var crit, high int
		if err := rows.Scan(&status, &crit, &high); err != nil {
			rows.Close()
			return nil, err
		}
		switch {
		case status == "":
			st.Unscanned++
		case status == "done" && crit > 0:
			st.ScanCritical++
		case status == "done" && high > 0:
			st.ScanHigh++
		case status == "done":
			st.ScanClean++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scans WHERE status IN ('pending', 'running')`).Scan(&st.ScanQueue); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scans WHERE status = 'failed'`).Scan(&st.ScanFailed); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size), 0) FROM gc_candidates`).Scan(&st.GCPending, &st.GCPendingSz); err != nil {
		return nil, err
	}
	return st, nil
}
