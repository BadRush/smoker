package ha

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	ModeStandalone    = "standalone"
	ModeActivePassive = "active_passive"

	RolePrimary = "primary"
	RoleStandby = "standby"

	// AdvisoryLockKey uniquely identifies the Smoker Central active-primary lease in PostgreSQL ("SMKRHA\x00\x01").
	AdvisoryLockKey int64 = 0x534D4B5248410001
	advisoryLockKey int64 = AdvisoryLockKey
)

// NormalizeMode maps HA_MODE environment strings to canonical mode values.
func NormalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "active_passive", "active-passive", "ha", "standby", "primary":
		return ModeActivePassive
	default:
		return ModeStandalone
	}
}

// RoleProvider exposes the current HA role to HTTP handlers, WebSocket Hub, and Alert Evaluator.
type RoleProvider interface {
	IsPrimary() bool
	Role() string
}

// LeaseBackend abstracts PostgreSQL recovery detection and session advisory lock management.
type LeaseBackend interface {
	AcquireOrHoldPrimary(ctx context.Context) (bool, error)
	Release(ctx context.Context)
}

// PGLeaseBackend implements LeaseBackend using a pinned pgxpool.Conn holding a PostgreSQL session advisory lock.
type PGLeaseBackend struct {
	pool    *pgxpool.Pool
	lockKey int64

	mu   sync.Mutex
	conn *pgxpool.Conn
}

func NewPGLeaseBackend(pool *pgxpool.Pool) *PGLeaseBackend {
	return &PGLeaseBackend{
		pool:    pool,
		lockKey: advisoryLockKey,
	}
}

func (b *PGLeaseBackend) releaseLocked(ctx context.Context, unlock bool) {
	if b.conn == nil {
		return
	}
	c := b.conn
	b.conn = nil
	if unlock {
		uCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_, _ = c.Exec(uCtx, `SELECT pg_advisory_unlock_all()`)
		cancel()
	}
	c.Release()
}

func (b *PGLeaseBackend) AcquireOrHoldPrimary(ctx context.Context) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.pool == nil {
		return false, fmt.Errorf("database pool is nil")
	}

	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	// Fast path: verify existing pinned lease connection is still alive, writable, and still holds
	// the advisory lock without re-calling pg_try_advisory_lock (which is re-entrant in PostgreSQL).
	if b.conn != nil {
		var inRecovery, stillLocked bool
		err := b.conn.QueryRow(qCtx, `
			SELECT pg_is_in_recovery(),
			       EXISTS (
			         SELECT 1
			         FROM pg_locks
			         WHERE pid = pg_backend_pid()
			           AND locktype = 'advisory'
			           AND objsubid = 1
			           AND granted
			           AND classid = (($1::bigint >> 32) & 4294967295)::oid
			           AND objid = ($1::bigint & 4294967295)::oid
			       )
		`, b.lockKey).Scan(&inRecovery, &stillLocked)
		if err != nil {
			b.releaseLocked(ctx, false)
			return false, err
		}
		if inRecovery || !stillLocked {
			b.releaseLocked(ctx, stillLocked)
			return false, nil
		}
		return true, nil
	}

	// Acquire a dedicated connection so the PostgreSQL session-level advisory lock stays bound to it.
	conn, err := b.pool.Acquire(qCtx)
	if err != nil {
		return false, err
	}
	var inRecovery bool
	if err := conn.QueryRow(qCtx, `SELECT pg_is_in_recovery()`).Scan(&inRecovery); err != nil {
		conn.Release()
		return false, err
	}
	if inRecovery {
		conn.Release()
		return false, nil
	}
	var locked bool
	if err := conn.QueryRow(qCtx, `SELECT pg_try_advisory_lock($1)`, b.lockKey).Scan(&locked); err != nil {
		conn.Release()
		return false, err
	}
	if !locked {
		conn.Release()
		return false, nil
	}
	b.conn = conn
	return true, nil
}

func (b *PGLeaseBackend) Release(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.releaseLocked(ctx, true)
}

// Coordinator manages single-active Primary/Standby role transitions for Smoker Central.
type Coordinator struct {
	mode         string
	backend      LeaseBackend
	pollInterval time.Duration

	primary atomic.Bool

	cbMu      sync.RWMutex
	onPromote func(context.Context) error
	onDemote  func()
}

func NewCoordinator(mode string, backend LeaseBackend) *Coordinator {
	norm := NormalizeMode(mode)
	c := &Coordinator{
		mode:         norm,
		backend:      backend,
		pollInterval: 2 * time.Second,
	}
	if norm == ModeStandalone {
		c.primary.Store(true)
	}
	return c
}

func (c *Coordinator) Mode() string {
	return c.mode
}

func (c *Coordinator) AdvisoryLockKeyHex() string {
	return fmt.Sprintf("0x%016X", AdvisoryLockKey)
}

func (c *Coordinator) IsPrimary() bool {
	if c == nil {
		return true
	}
	return c.primary.Load()
}

func (c *Coordinator) Role() string {
	if c.IsPrimary() {
		return RolePrimary
	}
	return RoleStandby
}

// SetPollInterval overrides the active-passive lease check interval (primarily for tests).
func (c *Coordinator) SetPollInterval(d time.Duration) {
	if d > 0 {
		c.pollInterval = d
	}
}

// SetCallbacks registers lifecycle hooks executed during Standby->Primary promotion and Primary->Standby demotion.
func (c *Coordinator) SetCallbacks(onPromote func(context.Context) error, onDemote func()) {
	c.cbMu.Lock()
	c.onPromote = onPromote
	c.onDemote = onDemote
	c.cbMu.Unlock()
}

// EvaluateOnce probes the underlying lease backend and applies any Primary/Standby state transition.
func (c *Coordinator) EvaluateOnce(ctx context.Context) error {
	if c.mode == ModeStandalone {
		c.primary.Store(true)
		return nil
	}
	if c.backend == nil {
		c.demoteIfPrimary()
		return fmt.Errorf("ha lease backend is nil")
	}

	acquired, err := c.backend.AcquireOrHoldPrimary(ctx)
	if err != nil {
		c.demoteIfPrimary()
		return err
	}

	wasPrimary := c.primary.Load()
	if acquired && !wasPrimary {
		c.cbMu.RLock()
		promoteFn := c.onPromote
		c.cbMu.RUnlock()

		if promoteFn != nil {
			if pErr := promoteFn(ctx); pErr != nil {
				c.backend.Release(ctx)
				return fmt.Errorf("ha promote hook failed: %w", pErr)
			}
		}
		c.primary.Store(true)
		slog.Info("ha coordinator transitioned to primary")
		return nil
	}

	if !acquired && wasPrimary {
		c.demoteIfPrimary()
	}
	return nil
}

func (c *Coordinator) demoteIfPrimary() {
	if c.primary.Swap(false) {
		slog.Warn("ha coordinator demoted to standby")
		c.cbMu.RLock()
		demoteFn := c.onDemote
		c.cbMu.RUnlock()
		if demoteFn != nil {
			demoteFn()
		}
	}
}

// Run continuously monitors the active-passive PostgreSQL lease until ctx is cancelled.
func (c *Coordinator) Run(ctx context.Context) {
	if c.mode == ModeStandalone {
		<-ctx.Done()
		return
	}

	ticker := time.NewTicker(c.pollInterval)
	defer ticker.Stop()
	defer func() {
		c.demoteIfPrimary()
		if c.backend != nil {
			c.backend.Release(context.Background())
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.EvaluateOnce(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("ha lease check failed", "role", c.Role(), "err", err)
			}
		}
	}
}
