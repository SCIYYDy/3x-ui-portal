package model

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"
)

const (
	RoleAdmin  = "admin"
	RoleMember = "member"

	UserStatusActive          = "active"
	UserStatusDisabled        = "disabled"
	UserStatusExpired         = "expired"
	UserStatusTrafficExceeded = "traffic_exceeded"

	ResetCycleMonthly  = "monthly"
	ResetCycleEvery30d = "every_30d"
	ResetCycleNone     = "none"

	InviteStatusActive  = "active"
	InviteStatusRevoked = "revoked"

	StorageModeLocal    = "local"
	StorageModeExternal = "external"

	XUIAuthBearer  = "bearer"
	XUIAuthSession = "session"

	XUIAPIVersionAuto = "auto"
	XUIAPIVersionV3   = "v3"
	XUIAPIVersionV2   = "v2"

	HWIDModeOff    = "off"
	HWIDModeTrack  = "track"
	HWIDModeStrict = "strict"

	DeviceUnbindActorMember = "member"
	DeviceUnbindActorAdmin  = "admin"

	DefaultTrafficRateX10 = 10
	MinTrafficRateX10     = 10
	MaxTrafficRateX10     = 200

	ClashRulesetModeManaged = "managed"
	ClashRulesetModeManual  = "manual"

	ClashRulesetSourceURL      = "url"
	ClashRulesetSourceUploaded = "uploaded"

	ClashSelectGroupName   = "🚀 节点选择"
	ClashFallbackGroupName = "🐟 漏网之鱼"

	DefaultClashProfileName    = "portal-clash"
	DefaultClashAutoGroupName  = "auto"
	DefaultClashAutoURL        = "https://www.gstatic.com/generate_204"
	DefaultClashAutoInterval   = 300
	DefaultClashAutoTolerance  = 80
	DefaultClashAutoTimeout    = 2000
	DefaultClashGRPCUserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
	DefaultClashRulesetSyncHrs = 24
)

var ErrInvalidTrafficRate = errors.New("流量倍率必须在 1.0 至 20.0 之间，且最多保留 1 位小数")

// ParseTrafficRateX10 validates that rate is within [1.0, 20.0] with at most 1 decimal place,
// returning its fixed-point integer representation (10..200).
func ParseTrafficRateX10(rate float64) (int, error) {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 1.0 || rate > 20.0 {
		return 0, ErrInvalidTrafficRate
	}
	scaled := rate * 10
	rounded := math.Round(scaled)
	if math.Abs(scaled-rounded) > 1e-9 {
		return 0, ErrInvalidTrafficRate
	}
	rateX10 := int(rounded)
	if rateX10 < MinTrafficRateX10 || rateX10 > MaxTrafficRateX10 {
		return 0, ErrInvalidTrafficRate
	}
	return rateX10, nil
}

// SaturatingAddInt64 adds two non-negative int64 values without overflowing math.MaxInt64.
func SaturatingAddInt64(a, b int64) int64 {
	if a < 0 {
		a = 0
	}
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// ScaleTrafficBytes multiplies a raw byte delta by rateX10/10 with half-up rounding
// without intermediate int64 overflow, saturating at math.MaxInt64.
func ScaleTrafficBytes(delta int64, rateX10 int) int64 {
	if delta <= 0 {
		return 0
	}
	if rateX10 < MinTrafficRateX10 {
		rateX10 = DefaultTrafficRateX10
	}
	if rateX10 > MaxTrafficRateX10 {
		rateX10 = MaxTrafficRateX10
	}
	r := int64(rateX10)
	q := delta / 10
	rem := delta % 10
	if q > math.MaxInt64/r {
		return math.MaxInt64
	}
	base := q * r
	extra := (rem*r + 5) / 10
	if base > math.MaxInt64-extra {
		return math.MaxInt64
	}
	return base + extra
}

// IsValidUserStatus reports whether status is one of the known user lifecycle states.
func IsValidUserStatus(status string) bool {
	switch status {
	case UserStatusActive, UserStatusDisabled, UserStatusExpired, UserStatusTrafficExceeded:
		return true
	default:
		return false
	}
}

// IsValidResetCycle reports whether cycle is a supported traffic reset cycle.
func IsValidResetCycle(cycle string) bool {
	switch cycle {
	case ResetCycleMonthly, ResetCycleEvery30d, ResetCycleNone:
		return true
	default:
		return false
	}
}

// TrafficRateFromX10 converts a fixed-point x10 integer (10..200) to float64 (1.0..20.0).
func TrafficRateFromX10(rateX10 int) float64 {
	if rateX10 < MinTrafficRateX10 {
		rateX10 = DefaultTrafficRateX10
	}
	if rateX10 > MaxTrafficRateX10 {
		rateX10 = MaxTrafficRateX10
	}
	return float64(rateX10) / 10.0
}

type XUIConfig struct {
	BaseURL            string `json:"base_url"`
	AuthMode           string `json:"auth_mode"`            // "bearer" | "session"
	APIToken           string `json:"api_token,omitempty"`  // v3.x Bearer Token
	Username           string `json:"username,omitempty"`   // session username
	Password           string `json:"password,omitempty"`   // session password
	InsecureSkipVerify bool   `json:"insecure_skip_verify"` // skip TLS verify for self-signed panel certs
	APIVersion         string `json:"api_version"`          // "auto" | "v3" | "v2"
}

var clashRulesetNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// IsValidClashRulesetName reports whether name conforms to ^[a-z0-9][a-z0-9_-]{0,31}$
// (safe against path traversal such as ".." or "/").
func IsValidClashRulesetName(name string) bool {
	return clashRulesetNameRe.MatchString(name)
}

// IsValidClashRulesetBehavior reports whether behavior is a supported Mihomo rule-provider behavior.
func IsValidClashRulesetBehavior(behavior string) bool {
	switch strings.ToLower(strings.TrimSpace(behavior)) {
	case "domain", "ipcidr", "classical":
		return true
	default:
		return false
	}
}

// DefaultClashRulesetTarget returns the default Clash routing target for a ruleset name.
func DefaultClashRulesetTarget(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "proxy":
		return ClashSelectGroupName
	default:
		return "DIRECT"
	}
}

// DefaultClashRulesetBehavior returns the default rule-provider behavior for a ruleset name.
func DefaultClashRulesetBehavior(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "cncidr", "lancidr":
		return "ipcidr"
	default:
		return "domain"
	}
}

// ClashRulesetConfig configures one self-hosted Clash rule-provider entry.
type ClashRulesetConfig struct {
	Name        string `json:"name"`         // ^[a-z0-9][a-z0-9_-]{0,31}$
	Behavior    string `json:"behavior"`     // "domain" | "ipcidr" | "classical"
	Target      string `json:"target"`       // target proxy-group or built-in action (e.g. "DIRECT", "🚀 节点选择")
	UpstreamURL string `json:"upstream_url"` // remote upstream URL when source == "url"
	Source      string `json:"source"`       // "url" | "uploaded"
	Enabled     bool   `json:"enabled"`      // true by default; legacy JSON omitting "enabled" defaults to true
}

// UnmarshalJSON ensures legacy persisted JSON objects that omit "enabled" default Enabled to true,
// while explicit `"enabled": false` is preserved.
func (c *ClashRulesetConfig) UnmarshalJSON(data []byte) error {
	type alias ClashRulesetConfig
	aux := struct {
		*alias
		Enabled *bool `json:"enabled"`
	}{
		alias: (*alias)(c),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.Enabled == nil {
		c.Enabled = true
	} else {
		c.Enabled = *aux.Enabled
	}
	return nil
}

// DefaultClashRulesets returns the canonical 5 Loyalsoldier/clash-rules entries.
func DefaultClashRulesets() []ClashRulesetConfig {
	return []ClashRulesetConfig{
		{
			Name:        "private",
			Behavior:    "domain",
			Target:      "DIRECT",
			UpstreamURL: "https://github.com/Loyalsoldier/clash-rules/releases/latest/download/private.txt",
			Source:      ClashRulesetSourceURL,
			Enabled:     true,
		},
		{
			Name:        "direct",
			Behavior:    "domain",
			Target:      "DIRECT",
			UpstreamURL: "https://github.com/Loyalsoldier/clash-rules/releases/latest/download/direct.txt",
			Source:      ClashRulesetSourceURL,
			Enabled:     true,
		},
		{
			Name:        "proxy",
			Behavior:    "domain",
			Target:      ClashSelectGroupName,
			UpstreamURL: "https://github.com/Loyalsoldier/clash-rules/releases/latest/download/proxy.txt",
			Source:      ClashRulesetSourceURL,
			Enabled:     true,
		},
		{
			Name:        "cncidr",
			Behavior:    "ipcidr",
			Target:      "DIRECT",
			UpstreamURL: "https://github.com/Loyalsoldier/clash-rules/releases/latest/download/cncidr.txt",
			Source:      ClashRulesetSourceURL,
			Enabled:     true,
		},
		{
			Name:        "lancidr",
			Behavior:    "ipcidr",
			Target:      "DIRECT",
			UpstreamURL: "https://github.com/Loyalsoldier/clash-rules/releases/latest/download/lancidr.txt",
			Source:      ClashRulesetSourceURL,
			Enabled:     true,
		},
	}
}

type SiteLogoMeta struct {
	FileName    string `json:"file_name"`
	ContentType string `json:"content_type"`
	Version     string `json:"version"`
}

type SiteSettings struct {
	SiteName                     string               `json:"site_name"`
	SiteLogoURL                  string               `json:"site_logo_url"`
	Announcement                 string               `json:"announcement"`
	PublicBaseURL                string               `json:"public_base_url"`
	SubTitle                     string               `json:"sub_title"`
	SubUpdateInterval            int                  `json:"sub_update_interval"` // hours
	DefaultPublicHost            string               `json:"default_public_host"`
	ClashRulesTemplate           string               `json:"clash_rules_template"`
	ClashProfileName             string               `json:"clash_profile_name"`
	ClashAutoGroupName           string               `json:"clash_auto_group_name"`
	ClashAutoURL                 string               `json:"clash_auto_url"`
	ClashAutoInterval            int                  `json:"clash_auto_interval"`
	ClashAutoTolerance           int                  `json:"clash_auto_tolerance"`
	ClashAutoTimeout             int                  `json:"clash_auto_timeout"`
	ClashAutoLazy                bool                 `json:"clash_auto_lazy"`
	ClashWSEarlyData             bool                 `json:"clash_ws_early_data"`
	ClashGRPCUserAgent           string               `json:"clash_grpc_user_agent"`
	ClashRulesetMode             string               `json:"clash_ruleset_mode"`       // "managed" | "manual"
	ClashRulesetSyncHours        int                  `json:"clash_ruleset_sync_hours"` // 0 = manual only, default 24
	ClashRulesets                []ClashRulesetConfig `json:"clash_rulesets"`
	HWIDEnforceMode              string               `json:"hwid_enforce_mode"`               // "off" | "track" | "strict"
	SelfUnbindWeeklyLimit        int                  `json:"self_unbind_weekly_limit"`        // 0 = disabled, default 2
	ProbeIntervalSeconds         int                  `json:"probe_interval_seconds"`          // default 120, min 10
	TrafficSampleIntervalSeconds int                  `json:"traffic_sample_interval_seconds"` // default 300, min 30
	TrafficNICFactor             float64              `json:"traffic_nic_factor"`              // default 2.0, range 1.0..4.0
	TrafficAlertRatioPercent     int                  `json:"traffic_alert_ratio_percent"`     // default 30, range 1..100
	TrafficAlertMinMB            int                  `json:"traffic_alert_min_mb"`            // default 1024, min 0
	XUI                          XUIConfig            `json:"xui"`
}

// PlanInboundBinding maps a 3x-ui inbound into a plan with optional public endpoint overrides
// (e.g. Cloudflare preferred host or Nginx reverse proxy on port 443).
type PlanInboundBinding struct {
	GRPCAuthority   string `json:"grpc_authority,omitempty"`
	InboundID       int    `json:"inbound_id"`
	Remark          string `json:"remark"`
	PublicHost      string `json:"public_host"`
	PublicPort      int    `json:"public_port"`
	SNI             string `json:"sni"`
	WSHost          string `json:"ws_host"`
	WSPath          string `json:"ws_path"`
	Flow            string `json:"flow"`
	TLSOverride     string `json:"tls_override"` // "" (inherit), "tls", "none"
	GRPCUserAgent   string `json:"grpc_user_agent"`
	GRPCServiceName string `json:"grpc_service_name"`
}

type Plan struct {
	ID              int64                `json:"id"`
	Name            string               `json:"name"`
	Description     string               `json:"description"`
	TrafficLimitGB  float64              `json:"traffic_limit_gb"`       // 0 = unlimited
	TrafficRate     float64              `json:"traffic_rate,omitempty"` // 1.0..20.0 (1 decimal place), default 1.0
	ValidDays       int                  `json:"valid_days"`             // 0 = permanent
	DeviceLimit     int                  `json:"device_limit"`           // 0 = unlimited; synced to 3x-ui limitIp
	ResetCycle      string               `json:"reset_cycle"`            // monthly | every_30d | none
	NodeIDs         []int                `json:"node_ids"`               // optional catalog inbound IDs; empty = legacy bindings mode
	InboundBindings []PlanInboundBinding `json:"inbound_bindings"`
	CreatedAt       time.Time            `json:"created_at"`
	UpdatedAt       time.Time            `json:"updated_at"`
}

func (p Plan) TrafficLimitBytes() int64 {
	if p.TrafficLimitGB <= 0 || math.IsNaN(p.TrafficLimitGB) || math.IsInf(p.TrafficLimitGB, 0) {
		return 0
	}
	const bytesPerGiB = float64(1024 * 1024 * 1024)
	bytes := p.TrafficLimitGB * bytesPerGiB
	if bytes >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(bytes)
}

func (p Plan) TrafficRateX10() int {
	if p.TrafficRate == 0 {
		return DefaultTrafficRateX10
	}
	if x10, err := ParseTrafficRateX10(p.TrafficRate); err == nil {
		return x10
	}
	return DefaultTrafficRateX10
}

// UserDevice records a hardware device bound to a user via the X-HWID subscription header.
type UserDevice struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	HWID        string    `json:"hwid"`
	DeviceModel string    `json:"device_model"`
	DeviceOS    string    `json:"device_os"`
	OSVersion   string    `json:"os_version"`
	AppVersion  string    `json:"app_version"`
	UserAgent   string    `json:"user_agent"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
	LastIP      string    `json:"last_ip"`
}

// DeviceUnbindLog records device unbind operations for member weekly quota checks and admin audits.
type DeviceUnbindLog struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	HWID        string    `json:"hwid"`
	DeviceModel string    `json:"device_model"`
	Actor       string    `json:"actor"` // "member" | "admin"
	CreatedAt   time.Time `json:"created_at"`
}

// DeviceRecord is retained for backwards-compatible JSON deserialization of legacy users.devices_json.
type DeviceRecord struct {
	HWID       string    `json:"hwid"`
	Name       string    `json:"name"`
	Platform   string    `json:"platform"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

type User struct {
	ID                int64          `json:"id"`
	Username          string         `json:"username"`
	PasswordHash      string         `json:"-"`
	Role              string         `json:"role"`
	Status            string         `json:"status"`
	PlanID            *int64         `json:"plan_id"`
	PlanName          string         `json:"plan_name,omitempty"`
	SubToken          string         `json:"sub_token"`
	ClientUUID        string         `json:"client_uuid"`
	XUIEmail          string         `json:"xui_email"`
	TrafficLimitBytes   int64          `json:"traffic_limit_bytes"`
	TrafficUsedBytes    int64          `json:"traffic_used_bytes"`
	TrafficUpBytes      int64          `json:"traffic_up_bytes"`
	TrafficDownBytes    int64          `json:"traffic_down_bytes"`
	RawTrafficUpBytes   int64          `json:"raw_traffic_up_bytes"`
	RawTrafficDownBytes int64          `json:"raw_traffic_down_bytes"`
	DeviceLimit       int            `json:"device_limit"`
	DeviceCount       int            `json:"device_count"`
	Devices           []DeviceRecord `json:"devices,omitempty"`
	ExpiresAt         *time.Time     `json:"expires_at"`
	NextResetAt       *time.Time     `json:"next_reset_at"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

type InviteCode struct {
	ID        int64      `json:"id"`
	Code      string     `json:"code"`
	PlanID    int64      `json:"plan_id"`
	PlanName  string     `json:"plan_name,omitempty"`
	ExpiresAt *time.Time `json:"expires_at"`
	MaxUses   int        `json:"max_uses"` // 0 = unlimited
	UsedCount int        `json:"used_count"`
	Status    string     `json:"status"` // active | revoked
	Note      string     `json:"note"`
	CreatedAt time.Time  `json:"created_at"`
}

type InviteUsage struct {
	ID       int64     `json:"id"`
	InviteID int64     `json:"invite_id"`
	UserID   int64     `json:"user_id"`
	Username string    `json:"username"`
	UsedAt   time.Time `json:"used_at"`
	ClientIP string    `json:"client_ip"`
}

type Tutorial struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Platform  string    `json:"platform"` // windows | macos | ios | android | general
	Content   string    `json:"content"`
	SortOrder int       `json:"sort_order"`
	Published bool      `json:"published"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type DownloadItem struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Platform    string    `json:"platform"` // windows | macos | ios | android | other
	Version     string    `json:"version"`
	Description string    `json:"description"`
	StorageMode string    `json:"storage_mode"` // local | external
	ExternalURL string    `json:"external_url"`
	FileName    string    `json:"file_name"`
	StoredName  string    `json:"-"`
	FileSize    int64     `json:"file_size"`
	SHA256      string    `json:"sha256"`
	SortOrder   int       `json:"sort_order"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ComputeNextReset calculates the next traffic reset time based on resetCycle.
func ComputeNextReset(from time.Time, resetCycle string) *time.Time {
	switch resetCycle {
	case ResetCycleMonthly:
		// First day of next month at 00:00:00 UTC
		y, m, _ := from.UTC().Date()
		next := time.Date(y, m+1, 1, 0, 0, 0, 0, time.UTC)
		return &next
	case ResetCycleEvery30d:
		next := from.UTC().Add(30 * 24 * time.Hour)
		return &next
	default:
		return nil
	}
}
