// Package settings holds the gateway settings that can be changed at runtime from the web UI.
//
// Environment variables give the starting values. Once a section is saved from the UI it is
// stored in the database and wins over the environment until it is reset.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/store"
)

// Duration is a time.Duration written as "24h", "90m" or "7d" in JSON.
type Duration time.Duration

func (d Duration) D() time.Duration { return time.Duration(d) }

func (d Duration) String() string {
	t := time.Duration(d)
	if t > 0 && t%(24*time.Hour) == 0 {
		return strconv.Itoa(int(t/(24*time.Hour))) + "d"
	}
	s := t.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New(`durations are strings like "30m", "24h" or "7d"`)
	}
	v, err := ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// ParseDuration accepts Go durations plus a "d" (day) suffix.
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: use forms like 30m, 24h or 7d", s)
	}
	return v, nil
}

type GC struct {
	Enabled      bool     `json:"enabled"`       // run on a schedule
	Interval     Duration `json:"interval"`      // time between scheduled runs
	SafetyWindow Duration `json:"safety_window"` // never collect blobs younger than this
	Grace        Duration `json:"grace"`         // pause between hiding candidates and deleting them
}

type Retention struct {
	Enabled  bool     `json:"enabled"`
	Interval Duration `json:"interval"`
}

type Scanning struct {
	ScanOnPush bool `json:"scan_on_push"`
}

type OIDC struct {
	Enabled      bool     `json:"enabled"`
	Issuer       string   `json:"issuer"`
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret,omitempty"` // never sent to the UI
	AdminEmails  []string `json:"admin_emails"`
	ButtonLabel  string   `json:"button_label"`
}

// Ready reports whether SSO sign-in should be offered.
func (o OIDC) Ready() bool { return o.Enabled && o.Issuer != "" && o.ClientID != "" }

type Auth struct {
	SessionTTL Duration `json:"session_ttl"` // web UI sign-in lifetime
	TokenTTL   Duration `json:"token_ttl"`   // registry bearer token lifetime
}

type ProxyCache struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Library bool   `json:"library"`
}

// Values is one consistent snapshot of every section. Treat it as read-only.
type Values struct {
	GC          GC           `json:"gc"`
	Retention   Retention    `json:"retention"`
	Scanning    Scanning     `json:"scanning"`
	OIDC        OIDC         `json:"oidc"`
	Auth        Auth         `json:"auth"`
	ProxyCaches []ProxyCache `json:"proxy_caches"`
}

func (v *Values) Cache(name string) *ProxyCache {
	for i := range v.ProxyCaches {
		if v.ProxyCaches[i].Name == name {
			return &v.ProxyCaches[i]
		}
	}
	return nil
}

// Sections lists the names used in the API and the settings table.
var Sections = []string{"gc", "retention", "scanning", "oidc", "auth", "proxy_caches"}

// Saved describes a section stored from the UI.
type Saved struct {
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// Defaults builds the values the environment asks for.
func Defaults(c *config.Config) Values {
	v := Values{
		GC:        GC{Enabled: c.GCInterval > 0, Interval: Duration(c.GCInterval), SafetyWindow: Duration(c.GCSafetyWindow), Grace: Duration(c.GCGrace)},
		Retention: Retention{Enabled: c.RetentionInterval > 0, Interval: Duration(c.RetentionInterval)},
		Scanning:  Scanning{ScanOnPush: c.ScanOnPush},
		OIDC: OIDC{Enabled: c.OIDCEnabled(), Issuer: c.OIDCIssuer, ClientID: c.OIDCClientID, ClientSecret: c.OIDCClientSecret,
			AdminEmails: c.OIDCAdminEmails, ButtonLabel: "Sign in with single sign-on"},
		Auth: Auth{SessionTTL: Duration(c.SessionTTL), TokenTTL: Duration(c.TokenTTL)},
	}
	if v.GC.Interval <= 0 {
		v.GC.Interval = Duration(24 * time.Hour)
	}
	if v.Retention.Interval <= 0 {
		v.Retention.Interval = Duration(24 * time.Hour)
	}
	if v.OIDC.AdminEmails == nil {
		v.OIDC.AdminEmails = []string{}
	}
	v.ProxyCaches = []ProxyCache{}
	for _, pc := range c.ProxyCaches {
		v.ProxyCaches = append(v.ProxyCaches, ProxyCache{Name: pc.Name, URL: pc.URL, Library: pc.Library})
	}
	return v
}

// Live is the current settings, shared by every component.
type Live struct {
	store    *store.Store
	defaults Values

	mu      sync.Mutex // serialises updates
	cur     atomic.Pointer[Values]
	saved   atomic.Pointer[map[string]Saved]
	changed atomic.Pointer[chan struct{}]
}

// Load reads saved sections over the environment defaults.
func Load(ctx context.Context, st *store.Store, c *config.Config) (*Live, error) {
	l := &Live{store: st, defaults: Defaults(c)}
	ch := make(chan struct{})
	l.changed.Store(&ch)
	if err := l.reload(ctx); err != nil {
		return nil, err
	}
	return l, nil
}

// Static returns settings that never change, for tests and CLI commands.
func Static(v Values) *Live {
	l := &Live{defaults: v}
	ch := make(chan struct{})
	l.changed.Store(&ch)
	l.cur.Store(&v)
	saved := map[string]Saved{}
	l.saved.Store(&saved)
	return l
}

func (l *Live) reload(ctx context.Context) error {
	rows, err := l.store.ListSettings(ctx)
	if err != nil {
		return err
	}
	v := clone(l.defaults)
	saved := map[string]Saved{}
	for _, r := range rows {
		if err := decodeSection(&v, r.Section, []byte(r.Value)); err != nil {
			return fmt.Errorf("saved %s settings: %w", r.Section, err)
		}
		saved[r.Section] = Saved{UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy}
	}
	l.cur.Store(&v)
	l.saved.Store(&saved)
	return nil
}

// Get returns the current snapshot.
func (l *Live) Get() *Values { return l.cur.Load() }

// Saved reports which sections were saved from the UI.
func (l *Live) Saved() map[string]Saved { return *l.saved.Load() }

// Changed is closed the next time any setting changes.
func (l *Live) Changed() <-chan struct{} { return *l.changed.Load() }

func (l *Live) notify() {
	next := make(chan struct{})
	old := l.changed.Swap(&next)
	close(*old)
}

// Update validates and saves one section from JSON. Fields left out keep their current value;
// an empty OIDC client secret keeps the stored one.
func (l *Live) Update(ctx context.Context, section string, raw []byte, by string) error {
	if !slices.Contains(Sections, section) {
		return fmt.Errorf("unknown settings section %q", section)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cur := l.Get()
	v := clone(*cur)
	if section == "oidc" {
		v.OIDC.ClientSecret = "" // only a secret sent in this request replaces the stored one
	}
	if err := decodeSection(&v, section, raw); err != nil {
		return err
	}
	if section == "oidc" && v.OIDC.ClientSecret == "" {
		v.OIDC.ClientSecret = cur.OIDC.ClientSecret
	}
	if err := validate(&v, section); err != nil {
		return err
	}
	if l.store != nil {
		b, err := json.Marshal(sectionOf(&v, section))
		if err != nil {
			return err
		}
		if err := l.store.PutSetting(ctx, section, string(b), by); err != nil {
			return err
		}
		saved := maps(l.Saved())
		saved[section] = Saved{UpdatedAt: time.Now().UTC(), UpdatedBy: by}
		l.saved.Store(&saved)
	}
	l.cur.Store(&v)
	l.notify()
	return nil
}

// Reset forgets a saved section so the environment value applies again.
func (l *Live) Reset(ctx context.Context, section string) error {
	if !slices.Contains(Sections, section) {
		return fmt.Errorf("unknown settings section %q", section)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.store.DeleteSetting(ctx, section); err != nil {
		return err
	}
	if err := l.reload(ctx); err != nil {
		return err
	}
	l.notify()
	return nil
}

func maps(m map[string]Saved) map[string]Saved {
	out := make(map[string]Saved, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func clone(v Values) Values {
	v.OIDC.AdminEmails = slices.Clone(v.OIDC.AdminEmails)
	v.ProxyCaches = slices.Clone(v.ProxyCaches)
	return v
}

func sectionOf(v *Values, section string) any {
	switch section {
	case "gc":
		return &v.GC
	case "retention":
		return &v.Retention
	case "scanning":
		return &v.Scanning
	case "oidc":
		return &v.OIDC
	case "auth":
		return &v.Auth
	case "proxy_caches":
		return &v.ProxyCaches
	}
	return nil
}

func decodeSection(v *Values, section string, raw []byte) error {
	dst := sectionOf(v, section)
	if dst == nil {
		return fmt.Errorf("unknown settings section %q", section)
	}
	if section == "proxy_caches" {
		v.ProxyCaches = nil // a list is replaced, not merged
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid %s settings: %w", section, err)
	}
	if v.ProxyCaches == nil {
		v.ProxyCaches = []ProxyCache{}
	}
	if v.OIDC.AdminEmails == nil {
		v.OIDC.AdminEmails = []string{}
	}
	return nil
}

var cacheName = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*$`)

// ValidationError is a problem with the submitted values (HTTP 400).
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, a ...any) error { return &ValidationError{Msg: fmt.Sprintf(format, a...)} }

func validate(v *Values, section string) error {
	switch section {
	case "gc":
		g := &v.GC
		if g.Interval.D() < 10*time.Minute {
			return invalid("run garbage collection at most every 10 minutes")
		}
		if g.SafetyWindow.D() < 10*time.Minute {
			return invalid("the safety window must be at least 10m: shorter windows can delete layers of pushes still in progress")
		}
		if g.Grace.D() < 0 || g.Grace.D() > time.Hour {
			return invalid("the grace period must be between 0s and 1h")
		}
	case "retention":
		if v.Retention.Interval.D() < 10*time.Minute {
			return invalid("run retention at most every 10 minutes")
		}
	case "auth":
		if t := v.Auth.TokenTTL.D(); t < time.Minute || t > time.Hour {
			return invalid("registry tokens must last between 1m and 1h")
		}
		if t := v.Auth.SessionTTL.D(); t < 10*time.Minute || t > 30*24*time.Hour {
			return invalid("web sessions must last between 10m and 30d")
		}
	case "oidc":
		o := &v.OIDC
		o.Issuer = strings.TrimRight(strings.TrimSpace(o.Issuer), "/")
		o.ClientID = strings.TrimSpace(o.ClientID)
		o.ButtonLabel = strings.TrimSpace(o.ButtonLabel)
		if o.ButtonLabel == "" {
			o.ButtonLabel = "Sign in with single sign-on"
		}
		var emails []string
		for _, e := range o.AdminEmails {
			if e = strings.ToLower(strings.TrimSpace(e)); e != "" && !slices.Contains(emails, e) {
				if !strings.Contains(e, "@") {
					return invalid("%q is not an email address", e)
				}
				emails = append(emails, e)
			}
		}
		o.AdminEmails = emails
		if o.AdminEmails == nil {
			o.AdminEmails = []string{}
		}
		if o.Issuer != "" {
			u, err := url.Parse(o.Issuer)
			if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLocal(u.Hostname()))) {
				return invalid("the issuer must be an https URL, like https://accounts.google.com")
			}
		}
		if o.Enabled && (o.Issuer == "" || o.ClientID == "" || o.ClientSecret == "") {
			return invalid("to turn on single sign-on, fill in the issuer, client ID and client secret")
		}
	case "proxy_caches":
		seen := map[string]bool{}
		for i := range v.ProxyCaches {
			c := &v.ProxyCaches[i]
			c.Name = strings.TrimSpace(c.Name)
			c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
			if !cacheName.MatchString(c.Name) {
				return invalid("cache name %q: use lowercase letters, digits and . _ -", c.Name)
			}
			if seen[c.Name] {
				return invalid("cache name %q is used twice", c.Name)
			}
			seen[c.Name] = true
			u, err := url.Parse(c.URL)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return invalid("cache %s: %q is not an http(s) URL", c.Name, c.URL)
			}
		}
	}
	return nil
}

// isLocal allows plain http for an identity provider on this machine or on the container
// network (a bare service name such as "keycloak").
func isLocal(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost") ||
		!strings.Contains(host, ".")
}
