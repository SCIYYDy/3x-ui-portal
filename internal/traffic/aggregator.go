package traffic

import (
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

const (
	CategoryUnmanagedInbound = "unmanaged_inbound"
	CategoryPortalDownload   = "portal_download"
	CategoryPortalWeb        = "portal_web"
	CategoryProxyAccess      = "proxy_access"
	CategoryHostConntrack    = "host_conntrack"

	OverflowItemKey  = "__overflow__"
	DefaultMaxKeys   = 2000
	NICSourceXUI     = "3x-ui"
	NICSourceProcDev = "proc_net_dev"
	NICSourceUnavail = "unavailable"
)

// TopItemDelta represents an incremental traffic observation for memory aggregation.
type TopItemDelta struct {
	Category   string
	ItemKey    string
	SourceIP   string
	DstPort    int
	Proto      string
	Actor      string
	Target     string
	RxBytes    int64
	TxBytes    int64
	TotalBytes int64
	ConnCount  int64
	SeenAt     time.Time
}

type bucketKey struct {
	category string
	itemKey  string
}

// BucketAggregator maintains an in-memory per-cycle aggregation map with a strict
// hard key cap (default 2,000) to protect memory under high-cardinality scans/DDoS.
// Overflow keys are folded into (category, "__overflow__") without losing byte totals.
type BucketAggregator struct {
	mu      sync.Mutex
	maxKeys int
	items   map[bucketKey]*store.TrafficTopItem
}

func NewBucketAggregator(maxKeys int) *BucketAggregator {
	if maxKeys <= 0 {
		maxKeys = DefaultMaxKeys
	}
	return &BucketAggregator{
		maxKeys: maxKeys,
		items:   make(map[bucketKey]*store.TrafficTopItem),
	}
}

func (a *BucketAggregator) MaxKeys() int {
	return a.maxKeys
}

func (a *BucketAggregator) Len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.items)
}

func (a *BucketAggregator) Record(d TopItemDelta) {
	if d.Category == "" || d.ItemKey == "" {
		return
	}
	if d.RxBytes < 0 {
		d.RxBytes = 0
	}
	if d.TxBytes < 0 {
		d.TxBytes = 0
	}
	total := d.TotalBytes
	if total <= 0 {
		total = satAddInt64(d.RxBytes, d.TxBytes)
	}
	if total <= 0 && d.ConnCount <= 0 {
		return
	}
	conn := d.ConnCount
	if conn <= 0 {
		conn = 1
	}
	seen := d.SeenAt
	if seen.IsZero() {
		seen = time.Now().UTC()
	} else {
		seen = seen.UTC()
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	k := bucketKey{category: d.Category, itemKey: d.ItemKey}
	if existing, ok := a.items[k]; ok {
		existing.RxBytes = satAddInt64(existing.RxBytes, d.RxBytes)
		existing.TxBytes = satAddInt64(existing.TxBytes, d.TxBytes)
		existing.TotalBytes = satAddInt64(existing.TotalBytes, total)
		existing.ConnCount = satAddInt64(existing.ConnCount, conn)
		if seen.After(existing.LastSeenAt) {
			existing.LastSeenAt = seen
		}
		if existing.Actor == "" && d.Actor != "" {
			existing.Actor = d.Actor
		}
		if existing.Target == "" && d.Target != "" {
			existing.Target = d.Target
		}
		if existing.SourceIP == "" && d.SourceIP != "" {
			existing.SourceIP = d.SourceIP
		}
		return
	}

	// Enforce strict key ceiling across all categories to prevent unbounded memory growth.
	// Reserve overflow buckets per category so byte accounting stays exact even under flood.
	if len(a.items) >= a.maxKeys {
		ovKey := bucketKey{category: d.Category, itemKey: OverflowItemKey}
		if ov, ok := a.items[ovKey]; ok {
			ov.RxBytes = satAddInt64(ov.RxBytes, d.RxBytes)
			ov.TxBytes = satAddInt64(ov.TxBytes, d.TxBytes)
			ov.TotalBytes = satAddInt64(ov.TotalBytes, total)
			ov.ConnCount = satAddInt64(ov.ConnCount, conn)
			if seen.After(ov.LastSeenAt) {
				ov.LastSeenAt = seen
			}
			return
		}
		a.items[ovKey] = &store.TrafficTopItem{
			Category:   d.Category,
			ItemKey:    OverflowItemKey,
			Target:     "高基数来源溢出合并",
			RxBytes:    d.RxBytes,
			TxBytes:    d.TxBytes,
			TotalBytes: total,
			ConnCount:  conn,
			LastSeenAt: seen,
		}
		return
	}

	a.items[k] = &store.TrafficTopItem{
		Category:   d.Category,
		ItemKey:    d.ItemKey,
		SourceIP:   d.SourceIP,
		DstPort:    d.DstPort,
		Proto:      d.Proto,
		Actor:      d.Actor,
		Target:     d.Target,
		RxBytes:    d.RxBytes,
		TxBytes:    d.TxBytes,
		TotalBytes: total,
		ConnCount:  conn,
		LastSeenAt: seen,
	}
}

// Drain atomically snapshots and clears the in-memory aggregation table.
func (a *BucketAggregator) Drain() []store.TrafficTopItem {
	a.mu.Lock()
	old := a.items
	a.items = make(map[bucketKey]*store.TrafficTopItem)
	a.mu.Unlock()

	if len(old) == 0 {
		return nil
	}
	out := make([]store.TrafficTopItem, 0, len(old))
	for _, it := range old {
		out = append(out, *it)
	}
	return out
}
