package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/dikshantdv/openEcr/internal/settings"
	"github.com/dikshantdv/openEcr/internal/store"
)

func (s *Server) registryHost() string {
	return strings.TrimPrefix(strings.TrimPrefix(s.Cfg.PublicURL, "https://"), "http://")
}

// settingsView is what the settings pages show: current values (no secrets), where they come
// from, and the state of the jobs they control.
func (s *Server) settingsView(ctx context.Context) (map[string]any, error) {
	v := *s.Settings.Get()
	oidcView := struct {
		settings.OIDC
		ClientSecretSet bool   `json:"client_secret_set"`
		RedirectURL     string `json:"redirect_url"`
	}{OIDC: v.OIDC, ClientSecretSet: v.OIDC.ClientSecret != "", RedirectURL: s.oidcRedirectURL()}
	oidcView.ClientSecret = ""

	lastJob := func(kind string) *store.Job {
		jobs, err := s.Store.ListJobs(ctx, kind, 1)
		if err != nil || len(jobs) == 0 {
			return nil
		}
		return &jobs[0]
	}
	next := func(name string) *time.Time {
		if s.Schedule == nil {
			return nil
		}
		t := s.Schedule.Next(name)
		if t.IsZero() {
			return nil
		}
		t = t.UTC()
		return &t
	}
	var scannerSeen *time.Time
	if s.ScannerSeen != nil {
		if t := s.ScannerSeen(); !t.IsZero() {
			scannerSeen = &t
		}
	}
	stats, err := s.Store.Stats(ctx, nil)
	if err != nil {
		return nil, err
	}
	caches := []map[string]any{}
	for _, c := range v.ProxyCaches {
		used, err := s.Store.ProjectsUsingCache(ctx, c.Name)
		if err != nil {
			return nil, err
		}
		if used == nil {
			used = []string{}
		}
		caches = append(caches, map[string]any{"name": c.Name, "url": c.URL, "library": c.Library, "projects": used})
	}
	return map[string]any{
		"gc": v.GC, "retention": v.Retention, "scanning": v.Scanning, "oidc": oidcView, "auth": v.Auth,
		"proxy_caches": caches,
		"saved":        s.Settings.Saved(),
		"status": map[string]any{
			"gc_available":      s.GC != nil,
			"next_gc":           next("gc"),
			"next_retention":    next("retention"),
			"last_gc":           lastJob("gc"),
			"last_retention":    lastJob("retention"),
			"scanner_last_seen": scannerSeen,
			"scan_queue":        stats.ScanQueue,
			"scan_failed":       stats.ScanFailed,
			"unscanned":         stats.Unscanned,
			"gc_pending":        stats.GCPending,
		},
		"system": map[string]any{
			"version": s.Version, "public_url": s.Cfg.PublicURL, "registry_host": s.registryHost(),
			"upstream_url": s.Cfg.UpstreamURL, "db_path": s.Cfg.DBPath, "registry_config": s.Cfg.RegistryConfig,
			"storage_driver": s.StorageDriver, "token_service": s.Cfg.Service,
		},
	}, nil
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request, c *caller) {
	view, err := s.settingsView(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// checkCachesInUse refuses to drop a pull-through cache that a project still pulls through.
func (s *Server) checkCachesInUse(ctx context.Context, next []settings.ProxyCache) error {
	for _, old := range s.Settings.Get().ProxyCaches {
		if slices.ContainsFunc(next, func(c settings.ProxyCache) bool { return c.Name == old.Name }) {
			continue
		}
		used, err := s.Store.ProjectsUsingCache(ctx, old.Name)
		if err != nil {
			return err
		}
		if len(used) > 0 {
			return &settings.ValidationError{Msg: fmt.Sprintf("cache %q is used by project %s: delete or change the project first", old.Name, strings.Join(used, ", "))}
		}
	}
	return nil
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request, c *caller) {
	section := r.PathValue("section")
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		apiError(w, http.StatusBadRequest, "unreadable body")
		return
	}
	if section == "proxy_caches" {
		var next []settings.ProxyCache
		if err := json.Unmarshal(raw, &next); err != nil {
			apiError(w, http.StatusBadRequest, "invalid proxy cache list")
			return
		}
		if err := s.checkCachesInUse(r.Context(), next); err != nil {
			s.settingsError(w, err)
			return
		}
	}
	if err := s.Settings.Update(r.Context(), section, raw, c.User.Username); err != nil {
		s.settingsError(w, err)
		return
	}
	s.audit(r, c.User.Username, "settings_update", "settings/"+section, "")
	s.getSettings(w, r, c)
}

func (s *Server) resetSettings(w http.ResponseWriter, r *http.Request, c *caller) {
	section := r.PathValue("section")
	if section == "proxy_caches" {
		defaults := settings.Defaults(s.Cfg)
		if err := s.checkCachesInUse(r.Context(), defaults.ProxyCaches); err != nil {
			s.settingsError(w, err)
			return
		}
	}
	if err := s.Settings.Reset(r.Context(), section); err != nil {
		s.settingsError(w, err)
		return
	}
	s.audit(r, c.User.Username, "settings_reset", "settings/"+section, "back to environment values")
	s.getSettings(w, r, c)
}

func (s *Server) settingsError(w http.ResponseWriter, err error) {
	var ve *settings.ValidationError
	if errors.As(err, &ve) || strings.HasPrefix(err.Error(), "invalid ") || strings.HasPrefix(err.Error(), "unknown settings") {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.fail(w, err)
}

// testOIDC runs discovery against an issuer so a typo shows up before anyone tries to sign in.
func (s *Server) testOIDC(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		Issuer string `json:"issuer"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	issuer := strings.TrimRight(strings.TrimSpace(in.Issuer), "/")
	if issuer == "" {
		issuer = s.Settings.Get().OIDC.Issuer
	}
	if issuer == "" {
		apiError(w, http.StatusBadRequest, "enter the issuer URL first")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	var meta struct {
		Scopes []string `json:"scopes_supported"`
	}
	_ = p.Claims(&meta)
	ep := p.Endpoint()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "issuer": issuer,
		"authorization_endpoint": ep.AuthURL, "token_endpoint": ep.TokenURL, "scopes": meta.Scopes})
}

// getStats feeds the overview page. Non-admins only see counts for their own projects.
func (s *Server) getStats(w http.ResponseWriter, r *http.Request, c *caller) {
	ctx := r.Context()
	var scope []string
	if !c.User.IsAdmin && c.User.AllProjectsRole == "" {
		roles, err := s.Store.Memberships(ctx, c.User.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		scope = []string{}
		for p := range roles {
			scope = append(scope, p)
		}
	}
	stats, err := s.Store.Stats(ctx, scope)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := map[string]any{"stats": stats}
	if c.User.IsAdmin {
		v := s.Settings.Get()
		jobs := map[string]any{}
		for _, kind := range []string{"gc", "retention"} {
			list, err := s.Store.ListJobs(ctx, kind, 1)
			if err != nil {
				s.fail(w, err)
				return
			}
			if len(list) > 0 {
				jobs[kind] = list[0]
			}
		}
		recent, err := s.Store.ListAudit(ctx, store.AuditFilter{Action: "push", Limit: 8})
		if err != nil {
			s.fail(w, err)
			return
		}
		var scannerSeen *time.Time
		if s.ScannerSeen != nil {
			if t := s.ScannerSeen(); !t.IsZero() {
				scannerSeen = &t
			}
		}
		out["jobs"] = jobs
		out["recent_pushes"] = recent
		out["health"] = map[string]any{
			"gc_available": s.GC != nil, "gc_scheduled": s.GC != nil && v.GC.Enabled, "retention_scheduled": v.Retention.Enabled,
			"scan_on_push": v.Scanning.ScanOnPush, "scanner_last_seen": scannerSeen, "oidc": v.OIDC.Ready(),
			"proxy_caches": len(v.ProxyCaches),
		}
	}
	writeJSON(w, http.StatusOK, out)
}
