import assert from 'node:assert/strict'
import test from 'node:test'
import { invalidateForMutation } from '../src/api/cache.ts'
import { buildSourceChange, checkPoolPreview, enabledEntriesFirst, protectLastAddress, readPoolSnapshot, rebaseField, type PoolPreview } from '../src/utils/cfPool.ts'
import { applyNodeModeTransition, buildNodeConfigDraft, distributionFor, switchNodeDraftMode, validateAndBuildNodeCatalogPayload } from '../src/utils/nodeCatalog.ts'
import { confirmedPlanUpdate, extractPlanSyncFailureState, validatePlanPreviewResponse, type PlanSubmitPayload } from '../src/utils/planEditor.ts'
import type { NodeCatalogItem, XUIInboundSummary } from '../src/types.ts'

const entry = { address: 'one.example.org', manual: true, source: false, enabled: true, deleted: false }
const pool = { revision: 3, source_url: '', auto_refresh: false, interval_hours: 6, ref_count: 1, addresses: [entry.address], entries: [entry] }
const preview: PoolPreview = { preview_id: 'snapshot', pool, affected_inbounds: 1, affected_plans: 1, plans: [
  { plan_id: 1, name: '示例', before_nodes: 3, after_nodes: 2 },
], diff: { added: [], removed: [entry.address], duplicates: [], invalid: [] } }

test('visible address status grouping preserves source order and row identity', () => {
  const entries = Object.freeze([
    { ...entry, address: 'a.example.invalid', enabled: false },
    { ...entry, address: 'b.example.invalid' },
    { ...entry, address: 'c.example.invalid', enabled: false },
    { ...entry, address: 'd.example.invalid' },
  ])
  const sorted = enabledEntriesFirst(entries)
  assert.deepEqual(sorted, [entries[1], entries[3], entries[0], entries[2]])
  assert.equal(sorted[0], entries[1])
  assert.deepEqual(entries.map(e => e.address), ['a.example.invalid', 'b.example.invalid', 'c.example.invalid', 'd.example.invalid'])
  const updated = entries.map(e => e.address === entries[0].address ? { ...e, enabled: true } : e)
  assert.deepEqual(enabledEntriesFirst(updated), [updated[0], updated[1], updated[3], updated[2]])
  const refreshed = [updated[3], updated[2], updated[1], updated[0]]
  assert.deepEqual(enabledEntriesFirst(refreshed), [updated[3], updated[1], updated[0], updated[2]])
})

test('only a well-formed preview of the displayed revision can be confirmed', () => {
  assert.doesNotThrow(() => checkPoolPreview(preview, 3))
  assert.throws(() => readPoolSnapshot({ ...pool, entries: undefined }))
  assert.throws(() => checkPoolPreview(preview, 4))
  assert.throws(() => checkPoolPreview({ ...preview, preview_id: '' }, 3))
  assert.throws(() => checkPoolPreview({ ...preview, plans: [] }, 3))
  assert.throws(() => checkPoolPreview({ ...preview, diff: null as any }, 3))
  assert.deepEqual(invalidateForMutation('/api/admin/cf-pool/preview'), [])
  assert.ok(invalidateForMutation('/api/admin/cf-pool/apply').includes('/api/admin/plans'))
})

test('only referenced last active address is locked and a fresh GET keeps edited fields', () => {
  assert.equal(protectLastAddress(pool, entry), true)
  assert.equal(protectLastAddress({ ...pool, ref_count: 0 }, entry), false)
  assert.equal(protectLastAddress({ ...pool, ref_count: 0, plan_ref_count: 1 }, entry), true)
  assert.equal(protectLastAddress(pool, { ...entry, enabled: false }), false)
  assert.equal(rebaseField('my draft', 'stored', 'new stored'), 'my draft')
  assert.equal(rebaseField(false, true, true), false)
  assert.equal(rebaseField('stored', 'stored', 'new stored'), 'new stored')
})

const inbound = { id: 1, remark: '示例', protocol: 'vless', network: 'ws', security: 'none', port: 9001 } as XUIInboundSummary
const legacy = { inbound_id: 1, mode: 'cf_pool', name: '旧节点', host: 'legacy.example.org', port: 443 } as NodeCatalogItem
test('CF modes inherit by default, an existing explicit domain survives, and direct has no inheritance flag', () => {
  for (const mode of ['cf_domain', 'cf_pool'] as const) {
    const fresh = buildNodeConfigDraft(inbound, null)
    applyNodeModeTransition(fresh, mode, inbound)
    assert.equal(fresh.inherit_cf_domain, true)
    assert.equal(validateAndBuildNodeCatalogPayload(fresh, inbound, '').valid, false)
    const inherited = validateAndBuildNodeCatalogPayload(fresh, inbound, 'shared.example.org').payload
    assert.equal(inherited?.inherit_cf_domain, true)
    assert.equal(inherited?.host, '')
    const existing = buildNodeConfigDraft(inbound, { ...legacy, mode })
    assert.equal(existing.inherit_cf_domain, false)
    assert.equal(validateAndBuildNodeCatalogPayload(existing, inbound).payload?.host, legacy.host)
    existing.inherit_cf_domain = true
    assert.equal(validateAndBuildNodeCatalogPayload(existing, inbound, 'shared.example.org').payload?.host, '')
  }
  const direct = buildNodeConfigDraft(inbound, { ...legacy, mode: 'direct' })
  assert.equal('inherit_cf_domain' in validateAndBuildNodeCatalogPayload(direct, inbound).payload!, false)
})

test('distribution follows the server and falls back by protocol, network and security for a legacy catalog', () => {
  assert.equal(distributionFor(inbound).kind, 'cf')
  assert.equal(distributionFor({ ...inbound, protocol: 'socks' }).kind, 'unsupported')
  assert.equal(distributionFor({ ...inbound, network: 'tcp', security: 'reality' }).kind, 'direct')
  assert.equal(distributionFor({ ...inbound, protocol: 'shadowsocks', network: 'tcp' }).kind, 'direct')
  assert.equal(distributionFor({ ...inbound, network: 'quic' }).kind, 'unsupported')
  assert.equal(distributionFor({ ...inbound, security: 'reality' }).kind, 'unsupported')
  assert.equal(distributionFor({ ...inbound, protocol: 'ss', network: 'raw' }).kind, 'direct')
  const unsupported = { ...legacy, distribution: 'unsupported' as const, distribution_reason: '上游未支持' }
  assert.deepEqual(distributionFor(inbound, unsupported), { kind: 'unsupported', reason: '上游未支持' })
  const draft = buildNodeConfigDraft(inbound, legacy)
  assert.equal(validateAndBuildNodeCatalogPayload(draft, inbound, '', unsupported).valid, false)
})

test('Trojan plaintext origins require a TLS endpoint for direct and CF subscriptions', () => {
  for (const network of ['ws', 'grpc', 'xhttp']) {
    const origin = { ...inbound, protocol: 'trojan', network, grpc_service_name: 'demo' }
    const draft = buildNodeConfigDraft(origin, legacy)
    for (const mode of ['direct', 'cf_domain', 'cf_pool'] as const) {
      draft.mode = mode
      for (const tls of ['', 'none', 'tls'] as const) {
        draft.tls_override = tls
        assert.equal(validateAndBuildNodeCatalogPayload(draft, origin).valid,
          tls === 'tls' || (mode !== 'direct' && tls === ''), [network, mode, tls].join('/'))
      }
    }
  }
})

test('switching between CF and direct restores each endpoint including TLS, port and SNI', () => {
  const origin = { ...inbound, protocol: 'trojan' }
  const draft = buildNodeConfigDraft(origin, { ...legacy, mode: 'direct', port: 443 })
  const saved = {}
  const original = { ...draft }
  switchNodeDraftMode(draft, 'cf_domain', origin, saved)
  assert.equal(draft.tls_override, 'tls')
  assert.equal(draft.host, '')
  draft.sni = 'edge.example.org'
  draft.port = 8443
  switchNodeDraftMode(draft, 'direct', origin, saved)
  assert.deepEqual(draft, original)
  assert.equal(validateAndBuildNodeCatalogPayload(draft, origin).valid, false)
  switchNodeDraftMode(draft, 'cf_pool', origin, saved)
  assert.equal(draft.port, 8443)
  assert.equal(draft.sni, 'edge.example.org')
})

test('only explicit legacy conversion requires complete server-side before/after lists and member count', () => {
  const base = { affected_users: 2, over_quota_users: 0, added_inbound_ids: [], removed_inbound_ids: [], warnings: [] }
  assert.equal(validatePlanPreviewResponse(base).valid, true)
  assert.equal(validatePlanPreviewResponse(base, true).valid, false)
  const b = { inbound_id: 1, remark: '历史', public_host: 'old.example.org', public_port: 443 }
  const full = { ...base, conversion_preview_id: 'opaque', before_nodes: 1, after_nodes: 1, before_bindings: [b], after_bindings: [{ ...b, public_host: 'new.example.org' }] }
  assert.deepEqual(validatePlanPreviewResponse(full, true).data, full)
  for (const token of [undefined, '', '   ', 1]) {
    assert.equal(validatePlanPreviewResponse({ ...full, conversion_preview_id: token }, true).valid, false)
  }
  assert.equal(validatePlanPreviewResponse(full).data?.conversion_preview_id, undefined)
  assert.equal(validatePlanPreviewResponse({ ...full, after_nodes: 2 }, true).valid, false)
})

test('turning off a running schedule ignores unsubmitted URL and interval edits and never fetches', () => {
  const dirty = { source_url: 'https://', auto_refresh: false, interval_hours: 0 }
  assert.deepEqual(buildSourceChange('source', dirty, true), { action: 'source', auto_refresh: false })
  assert.throws(() => buildSourceChange('refresh', dirty, true))
  const first = { source_url: 'https://feeds.example.org/list', auto_refresh: true, interval_hours: 9 }
  assert.deepEqual(buildSourceChange('refresh', first, false), { action: 'refresh', ...first })
})

test('PUT sends the exact conversion ticket only for an explicit conversion and leaves the draft intact', () => {
  const draft: PlanSubmitPayload = {
    name: '原套餐草稿', description: '保留', traffic_limit_gb: 88, traffic_rate: 1.5,
    valid_days: 30, device_limit: 2, reset_cycle: 'monthly', node_ids: [1],
  }
  const preview = { affected_users: 1, over_quota_users: 0, added_inbound_ids: [],
    removed_inbound_ids: [], warnings: [], conversion_preview_id: 'snapshot-a' }
  assert.throws(() => confirmedPlanUpdate(draft, true, null))
  assert.throws(() => confirmedPlanUpdate(draft, true, { ...preview, conversion_preview_id: ' ' }))
  assert.deepEqual(confirmedPlanUpdate(draft, true, preview), { ...draft, conversion_preview_id: 'snapshot-a' })
  assert.equal(confirmedPlanUpdate(draft, false, preview), draft)
  assert.equal('conversion_preview_id' in draft, false)
})

test('conversion failures cannot replay a consumed ticket, including failures from older servers', () => {
  for (const status of [502, 504]) {
    const err = { status, data: { sync: { status: 'partial_failure', synced_users: 1, retryable: true } } }
    assert.equal(extractPlanSyncFailureState(err)?.canDirectRetry, true)
    const conversion = extractPlanSyncFailureState(err, true)
    assert.equal(conversion?.canDirectRetry, false)
    assert.equal(conversion?.syncedUsers, 1)
    assert.equal(conversion?.isCheckpointAnomaly, false)
    assert.equal(extractPlanSyncFailureState({ ...err, data: { ...err.data, requires_conversion_preview: true } })?.canDirectRetry, false)
    assert.equal(extractPlanSyncFailureState({ ...err, status: 500 }, true)?.isCheckpointAnomaly, true)
  }
})
