import combinations from '../../../internal/server/inbound_combinations.json' with { type: 'json' }
import type { XUIInboundSummary } from '../types'

const canonicalNetwork = (n: string) => (n === 'raw' ? 'tcp' : n === 'splithttp' ? 'xhttp' : n)

export const protocols = Object.keys(combinations)
const matrix: Record<string, Record<string, string[]>> = combinations
export const networks = (p: string) => Object.keys(matrix[p] ?? {})
export function securities(p: string, n: string, ssNetwork?: string) {
  return (matrix[p]?.[n] ?? []).filter((s) => s !== 'reality' || p !== 'shadowsocks' || ssNetwork === 'tcp')
}

export type JsonObject = Record<string, any>
export const pretty = (value: JsonObject) => JSON.stringify(value, null, 2)
export function objectFrom(raw: string): JsonObject {
  const obj = JSON.parse(raw || '{}')
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) throw Error('请输入 JSON 对象')
  return obj
}

function randomSecret(bytes: number) {
  return btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(bytes))))
}
export function ssPassword(method: string) {
  return randomSecret(method === '2022-blake3-aes-128-gcm' ? 16 : 32)
}
export function protocolSettings(p: string): JsonObject {
  switch (p) {
    case 'vless':
      return { decryption: 'none', encryption: 'none', clients: [] }
    case 'shadowsocks':
      return { method: '2022-blake3-aes-256-gcm', network: 'tcp,udp', password: ssPassword(''), clients: [] }
    case 'hysteria':
      return { version: 2, clients: [] }
    case 'masque':
      return { address: ['10.14.0.1/24', 'fd14::1/64'], clients: [] }
    case 'wireguard':
      return { mtu: 1420, subnetIp: '10.0.0.0', subnetCidr: 24, peers: [], clients: [] }
    case 'amneziawg':
      return { clients: [] } // Let the panel generate a unique keypair and version-specific server defaults.
    case 'mtproto':
      return { fakeTlsDomain: 'www.cloudflare.com', clients: [] }
    case 'tuic':
      return {
        server: {
          certificate: '',
          private_key: '',
          congestion_control: 'bbr',
          alpn: ['h3'],
          udp_relay_mode: 'native',
          zero_rtt_handshake: false,
        },
        clients: [],
      }
    case 'mixed':
    case 'http': {
      const accounts = [{ user: 'proxy', pass: randomSecret(24) }]
      return p === 'http'
        ? { accounts, allowTransparent: false }
        : { accounts, auth: 'password', udp: false, ip: '127.0.0.1' }
    }
    case 'tunnel':
      return { allowedNetwork: 'tcp,udp', followRedirect: false, portMap: {} }
    case 'tun':
      return {
        name: 'xray0',
        mtu: 1500,
        gateway: [],
        dns: [],
        autoSystemRoutingTable: [],
        autoOutboundsInterface: 'auto',
      }
    default:
      return { clients: [] }
  }
}

export function streamSettings(p: string, network: string, security: string): JsonObject {
  if (!network) return ['wireguard', 'tunnel'].includes(p) ? { security: 'none' } : {}
  let transport: JsonObject = {}
  switch (network) {
    case 'ws':
    case 'httpupgrade':
      transport = { path: '/' }
      break
    case 'xhttp':
      transport = { path: '/', mode: 'auto' }
      break
    case 'xdrive':
      transport = { service: 'local', remoteFolder: '' }
      break
    case 'kcp':
      transport = { mtu: 1350, tti: 20 }
      break
    case 'hysteria':
      transport = { version: 2 }
      break
    case 'masque':
      transport = { path: '/.well-known/masque/ip/*/*/' }
      break
  }
  const stream: JsonObject = { network, security, [network + 'Settings']: transport }
  if (network === 'kcp') stream.finalmask = { udp: [{ type: 'mkcp-legacy', settings: {} }] }
  if (security === 'tls')
    stream.tlsSettings = {
      alpn: ['hysteria', 'masque'].includes(network)
        ? ['h3']
        : ['httpupgrade', 'ws'].includes(network)
          ? ['http/1.1']
          : ['h2', 'http/1.1'],
      certificates: [{ certificateFile: '', keyFile: '' }],
    }
  if (security === 'reality')
    stream.realitySettings = {
      target: '',
      serverNames: [],
      shortIds: [
        Array.from(crypto.getRandomValues(new Uint8Array(8)), (n) => n.toString(16).padStart(2, '0')).join(
          '',
        ),
      ],
      privateKey: '',
      minClientVer: '0.0.0',
    }
  return stream
}
export const hasSniffing = (p: string) => !['amneziawg', 'mtproto', 'tuic'].includes(p)
export function protocolDraft(p: string) {
  const network = networks(p)[0] ?? ''
  const security = securities(p, network)[0] ?? 'none'
  return {
    protocol: p,
    network,
    security,
    settings: pretty(protocolSettings(p)),
    stream: pretty(streamSettings(p, network, security)),
    sniffing: hasSniffing(p) ? pretty({ enabled: false }) : '',
  }
}
export function makeDraft(source: XUIInboundSummary | null) {
  const draft = {
    ...protocolDraft('vless'),
    remark: '',
    listen: '127.0.0.1',
    port: 10000 + (crypto.getRandomValues(new Uint32Array(1))[0] % 50000),
    enable: true,
    totalGB: 0,
    expiry: 0,
    panel: '{}',
  }
  if (!source) return draft
  const stream = objectFrom(source.raw_stream_settings || '')
  const settings = objectFrom(source.raw_settings || '')
  delete settings.clients // The server reads membership immediately before editing.
  delete settings.peers
  const net = stream.method ?? stream.network ?? (networks(source.protocol).includes('tcp') ? 'tcp' : '')
  return {
    ...draft,
    protocol: source.protocol,
    network: canonicalNetwork(net),
    security: stream.security || 'none',
    remark: source.remark || '',
    listen: source.listen || '',
    port: source.port,
    enable: source.enable,
    totalGB: (source.total || 0) / 1024 ** 3,
    expiry: source.expiry_time || 0,
    settings: pretty(settings),
    stream: pretty(stream),
    sniffing: source.raw_sniffing ? pretty(objectFrom(source.raw_sniffing)) : '',
    panel: pretty(source.panel_options ?? {}),
  }
}
export type InboundDraft = ReturnType<typeof makeDraft>

export function switchNetwork(draft: InboundDraft, network: string) {
  const choices = securities(draft.protocol, network, objectFrom(draft.settings).network)
  const security = choices.includes(draft.security) ? draft.security : choices[0] || 'none'
  if (network === draft.network) return
  const stream = objectFrom(draft.stream)
  const defaults = streamSettings(draft.protocol, network, security)
  // Switch only the transport slice. Sockopt, unrelated masks and unknown
  // top-level extensions belong to the stream, not to the previous transport.
  const previous = stream.method ?? stream.network ?? draft.network
  const transportKeys = new Set(
    [...networks(draft.protocol), previous, 'raw', 'splithttp'].map((name) => name.toLowerCase() + 'settings'),
  )
  for (const key of Object.keys(stream)) {
    if (transportKeys.has(key.toLowerCase())) delete stream[key]
  }
  delete stream.method
  stream.network = network
  stream[network + 'Settings'] = defaults[network + 'Settings']
  if (previous === 'xdrive' && network !== 'xdrive') {
    delete stream.address
    delete stream.port
  }
  const udp = stream.finalmask?.udp
  if (network === 'kcp') {
    stream.finalmask ??= {}
    if (!Array.isArray(udp) || !udp.some((m) => m?.type === 'mkcp-legacy'))
      stream.finalmask.udp = [...(Array.isArray(udp) ? udp : []), ...defaults.finalmask.udp]
  } else if (Array.isArray(udp) && udp.some((m) => m?.type === 'mkcp-legacy')) {
    const remaining = udp.filter((m) => m?.type !== 'mkcp-legacy')
    if (remaining.length) stream.finalmask.udp = remaining
    else delete stream.finalmask.udp
    if (!Object.keys(stream.finalmask).length) delete stream.finalmask
  }
  stream.security = security
  for (const kind of ['tls', 'reality']) {
    if (kind !== security) delete stream[kind + 'Settings']
  }
  if (security !== 'none') stream[security + 'Settings'] ??= defaults[security + 'Settings']
  if (security === 'tls') {
    if (network === 'ws' || network === 'httpupgrade') stream.tlsSettings.alpn = ['http/1.1']
    if (
      network === 'grpc' &&
      Array.isArray(stream.tlsSettings.alpn) &&
      !stream.tlsSettings.alpn.includes('h2')
    )
      stream.tlsSettings.alpn = ['h2', ...stream.tlsSettings.alpn]
  }
  Object.assign(draft, { network, security, stream: pretty(stream) })
  clearInactiveFallbacks(draft)
}

export function clearInactiveFallbacks(draft: InboundDraft) {
  const settings = objectFrom(draft.settings)
  const allowed =
    (draft.protocol === 'trojan' || (draft.protocol === 'vless' && settings.decryption === 'none')) &&
    draft.network === 'tcp' &&
    ['tls', 'reality'].includes(draft.security)
  if (!allowed && settings.fallbacks !== undefined) {
    delete settings.fallbacks
    draft.settings = pretty(settings)
  }
}

export function setXhttpMode(settings: JsonObject, mode: string) {
  settings.mode = mode
  if (mode === 'stream-up' || mode === 'stream-one') {
    for (const key of ['scMaxEachPostBytes', 'scMinPostsIntervalMs', 'scMaxBufferedPosts'])
      delete settings[key]
  }
  if (mode === 'stream-one' || mode === 'packet-up') delete settings.scStreamUpServerSecs
}

export function switchSecurity(draft: InboundDraft, security: string) {
  const stream = objectFrom(draft.stream)
  delete stream.tlsSettings
  delete stream.realitySettings
  stream.security = security
  if (security !== 'none')
    stream[security + 'Settings'] = streamSettings(draft.protocol, draft.network, security)[
      security + 'Settings'
    ]
  Object.assign(draft, { security, stream: pretty(stream) })
  clearInactiveFallbacks(draft)
}

export function minimumInboundPort(draft: InboundDraft, baseline?: InboundDraft) {
  const address = draft.listen.trim()
  // Editing an unrelated field must not rewrite an imported zero-port row.
  if (baseline?.port === 0 && baseline.listen.trim() === address && draft.protocol === baseline.protocol) return 0
  return address.startsWith('/') || address.startsWith('@') ? 0 : 1
}

export function xhttpDownloadError(stream: JsonObject | null): string {
  // Go decodes Xray's JSON tags case-insensitively, including advanced edits.
  const lowerKeys = (obj: JsonObject) =>
    Object.fromEntries(Object.entries(obj).map(([key, value]) => [key.toLowerCase(), value]))
  const fields = lowerKeys(stream ?? {})
  const raw = fields.xhttpsettings ?? fields.splithttpsettings
  if (raw == null) return ''
  if (typeof raw !== 'object' || Array.isArray(raw)) return 'xhttpSettings 需要 JSON 对象'
  const xhttp = lowerKeys(raw)
  const extra = xhttp.extra
  if (extra != null && (typeof extra !== 'object' || Array.isArray(extra)))
    return 'xhttpSettings.extra 需要 JSON 对象或 null'
  // Even an empty or null wrapper replaces the outer downloadSettings.
  const effective = extra === undefined ? xhttp : lowerKeys(extra ?? {})
  return xhttp.mode === 'stream-one' && effective.downloadsettings != null
    ? 'xhttpSettings.downloadSettings 与 stream-one 不兼容。请选择其他 XHTTP 模式，或移除独立下载配置。'
    : ''
}

export function buildPayload(draft: InboundDraft, baseline?: InboundDraft) {
  const settings = objectFrom(draft.settings)
  const stream = objectFrom(draft.stream)
  if (!baseline || baseline.stream !== draft.stream) {
    if (
      canonicalNetwork(stream.method ?? stream.network ?? (baseline ? draft.network : '')) !==
        draft.network ||
      (stream.security || 'none') !== draft.security
    )
      throw Error('streamSettings 中的传输与安全模式必须与表单选择一致')
  }
  const min = minimumInboundPort(draft, baseline)
  if (!Number.isInteger(draft.port) || draft.port < min || draft.port > 65535)
    throw Error('监听端口必须为 ' + min + ' 至 65535 的整数')
  const issue = xhttpDownloadError(stream)
  if (issue) throw Error(issue)
  const sniffing = objectFrom(draft.sniffing)
  return {
    native: true,
    protocol: draft.protocol,
    port: draft.port,
    remark: draft.remark,
    listen: draft.listen,
    enable: draft.enable,
    total: Math.round(draft.totalGB * 1024 ** 3),
    expiry_time: draft.expiry,
    raw_settings: baseline?.settings === draft.settings ? '' : JSON.stringify(settings),
    raw_stream_settings:
      baseline?.stream === draft.stream ? '' : Object.keys(stream).length ? JSON.stringify(stream) : '',
    raw_sniffing:
      !hasSniffing(draft.protocol) || baseline?.sniffing === draft.sniffing ? '' : JSON.stringify(sniffing),
    panel_options: baseline?.panel === draft.panel ? {} : objectFrom(draft.panel),
  }
}
