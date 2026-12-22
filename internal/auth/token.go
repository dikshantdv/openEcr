// Package auth issues and checks registry bearer tokens (Docker token auth spec)
// and holds robot secret and permission logic.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Access is one granted scope inside a token.
type Access struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Actions []string `json:"actions"`
}

type Claims struct {
	jwt.RegisteredClaims
	Access []Access `json:"access"`
}

// Allows reports whether the token grants action on the named resource.
func (c *Claims) Allows(typ, name, action string) bool {
	for _, a := range c.Access {
		if a.Type == typ && a.Name == name &&
			(slices.Contains(a.Actions, action) || slices.Contains(a.Actions, "*")) {
			return true
		}
	}
	return false
}

// Issuer signs tokens with HMAC-SHA256. Only the gateway verifies them, so a shared
// secret is enough; Distribution sits behind the gateway and never sees the token.
type Issuer struct {
	secret   []byte
	issuer   string
	audience string
	ttl      time.Duration
	ttlFn    func() time.Duration
	now      func() time.Time
}

// SetTTLSource makes the token lifetime follow a live setting.
func (i *Issuer) SetTTLSource(f func() time.Duration) { i.ttlFn = f }

func (i *Issuer) lifetime() time.Duration {
	if i.ttlFn != nil {
		if d := i.ttlFn(); d > 0 {
			return d
		}
	}
	return i.ttl
}

func NewIssuer(secret []byte, issuer, audience string, ttl time.Duration) *Issuer {
	return &Issuer{secret: secret, issuer: issuer, audience: audience, ttl: ttl, now: time.Now}
}

type Token struct {
	Value     string
	ExpiresIn int
	IssuedAt  time.Time
}

func (i *Issuer) Issue(subject string, access []Access) (Token, error) {
	now := i.now().UTC().Truncate(time.Second)
	ttl := i.lifetime()
	if access == nil {
		access = []Access{}
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return Token{}, err
	}
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    i.issuer,
			Subject:   subject,
			Audience:  jwt.ClaimStrings{i.audience},
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			NotBefore: jwt.NewNumericDate(now.Add(-10 * time.Second)),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        hex.EncodeToString(id),
		},
		Access: access,
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(i.secret)
	if err != nil {
		return Token{}, err
	}
	return Token{Value: signed, ExpiresIn: int(ttl.Seconds()), IssuedAt: now}, nil
}

func (i *Issuer) Verify(token string) (*Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(token, &c,
		func(*jwt.Token) (any, error) { return i.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(i.issuer),
		jwt.WithAudience(i.audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(5*time.Second),
		jwt.WithTimeFunc(i.now),
	)
	if err != nil {
		return nil, err
	}
	return &c, nil
}
