package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/cosign"
	"github.com/dikshantdv/openEcr/internal/manifest"
	"github.com/dikshantdv/openEcr/internal/metrics"
	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/retention"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

type request struct {
	w      http.ResponseWriter
	r      *http.Request
	rt     route
	claims *auth.Claims
	proj   *store.Project // nil for pulls from a project that doesn't exist
	actor  string
}

func isDigest(ref string) bool { return strings.Contains(ref, ":") }

// ---- blobs: the GC guard ----

// serveBlob hides blobs that garbage collection is about to delete and rescues the ones
// clients upload again.
func (g *Gateway) serveBlob(q *request) {
	ctx, r := q.r.Context(), q.r
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !strings.HasPrefix(q.rt.rest, "uploads") {
			status, err := g.Store.CandidateStatus(ctx, q.rt.rest)
			if err != nil {
				g.internalError(q.w, "gc status", err)
				return
			}
			if status != "" {
				metrics.Denials.WithLabelValues("gc_hidden").Inc()
				writeError(q.w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
				return
			}
		}
	case http.MethodPost, http.MethodPut:
		qs := r.URL.Query()
		// Cross-repository mount: needs pull on the source repo, and never from a blob being collected.
		if mount, from := qs.Get("mount"), qs.Get("from"); mount != "" && from != "" {
			status, err := g.Store.CandidateStatus(ctx, mount)
			if err != nil {
				g.internalError(q.w, "gc status", err)
				return
			}
			if status != "" || !q.claims.Allows("repository", from, "pull") {
				r = r.Clone(ctx)
				qs.Del("mount")
				qs.Del("from")
				r.URL.RawQuery = qs.Encode()
			}
		}
		// Completing an upload (monolithic POST or final PUT) rescues a blob marked for deletion.
		if d := qs.Get("digest"); d != "" {
			ok, err := g.Store.UnmarkCandidate(ctx, d)
			if err != nil {
				g.internalError(q.w, "gc rescue", err)
				return
			}
			if !ok {
				q.w.Header().Set("Retry-After", "5")
				writeError(q.w, http.StatusServiceUnavailable, "UNAVAILABLE", "blob is being garbage collected; retry shortly")
				return
			}
		}
	}
	g.main.ServeHTTP(q.w, r)
}

// ---- manifests ----

func (g *Gateway) serveManifest(q *request) {
	switch q.r.Method {
	case http.MethodPut:
		g.putManifest(q)
	case http.MethodDelete:
		g.deleteManifest(q)
	default:
		g.getManifest(q)
	}
}

func (g *Gateway) putManifest(q *request) {
	ctx, repo, ref := q.r.Context(), q.rt.repo, q.rt.rest
	body, err := io.ReadAll(io.LimitReader(q.r.Body, manifest.MaxManifestLen+1))
	if err != nil {
		writeError(q.w, http.StatusBadRequest, "MANIFEST_INVALID", "could not read manifest")
		return
	}
	if len(body) > manifest.MaxManifestLen {
		writeError(q.w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "manifest too large")
		return
	}
	sum := sha256.Sum256(body)
	dgst := "sha256:" + hex.EncodeToString(sum[:])
	mediaType, _, _ := mime.ParseMediaType(q.r.Header.Get("Content-Type"))
	refs, parseErr := manifest.Parse(mediaType, body) // an invalid manifest is left for Distribution to reject

	// GC guard: a manifest may not point at a blob that is being collected.
	for _, rf := range refs {
		if rf.Kind == manifest.KindSubject {
			continue
		}
		status, err := g.Store.CandidateStatus(ctx, rf.Digest)
		if err != nil {
			g.internalError(q.w, "gc status", err)
			return
		}
		if status != "" {
			metrics.Denials.WithLabelValues("gc_hidden").Inc()
			writeError(q.w, http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN",
				fmt.Sprintf("blob %s is being garbage collected; push the image again", rf.Digest))
			return
		}
	}

	// Immutability: an existing protected tag can't move to another digest.
	if !isDigest(ref) {
		rules, err := g.imm.get(ctx)
		if err != nil {
			g.internalError(q.w, "immutable rules", err)
			return
		}
		if retention.IsImmutable(rules, repo, ref) {
			cur, _, err := g.Registry.ResolveManifest(ctx, repo, ref)
			if err != nil && !errors.Is(err, registryclient.ErrNotFound) {
				g.internalError(q.w, "resolve tag", err)
				return
			}
			if cur != "" && cur != dgst {
				metrics.Manifests.WithLabelValues("push", "denied").Inc()
				g.audit(ctx, q.actor, "push_denied", refString(repo, ref), "immutable tag", q.r)
				g.deny(q.w, "immutable", fmt.Sprintf("tag %q is immutable", ref))
				return
			}
		}
	}

	// Quota.
	if parseErr == nil && q.proj.QuotaBytes > 0 {
		var srefs []store.Ref
		for _, rf := range refs {
			srefs = append(srefs, store.Ref{Digest: rf.Digest, Kind: rf.Kind, Size: rf.Size})
		}
		used, err := g.Store.ProjectUsage(ctx, q.proj.Name)
		if err != nil {
			g.internalError(q.w, "quota usage", err)
			return
		}
		add, err := g.Store.NewBytes(ctx, q.proj.Name, dgst, int64(len(body)), srefs)
		if err != nil {
			g.internalError(q.w, "quota delta", err)
			return
		}
		if add > 0 && used+add > q.proj.QuotaBytes {
			metrics.Manifests.WithLabelValues("push", "denied").Inc()
			msg := fmt.Sprintf("project %q quota exceeded: using %d of %d bytes, this push adds %d", q.proj.Name, used, q.proj.QuotaBytes, add)
			g.audit(ctx, q.actor, "push_denied", refString(repo, ref), "quota exceeded", q.r)
			g.Notifier.Emit(ctx, webhook.Event{Type: webhook.QuotaExceeded, Operator: q.actor, Repository: repo, Tag: tagOf(ref), Digest: dgst,
				Data: map[string]int64{"used": used, "quota": q.proj.QuotaBytes, "adding": add}})
			g.deny(q.w, "quota", msg)
			return
		}
	}

	r := q.r.Clone(ctx)
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("Content-Length", strconv.Itoa(len(body)))
	rec := &statusRecorder{ResponseWriter: q.w}
	g.main.ServeHTTP(rec, r)
	if rec.status == http.StatusCreated {
		metrics.Manifests.WithLabelValues("push", "ok").Inc()
		g.audit(ctx, q.actor, "push", refString(repo, ref), dgst, q.r)
		g.Notifier.Emit(ctx, webhook.Event{Type: webhook.ArtifactPushed, Operator: q.actor, Repository: repo, Tag: tagOf(ref), Digest: dgst})
	} else {
		metrics.Manifests.WithLabelValues("push", "error").Inc()
	}
}

func (g *Gateway) deleteManifest(q *request) {
	ctx, repo, ref := q.r.Context(), q.rt.repo, q.rt.rest
	rules, err := g.imm.get(ctx)
	if err != nil {
		g.internalError(q.w, "immutable rules", err)
		return
	}
	tags := []string{ref}
	if isDigest(ref) {
		if tags, err = g.Store.TagsForDigest(ctx, repo, ref); err != nil {
			g.internalError(q.w, "tags for digest", err)
			return
		}
	}
	for _, t := range tags {
		if retention.IsImmutable(rules, repo, t) {
			metrics.Manifests.WithLabelValues("delete", "denied").Inc()
			g.deny(q.w, "immutable", fmt.Sprintf("tag %q is immutable", t))
			return
		}
	}
	rec := &statusRecorder{ResponseWriter: q.w}
	g.main.ServeHTTP(rec, q.r)
	if rec.status == http.StatusAccepted {
		metrics.Manifests.WithLabelValues("delete", "ok").Inc()
		g.audit(ctx, q.actor, "delete", refString(repo, ref), strings.Join(tags, ","), q.r)
		ev := webhook.Event{Type: webhook.ArtifactDeleted, Operator: q.actor, Repository: repo}
		if isDigest(ref) {
			ev.Digest = ref
		} else {
			ev.Tag = ref
		}
		g.Notifier.Emit(ctx, ev)
	}
}

func (g *Gateway) getManifest(q *request) {
	ctx, repo, ref := q.r.Context(), q.rt.repo, q.rt.rest
	if q.r.Method == http.MethodGet && q.proj != nil && hasPullPolicy(q.proj) && !isAttachmentRef(ref) {
		if msg, reason, err := g.checkPullPolicy(q, repo, ref); err != nil {
			g.internalError(q.w, "pull policy", err)
			return
		} else if msg != "" {
			metrics.Manifests.WithLabelValues("pull", "denied").Inc()
			g.audit(ctx, q.actor, "pull_denied", refString(repo, ref), msg, q.r)
			g.deny(q.w, reason, msg)
			return
		}
	}
	rec := &statusRecorder{ResponseWriter: q.w}
	g.main.ServeHTTP(rec, q.r)
	if q.r.Method == http.MethodGet && rec.status == http.StatusOK {
		metrics.Manifests.WithLabelValues("pull", "ok").Inc()
		ev := webhook.Event{Type: webhook.ArtifactPulled, Operator: q.actor, Repository: repo}
		if isDigest(ref) {
			ev.Digest = ref
		} else {
			ev.Tag = ref
		}
		g.Notifier.Emit(ctx, ev)
	}
}

func hasPullPolicy(p *store.Project) bool {
	return p.BlockSeverity != "" || p.BlockUnscanned || (p.RequireSignature && p.CosignPublicKey != "")
}

// isAttachmentRef lets cosign and friends fetch signatures without passing the image policy.
func isAttachmentRef(ref string) bool {
	return strings.HasPrefix(ref, "sha256-") &&
		(strings.HasSuffix(ref, ".sig") || strings.HasSuffix(ref, ".att") || strings.HasSuffix(ref, ".sbom"))
}

// checkPullPolicy returns a denial message ("" = allowed) and a metrics reason.
func (g *Gateway) checkPullPolicy(q *request, repo, ref string) (string, string, error) {
	ctx, p := q.r.Context(), q.proj
	dgst, mediaType, err := g.Registry.ResolveManifest(ctx, repo, ref)
	if errors.Is(err, registryclient.ErrNotFound) {
		return "", "", nil // Distribution answers the 404
	}
	if err != nil {
		return "", "", err
	}

	if p.BlockSeverity != "" || p.BlockUnscanned {
		targets := []string{dgst}
		if manifest.IsIndex(mediaType) {
			if targets, err = g.Store.ChildManifests(ctx, repo, dgst); err != nil {
				return "", "", err
			}
		}
		for _, t := range targets {
			sc, err := g.Store.ScanFor(ctx, t, false)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return "", "", err
			}
			if sc == nil || sc.Status != "done" {
				if p.BlockUnscanned {
					return fmt.Sprintf("image %s has not been scanned yet (project policy)", t), "unscanned", nil
				}
				continue
			}
			if p.BlockSeverity != "" {
				if n := sc.CountAtLeast(p.BlockSeverity); n > 0 {
					return fmt.Sprintf("image has %d vulnerabilities at or above %s (project policy)", n, p.BlockSeverity), "vulnerable", nil
				}
			}
		}
	}

	if p.RequireSignature && p.CosignPublicKey != "" {
		ok, err := g.Verifier.Verified(ctx, repo, dgst, p.CosignPublicKey)
		if err != nil {
			return "", "", err
		}
		if !ok { // a platform manifest is covered by its signed index
			parents, err := g.Store.ParentIndexes(ctx, repo, dgst)
			if err != nil {
				return "", "", err
			}
			for _, par := range parents {
				if ok, err = g.Verifier.Verified(ctx, repo, par, p.CosignPublicKey); err != nil || ok {
					break
				}
			}
			if err != nil {
				return "", "", err
			}
		}
		if !ok {
			return fmt.Sprintf("image %s is not signed with the project's key (cosign tag %s)", dgst, cosign.SignatureTag(dgst)), "unsigned", nil
		}
	}
	return "", "", nil
}

// refString formats repo:tag or repo@digest for logs and the audit trail.
func refString(repo, ref string) string {
	if isDigest(ref) {
		return repo + "@" + ref
	}
	return repo + ":" + ref
}

func tagOf(ref string) string {
	if isDigest(ref) {
		return ""
	}
	return ref
}

// ---- pull-through caches ----

// serveCache forwards reads of a proxy project to its pull-through cache:
// <project>/<name> becomes <name> upstream (library/<name> for Docker Hub single names).
func (g *Gateway) serveCache(w http.ResponseWriter, r *http.Request, rt route, p *store.Project) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		g.deny(w, "proxy_readonly", fmt.Sprintf("project %q is a pull-through cache and is read-only", p.Name))
		return
	}
	c := g.cache(p.ProxyCache)
	if c == nil {
		writeError(w, http.StatusBadGateway, "UNAVAILABLE", fmt.Sprintf("pull-through cache %q is not configured", p.ProxyCache))
		return
	}
	name, ok := strings.CutPrefix(rt.repo, p.Name+"/")
	if !ok || name == "" {
		writeError(w, http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry")
		return
	}
	if c.Library && !strings.Contains(name, "/") {
		name = "library/" + name
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/v2/" + name + "/" + rt.resource + "/" + rt.rest
	r2.URL.RawPath = ""
	c.proxy.ServeHTTP(w, r2)
}
