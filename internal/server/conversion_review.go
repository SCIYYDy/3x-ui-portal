package server

import (
	"crypto/sha256"
	"encoding/json"
	"net/url"
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
	"github.com/google/uuid"
)

const staleConversion = "转换预览已失效，请重新预览"

func isLegacyConversion(plan model.Plan, req adminPlanRequest) bool {
	return len(plan.NodeIDs) == 0 && len(plan.InboundBindings) > 0 && req.NodeIDs != nil && len(*req.NodeIDs) > 0
}

type conversionCatalogSnapshot struct {
	CatalogVersion int64
	PoolVersion    int64
	Nodes          map[int]xui.ParsedNode
	Listeners      map[int]string
	PublicHost     string
	PanelHost      string
	inbounds       map[int]xui.Inbound
	settings       model.SiteSettings
}

// Capture the same input used by ExpandPlanNodes. Ignore live counters and unrelated clients.
func (c *conversionCatalogSnapshot) capture(cat, pool int64, ids []int, inbounds []xui.Inbound, settings model.SiteSettings) {
	c.CatalogVersion, c.PoolVersion = cat, pool
	c.settings = settings
	c.PublicHost = settings.DefaultPublicHost
	if panel, err := url.Parse(settings.XUI.BaseURL); err == nil {
		c.PanelHost = panel.Hostname()
	}
	c.Listeners = make(map[int]string, len(ids))
	c.Nodes = make(map[int]xui.ParsedNode, len(ids))
	byID := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		byID[in.ID] = in
	}
	c.inbounds = byID
	for _, id := range ids {
		c.Listeners[id] = byID[id].Listen
		node := xui.ParseInboundNode(byID[id], nil, "", "", "", "")
		node.SettingsClients = 0
		node.Password, node.Flow = "", ""
		c.Nodes[id] = node
	}
}

func (c *conversionCatalogSnapshot) digest(before, after model.Plan, users []model.User, overrides map[int64]store.UserQuotaOverride, pending *store.PlanSyncState) ([32]byte, error) {
	ids := make([]int64, len(users))
	for i, u := range users {
		ids[i] = u.ID
	}
	// Only fixed JSON-compatible model types are included. The digest stays in memory.
	data, err := json.Marshal([]any{before, after, c, ids, overrides, pending})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(data), nil
}

type conversionReview struct {
	digest  [32]byte
	expires time.Time
}

type conversionReviewCache struct {
	mu      sync.Mutex
	entries map[string]conversionReview
}

func (c *conversionReviewCache) add(now time.Time, digest [32]byte) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]conversionReview)
	}
	var oldest string
	for id, review := range c.entries {
		if !review.expires.After(now) {
			delete(c.entries, id)
		} else if oldest == "" || review.expires.Before(c.entries[oldest].expires) {
			oldest = id
		}
	}
	if len(c.entries) >= 256 {
		delete(c.entries, oldest)
	}
	id := uuid.NewString()
	c.entries[id] = conversionReview{digest: digest, expires: now.Add(5 * time.Minute)}
	return id
}

func (c *conversionReviewCache) take(id string, now time.Time) (conversionReview, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	review, ok := c.entries[id]
	delete(c.entries, id)
	return review, ok && now.Before(review.expires)
}
