// Package gc deletes unreferenced blobs while the registry keeps serving pushes and pulls.
//
// The run:
//  1. mark: walk storage and collect every manifest and everything it references;
//  2. pick candidates: blobs not marked and older than the safety window;
//  3. record them as "deleting": from now on the gateway answers "blob unknown" for them,
//     so clients upload them again instead of relying on them, and an upload rescues a blob;
//  4. wait a grace period, then mark again, so manifests pushed while step 3 happened are seen;
//  5. sweep each candidate still not referenced: claim it ("sweeping"), remove its repository
//     links, delete its data, forget it.
package gc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"time"

	"github.com/distribution/distribution/v3"
	_ "github.com/distribution/distribution/v3/manifest/manifestlist"
	_ "github.com/distribution/distribution/v3/manifest/ocischema"
	_ "github.com/distribution/distribution/v3/manifest/schema2"
	regstorage "github.com/distribution/distribution/v3/registry/storage"
	"github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"

	"github.com/dikshantdv/openEcr/internal/manifest"
	"github.com/dikshantdv/openEcr/internal/store"
)

var ErrBusy = errors.New("another garbage collection is running")

type Collector struct {
	Store        *store.Store
	Driver       driver.StorageDriver
	Log          *slog.Logger
	SafetyWindow time.Duration // blobs written more recently than this are never collected
	Grace        time.Duration // pause between marking candidates and the second mark
	// Params, when set, overrides SafetyWindow and Grace at the start of each run.
	Params func() (safetyWindow, grace time.Duration)
	Now    func() time.Time
}

type Result struct {
	DryRun         bool  `json:"dry_run"`
	Repositories   int   `json:"repositories"`
	Manifests      int   `json:"manifests"`
	LiveBlobs      int   `json:"live_blobs"`
	Candidates     int   `json:"candidates"`
	Rescued        int   `json:"rescued"`
	Deleted        int   `json:"deleted"`
	FreedBytes     int64 `json:"freed_bytes"`
	TooYoung       int   `json:"too_young"`
	CandidateBytes int64 `json:"candidate_bytes"`
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Collector) namespace(ctx context.Context) (distribution.Namespace, error) {
	return regstorage.NewRegistry(ctx, c.Driver, regstorage.EnableDelete)
}

// Run performs one collection and records it as a job.
func (c *Collector) Run(ctx context.Context, dryRun bool) (*Result, int64, error) {
	holder := randomID()
	ok, err := c.Store.AcquireLock(ctx, "gc", holder, 6*time.Hour)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return nil, 0, ErrBusy
	}
	defer c.Store.ReleaseLock(context.WithoutCancel(ctx), "gc", holder)
	if err := c.Store.FailRunningJobs(ctx, "gc"); err != nil {
		return nil, 0, err
	}
	jobID, err := c.Store.StartJob(ctx, "gc", dryRun)
	if err != nil {
		return nil, 0, err
	}
	res, runErr := c.run(ctx, jobID, dryRun)
	if runErr != nil {
		// Anything still marked must become visible again.
		c.Store.ClearCandidates(context.WithoutCancel(ctx))
	}
	if err := c.Store.FinishJob(context.WithoutCancel(ctx), jobID, res, []string{}, runErr); err != nil && runErr == nil {
		runErr = err
	}
	return res, jobID, runErr
}

func (c *Collector) run(ctx context.Context, jobID int64, dryRun bool) (*Result, error) {
	res := &Result{DryRun: dryRun}
	if err := c.Store.ClearCandidates(ctx); err != nil { // left over from a crashed run
		return res, err
	}
	ns, err := c.namespace(ctx)
	if err != nil {
		return res, err
	}

	m1, err := c.mark(ctx, ns)
	if err != nil {
		return res, fmt.Errorf("mark: %w", err)
	}
	res.Repositories, res.Manifests, res.LiveBlobs = len(m1.repos), m1.manifests, len(m1.live)

	var cands []store.Candidate
	safety, grace := c.SafetyWindow, c.Grace
	if c.Params != nil {
		safety, grace = c.Params()
	}
	cutoff := c.now().Add(-safety)
	err = ns.Blobs().Enumerate(ctx, func(d digest.Digest) error {
		if _, live := m1.live[d]; live {
			return nil
		}
		fi, err := c.Driver.Stat(ctx, blobDataPath(d))
		if err != nil {
			if errors.As(err, new(driver.PathNotFoundError)) {
				return nil
			}
			return err
		}
		if fi.ModTime().After(cutoff) {
			res.TooYoung++
			return nil
		}
		cands = append(cands, store.Candidate{Digest: d.String(), Size: fi.Size()})
		res.CandidateBytes += fi.Size()
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("enumerate blobs: %w", err)
	}
	res.Candidates = len(cands)
	c.Log.Info("gc marked", "job", jobID, "repos", res.Repositories, "manifests", res.Manifests,
		"live", res.LiveBlobs, "candidates", res.Candidates, "too_young", res.TooYoung, "dry_run", dryRun)
	if dryRun || len(cands) == 0 {
		return res, nil
	}

	if err := c.Store.MarkCandidates(ctx, jobID, cands); err != nil {
		return res, err
	}
	if grace > 0 {
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(grace):
		}
	}

	m2, err := c.mark(ctx, ns)
	if err != nil {
		return res, fmt.Errorf("second mark: %w", err)
	}
	vacuum := regstorage.NewVacuum(ctx, c.Driver)
	for _, cand := range cands {
		d := digest.Digest(cand.Digest)
		if _, live := m2.live[d]; live {
			c.Store.UnmarkCandidate(ctx, cand.Digest)
			res.Rescued++
			continue
		}
		claimed, err := c.Store.BeginSweep(ctx, cand.Digest)
		if err != nil {
			return res, err
		}
		if !claimed { // re-uploaded since marking
			res.Rescued++
			continue
		}
		// Links first, data second: while the row says "sweeping" no upload of this digest can
		// finish, so a fresh link can't be removed by mistake.
		for _, repo := range m2.layerLinks[d] {
			if err := vacuum.RemoveLayer(repo, d); err != nil && !errors.As(err, new(driver.PathNotFoundError)) {
				return res, fmt.Errorf("remove layer link %s in %s: %w", d, repo, err)
			}
		}
		if err := vacuum.RemoveBlob(cand.Digest); err != nil && !errors.As(err, new(driver.PathNotFoundError)) {
			return res, fmt.Errorf("remove blob %s: %w", d, err)
		}
		if err := c.Store.FinishSweep(ctx, cand.Digest); err != nil {
			return res, err
		}
		res.Deleted++
		res.FreedBytes += cand.Size
	}
	c.Log.Info("gc swept", "job", jobID, "deleted", res.Deleted, "rescued", res.Rescued, "freed_bytes", res.FreedBytes)
	return res, nil
}

type markResult struct {
	live       map[digest.Digest]struct{}
	repos      []string
	manifests  int
	layerLinks map[digest.Digest][]string // blob -> repositories linking it
}

// mark walks every repository: each manifest revision is live, and so is everything it references.
// Any error aborts: a partial mark could make live blobs look unreferenced.
func (c *Collector) mark(ctx context.Context, ns distribution.Namespace) (*markResult, error) {
	res := &markResult{live: map[digest.Digest]struct{}{}, layerLinks: map[digest.Digest][]string{}}
	enum, ok := ns.(distribution.RepositoryEnumerator)
	if !ok {
		return nil, errors.New("storage does not support repository enumeration")
	}
	err := enum.Enumerate(ctx, func(name string) error {
		res.repos = append(res.repos, name)
		repo, ms, err := c.repo(ctx, ns, name)
		if err != nil {
			return err
		}
		var digests []digest.Digest
		err = ms.(distribution.ManifestEnumerator).Enumerate(ctx, func(d digest.Digest) error {
			digests = append(digests, d)
			return nil
		})
		if err != nil && !errors.As(err, new(driver.PathNotFoundError)) {
			return fmt.Errorf("%s: enumerate manifests: %w", name, err)
		}
		for _, d := range digests {
			res.manifests++
			if err := c.markManifest(ctx, ms, d, res.live); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		err = repo.Blobs(ctx).(distribution.ManifestEnumerator).Enumerate(ctx, func(d digest.Digest) error {
			res.layerLinks[d] = append(res.layerLinks[d], name)
			return nil
		})
		if err != nil && !errors.As(err, new(driver.PathNotFoundError)) {
			return fmt.Errorf("%s: enumerate layer links: %w", name, err)
		}
		return nil
	})
	if err != nil && !errors.As(err, new(driver.PathNotFoundError)) { // empty registry has no repositories dir
		return nil, err
	}
	return res, nil
}

func (c *Collector) repo(ctx context.Context, ns distribution.Namespace, name string) (distribution.Repository, distribution.ManifestService, error) {
	named, err := reference.WithName(name)
	if err != nil {
		return nil, nil, fmt.Errorf("repository name %q: %w", name, err)
	}
	repo, err := ns.Repository(ctx, named)
	if err != nil {
		return nil, nil, err
	}
	ms, err := repo.Manifests(ctx)
	if err != nil {
		return nil, nil, err
	}
	return repo, ms, nil
}

func (c *Collector) markManifest(ctx context.Context, ms distribution.ManifestService, d digest.Digest, live map[digest.Digest]struct{}) error {
	if _, seen := live[d]; seen {
		return nil
	}
	live[d] = struct{}{}
	m, err := ms.Get(ctx, d)
	if err != nil {
		return fmt.Errorf("read manifest %s: %w", d, err)
	}
	for _, ref := range m.References() {
		if _, seen := live[ref.Digest]; seen {
			continue
		}
		if manifest.IsManifest(ref.MediaType) {
			if exists, _ := ms.Exists(ctx, ref.Digest); exists {
				if err := c.markManifest(ctx, ms, ref.Digest, live); err != nil {
					return err
				}
				continue
			}
		}
		live[ref.Digest] = struct{}{}
	}
	return nil
}

// blobDataPath mirrors Distribution's storage layout for a blob's data file.
func blobDataPath(d digest.Digest) string {
	hex := d.Encoded()
	return path.Join("/docker/registry/v2/blobs", d.Algorithm().String(), hex[:2], hex, "data")
}

func randomID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
