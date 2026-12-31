package syncer

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// NormalizeResetCycle normalizes an empty reset cycle to the default monthly cycle.
func NormalizeResetCycle(cycle string) string {
	c := strings.TrimSpace(cycle)
	if c == "" {
		return model.ResetCycleMonthly
	}
	return c
}

// PlanInboundDiff summarizes unique-inbound differences between two plans' resolved bindings.
// It operates purely on []model.PlanInboundBinding and has no dependency on node_ids.
type PlanInboundDiff struct {
	AddedInboundIDs       []int
	RemovedInboundIDs     []int
	RetainedInboundIDs    []int
	FlowChangedInboundIDs []int
	OldUnique             map[int]model.PlanInboundBinding
	NewUnique             map[int]model.PlanInboundBinding
	NewUniqueOrdered      []model.PlanInboundBinding
}

// HasInboundSetChange reports whether any unique 3x-ui inbound ID was added or removed.
func (d PlanInboundDiff) HasInboundSetChange() bool {
	return len(d.AddedInboundIDs) > 0 || len(d.RemovedInboundIDs) > 0
}

// HasFlowChange reports whether any retained unique inbound changed its effective Flow value.
func (d PlanInboundDiff) HasFlowChange() bool {
	return len(d.FlowChangedInboundIDs) > 0
}

// HasClientRelevantChange reports whether 3x-ui client membership or per-inbound Flow changed.
func (d PlanInboundDiff) HasClientRelevantChange() bool {
	return d.HasInboundSetChange() || d.HasFlowChange()
}

// DiffPlanInbounds computes deduplicated inbound additions, removals, retentions, and Flow diffs.
func DiffPlanInbounds(oldBindings, newBindings []model.PlanInboundBinding) PlanInboundDiff {
	oldList := uniqueInboundBindings(oldBindings)
	newList := uniqueInboundBindings(newBindings)

	oldMap := make(map[int]model.PlanInboundBinding, len(oldList))
	for _, b := range oldList {
		oldMap[b.InboundID] = b
	}
	newMap := make(map[int]model.PlanInboundBinding, len(newList))
	for _, b := range newList {
		newMap[b.InboundID] = b
	}

	diff := PlanInboundDiff{
		AddedInboundIDs:       []int{},
		RemovedInboundIDs:     []int{},
		RetainedInboundIDs:    []int{},
		FlowChangedInboundIDs: []int{},
		OldUnique:             oldMap,
		NewUnique:             newMap,
		NewUniqueOrdered:      newList,
	}

	for id, nb := range newMap {
		if ob, ok := oldMap[id]; ok {
			diff.RetainedInboundIDs = append(diff.RetainedInboundIDs, id)
			if strings.TrimSpace(ob.Flow) != strings.TrimSpace(nb.Flow) {
				diff.FlowChangedInboundIDs = append(diff.FlowChangedInboundIDs, id)
			}
		} else {
			diff.AddedInboundIDs = append(diff.AddedInboundIDs, id)
		}
	}
	for id := range oldMap {
		if _, ok := newMap[id]; !ok {
			diff.RemovedInboundIDs = append(diff.RemovedInboundIDs, id)
		}
	}

	sort.Ints(diff.AddedInboundIDs)
	sort.Ints(diff.RemovedInboundIDs)
	sort.Ints(diff.RetainedInboundIDs)
	sort.Ints(diff.FlowChangedInboundIDs)
	return diff
}

// RemoveInboundFromPlan returns a shallow copy of p with all bindings and node_ids
// referencing inboundID removed so subscriptions, dashboards, probes, and retries never
// re-expand an inbound that was already removed from 3x-ui.
func RemoveInboundFromPlan(p model.Plan, inboundID int) model.Plan {
	out := p
	filtered := make([]model.PlanInboundBinding, 0, len(p.InboundBindings))
	for _, b := range p.InboundBindings {
		if b.InboundID == inboundID {
			continue
		}
		filtered = append(filtered, b)
	}
	out.InboundBindings = filtered
	if len(p.NodeIDs) > 0 {
		filteredNodeIDs := make([]int, 0, len(p.NodeIDs))
		for _, nid := range p.NodeIDs {
			if nid == inboundID {
				continue
			}
			filteredNodeIDs = append(filteredNodeIDs, nid)
		}
		out.NodeIDs = filteredNodeIDs
	} else {
		out.NodeIDs = []int{}
	}
	return out
}

// PlansEqualForSync reports whether two plans have identical member-syncing semantics
// (quota, traffic multiplier, device limit, reset cycle, unique inbounds and effective Flow).
func PlansEqualForSync(a, b model.Plan) bool {
	if a.TrafficLimitBytes() != b.TrafficLimitBytes() {
		return false
	}
	if a.TrafficRateX10() != b.TrafficRateX10() {
		return false
	}
	if a.DeviceLimit != b.DeviceLimit {
		return false
	}
	if NormalizeResetCycle(a.ResetCycle) != NormalizeResetCycle(b.ResetCycle) {
		return false
	}
	return !DiffPlanInbounds(a.InboundBindings, b.InboundBindings).HasClientRelevantChange()
}

// EffectivePlanForUser returns the plan definition currently active for u, accounting for
// any in-progress / partially-failed plan sync checkpoint.
func EffectivePlanForUser(u model.User, plan model.Plan, pending *store.PlanSyncState) model.Plan {
	return pending.EffectivePlanForUser(u.ID, plan)
}

// PlanSyncSnapshot captures a read-only 3x-ui inbound & traffic stats snapshot for preview or batch plan sync.
type PlanSyncSnapshot struct {
	Client              *xui.Client
	XUIConfigured       bool
	InboundMap          map[int]xui.Inbound
	StatsByInboundEmail map[int]map[string]xui.ClientTraffic
	StatsByEmail        map[string]xui.ClientTraffic
}

// LoadPlanSyncSnapshot reads current 3x-ui inbounds and per-client traffic counters without mutating anything.
func (s *Syncer) LoadPlanSyncSnapshot(ctx context.Context) (*PlanSyncSnapshot, error) {
	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		if err == xui.ErrNotConfigured {
			return &PlanSyncSnapshot{XUIConfigured: false}, nil
		}
		return nil, err
	}
	inbounds, err := cli.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	inboundMap, statsByInboundEmail, statsByEmail := buildTrafficStatsMaps(inbounds)
	return &PlanSyncSnapshot{
		Client:              cli,
		XUIConfigured:       true,
		InboundMap:          inboundMap,
		StatsByInboundEmail: statsByInboundEmail,
		StatsByEmail:        statsByEmail,
	}, nil
}

// EstimateSettledTraffic calculates what a user's billed traffic becomes after settling
// unsynced raw traffic on oldPlan at oldPlan's traffic multiplier using snap.
func EstimateSettledTraffic(u model.User, oldPlan model.Plan, snap *PlanSyncSnapshot) (settledUp, settledDown, settledUsed, curRawUp, curRawDown int64, ok bool) {
	if snap == nil || !snap.XUIConfigured || len(oldPlan.InboundBindings) == 0 {
		return u.TrafficUpBytes, u.TrafficDownBytes, u.TrafficUsedBytes, u.RawTrafficUpBytes, u.RawTrafficDownBytes, false
	}
	curRawUp, curRawDown = aggregateUserPlanRawTraffic(u, &oldPlan, snap.StatsByInboundEmail, snap.StatsByEmail)
	deltaUp := curRawUp - u.RawTrafficUpBytes
	if curRawUp < u.RawTrafficUpBytes {
		deltaUp = curRawUp
	}
	deltaDown := curRawDown - u.RawTrafficDownBytes
	if curRawDown < u.RawTrafficDownBytes {
		deltaDown = curRawDown
	}
	rateX10 := oldPlan.TrafficRateX10()
	billedDeltaUp := model.ScaleTrafficBytes(deltaUp, rateX10)
	billedDeltaDown := model.ScaleTrafficBytes(deltaDown, rateX10)
	settledUp = model.SaturatingAddInt64(u.TrafficUpBytes, billedDeltaUp)
	settledDown = model.SaturatingAddInt64(u.TrafficDownBytes, billedDeltaDown)
	settledUsed = model.SaturatingAddInt64(settledUp, settledDown)
	return settledUp, settledDown, settledUsed, curRawUp, curRawDown, true
}

func inboundClientEnableState(in xui.Inbound, email string) (known bool, enabled bool) {
	for _, st := range in.ClientStats {
		if st.Email == email {
			return true, st.Enable
		}
	}
	return false, false
}

func inboundRawTrafficForUser(u model.User, inboundID int, statsByInboundEmail map[int]map[string]xui.ClientTraffic, statsByEmail map[string]xui.ClientTraffic) (up, down int64, matched bool) {
	email := xui.ClientEmailForInbound(u.XUIEmail, inboundID)
	if em, ok := statsByInboundEmail[inboundID]; ok {
		if tr, found := em[email]; found {
			up, down = tr.Up, tr.Down
			if up < 0 {
				up = 0
			}
			if down < 0 {
				down = 0
			}
			return up, down, true
		}
	}
	if tr, found := statsByEmail[email]; found {
		up, down = tr.Up, tr.Down
		if up < 0 {
			up = 0
		}
		if down < 0 {
			down = 0
		}
		return up, down, true
	}
	return 0, 0, false
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// ReconcilePlanUserResult holds the 3x-ui reconciliation outcome and refreshed raw traffic baseline for one user.
type ReconcilePlanUserResult struct {
	XUIConfigured  bool
	RawTrafficUp   int64
	RawTrafficDown int64
	AddedCalls     int
	UpdatedCalls   int
	DeletedCalls   int
	CheckpointErr  error
}

// ReconcilePlanUserOptions configures mid-flight durability callbacks, residual cleanup, and
// rollback reconciliation for ReconcileUserForPlanEditWithOptions.
type ReconcilePlanUserOptions struct {
	// ExtraDeleteBindings are residual newly-added inbounds from an earlier interrupted attempt
	// that are NOT part of oldPlan and NOT part of newPlan; they are deleted in Phase 3 without
	// deducting from oldPlan's raw traffic baseline.
	ExtraDeleteBindings []model.PlanInboundBinding
	// ForceUpdateRetained forces updating retained inbounds (used during rollback after a
	// mid-user failure where retained client settings such as enable/limitIp/flow may have drifted).
	ForceUpdateRetained bool

	// OnBeforeAddPhase is invoked before creating any newly added inbounds in 3x-ui.
	OnBeforeAddPhase func(addedBindings []model.PlanInboundBinding) error
	// OnAddPhaseRollbackResult is invoked if Phase 1 or Phase 2 fails after best-effort cleanup
	// of freshly created inbounds. cleanedUpIDs were confirmed deleted in 3x-ui; neverAttemptedIDs
	// were never sent to 3x-ui in this attempt; retainedDirty indicates Phase 2 started mutating.
	OnAddPhaseRollbackResult func(cleanedUpIDs []int, neverAttemptedIDs []int, retainedDirty bool) error
	// OnBeforeUpdatePhase is invoked immediately before mutating the first retained inbound.
	OnBeforeUpdatePhase func() error
	// OnBeforeDeleteOldInbound is invoked right before calling DeleteClient on a removed old inbound,
	// recording its pre-delete raw traffic counters in case DeleteClient is interrupted in-flight.
	OnBeforeDeleteOldInbound func(inboundID int, remUp, remDown int64) error
	// OnPersistSettledBeforeDelete is invoked before deleting removed old inbounds (deletedInboundID == 0)
	// and after each removed old inbound is deleted (deletedInboundID > 0).
	OnPersistSettledBeforeDelete func(rawUp, rawDown int64, deletedInboundID int) error
	// OnResidualInboundDeleted is invoked after each ExtraDeleteBindings inbound is deleted/verified absent.
	OnResidualInboundDeleted func(deletedInboundID int) error
}

// ReconcileUserForPlanEdit synchronizes one bound member's 3x-ui clients during a plan edit.
func (s *Syncer) ReconcileUserForPlanEdit(
	ctx context.Context,
	snap *PlanSyncSnapshot,
	oldUser, updatedUser model.User,
	oldPlan, newPlan model.Plan,
	persistSettledBeforeDelete func(rawUp, rawDown int64) error,
) (ReconcilePlanUserResult, error) {
	var opts ReconcilePlanUserOptions
	if persistSettledBeforeDelete != nil {
		opts.OnPersistSettledBeforeDelete = func(rawUp, rawDown int64, _ int) error {
			return persistSettledBeforeDelete(rawUp, rawDown)
		}
	}
	return s.ReconcileUserForPlanEditWithOptions(ctx, snap, oldUser, updatedUser, oldPlan, newPlan, opts)
}

// ReconcileUserForPlanEditWithOptions synchronizes one bound member's 3x-ui clients during a plan edit.
// Order of mutations:
//  1. Add newly added unique inbounds first (with pre-add intent callback and best-effort cleanup on failure).
//  2. Update retained unique inbounds ONLY when client is absent, ForceUpdateRetained is set, or
//     client-level fields (enable, limitIp, Flow) actually changed — pure public_host/IP/remark changes perform 0 writes.
//  3. Before deleting removed unique inbounds, invoke OnPersistSettledBeforeDelete with the settled
//     pre-delete raw baseline, and after each deleted inbound subtract its raw traffic and checkpoint;
//     then delete any ExtraDeleteBindings residual inbounds without touching oldPlan's raw baseline.
//  4. Compute a jump-free raw traffic baseline across newPlan's unique inbounds.
func (s *Syncer) ReconcileUserForPlanEditWithOptions(
	ctx context.Context,
	snap *PlanSyncSnapshot,
	oldUser, updatedUser model.User,
	oldPlan, newPlan model.Plan,
	opts ReconcilePlanUserOptions,
) (ReconcilePlanUserResult, error) {
	if snap == nil || !snap.XUIConfigured || snap.Client == nil {
		return ReconcilePlanUserResult{XUIConfigured: false}, nil
	}

	diff := DiffPlanInbounds(oldPlan.InboundBindings, newPlan.InboundBindings)
	desiredEnable := updatedUser.Status == model.UserStatusActive
	oldEnable := oldUser.Status == model.UserStatusActive
	enableChanged := oldEnable != desiredEnable
	deviceLimitChanged := oldUser.DeviceLimit != updatedUser.DeviceLimit

	res := ReconcilePlanUserResult{XUIConfigured: true}

	type createdSpec struct {
		binding model.PlanInboundBinding
		spec    xui.ClientSpec
	}
	var freshlyAdded []createdSpec

	cleanupFreshlyAdded := func() []int {
		if len(freshlyAdded) == 0 {
			return nil
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		cleaned := make([]int, 0, len(freshlyAdded))
		for i := len(freshlyAdded) - 1; i >= 0; i-- {
			item := freshlyAdded[i]
			if delErr := snap.Client.DeleteClient(cleanupCtx, item.binding.InboundID, item.spec.Email, item.spec.ClientKey()); delErr == nil {
				res.DeletedCalls++
				cleaned = append(cleaned, item.binding.InboundID)
			}
		}
		return cleaned
	}

	// 1. Add newly added unique inbounds first (non-destructive if any add fails).
	if len(diff.AddedInboundIDs) > 0 {
		addedBindings := make([]model.PlanInboundBinding, 0, len(diff.AddedInboundIDs))
		for _, id := range diff.AddedInboundIDs {
			if _, exists := snap.InboundMap[id]; !exists {
				return res, fmt.Errorf("inbound %d not found in 3x-ui", id)
			}
			addedBindings = append(addedBindings, diff.NewUnique[id])
		}
		if opts.OnBeforeAddPhase != nil {
			if err := opts.OnBeforeAddPhase(addedBindings); err != nil {
				res.CheckpointErr = err
				return res, fmt.Errorf("persist pre-add checkpoint: %w", err)
			}
		}

		for idx, id := range diff.AddedInboundIDs {
			if err := ctx.Err(); err != nil {
				cleaned := cleanupFreshlyAdded()
				neverAttempted := append([]int(nil), diff.AddedInboundIDs[idx:]...)
				if opts.OnAddPhaseRollbackResult != nil {
					if cbErr := opts.OnAddPhaseRollbackResult(cleaned, neverAttempted, false); cbErr != nil {
						res.CheckpointErr = cbErr
					}
				}
				return res, fmt.Errorf("add inbound %d aborted: %w", id, err)
			}
			b := diff.NewUnique[id]
			in := snap.InboundMap[id]
			spec := buildClientSpec(updatedUser, b, in, desiredEnable)
			present := inboundHasClient(in, spec.Email, spec.ClientKey())
			if present {
				if err := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); err != nil {
					if addErr := snap.Client.AddClient(ctx, spec); addErr != nil {
						cleaned := cleanupFreshlyAdded()
						neverAttempted := append([]int(nil), diff.AddedInboundIDs[idx+1:]...)
						if opts.OnAddPhaseRollbackResult != nil {
							if cbErr := opts.OnAddPhaseRollbackResult(cleaned, neverAttempted, false); cbErr != nil {
								res.CheckpointErr = cbErr
							}
						}
						return res, fmt.Errorf("sync added inbound %d: %w", id, err)
					}
					res.AddedCalls++
					freshlyAdded = append(freshlyAdded, createdSpec{binding: b, spec: spec})
				} else {
					res.UpdatedCalls++
				}
			} else {
				if err := snap.Client.AddClient(ctx, spec); err != nil {
					if updErr := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); updErr != nil {
						cleaned := cleanupFreshlyAdded()
						neverAttempted := append([]int(nil), diff.AddedInboundIDs[idx+1:]...)
						if opts.OnAddPhaseRollbackResult != nil {
							if cbErr := opts.OnAddPhaseRollbackResult(cleaned, neverAttempted, false); cbErr != nil {
								res.CheckpointErr = cbErr
							}
						}
						return res, fmt.Errorf("add inbound %d: %w", id, err)
					}
					res.UpdatedCalls++
				} else {
					res.AddedCalls++
					freshlyAdded = append(freshlyAdded, createdSpec{binding: b, spec: spec})
				}
			}
		}
	}

	// 2. Update retained unique inbounds ONLY when client is missing, ForceUpdateRetained is set, or client-level fields changed.
	updatePhaseMarked := false
	markUpdatePhase := func() error {
		if updatePhaseMarked {
			return nil
		}
		updatePhaseMarked = true
		if opts.OnBeforeUpdatePhase != nil {
			if err := opts.OnBeforeUpdatePhase(); err != nil {
				res.CheckpointErr = err
				return fmt.Errorf("persist pre-update checkpoint: %w", err)
			}
		}
		return nil
	}

	for _, id := range diff.RetainedInboundIDs {
		b := diff.NewUnique[id]
		oldB := diff.OldUnique[id]
		in, exists := snap.InboundMap[id]
		if !exists {
			continue
		}
		spec := buildClientSpec(updatedUser, b, in, desiredEnable)
		present := inboundHasClient(in, spec.Email, spec.ClientKey())
		flowChanged := strings.TrimSpace(oldB.Flow) != strings.TrimSpace(b.Flow)
		knownEn, curEn := inboundClientEnableState(in, spec.Email)
		enableDrift := knownEn && curEn != desiredEnable

		if !present {
			if err := ctx.Err(); err != nil {
				cleaned := cleanupFreshlyAdded()
				if opts.OnAddPhaseRollbackResult != nil {
					if cbErr := opts.OnAddPhaseRollbackResult(cleaned, nil, updatePhaseMarked); cbErr != nil {
						res.CheckpointErr = cbErr
					}
				}
				return res, fmt.Errorf("provision missing retained inbound %d aborted: %w", id, err)
			}
			if err := markUpdatePhase(); err != nil {
				cleaned := cleanupFreshlyAdded()
				if opts.OnAddPhaseRollbackResult != nil {
					_ = opts.OnAddPhaseRollbackResult(cleaned, nil, false)
				}
				return res, err
			}
			if err := snap.Client.AddClient(ctx, spec); err != nil {
				if updErr := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); updErr != nil {
					cleaned := cleanupFreshlyAdded()
					if opts.OnAddPhaseRollbackResult != nil {
						if cbErr := opts.OnAddPhaseRollbackResult(cleaned, nil, true); cbErr != nil {
							res.CheckpointErr = cbErr
						}
					}
					return res, fmt.Errorf("provision missing retained inbound %d: %w", id, err)
				}
				res.UpdatedCalls++
			} else {
				res.AddedCalls++
			}
			continue
		}

		if enableChanged || enableDrift || deviceLimitChanged || flowChanged || opts.ForceUpdateRetained {
			if err := ctx.Err(); err != nil {
				cleaned := cleanupFreshlyAdded()
				if opts.OnAddPhaseRollbackResult != nil {
					if cbErr := opts.OnAddPhaseRollbackResult(cleaned, nil, updatePhaseMarked); cbErr != nil {
						res.CheckpointErr = cbErr
					}
				}
				return res, fmt.Errorf("update retained inbound %d aborted: %w", id, err)
			}
			if err := markUpdatePhase(); err != nil {
				cleaned := cleanupFreshlyAdded()
				if opts.OnAddPhaseRollbackResult != nil {
					_ = opts.OnAddPhaseRollbackResult(cleaned, nil, false)
				}
				return res, err
			}
			if err := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); err != nil {
				if addErr := snap.Client.AddClient(ctx, spec); addErr != nil {
					cleaned := cleanupFreshlyAdded()
					if opts.OnAddPhaseRollbackResult != nil {
						if cbErr := opts.OnAddPhaseRollbackResult(cleaned, nil, true); cbErr != nil {
							res.CheckpointErr = cbErr
						}
					}
					return res, fmt.Errorf("update retained inbound %d: %w", id, err)
				}
				res.AddedCalls++
			} else {
				res.UpdatedCalls++
			}
		}
	}

	// 3. Delete removed unique inbounds last, persisting settled traffic & adjusted raw baseline
	// so even mid-deletion failure cannot lose or double-bill traffic.
	curOldRawUp, curOldRawDown := aggregateUserPlanRawTraffic(oldUser, &oldPlan, snap.StatsByInboundEmail, snap.StatsByEmail)
	if len(diff.RemovedInboundIDs) > 0 {
		runningRawUp, runningRawDown := curOldRawUp, curOldRawDown
		if opts.OnPersistSettledBeforeDelete != nil {
			if err := opts.OnPersistSettledBeforeDelete(runningRawUp, runningRawDown, 0); err != nil {
				res.CheckpointErr = err
				return res, fmt.Errorf("persist settled traffic before delete: %w", err)
			}
		}

		for _, id := range diff.RemovedInboundIDs {
			if err := ctx.Err(); err != nil {
				return res, fmt.Errorf("delete inbound %d aborted: %w", id, err)
			}
			b := diff.OldUnique[id]
			in, exists := snap.InboundMap[id]
			if !exists {
				if opts.OnPersistSettledBeforeDelete != nil {
					if err := opts.OnPersistSettledBeforeDelete(runningRawUp, runningRawDown, id); err != nil {
						res.CheckpointErr = err
						return res, fmt.Errorf("checkpoint after missing inbound %d: %w", id, err)
					}
				}
				continue
			}
			spec := buildClientSpec(updatedUser, b, in, false)
			if !inboundHasClient(in, spec.Email, spec.ClientKey()) {
				if opts.OnPersistSettledBeforeDelete != nil {
					if err := opts.OnPersistSettledBeforeDelete(runningRawUp, runningRawDown, id); err != nil {
						res.CheckpointErr = err
						return res, fmt.Errorf("checkpoint after absent inbound %d: %w", id, err)
					}
				}
				continue
			}
			remUp, remDown, _ := inboundRawTrafficForUser(oldUser, id, snap.StatsByInboundEmail, snap.StatsByEmail)
			if opts.OnBeforeDeleteOldInbound != nil {
				if err := opts.OnBeforeDeleteOldInbound(id, remUp, remDown); err != nil {
					res.CheckpointErr = err
					return res, fmt.Errorf("checkpoint pre-delete inbound %d: %w", id, err)
				}
			}
			if delErr := snap.Client.DeleteClient(ctx, id, spec.Email, spec.ClientKey()); delErr != nil {
				return res, fmt.Errorf("delete inbound %d client: %w", id, delErr)
			}
			res.DeletedCalls++

			runningRawUp -= remUp
			if runningRawUp < 0 {
				runningRawUp = 0
			}
			runningRawDown -= remDown
			if runningRawDown < 0 {
				runningRawDown = 0
			}
			if opts.OnPersistSettledBeforeDelete != nil {
				if err := opts.OnPersistSettledBeforeDelete(runningRawUp, runningRawDown, id); err != nil {
					res.CheckpointErr = err
					return res, fmt.Errorf("checkpoint raw baseline after deleting inbound %d: %w", id, err)
				}
			}
		}
	}

	// 3b. Delete any residual inbounds from earlier interrupted attempts that are not part of newPlan.
	// These inbounds were never part of oldPlan's raw traffic baseline, so deleting them must not deduct raw traffic.
	if len(opts.ExtraDeleteBindings) > 0 {
		removedSet := make(map[int]bool, len(diff.RemovedInboundIDs))
		for _, id := range diff.RemovedInboundIDs {
			removedSet[id] = true
		}
		extraMap := make(map[int]model.PlanInboundBinding)
		for _, b := range opts.ExtraDeleteBindings {
			if b.InboundID <= 0 {
				continue
			}
			if _, inNew := diff.NewUnique[b.InboundID]; inNew {
				continue
			}
			if removedSet[b.InboundID] {
				continue
			}
			if _, exists := extraMap[b.InboundID]; !exists {
				extraMap[b.InboundID] = b
			}
		}
		extraIDs := make([]int, 0, len(extraMap))
		for id := range extraMap {
			extraIDs = append(extraIDs, id)
		}
		sort.Ints(extraIDs)

		for _, id := range extraIDs {
			if err := ctx.Err(); err != nil {
				return res, fmt.Errorf("delete residual inbound %d aborted: %w", id, err)
			}
			b := extraMap[id]
			if in, exists := snap.InboundMap[id]; exists {
				spec := buildClientSpec(updatedUser, b, in, false)
				if inboundHasClient(in, spec.Email, spec.ClientKey()) {
					if delErr := snap.Client.DeleteClient(ctx, id, spec.Email, spec.ClientKey()); delErr != nil {
						return res, fmt.Errorf("delete residual inbound %d client: %w", id, delErr)
					}
					res.DeletedCalls++
				}
			}
			if opts.OnResidualInboundDeleted != nil {
				if err := opts.OnResidualInboundDeleted(id); err != nil {
					res.CheckpointErr = err
					return res, fmt.Errorf("checkpoint after deleting residual inbound %d: %w", id, err)
				}
			}
		}
	}

	// 4. Compute jump-free raw traffic baseline across newPlan's unique inbounds.
	if len(diff.NewUniqueOrdered) == 0 {
		res.RawTrafficUp = 0
		res.RawTrafficDown = 0
		return res, nil
	}
	if !diff.HasInboundSetChange() {
		res.RawTrafficUp = curOldRawUp
		res.RawTrafficDown = curOldRawDown
		return res, nil
	}

	// All 3x-ui mutations for this user have already completed; use a bounded detached context
	// for the read-only baseline refresh so a late client disconnect cannot strand this user.
	refreshCtx, refreshCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	freshInbounds, err := snap.Client.ListInbounds(refreshCtx)
	refreshCancel()
	if err != nil {
		return res, fmt.Errorf("refresh inbounds after plan edit: %w", err)
	}
	_, freshByInbound, freshByEmail := buildTrafficStatsMaps(freshInbounds)

	var newRawUp, newRawDown int64
	matchedAny := false
	for _, b := range diff.NewUniqueOrdered {
		freshUp, freshDown, freshMatched := inboundRawTrafficForUser(updatedUser, b.InboundID, freshByInbound, freshByEmail)
		if freshMatched {
			matchedAny = true
		}
		if _, retained := diff.OldUnique[b.InboundID]; retained {
			preUp, preDown, preMatched := inboundRawTrafficForUser(oldUser, b.InboundID, snap.StatsByInboundEmail, snap.StatsByEmail)
			if preMatched {
				matchedAny = true
			}
			// Preserve any live traffic accrued on retained inbounds during the mutation window
			// while still handling an upstream counter reset if fresh < pre.
			newRawUp += minInt64(preUp, freshUp)
			newRawDown += minInt64(preDown, freshDown)
		} else {
			// Newly added inbound: absorb any pre-existing counter into baseline to avoid baseline jumps.
			newRawUp += freshUp
			newRawDown += freshDown
		}
	}
	if !matchedAny {
		newRawUp, newRawDown = aggregateUserPlanRawTraffic(updatedUser, &newPlan, freshByInbound, freshByEmail)
	}
	res.RawTrafficUp = newRawUp
	res.RawTrafficDown = newRawDown
	return res, nil
}

// ReconcilePendingDeleteForUser resolves any in-flight DeleteClient intent recorded in pending
// against the current 3x-ui inboundMap. If the target inbound client is already absent in 3x-ui,
// its pre-delete raw traffic is deducted from u's raw baseline and removed from u's effective plan
// atomically in SQLite so neither SyncOnce nor retry/rollback double-bills remaining inbounds.
func (s *Syncer) ReconcilePendingDeleteForUser(
	ctx context.Context,
	u model.User,
	plan model.Plan,
	pending *store.PlanSyncState,
	inboundMap map[int]xui.Inbound,
) (model.User, model.Plan, bool, error) {
	eff := EffectivePlanForUser(u, plan, pending)
	if pending == nil || pending.PlanID != plan.ID {
		return u, eff, false, nil
	}
	pd, hasPending := pending.UserPendingDeletes[u.ID]
	if !hasPending || pd.InboundID <= 0 {
		return u, eff, false, nil
	}

	clientStillPresent := false
	if in, exists := inboundMap[pd.InboundID]; exists {
		var binding model.PlanInboundBinding
		for _, b := range eff.InboundBindings {
			if b.InboundID == pd.InboundID {
				binding = b
				break
			}
		}
		if binding.InboundID == 0 {
			binding = model.PlanInboundBinding{InboundID: pd.InboundID}
		}
		spec := buildClientSpec(u, binding, in, false)
		clientStillPresent = inboundHasClient(in, spec.Email, spec.ClientKey())
	}

	delete(pending.UserPendingDeletes, u.ID)
	dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer dcancel()

	if clientStillPresent {
		if pending.IsEmpty() {
			if err := s.store.DeletePlanSyncState(dctx, pending.PlanID); err != nil {
				return u, eff, false, err
			}
		} else {
			if err := s.store.SavePlanSyncState(dctx, *pending); err != nil {
				return u, eff, false, err
			}
		}
		return u, eff, false, nil
	}

	// DeleteClient already took effect in 3x-ui before the previous attempt was interrupted.
	adjRawUp := u.RawTrafficUpBytes - pd.RawUp
	if adjRawUp < 0 {
		adjRawUp = 0
	}
	adjRawDown := u.RawTrafficDownBytes - pd.RawDown
	if adjRawDown < 0 {
		adjRawDown = 0
	}
	eff = RemoveInboundFromPlan(eff, pd.InboundID)
	if pending.UserPlans == nil {
		pending.UserPlans = make(map[int64]model.Plan)
	}
	pending.UserPlans[u.ID] = eff
	if err := s.store.CommitPlanSyncUserTrafficAndState(dctx, u.ID, u.TrafficUpBytes, u.TrafficDownBytes, adjRawUp, adjRawDown, pending); err != nil {
		return u, eff, false, err
	}
	u.RawTrafficUpBytes = adjRawUp
	u.RawTrafficDownBytes = adjRawDown
	return u, eff, true, nil
}
