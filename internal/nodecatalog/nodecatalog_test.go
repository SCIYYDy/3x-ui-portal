package nodecatalog_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func makeHTTPResp(status int, body string, headers map[string]string) *http.Response {
	h := make(http.Header)
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func openCatalogTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "catalog_test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func sampleInbounds() []xui.Inbound {
	return []xui.Inbound{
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
			StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"dest":"www.example.com:443","serverNames":["www.example.com","cdn.example.com"],"shortIds":["abcd"],"settings":{"publicKey":"PUBKEY_SIM_123","fingerprint":"chrome","spiderX":"/"}}}`,
		},
		{
			ID:             5,
			Remark:         "SS-Direct",
			Enable:         true,
			Listen:         "0.0.0.0",
			Port:           18388,
			Protocol:       "shadowsocks",
			Settings:       `{"method":"2022-blake3-aes-128-gcm","password":"serverpw","clients":[]}`,
			StreamSettings: `{"network":"tcp","security":"none"}`,
		},
	}
}

func TestAddressAndSourceURLValidation(t *testing.T) {
	validCF := map[string]string{
		"198.51.100.1":    "198.51.100.1",
		" [2001:db8::1] ": "2001:db8::1",
		"CF.Example.COM":  "cf.example.com",
		"203.0.113.42":    "203.0.113.42",
	}
	for in, want := range validCF {
		got, err := nodecatalog.ValidateCFAddress(in)
		if err != nil || got != want {
			t.Fatalf("ValidateCFAddress(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}

	invalidCF := []string{
		"",
		"   ",
		"104.16.0.0/13",
		"2400:cb00::/32",
		"127.0.0.1",
		"0.0.0.0",
		"::",
		"::1",
		"10.0.0.5",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"198.18.0.1",
		"localhost",
		"api.localhost",
		"svc.local",
		"panel.internal",
		"3x-ui",
		"198.51.100.1:443",
		"https://cf.example.com",
		"cf.example.com/path",
		"1.2.3.999",
	}
	for _, bad := range invalidCF {
		if got, err := nodecatalog.ValidateCFAddress(bad); err == nil {
			t.Fatalf("expected ValidateCFAddress(%q) to fail, got %q", bad, got)
		}
	}

	// Domain host must reject IP literals
	if _, err := nodecatalog.ValidateDomainHost("198.51.100.1", "CF 业务域名"); err == nil {
		t.Fatalf("expected ValidateDomainHost to reject IPv4")
	}
	if _, err := nodecatalog.ValidateDomainHost("2001:db8::1", "CF 业务域名"); err == nil {
		t.Fatalf("expected ValidateDomainHost to reject IPv6")
	}

	// Source URL validation
	if err := nodecatalog.ValidateCFPoolSourceURL("https://trusted.example.com/cf-ips.txt"); err != nil {
		t.Fatalf("valid https source rejected: %v", err)
	}
	badURLs := []struct {
		url  string
		want error
	}{
		{"http://trusted.example.com/cf-ips.txt", nodecatalog.ErrSourceHTTPSRequired},
		{"https://user:secret@trusted.example.com/cf-ips.txt", nodecatalog.ErrSourceCredsForbidden},
		{"https://www.cloudflare.com/ips-v4", nodecatalog.ErrCloudflareRangeBlocked},
		{"https://www.cloudflare.com/ips-v6", nodecatalog.ErrCloudflareRangeBlocked},
		{"https://cloudflare.com/ips-v4/", nodecatalog.ErrCloudflareRangeBlocked},
		{"https://api.cloudflare.com/client/v4/ips", nodecatalog.ErrCloudflareRangeBlocked},
		{"https://127.0.0.1/ips.txt", rulesets.ErrSSRFBlocked},
		{"https://10.0.0.1/ips.txt", rulesets.ErrSSRFBlocked},
		{"https://169.254.169.254/latest", rulesets.ErrSSRFBlocked},
		{"https://localhost/ips.txt", rulesets.ErrSSRFBlocked},
		{"https://meta.internal/ips.txt", rulesets.ErrSSRFBlocked},
	}
	for _, tc := range badURLs {
		err := nodecatalog.ValidateCFPoolSourceURL(tc.url)
		if !errors.Is(err, tc.want) {
			t.Fatalf("ValidateCFPoolSourceURL(%q) err=%v, want %v", tc.url, err, tc.want)
		}
	}
}

func TestParseRemoteCFAddressesStrictAddressOnly(t *testing.T) {
	// Valid text with comments, inline remarks (must be discarded), CSV metrics, and duplicates.
	raw := "# comment\n198.51.100.1#US-Remark-Ignored\n198.51.100.2,35ms,0%\n198.51.100.1\ncf-edge.example.com # inline\n[2001:db8::9]\n"
	got, err := nodecatalog.ParseRemoteCFAddresses([]byte(raw))
	if err != nil {
		t.Fatalf("ParseRemoteCFAddresses valid payload failed: %v", err)
	}
	want := []string{"198.51.100.1", "198.51.100.2", "cf-edge.example.com", "2001:db8::9"}
	if len(got) != len(want) {
		t.Fatalf("len=%d got=%v want=%v", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("idx %d got=%q want=%q", i, got[i], want[i])
		}
	}

	// Non-compliant payloads must be rejected cleanly.
	cases := []struct {
		name string
		body []byte
		want error
	}{
		{"empty", []byte("  \n# only comments\n"), nodecatalog.ErrEmptySourceResult},
		{"html", []byte("<!DOCTYPE html><html><body>502 Bad Gateway</body></html>"), nodecatalog.ErrInvalidSourceContent},
		{"json", []byte(`{"ips":["198.51.100.1"]}`), nodecatalog.ErrInvalidSourceContent},
		{"binary", []byte("198.51.100.1\x00evil"), nodecatalog.ErrInvalidSourceContent},
		{"cidr", []byte("104.16.0.0/13\n172.64.0.0/13\n"), nodecatalog.ErrCloudflareRangeBlocked},
		{"private_ip", []byte("198.51.100.1\n10.0.0.1\n"), nodecatalog.ErrInvalidSourceContent},
		{"garbage_line", []byte("198.51.100.1\nnot a valid line\n"), nodecatalog.ErrInvalidSourceContent},
		{"oversized", make([]byte, nodecatalog.MaxCFPoolFetchBytes+1), nodecatalog.ErrResponseTooLarge},
	}
	for _, tc := range cases {
		if _, err := nodecatalog.ParseRemoteCFAddresses(tc.body); !errors.Is(err, tc.want) {
			t.Fatalf("case %s: err=%v, want %v", tc.name, err, tc.want)
		}
	}

	// Over 64 addresses rejected as suspected non-preferred bulk list.
	var many strings.Builder
	for i := 1; i <= model.MaxCFPoolAddresses+1; i++ {
		many.WriteString("198.51.100.")
		many.WriteString(string(rune('0' + (i / 100))))
		many.WriteString("\n")
	}
	// Construct 65 distinct valid public IPs across RFC 5737 198.51.100.x
	many.Reset()
	for i := 1; i <= model.MaxCFPoolAddresses+1; i++ {
		many.WriteString("node")
		many.WriteString(time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC).Format("0405"))
		many.WriteString(".example.com\n")
	}
	if _, err := nodecatalog.ParseRemoteCFAddresses([]byte(many.String())); !errors.Is(err, nodecatalog.ErrInvalidSourceContent) {
		t.Fatalf("expected >64 addresses rejected, got %v", err)
	}
}

func TestSafeCFPoolHTTPClientBlocksSSRFRedirectsAndLeaks(t *testing.T) {
	ctx := context.Background()

	// 1. Default safe client blocks dialing a real local httptest TLS server (loopback SSRF).
	localTS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.1\n"))
	}))
	defer localTS.Close()

	safeCli := nodecatalog.NewSafeCFPoolHTTPClient(3 * time.Second)
	if _, err := safeCli.Get(localTS.URL); !errors.Is(err, rulesets.ErrSSRFBlocked) {
		t.Fatalf("expected safe client to block loopback TLS server with ErrSSRFBlocked, got %v", err)
	}

	// 2. Redirect security & secret-query anti-leakage via mock RoundTripper.
	st := openCatalogTestStore(t)
	mgr := nodecatalog.New(st, nil)
	mgr.SetMinRefreshInterval(0)

	secretToken := "TOP_SECRET_QUERY_TOKEN_998877"
	srcURL := "https://trusted.example.com/cf-list.txt?token=" + secretToken
	if err := st.SaveCFPool(ctx, model.CFPool{
		ManualAddresses: []string{"198.51.100.1"},
		RemoteAddresses: []string{"203.0.113.10"},
		SourceURL:       srcURL,
		IntervalHours:   6,
	}); err != nil {
		t.Fatalf("save pool: %v", err)
	}

	redirectCases := []struct {
		name     string
		location string
		wantErr  error
	}{
		{"downgrade_http", "http://trusted.example.com/other.txt", nodecatalog.ErrSourceHTTPSRequired},
		{"ssrf_loopback", "https://127.0.0.1/secret.txt", rulesets.ErrSSRFBlocked},
		{"cf_official_ranges", "https://www.cloudflare.com/ips-v4", nodecatalog.ErrCloudflareRangeBlocked},
	}
	for _, tc := range redirectCases {
		mgr.SetHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return makeHTTPResp(http.StatusFound, "", map[string]string{"Location": tc.location}), nil
			}),
		})
		poolView, err := mgr.RefreshCFPool(ctx, true, nil)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("redirect %s: err=%v, want %v", tc.name, err, tc.wantErr)
		}
		if strings.Contains(err.Error(), secretToken) || strings.Contains(poolView.LastError, secretToken) {
			t.Fatalf("secret query token leaked in error! err=%q last_error=%q", err.Error(), poolView.LastError)
		}
		// Existing manual + last good remote addresses must be preserved.
		if len(poolView.Addresses) != 2 {
			t.Fatalf("expected preserved 2 addresses after failed redirect, got %v", poolView.Addresses)
		}
	}

	// 3. Too many redirects (>3 hops) blocked cleanly.
	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return makeHTTPResp(http.StatusFound, "", map[string]string{"Location": "https://trusted.example.com/hop"}), nil
		}),
	})
	if _, err := mgr.RefreshCFPool(ctx, true, nil); !errors.Is(err, nodecatalog.ErrTooManyRedirects) {
		t.Fatalf("expected ErrTooManyRedirects, got %v", err)
	}
}

func TestInboundCapabilityRulesAndExpansion(t *testing.T) {
	inbs := sampleInbounds()
	pool := model.CFPool{
		ManualAddresses: []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"},
		IntervalHours:   6,
	}

	// #4 REALITY forbids CF modes and forbids tls_override.
	for _, badMode := range []string{model.NodeModeCFDomain, model.NodeModeCFPool} {
		if _, err := nodecatalog.ValidateAndNormalizeEntry(inbs[3], model.NodeCatalogEntry{
			InboundID: 4, Mode: badMode, Host: "reality.example.com", Port: 443,
		}); err == nil {
			t.Fatalf("expected REALITY to reject mode %s", badMode)
		}
	}
	if _, err := nodecatalog.ValidateAndNormalizeEntry(inbs[3], model.NodeCatalogEntry{
		InboundID: 4, Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 8443,
		Overrides: model.NodeCatalogOverrides{TLSOverride: "tls"},
	}); err == nil {
		t.Fatalf("expected REALITY direct to reject tls_override=tls")
	}
	if _, err := nodecatalog.ValidateAndNormalizeEntry(inbs[3], model.NodeCatalogEntry{
		InboundID: 4, Mode: model.NodeModeDirect, Host: "203.0.113.10",
		Overrides: model.NodeCatalogOverrides{SNI: "unauthorized.example.com"},
	}); err == nil {
		t.Fatalf("expected REALITY to reject SNI outside serverNames")
	}

	// #4 REALITY valid direct with port=0 inherits actual port 8443 and keeps TLSOverride empty.
	realityEntry, err := nodecatalog.ValidateAndNormalizeEntry(inbs[3], model.NodeCatalogEntry{
		InboundID: 4, Name: "REALITY-Direct", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 0,
		Overrides: model.NodeCatalogOverrides{SNI: "cdn.example.com", Flow: "xtls-rprx-vision"},
	})
	if err != nil {
		t.Fatalf("valid REALITY direct failed: %v", err)
	}
	rv := nodecatalog.EvaluateNode(&inbs[3], &realityEntry, model.CFPool{}, 0) // works with empty CF pool!
	if !rv.Ready || rv.NodeCount != 1 || len(rv.Bindings) != 1 {
		t.Fatalf("unexpected REALITY NodeView: %+v", rv)
	}
	rb := rv.Bindings[0]
	if rb.PublicHost != "203.0.113.10" || rb.PublicPort != 8443 || rb.TLSOverride != "" || rb.SNI != "cdn.example.com" || rb.Flow != "xtls-rprx-vision" {
		t.Fatalf("unexpected REALITY binding: %+v", rb)
	}

	// #5 Shadowsocks forbids CF modes and forbids Flow.
	if _, err := nodecatalog.ValidateAndNormalizeEntry(inbs[4], model.NodeCatalogEntry{
		InboundID: 5, Mode: model.NodeModeCFPool, Host: "ss.example.com",
	}); err == nil {
		t.Fatalf("expected Shadowsocks to reject cf_pool")
	}
	if _, err := nodecatalog.ValidateAndNormalizeEntry(inbs[4], model.NodeCatalogEntry{
		InboundID: 5, Mode: model.NodeModeDirect, Host: "203.0.113.10",
		Overrides: model.NodeCatalogOverrides{Flow: "xtls-rprx-vision"},
	}); err == nil {
		t.Fatalf("expected Shadowsocks to reject Flow")
	}

	// #1 gRPC-CF rejects missing serviceName when inbound also has empty serviceName.
	grpcNoSvc := inbs[0]
	grpcNoSvc.StreamSettings = `{"network":"grpc","security":"none","grpcSettings":{"serviceName":""}}`
	if _, err := nodecatalog.ValidateAndNormalizeEntry(grpcNoSvc, model.NodeCatalogEntry{
		InboundID: 1, Mode: model.NodeModeCFPool, Host: "grpc.example.com",
	}); err == nil {
		t.Fatalf("expected gRPC without serviceName to be rejected")
	}

	// #1 gRPC-CF valid with pool -> 3 bindings, port 443, TLS, business domain SNI, pool IPs only as PublicHost.
	grpcEntry, err := nodecatalog.ValidateAndNormalizeEntry(inbs[0], model.NodeCatalogEntry{
		InboundID: 1, Name: "gRPC-CF", Mode: model.NodeModeCFPool, Host: "grpc.example.com",
	})
	if err != nil {
		t.Fatalf("valid gRPC-CF failed: %v", err)
	}
	gv := nodecatalog.EvaluateNode(&inbs[0], &grpcEntry, pool, 1)
	if !gv.Ready || gv.NodeCount != 3 || len(gv.Bindings) != 3 {
		t.Fatalf("unexpected gRPC NodeView: %+v", gv)
	}
	for i, b := range gv.Bindings {
		if b.PublicHost != pool.ManualAddresses[i] || b.PublicPort != 443 || b.SNI != "grpc.example.com" || b.TLSOverride != "tls" || b.GRPCServiceName != "grpc-svc" {
			t.Fatalf("unexpected gRPC binding[%d]: %+v", i, b)
		}
	}

	// #3 XHTTP-CF supports xhttp_host/xhttp_path aliases and rejects flow/grpc overrides.
	xhttpEntry, err := nodecatalog.ValidateAndNormalizeEntry(inbs[2], model.NodeCatalogEntry{
		InboundID: 3, Name: "XHTTP-CF", Mode: model.NodeModeCFDomain, Host: "xhttp.example.com",
		Overrides: model.NodeCatalogOverrides{XHTTPPath: "/custom-xhttp"},
	})
	if err != nil {
		t.Fatalf("valid XHTTP-CF failed: %v", err)
	}
	xv := nodecatalog.EvaluateNode(&inbs[2], &xhttpEntry, model.CFPool{}, 0)
	if !xv.Ready || xv.NodeCount != 1 || xv.Bindings[0].WSPath != "/custom-xhttp" || xv.Bindings[0].PublicHost != "xhttp.example.com" || xv.Bindings[0].TLSOverride != "tls" {
		t.Fatalf("unexpected XHTTP NodeView: %+v", xv)
	}

	// Disabled & deleted inbound views clearly explain why not ready.
	disabledIn := inbs[0]
	disabledIn.Enable = false
	dv := nodecatalog.EvaluateNode(&disabledIn, &grpcEntry, pool, 1)
	if dv.Enabled || dv.Ready || dv.NodeCount != 0 || len(dv.Bindings) != 0 || dv.Reason == "" {
		t.Fatalf("unexpected disabled NodeView: %+v", dv)
	}
	delV := nodecatalog.EvaluateNode(nil, &grpcEntry, pool, 1)
	if delV.Enabled || delV.Ready || delV.NodeCount != 0 || len(delV.Bindings) != 0 || !strings.Contains(delV.Reason, "删除") {
		t.Fatalf("unexpected deleted NodeView: %+v", delV)
	}
}

func TestCFPoolManualPreservationFailureRollbackRateLimitAndConcurrency(t *testing.T) {
	ctx := context.Background()
	st := openCatalogTestStore(t)
	mgr := nodecatalog.New(st, nil)

	curNow := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	mgr.SetNowFunc(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	})
	mgr.SetMinRefreshInterval(30 * time.Second)

	// Configure manual address + remote source URL (default auto_refresh=false, interval=6).
	pv, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		Addresses:     []string{"198.51.100.1", "198.51.100.2"},
		SourceURL:     "https://trusted.example.com/cf.txt?api_key=MY_SECRET_KEY",
		AutoRefresh:   false,
		IntervalHours: 6,
	}, nil, false)
	if err != nil {
		t.Fatalf("UpdateCFPool: %v", err)
	}
	if pv.AutoRefresh || pv.IntervalHours != 6 || len(pv.Addresses) != 2 {
		t.Fatalf("unexpected initial pool view: %+v", pv)
	}

	var mode atomic.Int32 // 0=ok v1, 1=ok v2, 2=HTTP 500, 3=HTML, 4=CIDR, 5=empty
	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch mode.Load() {
			case 0:
				return makeHTTPResp(http.StatusOK, "203.0.113.10#EdgeA\n203.0.113.11#EdgeB\n", nil), nil
			case 1:
				return makeHTTPResp(http.StatusOK, "203.0.113.20\n", nil), nil
			case 2:
				return makeHTTPResp(http.StatusInternalServerError, "upstream boom", nil), nil
			case 3:
				return makeHTTPResp(http.StatusOK, "<html><body>blocked</body></html>", nil), nil
			case 4:
				return makeHTTPResp(http.StatusOK, "104.16.0.0/13\n", nil), nil
			default:
				return makeHTTPResp(http.StatusOK, "# empty\n", nil), nil
			}
		}),
	})

	// 1. First refresh succeeds: manual items preserved + 2 remote items added = 4 total.
	pv1, err := mgr.RefreshCFPool(ctx, true, nil)
	if err != nil {
		t.Fatalf("first refresh failed: %v", err)
	}
	if len(pv1.Addresses) != 4 || len(pv1.ManualAddresses) != 2 || len(pv1.SourceAddresses) != 2 || pv1.LastSuccessAt == "" || pv1.LastError != "" {
		t.Fatalf("unexpected pool after first refresh: %+v", pv1)
	}
	firstSuccessAt := pv1.LastSuccessAt

	// 2. Immediate second manual refresh hits cooldown rate limit (429).
	if _, err := mgr.RefreshCFPool(ctx, true, nil); !errors.Is(err, nodecatalog.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on immediate retry, got %v", err)
	}

	// 3. Advance past cooldown, simulate failures (500, HTML, CIDR, empty):
	// Manual items AND last good remote items AND last_success_at must ALL be preserved!
	for _, failMode := range []int32{2, 3, 4, 5} {
		nowMu.Lock()
		curNow = curNow.Add(40 * time.Second)
		nowMu.Unlock()
		mode.Store(failMode)

		pvFail, failErr := mgr.RefreshCFPool(ctx, true, nil)
		if failErr == nil {
			t.Fatalf("expected failure for mode %d", failMode)
		}
		if strings.Contains(failErr.Error(), "MY_SECRET_KEY") || strings.Contains(pvFail.LastError, "MY_SECRET_KEY") {
			t.Fatalf("secret leaked in failure mode %d", failMode)
		}
		if len(pvFail.Addresses) != 4 || pvFail.LastSuccessAt != firstSuccessAt || pvFail.LastError == "" {
			t.Fatalf("failure mode %d clobbered preserved pool state: %+v", failMode, pvFail)
		}
	}

	// 4. Contract-only PUT (resubmitting merged addresses while changing interval_hours) does NOT promote remote items into manual.
	pvSaved, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		Addresses:     pv1.Addresses,
		SourceURL:     pv1.SourceURL,
		AutoRefresh:   true,
		IntervalHours: 12,
	}, nil, false)
	if err != nil {
		t.Fatalf("contract-only PUT failed: %v", err)
	}
	if len(pvSaved.ManualAddresses) != 2 || len(pvSaved.SourceAddresses) != 2 {
		t.Fatalf("expected manual/remote split preserved on contract-only PUT, got manual=%v source=%v", pvSaved.ManualAddresses, pvSaved.SourceAddresses)
	}

	// 5. Next successful remote refresh rotates old remote items out while keeping manual items intact.
	nowMu.Lock()
	curNow = curNow.Add(40 * time.Second)
	nowMu.Unlock()
	mode.Store(1)
	pv2, err := mgr.RefreshCFPool(ctx, true, nil)
	if err != nil {
		t.Fatalf("second successful refresh failed: %v", err)
	}
	if len(pv2.ManualAddresses) != 2 || len(pv2.SourceAddresses) != 1 || pv2.SourceAddresses[0] != "203.0.113.20" || len(pv2.Addresses) != 3 || pv2.LastError != "" {
		t.Fatalf("unexpected pool after remote rotation: %+v", pv2)
	}

	// 6. Concurrent refresh singleflight under -race.
	mgr.SetMinRefreshInterval(0)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = mgr.RefreshCFPool(ctx, true, nil)
		}()
	}
	wg.Wait()
}

func TestLegacyMigrationLosslessExtractionConflictSafetyAndRollback(t *testing.T) {
	ctx := context.Background()
	inbs := sampleInbounds()
	settings := store.DefaultSiteSettings()

	t.Run("unambiguous_two_plans_plus_direct_8443", func(t *testing.T) {
		st := openCatalogTestStore(t)
		cf1 := []model.PlanInboundBinding{
			{InboundID: 1, Remark: "gRPC-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
			{InboundID: 1, Remark: "gRPC-CF-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
			{InboundID: 1, Remark: "gRPC-CF-03", PublicHost: "198.51.100.3", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		}
		cf2 := []model.PlanInboundBinding{
			{InboundID: 2, Remark: "WS-CF-A", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
			{InboundID: 2, Remark: "WS-CF-B", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
			{InboundID: 2, Remark: "WS-CF-C", PublicHost: "198.51.100.3", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", WSPath: "/ws-path", TLSOverride: "tls"},
		}
		direct4 := model.PlanInboundBinding{
			InboundID: 4, Remark: "REALITY-Direct", PublicHost: "203.0.113.10", PublicPort: 8443, SNI: "www.example.com", Flow: "xtls-rprx-vision",
		}

		p1, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-6", InboundBindings: append(append([]model.PlanInboundBinding{}, cf1...), cf2...)})
		if err != nil {
			t.Fatalf("create p1: %v", err)
		}
		p2, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-7", InboundBindings: append(append(append([]model.PlanInboundBinding{}, cf1...), cf2...), direct4)})
		if err != nil {
			t.Fatalf("create p2: %v", err)
		}

		rep, err := nodecatalog.BootstrapFromLegacy(ctx, st, inbs, settings)
		if err != nil {
			t.Fatalf("BootstrapFromLegacy: %v", err)
		}
		if !rep.Ran || rep.ExtractedPoolCount != 3 || len(rep.MigratedPlanIDs) != 2 {
			t.Fatalf("unexpected migration report: %+v", rep)
		}

		pool, _ := st.GetCFPool(ctx)
		for _, a := range pool.EffectiveAddresses() {
			if a == "203.0.113.10" {
				t.Fatalf("direct address MUST NEVER be extracted into CF pool: %v", pool.EffectiveAddresses())
			}
		}

		cat, _ := st.GetNodeCatalog(ctx)
		if cat.Entries[1].Mode != model.NodeModeCFPool || cat.Entries[2].Mode != model.NodeModeCFPool || cat.Entries[4].Mode != model.NodeModeDirect || cat.Entries[4].Port != 8443 {
			t.Fatalf("unexpected extracted catalog entries: %+v", cat.Entries)
		}

		p1After, _ := st.GetPlan(ctx, p1.ID)
		p2After, _ := st.GetPlan(ctx, p2.ID)
		if len(p1After.NodeIDs) != 2 || p1After.NodeIDs[0] != 1 || p1After.NodeIDs[1] != 2 {
			t.Fatalf("expected p1 node_ids=[1,2], got %v", p1After.NodeIDs)
		}
		if len(p2After.NodeIDs) != 3 || p2After.NodeIDs[2] != 4 {
			t.Fatalf("expected p2 node_ids=[1,2,4], got %v", p2After.NodeIDs)
		}

		// Expanded output preserves custom remarks ("WS-CF-A/B/C") and exact order!
		exp2, err := nodecatalog.ExpandPlanNodes(p2After.NodeIDs, cat, pool, inbs, true)
		if err != nil || len(exp2) != 7 {
			t.Fatalf("re-expand p2 failed: len=%d err=%v", len(exp2), err)
		}
		if exp2[3].Remark != "WS-CF-A" || exp2[4].Remark != "WS-CF-B" || exp2[5].Remark != "WS-CF-C" || exp2[6].PublicPort != 8443 || exp2[6].TLSOverride != "" {
			t.Fatalf("remarks or direct port lost during migration: %+v", exp2)
		}

		// Rollback path restores node_ids=[] while preserving all original bindings.
		if err := nodecatalog.RollbackLegacyMigration(ctx, st); err != nil {
			t.Fatalf("RollbackLegacyMigration: %v", err)
		}
		p2RolledBack, _ := st.GetPlan(ctx, p2.ID)
		if len(p2RolledBack.NodeIDs) != 0 || len(p2RolledBack.InboundBindings) != 7 {
			t.Fatalf("unexpected rollback state: node_ids=%v bindings=%d", p2RolledBack.NodeIDs, len(p2RolledBack.InboundBindings))
		}
	})

	t.Run("conflicts_and_interleaved_order_are_never_force_merged", func(t *testing.T) {
		st := openCatalogTestStore(t)

		// Plan A & Plan B have conflicting CF IP lists for inbound #1.
		pA, _ := st.CreatePlan(ctx, model.Plan{
			Name: "Conflict-A",
			InboundBindings: []model.PlanInboundBinding{
				{InboundID: 1, Remark: "A-1", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls"},
				{InboundID: 1, Remark: "A-2", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls"},
			},
		})
		pB, _ := st.CreatePlan(ctx, model.Plan{
			Name: "Conflict-B",
			InboundBindings: []model.PlanInboundBinding{
				{InboundID: 1, Remark: "B-1", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls"},
				{InboundID: 1, Remark: "B-2", PublicHost: "198.51.100.9", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls"},
			},
		})
		// Plan C has interleaved ordering (#1, #2, #1).
		pC, _ := st.CreatePlan(ctx, model.Plan{
			Name: "Interleaved-C",
			InboundBindings: []model.PlanInboundBinding{
				{InboundID: 1, Remark: "C-1", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls"},
				{InboundID: 2, Remark: "C-2", PublicHost: "ws.example.com", PublicPort: 443, SNI: "ws.example.com", TLSOverride: "tls"},
				{InboundID: 1, Remark: "C-3", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls"},
			},
		})

		rep, err := nodecatalog.BootstrapFromLegacy(ctx, st, inbs, settings)
		if err != nil {
			t.Fatalf("BootstrapFromLegacy: %v", err)
		}
		if len(rep.MigratedPlanIDs) != 0 || rep.ExtractedPoolCount != 0 {
			t.Fatalf("conflicting plans must not be force-merged, got %+v", rep)
		}
		for _, id := range []int64{pA.ID, pB.ID, pC.ID} {
			got, _ := st.GetPlan(ctx, id)
			if len(got.NodeIDs) != 0 || len(got.InboundBindings) == 0 {
				t.Fatalf("plan %d was unexpectedly mutated: %+v", id, got)
			}
		}
	})
}

func openCatalogTestStoreWithPath(t *testing.T) (*store.Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "catalog_test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dbPath
}

func execCatalogSQL(t *testing.T, dbPath, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA busy_timeout = 5000;"); err != nil {
		t.Fatalf("pragma busy_timeout: %v", err)
	}
	if _, err := db.Exec(query); err != nil {
		t.Fatalf("exec sql %q: %v", query, err)
	}
}

func TestCFPoolSlowRefreshConcurrentAdminEditsAndSourceSwitch(t *testing.T) {
	ctx := context.Background()

	const (
		urlA = "https://source-a.example.com/cf-ips.txt"
		urlB = "https://source-b.example.com/cf-ips.txt"
	)

	t.Run("same_source_slow_success_and_failure_preserve_admin_edits_nonblocking", func(t *testing.T) {
		for _, failRefresh := range []bool{false, true} {
			name := "success"
			if failRefresh {
				name = "failure"
			}
			t.Run(name, func(t *testing.T) {
				st := openCatalogTestStore(t)
				mgr := nodecatalog.New(st, nil)
				mgr.SetMinRefreshInterval(0)

				t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
				curNow := t0
				var nowMu sync.Mutex
				mgr.SetNowFunc(func() time.Time {
					nowMu.Lock()
					defer nowMu.Unlock()
					return curNow
				})

				// Seed initial pool with URL_A and a prior remote address so failure rollback is also verified.
				if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
					ManualAddresses: &[]string{"198.51.100.1"},
					SourceURL:       urlA,
					AutoRefresh:     true,
					IntervalHours:   6,
				}, nil, false); err != nil {
					t.Fatalf("seed pool: %v", err)
				}

				reqStarted := make(chan struct{})
				releaseResp := make(chan struct{})
				mgr.SetHTTPClient(&http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						close(reqStarted)
						<-releaseResp
						if failRefresh {
							return makeHTTPResp(http.StatusInternalServerError, "upstream fail", nil), nil
						}
						return makeHTTPResp(http.StatusOK, "203.0.113.50\n", nil), nil
					}),
				})

				refreshDone := make(chan error, 1)
				go func() {
					_, err := mgr.RefreshCFPool(ctx, true, nil)
					refreshDone <- err
				}()

				<-reqStarted

				// While remote HTTP request is blocked, admin edits MUST NOT block or regress!
				nowMu.Lock()
				curNow = t0.Add(2 * time.Second)
				nowMu.Unlock()

				adminDone := make(chan error, 1)
				go func() {
					_, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
						ManualAddresses: &[]string{"198.51.100.1", "198.51.100.9"},
						SourceURL:       urlA,
						AutoRefresh:     false,
						IntervalHours:   12,
					}, nil, false)
					adminDone <- err
				}()

				select {
				case err := <-adminDone:
					if err != nil {
						t.Fatalf("admin UpdateCFPool during slow refresh failed: %v", err)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("admin UpdateCFPool blocked while remote CF refresh was in flight")
				}

				nowMu.Lock()
				curNow = t0.Add(5 * time.Second)
				nowMu.Unlock()
				close(releaseResp)

				refErr := <-refreshDone
				if failRefresh && refErr == nil {
					t.Fatalf("expected refresh error")
				}
				if !failRefresh && refErr != nil {
					t.Fatalf("expected refresh success, got %v", refErr)
				}

				got, err := st.GetCFPool(ctx)
				if err != nil {
					t.Fatalf("GetCFPool: %v", err)
				}
				if got.AutoRefresh {
					t.Fatalf("slow refresh clobbered admin auto_refresh=false")
				}
				if got.IntervalHours != 12 {
					t.Fatalf("slow refresh clobbered admin interval_hours=12, got %d", got.IntervalHours)
				}
				if len(got.ManualAddresses) != 2 || got.ManualAddresses[1] != "198.51.100.9" {
					t.Fatalf("slow refresh clobbered admin manual_addresses, got %v", got.ManualAddresses)
				}
				if failRefresh {
					if got.LastError == "" {
						t.Fatalf("expected last_error recorded on failure")
					}
					if len(got.RemoteAddresses) != 0 {
						t.Fatalf("expected no remote addresses on failed initial fetch, got %v", got.RemoteAddresses)
					}
				} else {
					if got.LastError != "" || got.LastSuccessAt == nil {
						t.Fatalf("expected clean success timestamp after slow refresh, got err=%q ts=%v", got.LastError, got.LastSuccessAt)
					}
					if len(got.RemoteAddresses) != 1 || got.RemoteAddresses[0] != "203.0.113.50" {
						t.Fatalf("expected remote address 203.0.113.50 merged with admin edits, got %v", got.RemoteAddresses)
					}
				}
			})
		}
	})

	t.Run("switch_source_new_succeeds_late_old_success_or_failure_ignored", func(t *testing.T) {
		for _, oldFails := range []bool{false, true} {
			name := "late_old_success"
			if oldFails {
				name = "late_old_failure"
			}
			t.Run(name, func(t *testing.T) {
				st := openCatalogTestStore(t)
				mgr := nodecatalog.New(st, nil)
				mgr.SetMinRefreshInterval(30 * time.Second) // also proves source switch doesn't falsely rate-limit new source

				t1 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
				t2 := t1.Add(3 * time.Second)
				t3 := t1.Add(8 * time.Second)
				curNow := t1
				var nowMu sync.Mutex
				mgr.SetNowFunc(func() time.Time {
					nowMu.Lock()
					defer nowMu.Unlock()
					return curNow
				})

				if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
					ManualAddresses: &[]string{"198.51.100.1"},
					SourceURL:       urlA,
					AutoRefresh:     true,
					IntervalHours:   6,
				}, nil, false); err != nil {
					t.Fatalf("seed urlA: %v", err)
				}

				oldStarted := make(chan struct{})
				releaseOld := make(chan struct{})
				var urlBHits atomic.Int32
				mgr.SetHTTPClient(&http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						switch r.URL.String() {
						case urlA:
							close(oldStarted)
							<-releaseOld
							if oldFails {
								return makeHTTPResp(http.StatusBadGateway, "old source down", nil), nil
							}
							return makeHTTPResp(http.StatusOK, "203.0.113.11\n", nil), nil
						case urlB:
							urlBHits.Add(1)
							return makeHTTPResp(http.StatusOK, "203.0.113.88\n", nil), nil
						default:
							return makeHTTPResp(http.StatusNotFound, "unknown", nil), nil
						}
					}),
				})

				oldDone := make(chan error, 1)
				go func() {
					_, err := mgr.RefreshCFPool(ctx, true, nil)
					oldDone <- err
				}()
				<-oldStarted

				// Switch to URL_B while URL_A is still in flight.
				nowMu.Lock()
				curNow = t2
				nowMu.Unlock()

				pvSwitch, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
					ManualAddresses: &[]string{"198.51.100.1", "198.51.100.2"},
					SourceURL:       urlB,
					AutoRefresh:     false,
					IntervalHours:   6,
				}, nil, false)
				if err != nil {
					t.Fatalf("switch to urlB: %v", err)
				}
				if pvSwitch.LastSuccessAt != "" || pvSwitch.LastError != "" {
					t.Fatalf("expected source switch to clear last_success_at and last_error, got %+v", pvSwitch)
				}

				// Immediately trigger refresh for URL_B while URL_A is STILL blocked!
				// Must NOT coalesce onto URL_A or block on URL_A.
				newDone := make(chan struct {
					pv  nodecatalog.PoolView
					err error
				}, 1)
				go func() {
					pv, rErr := mgr.RefreshCFPool(ctx, true, nil)
					newDone <- struct {
						pv  nodecatalog.PoolView
						err error
					}{pv, rErr}
				}()

				select {
				case res := <-newDone:
					if res.err != nil {
						t.Fatalf("new source urlB refresh failed: %v", res.err)
					}
					if urlBHits.Load() != 1 {
						t.Fatalf("expected urlB fetched once, got %d", urlBHits.Load())
					}
					if len(res.pv.SourceAddresses) != 1 || res.pv.SourceAddresses[0] != "203.0.113.88" {
						t.Fatalf("expected urlB address 203.0.113.88, got %+v", res.pv)
					}
					if res.pv.LastSuccessAt != t2.Format("2006-01-02T15:04:05Z") {
						t.Fatalf("expected urlB last_success_at=%s, got %q", t2.Format("2006-01-02T15:04:05Z"), res.pv.LastSuccessAt)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("new source urlB refresh blocked on old source urlA singleflight")
				}

				// Now let slow old source URL_A finish late at t3!
				nowMu.Lock()
				curNow = t3
				nowMu.Unlock()
				close(releaseOld)
				oldErr := <-oldDone
				if oldFails {
					if oldErr == nil {
						t.Fatalf("expected late old failure to return error to old caller")
					}
				} else {
					if !errors.Is(oldErr, nodecatalog.ErrCFPoolSourceChanged) {
						t.Fatalf("expected ErrCFPoolSourceChanged for late old success, got %v", oldErr)
					}
				}

				// Verify URL_B state is 100% unpolluted (content, error, timestamp, manual addresses, auto_refresh).
				finalPool, err := st.GetCFPool(ctx)
				if err != nil {
					t.Fatalf("GetCFPool: %v", err)
				}
				if finalPool.SourceURL != urlB || finalPool.AutoRefresh || finalPool.LastError != "" {
					t.Fatalf("old source polluted new source config/error: %+v", finalPool)
				}
				if len(finalPool.RemoteAddresses) != 1 || finalPool.RemoteAddresses[0] != "203.0.113.88" {
					t.Fatalf("old source polluted new source remote addresses: %v", finalPool.RemoteAddresses)
				}
				if finalPool.LastSuccessAt == nil || !finalPool.LastSuccessAt.Equal(t2) {
					t.Fatalf("old source polluted new source last_success_at: got %v want %v", finalPool.LastSuccessAt, t2)
				}
				if len(finalPool.ManualAddresses) != 2 {
					t.Fatalf("old source polluted manual addresses: %v", finalPool.ManualAddresses)
				}
			})
		}
	})

	t.Run("switch_source_new_fails_late_old_success_must_not_supply_content_or_timestamp", func(t *testing.T) {
		st := openCatalogTestStore(t)
		mgr := nodecatalog.New(st, nil)
		mgr.SetMinRefreshInterval(0)

		t1 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		mgr.SetNowFunc(func() time.Time { return t1 })

		if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			ManualAddresses: &[]string{"198.51.100.1"},
			SourceURL:       urlA,
			AutoRefresh:     true,
			IntervalHours:   6,
		}, nil, false); err != nil {
			t.Fatalf("seed urlA: %v", err)
		}

		oldStarted := make(chan struct{})
		releaseOld := make(chan struct{})
		mgr.SetHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() == urlA {
					close(oldStarted)
					<-releaseOld
					return makeHTTPResp(http.StatusOK, "203.0.113.11\n", nil), nil
				}
				return makeHTTPResp(http.StatusInternalServerError, "urlB down", nil), nil
			}),
		})

		oldDone := make(chan error, 1)
		go func() {
			_, err := mgr.RefreshCFPool(ctx, true, nil)
			oldDone <- err
		}()
		<-oldStarted

		if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			ManualAddresses: &[]string{"198.51.100.1"},
			SourceURL:       urlB,
			AutoRefresh:     false,
			IntervalHours:   6,
		}, nil, false); err != nil {
			t.Fatalf("switch to urlB: %v", err)
		}

		pvB, errB := mgr.RefreshCFPool(ctx, true, nil)
		if errB == nil || pvB.LastError == "" || pvB.LastSuccessAt != "" {
			t.Fatalf("expected urlB refresh failure without last_success_at, err=%v pv=%+v", errB, pvB)
		}

		close(releaseOld)
		if errA := <-oldDone; !errors.Is(errA, nodecatalog.ErrCFPoolSourceChanged) {
			t.Fatalf("expected ErrCFPoolSourceChanged, got %v", errA)
		}

		finalPool, _ := st.GetCFPool(ctx)
		if finalPool.SourceURL != urlB || len(finalPool.RemoteAddresses) != 0 || finalPool.LastSuccessAt != nil || finalPool.LastError != pvB.LastError {
			t.Fatalf("late old success polluted failed new source: %+v", finalPool)
		}
	})

	t.Run("clear_source_while_refresh_in_flight_ignores_late_success_and_error", func(t *testing.T) {
		for _, oldFails := range []bool{false, true} {
			st := openCatalogTestStore(t)
			mgr := nodecatalog.New(st, nil)
			mgr.SetMinRefreshInterval(0)

			if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
				ManualAddresses: &[]string{"198.51.100.1"},
				SourceURL:       urlA,
				AutoRefresh:     true,
				IntervalHours:   6,
			}, nil, false); err != nil {
				t.Fatalf("seed: %v", err)
			}

			oldStarted := make(chan struct{})
			releaseOld := make(chan struct{})
			mgr.SetHTTPClient(&http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					close(oldStarted)
					<-releaseOld
					if oldFails {
						return makeHTTPResp(http.StatusInternalServerError, "err", nil), nil
					}
					return makeHTTPResp(http.StatusOK, "203.0.113.11\n", nil), nil
				}),
			})

			oldDone := make(chan error, 1)
			go func() {
				_, err := mgr.RefreshCFPool(ctx, true, nil)
				oldDone <- err
			}()
			<-oldStarted

			if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
				ManualAddresses: &[]string{"198.51.100.1", "198.51.100.3"},
				SourceURL:       "",
				AutoRefresh:     false,
				IntervalHours:   6,
			}, nil, false); err != nil {
				t.Fatalf("clear source: %v", err)
			}

			close(releaseOld)
			<-oldDone

			got, _ := st.GetCFPool(ctx)
			if got.SourceURL != "" || len(got.RemoteAddresses) != 0 || got.LastSuccessAt != nil || got.LastError != "" || len(got.ManualAddresses) != 2 {
				t.Fatalf("cleared source polluted by late response (oldFails=%v): %+v", oldFails, got)
			}
		}
	})
}

func TestConcurrentUpsertNodeNeverLosesOtherInbounds(t *testing.T) {
	ctx := context.Background()
	st := openCatalogTestStore(t)
	mgr := nodecatalog.New(st, nil)
	inbs := sampleInbounds()

	if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		Addresses:     []string{"198.51.100.1", "198.51.100.2"},
		IntervalHours: 6,
	}, inbs, true); err != nil {
		t.Fatalf("seed pool: %v", err)
	}

	reqs := map[int]nodecatalog.UpsertNodeRequest{
		1: {Name: "gRPC-CF", Mode: model.NodeModeCFPool, Host: "grpc.example.com", Port: 443},
		2: {Name: "WS-CF", Mode: model.NodeModeCFPool, Host: "ws.example.com", Port: 443},
		3: {Name: "XHTTP-Domain", Mode: model.NodeModeCFDomain, Host: "xhttp.example.com", Port: 443},
		4: {Name: "REALITY-Direct", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 0},
		5: {Name: "SS-Direct", Mode: model.NodeModeDirect, Host: "203.0.113.11", Port: 0},
	}

	for round := 0; round < 3; round++ {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for id, req := range reqs {
			inID, r := id, req
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if _, _, err := mgr.UpsertNode(ctx, inID, r, inbs); err != nil {
					t.Errorf("round %d UpsertNode(%d): %v", round, inID, err)
				}
			}()
		}
		close(start)
		wg.Wait()

		cat, err := st.GetNodeCatalog(ctx)
		if err != nil {
			t.Fatalf("GetNodeCatalog: %v", err)
		}
		if len(cat.Entries) != len(reqs) {
			t.Fatalf("round %d lost concurrent UpsertNode writes: got %d entries, want %d", round, len(cat.Entries), len(reqs))
		}
		for id, r := range reqs {
			e, ok := cat.Entries[id]
			if !ok || e.Name != r.Name || e.Mode != r.Mode {
				t.Fatalf("round %d entry #%d mismatch: got %+v", round, id, e)
			}
		}
	}
}

func TestRefreshReferencingPlansConcurrentPlanEditsAndProjectionRecovery(t *testing.T) {
	ctx := context.Background()
	inbs := sampleInbounds()

	t.Run("concurrent_plan_edits_during_slow_xui_never_regress_and_unrelated_plans_untouched", func(t *testing.T) {
		st, _ := openCatalogTestStoreWithPath(t)
		mgr := nodecatalog.New(st, nil)

		xuiStarted := make(chan struct{})
		releaseXUI := make(chan struct{})
		var gateActive atomic.Bool
		var signaled atomic.Bool

		xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/panel/api/inbounds/list" {
				if gateActive.Load() && signaled.CompareAndSwap(false, true) {
					close(xuiStarted)
					<-releaseXUI
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbs})
				return
			}
			http.NotFound(w, r)
		}))
		defer xuiTS.Close()

		settings := store.DefaultSiteSettings()
		settings.XUI = model.XUIConfig{
			BaseURL:    xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   "tok",
			APIVersion: model.XUIAPIVersionV3,
		}
		if err := st.SaveSiteSettings(ctx, settings); err != nil {
			t.Fatalf("save settings: %v", err)
		}

		// Seed 3-IP CF pool + nodes #1 (cf_pool), #2 (cf_pool), #4 (direct).
		if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			Addresses:     []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"},
			IntervalHours: 6,
		}, inbs, true); err != nil {
			t.Fatalf("seed pool: %v", err)
		}
		for _, item := range []struct {
			id  int
			req nodecatalog.UpsertNodeRequest
		}{
			{1, nodecatalog.UpsertNodeRequest{Name: "gRPC-CF", Mode: model.NodeModeCFPool, Host: "grpc.example.com", Port: 443}},
			{2, nodecatalog.UpsertNodeRequest{Name: "WS-CF", Mode: model.NodeModeCFPool, Host: "ws.example.com", Port: 443}},
			{4, nodecatalog.UpsertNodeRequest{Name: "REALITY-Direct", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 8443}},
		} {
			if _, _, err := mgr.UpsertNode(ctx, item.id, item.req, inbs); err != nil {
				t.Fatalf("upsert #%d: %v", item.id, err)
			}
		}

		cat, _ := st.GetNodeCatalog(ctx)
		pool, _ := st.GetCFPool(ctx)
		mustExpand := func(ids []int) []model.PlanInboundBinding {
			b, err := nodecatalog.ExpandPlanNodes(ids, cat, pool, inbs, true)
			if err != nil {
				t.Fatalf("expand %v: %v", ids, err)
			}
			return b
		}

		pAdd, _ := st.CreatePlan(ctx, model.Plan{Name: "Plan-AddNode", NodeIDs: []int{1, 2}, InboundBindings: mustExpand([]int{1, 2})})
		pRem, _ := st.CreatePlan(ctx, model.Plan{Name: "Plan-RemoveNode", NodeIDs: []int{1, 2}, InboundBindings: mustExpand([]int{1, 2})})
		pDetach, _ := st.CreatePlan(ctx, model.Plan{Name: "Plan-DetachLegacy", NodeIDs: []int{1}, InboundBindings: mustExpand([]int{1})})
		pDel, _ := st.CreatePlan(ctx, model.Plan{Name: "Plan-DeleteDuringRefresh", NodeIDs: []int{1}, InboundBindings: mustExpand([]int{1})})
		pDirect, _ := st.CreatePlan(ctx, model.Plan{Name: "Plan-UnrelatedDirect", NodeIDs: []int{4}, InboundBindings: mustExpand([]int{4})})
		pStale, _ := st.CreatePlan(ctx, model.Plan{Name: "Plan-StaleCF", NodeIDs: []int{1}, InboundBindings: mustExpand([]int{1})})

		directUpdatedBefore := pDirect.UpdatedAt

		// Update CF pool to 4 IPs in store directly, then run slow RefreshReferencingPlans(ctx, nil).
		pool.ManualAddresses = append(pool.ManualAddresses, "198.51.100.4")
		if err := st.SaveCFPool(ctx, pool); err != nil {
			t.Fatalf("save updated pool: %v", err)
		}

		gateActive.Store(true)
		refreshDone := make(chan error, 1)
		go func() {
			refreshDone <- mgr.RefreshReferencingPlans(ctx, nil)
		}()

		<-xuiStarted

		// While RefreshReferencingPlans is blocked waiting on 3x-ui network:
		// 1) Admin adds node #4 to Plan-AddNode ([1,2] -> [1,2,4]).
		pAdd.NodeIDs = []int{1, 2, 4}
		pAdd.InboundBindings = mustExpand([]int{1, 2, 4}) // expanded with older 3-IP pool (7 rows)
		if _, err := st.UpdatePlan(ctx, pAdd); err != nil {
			t.Fatalf("concurrent update pAdd: %v", err)
		}
		// 2) Admin removes node #2 from Plan-RemoveNode ([1,2] -> [1]).
		pRem.NodeIDs = []int{1}
		pRem.InboundBindings = mustExpand([]int{1})
		if _, err := st.UpdatePlan(ctx, pRem); err != nil {
			t.Fatalf("concurrent update pRem: %v", err)
		}
		// 3) Admin migrates Plan-DetachLegacy OFF catalog (node_ids=[] with custom legacy binding).
		customLegacy := []model.PlanInboundBinding{
			{InboundID: 4, Remark: "Custom-Legacy-Only", PublicHost: "203.0.113.99", PublicPort: 8443},
		}
		pDetach.NodeIDs = []int{}
		pDetach.InboundBindings = customLegacy
		if _, err := st.UpdatePlan(ctx, pDetach); err != nil {
			t.Fatalf("concurrent update pDetach: %v", err)
		}
		// 4) Admin deletes Plan-DeleteDuringRefresh concurrently (must not abort refreshing other plans).
		if err := st.DeletePlan(ctx, pDel.ID); err != nil {
			t.Fatalf("concurrent delete pDel: %v", err)
		}

		close(releaseXUI)
		if err := <-refreshDone; err != nil {
			t.Fatalf("RefreshReferencingPlans: %v", err)
		}

		// Verify concurrent plan node selections did NOT regress, and projected bindings reflect 4-IP pool!
		gotAdd, _ := st.GetPlan(ctx, pAdd.ID)
		if len(gotAdd.NodeIDs) != 3 || gotAdd.NodeIDs[0] != 1 || gotAdd.NodeIDs[1] != 2 || gotAdd.NodeIDs[2] != 4 {
			t.Fatalf("Plan-AddNode node_ids regressed: got %v want [1 2 4]", gotAdd.NodeIDs)
		}
		if len(gotAdd.InboundBindings) != 9 { // 4 + 4 + 1
			t.Fatalf("Plan-AddNode bindings not projected to 9 (4+4+1), got %d", len(gotAdd.InboundBindings))
		}

		gotRem, _ := st.GetPlan(ctx, pRem.ID)
		if len(gotRem.NodeIDs) != 1 || gotRem.NodeIDs[0] != 1 {
			t.Fatalf("Plan-RemoveNode node_ids regressed: got %v want [1]", gotRem.NodeIDs)
		}
		if len(gotRem.InboundBindings) != 4 {
			t.Fatalf("Plan-RemoveNode bindings not projected to 4, got %d", len(gotRem.InboundBindings))
		}

		gotDetach, _ := st.GetPlan(ctx, pDetach.ID)
		if len(gotDetach.NodeIDs) != 0 || len(gotDetach.InboundBindings) != 1 || gotDetach.InboundBindings[0].Remark != "Custom-Legacy-Only" {
			t.Fatalf("Plan-DetachLegacy was reverted back into catalog! got %+v", gotDetach)
		}

		// Unrelated direct plan must NOT be rewritten or have its updated_at bumped!
		gotDirect, _ := st.GetPlan(ctx, pDirect.ID)
		if !gotDirect.UpdatedAt.Equal(directUpdatedBefore) {
			t.Fatalf("unrelated direct plan was needlessly touched: before=%v after=%v", directUpdatedBefore, gotDirect.UpdatedAt)
		}

		gotStale, _ := st.GetPlan(ctx, pStale.ID)
		if len(gotStale.NodeIDs) != 1 || len(gotStale.InboundBindings) != 4 {
			t.Fatalf("Plan-StaleCF expected 4 bindings, got %+v", gotStale)
		}

		// Repeated no-op refresh must NOT touch updated_at on any already-synced plan.
		staleUpdatedAfter := gotStale.UpdatedAt
		addUpdatedAfter := gotAdd.UpdatedAt
		gateActive.Store(false)
		if err := mgr.RefreshReferencingPlans(ctx, inbs); err != nil {
			t.Fatalf("second no-op RefreshReferencingPlans: %v", err)
		}
		if g, _ := st.GetPlan(ctx, pStale.ID); !g.UpdatedAt.Equal(staleUpdatedAfter) {
			t.Fatalf("no-op refresh needlessly bumped Plan-StaleCF updated_at")
		}
		if g, _ := st.GetPlan(ctx, pAdd.ID); !g.UpdatedAt.Equal(addUpdatedAfter) {
			t.Fatalf("no-op refresh needlessly bumped Plan-AddNode updated_at")
		}
	})

	t.Run("projection_write_failure_is_explicit_atomic_and_recoverable", func(t *testing.T) {
		st, dbPath := openCatalogTestStoreWithPath(t)
		mgr := nodecatalog.New(st, nil)

		xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbs})
		}))
		defer xuiTS.Close()

		settings := store.DefaultSiteSettings()
		settings.XUI = model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
		_ = st.SaveSiteSettings(ctx, settings)

		_, _ = mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			Addresses:     []string{"198.51.100.1", "198.51.100.2"},
			IntervalHours: 6,
		}, inbs, true)
		_, _, _ = mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{Name: "gRPC-CF", Mode: model.NodeModeCFPool, Host: "grpc.example.com", Port: 443}, inbs)
		_, _, _ = mgr.UpsertNode(ctx, 4, nodecatalog.UpsertNodeRequest{Name: "REALITY-Direct", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 8443}, inbs)

		cat, _ := st.GetNodeCatalog(ctx)
		pool, _ := st.GetCFPool(ctx)
		bCF, _ := nodecatalog.ExpandPlanNodes([]int{1}, cat, pool, inbs, true)
		bDir, _ := nodecatalog.ExpandPlanNodes([]int{4}, cat, pool, inbs, true)

		pCF1, _ := st.CreatePlan(ctx, model.Plan{Name: "CF-Plan-1", NodeIDs: []int{1}, InboundBindings: bCF})
		pCF2, _ := st.CreatePlan(ctx, model.Plan{Name: "CF-Plan-2", NodeIDs: []int{1}, InboundBindings: bCF})
		pDir, _ := st.CreatePlan(ctx, model.Plan{Name: "Direct-Plan", NodeIDs: []int{4}, InboundBindings: bDir})
		dirUpdatedBefore := pDir.UpdatedAt

		// Inject failure on updating the second CF plan so projection fails mid-way.
		execCatalogSQL(t, dbPath, fmt.Sprintf(`
			CREATE TRIGGER fail_proj_second BEFORE UPDATE ON plans
			WHEN NEW.id = %d
			BEGIN
				SELECT RAISE(ABORT, 'simulated projection write failure');
			END;
		`, pCF2.ID))

		pv, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			Addresses:     []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"},
			IntervalHours: 6,
		}, inbs, true)
		if err != nil {
			t.Fatalf("UpdateCFPool itself should commit pool config: %v", err)
		}
		if !pv.ProjectionPending || pv.ProjectionError == "" {
			t.Fatalf("expected PoolView to explicitly surface pending projection failure, got %+v", pv)
		}
		ps, err := mgr.ProjectionStatus(ctx)
		if err != nil || !ps.Pending || ps.LastError == "" {
			t.Fatalf("expected ProjectionStatus pending with error, got %+v err=%v", ps, err)
		}

		// Atomic rollback: neither pCF1 nor pCF2 should be half-updated!
		g1, _ := st.GetPlan(ctx, pCF1.ID)
		g2, _ := st.GetPlan(ctx, pCF2.ID)
		if len(g1.InboundBindings) != 2 || len(g2.InboundBindings) != 2 {
			t.Fatalf("expected atomic rollback on projection failure, got pCF1=%d pCF2=%d", len(g1.InboundBindings), len(g2.InboundBindings))
		}
		if err := mgr.RefreshReferencingPlans(ctx, inbs); err == nil {
			t.Fatalf("expected explicit error from RefreshReferencingPlans while fault active")
		}

		// Clear fault and recover via scheduled tick (or RefreshReferencingPlans)!
		execCatalogSQL(t, dbPath, `DROP TRIGGER fail_proj_second;`)
		mgr.RunScheduledTick(ctx)

		psAfter, _ := mgr.ProjectionStatus(ctx)
		if psAfter.Pending || psAfter.LastError != "" {
			t.Fatalf("expected projection recovered cleanly, got %+v", psAfter)
		}
		g1, _ = st.GetPlan(ctx, pCF1.ID)
		g2, _ = st.GetPlan(ctx, pCF2.ID)
		gDir, _ := st.GetPlan(ctx, pDir.ID)
		if len(g1.InboundBindings) != 3 || len(g2.InboundBindings) != 3 {
			t.Fatalf("expected both CF plans recovered to 3 bindings, got pCF1=%d pCF2=%d", len(g1.InboundBindings), len(g2.InboundBindings))
		}
		if !gDir.UpdatedAt.Equal(dirUpdatedBefore) {
			t.Fatalf("unrelated direct plan must remain untouched during recovery")
		}
	})
}

func TestBootstrapFromLegacyMidwayFailureAtomicRollbackAndRetry(t *testing.T) {
	ctx := context.Background()
	inbs := sampleInbounds()
	settings := store.DefaultSiteSettings()

	for _, failPoint := range []string{"second_plan", "done_marker"} {
		t.Run("fail_at_"+failPoint, func(t *testing.T) {
			st, dbPath := openCatalogTestStoreWithPath(t)

			cf1 := []model.PlanInboundBinding{
				{InboundID: 1, Remark: "gRPC-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
				{InboundID: 1, Remark: "gRPC-CF-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
			}
			direct4 := model.PlanInboundBinding{
				InboundID: 4, Remark: "REALITY-Direct", PublicHost: "203.0.113.10", PublicPort: 8443, SNI: "www.example.com", Flow: "xtls-rprx-vision",
			}

			p1, err := st.CreatePlan(ctx, model.Plan{Name: "Legacy-1", InboundBindings: cf1})
			if err != nil {
				t.Fatalf("create p1: %v", err)
			}
			p2, err := st.CreatePlan(ctx, model.Plan{Name: "Legacy-2", InboundBindings: append(append([]model.PlanInboundBinding{}, cf1...), direct4)})
			if err != nil {
				t.Fatalf("create p2: %v", err)
			}

			if failPoint == "second_plan" {
				execCatalogSQL(t, dbPath, fmt.Sprintf(`
					CREATE TRIGGER fail_bootstrap_mid BEFORE UPDATE ON plans
					WHEN NEW.id = %d
					BEGIN
						SELECT RAISE(ABORT, 'simulated failure on second plan');
					END;
				`, p2.ID))
			} else {
				execCatalogSQL(t, dbPath, `
					CREATE TRIGGER fail_bootstrap_mid BEFORE INSERT ON settings
					WHEN NEW.key = 'migration.node_catalog_bootstrapped_v1'
					BEGIN
						SELECT RAISE(ABORT, 'simulated failure on done marker');
					END;
				`)
			}

			if _, err := nodecatalog.BootstrapFromLegacy(ctx, st, inbs, settings); err == nil {
				t.Fatalf("expected BootstrapFromLegacy to fail at %s", failPoint)
			}

			// Verify complete rollback: no backup, no pool, no catalog, no done flag, no migrated plan!
			if done, _ := st.IsNodeCatalogBootstrapped(ctx); done {
				t.Fatalf("bootstrapped flag must remain false after failure")
			}
			if _, ok, _ := st.GetLegacyPlansBackup(ctx); ok {
				t.Fatalf("backup snapshot must roll back on failure")
			}
			if pool, _ := st.GetCFPool(ctx); len(pool.EffectiveAddresses()) != 0 {
				t.Fatalf("pool must roll back on failure, got %v", pool.EffectiveAddresses())
			}
			if cat, _ := st.GetNodeCatalog(ctx); len(cat.Entries) != 0 {
				t.Fatalf("catalog must roll back on failure, got %+v", cat.Entries)
			}
			for _, id := range []int64{p1.ID, p2.ID} {
				got, _ := st.GetPlan(ctx, id)
				if len(got.NodeIDs) != 0 {
					t.Fatalf("plan %d must roll back to node_ids=[], got %v", id, got.NodeIDs)
				}
			}

			// Clear failure and retry -> must NOT skip and must migrate BOTH plans completely!
			execCatalogSQL(t, dbPath, `DROP TRIGGER fail_bootstrap_mid;`)
			rep, err := nodecatalog.BootstrapFromLegacy(ctx, st, inbs, settings)
			if err != nil {
				t.Fatalf("retry BootstrapFromLegacy failed: %v", err)
			}
			if !rep.Ran || rep.ExtractedPoolCount != 2 || len(rep.MigratedPlanIDs) != 2 {
				t.Fatalf("unexpected retry migration report: %+v", rep)
			}
			if done, _ := st.IsNodeCatalogBootstrapped(ctx); !done {
				t.Fatalf("expected bootstrapped=true after retry")
			}
			g1, _ := st.GetPlan(ctx, p1.ID)
			g2, _ := st.GetPlan(ctx, p2.ID)
			if len(g1.NodeIDs) != 1 || g1.NodeIDs[0] != 1 || len(g2.NodeIDs) != 2 || g2.NodeIDs[1] != 4 {
				t.Fatalf("unexpected plans after retry: p1=%v p2=%v", g1.NodeIDs, g2.NodeIDs)
			}
		})
	}
}

func TestScheduledCFPoolRefreshTimeAdvance(t *testing.T) {
	ctx := context.Background()
	st := openCatalogTestStore(t)
	mgr := nodecatalog.New(st, nil)
	mgr.SetMinRefreshInterval(30 * time.Second)

	curNow := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	setNow := func(tm time.Time) {
		nowMu.Lock()
		curNow = tm
		nowMu.Unlock()
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		curNow = curNow.Add(d)
		nowMu.Unlock()
	}
	mgr.SetNowFunc(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	})

	var fetchCount atomic.Int32
	var respMode atomic.Int32 // 0=ok v1, 1=ok v2, 2=HTTP 500, 3=ok v3
	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			fetchCount.Add(1)
			switch respMode.Load() {
			case 0:
				return makeHTTPResp(http.StatusOK, "203.0.113.10\n", nil), nil
			case 1:
				return makeHTTPResp(http.StatusOK, "203.0.113.20\n", nil), nil
			case 2:
				return makeHTTPResp(http.StatusInternalServerError, "upstream fail", nil), nil
			default:
				return makeHTTPResp(http.StatusOK, "203.0.113.30\n", nil), nil
			}
		}),
	})

	// 1. Auto-refresh disabled by default -> advancing 24h triggers 0 fetches.
	if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		ManualAddresses: &[]string{"198.51.100.1"},
		SourceURL:       "https://sched.example.com/ips.txt",
		AutoRefresh:     false,
		IntervalHours:   6,
	}, nil, false); err != nil {
		t.Fatalf("seed disabled pool: %v", err)
	}
	advance(24 * time.Hour)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || ran || fetchCount.Load() != 0 {
		t.Fatalf("disabled auto_refresh must not trigger: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}

	// 2. Enable auto_refresh with 6h interval and nil LastSuccessAt -> immediately due!
	if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		ManualAddresses: &[]string{"198.51.100.1"},
		SourceURL:       "https://sched.example.com/ips.txt",
		AutoRefresh:     true,
		IntervalHours:   6,
	}, nil, false); err != nil {
		t.Fatalf("enable auto_refresh: %v", err)
	}
	respMode.Store(0)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || !ran || fetchCount.Load() != 1 {
		t.Fatalf("initial due refresh failed: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}
	p1, _ := st.GetCFPool(ctx)
	if len(p1.RemoteAddresses) != 1 || p1.RemoteAddresses[0] != "203.0.113.10" || p1.LastSuccessAt == nil {
		t.Fatalf("unexpected pool after initial auto refresh: %+v", p1)
	}

	// 3. Not due yet (+5h59m59s) -> must NOT fetch.
	advance(6*time.Hour - time.Second)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || ran || fetchCount.Load() != 1 {
		t.Fatalf("not-due refresh must skip: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}

	// 4. Exactly due (+1s => 6h00m00s) -> triggers fetch #2!
	advance(time.Second)
	respMode.Store(1)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || !ran || fetchCount.Load() != 2 {
		t.Fatalf("due refresh at +6h failed: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}
	p2, _ := st.GetCFPool(ctx)
	if len(p2.RemoteAddresses) != 1 || p2.RemoteAddresses[0] != "203.0.113.20" || p2.LastError != "" {
		t.Fatalf("unexpected pool after 6h refresh: %+v", p2)
	}
	lastGoodTime := *p2.LastSuccessAt

	// 5. Next due (+6h), upstream fails (HTTP 500) -> preserves previous remote address & last_success_at, sets last_error.
	advance(6 * time.Hour)
	respMode.Store(2)
	if ran, err := mgr.RefreshIfDue(ctx); err == nil || !ran || fetchCount.Load() != 3 {
		t.Fatalf("expected due failure attempt #3: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}
	pFail, _ := st.GetCFPool(ctx)
	if len(pFail.RemoteAddresses) != 1 || pFail.RemoteAddresses[0] != "203.0.113.20" ||
		pFail.LastSuccessAt == nil || !pFail.LastSuccessAt.Equal(lastGoodTime) || pFail.LastError == "" {
		t.Fatalf("failed scheduled refresh did not preserve last good state: %+v", pFail)
	}

	// 6. Failure retry backoff (15m): +5m and +14m59s must NOT retry!
	advance(5 * time.Minute)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || ran || fetchCount.Load() != 3 {
		t.Fatalf("expected backoff skip at +5m: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}
	advance(10*time.Minute - time.Second)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || ran || fetchCount.Load() != 3 {
		t.Fatalf("expected backoff skip at +14m59s: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}

	// 7. Backoff elapsed (+1s => +15m): retries and succeeds (fetch #4), clears last_error and advances last_success_at!
	advance(time.Second)
	respMode.Store(3)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || !ran || fetchCount.Load() != 4 {
		t.Fatalf("expected retry success after 15m backoff: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}
	pRec, _ := st.GetCFPool(ctx)
	if len(pRec.RemoteAddresses) != 1 || pRec.RemoteAddresses[0] != "203.0.113.30" || pRec.LastError != "" ||
		pRec.LastSuccessAt == nil || !pRec.LastSuccessAt.After(lastGoodTime) {
		t.Fatalf("unexpected pool after backoff recovery: %+v", pRec)
	}

	// 8. Not due after recovery (+5h59m) -> skips.
	advance(5*time.Hour + 59*time.Minute)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || ran || fetchCount.Load() != 4 {
		t.Fatalf("expected skip before next 6h window: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}

	// 9. Disable auto_refresh while overdue (+12h) -> must NOT trigger.
	if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		ManualAddresses: &[]string{"198.51.100.1"},
		SourceURL:       "https://sched.example.com/ips.txt",
		AutoRefresh:     false,
		IntervalHours:   6,
	}, nil, false); err != nil {
		t.Fatalf("disable auto_refresh: %v", err)
	}
	advance(12 * time.Hour)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || ran || fetchCount.Load() != 4 {
		t.Fatalf("disabled overdue pool must not refresh: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}

	// 10. Re-enable auto_refresh -> already overdue (>6h), triggers immediately (fetch #5)!
	if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		ManualAddresses: &[]string{"198.51.100.1"},
		SourceURL:       "https://sched.example.com/ips.txt",
		AutoRefresh:     true,
		IntervalHours:   6,
	}, nil, false); err != nil {
		t.Fatalf("re-enable auto_refresh: %v", err)
	}
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || !ran || fetchCount.Load() != 5 {
		t.Fatalf("re-enabled overdue pool should refresh immediately: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}

	// 11. Fail once, then switch source URL during backoff -> backoff & last_success_at clear, next tick fetches new URL immediately!
	setNow(curNow.Add(6 * time.Hour))
	respMode.Store(2)
	if ran, err := mgr.RefreshIfDue(ctx); err == nil || !ran || fetchCount.Load() != 6 {
		t.Fatalf("expected failure fetch #6: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}
	if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
		ManualAddresses: &[]string{"198.51.100.1"},
		SourceURL:       "https://sched-v2.example.com/ips.txt",
		AutoRefresh:     true,
		IntervalHours:   6,
	}, nil, false); err != nil {
		t.Fatalf("switch source during backoff: %v", err)
	}
	advance(time.Minute) // still < 15m old backoff, but source changed!
	respMode.Store(3)
	if ran, err := mgr.RefreshIfDue(ctx); err != nil || !ran || fetchCount.Load() != 7 {
		t.Fatalf("new source after switch must not inherit old backoff: ran=%v err=%v fetches=%d", ran, err, fetchCount.Load())
	}
}

func readPersistedPlanBindingsRaw(t *testing.T, dbPath string, planID int64) ([]int, []model.PlanInboundBinding) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA busy_timeout = 5000;"); err != nil {
		t.Fatalf("pragma busy_timeout: %v", err)
	}
	var nodeIDsJSON, bindJSON string
	if err := db.QueryRow(`SELECT node_ids_json, inbound_bindings_json FROM plans WHERE id = ?`, planID).Scan(&nodeIDsJSON, &bindJSON); err != nil {
		t.Fatalf("query raw plan %d: %v", planID, err)
	}
	var nodeIDs []int
	if err := json.Unmarshal([]byte(nodeIDsJSON), &nodeIDs); err != nil {
		t.Fatalf("unmarshal node_ids_json for plan %d: %v", planID, err)
	}
	var bindings []model.PlanInboundBinding
	if err := json.Unmarshal([]byte(bindJSON), &bindings); err != nil {
		t.Fatalf("unmarshal inbound_bindings_json for plan %d: %v", planID, err)
	}
	return nodeIDs, bindings
}

func TestScopedPlanRefreshProjectionConsistency(t *testing.T) {
	ctx := context.Background()

	seedTwoInboundPlans := func(t *testing.T, inbs []xui.Inbound, xuiURL string) (*store.Store, string, *nodecatalog.Manager, model.Plan, model.Plan, model.Plan) {
		t.Helper()
		st, dbPath := openCatalogTestStoreWithPath(t)
		mgr := nodecatalog.New(st, nil)
		if xuiURL != "" {
			settings := store.DefaultSiteSettings()
			settings.XUI = model.XUIConfig{BaseURL: xuiURL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
			if err := st.SaveSiteSettings(ctx, settings); err != nil {
				t.Fatalf("SaveSiteSettings: %v", err)
			}
		}
		if _, _, err := mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{
			Name: "Node-A", Mode: model.NodeModeCFDomain, Host: "a-old.example.com", Port: 443,
		}, inbs); err != nil {
			t.Fatalf("seed node A: %v", err)
		}
		if _, _, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{
			Name: "Node-B", Mode: model.NodeModeCFDomain, Host: "b-old.example.com", Port: 443,
		}, inbs); err != nil {
			t.Fatalf("seed node B: %v", err)
		}
		if _, _, err := mgr.UpsertNode(ctx, 4, nodecatalog.UpsertNodeRequest{
			Name: "Node-Unrelated", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 8443,
		}, inbs); err != nil {
			t.Fatalf("seed node C: %v", err)
		}

		cat, err := st.GetNodeCatalog(ctx)
		if err != nil {
			t.Fatalf("GetNodeCatalog: %v", err)
		}
		pool, err := st.GetCFPool(ctx)
		if err != nil {
			t.Fatalf("GetCFPool: %v", err)
		}
		mustExpand := func(ids []int) []model.PlanInboundBinding {
			b, expErr := nodecatalog.ExpandPlanNodes(ids, cat, pool, inbs, true)
			if expErr != nil {
				t.Fatalf("expand %v: %v", ids, expErr)
			}
			return b
		}
		planA, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-A", NodeIDs: []int{1}, InboundBindings: mustExpand([]int{1})})
		if err != nil {
			t.Fatalf("create Plan-A: %v", err)
		}
		planB, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-B", NodeIDs: []int{2}, InboundBindings: mustExpand([]int{2})})
		if err != nil {
			t.Fatalf("create Plan-B: %v", err)
		}
		planC, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-Unrelated", NodeIDs: []int{4}, InboundBindings: mustExpand([]int{4})})
		if err != nil {
			t.Fatalf("create Plan-Unrelated: %v", err)
		}
		return st, dbPath, mgr, planA, planB, planC
	}

	t.Run("inbound_A_interrupted_before_refresh_inbound_B_refreshes_first", func(t *testing.T) {
		inbs := sampleInbounds()
		xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbs})
		}))
		defer xuiTS.Close()

		st, dbPath, mgr, planA, planB, planC := seedTwoInboundPlans(t, inbs, xuiTS.URL)
		unrelatedUpdatedBefore := planC.UpdatedAt

		// Simulate inbound A edit committed to SQLite, then interrupted before its plan refresh runs.
		if _, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
			e := cat.Entries[1]
			e.Host = "a-new.example.com"
			cat.Entries[1] = e
			return true, nil
		}); err != nil {
			t.Fatalf("commit inbound A edit: %v", err)
		}

		// Inbound B is edited afterwards and refreshes FIRST.
		if _, _, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{
			Name: "Node-B", Mode: model.NodeModeCFDomain, Host: "b-new.example.com", Port: 443,
		}, inbs); err != nil {
			t.Fatalf("UpsertNode B: %v", err)
		}

		// Check persisted DB rows directly (never dynamic API expansion).
		ps, err := mgr.ProjectionStatus(ctx)
		if err != nil {
			t.Fatalf("ProjectionStatus: %v", err)
		}
		_, rawBindA := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
		_, rawBindB := readPersistedPlanBindingsRaw(t, dbPath, planB.ID)
		if len(rawBindB) != 1 || rawBindB[0].PublicHost != "b-new.example.com" {
			t.Fatalf("Plan-B persisted binding mismatch: %+v", rawBindB)
		}
		if !ps.Pending && (len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-new.example.com") {
			t.Fatalf("ProjectionStatus falsely reported synced (Pending=false, status=%+v) while Plan-A still persisted stale host in SQLite: %+v", ps, rawBindA)
		}

		// Even if pending, scheduled tick must converge both plans cleanly.
		mgr.RunScheduledTick(ctx)

		psFinal, err := mgr.ProjectionStatus(ctx)
		if err != nil {
			t.Fatalf("ProjectionStatus final: %v", err)
		}
		if psFinal.Pending || psFinal.LastError != "" {
			t.Fatalf("expected clean synced projection after tick, got %+v", psFinal)
		}
		_, rawBindA = readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
		_, rawBindB = readPersistedPlanBindingsRaw(t, dbPath, planB.ID)
		if len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-new.example.com" {
			t.Fatalf("Plan-A persisted binding still stale after recovery: %+v", rawBindA)
		}
		if len(rawBindB) != 1 || rawBindB[0].PublicHost != "b-new.example.com" {
			t.Fatalf("Plan-B persisted binding mismatch after recovery: %+v", rawBindB)
		}
		gotC, err := st.GetPlan(ctx, planC.ID)
		if err != nil {
			t.Fatalf("GetPlan unrelated: %v", err)
		}
		if !gotC.UpdatedAt.Equal(unrelatedUpdatedBefore) {
			t.Fatalf("unrelated plan updated_at changed: before=%v after=%v", unrelatedUpdatedBefore, gotC.UpdatedAt)
		}
	})

	t.Run("inbound_A_refresh_delayed_inbound_B_refreshes_first_then_A_stale_returns_or_cancels", func(t *testing.T) {
		for _, cancelA := range []bool{false, true} {
			name := "stale_response_returns"
			if cancelA {
				name = "delayed_refresh_never_returns"
			}
			t.Run(name, func(t *testing.T) {
				inbsOld := sampleInbounds()
				inbsOld[1].StreamSettings = `{"network":"ws","security":"none","wsSettings":{"path":"/ws-old","host":"ws.example.com"}}`

				inbsFresh := sampleInbounds()
				inbsFresh[1].StreamSettings = `{"network":"ws","security":"none","wsSettings":{"path":"/ws-fresh","host":"ws.example.com"}}`

				var gateActive atomic.Bool
				aStarted := make(chan struct{}, 1)
				releaseA := make(chan struct{})

				xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if gateActive.CompareAndSwap(true, false) {
						aStarted <- struct{}{}
						select {
						case <-releaseA:
						case <-r.Context().Done():
							return
						}
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbsOld})
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbsFresh})
				}))
				defer xuiTS.Close()

				st, dbPath, mgr, planA, planB, planC := seedTwoInboundPlans(t, inbsOld, xuiTS.URL)
				unrelatedUpdatedBefore := planC.UpdatedAt

				// 1. Commit inbound A edit (a-old -> a-new) and start A's refresh which blocks in-flight with earlier seq.
				if _, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
					e := cat.Entries[1]
					e.Host = "a-new.example.com"
					cat.Entries[1] = e
					return true, nil
				}); err != nil {
					t.Fatalf("commit inbound A edit: %v", err)
				}

				aCtx, aCancel := context.WithCancel(ctx)
				defer aCancel()
				gateActive.Store(true)
				aDone := make(chan error, 1)
				go func() {
					aDone <- mgr.RefreshReferencingPlans(aCtx, nil)
				}()
				<-aStarted

				// 2. While A is delayed:
				//    - Admin concurrently adds node #4 to Plan-A (new node selection must never be overwritten).
				planA.NodeIDs = []int{1, 4}
				planA.InboundBindings = append(planA.InboundBindings, model.PlanInboundBinding{
					InboundID: 4, Remark: "Node-Unrelated", PublicHost: "203.0.113.10", PublicPort: 8443, SNI: "www.example.com",
				})
				if _, err := st.UpdatePlan(ctx, planA); err != nil {
					t.Fatalf("concurrent UpdatePlan Plan-A: %v", err)
				}

				//    - Inbound B is modified afterwards and refreshes FIRST with newer inbounds (inbsFresh).
				if _, _, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{
					Name: "Node-B", Mode: model.NodeModeCFDomain, Host: "b-new.example.com", Port: 443,
				}, inbsFresh); err != nil {
					t.Fatalf("UpsertNode B: %v", err)
				}

				// 3. Either A's old response returns late OR A's refresh hangs/never returns.
				if cancelA {
					// While A is still hung (simulating never returning), verify the store is NOT
					// falsely marked synced with stale Plan-A bindings!
					psHung, err := mgr.ProjectionStatus(ctx)
					if err != nil {
						t.Fatalf("ProjectionStatus while A hung: %v", err)
					}
					_, rawBindAHung := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
					if !psHung.Pending && (len(rawBindAHung) != 2 || rawBindAHung[0].PublicHost != "a-new.example.com") {
						t.Fatalf("while A never returned, ProjectionStatus falsely reported synced (%+v) with stale Plan-A in SQLite: %+v", psHung, rawBindAHung)
					}
					// Clean up goroutine for test shutdown (using aCancel only after asserting hung state).
					aCancel()
					<-aDone
				} else {
					close(releaseA)
					if err := <-aDone; err != nil {
						t.Fatalf("delayed refresh A returned unexpected error: %v", err)
					}
				}

				// 4. Verify directly from SQLite: never falsely synced with stale host, new node selection preserved,
				//    older A response did not regress B's fresh WSPath, unrelated plan timestamp untouched!
				ps, err := mgr.ProjectionStatus(ctx)
				if err != nil {
					t.Fatalf("ProjectionStatus: %v", err)
				}
				if ps.Pending {
					mgr.RunScheduledTick(ctx)
					ps, err = mgr.ProjectionStatus(ctx)
					if err != nil {
						t.Fatalf("ProjectionStatus after tick: %v", err)
					}
				}
				if ps.Pending || ps.LastError != "" {
					t.Fatalf("expected synced projection after settlement/tick, got %+v", ps)
				}

				nodeIDsA, rawBindA := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
				if len(nodeIDsA) != 2 || nodeIDsA[0] != 1 || nodeIDsA[1] != 4 {
					t.Fatalf("Plan-A new node selection overwritten: got %v want [1 4]", nodeIDsA)
				}
				if len(rawBindA) != 2 || rawBindA[0].PublicHost != "a-new.example.com" || rawBindA[1].PublicHost != "203.0.113.10" {
					t.Fatalf("Plan-A persisted bindings wrong (stale host or missing node #4): %+v", rawBindA)
				}

				_, rawBindB := readPersistedPlanBindingsRaw(t, dbPath, planB.ID)
				if len(rawBindB) != 1 || rawBindB[0].PublicHost != "b-new.example.com" || rawBindB[0].WSPath != "/ws-fresh" {
					t.Fatalf("Plan-B persisted binding wrong or regressed by stale A: %+v", rawBindB)
				}

				gotC, err := st.GetPlan(ctx, planC.ID)
				if err != nil {
					t.Fatalf("GetPlan unrelated: %v", err)
				}
				if !gotC.UpdatedAt.Equal(unrelatedUpdatedBefore) {
					t.Fatalf("unrelated plan updated_at changed: before=%v after=%v", unrelatedUpdatedBefore, gotC.UpdatedAt)
				}
			})
		}
	})

	t.Run("unreferenced_inbound_B_fast_path_never_skips_prior_gap", func(t *testing.T) {
		setupUnusedB := func(t *testing.T, xuiFail *atomic.Bool) (*store.Store, string, *nodecatalog.Manager, []xui.Inbound, model.Plan, model.Plan) {
			t.Helper()
			inbs := sampleInbounds()
			xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if xuiFail.Load() {
					http.Error(w, "xui unavailable", http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbs})
			}))
			t.Cleanup(xuiTS.Close)

			st, dbPath := openCatalogTestStoreWithPath(t)
			mgr := nodecatalog.New(st, nil)
			settings := store.DefaultSiteSettings()
			settings.XUI = model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
			if err := st.SaveSiteSettings(ctx, settings); err != nil {
				t.Fatalf("SaveSiteSettings: %v", err)
			}

			// Inbound #1 referenced by Plan-A; Inbound #2 UNREFERENCED; Inbound #4 referenced by unrelated Plan-C.
			if _, _, err := mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{
				Name: "Node-A", Mode: model.NodeModeCFDomain, Host: "a-old.example.com", Port: 443,
			}, inbs); err != nil {
				t.Fatalf("seed node A: %v", err)
			}
			if _, _, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{
				Name: "Node-B-Unused", Mode: model.NodeModeCFDomain, Host: "b-unused.example.com", Port: 443,
			}, inbs); err != nil {
				t.Fatalf("seed node B: %v", err)
			}
			if _, _, err := mgr.UpsertNode(ctx, 4, nodecatalog.UpsertNodeRequest{
				Name: "Node-Unrelated", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 8443,
			}, inbs); err != nil {
				t.Fatalf("seed node C: %v", err)
			}

			cat, _ := st.GetNodeCatalog(ctx)
			pool, _ := st.GetCFPool(ctx)
			bA, _ := nodecatalog.ExpandPlanNodes([]int{1}, cat, pool, inbs, true)
			bC, _ := nodecatalog.ExpandPlanNodes([]int{4}, cat, pool, inbs, true)
			planA, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-A", NodeIDs: []int{1}, InboundBindings: bA})
			if err != nil {
				t.Fatalf("create Plan-A: %v", err)
			}
			planC, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-Unrelated", NodeIDs: []int{4}, InboundBindings: bC})
			if err != nil {
				t.Fatalf("create Plan-Unrelated: %v", err)
			}
			return st, dbPath, mgr, inbs, planA, planC
		}

		t.Run("unconfigure_nil_inbounds_xui_down_stays_pending_and_tick_recovers", func(t *testing.T) {
			var xuiFail atomic.Bool
			st, dbPath, mgr, _, planA, planC := setupUnusedB(t, &xuiFail)
			unrelatedUpdatedBefore := planC.UpdatedAt

			if _, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
				e := cat.Entries[1]
				e.Host = "a-v2.example.com"
				cat.Entries[1] = e
				return true, nil
			}); err != nil {
				t.Fatalf("commit A v2: %v", err)
			}

			xuiFail.Store(true)
			_, pvUnconf, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: model.NodeModeUnconfigured}, nil)
			if err != nil {
				t.Fatalf("unconfigure unreferenced B: %v", err)
			}
			psDown, err := mgr.ProjectionStatus(ctx)
			if err != nil {
				t.Fatalf("ProjectionStatus while xui down: %v", err)
			}
			_, rawBindA := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
			if !psDown.Pending || !pvUnconf.ProjectionPending {
				t.Fatalf("unreferenced B fast path (inbounds==nil) falsely marked projection synced while Plan-A still holds %+v (status=%+v poolView=%+v)", rawBindA, psDown, pvUnconf)
			}

			// Restore 3x-ui and recover via scheduled tick.
			xuiFail.Store(false)
			mgr.RunScheduledTick(ctx)

			psRec, err := mgr.ProjectionStatus(ctx)
			if err != nil {
				t.Fatalf("ProjectionStatus after tick: %v", err)
			}
			if psRec.Pending || psRec.LastError != "" {
				t.Fatalf("expected projection recovered after tick, got %+v", psRec)
			}
			_, rawBindA = readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
			if len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-v2.example.com" {
				t.Fatalf("Plan-A persisted binding not recovered to a-v2.example.com: %+v", rawBindA)
			}
			if gotC, _ := st.GetPlan(ctx, planC.ID); !gotC.UpdatedAt.Equal(unrelatedUpdatedBefore) {
				t.Fatalf("unrelated plan updated_at changed: before=%v after=%v", unrelatedUpdatedBefore, gotC.UpdatedAt)
			}
		})

		t.Run("unconfigure_nil_inbounds_xui_healthy_updates_plan_A", func(t *testing.T) {
			var xuiFail atomic.Bool
			st, dbPath, mgr, _, planA, planC := setupUnusedB(t, &xuiFail)
			unrelatedUpdatedBefore := planC.UpdatedAt

			if _, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
				e := cat.Entries[1]
				e.Host = "a-v2.example.com"
				cat.Entries[1] = e
				return true, nil
			}); err != nil {
				t.Fatalf("commit A v2: %v", err)
			}

			if _, _, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: model.NodeModeUnconfigured}, nil); err != nil {
				t.Fatalf("unconfigure unreferenced B: %v", err)
			}
			ps, _ := mgr.ProjectionStatus(ctx)
			_, rawBindA := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
			if !ps.Pending && (len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-v2.example.com") {
				t.Fatalf("unreferenced B fast path (healthy xui) falsely marked synced while Plan-A still holds %+v (status=%+v)", rawBindA, ps)
			}
			if len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-v2.example.com" {
				t.Fatalf("Plan-A expected a-v2.example.com in SQLite, got %+v", rawBindA)
			}
			if gotC, _ := st.GetPlan(ctx, planC.ID); !gotC.UpdatedAt.Equal(unrelatedUpdatedBefore) {
				t.Fatalf("unrelated plan updated_at changed: before=%v after=%v", unrelatedUpdatedBefore, gotC.UpdatedAt)
			}
		})

		t.Run("upsert_unreferenced_B_with_inbounds_updates_plan_A", func(t *testing.T) {
			var xuiFail atomic.Bool
			st, dbPath, mgr, inbs, planA, planC := setupUnusedB(t, &xuiFail)
			unrelatedUpdatedBefore := planC.UpdatedAt

			if _, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
				e := cat.Entries[1]
				e.Host = "a-v3.example.com"
				cat.Entries[1] = e
				return true, nil
			}); err != nil {
				t.Fatalf("commit A v3: %v", err)
			}
			if _, _, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{
				Name: "Node-B-Unused", Mode: model.NodeModeCFDomain, Host: "b-unused-v2.example.com", Port: 443,
			}, inbs); err != nil {
				t.Fatalf("UpsertNode unreferenced B with inbounds: %v", err)
			}
			ps, _ := mgr.ProjectionStatus(ctx)
			_, rawBindA := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
			if !ps.Pending && (len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-v3.example.com") {
				t.Fatalf("unreferenced B UpsertNode falsely marked synced while Plan-A still persisted %+v (status=%+v)", rawBindA, ps)
			}
			if len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-v3.example.com" {
				t.Fatalf("Plan-A expected a-v3.example.com in SQLite, got %+v", rawBindA)
			}
			if gotC, _ := st.GetPlan(ctx, planC.ID); !gotC.UpdatedAt.Equal(unrelatedUpdatedBefore) {
				t.Fatalf("unrelated plan updated_at changed: before=%v after=%v", unrelatedUpdatedBefore, gotC.UpdatedAt)
			}
		})

		t.Run("unreferenced_cf_pool_fast_path_inbounds_nil_updates_plan_A", func(t *testing.T) {
			var xuiFail atomic.Bool
			st, dbPath, mgr, _, planA, planC := setupUnusedB(t, &xuiFail)
			unrelatedUpdatedBefore := planC.UpdatedAt

			if _, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
				e := cat.Entries[1]
				e.Host = "a-v4.example.com"
				cat.Entries[1] = e
				return true, nil
			}); err != nil {
				t.Fatalf("commit A v4: %v", err)
			}
			if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
				Addresses:     []string{"198.51.100.8"},
				IntervalHours: 6,
			}, nil, false); err != nil {
				t.Fatalf("UpdateCFPool with no cf_pool plans: %v", err)
			}
			ps, _ := mgr.ProjectionStatus(ctx)
			_, rawBindA := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
			if !ps.Pending && (len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-v4.example.com") {
				t.Fatalf("unreferenced CF pool fast path falsely marked synced while Plan-A still persisted %+v (status=%+v)", rawBindA, ps)
			}
			if len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-v4.example.com" {
				t.Fatalf("Plan-A expected a-v4.example.com in SQLite after CF pool refresh, got %+v", rawBindA)
			}
			if gotC, _ := st.GetPlan(ctx, planC.ID); !gotC.UpdatedAt.Equal(unrelatedUpdatedBefore) {
				t.Fatalf("unrelated plan updated_at changed: before=%v after=%v", unrelatedUpdatedBefore, gotC.UpdatedAt)
			}
		})

		t.Run("clean_unreferenced_fast_path_skips_xui_call_when_no_prior_gap", func(t *testing.T) {
			inbs := sampleInbounds()
			var xuiCalls atomic.Int32
			xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				xuiCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbs})
			}))
			defer xuiTS.Close()

			st, _ := openCatalogTestStoreWithPath(t)
			mgr := nodecatalog.New(st, nil)
			settings := store.DefaultSiteSettings()
			settings.XUI = model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
			if err := st.SaveSiteSettings(ctx, settings); err != nil {
				t.Fatalf("SaveSiteSettings: %v", err)
			}

			_, _, _ = mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{Name: "Node-A", Mode: model.NodeModeCFDomain, Host: "a-old.example.com", Port: 443}, inbs)
			_, _, _ = mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Name: "Node-B-Unused", Mode: model.NodeModeCFDomain, Host: "b-unused.example.com", Port: 443}, inbs)
			cat, _ := st.GetNodeCatalog(ctx)
			pool, _ := st.GetCFPool(ctx)
			bA, _ := nodecatalog.ExpandPlanNodes([]int{1}, cat, pool, inbs, true)
			planA, _ := st.CreatePlan(ctx, model.Plan{Name: "Plan-A", NodeIDs: []int{1}, InboundBindings: bA})
			aUpdatedBefore := planA.UpdatedAt

			// No prior gap exists -> unconfiguring unreferenced B with nil inbounds and updating unused CF pool
			// must stay on the fast path with 0 upstream 3x-ui requests and untouched Plan-A timestamp.
			if _, _, err := mgr.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: model.NodeModeUnconfigured}, nil); err != nil {
				t.Fatalf("unconfigure unreferenced B: %v", err)
			}
			if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{Addresses: []string{"198.51.100.9"}, IntervalHours: 6}, nil, false); err != nil {
				t.Fatalf("update unused CF pool: %v", err)
			}
			if gotCalls := xuiCalls.Load(); gotCalls != 0 {
				t.Fatalf("expected clean unreferenced fast path to make 0 3x-ui calls, got %d", gotCalls)
			}
			if ps, err := mgr.ProjectionStatus(ctx); err != nil || ps.Pending {
				t.Fatalf("expected synced projection after clean fast path, got %+v err=%v", ps, err)
			}
			if gotA, _ := st.GetPlan(ctx, planA.ID); !gotA.UpdatedAt.Equal(aUpdatedBefore) {
				t.Fatalf("Plan-A updated_at must stay untouched on clean unreferenced fast path")
			}
		})
	})

	t.Run("expand_plan_nodes_error_must_not_silently_mark_projection_complete", func(t *testing.T) {
		inbs := sampleInbounds()
		xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbs})
		}))
		defer xuiTS.Close()

		st, dbPath, mgr, planA, _, planC := seedTwoInboundPlans(t, inbs, xuiTS.URL)
		unrelatedUpdatedBefore := planC.UpdatedAt

		// Seed a plan with invalid node_ids containing 0 so ExpandPlanNodes(..., false) returns an error.
		badPlan, err := st.CreatePlan(ctx, model.Plan{
			Name:    "Plan-InvalidNodeID",
			NodeIDs: []int{1, 0},
			InboundBindings: []model.PlanInboundBinding{
				{InboundID: 1, Remark: "Node-A", PublicHost: "a-old.example.com", PublicPort: 443, SNI: "a-old.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
			},
		})
		if err != nil {
			t.Fatalf("create invalid plan: %v", err)
		}

		_, pv, err := mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{
			Name: "Node-A", Mode: model.NodeModeCFDomain, Host: "a-new.example.com", Port: 443,
		}, inbs)
		if err != nil {
			t.Fatalf("UpsertNode A: %v", err)
		}

		ps, err := mgr.ProjectionStatus(ctx)
		if err != nil {
			t.Fatalf("ProjectionStatus: %v", err)
		}
		if !ps.Pending || ps.LastError == "" || !pv.ProjectionPending || pv.ProjectionError == "" {
			t.Fatalf("ExpandPlanNodes error was silently marked globally synced! status=%+v poolView=%+v", ps, pv)
		}
		if ps.AppliedCatalogVersion >= ps.TargetCatalogVersion {
			t.Fatalf("AppliedCatalogVersion must not advance on ExpandPlanNodes error: status=%+v", ps)
		}
		if err := mgr.RefreshReferencingPlans(ctx, inbs); err == nil {
			t.Fatalf("RefreshReferencingPlans must return error while invalid plan node_ids exists")
		}

		// Repair invalid node_ids and verify scheduled tick recovers cleanly.
		badPlan.NodeIDs = []int{1}
		if _, err := st.UpdatePlan(ctx, badPlan); err != nil {
			t.Fatalf("repair badPlan: %v", err)
		}
		mgr.RunScheduledTick(ctx)

		psAfter, err := mgr.ProjectionStatus(ctx)
		if err != nil {
			t.Fatalf("ProjectionStatus after repair: %v", err)
		}
		if psAfter.Pending || psAfter.LastError != "" {
			t.Fatalf("expected projection recovered after repairing invalid plan, got %+v", psAfter)
		}
		_, rawBindA := readPersistedPlanBindingsRaw(t, dbPath, planA.ID)
		_, rawBindBad := readPersistedPlanBindingsRaw(t, dbPath, badPlan.ID)
		if len(rawBindA) != 1 || rawBindA[0].PublicHost != "a-new.example.com" {
			t.Fatalf("Plan-A not recovered after repair: %+v", rawBindA)
		}
		if len(rawBindBad) != 1 || rawBindBad[0].PublicHost != "a-new.example.com" {
			t.Fatalf("repaired plan not updated to a-new.example.com: %+v", rawBindBad)
		}
		gotC, err := st.GetPlan(ctx, planC.ID)
		if err != nil {
			t.Fatalf("GetPlan unrelated: %v", err)
		}
		if !gotC.UpdatedAt.Equal(unrelatedUpdatedBefore) {
			t.Fatalf("unrelated plan updated_at changed: before=%v after=%v", unrelatedUpdatedBefore, gotC.UpdatedAt)
		}
	})
}
