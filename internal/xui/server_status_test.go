package xui_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestGetServerStatusV3AndFlexibleTypes(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sub/panel/api/server/status" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer secret-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"success": true,
			"msg": "",
			"obj": {
				"uptime": 86400.4,
				"netIO": { "up": 1234.6, "down": "5678" },
				"netTraffic": { "sent": 1073741824.2, "recv": 2147483648 }
			}
		}`))
	}))
	defer ts.Close()

	cli, err := xui.NewClient(model.XUIConfig{
		BaseURL:    ts.URL + "/sub",
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "secret-tok",
		APIVersion: model.XUIAPIVersionV3,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	st, err := cli.GetServerStatus(context.Background())
	if err != nil {
		t.Fatalf("GetServerStatus: %v", err)
	}
	if !st.HasNetTraffic {
		t.Fatalf("expected HasNetTraffic=true")
	}
	if st.NetTraffic.Sent != 1073741824 || st.NetTraffic.Recv != 2147483648 {
		t.Fatalf("unexpected netTraffic: %+v", st.NetTraffic)
	}
	if st.NetIO.Up != 1235 || st.NetIO.Down != 5678 {
		t.Fatalf("unexpected netIO: %+v", st.NetIO)
	}
	if st.Uptime != 86400 {
		t.Fatalf("unexpected uptime: %d", st.Uptime)
	}
}

func TestGetServerStatusV2SessionReloginAndMissingFields(t *testing.T) {
	var loginCalls atomic.Int32
	var statusCalls atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			loginCalls.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "3x-ui", Value: "ok-sess"})
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/panel/api/server/status":
			n := statusCalls.Add(1)
			if n == 1 {
				// Simulate expired session once -> client must re-login automatically.
				http.Error(w, "expired", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"obj":{"uptime":123}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cli, err := xui.NewClient(model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthSession,
		Username:   "admin",
		Password:   "pass",
		APIVersion: model.XUIAPIVersionV2,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	st, err := cli.GetServerStatus(context.Background())
	if err != nil {
		t.Fatalf("GetServerStatus after relogin: %v", err)
	}
	if loginCalls.Load() != 2 {
		t.Fatalf("expected 2 login calls (initial + relogin), got %d", loginCalls.Load())
	}
	if st.HasNetTraffic {
		t.Fatalf("expected HasNetTraffic=false when netTraffic omitted")
	}
	if st.Uptime != 123 {
		t.Fatalf("expected uptime=123, got %d", st.Uptime)
	}
}

func TestGetServerStatus404Detected(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer ts.Close()

	cli, err := xui.NewClient(model.XUIConfig{
		BaseURL:  ts.URL,
		AuthMode: model.XUIAuthBearer,
		APIToken: "tok",
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	_, err = cli.GetServerStatus(context.Background())
	if err == nil || !xui.IsRouteNotFound(err) {
		t.Fatalf("expected route not found error, got %v", err)
	}
}
