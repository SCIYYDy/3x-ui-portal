<template>
  <div class="pool-page">
    <section class="card">
      <div class="pool-head">
        <h3>全局业务域名</h3>
        <button class="btn btn-sm" :disabled="busy" @click="reload()">刷新状态</button>
      </div>
      <p class="form-hint">使用继承设置的 CF 节点共用此域名作为回源 Host 和 SNI。</p>
      <form class="pool-line" @submit.prevent="preview({ action: 'default_domain', default_cf_domain: domain.trim() })">
        <input v-model="domain" aria-label="全局业务域名" class="input mono" placeholder="edge.example.com" :disabled="!pool || applying" />
        <button class="btn" :disabled="!canPreview || !domainDirty">预览域名变更</button>
      </form>
    </section>

    <section class="card">
      <div class="pool-head">
        <h3>导入地址</h3>
        <div class="pool-modes" aria-label="导入方式" role="group">
          <button v-for="option in modes" :key="option.value" :aria-pressed="mode === option.value"
            :disabled="applying" @click="mode = option.value">{{ option.label }}</button>
        </div>
      </div>
      <template v-if="mode === 'manual'">
        <label for="pool-input" class="form-label">手动地址</label>
        <textarea id="pool-input" v-model="manual" class="input mono" rows="3" :disabled="applying"
          placeholder="每行一个 IPv4、IPv6 或域名，可一次粘贴多行" />
        <div class="pool-foot">
          <span class="form-hint">重复项自动合并，预览后确认生效。</span>
          <button class="btn btn-primary" :disabled="!canPreview || !manual.trim()" @click="preview({ action: 'add', addresses_text: manual })">预览导入</button>
        </div>
      </template>
      <template v-else>
        <label for="pool-url" class="form-label">可信 HTTPS 来源</label>
        <input id="pool-url" v-model="url" class="input mono" type="url" :disabled="!pool || applying" placeholder="https://feeds.example.com/list.txt" />
        <div class="pool-line schedule">
          <label><input v-model="auto" type="checkbox" :disabled="!pool || applying" /> 定时刷新</label>
          <label v-if="auto">每 <input v-model.number="hours" class="input mono" type="number" min="1" max="168" :disabled="applying" /> 小时</label>
          <span v-if="pool?.last_success_at" class="form-hint">上次成功 {{ formatDate(pool.last_success_at) }}</span>
        </div>
        <p class="form-hint">拉取失败保留上次有效地址。成功后，成员下次刷新订阅时使用新列表。</p>
        <div class="pool-actions">
          <button v-if="sourceDirty" class="btn" :disabled="!canPreview" @click="sourcePreview('source')">{{ stoppingSchedule ? '预览停用定时刷新' : '仅预览来源设置' }}</button>
          <button class="btn btn-primary" :disabled="!canPreview || !url.trim()" @click="sourcePreview('refresh')">预览来源导入</button>
        </div>
      </template>
    </section>

    <div v-if="error" class="banner banner-danger pool-message" role="alert">{{ error }}</div>
    <PoolAddressDiff v-if="errorDiff" :diff="errorDiff" />
    <div v-if="pool?.last_error && pool.last_error !== error" class="banner banner-warning pool-message">上次拉取失败，保留有效地址。{{ pool.last_error }}</div>
    <div v-if="pool?.projection_pending" class="banner banner-warning pool-message" data-testid="pool-projection-pending-banner">
      套餐节点映射待恢复。{{ pool.projection_error || '后台将重试，请稍后刷新状态。' }}
    </div>
    <p v-if="previewing || status" class="form-hint" role="status">{{ previewing ? '正在计算变更影响…' : status }}</p>

    <section class="card">
      <div class="pool-head">
        <h3>地址列表 <span class="badge badge-success">已启用 {{ pool?.addresses.length ?? '—' }} / 共 {{ pool ? listedEntries.length : '—' }} 条</span></h3>
        <input v-if="(pool?.entries.length || 0) > 0" v-model="filter" aria-label="筛选地址" placeholder="筛选地址" class="input pool-filter" />
      </div>
      <div v-for="entry in visibleEntries" :key="entry.address" class="address-row">
        <div class="address-meta">
          <strong class="mono">{{ entry.address }}</strong>
          <small>{{ entry.manual && entry.source ? '手动、来源' : entry.manual ? '手动' : '来源' }} · {{ entry.enabled ? '已启用' : '已停用' }}</small>
        </div>
        <div class="pool-actions">
          <button class="btn btn-sm" :disabled="!canPreview || isLast(entry)" @click="preview({ action: 'toggle', address: entry.address, enabled: !entry.enabled })">{{ entry.enabled ? '停用' : '启用' }}</button>
          <button class="btn btn-soft-danger btn-sm" :disabled="!canPreview || isLast(entry)" @click="preview({ action: 'delete', address: entry.address })">删除</button>
        </div>
      </div>
      <p v-if="!visibleEntries.length" class="form-hint">{{ filter ? '没有匹配的地址' : pool ? '暂无地址，请从上方导入。' : '正在读取地址池…' }}</p>
      <p v-if="pool && (pool.ref_count > 0 || (pool.plan_ref_count || 0) > 0) && pool.addresses.length === 1" class="form-hint">此池仍被引用，请至少保留一个启用地址。</p>
      <details v-if="deletedEntries.length" class="sub-fallback-details pool-details">
        <summary>已删除 · {{ deletedEntries.length }}</summary>
        <p class="form-hint">已删除的地址会在后续导入时跳过。恢复后将作为手动地址启用。</p>
        <div v-for="entry in deletedEntries" :key="entry.address" class="address-row">
          <span class="mono">{{ entry.address }}</span>
          <button class="btn btn-sm" :disabled="!canPreview" @click="preview({ action: 'restore', address: entry.address })">恢复地址</button>
        </div>
      </details>
      <details v-if="pool" class="sub-fallback-details pool-details">
        <summary>引用详情 · {{ pool.ref_count }} 条入站 · {{ pool.plan_ref_count || 0 }} 个套餐</summary>
        <div v-for="node in linkedNodes" :key="node.inbound_id" class="address-row">
          <span>{{ node.name }} <small>#{{ node.inbound_id }}</small></span>
          <span class="mono">{{ node.node_count }} 个节点</span>
        </div>
        <div v-for="plan in pool.referenced_plans" :key="plan.id" class="address-row"><span>{{ plan.name }} <small>#{{ plan.id }}</small></span><span>引用套餐</span></div>
        <p class="form-hint">转换中的套餐仅对已采用新版节点的成员联动。更改生效后，成员下次刷新订阅时取得最新节点。</p>
      </details>
    </section>

    <PanelModal :visible="!!pending" :busy="applying" :title="pending ? poolActionLabel(pending.change) : '预览变更'" test-id="pool-preview" @close="invalidatePreview">
      <div v-if="pending" class="preview-body">
        <p v-if="'address' in pending.change" class="mono">{{ pending.change.address }}</p>
        <p v-if="pending.change.action === 'default_domain'" class="mono">{{ pool?.default_cf_domain || '未设置' }} → {{ pending.result.pool.default_cf_domain || '未设置' }}</p>
        <p v-if="['refresh', 'source'].includes(pending.change.action)">
          {{ pending.result.pool.source_url || '清除来源' }} · {{ pending.result.pool.auto_refresh ? '每 ' + pending.result.pool.interval_hours + ' 小时刷新' : '手动刷新' }}
        </p>
        <PoolAddressDiff :diff="pending.result.diff" />
        <div><strong>影响 {{ pending.result.affected_inbounds }} 条入站、{{ pending.result.affected_plans }} 个套餐</strong></div>
        <div v-for="plan in pending.result.plans" :key="plan.plan_id" class="address-row">
          <span>{{ plan.name }} <small>#{{ plan.plan_id }}</small></span>
          <div>
            <div v-if="!plan.total_members || plan.published_affected">{{ plan.total_members ? '已发布套餐 · ' : '' }}{{ plan.before_nodes }} → {{ plan.after_nodes }} 个节点{{ plan.before_nodes === plan.after_nodes ? '（连接参数变更）' : '' }}</div>
            <div v-else>已发布套餐保留原配置<span v-if="plan.published_before_nodes != null"> · {{ plan.published_before_nodes }} 个节点</span></div>
            <div v-for="(group, i) in plan.member_groups" :key="i">{{ group.members }} / {{ plan.total_members }} 名成员 · {{ group.before_nodes }} → {{ group.after_nodes }} 个节点{{ group.before_nodes === group.after_nodes ? '（连接参数变更）' : '' }}</div>
          </div>
        </div>
        <p v-if="pending.change.action === 'source'" class="form-hint">确认后更新来源设置，当前 {{ pool?.addresses.length }} 个生效地址保留。</p>
        <p v-else class="form-hint">确认后立即生效，成员下次刷新订阅时取得最新节点。</p>
        <div class="pool-actions"><button class="btn btn-primary" :disabled="applying" @click="apply">{{ applying ? '应用中…' : '确认生效' }}</button></div>
      </div>
    </PanelModal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ApiError, apiGet, apiPost } from '../../api/client'
import type { CFPoolEntry, NodeCatalogItem } from '../../types'
import { formatDate } from '../../utils/format'
import { buildSourceChange, checkPoolPreview, enabledEntriesFirst, isPoolDiff, poolActionLabel, protectLastAddress, readPoolSnapshot, rebaseField, type PoolAction, type PoolDiff, type PoolPreview, type PoolSnapshot } from '../../utils/cfPool'
import PanelModal from '../PanelModal.vue'
import PoolAddressDiff from './PoolAddressDiff.vue'

const props = defineProps<{ active: boolean; nodes: NodeCatalogItem[] }>()
const emit = defineEmits<{ changed: [pool: PoolSnapshot]; dirty: [value: boolean] }>()
const modes = [{ value: 'manual', label: '手动添加' }, { value: 'https', label: '可信 HTTPS' }] as const
const mode = ref<'manual' | 'https'>('manual')
const pool = ref<PoolSnapshot>()
const manual = ref('')
const domain = ref('')
const url = ref('')
const auto = ref(false)
const hours = ref(6)
const filter = ref('')
const pending = ref<{ change: PoolAction; result: PoolPreview }>()
const error = ref('')
const errorDiff = ref<PoolDiff>()
const status = ref('')
const reading = ref(false)
const previewing = ref(false)
const applying = ref(false)
const fresh = ref(false)
let readSeq = 0
let previewSeq = 0
let mounted = true
const busy = computed(() => reading.value || previewing.value || applying.value)
const canPreview = computed(() => props.active && fresh.value && !!pool.value && !busy.value && !pending.value)
const domainDirty = computed(() => domain.value !== (pool.value?.default_cf_domain || ''))
const sourceDirty = computed(() => url.value !== (pool.value?.source_url || '') ||
  auto.value !== (pool.value?.auto_refresh || false) || hours.value !== (pool.value?.interval_hours || 6))
const stoppingSchedule = computed(() => pool.value?.auto_refresh === true && !auto.value)
const listedEntries = computed(() => (pool.value?.entries || []).filter(e => !e.deleted))
const visibleEntries = computed(() => enabledEntriesFirst(listedEntries.value.filter(e => e.address.toLowerCase().includes(filter.value.trim().toLowerCase()))))
const deletedEntries = computed(() => (pool.value?.entries || []).filter(e => e.deleted))
const linkedNodes = computed(() => props.nodes.filter(n => n.mode === 'cf_pool'))
const isLast = (entry: CFPoolEntry) => !!pool.value && protectLastAddress(pool.value, entry)

watch(() => !!manual.value.trim() || domainDirty.value || sourceDirty.value, val => emit('dirty', val))
function invalidatePreview() {
  ++previewSeq
  pending.value = undefined
  previewing.value = false
}
watch([manual, domain, url, auto, hours, mode], () => {
  invalidatePreview()
  error.value = ''
  errorDiff.value = undefined
  status.value = ''
}, { flush: 'sync' })

function acceptPool(next: PoolSnapshot) {
  const old = pool.value
  domain.value = rebaseField(domain.value, old?.default_cf_domain || '', next.default_cf_domain || '')
  url.value = rebaseField(url.value, old?.source_url || '', next.source_url || '')
  auto.value = rebaseField(auto.value, old?.auto_refresh || false, next.auto_refresh)
  hours.value = rebaseField(hours.value, old?.interval_hours || 6, next.interval_hours || 6)
  pool.value = next
  fresh.value = true
}

async function reload() {
  const seq = ++readSeq
  invalidatePreview()
  error.value = ''
  errorDiff.value = undefined
  status.value = ''
  fresh.value = false
  reading.value = true
  try {
    const result = await apiGet<{ pool: PoolSnapshot }>('/api/admin/cf-pool')
    if (mounted && seq === readSeq) acceptPool(readPoolSnapshot(result.pool))
  } catch (e) {
    if (mounted && seq === readSeq) error.value = e instanceof Error ? e.message : '读取地址池失败'
  } finally {
    if (seq === readSeq) reading.value = false
  }
}

watch(() => props.active, active => {
  invalidatePreview()
  if (active && !applying.value) void reload()
  else { ++readSeq; reading.value = false }
}, { immediate: true })
onBeforeUnmount(() => { mounted = false; ++readSeq; invalidatePreview() })

function sourcePreview(action: 'source' | 'refresh') {
  try {
    const change = buildSourceChange(action, {
      source_url: url.value, auto_refresh: auto.value, interval_hours: hours.value,
    }, !!pool.value?.auto_refresh)
    void preview(change)
  } catch (e) {
    error.value = e instanceof Error ? e.message : '来源设置无效'
    errorDiff.value = undefined
  }
}

async function preview(change: PoolAction) {
  if (!canPreview.value || !pool.value) return
  const seq = ++previewSeq
  const revision = pool.value.revision
  error.value = ''
  errorDiff.value = undefined
  status.value = ''
  previewing.value = true
  try {
    const result = await apiPost<PoolPreview>('/api/admin/cf-pool/preview', { ...change, revision })
    if (seq !== previewSeq) return
    checkPoolPreview(result, revision)
    pending.value = { change, result }
  } catch (e) {
    if (seq !== previewSeq) return
    if (e instanceof ApiError && e.status === 409) {
      await reload()
      if (mounted && props.active) status.value = '请核对最新状态并重新预览，草稿已保留。'
    }
    if (!mounted || !props.active) return
    error.value = e instanceof Error ? e.message : '预览失败'
    if (e instanceof ApiError && isPoolDiff(e.data?.diff)) errorDiff.value = e.data.diff
  } finally {
    if (seq === previewSeq) previewing.value = false
  }
}

async function apply() {
  const snapshot = pending.value
  if (!snapshot || applying.value || !props.active) return
  applying.value = true
  try {
    const result = await apiPost<{ pool: PoolSnapshot }>('/api/admin/cf-pool/apply', { preview_id: snapshot.result.preview_id })
    if (!mounted) return
    const next = readPoolSnapshot(result.pool)
    if (snapshot.change.action === 'add' && manual.value === snapshot.change.addresses_text) manual.value = ''
    if (snapshot.change.action === 'default_domain') domain.value = next.default_cf_domain || ''
    if (snapshot.change.action === 'source' || snapshot.change.action === 'refresh') {
      if (snapshot.change.source_url !== undefined) url.value = next.source_url || ''
      if (snapshot.change.auto_refresh !== undefined) auto.value = next.auto_refresh
      if (snapshot.change.interval_hours !== undefined) hours.value = next.interval_hours
    }
    acceptPool(next)
    pending.value = undefined
    status.value = snapshot.change.action === 'source'
      ? `来源设置已更新，当前 ${next.addresses.length} 个地址继续生效。`
      : '已生效，成员下次刷新订阅时取得最新节点。'
    emit('changed', next)
  } catch (e) {
    if (!mounted) return
    await reload()
    error.value = (e instanceof Error ? e.message : '确认失败') + '。草稿已保留，请核对当前状态后重新预览。'
  } finally {
    applying.value = false
  }
}
</script>

<style scoped>
.pool-page, .preview-body { display: grid; gap: 12px; min-width: 0; }
.pool-page .card { margin: 0; min-width: 0; padding: 16px 18px; }
.pool-page h3 { margin: 0; font-size: 15px; }
.pool-head, .pool-line, .pool-foot, .address-row, .pool-actions, .schedule label { display: flex; align-items: center; gap: 8px; }
.pool-head, .pool-foot, .address-row { justify-content: space-between; }
.pool-head { margin-bottom: 8px; flex-wrap: wrap; }
.pool-line .input { flex: 1; min-width: 0; }
.pool-page .form-hint, .preview-body p { margin: 6px 0; }
.pool-page textarea { height: auto; min-height: 64px; resize: vertical; }
.pool-modes { display: inline-flex; border: 1px solid var(--border); background: var(--surface-subtle); border-radius: 7px; padding: 2px; }
.pool-modes button { background: transparent; color: var(--text-secondary); border: 0; padding: 5px 10px; border-radius: 5px; cursor: pointer; font: inherit; font-size: 13px; }
.pool-modes button[aria-pressed=true] { background: var(--primary-soft); color: var(--primary); font-weight: 600; }
.pool-actions { justify-content: flex-end; flex-wrap: wrap; }
.schedule { flex-wrap: wrap; margin-top: 8px; font-size: 13px; }
.schedule .input { width: 58px; }
.pool-filter { width: 145px; max-width: 100%; }
.address-row { border-top: 1px solid var(--border-subtle); padding: 7px 0; font-size: 13px; overflow-wrap: anywhere; }
.address-meta { display: grid; gap: 2px; min-width: 0; }
.address-row small { color: var(--text-muted); }
.address-row .pool-actions, .pool-foot .btn { flex: none; }
.pool-details { margin-top: 9px; }
.pool-message, .preview-body { overflow-wrap: anywhere; }
@media (max-width: 600px) {
  .pool-page .card { padding: 12px; }
  .pool-line:not(.schedule) { align-items: stretch; flex-direction: column; }
  .pool-line .input { flex: auto; }
  .pool-line .btn { align-self: flex-end; }
}
</style>
