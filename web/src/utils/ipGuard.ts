import type {
  IPGuardAnomaly,
  IPGuardBan,
  IPGuardDurationKey,
  IPGuardOverviewResponse,
} from '../types'

export interface ManualBanFormState {
  ip: string
  duration: IPGuardDurationKey
  reason: string
}

export const IP_GUARD_DURATION_OPTIONS: Array<{ value: IPGuardDurationKey; label: string }> = [
  { value: '1h', label: '1 小时' },
  { value: '24h', label: '24 小时' },
  { value: '7d', label: '7 天' },
  { value: 'permanent', label: '永久' },
]

export function createEmptyManualBanForm(): ManualBanFormState {
  return {
    ip: '',
    duration: '1h',
    reason: '',
  }
}

export function createPrefilledBanFormFromAnomaly(row: IPGuardAnomaly): ManualBanFormState {
  return {
    ip: row.ip,
    duration: '1h',
    reason: `异常关闭端口探测（累计命中 ${row.hit_count} 次，涉及 ${row.distinct_port_count} 个关闭端口）`,
  }
}

export function createPrefilledBanFormFromIP(ip: string): ManualBanFormState {
  return {
    ip,
    duration: '1h',
    reason: '',
  }
}

export function isManualBanFormDirty(current: ManualBanFormState, initial: ManualBanFormState): boolean {
  return (
    current.ip !== initial.ip ||
    current.duration !== initial.duration ||
    current.reason !== initial.reason
  )
}

export function validateManualBanForm(form: ManualBanFormState): string | null {
  const ip = form.ip.trim()
  if (!ip) {
    return '请填写要封禁的单个 IP 地址'
  }
  if (ip.includes('/') || /\s/.test(ip)) {
    return '仅支持单个 IP 地址，不支持网段或空白字符'
  }
  if (!['1h', '24h', '7d', 'permanent'].includes(form.duration)) {
    return '请选择有效的封禁时长'
  }
  if (!form.reason.trim()) {
    return '请填写非空的封禁理由'
  }
  if (Array.from(form.reason.trim()).length > 500) {
    return '封禁理由不能超过 500 个字符'
  }
  return null
}

export function durationLabel(key: IPGuardDurationKey | string): string {
  switch (key) {
    case '1h':
      return '1 小时'
    case '24h':
      return '24 小时'
    case '7d':
      return '7 天'
    case 'permanent':
      return '永久'
    default:
      return key || '-'
  }
}

export function banSourceLabel(source: string): string {
  return source === 'auto' ? '自动' : '手动'
}

export function banStatusLabel(status: string): string {
  switch (status) {
    case 'active':
      return '生效中'
    case 'unbanned':
      return '已解封'
    case 'expired':
      return '已到期'
    case 'superseded':
      return '已被替代'
    default:
      return status || '-'
  }
}

export function anomalyStatusLabel(status: string): string {
  switch (status) {
    case 'banned':
      return '已封禁'
    case 'suspicious':
      return '可疑'
    default:
      return '观察中'
  }
}

export function formatRemainingDuration(remainingSec: number | null | undefined): string {
  if (remainingSec === null || remainingSec === undefined) {
    return '永久'
  }
  const sec = Math.max(0, Math.floor(remainingSec))
  if (sec <= 0) {
    return '即将到期'
  }
  const days = Math.floor(sec / 86400)
  const hours = Math.floor((sec % 86400) / 3600)
  const mins = Math.floor((sec % 3600) / 60)
  const remSec = sec % 60
  if (days > 0) {
    return `剩余 ${days} 天 ${hours} 小时`
  }
  if (hours > 0) {
    return `剩余 ${hours} 小时 ${mins} 分`
  }
  if (mins > 0) {
    return `剩余 ${mins} 分 ${remSec} 秒`
  }
  return `剩余 ${remSec} 秒`
}

export function computeLiveRemainingSeconds(ban: IPGuardBan, nowMs: number): number | null {
  if (ban.status !== 'active') return null
  if (!ban.expires_at) return null
  const expMs = Date.parse(ban.expires_at)
  if (!Number.isFinite(expMs)) {
    return ban.remaining_seconds ?? null
  }
  return Math.max(0, Math.floor((expMs - nowMs) / 1000))
}

export function formatWindowRange(startIso?: string | null, endIso?: string | null): string {
  if (!startIso || !endIso) return ''
  const s = new Date(startIso)
  const e = new Date(endIso)
  if (Number.isNaN(s.getTime()) || Number.isNaN(e.getTime())) return ''
  const fmtDate = (d: Date) =>
    `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
  const fmtHM = (d: Date) =>
    `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
  return `${fmtDate(s)} ${fmtHM(s)}–${fmtHM(e)}`
}

export function getGuardHeadlineState(overview: IPGuardOverviewResponse | null): {
  label: string
  badgeClass: string
  issues: string[]
} {
  if (!overview) {
    return { label: '加载中', badgeClass: 'badge-muted', issues: [] }
  }
  const { log_source: logSrc, enforcer } = overview.status
  const issues: string[] = []
  if (!logSrc.available && logSrc.error) {
    issues.push(`日志源不可用：${logSrc.error}`)
  }
  if (!enforcer.available && enforcer.error) {
    issues.push(`防火墙执行不可用：${enforcer.error}`)
  }
  if (enforcer.available && !enforcer.in_sync) {
    issues.push(
      enforcer.last_sync_error
        ? `内核同步异常：${enforcer.last_sync_error}`
        : `内核专表状态与数据库不一致（内核 ${enforcer.kernel_active_count} / 数据库 ${enforcer.db_active_count}），请点击刷新核对`,
    )
  }

  if (enforcer.config_conflict) {
    return { label: '端口冲突不可用', badgeClass: 'badge-danger', issues }
  }
  if (!enforcer.available && !logSrc.available) {
    return { label: '不可用', badgeClass: 'badge-danger', issues }
  }
  if (!enforcer.available || !logSrc.available || !enforcer.in_sync) {
    return { label: '部分降级', badgeClass: 'badge-warning', issues }
  }
  if (overview.config.auto_ban_effective) {
    return { label: '自动防护运行中', badgeClass: 'badge-success', issues }
  }
  return { label: '就绪（自动封禁已关）', badgeClass: 'badge-info', issues }
}
