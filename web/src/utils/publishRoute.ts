import type {
  ClientSupport, NodeCatalogItem, PlanInboundBinding, PublishEndpoint, PublishRoute, XUIInboundSummary,
} from '../types'
import type { NodeConfigDraft } from './nodeCatalog'

export function isLoopback(address: string) {
  const host = (address || '').trim().toLowerCase().replace(/^\[|\]$/g, '')
  return host === 'localhost' || host === '::1' || host === '0:0:0:0:0:0:0:1' || /^127(?:\.\d{1,3}){3}$/.test(host)
}

export function originFromInbound(ib: XUIInboundSummary): PublishEndpoint {
  // Older summaries may return the listen address as a derived SNI.
  // Only the explicit stream setting identifies the origin's configured name.
  let explicitSNI = ''
  try {
    const stream = JSON.parse(ib.raw_stream_settings || '{}')
    explicitSNI = ib.security === 'reality' ? stream.realitySettings?.serverNames?.[0] : stream.tlsSettings?.serverName
  } catch { /* Old panels can omit structured settings. */ }
  return {
    host: ib.listen, port: ib.port, security: ib.security || 'none', sni: explicitSNI || '',
    transport_host: ib.network === 'xhttp' ? ib.xhttp_host : ib.ws_host,
    path: ib.network === 'xhttp' ? ib.xhttp_path || '/' : ib.network === 'ws' ? ib.ws_path || '/' : '',
    service_name: ib.grpc_service_name, xhttp_mode: ib.xhttp_mode,
  }
}

export function bindingEndpoint(b: Partial<PlanInboundBinding>, origin?: PublishEndpoint): PublishEndpoint {
  return {
    host: b.public_host || '跟随默认主机', port: b.public_port || origin?.port,
    security: b.tls_override || origin?.security, sni: b.sni || origin?.sni,
    transport_host: b.grpc_authority || b.ws_host || origin?.transport_host,
    path: b.ws_path || origin?.path, service_name: b.grpc_service_name || origin?.service_name,
    flow: b.flow || origin?.flow, xhttp_mode: origin?.xhttp_mode,
  }
}

function dnsName(host?: string) {
  if (!host || /[\s/@?#]/.test(host)) return ''
  try {
    const name = new URL('https://' + host).hostname
    return name.startsWith('[') || /^\d+(?:\.\d+){3}$/.test(name) ? '' : name
  } catch { return '' }
}

export function draftEndpoint(d: NodeConfigDraft, origin: PublishEndpoint, domain: string, addresses: string[], network: string): PublishEndpoint | undefined {
  if (d.mode === 'unconfigured') return
  const cf = d.mode !== 'direct'
  const host = cf && d.inherit_cf_domain ? domain : d.host.trim()
  const security = d.tls_override || (cf ? 'tls' : origin.security)
  const transportHost = network === 'grpc' ? (cf ? host : origin.transport_host) : d.ws_host || (cf ? host : origin.transport_host)
  return {
    host: d.mode === 'cf_pool' ? addresses[0] || '地址池为空' : host || '待填写', port: d.port,
    security, sni: security !== 'none' ? d.sni || (cf ? host : origin.sni || dnsName(transportHost) || dnsName(host)) : '',
    transport_host: transportHost,
    path: d.ws_path || origin.path, service_name: d.grpc_service_name || origin.service_name,
    flow: d.flow || origin.flow, xhttp_mode: origin.xhttp_mode,
  }
}

function addressText(ep: PublishEndpoint, origin = false) {
  const host = ep.host || (origin ? '默认监听' : '跟随默认主机')
  return (host.includes(':') && !host.startsWith('[') ? '[' + host + ']' : host) + (ep.port ? ':' + ep.port : '')
}

export function endpointText(ep: PublishEndpoint | undefined, network: string, origin = false): string {
  if (!ep) return origin ? '未取得监听参数' : '未配置'
  const parts = [addressText(ep, origin), ep.security === 'none' ? '明文' : ep.security?.toUpperCase() || '安全参数待确认']
  if (ep.security && ep.security !== 'none') parts.push('SNI ' + (ep.sni || (origin ? '未指定' : '随客户端')))
  if (['ws', 'xhttp', 'grpc'].includes(network)) {
    parts.push((network === 'grpc' ? 'Authority ' : 'Host ') + (ep.transport_host || (origin ? '未指定' : '客户端默认')))
    parts.push(network === 'grpc' ? '服务 ' + (ep.service_name || '未指定') : '路径 ' + (ep.path || '待确认'))
  }
  if (network === 'xhttp' && ep.xhttp_mode) parts.push('模式 ' + ep.xhttp_mode)
  if (ep.flow) parts.push('Flow ' + ep.flow)
  return parts.join(' · ')
}

export function mappingConditions(origin: PublishEndpoint | undefined, external: PublishEndpoint | undefined, network: string): string[] {
  if (!origin || !external) return []
  const hints = []
  if (isLoopback(origin.host || '')) {
    hints.push('源站仅监听本机 ' + addressText(origin, true) + '。请确认从 ' + addressText(external) + ' 到该监听的外部转发，当前尚未验证。')
  } else if (external.port !== origin.port) {
    hints.push('核对前置将外部连接转发至源站监听 ' + addressText(origin, true) + '。')
  }
  if (['ws', 'xhttp', 'grpc'].includes(network)) {
    const routing = network === 'grpc' ? '服务名' : '路径'
    hints.push('若经反代，请核对外部 Host 和' + routing + '能匹配到本入站。两侧不同需配置对应重写。')
  }
  if (origin.security !== external.security) hints.push('核对前置的 TLS 终结与回源加密方式。')
  return hints
}

const targets = { generic_uri: '通用 URI', xray_uri: 'Xray URI', mihomo_yaml: 'Mihomo YAML', mihomo_uri: 'Mihomo URI' } as const
export function noCompatibleTarget(support?: ClientSupport) {
  return !!support && (Object.keys(targets) as (keyof ClientSupport)[]).every(key => support[key]?.supported === false)
}

export function supportText(support?: ClientSupport): string {
  if (!support) return '目标客户端兼容性待确认'
  return (Object.keys(targets) as (keyof ClientSupport)[]).map(key => {
    const item = support[key]
    if (!item || typeof item.supported !== 'boolean') return targets[key] + ' 待确认'
    return targets[key] + (item.supported ? ' 可导出' : ' 不兼容' + (item.reason ? '（' + item.reason + '）' : ''))
  }).join(' · ')
}

export function businessLabel(status?: string, evidence?: {source?: string; checked_at?: string}) {
  if ((status === 'verified' || status === 'failed') && evidence?.source && evidence.checked_at && Number.isFinite(Date.parse(evidence.checked_at))) {
    return (status === 'verified' ? '已验证通过' : '验证失败') + ' · ' + evidence.source + ' · ' + new Date(evidence.checked_at).toLocaleString('zh-CN')
  }
  return '待验证'
}

export function legacyRoute(node: NodeCatalogItem | undefined, binding: PlanInboundBinding, origin = node?.origin): PublishRoute {
  return {
    inbound_id: binding.inbound_id, network: node?.network || '', protocol: node?.protocol, origin,
    public: bindingEndpoint(binding, origin),
  }
}

export function catalogRoute(node?: NodeCatalogItem | null, inbound?: XUIInboundSummary): PublishRoute {
  const first = node?.routes?.[0]
  if (first) return { ...first, client_support: first.client_support ?? node?.client_support }
  const origin = node?.origin ?? (inbound && originFromInbound(inbound))
  const binding = node?.bindings?.[0]
  return {
    inbound_id: node?.inbound_id || inbound?.id || 0, network: node?.network || inbound?.network || '',
    origin, public: binding && bindingEndpoint(binding, origin), client_support: node?.client_support,
  }
}

const endpointFields = {
  host: '地址', port: '端口', transport_host: 'Host/Authority', sni: 'SNI',
  path: '路径', service_name: '服务名', security: 'TLS', flow: 'Flow', xhttp_mode: 'XHTTP 模式',
} as const

export function changedRouteFields(before: PublishRoute[], after: PublishRoute[]) {
  const changes = new Map<number, string>()
  for (const id of new Set(after.map(route => route.inbound_id))) {
    const old = before.filter(r => r.inbound_id === id)
    const next = after.filter(r => r.inbound_id === id)
    if (!old.length) {
      changes.set(id, '新增入口')
      continue
    }
    const fields = (Object.keys(endpointFields) as (keyof PublishEndpoint)[]).filter(key => {
      const values = (routes: PublishRoute[]) => JSON.stringify(routes.map(r => r.public?.[key] ?? ''))
      return values(old) !== values(next)
    })
    if (fields.length) changes.set(id, '变更：' + fields.map(key => endpointFields[key]).join('、'))
  }
  return changes
}
