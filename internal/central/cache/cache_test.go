package cache

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"smoker/internal/central/db"
)

func TestMemoryCacheTTLAndEvictionAndInvalidate(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryCache(2, 1024)

	m.Set(ctx, "k1", []byte("one"), time.Minute)
	m.Set(ctx, "k2", []byte("two"), time.Minute)
	if v, ok := m.Get(ctx, "k1"); !ok || string(v) != "one" {
		t.Fatalf("expected k1=one, got ok=%v val=%q", ok, v)
	}
	// k1 was touched so k2 is LRU and gets evicted when k3 arrives
	m.Set(ctx, "k3", []byte("three"), time.Minute)
	if _, ok := m.Get(ctx, "k2"); ok {
		t.Fatalf("expected k2 evicted by LRU")
	}
	if v, ok := m.Get(ctx, "k1"); !ok || string(v) != "one" {
		t.Fatalf("expected k1 retained, got ok=%v val=%q", ok, v)
	}

	// Short TTL expiry
	m.Set(ctx, "short", []byte("bye"), 25*time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	if _, ok := m.Get(ctx, "short"); ok {
		t.Fatalf("expected short-TTL entry expired")
	}

	// O(1) invalidation wipes all active entries
	m.Invalidate(ctx)
	if _, ok := m.Get(ctx, "k1"); ok {
		t.Fatalf("expected k1 invalidated")
	}
	if _, ok := m.Get(ctx, "k3"); ok {
		t.Fatalf("expected k3 invalidated")
	}
}

func TestServiceSingleflightCoalescesConcurrentLoads(t *testing.T) {
	svc := NewService(NewMemoryCache(32, 1<<20))
	var loads atomic.Int32
	gate := make(chan struct{})

	const callers = 12
	var wg sync.WaitGroup
	wg.Add(callers)
	results := make([]string, callers)
	hits := make([]bool, callers)

	for i := 0; i < callers; i++ {
		go func(idx int) {
			defer wg.Done()
			payload, hit, backend, err := svc.GetOrLoad(context.Background(), "same-key", time.Minute, func(_ context.Context) ([]byte, error) {
				loads.Add(1)
				<-gate
				return []byte(`{"ok":true}`), nil
			})
			if err != nil {
				t.Errorf("caller %d err: %v", idx, err)
				return
			}
			if backend != "memory" {
				t.Errorf("caller %d backend = %q, want memory", idx, backend)
			}
			results[idx] = string(payload)
			hits[idx] = hit
		}(i)
	}

	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()

	if got := loads.Load(); got != 1 {
		t.Fatalf("expected singleflight loader to run exactly once, ran %d times", got)
	}
	for i, r := range results {
		if r != `{"ok":true}` {
			t.Fatalf("caller %d got %q, want {\"ok\":true}", i, r)
		}
	}

	// Subsequent read hits cache directly without calling loader
	payload, hit, _, err := svc.GetOrLoad(context.Background(), "same-key", time.Minute, func(_ context.Context) ([]byte, error) {
		loads.Add(1)
		return []byte(`{"bad":true}`), nil
	})
	if err != nil || !hit || string(payload) != `{"ok":true}` || loads.Load() != 1 {
		t.Fatalf("expected direct cache hit, hit=%v payload=%q loads=%d err=%v", hit, payload, loads.Load(), err)
	}
}

func TestCanonicalKeysAndTTLForWindow(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	p1, p2 := uuid.New(), uuid.New()
	k1 := BuildBatchKey([]uuid.UUID{a, b, a}, db.SeriesWindow{RangeKey: "24h", Compact: true, ProbeIDs: []uuid.UUID{p1, p2}})
	k2 := BuildBatchKey([]uuid.UUID{b, a}, db.SeriesWindow{RangeKey: "24h", Compact: true, ProbeIDs: []uuid.UUID{p2, p1}})
	kFull := BuildBatchKey([]uuid.UUID{a, b}, db.SeriesWindow{RangeKey: "24h", Compact: false, ProbeIDs: []uuid.UUID{p1, p2}})
	if k1 != k2 {
		t.Fatalf("expected order-independent canonical batch keys to match: %q != %q", k1, k2)
	}
	if k1 == kFull {
		t.Fatalf("expected compact and full keys to differ")
	}

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if got := TTLForWindow(db.SeriesWindow{RangeKey: "1h"}, now); got != 15*time.Second {
		t.Errorf("1h TTL = %v, want 15s", got)
	}
	if got := TTLForWindow(db.SeriesWindow{RangeKey: "24h"}, now); got != 45*time.Second {
		t.Errorf("24h TTL = %v, want 45s", got)
	}
	if got := TTLForWindow(db.SeriesWindow{RangeKey: "30d"}, now); got != 120*time.Second {
		t.Errorf("30d TTL = %v, want 120s", got)
	}
	from := now.Add(-48 * time.Hour)
	to := now.Add(-24 * time.Hour)
	if got := TTLForWindow(db.SeriesWindow{From: &from, To: &to}, now); got != 5*time.Minute {
		t.Errorf("historical custom TTL = %v, want 5m", got)
	}
}

// startMockRedisServer runs a tiny in-process RESP2 server supporting PING, AUTH, SELECT, GET, SET, INCR.
func startMockRedisServer(t *testing.T, expectPass string) (addr string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock redis: %v", err)
	}

	var mu sync.Mutex
	kv := make(map[string][]byte)
	var gen int64 = 1

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				w := bufio.NewWriter(c)
				for {
					args, err := readMockRESPCommand(r)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					cmd := strings.ToUpper(string(args[0]))
					switch cmd {
					case "PING":
						_, _ = w.WriteString("+PONG\r\n")
					case "AUTH":
						if expectPass != "" && (len(args) < 2 || string(args[len(args)-1]) != expectPass) {
							_, _ = w.WriteString("-ERR invalid password\r\n")
						} else {
							_, _ = w.WriteString("+OK\r\n")
						}
					case "SELECT":
						_, _ = w.WriteString("+OK\r\n")
					case "GET":
						mu.Lock()
						v, ok := kv[string(args[1])]
						mu.Unlock()
						if !ok {
							_, _ = w.WriteString("$-1\r\n")
						} else {
							_, _ = fmt.Fprintf(w, "$%d\r\n%s\r\n", len(v), v)
						}
					case "SET":
						mu.Lock()
						kv[string(args[1])] = append([]byte(nil), args[2]...)
						mu.Unlock()
						_, _ = w.WriteString("+OK\r\n")
					case "INCR":
						mu.Lock()
						gen++
						val := strconv.FormatInt(gen, 10)
						kv[string(args[1])] = []byte(val)
						mu.Unlock()
						_, _ = fmt.Fprintf(w, ":%s\r\n", val)
					default:
						_, _ = w.WriteString("-ERR unknown command\r\n")
					}
					_ = w.Flush()
				}
			}(nc)
		}
	}()

	return ln.Addr().String(), func() { _ = ln.Close() }
}

func readMockRESPCommand(r *bufio.Reader) ([][]byte, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("bad header: %q", line)
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([][]byte, 0, n)
	for i := 0; i < n; i++ {
		lenLine, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimSpace(lenLine)
		sz, err := strconv.Atoi(strings.TrimPrefix(lenLine, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, buf[:sz])
	}
	return args, nil
}

func TestRedisCacheAndFailOpenFallback(t *testing.T) {
	addr, stop := startMockRedisServer(t, "s3cr3t")
	defer stop()

	ctx := context.Background()
	mem := NewMemoryCache(32, 1<<20)
	store := NewResilientCache(ctx, "redis://:s3cr3t@"+addr+"/2", mem)
	defer store.Close()

	if store.Backend() != "redis" {
		t.Fatalf("expected redis backend, got %q", store.Backend())
	}

	store.Set(ctx, "kA", []byte(`{"series":[1,2,3]}`), 30*time.Second)
	got, ok := store.Get(ctx, "kA")
	if !ok || string(got) != `{"series":[1,2,3]}` {
		t.Fatalf("redis get failed: ok=%v got=%q", ok, got)
	}

	// Generation invalidation hides prior entries immediately
	store.Invalidate(ctx)
	if _, ok := store.Get(ctx, "kA"); ok {
		t.Fatalf("expected kA invalidated after INCR generation bump")
	}

	// Simulate Redis crash -> ResilientCache transparently falls back to MemoryCache
	stop()
	time.Sleep(15 * time.Millisecond)
	store.Set(ctx, "fallback-key", []byte(`{"fallback":true}`), 30*time.Second)
	fb, ok := store.Get(ctx, "fallback-key")
	if !ok || string(fb) != `{"fallback":true}` {
		t.Fatalf("expected fail-open memory fallback to serve fallback-key, ok=%v got=%q", ok, fb)
	}
}
