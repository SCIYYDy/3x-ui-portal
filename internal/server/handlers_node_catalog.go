package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	loaded, inbounds, inboundsKnown, _, _, bootErr := s.nodeCatalog.EnsureBootstrappedWithLoader(r.Context(), s.fetchXUIInboundsForCatalog)
	if bootErr != nil {
		if errors.Is(bootErr, errXUIUpstream) {
			writeError(w, http.StatusBadGateway, strings.TrimPrefix(bootErr.Error(), errXUIUpstream.Error()+": "))
			return
		}
		writeError(w, http.StatusInternalServerError, "读取节点目录失败: "+bootErr.Error())
		return
	}
	if !loaded {
		var err error
		inbounds, inboundsKnown, _, err = s.fetchXUIInboundsForCatalog(r.Context())
		if err != nil {
			if errors.Is(err, errXUIUpstream) {
				writeError(w, http.StatusBadGateway, strings.TrimPrefix(err.Error(), errXUIUpstream.Error()+": "))
				return
			}
			writeError(w, http.StatusInternalServerError, "读取站点配置失败")
			return
		}
	}

	snap, err := s.nodeCatalog.BuildCurrentSnapshot(r.Context(), inbounds, inboundsKnown)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取节点目录失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleAdminUpsertNodeCatalogEntry(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的入站 ID")
		return
	}
	var req nodecatalog.UpsertNodeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cli, _, status, msg := s.newAdminXUIClient(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	inbounds, err := cli.ListInbounds(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "拉取 3x-ui 入站失败: "+err.Error())
		return
	}

	nodeView, poolView, err := s.nodeCatalog.UpsertNode(r.Context(), int(id), req, inbounds)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, strings.TrimPrefix(err.Error(), store.ErrNotFound.Error()+": "))
		case errors.Is(err, nodecatalog.ErrPoolReferenced):
			writeError(w, http.StatusConflict, strings.TrimPrefix(err.Error(), nodecatalog.ErrPoolReferenced.Error()+": "))
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node": nodeView,
		"pool": poolView,
	})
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
		inbounds, inboundsKnown, _, err := s.fetchXUIInboundsForCatalog(ctx)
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
			req.conversion.capture(catalog.Version, pool.Version, cleanIDs, inbounds)
		}
		return cleanIDs, expanded, nil
	}

	// Case 2: node_ids explicitly provided as empty [].
	if req.NodeIDs != nil && len(*req.NodeIDs) == 0 {
		// Subcase 2a: editing/creating a legacy plan while client echoes node_ids: [] alongside legacy inbound_bindings.
		if len(req.InboundBindings) > 0 {
			if err := nodecatalog.ValidateLegacyBindings(req.InboundBindings); err != nil {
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
		if err := nodecatalog.ValidateLegacyBindings(req.InboundBindings); err != nil {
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
