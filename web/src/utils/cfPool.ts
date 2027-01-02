import type { CFPoolConfig, CFPoolEntry } from '../types'
import { validateSourceURL } from './nodeCatalog.ts'

export type PoolAction =
  | { action: 'add'; addresses_text: string }
  | { action: 'refresh'; source_url?: string; auto_refresh?: boolean; interval_hours?: number }
  | { action: 'toggle'; address: string; enabled: boolean }
  | { action: 'delete' | 'restore'; address: string }
  | { action: 'default_domain'; default_cf_domain: string }
  | { action: 'source'; source_url?: string; auto_refresh: boolean; interval_hours?: number }

export type PoolSnapshot = CFPoolConfig & { revision: number; entries: CFPoolEntry[] }

export interface PoolDiff {
  added: string[]
  removed: string[]
  duplicates: string[]
  invalid: { line: number; reason: string }[]
}

export interface PoolPreview {
  pool: PoolSnapshot
  preview_id: string
  affected_inbounds: number
  affected_plans: number
  plans: { plan_id: number; name: string; before_nodes: number; after_nodes: number
    total_members?: number; published_affected?: boolean; published_before_nodes?: number
    member_groups?: { members: number; before_nodes: number; after_nodes: number }[]
  }[]
  diff: PoolDiff
}

export function poolActionLabel(change: PoolAction) {
  switch (change.action) {
    case 'add': return '添加手动地址'
    case 'refresh': return '从可信来源导入'
    case 'toggle': return change.enabled ? '启用地址' : '停用地址'
    case 'delete': return '删除地址'
    case 'restore': return '恢复地址'
    case 'default_domain': return '修改全局业务域名'
    case 'source': return change.source_url === undefined && !change.auto_refresh ? '停用定时刷新' : '更新来源设置'
  }
}

export function readPoolSnapshot(pool?: CFPoolConfig): PoolSnapshot {
  if (!pool || !Number.isSafeInteger(pool.revision) || !Array.isArray(pool.entries) || !Array.isArray(pool.addresses)) {
    throw new Error('服务端未返回有效的地址池快照，请刷新状态')
  }
  return pool as PoolSnapshot
}

export function isPoolDiff(value: unknown): value is PoolDiff {
  if (!value || typeof value !== 'object') return false
  const diff = value as Partial<PoolDiff>
  return [diff.added, diff.removed, diff.duplicates].every(
    list => Array.isArray(list) && list.every(item => typeof item === 'string'),
  ) && Array.isArray(diff.invalid) && diff.invalid.every(
    row => Number.isInteger(row?.line) && typeof row?.reason === 'string',
  )
}

export function checkPoolPreview(result: PoolPreview, revision: number) {
  if (!result?.preview_id || readPoolSnapshot(result.pool).revision !== revision ||
      !isPoolDiff(result.diff) || !Array.isArray(result.plans) ||
      !Number.isInteger(result.affected_inbounds) || result.affected_plans !== result.plans.length ||
      !result.plans.every(p => Number.isInteger(p.before_nodes) && Number.isInteger(p.after_nodes))) {
    throw new Error('预览结果不完整或已过期，请重新预览')
  }
}

export function enabledEntriesFirst(entries: readonly CFPoolEntry[]): CFPoolEntry[] {
  return [...entries.filter(entry => entry.enabled), ...entries.filter(entry => !entry.enabled)]
}

export function protectLastAddress(pool: PoolSnapshot, entry: CFPoolEntry) {
  return (pool.ref_count > 0 || (pool.plan_ref_count || 0) > 0) && pool.addresses.length === 1 && entry.enabled && !entry.deleted
}

// Rebase individual draft fields on fresh server data while preserving local edits.
export function rebaseField<T>(draft: T, previous: T, next: T) {
  return draft === previous ? next : draft
}

export function buildSourceChange(action: 'source' | 'refresh', draft: Pick<CFPoolConfig, 'source_url' | 'auto_refresh' | 'interval_hours'>, wasScheduled: boolean): PoolAction {
  if (action === 'source' && wasScheduled && !draft.auto_refresh) {
    return { action, auto_refresh: false }
  }
  const source_url = draft.source_url.trim()
  const urlError = validateSourceURL(source_url)
  if (urlError) throw new Error(urlError)
  if ((draft.auto_refresh || action === 'refresh') && !source_url) throw new Error('请填写可信来源 URL')
  if (!Number.isInteger(draft.interval_hours) || draft.interval_hours < 1 || draft.interval_hours > 168) {
    throw new Error('间隔须为 1 至 168 的整数小时')
  }
  return { action, ...draft, source_url }
}
