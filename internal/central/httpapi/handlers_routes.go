package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"smoker/internal/central/alerts"
	"smoker/internal/central/auth"
	"smoker/internal/central/db"
)

type notificationRoutePayload struct {
	ScopeType        string  `json:"scope_type"`
	TargetID         *string `json:"target_id"`
	GroupID          *string `json:"group_id"`
	ChannelID        string  `json:"channel_id"`
	TelegramThreadID *int64  `json:"telegram_thread_id"`
	TopicLabel       string  `json:"topic_label"`
	SeverityFilter   string  `json:"severity_filter"`
	Enabled          *bool   `json:"enabled"`
}

func (s *Server) handleListNotificationRoutes(w http.ResponseWriter, r *http.Request) {
	routes, err := s.store.ListNotificationRoutes(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, routes)
}

func (s *Server) validateNotificationRouteInput(ctx context.Context, req notificationRoutePayload, defaultEnabled bool) (db.NotificationRouteInput, int, string, string) {
	scope := strings.ToLower(strings.TrimSpace(req.ScopeType))
	if scope != "target" && scope != "group" && scope != "default" {
		return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "scope_type must be target, group, or default"
	}

	var targetID *uuid.UUID
	var groupID *uuid.UUID

	switch scope {
	case "target":
		if req.TargetID == nil || strings.TrimSpace(*req.TargetID) == "" {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "target_id is required for target scope"
		}
		parsed, err := uuid.Parse(strings.TrimSpace(*req.TargetID))
		if err != nil || parsed == uuid.Nil {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "invalid target_id"
		}
		if _, err := s.store.GetTarget(ctx, parsed); err != nil {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "referenced target not found"
		}
		targetID = &parsed
	case "group":
		if req.GroupID == nil || strings.TrimSpace(*req.GroupID) == "" {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "group_id is required for group scope"
		}
		parsed, err := uuid.Parse(strings.TrimSpace(*req.GroupID))
		if err != nil || parsed == uuid.Nil {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "invalid group_id"
		}
		groups, err := s.store.ListGroups(ctx)
		if err != nil {
			return db.NotificationRouteInput{}, http.StatusInternalServerError, "store_error", "failed to verify target group"
		}
		foundGroup := false
		for _, g := range groups {
			if g.ID == parsed {
				foundGroup = true
				break
			}
		}
		if !foundGroup {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "referenced group not found"
		}
		groupID = &parsed
	case "default":
		targetID = nil
		groupID = nil
	}

	chID, err := uuid.Parse(strings.TrimSpace(req.ChannelID))
	if err != nil || chID == uuid.Nil {
		return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "valid channel_id is required"
	}
	ch, err := s.store.GetAlertChannel(ctx, chID)
	if err != nil {
		return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "referenced channel not found"
	}

	var threadID *int64
	if req.TelegramThreadID != nil {
		if *req.TelegramThreadID <= 0 {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "telegram_thread_id must be a positive integer"
		}
		if ch.Type != "telegram" {
			return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "telegram_thread_id is only supported on Telegram channels"
		}
		v := *req.TelegramThreadID
		threadID = &v
	}

	topicLabel := strings.TrimSpace(req.TopicLabel)
	if utf8.RuneCountInString(topicLabel) > 60 {
		return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "topic_label must be 60 characters or fewer"
	}

	sev := strings.ToLower(strings.TrimSpace(req.SeverityFilter))
	if sev == "" {
		sev = "inherit"
	}
	if sev != "inherit" && sev != "all" && sev != "critical" {
		return db.NotificationRouteInput{}, http.StatusBadRequest, "validation_error", "severity_filter must be inherit, all, or critical"
	}

	enabled := defaultEnabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	return db.NotificationRouteInput{
		ScopeType:        scope,
		TargetID:         targetID,
		GroupID:          groupID,
		ChannelID:        chID,
		TelegramThreadID: threadID,
		TopicLabel:       topicLabel,
		SeverityFilter:   sev,
		Enabled:          enabled,
	}, 0, "", ""
}

func (s *Server) handleCreateNotificationRoute(w http.ResponseWriter, r *http.Request) {
	var req notificationRoutePayload
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	in, status, code, msg := s.validateNotificationRouteInput(r.Context(), req, true)
	if status != 0 {
		writeProblem(w, r, status, code, msg)
		return
	}
	created, err := s.store.CreateNotificationRoute(r.Context(), in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdateNotificationRoute(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	existing, err := s.store.GetNotificationRoute(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}

	var req notificationRoutePayload
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}

	// Fast toggle path: allow PUT { "enabled": true|false } without resending entire route config.
	if strings.TrimSpace(req.ScopeType) == "" && strings.TrimSpace(req.ChannelID) == "" && req.Enabled != nil {
		in := db.NotificationRouteInput{
			ScopeType:        existing.ScopeType,
			TargetID:         existing.TargetID,
			GroupID:          existing.GroupID,
			ChannelID:        existing.ChannelID,
			TelegramThreadID: existing.TelegramThreadID,
			TopicLabel:       existing.TopicLabel,
			SeverityFilter:   existing.SeverityFilter,
			Enabled:          *req.Enabled,
		}
		updated, err := s.store.UpdateNotificationRoute(r.Context(), id, in)
		if err != nil {
			handleStoreErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
		return
	}

	in, status, code, msg := s.validateNotificationRouteInput(r.Context(), req, existing.Enabled)
	if status != 0 {
		writeProblem(w, r, status, code, msg)
		return
	}
	updated, err := s.store.UpdateNotificationRoute(r.Context(), id, in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteNotificationRoute(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteNotificationRoute(r.Context(), id); err != nil {
		handleStoreErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestNotificationRoute(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	route, err := s.store.GetNotificationRoute(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	ch, err := s.store.GetAlertChannel(r.Context(), route.ChannelID)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	plain, err := auth.DecryptAESGCM(s.aesKey, ch.ConfigEncrypted)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "decrypt_error", "Failed to decrypt channel credentials")
		return
	}
	var sec alerts.ChannelSecret
	if err := json.Unmarshal(plain, &sec); err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "decode_error", "Corrupt channel configuration")
		return
	}

	effectiveThreadID := sec.ThreadID
	if ch.Type == "telegram" && route.TelegramThreadID != nil && *route.TelegramThreadID > 0 {
		effectiveThreadID = *route.TelegramThreadID
	}

	scopeLabel := "Default Fallback"
	switch route.ScopeType {
	case "target":
		if route.TargetID != nil {
			if t, err := s.store.GetTarget(r.Context(), *route.TargetID); err == nil {
				scopeLabel = "Target: " + t.Name
			} else {
				scopeLabel = "Target Route"
			}
		}
	case "group":
		if route.GroupID != nil {
			if groups, err := s.store.ListGroups(r.Context()); err == nil {
				for _, g := range groups {
					if g.ID == *route.GroupID {
						scopeLabel = "Group: " + g.Name
						break
					}
				}
			}
			if scopeLabel == "Default Fallback" {
				scopeLabel = "Group Route"
			}
		}
	}

	alertingState := "ON"
	explicitBase := ""
	effectiveTZ := ""
	if st, err := s.store.GetSettings(r.Context()); err == nil {
		if !st.AlertingEnabled {
			alertingState = "OFF"
		}
		explicitBase = st.PublicBaseURL
		if tz := strings.TrimSpace(st.AlertTimezone); tz != "" {
			effectiveTZ = tz
		}
	}
	effectiveBaseURL := s.effectivePublicBaseURL(explicitBase)

	effectiveFilter := route.SeverityFilter
	if effectiveFilter == "" || effectiveFilter == "inherit" {
		effectiveFilter = ch.SeverityFilter
	}
	sevLabel := "All severities"
	if strings.EqualFold(effectiveFilter, "critical") {
		sevLabel = "Critical only"
	}

	topicDesc := ""
	if ch.Type == "telegram" {
		if route.TopicLabel != "" && effectiveThreadID > 0 {
			topicDesc = fmt.Sprintf("#%s (thread:%d)", route.TopicLabel, effectiveThreadID)
		} else if route.TopicLabel != "" {
			topicDesc = "#" + route.TopicLabel
		} else if effectiveThreadID > 0 {
			topicDesc = fmt.Sprintf("thread:%d", effectiveThreadID)
		} else {
			topicDesc = "main chat"
		}
	} else if route.TopicLabel != "" {
		topicDesc = "#" + route.TopicLabel
	}

	channelSummary := fmt.Sprintf("%s (%s)", ch.Name, sevLabel)
	if topicDesc != "" {
		channelSummary = fmt.Sprintf("%s · %s (%s)", ch.Name, topicDesc, sevLabel)
	}

	msg := alerts.AlertMessage{
		Status:           "TEST",
		Severity:         "test",
		RuleName:         "Route Verification",
		TargetName:       scopeLabel,
		Metric:           "latency_p95",
		QuorumCount:      1,
		QuorumRequired:   1,
		AffectedProbes:   []string{"Local Central Probe"},
		Summary:          fmt.Sprintf("Route verified · Alerting %s", alertingState),
		ChannelSummary:   channelSummary,
		DashboardBaseURL: effectiveBaseURL,
		Timezone:         effectiveTZ,
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
	}

	var sendErr error
	switch ch.Type {
	case "telegram":
		sendErr = s.notifier.SendTelegram(r.Context(), sec.BotToken, sec.ChatID, effectiveThreadID, msg)
	case "webhook":
		sendErr = s.notifier.SendWebhook(r.Context(), sec.WebhookURL, msg)
	}
	if sendErr != nil {
		slog.Warn("test notification route delivery failed",
			"route_id", route.ID.String(),
			"channel_id", ch.ID.String(),
			"thread_id", effectiveThreadID,
			"err", sendErr,
		)
		if ch.Type == "webhook" {
			writeProblem(w, r, http.StatusBadGateway, "delivery_failed", alerts.PublicWebhookDeliveryError(sendErr))
			return
		}
		writeProblem(w, r, http.StatusBadGateway, "delivery_failed", sendErr.Error())
		return
	}

	okMsg := fmt.Sprintf("Test notification delivered to %s", ch.Name)
	if topicDesc != "" {
		okMsg = fmt.Sprintf("Test notification delivered to %s · %s", ch.Name, topicDesc)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"message":   okMsg,
		"thread_id": effectiveThreadID,
	})
}
