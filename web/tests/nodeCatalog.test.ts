import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import type { NodeCatalogItem, XUIInboundSummary } from '../src/types.ts'
import {
  DEFAULT_INBOUNDS_TAB,
  INBOUNDS_TABS,
  INBOUND_TEMPLATES,
  applyNodeModeTransition,
  buildNodeConfigDraft,
  classifyAddressKind,
  classifyCFPoolAddressOrigin,
  deduplicateCFAddresses,
  evaluateCFPoolRefreshGuard,
  evaluateCFPoolSaveGuard,
  getInboundTemplate,
  getMissingNodeHints,
  getNextInboundsTabKeyForKeyboard,
  mergeCFAddresses,
  normalizeNodeCatalogResponse,
  parseCFAddresses,
  parseInboundsTab,
  previewNodeCountForMode,
  shouldShowPoolActionErrorBanner,
  supportsCFMode,
  validateAndBuildNodeCatalogPayload,
  validateCFPoolDraft,
  validateEndpointHost,
  validateSourceURL,
} from '../src/utils/nodeCatalog.ts'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const WEB_SRC_DIR = path.resolve(__dirname, '../src')

function makeInbound(overrides: Partial<XUIInboundSummary> = {}): XUIInboundSummary {
  return {
    id: 1,
    remark: 'US-WS',
    protocol: 'vless',
    listen: '127.0.0.1',
    port: 10002,
    enable: true,
    network: 'ws',
    security: 'none',
    sni: '',
    ws_path: '/ws',
    ws_host: '',
    grpc_service_name: '',
    xhttp_path: '',
    xhttp_host: '',
    client_count: 3,
    ...overrides,
  }
}

test('Inbounds tabs strictly have two pages (入站列表 / CF 地址池) with safe query parsing and keyboard navigation', () => {
  assert.deepEqual(
    INBOUNDS_TABS.map((t) => [t.key, t.label]),
    [
      ['inbounds', '入站列表'],
      ['pool', 'CF 地址池'],
    ],
  )
  assert.equal(parseInboundsTab(undefined), DEFAULT_INBOUNDS_TAB)
  assert.equal(parseInboundsTab('pool'), 'pool')
  assert.equal(parseInboundsTab(['pool', 'inbounds']), 'pool')
  assert.equal(parseInboundsTab('ranking'), 'inbounds')

  assert.equal(getNextInboundsTabKeyForKeyboard(0, 'ArrowRight'), 'pool')
  assert.equal(getNextInboundsTabKeyForKeyboard(1, 'ArrowRight'), 'inbounds')
  assert.equal(getNextInboundsTabKeyForKeyboard(0, 'ArrowLeft'), 'pool')
  assert.equal(getNextInboundsTabKeyForKeyboard(1, 'Home'), 'inbounds')
  assert.equal(getNextInboundsTabKeyForKeyboard(0, 'End'), 'pool')
  assert.equal(getNextInboundsTabKeyForKeyboard(0, 'Enter'), null)
})

test('Inbound templates cover direct REALITY and CF WS/gRPC/XHTTP without cross-protocol residue', () => {
  const keys = INBOUND_TEMPLATES.map((t) => t.key)
  assert.deepEqual(keys, ['direct_reality', 'cf_ws', 'cf_grpc', 'cf_xhttp', 'custom'])

  const reality = getInboundTemplate('direct_reality')
  assert.equal(reality.defaultNodeMode, 'direct')
  assert.equal(reality.defaultPublicPort, null) // follows actual port, never hardcoded
  assert.equal(reality.inboundDefaults.security, 'reality')
  assert.equal(reality.inboundDefaults.tls_override, '')
  assert.equal(reality.inboundDefaults.ws_path, '')
  assert.equal(reality.inboundDefaults.grpc_service_name, '')

  const grpc = getInboundTemplate('cf_grpc')
  assert.equal(grpc.defaultNodeMode, 'cf_pool')
  assert.equal(grpc.defaultPublicPort, 443)
  assert.equal(grpc.inboundDefaults.network, 'grpc')
  assert.equal(grpc.inboundDefaults.ws_path, '')
  assert.equal(grpc.inboundDefaults.xhttp_path, '')

  const xhttp = getInboundTemplate('cf_xhttp')
  assert.equal(xhttp.inboundDefaults.network, 'xhttp')
  assert.equal(xhttp.inboundDefaults.xhttp_path, '/xhttp')
  assert.equal(xhttp.inboundDefaults.grpc_service_name, '')
})

test('REALITY inbound blocks CF modes and never allows tls_override=tls', () => {
  const realityInbound = makeInbound({
    id: 4,
    remark: 'US-REALITY',
    network: 'tcp',
    security: 'reality',
    listen: '',
    port: 8443,
  })
  assert.equal(supportsCFMode(realityInbound), false)

  const draft = buildNodeConfigDraft(realityInbound, null)
  assert.equal(draft.tls_override, '')

  // Attempting CF pool on REALITY is rejected
  draft.mode = 'cf_pool'
  draft.host = 'edge.example.com'
  draft.port = 443
  const blocked = validateAndBuildNodeCatalogPayload(draft, realityInbound)
  assert.equal(blocked.valid, false)
  assert.match(blocked.error, /REALITY/)

  // Valid direct REALITY config succeeds and omits unrelated WS/gRPC overrides
  applyNodeModeTransition(draft, 'direct', realityInbound)
  draft.host = 'direct.example.com'
  draft.port = 8443
  draft.ws_path = '/stale-ws'
  draft.grpc_service_name = 'stale-grpc'
  draft.flow = 'xtls-rprx-vision'
  const ok = validateAndBuildNodeCatalogPayload(draft, realityInbound)
  assert.equal(ok.valid, true)
  assert.equal(ok.payload?.mode, 'direct')
  assert.equal(ok.payload?.host, 'direct.example.com')
  assert.equal(ok.payload?.port, 8443)
  assert.deepEqual(ok.payload?.overrides, { flow: 'xtls-rprx-vision' })

  // Forcing tls_override on REALITY is rejected
  draft.tls_override = 'tls'
  const tlsBlocked = validateAndBuildNodeCatalogPayload(draft, realityInbound)
  assert.equal(tlsBlocked.valid, false)
})

test('Node config payload strips cross-protocol fields and validates hosts/ports cleanly', () => {
  const grpcInbound = makeInbound({
    id: 1,
    remark: 'US-gRPC',
    network: 'grpc',
    security: 'none',
    grpc_service_name: '',
  })
  assert.equal(supportsCFMode(grpcInbound), true)

  const draft = buildNodeConfigDraft(grpcInbound, null)
  applyNodeModeTransition(draft, 'cf_pool', grpcInbound)
  assert.equal(draft.port, 443)
  assert.equal(draft.tls_override, 'tls')

  // Hints warn about missing host, empty pool, and missing grpc_service_name
  const hints = getMissingNodeHints(draft, grpcInbound, 0)
  assert.equal(hints.length, 3)

  // Host with scheme or port is rejected
  draft.host = 'https://edge.example.com'
  assert.equal(validateAndBuildNodeCatalogPayload(draft, grpcInbound).valid, false)
  draft.host = 'edge.example.com:443'
  assert.equal(validateAndBuildNodeCatalogPayload(draft, grpcInbound).valid, false)

  // Valid host + grpc override strips stale ws_path/flow
  draft.host = 'edge.example.com'
  draft.ws_path = '/should-not-leak'
  draft.flow = 'should-not-leak'
  draft.grpc_service_name = 'my-grpc'
  const res = validateAndBuildNodeCatalogPayload(draft, grpcInbound)
  assert.equal(res.valid, true)
  assert.deepEqual(res.payload, {
    name: 'US-gRPC',
    mode: 'cf_pool',
    host: 'edge.example.com',
    port: 443,
    overrides: {
      grpc_service_name: 'my-grpc',
      tls_override: 'tls',
    },
  })
  assert.equal(previewNodeCountForMode('cf_pool', 3), 3)
  assert.equal(previewNodeCountForMode('cf_domain', 3), 1)
  assert.equal(previewNodeCountForMode('direct', 3), 1)
  assert.equal(previewNodeCountForMode('unconfigured', 3), 0)
})

test('CF address pool parser, deduplication, and validation handle IPv4, IPv6, domains, comments, and errors', () => {
  assert.equal(classifyAddressKind('198.51.100.11'), 'IPv4')
  assert.equal(classifyAddressKind('2001:db8::1'), 'IPv6')
  assert.equal(classifyAddressKind('cf-edge.example.com'), '域名')
  assert.equal(classifyAddressKind('198.51.100.11:443'), 'invalid')
  assert.equal(classifyAddressKind('https://cf-edge.example.com'), 'invalid')
  assert.notEqual(validateEndpointHost('198.51.100.11:443'), '')

  const batch = parseCFAddresses(`
    # comment line
    198.51.100.11
    198.51.100.12, CF-Edge.Example.com
    198.51.100.11
    cf-edge.example.com
    198.51.100.99:443
    https://bad.example.com/list
  `)
  assert.deepEqual(batch.valid, ['198.51.100.11', '198.51.100.12', 'CF-Edge.Example.com'])
  assert.equal(batch.duplicates.length, 2)
  assert.equal(batch.invalid.length, 2)

  const merged = mergeCFAddresses(['198.51.100.11'], ['198.51.100.11', '198.51.100.13'])
  assert.deepEqual(merged.next, ['198.51.100.11', '198.51.100.13'])
  assert.equal(merged.addedCount, 1)
  assert.equal(merged.duplicateCount, 1)

  const deduped = deduplicateCFAddresses(['198.51.100.11', '198.51.100.11', '  '])
  assert.deepEqual(deduped.next, ['198.51.100.11'])
  assert.equal(deduped.removedCount, 2)

  // Cannot save empty pool when ref_count > 0
  const emptyRefCheck = validateCFPoolDraft(
    { addresses: [], source_url: '', auto_refresh: false, interval_hours: 24 },
    2,
  )
  assert.equal(emptyRefCheck.valid, false)
  assert.match(emptyRefCheck.error, /2 条入站引用/)

  // Auto refresh requires valid source_url and integer interval 1..168
  assert.equal(
    validateCFPoolDraft(
      { addresses: ['198.51.100.11'], source_url: '', auto_refresh: true, interval_hours: 12 },
      1,
    ).valid,
    false,
  )
  assert.equal(
    validateCFPoolDraft(
      {
        addresses: ['198.51.100.11'],
        source_url: 'ftp://example.com/list.txt',
        auto_refresh: true,
        interval_hours: 12,
      },
      1,
    ).valid,
    false,
  )
  assert.equal(
    validateCFPoolDraft(
      {
        addresses: ['198.51.100.11'],
        source_url: 'https://example.com/cf-ips.txt',
        auto_refresh: true,
        interval_hours: 6,
      },
      1,
    ).valid,
    true,
  )
})

test('normalizeNodeCatalogResponse safely handles partial server payloads', () => {
  const normalized = normalizeNodeCatalogResponse({
    nodes: [
      {
        inbound_id: 1,
        name: 'US-gRPC',
        mode: 'cf_pool',
        host: 'edge.example.com',
        port: 443,
        enabled: true,
        ready: true,
        reason: '',
        node_count: 3,
        bindings: [],
      } as NodeCatalogItem,
    ],
    pool: {
      addresses: [' 198.51.100.11 ', ''],
      source_url: 'https://example.com/ips.txt',
      auto_refresh: true,
      interval_hours: 12,
      last_error: '上游超时',
      ref_count: 2,
    },
  })
  assert.equal(normalized.nodes.length, 1)
  assert.deepEqual(normalized.pool.addresses, ['198.51.100.11'])
  assert.equal(normalized.pool.last_error, '上游超时')
  assert.equal(normalized.pool.ref_count, 2)
})

test('CF pool manual refresh & save guards prevent implicit PUT and unapplied input loss', () => {
  const draftBlocked = evaluateCFPoolRefreshGuard({
    hasDraftChanges: true,
    hasUnappliedSingleInput: false,
    hasUnappliedBatchInput: false,
    savedSourceUrl: 'https://pool.example.com/ips.txt',
    draftSourceUrl: 'https://pool.example.com/ips.txt',
  })
  assert.equal(draftBlocked.allowed, false)
  assert.equal(draftBlocked.hint, 'save_or_discard_draft')

  const singleBlocked = evaluateCFPoolRefreshGuard({
    hasDraftChanges: false,
    hasUnappliedSingleInput: true,
    hasUnappliedBatchInput: false,
    savedSourceUrl: 'https://pool.example.com/ips.txt',
    draftSourceUrl: 'https://pool.example.com/ips.txt',
  })
  assert.equal(singleBlocked.allowed, false)
  assert.equal(singleBlocked.hint, 'apply_or_clear_input')

  const bothBlocked = evaluateCFPoolRefreshGuard({
    hasDraftChanges: true,
    hasUnappliedSingleInput: false,
    hasUnappliedBatchInput: true,
    savedSourceUrl: 'https://pool.example.com/ips.txt',
    draftSourceUrl: 'https://pool.example.com/ips.txt',
  })
  assert.equal(bothBlocked.allowed, false)
  assert.equal(bothBlocked.hint, 'both')

  const missingUrl = evaluateCFPoolRefreshGuard({
    hasDraftChanges: false,
    hasUnappliedSingleInput: false,
    hasUnappliedBatchInput: false,
    savedSourceUrl: '',
    draftSourceUrl: '',
  })
  assert.equal(missingUrl.allowed, false)
  assert.equal(missingUrl.hint, 'missing_source_url')

  const cleanRefresh = evaluateCFPoolRefreshGuard({
    hasDraftChanges: false,
    hasUnappliedSingleInput: false,
    hasUnappliedBatchInput: false,
    savedSourceUrl: 'https://pool.example.com/ips.txt',
    draftSourceUrl: 'https://pool.example.com/ips.txt',
  })
  assert.equal(cleanRefresh.allowed, true)

  assert.equal(
    evaluateCFPoolSaveGuard({ hasUnappliedSingleInput: true, hasUnappliedBatchInput: false }).allowed,
    false,
  )
  assert.equal(
    evaluateCFPoolSaveGuard({ hasUnappliedSingleInput: false, hasUnappliedBatchInput: true }).allowed,
    false,
  )
  assert.equal(
    evaluateCFPoolSaveGuard({ hasUnappliedSingleInput: false, hasUnappliedBatchInput: false }).allowed,
    true,
  )
})

test('AdminInboundsTab static audit: two tabs only, no ISP ranking/fake speed test, Portal-only notice, no implicit PUT on refresh', () => {
  const src = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/AdminInboundsTab.vue'), 'utf8')
  assert.ok(src.includes('INBOUNDS_TABS'), 'must render tabs from INBOUNDS_TABS')
  assert.ok(src.includes('不会自动修改 Cloudflare DNS'), 'must clarify Portal-only scope without implying DNS/Nginx changes')
  assert.equal(src.includes('三网测速'), false, 'v1 must not include three-ISP speed ranking')
  assert.equal(src.includes('Mbps'), false, 'v1 must not include fake speed metrics')
  assert.ok(src.includes('/api/admin/node-catalog'), 'must integrate node-catalog endpoint')
  assert.ok(src.includes('/api/admin/cf-pool'), 'must integrate cf-pool endpoint')
  assert.ok(src.includes('/api/admin/cf-pool/refresh'), 'must integrate cf-pool refresh endpoint')
  assert.ok(src.includes('hasUnappliedPoolBatchInput'), 'must track unapplied batch address input as dirty')
  assert.ok(src.includes('evaluateCFPoolRefreshGuard('), 'must guard manual refresh against unsaved edits/inputs')
  assert.ok(src.includes('evaluateCFPoolSaveGuard('), 'must guard save against unapplied single/batch inputs')
  const refreshFn = src.slice(src.indexOf('async function onRefreshPool('), src.indexOf('// --- Catalog / Table computed ---'))
  assert.equal(refreshFn.includes('onSavePool('), false, 'onRefreshPool must NEVER implicitly call onSavePool / PUT')
  assert.ok(src.includes('inbounds-summary-strip'), 'must use compact 2x2 mobile summary strip class')
  assert.ok(src.includes('btn-inbound-details-'), 'must provide mobile collapsible details toggle for low-frequency columns')
  assert.ok(src.includes('classifyCFPoolAddressOrigin('), 'must attribute manual vs source pool addresses')
  assert.ok(src.includes('err.status === 409'), 'must explicitly handle 409 source-switch conflict on pool refresh')
  assert.ok(src.includes('pool-projection-pending-banner'), 'must surface projection_pending recovery banner')
  assert.ok(src.includes('shouldShowPoolActionErrorBanner('), 'must deduplicate overlapping pool error banners')
})

test('CF pool attribution, HTTPS-only source URL, projection status normalization, error dedup, and node overrides draft', () => {
  const normalized = normalizeNodeCatalogResponse({
    nodes: [
      {
        inbound_id: 2,
        name: 'US-WS',
        mode: 'cf_pool',
        host: 'ws.example.com',
        port: 443,
        enabled: true,
        ready: true,
        reason: '',
        node_count: 2,
        bindings: [
          {
            inbound_id: 2,
            remark: 'US-WS-01',
            public_host: '198.51.100.11',
            public_port: 443,
            sni: 'ws.example.com',
            ws_host: 'ws.example.com',
            ws_path: '/ws',
            flow: '',
            tls_override: 'tls',
            grpc_user_agent: '',
            grpc_service_name: '',
          },
        ],
      },
    ],
    pool: {
      addresses: ['198.51.100.11', '198.51.100.22'],
      manual_addresses: ['198.51.100.11'],
      source_addresses: ['198.51.100.22'],
      source_url: 'https://trusted.example.com/ips.txt',
      auto_refresh: false,
      interval_hours: 6,
      ref_count: 1,
      projection_pending: true,
      projection_error: '3x-ui 暂不可达',
    },
  })
  assert.deepEqual(normalized.pool.manual_addresses, ['198.51.100.11'])
  assert.deepEqual(normalized.pool.source_addresses, ['198.51.100.22'])
  assert.equal(normalized.pool.projection_pending, true)
  assert.equal(normalized.pool.projection_error, '3x-ui 暂不可达')

  assert.equal(
    classifyCFPoolAddressOrigin('198.51.100.11', normalized.pool.manual_addresses, normalized.pool.source_addresses),
    'manual',
  )
  assert.equal(
    classifyCFPoolAddressOrigin('198.51.100.22', normalized.pool.manual_addresses, normalized.pool.source_addresses),
    'source',
  )
  assert.equal(
    classifyCFPoolAddressOrigin('198.51.100.99', normalized.pool.manual_addresses, normalized.pool.source_addresses),
    'manual',
  )

  // HTTPS-only source URL validation (reject http:// and embedded credentials)
  assert.notEqual(validateSourceURL('http://example.com/ips.txt'), '')
  assert.notEqual(validateSourceURL('https://user:pass@example.com/ips.txt'), '')
  assert.equal(validateSourceURL('https://example.com/ips.txt'), '')

  // Duplicate pool error banner suppression
  assert.equal(shouldShowPoolActionErrorBanner('拉取超时', '拉取超时'), false)
  assert.equal(shouldShowPoolActionErrorBanner('拉取失败：拉取超时', '拉取超时'), false)
  assert.equal(shouldShowPoolActionErrorBanner('地址格式无效', '上次远端拉取超时'), true)

  // buildNodeConfigDraft should NOT copy auto-derived bindings[0].sni into explicit overrides when overrides is absent
  const wsInbound = makeInbound({ id: 2, network: 'ws', security: 'none' })
  const draftNoOverrides = buildNodeConfigDraft(wsInbound, normalized.nodes[0])
  assert.equal(draftNoOverrides.sni, '')
  assert.equal(draftNoOverrides.ws_host, '')
  assert.equal(draftNoOverrides.ws_path, '')

  // Explicit overrides from backend are preserved even if bindings is empty (e.g. disabled inbound)
  const draftWithOverrides = buildNodeConfigDraft(wsInbound, {
    ...normalized.nodes[0],
    enabled: false,
    ready: false,
    bindings: [],
    overrides: { sni: 'custom.example.com', ws_path: '/custom-ws' },
  })
  assert.equal(draftWithOverrides.sni, 'custom.example.com')
  assert.equal(draftWithOverrides.ws_path, '/custom-ws')
})
