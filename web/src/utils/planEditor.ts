import type {
  CFPoolConfig,
  NodeCatalogItem,
  NodeCatalogMode,
  Plan,
  PlanInboundBinding,
  PlanPreviewResponse,
  PublishRoute,
  PlanSyncSummary,
  PlanSyncUserFailure,
} from '../types'
import { legacyRoute, noCompatibleTarget } from './publishRoute.ts'
import { serializeBaseline } from './panelCloseGuard.ts'

export type PlanBindingMode = 'nodes' | 'legacy'

export function detectPlanBindingMode(plan: Plan | null | undefined): PlanBindingMode {
  if (!plan) return 'nodes'
  if (Array.isArray(plan.node_ids) && plan.node_ids.length > 0) {
    return 'nodes'
  }
  if (Array.isArray(plan.inbound_bindings) && plan.inbound_bindings.length > 0) {
    return 'legacy'
  }
  return 'nodes'
}

export function isPlanLegacyUnmigrated(plan: Plan): boolean {
  return detectPlanBindingMode(plan) === 'legacy'
}

export function isNodeSelectable(node: NodeCatalogItem): boolean {
  return Boolean(!noCompatibleTarget(node.client_support) && node.ready && node.enabled && node.distribution !== 'unsupported' && node.mode !== 'unconfigured')
}

export function getNodeUnavailableReason(node: NodeCatalogItem): string {
  if (node.distribution === 'unsupported') return node.distribution_reason || '此入站组合暂不支持分发'
  if (node.reason && node.reason.trim()) return node.reason.trim()
  if (!node.enabled) return '入站已停用'
  if (node.mode === 'unconfigured') return '尚未在入站管理中配置对外接入'
  if (node.mode === 'cf_pool' && node.node_count === 0) return '引用的 CF 地址池为空'
  if (noCompatibleTarget(node.client_support)) return '此映射在已支持的目标客户端中无兼容格式'
  if (!node.ready) return '节点配置尚未就绪'
  return ''
}

export function deduplicateNodeIds(ids: number[]): number[] {
  const seen = new Set<number>()
  const out: number[] = []
  for (const raw of ids) {
    const id = Number(raw)
    if (!Number.isSafeInteger(id) || id < 1 || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

export function toggleNodeIdSelection(
  selectedIds: number[],
  node: NodeCatalogItem,
): number[] {
  const cur = deduplicateNodeIds(selectedIds)
  const exists = cur.includes(node.inbound_id)
  if (exists) {
    return cur.filter((id) => id !== node.inbound_id)
  }
  if (!isNodeSelectable(node)) {
    return cur
  }
  return [...cur, node.inbound_id]
}

export type PlanPresetKey = 'direct' | 'cf' | 'mixed'

export function computePresetNodeIds(
  preset: PlanPresetKey,
  catalogNodes: NodeCatalogItem[],
): number[] {
  const readyNodes = catalogNodes.filter(isNodeSelectable)
  if (preset === 'direct') {
    return readyNodes.filter((n) => n.mode === 'direct').map((n) => n.inbound_id)
  }
  if (preset === 'cf') {
    return readyNodes
      .filter((n) => n.mode === 'cf_domain' || n.mode === 'cf_pool')
      .map((n) => n.inbound_id)
  }
  return readyNodes.map((n) => n.inbound_id)
}

export function matchesPresetSelection(
  selectedIds: number[],
  preset: PlanPresetKey,
  catalogNodes: NodeCatalogItem[],
): boolean {
  const target = computePresetNodeIds(preset, catalogNodes)
  if (target.length === 0) return false
  const cur = deduplicateNodeIds(selectedIds)
  if (cur.length !== target.length) return false
  const targetSet = new Set(target)
  return cur.every((id) => targetSet.has(id))
}

export interface SubscriptionPreviewEntry {
  route?: PublishRoute
  inbound_id: number
  label: string
  endpoint: string
  mode: NodeCatalogMode
}

export interface PlanNodePreviewSummary {
  totalNodes: number
  cfNodes: number
  directNodes: number
  selectedInbounds: number
  composition: 'empty' | 'direct_only' | 'cf_only' | 'mixed'
  entries: SubscriptionPreviewEntry[]
  unavailableSelected: Array<{ inbound_id: number; name: string; reason: string }>
}

export function computePlanNodePreview(
  selectedNodeIds: number[],
  catalogNodes: NodeCatalogItem[],
  pool?: CFPoolConfig | null,
): PlanNodePreviewSummary {
  const uniqueIds = deduplicateNodeIds(selectedNodeIds)
  const byId = new Map<number, NodeCatalogItem>()
  for (const n of catalogNodes) {
    byId.set(n.inbound_id, n)
  }

  let totalNodes = 0
  let cfNodes = 0
  let directNodes = 0
  const entries: SubscriptionPreviewEntry[] = []
  const unavailableSelected: Array<{ inbound_id: number; name: string; reason: string }> = []
  const poolAddresses = pool?.addresses || []

  for (const id of uniqueIds) {
    const node = byId.get(id)
    if (!node) {
      unavailableSelected.push({
        inbound_id: id,
        name: `入站 #${id}`,
        reason: '入站不存在或尚未同步到节点目录',
      })
      continue
    }

    if (!isNodeSelectable(node)) {
      unavailableSelected.push({
        inbound_id: node.inbound_id,
        name: node.name || `入站 #${node.inbound_id}`,
        reason: getNodeUnavailableReason(node),
      })
      continue
    }

    const derivedEntries: SubscriptionPreviewEntry[] = []
    if (Array.isArray(node.bindings) && node.bindings.length > 0) {
      for (const [index, b] of node.bindings.entries()) {
        const host = (b.public_host || node.effective_cf_domain || node.host || '').trim() || '未配置主机'
        const port = b.public_port > 0 ? b.public_port : node.port
        derivedEntries.push({
          inbound_id: node.inbound_id,
          route: node.routes?.[index] || legacyRoute(node, b),
          label: (b.remark || node.name || `入站 #${node.inbound_id}`).trim(),
          endpoint: port > 0 ? `${host}:${port}` : host,
          mode: node.mode,
        })
      }
    } else if (node.mode === 'cf_pool') {
      poolAddresses.forEach((addr, idx) => {
        const seq = String(idx + 1).padStart(2, '0')
        const port = node.port || 443
        derivedEntries.push({
          inbound_id: node.inbound_id,
          route: node.routes?.[idx],
          label: `${node.name || `入站 #${node.inbound_id}`} ${seq}`,
          endpoint: `${addr}:${port}`,
          mode: node.mode,
        })
      })
    } else if (node.mode === 'cf_domain' || node.mode === 'direct') {
      const host = (node.effective_cf_domain || node.host).trim() || '未配置主机'
      const port = node.port || (node.mode === 'cf_domain' ? 443 : 0)
      derivedEntries.push({
        inbound_id: node.inbound_id,
        label: node.name || `入站 #${node.inbound_id}`,
        endpoint: port > 0 ? `${host}:${port}` : host,
        route: node.routes?.[0],
        mode: node.mode,
      })
    }

    const count =
      node.node_count > 0 && derivedEntries.length === 0 ? node.node_count : derivedEntries.length
    totalNodes += count
    if (node.mode === 'direct') {
      directNodes += count
    } else if (node.mode === 'cf_domain' || node.mode === 'cf_pool') {
      cfNodes += count
    }
    entries.push(...derivedEntries)
  }

  let composition: PlanNodePreviewSummary['composition'] = 'empty'
  if (directNodes > 0 && cfNodes > 0) composition = 'mixed'
  else if (directNodes > 0) composition = 'direct_only'
  else if (cfNodes > 0) composition = 'cf_only'

  return {
    totalNodes,
    cfNodes,
    directNodes,
    selectedInbounds: uniqueIds.length,
    composition,
    entries,
    unavailableSelected,
  }
}

export function extractMigratableNodeIdsFromLegacy(
  legacyBindings: PlanInboundBinding[],
  catalogNodes: NodeCatalogItem[],
): { matchedIds: number[]; unmatchedIds: number[] } {
  const byId = new Map<number, NodeCatalogItem>()
  for (const n of catalogNodes) byId.set(n.inbound_id, n)

  const uniqueLegacyIds = deduplicateNodeIds(legacyBindings.map((b) => b.inbound_id))
  const matchedIds: number[] = []
  const unmatchedIds: number[] = []

  for (const id of uniqueLegacyIds) {
    const node = byId.get(id)
    if (node && isNodeSelectable(node)) {
      matchedIds.push(id)
    } else {
      unmatchedIds.push(id)
    }
  }

  return { matchedIds, unmatchedIds }
}

export interface PlanDraftFields {
  name: string
  description: string
  traffic_limit_gb: number
  traffic_rate: number
  valid_days: number
  device_limit: number
  reset_cycle: 'monthly' | 'every_30d' | 'none'
  binding_mode: PlanBindingMode
  node_ids: number[]
  legacy_bindings: PlanInboundBinding[]
}

export interface PlanSubmitPayload {
  name: string
  description: string
  traffic_limit_gb: number
  traffic_rate: number
  valid_days: number
  device_limit: number
  reset_cycle: 'monthly' | 'every_30d' | 'none'
  node_ids?: number[]
  inbound_bindings?: PlanInboundBinding[]
}

export function confirmedPlanUpdate(payload: PlanSubmitPayload, converting: boolean, preview: PlanPreviewResponse | null) {
  if (!converting) return payload
  const ticket = preview?.conversion_preview_id
  if (!ticket?.trim()) throw new Error('缺少转换预览标识，请重新预览')
  return { ...payload, conversion_preview_id: ticket }
}

export function parseTrafficRate(raw: string): { valid: boolean; value: number; error: string } {
  const s = (raw ?? '').trim()
  if (!s) {
    return { valid: false, value: NaN, error: '请输入流量倍率（1.0 至 20.0）' }
  }
  if (!/^-?\d+(\.\d+)?$/.test(s)) {
    return { valid: false, value: NaN, error: '流量倍率必须为有效数字（1.0 至 20.0，最多 1 位小数）' }
  }
  const num = Number(s)
  if (!Number.isFinite(num) || num < 1 || num > 20) {
    return { valid: false, value: NaN, error: '流量倍率必须在 1.0 至 20.0 之间' }
  }
  const dotIdx = s.indexOf('.')
  if (dotIdx !== -1 && s.length - dotIdx - 1 > 1) {
    return { valid: false, value: NaN, error: '流量倍率最多保留 1 位小数' }
  }
  return { valid: true, value: Number(num.toFixed(1)), error: '' }
}

export function buildPlanSubmitPayload(
  draft: PlanDraftFields,
  overrideName?: string,
): PlanSubmitPayload {
  const base: PlanSubmitPayload = {
    name: (overrideName ?? draft.name).trim(),
    description: draft.description,
    traffic_limit_gb: Number(draft.traffic_limit_gb),
    traffic_rate: Number(draft.traffic_rate),
    valid_days: Number(draft.valid_days),
    device_limit: Number(draft.device_limit),
    reset_cycle: draft.reset_cycle,
  }

  if (draft.binding_mode === 'legacy') {
    base.inbound_bindings = draft.legacy_bindings.map((b) => ({ ...b }))
  } else {
    base.node_ids = deduplicateNodeIds(draft.node_ids)
  }

  return base
}

export function validatePlanSave(
  draft: PlanDraftFields,
  trafficRateInput: string,
  catalogNodes: NodeCatalogItem[],
  overrideName?: string,
): { valid: boolean; error: string; rateValue?: number } {
  const name = (overrideName ?? draft.name).trim()
  if (!name) {
    return { valid: false, error: '请输入套餐名称' }
  }
  const rateCheck = parseTrafficRate(trafficRateInput)
  if (!rateCheck.valid) {
    return { valid: false, error: rateCheck.error }
  }
  const limitGb = Number(draft.traffic_limit_gb)
  const validDays = Number(draft.valid_days)
  const devLimit = Number(draft.device_limit)
  if (!Number.isFinite(limitGb) || limitGb < 0) {
    return { valid: false, error: '流量上限不能小于 0' }
  }
  if (!Number.isFinite(validDays) || validDays < 0 || !Number.isInteger(validDays)) {
    return { valid: false, error: '有效天数必须为非负整数' }
  }
  if (!Number.isFinite(devLimit) || devLimit < 0 || !Number.isInteger(devLimit)) {
    return { valid: false, error: '最大设备数必须为非负整数' }
  }

  if (draft.binding_mode === 'nodes') {
    const ids = deduplicateNodeIds(draft.node_ids)
    if (ids.length === 0) {
      return { valid: false, error: '请至少勾选 1 个已配置的可用节点' }
    }
    const byId = new Map<number, NodeCatalogItem>()
    for (const n of catalogNodes) byId.set(n.inbound_id, n)
    const missing = ids.filter(id => !byId.has(id))
    if (missing.length) return { valid: false, error: `所选节点已不在目录中，请刷新并重新选择：${missing.join('、')}` }
    const unready = ids
      .map((id) => byId.get(id))
      .filter((n): n is NodeCatalogItem => Boolean(n && !isNodeSelectable(n)))
    if (unready.length > 0) {
      const names = unready.map((n) => `${n.name || `#${n.inbound_id}`}（${getNodeUnavailableReason(n)}）`)
      return {
        valid: false,
        error: `已勾选的节点当前不可用，请先在入站管理补齐配置或取消勾选：${names.join('、')}`,
      }
    }
  } else {
    for (const b of draft.legacy_bindings) {
      if (!Number.isFinite(Number(b.inbound_id)) || Number(b.inbound_id) < 1) {
        return { valid: false, error: '保留的历史入站 ID 必须为正整数' }
      }
    }
  }

  return { valid: true, error: '', rateValue: rateCheck.value }
}

export function validateSaveAsNewName(
  newName: string,
  originalPlanName: string,
  existingPlans: Array<Pick<Plan, 'id' | 'name'>>,
): string {
  const trimmed = newName.trim()
  if (!trimmed) return '另存为新套餐必须输入新的套餐名称'
  if (trimmed === originalPlanName.trim()) {
    return '新套餐名称不能与原套餐相同，请使用新的名称'
  }
  const lower = trimmed.toLowerCase()
  const conflict = existingPlans.find((p) => p.name.trim().toLowerCase() === lower)
  if (conflict) {
    return `套餐名称「${trimmed}」已存在，请更换其他名称`
  }
  return ''
}

export function formatInboundIdLabels(
  ids: number[] | undefined | null,
  catalogNodes: NodeCatalogItem[],
): string[] {
  if (!Array.isArray(ids) || ids.length === 0) return []
  const byId = new Map<number, NodeCatalogItem>()
  for (const n of catalogNodes) byId.set(n.inbound_id, n)
  return ids.map((id) => {
    const node = byId.get(id)
    return node?.name ? `#${id} ${node.name}` : `#${id}`
  })
}

export function buildPlanPreviewSignature(
  planId: number,
  payload: PlanSubmitPayload,
): string {
  return serializeBaseline({
    planId,
    payload,
  })
}

function isPublishRoute(item: unknown): item is PublishRoute {
  if (!item || typeof item !== 'object') return false
  const route = item as Partial<PublishRoute>
  return Number.isSafeInteger(route.inbound_id) && typeof route.network === 'string' && !!route.public
}

export function validatePlanPreviewResponse(
  raw: unknown,
  requireComparison = false,
): { valid: boolean; data: PlanPreviewResponse | null; error: string } {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return {
      valid: false,
      data: null,
      error: '影响预览返回数据为空或格式异常，无法确认同步影响',
    }
  }
  const obj = raw as Record<string, unknown>

  const affected = obj.affected_users
  if (typeof affected !== 'number' || !Number.isSafeInteger(affected) || affected < 0) {
    return {
      valid: false,
      data: null,
      error: '影响预览缺少有效的受影响成员数（affected_users）',
    }
  }

  const overQuota = obj.over_quota_users
  if (typeof overQuota !== 'number' || !Number.isSafeInteger(overQuota) || overQuota < 0) {
    return {
      valid: false,
      data: null,
      error: '影响预览缺少有效的超额成员数（over_quota_users）',
    }
  }

  if (
    !Array.isArray(obj.added_inbound_ids) ||
    !obj.added_inbound_ids.every((id) => typeof id === 'number' && Number.isSafeInteger(id) && id >= 1)
  ) {
    return {
      valid: false,
      data: null,
      error: '影响预览缺少有效的新增入站列表（added_inbound_ids）',
    }
  }

  if (
    !Array.isArray(obj.removed_inbound_ids) ||
    !obj.removed_inbound_ids.every((id) => typeof id === 'number' && Number.isSafeInteger(id) && id >= 1)
  ) {
    return {
      valid: false,
      data: null,
      error: '影响预览缺少有效的移除入站列表（removed_inbound_ids）',
    }
  }

  if (!Array.isArray(obj.warnings) || !obj.warnings.every((w) => typeof w === 'string')) {
    return {
      valid: false,
      data: null,
      error: '影响预览缺少有效的风险提示列表（warnings）',
    }
  }

  const isBindingList = (list: unknown, count: unknown): list is PlanInboundBinding[] =>
    Array.isArray(list) && list.length === count && list.every(b =>
      b && Number.isSafeInteger(b.inbound_id) && b.inbound_id > 0 && typeof b.remark === 'string' &&
      typeof b.public_host === 'string' && Number.isInteger(b.public_port),
    )
  const comparison = isBindingList(obj.before_bindings, obj.before_nodes) &&
    isBindingList(obj.after_bindings, obj.after_nodes)
    ? { before_bindings: obj.before_bindings, after_bindings: obj.after_bindings,
        before_nodes: obj.before_bindings.length, after_nodes: obj.after_bindings.length }
    : undefined
  const conversionId = obj.conversion_preview_id
  if (requireComparison && (typeof conversionId !== 'string' || !conversionId.trim())) {
    return { valid: false, data: null, error: '缺少转换预览标识，请重新预览' }
  }
  if (requireComparison && !comparison) {
    return { valid: false, data: null, error: '缺少有效的转换前后节点清单，请重新预览' }
  }

  return {
    valid: true,
    data: {
      ...comparison,
      ...(Array.isArray(obj.before_routes) ? { before_routes: obj.before_routes.filter(isPublishRoute) } : {}),
      ...(Array.isArray(obj.after_routes) ? { after_routes: obj.after_routes.filter(isPublishRoute) } : {}),
      ...(requireComparison && typeof conversionId === 'string' ? { conversion_preview_id: conversionId } : {}),
      affected_users: affected,
      over_quota_users: overQuota,
      added_inbound_ids: [...obj.added_inbound_ids],
      removed_inbound_ids: [...obj.removed_inbound_ids],
      warnings: [...obj.warnings],
    },
    error: '',
  }
}

export interface OriginalPlanSaveGateInput {
  editingId: number | null
  saveAsNewOpen: boolean
  createdWithoutId: boolean
  previewPending: boolean
  previewLoading: boolean
  previewError: string
  previewData: PlanPreviewResponse | null
  previewMatchedSignature: string
  currentSignature: string
}

export interface OriginalPlanSaveGateResult {
  allowed: boolean
  reason: string
  needsPreviewRefresh: boolean
}

export function evaluateOriginalPlanSaveGate(
  input: OriginalPlanSaveGateInput,
): OriginalPlanSaveGateResult {
  if (input.saveAsNewOpen) {
    return {
      allowed: false,
      reason: '当前处于另存为新套餐模式，已锁定原套餐，请点击「确认另存为新套餐」或先「退出另存」',
      needsPreviewRefresh: false,
    }
  }
  if (input.createdWithoutId) {
    return {
      allowed: false,
      reason: '套餐已创建但未返回可靠 ID，请点击右上角 × 关闭后从列表重新进入编辑',
      needsPreviewRefresh: false,
    }
  }
  if (!input.editingId) {
    return { allowed: true, reason: '', needsPreviewRefresh: false }
  }
  if (input.previewPending || input.previewLoading) {
    return {
      allowed: false,
      reason: '正在计算影响，请等待预览完成后再确认',
      needsPreviewRefresh: input.previewPending && !input.previewLoading,
    }
  }
  if (input.previewError) {
    return {
      allowed: false,
      reason: `保存前影响预览未成功（${input.previewError}），请重试预览后再确认，或改用「另存为新套餐」`,
      needsPreviewRefresh: false,
    }
  }
  if (
    !input.previewData ||
    !input.previewMatchedSignature ||
    !input.currentSignature ||
    input.previewMatchedSignature !== input.currentSignature
  ) {
    return {
      allowed: false,
      reason: '当前修改尚无匹配的影响预览，请等待或点击「重新计算」后再确认',
      needsPreviewRefresh: true,
    }
  }
  return { allowed: true, reason: '', needsPreviewRefresh: false }
}

export interface PlanSyncFailureView {
  status: 'partial_failure' | 'failed'
  message: string
  canDirectRetry: boolean
  isCheckpointAnomaly: boolean
  checkpointError: string
  affectedUsers: number
  syncedUsers: number
  failedUsers: number
  pendingUsers: number
  failures: PlanSyncUserFailure[]
}

export function extractPlanSyncFailureState(err: unknown, converting = false): PlanSyncFailureView | null {
  if (!err || typeof err !== 'object') return null
  const errObj = err as { status?: unknown; message?: unknown; data?: { error?: unknown; sync?: unknown; requires_conversion_preview?: boolean } }
  const rawSync = errObj.data?.sync
  if (!rawSync || typeof rawSync !== 'object' || Array.isArray(rawSync)) {
    return null
  }
  const sync = rawSync as Partial<PlanSyncSummary>
  const statusCode = typeof errObj.status === 'number' ? errObj.status : 0
  const checkpointError = typeof sync.checkpoint_error === 'string' ? sync.checkpoint_error.trim() : ''
  const needsReview = converting || errObj.data?.requires_conversion_preview === true
  const canDirectRetry = sync.retryable === true && !checkpointError && !needsReview
  const isCheckpointAnomaly = !canDirectRetry && (Boolean(checkpointError) || statusCode === 500 || (sync.retryable === false && !needsReview))
  const rawMessage =
    (typeof errObj.data?.error === 'string' && errObj.data.error.trim()) ||
    (typeof errObj.message === 'string' && errObj.message.trim()) ||
    '保存套餐并同步成员失败'

  const toNonNegInt = (v: unknown): number =>
    typeof v === 'number' && Number.isFinite(v) && v >= 0 ? Math.trunc(v) : 0

  const failures: PlanSyncUserFailure[] = Array.isArray(sync.failures)
    ? sync.failures
        .filter((f): f is PlanSyncUserFailure => Boolean(f && typeof f === 'object'))
        .map((f) => ({
          user_id: toNonNegInt((f as any).user_id),
          username: typeof (f as any).username === 'string' ? (f as any).username : '',
          error: typeof (f as any).error === 'string' ? (f as any).error : '',
        }))
    : []

  return {
    status: sync.status === 'partial_failure' ? 'partial_failure' : 'failed',
    message: rawMessage,
    canDirectRetry,
    isCheckpointAnomaly,
    checkpointError,
    affectedUsers: toNonNegInt(sync.affected_users),
    syncedUsers: toNonNegInt(sync.synced_users),
    failedUsers: toNonNegInt(sync.failed_users),
    pendingUsers: toNonNegInt(sync.pending_users),
    failures,
  }
}
