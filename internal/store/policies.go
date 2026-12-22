package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Duration is a time.Duration that reads and writes as a string such as "168h" or "7d".
type Duration time.Duration

func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return d, nil
}

func (d Duration) String() string {
	td := time.Duration(d)
	if td == 0 {
		return ""
	}
	if td%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", td/(24*time.Hour))
	}
	return td.String()
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := ParseDuration(s)
	*d = Duration(v)
	return err
}

// KeepRule keeps tags matching TagRegex. With no condition set every matching tag is kept;
// otherwise a tag is kept when it meets any condition.
type KeepRule struct {
	TagRegex     string   `json:"tag_regex"`
	KeepLast     int      `json:"keep_last,omitempty"`
	PushedWithin Duration `json:"pushed_within,omitempty"`
	PulledWithin Duration `json:"pulled_within,omitempty"`
}

type RetentionPolicy struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	RepoPattern   string     `json:"repo_pattern"`
	Enabled       bool       `json:"enabled"`
	Rules         []KeepRule `json:"rules"`
	UntaggedGrace Duration   `json:"untagged_grace"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (s *Store) SaveRetentionPolicy(ctx context.Context, p RetentionPolicy) (*RetentionPolicy, error) {
	rules, err := json.Marshal(p.Rules)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	grace := int64(time.Duration(p.UntaggedGrace) / time.Second)
	if p.ID == 0 {
		res, err := s.db.ExecContext(ctx,
			`INSERT INTO retention_policies (name, repo_pattern, enabled, rules, untagged_grace, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`, p.Name, p.RepoPattern, boolInt(p.Enabled), string(rules), grace, now, now)
		if err != nil {
			if isUniqueViolation(err) {
				return nil, ErrExists
			}
			return nil, err
		}
		p.ID, _ = res.LastInsertId()
	} else if err := s.execOne(ctx,
		`UPDATE retention_policies SET name = ?, repo_pattern = ?, enabled = ?, rules = ?, untagged_grace = ?, updated_at = ? WHERE id = ?`,
		p.Name, p.RepoPattern, boolInt(p.Enabled), string(rules), grace, now, p.ID); err != nil {
		return nil, err
	}
	return s.retentionPolicy(ctx, p.ID)
}

func (s *Store) DeleteRetentionPolicy(ctx context.Context, id int64) error {
	return s.execOne(ctx, `DELETE FROM retention_policies WHERE id = ?`, id)
}

const policyCols = `id, name, repo_pattern, enabled, rules, untagged_grace, created_at, updated_at`

func scanPolicy(r rowScanner) (*RetentionPolicy, error) {
	var (
		p                       RetentionPolicy
		enabled                 int
		rules                   string
		grace, created, updated int64
	)
	if err := r.Scan(&p.ID, &p.Name, &p.RepoPattern, &enabled, &rules, &grace, &created, &updated); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(rules), &p.Rules); err != nil {
		return nil, fmt.Errorf("policy %d rules: %w", p.ID, err)
	}
	p.Enabled = enabled != 0
	p.UntaggedGrace = Duration(time.Duration(grace) * time.Second)
	p.CreatedAt, p.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	return &p, nil
}

func (s *Store) retentionPolicy(ctx context.Context, id int64) (*RetentionPolicy, error) {
	return scanPolicy(s.db.QueryRowContext(ctx, `SELECT `+policyCols+` FROM retention_policies WHERE id = ?`, id))
}

// ListRetentionPolicies returns policies in evaluation order (oldest first: the first match wins).
func (s *Store) ListRetentionPolicies(ctx context.Context) ([]RetentionPolicy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+policyCols+` FROM retention_policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RetentionPolicy
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// ImmutableRule protects tags matching TagRegex in repositories matching RepoPattern from
// being overwritten or deleted.
type ImmutableRule struct {
	ID          int64     `json:"id"`
	RepoPattern string    `json:"repo_pattern"`
	TagRegex    string    `json:"tag_regex"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Store) CreateImmutableRule(ctx context.Context, repoPattern, tagRegex string) (*ImmutableRule, error) {
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO immutable_rules (repo_pattern, tag_regex, created_at) VALUES (?, ?, ?)`, repoPattern, tagRegex, now.Unix())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &ImmutableRule{ID: id, RepoPattern: repoPattern, TagRegex: tagRegex, CreatedAt: now}, nil
}

func (s *Store) DeleteImmutableRule(ctx context.Context, id int64) error {
	return s.execOne(ctx, `DELETE FROM immutable_rules WHERE id = ?`, id)
}

func (s *Store) ListImmutableRules(ctx context.Context) ([]ImmutableRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, repo_pattern, tag_regex, created_at FROM immutable_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ImmutableRule
	for rows.Next() {
		var r ImmutableRule
		var created int64
		if err := rows.Scan(&r.ID, &r.RepoPattern, &r.TagRegex, &created); err != nil {
			return nil, err
		}
		r.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}
