package auth

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Actions a robot can be granted on a repository.
var Actions = []string{"pull", "push", "delete"}

// Scope is one requested scope from the token endpoint, e.g. repository:apps/api:pull,push.
type Scope struct {
	Type    string
	Name    string
	Actions []string
}

// ParseScopes parses the token endpoint's scope parameters. Each parameter may hold
// several space-separated scopes. Malformed entries are skipped.
func ParseScopes(params []string) []Scope {
	var out []Scope
	for _, p := range params {
		for _, raw := range strings.Fields(p) {
			first := strings.IndexByte(raw, ':')
			last := strings.LastIndexByte(raw, ':')
			if first < 0 || last <= first {
				continue
			}
			typ := raw[:first]
			if i := strings.IndexByte(typ, '('); i >= 0 { // e.g. repository(plugin)
				typ = typ[:i]
			}
			out = append(out, Scope{Type: typ, Name: raw[first+1 : last], Actions: strings.Split(raw[last+1:], ",")})
		}
	}
	return out
}

// Repository patterns are globs: * matches within one path segment, ** across segments, ? one character.
var globCache sync.Map // pattern -> *regexp.Regexp (nil when invalid)

func MatchRepo(pattern, repo string) bool {
	re, err := compileGlob(pattern)
	return err == nil && re.MatchString(repo)
}

func ValidatePattern(pattern string) error {
	if pattern == "" {
		return fmt.Errorf("empty repository pattern")
	}
	_, err := compileGlob(pattern)
	return err
}

func compileGlob(pattern string) (*regexp.Regexp, error) {
	if v, ok := globCache.Load(pattern); ok {
		if v == nil {
			return nil, fmt.Errorf("invalid pattern %q", pattern)
		}
		return v.(*regexp.Regexp), nil
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		globCache.Store(pattern, nil)
		return nil, fmt.Errorf("invalid pattern %q: %w", pattern, err)
	}
	globCache.Store(pattern, re)
	return re, nil
}
