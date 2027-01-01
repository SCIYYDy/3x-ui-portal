import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import type { CFPoolConfig, NodeCatalogItem, Plan } from '../src/types.ts'
import {
  buildPlanPreviewSignature,
  buildPlanSubmitPayload,
  computePlanNodePreview,
  computePresetNodeIds,
  deduplicateNodeIds,
  detectPlanBindingMode,
  evaluateOriginalPlanSaveGate,
  extractMigratableNodeIdsFromLegacy,
  extractPlanSyncFailureState,
  formatInboundIdLabels,
  getNodeUnavailableReason,
  isNodeSelectable,
  isPlanLegacyUnmigrated,
  matchesPresetSelection,
  toggleNodeIdSelection,
  validatePlanPreviewResponse,
  validatePlanSave,
  validateSaveAsNewName,
  type PlanDraftFields,
} from '../src/utils/planEditor.ts'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const WEB_SRC_DIR = path.resolve(__dirname, '../src')

const MOCK_POOL: CFPoolConfig = {
  addresses: ['198.51.100.11', '198.51.100.12', '198.51.100.13'],
  source_url: 'https://example.com/cf-ips.txt',
  auto_refresh: false,
  interval_hours: 24,
  ref_count: 2,
}

const MOCK_CATALOG_NODES: NodeCatalogItem[] = [
  {
    inbound_id: 1,
    name: '美国 gRPC',
    mode: 'cf_pool',
    host: 'edge.example.com',
    port: 443,
    enabled: true,
    ready: true,
    reason: '',
    node_count: 3,
    bindings: [
      { inbound_id: 1, remark: '美国 gRPC 01', public_host: '198.51.100.11', public_port: 443, sni: 'edge.example.com', ws_host: '', ws_path: '', flow: '', tls_override: 'tls', grpc_user_agent: '', grpc_service_name: 'grpc-svc' },
      { inbound_id: 1, remark: '美国 gRPC 02', public_host: '198.51.100.12', public_port: 443, sni: 'edge.example.com', ws_host: '', ws_path: '', flow: '', tls_override: 'tls', grpc_user_agent: '', grpc_service_name: 'grpc-svc' },
      { inbound_id: 1, remark: '美国 gRPC 03', public_host: '198.51.100.13', public_port: 443, sni: 'edge.example.com', ws_host: '', ws_path: '', flow: '', tls_override: 'tls', grpc_user_agent: '', grpc_service_name: 'grpc-svc' },
    ],
  },
  {
    inbound_id: 2,
    name: '美国 WS',
    mode: 'cf_pool',
    host: 'edge.example.com',
    port: 443,
    enabled: true,
    ready: true,
    reason: '',
    node_count: 3,
    bindings: [
      { inbound_id: 2, remark: '美国 WS 01', public_host: '198.51.100.11', public_port: 443, sni: 'edge.example.com', ws_host: 'edge.example.com', ws_path: '/ws', flow: '', tls_override: 'tls', grpc_user_agent: '', grpc_service_name: '' },
      { inbound_id: 2, remark: '美国 WS 02', public_host: '198.51.100.12', public_port: 443, sni: 'edge.example.com', ws_host: 'edge.example.com', ws_path: '/ws', flow: '', tls_override: 'tls', grpc_user_agent: '', grpc_service_name: '' },
      { inbound_id: 2, remark: '美国 WS 03', public_host: '198.51.100.13', public_port: 443, sni: 'edge.example.com', ws_host: 'edge.example.com', ws_path: '/ws', flow: '', tls_override: 'tls', grpc_user_agent: '', grpc_service_name: '' },
    ],
  },
  {
    inbound_id: 3,
    name: '美国 XHTTP',
    mode: 'unconfigured',
    host: '',
    port: 0,
    enabled: true,
    ready: false,
    reason: '尚未配置对外接入方式',
    node_count: 0,
    bindings: [],
  },
  {
    inbound_id: 4,
    name: '美国 REALITY',
    mode: 'direct',
    host: '203.0.113.10',
    port: 8443,
    enabled: true,
    ready: true,
    reason: '',
    node_count: 1,
    bindings: [
      { inbound_id: 4, remark: '美国 REALITY', public_host: '203.0.113.10', public_port: 8443, sni: '', ws_host: '', ws_path: '', flow: 'xtls-rprx-vision', tls_override: '', grpc_user_agent: '', grpc_service_name: '' },
    ],
  },
]

test('Plan live node preview accurately computes 6 (pure CF), 7 (mixed), and 1 (pure direct) node combinations', () => {
  // Pure CF: #1 (3) + #2 (3) = 6 nodes
  const cfIds = computePresetNodeIds('cf', MOCK_CATALOG_NODES)
  assert.deepEqual(cfIds, [1, 2])
  const cfPreview = computePlanNodePreview(cfIds, MOCK_CATALOG_NODES, MOCK_POOL)
  assert.equal(cfPreview.totalNodes, 6)
  assert.equal(cfPreview.cfNodes, 6)
  assert.equal(cfPreview.directNodes, 0)
  assert.equal(cfPreview.composition, 'cf_only')
  assert.equal(cfPreview.entries.length, 6)
  assert.equal(matchesPresetSelection(cfIds, 'cf', MOCK_CATALOG_NODES), true)

  // Mixed: #1 (3) + #2 (3) + #4 (1) = 7 nodes
  const mixedIds = computePresetNodeIds('mixed', MOCK_CATALOG_NODES)
  assert.deepEqual(mixedIds, [1, 2, 4])
  const mixedPreview = computePlanNodePreview(mixedIds, MOCK_CATALOG_NODES, MOCK_POOL)
  assert.equal(mixedPreview.totalNodes, 7)
  assert.equal(mixedPreview.cfNodes, 6)
  assert.equal(mixedPreview.directNodes, 1)
  assert.equal(mixedPreview.composition, 'mixed')
  assert.equal(mixedPreview.entries.length, 7)
  assert.equal(matchesPresetSelection(mixedIds, 'mixed', MOCK_CATALOG_NODES), true)

  // Pure direct: #4 (1) = 1 node
  const directIds = computePresetNodeIds('direct', MOCK_CATALOG_NODES)
  assert.deepEqual(directIds, [4])
  const directPreview = computePlanNodePreview(directIds, MOCK_CATALOG_NODES, MOCK_POOL)
  assert.equal(directPreview.totalNodes, 1)
  assert.equal(directPreview.cfNodes, 0)
  assert.equal(directPreview.directNodes, 1)
  assert.equal(directPreview.composition, 'direct_only')
  assert.equal(directPreview.entries.length, 1)
  assert.equal(matchesPresetSelection(directIds, 'direct', MOCK_CATALOG_NODES), true)
})

test('Node selection enforces max once per inbound and prevents selecting unconfigured/unavailable nodes', () => {
  assert.deepEqual(deduplicateNodeIds([1, 2, 1, 4, 2, 0, -1]), [1, 2, 4])

  const unconfigured = MOCK_CATALOG_NODES[2]
  assert.equal(isNodeSelectable(unconfigured), false)
  assert.equal(getNodeUnavailableReason(unconfigured), '尚未配置对外接入方式')

  // Trying to select unconfigured node leaves selection unchanged
  assert.deepEqual(toggleNodeIdSelection([1], unconfigured), [1])
  // Unchecking an already-present unavailable node is allowed
  assert.deepEqual(toggleNodeIdSelection([1, 3], unconfigured), [1])
  // Checking a valid node adds it once; clicking again removes it
  const reality = MOCK_CATALOG_NODES[3]
  assert.deepEqual(toggleNodeIdSelection([1], reality), [1, 4])
  assert.deepEqual(toggleNodeIdSelection([1, 4], reality), [1])
})

test('Legacy unmigrated plans preserve inbound_bindings untouched unless explicitly migrated', () => {
  const legacyPlan: Plan = {
    id: 10,
    name: '历史套餐',
    description: '旧版自定义入口',
    traffic_limit_gb: 200,
    traffic_rate: 1.2,
    valid_days: 30,
    device_limit: 3,
    reset_cycle: 'monthly',
    inbound_bindings: [
      {
        inbound_id: 1,
        remark: 'Legacy-Custom-01',
        public_host: '198.51.100.88',
        public_port: 443,
        sni: 'legacy.example.com',
        ws_host: '',
        ws_path: '',
        flow: '',
        tls_override: 'tls',
        grpc_user_agent: '',
        grpc_service_name: 'legacy-grpc',
      },
      {
        inbound_id: 3,
        remark: 'Legacy-Unconfigured-XHTTP',
        public_host: '198.51.100.89',
        public_port: 443,
        sni: 'legacy.example.com',
        ws_host: 'legacy.example.com',
        ws_path: '/xhttp',
        flow: '',
        tls_override: 'tls',
        grpc_user_agent: '',
        grpc_service_name: '',
      },
    ],
  }

  assert.equal(detectPlanBindingMode(legacyPlan), 'legacy')
  assert.equal(isPlanLegacyUnmigrated(legacyPlan), true)

  const legacyDraft: PlanDraftFields = {
    name: legacyPlan.name,
    description: legacyPlan.description,
    traffic_limit_gb: 150, // edited quota
    traffic_rate: 1.2,
    valid_days: 30,
    device_limit: 5, // edited device limit
    reset_cycle: 'monthly',
    binding_mode: 'legacy',
    node_ids: [],
    legacy_bindings: legacyPlan.inbound_bindings,
  }

  // Submitting in legacy mode keeps inbound_bindings and omits node_ids
  const legacyPayload = buildPlanSubmitPayload(legacyDraft)
  assert.equal(legacyPayload.node_ids, undefined)
  assert.equal(legacyPayload.inbound_bindings?.length, 2)
  assert.equal(legacyPayload.inbound_bindings?.[0].public_host, '198.51.100.88')
  assert.equal(validatePlanSave(legacyDraft, '1.2', MOCK_CATALOG_NODES).valid, true)

  // Explicit migration helper separates ready vs unready legacy IDs
  const mig = extractMigratableNodeIdsFromLegacy(legacyPlan.inbound_bindings, MOCK_CATALOG_NODES)
  assert.deepEqual(mig.matchedIds, [1])
  assert.deepEqual(mig.unmatchedIds, [3])

  // Submitting in node mode sends node_ids and omits inbound_bindings
  const nodeDraft: PlanDraftFields = {
    ...legacyDraft,
    binding_mode: 'nodes',
    node_ids: [1, 2, 4],
    legacy_bindings: [],
  }
  const nodePayload = buildPlanSubmitPayload(nodeDraft)
  assert.deepEqual(nodePayload.node_ids, [1, 2, 4])
  assert.equal(nodePayload.inbound_bindings, undefined)
})

test('Save-as-new name validation requires a distinct, non-colliding new name', () => {
  const existing = [
    { id: 1, name: '标准套餐' },
    { id: 2, name: '旗舰套餐' },
  ]
  assert.notEqual(validateSaveAsNewName('', '标准套餐', existing), '')
  assert.notEqual(validateSaveAsNewName('标准套餐', '标准套餐', existing), '')
  assert.notEqual(validateSaveAsNewName(' 旗舰套餐 ', '标准套餐', existing), '')
  assert.equal(validateSaveAsNewName('标准套餐 - 新版', '标准套餐', existing), '')
})

test('Plan save validation blocks empty node list, unready selected nodes, and invalid traffic rates', () => {
  const base: PlanDraftFields = {
    name: '测试套餐',
    description: '',
    traffic_limit_gb: 100,
    traffic_rate: 1,
    valid_days: 30,
    device_limit: 3,
    reset_cycle: 'monthly',
    binding_mode: 'nodes',
    node_ids: [],
    legacy_bindings: [],
  }
  assert.equal(validatePlanSave(base, '1.0', MOCK_CATALOG_NODES).valid, false)
  assert.equal(validatePlanSave({ ...base, node_ids: [3] }, '1.0', MOCK_CATALOG_NODES).valid, false)
  assert.equal(validatePlanSave({ ...base, node_ids: [1, 99] }, '1.0', MOCK_CATALOG_NODES).valid, false)
  assert.equal(validatePlanSave({ ...base, node_ids: [1, 4] }, '21', MOCK_CATALOG_NODES).valid, false)
  assert.equal(validatePlanSave({ ...base, node_ids: [1, 4] }, '1.25', MOCK_CATALOG_NODES).valid, false)
  assert.equal(validatePlanSave({ ...base, node_ids: [1, 4] }, '1.5', MOCK_CATALOG_NODES).valid, true)

  assert.deepEqual(formatInboundIdLabels([1, 4, 99], MOCK_CATALOG_NODES), [
    '#1 美国 gRPC',
    '#4 美国 REALITY',
    '#99',
  ])
})

test('validatePlanPreviewResponse rejects incomplete or malformed preview payloads', () => {
  const validPayload = {
    affected_users: 12,
    over_quota_users: 3,
    added_inbound_ids: [4],
    removed_inbound_ids: [2],
    warnings: ['3 位成员已超额'],
  }
  const ok = validatePlanPreviewResponse(validPayload)
  assert.equal(ok.valid, true)
  assert.deepEqual(ok.data, validPayload)

  for (const bad of [
    null,
    undefined,
    [],
    {},
    { affected_users: 12 }, // missing over_quota_users & arrays
    { affected_users: '12', over_quota_users: 0, added_inbound_ids: [], removed_inbound_ids: [], warnings: [] },
    { affected_users: -1, over_quota_users: 0, added_inbound_ids: [], removed_inbound_ids: [], warnings: [] },
    { affected_users: 12, over_quota_users: 1.5, added_inbound_ids: [], removed_inbound_ids: [], warnings: [] },
    { affected_users: 12, over_quota_users: 0, added_inbound_ids: null, removed_inbound_ids: [], warnings: [] },
    { affected_users: 12, over_quota_users: 0, added_inbound_ids: [0], removed_inbound_ids: [], warnings: [] },
    { affected_users: 12, over_quota_users: 0, added_inbound_ids: [], removed_inbound_ids: [], warnings: [123] },
  ]) {
    const res = validatePlanPreviewResponse(bad)
    assert.equal(res.valid, false, `expected invalid for ${JSON.stringify(bad)}`)
    assert.equal(res.data, null)
    assert.ok(res.error.length > 0)
  }
})

test('evaluateOriginalPlanSaveGate enforces preview match for original edits while never blocking create mode', () => {
  const draftA: PlanDraftFields = {
    name: '标准套餐',
    description: '',
    traffic_limit_gb: 100,
    traffic_rate: 1,
    valid_days: 30,
    device_limit: 3,
    reset_cycle: 'monthly',
    binding_mode: 'nodes',
    node_ids: [1, 2],
    legacy_bindings: [],
  }
  const sigA = buildPlanPreviewSignature(1, buildPlanSubmitPayload(draftA))
  const sigB = buildPlanPreviewSignature(1, buildPlanSubmitPayload({ ...draftA, traffic_limit_gb: 50 }))
  const sigPlan2 = buildPlanPreviewSignature(2, buildPlanSubmitPayload(draftA))
  assert.notEqual(sigA, sigB)
  assert.notEqual(sigA, sigPlan2)

  const validData = {
    affected_users: 5,
    over_quota_users: 0,
    added_inbound_ids: [],
    removed_inbound_ids: [],
    warnings: [],
  }

  // Create mode is never blocked by preview failure/pending
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: null,
      saveAsNewOpen: false,
      createdWithoutId: false,
      previewPending: true,
      previewLoading: true,
      previewError: '502',
      previewData: null,
      previewMatchedSignature: '',
      currentSignature: '',
    }).allowed,
    true,
  )

  // Save-as-new mode blocks original PUT unconditionally
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: 1,
      saveAsNewOpen: true,
      createdWithoutId: false,
      previewPending: false,
      previewLoading: false,
      previewError: '',
      previewData: validData,
      previewMatchedSignature: sigA,
      currentSignature: sigA,
    }).allowed,
    false,
  )

  // Created without reliable ID blocks PUT even if editingId were set
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: 1,
      saveAsNewOpen: false,
      createdWithoutId: true,
      previewPending: false,
      previewLoading: false,
      previewError: '',
      previewData: validData,
      previewMatchedSignature: sigA,
      currentSignature: sigA,
    }).allowed,
    false,
  )

  // Debounce pending / in-flight loading blocks PUT
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: 1,
      saveAsNewOpen: false,
      createdWithoutId: false,
      previewPending: true,
      previewLoading: false,
      previewError: '',
      previewData: null,
      previewMatchedSignature: '',
      currentSignature: sigA,
    }).allowed,
    false,
  )
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: 1,
      saveAsNewOpen: false,
      createdWithoutId: false,
      previewPending: false,
      previewLoading: true,
      previewError: '',
      previewData: null,
      previewMatchedSignature: '',
      currentSignature: sigA,
    }).allowed,
    false,
  )

  // Preview error blocks PUT
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: 1,
      saveAsNewOpen: false,
      createdWithoutId: false,
      previewPending: false,
      previewLoading: false,
      previewError: '上游超时',
      previewData: null,
      previewMatchedSignature: '',
      currentSignature: sigA,
    }).allowed,
    false,
  )

  // Stale signature (previous draft or previous plan) blocks PUT
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: 1,
      saveAsNewOpen: false,
      createdWithoutId: false,
      previewPending: false,
      previewLoading: false,
      previewError: '',
      previewData: validData,
      previewMatchedSignature: sigA,
      currentSignature: sigB,
    }).allowed,
    false,
  )

  // Exact match allows PUT
  assert.equal(
    evaluateOriginalPlanSaveGate({
      editingId: 1,
      saveAsNewOpen: false,
      createdWithoutId: false,
      previewPending: false,
      previewLoading: false,
      previewError: '',
      previewData: validData,
      previewMatchedSignature: sigA,
      currentSignature: sigA,
    }).allowed,
    true,
  )
})

test('AdminPlansTab static audit: hides legacy manual binding form, enforces preview/sync/save-as-new isolation', () => {
  const src = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/AdminPlansTab.vue'), 'utf8')
  assert.equal(src.includes('手动添加入口行'), false, 'must not expose legacy manual entry row form')
  assert.equal(src.includes('批量添加 CF 入口'), false, 'must not expose legacy batch CF input in plan modal')
  assert.ok(src.includes('保存并同步'), 'must show explicit Save & Sync action')
  assert.ok(src.includes('另存为新套餐'), 'must show explicit Save As New Plan action')
  assert.ok(src.includes('@submit.prevent="onFormSubmit"'), 'form submit must dispatch through onFormSubmit guard')
  assert.ok(src.includes('if (saveAsNewOpen.value) return'), 'onSave must refuse original PUT while in save-as-new mode')
  assert.ok(src.includes('/api/admin/plans/${targetId}/preview'), 'must call plan preview endpoint')
  assert.ok(src.includes('validatePlanPreviewResponse(res, converting.value)'), 'must strictly validate preview payload completeness')
  assert.ok(src.includes('evaluateOriginalPlanSaveGate('), 'must gate original PUT against matched preview')
  assert.ok(src.includes('apiPost<{ plan?: Plan }>(\'/api/admin/plans\', payload)'), 'save-as-new must POST to /api/admin/plans')
  assert.ok(src.includes('createdId !== sourceEditingId'), 'save-as-new must reject returning the original plan ID')
  assert.ok(src.includes('plan-legacy-preserved-box'), 'must render legacy preservation notice for unmigrated plans')
  assert.equal(src.includes('（POST）'), false, 'visible UI copy must not expose raw HTTP verb POST')
  assert.equal(src.includes('btn-exit-save-as-new'), false, 'save-as-new mode must not render duplicate exit buttons')
  assert.ok(src.includes('btn-footer-exit-save-as-new'), 'save-as-new mode must keep a single clear exit button')
  assert.ok(src.includes('extractPlanSyncFailureState('), 'must extract sync failure progress and retryability')
  assert.ok(src.includes('syncFailure.canDirectRetry'), 'direct retry button must be strictly gated on sync.retryable === true')
  assert.ok(src.includes('plan-checkpoint-error-alert'), 'checkpoint anomaly must render an explicit verification alert')
})

test('extractPlanSyncFailureState allows direct retry ONLY when sync.retryable === true and flags checkpoint anomalies', () => {
  // Retryable 502 partial failure
  const retryable = extractPlanSyncFailureState({
    status: 502,
    message: '同步绑定成员失败',
    data: {
      error: '同步绑定成员失败（已同步 2/3）',
      sync: {
        status: 'partial_failure',
        retryable: true,
        affected_users: 3,
        synced_users: 2,
        failed_users: 1,
        pending_users: 0,
        failures: [{ user_id: 9, username: 'bob', error: '3x-ui 500' }],
      },
    },
  })
  assert.ok(retryable)
  assert.equal(retryable.canDirectRetry, true)
  assert.equal(retryable.isCheckpointAnomaly, false)
  assert.equal(retryable.syncedUsers, 2)
  assert.equal(retryable.failedUsers, 1)
  assert.equal(retryable.failures.length, 1)

  // Non-retryable 500 checkpoint anomaly (retryable: false + checkpoint_error)
  const cpErr = extractPlanSyncFailureState({
    status: 500,
    message: '检查点失败',
    data: {
      error: '本地数据库检查点写入异常',
      sync: {
        status: 'partial_failure',
        retryable: false,
        checkpoint_error: 'disk full',
        affected_users: 3,
        synced_users: 1,
        failed_users: 1,
        pending_users: 1,
      },
    },
  })
  assert.ok(cpErr)
  assert.equal(cpErr.canDirectRetry, false)
  assert.equal(cpErr.isCheckpointAnomaly, true)
  assert.equal(cpErr.checkpointError, 'disk full')

  // Omitted retryable must NOT allow direct retry
  const omitted = extractPlanSyncFailureState({
    status: 500,
    message: 'db error',
    data: {
      sync: {
        status: 'failed',
        affected_users: 2,
        synced_users: 0,
        failed_users: 1,
        pending_users: 1,
      },
    },
  })
  assert.ok(omitted)
  assert.equal(omitted.canDirectRetry, false)
  assert.equal(omitted.isCheckpointAnomaly, true)

  // Plain non-sync error returns null
  assert.equal(extractPlanSyncFailureState({ status: 400, message: 'bad request' }), null)
})
