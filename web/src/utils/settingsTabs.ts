import type { ClashRuleValidationError, ClashRulesetSource, SiteSettings } from '../types'

export type SettingsTabKey = 'basic' | 'monitor' | 'clash' | 'rules'

export interface SettingsTabDef {
  key: SettingsTabKey
  label: string
}

export const DEFAULT_SETTINGS_TAB: SettingsTabKey = 'basic'

export const SETTINGS_TABS: readonly SettingsTabDef[] = [
  { key: 'basic', label: '基础设置' },
  { key: 'monitor', label: '设备监控' },
  { key: 'clash', label: 'Clash 参数' },
  { key: 'rules', label: '分流规则' },
] as const

const VALID_TAB_KEYS = new Set<string>(SETTINGS_TABS.map((t) => t.key))

export const SETTINGS_FIELD_TAB_MAP: Readonly<Record<string, SettingsTabKey>> = {
  // 基础设置
  'xui.base_url': 'basic',
  'xui.auth_mode': 'basic',
  'xui.api_version': 'basic',
  'xui.api_token': 'basic',
  'xui.username': 'basic',
  'xui.password': 'basic',
  'xui.insecure_skip_verify': 'basic',
  site_name: 'basic',
  sub_title: 'basic',
  clash_profile_name: 'basic',
  sub_update_interval: 'basic',
  public_base_url: 'basic',
  default_public_host: 'basic',
  announcement: 'basic',

  // 设备监控
  hwid_enforce_mode: 'monitor',
  self_unbind_weekly_limit: 'monitor',
  probe_interval_seconds: 'monitor',
  traffic_sample_interval_seconds: 'monitor',
  traffic_nic_factor: 'monitor',
  traffic_alert_ratio_percent: 'monitor',
  traffic_alert_min_mb: 'monitor',

  // Clash 参数
  clash_auto_group_name: 'clash',
  clash_auto_interval: 'clash',
  clash_auto_tolerance: 'clash',
  clash_auto_timeout: 'clash',
  clash_auto_url: 'clash',
  clash_grpc_user_agent: 'clash',
  clash_auto_lazy: 'clash',
  clash_ws_early_data: 'clash',

  // 分流规则
  clash_ruleset_mode: 'rules',
  clash_ruleset_sync_hours: 'rules',
  clash_rules_template: 'rules',
  clash_rulesets: 'rules',
}

export function isSettingsTabKey(val: unknown): val is SettingsTabKey {
  return typeof val === 'string' && VALID_TAB_KEYS.has(val)
}

export function parseSettingsTab(queryValue: unknown): SettingsTabKey {
  const raw = Array.isArray(queryValue) ? queryValue[0] : queryValue
  if (isSettingsTabKey(raw)) return raw
  return DEFAULT_SETTINGS_TAB
}

export function getSettingsTabLabel(key: SettingsTabKey): string {
  return SETTINGS_TABS.find((t) => t.key === key)?.label || SETTINGS_TABS[0].label
}

export function getNextTabKeyForKeyboard(
  currentIndex: number,
  key: string,
): SettingsTabKey | null {
  const total = SETTINGS_TABS.length
  if (total === 0) return null
  if (key === 'ArrowRight') {
    return SETTINGS_TABS[(currentIndex + 1) % total].key
  }
  if (key === 'ArrowLeft') {
    return SETTINGS_TABS[(currentIndex - 1 + total) % total].key
  }
  if (key === 'Home') {
    return SETTINGS_TABS[0].key
  }
  if (key === 'End') {
    return SETTINGS_TABS[total - 1].key
  }
  return null
}

export function serializeSettingsTabSlice(form: SiteSettings, tab: SettingsTabKey): string {
  switch (tab) {
    case 'basic':
      return JSON.stringify({
        site_name: form.site_name,
        announcement: form.announcement,
        public_base_url: form.public_base_url,
        sub_title: form.sub_title,
        sub_update_interval: form.sub_update_interval,
        default_public_host: form.default_public_host,
        clash_profile_name: form.clash_profile_name,
        xui: { ...form.xui },
      })
    case 'monitor':
      return JSON.stringify({
        hwid_enforce_mode: form.hwid_enforce_mode,
        self_unbind_weekly_limit: form.self_unbind_weekly_limit,
        probe_interval_seconds: form.probe_interval_seconds,
        traffic_sample_interval_seconds: form.traffic_sample_interval_seconds,
        traffic_nic_factor: form.traffic_nic_factor,
        traffic_alert_ratio_percent: form.traffic_alert_ratio_percent,
        traffic_alert_min_mb: form.traffic_alert_min_mb,
      })
    case 'clash':
      return JSON.stringify({
        clash_auto_group_name: form.clash_auto_group_name,
        clash_auto_url: form.clash_auto_url,
        clash_auto_interval: form.clash_auto_interval,
        clash_auto_tolerance: form.clash_auto_tolerance,
        clash_auto_timeout: form.clash_auto_timeout,
        clash_auto_lazy: form.clash_auto_lazy,
        clash_ws_early_data: form.clash_ws_early_data,
        clash_grpc_user_agent: form.clash_grpc_user_agent,
      })
    case 'rules':
      return JSON.stringify({
        clash_ruleset_mode: form.clash_ruleset_mode,
        clash_ruleset_sync_hours: form.clash_ruleset_sync_hours,
        clash_rules_template: form.clash_rules_template,
        clash_rulesets: (form.clash_rulesets || []).map((rs) => ({ ...rs })),
      })
  }
}

export function serializeSettingsForm(form: SiteSettings): string {
  const { site_logo_url: _siteLogoURL, ...rest } = form
  return JSON.stringify({
    ...rest,
    xui: { ...form.xui },
    clash_rulesets: (form.clash_rulesets || []).map((rs) => ({ ...rs })),
  })
}

export function cloneSiteSettings(settings: SiteSettings): SiteSettings {
  return {
    ...settings,
    xui: { ...settings.xui },
    clash_rulesets: (settings.clash_rulesets || []).map((rs) => ({ ...rs })),
  }
}

export type PersistedRulesetBaselineMutation =
  | { type: 'source'; name: string; source: ClashRulesetSource }
  | { type: 'delete'; name: string }

/**
 * Surgically reflects a server-persisted ruleset change into the clean settings baseline
 * without marking unrelated unsaved drafts as clean or clean tabs as dirty.
 */
export function patchPersistedRulesetInBaseline(
  baseline: SiteSettings | null,
  mutation: PersistedRulesetBaselineMutation,
): SiteSettings | null {
  if (!baseline) return null
  const next = cloneSiteSettings(baseline)
  if (mutation.type === 'source') {
    const item = next.clash_rulesets.find((rs) => rs.name === mutation.name)
    if (item) {
      item.source = mutation.source
    }
  } else if (mutation.type === 'delete') {
    next.clash_rulesets = next.clash_rulesets.filter((rs) => rs.name !== mutation.name)
  }
  return next
}

/**
 * Defense-in-depth check before applying a PUT /api/admin/settings response over live form state:
 * only overwrite the form when it has not diverged from what was submitted.
 */
export function shouldApplyPutResponseToForm(
  submittedSnapshot: string,
  currentSnapshot: string,
): boolean {
  return submittedSnapshot !== '' && submittedSnapshot === currentSnapshot
}

export function createSettingsTabSnapshots(form: SiteSettings): Record<SettingsTabKey, string> {
  return {
    basic: serializeSettingsTabSlice(form, 'basic'),
    monitor: serializeSettingsTabSlice(form, 'monitor'),
    clash: serializeSettingsTabSlice(form, 'clash'),
    rules: serializeSettingsTabSlice(form, 'rules'),
  }
}

export function computeDirtySettingsTabs(
  form: SiteSettings,
  cleanSnapshots: Partial<Record<SettingsTabKey, string>>,
): SettingsTabKey[] {
  const dirty: SettingsTabKey[] = []
  for (const tab of SETTINGS_TABS) {
    const baseline = cleanSnapshots[tab.key]
    if (baseline && serializeSettingsTabSlice(form, tab.key) !== baseline) {
      dirty.push(tab.key)
    }
  }
  return dirty
}

export function computeSettingsTabErrorCounts(
  fieldErrors: Record<string, string>,
  ruleErrors: ClashRuleValidationError[],
): Record<SettingsTabKey, number> {
  const counts: Record<SettingsTabKey, number> = {
    basic: 0,
    monitor: 0,
    clash: 0,
    rules: 0,
  }
  for (const [field, msg] of Object.entries(fieldErrors)) {
    if (!msg) continue
    const tab = SETTINGS_FIELD_TAB_MAP[field] || DEFAULT_SETTINGS_TAB
    counts[tab]++
  }
  counts.rules += ruleErrors.length
  return counts
}

export interface LocatedSettingsError {
  tab: SettingsTabKey
  field: string
  message: string
}

/**
 * Finds the highest-priority validation error for save feedback:
 * prefers an error on the currently active tab so the user isn't jumped away unnecessarily;
 * otherwise returns the first error in tab order so the UI can navigate straight to it.
 */
export function locateFirstSettingsValidationError(
  fieldErrors: Record<string, string>,
  ruleErrors: ClashRuleValidationError[],
  activeTab: SettingsTabKey,
): LocatedSettingsError | null {
  const errorsByTab: Record<SettingsTabKey, LocatedSettingsError[]> = {
    basic: [],
    monitor: [],
    clash: [],
    rules: [],
  }

  for (const [field, message] of Object.entries(fieldErrors)) {
    if (!message) continue
    const tab = SETTINGS_FIELD_TAB_MAP[field] || DEFAULT_SETTINGS_TAB
    errorsByTab[tab].push({ tab, field, message })
  }

  if (ruleErrors.length > 0) {
    errorsByTab.rules.push({
      tab: 'rules',
      field: 'clash_rules_template',
      message: ruleErrors[0].message,
    })
  }

  if (errorsByTab[activeTab].length > 0) {
    return errorsByTab[activeTab][0]
  }

  for (const tab of SETTINGS_TABS) {
    if (errorsByTab[tab.key].length > 0) {
      return errorsByTab[tab.key][0]
    }
  }

  return null
}

export interface InferredServerErrorLocation {
  tab: SettingsTabKey
  field?: string
}

/**
 * Infers which settings tab owns a backend validation error returned by PUT /api/admin/settings.
 */
export function inferServerSettingsErrorLocation(
  message: string,
  ruleErrors?: ClashRuleValidationError[] | null,
): InferredServerErrorLocation | null {
  if (Array.isArray(ruleErrors) && ruleErrors.length > 0) {
    return { tab: 'rules', field: 'clash_rules_template' }
  }
  const text = (message || '').trim()
  if (!text) return null

  if (/auto\s*测速\s*URL|clash_auto_url/i.test(text)) {
    return { tab: 'clash', field: 'clash_auto_url' }
  }
  if (/auto\s*策略组|测速间隔|容差阈值|单次超时|clash_auto/i.test(text)) {
    return { tab: 'clash' }
  }
  if (/规则集|分流规则|RULE-SET|Mihomo|Clash.*YAML|自定义规则/i.test(text)) {
    return { tab: 'rules', field: 'clash_rules_template' }
  }
  if (/HWID|自助解绑|探活|网卡|采样周期|告警占比|告警最低/i.test(text)) {
    return { tab: 'monitor' }
  }
  if (/3x-ui|base_url|站点|订阅|域名/i.test(text)) {
    return { tab: 'basic' }
  }
  return null
}
