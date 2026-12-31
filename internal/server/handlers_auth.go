package server

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

var usernameRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{2,31}$`)

func (s *Server) handlePublicSite(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "加载站点配置失败")
		return
	}
	admins, err := s.store.CountAdmins(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "检查初始化状态失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"site_name":       settings.SiteName,
		"announcement":    settings.Announcement,
		"site_logo_url":   s.currentSiteLogoURL(r.Context()),
		"needs_setup":     admins == 0,
		"public_base_url": s.resolvePublicBaseURL(r, settings),
	})
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	admins, err := s.store.CountAdmins(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询初始化状态失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"needs_setup": admins == 0})
}

func (s *Server) handleSetupAdmin(w http.ResponseWriter, r *http.Request) {
	admins, err := s.store.CountAdmins(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "检查管理员状态失败")
		return
	}
	if admins > 0 {
		writeError(w, http.StatusForbidden, "管理员已初始化，无法重复设置")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		SiteName string `json:"site_name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !usernameRegex.MatchString(req.Username) {
		writeError(w, http.StatusBadRequest, "用户名需为 3-32 位字母、数字或 ._- 且以字母数字开头")
		return
	}
	if err := validatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "密码加密失败")
		return
	}
	subToken, err := auth.GenerateTokenHex(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成凭证失败")
		return
	}

	admin, err := s.store.CreateFirstAdmin(r.Context(), model.User{
		Username:     req.Username,
		PasswordHash: hash,
		Role:         model.RoleAdmin,
		Status:       model.UserStatusActive,
		SubToken:     subToken,
		ClientUUID:   uuid.NewString(),
		XUIEmail:     req.Username,
	})
	if errors.Is(err, store.ErrAdminExists) {
		writeError(w, http.StatusForbidden, "管理员已初始化，无法重复设置")
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, "创建管理员失败")
		return
	}

	if strings.TrimSpace(req.SiteName) != "" {
		settings, _ := s.store.GetSiteSettings(r.Context())
		settings.SiteName = strings.TrimSpace(req.SiteName)
		if settings.SubTitle == "" {
			settings.SubTitle = settings.SiteName
		}
		_ = s.store.SaveSiteSettings(r.Context(), settings)
	}

	jwtToken, err := s.auth.Sign(admin.ID, admin.Username, admin.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "签发会话失败")
		return
	}
	s.auth.SetSessionCookie(w, jwtToken)
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":  admin,
		"token": jwtToken,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.loginLimiter.AllowAt(ip, s.nowFunc()) {
		writeError(w, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "请输入用户名和密码")
		return
	}

	u, err := s.store.GetUserByUsername(r.Context(), req.Username)
	if err != nil || !auth.CheckPassword(u.PasswordHash, req.Password) {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}

	jwtToken, err := s.auth.Sign(u.ID, u.Username, u.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "签发会话失败")
		return
	}
	s.auth.SetSessionCookie(w, jwtToken)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":  toMemberUserDTO(u),
		"token": jwtToken,
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.regLimiter.AllowAt(ip, s.nowFunc()) {
		writeError(w, http.StatusTooManyRequests, "注册请求过于频繁，请稍后再试")
		return
	}

	var req struct {
		InviteCode string `json:"invite_code"`
		Username   string `json:"username"`
		Password   string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.InviteCode = strings.TrimSpace(req.InviteCode)
	req.Username = strings.TrimSpace(req.Username)
	if req.InviteCode == "" {
		writeError(w, http.StatusBadRequest, "请输入邀请码")
		return
	}
	if !usernameRegex.MatchString(req.Username) {
		writeError(w, http.StatusBadRequest, "用户名需为 3-32 位字母、数字或 ._- 且以字母数字开头")
		return
	}
	if err := validatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "密码加密失败")
		return
	}
	subToken, err := auth.GenerateTokenHex(24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成订阅凭证失败")
		return
	}
	clientUUID := uuid.NewString()

	s.syncer.Lock()
	user, plan, inviteID, err := s.store.RegisterMemberWithInvite(r.Context(), store.RegisterMemberParams{
		InviteCode:   req.InviteCode,
		Username:     req.Username,
		PasswordHash: hash,
		SubToken:     subToken,
		ClientUUID:   clientUUID,
		ClientIP:     ip,
		Now:          s.nowFunc(),
	})
	if err != nil {
		s.syncer.Unlock()
		switch {
		case errors.Is(err, store.ErrInviteInvalid):
			writeError(w, http.StatusBadRequest, "邀请码不存在")
		case errors.Is(err, store.ErrInviteRevoked):
			writeError(w, http.StatusBadRequest, "邀请码已作废")
		case errors.Is(err, store.ErrInviteExpired):
			writeError(w, http.StatusBadRequest, "邀请码已过期")
		case errors.Is(err, store.ErrInviteExhausted):
			writeError(w, http.StatusBadRequest, "邀请码使用次数已用尽")
		case errors.Is(err, store.ErrUsernameExists):
			writeError(w, http.StatusConflict, "用户名已被占用")
		default:
			writeError(w, http.StatusInternalServerError, "注册失败")
		}
		return
	}

	// Provision client in 3x-ui; rollback DB & invite count on failure so no dirty state leaks.
	if err := s.syncer.ProvisionUser(r.Context(), user, plan); err != nil {
		_ = s.store.RollbackMemberRegistration(r.Context(), user.ID, inviteID)
		s.syncer.Unlock()
		s.logger.Error("3x-ui provisioning failed during registration", "username", user.Username, "error", err)
		writeError(w, http.StatusBadGateway, "节点自动开户失败，请稍后重试或联系管理员检查 3x-ui 连接")
		return
	}
	s.syncer.Unlock()

	jwtToken, err := s.auth.Sign(user.ID, user.Username, user.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "签发会话失败")
		return
	}
	s.auth.SetSessionCookie(w, jwtToken)
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":  toMemberUserDTO(user),
		"token": jwtToken,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": toMemberUserDTO(currentUser(r))})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if rejectDisabledMember(w, u, "修改密码") {
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !auth.CheckPassword(u.PasswordHash, req.OldPassword) {
		writeError(w, http.StatusBadRequest, "原密码不正确")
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
	if err := s.store.UpdateUserPassword(r.Context(), u.ID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, "更新密码失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
