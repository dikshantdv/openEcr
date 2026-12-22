package gateway

import (
	"net/http"
	"regexp"
)

type routeKind int

const (
	routeBase    routeKind = iota // GET /v2/
	routeCatalog                  // GET /v2/_catalog
	routeRepo                     // /v2/<name>/{manifests,blobs,tags,referrers}/...
)

type route struct {
	kind     routeKind
	repo     string
	resource string // manifests, blobs, tags, referrers
	rest     string // everything after the resource segment
}

var (
	// Greedy name: the last /manifests|blobs|tags|referrers/ segment splits name from resource,
	// so /v2/a/b/blobs/uploads/x gives name "a/b".
	repoPathRe = regexp.MustCompile(`^/v2/(.+)/(manifests|blobs|tags|referrers)/(.*)$`)
	// Repository name grammar from the OCI distribution spec.
	repoNameRe = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*$`)
)

func parseRoute(path string) (route, bool) {
	switch path {
	case "/v2/":
		return route{kind: routeBase}, true
	case "/v2/_catalog":
		return route{kind: routeCatalog}, true
	}
	m := repoPathRe.FindStringSubmatch(path)
	if m == nil {
		return route{}, false
	}
	return route{kind: routeRepo, repo: m[1], resource: m[2], rest: m[3]}, true
}

func validRepoName(name string) bool {
	return len(name) <= 255 && repoNameRe.MatchString(name)
}

// requiredAction maps an HTTP method to the repository action it needs.
func requiredAction(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead:
		return "pull"
	case http.MethodDelete:
		return "delete"
	default: // POST, PUT, PATCH
		return "push"
	}
}
