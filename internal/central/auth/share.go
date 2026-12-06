package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	shareTokenVersion    = 1
	shareKeyDomainPrefix = "smoker-share-token-v1:"
)

var (
	ErrInvalidShareToken = errors.New("invalid share token")
	ErrExpiredShareToken = errors.New("share token expired")
)

// ShareTokenClaims represents the signed payload of an isolated read-only single-target share link.
type ShareTokenClaims struct {
	Version   int       `json:"v"`
	TargetID  uuid.UUID `json:"tid"`
	ExpiresAt int64     `json:"exp,omitempty"`  // Unix seconds; 0 means never expires
	FromSec   int64     `json:"from,omitempty"` // Optional initial historical window start (unix sec)
	ToSec     int64     `json:"to,omitempty"`   // Optional initial historical window end (unix sec)
}

func deriveShareKey(jwtSecret string) []byte {
	sum := sha256.Sum256([]byte(shareKeyDomainPrefix + jwtSecret))
	return sum[:]
}

// SignShareToken signs a domain-separated HMAC-SHA256 compact token scoped to a single TargetID.
func SignShareToken(jwtSecret string, claims ShareTokenClaims) (string, error) {
	if strings.TrimSpace(jwtSecret) == "" {
		return "", fmt.Errorf("signing secret required")
	}
	if claims.TargetID == uuid.Nil {
		return "", fmt.Errorf("target_id required")
	}
	claims.Version = shareTokenVersion
	if claims.ExpiresAt < 0 {
		claims.ExpiresAt = 0
	}
	if claims.FromSec > 0 || claims.ToSec > 0 {
		if claims.FromSec <= 0 || claims.ToSec <= claims.FromSec {
			return "", fmt.Errorf("invalid share window bounds")
		}
	}

	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)

	mac := hmac.New(sha256.New, deriveShareKey(jwtSecret))
	_, _ = mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

// VerifyShareToken verifies a signed share token's signature, structure, and expiration.
func VerifyShareToken(jwtSecret, token string, now time.Time) (ShareTokenClaims, error) {
	var zero ShareTokenClaims
	token = strings.TrimSpace(token)
	if strings.TrimSpace(jwtSecret) == "" || token == "" || len(token) > 1024 {
		return zero, ErrInvalidShareToken
	}

	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return zero, ErrInvalidShareToken
	}

	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return zero, ErrInvalidShareToken
	}

	mac := hmac.New(sha256.New, deriveShareKey(jwtSecret))
	_, _ = mac.Write([]byte(parts[0]))
	wantSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, wantSig) {
		return zero, ErrInvalidShareToken
	}

	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, ErrInvalidShareToken
	}
	var claims ShareTokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return zero, ErrInvalidShareToken
	}
	if claims.Version != shareTokenVersion || claims.TargetID == uuid.Nil {
		return zero, ErrInvalidShareToken
	}
	if claims.ExpiresAt > 0 && now.UTC().Unix() >= claims.ExpiresAt {
		return zero, ErrExpiredShareToken
	}
	if (claims.FromSec > 0 || claims.ToSec > 0) && (claims.FromSec <= 0 || claims.ToSec <= claims.FromSec) {
		claims.FromSec = 0
		claims.ToSec = 0
	}
	return claims, nil
}
