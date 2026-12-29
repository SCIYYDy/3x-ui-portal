package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type inboundTestMockXUI struct {
	mu       sync.Mutex
	token    string
	nextID   int
	inbounds []xui.Inbound
}

func newInboundTestMockXUI() *inboundTestMockXUI {
	return &inboundTestMockXUI{
		token:  "inbound-admin-test-token",
		nextID: 3,
		inbounds: []xui.Inbound{
			{
				ID:             1,
				Up:             4096,
				Down:           8192,
				Total:          107374182400,
				Remark:         "Demo-VLESS-WS",
				Enable:         true,
				ExpiryTime:     0,
				Listen:         "127.0.0.1",
				Port:           18443,
				Protocol:       "vless",
				Tag:            "inbound-18443",
				Settings:       `{"clients":[{"id":"existing-uuid-1","email":"alice-in1","enable":true},{"id":"existing-uuid-2","email":"bob-in1","enable":true}],"decryption":"none"}`,
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws-demo","host":"ws.demo.local"}}`,
				Sniffing:       `{"enabled":true,"destOverride":["http","tls"]}`,
			},
			{
				ID:             2,
				Up:             512,
				Down:           1024,
				Remark:         "Demo-VLESS-REALITY",
				Enable:         true,
				Listen:         "0.0.0.0",
				Port:           24443,
				Protocol:       "vless",
				Tag:            "inbound-24443",
				Settings:       `{"clients":[],"decryption":"none"}`,
				StreamSettings: `{"network":"xhttp","security":"reality","xhttpSettings":{"path":"/xhttp","host":"cdn.demo.local","mode":"auto"},"realitySettings":{"dest":"www.cloudflare.com:443","serverNames":["www.cloudflare.com"],"privateKey":"PRIV_KEY","shortIds":["abcd"]}}`,
				Sniffing:       `{"enabled":true,"destOverride":["http","tls"]}`,
			},
		},
	}
}

func (m *inboundTestMockXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+m.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	p := r.URL.Path

	switch {
	case p == "/panel/api/inbounds/list" && r.Method == http.MethodGet:
		m.mu.Lock()
		out := make([]xui.Inbound, len(m.inbounds))
		copy(out, m.inbounds)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": out})

	case p == "/panel/api/inbounds/add" && r.Method == http.MethodPost:
		var mut xui.InboundMutation
		if err := json.NewDecoder(r.Body).Decode(&mut); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		id := m.nextID
		m.nextID++
		created := xui.Inbound{
			ID:             id,
			Up:             mut.Up,
			Down:           mut.Down,
			Total:          mut.Total,
			Remark:         mut.Remark,
			Enable:         mut.Enable,
			ExpiryTime:     mut.ExpiryTime,
			Listen:         mut.Listen,
			Port:           mut.Port,
			Protocol:       mut.Protocol,
			Tag:            "inbound-" + strconv.Itoa(mut.Port),
			Settings:       mut.Settings,
			StreamSettings: mut.StreamSettings,
			Sniffing:       mut.Sniffing,
		}
		m.inbounds = append(m.inbounds, created)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": created})

	case strings.HasPrefix(p, "/panel/api/inbounds/update/") && r.Method == http.MethodPost:
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/panel/api/inbounds/update/"))
		var mut xui.InboundMutation
		if err := json.NewDecoder(r.Body).Decode(&mut); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.inbounds {
			if m.inbounds[i].ID == id {
				m.inbounds[i].Up = mut.Up
				m.inbounds[i].Down = mut.Down
				m.inbounds[i].Total = mut.Total
				m.inbounds[i].Remark = mut.Remark
				m.inbounds[i].Enable = mut.Enable
				m.inbounds[i].ExpiryTime = mut.ExpiryTime
				m.inbounds[i].Listen = mut.Listen
				m.inbounds[i].Port = mut.Port
				m.inbounds[i].Protocol = mut.Protocol
				m.inbounds[i].Settings = mut.Settings
				m.inbounds[i].StreamSettings = mut.StreamSettings
				m.inbounds[i].Sniffing = mut.Sniffing
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": m.inbounds[i]})
				return
			}
		}
		_, _ = w.Write([]byte(`{"success":false,"msg":"not found"}`))

	case strings.HasPrefix(p, "/panel/api/inbounds/setEnable/") && r.Method == http.MethodPost:
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/panel/api/inbounds/setEnable/"))
		var body struct {
			Enable bool `json:"enable"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		for i := range m.inbounds {
			if m.inbounds[i].ID == id {
				m.inbounds[i].Enable = body.Enable
			}
		}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(p, "/panel/api/inbounds/") && strings.HasSuffix(p, "/resetTraffic") && r.Method == http.MethodPost:
		mid := strings.TrimSuffix(strings.TrimPrefix(p, "/panel/api/inbounds/"), "/resetTraffic")
		id, _ := strconv.Atoi(mid)
		m.mu.Lock()
		for i := range m.inbounds {
			if m.inbounds[i].ID == id {
				m.inbounds[i].Up = 0
				m.inbounds[i].Down = 0
			}
		}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(p, "/panel/api/inbounds/del/") && r.Method == http.MethodPost:
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/panel/api/inbounds/del/"))
		m.mu.Lock()
		next := make([]xui.Inbound, 0, len(m.inbounds))
		for _, ib := range m.inbounds {
			if ib.ID != id {
				next = append(next, ib)
			}
		}
		m.inbounds = next
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case p == "/panel/api/clients/add" && r.Method == http.MethodPost:
		_, _ = w.Write([]byte(`{"success":true}`))

	default:
		http.NotFound(w, r)
	}
}

func TestAdminInboundManagementLifecycleAndPlanProtection(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:       tmpDir,
		DBPath:        filepath.Join(tmpDir, "portal_inbounds.db"),
		DownloadsDir:  filepath.Join(tmpDir, "downloads"),
		SyncInterval:  time.Minute,
		ProbeInterval: 2 * time.Minute,
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	authMgr := auth.NewManager("inbounds-e2e-secret", false)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	pr := probe.New(st, cfg.ProbeInterval, nil)
	srv := server.New(cfg, st, authMgr, sy, pr, nil)

	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	mockXUI := newInboundTestMockXUI()
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	adminCli := newHTTPClient(t)
	memberCli := newHTTPClient(t)

	// 1. Setup admin & configure 3x-ui
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Inbound Test Portal",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:      "Inbound Test Portal",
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

	// 2. GET /api/admin/xui/inbounds returns enriched fields
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/xui/inbounds", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list inbounds failed (%d): %s", resp.StatusCode, string(raw))
	}
	var listResp struct {
		Inbounds []map[string]any `json:"inbounds"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("decode list inbounds: %v", err)
	}
	if len(listResp.Inbounds) != 2 {
		t.Fatalf("expected 2 inbounds, got %d", len(listResp.Inbounds))
	}
	first := listResp.Inbounds[0]
	if first["up"].(float64) != 4096 || first["down"].(float64) != 8192 || first["ws_path"] != "/ws-demo" || first["ws_host"] != "ws.demo.local" {
		t.Fatalf("missing enriched WS fields: %+v", first)
	}
	if first["client_count"].(float64) != 2 {
		t.Fatalf("expected client_count=2 from settings.clients, got %v", first["client_count"])
	}
	if first["raw_settings"] == "" || first["raw_stream_settings"] == "" || first["raw_sniffing"] == "" {
		t.Fatalf("expected raw JSON fields to be populated")
	}
	second := listResp.Inbounds[1]
	if second["xhttp_path"] != "/xhttp" || second["xhttp_host"] != "cdn.demo.local" || second["xhttp_mode"] != "auto" || second["reality_dest"] != "www.cloudflare.com:443" {
		t.Fatalf("missing enriched XHTTP/REALITY fields: %+v", second)
	}

	// 3. POST /api/admin/xui/inbounds: validation + create structured gRPC TLS inbound
	resp, _ = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds", map[string]any{
		"remark":   "BadPort",
		"port":     70000,
		"protocol": "vless",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid port, got %d", resp.StatusCode)
	}

	resp, _ = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds", map[string]any{
		"remark":              "BadJSON",
		"port":                20001,
		"protocol":            "vless",
		"raw_stream_settings": "{not-valid-json",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid raw_stream_settings JSON, got %d", resp.StatusCode)
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds", map[string]any{
		"remark":            "JP-GRPC-TLS",
		"enable":            true,
		"listen":            "0.0.0.0",
		"port":              28443,
		"protocol":          "vless",
		"network":           "grpc",
		"security":          "tls",
		"grpc_service_name": "jp-grpc",
		"sni":               "jp.example.com",
		"cert_file":         "/etc/ssl/cert.pem",
		"key_file":          "/etc/ssl/key.pem",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create inbound failed (%d): %s", resp.StatusCode, string(raw))
	}
	var createResp struct {
		Inbound map[string]any `json:"inbound"`
	}
	_ = json.Unmarshal(raw, &createResp)
	createdID := int(createResp.Inbound["id"].(float64))
	if createdID != 3 || createResp.Inbound["grpc_service_name"] != "jp-grpc" || createResp.Inbound["sni"] != "jp.example.com" {
		t.Fatalf("unexpected created inbound: %+v", createResp.Inbound)
	}

	// 4. PUT /api/admin/xui/inbounds/1: edit remark/port/ws_path MUST preserve existing 2 clients!
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/xui/inbounds/1", map[string]any{
		"remark":   "Demo-VLESS-WS-Updated",
		"enable":   true,
		"listen":   "127.0.0.1",
		"port":     18445,
		"protocol": "vless",
		"network":  "ws",
		"security": "none",
		"ws_path":  "/ws-v2",
		"ws_host":  "ws2.demo.local",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update inbound 1 failed (%d): %s", resp.StatusCode, string(raw))
	}
	mockXUI.mu.Lock()
	ib1 := mockXUI.inbounds[0]
	mockXUI.mu.Unlock()
	if ib1.Remark != "Demo-VLESS-WS-Updated" || ib1.Port != 18445 {
		t.Fatalf("inbound 1 remark/port not updated: %+v", ib1)
	}
	if !strings.Contains(ib1.Settings, "existing-uuid-1") || !strings.Contains(ib1.Settings, "existing-uuid-2") {
		t.Fatalf("CRITICAL: updating inbound wiped existing settings.clients! settings=%s", ib1.Settings)
	}

	// 5. POST /api/admin/xui/inbounds/1/enable: toggle false then true
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds/1/enable", map[string]any{
		"enable": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable inbound failed (%d): %s", resp.StatusCode, string(raw))
	}
	mockXUI.mu.Lock()
	if mockXUI.inbounds[0].Enable {
		mockXUI.mu.Unlock()
		t.Fatalf("expected inbound 1 to be disabled")
	}
	mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds/1/enable", map[string]any{
		"enable": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enable inbound failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 6. POST /api/admin/xui/inbounds/1/reset-traffic
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds/1/reset-traffic", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset inbound traffic failed (%d): %s", resp.StatusCode, string(raw))
	}
	mockXUI.mu.Lock()
	if mockXUI.inbounds[0].Up != 0 || mockXUI.inbounds[0].Down != 0 {
		mockXUI.mu.Unlock()
		t.Fatalf("expected inbound 1 traffic to be zeroed")
	}
	mockXUI.mu.Unlock()

	// 7. Create a local Plan referencing inbound 1 & inbound 3 to test delete protection & force cascade cleanup
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", model.Plan{
		Name:           "核心研发套餐",
		TrafficLimitGB: 100,
		DeviceLimit:    3,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "WS 节点"},
			{InboundID: createdID, Remark: "JP gRPC 节点"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var planResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planResp)

	// 7a. Non-admin member gets 403 Forbidden
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     "INBOUND-MEM",
		"plan_id":  planResp.Plan.ID,
		"max_uses": 5,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "INBOUND-MEM",
		"username":    "normal_member",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register member failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, _ = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/admin/xui/inbounds", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member calling admin inbounds API, got %d", resp.StatusCode)
	}

	// 7b. DELETE inbound 3 WITHOUT force -> blocked with 409 Conflict naming "核心研发套餐"
	resp, raw = doJSONReq(t, adminCli, http.MethodDelete, portalTS.URL+"/api/admin/xui/inbounds/"+strconv.Itoa(createdID), nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when deleting plan-bound inbound without force, got %d: %s", resp.StatusCode, string(raw))
	}
	var conflictBody struct {
		Error      string   `json:"error"`
		BoundPlans []string `json:"bound_plans"`
	}
	_ = json.Unmarshal(raw, &conflictBody)
	if !strings.Contains(conflictBody.Error, "核心研发套餐") || len(conflictBody.BoundPlans) != 1 || conflictBody.BoundPlans[0] != "核心研发套餐" {
		t.Fatalf("unexpected conflict response: %+v", conflictBody)
	}

	// 7c. DELETE inbound 3 WITH ?force=true -> succeeds and cleans binding from "核心研发套餐"
	resp, raw = doJSONReq(t, adminCli, http.MethodDelete, portalTS.URL+"/api/admin/xui/inbounds/"+strconv.Itoa(createdID)+"?force=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for force delete, got %d: %s", resp.StatusCode, string(raw))
	}

	// Verify inbound 3 is gone in mock 3x-ui
	mockXUI.mu.Lock()
	for _, ib := range mockXUI.inbounds {
		if ib.ID == createdID {
			mockXUI.mu.Unlock()
			t.Fatalf("expected inbound %d to be deleted from 3x-ui", createdID)
		}
	}
	mockXUI.mu.Unlock()

	// Verify local plan now only references inbound 1 (inbound 3 cleaned up)
	updatedPlan, err := st.GetPlan(context.Background(), planResp.Plan.ID)
	if err != nil {
		t.Fatalf("get updated plan: %v", err)
	}
	if len(updatedPlan.InboundBindings) != 1 || updatedPlan.InboundBindings[0].InboundID != 1 {
		t.Fatalf("expected stale inbound %d binding to be cleaned from plan, got %+v", createdID, updatedPlan.InboundBindings)
	}

	// 8. REALITY inbound minClientVer defaults to "0.0.0" on create, and preserves configured value on edit
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds", map[string]any{
		"remark":               "US-REALITY-DefaultMinVer",
		"enable":               true,
		"listen":               "0.0.0.0",
		"port":                 29443,
		"protocol":             "vless",
		"network":              "tcp",
		"security":             "reality",
		"reality_dest":         "www.example.com:443",
		"reality_server_names": []string{"www.example.com"},
		"reality_private_key":  "PRIV_TEST_KEY",
		"reality_short_ids":    []string{"abcd1234"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create reality inbound failed (%d): %s", resp.StatusCode, string(raw))
	}
	var realityCreateResp struct {
		Inbound map[string]any `json:"inbound"`
	}
	_ = json.Unmarshal(raw, &realityCreateResp)
	if realityCreateResp.Inbound["reality_min_client_ver"] != "0.0.0" {
		t.Fatalf("expected default reality_min_client_ver=0.0.0, got: %+v", realityCreateResp.Inbound)
	}
	rawStream, _ := realityCreateResp.Inbound["raw_stream_settings"].(string)
	if !strings.Contains(rawStream, `"minClientVer":"0.0.0"`) {
		t.Fatalf("expected minClientVer=0.0.0 in created streamSettings, got: %s", rawStream)
	}
	realityID := int(realityCreateResp.Inbound["id"].(float64))

	// Create REALITY inbound with explicit minClientVer="26.3.27"
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/inbounds", map[string]any{
		"remark":                 "US-REALITY-ExplicitMinVer",
		"enable":                 true,
		"listen":                 "0.0.0.0",
		"port":                   29444,
		"protocol":               "vless",
		"network":                "tcp",
		"security":               "reality",
		"reality_dest":           "www.example.com:443",
		"reality_server_names":   []string{"www.example.com"},
		"reality_private_key":    "PRIV_TEST_KEY_2",
		"reality_short_ids":      []string{"ef56"},
		"reality_min_client_ver": "26.3.27",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create explicit reality inbound failed (%d): %s", resp.StatusCode, string(raw))
	}
	var explicitResp struct {
		Inbound map[string]any `json:"inbound"`
	}
	_ = json.Unmarshal(raw, &explicitResp)
	explicitID := int(explicitResp.Inbound["id"].(float64))
	if explicitResp.Inbound["reality_min_client_ver"] != "26.3.27" {
		t.Fatalf("expected explicit reality_min_client_ver=26.3.27, got: %+v", explicitResp.Inbound)
	}

	// Edit explicit inbound WITHOUT passing reality_min_client_ver -> must preserve "26.3.27"
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/xui/inbounds/"+strconv.Itoa(explicitID), map[string]any{
		"remark":               "US-REALITY-ExplicitMinVer-Edited",
		"enable":               true,
		"listen":               "0.0.0.0",
		"port":                 29444,
		"protocol":             "vless",
		"network":              "tcp",
		"security":             "reality",
		"reality_dest":         "www.example.com:443",
		"reality_server_names": []string{"www.example.com"},
		"reality_private_key":  "PRIV_TEST_KEY_2",
		"reality_short_ids":    []string{"ef56"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update reality inbound failed (%d): %s", resp.StatusCode, string(raw))
	}
	var editPreservedResp struct {
		Inbound map[string]any `json:"inbound"`
	}
	_ = json.Unmarshal(raw, &editPreservedResp)
	if editPreservedResp.Inbound["reality_min_client_ver"] != "26.3.27" {
		t.Fatalf("expected update without reality_min_client_ver to preserve 26.3.27, got: %+v", editPreservedResp.Inbound)
	}

	// Edit first REALITY inbound WITH explicit reality_min_client_ver="26.1.0" -> updates to "26.1.0"
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/xui/inbounds/"+strconv.Itoa(realityID), map[string]any{
		"remark":                 "US-REALITY-DefaultMinVer-Updated",
		"enable":                 true,
		"listen":                 "0.0.0.0",
		"port":                   29443,
		"protocol":               "vless",
		"network":                "tcp",
		"security":               "reality",
		"reality_dest":           "www.example.com:443",
		"reality_server_names":   []string{"www.example.com"},
		"reality_private_key":    "PRIV_TEST_KEY",
		"reality_short_ids":      []string{"abcd1234"},
		"reality_min_client_ver": "26.1.0",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update reality inbound with explicit minClientVer failed (%d): %s", resp.StatusCode, string(raw))
	}
	var editUpdatedResp struct {
		Inbound map[string]any `json:"inbound"`
	}
	_ = json.Unmarshal(raw, &editUpdatedResp)
	if editUpdatedResp.Inbound["reality_min_client_ver"] != "26.1.0" {
		t.Fatalf("expected updated reality_min_client_ver=26.1.0, got: %+v", editUpdatedResp.Inbound)
	}
}
