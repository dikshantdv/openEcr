// Package config loads gateway settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// ProxyCache is a pull-through cache: a Distribution instance in proxy mode.
type ProxyCache struct {
	Name    string // referenced by proxy projects
	URL     string // internal URL of the proxy-mode Distribution
	Library bool   // prefix single-segment names with library/ (Docker Hub)
}

type Config struct {
	PublicURL     string        // how clients reach the gateway, e.g. https://registry.example.com
	PublicAddr    string        // listener for docker clients, API and UI
	InternalAddr  string        // listener for Distribution events, scanners and metrics; never expose
	UpstreamURL   string        // Distribution base URL, reachable only from the gateway
	DBPath        string        // SQLite file
	Realm         string        // token endpoint URL sent in WWW-Authenticate
	Service       string        // token audience
	Issuer        string        // token issuer
	TokenSecret   []byte        // HMAC key for registry tokens
	TokenTTL      time.Duration // lifetime of registry tokens
	InternalToken string        // shared secret for the internal listener (Distribution, scanners)

	RegistryConfig    string        // Distribution's config file; enables GC and reconcile
	GCInterval        time.Duration // 0 disables scheduled GC
	GCSafetyWindow    time.Duration // never collect blobs younger than this
	GCGrace           time.Duration // pause between marking and the second mark
	RetentionInterval time.Duration // 0 disables scheduled retention
	ScanOnPush        bool
	ProxyCaches       []ProxyCache

	AdminPassword string        // creates user "admin" on first start when there are no users
	SessionTTL    time.Duration // web UI session lifetime

	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCAdminEmails  []string

	// scanner worker
	ScannerRegistry    string // Distribution as trivy reaches it, e.g. registry:5000
	GatewayInternalURL string // gateway internal listener as the scanner reaches it
	TrivyPath          string
	TrivyCacheDir      string
}

func Load() (*Config, error) {
	var errs []error
	dur := func(key, def string) time.Duration {
		d, err := time.ParseDuration(env(key, def))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
		return d
	}
	c := &Config{
		PublicURL:          strings.TrimRight(env("GW_PUBLIC_URL", "http://localhost:5050"), "/"),
		PublicAddr:         env("GW_PUBLIC_ADDR", ":8080"),
		InternalAddr:       env("GW_INTERNAL_ADDR", ":8081"),
		UpstreamURL:        env("GW_UPSTREAM_URL", "http://localhost:5000"),
		DBPath:             env("GW_DB_PATH", "registry.db"),
		Service:            env("GW_SERVICE", "openecr"),
		Issuer:             env("GW_ISSUER", "openecr"),
		TokenSecret:        []byte(os.Getenv("GW_TOKEN_SECRET")),
		TokenTTL:           dur("GW_TOKEN_TTL", "5m"),
		InternalToken:      env("GW_INTERNAL_TOKEN", os.Getenv("GW_EVENTS_TOKEN")),
		RegistryConfig:     os.Getenv("GW_REGISTRY_CONFIG"),
		GCInterval:         dur("GW_GC_INTERVAL", "24h"),
		GCSafetyWindow:     dur("GW_GC_SAFETY_WINDOW", "2h"),
		GCGrace:            dur("GW_GC_GRACE", "2m"),
		RetentionInterval:  dur("GW_RETENTION_INTERVAL", "24h"),
		ScanOnPush:         env("GW_SCAN_ON_PUSH", "false") == "true",
		AdminPassword:      os.Getenv("GW_ADMIN_PASSWORD"),
		SessionTTL:         dur("GW_SESSION_TTL", "12h"),
		OIDCIssuer:         os.Getenv("GW_OIDC_ISSUER"),
		OIDCClientID:       os.Getenv("GW_OIDC_CLIENT_ID"),
		OIDCClientSecret:   os.Getenv("GW_OIDC_CLIENT_SECRET"),
		OIDCAdminEmails:    splitList(os.Getenv("GW_OIDC_ADMIN_EMAILS")),
		ScannerRegistry:    env("GW_SCANNER_REGISTRY", "registry:5000"),
		GatewayInternalURL: env("GW_GATEWAY_INTERNAL_URL", "http://gateway:8081"),
		TrivyPath:          env("GW_TRIVY_PATH", "trivy"),
		TrivyCacheDir:      os.Getenv("GW_TRIVY_CACHE_DIR"),
	}
	c.Realm = env("GW_REALM", c.PublicURL+"/auth/token")
	caches, err := ParseProxyCaches(os.Getenv("GW_PROXY_CACHES"))
	if err != nil {
		errs = append(errs, err)
	}
	c.ProxyCaches = caches
	return c, errors.Join(errs...)
}

// ParseProxyCaches reads "dockerhub=http://cache-dockerhub:5000|library ghcr=http://cache-ghcr:5000".
func ParseProxyCaches(s string) ([]ProxyCache, error) {
	var out []ProxyCache
	for _, f := range strings.Fields(s) {
		name, rest, ok := strings.Cut(f, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("GW_PROXY_CACHES: want name=url, got %q", f)
		}
		u, flag, _ := strings.Cut(rest, "|")
		if pu, err := url.Parse(u); err != nil || pu.Host == "" {
			return nil, fmt.Errorf("GW_PROXY_CACHES: bad url %q", u)
		}
		out = append(out, ProxyCache{Name: name, URL: u, Library: flag == "library"})
	}
	return out, nil
}

func (c *Config) Cache(name string) *ProxyCache {
	for i := range c.ProxyCaches {
		if c.ProxyCaches[i].Name == name {
			return &c.ProxyCaches[i]
		}
	}
	return nil
}

func (c *Config) OIDCEnabled() bool { return c.OIDCIssuer != "" && c.OIDCClientID != "" }

func (c *Config) SecureCookies() bool { return strings.HasPrefix(c.PublicURL, "https://") }

// ValidateServe checks the settings the server needs; CLI commands only need DBPath.
func (c *Config) ValidateServe() error {
	var errs []error
	if len(c.TokenSecret) < 32 {
		errs = append(errs, errors.New("GW_TOKEN_SECRET must be at least 32 bytes"))
	}
	if len(c.InternalToken) < 16 {
		errs = append(errs, errors.New("GW_INTERNAL_TOKEN (or GW_EVENTS_TOKEN) must be at least 16 characters"))
	}
	if c.TokenTTL < time.Minute || c.TokenTTL > time.Hour {
		errs = append(errs, errors.New("GW_TOKEN_TTL must be between 1m and 1h"))
	}
	if c.GCInterval > 0 && c.RegistryConfig == "" {
		errs = append(errs, errors.New("GW_GC_INTERVAL needs GW_REGISTRY_CONFIG (set GW_GC_INTERVAL=0 to disable GC)"))
	}
	if c.GCSafetyWindow < 10*time.Minute {
		errs = append(errs, errors.New("GW_GC_SAFETY_WINDOW must be at least 10m"))
	}
	if c.AdminPassword != "" && len(c.AdminPassword) < 12 {
		errs = append(errs, errors.New("GW_ADMIN_PASSWORD must be at least 12 characters"))
	}
	if c.OIDCIssuer != "" && (c.OIDCClientID == "" || c.OIDCClientSecret == "") {
		errs = append(errs, errors.New("GW_OIDC_ISSUER needs GW_OIDC_CLIENT_ID and GW_OIDC_CLIENT_SECRET"))
	}
	return errors.Join(errs...)
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		out = append(out, strings.ToLower(f))
	}
	return out
}
