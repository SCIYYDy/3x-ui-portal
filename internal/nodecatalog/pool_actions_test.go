package nodecatalog_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestCFPoolV2SourceLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openCatalogTestStore(t)
	m := nodecatalog.New(st, nil)
	m.SetMinRefreshInterval(0)
	var calls atomic.Int32
	body := "A.example.org\na.example.org\nb.example.org"
	m.SetHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return makeHTTPResp(200, body, nil), nil
	})})
	source := "https://feed.example.org/list"
	now := time.Now()
	m.SetNowFunc(func() time.Time { return now })
	preview := func(a nodecatalog.PoolAction) (nodecatalog.PoolReview, error) {
		t.Helper()
		p, err := st.GetCFPool(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a.Revision = &p.Revision
		return m.PreviewPool(ctx, a, nil, false)
	}
	commit := func(a nodecatalog.PoolAction) nodecatalog.PoolReview {
		t.Helper()
		v, err := preview(a)
		if err != nil {
			t.Fatal(err)
		}
		out, err := m.ApplyPool(ctx, v.PreviewID, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	v, err := preview(nodecatalog.PoolAction{Action: "refresh", SourceURL: &source})
	if err != nil || len(v.Diff.Duplicates) != 1 || len(v.Diff.Added) != 2 {
		t.Fatalf("preview=%+v err=%v", v, err)
	}
	if pool, _ := st.GetCFPool(ctx); pool.Revision != 0 || pool.SourceURL != "" {
		t.Fatal("preview changed DB")
	}
	body = "changed.example.org"
	applied, err := m.ApplyPool(ctx, v.PreviewID, nil, false)
	if err != nil || calls.Load() != 1 || !slices.Equal(applied.Pool.Addresses, []string{"a.example.org", "b.example.org"}) {
		t.Fatalf("frozen response=%+v calls=%d err=%v", applied, calls.Load(), err)
	}
	if _, err = m.ApplyPool(ctx, v.PreviewID, nil, false); !errors.Is(err, nodecatalog.ErrPoolPreviewStale) {
		t.Fatalf("replay: %v", err)
	}
	commit(nodecatalog.PoolAction{Action: "add", AddressesText: "anchor.example.org\nanchor.example.org\na.example.org"})
	enabled := false
	commit(nodecatalog.PoolAction{Action: "toggle", Address: "a.example.org", Enabled: &enabled})
	commit(nodecatalog.PoolAction{Action: "delete", Address: "b.example.org"})
	if _, err = preview(nodecatalog.PoolAction{Action: "add", AddressesText: "b.example.org"}); err == nil {
		t.Fatal("add revived tombstone")
	}
	auto := true
	commit(nodecatalog.PoolAction{Action: "source", AutoRefresh: &auto})
	now = now.Add(7 * time.Hour)
	body = "b.example.org\nnew.example.org\na.example.org"
	if ran, err := m.RefreshIfDue(ctx); !ran || err != nil {
		t.Fatalf("scheduled: ran=%v err=%v", ran, err)
	}
	p, _ := st.GetCFPool(ctx)
	if !slices.Equal(p.EffectiveAddresses(), []string{"anchor.example.org", "new.example.org"}) {
		t.Fatalf("rotation=%v", p.EffectiveAddresses())
	}
	restored := commit(nodecatalog.PoolAction{Action: "restore", Address: "b.example.org"})
	if !slices.Contains(restored.Pool.ManualAddresses, "b.example.org") || !slices.Contains(restored.Pool.Addresses, "b.example.org") {
		t.Fatalf("restore=%+v", restored)
	}
	revision := restored.Pool.Revision
	other := "https://other.example.org/list"
	for _, bad := range []string{"", "#empty", "<html>failed</html>", "ok.example.org\n127.0.0.1\ninvalid"} {
		body = bad
		v, err = preview(nodecatalog.PoolAction{Action: "refresh", SourceURL: &other})
		if !errors.Is(err, nodecatalog.ErrPoolFetch) || v.PreviewID != "" || len(v.Diff.Invalid) == 0 {
			t.Fatalf("unexpected invalid preview: %+v %v", v, err)
		}
		p, _ = st.GetCFPool(ctx)
		if p.Revision != revision || p.SourceURL != source || !slices.Equal(restored.Pool.Addresses, p.EffectiveAddresses()) {
			t.Fatal("invalid import changed pool")
		}
	}
	t.Logf("source fetches=%d active=%v deleted-restored=b.example.org disabled=a.example.org revision=%d", calls.Load(), p.EffectiveAddresses(), p.Revision)
}

func TestCFPoolV2InheritanceAndDistribution(t *testing.T) {
	st := openCatalogTestStore(t)
	ctx := context.Background()
	m := nodecatalog.New(st, nil)
	in := sampleInbounds()
	for _, mode := range []string{model.NodeModeCFPool, model.NodeModeCFDomain} {
		if _, _, err := m.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: mode}, in); err == nil {
			t.Fatalf("empty inherited domain allowed for %s", mode)
		}
	}
	// V1 JSON genuinely lacks all v2 fields and remains readable before the first v2 write.
	if err := st.SetRawSetting(ctx, "cf_pool_v1", `{"version":4,"manual_addresses":["a.example.org"],"remote_addresses":[],"interval_hours":6}`); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRawSetting(ctx, "node_catalog_v1", `{"version":1,"entries":{"2":{"inbound_id":2,"name":"legacy","mode":"cf_domain","host":"old.example.org","port":443}}}`); err != nil {
		t.Fatal(err)
	}
	var rev int64
	v, err := m.PreviewPool(ctx, nodecatalog.PoolAction{Revision: &rev, Action: "default_domain", DefaultCFDomain: "edge.example.org"}, in, true)
	if err != nil || v.AffectedInbounds != 0 {
		t.Fatalf("preview=%+v %v", v, err)
	}
	if _, err = m.ApplyPool(ctx, v.PreviewID, in, true); err != nil {
		t.Fatal(err)
	}
	snap, err := m.BuildCurrentSnapshot(ctx, in, true)
	if err != nil || snap.Nodes[1].InheritCFDomain || snap.Nodes[1].EffectiveCFDomain != "old.example.org" {
		t.Fatalf("v1 view=%+v %v", snap.Nodes[1], err)
	}
	if _, _, err := m.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: "cf_domain"}, in); err == nil {
		t.Fatal("v1 client accidentally cleared a saved domain")
	}
	explicit := false
	renamed, _, err := m.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: "cf_domain", Host: "old.example.org", Name: "renamed", InheritCFDomain: &explicit}, in)
	if err != nil || !renamed.Ready || renamed.Bindings[0].WSHost != snap.Nodes[1].Bindings[0].WSHost {
		t.Fatalf("v1 rename changed origin routing: before=%v after=%v err=%v", snap.Nodes[1].Bindings, renamed.Bindings, err)
	}
	if v, _, err := m.UpsertNode(ctx, 3, nodecatalog.UpsertNodeRequest{Mode: "cf_domain"}, in); err != nil || !v.InheritCFDomain {
		t.Fatalf("new CF entry failed to inherit: %+v %v", v, err)
	}
	inherit := true
	for _, mode := range []string{model.NodeModeCFPool, model.NodeModeCFDomain} {
		v, _, err := m.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: mode, InheritCFDomain: &inherit}, in)
		if err != nil || !v.InheritCFDomain || v.Host != "" || v.EffectiveCFDomain != "edge.example.org" || v.Bindings[0].SNI != "edge.example.org" || v.Bindings[0].WSHost != "edge.example.org" {
			t.Fatalf("inherit %s: %+v err=%v", mode, v, err)
		}
		override := false
		v, _, err = m.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: mode, InheritCFDomain: &override, Host: "different.example.org"}, in)
		if err != nil || v.InheritCFDomain || v.EffectiveCFDomain != "different.example.org" || v.Bindings[0].WSHost != "different.example.org" {
			t.Fatalf("override %s: %+v err=%v", mode, v, err)
		}
		if _, _, err = m.UpsertNode(ctx, 2, nodecatalog.UpsertNodeRequest{Mode: mode, InheritCFDomain: &override}, in); err == nil {
			t.Fatal("empty override accepted")
		}
	}
	for _, tc := range []struct{ protocol, stream, want string }{
		{"vless", `{"network":"ws","security":"none"}`, "cf"},
		{"vmess", `{"network":"grpc","security":"tls"}`, "cf"},
		{"trojan", `{"network":"xhttp","security":"tls"}`, "cf"},
		{"vless", `{"network":"raw","security":"reality"}`, "unsupported"},
		{"shadowsocks", `{"network":"tcp","security":"none"}`, "unsupported"},
		{"shadowsocks", `{"network":"ws","security":"tls"}`, "unsupported"},
		{"vmess", `{"network":"tcp","security":"reality"}`, "unsupported"},
		{"vless", `{"network":"ws","security":"reality"}`, "unsupported"},
		{"vless", `{"network":"grpc","security":"tls","tlsSettings":{"alpn":["http/1.1"]}}`, "unsupported"},
		{"vless", `{"network":"quic","security":"none"}`, "unsupported"},
		{"wireguard", `{"network":"ws","security":"tls"}`, "unsupported"},
	} {
		inbound := xui.Inbound{ID: 9, Protocol: tc.protocol, StreamSettings: tc.stream, Enable: true}
		if got := nodecatalog.EvaluateNode(&inbound, nil, model.CFPool{}, 0).Distribution; got != tc.want {
			t.Errorf("%s %s = %s, want %s", tc.protocol, tc.stream, got, tc.want)
		}
	}
	encrypted := in[1]
	encrypted.Settings = `{"decryption":"requires-client-parameters"}`
	if got := nodecatalog.EvaluateNode(&encrypted, nil, model.CFPool{}, 0); got.Distribution != "unsupported" {
		t.Fatalf("unexportable encryption advertised: %+v", got)
	}
	for _, req := range []nodecatalog.UpsertNodeRequest{
		{Mode: "cf_pool", Port: 8443}, {Mode: "cf_domain", Port: 443, Overrides: &model.NodeCatalogOverrides{TLSOverride: "none"}},
	} {
		if _, _, err = m.UpsertNode(ctx, 1, req, in); err == nil {
			t.Fatal("invalid gRPC edge accepted")
		}
	}
}

func TestCFPoolV2SnapshotRaces(t *testing.T) {
	ctx := context.Background()
	st := openCatalogTestStore(t)
	m := nodecatalog.New(st, nil)
	now := time.Now()
	m.SetNowFunc(func() time.Time { return now })
	source := "https://feed.example.org/test"
	_, err := m.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{SourceURL: source, AutoRefresh: true, Addresses: []string{"manual.example.org"}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var count atomic.Int32
	m.SetHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		if count.Add(1) == 1 {
			close(started)
			<-release
			return makeHTTPResp(200, "late.example.org", nil), nil
		}
		return makeHTTPResp(200, "approved.example.org", nil), nil
	})})
	preview := func(action nodecatalog.PoolAction) nodecatalog.PoolReview {
		t.Helper()
		p, err := st.GetCFPool(ctx)
		if err != nil {
			t.Fatal(err)
		}
		action.Revision = &p.Revision
		v, err := m.PreviewPool(ctx, action, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	scheduled := make(chan error, 1)
	go func() { _, err := m.RefreshIfDue(ctx); scheduled <- err }()
	<-started
	v := preview(nodecatalog.PoolAction{Action: "refresh"})
	if _, err = m.ApplyPool(ctx, v.PreviewID, nil, false); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-scheduled; !errors.Is(err, nodecatalog.ErrCFPoolSourceChanged) {
		t.Fatalf("late refresh: %v", err)
	}
	p, _ := st.GetCFPool(ctx)
	if !slices.Equal(p.RemoteAddresses, []string{"approved.example.org"}) {
		t.Fatal("late refresh overwrote manual preview")
	}

	add := nodecatalog.PoolAction{Action: "add", AddressesText: "later.example.org"}
	v = preview(add)
	now = now.Add(7 * time.Hour)
	if ran, err := m.RefreshIfDue(ctx); !ran || err != nil {
		t.Fatalf("auto update: %v %v", ran, err)
	}
	if _, err = m.ApplyPool(ctx, v.PreviewID, nil, false); !errors.Is(err, nodecatalog.ErrPoolPreviewStale) {
		t.Fatalf("stale after auto: %v", err)
	}
	v = preview(add)
	now = now.Add(5 * time.Minute)
	if _, err = m.ApplyPool(ctx, v.PreviewID, nil, false); !errors.Is(err, nodecatalog.ErrPoolPreviewStale) {
		t.Fatalf("TTL: %v", err)
	}
	v = preview(add)
	out := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := m.ApplyPool(ctx, v.PreviewID, nil, false); out <- err }()
	}
	success, stale := 0, 0
	for range 2 {
		err := <-out
		if err == nil {
			success++
		} else if errors.Is(err, nodecatalog.ErrPoolPreviewStale) {
			stale++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || stale != 1 {
		t.Fatalf("concurrent confirms success=%d stale=%d", success, stale)
	}
	t.Logf("same-source late auto discarded; auto invalidated old preview; five-minute TTL expired; concurrent confirmation success=%d stale=%d", success, stale)
}
