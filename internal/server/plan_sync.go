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
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
)

// PlanEditPreview is the read-only response for POST /api/admin/plans/{id}/preview.
type PlanEditPreview struct {
	AffectedUsers     int      `json:"affected_users"`
	OverQuotaUsers    int      `json:"over_quota_users"`
	AddedInboundIDs   []int    `json:"added_inbound_ids"`
	RemovedInboundIDs []int    `json:"removed_inbound_ids"`
	Warnings          []string `json:"warnings"`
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

// resolvePlanFromRequest is the single shared plan-parsing entry point for both
// POST /api/admin/plans/{id}/preview and PUT /api/admin/plans/{id}.
// Integration point with branch A: when node_ids expansion is wired into buildPlanFromRequest,
// updating this single call automatically covers both preview and update.
func (s *Server) resolvePlanFromRequest(_ context.Context, req adminPlanRequest, existing *model.Plan) (model.Plan, error) {
	p, err := buildPlanFromRequest(req, existing)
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

func (s *Server) effectivePlanForUser(ctx context.Context, u model.User, plan model.Plan) model.Plan {
	pending, err := s.store.GetPlanSyncState(ctx, plan.ID)
	if err != nil || pending == nil {
		return plan
	}
	return syncer.EffectivePlanForUser(u, plan, pending)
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

	targetPlan, err := s.resolvePlanFromRequest(ctx, req, &existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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
		AffectedUsers:     len(users),
		OverQuotaUsers:    0,
		AddedInboundIDs:   topDiff.AddedInboundIDs,
		RemovedInboundIDs: topDiff.RemovedInboundIDs,
		Warnings:          []string{},
	}

	// Optional read-only 3x-ui snapshot to estimate settled traffic and validate target inbounds.
	var snap *syncer.PlanSyncSnapshot
	var snapErr error
	if len(users) > 0 || len(topDiff.AddedInboundIDs) > 0 || len(topDiff.RetainedInboundIDs) > 0 {
		snap, snapErr = s.syncer.LoadPlanSyncSnapshot(ctx)
	}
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
		progressed := len(pending.SyncedUserIDs) + len(pending.UserPlans)
		preview.Warnings = append(preview.Warnings, fmt.Sprintf("该套餐存在上次未完成的同步记录（已处理 %d 人），本次保存将继续同步剩余成员以恢复一致", progressed))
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

	writeJSON(w, http.StatusOK, preview)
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

	targetPlan, err := s.resolvePlanFromRequest(ctx, req, &existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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

	pending, err := s.store.GetPlanSyncState(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取套餐同步状态失败")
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

	basePlan := existing
	if pending != nil {
		basePlan = pending.BasePlan
	}
	topDiff := syncer.DiffPlanInbounds(basePlan.InboundBindings, targetPlan.InboundBindings)

	// Fast path: no bound users -> just update the plan and clear any stale sync checkpoint.
	if len(users) == 0 {
		updatedPlan, err := s.store.UpdatePlan(ctx, targetPlan)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "套餐不存在")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "同名套餐已存在")
			return
		}
		if errors.Is(err, model.ErrInvalidTrafficRate) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "更新套餐失败")
			return
		}
		_ = s.store.DeletePlanSyncState(ctx, id)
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

	// Track each user's current effective plan so even nested target-change partial failures remain exact.
	userActivePlan := make(map[int64]model.Plan, len(users))
	for _, u := range users {
		userActivePlan[u.ID] = syncer.EffectivePlanForUser(u, basePlan, pending)
	}

	// Determine per-user effective source plan and skip set when resuming an interrupted sync.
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
		alreadySynced := pending != nil && syncer.PlansEqualForSync(effOld, targetPlan)

		prelim := computeUserPlanEditOutcome(u, effOld, targetPlan, overrides[u.ID], nil, now)
		if !alreadySynced {
			if prelim.NeedsXUIReconcile {
				needSnapshot = true
			}
			if prelim.InboundDiff.HasClientRelevantChange() {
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
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error": "无法连接 3x-ui 获取入站状态，套餐与绑定成员均未修改: " + err.Error(),
				"sync": PlanSyncSummary{
					Status:            "failed",
					Retryable:         true,
					AffectedUsers:     len(users),
					SyncedUsers:       0,
					FailedUsers:       0,
					PendingUsers:      len(users),
					AddedInboundIDs:   topDiff.AddedInboundIDs,
					RemovedInboundIDs: topDiff.RemovedInboundIDs,
				},
			})
			return
		}
		if !snap.XUIConfigured && needXUIClientSync {
			writeError(w, http.StatusBadRequest, "3x-ui 未配置，无法为绑定成员同步入站客户端变更")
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
				writeError(w, http.StatusBadRequest, fmt.Sprintf("目标 3x-ui 入站 %s 不存在，套餐与绑定成员均未修改", formatInboundIDList(missingIDs)))
				return
			}
		}
	}

	syncedCount := 0
	overQuotaCount := 0
	var failures []PlanSyncUserFailure
	dbErrorOccurred := false

	for _, item := range workItems {
		u := item.user
		if item.alreadySynced {
			syncedCount++
			if u.TrafficLimitBytes > 0 && u.TrafficUsedBytes >= u.TrafficLimitBytes {
				overQuotaCount++
			}
			continue
		}

		outcome := computeUserPlanEditOutcome(u, item.effectiveOldPlan, targetPlan, overrides[u.ID], snap, now)

		// Record detected implicit legacy overrides so subsequent edits never overwrite custom quotas.
		if outcome.PersistCustomTraffic || outcome.PersistCustomDevice {
			if err := s.store.SetUserQuotaOverride(ctx, u.ID, outcome.HasCustomTraffic, outcome.HasCustomDevice); err != nil {
				s.logger.Warn("persist detected legacy quota override failed", "user", u.Username, "error", err)
			}
		}

		if !outcome.NeedsUserUpdate && !outcome.NeedsXUIReconcile {
			userActivePlan[u.ID] = targetPlan
			syncedCount++
			if outcome.OverQuota {
				overQuotaCount++
			}
			continue
		}

		if outcome.NeedsXUIReconcile && snap != nil && snap.XUIConfigured {
			persistSettled := func(rawUp, rawDown int64) error {
				return s.store.UpdateUserTrafficWithRaw(ctx, u.ID, outcome.Updated.TrafficUpBytes, outcome.Updated.TrafficDownBytes, rawUp, rawDown)
			}
			recRes, recErr := s.syncer.ReconcileUserForPlanEdit(
				ctx, snap, u, outcome.Updated, item.effectiveOldPlan, targetPlan, persistSettled,
			)
			if recErr != nil {
				s.logger.Warn("sync user during plan edit failed", "plan_id", id, "user", u.Username, "error", recErr)
				failures = append(failures, PlanSyncUserFailure{
					UserID:   u.ID,
					Username: u.Username,
					Error:    recErr.Error(),
				})
				break
			}

			var saveErr error
			if outcome.Settled || outcome.InboundDiff.HasInboundSetChange() {
				_, saveErr = s.store.UpdateUserAdminFieldsWithTrafficAndRawBaseline(ctx, outcome.Updated, recRes.RawTrafficUp, recRes.RawTrafficDown)
			} else if outcome.NeedsUserUpdate {
				_, saveErr = s.store.UpdateUserAdminFields(ctx, outcome.Updated)
			}
			if saveErr != nil {
				dbErrorOccurred = true
				s.logger.Error("persist user after 3x-ui plan sync failed", "plan_id", id, "user", u.Username, "error", saveErr)
				failures = append(failures, PlanSyncUserFailure{
					UserID:   u.ID,
					Username: u.Username,
					Error:    "保存本地成员记录失败: " + saveErr.Error(),
				})
				break
			}
		} else if outcome.NeedsUserUpdate {
			if _, saveErr := s.store.UpdateUserAdminFields(ctx, outcome.Updated); saveErr != nil {
				dbErrorOccurred = true
				s.logger.Error("persist user local fields during plan edit failed", "plan_id", id, "user", u.Username, "error", saveErr)
				failures = append(failures, PlanSyncUserFailure{
					UserID:   u.ID,
					Username: u.Username,
					Error:    "保存本地成员记录失败: " + saveErr.Error(),
				})
				break
			}
		}

		userActivePlan[u.ID] = targetPlan
		syncedCount++
		if outcome.OverQuota {
			overQuotaCount++
		}
	}

	buildCheckpointFromActivePlans := func(lastErr string) *store.PlanSyncState {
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
		if len(syncedOnTarget) == 0 && len(extraUserPlans) == 0 {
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
			PlanID:        id,
			BasePlan:      basePlan,
			TargetPlan:    stateTarget,
			SyncedUserIDs: sortedInt64Keys(syncedOnTarget),
			UserPlans:     extraUserPlans,
			LastError:     lastErr,
			UpdatedAt:     now,
		}
	}

	if len(failures) > 0 {
		failedCount := len(failures)
		pendingCount := len(users) - syncedCount - failedCount
		if pendingCount < 0 {
			pendingCount = 0
		}

		lastErr := fmt.Sprintf("%s: %s", failures[0].Username, failures[0].Error)
		if cp := buildCheckpointFromActivePlans(lastErr); cp != nil {
			_ = s.store.SavePlanSyncState(ctx, *cp)
		} else {
			_ = s.store.DeletePlanSyncState(ctx, id)
		}

		statusLabel := "failed"
		if syncedCount > 0 {
			statusLabel = "partial_failure"
		}
		httpStatus := http.StatusBadGateway
		if dbErrorOccurred {
			httpStatus = http.StatusInternalServerError
		}
		errMsg := fmt.Sprintf(
			"同步绑定成员失败（已同步 %d/%d，失败 %d，未处理 %d）：%s。套餐尚未最终提交，修复原因后可直接重试保存以继续同步剩余成员。",
			syncedCount, len(users), failedCount, pendingCount, lastErr,
		)
		writeJSON(w, httpStatus, map[string]any{
			"error": errMsg,
			"sync": PlanSyncSummary{
				Status:            statusLabel,
				Retryable:         true,
				AffectedUsers:     len(users),
				SyncedUsers:       syncedCount,
				FailedUsers:       failedCount,
				PendingUsers:      pendingCount,
				OverQuotaUsers:    overQuotaCount,
				AddedInboundIDs:   topDiff.AddedInboundIDs,
				RemovedInboundIDs: topDiff.RemovedInboundIDs,
				Failures:          failures,
			},
		})
		return
	}

	// All bound users succeeded -> commit the updated plan and clear any sync checkpoint.
	updatedPlan, err := s.store.UpdatePlan(ctx, targetPlan)
	if err != nil {
		// Preserve checkpoint if users were already synced to targetPlan so retry can still finish committing.
		if cp := buildCheckpointFromActivePlans(err.Error()); cp != nil {
			_ = s.store.SavePlanSyncState(ctx, *cp)
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "套餐不存在")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "同名套餐已存在")
			return
		}
		if errors.Is(err, model.ErrInvalidTrafficRate) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "更新套餐失败: "+err.Error())
		return
	}

	_ = s.store.DeletePlanSyncState(ctx, id)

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

// persistQuotaOverridesAfterAdminUserUpdate keeps user_quota_overrides aligned with explicit
// admin member edits and single-member plan switches without altering existing plan-switch semantics.
func (s *Server) persistQuotaOverridesAfterAdminUserUpdate(
	ctx context.Context,
	existing model.User,
	oldPlan, newPlan *model.Plan,
	planChanged, applyDefaults bool,
	explicitTraffic, explicitDevice bool,
) {
	prev, err := s.store.GetUserQuotaOverride(ctx, existing.ID)
	if err != nil {
		s.logger.Warn("read user quota override failed", "user", existing.Username, "error", err)
		return
	}

	customTraffic := prev.CustomTrafficLimit
	customDevice := prev.CustomDeviceLimit
	if !planChanged && oldPlan != nil {
		if existing.TrafficLimitBytes != oldPlan.TrafficLimitBytes() {
			customTraffic = true
		}
		if existing.DeviceLimit != oldPlan.DeviceLimit {
			customDevice = true
		}
	}
	if applyDefaults && newPlan != nil {
		if !explicitTraffic {
			customTraffic = false
		}
		if !explicitDevice {
			customDevice = false
		}
	}
	if explicitTraffic {
		customTraffic = true
	}
	if explicitDevice {
		customDevice = true
	}

	if err := s.store.SetUserQuotaOverride(ctx, existing.ID, customTraffic, customDevice); err != nil {
		s.logger.Warn("save user quota override failed", "user", existing.Username, "error", err)
	}
}
