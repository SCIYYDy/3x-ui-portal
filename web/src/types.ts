export interface XUIConfig {
  base_url: string
  auth_mode: 'bearer' | 'session'
  api_token?: string
  username?: string
  password?: string
  insecure_skip_verify: boolean
  api_version: 'auto' | 'v3' | 'v2'
}

export type HWIDEnforceMode = 'off' | 'track' | 'strict'

export type ClashRulesetMode = 'managed' | 'manual'
export type ClashRulesetSource = 'url' | 'uploaded'
export type ClashRulesetBehavior = 'domain' | 'ipcidr' | 'classical'

export interface ClashRuleTargetOption {
  value: string
  label: string
  kind: 'proxy-group' | 'action'
}

export interface ClashRuleValidationError {
  line: number
  raw?: string
  message: string
}

export interface ClashRulesetConfig {
  name: string
  behavior: ClashRulesetBehavior
  target: string
  upstream_url: string
  source: ClashRulesetSource
  enabled: boolean
}

export interface ClashRulesetStatus {
  name: string
  behavior: ClashRulesetBehavior
  target: string
  upstream_url: string
  source: ClashRulesetSource
  enabled: boolean
  ready: boolean
  last_sync_at: string | null
  last_error: string
  rule_count: number
  size_bytes: number
  etag: string
  public_url?: string
}

export interface AdminRulesetsResponse {
  mode: ClashRulesetMode
  sync_hours: number
  ready: boolean
  rulesets: ClashRulesetStatus[]
}

export interface AdminSettingsResponse {
  settings: SiteSettings
  api_token_set: boolean
  xui_password_set: boolean
  valid_rule_targets: ClashRuleTargetOption[]
  rules_dedup_removed?: number
}

export interface SiteSettings {
  site_name: string
  site_logo_url?: string
  announcement: string
  public_base_url: string
  sub_title: string
  sub_update_interval: number
  default_public_host: string
  clash_rules_template: string
  clash_profile_name: string
  clash_auto_group_name: string
  clash_auto_url: string
  clash_auto_interval: number
  clash_auto_tolerance: number
  clash_auto_timeout: number
  clash_auto_lazy: boolean
  clash_ws_early_data: boolean
  clash_grpc_user_agent: string
  clash_ruleset_mode: ClashRulesetMode
  clash_ruleset_sync_hours: number
  clash_rulesets: ClashRulesetConfig[]
  hwid_enforce_mode: HWIDEnforceMode
  self_unbind_weekly_limit: number
  probe_interval_seconds: number
  traffic_sample_interval_seconds: number
  traffic_nic_factor: number
  traffic_alert_ratio_percent: number
  traffic_alert_min_mb: number
  xui: XUIConfig
}

export interface PlanInboundBinding {
  grpc_authority?: string
  inbound_id: number
  remark: string
  public_host: string
  public_port: number
  sni: string
  ws_host: string
  ws_path: string
  flow: string
  tls_override: '' | 'tls' | 'none'
  grpc_user_agent: string
  grpc_service_name: string
}

export interface Plan {
  id: number
  name: string
  description: string
  traffic_limit_gb: number
  traffic_rate?: number
  valid_days: number
  device_limit: number
  reset_cycle: 'monthly' | 'every_30d' | 'none'
  node_ids?: number[]
  inbound_bindings: PlanInboundBinding[]
  created_at?: string
  updated_at?: string
}

export type NodeCatalogMode = 'direct' | 'cf_domain' | 'cf_pool' | 'unconfigured'

export type Distribution = 'direct' | 'cf' | 'unsupported'

export interface PublishEndpoint {
  xhttp_mode?: string
  host?: string
  port?: number
  security?: string
  sni?: string
  transport_host?: string
  path?: string
  service_name?: string
  flow?: string
}

export type ClientTarget = 'generic_uri' | 'xray_uri' | 'mihomo_yaml' | 'mihomo_uri'
export type ClientSupport = Partial<Record<ClientTarget, { supported: boolean; reason?: string }>>
export interface ProtocolEvidence { source?: string; checked_at?: string }

export interface PublishRoute {
  inbound_id: number
  protocol?: string
  network: string
  name?: string
  origin?: PublishEndpoint
  public?: PublishEndpoint
  conditions?: string[]
  protocol_status?: string
  protocol_evidence?: ProtocolEvidence
  client_support?: ClientSupport
}

export interface NodeCatalogItem {
  origin?: PublishEndpoint
  routes?: PublishRoute[]
  client_support?: ClientSupport
  distribution?: Distribution
  distribution_reason?: string
  effective_cf_domain?: string
  inherit_cf_domain?: boolean
  inbound_id: number
  name: string
  mode: NodeCatalogMode
  host: string
  port: number
  enabled: boolean
  ready: boolean
  reason: string
  node_count: number
  bindings: PlanInboundBinding[]
  protocol?: string
  network?: string
  security?: string
  overrides?: Partial<PlanInboundBinding>
  ref_count?: number
}

export interface CFPoolEntry {
  address: string
  manual: boolean
  source: boolean
  enabled: boolean
  deleted: boolean
}

export interface CFPoolConfig {
  entries?: CFPoolEntry[]
  revision?: number
  default_cf_domain?: string
  addresses: string[]
  source_url: string
  auto_refresh: boolean
  interval_hours: number
  last_success_at?: string
  last_error?: string
  ref_count: number
  manual_addresses?: string[]
  source_addresses?: string[]
  referenced_plans?: { id: number; name: string }[]
  plan_ref_count?: number
  projection_pending?: boolean
  projection_error?: string
}

export interface NodeCatalogResponse {
  nodes: NodeCatalogItem[]
  pool: CFPoolConfig
}

export interface NodeCatalogUpdatePayload {
  inherit_cf_domain?: boolean
  name: string
  mode: NodeCatalogMode
  host: string
  port: number
  overrides?: Partial<PlanInboundBinding>
}

export interface CFPoolUpdatePayload {
  addresses: string[]
  source_url: string
  auto_refresh: boolean
  interval_hours: number
}

export interface PlanPreviewResponse {
  before_routes?: PublishRoute[]
  after_routes?: PublishRoute[]
  conversion_preview_id?: string
  before_bindings?: PlanInboundBinding[]
  after_bindings?: PlanInboundBinding[]
  before_nodes?: number
  after_nodes?: number
  affected_users: number
  over_quota_users: number
  added_inbound_ids: number[]
  removed_inbound_ids: number[]
  warnings: string[]
}

export interface PlanSyncUserFailure {
  user_id: number
  username: string
  error: string
}

export interface PlanSyncSummary {
  status: 'succeeded' | 'partial_failure' | 'failed'
  retryable?: boolean
  checkpoint_error?: string
  affected_users: number
  synced_users: number
  failed_users: number
  pending_users: number
  over_quota_users?: number
  added_inbound_ids?: number[]
  removed_inbound_ids?: number[]
  warnings?: string[]
  failures?: PlanSyncUserFailure[]
}

export interface User {
  id: number
  username: string
  role: 'admin' | 'member'
  status: 'active' | 'disabled' | 'expired' | 'traffic_exceeded'
  plan_id: number | null
  plan_name?: string
  sub_token: string
  client_uuid: string
  xui_email: string
  traffic_limit_bytes: number
  traffic_used_bytes: number
  traffic_up_bytes: number
  traffic_down_bytes: number
  raw_traffic_up_bytes?: number
  raw_traffic_down_bytes?: number
  device_limit: number
  device_count: number
  expires_at: string | null
  next_reset_at: string | null
  created_at: string
  updated_at: string
}

export interface DashboardData {
  target_counts?: Partial<Record<ClientTarget, number>> | null
  user: User
  plan: Plan | null
  site_name: string
  announcement: string
  sub_url: string
  v2ray_sub_url: string
  xray_sub_url?: string
  mihomo_uri_sub_url?: string
  clash_sub_url: string
  node_count: number
}

export interface InviteCode {
  id: number
  code: string
  plan_id: number
  plan_name?: string
  expires_at: string | null
  max_uses: number
  used_count: number
  status: 'active' | 'revoked'
  note: string
  created_at: string
}

export interface InviteUsage {
  id: number
  invite_id: number
  user_id: number
  username: string
  used_at: string
  client_ip: string
}

export interface Tutorial {
  id: number
  title: string
  platform: 'windows' | 'macos' | 'ios' | 'android' | 'general'
  content: string
  sort_order: number
  published: boolean
  created_at?: string
  updated_at?: string
}

export interface DownloadItem {
  id: number
  name: string
  platform: 'windows' | 'macos' | 'ios' | 'android' | 'other'
  version: string
  description: string
  storage_mode: 'local' | 'external'
  external_url: string
  file_name: string
  file_size: number
  sha256: string
  sort_order: number
  download_url: string
  created_at?: string
}

export interface XUIInboundSummary {
  edit_revision?: string
  panel_options?: Record<string, unknown>
  id: number
  remark: string
  protocol: string
  listen: string
  port: number
  enable: boolean
  up?: number
  down?: number
  total?: number
  expiry_time?: number
  tag?: string
  network: string
  security: string
  sni: string
  cert_file?: string
  key_file?: string
  ws_path: string
  ws_host: string
  grpc_service_name?: string
  xhttp_path?: string
  xhttp_host?: string
  xhttp_mode?: string
  reality_dest?: string
  reality_server_names?: string[]
  reality_private_key?: string
  reality_short_ids?: string[]
  reality_min_client_ver?: string
  ss_method?: string
  ss_password?: string
  raw_settings?: string
  raw_stream_settings?: string
  raw_sniffing?: string
  client_count: number
}

export interface SyncReport {
  skipped: boolean
  synced_users: number
  disabled_expired: number
  disabled_exceeded: number
  reset_users: number
  errors?: string[]
  completed_at: string
}

export interface AdminOverview {
  member_count: number
  active_count: number
  disabled_count: number
  expired_count: number
  exceeded_count: number
  active_invites: number
  plan_count: number
  total_traffic_bytes: number
  xui: {
    configured: boolean
    base_url: string
    connected: boolean
    version: string
    inbound_count?: number
    error?: string
  }
  last_sync: SyncReport | null
}

export interface UserDevice {
  id: number
  user_id: number
  hwid: string
  device_model: string
  device_os: string
  os_version: string
  app_version: string
  user_agent: string
  first_seen_at: string
  last_seen_at: string
  last_ip: string
}

export interface DeviceUnbindLog {
  id: number
  user_id: number
  hwid: string
  device_model: string
  actor: 'member' | 'admin'
  created_at: string
}

export interface MemberDevicesResponse {
  devices: UserDevice[]
  device_limit: number
  hwid_enforce_mode: HWIDEnforceMode
  self_unbind_weekly_limit: number
  self_unbind_used_7d: number
  self_unbind_remaining_7d: number
}

export interface AdminUserDevicesResponse {
  user: User
  devices: UserDevice[]
  unbind_logs: DeviceUnbindLog[]
  device_limit: number
}

export type ProbeStatus = 'online' | 'degraded' | 'offline' | 'unknown'

export interface MemberNodeStatus {
  probe_mode?: 'tcp' | 'tls'
  protocol_status?: string
  protocol_evidence?: ProtocolEvidence
  inbound_id: number
  name: string
  protocol: string
  network: string
  security: string
  status: ProbeStatus
  latency_ms: number
  uptime_pct: number
  checked_at: string | null
}

export interface MemberNodesStatusResponse {
  nodes: MemberNodeStatus[]
  last_probed_at: string | null
}

export interface AdminNodeStatus {
  protocol_status?: string
  protocol_evidence?: ProtocolEvidence
  inbound_id: number
  name: string
  plan_names?: string[]
  protocol: string
  network: string
  security: string
  target: string
  probe_mode: 'tcp' | 'tls'
  status: ProbeStatus
  latency_ms: number
  uptime_pct: number
  sample_count: number
  error?: string
  checked_at: string | null
}

export interface AdminNodesStatusResponse {
  nodes: AdminNodeStatus[]
  last_probed_at: string | null
  interval_seconds: number
}

export type TrafficRangeKey = '24h' | '7d' | '30d' | '90d'

export interface TrafficPieSummary {
  node_managed_nic_bytes: number
  node_unmanaged_nic_bytes: number
  non_node_total_bytes: number
  nic_total_bytes: number
  node_managed_raw_bytes: number
  node_unmanaged_raw_bytes: number
  portal_download_bytes: number
  portal_web_bytes: number
  non_node_other_bytes: number
  non_node_ratio: number
  alert: boolean
  alert_ratio_percent: number
  alert_min_mb: number
}

export interface TrafficSeriesPoint {
  ts: number
  label: string
  day_date?: string
  nic_rx_bytes: number
  nic_tx_bytes: number
  nic_total_bytes: number
  node_managed_raw_bytes: number
  node_managed_nic_bytes: number
  node_unmanaged_raw_bytes: number
  node_unmanaged_nic_bytes: number
  portal_download_bytes: number
  portal_web_bytes: number
  non_node_other_bytes: number
  non_node_total_bytes: number
  non_node_ratio: number
  peak_non_node_hour_bytes?: number
  sample_count: number
}

export interface TrafficCollectorStatus {
  interval_seconds: number
  nic_source: string
  layers: string[]
  conntrack_active: boolean
  conntrack_status: string
  access_log_active: boolean
  access_log_path?: string
  last_sample_at: string | null
  baseline_ready: boolean
}

export interface TrafficSummaryResponse {
  range: TrafficRangeKey
  granularity: 'hour' | 'day'
  nic_factor: number
  pie: TrafficPieSummary
  series: TrafficSeriesPoint[]
  collector: TrafficCollectorStatus
}

export interface TrafficTopItem {
  rank: number
  category: string
  categories?: string[]
  item_key: string
  source_ip: string
  dst_port: number
  proto: string
  actor: string
  target: string
  rx_bytes: number
  tx_bytes: number
  total_bytes: number
  conn_count: number
  share_ratio: number
  last_seen_at: string
}

export interface TrafficNonNodeTopResponse {
  range: string
  detail_clamped_7d: boolean
  hour_ts: number
  start_hour_ts: number
  end_hour_ts: number
  category: string
  nic_total_bytes: number
  non_node_total_bytes: number
  portal_download_bytes: number
  portal_web_bytes: number
  non_node_other_bytes: number
  attributed_bytes: number
  attributed_ratio: number
  unattributed_bytes: number
  unmanaged_raw_bytes: number
  unmanaged_nic_bytes: number
  items: TrafficTopItem[]
  collector: TrafficCollectorStatus
}

export interface TrafficManualSampleResponse {
  throttled: boolean
  cooldown_remaining_seconds?: number
  message?: string
  collector: TrafficCollectorStatus
}

export type IPGuardDurationKey = '1h' | '24h' | '7d' | 'permanent'
export type IPGuardBanSource = 'auto' | 'manual'
export type IPGuardBanStatus = 'active' | 'unbanned' | 'expired' | 'superseded'
export type IPGuardAnomalyStatus = 'banned' | 'suspicious' | 'observed'

export interface IPGuardPortHit {
  dst_port: number
  hit_count: number
  first_seen_at: string
  last_seen_at: string
}

export interface IPGuardSummary {
  today_suspicious_count: number
  active_ban_count: number
  today_auto_ban_count: number
  anomaly_count: number
  history_ban_count: number
}

export interface IPGuardConfig {
  auto_ban_enabled: boolean
  auto_ban_enabled_at?: string | null
  auto_ban_effective: boolean
  window_seconds: number
  min_distinct_ports: number
  consecutive_windows: number
  auto_ban_duration_seconds: number
  anomaly_retention_days: number
}

export interface IPGuardLogSourceStatus {
  configured: boolean
  available: boolean
  path?: string
  error?: string
  last_scan_at?: string | null
  last_event_at?: string | null
  total_parsed: number
  total_ignored: number
}

export type IPGuardKernelVerifyState =
  | 'verified'
  | 'unverified'
  | 'mismatch'
  | 'residual'
  | 'unavailable'

export interface IPGuardEnforcerStatus {
  available: boolean
  backend: string
  table_name: string
  target_ports: number[]
  protected_ports: number[]
  config_conflict: boolean
  conflict_ports?: number[]
  conflict_details?: string[]
  error?: string
  kernel_table_present: boolean
  kernel_active_count: number
  db_active_count: number
  in_sync: boolean
  kernel_verify_state: IPGuardKernelVerifyState
  residual_table?: boolean
  last_sync_at?: string | null
  last_sync_error?: string
  last_read_error?: string
}

export interface IPGuardStatus {
  log_source: IPGuardLogSourceStatus
  enforcer: IPGuardEnforcerStatus
  listening_ports_available: boolean
  listening_ports_error?: string
  excluded_ports: number[]
}

export interface IPGuardAnomaly {
  ip: string
  status: IPGuardAnomalyStatus
  first_seen_at: string
  last_seen_at: string
  hit_count: number
  distinct_port_count: number
  suspicious: boolean
  last_suspicious_at?: string | null
  top_ports: IPGuardPortHit[]
  active_ban_id?: number
  active_ban_source?: IPGuardBanSource | ''
  ban_count: number
}

export interface IPGuardBan {
  id: number
  ip: string
  source: IPGuardBanSource
  status: IPGuardBanStatus
  duration_key: IPGuardDurationKey
  reason: string
  created_by: string
  created_at: string
  expires_at: string | null
  ended_at?: string | null
  unbanned_by?: string
  unbanned_at?: string | null
  trigger_window1_start?: string | null
  trigger_window1_end?: string | null
  trigger_window1_ports?: number
  trigger_window2_start?: string | null
  trigger_window2_end?: string | null
  trigger_window2_ports?: number
  remaining_seconds?: number | null
  kernel_enforced: boolean
}

export interface IPGuardOverviewResponse {
  summary: IPGuardSummary
  config: IPGuardConfig
  status: IPGuardStatus
  anomalies: IPGuardAnomaly[]
  bans: IPGuardBan[]
  has_more_history: boolean
  has_more_anomalies: boolean
  server_time: string
}

export interface IPGuardBanListPageResponse {
  items: IPGuardBan[]
  total: number
  has_more: boolean
  server_time: string
}

export interface IPGuardAnomalyListPageResponse {
  items: IPGuardAnomaly[]
  total: number
  has_more: boolean
  server_time: string
}

export interface IPGuardBanMutationResponse {
  ban: IPGuardBan
  overview: IPGuardOverviewResponse
}

export interface IPGuardIPDetailResponse {
  ip: string
  anomaly: {
    ip: string
    first_seen_at: string
    last_seen_at: string
    hit_count: number
    distinct_port_count: number
    suspicious: boolean
    last_suspicious_at?: string | null
  } | null
  ports: IPGuardPortHit[]
  active_ban: IPGuardBan | null
  ban_history: IPGuardBan[]
  ban_stats: {
    total_count: number
    auto_count: number
    manual_count: number
  }
  evidence_cutoff_at?: string | null
  server_time: string
}
