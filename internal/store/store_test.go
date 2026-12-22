package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRobots(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	perms := []Permission{{RepoPattern: "apps/**", Actions: []string{"pull", "push"}}}
	if _, err := st.CreateRobot(ctx, "ci", "", []byte("hash"), perms); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRobot(ctx, "ci", "", []byte("hash"), perms); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate create: got %v", err)
	}
	r, hash, err := st.RobotByName(ctx, "ci")
	if err != nil || string(hash) != "hash" || len(r.Permissions) != 1 || r.Permissions[0].Actions[1] != "push" {
		t.Fatalf("RobotByName: %+v %v", r, err)
	}
	list, err := st.ListRobots(ctx)
	if err != nil || len(list) != 1 || len(list[0].Permissions) != 1 {
		t.Fatalf("ListRobots: %+v %v", list, err)
	}
	if err := st.DeleteRobot(ctx, "ci"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RobotByName(ctx, "ci"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestManifestLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	t0 := time.Unix(1_700_000_000, 0)
	m := Manifest{Repository: "apps/api", Digest: "sha256:aaa", MediaType: "x", Size: 10, RefsParsed: true,
		Refs: []Ref{{Digest: "sha256:cfg", Kind: "config", Size: 100}, {Digest: "sha256:l1", Kind: "layer", Size: 1000}}}
	if err := st.RecordManifestPush(ctx, m, "v1", t0); err != nil {
		t.Fatal(err)
	}
	// Same digest pushed again under a second tag keeps the first push time on the manifest.
	if err := st.RecordManifestPush(ctx, Manifest{Repository: "apps/api", Digest: "sha256:aaa"}, "latest", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	tags, err := st.ListTags(ctx, "apps/api")
	if err != nil || len(tags) != 2 {
		t.Fatalf("ListTags: %+v %v", tags, err)
	}
	if tags[0].Tag != "latest" || tags[0].Size != 1110 {
		t.Fatalf("want latest first with size 1110, got %+v", tags[0])
	}

	if err := st.RecordPull(ctx, "apps/api", "sha256:aaa", "v1", t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	tags, _ = st.ListTags(ctx, "apps/api")
	for _, tg := range tags {
		if tg.Tag == "v1" && (tg.LastPulledAt == nil || !tg.LastPulledAt.Equal(t0.Add(2*time.Hour))) {
			t.Fatalf("pull not recorded: %+v", tg)
		}
	}

	// Moving a tag to a new digest resets its times.
	if err := st.RecordManifestPush(ctx, Manifest{Repository: "apps/api", Digest: "sha256:bbb", RefsParsed: true}, "v1", t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	tags, _ = st.ListTags(ctx, "apps/api")
	for _, tg := range tags {
		if tg.Tag == "v1" && (tg.Digest != "sha256:bbb" || tg.LastPulledAt != nil) {
			t.Fatalf("tag move not applied: %+v", tg)
		}
	}

	// Deleting a manifest removes the tags pointing at it.
	if err := st.RecordManifestDelete(ctx, "apps/api", "sha256:aaa"); err != nil {
		t.Fatal(err)
	}
	tags, _ = st.ListTags(ctx, "apps/api")
	if len(tags) != 1 || tags[0].Tag != "v1" {
		t.Fatalf("after delete: %+v", tags)
	}
	if ok, _ := st.HasManifest(ctx, "apps/api", "sha256:aaa"); ok {
		t.Fatal("manifest still present")
	}
}

func TestEventsDedup(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	e := EventRecord{ID: "e1", At: time.Now(), Action: "push", Repository: "r"}
	if err := st.MarkEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	if seen, _ := st.EventSeen(ctx, "e1"); !seen {
		t.Fatal("event not seen")
	}
}
