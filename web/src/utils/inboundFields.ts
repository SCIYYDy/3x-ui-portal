import type { InboundDraft, JsonObject } from './inboundForm'

export interface InboundField {
  path: string
  label: string
  kind: 'text' | 'password' | 'number' | 'list' | 'checkbox' | 'select' | 'json'
  options?: string[]
  hint?: string
}
type Fields = InboundField[]
const f = (
  path: string,
  label: string,
  kind: InboundField['kind'] = 'text',
  hint?: string,
): InboundField => ({ path, label, kind, hint })
const choice = (path: string, label: string, options: string[]): InboundField => ({
  path,
  label,
  kind: 'select',
  options,
})
const subnet = (prefix: string) => [
  f(prefix + 'subnetIp', '隧道网段'),
  f(prefix + 'subnetCidr', '前缀长度', 'number'),
]
const pairs = [f('accounts.0.user', '代理用户名'), f('accounts.0.pass', '代理密码', 'password')]
const ssMethods = [
  '2022-blake3-aes-256-gcm',
  '2022-blake3-aes-128-gcm',
  'aes-256-gcm',
  'aes-128-gcm',
  'chacha20-poly1305',
  'chacha20-ietf-poly1305',
  'xchacha20-ietf-poly1305',
]
export function settingsFields(p: string, obj: JsonObject): Fields {
  switch (p) {
    case 'vless':
      return [f('decryption', '服务端解密'), f('encryption', '客户端加密参数')]
    case 'shadowsocks':
      return [
        choice('method', '加密方式', ssMethods),
        f('password', '服务端密码', 'password'),
        choice('network', '代理流量', ['tcp,udp', 'tcp', 'udp']),
        f('ivCheck', '检查 IV', 'checkbox'),
      ]
    case 'http':
      return [...pairs, f('allowTransparent', '透明代理', 'checkbox')]
    case 'mixed':
      return [
        choice('auth', '代理认证', ['password', 'noauth']),
        ...(obj.auth === 'noauth' ? [] : pairs),
        f('udp', '启用 UDP', 'checkbox'),
        ...(obj.udp ? [f('ip', 'UDP 地址')] : []),
      ]
    case 'wireguard':
      return [
        f('secretKey', '服务端私钥', 'password', '新建时可留空，由服务器生成'),
        ...subnet(''),
        f('mtu', 'MTU', 'number'),
        f('noKernelTun', '用户态隧道', 'checkbox'),
        f('clientAllowedIPs', '客户端 AllowedIPs'),
      ]
    case 'amneziawg':
      return [
        f('server.privateKey', '服务端私钥', 'password', '新建时可留空，由服务器生成'),
        ...subnet('server.'),
        f('server.mtu', 'MTU', 'number'),
        f('server.primaryDns', '首选 DNS'),
        f('server.secondaryDns', '备用 DNS'),
        f('server.externalInterface', '外部接口'),
        f('server.kernelMode', '内核模式', 'checkbox'),
        f('server.ipv6Enabled', '启用 IPv6', 'checkbox'),
        ...(obj.server?.ipv6Enabled
          ? [f('server.ipv6Subnet', 'IPv6 网段'), f('server.ipv6ExternalInterface', 'IPv6 外部接口')]
          : []),
        f('server.clientAllowedIPs', '客户端 AllowedIPs'),
      ]
    case 'tun':
      return [
        f('name', '接口名称'),
        f('mtu', 'MTU', 'number'),
        f('gateway', '网关地址', 'list'),
        f('dns', 'DNS', 'list'),
        f('autoSystemRoutingTable', '系统路由', 'list'),
        f('autoOutboundsInterface', '出站接口'),
      ]
    case 'tunnel':
      return [
        choice('allowedNetwork', '允许流量', ['tcp,udp', 'tcp', 'udp']),
        f('rewriteAddress', '转发地址'),
        f('rewritePort', '转发端口', 'number'),
        f('portMap', '端口映射', 'json'),
        f('followRedirect', '跟随透明转发', 'checkbox'),
      ]
    case 'mtproto':
      return [f('fakeTlsDomain', 'Fake TLS 域名')]
    case 'tuic':
      return [
        f('server.certificate', '证书文件或 PEM'),
        f('server.private_key', '私钥文件或 PEM', 'password'),
        f('server.sni', 'SNI'),
        choice('server.congestion_control', '拥塞控制', ['bbr', 'cubic', 'new_reno']),
        choice('server.udp_relay_mode', 'UDP 转发', ['native', 'quic']),
        f('server.alpn', 'ALPN', 'list'),
        f('server.zero_rtt_handshake', '允许 0-RTT', 'checkbox'),
        f('server.max_idle_time', '空闲超时（秒）', 'number'),
        f('server.authentication_timeout', '认证超时（秒）', 'number'),
        f('server.max_udp_relay_packet_size', 'UDP 转发包上限', 'number'),
      ]
    case 'masque':
      return [f('address', '隧道地址前缀', 'list'), f('mtu', 'MTU', 'number')]
    default:
      return []
  }
}
export function streamFields(d: InboundDraft, obj: JsonObject): Fields {
  const prefix = d.network + 'Settings.'
  const fields: Fields = []
  switch (d.network) {
    case 'tcp':
      fields.push(f('tcpSettings.acceptProxyProtocol', '接收 PROXY protocol', 'checkbox'))
      break
    case 'ws':
    case 'httpupgrade':
    case 'xhttp':
      fields.push(f(prefix + 'path', '请求路径'), f(prefix + 'host', 'Host'))
      break
    case 'grpc':
      fields.push(f(prefix + 'serviceName', 'gRPC 服务名'), f(prefix + 'multiMode', '多路模式', 'checkbox'))
      break
    case 'kcp':
      fields.push(
        f(prefix + 'mtu', 'MTU', 'number'),
        f(prefix + 'tti', 'TTI（毫秒）', 'number'),
        f(prefix + 'uplinkCapacity', '上行容量', 'number'),
        f(prefix + 'downlinkCapacity', '下行容量', 'number'),
      )
      break
    case 'xdrive': {
      fields.push(
        choice(prefix + 'service', '存储服务', ['local', 'google-drive', 'template', 's3']),
        f(prefix + 'remoteFolder', '存储目录'),
      )
      const service = obj.xdriveSettings?.service
      if (service === 'google-drive' || service === 's3')
        fields.push(f(prefix + 'secrets', '存储凭据（JSON 数组）', 'json'))
      if (service === 's3' || service === 'template')
        fields.push(f(prefix + service, service + ' 配置', 'json'))
      fields.push(f('address', '传输地址'), f('port', '传输端口', 'number'))
      break
    }
    case 'hysteria':
      fields.push(
        f(prefix + 'udpIdleTimeout', 'UDP 空闲超时（秒）', 'number'),
        choice(prefix + 'masquerade.type', 'HTTP/3 伪装', ['', 'proxy', 'file', 'string']),
        ...(obj.hysteriaSettings?.masquerade?.type === 'proxy'
          ? [
              f(prefix + 'masquerade.url', '反代地址'),
              f(prefix + 'masquerade.rewriteHost', '重写 Host', 'checkbox'),
              f(prefix + 'masquerade.xForwarded', '发送转发请求头', 'checkbox'),
            ]
          : []),
        ...(obj.hysteriaSettings?.masquerade?.type === 'file'
          ? [f(prefix + 'masquerade.dir', '文件目录')]
          : []),
        ...(obj.hysteriaSettings?.masquerade?.type === 'string'
          ? [
              f(prefix + 'masquerade.content', '响应正文'),
              f(prefix + 'masquerade.statusCode', '状态码', 'number'),
              f(prefix + 'masquerade.headers', '响应头', 'json'),
            ]
          : []),
      )
      break
    case 'masque':
      fields.push(f(prefix + 'path', 'MASQUE 请求路径'))
      break
  }
  if (d.network === 'xhttp')
    fields.push(choice(prefix + 'mode', 'XHTTP 模式', ['auto', 'packet-up', 'stream-up', 'stream-one']))
  if (d.security === 'tls')
    fields.push(
      f('tlsSettings.serverName', 'TLS SNI'),
      f('tlsSettings.alpn', 'ALPN', 'list'),
      f('tlsSettings.certificates.0.certificateFile', '证书文件路径'),
      f('tlsSettings.certificates.0.keyFile', '私钥文件路径'),
    )
  if (d.security === 'reality')
    fields.push(
      f('realitySettings.target', '目标地址与端口'),
      f('realitySettings.serverNames', '服务名称', 'list'),
      f('realitySettings.privateKey', 'REALITY 私钥', 'password'),
      f('realitySettings.settings.publicKey', '客户端公钥'),
      f('realitySettings.shortIds', 'Short IDs', 'list'),
      f('realitySettings.minClientVer', '最小客户端版本'),
    )
  return fields
}
export function fieldValue(obj: JsonObject, path: string): any {
  return path.split('.').reduce((node, key) => node?.[key], obj)
}
export function putField(obj: JsonObject, path: string, value: any) {
  const keys = path.split('.')
  let node = obj
  for (let i = 0; i < keys.length - 1; i++) {
    if (!node[keys[i]] || typeof node[keys[i]] !== 'object')
      node[keys[i]] = /^\d+$/.test(keys[i + 1]) ? [] : {}
    node = node[keys[i]]
  }
  const key = keys[keys.length - 1]
  if (value === undefined) delete node[key]
  else node[key] = value
}
