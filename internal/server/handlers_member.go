package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

func (s *Server) handleMemberDashboard(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}

	var plan *model.Plan
	nodeCount := 0
	if u.PlanID != nil {
		if p, err := s.store.GetPlan(r.Context(), *u.PlanID); err == nil {
			plan = &p
			nodeCount = len(p.InboundBindings)
		}
	}

	baseURL := s.resolvePublicBaseURL(r, settings)
	subURL := fmt.Sprintf("%s/sub/%s", baseURL, u.SubToken)

	writeJSON(w, http.StatusOK, map[string]any{
		"user":          u,
		"plan":          plan,
		"site_name":     settings.SiteName,
		"announcement":  settings.Announcement,
		"sub_url":       subURL,
		"v2ray_sub_url": subURL + "?format=v2ray",
		"clash_sub_url": subURL + "?format=clash",
		"node_count":    nodeCount,
	})
}

func (s *Server) handleMemberResetSub(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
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
		plan, err := s.store.GetPlan(r.Context(), *u.PlanID)
		if err == nil && len(plan.InboundBindings) > 0 {
			if err := s.syncer.RotateUserUUID(r.Context(), updated, oldUUID, plan); err != nil {
				s.logger.Error("rotate user uuid in 3x-ui failed", "user", u.Username, "error", err)
				writeError(w, http.StatusBadGateway, "同步更新 3x-ui 凭证失败，旧订阅未变更")
				return
			}
		}
	}

	if err := s.store.UpdateUserSubCredentials(r.Context(), u.ID, newToken, newUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "保存新订阅凭证失败")
		return
	}

	settings, _ := s.store.GetSiteSettings(r.Context())
	baseURL := s.resolvePublicBaseURL(r, settings)
	subURL := fmt.Sprintf("%s/sub/%s", baseURL, newToken)

	writeJSON(w, http.StatusOK, map[string]any{
		"sub_token":     newToken,
		"client_uuid":   newUUID,
		"sub_url":       subURL,
		"v2ray_sub_url": subURL + "?format=v2ray",
		"clash_sub_url": subURL + "?format=clash",
	})
}

func (s *Server) handleMemberTutorials(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListTutorials(r.Context(), true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "加载教程失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tutorials": list})
}

type downloadDTO struct {
	model.DownloadItem
	DownloadURL string `json:"download_url"`
}

func (s *Server) toDownloadDTO(item model.DownloadItem) downloadDTO {
	dlURL := fmt.Sprintf("/api/downloads/%d/file", item.ID)
	if item.StorageMode == model.StorageModeExternal && item.ExternalURL != "" {
		dlURL = item.ExternalURL
	}
	return downloadDTO{
		DownloadItem: item,
		DownloadURL:  dlURL,
	}
}

func (s *Server) handleMemberDownloads(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListDownloads(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "加载下载列表失败")
		return
	}
	out := make([]downloadDTO, 0, len(list))
	for _, item := range list {
		out = append(out, s.toDownloadDTO(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"downloads": out})
}

// handleDownloadFile serves locally hosted installers without requiring login so users on bare networks can fetch them directly.
func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的下载 ID")
		return
	}
	item, err := s.store.GetDownload(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "下载项不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取下载信息失败")
		return
	}

	if item.StorageMode == model.StorageModeExternal {
		if item.ExternalURL == "" {
			writeError(w, http.StatusNotFound, "外链地址为空")
			return
		}
		http.Redirect(w, r, item.ExternalURL, http.StatusFound)
		return
	}

	safePath, err := s.resolveSafeDownloadPath(item.StoredName)
	if err != nil {
		writeError(w, http.StatusNotFound, "本地文件不可用")
		return
	}
	if _, err := os.Stat(safePath); err != nil {
		writeError(w, http.StatusNotFound, "本地文件不存在")
		return
	}

	displayName := sanitizeFileName(item.FileName)
	if displayName == "" {
		displayName = sanitizeFileName(item.StoredName)
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, displayName, url.PathEscape(displayName)))
	w.Header().Set("Content-Type", "application/octet-stream")
	if item.SHA256 != "" {
		w.Header().Set("X-Content-SHA256", item.SHA256)
	}
	http.ServeFile(w, r, safePath)
}

func (s *Server) resolveSafeDownloadPath(storedName string) (string, error) {
	storedName = strings.TrimSpace(storedName)
	if storedName == "" || strings.Contains(storedName, "/") || strings.Contains(storedName, `\`) || strings.Contains(storedName, "..") {
		return "", errors.New("unsafe stored filename")
	}
	baseDir, err := filepath.Abs(s.cfg.DownloadsDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(baseDir, filepath.Base(storedName))
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absTarget, baseDir+string(os.PathSeparator)) {
		return "", errors.New("path traversal detected")
	}
	return absTarget, nil
}
