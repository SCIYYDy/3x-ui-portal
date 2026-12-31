package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/ipguard"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := config.Load()

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Error("failed to open sqlite store", "path", cfg.DBPath, "error", err)
		os.Exit(1)
	}
	defer st.Close()

	ctx := context.Background()

	jwtSecret, err := st.GetOrCreateJWTSecret(ctx, cfg.JWTSecret, func() (string, error) {
		return auth.GenerateTokenHex(32)
	})
	if err != nil {
		logger.Error("failed to initialize jwt secret", "error", err)
		os.Exit(1)
	}

	if err := bootstrapInitialData(ctx, cfg, st, logger); err != nil {
		logger.Error("bootstrap failed", "error", err)
		os.Exit(1)
	}

	authMgr := auth.NewManagerWithTTL(jwtSecret, cfg.CookieSecure, cfg.SessionTTL)
	sy := syncer.New(st, cfg.SyncInterval, logger)
	pr := probe.New(st, cfg.ProbeInterval, logger)
	tc := traffic.New(st, cfg, logger)
	rs := rulesets.New(st, cfg.RulesetsDir, logger)
	nc := nodecatalog.New(st, logger)
	ig := ipguard.New(st, cfg, logger)
	ig.SetActiveInboundPortFunc(tc.IsActiveInboundPort)
	srv := server.New(cfg, st, authMgr, sy, pr, logger)
	srv.SetTrafficCollector(tc)
	srv.SetRulesetsManager(rs)
	srv.SetNodeCatalogManager(nc)
	srv.SetIPGuardManager(ig)

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sy.Run(runCtx)
	go pr.Run(runCtx)
	go tc.Run(runCtx)
	go rs.Run(runCtx)
	go nc.Run(runCtx)
	go ig.Run(runCtx)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("3x-ui-portal listening", "addr", cfg.ListenAddr, "db", cfg.DBPath)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		logger.Error("http server error", "error", err)
		os.Exit(1)
	case sig := <-sigCh:
		logger.Info("shutting down", "signal", sig.String())
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutCancel()
		_ = httpSrv.Shutdown(shutCtx)
	}
}

func bootstrapInitialData(ctx context.Context, cfg config.Config, st *store.Store, logger *slog.Logger) error {
	// Bootstrap admin from env if none exists yet.
	admins, err := st.CountAdmins(ctx)
	if err != nil {
		return err
	}
	if admins == 0 && cfg.AdminUser != "" && cfg.AdminPass != "" {
		hash, err := auth.HashPassword(cfg.AdminPass)
		if err != nil {
			return err
		}
		subToken, err := auth.GenerateTokenHex(24)
		if err != nil {
			return err
		}
		if _, err := st.CreateUser(ctx, model.User{
			Username:     cfg.AdminUser,
			PasswordHash: hash,
			Role:         model.RoleAdmin,
			Status:       model.UserStatusActive,
			SubToken:     subToken,
			ClientUUID:   uuid.NewString(),
			XUIEmail:     cfg.AdminUser,
		}); err != nil {
			return err
		}
		logger.Info("initialized default admin account from environment", "username", cfg.AdminUser)
	}

	// Bootstrap 3x-ui config & public_base_url from env if not configured in DB yet.
	settings, err := st.GetSiteSettings(ctx)
	if err != nil {
		return err
	}
	changed := false
	if settings.XUI.BaseURL == "" && cfg.XUIBaseURL != "" {
		settings.XUI = model.XUIConfig{
			BaseURL:            cfg.XUIBaseURL,
			AuthMode:           cfg.XUIAuthMode,
			APIToken:           cfg.XUIAPIToken,
			Username:           cfg.XUIUsername,
			Password:           cfg.XUIPassword,
			InsecureSkipVerify: cfg.XUIInsecureSkipVerify,
			APIVersion:         cfg.XUIAPIVersion,
		}
		changed = true
		logger.Info("initialized 3x-ui connection settings from environment", "base_url", cfg.XUIBaseURL)
	}
	if settings.PublicBaseURL == "" && cfg.PublicBaseURL != "" {
		settings.PublicBaseURL = cfg.PublicBaseURL
		changed = true
	}
	if cfg.ProbeIntervalSet {
		envSec := int(cfg.ProbeInterval.Seconds())
		if envSec >= 10 && settings.ProbeIntervalSeconds == 120 && envSec != 120 {
			settings.ProbeIntervalSeconds = envSec
			changed = true
		}
	}
	if cfg.TrafficSampleIntervalSet {
		envSec := int(cfg.TrafficSampleInterval.Seconds())
		if envSec >= 30 && settings.TrafficSampleIntervalSeconds == 300 && envSec != 300 {
			settings.TrafficSampleIntervalSeconds = envSec
			changed = true
		}
	}
	if changed {
		if err := st.SaveSiteSettings(ctx, settings); err != nil {
			return err
		}
	}
	return nil
}
