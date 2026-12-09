package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"smoker/internal/central/db"
)

// BackendStore defines a pluggable byte cache (in-memory LRU or Redis).
type BackendStore interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration)
	Invalidate(ctx context.Context)
	Backend() string
	Close() error
}

type flightCall struct {
	wg  sync.WaitGroup
	val []byte
	err error
}

// Service provides anti-stampede (singleflight) TTL caching over a BackendStore.
type Service struct {
	store BackendStore

	mu      sync.Mutex
	flights map[string]*flightCall
}

// NewService wraps a BackendStore with singleflight request coalescing.
func NewService(store BackendStore) *Service {
	if store == nil {
		store = NewMemoryCache(256, 32<<20)
	}
	return &Service{
		store:   store,
		flights: make(map[string]*flightCall),
	}
}

// Backend returns the active cache backend name ("memory" or "redis").
func (s *Service) Backend() string {
	return s.store.Backend()
}

// Close releases underlying cache resources.
func (s *Service) Close() error {
	return s.store.Close()
}

// Invalidate bumps the cache generation so subsequent reads bypass older entries.
func (s *Service) Invalidate(ctx context.Context) {
	s.store.Invalidate(ctx)
}

// GetOrLoad returns cached bytes if present; otherwise coalesces concurrent misses
// under the same key via singleflight, caches the result with ±10% jittered TTL,
// and returns (payload, cacheHit, backendName, error).
func (s *Service) GetOrLoad(
	ctx context.Context,
	key string,
	ttl time.Duration,
	loader func(context.Context) ([]byte, error),
) ([]byte, bool, string, error) {
	backend := s.store.Backend()
	if val, ok := s.store.Get(ctx, key); ok {
		return val, true, backend, nil
	}

	s.mu.Lock()
	if existing, ok := s.flights[key]; ok {
		s.mu.Unlock()
		existing.wg.Wait()
		if existing.err != nil {
			return nil, false, backend, existing.err
		}
		return existing.val, true, backend, nil
	}
	call := &flightCall{}
	call.wg.Add(1)
	s.flights[key] = call
	s.mu.Unlock()

	// Detach loader cancellation from a single caller when shared, while capping execution cleanly.
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	val, err := loader(loadCtx)
	cancel()

	call.val = val
	call.err = err
	call.wg.Done()

	s.mu.Lock()
	delete(s.flights, key)
	s.mu.Unlock()

	if err != nil {
		return nil, false, backend, err
	}
	if ttl > 0 && len(val) > 0 {
		s.store.Set(ctx, key, val, jitterTTL(ttl))
	}
	return val, false, backend, nil
}

func jitterTTL(base time.Duration) time.Duration {
	if base <= 2*time.Second {
		return base
	}
	// ±10% jitter avoids synchronized expiration bursts across concurrent wallboards.
	spread := float64(base) * 0.10
	delta := (rand.Float64()*2 - 1) * spread
	out := time.Duration(float64(base) + delta)
	if out < time.Second {
		return time.Second
	}
	return out
}

// TTLForWindow selects an adaptive cache TTL based on range span and recency.
func TTLForWindow(win db.SeriesWindow, now time.Time) time.Duration {
	if win.IsCustom() {
		// Immutable historical window ending > 5m in the past can be cached aggressively.
		if win.To != nil && win.To.Before(now.Add(-5*time.Minute)) {
			return 5 * time.Minute
		}
		return 15 * time.Second
	}
	switch win.RangeKey {
	case "5m", "15m", "1h", "3h":
		return 15 * time.Second
	case "6h", "12h", "24h":
		return 45 * time.Second
	case "3d", "7d", "30d", "1y":
		return 120 * time.Second
	default:
		return 15 * time.Second
	}
}

// BuildBatchKey builds a deterministic, order-independent cache key for batch series queries.
func BuildBatchKey(targetIDs []uuid.UUID, win db.SeriesWindow) string {
	tPart := canonicalUUIDList(targetIDs)
	pPart := canonicalUUIDList(win.ProbeIDs)
	density := "full"
	if win.Compact {
		density = "compact"
	}
	winPart := windowKeyPart(win)
	raw := fmt.Sprintf("batch|d=%s|w=%s|t=%s|p=%s", density, winPart, tPart, pPart)
	return hashKey("b", raw)
}

// BuildTargetKey builds a deterministic cache key for single-target series queries (dashboard or share).
func BuildTargetKey(scope string, targetID uuid.UUID, win db.SeriesWindow) string {
	pPart := canonicalUUIDList(win.ProbeIDs)
	density := "full"
	if win.Compact {
		density = "compact"
	}
	winPart := windowKeyPart(win)
	raw := fmt.Sprintf("tgt|s=%s|d=%s|w=%s|t=%s|p=%s", scope, density, winPart, targetID.String(), pPart)
	return hashKey("t", raw)
}

func windowKeyPart(win db.SeriesWindow) string {
	if win.IsCustom() {
		return fmt.Sprintf("c:%d:%d", win.From.UTC().Unix(), win.To.UTC().Unix())
	}
	rk := strings.TrimSpace(win.RangeKey)
	if rk == "" {
		rk = "default"
	}
	return "r:" + rk
}

func canonicalUUIDList(ids []uuid.UUID) string {
	if len(ids) == 0 {
		return "*"
	}
	strs := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == uuid.Nil {
			continue
		}
		s := id.String()
		if !seen[s] {
			seen[s] = true
			strs = append(strs, s)
		}
	}
	if len(strs) == 0 {
		return "*"
	}
	sort.Strings(strs)
	return strings.Join(strs, ",")
}

func hashKey(prefix, raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return prefix + ":" + hex.EncodeToString(sum[:16])
}
