package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func (s *Server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if token == "" {
		http.NotFound(w, r)
		return
	}

	u, err := s.store.GetUserBySubToken(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "subscription not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	setTrafficActor(r.Context(), u.Username)
	setTrafficTarget(r.Context(), traffic.CategoryPortalWeb, "/sub")

	now := s.nowFunc()
	if u.Status != model.UserStatusActive {
		http.Error(w, "subscription unavailable: "+u.Status, http.StatusForbidden)
		return
	}
	if u.ExpiresAt != nil && !now.Before(*u.ExpiresAt) {
		http.Error(w, "subscription expired", http.StatusForbidden)
		return
	}
	if u.TrafficLimitBytes > 0 && u.TrafficUsedBytes >= u.TrafficLimitBytes {
		http.Error(w, "traffic limit exceeded", http.StatusForbidden)
		return
	}

	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		http.Error(w, "settings unavailable", http.StatusInternalServerError)
		return
	}

	// HWID hardware device enforcement & tracking
	hwid := truncateHeader(r.Header.Get("X-HWID"), 128)
	switch settings.HWIDEnforceMode {
	case model.HWIDModeStrict:
		if hwid == "" {
			http.Error(w, "当前站点要求使用支持设备标识（HWID）的客户端，请更换推荐客户端", http.StatusForbidden)
			return
		}
		if _, _, bindErr := s.store.TouchOrBindDevice(r.Context(), store.TouchDeviceParams{
			UserID:      u.ID,
			HWID:        hwid,
			DeviceModel: truncateHeader(r.Header.Get("X-Device-Model"), 128),
			DeviceOS:    truncateHeader(r.Header.Get("X-Device-OS"), 64),
			OSVersion:   truncateHeader(r.Header.Get("X-Ver-OS"), 64),
			AppVersion:  truncateHeader(r.Header.Get("X-App-Version"), 64),
			UserAgent:   truncateHeader(r.Header.Get("User-Agent"), 512),
			LastIP:      s.clientIP(r),
			DeviceLimit: u.DeviceLimit,
			Now:         now,
		}); errors.Is(bindErr, store.ErrDeviceLimitReached) {
			http.Error(w, "已达设备上限，请登录门户解绑旧设备", http.StatusForbidden)
			return
		} else if bindErr != nil {
			s.logger.Error("touch/bind hwid device failed", "user", u.Username, "error", bindErr)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	case model.HWIDModeTrack, "":
		if hwid != "" {
			if _, _, bindErr := s.store.TouchOrBindDevice(r.Context(), store.TouchDeviceParams{
				UserID:      u.ID,
				HWID:        hwid,
				DeviceModel: truncateHeader(r.Header.Get("X-Device-Model"), 128),
				DeviceOS:    truncateHeader(r.Header.Get("X-Device-OS"), 64),
				OSVersion:   truncateHeader(r.Header.Get("X-Ver-OS"), 64),
				AppVersion:  truncateHeader(r.Header.Get("X-App-Version"), 64),
				UserAgent:   truncateHeader(r.Header.Get("User-Agent"), 512),
				LastIP:      s.clientIP(r),
				DeviceLimit: u.DeviceLimit,
				Now:         now,
			}); errors.Is(bindErr, store.ErrDeviceLimitReached) {
				http.Error(w, "已达设备上限，请登录门户解绑旧设备", http.StatusForbidden)
				return
			} else if bindErr != nil {
				s.logger.Error("touch/bind hwid device failed", "user", u.Username, "error", bindErr)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
		}
	case model.HWIDModeOff:
		// Enforcement disabled; allow all requests without blocking.
	}

	var nodes []xui.ParsedNode
	if u.PlanID != nil {
		plan, err := s.store.GetPlan(r.Context(), *u.PlanID)
		if err == nil {
			eff, _, cpErr := s.effectivePlanForUser(r.Context(), u, plan)
			if cpErr != nil {
				s.logger.Error("read plan sync state for subscription failed", "user", u.Username, "plan_id", plan.ID, "error", cpErr)
				http.Error(w, "plan sync state unavailable", http.StatusInternalServerError)
				return
			}
			plan = eff
		} else if !errors.Is(err, store.ErrNotFound) {
			s.logger.Error("read plan for subscription failed", "user", u.Username, "plan_id", *u.PlanID, "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if err == nil && (len(plan.InboundBindings) > 0 || len(plan.NodeIDs) > 0) {
			cli, cliErr := xui.NewClient(settings.XUI)
			if cliErr != nil {
				http.Error(w, "3x-ui backend not configured", http.StatusServiceUnavailable)
				return
			}
			inbounds, listErr := cli.ListInbounds(r.Context())
			if listErr != nil {
				s.logger.Error("fetch inbounds for subscription failed", "user", u.Username, "error", listErr)
				http.Error(w, "failed to load upstream inbounds", http.StatusBadGateway)
				return
			}
			inMap := make(map[int]xui.Inbound, len(inbounds))
			for _, in := range inbounds {
				inMap[in.ID] = in
			}

			// Legacy bindings are already the public routes. Pass all live candidates to
			// the renderer so an unsupported old binding gets a compatibility result.
			effectiveBindings := plan.InboundBindings
			if len(plan.NodeIDs) > 0 {
				effectiveBindings = nodecatalog.ResolvePlanBindingsForInbounds(r.Context(), s.store, plan, inbounds, true)
			}
			for i := range effectiveBindings {
				b := effectiveBindings[i]
				in, ok := inMap[b.InboundID]
				if !ok || !in.Enable {
					continue
				}
				node := xui.ParseInboundNode(in, &b, settings.DefaultPublicHost, settings.XUI.BaseURL, u.ClientUUID, u.XUIEmail)
				nodes = append(nodes, node)
			}
		}
	}

	queryFormat := r.URL.Query().Get("format")
	format := sub.DetectFormat(queryFormat, r.UserAgent())
	target := sub.ExportTarget(queryFormat, r.UserAgent())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Subscription-Profile", target)

	var opts sub.ClashOptions
	if format == sub.FormatClash {
		var readyProviders []sub.RuleProviderSpec
		if settings.ClashRulesetMode == model.ClashRulesetModeManaged && s.rulesets != nil {
			baseURL := s.resolvePublicBaseURL(r, settings)
			readyProviders = s.rulesets.ReadyProviders(r.Context(), baseURL)
		}
		opts = sub.ClashOptionsFromSettings(settings, readyProviders)
	}
	payload, skipped, err := sub.RenderSubscription(nodes, format, target, opts)
	w.Header().Set("X-Subscription-Skipped", strconv.Itoa(skipped))
	if errors.Is(err, sub.ErrNoCompatibleNodes) {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		http.Error(w, "failed to render subscription", http.StatusInternalServerError)
		return
	}

	sub.WriteSubscriptionHeaders(w, u, settings, format)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(payload))
}

func truncateHeader(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if maxLen > 0 && len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}
