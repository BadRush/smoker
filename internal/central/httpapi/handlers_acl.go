package httpapi

import (
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"smoker/internal/central/auth"
	"smoker/internal/central/db"
	"smoker/internal/central/ingress"
)

const maxACLCIDRsPerZone = 64

var validSubUsernameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,64}$`)

type aclSettingsResponse struct {
	IPACLEnabled     bool      `json:"ip_acl_enabled"`
	WebAllowCIDRs    []string  `json:"web_allow_cidrs"`
	TVACLMode        string    `json:"tv_acl_mode"`
	TVAllowCIDRs     []string  `json:"tv_allow_cidrs"`
	ProbeACLMode     string    `json:"probe_acl_mode"`
	ProbeAllowCIDRs  []string  `json:"probe_allow_cidrs"`
	AllowPublicShare bool      `json:"allow_public_share"`
	DetectedClientIP string    `json:"detected_client_ip"`
	SubUserEnabled   bool      `json:"sub_user_enabled"`
	SubUsername      string    `json:"sub_username"`
	SubRole          string    `json:"sub_role"`
	SubPasswordSet   bool      `json:"sub_password_set"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type aclUpdateRequest struct {
	IPACLEnabled     bool     `json:"ip_acl_enabled"`
	WebAllowCIDRs    []string `json:"web_allow_cidrs"`
	TVACLMode        string   `json:"tv_acl_mode"`
	TVAllowCIDRs     []string `json:"tv_allow_cidrs"`
	ProbeACLMode     string   `json:"probe_acl_mode"`
	ProbeAllowCIDRs  []string `json:"probe_allow_cidrs"`
	AllowPublicShare *bool    `json:"allow_public_share"`
	AllowSelfLockout bool     `json:"allow_self_lockout"`
	SubUserEnabled   bool     `json:"sub_user_enabled"`
	SubUsername      string   `json:"sub_username"`
	SubRole          string   `json:"sub_role"`
	SubPassword      *string  `json:"sub_password"`
	ClearSubUser     bool     `json:"clear_sub_user"`
}

func (s *Server) detectedClientIP(r *http.Request) string {
	ipStr := strings.TrimSpace(auth.ClientIP(r, s.trustedProxies))
	if addr, err := netip.ParseAddr(ipStr); err == nil {
		return addr.Unmap().String()
	}
	return ipStr
}

func (s *Server) isTrustedLoopbackRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get(auth.LoopbackBypassHeader)) != "1" {
		return false
	}
	if s.trustedProxies == nil {
		return true
	}
	return s.trustedProxies.IsTrustedAddr(r.RemoteAddr)
}

func (s *Server) buildACLResponse(r *http.Request, st db.SecurityACLSettings) aclSettingsResponse {
	webCIDRs := st.WebAllowCIDRs
	if webCIDRs == nil {
		webCIDRs = []string{}
	}
	tvCIDRs := st.TVAllowCIDRs
	if tvCIDRs == nil {
		tvCIDRs = []string{}
	}
	probeCIDRs := st.ProbeAllowCIDRs
	if probeCIDRs == nil {
		probeCIDRs = []string{}
	}
	tvMode := st.TVACLMode
	if tvMode == "" {
		tvMode = "follow_web"
	}
	probeMode := st.ProbeACLMode
	if probeMode == "" {
		probeMode = "any"
	}
	subRole := auth.NormalizeRole(st.SubRole)
	if subRole == "" || subRole == auth.RoleAdmin {
		subRole = auth.RoleReadOnly
	}
	return aclSettingsResponse{
		IPACLEnabled:     st.IPACLEnabled,
		WebAllowCIDRs:    webCIDRs,
		TVACLMode:        tvMode,
		TVAllowCIDRs:     tvCIDRs,
		ProbeACLMode:     probeMode,
		ProbeAllowCIDRs:  probeCIDRs,
		AllowPublicShare: st.AllowPublicShare,
		DetectedClientIP: s.detectedClientIP(r),
		SubUserEnabled:   st.SubUserEnabled,
		SubUsername:      st.SubUsername,
		SubRole:          subRole,
		SubPasswordSet:   st.SubPasswordHash != "",
		UpdatedAt:        st.UpdatedAt,
	}
}

func (s *Server) handleGetACLSettings(w http.ResponseWriter, r *http.Request) {
	aclStore, ok := s.store.(SecurityACLStore)
	if !ok || aclStore == nil {
		pol := auth.DefaultACLPolicy()
		if s.acl != nil {
			pol = s.acl.Policy()
		}
		writeJSON(w, http.StatusOK, s.buildACLResponse(r, db.SecurityACLSettings{
			IPACLEnabled:     pol.IPACLEnabled,
			WebAllowCIDRs:    pol.WebAllowCIDRs,
			TVACLMode:        pol.TVACLMode,
			TVAllowCIDRs:     pol.TVAllowCIDRs,
			ProbeACLMode:     pol.ProbeACLMode,
			ProbeAllowCIDRs:  pol.ProbeAllowCIDRs,
			AllowPublicShare: pol.AllowPublicShare,
			SubRole:          auth.RoleReadOnly,
		}))
		return
	}

	st, err := aclStore.GetSecurityACLSettings(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.buildACLResponse(r, st))
}

func (s *Server) handleUpdateACLSettings(w http.ResponseWriter, r *http.Request) {
	aclStore, ok := s.store.(SecurityACLStore)
	if !ok || aclStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "acl_store_unavailable", "Security ACL store is not configured")
		return
	}

	var req aclUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid ACL settings payload")
		return
	}

	prev, err := aclStore.GetSecurityACLSettings(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}

	webCIDRs, _, err := auth.NormalizeAndValidateCIDRs(req.WebAllowCIDRs)
	if err != nil {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Web UI & API CIDRs: "+err.Error())
		return
	}
	if len(webCIDRs) > maxACLCIDRsPerZone {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", fmt.Sprintf("web_allow_cidrs cannot exceed %d entries", maxACLCIDRsPerZone))
		return
	}

	tvCIDRs, _, err := auth.NormalizeAndValidateCIDRs(req.TVAllowCIDRs)
	if err != nil {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "TV Display CIDRs: "+err.Error())
		return
	}
	if len(tvCIDRs) > maxACLCIDRsPerZone {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", fmt.Sprintf("tv_allow_cidrs cannot exceed %d entries", maxACLCIDRsPerZone))
		return
	}

	probeCIDRs, _, err := auth.NormalizeAndValidateCIDRs(req.ProbeAllowCIDRs)
	if err != nil {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Remote Probe CIDRs: "+err.Error())
		return
	}
	if len(probeCIDRs) > maxACLCIDRsPerZone {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", fmt.Sprintf("probe_allow_cidrs cannot exceed %d entries", maxACLCIDRsPerZone))
		return
	}

	tvMode := strings.ToLower(strings.TrimSpace(req.TVACLMode))
	if tvMode == "" {
		tvMode = "follow_web"
	}
	switch tvMode {
	case "follow_web", "custom", "open":
	default:
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "tv_acl_mode must be follow_web, custom, or open")
		return
	}

	probeMode := strings.ToLower(strings.TrimSpace(req.ProbeACLMode))
	if probeMode == "" {
		probeMode = "any"
	}
	switch probeMode {
	case "any", "custom":
	default:
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "probe_acl_mode must be any or custom")
		return
	}

	allowShare := prev.AllowPublicShare
	if req.AllowPublicShare != nil {
		allowShare = *req.AllowPublicShare
	}

	if req.IPACLEnabled {
		if len(webCIDRs) == 0 {
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "At least one Web UI & API allowed IP/CIDR is required when IP ACL is enabled")
			return
		}
		if tvMode == "custom" && len(tvCIDRs) == 0 {
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "At least one TV Display allowed IP/CIDR is required when TV ACL mode is custom")
			return
		}
		if probeMode == "custom" && len(probeCIDRs) == 0 {
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "At least one Remote Probe allowed IP/CIDR is required when Probe ACL mode is custom")
			return
		}

		detectedIP := s.detectedClientIP(r)
		if !req.AllowSelfLockout && !s.isTrustedLoopbackRequest(r) {
			if detectedIP == "" || !auth.CIDRsContainIP(webCIDRs, detectedIP) {
				writeProblem(
					w,
					r,
					http.StatusUnprocessableEntity,
					"self_lockout_prevented",
					fmt.Sprintf("Your current IP (%s) is not covered by Web UI & API Allowed CIDRs. Add your IP first to prevent locking yourself out.", detectedIP),
				)
				return
			}
		}
	}

	adminUsername := strings.TrimSpace(auth.UsernameFromCtx(r.Context()))
	if adminCfg, err := aclStore.GetAdminConfig(r.Context()); err == nil && strings.TrimSpace(adminCfg.Username) != "" {
		adminUsername = strings.TrimSpace(adminCfg.Username)
	}

	in := db.SecurityACLUpdateInput{
		IPACLEnabled:     req.IPACLEnabled,
		WebAllowCIDRs:    webCIDRs,
		TVACLMode:        tvMode,
		TVAllowCIDRs:     tvCIDRs,
		ProbeACLMode:     probeMode,
		ProbeAllowCIDRs:  probeCIDRs,
		AllowPublicShare: allowShare,
	}

	if req.ClearSubUser {
		in.SubUserEnabled = false
		in.SubUsername = ""
		in.SubRole = auth.RoleReadOnly
		in.UpdateSubPassword = true
		in.SubPasswordHash = ""
	} else {
		subRole := strings.ToLower(strings.TrimSpace(req.SubRole))
		if subRole == "" {
			subRole = prev.SubRole
		}
		if subRole == "" {
			subRole = auth.RoleReadOnly
		}
		if subRole != auth.RoleReadOnly && subRole != auth.RoleOperator {
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "sub_role must be readonly or operator")
			return
		}

		subUsername := strings.TrimSpace(req.SubUsername)
		if subUsername != "" {
			if !validSubUsernameRe.MatchString(subUsername) {
				writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Restricted username must be 3..64 characters (letters, numbers, '.', '_', '-')")
				return
			}
			if adminUsername != "" && strings.EqualFold(subUsername, adminUsername) {
				writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Restricted username cannot match the administrator username")
				return
			}
		}

		hasNewPassword := req.SubPassword != nil && *req.SubPassword != ""
		if hasNewPassword {
			pw := *req.SubPassword
			if len(pw) < 8 || len(pw) > 72 {
				writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Restricted user password must be between 8 and 72 characters")
				return
			}
			hash, err := auth.HashPassword(pw)
			if err != nil {
				writeProblem(w, r, http.StatusBadRequest, "validation_error", err.Error())
				return
			}
			in.UpdateSubPassword = true
			in.SubPasswordHash = hash
		}

		if req.SubUserEnabled {
			if subUsername == "" {
				writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Username is required when restricted user is enabled")
				return
			}
			if !hasNewPassword && prev.SubPasswordHash == "" {
				writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Password (at least 8 characters) is required when enabling restricted user")
				return
			}
		}

		in.SubUserEnabled = req.SubUserEnabled
		in.SubUsername = subUsername
		in.SubRole = subRole
	}

	nextPolicy := ingress.ACLPolicyFromSettings(db.SecurityACLSettings{
		IPACLEnabled:     in.IPACLEnabled,
		WebAllowCIDRs:    in.WebAllowCIDRs,
		TVACLMode:        in.TVACLMode,
		TVAllowCIDRs:     in.TVAllowCIDRs,
		ProbeACLMode:     in.ProbeACLMode,
		ProbeAllowCIDRs:  in.ProbeAllowCIDRs,
		AllowPublicShare: in.AllowPublicShare,
	})

	if s.ingress != nil {
		if err := s.ingress.ApplyACL(r.Context(), nextPolicy); err != nil {
			writeProblem(w, r, http.StatusBadGateway, "gateway_apply_failed", err.Error())
			return
		}
	}

	saved, err := aclStore.UpdateSecurityACLSettings(r.Context(), in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}

	s.syncRuntimeACLAndSession(saved)
	writeJSON(w, http.StatusOK, s.buildACLResponse(r, saved))
}
