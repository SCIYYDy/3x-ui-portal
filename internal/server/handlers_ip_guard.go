package server

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/SCIYYDy/3x-ui-portal/internal/ipguard"
)

func (s *Server) handleAdminIPGuardOverview(w http.ResponseWriter, r *http.Request) {
	if s.ipGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "本机 IP 防护模块未初始化")
		return
	}
	ov, err := s.ipGuard.Overview(r.Context())
	if err != nil {
		writeIPGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleAdminIPGuardRefresh(w http.ResponseWriter, r *http.Request) {
	if s.ipGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "本机 IP 防护模块未初始化")
		return
	}
	ov, err := s.ipGuard.Refresh(r.Context())
	if err != nil {
		writeIPGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleAdminIPGuardUpdateConfig(w http.ResponseWriter, r *http.Request) {
	if s.ipGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "本机 IP 防护模块未初始化")
		return
	}
	var req struct {
		AutoBanEnabled *bool `json:"auto_ban_enabled"`
	}
	if err := decodeJSON(r, &req); err != nil || req.AutoBanEnabled == nil {
		writeError(w, http.StatusBadRequest, "请求参数无效，缺少 auto_ban_enabled")
		return
	}
	ov, err := s.ipGuard.SetAutoBanEnabled(r.Context(), *req.AutoBanEnabled)
	if err != nil {
		writeIPGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleAdminIPGuardCreateBan(w http.ResponseWriter, r *http.Request) {
	if s.ipGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "本机 IP 防护模块未初始化")
		return
	}
	var req struct {
		IP       string `json:"ip"`
		Duration string `json:"duration"`
		Reason   string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "封禁请求格式无效")
		return
	}
	admin := currentUser(r)
	ban, ov, err := s.ipGuard.ManualBan(r.Context(), req.IP, req.Duration, req.Reason, admin.Username)
	if err != nil {
		writeIPGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ban":      ban,
		"overview": ov,
	})
}

func (s *Server) handleAdminIPGuardUnban(w http.ResponseWriter, r *http.Request) {
	if s.ipGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "本机 IP 防护模块未初始化")
		return
	}
	banID, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "封禁记录 ID 无效")
		return
	}
	admin := currentUser(r)
	ban, ov, err := s.ipGuard.ManualUnban(r.Context(), banID, admin.Username)
	if err != nil {
		writeIPGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ban":      ban,
		"overview": ov,
	})
}

func (s *Server) handleAdminIPGuardIPDetail(w http.ResponseWriter, r *http.Request) {
	if s.ipGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "本机 IP 防护模块未初始化")
		return
	}
	rawIP := strings.TrimSpace(chi.URLParam(r, "ip"))
	if rawIP == "" {
		rawIP = strings.TrimSpace(r.URL.Query().Get("ip"))
	}
	if unescaped, err := url.PathUnescape(rawIP); err == nil {
		rawIP = unescaped
	}
	detail, err := s.ipGuard.GetIPDetail(r.Context(), rawIP)
	if err != nil {
		writeIPGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func writeIPGuardError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ipguard.ErrInvalidIP),
		errors.Is(err, ipguard.ErrProtectedIP),
		errors.Is(err, ipguard.ErrInvalidDuration),
		errors.Is(err, ipguard.ErrEmptyReason),
		errors.Is(err, ipguard.ErrReasonTooLong):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ipguard.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ipguard.ErrBanNotActive),
		errors.Is(err, ipguard.ErrConfigConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ipguard.ErrUnavailable),
		errors.Is(err, ipguard.ErrKernelSync):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
