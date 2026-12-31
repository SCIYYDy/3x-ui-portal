import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import type { SiteSettings } from '../src/types.ts'
import {
  DEFAULT_SETTINGS_TAB,
  SETTINGS_FIELD_TAB_MAP,
  SETTINGS_TABS,
  cloneSiteSettings,
  computeDirtySettingsTabs,
  computeSettingsTabErrorCounts,
  createSettingsTabSnapshots,
  getNextTabKeyForKeyboard,
  getSettingsTabLabel,
  inferServerSettingsErrorLocation,
  locateFirstSettingsValidationError,
  parseSettingsTab,
  patchPersistedRulesetInBaseline,
  serializeSettingsForm,
  shouldApplyPutResponseToForm,
} from '../src/utils/settingsTabs.ts'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const WEB_SRC_DIR = path.resolve(__dirname, '../src')

function makeSampleSettings(): SiteSettings {
  return {
    site_name: 'Demo Portal',
    site_logo_url: '',
    announcement: '测试公告内容',
    public_base_url: 'https://portal.example.test',
    sub_title: '测试节点订阅',
    sub_update_interval: 24,
    default_public_host: 'edge.example.test',
    clash_rules_template: 'DOMAIN-SUFFIX,corp.example.test,DIRECT',
    clash_profile_name: 'demo-clash',
    clash_auto_group_name: 'auto',
    clash_auto_url: 'https://www.gstatic.com/generate_204',
    clash_auto_interval: 300,
    clash_auto_tolerance: 80,
    clash_auto_timeout: 2000,
    clash_auto_lazy: true,
    clash_ws_early_data: true,
    clash_grpc_user_agent: '',
    clash_ruleset_mode: 'managed',
    clash_ruleset_sync_hours: 24,
    clash_rulesets: [
      {
        name: 'direct',
        behavior: 'domain',
        target: 'DIRECT',
        upstream_url: 'https://github.com/Loyalsoldier/clash-rules/releases/latest/download/direct.txt',
        source: 'url',
        enabled: true,
      },
    ],
    hwid_enforce_mode: 'track',
    self_unbind_weekly_limit: 2,
    probe_interval_seconds: 120,
    traffic_sample_interval_seconds: 300,
    traffic_nic_factor: 2.0,
    traffic_alert_ratio_percent: 30,
    traffic_alert_min_mb: 1024,
    xui: {
      base_url: 'https://xui.example.test:2053/panel',
      auth_mode: 'session',
      api_token: '',
      username: 'demo-admin',
      password: '',
      insecure_skip_verify: false,
      api_version: 'auto',
    },
  }
}

test('SETTINGS_TABS defines 4 concise task tabs with basic as default and no "all" mega-tab', () => {
  assert.equal(DEFAULT_SETTINGS_TAB, 'basic')
  assert.deepEqual(
    SETTINGS_TABS.map((t) => t.key),
    ['basic', 'monitor', 'clash', 'rules'],
  )
  for (const tab of SETTINGS_TABS) {
    assert.ok(tab.label.length > 0 && tab.label.length <= 10, `tab label "${tab.label}" should be concise`)
    assert.equal(tab.label.includes('全部'), false, 'must not define an "All" mega-tab')
  }
})

test('parseSettingsTab validates query values and falls back to default tab safely', () => {
  assert.equal(parseSettingsTab(undefined), 'basic')
  assert.equal(parseSettingsTab(null), 'basic')
  assert.equal(parseSettingsTab(''), 'basic')
  assert.equal(parseSettingsTab('unknown'), 'basic')
  assert.equal(parseSettingsTab('monitor'), 'monitor')
  assert.equal(parseSettingsTab('clash'), 'clash')
  assert.equal(parseSettingsTab('rules'), 'rules')
  assert.equal(parseSettingsTab(['rules', 'basic']), 'rules')
  assert.equal(parseSettingsTab(['invalid']), 'basic')
})

test('getNextTabKeyForKeyboard supports ArrowLeft, ArrowRight (wrapping), Home, and End', () => {
  assert.equal(getNextTabKeyForKeyboard(0, 'ArrowRight'), 'monitor')
  assert.equal(getNextTabKeyForKeyboard(3, 'ArrowRight'), 'basic')
  assert.equal(getNextTabKeyForKeyboard(0, 'ArrowLeft'), 'rules')
  assert.equal(getNextTabKeyForKeyboard(2, 'ArrowLeft'), 'monitor')
  assert.equal(getNextTabKeyForKeyboard(2, 'Home'), 'basic')
  assert.equal(getNextTabKeyForKeyboard(1, 'End'), 'rules')
  assert.equal(getNextTabKeyForKeyboard(1, 'Enter'), null)
  assert.equal(getNextTabKeyForKeyboard(1, 'Tab'), null)
})

test('Per-tab dirty tracking isolates edits per group and preserves multi-tab drafts', () => {
  const form = makeSampleSettings()
  const clean = createSettingsTabSnapshots(form)

  assert.deepEqual(computeDirtySettingsTabs(form, clean), [])

  // Editing basic + clash marks only those two tabs dirty
  form.site_name = 'Updated Portal'
  form.clash_auto_interval = 180
  assert.deepEqual(computeDirtySettingsTabs(form, clean), ['basic', 'clash'])

  // Editing monitor adds monitor without clearing basic/clash
  form.probe_interval_seconds = 60
  assert.deepEqual(computeDirtySettingsTabs(form, clean), ['basic', 'monitor', 'clash'])

  // Editing ruleset order/content marks rules dirty
  form.clash_rulesets[0].enabled = false
  assert.deepEqual(computeDirtySettingsTabs(form, clean), ['basic', 'monitor', 'clash', 'rules'])

  // Reverting basic clears only basic dirty flag
  form.site_name = 'Demo Portal'
  assert.deepEqual(computeDirtySettingsTabs(form, clean), ['monitor', 'clash', 'rules'])
})

test('Cross-tab validation error counting and localization targets the owning group', () => {
  const counts = computeSettingsTabErrorCounts(
    {
      probe_interval_seconds: '节点探活间隔必须为不少于 10 秒的整数',
      clash_auto_timeout: '单次超时必须在 500 至 10000 ms 之间',
    },
    [{ line: 2, message: '第 2 行：未知目标策略组 "PROXY"' }],
  )
  assert.deepEqual(counts, { basic: 0, monitor: 1, clash: 1, rules: 1 })

  // When active tab is clean (basic), locateFirst picks first offending tab in order (monitor)
  const fromBasic = locateFirstSettingsValidationError(
    {
      probe_interval_seconds: '节点探活间隔必须为不少于 10 秒的整数',
      clash_auto_timeout: '单次超时必须在 500 至 10000 ms 之间',
    },
    [{ line: 2, message: '第 2 行：未知目标策略组 "PROXY"' }],
    'basic',
  )
  assert.deepEqual(fromBasic, {
    tab: 'monitor',
    field: 'probe_interval_seconds',
    message: '节点探活间隔必须为不少于 10 秒的整数',
  })

  // When active tab itself has an error (clash), stay on active tab first
  const fromClash = locateFirstSettingsValidationError(
    {
      probe_interval_seconds: '节点探活间隔必须为不少于 10 秒的整数',
      clash_auto_timeout: '单次超时必须在 500 至 10000 ms 之间',
    },
    [{ line: 2, message: '第 2 行：未知目标策略组 "PROXY"' }],
    'clash',
  )
  assert.deepEqual(fromClash, {
    tab: 'clash',
    field: 'clash_auto_timeout',
    message: '单次超时必须在 500 至 10000 ms 之间',
  })

  // When only rule errors exist, jump to rules tab
  const onlyRules = locateFirstSettingsValidationError(
    {},
    [{ line: 1, message: '第 1 行：不支持的规则类型 "BAD"' }],
    'basic',
  )
  assert.deepEqual(onlyRules, {
    tab: 'rules',
    field: 'clash_rules_template',
    message: '第 1 行：不支持的规则类型 "BAD"',
  })
})

test('inferServerSettingsErrorLocation maps backend 400 errors to the right tab and field', () => {
  assert.deepEqual(
    inferServerSettingsErrorLocation('auto 测速 URL 格式无效，仅支持 http 或 https 协议'),
    { tab: 'clash', field: 'clash_auto_url' },
  )
  assert.deepEqual(
    inferServerSettingsErrorLocation('Clash 分流规则存在 1 处错误', [{ line: 1, message: 'bad' }]),
    { tab: 'rules', field: 'clash_rules_template' },
  )
  assert.deepEqual(
    inferServerSettingsErrorLocation('规则集 proxy 上游地址无效: unsupported scheme'),
    { tab: 'rules', field: 'clash_rules_template' },
  )
  assert.equal(getSettingsTabLabel('monitor'), '设备监控')
  assert.equal(SETTINGS_FIELD_TAB_MAP.traffic_nic_factor, 'monitor')
})

test('patchPersistedRulesetInBaseline reflects server-persisted ruleset mutations without clobbering unrelated drafts', () => {
  const baseline = makeSampleSettings()
  baseline.clash_rulesets.push({
    name: 'proxy',
    behavior: 'domain',
    target: '🚀 节点选择',
    upstream_url: 'https://github.com/Loyalsoldier/clash-rules/releases/latest/download/proxy.txt',
    source: 'url',
    enabled: true,
  })
  const form = cloneSiteSettings(baseline)

  // User edits basic tab first (dirtyTabs = ['basic'])
  form.site_name = 'Unsaved Draft'
  let nextBase = patchPersistedRulesetInBaseline(baseline, {
    type: 'source',
    name: 'proxy',
    source: 'uploaded',
  })
  assert.ok(nextBase)
  form.clash_rulesets[1].source = 'uploaded'

  // Unsaved basic draft stays dirty; rules tab is NOT falsely marked dirty
  assert.deepEqual(
    computeDirtySettingsTabs(form, createSettingsTabSnapshots(nextBase)),
    ['basic'],
  )

  // Deleting a server-persisted ruleset removes only that entry from baseline; basic draft remains dirty
  nextBase = patchPersistedRulesetInBaseline(nextBase, { type: 'delete', name: 'proxy' })
  assert.ok(nextBase)
  form.clash_rulesets = form.clash_rulesets.filter((r) => r.name !== 'proxy')
  assert.deepEqual(
    computeDirtySettingsTabs(form, createSettingsTabSnapshots(nextBase)),
    ['basic'],
  )

  // Reverting basic draft restores clean state across all tabs
  form.site_name = baseline.site_name
  assert.deepEqual(computeDirtySettingsTabs(form, createSettingsTabSnapshots(nextBase)), [])
})

test('shouldApplyPutResponseToForm allows applying response only when live form matches submitted snapshot', () => {
  const form = makeSampleSettings()
  const submitted = serializeSettingsForm(form)
  assert.equal(shouldApplyPutResponseToForm(submitted, serializeSettingsForm(form)), true)
  assert.equal(shouldApplyPutResponseToForm('', submitted), false)

  form.probe_interval_seconds = 77
  assert.equal(shouldApplyPutResponseToForm(submitted, serializeSettingsForm(form)), false)
})

test('AdminSettingsTab & CSS static audit: scoped styles, aligned 2-col cards, mutation locks, and no stale wasClean/idx', () => {
  const sfc = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/AdminSettingsTab.vue'), 'utf8')
  const css = fs.readFileSync(path.join(WEB_SRC_DIR, 'styles/main.css'), 'utf8')

  // Uses .tabs and .tab-btn with proper ARIA tablist/tab/tabpanel semantics
  assert.ok(sfc.includes('class="tabs settings-tabs"'), 'must reuse .tabs class')
  assert.ok(sfc.includes('class="tab-btn"'), 'must reuse .tab-btn class')
  assert.ok(sfc.includes('role="tablist"'), 'must expose role="tablist"')
  assert.ok(sfc.includes('role="tab"'), 'must expose role="tab"')
  assert.ok(sfc.includes('role="tabpanel"'), 'must expose role="tabpanel"')
  assert.ok(sfc.includes('@keydown="onTabKeydown'), 'must wire keyboard tab navigation')

  // All 4 panels exist, carry settings-tab-panel, and use v-show + hidden so only one panel is visible at a time
  for (const key of ['basic', 'monitor', 'clash', 'rules']) {
    assert.ok(sfc.includes(`id="settings-panel-${key}"`), `missing panel for ${key}`)
    assert.ok(sfc.includes(`v-show="activeTab === '${key}'"`), `panel ${key} must show only when active`)
  }

  // Hidden file inputs for site logo and ruleset upload stay mounted outside tab panels
  const firstPanelIdx = sfc.indexOf('id="settings-panel-basic"')
  const logoInputIdx = sfc.indexOf('ref="siteLogoInputRef"')
  const rulesetUploadIdx = sfc.indexOf('ref="uploadInputRef"')
  assert.ok(logoInputIdx > 0 && logoInputIdx < firstPanelIdx, 'siteLogoInputRef must stay outside tab panels')
  assert.ok(rulesetUploadIdx > 0 && rulesetUploadIdx < firstPanelIdx, 'uploadInputRef must stay outside tab panels')

  // PanelModal close guard remains intact
  assert.ok(sfc.includes('<PanelModal'), 'must preserve PanelModal for add ruleset modal')
  assert.ok(sfc.includes(':dirty="isAddRulesetDirty"'), 'must preserve dirty guard on add ruleset modal')

  // In-flight write locks, baseline-aware ruleset mutations, no stale wasClean or stale delete idx
  assert.ok(sfc.includes('isSettingsMutationLocked'), 'must define unified settings mutation lock')
  assert.ok(
    sfc.includes('<fieldset class="panel-form-fieldset" :disabled="isSettingsMutationLocked">'),
    'must lock form controls during conflicting in-flight writes while keeping tabs switchable',
  )
  assert.equal(sfc.includes('const wasClean'), false, 'must not rely on stale pre-request wasClean flag')
  assert.ok(sfc.includes('shouldApplyPutResponseToForm('), 'must guard PUT response overwrite')
  assert.ok(sfc.includes('patchPersistedRulesetInBaseline('), 'must patch baseline surgically on ruleset ops')
  assert.equal(sfc.includes('onDeleteRuleset(rs, idx)'), false, 'must not delete ruleset using stale loop idx')

  // Save-scope hint must accurately clarify save + auto-save on sync without claiming all ruleset actions are instant
  assert.equal(sfc.includes('规则集操作即时生效'), false, 'must not claim all ruleset operations take effect immediately')
  assert.ok(sfc.includes('同步规则集会自动先保存'), 'must clarify that ruleset sync auto-saves pending edits')

  // CSS scoping: .tab-btn:focus-visible must be scoped to .settings-tabs, and 2-col card top alignment fixed
  assert.equal(/^\.tab-btn:focus-visible\b/m.test(css), false, 'must not modify global .tab-btn:focus-visible')
  assert.ok(css.includes('.settings-tabs .tab-btn:focus-visible'), 'must scope focus-visible to .settings-tabs')
  assert.ok(
    css.includes('.settings-tab-panel .grid-2 > .card + .card'),
    'must reset second card top margin inside settings .grid-2',
  )
})
