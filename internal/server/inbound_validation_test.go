package server_test

import (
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
