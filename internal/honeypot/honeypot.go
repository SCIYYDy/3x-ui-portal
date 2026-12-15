package honeypot

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	// MaxSnapshotBytes caps the read-only snapshot JSON size to 2 MiB.
	MaxSnapshotBytes = 2 * 1024 * 1024

	// ExpectedSchemaVersion is the supported honeypot snapshot schema version.
	ExpectedSchemaVersion = 1

	// MinStaleThreshold is the minimum age before a snapshot is marked stale.
	MinStaleThreshold = 20 * time.Minute

	DefaultLimit = 50
	MaxLimit     = 200

	ScriptRepoPath = "scripts/honeypot-nft.sh"
	ScriptURL      = "https://github.com/SCIYYDy/3x-ui-portal/blob/main/scripts/honeypot-nft.sh"
	ScriptRawURL   = "https://raw.githubusercontent.com/SCIYYDy/3x-ui-portal/main/scripts/honeypot-nft.sh"
)

type State string

const (
	StateNotConfigured State = "not_configured"
	StateActive        State = "active"
	StateStale         State = "stale"
	StateInvalid       State = "invalid"
)

type BaitPortStat struct {
	Port    int    `json:"port"`
	Proto   string `json:"proto"`
	Service string `json:"service"`
	Hits    int64  `json:"hits"`
	Bytes   int64  `json:"bytes"`
}

type BannedIP struct {
	IP               string `json:"ip"`
	Family           string `json:"family"`
	TimeoutSeconds   int64  `json:"timeout_seconds"`
	ExpiresInSeconds int64  `json:"expires_in_seconds"`
	Hits             int64  `json:"hits"`
	Bytes            int64  `json:"bytes"`
}

// Snapshot mirrors the v1 JSON schema atomically exported by scripts/honeypot-nft.sh.
type Snapshot struct {
	SchemaVersion         int            `json:"schema_version"`
	Enabled               bool           `json:"enabled"`
	GeneratedAt           string         `json:"generated_at"`
	HostHostname          string         `json:"host_hostname"`
	NFTTable              string         `json:"nft_table"`
	BanTimeoutSeconds     int64          `json:"ban_timeout_seconds"`
	MaxEntries            int            `json:"max_entries"`
	ExportIntervalSeconds int            `json:"export_interval_seconds"`
	BaitPorts             []BaitPortStat `json:"bait_ports"`
	WhitelistCount        int            `json:"whitelist_count"`
	CFWhitelistEnabled    bool           `json:"cf_whitelist_enabled"`
	ActiveBanCount        int            `json:"active_ban_count"`
	DroppedPacketsTotal   int64          `json:"dropped_packets_total"`
	DroppedBytesTotal     int64          `json:"dropped_bytes_total"`
	BannedIPs             []BannedIP     `json:"banned_ips"`
}

type SetupGuide struct {
	ScriptRepoPath     string `json:"script_repo_path"`
	ScriptURL          string `json:"script_url"`
	ScriptRawURL       string `json:"script_raw_url"`
	ExpectedStatusPath string `json:"expected_status_path"`
	QuickStartCommand  string `json:"quick_start_command"`
	LocalRunCommand    string `json:"local_run_command"`
	UnbanCommandPrefix string `json:"unban_command_prefix"`
	DockerMountHint    string `json:"docker_mount_hint"`
	SafetyNote         string `json:"safety_note"`
}

type StatusResponse struct {
	State                 State          `json:"state"`
	Message               string         `json:"message,omitempty"`
	Warning               string         `json:"warning,omitempty"`
	StatusPath            string         `json:"status_path"`
	GeneratedAt           string         `json:"generated_at,omitempty"`
	AgeSeconds            int64          `json:"age_seconds,omitempty"`
	StaleAfterSeconds     int64          `json:"stale_after_seconds,omitempty"`
	HostHostname          string         `json:"host_hostname,omitempty"`
	NFTTable              string         `json:"nft_table,omitempty"`
	BanTimeoutSeconds     int64          `json:"ban_timeout_seconds,omitempty"`
	MaxEntries            int            `json:"max_entries,omitempty"`
	ExportIntervalSeconds int            `json:"export_interval_seconds,omitempty"`
	BaitPorts             []BaitPortStat `json:"bait_ports"`
	WhitelistCount        int            `json:"whitelist_count"`
	CFWhitelistEnabled    bool           `json:"cf_whitelist_enabled"`
	ActiveBanCount        int            `json:"active_ban_count"`
	DroppedPacketsTotal   int64          `json:"dropped_packets_total"`
	DroppedBytesTotal     int64          `json:"dropped_bytes_total"`
	TotalMatchedIPs       int            `json:"total_matched_ips"`
	BannedIPs             []BannedIP     `json:"banned_ips"`
	SetupGuide            SetupGuide     `json:"setup_guide"`
}

func buildSetupGuide(statusPath string) SetupGuide {
	return SetupGuide{
		ScriptRepoPath:     ScriptRepoPath,
		ScriptURL:          ScriptURL,
		ScriptRawURL:       ScriptRawURL,
		ExpectedStatusPath: statusPath,
		QuickStartCommand:  "curl -fsSL " + ScriptRawURL + " -o /tmp/honeypot-nft.sh && sudo bash /tmp/honeypot-nft.sh setup",
		LocalRunCommand:    "sudo bash " + ScriptRepoPath + " setup",
		UnbanCommandPrefix: "sudo bash " + ScriptRepoPath + " unban ",
		DockerMountHint:    "脚本默认自动探测运行中的 3x-ui-portal 容器 /data 挂载源目录并写入 honeypot-status.json，标准部署无需修改 Compose 或重启容器；若使用自定义路径，请只读挂载快照目录并设置 PORTAL_HONEYPOT_STATUS_PATH。",
		SafetyNote:         "脚本执行前会自动检测真实 SSH 端口、3x-ui 面板端口与全部监听端口，强制跳过正在使用的 22/业务端口并自动白名单当前 SSH 客户端 IP，防止锁死；支持 --dry-run 预览与一键 uninstall 完整回滚。",
	}
}

// LoadStatus reads and validates the host-exported nftables honeypot JSON snapshot in strict read-only mode.
// It never executes external commands or writes to disk.
func LoadStatus(statusPath string, now time.Time, query string, limit int) StatusResponse {
	statusPath = strings.TrimSpace(statusPath)
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}

	base := StatusResponse{
		StatusPath: statusPath,
		BaitPorts:  []BaitPortStat{},
		BannedIPs:  []BannedIP{},
		SetupGuide: buildSetupGuide(statusPath),
	}

	if statusPath == "" {
		base.State = StateNotConfigured
		base.Message = "未配置蜜罐状态快照路径"
		return base
	}

	// Security check 1: reject symlinks and non-regular files via Lstat before opening.
	linfo, err := os.Lstat(statusPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			base.State = StateNotConfigured
			base.Message = "宿主机端口扫描蜜罐尚未启用（未检测到只读快照文件）"
			return base
		}
		base.State = StateInvalid
		base.Message = "无法读取蜜罐状态快照文件，请检查只读权限与挂载路径"
		return base
	}

	if linfo.Mode()&os.ModeSymlink != 0 {
		base.State = StateInvalid
		base.Message = "安全拒绝：蜜罐状态快照路径不允许为符号链接"
		return base
	}
	if !linfo.Mode().IsRegular() {
		base.State = StateInvalid
		base.Message = "安全拒绝：蜜罐状态快照路径必须为常规文件"
		return base
	}
	if linfo.Size() > MaxSnapshotBytes {
		base.State = StateInvalid
		base.Message = "蜜罐状态快照文件超过 2 MiB 安全上限，已拒绝加载"
		return base
	}

	f, err := os.Open(statusPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			base.State = StateNotConfigured
			base.Message = "宿主机端口扫描蜜罐尚未启用（未检测到只读快照文件）"
			return base
		}
		base.State = StateInvalid
		base.Message = "无法打开蜜罐状态快照文件，请确认文件权限为 0644"
		return base
	}
	defer f.Close()

	// Security check 2: verify opened descriptor matches lstat regular file (basic TOCTOU guard).
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		base.State = StateInvalid
		base.Message = "安全拒绝：蜜罐状态快照文件校验失败"
		return base
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxSnapshotBytes+1))
	if err != nil {
		base.State = StateInvalid
		base.Message = "读取蜜罐状态快照内容失败"
		return base
	}
	if len(raw) > MaxSnapshotBytes {
		base.State = StateInvalid
		base.Message = "蜜罐状态快照文件超过 2 MiB 安全上限，已拒绝加载"
		return base
	}

	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		base.State = StateInvalid
		base.Message = "蜜罐状态快照 JSON 格式损坏，请在宿主机重新执行 honeypot-nft.sh export"
		return base
	}

	if snap.SchemaVersion != ExpectedSchemaVersion {
		base.State = StateInvalid
		base.Message = "不支持的蜜罐快照 Schema 版本（仅支持 v1），请升级宿主机蜜罐脚本"
		return base
	}
	if !snap.Enabled {
		base.State = StateNotConfigured
		base.Message = "宿主机蜜罐快照标记为未启用"
		return base
	}
	if strings.TrimSpace(snap.NFTTable) == "" {
		base.State = StateInvalid
		base.Message = "蜜罐状态快照缺少有效的 nft_table 字段"
		return base
	}

	genAt, err := parseRFC3339(snap.GeneratedAt)
	if err != nil {
		base.State = StateInvalid
		base.Message = "蜜罐状态快照缺少有效的 generated_at 时间戳（需 RFC3339 UTC 格式）"
		return base
	}

	// Freshness check: stale if age > max(20m, 3 * export_interval_seconds)
	staleAfter := MinStaleThreshold
	if snap.ExportIntervalSeconds > 0 {
		if triple := time.Duration(snap.ExportIntervalSeconds) * 3 * time.Second; triple > staleAfter {
			staleAfter = triple
		}
	}
	age := now.Sub(genAt)
	if age < 0 {
		age = 0
	}

	state := StateActive
	warning := ""
	if age > staleAfter {
		state = StateStale
		warning = "蜜罐状态快照已超过预期更新周期，请检查宿主机 xui-honeypot-export.timer 或 cron 导出任务是否正常运行"
	}

	// Defensive normalization and sorting for bait ports
	baitPorts := make([]BaitPortStat, 0, len(snap.BaitPorts))
	for _, bp := range snap.BaitPorts {
		if bp.Port <= 0 || bp.Port > 65535 {
			continue
		}
		if bp.Proto == "" {
			bp.Proto = "tcp"
		}
		if bp.Hits < 0 {
			bp.Hits = 0
		}
		if bp.Bytes < 0 {
			bp.Bytes = 0
		}
		baitPorts = append(baitPorts, bp)
	}
	sort.Slice(baitPorts, func(i, j int) bool {
		if baitPorts[i].Hits != baitPorts[j].Hits {
			return baitPorts[i].Hits > baitPorts[j].Hits
		}
		return baitPorts[i].Port < baitPorts[j].Port
	})

	// Filter, sort, and limit banned IPs
	q := strings.ToLower(strings.TrimSpace(query))
	filtered := make([]BannedIP, 0, len(snap.BannedIPs))
	for _, item := range snap.BannedIPs {
		item.IP = strings.TrimSpace(item.IP)
		if item.IP == "" {
			continue
		}
		if item.Family == "" {
			if strings.Contains(item.IP, ":") {
				item.Family = "ipv6"
			} else {
				item.Family = "ipv4"
			}
		}
		if item.TimeoutSeconds < 0 {
			item.TimeoutSeconds = 0
		}
		if item.ExpiresInSeconds < 0 {
			item.ExpiresInSeconds = 0
		}
		if item.Hits < 0 {
			item.Hits = 0
		}
		if item.Bytes < 0 {
			item.Bytes = 0
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(item.IP), q) && !strings.Contains(strings.ToLower(item.Family), q) {
				continue
			}
		}
		filtered = append(filtered, item)
	}

	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Hits != filtered[j].Hits {
			return filtered[i].Hits > filtered[j].Hits
		}
		if filtered[i].ExpiresInSeconds != filtered[j].ExpiresInSeconds {
			return filtered[i].ExpiresInSeconds > filtered[j].ExpiresInSeconds
		}
		return filtered[i].IP < filtered[j].IP
	})

	totalMatched := len(filtered)
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}

	activeBanCount := snap.ActiveBanCount
	if activeBanCount < 0 {
		activeBanCount = 0
	}
	if activeBanCount == 0 && len(snap.BannedIPs) > 0 {
		activeBanCount = len(snap.BannedIPs)
	}

	base.State = state
	base.Warning = warning
	base.GeneratedAt = genAt.UTC().Format(time.RFC3339)
	base.AgeSeconds = int64(age.Seconds())
	base.StaleAfterSeconds = int64(staleAfter.Seconds())
	base.HostHostname = strings.TrimSpace(snap.HostHostname)
	base.NFTTable = strings.TrimSpace(snap.NFTTable)
	base.BanTimeoutSeconds = clampNonNeg64(snap.BanTimeoutSeconds)
	base.MaxEntries = clampNonNegInt(snap.MaxEntries)
	base.ExportIntervalSeconds = clampNonNegInt(snap.ExportIntervalSeconds)
	base.BaitPorts = baitPorts
	base.WhitelistCount = clampNonNegInt(snap.WhitelistCount)
	base.CFWhitelistEnabled = snap.CFWhitelistEnabled
	base.ActiveBanCount = activeBanCount
	base.DroppedPacketsTotal = clampNonNeg64(snap.DroppedPacketsTotal)
	base.DroppedBytesTotal = clampNonNeg64(snap.DroppedBytesTotal)
	base.TotalMatchedIPs = totalMatched
	base.BannedIPs = filtered

	return base
}

func parseRFC3339(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func clampNonNeg64(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func clampNonNegInt(v int) int {
	if v < 0 {
		return 0
	}
	return v
}
