import type {
  CFPoolConfig,
  CFPoolUpdatePayload,
  NodeCatalogItem,
  NodeCatalogMode,
  NodeCatalogResponse,
  NodeCatalogUpdatePayload,
  PlanInboundBinding,
  XUIInboundSummary,
} from '../types'

export type InboundsTabKey = 'inbounds' | 'pool'

export interface InboundsTabDef {
  key: InboundsTabKey
  label: string
}

export const DEFAULT_INBOUNDS_TAB: InboundsTabKey = 'inbounds'

export const INBOUNDS_TABS: readonly InboundsTabDef[] = [
  { key: 'inbounds', label: '入站列表' },
  { key: 'pool', label: 'CF 地址池' },
] as const

const VALID_INBOUNDS_TABS = new Set<string>(INBOUNDS_TABS.map((t) => t.key))

export function isInboundsTabKey(val: unknown): val is InboundsTabKey {
  return typeof val === 'string' && VALID_INBOUNDS_TABS.has(val)
}

export function parseInboundsTab(queryValue: unknown): InboundsTabKey {
  const raw = Array.isArray(queryValue) ? queryValue[0] : queryValue
  if (isInboundsTabKey(raw)) return raw
  return DEFAULT_INBOUNDS_TAB
}

export function getNextInboundsTabKeyForKeyboard(
  currentIndex: number,
  key: string,
): InboundsTabKey | null {
  const total = INBOUNDS_TABS.length
  if (total === 0) return null
  if (key === 'ArrowRight') return INBOUNDS_TABS[(currentIndex + 1) % total].key
  if (key === 'ArrowLeft') return INBOUNDS_TABS[(currentIndex - 1 + total) % total].key
  if (key === 'Home') return INBOUNDS_TABS[0].key
  if (key === 'End') return INBOUNDS_TABS[total - 1].key
  return null
}

export function isRealityInbound(ib: Pick<XUIInboundSummary, 'security'> | null | undefined): boolean {
  return (ib?.security || '').toLowerCase() === 'reality'
}

export function supportsCFMode(
  ib: Pick<XUIInboundSummary, 'network' | 'security'> | null | undefined,
): boolean {
  if (!ib) return true
  const sec = (ib.security || 'none').toLowerCase()
  const net = (ib.network || 'tcp').toLowerCase()
  if (sec === 'reality') return false
  return net === 'ws' || net === 'grpc' || net === 'xhttp'
}

export function nodeModeLabel(mode: NodeCatalogMode): string {
  switch (mode) {
    case 'direct':
      return '直连'
    case 'cf_domain':
      return 'CF 业务域名'
    case 'cf_pool':
      return 'CF 地址池'
    case 'unconfigured':
    default:
      return '未配置'
  }
}

export function nodeModeBadgeClass(mode: NodeCatalogMode): string {
  switch (mode) {
    case 'direct':
      return 'badge-success'
    case 'cf_domain':
      return 'badge-info'
    case 'cf_pool':
      return 'badge-purple'
    case 'unconfigured':
    default:
      return 'badge-muted'
  }
}

export function createEmptyPoolConfig(): CFPoolConfig {
  return {
    addresses: [],
    source_url: '',
    auto_refresh: false,
    interval_hours: 6,
    last_success_at: undefined,
    last_error: undefined,
    ref_count: 0,
    manual_addresses: [],
    source_addresses: [],
    plan_ref_count: 0,
    projection_pending: false,
    projection_error: undefined,
  }
}

export function normalizeCFPoolConfig(p: Partial<CFPoolConfig> | null | undefined): CFPoolConfig {
  const cleanList = (arr: unknown): string[] =>
    Array.isArray(arr) ? arr.map((a) => String(a).trim()).filter(Boolean) : []
  return {
    revision: p?.revision,
    default_cf_domain: p?.default_cf_domain || '',
    entries: p?.entries,
    addresses: cleanList(p?.addresses),
    source_url: p?.source_url || '',
    auto_refresh: Boolean(p?.auto_refresh),
    interval_hours:
      typeof p?.interval_hours === 'number' && Number.isFinite(p.interval_hours) && p.interval_hours >= 1
        ? Math.round(p.interval_hours)
        : 6,
    last_success_at: p?.last_success_at || undefined,
    last_error: p?.last_error || undefined,
    ref_count: typeof p?.ref_count === 'number' && Number.isFinite(p.ref_count) ? p.ref_count : 0,
    manual_addresses: cleanList(p?.manual_addresses),
    source_addresses: cleanList(p?.source_addresses),
    referenced_plans: p?.referenced_plans,
    plan_ref_count:
      typeof p?.plan_ref_count === 'number' && Number.isFinite(p.plan_ref_count) ? p.plan_ref_count : 0,
    projection_pending: Boolean(p?.projection_pending),
    projection_error: p?.projection_error ? String(p.projection_error).trim() : undefined,
  }
}

export function normalizeNodeCatalogResponse(raw: Partial<NodeCatalogResponse> | null | undefined): NodeCatalogResponse {
  const nodes: NodeCatalogItem[] = Array.isArray(raw?.nodes)
    ? raw!.nodes.map((n) => ({
        origin: n.origin,
        routes: Array.isArray(n.routes) ? n.routes : undefined,
        client_support: n.client_support,
        inbound_id: Number(n.inbound_id) || 0,
        name: n.name || '',
        mode: (n.mode || 'unconfigured') as NodeCatalogMode,
        distribution: n.distribution || 'unsupported',
        distribution_reason: n.distribution ? n.distribution_reason : '当前目录未提供分发能力，请刷新或升级 Portal。',
        inherit_cf_domain: n.inherit_cf_domain,
        effective_cf_domain: n.effective_cf_domain,
        host: n.host || '',
        port: Number(n.port) || 0,
        enabled: Boolean(n.enabled),
        ready: Boolean(n.ready),
        reason: n.reason || '',
        node_count: Number(n.node_count) || 0,
        bindings: Array.isArray(n.bindings) ? n.bindings : [],
        protocol: n.protocol || undefined,
        network: n.network || undefined,
        security: n.security || undefined,
        overrides: n.overrides && typeof n.overrides === 'object' ? { ...n.overrides } : undefined,
        ref_count: typeof n.ref_count === 'number' && Number.isFinite(n.ref_count) ? n.ref_count : undefined,
      }))
    : []

  return { nodes, pool: normalizeCFPoolConfig(raw?.pool) }
}

export type CFPoolAddressOrigin = 'manual' | 'source'

export function classifyCFPoolAddressOrigin(
  address: string,
  manualAddresses: string[] | undefined,
  sourceAddresses: string[] | undefined,
): CFPoolAddressOrigin {
  const key = address.trim().toLowerCase()
  if (!key) return 'manual'
  if (Array.isArray(manualAddresses) && manualAddresses.some((a) => a.trim().toLowerCase() === key)) {
    return 'manual'
  }
  if (Array.isArray(sourceAddresses) && sourceAddresses.some((a) => a.trim().toLowerCase() === key)) {
    return 'source'
  }
  return 'manual'
}

export function shouldShowPoolActionErrorBanner(actionError: string, lastError: string): boolean {
  const action = (actionError || '').trim()
  if (!action) return false
  const last = (lastError || '').trim()
  if (!last) return true
  if (action === last) return false
  if (action.includes(last) || last.includes(action)) return false
  return true
}

const IPV4_RE =
  /^(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.){3}(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)$/
const HOSTNAME_RE =
  /^(?=.{1,253}$)(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/

export function isValidIPv6(val: string): boolean {
  const s = val.trim()
  if (!s || s.includes('://') || /\s/.test(s)) return false
  // Strip optional brackets [::1] only if caller didn't; reject bracketed host:port
  if (s.startsWith('[') || s.endsWith(']')) return false
  const colonCount = (s.match(/:/g) || []).length
  if (colonCount < 2 || colonCount > 7) return false
  if (s.includes(':::')) return false
  if ((s.match(/::/g) || []).length > 1) return false
  const parts = s.split(':')
  for (const part of parts) {
    if (part === '') continue
    if (!/^[0-9a-fA-F]{1,4}$/.test(part)) return false
  }
  return true
}

export function classifyAddressKind(raw: string): 'IPv4' | 'IPv6' | '域名' | 'invalid' {
  const s = raw.trim()
  if (!s) return 'invalid'
  if (/\s/.test(s) || s.includes('://') || s.includes('/')) return 'invalid'
  if (IPV4_RE.test(s)) return 'IPv4'
  if (isValidIPv6(s)) return 'IPv6'
  if (s.includes(':')) return 'invalid' // rejects host:port like 198.51.100.1:443 or example.com:443
  if (HOSTNAME_RE.test(s) && s.includes('.')) return '域名'
  return 'invalid'
}

export function validateEndpointHost(raw: string): string {
  const s = raw.trim()
  if (!s) return '请填写对外地址或业务域名'
  if (/\s/.test(s)) return '地址不能包含空格'
  if (/^https?:\/\//i.test(s) || s.includes('://')) return '请仅填写域名或 IP，不要包含 http:// 或 https:// 前缀'
  if (s.includes('/')) return '请仅填写主机名或 IP，不要包含路径'
  if (classifyAddressKind(s) === 'invalid') {
    if (s.includes(':') && !isValidIPv6(s)) {
      return '请不要在地址中附带端口（端口请在「对外端口」单独填写）'
    }
    return '请输入合法的域名、IPv4 或 IPv6 地址'
  }
  return ''
}

export interface ParsedCFAddressBatch {
  valid: string[]
  duplicates: string[]
  invalid: Array<{ raw: string; reason: string }>
}

export function parseCFAddresses(rawText: string): ParsedCFAddressBatch {
  const valid: string[] = []
  const duplicates: string[] = []
  const invalid: Array<{ raw: string; reason: string }> = []
  const seen = new Set<string>()

  const lines = rawText.split(/\r?\n/)
  for (const rawLine of lines) {
    const trimmedLine = rawLine.trim()
    if (!trimmedLine || trimmedLine.startsWith('#')) continue
    // Allow comma / Chinese comma / semicolon / whitespace separated tokens on a line
    const tokens = trimmedLine.split(/[,，;\s]+/).map((t) => t.trim()).filter(Boolean)
    for (const token of tokens) {
      if (token.startsWith('#')) break
      const err = validateEndpointHost(token)
      if (err) {
        invalid.push({ raw: token, reason: err })
        continue
      }
      const key = token.toLowerCase()
      if (seen.has(key)) {
        duplicates.push(token)
        continue
      }
      seen.add(key)
      valid.push(token)
    }
  }

  return { valid, duplicates, invalid }
}

export function mergeCFAddresses(
  existing: string[],
  incoming: string[],
): { next: string[]; addedCount: number; duplicateCount: number } {
  const seen = new Set<string>()
  const next: string[] = []
  for (const addr of existing) {
    const clean = addr.trim()
    if (!clean) continue
    const key = clean.toLowerCase()
    if (!seen.has(key)) {
      seen.add(key)
      next.push(clean)
    }
  }
  let addedCount = 0
  let duplicateCount = 0
  for (const addr of incoming) {
    const clean = addr.trim()
    if (!clean) continue
    const key = clean.toLowerCase()
    if (seen.has(key)) {
      duplicateCount++
    } else {
      seen.add(key)
      next.push(clean)
      addedCount++
    }
  }
  return { next, addedCount, duplicateCount }
}

export function deduplicateCFAddresses(addresses: string[]): { next: string[]; removedCount: number } {
  const seen = new Set<string>()
  const next: string[] = []
  let removedCount = 0
  for (const addr of addresses) {
    const clean = addr.trim()
    if (!clean) {
      removedCount++
      continue
    }
    const key = clean.toLowerCase()
    if (seen.has(key)) {
      removedCount++
    } else {
      seen.add(key)
      next.push(clean)
    }
  }
  return { next, removedCount }
}

export function validateSourceURL(raw: string): string {
  const s = raw.trim()
  if (!s) return ''
  try {
    const parsed = new URL(s)
    if (parsed.protocol !== 'https:') {
      return '可信来源 URL 仅支持 https:// 协议'
    }
    if (!parsed.hostname) {
      return '可信来源 URL 缺少有效主机名'
    }
    if (parsed.username || parsed.password) {
      return '可信来源 URL 不能包含用户名或密码'
    }
    return ''
  } catch {
    return '请输入合法的可信来源 HTTPS URL（例如 https://example.com/cf-ips.txt）'
  }
}

export function validateCFPoolDraft(
  draft: CFPoolUpdatePayload,
  refCount: number,
): { valid: boolean; error: string } {
  const deduped = deduplicateCFAddresses(draft.addresses)
  for (const addr of deduped.next) {
    const err = validateEndpointHost(addr)
    if (err) {
      return { valid: false, error: `地址「${addr}」格式无效：${err}` }
    }
  }
  if (refCount > 0 && deduped.next.length === 0) {
    return {
      valid: false,
      error: `当前仍有 ${refCount} 条入站引用此 CF 地址池，不能保存为空地址池。请至少保留 1 个地址，或先在入站列表切换为「CF 业务域名」。`,
    }
  }
  const urlErr = validateSourceURL(draft.source_url)
  if (urlErr) {
    return { valid: false, error: urlErr }
  }
  if (draft.auto_refresh && !draft.source_url.trim()) {
    return { valid: false, error: '启用自动拉取时必须填写可信来源 URL' }
  }
  if (
    !Number.isFinite(Number(draft.interval_hours)) ||
    !Number.isInteger(Number(draft.interval_hours)) ||
    Number(draft.interval_hours) < 1 ||
    Number(draft.interval_hours) > 168
  ) {
    return { valid: false, error: '自动拉取间隔必须为 1 至 168 之间的整数小时' }
  }
  return { valid: true, error: '' }
}

export function isCFMode(mode: NodeCatalogMode) {
  return mode === 'cf_domain' || mode === 'cf_pool'
}

export function distributionFor(inbound: XUIInboundSummary, node?: NodeCatalogItem | null) {
  if (node?.distribution) {
    return { kind: node.distribution, reason: node.distribution_reason || '' }
  }
  const protocol = (inbound.protocol || '').toLowerCase().replace(/^ss$/, 'shadowsocks')
  const transport = (inbound.network || 'tcp').toLowerCase()
  const aliases: Record<string, string> = { raw: 'tcp', websocket: 'ws', splithttp: 'xhttp' }
  const network = aliases[transport] || transport
  const security = (inbound.security || 'none').toLowerCase()
  const combination = [protocol || '未知协议', network, security].join(' / ').toUpperCase()
  if (!['vless', 'vmess', 'trojan', 'shadowsocks'].includes(protocol) ||
      !['tcp', 'ws', 'grpc', 'xhttp'].includes(network) ||
      !['none', 'tls', 'reality'].includes(security) ||
      (protocol === 'shadowsocks' && (network !== 'tcp' || security !== 'none')) ||
      (security === 'reality' && (protocol !== 'vless' || network === 'ws'))) {
    return { kind: 'unsupported', reason: `Portal 暂不支持分发 ${combination}，可继续管理此入站。` }
  }
  if (network === 'tcp' || security === 'reality' || protocol === 'shadowsocks') {
    return { kind: 'direct', reason: `${combination} 仅支持直连。` }
  }
  return { kind: 'cf', reason: '' }
}

export interface NodeConfigDraft {
  inherit_cf_domain: boolean
  name: string
  mode: NodeCatalogMode
  host: string
  port: number
  sni: string
  ws_host: string
  ws_path: string
  grpc_service_name: string
  grpc_user_agent: string
  flow: string
  tls_override: '' | 'tls' | 'none'
}

export function buildNodeConfigDraft(
  inbound: XUIInboundSummary,
  catalogItem: NodeCatalogItem | null | undefined,
): NodeConfigDraft {
  const ov = catalogItem?.overrides
  const network = (inbound.network || 'tcp').toLowerCase()
  const security = (inbound.security || 'none').toLowerCase()
  const initialMode: NodeCatalogMode = catalogItem?.mode || 'unconfigured'

  const defaultPort =
    catalogItem && catalogItem.port > 0
      ? catalogItem.port
      : initialMode === 'cf_domain' || initialMode === 'cf_pool'
        ? 443
        : inbound.port || 443

  return {
    name: catalogItem?.name || inbound.remark || `入站 #${inbound.id}`,
    mode: initialMode,
    inherit_cf_domain: !isCFMode(initialMode) || (catalogItem?.inherit_cf_domain ?? !catalogItem?.host),
    host: catalogItem?.host || '',
    port: defaultPort,
    sni: ov?.sni || '',
    ws_host:
      network === 'ws' || network === 'xhttp' ? ov?.ws_host || '' : '',
    ws_path:
      network === 'ws' || network === 'xhttp' ? ov?.ws_path || '' : '',
    grpc_service_name: network === 'grpc' ? ov?.grpc_service_name || '' : '',
    grpc_user_agent: network === 'grpc' ? ov?.grpc_user_agent || '' : '',
    flow: security === 'reality' || network === 'tcp' ? ov?.flow || '' : '',
    // Never default or force tls_override='tls' for REALITY inbounds
    tls_override: security === 'reality' ? '' : (ov?.tls_override || ''),
  }
}

/**
 * Normalizes mode change inside node config form so fields never leak across direct/CF
 * and REALITY never gets overwritten with tls_override='tls'.
 */
export function applyNodeModeTransition(
  draft: NodeConfigDraft,
  nextMode: NodeCatalogMode,
  inbound: XUIInboundSummary,
): void {
  const security = (inbound.security || 'none').toLowerCase()
  draft.mode = nextMode
  if (nextMode === 'unconfigured') {
    return
  }
  if (nextMode === 'direct') {
    if (!draft.port || draft.port === 443) {
      draft.port = inbound.port || 443
    }
    if (security === 'reality') {
      draft.tls_override = ''
    }
  } else if (nextMode === 'cf_domain' || nextMode === 'cf_pool') {
    if (!draft.port || draft.port === inbound.port) {
      draft.port = 443
    }
    // CF reverse-proxied inbounds with security='none' default to TLS on 443; never touch REALITY
    if (security === 'none' && draft.tls_override === '') {
      draft.tls_override = 'tls'
    }
    if (security === 'reality') {
      draft.tls_override = ''
    }
  }
}

export type EndpointDrafts = Partial<Record<'cf' | 'direct', NodeConfigDraft>>

export function switchNodeDraftMode(draft: NodeConfigDraft, mode: NodeCatalogMode, inbound: XUIInboundSummary, saved: EndpointDrafts) {
  if (draft.mode === mode) return
  if (draft.mode !== 'unconfigured') saved[isCFMode(draft.mode) ? 'cf' : 'direct'] = { ...draft }
  if (mode === 'unconfigured') {
    draft.mode = mode
    return
  }
  const name = draft.name
  const previous = saved[isCFMode(mode) ? 'cf' : 'direct']
  const next = previous ? { ...previous, mode } : buildNodeConfigDraft(inbound, null)
  if (!previous) applyNodeModeTransition(next, mode, inbound)
  Object.assign(draft, next, { name })
}

export function getMissingNodeHints(
  draft: NodeConfigDraft,
  inbound: XUIInboundSummary,
  poolAddressCount: number,
  defaultDomain = '',
): string[] {
  const hints: string[] = []
  if (draft.mode === 'unconfigured') return hints
  const network = (inbound.network || 'tcp').toLowerCase()
  const security = (inbound.security || 'none').toLowerCase()

  if (isCFMode(draft.mode) && draft.inherit_cf_domain) {
    if (!defaultDomain) hints.push('请先在 CF 地址池设置全局业务域名，或展开高级设置指定域名')
  } else if (!draft.host.trim()) {
    hints.push(
      draft.mode === 'direct'
        ? '需要填写对外直连地址（VPS 公网 IP 或直连域名）'
        : '需要填写 CF 业务域名（用于 SNI 与回源 Host）',
    )
  }
  if (draft.mode === 'cf_pool' && poolAddressCount === 0) {
    hints.push('当前 CF 地址池为空，需先在「CF 地址池」添加地址后该入站才会在套餐中可选')
  }
  if (network === 'grpc' && !inbound.grpc_service_name && !draft.grpc_service_name.trim()) {
    hints.push('3x-ui 入站未设置 gRPC ServiceName，建议在「高级覆盖」补填或回入站编辑补齐')
  }
  if (network === 'ws' && !inbound.ws_path && !draft.ws_path.trim()) {
    hints.push('3x-ui 入站未设置 WebSocket Path，建议在「高级覆盖」补填')
  }
  if (network === 'xhttp' && !inbound.xhttp_path && !draft.ws_path.trim()) {
    hints.push('3x-ui 入站未设置 XHTTP Path，建议在「高级覆盖」补填')
  }
  if (security === 'reality' && draft.tls_override === 'tls') {
    hints.push('REALITY 入站不可开启「强制 TLS 覆盖」，否则会剥离 REALITY 参数')
  }
  return hints
}

export function validateAndBuildNodeCatalogPayload(
  draft: NodeConfigDraft,
  inbound: XUIInboundSummary,
  defaultDomain = '',
  node?: NodeCatalogItem | null,
): { valid: boolean; error: string; payload?: NodeCatalogUpdatePayload } {
  const name = draft.name.trim()
  if (!name) {
    return { valid: false, error: '请填写节点显示名称' }
  }

  const network = (inbound.network || 'tcp').toLowerCase()
  const security = (inbound.security || 'none').toLowerCase()

  const capability = distributionFor(inbound, node)
  if (draft.mode !== 'unconfigured' && (capability.kind === 'unsupported' ||
      (isCFMode(draft.mode) && capability.kind !== 'cf'))) {
    return { valid: false, error: capability.reason || '当前入站不支持此分发模式' }
  }

  if (draft.mode === 'unconfigured') {
    return {
      valid: true,
      error: '',
      payload: {
        name,
        mode: 'unconfigured',
        host: '',
        port: 0,
      },
    }
  }

  const inherit = isCFMode(draft.mode) && draft.inherit_cf_domain
  const effectiveHost = inherit ? defaultDomain : draft.host
  if (isCFMode(draft.mode) && classifyAddressKind(effectiveHost) !== '域名') {
    return { valid: false, error: inherit ? '请先设置有效的全局业务域名，或在高级设置中指定域名' : '请填写有效的 CF 业务域名' }
  }
  const hostErr = validateEndpointHost(effectiveHost)
  if (hostErr) {
    return { valid: false, error: hostErr }
  }

  const port = Number(draft.port)
  if (!Number.isFinite(port) || !Number.isInteger(port) || port < 1 || port > 65535) {
    return { valid: false, error: '对外端口必须为 1 至 65535 之间的整数' }
  }

  if (security === 'reality' && draft.tls_override !== '') {
    return {
      valid: false,
      error: 'REALITY 入站必须保持 TLS 覆盖为「跟随入站」，避免误覆盖 REALITY 安全参数',
    }
  }

  const endpointTLS = draft.tls_override || (isCFMode(draft.mode) ? 'tls' : security)
  if (network === 'tcp' && inbound.protocol === 'vless' && draft.flow.trim().includes('vision') && endpointTLS === 'none') {
    return { valid: false, error: 'Vision 需要 TLS 或 REALITY，请核对传输安全与 Flow。' }
  }
  if (inbound.protocol === 'trojan' && endpointTLS !== 'tls') {
    return { valid: false, error: 'Trojan 订阅需要对外 TLS。明文源站请在高级设置选择强制开启 TLS，并配置对外 TLS 反代。' }
  }
  if (network === 'grpc' && !(draft.grpc_service_name.trim() || inbound.grpc_service_name?.trim())) {
    return { valid: false, error: 'gRPC 需要有效的 ServiceName' }
  }
  if (isCFMode(draft.mode)) {
    const ports = endpointTLS === 'tls' ? [443, 2053, 2083, 2087, 2096, 8443] : [80, 8080, 8880, 2052, 2082, 2086, 2095]
    if (!ports.includes(port) || (network === 'grpc' && (port !== 443 || endpointTLS !== 'tls'))) {
      return { valid: false, error: 'CF 端口须与对外 TLS 设置匹配，gRPC 需要 TLS 和 443 端口' }
    }
  }

  // Only include overrides relevant to this inbound's protocol/network/security.
  const overrides: Partial<PlanInboundBinding> = {}
  if (draft.sni.trim()) overrides.sni = draft.sni.trim()
  if (network === 'ws' || network === 'xhttp') {
    if (draft.ws_host.trim()) overrides.ws_host = draft.ws_host.trim()
    if (draft.ws_path.trim()) overrides.ws_path = draft.ws_path.trim()
  }
  if (network === 'grpc') {
    if (draft.grpc_service_name.trim()) overrides.grpc_service_name = draft.grpc_service_name.trim()
    if (draft.grpc_user_agent.trim()) overrides.grpc_user_agent = draft.grpc_user_agent.trim()
  }
  if (inbound.protocol === 'vless' && network === 'tcp' && draft.flow.trim()) {
    overrides.flow = draft.flow.trim()
  }
  if (security !== 'reality' && draft.tls_override) {
    overrides.tls_override = draft.tls_override
  }

  const payload: NodeCatalogUpdatePayload = {
    name,
    mode: draft.mode,
    host: inherit ? '' : draft.host.trim(),
    ...(isCFMode(draft.mode) ? { inherit_cf_domain: inherit } : {}),
    port,
  }
  if (Object.keys(overrides).length > 0) {
    payload.overrides = overrides
  }

  return { valid: true, error: '', payload }
}

/**
 * Computes expected node count for a given node config preview.
 */
export function previewNodeCountForMode(mode: NodeCatalogMode, poolAddressCount: number): number {
  if (mode === 'unconfigured') return 0
  if (mode === 'cf_pool') return Math.max(0, poolAddressCount)
  return 1
}

export interface CFPoolGuardState {
  hasDraftChanges: boolean
  hasUnappliedSingleInput: boolean
  hasUnappliedBatchInput: boolean
  savedSourceUrl: string
  draftSourceUrl: string
}

export interface CFPoolActionGuardResult {
  allowed: boolean
  reason: string
  hint: 'apply_or_clear_input' | 'save_or_discard_draft' | 'both' | 'missing_source_url' | 'none'
}

export function evaluateCFPoolRefreshGuard(state: CFPoolGuardState): CFPoolActionGuardResult {
  const hasUnapplied = state.hasUnappliedSingleInput || state.hasUnappliedBatchInput
  if (state.hasDraftChanges && hasUnapplied) {
    return {
      allowed: false,
      reason:
        '当前有未保存的地址池修改，且输入框中有未添加的单条或批量地址；手动刷新不会自动保存草稿。请先处理未应用输入，并点击「保存地址池」或「放弃未保存修改」后再刷新来源。',
      hint: 'both',
    }
  }
  if (hasUnapplied) {
    return {
      allowed: false,
      reason:
        '输入框中有尚未添加或导入的地址；请先点击「添加」/「导入」并保存，或清空输入框后再手动刷新来源。',
      hint: 'apply_or_clear_input',
    }
  }
  if (state.hasDraftChanges) {
    return {
      allowed: false,
      reason:
        '当前地址池存在未保存修改（含地址增删或来源设置变更）；手动刷新不会隐式保存草稿。请先点击「保存地址池」，或点击「放弃未保存修改」后再刷新来源。',
      hint: 'save_or_discard_draft',
    }
  }
  if (!state.savedSourceUrl.trim()) {
    return {
      allowed: false,
      reason: '请先填写并保存可信来源 URL 再执行手动刷新',
      hint: 'missing_source_url',
    }
  }
  return { allowed: true, reason: '', hint: 'none' }
}

export function evaluateCFPoolSaveGuard(
  state: Pick<CFPoolGuardState, 'hasUnappliedSingleInput' | 'hasUnappliedBatchInput'>,
): CFPoolActionGuardResult {
  if (state.hasUnappliedSingleInput || state.hasUnappliedBatchInput) {
    return {
      allowed: false,
      reason:
        '输入框中仍有未添加的单条或批量地址，为避免遗漏草稿或误报全部已保存，请先点击「添加」/「导入」加入列表，或清空输入框后再点击「保存地址池」。',
      hint: 'apply_or_clear_input',
    }
  }
  return { allowed: true, reason: '', hint: 'none' }
}
