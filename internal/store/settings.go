package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

const (
	settingKeySiteSettings    = "site_settings"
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
		SiteName:              "3x-ui 团队门户",
		Announcement:          "欢迎使用团队自助节点门户。请妥善保管您的个人订阅链接，勿对外公开分享。",
		SubTitle:              "团队节点订阅",
		SubUpdateInterval:     24,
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
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeySiteSettings, string(b))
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
