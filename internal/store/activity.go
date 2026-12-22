package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ---- audit log ----

type AuditEntry struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	Action   string    `json:"action"`
	Resource string    `json:"resource"`
	Detail   string    `json:"detail"`
	Addr     string    `json:"addr"`
}

func (s *Store) AddAudit(ctx context.Context, e AuditEntry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_log (at, actor, action, resource, detail, addr) VALUES (?, ?, ?, ?, ?, ?)`,
		e.At.Unix(), e.Actor, e.Action, e.Resource, e.Detail, e.Addr)
	return err
}

type AuditFilter struct {
	Actor    string
	Action   string
	Resource string // prefix
	BeforeID int64
	Limit    int
}

func (s *Store) ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	var conds []string
	var args []any
	if f.Actor != "" {
		conds, args = append(conds, "actor = ?"), append(args, f.Actor)
	}
	if f.Action != "" {
		conds, args = append(conds, "action = ?"), append(args, f.Action)
	}
	if f.Resource != "" {
		conds, args = append(conds, "substr(resource, 1, ?) = ?"), append(args, len(f.Resource), f.Resource)
	}
	if f.BeforeID > 0 {
		conds, args = append(conds, "id < ?"), append(args, f.BeforeID)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, at, actor, action, resource, detail, addr FROM audit_log `+where+` ORDER BY id DESC LIMIT ?`,
		append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Actor, &e.Action, &e.Resource, &e.Detail, &e.Addr); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- webhooks ----

type Webhook struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	ProjectID   *int64    `json:"project_id"`
	ProjectName string    `json:"project"`
	URL         string    `json:"url"`
	Secret      string    `json:"-"`
	HasSecret   bool      `json:"has_secret"`
	Events      []string  `json:"events"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Store) CreateWebhook(ctx context.Context, w Webhook) (*Webhook, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO webhooks (name, project_id, url, secret, events, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		w.Name, w.ProjectID, w.URL, w.Secret, strings.Join(w.Events, ","), boolInt(w.Enabled), time.Now().Unix())
	if err != nil {
		return nil, err
	}
	w.ID, _ = res.LastInsertId()
	w.HasSecret = w.Secret != ""
	return &w, nil
}

func (s *Store) DeleteWebhook(ctx context.Context, id int64) error {
	return s.execOne(ctx, `DELETE FROM webhooks WHERE id = ?`, id)
}

func (s *Store) SetWebhookEnabled(ctx context.Context, id int64, enabled bool) error {
	return s.execOne(ctx, `UPDATE webhooks SET enabled = ? WHERE id = ?`, boolInt(enabled), id)
}

func (s *Store) ListWebhooks(ctx context.Context) ([]Webhook, error) {
	return s.queryWebhooks(ctx, `1 = 1`)
}

// WebhooksFor returns enabled webhooks subscribed to event for the project (or to all projects).
func (s *Store) WebhooksFor(ctx context.Context, project, event string) ([]Webhook, error) {
	all, err := s.queryWebhooks(ctx, `w.enabled = 1 AND (w.project_id IS NULL OR p.name = ?)`, project)
	if err != nil {
		return nil, err
	}
	var out []Webhook
	for _, w := range all {
		for _, e := range w.Events {
			if e == event || e == "*" {
				out = append(out, w)
				break
			}
		}
	}
	return out, nil
}

func (s *Store) queryWebhooks(ctx context.Context, where string, args ...any) ([]Webhook, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.name, w.project_id, COALESCE(p.name, ''), w.url, w.secret, w.events, w.enabled, w.created_at
		FROM webhooks w LEFT JOIN projects p ON p.id = w.project_id WHERE `+where+` ORDER BY w.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Webhook
	for rows.Next() {
		var (
			w       Webhook
			pid     sql.NullInt64
			events  string
			enabled int
			created int64
		)
		if err := rows.Scan(&w.ID, &w.Name, &pid, &w.ProjectName, &w.URL, &w.Secret, &events, &enabled, &created); err != nil {
			return nil, err
		}
		if pid.Valid {
			w.ProjectID = &pid.Int64
		}
		w.Events = strings.Split(events, ",")
		w.Enabled, w.HasSecret = enabled != 0, w.Secret != ""
		w.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, w)
	}
	return out, rows.Err()
}

type Delivery struct {
	ID           int64     `json:"id"`
	WebhookID    int64     `json:"webhook_id"`
	Event        string    `json:"event"`
	Payload      string    `json:"payload"`
	Status       string    `json:"status"`
	Attempts     int       `json:"attempts"`
	ResponseCode int       `json:"response_code"`
	Error        string    `json:"error"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// Filled for delivery only.
	URL    string `json:"-"`
	Secret string `json:"-"`
}

func (s *Store) EnqueueDelivery(ctx context.Context, webhookID int64, event, payload string) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO webhook_deliveries (webhook_id, event, payload, next_attempt_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		webhookID, event, payload, now, now, now)
	return err
}

func (s *Store) DueDeliveries(ctx context.Context, limit int) ([]Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.id, d.webhook_id, d.event, d.payload, d.attempts, w.url, w.secret
		FROM webhook_deliveries d JOIN webhooks w ON w.id = d.webhook_id
		WHERE d.status = 'pending' AND d.next_attempt_at <= ? ORDER BY d.id LIMIT ?`, time.Now().Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.WebhookID, &d.Event, &d.Payload, &d.Attempts, &d.URL, &d.Secret); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) UpdateDelivery(ctx context.Context, id int64, status string, attempts, code int, errMsg string, next time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE webhook_deliveries SET status = ?, attempts = ?, response_code = ?, error = ?, next_attempt_at = ?, updated_at = ? WHERE id = ?`,
		status, attempts, code, errMsg, next.Unix(), time.Now().Unix(), id)
	return err
}

func (s *Store) ListDeliveries(ctx context.Context, webhookID int64, limit int) ([]Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, webhook_id, event, payload, status, attempts, response_code, error, created_at, updated_at
		FROM webhook_deliveries WHERE webhook_id = ? ORDER BY id DESC LIMIT ?`, webhookID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		var d Delivery
		var c, u int64
		if err := rows.Scan(&d.ID, &d.WebhookID, &d.Event, &d.Payload, &d.Status, &d.Attempts, &d.ResponseCode, &d.Error, &c, &u); err != nil {
			return nil, err
		}
		d.CreatedAt, d.UpdatedAt = time.Unix(c, 0).UTC(), time.Unix(u, 0).UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}

// ---- vulnerability scans ----

type Vulnerability struct {
	ID        string `json:"id"`
	Package   string `json:"package"`
	Installed string `json:"installed"`
	Fixed     string `json:"fixed"`
	Severity  string `json:"severity"`
	Title     string `json:"title"`
}

type Scan struct {
	Digest     string          `json:"digest"`
	Repository string          `json:"repository"`
	Status     string          `json:"status"`
	Critical   int             `json:"critical"`
	High       int             `json:"high"`
	Medium     int             `json:"medium"`
	Low        int             `json:"low"`
	Unknown    int             `json:"unknown"`
	Report     []Vulnerability `json:"report,omitempty"`
	Error      string          `json:"error,omitempty"`
	FinishedAt *time.Time      `json:"finished_at"`
}

// CountAtLeast returns the number of findings at or above severity.
func (sc *Scan) CountAtLeast(severity string) int {
	switch strings.ToUpper(severity) {
	case "CRITICAL":
		return sc.Critical
	case "HIGH":
		return sc.Critical + sc.High
	case "MEDIUM":
		return sc.Critical + sc.High + sc.Medium
	case "LOW":
		return sc.Critical + sc.High + sc.Medium + sc.Low
	}
	return 0
}

// EnqueueScan queues a scan for digest; force re-queues a finished one.
func (s *Store) EnqueueScan(ctx context.Context, repo, digest string, force bool) error {
	q := `INSERT INTO scans (digest, repository, status, requested_at) VALUES (?, ?, 'pending', ?) ON CONFLICT (digest) DO NOTHING`
	if force {
		q = `INSERT INTO scans (digest, repository, status, requested_at) VALUES (?, ?, 'pending', ?)
		     ON CONFLICT (digest) DO UPDATE SET status = 'pending', repository = excluded.repository,
		       requested_at = excluded.requested_at, attempts = 0, error = ''`
	}
	_, err := s.db.ExecContext(ctx, q, digest, repo, time.Now().Unix())
	return err
}

// ClaimScan hands the oldest pending scan (or one stuck in running past staleAfter) to a worker.
func (s *Store) ClaimScan(ctx context.Context, staleAfter time.Duration) (repo, digest string, err error) {
	now := time.Now()
	err = s.db.QueryRowContext(ctx, `
		UPDATE scans SET status = 'running', started_at = ?, attempts = attempts + 1
		WHERE digest = (
		  SELECT digest FROM scans
		  WHERE (status = 'pending' OR (status = 'running' AND started_at < ?)) AND attempts < 3
		  ORDER BY requested_at LIMIT 1)
		RETURNING repository, digest`, now.Unix(), now.Add(-staleAfter).Unix()).Scan(&repo, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return repo, digest, err
}

func (s *Store) FinishScan(ctx context.Context, sc Scan) error {
	report, err := jsonString(sc.Report)
	if err != nil {
		return err
	}
	status := "done"
	if sc.Error != "" {
		status = "failed"
	}
	return s.execOne(ctx, `
		UPDATE scans SET status = ?, critical = ?, high = ?, medium = ?, low = ?, unknown = ?, report = ?, error = ?, finished_at = ?
		WHERE digest = ?`,
		status, sc.Critical, sc.High, sc.Medium, sc.Low, sc.Unknown, report, sc.Error, time.Now().Unix(), sc.Digest)
}

func (s *Store) ScanFor(ctx context.Context, digest string, withReport bool) (*Scan, error) {
	var (
		sc       Scan
		report   string
		finished sql.NullInt64
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT digest, repository, status, critical, high, medium, low, unknown, report, error, finished_at
		FROM scans WHERE digest = ?`, digest).
		Scan(&sc.Digest, &sc.Repository, &sc.Status, &sc.Critical, &sc.High, &sc.Medium, &sc.Low, &sc.Unknown, &report, &sc.Error, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sc.FinishedAt = nullTime(finished)
	if withReport {
		if err := jsonUnmarshalString(report, &sc.Report); err != nil {
			return nil, err
		}
	}
	return &sc, nil
}
