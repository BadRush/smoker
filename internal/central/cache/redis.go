package cache

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	redisGenKey       = "smoker:series:gen"
	redisKeyPrefix    = "smoker:series:v"
	redisDialTimeout  = 1500 * time.Millisecond
	redisIOTimeout    = 1500 * time.Millisecond
	redisMaxIdleConns = 8
)

type redisConn struct {
	nc net.Conn
	r  *bufio.Reader
	w  *bufio.Writer
}

func (rc *redisConn) close() {
	if rc != nil && rc.nc != nil {
		_ = rc.nc.Close()
	}
}

// RedisCache implements BackendStore over a minimal, zero-dependency RESP2 client
// supporting redis:// and rediss:// URLs with optional ACL user/password and DB index.
type RedisCache struct {
	addr     string
	username string
	password string
	db       int
	useTLS   bool

	poolMu sync.Mutex
	pool   []*redisConn
	closed bool

	genMu        sync.RWMutex
	cachedGen    string
	cachedGenExp time.Time
}

// ParseAndNewRedisCache parses REDIS_URL (e.g. redis://[:pass@]redis:6379/0) and verifies PING.
func ParseAndNewRedisCache(ctx context.Context, rawURL string) (*RedisCache, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "redis" && scheme != "rediss" {
		return nil, fmt.Errorf("unsupported REDIS_URL scheme %q (expected redis or rediss)", u.Scheme)
	}
	host := u.Host
	if host == "" {
		return nil, errors.New("REDIS_URL host is empty")
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "6379")
	}

	var user, pass string
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	dbIdx := 0
	if trimmedPath := strings.TrimPrefix(strings.TrimSpace(u.Path), "/"); trimmedPath != "" {
		n, err := strconv.Atoi(trimmedPath)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid REDIS_URL db index %q", trimmedPath)
		}
		dbIdx = n
	}

	rc := &RedisCache{
		addr:     host,
		username: user,
		password: pass,
		db:       dbIdx,
		useTLS:   scheme == "rediss",
	}

	if err := rc.Ping(ctx); err != nil {
		_ = rc.Close()
		return nil, err
	}
	return rc, nil
}

func (r *RedisCache) Backend() string { return "redis" }

func (r *RedisCache) Close() error {
	r.poolMu.Lock()
	r.closed = true
	conns := r.pool
	r.pool = nil
	r.poolMu.Unlock()
	for _, c := range conns {
		c.close()
	}
	return nil
}

func (r *RedisCache) Ping(ctx context.Context) error {
	resp, err := r.do(ctx, "PING")
	if err != nil {
		return err
	}
	if strings.ToUpper(string(resp)) != "PONG" {
		return fmt.Errorf("unexpected redis PING response: %q", string(resp))
	}
	return nil
}

func (r *RedisCache) currentGen(ctx context.Context) (string, error) {
	now := time.Now()
	r.genMu.RLock()
	if r.cachedGen != "" && now.Before(r.cachedGenExp) {
		g := r.cachedGen
		r.genMu.RUnlock()
		return g, nil
	}
	r.genMu.RUnlock()

	raw, err := r.do(ctx, "GET", redisGenKey)
	if err != nil {
		return "", err
	}
	gen := strings.TrimSpace(string(raw))
	if gen == "" {
		gen = "1"
	}

	r.genMu.Lock()
	r.cachedGen = gen
	r.cachedGenExp = now.Add(2 * time.Second)
	r.genMu.Unlock()
	return gen, nil
}

func (r *RedisCache) Get(ctx context.Context, key string) ([]byte, bool) {
	val, ok, err := r.getWithErr(ctx, key)
	if err != nil || !ok {
		return nil, false
	}
	return val, true
}

func (r *RedisCache) getWithErr(ctx context.Context, key string) ([]byte, bool, error) {
	gen, err := r.currentGen(ctx)
	if err != nil {
		return nil, false, err
	}
	fullKey := redisKeyPrefix + gen + ":" + key
	raw, err := r.do(ctx, "GET", fullKey)
	if err != nil {
		return nil, false, err
	}
	if raw == nil {
		return nil, false, nil
	}
	return raw, true, nil
}

func (r *RedisCache) Set(ctx context.Context, key string, val []byte, ttl time.Duration) {
	_ = r.setWithErr(ctx, key, val, ttl)
}

func (r *RedisCache) setWithErr(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	if ttl <= 0 || len(val) == 0 {
		return nil
	}
	gen, err := r.currentGen(ctx)
	if err != nil {
		return err
	}
	fullKey := redisKeyPrefix + gen + ":" + key
	ms := ttl.Milliseconds()
	if ms < 1000 {
		ms = 1000
	}
	_, err = r.doBytes(ctx, [][]byte{
		[]byte("SET"),
		[]byte(fullKey),
		val,
		[]byte("PX"),
		[]byte(strconv.FormatInt(ms, 10)),
	})
	return err
}

func (r *RedisCache) Invalidate(ctx context.Context) {
	raw, err := r.do(ctx, "INCR", redisGenKey)
	if err != nil {
		r.genMu.Lock()
		r.cachedGen = ""
		r.cachedGenExp = time.Time{}
		r.genMu.Unlock()
		return
	}
	nextGen := strings.TrimSpace(string(raw))
	r.genMu.Lock()
	r.cachedGen = nextGen
	r.cachedGenExp = time.Now().Add(2 * time.Second)
	r.genMu.Unlock()
}

func (r *RedisCache) do(ctx context.Context, args ...string) ([]byte, error) {
	bargs := make([][]byte, len(args))
	for i, a := range args {
		bargs[i] = []byte(a)
	}
	return r.doBytes(ctx, bargs)
}

func (r *RedisCache) doBytes(ctx context.Context, args [][]byte) ([]byte, error) {
	conn, fromPool, err := r.borrowConn(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := r.execOnConn(ctx, conn, args)
	if err != nil {
		conn.close()
		// Retry once on a fresh connection if the pooled socket was stale.
		if fromPool {
			conn, _, dialErr := r.borrowFreshConn(ctx)
			if dialErr != nil {
				return nil, dialErr
			}
			resp, err = r.execOnConn(ctx, conn, args)
			if err != nil {
				conn.close()
				return nil, err
			}
			r.returnConn(conn)
			return resp, nil
		}
		return nil, err
	}
	r.returnConn(conn)
	return resp, nil
}

func (r *RedisCache) borrowConn(ctx context.Context) (*redisConn, bool, error) {
	r.poolMu.Lock()
	if r.closed {
		r.poolMu.Unlock()
		return nil, false, errors.New("redis cache closed")
	}
	if n := len(r.pool); n > 0 {
		c := r.pool[n-1]
		r.pool = r.pool[:n-1]
		r.poolMu.Unlock()
		return c, true, nil
	}
	r.poolMu.Unlock()
	c, _, err := r.borrowFreshConn(ctx)
	return c, false, err
}

func (r *RedisCache) borrowFreshConn(ctx context.Context) (*redisConn, bool, error) {
	dialer := &net.Dialer{Timeout: redisDialTimeout}
	var nc net.Conn
	var err error
	if r.useTLS {
		host, _, _ := net.SplitHostPort(r.addr)
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
		}
		nc, err = tlsDialer.DialContext(ctx, "tcp", r.addr)
	} else {
		nc, err = dialer.DialContext(ctx, "tcp", r.addr)
	}
	if err != nil {
		return nil, false, err
	}
	conn := &redisConn{
		nc: nc,
		r:  bufio.NewReaderSize(nc, 16*1024),
		w:  bufio.NewWriterSize(nc, 16*1024),
	}

	if r.password != "" {
		var authArgs [][]byte
		if r.username != "" && r.username != "default" {
			authArgs = [][]byte{[]byte("AUTH"), []byte(r.username), []byte(r.password)}
		} else {
			authArgs = [][]byte{[]byte("AUTH"), []byte(r.password)}
		}
		if _, err := r.execOnConn(ctx, conn, authArgs); err != nil {
			conn.close()
			return nil, false, fmt.Errorf("redis AUTH: %w", err)
		}
	}
	if r.db > 0 {
		if _, err := r.execOnConn(ctx, conn, [][]byte{[]byte("SELECT"), []byte(strconv.Itoa(r.db))}); err != nil {
			conn.close()
			return nil, false, fmt.Errorf("redis SELECT %d: %w", r.db, err)
		}
	}
	return conn, false, nil
}

func (r *RedisCache) returnConn(c *redisConn) {
	r.poolMu.Lock()
	if r.closed || len(r.pool) >= redisMaxIdleConns {
		r.poolMu.Unlock()
		c.close()
		return
	}
	r.pool = append(r.pool, c)
	r.poolMu.Unlock()
}

func (r *RedisCache) execOnConn(ctx context.Context, c *redisConn, args [][]byte) ([]byte, error) {
	deadline := time.Now().Add(redisIOTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.nc.SetDeadline(deadline)

	if err := writeRESPArray(c.w, args); err != nil {
		return nil, err
	}
	if err := c.w.Flush(); err != nil {
		return nil, err
	}
	return readRESPReply(c.r)
}

func writeRESPArray(w *bufio.Writer, args [][]byte) error {
	if _, err := fmt.Fprintf(w, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(w, "$%d\r\n", len(arg)); err != nil {
			return err
		}
		if _, err := w.Write(arg); err != nil {
			return err
		}
		if _, err := w.WriteString("\r\n"); err != nil {
			return err
		}
	}
	return nil
}

func readRESPReply(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if len(line) == 0 {
		return nil, errors.New("empty RESP reply")
	}
	prefix := line[0]
	body := line[1:]

	switch prefix {
	case '+', ':':
		return []byte(body), nil
	case '-':
		return nil, fmt.Errorf("redis error: %s", body)
	case '$':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, fmt.Errorf("invalid bulk length %q: %w", body, err)
		}
		if n < 0 {
			return nil, nil // Nil bulk string (cache miss)
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return buf[:n], nil
	default:
		return nil, fmt.Errorf("unsupported RESP prefix %q", prefix)
	}
}

// ResilientCache wraps a RedisCache with transparent fail-open fallback to MemoryCache
// so transient Redis restarts or disconnects never degrade Smoker availability.
type ResilientCache struct {
	redis    *RedisCache
	fallback *MemoryCache

	lastWarnUnix atomic.Int64
}

// NewResilientCache initializes Redis when redisURL is non-empty, falling back cleanly
// to MemoryCache on startup or runtime errors.
func NewResilientCache(ctx context.Context, redisURL string, mem *MemoryCache) BackendStore {
	if mem == nil {
		mem = NewMemoryCache(256, 32<<20)
	}
	trimmed := strings.TrimSpace(redisURL)
	if trimmed == "" {
		return mem
	}
	rc, err := ParseAndNewRedisCache(ctx, trimmed)
	if err != nil {
		slog.Warn("redis cache unavailable at startup; falling back to in-memory cache", "err", err)
		return mem
	}
	slog.Info("series cache connected to redis")
	return &ResilientCache{
		redis:    rc,
		fallback: mem,
	}
}

func (c *ResilientCache) Backend() string { return "redis" }

func (c *ResilientCache) Close() error {
	if c.redis != nil {
		return c.redis.Close()
	}
	return nil
}

func (c *ResilientCache) warnThrottled(op string, err error) {
	now := time.Now().Unix()
	prev := c.lastWarnUnix.Load()
	if now-prev >= 30 && c.lastWarnUnix.CompareAndSwap(prev, now) {
		slog.Warn("redis cache error; falling back to in-memory cache", "op", op, "err", err)
	}
}

func (c *ResilientCache) Get(ctx context.Context, key string) ([]byte, bool) {
	val, ok, err := c.redis.getWithErr(ctx, key)
	if err != nil {
		c.warnThrottled("get", err)
		return c.fallback.Get(ctx, key)
	}
	return val, ok
}

func (c *ResilientCache) Set(ctx context.Context, key string, val []byte, ttl time.Duration) {
	if err := c.redis.setWithErr(ctx, key, val, ttl); err != nil {
		c.warnThrottled("set", err)
		c.fallback.Set(ctx, key, val, ttl)
	}
}

func (c *ResilientCache) Invalidate(ctx context.Context) {
	c.fallback.Invalidate(ctx)
	c.redis.Invalidate(ctx)
}
