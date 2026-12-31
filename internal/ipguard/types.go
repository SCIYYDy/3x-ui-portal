package ipguard

import (
	"errors"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

const (
	TableName             = "portal_ip_guard"
	TableFamily           = "inet"
	ChainName             = "input"
	SetNameV4             = "blocked_v4"
	SetNameV6             = "blocked_v6"
	WindowDuration        = 5 * time.Minute
	WindowSeconds         = 300
	MinDistinctPorts      = 10
	ConsecutiveWindows    = 2
	AutoBanDuration       = time.Hour
	AnomalyRetention      = 7 * 24 * time.Hour
	AnomalyRetentionDays  = 7
	MaxReasonRunes        = 500
	DefaultHistoryPage    = 100
	DefaultAnomalyPage    = 200
	MaxPageLimit          = 500

	Duration1H        = "1h"
	Duration24H       = "24h"
	Duration7D        = "7d"
	DurationPermanent = "permanent"

	KernelVerifyVerified    = "verified"
	KernelVerifyUnverified  = "unverified"
	KernelVerifyMismatch    = "mismatch"
	KernelVerifyResidual    = "residual"
	KernelVerifyUnavailable = "unavailable"
)

var (
	ErrInvalidIP       = errors.New("IP 地址格式无效，仅支持单个 IPv4 或 IPv6 地址")
	ErrProtectedIP     = errors.New("禁止封禁回环、链路本地、未指定或组播地址")
	ErrInvalidDuration = errors.New("封禁时长无效，仅支持 1h、24h、7d、permanent")
	ErrEmptyReason     = errors.New("封禁理由不能为空")
	ErrReasonTooLong   = errors.New("封禁理由过长（最多 500 个字符）")
	ErrUnavailable     = errors.New("本机 IP 防护当前不可用")
	ErrConfigConflict  = errors.New("目标业务端口与受保护入口冲突，已禁止写入防火墙规则")
	ErrNotFound        = errors.New("封禁记录不存在")
	ErrBanNotActive    = errors.New("该封禁记录已失效或已解封")
	ErrKernelSync      = errors.New("同步 nftables 专表失败")
)

// ParseBanDuration validates durationKey and returns its duration and whether it is permanent.
func ParseBanDuration(key string) (time.Duration, bool, error) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case Duration1H:
		return time.Hour, false, nil
	case Duration24H:
		return 24 * time.Hour, false, nil
	case Duration7D:
		return 7 * 24 * time.Hour, false, nil
	case DurationPermanent:
		return 0, true, nil
	default:
		return 0, false, ErrInvalidDuration
	}
}

// ValidateReason trims and validates a non-empty manual ban reason.
func ValidateReason(raw string) (string, error) {
	reason := strings.TrimSpace(raw)
	if reason == "" {
		return "", ErrEmptyReason
	}
	if utf8.RuneCountInString(reason) > MaxReasonRunes {
		return "", ErrReasonTooLong
	}
	return reason, nil
}

// NormalizeExternalIP strictly parses a single IPv4 or IPv6 address (no CIDR/port/whitespace)
// and rejects loopback, unspecified, link-local, multicast, or IPv4 broadcast addresses.
func NormalizeExternalIP(raw string) (netip.Addr, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "/ \t\r\n") {
		return netip.Addr{}, ErrInvalidIP
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, ErrInvalidIP
	}
	addr = addr.Unmap()
	if addr.Zone() != "" {
		return netip.Addr{}, ErrInvalidIP
	}
	if isForbiddenIP(addr) {
		return netip.Addr{}, ErrProtectedIP
	}
	return addr, nil
}

func isForbiddenIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		if b[0] == 0 || (b[0] == 255 && b[1] == 255 && b[2] == 255 && b[3] == 255) {
			return true
		}
	}
	return false
}

// DesiredBan represents an active ban that should be present in the kernel nftables table.
type DesiredBan struct {
	IP        netip.Addr
	ExpiresAt *time.Time // nil = permanent
}

// KernelState describes the full verified structure of table inet portal_ip_guard in the kernel.
type KernelState struct {
	TablePresent          bool
	ChainValid            bool
	V4SetPresent          bool
	V6SetPresent          bool
	LoopbackAcceptPresent bool
	EstablishedAccept     bool
	V4RulePorts           []int
	V6RulePorts           []int
	UnexpectedDropRules   int
	TargetPorts           []int
	BlockedIPs            map[string]bool
}

// SummaryDTO holds the exact top-level counters for the Admin Overview card.
type SummaryDTO struct {
	TodaySuspiciousCount int `json:"today_suspicious_count"`
	ActiveBanCount       int `json:"active_ban_count"`
	TodayAutoBanCount    int `json:"today_auto_ban_count"`
	AnomalyCount         int `json:"anomaly_count"`
	HistoryBanCount      int `json:"history_ban_count"`
}

// ConfigDTO reports rule thresholds and auto-ban switch state.
type ConfigDTO struct {
	AutoBanEnabled         bool       `json:"auto_ban_enabled"`
	AutoBanEnabledAt       *time.Time `json:"auto_ban_enabled_at,omitempty"`
	AutoBanEffective       bool       `json:"auto_ban_effective"`
	WindowSeconds          int        `json:"window_seconds"`
	MinDistinctPorts       int        `json:"min_distinct_ports"`
	ConsecutiveWindows     int        `json:"consecutive_windows"`
	AutoBanDurationSeconds int        `json:"auto_ban_duration_seconds"`
	AnomalyRetentionDays   int        `json:"anomaly_retention_days"`
}

// LogSourceStatusDTO reports passive rejected TCP firewall log readiness.
type LogSourceStatusDTO struct {
	Configured   bool       `json:"configured"`
	Available    bool       `json:"available"`
	Path         string     `json:"path,omitempty"`
	Error        string     `json:"error,omitempty"`
	LastScanAt   *time.Time `json:"last_scan_at,omitempty"`
	LastEventAt  *time.Time `json:"last_event_at,omitempty"`
	TotalParsed  int64      `json:"total_parsed"`
	TotalIgnored int64      `json:"total_ignored"`
}

// EnforcerStatusDTO reports dedicated nftables enforcement readiness and kernel verification state.
type EnforcerStatusDTO struct {
	Available          bool       `json:"available"`
	Backend            string     `json:"backend"`
	TableName          string     `json:"table_name"`
	TargetPorts        []int      `json:"target_ports"`
	ProtectedPorts     []int      `json:"protected_ports"`
	ConfigConflict     bool       `json:"config_conflict"`
	ConflictPorts      []int      `json:"conflict_ports,omitempty"`
	ConflictDetails    []string   `json:"conflict_details,omitempty"`
	Error              string     `json:"error,omitempty"`
	KernelTablePresent bool       `json:"kernel_table_present"`
	KernelActiveCount  int        `json:"kernel_active_count"`
	DBActiveCount      int        `json:"db_active_count"`
	InSync             bool       `json:"in_sync"`
	KernelVerifyState  string     `json:"kernel_verify_state"`
	ResidualTable      bool       `json:"residual_table,omitempty"`
	LastSyncAt         *time.Time `json:"last_sync_at,omitempty"`
	LastSyncError      string     `json:"last_sync_error,omitempty"`
	LastReadError      string     `json:"last_read_error,omitempty"`
}

// StatusDTO combines log source, listening-port discovery, enforcer, and active exclusion info.
type StatusDTO struct {
	LogSource               LogSourceStatusDTO `json:"log_source"`
	Enforcer                EnforcerStatusDTO  `json:"enforcer"`
	ListeningPortsAvailable bool               `json:"listening_ports_available"`
	ListeningPortsError     string             `json:"listening_ports_error,omitempty"`
	ExcludedPorts           []int              `json:"excluded_ports"`
}

// AnomalyDTO extends store.IPGuardAnomalyRow with live ban status for UI tables.
type AnomalyDTO struct {
	IP                string                     `json:"ip"`
	Status            string                     `json:"status"` // "banned" | "suspicious" | "observed"
	FirstSeenAt       time.Time                  `json:"first_seen_at"`
	LastSeenAt        time.Time                  `json:"last_seen_at"`
	HitCount          int64                      `json:"hit_count"`
	DistinctPortCount int                        `json:"distinct_port_count"`
	Suspicious        bool                       `json:"suspicious"`
	LastSuspiciousAt  *time.Time                 `json:"last_suspicious_at,omitempty"`
	TopPorts          []store.IPGuardAnomalyPort `json:"top_ports"`
	ActiveBanID       int64                      `json:"active_ban_id,omitempty"`
	ActiveBanSource   string                     `json:"active_ban_source,omitempty"`
	BanCount          int                        `json:"ban_count"`
}

// BanDTO extends store.IPGuardBanRow with live remaining seconds and verified kernel enforcement flag.
type BanDTO struct {
	ID                  int64      `json:"id"`
	IP                  string     `json:"ip"`
	Source              string     `json:"source"`
	Status              string     `json:"status"`
	DurationKey         string     `json:"duration_key"`
	Reason              string     `json:"reason"`
	CreatedBy           string     `json:"created_by"`
	CreatedAt           time.Time  `json:"created_at"`
	ExpiresAt           *time.Time `json:"expires_at"`
	EndedAt             *time.Time `json:"ended_at,omitempty"`
	UnbannedBy          string     `json:"unbanned_by,omitempty"`
	UnbannedAt          *time.Time `json:"unbanned_at,omitempty"`
	TriggerWindow1Start *time.Time `json:"trigger_window1_start,omitempty"`
	TriggerWindow1End   *time.Time `json:"trigger_window1_end,omitempty"`
	TriggerWindow1Ports int        `json:"trigger_window1_ports,omitempty"`
	TriggerWindow2Start *time.Time `json:"trigger_window2_start,omitempty"`
	TriggerWindow2End   *time.Time `json:"trigger_window2_end,omitempty"`
	TriggerWindow2Ports int        `json:"trigger_window2_ports,omitempty"`
	RemainingSeconds    *int64     `json:"remaining_seconds,omitempty"`
	KernelEnforced      bool       `json:"kernel_enforced"`
}

// OverviewResponse is returned by GET /api/admin/ip-guard/overview and POST /refresh.
// Bans always includes ALL active bans (no truncation) plus the first page of historical bans.
type OverviewResponse struct {
	Summary          SummaryDTO   `json:"summary"`
	Config           ConfigDTO    `json:"config"`
	Status           StatusDTO    `json:"status"`
	Anomalies        []AnomalyDTO `json:"anomalies"`
	Bans             []BanDTO     `json:"bans"`
	HasMoreHistory   bool         `json:"has_more_history"`
	HasMoreAnomalies bool         `json:"has_more_anomalies"`
	ServerTime       time.Time    `json:"server_time"`
}

// BanListPageResponse is returned by GET /api/admin/ip-guard/bans for accessing full ban history.
type BanListPageResponse struct {
	Items      []BanDTO  `json:"items"`
	Total      int       `json:"total"`
	HasMore    bool      `json:"has_more"`
	ServerTime time.Time `json:"server_time"`
}

// AnomalyListPageResponse is returned by GET /api/admin/ip-guard/anomalies for paging anomalies.
type AnomalyListPageResponse struct {
	Items      []AnomalyDTO `json:"items"`
	Total      int          `json:"total"`
	HasMore    bool         `json:"has_more"`
	ServerTime time.Time    `json:"server_time"`
}

// BanStatsDTO summarizes historical ban counts for a single IP.
type BanStatsDTO struct {
	TotalCount  int `json:"total_count"`
	AutoCount   int `json:"auto_count"`
	ManualCount int `json:"manual_count"`
}

// IPDetailResponse is returned by GET /api/admin/ip-guard/ips/{ip}.
type IPDetailResponse struct {
	IP               string                     `json:"ip"`
	Anomaly          *store.IPGuardAnomalyRow   `json:"anomaly"`
	Ports            []store.IPGuardAnomalyPort `json:"ports"`
	ActiveBan        *BanDTO                    `json:"active_ban"`
	BanHistory       []BanDTO                   `json:"ban_history"`
	BanStats         BanStatsDTO                `json:"ban_stats"`
	EvidenceCutoffAt *time.Time                 `json:"evidence_cutoff_at,omitempty"`
	ServerTime       time.Time                  `json:"server_time"`
}
