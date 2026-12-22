package settings

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/store"
)

func TestDurationJSON(t *testing.T) {
	for in, want := range map[string]string{"24h": "1d", "7d": "7d", "90m": "1h30m", "2m": "2m", "30s": "30s", "0s": "0s", "2h": "2h"} {
		var d Duration
		if err := json.Unmarshal([]byte(`"`+in+`"`), &d); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if d.String() != want {
			t.Errorf("%s: got %s, want %s", in, d.String(), want)
		}
	}
	var d Duration
	if err := json.Unmarshal([]byte(`"soon"`), &d); err == nil {
		t.Error("bad duration accepted")
	}
}

func newLive(t *testing.T) *Live {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{GCInterval: 0, GCSafetyWindow: 2 * time.Hour, GCGrace: 2 * time.Minute, RetentionInterval: 24 * time.Hour,
		SessionTTL: 12 * time.Hour, TokenTTL: 5 * time.Minute, OIDCClientSecret: "env-secret",
		ProxyCaches: []config.ProxyCache{{Name: "dockerhub", URL: "http://cache:5000", Library: true}}}
	l, err := Load(ctx, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestUpdatePersistsAndNotifies(t *testing.T) {
	ctx := context.Background()
	l := newLive(t)
	if l.Get().GC.Enabled {
		t.Fatal("GC should start disabled when GW_GC_INTERVAL=0")
	}
	ch := l.Changed()
	if err := l.Update(ctx, "gc", []byte(`{"enabled":true,"interval":"6h"}`), "admin"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	default:
		t.Fatal("Changed not closed")
	}
	g := l.Get().GC
	if !g.Enabled || g.Interval.D() != 6*time.Hour || g.SafetyWindow.D() != 2*time.Hour {
		t.Fatalf("partial update lost fields: %+v", g)
	}
	if l.Saved()["gc"].UpdatedBy != "admin" {
		t.Fatal("saved marker missing")
	}

	// A fresh load sees the saved section over the environment.
	l2, err := Load(ctx, l.store, &config.Config{GCSafetyWindow: time.Hour, SessionTTL: time.Hour, TokenTTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if g2 := l2.Get().GC; !g2.Enabled || g2.Interval.D() != 6*time.Hour {
		t.Fatalf("not persisted: %+v", g2)
	}
	if err := l2.Reset(ctx, "gc"); err != nil {
		t.Fatal(err)
	}
	if l2.Get().GC.Enabled || l2.Get().GC.SafetyWindow.D() != time.Hour {
		t.Fatalf("reset did not restore env values: %+v", l2.Get().GC)
	}
}

func TestValidation(t *testing.T) {
	ctx := context.Background()
	l := newLive(t)
	bad := map[string]string{
		"gc":           `{"safety_window":"1m"}`,
		"auth":         `{"token_ttl":"2h"}`,
		"oidc":         `{"enabled":true,"issuer":"ftp://x"}`,
		"proxy_caches": `[{"name":"Bad Name","url":"http://x:5000"}]`,
		"retention":    `{"interval":"1m"}`,
	}
	for section, body := range bad {
		err := l.Update(ctx, section, []byte(body), "admin")
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s %s: want validation error, got %v", section, body, err)
		}
	}
	if err := l.Update(ctx, "gc", []byte(`{"bogus":1}`), "admin"); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestOIDCSecretKept(t *testing.T) {
	ctx := context.Background()
	l := newLive(t)
	err := l.Update(ctx, "oidc", []byte(`{"enabled":true,"issuer":"https://id.example.com/","client_id":"reg","admin_emails":[" A@x.io ","a@x.io"]}`), "admin")
	if err != nil {
		t.Fatal(err)
	}
	o := l.Get().OIDC
	if o.ClientSecret != "env-secret" || o.Issuer != "https://id.example.com" || len(o.AdminEmails) != 1 || o.AdminEmails[0] != "a@x.io" {
		t.Fatalf("got %+v", o)
	}
	if err := l.Update(ctx, "oidc", []byte(`{"client_secret":"new"}`), "admin"); err != nil {
		t.Fatal(err)
	}
	if l.Get().OIDC.ClientSecret != "new" {
		t.Fatal("secret not replaced")
	}
}

func TestProxyCacheListReplaced(t *testing.T) {
	ctx := context.Background()
	l := newLive(t)
	if err := l.Update(ctx, "proxy_caches", []byte(`[{"name":"ghcr","url":"http://cache-ghcr:5000/"}]`), "admin"); err != nil {
		t.Fatal(err)
	}
	v := l.Get()
	if len(v.ProxyCaches) != 1 || v.Cache("ghcr").URL != "http://cache-ghcr:5000" || v.Cache("dockerhub") != nil {
		t.Fatalf("got %+v", v.ProxyCaches)
	}
}

func TestSchedulerFollowsChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := newLive(t)
	var s Scheduler
	ran := make(chan struct{}, 4)
	go s.Loop(ctx, "gc", l, func(v *Values) (bool, time.Duration) { return v.GC.Enabled, v.GC.Interval.D() }, func() { ran <- struct{}{} })

	time.Sleep(50 * time.Millisecond)
	if !s.Next("gc").IsZero() {
		t.Fatal("disabled job has a next run")
	}
	// Next follows a settings change at once, without waiting for the loop.
	if err := l.Update(context.Background(), "gc", []byte(`{"enabled":true,"interval":"12h"}`), "admin"); err != nil {
		t.Fatal(err)
	}
	if n := time.Until(s.Next("gc")); n < 11*time.Hour || n > 12*time.Hour {
		t.Fatalf("next run in %v, want about 12h", n)
	}
	// Bypass validation to use a tiny interval.
	v := clone(*l.Get())
	v.GC.Enabled, v.GC.Interval = true, Duration(30*time.Millisecond)
	l.cur.Store(&v)
	l.notify()
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not run after being enabled")
	}
}
