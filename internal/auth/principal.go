package auth

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/dikshantdv/openEcr/internal/store"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrTooManyAttempts    = errors.New("too many failed attempts, try again later")
	// ErrTempPasswordExpired: the right temporary password, but past its expiry.
	ErrTempPasswordExpired = errors.New("this temporary password has expired; ask an administrator for a new one")
)

// Principal is an authenticated robot or user.
type Principal struct {
	Kind  string // robot | user
	ID    int64
	Name  string
	Admin bool
	// MustChangePassword: a user who signed in with a temporary password. Such a user may
	// only change it; the registry and the rest of the API refuse them until then.
	MustChangePassword bool
	perms              []store.Permission // robots
	roles              map[string]string  // users: project -> role
	allRole            string             // users: role in every project
}

func RobotPrincipal(r *store.Robot) *Principal {
	return &Principal{Kind: "robot", ID: r.ID, Name: r.Name, perms: r.Permissions}
}

func UserPrincipal(u *store.User, roles map[string]string) *Principal {
	return &Principal{Kind: "user", ID: u.ID, Name: u.Username, Admin: u.IsAdmin, MustChangePassword: u.MustChangePassword, roles: roles, allRole: u.AllProjectsRole}
}

// Allowed returns the repository actions this principal may perform on repo.
func (p *Principal) Allowed(repo string) []string {
	if p.Admin {
		return Actions
	}
	if p.Kind == "user" {
		return store.RoleActions[p.Role(store.ProjectOf(repo))]
	}
	var out []string
	for _, perm := range p.perms {
		if MatchRepo(perm.RepoPattern, repo) {
			for _, a := range perm.Actions {
				if !slices.Contains(out, a) {
					out = append(out, a)
				}
			}
		}
	}
	return out
}

// Role returns the user's role in a project ("" when none). Admins act as project admins.
func (p *Principal) Role(project string) string {
	if p.Admin {
		return "admin"
	}
	return store.HigherRole(p.roles[project], p.allRole)
}

// Grant returns the subset of the requested repository scopes the principal may have.
func Grant(p *Principal, requested []Scope) []Access {
	var out []Access
	for _, sc := range requested {
		if sc.Type != "repository" || sc.Name == "" {
			continue
		}
		allowed := p.Allowed(sc.Name)
		var granted []string
		for _, a := range sc.Actions {
			want := []string{a}
			if a == "*" {
				want = Actions
			}
			for _, w := range want {
				if slices.Contains(allowed, w) && !slices.Contains(granted, w) {
					granted = append(granted, w)
				}
			}
		}
		if len(granted) > 0 {
			out = append(out, Access{Type: "repository", Name: sc.Name, Actions: granted})
		}
	}
	return out
}

func HashPassword(pw string) ([]byte, error) { return bcrypt.GenerateFromPassword([]byte(pw), 12) }

// dummyHash keeps the timing of unknown-user logins close to known-user ones.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing"), 12)

// Authenticator checks docker-login and API credentials: robot secrets, user passwords,
// and user CLI secrets (for OIDC users who have no password).
type Authenticator struct {
	Store   *store.Store
	Limiter *Limiter
}

func (a *Authenticator) Authenticate(ctx context.Context, username, secret, addr string) (*Principal, error) {
	key := username + "|" + addr
	if a.Limiter != nil && !a.Limiter.Allow(key) {
		return nil, ErrTooManyAttempts
	}
	p, err := a.check(ctx, username, secret)
	if errors.Is(err, ErrInvalidCredentials) && a.Limiter != nil {
		a.Limiter.Fail(key)
	}
	return p, err
}

func (a *Authenticator) check(ctx context.Context, username, secret string) (*Principal, error) {
	robot, hash, err := a.Store.RobotByName(ctx, username)
	switch {
	case err == nil:
		if robot.Disabled || !CheckSecret(hash, secret) {
			return nil, ErrInvalidCredentials
		}
		if err := a.Store.TouchRobot(ctx, robot.ID); err != nil {
			return nil, err
		}
		return RobotPrincipal(robot), nil
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}

	u, err := a.Store.UserAuthByName(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(secret))
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	ok := false
	if len(u.CLISecretHash) > 0 && CheckSecret(u.CLISecretHash, secret) {
		ok = true
	} else if len(u.PasswordHash) > 0 && bcrypt.CompareHashAndPassword(u.PasswordHash, []byte(secret)) == nil {
		ok = true
	}
	if !ok || u.Disabled {
		return nil, ErrInvalidCredentials
	}
	if u.TempPasswordUntil != nil && time.Now().After(*u.TempPasswordUntil) {
		return nil, ErrTempPasswordExpired
	}
	return a.PrincipalForUser(ctx, &u.User)
}

func (a *Authenticator) PrincipalForUser(ctx context.Context, u *store.User) (*Principal, error) {
	roles, err := a.Store.Memberships(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	return UserPrincipal(u, roles), nil
}

// Limiter blocks a key after too many failures within a window.
type Limiter struct {
	Max    int
	Window time.Duration
	mu     sync.Mutex
	fails  map[string][]time.Time
}

func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{Max: max, Window: window, fails: map[string][]time.Time{}}
}

func (l *Limiter) prune(key string, now time.Time) []time.Time {
	var kept []time.Time
	for _, t := range l.fails[key] {
		if now.Sub(t) < l.Window {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.fails, key)
	} else {
		l.fails[key] = kept
	}
	return kept
}

func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(key, time.Now())) < l.Max
}

func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.fails[key] = append(l.prune(key, now), now)
	if len(l.fails) > 10000 { // bound memory under a spray attack
		for k := range l.fails {
			l.prune(k, now)
		}
	}
}
