package traffic

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type mockTrafficXUI struct {
	mu       sync.Mutex
	nicRx    int64
	nicTx    int64
	inbounds []xui.Inbound
}

func (m *mockTrafficXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/panel/api/server/status":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj": map[string]any{
				"netTraffic": map[string]any{
					"recv": m.nicRx,
					"sent": m.nicTx,
				},
			},
		})
	case "/panel/api/inbounds/list":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj":     m.inbounds,
		})
	default:
		http.NotFound(w, r)
	}
}

func TestCollectorBaselineResetRebootRateCoexistenceAndUnmanaged(t *testing.T) {
	const MB int64 = 1024 * 1024

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mockXUI := &mockTrafficXUI{
		nicRx: 1000 * MB,
		nicTx: 1000 * MB,
		inbounds: []xui.Inbound{
			{
				ID:       1,
				Remark:   "MainNode",
				Protocol: "vless",
				Port:     443,
				Enable:   true,
				ClientStats: []xui.ClientTraffic{
					{InboundID: 1, Email: "alice-in1", Enable: true, Up: 10 * MB, Down: 40 * MB},
					{InboundID: 1, Email: "shadow-private", Enable: true, Up: 5 * MB, Down: 5 * MB},
				},
			},
			{
				ID:       2,
				Remark:   "PrivateSocks",
				Protocol: "socks",
				Port:     10808,
				Enable:   true,
				Up:       2 * MB,
				Down:     3 * MB,
			},
		},
	}
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	ctx := context.Background()
	settings := store.DefaultSiteSettings()
	settings.TrafficNICFactor = 2.0
	settings.XUI = model.XUIConfig{
		BaseURL:    xuiTS.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "tok",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	// Stage A coexistence: create a 2.0x billed plan and assign alice to it.
	plan, err := st.CreatePlan(ctx, model.Plan{
		Name:           "2x倍率套餐",
		TrafficLimitGB: 100,
		TrafficRate:    2.0,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "MainNode"},
		},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	user, err := st.CreateUser(ctx, model.User{
		Username:            "alice",
		PasswordHash:        "hash",
		Role:                model.RoleMember,
		Status:              model.UserStatusActive,
		PlanID:              &plan.ID,
		SubToken:            "sub-alice",
		ClientUUID:          "uuid-alice",
		XUIEmail:            "alice",
		RawTrafficUpBytes:   10 * MB,
		RawTrafficDownBytes: 40 * MB,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	col := New(st, config.Config{TrafficSampleInterval: 300 * time.Second, ConntrackMode: "off"}, nil)
	col.SetNowFunc(func() time.Time { return now })

	// 1. First sample: baseline only (NO false spike!)
	rep1, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 1: %v", err)
	}
	if !rep1.BaselineOnly || rep1.NICRxDeltaBytes != 0 || rep1.NodeManagedUpDelta != 0 || rep1.NodeUnmanagedUpDelta != 0 {
		t.Fatalf("expected baseline-only zero deltas, got %+v", rep1)
	}

	// 2. Normal traffic increment:
	// - Alice uses +20MB up, +80MB down = 100MB RAW.
	//   Under Stage A 2.0x plan billing, syncer bills Alice 200MB.
	//   Under Stage B NIC reconciliation (nic_factor=2.0), NIC cost MUST be 100MB * 2.0 = 200MB (NOT 200MB * 2.0 = 400MB!).
	// - shadow-private (unmanaged client on inbound 1) uses +5MB up, +15MB down = 20MB raw -> 40MB NIC.
	// - PrivateSocks (unmanaged inbound 2 with no clientStats) uses +5MB up, +5MB down = 10MB raw -> 20MB NIC.
	// - Portal download delivers 30MB; Portal web delivers 10MB.
	// - Host NIC delta: +180MB rx, +180MB tx = 360MB total.
	//   Expected non_node_other = 360 - 200 (managed NIC) - 60 (unmanaged NIC) - 30 (portal_dl) - 10 (portal_web) = 60MB!
	now = now.Add(5 * time.Minute)
	mockXUI.mu.Lock()
	mockXUI.nicRx += 180 * MB
	mockXUI.nicTx += 180 * MB
	mockXUI.inbounds[0].ClientStats[0].Up += 20 * MB
	mockXUI.inbounds[0].ClientStats[0].Down += 80 * MB
	mockXUI.inbounds[0].ClientStats[1].Up += 5 * MB
	mockXUI.inbounds[0].ClientStats[1].Down += 15 * MB
	mockXUI.inbounds[1].Up += 5 * MB
	mockXUI.inbounds[1].Down += 5 * MB
	mockXUI.mu.Unlock()

	// Run Stage A syncer to confirm Alice is billed 200MB (2.0x) while NIC uses raw 100MB!
	sy := syncer.New(st, time.Minute, nil)
	if _, err := sy.SyncOnce(ctx, now); err != nil {
		t.Fatalf("syncer SyncOnce: %v", err)
	}
	updatedAlice, err := st.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("get alice: %v", err)
	}
	if updatedAlice.TrafficUsedBytes != 200*MB {
		t.Fatalf("expected Stage A 2.0x billed traffic=200MB, got %d", updatedAlice.TrafficUsedBytes)
	}

	col.RecordHTTP(CategoryPortalDownload, "198.51.100.7", "alice", "clash.dmg #1", 0, 30*MB)
	col.RecordHTTP(CategoryPortalWeb, "198.51.100.7", "alice", "/sub", 0, 10*MB)

	rep2, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 2: %v", err)
	}
	if rep2.NodeManagedUpDelta != 20*MB || rep2.NodeManagedDownDelta != 80*MB {
		t.Fatalf("managed raw delta must ignore 2.0x plan rate (want 20MB/80MB), got %d/%d", rep2.NodeManagedUpDelta, rep2.NodeManagedDownDelta)
	}
	if rep2.NodeUnmanagedUpDelta != 10*MB || rep2.NodeUnmanagedDownDelta != 20*MB {
		t.Fatalf("unexpected unmanaged raw delta: %d/%d", rep2.NodeUnmanagedUpDelta, rep2.NodeUnmanagedDownDelta)
	}
	if rep2.PortalDownloadDelta != 30*MB || rep2.PortalWebDelta != 10*MB {
		t.Fatalf("unexpected portal HTTP deltas: dl=%d web=%d", rep2.PortalDownloadDelta, rep2.PortalWebDelta)
	}
	if rep2.NonNodeOtherDelta != 60*MB {
		t.Fatalf("expected non_node_other=60MB (360-200-60-30-10), got %dMB", rep2.NonNodeOtherDelta/MB)
	}

	// Verify unmanaged_inbound top items recorded both private client & unmanaged inbound.
	hourTS := now.Truncate(time.Hour).Unix()
	unmanagedTop, err := st.ListTrafficTopItems(ctx, hourTS, hourTS, []string{CategoryUnmanagedInbound})
	if err != nil {
		t.Fatalf("list unmanaged top: %v", err)
	}
	if len(unmanagedTop) != 2 {
		t.Fatalf("expected 2 unmanaged_inbound top items, got %d: %+v", len(unmanagedTop), unmanagedTop)
	}

	// 3. Host reboot (NIC counter drops to 10MB < prev 1180MB) AND inbound client traffic reset (alice drops to 4MB < prev 30MB).
	// Spec: NIC drop -> delta 0 & rebuild baseline; inbound/client drop -> delta cur (4MB up, 6MB down), never negative/spike!
	now = now.Add(5 * time.Minute)
	mockXUI.mu.Lock()
	mockXUI.nicRx = 10 * MB
	mockXUI.nicTx = 10 * MB
	mockXUI.inbounds[0].ClientStats[0].Up = 4 * MB
	mockXUI.inbounds[0].ClientStats[0].Down = 6 * MB
	mockXUI.mu.Unlock()

	rep3, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 3: %v", err)
	}
	if rep3.NICRxDeltaBytes != 0 || rep3.NICTxDeltaBytes != 0 {
		t.Fatalf("expected NIC reset delta=0, got rx=%d tx=%d", rep3.NICRxDeltaBytes, rep3.NICTxDeltaBytes)
	}
	if rep3.NodeManagedUpDelta != 4*MB || rep3.NodeManagedDownDelta != 6*MB {
		t.Fatalf("expected client reset delta=cur (4MB/6MB), got %d/%d", rep3.NodeManagedUpDelta, rep3.NodeManagedDownDelta)
	}
	if rep3.NonNodeOtherDelta != 0 {
		t.Fatalf("expected non_node_other clamped to 0, got %d", rep3.NonNodeOtherDelta)
	}

	// 4. Subsequent increment after reboot baseline should work normally (+50MB rx/tx).
	now = now.Add(5 * time.Minute)
	mockXUI.mu.Lock()
	mockXUI.nicRx += 50 * MB
	mockXUI.nicTx += 50 * MB
	mockXUI.mu.Unlock()

	rep4, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 4: %v", err)
	}
	if rep4.NICRxDeltaBytes != 50*MB || rep4.NICTxDeltaBytes != 50*MB || rep4.NonNodeOtherDelta != 100*MB {
		t.Fatalf("unexpected post-reboot delta: %+v", rep4)
	}
}

func TestAccessLogTailerNginxCaddyRotationAndTruncation(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "access.log")

	line1 := `203.0.113.10 - - [15/Dec/2026:12:00:00 +0800] "GET /downloads/app.exe?v=2 HTTP/2.0" 200 1048576 "-" "curl/8.0"` + "\n"
	line2 := `{"request":{"remote_ip":"10.0.0.1","uri":"/sub/super-secret-token-xyz?format=clash","headers":{"Cf-Connecting-Ip":["198.51.100.88"]}},"size":4096,"status":200}` + "\n"

	if err := os.WriteFile(logPath, []byte(line1+line2), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}

	tailer := NewAccessLogTailer(logPath)
	agg := NewBucketAggregator(100)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	n, err := tailer.ScanInto(agg, now)
	if err != nil || n != 2 {
		t.Fatalf("scan 1: n=%d err=%v", n, err)
	}
	items := agg.Drain()
	if len(items) != 2 {
		t.Fatalf("expected 2 parsed items, got %d: %+v", len(items), items)
	}

	var sawNginx, sawCaddy bool
	for _, it := range items {
		if it.SourceIP == "203.0.113.10" && it.Target == "/downloads/app.exe" && it.TxBytes == 1048576 {
			sawNginx = true
		}
		// Ensure /sub/<token> was sanitized to /sub!
		if it.SourceIP == "198.51.100.88" && it.Target == "/sub" && it.TxBytes == 4096 {
			sawCaddy = true
		}
	}
	if !sawNginx || !sawCaddy {
		t.Fatalf("expected both Nginx and sanitized Caddy entries, got %+v", items)
	}

	// Second scan without new data reads 0 lines.
	n, err = tailer.ScanInto(agg, now)
	if err != nil || n != 0 {
		t.Fatalf("scan 2 expected 0 lines, got n=%d err=%v", n, err)
	}

	// Log rotation: replace file with new inode + new line.
	rotatedPath := filepath.Join(dir, "access.log.1")
	if err := os.Rename(logPath, rotatedPath); err != nil {
		t.Fatalf("rename log: %v", err)
	}
	line3 := `192.0.2.55 - - [15/Dec/2026:12:05:00 +0800] "GET /big.iso HTTP/1.1" 200 2097152 "-" "wget"` + "\n"
	if err := os.WriteFile(logPath, []byte(line3), 0o600); err != nil {
		t.Fatalf("write rotated log: %v", err)
	}
	n, err = tailer.ScanInto(agg, now.Add(5*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("scan after rotation expected 1 line, got n=%d err=%v", n, err)
	}
	rotItems := agg.Drain()
	if len(rotItems) != 1 || rotItems[0].SourceIP != "192.0.2.55" || rotItems[0].TxBytes != 2097152 {
		t.Fatalf("unexpected rotated item: %+v", rotItems)
	}

	// Copytruncate: shrink existing file in-place.
	line4 := `192.0.2.99 - - [15/Dec/2026:12:10:00 +0800] "GET /a HTTP/1.1" 200 512 "-" "u"` + "\n"
	if err := os.WriteFile(logPath, []byte(line4), 0o600); err != nil {
		t.Fatalf("truncate log: %v", err)
	}
	n, err = tailer.ScanInto(agg, now.Add(10*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("scan after copytruncate expected 1 line, got n=%d err=%v", n, err)
	}
	truncItems := agg.Drain()
	if len(truncItems) != 1 || truncItems[0].SourceIP != "192.0.2.99" || truncItems[0].TxBytes != 512 {
		t.Fatalf("unexpected truncated item: %+v", truncItems)
	}
}

func TestBucketAggregatorDDoSMemoryHardCap(t *testing.T) {
	agg := NewBucketAggregator(DefaultMaxKeys) // 2,000 hard cap
	now := time.Now().UTC()

	const totalIPs = 5000
	const bytesPerIP int64 = 1000
	for i := 0; i < totalIPs; i++ {
		ip := fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
		agg.Record(TopItemDelta{
			Category:   CategoryHostConntrack,
			ItemKey:    "tcp:22|" + ip,
			SourceIP:   ip,
			DstPort:    22,
			Proto:      "tcp",
			Target:     "tcp/22",
			RxBytes:    400,
			TxBytes:    600,
			TotalBytes: bytesPerIP,
			ConnCount:  1,
			SeenAt:     now,
		})
	}

	if agg.Len() > DefaultMaxKeys+1 {
		t.Fatalf("expected aggregator length capped at <= %d, got %d", DefaultMaxKeys+1, agg.Len())
	}

	drained := agg.Drain()
	var totalBytes, totalConns int64
	var overflowFound bool
	var overflowConns int64
	for _, it := range drained {
		totalBytes += it.TotalBytes
		totalConns += it.ConnCount
		if it.ItemKey == OverflowItemKey {
			overflowFound = true
			overflowConns = it.ConnCount
		}
	}
	if !overflowFound {
		t.Fatalf("expected __overflow__ bucket to exist after inserting %d unique IPs", totalIPs)
	}
	if overflowConns != totalIPs-DefaultMaxKeys {
		t.Fatalf("expected %d overflow connections, got %d", totalIPs-DefaultMaxKeys, overflowConns)
	}
	if totalBytes != totalIPs*bytesPerIP || totalConns != totalIPs {
		t.Fatalf("byte/conn conservation failed under DDoS cap: bytes=%d conns=%d", totalBytes, totalConns)
	}
}

// buildNLA constructs a 4-byte-aligned Netlink attribute for testing.
func buildNLA(attrType uint16, payload []byte) []byte {
	nlaLen := nlaHeaderLen + len(payload)
	aligned := align4(nlaLen)
	buf := make([]byte, aligned)
	binary.NativeEndian.PutUint16(buf[0:2], uint16(nlaLen))
	binary.NativeEndian.PutUint16(buf[2:4], attrType)
	copy(buf[nlaHeaderLen:], payload)
	return buf
}

func buildTestConntrackDestroyMsg(family uint8, srcIP, dstIP net.IP, protoNum uint8, srcPort, dstPort uint16, origBytes, replyBytes uint64, use32Bit bool) []byte {
	const nlaNested uint16 = 0x8000

	var ipAttrs []byte
	if ip4 := srcIP.To4(); ip4 != nil {
		ipAttrs = append(ipAttrs, buildNLA(ctaIPv4Src, ip4)...)
		ipAttrs = append(ipAttrs, buildNLA(ctaIPv4Dst, dstIP.To4())...)
	} else {
		ipAttrs = append(ipAttrs, buildNLA(ctaIPv6Src, srcIP.To16())...)
		ipAttrs = append(ipAttrs, buildNLA(ctaIPv6Dst, dstIP.To16())...)
	}

	var sp, dp [2]byte
	binary.BigEndian.PutUint16(sp[:], srcPort)
	binary.BigEndian.PutUint16(dp[:], dstPort)
	protoAttrs := append(buildNLA(ctaProtoNum, []byte{protoNum}), buildNLA(ctaProtoSrcPort, sp[:])...)
	protoAttrs = append(protoAttrs, buildNLA(ctaProtoDstPort, dp[:])...)

	tuplePayload := append(buildNLA(ctaTupleIP|nlaNested, ipAttrs), buildNLA(ctaTupleProto|nlaNested, protoAttrs)...)

	encodeCounter := func(val uint64) []byte {
		if use32Bit {
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], uint32(val))
			return buildNLA(ctaCounters32Bytes, b[:])
		}
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], val)
		return buildNLA(ctaCountersBytes, b[:])
	}

	var attrs []byte
	attrs = append(attrs, buildNLA(ctaTupleOrig|nlaNested, tuplePayload)...)
	attrs = append(attrs, buildNLA(ctaCountersOrig|nlaNested, encodeCounter(origBytes))...)
	attrs = append(attrs, buildNLA(ctaCountersRply|nlaNested, encodeCounter(replyBytes))...)

	totalLen := nlmsgHeaderLen + nfgenMsgLen + len(attrs)
	msg := make([]byte, align4(totalLen))
	binary.NativeEndian.PutUint32(msg[0:4], uint32(totalLen))
	msgType := uint16(nfnlSubsysCTNetlink<<8) | uint16(ipctnlMsgCTDelete)
	binary.NativeEndian.PutUint16(msg[4:6], msgType)
	msg[nlmsgHeaderLen] = family // nfgen_family
	copy(msg[nlmsgHeaderLen+nfgenMsgLen:], attrs)
	return msg
}

func TestDecodeConntrackDestroyMessagesCrossPlatform(t *testing.T) {
	msg1 := buildTestConntrackDestroyMsg(2, net.ParseIP("203.0.113.42"), net.ParseIP("198.51.100.1"), 6, 54321, 22, 12000, 98000, false)
	msg2 := buildTestConntrackDestroyMsg(2, net.ParseIP("203.0.113.99"), net.ParseIP("198.51.100.1"), 17, 40000, 53, 512, 1024, true)
	msg3 := buildTestConntrackDestroyMsg(10, net.ParseIP("2001:db8::cafe"), net.ParseIP("2001:db8::1"), 6, 61000, 443, 50000, 450000, false)

	packed := append(append(append([]byte{}, msg1...), msg2...), msg3...)
	events, err := DecodeConntrackDestroyMessages(packed)
	if err != nil {
		t.Fatalf("DecodeConntrackDestroyMessages: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}

	if events[0].Proto != "tcp" || events[0].SrcIP.String() != "203.0.113.42" || events[0].DstPort != 22 || events[0].OrigBytes != 12000 || events[0].ReplyBytes != 98000 {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].Proto != "udp" || events[1].SrcIP.String() != "203.0.113.99" || events[1].DstPort != 53 || events[1].OrigBytes != 512 || events[1].ReplyBytes != 1024 {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	if events[2].Proto != "tcp" || events[2].SrcIP.String() != "2001:db8::cafe" || events[2].DstPort != 443 || events[2].OrigBytes != 50000 || events[2].ReplyBytes != 450000 {
		t.Fatalf("unexpected event[2]: %+v", events[2])
	}

	// Verify RecordConntrackEvent skips loopback and active 3x-ui inbound ports (e.g. 443).
	agg := NewBucketAggregator(100)
	isInbound := func(p int) bool { return p == 443 }
	now := time.Now().UTC()

	if !RecordConntrackEvent(agg, events[0], isInbound, now) {
		t.Fatalf("expected SSH port 22 event to be recorded")
	}
	if !RecordConntrackEvent(agg, events[1], isInbound, now) {
		t.Fatalf("expected UDP port 53 event to be recorded")
	}
	if RecordConntrackEvent(agg, events[2], isInbound, now) {
		t.Fatalf("expected active 3x-ui inbound port 443 to be filtered out")
	}
	loopbackEv := ConntrackEvent{Proto: "tcp", SrcIP: net.ParseIP("127.0.0.1"), DstIP: net.ParseIP("127.0.0.1"), DstPort: 8080, OrigBytes: 100, ReplyBytes: 200}
	if RecordConntrackEvent(agg, loopbackEv, isInbound, now) {
		t.Fatalf("expected loopback event to be filtered out")
	}

	items := agg.Drain()
	if len(items) != 2 {
		t.Fatalf("expected 2 host_conntrack items, got %d: %+v", len(items), items)
	}

	// Truncated buffer returns error gracefully without panic.
	if _, err := DecodeConntrackDestroyMessages(msg1[:len(msg1)-5]); err == nil {
		t.Fatalf("expected truncated message error")
	}
}

func TestParseProcNetDevFallbackAndDockerIsolation(t *testing.T) {
	hostSample := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 9999999   100    0    0    0     0          0         0  9999999   100    0    0    0     0       0          0
  eth0: 12345678  200    0    0    0     0          0         0 87654321   200    0    0    0     0       0          0
docker0: 555555    50    0    0    0     0          0         0   666666    50    0    0    0     0       0          0
veth1a:  111111    10    0    0    0     0          0         0   222222    10    0    0    0     0       0          0
`
	rx, tx, ok := parseProcNetDev(hostSample, false)
	if !ok || rx != 12345678 || tx != 87654321 {
		t.Fatalf("native Linux should count only eth0, got ok=%v rx=%d tx=%d", ok, rx, tx)
	}

	dockerBridgeSample := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:  1000   10    0    0    0     0          0         0   1000   10    0    0    0     0       0          0
  eth0: 50000   20    0    0    0     0          0         0  60000   20    0    0    0     0       0          0
`
	if _, _, ok := parseProcNetDev(dockerBridgeSample, true); ok {
		t.Fatalf("isolated Docker bridge container must return ok=false (unavailable)")
	}
}

func TestChaosCollectorNICSourceSwitchAndPartialXUIFailure(t *testing.T) {
	const MB int64 = 1024 * 1024
	const GB int64 = 1024 * MB

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var mu sync.Mutex
	failStatus := false
	failInbounds := false
	xuiRx := 50 * GB
	xuiTx := 50 * GB // 100GB total
	procRx := 250 * GB
	procTx := 250 * GB // 500GB total
	inbounds := []xui.Inbound{
		{
			ID: 1, Remark: "Node1", Protocol: "vless", Port: 443, Enable: true,
			ClientStats: []xui.ClientTraffic{
				{InboundID: 1, Email: "alice-in1", Enable: true, Up: 10 * MB, Down: 20 * MB},
			},
		},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/panel/api/server/status":
			if failStatus {
				http.Error(w, "upstream down", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"obj": map[string]any{
					"netTraffic": map[string]any{"recv": xuiRx, "sent": xuiTx},
				},
			})
		case "/panel/api/inbounds/list":
			if failInbounds {
				http.Error(w, "inbounds down", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbounds})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	ctx := context.Background()
	settings := store.DefaultSiteSettings()
	settings.TrafficNICFactor = 2.0
	settings.XUI = model.XUIConfig{
		BaseURL: ts.URL, AuthMode: model.XUIAuthBearer, APIToken: "t", APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	plan, err := st.CreatePlan(ctx, model.Plan{
		Name: "P", TrafficRate: 1.0, InboundBindings: []model.PlanInboundBinding{{InboundID: 1}},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if _, err := st.CreateUser(ctx, model.User{
		Username: "alice", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: &plan.ID, SubToken: "s1", ClientUUID: "u1", XUIEmail: "alice",
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	now := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	col := New(st, config.Config{TrafficSampleInterval: 300 * time.Second, ConntrackMode: "off"}, nil)
	col.SetNowFunc(func() time.Time { return now })
	col.procNetDevFn = func() (int64, int64, string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return procRx, procTx, NICSourceProcDev, true
	}

	// Sample 1: baseline on 3x-ui (100GB)
	rep1, err := col.SampleOnce(ctx, now)
	if err != nil || !rep1.BaselineOnly || rep1.NICSource != NICSourceXUI {
		t.Fatalf("sample 1: %+v err=%v", rep1, err)
	}

	// Sample 2: 3x-ui status fails -> switches to proc_net_dev (500GB). MUST rebuild baseline (0 delta, NO 400GB spike!).
	now = now.Add(5 * time.Minute)
	mu.Lock()
	failStatus = true
	mu.Unlock()
	rep2, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 2: %v", err)
	}
	if rep2.NICSource != NICSourceProcDev || rep2.NICRxDeltaBytes != 0 || rep2.NICTxDeltaBytes != 0 || rep2.NonNodeOtherDelta != 0 {
		t.Fatalf("NIC source switch caused false spike! rep2=%+v", rep2)
	}

	// Sample 3: proc_net_dev increases +5MB rx / +5MB tx -> cleanly recorded as 10MB.
	now = now.Add(5 * time.Minute)
	mu.Lock()
	procRx += 5 * MB
	procTx += 5 * MB
	mu.Unlock()
	rep3, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 3: %v", err)
	}
	if rep3.NICRxDeltaBytes != 5*MB || rep3.NICTxDeltaBytes != 5*MB || rep3.NonNodeOtherDelta != 10*MB {
		t.Fatalf("proc_net_dev steady increment mismatch: %+v", rep3)
	}

	// Sample 4: 3x-ui recovers at 101GB -> switches back to 3x-ui -> MUST rebuild baseline (0 delta, NO spike!).
	now = now.Add(5 * time.Minute)
	mu.Lock()
	failStatus = false
	xuiRx = 50*GB + 512*MB
	xuiTx = 50*GB + 512*MB // 101GB total
	mu.Unlock()
	rep4, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 4: %v", err)
	}
	if rep4.NICSource != NICSourceXUI || rep4.NICRxDeltaBytes != 0 || rep4.NICTxDeltaBytes != 0 || rep4.NonNodeOtherDelta != 0 {
		t.Fatalf("switching back to 3x-ui caused false spike! rep4=%+v", rep4)
	}

	// Sample 5: Transient ListInbounds failure while NIC increases +50MB and alice uses +25MB raw (=50MB NIC).
	// NIC baseline MUST be held instead of blaming Xray traffic on non_node_other!
	now = now.Add(5 * time.Minute)
	mu.Lock()
	failInbounds = true
	xuiRx += 25 * MB
	xuiTx += 25 * MB
	inbounds[0].ClientStats[0].Up += 10 * MB
	inbounds[0].ClientStats[0].Down += 15 * MB
	mu.Unlock()
	rep5, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 5: %v", err)
	}
	if rep5.NICRxDeltaBytes != 0 || rep5.NICTxDeltaBytes != 0 || rep5.NonNodeOtherDelta != 0 {
		t.Fatalf("transient ListInbounds failure falsely polluted non_node_other! rep5=%+v", rep5)
	}

	// Sample 6: ListInbounds recovers -> both NIC (+50MB) and Xray (+25MB raw * 2.0 = 50MB NIC) reconcile to non_node_other = 0!
	now = now.Add(5 * time.Minute)
	mu.Lock()
	failInbounds = false
	mu.Unlock()
	rep6, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 6: %v", err)
	}
	if rep6.NICRxDeltaBytes != 25*MB || rep6.NICTxDeltaBytes != 25*MB ||
		rep6.NodeManagedUpDelta != 10*MB || rep6.NodeManagedDownDelta != 15*MB ||
		rep6.NonNodeOtherDelta != 0 {
		t.Fatalf("post-recovery reconciliation mismatch: %+v", rep6)
	}
}

func TestChaosCollectorMixedManagedUnmanaged5xRateAndNICLessThanNode(t *testing.T) {
	const MB int64 = 1024 * 1024

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mockXUI := &mockTrafficXUI{
		nicRx: 100 * MB,
		nicTx: 100 * MB,
		inbounds: []xui.Inbound{
			{
				ID: 7, Remark: "Mixed-JP", Protocol: "vless", Port: 8443, Enable: true,
				Up: 0, Down: 0,
				ClientStats: []xui.ClientTraffic{
					{InboundID: 7, Email: "vip-in7", Enable: true, Up: 0, Down: 0},
					{InboundID: 7, Email: "manual-shadow", Enable: true, Up: 0, Down: 0},
				},
			},
		},
	}
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	ctx := context.Background()
	settings := store.DefaultSiteSettings()
	settings.TrafficNICFactor = 2.0
	settings.XUI = model.XUIConfig{
		BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	// 5.0x billing rate plan!
	plan, err := st.CreatePlan(ctx, model.Plan{
		Name: "5x高倍套餐", TrafficLimitGB: 500, TrafficRate: 5.0,
		InboundBindings: []model.PlanInboundBinding{{InboundID: 7, Remark: "Mixed-JP"}},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if _, err := st.CreateUser(ctx, model.User{
		Username: "vip", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: &plan.ID, SubToken: "sub-vip", ClientUUID: "uuid-vip", XUIEmail: "vip",
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	now := time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC)
	col := New(st, config.Config{TrafficSampleInterval: 300 * time.Second, ConntrackMode: "off"}, nil)
	col.SetNowFunc(func() time.Time { return now })

	if _, err := col.SampleOnce(ctx, now); err != nil {
		t.Fatalf("baseline: %v", err)
	}

	// Inbound total 100MB = 60MB portal member (5.0x plan!) + 40MB manual private account.
	// Deliberately set NIC total = 50MB (< node_nic = 200MB!) to verify strict clamp to 0 (never negative!).
	now = now.Add(5 * time.Minute)
	mockXUI.mu.Lock()
	mockXUI.nicRx += 25 * MB
	mockXUI.nicTx += 25 * MB // 50MB NIC total < 200MB node NIC!
	mockXUI.inbounds[0].Up = 35 * MB
	mockXUI.inbounds[0].Down = 65 * MB
	mockXUI.inbounds[0].ClientStats[0].Up = 20 * MB
	mockXUI.inbounds[0].ClientStats[0].Down = 40 * MB // 60MB managed raw (MUST NOT be 300MB!)
	mockXUI.inbounds[0].ClientStats[1].Up = 15 * MB
	mockXUI.inbounds[0].ClientStats[1].Down = 25 * MB // 40MB unmanaged raw
	mockXUI.mu.Unlock()

	rep, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 2: %v", err)
	}
	if rep.NodeManagedUpDelta+rep.NodeManagedDownDelta != 60*MB {
		t.Fatalf("node_managed MUST be exact 60MB raw (not 5x=300MB), got up=%d down=%d", rep.NodeManagedUpDelta, rep.NodeManagedDownDelta)
	}
	if rep.NodeUnmanagedUpDelta+rep.NodeUnmanagedDownDelta != 40*MB {
		t.Fatalf("node_unmanaged MUST be exact 40MB raw, got up=%d down=%d", rep.NodeUnmanagedUpDelta, rep.NodeUnmanagedDownDelta)
	}
	if rep.NonNodeOtherDelta != 0 {
		t.Fatalf("non_node_other MUST clamp to 0 when nic_total < node_nic, got %d", rep.NonNodeOtherDelta)
	}

	hourTS := now.Truncate(time.Hour).Unix()
	top, err := st.ListTrafficTopItems(ctx, hourTS, hourTS, []string{CategoryUnmanagedInbound})
	if err != nil || len(top) != 1 || top[0].Actor != "manual-shadow" || top[0].TotalBytes != 40*MB {
		t.Fatalf("expected unmanaged_inbound top to pinpoint manual-shadow (40MB), got %+v err=%v", top, err)
	}

	// Also verify HTTP upload (RxBytes > 0) reconciles symmetrically with bidirectional NIC!
	now = now.Add(5 * time.Minute)
	mockXUI.mu.Lock()
	mockXUI.nicRx += 20 * MB
	mockXUI.nicTx += 1 * MB
	mockXUI.mu.Unlock()
	col.RecordHTTP(CategoryPortalWeb, "203.0.113.9", "admin", "/api/admin/downloads", 20*MB, 1*MB)
	// Also pass negative rx to verify clamping.
	col.RecordHTTP(CategoryPortalWeb, "203.0.113.9", "admin", "/api/admin/downloads", -500, 0)

	rep3, err := col.SampleOnce(ctx, now)
	if err != nil {
		t.Fatalf("sample 3: %v", err)
	}
	if rep3.PortalWebDelta != 21*MB || rep3.NonNodeOtherDelta != 0 {
		t.Fatalf("expected portal_web to include upload rx+tx=21MB and non_node_other=0, got %+v", rep3)
	}
}

func TestChaosBucketAggregator50Goroutines15000RandomIPsRace(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	col := New(st, config.Config{TrafficSampleInterval: 300 * time.Second, ConntrackMode: "off"}, nil)
	agg := col.Aggregator()

	const numWorkers = 50
	const ipsPerWorker = 300 // 50 * 300 = 15,000 unique IPs!
	const bytesPerEvent int64 = 1234

	var stopFlusher atomic.Bool
	var flushedBytes atomic.Int64
	var flushedConns atomic.Int64
	var maxObservedLen atomic.Int64
	var flushWG sync.WaitGroup

	// Background flusher simulating SampleOnce + Drain every 5ms under heavy write load.
	flushWG.Add(1)
	go func() {
		defer flushWG.Done()
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		ctx := context.Background()
		for !stopFlusher.Load() {
			<-ticker.C
			if l := int64(agg.Len()); l > maxObservedLen.Load() {
				maxObservedLen.Store(l)
			}
			// Alternate between Drain (checking conservation) and SampleOnce (checking SQLite + collector locks).
			items := agg.Drain()
			for _, it := range items {
				flushedBytes.Add(it.TotalBytes)
				flushedConns.Add(it.ConnCount)
			}
			_, _ = col.SampleOnce(ctx, time.Now().UTC())
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			now := time.Now().UTC()
			for i := 0; i < ipsPerWorker; i++ {
				id := workerID*ipsPerWorker + i
				ip := fmt.Sprintf("10.%d.%d.%d", (id>>16)&0xff, (id>>8)&0xff, id&0xff)
				agg.Record(TopItemDelta{
					Category:   CategoryHostConntrack,
					ItemKey:    "tcp:22|" + ip,
					SourceIP:   ip,
					DstPort:    22,
					Proto:      "tcp",
					Target:     "tcp/22",
					RxBytes:    234,
					TxBytes:    1000,
					TotalBytes: bytesPerEvent,
					ConnCount:  1,
					SeenAt:     now,
				})
				if l := int64(agg.Len()); l > maxObservedLen.Load() {
					maxObservedLen.Store(l)
				}
			}
		}(w)
	}
	wg.Wait()
	stopFlusher.Store(true)
	flushWG.Wait()

	// Final drain of remaining in-memory items + also sum anything persisted by SampleOnce into SQLite!
	for _, it := range agg.Drain() {
		flushedBytes.Add(it.TotalBytes)
		flushedConns.Add(it.ConnCount)
	}
	dbItems, err := st.ListTrafficTopItems(context.Background(), 0, time.Now().UTC().Add(time.Hour).Unix(), []string{CategoryHostConntrack})
	if err != nil {
		t.Fatalf("list db items: %v", err)
	}
	var dbBytes, dbConns int64
	for _, it := range dbItems {
		dbBytes += it.TotalBytes
		dbConns += it.ConnCount
	}

	const wantConns int64 = numWorkers * ipsPerWorker
	const wantBytes int64 = wantConns * bytesPerEvent
	if maxObservedLen.Load() > DefaultMaxKeys+1 {
		t.Fatalf("BucketAggregator exceeded strict hard cap 2000+__overflow__: observed %d", maxObservedLen.Load())
	}
	if flushedConns.Load()+dbConns != wantConns || flushedBytes.Load()+dbBytes != wantBytes {
		t.Fatalf("byte/conn conservation violated under 50-goroutine 15k IP flood: conns=%d (want %d), bytes=%d (want %d)",
			flushedConns.Load()+dbConns, wantConns, flushedBytes.Load()+dbBytes, wantBytes)
	}
}

func TestChaosAccessLog200KBLongLineRotationGarbageAndHeaders(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "access.log")

	tailer := NewAccessLogTailer(logPath)
	agg := NewBucketAggregator(200)
	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)

	// 1. Missing file returns error cleanly without panic.
	if _, err := tailer.ScanInto(agg, now); err == nil {
		t.Fatalf("expected error on missing log file")
	}

	// 2. Empty file returns 0 lines, nil error.
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	if n, err := tailer.ScanInto(agg, now); err != nil || n != 0 {
		t.Fatalf("empty file expected n=0 err=nil, got n=%d err=%v", n, err)
	}

	// 3. Super-long >200KB single line + garbage lines + IPv6 + multi-hop XFF + negative/- bytes + trailing valid line!
	hugeUA := strings.Repeat("X", 210*1024)
	longNginx := fmt.Sprintf(`203.0.113.10 - - [15/Dec/2026:14:00:00 +0800] "GET /big-ua.bin HTTP/1.1" 200 4096 "-" "%s"`+"\n", hugeUA)
	garbage1 := "not a valid log line at all !!! ###\n"
	garbage2 := `{broken json {{{` + "\n"
	garbageFakeStatus := `1.2.3.4 - - [time] "hello" NOTSTATUS 9999999` + "\n"
	negBytesNginx := `203.0.113.11 - - [15/Dec/2026:14:00:00 +0800] "GET /neg HTTP/1.1" 200 -500 "-" "curl"` + "\n"
	dashBytesNginx := `203.0.113.12 - - [15/Dec/2026:14:00:00 +0800] "GET /dash HTTP/1.1" 304 - "-" "curl"` + "\n"
	ipv6Nginx := `2001:db8::abcd - - [15/Dec/2026:14:00:00 +0800] "GET /v6/中文文件名测试超级长路径一路向北永不停歇测试边界截断不破坏UTF8字符编码.bin HTTP/2.0" 200 8192 "-" "curl"` + "\n"
	caddyMultiHopXFF := `{"request":{"remote_ip":"10.0.0.1","uri":"/api/test?secret=1","headers":{"CF-Connecting-IP":["-"],"X-Forwarded-For":["unknown, 198.51.100.42, 10.0.0.2"]}},"size":2048,"status":200}` + "\n"
	caddyNeg := `{"request":{"remote_ip":"198.51.100.43","uri":"/neg"},"size":-100,"status":200}` + "\n"
	afterLongValid := `192.0.2.77 - - [15/Dec/2026:14:00:01 +0800] "GET /after-200kb HTTP/1.1" 200 1024 "-" "curl"` + "\n"

	payload := longNginx + garbage1 + garbage2 + garbageFakeStatus + negBytesNginx + dashBytesNginx + ipv6Nginx + caddyMultiHopXFF + caddyNeg + afterLongValid
	if err := os.WriteFile(logPath, []byte(payload), 0o600); err != nil {
		t.Fatalf("write chaos log: %v", err)
	}

	n, err := tailer.ScanInto(agg, now)
	if err != nil {
		t.Fatalf("ScanInto failed on 200KB line + garbage: %v", err)
	}
	if n != 4 {
		t.Fatalf("expected exactly 4 valid lines parsed (200KB nginx + ipv6 + multi-hop XFF caddy + trailing nginx), got %d", n)
	}
	items := agg.Drain()
	seen := make(map[string]int64)
	for _, it := range items {
		seen[it.SourceIP] += it.TxBytes
		if !utf8.ValidString(it.Target) {
			t.Fatalf("NormalizeLogPath produced invalid UTF-8: %q", it.Target)
		}
	}
	if seen["203.0.113.10"] != 4096 || seen["2001:db8::abcd"] != 8192 || seen["198.51.100.42"] != 2048 || seen["192.0.2.77"] != 1024 {
		t.Fatalf("unexpected parsed map: %+v", seen)
	}
	if _, bad := seen["1.2.3.4"]; bad {
		t.Fatalf("garbage line with non-numeric status should have been rejected!")
	}

	// 4. Truncate to 0 bytes -> then append a new line -> must read from offset 0 cleanly.
	if err := os.Truncate(logPath, 0); err != nil {
		t.Fatalf("truncate to 0: %v", err)
	}
	if n, err := tailer.ScanInto(agg, now); err != nil || n != 0 {
		t.Fatalf("post-truncate empty expected n=0 err=nil, got n=%d err=%v", n, err)
	}
	afterTrunc := `192.0.2.88 - - [15/Dec/2026:14:05:00 +0800] "GET /post-trunc HTTP/1.1" 200 555 "-" "curl"` + "\n"
	if err := os.WriteFile(logPath, []byte(afterTrunc), 0o600); err != nil {
		t.Fatalf("write post-trunc: %v", err)
	}
	if n, err := tailer.ScanInto(agg, now); err != nil || n != 1 {
		t.Fatalf("post-trunc line expected n=1, got n=%d err=%v", n, err)
	}
	if drained := agg.Drain(); len(drained) != 1 || drained[0].SourceIP != "192.0.2.88" || drained[0].TxBytes != 555 {
		t.Fatalf("unexpected post-trunc item: %+v", drained)
	}
}

func TestChaosConntrackDecodeMalformedFuzzUAPIAndOverflow(t *testing.T) {
	// 1. Assert exact Linux UAPI netfilter conntrack constants!
	if nfnlGrpConntrackDestry != 3 {
		t.Fatalf("NFNLGRP_CONNTRACK_DESTROY must be 3 (not 4=EXP_NEW), got %d", nfnlGrpConntrackDestry)
	}
	if ctaCountersOrig != 9 || ctaCountersRply != 10 {
		t.Fatalf("CTA_COUNTERS_ORIG/REPLY must be 9/10 (7=TIMEOUT, 8=MARK), got %d/%d", ctaCountersOrig, ctaCountersRply)
	}

	// 2. Verify raw Linux wire message containing CTA_TIMEOUT(7) and CTA_MARK(8) decoys alongside CTA_COUNTERS_ORIG(9) & REPLY(10)!
	const nlaNested uint16 = 0x8000
	var bOrig, bReply [8]byte
	binary.BigEndian.PutUint64(bOrig[:], 123456)
	binary.BigEndian.PutUint64(bReply[:], 654321)
	var u32Decoy [4]byte
	binary.BigEndian.PutUint32(u32Decoy[:], 9999)

	ipAttrs := append(buildNLA(ctaIPv4Src, net.ParseIP("198.51.100.5").To4()), buildNLA(ctaIPv4Dst, net.ParseIP("198.51.100.1").To4())...)
	protoAttrs := buildNLA(ctaProtoNum, []byte{1}) // ICMP (portless!)
	tuplePayload := append(buildNLA(ctaTupleIP|nlaNested, ipAttrs), buildNLA(ctaTupleProto|nlaNested, protoAttrs)...)

	var attrs []byte
	attrs = append(attrs, buildNLA(ctaTupleOrig|nlaNested, tuplePayload)...)
	attrs = append(attrs, buildNLA(7, u32Decoy[:])...)  // CTA_TIMEOUT decoy
	attrs = append(attrs, buildNLA(8, u32Decoy[:])...)  // CTA_MARK decoy
	attrs = append(attrs, buildNLA(9|nlaNested, buildNLA(ctaCountersBytes, bOrig[:]))...)  // CTA_COUNTERS_ORIG
	attrs = append(attrs, buildNLA(10|nlaNested, buildNLA(ctaCountersBytes, bReply[:]))...) // CTA_COUNTERS_REPLY

	totalLen := nlmsgHeaderLen + nfgenMsgLen + len(attrs)
	wireMsg := make([]byte, align4(totalLen))
	binary.NativeEndian.PutUint32(wireMsg[0:4], uint32(totalLen))
	binary.NativeEndian.PutUint16(wireMsg[4:6], uint16(nfnlSubsysCTNetlink<<8)|uint16(ipctnlMsgCTDelete))
	wireMsg[nlmsgHeaderLen] = 2
	copy(wireMsg[nlmsgHeaderLen+nfgenMsgLen:], attrs)

	evs, err := DecodeConntrackDestroyMessages(wireMsg)
	if err != nil || len(evs) != 1 {
		t.Fatalf("decode real-UAPI ICMP wire msg failed: evs=%+v err=%v", evs, err)
	}
	if evs[0].Proto != "icmp" || evs[0].DstPort != 0 || evs[0].OrigBytes != 123456 || evs[0].ReplyBytes != 654321 {
		t.Fatalf("unexpected decoded ICMP UAPI event: %+v", evs[0])
	}

	// 3. Huge big-endian 64-bit counters MUST NOT overflow int64 to negative!
	huge1 := buildTestConntrackDestroyMsg(10, net.ParseIP("2001:db8::99"), net.ParseIP("2001:db8::1"), 58, 0, 0,
		0x5000000000000000, 0x5000000000000000, false)
	huge2 := buildTestConntrackDestroyMsg(2, net.ParseIP("203.0.113.88"), net.ParseIP("198.51.100.1"), 6, 1234, 80,
		math.MaxUint64, math.MaxUint64, false)
	hugeEvs, err := DecodeConntrackDestroyMessages(append(huge1, huge2...))
	if err != nil || len(hugeEvs) != 2 {
		t.Fatalf("decode huge counters failed: len=%d err=%v", len(hugeEvs), err)
	}
	agg := NewBucketAggregator(100)
	now := time.Now().UTC()
	for _, ev := range hugeEvs {
		if !RecordConntrackEvent(agg, ev, nil, now) {
			t.Fatalf("expected huge counter event to record: %+v", ev)
		}
	}
	// Verify IPv6 loopback ::1 and IPv4-mapped loopback ::ffff:127.0.0.1 are filtered out.
	for _, lb := range []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1"), net.ParseIP("::ffff:127.0.0.1")} {
		if RecordConntrackEvent(agg, ConntrackEvent{Proto: "tcp", SrcIP: lb, DstIP: net.ParseIP("8.8.8.8"), DstPort: 80, OrigBytes: 100}, nil, now) {
			t.Fatalf("loopback %s MUST be filtered out", lb)
		}
	}
	drained := agg.Drain()
	if len(drained) != 2 {
		t.Fatalf("expected 2 huge events, got %d", len(drained))
	}
	for _, it := range drained {
		if it.RxBytes <= 0 || it.TxBytes <= 0 || it.TotalBytes != math.MaxInt64 {
			t.Fatalf("64-bit counter overflowed or corrupted: %+v", it)
		}
	}

	// 4. Malformed / truncated / zero-len / giant-len Netlink buffers MUST NEVER panic or infinite-loop!
	malformedCases := [][]byte{
		{},
		{0x01},
		make([]byte, 15),
		make([]byte, 16), // msgLen = 0
		make([]byte, 19), // truncated nfgenmsg
		func() []byte { // msgLen = 0xffffffff
			b := make([]byte, 32)
			binary.NativeEndian.PutUint32(b[0:4], 0xffffffff)
			return b
		}(),
		func() []byte { // valid nlmsg header, nlaLen = 0 (infinite loop trap!)
			b := make([]byte, 28)
			binary.NativeEndian.PutUint32(b[0:4], 28)
			binary.NativeEndian.PutUint16(b[4:6], uint16(nfnlSubsysCTNetlink<<8)|uint16(ipctnlMsgCTDelete))
			// attrs at [20:28] are all zeros -> nlaLen == 0
			return b
		}(),
		func() []byte { // valid nlmsg header, nlaLen = 2 (< 4)
			b := make([]byte, 28)
			binary.NativeEndian.PutUint32(b[0:4], 28)
			binary.NativeEndian.PutUint16(b[4:6], uint16(nfnlSubsysCTNetlink<<8)|uint16(ipctnlMsgCTDelete))
			binary.NativeEndian.PutUint16(b[20:22], 2)
			binary.NativeEndian.PutUint16(b[22:24], ctaTupleOrig|nlaNested)
			return b
		}(),
		func() []byte { // valid nlmsg header, nlaLen > len(buf)
			b := make([]byte, 28)
			binary.NativeEndian.PutUint32(b[0:4], 28)
			binary.NativeEndian.PutUint16(b[4:6], uint16(nfnlSubsysCTNetlink<<8)|uint16(ipctnlMsgCTDelete))
			binary.NativeEndian.PutUint16(b[20:22], 4096)
			binary.NativeEndian.PutUint16(b[22:24], ctaTupleOrig|nlaNested)
			return b
		}(),
		func() []byte { // nested attribute truncated inside CTA_TUPLE_ORIG
			inner := make([]byte, 8)
			binary.NativeEndian.PutUint16(inner[0:2], 64) // inner nlaLen exceeds outer payload!
			binary.NativeEndian.PutUint16(inner[2:4], ctaTupleIP|nlaNested)
			outer := buildNLA(ctaTupleOrig|nlaNested, inner)
			total := nlmsgHeaderLen + nfgenMsgLen + len(outer)
			b := make([]byte, align4(total))
			binary.NativeEndian.PutUint32(b[0:4], uint32(total))
			binary.NativeEndian.PutUint16(b[4:6], uint16(nfnlSubsysCTNetlink<<8)|uint16(ipctnlMsgCTDelete))
			copy(b[nlmsgHeaderLen+nfgenMsgLen:], outer)
			return b
		}(),
	}
	for i, tc := range malformedCases {
		_, _ = DecodeConntrackDestroyMessages(tc)
		_ = i
	}
	// Truncate wireMsg at every single byte prefix 0..len(wireMsg)
	for cut := 0; cut <= len(wireMsg); cut++ {
		_, _ = DecodeConntrackDestroyMessages(wireMsg[:cut])
	}
	// Deterministic fuzzing: 500 random/mutated buffers
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 500; i++ {
		sz := rng.Intn(256)
		buf := make([]byte, sz)
		for j := range buf {
			buf[j] = byte(rng.Intn(256))
		}
		// Force valid msgType in half of them to deeply exercise nested attr decoder
		if i%2 == 0 && sz >= 24 {
			binary.NativeEndian.PutUint32(buf[0:4], uint32(sz))
			binary.NativeEndian.PutUint16(buf[4:6], uint16(nfnlSubsysCTNetlink<<8)|uint16(ipctnlMsgCTDelete))
		}
		_, _ = DecodeConntrackDestroyMessages(buf)
	}
}
