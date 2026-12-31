package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	ListenAddr       string
	DataDir          string
	DBPath           string
	DownloadsDir     string
	RulesetsDir      string
	JWTSecret        string
	SessionTTL       time.Duration
	AdminUser        string
	AdminPass        string
	SyncInterval     time.Duration
	ProbeInterval            time.Duration
	ProbeIntervalSet         bool
	TrafficSampleInterval    time.Duration
	TrafficSampleIntervalSet bool
	AccessLogPath            string
	ConntrackMode            string
	HoneypotStatusPath       string
	PublicBaseURL            string
	CookieSecure     bool
	TrustProxy       bool

	// Optional initial 3x-ui bootstrap configuration from env.
	XUIBaseURL            string
	XUIAuthMode           string
	XUIAPIToken           string
	XUIUsername           string
	XUIPassword           string
	XUIInsecureSkipVerify bool
	XUIAPIVersion         string
}

func Load() Config {
	dataDir := getEnv("PORTAL_DATA_DIR", "./data")
	dbPath := getEnv("PORTAL_DB_PATH", filepath.Join(dataDir, "portal.db"))
	downloadsDir := getEnv("PORTAL_DOWNLOADS_DIR", filepath.Join(dataDir, "downloads"))
	rulesetsDir := getEnv("PORTAL_RULESETS_DIR", filepath.Join(dataDir, "rulesets"))
	honeypotStatusPath := getEnv("PORTAL_HONEYPOT_STATUS_PATH", filepath.Join(dataDir, "honeypot-status.json"))

	syncSec := getEnvInt("PORTAL_SYNC_INTERVAL", 60)
	if syncSec < 5 {
		syncSec = 5
	}

	probeEnvRaw := strings.TrimSpace(os.Getenv("PORTAL_PROBE_INTERVAL"))
	probeSec := getEnvInt("PORTAL_PROBE_INTERVAL", 120)
	if probeSec < 10 {
		probeSec = 10
	}

	trafficEnvRaw := strings.TrimSpace(os.Getenv("PORTAL_TRAFFIC_SAMPLE_INTERVAL"))
	trafficSec := getEnvInt("PORTAL_TRAFFIC_SAMPLE_INTERVAL", 300)
	if trafficSec < 30 {
		trafficSec = 30
	}

	conntrackMode := strings.ToLower(getEnv("PORTAL_CONNTRACK_MODE", "auto"))
	if conntrackMode != "off" {
		conntrackMode = "auto"
	}

	sessionTTLHours := getEnvInt("PORTAL_SESSION_TTL_HOURS", 6)
	if sessionTTLHours < 1 {
		sessionTTLHours = 1
	}
	if sessionTTLHours > 720 {
		sessionTTLHours = 720
	}

	return Config{
		ListenAddr:            getEnv("PORTAL_LISTEN", ":8080"),
		DataDir:               dataDir,
		DBPath:                dbPath,
		DownloadsDir:          downloadsDir,
		RulesetsDir:           rulesetsDir,
		JWTSecret:             os.Getenv("PORTAL_JWT_SECRET"),
		SessionTTL:            time.Duration(sessionTTLHours) * time.Hour,
		AdminUser:             strings.TrimSpace(os.Getenv("PORTAL_ADMIN_USER")),
		AdminPass:             os.Getenv("PORTAL_ADMIN_PASS"),
		SyncInterval:          time.Duration(syncSec) * time.Second,
		ProbeInterval:            time.Duration(probeSec) * time.Second,
		ProbeIntervalSet:         probeEnvRaw != "",
		TrafficSampleInterval:    time.Duration(trafficSec) * time.Second,
		TrafficSampleIntervalSet: trafficEnvRaw != "",
		AccessLogPath:            strings.TrimSpace(os.Getenv("PORTAL_ACCESS_LOG_PATH")),
		ConntrackMode:            conntrackMode,
		HoneypotStatusPath:       honeypotStatusPath,
		PublicBaseURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("PORTAL_PUBLIC_BASE_URL")), "/"),
		CookieSecure:          getEnvBool("PORTAL_COOKIE_SECURE", false),
		TrustProxy:            getEnvBool("PORTAL_TRUST_PROXY", true),
		XUIBaseURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("PORTAL_XUI_BASE_URL")), "/"),
		XUIAuthMode:           getEnv("PORTAL_XUI_AUTH_MODE", "session"),
		XUIAPIToken:           os.Getenv("PORTAL_XUI_API_TOKEN"),
		XUIUsername:           os.Getenv("PORTAL_XUI_USERNAME"),
		XUIPassword:           os.Getenv("PORTAL_XUI_PASSWORD"),
		XUIInsecureSkipVerify: getEnvBool("PORTAL_XUI_INSECURE", false),
		XUIAPIVersion:         getEnv("PORTAL_XUI_API_VERSION", "auto"),
	}
}

func getEnv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getEnvBool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return def
}
