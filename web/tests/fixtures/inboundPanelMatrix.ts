// Generate disposable, disabled loopback inbounds for TestInboundPanelLive.
// The VLESS pair comes from the same Xray binary as the target panel.
import { generateKeyPairSync } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import {
  buildPayload,
  makeDraft,
  networks,
  objectFrom,
  pretty,
  protocolDraft,
  protocols,
  securities,
  switchNetwork,
  switchSecurity,
} from '../../src/utils/inboundForm.ts'

const [output, vlessPair, certPath, keyPath, firstPort = '39200'] = process.argv.slice(2)
if (!output || !vlessPair || !certPath || !keyPath) {
  throw Error(
    'Expected output, vlessenc output file, panel certificate path, panel key path, optional first port',
  )
}
const material = readFileSync(vlessPair, 'utf8')
const vlessKey = (name: string) => {
  const value = material.match(new RegExp('"' + name + '"\\s*:\\s*"([^"]+)"'))?.[1]
  if (!value) throw Error('Missing ' + name + ' in vlessenc output')
  return value
}
const cases = []
for (const protocol of protocols) {
  for (const network of networks(protocol)) {
    for (const security of securities(protocol, network, 'tcp')) {
      const draft = Object.assign(makeDraft(null), protocolDraft(protocol))
      const settings = objectFrom(draft.settings)
      if (protocol === 'shadowsocks' && security === 'reality') settings.network = 'tcp'
      if (protocol === 'tuic') Object.assign(settings.server, { certificate: certPath, private_key: keyPath })
      if (protocol === 'tunnel') Object.assign(settings, { rewriteAddress: '127.0.0.1', rewritePort: 9 })
      if (network === 'xdrive')
        Object.assign(settings, { decryption: vlessKey('decryption'), encryption: vlessKey('encryption') })
      draft.settings = pretty(settings)
      if (network) {
        switchNetwork(draft, network)
        switchSecurity(draft, security)
      }
      const stream = objectFrom(draft.stream)
      if (network === 'xdrive') stream.xdriveSettings.remoteFolder = '/tmp/portal-live-xdrive'
      if (security === 'tls')
        stream.tlsSettings.certificates = [{ certificateFile: certPath, keyFile: keyPath }]
      if (security === 'reality') {
        const { privateKey, publicKey } = generateKeyPairSync('x25519')
        Object.assign(stream.realitySettings, {
          privateKey: privateKey.export({ format: 'jwk' }).d,
          target: '127.0.0.1:9',
          serverNames: ['localhost'],
          settings: { publicKey: publicKey.export({ format: 'jwk' }).x },
        })
      }
      Object.assign(draft, {
        stream: pretty(stream),
        port: Number(firstPort) + cases.length,
        enable: false,
        remark: [protocol, network || 'native', security].join('-'),
      })
      cases.push(buildPayload(draft))
    }
  }
}
writeFileSync(output, JSON.stringify(cases), { mode: 0o600, flag: 'wx' })
console.log('Wrote ' + cases.length + ' disabled loopback inbounds')
