package xui_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type mockClient struct {
	InboundID  int
	UUID       string
	Email      string
	Enable     bool
	LimitIP    int
	Up         int64
	Down       int64
	ExpiryTime int64
}

type mockXUIServer struct {
	mu            sync.Mutex
	mode          string // "v3" or "v2"
	subPath       string
	bearerToken   string
	username      string
	password      string
	sessionCookie string
	expireOnce    bool
	expiredDone   bool
	loginCalls    int
	inbounds      []xui.Inbound
	clients       map[string]*mockClient // email -> client
}

func newMockXUI(mode, subPath string) *mockXUIServer {
	return &mockXUIServer{
		mode:          mode,
		subPath:       subPath,
		bearerToken:   "mock-v3-token-123",
		username:      "paneladmin",
		password:      "panelpass",
		sessionCookie: "sid-valid-1",
		clients:       make(map[string]*mockClient),
		inbounds: []xui.Inbound{
			{
				ID:             1,
				Remark:         "HK-WS",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           18443,
				Protocol:       "vless",
				Settings:       `{"clients":[],"decryption":"none"}`,
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws","host":"ws.example.com"}}`,
			},
		},
	}
}

func (m *mockXUIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if m.subPath != "" {
		if !strings.HasPrefix(path, m.subPath) {
			http.NotFound(w, r)
			return
		}
		path = strings.TrimPrefix(path, m.subPath)
	}

	if path == "/login" && r.Method == http.MethodPost {
		_ = r.ParseForm()
		m.mu.Lock()
		m.loginCalls++
		ok := r.FormValue("username") == m.username && r.FormValue("password") == m.password
		if ok {
			m.sessionCookie = "sid-valid-" + strconv.Itoa(m.loginCalls)
		}
		cookieVal := m.sessionCookie
		m.mu.Unlock()
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":false,"msg":"bad credentials"}`))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "3x-ui", Value: cookieVal, Path: "/"})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"msg":"ok"}`))
		return
	}

	// Auth check
	if !m.checkAuth(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	if path == "/panel/api/inbounds/list" && r.Method == http.MethodGet {
		m.mu.Lock()
		out := make([]xui.Inbound, len(m.inbounds))
		copy(out, m.inbounds)
		for i := range out {
			var stats []xui.ClientTraffic
			for _, cl := range m.clients {
				if cl.InboundID == out[i].ID {
					stats = append(stats, xui.ClientTraffic{
						InboundID: cl.InboundID,
						Email:     cl.Email,
						Enable:    cl.Enable,
						Up:        cl.Up,
						Down:      cl.Down,
					})
				}
			}
			out[i].ClientStats = stats
		}
		m.mu.Unlock()
		if m.mode == "v3" {
			// Real 3x-ui v3.x returns settings and streamSettings as JSON objects.
			v3Out := make([]map[string]any, 0, len(out))
			for _, ib := range out {
				v3Out = append(v3Out, map[string]any{
					"id":             ib.ID,
					"up":             ib.Up,
					"down":           ib.Down,
					"total":          ib.Total,
					"remark":         ib.Remark,
					"enable":         ib.Enable,
					"listen":         ib.Listen,
					"port":           ib.Port,
					"protocol":       ib.Protocol,
					"settings":       json.RawMessage(ib.Settings),
					"streamSettings": json.RawMessage(ib.StreamSettings),
					"tag":            ib.Tag,
					"clientStats":    ib.ClientStats,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": v3Out})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": out})
		return
	}

	if m.mode == "v3" {
		m.handleV3(w, r, path)
		return
	}
	m.handleV2(w, r, path)
}

func (m *mockXUIServer) checkAuth(r *http.Request) bool {
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
		return strings.TrimPrefix(authz, "Bearer ") == m.bearerToken
	}
	c, err := r.Cookie("3x-ui")
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.expireOnce && !m.expiredDone {
		m.expiredDone = true
		return false
	}
	return c.Value == m.sessionCookie
}

func (m *mockXUIServer) parseIncomingClient(r *http.Request) (int, map[string]any, error) {
	var body struct {
		ID       int    `json:"id"`
		Settings string `json:"settings"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return 0, nil, err
	}
	var set struct {
		Clients []map[string]any `json:"clients"`
	}
	if err := json.Unmarshal([]byte(body.Settings), &set); err != nil || len(set.Clients) == 0 {
		return 0, nil, http.ErrBodyNotAllowed
	}
	return body.ID, set.Clients[0], nil
}

func (m *mockXUIServer) handleV3(w http.ResponseWriter, r *http.Request, path string) {
	switch {
	case path == "/panel/api/clients/add" && r.Method == http.MethodPost:
		var body struct {
			Client     map[string]any `json:"client"`
			InboundIds []int          `json:"inboundIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.InboundIds) == 0 || body.Client == nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		cl := body.Client
		inID := body.InboundIds[0]
		email, _ := cl["email"].(string)
		uuidStr, _ := cl["id"].(string)
		enable, _ := cl["enable"].(bool)
		limitIP, _ := cl["limitIp"].(float64)
		m.mu.Lock()
		m.clients[email] = &mockClient{InboundID: inID, UUID: uuidStr, Email: email, Enable: enable, LimitIP: int(limitIP)}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true,"msg":"added"}`))

	case strings.HasPrefix(path, "/panel/api/clients/update/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(path, "/panel/api/clients/update/")
		var cl map[string]any
		if err := json.NewDecoder(r.Body).Decode(&cl); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		existing, ok := m.clients[email]
		if ok {
			if id, ok := cl["id"].(string); ok && id != "" {
				existing.UUID = id
			}
			if en, ok := cl["enable"].(bool); ok {
				existing.Enable = en
			}
			if lip, ok := cl["limitIp"].(float64); ok {
				existing.LimitIP = int(lip)
			}
		}
		m.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":false,"msg":"not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"msg":"updated"}`))

	case strings.HasPrefix(path, "/panel/api/clients/del/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(path, "/panel/api/clients/del/")
		m.mu.Lock()
		delete(m.clients, email)
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true,"msg":"deleted"}`))

	case strings.HasPrefix(path, "/panel/api/clients/traffic/") && r.Method == http.MethodGet:
		email := strings.TrimPrefix(path, "/panel/api/clients/traffic/")
		m.mu.Lock()
		cl, ok := m.clients[email]
		m.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":true,"obj":null}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj": xui.ClientTraffic{
				InboundID: cl.InboundID,
				Email:     cl.Email,
				Enable:    cl.Enable,
				Up:        cl.Up,
				Down:      cl.Down,
			},
		})

	case strings.HasPrefix(path, "/panel/api/clients/resetTraffic/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(path, "/panel/api/clients/resetTraffic/")
		m.mu.Lock()
		if cl, ok := m.clients[email]; ok {
			cl.Up = 0
			cl.Down = 0
		}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true,"msg":"reset"}`))

	default:
		http.NotFound(w, r)
	}
}

func (m *mockXUIServer) handleV2(w http.ResponseWriter, r *http.Request, path string) {
	switch {
	case path == "/panel/api/inbounds/addClient" && r.Method == http.MethodPost:
		inID, cl, err := m.parseIncomingClient(r)
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		email, _ := cl["email"].(string)
		uuidStr, _ := cl["id"].(string)
		enable, _ := cl["enable"].(bool)
		limitIP, _ := cl["limitIp"].(float64)
		m.mu.Lock()
		m.clients[email] = &mockClient{InboundID: inID, UUID: uuidStr, Email: email, Enable: enable, LimitIP: int(limitIP)}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true,"msg":"added"}`))

	case strings.HasPrefix(path, "/panel/api/inbounds/updateClient/") && r.Method == http.MethodPost:
		oldUUID := strings.TrimPrefix(path, "/panel/api/inbounds/updateClient/")
		_, cl, err := m.parseIncomingClient(r)
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		var target *mockClient
		for _, c := range m.clients {
			if c.UUID == oldUUID {
				target = c
				break
			}
		}
		if target != nil {
			if id, ok := cl["id"].(string); ok && id != "" {
				target.UUID = id
			}
			if en, ok := cl["enable"].(bool); ok {
				target.Enable = en
			}
			if lip, ok := cl["limitIp"].(float64); ok {
				target.LimitIP = int(lip)
			}
		}
		m.mu.Unlock()
		if target == nil {
			_, _ = w.Write([]byte(`{"success":false,"msg":"not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"msg":"updated"}`))

	case strings.Contains(path, "/delClient/") && r.Method == http.MethodPost:
		parts := strings.Split(path, "/delClient/")
		key := parts[len(parts)-1]
		m.mu.Lock()
		for email, c := range m.clients {
			if c.UUID == key || c.Email == key {
				delete(m.clients, email)
			}
		}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true,"msg":"deleted"}`))

	case strings.HasPrefix(path, "/panel/api/inbounds/getClientTraffics/") && r.Method == http.MethodGet:
		email := strings.TrimPrefix(path, "/panel/api/inbounds/getClientTraffics/")
		m.mu.Lock()
		cl, ok := m.clients[email]
		m.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":true,"obj":null}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj": xui.ClientTraffic{
				InboundID: cl.InboundID,
				Email:     cl.Email,
				Enable:    cl.Enable,
				Up:        cl.Up,
				Down:      cl.Down,
			},
		})

	case strings.Contains(path, "/resetClientTraffic/") && r.Method == http.MethodPost:
		parts := strings.Split(path, "/resetClientTraffic/")
		email := parts[len(parts)-1]
		m.mu.Lock()
		if cl, ok := m.clients[email]; ok {
			cl.Up = 0
			cl.Down = 0
		}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true,"msg":"reset"}`))

	default:
		http.NotFound(w, r)
	}
}

func TestXUIClientV3BearerWithSubPath(t *testing.T) {
	mock := newMockXUI("v3", "/secret-panel")
	ts := httptest.NewServer(mock)
	defer ts.Close()

	cli, err := xui.NewClient(model.XUIConfig{
		BaseURL:    ts.URL + "/secret-panel",
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "mock-v3-token-123",
		APIVersion: model.XUIAPIVersionAuto,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	ctx := context.Background()
	inbounds, ver, err := cli.TestConnection(ctx)
	if err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if ver != model.XUIAPIVersionV3 {
		t.Fatalf("expected auto-detected v3, got %s", ver)
	}
	if len(inbounds) != 1 {
		t.Fatalf("expected 1 inbound, got %d", len(inbounds))
	}

	spec := xui.ClientSpec{
		InboundID: 1,
		UUID:      "11111111-1111-1111-1111-111111111111",
		Email:     "alice-in1",
		Enable:    true,
		LimitIP:   3,
		Protocol:  "vless",
	}
	if err := cli.AddClient(ctx, spec); err != nil {
		t.Fatalf("add client: %v", err)
	}

	// Simulate traffic
	mock.mu.Lock()
	mock.clients["alice-in1"].Up = 1024
	mock.clients["alice-in1"].Down = 4096
	mock.mu.Unlock()

	tr, err := cli.GetClientTraffic(ctx, "alice-in1")
	if err != nil || tr == nil || tr.Up != 1024 || tr.Down != 4096 {
		t.Fatalf("unexpected traffic: %+v err=%v", tr, err)
	}

	// Rotate UUID & disable
	spec.UUID = "22222222-2222-2222-2222-222222222222"
	spec.Enable = false
	if err := cli.UpdateClient(ctx, "11111111-1111-1111-1111-111111111111", spec); err != nil {
		t.Fatalf("update client: %v", err)
	}
	mock.mu.Lock()
	if mock.clients["alice-in1"].UUID != spec.UUID || mock.clients["alice-in1"].Enable {
		t.Fatalf("expected updated uuid & disabled client, got %+v", mock.clients["alice-in1"])
	}
	mock.mu.Unlock()

	if err := cli.ResetClientTraffic(ctx, 1, "alice-in1"); err != nil {
		t.Fatalf("reset traffic: %v", err)
	}
	tr, _ = cli.GetClientTraffic(ctx, "alice-in1")
	if tr.Up != 0 || tr.Down != 0 {
		t.Fatalf("expected zero traffic after reset, got %+v", tr)
	}

	if err := cli.DeleteClient(ctx, 1, "alice-in1", spec.UUID); err != nil {
		t.Fatalf("delete client: %v", err)
	}
	tr, _ = cli.GetClientTraffic(ctx, "alice-in1")
	if tr != nil {
		t.Fatalf("expected nil traffic after delete, got %+v", tr)
	}
}

func TestXUIClientV2SessionAutoDetectAndRelogin(t *testing.T) {
	mock := newMockXUI("v2", "/panel")
	mock.expireOnce = true // Force 401 on first authenticated API call to verify auto re-login
	ts := httptest.NewServer(mock)
	defer ts.Close()

	cli, err := xui.NewClient(model.XUIConfig{
		BaseURL:    ts.URL + "/panel",
		AuthMode:   model.XUIAuthSession,
		Username:   "paneladmin",
		Password:   "panelpass",
		APIVersion: model.XUIAPIVersionAuto,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	ctx := context.Background()
	_, ver, err := cli.TestConnection(ctx)
	if err != nil {
		t.Fatalf("test connection v2: %v", err)
	}
	if ver != model.XUIAPIVersionV2 {
		t.Fatalf("expected auto-detected v2, got %s", ver)
	}
	if mock.loginCalls < 2 {
		t.Fatalf("expected auto re-login after session expiry (>=2 login calls), got %d", mock.loginCalls)
	}

	spec := xui.ClientSpec{
		InboundID: 1,
		UUID:      "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
		Email:     "bob-in1",
		Enable:    true,
		LimitIP:   2,
		Protocol:  "vless",
	}
	if err := cli.AddClient(ctx, spec); err != nil {
		t.Fatalf("v2 add client: %v", err)
	}

	mock.mu.Lock()
	mock.clients["bob-in1"].Up = 500
	mock.clients["bob-in1"].Down = 1500
	mock.mu.Unlock()

	tr, err := cli.GetClientTraffic(ctx, "bob-in1")
	if err != nil || tr == nil || tr.Up+tr.Down != 2000 {
		t.Fatalf("v2 traffic mismatch: %+v err=%v", tr, err)
	}

	oldUUID := spec.UUID
	spec.UUID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	spec.Enable = false
	if err := cli.UpdateClient(ctx, oldUUID, spec); err != nil {
		t.Fatalf("v2 update client: %v", err)
	}

	if err := cli.ResetClientTraffic(ctx, 1, "bob-in1"); err != nil {
		t.Fatalf("v2 reset traffic: %v", err)
	}
	tr, _ = cli.GetClientTraffic(ctx, "bob-in1")
	if tr.Up != 0 || tr.Down != 0 {
		t.Fatalf("v2 expected 0 traffic after reset, got %+v", tr)
	}

	if err := cli.DeleteClient(ctx, 1, "bob-in1", spec.UUID); err != nil {
		t.Fatalf("v2 delete client: %v", err)
	}
}
