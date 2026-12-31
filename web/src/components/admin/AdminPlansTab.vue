<template>
  <div>
    <!-- 顶部紧凑统计摘要卡 -->
    <div class="summary-strip cols-3">
      <div class="summary-item">
        <div class="summary-label">套餐总数</div>
        <div class="summary-value">{{ plans.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">累计绑定入口</div>
        <div class="summary-value">{{ planStats.totalBindings }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">启用自动重置</div>
        <div class="summary-value">{{ planStats.autoResetCount }}</div>
      </div>
    </div>

    <!-- 主表格卡片 -->
    <div class="card">
      <div class="table-toolbar">
        <div class="table-toolbar-left">
          <button class="btn btn-primary" @click="openCreate">+ 新建套餐</button>
          <div class="search-input-wrap">
            <span class="search-input-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="11" cy="11" r="8" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
            </span>
            <input v-model="keyword" class="input search-input" placeholder="搜索套餐名称..." />
          </div>
        </div>
      </div>

      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>名称</th>
              <th>流量上限</th>
              <th>流量倍率</th>
              <th>有效天数</th>
              <th>设备数</th>
              <th>重置周期</th>
              <th>绑定入口数</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in filteredPlans" :key="p.id">
              <td>
                <strong>{{ p.name }}</strong>
                <div v-if="p.description" class="form-hint" style="margin: 0;">{{ p.description }}</div>
              </td>
              <td>
                <span class="badge badge-purple mono">{{ p.traffic_limit_gb > 0 ? `${p.traffic_limit_gb} GB` : '不限' }}</span>
              </td>
              <td>
                <span class="badge mono" :class="(p.traffic_rate ?? 1) > 1 ? 'badge-warning' : 'badge-muted'">
                  {{ formatRate(p.traffic_rate) }}
                </span>
              </td>
              <td>
                <span class="badge badge-purple">{{ p.valid_days > 0 ? `${p.valid_days} 天` : '长期' }}</span>
              </td>
              <td class="mono">{{ p.device_limit > 0 ? `${p.device_limit} 台` : '不限' }}</td>
              <td>
                <span class="badge badge-info">{{ resetCycleLabel(p.reset_cycle) }}</span>
              </td>
              <td>
                <span class="badge badge-success">{{ p.inbound_bindings?.length || 0 }} 个</span>
              </td>
              <td>
                <div class="btn-group">
                  <button class="btn btn-sm" @click="openEdit(p)">编辑</button>
                  <button class="btn btn-soft-danger btn-sm" @click="onDelete(p)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="filteredPlans.length === 0">
              <td colspan="8" style="text-align: center; color: var(--text-muted);">暂无套餐，请点击左上角「+ 新建套餐」。</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 新建/编辑套餐弹窗 -->
    <PanelModal
      :visible="showModal"
      :title="editingId ? `编辑套餐 #${editingId}` : '新建无金额套餐'"
      :dirty="isFormDirty"
      :busy="saving"
      :saved-message="savedMessage"
      box-class="wide"
      test-id="admin-plan-form-modal"
      @close="closeModal"
    >
      <form novalidate @submit.prevent="onSave">
        <fieldset :disabled="saving || createdWithoutId" class="panel-form-fieldset">
          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">套餐名称</label>
              <input v-model="draft.name" class="input" required placeholder="例如：研发团队标准版" />
            </div>
            <div class="form-group">
              <label class="form-label">重置周期</label>
              <select v-model="draft.reset_cycle" class="select">
                <option value="monthly">每月 1 日自动重置</option>
                <option value="every_30d">每 30 天自动重置</option>
                <option value="none">不自动重置</option>
              </select>
            </div>
          </div>

          <div class="grid-4">
            <div class="form-group">
              <label class="form-label">流量上限 GB（0 表示不限）</label>
              <input v-model.number="draft.traffic_limit_gb" type="number" min="0" step="0.5" class="input" />
            </div>
            <div class="form-group">
              <label class="form-label">流量倍率（1.0–20.0）</label>
              <input
                v-model="trafficRateInput"
                type="text"
                inputmode="decimal"
                placeholder="例如 1.0 或 1.8"
                class="input mono"
                :class="{ 'is-invalid': Boolean(trafficRateError) }"
              />
              <div v-if="trafficRateError" class="form-error">{{ trafficRateError }}</div>
            </div>
            <div class="form-group">
              <label class="form-label">有效天数（0 表示长期）</label>
              <input v-model.number="draft.valid_days" type="number" min="0" class="input" />
            </div>
            <div class="form-group">
              <label class="form-label">最大设备数 limitIp（0 不限）</label>
              <input v-model.number="draft.device_limit" type="number" min="0" class="input" />
            </div>
          </div>
          <div class="form-hint" style="margin: -6px 0 12px;">
            流量倍率支持 1.0–20.0，最多 1 位小数，增量生效且对成员/客户端无感知。
          </div>

          <div class="form-group">
            <label class="form-label">套餐说明</label>
            <input v-model="draft.description" class="input" placeholder="例如：适用日常办公与研发拉取依赖" />
          </div>

          <div style="border-top: 1px solid var(--border-subtle); padding-top: 14px; margin-top: 10px;">
            <div style="display: flex; align-items: center; justify-content: space-between; margin-bottom: 10px; gap: 8px; flex-wrap: wrap;">
              <div>
                <strong>绑定 3x-ui 入站与对外入口覆盖</strong>
                <div class="form-hint" style="margin: 2px 0 0;">
                  支持同一入站绑定多个 CF 优选入口；3x-ui 客户端同步与流量统计自动按入站 ID 去重。
                </div>
              </div>
              <div class="btn-group">
                <button type="button" class="btn btn-sm" @click="fetchInbounds">拉取 3x-ui 入站</button>
                <button type="button" class="btn btn-sm" @click="openBatchPanel()">批量添加 CF 入口</button>
                <button type="button" class="btn btn-sm" @click="addBinding()">+ 手动添加入口行</button>
              </div>
            </div>

            <div v-if="xuiInbounds.length > 0" style="margin-bottom: 12px; display: flex; flex-wrap: wrap; gap: 6px;">
              <button
                v-for="inb in xuiInbounds"
                :key="inb.id"
                type="button"
                class="btn btn-sm"
                @click="addBindingFromInbound(inb)"
              >
                + #{{ inb.id }} {{ inb.remark }} ({{ inb.protocol }}/{{ inb.network }})
              </button>
            </div>

            <!-- 批量添加 CF 入口面板 -->
            <div
              v-if="showBatchPanel"
              style="border: 1px solid var(--accent); border-radius: 8px; padding: 12px; margin-bottom: 12px; background: var(--surface-subtle);"
            >
              <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 10px;">
                <strong style="font-size: 13px;">批量添加 CF 入口（同一入站多优选主机）</strong>
                <button type="button" class="btn btn-sm" @click="showBatchPanel = false">收起</button>
              </div>
              <div class="grid-3" style="gap: 10px;">
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">目标 3x-ui 入站 ID</label>
                  <div style="display: flex; gap: 6px;">
                    <select
                      v-if="xuiInbounds.length > 0"
                      class="select"
                      :value="batch.inbound_id"
                      @change="onBatchSelectInbound(($event.target as HTMLSelectElement).value)"
                    >
                      <option v-for="inb in xuiInbounds" :key="inb.id" :value="inb.id">
                        #{{ inb.id }} {{ inb.remark }}
                      </option>
                    </select>
                    <input v-model.number="batch.inbound_id" type="number" min="1" class="input mono" style="width: 90px;" />
                  </div>
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">节点名前缀（自动编号 -01, -02…）</label>
                  <input v-model="batch.remark_prefix" class="input" placeholder="例如：US-gRPC" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">对外端口 / TLS 覆盖</label>
                  <div style="display: flex; gap: 6px;">
                    <input v-model.number="batch.public_port" type="number" min="0" class="input mono" placeholder="443" style="width: 90px;" />
                    <select v-model="batch.tls_override" class="select">
                      <option value="">跟随入站</option>
                      <option value="tls">强制开启 TLS</option>
                      <option value="none">关闭 TLS</option>
                    </select>
                  </div>
                </div>
              </div>
              <div class="grid-4" style="gap: 10px;">
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">SNI 覆盖</label>
                  <input v-model="batch.sni" class="input mono" placeholder="可选" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">WS/XHTTP Host</label>
                  <input v-model="batch.ws_host" class="input mono" placeholder="可选" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">WS/XHTTP Path</label>
                  <input v-model="batch.ws_path" class="input mono" placeholder="可选" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">gRPC ServiceName</label>
                  <input v-model="batch.grpc_service_name" class="input mono" placeholder="留空跟随入站" />
                </div>
              </div>
              <div class="form-group" style="margin-bottom: 8px;">
                <label class="form-label">gRPC User-Agent 覆盖</label>
                <input v-model="batch.grpc_user_agent" class="input mono" placeholder="留空默认浏览器 UA" />
              </div>
              <div class="form-group" style="margin-bottom: 10px;">
                <label class="form-label">CF 入口 IP / 域名列表（每行一个，空行与 # 注释自动忽略）</label>
                <textarea
                  v-model="batch.hosts_text"
                  class="textarea mono"
                  style="min-height: 92px;"
                  placeholder="198.51.100.1&#10;198.51.100.2&#10;cf-edge.example.com"
                />
              </div>
              <div style="display: flex; justify-content: space-between; align-items: center; gap: 8px;">
                <span class="form-hint" style="margin: 0;">
                  已解析 {{ parsedBatchHosts.length }} 个入口主机
                </span>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  :disabled="parsedBatchHosts.length === 0"
                  @click="applyBatchAdd"
                >
                  确认追加 {{ parsedBatchHosts.length }} 条入口
                </button>
              </div>
            </div>

            <div
              v-for="(b, idx) in draft.inbound_bindings"
              :key="idx"
              style="border: 1px solid var(--border-subtle); border-radius: 8px; padding: 12px; margin-bottom: 10px; background: var(--surface-subtle);"
            >
              <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 8px; gap: 8px; flex-wrap: wrap;">
                <strong style="font-size: 13px;">入口绑定 #{{ idx + 1 }}（入站 #{{ b.inbound_id }}）</strong>
                <div class="btn-group">
                  <button type="button" class="btn btn-sm" @click="duplicateBinding(idx)">复制</button>
                  <button type="button" class="btn btn-sm" @click="openBatchPanel(b)">批量扩展</button>
                  <button type="button" class="btn btn-soft-danger btn-sm" @click="draft.inbound_bindings.splice(idx, 1)">移除</button>
                </div>
              </div>
              <div class="grid-3">
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">3x-ui 入站 ID</label>
                  <input v-model.number="b.inbound_id" type="number" min="1" required class="input mono" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">对外显示别名</label>
                  <input v-model="b.remark" class="input" placeholder="例如：US-gRPC-01" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">对外主机 Override</label>
                  <input v-model="b.public_host" class="input mono" placeholder="198.51.100.1 或 cf.example.com" />
                </div>
              </div>
              <div class="grid-4">
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">对外端口 Override</label>
                  <input v-model.number="b.public_port" type="number" min="0" class="input mono" placeholder="443" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">SNI 覆盖</label>
                  <input v-model="b.sni" class="input mono" placeholder="可选" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">WS/XHTTP Host</label>
                  <input v-model="b.ws_host" class="input mono" placeholder="可选" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">TLS 覆盖</label>
                  <select v-model="b.tls_override" class="select">
                    <option value="">跟随入站</option>
                    <option value="tls">强制开启 TLS（反代443）</option>
                    <option value="none">关闭 TLS</option>
                  </select>
                </div>
              </div>
              <div class="grid-4">
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">WS/XHTTP Path</label>
                  <input v-model="b.ws_path" class="input mono" placeholder="留空跟随入站" />
                </div>
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">gRPC ServiceName</label>
                  <input v-model="b.grpc_service_name" class="input mono" placeholder="留空跟随入站" />
                </div>
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">gRPC User-Agent</label>
                  <input v-model="b.grpc_user_agent" class="input mono" placeholder="留空默认浏览器 UA" />
                </div>
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">Flow（可选）</label>
                  <input v-model="b.flow" class="input mono" placeholder="xtls-rprx-vision" />
                </div>
              </div>
            </div>
          </div>

          <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
            <button class="btn btn-primary" :disabled="saving || createdWithoutId">
              {{
                saving
                  ? '保存中...'
                  : createdWithoutId
                    ? '已创建（请关闭后重新进入编辑）'
                    : editingId
                      ? '保存修改'
                      : '保存套餐'
              }}
            </button>
          </div>
        </fieldset>
      </form>
    </PanelModal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import PanelModal from '../PanelModal.vue'
import { apiDelete, apiGetCached, apiPost, apiPut, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { Plan, PlanInboundBinding, XUIInboundSummary } from '../../types'
import { resetCycleLabel } from '../../utils/format'
import { isReliableEntityId, serializeBaseline } from '../../utils/panelCloseGuard'

const cachedPlans = peekApiCache<{ plans: Plan[] }>('/api/admin/plans')
const cachedInbounds = peekApiCache<{ inbounds: XUIInboundSummary[] }>('/api/admin/xui/inbounds')
const plans = ref<Plan[]>(cachedPlans?.plans || [])
const xuiInbounds = ref<XUIInboundSummary[]>(cachedInbounds?.inbounds || [])
let unmounted = false
const keyword = ref('')
const showModal = ref(false)
const showBatchPanel = ref(false)
const editingId = ref<number | null>(null)
const createdWithoutId = ref(false)
const saving = ref(false)
const savedMessage = ref('')
const cleanSnapshot = ref('')

const batch = reactive({
  inbound_id: 1,
  remark_prefix: 'CF-Node',
  public_port: 443,
  sni: '',
  ws_host: '',
  ws_path: '',
  flow: '',
  tls_override: 'tls' as '' | 'tls' | 'none',
  grpc_user_agent: '',
  grpc_service_name: '',
  hosts_text: '',
})

const parsedBatchHosts = computed(() => {
  return batch.hosts_text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0 && !line.startsWith('#'))
})

const planStats = computed(() => {
  let totalBindings = 0
  let autoResetCount = 0
  for (const p of plans.value) {
    totalBindings += p.inbound_bindings?.length || 0
    if (p.reset_cycle && p.reset_cycle !== 'none') autoResetCount++
  }
  return { totalBindings, autoResetCount }
})

const filteredPlans = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return plans.value
  return plans.value.filter(
    (p) => p.name.toLowerCase().includes(kw) || (p.description || '').toLowerCase().includes(kw),
  )
})

const draft = reactive<{
  name: string
  description: string
  traffic_limit_gb: number
  traffic_rate: number
  valid_days: number
  device_limit: number
  reset_cycle: 'monthly' | 'every_30d' | 'none'
  inbound_bindings: PlanInboundBinding[]
}>({
  name: '',
  description: '',
  traffic_limit_gb: 100,
  traffic_rate: 1,
  valid_days: 0,
  device_limit: 3,
  reset_cycle: 'monthly',
  inbound_bindings: [],
})

const trafficRateInput = ref('1')

function serializePlanMainDraft(): string {
  return serializeBaseline({
    name: draft.name,
    description: draft.description,
    traffic_limit_gb: draft.traffic_limit_gb,
    valid_days: draft.valid_days,
    device_limit: draft.device_limit,
    reset_cycle: draft.reset_cycle,
    traffic_rate_input: trafficRateInput.value,
    inbound_bindings: draft.inbound_bindings.map((b) => ({ ...b })),
  })
}

const currentPlanMainSnapshot = computed(() => serializePlanMainDraft())

// Unapplied batch CF hosts text is NEVER submitted by the main form save; keep it dirty until appended or cleared.
const hasUnappliedBatchInput = computed(() => batch.hosts_text.trim().length > 0)

const isMainFormDirty = computed(
  () => showModal.value && cleanSnapshot.value !== '' && currentPlanMainSnapshot.value !== cleanSnapshot.value,
)

const isFormDirty = computed(() => isMainFormDirty.value || (showModal.value && hasUnappliedBatchInput.value))

watch([currentPlanMainSnapshot, () => batch.hosts_text], ([nextMain, nextBatch], [prevMain, prevBatch]) => {
  if (
    showModal.value &&
    savedMessage.value &&
    ((nextMain !== prevMain && nextMain !== cleanSnapshot.value) || (nextBatch !== prevBatch && nextBatch.trim().length > 0))
  ) {
    savedMessage.value = ''
  }
})

function closeModal() {
  showModal.value = false
  showBatchPanel.value = false
  createdWithoutId.value = false
  batch.hosts_text = ''
  savedMessage.value = ''
  cleanSnapshot.value = ''
}

function parseTrafficRate(raw: string): { valid: boolean; value: number; error: string } {
  const s = (raw ?? '').trim()
  if (!s) {
    return { valid: false, value: NaN, error: '请输入流量倍率（1.0 至 20.0）' }
  }
  if (!/^-?\d+(\.\d+)?$/.test(s)) {
    return { valid: false, value: NaN, error: '流量倍率必须为有效数字（1.0 至 20.0，最多 1 位小数）' }
  }
  const num = Number(s)
  if (!Number.isFinite(num) || num < 1 || num > 20) {
    return { valid: false, value: NaN, error: '流量倍率必须在 1.0 至 20.0 之间' }
  }
  const dotIdx = s.indexOf('.')
  if (dotIdx !== -1 && s.length - dotIdx - 1 > 1) {
    return { valid: false, value: NaN, error: '流量倍率最多保留 1 位小数' }
  }
  return { valid: true, value: Number(num.toFixed(1)), error: '' }
}

const trafficRateCheck = computed(() => parseTrafficRate(trafficRateInput.value))
const trafficRateError = computed(() => trafficRateCheck.value.error)

function formatRate(rate?: number): string {
  const val = typeof rate === 'number' && Number.isFinite(rate) && rate >= 1 ? rate : 1
  return `${Number(val.toFixed(1))}x`
}

function normalizeBinding(b: Partial<PlanInboundBinding>): PlanInboundBinding {
  return {
    inbound_id: b.inbound_id ?? 1,
    remark: b.remark ?? '',
    public_host: b.public_host ?? '',
    public_port: b.public_port ?? 0,
    sni: b.sni ?? '',
    ws_host: b.ws_host ?? '',
    ws_path: b.ws_path ?? '',
    flow: b.flow ?? '',
    tls_override: b.tls_override ?? '',
    grpc_user_agent: b.grpc_user_agent ?? '',
    grpc_service_name: b.grpc_service_name ?? '',
  }
}

async function load(force = false) {
  try {
    const res = await apiGetCached<{ plans: Plan[] }>('/api/admin/plans', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted) plans.value = fresh.plans || []
      },
    })
    if (!unmounted) plans.value = res.plans || []
  } catch (err: any) {
    showToast(err?.message || '读取套餐失败', 'error')
  }
}

async function fetchInbounds() {
  try {
    const res = await apiGetCached<{ inbounds: XUIInboundSummary[] }>('/api/admin/xui/inbounds', { force: true })
    if (!unmounted) xuiInbounds.value = res.inbounds || []
    showToast(`已拉取 ${xuiInbounds.value.length} 个 3x-ui 入站`)
  } catch (err: any) {
    showToast(err?.message || '拉取入站失败', 'error')
  }
}

function openCreate() {
  editingId.value = null
  createdWithoutId.value = false
  showBatchPanel.value = false
  savedMessage.value = ''
  batch.hosts_text = ''
  draft.name = ''
  draft.description = ''
  draft.traffic_limit_gb = 100
  draft.traffic_rate = 1
  trafficRateInput.value = '1'
  draft.valid_days = 0
  draft.device_limit = 3
  draft.reset_cycle = 'monthly'
  draft.inbound_bindings = []
  cleanSnapshot.value = serializePlanMainDraft()
  showModal.value = true
}

function openEdit(p: Plan) {
  editingId.value = p.id
  createdWithoutId.value = false
  showBatchPanel.value = false
  savedMessage.value = ''
  batch.hosts_text = ''
  draft.name = p.name
  draft.description = p.description
  draft.traffic_limit_gb = p.traffic_limit_gb
  const rateVal = typeof p.traffic_rate === 'number' && Number.isFinite(p.traffic_rate) && p.traffic_rate >= 1 ? p.traffic_rate : 1
  draft.traffic_rate = rateVal
  trafficRateInput.value = String(Number(rateVal.toFixed(1)))
  draft.valid_days = p.valid_days
  draft.device_limit = p.device_limit
  draft.reset_cycle = p.reset_cycle
  draft.inbound_bindings = (p.inbound_bindings || []).map((item) => normalizeBinding(item))
  cleanSnapshot.value = serializePlanMainDraft()
  showModal.value = true
}

function addBinding() {
  draft.inbound_bindings.push(normalizeBinding({ inbound_id: 1 }))
}

function addBindingFromInbound(inb: XUIInboundSummary) {
  const existingCount = draft.inbound_bindings.filter((b) => b.inbound_id === inb.id).length
  const baseRemark = (inb.remark || `Inbound-${inb.id}`).trim()
  const remark = existingCount > 0 ? `${baseRemark}-${String(existingCount + 1).padStart(2, '0')}` : baseRemark
  draft.inbound_bindings.push(
    normalizeBinding({
      inbound_id: inb.id,
      remark,
      public_host: '',
      public_port: 0,
      sni: inb.sni || '',
      ws_host: inb.ws_host || '',
      ws_path: inb.ws_path || '',
      grpc_service_name: inb.grpc_service_name || '',
    }),
  )
}

function duplicateBinding(idx: number) {
  const src = draft.inbound_bindings[idx]
  if (!src) return
  const sameInboundCount = draft.inbound_bindings.filter((b) => b.inbound_id === src.inbound_id).length
  const baseRemark = (src.remark || `Node-${src.inbound_id}`).replace(/-\d+$/, '')
  const copy = normalizeBinding({
    ...src,
    remark: `${baseRemark}-${String(sameInboundCount + 1).padStart(2, '0')}`,
  })
  draft.inbound_bindings.splice(idx + 1, 0, copy)
}

function openBatchPanel(template?: PlanInboundBinding) {
  if (template) {
    batch.inbound_id = template.inbound_id || 1
    batch.remark_prefix = (template.remark || `Node-${template.inbound_id}`).replace(/-\d+$/, '')
    batch.public_port = template.public_port || 443
    batch.sni = template.sni || ''
    batch.ws_host = template.ws_host || ''
    batch.ws_path = template.ws_path || ''
    batch.flow = template.flow || ''
    batch.tls_override = template.tls_override || 'tls'
    batch.grpc_user_agent = template.grpc_user_agent || ''
    batch.grpc_service_name = template.grpc_service_name || ''
  } else if (xuiInbounds.value.length > 0) {
    const first = xuiInbounds.value[0]
    batch.inbound_id = first.id
    batch.remark_prefix = first.remark || `Node-${first.id}`
    batch.public_port = 443
    batch.sni = first.sni || ''
    batch.ws_host = first.ws_host || ''
    batch.ws_path = first.ws_path || ''
    batch.tls_override = 'tls'
    batch.grpc_service_name = first.grpc_service_name || ''
  }
  batch.hosts_text = ''
  showBatchPanel.value = true
}

function onBatchSelectInbound(rawId: string) {
  const id = Number(rawId)
  if (!Number.isFinite(id) || id < 1) return
  batch.inbound_id = id
  const inb = xuiInbounds.value.find((item) => item.id === id)
  if (inb) {
    batch.remark_prefix = inb.remark || `Node-${inb.id}`
    if (!batch.sni && inb.sni) batch.sni = inb.sni
    if (!batch.ws_host && inb.ws_host) batch.ws_host = inb.ws_host
    if (!batch.ws_path && inb.ws_path) batch.ws_path = inb.ws_path
    if (!batch.grpc_service_name && inb.grpc_service_name) batch.grpc_service_name = inb.grpc_service_name
  }
}

function applyBatchAdd() {
  const hosts = parsedBatchHosts.value
  if (hosts.length === 0) {
    showToast('请至少输入一个 CF 入口主机或 IP', 'error')
    return
  }
  if (!Number.isFinite(Number(batch.inbound_id)) || Number(batch.inbound_id) < 1) {
    showToast('目标 3x-ui 入站 ID 必须为正整数', 'error')
    return
  }
  const rawPrefix = batch.remark_prefix.trim() || `CF-${batch.inbound_id}`
  const cleanPrefix = rawPrefix.replace(/-+$/, '')
  const existingSame = draft.inbound_bindings.filter((b) => b.inbound_id === batch.inbound_id).length

  hosts.forEach((host, i) => {
    const seq = String(existingSame + i + 1).padStart(2, '0')
    draft.inbound_bindings.push(
      normalizeBinding({
        inbound_id: Number(batch.inbound_id),
        remark: `${cleanPrefix}-${seq}`,
        public_host: host,
        public_port: Number(batch.public_port) || 0,
        sni: batch.sni.trim(),
        ws_host: batch.ws_host.trim(),
        ws_path: batch.ws_path.trim(),
        flow: batch.flow.trim(),
        tls_override: batch.tls_override,
        grpc_user_agent: batch.grpc_user_agent.trim(),
        grpc_service_name: batch.grpc_service_name.trim(),
      }),
    )
  })

  showToast(`已批量追加 ${hosts.length} 条入口绑定`)
  batch.hosts_text = ''
  showBatchPanel.value = false
}

async function onSave() {
  if (saving.value) return
  if (!editingId.value && createdWithoutId.value) {
    showToast('套餐已创建但未返回可靠 ID，请点击右上角 × 关闭后从列表重新进入编辑', 'info')
    return
  }
  savedMessage.value = ''
  if (!draft.name.trim()) {
    showToast('请输入套餐名称', 'error')
    return
  }
  if (!trafficRateCheck.value.valid) {
    showToast(trafficRateCheck.value.error, 'error')
    return
  }
  const limitGb = Number(draft.traffic_limit_gb)
  const validDays = Number(draft.valid_days)
  const devLimit = Number(draft.device_limit)
  if (!Number.isFinite(limitGb) || limitGb < 0) {
    showToast('流量上限不能小于 0', 'error')
    return
  }
  if (!Number.isFinite(validDays) || validDays < 0 || !Number.isInteger(validDays)) {
    showToast('有效天数必须为非负整数', 'error')
    return
  }
  if (!Number.isFinite(devLimit) || devLimit < 0 || !Number.isInteger(devLimit)) {
    showToast('最大设备数必须为非负整数', 'error')
    return
  }
  for (const b of draft.inbound_bindings) {
    if (!Number.isFinite(Number(b.inbound_id)) || Number(b.inbound_id) < 1) {
      showToast('绑定的 3x-ui 入站 ID 必须为正整数', 'error')
      return
    }
  }
  draft.traffic_rate = trafficRateCheck.value.value
  draft.traffic_limit_gb = limitGb
  draft.valid_days = validDays
  draft.device_limit = devLimit
  trafficRateInput.value = String(Number(draft.traffic_rate.toFixed(1)))

  const submittedMainSnapshot = serializePlanMainDraft()
  const payload = {
    name: draft.name,
    description: draft.description,
    traffic_limit_gb: draft.traffic_limit_gb,
    traffic_rate: draft.traffic_rate,
    valid_days: draft.valid_days,
    device_limit: draft.device_limit,
    reset_cycle: draft.reset_cycle,
    inbound_bindings: draft.inbound_bindings.map((b) => ({ ...b })),
  }

  saving.value = true
  try {
    if (editingId.value) {
      await apiPut<{ plan?: Plan }>(`/api/admin/plans/${editingId.value}`, payload)
      cleanSnapshot.value = submittedMainSnapshot
      if (serializePlanMainDraft() === submittedMainSnapshot && !hasUnappliedBatchInput.value) {
        savedMessage.value = `套餐 #${editingId.value} 已保存，可继续编辑或点击右上角 × 关闭`
      }
      showToast(hasUnappliedBatchInput.value ? '套餐已更新（批量入口文本框仍有未追加内容）' : '套餐已更新')
    } else {
      const res = await apiPost<{ plan?: Plan }>('/api/admin/plans', payload)
      if (isReliableEntityId(res?.plan?.id)) {
        editingId.value = res.plan.id
      } else {
        createdWithoutId.value = true
      }
      cleanSnapshot.value = submittedMainSnapshot
      if (serializePlanMainDraft() === submittedMainSnapshot && !hasUnappliedBatchInput.value) {
        savedMessage.value = editingId.value
          ? `套餐已创建（#${editingId.value}），继续修改并保存将更新此套餐`
          : '套餐已创建，但服务端未返回套餐 ID；为防重复创建，请点击右上角 × 关闭后从列表重新进入编辑'
      }
      showToast(
        createdWithoutId.value
          ? '套餐已创建（未返回套餐 ID，请关闭后从列表重新进入编辑）'
          : hasUnappliedBatchInput.value
            ? '套餐已创建（批量入口文本框仍有未追加内容）'
            : '套餐已创建',
      )
    }
    await load()
  } catch (err: any) {
    showToast(err?.message || '保存失败', 'error')
  } finally {
    saving.value = false
  }
}

async function onDelete(p: Plan) {
  if (!window.confirm(`确定删除套餐「${p.name}」吗？`)) return
  try {
    await apiDelete(`/api/admin/plans/${p.id}`)
    showToast('套餐已删除')
    await load()
  } catch (err: any) {
    showToast(err?.message || '删除失败', 'error')
  }
}

onMounted(() => load())
onBeforeUnmount(() => {
  unmounted = true
})
</script>
