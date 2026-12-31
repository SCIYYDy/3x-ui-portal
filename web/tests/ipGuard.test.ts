import assert from 'node:assert/strict'
import test from 'node:test'
import {
  anomalyStatusLabel,
  banSourceLabel,
  banStatusLabel,
  computeLiveRemainingSeconds,
  createEmptyManualBanForm,
  createPrefilledBanFormFromAnomaly,
  durationLabel,
  formatRemainingDuration,
  formatWindowRange,
  getGuardHeadlineState,
  isManualBanFormDirty,
  validateManualBanForm,
} from '../src/utils/ipGuard.ts'
import type { IPGuardAnomaly, IPGuardBan, IPGuardOverviewResponse } from '../src/types.ts'

test('prefilled ban form from anomaly is editable and tracks dirty state cleanly', () => {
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

  // Editing reason, IP, or duration marks form dirty for close-confirm guard
  current.reason = '确认恶意端口扫描'
  assert.equal(isManualBanFormDirty(current, initial), true)

  const editedIP = { ...initial, ip: '198.51.100.99' }
  assert.equal(isManualBanFormDirty(editedIP, initial), true)

  const editedDur = { ...initial, duration: '7d' as const }
  assert.equal(isManualBanFormDirty(editedDur, initial), true)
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

  const rangeText = formatWindowRange('2026-12-31T10:00:00Z', '2026-12-31T10:05:00Z')
  assert.ok(rangeText.includes('–'))
})

test('headline status honestly reflects conflict, unavailable, degraded, and active states', () => {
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
      log_source: { configured: true, available: true, path: '/var/log/ufw.log', total_parsed: 0, total_ignored: 0 },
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
      },
      excluded_ports: [22, 443, 8080, 8443],
    },
    anomalies: [],
    bans: [],
    server_time: '2026-12-31T10:00:00Z',
  }

  assert.equal(getGuardHeadlineState(baseOverview).label, '就绪（自动封禁已关）')
  assert.equal(getGuardHeadlineState(baseOverview).issues.length, 0)

  const conflictOverview: IPGuardOverviewResponse = {
    ...baseOverview,
    status: {
      ...baseOverview.status,
      enforcer: {
        ...baseOverview.status.enforcer,
        available: false,
        config_conflict: true,
        conflict_ports: [443],
        error: '目标业务端口与受保护入口冲突：443',
      },
    },
  }
  const conflictHead = getGuardHeadlineState(conflictOverview)
  assert.equal(conflictHead.label, '端口冲突不可用')
  assert.equal(conflictHead.badgeClass, 'badge-danger')
  assert.ok(conflictHead.issues.some((m) => m.includes('443')))
})
