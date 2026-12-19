package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"smoker/internal/central/db"
)

type ChannelSecret struct {
	BotToken   string `json:"bot_token,omitempty"`
	ChatID     string `json:"chat_id,omitempty"`
	ThreadID   int64  `json:"thread_id,omitempty"`
	WebhookURL string `json:"webhook_url,omitempty"`
}

type ProbeAlertStat struct {
	ProbeName        string  `json:"probe_name"`
	LossPct          float64 `json:"loss_pct"`
	P50Ms            float64 `json:"p50_ms,omitempty"`
	P95Ms            float64 `json:"p95_ms,omitempty"`
	LastRTTMs        float64 `json:"last_rtt_ms,omitempty"`
	AvgJitterMs      float64 `json:"avg_jitter_ms,omitempty"`
	BaselineMs       float64 `json:"baseline_ms,omitempty"`
	BaselineSpikePct float64 `json:"baseline_spike_pct,omitempty"`
	OfflineSec       float64 `json:"offline_sec,omitempty"`
}

type chatPacer struct {
	mu            sync.Mutex
	nextAllowedAt time.Time
}

// ErrWebhookBlocked is returned when a webhook destination resolves to a disallowed host or IP range.
var ErrWebhookBlocked = errors.New("webhook target address is blocked by security policy")

// WebhookStatusError captures a non-2xx webhook HTTP response so internal logs keep diagnostics
// while API responses expose only the status code without reflecting raw upstream banners.
type WebhookStatusError struct {
	StatusCode int
	Body       string
}

func (e *WebhookStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("webhook status %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("webhook status %d", e.StatusCode)
}

// PublicWebhookDeliveryError converts a webhook delivery failure into a safe client-facing error string.
func PublicWebhookDeliveryError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrWebhookBlocked) {
		return "Webhook target address is blocked by security policy"
	}
	var stErr *WebhookStatusError
	if errors.As(err, &stErr) {
		return fmt.Sprintf("Webhook endpoint returned HTTP %d", stErr.StatusCode)
	}
	return "Webhook delivery failed (network or timeout error)"
}

var (
	webhookAlwaysBlockedHosts = map[string]struct{}{
		"localhost":                {},
		"gateway":                  {},
		"smoker-gateway":           {},
		"central":                  {},
		"smoker-central":           {},
		"db":                       {},
		"smoker-db":                {},
		"web":                      {},
		"smoker-web":               {},
		"redis":                    {},
		"smoker-redis":             {},
		"cloudflared":              {},
		"smoker-cloudflared":       {},
		"metadata":                 {},
		"metadata.google.internal": {},
	}

	webhookDefaultBlockedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT / shared space
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
		netip.MustParsePrefix("198.18.0.0/15"),   // Benchmark / inter-network testing
		netip.MustParsePrefix("240.0.0.0/4"),     // Reserved
		netip.MustParsePrefix("255.255.255.255/32"),
		netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known prefix
		netip.MustParsePrefix("100::/64"),        // Discard-only prefix
	}
)

// ParseWebhookPrivateCIDRs parses comma/list entries of private CIDRs or single IPs into netip.Prefix slices.
func ParseWebhookPrivateCIDRs(raw []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			if strings.Contains(trimmed, "/") {
				p, err := netip.ParsePrefix(trimmed)
				if err != nil {
					return nil, fmt.Errorf("invalid CIDR %q: %w", trimmed, err)
				}
				out = append(out, p.Masked())
				continue
			}
			addr, err := netip.ParseAddr(trimmed)
			if err != nil {
				return nil, fmt.Errorf("invalid IP %q: %w", trimmed, err)
			}
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out, nil
}

func isBlockedWebhookHostname(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return true
	}
	if _, blocked := webhookAlwaysBlockedHosts[h]; blocked {
		return true
	}
	if strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".localdomain") {
		return true
	}
	return false
}

func isAllowedWebhookIP(ip netip.Addr, allowedPrivate []netip.Prefix) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	// Always reject loopback, link-local (including cloud metadata 169.254.169.254), multicast, and unspecified.
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	isNonPublic := ip.IsPrivate()
	if !isNonPublic {
		for _, p := range webhookDefaultBlockedPrefixes {
			if p.Contains(ip) {
				isNonPublic = true
				break
			}
		}
	}
	if !isNonPublic {
		return true
	}
	for _, allow := range allowedPrivate {
		if allow.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateWebhookURL statically validates webhook scheme, hostname, and literal IP against SSRF rules.
func ValidateWebhookURL(rawURL string, allowedPrivate []netip.Prefix) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("valid http(s) webhook_url is required")
	}
	host := u.Hostname()
	if isBlockedWebhookHostname(host) {
		return fmt.Errorf("%w: host %q is not permitted", ErrWebhookBlocked, host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isAllowedWebhookIP(ip, allowedPrivate) {
			return fmt.Errorf("%w: IP %s is not permitted", ErrWebhookBlocked, ip.String())
		}
	}
	return nil
}

func buildSafeWebhookHTTPClient(allowedPrivate []netip.Prefix) *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        16,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
		ForceAttemptHTTP2:   true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if isBlockedWebhookHostname(host) {
				return nil, fmt.Errorf("%w: host %q is not permitted", ErrWebhookBlocked, host)
			}
			var addrs []netip.Addr
			if ip, err := netip.ParseAddr(host); err == nil {
				addrs = []netip.Addr{ip}
			} else {
				resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				for _, r := range resolved {
					if a, ok := netip.AddrFromSlice(r.IP); ok {
						addrs = append(addrs, a.Unmap())
					}
				}
			}
			if len(addrs) == 0 {
				return nil, fmt.Errorf("webhook host %q resolved to no addresses", host)
			}
			// Fail-closed: every resolved address must satisfy policy to defeat mixed-record DNS rebinding.
			for _, ip := range addrs {
				if !isAllowedWebhookIP(ip, allowedPrivate) {
					return nil, fmt.Errorf("%w: host %q resolved to disallowed IP %s", ErrWebhookBlocked, host, ip.String())
				}
			}
			var lastErr error
			for _, ip := range addrs {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("%w: too many redirects", ErrWebhookBlocked)
			}
			if err := ValidateWebhookURL(req.URL.String(), allowedPrivate); err != nil {
				return err
			}
			return nil
		},
	}
}

type Notifier struct {
	client               *http.Client
	webhookClient        *http.Client
	webhookAllowPrivate  []netip.Prefix
	enforceWebhookPolicy bool
	telegramBaseURL      string
	minChatInterval      time.Duration
	nowFn                func() time.Time
	afterFn              func(time.Duration) <-chan time.Time

	chatMu    sync.Mutex
	chatLocks map[string]*chatPacer
}

func NewNotifier() *Notifier {
	return NewNotifierWithAllowedPrivateCIDRs(nil)
}

func NewNotifierWithAllowedPrivateCIDRs(allowedPrivate []netip.Prefix) *Notifier {
	copied := append([]netip.Prefix(nil), allowedPrivate...)
	return &Notifier{
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
		webhookClient:        buildSafeWebhookHTTPClient(copied),
		webhookAllowPrivate:  copied,
		enforceWebhookPolicy: true,
		telegramBaseURL:      "https://api.telegram.org",
		minChatInterval:      80 * time.Millisecond,
		nowFn:                time.Now,
		afterFn:              time.After,
		chatLocks:            make(map[string]*chatPacer),
	}
}

func NewNotifierWithHTTP(client *http.Client, telegramBaseURL string) *Notifier {
	return &Notifier{
		client:               client,
		webhookClient:        client,
		enforceWebhookPolicy: false,
		telegramBaseURL:      strings.TrimRight(telegramBaseURL, "/"),
		minChatInterval:      20 * time.Millisecond,
		nowFn:                time.Now,
		afterFn:              time.After,
		chatLocks:            make(map[string]*chatPacer),
	}
}

// AllowedWebhookPrivateCIDRs returns the configured allowlist of private webhook CIDRs.
func (n *Notifier) AllowedWebhookPrivateCIDRs() []netip.Prefix {
	if n == nil || len(n.webhookAllowPrivate) == 0 {
		return nil
	}
	return append([]netip.Prefix(nil), n.webhookAllowPrivate...)
}

func (n *Notifier) now() time.Time {
	if n.nowFn != nil {
		return n.nowFn()
	}
	return time.Now()
}

func (n *Notifier) after(d time.Duration) <-chan time.Time {
	if n.afterFn != nil {
		return n.afterFn(d)
	}
	return time.After(d)
}

func (n *Notifier) SetMinChatInterval(d time.Duration) {
	n.chatMu.Lock()
	defer n.chatMu.Unlock()
	n.minChatInterval = d
}

func (n *Notifier) pacerForChat(chatID string) *chatPacer {
	n.chatMu.Lock()
	defer n.chatMu.Unlock()
	if n.chatLocks == nil {
		n.chatLocks = make(map[string]*chatPacer)
	}
	key := strings.TrimSpace(chatID)
	p, ok := n.chatLocks[key]
	if !ok {
		p = &chatPacer{}
		n.chatLocks[key] = p
	}
	return p
}

type ResolvedDeliveryTarget struct {
	ChannelID        uuid.UUID
	ThreadIDOverride *int64 // nil = inherit channel's default thread_id
	SeverityFilter   string // "inherit" | "all" | "critical"
}

type AlertMessage struct {
	IncidentID         uuid.UUID                `json:"incident_id,omitempty"`
	IncidentSeverity   string                   `json:"incident_severity,omitempty"`
	Status             string                   `json:"status"`   // FIRING | ESCALATED | RESOLVED | TEST
	Severity           string                   `json:"severity"` // critical | warn | ok | test
	RuleName           string                   `json:"rule_name"`
	TargetID           *uuid.UUID               `json:"target_id,omitempty"`
	TargetName         string                   `json:"target_name"`
	TargetHost         string                   `json:"target_host,omitempty"`
	TargetProtocol     string                   `json:"target_protocol,omitempty"`
	GroupName          string                   `json:"group_name,omitempty"`
	Metric             string                   `json:"metric"`
	Value              float64                  `json:"value"`
	PeakValue          float64                  `json:"peak_value,omitempty"`
	Threshold          float64                  `json:"threshold"`
	QuorumCount        int                      `json:"quorum_count"`
	QuorumRequired     int                      `json:"quorum_required"`
	TotalProbes        int                      `json:"total_probes,omitempty"`
	OnlineProbes       int                      `json:"online_probes,omitempty"`
	AffectedProbes     []string                 `json:"affected_probes"`
	ProbeBreakdown     []ProbeAlertStat         `json:"probe_breakdown,omitempty"`
	CurrentProbes      []ProbeAlertStat         `json:"current_probes,omitempty"`
	MTRBottleneck      string                   `json:"mtr_bottleneck,omitempty"`
	IsReminder         bool                     `json:"is_reminder,omitempty"`
	DashboardBaseURL   string                   `json:"-"`
	GraphURL           string                   `json:"-"`
	Timezone           string                   `json:"-"`
	FleetSummary       string                   `json:"fleet_summary,omitempty"`
	ChannelSummary     string                   `json:"channel_summary,omitempty"`
	ReplyToMsgID       int64                    `json:"reply_to_message_id,omitempty"`
	ReplyToByChannel   map[string]int64         `json:"-"`
	PartialInitialOnly bool                     `json:"-"`
	Summary            string                   `json:"summary"`
	StartedAt          string                   `json:"started_at,omitempty"`
	ResolvedAt         string                   `json:"resolved_at,omitempty"`
	DurationSec        int64                    `json:"duration_sec,omitempty"`
	Timestamp          string                   `json:"timestamp"`
	ChannelIDs         []uuid.UUID              `json:"channel_ids,omitempty"`
	DeliveryTargets    []ResolvedDeliveryTarget `json:"-"`
}

func (n *Notifier) SendTelegram(ctx context.Context, botToken, chatID string, threadID int64, msg AlertMessage) error {
	_, err := n.SendTelegramWithReply(ctx, botToken, chatID, threadID, msg.ReplyToMsgID, msg)
	return err
}

func (n *Notifier) SendTelegramWithReply(ctx context.Context, botToken, chatID string, threadID int64, replyToMsgID int64, msg AlertMessage) (int64, error) {
	if botToken == "" || chatID == "" {
		return 0, fmt.Errorf("telegram bot_token and chat_id required")
	}
	if replyToMsgID <= 0 && msg.ReplyToMsgID > 0 {
		replyToMsgID = msg.ReplyToMsgID
	}

	text := FormatTelegramHTML(msg)
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if threadID > 0 {
		payload["message_thread_id"] = threadID
	}
	if replyToMsgID > 0 {
		payload["reply_to_message_id"] = replyToMsgID
		payload["allow_sending_without_reply"] = true
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", n.telegramBaseURL, url.PathEscape(botToken))
	pacer := n.pacerForChat(chatID)
	pacer.mu.Lock()
	defer pacer.mu.Unlock()

	for attempt := 0; attempt < 3; attempt++ {
		if waitPacing := pacer.nextAllowedAt.Sub(n.now()); waitPacing > 0 {
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-n.after(waitPacing):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := n.client.Do(req)
		if err != nil {
			return 0, err
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		if resp.StatusCode < 300 {
			if n.minChatInterval > 0 {
				pacer.nextAllowedAt = n.now().Add(n.minChatInterval)
			}
			var tgResp struct {
				OK     bool `json:"ok"`
				Result struct {
					MessageID int64 `json:"message_id"`
				} `json:"result"`
			}
			if err := json.Unmarshal(respBody, &tgResp); err == nil && tgResp.Result.MessageID > 0 {
				return tgResp.Result.MessageID, nil
			}
			return 0, nil
		}

		if resp.StatusCode == http.StatusTooManyRequests && attempt < 2 {
			wait := parseTelegramRetryAfter(resp.Header.Get("Retry-After"), respBody)
			if wait <= 0 {
				wait = time.Second
			}
			pacer.nextAllowedAt = n.now().Add(wait)
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-n.after(wait):
				pacer.nextAllowedAt = time.Time{}
				continue
			}
		}

		return 0, fmt.Errorf("telegram status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return 0, fmt.Errorf("telegram send failed after retries")
}

func parseTelegramRetryAfter(headerVal string, body []byte) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(headerVal)); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	var tgErr struct {
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(body, &tgErr); err == nil && tgErr.Parameters.RetryAfter > 0 {
		return time.Duration(tgErr.Parameters.RetryAfter) * time.Second
	}
	return 0
}

// SummarizeMTRBottleneck extracts a concise bottleneck or final hop summary from recent MTR snapshots
// captured during (or up to 2 minutes before) the active incident window.
func SummarizeMTRBottleneck(snaps []db.MTRSnapshot, incidentStart time.Time) string {
	for _, snap := range snaps {
		if len(snap.Hops) == 0 {
			continue
		}
		if !incidentStart.IsZero() && snap.CapturedAt.Before(incidentStart.Add(-2*time.Minute)) {
			continue
		}
		hops := snap.Hops
		chosen := hops[len(hops)-1]
		foundLoss := false
		for _, h := range hops {
			responding := (h.IP != "" && h.IP != "*") || h.Host != ""
			if h.LossPct > 0 && responding {
				if !foundLoss || h.LossPct > chosen.LossPct || (h.LossPct == chosen.LossPct && h.Hop > chosen.Hop) {
					chosen = h
					foundLoss = true
				}
			}
		}
		if !foundLoss {
			lastHop := hops[len(hops)-1]
			lastResponding := (lastHop.IP != "" && lastHop.IP != "*") || lastHop.Host != ""
			if !lastResponding && lastHop.LossPct > 0 {
				chosen = lastHop
				foundLoss = true
			}
		}
		if !foundLoss {
			for _, h := range hops {
				responding := (h.IP != "" && h.IP != "*") || h.Host != ""
				if responding && h.AvgUs > chosen.AvgUs {
					chosen = h
				}
			}
		}

		hostIP := strings.TrimSpace(chosen.Host)
		ip := strings.TrimSpace(chosen.IP)
		if hostIP == "" {
			hostIP = ip
		} else if ip != "" && !strings.EqualFold(hostIP, ip) {
			hostIP = fmt.Sprintf("%s / %s", hostIP, ip)
		}
		if hostIP == "" {
			hostIP = "*"
		}

		var parts []string
		if chosen.LossPct > 0 {
			parts = append(parts, fmt.Sprintf("%.0f%% loss", chosen.LossPct))
		} else {
			parts = append(parts, "0% loss")
		}
		if chosen.AvgUs > 0 {
			parts = append(parts, fmt.Sprintf("%.1f ms", float64(chosen.AvgUs)/1000.0))
		}
		return fmt.Sprintf("#%d (%s) — %s", chosen.Hop, hostIP, strings.Join(parts, ", "))
	}
	return ""
}

// FormatTelegramHTML formats alerts using familiar NOC telemetry terminology (Peak RTT, Avg, Base, Loss),
// live Status readouts across all states, HTML-safe escaping, 1-tap copyable <code> hosts/hop IPs,
// SLA start/end/duration fields, adaptive single-probe vs. multi-probe layout, and strictly only the ❌, ⚠️, and ✅ icons.
func FormatTelegramHTML(msg AlertMessage) string {
	esc := html.EscapeString
	sev := resolveEffectiveSeverity(msg)

	if msg.Status == "TEST" || sev == "test" {
		statusText := strings.TrimSpace(msg.Summary)
		if statusText == "" {
			statusText = "Notification connection verified"
		}
		lines := []string{
			"⚠️ <b>[TEST] Notification Check</b>",
			fmt.Sprintf("<b>Status:</b> %s", esc(statusText)),
		}
		if fleet := strings.TrimSpace(msg.FleetSummary); fleet != "" {
			lines = append(lines, fmt.Sprintf("<b>Fleet:</b> %s", esc(fleet)))
		}
		if chInfo := strings.TrimSpace(msg.ChannelSummary); chInfo != "" {
			lines = append(lines, fmt.Sprintf("<b>Channel:</b> %s", esc(chInfo)))
		}
		lines = append(lines, fmt.Sprintf("<b>Time:</b> %s", esc(formatAlertTimestamp(msg.Timestamp, msg.Timezone))))
		if base := strings.TrimRight(strings.TrimSpace(msg.DashboardBaseURL), "/"); base != "" {
			lines = append(lines, fmt.Sprintf(`<b>Dashboard:</b> <a href="%s">Open Smoker</a>`, esc(base)))
		}
		return strings.Join(lines, "\n")
	}

	targetTitle := firstNonEmpty(strings.TrimSpace(msg.TargetName), strings.TrimSpace(msg.TargetHost))
	if targetTitle == "" {
		targetTitle = "Target"
	}
	locations := strings.Join(msg.AffectedProbes, ", ")
	if locations == "" {
		locations = "All assigned locations"
	}

	total := msg.TotalProbes
	if total < msg.QuorumCount {
		total = msg.QuorumCount
	}
	if total < len(msg.AffectedProbes) {
		total = len(msg.AffectedProbes)
	}
	if total < len(msg.CurrentProbes) {
		total = len(msg.CurrentProbes)
	}
	isSingleProbe := total <= 1 && (len(msg.AffectedProbes) == 1 || len(msg.CurrentProbes) == 1)

	targetContextHTML := formatTargetContextHTML(msg)
	graphLinkHTML := formatDashboardZoomLinkHTML(msg)

	if msg.Status == "RESOLVED" || sev == "ok" {
		headerTitle := fmt.Sprintf("%s — Connection Restored", targetTitle)
		if msg.Metric == "probe_offline" {
			headerTitle = "Monitoring Probes — Back Online"
		}
		block1 := []string{
			fmt.Sprintf("✅ <b>[OK] %s</b>", esc(headerTitle)),
		}
		if statusLine := formatResolvedStatusLine(msg, total); statusLine != "" {
			block1 = append(block1, fmt.Sprintf("<b>Status:</b> %s", esc(statusLine)))
		}
		if msg.Metric != "probe_offline" && targetContextHTML != "" {
			block1 = append(block1, fmt.Sprintf("<b>Target:</b> %s", targetContextHTML))
		}
		if msg.RuleName != "" {
			block1 = append(block1, fmt.Sprintf("<b>Alert:</b> %s", esc(msg.RuleName)))
		}

		block2 := make([]string, 0, 8)
		if msg.Metric != "probe_offline" && len(msg.CurrentProbes) > 1 {
			block2 = append(block2, "<b>Current Probes:</b>")
			for _, cp := range msg.CurrentProbes {
				if detail := formatCurrentProbeLine(cp); detail != "" {
					block2 = append(block2, fmt.Sprintf("• %s: %s", esc(cp.ProbeName), esc(detail)))
				} else {
					block2 = append(block2, fmt.Sprintf("• %s", esc(cp.ProbeName)))
				}
			}
		} else if isSingleProbe {
			probeName := ""
			if len(msg.AffectedProbes) > 0 {
				probeName = msg.AffectedProbes[0]
			} else if len(msg.CurrentProbes) > 0 {
				probeName = msg.CurrentProbes[0].ProbeName
			}
			if probeName != "" {
				block2 = append(block2, fmt.Sprintf("<b>Probe:</b> %s", esc(probeName)))
			}
		} else {
			block2 = append(block2, fmt.Sprintf("<b>Locations:</b> %s", esc(locations)))
		}

		if mtr := strings.TrimSpace(msg.MTRBottleneck); mtr != "" {
			block2 = append(block2, fmt.Sprintf("<b>MTR Hop:</b> %s", formatMTRHopHTML(mtr)))
		}

		startStr := formatAlertTimestamp(firstNonEmpty(msg.StartedAt, msg.Timestamp), msg.Timezone)
		endStr := formatAlertTimestamp(firstNonEmpty(msg.ResolvedAt, msg.Timestamp), msg.Timezone)
		peakVal := msg.PeakValue
		if peakVal <= 0 {
			peakVal = msg.Value
		}
		durationLine := FormatDurationSLA(msg.DurationSec)
		if peakText := formatPeakLabel(msg.Metric, peakVal); peakText != "" {
			durationLine = fmt.Sprintf("%s | Peak: %s", durationLine, peakText)
		}
		block2 = append(block2,
			fmt.Sprintf("<b>Start:</b> %s", esc(startStr)),
			fmt.Sprintf("<b>End:</b> %s", esc(endStr)),
			fmt.Sprintf("<b>Duration:</b> %s", esc(durationLine)),
		)
		if graphLinkHTML != "" {
			block2 = append(block2, graphLinkHTML)
		}
		return strings.Join(block1, "\n") + "\n\n" + strings.Join(block2, "\n")
	}

	icon := "⚠️"
	tag := "WARN"
	if sev == "critical" {
		icon = "❌"
		tag = "DOWN"
	}

	headerDesc := formatHeaderConditionTitle(msg, sev)
	if msg.Status == "ESCALATED" {
		headerDesc = "Escalated from WARN"
	} else if msg.IsReminder || (msg.Status == "FIRING" && msg.DurationSec > 0) {
		headerDesc = fmt.Sprintf("Ongoing (%s)", formatDurationCompact(msg.DurationSec))
	}

	headerLine := fmt.Sprintf("%s <b>[%s] %s</b>", icon, tag, esc(targetTitle))
	if headerDesc != "" {
		headerLine = fmt.Sprintf("%s <b>[%s] %s — %s</b>", icon, tag, esc(targetTitle), esc(headerDesc))
	}

	block1 := []string{headerLine}
	statusLine := formatActiveStatusLine(msg, total)
	if msg.DurationSec == 0 && msg.PeakValue > msg.Value {
		if peakText := formatPeakLabel(msg.Metric, msg.PeakValue); peakText != "" {
			statusLine = fmt.Sprintf("%s | Peak: %s", statusLine, peakText)
		}
	}
	block1 = append(block1, fmt.Sprintf("<b>Status:</b> %s", esc(statusLine)))
	if msg.Metric != "probe_offline" && targetContextHTML != "" {
		block1 = append(block1, fmt.Sprintf("<b>Target:</b> %s", targetContextHTML))
	}
	if msg.RuleName != "" {
		block1 = append(block1, fmt.Sprintf("<b>Alert:</b> %s", esc(msg.RuleName)))
	}

	block2 := make([]string, 0, 8)
	if isSingleProbe {
		probeName := ""
		if len(msg.AffectedProbes) > 0 {
			probeName = msg.AffectedProbes[0]
		} else if len(msg.ProbeBreakdown) > 0 {
			probeName = msg.ProbeBreakdown[0].ProbeName
		}
		if probeName != "" {
			detail := formatSingleProbeDetail(msg, probeName)
			if detail != "" {
				block2 = append(block2, fmt.Sprintf("<b>Probe:</b> %s (%s)", esc(probeName), esc(detail)))
			} else {
				block2 = append(block2, fmt.Sprintf("<b>Probe:</b> %s", esc(probeName)))
			}
		}
	} else {
		if msg.QuorumCount > 0 && total > 0 {
			block2 = append(block2, fmt.Sprintf("<b>Detected from:</b> %d of %d locations (%s)", msg.QuorumCount, total, esc(locations)))
		} else {
			block2 = append(block2, fmt.Sprintf("<b>Detected from:</b> %s", esc(locations)))
		}
		for _, pb := range msg.ProbeBreakdown {
			detail := formatProbeStatDetail(msg.Metric, pb)
			if detail != "" {
				block2 = append(block2, fmt.Sprintf("• %s: %s", esc(pb.ProbeName), esc(detail)))
			} else {
				block2 = append(block2, fmt.Sprintf("• %s", esc(pb.ProbeName)))
			}
		}
	}

	if mtr := strings.TrimSpace(msg.MTRBottleneck); mtr != "" {
		block2 = append(block2, fmt.Sprintf("<b>MTR Hop:</b> %s", formatMTRHopHTML(mtr)))
	}

	startTime := firstNonEmpty(msg.StartedAt, msg.Timestamp)
	block2 = append(block2, fmt.Sprintf("<b>Start:</b> %s", esc(formatAlertTimestamp(startTime, msg.Timezone))))

	if msg.Status == "ESCALATED" || msg.IsReminder || msg.DurationSec > 0 {
		elapsedLine := FormatDurationSLA(msg.DurationSec)
		if msg.PeakValue > msg.Value {
			if peakText := formatPeakLabel(msg.Metric, msg.PeakValue); peakText != "" {
				elapsedLine = fmt.Sprintf("%s | Peak: %s", elapsedLine, peakText)
			}
		}
		updatedShort := formatAlertTimeShort(msg.Timestamp, msg.Timezone)
		if updatedShort != "" {
			elapsedLine = fmt.Sprintf("%s | Updated: %s", elapsedLine, updatedShort)
		}
		block2 = append(block2, fmt.Sprintf("<b>Elapsed:</b> %s", esc(elapsedLine)))
	}

	if graphLinkHTML != "" {
		block2 = append(block2, graphLinkHTML)
	}
	return strings.Join(block1, "\n") + "\n\n" + strings.Join(block2, "\n")
}

func firstPositive(vals ...float64) float64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func formatRTTMs(ms float64) string {
	if ms <= 0 {
		return "0 ms"
	}
	if ms < 10 {
		r := math.Round(ms*10) / 10
		if math.Abs(r-math.Round(r)) < 0.05 {
			return fmt.Sprintf("%.0f ms", math.Round(r))
		}
		return fmt.Sprintf("%.1f ms", r)
	}
	return fmt.Sprintf("%.0f ms", math.Round(ms))
}

func formatLossPctLabel(loss float64) string {
	if loss <= 0 {
		return "0% loss"
	}
	if loss >= 99.9 {
		return "100% loss"
	}
	if math.Abs(loss-math.Round(loss)) < 0.05 {
		return fmt.Sprintf("%.0f%% loss", math.Round(loss))
	}
	return fmt.Sprintf("%.1f%% loss", loss)
}

func formatCurrentProbeLine(st ProbeAlertStat) string {
	rtt := firstPositive(st.P50Ms, st.LastRTTMs, st.P95Ms)
	var meta []string
	meta = append(meta, formatLossPctLabel(st.LossPct))
	if st.BaselineMs > 0 {
		meta = append(meta, fmt.Sprintf("Base %s", formatRTTMs(st.BaselineMs)))
	}
	if st.AvgJitterMs >= 1.0 {
		meta = append(meta, fmt.Sprintf("Jitter %s", formatRTTMs(st.AvgJitterMs)))
	}
	if rtt > 0 {
		return fmt.Sprintf("%s (%s)", formatRTTMs(rtt), strings.Join(meta, " · "))
	}
	return strings.Join(meta, " · ")
}

func formatResolvedStatusLine(msg AlertMessage, totalProbes int) string {
	if msg.Metric == "probe_offline" {
		if msg.OnlineProbes > 0 && totalProbes > 0 {
			unit := "probes"
			if totalProbes == 1 {
				unit = "probe"
			}
			return fmt.Sprintf("Online (%d/%d %s active)", msg.OnlineProbes, totalProbes, unit)
		}
		return "Online"
	}
	if len(msg.CurrentProbes) == 0 {
		return ""
	}
	if len(msg.CurrentProbes) == 1 {
		return formatCurrentProbeLine(msg.CurrentProbes[0])
	}
	minRTT := math.MaxFloat64
	maxRTT := 0.0
	maxLoss := 0.0
	normalCount := 0
	for _, cp := range msg.CurrentProbes {
		rtt := firstPositive(cp.P50Ms, cp.LastRTTMs, cp.P95Ms)
		if rtt > 0 {
			if rtt < minRTT {
				minRTT = rtt
			}
			if rtt > maxRTT {
				maxRTT = rtt
			}
		}
		if cp.LossPct > maxLoss {
			maxLoss = cp.LossPct
		}
		if cp.LossPct < 50 && rtt > 0 {
			normalCount++
		}
	}
	denom := totalProbes
	if denom < len(msg.CurrentProbes) {
		denom = len(msg.CurrentProbes)
	}
	var meta []string
	if maxLoss <= 0 {
		meta = append(meta, "0% loss")
	} else {
		meta = append(meta, fmt.Sprintf("up to %s", formatLossPctLabel(maxLoss)))
	}
	meta = append(meta, fmt.Sprintf("%d/%d probes normal", normalCount, denom))
	if maxRTT > 0 && minRTT < math.MaxFloat64 {
		minStr := formatRTTMs(minRTT)
		maxStr := formatRTTMs(maxRTT)
		rttRange := minStr
		if minStr != maxStr {
			minNum := strings.TrimSuffix(minStr, " ms")
			rttRange = fmt.Sprintf("%s–%s", minNum, maxStr)
		}
		return fmt.Sprintf("%s (%s)", rttRange, strings.Join(meta, " · "))
	}
	return strings.Join(meta, " · ")
}

func formatHeaderConditionTitle(msg AlertMessage, sev string) string {
	switch msg.Metric {
	case "loss_pct":
		if msg.Value >= 99.9 {
			return "Connection Down"
		}
		if sev == "critical" {
			return "Severe Packet Loss"
		}
		return "Packet Loss"
	case "latency_p95":
		return "Slow Connection"
	case "jitter":
		return "High Jitter"
	case "baseline_spike_pct":
		return "Latency Spike"
	case "probe_offline":
		return "Probe Offline"
	default:
		return ""
	}
}

func formatActiveStatusLine(msg AlertMessage, totalProbes int) string {
	var singleStat *ProbeAlertStat
	if len(msg.ProbeBreakdown) == 1 {
		singleStat = &msg.ProbeBreakdown[0]
	} else if len(msg.CurrentProbes) == 1 {
		singleStat = &msg.CurrentProbes[0]
	}

	switch msg.Metric {
	case "loss_pct":
		if msg.Value >= 99.9 {
			var meta []string
			meta = append(meta, "No reply")
			if singleStat != nil && singleStat.BaselineMs > 0 {
				meta = append(meta, fmt.Sprintf("Base %s", formatRTTMs(singleStat.BaselineMs)))
			} else if len(msg.ProbeBreakdown) > 1 && totalProbes > 1 {
				meta = append(meta, fmt.Sprintf("%d of %d locations", len(msg.ProbeBreakdown), totalProbes))
			}
			return fmt.Sprintf("100%% loss (%s)", strings.Join(meta, " · "))
		}
		head := formatLossPctLabel(msg.Value)
		if singleStat != nil {
			rtt := firstPositive(singleStat.P50Ms, singleStat.LastRTTMs)
			if rtt > 0 {
				head = fmt.Sprintf("%s · %s", head, formatRTTMs(rtt))
			}
		}
		var meta []string
		if singleStat != nil && singleStat.P95Ms > 0 {
			meta = append(meta, fmt.Sprintf("Peak RTT %s", formatRTTMs(singleStat.P95Ms)))
		}
		if singleStat != nil && singleStat.BaselineMs > 0 {
			meta = append(meta, fmt.Sprintf("Base %s", formatRTTMs(singleStat.BaselineMs)))
		}
		if msg.Threshold > 0 {
			meta = append(meta, fmt.Sprintf("Limit %.0f%%", msg.Threshold))
		}
		if len(meta) > 0 {
			return fmt.Sprintf("%s (%s)", head, strings.Join(meta, " · "))
		}
		return head

	case "latency_p95":
		if len(msg.ProbeBreakdown) > 1 {
			minPeak := math.MaxFloat64
			maxPeak := 0.0
			maxLoss := 0.0
			for _, pb := range msg.ProbeBreakdown {
				if pb.P95Ms > 0 {
					if pb.P95Ms < minPeak {
						minPeak = pb.P95Ms
					}
					if pb.P95Ms > maxPeak {
						maxPeak = pb.P95Ms
					}
				}
				if pb.LossPct > maxLoss {
					maxLoss = pb.LossPct
				}
			}
			head := formatRTTMs(msg.Value)
			if maxPeak > 0 && minPeak < math.MaxFloat64 {
				minStr := formatRTTMs(minPeak)
				maxStr := formatRTTMs(maxPeak)
				if minStr != maxStr {
					head = fmt.Sprintf("%s–%s", strings.TrimSuffix(minStr, " ms"), maxStr)
				} else {
					head = maxStr
				}
			}
			var meta []string
			meta = append(meta, formatLossPctLabel(maxLoss))
			if msg.Threshold > 0 {
				meta = append(meta, fmt.Sprintf("Limit < %s", formatRTTMs(msg.Threshold)))
			}
			return fmt.Sprintf("%s (%s)", head, strings.Join(meta, " · "))
		}
		var meta []string
		if singleStat != nil {
			if avg := firstPositive(singleStat.P50Ms, singleStat.LastRTTMs); avg > 0 {
				meta = append(meta, fmt.Sprintf("Avg %s", formatRTTMs(avg)))
			}
			meta = append(meta, formatLossPctLabel(singleStat.LossPct))
			if singleStat.BaselineMs > 0 {
				meta = append(meta, fmt.Sprintf("Base %s", formatRTTMs(singleStat.BaselineMs)))
			}
		}
		if msg.Threshold > 0 {
			meta = append(meta, fmt.Sprintf("Limit < %s", formatRTTMs(msg.Threshold)))
		}
		if len(meta) > 0 {
			return fmt.Sprintf("%s (%s)", formatRTTMs(msg.Value), strings.Join(meta, " · "))
		}
		return formatRTTMs(msg.Value)

	case "jitter":
		var meta []string
		if singleStat != nil {
			if avg := firstPositive(singleStat.P50Ms, singleStat.LastRTTMs); avg > 0 {
				meta = append(meta, fmt.Sprintf("Avg %s", formatRTTMs(avg)))
			}
			meta = append(meta, formatLossPctLabel(singleStat.LossPct))
		}
		if msg.Threshold > 0 {
			meta = append(meta, fmt.Sprintf("Limit < %s", formatRTTMs(msg.Threshold)))
		}
		if len(meta) > 0 {
			return fmt.Sprintf("%s jitter (%s)", formatRTTMs(msg.Value), strings.Join(meta, " · "))
		}
		return fmt.Sprintf("%s jitter", formatRTTMs(msg.Value))

	case "baseline_spike_pct":
		head := fmt.Sprintf("+%.0f%% spike", msg.Value)
		if singleStat != nil && singleStat.BaselineMs > 0 {
			head = fmt.Sprintf("+%.0f%% vs Base %s", msg.Value, formatRTTMs(singleStat.BaselineMs))
		}
		var meta []string
		if singleStat != nil && singleStat.P95Ms > 0 {
			meta = append(meta, fmt.Sprintf("Peak RTT %s", formatRTTMs(singleStat.P95Ms)))
		}
		if singleStat != nil {
			meta = append(meta, formatLossPctLabel(singleStat.LossPct))
		}
		if msg.Threshold > 0 {
			meta = append(meta, fmt.Sprintf("Limit +%.0f%%", msg.Threshold))
		}
		if len(meta) > 0 {
			return fmt.Sprintf("%s (%s)", head, strings.Join(meta, " · "))
		}
		return head

	case "probe_offline":
		if msg.QuorumCount > 0 && totalProbes > 0 {
			unit := "probes"
			if totalProbes == 1 {
				unit = "probe"
			}
			return fmt.Sprintf("Offline %s (%d/%d %s offline)", formatDurationCompact(int64(msg.Value)), msg.QuorumCount, totalProbes, unit)
		}
		return fmt.Sprintf("Offline %s", formatDurationCompact(int64(msg.Value)))

	default:
		return formatPlainCondition(msg)
	}
}

func formatTargetContextHTML(msg AlertMessage) string {
	esc := html.EscapeString
	var parts []string
	if host := strings.TrimSpace(msg.TargetHost); host != "" {
		parts = append(parts, fmt.Sprintf("<code>%s</code>", esc(host)))
	}
	if proto := strings.TrimSpace(msg.TargetProtocol); proto != "" {
		parts = append(parts, esc(proto))
	}
	if grp := strings.TrimSpace(msg.GroupName); grp != "" {
		parts = append(parts, esc(grp))
	}
	return strings.Join(parts, " · ")
}

func formatMTRHopHTML(mtr string) string {
	esc := html.EscapeString
	s := strings.TrimSpace(mtr)
	openIdx := strings.Index(s, "(")
	closeIdx := strings.Index(s, ")")
	if openIdx <= 0 || closeIdx <= openIdx+1 {
		return esc(s)
	}
	prefix := strings.TrimSpace(s[:openIdx])
	inside := strings.TrimSpace(s[openIdx+1 : closeIdx])
	suffix := s[closeIdx+1:]
	if inside == "*" {
		return esc(s)
	}
	if slashIdx := strings.Index(inside, " / "); slashIdx > 0 {
		host := strings.TrimSpace(inside[:slashIdx])
		ip := strings.TrimSpace(inside[slashIdx+3:])
		return fmt.Sprintf("%s %s (<code>%s</code>)%s", esc(prefix), esc(host), esc(ip), esc(suffix))
	}
	return fmt.Sprintf("%s (<code>%s</code>)%s", esc(prefix), esc(inside), esc(suffix))
}

func formatDashboardZoomLinkHTML(msg AlertMessage) string {
	if custom := strings.TrimSpace(msg.GraphURL); custom != "" {
		return fmt.Sprintf(`<a href="%s">Open Live Graph</a>`, html.EscapeString(custom))
	}
	base := strings.TrimRight(strings.TrimSpace(msg.DashboardBaseURL), "/")
	if base == "" || msg.TargetID == nil || *msg.TargetID == uuid.Nil {
		return ""
	}
	href := fmt.Sprintf("%s/?zoom=%s", base, url.QueryEscape(msg.TargetID.String()))
	return fmt.Sprintf(`<a href="%s">Open Live Graph</a>`, html.EscapeString(href))
}

func formatProbeStatDetail(metric string, st ProbeAlertStat) string {
	if metric == "probe_offline" || st.OfflineSec > 0 {
		return fmt.Sprintf("offline %s", formatDurationCompact(int64(st.OfflineSec)))
	}
	if st.LossPct >= 99.9 {
		return "100% loss"
	}
	var parts []string
	if st.LossPct > 0 {
		parts = append(parts, formatLossPctLabel(st.LossPct))
	} else if metric == "loss_pct" {
		parts = append(parts, "0% loss")
	}
	if st.P95Ms > 0 {
		parts = append(parts, fmt.Sprintf("Peak RTT %s", formatRTTMs(st.P95Ms)))
	}
	if metric == "baseline_spike_pct" && st.BaselineSpikePct > 0 {
		if st.BaselineMs > 0 {
			parts = append(parts, fmt.Sprintf("+%.0f%% vs Base %s", st.BaselineSpikePct, formatRTTMs(st.BaselineMs)))
		} else {
			parts = append(parts, fmt.Sprintf("+%.0f%% spike", st.BaselineSpikePct))
		}
	} else if metric == "latency_p95" && st.BaselineMs > 0 {
		parts = append(parts, fmt.Sprintf("Base %s", formatRTTMs(st.BaselineMs)))
	}
	if st.AvgJitterMs > 0 && (metric == "jitter" || st.AvgJitterMs >= 1.0) {
		parts = append(parts, fmt.Sprintf("jitter %s", formatRTTMs(st.AvgJitterMs)))
	}
	return strings.Join(parts, ", ")
}

func formatSingleProbeDetail(msg AlertMessage, probeName string) string {
	for _, pb := range msg.ProbeBreakdown {
		if pb.ProbeName == probeName {
			if d := formatProbeStatDetail(msg.Metric, pb); d != "" {
				return d
			}
		}
	}
	if len(msg.ProbeBreakdown) == 1 {
		if d := formatProbeStatDetail(msg.Metric, msg.ProbeBreakdown[0]); d != "" {
			return d
		}
	}
	switch msg.Metric {
	case "loss_pct":
		if msg.Value >= 99.9 {
			return "100% loss"
		}
		if msg.Value > 0 {
			return formatLossPctLabel(msg.Value)
		}
	case "latency_p95":
		if msg.Value > 0 {
			return fmt.Sprintf("Peak RTT %s", formatRTTMs(msg.Value))
		}
	case "jitter":
		if msg.Value > 0 {
			return fmt.Sprintf("jitter %s", formatRTTMs(msg.Value))
		}
	case "baseline_spike_pct":
		if msg.Value > 0 {
			return fmt.Sprintf("+%.0f%% spike", msg.Value)
		}
	case "probe_offline":
		if msg.Value > 0 {
			return fmt.Sprintf("offline %s", formatDurationCompact(int64(msg.Value)))
		}
	}
	return ""
}

func resolveEffectiveSeverity(msg AlertMessage) string {
	switch strings.ToLower(strings.TrimSpace(msg.Severity)) {
	case "critical":
		return "critical"
	case "warn":
		return "warn"
	case "ok":
		return "ok"
	case "test":
		return "test"
	}
	switch msg.Status {
	case "RESOLVED":
		return "ok"
	case "TEST":
		return "test"
	case "ESCALATED":
		return "critical"
	default:
		if msg.Metric == "probe_offline" || (msg.Metric == "loss_pct" && msg.Value >= 50) {
			return "critical"
		}
		return "warn"
	}
}

func formatTargetDisplay(name, host string) string {
	n := strings.TrimSpace(name)
	h := strings.TrimSpace(host)
	if n == "" {
		return h
	}
	if h == "" || strings.EqualFold(n, h) {
		return n
	}
	return fmt.Sprintf("%s (%s)", n, h)
}

func formatPlainCondition(msg AlertMessage) string {
	switch msg.Metric {
	case "loss_pct":
		if msg.Value >= 99.9 {
			return "Connection Down (100% failed)"
		}
		if msg.Value >= 50 {
			return fmt.Sprintf("Severe Connection Loss (%.1f%% failed, limit %.0f%%)", msg.Value, msg.Threshold)
		}
		return fmt.Sprintf("Unstable Connection (%.1f%% packet loss, limit %.0f%%)", msg.Value, msg.Threshold)
	case "latency_p95":
		return fmt.Sprintf("Slow Connection (%.0f ms, normal < %.0f ms)", msg.Value, msg.Threshold)
	case "jitter":
		return fmt.Sprintf("Unstable Speed (%.0f ms variation, normal < %.0f ms)", msg.Value, msg.Threshold)
	case "baseline_spike_pct":
		return fmt.Sprintf("Slower Than Usual (+%.0f%% slower, limit +%.0f%%)", msg.Value, msg.Threshold)
	case "probe_offline":
		return fmt.Sprintf("Monitoring Probe Offline (offline %s)", formatDurationCompact(int64(msg.Value)))
	default:
		if msg.Summary != "" {
			return msg.Summary
		}
		return "Connection issue detected"
	}
}

func formatPeakLabel(metric string, peak float64) string {
	if peak <= 0 {
		return ""
	}
	switch metric {
	case "loss_pct":
		if peak >= 99.9 {
			return "100% failed"
		}
		return fmt.Sprintf("%.1f%% failed", peak)
	case "latency_p95":
		return fmt.Sprintf("%.0f ms", peak)
	case "jitter":
		return fmt.Sprintf("%.0f ms variation", peak)
	case "baseline_spike_pct":
		return fmt.Sprintf("+%.0f%% slower", peak)
	case "probe_offline":
		return fmt.Sprintf("offline %s", formatDurationCompact(int64(peak)))
	default:
		return ""
	}
}

func formatDurationCompact(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm %02ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func FormatDurationSLA(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	compact := formatDurationCompact(sec)
	if sec < 60 {
		return compact
	}
	return fmt.Sprintf("%s (%ds)", compact, sec)
}

func resolveAlertLocation(overrideTZ string) (*time.Location, string) {
	tzName := strings.TrimSpace(overrideTZ)
	if tzName == "" {
		tzName = strings.TrimSpace(os.Getenv("ALERT_TIMEZONE"))
	}
	if tzName == "" {
		tzName = strings.TrimSpace(os.Getenv("TZ"))
	}
	if tzName == "" {
		tzName = "Asia/Jakarta"
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		if tzName == "Asia/Jakarta" {
			return time.FixedZone("WIB", 7*3600), "Asia/Jakarta"
		}
		return time.UTC, "UTC"
	}
	return loc, tzName
}

func formatAlertTimestamp(raw string, overrideTZ ...string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "-"
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return raw
		}
	}
	tzOverride := ""
	if len(overrideTZ) > 0 {
		tzOverride = overrideTZ[0]
	}
	loc, tzName := resolveAlertLocation(tzOverride)
	localT := t.In(loc)
	zoneAbbr, _ := localT.Zone()
	if tzName == "Asia/Jakarta" && (zoneAbbr == "+07" || zoneAbbr == "") {
		zoneAbbr = "WIB"
	}
	return localT.Format("02 Jan 2006 15:04:05") + " " + zoneAbbr
}

func formatAlertTimeShort(raw string, overrideTZ ...string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return raw
		}
	}
	tzOverride := ""
	if len(overrideTZ) > 0 {
		tzOverride = overrideTZ[0]
	}
	loc, tzName := resolveAlertLocation(tzOverride)
	localT := t.In(loc)
	zoneAbbr, _ := localT.Zone()
	if tzName == "Asia/Jakarta" && (zoneAbbr == "+07" || zoneAbbr == "") {
		zoneAbbr = "WIB"
	}
	return localT.Format("15:04:05") + " " + zoneAbbr
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func (n *Notifier) SendWebhook(ctx context.Context, webhookURL string, msg AlertMessage) error {
	if webhookURL == "" {
		return fmt.Errorf("webhook_url required")
	}
	if n.enforceWebhookPolicy {
		if err := ValidateWebhookURL(webhookURL, n.webhookAllowPrivate); err != nil {
			return err
		}
	}

	sev := resolveEffectiveSeverity(msg)
	color := 0xF59E0B // Amber (WARN)
	tag := "WARN"
	if sev == "critical" {
		color = 0xF43F5E // Rose (DOWN)
		tag = "DOWN"
	} else if msg.Status == "RESOLVED" || sev == "ok" {
		color = 0x10B981 // Emerald (OK)
		tag = "OK"
	} else if msg.Status == "TEST" || sev == "test" {
		color = 0x06B6D4 // Cyan (TEST)
		tag = "TEST"
	}

	desc := msg.Summary
	if desc == "" && msg.Status != "RESOLVED" && msg.Status != "TEST" {
		desc = formatPlainCondition(msg)
	}
	fields := []map[string]any{
		{"name": "Target", "value": formatTargetDisplay(msg.TargetName, msg.TargetHost), "inline": true},
		{"name": "Detected From", "value": strings.Join(msg.AffectedProbes, ", "), "inline": true},
	}
	var currentStatus string
	if msg.Status == "RESOLVED" || sev == "ok" {
		currentStatus = formatResolvedStatusLine(msg, msg.TotalProbes)
	} else if msg.Status != "TEST" && sev != "test" {
		currentStatus = formatActiveStatusLine(msg, msg.TotalProbes)
	}
	if currentStatus != "" {
		fields = append(fields, map[string]any{"name": "Current Status", "value": currentStatus, "inline": false})
	}
	if msg.PeakValue > 0 {
		if peakText := formatPeakLabel(msg.Metric, msg.PeakValue); peakText != "" {
			fields = append(fields, map[string]any{"name": "Peak", "value": peakText, "inline": true})
		}
	}
	if msg.MTRBottleneck != "" {
		fields = append(fields, map[string]any{"name": "MTR Hop", "value": msg.MTRBottleneck, "inline": false})
	}
	if msg.StartedAt != "" {
		fields = append(fields, map[string]any{"name": "Start", "value": formatAlertTimestamp(msg.StartedAt, msg.Timezone), "inline": true})
	}
	if msg.Status == "RESOLVED" {
		if msg.ResolvedAt != "" {
			fields = append(fields, map[string]any{"name": "End", "value": formatAlertTimestamp(msg.ResolvedAt, msg.Timezone), "inline": true})
		}
		fields = append(fields, map[string]any{"name": "Duration", "value": FormatDurationSLA(msg.DurationSec), "inline": true})
	}

	payload := map[string]any{
		"content": fmt.Sprintf("[%s] %s — %s (%s)", tag, msg.RuleName, msg.TargetName, desc),
		"embeds": []map[string]any{
			{
				"title":       fmt.Sprintf("Smoker %s: %s", tag, msg.TargetName),
				"description": desc,
				"color":       color,
				"fields":      fields,
				"timestamp":   msg.Timestamp,
			},
		},
		"smoker_event": msg,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	httpClient := n.webhookClient
	if httpClient == nil {
		httpClient = n.client
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return &WebhookStatusError{
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(respBody)),
		}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}
