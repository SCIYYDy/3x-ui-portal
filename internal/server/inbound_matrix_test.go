package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
)

func inboundPortal(t *testing.T, upstream model.XUIConfig) (*httptest.Server, *http.Client) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, DBPath: filepath.Join(dir, "portal.db"), DownloadsDir: dir, SyncInterval: time.Minute, ProbeInterval: time.Minute}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := httptest.NewServer(server.New(cfg, st, auth.NewManager("local-test-session", false), syncer.New(st, time.Minute, nil), nil, nil))
	t.Cleanup(srv.Close)
	admin := newHTTPClient(t)
	r, _ := doJSONReq(t, admin, "POST", srv.URL+"/api/setup", map[string]any{"site_name": "入站验收", "username": "admin", "password": "LocalFixturePass123"})
	if r.StatusCode != 201 {
		t.Fatal(r.StatusCode)
	}
	r, _ = doJSONReq(t, admin, "PUT", srv.URL+"/api/admin/settings", model.SiteSettings{SiteName: "入站验收", PublicBaseURL: srv.URL, XUI: upstream})
	if r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
	return srv, admin
}

type protocolCase struct{ protocol, settings, stream string }

func inboundCases() []protocolCase {
	const tcp = `{"network":"tcp","security":"none","tcpSettings":{}}`
	const cert = `"tlsSettings":{"alpn":["h3"],"certificates":[{"certificateFile":"/tmp/a280-cert.pem","keyFile":"/tmp/a280-key.pem"}]}`
	return []protocolCase{
		{"vless", `{"clients":[],"decryption":"none"}`, tcp},
		{"vmess", `{"clients":[]}`, `{"network":"kcp","security":"none","kcpSettings":{"mtu":1350}}`},
		{"trojan", `{"clients":[]}`, `{"network":"httpupgrade","security":"none","httpupgradeSettings":{"path":"/demo"}}`},
		{"shadowsocks", `{"method":"aes-256-gcm","password":"fixture-ss-password","network":"tcp,udp","clients":[]}`, tcp},
		{"wireguard", `{"mtu":1420,"subnetIp":"10.0.0.0","subnetCidr":24,"peers":[],"clients":[]}`, `{"security":"none"}`},
		{"hysteria", `{"version":2,"clients":[]}`, `{"network":"hysteria","security":"tls","hysteriaSettings":{"version":2},` + cert + `}`},
		{"http", `{"accounts":[{"user":"local","pass":"local-test-only"}],"allowTransparent":false}`, ""},
		{"mixed", `{"auth":"password","accounts":[{"user":"local","pass":"local-test-only"}],"udp":false}`, ""},
		{"tunnel", `{"allowedNetwork":"tcp","rewriteAddress":"127.0.0.1","rewritePort":9,"portMap":{},"followRedirect":false}`, `{"security":"none"}`},
		{"tun", `{"name":"lab280","mtu":1500,"gateway":["10.28.0.1/24"],"dns":[],"autoSystemRoutingTable":[],"autoOutboundsInterface":"auto"}`, ""},
		{"mtproto", `{"fakeTlsDomain":"example.test","clients":[]}`, ""},
		{"amneziawg", `{"server":{"subnetIp":"10.8.1.0","subnetCidr":24,"kernelMode":false},"clients":[]}`, ""},
		{"tuic", `{"server":{"certificate":"/tmp/a280-cert.pem","private_key":"/tmp/a280-key.pem","alpn":["h3"],"congestion_control":"bbr"},"clients":[]}`, ""},
		{"masque", `{"address":["10.14.0.1/24","fd14::1/64"],"clients":[]}`, `{"network":"masque","security":"tls","masqueSettings":{"path":"/.well-known/masque/ip/*/*/"},` + cert + `}`},
	}
}
func (c protocolCase) payload(i int) map[string]any {
	return map[string]any{"native": true, "protocol": c.protocol, "port": 38000 + i, "listen": "127.0.0.1", "remark": "lab-" + c.protocol, "enable": false, "raw_settings": c.settings, "raw_stream_settings": c.stream}
}
func TestInboundCreateMatrix(t *testing.T) {
	mock := newInboundTestMockXUI()
	upstream := httptest.NewServer(mock)
	defer upstream.Close()
	srv, admin := inboundPortal(t, model.XUIConfig{BaseURL: upstream.URL, AuthMode: model.XUIAuthBearer, APIToken: mock.token, APIVersion: model.XUIAPIVersionV3})
	api := srv.URL + "/api/admin/xui/inbounds"
	var wg sync.WaitGroup
	for i, c := range inboundCases() {
		wg.Go(func() {
			r, raw := doJSONReq(t, admin, "POST", api, c.payload(i))
			if r.StatusCode != 201 {
				t.Errorf("%s POST status=%d: %s", c.protocol, r.StatusCode, raw)
				return
			}
			var result struct{ Inbound struct{ ID int } }
			if err := json.Unmarshal(raw, &result); err != nil || result.Inbound.ID == 0 {
				t.Errorf("%s invalid create response", c.protocol)
				return
			}
			r, raw = doJSONReq(t, admin, "GET", api, nil)
			var rows struct {
				Inbounds []struct {
					ID          int
					Protocol    string
					ClientCount int    `json:"client_count"`
					Settings    string `json:"raw_settings"`
					Stream      string `json:"raw_stream_settings"`
				}
			}
			if r.StatusCode != 200 || json.Unmarshal(raw, &rows) != nil {
				t.Errorf("%s GET failed", c.protocol)
				return
			}
			for _, row := range rows.Inbounds {
				if row.ID != result.Inbound.ID {
					continue
				}
				if row.Protocol != c.protocol || row.ClientCount != 0 || row.Settings == "" || row.Stream != c.stream {
					t.Errorf("%s read-back mismatch", c.protocol)
				}
				t.Logf("%s POST=201 GET=200 clients=%d", c.protocol, row.ClientCount)
				return
			}
			t.Errorf("%s missing from list", c.protocol)
		})
	}
	wg.Wait()
	for i, c := range []protocolCase{
		{"http", `{"accounts":[]}`, `{"network":"ws","security":"none"}`},
		{"hysteria", `{"version":2}`, `{"network":"hysteria","security":"none"}`},
		{"vless", `{"decryption":"none"}`, `{"network":"kcp","security":"tls"}`},
		{"vless", `{"decryption":"none"}`, `{"network":"xdrive","security":"none"}`},
		{"vmess", `{}`, `{"network":"xdrive","security":"none"}`},
		{"shadowsocks", `{"network":"tcp,udp"}`, `{"network":"tcp","security":"reality"}`},
		{"vless", `{"decryption":"none"}`, `{"network":"ws","security":"none","grpcSettings":{}}`},
		{"vmess", `{"clients":[{"id":"unexpected"}]}`, `{"network":"tcp","security":"none"}`},
		{"mixed", `{"auth":"password","accounts":[]}`, ""},
	} {
		r, _ := doJSONReq(t, admin, "POST", api, c.payload(100+i))
		if r.StatusCode != 400 {
			t.Errorf("invalid %s case %d got %d", c.protocol, i, r.StatusCode)
		}
	}
	mock.mu.Lock()
	n := len(mock.inbounds)
	mock.mu.Unlock()
	if n != len(inboundCases())+2 {
		t.Errorf("upstream has %d rows after invalid requests", n)
	}
	// Metadata-only edit keeps the freshly read details and existing membership.
	r, _ := doJSONReq(t, admin, "PUT", api+"/"+strconv.Itoa(1), map[string]any{"native": true, "protocol": "vless", "port": 18443, "remark": "renamed"})
	if r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
	_, raw := doJSONReq(t, admin, "GET", api, nil)
	var view struct {
		Inbounds []struct {
			ID       int
			Revision string `json:"edit_revision"`
		}
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	revision := view.Inbounds[0].Revision
	if revision == "" {
		t.Fatal("missing edit revision")
	}
	statuses := make(chan int, 2)
	for _, remark := range []string{"first", "second"} {
		wg.Go(func() {
			status := 0
			defer func() { statuses <- status }()
			r, _ := doJSONReq(t, admin, "PUT", api+"/1", map[string]any{"native": true, "protocol": "vless", "port": 18443, "remark": remark, "edit_revision": revision})
			status = r.StatusCode
		})
	}
	wg.Wait()
	a, b := <-statuses, <-statuses
	if (a != 200 || b != 409) && (a != 409 || b != 200) {
		t.Fatalf("concurrent edit results %d,%d; want one success, one conflict", a, b)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if mock.inbounds[0].StreamSettings != newInboundTestMockXUI().inbounds[0].StreamSettings {
		t.Fatal("metadata edit changed stream")
	}
}
