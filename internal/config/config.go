package config

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	ListenAddr               string
	DataDir                  string
	DBPath                   string
	DownloadsDir             string
	RulesetsDir              string
	JWTSecret                string
	SessionTTL               time.Duration
	AdminUser                string
	AdminPass                string
	SyncInterval             time.Duration
	ProbeInterval            time.Duration
	ProbeIntervalSet         bool
	TrafficSampleInterval    time.Duration
	TrafficSampleIntervalSet bool
	AccessLogPath            string
	ConntrackMode            string
	PublicBaseURL            string
	CookieSecure             bool
	TrustProxy               bool

	// Local IP Guard passive log & scoped nftables configuration.
	IPGuardLogPath               string
	IPGuardTargetPorts           []int
	IPGuardInvalidTargetPorts    []string
	IPGuardSSHPorts              []int
	IPGuardInvalidSSHPorts       []string
	IPGuardProtectedPorts        []int
	IPGuardInvalidProtectedPorts []string
	IPGuardScanInterval          time.Duration
	IPGuardNftBin                string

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

	ipGuardScanSec := getEnvInt("PORTAL_IP_GUARD_SCAN_INTERVAL", 30)
	if ipGuardScanSec < 5 {
		ipGuardScanSec = 5
	}
	targetPorts, invalidTargetPorts := parsePortList(os.Getenv("PORTAL_IP_GUARD_TARGET_PORTS"))
	sshPorts, invalidSSHPorts := parsePortList(os.Getenv("PORTAL_IP_GUARD_SSH_PORTS"))
	sshPorts = ensurePortIncluded(sshPorts, 22)
	protectedPorts, invalidProtectedPorts := parsePortList(os.Getenv("PORTAL_IP_GUARD_PROTECTED_PORTS"))

	return Config{
		ListenAddr:                getEnv("PORTAL_LISTEN", ":8080"),
		DataDir:                   dataDir,
		DBPath:                    dbPath,
		DownloadsDir:              downloadsDir,
		RulesetsDir:               rulesetsDir,
		JWTSecret:                 os.Getenv("PORTAL_JWT_SECRET"),
		SessionTTL:                time.Duration(sessionTTLHours) * time.Hour,
		AdminUser:                 strings.TrimSpace(os.Getenv("PORTAL_ADMIN_USER")),
		AdminPass:                 os.Getenv("PORTAL_ADMIN_PASS"),
		SyncInterval:              time.Duration(syncSec) * time.Second,
		ProbeInterval:             time.Duration(probeSec) * time.Second,
		ProbeIntervalSet:          probeEnvRaw != "",
		TrafficSampleInterval:     time.Duration(trafficSec) * time.Second,
		TrafficSampleIntervalSet:  trafficEnvRaw != "",
		AccessLogPath:             strings.TrimSpace(os.Getenv("PORTAL_ACCESS_LOG_PATH")),
		ConntrackMode:             conntrackMode,
		PublicBaseURL:             strings.TrimRight(strings.TrimSpace(os.Getenv("PORTAL_PUBLIC_BASE_URL")), "/"),
		CookieSecure:              getEnvBool("PORTAL_COOKIE_SECURE", false),
		TrustProxy:                getEnvBool("PORTAL_TRUST_PROXY", true),
		IPGuardLogPath:               strings.TrimSpace(os.Getenv("PORTAL_IP_GUARD_LOG_PATH")),
		IPGuardTargetPorts:           targetPorts,
		IPGuardInvalidTargetPorts:    invalidTargetPorts,
		IPGuardSSHPorts:              sshPorts,
		IPGuardInvalidSSHPorts:       invalidSSHPorts,
		IPGuardProtectedPorts:        protectedPorts,
		IPGuardInvalidProtectedPorts: invalidProtectedPorts,
		IPGuardScanInterval:          time.Duration(ipGuardScanSec) * time.Second,
		IPGuardNftBin:             getEnv("PORTAL_IP_GUARD_NFT_BIN", "nft"),
		XUIBaseURL:                strings.TrimRight(strings.TrimSpace(os.Getenv("PORTAL_XUI_BASE_URL")), "/"),
		XUIAuthMode:               getEnv("PORTAL_XUI_AUTH_MODE", "session"),
		XUIAPIToken:               os.Getenv("PORTAL_XUI_API_TOKEN"),
		XUIUsername:               os.Getenv("PORTAL_XUI_USERNAME"),
		XUIPassword:               os.Getenv("PORTAL_XUI_PASSWORD"),
		XUIInsecureSkipVerify:     getEnvBool("PORTAL_XUI_INSECURE", false),
		XUIAPIVersion:             getEnv("PORTAL_XUI_API_VERSION", "auto"),
	}
}

func parsePortList(raw string) ([]int, []string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	seen := make(map[int]struct{})
	var valid []int
	var invalid []string
	for _, part := range strings.Split(trimmed, ",") {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		p, err := strconv.Atoi(tok)
		if err != nil || p < 1 || p > 65535 {
			invalid = append(invalid, tok)
			continue
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			valid = append(valid, p)
		}
	}
	sort.Ints(valid)
	return valid, invalid
}

func ensurePortIncluded(ports []int, port int) []int {
	for _, p := range ports {
		if p == port {
			return ports
		}
	}
	out := append(append([]int(nil), ports...), port)
	sort.Ints(out)
	return out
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
