// Package cosign verifies key-based cosign signatures stored with the tag scheme
// (<repo>:sha256-<hex>.sig), the format `cosign sign --key` writes with
// --registry-referrers-mode=legacy and cosign 2.x by default.
package cosign

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dikshantdv/openEcr/internal/registryclient"
)

const (
	SignatureAnnotation = "dev.cosignproject.cosign/signature"
	maxPayload          = 1 << 20
)

// SignatureTag returns the tag cosign stores the signature of digest under.
func SignatureTag(digest string) string { return strings.Replace(digest, ":", "-", 1) + ".sig" }

func ParsePublicKey(pemText string) (crypto.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("public key is not PEM")
	}
	return x509.ParsePKIXPublicKey(block.Bytes)
}

// VerifyPayload checks one signature over a simple-signing payload and that the payload
// names digest.
func VerifyPayload(pub crypto.PublicKey, payload, sig []byte, digest string) error {
	h := sha256.Sum256(payload)
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if !ecdsa.VerifyASN1(k, h[:], sig) {
			return errors.New("bad signature")
		}
	case ed25519.PublicKey:
		if !ed25519.Verify(k, payload, sig) {
			return errors.New("bad signature")
		}
	case *rsa.PublicKey:
		if rsa.VerifyPKCS1v15(k, crypto.SHA256, h[:], sig) != nil && rsa.VerifyPSS(k, crypto.SHA256, h[:], sig, nil) != nil {
			return errors.New("bad signature")
		}
	default:
		return fmt.Errorf("unsupported key type %T", pub)
	}
	var p struct {
		Critical struct {
			Image struct {
				Digest string `json:"docker-manifest-digest"`
			} `json:"image"`
			Type string `json:"type"`
		} `json:"critical"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("payload: %w", err)
	}
	if p.Critical.Image.Digest != digest {
		return fmt.Errorf("signature is for %s, not %s", p.Critical.Image.Digest, digest)
	}
	return nil
}

type cacheEntry struct {
	ok  bool
	exp time.Time
}

// Verifier checks images against a project's public key, caching results briefly.
type Verifier struct {
	Registry *registryclient.Client
	mu       sync.Mutex
	cache    map[string]cacheEntry
}

func NewVerifier(rc *registryclient.Client) *Verifier {
	return &Verifier{Registry: rc, cache: map[string]cacheEntry{}}
}

// Verified reports whether repo@digest carries a valid signature by publicKeyPEM.
func (v *Verifier) Verified(ctx context.Context, repo, digest, publicKeyPEM string) (bool, error) {
	kh := sha256.Sum256([]byte(publicKeyPEM))
	key := repo + "|" + digest + "|" + string(kh[:8])
	v.mu.Lock()
	if e, ok := v.cache[key]; ok && time.Now().Before(e.exp) {
		v.mu.Unlock()
		return e.ok, nil
	}
	v.mu.Unlock()

	ok, err := v.verify(ctx, repo, digest, publicKeyPEM)
	if err != nil {
		return false, err
	}
	ttl := 30 * time.Second
	if ok {
		ttl = 5 * time.Minute
	}
	v.mu.Lock()
	if len(v.cache) > 10000 {
		v.cache = map[string]cacheEntry{}
	}
	v.cache[key] = cacheEntry{ok: ok, exp: time.Now().Add(ttl)}
	v.mu.Unlock()
	return ok, nil
}

func (v *Verifier) verify(ctx context.Context, repo, digest, publicKeyPEM string) (bool, error) {
	pub, err := ParsePublicKey(publicKeyPEM)
	if err != nil {
		return false, fmt.Errorf("project public key: %w", err)
	}
	_, _, body, err := v.Registry.GetManifest(ctx, repo, SignatureTag(digest))
	if errors.Is(err, registryclient.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var m struct {
		Layers []struct {
			Digest      string            `json:"digest"`
			Annotations map[string]string `json:"annotations"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return false, nil
	}
	for _, l := range m.Layers {
		sigB64 := l.Annotations[SignatureAnnotation]
		if sigB64 == "" {
			continue
		}
		sig, err := base64.StdEncoding.DecodeString(sigB64)
		if err != nil {
			continue
		}
		payload, err := v.Registry.GetBlob(ctx, repo, l.Digest, maxPayload)
		if err != nil {
			continue
		}
		if VerifyPayload(pub, payload, sig, digest) == nil {
			return true, nil
		}
	}
	return false, nil
}
