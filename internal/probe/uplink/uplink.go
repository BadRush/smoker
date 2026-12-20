package uplink

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"smoker/internal/probe/buffer"
	"smoker/internal/probe/clock"
	"smoker/internal/probe/config"
	"smoker/internal/probe/engine"
	"smoker/internal/protocol"
)

type Client struct {
	cfg       config.ProbeConfig
	buf       *buffer.SQLiteBuffer
	clk       *clock.Tracker
	scheduler *engine.Scheduler

	liveCh chan protocol.SampleRecord
	mtrCh  chan protocol.MTRResultPayload

	connMu   sync.RWMutex
	conn     *websocket.Conn
	writeMu  sync.Mutex
	pingSeq  atomic.Int64
	pingSend sync.Map // int64 -> int64 (t1Ns)
	ackWait  sync.Map // batchID -> chan struct{}
	loopWG   sync.WaitGroup
	mtrWG    sync.WaitGroup
}

func NewClient(cfg config.ProbeConfig, buf *buffer.SQLiteBuffer, clk *clock.Tracker) *Client {
	return &Client{
		cfg:    cfg,
		buf:    buf,
		clk:    clk,
		liveCh: make(chan protocol.SampleRecord, 4096),
		mtrCh:  make(chan protocol.MTRResultPayload, 64),
	}
}

func (c *Client) SetScheduler(s *engine.Scheduler) {
	c.scheduler = s
}

func (c *Client) EnqueueSample(rec protocol.SampleRecord) {
	select {
	case c.liveCh <- rec:
	default:
		// If channel is full under extreme load, persist single sample immediately
		_ = c.buf.EnqueueSamples(context.Background(), []protocol.SampleRecord{rec})
	}
}

func (c *Client) proberOptions() engine.ProberOptions {
	return engine.ProberOptions{
		SourceIP4: c.cfg.SourceIP4,
		SourceIP6: c.cfg.SourceIP6,
	}
}

func (c *Client) TriggerAutoMTR(targetID, host, probeType, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	hops, err := engine.RunMTRWithOptions(ctx, host, strings.HasSuffix(probeType, "6"), c.proberOptions())
	if err != nil {
		slog.Warn("auto mtr failed", "target_id", targetID, "host", host, "reason", reason, "err", err)
		return err
	}
	if hops == nil {
		hops = []protocol.MTRHop{}
	}
	if reason != "auto_latency" {
		reason = "auto_loss"
	}
	res := protocol.MTRResultPayload{
		BatchID:       uuid.NewString(),
		TargetID:      targetID,
		CapturedAtNs:  c.clk.AdjustedNowUnixNs(),
		TriggerReason: reason,
		Hops:          hops,
	}
	select {
	case c.mtrCh <- res:
	default:
		_ = c.buf.EnqueueMTR(context.Background(), res)
	}
	return nil
}

func (c *Client) Run(ctx context.Context) {
	startLoop := func(fn func(context.Context)) {
		c.loopWG.Add(1)
		go func() {
			defer c.loopWG.Done()
			fn(ctx)
		}()
	}
	startLoop(c.batchFlusherLoop)
	startLoop(c.mtrLoop)
	startLoop(c.backfillLoop)
	startLoop(c.retentionLoop)

	defer func() {
		done := make(chan struct{})
		go func() {
			c.loopWG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			slog.Warn("uplink loop shutdown timed out")
		}
		mtrDone := make(chan struct{})
		go func() {
			c.mtrWG.Wait()
			close(mtrDone)
		}()
		select {
		case <-mtrDone:
		case <-time.After(2 * time.Second):
		}
	}()

	urls := c.centralURLs()
	urlIdx := 0
	triedInRound := 0
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		targetURL := urls[urlIdx]
		started := time.Now()
		err := c.connectAndServeURL(ctx, targetURL)
		if ctx.Err() != nil {
			return
		}
		// Reset backoff whenever a session remained stable, avoiding permanent 30s delays after recovery.
		if time.Since(started) >= 10*time.Second {
			backoff = time.Second
			triedInRound = 0
		}

		var wait time.Duration
		if len(urls) > 1 {
			urlIdx = (urlIdx + 1) % len(urls)
			triedInRound++
			if triedInRound < len(urls) {
				wait = 500 * time.Millisecond
			} else {
				triedInRound = 0
				wait = addJitter(backoff)
				backoff = min(backoff*2, 30*time.Second)
			}
		} else {
			wait = addJitter(backoff)
			backoff = min(backoff*2, 30*time.Second)
		}

		if err != nil {
			slog.Warn("uplink disconnected", "url", targetURL, "next_url", urls[urlIdx], "err", err, "retry_in", wait.String())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (c *Client) centralURLs() []string {
	if len(c.cfg.CentralURLs) > 0 {
		return c.cfg.CentralURLs
	}
	if strings.TrimSpace(c.cfg.CentralURL) != "" {
		return []string{strings.TrimSpace(c.cfg.CentralURL)}
	}
	return nil
}

func addJitter(base time.Duration) time.Duration {
	if base <= 0 {
		return time.Second
	}
	// +/-20% jitter avoids synchronized thundering-herd reconnects across probe fleets on Central failover.
	spread := int64(base) / 5
	if spread <= 0 {
		return base
	}
	offset := rand.Int64N(spread*2+1) - spread
	return time.Duration(int64(base) + offset)
}

// DetectPrimaryOutboundIP resolves the probe's active outbound IP address.
// Explicit SOURCE_IP / SOURCE_IP4 / SOURCE_IP6 takes precedence; otherwise it performs
// a pure local kernel route lookup via UDP dial (no packets transmitted) with interface fallback.
func DetectPrimaryOutboundIP(src4, src6 net.IP) string {
	if src4 != nil && !src4.IsLoopback() && !src4.IsUnspecified() {
		return src4.String()
	}
	if src6 != nil && !src6.IsLoopback() && !src6.IsUnspecified() {
		return src6.String()
	}
	for _, target := range []string{"1.1.1.1:53", "8.8.8.8:53"} {
		conn, err := net.DialTimeout("udp4", target, 200*time.Millisecond)
		if err == nil {
			localAddr, ok := conn.LocalAddr().(*net.UDPAddr)
			_ = conn.Close()
			if ok && localAddr != nil && localAddr.IP != nil && !localAddr.IP.IsLoopback() && !localAddr.IP.IsUnspecified() {
				return localAddr.IP.String()
			}
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallbackV6 string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				return v4.String()
			}
			if fallbackV6 == "" {
				fallbackV6 = ip.String()
			}
		}
	}
	return fallbackV6
}

func (c *Client) connectAndServeURL(parentCtx context.Context, targetURL string) error {
	dialCtx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+c.cfg.ProbeToken)

	dialOpts := &websocket.DialOptions{
		HTTPHeader:           headers,
		CompressionMode:      websocket.CompressionNoContextTakeover,
		CompressionThreshold: 512,
	}
	if c.cfg.TLSSkipVerify {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- explicit opt-in for private internal TLS
		dialOpts.HTTPClient = &http.Client{Transport: tr}
	}

	conn, resp, err := websocket.Dial(dialCtx, targetURL, dialOpts)
	if err != nil {
		if resp != nil {
			slog.Warn("uplink ws handshake rejected", "status", resp.StatusCode, "url", targetURL)
		}
		return err
	}
	conn.SetReadLimit(8 << 20)

	c.setConn(conn)
	defer func() {
		c.clearConn(conn)
		c.pingSend.Range(func(k, _ any) bool {
			c.pingSend.Delete(k)
			return true
		})
		_ = conn.Close(websocket.StatusNormalClosure, "bye")
	}()

	slog.Info("connected to smoker central", "url", targetURL)

	hostname, _ := os.Hostname()
	sourceIP := DetectPrimaryOutboundIP(c.cfg.SourceIP4, c.cfg.SourceIP6)
	_ = c.writeFrame(parentCtx, conn, protocol.MsgHello, protocol.HelloPayload{
		AgentVersion: c.cfg.AgentVersion,
		Hostname:     hostname,
		SourceIP:     sourceIP,
	})
	c.sendClockPing(parentCtx, conn)

	subCtx, cancelSub := context.WithCancel(parentCtx)
	defer cancelSub()

	go func() {
		hbTicker := time.NewTicker(10 * time.Second)
		pingTicker := time.NewTicker(20 * time.Second)
		clkTicker := time.NewTicker(30 * time.Second)
		defer hbTicker.Stop()
		defer pingTicker.Stop()
		defer clkTicker.Stop()

		for {
			select {
			case <-subCtx.Done():
				return
			case <-pingTicker.C:
				pCtx, pCancel := context.WithTimeout(subCtx, 8*time.Second)
				pErr := conn.Ping(pCtx)
				pCancel()
				if pErr != nil {
					slog.Warn("uplink websocket keepalive failed", "err", pErr)
					cancelSub()
					return
				}
			case <-clkTicker.C:
				c.sendClockPing(subCtx, conn)
			case <-hbTicker.C:
				backlog := c.buf.CachedSampleCount()
				if err := c.writeFrame(subCtx, conn, protocol.MsgHeartbeat, protocol.HeartbeatPayload{
					PendingBacklog: backlog,
					ClockOffsetMs:  c.clk.OffsetMs(),
					AgentVersion:   c.cfg.AgentVersion,
					SourceIP:       DetectPrimaryOutboundIP(c.cfg.SourceIP4, c.cfg.SourceIP6),
				}); err != nil {
					cancelSub()
					return
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(subCtx)
		if err != nil {
			return err
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		c.handleCentralMessage(parentCtx, env)
	}
}

func (c *Client) handleCentralMessage(ctx context.Context, env protocol.Envelope) {
	switch env.Type {
	case protocol.MsgClockPong:
		var p protocol.ClockPongPayload
		if json.Unmarshal(env.Payload, &p) == nil {
			t4 := time.Now().UTC().UnixNano()
			if t1Val, ok := c.pingSend.LoadAndDelete(p.Seq); ok {
				t1 := t1Val.(int64)
				c.clk.Record(t1, p.T2, p.T3, t4)
			}
		}

	case protocol.MsgConfigSync:
		var syncCfg protocol.ConfigSyncPayload
		if json.Unmarshal(env.Payload, &syncCfg) == nil {
			if err := config.SaveSnapshot(c.cfg.DataDir, syncCfg); err != nil {
				slog.Warn("save config snapshot failed", "err", err)
			}
			if c.scheduler != nil {
				c.scheduler.ApplyConfig(ctx, syncCfg.Targets)
			}
			slog.Info("applied config sync", "version", syncCfg.ConfigVersion, "targets", len(syncCfg.Targets))
		}

	case protocol.MsgAck:
		var ack protocol.AckPayload
		if json.Unmarshal(env.Payload, &ack) == nil {
			if chVal, ok := c.ackWait.LoadAndDelete(ack.BatchID); ok {
				close(chVal.(chan struct{}))
			}
		}

	case protocol.MsgRunMTR:
		var req protocol.RunMTRPayload
		if json.Unmarshal(env.Payload, &req) == nil {
			c.mtrWG.Add(1)
			go func(r protocol.RunMTRPayload) {
				defer c.mtrWG.Done()
				c.runOnDemandMTR(r)
			}(req)
		}
	}
}

func (c *Client) runOnDemandMTR(req protocol.RunMTRPayload) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	hops, err := engine.RunMTRWithOptions(ctx, req.Host, strings.HasSuffix(req.ProbeType, "6"), c.proberOptions())
	if hops == nil {
		hops = []protocol.MTRHop{}
	}
	res := protocol.MTRResultPayload{
		BatchID:       uuid.NewString(),
		RequestID:     req.RequestID,
		TargetID:      req.TargetID,
		CapturedAtNs:  c.clk.AdjustedNowUnixNs(),
		TriggerReason: "manual",
		Hops:          hops,
	}
	if err != nil {
		slog.Warn("manual mtr failed", "target_id", req.TargetID, "host", req.Host, "err", err)
		res.Error = err.Error()
	}
	select {
	case c.mtrCh <- res:
	default:
		_ = c.buf.EnqueueMTR(context.Background(), res)
	}
}

func (c *Client) persistSamplesBestEffort(parent context.Context, samples []protocol.SampleRecord) {
	if len(samples) == 0 {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
	defer cancel()
	if err := c.buf.EnqueueSamples(saveCtx, samples); err != nil {
		slog.Error("enqueue samples to sqlite buffer failed", "count", len(samples), "err", err)
	}
}

func (c *Client) persistMTRBestEffort(parent context.Context, res protocol.MTRResultPayload) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
	defer cancel()
	if err := c.buf.EnqueueMTR(saveCtx, res); err != nil {
		slog.Error("enqueue mtr to sqlite buffer failed", "target_id", res.TargetID, "err", err)
	}
}

// DrainAndFlush persists any remaining queued live samples and MTR payloads after workers stop.
func (c *Client) DrainAndFlush() {
	var samples []protocol.SampleRecord
	for {
		select {
		case rec := <-c.liveCh:
			samples = append(samples, rec)
		default:
			goto flushSamples
		}
	}
flushSamples:
	if len(samples) > 0 {
		c.persistSamplesBestEffort(context.Background(), samples)
	}
	for {
		select {
		case res := <-c.mtrCh:
			c.persistMTRBestEffort(context.Background(), res)
		default:
			return
		}
	}
}

func (c *Client) batchFlusherLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	batch := make([]protocol.SampleRecord, 0, 128)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		toSend := append([]protocol.SampleRecord(nil), batch...)
		batch = batch[:0]

		conn := c.getConn()
		if conn == nil {
			c.persistSamplesBestEffort(ctx, toSend)
			return
		}

		backlog := c.buf.CachedSampleCount()
		batchID := uuid.NewString()
		if !c.sendBatchAwaitAck(ctx, conn, protocol.MsgSamplesLive, protocol.SamplesBatchPayload{
			BatchID:       batchID,
			BacklogCount:  backlog,
			ClockOffsetMs: c.clk.OffsetMs(),
			Samples:       toSend,
		}, 4*time.Second) {
			c.persistSamplesBestEffort(ctx, toSend)
		}
	}

	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case rec := <-c.liveCh:
					batch = append(batch, rec)
				default:
					goto doneDrain
				}
			}
		doneDrain:
			c.persistSamplesBestEffort(ctx, batch)
			return
		case rec := <-c.liveCh:
			batch = append(batch, rec)
			if len(batch) >= 100 {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (c *Client) mtrLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case res := <-c.mtrCh:
					c.persistMTRBestEffort(ctx, res)
				default:
					return
				}
			}
		case res := <-c.mtrCh:
			conn := c.getConn()
			if conn == nil || !c.sendMTRAwaitAck(ctx, conn, res, 5*time.Second) {
				c.persistMTRBestEffort(ctx, res)
			}
		}
	}
}

func (c *Client) backfillLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			conn := c.getConn()
			if conn == nil {
				continue
			}

			// Drain pending MTRs first (skip SQLite read when cached backlog is 0)
			if c.buf.CachedMTRCount() > 0 {
				mtrItems, err := c.buf.PeekMTR(ctx, 10)
				if err == nil {
					for _, item := range mtrItems {
						if c.getConn() != conn {
							break
						}
						if item.Payload.BatchID == "" {
							item.Payload.BatchID = uuid.NewString()
						}
						if c.sendMTRAwaitAck(ctx, conn, item.Payload, 5*time.Second) {
							_ = c.buf.AckMTR(ctx, item.ID)
						} else {
							break
						}
					}
				}
			}

			// Drain sample chunks (up to 5 chunks x 500 rows per second; skip SQLite read when backlog is 0)
			if c.buf.CachedSampleCount() == 0 {
				continue
			}
			for chunk := 0; chunk < 5; chunk++ {
				if c.getConn() != conn {
					break
				}
				maxID, rows, err := c.buf.PeekSamples(ctx, 500)
				if err != nil || len(rows) == 0 {
					break
				}
				backlog := c.buf.CachedSampleCount()
				remaining := backlog - int64(len(rows))
				if remaining < 0 {
					remaining = 0
				}
				batchID := uuid.NewString()
				if !c.sendBatchAwaitAck(ctx, conn, protocol.MsgSamplesBackfill, protocol.SamplesBatchPayload{
					BatchID:       batchID,
					BacklogCount:  remaining,
					ClockOffsetMs: c.clk.OffsetMs(),
					Samples:       rows,
				}, 8*time.Second) {
					break
				}
				if err := c.buf.AckSamplesUpTo(ctx, maxID); err != nil {
					slog.Warn("ack sqlite delete failed", "err", err)
					break
				}
			}
		}
	}
}

func (c *Client) retentionLoop(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.buf.EnforceRetention(ctx, c.cfg.MaxBufferHours, c.cfg.MaxBufferMB, time.Now().UTC()); err != nil {
				slog.Warn("buffer retention enforce failed", "err", err)
			}
		}
	}
}

func (c *Client) sendBatchAwaitAck(ctx context.Context, conn *websocket.Conn, msgType string, payload protocol.SamplesBatchPayload, timeout time.Duration) bool {
	ackCh := make(chan struct{})
	c.ackWait.Store(payload.BatchID, ackCh)
	defer c.ackWait.Delete(payload.BatchID)

	if err := c.writeFrame(ctx, conn, msgType, payload); err != nil {
		return false
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ackCh:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

func (c *Client) sendMTRAwaitAck(ctx context.Context, conn *websocket.Conn, payload protocol.MTRResultPayload, timeout time.Duration) bool {
	if payload.BatchID == "" {
		payload.BatchID = uuid.NewString()
	}
	ackCh := make(chan struct{})
	c.ackWait.Store(payload.BatchID, ackCh)
	defer c.ackWait.Delete(payload.BatchID)

	if err := c.writeFrame(ctx, conn, protocol.MsgMTRResult, payload); err != nil {
		return false
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ackCh:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

func (c *Client) sendClockPing(ctx context.Context, conn *websocket.Conn) {
	seq := c.pingSeq.Add(1)
	t1 := time.Now().UTC().UnixNano()
	c.pingSend.Store(seq, t1)
	_ = c.writeFrame(ctx, conn, protocol.MsgClockPing, protocol.ClockPingPayload{
		Seq: seq,
		T1:  t1,
	})
}

func (c *Client) writeFrame(ctx context.Context, conn *websocket.Conn, msgType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	frame, err := json.Marshal(protocol.Envelope{
		Type:    msgType,
		Payload: raw,
	})
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.Write(wCtx, websocket.MessageText, frame)
}

func (c *Client) setConn(conn *websocket.Conn) {
	c.connMu.Lock()
	c.conn = conn
	c.connMu.Unlock()
}

func (c *Client) clearConn(conn *websocket.Conn) {
	c.connMu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	c.connMu.Unlock()
}

func (c *Client) getConn() *websocket.Conn {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.conn
}
