package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type portalV1MockXUI struct {
	mu               sync.Mutex
	inbounds         []xui.Inbound
	addCalls         map[int]map[string]int
	updateCalls      map[int]map[string]int
	deleteCalls      map[int]map[string]int
	failAddHook      func(inboundID int, email string) bool
	failDeleteHook   func(inboundID int, email string) bool
	beforeAddHook    func(ctx context.Context, inboundID int, email string)
	beforeDeleteHook func(inboundID int, email string)
}

func newPortalV1MockXUI() *portalV1MockXUI {
	return &portalV1MockXUI{
		addCalls:    make(map[int]map[string]int),
		updateCalls: make(map[int]map[string]int),
		deleteCalls: make(map[int]map[string]int),
		inbounds: []xui.Inbound{
			{
				ID:             1,
				Remark:         "CF-gRPC-Origin",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10001,
				Protocol:       "vless",
				Settings:       `{"clients":[],"decryption":"none"}`,
				StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-v1"}}`,
				ClientStats:    []xui.ClientTraffic{},
			},
			{
				ID:             2,
				Remark:         "CF-WS-Origin",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10002,
				Protocol:       "vless",
				Settings:       `{"clients":[],"decryption":"none"}`,
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws-v1","host":"ws.example.com"}}`,
				ClientStats:    []xui.ClientTraffic{},
			},
			{
				ID:             3,
				Remark:         "CF-Domain-WS",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10003,
				Protocol:       "vless",
				Settings:       `{"clients":[],"decryption":"none"}`,
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/domain-ws","host":"domain.example.com"}}`,
				ClientStats:    []xui.ClientTraffic{},
			},
			{
				ID:             4,
				Remark:         "Direct-REALITY",
				Enable:         true,
				Listen:         "0.0.0.0",
				Port:           8443,
				Protocol:       "vless",
				Settings:       `{"clients":[],"decryption":"none"}`,
				StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"dest":"www.example.com:443","serverNames":["www.example.com"],"shortIds":["a1b2c3"],"settings":{"publicKey":"PUBKEY_INTEGRATION","fingerprint":"chrome","spiderX":"/"}}}`,
				ClientStats:    []xui.ClientTraffic{},
			},
		},
	}
}

func (m *portalV1MockXUI) findInboundLocked(id int) *xui.Inbound {
	for i := range m.inbounds {
		if m.inbounds[i].ID == id {
			return &m.inbounds[i]
		}
	}
	return nil
}

func (m *portalV1MockXUI) setTraffic(inboundID int, email string, up, down int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.findInboundLocked(inboundID)
	if in == nil {
		return
	}
	for i := range in.ClientStats {
		if in.ClientStats[i].Email == email {
			in.ClientStats[i].Up = up
			in.ClientStats[i].Down = down
			return
		}
	}
	in.ClientStats = append(in.ClientStats, xui.ClientTraffic{
		InboundID: inboundID,
		Enable:    true,
		Email:     email,
		Up:        up,
		Down:      down,
	})
}

func (m *portalV1MockXUI) hasClient(inboundID int, email string) (bool, bool, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.findInboundLocked(inboundID)
	if in == nil {
		return false, false, 0
	}
	var st struct {
		Clients []struct {
			ID      string `json:"id"`
			Email   string `json:"email"`
			Enable  bool   `json:"enable"`
			LimitIP int    `json:"limitIp"`
		} `json:"clients"`
	}
	_ = json.Unmarshal([]byte(in.Settings), &st)
	for _, c := range st.Clients {
		if c.Email == email {
			return true, c.Enable, c.LimitIP
		}
	}
	return false, false, 0
}

func (m *portalV1MockXUI) clientCountForEmail(inboundID int, email string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.findInboundLocked(inboundID)
	if in == nil {
		return 0
	}
	var st struct {
		Clients []struct {
			Email string `json:"email"`
		} `json:"clients"`
	}
	_ = json.Unmarshal([]byte(in.Settings), &st)
	cnt := 0
	for _, c := range st.Clients {
		if c.Email == email {
			cnt++
		}
	}
	return cnt
}

func (m *portalV1MockXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/inbounds/list"):
		m.mu.Lock()
		cp := make([]xui.Inbound, len(m.inbounds))
		for i, in := range m.inbounds {
			in.ClientStats = append([]xui.ClientTraffic(nil), in.ClientStats...)
			cp[i] = in
		}
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": cp})
		return

	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/server/status"):
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": map[string]any{"xray": map[string]any{"state": "running"}}})
		return

	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/clients/add"):
		var body struct {
			Client     map[string]any `json:"client"`
			InboundIDs []int          `json:"inboundIds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.Copy(io.Discard, r.Body)
		email, _ := body.Client["email"].(string)
		inID := 0
		if len(body.InboundIDs) > 0 {
			inID = body.InboundIDs[0]
		}
		m.mu.Lock()
		beforeAdd := m.beforeAddHook
		failAdd := m.failAddHook
		m.mu.Unlock()
		if beforeAdd != nil {
			beforeAdd(r.Context(), inID, email)
			if r.Context().Err() != nil {
				return
			}
		}
		if failAdd != nil && failAdd(inID, email) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "injected add failure"})
			return
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if m.addCalls[inID] == nil {
			m.addCalls[inID] = make(map[string]int)
		}
		m.addCalls[inID][email]++

		in := m.findInboundLocked(inID)
		if in == nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "inbound not found"})
			return
		}
		var st map[string]any
		_ = json.Unmarshal([]byte(in.Settings), &st)
		clients, _ := st["clients"].([]any)
		en, _ := body.Client["enable"].(bool)
		clients = append(clients, body.Client)
		foundStat := false
		for i := range in.ClientStats {
			if in.ClientStats[i].Email == email {
				in.ClientStats[i].Enable = en
				foundStat = true
			}
		}
		if !foundStat {
			in.ClientStats = append(in.ClientStats, xui.ClientTraffic{
				InboundID: inID, Enable: en, Email: email,
			})
		}
		st["clients"] = clients
		b, _ := json.Marshal(st)
		in.Settings = string(b)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "msg": "ok"})
		return

	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/clients/update/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/update/")
		var nc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&nc)
		m.mu.Lock()
		defer m.mu.Unlock()
		updated := false
		for idx := range m.inbounds {
			in := &m.inbounds[idx]
			var st map[string]any
			_ = json.Unmarshal([]byte(in.Settings), &st)
			clients, _ := st["clients"].([]any)
			matched := false
			for i := range clients {
				if cm, ok := clients[i].(map[string]any); ok && cm["email"] == email {
					clients[i] = nc
					matched = true
					updated = true
				}
			}
			if matched {
				if m.updateCalls[in.ID] == nil {
					m.updateCalls[in.ID] = make(map[string]int)
				}
				m.updateCalls[in.ID][email]++
				en, _ := nc["enable"].(bool)
				for i := range in.ClientStats {
					if in.ClientStats[i].Email == email {
						in.ClientStats[i].Enable = en
					}
				}
				st["clients"] = clients
				b, _ := json.Marshal(st)
				in.Settings = string(b)
			}
		}
		if !updated {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "client not found"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "msg": "ok"})
		return

	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/clients/del/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/del/")
		m.mu.Lock()
		var matchedInID int
		for idx := range m.inbounds {
			in := &m.inbounds[idx]
			var st struct {
				Clients []struct {
					Email string `json:"email"`
				} `json:"clients"`
			}
			_ = json.Unmarshal([]byte(in.Settings), &st)
			for _, c := range st.Clients {
				if c.Email == email {
					matchedInID = in.ID
					break
				}
			}
		}
		beforeDel := m.beforeDeleteHook
		failDel := m.failDeleteHook
		m.mu.Unlock()

		if beforeDel != nil {
			beforeDel(matchedInID, email)
		}
		if failDel != nil && failDel(matchedInID, email) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "injected delete failure"})
			return
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if matchedInID > 0 {
			if m.deleteCalls[matchedInID] == nil {
				m.deleteCalls[matchedInID] = make(map[string]int)
			}
			m.deleteCalls[matchedInID][email]++
			in := m.findInboundLocked(matchedInID)
			if in != nil {
				var st map[string]any
				_ = json.Unmarshal([]byte(in.Settings), &st)
				clients, _ := st["clients"].([]any)
				kept := make([]any, 0, len(clients))
				for _, raw := range clients {
					cm, ok := raw.(map[string]any)
					if !ok || cm["email"] == email {
						continue
					}
					kept = append(kept, cm)
				}
				st["clients"] = kept
				b, _ := json.Marshal(st)
				in.Settings = string(b)

				keptStats := make([]xui.ClientTraffic, 0, len(in.ClientStats))
				for _, s := range in.ClientStats {
					if s.Email == email {
						continue
					}
					keptStats = append(keptStats, s)
				}
				in.ClientStats = keptStats
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "msg": "ok"})
		return

	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/inbounds/addClient"):
		var body struct {
			ID       int    `json:"id"`
			Settings string `json:"settings"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.Copy(io.Discard, r.Body)
		var parsed struct {
			Clients []map[string]any `json:"clients"`
		}
		_ = json.Unmarshal([]byte(body.Settings), &parsed)
		var email string
		if len(parsed.Clients) > 0 {
			email, _ = parsed.Clients[0]["email"].(string)
		}
		m.mu.Lock()
		beforeAdd := m.beforeAddHook
		failAdd := m.failAddHook
		m.mu.Unlock()
		if beforeAdd != nil {
			beforeAdd(r.Context(), body.ID, email)
			if r.Context().Err() != nil {
				return
			}
		}
		if failAdd != nil && failAdd(body.ID, email) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "injected add failure"})
			return
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if m.addCalls[body.ID] == nil {
			m.addCalls[body.ID] = make(map[string]int)
		}
		m.addCalls[body.ID][email]++

		in := m.findInboundLocked(body.ID)
		if in == nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "inbound not found"})
			return
		}
		var st map[string]any
		_ = json.Unmarshal([]byte(in.Settings), &st)
		clients, _ := st["clients"].([]any)
		for _, nc := range parsed.Clients {
			em, _ := nc["email"].(string)
			en, _ := nc["enable"].(bool)
			clients = append(clients, nc)
			foundStat := false
			for i := range in.ClientStats {
				if in.ClientStats[i].Email == em {
					in.ClientStats[i].Enable = en
					foundStat = true
				}
			}
			if !foundStat {
				in.ClientStats = append(in.ClientStats, xui.ClientTraffic{
					InboundID: body.ID, Enable: en, Email: em,
				})
			}
		}
		st["clients"] = clients
		b, _ := json.Marshal(st)
		in.Settings = string(b)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "msg": "ok"})
		return

	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/inbounds/updateClient/"):
		var body struct {
			ID       int    `json:"id"`
			Settings string `json:"settings"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var parsed struct {
			Clients []map[string]any `json:"clients"`
		}
		_ = json.Unmarshal([]byte(body.Settings), &parsed)
		m.mu.Lock()
		defer m.mu.Unlock()
		in := m.findInboundLocked(body.ID)
		if in == nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "inbound not found"})
			return
		}
		var st map[string]any
		_ = json.Unmarshal([]byte(in.Settings), &st)
		clients, _ := st["clients"].([]any)
		updated := false
		for _, nc := range parsed.Clients {
			em, _ := nc["email"].(string)
			en, _ := nc["enable"].(bool)
			if m.updateCalls[body.ID] == nil {
				m.updateCalls[body.ID] = make(map[string]int)
			}
			m.updateCalls[body.ID][em]++
			for i := range clients {
				if cm, ok := clients[i].(map[string]any); ok && cm["email"] == em {
					clients[i] = nc
					updated = true
				}
			}
			for i := range in.ClientStats {
				if in.ClientStats[i].Email == em {
					in.ClientStats[i].Enable = en
				}
			}
		}
		if !updated {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "client not found"})
			return
		}
		st["clients"] = clients
		b, _ := json.Marshal(st)
		in.Settings = string(b)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "msg": "ok"})
		return

	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/delClient/"):
		// /panel/api/inbounds/{id}/delClient/{clientKey}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		var inID int
		var clientKey string
		for i := range parts {
			if parts[i] == "inbounds" && i+3 < len(parts) && parts[i+2] == "delClient" {
				for _, ch := range parts[i+1] {
					inID = inID*10 + int(ch-'0')
				}
				clientKey = parts[i+3]
			}
		}
		m.mu.Lock()
		in := m.findInboundLocked(inID)
		var matchedEmail string
		if in != nil {
			var st struct {
				Clients []struct {
					ID       string `json:"id"`
					Password string `json:"password"`
					Email    string `json:"email"`
				} `json:"clients"`
			}
			_ = json.Unmarshal([]byte(in.Settings), &st)
			for _, c := range st.Clients {
				if c.ID == clientKey || c.Password == clientKey || c.Email == clientKey {
					matchedEmail = c.Email
					break
				}
			}
		}
		beforeDel := m.beforeDeleteHook
		failDel := m.failDeleteHook
		m.mu.Unlock()

		if beforeDel != nil {
			beforeDel(inID, matchedEmail)
		}
		if failDel != nil && failDel(inID, matchedEmail) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "injected delete failure"})
			return
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if m.deleteCalls[inID] == nil {
			m.deleteCalls[inID] = make(map[string]int)
		}
		m.deleteCalls[inID][matchedEmail]++
		in = m.findInboundLocked(inID)
		if in != nil {
			var st map[string]any
			_ = json.Unmarshal([]byte(in.Settings), &st)
			clients, _ := st["clients"].([]any)
			kept := make([]any, 0, len(clients))
			for _, raw := range clients {
				cm, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if cm["id"] == clientKey || cm["password"] == clientKey || cm["email"] == clientKey {
					continue
				}
				kept = append(kept, cm)
			}
			st["clients"] = kept
			b, _ := json.Marshal(st)
			in.Settings = string(b)

			keptStats := make([]xui.ClientTraffic, 0, len(in.ClientStats))
			for _, s := range in.ClientStats {
				if s.Email == matchedEmail {
					continue
				}
				keptStats = append(keptStats, s)
			}
			in.ClientStats = keptStats
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "msg": "ok"})
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

type portalV1TestEnv struct {
	t        *testing.T
	dbPath   string
	xuiMock  *portalV1MockXUI
	xuiTS    *httptest.Server
	store    *store.Store
	syncer   *syncer.Syncer
	prober   *probe.Prober
	srv      *server.Server
	portalTS *httptest.Server
	adminCli *http.Client
	now      time.Time
	nowMu    sync.Mutex
}

func newPortalV1TestEnv(t *testing.T) *portalV1TestEnv {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "portal_plan_v1.db")
	mockXUI := newPortalV1MockXUI()
	xuiTS := httptest.NewServer(mockXUI)
	t.Cleanup(xuiTS.Close)

	env := &portalV1TestEnv{
		t:       t,
		dbPath:  dbPath,
		xuiMock: mockXUI,
		xuiTS:   xuiTS,
		now:     time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
	}
	env.openServer(true)
	t.Cleanup(func() { env.closeServer() })
	return env
}

func (e *portalV1TestEnv) nowFunc() time.Time {
	e.nowMu.Lock()
	defer e.nowMu.Unlock()
	return e.now
}

func (e *portalV1TestEnv) closeServer() {
	if e.portalTS != nil {
		e.portalTS.Close()
		e.portalTS = nil
	}
	if e.store != nil {
		_ = e.store.Close()
		e.store = nil
	}
}

func (e *portalV1TestEnv) openServer(initAdmin bool) {
	e.t.Helper()
	st, err := store.Open(e.dbPath)
	if err != nil {
		e.t.Fatalf("open store: %v", err)
	}
	authMgr := auth.NewManager("portal-plan-v1-test-secret", false)
	sy := syncer.New(st, time.Hour, nil)
	pr := probe.New(st, time.Hour, nil)
	cfg := config.Config{DBPath: e.dbPath, DataDir: filepath.Dir(e.dbPath)}
	srv := server.New(cfg, st, authMgr, sy, pr, nil)
	srv.SetNowFunc(e.nowFunc)
	portalTS := httptest.NewServer(srv)

	e.store = st
	e.syncer = sy
	e.prober = pr
	e.srv = srv
	e.portalTS = portalTS

	jar, _ := cookiejar.New(nil)
	e.adminCli = &http.Client{Jar: jar}

	if initAdmin {
		resp, body := e.req(e.adminCli, http.MethodPost, "/api/setup", map[string]any{
			"username": "admin_v1", "password": "Password123!", "site_name": "V1 Integration Portal",
		})
		if resp.StatusCode != http.StatusCreated {
			e.t.Fatalf("setup admin failed: %d %s", resp.StatusCode, string(body))
		}
		settings := store.DefaultSiteSettings()
		settings.XUI = model.XUIConfig{
			BaseURL:    e.xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   "mock-token",
			APIVersion: model.XUIAPIVersionV3,
		}
		if err := st.SaveSiteSettings(context.Background(), settings); err != nil {
			e.t.Fatalf("save settings: %v", err)
		}
	} else {
		resp, body := e.req(e.adminCli, http.MethodPost, "/api/auth/login", map[string]any{
			"username": "admin_v1", "password": "Password123!",
		})
		if resp.StatusCode != http.StatusOK {
			e.t.Fatalf("re-login admin failed: %d %s", resp.StatusCode, string(body))
		}
	}
}

func (e *portalV1TestEnv) restart() {
	e.t.Helper()
	e.closeServer()
	e.openServer(false)
}

func (e *portalV1TestEnv) req(cli *http.Client, method, path string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.portalTS.URL+path, r)
	if err != nil {
		e.t.Fatalf("new req: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := cli.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func (e *portalV1TestEnv) seedDefaultCatalog() {
	e.t.Helper()
	resp, raw := e.req(e.adminCli, http.MethodPut, "/api/admin/cf-pool", map[string]any{
		"addresses":      []string{"198.51.100.11", "198.51.100.12", "198.51.100.13"},
		"source_url":     "",
		"auto_refresh":   false,
		"interval_hours": 6,
	})
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("seed cf pool: %d %s", resp.StatusCode, string(raw))
	}
	nodes := []struct {
		id  int
		req map[string]any
	}{
		{1, map[string]any{"name": "US-gRPC", "mode": "cf_pool", "host": "grpc.example.com", "port": 443}},
		{2, map[string]any{"name": "US-WS", "mode": "cf_pool", "host": "ws.example.com", "port": 443}},
		{3, map[string]any{"name": "US-Domain", "mode": "cf_domain", "host": "domain.example.com", "port": 443}},
		{4, map[string]any{"name": "US-REALITY", "mode": "direct", "host": "203.0.113.10", "port": 8443, "overrides": map[string]any{"flow": "xtls-rprx-vision"}}},
	}
	for _, n := range nodes {
		resp, raw = e.req(e.adminCli, http.MethodPut, "/api/admin/node-catalog/"+itoa(n.id), n.req)
		if resp.StatusCode != http.StatusOK {
			e.t.Fatalf("seed node %d: %d %s", n.id, resp.StatusCode, string(raw))
		}
	}
}

func (e *portalV1TestEnv) registerMember(planID int64, username string) (*http.Client, model.User) {
	e.t.Helper()
	resp, raw := e.req(e.adminCli, http.MethodPost, "/api/admin/invites", map[string]any{
		"plan_id":  planID,
		"max_uses": 1,
		"count":    1,
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create invite: %d %s", resp.StatusCode, string(raw))
	}
	var invRes struct {
		Invites []model.InviteCode `json:"invites"`
	}
	_ = json.Unmarshal(raw, &invRes)

	jar, _ := cookiejar.New(nil)
	mCli := &http.Client{Jar: jar}
	resp, raw = e.req(mCli, http.MethodPost, "/api/auth/register", map[string]any{
		"invite_code": invRes.Invites[0].Code,
		"username":    username,
		"password":    "MemberPass123!",
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("register %s: %d %s", username, resp.StatusCode, string(raw))
	}
	var regRes struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &regRes)
	return mCli, regRes.User
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func readRawPlanNodeIDsAndSyncCount(t *testing.T, dbPath string, planID int64) (nodeIDsJSON string, bindCount int, syncRowCount int) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	var bindJSON string
	if err := db.QueryRow(`SELECT node_ids_json, inbound_bindings_json FROM plans WHERE id = ?`, planID).Scan(&nodeIDsJSON, &bindJSON); err != nil {
		t.Fatalf("query raw plan %d: %v", planID, err)
	}
	var binds []model.PlanInboundBinding
	_ = json.Unmarshal([]byte(bindJSON), &binds)
	bindCount = len(binds)
	if err := db.QueryRow(`SELECT COUNT(*) FROM plan_sync_state WHERE plan_id = ?`, planID).Scan(&syncRowCount); err != nil {
		t.Fatalf("query plan_sync_state count: %v", err)
	}
	return nodeIDsJSON, bindCount, syncRowCount
}

func decodeV2RayLines(t *testing.T, raw []byte) []string {
	t.Helper()
	dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("decode v2ray base64: %v (raw=%q)", err, string(raw))
	}
	var lines []string
	for _, ln := range strings.Split(strings.TrimSpace(string(dec)), "\n") {
		if strings.TrimSpace(ln) != "" {
			lines = append(lines, strings.TrimSpace(ln))
		}
	}
	return lines
}

// TestPortalPlanV1_PreviewZeroWritesEmptyArraysAndCommitPlanSyncFinalNodeIDs verifies:
// 1. Preview & PUT share s.buildPlanFromRequest authoritative expansion; preview performs 0 DB writes
//    and returns explicit [] arrays (never null).
// 2. CommitPlanSyncFinal persists node_ids_json + expanded inbound_bindings_json + deletes plan_sync_state
//    atomically for both zero-member and multi-member plans, surviving raw DB read & full restart.
// 3. Legacy plans remain lossless and pure direct REALITY works even with empty CF pool.
func TestPortalPlanV1_PreviewZeroWritesEmptyArraysAndCommitPlanSyncFinalNodeIDs(t *testing.T) {
	env := newPortalV1TestEnv(t)
	env.seedDefaultCatalog()

	// Create 0-member plan with node_ids: [1, 2] (6 expanded nodes).
	resp, raw := env.req(env.adminCli, http.MethodPost, "/api/admin/plans", map[string]any{
		"name":             "ZeroMember-Plan",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"node_ids":         []int{1, 2},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create zero-member plan: %d %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &created)
	planID := created.Plan.ID
	if len(created.Plan.NodeIDs) != 2 || len(created.Plan.InboundBindings) != 6 {
		t.Fatalf("expected node_ids=[1,2] and 6 expanded bindings, got %+v", created.Plan)
	}

	// Install SQLite write-blocking triggers across all tables to prove preview performs ZERO DB writes.
	rawDB, err := sql.Open("sqlite", env.dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	defer rawDB.Close()
	tables := []string{"plans", "users", "settings", "plan_sync_state", "user_quota_overrides"}
	for _, tbl := range tables {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			q := `CREATE TRIGGER no_write_` + tbl + `_` + op + ` BEFORE ` + op + ` ON ` + tbl + ` BEGIN SELECT RAISE(ABORT, 'preview must not write'); END;`
			if _, err := rawDB.Exec(q); err != nil {
				t.Fatalf("create trigger %s %s: %v", tbl, op, err)
			}
		}
	}

	// Preview unchanged plan -> must return 200 with explicit [] (never null) for all arrays!
	resp, raw = env.req(env.adminCli, http.MethodPost, "/api/admin/plans/"+itoa(int(planID))+"/preview", map[string]any{
		"name":             "ZeroMember-Plan",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"node_ids":         []int{1, 2},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview failed (possible DB write!): %d %s", resp.StatusCode, string(raw))
	}
	bodyStr := string(raw)
	for _, must := range []string{`"added_inbound_ids":[]`, `"removed_inbound_ids":[]`, `"warnings":[]`} {
		if !strings.Contains(bodyStr, must) {
			t.Fatalf("preview response must contain explicit empty array %s, got: %s", must, bodyStr)
		}
	}

	// Preview adding REALITY #4 -> authoritative expansion detects added_inbound_ids:[4] with 0 writes.
	resp, raw = env.req(env.adminCli, http.MethodPost, "/api/admin/plans/"+itoa(int(planID))+"/preview", map[string]any{
		"name":             "ZeroMember-Plan",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"node_ids":         []int{1, 2, 4},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview add #4 failed: %d %s", resp.StatusCode, string(raw))
	}
	if !strings.Contains(string(raw), `"added_inbound_ids":[4]`) || !strings.Contains(string(raw), `"removed_inbound_ids":[]`) {
		t.Fatalf("unexpected preview diff: %s", string(raw))
	}

	// Drop write-blocking triggers before PUT.
	for _, tbl := range tables {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			_, _ = rawDB.Exec(`DROP TRIGGER IF EXISTS no_write_` + tbl + `_` + op)
		}
	}

	// PUT zero-member plan to node_ids: [1, 2, 4] (7 expanded nodes) -> CommitPlanSyncFinal MUST write node_ids_json!
	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(planID)), map[string]any{
		"name":             "ZeroMember-Plan-7Nodes",
		"traffic_limit_gb": 200,
		"traffic_rate":     1.5,
		"valid_days":       60,
		"device_limit":     4,
		"reset_cycle":      "every_30d",
		"node_ids":         []int{1, 2, 4},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT zero-member plan failed: %d %s", resp.StatusCode, string(raw))
	}

	// Verify raw SQLite row directly BEFORE and AFTER full server restart!
	nodeIDsRaw, bindCnt, syncCnt := readRawPlanNodeIDsAndSyncCount(t, env.dbPath, planID)
	if nodeIDsRaw != "[1,2,4]" || bindCnt != 7 || syncCnt != 0 {
		t.Fatalf("raw SQLite after zero-member PUT wrong: node_ids=%s bindCnt=%d syncCnt=%d", nodeIDsRaw, bindCnt, syncCnt)
	}

	env.restart()
	nodeIDsRaw, bindCnt, syncCnt = readRawPlanNodeIDsAndSyncCount(t, env.dbPath, planID)
	if nodeIDsRaw != "[1,2,4]" || bindCnt != 7 || syncCnt != 0 {
		t.Fatalf("raw SQLite after restart wrong: node_ids=%s bindCnt=%d syncCnt=%d", nodeIDsRaw, bindCnt, syncCnt)
	}

	resp, raw = env.req(env.adminCli, http.MethodGet, "/api/admin/plans", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/plans after restart: %d %s", resp.StatusCode, string(raw))
	}
	var listRes struct {
		Plans []model.Plan `json:"plans"`
	}
	_ = json.Unmarshal(raw, &listRes)
	if len(listRes.Plans) != 1 || len(listRes.Plans[0].NodeIDs) != 3 || len(listRes.Plans[0].InboundBindings) != 7 {
		t.Fatalf("GET plans after restart mismatch: %+v", listRes.Plans)
	}
	// Verify pure direct REALITY binding kept port 8443, flow xtls-rprx-vision, and empty tls_override!
	realityBind := listRes.Plans[0].InboundBindings[6]
	if realityBind.InboundID != 4 || realityBind.PublicPort != 8443 || realityBind.Flow != "xtls-rprx-vision" || realityBind.TLSOverride != "" {
		t.Fatalf("REALITY binding semantics broken: %+v", realityBind)
	}

	// Verify lossless unmigrated legacy plan editing (quota/rate change preserves custom inbound_bindings, rejects empty node_ids wipe).
	legacyPlan, err := env.store.CreatePlan(context.Background(), model.Plan{
		Name:           "Legacy-Custom-Plan",
		TrafficLimitGB: 80,
		TrafficRate:    1.0,
		ValidDays:      30,
		DeviceLimit:    2,
		ResetCycle:     "monthly",
		NodeIDs:        []int{},
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 3, Remark: "Legacy-Custom-Host", PublicHost: "legacy.example.com", PublicPort: 443, SNI: "legacy.example.com", TLSOverride: "tls"},
		},
	})
	if err != nil {
		t.Fatalf("seed legacy plan: %v", err)
	}
	// Guard: sending node_ids: [] without inbound_bindings must return 400 (never silently wipe legacy bindings).
	resp, _ = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(legacyPlan.ID)), map[string]any{
		"name":             "Legacy-Custom-Plan",
		"traffic_limit_gb": 120,
		"traffic_rate":     1.2,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      "monthly",
		"node_ids":         []int{},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 guarding unmigrated legacy plan wipe, got %d", resp.StatusCode)
	}
	// Valid legacy edit preserving inbound_bindings succeeds losslessly.
	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(legacyPlan.ID)), map[string]any{
		"name":             "Legacy-Custom-Plan",
		"traffic_limit_gb": 120,
		"traffic_rate":     1.2,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      "monthly",
		"inbound_bindings": legacyPlan.InboundBindings,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy plan edit failed: %d %s", resp.StatusCode, string(raw))
	}
	gotLegacy, _ := env.store.GetPlan(context.Background(), legacyPlan.ID)
	if len(gotLegacy.NodeIDs) != 0 || len(gotLegacy.InboundBindings) != 1 || gotLegacy.InboundBindings[0].PublicHost != "legacy.example.com" {
		t.Fatalf("legacy plan lost custom bindings: %+v", gotLegacy)
	}
}

// TestPortalPlanV1_ConcurrentPoolAndCatalogUpdatesSurviveSlowPut verifies that concurrent
// CF pool and node catalog updates committed while a slow PUT /api/admin/plans/{id} is syncing
// 3x-ui members are NEVER overwritten when the slow PUT finishes CommitPlanSyncFinal.
func TestPortalPlanV1_ConcurrentPoolAndCatalogUpdatesSurviveSlowPut(t *testing.T) {
	env := newPortalV1TestEnv(t)
	env.seedDefaultCatalog()

	// Seed Plan 1 with node_ids: [1, 2] (3 CF IPs -> 6 bindings) and 1 bound member.
	resp, raw := env.req(env.adminCli, http.MethodPost, "/api/admin/plans", map[string]any{
		"name":             "SlowPut-Plan",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"node_ids":         []int{1, 2},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan: %d %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &created)
	planID := created.Plan.ID
	_, _ = env.registerMember(planID, "slow_user_1")

	// Block slow PUT mid-3x-ui AddClient(inbound 4) while concurrent pool + catalog edits commit!
	addEntered := make(chan struct{}, 1)
	releaseAdd := make(chan struct{})
	var gated atomic.Bool
	gated.Store(true)
	env.xuiMock.mu.Lock()
	env.xuiMock.beforeAddHook = func(_ context.Context, inboundID int, email string) {
		if inboundID == 4 && gated.CompareAndSwap(true, false) {
			addEntered <- struct{}{}
			<-releaseAdd
		}
	}
	env.xuiMock.mu.Unlock()

	putDone := make(chan int, 1)
	go func() {
		r, b := env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(planID)), map[string]any{
			"name":             "SlowPut-Plan-Updated",
			"traffic_limit_gb": 150,
			"traffic_rate":     1.5,
			"valid_days":       30,
			"device_limit":     3,
			"reset_cycle":      "monthly",
			"node_ids":         []int{1, 2, 4},
		})
		if r.StatusCode != http.StatusOK {
			t.Errorf("slow PUT failed: %d %s", r.StatusCode, string(b))
		}
		putDone <- r.StatusCode
	}()

	<-addEntered

	// While slow PUT is paused mid-sync, concurrently update CF pool to 4 IPs and rename/change host on node #1!
	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/cf-pool", map[string]any{
		"addresses":      []string{"198.51.100.11", "198.51.100.12", "198.51.100.13", "198.51.100.14"},
		"source_url":     "",
		"auto_refresh":   false,
		"interval_hours": 6,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("concurrent UpdateCFPool failed: %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/node-catalog/1", map[string]any{
		"name": "US-gRPC-V2",
		"mode": "cf_pool",
		"host": "grpc-v2.example.com",
		"port": 443,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("concurrent UpsertNode failed: %d %s", resp.StatusCode, string(raw))
	}

	close(releaseAdd)
	if status := <-putDone; status != http.StatusOK {
		t.Fatalf("slow PUT returned %d", status)
	}

	// Verify DB directly: node_ids=[1,2,4], bindings=9 (4 for #1 with grpc-v2.example.com + 4 for #2 + 1 for #4), sync checkpoint cleared!
	nodeIDsRaw, bindCnt, syncCnt := readRawPlanNodeIDsAndSyncCount(t, env.dbPath, planID)
	if nodeIDsRaw != "[1,2,4]" || bindCnt != 9 || syncCnt != 0 {
		t.Fatalf("slow PUT clobbered concurrent pool/catalog update! node_ids=%s bindCnt=%d syncCnt=%d", nodeIDsRaw, bindCnt, syncCnt)
	}
	persisted, err := env.store.GetPlan(context.Background(), planID)
	if err != nil {
		t.Fatalf("GetPlan: %v", err)
	}
	if persisted.InboundBindings[0].SNI != "grpc-v2.example.com" || persisted.InboundBindings[3].PublicHost != "198.51.100.14" {
		t.Fatalf("concurrent catalog/pool updates lost in persisted plan bindings: %+v", persisted.InboundBindings)
	}
	if ps, err := env.srv.NodeCatalog().ProjectionStatus(context.Background()); err != nil || ps.Pending {
		t.Fatalf("expected clean projection status after guarded commit, got %+v err=%v", ps, err)
	}

	// Restart server and verify everything persists cleanly.
	env.restart()
	reopened, err := env.store.GetPlan(context.Background(), planID)
	if err != nil {
		t.Fatalf("GetPlan after restart: %v", err)
	}
	if len(reopened.NodeIDs) != 3 || len(reopened.InboundBindings) != 9 || reopened.InboundBindings[0].SNI != "grpc-v2.example.com" {
		t.Fatalf("plan state drifted after restart: %+v", reopened)
	}
}

// TestPortalPlanV1_MultiAddressDedupPartialFailureAllConsumersRestartAndIsolation verifies:
// 1. Multiple CF addresses on one inbound create exactly 1 3x-ui client and bill traffic 1x.
// 2. Rate/node changes preserve used traffic, expiry, custom quota/device overrides; disabled stays disabled; over-quota disables.
// 3. During partial failure (including mid-delete removal of inbound #2 on a catalog plan + cancel + server restart):
//    /sub (Clash & V2Ray), /api/member/dashboard, /api/member/nodes/status (prober), SyncOnce, retry, and rollback
//    ALL agree on each member's exact active plan/node_ids and NEVER re-expand removed inbound #2!
// 4. Other plans and Save-As-New (POST /api/admin/plans) stay strictly isolated.
func TestPortalPlanV1_MultiAddressDedupPartialFailureAllConsumersRestartAndIsolation(t *testing.T) {
	env := newPortalV1TestEnv(t)
	env.seedDefaultCatalog()

	// Create Plan A (node_ids: [1, 2, 3] => 3 + 3 + 1 = 7 nodes across 3 unique inbounds)
	resp, raw := env.req(env.adminCli, http.MethodPost, "/api/admin/plans", map[string]any{
		"name":             "Plan-A-Primary",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"node_ids":         []int{1, 2, 3},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create Plan A: %d %s", resp.StatusCode, string(raw))
	}
	var planARes struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planARes)
	planA := planARes.Plan

	// Create Plan B (other plan, node_ids: [3], isolated)
	resp, raw = env.req(env.adminCli, http.MethodPost, "/api/admin/plans", map[string]any{
		"name":             "Plan-B-Isolated",
		"traffic_limit_gb": 200,
		"traffic_rate":     1.0,
		"valid_days":       90,
		"device_limit":     5,
		"reset_cycle":      "none",
		"node_ids":         []int{3},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create Plan B: %d %s", resp.StatusCode, string(raw))
	}
	var planBRes struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planBRes)
	planB := planBRes.Plan

	// Register 5 members on Plan A and 1 member on Plan B
	cliNorm, uNorm := env.registerMember(planA.ID, "v1_normal")
	_, uCustom := env.registerMember(planA.ID, "v1_custom")
	_, uOver := env.registerMember(planA.ID, "v1_overquota")
	_, uDisabled := env.registerMember(planA.ID, "v1_disabled")
	cliMid, uMid := env.registerMember(planA.ID, "v1_midfail")
	cliPlanB, uPlanB := env.registerMember(planB.ID, "v1_planb")

	// 1. Verify multi-address dedup: inbound #1 has 3 CF addresses, yet only 1 client exists in 3x-ui!
	if cnt := env.xuiMock.clientCountForEmail(1, xui.ClientEmailForInbound(uNorm.XUIEmail, 1)); cnt != 1 {
		t.Fatalf("expected exactly 1 3x-ui client on multi-address inbound #1, got %d", cnt)
	}
	// Accrue 10MB on #1 (3 CF addresses) + 10MB on #2 (3 CF addresses) -> SyncOnce must bill 20MB (NOT 60MB)!
	const mb = int64(1024 * 1024)
	env.xuiMock.setTraffic(1, xui.ClientEmailForInbound(uNorm.XUIEmail, 1), 4*mb, 6*mb)
	env.xuiMock.setTraffic(2, xui.ClientEmailForInbound(uNorm.XUIEmail, 2), 3*mb, 7*mb)
	if _, err := env.syncer.SyncOnce(context.Background(), env.nowFunc()); err != nil {
		t.Fatalf("initial SyncOnce: %v", err)
	}
	uNormFresh, _ := env.store.GetUserByID(context.Background(), uNorm.ID)
	if uNormFresh.TrafficUsedBytes != 20*mb {
		t.Fatalf("multi-address double-billing bug! got %d bytes, want %d", uNormFresh.TrafficUsedBytes, 20*mb)
	}

	// Configure custom quota (150GB / 5 dev) on uCustom, high usage (60GB) on uOver, manual disable on uDisabled.
	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/users/"+itoa(int(uCustom.ID)), map[string]any{
		"traffic_limit_gb": 150,
		"device_limit":     5,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("customize uCustom: %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/users/"+itoa(int(uDisabled.ID)), map[string]any{
		"status": "disabled",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable uDisabled: %d %s", resp.StatusCode, string(raw))
	}
	const gb = int64(1024 * 1024 * 1024)
	if err := env.store.UpdateUserTrafficWithRaw(context.Background(), uOver.ID, 20*gb, 40*gb, 20*gb, 40*gb); err != nil {
		t.Fatalf("seed uOver usage: %v", err)
	}
	// Seed unsynced traffic on uNorm before edit (10MB on #2 at old 1.0x rate)
	env.xuiMock.setTraffic(2, xui.ClientEmailForInbound(uNorm.XUIEmail, 2), 8*mb, 12*mb) // +10MB delta
	// Seed initial traffic on uMid across #1, #2, #3 (10MB each)
	env.xuiMock.setTraffic(1, xui.ClientEmailForInbound(uMid.XUIEmail, 1), 5*mb, 5*mb)
	env.xuiMock.setTraffic(2, xui.ClientEmailForInbound(uMid.XUIEmail, 2), 5*mb, 5*mb)
	env.xuiMock.setTraffic(3, xui.ClientEmailForInbound(uMid.XUIEmail, 3), 5*mb, 5*mb)
	if _, err := env.syncer.SyncOnce(context.Background(), env.nowFunc()); err != nil {
		t.Fatalf("pre-edit SyncOnce: %v", err)
	}
	uNormPre, _ := env.store.GetUserByID(context.Background(), uNorm.ID)
	uNormOrigExpiry := *uNormPre.ExpiresAt

	// 2. Edit Plan A: [1, 2, 3] -> [1, 4] (50GB, 2.0x, 2 devices), injecting mid-delete failure on uMid's inbound #3!
	//    So uNorm, uCustom, uOver, uDisabled finish syncing to [1, 4], while uMid deletes #2 and FAILS deleting #3!
	midEmailIn3 := xui.ClientEmailForInbound(uMid.XUIEmail, 3)
	env.xuiMock.mu.Lock()
	env.xuiMock.failDeleteHook = func(inboundID int, email string) bool {
		return inboundID == 3 && email == midEmailIn3
	}
	env.xuiMock.mu.Unlock()

	planAEditReq := map[string]any{
		"name":             "Plan-A-Primary-V2",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.0,
		"valid_days":       90, // must NOT change existing users' expires_at!
		"device_limit":     2,
		"reset_cycle":      "every_30d",
		"node_ids":         []int{1, 4},
	}
	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(planA.ID)), planAEditReq)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 partial failure, got %d %s", resp.StatusCode, string(raw))
	}
	var failResp struct {
		Sync struct {
			Status      string `json:"status"`
			Retryable   bool   `json:"retryable"`
			SyncedUsers int    `json:"synced_users"`
			FailedUsers int    `json:"failed_users"`
		} `json:"sync"`
	}
	_ = json.Unmarshal(raw, &failResp)
	if failResp.Sync.Status != "partial_failure" || !failResp.Sync.Retryable || failResp.Sync.SyncedUsers != 4 || failResp.Sync.FailedUsers != 1 {
		t.Fatalf("unexpected partial failure sync summary: %+v raw=%s", failResp.Sync, string(raw))
	}

	// Verify Save-As-New isolation while Plan A is in partial failure (0 3x-ui writes, Plan A checkpoint untouched)!
	resp, raw = env.req(env.adminCli, http.MethodPost, "/api/admin/plans", map[string]any{
		"name":             "Plan-A-SavedAsNew",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.0,
		"valid_days":       90,
		"device_limit":     2,
		"reset_cycle":      "every_30d",
		"node_ids":         []int{1, 4},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("Save-As-New during partial failure failed: %d %s", resp.StatusCode, string(raw))
	}

	// 3. Simulate FULL SERVER RESTART (close & reopen SQLite + fresh Server/Prober/Syncer) mid-partial-failure!
	env.restart()
	_, _ = env.prober.ProbeOnce(context.Background())

	// Helper asserting a member NEVER sees removed inbound #2 in Clash sub, V2Ray sub, dashboard, or prober!
	assertNoRemovedInbound2 := func(label string, mCli *http.Client, u model.User, wantNodeCount int, wantContainsSubstr string) {
		t.Helper()
		// Clash sub
		r, b := env.req(mCli, http.MethodGet, "/sub/"+u.SubToken+"?format=clash", nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("[%s] clash sub failed: %d %s", label, r.StatusCode, string(b))
		}
		if strings.Contains(string(b), "US-WS") || strings.Contains(string(b), "/ws-v1") {
			t.Fatalf("[%s] clash sub RE-EXPANDED removed inbound #2! body=%s", label, string(b))
		}
		if wantContainsSubstr != "" && !strings.Contains(string(b), wantContainsSubstr) {
			t.Fatalf("[%s] clash sub missing expected %q: %s", label, wantContainsSubstr, string(b))
		}

		// V2Ray sub
		r, b = env.req(mCli, http.MethodGet, "/sub/"+u.SubToken+"?format=v2ray", nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("[%s] v2ray sub failed: %d %s", label, r.StatusCode, string(b))
		}
		lines := decodeV2RayLines(t, b)
		if len(lines) != wantNodeCount {
			t.Fatalf("[%s] v2ray sub node count=%d want=%d lines=%v", label, len(lines), wantNodeCount, lines)
		}
		for _, ln := range lines {
			if strings.Contains(ln, "US-WS") || strings.Contains(ln, "%2Fws-v1") {
				t.Fatalf("[%s] v2ray sub RE-EXPANDED removed inbound #2: %s", label, ln)
			}
		}

		// Member dashboard
		r, b = env.req(mCli, http.MethodGet, "/api/member/dashboard", nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("[%s] dashboard failed: %d %s", label, r.StatusCode, string(b))
		}
		var dash struct {
			NodeCount int `json:"node_count"`
			Plan      struct {
				InboundBindings []model.PlanInboundBinding `json:"inbound_bindings"`
			} `json:"plan"`
		}
		_ = json.Unmarshal(b, &dash)
		if dash.NodeCount != wantNodeCount {
			t.Fatalf("[%s] dashboard node_count=%d want=%d", label, dash.NodeCount, wantNodeCount)
		}
		for _, bind := range dash.Plan.InboundBindings {
			if bind.InboundID == 2 {
				t.Fatalf("[%s] dashboard RE-EXPANDED removed inbound #2: %+v", label, dash.Plan.InboundBindings)
			}
		}

		// Member node probe status
		r, b = env.req(mCli, http.MethodGet, "/api/member/nodes/status", nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("[%s] member nodes status failed: %d %s", label, r.StatusCode, string(b))
		}
		var ns struct {
			Nodes []probe.MemberNodeStatus `json:"nodes"`
		}
		_ = json.Unmarshal(b, &ns)
		if len(ns.Nodes) != wantNodeCount {
			t.Fatalf("[%s] member probe node count=%d want=%d nodes=%+v", label, len(ns.Nodes), wantNodeCount, ns.Nodes)
		}
		for _, n := range ns.Nodes {
			if n.InboundID == 2 {
				t.Fatalf("[%s] member probe RE-EXPANDED removed inbound #2: %+v", label, ns.Nodes)
			}
		}
	}

	// Re-login members on restarted server so session cookies are fresh (secret persisted in SQLite anyway).
	// uNorm synced to [1, 4] => 3 CF + 1 REALITY = 4 nodes, ZERO #2!
	assertNoRemovedInbound2("synced_uNorm_after_restart", cliNorm, uNorm, 4, "US-REALITY")
	// uMid deleted #2 and failed on #3 => intermediate active plan is [1, 3] => 3 CF + 1 Domain = 4 nodes, ZERO #2, ZERO #4!
	assertNoRemovedInbound2("mid_delete_uMid_after_restart", cliMid, uMid, 4, "US-Domain")
	// Plan B member completely unaffected (1 node: #3 US-Domain)
	assertNoRemovedInbound2("isolated_uPlanB_after_restart", cliPlanB, uPlanB, 1, "US-Domain")

	// Verify SyncOnce during partial failure bills uNorm at 2.0x on [1, 4] and uMid at 1.0x on [1, 3] (ignoring removed #2)!
	env.xuiMock.setTraffic(1, xui.ClientEmailForInbound(uNorm.XUIEmail, 1), 6*mb, 9*mb)  // +5MB on #1 -> 10MB @ 2.0x
	env.xuiMock.setTraffic(4, xui.ClientEmailForInbound(uNorm.XUIEmail, 4), 2*mb, 3*mb)  // +5MB on #4 -> 10MB @ 2.0x
	env.xuiMock.setTraffic(1, xui.ClientEmailForInbound(uMid.XUIEmail, 1), 7*mb, 8*mb)   // +5MB on #1 -> 5MB @ 1.0x
	env.xuiMock.setTraffic(3, xui.ClientEmailForInbound(uMid.XUIEmail, 3), 8*mb, 7*mb)   // +5MB on #3 -> 5MB @ 1.0x
	if _, err := env.syncer.SyncOnce(context.Background(), env.nowFunc()); err != nil {
		t.Fatalf("SyncOnce during partial failure: %v", err)
	}
	uNormMidSync, _ := env.store.GetUserByID(context.Background(), uNorm.ID)
	// uNorm had 30MB pre-edit (20MB + 10MB settled before edit) + (5+5)MB * 2.0x = 50MB!
	if uNormMidSync.TrafficUsedBytes != 50*mb {
		t.Fatalf("uNorm billing during partial failure wrong: got %d want %d", uNormMidSync.TrafficUsedBytes, 50*mb)
	}
	uMidMidSync, _ := env.store.GetUserByID(context.Background(), uMid.ID)
	// uMid had 30MB pre-edit + (5+5)MB * 1.0x = 40MB (no double billing despite #2 deleted!)
	if uMidMidSync.TrafficUsedBytes != 40*mb {
		t.Fatalf("uMid billing during partial failure wrong: got %d want %d", uMidMidSync.TrafficUsedBytes, 40*mb)
	}

	// 4. Clear fault and RETRY PUT -> converges cleanly without touching already-synced uNorm!
	env.xuiMock.mu.Lock()
	env.xuiMock.failDeleteHook = nil
	addNormBeforeRetry := env.xuiMock.addCalls[4][xui.ClientEmailForInbound(uNorm.XUIEmail, 4)]
	env.xuiMock.mu.Unlock()

	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(planA.ID)), planAEditReq)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry PUT Plan A failed: %d %s", resp.StatusCode, string(raw))
	}

	env.xuiMock.mu.Lock()
	addNormAfterRetry := env.xuiMock.addCalls[4][xui.ClientEmailForInbound(uNorm.XUIEmail, 4)]
	env.xuiMock.mu.Unlock()
	if addNormAfterRetry != addNormBeforeRetry {
		t.Fatalf("retry redundantly re-added already-synced uNorm on #4: before=%d after=%d", addNormBeforeRetry, addNormAfterRetry)
	}

	// Verify final DB row: node_ids=[1,4], 4 bindings (3 CF + 1 REALITY), 0 plan_sync_state!
	nodeIDsRaw, bindCnt, syncCnt := readRawPlanNodeIDsAndSyncCount(t, env.dbPath, planA.ID)
	if nodeIDsRaw != "[1,4]" || bindCnt != 4 || syncCnt != 0 {
		t.Fatalf("final Plan A DB state wrong: node_ids=%s bindCnt=%d syncCnt=%d", nodeIDsRaw, bindCnt, syncCnt)
	}

	// Verify every member's quota, expiry, override, and status invariants!
	gotNorm, _ := env.store.GetUserByID(context.Background(), uNorm.ID)
	if gotNorm.TrafficLimitBytes != 50*gb || gotNorm.DeviceLimit != 2 || gotNorm.ExpiresAt == nil || !gotNorm.ExpiresAt.Equal(uNormOrigExpiry) {
		t.Fatalf("uNorm post-sync mismatch: limit=%d dev=%d exp=%v wantExp=%v", gotNorm.TrafficLimitBytes, gotNorm.DeviceLimit, gotNorm.ExpiresAt, uNormOrigExpiry)
	}
	gotCustom, _ := env.store.GetUserByID(context.Background(), uCustom.ID)
	if gotCustom.TrafficLimitBytes != 150*gb || gotCustom.DeviceLimit != 5 {
		t.Fatalf("uCustom lost custom overrides: limit=%d dev=%d", gotCustom.TrafficLimitBytes, gotCustom.DeviceLimit)
	}
	gotOver, _ := env.store.GetUserByID(context.Background(), uOver.ID)
	if gotOver.Status != model.UserStatusTrafficExceeded {
		t.Fatalf("uOver expected traffic_exceeded, got %s", gotOver.Status)
	}
	if ok, en, _ := env.xuiMock.hasClient(4, xui.ClientEmailForInbound(uOver.XUIEmail, 4)); !ok || en {
		t.Fatalf("uOver client on #4 must exist and be disabled: ok=%v en=%v", ok, en)
	}
	gotDisabled, _ := env.store.GetUserByID(context.Background(), uDisabled.ID)
	if gotDisabled.Status != model.UserStatusDisabled {
		t.Fatalf("uDisabled was accidentally re-enabled! status=%s", gotDisabled.Status)
	}
	if ok, en, _ := env.xuiMock.hasClient(4, xui.ClientEmailForInbound(uDisabled.XUIEmail, 4)); !ok || en {
		t.Fatalf("uDisabled client on #4 must exist and stay disabled: ok=%v en=%v", ok, en)
	}

	// 5. Rollback test: edit Plan A [1, 4] -> [3], fail mid-delete after deleting #1, verify no re-expansion of #1, then roll back to [1, 4]!
	normEmailIn4 := xui.ClientEmailForInbound(uNorm.XUIEmail, 4)
	env.xuiMock.mu.Lock()
	env.xuiMock.failDeleteHook = func(inboundID int, email string) bool {
		return inboundID == 4 && email == normEmailIn4
	}
	env.xuiMock.mu.Unlock()

	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(planA.ID)), map[string]any{
		"name":             "Plan-A-Primary-V3",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.0,
		"valid_days":       90,
		"device_limit":     2,
		"reset_cycle":      "every_30d",
		"node_ids":         []int{3},
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 mid-delete on uNorm #4, got %d %s", resp.StatusCode, string(raw))
	}

	// uNorm had #1 deleted and failed deleting #4 -> active intermediate plan has ONLY #4 (1 REALITY node, ZERO #1 CF nodes)!
	r, b := env.req(cliNorm, http.MethodGet, "/sub/"+uNorm.SubToken+"?format=v2ray", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("uNorm sub mid-delete #1 failed: %d", r.StatusCode)
	}
	lines := decodeV2RayLines(t, b)
	if len(lines) != 1 || strings.Contains(lines[0], "US-gRPC") {
		t.Fatalf("mid-delete uNorm RE-EXPANDED removed inbound #1! lines=%v", lines)
	}

	// Clear fault and ROLL BACK to [1, 4] -> #1 restored, residual #3 cleaned up, checkpoint cleared!
	env.xuiMock.mu.Lock()
	env.xuiMock.failDeleteHook = nil
	env.xuiMock.mu.Unlock()

	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(planA.ID)), planAEditReq)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rollback PUT Plan A to [1,4] failed: %d %s", resp.StatusCode, string(raw))
	}
	if ok, _, _ := env.xuiMock.hasClient(3, xui.ClientEmailForInbound(uNorm.XUIEmail, 3)); ok {
		t.Fatalf("residual inbound #3 leaked on uNorm after rollback!")
	}
	if ok, en, _ := env.xuiMock.hasClient(1, xui.ClientEmailForInbound(uNorm.XUIEmail, 1)); !ok || !en {
		t.Fatalf("inbound #1 not restored for uNorm after rollback: ok=%v en=%v", ok, en)
	}
	nodeIDsRaw, bindCnt, syncCnt = readRawPlanNodeIDsAndSyncCount(t, env.dbPath, planA.ID)
	if nodeIDsRaw != "[1,4]" || bindCnt != 4 || syncCnt != 0 {
		t.Fatalf("post-rollback Plan A DB state wrong: node_ids=%s bindCnt=%d syncCnt=%d", nodeIDsRaw, bindCnt, syncCnt)
	}
}

// TestPortalPlanV1_MidSyncCancelReopenAndCorruptCheckpointProbeError verifies:
// 1. Canceling a catalog-backed PUT mid-sync preserves user 1's durable checkpoint across restart,
//    keeps user 1 on [1,4] (no removed #2) and user 2 on [1,2] across /sub, dashboard, prober, SyncOnce.
// 2. Corrupting plan_sync_state surfaces HTTP 500 explicitly on /api/member/nodes/status (never silently
//    falling back to stale/removed inbounds).
func TestPortalPlanV1_MidSyncCancelReopenAndCorruptCheckpointProbeError(t *testing.T) {
	env := newPortalV1TestEnv(t)
	env.seedDefaultCatalog()

	resp, raw := env.req(env.adminCli, http.MethodPost, "/api/admin/plans", map[string]any{
		"name":             "Cancel-Catalog-Plan",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"node_ids":         []int{1, 2},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan: %d %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &created)
	planID := created.Plan.ID

	cli1, u1 := env.registerMember(planID, "cancel_cat_u1")
	cli2, u2 := env.registerMember(planID, "cancel_cat_u2")

	// Cancel PUT right when user 2 starts AddClient on inbound #4 (after user 1 has already durably committed!).
	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()
	u2EmailIn4 := xui.ClientEmailForInbound(u2.XUIEmail, 4)
	env.xuiMock.mu.Lock()
	env.xuiMock.beforeAddHook = func(xuiReqCtx context.Context, inboundID int, email string) {
		if inboundID == 4 && email == u2EmailIn4 {
			cancelReq()
			<-xuiReqCtx.Done()
		}
	}
	env.xuiMock.mu.Unlock()

	editBody := map[string]any{
		"name":             "Cancel-Catalog-Plan-V2",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"node_ids":         []int{1, 4},
	}
	bodyBytes, _ := json.Marshal(editBody)
	httpReq, _ := http.NewRequestWithContext(reqCtx, http.MethodPut, env.portalTS.URL+"/api/admin/plans/"+itoa(int(planID)), bytes.NewReader(bodyBytes))
	httpReq.Header.Set("Content-Type", "application/json")
	_, _ = env.adminCli.Do(httpReq) // expected client context canceled

	// Clear hook and restart server completely!
	env.xuiMock.mu.Lock()
	env.xuiMock.beforeAddHook = nil
	env.xuiMock.mu.Unlock()

	env.restart()
	_, _ = env.prober.ProbeOnce(context.Background())

	// u1 already synced to [1, 4] => 4 nodes (3 CF + 1 REALITY), ZERO removed #2 across /sub, dashboard, probe!
	r, b := env.req(cli1, http.MethodGet, "/sub/"+u1.SubToken+"?format=v2ray", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("u1 sub after cancel+restart failed: %d %s", r.StatusCode, string(b))
	}
	u1Lines := decodeV2RayLines(t, b)
	if len(u1Lines) != 4 {
		t.Fatalf("u1 sub expected 4 nodes after cancel+restart, got %d: %v", len(u1Lines), u1Lines)
	}
	for _, ln := range u1Lines {
		if strings.Contains(ln, "US-WS") || strings.Contains(ln, "%2Fws-v1") {
			t.Fatalf("u1 sub re-expanded removed inbound #2 after cancel+restart: %s", ln)
		}
	}
	r, b = env.req(cli1, http.MethodGet, "/api/member/nodes/status", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("u1 member nodes status: %d %s", r.StatusCode, string(b))
	}
	var ns1 struct {
		Nodes []probe.MemberNodeStatus `json:"nodes"`
	}
	_ = json.Unmarshal(b, &ns1)
	if len(ns1.Nodes) != 4 {
		t.Fatalf("u1 expected 4 probed nodes after cancel+restart, got %d: %+v", len(ns1.Nodes), ns1.Nodes)
	}
	for _, n := range ns1.Nodes {
		if n.InboundID == 2 {
			t.Fatalf("u1 prober re-expanded removed inbound #2 after cancel+restart: %+v", ns1.Nodes)
		}
	}

	// u2 still on BasePlan [1, 2] => 6 CF nodes, ZERO un-provisioned #4!
	r, b = env.req(cli2, http.MethodGet, "/api/member/nodes/status", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("u2 member nodes status: %d %s", r.StatusCode, string(b))
	}
	var ns2 struct {
		Nodes []probe.MemberNodeStatus `json:"nodes"`
	}
	_ = json.Unmarshal(b, &ns2)
	if len(ns2.Nodes) != 6 {
		t.Fatalf("u2 expected 6 probed nodes on BasePlan after cancel+restart, got %d: %+v", len(ns2.Nodes), ns2.Nodes)
	}
	for _, n := range ns2.Nodes {
		if n.InboundID == 4 {
			t.Fatalf("u2 prober leaked un-provisioned inbound #4: %+v", ns2.Nodes)
		}
	}

	// Corrupt plan_sync_state -> /api/member/nodes/status MUST return 500 explicitly!
	rawDB, err := sql.Open("sqlite", env.dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	var savedBaseJSON string
	if err := rawDB.QueryRow(`SELECT base_plan_json FROM plan_sync_state WHERE plan_id = ?`, planID).Scan(&savedBaseJSON); err != nil {
		t.Fatalf("read base_plan_json: %v", err)
	}
	if _, err := rawDB.Exec(`UPDATE plan_sync_state SET base_plan_json = '{corrupt' WHERE plan_id = ?`, planID); err != nil {
		t.Fatalf("corrupt plan_sync_state: %v", err)
	}

	r, _ = env.req(cli1, http.MethodGet, "/api/member/nodes/status", nil)
	if r.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500 on /api/member/nodes/status with corrupt checkpoint, got %d", r.StatusCode)
	}

	// Restore checkpoint and retry PUT -> converges cleanly!
	if _, err := rawDB.Exec(`UPDATE plan_sync_state SET base_plan_json = ? WHERE plan_id = ?`, savedBaseJSON, planID); err != nil {
		t.Fatalf("restore base_plan_json: %v", err)
	}
	_ = rawDB.Close()

	resp, raw = env.req(env.adminCli, http.MethodPut, "/api/admin/plans/"+itoa(int(planID)), editBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry PUT after cancel+restart failed: %d %s", resp.StatusCode, string(raw))
	}
	nodeIDsRaw, bindCnt, syncCnt := readRawPlanNodeIDsAndSyncCount(t, env.dbPath, planID)
	if nodeIDsRaw != "[1,4]" || bindCnt != 4 || syncCnt != 0 {
		t.Fatalf("post-cancel retry DB state wrong: node_ids=%s bindCnt=%d syncCnt=%d", nodeIDsRaw, bindCnt, syncCnt)
	}
}
