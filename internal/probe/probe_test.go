package probe_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestQueuedProbeRefreshesAfterInFlightRound(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "probe.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	started, release, refreshed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		case 2:
			close(refreshed)
		}
		_, _ = w.Write([]byte(`{"success":true,"obj":[]}`))
	}))
	defer panel.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cfg := store.DefaultSiteSettings()
	cfg.XUI = model.XUIConfig{BaseURL: panel.URL, AuthMode: model.XUIAuthBearer, APIToken: "mock", APIVersion: model.XUIAPIVersionV3}
	if err = st.SaveSiteSettings(ctx, cfg); err != nil {
		cancel()
		t.Fatal(err)
	}
	p := probe.New(st, time.Hour, nil)
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	select {
	case <-started:
	case <-time.After(time.Second * 3):
		t.Fatal("no initial probe")
	}
	for range 10 {
		p.RequestProbe()
	}
	close(release)
	select {
	case <-refreshed:
	case <-time.After(time.Second * 3):
		t.Fatal("edit during initial probe was dropped")
	}
	cancel()
	<-done
	if calls.Load() != 2 {
		t.Fatalf("expected two coalesced checks, got %d", calls.Load())
	}
}

func generateSelfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "probe-test.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"probe-test.example.com", "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
}

func startTCPListener(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln, ln.Addr().(*net.TCPAddr).Port
}

func startTLSListener(t *testing.T, handshakeDelay time.Duration) (net.Listener, int) {
	t.Helper()
	cert := generateSelfSignedCert(t)
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}}
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tls: %v", err)
	}
	go func() {
		for {
			conn, err := rawLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				if handshakeDelay > 0 {
					time.Sleep(handshakeDelay)
				}
				tc := tls.Server(c, tlsCfg)
				_ = tc.Handshake()
			}(conn)
		}
	}()
	t.Cleanup(func() { _ = rawLn.Close() })
	return rawLn, rawLn.Addr().(*net.TCPAddr).Port
}

func getClosedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc closed port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestProbeTargetOnceModesAndLatencyGrading(t *testing.T) {
	ctx := context.Background()

	// 1. Healthy TCP listener -> online
	_, tcpPort := startTCPListener(t)
	resOnline := probe.ProbeTargetOnce(ctx, probe.ProbeTarget{
		Key:       net.JoinHostPort("127.0.0.1", strconv.Itoa(tcpPort)),
		Host:      "127.0.0.1",
		Port:      tcpPort,
		UseTLS:    false,
		ProbeMode: probe.ProbeModeTCP,
	}, 2*time.Second, 1500*time.Millisecond)
	if resOnline.Status() != probe.StatusOnline {
		t.Fatalf("expected TCP online, got status=%s err=%s", resOnline.Status(), resOnline.Error())
	}

	// 2. Self-signed TLS listener -> online
	_, tlsPort := startTLSListener(t, 0)
	resTLS := probe.ProbeTargetOnce(ctx, probe.ProbeTarget{
		Key:       net.JoinHostPort("127.0.0.1", strconv.Itoa(tlsPort)),
		Host:      "127.0.0.1",
		Port:      tlsPort,
		UseTLS:    true,
		SNI:       "probe-test.example.com",
		ProbeMode: probe.ProbeModeTLS,
	}, 2*time.Second, 1500*time.Millisecond)
	if resTLS.Status() != probe.StatusOnline {
		t.Fatalf("expected TLS online, got status=%s err=%s", resTLS.Status(), resTLS.Error())
	}

	// 3. Delayed TLS listener exceeding degraded threshold -> degraded
	_, slowPort := startTLSListener(t, 80*time.Millisecond)
	resDegraded := probe.ProbeTargetOnce(ctx, probe.ProbeTarget{
		Key:       net.JoinHostPort("127.0.0.1", strconv.Itoa(slowPort)),
		Host:      "127.0.0.1",
		Port:      slowPort,
		UseTLS:    true,
		SNI:       "probe-test.example.com",
		ProbeMode: probe.ProbeModeTLS,
	}, 2*time.Second, 40*time.Millisecond)
	if resDegraded.Status() != probe.StatusDegraded {
		t.Fatalf("expected TLS degraded, got status=%s latency=%dms err=%s", resDegraded.Status(), resDegraded.LatencyMs(), resDegraded.Error())
	}

	// 4. Closed port -> offline
	closedPort := getClosedPort(t)
	resOffline := probe.ProbeTargetOnce(ctx, probe.ProbeTarget{
		Key:       net.JoinHostPort("127.0.0.1", strconv.Itoa(closedPort)),
		Host:      "127.0.0.1",
		Port:      closedPort,
		UseTLS:    false,
		ProbeMode: probe.ProbeModeTCP,
	}, 2*time.Second, 1500*time.Millisecond)
	if resOffline.Status() != probe.StatusOffline || resOffline.Error() == "" {
		t.Fatalf("expected offline with error, got status=%s err=%q", resOffline.Status(), resOffline.Error())
	}
}

func TestProberUptimeHistoryAndMemberSanitization(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "probe.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	tcpLn, tcpPort := startTCPListener(t)
	_, tlsPort := startTLSListener(t, 0)
	closedPort := getClosedPort(t)

	// Mock 3x-ui server returning 3 inbounds
	inbounds := []xui.Inbound{
		{
			ID:             1,
			Remark:         "Direct-TCP-Inbound",
			Enable:         true,
			Listen:         "0.0.0.0", // should map to 127.0.0.1:<tcpPort> when no PublicHost override
			Port:           tcpPort,
			Protocol:       "vless",
			StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["edge.example.org"],"shortIds":["ab"],"settings":{"publicKey":"test-public-key"}}}`,
		},
		{
			ID:             2,
			Remark:         "TLS-Override-Inbound",
			Enable:         true,
			Listen:         "127.0.0.1",
			Port:           19999, // overridden by PublicHost/PublicPort below
			Protocol:       "vless",
			StreamSettings: `{"network":"ws","security":"none"}`,
		},
		{
			ID:             3,
			Remark:         "Offline-Node-Inbound",
			Enable:         true,
			Listen:         "127.0.0.1",
			Port:           closedPort,
			Protocol:       "vless",
			StreamSettings: `{"network":"tcp","security":"none"}`,
		},
	}

	var mu sync.Mutex
	mockXUI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/panel/api/inbounds/list" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbounds})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockXUI.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    mockXUI.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "probe-token",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	// Plan A has inbound 1 (no override -> 127.0.0.1:tcpPort) + inbound 3 (offline)
	planA, err := st.CreatePlan(ctx, model.Plan{
		Name: "套餐A",
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "香港直连"},
			{InboundID: 3, Remark: "备用离线节点"},
		},
	})
	if err != nil {
		t.Fatalf("create planA: %v", err)
	}

	// Plan B shares inbound 1 target AND adds inbound 2 with PublicHost/PublicPort/TLSOverride
	planB, err := st.CreatePlan(ctx, model.Plan{
		Name: "套餐B",
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "香港直连"},
			{
				InboundID:   2,
				Remark:      "新加坡 TLS 入口",
				PublicHost:  "127.0.0.1",
				PublicPort:  tlsPort,
				SNI:         "probe-test.example.com",
				TLSOverride: "tls",
			},
		},
	})
	if err != nil {
		t.Fatalf("create planB: %v", err)
	}

	pr := probe.New(st, 60*time.Second, nil)
	pr.SetThresholds(2*time.Second, 1500*time.Millisecond)

	// Before first probe, member status should show "unknown"
	beforeNodes := pr.MemberStatus(ctx, &planA.ID)
	if len(beforeNodes) != 2 || beforeNodes[0].Status != probe.StatusUnknown {
		t.Fatalf("expected 2 unknown nodes before probe, got %+v", beforeNodes)
	}

	// Round 1: inbound 1 online, inbound 2 online (TLS), inbound 3 offline
	adminNodes, err := pr.ProbeOnce(ctx)
	if err != nil {
		t.Fatalf("probe round 1 failed: %v", err)
	}
	if len(adminNodes) != 3 {
		t.Fatalf("expected 3 deduplicated admin nodes across plans, got %d: %+v", len(adminNodes), adminNodes)
	}

	byID := make(map[int]probe.AdminNodeStatus)
	for _, n := range adminNodes {
		byID[n.InboundID] = n
	}
	if byID[1].Status != probe.StatusOnline || byID[1].UptimePct != 100 || len(byID[1].PlanNames) != 2 {
		t.Fatalf("unexpected inbound 1 status: %+v", byID[1])
	}
	if byID[2].Status != probe.StatusOnline || byID[2].ProbeMode != probe.ProbeModeTLS {
		t.Fatalf("unexpected inbound 2 TLS status: %+v", byID[2])
	}
	if byID[2].ProtocolStatus != model.ProtocolPending {
		t.Fatal("TLS handshake claimed protocol success")
	}

	if byID[3].Status != probe.StatusOffline || byID[3].UptimePct != 0 || byID[3].Error == "" {
		t.Fatalf("unexpected inbound 3 offline status: %+v", byID[3])
	}

	// Shut down TCP listener for inbound 1 -> Round 2 -> inbound 1 becomes offline with 50% uptime (1 ok / 2 total)
	_ = tcpLn.Close()
	adminNodes2, err := pr.ProbeOnce(ctx)
	if err != nil {
		t.Fatalf("probe round 2 failed: %v", err)
	}
	for _, n := range adminNodes2 {
		if n.InboundID == 1 {
			if n.Status != probe.StatusOffline || n.UptimePct != 50 || n.SampleCount != 2 {
				t.Fatalf("expected inbound 1 offline with 50%% uptime (2 samples), got %+v", n)
			}
		}
	}

	// Verify MemberStatus for Plan A only returns Plan A's 2 nodes and leaks ZERO sensitive target/error details
	memberA := pr.MemberStatus(ctx, &planA.ID)
	if len(memberA) != 2 {
		t.Fatalf("expected 2 nodes for planA, got %d", len(memberA))
	}
	rawJSON, err := json.Marshal(memberA)
	if err != nil {
		t.Fatalf("marshal member status: %v", err)
	}
	jsonStr := string(rawJSON)
	for _, forbidden := range []string{"127.0.0.1", strconv.Itoa(tcpPort), strconv.Itoa(closedPort), "connection refused", "target", `"error"`} {
		if strings.Contains(jsonStr, forbidden) {
			t.Fatalf("member node status leaked sensitive substring %q in JSON: %s", forbidden, jsonStr)
		}
	}

	// Verify MemberStatus for Plan B returns Plan B's nodes (not Plan A's offline node)
	memberB := pr.MemberStatus(ctx, &planB.ID)
	if len(memberB) != 2 {
		t.Fatalf("expected 2 nodes for planB, got %d", len(memberB))
	}
	for _, n := range memberB {
		if n.InboundID == 3 {
			t.Fatalf("planB member should not see planA-only inbound 3")
		}
	}
}

func TestChaosProbeInvalidHostPortEmptyInboundsAndConcurrencyRace(t *testing.T) {
	ctx := context.Background()

	// 1. Invalid hosts & ports passed to ProbeTargetOnce must never panic or accidentally dial localhost on empty host.
	badTargets := []probe.ProbeTarget{
		{Key: ":0", Host: "", Port: 0},
		{Key: ":80", Host: "", Port: 80},
		{Key: "127.0.0.1:-1", Host: "127.0.0.1", Port: -1},
		{Key: "127.0.0.1:70000", Host: "127.0.0.1", Port: 70000},
		{Key: "bad host:443", Host: "bad host with spaces", Port: 443},
		{Key: ":::443", Host: ":::invalid", Port: 443, UseTLS: true},
	}
	for _, bt := range badTargets {
		res := probe.ProbeTargetOnce(ctx, bt, 200*time.Millisecond, 100*time.Millisecond)
		if res.Status() != probe.StatusOffline || res.Error() == "" {
			t.Fatalf("expected offline with error for invalid target %+v, got status=%s err=%q", bt, res.Status(), res.Error())
		}
	}

	// 2. DeriveProbeTarget must strip brackets from IPv6 literals instead of producing double-bracketed [[2001:db8::1]]:443.
	v6Target := probe.DeriveProbeTarget(
		xui.Inbound{ID: 10, Listen: "[2001:db8::1]", Port: 8443, Enable: true},
		true,
		&model.PlanInboundBinding{InboundID: 10, PublicHost: "[2001:db8::2]", PublicPort: 443},
		store.DefaultSiteSettings(),
	)
	if v6Target.Host != "2001:db8::2" || v6Target.Key != "[2001:db8::2]:443" {
		t.Fatalf("expected clean IPv6 host/key without double brackets, got %+v", v6Target)
	}

	// 3. Empty inbounds + concurrent ProbeOnce / TryProbeOnce / AdminStatus / MemberStatus under -race.
	dbPath := filepath.Join(t.TempDir(), "probe_chaos.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	_, tcpPort := startTCPListener(t)

	var mu sync.Mutex
	returnEmpty := true
	mockXUI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		empty := returnEmpty
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/panel/api/inbounds/list" {
			if empty {
				_, _ = w.Write([]byte(`{"success":true,"obj":[]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"obj": []xui.Inbound{
					{ID: 1, Remark: "LiveNode", Enable: true, Listen: "127.0.0.1", Port: tcpPort, Protocol: "vless"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockXUI.Close()

	pr := probe.New(st, 60*time.Second, nil)
	pr.SetThresholds(500*time.Millisecond, 300*time.Millisecond)

	// Unconfigured XUI (empty BaseURL) -> empty slice, nil error.
	if res, err := pr.ProbeOnce(ctx); err != nil || len(res) != 0 {
		t.Fatalf("unconfigured XUI expected empty nil, got len=%d err=%v", len(res), err)
	}

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{BaseURL: mockXUI.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok"}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	plan, err := st.CreatePlan(ctx, model.Plan{
		Name: "P1", InboundBindings: []model.PlanInboundBinding{{InboundID: 1, Remark: "LiveNode"}},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	// Empty inbounds from 3x-ui
	if _, err := pr.ProbeOnce(ctx); err != nil {
		t.Fatalf("empty inbounds ProbeOnce failed: %v", err)
	}

	// Switch to populated inbound and blast 20 concurrent goroutines calling ProbeOnce, TryProbeOnce, AdminStatus, MemberStatus, SetThresholds!
	mu.Lock()
	returnEmpty = false
	mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				switch (id + j) % 5 {
				case 0:
					_, _ = pr.ProbeOnce(ctx)
				case 1:
					_, _ = pr.TryProbeOnce(ctx)
				case 2:
					nodes := pr.AdminStatus(ctx)
					// Mutate returned slice to confirm internal state is isolated.
					for k := range nodes {
						if len(nodes[k].PlanNames) > 0 {
							nodes[k].PlanNames[0] = "MUTATED"
						}
					}
				case 3:
					_ = pr.MemberStatus(ctx, &plan.ID)
				case 4:
					pr.SetThresholds(500*time.Millisecond, 250*time.Millisecond)
					_ = pr.LastProbedAt()
				}
			}
		}(i)
	}
	wg.Wait()

	finalAdmin := pr.AdminStatus(ctx)
	if len(finalAdmin) != 1 || finalAdmin[0].Status != probe.StatusOnline || len(finalAdmin[0].PlanNames) != 1 || finalAdmin[0].PlanNames[0] != "P1" {
		t.Fatalf("unexpected final admin status after race storm: %+v", finalAdmin)
	}
}

func TestProbeSingleInboundMultipleCFEndpointsNoConflict(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "probe_multicf.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Start two live local TCP listeners on distinct ports to represent 2 distinct CF endpoints for the same inbound_id=1.
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 1: %v", err)
	}
	defer ln1.Close()
	go func() {
		for {
			c, err := ln1.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 2: %v", err)
	}
	defer ln2.Close()
	go func() {
		for {
			c, err := ln2.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	port1 := ln1.Addr().(*net.TCPAddr).Port
	port2 := ln2.Addr().(*net.TCPAddr).Port

	xuiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj": []xui.Inbound{
				{ID: 1, Remark: "US-gRPC", Listen: "127.0.0.1", Port: 20443, Protocol: "vless", Enable: true, StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"probe"}}`},
			},
		})
	}))
	defer xuiSrv.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{BaseURL: xuiSrv.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
	_ = st.SaveSiteSettings(ctx, settings)

	plan, err := st.CreatePlan(ctx, model.Plan{
		Name: "MultiCF",
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "US-gRPC-01", PublicHost: "127.0.0.1", PublicPort: port1},
			{InboundID: 1, Remark: "US-gRPC-02", PublicHost: "127.0.0.1", PublicPort: port2},
		},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	pr := probe.New(st, time.Minute, nil)
	adminNodes, err := pr.ProbeOnce(ctx)
	if err != nil {
		t.Fatalf("ProbeOnce: %v", err)
	}
	if len(adminNodes) != 2 {
		t.Fatalf("expected 2 distinct admin probe entries for same inbound_id with different targets, got %d: %+v", len(adminNodes), adminNodes)
	}
	if adminNodes[0].Target == adminNodes[1].Target || adminNodes[0].Status != probe.StatusOnline || adminNodes[1].Status != probe.StatusOnline {
		t.Fatalf("unexpected multi-CF admin probe status: %+v", adminNodes)
	}
	memberNodes := pr.MemberStatus(ctx, &plan.ID)
	if len(memberNodes) != 2 || memberNodes[0].Name != "US-gRPC-01" || memberNodes[1].Name != "US-gRPC-02" {
		t.Fatalf("unexpected multi-CF member probe status: %+v", memberNodes)
	}
}
