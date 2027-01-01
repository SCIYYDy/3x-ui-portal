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

test('WS to gRPC and back preserves common stream fields and drops only obsolete transport options', () => {
  const draft = makeDraft(null)
  switchNetwork(draft, 'ws')
  switchSecurity(draft, 'tls')
  const stream = objectFrom(draft.stream)
  stream.address = 'shared.example.org'
  stream.port = 8443
  stream.sockopt = { tcpKeepAliveIdle: 41 }
  stream.qaStream = { nested: [false, 17] }
  stream.finalmask = { tcp: [{ type: 'custom' }], udp: [{ type: 'custom-udp' }] }
  stream.WSSettings = { ...stream.wsSettings, headers: { Old: 'header' } }
  delete stream.wsSettings
  stream.tlsSettings.alpn = ['custom', 'h2']
  stream.tlsSettings.certificates = [{ certificateFile: '/a', keyFile: '/b' }]
  draft.stream = JSON.stringify(stream)
  switchNetwork(draft, 'grpc')
  const grpc = objectFrom(buildPayload(draft).raw_stream_settings)
  assert.equal(grpc.wsSettings, undefined)
  assert.equal(grpc.WSSettings, undefined)
  assert.deepEqual(grpc.grpcSettings, {})
  assert.deepEqual(grpc.tlsSettings, stream.tlsSettings)
  for (const key of ['sockopt', 'qaStream', 'finalmask', 'address', 'port']) assert.deepEqual(grpc[key], stream[key])
  switchNetwork(draft, 'ws')
  const ws = objectFrom(draft.stream)
  assert.equal(ws.grpcSettings, undefined)
  assert.deepEqual(ws.wsSettings, { path: '/' })
  assert.deepEqual(ws.tlsSettings.alpn, ['http/1.1'])
  assert.deepEqual(ws.tlsSettings.certificates, stream.tlsSettings.certificates)
  switchNetwork(draft, 'kcp')
  assert.equal(objectFrom(draft.stream).finalmask.udp.length, 2)
  assert.equal(objectFrom(draft.stream).tlsSettings, undefined)
  switchNetwork(draft, 'tcp')
  assert.deepEqual(objectFrom(draft.stream).finalmask, stream.finalmask)
  switchSecurity(draft, 'reality')
  switchSecurity(draft, 'none')
  assert.equal(objectFrom(draft.stream).realitySettings, undefined)
  assert.deepEqual(objectFrom(draft.stream).qaStream, stream.qaStream)
  Object.assign(draft, protocolDraft('trojan'))
  for (const key of ['qaStream', 'sockopt', 'finalmask', 'wsSettings', 'realitySettings', 'tlsSettings'])
    assert.equal(objectFrom(draft.stream)[key], undefined)
})

test('XHTTP flat and wrapped download settings reject stream-one and stay editable', () => {
  const draft = makeDraft(null)
  switchNetwork(draft, 'xhttp')
  for (const network of ['xhttp', 'splithttp']) {
    for (const cfg of [{ downloadSettings: {} }, { extra: { downloadSettings: {} } }]) {
      draft.stream = JSON.stringify({ network, xhttpSettings: { mode: 'stream-one', ...cfg } })
      const original = draft.stream
      assert.throws(() => buildPayload(draft), /downloadSettings.*stream-one/)
      assert.equal(draft.stream, original)
      draft.stream = original.replace('stream-one', 'auto')
      assert.doesNotThrow(() => buildPayload(draft))
    }
  }
  draft.stream = JSON.stringify({
    network: 'xhttp',
    xhttpSettings: { mode: 'stream-one', downloadSettings: null },
  })
  assert.doesNotThrow(() => buildPayload(draft))
})

test('advanced JSON validates the effective Xray download block without rewriting it', () => {
  const draft = makeDraft(null)
  switchNetwork(draft, 'xhttp')
  for (const extra of [null, {}, { mode: 'stream-one' }]) {
    const raw = { mode: 'stream-one', downloadSettings: {}, extra }
    draft.stream = JSON.stringify({ network: 'xhttp', xhttpSettings: raw })
    assert.deepEqual(JSON.parse(buildPayload(draft).raw_stream_settings).xhttpSettings, raw)
  }
  for (const extra of [[], 'invalid', false]) {
    draft.stream = JSON.stringify({ network: 'xhttp', xhttpSettings: { mode: 'auto', extra } })
    assert.throws(() => buildPayload(draft), /extra/)
  }
  draft.stream = JSON.stringify({ network: 'xhttp', XHTTPSettings: { Mode: 'stream-one', Extra: { DownloadSettings: {} } } })
  assert.throws(() => buildPayload(draft), /downloadSettings/)
  switchNetwork(draft, 'ws')
  draft.stream = JSON.stringify({ network: 'ws', splithttpSettings: { mode: 'stream-one', downloadSettings: {} } })
  assert.throws(() => buildPayload(draft), /downloadSettings/)
})

test('port zero is limited to Unix listeners and unchanged imported zero-port endpoints', () => {
  const draft = makeDraft(null)
  for (const listen of ['', '*', '0.0.0.0', '127.0.0.1', '::', '::1']) {
    Object.assign(draft, { listen, port: 0 })
    assert.throws(() => buildPayload(draft), /监听端口/)
    const old = { ...draft }
    assert.throws(() => buildPayload({ ...draft, protocol: 'trojan' }, old), /监听端口/)
    assert.equal(buildPayload({ ...draft, remark: 'renamed' }, old).port, 0)
    assert.throws(() => buildPayload({ ...draft, listen: '192.0.2.5' }, old), /监听端口/)
    for (const port of [1, 65535]) assert.equal(buildPayload({ ...draft, port }).port, port)
  }
  for (const listen of ['/tmp/test.sock', '@abstract'])
    assert.equal(buildPayload({ ...draft, listen, port: 0 }).port, 0)
  for (const port of [-1, 65536, 1.5]) assert.throws(() => buildPayload({ ...draft, port }), /监听端口/)
})

test('leaving mKCP or a legacy transport removes only its own defaults', () => {
  const draft = makeDraft(null)
  switchNetwork(draft, 'kcp')
  switchNetwork(draft, 'grpc')
  assert.equal(objectFrom(draft.stream).finalmask, undefined)
  draft.network = 'quic'
  draft.stream = JSON.stringify({
    network: 'quic',
    quicSettings: { key: 'old' },
    futureSettings: { keep: true },
  })
  switchNetwork(draft, 'ws')
  const next = objectFrom(draft.stream)
  assert.equal(next.quicSettings, undefined)
  assert.deepEqual(next.futureSettings, { keep: true })
})
