package events

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/dikshantdv/openEcr/internal/manifest"
	"github.com/dikshantdv/openEcr/internal/store"
)

type fakeFetcher struct {
	body  string
	err   error
	calls int
}

func (f *fakeFetcher) FetchManifest(context.Context, string, string) (string, []byte, error) {
	f.calls++
	return manifest.DockerV2, []byte(f.body), f.err
}

const cfgDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
const layerDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

func newHandler(t *testing.T, f Fetcher) *Handler {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ev.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Handler{Store: st, Fetcher: f, Token: "tok", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func pushEvent(id, tag string) Event {
	var ev Event
	ev.ID, ev.Action, ev.Timestamp = id, "push", time.Unix(1_700_000_000, 0)
	ev.Target.MediaType = manifest.DockerV2
	ev.Target.Repository = "apps/api"
	ev.Target.Digest = "sha256:aaaa"
	ev.Target.Size = 500
	ev.Target.Tag = tag
	return ev
}

func TestPushPullDelete(t *testing.T) {
	ctx := context.Background()
	f := &fakeFetcher{body: `{"schemaVersion":2,"config":{"digest":"` + cfgDigest + `","size":10},
		"layers":[{"digest":"` + layerDigest + `","size":1000}]}`}
	h := newHandler(t, f)

	if err := h.Process(ctx, pushEvent("e1", "v1")); err != nil {
		t.Fatal(err)
	}
	// Replayed event is ignored; a second tag on the same digest does not refetch.
	if err := h.Process(ctx, pushEvent("e1", "v1")); err != nil {
		t.Fatal(err)
	}
	if err := h.Process(ctx, pushEvent("e2", "latest")); err != nil {
		t.Fatal(err)
	}
	if f.calls != 1 {
		t.Fatalf("fetch calls = %d, want 1", f.calls)
	}
	tags, _ := h.Store.ListTags(ctx, "apps/api")
	if len(tags) != 2 || tags[0].Size != 1510 {
		t.Fatalf("tags after push: %+v", tags)
	}

	pull := pushEvent("e3", "v1")
	pull.Action = "pull"
	if err := h.Process(ctx, pull); err != nil {
		t.Fatal(err)
	}

	del := pushEvent("e4", "")
	del.Action = "delete"
	del.Target.MediaType = ""
	if err := h.Process(ctx, del); err != nil {
		t.Fatal(err)
	}
	if tags, _ := h.Store.ListTags(ctx, "apps/api"); len(tags) != 0 {
		t.Fatalf("tags after delete: %+v", tags)
	}
}

func TestUnparseableManifestIsKept(t *testing.T) {
	ctx := context.Background()
	h := newHandler(t, &fakeFetcher{body: `{"schemaVersion":2}`}) // image manifest without config
	if err := h.Process(ctx, pushEvent("e1", "v1")); err != nil {
		t.Fatal(err)
	}
	if ok, _ := h.Store.HasManifest(ctx, "apps/api", "sha256:aaaa"); !ok {
		t.Fatal("manifest should be recorded even when unparseable")
	}
}

func TestGoneManifestSkipped(t *testing.T) {
	ctx := context.Background()
	h := newHandler(t, &fakeFetcher{err: ErrManifestNotFound})
	if err := h.Process(ctx, pushEvent("e1", "v1")); err != nil {
		t.Fatal(err)
	}
	if seen, _ := h.Store.EventSeen(ctx, "e1"); !seen {
		t.Fatal("event should be marked so it is not retried forever")
	}
}
