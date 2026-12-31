package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
)

const (
	settingKeyIPGuardConfig    = "ip_guard.config"
	settingKeyIPGuardLogCursor = "ip_guard.log_cursor"

	IPGuardBanSourceAuto   = "auto"
	IPGuardBanSourceManual = "manual"

	IPGuardBanStatusActive     = "active"
	IPGuardBanStatusUnbanned   = "unbanned"
	IPGuardBanStatusExpired    = "expired"
	IPGuardBanStatusSuperseded = "superseded"
)

// IPGuardConfig persists user-toggled IP guard state in SQLite settings.
type IPGuardConfig struct {
	AutoBanEnabled   bool       `json:"auto_ban_enabled"`
	AutoBanEnabledAt *time.Time `json:"auto_ban_enabled_at,omitempty"`
}

// IPGuardLogCursor persists passive log tailer state across restarts & rotations.
type IPGuardLogCursor struct {
	Path         string     `json:"path"`
	Inode        uint64     `json:"inode"`
	Offset       int64      `json:"offset"`
	LastEventTS  *time.Time `json:"last_event_ts,omitempty"`
	RecentHashes []string   `json:"recent_hashes,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// IPGuardEventInput represents one validated rejected closed-port TCP log event.
type IPGuardEventInput struct {
	IP          string
	DstPort     int
	EventTime   time.Time
	WindowStart int64
}

// IPGuardAnomalyPort represents per-port hit counts and time range for an IP.
type IPGuardAnomalyPort struct {
	DstPort     int       `json:"dst_port"`
	HitCount    int64     `json:"hit_count"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

// IPGuardAnomalyRow summarizes a source IP's recent 7-day rejected closed-port activity.
type IPGuardAnomalyRow struct {
	IP                string               `json:"ip"`
	FirstSeenAt       time.Time            `json:"first_seen_at"`
	LastSeenAt        time.Time            `json:"last_seen_at"`
	HitCount          int64                `json:"hit_count"`
	DistinctPortCount int                  `json:"distinct_port_count"`
	Suspicious        bool                 `json:"suspicious"`
	LastSuspiciousAt  *time.Time           `json:"last_suspicious_at,omitempty"`
	TopPorts          []IPGuardAnomalyPort `json:"top_ports,omitempty"`
}

// IPGuardBanRow represents an active or historical ban record.
type IPGuardBanRow struct {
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
}

// IPGuardIPMeta tracks per-IP evidence cutoffs and auto-ban window watermarks.
type IPGuardIPMeta struct {
	IP                     string
	EvidenceCutoffAt       *time.Time
	LastAutoBanWindowStart int64
	UpdatedAt              time.Time
}

// IPGuardTouchedWindow reports an (IP, window_start) touched during a log batch.
type IPGuardTouchedWindow struct {
	IP          string
	WindowStart int64
	LatestEvent time.Time
}

// IPGuardIPDetailData aggregates anomaly, per-port counts, ban history, and meta for one IP.
type IPGuardIPDetailData struct {
	IP               string
	Anomaly          *IPGuardAnomalyRow
	Ports            []IPGuardAnomalyPort
	Bans             []IPGuardBanRow
	EvidenceCutoffAt *time.Time
}

func (s *Store) GetIPGuardConfig(ctx context.Context) (IPGuardConfig, error) {
	raw, ok, err := s.GetRawSetting(ctx, settingKeyIPGuardConfig)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return IPGuardConfig{AutoBanEnabled: false}, err
	}
	var cfg IPGuardConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return IPGuardConfig{AutoBanEnabled: false}, nil
	}
	return cfg, nil
}

func (s *Store) SaveIPGuardConfig(ctx context.Context, cfg IPGuardConfig) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeyIPGuardConfig, string(b))
}

func (s *Store) GetIPGuardLogCursor(ctx context.Context) (IPGuardLogCursor, bool, error) {
	raw, ok, err := s.GetRawSetting(ctx, settingKeyIPGuardLogCursor)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return IPGuardLogCursor{}, false, err
	}
	var cur IPGuardLogCursor
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return IPGuardLogCursor{}, false, nil
	}
	return cur, true, nil
}

func (s *Store) SaveIPGuardLogCursor(ctx context.Context, cur IPGuardLogCursor) error {
	b, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeyIPGuardLogCursor, string(b))
}

// RecordIPGuardEvents atomically records a batch of rejected closed-port TCP events
// into anomaly, per-port, and 5-minute deduplicated window tables.
func (s *Store) RecordIPGuardEvents(
	ctx context.Context,
	events []IPGuardEventInput,
	minDistinctPorts int,
	now time.Time,
) ([]IPGuardTouchedWindow, error) {
	if len(events) == 0 {
		return nil, nil
	}
	if minDistinctPorts <= 0 {
		minDistinctPorts = 10
	}
	nowUTC := now.UTC()
	nowStr := formatTime(nowUTC)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	type ipWindowKey struct {
		ip          string
		windowStart int64
	}
	touchedMap := make(map[ipWindowKey]time.Time)
	touchedIPs := make(map[string]struct{})

	for _, ev := range events {
		evTime := ev.EventTime.UTC()
		evStr := formatTime(evTime)

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ip_guard_anomalies (
				ip, first_seen_at, last_seen_at, hit_count, distinct_port_count, suspicious, last_suspicious_at, updated_at
			) VALUES (?, ?, ?, 1, 0, 0, NULL, ?)
			ON CONFLICT(ip) DO UPDATE SET
				first_seen_at = CASE WHEN excluded.first_seen_at < ip_guard_anomalies.first_seen_at THEN excluded.first_seen_at ELSE ip_guard_anomalies.first_seen_at END,
				last_seen_at = CASE WHEN excluded.last_seen_at > ip_guard_anomalies.last_seen_at THEN excluded.last_seen_at ELSE ip_guard_anomalies.last_seen_at END,
				hit_count = ip_guard_anomalies.hit_count + 1,
				updated_at = excluded.updated_at
		`, ev.IP, evStr, evStr, nowStr); err != nil {
			return nil, err
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ip_guard_anomaly_ports (
				ip, dst_port, hit_count, first_seen_at, last_seen_at
			) VALUES (?, ?, 1, ?, ?)
			ON CONFLICT(ip, dst_port) DO UPDATE SET
				hit_count = ip_guard_anomaly_ports.hit_count + 1,
				first_seen_at = CASE WHEN excluded.first_seen_at < ip_guard_anomaly_ports.first_seen_at THEN excluded.first_seen_at ELSE ip_guard_anomaly_ports.first_seen_at END,
				last_seen_at = CASE WHEN excluded.last_seen_at > ip_guard_anomaly_ports.last_seen_at THEN excluded.last_seen_at ELSE ip_guard_anomaly_ports.last_seen_at END
		`, ev.IP, ev.DstPort, evStr, evStr); err != nil {
			return nil, err
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ip_guard_window_ports (
				ip, window_start, dst_port, first_seen_at, last_seen_at, hit_count
			) VALUES (?, ?, ?, ?, ?, 1)
			ON CONFLICT(ip, window_start, dst_port) DO UPDATE SET
				first_seen_at = CASE WHEN excluded.first_seen_at < ip_guard_window_ports.first_seen_at THEN excluded.first_seen_at ELSE ip_guard_window_ports.first_seen_at END,
				last_seen_at = CASE WHEN excluded.last_seen_at > ip_guard_window_ports.last_seen_at THEN excluded.last_seen_at ELSE ip_guard_window_ports.last_seen_at END,
				hit_count = ip_guard_window_ports.hit_count + 1
		`, ev.IP, ev.WindowStart, ev.DstPort, evStr, evStr); err != nil {
			return nil, err
		}

		k := ipWindowKey{ip: ev.IP, windowStart: ev.WindowStart}
		if prev, ok := touchedMap[k]; !ok || evTime.After(prev) {
			touchedMap[k] = evTime
		}
		touchedIPs[ev.IP] = struct{}{}
	}

	// Recompute distinct port counts for touched IPs and mark suspicious when any touched window >= minDistinctPorts.
	for ip := range touchedIPs {
		var distinctCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM ip_guard_anomaly_ports WHERE ip = ?`, ip).Scan(&distinctCount); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE ip_guard_anomalies SET distinct_port_count = ?, updated_at = ? WHERE ip = ?
		`, distinctCount, nowStr, ip); err != nil {
			return nil, err
		}
	}

	touched := make([]IPGuardTouchedWindow, 0, len(touchedMap))
	for k, latestEv := range touchedMap {
		var winPorts int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM ip_guard_window_ports WHERE ip = ? AND window_start = ?
		`, k.ip, k.windowStart).Scan(&winPorts); err != nil {
			return nil, err
		}
		if winPorts >= minDistinctPorts {
			latestStr := formatTime(latestEv)
			if _, err := tx.ExecContext(ctx, `
				UPDATE ip_guard_anomalies
				SET suspicious = 1,
				    last_suspicious_at = CASE
				        WHEN last_suspicious_at IS NULL OR ? > last_suspicious_at THEN ?
				        ELSE last_suspicious_at
				    END,
				    updated_at = ?
				WHERE ip = ?
			`, latestStr, latestStr, nowStr, k.ip); err != nil {
				return nil, err
			}
		}
		touched = append(touched, IPGuardTouchedWindow{
			IP:          k.ip,
			WindowStart: k.windowStart,
			LatestEvent: latestEv,
		})
	}

	sort.Slice(touched, func(i, j int) bool {
		if touched[i].WindowStart != touched[j].WindowStart {
			return touched[i].WindowStart < touched[j].WindowStart
		}
		return touched[i].IP < touched[j].IP
	})

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return touched, nil
}

// CountIPGuardWindowPortsAfter counts distinct rejected ports for ip in windowStart
// whose last_seen_at is strictly after cutoff (when cutoff != nil).
func (s *Store) CountIPGuardWindowPortsAfter(
	ctx context.Context,
	ip string,
	windowStart int64,
	cutoff *time.Time,
) (int, time.Time, error) {
	var count int
	var maxSeen sql.NullString
	var err error
	if cutoff != nil && !cutoff.IsZero() {
		err = s.db.QueryRowContext(ctx, `
			SELECT COUNT(*), MAX(last_seen_at)
			FROM ip_guard_window_ports
			WHERE ip = ? AND window_start = ? AND last_seen_at > ?
		`, ip, windowStart, formatTime(*cutoff)).Scan(&count, &maxSeen)
	} else {
		err = s.db.QueryRowContext(ctx, `
			SELECT COUNT(*), MAX(last_seen_at)
			FROM ip_guard_window_ports
			WHERE ip = ? AND window_start = ?
		`, ip, windowStart).Scan(&count, &maxSeen)
	}
	if err != nil {
		return 0, time.Time{}, err
	}
	return count, parseTime(maxSeen.String), nil
}

// CountIPGuardTodaySuspiciousIPs counts distinct IPs that reached >= minDistinctPorts
// in any 5-minute window within [dayStartUnix, dayEndUnix).
func (s *Store) CountIPGuardTodaySuspiciousIPs(ctx context.Context, dayStartUnix, dayEndUnix int64, minDistinctPorts int) (int, error) {
	if minDistinctPorts <= 0 {
		minDistinctPorts = 10
	}
	var cnt int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (
			SELECT DISTINCT ip FROM (
				SELECT ip, window_start
				FROM ip_guard_window_ports
				WHERE window_start >= ? AND window_start < ?
				GROUP BY ip, window_start
				HAVING COUNT(*) >= ?
			)
		)
	`, dayStartUnix, dayEndUnix, minDistinctPorts).Scan(&cnt)
	return cnt, err
}

func (s *Store) GetIPGuardIPMeta(ctx context.Context, ip string) (IPGuardIPMeta, error) {
	var cutoff sql.NullString
	var lastWin int64
	var updatedRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT evidence_cutoff_at, last_auto_ban_window_start, updated_at
		FROM ip_guard_ip_meta WHERE ip = ?
	`, ip).Scan(&cutoff, &lastWin, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return IPGuardIPMeta{IP: ip}, nil
	}
	if err != nil {
		return IPGuardIPMeta{}, err
	}
	return IPGuardIPMeta{
		IP:                     ip,
		EvidenceCutoffAt:       parseNullTime(cutoff),
		LastAutoBanWindowStart: lastWin,
		UpdatedAt:              parseTime(updatedRaw),
	}, nil
}

func (s *Store) SetIPGuardLastAutoBanWindow(ctx context.Context, ip string, windowStart int64, now time.Time) error {
	nowStr := formatTime(now)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ip_guard_ip_meta (ip, evidence_cutoff_at, last_auto_ban_window_start, updated_at)
		VALUES (?, NULL, ?, ?)
		ON CONFLICT(ip) DO UPDATE SET
			last_auto_ban_window_start = CASE
				WHEN excluded.last_auto_ban_window_start > ip_guard_ip_meta.last_auto_ban_window_start
				THEN excluded.last_auto_ban_window_start
				ELSE ip_guard_ip_meta.last_auto_ban_window_start
			END,
			updated_at = excluded.updated_at
	`, ip, windowStart, nowStr)
	return err
}

// CreateIPGuardBan inserts a new active ban, optionally superseding any existing active ban for the same IP.
func (s *Store) CreateIPGuardBan(ctx context.Context, ban IPGuardBanRow, supersedeActive bool, lastAutoBanWinStart int64) (IPGuardBanRow, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IPGuardBanRow{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	nowStr := formatTime(ban.CreatedAt)
	if supersedeActive {
		if _, err := tx.ExecContext(ctx, `
			UPDATE ip_guard_bans
			SET status = ?, ended_at = ?
			WHERE ip = ? AND status = ?
		`, IPGuardBanStatusSuperseded, nowStr, ban.IP, IPGuardBanStatusActive); err != nil {
			return IPGuardBanRow{}, err
		}
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO ip_guard_bans (
			ip, source, status, duration_key, reason, created_by, created_at, expires_at, ended_at,
			unbanned_by, unbanned_at,
			trigger_window1_start, trigger_window1_end, trigger_window1_ports,
			trigger_window2_start, trigger_window2_end, trigger_window2_ports
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, '', NULL, ?, ?, ?, ?, ?, ?)
	`,
		ban.IP, ban.Source, IPGuardBanStatusActive, ban.DurationKey, ban.Reason, ban.CreatedBy, nowStr,
		formatTimePtr(ban.ExpiresAt),
		formatTimePtr(ban.TriggerWindow1Start), formatTimePtr(ban.TriggerWindow1End), ban.TriggerWindow1Ports,
		formatTimePtr(ban.TriggerWindow2Start), formatTimePtr(ban.TriggerWindow2End), ban.TriggerWindow2Ports,
	)
	if err != nil {
		return IPGuardBanRow{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return IPGuardBanRow{}, err
	}

	if lastAutoBanWinStart > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ip_guard_ip_meta (ip, evidence_cutoff_at, last_auto_ban_window_start, updated_at)
			VALUES (?, NULL, ?, ?)
			ON CONFLICT(ip) DO UPDATE SET
				last_auto_ban_window_start = CASE
					WHEN excluded.last_auto_ban_window_start > ip_guard_ip_meta.last_auto_ban_window_start
					THEN excluded.last_auto_ban_window_start
					ELSE ip_guard_ip_meta.last_auto_ban_window_start
				END,
				updated_at = excluded.updated_at
		`, ban.IP, lastAutoBanWinStart, nowStr); err != nil {
			return IPGuardBanRow{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return IPGuardBanRow{}, err
	}
	ban.ID = id
	ban.Status = IPGuardBanStatusActive
	return ban, nil
}

func scanIPGuardBan(scanner interface{ Scan(dest ...any) error }) (IPGuardBanRow, error) {
	var row IPGuardBanRow
	var createdRaw string
	var expiresRaw, endedRaw, unbannedRaw sql.NullString
	var w1s, w1e, w2s, w2e sql.NullString
	err := scanner.Scan(
		&row.ID, &row.IP, &row.Source, &row.Status, &row.DurationKey, &row.Reason,
		&row.CreatedBy, &createdRaw, &expiresRaw, &endedRaw,
		&row.UnbannedBy, &unbannedRaw,
		&w1s, &w1e, &row.TriggerWindow1Ports,
		&w2s, &w2e, &row.TriggerWindow2Ports,
	)
	if err != nil {
		return IPGuardBanRow{}, err
	}
	row.CreatedAt = parseTime(createdRaw)
	row.ExpiresAt = parseNullTime(expiresRaw)
	row.EndedAt = parseNullTime(endedRaw)
	row.UnbannedAt = parseNullTime(unbannedRaw)
	row.TriggerWindow1Start = parseNullTime(w1s)
	row.TriggerWindow1End = parseNullTime(w1e)
	row.TriggerWindow2Start = parseNullTime(w2s)
	row.TriggerWindow2End = parseNullTime(w2e)
	return row, nil
}

const ipGuardBanColumns = `
	id, ip, source, status, duration_key, reason, created_by, created_at, expires_at, ended_at,
	unbanned_by, unbanned_at,
	trigger_window1_start, trigger_window1_end, trigger_window1_ports,
	trigger_window2_start, trigger_window2_end, trigger_window2_ports
`

func (s *Store) GetIPGuardBanByID(ctx context.Context, id int64) (IPGuardBanRow, error) {
	row, err := scanIPGuardBan(s.db.QueryRowContext(ctx, `SELECT `+ipGuardBanColumns+` FROM ip_guard_bans WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return IPGuardBanRow{}, ErrNotFound
	}
	return row, err
}

func (s *Store) GetIPGuardActiveBanByIP(ctx context.Context, ip string) (IPGuardBanRow, bool, error) {
	row, err := scanIPGuardBan(s.db.QueryRowContext(ctx, `
		SELECT `+ipGuardBanColumns+`
		FROM ip_guard_bans
		WHERE ip = ? AND status = ?
		ORDER BY created_at DESC, id DESC
		LIMIT 1
	`, ip, IPGuardBanStatusActive))
	if errors.Is(err, sql.ErrNoRows) {
		return IPGuardBanRow{}, false, nil
	}
	if err != nil {
		return IPGuardBanRow{}, false, err
	}
	return row, true, nil
}

func (s *Store) ListIPGuardActiveBans(ctx context.Context) ([]IPGuardBanRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+ipGuardBanColumns+`
		FROM ip_guard_bans
		WHERE status = ?
		ORDER BY created_at DESC, id DESC
	`, IPGuardBanStatusActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []IPGuardBanRow
	for rows.Next() {
		item, err := scanIPGuardBan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) ListIPGuardBans(ctx context.Context, limit int) ([]IPGuardBanRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+ipGuardBanColumns+`
		FROM ip_guard_bans
		ORDER BY CASE WHEN status = 'active' THEN 0 ELSE 1 END ASC, created_at DESC, id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []IPGuardBanRow
	for rows.Next() {
		item, err := scanIPGuardBan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// MarkIPGuardBanUnbanned transitions an active ban to unbanned and advances the IP's evidence_cutoff_at
// so historical window evidence cannot immediately trigger a re-ban.
func (s *Store) MarkIPGuardBanUnbanned(ctx context.Context, id int64, operator string, unbannedAt time.Time) (IPGuardBanRow, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IPGuardBanRow{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	existing, err := scanIPGuardBan(tx.QueryRowContext(ctx, `SELECT `+ipGuardBanColumns+` FROM ip_guard_bans WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return IPGuardBanRow{}, ErrNotFound
	}
	if err != nil {
		return IPGuardBanRow{}, err
	}

	unbanUTC := unbannedAt.UTC()
	unbanStr := formatTime(unbanUTC)
	if existing.Status == IPGuardBanStatusActive {
		if _, err := tx.ExecContext(ctx, `
			UPDATE ip_guard_bans
			SET status = ?, ended_at = ?, unbanned_by = ?, unbanned_at = ?
			WHERE id = ?
		`, IPGuardBanStatusUnbanned, unbanStr, operator, unbanStr, id); err != nil {
			return IPGuardBanRow{}, err
		}
		existing.Status = IPGuardBanStatusUnbanned
		existing.EndedAt = &unbanUTC
		existing.UnbannedBy = operator
		existing.UnbannedAt = &unbanUTC
	}

	// Advance evidence_cutoff_at for this IP so prior window counts never re-trigger auto-ban.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO ip_guard_ip_meta (ip, evidence_cutoff_at, last_auto_ban_window_start, updated_at)
		VALUES (?, ?, 0, ?)
		ON CONFLICT(ip) DO UPDATE SET
			evidence_cutoff_at = CASE
				WHEN ip_guard_ip_meta.evidence_cutoff_at IS NULL OR excluded.evidence_cutoff_at > ip_guard_ip_meta.evidence_cutoff_at
				THEN excluded.evidence_cutoff_at
				ELSE ip_guard_ip_meta.evidence_cutoff_at
			END,
			updated_at = excluded.updated_at
	`, existing.IP, unbanStr, unbanStr); err != nil {
		return IPGuardBanRow{}, err
	}

	if err := tx.Commit(); err != nil {
		return IPGuardBanRow{}, err
	}
	return existing, nil
}

// ExpireIPGuardBans marks all active temporary bans whose expires_at <= now as expired.
func (s *Store) ExpireIPGuardBans(ctx context.Context, now time.Time) ([]IPGuardBanRow, error) {
	nowUTC := now.UTC()
	nowStr := formatTime(nowUTC)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	rows, err := tx.QueryContext(ctx, `
		SELECT `+ipGuardBanColumns+`
		FROM ip_guard_bans
		WHERE status = ? AND expires_at IS NOT NULL AND expires_at <= ?
	`, IPGuardBanStatusActive, nowStr)
	if err != nil {
		return nil, err
	}

	var expired []IPGuardBanRow
	for rows.Next() {
		item, err := scanIPGuardBan(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		expired = append(expired, item)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(expired) == 0 {
		return nil, nil
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE ip_guard_bans
		SET status = ?, ended_at = COALESCE(expires_at, ?)
		WHERE status = ? AND expires_at IS NOT NULL AND expires_at <= ?
	`, IPGuardBanStatusExpired, nowStr, IPGuardBanStatusActive, nowStr); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	for i := range expired {
		expired[i].Status = IPGuardBanStatusExpired
		if expired[i].ExpiresAt != nil {
			t := *expired[i].ExpiresAt
			expired[i].EndedAt = &t
		} else {
			t := nowUTC
			expired[i].EndedAt = &t
		}
	}
	return expired, nil
}

func (s *Store) CountIPGuardTodayAutoBans(ctx context.Context, dayStart, dayEnd time.Time) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM ip_guard_bans
		WHERE source = ? AND created_at >= ? AND created_at < ?
	`, IPGuardBanSourceAuto, formatTime(dayStart), formatTime(dayEnd)).Scan(&cnt)
	return cnt, err
}

func (s *Store) ListIPGuardAnomalies(ctx context.Context, limit int) ([]IPGuardAnomalyRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT ip, first_seen_at, last_seen_at, hit_count, distinct_port_count, suspicious, last_suspicious_at
		FROM ip_guard_anomalies
		ORDER BY suspicious DESC, last_seen_at DESC, ip ASC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []IPGuardAnomalyRow
	for rows.Next() {
		var item IPGuardAnomalyRow
		var firstRaw, lastRaw string
		var suspInt int
		var lastSuspRaw sql.NullString
		if err := rows.Scan(
			&item.IP, &firstRaw, &lastRaw, &item.HitCount, &item.DistinctPortCount, &suspInt, &lastSuspRaw,
		); err != nil {
			return nil, err
		}
		item.FirstSeenAt = parseTime(firstRaw)
		item.LastSeenAt = parseTime(lastRaw)
		item.Suspicious = suspInt != 0
		item.LastSuspiciousAt = parseNullTime(lastSuspRaw)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Populate top rejected ports preview (up to 8 per IP) for compact table rendering.
	for i := range out {
		portRows, err := s.db.QueryContext(ctx, `
			SELECT dst_port, hit_count, first_seen_at, last_seen_at
			FROM ip_guard_anomaly_ports
			WHERE ip = ?
			ORDER BY hit_count DESC, dst_port ASC
			LIMIT 8
		`, out[i].IP)
		if err != nil {
			return nil, err
		}
		for portRows.Next() {
			var p IPGuardAnomalyPort
			var fRaw, lRaw string
			if err := portRows.Scan(&p.DstPort, &p.HitCount, &fRaw, &lRaw); err != nil {
				_ = portRows.Close()
				return nil, err
			}
			p.FirstSeenAt = parseTime(fRaw)
			p.LastSeenAt = parseTime(lRaw)
			out[i].TopPorts = append(out[i].TopPorts, p)
		}
		_ = portRows.Close()
	}

	return out, nil
}

func (s *Store) GetIPGuardIPDetail(ctx context.Context, ip string) (IPGuardIPDetailData, error) {
	detail := IPGuardIPDetailData{IP: ip}

	var firstRaw, lastRaw string
	var suspInt int
	var lastSuspRaw sql.NullString
	var anom IPGuardAnomalyRow
	err := s.db.QueryRowContext(ctx, `
		SELECT ip, first_seen_at, last_seen_at, hit_count, distinct_port_count, suspicious, last_suspicious_at
		FROM ip_guard_anomalies WHERE ip = ?
	`, ip).Scan(
		&anom.IP, &firstRaw, &lastRaw, &anom.HitCount, &anom.DistinctPortCount, &suspInt, &lastSuspRaw,
	)
	if err == nil {
		anom.FirstSeenAt = parseTime(firstRaw)
		anom.LastSeenAt = parseTime(lastRaw)
		anom.Suspicious = suspInt != 0
		anom.LastSuspiciousAt = parseNullTime(lastSuspRaw)
		detail.Anomaly = &anom
	} else if !errors.Is(err, sql.ErrNoRows) {
		return detail, err
	}

	portRows, err := s.db.QueryContext(ctx, `
		SELECT dst_port, hit_count, first_seen_at, last_seen_at
		FROM ip_guard_anomaly_ports
		WHERE ip = ?
		ORDER BY hit_count DESC, dst_port ASC
	`, ip)
	if err != nil {
		return detail, err
	}
	for portRows.Next() {
		var p IPGuardAnomalyPort
		var fRaw, lRaw string
		if err := portRows.Scan(&p.DstPort, &p.HitCount, &fRaw, &lRaw); err != nil {
			_ = portRows.Close()
			return detail, err
		}
		p.FirstSeenAt = parseTime(fRaw)
		p.LastSeenAt = parseTime(lRaw)
		detail.Ports = append(detail.Ports, p)
	}
	_ = portRows.Close()
	if err := portRows.Err(); err != nil {
		return detail, err
	}

	banRows, err := s.db.QueryContext(ctx, `
		SELECT `+ipGuardBanColumns+`
		FROM ip_guard_bans
		WHERE ip = ?
		ORDER BY created_at DESC, id DESC
	`, ip)
	if err != nil {
		return detail, err
	}
	for banRows.Next() {
		b, err := scanIPGuardBan(banRows)
		if err != nil {
			_ = banRows.Close()
			return detail, err
		}
		detail.Bans = append(detail.Bans, b)
	}
	_ = banRows.Close()
	if err := banRows.Err(); err != nil {
		return detail, err
	}

	meta, err := s.GetIPGuardIPMeta(ctx, ip)
	if err != nil {
		return detail, err
	}
	detail.EvidenceCutoffAt = meta.EvidenceCutoffAt
	return detail, nil
}

// PruneIPGuardAnomalies deletes anomaly records, per-port records, and 5-minute window rows
// older than cutoff (7-day retention). Ban history in ip_guard_bans is preserved.
func (s *Store) PruneIPGuardAnomalies(ctx context.Context, cutoff time.Time) (int64, error) {
	cutoffUTC := cutoff.UTC()
	cutoffStr := formatTime(cutoffUTC)
	cutoffWindowStart := cutoffUTC.Truncate(5 * time.Minute).Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	res1, err := tx.ExecContext(ctx, `DELETE FROM ip_guard_anomalies WHERE last_seen_at < ?`, cutoffStr)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ip_guard_anomaly_ports WHERE last_seen_at < ?`, cutoffStr); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ip_guard_window_ports WHERE window_start < ?`, cutoffWindowStart); err != nil {
		return 0, err
	}
	// Keep anomaly distinct_port_count & suspicious flag consistent after old ports/windows expire.
	if _, err := tx.ExecContext(ctx, `
		UPDATE ip_guard_anomalies
		SET distinct_port_count = (
			SELECT COUNT(*) FROM ip_guard_anomaly_ports p WHERE p.ip = ip_guard_anomalies.ip
		),
		suspicious = CASE WHEN EXISTS (
			SELECT 1 FROM ip_guard_window_ports w
			WHERE w.ip = ip_guard_anomalies.ip
			GROUP BY w.window_start
			HAVING COUNT(*) >= 10
		) THEN 1 ELSE 0 END
	`); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	n, _ := res1.RowsAffected()
	return n, nil
}
