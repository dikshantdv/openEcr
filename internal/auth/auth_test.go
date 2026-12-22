package auth

import (
	"reflect"
	"testing"
	"time"

	"github.com/dikshantdv/openEcr/internal/store"
)

func TestMatchRepo(t *testing.T) {
	cases := []struct {
		pattern, repo string
		want          bool
	}{
		{"apps/**", "apps/api", true},
		{"apps/**", "apps/team/api", true},
		{"apps/**", "apps", false},
		{"apps/*", "apps/api", true},
		{"apps/*", "apps/team/api", false},
		{"apps/api-?", "apps/api-1", true},
		{"**", "anything/at/all", true},
		{"apps.v1/*", "appsxv1/api", false}, // dot is literal
	}
	for _, c := range cases {
		if got := MatchRepo(c.pattern, c.repo); got != c.want {
			t.Errorf("MatchRepo(%q, %q) = %v, want %v", c.pattern, c.repo, got, c.want)
		}
	}
}

func TestParseScopes(t *testing.T) {
	got := ParseScopes([]string{
		"repository:apps/api:pull,push",
		"repository(plugin):tools/x:pull registry:catalog:*",
		"garbage",
	})
	want := []Scope{
		{Type: "repository", Name: "apps/api", Actions: []string{"pull", "push"}},
		{Type: "repository", Name: "tools/x", Actions: []string{"pull"}},
		{Type: "registry", Name: "catalog", Actions: []string{"*"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestGrant(t *testing.T) {
	perms := []store.Permission{
		{RepoPattern: "apps/**", Actions: []string{"pull", "push"}},
		{RepoPattern: "base/*", Actions: []string{"pull"}},
	}
	got := Grant(RobotPrincipal(&store.Robot{Name: "ci", Permissions: perms}), []Scope{
		{Type: "repository", Name: "apps/api", Actions: []string{"pull", "push", "delete"}},
		{Type: "repository", Name: "base/alpine", Actions: []string{"*"}},
		{Type: "repository", Name: "other/x", Actions: []string{"pull"}},
		{Type: "registry", Name: "catalog", Actions: []string{"*"}},
	})
	want := []Access{
		{Type: "repository", Name: "apps/api", Actions: []string{"pull", "push"}},
		{Type: "repository", Name: "base/alpine", Actions: []string{"pull"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestTokenRoundTrip(t *testing.T) {
	iss := NewIssuer([]byte("0123456789abcdef0123456789abcdef"), "openecr", "svc", 5*time.Minute)
	tok, err := iss.Issue("ci", []Access{{Type: "repository", Name: "apps/api", Actions: []string{"pull"}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := iss.Verify(tok.Value)
	if err != nil {
		t.Fatal(err)
	}
	if c.Subject != "ci" || !c.Allows("repository", "apps/api", "pull") || c.Allows("repository", "apps/api", "push") {
		t.Fatalf("unexpected claims %+v", c)
	}

	other := NewIssuer([]byte("ffffffffffffffffffffffffffffffff"), "openecr", "svc", 5*time.Minute)
	if _, err := other.Verify(tok.Value); err == nil {
		t.Fatal("token verified with the wrong secret")
	}
	wrongAud := NewIssuer([]byte("0123456789abcdef0123456789abcdef"), "openecr", "other", 5*time.Minute)
	if _, err := wrongAud.Verify(tok.Value); err == nil {
		t.Fatal("token verified for the wrong audience")
	}
	later := NewIssuer([]byte("0123456789abcdef0123456789abcdef"), "openecr", "svc", 5*time.Minute)
	later.now = func() time.Time { return time.Now().Add(10 * time.Minute) }
	if _, err := later.Verify(tok.Value); err == nil {
		t.Fatal("expired token verified")
	}
}

func TestSecret(t *testing.T) {
	s := GenerateSecret()
	h := HashSecret(s)
	if !CheckSecret(h, s) || CheckSecret(h, s+"x") {
		t.Fatal("secret check wrong")
	}
}
