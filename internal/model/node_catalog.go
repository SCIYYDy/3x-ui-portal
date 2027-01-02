package model

import (
	"sort"
	"strings"
	"time"
)

const ProtocolPending = "pending"

const (
	NodeModeUnconfigured = "unconfigured"
	NodeModeDirect       = "direct"
	NodeModeCFDomain     = "cf_domain"
	NodeModeCFPool       = "cf_pool"

	DefaultCFPoolIntervalHours = 6
	MinCFPoolIntervalHours     = 1
	MaxCFPoolIntervalHours     = 168
	MaxCFPoolAddresses         = 64
)

// IsValidNodeMode reports whether mode is a recognized public node catalog mode.
func IsValidNodeMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case NodeModeUnconfigured, NodeModeDirect, NodeModeCFDomain, NodeModeCFPool:
		return true
	default:
		return false
	}
}

// NodeCatalogOverrides holds optional per-inbound partial overrides compatible with PlanInboundBinding.
type NodeCatalogOverrides struct {
	SNI             string `json:"sni,omitempty"`
	WSHost          string `json:"ws_host,omitempty"`
	WSPath          string `json:"ws_path,omitempty"`
	XHTTPHost       string `json:"xhttp_host,omitempty"`
	XHTTPPath       string `json:"xhttp_path,omitempty"`
	Flow            string `json:"flow,omitempty"`
	TLSOverride     string `json:"tls_override,omitempty"`
	GRPCUserAgent   string `json:"grpc_user_agent,omitempty"`
	GRPCServiceName string `json:"grpc_service_name,omitempty"`
}

// IsEmpty reports whether all override fields are empty.
func (o NodeCatalogOverrides) IsEmpty() bool {
	return strings.TrimSpace(o.SNI) == "" &&
		strings.TrimSpace(o.WSHost) == "" &&
		strings.TrimSpace(o.WSPath) == "" &&
		strings.TrimSpace(o.XHTTPHost) == "" &&
		strings.TrimSpace(o.XHTTPPath) == "" &&
		strings.TrimSpace(o.Flow) == "" &&
		strings.TrimSpace(o.TLSOverride) == "" &&
		strings.TrimSpace(o.GRPCUserAgent) == "" &&
		strings.TrimSpace(o.GRPCServiceName) == ""
}

// NodeCatalogEntry is the persisted reusable public configuration for one 3x-ui inbound.
type NodeCatalogEntry struct {
	InheritCFDomain *bool                `json:"inherit_cf_domain,omitempty"`
	InboundID       int                  `json:"inbound_id"`
	Name            string               `json:"name"`
	Mode            string               `json:"mode"` // "direct" | "cf_domain" | "cf_pool"
	Host            string               `json:"host"` // business domain for CF modes; public host/IP for direct
	Port            int                  `json:"port"` // 0 = mode default (443 for CF, inbound port for direct)
	Overrides       NodeCatalogOverrides `json:"overrides,omitempty"`
	AddressRemarks  map[string]string    `json:"address_remarks,omitempty"` // optional lossless remark map preserved from legacy migration
	UpdatedAt       time.Time            `json:"updated_at,omitempty"`
}

// NodeCatalog is the persisted map of reusable node configs keyed by 3x-ui inbound ID.
type NodeCatalog struct {
	Version int64                    `json:"version,omitempty"`
	Entries map[int]NodeCatalogEntry `json:"entries"`
}

// CFPool is the persisted configuration and runtime status of the single shared Cloudflare address pool.
type CFPool struct {
	Revision        int64  `json:"revision"`
	DefaultCFDomain string `json:"default_cf_domain"`
	// AddressState records user intent independently of the current feed membership.
	AddressState    map[string]string `json:"address_state,omitempty"`
	Version         int64             `json:"version,omitempty"`
	SourceVersion   int64             `json:"source_version,omitempty"`
	ManualAddresses []string          `json:"manual_addresses"`
	RemoteAddresses []string          `json:"remote_addresses"`
	SourceURL       string            `json:"source_url"`
	AutoRefresh     bool              `json:"auto_refresh"`
	IntervalHours   int               `json:"interval_hours"`
	LastSuccessAt   *time.Time        `json:"last_success_at,omitempty"`
	LastError       string            `json:"last_error,omitempty"`
	UpdatedAt       time.Time         `json:"updated_at,omitempty"`
}

// PlanProjectionState records the latest catalog/pool versions projected into plans.inbound_bindings_json
// and surfaces any recoverable projection failure.
type PlanProjectionState struct {
	AppliedCatalogVersion int64     `json:"applied_catalog_version"`
	AppliedPoolVersion    int64     `json:"applied_pool_version"`
	LastError             string    `json:"last_error,omitempty"`
	UpdatedAt             time.Time `json:"updated_at,omitempty"`
}

const (
	CFAddressDisabled = "disabled"
	CFAddressDeleted  = "deleted"
)

type CFPoolEntry struct {
	Address string `json:"address"`
	Manual  bool   `json:"manual"`
	Source  bool   `json:"source"`
	Enabled bool   `json:"enabled"`
	Deleted bool   `json:"deleted"`
}

// Entries preserves manual then feed order, followed by retained deletion markers.
func (p CFPool) Entries() []CFPoolEntry {
	entries := []CFPoolEntry{}
	index := map[string]int{}
	add := func(address string, manual, source bool) {
		address = strings.ToLower(strings.TrimSpace(address))
		if address == "" {
			return
		}
		if i, exists := index[address]; exists {
			entries[i].Manual = entries[i].Manual || manual
			entries[i].Source = entries[i].Source || source
			return
		}
		state := p.AddressState[address]
		index[address] = len(entries)
		entries = append(entries, CFPoolEntry{Address: address, Manual: manual, Source: source, Enabled: state == "", Deleted: state == CFAddressDeleted})
	}
	for _, address := range p.ManualAddresses {
		add(address, true, false)
	}
	for _, address := range p.RemoteAddresses {
		add(address, false, true)
	}
	var deleted []string
	for address, state := range p.AddressState {
		if _, exists := index[address]; !exists && state == CFAddressDeleted {
			deleted = append(deleted, address)
		}
	}
	sort.Strings(deleted)
	for _, address := range deleted {
		add(address, false, false)
	}
	return entries
}

func (p CFPool) EffectiveAddresses() []string {
	out := []string{}
	for _, entry := range p.Entries() {
		if entry.Enabled {
			out = append(out, entry.Address)
		}
	}
	return out
}
