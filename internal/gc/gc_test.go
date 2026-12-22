package gc

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/distribution/distribution/v3"
	"github.com/distribution/distribution/v3/manifest/ocischema"
	regstorage "github.com/distribution/distribution/v3/registry/storage"
	"github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/filesystem"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/dikshantdv/openEcr/internal/store"
)

type fixture struct {
	drv     driver.StorageDriver
	st      *store.Store
	repo    distribution.Repository
	live    []digest.Digest // config + layer of the tagged image
	orphan  digest.Digest   // uploaded but referenced by nothing
	orphan2 digest.Digest
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	f := &fixture{drv: filesystem.New(filesystem.DriverParameters{RootDirectory: dir, MaxThreads: 50})}
	ns, err := regstorage.NewRegistry(ctx, f.drv, regstorage.EnableDelete)
	if err != nil {
		t.Fatal(err)
	}
	named, _ := reference.WithName("apps/api")
	if f.repo, err = ns.Repository(ctx, named); err != nil {
		t.Fatal(err)
	}
	put := func(mt, content string) v1.Descriptor {
		d, err := f.repo.Blobs(ctx).Put(ctx, mt, []byte(content))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	cfg := put(v1.MediaTypeImageConfig, `{"architecture":"amd64","os":"linux"}`)
	layer := put(v1.MediaTypeImageLayerGzip, "layer-one")
	f.orphan = put(v1.MediaTypeImageLayerGzip, "orphan-layer").Digest
	f.orphan2 = put(v1.MediaTypeImageLayerGzip, "another-orphan").Digest
	f.live = []digest.Digest{cfg.Digest, layer.Digest}

	m, err := ocischema.FromStruct(ocischema.Manifest{Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: v1.MediaTypeImageManifest, Config: cfg, Layers: []v1.Descriptor{layer}})
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := f.repo.Manifests(ctx)
	md, err := ms.Put(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	f.live = append(f.live, md)
	if err := f.repo.Tags(ctx).Tag(ctx, "v1", v1.Descriptor{Digest: md, MediaType: v1.MediaTypeImageManifest}); err != nil {
		t.Fatal(err)
	}

	if f.st, err = store.Open(ctx, filepath.Join(dir, "gw.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.st.Close() })
	return f
}

func (f *fixture) collector(grace time.Duration, now time.Time) *Collector {
	return &Collector{Store: f.st, Driver: f.drv, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		SafetyWindow: 2 * time.Hour, Grace: grace, Now: func() time.Time { return now }}
}

func (f *fixture) exists(t *testing.T, d digest.Digest) bool {
	_, err := f.drv.Stat(context.Background(), blobDataPath(d))
	return err == nil
}

func TestGCDeletesOnlyUnreferencedOldBlobs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Just written: everything is inside the safety window.
	res, _, err := f.collector(0, time.Now()).Run(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || res.TooYoung != 2 {
		t.Fatalf("young run: %+v", res)
	}

	later := time.Now().Add(3 * time.Hour)
	res, _, err = f.collector(0, later).Run(ctx, true)
	if err != nil || res.Candidates != 2 || res.Deleted != 0 {
		t.Fatalf("dry run: %+v %v", res, err)
	}
	if !f.exists(t, f.orphan) {
		t.Fatal("dry run deleted data")
	}

	res, _, err = f.collector(0, later).Run(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 2 || res.LiveBlobs != 3 || res.Manifests != 1 {
		t.Fatalf("real run: %+v", res)
	}
	for _, d := range f.live {
		if !f.exists(t, d) {
			t.Fatalf("live blob %s deleted", d)
		}
	}
	if f.exists(t, f.orphan) || f.exists(t, f.orphan2) {
		t.Fatal("orphans survived")
	}
	// The repository link is gone too, so Distribution reports the blob unknown.
	if _, err := f.repo.Blobs(ctx).Stat(ctx, f.orphan); err == nil {
		t.Fatal("layer link survived")
	}
	if left, _ := f.st.CandidateDigests(ctx); len(left) != 0 {
		t.Fatalf("candidates left: %v", left)
	}
}

func TestGCRescuesReuploadDuringGrace(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := f.collector(400*time.Millisecond, time.Now().Add(3*time.Hour))

	done := make(chan struct{})
	go func() {
		defer close(done)
		// Wait for the mark, then do what the gateway does when a client re-uploads the blob.
		for i := 0; i < 100; i++ {
			if s, _ := f.st.CandidateStatus(ctx, f.orphan.String()); s == "deleting" {
				if ok, err := f.st.UnmarkCandidate(ctx, f.orphan.String()); !ok || err != nil {
					t.Errorf("unmark: %v %v", ok, err)
				}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("candidate never marked")
	}()
	res, _, err := c.Run(ctx, false)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if res.Rescued != 1 || res.Deleted != 1 {
		t.Fatalf("result: %+v", res)
	}
	if !f.exists(t, f.orphan) || f.exists(t, f.orphan2) {
		t.Fatal("wrong blob deleted")
	}
}

func TestGCLock(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if ok, _ := f.st.AcquireLock(ctx, "gc", "someone-else", time.Hour); !ok {
		t.Fatal("lock")
	}
	if _, _, err := f.collector(0, time.Now()).Run(ctx, false); err != ErrBusy {
		t.Fatalf("want ErrBusy, got %v", err)
	}
}
