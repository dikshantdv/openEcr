package retention

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dikshantdv/openEcr/internal/store"
)

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func dg(n int) string { return fmt.Sprintf("sha256:%064x", n) }

type snapBuilder struct{ snap *store.RepoSnapshot }

func newSnap() *snapBuilder {
	return &snapBuilder{&store.RepoSnapshot{Repository: "apps/api", Manifests: map[string]*store.ManifestInfo{}}}
}

func (b *snapBuilder) manifest(d string, age time.Duration, refs ...store.Ref) *snapBuilder {
	b.snap.Manifests[d] = &store.ManifestInfo{Digest: d, PushedAt: now.Add(-age), RefsParsed: true, Refs: refs}
	return b
}

func (b *snapBuilder) tag(name, d string, age time.Duration) *snapBuilder {
	b.snap.Tags = append(b.snap.Tags, store.Tag{Repository: "apps/api", Tag: name, Digest: d, PushedAt: now.Add(-age)})
	return b
}

func policy(t *testing.T, grace time.Duration, rules ...store.KeepRule) *Policy {
	t.Helper()
	p, err := Compile(store.RetentionPolicy{Name: "t", RepoPattern: "apps/**", Rules: rules, UntaggedGrace: store.Duration(grace)})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func summarize(items []Item) []string {
	var out []string
	for _, it := range items {
		if it.Action == ActionDeleteTag {
			out = append(out, "tag:"+it.Tag)
		} else {
			out = append(out, "manifest:"+it.Digest[len(it.Digest)-2:]+"["+strings.Join(it.Tags, ",")+"]")
		}
	}
	slices.Sort(out)
	return out
}

func TestPlanKeepLastByRegex(t *testing.T) {
	b := newSnap()
	for i := 1; i <= 5; i++ {
		b.manifest(dg(i), time.Duration(10-i)*time.Hour).tag(fmt.Sprintf("v%d", i), dg(i), time.Duration(10-i)*time.Hour)
	}
	b.manifest(dg(10), time.Hour).tag("dev-abc", dg(10), time.Hour)
	b.tag("latest", dg(5), time.Hour) // second tag on v5's manifest
	p := policy(t, 0,
		store.KeepRule{TagRegex: `^v\d+$`, KeepLast: 2},
		store.KeepRule{TagRegex: `^latest$`})
	items, kept := Plan(b.snap, p, nil, now)
	got := summarize(items)
	want := []string{"manifest:01[v1]", "manifest:02[v2]", "manifest:03[v3]", "manifest:0a[dev-abc]"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if kept != 3 { // v4, v5, latest
		t.Fatalf("kept %d", kept)
	}
}

func TestPlanTagOnlyRemovedWhenManifestStays(t *testing.T) {
	b := newSnap().manifest(dg(1), time.Hour).tag("v1", dg(1), time.Hour).tag("tmp", dg(1), time.Hour)
	items, _ := Plan(b.snap, policy(t, 0, store.KeepRule{TagRegex: `^v`}), nil, now)
	if got := summarize(items); !slices.Equal(got, []string{"tag:tmp"}) {
		t.Fatalf("got %v", got)
	}
}

func TestPlanImmutableAndWindows(t *testing.T) {
	pulled := now.Add(-2 * time.Hour)
	b := newSnap().
		manifest(dg(1), 100*24*time.Hour).tag("v1.0.0", dg(1), 100*24*time.Hour). // old but immutable
		manifest(dg(2), 100*24*time.Hour).tag("old-pulled", dg(2), 100*24*time.Hour).
		manifest(dg(3), 100*24*time.Hour).tag("old", dg(3), 100*24*time.Hour).
		manifest(dg(4), 24*time.Hour).tag("new", dg(4), 24*time.Hour)
	b.snap.Tags[1].LastPulledAt = &pulled
	imm, _ := CompileImmutable([]store.ImmutableRule{{RepoPattern: "apps/**", TagRegex: `^v\d+\.\d+\.\d+$`}})
	p := policy(t, 0, store.KeepRule{TagRegex: ".*", PushedWithin: store.Duration(7 * 24 * time.Hour), PulledWithin: store.Duration(24 * time.Hour)})
	items, _ := Plan(b.snap, p, imm, now)
	if got := summarize(items); !slices.Equal(got, []string{"manifest:03[old]"}) {
		t.Fatalf("got %v", got)
	}
}

func TestPlanIndexChildrenFollowIndex(t *testing.T) {
	child := func(d string) store.Ref { return store.Ref{Digest: d, Kind: "manifest"} }
	b := newSnap().
		manifest(dg(1), time.Hour).manifest(dg(2), time.Hour). // platforms of index 3
		manifest(dg(3), time.Hour, child(dg(1)), child(dg(2))).tag("keep", dg(3), time.Hour).
		manifest(dg(4), time.Hour).manifest(dg(5), time.Hour). // platforms of index 6
		manifest(dg(6), time.Hour, child(dg(4)), child(dg(5))).tag("drop", dg(6), time.Hour).
		manifest(dg(7), 30*24*time.Hour) // stand-alone untagged, grace 0 = leave it
	items, _ := Plan(b.snap, policy(t, 0, store.KeepRule{TagRegex: "^keep$"}), nil, now)
	want := []string{"manifest:04[]", "manifest:05[]", "manifest:06[drop]"}
	if got := summarize(items); !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	// With a grace period the old untagged manifest goes too.
	items, _ = Plan(b.snap, policy(t, 7*24*time.Hour, store.KeepRule{TagRegex: "^keep$"}), nil, now)
	want = append(want, "manifest:07[]")
	slices.Sort(want)
	if got := summarize(items); !slices.Equal(got, want) {
		t.Fatalf("with grace: got %v want %v", got, want)
	}
}

func TestPlanSignaturesFollowImage(t *testing.T) {
	hex2 := dg(2)[len("sha256:"):]
	b := newSnap().
		manifest(dg(1), time.Hour).tag("keep", dg(1), time.Hour).
		manifest(dg(2), time.Hour).tag("drop", dg(2), time.Hour).
		manifest(dg(3), time.Hour).tag("sha256-"+dg(1)[len("sha256:"):]+".sig", dg(3), time.Hour). // cosign tag sig of keep
		manifest(dg(4), time.Hour).tag("sha256-"+hex2+".sig", dg(4), time.Hour).                   // cosign tag sig of drop
		manifest(dg(5), time.Hour, store.Ref{Digest: dg(1), Kind: "subject"}).                     // OCI referrer of keep
		manifest(dg(6), time.Hour, store.Ref{Digest: dg(2), Kind: "subject"})                      // OCI referrer of drop
	items, kept := Plan(b.snap, policy(t, 0, store.KeepRule{TagRegex: "^keep$"}), nil, now)
	want := []string{"manifest:02[drop]", "manifest:04[sha256-" + hex2 + ".sig]", "manifest:06[]"}
	if got := summarize(items); !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if kept != 2 {
		t.Fatalf("kept %d", kept)
	}
}

func TestCompileRejectsEmptyAndBadRegex(t *testing.T) {
	if _, err := Compile(store.RetentionPolicy{Name: "x", RepoPattern: "**"}); err == nil {
		t.Error("policy without rules accepted")
	}
	if _, err := Compile(store.RetentionPolicy{Name: "x", RepoPattern: "**", Rules: []store.KeepRule{{TagRegex: "("}}}); err == nil {
		t.Error("bad regex accepted")
	}
}
