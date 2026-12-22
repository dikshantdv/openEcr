// Package api is the JSON API behind the web UI (and usable from scripts), plus the UI itself.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/gc"
	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/retention"
	"github.com/dikshantdv/openEcr/internal/settings"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

const sessionCookie = "openecr_session"

type Server struct {
	Cfg       *config.Config
	Store     *store.Store
	Auth      *auth.Authenticator
	Registry  *registryclient.Client
	Retention *retention.Engine
	GC        *gc.Collector // nil when GW_REGISTRY_CONFIG is not set
	Notifier  interface {
		Emit(context.Context, webhook.Event)
	}
	Invalidate func() // reload gateway caches after rule changes
	Log        *slog.Logger
	UI         fs.FS
	Version    string

	Settings      *settings.Live      // runtime settings; nil = fixed values from Cfg
	Schedule      *settings.Scheduler // next scheduled GC / retention runs; may be nil
	ScannerSeen   func() time.Time    // when a scanner last polled; may be nil
	StorageDriver string              // Distribution storage driver name, for the system page

	oidc *oidcClient
}

// caller is the authenticated user of an API request.
type caller struct {
	User    *store.User
	P       *auth.Principal
	CSRF    string
	Session bool
}

type handler func(w http.ResponseWriter, r *http.Request, c *caller)

func (s *Server) Handler() http.Handler {
	if s.Settings == nil {
		s.Settings = settings.Static(settings.Defaults(s.Cfg))
	}
	s.oidc = &oidcClient{s: s}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/config", s.getConfig)
	mux.HandleFunc("POST /api/v1/login", s.login)
	mux.HandleFunc("POST /api/v1/logout", s.logout)
	mux.HandleFunc("GET /api/v1/auth/oidc/login", s.oidcLogin)
	mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.oidcCallback)

	h := func(pattern string, fn handler) { mux.Handle(pattern, s.authed(fn)) }
	a := func(pattern string, fn handler) { mux.Handle(pattern, s.authed(adminOnly(fn))) }

	h("GET /api/v1/me", s.me)
	h("POST /api/v1/me/cli-secret", s.newCLISecret)
	h("POST /api/v1/me/password", s.changePassword)

	h("GET /api/v1/projects", s.listProjects)
	a("POST /api/v1/projects", s.createProject)
	h("GET /api/v1/projects/{name}", s.getProject)
	h("PUT /api/v1/projects/{name}", s.updateProject)
	a("DELETE /api/v1/projects/{name}", s.deleteProject)
	h("GET /api/v1/projects/{name}/members", s.listMembers)
	h("PUT /api/v1/projects/{name}/members", s.setMember)
	h("DELETE /api/v1/projects/{name}/members/{uid}", s.removeMember)
	h("GET /api/v1/projects/{name}/repositories", s.listRepositories)

	h("GET /api/v1/repositories/tags", s.listTags)
	h("DELETE /api/v1/repositories/tags", s.deleteTag)
	h("DELETE /api/v1/repositories/manifests", s.deleteManifest)
	h("GET /api/v1/scans", s.getScan)
	h("POST /api/v1/scans", s.requestScan)

	a("GET /api/v1/users", s.listUsers)
	a("POST /api/v1/users", s.createUser)
	a("PUT /api/v1/users/{id}", s.updateUser)
	a("DELETE /api/v1/users/{id}", s.deleteUser)
	a("POST /api/v1/users/{id}/password", s.setUserPassword)
	a("PUT /api/v1/users/{id}/projects", s.setUserProjects)

	a("GET /api/v1/robots", s.listRobots)
	a("POST /api/v1/robots", s.createRobot)
	a("DELETE /api/v1/robots/{name}", s.deleteRobot)

	a("GET /api/v1/retention/policies", s.listPolicies)
	a("POST /api/v1/retention/policies", s.savePolicy)
	a("PUT /api/v1/retention/policies/{id}", s.savePolicy)
	a("DELETE /api/v1/retention/policies/{id}", s.deletePolicy)
	a("POST /api/v1/retention/run", s.runRetention)
	a("GET /api/v1/retention/runs", s.listJobsOf("retention"))

	a("GET /api/v1/immutable-rules", s.listImmutable)
	a("POST /api/v1/immutable-rules", s.createImmutable)
	a("DELETE /api/v1/immutable-rules/{id}", s.deleteImmutable)

	a("POST /api/v1/gc/run", s.runGC)
	a("GET /api/v1/gc/runs", s.listJobsOf("gc"))
	a("GET /api/v1/jobs/{id}", s.getJob)
	a("POST /api/v1/reconcile", s.reconcile)

	a("GET /api/v1/webhooks", s.listWebhooks)
	a("POST /api/v1/webhooks", s.createWebhook)
	a("PATCH /api/v1/webhooks/{id}", s.toggleWebhook)
	a("DELETE /api/v1/webhooks/{id}", s.deleteWebhook)
	a("GET /api/v1/webhooks/{id}/deliveries", s.listDeliveries)
	a("POST /api/v1/webhooks/{id}/ping", s.pingWebhook)

	a("GET /api/v1/audit", s.listAudit)

	h("GET /api/v1/stats", s.getStats)
	a("GET /api/v1/settings", s.getSettings)
	a("PUT /api/v1/settings/{section}", s.putSettings)
	a("DELETE /api/v1/settings/{section}", s.resetSettings)
	a("POST /api/v1/settings/oidc/test", s.testOIDC)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { apiError(w, http.StatusNotFound, "not found") })
	mux.Handle("/", s.uiHandler())
	return securityHeaders(mux)
}

// ---- authentication ----

func (s *Server) authed(fn handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := s.caller(r)
		if err != nil {
			if errors.Is(err, auth.ErrTooManyAttempts) {
				apiError(w, http.StatusTooManyRequests, err.Error())
				return
			}
			apiError(w, http.StatusUnauthorized, "login required")
			return
		}
		if c.Session && r.Method != http.MethodGet && r.Method != http.MethodHead &&
			subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(c.CSRF)) != 1 {
			apiError(w, http.StatusForbidden, "missing or wrong CSRF token")
			return
		}
		if c.User.MustChangePassword && !allowedWithTempPassword(r) {
			apiError(w, http.StatusForbidden, "password_change_required")
			return
		}
		fn(w, r, c)
	})
}

// allowedWithTempPassword lists what a user signed in with a temporary password may do.
func allowedWithTempPassword(r *http.Request) bool {
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/me", "POST /api/v1/me/password":
		return true
	}
	return false
}

func adminOnly(fn handler) handler {
	return func(w http.ResponseWriter, r *http.Request, c *caller) {
		if !c.User.IsAdmin {
			apiError(w, http.StatusForbidden, "administrators only")
			return
		}
		fn(w, r, c)
	}
}

// caller authenticates by session cookie (web UI) or HTTP Basic (scripts; users only).
func (s *Server) caller(r *http.Request) (*caller, error) {
	ctx := r.Context()
	if ck, err := r.Cookie(sessionCookie); err == nil && ck.Value != "" {
		u, csrf, err := s.Store.SessionUser(ctx, hashToken(ck.Value))
		if err == nil && !u.Disabled {
			p, err := s.Auth.PrincipalForUser(ctx, u)
			if err != nil {
				return nil, err
			}
			return &caller{User: u, P: p, CSRF: csrf, Session: true}, nil
		}
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		return nil, auth.ErrInvalidCredentials
	}
	p, err := s.Auth.Authenticate(ctx, user, pass, remoteIP(r))
	if err != nil {
		return nil, err
	}
	if p.Kind != "user" {
		return nil, auth.ErrInvalidCredentials // robots are for docker, not the API
	}
	u, err := s.Store.UserByID(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	return &caller{User: u, P: p}, nil
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *store.User) (string, error) {
	id, csrf := randomToken(32), randomToken(24)
	if err := s.Store.CreateSession(r.Context(), hashToken(id), u.ID, csrf, s.Settings.Get().Auth.SessionTTL.D()); err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", HttpOnly: true,
		Secure: s.Cfg.SecureCookies(), SameSite: http.SameSiteLaxMode, MaxAge: int(s.Settings.Get().Auth.SessionTTL.D().Seconds())})
	s.Store.TouchUserLogin(r.Context(), u.ID)
	return csrf, nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if !readJSON(w, r, &in) {
		return
	}
	p, err := s.Auth.Authenticate(r.Context(), in.Username, in.Password, remoteIP(r))
	switch {
	case errors.Is(err, auth.ErrTooManyAttempts):
		apiError(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, auth.ErrTempPasswordExpired):
		s.audit(r, in.Username, "login_failed", "ui", "temporary password expired")
		apiError(w, http.StatusUnauthorized, err.Error())
		return
	case err != nil || p.Kind != "user":
		s.audit(r, in.Username, "login_failed", "ui", "")
		apiError(w, http.StatusUnauthorized, "wrong username or password")
		return
	}
	u, err := s.Store.UserByID(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	csrf, err := s.startSession(w, r, u)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, u.Username, "login", "ui", "")
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "csrf": csrf})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if ck, err := r.Cookie(sessionCookie); err == nil {
		s.Store.DeleteSession(r.Context(), hashToken(ck.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	v := s.Settings.Get()
	caches := []string{}
	for _, c := range v.ProxyCaches {
		caches = append(caches, c.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"oidc_enabled": v.OIDC.Ready(), "oidc_label": v.OIDC.ButtonLabel, "registry_host": s.registryHost(), "proxy_caches": caches,
		"gc_enabled": s.GC != nil, "scan_on_push": v.Scanning.ScanOnPush, "version": s.Version,
		"webhook_events": webhook.EventTypes,
	})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, c *caller) {
	roles, err := s.Store.Memberships(r.Context(), c.User.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": c.User, "csrf": c.CSRF, "roles": roles})
}

func (s *Server) newCLISecret(w http.ResponseWriter, r *http.Request, c *caller) {
	secret := auth.GenerateSecret()
	if err := s.Store.SetCLISecret(r.Context(), c.User.ID, auth.HashSecret(secret)); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "cli_secret_rotated", "user:"+c.User.Username, "")
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.New) < 12 {
		apiError(w, http.StatusBadRequest, "new password must be at least 12 characters")
		return
	}
	if c.User.HasPassword {
		if _, err := s.Auth.Authenticate(r.Context(), c.User.Username, in.Current, remoteIP(r)); err != nil {
			apiError(w, http.StatusForbidden, "current password is wrong")
			return
		}
		if in.New == in.Current {
			apiError(w, http.StatusBadRequest, "choose a password different from the current one")
			return
		}
	}
	hash, err := auth.HashPassword(in.New)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.Store.SetPassword(r.Context(), c.User.ID, hash); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "password_changed", "user:"+c.User.Username, "")
	w.WriteHeader(http.StatusNoContent)
}

// ---- helpers ----

func (s *Server) audit(r *http.Request, actor, action, resource, detail string) {
	if err := s.Store.AddAudit(context.WithoutCancel(r.Context()), store.AuditEntry{
		Actor: actor, Action: action, Resource: resource, Detail: detail, Addr: remoteIP(r)}); err != nil {
		s.Log.Error("audit write failed", "err", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, registryclient.ErrNotFound):
		apiError(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrExists):
		apiError(w, http.StatusConflict, "already exists")
	case errors.Is(err, store.ErrNotEmpty):
		apiError(w, http.StatusConflict, "not empty")
	default:
		s.Log.Error("api error", "err", err)
		apiError(w, http.StatusInternalServerError, "internal error")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apiError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// uiHandler serves the single-page app: real files when they exist, index.html otherwise.
func (s *Server) uiHandler() http.Handler {
	files := http.FileServerFS(s.UI)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p != "" {
			if f, err := s.UI.Open(p); err == nil {
				st, _ := f.Stat()
				f.Close()
				if st != nil && !st.IsDir() {
					if strings.HasPrefix(p, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					files.ServeHTTP(w, r)
					return
				}
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		if _, err := fs.Stat(s.UI, "index.html"); err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte("<!doctype html><title>openecr</title><p>The web UI is not built into this binary. Run <code>make ui</code> and rebuild, or use the Docker image.</p>"))
			return
		}
		http.ServeFileFS(w, r, s.UI, "index.html")
	})
}

func validRole(role string) bool {
	return slices.Contains([]string{"admin", "maintainer", "developer", "guest"}, role)
}
