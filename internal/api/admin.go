package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/gc"
	"github.com/dikshantdv/openEcr/internal/metrics"
	"github.com/dikshantdv/openEcr/internal/retention"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

var accountNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, http.StatusBadRequest, "bad id")
		return 0, false
	}
	return id, true
}

// ---- users ----

// userView is a user plus their project roles, for the Users page.
type userView struct {
	store.User
	Projects map[string]string `json:"projects"`
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, c *caller) {
	users, err := s.Store.ListUsers(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	roles, err := s.Store.AllMemberships(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]userView, 0, len(users))
	for _, u := range users {
		p := roles[u.ID]
		if p == nil {
			p = map[string]string{}
		}
		out = append(out, userView{User: u, Projects: p})
	}
	writeJSON(w, http.StatusOK, out)
}

// checkMemberships validates an all-projects role and a project name -> role map before anything is written.
func (s *Server) checkMemberships(w http.ResponseWriter, r *http.Request, allRole string, roles map[string]string) bool {
	if allRole != "" && !validRole(allRole) {
		apiError(w, http.StatusBadRequest, "all_projects must be admin, maintainer, developer, guest or empty")
		return false
	}
	for name, role := range roles {
		if !validRole(role) {
			apiError(w, http.StatusBadRequest, "role must be admin, maintainer, developer or guest")
			return false
		}
		if _, err := s.Store.ProjectByName(r.Context(), name); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				apiError(w, http.StatusBadRequest, fmt.Sprintf("project %q doesn't exist", name))
			} else {
				s.fail(w, err)
			}
			return false
		}
	}
	return true
}

// setUserProjects replaces a user's project memberships in one go.
func (s *Server) setUserProjects(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		AllProjects string            `json:"all_projects"`
		Projects    map[string]string `json:"projects"`
	}
	if !readJSON(w, r, &in) || !s.checkMemberships(w, r, in.AllProjects, in.Projects) {
		return
	}
	u, err := s.Store.UserByID(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.Store.SetUserAccess(r.Context(), id, in.AllProjects, in.Projects); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "member_set", "user:"+u.Username, membershipText(in.AllProjects, in.Projects))
	w.WriteHeader(http.StatusNoContent)
}

func membershipText(allRole string, roles map[string]string) string {
	parts := make([]string, 0, len(roles)+1)
	if allRole != "" {
		parts = append(parts, "all projects="+allRole)
	}
	for name, role := range roles {
		parts = append(parts, name+"="+role)
	}
	slices.Sort(parts)
	if len(parts) == 0 {
		return "no projects"
	}
	return strings.Join(parts, " ")
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		Username    string            `json:"username"`
		Email       string            `json:"email"`
		IsAdmin     bool              `json:"is_admin"`
		Projects    map[string]string `json:"projects"`
		AllProjects string            `json:"all_projects"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !accountNameRe.MatchString(in.Username) {
		apiError(w, http.StatusBadRequest, "username must be lowercase letters, digits, . _ - (max 63)")
		return
	}
	if !s.checkMemberships(w, r, in.AllProjects, in.Projects) {
		return
	}
	if taken, err := s.Store.NameTaken(r.Context(), in.Username); err != nil || taken {
		if err != nil {
			s.fail(w, err)
		} else {
			apiError(w, http.StatusConflict, "name already used by a user or robot")
		}
		return
	}
	u, err := s.Store.CreateUser(r.Context(), in.Username, in.Email, nil, in.IsAdmin, "")
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(in.Projects) > 0 || in.AllProjects != "" {
		if err := s.Store.SetUserAccess(r.Context(), u.ID, in.AllProjects, in.Projects); err != nil {
			s.fail(w, err)
			return
		}
	}
	temp, u, err := s.issueTempPassword(r, u.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "user_created", "user:"+u.Username, fmt.Sprintf("admin=%v projects: %s", u.IsAdmin, membershipText(in.AllProjects, in.Projects)))
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "temporary_password": temp})
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		IsAdmin  bool `json:"is_admin"`
		Disabled bool `json:"disabled"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if id == c.User.ID && (!in.IsAdmin || in.Disabled) {
		apiError(w, http.StatusBadRequest, "you can't demote or disable yourself")
		return
	}
	if err := s.Store.UpdateUserFlags(r.Context(), id, in.IsAdmin, in.Disabled); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "user_updated", "user:"+strconv.FormatInt(id, 10), fmt.Sprintf("admin=%v disabled=%v", in.IsAdmin, in.Disabled))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if id == c.User.ID {
		apiError(w, http.StatusBadRequest, "you can't delete yourself")
		return
	}
	if err := s.Store.DeleteUser(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "user_deleted", "user:"+strconv.FormatInt(id, 10), "")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setUserPassword(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if id == c.User.ID {
		apiError(w, http.StatusBadRequest, "change your own password under Account")
		return
	}
	if u, err := s.Store.UserByID(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	} else if u.OIDC && !u.HasPassword {
		apiError(w, http.StatusBadRequest, "this user signs in with single sign-on")
		return
	}
	temp, u, err := s.issueTempPassword(r, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "password_reset", "user:"+u.Username, "temporary password issued")
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "temporary_password": temp})
}

// tempPasswordTTL is how long a temporary password works before an administrator must issue another.
const tempPasswordTTL = 7 * 24 * time.Hour

// issueTempPassword gives a user a fresh temporary password, signs them out everywhere and
// revokes their CLI secret. The password is returned once and never stored in clear.
func (s *Server) issueTempPassword(r *http.Request, id int64) (string, *store.User, error) {
	temp := auth.GenerateTempPassword()
	hash, err := auth.HashPassword(temp)
	if err != nil {
		return "", nil, err
	}
	if err := s.Store.SetTempPassword(r.Context(), id, hash, time.Now().Add(tempPasswordTTL)); err != nil {
		return "", nil, err
	}
	u, err := s.Store.UserByID(r.Context(), id)
	return temp, u, err
}

// ---- robots ----

func (s *Server) listRobots(w http.ResponseWriter, r *http.Request, c *caller) {
	rb, err := s.Store.ListRobots(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(rb))
}

// ValidatePermissions checks and normalises robot permissions (push implies pull).
func ValidatePermissions(perms []store.Permission) error {
	if len(perms) == 0 {
		return errors.New("at least one permission is required")
	}
	for i := range perms {
		p := &perms[i]
		if err := auth.ValidatePattern(p.RepoPattern); err != nil {
			return err
		}
		var acts []string
		for _, a := range p.Actions {
			if !slices.Contains(auth.Actions, a) {
				return fmt.Errorf("unknown action %q", a)
			}
			if !slices.Contains(acts, a) {
				acts = append(acts, a)
			}
		}
		if slices.Contains(acts, "push") && !slices.Contains(acts, "pull") {
			acts = append([]string{"pull"}, acts...)
		}
		if len(acts) == 0 {
			return fmt.Errorf("permission %q has no actions", p.RepoPattern)
		}
		p.Actions = acts
	}
	return nil
}

func (s *Server) createRobot(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		Name        string             `json:"name"`
		Description string             `json:"description"`
		Permissions []store.Permission `json:"permissions"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !accountNameRe.MatchString(in.Name) {
		apiError(w, http.StatusBadRequest, "name must be lowercase letters, digits, . _ - (max 63)")
		return
	}
	if err := ValidatePermissions(in.Permissions); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if taken, err := s.Store.NameTaken(r.Context(), in.Name); err != nil || taken {
		if err != nil {
			s.fail(w, err)
		} else {
			apiError(w, http.StatusConflict, "name already used by a user or robot")
		}
		return
	}
	secret := auth.GenerateSecret()
	rb, err := s.Store.CreateRobot(r.Context(), in.Name, in.Description, auth.HashSecret(secret), in.Permissions)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "robot_created", "robot:"+rb.Name, "")
	writeJSON(w, http.StatusCreated, map[string]any{"robot": rb, "secret": secret})
}

func (s *Server) deleteRobot(w http.ResponseWriter, r *http.Request, c *caller) {
	name := r.PathValue("name")
	if err := s.Store.DeleteRobot(r.Context(), name); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "robot_deleted", "robot:"+name, "")
	w.WriteHeader(http.StatusNoContent)
}

// ---- retention and immutability ----

func (s *Server) listPolicies(w http.ResponseWriter, r *http.Request, c *caller) {
	p, err := s.Store.ListRetentionPolicies(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(p))
}

func (s *Server) savePolicy(w http.ResponseWriter, r *http.Request, c *caller) {
	var in store.RetentionPolicy
	if !readJSON(w, r, &in) {
		return
	}
	in.ID = 0
	if r.PathValue("id") != "" {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		in.ID = id
	}
	if strings.TrimSpace(in.Name) == "" {
		apiError(w, http.StatusBadRequest, "name is required")
		return
	}
	if _, err := retention.Compile(in); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, err := s.Store.SaveRetentionPolicy(r.Context(), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "retention_policy_saved", "retention:"+p.Name, p.RepoPattern)
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) deletePolicy(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Store.DeleteRetentionPolicy(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "retention_policy_deleted", "retention:"+strconv.FormatInt(id, 10), "")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runRetention(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		DryRun bool `json:"dry_run"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	sum, items, jobID, err := s.Retention.Run(r.Context(), in.DryRun)
	if errors.Is(err, retention.ErrBusy) {
		apiError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, c.User.Username, "retention_run", "retention", fmt.Sprintf("dry_run=%v job=%d", in.DryRun, jobID))
	writeJSON(w, http.StatusOK, map[string]any{"job_id": jobID, "summary": sum, "items": items})
}

func (s *Server) listImmutable(w http.ResponseWriter, r *http.Request, c *caller) {
	rules, err := s.Store.ListImmutableRules(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(rules))
}

func (s *Server) createImmutable(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		RepoPattern string `json:"repo_pattern"`
		TagRegex    string `json:"tag_regex"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := auth.ValidatePattern(in.RepoPattern); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := regexp.Compile(in.TagRegex); err != nil || in.TagRegex == "" {
		apiError(w, http.StatusBadRequest, "tag_regex is not a valid regular expression")
		return
	}
	rule, err := s.Store.CreateImmutableRule(r.Context(), in.RepoPattern, in.TagRegex)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Invalidate()
	s.audit(r, c.User.Username, "immutable_rule_created", "immutable:"+strconv.FormatInt(rule.ID, 10), in.RepoPattern+" "+in.TagRegex)
	writeJSON(w, http.StatusCreated, rule)
}

func (s *Server) deleteImmutable(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Store.DeleteImmutableRule(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	s.Invalidate()
	s.audit(r, c.User.Username, "immutable_rule_deleted", "immutable:"+strconv.FormatInt(id, 10), "")
	w.WriteHeader(http.StatusNoContent)
}

// ---- GC and jobs ----

func (s *Server) runGC(w http.ResponseWriter, r *http.Request, c *caller) {
	if s.GC == nil {
		apiError(w, http.StatusConflict, "garbage collection is disabled: set GW_REGISTRY_CONFIG")
		return
	}
	var in struct {
		DryRun bool `json:"dry_run"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	s.audit(r, c.User.Username, "gc_run", "gc", fmt.Sprintf("dry_run=%v", in.DryRun))
	if in.DryRun {
		res, jobID, err := s.GC.Run(r.Context(), true)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, gc.ErrBusy) {
				status = http.StatusConflict
			}
			apiError(w, status, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"job_id": jobID, "result": res})
		return
	}
	// A real run waits through the grace period: run it in the background.
	go func() {
		res, _, err := s.GC.Run(context.Background(), false)
		RecordGC(res, err)
		if err != nil {
			s.Log.Error("gc run failed", "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// RecordGC updates GC metrics after a run.
func RecordGC(res *gc.Result, err error) {
	if err != nil {
		metrics.GCRuns.WithLabelValues("failed").Inc()
		return
	}
	metrics.GCRuns.WithLabelValues("ok").Inc()
	if res != nil {
		metrics.GCFreed.Add(float64(res.FreedBytes))
		metrics.GCDeleted.Add(float64(res.Deleted))
	}
}

func (s *Server) listJobsOf(kind string) handler {
	return func(w http.ResponseWriter, r *http.Request, c *caller) {
		jobs, err := s.Store.ListJobs(r.Context(), kind, 25)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, orEmpty(jobs))
	}
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := s.Store.GetJob(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) reconcile(w http.ResponseWriter, r *http.Request, c *caller) {
	if s.GC == nil {
		apiError(w, http.StatusConflict, "reconcile needs storage access: set GW_REGISTRY_CONFIG")
		return
	}
	res, err := s.GC.Reconcile(r.Context())
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, c.User.Username, "reconcile", "registry", fmt.Sprintf("%+v", *res))
	writeJSON(w, http.StatusOK, res)
}

// ---- webhooks ----

func (s *Server) listWebhooks(w http.ResponseWriter, r *http.Request, c *caller) {
	hooks, err := s.Store.ListWebhooks(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(hooks))
}

func (s *Server) createWebhook(w http.ResponseWriter, r *http.Request, c *caller) {
	var in struct {
		Name    string   `json:"name"`
		Project string   `json:"project"`
		URL     string   `json:"url"`
		Secret  string   `json:"secret"`
		Events  []string `json:"events"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		apiError(w, http.StatusBadRequest, "url must be an http(s) URL")
		return
	}
	if len(in.Events) == 0 {
		apiError(w, http.StatusBadRequest, "choose at least one event")
		return
	}
	for _, e := range in.Events {
		if e != "*" && !slices.Contains(webhook.EventTypes, e) {
			apiError(w, http.StatusBadRequest, "unknown event "+e)
			return
		}
	}
	hook := store.Webhook{Name: in.Name, URL: in.URL, Secret: in.Secret, Events: in.Events, Enabled: true}
	if in.Project != "" {
		p, err := s.Store.ProjectByName(r.Context(), in.Project)
		if err != nil {
			s.fail(w, err)
			return
		}
		hook.ProjectID, hook.ProjectName = &p.ID, p.Name
	}
	created, err := s.Store.CreateWebhook(r.Context(), hook)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "webhook_created", "webhook:"+strconv.FormatInt(created.ID, 10), u.Host)
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) toggleWebhook(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Store.SetWebhookEnabled(r.Context(), id, in.Enabled); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "webhook_updated", "webhook:"+strconv.FormatInt(id, 10), fmt.Sprintf("enabled=%v", in.Enabled))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteWebhook(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Store.DeleteWebhook(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	s.audit(r, c.User.Username, "webhook_deleted", "webhook:"+strconv.FormatInt(id, 10), "")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listDeliveries(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := s.Store.ListDeliveries(r.Context(), id, 50)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(d))
}

func (s *Server) pingWebhook(w http.ResponseWriter, r *http.Request, c *caller) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Store.EnqueueDelivery(r.Context(), id, "ping", `{"type":"ping"}`); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// ---- audit ----

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request, c *caller) {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	entries, err := s.Store.ListAudit(r.Context(), store.AuditFilter{
		Actor: q.Get("actor"), Action: q.Get("action"), Resource: q.Get("resource"), BeforeID: before, Limit: limit})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(entries))
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
