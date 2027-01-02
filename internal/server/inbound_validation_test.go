package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func TestInboundValidationBeforeUpstreamWrite(t *testing.T) {
	mock := newInboundTestMockXUI()
	mock.inbounds[0].Port = 0 // An imported ordinary listener with an old zero port.
	mock.inbounds[0].StreamSettings = `{"method":"ws","wsSettings":{"path":"/before"},"sockopt":{"tcpKeepAliveIdle":41},"extension":{"keep":true}}`
	mock.inbounds[1].StreamSettings = `{"network":"xhttp","security":"reality","realitySettings":{"minClientVer":"0.0.0"},"xhttpSettings":{"mode":"stream-one","extra":{"downloadSettings":{}}}}`
	var writes atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
		}
		mock.ServeHTTP(w, r)
	}))
	defer upstream.Close()
	srv, admin := inboundPortal(t, model.XUIConfig{BaseURL: upstream.URL, AuthMode: model.XUIAuthBearer, APIToken: mock.token, APIVersion: model.XUIAPIVersionV3})
	api := srv.URL + "/api/admin/xui/inbounds"
	check := func(method, url string, p map[string]any, status int, message string) {
		t.Helper()
		before := writes.Load()
		r, body := doJSONReq(t, admin, method, url, p)
		delta := writes.Load() - before
		if r.StatusCode != status || (message != "" && !strings.Contains(string(body), message)) {
			t.Fatalf("%s %s got %d; expected %d and %q", method, url, r.StatusCode, status, message)
		}
		if (status == 400 && delta != 0) || (status < 300 && delta != 1) {
			t.Fatalf("status %d sent %d upstream writes", status, delta)
		}
	}
	p := inboundCases()[0].payload(101)
	for _, obj := range []string{`"downloadSettings":{}`, `"extra":{"downloadSettings":{}}`} {
		p["raw_stream_settings"] = `{"network":"xhttp","xhttpSettings":{"mode":"stream-one",` + obj + `}}`
		check("POST", api, p, 400, "downloadSettings")
		check("PUT", api+"/1", p, 400, "downloadSettings")
		p["raw_stream_settings"] = strings.Replace(p["raw_stream_settings"].(string), "stream-one", "auto", 1)
		check("POST", api, p, 201, "")
	}
	// Raw overrides on both the old flat API and the native form must use the
	// effective wire configuration before the panel receives a write.
	for _, native := range []bool{true, false} {
		p["native"] = native
		for _, tc := range []struct{ stream, issue string }{
			{`{"network":"xhttp","XHTTPSettings":{"Mode":"stream-one","Extra":{"DownloadSettings":{}}}}`, "downloadSettings"},
			{`{"network":"ws","splithttpSettings":{"mode":"stream-one","downloadSettings":{}}}`, "downloadSettings"},
			{`{"network":"xhttp","xhttpSettings":{"mode":"auto","extra":[]}}`, "extra"},
		} {
			p["raw_stream_settings"] = tc.stream
			check("POST", api, p, 400, tc.issue)
			check("PUT", api+"/1", p, 400, tc.issue)
		}
		for _, extra := range []string{"null", "{}", `{"mode":"stream-one"}`} {
			p["raw_stream_settings"] = `{"network":"xhttp","xhttpSettings":{"mode":"stream-one","downloadSettings":{},"extra":` + extra + `}}`
			check("POST", api, p, 201, "")
		}
	}
	// Existing member credentials survive an inbound edit. Reject changing a
	// Vision TCP/TLS listener to plaintext before an upstream mutation.
	mock.mu.Lock()
	original := mock.inbounds[0]
	mock.inbounds[0].Settings = `{"decryption":"none","clients":[{"flow":"xtls-rprx-vision"}]}`
	mock.inbounds[0].StreamSettings = `{"network":"tcp","security":"tls"}`
	mock.mu.Unlock()
	check("PUT", api+"/1", map[string]any{"protocol": "vless", "network": "tcp", "port": 12001, "security": "none"}, 400, "Vision")
	mock.mu.Lock()
	mock.inbounds[0] = original
	mock.mu.Unlock()
	// Metadata-only editing revalidates an imported XHTTP configuration.
	meta := map[string]any{"protocol": "vless", "native": true, "port": 18443, "remark": "renamed"}
	check("PUT", api+"/2", meta, 400, "downloadSettings")
	// The stored REALITY version is carried forward on edit. Validate the
	// document after that merge even if advanced fields use different casing.
	advanced := map[string]any{"protocol": "vless", "port": 18443, "network": "xhttp", "security": "reality",
		"raw_stream_settings": `{"network":"xhttp","security":"reality","realitySettings":{},"xhttpSettings":{"mode":"stream-one","Mode":"auto","downloadSettings":{}}}`}
	check("PUT", api+"/2", advanced, 400, "downloadSettings")
	flat := map[string]any{"protocol": "trojan", "network": "grpc", "listen": "127.0.0.1", "port": 0}
	check("PUT", api+"/1", flat, 400, "监听端口")
	flat["protocol"] = "vless"
	check("PUT", api+"/1", flat, 200, "")
	mock.mu.Lock()
	updated := mock.inbounds[0]
	mock.mu.Unlock()
	var stream map[string]any
	if err := json.Unmarshal([]byte(updated.StreamSettings), &stream); err != nil {
		t.Fatal(err)
	}
	if stream["network"] != "grpc" || stream["grpcSettings"] == nil || stream["wsSettings"] != nil || stream["method"] != nil ||
		stream["sockopt"] == nil || stream["extension"] == nil || !strings.Contains(updated.Settings, "existing-uuid-1") || !strings.Contains(updated.Settings, "existing-uuid-2") {
		t.Fatal("changing legacy WS to gRPC lost shared settings or retained WS options")
	}
	p = inboundCases()[0].payload(102)
	for _, listen := range []string{"", "*", "0.0.0.0", "127.0.0.1", "::", "::1"} {
		p["port"], p["listen"] = 0, listen
		check("POST", api, p, 400, "监听端口")
		check("PUT", api+"/2", p, 400, "监听端口")
	}
	for _, listen := range []string{"/tmp/local.sock", "@abstract"} {
		p["listen"] = listen
		check("POST", api, p, 201, "")
	}
	p["raw_stream_settings"], p["raw_settings"], p["listen"] = "", "", mock.inbounds[0].Listen
	check("PUT", api+"/1", p, 200, "")
	p["listen"] = "192.0.2.2"
	check("PUT", api+"/1", p, 400, "监听端口")
	for _, port := range []int{1, 65535} {
		p["port"] = port
		check("PUT", api+"/1", p, 200, "")
	}
	for _, port := range []int{-1, 65536} {
		p["port"] = port
		check("PUT", api+"/1", p, 400, "监听端口")
	}
}
