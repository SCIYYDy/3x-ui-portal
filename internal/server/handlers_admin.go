package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取成员列表失败")
		return
	}
	invites, err := s.store.ListInvites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取邀请码失败")
		return
	}
	plans, _ := s.store.ListPlans(r.Context())
	settings, _ := s.store.GetSiteSettings(r.Context())

	var memberCount, activeCount, disabledCount, expiredCount, exceededCount int
	var totalTrafficBytes int64
	for _, u := range users {
		if u.Role == model.RoleAdmin {
			continue
		}
		memberCount++
		totalTrafficBytes += u.TrafficUsedBytes
		switch u.Status {
		case model.UserStatusActive:
			activeCount++
		case model.UserStatusDisabled:
			disabledCount++
		case model.UserStatusExpired:
			expiredCount++
		case model.UserStatusTrafficExceeded:
			exceededCount++
		}
	}

	activeInvites := 0
	now := s.nowFunc()
	for _, inv := range invites {
		if inv.Status != model.InviteStatusActive {
			continue
		}
		if inv.ExpiresAt != nil && !now.Before(*inv.ExpiresAt) {
			continue
		}
		if inv.MaxUses > 0 && inv.UsedCount >= inv.MaxUses {
			continue
		}
		activeInvites++
	}

	xuiStatus := map[string]any{
		"configured": settings.XUI.BaseURL != "",
		"base_url":   settings.XUI.BaseURL,
		"connected":  false,
		"version":    settings.XUI.APIVersion,
	}
	if settings.XUI.BaseURL != "" {
		if cli, err := xui.NewClient(settings.XUI); err == nil {
			if inbounds, ver, testErr := cli.TestConnection(r.Context()); testErr == nil {
				xuiStatus["connected"] = true
				xuiStatus["version"] = ver
				xuiStatus["inbound_count"] = len(inbounds)
			} else {
				xuiStatus["error"] = testErr.Error()
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"member_count":        memberCount,
		"active_count":        activeCount,
		"disabled_count":      disabledCount,
		"expired_count":       expiredCount,
		"exceeded_count":      exceededCount,
		"active_invites":      activeInvites,
		"plan_count":          len(plans),
		"total_traffic_bytes": totalTrafficBytes,
		"xui":                 xuiStatus,
		"last_sync":           s.syncer.LastReport(),
	})
}

func (s *Server) handleAdminGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取配置失败")
		return
	}
	hasToken := cfg.XUI.APIToken != ""
	hasPass := cfg.XUI.Password != ""
	// Do not return raw secrets back to the browser
	cfg.XUI.APIToken = ""
	cfg.XUI.Password = ""
	cfg.SiteLogoURL = s.currentSiteLogoURL(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":           cfg,
		"api_token_set":      hasToken,
		"xui_password_set":   hasPass,
		"valid_rule_targets": sub.ValidClashRuleTargetsFromSettings(cfg),
	})
}

func (s *Server) handleAdminUpdateSettings(w http.ResponseWriter, r *http.Request) {
	existing, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取现有配置失败")
		return
	}
	req := existing
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "配置格式错误")
		return
	}
	// Preserve stored secrets if client leaves them blank
	if req.XUI.APIToken == "" {
		req.XUI.APIToken = existing.XUI.APIToken
	}
	if req.XUI.Password == "" {
		req.XUI.Password = existing.XUI.Password
	}
	req.PublicBaseURL = strings.TrimRight(strings.TrimSpace(req.PublicBaseURL), "/")
	req.XUI.BaseURL = strings.TrimRight(strings.TrimSpace(req.XUI.BaseURL), "/")

	if autoURL := strings.TrimSpace(req.ClashAutoURL); autoURL != "" {
		if err := validateExternalDownloadURL(autoURL); err != nil {
			writeError(w, http.StatusBadRequest, "auto 测速 URL 格式无效，仅支持 http 或 https 协议")
			return
		}
	}

	// Validate hosted rulesets (names, uniqueness, behavior, dynamic targets, source & URL syntax)
	if rsErrs := sub.ValidateClashRulesets(req); len(rsErrs) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":       rsErrs[0].Message,
			"rule_errors": rsErrs,
		})
		return
	}
	for _, rs := range req.ClashRulesets {
		if u := strings.TrimSpace(rs.UpstreamURL); u != "" {
			if err := rulesets.ValidateUpstreamURLSyntax(u); err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("规则集 %s 上游地址无效: %v", rs.Name, err))
				return
			}
		}
	}

	// Strictly validate Mihomo custom rules against candidate settings, dedup exact duplicates, reject conflicts
	valRes := sub.ValidateAndNormalizeCustomRules(req)
	if len(valRes.Errors) > 0 {
		msg := valRes.Errors[0].Message
		if len(valRes.Errors) > 1 {
			msg = fmt.Sprintf("Clash 分流规则存在 %d 处错误：%s", len(valRes.Errors), valRes.Errors[0].Message)
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":       msg,
			"rule_errors": valRes.Errors,
		})
		return
	}
	req.ClashRulesTemplate = valRes.NormalizedTemplate

	// Dry-run Clash YAML generation & structural verification before persisting
	if err := sub.DryRunClashSettings(req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := s.store.SaveSiteSettings(r.Context(), req); err != nil {
		writeError(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	saved, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		saved = req
	}
	if s.rulesets != nil {
		s.rulesets.PruneOrphanCaches(saved.ClashRulesets)
	}
	hasToken := saved.XUI.APIToken != ""
	hasPass := saved.XUI.Password != ""
	saved.XUI.APIToken = ""
	saved.XUI.Password = ""
	saved.SiteLogoURL = s.currentSiteLogoURL(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":            saved,
		"api_token_set":       hasToken,
		"xui_password_set":    hasPass,
		"valid_rule_targets":  sub.ValidClashRuleTargetsFromSettings(saved),
		"rules_dedup_removed": valRes.DedupRemoved,
	})
}

func (s *Server) handleAdminTestXUI(w http.ResponseWriter, r *http.Request) {
	existing, _ := s.store.GetSiteSettings(r.Context())
	cfg := existing.XUI

	var override model.XUIConfig
	if r.Body != nil {
		if err := decodeJSON(r, &override); err == nil && strings.TrimSpace(override.BaseURL) != "" {
			if override.APIToken == "" {
				override.APIToken = existing.XUI.APIToken
			}
			if override.Password == "" {
				override.Password = existing.XUI.Password
			}
			cfg = override
		}
	}

	cli, err := xui.NewClient(cfg)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected": false,
			"error":     err.Error(),
		})
		return
	}
	inbounds, ver, err := cli.TestConnection(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected": false,
			"error":     err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connected":     true,
		"api_version":   ver,
		"inbound_count": len(inbounds),
		"inbounds":      summarizeInbounds(inbounds, existing.DefaultPublicHost, cfg.BaseURL),
	})
}

func (s *Server) handleAdminListXUIInbounds(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取配置失败")
		return
	}
	cli, err := xui.NewClient(settings.XUI)
	if err != nil {
		writeError(w, http.StatusBadRequest, "请先配置 3x-ui 连接信息")
		return
	}
	inbounds, err := cli.ListInbounds(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "拉取 3x-ui 入站失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"inbounds": summarizeInbounds(inbounds, settings.DefaultPublicHost, settings.XUI.BaseURL),
	})
}

func summarizeInbound(in xui.Inbound, defaultHost, panelURL string) map[string]any {
	parsed := xui.ParseInboundNode(in, nil, defaultHost, panelURL, "", "")
	clientCount := len(in.ClientStats)
	if parsed.SettingsClients > clientCount {
		clientCount = parsed.SettingsClients
	}
	realityServerNames := parsed.RealityServerNames
	if realityServerNames == nil {
		realityServerNames = []string{}
	}
	realityShortIDs := parsed.RealityShortIDs
	if realityShortIDs == nil {
		realityShortIDs = []string{}
	}
	return map[string]any{
		"id":                     in.ID,
		"remark":                 in.Remark,
		"protocol":               in.Protocol,
		"listen":                 in.Listen,
		"port":                   in.Port,
		"enable":                 in.Enable,
		"up":                     in.Up,
		"down":                   in.Down,
		"total":                  in.Total,
		"expiry_time":            in.ExpiryTime,
		"tag":                    in.Tag,
		"network":                parsed.Network,
		"security":               parsed.Security,
		"sni":                    parsed.SNI,
		"cert_file":              parsed.CertFile,
		"key_file":               parsed.KeyFile,
		"ws_path":                parsed.WSPath,
		"ws_host":                parsed.WSHost,
		"grpc_service_name":      parsed.GRPCServiceName,
		"xhttp_path":             parsed.XHTTPPath,
		"xhttp_host":             parsed.XHTTPHost,
		"xhttp_mode":             parsed.XHTTPMode,
		"reality_dest":           parsed.RealityDest,
		"reality_server_names":   realityServerNames,
		"reality_private_key":    parsed.RealityPrivateKey,
		"reality_short_ids":      realityShortIDs,
		"reality_min_client_ver": parsed.RealityMinClientVer,
		"ss_method":              parsed.SSMethod,
		"ss_password":            parsed.SSServerPW,
		"raw_settings":           in.Settings,
		"raw_stream_settings":    in.StreamSettings,
		"raw_sniffing":           in.Sniffing,
		"client_count":           clientCount,
		"panel_options":          in.PanelOptions,
		"edit_revision":          inboundRevision(in),
	}
}

func summarizeInbounds(list []xui.Inbound, defaultHost, panelURL string) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, in := range list {
		out = append(out, summarizeInbound(in, defaultHost, panelURL))
	}
	return out
}

type adminInboundRequest struct {
	Revision            string                     `json:"edit_revision"`
	Native              bool                       `json:"native"`
	PanelOptions        map[string]json.RawMessage `json:"panel_options"`
	Remark              string                     `json:"remark"`
	Enable              *bool                      `json:"enable"`
	Listen              string                     `json:"listen"`
	Port                int                        `json:"port"`
	Protocol            string                     `json:"protocol"`
	Total               int64                      `json:"total"`
	ExpiryTime          int64                      `json:"expiry_time"`
	Network             string                     `json:"network"`
	Security            string                     `json:"security"`
	WSPath              string                     `json:"ws_path"`
	WSHost              string                     `json:"ws_host"`
	GRPCServiceName     string                     `json:"grpc_service_name"`
	XHTTPPath           string                     `json:"xhttp_path"`
	XHTTPHost           string                     `json:"xhttp_host"`
	XHTTPMode           string                     `json:"xhttp_mode"`
	SNI                 string                     `json:"sni"`
	CertFile            string                     `json:"cert_file"`
	KeyFile             string                     `json:"key_file"`
	RealityDest         string                     `json:"reality_dest"`
	RealityServerNames  []string                   `json:"reality_server_names"`
	RealityPrivateKey   string                     `json:"reality_private_key"`
	RealityShortIDs     []string                   `json:"reality_short_ids"`
	RealityMinClientVer string                     `json:"reality_min_client_ver"`
	SSMethod            string                     `json:"ss_method"`
	SSPassword          string                     `json:"ss_password"`
	RawSettings         string                     `json:"raw_settings"`
	RawStreamSettings   string                     `json:"raw_stream_settings"`
	RawSniffing         string                     `json:"raw_sniffing"`
}

func validateJSONObject(raw, fieldLabel string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return "", fmt.Errorf("%s 必须是合法的 JSON 对象", fieldLabel)
	}
	return trimmed, nil
}

func cleanStringList(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s := strings.TrimSpace(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func buildInboundMutation(req adminInboundRequest, defaultEnable bool, defaultRealityMinClientVer bool) (xui.InboundMutation, error) {
	if req.Port < 1 || req.Port > 65535 {
		return xui.InboundMutation{}, errors.New("端口必须在 1-65535 之间")
	}

	proto := strings.ToLower(strings.TrimSpace(req.Protocol))
	switch proto {
	case "vless", "vmess", "trojan", "shadowsocks":
	default:
		return xui.InboundMutation{}, errors.New("协议仅支持 vless、vmess、trojan、shadowsocks")
	}

	network := strings.ToLower(strings.TrimSpace(req.Network))
	if network == "" {
		network = "tcp"
	}
	switch network {
	case "tcp", "ws", "grpc", "xhttp":
	default:
		return xui.InboundMutation{}, errors.New("传输方式仅支持 tcp、ws、grpc、xhttp")
	}

	security := strings.ToLower(strings.TrimSpace(req.Security))
	if security == "" {
		security = "none"
	}
	switch security {
	case "none", "tls", "reality":
	default:
		return xui.InboundMutation{}, errors.New("安全模式仅支持 none、tls、reality")
	}

	enable := defaultEnable
	if req.Enable != nil {
		enable = *req.Enable
	}

	settingsJSON, err := validateJSONObject(req.RawSettings, "raw_settings")
	if err != nil {
		return xui.InboundMutation{}, err
	}
	if settingsJSON == "" {
		settingsObj := map[string]any{
			"clients": []any{},
		}
		switch proto {
		case "vless":
			settingsObj["decryption"] = "none"
			settingsObj["fallbacks"] = []any{}
		case "trojan":
			settingsObj["fallbacks"] = []any{}
		case "shadowsocks":
			method := strings.TrimSpace(req.SSMethod)
			if method == "" {
				method = "aes-256-gcm"
			}
			settingsObj["method"] = method
			settingsObj["password"] = strings.TrimSpace(req.SSPassword)
			settingsObj["network"] = "tcp,udp"
		}
		b, err := json.Marshal(settingsObj)
		if err != nil {
			return xui.InboundMutation{}, err
		}
		settingsJSON = string(b)
	}

	streamJSON, err := validateJSONObject(req.RawStreamSettings, "raw_stream_settings")
	if err != nil {
		return xui.InboundMutation{}, err
	}
	if streamJSON == "" {
		streamObj := map[string]any{
			"network":  network,
			"security": security,
		}
		switch network {
		case "tcp":
			streamObj["tcpSettings"] = map[string]any{
				"acceptProxyProtocol": false,
				"header":              map[string]any{"type": "none"},
			}
		case "ws":
			wsPath := strings.TrimSpace(req.WSPath)
			if wsPath == "" {
				wsPath = "/"
			}
			wsHost := strings.TrimSpace(req.WSHost)
			headers := map[string]string{}
			if wsHost != "" {
				headers["Host"] = wsHost
			}
			streamObj["wsSettings"] = map[string]any{
				"acceptProxyProtocol": false,
				"path":                wsPath,
				"host":                wsHost,
				"headers":             headers,
			}
		case "grpc":
			streamObj["grpcSettings"] = map[string]any{
				"serviceName": strings.TrimSpace(req.GRPCServiceName),
			}
		case "xhttp":
			xhttpPath := strings.TrimSpace(req.XHTTPPath)
			if xhttpPath == "" {
				xhttpPath = "/"
			}
			xhttpMode := strings.TrimSpace(req.XHTTPMode)
			if xhttpMode == "" {
				xhttpMode = "auto"
			}
			streamObj["xhttpSettings"] = map[string]any{
				"path": xhttpPath,
				"host": strings.TrimSpace(req.XHTTPHost),
				"mode": xhttpMode,
			}
		}

		switch security {
		case "tls":
			certs := []map[string]string{}
			if strings.TrimSpace(req.CertFile) != "" || strings.TrimSpace(req.KeyFile) != "" {
				certs = append(certs, map[string]string{
					"certificateFile": strings.TrimSpace(req.CertFile),
					"keyFile":         strings.TrimSpace(req.KeyFile),
				})
			}
			streamObj["tlsSettings"] = map[string]any{
				"serverName":   strings.TrimSpace(req.SNI),
				"alpn":         []string{"h2", "http/1.1"},
				"certificates": certs,
			}
		case "reality":
			dest := strings.TrimSpace(req.RealityDest)
			serverNames := cleanStringList(req.RealityServerNames)
			if len(serverNames) == 0 && strings.TrimSpace(req.SNI) != "" {
				serverNames = []string{strings.TrimSpace(req.SNI)}
			}
			shortIDs := cleanStringList(req.RealityShortIDs)
			realitySettings := map[string]any{
				"show":        false,
				"xver":        0,
				"dest":        dest,
				"target":      dest,
				"serverNames": serverNames,
				"privateKey":  strings.TrimSpace(req.RealityPrivateKey),
				"shortIds":    shortIDs,
			}
			minClientVer := strings.TrimSpace(req.RealityMinClientVer)
			if minClientVer == "" && defaultRealityMinClientVer {
				minClientVer = "0.0.0"
			}
			if minClientVer != "" {
				realitySettings["minClientVer"] = minClientVer
			}
			streamObj["realitySettings"] = realitySettings
		}

		b, err := json.Marshal(streamObj)
		if err != nil {
			return xui.InboundMutation{}, err
		}
		streamJSON = string(b)
	}

	sniffingJSON, err := validateJSONObject(req.RawSniffing, "raw_sniffing")
	if err != nil {
		return xui.InboundMutation{}, err
	}
	if sniffingJSON == "" {
		sniffingJSON = `{"enabled":true,"destOverride":["http","tls","quic","fakedns"],"metadataOnly":false,"routeOnly":false}`
	}

	return xui.InboundMutation{
		Total:          req.Total,
		Remark:         strings.TrimSpace(req.Remark),
		Enable:         enable,
		ExpiryTime:     req.ExpiryTime,
		Listen:         strings.TrimSpace(req.Listen),
		Port:           req.Port,
		Protocol:       proto,
		Settings:       settingsJSON,
		StreamSettings: streamJSON,
		Sniffing:       sniffingJSON,
	}, nil
}

func (s *Server) triggerProbeAsync() {
	if s.prober != nil {
		s.prober.RequestProbe()
	}
}

func (s *Server) newAdminXUIClient(r *http.Request) (*xui.Client, model.SiteSettings, int, string) {
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		return nil, settings, http.StatusInternalServerError, "读取配置失败"
	}
	cli, err := xui.NewClient(settings.XUI)
	if err != nil {
		return nil, settings, http.StatusBadRequest, "请先配置 3x-ui 连接信息"
	}
	return cli, settings, 0, ""
}

func (s *Server) handleAdminCreateXUIInbound(w http.ResponseWriter, r *http.Request) {
	cli, settings, status, msg := s.newAdminXUIClient(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	var req adminInboundRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	mut, err := prepareInbound(req, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := cli.AddInbound(r.Context(), mut)
	if err != nil {
		writeError(w, http.StatusBadGateway, "创建 3x-ui 入站失败: "+err.Error())
		return
	}
	s.triggerProbeAsync()

	resp := map[string]any{"status": "ok"}
	if created != nil {
		resp["inbound"] = summarizeInbound(*created, settings.DefaultPublicHost, settings.XUI.BaseURL)
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleAdminUpdateXUIInbound(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的入站 ID")
		return
	}
	cli, settings, status, msg := s.newAdminXUIClient(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	var req adminInboundRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	lock := &s.inboundEdits[uint(id)%uint(len(s.inboundEdits))]
	lock.Lock()
	defer lock.Unlock()
	existing, err := cli.GetInbound(r.Context(), int(id))
	if err != nil {
		writeError(w, http.StatusBadGateway, "读取待更新入站失败: "+err.Error())
		return
	}
	if req.Revision != "" && req.Revision != inboundRevision(*existing) {
		writeError(w, http.StatusConflict, "此入站已被更新。请保留所需修改，刷新后重新打开编辑。")
		return
	}
	mut, err := prepareInbound(req, existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := cli.UpdateKnownInbound(r.Context(), *existing, mut)
	if err != nil {
		writeError(w, http.StatusBadGateway, "更新 3x-ui 入站失败: "+err.Error())
		return
	}
	s.triggerProbeAsync()

	resp := map[string]any{"status": "ok"}
	if updated != nil {
		resp["inbound"] = summarizeInbound(*updated, settings.DefaultPublicHost, settings.XUI.BaseURL)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAdminSetXUIInboundEnable(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的入站 ID")
		return
	}
	cli, _, status, msg := s.newAdminXUIClient(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	var req struct {
		Enable bool `json:"enable"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	lock := &s.inboundEdits[uint(id)%uint(len(s.inboundEdits))]
	lock.Lock()
	defer lock.Unlock()
	if err := cli.SetInboundEnable(r.Context(), int(id), req.Enable); err != nil {
		writeError(w, http.StatusBadGateway, "切换入站启停状态失败: "+err.Error())
		return
	}
	s.triggerProbeAsync()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "enable": req.Enable})
}

func (s *Server) handleAdminResetXUIInboundTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的入站 ID")
		return
	}
	cli, _, status, msg := s.newAdminXUIClient(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	if err := cli.ResetInboundTraffic(r.Context(), int(id)); err != nil {
		writeError(w, http.StatusBadGateway, "重置入站流量失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAdminDeleteXUIInbound(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的入站 ID")
		return
	}
	cli, _, status, msg := s.newAdminXUIClient(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}

	plans, err := s.store.ListPlans(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询套餐引用失败")
		return
	}

	inboundID := int(id)
	var referencingPlans []model.Plan
	var referencingNames []string
	for _, p := range plans {
		referenced := false
		for _, nid := range p.NodeIDs {
			if nid == inboundID {
				referenced = true
				break
			}
		}
		if !referenced {
			for _, b := range p.InboundBindings {
				if b.InboundID == inboundID {
					referenced = true
					break
				}
			}
		}
		if referenced {
			referencingPlans = append(referencingPlans, p)
			referencingNames = append(referencingNames, p.Name)
		}
	}

	force := strings.EqualFold(r.URL.Query().Get("force"), "true") || r.URL.Query().Get("force") == "1"
	if len(referencingPlans) > 0 && !force {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":       fmt.Sprintf("该入站正被套餐 %s 绑定，请先从套餐解绑或传 force=true 确认删除", strings.Join(referencingNames, "、")),
			"bound_plans": referencingNames,
		})
		return
	}

	if err := cli.DeleteInbound(r.Context(), inboundID); err != nil {
		writeError(w, http.StatusBadGateway, "删除 3x-ui 入站失败: "+err.Error())
		return
	}

	if _, catErr := s.store.DeleteNodeCatalogEntry(r.Context(), inboundID); catErr != nil {
		s.logger.Warn("delete node catalog entry for deleted inbound failed", "inbound_id", inboundID, "error", catErr)
	}

	cleanedNames := make([]string, 0, len(referencingPlans))
	if len(referencingPlans) > 0 && force {
		for _, p := range referencingPlans {
			filteredIDs := make([]int, 0, len(p.NodeIDs))
			for _, nid := range p.NodeIDs {
				if nid != inboundID {
					filteredIDs = append(filteredIDs, nid)
				}
			}
			filtered := make([]model.PlanInboundBinding, 0, len(p.InboundBindings))
			for _, b := range p.InboundBindings {
				if b.InboundID != inboundID {
					filtered = append(filtered, b)
				}
			}
			p.NodeIDs = filteredIDs
			p.InboundBindings = filtered
			if _, upErr := s.store.UpdatePlan(r.Context(), p); upErr != nil {
				s.logger.Warn("clean deleted inbound binding from plan failed", "plan", p.Name, "inbound_id", inboundID, "error", upErr)
			} else {
				cleanedNames = append(cleanedNames, p.Name)
			}
		}
	}

	s.triggerProbeAsync()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"cleaned_plans": cleanedNames,
	})
}

func (s *Server) handleAdminTriggerSync(w http.ResponseWriter, r *http.Request) {
	report, err := s.syncer.SyncOnce(r.Context(), s.nowFunc())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":  err.Error(),
			"report": report,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": report})
}

func (s *Server) handleAdminNodesStatus(w http.ResponseWriter, r *http.Request) {
	settings, _ := s.store.GetSiteSettings(r.Context())
	nodes := s.prober.AdminStatus(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":            nodes,
		"last_probed_at":   s.prober.LastProbedAt(),
		"interval_seconds": settings.ProbeIntervalSeconds,
	})
}

func (s *Server) handleAdminTriggerProbe(w http.ResponseWriter, r *http.Request) {
	settings, _ := s.store.GetSiteSettings(r.Context())
	nodes, err := s.prober.ProbeOnce(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":            err.Error(),
			"nodes":            nodes,
			"last_probed_at":   s.prober.LastProbedAt(),
			"interval_seconds": settings.ProbeIntervalSeconds,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":            nodes,
		"last_probed_at":   s.prober.LastProbedAt(),
		"interval_seconds": settings.ProbeIntervalSeconds,
	})
}

// --- Plans ---

func (s *Server) handleAdminListPlans(w http.ResponseWriter, r *http.Request) {
	var cachedInbounds []xui.Inbound
	var hasCachedInbounds bool
	if s.nodeCatalog != nil {
		loaded, inbs, known, _, _, bootErr := s.nodeCatalog.EnsureBootstrappedWithLoader(r.Context(), s.fetchXUIInboundsForCatalog)
		if bootErr != nil {
			s.logger.Warn("legacy node catalog bootstrap during list plans failed", "error", bootErr)
		} else if loaded && known {
			cachedInbounds = inbs
			hasCachedInbounds = true
		}
	}
	list, err := s.store.ListPlans(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取套餐失败")
		return
	}
	if hasCachedInbounds {
		list = s.resolvePlansForAdminListWithInbounds(r.Context(), list, cachedInbounds, true)
	} else {
		list = s.resolvePlansForAdminList(r.Context(), list)
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": list})
}

type adminPlanRequest struct {
	ConversionPreviewID string `json:"conversion_preview_id,omitempty"`
	conversion          *conversionCatalogSnapshot
	Name                string                     `json:"name"`
	Description         string                     `json:"description"`
	TrafficLimitGB      float64                    `json:"traffic_limit_gb"`
	TrafficRate         *float64                   `json:"traffic_rate"`
	ValidDays           int                        `json:"valid_days"`
	DeviceLimit         int                        `json:"device_limit"`
	ResetCycle          string                     `json:"reset_cycle"`
	NodeIDs             *[]int                     `json:"node_ids"`
	InboundBindings     []model.PlanInboundBinding `json:"inbound_bindings"`
}

func (s *Server) buildPlanFromRequest(ctx context.Context, req adminPlanRequest, existing *model.Plan) (model.Plan, error) {
	if strings.TrimSpace(req.Name) == "" {
		return model.Plan{}, errors.New("套餐名称不能为空")
	}
	if math.IsNaN(req.TrafficLimitGB) || math.IsInf(req.TrafficLimitGB, 0) || req.TrafficLimitGB < 0 {
		return model.Plan{}, errors.New("流量配额不能为负数或非法数值")
	}
	if req.ValidDays < 0 {
		return model.Plan{}, errors.New("有效天数不能为负数")
	}
	if req.DeviceLimit < 0 {
		return model.Plan{}, errors.New("设备上限不能为负数")
	}

	rate := 1.0
	if existing != nil && existing.TrafficRate > 0 {
		rate = existing.TrafficRate
	}
	if req.TrafficRate != nil {
		rateX10, err := model.ParseTrafficRateX10(*req.TrafficRate)
		if err != nil {
			return model.Plan{}, err
		}
		rate = model.TrafficRateFromX10(rateX10)
	}

	resetCycle := strings.TrimSpace(req.ResetCycle)
	if resetCycle == "" && existing != nil {
		resetCycle = existing.ResetCycle
	}
	if resetCycle != "" && !model.IsValidResetCycle(resetCycle) {
		return model.Plan{}, errors.New("无效的流量重置周期")
	}

	nodeIDs, bindings, err := s.resolvePlanBindingsFromRequest(ctx, req, existing)
	if err != nil {
		return model.Plan{}, err
	}

	return model.Plan{
		Name:            req.Name,
		Description:     req.Description,
		TrafficLimitGB:  req.TrafficLimitGB,
		TrafficRate:     rate,
		ValidDays:       req.ValidDays,
		DeviceLimit:     req.DeviceLimit,
		ResetCycle:      resetCycle,
		NodeIDs:         nodeIDs,
		InboundBindings: bindings,
	}, nil
}

func (s *Server) handleAdminCreatePlan(w http.ResponseWriter, r *http.Request) {
	var req adminPlanRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	preCat, _ := s.store.GetNodeCatalog(r.Context())
	prePool, _ := s.store.GetCFPool(r.Context())

	p, err := s.buildPlanFromRequest(r.Context(), req, nil)
	if err != nil {
		s.writePlanBuildError(w, err)
		return
	}
	guard := s.buildCatalogCommitGuard(r.Context(), p.NodeIDs, preCat.Version, prePool.Version, nil)
	created, needsRecovery, err := s.store.CreatePlanWithCatalogGuard(r.Context(), p, guard)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "同名套餐已存在")
		return
	}
	if errors.Is(err, model.ErrInvalidTrafficRate) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建套餐失败")
		return
	}
	if needsRecovery && s.nodeCatalog != nil {
		recCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		_ = s.nodeCatalog.RefreshReferencingPlans(recCtx, nil)
		cancel()
		if fresh, gErr := s.store.GetPlan(r.Context(), created.ID); gErr == nil {
			created = fresh
		}
	}
	s.triggerProbeAsync()
	writeJSON(w, http.StatusCreated, map[string]any{"plan": created})
}

func (s *Server) handleAdminUpdatePlan(w http.ResponseWriter, r *http.Request) {
	s.handleAdminUpdatePlanWithSync(w, r)
}

func (s *Server) handleAdminDeletePlan(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的套餐 ID")
		return
	}
	if err := s.store.DeletePlan(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "套餐不存在")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "删除套餐失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Invites ---

func (s *Server) handleAdminListInvites(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListInvites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取邀请码失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": list})
}

func (s *Server) handleAdminCreateInvites(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code       string     `json:"code"`
		PlanID     int64      `json:"plan_id"`
		MaxUses    int        `json:"max_uses"`
		ExpiresAt  *time.Time `json:"expires_at"`
		ExpireDays int        `json:"expire_days"`
		Note       string     `json:"note"`
		Count      int        `json:"count"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.PlanID <= 0 {
		writeError(w, http.StatusBadRequest, "请选择绑定套餐")
		return
	}
	if _, err := s.store.GetPlan(r.Context(), req.PlanID); err != nil {
		writeError(w, http.StatusBadRequest, "绑定的套餐不存在")
		return
	}
	if req.MaxUses < 0 {
		req.MaxUses = 1
	}
	if req.Count <= 0 {
		req.Count = 1
	}
	if req.Count > 50 {
		req.Count = 50
	}
	exp := req.ExpiresAt
	if exp == nil && req.ExpireDays > 0 {
		t := s.nowFunc().Add(time.Duration(req.ExpireDays) * 24 * time.Hour)
		exp = &t
	}

	var created []model.InviteCode
	if strings.TrimSpace(req.Code) != "" {
		inv, err := s.store.CreateInviteCode(r.Context(), model.InviteCode{
			Code:      strings.TrimSpace(req.Code),
			PlanID:    req.PlanID,
			ExpiresAt: exp,
			MaxUses:   req.MaxUses,
			Status:    model.InviteStatusActive,
			Note:      req.Note,
		})
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "该邀请码已存在")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "创建邀请码失败")
			return
		}
		created = append(created, inv)
	} else {
		for i := 0; i < req.Count; i++ {
			code, err := auth.GenerateInviteCode(10)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "生成随机邀请码失败")
				return
			}
			inv, err := s.store.CreateInviteCode(r.Context(), model.InviteCode{
				Code:      code,
				PlanID:    req.PlanID,
				ExpiresAt: exp,
				MaxUses:   req.MaxUses,
				Status:    model.InviteStatusActive,
				Note:      req.Note,
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "创建邀请码失败")
				return
			}
			created = append(created, inv)
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{"invites": created})
}

func (s *Server) handleAdminRevokeInvite(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的邀请码 ID")
		return
	}
	if err := s.store.RevokeInvite(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "邀请码不存在")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "作废失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAdminDeleteInvite(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的邀请码 ID")
		return
	}
	if err := s.store.DeleteInvite(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "邀请码不存在")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAdminListInviteUsages(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的邀请码 ID")
		return
	}
	list, err := s.store.ListInviteUsages(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取使用记录失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"usages": list})
}

// --- Users ---

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取成员列表失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": list})
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}

	var req struct {
		Status             *string    `json:"status"`
		PlanID             *int64     `json:"plan_id"`
		ApplyPlanDefaults  *bool      `json:"apply_plan_defaults"`
		ApplyPlanExpiry    *bool      `json:"apply_plan_expiry"`
		TrafficLimitGB     *float64   `json:"traffic_limit_gb"`
		TrafficLimitBytes  *int64     `json:"traffic_limit_bytes"`
		DeviceLimit        *int       `json:"device_limit"`
		CustomTrafficLimit *bool      `json:"custom_traffic_limit"`
		CustomDeviceLimit  *bool      `json:"custom_device_limit"`
		ExpiresAt          *time.Time `json:"expires_at"`
		ClearExpiry        bool       `json:"clear_expiry"`
		ExtendDays         int        `json:"extend_days"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.Status != nil && *req.Status != "" && !model.IsValidUserStatus(*req.Status) {
		writeError(w, http.StatusBadRequest, "无效的用户状态")
		return
	}
	if req.TrafficLimitGB != nil && (math.IsNaN(*req.TrafficLimitGB) || math.IsInf(*req.TrafficLimitGB, 0)) {
		writeError(w, http.StatusBadRequest, "无效的流量配额")
		return
	}

	s.syncer.Lock()
	defer s.syncer.Unlock()

	existing, err := s.store.GetUserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}

	var oldPlan, newPlan *model.Plan
	var rawOldPlan model.Plan
	var oldPending *store.PlanSyncState
	var oldResiduals []model.PlanInboundBinding
	if existing.PlanID != nil {
		p, err := s.store.GetPlan(r.Context(), *existing.PlanID)
		if err == nil {
			eff, pending, cpErr := s.effectivePlanForUser(r.Context(), existing, p)
			if cpErr != nil {
				s.logger.Error("read plan sync state in admin user update failed", "plan_id", p.ID, "user", existing.Username, "error", cpErr)
				writeError(w, http.StatusInternalServerError, "读取套餐同步状态失败")
				return
			}
			rawOldPlan = p
			oldPlan = &eff
			newPlan = &eff
			oldPending = pending
			oldResiduals = pending.ResidualInboundsForUser(existing.ID)
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "查询用户当前套餐失败")
			return
		}
	}

	now := s.nowFunc()
	updated := existing
	if req.Status != nil && *req.Status != "" {
		updated.Status = *req.Status
	}

	planChanged := false
	if req.PlanID != nil && *req.PlanID > 0 {
		if existing.PlanID != nil && *existing.PlanID == *req.PlanID {
			planChanged = false
			// Preserve the user's current effective plan when editing without switching plans
			// during an interrupted multi-user plan sync.
			if newPlan == nil {
				p, err := s.store.GetPlan(r.Context(), *req.PlanID)
				if err != nil {
					writeError(w, http.StatusBadRequest, "目标套餐不存在")
					return
				}
				newPlan = &p
			}
		} else {
			p, err := s.store.GetPlan(r.Context(), *req.PlanID)
			if err != nil {
				writeError(w, http.StatusBadRequest, "目标套餐不存在")
				return
			}
			pid := p.ID
			updated.PlanID = &pid
			newPlan = &p
			planChanged = true
		}
	}

	applyDefaults := planChanged
	if req.ApplyPlanDefaults != nil {
		applyDefaults = *req.ApplyPlanDefaults
	}
	if applyDefaults && newPlan != nil {
		if req.TrafficLimitGB == nil && req.TrafficLimitBytes == nil {
			updated.TrafficLimitBytes = newPlan.TrafficLimitBytes()
		}
		if req.DeviceLimit == nil {
			updated.DeviceLimit = newPlan.DeviceLimit
		}
		updated.NextResetAt = model.ComputeNextReset(now, newPlan.ResetCycle)

		if !req.ClearExpiry && req.ExpiresAt == nil && req.ExtendDays <= 0 {
			applyExpiry := false
			if req.ApplyPlanExpiry != nil {
				applyExpiry = *req.ApplyPlanExpiry
			} else if planChanged {
				applyExpiry = oldPlan == nil ||
					oldPlan.ValidDays != newPlan.ValidDays ||
					(newPlan.ValidDays > 0 && (existing.ExpiresAt == nil || !now.Before(*existing.ExpiresAt)))
			}
			if applyExpiry {
				if newPlan.ValidDays > 0 {
					t := now.Add(time.Duration(newPlan.ValidDays) * 24 * time.Hour)
					updated.ExpiresAt = &t
				} else {
					updated.ExpiresAt = nil
				}
			}
		}
	}

	if req.TrafficLimitBytes != nil {
		if *req.TrafficLimitBytes < 0 {
			updated.TrafficLimitBytes = 0
		} else {
			updated.TrafficLimitBytes = *req.TrafficLimitBytes
		}
	} else if req.TrafficLimitGB != nil {
		if *req.TrafficLimitGB <= 0 {
			updated.TrafficLimitBytes = 0
		} else {
			updated.TrafficLimitBytes = model.Plan{TrafficLimitGB: *req.TrafficLimitGB}.TrafficLimitBytes()
		}
	}
	if req.DeviceLimit != nil {
		if *req.DeviceLimit < 0 {
			updated.DeviceLimit = 0
		} else {
			updated.DeviceLimit = *req.DeviceLimit
		}
	}
	if req.ClearExpiry {
		updated.ExpiresAt = nil
	} else if req.ExpiresAt != nil {
		t := req.ExpiresAt.UTC()
		updated.ExpiresAt = &t
	} else if req.ExtendDays > 0 {
		base := now
		if updated.ExpiresAt != nil && updated.ExpiresAt.After(base) {
			base = *updated.ExpiresAt
		}
		t := base.Add(time.Duration(req.ExtendDays) * 24 * time.Hour)
		updated.ExpiresAt = &t
	}

	// Settle any unsynced raw traffic incurred under oldPlan before mutating 3x-ui inbounds
	// so switching plans never loses unsynced traffic or bills it at the wrong plan's multiplier.
	if planChanged && oldPlan != nil {
		if oldPending != nil {
			if _, hasPD := oldPending.UserPendingDeletes[existing.ID]; hasPD {
				snap, snapErr := s.syncer.LoadPlanSyncSnapshot(r.Context())
				if snapErr != nil {
					writeError(w, http.StatusBadGateway, "同步到 3x-ui 失败: "+snapErr.Error())
					return
				}
				if snap.XUIConfigured {
					recU, recPlan, _, pdErr := s.syncer.ReconcilePendingDeleteForUser(r.Context(), existing, rawOldPlan, oldPending, snap.InboundMap)
					if pdErr != nil {
						writeError(w, http.StatusInternalServerError, "恢复中途删除入站状态失败")
						return
					}
					existing = recU
					updated.RawTrafficUpBytes = recU.RawTrafficUpBytes
					updated.RawTrafficDownBytes = recU.RawTrafficDownBytes
					oldPlan = &recPlan
				}
			}
		}
		settledUp, settledDown, settled, settleErr := s.syncer.SettleUserTrafficBeforePlanChange(r.Context(), existing, oldPlan)
		if settleErr != nil {
			s.logger.Warn("settle unsynced traffic before plan switch failed", "user", updated.Username, "error", settleErr)
			writeError(w, http.StatusBadGateway, "同步到 3x-ui 失败: "+settleErr.Error())
			return
		}
		if settled {
			updated.TrafficUpBytes = settledUp
			updated.TrafficDownBytes = settledDown
			updated.TrafficUsedBytes = model.SaturatingAddInt64(settledUp, settledDown)
		}
	}

	// Reconcile quota/expiry-driven status unless the account is manually disabled.
	if updated.Status != model.UserStatusDisabled {
		isExpired := updated.ExpiresAt != nil && !now.Before(*updated.ExpiresAt)
		isExceeded := updated.TrafficLimitBytes > 0 && updated.TrafficUsedBytes >= updated.TrafficLimitBytes
		switch updated.Status {
		case model.UserStatusTrafficExceeded:
			if !isExceeded {
				if isExpired {
					updated.Status = model.UserStatusExpired
				} else {
					updated.Status = model.UserStatusActive
				}
			}
		case model.UserStatusExpired:
			if !isExpired {
				if isExceeded {
					updated.Status = model.UserStatusTrafficExceeded
				} else {
					updated.Status = model.UserStatusActive
				}
			}
		case model.UserStatusActive:
			if isExpired {
				updated.Status = model.UserStatusExpired
			} else if isExceeded {
				updated.Status = model.UserStatusTrafficExceeded
			}
		}
	}

	customTraffic, customDevice, ovErr := s.computeQuotaOverridesAfterAdminUserUpdate(
		r.Context(), existing, updated, oldPlan, newPlan, planChanged, applyDefaults,
		req.CustomTrafficLimit, req.CustomDeviceLimit,
	)
	if ovErr != nil {
		s.logger.Error("read user quota override failed", "user", existing.Username, "error", ovErr)
		writeError(w, http.StatusInternalServerError, "读取成员自定义配额状态失败")
		return
	}

	syncOldPlan := oldPlan
	if planChanged && oldPlan != nil && len(oldResiduals) > 0 {
		cp := *oldPlan
		cp.InboundBindings = append(append([]model.PlanInboundBinding(nil), oldPlan.InboundBindings...), oldResiduals...)
		syncOldPlan = &cp
	}

	syncRes, err := s.syncer.SyncUserPlanChangeWithBaseline(r.Context(), updated, syncOldPlan, newPlan)
	if err != nil {
		s.logger.Warn("sync user update to 3x-ui failed", "user", updated.Username, "error", err)
		writeError(w, http.StatusBadGateway, "同步到 3x-ui 失败: "+err.Error())
		return
	}

	var scrubPlanIDs []int64
	if planChanged {
		if existing.PlanID != nil {
			scrubPlanIDs = append(scrubPlanIDs, *existing.PlanID)
		}
		if updated.PlanID != nil {
			scrubPlanIDs = append(scrubPlanIDs, *updated.PlanID)
		}
	}

	dctx, dcancel := durableDBContext(r.Context())
	saved, err := s.store.CommitAdminUserUpdateWithSyncCleanup(dctx, store.AdminUserUpdateCommit{
		User:                updated,
		UpdateTrafficAndRaw: planChanged && syncRes.XUIConfigured,
		RawTrafficUp:        syncRes.RawTrafficUp,
		RawTrafficDown:      syncRes.RawTrafficDown,
		CustomTrafficLimit:  customTraffic,
		CustomDeviceLimit:   customDevice,
		ScrubPlanIDs:        scrubPlanIDs,
	})
	dcancel()
	if err != nil {
		s.logger.Error("commit admin user update failed", "user", updated.Username, "error", err)
		writeError(w, http.StatusInternalServerError, "更新用户失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": saved})
}

func (s *Server) handleAdminResetUserTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}

	s.syncer.Lock()
	defer s.syncer.Unlock()

	u, err := s.store.GetUserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}

	var plan *model.Plan
	if u.PlanID != nil {
		if p, err := s.store.GetPlan(r.Context(), *u.PlanID); err == nil {
			eff, _, cpErr := s.effectivePlanForUser(r.Context(), u, p)
			if cpErr != nil {
				s.logger.Error("read plan sync state in admin reset traffic failed", "plan_id", p.ID, "user", u.Username, "error", cpErr)
				writeError(w, http.StatusInternalServerError, "读取套餐同步状态失败")
				return
			}
			plan = &eff
			if err := s.syncer.ResetUserTrafficNow(r.Context(), u, eff); err != nil {
				writeError(w, http.StatusBadGateway, "重置 3x-ui 流量失败: "+err.Error())
				return
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "查询用户套餐失败")
			return
		}
	}

	newStatus := u.Status
	if newStatus == model.UserStatusTrafficExceeded {
		if u.ExpiresAt != nil && !s.nowFunc().Before(*u.ExpiresAt) {
			newStatus = model.UserStatusExpired
		} else {
			newStatus = model.UserStatusActive
		}
	}
	if err := s.store.ResetUserTrafficAndSchedule(r.Context(), u.ID, u.NextResetAt, newStatus); err != nil {
		writeError(w, http.StatusInternalServerError, "更新本地流量记录失败")
		return
	}
	if u.Status == model.UserStatusTrafficExceeded && newStatus == model.UserStatusActive && plan != nil {
		u.Status = model.UserStatusActive
		_ = s.syncer.SyncUserPlanChange(r.Context(), u, plan, plan)
	}

	fresh, _ := s.store.GetUserByID(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"user": fresh})
}

func (s *Server) handleAdminResetUserSub(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}

	s.syncer.Lock()
	defer s.syncer.Unlock()

	u, err := s.store.GetUserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}

	newToken, err := auth.GenerateTokenHex(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成新订阅凭证失败")
		return
	}
	newUUID := uuid.NewString()
	oldUUID := u.ClientUUID
	updated := u
	updated.SubToken = newToken
	updated.ClientUUID = newUUID

	if u.PlanID != nil {
		if p, err := s.store.GetPlan(r.Context(), *u.PlanID); err == nil {
			eff, _, cpErr := s.effectivePlanForUser(r.Context(), u, p)
			if cpErr != nil {
				s.logger.Error("read plan sync state in admin reset sub failed", "plan_id", p.ID, "user", u.Username, "error", cpErr)
				writeError(w, http.StatusInternalServerError, "读取套餐同步状态失败")
				return
			}
			if len(eff.InboundBindings) > 0 || len(eff.NodeIDs) > 0 {
				if err := s.syncer.RotateUserUUID(r.Context(), updated, oldUUID, eff); err != nil {
					writeError(w, http.StatusBadGateway, "同步 3x-ui UUID 失败: "+err.Error())
					return
				}
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "查询用户套餐失败")
			return
		}
	}

	if err := s.store.UpdateUserSubCredentials(r.Context(), u.ID, newToken, newUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "更新订阅凭证失败")
		return
	}
	clearedDevices, clearErr := s.store.ClearUserDevices(r.Context(), u.ID, true, s.nowFunc())
	if clearErr != nil {
		s.logger.Warn("clear user devices on admin reset-sub failed", "user", u.Username, "error", clearErr)
	}
	fresh, _ := s.store.GetUserByID(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":            fresh,
		"cleared_devices": clearedDevices,
	})
}

func (s *Server) handleAdminListUserDevices(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	devices, err := s.store.ListUserDevices(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取用户设备列表失败")
		return
	}
	logs, err := s.store.ListDeviceUnbindLogs(r.Context(), id, 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取解绑日志失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":         u,
		"devices":      devices,
		"unbind_logs":  logs,
		"device_limit": u.DeviceLimit,
	})
}

func (s *Server) handleAdminUnbindUserDevice(w http.ResponseWriter, r *http.Request) {
	userID, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	deviceID, err := parseIDParam(r, "deviceId")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的设备 ID")
		return
	}
	removed, err := s.store.AdminUnbindDevice(r.Context(), userID, deviceID, s.nowFunc())
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "设备不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "解绑设备失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"device": removed,
	})
}

func (s *Server) handleAdminClearUserDevices(w http.ResponseWriter, r *http.Request) {
	userID, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	if _, err := s.store.GetUserByID(r.Context(), userID); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	cleared, err := s.store.ClearUserDevices(r.Context(), userID, true, s.nowFunc())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "清空设备失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"cleared": cleared,
	})
}

func (s *Server) handleAdminResetUserPassword(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	var req struct {
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := validatePassword(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "密码加密失败")
		return
	}
	if err := s.store.UpdateUserPassword(r.Context(), id, hash); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "重置密码失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	if id == currentUser(r).ID {
		writeError(w, http.StatusBadRequest, "不能删除当前登录的管理员账号")
		return
	}

	s.syncer.Lock()
	defer s.syncer.Unlock()

	u, err := s.store.GetUserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	if u.PlanID != nil {
		if p, err := s.store.GetPlan(r.Context(), *u.PlanID); err == nil {
			eff, pending, cpErr := s.effectivePlanForUser(r.Context(), u, p)
			if cpErr != nil {
				s.logger.Error("read plan sync state in admin delete user failed", "plan_id", p.ID, "user", u.Username, "error", cpErr)
				writeError(w, http.StatusInternalServerError, "读取套餐同步状态失败")
				return
			}
			if res := pending.ResidualInboundsForUser(u.ID); len(res) > 0 {
				eff.InboundBindings = append(append([]model.PlanInboundBinding(nil), eff.InboundBindings...), res...)
			}
			_ = s.syncer.DeleteUserClients(r.Context(), u, &eff)
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "查询用户套餐失败")
			return
		}
	}
	dctx, dcancel := durableDBContext(r.Context())
	err = s.store.DeleteUserAndScrubPlanSyncState(dctx, id, u.PlanID)
	dcancel()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "删除用户失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Tutorials ---

func (s *Server) handleAdminListTutorials(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListTutorials(r.Context(), false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取教程失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tutorials": list})
}

func (s *Server) handleAdminCreateTutorial(w http.ResponseWriter, r *http.Request) {
	var t model.Tutorial
	if err := decodeJSON(r, &t); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strings.TrimSpace(t.Title) == "" {
		writeError(w, http.StatusBadRequest, "教程标题不能为空")
		return
	}
	created, err := s.store.CreateTutorial(r.Context(), t)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建教程失败")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"tutorial": created})
}

func (s *Server) handleAdminUpdateTutorial(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的教程 ID")
		return
	}
	var t model.Tutorial
	if err := decodeJSON(r, &t); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	t.ID = id
	if strings.TrimSpace(t.Title) == "" {
		writeError(w, http.StatusBadRequest, "教程标题不能为空")
		return
	}
	updated, err := s.store.UpdateTutorial(r.Context(), t)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "教程不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "更新教程失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tutorial": updated})
}

func (s *Server) handleAdminDeleteTutorial(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的教程 ID")
		return
	}
	if err := s.store.DeleteTutorial(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "教程不存在")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "删除教程失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Downloads ---

var safeFileRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func sanitizeFileName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "." || base == "/" || base == `\` {
		return ""
	}
	clean := safeFileRe.ReplaceAllString(base, "_")
	clean = strings.TrimLeft(clean, ".")
	if len(clean) > 120 {
		clean = clean[len(clean)-120:]
	}
	return clean
}

func (s *Server) handleAdminListDownloads(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListDownloads(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取下载列表失败")
		return
	}
	out := make([]downloadDTO, 0, len(list))
	for _, item := range list {
		out = append(out, s.toDownloadDTO(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"downloads": out})
}

func (s *Server) handleAdminCreateDownload(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		s.handleAdminUploadLocalDownload(w, r)
		return
	}

	var d model.DownloadItem
	if err := decodeJSON(r, &d); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strings.TrimSpace(d.Name) == "" {
		writeError(w, http.StatusBadRequest, "软件名称不能为空")
		return
	}
	d.StorageMode = model.StorageModeExternal
	d.ExternalURL = strings.TrimSpace(d.ExternalURL)
	if d.ExternalURL == "" {
		writeError(w, http.StatusBadRequest, "请提供下载链接或上传本地安装包")
		return
	}
	if err := validateExternalDownloadURL(d.ExternalURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.store.CreateDownload(r.Context(), d)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "保存下载项失败")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"download": s.toDownloadDTO(created)})
}

func (s *Server) handleAdminUploadLocalDownload(w http.ResponseWriter, r *http.Request) {
	limit := s.maxUploadBytes
	if limit <= 0 {
		limit = 512 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "上传文件超过大小限制")
			return
		}
		writeError(w, http.StatusBadRequest, "解析上传文件失败: "+err.Error())
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	name := strings.TrimSpace(r.FormValue("name"))
	platform := strings.TrimSpace(r.FormValue("platform"))
	version := strings.TrimSpace(r.FormValue("version"))
	description := strings.TrimSpace(r.FormValue("description"))
	sortOrder, _ := strconv.Atoi(r.FormValue("sort_order"))

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "请选择要上传的安装包文件")
		return
	}
	defer file.Close()

	origName := sanitizeFileName(header.Filename)
	if origName == "" {
		writeError(w, http.StatusBadRequest, "文件名无效")
		return
	}
	if name == "" {
		name = origName
	}

	if err := os.MkdirAll(s.cfg.DownloadsDir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "创建下载存储目录失败")
		return
	}

	storedName := fmt.Sprintf("%s_%s", uuid.NewString()[:12], origName)
	destPath, err := s.resolveSafeDownloadPath(storedName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "非法文件名")
		return
	}

	outFile, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建本地文件失败")
		return
	}

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(outFile, hasher), file)
	closeErr := outFile.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(destPath)
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "上传文件超过大小限制")
			return
		}
		writeError(w, http.StatusInternalServerError, "写入文件失败")
		return
	}
	if written == 0 {
		_ = os.Remove(destPath)
		writeError(w, http.StatusBadRequest, "上传的文件不能为空")
		return
	}

	created, err := s.store.CreateDownload(r.Context(), model.DownloadItem{
		Name:        name,
		Platform:    platform,
		Version:     version,
		Description: description,
		StorageMode: model.StorageModeLocal,
		FileName:    origName,
		StoredName:  storedName,
		FileSize:    written,
		SHA256:      hex.EncodeToString(hasher.Sum(nil)),
		SortOrder:   sortOrder,
	})
	if err != nil {
		_ = os.Remove(destPath)
		writeError(w, http.StatusInternalServerError, "保存下载记录失败")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"download": s.toDownloadDTO(created)})
}

func (s *Server) handleAdminUpdateDownload(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的下载 ID")
		return
	}
	existing, err := s.store.GetDownload(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "下载项不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询失败")
		return
	}

	var req struct {
		Name        string `json:"name"`
		Platform    string `json:"platform"`
		Version     string `json:"version"`
		Description string `json:"description"`
		ExternalURL string `json:"external_url"`
		SortOrder   int    `json:"sort_order"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Name) != "" {
		existing.Name = strings.TrimSpace(req.Name)
	}
	if req.Platform != "" {
		existing.Platform = req.Platform
	}
	existing.Version = req.Version
	existing.Description = req.Description
	existing.SortOrder = req.SortOrder
	if existing.StorageMode == model.StorageModeExternal && strings.TrimSpace(req.ExternalURL) != "" {
		if err := validateExternalDownloadURL(req.ExternalURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		existing.ExternalURL = strings.TrimSpace(req.ExternalURL)
	}

	updated, err := s.store.UpdateDownload(r.Context(), existing)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "更新失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"download": s.toDownloadDTO(updated)})
}

func (s *Server) handleAdminDeleteDownload(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的下载 ID")
		return
	}
	deleted, err := s.store.DeleteDownload(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "下载项不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "删除失败")
		return
	}
	if deleted.StorageMode == model.StorageModeLocal && deleted.StoredName != "" {
		if p, err := s.resolveSafeDownloadPath(deleted.StoredName); err == nil {
			_ = os.Remove(p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
