package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/distribution/distribution/v3/registry/storage/driver"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/retention"
	"github.com/dikshantdv/openEcr/internal/scan"
	"github.com/dikshantdv/openEcr/internal/storage"
	"github.com/dikshantdv/openEcr/internal/store"
)

func openStorage(ctx context.Context, path string) (driver.StorageDriver, error) {
	return storage.Open(ctx, path)
}

func cliApp(ctx context.Context) (*app, error) {
	return newApp(ctx, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// ---- users ----

func runUser(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("user: want create, list, passwd or delete")
	}
	a, err := cliApp(ctx)
	if err != nil {
		return err
	}
	defer a.store.Close()
	fs := flag.NewFlagSet("user "+args[0], flag.ContinueOnError)
	name := fs.String("username", "", "username")
	email := fs.String("email", "", "email")
	admin := fs.Bool("admin", false, "system administrator")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "create", "passwd":
		pw, err := readPassword()
		if err != nil {
			return err
		}
		hash, err := auth.HashPassword(pw)
		if err != nil {
			return err
		}
		if args[0] == "create" {
			if taken, err := a.store.NameTaken(ctx, *name); err != nil || taken {
				if err == nil {
					err = fmt.Errorf("name %q is already used by a user or robot", *name)
				}
				return err
			}
			if _, err := a.store.CreateUser(ctx, *name, *email, hash, *admin, ""); err != nil {
				return err
			}
			fmt.Printf("User %q created (admin=%v).\n", *name, *admin)
			return nil
		}
		u, err := a.store.UserAuthByName(ctx, *name)
		if err != nil {
			return err
		}
		if err := a.store.SetPassword(ctx, u.ID, hash); err != nil {
			return err
		}
		fmt.Printf("Password for %q changed.\n", *name)
		return nil
	case "list":
		users, err := a.store.ListUsers(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "USERNAME\tADMIN\tSSO\tDISABLED\tLAST LOGIN")
		for _, u := range users {
			fmt.Fprintf(tw, "%s\t%v\t%v\t%v\t%s\n", u.Username, u.IsAdmin, u.OIDC, u.Disabled, fmtTime(u.LastLoginAt))
		}
		return tw.Flush()
	case "delete":
		u, err := a.store.UserAuthByName(ctx, *name)
		if err != nil {
			return err
		}
		return a.store.DeleteUser(ctx, u.ID)
	}
	return fmt.Errorf("user: unknown subcommand %q", args[0])
}

// readPassword reads a password from stdin (pipe it in; it is never a flag, so it stays out of shell history).
func readPassword() (string, error) {
	fmt.Fprint(os.Stderr, "Password (min 12 chars), then Enter: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no password on stdin")
	}
	pw := strings.TrimRight(line, "\r\n")
	if len(pw) < 12 {
		return "", errors.New("password must be at least 12 characters")
	}
	return pw, nil
}

// ---- projects ----

func runProject(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("project: want create, list, delete or member")
	}
	a, err := cliApp(ctx)
	if err != nil {
		return err
	}
	defer a.store.Close()
	fs := flag.NewFlagSet("project "+args[0], flag.ContinueOnError)
	name := fs.String("name", "", "project name")
	cache := fs.String("proxy-cache", "", "make it a pull-through cache project for this configured cache")
	quota := fs.String("quota", "", "storage quota, e.g. 10GiB, 500MiB (empty = unlimited)")
	user := fs.String("user", "", "member username (project member)")
	role := fs.String("role", "developer", "member role: admin, maintainer, developer, guest")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "create":
		q, err := parseSize(*quota)
		if err != nil {
			return err
		}
		p := store.Project{Name: *name, Kind: "local", QuotaBytes: q}
		if *cache != "" {
			if a.live.Get().Cache(*cache) == nil {
				return fmt.Errorf("proxy cache %q is not configured (Settings → Proxy caches, or GW_PROXY_CACHES)", *cache)
			}
			p.Kind, p.ProxyCache = "proxy", *cache
		}
		if _, err := a.store.CreateProject(ctx, p); err != nil {
			return err
		}
		fmt.Printf("Project %q created (%s).\n", p.Name, p.Kind)
		return nil
	case "list":
		ps, err := a.store.ListProjects(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tKIND\tUSAGE\tQUOTA\tBLOCK\tSIGNED")
		for _, p := range ps {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%v\n", p.Name, p.Kind+" "+p.ProxyCache, humanSize(p.UsageBytes),
				humanSize(p.QuotaBytes), p.BlockSeverity, p.RequireSignature)
		}
		return tw.Flush()
	case "delete":
		return a.store.DeleteProject(ctx, *name)
	case "member":
		p, err := a.store.ProjectByName(ctx, *name)
		if err != nil {
			return err
		}
		u, err := a.store.UserAuthByName(ctx, *user)
		if err != nil {
			return err
		}
		if _, ok := store.RoleActions[*role]; !ok {
			return fmt.Errorf("unknown role %q", *role)
		}
		return a.store.SetMember(ctx, p.ID, u.ID, *role)
	}
	return fmt.Errorf("project: unknown subcommand %q", args[0])
}

func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	units := []struct {
		suffix string
		mult   int64
	}{{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1}}
	for _, u := range units {
		if n, ok := strings.CutSuffix(s, u.suffix); ok {
			var v float64
			if _, err := fmt.Sscanf(strings.TrimSpace(n), "%g", &v); err != nil || v < 0 {
				return 0, fmt.Errorf("bad size %q", s)
			}
			return int64(v * float64(u.mult)), nil
		}
	}
	return 0, fmt.Errorf("bad size %q (use e.g. 10GiB)", s)
}

// ---- retention, immutability, gc ----

func runRetention(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("retention: want add, list, delete or run")
	}
	a, err := cliApp(ctx)
	if err != nil {
		return err
	}
	defer a.store.Close()
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("retention add", flag.ContinueOnError)
		name := fs.String("name", "", "policy name")
		repos := fs.String("repos", "**", "repository glob")
		rules := fs.String("rules", "", `keep rules as JSON, e.g. '[{"tag_regex":"^v\\d+","keep_last":10}]'`)
		grace := fs.String("untagged-grace", "", "delete untagged manifests older than this (e.g. 7d); empty = leave them")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		p := store.RetentionPolicy{Name: *name, RepoPattern: *repos, Enabled: true}
		if err := json.Unmarshal([]byte(*rules), &p.Rules); err != nil {
			return fmt.Errorf("--rules: %w", err)
		}
		g, err := store.ParseDuration(*grace)
		if err != nil {
			return err
		}
		p.UntaggedGrace = store.Duration(g)
		if _, err := retention.Compile(p); err != nil {
			return err
		}
		saved, err := a.store.SaveRetentionPolicy(ctx, p)
		if err != nil {
			return err
		}
		return printJSON(saved)
	case "list":
		ps, err := a.store.ListRetentionPolicies(ctx)
		if err != nil {
			return err
		}
		return printJSON(ps)
	case "delete":
		fs := flag.NewFlagSet("retention delete", flag.ContinueOnError)
		id := fs.Int64("id", 0, "policy id")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return a.store.DeleteRetentionPolicy(ctx, *id)
	case "run":
		fs := flag.NewFlagSet("retention run", flag.ContinueOnError)
		dry := fs.Bool("dry-run", false, "only show what would be deleted")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		sum, items, _, err := a.retention.Run(ctx, *dry)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ACTION\tREPOSITORY\tTAG(S)\tDIGEST\tREASON\tERROR")
		for _, it := range items {
			t := it.Tag
			if it.Action == retention.ActionDeleteManifest {
				t = strings.Join(it.Tags, ",")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%.19s\t%s\t%s\n", it.Action, it.Repository, t, it.Digest, it.Reason, it.Error)
		}
		tw.Flush()
		return printJSON(sum)
	}
	return fmt.Errorf("retention: unknown subcommand %q", args[0])
}

func runImmutable(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("immutable: want add, list or delete")
	}
	a, err := cliApp(ctx)
	if err != nil {
		return err
	}
	defer a.store.Close()
	fs := flag.NewFlagSet("immutable "+args[0], flag.ContinueOnError)
	repos := fs.String("repos", "**", "repository glob")
	tags := fs.String("tags", "", "tag regex, e.g. ^v\\d+\\.\\d+\\.\\d+$")
	id := fs.Int64("id", 0, "rule id")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "add":
		if _, err := retention.CompileImmutable([]store.ImmutableRule{{RepoPattern: *repos, TagRegex: *tags}}); err != nil || *tags == "" {
			return fmt.Errorf("--tags must be a valid regex")
		}
		r, err := a.store.CreateImmutableRule(ctx, *repos, *tags)
		if err != nil {
			return err
		}
		return printJSON(r)
	case "list":
		rs, err := a.store.ListImmutableRules(ctx)
		if err != nil {
			return err
		}
		return printJSON(rs)
	case "delete":
		return a.store.DeleteImmutableRule(ctx, *id)
	}
	return fmt.Errorf("immutable: unknown subcommand %q", args[0])
}

func runGC(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("gc", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "only count what would be deleted")
	grace := fs.Duration("grace", -1, "override the pause between marking and sweeping")
	window := fs.Duration("safety-window", -1, "override GW_GC_SAFETY_WINDOW: blobs written more recently are never collected")
	if err := fs.Parse(args); err != nil {
		return err
	}
	a, err := newApp(ctx, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		return err
	}
	defer a.store.Close()
	if a.gc == nil {
		return errors.New("set GW_REGISTRY_CONFIG to Distribution's config file")
	}
	if *grace >= 0 {
		a.gc.Grace = *grace
	}
	if *window >= 0 {
		a.gc.SafetyWindow = *window
	}
	res, _, err := a.gc.Run(ctx, *dry)
	if err != nil {
		return err
	}
	return printJSON(res)
}

func runReconcile(ctx context.Context, _ []string) error {
	a, err := cliApp(ctx)
	if err != nil {
		return err
	}
	defer a.store.Close()
	if a.gc == nil {
		return errors.New("set GW_REGISTRY_CONFIG to Distribution's config file")
	}
	res, err := a.gc.Reconcile(ctx)
	if err != nil {
		return err
	}
	return printJSON(res)
}

// ---- scanner worker ----

func runScanner(ctx context.Context, _ []string) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load() // the worker has no database: it talks to the gateway over HTTP
	if err != nil {
		return err
	}
	if len(cfg.InternalToken) < 16 {
		return errors.New("GW_INTERNAL_TOKEN must be set (same value as the gateway's)")
	}
	w := &scan.Worker{GatewayURL: cfg.GatewayInternalURL, Token: cfg.InternalToken, Registry: cfg.ScannerRegistry,
		TrivyPath: cfg.TrivyPath, CacheDir: cfg.TrivyCacheDir, Log: log}
	log.Info("scanner started", "gateway", cfg.GatewayInternalURL, "registry", cfg.ScannerRegistry)
	return w.Run(ctx)
}
