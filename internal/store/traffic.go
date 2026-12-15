package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	TrafficTopKeepPerCategory = 30
	TrafficHourlyRetainDays   = 7
	TrafficTopOtherKey        = "__other__"
)

// TrafficHourlyRow stores per-hour traffic counters (retained for the last 7 days, <= 168 rows).
type TrafficHourlyRow struct {
	HourTS                 int64     `json:"hour_ts"`
	NICRxBytes             int64     `json:"nic_rx_bytes"`
	NICTxBytes             int64     `json:"nic_tx_bytes"`
	NodeManagedUpBytes     int64     `json:"node_managed_up_bytes"`
	NodeManagedDownBytes   int64     `json:"node_managed_down_bytes"`
	NodeUnmanagedUpBytes   int64     `json:"node_unmanaged_up_bytes"`
	NodeUnmanagedDownBytes int64     `json:"node_unmanaged_down_bytes"`
	PortalDownloadBytes    int64     `json:"portal_download_bytes"`
	PortalWebBytes         int64     `json:"portal_web_bytes"`
	NonNodeOtherBytes      int64     `json:"non_node_other_bytes"`
	NICSource              string    `json:"nic_source"`
	SampleCount            int64     `json:"sample_count"`
	UpdatedAt              time.Time `json:"updated_at"`
}

// NonNodeTotalBytes returns portal download + portal web + non-node residual bytes for this hour.
func (r TrafficHourlyRow) NonNodeTotalBytes() int64 {
	return r.PortalDownloadBytes + r.PortalWebBytes + r.NonNodeOtherBytes
}

// TrafficDailyRow stores archived per-day traffic counters (for data beyond 7 days, or merged queries).
type TrafficDailyRow struct {
	DayDate                string    `json:"day_date"` // YYYY-MM-DD (UTC)
	NICRxBytes             int64     `json:"nic_rx_bytes"`
	NICTxBytes             int64     `json:"nic_tx_bytes"`
	NodeManagedUpBytes     int64     `json:"node_managed_up_bytes"`
	NodeManagedDownBytes   int64     `json:"node_managed_down_bytes"`
	NodeUnmanagedUpBytes   int64     `json:"node_unmanaged_up_bytes"`
	NodeUnmanagedDownBytes int64     `json:"node_unmanaged_down_bytes"`
	PortalDownloadBytes    int64     `json:"portal_download_bytes"`
	PortalWebBytes         int64     `json:"portal_web_bytes"`
	NonNodeOtherBytes      int64     `json:"non_node_other_bytes"`
	PeakNonNodeHourBytes   int64     `json:"peak_non_node_hour_bytes"`
	SampleCount            int64     `json:"sample_count"`
	UpdatedAt              time.Time `json:"updated_at"`
}

// TrafficTopItem stores per-hour top traffic attribution entries (retained for the last 7 days).
type TrafficTopItem struct {
	HourTS     int64     `json:"hour_ts"`
	Category   string    `json:"category"` // unmanaged_inbound | portal_download | portal_web | proxy_access | host_conntrack
	ItemKey    string    `json:"item_key"`
	SourceIP   string    `json:"source_ip"`
	DstPort    int       `json:"dst_port"`
	Proto      string    `json:"proto"`
	Actor      string    `json:"actor"`
	Target     string    `json:"target"`
	RxBytes    int64     `json:"rx_bytes"`
	TxBytes    int64     `json:"tx_bytes"`
	TotalBytes int64     `json:"total_bytes"`
	ConnCount  int64     `json:"conn_count"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// RecordTrafficSample atomically adds a sampling delta into traffic_hourly and traffic_top_items,
// then runs idempotent Top-30 truncation and 7-day compaction into traffic_daily.
func (s *Store) RecordTrafficSample(ctx context.Context, hourly TrafficHourlyRow, topItems []TrafficTopItem, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if hourly.HourTS == 0 {
		hourly.HourTS = now.Truncate(time.Hour).Unix()
	}
	if hourly.SampleCount <= 0 {
		hourly.SampleCount = 1
	}
	hourly.UpdatedAt = now

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := upsertTrafficHourlyTx(ctx, tx, hourly); err != nil {
		return err
	}
	for _, item := range topItems {
		if item.HourTS == 0 {
			item.HourTS = hourly.HourTS
		}
		if item.LastSeenAt.IsZero() {
			item.LastSeenAt = now
		}
		if item.TotalBytes == 0 && (item.RxBytes > 0 || item.TxBytes > 0) {
			item.TotalBytes = nonNeg(item.RxBytes) + nonNeg(item.TxBytes)
		}
		if err := upsertTrafficTopItemTx(ctx, tx, item); err != nil {
			return err
		}
	}

	if err := compactTrafficHistoryTx(ctx, tx, now); err != nil {
		return err
	}

	return tx.Commit()
}

// UpsertTrafficHourlyDelta adds incremental bytes to a single hourly bucket without compaction.
func (s *Store) UpsertTrafficHourlyDelta(ctx context.Context, row TrafficHourlyRow) error {
	if row.UpdatedAt.IsZero() {
		row.UpdatedAt = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := upsertTrafficHourlyTx(ctx, tx, row); err != nil {
		return err
	}
	return tx.Commit()
}

// UpsertTrafficTopItemsDelta adds incremental top attribution records without compaction.
func (s *Store) UpsertTrafficTopItemsDelta(ctx context.Context, items []TrafficTopItem) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	now := time.Now().UTC()
	for _, item := range items {
		if item.LastSeenAt.IsZero() {
			item.LastSeenAt = now
		}
		if item.TotalBytes == 0 && (item.RxBytes > 0 || item.TxBytes > 0) {
			item.TotalBytes = nonNeg(item.RxBytes) + nonNeg(item.TxBytes)
		}
		if err := upsertTrafficTopItemTx(ctx, tx, item); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CompactTrafficHistory truncates traffic_top_items to Top 30 per (hour_ts, category)
// (merging the tail into __other__), rolls up traffic_hourly rows older than 7 days
// into traffic_daily (preserving peak_non_node_hour_bytes), and deletes archived hourly
// rows and expired top detail rows in a single atomic transaction.
func (s *Store) CompactTrafficHistory(ctx context.Context, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := compactTrafficHistoryTx(ctx, tx, now); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertTrafficHourlyTx(ctx context.Context, tx *sql.Tx, row TrafficHourlyRow) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO traffic_hourly(
			hour_ts, nic_rx_bytes, nic_tx_bytes,
			node_managed_up_bytes, node_managed_down_bytes,
			node_unmanaged_up_bytes, node_unmanaged_down_bytes,
			portal_download_bytes, portal_web_bytes, non_node_other_bytes,
			nic_source, sample_count, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(hour_ts) DO UPDATE SET
			nic_rx_bytes = traffic_hourly.nic_rx_bytes + excluded.nic_rx_bytes,
			nic_tx_bytes = traffic_hourly.nic_tx_bytes + excluded.nic_tx_bytes,
			node_managed_up_bytes = traffic_hourly.node_managed_up_bytes + excluded.node_managed_up_bytes,
			node_managed_down_bytes = traffic_hourly.node_managed_down_bytes + excluded.node_managed_down_bytes,
			node_unmanaged_up_bytes = traffic_hourly.node_unmanaged_up_bytes + excluded.node_unmanaged_up_bytes,
			node_unmanaged_down_bytes = traffic_hourly.node_unmanaged_down_bytes + excluded.node_unmanaged_down_bytes,
			portal_download_bytes = traffic_hourly.portal_download_bytes + excluded.portal_download_bytes,
			portal_web_bytes = traffic_hourly.portal_web_bytes + excluded.portal_web_bytes,
			non_node_other_bytes = traffic_hourly.non_node_other_bytes + excluded.non_node_other_bytes,
			nic_source = CASE WHEN excluded.nic_source != '' THEN excluded.nic_source ELSE traffic_hourly.nic_source END,
			sample_count = traffic_hourly.sample_count + excluded.sample_count,
			updated_at = excluded.updated_at
	`,
		row.HourTS,
		nonNeg(row.NICRxBytes), nonNeg(row.NICTxBytes),
		nonNeg(row.NodeManagedUpBytes), nonNeg(row.NodeManagedDownBytes),
		nonNeg(row.NodeUnmanagedUpBytes), nonNeg(row.NodeUnmanagedDownBytes),
		nonNeg(row.PortalDownloadBytes), nonNeg(row.PortalWebBytes), nonNeg(row.NonNodeOtherBytes),
		row.NICSource, nonNeg(row.SampleCount), formatTime(row.UpdatedAt),
	)
	return err
}

func upsertTrafficTopItemTx(ctx context.Context, tx *sql.Tx, item TrafficTopItem) error {
	if item.Category == "" || item.ItemKey == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO traffic_top_items(
			hour_ts, category, item_key,
			source_ip, dst_port, proto, actor, target,
			rx_bytes, tx_bytes, total_bytes, conn_count, last_seen_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(hour_ts, category, item_key) DO UPDATE SET
			source_ip = CASE WHEN excluded.source_ip != '' THEN excluded.source_ip ELSE traffic_top_items.source_ip END,
			dst_port = CASE WHEN excluded.dst_port > 0 THEN excluded.dst_port ELSE traffic_top_items.dst_port END,
			proto = CASE WHEN excluded.proto != '' THEN excluded.proto ELSE traffic_top_items.proto END,
			actor = CASE WHEN excluded.actor != '' THEN excluded.actor ELSE traffic_top_items.actor END,
			target = CASE WHEN excluded.target != '' THEN excluded.target ELSE traffic_top_items.target END,
			rx_bytes = traffic_top_items.rx_bytes + excluded.rx_bytes,
			tx_bytes = traffic_top_items.tx_bytes + excluded.tx_bytes,
			total_bytes = traffic_top_items.total_bytes + excluded.total_bytes,
			conn_count = traffic_top_items.conn_count + excluded.conn_count,
			last_seen_at = CASE WHEN excluded.last_seen_at > traffic_top_items.last_seen_at THEN excluded.last_seen_at ELSE traffic_top_items.last_seen_at END
	`,
		item.HourTS, item.Category, item.ItemKey,
		item.SourceIP, item.DstPort, item.Proto, item.Actor, item.Target,
		nonNeg(item.RxBytes), nonNeg(item.TxBytes), nonNeg(item.TotalBytes), nonNeg(item.ConnCount),
		formatTime(item.LastSeenAt),
	)
	return err
}

func compactTrafficHistoryTx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	// 1. Truncate traffic_top_items per (hour_ts, category) to Top 30 + __other__
	type hourCat struct {
		hourTS   int64
		category string
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT hour_ts, category
		FROM traffic_top_items
		WHERE item_key != ?
		GROUP BY hour_ts, category
		HAVING COUNT(*) > ?
	`, TrafficTopOtherKey, TrafficTopKeepPerCategory)
	if err != nil {
		return fmt.Errorf("query oversized top buckets: %w", err)
	}
	var oversized []hourCat
	for rows.Next() {
		var hc hourCat
		if err := rows.Scan(&hc.hourTS, &hc.category); err != nil {
			_ = rows.Close()
			return err
		}
		oversized = append(oversized, hc)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, hc := range oversized {
		itemRows, err := tx.QueryContext(ctx, `
			SELECT item_key, rx_bytes, tx_bytes, total_bytes, conn_count, last_seen_at
			FROM traffic_top_items
			WHERE hour_ts = ? AND category = ? AND item_key != ?
			ORDER BY total_bytes DESC, item_key ASC
		`, hc.hourTS, hc.category, TrafficTopOtherKey)
		if err != nil {
			return fmt.Errorf("list top bucket (%d, %s): %w", hc.hourTS, hc.category, err)
		}
		type tailEntry struct {
			key        string
			rx         int64
			tx         int64
			total      int64
			conn       int64
			lastSeenAt time.Time
		}
		var tail []tailEntry
		idx := 0
		for itemRows.Next() {
			var e tailEntry
			var lastSeenRaw string
			if err := itemRows.Scan(&e.key, &e.rx, &e.tx, &e.total, &e.conn, &lastSeenRaw); err != nil {
				_ = itemRows.Close()
				return err
			}
			e.lastSeenAt = parseTime(lastSeenRaw)
			if idx >= TrafficTopKeepPerCategory {
				tail = append(tail, e)
			}
			idx++
		}
		if err := itemRows.Err(); err != nil {
			_ = itemRows.Close()
			return err
		}
		_ = itemRows.Close()

		if len(tail) == 0 {
			continue
		}

		var sumRx, sumTx, sumTotal, sumConn int64
		var maxSeen time.Time
		for _, e := range tail {
			sumRx += e.rx
			sumTx += e.tx
			sumTotal += e.total
			sumConn += e.conn
			if e.lastSeenAt.After(maxSeen) {
				maxSeen = e.lastSeenAt
			}
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM traffic_top_items
				WHERE hour_ts = ? AND category = ? AND item_key = ?
			`, hc.hourTS, hc.category, e.key); err != nil {
				return err
			}
		}
		if maxSeen.IsZero() {
			maxSeen = now
		}
		if err := upsertTrafficTopItemTx(ctx, tx, TrafficTopItem{
			HourTS:     hc.hourTS,
			Category:   hc.category,
			ItemKey:    TrafficTopOtherKey,
			Target:     "其他低流量来源合并",
			RxBytes:    sumRx,
			TxBytes:    sumTx,
			TotalBytes: sumTotal,
			ConnCount:  sumConn,
			LastSeenAt: maxSeen,
		}); err != nil {
			return err
		}
	}

	// 2. Roll up traffic_hourly older than 7 days into traffic_daily and prune old detail rows.
	cutoffTS := now.UTC().Truncate(time.Hour).Add(-TrafficHourlyRetainDays * 24 * time.Hour).Unix()

	oldRows, err := tx.QueryContext(ctx, `
		SELECT hour_ts, nic_rx_bytes, nic_tx_bytes,
		       node_managed_up_bytes, node_managed_down_bytes,
		       node_unmanaged_up_bytes, node_unmanaged_down_bytes,
		       portal_download_bytes, portal_web_bytes, non_node_other_bytes,
		       nic_source, sample_count, updated_at
		FROM traffic_hourly
		WHERE hour_ts < ?
		ORDER BY hour_ts ASC
	`, cutoffTS)
	if err != nil {
		return fmt.Errorf("query old traffic_hourly: %w", err)
	}

	dailyAgg := make(map[string]*TrafficDailyRow)
	var oldCount int
	for oldRows.Next() {
		var r TrafficHourlyRow
		var updRaw string
		if err := oldRows.Scan(
			&r.HourTS, &r.NICRxBytes, &r.NICTxBytes,
			&r.NodeManagedUpBytes, &r.NodeManagedDownBytes,
			&r.NodeUnmanagedUpBytes, &r.NodeUnmanagedDownBytes,
			&r.PortalDownloadBytes, &r.PortalWebBytes, &r.NonNodeOtherBytes,
			&r.NICSource, &r.SampleCount, &updRaw,
		); err != nil {
			_ = oldRows.Close()
			return err
		}
		oldCount++
		dayDate := time.Unix(r.HourTS, 0).UTC().Format("2006-01-02")
		d, ok := dailyAgg[dayDate]
		if !ok {
			d = &TrafficDailyRow{DayDate: dayDate, UpdatedAt: now}
			dailyAgg[dayDate] = d
		}
		d.NICRxBytes += r.NICRxBytes
		d.NICTxBytes += r.NICTxBytes
		d.NodeManagedUpBytes += r.NodeManagedUpBytes
		d.NodeManagedDownBytes += r.NodeManagedDownBytes
		d.NodeUnmanagedUpBytes += r.NodeUnmanagedUpBytes
		d.NodeUnmanagedDownBytes += r.NodeUnmanagedDownBytes
		d.PortalDownloadBytes += r.PortalDownloadBytes
		d.PortalWebBytes += r.PortalWebBytes
		d.NonNodeOtherBytes += r.NonNodeOtherBytes
		d.SampleCount += r.SampleCount
		nonNodeHour := r.NonNodeTotalBytes()
		if nonNodeHour > d.PeakNonNodeHourBytes {
			d.PeakNonNodeHourBytes = nonNodeHour
		}
	}
	if err := oldRows.Err(); err != nil {
		_ = oldRows.Close()
		return err
	}
	_ = oldRows.Close()

	if oldCount > 0 {
		for _, d := range dailyAgg {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO traffic_daily(
					day_date, nic_rx_bytes, nic_tx_bytes,
					node_managed_up_bytes, node_managed_down_bytes,
					node_unmanaged_up_bytes, node_unmanaged_down_bytes,
					portal_download_bytes, portal_web_bytes, non_node_other_bytes,
					peak_non_node_hour_bytes, sample_count, updated_at
				) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(day_date) DO UPDATE SET
					nic_rx_bytes = traffic_daily.nic_rx_bytes + excluded.nic_rx_bytes,
					nic_tx_bytes = traffic_daily.nic_tx_bytes + excluded.nic_tx_bytes,
					node_managed_up_bytes = traffic_daily.node_managed_up_bytes + excluded.node_managed_up_bytes,
					node_managed_down_bytes = traffic_daily.node_managed_down_bytes + excluded.node_managed_down_bytes,
					node_unmanaged_up_bytes = traffic_daily.node_unmanaged_up_bytes + excluded.node_unmanaged_up_bytes,
					node_unmanaged_down_bytes = traffic_daily.node_unmanaged_down_bytes + excluded.node_unmanaged_down_bytes,
					portal_download_bytes = traffic_daily.portal_download_bytes + excluded.portal_download_bytes,
					portal_web_bytes = traffic_daily.portal_web_bytes + excluded.portal_web_bytes,
					non_node_other_bytes = traffic_daily.non_node_other_bytes + excluded.non_node_other_bytes,
					peak_non_node_hour_bytes = MAX(traffic_daily.peak_non_node_hour_bytes, excluded.peak_non_node_hour_bytes),
					sample_count = traffic_daily.sample_count + excluded.sample_count,
					updated_at = excluded.updated_at
			`,
				d.DayDate,
				d.NICRxBytes, d.NICTxBytes,
				d.NodeManagedUpBytes, d.NodeManagedDownBytes,
				d.NodeUnmanagedUpBytes, d.NodeUnmanagedDownBytes,
				d.PortalDownloadBytes, d.PortalWebBytes, d.NonNodeOtherBytes,
				d.PeakNonNodeHourBytes, d.SampleCount, formatTime(now),
			); err != nil {
				return fmt.Errorf("upsert traffic_daily %s: %w", d.DayDate, err)
			}
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_hourly WHERE hour_ts < ?`, cutoffTS); err != nil {
			return fmt.Errorf("delete archived traffic_hourly: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_top_items WHERE hour_ts < ?`, cutoffTS); err != nil {
		return fmt.Errorf("delete expired traffic_top_items: %w", err)
	}

	return nil
}

type trafficQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// ListTrafficHourly returns stored hourly rows in [startHourTS, endHourTS] ascending.
func (s *Store) ListTrafficHourly(ctx context.Context, startHourTS, endHourTS int64) ([]TrafficHourlyRow, error) {
	return listTrafficHourlyTx(ctx, s.db, startHourTS, endHourTS)
}

func listTrafficHourlyTx(ctx context.Context, q trafficQueryer, startHourTS, endHourTS int64) ([]TrafficHourlyRow, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT hour_ts, nic_rx_bytes, nic_tx_bytes,
		       node_managed_up_bytes, node_managed_down_bytes,
		       node_unmanaged_up_bytes, node_unmanaged_down_bytes,
		       portal_download_bytes, portal_web_bytes, non_node_other_bytes,
		       nic_source, sample_count, updated_at
		FROM traffic_hourly
		WHERE hour_ts >= ? AND hour_ts <= ?
		ORDER BY hour_ts ASC
	`, startHourTS, endHourTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TrafficHourlyRow
	for rows.Next() {
		var r TrafficHourlyRow
		var updRaw string
		if err := rows.Scan(
			&r.HourTS, &r.NICRxBytes, &r.NICTxBytes,
			&r.NodeManagedUpBytes, &r.NodeManagedDownBytes,
			&r.NodeUnmanagedUpBytes, &r.NodeUnmanagedDownBytes,
			&r.PortalDownloadBytes, &r.PortalWebBytes, &r.NonNodeOtherBytes,
			&r.NICSource, &r.SampleCount, &updRaw,
		); err != nil {
			return nil, err
		}
		r.UpdatedAt = parseTime(updRaw)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListTrafficDaily returns archived daily rows in [startDayDate, endDayDate] ascending.
func (s *Store) ListTrafficDaily(ctx context.Context, startDayDate, endDayDate string) ([]TrafficDailyRow, error) {
	return listTrafficDailyTx(ctx, s.db, startDayDate, endDayDate)
}

func listTrafficDailyTx(ctx context.Context, q trafficQueryer, startDayDate, endDayDate string) ([]TrafficDailyRow, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT day_date, nic_rx_bytes, nic_tx_bytes,
		       node_managed_up_bytes, node_managed_down_bytes,
		       node_unmanaged_up_bytes, node_unmanaged_down_bytes,
		       portal_download_bytes, portal_web_bytes, non_node_other_bytes,
		       peak_non_node_hour_bytes, sample_count, updated_at
		FROM traffic_daily
		WHERE day_date >= ? AND day_date <= ?
		ORDER BY day_date ASC
	`, startDayDate, endDayDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TrafficDailyRow
	for rows.Next() {
		var r TrafficDailyRow
		var updRaw string
		if err := rows.Scan(
			&r.DayDate, &r.NICRxBytes, &r.NICTxBytes,
			&r.NodeManagedUpBytes, &r.NodeManagedDownBytes,
			&r.NodeUnmanagedUpBytes, &r.NodeUnmanagedDownBytes,
			&r.PortalDownloadBytes, &r.PortalWebBytes, &r.NonNodeOtherBytes,
			&r.PeakNonNodeHourBytes, &r.SampleCount, &updRaw,
		); err != nil {
			return nil, err
		}
		r.UpdatedAt = parseTime(updRaw)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListTrafficDailyMerged seamlessly stitches archived traffic_daily (>7d) with live
// traffic_hourly (<=7d) into a contiguous day-by-day series covering [startDay, endDay] (UTC).
// Both tables are read inside a single read-only transaction so concurrent compaction cannot
// cause a torn read on the 7-day boundary.
func (s *Store) ListTrafficDailyMerged(ctx context.Context, startDay, endDay time.Time) ([]TrafficDailyRow, error) {
	sDay := time.Date(startDay.UTC().Year(), startDay.UTC().Month(), startDay.UTC().Day(), 0, 0, 0, 0, time.UTC)
	eDay := time.Date(endDay.UTC().Year(), endDay.UTC().Month(), endDay.UTC().Day(), 0, 0, 0, 0, time.UTC)
	if eDay.Before(sDay) {
		return []TrafficDailyRow{}, nil
	}

	startStr := sDay.Format("2006-01-02")
	endStr := eDay.Format("2006-01-02")

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	archived, err := listTrafficDailyTx(ctx, tx, startStr, endStr)
	if err != nil {
		return nil, err
	}
	hourly, err := listTrafficHourlyTx(ctx, tx, sDay.Unix(), eDay.Add(24*time.Hour-time.Second).Unix())
	if err != nil {
		return nil, err
	}
	_ = tx.Rollback()

	byDay := make(map[string]*TrafficDailyRow)
	for i := range archived {
		cp := archived[i]
		byDay[cp.DayDate] = &cp
	}
	for _, h := range hourly {
		dayKey := time.Unix(h.HourTS, 0).UTC().Format("2006-01-02")
		d, ok := byDay[dayKey]
		if !ok {
			d = &TrafficDailyRow{DayDate: dayKey}
			byDay[dayKey] = d
		}
		d.NICRxBytes += h.NICRxBytes
		d.NICTxBytes += h.NICTxBytes
		d.NodeManagedUpBytes += h.NodeManagedUpBytes
		d.NodeManagedDownBytes += h.NodeManagedDownBytes
		d.NodeUnmanagedUpBytes += h.NodeUnmanagedUpBytes
		d.NodeUnmanagedDownBytes += h.NodeUnmanagedDownBytes
		d.PortalDownloadBytes += h.PortalDownloadBytes
		d.PortalWebBytes += h.PortalWebBytes
		d.NonNodeOtherBytes += h.NonNodeOtherBytes
		d.SampleCount += h.SampleCount
		nonNodeHour := h.NonNodeTotalBytes()
		if nonNodeHour > d.PeakNonNodeHourBytes {
			d.PeakNonNodeHourBytes = nonNodeHour
		}
		if h.UpdatedAt.After(d.UpdatedAt) {
			d.UpdatedAt = h.UpdatedAt
		}
	}

	var out []TrafficDailyRow
	for cur := sDay; !cur.After(eDay); cur = cur.AddDate(0, 0, 1) {
		key := cur.Format("2006-01-02")
		if d, ok := byDay[key]; ok {
			out = append(out, *d)
		} else {
			out = append(out, TrafficDailyRow{DayDate: key})
		}
	}
	return out, nil
}

// ListTrafficTopItems queries raw top attribution rows in [startHourTS, endHourTS] optionally filtered by categories.
func (s *Store) ListTrafficTopItems(ctx context.Context, startHourTS, endHourTS int64, categories []string) ([]TrafficTopItem, error) {
	args := []any{startHourTS, endHourTS}
	query := `
		SELECT hour_ts, category, item_key,
		       source_ip, dst_port, proto, actor, target,
		       rx_bytes, tx_bytes, total_bytes, conn_count, last_seen_at
		FROM traffic_top_items
		WHERE hour_ts >= ? AND hour_ts <= ?
	`
	if len(categories) > 0 {
		placeholders := make([]string, len(categories))
		for i, c := range categories {
			placeholders[i] = "?"
			args = append(args, c)
		}
		query += " AND category IN (" + strings.Join(placeholders, ",") + ")"
	}
	query += " ORDER BY total_bytes DESC, item_key ASC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TrafficTopItem
	for rows.Next() {
		var it TrafficTopItem
		var seenRaw string
		if err := rows.Scan(
			&it.HourTS, &it.Category, &it.ItemKey,
			&it.SourceIP, &it.DstPort, &it.Proto, &it.Actor, &it.Target,
			&it.RxBytes, &it.TxBytes, &it.TotalBytes, &it.ConnCount, &seenRaw,
		); err != nil {
			return nil, err
		}
		it.LastSeenAt = parseTime(seenRaw)
		out = append(out, it)
	}
	return out, rows.Err()
}

// AggregateTopItems merges multi-hour top items by (category, item_key), returning top `limit` sorted by total_bytes DESC.
func AggregateTopItems(items []TrafficTopItem, limit int) []TrafficTopItem {
	type key struct {
		cat     string
		itemKey string
	}
	merged := make(map[key]*TrafficTopItem)
	for _, it := range items {
		k := key{cat: it.Category, itemKey: it.ItemKey}
		acc, ok := merged[k]
		if !ok {
			cp := it
			cp.HourTS = 0
			merged[k] = &cp
			continue
		}
		acc.RxBytes += it.RxBytes
		acc.TxBytes += it.TxBytes
		acc.TotalBytes += it.TotalBytes
		acc.ConnCount += it.ConnCount
		if it.LastSeenAt.After(acc.LastSeenAt) {
			acc.LastSeenAt = it.LastSeenAt
		}
		if acc.SourceIP == "" && it.SourceIP != "" {
			acc.SourceIP = it.SourceIP
		}
		if acc.Actor == "" && it.Actor != "" {
			acc.Actor = it.Actor
		}
		if acc.Target == "" && it.Target != "" {
			acc.Target = it.Target
		}
		if acc.DstPort == 0 && it.DstPort > 0 {
			acc.DstPort = it.DstPort
		}
		if acc.Proto == "" && it.Proto != "" {
			acc.Proto = it.Proto
		}
	}

	out := make([]TrafficTopItem, 0, len(merged))
	for _, v := range merged {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalBytes != out[j].TotalBytes {
			return out[i].TotalBytes > out[j].TotalBytes
		}
		if out[i].ItemKey != out[j].ItemKey {
			return out[i].ItemKey < out[j].ItemKey
		}
		return out[i].Category < out[j].Category
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func nonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
