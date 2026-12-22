package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Permission grants actions (pull, push, delete) on repositories matching a glob pattern.
type Permission struct {
	RepoPattern string   `json:"repo_pattern"`
	Actions     []string `json:"actions"`
}

type Robot struct {
	ID          int64        `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Disabled    bool         `json:"disabled"`
	CreatedAt   time.Time    `json:"created_at"`
	LastUsedAt  *time.Time   `json:"last_used_at"`
	Permissions []Permission `json:"permissions"`
}

func (s *Store) CreateRobot(ctx context.Context, name, description string, secretHash []byte, perms []Permission) (*Robot, error) {
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO robots (name, description, secret_hash, created_at) VALUES (?, ?, ?, ?)`,
		name, description, secretHash, now.Unix())
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrExists
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	for _, p := range perms {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO robot_permissions (robot_id, repo_pattern, actions) VALUES (?, ?, ?)`,
			id, p.RepoPattern, strings.Join(p.Actions, ",")); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Robot{ID: id, Name: name, Description: description, CreatedAt: now, Permissions: perms}, nil
}

// RobotByName returns the robot and its secret hash.
func (s *Store) RobotByName(ctx context.Context, name string) (*Robot, []byte, error) {
	var (
		r        Robot
		disabled int
		created  int64
		lastUsed sql.NullInt64
		hash     []byte
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, description, disabled, created_at, last_used_at, secret_hash FROM robots WHERE name = ?`, name).
		Scan(&r.ID, &r.Name, &r.Description, &disabled, &created, &lastUsed, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	r.Disabled = disabled != 0
	r.CreatedAt = time.Unix(created, 0).UTC()
	r.LastUsedAt = nullTime(lastUsed)
	if r.Permissions, err = s.robotPermissions(ctx, r.ID); err != nil {
		return nil, nil, err
	}
	return &r, hash, nil
}

func (s *Store) ListRobots(ctx context.Context) ([]Robot, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, description, disabled, created_at, last_used_at FROM robots ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var out []Robot
	for rows.Next() {
		var (
			r        Robot
			disabled int
			created  int64
			lastUsed sql.NullInt64
		)
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &disabled, &created, &lastUsed); err != nil {
			rows.Close()
			return nil, err
		}
		r.Disabled = disabled != 0
		r.CreatedAt = time.Unix(created, 0).UTC()
		r.LastUsedAt = nullTime(lastUsed)
		out = append(out, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// Permissions are loaded after the cursor is closed: the pool has a single connection.
	for i := range out {
		if out[i].Permissions, err = s.robotPermissions(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) DeleteRobot(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM robots WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) TouchRobot(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE robots SET last_used_at = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

func (s *Store) robotPermissions(ctx context.Context, robotID int64) ([]Permission, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT repo_pattern, actions FROM robot_permissions WHERE robot_id = ? ORDER BY repo_pattern`, robotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Permission
	for rows.Next() {
		var p Permission
		var actions string
		if err := rows.Scan(&p.RepoPattern, &actions); err != nil {
			return nil, err
		}
		p.Actions = strings.Split(actions, ",")
		out = append(out, p)
	}
	return out, rows.Err()
}
