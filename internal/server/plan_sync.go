package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// PlanEditPreview is the read-only response for POST /api/admin/plans/{id}/preview.
type PlanEditPreview struct {
	BeforeRoutes        []nodecatalog.Route        `json:"before_routes"`
	AfterRoutes         []nodecatalog.Route        `json:"after_routes"`
	ConversionPreviewID string                     `json:"conversion_preview_id,omitempty"`
	BeforeNodes         int                        `json:"before_nodes"`
	AfterNodes          int                        `json:"after_nodes"`
	BeforeBindings      []model.PlanInboundBinding `json:"before_bindings"`
	AfterBindings       []model.PlanInboundBinding `json:"after_bindings"`
	AffectedUsers       int                        `json:"affected_users"`
	OverQuotaUsers      int                        `json:"over_quota_users"`
	AddedInboundIDs     []int                      `json:"added_inbound_ids"`
	RemovedInboundIDs   []int                      `json:"removed_inbound_ids"`
	Warnings            []string                   `json:"warnings"`
}

// PlanSyncUserFailure describes a per-user failure during multi-user plan synchronization.
type PlanSyncUserFailure struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Error    string `json:"error"`
}

// PlanSyncSummary reports the member synchronization outcome returned by PUT /api/admin/plans/{id}.
type PlanSyncSummary struct {
	Status            string                `json:"status"` // "succeeded" | "partial_failure" | "failed"
	Retryable         bool                  `json:"retryable,omitempty"`
	CheckpointError   string                `json:"checkpoint_error,omitempty"`
	AffectedUsers     int                   `json:"affected_users"`
	SyncedUsers       int                   `json:"synced_users"`
	FailedUsers       int                   `json:"failed_users"`
	PendingUsers      int                   `json:"pending_users"`
	OverQuotaUsers    int                   `json:"over_quota_users"`
	AddedInboundIDs   []int                 `json:"added_inbound_ids"`
	RemovedInboundIDs []int                 `json:"removed_inbound_ids"`
	Warnings          []string              `json:"warnings,omitempty"`
	Failures          []PlanSyncUserFailure `json:"failures,omitempty"`
}

// durableDBContext returns a bounded context detached from HTTP request cancellation so local
// SQLite writes that record already-executed 3x-ui side effects or sync checkpoints cannot be
// silently aborted by a client disconnect.
func durableDBContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	return context.WithTimeout(base, 15*time.Second)
}

// resolvePlanFromRequest is the single shared plan-parsing entry point for both
// POST /api/admin/plans/{id}/preview and PUT /api/admin/plans/{id}.
// It delegates to s.buildPlanFromRequest so both paths share the exact same
// authoritative catalog node_ids expansion and legacy inbound_bindings validation.
func (s *Server) resolvePlanFromRequest(ctx context.Context, req adminPlanRequest, existing *model.Plan) (model.Plan, error) {
	p, err := s.buildPlanFromRequest(ctx, req, existing)
	if err != nil {
		return model.Plan{}, err
	}
	if err := validatePlanInboundBindings(p.InboundBindings); err != nil {
		return model.Plan{}, err
	}
	return p, nil
}

func validatePlanInboundBindings(bindings []model.PlanInboundBinding) error {
	for _, b := range bindings {
		if b.InboundID <= 0 {
			return errors.New("绑定的 3x-ui 入站 ID 必须为正整数")
		}
		if b.PublicPort < 0 || b.PublicPort > 65535 {
			return errors.New("对外端口覆盖必须在 0-65535 之间")
		}
		switch strings.TrimSpace(b.TLSOverride) {
		case "", "tls", "none":
		default:
			return errors.New("TLS 覆盖仅支持留空、tls 或 none")
		}
	}
	return nil
}

func (s *Server) effectivePlanForUser(ctx context.Context, u model.User, plan model.Plan) (model.Plan, *store.PlanSyncState, error) {
	pending, err := s.store.GetPlanSyncState(ctx, plan.ID)
	if err != nil {
		return model.Plan{}, nil, err
	}
	return syncer.EffectivePlanForUser(u, plan, pending), pending, nil
}

type userPlanEditOutcome struct {
	Updated               model.User
	EffectiveOldPlan      model.Plan
	HasCustomTraffic      bool
	HasCustomDevice       bool
	PersistCustomTraffic  bool
	PersistCustomDevice   bool
	TrafficLimitChanged   bool
	DeviceLimitChanged    bool
	ResetCycleChanged     bool
	RateChanged           bool
	InboundDiff           syncer.PlanInboundDiff
	OverQuota             bool
	WillBecomeOverQuota   bool
	WillRecoverFromQuota  bool
	DeviceCountExceedsNew bool
	Settled               bool
	NeedsUserUpdate       bool
	NeedsXUIReconcile     bool
}

func computeUserPlanEditOutcome(
	u model.User,
	effectiveOldPlan, targetPlan model.Plan,
	override store.UserQuotaOverride,
	snap *syncer.PlanSyncSnapshot,
	now time.Time,
) userPlanEditOutcome {
	diff := syncer.DiffPlanInbounds(effectiveOldPlan.InboundBindings, targetPlan.InboundBindings)
	oldRateX10 := effectiveOldPlan.TrafficRateX10()
	newRateX10 := targetPlan.TrafficRateX10()
	rateChanged := oldRateX10 != newRateX10

	oldCycle := syncer.NormalizeResetCycle(effectiveOldPlan.ResetCycle)
	newCycle := syncer.NormalizeResetCycle(targetPlan.ResetCycle)
	resetCycleChanged := oldCycle != newCycle

	oldLimitBytes := effectiveOldPlan.TrafficLimitBytes()
	newLimitBytes := targetPlan.TrafficLimitBytes()
	planTrafficLimitChanged := oldLimitBytes != newLimitBytes
	planDeviceLimitChanged := effectiveOldPlan.DeviceLimit != targetPlan.DeviceLimit

	hasCustomTraffic := override.CustomTrafficLimit || u.TrafficLimitBytes != oldLimitBytes
	hasCustomDevice := override.CustomDeviceLimit || u.DeviceLimit != effectiveOldPlan.DeviceLimit

	updated := u
	trafficLimitChanged := false
	if !hasCustomTraffic && planTrafficLimitChanged {
		updated.TrafficLimitBytes = newLimitBytes
		trafficLimitChanged = updated.TrafficLimitBytes != u.TrafficLimitBytes
	}

	deviceLimitChanged := false
	if !hasCustomDevice && planDeviceLimitChanged {
		updated.DeviceLimit = targetPlan.DeviceLimit
		deviceLimitChanged = updated.DeviceLimit != u.DeviceLimit
	}

	if resetCycleChanged {
		updated.NextResetAt = model.ComputeNextReset(now, newCycle)
	}

	// Settle unsynced raw traffic at effectiveOldPlan's multiplier before changing rate, inbounds, or traffic quota.
	settled := false
	shouldSettle := rateChanged || diff.HasInboundSetChange() || trafficLimitChanged
	if shouldSettle && snap != nil && snap.XUIConfigured && len(effectiveOldPlan.InboundBindings) > 0 {
		sUp, sDown, sUsed, _, _, ok := syncer.EstimateSettledTraffic(u, effectiveOldPlan, snap)
		if ok {
			updated.TrafficUpBytes = sUp
			updated.TrafficDownBytes = sDown
			updated.TrafficUsedBytes = sUsed
			settled = true
		}
	}

	isExpired := updated.ExpiresAt != nil && !now.Before(*updated.ExpiresAt)
	isExceeded := updated.TrafficLimitBytes > 0 && updated.TrafficUsedBytes >= updated.TrafficLimitBytes

	willBecomeOverQuota := false
	willRecoverFromQuota := false
	switch u.Status {
	case model.UserStatusDisabled:
		// Never accidentally recover manually disabled members.
		updated.Status = model.UserStatusDisabled
	case model.UserStatusExpired:
		// Plan edits never modify existing expires_at; never accidentally recover expired members.
		updated.Status = model.UserStatusExpired
	case model.UserStatusActive:
		if isExpired {
			updated.Status = model.UserStatusExpired
		} else if isExceeded {
			updated.Status = model.UserStatusTrafficExceeded
			willBecomeOverQuota = true
		}
	case model.UserStatusTrafficExceeded:
		if isExpired {
			updated.Status = model.UserStatusExpired
		} else if !isExceeded {
			updated.Status = model.UserStatusActive
			willRecoverFromQuota = true
		}
	}

	statusChanged := updated.Status != u.Status
	enableChanged := (u.Status == model.UserStatusActive) != (updated.Status == model.UserStatusActive)
	hasAnyInbound := len(diff.OldUnique) > 0 || len(diff.NewUnique) > 0

	needsXUI := hasAnyInbound && (diff.HasClientRelevantChange() ||
		deviceLimitChanged ||
		enableChanged ||
		(rateChanged && len(diff.OldUnique) > 0) ||
		(trafficLimitChanged && len(diff.OldUnique) > 0))

	needsUserUpdate := trafficLimitChanged ||
		deviceLimitChanged ||
		resetCycleChanged ||
		statusChanged ||
		settled ||
		diff.HasInboundSetChange()

	return userPlanEditOutcome{
		Updated:               updated,
		EffectiveOldPlan:      effectiveOldPlan,
		HasCustomTraffic:      hasCustomTraffic,
		HasCustomDevice:       hasCustomDevice,
		PersistCustomTraffic:  hasCustomTraffic && !override.CustomTrafficLimit,
		PersistCustomDevice:   hasCustomDevice && !override.CustomDeviceLimit,
		TrafficLimitChanged:   trafficLimitChanged,
		DeviceLimitChanged:    deviceLimitChanged,
		ResetCycleChanged:     resetCycleChanged,
		RateChanged:           rateChanged,
		InboundDiff:           diff,
		OverQuota:             isExceeded,
		WillBecomeOverQuota:   willBecomeOverQuota,
		WillRecoverFromQuota:  willRecoverFromQuota,
		DeviceCountExceedsNew: updated.DeviceLimit > 0 && u.DeviceCount > updated.DeviceLimit,
		Settled:               settled,
		NeedsUserUpdate:       needsUserUpdate,
		NeedsXUIReconcile:     needsXUI,
	}
}

func formatInboundIDList(ids []int) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, "#"+strconv.Itoa(id))
	}
	return strings.Join(parts, "、")
}

func resetCycleHumanLabel(cycle string) string {
	switch syncer.NormalizeResetCycle(cycle) {
	case model.ResetCycleMonthly:
		return "每月 1 日"
	case model.ResetCycleEvery30d:
		return "每 30 天"
	case model.ResetCycleNone:
		return "不自动重置"
	default:
		return cycle
	}
}

func cloneBindings(in []model.PlanInboundBinding) []model.PlanInboundBinding {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.PlanInboundBinding, len(in))
	copy(out, in)
	return out
}

func mergeResidualBindings(existing, added []model.PlanInboundBinding) []model.PlanInboundBinding {
	seen := make(map[int]bool, len(existing)+len(added))
	out := make([]model.PlanInboundBinding, 0, len(existing)+len(added))
	for _, b := range existing {
		if b.InboundID <= 0 || seen[b.InboundID] {
			continue
		}
		seen[b.InboundID] = true
		out = append(out, b)
	}
	for _, b := range added {
		if b.InboundID <= 0 || seen[b.InboundID] {
			continue
		}
		seen[b.InboundID] = true
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InboundID < out[j].InboundID })
	return out
}

func removeResidualInboundIDs(existing []model.PlanInboundBinding, removeIDs map[int]bool) []model.PlanInboundBinding {
	if len(existing) == 0 || len(removeIDs) == 0 {
		return existing
	}
	out := make([]model.PlanInboundBinding, 0, len(existing))
	for _, b := range existing {
		if removeIDs[b.InboundID] {
			continue
		}
		out = append(out, b)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func residualBindingsNotInTarget(residuals []model.PlanInboundBinding, targetUnique map[int]model.PlanInboundBinding) []model.PlanInboundBinding {
	if len(residuals) == 0 {
		return nil
	}
	out := make([]model.PlanInboundBinding, 0, len(residuals))
	for _, b := range residuals {
		if _, inTarget := targetUnique[b.InboundID]; inTarget {
			continue
		}
		out = append(out, b)
	}
	return out
}

func (s *Server) handleAdminPreviewPlan(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的套餐 ID")
		return
	}

	var req adminPlanRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	ctx := r.Context()
	existing, err := s.store.GetPlan(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "套餐不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取套餐失败")
		return
	}

	req.preview = true
	if isLegacyConversion(existing, req) {
		req.conversion = &conversionCatalogSnapshot{}
	}
	targetPlan, err := s.resolvePlanFromRequest(ctx, req, &existing)
	if err != nil {
		s.writePlanBuildError(w, err)
		return
	}
	targetPlan.ID = id
	targetPlan.Name = strings.TrimSpace(targetPlan.Name)
	targetPlan.ResetCycle = syncer.NormalizeResetCycle(targetPlan.ResetCycle)

	if nameConflict, err := s.store.PlanNameExistsExcludingID(ctx, targetPlan.Name, id); err != nil {
		writeError(w, http.StatusInternalServerError, "校验套餐名称失败")
		return
	} else if nameConflict {
		writeError(w, http.StatusConflict, "同名套餐已存在")
		return
	}

	users, err := s.store.ListUsersByPlanID(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询绑定成员失败")
		return
	}
	overrides, err := s.store.ListUserQuotaOverridesByPlanID(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询成员自定义配额失败")
		return
	}
	pending, err := s.store.GetPlanSyncState(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询套餐同步状态失败")
		return
	}

	basePlan := existing
	if pending != nil {
		basePlan = pending.BasePlan
	}
	topDiff := syncer.DiffPlanInbounds(basePlan.InboundBindings, targetPlan.InboundBindings)

	preview := PlanEditPreview{
		BeforeBindings: basePlan.InboundBindings, AfterBindings: targetPlan.InboundBindings,
		BeforeNodes: len(basePlan.InboundBindings), AfterNodes: len(targetPlan.InboundBindings),
		AffectedUsers:     len(users),
		OverQuotaUsers:    0,
		AddedInboundIDs:   topDiff.AddedInboundIDs,
		RemovedInboundIDs: topDiff.RemovedInboundIDs,
		Warnings:          []string{},
	}

	// Optional read-only 3x-ui snapshot to estimate settled traffic and validate target inbounds.
	var snap *syncer.PlanSyncSnapshot
	var snapErr error
	if len(users) > 0 || len(topDiff.AddedInboundIDs) > 0 || len(topDiff.RetainedInboundIDs) > 0 || len(topDiff.RemovedInboundIDs) > 0 {
		snap, snapErr = s.syncer.LoadPlanSyncSnapshot(ctx)
	}
	var origins map[int]xui.Inbound
	var settings model.SiteSettings
	if req.conversion != nil {
		origins, settings = req.conversion.inbounds, req.conversion.settings
	} else if snap != nil && snap.XUIConfigured {
		origins = snap.InboundMap
		settings, err = s.store.GetSiteSettings(ctx)
		if err != nil {
			writeError(w, 500, "读取站点配置失败")
			return
		}
	}
	// Stored catalog projections can lag live inbound changes. Both sides of a
	// regular plan review must describe the routes a refresh returns now.
	if req.conversion == nil && origins != nil && (len(basePlan.NodeIDs) > 0 || len(targetPlan.NodeIDs) > 0) {
		cat, err := s.store.GetNodeCatalog(ctx)
		if err != nil {
			writeError(w, 500, "读取节点目录失败")
			return
		}
		pool, err := s.store.GetCFPool(ctx)
		if err != nil {
			writeError(w, 500, "读取地址池失败")
			return
		}
		inbounds := make([]xui.Inbound, 0, len(origins))
		for _, in := range origins {
			inbounds = append(inbounds, in)
		}
		if len(basePlan.NodeIDs) > 0 {
			preview.BeforeBindings, err = nodecatalog.ExpandPlanNodes(basePlan.NodeIDs, cat, pool, inbounds, false)
			if err != nil {
				s.writePlanBuildError(w, err)
				return
			}
			preview.BeforeNodes = len(preview.BeforeBindings)
		}
		if len(targetPlan.NodeIDs) > 0 {
			preview.AfterBindings, err = nodecatalog.ExpandPlanNodes(targetPlan.NodeIDs, cat, pool, inbounds, true)
			if err != nil {
				s.writePlanBuildError(w, err)
				return
			}
			preview.AfterNodes = len(preview.AfterBindings)
		}
	}

	routes := func(bindings []model.PlanInboundBinding) []nodecatalog.Route {
		result := make([]nodecatalog.Route, 0, len(bindings))
		for _, b := range bindings {
			if in, ok := origins[b.InboundID]; ok {
				result = append(result, nodecatalog.DescribeRoute(in, b, settings))
			}
		}
		return result
	}
	preview.BeforeRoutes, preview.AfterRoutes = routes(preview.BeforeBindings), routes(preview.AfterBindings)
	if snapErr != nil {
		preview.Warnings = append(preview.Warnings, fmt.Sprintf("当前无法连接 3x-ui（%v），超限人数仅按已同步流量估算，且保存时可能同步失败", snapErr))
	} else if snap != nil && !snap.XUIConfigured && len(users) > 0 && topDiff.HasClientRelevantChange() {
		preview.Warnings = append(preview.Warnings, "当前未配置 3x-ui 连接，保存时将无法为绑定成员同步入站客户端变更")
	}

	if snap != nil && snap.XUIConfigured {
		var missingAdded []int
		var disabledAdded []int
		for _, inID := range topDiff.AddedInboundIDs {
			in, ok := snap.InboundMap[inID]
			if !ok {
				missingAdded = append(missingAdded, inID)
			} else if !in.Enable {
				disabledAdded = append(disabledAdded, inID)
			}
		}
		if len(missingAdded) > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("新增入站 %s 在 3x-ui 中不存在，保存将被阻止，请核对入站配置", formatInboundIDList(missingAdded)))
		}
		if len(disabledAdded) > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("新增入站 %s 在 3x-ui 中处于禁用状态，订阅暂不会下发该节点", formatInboundIDList(disabledAdded)))
		}

		var missingRetained []int
		for _, inID := range topDiff.RetainedInboundIDs {
			if _, ok := snap.InboundMap[inID]; !ok {
				missingRetained = append(missingRetained, inID)
			}
		}
		if len(missingRetained) > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("原套餐绑定的入站 %s 在 3x-ui 中已不存在，建议从套餐中移除", formatInboundIDList(missingRetained)))
		}
	}

	if pending != nil {
		progressedSet := make(map[int64]bool)
		for _, uid := range pending.SyncedUserIDs {
			progressedSet[uid] = true
		}
		for uid := range pending.UserPlans {
			progressedSet[uid] = true
		}
		if len(progressedSet) > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("该套餐存在上次未完成的同步记录（已处理 %d 人），本次保存将继续同步剩余成员以恢复一致", len(progressedSet)))
		} else {
			preview.Warnings = append(preview.Warnings, "该套餐存在上次未完成的同步记录（含待清理的残留或中途状态），本次保存将继续同步或清理以恢复一致")
		}
	}

	now := s.nowFunc()
	var (
		willDisableOverQuota int
		willRecoverQuota     int
		customTrafficCount   int
		customDeviceCount    int
		deviceExceedCount    int
		disabledOrExpCount   int
	)
	for _, u := range users {
		effOld := syncer.EffectivePlanForUser(u, basePlan, pending)
		out := computeUserPlanEditOutcome(u, effOld, targetPlan, overrides[u.ID], snap, now)
		if out.OverQuota {
			preview.OverQuotaUsers++
		}
		if out.WillBecomeOverQuota {
			willDisableOverQuota++
		}
		if out.WillRecoverFromQuota {
			willRecoverQuota++
		}
		if out.HasCustomTraffic {
			customTrafficCount++
		}
		if out.HasCustomDevice {
			customDeviceCount++
		}
		if out.DeviceCountExceedsNew {
			deviceExceedCount++
		}
		if u.Status == model.UserStatusDisabled || u.Status == model.UserStatusExpired {
			disabledOrExpCount++
		}
	}

	if len(users) > 0 {
		if willDisableOverQuota > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("将导致 %d 名正常成员因配额下调或未同步流量结算而超限停用", willDisableOverQuota))
		} else if preview.OverQuotaUsers > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("当前有 %d 名绑定成员已用流量达到或超过生效上限", preview.OverQuotaUsers))
		}
		if willRecoverQuota > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("配额放宽后将自动恢复 %d 名此前流量超限的成员（停用/到期成员不受影响）", willRecoverQuota))
		}
		if len(topDiff.RemovedInboundIDs) > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("移除入站 %s 将撤销存量成员在对应 3x-ui 入站的客户端权限，移除前会按旧倍率结算未同步流量", formatInboundIDList(topDiff.RemovedInboundIDs)))
		}
		if basePlan.TrafficRateX10() != targetPlan.TrafficRateX10() {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("流量倍率将由 %.1fx 调整为 %.1fx：保存前先按旧倍率结算未同步流量，新倍率仅对后续新增流量生效", basePlan.TrafficRate, targetPlan.TrafficRate))
		}
		if syncer.NormalizeResetCycle(basePlan.ResetCycle) != syncer.NormalizeResetCycle(targetPlan.ResetCycle) {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("重置周期将由「%s」调整为「%s」：将按新周期重新计算后续重置时间，不会立即清零已用流量，也不会延长到期时间", resetCycleHumanLabel(basePlan.ResetCycle), resetCycleHumanLabel(targetPlan.ResetCycle)))
		}
		if basePlan.ValidDays != targetPlan.ValidDays {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("有效天数变更仅用于后续新分配，现有 %d 名成员的到期时间保持不变", len(users)))
		}
		if basePlan.TrafficLimitBytes() != targetPlan.TrafficLimitBytes() && customTrafficCount > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("有 %d 名成员配置了自定义流量上限，本次修改将保留其自定义值", customTrafficCount))
		}
		if basePlan.DeviceLimit != targetPlan.DeviceLimit && customDeviceCount > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("有 %d 名成员配置了自定义设备上限，本次修改将保留其自定义值", customDeviceCount))
		}
		if deviceExceedCount > 0 {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("有 %d 名成员已绑设备数超过新的设备上限，已绑设备将保留但无法继续绑定新设备", deviceExceedCount))
		}
		if disabledOrExpCount > 0 && (len(topDiff.AddedInboundIDs) > 0 || targetPlan.TrafficLimitBytes() == 0 || targetPlan.TrafficLimitBytes() > basePlan.TrafficLimitBytes()) {
			preview.Warnings = append(preview.Warnings, fmt.Sprintf("有 %d 名已停用或已到期成员将保持原状态，不会被意外恢复", disabledOrExpCount))
		}
		if len(targetPlan.InboundBindings) == 0 {
			preview.Warnings = append(preview.Warnings, "目标套餐未绑定任何 3x-ui 入站，保存后绑定成员将无可用节点")
		}
	}

	if preview.AddedInboundIDs == nil {
		preview.AddedInboundIDs = []int{}
	}
	if preview.RemovedInboundIDs == nil {
		preview.RemovedInboundIDs = []int{}
	}
	if preview.Warnings == nil {
		preview.Warnings = []string{}
	}

	if req.conversion != nil {
		digest, err := req.conversion.digest(existing, targetPlan, users, overrides, pending)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "读取转换快照失败")
			return
		}
		preview.ConversionPreviewID = s.conversionReviews.add(s.nowFunc(), digest)
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) buildCatalogCommitGuard(
	ctx context.Context,
	nodeIDs []int,
	expectedCatVer, expectedPoolVer int64,
	snap *syncer.PlanSyncSnapshot,
) *store.PlanCatalogCommitGuard {
	if len(nodeIDs) == 0 {
		return nil
	}
	var inbounds []xui.Inbound
	if curCat, cErr := s.store.GetNodeCatalog(ctx); cErr == nil {
		if curPool, pErr := s.store.GetCFPool(ctx); pErr == nil {
			if curCat.Version != expectedCatVer || curPool.Version != expectedPoolVer {
				fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				fetched, known, _, fErr := s.fetchXUIInboundsForCatalog(fetchCtx)
				cancel()
				if fErr == nil && known {
					inbounds = fetched
				}
			}
		}
	}
	if len(inbounds) == 0 && snap != nil && snap.XUIConfigured && len(snap.InboundMap) > 0 {
		inbounds = make([]xui.Inbound, 0, len(snap.InboundMap))
		for _, in := range snap.InboundMap {
			inbounds = append(inbounds, in)
		}
	}
	if len(inbounds) == 0 && s.prober != nil {
		if cached, ok := s.prober.CachedInbounds(); ok && len(cached) > 0 {
			inbounds = cached
		}
	}
	inMap := make(map[int]struct{}, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = struct{}{}
	}
	return &store.PlanCatalogCommitGuard{
		ExpectedCatalogVersion: expectedCatVer,
		ExpectedPoolVersion:    expectedPoolVer,
		Reexpand: func(ids []int, cat model.NodeCatalog, pool model.CFPool) ([]model.PlanInboundBinding, bool, error) {
			if len(inbounds) == 0 {
				return nil, false, nil
			}
			for _, nid := range ids {
				if _, ok := inMap[nid]; !ok {
					return nil, false, nil
				}
			}
			expanded, err := nodecatalog.ExpandPlanNodes(ids, cat, pool, inbounds, false)
			if err != nil {
				return nil, false, err
			}
			return expanded, true, nil
		},
	}
}

func (s *Server) commitPlanSyncFinalGuarded(
	ctx context.Context,
	targetPlan model.Plan,
	expectedCatVer, expectedPoolVer int64,
	snap *syncer.PlanSyncSnapshot,
) (model.Plan, error) {
	guard := s.buildCatalogCommitGuard(ctx, targetPlan.NodeIDs, expectedCatVer, expectedPoolVer, snap)
	updatedPlan, needsRecovery, err := s.store.CommitPlanSyncFinalWithCatalogGuard(ctx, targetPlan, guard)
	if err != nil {
		return model.Plan{}, err
	}
	if needsRecovery && s.nodeCatalog != nil {
		recCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = s.nodeCatalog.RefreshReferencingPlans(recCtx, nil)
		cancel()
		if fresh, gErr := s.store.GetPlan(ctx, updatedPlan.ID); gErr == nil {
			updatedPlan = fresh
		}
	}
	return updatedPlan, nil
}

func (s *Server) handleAdminUpdatePlanWithSync(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的套餐 ID")
		return
	}

	var req adminPlanRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	s.syncer.Lock()
	defer s.syncer.Unlock()

	if req.ConversionPreviewID != "" {
		release := s.store.HoldCatalogForConversion()
		defer release()
	}
	ctx := r.Context()
	existing, err := s.store.GetPlan(ctx, id)
	if errors.Is(err, store.ErrNotFound) && req.ConversionPreviewID != "" {
		writeError(w, http.StatusConflict, staleConversion)
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "套餐不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取套餐失败")
		return
	}

	var review conversionReview
	if isLegacyConversion(existing, req) || req.ConversionPreviewID != "" {
		var ok bool
		review, ok = s.conversionReviews.take(req.ConversionPreviewID, s.nowFunc())
		if !ok || !isLegacyConversion(existing, req) {
			writeError(w, http.StatusConflict, staleConversion)
			return
		}
		req.conversion = &conversionCatalogSnapshot{}
	}
	// A conversion ticket is single-use even if validation, the panel or the
	// database fails later. Never instruct clients to replay that PUT.
	fail := func(status int, message string, summary *PlanSyncSummary) {
		response := map[string]any{}
		if req.conversion != nil {
			response["requires_conversion_preview"] = true
			if message != staleConversion {
				message += " 请重新预览并再次确认转换。"
			}
			if summary != nil {
				summary.Retryable = false
			}
		}
		response["error"] = message
		if summary != nil {
			response["sync"] = summary
		}
		writeJSON(w, status, response)
	}
	preCat, _ := s.store.GetNodeCatalog(ctx)
	prePool, _ := s.store.GetCFPool(ctx)

	targetPlan, err := s.resolvePlanFromRequest(ctx, req, &existing)
	if err != nil {
		if req.conversion == nil {
			s.writePlanBuildError(w, err)
		} else if errors.Is(err, errXUIUpstream) {
			fail(http.StatusBadGateway, strings.TrimPrefix(err.Error(), errXUIUpstream.Error()+": "), nil)
		} else {
			fail(http.StatusConflict, staleConversion, nil)
		}
		return
	}
	targetPlan.ID = id
	targetPlan.Name = strings.TrimSpace(targetPlan.Name)
	targetPlan.ResetCycle = syncer.NormalizeResetCycle(targetPlan.ResetCycle)

	if nameConflict, err := s.store.PlanNameExistsExcludingID(ctx, targetPlan.Name, id); err != nil {
		fail(http.StatusInternalServerError, "校验套餐名称失败", nil)
		return
	} else if nameConflict {
		if req.conversion != nil {
			fail(http.StatusConflict, staleConversion, nil)
			return
		}
		fail(http.StatusConflict, "同名套餐已存在", nil)
		return
	}

	pending, err := s.store.GetPlanSyncState(ctx, id)
	if err != nil {
		fail(http.StatusInternalServerError, "读取套餐同步状态失败", nil)
		return
	}

	users, err := s.store.ListUsersByPlanID(ctx, id)
	if err != nil {
		fail(http.StatusInternalServerError, "查询绑定成员失败", nil)
		return
	}
	overrides, err := s.store.ListUserQuotaOverridesByPlanID(ctx, id)
	if err != nil {
		fail(http.StatusInternalServerError, "查询成员自定义配额失败", nil)
		return
	}

	basePlan := existing
	if pending != nil {
		basePlan = pending.BasePlan
	}
	topDiff := syncer.DiffPlanInbounds(basePlan.InboundBindings, targetPlan.InboundBindings)

	if req.conversion != nil {
		digest, err := req.conversion.digest(existing, targetPlan, users, overrides, pending)
		if err != nil {
			fail(http.StatusInternalServerError, "读取转换快照失败", nil)
			return
		}
		if !s.nowFunc().Before(review.expires) || review.digest != digest {
			fail(http.StatusConflict, staleConversion, nil)
			return
		}
		if err := s.store.BackupPlanConversion(ctx, existing); err != nil {
			fail(http.StatusInternalServerError, "备份历史套餐失败", nil)
			return
		}
	}

	// Fast path: no bound users -> atomically update the plan (including node_ids_json) and clear any stale sync checkpoint.
	if len(users) == 0 {
		updatedPlan, err := s.commitPlanSyncFinalGuarded(ctx, targetPlan, preCat.Version, prePool.Version, nil)
		if errors.Is(err, store.ErrNotFound) {
			fail(http.StatusNotFound, "套餐不存在", nil)
			return
		}
		if errors.Is(err, store.ErrConflict) {
			fail(http.StatusConflict, "同名套餐已存在", nil)
			return
		}
		if errors.Is(err, model.ErrInvalidTrafficRate) {
			fail(http.StatusBadRequest, err.Error(), nil)
			return
		}
		if err != nil {
			s.logger.Error("commit plan update without users failed", "plan_id", id, "error", err)
			fail(http.StatusInternalServerError, "发布套餐或清理同步检查点失败，套餐未更新: "+err.Error(), &PlanSyncSummary{
				Status:            "failed",
				Retryable:         false,
				CheckpointError:   err.Error(),
				AffectedUsers:     0,
				SyncedUsers:       0,
				AddedInboundIDs:   topDiff.AddedInboundIDs,
				RemovedInboundIDs: topDiff.RemovedInboundIDs,
			})
			return
		}
		s.triggerProbeAsync()
		writeJSON(w, http.StatusOK, map[string]any{
			"plan": updatedPlan,
			"sync": PlanSyncSummary{
				Status:            "succeeded",
				AffectedUsers:     0,
				SyncedUsers:       0,
				AddedInboundIDs:   topDiff.AddedInboundIDs,
				RemovedInboundIDs: topDiff.RemovedInboundIDs,
			},
		})
		return
	}

	// Track each user's current effective plan, residual newly-added inbounds, retained dirty flag,
	// and any in-flight old-inbound deletion intent so partial failures remain exact.
	userActivePlan := make(map[int64]model.Plan, len(users))
	userResiduals := make(map[int64][]model.PlanInboundBinding)
	dirtyUsers := make(map[int64]bool)
	userPendingDeletes := make(map[int64]store.PlanSyncPendingDelete)
	for _, u := range users {
		userActivePlan[u.ID] = syncer.EffectivePlanForUser(u, basePlan, pending)
		if pending != nil {
			if res := pending.ResidualInboundsForUser(u.ID); len(res) > 0 {
				userResiduals[u.ID] = res
			}
			if pending.IsDirtyUser(u.ID) {
				dirtyUsers[u.ID] = true
			}
			if pd, ok := pending.UserPendingDeletes[u.ID]; ok {
				userPendingDeletes[u.ID] = pd
			}
		}
	}

	now := s.nowFunc()
	isSameTargetRetry := pending != nil && syncer.PlansEqualForSync(pending.TargetPlan, targetPlan) && len(pending.UserPlans) == 0
	isRollbackToBase := pending != nil && syncer.PlansEqualForSync(pending.BasePlan, targetPlan) && len(pending.UserPlans) == 0

	// Order users to process: if switching to a brand new target while pending exists,
	// process users not currently on basePlan first so partial failure stays compact.
	orderedUsers := make([]model.User, 0, len(users))
	if pending != nil && !isSameTargetRetry && !isRollbackToBase {
		for _, u := range users {
			if !syncer.PlansEqualForSync(userActivePlan[u.ID], basePlan) {
				orderedUsers = append(orderedUsers, u)
			}
		}
		for _, u := range users {
			if syncer.PlansEqualForSync(userActivePlan[u.ID], basePlan) {
				orderedUsers = append(orderedUsers, u)
			}
		}
	} else {
		orderedUsers = append(orderedUsers, users...)
	}

	type userWorkItem struct {
		user             model.User
		effectiveOldPlan model.Plan
		alreadySynced    bool
		preliminary      userPlanEditOutcome
	}

	workItems := make([]userWorkItem, 0, len(orderedUsers))
	needSnapshot := false
	needXUIClientSync := false
	allAddedInboundSet := make(map[int]bool)

	for _, u := range orderedUsers {
		effOld := userActivePlan[u.ID]
		_, hasPendingDel := userPendingDeletes[u.ID]
		hasPendingCleanup := len(userResiduals[u.ID]) > 0 || dirtyUsers[u.ID] || hasPendingDel
		alreadySynced := pending != nil && syncer.PlansEqualForSync(effOld, targetPlan) && !hasPendingCleanup

		prelim := computeUserPlanEditOutcome(u, effOld, targetPlan, overrides[u.ID], nil, now)
		if !alreadySynced {
			extraDeletes := residualBindingsNotInTarget(userResiduals[u.ID], prelim.InboundDiff.NewUnique)
			forceRetained := dirtyUsers[u.ID] && len(prelim.InboundDiff.RetainedInboundIDs) > 0
			if prelim.NeedsXUIReconcile || len(extraDeletes) > 0 || forceRetained || hasPendingDel {
				needSnapshot = true
			}
			if prelim.InboundDiff.HasClientRelevantChange() || len(extraDeletes) > 0 {
				needXUIClientSync = true
				for _, inID := range prelim.InboundDiff.AddedInboundIDs {
					allAddedInboundSet[inID] = true
				}
			}
		}
		workItems = append(workItems, userWorkItem{
			user:             u,
			effectiveOldPlan: effOld,
			alreadySynced:    alreadySynced,
			preliminary:      prelim,
		})
	}

	var snap *syncer.PlanSyncSnapshot
	if needSnapshot {
		snap, err = s.syncer.LoadPlanSyncSnapshot(ctx)
		if err != nil {
			s.logger.Warn("load 3x-ui snapshot before plan edit failed", "plan_id", id, "error", err)
			httpStatus := http.StatusBadGateway
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				httpStatus = http.StatusGatewayTimeout
			}
			fail(httpStatus, "无法连接 3x-ui 获取入站状态，套餐与绑定成员均未修改: "+err.Error(), &PlanSyncSummary{
				Status:            "failed",
				Retryable:         true,
				AffectedUsers:     len(users),
				SyncedUsers:       0,
				FailedUsers:       0,
				PendingUsers:      len(users),
				AddedInboundIDs:   topDiff.AddedInboundIDs,
				RemovedInboundIDs: topDiff.RemovedInboundIDs,
			})
			return
		}
		if !snap.XUIConfigured && needXUIClientSync {
			fail(http.StatusBadRequest, "3x-ui 未配置，无法为绑定成员同步入站客户端变更", nil)
			return
		}
		if snap.XUIConfigured && len(allAddedInboundSet) > 0 {
			var missingIDs []int
			for inID := range allAddedInboundSet {
				if _, exists := snap.InboundMap[inID]; !exists {
					missingIDs = append(missingIDs, inID)
				}
			}
			if len(missingIDs) > 0 {
				sort.Ints(missingIDs)
				fail(http.StatusBadRequest, fmt.Sprintf("目标 3x-ui 入站 %s 不存在，套餐与绑定成员均未修改", formatInboundIDList(missingIDs)), nil)
				return
			}
		}
	}

	checkpointOnDisk := pending != nil

	buildCheckpointFromState := func(lastErr string) *store.PlanSyncState {
		syncedOnTarget := make(map[int64]bool)
		extraUserPlans := make(map[int64]model.Plan)
		for uid, ap := range userActivePlan {
			switch {
			case syncer.PlansEqualForSync(ap, basePlan):
				// User is still on basePlan (plans table).
			case syncer.PlansEqualForSync(ap, targetPlan):
				syncedOnTarget[uid] = true
			default:
				extraUserPlans[uid] = ap
			}
		}
		residualsCopy := make(map[int64][]model.PlanInboundBinding)
		for uid, list := range userResiduals {
			if len(list) > 0 {
				residualsCopy[uid] = cloneBindings(list)
			}
		}
		dirtyList := sortedInt64Keys(dirtyUsers)
		pendingDelCopy := make(map[int64]store.PlanSyncPendingDelete, len(userPendingDeletes))
		for uid, pd := range userPendingDeletes {
			if pd.InboundID > 0 {
				pendingDelCopy[uid] = pd
			}
		}

		if len(syncedOnTarget) == 0 && len(extraUserPlans) == 0 && len(residualsCopy) == 0 && len(dirtyList) == 0 && len(pendingDelCopy) == 0 {
			return nil
		}
		stateTarget := targetPlan
		if len(syncedOnTarget) == 0 && pending != nil && isRollbackToBase {
			// Preserve previous pending target representation if rolling back failed partway.
			stateTarget = pending.TargetPlan
			for uid, ap := range extraUserPlans {
				if syncer.PlansEqualForSync(ap, pending.TargetPlan) {
					syncedOnTarget[uid] = true
					delete(extraUserPlans, uid)
				}
			}
		}
		return &store.PlanSyncState{
			PlanID:               id,
			BasePlan:             basePlan,
			TargetPlan:           stateTarget,
			SyncedUserIDs:        sortedInt64Keys(syncedOnTarget),
			UserPlans:            extraUserPlans,
			UserResidualInbounds: residualsCopy,
			DirtyUserIDs:         dirtyList,
			UserPendingDeletes:   pendingDelCopy,
			LastError:            lastErr,
			UpdatedAt:            now,
		}
	}

	persistCheckpointDurable := func(lastErr string) error {
		dctx, dcancel := durableDBContext(ctx)
		defer dcancel()
		cp := buildCheckpointFromState(lastErr)
		if cp != nil {
			if err := s.store.SavePlanSyncState(dctx, *cp); err != nil {
				return err
			}
			checkpointOnDisk = true
			return nil
		}
		if checkpointOnDisk {
			if err := s.store.DeletePlanSyncState(dctx, id); err != nil {
				return err
			}
			checkpointOnDisk = false
		}
		return nil
	}

	// Resolve any in-flight DeleteClient intents recorded from a prior interrupted attempt
	// before computing per-user settlement deltas so already-deleted old inbounds never double-bill.
	if snap != nil && snap.XUIConfigured && pending != nil && len(userPendingDeletes) > 0 {
		for i := range workItems {
			u := workItems[i].user
			if _, ok := userPendingDeletes[u.ID]; !ok {
				continue
			}
			resolvedU, resolvedPlan, _, pdErr := s.syncer.ReconcilePendingDeleteForUser(ctx, u, basePlan, pending, snap.InboundMap)
			if pdErr != nil {
				s.logger.Error("reconcile pending delete before plan sync failed", "plan_id", id, "user", u.Username, "error", pdErr)
				fail(http.StatusInternalServerError, "恢复上次中途删除入站检查点失败，请排查数据库后重试: "+pdErr.Error(), &PlanSyncSummary{
					Status:            "failed",
					Retryable:         false,
					CheckpointError:   pdErr.Error(),
					AffectedUsers:     len(users),
					AddedInboundIDs:   topDiff.AddedInboundIDs,
					RemovedInboundIDs: topDiff.RemovedInboundIDs,
				})
				return
			}
			workItems[i].user = resolvedU
			workItems[i].effectiveOldPlan = resolvedPlan
			userActivePlan[u.ID] = resolvedPlan
			delete(userPendingDeletes, u.ID)
		}
	}

	syncedCount := 0
	overQuotaCount := 0
	var failures []PlanSyncUserFailure
	dbErrorOccurred := false
	canceledOccurred := false
	var checkpointErr error

	for _, item := range workItems {
		u := item.user
		if item.alreadySynced {
			syncedCount++
			if u.TrafficLimitBytes > 0 && u.TrafficUsedBytes >= u.TrafficLimitBytes {
				overQuotaCount++
			}
			continue
		}

		// Respect client/request cancellation BEFORE starting the next user's external mutations.
		if err := ctx.Err(); err != nil {
			canceledOccurred = true
			failures = append(failures, PlanSyncUserFailure{
				UserID:   u.ID,
				Username: u.Username,
				Error:    "请求已取消或超时，中止后续成员同步: " + err.Error(),
			})
			break
		}

		outcome := computeUserPlanEditOutcome(u, item.effectiveOldPlan, targetPlan, overrides[u.ID], snap, now)
		extraDeletes := residualBindingsNotInTarget(userResiduals[u.ID], outcome.InboundDiff.NewUnique)
		forceRetained := dirtyUsers[u.ID]
		needsXUI := outcome.NeedsXUIReconcile || len(extraDeletes) > 0 || (forceRetained && len(outcome.InboundDiff.RetainedInboundIDs) > 0)
		hasUserCleanup := len(userResiduals[u.ID]) > 0 || dirtyUsers[u.ID]

		if !outcome.NeedsUserUpdate && !needsXUI && !hasUserCleanup && !outcome.PersistCustomTraffic && !outcome.PersistCustomDevice {
			prevActive := userActivePlan[u.ID]
			userActivePlan[u.ID] = targetPlan
			if err := persistCheckpointDurable(""); err != nil {
				userActivePlan[u.ID] = prevActive
				dbErrorOccurred = true
				checkpointErr = fmt.Errorf("保存同步检查点失败: %w", err)
				s.logger.Error("persist plan sync checkpoint failed", "plan_id", id, "user", u.Username, "error", err)
				failures = append(failures, PlanSyncUserFailure{
					UserID:   u.ID,
					Username: u.Username,
					Error:    checkpointErr.Error(),
				})
				break
			}
			syncedCount++
			if outcome.OverQuota {
				overQuotaCount++
			}
			continue
		}

		var recRes syncer.ReconcilePlanUserResult
		xuiReconciled := false
		if needsXUI && snap != nil && snap.XUIConfigured {
			priorResidualSet := make(map[int]bool, len(userResiduals[u.ID]))
			for _, b := range userResiduals[u.ID] {
				priorResidualSet[b.InboundID] = true
			}

			reconcileOpts := syncer.ReconcilePlanUserOptions{
				ExtraDeleteBindings: extraDeletes,
				ForceUpdateRetained: forceRetained,
				OnBeforeAddPhase: func(addedBindings []model.PlanInboundBinding) error {
					prevRes := cloneBindings(userResiduals[u.ID])
					userResiduals[u.ID] = mergeResidualBindings(userResiduals[u.ID], addedBindings)
					if err := persistCheckpointDurable(""); err != nil {
						userResiduals[u.ID] = prevRes
						return err
					}
					return nil
				},
				OnAddPhaseRollbackResult: func(cleanedUpIDs []int, neverAttemptedIDs []int, retainedDirty bool) error {
					removeSet := make(map[int]bool, len(cleanedUpIDs)+len(neverAttemptedIDs))
					for _, cid := range cleanedUpIDs {
						removeSet[cid] = true
					}
					for _, nid := range neverAttemptedIDs {
						if !priorResidualSet[nid] {
							removeSet[nid] = true
						}
					}
					if len(removeSet) > 0 {
						userResiduals[u.ID] = removeResidualInboundIDs(userResiduals[u.ID], removeSet)
						if len(userResiduals[u.ID]) == 0 {
							delete(userResiduals, u.ID)
						}
					}
					if retainedDirty {
						dirtyUsers[u.ID] = true
					}
					return persistCheckpointDurable("")
				},
				OnBeforeUpdatePhase: func() error {
					prevDirty := dirtyUsers[u.ID]
					dirtyUsers[u.ID] = true
					if err := persistCheckpointDurable(""); err != nil {
						if !prevDirty {
							delete(dirtyUsers, u.ID)
						}
						return err
					}
					return nil
				},
				OnBeforeDeleteOldInbound: func(inboundID int, remUp, remDown int64) error {
					prevPD, hadPD := userPendingDeletes[u.ID]
					userPendingDeletes[u.ID] = store.PlanSyncPendingDelete{
						InboundID: inboundID,
						RawUp:     remUp,
						RawDown:   remDown,
					}
					if err := persistCheckpointDurable(""); err != nil {
						if hadPD {
							userPendingDeletes[u.ID] = prevPD
						} else {
							delete(userPendingDeletes, u.ID)
						}
						return err
					}
					return nil
				},
				OnPersistSettledBeforeDelete: func(rawUp, rawDown int64, deletedInboundID int) error {
					prevPlan := userActivePlan[u.ID]
					prevPD, hadPD := userPendingDeletes[u.ID]
					if deletedInboundID > 0 {
						userActivePlan[u.ID] = syncer.RemoveInboundFromPlan(userActivePlan[u.ID], deletedInboundID)
						delete(userPendingDeletes, u.ID)
					}
					cp := buildCheckpointFromState("")
					dctx, dcancel := durableDBContext(ctx)
					err := s.store.CommitPlanSyncUserTrafficAndState(
						dctx, u.ID,
						outcome.Updated.TrafficUpBytes, outcome.Updated.TrafficDownBytes,
						rawUp, rawDown,
						cp,
					)
					dcancel()
					if err != nil {
						userActivePlan[u.ID] = prevPlan
						if hadPD {
							userPendingDeletes[u.ID] = prevPD
						}
						return err
					}
					checkpointOnDisk = cp != nil && !cp.IsEmpty()
					return nil
				},
				OnResidualInboundDeleted: func(deletedInboundID int) error {
					prevRes := cloneBindings(userResiduals[u.ID])
					userResiduals[u.ID] = removeResidualInboundIDs(userResiduals[u.ID], map[int]bool{deletedInboundID: true})
					if len(userResiduals[u.ID]) == 0 {
						delete(userResiduals, u.ID)
					}
					if err := persistCheckpointDurable(""); err != nil {
						userResiduals[u.ID] = prevRes
						return err
					}
					return nil
				},
			}

			var recErr error
			recRes, recErr = s.syncer.ReconcileUserForPlanEditWithOptions(
				ctx, snap, u, outcome.Updated, item.effectiveOldPlan, targetPlan, reconcileOpts,
			)
			if recErr != nil {
				if recRes.CheckpointErr != nil {
					dbErrorOccurred = true
					checkpointErr = recRes.CheckpointErr
					s.logger.Error("checkpoint persistence failed during 3x-ui reconcile", "plan_id", id, "user", u.Username, "error", recErr)
				} else if errors.Is(recErr, context.Canceled) || errors.Is(recErr, context.DeadlineExceeded) || ctx.Err() != nil {
					canceledOccurred = true
					s.logger.Warn("sync user during plan edit canceled", "plan_id", id, "user", u.Username, "error", recErr)
				} else {
					s.logger.Warn("sync user during plan edit failed", "plan_id", id, "user", u.Username, "error", recErr)
				}
				failures = append(failures, PlanSyncUserFailure{
					UserID:   u.ID,
					Username: u.Username,
					Error:    recErr.Error(),
				})
				break
			}
			xuiReconciled = true
		}

		// Atomically commit this user's DB fields, legacy quota override, and updated plan_sync_state
		// using a detached durable context so a client disconnect cannot drop completed progress.
		prevActive := userActivePlan[u.ID]
		prevRes := cloneBindings(userResiduals[u.ID])
		prevDirty := dirtyUsers[u.ID]
		prevPD, hadPD := userPendingDeletes[u.ID]

		userActivePlan[u.ID] = targetPlan
		delete(userResiduals, u.ID)
		delete(dirtyUsers, u.ID)
		delete(userPendingDeletes, u.ID)
		cp := buildCheckpointFromState("")

		commitReq := store.PlanSyncUserCommit{
			PlanID:               id,
			UpdateUser:           outcome.NeedsUserUpdate || (xuiReconciled && (outcome.Settled || outcome.InboundDiff.HasInboundSetChange())),
			User:                 outcome.Updated,
			UpdateTrafficAndRaw:  xuiReconciled && (outcome.Settled || outcome.InboundDiff.HasInboundSetChange()),
			RawTrafficUp:         recRes.RawTrafficUp,
			RawTrafficDown:       recRes.RawTrafficDown,
			PersistQuotaOverride: outcome.PersistCustomTraffic || outcome.PersistCustomDevice,
			CustomTrafficLimit:   outcome.HasCustomTraffic,
			CustomDeviceLimit:    outcome.HasCustomDevice,
			Checkpoint:           cp,
			DeleteCheckpoint:     cp == nil && checkpointOnDisk,
		}
		dctx, dcancel := durableDBContext(ctx)
		saveErr := s.store.CommitPlanSyncUserCompletion(dctx, commitReq)
		dcancel()
		if saveErr != nil {
			userActivePlan[u.ID] = prevActive
			if len(prevRes) > 0 {
				userResiduals[u.ID] = prevRes
			}
			if prevDirty {
				dirtyUsers[u.ID] = true
			}
			if hadPD {
				userPendingDeletes[u.ID] = prevPD
			}
			dbErrorOccurred = true
			checkpointErr = saveErr
			s.logger.Error("atomic commit user & sync checkpoint failed", "plan_id", id, "user", u.Username, "error", saveErr)
			failures = append(failures, PlanSyncUserFailure{
				UserID:   u.ID,
				Username: u.Username,
				Error:    "保存本地成员记录或同步检查点失败: " + saveErr.Error(),
			})
			break
		}
		checkpointOnDisk = cp != nil && !cp.IsEmpty()

		syncedCount++
		if outcome.OverQuota {
			overQuotaCount++
		}
	}

	if len(failures) > 0 {
		failedCount := len(failures)
		pendingCount := len(users) - syncedCount - failedCount
		if pendingCount < 0 {
			pendingCount = 0
		}

		lastErr := fmt.Sprintf("%s: %s", failures[0].Username, failures[0].Error)
		if checkpointErr == nil {
			if err := persistCheckpointDurable(lastErr); err != nil {
				dbErrorOccurred = true
				checkpointErr = err
				s.logger.Error("persist final failure checkpoint failed", "plan_id", id, "error", err)
			}
		}

		statusLabel := "failed"
		if syncedCount > 0 {
			statusLabel = "partial_failure"
		}
		retryable := !dbErrorOccurred && checkpointErr == nil
		httpStatus := http.StatusBadGateway
		if !retryable {
			httpStatus = http.StatusInternalServerError
		} else if canceledOccurred {
			httpStatus = http.StatusGatewayTimeout
		}

		var errMsg string
		if !retryable {
			cpDetail := lastErr
			if checkpointErr != nil {
				cpDetail = checkpointErr.Error()
			}
			errMsg = fmt.Sprintf(
				"同步绑定成员失败且本地数据库或检查点写入异常（已同步 %d/%d，失败 %d，未处理 %d）：%s。无法保证直接重试安全，请先排查数据库错误并核对 3x-ui 与成员状态后再决定是否重试。",
				syncedCount, len(users), failedCount, pendingCount, cpDetail,
			)
		} else if req.conversion != nil {
			errMsg = fmt.Sprintf("套餐转换尚未发布（已同步 %d/%d，失败 %d，未处理 %d）：%s。已完成成员的进度已保存。", syncedCount, len(users), failedCount, pendingCount, lastErr)
		} else if canceledOccurred {
			errMsg = fmt.Sprintf(
				"同步绑定成员中途请求取消或超时（已可靠保存 %d/%d，中止 %d，未处理 %d）：%s。已完成成员的有效套餐与结算基线已持久化，可重试原保存请求继续同步剩余成员。",
				syncedCount, len(users), failedCount, pendingCount, lastErr,
			)
		} else {
			errMsg = fmt.Sprintf(
				"同步绑定成员失败（已同步 %d/%d，失败 %d，未处理 %d）：%s。套餐尚未最终提交，已完成进度已可靠保存，修复原因后可重试保存以继续同步剩余成员或退回原套餐。",
				syncedCount, len(users), failedCount, pendingCount, lastErr,
			)
		}

		summary := PlanSyncSummary{
			Status:            statusLabel,
			Retryable:         retryable,
			AffectedUsers:     len(users),
			SyncedUsers:       syncedCount,
			FailedUsers:       failedCount,
			PendingUsers:      pendingCount,
			OverQuotaUsers:    overQuotaCount,
			AddedInboundIDs:   topDiff.AddedInboundIDs,
			RemovedInboundIDs: topDiff.RemovedInboundIDs,
			Failures:          failures,
		}
		if checkpointErr != nil {
			summary.CheckpointError = checkpointErr.Error()
		}
		fail(httpStatus, errMsg, &summary)
		return
	}

	// All bound users succeeded -> atomically publish updated plan (including node_ids_json) and delete sync checkpoint
	// using a detached durable context so a late client disconnect never leaves an unfinalized plan,
	// while reconciling against any concurrent CF pool or node catalog update.
	dctx, dcancel := durableDBContext(ctx)
	updatedPlan, err := s.commitPlanSyncFinalGuarded(dctx, targetPlan, preCat.Version, prePool.Version, snap)
	dcancel()
	if err != nil {
		s.logger.Error("atomic final plan publish and checkpoint cleanup failed", "plan_id", id, "error", err)
		statusCode := http.StatusInternalServerError
		errText := fmt.Sprintf("所有绑定成员已同步，但发布套餐或清理同步检查点失败（套餐未发布、检查点已保留）：%s。请先排查数据库错误后再重试。", err.Error())
		if errors.Is(err, store.ErrNotFound) {
			statusCode = http.StatusNotFound
			errText = "套餐不存在"
		} else if errors.Is(err, store.ErrConflict) {
			statusCode = http.StatusConflict
			errText = "同名套餐已存在"
		} else if errors.Is(err, model.ErrInvalidTrafficRate) {
			statusCode = http.StatusBadRequest
			errText = err.Error()
		}
		statusLabel := "failed"
		if syncedCount > 0 {
			statusLabel = "partial_failure"
		}
		fail(statusCode, errText, &PlanSyncSummary{
			Status:            statusLabel,
			Retryable:         false,
			CheckpointError:   err.Error(),
			AffectedUsers:     len(users),
			SyncedUsers:       syncedCount,
			FailedUsers:       0,
			PendingUsers:      0,
			OverQuotaUsers:    overQuotaCount,
			AddedInboundIDs:   topDiff.AddedInboundIDs,
			RemovedInboundIDs: topDiff.RemovedInboundIDs,
		})
		return
	}

	s.triggerProbeAsync()
	writeJSON(w, http.StatusOK, map[string]any{
		"plan": updatedPlan,
		"sync": PlanSyncSummary{
			Status:            "succeeded",
			AffectedUsers:     len(users),
			SyncedUsers:       syncedCount,
			FailedUsers:       0,
			PendingUsers:      0,
			OverQuotaUsers:    overQuotaCount,
			AddedInboundIDs:   topDiff.AddedInboundIDs,
			RemovedInboundIDs: topDiff.RemovedInboundIDs,
		},
	})
}

func sortedInt64Keys(m map[int64]bool) []int64 {
	if len(m) == 0 {
		return []int64{}
	}
	out := make([]int64, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// computeQuotaOverridesAfterAdminUserUpdate computes the updated custom_traffic_limit and
// custom_device_limit flags for PUT /api/admin/users/{id}.
// Sending unchanged plan-default values alongside unrelated edits (such as status or extend_days)
// will NOT permanently detach an inheriting member from their plan, while intentionally customized
// values (differing from the plan default or already marked custom) are preserved.
func (s *Server) computeQuotaOverridesAfterAdminUserUpdate(
	ctx context.Context,
	existing, updated model.User,
	oldPlan, newPlan *model.Plan,
	planChanged, applyDefaults bool,
	explicitCustomTraffic, explicitCustomDevice *bool,
) (customTraffic, customDevice bool, err error) {
	prev, err := s.store.GetUserQuotaOverride(ctx, existing.ID)
	if err != nil {
		return false, false, err
	}

	customTraffic = prev.CustomTrafficLimit
	customDevice = prev.CustomDeviceLimit
	if !planChanged && oldPlan != nil {
		if existing.TrafficLimitBytes != oldPlan.TrafficLimitBytes() {
			customTraffic = true
		}
		if existing.DeviceLimit != oldPlan.DeviceLimit {
			customDevice = true
		}
	}
	if applyDefaults && newPlan != nil {
		customTraffic = false
		customDevice = false
	}
	if newPlan != nil {
		if updated.TrafficLimitBytes != newPlan.TrafficLimitBytes() {
			customTraffic = true
		}
		if updated.DeviceLimit != newPlan.DeviceLimit {
			customDevice = true
		}
	}
	if explicitCustomTraffic != nil {
		customTraffic = *explicitCustomTraffic
	}
	if explicitCustomDevice != nil {
		customDevice = *explicitCustomDevice
	}
	return customTraffic, customDevice, nil
}
