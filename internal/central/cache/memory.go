package cache

import (
	"container/list"
	"context"
	"sync"
	"sync/atomic"
	"time"
)

type memEntry struct {
	key       string
	val       []byte
	expiresAt time.Time
	gen       uint64
}

// MemoryCache is a bounded in-process LRU + TTL byte cache with O(1) generation invalidation.
type MemoryCache struct {
	maxEntries int
	maxBytes   int64
	gen        atomic.Uint64

	mu       sync.Mutex
	curBytes int64
	ll       *list.List
	items    map[string]*list.Element
}

// NewMemoryCache creates a bounded LRU+TTL in-memory cache.
func NewMemoryCache(maxEntries int, maxBytes int64) *MemoryCache {
	if maxEntries <= 0 {
		maxEntries = 256
	}
	if maxBytes <= 0 {
		maxBytes = 32 << 20
	}
	m := &MemoryCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ll:         list.New(),
		items:      make(map[string]*list.Element, maxEntries),
	}
	m.gen.Store(1)
	return m
}

func (m *MemoryCache) Backend() string { return "memory" }
func (m *MemoryCache) Close() error    { return nil }

func (m *MemoryCache) Invalidate(_ context.Context) {
	m.gen.Add(1)
	m.mu.Lock()
	m.ll.Init()
	clear(m.items)
	m.curBytes = 0
	m.mu.Unlock()
}

func (m *MemoryCache) Get(_ context.Context, key string) ([]byte, bool) {
	curGen := m.gen.Load()
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	el, ok := m.items[key]
	if !ok {
		return nil, false
	}
	ent := el.Value.(*memEntry)
	if ent.gen != curGen || !now.Before(ent.expiresAt) {
		m.removeElementLocked(el)
		return nil, false
	}
	m.ll.MoveToFront(el)
	out := make([]byte, len(ent.val))
	copy(out, ent.val)
	return out, true
}

func (m *MemoryCache) Set(_ context.Context, key string, val []byte, ttl time.Duration) {
	if ttl <= 0 || len(val) == 0 {
		return
	}
	if int64(len(val)) > m.maxBytes/2 {
		// Refuse single oversized entries so one response cannot flush the whole cache.
		return
	}

	curGen := m.gen.Load()
	cp := make([]byte, len(val))
	copy(cp, val)
	exp := time.Now().Add(ttl)

	m.mu.Lock()
	defer m.mu.Unlock()

	if el, ok := m.items[key]; ok {
		ent := el.Value.(*memEntry)
		m.curBytes -= int64(len(ent.val))
		ent.val = cp
		ent.expiresAt = exp
		ent.gen = curGen
		m.curBytes += int64(len(cp))
		m.ll.MoveToFront(el)
	} else {
		ent := &memEntry{
			key:       key,
			val:       cp,
			expiresAt: exp,
			gen:       curGen,
		}
		el = m.ll.PushFront(ent)
		m.items[key] = el
		m.curBytes += int64(len(cp))
	}

	for m.ll.Len() > m.maxEntries || m.curBytes > m.maxBytes {
		oldest := m.ll.Back()
		if oldest == nil {
			break
		}
		m.removeElementLocked(oldest)
	}
}

func (m *MemoryCache) removeElementLocked(el *list.Element) {
	m.ll.Remove(el)
	ent := el.Value.(*memEntry)
	delete(m.items, ent.key)
	m.curBytes -= int64(len(ent.val))
	if m.curBytes < 0 {
		m.curBytes = 0
	}
}
