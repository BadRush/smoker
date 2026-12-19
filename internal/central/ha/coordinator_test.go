package ha

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

type fakeLeaseBackend struct {
	mu       sync.Mutex
	acquired bool
	err      error
	releases int
}

func (f *fakeLeaseBackend) AcquireOrHoldPrimary(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acquired, f.err
}

func (f *fakeLeaseBackend) Release(context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases++
}

func TestCoordinatorStandaloneAlwaysPrimary(t *testing.T) {
	t.Parallel()
	c := NewCoordinator(ModeStandalone, nil)
	if !c.IsPrimary() || c.Role() != RolePrimary {
		t.Fatalf("standalone coordinator must always be primary, got role=%s", c.Role())
	}
	if err := c.EvaluateOnce(context.Background()); err != nil {
		t.Fatalf("EvaluateOnce standalone unexpected error: %v", err)
	}
}

func TestCoordinatorActivePassiveTransitionsAndFencing(t *testing.T) {
	t.Parallel()
	backend := &fakeLeaseBackend{acquired: false}
	c := NewCoordinator(ModeActivePassive, backend)

	var promoteCalls atomic.Int32
	var demoteCalls atomic.Int32
	var promoteErr error

	c.SetCallbacks(func(context.Context) error {
		promoteCalls.Add(1)
		return promoteErr
	}, func() {
		demoteCalls.Add(1)
	})

	// 1. Boots in Standby when DB is in recovery or lease is held by another node.
	if c.IsPrimary() || c.Role() != RoleStandby {
		t.Fatalf("expected initial standby role, got %s", c.Role())
	}
	if err := c.EvaluateOnce(context.Background()); err != nil {
		t.Fatalf("EvaluateOnce(standby) unexpected err: %v", err)
	}
	if c.IsPrimary() || promoteCalls.Load() != 0 {
		t.Fatalf("must stay standby while backend returns acquired=false")
	}

	// 2. If onPromote fails, stays standby and releases lock so next tick can retry cleanly.
	backend.mu.Lock()
	backend.acquired = true
	backend.mu.Unlock()
	promoteErr = errors.New("warm cache failed")

	if err := c.EvaluateOnce(context.Background()); err == nil {
		t.Fatalf("expected error when onPromote fails")
	}
	if c.IsPrimary() || backend.releases != 1 {
		t.Fatalf("failed promote must remain standby and release lease (primary=%v releases=%d)", c.IsPrimary(), backend.releases)
	}

	// 3. Successful promotion transitions Standby -> Primary and invokes onPromote once.
	promoteErr = nil
	if err := c.EvaluateOnce(context.Background()); err != nil {
		t.Fatalf("EvaluateOnce(promote) failed: %v", err)
	}
	if !c.IsPrimary() || c.Role() != RolePrimary || promoteCalls.Load() != 2 {
		t.Fatalf("expected primary after promote, got role=%s promoteCalls=%d", c.Role(), promoteCalls.Load())
	}

	// 4. Subsequent primary heartbeats do not re-run onPromote.
	if err := c.EvaluateOnce(context.Background()); err != nil {
		t.Fatalf("EvaluateOnce(hold) failed: %v", err)
	}
	if promoteCalls.Load() != 2 || demoteCalls.Load() != 0 {
		t.Fatalf("unexpected hook counts while holding primary: promote=%d demote=%d", promoteCalls.Load(), demoteCalls.Load())
	}

	// 5. DB disconnect / lease loss immediately demotes Primary -> Standby and fires onDemote.
	backend.mu.Lock()
	backend.err = errors.New("connection reset")
	backend.mu.Unlock()

	if err := c.EvaluateOnce(context.Background()); err == nil {
		t.Fatalf("expected error on backend failure")
	}
	if c.IsPrimary() || c.Role() != RoleStandby || demoteCalls.Load() != 1 {
		t.Fatalf("expected immediate demotion to standby, role=%s demoteCalls=%d", c.Role(), demoteCalls.Load())
	}
}
