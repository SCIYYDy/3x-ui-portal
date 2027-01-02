package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

// TestInboundBrowserFixture serves the built Portal with an isolated local
// session, a mock upstream and request counters for manual Chrome verification.
func TestInboundBrowserFixture(t *testing.T) {
	dir := os.Getenv("PORTAL_TEST_BROWSER_DIR")
	if dir == "" {
		t.Skip("requires an explicit local browser fixture directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	mock := newInboundTestMockXUI()
	mock.inbounds = nil
	up := httptest.NewServer(mock)
	defer up.Close()
	srv, admin := inboundPortal(t, model.XUIConfig{BaseURL: up.URL, AuthMode: model.XUIAuthBearer, APIToken: mock.token, APIVersion: model.XUIAPIVersionV3})
	u, _ := url.Parse(srv.URL)
	cookies := admin.Jar.Cookies(u)
	proxy := httputil.NewSingleHostReverseProxy(u)
	mu := sync.Mutex{}
	counts := map[string]int{}
	failList := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fixture/viewport":
			width, _ := strconv.Atoi(r.URL.Query().Get("width"))
			if width != 390 {
				width = 1440
			}
			height := 900
			if width == 390 {
				height = 844
			}
			theme := "light"
			if r.URL.Query().Get("theme") == "dark" {
				theme = "dark"
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!doctype html><html><head><title>入站表单本地验证</title><style>*{margin:0;border:0}iframe{display:block}</style></head><body><script>localStorage.setItem('portal-theme',%q)</script><iframe id="viewport" title="Portal" width="%d" height="%d" src="/admin/inbounds"></iframe></body></html>`, theme, width, height)
			return
		case "/fixture/counts":
			mu.Lock()
			defer mu.Unlock()
			json.NewEncoder(w).Encode(counts)
			return
		case "/fixture/mode":
			mu.Lock()
			defer mu.Unlock()
			counts = map[string]int{}
			failList = r.URL.Query().Get("mode") == "fail-list"
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			mu.Lock()
			counts[r.Method+" "+r.URL.Path]++
			fail := failList && r.URL.Path == "/api/admin/xui/inbounds" && r.Method == "GET"
			mu.Unlock()
			if fail {
				http.Error(w, "本地列表刷新故障", 503)
				return
			}
			if r.Method == "POST" && r.URL.Path == "/api/admin/xui/inbounds" {
				time.Sleep(250 * time.Millisecond)
			}
		}
		r.Header.Del("Cookie") // Authenticate only with this disposable Portal session.
		for _, c := range cookies {
			r.AddCookie(c)
		}
		proxy.ServeHTTP(w, r)
	})
	endpoint := httptest.NewServer(handler)
	defer endpoint.Close()
	if err := os.WriteFile(filepath.Join(dir, "origin"), []byte(endpoint.URL), 0600); err != nil {
		t.Fatal(err)
	}
	t.Log("Browser fixture listening on", endpoint.URL)
	for i := 0; i < 1800; i++ {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
