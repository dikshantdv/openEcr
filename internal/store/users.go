package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	Email        string `json:"email"`
	IsAdmin      bool   `json:"is_admin"`
	Disabled     bool   `json:"disabled"`
	HasPassword  bool   `json:"has_password"`
	HasCLISecret bool   `json:"has_cli_secret"`
	// MustChangePassword is set while the user signs in with a temporary password.
	MustChangePassword bool       `json:"must_change_password"`
	TempPasswordUntil  *time.Time `json:"temp_password_until,omitempty"`
	// AllProjectsRole is a role in every project, current and future ("" = none).
	AllProjectsRole string     `json:"all_projects_role"`
	OIDC            bool       `json:"oidc"`
	CreatedAt       time.Time  `json:"created_at"`
	LastLoginAt     *time.Time `json:"last_login_at"`
}

// UserAuth is a user plus credential hashes, for authentication only.
type UserAuth struct {
	User
	PasswordHash  []byte
	CLISecretHash []byte
}

type rowScanner interface{ Scan(dest ...any) error }

const userCols = `id, username, email, password_hash, cli_secret_hash, oidc_subject, is_admin, disabled, created_at, last_login_at, password_temp_until, all_projects_role`

func scanUser(r rowScanner) (*UserAuth, error) {
	var (
		u              UserAuth
		oidc           sql.NullString
		admin, disable int
		created        int64
		last, temp     sql.NullInt64
	)
	if err := r.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.CLISecretHash, &oidc,
		&admin, &disable, &created, &last, &temp, &u.AllProjectsRole); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.IsAdmin, u.Disabled = admin != 0, disable != 0
	u.HasPassword, u.HasCLISecret = len(u.PasswordHash) > 0, len(u.CLISecretHash) > 0
	u.OIDC = oidc.Valid
	u.CreatedAt = time.Unix(created, 0).UTC()
	u.LastLoginAt = nullTime(last)
	u.TempPasswordUntil = nullTime(temp)
	u.MustChangePassword = temp.Valid
	return &u, nil
}

// NameTaken reports whether a robot or user already uses name (they share docker-login usernames).
func (s *Store) NameTaken(ctx context.Context, name string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM robots WHERE name = ?) + (SELECT COUNT(*) FROM users WHERE username = ?)`,
		name, name).Scan(&n)
	return n > 0, err
}

func (s *Store) CreateUser(ctx context.Context, username, email string, passwordHash []byte, isAdmin bool, oidcSubject string) (*User, error) {
	var oidc any
	if oidcSubject != "" {
		oidc = oidcSubject
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, email, password_hash, oidc_subject, is_admin, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		username, email, passwordHash, oidc, boolInt(isAdmin), time.Now().Unix())
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrExists
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.UserByID(ctx, id)
}

func (s *Store) UserAuthByName(ctx context.Context, username string) (*UserAuth, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, username))
}

func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &u.User, nil
}

func (s *Store) UserByOIDCSubject(ctx context.Context, subject string) (*User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE oidc_subject = ?`, subject))
	if err != nil {
		return nil, err
	}
	return &u.User, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u.User)
	}
	return out, rows.Err()
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) UpdateUserFlags(ctx context.Context, id int64, isAdmin, disabled bool) error {
	return s.execOne(ctx, `UPDATE users SET is_admin = ?, disabled = ? WHERE id = ?`, boolInt(isAdmin), boolInt(disabled), id)
}

// SetPassword sets a password the user chose; it clears any temporary-password state.
func (s *Store) SetPassword(ctx context.Context, id int64, hash []byte) error {
	return s.execOne(ctx, `UPDATE users SET password_hash = ?, password_temp_until = NULL WHERE id = ?`, hash, id)
}

// SetTempPassword sets a temporary password that must be replaced at the next sign-in and
// stops working at until. The user's CLI secret and web sessions are revoked with it.
func (s *Store) SetTempPassword(ctx context.Context, id int64, hash []byte, until time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, password_temp_until = ?, cli_secret_hash = NULL WHERE id = ?`, hash, until.Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetCLISecret(ctx context.Context, id int64, hash []byte) error {
	return s.execOne(ctx, `UPDATE users SET cli_secret_hash = ? WHERE id = ?`, hash, id)
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return s.execOne(ctx, `DELETE FROM users WHERE id = ?`, id)
}

func (s *Store) TouchUserLogin(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// Sessions are stored by the hash of their id, so a database leak does not leak live sessions.

func (s *Store) CreateSession(ctx context.Context, idHash []byte, userID int64, csrf string, ttl time.Duration) error {
	now := time.Now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id_hash, user_id, csrf, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		idHash, userID, csrf, now.Unix(), now.Add(ttl).Unix())
	return err
}

func (s *Store) SessionUser(ctx context.Context, idHash []byte) (*User, string, error) {
	var (
		userID int64
		csrf   string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id, csrf FROM sessions WHERE id_hash = ? AND expires_at > ?`, idHash, time.Now().Unix()).
		Scan(&userID, &csrf)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	return u, csrf, nil
}

func (s *Store) DeleteSession(ctx context.Context, idHash []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, idHash)
	return err
}

func (s *Store) PurgeExpiredSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, time.Now().Unix())
	return err
}

// execOne runs a statement that must touch exactly one row.
func (s *Store) execOne(ctx context.Context, q string, args ...any) error {
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrExists
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
