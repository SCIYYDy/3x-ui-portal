import type {
  IPGuardAnomaly,
  IPGuardBan,
  IPGuardBanMutationResponse,
  IPGuardDurationKey,
  IPGuardEnforcerStatus,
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

export function canSubmitManualBan(submitting: boolean, hasSaved: boolean, isDirty: boolean): boolean {
  if (submitting) return false
  if (hasSaved && !isDirty) return false
  return true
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

export function formatManualBanSaveFeedback(res: IPGuardBanMutationResponse): {
  kind: 'success' | 'warning'
  message: string
} {
  const enf = res.overview.status.enforcer
  const verified = res.ban.kernel_enforced && enf.in_sync && enf.kernel_verify_state === 'verified' && !enf.last_read_error
  if (verified) {
    return {
      kind: 'success',
      message: `已保存封禁：${res.ban.ip}（${durationLabel(res.ban.duration_key)}），已通过内核专表回读核验生效。面板保持打开。`,
    }
  }
  const detail = enf.last_read_error
    ? `内核回读失败：${enf.last_read_error}`
    : enf.kernel_verify_state === 'mismatch'
      ? '内核专表规则或集合与目标不完全匹配'
      : '未能确认内核专表规则生效'
  return {
    kind: 'warning',
    message: `封禁记录已保存（${res.ban.ip}），但内核状态待核验（${detail}），请点击刷新或使用 nft 命令核对。面板保持打开。`,
  }
}

export function enforcerBadgeInfo(enforcer: IPGuardEnforcerStatus): { label: string; badgeClass: string } {
  if (enforcer.residual_table) {
    return { label: '残留专表（需手动清理）', badgeClass: 'badge-danger' }
  }
  if (!enforcer.available) {
    return { label: '不可用', badgeClass: 'badge-danger' }
  }
  switch (enforcer.kernel_verify_state) {
    case 'verified':
      return { label: '已核验同步', badgeClass: 'badge-success' }
    case 'unverified':
      return { label: '回读失败（待核验）', badgeClass: 'badge-warning' }
    case 'mismatch':
      return { label: '规则不匹配', badgeClass: 'badge-danger' }
    default:
      return { label: enforcer.in_sync ? '已核验同步' : '待核验', badgeClass: enforcer.in_sync ? 'badge-success' : 'badge-warning' }
  }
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
  if (!overview.status.listening_ports_available && overview.status.listening_ports_error) {
    issues.push(`监听端口探测不可用（已暂停自动封禁以防误封正常业务）：${overview.status.listening_ports_error}`)
  }
  if (!enforcer.available && enforcer.error) {
    issues.push(`防火墙执行不可用：${enforcer.error}`)
  }
  if (enforcer.available && enforcer.last_read_error) {
    issues.push(`内核专表回读失败（状态待核验，不判为已生效）：${enforcer.last_read_error}`)
  } else if (enforcer.available && enforcer.kernel_verify_state === 'mismatch') {
    issues.push(
      enforcer.last_sync_error
        ? `内核同步异常：${enforcer.last_sync_error}`
        : `内核专表规则、目标端口或 IP 集合与预期不一致（内核 ${enforcer.kernel_active_count} / 数据库 ${enforcer.db_active_count}），请点击刷新或检查 nft list table ${enforcer.table_name}`,
    )
  } else if (!enforcer.available && enforcer.db_active_count > 0 && enforcer.last_read_error && !enforcer.residual_table) {
    issues.push(
      `无法核验内核是否存在残留专表（${enforcer.last_read_error}），请在宿主机执行 sudo nft list table ${enforcer.table_name} 核对`,
    )
  }

  if (enforcer.config_conflict) {
    return { label: '端口冲突不可用', badgeClass: 'badge-danger', issues }
  }
  if (enforcer.residual_table) {
    return { label: '存在残留专表', badgeClass: 'badge-danger', issues }
  }
  if (!enforcer.available && !logSrc.available) {
    return { label: '不可用', badgeClass: 'badge-danger', issues }
  }
  if (
    !enforcer.available ||
    !logSrc.available ||
    !overview.status.listening_ports_available ||
    !enforcer.in_sync ||
    enforcer.kernel_verify_state !== 'verified'
  ) {
    return { label: enforcer.kernel_verify_state === 'unverified' ? '内核待核验' : '部分降级', badgeClass: 'badge-warning', issues }
  }
  if (overview.config.auto_ban_effective) {
    return { label: '自动防护运行中', badgeClass: 'badge-success', issues }
  }
  return { label: '就绪（自动封禁已关）', badgeClass: 'badge-info', issues }
}
