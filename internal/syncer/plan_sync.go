package syncer

import (
	"context"
	"fmt"
	"sort"
	"strings"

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
	if pending == nil || pending.PlanID != plan.ID {
		return plan
	}
	if customPlan, ok := pending.UserPlans[u.ID]; ok {
		return customPlan
	}
	if pending.HasSyncedUser(u.ID) {
		return pending.TargetPlan
	}
	return pending.BasePlan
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
}

// ReconcileUserForPlanEdit synchronizes one bound member's 3x-ui clients during a plan edit.
// Order of mutations:
//  1. Add newly added unique inbounds (idempotent update if client already present).
//  2. Update retained unique inbounds ONLY when client is absent or client-level fields
//     (enable, limitIp, Flow) actually changed — pure public_host/IP/remark changes perform 0 writes.
//  3. Before deleting removed unique inbounds, invoke persistSettledBeforeDelete with the settled
//     pre-delete raw baseline, and after each deleted inbound subtract its raw traffic so even
//     mid-user multi-inbound deletion failures never double-bill or lose traffic on retry.
//  4. Compute a jump-free raw traffic baseline across newPlan's unique inbounds.
func (s *Syncer) ReconcileUserForPlanEdit(
	ctx context.Context,
	snap *PlanSyncSnapshot,
	oldUser, updatedUser model.User,
	oldPlan, newPlan model.Plan,
	persistSettledBeforeDelete func(rawUp, rawDown int64) error,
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

	// 1. Add newly added unique inbounds first (non-destructive if any add fails).
	for _, id := range diff.AddedInboundIDs {
		b := diff.NewUnique[id]
		in, exists := snap.InboundMap[id]
		if !exists {
			return res, fmt.Errorf("inbound %d not found in 3x-ui", id)
		}
		spec := buildClientSpec(updatedUser, b, in, desiredEnable)
		present := inboundHasClient(in, spec.Email, spec.ClientKey())
		if present {
			if err := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); err != nil {
				if addErr := snap.Client.AddClient(ctx, spec); addErr != nil {
					return res, fmt.Errorf("sync added inbound %d: %w", id, err)
				}
				res.AddedCalls++
			} else {
				res.UpdatedCalls++
			}
		} else {
			if err := snap.Client.AddClient(ctx, spec); err != nil {
				if updErr := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); updErr != nil {
					return res, fmt.Errorf("add inbound %d: %w", id, err)
				}
				res.UpdatedCalls++
			} else {
				res.AddedCalls++
			}
		}
	}

	// 2. Update retained unique inbounds ONLY when client is missing or client-level fields changed.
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
			if err := snap.Client.AddClient(ctx, spec); err != nil {
				if updErr := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); updErr != nil {
					return res, fmt.Errorf("provision missing retained inbound %d: %w", id, err)
				}
				res.UpdatedCalls++
			} else {
				res.AddedCalls++
			}
			continue
		}

		if enableChanged || enableDrift || deviceLimitChanged || flowChanged {
			if err := snap.Client.UpdateClient(ctx, spec.ClientKey(), spec); err != nil {
				if addErr := snap.Client.AddClient(ctx, spec); addErr != nil {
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
		if persistSettledBeforeDelete != nil {
			if err := persistSettledBeforeDelete(runningRawUp, runningRawDown); err != nil {
				return res, fmt.Errorf("persist settled traffic before delete: %w", err)
			}
		}

		for _, id := range diff.RemovedInboundIDs {
			b := diff.OldUnique[id]
			in, exists := snap.InboundMap[id]
			if !exists {
				continue
			}
			spec := buildClientSpec(updatedUser, b, in, false)
			if !inboundHasClient(in, spec.Email, spec.ClientKey()) {
				continue
			}
			if delErr := snap.Client.DeleteClient(ctx, id, spec.Email, spec.ClientKey()); delErr != nil {
				return res, fmt.Errorf("delete inbound %d client: %w", id, delErr)
			}
			res.DeletedCalls++

			remUp, remDown, _ := inboundRawTrafficForUser(oldUser, id, snap.StatsByInboundEmail, snap.StatsByEmail)
			runningRawUp -= remUp
			if runningRawUp < 0 {
				runningRawUp = 0
			}
			runningRawDown -= remDown
			if runningRawDown < 0 {
				runningRawDown = 0
			}
			if persistSettledBeforeDelete != nil {
				if err := persistSettledBeforeDelete(runningRawUp, runningRawDown); err != nil {
					return res, fmt.Errorf("checkpoint raw baseline after deleting inbound %d: %w", id, err)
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

	freshInbounds, err := snap.Client.ListInbounds(ctx)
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
