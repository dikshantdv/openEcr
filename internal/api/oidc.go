package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/dikshantdv/openEcr/internal/store"
)

const oidcCookie = "openecr_oidc"

// oidcClient signs users in with an OpenID Connect provider (authorization code + PKCE).
// The provider is discovered lazily so the gateway starts even if the IdP is down.
// It follows the live settings: a changed issuer, client ID or secret triggers a new discovery.
type oidcClient struct {
	s        *Server
	mu       sync.Mutex
	key      string // settings the provider below was built from
	provider *oidc.Provider
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// init returns the OAuth config and ID token verifier for the current settings.
func (o *oidcClient) init(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	oc := o.s.Settings.Get().OIDC
	key := oc.Issuer + "\x00" + oc.ClientID + "\x00" + oc.ClientSecret
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil && o.key == key {
		return o.oauth, o.verifier, nil
	}
	p, err := oidc.NewProvider(ctx, oc.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("oidc discovery: %w", err)
	}
	o.provider, o.key = p, key
	o.verifier = p.Verifier(&oidc.Config{ClientID: oc.ClientID})
	o.oauth = &oauth2.Config{
		ClientID: oc.ClientID, ClientSecret: oc.ClientSecret, Endpoint: p.Endpoint(),
		RedirectURL: o.s.oidcRedirectURL(),
		Scopes:      []string{oidc.ScopeOpenID, "profile", "email"},
	}
	return o.oauth, o.verifier, nil
}

func (s *Server) oidcRedirectURL() string { return s.Cfg.PublicURL + "/api/v1/auth/oidc/callback" }

type oidcState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Expires  int64  `json:"e"`
}

func (s *Server) signState(st oidcState) string {
	b, _ := json.Marshal(st)
	payload := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, s.Cfg.TokenSecret)
	m.Write([]byte("oidc-state:" + payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Server) readState(v string) (*oidcState, error) {
	payload, sig, ok := strings.Cut(v, ".")
	if !ok {
		return nil, errors.New("malformed state cookie")
	}
	m := hmac.New(sha256.New, s.Cfg.TokenSecret)
	m.Write([]byte("oidc-state:" + payload))
	want := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return nil, errors.New("state cookie signature mismatch")
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, err
	}
	var st oidcState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	if time.Now().Unix() > st.Expires {
		return nil, errors.New("login took too long; try again")
	}
	return &st, nil
}

func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	if !s.Settings.Get().OIDC.Ready() {
		apiError(w, http.StatusNotFound, "single sign-on is not configured")
		return
	}
	oauth, _, err := s.oidc.init(r.Context())
	if err != nil {
		s.Log.Error("oidc init failed", "err", err)
		apiError(w, http.StatusBadGateway, "identity provider unavailable")
		return
	}
	st := oidcState{State: randomToken(24), Nonce: randomToken(24), Verifier: oauth2.GenerateVerifier(),
		Expires: time.Now().Add(10 * time.Minute).Unix()}
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: s.signState(st), Path: "/api/v1/auth/oidc/",
		HttpOnly: true, Secure: s.Cfg.SecureCookies(), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.Redirect(w, r, oauth.AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier)), http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if !s.Settings.Get().OIDC.Ready() {
		apiError(w, http.StatusNotFound, "single sign-on is not configured")
		return
	}
	fail := func(msg string, err error) {
		s.Log.Warn("oidc login failed", "reason", msg, "err", err)
		http.Redirect(w, r, "/login?error="+strings.ReplaceAll(msg, " ", "+"), http.StatusFound)
	}
	oauth, verifier, err := s.oidc.init(r.Context())
	if err != nil {
		fail("identity provider unavailable", err)
		return
	}
	ck, err := r.Cookie(oidcCookie)
	if err != nil {
		fail("login session missing", err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: "", Path: "/api/v1/auth/oidc/", MaxAge: -1})
	st, err := s.readState(ck.Value)
	if err != nil {
		fail("login session invalid", err)
		return
	}
	if r.URL.Query().Get("state") != st.State {
		fail("state mismatch", nil)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		fail("provider refused: "+e, nil)
		return
	}
	tok, err := oauth.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		fail("code exchange failed", err)
		return
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		fail("no id_token", nil)
		return
	}
	idt, err := verifier.Verify(r.Context(), raw)
	if err != nil {
		fail("id_token invalid", err)
		return
	}
	if idt.Nonce != st.Nonce {
		fail("nonce mismatch", nil)
		return
	}
	var claims struct {
		Email             string `json:"email"`
		EmailVerified     *bool  `json:"email_verified"`
		PreferredUsername string `json:"preferred_username"`
	}
	if err := idt.Claims(&claims); err != nil {
		fail("claims unreadable", err)
		return
	}
	verified := claims.EmailVerified == nil || *claims.EmailVerified
	admin := verified && claims.Email != "" && slices.Contains(s.Settings.Get().OIDC.AdminEmails, strings.ToLower(claims.Email))

	u, err := s.oidcUser(r.Context(), idt.Issuer+"|"+idt.Subject, claims.PreferredUsername, claims.Email, admin)
	if err != nil {
		fail("account unavailable", err)
		return
	}
	if _, err := s.startSession(w, r, u); err != nil {
		fail("session failed", err)
		return
	}
	s.audit(r, u.Username, "login", "ui", "oidc")
	http.Redirect(w, r, "/", http.StatusFound)
}

var nonUsernameChars = regexp.MustCompile(`[^a-z0-9._-]+`)

// oidcUser finds the user linked to subject or creates one.
func (s *Server) oidcUser(ctx context.Context, subject, preferred, email string, admin bool) (*store.User, error) {
	u, err := s.Store.UserByOIDCSubject(ctx, subject)
	if err == nil {
		if u.Disabled {
			return nil, errors.New("account disabled")
		}
		if admin && !u.IsAdmin {
			if err := s.Store.UpdateUserFlags(ctx, u.ID, true, false); err != nil {
				return nil, err
			}
			u.IsAdmin = true
		}
		return u, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	base := preferred
	if base == "" {
		base, _, _ = strings.Cut(email, "@")
	}
	base = strings.Trim(nonUsernameChars.ReplaceAllString(strings.ToLower(base), "-"), "-._")
	if base == "" {
		base = "user"
	}
	if len(base) > 50 {
		base = base[:50]
	}
	name := base
	for i := 2; ; i++ {
		taken, err := s.Store.NameTaken(ctx, name)
		if err != nil {
			return nil, err
		}
		if !taken {
			break
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return s.Store.CreateUser(ctx, name, email, nil, admin, subject)
}
