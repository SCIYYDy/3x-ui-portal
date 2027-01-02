package nodecatalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
	"github.com/google/uuid"
)

var (
	ErrPoolPreviewStale = errors.New("预览已失效，请重新预览")
	ErrPoolFetch        = errors.New("来源拉取失败")
)

type PoolAction struct {
	Revision        *int64  `json:"revision"`
	Action          string  `json:"action"`
	AddressesText   string  `json:"addresses_text"`
	Address         string  `json:"address"`
	Enabled         *bool   `json:"enabled"`
	DefaultCFDomain string  `json:"default_cf_domain"`
	SourceURL       *string `json:"source_url"`
	AutoRefresh     *bool   `json:"auto_refresh"`
	IntervalHours   *int    `json:"interval_hours"`
}

type InvalidLine struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}
type AddressDiff struct {
	Added      []string      `json:"added"`
	Removed    []string      `json:"removed"`
	Duplicates []string      `json:"duplicates"`
	Invalid    []InvalidLine `json:"invalid"`
}
type MemberImpact struct {
	Members     int `json:"members"`
	BeforeNodes int `json:"before_nodes"`
	AfterNodes  int `json:"after_nodes"`
}
type PlanImpact struct {
	PublishedBeforeNodes *int           `json:"published_before_nodes,omitempty"`
	MemberGroups         []MemberImpact `json:"member_groups,omitempty"`
	TotalMembers         int            `json:"total_members,omitempty"`
	PublishedAffected    bool           `json:"published_affected,omitempty"`
	PlanID               int64          `json:"plan_id"`
	Name                 string         `json:"name"`
	BeforeNodes          int            `json:"before_nodes"`
	AfterNodes           int            `json:"after_nodes"`
}
type PoolReview struct {
	PreviewID        string       `json:"preview_id,omitempty"`
	Pool             PoolView     `json:"pool"`
	AffectedInbounds int          `json:"affected_inbounds"`
	AffectedPlans    int          `json:"affected_plans"`
	Plans            []PlanImpact `json:"plans"`
	Diff             AddressDiff  `json:"diff"`
}
type poolTicket struct {
	next     model.CFPool
	diff     AddressDiff
	snapshot [sha256.Size]byte
	expires  time.Time
}

func configureSource(p *model.CFPool, a PoolAction) error {
	if a.SourceURL != nil {
		url := strings.TrimSpace(*a.SourceURL)
		if url != "" {
			if err := ValidateCFPoolSourceURL(url); err != nil {
				return err
			}
		}
		if url != p.SourceURL {
			p.SourceURL = url
			p.SourceVersion++
			p.LastSuccessAt = nil
			p.LastError = ""
		}
	}
	if a.AutoRefresh != nil {
		p.AutoRefresh = *a.AutoRefresh
	}
	if a.IntervalHours != nil {
		p.IntervalHours = *a.IntervalHours
	}
	if p.IntervalHours < model.MinCFPoolIntervalHours || p.IntervalHours > model.MaxCFPoolIntervalHours {
		return errors.New("定时刷新间隔必须为 1 到 168 小时")
	}
	if p.AutoRefresh && p.SourceURL == "" {
		return errors.New("开启定时刷新前请填写来源 URL")
	}
	return nil
}

func addManual(p *model.CFPool, input string, diff *AddressDiff) error {
	if len(input) > MaxCFPoolFetchBytes {
		return errors.New("手动地址清单超过 256 KiB")
	}
	seen := map[string]bool{}
	for i, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		address, err := ValidateCFAddress(line)
		if err == nil && p.AddressState[address] == model.CFAddressDeleted {
			err = errors.New("地址已删除，请使用恢复操作")
		}
		if err != nil {
			diff.Invalid = append(diff.Invalid, InvalidLine{i + 1, err.Error()})
			continue
		}
		if seen[address] || slices.Contains(p.ManualAddresses, address) {
			diff.Duplicates = append(diff.Duplicates, address)
		} else {
			p.ManualAddresses = append(p.ManualAddresses, address)
		}
		seen[address] = true
		if len(seen) > model.MaxCFPoolAddresses {
			return ErrTooManyAddresses
		}
	}
	if len(diff.Invalid) > 0 {
		return errors.New("含无效地址，本批未导入")
	}
	if len(seen) == 0 {
		return errors.New("请至少输入一个地址")
	}
	return nil
}

func changeEntry(p *model.CFPool, a PoolAction) error {
	address, err := ValidateCFAddress(a.Address)
	if err != nil {
		return err
	}
	deleted := p.AddressState[address] == model.CFAddressDeleted
	if a.Action == "restore" {
		if !deleted {
			return errors.New("仅已删除地址可恢复")
		}
		delete(p.AddressState, address)
		if !slices.Contains(p.ManualAddresses, address) {
			p.ManualAddresses = append(p.ManualAddresses, address)
		}
		return nil
	}
	if deleted || (!slices.Contains(p.ManualAddresses, address) && !slices.Contains(p.RemoteAddresses, address)) {
		return errors.New("地址不存在或已删除")
	}
	if a.Action == "delete" {
		p.AddressState[address] = model.CFAddressDeleted
		return nil
	}
	if a.Enabled == nil {
		return errors.New("缺少 enabled")
	}
	if *a.Enabled {
		delete(p.AddressState, address)
	} else {
		p.AddressState[address] = model.CFAddressDisabled
	}
	return nil
}

func validatePoolAvailability(p model.CFPool, cat model.NodeCatalog, plans []model.Plan, inbounds []xui.Inbound, known bool) error {
	live := 0
	for _, e := range p.Entries() {
		if !e.Deleted {
			live++
		}
	}
	if live > model.MaxCFPoolAddresses {
		return ErrTooManyAddresses
	}
	if len(p.EffectiveAddresses()) == 0 {
		nodes, refs := CountPoolReferences(cat, plans, inbounds, known)
		if nodes > 0 || refs > 0 {
			return ErrPoolReferenced
		}
	}
	return nil
}

func (m *Manager) prepareAction(ctx context.Context, p model.CFPool, a PoolAction, diff *AddressDiff) (model.CFPool, error) {
	p.AddressState = maps.Clone(p.AddressState)
	if p.AddressState == nil {
		p.AddressState = map[string]string{}
	}
	p.ManualAddresses = slices.Clone(p.ManualAddresses)
	switch a.Action {
	case "add":
		if err := addManual(&p, a.AddressesText, diff); err != nil {
			return p, err
		}
	case "delete", "toggle", "restore":
		if err := changeEntry(&p, a); err != nil {
			return p, err
		}
	case "default_domain":
		domain, err := ValidateDomainHost(a.DefaultCFDomain, "CF 默认域名")
		if err != nil {
			return p, err
		}
		p.DefaultCFDomain = domain
	case "source", "refresh":
		if err := configureSource(&p, a); err != nil {
			return p, err
		}
		if a.Action == "refresh" {
			if p.SourceURL == "" {
				return p, ErrInvalidSourceURL
			}
			raw, err := m.fetchCFSource(ctx, p.SourceURL)
			if err != nil {
				return p, fmt.Errorf("%w: %w", ErrPoolFetch, err)
			}
			list, err := parseRemoteCFAddresses(raw, diff)
			if err != nil {
				if len(diff.Invalid) == 0 {
					diff.Invalid = append(diff.Invalid, InvalidLine{1, err.Error()})
				}
				return p, fmt.Errorf("%w: %w", ErrPoolFetch, err)
			}
			p.RemoteAddresses = list
			ts := m.now()
			p.LastSuccessAt = &ts
			p.LastError = ""
			// A previously started scheduled fetch may not replace these approved bytes.
			p.SourceVersion++
		}
	default:
		return p, errors.New("未知的地址池操作")
	}
	return p, nil
}

func difference(left, right []string) []string {
	out := []string{}
	for _, s := range left {
		if !slices.Contains(right, s) {
			out = append(out, s)
		}
	}
	return out
}

// reviewPool runs on a consistent database snapshot. Fingerprint the actual subscription
// parameters and plan rows, not mutable XUI traffic counters or client secrets.
func reviewPool(before, next model.CFPool, cat model.NodeCatalog, rows []store.PlanRowSnapshot, inbounds []xui.Inbound, known bool, diff AddressDiff) (PoolReview, []store.PlanProjectionUpdate, [sha256.Size]byte, error) {
	review := PoolReview{Diff: diff, Plans: []PlanImpact{}}
	var digest [sha256.Size]byte
	var updates []store.PlanProjectionUpdate
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode([]int64{before.Revision, cat.Version})
	plans := store.CatalogReferencePlans(rows)
	oldAddr, newAddr := before.EffectiveAddresses(), next.EffectiveAddresses()
	if err := validatePoolAvailability(next, cat, plans, inbounds, known); err != nil && !(errors.Is(err, ErrPoolReferenced) && len(oldAddr) == 0) {
		return review, nil, digest, err
	}
	review.Diff.Added = difference(newAddr, oldAddr)
	review.Diff.Removed = difference(oldAddr, newAddr)
	review.Pool = BuildPoolView(next, cat, plans, inbounds, known)

	oldNodes := BuildSnapshot(inbounds, known, cat, before, plans).Nodes
	newNodes := BuildSnapshot(inbounds, known, cat, next, plans).Nodes
	for i, old := range oldNodes {
		_ = enc.Encode(old)
		_ = enc.Encode(newNodes[i])
		if !bindingsSliceEqual(old.Bindings, newNodes[i].Bindings) {
			review.AffectedInbounds++
		}
	}
	compare := func(ids []int) (old, after []model.PlanInboundBinding, err error) {
		if len(ids) == 0 {
			return nil, nil, nil
		}
		if !known {
			return nil, nil, errors.New("缺少 3x-ui 快照，无法计算套餐影响")
		}
		old, err = ExpandPlanNodes(ids, cat, before, inbounds, false)
		if err != nil {
			return nil, nil, err
		}
		after, err = ExpandPlanNodes(ids, cat, next, inbounds, false)
		return
	}
	for _, row := range rows {
		p := row.Plan
		impact := PlanImpact{PlanID: p.ID, Name: p.Name}
		// Only the published selection owns a writable materialized projection.
		// A checkpoint selection is expanded for display and validation only.
		old, after, err := compare(p.NodeIDs)
		if err != nil {
			return review, nil, digest, err
		}
		if len(p.NodeIDs) > 0 {
			_ = enc.Encode([]any{p.ID, row.RawUpdatedAt, row.RawNodeIDsJSON, row.RawInboundBindJSON})
		}
		if !bindingsSliceEqual(old, after) {
			impact.PublishedAffected = true
			impact.BeforeNodes, impact.AfterNodes = len(old), len(after)
			updates = append(updates, store.PlanProjectionUpdate{PlanID: p.ID, ExpectedNodeIDsJSON: row.RawNodeIDsJSON, ExpectedBindJSON: row.RawInboundBindJSON, ExpectedUpdatedAt: row.RawUpdatedAt, NewBindings: after})
		}
		for _, scope := range row.MemberScopes {
			impact.TotalMembers += len(scope.MemberIDs)
			prev, nextBindings, err := compare(scope.NodeIDs)
			if err != nil {
				return review, nil, digest, err
			}
			if bindingsSliceEqual(prev, nextBindings) {
				continue
			}
			if !impact.PublishedAffected && len(impact.MemberGroups) == 0 {
				impact.BeforeNodes, impact.AfterNodes = len(prev), len(nextBindings)
			}
			impact.MemberGroups = append(impact.MemberGroups, MemberImpact{Members: len(scope.MemberIDs), BeforeNodes: len(prev), AfterNodes: len(nextBindings)})
			_ = enc.Encode([]any{p.ID, scope.MemberIDs, scope.NodeIDs, prev, nextBindings})
		}
		if impact.PublishedAffected || len(impact.MemberGroups) > 0 {
			if impact.TotalMembers > 0 {
				publishedCount := len(old)
				if len(p.NodeIDs) == 0 {
					publishedCount = len(legacyBindingsForInbounds(p.InboundBindings, inbounds, known))
				}
				impact.PublishedBeforeNodes = &publishedCount
			}
			review.Plans = append(review.Plans, impact)
			_ = enc.Encode(impact)
		}
	}
	review.AffectedPlans = len(review.Plans)
	copy(digest[:], h.Sum(nil))
	return review, updates, digest, nil
}

func (m *Manager) PreviewPool(ctx context.Context, a PoolAction, inbounds []xui.Inbound, known bool) (PoolReview, error) {
	diff := AddressDiff{Added: []string{}, Removed: []string{}, Duplicates: []string{}, Invalid: []InvalidLine{}}
	result := PoolReview{Diff: diff}
	p, err := m.store.GetCFPool(ctx)
	if err != nil {
		return result, err
	}
	if a.Revision == nil {
		return result, errors.New("缺少 revision")
	}
	if *a.Revision != p.Revision {
		return result, ErrPoolPreviewStale
	}
	next, err := m.prepareAction(ctx, p, a, &diff)
	result.Diff = diff
	if err != nil {
		return result, err
	}
	var digest [sha256.Size]byte
	err = m.store.WithPoolSnapshot(ctx, m.now(), func(current model.CFPool, cat model.NodeCatalog, rows []store.PlanRowSnapshot) (*model.CFPool, []store.PlanProjectionUpdate, error) {
		if current.Revision != p.Revision {
			return nil, nil, ErrPoolPreviewStale
		}
		var err error
		result, _, digest, err = reviewPool(current, next, cat, rows, inbounds, known, diff)
		return nil, nil, err
	})
	if err != nil {
		return result, err
	}
	m.previewsMu.Lock()
	defer m.previewsMu.Unlock()
	now := m.now()
	if m.previews == nil {
		m.previews = map[string]poolTicket{}
	}
	for k, prev := range m.previews {
		if !now.Before(prev.expires) {
			delete(m.previews, k)
		}
	}
	if len(m.previews) >= 128 {
		return result, ErrRateLimited
	}
	id := uuid.NewString()
	m.previews[id] = poolTicket{next, diff, digest, now.Add(5 * time.Minute)}
	result.PreviewID = id
	return result, nil
}

func (m *Manager) ApplyPool(ctx context.Context, id string, inbounds []xui.Inbound, known bool) (PoolReview, error) {
	m.previewsMu.Lock()
	t, ok := m.previews[id]
	delete(m.previews, id)
	m.previewsMu.Unlock()
	var result PoolReview
	if !ok || !m.now().Before(t.expires) {
		return result, ErrPoolPreviewStale
	}
	err := m.store.WithPoolSnapshot(ctx, m.now(), func(current model.CFPool, cat model.NodeCatalog, rows []store.PlanRowSnapshot) (*model.CFPool, []store.PlanProjectionUpdate, error) {
		next := t.next
		if current.Revision != next.Revision {
			return nil, nil, ErrPoolPreviewStale
		}
		review, updates, snapshot, err := reviewPool(current, next, cat, rows, inbounds, known, t.diff)
		if err != nil {
			return nil, nil, err
		}
		if snapshot != t.snapshot {
			return nil, nil, ErrPoolPreviewStale
		}
		if !slices.Equal(current.EffectiveAddresses(), next.EffectiveAddresses()) || current.DefaultCFDomain != next.DefaultCFDomain {
			next.Version++
		}
		next.Revision++
		result = review
		result.Pool.Revision = next.Revision
		return &next, updates, nil
	})
	if err == nil {
		m.notifyChanged()
		result.Pool = m.attachProjectionStatus(ctx, result.Pool)
	}
	return result, err
}
