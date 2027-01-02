package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

var errXUIUpstream = errors.New("3x-ui upstream error")

// fetchXUIInboundsForCatalog fetches live 3x-ui inbounds when XUI is configured.
// If XUI is not configured yet, it returns (nil, false, settings, nil).
func (s *Server) fetchXUIInboundsForCatalog(ctx context.Context) ([]xui.Inbound, bool, model.SiteSettings, error) {
	settings, err := s.store.GetSiteSettings(ctx)
	if err != nil {
		return nil, false, settings, err
	}
	if strings.TrimSpace(settings.XUI.BaseURL) == "" {
		return nil, false, settings, nil
	}
	cli, err := xui.NewClient(settings.XUI)
	if err != nil {
		return nil, false, settings, fmt.Errorf("%w: 请先配置 3x-ui 连接信息", errXUIUpstream)
	}
	inbounds, err := cli.ListInbounds(ctx)
	if err != nil {
		return nil, false, settings, fmt.Errorf("%w: 拉取 3x-ui 入站失败: %v", errXUIUpstream, err)
	}
	return inbounds, true, settings, nil
}

func (s *Server) handleAdminGetNodeCatalog(w http.ResponseWriter, r *http.Request) {
	inbounds, inboundsKnown, _, err := s.fetchXUIInboundsForCatalog(r.Context())
	if err != nil {
		if errors.Is(err, errXUIUpstream) {
			writeError(w, http.StatusBadGateway, strings.TrimPrefix(err.Error(), errXUIUpstream.Error()+": "))
		} else {
			writeError(w, http.StatusInternalServerError, "读取站点配置失败")
		}
		return
	}

	snap, err := s.nodeCatalog.BuildCurrentSnapshot(r.Context(), inbounds, inboundsKnown)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取节点目录失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleAdminUpsertNodeCatalogEntry(w http.ResponseWriter, r *http.Request) {
	s.handleAdminNodeChange(w, r, false)
}

func (s *Server) handleAdminPreviewNode(w http.ResponseWriter, r *http.Request) {
	s.handleAdminNodeChange(w, r, true)
}

func (s *Server) handleAdminNodeChange(w http.ResponseWriter, r *http.Request, preview bool) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的入站 ID")
		return
	}
	var req struct {
		nodecatalog.UpsertNodeRequest
		PreviewID string `json:"preview_id,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cli, _, status, msg := s.newAdminXUIClient(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	reviewed := req.PreviewID != "" && !preview
	var expected conversionReview
	if reviewed {
		var ok bool
		expected, ok = s.nodeReviews.take(req.PreviewID, s.nowFunc())
		if !ok {
			writeError(w, 409, "节点预览已失效，请重新预览")
			return
		}
	}
	flow := ""
	if req.Overrides != nil {
		flow = strings.TrimSpace(req.Overrides.Flow)
	}
	if preview || reviewed || flow != "" {
		// Member assignments and pending plan transfers use the same lock.
		s.syncer.Lock()
		defer s.syncer.Unlock()
	}
	lock := &s.inboundEdits[uint(id)%uint(len(s.inboundEdits))]
	lock.Lock()
	defer lock.Unlock()
	inbounds, err := cli.ListInbounds(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "拉取 3x-ui 入站失败: "+err.Error())
		return
	}

	var members []int64
	var plans []nodecatalog.PoolPlanReference
	var digest [32]byte
	var check func(nodecatalog.NodeView, int64, int64) error
	if preview || reviewed || flow != "" {
		revision := ""
		var accountFlows map[string]string
		for _, in := range inbounds {
			if in.ID == int(id) {
				revision = inboundRevision(in)
				if flow != "" {
					accountFlows = inboundAccountFlows(in)
				}
				break
			}
		}
		var conflicts int
		plans, members, conflicts, err = s.nodeMembers(r.Context(), int(id), accountFlows, flow)
		if err != nil {
			writeError(w, 500, "查询关联成员失败")
			return
		}
		if conflicts > 0 {
			status := http.StatusBadRequest
			if reviewed {
				status = http.StatusConflict
			}
			writeError(w, status, fmt.Sprintf("%d 名关联成员当前的服务端 Flow 与请求不符。请先同步成员 Flow 后重新预览。", conflicts))
			return
		}
		check = func(node nodecatalog.NodeView, catVersion, poolVersion int64) error {
			// Only the sanitized candidate and effective member ids are reviewed.
			// Include the raw request to distinguish choices with the same current expansion.
			b, err := json.Marshal([]any{node, req.UpsertNodeRequest, catVersion, poolVersion, revision, plans, members})
			if err != nil {
				return err
			}
			digest = sha256.Sum256(b)
			if reviewed && (!s.nowFunc().Before(expected.expires) || expected.digest != digest) {
				return errors.New("节点预览已失效，请重新预览")
			}
			return nil
		}
	}
	nodeView, poolView, err := s.nodeCatalog.ChangeNode(r.Context(), int(id), req.UpsertNodeRequest, inbounds, preview, check)
	if err != nil {
		switch {
		case reviewed:
			writeError(w, http.StatusConflict, "节点预览已失效，请重新预览")
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, strings.TrimPrefix(err.Error(), store.ErrNotFound.Error()+": "))
		case errors.Is(err, nodecatalog.ErrPoolReferenced):
			writeError(w, http.StatusConflict, strings.TrimPrefix(err.Error(), nodecatalog.ErrPoolReferenced.Error()+": "))
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	if preview {
		writeJSON(w, 200, map[string]any{"node": nodeView, "affected_users": len(members), "affected_plans": plans, "preview_id": s.nodeReviews.add(s.nowFunc(), digest)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node": nodeView,
		"pool": poolView,
	})
}

// Match the same UUID and email forms as the subscription parser. An absent
// account is unknown; only an observed contradictory Flow is a conflict.
func inboundAccountFlows(in xui.Inbound) map[string]string {
	var settings struct {
		Clients []struct{ ID, Email, Flow string }
	}
	if json.Unmarshal([]byte(in.Settings), &settings) != nil {
		return nil
	}
	flows := map[string]string{}
	for _, c := range settings.Clients {
		if c.ID != "" {
			flows["id:"+c.ID] = c.Flow
		}
		if c.Email != "" {
			flows["email:"+c.Email] = c.Flow
		}
	}
	return flows
}

// nodeMembers includes the member-specific checkpoints of unfinished plan transfers.
func (s *Server) nodeMembers(ctx context.Context, id int, flows map[string]string, requestedFlow string) ([]nodecatalog.PoolPlanReference, []int64, int, error) {
	plans, err := s.store.ListCatalogReferencePlans(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	refs := []nodecatalog.PoolPlanReference{}
	var ids []int64
	conflicts := 0
	for _, plan := range plans {
		if !slices.Contains(plan.NodeIDs, id) {
			continue
		}
		refs = append(refs, nodecatalog.PoolPlanReference{ID: plan.ID, Name: plan.Name})
		state, err := s.store.GetPlanSyncState(ctx, plan.ID)
		if err != nil {
			return nil, nil, 0, err
		}
		users, err := s.store.ListUsersByPlanID(ctx, plan.ID)
		if err != nil {
			return nil, nil, 0, err
		}
		for _, u := range users {
			if slices.Contains(state.EffectivePlanForUser(u.ID, plan).NodeIDs, id) {
				ids = append(ids, u.ID)
				if requestedFlow != "" {
					for _, key := range []string{"id:" + u.ClientUUID, "email:" + xui.ClientEmailForInbound(u.XUIEmail, id), "email:" + u.XUIEmail} {
						if flow, ok := flows[key]; ok {
							if flow != requestedFlow {
								conflicts++
							}
							break
						}
					}
				}
			}
		}
	}
	slices.Sort(ids)
	return refs, ids, conflicts, nil
}

func (s *Server) handleAdminGetPool(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	in, known, _, _ := s.fetchXUIInboundsForCatalog(r.Context())
	snap, err := s.nodeCatalog.BuildCurrentSnapshot(r.Context(), in, known)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"pool": snap.Pool})
}

func writePoolReview(w http.ResponseWriter, review nodecatalog.PoolReview, err error) {
	if err == nil {
		writeJSON(w, 200, review)
		return
	}
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, nodecatalog.ErrPoolPreviewStale), errors.Is(err, nodecatalog.ErrPoolReferenced), errors.Is(err, store.ErrProjectionConflict):
		status = http.StatusConflict
	case errors.Is(err, store.ErrPoolStorage):
		writeError(w, http.StatusInternalServerError, store.ErrPoolStorage.Error())
		return
	case errors.Is(err, nodecatalog.ErrPoolFetch):
		status = http.StatusBadGateway
	case errors.Is(err, nodecatalog.ErrRateLimited):
		status = http.StatusTooManyRequests
	}
	writeJSON(w, status, map[string]any{"error": err.Error(), "diff": review.Diff})
}

func (s *Server) handleAdminPoolPreview(w http.ResponseWriter, r *http.Request) {
	var action nodecatalog.PoolAction
	if err := decodeJSON(r, &action); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	in, known, _, err := s.fetchXUIInboundsForCatalog(r.Context())
	if err != nil {
		writeError(w, 502, "读取 3x-ui 入站快照失败")
		return
	}
	result, err := s.nodeCatalog.PreviewPool(r.Context(), action, in, known)
	writePoolReview(w, result, err)
}

func (s *Server) handleAdminPoolApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PreviewID string `json:"preview_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.PreviewID == "" {
		writeError(w, 400, "需要 preview_id")
		return
	}
	in, known, _, err := s.fetchXUIInboundsForCatalog(r.Context())
	if err != nil {
		writeError(w, 502, "读取 3x-ui 入站快照失败")
		return
	}
	result, err := s.nodeCatalog.ApplyPool(r.Context(), req.PreviewID, in, known)
	writePoolReview(w, result, err)
}

func (s *Server) handleAdminUpdateCFPool(w http.ResponseWriter, r *http.Request) {
	var req nodecatalog.UpdateCFPoolRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	// Best-effort fetch of live inbounds to accurately count references and immediately refresh plans.
	inbounds, inboundsKnown, _, _ := s.fetchXUIInboundsForCatalog(r.Context())

	poolView, err := s.nodeCatalog.UpdateCFPool(r.Context(), req, inbounds, inboundsKnown)
	if err != nil {
		if errors.Is(err, nodecatalog.ErrPoolReferenced) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": poolView,
	})
}

func (s *Server) handleAdminRefreshCFPool(w http.ResponseWriter, r *http.Request) {
	// Do not pre-fetch 3x-ui inbounds before the remote HTTPS pull so slow remote fetches
	// never project referencing plans with an outdated pre-fetch inbound snapshot.
	poolView, err := s.nodeCatalog.RefreshCFPool(r.Context(), true, nil)
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, nodecatalog.ErrRateLimited):
			status = http.StatusTooManyRequests
		case errors.Is(err, nodecatalog.ErrCFPoolSourceChanged):
			status = http.StatusConflict
		case errors.Is(err, nodecatalog.ErrInvalidSourceURL),
			errors.Is(err, nodecatalog.ErrSourceHTTPSRequired),
			errors.Is(err, nodecatalog.ErrSourceCredsForbidden),
			errors.Is(err, nodecatalog.ErrCloudflareRangeBlocked),
			errors.Is(err, rulesets.ErrSSRFBlocked):
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]any{
			"error": err.Error(),
			"pool":  poolView,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": poolView,
	})
}

// resolvePlanBindingsFromRequest resolves either catalog node_ids or legacy inbound_bindings
// for POST /api/admin/plans, PUT /api/admin/plans/{id}, and read-only POST /api/admin/plans/{id}/preview.
// It is strictly read-only and must never trigger legacy bootstrap or any database write.
func (s *Server) resolvePlanBindingsFromRequest(ctx context.Context, req adminPlanRequest, existing *model.Plan) ([]int, []model.PlanInboundBinding, error) {
	// Case 1: node_ids explicitly provided and non-empty -> authoritative catalog expansion.
	if req.NodeIDs != nil && len(*req.NodeIDs) > 0 {
		cleanIDs, err := nodecatalog.CleanNodeIDs(*req.NodeIDs)
		if err != nil {
			return nil, nil, err
		}
		inbounds, inboundsKnown, settings, err := s.fetchXUIInboundsForCatalog(ctx)
		if err != nil {
			return nil, nil, err
		}
		if !inboundsKnown {
			return nil, nil, errors.New("请先配置 3x-ui 连接信息后再按节点选择套餐")
		}
		catalog, err := s.store.GetNodeCatalog(ctx)
		if err != nil {
			return nil, nil, errors.New("读取节点目录失败")
		}
		pool, err := s.store.GetCFPool(ctx)
		if err != nil {
			return nil, nil, errors.New("读取 CF 地址池失败")
		}
		expanded, err := nodecatalog.ExpandPlanNodes(cleanIDs, catalog, pool, inbounds, true)
		if err != nil {
			return nil, nil, err
		}
		if req.conversion != nil {
			ids := slices.Clone(cleanIDs)
			for _, b := range existing.InboundBindings {
				ids = append(ids, b.InboundID)
			}
			req.conversion.capture(catalog.Version, pool.Version, ids, inbounds, settings)
		}
		return cleanIDs, expanded, nil
	}

	// Case 2: node_ids explicitly provided as empty [].
	if req.NodeIDs != nil && len(*req.NodeIDs) == 0 {
		// Subcase 2a: editing/creating a legacy plan while client echoes node_ids: [] alongside legacy inbound_bindings.
		if len(req.InboundBindings) > 0 {
			if err := s.validateLegacyPublication(ctx, req.InboundBindings, existing, req.preview); err != nil {
				return nil, nil, err
			}
			return []int{}, req.InboundBindings, nil
		}
		// Subcase 2b: guard against silently wiping an unmigrated legacy plan when inbound_bindings was omitted.
		if req.InboundBindings == nil && existing != nil && len(existing.NodeIDs) == 0 && len(existing.InboundBindings) > 0 {
			return nil, nil, errors.New("该套餐包含未迁移的旧版入口配置，请保留原有 inbound_bindings 或选择已配置节点后再保存，避免意外丢失旧配置")
		}
		return []int{}, []model.PlanInboundBinding{}, nil
	}

	// Case 3: node_ids omitted (nil).
	if req.InboundBindings != nil {
		if err := s.validateLegacyPublication(ctx, req.InboundBindings, existing, req.preview); err != nil {
			return nil, nil, err
		}
		return []int{}, req.InboundBindings, nil
	}

	// Both node_ids and inbound_bindings omitted: preserve existing plan configuration.
	if existing != nil {
		if len(existing.NodeIDs) > 0 {
			// Re-expand from catalog if 3x-ui is available; otherwise keep existing bindings.
			inbounds, inboundsKnown, _, err := s.fetchXUIInboundsForCatalog(ctx)
			if err == nil && inboundsKnown {
				if catalog, cErr := s.store.GetNodeCatalog(ctx); cErr == nil {
					if pool, pErr := s.store.GetCFPool(ctx); pErr == nil {
						if expanded, eErr := nodecatalog.ExpandPlanNodes(existing.NodeIDs, catalog, pool, inbounds, true); eErr == nil {
							return append([]int(nil), existing.NodeIDs...), expanded, nil
						} else {
							return nil, nil, eErr
						}
					}
				}
			}
			return append([]int(nil), existing.NodeIDs...), existing.InboundBindings, nil
		}
		return []int{}, existing.InboundBindings, nil
	}

	return []int{}, []model.PlanInboundBinding{}, nil
}

// Keep unchanged historical entries byte-for-byte. New or changed bindings are
// checked against the actual inbound before the plan or its users can be mutated.
func (s *Server) validateLegacyPublication(ctx context.Context, bindings []model.PlanInboundBinding, existing *model.Plan, preview bool) error {
	if existing != nil && len(existing.NodeIDs) == 0 && slices.Equal(existing.InboundBindings, bindings) {
		return nil
	}
	if err := nodecatalog.ValidateLegacyBindings(bindings); err != nil {
		return err
	}
	if len(bindings) == 0 {
		return nil
	}
	inbounds, known, settings, err := s.fetchXUIInboundsForCatalog(ctx)
	if err != nil {
		// The read-only legacy preview already reports the unavailable panel.
		// Saving a changed mapping requires validating it again.
		if preview && errors.Is(err, errXUIUpstream) {
			return nil
		}
		return err
	}
	byID := map[int]xui.Inbound{}
	for _, in := range inbounds {
		byID[in.ID] = in
	}
	for _, b := range bindings {
		in, ok := byID[b.InboundID]
		if !ok {
			if known {
				return fmt.Errorf("入站 #%d 不存在，无法发布此绑定", b.InboundID)
			}
			// Older offline plan editors permit an unresolved inbound ID. Flow
			// requires positive information about the source transport and TLS.
			if b.Flow != "" {
				return fmt.Errorf("无法确认入站 #%d 的 Vision 源站和对外 TLS", b.InboundID)
			}
			continue
		}
		if reason := nodecatalog.BindingIssue(in, b, settings); reason != "" {
			return fmt.Errorf("入站 #%d：%s", b.InboundID, reason)
		}
	}
	return nil
}

// resolvePlansForAdminList attaches live expanded bindings for catalog-backed plans (len(NodeIDs) > 0)
// while returning legacy plans' stored inbound_bindings completely untouched for safe editing.
func (s *Server) resolvePlansForAdminList(ctx context.Context, plans []model.Plan) []model.Plan {
	return s.resolvePlansForAdminListWithInbounds(ctx, plans, nil, false)
}

func (s *Server) resolvePlansForAdminListWithInbounds(ctx context.Context, plans []model.Plan, inbounds []xui.Inbound, inboundsKnown bool) []model.Plan {
	hasNodePlans := false
	for _, p := range plans {
		if len(p.NodeIDs) > 0 {
			hasNodePlans = true
			break
		}
	}
	if !hasNodePlans {
		return plans
	}
	if !inboundsKnown {
		var err error
		inbounds, inboundsKnown, _, err = s.fetchXUIInboundsForCatalog(ctx)
		if err != nil || !inboundsKnown {
			return plans
		}
	}
	out := make([]model.Plan, len(plans))
	for i, p := range plans {
		if len(p.NodeIDs) > 0 {
			p.InboundBindings = nodecatalog.ResolvePlanBindingsForInbounds(ctx, s.store, p, inbounds, true)
		}
		out[i] = p
	}
	return out
}

func (s *Server) writePlanBuildError(w http.ResponseWriter, err error) {
	if errors.Is(err, errXUIUpstream) {
		writeError(w, http.StatusBadGateway, strings.TrimPrefix(err.Error(), errXUIUpstream.Error()+": "))
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}
