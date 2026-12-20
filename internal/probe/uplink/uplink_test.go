package uplink

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"smoker/internal/probe/buffer"
	"smoker/internal/probe/clock"
	"smoker/internal/probe/config"
	"smoker/internal/protocol"
)

func TestUplinkMultiURLFailoverSkips503Standby(t *testing.T) {
	t.Parallel()

	var standbyHits atomic.Int32
	standbySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		standbyHits.Add(1)
		w.Header().Set("Retry-After", "5")
		http.Error(w, "standby", http.StatusServiceUnavailable)
	}))
	defer standbySrv.Close()

	helloCh := make(chan string, 1)
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) == nil && env.Type == protocol.MsgHello {
			select {
			case helloCh <- r.Header.Get("Authorization"):
			default:
			}
		}
		<-r.Context().Done()
	}))
	defer primarySrv.Close()

	buf, err := buffer.Open(filepath.Join(t.TempDir(), "buffer.db"))
	if err != nil {
		t.Fatalf("buffer.Open: %v", err)
	}
	defer buf.Close()

	standbyWS := "ws" + strings.TrimPrefix(standbySrv.URL, "http") + "/ws/probe"
	primaryWS := "ws" + strings.TrimPrefix(primarySrv.URL, "http") + "/ws/probe"

	client := NewClient(config.ProbeConfig{
		CentralURL:  standbyWS,
		CentralURLs: []string{standbyWS, primaryWS},
		ProbeToken:  "smk_failover_tok",
		DataDir:     t.TempDir(),
	}, buf, clock.NewTracker())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.Run(ctx)
	}()

	select {
	case authHdr := <-helloCh:
		if authHdr != "Bearer smk_failover_tok" {
			t.Fatalf("unexpected Authorization header on failover target: %q", authHdr)
		}
	case <-time.After(4 * time.Second):
		cancel()
		<-done
		t.Fatalf("probe did not fail over from 503 standby to active primary within 4s (standbyHits=%d)", standbyHits.Load())
	}

	if standbyHits.Load() < 1 {
		t.Fatalf("expected probe to attempt primary URL first before failing over")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("client.Run did not shut down cleanly")
	}
}

func TestDetectPrimaryOutboundIP(t *testing.T) {
	t.Parallel()

	if got := DetectPrimaryOutboundIP(net.ParseIP("103.28.14.10"), nil); got != "103.28.14.10" {
		t.Fatalf("explicit IPv4 = %q, want 103.28.14.10", got)
	}
	if got := DetectPrimaryOutboundIP(nil, net.ParseIP("2001:db8::5")); got != "2001:db8::5" {
		t.Fatalf("explicit IPv6 = %q, want 2001:db8::5", got)
	}
	if got := DetectPrimaryOutboundIP(net.ParseIP("127.0.0.1"), nil); got == "127.0.0.1" {
		t.Fatalf("loopback IP must not be returned as primary outbound IP")
	}
}
