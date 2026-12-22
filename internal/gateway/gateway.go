// Package gateway is the public front door: it issues tokens, checks every /v2/ request
// against the caller's token and the project's policies, and proxies allowed requests to
// Distribution (or to a pull-through cache).
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/cosign"
	"github.com/dikshantdv/openEcr/internal/metrics"
	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/retention"
	"github.com/dikshantdv/openEcr/internal/settings"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

const apiVersionHeader = "Docker-Distribution-API-Version"

type Notifier interface {
	Emit(ctx context.Context, ev webhook.Event)
}

type Options struct {
	Config   *config.Config
	Store    *store.Store
	Issuer   *auth.Issuer
	Auth     *auth.Authenticator
	Registry *registryclient.Client
	Notifier Notifier
	Verifier *cosign.Verifier
	Log      *slog.Logger
	Settings *settings.Live // proxy caches; nil = taken from Config
}

type Gateway struct {
	Options
	main     *httputil.ReverseProxy
	cachesMu sync.Mutex
	caches   map[string]*cacheProxy // by name; rebuilt when its URL changes
	imm      immutableCache
}

type cacheProxy struct {
	settings.ProxyCache
	proxy *httputil.ReverseProxy
}

func New(o Options) (*Gateway, error) {
	target, err := parseUpstream(o.Config.UpstreamURL)
	if err != nil {
		return nil, err
	}
	g := &Gateway{Options: o, main: newProxy(target, o.Log), caches: map[string]*cacheProxy{}}
	g.imm.store = o.Store
	if g.Settings == nil {
		g.Settings = settings.Static(settings.Defaults(o.Config))
	}
	return g, nil
}

// cache returns the proxy for a pull-through cache as currently configured, or nil.
func (g *Gateway) cache(name string) *cacheProxy {
	pc := g.Settings.Get().Cache(name)
	if pc == nil {
		return nil
	}
	g.cachesMu.Lock()
	defer g.cachesMu.Unlock()
	if c := g.caches[name]; c != nil && c.ProxyCache == *pc {
		return c
	}
	u, err := parseUpstream(pc.URL)
	if err != nil {
		g.Log.Error("bad pull-through cache URL", "cache", name, "err", err)
		return nil
	}
	c := &cacheProxy{ProxyCache: *pc, proxy: newProxy(u, g.Log)}
	g.caches[name] = c
	return c
}

func parseUpstream(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid upstream URL %q", raw)
	}
	return u, nil
}

func newProxy(target *url.URL, log *slog.Logger) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
			pr.Out.Header.Del("Authorization") // backends trust the gateway; never forward client tokens
			pr.Out.Header.Del("Cookie")
		},
		FlushInterval: -1, // stream layers through as they arrive
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
				log.Debug("client went away", "method", r.Method, "path", r.URL.Path)
				return // nobody is listening for a response
			}
			log.Error("upstream request failed", "method", r.Method, "path", r.URL.Path, "err", err)
			writeError(w, http.StatusBadGateway, "UNAVAILABLE", "registry backend unavailable")
		},
	}
}

// Handler serves the registry API; every other path goes to rest (the web API and UI).
func (g *Gateway) Handler(rest http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/token", g.handleToken)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("/v2/", g.handleV2)
	if rest != nil {
		mux.Handle("/", rest)
	}
	return logRequests(g.Log, mux)
}

func (g *Gateway) handleV2(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown endpoint")
		return
	}
	claims, tokenErr := g.bearerClaims(r)

	switch rt.kind {
	case routeBase:
		if claims == nil {
			g.challenge(w, "", false, tokenErr)
			return
		}
		w.Header().Set(apiVersionHeader, "registry/2.0")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("{}"))
		return
	case routeCatalog:
		if claims == nil || !claims.Allows("registry", "catalog", "*") {
			g.challenge(w, "registry:catalog:*", claims != nil, tokenErr)
			return
		}
		g.main.ServeHTTP(w, r)
		return
	}

	if !validRepoName(rt.repo) {
		writeError(w, http.StatusBadRequest, "NAME_INVALID", "invalid repository name")
		return
	}
	action := requiredAction(r.Method)
	if claims == nil || !claims.Allows("repository", rt.repo, action) {
		scope := action
		if action == "push" {
			scope = "pull,push" // what docker asks for when pushing
		}
		g.challenge(w, "repository:"+rt.repo+":"+scope, claims != nil, tokenErr)
		return
	}

	proj, err := g.Store.ProjectByName(r.Context(), store.ProjectOf(rt.repo))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		g.internalError(w, "project lookup", err)
		return
	}
	if proj != nil && proj.Kind == "proxy" {
		g.serveCache(w, r, rt, proj)
		return
	}
	if action != "pull" && proj == nil {
		g.deny(w, "no_project", fmt.Sprintf("project %q does not exist; an admin must create it before pushing", store.ProjectOf(rt.repo)))
		return
	}

	req := &request{w: w, r: r, rt: rt, claims: claims, proj: proj, actor: claims.Subject}
	switch rt.resource {
	case "blobs":
		g.serveBlob(req)
	case "manifests":
		g.serveManifest(req)
	default:
		g.main.ServeHTTP(w, r)
	}
}

// handleToken implements the Docker token endpoint (HTTP Basic auth: robot or user).
func (g *Gateway) handleToken(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if svc := q.Get("service"); svc != "" && svc != g.Config.Service {
		writeError(w, http.StatusBadRequest, "UNSUPPORTED", "unknown service")
		return
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		metrics.Tokens.WithLabelValues("denied").Inc()
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		return
	}
	p, err := g.Auth.Authenticate(r.Context(), user, pass, clientIP(r))
	switch {
	case errors.Is(err, auth.ErrTooManyAttempts):
		metrics.Tokens.WithLabelValues("limited").Inc()
		writeError(w, http.StatusTooManyRequests, "TOOMANYREQUESTS", err.Error())
		return
	case errors.Is(err, auth.ErrInvalidCredentials):
		metrics.Tokens.WithLabelValues("denied").Inc()
		g.Log.Warn("token denied", "user", user, "addr", r.RemoteAddr)
		g.audit(r.Context(), user, "login_failed", "registry", "docker token request", r)
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid credentials")
		return
	case errors.Is(err, auth.ErrTempPasswordExpired):
		metrics.Tokens.WithLabelValues("denied").Inc()
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	case err != nil:
		g.internalError(w, "authenticate", err)
		return
	}
	if p.MustChangePassword {
		metrics.Tokens.WithLabelValues("denied").Inc()
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "sign in to the web UI and replace your temporary password first")
		return
	}

	access := auth.Grant(p, auth.ParseScopes(q["scope"]))
	tok, err := g.Issuer.Issue(p.Name, access)
	if err != nil {
		g.internalError(w, "sign token", err)
		return
	}
	metrics.Tokens.WithLabelValues("issued").Inc()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"token":        tok.Value,
		"access_token": tok.Value,
		"expires_in":   tok.ExpiresIn,
		"issued_at":    tok.IssuedAt.Format(time.RFC3339),
	})
}

func (g *Gateway) bearerClaims(r *http.Request) (*auth.Claims, error) {
	h := r.Header.Get("Authorization")
	const prefix = "bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return nil, nil
	}
	return g.Issuer.Verify(strings.TrimSpace(h[len(prefix):]))
}

// challenge answers 401 with the WWW-Authenticate header docker uses to fetch a token.
func (g *Gateway) challenge(w http.ResponseWriter, scope string, hadToken bool, tokenErr error) {
	v := fmt.Sprintf(`Bearer realm=%q,service=%q`, g.Config.Realm, g.Config.Service)
	if scope != "" {
		v += fmt.Sprintf(`,scope=%q`, scope)
	}
	msg := "authentication required"
	switch {
	case tokenErr != nil:
		v += `,error="invalid_token"`
		msg = "invalid or expired token"
	case hadToken:
		v += `,error="insufficient_scope"`
		msg = "access denied"
	}
	w.Header().Set("WWW-Authenticate", v)
	writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", msg)
}

func (g *Gateway) deny(w http.ResponseWriter, reason, msg string) {
	metrics.Denials.WithLabelValues(reason).Inc()
	writeError(w, http.StatusForbidden, "DENIED", msg)
}

func (g *Gateway) internalError(w http.ResponseWriter, what string, err error) {
	g.Log.Error(what+" failed", "err", err)
	writeError(w, http.StatusInternalServerError, "UNKNOWN", "internal error")
}

func (g *Gateway) audit(ctx context.Context, actor, action, resource, detail string, r *http.Request) {
	if err := g.Store.AddAudit(context.WithoutCancel(ctx), store.AuditEntry{
		Actor: actor, Action: action, Resource: resource, Detail: detail, Addr: clientIP(r)}); err != nil {
		g.Log.Error("audit write failed", "err", err)
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type registryError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(apiVersionHeader, "registry/2.0")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string][]registryError{"errors": {{Code: code, Message: msg}}})
}

// immutableCache keeps compiled immutability rules for a few seconds.
type immutableCache struct {
	store  *store.Store
	mu     sync.Mutex
	rules  []retention.Immutable
	loaded time.Time
}

func (c *immutableCache) get(ctx context.Context) ([]retention.Immutable, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.loaded) < 10*time.Second {
		return c.rules, nil
	}
	raw, err := c.store.ListImmutableRules(ctx)
	if err != nil {
		return nil, err
	}
	rules, err := retention.CompileImmutable(raw)
	if err != nil {
		return nil, err
	}
	c.rules, c.loaded = rules, time.Now()
	return rules, nil
}

// Invalidate makes the next request reload immutability rules.
func (g *Gateway) Invalidate() {
	g.imm.mu.Lock()
	g.imm.loaded = time.Time{}
	g.imm.mu.Unlock()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController (used by ReverseProxy to flush) reach the real writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		d := time.Since(start)
		metrics.Requests.WithLabelValues(r.Method, metrics.CodeClass(rec.status)).Inc()
		metrics.Duration.WithLabelValues(r.Method).Observe(d.Seconds())
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			return
		}
		log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"bytes", rec.bytes, "ms", d.Milliseconds(), "addr", r.RemoteAddr)
	})
}
