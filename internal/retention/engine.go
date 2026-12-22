package retention

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/store"
)

var ErrBusy = errors.New("another retention run is in progress")

type Summary struct {
	DryRun           bool `json:"dry_run"`
	Repositories     int  `json:"repositories"`
	TagsKept         int  `json:"tags_kept"`
	TagsDeleted      int  `json:"tags_deleted"`
	ManifestsDeleted int  `json:"manifests_deleted"`
	Errors           int  `json:"errors"`
}

type Engine struct {
	Store     *store.Store
	Registry  *registryclient.Client
	Log       *slog.Logger
	Reconcile func(context.Context) error // optional: sync the database from storage first
	Now       func() time.Time
	// OnDelete is called after each successful deletion (audit, webhooks).
	OnDelete func(ctx context.Context, it Item)
}

// Run evaluates every enabled policy against every repository and, unless dryRun, deletes
// what the plan says. It returns the summary, the plan and the job id.
func (e *Engine) Run(ctx context.Context, dryRun bool) (*Summary, []Item, int64, error) {
	holder := randomID()
	ok, err := e.Store.AcquireLock(ctx, "retention", holder, 2*time.Hour)
	if err != nil {
		return nil, nil, 0, err
	}
	if !ok {
		return nil, nil, 0, ErrBusy
	}
	defer e.Store.ReleaseLock(context.WithoutCancel(ctx), "retention", holder)
	if err := e.Store.FailRunningJobs(ctx, "retention"); err != nil {
		return nil, nil, 0, err
	}
	jobID, err := e.Store.StartJob(ctx, "retention", dryRun)
	if err != nil {
		return nil, nil, 0, err
	}
	sum, items, runErr := e.run(ctx, dryRun)
	if items == nil {
		items = []Item{}
	}
	if err := e.Store.FinishJob(context.WithoutCancel(ctx), jobID, sum, items, runErr); err != nil && runErr == nil {
		runErr = err
	}
	return sum, items, jobID, runErr
}

func (e *Engine) run(ctx context.Context, dryRun bool) (*Summary, []Item, error) {
	sum := &Summary{DryRun: dryRun}
	now := time.Now()
	if e.Now != nil {
		now = e.Now()
	}
	if e.Reconcile != nil {
		if err := e.Reconcile(ctx); err != nil {
			return sum, nil, err
		}
	}
	rawPolicies, err := e.Store.ListRetentionPolicies(ctx)
	if err != nil {
		return sum, nil, err
	}
	var policies []*Policy
	for _, p := range rawPolicies {
		if !p.Enabled {
			continue
		}
		cp, err := Compile(p)
		if err != nil {
			return sum, nil, err
		}
		policies = append(policies, cp)
	}
	rawImm, err := e.Store.ListImmutableRules(ctx)
	if err != nil {
		return sum, nil, err
	}
	immutable, err := CompileImmutable(rawImm)
	if err != nil {
		return sum, nil, err
	}
	repos, err := e.Store.AllRepositories(ctx)
	if err != nil {
		return sum, nil, err
	}

	var all []Item
	for _, repo := range repos {
		var policy *Policy
		for _, p := range policies {
			if p.Matches(repo) {
				policy = p
				break
			}
		}
		if policy == nil {
			continue
		}
		snap, err := e.Store.Snapshot(ctx, repo)
		if err != nil {
			return sum, all, err
		}
		sum.Repositories++
		items, kept := Plan(snap, policy, immutable, now)
		sum.TagsKept += kept
		for i := range items {
			it := &items[i]
			if !dryRun {
				if err := e.apply(ctx, it); err != nil {
					it.Error = err.Error()
					sum.Errors++
					e.Log.Error("retention delete failed", "repo", it.Repository, "action", it.Action, "tag", it.Tag, "digest", it.Digest, "err", err)
					continue
				}
				if e.OnDelete != nil {
					e.OnDelete(ctx, *it)
				}
			}
			if it.Action == ActionDeleteManifest {
				sum.ManifestsDeleted++
				sum.TagsDeleted += len(it.Tags)
			} else {
				sum.TagsDeleted++
			}
		}
		all = append(all, items...)
	}
	e.Log.Info("retention finished", "dry_run", dryRun, "repos", sum.Repositories, "tags_deleted", sum.TagsDeleted,
		"manifests_deleted", sum.ManifestsDeleted, "errors", sum.Errors)
	return sum, all, nil
}

func (e *Engine) apply(ctx context.Context, it *Item) error {
	switch it.Action {
	case ActionDeleteManifest:
		if err := e.Registry.DeleteManifest(ctx, it.Repository, it.Digest); err != nil && !errors.Is(err, registryclient.ErrNotFound) {
			return err
		}
		return e.Store.RecordManifestDelete(ctx, it.Repository, it.Digest)
	case ActionDeleteTag:
		if err := e.Registry.DeleteManifest(ctx, it.Repository, it.Tag); err != nil && !errors.Is(err, registryclient.ErrNotFound) {
			return err
		}
		return e.Store.RecordTagDelete(ctx, it.Repository, it.Tag)
	}
	return nil
}

func randomID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
