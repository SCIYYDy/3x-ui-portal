import assert from 'node:assert/strict'
import test from 'node:test'
import {
  buildPayload,
  makeDraft,
  networks,
  objectFrom,
  protocolDraft,
  protocols,
  securities,
  setXhttpMode,
  switchNetwork,
  switchSecurity,
} from '../src/utils/inboundForm.ts'

test('the upstream protocol picker contains 14 protocols; network and security are protocol-specific', () => {
  assert.equal(new Set(protocols).size, 14)
  for (const p of protocols) {
    const d = Object.assign(makeDraft(null), protocolDraft(p))
    const body = buildPayload(d)
    const settings = objectFrom(body.raw_settings)
    assert.equal(settings.clients?.length ?? 0, 0, p)
    assert.equal(settings.peers?.length ?? 0, 0, p)
    assert.equal(Object.hasOwn(body, 'host'), false)
  }
  assert.deepEqual(networks('vless'), ['tcp', 'ws', 'grpc', 'xhttp', 'httpupgrade', 'kcp', 'xdrive'])
  assert.ok(!networks('trojan').includes('xdrive'))
  assert.deepEqual(securities('hysteria', 'hysteria'), ['tls'])
  assert.deepEqual(securities('masque', 'masque'), ['tls'])
  assert.deepEqual(securities('shadowsocks', 'tcp', 'tcp,udp'), ['none', 'tls'])
  assert.ok(securities('shadowsocks', 'tcp', 'tcp').includes('reality'))
  assert.deepEqual(securities('vless', 'kcp'), ['none'])
})

test('switching protocol, network and security removes inactive credentials and settings', () => {
  const d = makeDraft(null)
  switchNetwork(d, 'xhttp')
  switchSecurity(d, 'reality')
  const stream = objectFrom(d.stream)
  stream.realitySettings.privateKey = 'original-secret'
  stream.xhttpSettings.path = '/old-path'
  d.stream = JSON.stringify(stream)
  switchNetwork(d, 'ws')
  assert.equal(d.security, 'none')
  assert.ok(!d.stream.includes('original-secret'))
  assert.ok(!d.stream.includes('old-path'))
  switchSecurity(d, 'tls')
  assert.deepEqual(objectFrom(d.stream).tlsSettings.alpn, ['http/1.1'])
  switchSecurity(d, 'none')
  assert.ok(!d.stream.includes('tlsSettings'))
  Object.assign(d, protocolDraft('shadowsocks'))
  const previous = objectFrom(d.settings).password
  Object.assign(d, protocolDraft('mtproto'))
  assert.equal(buildPayload(d).raw_stream_settings, '')
  assert.ok(!JSON.stringify(buildPayload(d)).includes(previous))
  assert.equal(buildPayload(d).raw_sniffing, '')
  const ss1 = objectFrom(protocolDraft('shadowsocks').settings)
  const ss2 = objectFrom(protocolDraft('shadowsocks').settings)
  assert.notEqual(ss1.password, ss2.password)
  assert.equal(Buffer.from(ss1.password, 'base64').length, 32)
})

test('editing a legacy row leaves untouched JSON on the server and preserves exact quota', () => {
  const original = makeDraft({
    id: 12,
    protocol: 'vless',
    remark: 'old',
    port: 3000,
    enable: true,
    listen: '',
    total: 123456789,
    expiry_time: 987,
    network: 'ws',
    security: 'none',
    sni: '',
    ws_path: '/',
    ws_host: '',
    client_count: 1,
    raw_settings: '{"decryption":"none","clients":[{"email":"old"}],"custom":42}',
    raw_stream_settings:
      '{"network":"ws","wsSettings":{"path":"/old","headers":{"X-Test":"kept"}},"sockopt":{"custom":true}}',
    raw_sniffing: '{"enabled":false,"custom":true}',
    panel_options: { tag: 'custom-tag', trafficReset: 'weekly' },
  })
  const body = buildPayload({ ...original, remark: 'changed' }, original)
  assert.equal(body.raw_settings, '')
  assert.equal(body.raw_stream_settings, '')
  assert.equal(body.raw_sniffing, '')
  assert.deepEqual(body.panel_options, {})
  assert.equal(body.total, 123456789)
  assert.ok(!original.settings.includes('clients'))
})

test('transport changes clear unusable fallbacks and mode-specific XHTTP parameters', () => {
  const d = makeDraft(null)
  switchSecurity(d, 'tls')
  d.settings = JSON.stringify({ ...objectFrom(d.settings), fallbacks: [{ dest: 9 }] })
  switchNetwork(d, 'ws')
  assert.equal(objectFrom(d.settings).fallbacks, undefined)
  const settings = { path: '/kept', scMaxBufferedPosts: 30, scStreamUpServerSecs: '90', mode: 'auto' }
  setXhttpMode(settings, 'stream-one')
  assert.deepEqual(settings, { path: '/kept', mode: 'stream-one' })
})
