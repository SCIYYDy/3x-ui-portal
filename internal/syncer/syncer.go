package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// PlanChangeSyncResult captures the 3x-ui reconciliation outcome and the fresh raw traffic
// baseline across the user's new plan inbounds.
type PlanChangeSyncResult struct {
	XUIConfigured  bool
	RawTrafficUp   int64
	RawTrafficDown int64
}

type SyncReport struct {
	Skipped           bool      `json:"skipped"`
	SyncedUsers       int       `json:"synced_users"`
	DisabledExpired   int       `json:"disabled_expired"`
	DisabledExceeded  int       `json:"disabled_exceeded"`
	ResetUsers        int       `json:"reset_users"`
	Errors            []string  `json:"errors,omitempty"`
	CompletedAt       time.Time `json:"completed_at"`
}

type Syncer struct {
	store    *store.Store
	interval time.Duration
	logger   *slog.Logger

	opMu       sync.Mutex
	mu         sync.Mutex
	lastReport *SyncReport
}

// Lock serializes 3x-ui + store user traffic/plan/credential mutations against SyncOnce.
func (s *Syncer) Lock() {
	if s != nil {
		s.opMu.Lock()
	}
}

// Unlock releases the serialization lock acquired by Lock.
func (s *Syncer) Unlock() {
	if s != nil {
		s.opMu.Unlock()
	}
}

func New(st *store.Store, interval time.Duration, logger *slog.Logger) *Syncer {
	if interval < 5*time.Second {
		interval = 60 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Syncer{
		store:    st,
		interval: interval,
		logger:   logger,
	}
}

func (s *Syncer) LastReport() *SyncReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastReport == nil {
		return nil
	}
	cp := *s.lastReport
	return &cp
}

func (s *Syncer) Run(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	// Initial sync shortly after startup.
	if _, err := s.SyncOnce(ctx, time.Now().UTC()); err != nil {
		s.logger.Warn("initial traffic sync finished with error", "error", err)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.SyncOnce(ctx, time.Now().UTC()); err != nil {
				s.logger.Warn("periodic traffic sync error", "error", err)
			}
		}
	}
}

func (s *Syncer) newXUIClient(ctx context.Context) (*xui.Client, model.SiteSettings, error) {
	cfg, err := s.store.GetSiteSettings(ctx)
	if err != nil {
		return nil, cfg, err
	}
	if cfg.XUI.BaseURL == "" {
		return nil, cfg, xui.ErrNotConfigured
	}
	cli, err := xui.NewClient(cfg.XUI)
	if err != nil {
		return nil, cfg, err
	}
	return cli, cfg, nil
}

// SyncOnce aggregates multi-inbound traffic from 3x-ui, enforces quota & expiry, and executes scheduled resets.
func (s *Syncer) SyncOnce(ctx context.Context, now time.Time) (SyncReport, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	if now.IsZero() {
		now = time.Now().UTC()
	}
	report := SyncReport{CompletedAt: now}

	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		if err == xui.ErrNotConfigured {
			report.Skipped = true
			s.saveReport(report)
			return report, nil
		}
		report.Errors = append(report.Errors, err.Error())
		s.saveReport(report)
		return report, err
	}

	inbounds, err := cli.ListInbounds(ctx)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("list inbounds: %v", err))
		s.saveReport(report)
		return report, err
	}

	inboundMap, statsByInboundEmail, statsByEmail := buildTrafficStatsMaps(inbounds)

	plans, err := s.store.ListPlans(ctx)
	if err != nil {
		return report, err
	}
	planMap := make(map[int64]model.Plan, len(plans))
	for _, p := range plans {
		planMap[p.ID] = p
	}
	pendingSyncs, err := s.store.ListPlanSyncStates(ctx)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("list plan sync states: %v", err))
		s.saveReport(report)
		return report, err
	}

	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return report, err
	}

	for _, u := range users {
		if u.PlanID == nil {
			continue
		}
		plan, hasPlan := planMap[*u.PlanID]
		if !hasPlan {
			continue
		}
		pending := pendingSyncs[plan.ID]
		if pending != nil {
			var pdErr error
			u, plan, _, pdErr = s.ReconcilePendingDeleteForUser(ctx, u, plan, pending, inboundMap)
			if pdErr != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("reconcile pending delete %s: %v", u.Username, pdErr))
				continue
			}
		} else {
			plan = EffectivePlanForUser(u, plan, nil)
		}
		report.SyncedUsers++

		// 1. Check scheduled periodic reset (when not expired and not manually disabled)
		expired := u.ExpiresAt != nil && !now.Before(*u.ExpiresAt)
		if !expired && u.Status != model.UserStatusDisabled && u.NextResetAt != nil && !now.Before(*u.NextResetAt) {
			resetErr := s.resetUserInbounds(ctx, cli, u, plan, inboundMap)
			if resetErr != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("reset %s: %v", u.Username, resetErr))
			} else {
				nextReset := model.ComputeNextReset(now, plan.ResetCycle)
				if err := s.store.ResetUserTrafficAndSchedule(ctx, u.ID, nextReset, model.UserStatusActive); err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("save reset %s: %v", u.Username, err))
				} else {
					if u.Status == model.UserStatusTrafficExceeded {
						u.Status = model.UserStatusActive
						if err := s.setUserEnabledInbounds(ctx, cli, u, plan, inboundMap, true); err != nil {
							report.Errors = append(report.Errors, fmt.Sprintf("re-enable %s: %v", u.Username, err))
						}
					}
					u.TrafficUpBytes = 0
					u.TrafficDownBytes = 0
					u.TrafficUsedBytes = 0
					u.RawTrafficUpBytes = 0
					u.RawTrafficDownBytes = 0
					u.NextResetAt = nextReset
					report.ResetUsers++
					continue
				}
			}
		}

		// 2. Aggregate raw traffic across all bound inbounds and apply incremental plan rate billing.
		curRawUp, curRawDown := aggregateUserPlanRawTraffic(u, &plan, statsByInboundEmail, statsByEmail)

		deltaUp := curRawUp - u.RawTrafficUpBytes
		if curRawUp < u.RawTrafficUpBytes {
			// Upstream counter was reset or client recreated
			deltaUp = curRawUp
		}
		deltaDown := curRawDown - u.RawTrafficDownBytes
		if curRawDown < u.RawTrafficDownBytes {
			deltaDown = curRawDown
		}

		rateX10 := plan.TrafficRateX10()
		billedDeltaUp := model.ScaleTrafficBytes(deltaUp, rateX10)
		billedDeltaDown := model.ScaleTrafficBytes(deltaDown, rateX10)

		newUp := model.SaturatingAddInt64(u.TrafficUpBytes, billedDeltaUp)
		newDown := model.SaturatingAddInt64(u.TrafficDownBytes, billedDeltaDown)
		totalUsed := model.SaturatingAddInt64(newUp, newDown)

		if err := s.store.UpdateUserTrafficWithRaw(ctx, u.ID, newUp, newDown, curRawUp, curRawDown); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("update traffic %s: %v", u.Username, err))
		}

		// 3. Enforce expiry (never overwrite a manual admin disable)
		if expired {
			if u.Status != model.UserStatusExpired && u.Status != model.UserStatusDisabled {
				if err := s.setUserEnabledInbounds(ctx, cli, u, plan, inboundMap, false); err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("disable expired %s: %v", u.Username, err))
				}
				if err := s.store.UpdateUserStatus(ctx, u.ID, model.UserStatusExpired); err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("mark expired %s: %v", u.Username, err))
				} else {
					report.DisabledExpired++
				}
			}
			continue
		}

		// 4. Enforce traffic quota
		if u.TrafficLimitBytes > 0 && totalUsed >= u.TrafficLimitBytes {
			if u.Status != model.UserStatusTrafficExceeded && u.Status != model.UserStatusDisabled {
				if err := s.setUserEnabledInbounds(ctx, cli, u, plan, inboundMap, false); err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("disable exceeded %s: %v", u.Username, err))
				}
				if err := s.store.UpdateUserStatus(ctx, u.ID, model.UserStatusTrafficExceeded); err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("mark exceeded %s: %v", u.Username, err))
				} else {
					report.DisabledExceeded++
				}
			}
		}
	}

	s.saveReport(report)
	return report, nil
}

func (s *Syncer) saveReport(r SyncReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := r
	s.lastReport = &cp
}

func buildClientSpec(u model.User, b model.PlanInboundBinding, in xui.Inbound, enable bool) xui.ClientSpec {
	var expMs int64
	if u.ExpiresAt != nil {
		expMs = u.ExpiresAt.UnixMilli()
	}
	return xui.ClientSpec{
		InboundID:  b.InboundID,
		UUID:       u.ClientUUID,
		Password:   u.ClientUUID,
		Email:      xui.ClientEmailForInbound(u.XUIEmail, b.InboundID),
		Enable:     enable,
		LimitIP:    u.DeviceLimit,
		// Keep 3x-ui per-inbound totalGB unlimited (0) so portal syncer centrally enforces
		// multi-inbound aggregated and rate-multiplied quota (traffic_used_bytes >= traffic_limit_bytes).
		TotalGB:    0,
		ExpiryTime: expMs,
		Flow:       b.Flow,
		SubID:      fmt.Sprintf("%s-in%d", u.SubToken, b.InboundID),
		Protocol:   in.Protocol,
	}
}

func (s *Syncer) fetchInboundMap(ctx context.Context, cli *xui.Client) (map[int]xui.Inbound, error) {
	list, err := cli.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[int]xui.Inbound, len(list))
	for _, in := range list {
		m[in.ID] = in
	}
	return m, nil
}

// uniqueInboundBindings deduplicates plan inbound bindings by InboundID, preserving first-seen
// order so a single 3x-ui inbound bound to multiple public/CF endpoints only triggers one
// 3x-ui client mutation and is only counted once during traffic aggregation.
func uniqueInboundBindings(bindings []model.PlanInboundBinding) []model.PlanInboundBinding {
	if len(bindings) == 0 {
		return nil
	}
	seen := make(map[int]int, len(bindings))
	out := make([]model.PlanInboundBinding, 0, len(bindings))
	for _, b := range bindings {
		if idx, ok := seen[b.InboundID]; ok {
			if strings.TrimSpace(out[idx].Flow) == "" && strings.TrimSpace(b.Flow) != "" {
				out[idx].Flow = b.Flow
			}
			continue
		}
		seen[b.InboundID] = len(out)
		out = append(out, b)
	}
	return out
}

// ProvisionUser adds the user's client across all unique inbounds bound to the plan.
// If any inbound fails, previously added inbounds in this batch are rolled back.
func (s *Syncer) ProvisionUser(ctx context.Context, u model.User, plan model.Plan) error {
	bindings := uniqueInboundBindings(plan.InboundBindings)
	if len(bindings) == 0 {
		return nil
	}
	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		return err
	}
	inMap, err := s.fetchInboundMap(ctx, cli)
	if err != nil {
		return err
	}

	var created []xui.ClientSpec
	for _, b := range bindings {
		in := inMap[b.InboundID]
		spec := buildClientSpec(u, b, in, u.Status == model.UserStatusActive)
		if err := cli.AddClient(ctx, spec); err != nil {
			// Best-effort rollback of already provisioned inbounds
			for _, prev := range created {
				_ = cli.DeleteClient(ctx, prev.InboundID, prev.Email, prev.ClientKey())
			}
			return fmt.Errorf("provision inbound %d: %w", b.InboundID, err)
		}
		created = append(created, spec)
	}
	return nil
}

// RotateUserUUID updates all unique bound inbound clients with the user's new ClientUUID & SubToken.
func (s *Syncer) RotateUserUUID(ctx context.Context, u model.User, oldUUID string, plan model.Plan) error {
	bindings := uniqueInboundBindings(plan.InboundBindings)
	if len(bindings) == 0 {
		return nil
	}
	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		if err == xui.ErrNotConfigured {
			return nil
		}
		return err
	}
	inMap, err := s.fetchInboundMap(ctx, cli)
	if err != nil {
		return err
	}
	enabled := u.Status == model.UserStatusActive
	for _, b := range bindings {
		in := inMap[b.InboundID]
		spec := buildClientSpec(u, b, in, enabled)
		oldKey := oldUUID
		if in.Protocol == "shadowsocks" {
			oldKey = spec.Email
		}
		if err := cli.UpdateClient(ctx, oldKey, spec); err != nil {
			return fmt.Errorf("update inbound %d: %w", b.InboundID, err)
		}
	}
	return nil
}

func buildTrafficStatsMaps(inbounds []xui.Inbound) (map[int]xui.Inbound, map[int]map[string]xui.ClientTraffic, map[string]xui.ClientTraffic) {
	inboundMap := make(map[int]xui.Inbound, len(inbounds))
	statsByInboundEmail := make(map[int]map[string]xui.ClientTraffic, len(inbounds))
	statsByEmail := make(map[string]xui.ClientTraffic)
	for _, in := range inbounds {
		inboundMap[in.ID] = in
		em := make(map[string]xui.ClientTraffic, len(in.ClientStats))
		for _, st := range in.ClientStats {
			em[st.Email] = st
			statsByEmail[st.Email] = st
		}
		statsByInboundEmail[in.ID] = em
	}
	return inboundMap, statsByInboundEmail, statsByEmail
}

func aggregateUserPlanRawTraffic(u model.User, plan *model.Plan, statsByInboundEmail map[int]map[string]xui.ClientTraffic, statsByEmail map[string]xui.ClientTraffic) (int64, int64) {
	if plan == nil || len(plan.InboundBindings) == 0 {
		return 0, 0
	}
	bindings := uniqueInboundBindings(plan.InboundBindings)
	var curRawUp, curRawDown int64
	seenEmails := make(map[string]bool, len(bindings))
	for _, b := range bindings {
		email := xui.ClientEmailForInbound(u.XUIEmail, b.InboundID)
		if seenEmails[email] {
			continue
		}
		if em, ok := statsByInboundEmail[b.InboundID]; ok {
			if tr, found := em[email]; found {
				curRawUp += tr.Up
				curRawDown += tr.Down
				seenEmails[email] = true
				continue
			}
		}
		if tr, found := statsByEmail[email]; found {
			curRawUp += tr.Up
			curRawDown += tr.Down
			seenEmails[email] = true
		}
	}
	// Fallback: also count plain u.XUIEmail if no per-inbound stats matched
	if len(seenEmails) == 0 {
		if tr, found := statsByEmail[u.XUIEmail]; found {
			curRawUp += tr.Up
			curRawDown += tr.Down
		}
	}
	if curRawUp < 0 {
		curRawUp = 0
	}
	if curRawDown < 0 {
		curRawDown = 0
	}
	return curRawUp, curRawDown
}

func inboundHasClient(in xui.Inbound, email, clientKey string) bool {
	for _, st := range in.ClientStats {
		if st.Email == email {
			return true
		}
	}
	if strings.TrimSpace(in.Settings) == "" {
		return false
	}
	var settings struct {
		Clients []struct {
			ID       string `json:"id"`
			Email    string `json:"email"`
			Password string `json:"password"`
		} `json:"clients"`
	}
	if err := json.Unmarshal([]byte(in.Settings), &settings); err != nil {
		return false
	}
	for _, c := range settings.Clients {
		if (email != "" && c.Email == email) || (clientKey != "" && (c.ID == clientKey || c.Password == clientKey)) {
			return true
		}
	}
	return false
}

// SettleUserTrafficBeforePlanChange computes any unsynced raw traffic delta on oldPlan at oldPlan's
// multiplier so switching plans (including removing or replacing inbounds) never drops unsynced usage.
func (s *Syncer) SettleUserTrafficBeforePlanChange(ctx context.Context, u model.User, oldPlan *model.Plan) (billedUp, billedDown int64, settled bool, err error) {
	if oldPlan == nil || len(oldPlan.InboundBindings) == 0 {
		return u.TrafficUpBytes, u.TrafficDownBytes, false, nil
	}
	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		if err == xui.ErrNotConfigured {
			return u.TrafficUpBytes, u.TrafficDownBytes, false, nil
		}
		return u.TrafficUpBytes, u.TrafficDownBytes, false, err
	}
	inbounds, err := cli.ListInbounds(ctx)
	if err != nil {
		return u.TrafficUpBytes, u.TrafficDownBytes, false, err
	}
	_, statsByInboundEmail, statsByEmail := buildTrafficStatsMaps(inbounds)
	curRawUp, curRawDown := aggregateUserPlanRawTraffic(u, oldPlan, statsByInboundEmail, statsByEmail)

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
	return model.SaturatingAddInt64(u.TrafficUpBytes, billedDeltaUp),
		model.SaturatingAddInt64(u.TrafficDownBytes, billedDeltaDown),
		true, nil
}

// SyncUserPlanChange reconciles a user's 3x-ui clients when their plan/status/quota changes.
func (s *Syncer) SyncUserPlanChange(ctx context.Context, u model.User, oldPlan, newPlan *model.Plan) error {
	_, err := s.SyncUserPlanChangeWithBaseline(ctx, u, oldPlan, newPlan)
	return err
}

// SyncUserPlanChangeWithBaseline reconciles a user's 3x-ui clients when their plan/status/quota
// changes (deleting removed inbounds, updating retained inbounds, and adding newly bound inbounds),
// then reads the current cumulative raw traffic across newPlan's bound inbounds as the new baseline.
func (s *Syncer) SyncUserPlanChangeWithBaseline(ctx context.Context, u model.User, oldPlan, newPlan *model.Plan) (PlanChangeSyncResult, error) {
	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		if err == xui.ErrNotConfigured {
			return PlanChangeSyncResult{XUIConfigured: false}, nil
		}
		return PlanChangeSyncResult{}, err
	}
	inMap, err := s.fetchInboundMap(ctx, cli)
	if err != nil {
		return PlanChangeSyncResult{}, err
	}

	oldBindings := make(map[int]model.PlanInboundBinding)
	if oldPlan != nil {
		for _, b := range uniqueInboundBindings(oldPlan.InboundBindings) {
			oldBindings[b.InboundID] = b
		}
	}
	newBindings := make(map[int]model.PlanInboundBinding)
	var uniqueNewBindings []model.PlanInboundBinding
	if newPlan != nil {
		uniqueNewBindings = uniqueInboundBindings(newPlan.InboundBindings)
		for _, b := range uniqueNewBindings {
			newBindings[b.InboundID] = b
		}
	}

	// Remove inbounds that are no longer in newPlan
	for id, b := range oldBindings {
		if _, keep := newBindings[id]; !keep {
			in, exists := inMap[id]
			if !exists {
				continue
			}
			spec := buildClientSpec(u, b, in, false)
			if delErr := cli.DeleteClient(ctx, id, spec.Email, spec.ClientKey()); delErr != nil {
				if inboundHasClient(in, spec.Email, spec.ClientKey()) {
					return PlanChangeSyncResult{}, fmt.Errorf("delete inbound %d client: %w", id, delErr)
				}
				s.logger.Warn("delete old inbound client ignored (client absent)", "user", u.Username, "inbound_id", id, "error", delErr)
			}
		}
	}

	enabled := u.Status == model.UserStatusActive
	if len(uniqueNewBindings) > 0 {
		for _, b := range uniqueNewBindings {
			in := inMap[b.InboundID]
			spec := buildClientSpec(u, b, in, enabled)
			_, existedInOldPlan := oldBindings[b.InboundID]
			clientPresent := inboundHasClient(in, spec.Email, spec.ClientKey())
			if existedInOldPlan || clientPresent {
				if err := cli.UpdateClient(ctx, spec.ClientKey(), spec); err != nil {
					// Fallback: if client did not exist yet, try add
					if addErr := cli.AddClient(ctx, spec); addErr != nil {
						return PlanChangeSyncResult{}, fmt.Errorf("sync inbound %d: %w", b.InboundID, err)
					}
				}
			} else {
				if err := cli.AddClient(ctx, spec); err != nil {
					// Fallback: if client already existed in 3x-ui, try update
					if updErr := cli.UpdateClient(ctx, spec.ClientKey(), spec); updErr != nil {
						return PlanChangeSyncResult{}, fmt.Errorf("add inbound %d: %w", b.InboundID, err)
					}
				}
			}
		}
	}

	freshInbounds, err := cli.ListInbounds(ctx)
	if err != nil {
		return PlanChangeSyncResult{}, fmt.Errorf("refresh inbounds after plan change: %w", err)
	}
	_, statsByInboundEmail, statsByEmail := buildTrafficStatsMaps(freshInbounds)
	rawUp, rawDown := aggregateUserPlanRawTraffic(u, newPlan, statsByInboundEmail, statsByEmail)

	return PlanChangeSyncResult{
		XUIConfigured:  true,
		RawTrafficUp:   rawUp,
		RawTrafficDown: rawDown,
	}, nil
}

// ResetUserTrafficNow resets the user's traffic in 3x-ui across all bound inbounds.
func (s *Syncer) ResetUserTrafficNow(ctx context.Context, u model.User, plan model.Plan) error {
	if len(plan.InboundBindings) == 0 {
		return nil
	}
	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		if err == xui.ErrNotConfigured {
			return nil
		}
		return err
	}
	inMap, err := s.fetchInboundMap(ctx, cli)
	if err != nil {
		return err
	}
	return s.resetUserInbounds(ctx, cli, u, plan, inMap)
}

// DeleteUserClients removes a user's clients from 3x-ui (deduplicated by inbound_id).
func (s *Syncer) DeleteUserClients(ctx context.Context, u model.User, plan *model.Plan) error {
	if plan == nil {
		return nil
	}
	bindings := uniqueInboundBindings(plan.InboundBindings)
	if len(bindings) == 0 {
		return nil
	}
	cli, _, err := s.newXUIClient(ctx)
	if err != nil {
		if err == xui.ErrNotConfigured {
			return nil
		}
		return err
	}
	inMap, err := s.fetchInboundMap(ctx, cli)
	if err != nil {
		return err
	}
	for _, b := range bindings {
		in := inMap[b.InboundID]
		spec := buildClientSpec(u, b, in, false)
		_ = cli.DeleteClient(ctx, b.InboundID, spec.Email, spec.ClientKey())
	}
	return nil
}

func (s *Syncer) setUserEnabledInbounds(ctx context.Context, cli *xui.Client, u model.User, plan model.Plan, inMap map[int]xui.Inbound, enable bool) error {
	for _, b := range uniqueInboundBindings(plan.InboundBindings) {
		in := inMap[b.InboundID]
		spec := buildClientSpec(u, b, in, enable)
		if err := cli.UpdateClient(ctx, spec.ClientKey(), spec); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) resetUserInbounds(ctx context.Context, cli *xui.Client, u model.User, plan model.Plan, inMap map[int]xui.Inbound) error {
	for _, b := range uniqueInboundBindings(plan.InboundBindings) {
		email := xui.ClientEmailForInbound(u.XUIEmail, b.InboundID)
		if err := cli.ResetClientTraffic(ctx, b.InboundID, email); err != nil {
			return err
		}
	}
	return nil
}
