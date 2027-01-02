package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type memberCountProfile struct{ field, query, ua, profile string }

var memberCountProfiles = []memberCountProfile{
	{"generic_uri", "v2ray", "manual-download", "generic-uri"},
	{"xray_uri", "xray", "manual-download", "xray"},
	{"mihomo_yaml", "clash", "manual-download", "mihomo"},
	{"mihomo_uri", "v2ray", "mihomo/fixture", "mihomo"},
}

func dashboardTargetCounts(t *testing.T, e *portalV1TestEnv, member *http.Client) map[string]int {
	t.Helper()
	resp, raw := e.req(member, http.MethodGet, "/api/member/dashboard", nil)
	var dto struct {
		Counts json.RawMessage `json:"target_counts"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &dto) != nil || len(dto.Counts) == 0 {
		t.Fatalf("dashboard status %d, missing target_counts", resp.StatusCode)
	}
	var counts map[string]int
	if err := json.Unmarshal(dto.Counts, &counts); err != nil {
		t.Fatal(err)
	}
	return counts
}

func assertTargetDownloads(t *testing.T, e *portalV1TestEnv, member *http.Client, user model.User, activeCandidates int, want [4]int) {
	t.Helper()
	counts := dashboardTargetCounts(t, e, member)
	if len(counts) != len(memberCountProfiles) {
		t.Fatalf("expected four known counts, got %v", counts)
	}
	for i, profile := range memberCountProfiles {
		t.Run(profile.field, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, e.portalTS.URL+"/sub/"+user.SubToken+"?format="+profile.query, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("User-Agent", profile.ua)
			resp, err := member.Do(req)
			if err != nil {
				t.Fatal("local subscription request failed")
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal("reading local subscription failed")
			}
			status := http.StatusOK
			if want[i] == 0 && activeCandidates > 0 {
				status = http.StatusUnprocessableEntity
			}
			if resp.StatusCode != status || resp.Header.Get("X-Subscription-Profile") != profile.profile {
				t.Fatalf("HTTP %d for profile %q, expected %d / %s", resp.StatusCode, resp.Header.Get("X-Subscription-Profile"), status, profile.profile)
			}
			skipped, err := strconv.Atoi(resp.Header.Get("X-Subscription-Skipped"))
			if err != nil || skipped != activeCandidates-want[i] {
				t.Fatalf("skipped %d, expected %d", skipped, activeCandidates-want[i])
			}
			downloaded := 0
			if status == http.StatusOK {
				if profile.query == "clash" {
					var doc clashYAMLDoc
					if err := yaml.Unmarshal(raw, &doc); err != nil {
						t.Fatal("invalid YAML response")
					}
					downloaded = len(doc.Proxies)
				} else {
					downloaded = len(decodeV2RayLines(t, raw))
				}
			}
			count, ok := counts[profile.field]
			if !ok || count != downloaded || downloaded != want[i] {
				t.Fatalf("dashboard=%d body=%d want=%d", count, downloaded, want[i])
			}
			t.Logf("dashboard=%d body=%d skipped=%d HTTP=%d", count, downloaded, skipped, status)
		})
	}
}

func TestMemberTargetCountsMatchDownloads(t *testing.T) {
	e := newPortalV1TestEnv(t)
	ctx := context.Background()
	p, err := e.store.CreatePlan(ctx, model.Plan{Name: "counts", TrafficRate: 1})
	if err != nil {
		t.Fatal(err)
	}
	aliceClient, alice := e.registerMember(p.ID, "counts_alice")
	bobClient, bob := e.registerMember(p.ID, "counts_bob")
	t.Run("empty-assignment", func(t *testing.T) {
		assertTargetDownloads(t, e, aliceClient, alice, 0, [4]int{})
	})
	e.seedDefaultCatalog()
	inbound := func(id int, protocol, stream string) xui.Inbound {
		return xui.Inbound{ID: id, Protocol: protocol, StreamSettings: stream, Settings: "{}", Port: 12000 + id, Listen: "127.0.0.1", Enable: true}
	}
	ss := inbound(104, "shadowsocks", `{"network":"tcp"}`)
	// Only the per-inbound member setting supplies an exportable AEAD method.
	settings, err := json.Marshal(map[string]any{"method": "unknown-method", "clients": []map[string]string{
		{"email": xui.ClientEmailForInbound(alice.XUIEmail, ss.ID), "method": "aes-256-gcm", "password": "fixture-a"},
		{"id": bob.ClientUUID, "method": "unknown-method", "password": "fixture-b"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ss.Settings = string(settings)
	disabled := inbound(106, "vmess", `{"network":"ws"}`)
	disabled.Enable = false
	e.xuiMock.mu.Lock()
	e.xuiMock.inbounds = append(e.xuiMock.inbounds,
		inbound(101, "vless", `{"network":"tcp"}`),
		inbound(102, "vmess", `{"network":"xhttp","xhttpSettings":{"path":"/test"}}`),
		inbound(103, "vless", `{"network":"grpc","security":"tls","tlsSettings":{"serverName":"sni.example.org"},"grpcSettings":{"serviceName":"rpc","authority":"independent.example.org"}}`),
		ss, inbound(105, "http", `{"network":"tcp"}`), disabled,
	)
	e.xuiMock.mu.Unlock()

	bind := func(id int, host string) model.PlanInboundBinding {
		return model.PlanInboundBinding{InboundID: id, PublicHost: host, PublicPort: 8443}
	}
	p.InboundBindings = []model.PlanInboundBinding{
		bind(101, "public.example.org"), bind(101, "private.example.test"),
		bind(102, "xh.example.test"), bind(103, "grpc.example.test"),
		bind(104, "ss.example.test"), bind(105, "web.example.test"),
		bind(106, "disabled.example.test"), bind(107, "deleted.example.test"),
	}
	if _, err := e.store.UpdatePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	t.Run("partial-legacy-member-a", func(t *testing.T) {
		assertTargetDownloads(t, e, aliceClient, alice, 6, [4]int{5, 4, 3, 3})
	})
	t.Run("partial-legacy-member-b", func(t *testing.T) {
		assertTargetDownloads(t, e, bobClient, bob, 6, [4]int{4, 3, 2, 2})
	})

	catalog := p
	catalog.NodeIDs = []int{2} // Three pool routes take precedence over the frozen legacy rows.
	intermediate := p
	intermediate.InboundBindings = []model.PlanInboundBinding{bind(105, "web.example.test")}
	cp := store.PlanSyncState{PlanID: p.ID, BasePlan: p, TargetPlan: catalog, SyncedUserIDs: []int64{bob.ID}}
	if err := e.store.SavePlanSyncState(ctx, cp); err != nil {
		t.Fatal(err)
	}
	t.Run("checkpoint-base-member", func(t *testing.T) {
		assertTargetDownloads(t, e, aliceClient, alice, 6, [4]int{5, 4, 3, 3})
	})
	t.Run("checkpoint-synced-catalog-member", func(t *testing.T) {
		assertTargetDownloads(t, e, bobClient, bob, 3, [4]int{3, 3, 3, 3})
	})
	cp.UserPlans = map[int64]model.Plan{bob.ID: intermediate} // Intermediate plan wins over synced membership.
	if err := e.store.SavePlanSyncState(ctx, cp); err != nil {
		t.Fatal(err)
	}
	t.Run("checkpoint-intermediate-all-incompatible", func(t *testing.T) {
		assertTargetDownloads(t, e, bobClient, bob, 1, [4]int{})
	})
	for _, tc := range []struct {
		name    string
		binding model.PlanInboundBinding
		want    [4]int
	}{
		{"xhttp-mihomo-empty", bind(102, "xh.example.test"), [4]int{1, 1, 0, 0}},
		{"public-vless-xray-empty", bind(101, "public.example.org"), [4]int{1, 0, 1, 1}},
	} {
		intermediate.InboundBindings = []model.PlanInboundBinding{tc.binding}
		cp.UserPlans[bob.ID] = intermediate
		if err := e.store.SavePlanSyncState(ctx, cp); err != nil {
			t.Fatal(err)
		}
		t.Run(tc.name, func(t *testing.T) {
			assertTargetDownloads(t, e, bobClient, bob, 1, tc.want)
		})
	}
	intermediate.InboundBindings = []model.PlanInboundBinding{bind(106, "disabled.example.test"), bind(107, "deleted.example.test")}
	cp.UserPlans[bob.ID] = intermediate
	if err := e.store.SavePlanSyncState(ctx, cp); err != nil {
		t.Fatal(err)
	}
	t.Run("all-disabled-or-deleted", func(t *testing.T) {
		assertTargetDownloads(t, e, bobClient, bob, 0, [4]int{})
	})
	bob.PlanID = nil
	if _, err := e.store.UpdateUserAdminFields(ctx, bob); err != nil {
		t.Fatal(err)
	}
	t.Run("no-plan", func(t *testing.T) {
		assertTargetDownloads(t, e, bobClient, bob, 0, [4]int{})
	})
}

func TestMemberTargetCountsPanelOutage(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run("cached-"+strconv.FormatBool(cached), func(t *testing.T) {
			e := newPortalV1TestEnv(t)
			ctx := context.Background()
			p, err := e.store.CreatePlan(ctx, model.Plan{Name: "outage", TrafficRate: 1})
			if err != nil {
				t.Fatal(err)
			}
			client, user := e.registerMember(p.ID, "counts_offline")
			e.xuiMock.mu.Lock()
			e.xuiMock.inbounds = []xui.Inbound{{ID: 1, Listen: "127.0.0.1", Port: 1, Protocol: "vmess", Enable: true}}
			e.xuiMock.mu.Unlock()
			p.InboundBindings = []model.PlanInboundBinding{{InboundID: 1, PublicHost: "127.0.0.1", PublicPort: 1}}
			if _, err := e.store.UpdatePlan(ctx, p); err != nil {
				t.Fatal(err)
			}
			if cached {
				if _, err := e.prober.ProbeOnce(ctx); err != nil {
					t.Fatal(err)
				}
			}
			e.xuiTS.Close()
			if got := dashboardTargetCounts(t, e, client); got != nil {
				t.Fatalf("unavailable panel produced counts %v", got)
			}
			resp, _ := e.req(client, http.MethodGet, "/sub/"+user.SubToken+"?format=xray", nil)
			if resp.StatusCode != http.StatusBadGateway {
				t.Fatalf("subscription status %d, expected panel failure", resp.StatusCode)
			}
			t.Logf("dashboard=null subscription_HTTP=%d", resp.StatusCode)
		})
	}
}
