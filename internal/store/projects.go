package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrNotEmpty = errors.New("not empty")

// Project roles and the repository actions they grant.
var RoleActions = map[string][]string{
	"admin":      {"pull", "push", "delete"},
	"maintainer": {"pull", "push", "delete"},
	"developer":  {"pull", "push"},
	"guest":      {"pull"},
}

var roleRank = map[string]int{"guest": 1, "developer": 2, "maintainer": 3, "admin": 4}

// HigherRole returns whichever of two project roles grants more ("" is no role).
func HigherRole(a, b string) string {
	if roleRank[b] > roleRank[a] {
		return b
	}
	return a
}

// LibraryProject owns single-segment repositories such as "redis".
const LibraryProject = "library"

// ProjectOf returns the project a repository belongs to: its first path segment.
func ProjectOf(repo string) string {
	if i := strings.IndexByte(repo, '/'); i > 0 {
		return repo[:i]
	}
	return LibraryProject
}

// projectFilter returns a SQL condition on column col selecting the project's repositories.
func projectFilter(col, project string) (string, []any) {
	cond := `substr(` + col + `, 1, ?) = ?`
	args := []any{len(project) + 1, project + "/"}
	if project == LibraryProject {
		cond = `(` + cond + ` OR instr(` + col + `, '/') = 0)`
	}
	return cond, args
}

type Project struct {
	ID               int64     `json:"id"`
	Name             string    `json:"name"`
	Kind             string    `json:"kind"` // local | proxy
	ProxyCache       string    `json:"proxy_cache"`
	QuotaBytes       int64     `json:"quota_bytes"`
	BlockSeverity    string    `json:"block_severity"`
	BlockUnscanned   bool      `json:"block_unscanned"`
	RequireSignature bool      `json:"require_signature"`
	CosignPublicKey  string    `json:"cosign_public_key"`
	CreatedAt        time.Time `json:"created_at"`
	UsageBytes       int64     `json:"usage_bytes"`
}

const projectCols = `id, name, kind, proxy_cache, quota_bytes, block_severity, block_unscanned, require_signature, cosign_public_key, created_at`

func scanProject(r rowScanner) (*Project, error) {
	var (
		p              Project
		unscanned, sig int
		created        int64
	)
	if err := r.Scan(&p.ID, &p.Name, &p.Kind, &p.ProxyCache, &p.QuotaBytes, &p.BlockSeverity,
		&unscanned, &sig, &p.CosignPublicKey, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.BlockUnscanned, p.RequireSignature = unscanned != 0, sig != 0
	p.CreatedAt = time.Unix(created, 0).UTC()
	return &p, nil
}

func (s *Store) CreateProject(ctx context.Context, p Project) (*Project, error) {
	if p.Kind == "" {
		p.Kind = "local"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO projects (name, kind, proxy_cache, quota_bytes, block_severity, block_unscanned, require_signature, cosign_public_key, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.Kind, p.ProxyCache, p.QuotaBytes, p.BlockSeverity, boolInt(p.BlockUnscanned),
		boolInt(p.RequireSignature), p.CosignPublicKey, time.Now().Unix())
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrExists
		}
		return nil, err
	}
	return s.ProjectByName(ctx, p.Name)
}

func (s *Store) ProjectByName(ctx context.Context, name string) (*Project, error) {
	return scanProject(s.db.QueryRowContext(ctx, `SELECT `+projectCols+` FROM projects WHERE name = ?`, name))
}

// ListProjects returns all projects with their storage usage filled in.
func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectCols+` FROM projects ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].UsageBytes, err = s.ProjectUsage(ctx, out[i].Name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UpdateProjectSettings changes the policy fields of a project (not name or kind).
func (s *Store) UpdateProjectSettings(ctx context.Context, p Project) error {
	return s.execOne(ctx,
		`UPDATE projects SET quota_bytes = ?, block_severity = ?, block_unscanned = ?, require_signature = ?, cosign_public_key = ?
		 WHERE name = ?`,
		p.QuotaBytes, p.BlockSeverity, boolInt(p.BlockUnscanned), boolInt(p.RequireSignature), p.CosignPublicKey, p.Name)
}

// DeleteProject removes an empty project.
func (s *Store) DeleteProject(ctx context.Context, name string) error {
	cond, args := projectFilter("repository", name)
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manifests WHERE `+cond, args...).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrNotEmpty
	}
	return s.execOne(ctx, `DELETE FROM projects WHERE name = ?`, name)
}

// ProjectUsage is the deduplicated size of every manifest, config and layer in the project.
func (s *Store) ProjectUsage(ctx context.Context, project string) (int64, error) {
	c1, a1 := projectFilter("repository", project)
	c2, a2 := projectFilter("repository", project)
	var n int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(size), 0) FROM (
		  SELECT ref_digest AS d, MAX(size) AS size FROM manifest_refs
		  WHERE ref_kind IN ('config', 'layer') AND `+c1+` GROUP BY ref_digest
		  UNION
		  SELECT digest, MAX(size) FROM manifests WHERE `+c2+` GROUP BY digest)`,
		append(a1, a2...)...).Scan(&n)
	return n, err
}

// NewBytes returns how many bytes the refs (plus the manifest itself) would add to the project.
func (s *Store) NewBytes(ctx context.Context, project, manifestDigest string, manifestSize int64, refs []Ref) (int64, error) {
	cond, args := projectFilter("repository", project)
	var total int64
	seen := map[string]bool{}
	check := func(table, col, digest string) (bool, error) {
		var n int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE `+col+` = ? AND `+cond,
			append([]any{digest}, args...)...).Scan(&n)
		return n > 0, err
	}
	exists, err := check("manifests", "digest", manifestDigest)
	if err != nil {
		return 0, err
	}
	if !exists {
		total += manifestSize
	}
	for _, r := range refs {
		if (r.Kind != "config" && r.Kind != "layer") || seen[r.Digest] {
			continue
		}
		seen[r.Digest] = true
		exists, err := check("manifest_refs", "ref_digest", r.Digest)
		if err != nil {
			return 0, err
		}
		if !exists {
			total += r.Size
		}
	}
	return total, nil
}

type Member struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

func (s *Store) SetMember(ctx context.Context, projectID, userID int64, role string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, ?)
		 ON CONFLICT (project_id, user_id) DO UPDATE SET role = excluded.role`, projectID, userID, role)
	return err
}

func (s *Store) RemoveMember(ctx context.Context, projectID, userID int64) error {
	return s.execOne(ctx, `DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID)
}

func (s *Store) ListMembers(ctx context.Context, projectID int64) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT u.id, u.username, m.role FROM project_members m JOIN users u ON u.id = m.user_id
		 WHERE m.project_id = ? ORDER BY u.username`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.UserID, &m.Username, &m.Role); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Memberships maps project name to the user's role.
func (s *Store) Memberships(ctx context.Context, userID int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT p.name, m.role FROM project_members m JOIN projects p ON p.id = m.project_id WHERE m.user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, role string
		if err := rows.Scan(&name, &role); err != nil {
			return nil, err
		}
		out[name] = role
	}
	return out, rows.Err()
}

type RepoSummary struct {
	Name      string    `json:"name"`
	Tags      int       `json:"tags"`
	Manifests int       `json:"manifests"`
	LastPush  time.Time `json:"last_push"`
}

// ListRepositories lists repositories in a project ("" for all).
func (s *Store) ListRepositories(ctx context.Context, project string) ([]RepoSummary, error) {
	where, args := "1 = 1", []any{}
	if project != "" {
		where, args = projectFilter("m.repository", project)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.repository, COUNT(*),
		       (SELECT COUNT(*) FROM tags t WHERE t.repository = m.repository),
		       MAX(m.pushed_at)
		FROM manifests m WHERE `+where+` GROUP BY m.repository ORDER BY m.repository`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RepoSummary
	for rows.Next() {
		var r RepoSummary
		var last int64
		if err := rows.Scan(&r.Name, &r.Manifests, &r.Tags, &last); err != nil {
			return nil, err
		}
		r.LastPush = time.Unix(last, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// AllMemberships maps user ID to their projects and roles, for the users list.
func (s *Store) AllMemberships(ctx context.Context) (map[int64]map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.user_id, p.name, m.role FROM project_members m JOIN projects p ON p.id = m.project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[string]string{}
	for rows.Next() {
		var (
			uid        int64
			name, role string
		)
		if err := rows.Scan(&uid, &name, &role); err != nil {
			return nil, err
		}
		if out[uid] == nil {
			out[uid] = map[string]string{}
		}
		out[uid][name] = role
	}
	return out, rows.Err()
}

// SetUserAccess sets a user's all-projects role and replaces their project memberships
// (project name -> role). Unknown users or project names fail with ErrNotFound and change nothing.
func (s *Store) SetUserAccess(ctx context.Context, userID int64, allRole string, roles map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE users SET all_projects_role = ? WHERE id = ?`, allRole, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_members WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for name, role := range roles {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO project_members (project_id, user_id, role) SELECT id, ?, ? FROM projects WHERE name = ?`, userID, role, name)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
	}
	return tx.Commit()
}
