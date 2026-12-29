// Package auth holds the bearer-token check shared by the HTTP and gRPC servers.
package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"
)

var (
	ErrMissing = errors.New("Authorization header is required")
	ErrFormat  = errors.New("Invalid authorization header format")
	ErrInvalid = errors.New("Invalid token")
)

// CheckBearer validates an Authorization value of the form "Bearer <token>"
// against secret. An empty secret never matches.
func CheckBearer(header, secret string) error {
	if header == "" {
		return ErrMissing
	}
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.Contains(token, " ") {
		return ErrFormat
	}

	// Compare fixed-size digests so timing reveals neither content nor length.
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(secret))
	if secret == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		return ErrInvalid
	}
	return nil
}
