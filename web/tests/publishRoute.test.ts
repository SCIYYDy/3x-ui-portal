import assert from 'node:assert/strict'
import test from 'node:test'
import { businessLabel, catalogRoute, changedRouteFields, draftEndpoint, endpointText, isLoopback, mappingConditions, originFromInbound, supportText } from '../src/utils/publishRoute.ts'
import { buildNodeConfigDraft, normalizeNodeCatalogResponse, validateAndBuildNodeCatalogPayload } from '../src/utils/nodeCatalog.ts'
import { computePlanNodePreview } from '../src/utils/planEditor.ts'
import { invalidateForMutation } from '../src/api/cache.ts'
import type { NodeCatalogItem, PublishRoute, XUIInboundSummary } from '../src/types'

const ib: XUIInboundSummary = {
  id: 7, remark: '本机测试', protocol: 'vless', network: 'xhttp', security: 'none', sni: '127.0.0.1', listen: '127.0.0.1',
  port: 31007, enable: true, client_count: 1, ws_path: '', ws_host: '', xhttp_path: '/', xhttp_host: 'origin.test',
}
const origin = originFromInbound(ib)
const draft = {...buildNodeConfigDraft(ib, null), mode: 'cf_domain' as const, ws_path: '/edge/', port: 443}
const external = draftEndpoint(draft, origin, 'edge.test', [], 'xhttp')!
const route: PublishRoute = {inbound_id: 7, network: 'xhttp', origin, public: external}

test('source and public endpoints preserve valid prefix rewrites, independent ports and TLS termination', () => {
  assert.equal(origin.sni, '')
  assert.equal(external.sni, 'edge.test')
  assert.deepEqual([origin.path, external.path], ['/', '/edge/'])
  assert.equal(validateAndBuildNodeCatalogPayload(draft, ib, 'edge.test').valid, true)
  assert.match(endpointText(origin, ib.network), /127\.0\.0\.1:31007.*明文.*Host origin.test.*路径 \//)
  assert.match(endpointText(external, ib.network), /edge.test:443.*TLS.*SNI edge.test.*路径 \/edge\//)
  assert.match(mappingConditions(origin, external, 'xhttp').join(' '), /31007.*重写.*TLS/)
  assert.equal(isLoopback('[::1]'), true)
  const direct = {...draft, mode:'direct' as const, host:'203.0.113.2', tls_override:'tls' as const}
  assert.equal(draftEndpoint({...direct,ws_host:'edge.test:443'}, origin, '', [], 'xhttp')?.sni, 'edge.test')
  assert.equal(draftEndpoint({...direct,ws_host:'203.0.113.2'}, origin, '', [], 'xhttp')?.sni, '')
})
test('draft direct mode allows legitimate forwarding; rejects cleartext Vision', () => {
  const direct = {...draft, mode: 'direct' as const, host: 'edge.test', port: ib.port, flow: ''}
  const tcp = {...ib, network: 'tcp'}
  assert.equal(validateAndBuildNodeCatalogPayload(direct, tcp).valid, true)
  assert.match(validateAndBuildNodeCatalogPayload({...direct, flow:'xtls-rprx-vision'}, tcp).error, /Vision/)
})
test('directory preserves server target verdicts, origin, order and individual pool route values', () => {
  const support = {mihomo_yaml: {supported:false, reason:'XHTTP'}, xray_uri:{supported:true}}
  const bindings = ['first.test','second.test'].map(public_host => ({inbound_id:7, public_host, public_port:443}))
  const routes = bindings.map(b => ({...route, public:{...external,host:b.public_host}}))
  const node = {inbound_id:7, name:'pool', mode:'cf_pool', ready:true, enabled:true, distribution:'cf',
    network:'xhttp', client_support:support, origin, routes, bindings, node_count:2} as NodeCatalogItem
  const saved = normalizeNodeCatalogResponse({nodes:[node]}).nodes[0]
  assert.deepEqual(saved.routes, routes)
  assert.match(supportText(catalogRoute(saved).client_support), /Xray.*可导出.*Mihomo YAML 不兼容.*Mihomo URI 待确认/)
  assert.deepEqual(computePlanNodePreview([7], [saved]).entries.map(e => e.route?.public?.host), ['first.test','second.test'])
  assert.equal(computePlanNodePreview([7], [{...saved,ready:false}]).totalNodes, 0)
  const excluded = {supported:false}
  const none = {...saved, client_support:{generic_uri:excluded,xray_uri:excluded, mihomo_uri:excluded, mihomo_yaml:excluded}}
  const unavailable = computePlanNodePreview([7], [none])
  assert.equal(unavailable.totalNodes, 0)
  assert.match(unavailable.unavailableSelected[0].reason, /无兼容格式/)
})
test('legacy comparison identifies changed ports, routing, Host, SNI and security', () => {
  const old = {...route, public:{...external,port:4443,path:'/old',transport_host:'old.test',sni:'old.test',security:'none'}}
  const changed = changedRouteFields([old], [route]).get(7)
  assert.match(changed!, /端口.*Host.*SNI.*路径.*TLS/)
})
test('only an explicit result with evidence can change pending business status', () => {
  assert.equal(businessLabel('online'), '待验证')
  assert.equal(businessLabel('verified'), '待验证')
  assert.equal(businessLabel('failed', {source:'合成回显', checked_at:'bad date'}), '待验证')
  assert.match(businessLabel('verified',{source:'合成回显',checked_at:'2027-01-02T01:02:03Z'}), /已验证通过.*合成回显/)
  assert.deepEqual(invalidateForMutation('/api/admin/node-catalog/7/preview'), [])
})
