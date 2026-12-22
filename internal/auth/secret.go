package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
)

// GenerateSecret returns a random 256-bit robot secret.
func GenerateSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashSecret hashes a robot secret. Secrets are random 256-bit values, so a fast hash is
// enough (no password stretching needed) and keeps token requests cheap.
func HashSecret(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

func CheckSecret(hash []byte, secret string) bool {
	return subtle.ConstantTimeCompare(hash, HashSecret(secret)) == 1
}

// tempAlphabet leaves out look-alikes (0/O, 1/l/I) so a password read aloud or retyped works.
const tempAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// GenerateTempPassword returns a one-time password to hand to a new user, like
// "Kx7m-pQ2r-Vb9n-Ht4w" (about 95 bits of randomness).
func GenerateTempPassword() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	out := make([]byte, 0, 19)
	for i, c := range b {
		if i > 0 && i%4 == 0 {
			out = append(out, '-')
		}
		out = append(out, tempAlphabet[int(c)%len(tempAlphabet)])
	}
	return string(out)
}
