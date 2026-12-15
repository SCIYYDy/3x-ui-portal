package traffic

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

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
