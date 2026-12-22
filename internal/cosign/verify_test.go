package cosign

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dikshantdv/openEcr/internal/registryclient"
)

const imageDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func keyPair(t *testing.T) (*ecdsa.PrivateKey, string) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func simpleSigning(d string) []byte {
	return []byte(fmt.Sprintf(`{"critical":{"identity":{"docker-reference":"r/x"},"image":{"docker-manifest-digest":%q},"type":"cosign container image signature"},"optional":null}`, d))
}

func sign(t *testing.T, k *ecdsa.PrivateKey, payload []byte) []byte {
	h := sha256.Sum256(payload)
	sig, err := ecdsa.SignASN1(rand.Reader, k, h[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func TestVerifyPayload(t *testing.T) {
	k, pubPEM := keyPair(t)
	pub, err := ParsePublicKey(pubPEM)
	if err != nil {
		t.Fatal(err)
	}
	payload := simpleSigning(imageDigest)
	sig := sign(t, k, payload)
	if err := VerifyPayload(pub, payload, sig, imageDigest); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if VerifyPayload(pub, payload, sig, "sha256:bbbb") == nil {
		t.Fatal("signature accepted for another digest")
	}
	bad := append([]byte{}, payload...)
	bad[10] ^= 1
	if VerifyPayload(pub, bad, sig, imageDigest) == nil {
		t.Fatal("tampered payload accepted")
	}
	_, otherPEM := keyPair(t)
	other, _ := ParsePublicKey(otherPEM)
	if VerifyPayload(other, payload, sig, imageDigest) == nil {
		t.Fatal("wrong key accepted")
	}
	if _, err := ParsePublicKey("not a key"); err == nil {
		t.Fatal("garbage key parsed")
	}
}

func TestVerifierReadsSignatureTag(t *testing.T) {
	k, pubPEM := keyPair(t)
	payload := simpleSigning(imageDigest)
	ph := sha256.Sum256(payload)
	payloadDigest := "sha256:" + hex.EncodeToString(ph[:])
	sigManifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",
"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","size":2},
"layers":[{"mediaType":"application/vnd.dev.cosign.simplesigning.v1+json","digest":%q,"size":%d,"annotations":{%q:%q}}]}`,
		payloadDigest, len(payload), SignatureAnnotation, base64.StdEncoding.EncodeToString(sign(t, k, payload)))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/r/x/manifests/" + SignatureTag(imageDigest):
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.Write([]byte(sigManifest))
		case "/v2/r/x/blobs/" + payloadDigest:
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	v := NewVerifier(registryclient.New(srv.URL))
	ctx := context.Background()
	if ok, err := v.Verified(ctx, "r/x", imageDigest, pubPEM); !ok || err != nil {
		t.Fatalf("signed image: %v %v", ok, err)
	}
	if ok, err := v.Verified(ctx, "r/x", "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", pubPEM); ok || err != nil {
		t.Fatalf("unsigned image: %v %v", ok, err)
	}
	_, otherPEM := keyPair(t)
	if ok, _ := v.Verified(ctx, "r/x", imageDigest, otherPEM); ok {
		t.Fatal("verified with the wrong key")
	}
}
