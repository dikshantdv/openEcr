package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/settings"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

type nop struct{}

func (nop) Emit(context.Context, webhook.Event) {}

const pw = "correct-horse-battery"

func newServer(t *testing.T) (*httptest.Server, *store.Store) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hash, _ := auth.HashPassword(pw)
	if _, err := st.CreateUser(ctx, "boss", "", hash, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(ctx, "dev", "", hash, false, ""); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{PublicURL: "http://localhost", SessionTTL: time.Hour, TokenTTL: 5 * time.Minute, GCSafetyWindow: time.Hour,
		TokenSecret: []byte("0123456789abcdef0123456789abcdef"),
		ProxyCaches: []config.ProxyCache{{Name: "dockerhub", URL: "http://cache:5000", Library: true}}}
	live, err := settings.Load(ctx, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Cfg: cfg, Settings: live,
		Store: st, Auth: &auth.Authenticator{Store: st, Limiter: auth.NewLimiter(100, time.Minute)},
		Notifier: nop{}, Invalidate: func() {}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		UI: fstest.MapFS{"index.html": {Data: []byte("<html>ui</html>")}}}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv, st
}

type client struct {
	t    *testing.T
	base string
	http *http.Client
	csrf string
}

func login(t *testing.T, base, user string) *client {
	jar, _ := cookiejar.New(nil)
	c := &client{t: t, base: base, http: &http.Client{Jar: jar}}
	var out struct{ CSRF string }
	if code := c.call("POST", "/api/v1/login", map[string]string{"username": user, "password": pw}, &out); code != 200 {
		t.Fatalf("login %s: %d", user, code)
	}
	c.csrf = out.CSRF
	return c
}

func (c *client) call(method, path string, body any, out any) int {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func TestSessionsCSRFAndRoles(t *testing.T) {
	srv, _ := newServer(t)
	if code := (&client{t: t, base: srv.URL, http: http.DefaultClient}).call("GET", "/api/v1/projects", nil, nil); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
	if code := (&client{t: t, base: srv.URL, http: http.DefaultClient}).call("POST", "/api/v1/login", map[string]string{"username": "boss", "password": "nope-nope-nope"}, nil); code != 401 {
		t.Fatalf("bad password: %d", code)
	}

	boss := login(t, srv.URL, "boss")
	// Missing CSRF header is refused even with a valid session.
	saved := boss.csrf
	boss.csrf = ""
	if code := boss.call("POST", "/api/v1/projects", map[string]string{"name": "apps"}, nil); code != 403 {
		t.Fatalf("no csrf: %d", code)
	}
	boss.csrf = saved
	if code := boss.call("POST", "/api/v1/projects", map[string]string{"name": "apps"}, nil); code != 201 {
		t.Fatalf("create project: %d", code)
	}
	if code := boss.call("POST", "/api/v1/projects", map[string]string{"name": "Bad Name"}, nil); code != 400 {
		t.Fatalf("bad name: %d", code)
	}
	if code := boss.call("PUT", "/api/v1/projects/apps", map[string]any{"block_severity": "SEVERE"}, nil); code != 400 {
		t.Fatalf("bad severity: %d", code)
	}

	dev := login(t, srv.URL, "dev")
	var list []map[string]any
	dev.call("GET", "/api/v1/projects", nil, &list)
	if len(list) != 0 {
		t.Fatalf("non-member sees %v", list)
	}
	if code := dev.call("GET", "/api/v1/users", nil, nil); code != 403 {
		t.Fatalf("non-admin users list: %d", code)
	}
	if code := boss.call("PUT", "/api/v1/projects/apps/members", map[string]string{"username": "dev", "role": "developer"}, nil); code != 204 {
		t.Fatalf("add member: %d", code)
	}
	dev.call("GET", "/api/v1/projects", nil, &list)
	if len(list) != 1 || list[0]["role"] != "developer" {
		t.Fatalf("member sees %v", list)
	}
	// A developer can't change project settings or delete tags.
	if code := dev.call("PUT", "/api/v1/projects/apps", map[string]any{"quota_bytes": 1}, nil); code != 403 {
		t.Fatalf("developer edits project: %d", code)
	}
	if code := dev.call("DELETE", "/api/v1/repositories/tags?repo=apps/api&tag=v1", nil, nil); code != 403 {
		t.Fatalf("developer deletes tag: %d", code)
	}

	// Robot secrets are shown once and the name can't clash with a user.
	var created struct{ Secret string }
	if code := boss.call("POST", "/api/v1/robots", map[string]any{"name": "ci", "permissions": []map[string]any{{"repo_pattern": "apps/**", "actions": []string{"push"}}}}, &created); code != 201 || created.Secret == "" {
		t.Fatalf("robot: %d", code)
	}
	if code := boss.call("POST", "/api/v1/robots", map[string]any{"name": "dev", "permissions": []map[string]any{{"repo_pattern": "apps/**", "actions": []string{"pull"}}}}, nil); code != 409 {
		t.Fatalf("robot named like a user: %d", code)
	}

	// Logout ends the session.
	boss.call("POST", "/api/v1/logout", nil, nil)
	if code := boss.call("GET", "/api/v1/me", nil, nil); code != 401 {
		t.Fatalf("after logout: %d", code)
	}

	// Unknown UI paths fall back to index.html; unknown API paths are JSON 404s.
	resp, _ := http.Get(srv.URL + "/projects/apps")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "<html>ui</html>" {
		t.Fatalf("spa fallback: %d %q", resp.StatusCode, b)
	}
	if resp, _ := http.Get(srv.URL + "/api/v1/nothing"); resp.StatusCode != 404 {
		t.Fatalf("api 404: %d", resp.StatusCode)
	}
}

func TestSettingsAPI(t *testing.T) {
	srv, st := newServer(t)
	boss := login(t, srv.URL, "boss")
	dev := login(t, srv.URL, "dev")

	if code := dev.call("GET", "/api/v1/settings", nil, nil); code != 403 {
		t.Fatalf("non-admin read settings: %d", code)
	}
	var view map[string]any
	if code := boss.call("GET", "/api/v1/settings", nil, &view); code != 200 {
		t.Fatalf("get settings: %d", code)
	}
	if gc := view["gc"].(map[string]any); gc["safety_window"] != "1h" {
		t.Fatalf("gc defaults: %v", gc)
	}

	// Partial update; durations come back normalised.
	if code := boss.call("PUT", "/api/v1/settings/gc", map[string]any{"enabled": true, "interval": "12h"}, &view); code != 200 {
		t.Fatalf("put gc: %d", code)
	}
	if gc := view["gc"].(map[string]any); gc["enabled"] != true || gc["interval"] != "12h" || gc["safety_window"] != "1h" {
		t.Fatalf("gc after update: %v", gc)
	}
	if code := boss.call("PUT", "/api/v1/settings/gc", map[string]any{"safety_window": "1m"}, nil); code != 400 {
		t.Fatalf("too-short safety window: %d", code)
	}
	if code := boss.call("PUT", "/api/v1/settings/nope", map[string]any{}, nil); code != 400 {
		t.Fatalf("unknown section: %d", code)
	}

	// SSO: the secret is write-only and the login page learns about it from /config.
	if code := boss.call("PUT", "/api/v1/settings/oidc", map[string]any{"enabled": true, "issuer": "https://id.example.com",
		"client_id": "registry", "client_secret": "s3cret", "button_label": "Sign in with Example"}, &view); code != 200 {
		t.Fatalf("put oidc: %d", code)
	}
	o := view["oidc"].(map[string]any)
	if _, leaked := o["client_secret"]; leaked || o["client_secret_set"] != true {
		t.Fatalf("oidc view: %v", o)
	}
	var cfg map[string]any
	(&client{t: t, base: srv.URL, http: http.DefaultClient}).call("GET", "/api/v1/config", nil, &cfg)
	if cfg["oidc_enabled"] != true || cfg["oidc_label"] != "Sign in with Example" {
		t.Fatalf("config: %v", cfg)
	}

	// A cache used by a project can't be removed.
	if code := boss.call("POST", "/api/v1/projects", map[string]any{"name": "hub", "kind": "proxy", "proxy_cache": "dockerhub"}, nil); code != 201 {
		t.Fatalf("create proxy project: %d", code)
	}
	if code := boss.call("PUT", "/api/v1/settings/proxy_caches", []map[string]any{{"name": "ghcr", "url": "http://cache-ghcr:5000"}}, nil); code != 400 {
		t.Fatalf("removing used cache: %d", code)
	}
	if code := boss.call("PUT", "/api/v1/settings/proxy_caches", []map[string]any{
		{"name": "dockerhub", "url": "http://cache:5000", "library": true}, {"name": "ghcr", "url": "http://cache-ghcr:5000"}}, nil); code != 200 {
		t.Fatalf("adding cache: %d", code)
	}
	if code := boss.call("POST", "/api/v1/projects", map[string]any{"name": "gh", "kind": "proxy", "proxy_cache": "ghcr"}, nil); code != 201 {
		t.Fatalf("project on new cache: %d", code)
	}

	// Reset goes back to the environment values.
	if code := boss.call("DELETE", "/api/v1/settings/gc", nil, &view); code != 200 {
		t.Fatalf("reset gc: %d", code)
	}
	if view["gc"].(map[string]any)["enabled"] != false {
		t.Fatalf("gc not reset: %v", view["gc"])
	}
	entries, _ := st.ListAudit(context.Background(), store.AuditFilter{Action: "settings_update"})
	if len(entries) < 3 {
		t.Fatalf("settings changes not audited: %d", len(entries))
	}

	var stats map[string]any
	if code := dev.call("GET", "/api/v1/stats", nil, &stats); code != 200 || stats["health"] != nil {
		t.Fatalf("dev stats: %d %v", code, stats)
	}
	if code := boss.call("GET", "/api/v1/stats", nil, &stats); code != 200 || stats["health"] == nil {
		t.Fatalf("admin stats: %d %v", code, stats)
	}
}

func TestTemporaryPassword(t *testing.T) {
	srv, st := newServer(t)
	ctx := context.Background()
	boss := login(t, srv.URL, "boss")

	var created struct {
		User struct {
			ID                 int64 `json:"id"`
			MustChangePassword bool  `json:"must_change_password"`
		} `json:"user"`
		Temp string `json:"temporary_password"`
	}
	if code := boss.call("POST", "/api/v1/users", map[string]any{"username": "newbie", "email": "n@example.com"}, &created); code != 201 {
		t.Fatalf("create user: %d", code)
	}
	if len(created.Temp) != 19 || !created.User.MustChangePassword {
		t.Fatalf("created %+v", created)
	}

	// Signing in with the temporary password works, but only the password change is allowed.
	jar, _ := cookiejar.New(nil)
	nb := &client{t: t, base: srv.URL, http: &http.Client{Jar: jar}}
	var out struct {
		CSRF string
		User struct {
			MustChangePassword bool `json:"must_change_password"`
		}
	}
	if code := nb.call("POST", "/api/v1/login", map[string]string{"username": "newbie", "password": created.Temp}, &out); code != 200 || !out.User.MustChangePassword {
		t.Fatalf("temp login: %d %+v", code, out)
	}
	nb.csrf = out.CSRF
	if code := nb.call("GET", "/api/v1/me", nil, nil); code != 200 {
		t.Fatalf("me: %d", code)
	}
	for _, p := range []string{"/api/v1/projects", "/api/v1/stats"} {
		if code := nb.call("GET", p, nil, nil); code != 403 {
			t.Fatalf("%s with temp password: %d", p, code)
		}
	}
	if code := nb.call("POST", "/api/v1/me/cli-secret", nil, nil); code != 403 {
		t.Fatalf("cli secret with temp password: %d", code)
	}
	// Docker credentials with a temporary password are flagged so the registry refuses them.
	p, err := (&auth.Authenticator{Store: st}).Authenticate(ctx, "newbie", created.Temp, "x")
	if err != nil || !p.MustChangePassword {
		t.Fatalf("authenticate temp: %v %+v", err, p)
	}
	if code := nb.call("POST", "/api/v1/me/password", map[string]string{"current": created.Temp, "new": created.Temp}, nil); code != 400 {
		t.Fatalf("reuse temp: %d", code)
	}
	if code := nb.call("POST", "/api/v1/me/password", map[string]string{"current": created.Temp, "new": "my-own-long-password"}, nil); code != 204 {
		t.Fatalf("change: %d", code)
	}
	if code := nb.call("GET", "/api/v1/projects", nil, nil); code != 200 {
		t.Fatalf("after change: %d", code)
	}
	if _, err := (&auth.Authenticator{Store: st}).Authenticate(ctx, "newbie", created.Temp, "x"); err == nil {
		t.Fatal("old temporary password still works")
	}

	// An admin reset issues a new temporary password and signs the user out.
	var reset struct {
		Temp string `json:"temporary_password"`
	}
	if code := boss.call("POST", fmt.Sprintf("/api/v1/users/%d/password", created.User.ID), nil, &reset); code != 200 || reset.Temp == "" || reset.Temp == created.Temp {
		t.Fatalf("reset: %d", code)
	}
	if code := nb.call("GET", "/api/v1/me", nil, nil); code != 401 {
		t.Fatalf("session survived reset: %d", code)
	}
	var me struct{ User struct{ ID int64 } }
	boss.call("GET", "/api/v1/me", nil, &me)
	if code := boss.call("POST", fmt.Sprintf("/api/v1/users/%d/password", me.User.ID), nil, nil); code != 400 {
		t.Fatalf("self reset: %d", code)
	}

	// An expired temporary password no longer signs in.
	hash, _ := auth.HashPassword(reset.Temp)
	if err := st.SetTempPassword(ctx, created.User.ID, hash, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := (&auth.Authenticator{Store: st}).Authenticate(ctx, "newbie", reset.Temp, "x"); !errors.Is(err, auth.ErrTempPasswordExpired) {
		t.Fatalf("expired: %v", err)
	}
	if code := nb.call("POST", "/api/v1/login", map[string]string{"username": "newbie", "password": reset.Temp}, nil); code != 401 {
		t.Fatalf("expired login: %d", code)
	}
}

func TestUserProjects(t *testing.T) {
	srv, _ := newServer(t)
	boss := login(t, srv.URL, "boss")
	for _, p := range []string{"apps", "infra"} {
		if code := boss.call("POST", "/api/v1/projects", map[string]string{"name": p}, nil); code != 201 {
			t.Fatalf("create %s: %d", p, code)
		}
	}
	// Unknown project or bad role: nothing is created.
	if code := boss.call("POST", "/api/v1/users", map[string]any{"username": "x1", "projects": map[string]string{"nope": "guest"}}, nil); code != 400 {
		t.Fatalf("unknown project: %d", code)
	}
	if code := boss.call("POST", "/api/v1/users", map[string]any{"username": "x1", "projects": map[string]string{"apps": "owner"}}, nil); code != 400 {
		t.Fatalf("bad role: %d", code)
	}
	var created struct {
		User struct{ ID int64 } `json:"user"`
	}
	if code := boss.call("POST", "/api/v1/users", map[string]any{"username": "x1", "projects": map[string]string{"apps": "developer"}}, &created); code != 201 {
		t.Fatalf("create with projects: %d", code)
	}
	roles := func() map[string]string {
		var users []struct {
			ID       int64
			Projects map[string]string
		}
		boss.call("GET", "/api/v1/users", nil, &users)
		for _, u := range users {
			if u.ID == created.User.ID {
				return u.Projects
			}
		}
		t.Fatal("user missing")
		return nil
	}
	if r := roles(); len(r) != 1 || r["apps"] != "developer" {
		t.Fatalf("after create: %v", r)
	}
	path := fmt.Sprintf("/api/v1/users/%d/projects", created.User.ID)
	if code := boss.call("PUT", path, map[string]any{"projects": map[string]string{"infra": "guest", "apps": "maintainer"}}, nil); code != 204 {
		t.Fatalf("set: %d", code)
	}
	if r := roles(); len(r) != 2 || r["apps"] != "maintainer" || r["infra"] != "guest" {
		t.Fatalf("after set: %v", r)
	}
	if code := boss.call("PUT", path, map[string]any{"projects": map[string]string{"gone": "guest"}}, nil); code != 400 {
		t.Fatalf("unknown project on set: %d", code)
	}
	if code := boss.call("PUT", path, map[string]any{"projects": map[string]string{}}, nil); code != 204 || len(roles()) != 0 {
		t.Fatalf("clear: %d %v", code, roles())
	}
	if code := login(t, srv.URL, "dev").call("PUT", path, map[string]any{"projects": map[string]string{}}, nil); code != 403 {
		t.Fatalf("non-admin: %d", code)
	}
}

func TestAllProjectsRole(t *testing.T) {
	srv, st := newServer(t)
	ctx := context.Background()
	boss := login(t, srv.URL, "boss")
	boss.call("POST", "/api/v1/projects", map[string]string{"name": "apps"}, nil)
	devUser, _ := st.UserAuthByName(ctx, "dev")
	path := fmt.Sprintf("/api/v1/users/%d/projects", devUser.ID)

	if code := boss.call("PUT", path, map[string]any{"all_projects": "owner"}, nil); code != 400 {
		t.Fatalf("bad all_projects role: %d", code)
	}
	if code := boss.call("PUT", path, map[string]any{"all_projects": "guest", "projects": map[string]string{"apps": "maintainer"}}, nil); code != 204 {
		t.Fatalf("set: %d", code)
	}
	// A project created afterwards is covered too.
	boss.call("POST", "/api/v1/projects", map[string]string{"name": "later"}, nil)

	dev := login(t, srv.URL, "dev")
	var list []struct{ Name, Role string }
	dev.call("GET", "/api/v1/projects", nil, &list)
	got := map[string]string{}
	for _, p := range list {
		got[p.Name] = p.Role
	}
	if got["apps"] != "maintainer" || got["later"] != "guest" {
		t.Fatalf("roles seen by dev: %v", got)
	}
	p, err := (&auth.Authenticator{Store: st}).Authenticate(ctx, "dev", pw, "x")
	if err != nil {
		t.Fatal(err)
	}
	if a := p.Allowed("later/web"); len(a) != 1 || a[0] != "pull" {
		t.Fatalf("later/web: %v", a)
	}
	if a := p.Allowed("apps/web"); !slices.Contains(a, "delete") {
		t.Fatalf("apps/web: %v", a)
	}
	var users []struct {
		ID              int64
		AllProjectsRole string `json:"all_projects_role"`
	}
	boss.call("GET", "/api/v1/users", nil, &users)
	for _, u := range users {
		if u.ID == devUser.ID && u.AllProjectsRole != "guest" {
			t.Fatalf("users list all_projects_role = %q", u.AllProjectsRole)
		}
	}
	// Clearing it takes the access away again.
	if code := boss.call("PUT", path, map[string]any{"all_projects": "", "projects": map[string]string{}}, nil); code != 204 {
		t.Fatalf("clear: %d", code)
	}
	list = nil
	dev.call("GET", "/api/v1/projects", nil, &list)
	if len(list) != 0 {
		t.Fatalf("after clear: %v", list)
	}
}
