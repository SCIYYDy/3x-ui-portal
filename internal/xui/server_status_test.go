package xui_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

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

func TestChaosGetServerStatusMalformedResponsesAndRelogin(t *testing.T) {
	ctx := context.Background()

	// 1. 500 Internal Server Error -> graceful error (not route-not-found, no panic)
	t.Run("500", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "panel crashed", http.StatusInternalServerError)
		}))
		defer ts.Close()
		cli, _ := xui.NewClient(model.XUIConfig{BaseURL: ts.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok"})
		if _, err := cli.GetServerStatus(ctx); err == nil || xui.IsRouteNotFound(err) {
			t.Fatalf("expected non-404 error on 500, got %v", err)
		}
	})

	// 2. HTML login page returned with 200 OK -> triggers automatic session re-login and succeeds!
	t.Run("HTML_Login_Page_AutoRelogin", func(t *testing.T) {
		var loginCalls atomic.Int32
		var statusCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/login":
				loginCalls.Add(1)
				http.SetCookie(w, &http.Cookie{Name: "3x-ui", Value: "fresh-session"})
				_, _ = w.Write([]byte(`{"success":true}`))
			case "/panel/api/server/status":
				if statusCalls.Add(1) == 1 {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>3x-ui Login</title></head><body>Login</body></html>`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"obj":{"netTraffic":{"sent":1000,"recv":2000}}}`))
			}
		}))
		defer ts.Close()

		cli, _ := xui.NewClient(model.XUIConfig{
			BaseURL: ts.URL, AuthMode: model.XUIAuthSession, Username: "admin", Password: "pw",
		})
		st, err := cli.GetServerStatus(ctx)
		if err != nil {
			t.Fatalf("expected auto relogin after HTML login page, got err=%v", err)
		}
		if loginCalls.Load() != 2 || !st.HasNetTraffic || st.NetTraffic.Sent != 1000 || st.NetTraffic.Recv != 2000 {
			t.Fatalf("unexpected relogin result: logins=%d st=%+v", loginCalls.Load(), st)
		}
	})

	// 3. Null obj, null netTraffic, negative numbers, normal scientific notation, huge overflow scientific notation, corrupted JSON
	cases := []struct {
		name      string
		body      string
		wantErr   bool
		wantHasNT bool
		wantSent  int64
		wantRecv  int64
	}{
		{name: "obj_null", body: `{"success":true,"obj":null}`, wantHasNT: false},
		{name: "netTraffic_null", body: `{"success":true,"obj":{"netTraffic":null,"uptime":10}}`, wantHasNT: false},
		{name: "negative_counters", body: `{"success":true,"obj":{"netTraffic":{"sent":-500,"recv":-1000.9}}}`, wantHasNT: true, wantSent: 0, wantRecv: 0},
		{name: "valid_scientific", body: `{"success":true,"obj":{"netTraffic":{"sent":1.5e9,"recv":"2.5e9"}}}`, wantHasNT: true, wantSent: 1500000000, wantRecv: 2500000000},
		{name: "huge_scientific_overflow", body: `{"success":true,"obj":{"netTraffic":{"sent":1e30,"recv":"9.9e25"}}}`, wantHasNT: false, wantSent: 0, wantRecv: 0},
		{name: "huge_float_at_2pow63", body: `{"success":true,"obj":{"netTraffic":{"sent":9223372036854775808,"recv":1e20}}}`, wantHasNT: false, wantSent: 0, wantRecv: 0},
		{name: "netTraffic_wrong_type", body: `{"success":true,"obj":{"netTraffic":"corrupted"}}`, wantHasNT: false},
		{name: "obj_array_malformed", body: `{"success":true,"obj":[1,2,3]}`, wantErr: true},
		{name: "truncated_json", body: `{"success":true,"obj":{"netTr`, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer ts.Close()

			cli, _ := xui.NewClient(model.XUIConfig{BaseURL: ts.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok"})
			st, err := cli.GetServerStatus(ctx)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %s, got st=%+v", tc.name, st)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}
			if st.HasNetTraffic != tc.wantHasNT || st.NetTraffic.Sent != tc.wantSent || st.NetTraffic.Recv != tc.wantRecv {
				t.Fatalf("%s mismatch: got %+v, want hasNT=%v sent=%d recv=%d",
					tc.name, st, tc.wantHasNT, tc.wantSent, tc.wantRecv)
			}
			if st.NetTraffic.Sent < 0 || st.NetTraffic.Recv < 0 {
				t.Fatalf("%s produced negative counter: %+v", tc.name, st)
			}
		})
	}

	// 4. Connection timeout -> graceful context deadline error without panic.
	t.Run("Timeout", func(t *testing.T) {
		release := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(release)
			ts.Close()
		}()

		cli, _ := xui.NewClient(model.XUIConfig{BaseURL: ts.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok"})
		tCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
		defer cancel()
		if _, err := cli.GetServerStatus(tCtx); err == nil {
			t.Fatalf("expected timeout error")
		}
	})
}
