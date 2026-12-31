import assert from 'node:assert/strict'
import test from 'node:test'
import {
  OVERVIEW_TABS,
  anomalyStatusLabel,
  banSourceLabel,
  banStatusLabel,
  buildBanListQueryURL,
  canSubmitManualBan,
  computeLiveRemainingSeconds,
  createEmptyManualBanForm,
  createExpirySyncController,
  createOverviewTabState,
  createPrefilledBanFormFromAnomaly,
  durationLabel,
  enforcerBadgeInfo,
  formatManualBanSaveFeedback,
  formatRemainingDuration,
  formatWindowRange,
  getBanRowDisplayState,
  getGuardHeadlineState,
  isBanLocallyExpired,
  isManualBanFormDirty,
  resolveOverviewTab,
  selectOverviewTab,
  validateManualBanForm,
} from '../src/utils/ipGuard.ts'
import type { IPGuardAnomaly, IPGuardBan, IPGuardBanMutationResponse, IPGuardOverviewResponse } from '../src/types.ts'

test('prefilled ban form from anomaly is editable, tracks dirty state, and prevents duplicate clean re-submit', () => {
  const anomaly: IPGuardAnomaly = {
    ip: '198.51.100.42',
    status: 'suspicious',
    first_seen_at: '2026-12-31T10:00:00Z',
    last_seen_at: '2026-12-31T10:04:00Z',
    hit_count: 25,
    distinct_port_count: 14,
    suspicious: true,
    top_ports: [],
    ban_count: 0,
  }
  const initial = createPrefilledBanFormFromAnomaly(anomaly)
  const current = { ...initial }

  assert.equal(current.ip, '198.51.100.42')
  assert.equal(current.duration, '1h')
  assert.ok(current.reason.includes('25'))
  assert.ok(current.reason.includes('14'))
  assert.equal(isManualBanFormDirty(current, initial), false)

  // Before saving: submit allowed when not in-flight; in-flight blocks duplicate triggers
  assert.equal(canSubmitManualBan(false, false, false), true)
  assert.equal(canSubmitManualBan(true, false, false), false)

  // After clean save without further edits: duplicate submit is blocked
  assert.equal(canSubmitManualBan(false, true, false), false)
  // Once user edits form after save: submit re-enables and dirty guard activates
  current.reason = '确认恶意端口扫描'
  assert.equal(isManualBanFormDirty(current, initial), true)
  assert.equal(canSubmitManualBan(false, true, true), true)

  assert.equal(isManualBanFormDirty({ ...initial, ip: '198.51.100.99' }, initial), true)
  assert.equal(isManualBanFormDirty({ ...initial, duration: '7d' }, initial), true)
})

test('manual ban form validation enforces single IP, supported duration, and non-empty reason', () => {
  assert.ok(validateManualBanForm(createEmptyManualBanForm()))
  assert.ok(validateManualBanForm({ ip: '198.51.100.0/24', duration: '1h', reason: 'cidr' }))
  assert.ok(validateManualBanForm({ ip: '198.51.100.5', duration: '1h', reason: '   ' }))
  assert.equal(validateManualBanForm({ ip: '198.51.100.5', duration: 'permanent', reason: '持续扫描关闭端口' }), null)
  assert.equal(validateManualBanForm({ ip: '2001:db8::5', duration: '24h', reason: '恶意扫描' }), null)
})

test('remaining duration, labels, and window range formatting', () => {
  assert.equal(durationLabel('1h'), '1 小时')
  assert.equal(durationLabel('24h'), '24 小时')
  assert.equal(durationLabel('7d'), '7 天')
  assert.equal(durationLabel('permanent'), '永久')
  assert.equal(banSourceLabel('auto'), '自动')
  assert.equal(banSourceLabel('manual'), '手动')
  assert.equal(banStatusLabel('active'), '生效中')
  assert.equal(banStatusLabel('unbanned'), '已解封')
  assert.equal(banStatusLabel('expired'), '已到期')
  assert.equal(anomalyStatusLabel('suspicious'), '可疑')

  assert.equal(formatRemainingDuration(null), '永久')
  assert.equal(formatRemainingDuration(90), '剩余 1 分 30 秒')
  assert.equal(formatRemainingDuration(3660), '剩余 1 小时 1 分')
  assert.equal(formatRemainingDuration(90000), '剩余 1 天 1 小时')

  const activeTempBan: IPGuardBan = {
    id: 1,
    ip: '198.51.100.5',
    source: 'auto',
    status: 'active',
    duration_key: '1h',
    reason: 'auto',
    created_by: 'system',
    created_at: '2026-12-31T10:00:00Z',
    expires_at: '2026-12-31T11:00:00Z',
    kernel_enforced: true,
  }
  assert.equal(computeLiveRemainingSeconds(activeTempBan, Date.parse('2026-12-31T10:30:00Z')), 1800)
  assert.equal(computeLiveRemainingSeconds({ ...activeTempBan, expires_at: null }, Date.parse('2026-12-31T10:30:00Z')), null)
  assert.ok(formatWindowRange('2026-12-31T10:00:00Z', '2026-12-31T10:05:00Z').includes('–'))
})

test('headline status and post-save feedback honestly reflect read failures, rule mismatches, residual tables, and listening-port failures', () => {
  const baseOverview: IPGuardOverviewResponse = {
    summary: { today_suspicious_count: 0, active_ban_count: 0, today_auto_ban_count: 0, anomaly_count: 0, history_ban_count: 0 },
    config: {
      auto_ban_enabled: false,
      auto_ban_effective: false,
      window_seconds: 300,
      min_distinct_ports: 10,
      consecutive_windows: 2,
      auto_ban_duration_seconds: 3600,
      anomaly_retention_days: 7,
    },
    status: {
      log_source: { configured: true, available: true, path: '/var/log/portal-ip-guard/ufw.log', total_parsed: 0, total_ignored: 0 },
      listening_ports_available: true,
      enforcer: {
        available: true,
        backend: 'nftables',
        table_name: 'inet portal_ip_guard',
        target_ports: [8443],
        protected_ports: [22, 443, 8080],
        config_conflict: false,
        kernel_table_present: false,
        kernel_active_count: 0,
        db_active_count: 0,
        in_sync: true,
        kernel_verify_state: 'verified',
      },
      excluded_ports: [22, 443, 8080, 8443],
    },
    anomalies: [],
    bans: [],
    has_more_history: false,
    has_more_anomalies: false,
    server_time: '2026-12-31T10:00:00Z',
  }

  assert.equal(getGuardHeadlineState(baseOverview).label, '就绪（自动封禁已关）')
  assert.equal(enforcerBadgeInfo(baseOverview.status.enforcer).label, '已核验同步')

  // ReadState failure right after Sync MUST produce warning feedback, NOT misleading "已同步"
  const unverifiedRes: IPGuardBanMutationResponse = {
    ban: {
      id: 9,
      ip: '198.51.100.9',
      source: 'manual',
      status: 'active',
      duration_key: '1h',
      reason: 'test',
      created_by: 'admin',
      created_at: '2026-12-31T10:00:00Z',
      expires_at: '2026-12-31T11:00:00Z',
      kernel_enforced: false,
    },
    overview: {
      ...baseOverview,
      status: {
        ...baseOverview.status,
        enforcer: {
          ...baseOverview.status.enforcer,
          in_sync: false,
          kernel_verify_state: 'unverified',
          last_read_error: 'netlink EPERM',
        },
      },
    },
  }
  const fbWarn = formatManualBanSaveFeedback(unverifiedRes)
  assert.equal(fbWarn.kind, 'warning')
  assert.ok(fbWarn.message.includes('待核验') && fbWarn.message.includes('netlink EPERM'))
  assert.equal(getGuardHeadlineState(unverifiedRes.overview).label, '内核待核验')
  assert.equal(enforcerBadgeInfo(unverifiedRes.overview.status.enforcer).label, '回读失败（待核验）')

  // Verified save produces success feedback
  const verifiedRes: IPGuardBanMutationResponse = {
    ban: { ...unverifiedRes.ban, kernel_enforced: true },
    overview: baseOverview,
  }
  const fbOk = formatManualBanSaveFeedback(verifiedRes)
  assert.equal(fbOk.kind, 'success')
  assert.ok(fbOk.message.includes('回读核验生效'))

  // Residual table + port conflict + listening ports error
  const residualOverview: IPGuardOverviewResponse = {
    ...baseOverview,
    status: {
      ...baseOverview.status,
      listening_ports_available: false,
      listening_ports_error: 'open /proc/net/tcp: permission denied',
      enforcer: {
        ...baseOverview.status.enforcer,
        available: false,
        config_conflict: true,
        conflict_ports: [443],
        residual_table: true,
        kernel_table_present: true,
        kernel_active_count: 2,
        in_sync: false,
        kernel_verify_state: 'residual',
        error: '目标业务端口与受保护入口冲突：443；检测到内核仍残留专表 inet portal_ip_guard',
      },
    },
  }
  const headRes = getGuardHeadlineState(residualOverview)
  assert.equal(headRes.label, '端口冲突不可用')
  assert.ok(headRes.issues.some((i) => i.includes('监听端口探测不可用')))
  assert.ok(headRes.issues.some((i) => i.includes('残留专表')))
  assert.equal(enforcerBadgeInfo(residualOverview.status.enforcer).label, '残留专表（需手动清理）')
})

test('server-side ban list query URL includes status, q, limit, and offset cleanly', () => {
  assert.equal(
    buildBanListQueryURL({ status: 'all', q: ' 198.51.100.145 ', limit: 100, offset: 0 }),
    '/api/admin/ip-guard/bans?status=all&limit=100&offset=0&q=198.51.100.145',
  )
  assert.equal(
    buildBanListQueryURL({ status: 'history', q: '2001:db8::42', limit: 100, offset: 100 }),
    '/api/admin/ip-guard/bans?status=history&limit=100&offset=100&q=2001%3Adb8%3A%3A42',
  )
  assert.equal(
    buildBanListQueryURL({ status: 'active', q: '   ', limit: 50, offset: 0 }),
    '/api/admin/ip-guard/bans?status=active&limit=50&offset=0',
  )
})

test('simulated clock expiry stops claiming active/enforced, coalesces refresh, and backs off on failure', () => {
  const ban1: IPGuardBan = {
    id: 101,
    ip: '198.51.100.10',
    source: 'manual',
    status: 'active',
    duration_key: '1h',
    reason: '持续探测关闭端口 #101',
    created_by: 'admin',
    created_at: '2026-12-31T10:00:00Z',
    expires_at: '2026-12-31T11:00:00Z',
    kernel_enforced: true,
  }
  const ban2: IPGuardBan = {
    ...ban1,
    id: 102,
    ip: '198.51.100.11',
    reason: '持续探测关闭端口 #102',
  }

  // 1s before expiry: still active & kernel verified
  const beforeMs = Date.parse('2026-12-31T10:59:59Z')
  assert.equal(isBanLocallyExpired(ban1, beforeMs), false)
  const beforeRow = getBanRowDisplayState(ban1, beforeMs, 'verified', false)
  assert.equal(beforeRow.locallyExpired, false)
  assert.equal(beforeRow.statusLabel, '生效中')
  assert.equal(beforeRow.kernelBadgeLabel, '内核已核验生效')
  assert.equal(beforeRow.remainingText, '剩余 1 秒')

  // At exact expiry: MUST immediately stop claiming active or kernel_enforced
  const atExpMs = Date.parse('2026-12-31T11:00:00Z')
  assert.equal(isBanLocallyExpired(ban1, atExpMs), true)
  const expRowSyncing = getBanRowDisplayState(ban1, atExpMs, 'verified', false)
  assert.equal(expRowSyncing.locallyExpired, true)
  assert.ok(!expRowSyncing.statusLabel.includes('生效中'))
  assert.ok(!expRowSyncing.kernelBadgeLabel.includes('已核验生效'))
  assert.ok(expRowSyncing.kernelBadgeLabel.includes('待核验'))

  // Coalesced expiry controller: 2 simultaneously expired bans trigger ONLY ONE fetch
  const ctrl = createExpirySyncController({ retryCooldownMs: 60_000, maxAutoRetries: 1 })
  assert.equal(ctrl.evaluate([ban1, ban2], beforeMs).shouldFetch, false)

  const d1 = ctrl.evaluate([ban1, ban2], atExpMs)
  assert.equal(d1.shouldFetch, true)
  assert.equal(d1.signature, '101,102')

  // While in-flight, subsequent 1s ticks do NOT trigger extra fetches
  ctrl.markStarted(d1.signature, atExpMs)
  assert.equal(ctrl.evaluate([ban1, ban2], atExpMs + 1000).shouldFetch, false)
  assert.equal(ctrl.evaluate([ban1, ban2], atExpMs + 2000).shouldFetch, false)

  // If refresh fails: UI shows "待核验" and DOES NOT spam retries on every second!
  ctrl.markFailed(atExpMs + 2000)
  assert.equal(ctrl.isFailed(), true)
  const expRowFailed = getBanRowDisplayState(ban1, atExpMs + 3000, 'verified', ctrl.isFailed())
  assert.ok(expRowFailed.statusLabel.includes('待核验'))
  assert.ok(expRowFailed.kernelBadgeLabel.includes('待核验'))
  assert.ok(!expRowFailed.kernelBadgeLabel.includes('已核验生效'))
  for (let s = 3; s <= 59; s++) {
    assert.equal(ctrl.evaluate([ban1, ban2], atExpMs + s * 1000).shouldFetch, false)
  }

  // After full 60s cooldown, at most 1 bounded retry is permitted, then stops retrying
  const dRetry = ctrl.evaluate([ban1, ban2], atExpMs + 62_000)
  assert.equal(dRetry.shouldFetch, true)
  ctrl.markStarted(dRetry.signature, atExpMs + 62_000)
  ctrl.markFailed(atExpMs + 63_000)
  assert.equal(ctrl.evaluate([ban1, ban2], atExpMs + 180_000).shouldFetch, false)

  // Once server expires both bans (manual or later refresh succeeds), expired history retains original reason
  const expiredBan1: IPGuardBan = { ...ban1, status: 'expired', kernel_enforced: false, ended_at: ban1.expires_at }
  const expiredBan2: IPGuardBan = { ...ban2, status: 'expired', kernel_enforced: false, ended_at: ban2.expires_at }
  ctrl.markSucceeded([expiredBan1, expiredBan2], atExpMs + 181_000)
  assert.equal(ctrl.isFailed(), false)
  const histRow = getBanRowDisplayState(expiredBan1, atExpMs + 181_000, 'verified', false)
  assert.equal(histRow.statusLabel, '已到期')
  assert.equal(histRow.showKernelBadge, false)
  assert.equal(expiredBan1.reason, '持续探测关闭端口 #101')
})

test('admin overview tabs merge traffic into overview, keep 3 functional groups, map legacy ?tab=traffic, and lazy-visit IP Guard', () => {
  assert.deepEqual(
    OVERVIEW_TABS.map((t) => t.key),
    ['overview', 'ip-guard', 'probe'],
  )
  assert.deepEqual(
    OVERVIEW_TABS.map((t) => t.label),
    ['概览', 'IP 防护', '节点探测'],
  )
  assert.ok(!OVERVIEW_TABS.some((t) => t.label.includes('全部')))

  assert.equal(resolveOverviewTab(undefined), 'overview')
  assert.equal(resolveOverviewTab(''), 'overview')
  assert.equal(resolveOverviewTab('unknown'), 'overview')
  assert.equal(resolveOverviewTab('traffic'), 'overview')
  assert.equal(resolveOverviewTab(['traffic', 'probe']), 'overview')
  assert.equal(resolveOverviewTab('ip-guard'), 'ip-guard')
  assert.equal(resolveOverviewTab('probe'), 'probe')

  // Default state marks 'overview' visited (includes traffic monitor) while ip-guard stays unmounted until first click
  let st = createOverviewTabState()
  assert.equal(st.active, 'overview')
  assert.deepEqual(st.visited, { overview: true, 'ip-guard': false, probe: false })

  // Legacy ?tab=traffic opens merged overview directly
  const fromTraffic = createOverviewTabState('traffic')
  assert.equal(fromTraffic.active, 'overview')
  assert.deepEqual(fromTraffic.visited, { overview: true, 'ip-guard': false, probe: false })

  // Direct ?tab=ip-guard keeps overview unmounted until visited
  const fromIPGuard = createOverviewTabState('ip-guard')
  assert.equal(fromIPGuard.active, 'ip-guard')
  assert.deepEqual(fromIPGuard.visited, { overview: false, 'ip-guard': true, probe: false })

  // Switching to ip-guard mounts it lazily while preserving overview visited state
  st = selectOverviewTab(st, 'ip-guard')
  assert.equal(st.active, 'ip-guard')
  assert.deepEqual(st.visited, { overview: true, 'ip-guard': true, probe: false })

  // Switching to probe and back to overview keeps previously visited panels alive
  st = selectOverviewTab(st, 'probe')
  assert.equal(st.active, 'probe')
  st = selectOverviewTab(st, 'overview')
  assert.equal(st.active, 'overview')
  assert.equal(st.visited['ip-guard'], true)
  assert.equal(st.visited.probe, true)
})
