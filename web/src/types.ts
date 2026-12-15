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

export interface SiteSettings {
  site_name: string
  announcement: string
  public_base_url: string
  sub_title: string
  sub_update_interval: number
  default_public_host: string
  clash_rules_template: string
  hwid_enforce_mode: HWIDEnforceMode
  self_unbind_weekly_limit: number
  probe_interval_seconds: number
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
