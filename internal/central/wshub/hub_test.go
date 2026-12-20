package wshub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"smoker/internal/central/auth"
	"smoker/internal/central/db"
	"smoker/internal/protocol"
)

func TestHandleProbeMTRResultSkipsEmptyHopsAndBroadcastsError(t *testing.T) {
	t.Parallel()

	targetID := uuid.New()
	ch := "target:" + targetID.String()

	h := NewHub(nil, nil, "test-jwt-secret")
	pc := &probeConn{
		probe: db.Probe{ID: uuid.New(), Name: "probe-local"},
		send:  make(chan []byte, 4),
	}
	ui := &uiClient{
		send: make(chan []byte, 4),
		subs: map[string]bool{ch: true},
	}
	h.uiClients[ui] = struct{}{}

	payloadBytes, err := json.Marshal(protocol.MTRResultPayload{
		BatchID:       "batch-err-1",
		TargetID:      targetID.String(),
		TriggerReason: "manual",
		Hops:          []protocol.MTRHop{},
		Error:         "resolve invalid.local: no such host",
	})
	if err != nil {
		t.Fatal(err)
	}

	h.handleProbeMessage(context.Background(), pc, protocol.Envelope{
		Type:    protocol.MsgMTRResult,
		Payload: payloadBytes,
	})

	// 1. Probe receives ACK so uplink drops the failed item instead of retrying forever
	select {
	case rawAck := <-pc.send:
		var env protocol.Envelope
		if err := json.Unmarshal(rawAck, &env); err != nil || env.Type != protocol.MsgAck {
			t.Fatalf("expected ack envelope, got %s (%v)", string(rawAck), err)
		}
	default:
		t.Fatalf("expected Ack frame queued for probe")
	}

	// 2. Subscribed UI receives mtr_ready event carrying the error payload
	select {
	case rawUI := <-ui.send:
		var ev struct {
			Type    string `json:"type"`
			Channel string `json:"channel"`
			Data    struct {
				TargetID string `json:"target_id"`
				Error    string `json:"error"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rawUI, &ev); err != nil {
			t.Fatalf("decode ui event failed: %v", err)
		}
		if ev.Type != "mtr_ready" || ev.Data.TargetID != targetID.String() || ev.Data.Error == "" {
			t.Fatalf("unexpected UI mtr_ready payload: %+v", ev)
		}
	default:
		t.Fatalf("expected mtr_ready error event broadcast to UI")
	}
}

func TestUpdateProbeMetaUpdatesConnAndBroadcastsMatrix(t *testing.T) {
	t.Parallel()

	probeID := uuid.New()
	h := NewHub(nil, nil, "test-jwt-secret")
	pc := &probeConn{
		probe: db.Probe{ID: probeID, Name: "Local Central Probe", LocationLabel: "Central Host"},
		send:  make(chan []byte, 4),
	}
	h.probes[probeID] = pc

	ui := &uiClient{
		send: make(chan []byte, 4),
		subs: map[string]bool{"matrix": true},
	}
	h.uiClients[ui] = struct{}{}

	h.UpdateProbeMeta(db.Probe{
		ID:            probeID,
		Name:          "NOC-Jakarta-Core",
		LocationLabel: "IDC 3D",
		ISPAsn:        "AS13335",
		Status:        "online",
	})

	if got := pc.probeName(); got != "NOC-Jakarta-Core" {
		t.Fatalf("expected updated probeName NOC-Jakarta-Core, got %q", got)
	}

	select {
	case rawUI := <-ui.send:
		var ev struct {
			Type string `json:"type"`
			Data struct {
				ProbeID       string `json:"probe_id"`
				ProbeName     string `json:"probe_name"`
				LocationLabel string `json:"location_label"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rawUI, &ev); err != nil {
			t.Fatalf("decode ui event failed: %v", err)
		}
		if ev.Type != "probe_status" || ev.Data.ProbeID != probeID.String() || ev.Data.ProbeName != "NOC-Jakarta-Core" {
			t.Fatalf("unexpected probe_status broadcast: %+v", ev)
		}
	default:
		t.Fatalf("expected probe_status event broadcast to matrix subscribers")
	}
}

func TestHandleLiveWSKioskTokenBoundary(t *testing.T) {
	t.Parallel()

	h := NewHub(nil, nil, "test-jwt-secret")
	h.SetNocTVAllowUnauth(true)
	h.SetNocTVKioskToken("kiosk_secret_2026")

	// Missing kiosk token on /ws/live?scope=tv -> 401 Unauthorized
	reqNoKey := httptest.NewRequest(http.MethodGet, "/ws/live?scope=tv", nil)
	recNoKey := httptest.NewRecorder()
	h.HandleLiveWS(recNoKey, reqNoKey)
	if recNoKey.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing kiosk token, got %d", recNoKey.Code)
	}

	// Wrong kiosk token -> 401 Unauthorized
	reqBadKey := httptest.NewRequest(http.MethodGet, "/ws/live?scope=tv&key=wrong", nil)
	recBadKey := httptest.NewRecorder()
	h.HandleLiveWS(recBadKey, reqBadKey)
	if recBadKey.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong kiosk token, got %d", recBadKey.Code)
	}

	// Valid kiosk cookie on non-tv scope (/ws/live without scope=tv) -> still 401!
	reqWrongScope := httptest.NewRequest(http.MethodGet, "/ws/live", nil)
	reqWrongScope.AddCookie(&http.Cookie{Name: auth.TVKioskCookieName, Value: "kiosk_secret_2026"})
	recWrongScope := httptest.NewRecorder()
	h.HandleLiveWS(recWrongScope, reqWrongScope)
	if recWrongScope.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when kiosk cookie used without scope=tv, got %d", recWrongScope.Code)
	}

	// Disabling public TV access must immediately reject even a valid kiosk key
	h.SetNocTVAllowUnauth(false)
	reqDisabled := httptest.NewRequest(http.MethodGet, "/ws/live?scope=tv&key=kiosk_secret_2026", nil)
	recDisabled := httptest.NewRecorder()
	h.HandleLiveWS(recDisabled, reqDisabled)
	if recDisabled.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when nocTVAllowUnauth=false even with valid kiosk key, got %d", recDisabled.Code)
	}
}

func TestHandleLiveWSShareScopeIsolation(t *testing.T) {
	t.Parallel()

	secret := "test-jwt-secret-share-scope"
	targetA := uuid.New()
	targetB := uuid.New()

	h := NewHub(nil, nil, secret)

	// Invalid / expired tokens rejected before WS upgrade
	reqBad := httptest.NewRequest(http.MethodGet, "/ws/live?scope=share&token=bogus.sig", nil)
	recBad := httptest.NewRecorder()
	h.HandleLiveWS(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid share WS token, got %d", recBad.Code)
	}

	expTok, _ := auth.SignShareToken(secret, auth.ShareTokenClaims{
		TargetID:  targetA,
		ExpiresAt: time.Now().UTC().Add(-time.Minute).Unix(),
	})
	reqExp := httptest.NewRequest(http.MethodGet, "/ws/live?scope=share&token="+expTok, nil)
	recExp := httptest.NewRecorder()
	h.HandleLiveWS(recExp, reqExp)
	if recExp.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired share WS token, got %d", recExp.Code)
	}

	// Valid share token connects & is strictly locked to target:<targetA>
	validTok, err := auth.SignShareToken(secret, auth.ShareTokenClaims{
		TargetID:  targetA,
		ExpiresAt: time.Now().UTC().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(h.HandleLiveWS))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live?scope=share&token=" + validTok
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("share WS dial failed: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	// Malicious client tries to subscribe to matrix and another targetB -> must be ignored
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"channel":"matrix"}`))
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"channel":"target:`+targetB.String()+`"}`))
	time.Sleep(40 * time.Millisecond)

	// Broadcast to matrix, targetB, and targetA; share client must ONLY receive targetA
	h.BroadcastUI("matrix", protocol.LiveEvent{Type: "probe_status", Channel: "matrix", Data: map[string]any{"secret": "matrix"}})
	h.BroadcastUI("target:"+targetB.String(), protocol.LiveEvent{Type: "sample_tick", Channel: "target:" + targetB.String(), Data: map[string]any{"secret": "targetB"}})
	h.BroadcastUI("target:"+targetA.String(), protocol.LiveEvent{Type: "sample_tick", Channel: "target:" + targetA.String(), Data: map[string]any{"ok": "targetA"}})

	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read share WS message failed: %v", err)
	}
	if !strings.Contains(string(raw), `"target:`+targetA.String()+`"`) || strings.Contains(string(raw), "matrix") || strings.Contains(string(raw), targetB.String()) {
		t.Fatalf("share WS received unexpected or leaked event: %s", string(raw))
	}
}

func TestHandleLiveWSOriginGuard(t *testing.T) {
	t.Parallel()

	h := NewHub(nil, nil, "test-jwt-secret")
	h.SetNocTVAllowUnauth(true)
	h.SetAllowedOrigins([]string{"smoker.isp.co.id"})

	// Cross-origin request MUST be rejected with 403 Forbidden
	reqEvil := httptest.NewRequest(http.MethodGet, "http://smoker.isp.co.id/ws/live?scope=tv", nil)
	reqEvil.Header.Set("Origin", "https://evil.example.com")
	recEvil := httptest.NewRecorder()
	h.HandleLiveWS(recEvil, reqEvil)
	if recEvil.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed WebSocket Origin, got %d", recEvil.Code)
	}

	// Valid configured canonical domain origin passes Origin check and upgrades WS
	srv := httptest.NewServer(http.HandlerFunc(h.HandleLiveWS))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live?scope=tv"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Cross-origin dial fails handshake with 403
	_, respEvil, errEvil := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"https://attacker.tld"}},
	})
	if errEvil == nil || respEvil == nil || respEvil.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin WS dial, got err=%v resp=%v", errEvil, respEvil)
	}

	// Allowed canonical domain origin succeeds
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"https://smoker.isp.co.id"}},
	})
	if err != nil {
		t.Fatalf("expected allowed canonical domain WS dial to succeed, got %v", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "ok")
}

func TestHandleLiveWSSessionRevocation(t *testing.T) {
	t.Parallel()

	secret := "test-jwt-secret-session-revocation"
	h := NewHub(nil, nil, secret)
	h.SetNocTVAllowUnauth(false)
	h.SetSessionValidator(func(c auth.Claims) bool {
		return c.Subject == "ops-noc" && c.Role == auth.RoleOperator && c.SessionVersion == 2
	})

	// Revoked session version (1 != 2) must be rejected with 401
	staleTok, err := auth.SignRoleSessionToken(secret, "ops-noc", auth.RoleOperator, 1, time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	reqStale := httptest.NewRequest(http.MethodGet, "/ws/live?scope=tv", nil)
	reqStale.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: staleTok})
	recStale := httptest.NewRecorder()
	h.HandleLiveWS(recStale, reqStale)
	if recStale.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked session_version WS cookie, got %d", recStale.Code)
	}

	// Current session version (2) connects cleanly
	freshTok, _ := auth.SignRoleSessionToken(secret, "ops-noc", auth.RoleOperator, 2, time.Hour, time.Now().UTC())
	srv := httptest.NewServer(http.HandlerFunc(h.HandleLiveWS))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live?scope=tv"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": []string{auth.SessionCookieName + "=" + freshTok}},
	})
	if err != nil {
		t.Fatalf("expected valid operator WS dial to succeed, got %v", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "ok")
}

func TestSanitizeProbeIPAgentVersionAndFailClosedProxies(t *testing.T) {
	t.Parallel()

	// sanitizeProbeIP rejects loopback, unspecified, link-local, multicast, and garbage
	for _, bad := range []string{"", " ", "127.0.0.1", "::1", "0.0.0.0", "169.254.1.1", "224.0.0.1", "not-an-ip"} {
		if got := sanitizeProbeIP(bad); got != "" {
			t.Fatalf("sanitizeProbeIP(%q) = %q, want empty", bad, got)
		}
	}
	if got := sanitizeProbeIP("::ffff:103.28.14.10"); got != "103.28.14.10" {
		t.Fatalf("sanitizeProbeIP mapped v4 = %q, want 103.28.14.10", got)
	}

	// sanitizeAgentVersion strips control chars and caps length at 40 runes
	if got := sanitizeAgentVersion("  v1.4.1\r\n\x00  "); got != "v1.4.1" {
		t.Fatalf("sanitizeAgentVersion control chars = %q, want v1.4.1", got)
	}
	huge := strings.Repeat("A", 200)
	if got := sanitizeAgentVersion(huge); len(got) != 40 {
		t.Fatalf("sanitizeAgentVersion cap len = %d, want 40", len(got))
	}

	// Hub initializes trustedProxies fail-closed and refuses nil override so untrusted XFF is ignored
	h := NewHub(nil, nil, "secret")
	h.SetTrustedProxies(nil)
	req := httptest.NewRequest(http.MethodGet, "/ws/probe", nil)
	req.RemoteAddr = "198.51.100.20:43210"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := auth.ClientIP(req, h.trustedProxiesSnapshot()); got != "198.51.100.20" {
		t.Fatalf("untrusted XFF should be ignored by default Hub trustedProxies, got %q", got)
	}
}
