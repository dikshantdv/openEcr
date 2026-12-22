package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/dikshantdv/openEcr/internal/api"
	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/cosign"
	"github.com/dikshantdv/openEcr/internal/events"
	"github.com/dikshantdv/openEcr/internal/gateway"
	"github.com/dikshantdv/openEcr/internal/gc"
	"github.com/dikshantdv/openEcr/internal/metrics"
	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/retention"
	"github.com/dikshantdv/openEcr/internal/scan"
	"github.com/dikshantdv/openEcr/internal/settings"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
	"github.com/dikshantdv/openEcr/internal/webui"
)

// app holds the wired components shared by `serve` and the CLI commands.
type app struct {
	cfg       *config.Config
	log       *slog.Logger
	store     *store.Store
	registry  *registryclient.Client
	notifier  *webhook.Dispatcher
	gc        *gc.Collector // nil without GW_REGISTRY_CONFIG
	retention *retention.Engine
	live      *settings.Live // environment defaults plus settings saved from the UI
	driver    string         // storage driver name, "" without GW_REGISTRY_CONFIG
}

func newApp(ctx context.Context, log *slog.Logger) (*app, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, err
	}
	live, err := settings.Load(ctx, st, cfg)
	if err != nil {
		st.Close()
		return nil, err
	}
	a := &app{cfg: cfg, log: log, store: st, registry: registryclient.New(cfg.UpstreamURL), live: live}
	a.notifier = &webhook.Dispatcher{Store: st, Log: log, Client: &http.Client{Timeout: 15 * time.Second}}
	if cfg.RegistryConfig != "" {
		drv, err := openStorage(ctx, cfg.RegistryConfig)
		if err != nil {
			st.Close()
			return nil, err
		}
		a.gc = &gc.Collector{Store: st, Driver: drv, Log: log, SafetyWindow: cfg.GCSafetyWindow, Grace: cfg.GCGrace}
		a.driver = drv.Name()
	}
	a.retention = &retention.Engine{Store: st, Registry: a.registry, Log: log,
		OnDelete: func(ctx context.Context, it retention.Item) {
			metrics.Retention.WithLabelValues(it.Action).Inc()
			st.AddAudit(ctx, store.AuditEntry{Actor: "retention", Action: "delete",
				Resource: it.Repository + ":" + it.Tag + "@" + it.Digest, Detail: it.Reason})
			a.notifier.Emit(ctx, webhook.Event{Type: webhook.ArtifactDeleted, Operator: "retention",
				Repository: it.Repository, Tag: it.Tag, Digest: it.Digest, Data: map[string]string{"reason": it.Reason}})
		}}
	if a.gc != nil {
		a.retention.Reconcile = func(ctx context.Context) error {
			_, err := a.gc.Reconcile(ctx)
			return err
		}
	}
	return a, nil
}

func runServe(ctx context.Context) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	a, err := newApp(ctx, log)
	if err != nil {
		return err
	}
	defer a.store.Close()
	cfg := a.cfg
	if err := cfg.ValidateServe(); err != nil {
		return err
	}
	if err := bootstrapAdmin(ctx, a); err != nil {
		return err
	}

	live := a.live
	if a.gc != nil {
		a.gc.Params = func() (time.Duration, time.Duration) {
			g := live.Get().GC
			return g.SafetyWindow.D(), g.Grace.D()
		}
	}
	issuer := auth.NewIssuer(cfg.TokenSecret, cfg.Issuer, cfg.Service, cfg.TokenTTL)
	issuer.SetTTLSource(func() time.Duration { return live.Get().Auth.TokenTTL.D() })

	authn := &auth.Authenticator{Store: a.store, Limiter: auth.NewLimiter(10, 5*time.Minute)}
	gw, err := gateway.New(gateway.Options{
		Config: cfg, Store: a.store, Issuer: issuer, Settings: live,
		Auth: authn, Registry: a.registry, Notifier: a.notifier, Verifier: cosign.NewVerifier(a.registry), Log: log,
	})
	if err != nil {
		return err
	}
	evh := &events.Handler{Store: a.store, Fetcher: a.registry, Token: cfg.InternalToken, Log: log,
		ScanOnPush: func() bool { return live.Get().Scanning.ScanOnPush }}
	sch := &scan.InternalHandler{Store: a.store, Token: cfg.InternalToken, Notifier: a.notifier, Log: log}
	sched := &settings.Scheduler{}
	apiSrv := &api.Server{Cfg: cfg, Store: a.store, Auth: authn, Registry: a.registry, Retention: a.retention,
		GC: a.gc, Notifier: a.notifier, Invalidate: gw.Invalidate, Log: log, UI: webui.FS(), Version: version,
		Settings: live, Schedule: sched, ScannerSeen: sch.LastSeen, StorageDriver: a.driver}
	internalMux := http.NewServeMux()
	internalMux.Handle("POST /internal/events", evh)
	internalMux.HandleFunc("POST /internal/scan/claim", sch.Claim)
	internalMux.HandleFunc("POST /internal/scan/result", sch.Report)
	internalMux.Handle("GET /metrics", metrics.Handler())
	internalMux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })

	// No read/write timeouts on the public listener: layer uploads and downloads can be long.
	public := &http.Server{Addr: cfg.PublicAddr, Handler: gw.Handler(apiSrv.Handler()),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	internal := &http.Server{Addr: cfg.InternalAddr, Handler: internalMux,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second}

	bg, stopBG := context.WithCancel(ctx)
	defer stopBG()
	go a.notifier.Run(bg)
	go every(bg, time.Minute, func() { updateUsageMetrics(bg, a.store) })
	go every(bg, time.Hour, func() { a.store.PurgeExpiredSessions(bg) })
	// Schedules follow the live settings: changing them in the UI takes effect without a restart.
	go sched.Loop(bg, "retention", live, func(v *settings.Values) (bool, time.Duration) {
		return v.Retention.Enabled, v.Retention.Interval.D()
	}, func() {
		if _, _, _, err := a.retention.Run(bg, false); err != nil {
			log.Error("scheduled retention failed", "err", err)
		}
	})
	if a.gc != nil {
		go sched.Loop(bg, "gc", live, func(v *settings.Values) (bool, time.Duration) {
			return v.GC.Enabled, v.GC.Interval.D()
		}, func() {
			res, _, err := a.gc.Run(bg, false)
			api.RecordGC(res, err)
			if err != nil {
				log.Error("scheduled gc failed", "err", err)
			}
		})
	}
	v := live.Get()
	log.Info("starting", "version", version, "public", cfg.PublicURL, "gc", a.gc != nil, "gc_scheduled", v.GC.Enabled,
		"retention_scheduled", v.Retention.Enabled, "scan_on_push", v.Scanning.ScanOnPush, "oidc", v.OIDC.Ready(),
		"proxy_caches", len(v.ProxyCaches), "ui_settings", len(live.Saved()))

	errCh := make(chan error, 2)
	for _, srv := range []*http.Server{public, internal} {
		go func() {
			log.Info("listening", "addr", srv.Addr)
			errCh <- srv.ListenAndServe()
		}()
	}
	var runErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = err
		}
	}
	stopBG()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	public.Shutdown(shutdownCtx)
	internal.Shutdown(shutdownCtx)
	return runErr
}

// every runs fn each interval (first run after one interval) until ctx ends.
func every(ctx context.Context, interval time.Duration, fn func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

func updateUsageMetrics(ctx context.Context, st *store.Store) {
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return
	}
	for _, p := range projects {
		metrics.ProjectUsage.WithLabelValues(p.Name).Set(float64(p.UsageBytes))
		metrics.ProjectQuota.WithLabelValues(p.Name).Set(float64(p.QuotaBytes))
	}
}

// bootstrapAdmin creates user "admin" from GW_ADMIN_PASSWORD when no users exist yet.
func bootstrapAdmin(ctx context.Context, a *app) error {
	if a.cfg.AdminPassword == "" {
		return nil
	}
	n, err := a.store.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	if taken, err := a.store.NameTaken(ctx, "admin"); err != nil || taken {
		return err
	}
	hash, err := auth.HashPassword(a.cfg.AdminPassword)
	if err != nil {
		return err
	}
	if _, err := a.store.CreateUser(ctx, "admin", "", hash, true, ""); err != nil {
		return err
	}
	a.log.Info("created initial admin user", "username", "admin")
	return nil
}
