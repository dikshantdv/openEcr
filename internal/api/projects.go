package api

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dikshantdv/openEcr/internal/cosign"
	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/retention"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

var projectNameRe = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*$`)

var severities = []string{"", "LOW", "MEDIUM", "HIGH", "CRITICAL"}

type projectInput struct {
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	ProxyCache       string `json:"proxy_cache"`
	QuotaBytes       int64  `json:"quota_bytes"`
	BlockSeverity    string `json:"block_severity"`
	BlockUnscanned   bool   `json:"block_unscanned"`
	RequireSignature bool   `json:"require_signature"`
	CosignPublicKey  string `json:"cosign_public_key"`
}

func (in *projectInput) validateSettings() error {
	in.BlockSeverity = strings.ToUpper(in.BlockSeverity)
	if !slices.Contains(severities, in.BlockSeverity) {
		return fmt.Errorf("block_severity must be one of LOW, MEDIUM, HIGH, CRITICAL or empty")
	}
	if in.QuotaBytes < 0 {
		return fmt.Errorf("quota_bytes must be >= 0")
	}
	if in.CosignPublicKey != "" {
		if _, err := cosign.ParsePublicKey(in.CosignPublicKey); err != nil {
			return fmt.Errorf("cosign_public_key: %v", err)
		}
	}
	if in.RequireSignature && in.CosignPublicKey == "" {
		return fmt.Errorf("require_signature needs cosign_public_key")
	}
	return nil
}

func (in *projectInput) project() store.Project {
	return store.Project{Name: in.Name, Kind: in.Kind, ProxyCache: in.ProxyCache, QuotaBytes: in.QuotaBytes,
		BlockSeverity: in.BlockSeverity, BlockUnscanned: in.BlockUnscanned, RequireSignature: in.RequireSignature,
		CosignPublicKey: strings.TrimSpace(in.CosignPublicKey)}
}

type projectView struct {
	store.Project
	Role string `json:"role"`
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request, c *caller) {
	all, err := s.Store.ListProjects(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []projectView{}
	for _, p := range all {
		if role := c.P.Role(p.Name); role != "" {
			out = append(out, projectView{Project: p, Role: role})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request, c *caller) {
	var in projectInput
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.Name) > 63 || !projectNameRe.MatchString(in.Name) {
		apiError(w, http.StatusBadRequest, "name must be lowercase letters, digits and . _ - (max 63)")
		return
	}
	switch in.Kind {
	case "", "local":
		in.Kind, in.ProxyCache = "local", ""
	case "proxy":
		if s.Settings.Get().Cache(in.ProxyCache) == nil {
			apiError(w, http.StatusBadRequest, fmt.Sprintf("proxy_cache %q is not configured (GW_PROXY_CACHES)", in.ProxyCache))
			return
		}
	default:
		apiError(w, http.StatusBadRequest, "kind must be local or proxy")
		return
	}
	if err := in.validateSettings(); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, err := s.Store.CreateProject(r.Context(), in.project())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "project_created", "project:"+p.Name, p.Kind)
	writeJSON(w, http.StatusCreated, projectView{Project: *p, Role: "admin"})
}

// project loads the path's project and checks the caller has at least a role in it.
func (s *Server) project(w http.ResponseWriter, r *http.Request, c *caller, needAdmin bool) *store.Project {
	p, err := s.Store.ProjectByName(r.Context(), r.PathValue("name"))
	if err != nil {
		s.fail(w, err)
		return nil
	}
	role := c.P.Role(p.Name)
	if role == "" {
		apiError(w, http.StatusNotFound, "not found")
		return nil
	}
	if needAdmin && role != "admin" {
		apiError(w, http.StatusForbidden, "project admins only")
		return nil
	}
	return p
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request, c *caller) {
	p := s.project(w, r, c, false)
	if p == nil {
		return
	}
	usage, err := s.Store.ProjectUsage(r.Context(), p.Name)
	if err != nil {
		s.fail(w, err)
		return
	}
	p.UsageBytes = usage
	writeJSON(w, http.StatusOK, projectView{Project: *p, Role: c.P.Role(p.Name)})
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request, c *caller) {
	p := s.project(w, r, c, true)
	if p == nil {
		return
	}
	var in projectInput
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.validateSettings(); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	in.Name, in.Kind, in.ProxyCache = p.Name, p.Kind, p.ProxyCache
	if err := s.Store.UpdateProjectSettings(r.Context(), in.project()); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "project_updated", "project:"+p.Name,
		fmt.Sprintf("quota=%d severity=%s unscanned=%v signed=%v", in.QuotaBytes, in.BlockSeverity, in.BlockUnscanned, in.RequireSignature))
	s.getProject(w, r, c)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request, c *caller) {
	name := r.PathValue("name")
	if err := s.Store.DeleteProject(r.Context(), name); err != nil {
		if errors.Is(err, store.ErrNotEmpty) {
			apiError(w, http.StatusConflict, "project still has images; delete them first")
			return
		}
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "project_deleted", "project:"+name, "")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listMembers(w http.ResponseWriter, r *http.Request, c *caller) {
	p := s.project(w, r, c, false)
	if p == nil {
		return
	}
	m, err := s.Store.ListMembers(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if m == nil {
		m = []store.Member{}
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) setMember(w http.ResponseWriter, r *http.Request, c *caller) {
	p := s.project(w, r, c, true)
	if p == nil {
		return
	}
	var in struct {
		Username string `json:"username"`
		Role     string `json:"role"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !validRole(in.Role) {
		apiError(w, http.StatusBadRequest, "role must be admin, maintainer, developer or guest")
		return
	}
	u, err := s.Store.UserAuthByName(r.Context(), in.Username)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.Store.SetMember(r.Context(), p.ID, u.ID, in.Role); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "member_set", "project:"+p.Name, in.Username+"="+in.Role)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeMember(w http.ResponseWriter, r *http.Request, c *caller) {
	p := s.project(w, r, c, true)
	if p == nil {
		return
	}
	uid, err := strconv.ParseInt(r.PathValue("uid"), 10, 64)
	if err != nil {
		apiError(w, http.StatusBadRequest, "bad user id")
		return
	}
	if err := s.Store.RemoveMember(r.Context(), p.ID, uid); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "member_removed", "project:"+p.Name, strconv.FormatInt(uid, 10))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRepositories(w http.ResponseWriter, r *http.Request, c *caller) {
	p := s.project(w, r, c, false)
	if p == nil {
		return
	}
	repos, err := s.Store.ListRepositories(r.Context(), p.Name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if repos == nil {
		repos = []store.RepoSummary{}
	}
	writeJSON(w, http.StatusOK, repos)
}

// repoAccess checks the caller may perform action on repo (from the query string).
func (s *Server) repoAccess(w http.ResponseWriter, r *http.Request, c *caller, action string) (string, bool) {
	repo := r.URL.Query().Get("repo")
	if repo == "" {
		apiError(w, http.StatusBadRequest, "repo is required")
		return "", false
	}
	if !slices.Contains(c.P.Allowed(repo), action) {
		if c.P.Role(store.ProjectOf(repo)) == "" {
			apiError(w, http.StatusNotFound, "not found")
		} else {
			apiError(w, http.StatusForbidden, "your role does not allow "+action)
		}
		return "", false
	}
	return repo, true
}

type tagView struct {
	store.Tag
	Immutable bool        `json:"immutable"`
	Scan      *store.Scan `json:"scan"`
}

func (s *Server) listTags(w http.ResponseWriter, r *http.Request, c *caller) {
	repo, ok := s.repoAccess(w, r, c, "pull")
	if !ok {
		return
	}
	tags, err := s.Store.ListTags(r.Context(), repo)
	if err != nil {
		s.fail(w, err)
		return
	}
	imm, err := s.immutableRules(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []tagView{}
	for _, t := range tags {
		v := tagView{Tag: t, Immutable: retention.IsImmutable(imm, repo, t.Tag)}
		if sc, err := s.Store.ScanFor(r.Context(), t.Digest, false); err == nil {
			v.Scan = sc
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) immutableRules(r *http.Request) ([]retention.Immutable, error) {
	raw, err := s.Store.ListImmutableRules(r.Context())
	if err != nil {
		return nil, err
	}
	return retention.CompileImmutable(raw)
}

func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request, c *caller) {
	repo, ok := s.repoAccess(w, r, c, "delete")
	if !ok {
		return
	}
	tag := r.URL.Query().Get("tag")
	imm, err := s.immutableRules(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	if retention.IsImmutable(imm, repo, tag) {
		apiError(w, http.StatusForbidden, "tag is immutable")
		return
	}
	if err := s.Registry.DeleteManifest(r.Context(), repo, tag); err != nil && !errors.Is(err, registryclient.ErrNotFound) {
		s.fail(w, err)
		return
	}
	if err := s.Store.RecordTagDelete(r.Context(), repo, tag); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "delete", repo+":"+tag, "via UI")
	s.Notifier.Emit(r.Context(), webhook.Event{Type: webhook.ArtifactDeleted, Operator: c.User.Username, Repository: repo, Tag: tag})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteManifest(w http.ResponseWriter, r *http.Request, c *caller) {
	repo, ok := s.repoAccess(w, r, c, "delete")
	if !ok {
		return
	}
	digest := r.URL.Query().Get("digest")
	tags, err := s.Store.TagsForDigest(r.Context(), repo, digest)
	if err != nil {
		s.fail(w, err)
		return
	}
	imm, err := s.immutableRules(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, t := range tags {
		if retention.IsImmutable(imm, repo, t) {
			apiError(w, http.StatusForbidden, fmt.Sprintf("tag %q on this image is immutable", t))
			return
		}
	}
	if err := s.Registry.DeleteManifest(r.Context(), repo, digest); err != nil && !errors.Is(err, registryclient.ErrNotFound) {
		s.fail(w, err)
		return
	}
	if err := s.Store.RecordManifestDelete(r.Context(), repo, digest); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "delete", repo+"@"+digest, strings.Join(tags, ","))
	s.Notifier.Emit(r.Context(), webhook.Event{Type: webhook.ArtifactDeleted, Operator: c.User.Username, Repository: repo, Digest: digest})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getScan(w http.ResponseWriter, r *http.Request, c *caller) {
	if _, ok := s.repoAccess(w, r, c, "pull"); !ok {
		return
	}
	sc, err := s.Store.ScanFor(r.Context(), r.URL.Query().Get("digest"), true)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

func (s *Server) requestScan(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		Repo   string `json:"repo"`
		Digest string `json:"digest"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !slices.Contains(c.P.Allowed(in.Repo), "push") {
		apiError(w, http.StatusForbidden, "developers and above can request scans")
		return
	}
	if err := s.Store.EnqueueScan(r.Context(), in.Repo, in.Digest, true); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "scan_requested", in.Repo+"@"+in.Digest, "")
	w.WriteHeader(http.StatusAccepted)
}
