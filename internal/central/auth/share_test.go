package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestShareTokenSignVerifyRoundTrip(t *testing.T) {
	secret := "super-secret-jwt-signing-key-for-tests"
	tid := uuid.New()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	tok, err := SignShareToken(secret, ShareTokenClaims{
		TargetID:  tid,
		ExpiresAt: now.Add(7 * 24 * time.Hour).Unix(),
		FromSec:   now.Add(-2 * time.Hour).Unix(),
		ToSec:     now.Add(-1 * time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("SignShareToken failed: %v", err)
	}
	if strings.Count(tok, ".") != 1 {
		t.Fatalf("expected compact 2-part token, got %q", tok)
	}

	claims, err := VerifyShareToken(secret, tok, now.Add(1*time.Hour))
	if err != nil {
		t.Fatalf("VerifyShareToken failed: %v", err)
	}
	if claims.TargetID != tid {
		t.Fatalf("TargetID = %s, want %s", claims.TargetID, tid)
	}
	if claims.FromSec != now.Add(-2*time.Hour).Unix() || claims.ToSec != now.Add(-1*time.Hour).Unix() {
		t.Fatalf("window mismatch: got [%d, %d]", claims.FromSec, claims.ToSec)
	}
}

func TestShareTokenExpirationAndNeverExpires(t *testing.T) {
	secret := "super-secret-jwt-signing-key-for-tests"
	tid := uuid.New()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	expiring, err := SignShareToken(secret, ShareTokenClaims{
		TargetID:  tid,
		ExpiresAt: now.Add(24 * time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("SignShareToken failed: %v", err)
	}

	if _, err := VerifyShareToken(secret, expiring, now.Add(24*time.Hour)); !errors.Is(err, ErrExpiredShareToken) {
		t.Fatalf("expected ErrExpiredShareToken at expiry boundary, got %v", err)
	}

	neverExp, err := SignShareToken(secret, ShareTokenClaims{
		TargetID:  tid,
		ExpiresAt: 0,
	})
	if err != nil {
		t.Fatalf("SignShareToken never-exp failed: %v", err)
	}
	if _, err := VerifyShareToken(secret, neverExp, now.Add(365*10*24*time.Hour)); err != nil {
		t.Fatalf("never-expiring share token should verify far in the future, got %v", err)
	}
}

func TestShareTokenTamperAndDomainSeparation(t *testing.T) {
	secret := "super-secret-jwt-signing-key-for-tests"
	tid := uuid.New()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	tok, err := SignShareToken(secret, ShareTokenClaims{
		TargetID:  tid,
		ExpiresAt: now.Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("SignShareToken failed: %v", err)
	}

	// Wrong secret
	if _, err := VerifyShareToken("different-secret-key-value", tok, now); !errors.Is(err, ErrInvalidShareToken) {
		t.Fatalf("expected ErrInvalidShareToken for wrong secret, got %v", err)
	}

	// Tampered payload/signature
	tampered := "A" + tok[1:]
	if tampered == tok {
		tampered = "B" + tok[1:]
	}
	if _, err := VerifyShareToken(secret, tampered, now); !errors.Is(err, ErrInvalidShareToken) {
		t.Fatalf("expected ErrInvalidShareToken for tampered token, got %v", err)
	}

	// Domain separation: admin session JWT must NOT validate as share token and share token must NOT validate as session JWT
	sessionJWT, err := SignSessionToken(secret, "admin", time.Hour, now)
	if err != nil {
		t.Fatalf("SignSessionToken failed: %v", err)
	}
	if _, err := VerifyShareToken(secret, sessionJWT, now); !errors.Is(err, ErrInvalidShareToken) {
		t.Fatalf("session JWT must be rejected by VerifyShareToken, got %v", err)
	}
	if _, err := VerifySessionToken(secret, tok); err == nil {
		t.Fatalf("share token must be rejected by VerifySessionToken")
	}
}
