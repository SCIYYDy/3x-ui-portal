package xui

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

var (
	ErrNotConfigured = errors.New("3x-ui connection is not configured")
	ErrAuthFailed    = errors.New("3x-ui authentication failed")
	ErrAPIError      = errors.New("3x-ui api error")
)

type apiEnvelope struct {
	Success bool            `json:"success"`
	Msg     string          `json:"msg"`
	Obj     json.RawMessage `json:"obj"`
}

type ClientTraffic struct {
	ID         int    `json:"id"`
	InboundID  int    `json:"inboundId"`
	Enable     bool   `json:"enable"`
	Email      string `json:"email"`
	Up         int64  `json:"up"`
	Down       int64  `json:"down"`
	ExpiryTime int64  `json:"expiryTime"`
	Total      int64  `json:"total"`
}

type Inbound struct {
	PanelOptions   map[string]json.RawMessage `json:"-"`
	ID             int                        `json:"id"`
	Up             int64                      `json:"up"`
	Down           int64                      `json:"down"`
	Total          int64                      `json:"total"`
	Remark         string                     `json:"remark"`
	Enable         bool                       `json:"enable"`
	ExpiryTime     int64                      `json:"expiryTime"`
	Listen         string                     `json:"listen"`
	Port           int                        `json:"port"`
	Protocol       string                     `json:"protocol"`
	Settings       string                     `json:"settings"`
	StreamSettings string                     `json:"streamSettings"`
	Sniffing       string                     `json:"sniffing"`
	Tag            string                     `json:"tag"`
	ClientStats    []ClientTraffic            `json:"clientStats"`
}

// InboundMutation is the payload sent to 3x-ui /panel/api/inbounds/add and /update/:id.
type InboundMutation struct {
	PanelOptions   map[string]json.RawMessage `json:"-"`
	Up             int64                      `json:"up"`
	Down           int64                      `json:"down"`
	Total          int64                      `json:"total"`
	Remark         string                     `json:"remark"`
	Enable         bool                       `json:"enable"`
	ExpiryTime     int64                      `json:"expiryTime"`
	Listen         string                     `json:"listen"`
	Port           int                        `json:"port"`
	Protocol       string                     `json:"protocol"`
	Settings       string                     `json:"settings"`
	StreamSettings string                     `json:"streamSettings"`
	Sniffing       string                     `json:"sniffing"`
}

// UnmarshalJSON supports both 3x-ui v2 (settings/streamSettings/sniffing encoded as JSON strings)
// and 3x-ui v3.x (settings/streamSettings/sniffing returned directly as JSON objects).
func (in *Inbound) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID             int             `json:"id"`
		Up             int64           `json:"up"`
		Down           int64           `json:"down"`
		Total          int64           `json:"total"`
		Remark         string          `json:"remark"`
		Enable         bool            `json:"enable"`
		ExpiryTime     int64           `json:"expiryTime"`
		Listen         string          `json:"listen"`
		Port           int             `json:"port"`
		Protocol       string          `json:"protocol"`
		Settings       json.RawMessage `json:"settings"`
		StreamSettings json.RawMessage `json:"streamSettings"`
		Sniffing       json.RawMessage `json:"sniffing"`
		Tag            string          `json:"tag"`
		ClientStats    []ClientTraffic `json:"clientStats"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	in.PanelOptions = InboundPanelOptions(fields)
	in.ID = raw.ID
	in.Up = raw.Up
	in.Down = raw.Down
	in.Total = raw.Total
	in.Remark = raw.Remark
	in.Enable = raw.Enable
	in.ExpiryTime = raw.ExpiryTime
	in.Listen = raw.Listen
	in.Port = raw.Port
	in.Protocol = raw.Protocol
	in.Settings = decodeFlexibleJSONString(raw.Settings)
	in.StreamSettings = decodeFlexibleJSONString(raw.StreamSettings)
	in.Sniffing = decodeFlexibleJSONString(raw.Sniffing)
	in.Tag = raw.Tag
	in.ClientStats = raw.ClientStats
	return nil
}

func decodeFlexibleJSONString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
	}
	return string(trimmed)
}

type ClientSpec struct {
	InboundID  int    `json:"inboundId"`
	UUID       string `json:"id"`
	Password   string `json:"password,omitempty"`
	Email      string `json:"email"`
	Enable     bool   `json:"enable"`
	LimitIP    int    `json:"limitIp"`
	TotalGB    int64  `json:"totalGB"`
	ExpiryTime int64  `json:"expiryTime"`
	Flow       string `json:"flow,omitempty"`
	SubID      string `json:"subId,omitempty"`
	Protocol   string `json:"-"` // optional hint for v2 key selection
}

// ClientKey returns the identifier used in v2 updateClient/delClient paths.
func (c ClientSpec) ClientKey() string {
	switch strings.ToLower(c.Protocol) {
	case "trojan":
		if c.Password != "" {
			return c.Password
		}
		return c.UUID
	case "shadowsocks":
		return c.Email
	default:
		return c.UUID
	}
}

// ClientEmailForInbound constructs a globally unique per-inbound 3x-ui email for a user.
func ClientEmailForInbound(baseEmail string, inboundID int) string {
	return fmt.Sprintf("%s-in%d", strings.TrimSpace(baseEmail), inboundID)
}

type Client struct {
	cfg        model.XUIConfig
	httpClient *http.Client
	mu         sync.Mutex
	loggedIn   bool
	resolvedV  string // "v3" or "v2"
}

func NewClient(cfg model.XUIConfig) (*Client, error) {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.BaseURL == "" {
		return nil, ErrNotConfigured
	}
	if cfg.AuthMode == "" {
		cfg.AuthMode = model.XUIAuthSession
	}
	if cfg.APIVersion == "" {
		cfg.APIVersion = model.XUIAPIVersionAuto
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		IdleConnTimeout: 30 * time.Second,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: cfg.InsecureSkipVerify, //nolint:gosec // user-configured for self-signed panel certs
		},
	}
	hc := &http.Client{
		Timeout:   15 * time.Second,
		Jar:       jar,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Do not silently follow redirects to login HTML pages on API calls.
			return http.ErrUseLastResponse
		},
	}

	c := &Client{
		cfg:        cfg,
		httpClient: hc,
	}
	if cfg.APIVersion == model.XUIAPIVersionV3 || cfg.APIVersion == model.XUIAPIVersionV2 {
		c.resolvedV = cfg.APIVersion
	}
	return c, nil
}

func (c *Client) ResolvedVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resolvedV != "" {
		return c.resolvedV
	}
	return c.cfg.APIVersion
}

func (c *Client) setResolvedVersion(v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolvedV = v
}

func (c *Client) Login(ctx context.Context) error {
	if c.cfg.AuthMode == model.XUIAuthBearer {
		if strings.TrimSpace(c.cfg.APIToken) == "" {
			return fmt.Errorf("%w: empty api_token", ErrAuthFailed)
		}
		return nil
	}

	form := url.Values{}
	form.Set("username", c.cfg.Username)
	form.Set("password", c.cfg.Password)

	endpoint := c.cfg.BaseURL + "/login"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("3x-ui login request: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: status %d", ErrAuthFailed, resp.StatusCode)
	}

	var env apiEnvelope
	if err := json.Unmarshal(body, &env); err == nil {
		if !env.Success {
			return fmt.Errorf("%w: %s", ErrAuthFailed, env.Msg)
		}
	}

	c.mu.Lock()
	c.loggedIn = true
	c.mu.Unlock()
	return nil
}

func (c *Client) ensureAuth(ctx context.Context) error {
	if c.cfg.AuthMode == model.XUIAuthBearer {
		if strings.TrimSpace(c.cfg.APIToken) == "" {
			return fmt.Errorf("%w: empty api_token", ErrAuthFailed)
		}
		return nil
	}
	c.mu.Lock()
	ok := c.loggedIn
	c.mu.Unlock()
	if ok {
		return nil
	}
	return c.Login(ctx)
}

type httpError struct {
	StatusCode int
	Body       string
}

func (e *httpError) Error() string {
	return fmt.Sprintf("3x-ui HTTP %d: %s", e.StatusCode, strings.TrimSpace(e.Body))
}

func isRouteNotFound(err error) bool {
	var he *httpError
	if errors.As(err, &he) {
		return he.StatusCode == http.StatusNotFound || he.StatusCode == http.StatusMethodNotAllowed
	}
	return false
}

// IsRouteNotFound reports whether err represents an HTTP 404 or 405 from 3x-ui.
func IsRouteNotFound(err error) bool {
	return isRouteNotFound(err)
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any) (apiEnvelope, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return apiEnvelope{}, err
	}
	env, retryAuth, err := c.doJSONOnce(ctx, method, path, payload)
	if err != nil && retryAuth && c.cfg.AuthMode == model.XUIAuthSession {
		// Session expired -> re-login once and retry
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if loginErr := c.Login(ctx); loginErr != nil {
			return apiEnvelope{}, loginErr
		}
		env, _, err = c.doJSONOnce(ctx, method, path, payload)
	}
	return env, err
}

func (c *Client) doJSONOnce(ctx context.Context, method, path string, payload any) (apiEnvelope, bool, error) {
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return apiEnvelope{}, false, err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, bodyReader)
	if err != nil {
		return apiEnvelope{}, false, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cfg.AuthMode == model.XUIAuthBearer {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return apiEnvelope{}, false, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))

	// Session expiry signals: 401, 403, or 302 redirect to login page
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		(resp.StatusCode >= 300 && resp.StatusCode < 400) {
		return apiEnvelope{}, true, &httpError{StatusCode: resp.StatusCode, Body: string(raw)}
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return apiEnvelope{}, false, &httpError{StatusCode: resp.StatusCode, Body: string(raw)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return apiEnvelope{}, false, &httpError{StatusCode: resp.StatusCode, Body: string(raw)}
	}

	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		// Some panels return HTML login page with 200 OK when session expired.
		lowerBody := strings.ToLower(string(raw))
		contentType := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.Contains(lowerBody, "<html") || strings.Contains(lowerBody, "<!doctype html") || strings.Contains(contentType, "text/html") {
			return apiEnvelope{}, true, fmt.Errorf("%w: received HTML instead of JSON", ErrAuthFailed)
		}
		return apiEnvelope{}, false, fmt.Errorf("decode 3x-ui response: %w", err)
	}
	return env, false, nil
}

// DetectVersion probes whether the connected 3x-ui supports v3 client endpoints or v2 endpoints.
func (c *Client) DetectVersion(ctx context.Context) (string, error) {
	if c.cfg.APIVersion == model.XUIAPIVersionV3 || c.cfg.APIVersion == model.XUIAPIVersionV2 {
		c.setResolvedVersion(c.cfg.APIVersion)
		return c.cfg.APIVersion, nil
	}
	// Verify basic connectivity first
	if _, err := c.ListInbounds(ctx); err != nil {
		return "", err
	}
	// Probe v3 traffic endpoint with a non-existent probe email.
	// v3 responds with HTTP 200 JSON (success true/false); v2 responds with 404.
	_, err := c.doJSON(ctx, http.MethodGet, "/panel/api/clients/traffic/__portal_probe__", nil)
	if err != nil && isRouteNotFound(err) {
		c.setResolvedVersion(model.XUIAPIVersionV2)
		return model.XUIAPIVersionV2, nil
	}
	c.setResolvedVersion(model.XUIAPIVersionV3)
	return model.XUIAPIVersionV3, nil
}

func (c *Client) TestConnection(ctx context.Context) (inbounds []Inbound, version string, err error) {
	inbounds, err = c.ListInbounds(ctx)
	if err != nil {
		return nil, "", err
	}
	version, err = c.DetectVersion(ctx)
	if err != nil {
		return inbounds, c.ResolvedVersion(), nil
	}
	return inbounds, version, nil
}

func (c *Client) ListInbounds(ctx context.Context) ([]Inbound, error) {
	env, err := c.doJSON(ctx, http.MethodGet, "/panel/api/inbounds/list", nil)
	if err != nil {
		return nil, err
	}
	if !env.Success {
		return nil, fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	var list []Inbound
	if len(env.Obj) > 0 && string(env.Obj) != "null" {
		if err := json.Unmarshal(env.Obj, &list); err != nil {
			return nil, fmt.Errorf("parse inbounds: %w", err)
		}
	}
	if list == nil {
		list = []Inbound{}
	}
	return list, nil
}

const defaultInboundSniffing = `{"enabled":true,"destOverride":["http","tls","quic","fakedns"],"metadataOnly":false,"routeOnly":false}`

// GetInbound locates a single inbound by ID via ListInbounds (compatible across v2 and v3).
func (c *Client) GetInbound(ctx context.Context, id int) (*Inbound, error) {
	list, err := c.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			in := list[i]
			return &in, nil
		}
	}
	return nil, fmt.Errorf("%w: inbound %d not found", ErrAPIError, id)
}

func decodeOptionalInboundObj(raw json.RawMessage) (*Inbound, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var in Inbound
	if err := json.Unmarshal(trimmed, &in); err != nil {
		return nil, fmt.Errorf("parse inbound: %w", err)
	}
	return &in, nil
}

// MergeInboundSettingsPreservingClients merges existing clients and WireGuard peers into newSettingsJSON
// so updating an inbound never accidentally wipes out existing members' clients.
func MergeInboundSettingsPreservingClients(existingSettingsJSON, newSettingsJSON string) string {
	if strings.TrimSpace(newSettingsJSON) == "" {
		return existingSettingsJSON
	}
	var existing, next map[string]json.RawMessage
	if json.Unmarshal([]byte(newSettingsJSON), &next) != nil || next == nil {
		return existingSettingsJSON
	}
	if json.Unmarshal([]byte(existingSettingsJSON), &existing) != nil {
		return newSettingsJSON
	}
	for _, field := range []string{"clients", "peers"} {
		if members, ok := existing[field]; ok {
			next[field] = members
		} else {
			delete(next, field)
		}
	}
	result, err := json.Marshal(next)
	if err != nil {
		return existingSettingsJSON
	}
	return string(result)
}

// MergeInboundStreamSettingsPreservingReality preserves an existing inbound's configured
// realitySettings.minClientVer when updating streamSettings without specifying minClientVer.
func MergeInboundStreamSettingsPreservingReality(existingStreamJSON, newStreamJSON string) string {
	if strings.TrimSpace(newStreamJSON) == "" || strings.TrimSpace(existingStreamJSON) == "" {
		return newStreamJSON
	}
	var existingMap map[string]any
	if err := json.Unmarshal([]byte(existingStreamJSON), &existingMap); err != nil || existingMap == nil {
		return newStreamJSON
	}
	var newMap map[string]any
	if err := json.Unmarshal([]byte(newStreamJSON), &newMap); err != nil || newMap == nil {
		return newStreamJSON
	}
	sec, _ := newMap["security"].(string)
	if !strings.EqualFold(strings.TrimSpace(sec), "reality") {
		return newStreamJSON
	}
	newReality, ok := newMap["realitySettings"].(map[string]any)
	if !ok || newReality == nil {
		return newStreamJSON
	}
	if _, hasKey := newReality["minClientVer"]; hasKey {
		return newStreamJSON
	}
	existingReality, ok := existingMap["realitySettings"].(map[string]any)
	if !ok || existingReality == nil {
		return newStreamJSON
	}
	oldMinVer, _ := existingReality["minClientVer"].(string)
	if strings.TrimSpace(oldMinVer) == "" {
		return newStreamJSON
	}
	newReality["minClientVer"] = strings.TrimSpace(oldMinVer)
	b, err := json.Marshal(newMap)
	if err != nil {
		return newStreamJSON
	}
	return string(b)
}

func (c *Client) AddInbound(ctx context.Context, mut InboundMutation) (*Inbound, error) {
	if InboundSupportsSniffing(mut.Protocol) && strings.TrimSpace(mut.Sniffing) == "" {
		mut.Sniffing = defaultInboundSniffing
	}
	env, err := c.doJSON(ctx, http.MethodPost, "/panel/api/inbounds/add", mut)
	if err != nil {
		return nil, err
	}
	if !env.Success {
		return nil, fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	// The upstream confirmed its write even when its optional response projection is absent or malformed.
	inbound, _ := decodeOptionalInboundObj(env.Obj)
	return inbound, nil
}

// UpdateInbound updates an existing inbound while strictly preserving its existing settings.clients.
func (c *Client) UpdateInbound(ctx context.Context, id int, mut InboundMutation) (*Inbound, error) {
	existing, err := c.GetInbound(ctx, id)
	if err != nil {
		return nil, err
	}
	return c.UpdateKnownInbound(ctx, *existing, mut)
}

func (c *Client) UpdateKnownInbound(ctx context.Context, existing Inbound, mut InboundMutation) (*Inbound, error) {
	id := existing.ID
	options := InboundPanelOptions(existing.PanelOptions)
	for key, value := range mut.PanelOptions {
		options[key] = value
	}
	mut.PanelOptions = options
	// Legacy panels expect the clients on every update. v3.13 also accepts
	// this form and reconciles membership against the live database row.
	mut.Settings = MergeInboundSettingsPreservingClients(existing.Settings, mut.Settings)
	if strings.TrimSpace(mut.StreamSettings) == "" {
		mut.StreamSettings = existing.StreamSettings
	} else {
		mut.StreamSettings = MergeInboundStreamSettingsPreservingReality(existing.StreamSettings, mut.StreamSettings)
	}
	if mut.Sniffing == "" {
		mut.Sniffing = existing.Sniffing
	}

	if mut.Up == 0 && existing.Up > 0 {
		mut.Up = existing.Up
	}
	if mut.Down == 0 && existing.Down > 0 {
		mut.Down = existing.Down
	}

	path := fmt.Sprintf("/panel/api/inbounds/update/%d", id)
	env, err := c.doJSON(ctx, http.MethodPost, path, mut)
	if err != nil {
		return nil, err
	}
	if !env.Success {
		return nil, fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	// The upstream confirmed its write even when its optional response projection is absent or malformed.
	inbound, _ := decodeOptionalInboundObj(env.Obj)
	return inbound, nil
}

func (c *Client) SetInboundEnable(ctx context.Context, id int, enable bool) error {
	if c.useV3First() {
		path := fmt.Sprintf("/panel/api/inbounds/setEnable/%d", id)
		env, err := c.doJSON(ctx, http.MethodPost, path, map[string]bool{"enable": enable})
		if err == nil {
			if !env.Success {
				return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
			}
			c.setResolvedVersion(model.XUIAPIVersionV3)
			return nil
		}
		if c.cfg.APIVersion == model.XUIAPIVersionV3 || !isRouteNotFound(err) {
			return err
		}
		c.setResolvedVersion(model.XUIAPIVersionV2)
	}

	existing, err := c.GetInbound(ctx, id)
	if err != nil {
		return err
	}
	mut := InboundMutation{
		PanelOptions:   existing.PanelOptions,
		Up:             existing.Up,
		Down:           existing.Down,
		Total:          existing.Total,
		Remark:         existing.Remark,
		Enable:         enable,
		ExpiryTime:     existing.ExpiryTime,
		Listen:         existing.Listen,
		Port:           existing.Port,
		Protocol:       existing.Protocol,
		Settings:       existing.Settings,
		StreamSettings: existing.StreamSettings,
		Sniffing:       existing.Sniffing,
	}
	if InboundSupportsSniffing(mut.Protocol) && strings.TrimSpace(mut.Sniffing) == "" {
		mut.Sniffing = defaultInboundSniffing
	}
	path := fmt.Sprintf("/panel/api/inbounds/update/%d", id)
	env, err := c.doJSON(ctx, http.MethodPost, path, mut)
	if err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	return nil
}

func (c *Client) ResetInboundTraffic(ctx context.Context, id int) error {
	if c.useV3First() {
		path := fmt.Sprintf("/panel/api/inbounds/%d/resetTraffic", id)
		env, err := c.doJSON(ctx, http.MethodPost, path, nil)
		if err == nil {
			if !env.Success {
				return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
			}
			c.setResolvedVersion(model.XUIAPIVersionV3)
			return nil
		}
		if c.cfg.APIVersion == model.XUIAPIVersionV3 || !isRouteNotFound(err) {
			return err
		}
		c.setResolvedVersion(model.XUIAPIVersionV2)
	}

	path := fmt.Sprintf("/panel/api/inbounds/resetAllClientTraffics/%d", id)
	env, err := c.doJSON(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	return nil
}

func (c *Client) DeleteInbound(ctx context.Context, id int) error {
	path := fmt.Sprintf("/panel/api/inbounds/del/%d", id)
	env, err := c.doJSON(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	return nil
}

func (c *Client) buildClientEntry(spec ClientSpec) map[string]any {
	entry := map[string]any{
		"id":         spec.UUID,
		"email":      spec.Email,
		"enable":     spec.Enable,
		"limitIp":    spec.LimitIP,
		"totalGB":    spec.TotalGB,
		"expiryTime": spec.ExpiryTime,
		"subId":      spec.SubID,
	}
	if spec.Flow != "" {
		entry["flow"] = spec.Flow
	}
	if spec.Password != "" {
		entry["password"] = spec.Password
	} else if strings.EqualFold(spec.Protocol, "trojan") || strings.EqualFold(spec.Protocol, "shadowsocks") {
		entry["password"] = spec.UUID
	}
	return entry
}

func (c *Client) buildV2ClientPayload(spec ClientSpec) (map[string]any, error) {
	entry := c.buildClientEntry(spec)
	settingsJSON, err := json.Marshal(map[string]any{
		"clients": []any{entry},
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":        spec.InboundID,
		"inboundId": spec.InboundID,
		"settings":  string(settingsJSON),
	}, nil
}

func (c *Client) buildV3AddPayload(spec ClientSpec) map[string]any {
	return map[string]any{
		"client":     c.buildClientEntry(spec),
		"inboundIds": []int{spec.InboundID},
	}
}

func (c *Client) useV3First() bool {
	v := c.ResolvedVersion()
	return v == model.XUIAPIVersionV3 || v == model.XUIAPIVersionAuto
}

func (c *Client) AddClient(ctx context.Context, spec ClientSpec) error {
	if c.useV3First() {
		env, err := c.doJSON(ctx, http.MethodPost, "/panel/api/clients/add", c.buildV3AddPayload(spec))
		if err == nil {
			if !env.Success {
				return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
			}
			c.setResolvedVersion(model.XUIAPIVersionV3)
			return nil
		}
		if c.cfg.APIVersion == model.XUIAPIVersionV3 || !isRouteNotFound(err) {
			return err
		}
		c.setResolvedVersion(model.XUIAPIVersionV2)
	}

	payload, err := c.buildV2ClientPayload(spec)
	if err != nil {
		return err
	}
	env, err := c.doJSON(ctx, http.MethodPost, "/panel/api/inbounds/addClient", payload)
	if err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	return nil
}

// UpdateClient updates an existing client. oldClientKey is needed for v2 when rotating UUID.
func (c *Client) UpdateClient(ctx context.Context, oldClientKey string, spec ClientSpec) error {
	if c.useV3First() {
		path := "/panel/api/clients/update/" + url.PathEscape(spec.Email)
		env, err := c.doJSON(ctx, http.MethodPost, path, c.buildClientEntry(spec))
		if err == nil {
			if !env.Success {
				return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
			}
			c.setResolvedVersion(model.XUIAPIVersionV3)
			return nil
		}
		if c.cfg.APIVersion == model.XUIAPIVersionV3 || !isRouteNotFound(err) {
			return err
		}
		c.setResolvedVersion(model.XUIAPIVersionV2)
	}

	payload, err := c.buildV2ClientPayload(spec)
	if err != nil {
		return err
	}
	key := oldClientKey
	if key == "" {
		key = spec.ClientKey()
	}
	path := "/panel/api/inbounds/updateClient/" + url.PathEscape(key)
	env, err := c.doJSON(ctx, http.MethodPost, path, payload)
	if err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	return nil
}

func (c *Client) DeleteClient(ctx context.Context, inboundID int, email, clientKey string) error {
	if c.useV3First() {
		path := "/panel/api/clients/del/" + url.PathEscape(email)
		env, err := c.doJSON(ctx, http.MethodPost, path, nil)
		if err == nil {
			if !env.Success {
				return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
			}
			c.setResolvedVersion(model.XUIAPIVersionV3)
			return nil
		}
		if c.cfg.APIVersion == model.XUIAPIVersionV3 || !isRouteNotFound(err) {
			return err
		}
		c.setResolvedVersion(model.XUIAPIVersionV2)
	}

	path := fmt.Sprintf("/panel/api/inbounds/%d/delClient/%s", inboundID, url.PathEscape(clientKey))
	env, err := c.doJSON(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	return nil
}

func (c *Client) GetClientTraffic(ctx context.Context, email string) (*ClientTraffic, error) {
	var env apiEnvelope
	var err error

	if c.useV3First() {
		path := "/panel/api/clients/traffic/" + url.PathEscape(email)
		env, err = c.doJSON(ctx, http.MethodGet, path, nil)
		if err == nil {
			c.setResolvedVersion(model.XUIAPIVersionV3)
		} else if c.cfg.APIVersion == model.XUIAPIVersionV3 || !isRouteNotFound(err) {
			return nil, err
		} else {
			c.setResolvedVersion(model.XUIAPIVersionV2)
			env, err = c.doJSON(ctx, http.MethodGet, "/panel/api/inbounds/getClientTraffics/"+url.PathEscape(email), nil)
			if err != nil {
				return nil, err
			}
		}
	} else {
		env, err = c.doJSON(ctx, http.MethodGet, "/panel/api/inbounds/getClientTraffics/"+url.PathEscape(email), nil)
		if err != nil {
			return nil, err
		}
	}

	if !env.Success {
		return nil, fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	if len(env.Obj) == 0 || string(env.Obj) == "null" {
		return nil, nil
	}
	var tr ClientTraffic
	if err := json.Unmarshal(env.Obj, &tr); err != nil {
		return nil, fmt.Errorf("parse client traffic: %w", err)
	}
	return &tr, nil
}

func (c *Client) ResetClientTraffic(ctx context.Context, inboundID int, email string) error {
	if c.useV3First() {
		path := "/panel/api/clients/resetTraffic/" + url.PathEscape(email)
		env, err := c.doJSON(ctx, http.MethodPost, path, nil)
		if err == nil {
			if !env.Success {
				return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
			}
			c.setResolvedVersion(model.XUIAPIVersionV3)
			return nil
		}
		if c.cfg.APIVersion == model.XUIAPIVersionV3 || !isRouteNotFound(err) {
			return err
		}
		c.setResolvedVersion(model.XUIAPIVersionV2)
	}

	path := fmt.Sprintf("/panel/api/inbounds/%d/resetClientTraffic/%s", inboundID, url.PathEscape(email))
	env, err := c.doJSON(ctx, http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	if !env.Success {
		return fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	return nil
}

// NetTraffic holds cumulative host NIC counters reported by 3x-ui /panel/api/server/status.
type NetTraffic struct {
	Sent int64 `json:"sent"`
	Recv int64 `json:"recv"`
}

// NetIO holds instantaneous host NIC rates reported by 3x-ui /panel/api/server/status.
type NetIO struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

// ServerStatus represents host status metrics returned by GET /panel/api/server/status.
type ServerStatus struct {
	NetTraffic    NetTraffic `json:"netTraffic"`
	NetIO         NetIO      `json:"netIO"`
	Uptime        int64      `json:"uptime"`
	HasNetTraffic bool       `json:"-"`
}

func (s *ServerStatus) UnmarshalJSON(data []byte) error {
	var raw struct {
		NetTraffic json.RawMessage `json:"netTraffic"`
		NetIO      json.RawMessage `json:"netIO"`
		Uptime     json.RawMessage `json:"uptime"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	if v, ok := parseFlexInt64(raw.Uptime); ok {
		s.Uptime = v
	}

	if trimmed := bytes.TrimSpace(raw.NetTraffic); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var nt struct {
			Sent json.RawMessage `json:"sent"`
			Recv json.RawMessage `json:"recv"`
		}
		if err := json.Unmarshal(trimmed, &nt); err == nil {
			sent, hasSent := parseFlexInt64(nt.Sent)
			recv, hasRecv := parseFlexInt64(nt.Recv)
			if hasSent {
				s.NetTraffic.Sent = sent
			}
			if hasRecv {
				s.NetTraffic.Recv = recv
			}
			s.HasNetTraffic = hasSent || hasRecv
		}
	}

	if trimmed := bytes.TrimSpace(raw.NetIO); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var nio struct {
			Up   json.RawMessage `json:"up"`
			Down json.RawMessage `json:"down"`
		}
		if err := json.Unmarshal(trimmed, &nio); err == nil {
			if up, ok := parseFlexInt64(nio.Up); ok {
				s.NetIO.Up = up
			}
			if down, ok := parseFlexInt64(nio.Down); ok {
				s.NetIO.Down = down
			}
		}
	}
	return nil
}

const maxSafeFloat64Int64 = float64(1 << 63) // 9223372036854775808.0; anything >= overflows int64

func parseFlexInt64(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var i int64
	if err := json.Unmarshal(trimmed, &i); err == nil {
		if i < 0 {
			i = 0
		}
		return i, true
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil {
		if math.IsNaN(f) || math.IsInf(f, 0) || f >= maxSafeFloat64Int64 {
			return 0, false
		}
		if f < 0 {
			f = 0
		}
		return int64(math.Round(f)), true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			if i < 0 {
				i = 0
			}
			return i, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f < maxSafeFloat64Int64 {
			if f < 0 {
				f = 0
			}
			return int64(math.Round(f)), true
		}
	}
	return 0, false
}

// GetServerStatus queries GET /panel/api/server/status for host-level NIC counters.
func (c *Client) GetServerStatus(ctx context.Context) (*ServerStatus, error) {
	env, err := c.doJSON(ctx, http.MethodGet, "/panel/api/server/status", nil)
	if err != nil {
		return nil, err
	}
	if !env.Success {
		return nil, fmt.Errorf("%w: %s", ErrAPIError, env.Msg)
	}
	trimmed := bytes.TrimSpace(env.Obj)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return &ServerStatus{}, nil
	}
	var st ServerStatus
	if err := json.Unmarshal(trimmed, &st); err != nil {
		return nil, fmt.Errorf("parse server status: %w", err)
	}
	return &st, nil
}
