package server_test

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func readLiveFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(os.Getenv(name))
	if err != nil {
		t.Fatal(name, err)
	}
	return data
}

// Upstream may add generated settings or defaults. Every explicitly submitted
// field, including the empty membership arrays, must survive the round trip.
func containsLiveFields(got, want any) bool {
	if fields, ok := want.(map[string]any); ok {
		saved, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range fields {
			other, present := saved[key]
			if !present || !containsLiveFields(other, value) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(got, want)
}

// Run only against a disposable upstream. The fixtures are produced by the
// Vue form itself, with temporary certificate paths and test-only identities.
func TestInboundPanelLive(t *testing.T) {
	base := os.Getenv("PORTAL_TEST_LOCAL_PANEL")
	if base == "" {
		t.Skip("requires an isolated local 3x-ui")
	}
	u, err := url.Parse(base)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("expected a loopback panel URL")
	}
	var cases []map[string]any
	if err := json.Unmarshal(readLiveFile(t, "PORTAL_TEST_CASES_FILE"), &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 65 {
		t.Fatalf("expected 65 v3.13.0 combinations, got %d", len(cases))
	}
	srv, admin := inboundPortal(t, model.XUIConfig{BaseURL: base, AuthMode: model.XUIAuthBearer, APIToken: strings.TrimSpace(string(readLiveFile(t, "PORTAL_TEST_TOKEN_FILE"))), APIVersion: model.XUIAPIVersionV3})
	admin.Timeout = time.Minute
	api := srv.URL + "/api/admin/xui/inbounds"
	type row struct {
		Revision                 string `json:"edit_revision"`
		Sniffing                 string `json:"raw_sniffing"`
		ID                       int
		Remark, Protocol, Listen string
		Port                     int
		Enable                   bool
		ClientCount              int    `json:"client_count"`
		Settings                 string `json:"raw_settings"`
		Stream                   string `json:"raw_stream_settings"`
	}
	created := map[int]map[string]any{}
	for _, p := range cases {
		if p["listen"] != "127.0.0.1" || p["enable"] != false {
			t.Fatal("live fixtures must be disabled loopback inbounds")
		}
		r, raw := doJSONReq(t, admin, "POST", api, p)
		var result struct{ Inbound row }
		if r.StatusCode != 201 || json.Unmarshal(raw, &result) != nil || result.Inbound.ID == 0 {
			t.Errorf("%s POST=%d missing successful create response", p["remark"], r.StatusCode)
			continue
		}
		created[result.Inbound.ID] = p
	}
	r, raw := doJSONReq(t, admin, "GET", api, nil)
	var list struct{ Inbounds []row }
	if r.StatusCode != 200 || json.Unmarshal(raw, &list) != nil {
		t.Fatal("list failed", r.StatusCode)
	}
	edited := map[string]bool{}
	for _, in := range list.Inbounds {
		p, ok := created[in.ID]
		if !ok {
			continue
		}
		delete(created, in.ID)
		if in.Remark != p["remark"] || in.Protocol != p["protocol"] || in.Listen != p["listen"] || in.Enable || in.Port != int(p["port"].(float64)) || in.ClientCount != 0 {
			t.Errorf("%s unexpected identity, enable flag or membership", p["remark"])
			continue
		}
		for field, raw := range map[string]string{"raw_settings": in.Settings, "raw_stream_settings": in.Stream, "raw_sniffing": in.Sniffing} {
			var want, got any
			submitted := p[field].(string)
			if submitted != "" && json.Unmarshal([]byte(submitted), &want) != nil {
				t.Fatal("invalid fixture", field)
			}
			if raw != "" && json.Unmarshal([]byte(raw), &got) != nil {
				t.Fatal("invalid read-back", field)
			}
			if !containsLiveFields(got, want) {
				t.Errorf("%s changed %s", in.Remark, field)
			}
		}
		if !edited[in.Protocol] {
			edit := map[string]any{"native": true, "protocol": in.Protocol, "port": in.Port, "listen": "127.0.0.1", "remark": in.Remark + "-edited", "enable": false, "edit_revision": in.Revision}
			if in.Revision == "" {
				t.Fatalf("%s missing list revision", in.Protocol)
			}
			r, raw := doJSONReq(t, admin, "PUT", api+"/"+strconv.Itoa(in.ID), edit)
			var response struct{ Inbound row }
			if r.StatusCode != 200 || json.Unmarshal(raw, &response) != nil || response.Inbound.Revision == "" {
				t.Errorf("%s edit=%d missing successful edit revision", in.Remark, r.StatusCode)
				continue
			}
			edit["edit_revision"] = response.Inbound.Revision
			edit["remark"] = in.Remark + "-saved-again"
			r, _ = doJSONReq(t, admin, "PUT", api+"/"+strconv.Itoa(in.ID), edit)
			if r.StatusCode != 200 {
				t.Errorf("%s second edit=%d", in.Remark, r.StatusCode)
			} else {
				edited[in.Protocol] = true
			}
		}
		t.Logf("%s POST=201 LIST=200 id=%d clients=0", in.Remark, in.ID)
	}
	// Reject illegal transports before they reach the real panel and show
	// that two writers holding the same revision cannot overwrite each other.
	for _, c := range []protocolCase{
		{"http", `{"accounts":[]}`, `{"network":"ws","security":"none"}`},
		{"vmess", `{}`, `{"network":"xdrive","security":"none"}`},
		{"hysteria", `{"version":2}`, `{"network":"hysteria","security":"none"}`},
		{"shadowsocks", `{"network":"tcp,udp"}`, `{"network":"tcp","security":"reality"}`},
	} {
		r, _ := doJSONReq(t, admin, "POST", api, c.payload(999))
		if r.StatusCode != 400 {
			t.Errorf("%s invalid POST=%d", c.protocol, r.StatusCode)
		}
	}
	r, raw = doJSONReq(t, admin, "GET", api, nil)
	var after struct{ Inbounds []row }
	if r.StatusCode != 200 || json.Unmarshal(raw, &after) != nil || len(after.Inbounds) != len(list.Inbounds) {
		t.Fatal("unexpected rows after invalid combinations")
	}
	for _, in := range after.Inbounds {
		if in.Port != int(cases[0]["port"].(float64)) {
			continue
		}
		results := make(chan int, 2)
		for _, remark := range []string{"first-local-edit", "second-local-edit"} {
			go func() {
				status := 0
				defer func() { results <- status }()
				resp, _ := doJSONReq(t, admin, "PUT", api+"/"+strconv.Itoa(in.ID), map[string]any{"native": true, "protocol": in.Protocol, "port": in.Port, "listen": "127.0.0.1", "enable": false, "remark": remark, "edit_revision": in.Revision})
				status = resp.StatusCode
			}()
		}
		a, b := <-results, <-results
		if !((a == 200 && b == 409) || (a == 409 && b == 200)) {
			t.Errorf("parallel edits=%d,%d", a, b)
		}
		t.Logf("invalid=4 status=400 rows unchanged; parallel edit statuses=%d,%d", a, b)
		break
	}
	t.Logf("created=%d missing=%d successful protocol edits=%d", len(cases), len(created), len(edited))
	if len(created) != 0 || len(edited) != len(inboundCases()) {
		t.Errorf("cases=%d missing=%d protocol edits=%d", len(cases), len(created), len(edited))
	}
}
