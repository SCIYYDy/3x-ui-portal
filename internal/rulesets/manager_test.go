package rulesets_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "rulesets.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func makeResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestRulesetsSyncSuccessFailurePreservesCacheAndUploadOverride(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	dir := filepath.Join(t.TempDir(), "rulesets")
	mgr := rulesets.New(st, dir, nil)

	// Point all 5 rulesets to RFC example.com URLs backed by mock RoundTripper.
	settings, err := st.GetSiteSettings(ctx)
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	for i := range settings.ClashRulesets {
		settings.ClashRulesets[i].UpstreamURL = "https://rules.example.com/" + settings.ClashRulesets[i].Name + ".txt"
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	var mode atomic.Int32 // 0 = valid, 1 = HTML 404, 2 = HTTP 500, 3 = oversized
	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch mode.Load() {
			case 1:
				return makeResponse(http.StatusOK, "<!DOCTYPE html><html><head><title>CF Challenge</title></head><body>Blocked</body></html>"), nil
			case 2:
				return makeResponse(http.StatusInternalServerError, "server error"), nil
			case 3:
				// > 16 MiB
				big := strings.Repeat("  - '+.example.com'\n", 950000)
				return makeResponse(http.StatusOK, "payload:\n"+big), nil
			}
			switch r.URL.Path {
			case "/private.txt":
				return makeResponse(http.StatusOK, "payload:\n  - '+.lan'\n  - '+.local'\n"), nil
			case "/direct.txt":
				return makeResponse(http.StatusOK, "payload:\n  - '+.cn'\n  - '+.example.cn'\n  - 'baidu.com'\n"), nil
			case "/proxy.txt":
				return makeResponse(http.StatusOK, "payload:\n  - '+.example.org'\n  - '+.example.net'\n"), nil
			case "/cncidr.txt":
				return makeResponse(http.StatusOK, "payload:\n  - '198.51.100.0/24'\n  - '203.0.113.0/24'\n"), nil
			case "/lancidr.txt":
				return makeResponse(http.StatusOK, "payload:\n  - '10.0.0.0/8'\n  - '192.168.0.0/16'\n"), nil
			default:
				return makeResponse(http.StatusNotFound, "not found"), nil
			}
		}),
	})

	// 1. Initial full sync succeeds for all 5 rulesets.
	summary, err := mgr.SyncAll(ctx, false)
	if err != nil {
		t.Fatalf("SyncAll: %v", err)
	}
	if len(summary.Synced) != 5 || len(summary.Failed) != 0 {
		t.Fatalf("expected 5 synced and 0 failed, got %+v", summary)
	}
	list, allReady, err := mgr.ListStatus(ctx, "https://portal.example.com")
	if err != nil || !allReady || len(list) != 5 {
		t.Fatalf("expected allReady=true len=5, got allReady=%v len=%d err=%v", allReady, len(list), err)
	}
	directBefore, err := mgr.ReadFile("direct")
	if err != nil || !strings.Contains(string(directBefore.Content), "baidu.com") {
		t.Fatalf("ReadFile(direct) unexpected: err=%v content=%q", err, string(directBefore.Content))
	}

	// 2. HTML error page returned by upstream -> sync fails, old cache MUST remain intact!
	mode.Store(1)
	stHTML, syncErr := mgr.SyncOne(ctx, "direct")
	if syncErr == nil || !errors.Is(syncErr, rulesets.ErrInvalidContent) {
		t.Fatalf("expected ErrInvalidContent on HTML response, got %v", syncErr)
	}
	if stHTML.LastError == "" || !stHTML.Ready || stHTML.RuleCount != 3 {
		t.Fatalf("expected preserved cache metadata with last_error, got %+v", stHTML)
	}
	directAfterHTML, err := mgr.ReadFile("direct")
	if err != nil || !bytes.Equal(directAfterHTML.Content, directBefore.Content) {
		t.Fatalf("cached direct.txt was altered on HTML failure")
	}

	// 3. HTTP 500 error -> old cache preserved.
	mode.Store(2)
	if _, err := mgr.SyncOne(ctx, "direct"); err == nil {
		t.Fatalf("expected error on HTTP 500")
	}
	directAfter500, _ := mgr.ReadFile("direct")
	if !bytes.Equal(directAfter500.Content, directBefore.Content) {
		t.Fatalf("cached direct.txt was altered on HTTP 500")
	}

	// 4. Oversized (> 16 MiB) response -> rejected, old cache preserved.
	mode.Store(3)
	if _, err := mgr.SyncOne(ctx, "direct"); !errors.Is(err, rulesets.ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
	directAfterBig, _ := mgr.ReadFile("direct")
	if !bytes.Equal(directAfterBig.Content, directBefore.Content) {
		t.Fatalf("cached direct.txt was altered on oversized response")
	}

	// 5. Upload override (plain newline format auto-normalized to Clash YAML payload).
	mode.Store(0)
	uploaded, err := mgr.Upload(ctx, "direct", []byte("# custom direct\n+.custom.example.com\n+.internal.example.org\n"))
	if err != nil {
		t.Fatalf("Upload(direct): %v", err)
	}
	if uploaded.Source != model.ClashRulesetSourceUploaded || uploaded.RuleCount != 2 || uploaded.LastError != "" {
		t.Fatalf("unexpected uploaded status: %+v", uploaded)
	}
	fileAfterUpload, err := mgr.ReadFile("direct")
	if err != nil || !strings.HasPrefix(string(fileAfterUpload.Content), "payload:\n") || !strings.Contains(string(fileAfterUpload.Content), "+.custom.example.com") {
		t.Fatalf("expected normalized YAML payload after upload, got: %q", string(fileAfterUpload.Content))
	}

	// 6. SyncAll MUST skip uploaded rulesets so manual overrides are never clobbered.
	sumAfterUpload, err := mgr.SyncAll(ctx, false)
	if err != nil {
		t.Fatalf("SyncAll after upload: %v", err)
	}
	if len(sumAfterUpload.Skipped) != 1 || sumAfterUpload.Skipped[0] != "direct" {
		t.Fatalf("expected direct to be skipped in SyncAll, got %+v", sumAfterUpload)
	}
	fileStillUploaded, _ := mgr.ReadFile("direct")
	if !bytes.Equal(fileStillUploaded.Content, fileAfterUpload.Content) {
		t.Fatalf("uploaded direct.txt was overwritten by SyncAll")
	}

	// 7. RestoreURLSync switches source back to "url" and pulls fresh upstream content.
	restored, err := mgr.RestoreURLSync(ctx, "direct", true)
	if err != nil {
		t.Fatalf("RestoreURLSync: %v", err)
	}
	if restored.Source != model.ClashRulesetSourceURL || restored.RuleCount != 3 {
		t.Fatalf("expected restored url source with 3 rules, got %+v", restored)
	}
	fileRestored, _ := mgr.ReadFile("direct")
	if !strings.Contains(string(fileRestored.Content), "baidu.com") {
		t.Fatalf("expected upstream direct.txt content after restore, got: %q", string(fileRestored.Content))
	}

	// 8. Path traversal & invalid names rejected.
	for _, bad := range []string{"../etc/passwd", "direct.txt", "unknown", ""} {
		if _, err := mgr.ReadFile(bad); !errors.Is(err, rulesets.ErrInvalidRuleset) {
			t.Fatalf("ReadFile(%q) expected ErrInvalidRuleset, got %v", bad, err)
		}
		if _, err := mgr.Upload(ctx, bad, []byte("payload:\n  - 'a.com'\n")); !errors.Is(err, rulesets.ErrInvalidRuleset) {
			t.Fatalf("Upload(%q) expected ErrInvalidRuleset, got %v", bad, err)
		}
	}

	// 9. Reloading manager from disk preserves cached files and metadata.
	mgr2 := rulesets.New(st, dir, nil)
	list2, allReady2, err := mgr2.ListStatus(ctx, "https://portal.example.com")
	if err != nil || !allReady2 || len(list2) != 5 {
		t.Fatalf("expected reloaded manager to see all 5 cached rulesets, got ready=%v len=%d err=%v", allReady2, len(list2), err)
	}
}

func TestRulesetsSSRFProtectionAndRedirectBlocking(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	mgr := rulesets.New(st, filepath.Join(t.TempDir(), "rulesets"), nil)

	// Start a real local loopback server to verify default SafeHTTPClient never reaches 127.0.0.1.
	var loopbackHits atomic.Int32
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loopbackHits.Add(1)
		_, _ = w.Write([]byte("payload:\n  - '+.example.com'\n"))
	}))
	defer localSrv.Close()

	blockedURLs := []string{
		localSrv.URL + "/private.txt",
		"http://127.0.0.1:8080/private.txt",
		"http://localhost/private.txt",
		"http://[::1]/private.txt",
		"http://10.0.0.1/private.txt",
		"http://172.16.0.1/private.txt",
		"http://192.168.1.1/private.txt",
		"http://169.254.169.254/latest/meta-data",
		"http://100.64.0.1/private.txt",
		"http://0.0.0.0/private.txt",
		"file:///etc/passwd",
		"ftp://rules.example.com/private.txt",
	}

	for _, u := range blockedURLs {
		if err := rulesets.ValidateUpstreamURLSyntax(u); !errors.Is(err, rulesets.ErrSSRFBlocked) {
			t.Errorf("ValidateUpstreamURLSyntax(%q) = %v, want ErrSSRFBlocked", u, err)
		}
	}

	// Verify SyncOne with default safe client blocks localSrv.URL and never connects.
	settings, _ := st.GetSiteSettings(ctx)
	settings.ClashRulesets[0].UpstreamURL = localSrv.URL + "/private.txt"
	_ = st.SaveSiteSettings(ctx, settings)
	if _, err := mgr.SyncOne(ctx, "private"); !errors.Is(err, rulesets.ErrSSRFBlocked) {
		t.Fatalf("SyncOne against loopback expected ErrSSRFBlocked, got %v", err)
	}
	if loopbackHits.Load() != 0 {
		t.Fatalf("SSRF guard leaked %d requests to loopback server", loopbackHits.Load())
	}

	// Verify CheckRedirect blocks redirect from public URL -> loopback 127.0.0.1.
	safeCli := rulesets.NewSafeHTTPClient(5 * time.Second)
	redirectCli := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: safeCli.CheckRedirect,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "rules.example.com" {
				resp := makeResponse(http.StatusFound, "")
				resp.Header.Set("Location", localSrv.URL+"/secret.txt")
				return resp, nil
			}
			loopbackHits.Add(1)
			return makeResponse(http.StatusOK, "secret"), nil
		}),
	}
	_, err := redirectCli.Get("https://rules.example.com/redirect")
	if err == nil || !errors.Is(err, rulesets.ErrSSRFBlocked) {
		t.Fatalf("expected CheckRedirect to block redirect to loopback with ErrSSRFBlocked, got %v", err)
	}
	if loopbackHits.Load() != 0 {
		t.Fatalf("redirect SSRF guard leaked request to loopback")
	}
}

func TestRulesetsConcurrentSingleflightSync(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	mgr := rulesets.New(st, filepath.Join(t.TempDir(), "rulesets"), nil)

	settings, _ := st.GetSiteSettings(ctx)
	settings.ClashRulesets[0].UpstreamURL = "https://rules.example.com/private.txt"
	_ = st.SaveSiteSettings(ctx, settings)

	var fetches atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			fetches.Add(1)
			once.Do(func() { close(started) })
			<-release
			return makeResponse(http.StatusOK, "payload:\n  - '+.lan'\n"), nil
		}),
	})

	const workers = 6
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			_, errs[idx] = mgr.SyncOne(ctx, "private")
		}()
	}

	<-started
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d failed: %v", i, err)
		}
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("expected singleflight to coalesce %d concurrent SyncOne calls into 1 fetch, got %d", workers, got)
	}
}

func TestCustomRulesetClassicalBehaviorOrderDisableAndDeleteCache(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	dir := filepath.Join(t.TempDir(), "rulesets")
	mgr := rulesets.New(st, dir, nil)

	settings, err := st.GetSiteSettings(ctx)
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	settings.ClashRulesets = []model.ClashRulesetConfig{
		{
			Name:        "custom_classical",
			Behavior:    "classical",
			Target:      "REJECT",
			UpstreamURL: "https://rules.example.com/custom_classical.txt",
			Source:      model.ClashRulesetSourceURL,
			Enabled:     true,
		},
		{
			Name:        "ai_domains",
			Behavior:    "domain",
			Target:      model.ClashSelectGroupName,
			Source:      model.ClashRulesetSourceUploaded,
			Enabled:     true,
		},
		{
			Name:        "disabled_direct",
			Behavior:    "domain",
			Target:      "DIRECT",
			UpstreamURL: "https://rules.example.com/disabled_direct.txt",
			Source:      model.ClashRulesetSourceURL,
			Enabled:     false,
		},
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	mgr.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/custom_classical.txt":
				return makeResponse(http.StatusOK, "payload:\n  - DOMAIN-SUFFIX,ads.example.com\n  - IP-CIDR,198.51.100.0/24,no-resolve\n"), nil
			case "/disabled_direct.txt":
				return makeResponse(http.StatusOK, "payload:\n  - '+.example.cn'\n"), nil
			default:
				return makeResponse(http.StatusNotFound, "not found"), nil
			}
		}),
	})

	// SyncAll should sync custom_classical and skip ai_domains (uploaded) & disabled_direct (disabled)
	sum, err := mgr.SyncAll(ctx, false)
	if err != nil {
		t.Fatalf("SyncAll: %v", err)
	}
	if len(sum.Synced) != 1 || sum.Synced[0] != "custom_classical" {
		t.Fatalf("expected only custom_classical synced, got %+v", sum)
	}
	if len(sum.Skipped) != 2 {
		t.Fatalf("expected 2 skipped (uploaded + disabled), got %+v", sum)
	}

	// Upload ai_domains
	upSt, err := mgr.Upload(ctx, "ai_domains", []byte("+.ai.example.org\n+.ml.example.net\n"))
	if err != nil {
		t.Fatalf("Upload(ai_domains): %v", err)
	}
	if upSt.RuleCount != 2 || !upSt.Ready {
		t.Fatalf("unexpected uploaded status: %+v", upSt)
	}

	// Even if disabled_direct is manually synced, ReadyProviders must exclude it and preserve exact order!
	if _, err := mgr.SyncOne(ctx, "disabled_direct"); err != nil {
		t.Fatalf("SyncOne(disabled_direct): %v", err)
	}
	providers := mgr.ReadyProviders(ctx, "https://portal.example.com")
	if len(providers) != 2 {
		t.Fatalf("expected 2 enabled ready providers, got %+v", providers)
	}
	if providers[0].Name != "custom_classical" || providers[0].Behavior != "classical" || providers[0].Target != "REJECT" {
		t.Fatalf("unexpected provider[0]: %+v", providers[0])
	}
	if providers[1].Name != "ai_domains" || providers[1].Behavior != "domain" || providers[1].Target != model.ClashSelectGroupName {
		t.Fatalf("unexpected provider[1]: %+v", providers[1])
	}

	// DeleteCache removes file from disk
	if err := mgr.DeleteCache("custom_classical"); err != nil {
		t.Fatalf("DeleteCache: %v", err)
	}
	if _, err := mgr.ReadFile("custom_classical"); !errors.Is(err, rulesets.ErrNotReady) {
		t.Fatalf("expected ErrNotReady after DeleteCache, got %v", err)
	}

	// PruneOrphanCaches cleans removed ruleset caches
	mgr.PruneOrphanCaches([]model.ClashRulesetConfig{settings.ClashRulesets[1]}) // keep only ai_domains
	if _, err := mgr.ReadFile("ai_domains"); err != nil {
		t.Fatalf("expected ai_domains preserved after prune, got %v", err)
	}
	if _, err := mgr.ReadFile("disabled_direct"); !errors.Is(err, rulesets.ErrNotReady) {
		t.Fatalf("expected disabled_direct cache removed by PruneOrphanCaches, got %v", err)
	}
}
