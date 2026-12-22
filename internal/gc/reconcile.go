package gc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/distribution/distribution/v3"
	"github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/opencontainers/go-digest"

	"github.com/dikshantdv/openEcr/internal/manifest"
	"github.com/dikshantdv/openEcr/internal/store"
)

type ReconcileResult struct {
	Repositories int `json:"repositories"`
	Added        int `json:"added"`
	Removed      int `json:"removed"`
	Dropped      int `json:"dropped_repositories"`
}

// Reconcile rebuilds the metadata database from storage, which is the source of truth.
// It repairs drift from lost notifications (for example a registry restart with events queued).
func (c *Collector) Reconcile(ctx context.Context) (*ReconcileResult, error) {
	ns, err := c.namespace(ctx)
	if err != nil {
		return nil, err
	}
	res := &ReconcileResult{}
	seen := map[string]bool{}
	now := c.now()
	err = ns.(distribution.RepositoryEnumerator).Enumerate(ctx, func(name string) error {
		seen[name] = true
		res.Repositories++
		added, removed, err := c.reconcileRepo(ctx, ns, name, now)
		res.Added += added
		res.Removed += removed
		return err
	})
	if err != nil && !errors.As(err, new(driver.PathNotFoundError)) {
		return res, err
	}
	known, err := c.Store.AllRepositories(ctx)
	if err != nil {
		return res, err
	}
	for _, r := range known {
		if !seen[r] {
			if err := c.Store.DropRepository(ctx, r); err != nil {
				return res, err
			}
			res.Dropped++
		}
	}
	return res, nil
}

func (c *Collector) reconcileRepo(ctx context.Context, ns distribution.Namespace, name string, now time.Time) (int, int, error) {
	repo, ms, err := c.repo(ctx, ns, name)
	if err != nil {
		return 0, 0, err
	}
	var manifests []store.StoredManifest
	err = ms.(distribution.ManifestEnumerator).Enumerate(ctx, func(d digest.Digest) error {
		m, err := ms.Get(ctx, d)
		if err != nil {
			return fmt.Errorf("%s@%s: %w", name, d, err)
		}
		mt, payload, err := m.Payload()
		if err != nil {
			return err
		}
		sm := store.StoredManifest{Digest: d.String(), MediaType: mt, Size: int64(len(payload))}
		refs, err := manifest.Parse(mt, payload)
		if err != nil {
			c.Log.Warn("reconcile: unparseable manifest", "repo", name, "digest", d, "err", err)
		}
		for _, r := range refs {
			sm.Refs = append(sm.Refs, store.Ref{Digest: r.Digest, MediaType: r.MediaType, Kind: r.Kind, Size: r.Size})
		}
		manifests = append(manifests, sm)
		return nil
	})
	if err != nil && !errors.As(err, new(driver.PathNotFoundError)) {
		return 0, 0, err
	}

	tags := map[string]string{}
	ts := repo.Tags(ctx)
	all, err := ts.All(ctx)
	if err != nil && !errors.As(err, new(distribution.ErrRepositoryUnknown)) && !errors.As(err, new(driver.PathNotFoundError)) {
		return 0, 0, fmt.Errorf("%s: tags: %w", name, err)
	}
	for _, t := range all {
		desc, err := ts.Get(ctx, t)
		if err != nil {
			continue // tag pointing at a deleted manifest
		}
		tags[t] = desc.Digest.String()
	}
	return c.Store.ReplaceRepoState(ctx, name, manifests, tags, now)
}
