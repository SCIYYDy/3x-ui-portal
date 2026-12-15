package server

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
)

type trafficPieSummary struct {
	NodeManagedNICBytes   int64   `json:"node_managed_nic_bytes"`
	NodeUnmanagedNICBytes int64   `json:"node_unmanaged_nic_bytes"`
	NonNodeTotalBytes     int64   `json:"non_node_total_bytes"`
	NICTotalBytes         int64   `json:"nic_total_bytes"`
	NodeManagedRawBytes   int64   `json:"node_managed_raw_bytes"`
	NodeUnmanagedRawBytes int64   `json:"node_unmanaged_raw_bytes"`
	PortalDownloadBytes   int64   `json:"portal_download_bytes"`
	PortalWebBytes        int64   `json:"portal_web_bytes"`
	NonNodeOtherBytes     int64   `json:"non_node_other_bytes"`
	NonNodeRatio          float64 `json:"non_node_ratio"`
	Alert                 bool    `json:"alert"`
	AlertRatioPercent     int     `json:"alert_ratio_percent"`
	AlertMinMB            int     `json:"alert_min_mb"`
}

type trafficSeriesPoint struct {
	TS                    int64   `json:"ts"`
	Label                 string  `json:"label"`
	DayDate               string  `json:"day_date,omitempty"`
	NICRxBytes            int64   `json:"nic_rx_bytes"`
	NICTxBytes            int64   `json:"nic_tx_bytes"`
	NICTotalBytes         int64   `json:"nic_total_bytes"`
	NodeManagedRawBytes   int64   `json:"node_managed_raw_bytes"`
	NodeManagedNICBytes   int64   `json:"node_managed_nic_bytes"`
	NodeUnmanagedRawBytes int64   `json:"node_unmanaged_raw_bytes"`
	NodeUnmanagedNICBytes int64   `json:"node_unmanaged_nic_bytes"`
	PortalDownloadBytes   int64   `json:"portal_download_bytes"`
	PortalWebBytes        int64   `json:"portal_web_bytes"`
	NonNodeOtherBytes     int64   `json:"non_node_other_bytes"`
	NonNodeTotalBytes     int64   `json:"non_node_total_bytes"`
	NonNodeRatio          float64 `json:"non_node_ratio"`
	PeakNonNodeHourBytes  int64   `json:"peak_non_node_hour_bytes,omitempty"`
	SampleCount           int64   `json:"sample_count"`
}

type trafficTopItemDTO struct {
	Rank       int       `json:"rank"`
	Category   string    `json:"category"`
	Categories []string  `json:"categories,omitempty"`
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
	ShareRatio float64   `json:"share_ratio"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

func computeBucketMetrics(
	nicRx, nicTx, managedUp, managedDown, unmanagedUp, unmanagedDown, portalDL, portalWeb, storedNonNodeOther int64,
	nicFactor float64,
) (nicTotal, managedRaw, managedNIC, unmanagedRaw, unmanagedNIC, nonNodeOther, nonNodeTotal int64, nonNodeRatio float64) {
	nicTotal = nicRx + nicTx
	managedRaw = managedUp + managedDown
	unmanagedRaw = unmanagedUp + unmanagedDown
	managedNIC = int64(math.Round(float64(managedRaw) * nicFactor))
	unmanagedNIC = int64(math.Round(float64(unmanagedRaw) * nicFactor))

	if nicTotal > 0 {
		nonNodeOther = nicTotal - managedNIC - unmanagedNIC - portalDL - portalWeb
		if nonNodeOther < 0 {
			nonNodeOther = 0
		}
	} else {
		nonNodeOther = storedNonNodeOther
		if nonNodeOther < 0 {
			nonNodeOther = 0
		}
	}

	nonNodeTotal = portalDL + portalWeb + nonNodeOther
	denom := nicTotal
	if denom <= 0 {
		denom = managedNIC + unmanagedNIC + nonNodeTotal
	}
	if denom > 0 {
		nonNodeRatio = float64(nonNodeTotal) / float64(denom)
		if nonNodeRatio > 1 {
			nonNodeRatio = 1
		}
		nonNodeRatio = math.Round(nonNodeRatio*10000) / 10000
	}
	return
}

func (s *Server) handleAdminTrafficSummary(w http.ResponseWriter, r *http.Request) {
	rangeKey := strings.TrimSpace(r.URL.Query().Get("range"))
	if rangeKey == "" {
		rangeKey = "24h"
	}
	switch rangeKey {
	case "24h", "7d", "30d", "90d":
	default:
		writeError(w, http.StatusBadRequest, "无效的 range 参数，仅支持 24h、7d、30d、90d")
		return
	}

	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}
	nicFactor := settings.TrafficNICFactor
	if math.IsNaN(nicFactor) || math.IsInf(nicFactor, 0) || nicFactor < 1.0 || nicFactor > 4.0 {
		nicFactor = 2.0
	}

	now := s.nowFunc().UTC()
	pie := trafficPieSummary{
		AlertRatioPercent: settings.TrafficAlertRatioPercent,
		AlertMinMB:        settings.TrafficAlertMinMB,
	}

	var series []trafficSeriesPoint
	granularity := "hour"

	if rangeKey == "24h" || rangeKey == "7d" {
		hours := 24
		if rangeKey == "7d" {
			hours = 7 * 24
		}
		endHour := now.Truncate(time.Hour)
		startHour := endHour.Add(-time.Duration(hours-1) * time.Hour)

		rows, err := s.store.ListTrafficHourly(r.Context(), startHour.Unix(), endHour.Unix())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "读取小时流量统计失败")
			return
		}
		byHour := make(map[int64]store.TrafficHourlyRow, len(rows))
		for _, row := range rows {
			byHour[row.HourTS] = row
		}

		series = make([]trafficSeriesPoint, 0, hours)
		for i := 0; i < hours; i++ {
			t := startHour.Add(time.Duration(i) * time.Hour)
			ts := t.Unix()
			h := byHour[ts]
			nicTotal, mRaw, mNIC, uRaw, uNIC, nnOther, nnTotal, nnRatio := computeBucketMetrics(
				h.NICRxBytes, h.NICTxBytes,
				h.NodeManagedUpBytes, h.NodeManagedDownBytes,
				h.NodeUnmanagedUpBytes, h.NodeUnmanagedDownBytes,
				h.PortalDownloadBytes, h.PortalWebBytes, h.NonNodeOtherBytes,
				nicFactor,
			)

			label := t.Format("15:00")
			if rangeKey == "7d" {
				label = t.Format("01-02 15:00")
			}

			series = append(series, trafficSeriesPoint{
				TS:                    ts,
				Label:                 label,
				DayDate:               t.Format("2006-01-02"),
				NICRxBytes:            h.NICRxBytes,
				NICTxBytes:            h.NICTxBytes,
				NICTotalBytes:         nicTotal,
				NodeManagedRawBytes:   mRaw,
				NodeManagedNICBytes:   mNIC,
				NodeUnmanagedRawBytes: uRaw,
				NodeUnmanagedNICBytes: uNIC,
				PortalDownloadBytes:   h.PortalDownloadBytes,
				PortalWebBytes:        h.PortalWebBytes,
				NonNodeOtherBytes:     nnOther,
				NonNodeTotalBytes:     nnTotal,
				NonNodeRatio:          nnRatio,
				SampleCount:           h.SampleCount,
			})

			pie.NICTotalBytes += nicTotal
			pie.NodeManagedRawBytes += mRaw
			pie.NodeManagedNICBytes += mNIC
			pie.NodeUnmanagedRawBytes += uRaw
			pie.NodeUnmanagedNICBytes += uNIC
			pie.PortalDownloadBytes += h.PortalDownloadBytes
			pie.PortalWebBytes += h.PortalWebBytes
			pie.NonNodeOtherBytes += nnOther
			pie.NonNodeTotalBytes += nnTotal
		}
	} else {
		granularity = "day"
		days := 30
		if rangeKey == "90d" {
			days = 90
		}
		endDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		startDay := endDay.AddDate(0, 0, -(days - 1))

		rows, err := s.store.ListTrafficDailyMerged(r.Context(), startDay, endDay)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "读取按日流量统计失败")
			return
		}

		series = make([]trafficSeriesPoint, 0, len(rows))
		for _, d := range rows {
			dayTime, _ := time.Parse("2006-01-02", d.DayDate)
			nicTotal, mRaw, mNIC, uRaw, uNIC, nnOther, nnTotal, nnRatio := computeBucketMetrics(
				d.NICRxBytes, d.NICTxBytes,
				d.NodeManagedUpBytes, d.NodeManagedDownBytes,
				d.NodeUnmanagedUpBytes, d.NodeUnmanagedDownBytes,
				d.PortalDownloadBytes, d.PortalWebBytes, d.NonNodeOtherBytes,
				nicFactor,
			)

			series = append(series, trafficSeriesPoint{
				TS:                    dayTime.Unix(),
				Label:                 dayTime.Format("01-02"),
				DayDate:               d.DayDate,
				NICRxBytes:            d.NICRxBytes,
				NICTxBytes:            d.NICTxBytes,
				NICTotalBytes:         nicTotal,
				NodeManagedRawBytes:   mRaw,
				NodeManagedNICBytes:   mNIC,
				NodeUnmanagedRawBytes: uRaw,
				NodeUnmanagedNICBytes: uNIC,
				PortalDownloadBytes:   d.PortalDownloadBytes,
				PortalWebBytes:        d.PortalWebBytes,
				NonNodeOtherBytes:     nnOther,
				NonNodeTotalBytes:     nnTotal,
				NonNodeRatio:          nnRatio,
				PeakNonNodeHourBytes:  d.PeakNonNodeHourBytes,
				SampleCount:           d.SampleCount,
			})

			pie.NICTotalBytes += nicTotal
			pie.NodeManagedRawBytes += mRaw
			pie.NodeManagedNICBytes += mNIC
			pie.NodeUnmanagedRawBytes += uRaw
			pie.NodeUnmanagedNICBytes += uNIC
			pie.PortalDownloadBytes += d.PortalDownloadBytes
			pie.PortalWebBytes += d.PortalWebBytes
			pie.NonNodeOtherBytes += nnOther
			pie.NonNodeTotalBytes += nnTotal
		}
	}

	pieDenom := pie.NICTotalBytes
	if pieDenom <= 0 {
		pieDenom = pie.NodeManagedNICBytes + pie.NodeUnmanagedNICBytes + pie.NonNodeTotalBytes
	}
	if pieDenom > 0 {
		ratio := float64(pie.NonNodeTotalBytes) / float64(pieDenom)
		if ratio > 1 {
			ratio = 1
		}
		pie.NonNodeRatio = math.Round(ratio*10000) / 10000
	}
	alertMinBytes := int64(settings.TrafficAlertMinMB) * 1024 * 1024
	if pie.NonNodeTotalBytes > 0 && pie.NonNodeTotalBytes >= alertMinBytes &&
		math.Round(pie.NonNodeRatio*10000) >= float64(settings.TrafficAlertRatioPercent)*100 {
		pie.Alert = true
	}

	var collectorStatus traffic.CollectorStatus
	if s.traffic != nil {
		collectorStatus = s.traffic.Status(r.Context())
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"range":       rangeKey,
		"granularity": granularity,
		"nic_factor":  nicFactor,
		"pie":         pie,
		"series":      series,
		"collector":   collectorStatus,
	})
}

func (s *Server) handleAdminTrafficNonNodeTop(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rangeKey := strings.TrimSpace(q.Get("range"))
	if rangeKey == "" {
		rangeKey = "24h"
	}
	detailClamped := false
	switch rangeKey {
	case "24h", "7d":
	case "30d", "90d":
		rangeKey = "7d"
		detailClamped = true
	default:
		writeError(w, http.StatusBadRequest, "无效的 range 参数，支持 24h、7d")
		return
	}

	categoryParam := strings.TrimSpace(q.Get("category"))
	if categoryParam == "" {
		categoryParam = "all"
	}

	validCats := map[string]bool{
		traffic.CategoryUnmanagedInbound: true,
		traffic.CategoryPortalDownload:   true,
		traffic.CategoryPortalWeb:        true,
		traffic.CategoryProxyAccess:      true,
		traffic.CategoryHostConntrack:    true,
	}

	var filterCats []string
	if categoryParam != "all" && categoryParam != "source_ip" {
		for _, part := range strings.Split(categoryParam, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			if !validCats[p] {
				writeError(w, http.StatusBadRequest, "无效的 category 参数: "+p)
				return
			}
			filterCats = append(filterCats, p)
		}
		if len(filterCats) == 0 {
			writeError(w, http.StatusBadRequest, "无效的 category 参数")
			return
		}
	}

	limit := 30
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "无效的 limit 参数")
			return
		}
		if n > 100 {
			n = 100
		}
		limit = n
	}

	now := s.nowFunc().UTC()
	var startHourTS, endHourTS int64
	var selectedHourTS int64
	if rawHour := strings.TrimSpace(q.Get("hour_ts")); rawHour != "" {
		ts, err := strconv.ParseInt(rawHour, 10, 64)
		if err != nil || ts <= 0 {
			writeError(w, http.StatusBadRequest, "无效的 hour_ts 参数")
			return
		}
		selectedHourTS = (ts / 3600) * 3600
		startHourTS = selectedHourTS
		endHourTS = selectedHourTS
	} else {
		hours := 24
		if rangeKey == "7d" {
			hours = 7 * 24
		}
		endHour := now.Truncate(time.Hour)
		startHour := endHour.Add(-time.Duration(hours-1) * time.Hour)
		startHourTS = startHour.Unix()
		endHourTS = endHour.Unix()
	}

	settings, err := s.store.GetSiteSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		return
	}
	nicFactor := settings.TrafficNICFactor
	if math.IsNaN(nicFactor) || math.IsInf(nicFactor, 0) || nicFactor < 1.0 || nicFactor > 4.0 {
		nicFactor = 2.0
	}

	hourlyRows, err := s.store.ListTrafficHourly(r.Context(), startHourTS, endHourTS)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取小时汇总失败")
		return
	}

	var (
		nicTotalBytes      int64
		portalDownload     int64
		portalWeb          int64
		nonNodeOther       int64
		nonNodeTotal       int64
		unmanagedRawBytes  int64
		unmanagedNICBytes  int64
	)
	for _, h := range hourlyRows {
		nt, _, _, uRaw, uNIC, nnOther, nnTotal, _ := computeBucketMetrics(
			h.NICRxBytes, h.NICTxBytes,
			h.NodeManagedUpBytes, h.NodeManagedDownBytes,
			h.NodeUnmanagedUpBytes, h.NodeUnmanagedDownBytes,
			h.PortalDownloadBytes, h.PortalWebBytes, h.NonNodeOtherBytes,
			nicFactor,
		)
		nicTotalBytes += nt
		portalDownload += h.PortalDownloadBytes
		portalWeb += h.PortalWebBytes
		nonNodeOther += nnOther
		nonNodeTotal += nnTotal
		unmanagedRawBytes += uRaw
		unmanagedNICBytes += uNIC
	}

	allItems, err := s.store.ListTrafficTopItems(r.Context(), startHourTS, endHourTS, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取非节点明细失败")
		return
	}

	var proxyAccessTotal, conntrackTotal int64
	for _, it := range allItems {
		switch it.Category {
		case traffic.CategoryProxyAccess:
			proxyAccessTotal += it.TotalBytes
		case traffic.CategoryHostConntrack:
			conntrackTotal += it.TotalBytes
		}
	}

	portalKnown := portalDownload + portalWeb
	extraProxy := proxyAccessTotal - portalKnown
	if extraProxy < 0 {
		extraProxy = 0
	}
	extraAttributed := conntrackTotal + extraProxy
	if extraAttributed > nonNodeOther {
		extraAttributed = nonNodeOther
	}
	attributedBytes := portalKnown + extraAttributed
	if attributedBytes > nonNodeTotal {
		attributedBytes = nonNodeTotal
	}
	unattributedBytes := nonNodeTotal - attributedBytes
	if unattributedBytes < 0 {
		unattributedBytes = 0
	}

	var items []trafficTopItemDTO
	shareDenom := nonNodeTotal
	if categoryParam == traffic.CategoryUnmanagedInbound {
		shareDenom = unmanagedRawBytes
	}

	if categoryParam == "source_ip" {
		items = aggregateBySourceIP(allItems, limit, shareDenom)
	} else {
		var filtered []store.TrafficTopItem
		if categoryParam == "all" {
			filtered = allItems
		} else {
			want := make(map[string]bool, len(filterCats))
			for _, c := range filterCats {
				want[c] = true
			}
			for _, it := range allItems {
				if want[it.Category] {
					filtered = append(filtered, it)
				}
			}
		}
		agg := store.AggregateTopItems(filtered, limit)
		items = make([]trafficTopItemDTO, 0, len(agg))
		if shareDenom <= 0 {
			for _, it := range agg {
				shareDenom += it.TotalBytes
			}
		}
		for i, it := range agg {
			var share float64
			if shareDenom > 0 {
				share = float64(it.TotalBytes) / float64(shareDenom)
				if share > 1 {
					share = 1
				}
				share = math.Round(share*10000) / 10000
			}
			items = append(items, trafficTopItemDTO{
				Rank:       i + 1,
				Category:   it.Category,
				ItemKey:    it.ItemKey,
				SourceIP:   it.SourceIP,
				DstPort:    it.DstPort,
				Proto:      it.Proto,
				Actor:      it.Actor,
				Target:     it.Target,
				RxBytes:    it.RxBytes,
				TxBytes:    it.TxBytes,
				TotalBytes: it.TotalBytes,
				ConnCount:  it.ConnCount,
				ShareRatio: share,
				LastSeenAt: it.LastSeenAt,
			})
		}
	}

	var collectorStatus traffic.CollectorStatus
	if s.traffic != nil {
		collectorStatus = s.traffic.Status(r.Context())
	}

	var attributedRatio float64
	if nonNodeTotal > 0 {
		attributedRatio = math.Round((float64(attributedBytes)/float64(nonNodeTotal))*10000) / 10000
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"range":                  rangeKey,
		"detail_clamped_7d":      detailClamped,
		"hour_ts":                selectedHourTS,
		"start_hour_ts":          startHourTS,
		"end_hour_ts":            endHourTS,
		"category":               categoryParam,
		"nic_total_bytes":        nicTotalBytes,
		"non_node_total_bytes":   nonNodeTotal,
		"portal_download_bytes":  portalDownload,
		"portal_web_bytes":       portalWeb,
		"non_node_other_bytes":   nonNodeOther,
		"attributed_bytes":       attributedBytes,
		"attributed_ratio":       attributedRatio,
		"unattributed_bytes":     unattributedBytes,
		"unmanaged_raw_bytes":    unmanagedRawBytes,
		"unmanaged_nic_bytes":    unmanagedNICBytes,
		"items":                  items,
		"collector":              collectorStatus,
	})
}

func aggregateBySourceIP(rows []store.TrafficTopItem, limit int, shareDenom int64) []trafficTopItemDTO {
	type ipAcc struct {
		ip         string
		rxBytes    int64
		txBytes    int64
		totalBytes int64
		connCount  int64
		lastSeen   time.Time
		dstPort    int
		proto      string
		cats       map[string]bool
		actors     map[string]bool
		targets    map[string]bool
	}
	byIP := make(map[string]*ipAcc)
	for _, it := range rows {
		ip := strings.TrimSpace(it.SourceIP)
		if ip == "" {
			continue
		}
		acc, ok := byIP[ip]
		if !ok {
			acc = &ipAcc{
				ip:      ip,
				cats:    make(map[string]bool),
				actors:  make(map[string]bool),
				targets: make(map[string]bool),
			}
			byIP[ip] = acc
		}
		acc.rxBytes += it.RxBytes
		acc.txBytes += it.TxBytes
		acc.totalBytes += it.TotalBytes
		acc.connCount += it.ConnCount
		if it.LastSeenAt.After(acc.lastSeen) {
			acc.lastSeen = it.LastSeenAt
		}
		if acc.dstPort == 0 && it.DstPort > 0 {
			acc.dstPort = it.DstPort
		}
		if acc.proto == "" && it.Proto != "" {
			acc.proto = it.Proto
		}
		if it.Category != "" {
			acc.cats[it.Category] = true
		}
		if strings.TrimSpace(it.Actor) != "" {
			acc.actors[strings.TrimSpace(it.Actor)] = true
		}
		if strings.TrimSpace(it.Target) != "" {
			acc.targets[strings.TrimSpace(it.Target)] = true
		}
	}

	list := make([]*ipAcc, 0, len(byIP))
	var sumTotal int64
	for _, v := range byIP {
		list = append(list, v)
		sumTotal += v.totalBytes
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].totalBytes != list[j].totalBytes {
			return list[i].totalBytes > list[j].totalBytes
		}
		return list[i].ip < list[j].ip
	})
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	if shareDenom <= 0 {
		shareDenom = sumTotal
	}

	out := make([]trafficTopItemDTO, 0, len(list))
	for i, acc := range list {
		cats := sortedKeys(acc.cats, 5)
		actors := sortedKeys(acc.actors, 4)
		targets := sortedKeys(acc.targets, 4)
		var share float64
		if shareDenom > 0 {
			share = float64(acc.totalBytes) / float64(shareDenom)
			if share > 1 {
				share = 1
			}
			share = math.Round(share*10000) / 10000
		}
		out = append(out, trafficTopItemDTO{
			Rank:       i + 1,
			Category:   "source_ip",
			Categories: cats,
			ItemKey:    acc.ip,
			SourceIP:   acc.ip,
			DstPort:    acc.dstPort,
			Proto:      acc.proto,
			Actor:      strings.Join(actors, ", "),
			Target:     strings.Join(targets, " · "),
			RxBytes:    acc.rxBytes,
			TxBytes:    acc.txBytes,
			TotalBytes: acc.totalBytes,
			ConnCount:  acc.connCount,
			ShareRatio: share,
			LastSeenAt: acc.lastSeen,
		})
	}
	return out
}

func sortedKeys(m map[string]bool, max int) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	if max > 0 && len(out) > max {
		out = append(out[:max], "...")
	}
	return out
}

func (s *Server) handleAdminTrafficSample(w http.ResponseWriter, r *http.Request) {
	if s.traffic == nil {
		writeError(w, http.StatusServiceUnavailable, "流量采集器未初始化")
		return
	}
	res, err := s.traffic.ManualSample(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "执行流量采样失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
