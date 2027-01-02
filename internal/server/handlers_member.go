package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"

	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
)

// memberUserDTO intentionally omits raw_traffic_* so members only see billed traffic.
type memberUserDTO struct {
	ID                int64                `json:"id"`
	Username          string               `json:"username"`
	Role              string               `json:"role"`
	Status            string               `json:"status"`
	PlanID            *int64               `json:"plan_id"`
	PlanName          string               `json:"plan_name,omitempty"`
	SubToken          string               `json:"sub_token"`
	ClientUUID        string               `json:"client_uuid"`
	XUIEmail          string               `json:"xui_email"`
	TrafficLimitBytes int64                `json:"traffic_limit_bytes"`
	TrafficUsedBytes  int64                `json:"traffic_used_bytes"`
	TrafficUpBytes    int64                `json:"traffic_up_bytes"`
	TrafficDownBytes  int64                `json:"traffic_down_bytes"`
	DeviceLimit       int                  `json:"device_limit"`
	DeviceCount       int                  `json:"device_count"`
	Devices           []model.DeviceRecord `json:"devices,omitempty"`
	ExpiresAt         *time.Time           `json:"expires_at"`
	NextResetAt       *time.Time           `json:"next_reset_at"`
	CreatedAt         time.Time            `json:"created_at"`
	UpdatedAt         time.Time            `json:"updated_at"`
}

// memberPlanDTO intentionally omits traffic_rate so members cannot observe billing multipliers.
type memberPlanDTO struct {
	ID              int64                      `json:"id"`
	Name            string                     `json:"name"`
	Description     string                     `json:"description"`
	TrafficLimitGB  float64                    `json:"traffic_limit_gb"`
	ValidDays       int                        `json:"valid_days"`
	DeviceLimit     int                        `json:"device_limit"`
	ResetCycle      string                     `json:"reset_cycle"`
	InboundBindings []model.PlanInboundBinding `json:"inbound_bindings"`
	CreatedAt       time.Time                  `json:"created_at"`
	UpdatedAt       time.Time                  `json:"updated_at"`
}

func toMemberUserDTO(u model.User) memberUserDTO {
	return memberUserDTO{
		ID:                u.ID,
		Username:          u.Username,
		Role:              u.Role,
		Status:            u.Status,
		PlanID:            u.PlanID,
		PlanName:          u.PlanName,
		SubToken:          u.SubToken,
		ClientUUID:        u.ClientUUID,
		XUIEmail:          u.XUIEmail,
		TrafficLimitBytes: u.TrafficLimitBytes,
		TrafficUsedBytes:  u.TrafficUsedBytes,
		TrafficUpBytes:    u.TrafficUpBytes,
		TrafficDownBytes:  u.TrafficDownBytes,
		DeviceLimit:       u.DeviceLimit,
		DeviceCount:       u.DeviceCount,
		Devices:           u.Devices,
		ExpiresAt:         u.ExpiresAt,
		NextResetAt:       u.NextResetAt,
		CreatedAt:         u.CreatedAt,
		UpdatedAt:         u.UpdatedAt,
	}
}

func toMemberPlanDTO(p model.Plan) memberPlanDTO {
	return memberPlanDTO{
		ID:              p.ID,
		Name:            p.Name,
		Description:     p.Description,
		TrafficLimitGB:  p.TrafficLimitGB,
		ValidDays:       p.ValidDays,
		DeviceLimit:     p.DeviceLimit,
		ResetCycle:      p.ResetCycle,
		InboundBindings: p.InboundBindings,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       p.UpdatedAt,
	}
}

func (s *Server) handleMemberDashboard(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}

	var plan *memberPlanDTO
	nodeCount := 0
	targetCounts := nodecatalog.MemberTargetCounts(nil)
	if u.PlanID != nil {
		if p, err := s.store.GetPlan(r.Context(), *u.PlanID); err == nil {
			eff, _, cpErr := s.effectivePlanForUser(r.Context(), u, p)
			if cpErr != nil {
				s.logger.Error("read plan sync state in member dashboard failed", "user", u.Username, "plan_id", p.ID, "error", cpErr)
				writeError(w, http.StatusInternalServerError, "读取套餐同步状态失败")
				return
			}
			directory, resolveErr := s.prober.ResolveMemberDirectory(r.Context(), eff, settings)
			if resolveErr != nil {
				writeError(w, http.StatusBadGateway, "读取当前套餐节点失败")
				return
			}
			if directory.Current {
				nodes := nodecatalog.SubscriptionNodes(eff, directory.Bindings, directory.Inbounds, settings, u)
				targetCounts = nodecatalog.MemberTargetCounts(nodes)
			} else {
				targetCounts = nil
			}
			eff.InboundBindings = directory.Bindings
			dto := toMemberPlanDTO(eff)
			plan = &dto
			nodeCount = len(directory.Bindings)
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "读取套餐配置失败")
			return
		}
	}

	baseURL := s.resolvePublicBaseURL(r, settings)
	subURL := fmt.Sprintf("%s/sub/%s", baseURL, u.SubToken)

	writeJSON(w, http.StatusOK, map[string]any{
		"user":               toMemberUserDTO(u),
		"plan":               plan,
		"site_name":          settings.SiteName,
		"announcement":       settings.Announcement,
		"sub_url":            subURL,
		"v2ray_sub_url":      subURL + "?format=v2ray",
		"clash_sub_url":      subURL + "?format=clash",
		"xray_sub_url":       subURL + "?format=xray",
		"mihomo_uri_sub_url": subURL + "?format=mihomo-uri",
		"node_count":         nodeCount,
		"target_counts":      targetCounts,
	})
}

func (s *Server) handleMemberResetSub(w http.ResponseWriter, r *http.Request) {
	authUser := currentUser(r)
	if rejectDisabledMember(w, authUser, "重置订阅") {
		return
	}

	s.syncer.Lock()
	defer s.syncer.Unlock()

	u, err := s.store.GetUserByID(r.Context(), authUser.ID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "账号不存在或已失效")
		return
	}
	if rejectDisabledMember(w, u, "重置订阅") {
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
		plan, err := s.store.GetPlan(r.Context(), *u.PlanID)
		if err == nil {
			eff, _, cpErr := s.effectivePlanForUser(r.Context(), u, plan)
			if cpErr != nil {
				s.logger.Error("read plan sync state in member reset-sub failed", "user", u.Username, "plan_id", plan.ID, "error", cpErr)
				writeError(w, http.StatusInternalServerError, "读取套餐同步状态失败")
				return
			}
			plan = eff
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "读取套餐配置失败")
			return
		}
		if err == nil && (len(plan.InboundBindings) > 0 || len(plan.NodeIDs) > 0) {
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

	clearedDevices, clearErr := s.store.ClearUserDevices(r.Context(), u.ID, false, s.nowFunc())
	if clearErr != nil {
		s.logger.Warn("clear user devices on member reset-sub failed", "user", u.Username, "error", clearErr)
	}

	settings, _ := s.store.GetSiteSettings(r.Context())
	baseURL := s.resolvePublicBaseURL(r, settings)
	subURL := fmt.Sprintf("%s/sub/%s", baseURL, newToken)

	writeJSON(w, http.StatusOK, map[string]any{
		"sub_token":          newToken,
		"client_uuid":        newUUID,
		"sub_url":            subURL,
		"v2ray_sub_url":      subURL + "?format=v2ray",
		"clash_sub_url":      subURL + "?format=clash",
		"xray_sub_url":       subURL + "?format=xray",
		"mihomo_uri_sub_url": subURL + "?format=mihomo-uri",
		"cleared_devices":    clearedDevices,
	})
}

func (s *Server) handleMemberListDevices(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if rejectDisabledMember(w, u, "管理设备") {
		return
	}
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}
	devices, err := s.store.ListUserDevices(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取设备列表失败")
		return
	}
	since := s.nowFunc().Add(-7 * 24 * time.Hour)
	used7d, err := s.store.CountMemberUnbindsSince(r.Context(), u.ID, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取解绑记录失败")
		return
	}
	remaining := 0
	if settings.SelfUnbindWeeklyLimit > used7d {
		remaining = settings.SelfUnbindWeeklyLimit - used7d
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"devices":                  devices,
		"device_limit":             u.DeviceLimit,
		"hwid_enforce_mode":        settings.HWIDEnforceMode,
		"self_unbind_weekly_limit": settings.SelfUnbindWeeklyLimit,
		"self_unbind_used_7d":      used7d,
		"self_unbind_remaining_7d": remaining,
	})
}

func (s *Server) handleMemberUnbindDevice(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if rejectDisabledMember(w, u, "解绑设备") {
		return
	}
	deviceID, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的设备 ID")
		return
	}
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}

	now := s.nowFunc()
	removed, err := s.store.MemberUnbindDevice(r.Context(), u.ID, deviceID, settings.SelfUnbindWeeklyLimit, now)
	switch {
	case errors.Is(err, store.ErrSelfUnbindDisabled):
		writeError(w, http.StatusForbidden, "当前站点未开启成员自助解绑，请联系管理员处理")
		return
	case errors.Is(err, store.ErrSelfUnbindLimitReached):
		writeError(w, http.StatusTooManyRequests, "最近 7 天内自助解绑次数已达上限，请稍后再试或联系管理员")
		return
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "设备不存在或不属于当前账号")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "解绑设备失败")
		return
	}

	used7d, _ := s.store.CountMemberUnbindsSince(r.Context(), u.ID, now.Add(-7*24*time.Hour))
	remaining := 0
	if settings.SelfUnbindWeeklyLimit > used7d {
		remaining = settings.SelfUnbindWeeklyLimit - used7d
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":                   "ok",
		"device":                   removed,
		"self_unbind_used_7d":      used7d,
		"self_unbind_remaining_7d": remaining,
	})
}

func (s *Server) handleMemberNodesStatus(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	nodes, err := s.prober.MemberStatusForUser(r.Context(), u)
	if err != nil {
		s.logger.Error("read member node status failed", "user", u.Username, "error", err)
		writeError(w, http.StatusInternalServerError, "读取节点探测状态失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":          nodes,
		"last_probed_at": s.prober.LastProbedAt(),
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

// handleDownloadFile serves locally hosted installers to authenticated users.
func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	if rejectDisabledMember(w, currentUser(r), "下载安装包") {
		return
	}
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
		if err := validateExternalDownloadURL(item.ExternalURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		http.Redirect(w, r, item.ExternalURL, http.StatusFound)
		return
	}

	safePath, err := s.resolveSafeDownloadPathForRead(item.StoredName)
	if err != nil {
		writeError(w, http.StatusNotFound, "本地文件不可用")
		return
	}

	displayName := sanitizeFileName(item.FileName)
	if displayName == "" {
		displayName = sanitizeFileName(item.StoredName)
	}
	targetLabel := displayName
	if strings.TrimSpace(item.Name) != "" && item.Name != displayName {
		targetLabel = fmt.Sprintf("%s (%s)", strings.TrimSpace(item.Name), displayName)
	}
	setTrafficTarget(r.Context(), traffic.CategoryPortalDownload, fmt.Sprintf("%s #%d", targetLabel, item.ID))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, displayName, url.PathEscape(displayName)))
	w.Header().Set("Content-Type", "application/octet-stream")
	if item.SHA256 != "" {
		w.Header().Set("X-Content-SHA256", item.SHA256)
	}
	http.ServeFile(w, r, safePath)
}

func (s *Server) resolveSafeDownloadPath(storedName string) (string, error) {
	storedName = strings.TrimSpace(storedName)
	if storedName == "" || storedName == "." || storedName == ".." ||
		strings.Contains(storedName, "/") || strings.Contains(storedName, `\`) ||
		strings.Contains(storedName, "..") || strings.ContainsRune(storedName, 0) {
		return "", errors.New("unsafe stored filename")
	}
	if filepath.Base(storedName) != storedName {
		return "", errors.New("unsafe stored filename")
	}
	baseDir, err := filepath.Abs(s.cfg.DownloadsDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(baseDir, storedName)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absTarget, baseDir+string(os.PathSeparator)) {
		return "", errors.New("path traversal detected")
	}
	return absTarget, nil
}

// resolveSafeDownloadPathForRead verifies the target exists as a regular non-symlink file
// whose resolved real path stays strictly within the resolved downloads directory.
func (s *Server) resolveSafeDownloadPathForRead(storedName string) (string, error) {
	absTarget, err := s.resolveSafeDownloadPath(storedName)
	if err != nil {
		return "", err
	}
	linfo, err := os.Lstat(absTarget)
	if err != nil {
		return "", err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("symlink download not allowed")
	}
	if !linfo.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	realBase, err := filepath.EvalSymlinks(s.cfg.DownloadsDir)
	if err != nil {
		return "", err
	}
	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(realTarget, realBase+string(os.PathSeparator)) {
		return "", errors.New("symlink escape detected")
	}
	return realTarget, nil
}
