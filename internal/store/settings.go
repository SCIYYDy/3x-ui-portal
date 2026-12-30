package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

const (
	settingKeySiteSettings    = "site_settings"
	settingKeySiteLogo        = "site_logo"
	settingKeyJWTSecret       = "jwt_secret"
	settingKeyTutorialsSeeded = "tutorials_seeded"
)

func (s *Store) GetRawSetting(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *Store) SetRawSetting(ctx context.Context, key, val string) error {
	now := formatTime(time.Now())
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings(key, value, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, val, now)
	return err
}

func DefaultSiteSettings() model.SiteSettings {
	return model.SiteSettings{
		SiteName:                     "3x-ui 团队门户",
		Announcement:                 "欢迎使用团队自助节点门户。请妥善保管您的个人订阅链接，勿对外公开分享。",
		SubTitle:                     "团队节点订阅",
		SubUpdateInterval:            24,
		ClashProfileName:             "",
		ClashAutoGroupName:           model.DefaultClashAutoGroupName,
		ClashAutoURL:                 model.DefaultClashAutoURL,
		ClashAutoInterval:            model.DefaultClashAutoInterval,
		ClashAutoTolerance:           model.DefaultClashAutoTolerance,
		ClashAutoTimeout:             model.DefaultClashAutoTimeout,
		ClashAutoLazy:                true,
		ClashWSEarlyData:             true,
		ClashGRPCUserAgent:           model.DefaultClashGRPCUserAgent,
		ClashRulesetMode:             model.ClashRulesetModeManaged,
		ClashRulesetSyncHours:        model.DefaultClashRulesetSyncHrs,
		ClashRulesets:                model.DefaultClashRulesets(),
		HWIDEnforceMode:              model.HWIDModeTrack,
		SelfUnbindWeeklyLimit:        2,
		ProbeIntervalSeconds:         120,
		TrafficSampleIntervalSeconds: 300,
		TrafficNICFactor:             2.0,
		TrafficAlertRatioPercent:     30,
		TrafficAlertMinMB:            1024,
		XUI: model.XUIConfig{
			AuthMode:   model.XUIAuthSession,
			APIVersion: model.XUIAPIVersionAuto,
		},
	}
}

func normalizeClashRulesets(input []model.ClashRulesetConfig) []model.ClashRulesetConfig {
	if input == nil {
		return model.DefaultClashRulesets()
	}
	defaultsByName := make(map[string]model.ClashRulesetConfig, 5)
	for _, def := range model.DefaultClashRulesets() {
		defaultsByName[def.Name] = def
	}

	seen := make(map[string]struct{}, len(input))
	out := make([]model.ClashRulesetConfig, 0, len(input))
	for _, item := range input {
		name := strings.ToLower(strings.TrimSpace(item.Name))
		if !model.IsValidClashRulesetName(name) {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}

		behavior := strings.ToLower(strings.TrimSpace(item.Behavior))
		if !model.IsValidClashRulesetBehavior(behavior) {
			behavior = model.DefaultClashRulesetBehavior(name)
		}

		target := strings.TrimSpace(item.Target)
		if target == "" {
			target = model.DefaultClashRulesetTarget(name)
		}

		source := model.ClashRulesetSourceURL
		if strings.EqualFold(strings.TrimSpace(item.Source), model.ClashRulesetSourceUploaded) {
			source = model.ClashRulesetSourceUploaded
		}

		upstreamURL := strings.TrimSpace(item.UpstreamURL)
		if upstreamURL == "" && source == model.ClashRulesetSourceURL {
			if def, ok := defaultsByName[name]; ok {
				upstreamURL = def.UpstreamURL
			}
		}

		out = append(out, model.ClashRulesetConfig{
			Name:        name,
			Behavior:    behavior,
			Target:      target,
			UpstreamURL: upstreamURL,
			Source:      source,
			Enabled:     item.Enabled,
		})
	}
	return out
}

func normalizeSiteSettings(cfg *model.SiteSettings) {
	def := DefaultSiteSettings()
	if cfg.SiteName == "" {
		cfg.SiteName = def.SiteName
	}
	if cfg.SubTitle == "" {
		cfg.SubTitle = cfg.SiteName
	}
	if cfg.SubUpdateInterval <= 0 {
		cfg.SubUpdateInterval = 24
	}
	cfg.ClashProfileName = strings.TrimSpace(cfg.ClashProfileName)
	cfg.ClashAutoGroupName = strings.TrimSpace(cfg.ClashAutoGroupName)
	if cfg.ClashAutoGroupName == "" {
		cfg.ClashAutoGroupName = model.DefaultClashAutoGroupName
	}
	cfg.ClashAutoURL = strings.TrimSpace(cfg.ClashAutoURL)
	if cfg.ClashAutoURL == "" {
		cfg.ClashAutoURL = model.DefaultClashAutoURL
	}
	if cfg.ClashAutoInterval <= 0 {
		cfg.ClashAutoInterval = model.DefaultClashAutoInterval
	} else if cfg.ClashAutoInterval < 60 {
		cfg.ClashAutoInterval = 60
	} else if cfg.ClashAutoInterval > 3600 {
		cfg.ClashAutoInterval = 3600
	}
	if cfg.ClashAutoTolerance < 0 {
		cfg.ClashAutoTolerance = 0
	} else if cfg.ClashAutoTolerance > 500 {
		cfg.ClashAutoTolerance = 500
	}
	if cfg.ClashAutoTimeout <= 0 {
		cfg.ClashAutoTimeout = model.DefaultClashAutoTimeout
	} else if cfg.ClashAutoTimeout < 500 {
		cfg.ClashAutoTimeout = 500
	} else if cfg.ClashAutoTimeout > 10000 {
		cfg.ClashAutoTimeout = 10000
	}
	cfg.ClashGRPCUserAgent = strings.TrimSpace(cfg.ClashGRPCUserAgent)
	if cfg.ClashGRPCUserAgent == "" {
		cfg.ClashGRPCUserAgent = model.DefaultClashGRPCUserAgent
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ClashRulesetMode)) {
	case model.ClashRulesetModeManual:
		cfg.ClashRulesetMode = model.ClashRulesetModeManual
	default:
		cfg.ClashRulesetMode = model.ClashRulesetModeManaged
	}
	if cfg.ClashRulesetSyncHours < 0 {
		cfg.ClashRulesetSyncHours = 0
	} else if cfg.ClashRulesetSyncHours > 720 {
		cfg.ClashRulesetSyncHours = 720
	}
	cfg.ClashRulesets = normalizeClashRulesets(cfg.ClashRulesets)
	switch cfg.HWIDEnforceMode {
	case model.HWIDModeOff, model.HWIDModeTrack, model.HWIDModeStrict:
	default:
		cfg.HWIDEnforceMode = model.HWIDModeTrack
	}
	if cfg.SelfUnbindWeeklyLimit < 0 {
		cfg.SelfUnbindWeeklyLimit = 0
	}
	if cfg.ProbeIntervalSeconds <= 0 {
		cfg.ProbeIntervalSeconds = 120
	} else if cfg.ProbeIntervalSeconds < 10 {
		cfg.ProbeIntervalSeconds = 10
	}
	if cfg.TrafficSampleIntervalSeconds <= 0 {
		cfg.TrafficSampleIntervalSeconds = 300
	} else if cfg.TrafficSampleIntervalSeconds < 30 {
		cfg.TrafficSampleIntervalSeconds = 30
	}
	if cfg.TrafficNICFactor <= 0 || math.IsNaN(cfg.TrafficNICFactor) || math.IsInf(cfg.TrafficNICFactor, 0) {
		cfg.TrafficNICFactor = 2.0
	} else {
		if cfg.TrafficNICFactor < 1.0 {
			cfg.TrafficNICFactor = 1.0
		} else if cfg.TrafficNICFactor > 4.0 {
			cfg.TrafficNICFactor = 4.0
		}
		cfg.TrafficNICFactor = math.Round(cfg.TrafficNICFactor*100) / 100
	}
	if cfg.TrafficAlertRatioPercent <= 0 {
		cfg.TrafficAlertRatioPercent = 30
	} else if cfg.TrafficAlertRatioPercent > 100 {
		cfg.TrafficAlertRatioPercent = 100
	}
	if cfg.TrafficAlertMinMB < 0 {
		cfg.TrafficAlertMinMB = 0
	}
	if cfg.XUI.AuthMode == "" {
		cfg.XUI.AuthMode = model.XUIAuthSession
	}
	if cfg.XUI.APIVersion == "" {
		cfg.XUI.APIVersion = model.XUIAPIVersionAuto
	}
}

func (s *Store) GetSiteSettings(ctx context.Context) (model.SiteSettings, error) {
	// Pre-populate defaults so Stage 1 JSON without new Stage 2 keys preserves Stage 2 defaults
	// (e.g., SelfUnbindWeeklyLimit = 2 while explicit 0 in JSON still overrides to 0).
	out := DefaultSiteSettings()
	raw, ok, err := s.GetRawSetting(ctx, settingKeySiteSettings)
	if err != nil {
		return out, err
	}
	if !ok || raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return DefaultSiteSettings(), err
	}
	normalizeSiteSettings(&out)
	return out, nil
}

func (s *Store) SaveSiteSettings(ctx context.Context, cfg model.SiteSettings) error {
	normalizeSiteSettings(&cfg)
	// site_logo_url is derived dynamically from the server-managed site_logo metadata + disk file.
	cfg.SiteLogoURL = ""
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeySiteSettings, string(b))
}

func (s *Store) GetSiteLogoMeta(ctx context.Context) (model.SiteLogoMeta, bool, error) {
	raw, ok, err := s.GetRawSetting(ctx, settingKeySiteLogo)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return model.SiteLogoMeta{}, false, err
	}
	var meta model.SiteLogoMeta
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return model.SiteLogoMeta{}, false, err
	}
	if strings.TrimSpace(meta.FileName) == "" || strings.TrimSpace(meta.ContentType) == "" || strings.TrimSpace(meta.Version) == "" {
		return model.SiteLogoMeta{}, false, nil
	}
	return meta, true, nil
}

func (s *Store) SetSiteLogoMeta(ctx context.Context, meta model.SiteLogoMeta) error {
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeySiteLogo, string(b))
}

func (s *Store) DeleteSiteLogoMeta(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, settingKeySiteLogo)
	return err
}

func (s *Store) GetOrCreateJWTSecret(ctx context.Context, envSecret string, gen func() (string, error)) (string, error) {
	if envSecret != "" {
		return envSecret, nil
	}
	val, ok, err := s.GetRawSetting(ctx, settingKeyJWTSecret)
	if err != nil {
		return "", err
	}
	if ok && val != "" {
		return val, nil
	}
	generated, err := gen()
	if err != nil {
		return "", err
	}
	if err := s.SetRawSetting(ctx, settingKeyJWTSecret, generated); err != nil {
		return "", err
	}
	return generated, nil
}
