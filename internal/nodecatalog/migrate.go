package nodecatalog

import (
	"context"
	"reflect"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// MigrationReport summarizes the outcome of one-time lossless legacy extraction.
type MigrationReport struct {
	Ran                bool     `json:"ran"`
	ExtractedPoolCount int      `json:"extracted_pool_count"`
	ExtractedNodeIDs   []int    `json:"extracted_node_ids,omitempty"`
	MigratedPlanIDs    []int64  `json:"migrated_plan_ids,omitempty"`
	SkippedPlanIDs     []int64  `json:"skipped_plan_ids,omitempty"`
	ConflictReasons    []string `json:"conflict_reasons,omitempty"`
}

type legacyInboundGroup struct {
	InboundID int
	Bindings  []model.PlanInboundBinding
}

// splitContiguousInboundGroups partitions bindings into contiguous runs by InboundID.
// If any InboundID appears in more than one non-contiguous run (interleaved), ok is false.
func splitContiguousInboundGroups(bindings []model.PlanInboundBinding) ([]legacyInboundGroup, bool) {
	if len(bindings) == 0 {
		return nil, true
	}
	seen := make(map[int]bool)
	var groups []legacyInboundGroup
	for _, b := range bindings {
		if len(groups) > 0 && groups[len(groups)-1].InboundID == b.InboundID {
			groups[len(groups)-1].Bindings = append(groups[len(groups)-1].Bindings, b)
			continue
		}
		if seen[b.InboundID] {
			return nil, false // interleaved order cannot be losslessly flattened into node_ids
		}
		seen[b.InboundID] = true
		groups = append(groups, legacyInboundGroup{
			InboundID: b.InboundID,
			Bindings:  []model.PlanInboundBinding{b},
		})
	}
	return groups, true
}

func sameBindingGroup(a, b []model.PlanInboundBinding) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func deriveCommonBaseName(remarks []string, fallback string) string {
	cleaned := make([]string, 0, len(remarks))
	for _, r := range remarks {
		s := strings.TrimSpace(r)
		if s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 {
		return fallback
	}
	if len(cleaned) == 1 {
		return cleaned[0]
	}

	stripNumericSuffix := func(s string) string {
		// Handle patterns like "gRPC-CF-01", "gRPC-CF #2", "gRPC-CF_03".
		for _, sep := range []string{" #", "-", "_"} {
			if idx := strings.LastIndex(s, sep); idx > 0 {
				tail := strings.TrimSpace(s[idx+len(sep):])
				if len(tail) > 0 && len(tail) <= 3 {
					allDigits := true
					for i := 0; i < len(tail); i++ {
						if tail[i] < '0' || tail[i] > '9' {
							allDigits = false
							break
						}
					}
					if allDigits {
						return strings.TrimSpace(s[:idx])
					}
				}
			}
		}
		return s
	}

	base := stripNumericSuffix(cleaned[0])
	if base == "" {
		return fallback
	}
	for _, item := range cleaned[1:] {
		if stripNumericSuffix(item) != base {
			return fallback
		}
	}
	return base
}

type cfPoolCandidate struct {
	InboundID      int
	Addresses      []string
	AddrKey        string
	BusinessDomain string
	Port           int
	BaseName       string
	AddressRemarks map[string]string
	Overrides      model.NodeCatalogOverrides
}

func analyzeMultiEntryCFGroup(in xui.Inbound, bindings []model.PlanInboundBinding) (*cfPoolCandidate, bool) {
	if len(bindings) < 2 {
		return nil, false
	}
	parsed := xui.ParseInboundNode(in, nil, "", "", "", "")
	if ok, _ := supportsCFMode(parsed); !ok {
		return nil, false // NEVER treat REALITY / TCP / Shadowsocks as CF!
	}

	addrs := make([]string, 0, len(bindings))
	seenAddr := make(map[string]struct{}, len(bindings))
	remarks := make([]string, 0, len(bindings))
	addrRemarks := make(map[string]string, len(bindings))

	var refPort int
	var refSNI, refWSHost, refWSPath, refGRPCService, refGRPCUA, refTLS string

	for i, b := range bindings {
		addr, err := ValidateCFAddress(b.PublicHost)
		if err != nil {
			return nil, false
		}
		key := strings.ToLower(addr)
		if _, dup := seenAddr[key]; dup {
			return nil, false // Duplicate addresses cannot be losslessly deduplicated into pool
		}
		seenAddr[key] = struct{}{}
		addrs = append(addrs, addr)

		port := b.PublicPort
		if port == 0 {
			port = in.Port
		}
		tlsOv := strings.ToLower(strings.TrimSpace(b.TLSOverride))
		if tlsOv == "" && parsed.Security == "none" {
			return nil, false // Plain non-TLS reverse proxy without TLS override: do not force into CF TLS
		}
		if tlsOv == "" && parsed.Security == "tls" {
			tlsOv = "tls"
		}
		if strings.TrimSpace(b.Flow) != "" {
			return nil, false
		}

		sni := strings.TrimSpace(b.SNI)
		wsHost := strings.TrimSpace(b.WSHost)
		wsPath := strings.TrimSpace(b.WSPath)
		grpcSvc := strings.TrimSpace(b.GRPCServiceName)
		grpcUA := strings.TrimSpace(b.GRPCUserAgent)

		if i == 0 {
			refPort = port
			refSNI = sni
			refWSHost = wsHost
			refWSPath = wsPath
			refGRPCService = grpcSvc
			refGRPCUA = grpcUA
			refTLS = tlsOv
		} else {
			if port != refPort || sni != refSNI || wsHost != refWSHost || wsPath != refWSPath ||
				grpcSvc != refGRPCService || grpcUA != refGRPCUA || tlsOv != refTLS {
				return nil, false // Conflicting per-row parameters
			}
		}

		rem := strings.TrimSpace(b.Remark)
		remarks = append(remarks, rem)
		if rem != "" {
			addrRemarks[addr] = rem
		}
	}

	// Determine unambiguous business domain (must be a valid public domain, never an IP).
	rawDomain := firstNonEmpty(refSNI, parsed.SNI)
	if rawDomain == "" {
		if parsed.Network == "ws" {
			rawDomain = firstNonEmpty(refWSHost, parsed.WSHost)
		} else if parsed.Network == "xhttp" {
			rawDomain = firstNonEmpty(refWSHost, parsed.XHTTPHost)
		}
	}
	businessDomain, err := ValidateDomainHost(rawDomain, "CF 业务域名")
	if err != nil {
		return nil, false
	}

	ov := model.NodeCatalogOverrides{}
	if refTLS != "" && refTLS != "tls" {
		ov.TLSOverride = refTLS
	}
	if refSNI != "" && !strings.EqualFold(refSNI, businessDomain) {
		ov.SNI = refSNI
	}
	switch parsed.Network {
	case "ws":
		if refWSHost != "" && !strings.EqualFold(refWSHost, firstNonEmpty(parsed.WSHost, businessDomain)) {
			ov.WSHost = refWSHost
		}
		if refWSPath != "" && refWSPath != firstNonEmpty(parsed.WSPath, "/") {
			ov.WSPath = refWSPath
		}
	case "xhttp":
		if refWSHost != "" && !strings.EqualFold(refWSHost, firstNonEmpty(parsed.XHTTPHost, businessDomain)) {
			ov.WSHost = refWSHost
		}
		if refWSPath != "" && refWSPath != firstNonEmpty(parsed.XHTTPPath, "/") {
			ov.WSPath = refWSPath
		}
	case "grpc":
		if refGRPCService != "" && refGRPCService != strings.TrimSpace(parsed.GRPCServiceName) {
			ov.GRPCServiceName = refGRPCService
		}
		if refGRPCUA != "" {
			ov.GRPCUserAgent = refGRPCUA
		}
	}

	return &cfPoolCandidate{
		InboundID:      in.ID,
		Addresses:      addrs,
		AddrKey:        strings.ToLower(strings.Join(addrs, "\n")),
		BusinessDomain: businessDomain,
		Port:           refPort,
		BaseName:       deriveCommonBaseName(remarks, defaultInboundDisplayName(in)),
		AddressRemarks: addrRemarks,
		Overrides:      ov,
	}, true
}

func analyzeSingleEntryGroup(in xui.Inbound, b model.PlanInboundBinding) (model.NodeCatalogEntry, bool) {
	parsed := xui.ParseInboundNode(in, nil, "", "", "", "")
	if strings.TrimSpace(b.PublicHost) == "" {
		return model.NodeCatalogEntry{}, false // Never auto-extract empty/fallback host
	}

	name := strings.TrimSpace(b.Remark)
	if name == "" {
		name = defaultInboundDisplayName(in)
	}
	port := b.PublicPort
	if port == 0 {
		port = in.Port
	}
	tlsOv := strings.ToLower(strings.TrimSpace(b.TLSOverride))

	// Determine whether this single binding is direct or cf_domain.
	canCF, _ := supportsCFMode(parsed)
	isCFDomain := false
	if canCF && (tlsOv == "tls" || (tlsOv == "" && parsed.Security == "tls")) {
		if dom, err := ValidateDomainHost(b.PublicHost, "CF 业务域名"); err == nil {
			sni := strings.ToLower(strings.TrimSpace(firstNonEmpty(b.SNI, parsed.SNI)))
			hostHdr := strings.ToLower(strings.TrimSpace(firstNonEmpty(b.WSHost, parsed.WSHost, parsed.XHTTPHost)))
			if sni == dom || hostHdr == dom || (sni == "" && port == 443 && tlsOv == "tls") {
				isCFDomain = true
			}
		}
	}

	var mode string
	var cleanHost string
	var err error
	if isCFDomain {
		mode = model.NodeModeCFDomain
		cleanHost, err = ValidateDomainHost(b.PublicHost, "CF 业务域名")
		if err != nil {
			return model.NodeCatalogEntry{}, false
		}
	} else {
		mode = model.NodeModeDirect
		cleanHost, err = ValidateDirectHost(b.PublicHost)
		if err != nil {
			return model.NodeCatalogEntry{}, false
		}
		if parsed.Security == "reality" && tlsOv != "" {
			return model.NodeCatalogEntry{}, false // Corrupt legacy REALITY with tls_override: keep untouched
		}
	}

	ov := model.NodeCatalogOverrides{
		SNI:             strings.TrimSpace(b.SNI),
		WSHost:          strings.TrimSpace(b.WSHost),
		WSPath:          strings.TrimSpace(b.WSPath),
		Flow:            strings.TrimSpace(b.Flow),
		TLSOverride:     tlsOv,
		GRPCUserAgent:   strings.TrimSpace(b.GRPCUserAgent),
		GRPCServiceName: strings.TrimSpace(b.GRPCServiceName),
	}
	if mode == model.NodeModeCFDomain && ov.TLSOverride == "tls" {
		ov.TLSOverride = "" // default for cf_domain
	}
	if mode == model.NodeModeCFDomain && strings.EqualFold(ov.SNI, cleanHost) {
		ov.SNI = ""
	}
	if mode == model.NodeModeDirect && parsed.Security == "reality" && strings.EqualFold(ov.SNI, strings.TrimSpace(parsed.SNI)) {
		ov.SNI = ""
	}

	cand := model.NodeCatalogEntry{
		InboundID: in.ID,
		Name:      name,
		Mode:      mode,
		Host:      cleanHost,
		Port:      port,
		Overrides: ov,
	}
	norm, err := ValidateAndNormalizeEntry(in, cand)
	if err != nil {
		return model.NodeCatalogEntry{}, false
	}
	return norm, true
}

// bindingsEquivalent compares original legacy bindings against expanded bindings by verifying
// identical length, order, InboundID, Remark, PublicHost, and full xui.ParseInboundNode equivalence.
func bindingsEquivalent(orig, expanded []model.PlanInboundBinding, inMap map[int]xui.Inbound, settings model.SiteSettings) bool {
	if len(orig) != len(expanded) {
		return false
	}
	const probeUUID = "00000000-0000-4000-8000-000000000001"
	const probeEmail = "migration-verify"
	for i := range orig {
		a := orig[i]
		b := expanded[i]
		if a.InboundID != b.InboundID {
			return false
		}
		in, ok := inMap[a.InboundID]
		if !ok || !in.Enable {
			return false
		}
		if strings.TrimSpace(a.Flow) != strings.TrimSpace(b.Flow) {
			return false
		}
		pa := xui.ParseInboundNode(in, &a, settings.DefaultPublicHost, settings.XUI.BaseURL, probeUUID, probeEmail)
		pb := xui.ParseInboundNode(in, &b, settings.DefaultPublicHost, settings.XUI.BaseURL, probeUUID, probeEmail)
		if !reflect.DeepEqual(pa, pb) {
			return false
		}
	}
	return true
}

// BootstrapFromLegacy performs one-time lossless extraction of a default CF pool and reusable node
// catalog entries from existing unambiguous legacy plans, attaching node_ids ONLY to plans whose
// expanded output matches the original configuration 100% identically (name, config, and order).
// Conflicting or ambiguous plans are left completely untouched in legacy mode.
func BootstrapFromLegacy(ctx context.Context, st *store.Store, inbounds []xui.Inbound, settings model.SiteSettings) (MigrationReport, error) {
	var rep MigrationReport
	if st == nil || len(inbounds) == 0 {
		return rep, nil
	}
	done, err := st.IsNodeCatalogBootstrapped(ctx)
	if err != nil || done {
		return rep, err
	}

	catalog, err := st.GetNodeCatalog(ctx)
	if err != nil {
		return rep, err
	}
	pool, err := st.GetCFPool(ctx)
	if err != nil {
		return rep, err
	}
	// Never overwrite existing catalog or pool configurations.
	if len(catalog.Entries) > 0 || len(pool.EffectiveAddresses()) > 0 || pool.SourceURL != "" {
		_ = st.MarkNodeCatalogBootstrapped(ctx)
		return rep, nil
	}

	plans, err := st.ListPlans(ctx)
	if err != nil {
		return rep, err
	}
	var legacyPlans []model.Plan
	for _, p := range plans {
		if len(p.NodeIDs) == 0 && len(p.InboundBindings) > 0 {
			legacyPlans = append(legacyPlans, p)
		}
	}
	if len(legacyPlans) == 0 {
		return rep, nil
	}

	rep.Ran = true
	inMap := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = in
	}

	// Step 1 & 2: Group bindings per plan and detect any cross-plan conflicts per InboundID.
	planGroups := make(map[int64][]legacyInboundGroup, len(legacyPlans))
	consistentGroups := make(map[int][]model.PlanInboundBinding)
	conflictingInbounds := make(map[int]bool)

	for _, p := range legacyPlans {
		groups, contiguous := splitContiguousInboundGroups(p.InboundBindings)
		if !contiguous {
			rep.SkippedPlanIDs = append(rep.SkippedPlanIDs, p.ID)
			rep.ConflictReasons = append(rep.ConflictReasons, "套餐 "+p.Name+" 包含交错排列的入站顺序，保留旧版配置不强制合并")
			continue
		}
		planGroups[p.ID] = groups
		for _, g := range groups {
			if conflictingInbounds[g.InboundID] {
				continue
			}
			prev, exists := consistentGroups[g.InboundID]
			if !exists {
				consistentGroups[g.InboundID] = g.Bindings
			} else if !sameBindingGroup(prev, g.Bindings) {
				conflictingInbounds[g.InboundID] = true
				delete(consistentGroups, g.InboundID)
				rep.ConflictReasons = append(rep.ConflictReasons, "同一入站跨套餐存在冲突配置，已保留旧版配置不强制合并")
			}
		}
	}

	// Step 3: Extract unambiguous default CF pool from multi-entry CF-capable inbounds only.
	multiCandidates := make(map[int]*cfPoolCandidate)
	distinctPoolKeys := make(map[string][]string)
	for inboundID, bindings := range consistentGroups {
		if len(bindings) < 2 {
			continue
		}
		in, ok := inMap[inboundID]
		if !ok || !in.Enable {
			continue
		}
		cand, ok := analyzeMultiEntryCFGroup(in, bindings)
		if !ok {
			continue
		}
		multiCandidates[inboundID] = cand
		distinctPoolKeys[cand.AddrKey] = cand.Addresses
	}

	var extractedPoolAddrs []string
	if len(distinctPoolKeys) == 1 {
		for _, addrs := range distinctPoolKeys {
			extractedPoolAddrs = addrs
		}
	} else if len(distinctPoolKeys) > 1 {
		rep.ConflictReasons = append(rep.ConflictReasons, "检测到多组不一致的 CF 地址列表，已跳过自动合并以防丢失旧配置")
	}

	// Step 4: Build candidate catalog entries.
	now := time.Now().UTC()
	nextPool := store.DefaultCFPool()
	if len(extractedPoolAddrs) > 0 {
		nextPool.ManualAddresses = append([]string(nil), extractedPoolAddrs...)
	}
	nextCatalog := model.NodeCatalog{
		Entries: make(map[int]model.NodeCatalogEntry),
	}

	for inboundID, bindings := range consistentGroups {
		in, ok := inMap[inboundID]
		if !ok || !in.Enable {
			continue
		}
		if len(bindings) >= 2 {
			if len(extractedPoolAddrs) == 0 {
				continue
			}
			cand, ok := multiCandidates[inboundID]
			if !ok {
				continue
			}
			entry := model.NodeCatalogEntry{
				InboundID:      inboundID,
				Name:           cand.BaseName,
				Mode:           model.NodeModeCFPool,
				Host:           cand.BusinessDomain,
				Port:           cand.Port,
				Overrides:      cand.Overrides,
				AddressRemarks: cand.AddressRemarks,
				UpdatedAt:      now,
			}
			if norm, err := ValidateAndNormalizeEntry(in, entry); err == nil {
				nextCatalog.Entries[inboundID] = norm
				rep.ExtractedNodeIDs = append(rep.ExtractedNodeIDs, inboundID)
			}
			continue
		}
		if len(bindings) == 1 {
			if entry, ok := analyzeSingleEntryGroup(in, bindings[0]); ok {
				entry.UpdatedAt = now
				nextCatalog.Entries[inboundID] = entry
				rep.ExtractedNodeIDs = append(rep.ExtractedNodeIDs, inboundID)
			}
		}
	}

	// Step 5: Exact round-trip equivalence verification for every candidate plan.
	type planMigration struct {
		planID   int64
		nodeIDs  []int
		bindings []model.PlanInboundBinding
	}
	var verifiedMigrations []planMigration

	for _, p := range legacyPlans {
		groups, ok := planGroups[p.ID]
		if !ok {
			continue
		}
		nodeIDs := make([]int, 0, len(groups))
		allExtracted := true
		for _, g := range groups {
			if _, exists := nextCatalog.Entries[g.InboundID]; !exists {
				allExtracted = false
				break
			}
			nodeIDs = append(nodeIDs, g.InboundID)
		}
		if !allExtracted {
			rep.SkippedPlanIDs = append(rep.SkippedPlanIDs, p.ID)
			continue
		}
		expanded, err := ExpandPlanNodes(nodeIDs, nextCatalog, nextPool, inbounds, true)
		if err != nil || !bindingsEquivalent(p.InboundBindings, expanded, inMap, settings) {
			rep.SkippedPlanIDs = append(rep.SkippedPlanIDs, p.ID)
			continue
		}
		verifiedMigrations = append(verifiedMigrations, planMigration{
			planID:   p.ID,
			nodeIDs:  nodeIDs,
			bindings: p.InboundBindings, // Keep exact original bindings untouched
		})
	}

	// Save backup snapshot before mutating any plan, then persist pool/catalog/node_ids.
	if len(verifiedMigrations) > 0 || len(nextCatalog.Entries) > 0 || len(extractedPoolAddrs) > 0 {
		if err := st.SaveLegacyPlansBackupOnce(ctx, plans); err != nil {
			return rep, err
		}
	}
	if len(extractedPoolAddrs) > 0 {
		if err := st.SaveCFPool(ctx, nextPool); err != nil {
			return rep, err
		}
		rep.ExtractedPoolCount = len(extractedPoolAddrs)
	}
	if len(nextCatalog.Entries) > 0 {
		if err := st.SaveNodeCatalog(ctx, nextCatalog); err != nil {
			return rep, err
		}
	}
	for _, m := range verifiedMigrations {
		if err := st.UpdatePlanNodeBindings(ctx, m.planID, m.nodeIDs, m.bindings); err != nil {
			return rep, err
		}
		rep.MigratedPlanIDs = append(rep.MigratedPlanIDs, m.planID)
	}

	if err := st.MarkNodeCatalogBootstrapped(ctx); err != nil {
		return rep, err
	}
	return rep, nil
}

// RollbackLegacyMigration restores backed-up legacy plans to pure legacy bindings mode (node_ids=[]),
// providing a verified lossless fallback path if needed.
func RollbackLegacyMigration(ctx context.Context, st *store.Store) error {
	if st == nil {
		return nil
	}
	snap, ok, err := st.GetLegacyPlansBackup(ctx)
	if err != nil || !ok {
		return err
	}
	for _, oldPlan := range snap.Plans {
		if err := st.UpdatePlanNodeBindings(ctx, oldPlan.ID, []int{}, oldPlan.InboundBindings); err != nil {
			if err == store.ErrNotFound {
				continue
			}
			return err
		}
	}
	return nil
}
