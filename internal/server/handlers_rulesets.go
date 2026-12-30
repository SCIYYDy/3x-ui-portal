package server

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
)

func (s *Server) handlePublicClashRuleset(w http.ResponseWriter, r *http.Request) {
	if s.rulesets == nil {
		http.NotFound(w, r)
		return
	}
	file := strings.TrimSpace(chi.URLParam(r, "file"))
	if !strings.HasSuffix(file, ".txt") {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimSuffix(file, ".txt")
	if !rulesets.IsValidName(name) {
		http.NotFound(w, r)
		return
	}

	setTrafficTarget(r.Context(), traffic.CategoryPortalWeb, "/clash-rules/"+name+".txt")

	payload, err := s.rulesets.ReadFile(name)
	if errors.Is(err, rulesets.ErrInvalidRuleset) || errors.Is(err, rulesets.ErrNotReady) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.logger.Error("read self-hosted ruleset failed", "name", name, "error", err)
		http.Error(w, "failed to load ruleset", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("ETag", payload.ETag)
	if !payload.ModTime.IsZero() {
		w.Header().Set("Last-Modified", payload.ModTime.UTC().Format(http.TimeFormat))
	}

	if etagMatches(r.Header.Get("If-None-Match"), payload.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload.Content)
}

func etagMatches(ifNoneMatch, etag string) bool {
	header := strings.TrimSpace(ifNoneMatch)
	if header == "" || etag == "" {
		return false
	}
	if header == "*" {
		return true
	}
	cleanTarget := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(header, ",") {
		cand := strings.TrimSpace(part)
		if cand == "" {
			continue
		}
		if cand == etag || strings.TrimPrefix(cand, "W/") == cleanTarget {
			return true
		}
	}
	return false
}

func (s *Server) handleAdminListRulesets(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}
	baseURL := s.resolvePublicBaseURL(r, settings)
	list, ready, err := s.rulesets.ListStatus(r.Context(), baseURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取规则集状态失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":       settings.ClashRulesetMode,
		"sync_hours": settings.ClashRulesetSyncHours,
		"ready":      ready,
		"rulesets":   list,
	})
}

func (s *Server) handleAdminSyncRulesets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &req)
	}
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}
	baseURL := s.resolvePublicBaseURL(r, settings)

	name := strings.ToLower(strings.TrimSpace(req.Name))
	if name != "" {
		if !rulesets.IsValidName(name) {
			writeError(w, http.StatusBadRequest, rulesets.ErrInvalidRuleset.Error())
			return
		}
		st, syncErr := s.rulesets.SyncOne(r.Context(), name)
		list, ready, _ := s.rulesets.ListStatus(r.Context(), baseURL)
		if syncErr != nil {
			status := http.StatusBadGateway
			if errors.Is(syncErr, rulesets.ErrSSRFBlocked) || errors.Is(syncErr, rulesets.ErrInvalidRuleset) {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, map[string]any{
				"error":    syncErr.Error(),
				"ruleset":  st,
				"ready":    ready,
				"rulesets": list,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ruleset":  st,
			"ready":    ready,
			"rulesets": list,
		})
		return
	}

	summary, syncErr := s.rulesets.SyncAll(r.Context(), false)
	list, ready, _ := s.rulesets.ListStatus(r.Context(), baseURL)
	if syncErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":    syncErr.Error(),
			"summary":  summary,
			"ready":    ready,
			"rulesets": list,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"summary":  summary,
		"ready":    ready,
		"rulesets": list,
	})
}

func (s *Server) handleAdminUploadRuleset(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "name")))
	if !rulesets.IsValidName(name) {
		writeError(w, http.StatusBadRequest, rulesets.ErrInvalidRuleset.Error())
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, rulesets.MaxRulesetBytes+(1<<20))
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "解析上传文件失败或文件超过 16 MiB 限制")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "请选择要上传的规则集文件（.txt 或 .yaml）")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, rulesets.MaxRulesetBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取上传文件失败")
		return
	}
	if len(data) > rulesets.MaxRulesetBytes {
		writeError(w, http.StatusBadRequest, rulesets.ErrTooLarge.Error())
		return
	}

	st, err := s.rulesets.Upload(r.Context(), name, data)
	if err != nil {
		if errors.Is(err, rulesets.ErrInvalidContent) || errors.Is(err, rulesets.ErrTooLarge) || errors.Is(err, rulesets.ErrInvalidRuleset) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "保存规则集失败: "+err.Error())
		return
	}

	settings, _ := s.store.GetSiteSettings(r.Context())
	list, ready, _ := s.rulesets.ListStatus(r.Context(), s.resolvePublicBaseURL(r, settings))
	writeJSON(w, http.StatusOK, map[string]any{
		"ruleset":  st,
		"ready":    ready,
		"rulesets": list,
	})
}

func (s *Server) handleAdminRestoreRuleset(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "name")))
	if !rulesets.IsValidName(name) {
		writeError(w, http.StatusBadRequest, rulesets.ErrInvalidRuleset.Error())
		return
	}
	var req struct {
		Sync *bool `json:"sync"`
	}
	if r.Body != nil {
		_ = decodeJSON(r, &req)
	}
	syncNow := true
	if req.Sync != nil {
		syncNow = *req.Sync
	}

	st, syncErr := s.rulesets.RestoreURLSync(r.Context(), name, syncNow)
	if errors.Is(syncErr, rulesets.ErrInvalidRuleset) {
		writeError(w, http.StatusBadRequest, syncErr.Error())
		return
	}

	settings, _ := s.store.GetSiteSettings(r.Context())
	list, ready, _ := s.rulesets.ListStatus(r.Context(), s.resolvePublicBaseURL(r, settings))
	resp := map[string]any{
		"ruleset":  st,
		"ready":    ready,
		"rulesets": list,
	}
	if syncErr != nil {
		resp["sync_error"] = syncErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAdminDeleteRuleset(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "name")))
	if !rulesets.IsValidName(name) {
		writeError(w, http.StatusBadRequest, rulesets.ErrInvalidRuleset.Error())
		return
	}

	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}

	nextList := make([]model.ClashRulesetConfig, 0, len(settings.ClashRulesets))
	found := false
	for _, rs := range settings.ClashRulesets {
		if rs.Name == name {
			found = true
			continue
		}
		nextList = append(nextList, rs)
	}
	if !found {
		writeError(w, http.StatusNotFound, "规则集不存在")
		return
	}

	candidate := settings
	candidate.ClashRulesets = nextList
	if valRes := sub.ValidateAndNormalizeCustomRules(candidate); len(valRes.Errors) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":       "无法删除该规则集，因为前置自定义规则仍引用了它：" + valRes.Errors[0].Message,
			"rule_errors": valRes.Errors,
		})
		return
	}

	if err := s.store.SaveSiteSettings(r.Context(), candidate); err != nil {
		writeError(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	if s.rulesets != nil {
		_ = s.rulesets.DeleteCache(name)
	}

	saved, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		saved = candidate
	}
	list, ready, _ := s.rulesets.ListStatus(r.Context(), s.resolvePublicBaseURL(r, saved))
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":  name,
		"ready":    ready,
		"rulesets": list,
	})
}
