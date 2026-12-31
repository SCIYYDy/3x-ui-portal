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
  inbound_bindings: PlanInboundBinding[]
  created_at?: string
  updated_at?: string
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
  user: User
  plan: Plan | null
  site_name: string
  announcement: string
  sub_url: string
  v2ray_sub_url: string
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

export type HoneypotState = 'not_configured' | 'active' | 'stale' | 'invalid'

export interface HoneypotBaitPortStat {
  port: number
  proto: string
  service: string
  hits: number
  bytes: number
}

export interface HoneypotBannedIP {
  ip: string
  family: 'ipv4' | 'ipv6' | string
  timeout_seconds: number
  expires_in_seconds: number
  hits: number
  bytes: number
}

export interface HoneypotSetupGuide {
  script_repo_path: string
  script_url: string
  script_raw_url: string
  expected_status_path: string
  quick_start_command: string
  local_run_command: string
  unban_command_prefix: string
  docker_mount_hint: string
  safety_note: string
}

export interface HoneypotStatusResponse {
  state: HoneypotState
  message?: string
  warning?: string
  status_path: string
  generated_at?: string
  age_seconds?: number
  stale_after_seconds?: number
  host_hostname?: string
  nft_table?: string
  ban_timeout_seconds?: number
  max_entries?: number
  export_interval_seconds?: number
  bait_ports: HoneypotBaitPortStat[]
  whitelist_count: number
  cf_whitelist_enabled: boolean
  active_ban_count: number
  dropped_packets_total: number
  dropped_bytes_total: number
  total_matched_ips: number
  banned_ips: HoneypotBannedIP[]
  setup_guide: HoneypotSetupGuide
}
