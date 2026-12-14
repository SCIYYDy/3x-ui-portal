package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
		SiteName:          "3x-ui 团队门户",
		Announcement:      "欢迎使用团队自助节点门户。请妥善保管您的个人订阅链接，勿对外公开分享。",
		SubTitle:          "团队节点订阅",
		SubUpdateInterval: 24,
		XUI: model.XUIConfig{
			AuthMode:   model.XUIAuthSession,
			APIVersion: model.XUIAPIVersionAuto,
		},
	}
}

func (s *Store) GetSiteSettings(ctx context.Context) (model.SiteSettings, error) {
	def := DefaultSiteSettings()
	raw, ok, err := s.GetRawSetting(ctx, settingKeySiteSettings)
	if err != nil {
		return def, err
	}
	if !ok || raw == "" {
		return def, nil
	}
	var out model.SiteSettings
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return def, err
	}
	if out.SiteName == "" {
		out.SiteName = def.SiteName
	}
	if out.SubTitle == "" {
		out.SubTitle = out.SiteName
	}
	if out.SubUpdateInterval <= 0 {
		out.SubUpdateInterval = 24
	}
	if out.XUI.AuthMode == "" {
		out.XUI.AuthMode = model.XUIAuthSession
	}
	if out.XUI.APIVersion == "" {
		out.XUI.APIVersion = model.XUIAPIVersionAuto
	}
	return out, nil
}

func (s *Store) SaveSiteSettings(ctx context.Context, cfg model.SiteSettings) error {
	if cfg.SiteName == "" {
		cfg.SiteName = "3x-ui 团队门户"
	}
	if cfg.SubTitle == "" {
		cfg.SubTitle = cfg.SiteName
	}
	if cfg.SubUpdateInterval <= 0 {
		cfg.SubUpdateInterval = 24
	}
	if cfg.XUI.AuthMode == "" {
		cfg.XUI.AuthMode = model.XUIAuthSession
	}
	if cfg.XUI.APIVersion == "" {
		cfg.XUI.APIVersion = model.XUIAPIVersionAuto
	}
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
