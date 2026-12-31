package server_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type simRoundTripFunc func(*http.Request) (*http.Response, error)

func (f simRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newNodeCatalogSimXUI() *e2eMockXUI {
	return &e2eMockXUI{
		token:   "sim-catalog-token",
		clients: make(map[string]*e2eClient),
		inbounds: []xui.Inbound{
			{
				ID:             1,
				Remark:         "gRPC-CF",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10001,
				Protocol:       "vless",
				StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-svc"}}`,
			},
			{
				ID:             2,
				Remark:         "WS-CF",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10002,
				Protocol:       "vless",
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws-path","host":"ws.example.com"}}`,
			},
			{
				ID:             3,
				Remark:         "XHTTP-CF",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10003,
				Protocol:       "vless",
				StreamSettings: `{"network":"xhttp","security":"none","xhttpSettings":{"path":"/xhttp-path","host":"xhttp.example.com","mode":"auto"}}`,
			},
			{
				ID:             4,
				Remark:         "REALITY-Direct",
				Enable:         true,
				Listen:         "0.0.0.0",
				Port:           8443,
				Protocol:       "vless",
				StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"dest":"www.example.com:443","serverNames":["www.example.com"],"shortIds":["abcd"],"settings":{"publicKey":"SIM_REALITY_PUBKEY","fingerprint":"chrome","spiderX":"/"}}}`,
			},
		},
	}
}

type clashYAMLDoc struct {
	Proxies []map[string]any `yaml:"proxies"`
}

func fetchSubNodes(t *testing.T, baseURL, token string) ([]map[string]any, []string) {
	t.Helper()
	cli := &http.Client{Timeout: 5 * time.Second}

	respC, err := cli.Get(baseURL + "/sub/" + token + "?format=clash")
	if err != nil {
		t.Fatalf("fetch clash sub: %v", err)
	}
	rawC, _ := io.ReadAll(respC.Body)
	_ = respC.Body.Close()
	if respC.StatusCode != http.StatusOK {
		t.Fatalf("clash sub status=%d body=%s", respC.StatusCode, string(rawC))
	}
	var doc clashYAMLDoc
	if err := yaml.Unmarshal(rawC, &doc); err != nil {
		t.Fatalf("unmarshal clash yaml: %v\n%s", err, string(rawC))
	}

	respV, err := cli.Get(baseURL + "/sub/" + token + "?format=v2ray")
	if err != nil {
		t.Fatalf("fetch v2ray sub: %v", err)
	}
	rawV, _ := io.ReadAll(respV.Body)
	_ = respV.Body.Close()
	if respV.StatusCode != http.StatusOK {
		t.Fatalf("v2ray sub status=%d body=%s", respV.StatusCode, string(rawV))
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(rawV)))
	if err != nil {
		t.Fatalf("decode v2ray base64: %v", err)
	}
	var lines []string
	for _, ln := range strings.Split(strings.TrimSpace(string(decoded)), "\n") {
		if strings.TrimSpace(ln) != "" {
			lines = append(lines, strings.TrimSpace(ln))
		}
	}
	return doc.Proxies, lines
}

func TestNodeCatalogEndToEndSimulation(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:       tmpDir,
		DBPath:        filepath.Join(tmpDir, "sim_catalog.db"),
		DownloadsDir:  filepath.Join(tmpDir, "downloads"),
		SyncInterval:  time.Minute,
		ProbeInterval: 2 * time.Minute,
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	authMgr := auth.NewManager("sim-catalog-jwt-secret", false)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	pr := probe.New(st, cfg.ProbeInterval, nil)
	pr.SetThresholds(150*time.Millisecond, 100*time.Millisecond)
	srv := server.New(cfg, st, authMgr, sy, pr, nil)
	srv.NodeCatalog().SetMinRefreshInterval(0)

	var remoteMode atomic.Int32 // 0=ok 1 remote IP, 1=HTTP 500, 2=HTML, 3=CIDR, 4=empty
	var outboundLeakedAuth atomic.Bool
	srv.NodeCatalog().SetHTTPClient(&http.Client{
		Transport: simRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				outboundLeakedAuth.Store(true)
			}
			var status int
			var body string
			switch remoteMode.Load() {
			case 0:
				status = http.StatusOK
				body = "203.0.113.50#RemoteLabelIgnored\n"
			case 1:
				status = http.StatusInternalServerError
				body = "server boom"
			case 2:
				status = http.StatusOK
				body = "<!DOCTYPE html><html><body>Error</body></html>"
			case 3:
				status = http.StatusOK
				body = "104.16.0.0/13\n"
			default:
				status = http.StatusOK
				body = "# nothing here\n"
			}
			return &http.Response{
				StatusCode: status,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	})

	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	mockXUI := newNodeCatalogSimXUI()
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	anonCli := &http.Client{Timeout: 5 * time.Second}
	adminCli := newHTTPClient(t)

	// 0. Setup admin & 3x-ui settings.
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Node Catalog Sim",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:      "Node Catalog Sim",
		PublicBaseURL: portalTS.URL,
		XUI: model.XUIConfig{
			BaseURL:    xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   mockXUI.token,
			APIVersion: model.XUIAPIVersionV3,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 1. Permission check: unauthenticated -> 401 on all 4 new endpoints.
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/admin/node-catalog"},
		{http.MethodPut, "/api/admin/node-catalog/1"},
		{http.MethodPut, "/api/admin/cf-pool"},
		{http.MethodPost, "/api/admin/cf-pool/refresh"},
	} {
		r, _ := doJSONReq(t, anonCli, ep.method, portalTS.URL+ep.path, map[string]any{})
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauth %s %s, got %d", ep.method, ep.path, r.StatusCode)
		}
	}

	// 2. Pure Direct (1 node, port 8443 REALITY) with EMPTY CF pool.
	// First verify REALITY rejects CF mode and tls_override.
	resp, _ = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/node-catalog/4", map[string]any{
		"name": "Bad-REALITY-CF",
		"mode": "cf_pool",
		"host": "reality.example.com",
		"port": 443,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting cf_pool on REALITY, got %d", resp.StatusCode)
	}
	resp, _ = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/node-catalog/4", map[string]any{
		"name":      "Bad-REALITY-TLS",
		"mode":      "direct",
		"host":      "203.0.113.10",
		"port":      8443,
		"overrides": map[string]any{"tls_override": "tls"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting tls_override on REALITY, got %d", resp.StatusCode)
	}

	// Configure #4 as direct (port=0 inherits actual 8443!).
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/node-catalog/4", map[string]any{
		"name":      "REALITY-Direct",
		"mode":      "direct",
		"host":      "203.0.113.10",
		"port":      0,
		"overrides": map[string]any{"flow": "xtls-rprx-vision"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("configure #4 direct failed (%d): %s", resp.StatusCode, string(raw))
	}
	var nodeUpsertResp struct {
		Node nodecatalog.NodeView `json:"node"`
		Pool nodecatalog.PoolView `json:"pool"`
	}
	_ = json.Unmarshal(raw, &nodeUpsertResp)
	if !nodeUpsertResp.Node.Ready || nodeUpsertResp.Node.Port != 8443 || nodeUpsertResp.Node.NodeCount != 1 || len(nodeUpsertResp.Pool.Addresses) != 0 {
		t.Fatalf("unexpected pure direct node response: %+v", nodeUpsertResp)
	}

	createPlanWithNodes := func(name string, nodeIDs []int) model.Plan {
		t.Helper()
		r, b := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", map[string]any{
			"name":             name,
			"traffic_limit_gb": 100,
			"valid_days":       30,
			"device_limit":     3,
			"reset_cycle":      model.ResetCycleMonthly,
			"node_ids":         nodeIDs,
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create plan %s failed (%d): %s", name, r.StatusCode, string(b))
		}
		var out struct {
			Plan model.Plan `json:"plan"`
		}
		_ = json.Unmarshal(b, &out)
		return out.Plan
	}

	registerMember := func(code, username string, planID int64) (*http.Client, model.User) {
		t.Helper()
		r, b := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
			"code": code, "plan_id": planID, "max_uses": 2,
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create invite %s failed (%d): %s", code, r.StatusCode, string(b))
		}
		cli := newHTTPClient(t)
		r, b = doJSONReq(t, cli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
			"invite_code": code, "username": username, "password": "MemberPass123",
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("register %s failed (%d): %s", username, r.StatusCode, string(b))
		}
		var out struct {
			User model.User `json:"user"`
		}
		_ = json.Unmarshal(b, &out)
		return cli, out.User
	}

	assertConsistency := func(label string, memberCli *http.Client, user model.User, wantCount int) ([]map[string]any, []string) {
		t.Helper()
		proxies, uris := fetchSubNodes(t, portalTS.URL, user.SubToken)
		if len(proxies) != wantCount || len(uris) != wantCount {
			t.Fatalf("%s: sub count mismatch clash=%d v2ray=%d want=%d", label, len(proxies), len(uris), wantCount)
		}
		rDash, bDash := doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/dashboard", nil)
		if rDash.StatusCode != http.StatusOK {
			t.Fatalf("%s: dashboard status=%d body=%s", label, rDash.StatusCode, string(bDash))
		}
		var dash struct {
			NodeCount int `json:"node_count"`
		}
		_ = json.Unmarshal(bDash, &dash)
		if dash.NodeCount != wantCount {
			t.Fatalf("%s: dashboard node_count=%d want=%d", label, dash.NodeCount, wantCount)
		}
		rProbe, bProbe := doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/nodes/status", nil)
		if rProbe.StatusCode != http.StatusOK {
			t.Fatalf("%s: member nodes status=%d body=%s", label, rProbe.StatusCode, string(bProbe))
		}
		var ps struct {
			Nodes []probe.MemberNodeStatus `json:"nodes"`
		}
		_ = json.Unmarshal(bProbe, &ps)
		if len(ps.Nodes) != wantCount {
			t.Fatalf("%s: probe member nodes=%d want=%d", label, len(ps.Nodes), wantCount)
		}
		return proxies, uris
	}

	planDirect := createPlanWithNodes("纯直连套餐", []int{4})
	directCli, directUser := registerMember("INV-DIRECT", "direct_user", planDirect.ID)

	// Member permission check -> 403 on all 4 new admin endpoints!
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/admin/node-catalog"},
		{http.MethodPut, "/api/admin/node-catalog/1"},
		{http.MethodPut, "/api/admin/cf-pool"},
		{http.MethodPost, "/api/admin/cf-pool/refresh"},
	} {
		r, _ := doJSONReq(t, directCli, ep.method, portalTS.URL+ep.path, map[string]any{})
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for member %s %s, got %d", ep.method, ep.path, r.StatusCode)
		}
	}

	_, _ = pr.ProbeOnce(context.Background())
	directProxies, directURIs := assertConsistency("pure_direct", directCli, directUser, 1)
	if directProxies[0]["server"] != "203.0.113.10" || directProxies[0]["port"] != 8443 || directProxies[0]["flow"] != "xtls-rprx-vision" {
		t.Fatalf("unexpected pure direct clash proxy: %+v", directProxies[0])
	}
	if _, hasReality := directProxies[0]["reality-opts"]; !hasReality {
		t.Fatalf("pure direct REALITY lost reality-opts: %+v", directProxies[0])
	}
	if !strings.Contains(directURIs[0], "security=reality") || !strings.Contains(directURIs[0], "pbk=SIM_REALITY_PUBKEY") || !strings.Contains(directURIs[0], ":8443?") {
		t.Fatalf("unexpected pure direct V2Ray URI: %s", directURIs[0])
	}

	// 3. Pure CF Domain (1 node, XHTTP-CF) while CF pool is STILL empty.
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/node-catalog/3", map[string]any{
		"name": "XHTTP-CF-Domain",
		"mode": "cf_domain",
		"host": "xhttp.example.com",
		"port": 0, // defaults to 443
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("configure #3 cf_domain failed (%d): %s", resp.StatusCode, string(raw))
	}
	planDomain := createPlanWithNodes("纯域名套餐", []int{3})
	domainCli, domainUser := registerMember("INV-DOMAIN", "domain_user", planDomain.ID)
	_, _ = pr.ProbeOnce(context.Background())
	domProxies, domURIs := assertConsistency("pure_domain", domainCli, domainUser, 1)
	if domProxies[0]["server"] != "xhttp.example.com" || domProxies[0]["port"] != 443 || domProxies[0]["servername"] != "xhttp.example.com" || domProxies[0]["tls"] != true {
		t.Fatalf("unexpected pure domain clash proxy: %+v", domProxies[0])
	}
	if !strings.Contains(domURIs[0], "type=xhttp") || !strings.Contains(domURIs[0], "sni=xhttp.example.com") {
		t.Fatalf("unexpected pure domain V2Ray URI: %s", domURIs[0])
	}

	// 4. Shared CF Pool (3 addresses) + #1 gRPC-CF + #2 WS-CF -> Plan6 (#1×3+#2×3=6) & Plan7 (+#4 8443=7).
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/cf-pool", map[string]any{
		"addresses":      []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"},
		"source_url":     "https://trusted.example.com/cf-list.txt?token=SECRET_SIM_TOKEN",
		"auto_refresh":   false,
		"interval_hours": 6,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("configure cf-pool failed (%d): %s", resp.StatusCode, string(raw))
	}
	for _, cfgReq := range []struct {
		id   string
		body map[string]any
	}{
		{"1", map[string]any{"name": "gRPC-CF", "mode": "cf_pool", "host": "grpc.example.com", "port": 443}},
		{"2", map[string]any{"name": "WS-CF", "mode": "cf_pool", "host": "ws.example.com", "port": 443}},
	} {
		r, b := doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/node-catalog/"+cfgReq.id, cfgReq.body)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("configure node %s failed (%d): %s", cfgReq.id, r.StatusCode, string(b))
		}
	}

	// Referenced CF pool cannot be emptied!
	resp, _ = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/cf-pool", map[string]any{
		"addresses":      []string{},
		"source_url":     "",
		"auto_refresh":   false,
		"interval_hours": 6,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 when emptying referenced cf-pool, got %d", resp.StatusCode)
	}

	// GET /api/admin/node-catalog contract verification.
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/node-catalog", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET node-catalog failed (%d): %s", resp.StatusCode, string(raw))
	}
	var snap nodecatalog.CatalogSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal catalog snapshot: %v", err)
	}
	if len(snap.Nodes) != 4 || snap.Pool.RefCount != 2 || len(snap.Pool.Addresses) != 3 {
		t.Fatalf("unexpected catalog snapshot: nodes=%d pool=%+v", len(snap.Nodes), snap.Pool)
	}

	plan6 := createPlanWithNodes("CF标准6节点", []int{1, 2})
	if len(plan6.NodeIDs) != 2 || len(plan6.InboundBindings) != 6 {
		t.Fatalf("expected plan6 node_ids=2 bindings=6, got %+v", plan6)
	}
	// Save-as-new uses POST with new name; duplicate name must return 409.
	respDup, _ := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", map[string]any{
		"name": "CF标准6节点", "node_ids": []int{1, 2, 4},
	})
	if respDup.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate plan name, got %d", respDup.StatusCode)
	}
	plan7 := createPlanWithNodes("CF加直连7节点", []int{1, 2, 4})
	if len(plan7.NodeIDs) != 3 || len(plan7.InboundBindings) != 7 {
		t.Fatalf("expected plan7 node_ids=3 bindings=7, got %+v", plan7)
	}

	user6Cli, user6 := registerMember("INV-P6", "member_p6", plan6.ID)
	user7Cli, user7 := registerMember("INV-P7", "member_p7", plan7.ID)

	// Verify 1 client per inbound in 3x-ui (2 for user6, 3 for user7) and 1x traffic metering.
	mockXUI.mu.Lock()
	u6Clients := 0
	u7Clients := 0
	for email, cl := range mockXUI.clients {
		if strings.HasPrefix(email, "member_p6-in") {
			u6Clients++
			cl.Up = 10 * 1024 * 1024
			cl.Down = 20 * 1024 * 1024
		}
		if strings.HasPrefix(email, "member_p7-in") {
			u7Clients++
			cl.Up = 10 * 1024 * 1024
			cl.Down = 20 * 1024 * 1024
		}
	}
	mockXUI.mu.Unlock()
	if u6Clients != 2 || u7Clients != 3 {
		t.Fatalf("expected 1 client per inbound (u6=2, u7=3), got u6=%d u7=%d", u6Clients, u7Clients)
	}

	// Trigger sync and confirm 1x billing (not 3x per CF IP!).
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync failed (%d): %s", resp.StatusCode, string(raw))
	}
	u6AfterSync, _ := st.GetUserByID(context.Background(), user6.ID)
	u7AfterSync, _ := st.GetUserByID(context.Background(), user7.ID)
	const oneInboundBytes = 30 * 1024 * 1024
	if u6AfterSync.TrafficUsedBytes != 2*oneInboundBytes || u7AfterSync.TrafficUsedBytes != 3*oneInboundBytes {
		t.Fatalf("expected 1x per-inbound billing u6=%d u7=%d, got u6=%d u7=%d",
			2*oneInboundBytes, 3*oneInboundBytes, u6AfterSync.TrafficUsedBytes, u7AfterSync.TrafficUsedBytes)
	}

	_, _ = pr.ProbeOnce(context.Background())
	p6Proxies, _ := assertConsistency("plan6_initial", user6Cli, user6, 6)
	p7Proxies, p7URIs := assertConsistency("plan7_initial", user7Cli, user7, 7)

	// Verify no internal/empty host in any emitted node and #4 is port 8443 REALITY.
	for _, px := range append(p6Proxies, p7Proxies...) {
		srvHost, _ := px["server"].(string)
		if srvHost == "" || srvHost == "127.0.0.1" || srvHost == "0.0.0.0" {
			t.Fatalf("leaked internal/empty host in subscription: %+v", px)
		}
	}
	if p7Proxies[6]["server"] != "203.0.113.10" || p7Proxies[6]["port"] != 8443 {
		t.Fatalf("plan7 #4 direct node mismatch: %+v", p7Proxies[6])
	}
	if !strings.Contains(p7URIs[6], "security=reality") || !strings.Contains(p7URIs[6], ":8443?") {
		t.Fatalf("plan7 #4 direct V2Ray URI mismatch: %s", p7URIs[6])
	}

	// 5. CF Pool remote refresh succeeds -> adds 1 remote IP (total 4) -> BOTH plans update automatically on next sub refresh without resetting user identity!
	remoteMode.Store(0)
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/cf-pool/refresh", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cf-pool refresh failed (%d): %s", resp.StatusCode, string(raw))
	}
	_, _ = pr.ProbeOnce(context.Background())
	assertConsistency("plan6_after_pool_refresh", user6Cli, user6, 8)
	assertConsistency("plan7_after_pool_refresh", user7Cli, user7, 9)

	// Confirm user identities untouched!
	u6Fresh, _ := st.GetUserByID(context.Background(), user6.ID)
	u7Fresh, _ := st.GetUserByID(context.Background(), user7.ID)
	if u6Fresh.ClientUUID != user6.ClientUUID || u6Fresh.SubToken != user6.SubToken || u6Fresh.XUIEmail != user6.XUIEmail ||
		u7Fresh.ClientUUID != user7.ClientUUID || u7Fresh.SubToken != user7.SubToken || u7Fresh.XUIEmail != user7.XUIEmail {
		t.Fatalf("pool update unexpectedly mutated user identities!")
	}

	// 6. CF Pool remote failures (500, HTML, CIDR, empty) return non-200 error, leak no secret in error/last_error, and preserve 4 addresses!
	for _, fm := range []int32{1, 2, 3, 4} {
		remoteMode.Store(fm)
		r, b := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/cf-pool/refresh", nil)
		if r.StatusCode == http.StatusOK {
			t.Fatalf("remote failure mode %d must NOT return 200 OK: %s", fm, string(b))
		}
		var errBody struct {
			Error string               `json:"error"`
			Pool  nodecatalog.PoolView `json:"pool"`
		}
		if err := json.Unmarshal(b, &errBody); err != nil {
			t.Fatalf("unmarshal failure response: %v body=%s", err, string(b))
		}
		if errBody.Error == "" || errBody.Pool.LastError == "" {
			t.Fatalf("expected non-empty error & last_error for mode %d: %+v", fm, errBody)
		}
		if strings.Contains(errBody.Error, "SECRET_SIM_TOKEN") || strings.Contains(errBody.Pool.LastError, "SECRET_SIM_TOKEN") {
			t.Fatalf("remote failure mode %d leaked secret token in error/last_error: %+v", fm, errBody)
		}
	}
	if outboundLeakedAuth.Load() {
		t.Fatalf("outbound CF pool refresh request leaked Cookie or Authorization header")
	}
	assertConsistency("plan6_after_failed_refreshes", user6Cli, user6, 8)
	assertConsistency("plan7_after_failed_refreshes", user7Cli, user7, 9)

	// 6b. Unconfiguring a node currently referenced by a plan must return 409 Conflict.
	resp, _ = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/node-catalog/1", map[string]any{
		"mode": "unconfigured",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 unconfiguring plan-referenced node #1, got %d", resp.StatusCode)
	}

	// 7. Disabling #2 in 3x-ui reduces plan6 consistently from 8 -> 4 across sub/dashboard/probe, and catalog reports disabled!
	mockXUI.mu.Lock()
	mockXUI.inbounds[1].Enable = false
	mockXUI.mu.Unlock()
	_, _ = pr.ProbeOnce(context.Background())
	assertConsistency("plan6_inbound2_disabled", user6Cli, user6, 4)

	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/node-catalog", nil)
	_ = json.Unmarshal(raw, &snap)
	if snap.Nodes[1].Enabled || snap.Nodes[1].Ready || snap.Nodes[1].NodeCount != 0 || !strings.Contains(snap.Nodes[1].Reason, "禁用") {
		t.Fatalf("expected catalog node #2 disabled reason, got %+v", snap.Nodes[1])
	}

	// Re-enable #2, and externally delete #3 from 3x-ui -> domain_user drops cleanly 1 -> 0 and catalog reports deleted!
	mockXUI.mu.Lock()
	mockXUI.inbounds[1].Enable = true
	mockXUI.inbounds = append(mockXUI.inbounds[:2], mockXUI.inbounds[3:]...)
	mockXUI.mu.Unlock()
	_, _ = pr.ProbeOnce(context.Background())
	assertConsistency("plan6_inbound2_reenabled", user6Cli, user6, 8)
	assertConsistency("domain_inbound3_deleted", domainCli, domainUser, 0)

	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/node-catalog", nil)
	_ = json.Unmarshal(raw, &snap)
	foundDeleted3 := false
	for _, n := range snap.Nodes {
		if n.InboundID == 3 {
			foundDeleted3 = true
			if n.Enabled || n.Ready || n.NodeCount != 0 || !strings.Contains(n.Reason, "删除") {
				t.Fatalf("expected deleted node #3 status, got %+v", n)
			}
		}
	}
	if !foundDeleted3 {
		t.Fatalf("expected deleted node #3 to remain visible in catalog with deleted reason")
	}
}

func TestLegacyUpgradeBeforeAfterSubscriptionParityAndEditProtection(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "legacy_83da61a.db")

	// 1. Seed a realistic 83da61a SQLite database WITHOUT plans.node_ids_json column.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	legacySchema := `
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at DATETIME NOT NULL);
CREATE TABLE plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	traffic_limit_gb REAL NOT NULL DEFAULT 0,
	traffic_rate_x10 INTEGER NOT NULL DEFAULT 10,
	valid_days INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0,
	reset_cycle TEXT NOT NULL DEFAULT 'monthly',
	inbound_bindings_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);`
	if _, err := rawDB.Exec(legacySchema); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}

	plan6Bindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "gRPC-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 1, Remark: "gRPC-CF-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 1, Remark: "gRPC-CF-03", PublicHost: "198.51.100.3", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 2, Remark: "WS-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
		{InboundID: 2, Remark: "WS-CF-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
		{InboundID: 2, Remark: "WS-CF-03", PublicHost: "198.51.100.3", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
	}
	plan7Bindings := append(append([]model.PlanInboundBinding{}, plan6Bindings...), model.PlanInboundBinding{
		InboundID: 4, Remark: "REALITY-Direct", PublicHost: "203.0.113.10", PublicPort: 8443, SNI: "www.example.com", Flow: "xtls-rprx-vision",
	})
	// Also seed an interleaved legacy plan (cannot be force-merged, must remain editable losslessly!).
	interleavedBindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "Mix-1", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 2, Remark: "Mix-2", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
		{InboundID: 1, Remark: "Mix-3", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
	}
	b6, _ := json.Marshal(plan6Bindings)
	b7, _ := json.Marshal(plan7Bindings)
	bMix, _ := json.Marshal(interleavedBindings)
	for _, row := range []struct {
		name string
		json string
	}{
		{"Legacy-Plan-6", string(b6)},
		{"Legacy-Plan-7", string(b7)},
		{"Legacy-Interleaved", string(bMix)},
	} {
		if _, err := rawDB.Exec(`INSERT INTO plans(name, traffic_limit_gb, valid_days, device_limit, reset_cycle, inbound_bindings_json, created_at, updated_at) VALUES(?, 100, 30, 3, 'monthly', ?, ?, ?)`,
			row.name, row.json, nowStr, nowStr); err != nil {
			t.Fatalf("insert legacy plan %s: %v", row.name, err)
		}
	}
	_ = rawDB.Close()

	// 2. Open with upgraded Store (idempotent additive migration of plans.node_ids_json).
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open upgraded store: %v", err)
	}
	defer st.Close()

	mockXUI := newNodeCatalogSimXUI()
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	cfg := config.Config{DataDir: tmpDir, DBPath: dbPath, DownloadsDir: filepath.Join(tmpDir, "downloads"), SyncInterval: time.Minute, ProbeInterval: time.Minute}
	authMgr := auth.NewManager("legacy-upgrade-secret", false)
	sy := syncer.New(st, time.Minute, nil)
	pr := probe.New(st, time.Minute, nil)
	srv := server.New(cfg, st, authMgr, sy, pr, nil)
	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	adminCli := newHTTPClient(t)
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Upgrade Test", "username": "admin", "password": "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin: %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName: "Upgrade Test", PublicBaseURL: portalTS.URL,
		XUI: model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: mockXUI.token, APIVersion: model.XUIAPIVersionV3},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings: %d %s", resp.StatusCode, string(raw))
	}

	// Register a member on Legacy-Plan-7 (id=2) BEFORE node-catalog bootstrap runs!
	plansBefore, _ := st.ListPlans(context.Background())
	var plan7ID, planMixID int64
	for _, p := range plansBefore {
		if p.Name == "Legacy-Plan-7" {
			plan7ID = p.ID
		}
		if p.Name == "Legacy-Interleaved" {
			planMixID = p.ID
		}
	}
	resp, _ = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code": "UPGRADE-7", "plan_id": plan7ID, "max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed: %d", resp.StatusCode)
	}
	memCli := newHTTPClient(t)
	resp, raw = doJSONReq(t, memCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "UPGRADE-7", "username": "legacy_user7", "password": "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register legacy_user7: %d %s", resp.StatusCode, string(raw))
	}
	var reg struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &reg)

	// Capture EXACT raw Clash & V2Ray subscriptions BEFORE migration!
	getRaw := func(u string) string {
		r, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", u, r.StatusCode, string(b))
		}
		return string(b)
	}
	clashBefore := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=clash")
	v2rayBefore := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=v2ray")

	// 3. Trigger GET /api/admin/node-catalog -> lossless extraction!
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/node-catalog", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET node-catalog: %d %s", resp.StatusCode, string(raw))
	}
	var snap nodecatalog.CatalogSnapshot
	_ = json.Unmarshal(raw, &snap)
	if len(snap.Pool.Addresses) != 3 {
		t.Fatalf("expected 3 extracted CF pool addresses, got %v", snap.Pool.Addresses)
	}
	for _, addr := range snap.Pool.Addresses {
		if addr == "203.0.113.10" {
			t.Fatalf("direct IP leaked into extracted CF pool!")
		}
	}

	// 4. Compare Clash & V2Ray subscriptions AFTER migration -> MUST BE BYTE-FOR-BYTE IDENTICAL!
	clashAfter := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=clash")
	v2rayAfter := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=v2ray")
	if clashBefore != clashAfter {
		t.Fatalf("Clash subscription changed after migration!\nBEFORE:\n%s\nAFTER:\n%s", clashBefore, clashAfter)
	}
	if v2rayBefore != v2rayAfter {
		t.Fatalf("V2Ray subscription changed after migration!\nBEFORE:\n%s\nAFTER:\n%s", v2rayBefore, v2rayAfter)
	}

	// 5. Verify Legacy-Plan-6 & Legacy-Plan-7 migrated to node_ids, while Legacy-Interleaved stayed untouched in legacy mode!
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/plans", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET plans failed: %d %s", resp.StatusCode, string(raw))
	}
	var plansOut struct {
		Plans []model.Plan `json:"plans"`
	}
	_ = json.Unmarshal(raw, &plansOut)
	for _, p := range plansOut.Plans {
		switch p.Name {
		case "Legacy-Plan-6":
			if len(p.NodeIDs) != 2 || len(p.InboundBindings) != 6 {
				t.Fatalf("Legacy-Plan-6 mismatch: %+v", p)
			}
		case "Legacy-Plan-7":
			if len(p.NodeIDs) != 3 || len(p.InboundBindings) != 7 {
				t.Fatalf("Legacy-Plan-7 mismatch: %+v", p)
			}
		case "Legacy-Interleaved":
			if len(p.NodeIDs) != 0 || len(p.InboundBindings) != 3 {
				t.Fatalf("Legacy-Interleaved must remain untouched in legacy mode, got %+v", p)
			}
		}
	}

	// 6. Unmigrated legacy plan cannot silently lose config when PUT sends node_ids: [] without inbound_bindings.
	resp, _ = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/plans/"+itoa64(planMixID), map[string]any{
		"name":             "Legacy-Interleaved",
		"traffic_limit_gb": 200,
		"node_ids":         []int{},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 preventing silent legacy loss when node_ids=[] omits inbound_bindings, got %d", resp.StatusCode)
	}

	// 7. Unmigrated legacy plan CAN still be edited and saved losslessly with original inbound_bindings (even if client echoes node_ids: []).
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/plans/"+itoa64(planMixID), map[string]any{
		"name":             "Legacy-Interleaved-Edited",
		"traffic_limit_gb": 200,
		"node_ids":         []int{},
		"inbound_bindings": interleavedBindings,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected legacy edit to succeed (%d): %s", resp.StatusCode, string(raw))
	}
	editedMix, _ := st.GetPlan(context.Background(), planMixID)
	if len(editedMix.NodeIDs) != 0 || len(editedMix.InboundBindings) != 3 || editedMix.InboundBindings[1].InboundID != 2 {
		t.Fatalf("legacy plan edit lost bindings or order: %+v", editedMix)
	}

	// 8. Verify backup snapshot exists and concurrent reads/updates stay race-free.
	if _, ok, err := st.GetLegacyPlansBackup(context.Background()); err != nil || !ok {
		t.Fatalf("expected legacy plans backup snapshot to exist, ok=%v err=%v", ok, err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = fetchSubNodes(t, portalTS.URL, reg.User.SubToken)
		}()
	}
	wg.Wait()
}

func TestParallelFirstLoadPlansAndNodeCatalogBootstrapConsistency(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "parallel_first_load.db")

	// Seed an 83da61a legacy DB without plans.node_ids_json.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	legacySchema := `
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at DATETIME NOT NULL);
CREATE TABLE plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	traffic_limit_gb REAL NOT NULL DEFAULT 0,
	traffic_rate_x10 INTEGER NOT NULL DEFAULT 10,
	valid_days INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0,
	reset_cycle TEXT NOT NULL DEFAULT 'monthly',
	inbound_bindings_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);`
	if _, err := rawDB.Exec(legacySchema); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}

	plan6Bindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "gRPC-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 1, Remark: "gRPC-CF-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 1, Remark: "gRPC-CF-03", PublicHost: "198.51.100.3", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 2, Remark: "WS-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
		{InboundID: 2, Remark: "WS-CF-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
		{InboundID: 2, Remark: "WS-CF-03", PublicHost: "198.51.100.3", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
	}
	plan7Bindings := append(append([]model.PlanInboundBinding{}, plan6Bindings...), model.PlanInboundBinding{
		InboundID: 4, Remark: "REALITY-Direct", PublicHost: "203.0.113.10", PublicPort: 8443, SNI: "www.example.com", Flow: "xtls-rprx-vision",
	})
	interleavedBindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "Mix-1", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 2, Remark: "Mix-2", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
		{InboundID: 1, Remark: "Mix-3", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
	}
	b6, _ := json.Marshal(plan6Bindings)
	b7, _ := json.Marshal(plan7Bindings)
	bMix, _ := json.Marshal(interleavedBindings)
	for _, row := range []struct {
		name string
		json string
	}{
		{"Legacy-Plan-6", string(b6)},
		{"Legacy-Plan-7", string(b7)},
		{"Legacy-Interleaved", string(bMix)},
	} {
		if _, err := rawDB.Exec(`INSERT INTO plans(name, traffic_limit_gb, valid_days, device_limit, reset_cycle, inbound_bindings_json, created_at, updated_at) VALUES(?, 100, 30, 3, 'monthly', ?, ?, ?)`,
			row.name, row.json, nowStr, nowStr); err != nil {
			t.Fatalf("insert legacy plan %s: %v", row.name, err)
		}
	}
	_ = rawDB.Close()

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Wrap mock XUI with a controllable gate on /panel/api/inbounds/list so parallel first-load overlaps deterministically.
	mockXUI := newNodeCatalogSimXUI()
	var gateOn atomic.Bool
	var listCalls atomic.Int32
	listStarted := make(chan struct{})
	releaseList := make(chan struct{})
	var listSignaled atomic.Bool

	xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panel/api/inbounds/list" && r.Method == http.MethodGet && gateOn.Load() {
			listCalls.Add(1)
			if listSignaled.CompareAndSwap(false, true) {
				close(listStarted)
			}
			<-releaseList
		}
		mockXUI.ServeHTTP(w, r)
	}))
	defer xuiTS.Close()

	cfg := config.Config{DataDir: tmpDir, DBPath: dbPath, DownloadsDir: filepath.Join(tmpDir, "downloads"), SyncInterval: time.Minute, ProbeInterval: time.Minute}
	authMgr := auth.NewManager("parallel-firstload-secret", false)
	sy := syncer.New(st, time.Minute, nil)
	pr := probe.New(st, time.Minute, nil)
	srv := server.New(cfg, st, authMgr, sy, pr, nil)
	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	adminCli := newHTTPClient(t)
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "First Load Sim", "username": "admin", "password": "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin: %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName: "First Load Sim", PublicBaseURL: portalTS.URL,
		XUI: model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: mockXUI.token, APIVersion: model.XUIAPIVersionV3},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings: %d %s", resp.StatusCode, string(raw))
	}

	// Register member on Legacy-Plan-7 BEFORE first admin load and capture pre-migration subscriptions!
	plansBefore, _ := st.ListPlans(context.Background())
	var plan6ID, plan7ID int64
	for _, p := range plansBefore {
		if p.Name == "Legacy-Plan-6" {
			plan6ID = p.ID
		}
		if p.Name == "Legacy-Plan-7" {
			plan7ID = p.ID
		}
	}
	resp, _ = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code": "FIRSTLOAD-7", "plan_id": plan7ID, "max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite: %d", resp.StatusCode)
	}
	memCli := newHTTPClient(t)
	resp, raw = doJSONReq(t, memCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "FIRSTLOAD-7", "username": "firstload_u7", "password": "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register member: %d %s", resp.StatusCode, string(raw))
	}
	var reg struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &reg)

	getRaw := func(u string) string {
		r, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", u, r.StatusCode, string(b))
		}
		return string(b)
	}
	clashBefore := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=clash")
	v2rayBefore := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=v2ray")

	// Confirm still unbootstrapped before admin UI first load.
	if done, _ := st.IsNodeCatalogBootstrapped(context.Background()); done {
		t.Fatalf("expected unbootstrapped before admin first load")
	}

	// Simulate a mid-bootstrap DB failure on the first attempt -> verify complete atomic rollback
	// and unchanged subscriptions before retrying parallel first load!
	rawTrigDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open trigger sqlite: %v", err)
	}
	if _, err := rawTrigDB.Exec(`PRAGMA busy_timeout = 5000;`); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if _, err := rawTrigDB.Exec(`
		CREATE TRIGGER fail_http_bootstrap_plan7 BEFORE UPDATE ON plans
		WHEN NEW.id = ` + itoa64(plan7ID) + `
		BEGIN
			SELECT RAISE(ABORT, 'simulated mid-bootstrap failure');
		END;
	`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	respFail, _ := doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/node-catalog", nil)
	if respFail.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500 on simulated mid-bootstrap DB failure, got %d", respFail.StatusCode)
	}
	if done, _ := st.IsNodeCatalogBootstrapped(context.Background()); done {
		t.Fatalf("failed bootstrap must not set bootstrapped marker")
	}
	if cat, _ := st.GetNodeCatalog(context.Background()); len(cat.Entries) != 0 {
		t.Fatalf("failed bootstrap must roll back catalog, got %+v", cat.Entries)
	}
	if pool, _ := st.GetCFPool(context.Background()); len(pool.EffectiveAddresses()) != 0 {
		t.Fatalf("failed bootstrap must roll back pool, got %+v", pool)
	}
	if clashMid := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=clash"); clashMid != clashBefore {
		t.Fatalf("Clash subscription changed after rolled-back bootstrap")
	}
	if _, err := rawTrigDB.Exec(`DROP TRIGGER fail_http_bootstrap_plan7;`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	_ = rawTrigDB.Close()

	// Simulate frontend first load firing GET /api/admin/plans and GET /api/admin/node-catalog IN PARALLEL!
	gateOn.Store(true)
	type httpRes struct {
		status int
		body   []byte
	}
	plansResCh := make(chan httpRes, 1)
	catalogResCh := make(chan httpRes, 1)

	startBarrier := make(chan struct{})
	go func() {
		<-startBarrier
		r, b := doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/plans", nil)
		plansResCh <- httpRes{status: r.StatusCode, body: b}
	}()
	go func() {
		<-startBarrier
		r, b := doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/node-catalog", nil)
		catalogResCh <- httpRes{status: r.StatusCode, body: b}
	}()
	close(startBarrier)

	// Wait until leader hits 3x-ui list inbounds, give follower a brief moment to join the singleflight, then release.
	<-listStarted
	time.Sleep(25 * time.Millisecond)
	close(releaseList)

	plansRes := <-plansResCh
	catalogRes := <-catalogResCh
	gateOn.Store(false)

	if plansRes.status != http.StatusOK {
		t.Fatalf("parallel GET /api/admin/plans failed (%d): %s", plansRes.status, string(plansRes.body))
	}
	if catalogRes.status != http.StatusOK {
		t.Fatalf("parallel GET /api/admin/node-catalog failed (%d): %s", catalogRes.status, string(catalogRes.body))
	}
	if calls := listCalls.Load(); calls < 1 || calls > 2 {
		t.Fatalf("expected 1..2 3x-ui inbound fetches during parallel first load, got %d", calls)
	}

	var plansOut struct {
		Plans []model.Plan `json:"plans"`
	}
	if err := json.Unmarshal(plansRes.body, &plansOut); err != nil {
		t.Fatalf("unmarshal plans: %v", err)
	}
	var loadedPlan6 model.Plan
	for _, p := range plansOut.Plans {
		switch p.Name {
		case "Legacy-Plan-6":
			loadedPlan6 = p
			if len(p.NodeIDs) != 2 || p.NodeIDs[0] != 1 || p.NodeIDs[1] != 2 {
				t.Fatalf("parallel first-load GET /plans returned stale Legacy-Plan-6 node_ids=%v, want [1 2]", p.NodeIDs)
			}
		case "Legacy-Plan-7":
			if len(p.NodeIDs) != 3 || p.NodeIDs[2] != 4 {
				t.Fatalf("parallel first-load GET /plans returned stale Legacy-Plan-7 node_ids=%v, want [1 2 4]", p.NodeIDs)
			}
		case "Legacy-Interleaved":
			if len(p.NodeIDs) != 0 || len(p.InboundBindings) != 3 {
				t.Fatalf("Legacy-Interleaved must stay untouched: %+v", p)
			}
		}
	}

	var snap nodecatalog.CatalogSnapshot
	if err := json.Unmarshal(catalogRes.body, &snap); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	if len(snap.Pool.Addresses) != 3 || snap.Pool.RefCount != 2 {
		t.Fatalf("unexpected catalog snapshot on parallel first load: %+v", snap.Pool)
	}

	// Simulate UI editing Legacy-Plan-6 quota using the EXACT plan returned by first-load GET /api/admin/plans:
	// because GET /plans returned migrated node_ids=[1,2], saving keeps it migrated!
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/plans/"+itoa64(plan6ID), map[string]any{
		"name":             loadedPlan6.Name,
		"description":      "updated quota",
		"traffic_limit_gb": 200,
		"valid_days":       loadedPlan6.ValidDays,
		"device_limit":     loadedPlan6.DeviceLimit,
		"reset_cycle":      loadedPlan6.ResetCycle,
		"node_ids":         loadedPlan6.NodeIDs,
		"inbound_bindings": loadedPlan6.InboundBindings,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("UI save after parallel first load failed (%d): %s", resp.StatusCode, string(raw))
	}
	afterSave, _ := st.GetPlan(context.Background(), plan6ID)
	if len(afterSave.NodeIDs) != 2 || afterSave.NodeIDs[0] != 1 || afterSave.NodeIDs[1] != 2 || afterSave.TrafficLimitGB != 200 {
		t.Fatalf("UI save regressed migrated plan back to legacy! got %+v", afterSave)
	}

	// Verify Clash & V2Ray subscriptions remain byte-for-byte identical after parallel first-load bootstrap!
	clashAfter := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=clash")
	v2rayAfter := getRaw(portalTS.URL + "/sub/" + reg.User.SubToken + "?format=v2ray")
	if clashBefore != clashAfter {
		t.Fatalf("Clash subscription changed after parallel first-load bootstrap")
	}
	if v2rayBefore != v2rayAfter {
		t.Fatalf("V2Ray subscription changed after parallel first-load bootstrap")
	}
}

func itoa64(v int64) string {
	return strings.TrimSpace(string(mustJSON(v)))
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
