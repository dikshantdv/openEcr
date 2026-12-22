// Package retention decides which tags and manifests to delete under the configured
// policies (ECR-style lifecycle rules with regex tag matching) and applies the plan.
package retention

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/store"
)

const (
	ActionDeleteTag      = "delete_tag"
	ActionDeleteManifest = "delete_manifest"
)

// Item is one planned deletion.
type Item struct {
	Repository string   `json:"repository"`
	Action     string   `json:"action"`
	Tag        string   `json:"tag,omitempty"`
	Digest     string   `json:"digest"`
	Tags       []string `json:"tags,omitempty"` // tags removed with a manifest
	Reason     string   `json:"reason"`
	Error      string   `json:"error,omitempty"`
}

// cosign's tag-based attachments: sha256-<hex>.sig / .att / .sbom
var attachmentTagRe = regexp.MustCompile(`^sha256-([a-f0-9]{64})\.(sig|att|sbom)$`)

type compiledRule struct {
	store.KeepRule
	re *regexp.Regexp
}

type Policy struct {
	store.RetentionPolicy
	rules []compiledRule
}

func Compile(p store.RetentionPolicy) (*Policy, error) {
	if err := auth.ValidatePattern(p.RepoPattern); err != nil {
		return nil, err
	}
	if len(p.Rules) == 0 {
		return nil, fmt.Errorf("policy %q has no keep rules (it would delete every tag)", p.Name)
	}
	cp := &Policy{RetentionPolicy: p}
	for i, r := range p.Rules {
		re, err := regexp.Compile(r.TagRegex)
		if err != nil {
			return nil, fmt.Errorf("policy %q rule %d: %w", p.Name, i+1, err)
		}
		if r.KeepLast < 0 {
			return nil, fmt.Errorf("policy %q rule %d: keep_last must be >= 0", p.Name, i+1)
		}
		cp.rules = append(cp.rules, compiledRule{KeepRule: r, re: re})
	}
	return cp, nil
}

func (p *Policy) Matches(repo string) bool { return auth.MatchRepo(p.RepoPattern, repo) }

// Immutable is a compiled immutability rule.
type Immutable struct {
	RepoPattern string
	re          *regexp.Regexp
}

func CompileImmutable(rules []store.ImmutableRule) ([]Immutable, error) {
	var out []Immutable
	for _, r := range rules {
		re, err := regexp.Compile(r.TagRegex)
		if err != nil {
			return nil, fmt.Errorf("immutable rule %d: %w", r.ID, err)
		}
		out = append(out, Immutable{RepoPattern: r.RepoPattern, re: re})
	}
	return out, nil
}

// IsImmutable reports whether a tag in repo is protected.
func IsImmutable(rules []Immutable, repo, tag string) bool {
	for _, r := range rules {
		if auth.MatchRepo(r.RepoPattern, repo) && r.re.MatchString(tag) {
			return true
		}
	}
	return false
}

// Plan works out what to delete in one repository. It is pure: same input, same plan.
//
//   - A tag is kept when an immutable rule protects it or any keep rule keeps it.
//   - A manifest stays when a kept tag points at it, when a remaining index lists it,
//     when it is a referrer (signature, SBOM) of a remaining manifest, or when it was
//     already untagged and is younger than the policy's untagged grace (grace 0 = never
//     touch pre-existing untagged manifests).
//   - Tag-based cosign attachments (sha256-<hex>.sig) follow the image they belong to.
//   - Manifests that don't stay are deleted with all their tags; other tags that aren't
//     kept are removed one by one.
func Plan(snap *store.RepoSnapshot, p *Policy, immutable []Immutable, now time.Time) (items []Item, keptTags int) {
	repo := snap.Repository
	keep := map[string]bool{}
	var normal []store.Tag
	var attachments []store.Tag
	for _, t := range snap.Tags {
		if attachmentTagRe.MatchString(t.Tag) {
			attachments = append(attachments, t)
			continue
		}
		normal = append(normal, t)
		if IsImmutable(immutable, repo, t.Tag) {
			keep[t.Tag] = true
		}
	}

	for _, r := range p.rules {
		var matching []store.Tag
		for _, t := range normal {
			if r.re.MatchString(t.Tag) {
				matching = append(matching, t)
			}
		}
		sort.SliceStable(matching, func(i, j int) bool {
			if !matching[i].PushedAt.Equal(matching[j].PushedAt) {
				return matching[i].PushedAt.After(matching[j].PushedAt)
			}
			return matching[i].Tag > matching[j].Tag
		})
		noConditions := r.KeepLast == 0 && r.PushedWithin == 0 && r.PulledWithin == 0
		for i, t := range matching {
			switch {
			case noConditions,
				r.KeepLast > 0 && i < r.KeepLast,
				r.PushedWithin > 0 && now.Sub(t.PushedAt) <= time.Duration(r.PushedWithin),
				r.PulledWithin > 0 && t.LastPulledAt != nil && now.Sub(*t.LastPulledAt) <= time.Duration(r.PulledWithin):
				keep[t.Tag] = true
			}
		}
	}

	tagsOf := map[string][]string{} // digest -> all tags
	for _, t := range snap.Tags {
		tagsOf[t.Digest] = append(tagsOf[t.Digest], t.Tag)
	}

	remaining := map[string]bool{}
	for _, t := range normal {
		if keep[t.Tag] {
			remaining[t.Digest] = true
		}
	}
	// Manifests listed by an index live and die with that index, so they are not
	// treated as stand-alone untagged manifests.
	child := map[string]bool{}
	for _, m := range snap.Manifests {
		for _, r := range m.Refs {
			if r.Kind == "manifest" {
				child[r.Digest] = true
			}
		}
	}
	grace := time.Duration(p.UntaggedGrace)
	for d, m := range snap.Manifests {
		if len(tagsOf[d]) == 0 && !child[d] && !isReferrer(m) && (grace == 0 || now.Sub(m.PushedAt) <= grace) {
			remaining[d] = true
		}
	}

	// Grow the remaining set until nothing changes: index children, referrers, attachments.
	for changed := true; changed; {
		changed = false
		add := func(d string) {
			if _, exists := snap.Manifests[d]; exists && !remaining[d] {
				remaining[d] = true
				changed = true
			}
		}
		for d := range remaining {
			if m := snap.Manifests[d]; m != nil {
				for _, r := range m.Refs {
					if r.Kind == "manifest" {
						add(r.Digest)
					}
				}
			}
		}
		for d, m := range snap.Manifests {
			if remaining[d] {
				continue
			}
			for _, r := range m.Refs {
				if r.Kind == "subject" && remaining[r.Digest] {
					add(d) // signatures and SBOMs follow their image
				}
			}
		}
		for _, t := range attachments {
			target := "sha256:" + attachmentTagRe.FindStringSubmatch(t.Tag)[1]
			if remaining[target] && !keep[t.Tag] {
				keep[t.Tag] = true
				add(t.Digest)
				changed = true
			}
		}
	}

	for _, t := range snap.Tags {
		if keep[t.Tag] {
			keptTags++
		}
	}

	var digests []string
	for d := range snap.Manifests {
		digests = append(digests, d)
	}
	sort.Strings(digests)
	for _, d := range digests {
		if remaining[d] {
			continue
		}
		m := snap.Manifests[d]
		reason := "no kept tags point at it"
		switch {
		case len(tagsOf[d]) == 0 && isReferrer(m):
			reason = "attached to a deleted image"
		case len(tagsOf[d]) == 0 && child[d]:
			reason = "platform image of a deleted index"
		case len(tagsOf[d]) == 0:
			reason = fmt.Sprintf("untagged for longer than %s", p.UntaggedGrace)
		}
		tags := append([]string(nil), tagsOf[d]...)
		sort.Strings(tags)
		items = append(items, Item{Repository: repo, Action: ActionDeleteManifest, Digest: d, Tags: tags, Reason: reason})
	}
	var tagItems []Item
	for _, t := range snap.Tags {
		if keep[t.Tag] || !remaining[t.Digest] {
			continue // kept, or removed with its manifest above
		}
		why := "matched no keep rule"
		if attachmentTagRe.MatchString(t.Tag) {
			why = "attachment of a deleted image"
		}
		tagItems = append(tagItems, Item{Repository: repo, Action: ActionDeleteTag, Tag: t.Tag, Digest: t.Digest, Reason: why})
	}
	sort.Slice(tagItems, func(i, j int) bool { return strings.Compare(tagItems[i].Tag, tagItems[j].Tag) < 0 })
	return append(items, tagItems...), keptTags
}

func isReferrer(m *store.ManifestInfo) bool {
	for _, r := range m.Refs {
		if r.Kind == "subject" {
			return true
		}
	}
	return false
}
