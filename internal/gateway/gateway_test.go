package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/cosign"
	"github.com/dikshantdv/openEcr/internal/manifest"
	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

func TestParseRoute(t *testing.T) {
	cases := map[string]route{
		"/v2/":                         {kind: routeBase},
		"/v2/_catalog":                 {kind: routeCatalog},
		"/v2/apps/api/manifests/v1":    {kind: routeRepo, repo: "apps/api", resource: "manifests", rest: "v1"},
		"/v2/apps/api/blobs/uploads/x": {kind: routeRepo, repo: "apps/api", resource: "blobs", rest: "uploads/x"},
		"/v2/a/b/c/tags/list":          {kind: routeRepo, repo: "a/b/c", resource: "tags", rest: "list"},
	}
	for path, want := range cases {
		got, ok := parseRoute(path)
		if !ok || got != want {
			t.Errorf("parseRoute(%q) = %+v, %v; want %+v", path, got, ok, want)
		}
	}
	if _, ok := parseRoute("/v2/nothing"); ok {
		t.Error("expected /v2/nothing to be unknown")
	}
	if validRepoName("Apps/API") || validRepoName("a//b") || !validRepoName("apps/api_v2.x") {
		t.Error("repo name validation wrong")
	}
}

type upstreamLog struct {
	mu      sync.Mutex
	calls   []string
	auth    []string
	digests map[string]string // "repo:tag" -> digest the fake registry resolves
}

func (u *upstreamLog) last() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.calls) == 0 {
		return ""
	}
	return u.calls[len(u.calls)-1]
}

func (u *upstreamLog) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.calls)
}

func fakeRegistry(t *testing.T, ul *upstreamLog) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ul.mu.Lock()
		ul.calls = append(ul.calls, r.Method+" "+r.URL.RequestURI())
		ul.auth = append(ul.auth, r.Header.Get("Authorization"))
		ul.mu.Unlock()
		if repo, ref, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v2/"), "/manifests/"); ok {
			switch r.Method {
			case http.MethodPut:
				w.WriteHeader(http.StatusCreated)
				return
			case http.MethodHead:
				d, ok := ul.digests[repo+":"+ref]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Docker-Content-Digest", d)
				w.Header().Set("Content-Type", manifest.OCIManifest)
				return
			}
		}
		w.Write([]byte("upstream"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

type nopNotifier struct{}

func (nopNotifier) Emit(context.Context, webhook.Event) {}

type env struct {
	srv    *httptest.Server
	main   *upstreamLog
	cache  *upstreamLog
	st     *store.Store
	gw     *Gateway
	secret string
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	e := &env{main: &upstreamLog{digests: map[string]string{}}, cache: &upstreamLog{digests: map[string]string{}}}
	upstream := fakeRegistry(t, e.main)
	cacheUp := fakeRegistry(t, e.cache)

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	e.secret = auth.GenerateSecret()
	if _, err := st.CreateRobot(ctx, "ci", "", auth.HashSecret(e.secret), []store.Permission{
		{RepoPattern: "apps/**", Actions: []string{"pull", "push", "delete"}},
		{RepoPattern: "nope/**", Actions: []string{"pull", "push"}},
		{RepoPattern: "hub/**", Actions: []string{"pull", "push"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject(ctx, store.Project{Name: "apps", Kind: "local"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject(ctx, store.Project{Name: "hub", Kind: "proxy", ProxyCache: "dockerhub"}); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{UpstreamURL: upstream.URL, Realm: "http://gw/auth/token", Service: "openecr",
		Issuer: "openecr", TokenSecret: []byte("0123456789abcdef0123456789abcdef"), TokenTTL: 5 * time.Minute,
		ProxyCaches: []config.ProxyCache{{Name: "dockerhub", URL: cacheUp.URL, Library: true}}}
	rc := registryclient.New(upstream.URL)
	gw, err := New(Options{Config: cfg, Store: st,
		Issuer:   auth.NewIssuer(cfg.TokenSecret, cfg.Issuer, cfg.Service, cfg.TokenTTL),
		Auth:     &auth.Authenticator{Store: st, Limiter: auth.NewLimiter(100, time.Minute)},
		Registry: rc, Notifier: nopNotifier{}, Verifier: cosign.NewVerifier(rc),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	e.gw = gw
	e.srv = httptest.NewServer(gw.Handler(nil))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) token(t *testing.T, scope string) string {
	tok, code := getToken(t, e.srv.URL, "ci", e.secret, scope)
	if code != http.StatusOK {
		t.Fatalf("token: %d", code)
	}
	return tok
}

func getToken(t *testing.T, base, user, pass, scope string) (string, int) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/auth/token?service=openecr&scope="+scope, nil)
	req.SetBasicAuth(user, pass)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Token string `json:"token"`
	}
	json.NewDecoder(resp.Body).Decode(&body)
	return body.Token, resp.StatusCode
}

func do(t *testing.T, method, url, token string) *http.Response {
	return doBody(t, method, url, token, "", nil)
}

func doBody(t *testing.T, method, url, token, contentType string, body []byte) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, rd)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestGatewayAuthFlow(t *testing.T) {
	e := setup(t)
	srv, ul, secret := e.srv, e.main, e.secret

	// Ping without a token: challenge pointing at the token endpoint.
	resp := do(t, http.MethodGet, srv.URL+"/v2/", "")
	if resp.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(resp.Header.Get("WWW-Authenticate"), `realm="http://gw/auth/token"`) {
		t.Fatalf("ping: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	// Wrong secret is refused.
	if _, code := getToken(t, srv.URL, "ci", "wrong", "repository:apps/api:pull"); code != http.StatusUnauthorized {
		t.Fatalf("bad secret: got %d", code)
	}

	tok, code := getToken(t, srv.URL, "ci", secret, "repository:apps/api:pull,push")
	if code != http.StatusOK || tok == "" {
		t.Fatalf("token: %d", code)
	}

	// Ping with a token is answered by the gateway itself.
	if resp := do(t, http.MethodGet, srv.URL+"/v2/", tok); resp.StatusCode != http.StatusOK {
		t.Fatalf("authed ping: %d", resp.StatusCode)
	}

	// Allowed request is proxied without the client's Authorization header.
	if resp := do(t, http.MethodGet, srv.URL+"/v2/apps/api/manifests/v1", tok); resp.StatusCode != http.StatusOK {
		t.Fatalf("pull: %d", resp.StatusCode)
	}
	if len(ul.calls) != 1 || ul.calls[0] != "GET /v2/apps/api/manifests/v1" || ul.auth[0] != "" {
		t.Fatalf("upstream saw %v auth=%v", ul.calls, ul.auth)
	}

	// A repo outside the token's scope gets insufficient_scope and never reaches upstream.
	resp = do(t, http.MethodGet, srv.URL+"/v2/other/x/manifests/v1", tok)
	if resp.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(resp.Header.Get("WWW-Authenticate"), `error="insufficient_scope"`) {
		t.Fatalf("out of scope: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	// Delete was not granted.
	if resp := do(t, http.MethodDelete, srv.URL+"/v2/apps/api/manifests/sha256:abc", tok); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("delete: %d", resp.StatusCode)
	}

	// Mount from a repo the token can't pull: mount params are dropped.
	do(t, http.MethodPost, srv.URL+"/v2/apps/api/blobs/uploads/?mount=sha256:abc&from=other/x", tok)
	if last := ul.calls[len(ul.calls)-1]; last != "POST /v2/apps/api/blobs/uploads/" {
		t.Fatalf("mount not stripped: %s", last)
	}

	// A tampered token is rejected as invalid.
	resp = do(t, http.MethodGet, srv.URL+"/v2/apps/api/manifests/v1", tok+"x")
	if resp.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(resp.Header.Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatalf("tampered token: %d", resp.StatusCode)
	}
	if len(ul.calls) != 2 {
		t.Fatalf("upstream calls: %v", ul.calls)
	}
}

const layerDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

func testManifest(layerSize int) []byte {
	return []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"%s",
"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:2222222222222222222222222222222222222222222222222222222222222222","size":10},
"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":"%s","size":%d}]}`, manifest.OCIManifest, layerDigest, layerSize))
}

func TestPushNeedsProject(t *testing.T) {
	e := setup(t)
	tok := e.token(t, "repository:nope/x:pull,push")
	resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/nope/x/manifests/v1", tok, manifest.OCIManifest, testManifest(5))
	if resp.StatusCode != http.StatusForbidden || e.main.count() != 0 {
		t.Fatalf("push without project: %d, upstream calls %d", resp.StatusCode, e.main.count())
	}
	resp = doBody(t, http.MethodPut, e.srv.URL+"/v2/apps/x/manifests/v1", e.token(t, "repository:apps/x:pull,push"), manifest.OCIManifest, testManifest(5))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("push into project: %d", resp.StatusCode)
	}
}

func TestGCGuard(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	tok := e.token(t, "repository:apps/api:pull,push")
	if err := e.st.MarkCandidates(ctx, 1, []store.Candidate{{Digest: layerDigest, Size: 5}}); err != nil {
		t.Fatal(err)
	}
	// Hidden from reads, never reaching the registry.
	if resp := do(t, http.MethodHead, e.srv.URL+"/v2/apps/api/blobs/"+layerDigest, tok); resp.StatusCode != http.StatusNotFound || e.main.count() != 0 {
		t.Fatalf("HEAD candidate: %d (upstream %d)", resp.StatusCode, e.main.count())
	}
	// A manifest referencing it is refused.
	resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/apps/api/manifests/v1", tok, manifest.OCIManifest, testManifest(5))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("manifest referencing candidate: %d", resp.StatusCode)
	}
	// Re-uploading it rescues it.
	if resp := do(t, http.MethodPut, e.srv.URL+"/v2/apps/api/blobs/uploads/abc?digest="+layerDigest, tok); resp.StatusCode != http.StatusOK {
		t.Fatalf("upload complete: %d", resp.StatusCode)
	}
	if st, _ := e.st.CandidateStatus(ctx, layerDigest); st != "" {
		t.Fatalf("blob not rescued: %q", st)
	}
	// Once the sweep has begun, an upload must retry.
	e.st.MarkCandidates(ctx, 2, []store.Candidate{{Digest: layerDigest, Size: 5}})
	if ok, err := e.st.BeginSweep(ctx, layerDigest); !ok || err != nil {
		t.Fatalf("begin sweep: %v %v", ok, err)
	}
	if resp := do(t, http.MethodPut, e.srv.URL+"/v2/apps/api/blobs/uploads/abc?digest="+layerDigest, tok); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("upload during sweep: %d", resp.StatusCode)
	}
}

func TestImmutableTags(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := e.st.CreateImmutableRule(ctx, "apps/**", `^v\d+$`); err != nil {
		t.Fatal(err)
	}
	e.gw.Invalidate()
	tok := e.token(t, "repository:apps/api:pull,push,delete")
	e.main.digests["apps/api:v1"] = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/apps/api/manifests/v1", tok, manifest.OCIManifest, testManifest(5)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("overwrite immutable tag: %d", resp.StatusCode)
	}
	if resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/apps/api/manifests/latest", tok, manifest.OCIManifest, testManifest(5)); resp.StatusCode != http.StatusCreated {
		t.Fatalf("mutable tag: %d", resp.StatusCode)
	}
	if resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/apps/api/manifests/v2", tok, manifest.OCIManifest, testManifest(5)); resp.StatusCode != http.StatusCreated {
		t.Fatalf("new immutable tag: %d", resp.StatusCode)
	}
	if resp := do(t, http.MethodDelete, e.srv.URL+"/v2/apps/api/manifests/v1", tok); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("delete immutable tag: %d", resp.StatusCode)
	}
}

func TestQuota(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	p, _ := e.st.ProjectByName(ctx, "apps")
	p.QuotaBytes = 1000
	if err := e.st.UpdateProjectSettings(ctx, *p); err != nil {
		t.Fatal(err)
	}
	tok := e.token(t, "repository:apps/api:pull,push")
	if resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/apps/api/manifests/big", tok, manifest.OCIManifest, testManifest(5000)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("over quota: %d", resp.StatusCode)
	}
	if resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/apps/api/manifests/small", tok, manifest.OCIManifest, testManifest(100)); resp.StatusCode != http.StatusCreated {
		t.Fatalf("under quota: %d", resp.StatusCode)
	}
}

func TestProxyCacheProject(t *testing.T) {
	e := setup(t)
	tok := e.token(t, "repository:hub/redis:pull,push")
	if resp := do(t, http.MethodGet, e.srv.URL+"/v2/hub/redis/manifests/7", tok); resp.StatusCode != http.StatusOK {
		t.Fatalf("cache pull: %d", resp.StatusCode)
	}
	if got := e.cache.last(); got != "GET /v2/library/redis/manifests/7" {
		t.Fatalf("cache saw %q", got)
	}
	do(t, http.MethodGet, e.srv.URL+"/v2/hub/bitnami/redis/blobs/"+layerDigest, e.token(t, "repository:hub/bitnami/redis:pull"))
	if got := e.cache.last(); got != "GET /v2/bitnami/redis/blobs/"+layerDigest {
		t.Fatalf("cache saw %q", got)
	}
	if resp := doBody(t, http.MethodPut, e.srv.URL+"/v2/hub/redis/manifests/7", tok, manifest.OCIManifest, testManifest(5)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("push to cache: %d", resp.StatusCode)
	}
	if e.main.count() != 0 {
		t.Fatalf("main registry was called: %v", e.main.calls)
	}
}
