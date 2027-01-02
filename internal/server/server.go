package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/ipguard"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
	"github.com/SCIYYDy/3x-ui-portal/internal/webui"
)

type ctxKey string

const ctxKeyUser ctxKey = "auth_user"

type Server struct {
	nodeReviews       conversionReviewCache
	inboundEdits      [32]sync.Mutex
	conversionReviews conversionReviewCache
	cfg               config.Config
	store             *store.Store
	auth              *auth.Manager
	syncer            *syncer.Syncer
	prober            *probe.Prober
	traffic           *traffic.Collector
	rulesets          *rulesets.Manager
	nodeCatalog       *nodecatalog.Manager
	ipGuard           *ipguard.Manager
	logger            *slog.Logger
	loginLimiter      *auth.RateLimiter
	regLimiter        *auth.RateLimiter
	router            chi.Router
	spaFS             fs.FS
	nowFunc           func() time.Time
	maxUploadBytes    int64
}

func resolveRulesetsDir(cfg config.Config) string {
	if strings.TrimSpace(cfg.RulesetsDir) != "" {
		return cfg.RulesetsDir
	}
	if strings.TrimSpace(cfg.DataDir) != "" {
		return filepath.Join(cfg.DataDir, "rulesets")
	}
	if strings.TrimSpace(cfg.DBPath) != "" && cfg.DBPath != ":memory:" {
		return filepath.Join(filepath.Dir(cfg.DBPath), "rulesets")
	}
	return ""
}

func New(cfg config.Config, st *store.Store, authMgr *auth.Manager, sy *syncer.Syncer, pr *probe.Prober, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	if pr == nil {
		pr = probe.New(st, cfg.ProbeInterval, logger)
	}
	tc := traffic.New(st, cfg, logger)
	rs := rulesets.New(st, resolveRulesetsDir(cfg), logger)
	nc := nodecatalog.New(st, logger)
	ig := ipguard.New(st, cfg, logger)
	ig.SetActiveInboundPortFunc(tc.IsActiveInboundPort)
	s := &Server{
		cfg:            cfg,
		store:          st,
		auth:           authMgr,
		syncer:         sy,
		prober:         pr,
		traffic:        tc,
		rulesets:       rs,
		nodeCatalog:    nc,
		ipGuard:        ig,
		logger:         logger,
		loginLimiter:   auth.NewRateLimiter(20, time.Minute),
		regLimiter:     auth.NewRateLimiter(15, time.Minute),
		nowFunc:        func() time.Time { return time.Now().UTC() },
		maxUploadBytes: 512 << 20,
	}
	nc.SetOnChanged(s.triggerProbeAsync)
	if distFS, err := webui.DistFS(); err == nil {
		s.spaFS = distFS
	}
	s.setupRoutes()
	return s
}

// SetNowFunc overrides the server clock (primarily for tests).
func (s *Server) SetNowFunc(fn func() time.Time) {
	if fn != nil {
		s.nowFunc = fn
		if s.traffic != nil {
			s.traffic.SetNowFunc(fn)
		}
		if s.rulesets != nil {
			s.rulesets.SetNowFunc(fn)
		}
		if s.nodeCatalog != nil {
			s.nodeCatalog.SetNowFunc(fn)
		}
		if s.ipGuard != nil {
			s.ipGuard.SetNowFunc(fn)
		}
	}
}

// SetTrafficCollector replaces the server's traffic collector (e.g. shared with background Run loop).
func (s *Server) SetTrafficCollector(tc *traffic.Collector) {
	if tc != nil {
		s.traffic = tc
		if s.ipGuard != nil {
			s.ipGuard.SetActiveInboundPortFunc(tc.IsActiveInboundPort)
		}
	}
}

// TrafficCollector returns the active traffic collector attached to this server.
func (s *Server) TrafficCollector() *traffic.Collector {
	return s.traffic
}

// SetRulesetsManager replaces the server's ruleset manager (e.g. shared with background Run loop).
func (s *Server) SetRulesetsManager(rm *rulesets.Manager) {
	if rm != nil {
		s.rulesets = rm
	}
}

// Rulesets returns the active self-hosted ruleset manager attached to this server.
func (s *Server) Rulesets() *rulesets.Manager {
	return s.rulesets
}

// SetNodeCatalogManager replaces the server's node catalog & CF pool manager (e.g. shared with background Run loop).
func (s *Server) SetNodeCatalogManager(nc *nodecatalog.Manager) {
	if nc != nil {
		s.nodeCatalog = nc
		nc.SetOnChanged(s.triggerProbeAsync)
	}
}

// NodeCatalog returns the active node catalog & CF pool manager attached to this server.
func (s *Server) NodeCatalog() *nodecatalog.Manager {
	return s.nodeCatalog
}

// SetIPGuardManager replaces the server's local IP guard manager (e.g. shared with background Run loop).
func (s *Server) SetIPGuardManager(ig *ipguard.Manager) {
	if ig != nil {
		s.ipGuard = ig
		if s.traffic != nil {
			ig.SetActiveInboundPortFunc(s.traffic.IsActiveInboundPort)
		}
	}
}

// IPGuard returns the active local IP guard manager attached to this server.
func (s *Server) IPGuard() *ipguard.Manager {
	return s.ipGuard
}

// SetRateLimits allows tests to customize rate limit thresholds.
func (s *Server) SetRateLimits(loginLimit, regLimit int, window time.Duration) {
	s.loginLimiter = auth.NewRateLimiter(loginLimit, window)
	s.regLimiter = auth.NewRateLimiter(regLimit, window)
}

// SetMaxUploadBytes overrides the local installer upload size limit (primarily for tests).
func (s *Server) SetMaxUploadBytes(n int64) {
	if n > 0 {
		s.maxUploadBytes = n
	}
}

// SetSPAFS overrides the embedded SPA static filesystem (primarily for tests).
func (s *Server) SetSPAFS(fsys fs.FS) {
	s.spaFS = fsys
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.router.ServeHTTP(w, r)
}

func (s *Server) setupRoutes() {
	r := chi.NewRouter()
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(s.trafficMetricsMiddleware)
	r.Use(middleware.Compress(5))

	// Health & Subscription (unauthenticated)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	r.Get("/favicon.ico", s.handleFavicon)
	r.Get("/sub/{token}", s.handleSubscription)
	r.Get("/clash-rules/{file}", s.handlePublicClashRuleset)
	r.Get("/api/public/site", s.handlePublicSite)
	r.Get("/api/public/site-logo", s.handlePublicSiteLogo)

	// Setup & Auth
	r.Get("/api/setup/status", s.handleSetupStatus)
	r.Post("/api/setup", s.handleSetupAdmin)
	r.Post("/api/auth/login", s.handleLogin)
	r.Post("/api/auth/register", s.handleRegister)
	r.Post("/api/auth/logout", s.handleLogout)

	// Authenticated routes
	r.Group(func(ar chi.Router) {
		ar.Use(s.requireAuth)
		ar.Get("/api/auth/me", s.handleMe)
		ar.Post("/api/auth/password", s.handleChangePassword)

		// Member routes
		ar.Get("/api/member/dashboard", s.handleMemberDashboard)
		ar.Post("/api/member/reset-sub", s.handleMemberResetSub)
		ar.Get("/api/member/devices", s.handleMemberListDevices)
		ar.Delete("/api/member/devices/{id}", s.handleMemberUnbindDevice)
		ar.Get("/api/member/nodes/status", s.handleMemberNodesStatus)
		ar.Get("/api/tutorials", s.handleMemberTutorials)
		ar.Get("/api/downloads", s.handleMemberDownloads)
		ar.Get("/api/downloads/{id}/file", s.handleDownloadFile)

		// Admin routes
		ar.Route("/api/admin", func(adm chi.Router) {
			adm.Use(s.requireAdmin)
			adm.Get("/overview", s.handleAdminOverview)
			adm.Get("/settings", s.handleAdminGetSettings)
			adm.Put("/settings", s.handleAdminUpdateSettings)
			adm.Post("/site-logo", s.handleAdminUploadSiteLogo)
			adm.Delete("/site-logo", s.handleAdminDeleteSiteLogo)
			adm.Get("/rulesets", s.handleAdminListRulesets)
			adm.Post("/rulesets/sync", s.handleAdminSyncRulesets)
			adm.Post("/rulesets/{name}/upload", s.handleAdminUploadRuleset)
			adm.Post("/rulesets/{name}/restore", s.handleAdminRestoreRuleset)
			adm.Delete("/rulesets/{name}", s.handleAdminDeleteRuleset)
			adm.Post("/xui/test", s.handleAdminTestXUI)
			adm.Get("/xui/inbounds", s.handleAdminListXUIInbounds)
			adm.Post("/xui/inbounds", s.handleAdminCreateXUIInbound)
			adm.Put("/xui/inbounds/{id}", s.handleAdminUpdateXUIInbound)
			adm.Post("/xui/inbounds/{id}/enable", s.handleAdminSetXUIInboundEnable)
			adm.Post("/xui/inbounds/{id}/reset-traffic", s.handleAdminResetXUIInboundTraffic)
			adm.Delete("/xui/inbounds/{id}", s.handleAdminDeleteXUIInbound)
			adm.Get("/node-catalog", s.handleAdminGetNodeCatalog)
			adm.Post("/node-catalog/{id}/preview", s.handleAdminPreviewNode)
			adm.Put("/node-catalog/{id}", s.handleAdminUpsertNodeCatalogEntry)
			adm.Get("/cf-pool", s.handleAdminGetPool)
			adm.Post("/cf-pool/preview", s.handleAdminPoolPreview)
			adm.Post("/cf-pool/apply", s.handleAdminPoolApply)
			adm.Put("/cf-pool", s.handleAdminUpdateCFPool)
			adm.Post("/cf-pool/refresh", s.handleAdminRefreshCFPool)
			adm.Post("/sync", s.handleAdminTriggerSync)
			adm.Get("/nodes/status", s.handleAdminNodesStatus)
			adm.Post("/nodes/probe", s.handleAdminTriggerProbe)
			adm.Get("/traffic/summary", s.handleAdminTrafficSummary)
			adm.Get("/traffic/non-node/top", s.handleAdminTrafficNonNodeTop)
			adm.Post("/traffic/sample", s.handleAdminTrafficSample)

			adm.Get("/ip-guard/overview", s.handleAdminIPGuardOverview)
			adm.Get("/ip-guard/bans", s.handleAdminIPGuardListBans)
			adm.Get("/ip-guard/anomalies", s.handleAdminIPGuardListAnomalies)
			adm.Post("/ip-guard/refresh", s.handleAdminIPGuardRefresh)
			adm.Put("/ip-guard/config", s.handleAdminIPGuardUpdateConfig)
			adm.Post("/ip-guard/bans", s.handleAdminIPGuardCreateBan)
			adm.Post("/ip-guard/bans/{id}/unban", s.handleAdminIPGuardUnban)
			adm.Get("/ip-guard/ips/{ip}", s.handleAdminIPGuardIPDetail)

			adm.Get("/plans", s.handleAdminListPlans)
			adm.Post("/plans", s.handleAdminCreatePlan)
			adm.Post("/plans/{id}/preview", s.handleAdminPreviewPlan)
			adm.Put("/plans/{id}", s.handleAdminUpdatePlan)
			adm.Delete("/plans/{id}", s.handleAdminDeletePlan)

			adm.Get("/invites", s.handleAdminListInvites)
			adm.Post("/invites", s.handleAdminCreateInvites)
			adm.Post("/invites/{id}/revoke", s.handleAdminRevokeInvite)
			adm.Delete("/invites/{id}", s.handleAdminDeleteInvite)
			adm.Get("/invites/{id}/usages", s.handleAdminListInviteUsages)

			adm.Get("/users", s.handleAdminListUsers)
			adm.Put("/users/{id}", s.handleAdminUpdateUser)
			adm.Post("/users/{id}/reset-traffic", s.handleAdminResetUserTraffic)
			adm.Post("/users/{id}/reset-sub", s.handleAdminResetUserSub)
			adm.Post("/users/{id}/reset-password", s.handleAdminResetUserPassword)
			adm.Delete("/users/{id}", s.handleAdminDeleteUser)
			adm.Get("/users/{id}/devices", s.handleAdminListUserDevices)
			adm.Delete("/users/{id}/devices/{deviceId}", s.handleAdminUnbindUserDevice)
			adm.Delete("/users/{id}/devices", s.handleAdminClearUserDevices)

			adm.Get("/tutorials", s.handleAdminListTutorials)
			adm.Post("/tutorials", s.handleAdminCreateTutorial)
			adm.Put("/tutorials/{id}", s.handleAdminUpdateTutorial)
			adm.Delete("/tutorials/{id}", s.handleAdminDeleteTutorial)

			adm.Get("/downloads", s.handleAdminListDownloads)
			adm.Post("/downloads", s.handleAdminCreateDownload)
			adm.Put("/downloads/{id}", s.handleAdminUpdateDownload)
			adm.Delete("/downloads/{id}", s.handleAdminDeleteDownload)
		})
	})

	// Embedded SPA static frontend
	r.NotFound(s.handleSPA())
	s.router = r
}

const defaultPortalTitle = "Portal"

const defaultSPAFallbackHTML = `<!doctype html><html lang="zh-CN"><head><meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1.0" /><link id="portal-favicon" rel="icon" href="/favicon.ico" /><title>Portal</title></head><body><h1>Portal</h1><p>Frontend assets have not been built yet. Run <code>cd web && npm ci && npm run build</code>.</p></body></html>`

var (
	spaTitleTagRe   = regexp.MustCompile(`(?is)<title\b[^>]*>.*?</title>`)
	spaFaviconTagRe = regexp.MustCompile(`(?is)<link\b[^>]*\bid\s*=\s*["']portal-favicon["'][^>]*>`)
	spaHeadCloseRe  = regexp.MustCompile(`(?is)</head>`)
)

func replaceFirstMatch(input string, re *regexp.Regexp, replacement string) (string, bool) {
	loc := re.FindStringIndex(input)
	if loc == nil {
		return input, false
	}
	return input[:loc[0]] + replacement + input[loc[1]:], true
}

func (s *Server) resolveSPASiteMeta(ctx context.Context) (title string, logoURL string, logoType string) {
	title = defaultPortalTitle
	if s.store == nil {
		return title, "", ""
	}
	if settings, err := s.store.GetSiteSettings(ctx); err == nil {
		if trimmed := strings.TrimSpace(settings.SiteName); trimmed != "" {
			title = trimmed
		}
	}
	if meta, _, ok := s.statActiveSiteLogo(ctx); ok && strings.TrimSpace(meta.Version) != "" {
		logoURL = "/api/public/site-logo?v=" + url.QueryEscape(meta.Version)
		logoType = meta.ContentType
	}
	return title, logoURL, logoType
}

func injectSPAMetadata(rawHTML, title, logoURL, logoType string) string {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		cleanTitle = defaultPortalTitle
	}
	titleTag := "<title>" + html.EscapeString(cleanTitle) + "</title>"

	out, replacedTitle := replaceFirstMatch(rawHTML, spaTitleTagRe, titleTag)
	if !replacedTitle {
		out, _ = replaceFirstMatch(out, spaHeadCloseRe, titleTag+"\n</head>")
	}

	faviconTag := `<link id="portal-favicon" rel="icon" href="/favicon.ico" />`
	if strings.TrimSpace(logoURL) != "" {
		if strings.TrimSpace(logoType) != "" {
			faviconTag = fmt.Sprintf(`<link id="portal-favicon" rel="icon" type="%s" href="%s" />`,
				html.EscapeString(logoType), html.EscapeString(logoURL))
		} else {
			faviconTag = fmt.Sprintf(`<link id="portal-favicon" rel="icon" href="%s" />`,
				html.EscapeString(logoURL))
		}
	}

	var replacedFavicon bool
	out, replacedFavicon = replaceFirstMatch(out, spaFaviconTagRe, faviconTag)
	if !replacedFavicon {
		out, _ = replaceFirstMatch(out, spaHeadCloseRe, faviconTag+"\n</head>")
	}
	return out
}

func (s *Server) handleSPA() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" ||
			strings.HasPrefix(r.URL.Path, "/sub/") || r.URL.Path == "/sub" ||
			strings.HasPrefix(r.URL.Path, "/clash-rules/") || r.URL.Path == "/clash-rules" {
			writeError(w, http.StatusNotFound, "接口不存在")
			return
		}

		distFS := s.spaFS
		cleanPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		isAssetPath := cleanPath == "assets" || strings.HasPrefix(cleanPath, "assets/")

		if distFS != nil && cleanPath != "" && cleanPath != "." && cleanPath != "index.html" {
			if f, err := distFS.Open(cleanPath); err == nil {
				info, statErr := f.Stat()
				_ = f.Close()
				if statErr == nil && !info.IsDir() {
					http.FileServer(http.FS(distFS)).ServeHTTP(w, r)
					return
				}
			}
		}

		if isAssetPath {
			http.NotFound(w, r)
			return
		}

		// SPA entry & history fallback -> inject dynamic <title> and #portal-favicon into index.html
		templateHTML := defaultSPAFallbackHTML
		if distFS != nil {
			if indexBytes, err := fs.ReadFile(distFS, "index.html"); err == nil && len(indexBytes) > 0 {
				templateHTML = string(indexBytes)
			}
		}

		title, logoURL, logoType := s.resolveSPASiteMeta(r.Context())
		rendered := injectSPAMetadata(templateHTML, title, logoURL, logoType)

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(rendered))
		}
	}
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := auth.ReadTokenFromRequest(r)
		claims, err := s.auth.Verify(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		u, err := s.store.GetUserByID(r.Context(), claims.UserID)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "账号不存在或已失效")
			return
		}
		setTrafficActor(r.Context(), u.Username)
		ctx := context.WithValue(r.Context(), ctxKeyUser, u)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		if u.Role != model.RoleAdmin {
			writeError(w, http.StatusForbidden, "需要管理员权限")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func currentUser(r *http.Request) model.User {
	if u, ok := r.Context().Value(ctxKeyUser).(model.User); ok {
		return u
	}
	return model.User{}
}

func rejectDisabledMember(w http.ResponseWriter, u model.User, action string) bool {
	if u.Role != model.RoleAdmin && u.Status == model.UserStatusDisabled {
		writeError(w, http.StatusForbidden, "账号已被停用，无法"+action)
		return true
	}
	return false
}

func validatePassword(password string) error {
	if len(password) < 6 {
		return errors.New("密码长度至少 6 位")
	}
	if len(password) > 72 {
		return errors.New("密码长度不能超过 72 字节")
	}
	if strings.TrimSpace(password) == "" {
		return errors.New("密码不能全为空白字符")
	}
	return nil
}

func validateExternalDownloadURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("外部下载链接格式无效")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return nil
	default:
		return errors.New("外部下载链接仅支持 http 或 https 协议")
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func parseIDParam(r *http.Request, name string) (int64, error) {
	raw := chi.URLParam(r, name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			return cf
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[0]); ip != "" {
				return ip
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			return xri
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func (s *Server) resolvePublicBaseURL(r *http.Request, settings model.SiteSettings) string {
	if base := strings.TrimRight(strings.TrimSpace(settings.PublicBaseURL), "/"); base != "" {
		return base
	}
	if base := strings.TrimRight(strings.TrimSpace(s.cfg.PublicBaseURL), "/"); base != "" {
		return base
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
