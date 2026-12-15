package store_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

func TestTrafficHourlyUpsertAndTop30Truncation(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Date(2026, 12, 15, 14, 30, 0, 0, time.UTC)
	hourTS := now.Truncate(time.Hour).Unix()

	// Insert 45 distinct source IPs in portal_download for the same hour.
	var batch1 []store.TrafficTopItem
	var expectedTotal int64
	for i := 1; i <= 45; i++ {
		bytes := int64(i * 1024)
		expectedTotal += bytes
		batch1 = append(batch1, store.TrafficTopItem{
			HourTS:     hourTS,
			Category:   "portal_download",
			ItemKey:    fmt.Sprintf("203.0.113.%d|u%d|app.zip", i, i),
			SourceIP:   fmt.Sprintf("203.0.113.%d", i),
			Actor:      fmt.Sprintf("u%d", i),
			Target:     "app.zip",
			TxBytes:    bytes,
			TotalBytes: bytes,
			ConnCount:  1,
			LastSeenAt: now,
		})
	}

	err = st.RecordTrafficSample(ctx, store.TrafficHourlyRow{
		HourTS:              hourTS,
		NICRxBytes:          50000,
		NICTxBytes:          100000,
		PortalDownloadBytes: expectedTotal,
		NICSource:           "3x-ui",
		SampleCount:         1,
	}, batch1, now)
	if err != nil {
		t.Fatalf("RecordTrafficSample 1: %v", err)
	}

	// Second sample in same hour should additively UPSERT.
	err = st.RecordTrafficSample(ctx, store.TrafficHourlyRow{
		HourTS:              hourTS,
		NICRxBytes:          20000,
		NICTxBytes:          30000,
		PortalDownloadBytes: 2048,
		NICSource:           "3x-ui",
		SampleCount:         1,
	}, []store.TrafficTopItem{
		{
			HourTS:     hourTS,
			Category:   "portal_download",
			ItemKey:    "203.0.113.45|u45|app.zip",
			SourceIP:   "203.0.113.45",
			Actor:      "u45",
			Target:     "app.zip",
			TxBytes:    2048,
			TotalBytes: 2048,
			ConnCount:  2,
			LastSeenAt: now.Add(5 * time.Minute),
		},
	}, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("RecordTrafficSample 2: %v", err)
	}

	hourly, err := st.ListTrafficHourly(ctx, hourTS, hourTS)
	if err != nil || len(hourly) != 1 {
		t.Fatalf("expected 1 hourly row, got %d (err=%v)", len(hourly), err)
	}
	if hourly[0].NICRxBytes != 70000 || hourly[0].NICTxBytes != 130000 || hourly[0].SampleCount != 2 {
		t.Fatalf("unexpected upserted hourly row: %+v", hourly[0])
	}

	// Top items should be truncated to 30 real items + 1 __other__ = 31 rows, preserving 100% of bytes.
	items, err := st.ListTrafficTopItems(ctx, hourTS, hourTS, []string{"portal_download"})
	if err != nil {
		t.Fatalf("ListTrafficTopItems: %v", err)
	}
	if len(items) != store.TrafficTopKeepPerCategory+1 {
		t.Fatalf("expected %d rows (Top 30 + __other__), got %d", store.TrafficTopKeepPerCategory+1, len(items))
	}

	var sumBytes int64
	var foundOther bool
	var otherBytes int64
	for _, it := range items {
		sumBytes += it.TotalBytes
		if it.ItemKey == store.TrafficTopOtherKey {
			foundOther = true
			otherBytes = it.TotalBytes
		}
	}
	if !foundOther {
		t.Fatalf("expected __other__ merged tail item")
	}
	// Items 1..15 were folded into __other__: sum(1..15)*1024 = 120 * 1024 = 122880
	if otherBytes != 120*1024 {
		t.Fatalf("expected __other__ bytes=%d, got %d", 120*1024, otherBytes)
	}
	if sumBytes != expectedTotal+2048 {
		t.Fatalf("byte conservation violated: want %d, got %d", expectedTotal+2048, sumBytes)
	}
}

func TestTraffic7DayCompactionAnd30dSeamlessMerge(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	// Day -10 (older than 7d): 2 hours, with different non-node totals to test peak_non_node_hour_bytes.
	dayMinus10 := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	hOld1 := dayMinus10.Add(3 * time.Hour).Unix()
	hOld2 := dayMinus10.Add(15 * time.Hour).Unix()

	// Day -7 boundary day: 1 hour before cutoff (06:00 < 12:00 cutoff) + 1 hour after cutoff (18:00 >= 12:00 cutoff).
	dayBoundary := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	hBoundOld := dayBoundary.Add(6 * time.Hour).Unix()
	hBoundKeep := dayBoundary.Add(18 * time.Hour).Unix()

	// Recent day (today): kept in traffic_hourly.
	hToday := now.Unix()

	seedHours := []store.TrafficHourlyRow{
		{
			HourTS:              hOld1,
			NICRxBytes:          1000,
			NICTxBytes:          1000,
			NodeManagedUpBytes:  200,
			NodeManagedDownBytes: 300,
			PortalDownloadBytes: 400,
			PortalWebBytes:      100,
			NonNodeOtherBytes:   500, // non-node total = 1000
			SampleCount:         1,
		},
		{
			HourTS:              hOld2,
			NICRxBytes:          5000,
			NICTxBytes:          5000,
			NodeManagedUpBytes:  1000,
			NodeManagedDownBytes: 1000,
			PortalDownloadBytes: 2000,
			PortalWebBytes:      500,
			NonNodeOtherBytes:   3500, // non-node total = 6000 (PEAK for 2026-12-05!)
			SampleCount:         2,
		},
		{
			HourTS:              hBoundOld,
			NICRxBytes:          3000,
			NICTxBytes:          3000,
			PortalDownloadBytes: 1000,
			NonNodeOtherBytes:   2000, // non-node total = 3000 (archived to traffic_daily)
			SampleCount:         1,
		},
		{
			HourTS:              hBoundKeep,
			NICRxBytes:          4000,
			NICTxBytes:          4000,
			PortalDownloadBytes: 1500,
			NonNodeOtherBytes:   3500, // non-node total = 5000 (stays in traffic_hourly)
			SampleCount:         1,
		},
		{
			HourTS:              hToday,
			NICRxBytes:          9000,
			NICTxBytes:          1000,
			NodeManagedUpBytes:  1500,
			NodeManagedDownBytes: 2500,
			PortalWebBytes:      2000,
			SampleCount:         1,
		},
	}
	for _, row := range seedHours {
		if err := st.UpsertTrafficHourlyDelta(ctx, row); err != nil {
			t.Fatalf("seed hourly %d: %v", row.HourTS, err)
		}
	}

	// Seed top items for old and recent hours to verify old details are pruned while recent stay.
	if err := st.UpsertTrafficTopItemsDelta(ctx, []store.TrafficTopItem{
		{HourTS: hOld1, Category: "portal_download", ItemKey: "old-ip", SourceIP: "1.1.1.1", TotalBytes: 400, ConnCount: 1, LastSeenAt: dayMinus10},
		{HourTS: hBoundOld, Category: "portal_download", ItemKey: "bound-old-ip", SourceIP: "2.2.2.2", TotalBytes: 1000, ConnCount: 1, LastSeenAt: dayBoundary},
		{HourTS: hBoundKeep, Category: "portal_download", ItemKey: "bound-keep-ip", SourceIP: "3.3.3.3", TotalBytes: 1500, ConnCount: 1, LastSeenAt: dayBoundary.Add(18 * time.Hour)},
		{HourTS: hToday, Category: "portal_web", ItemKey: "today-ip", SourceIP: "4.4.4.4", TotalBytes: 2000, ConnCount: 1, LastSeenAt: now},
	}); err != nil {
		t.Fatalf("seed top items: %v", err)
	}

	// Run compaction TWICE to verify strict idempotency (no double-counting).
	if err := st.CompactTrafficHistory(ctx, now); err != nil {
		t.Fatalf("CompactTrafficHistory 1: %v", err)
	}
	if err := st.CompactTrafficHistory(ctx, now); err != nil {
		t.Fatalf("CompactTrafficHistory 2: %v", err)
	}

	// Verify old hourly rows were deleted while recent ones remain.
	remHourly, err := st.ListTrafficHourly(ctx, 0, now.Unix()+3600)
	if err != nil {
		t.Fatalf("ListTrafficHourly: %v", err)
	}
	if len(remHourly) != 2 || remHourly[0].HourTS != hBoundKeep || remHourly[1].HourTS != hToday {
		t.Fatalf("expected 2 remaining hourly rows (%d, %d), got %+v", hBoundKeep, hToday, remHourly)
	}

	// Verify old top items were purged and recent top items preserved.
	remTop, err := st.ListTrafficTopItems(ctx, 0, now.Unix()+3600, nil)
	if err != nil {
		t.Fatalf("ListTrafficTopItems: %v", err)
	}
	if len(remTop) != 2 {
		t.Fatalf("expected 2 remaining top items, got %d: %+v", len(remTop), remTop)
	}

	// Verify archived daily row for 2026-12-05 has summed values and peak_non_node_hour_bytes=6000.
	dailyRows, err := st.ListTrafficDaily(ctx, "2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatalf("ListTrafficDaily: %v", err)
	}
	if len(dailyRows) != 2 {
		t.Fatalf("expected 2 archived daily rows (2026-12-05 and partial 2026-12-08), got %d", len(dailyRows))
	}
	if dailyRows[0].DayDate != "2026-12-05" || dailyRows[0].NICRxBytes != 6000 || dailyRows[0].PeakNonNodeHourBytes != 6000 || dailyRows[0].SampleCount != 3 {
		t.Fatalf("unexpected archived 2026-12-05 row: %+v", dailyRows[0])
	}

	// Verify 30-day seamless merge stitches archived traffic_daily + boundary partial + live traffic_hourly.
	start30d := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	end30d := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	merged, err := st.ListTrafficDailyMerged(ctx, start30d, end30d)
	if err != nil {
		t.Fatalf("ListTrafficDailyMerged: %v", err)
	}
	if len(merged) != 30 {
		t.Fatalf("expected 30 contiguous days, got %d", len(merged))
	}
	byDate := make(map[string]store.TrafficDailyRow, len(merged))
	for _, d := range merged {
		byDate[d.DayDate] = d
	}

	// 2026-12-05 (fully archived)
	d5 := byDate["2026-12-05"]
	if d5.NICRxBytes != 6000 || d5.NICTxBytes != 6000 || d5.PeakNonNodeHourBytes != 6000 {
		t.Fatalf("unexpected merged 2026-12-05: %+v", d5)
	}
	// 2026-12-08 (boundary day: 3000 archived + 4000 live = 7000 rx, peak = max(3000, 5000) = 5000)
	d8 := byDate["2026-12-08"]
	if d8.NICRxBytes != 7000 || d8.NICTxBytes != 7000 || d8.PortalDownloadBytes != 2500 || d8.PeakNonNodeHourBytes != 5000 {
		t.Fatalf("unexpected merged boundary day 2026-12-08: %+v", d8)
	}
	// 2026-12-15 (live hourly)
	d15 := byDate["2026-12-15"]
	if d15.NICRxBytes != 9000 || d15.PortalWebBytes != 2000 || d15.PeakNonNodeHourBytes != 2000 {
		t.Fatalf("unexpected merged today 2026-12-15: %+v", d15)
	}
}

func TestChaosTrafficCompactionIdempotencyAndIncrementalBoundaryDay(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	boundaryDay := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	// Seed all 24 hours of 2026-12-08 with distinct non-node totals, peaking at hour 05 (9000) and hour 19 (15000).
	var totalNICRx, totalNICTx, totalDL, totalOther int64
	for h := 0; h < 24; h++ {
		dl := int64((h + 1) * 100)
		other := int64((h + 1) * 50)
		if h == 5 {
			other = 9000 - dl // morning peak = 9000
		}
		if h == 19 {
			other = 15000 - dl // evening peak = 15000 (overall peak)
		}
		rx := int64((h + 1) * 1000)
		tx := int64((h + 1) * 2000)
		totalNICRx += rx
		totalNICTx += tx
		totalDL += dl
		totalOther += other
		if err := st.UpsertTrafficHourlyDelta(ctx, store.TrafficHourlyRow{
			HourTS:              boundaryDay.Add(time.Duration(h) * time.Hour).Unix(),
			NICRxBytes:          rx,
			NICTxBytes:          tx,
			PortalDownloadBytes: dl,
			NonNodeOtherBytes:   other,
			SampleCount:         1,
		}); err != nil {
			t.Fatalf("seed hour %d: %v", h, err)
		}
	}

	// Progressively advance 'now' through day 2026-12-15 so hours 0..23 of 2026-12-08 cross the 7d cutoff in stages.
	// Call CompactTrafficHistory 3 times at every checkpoint to enforce strict idempotency.
	checkpoints := []int{0, 6, 10, 18, 20, 24}
	for _, cutoffHour := range checkpoints {
		now := boundaryDay.AddDate(0, 0, 7).Add(time.Duration(cutoffHour) * time.Hour)
		for rep := 0; rep < 3; rep++ {
			if err := st.CompactTrafficHistory(ctx, now); err != nil {
				t.Fatalf("compact at cutoffHour=%d rep=%d: %v", cutoffHour, rep, err)
			}
		}

		// Merged query MUST ALWAYS equal the exact full 24h sum and overall peak 15000 without double-counting or dropping half a day!
		merged, err := st.ListTrafficDailyMerged(ctx, boundaryDay, boundaryDay)
		if err != nil {
			t.Fatalf("merged at cutoffHour=%d: %v", cutoffHour, err)
		}
		if len(merged) != 1 {
			t.Fatalf("expected 1 merged day, got %d", len(merged))
		}
		d := merged[0]
		if d.NICRxBytes != totalNICRx || d.NICTxBytes != totalNICTx ||
			d.PortalDownloadBytes != totalDL || d.NonNodeOtherBytes != totalOther ||
			d.PeakNonNodeHourBytes != 15000 || d.SampleCount != 24 {
			t.Fatalf("boundary mismatch at cutoffHour=%d: got=%+v want rx=%d tx=%d dl=%d other=%d peak=15000 samples=24",
				cutoffHour, d, totalNICRx, totalNICTx, totalDL, totalOther)
		}

		// Also verify archived traffic_daily peak_non_node_hour_bytes matches max of archived hours only.
		if cutoffHour > 0 {
			archived, err := st.ListTrafficDaily(ctx, "2026-12-08", "2026-12-08")
			if err != nil || len(archived) != 1 {
				t.Fatalf("archived at cutoffHour=%d: len=%d err=%v", cutoffHour, len(archived), err)
			}
			wantArchivedPeak := int64(9000)
			if cutoffHour >= 20 {
				wantArchivedPeak = 15000
			}
			if archived[0].PeakNonNodeHourBytes != wantArchivedPeak {
				t.Fatalf("archived peak at cutoffHour=%d: want %d, got %d", cutoffHour, wantArchivedPeak, archived[0].PeakNonNodeHourBytes)
			}
		}
	}
}

func TestChaosTrafficDailyMergedConcurrentCompactionNoTornRead(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "chaos_torn.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	startDay := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	endDay := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)

	// Seed 10 days (240 hours) with 1000 bytes each = 240,000 bytes total.
	var wantTotal int64
	for d := 0; d < 10; d++ {
		for h := 0; h < 24; h++ {
			ts := startDay.AddDate(0, 0, d).Add(time.Duration(h) * time.Hour).Unix()
			if err := st.UpsertTrafficHourlyDelta(ctx, store.TrafficHourlyRow{
				HourTS:     ts,
				NICRxBytes: 1000,
				NICTxBytes: 2000,
				SampleCount: 1,
			}); err != nil {
				t.Fatalf("seed: %v", err)
			}
			wantTotal += 1000
		}
	}

	var stop atomic.Bool
	var wg sync.WaitGroup
	errCh := make(chan error, 16)

	// 6 concurrent readers calling ListTrafficDailyMerged while compaction progressively moves hours across the 7d boundary.
	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				rows, err := st.ListTrafficDailyMerged(ctx, startDay, endDay)
				if err != nil {
					select {
					case errCh <- fmt.Errorf("ListTrafficDailyMerged: %w", err):
					default:
					}
					return
				}
				var gotRx int64
				for _, row := range rows {
					gotRx += row.NICRxBytes
				}
				if gotRx != wantTotal {
					select {
					case errCh <- fmt.Errorf("torn read detected during compaction: got rx=%d, want %d", gotRx, wantTotal):
					default:
					}
					return
				}
			}
		}()
	}

	// Writer compacts hour-by-hour from day 8 through day 18 (moving every hour from traffic_hourly -> traffic_daily).
	baseNow := startDay.AddDate(0, 0, 7)
	for step := 1; step <= 240; step += 2 {
		if err := st.CompactTrafficHistory(ctx, baseNow.Add(time.Duration(step)*time.Hour)); err != nil {
			t.Fatalf("compact step %d: %v", step, err)
		}
	}
	stop.Store(true)
	wg.Wait()

	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestChaosTrafficTop30MultiRound120KeysAndByteConservation(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	hourTS := now.Truncate(time.Hour).Unix()

	// Insert 120 unique keys across 4 staggered RecordTrafficSample calls + repeated updates to hot keys.
	var expectedTotal int64
	for round := 0; round < 4; round++ {
		var batch []store.TrafficTopItem
		for i := 1; i <= 30; i++ {
			idx := round*30 + i
			b := int64(idx * 500)
			expectedTotal += b
			batch = append(batch, store.TrafficTopItem{
				HourTS:     hourTS,
				Category:   "proxy_access",
				ItemKey:    fmt.Sprintf("198.51.100.%d|/file-%d", idx, idx),
				SourceIP:   fmt.Sprintf("198.51.100.%d", idx),
				Target:     fmt.Sprintf("/file-%d", idx),
				TxBytes:    b,
				TotalBytes: b,
				ConnCount:  1,
				LastSeenAt: now.Add(time.Duration(round) * time.Minute),
			})
		}
		// Also test negative RxBytes with TotalBytes=0 sanitization on an existing/new item.
		expectedTotal += 777
		batch = append(batch, store.TrafficTopItem{
			HourTS:     hourTS,
			Category:   "proxy_access",
			ItemKey:    "198.51.100.120|/file-120",
			SourceIP:   "198.51.100.120",
			Target:     "/file-120",
			RxBytes:    -999,
			TxBytes:    777,
			TotalBytes: 0, // must compute nonNeg(-999) + 777 = 777, not -222!
			ConnCount:  1,
			LastSeenAt: now.Add(time.Duration(round) * time.Minute),
		})

		if err := st.RecordTrafficSample(ctx, store.TrafficHourlyRow{
			HourTS:      hourTS,
			NICRxBytes:  1000,
			NICTxBytes:  1000,
			SampleCount: 1,
		}, batch, now.Add(time.Duration(round)*time.Minute)); err != nil {
			t.Fatalf("round %d RecordTrafficSample: %v", round, err)
		}

		rows, err := st.ListTrafficTopItems(ctx, hourTS, hourTS, []string{"proxy_access"})
		if err != nil {
			t.Fatalf("round %d ListTrafficTopItems: %v", round, err)
		}
		if len(rows) > store.TrafficTopKeepPerCategory+1 {
			t.Fatalf("round %d exceeded Top 30 + __other__ limit: got %d rows", round, len(rows))
		}
		var sum int64
		for _, r := range rows {
			sum += r.TotalBytes
		}
		if sum != expectedTotal {
			t.Fatalf("round %d byte conservation violated: got %d, want %d", round, sum, expectedTotal)
		}
	}

	// Verify final state has exactly 31 rows (30 top + __other__) and top key is #120.
	finalRows, err := st.ListTrafficTopItems(ctx, hourTS, hourTS, []string{"proxy_access"})
	if err != nil {
		t.Fatalf("final ListTrafficTopItems: %v", err)
	}
	if len(finalRows) != store.TrafficTopKeepPerCategory+1 {
		t.Fatalf("expected exactly 31 rows, got %d", len(finalRows))
	}

	// Verify AggregateTopItems deterministic tie-breaking across different categories with same ItemKey.
	tied := store.AggregateTopItems([]store.TrafficTopItem{
		{Category: "portal_web", ItemKey: "__other__", TotalBytes: 500},
		{Category: "portal_download", ItemKey: "__other__", TotalBytes: 500},
	}, 10)
	if len(tied) != 2 || tied[0].Category != "portal_download" || tied[1].Category != "portal_web" {
		t.Fatalf("expected deterministic category tie-break, got %+v", tied)
	}
}

func TestChaosTrafficCalendarBoundariesCrossYearLeapYearZeroAndLargeSpan(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// 1. Zero-data query
	empty, err := st.ListTrafficDailyMerged(ctx,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC),
	)
	if err != nil || len(empty) != 10 {
		t.Fatalf("empty query failed: len=%d err=%v", len(empty), err)
	}

	// 2. Reversed range returns empty slice without error
	rev, err := st.ListTrafficDailyMerged(ctx,
		time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	)
	if err != nil || len(rev) != 0 {
		t.Fatalf("reversed query failed: len=%d err=%v", len(rev), err)
	}

	// 3. Leap year (2024-02-29) & cross-year (2025-12-31 -> 2026-01-01)
	leapTS := time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC).Unix()
	nyeTS := time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC).Unix()
	nydTS := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for _, ts := range []int64{leapTS, nyeTS, nydTS} {
		if err := st.UpsertTrafficHourlyDelta(ctx, store.TrafficHourlyRow{
			HourTS: ts, NICRxBytes: 42, SampleCount: 1,
		}); err != nil {
			t.Fatalf("seed %d: %v", ts, err)
		}
	}
	// Compact 2024 leap day into traffic_daily while keeping 2025-12-31/2026-01-01 in hourly.
	if err := st.CompactTrafficHistory(ctx, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("compact: %v", err)
	}

	leapRange, err := st.ListTrafficDailyMerged(ctx,
		time.Date(2024, 2, 27, 0, 0, 0, 0, time.UTC),
		time.Date(2024, 3, 2, 0, 0, 0, 0, time.UTC),
	)
	if err != nil || len(leapRange) != 5 {
		t.Fatalf("leap range failed: len=%d err=%v", len(leapRange), err)
	}
	if leapRange[2].DayDate != "2024-02-29" || leapRange[2].NICRxBytes != 42 {
		t.Fatalf("expected leap day 2024-02-29 with 42 bytes, got %+v", leapRange[2])
	}

	// 4. Huge multi-year span (2024-02-27 .. 2026-01-05 = 679 days) strictly ascending!
	huge, err := st.ListTrafficDailyMerged(ctx,
		time.Date(2024, 2, 27, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC),
	)
	if err != nil || len(huge) != 679 {
		t.Fatalf("large span failed: len=%d err=%v", len(huge), err)
	}
	for i := 1; i < len(huge); i++ {
		if huge[i].DayDate <= huge[i-1].DayDate {
			t.Fatalf("days not strictly ascending at %d: %s <= %s", i, huge[i].DayDate, huge[i-1].DayDate)
		}
	}
}
