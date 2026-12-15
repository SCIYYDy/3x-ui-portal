<template>
  <div>
    <!-- 顶部紧凑统计摘要卡 -->
    <div class="summary-strip cols-3">
      <div class="summary-item">
        <div class="summary-label">套餐总数</div>
        <div class="summary-value">{{ plans.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">累计绑定入站</div>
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
              <th>绑定入站数</th>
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
    <div v-if="showModal" class="modal-backdrop" @click.self="showModal = false">
      <div class="modal-box wide">
        <div class="modal-header">
          <h3 class="modal-title">{{ editingId ? '编辑套餐' : '新建无金额套餐' }}</h3>
          <button class="btn btn-sm" @click="showModal = false">关闭</button>
        </div>

        <form novalidate @submit.prevent="onSave">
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
              <strong>绑定 3x-ui 入站与对外入口覆盖</strong>
              <div class="btn-group">
                <button type="button" class="btn btn-sm" @click="fetchInbounds">拉取 3x-ui 入站</button>
                <button type="button" class="btn btn-sm" @click="addBinding()">+ 手动添加入站行</button>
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

            <div
              v-for="(b, idx) in draft.inbound_bindings"
              :key="idx"
              style="border: 1px solid var(--border-subtle); border-radius: 8px; padding: 12px; margin-bottom: 10px; background: var(--surface-subtle);"
            >
              <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 8px;">
                <strong style="font-size: 13px;">入站绑定 #{{ idx + 1 }}</strong>
                <button type="button" class="btn btn-soft-danger btn-sm" @click="draft.inbound_bindings.splice(idx, 1)">移除</button>
              </div>
              <div class="grid-3">
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">3x-ui 入站 ID</label>
                  <input v-model.number="b.inbound_id" type="number" min="1" required class="input mono" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">对外显示别名</label>
                  <input v-model="b.remark" class="input" placeholder="例如：香港 CF 优选" />
                </div>
                <div class="form-group" style="margin-bottom: 8px;">
                  <label class="form-label">对外主机 Override</label>
                  <input v-model="b.public_host" class="input mono" placeholder="cf.example.com" />
                </div>
              </div>
              <div class="grid-4">
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">对外端口 Override</label>
                  <input v-model.number="b.public_port" type="number" min="0" class="input mono" placeholder="443" />
                </div>
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">SNI 覆盖</label>
                  <input v-model="b.sni" class="input mono" placeholder="可选" />
                </div>
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">WS/XHTTP Host</label>
                  <input v-model="b.ws_host" class="input mono" placeholder="可选" />
                </div>
                <div class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">TLS 覆盖</label>
                  <select v-model="b.tls_override" class="select">
                    <option value="">跟随入站</option>
                    <option value="tls">强制开启 TLS（反代443）</option>
                    <option value="none">关闭 TLS</option>
                  </select>
                </div>
              </div>
            </div>
          </div>

          <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
            <button type="button" class="btn" @click="showModal = false">取消</button>
            <button class="btn btn-primary" :disabled="saving">{{ saving ? '保存中...' : '保存套餐' }}</button>
          </div>
        </form>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { apiDelete, apiGet, apiPost, apiPut } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { Plan, PlanInboundBinding, XUIInboundSummary } from '../../types'
import { resetCycleLabel } from '../../utils/format'

const plans = ref<Plan[]>([])
const xuiInbounds = ref<XUIInboundSummary[]>([])
const keyword = ref('')
const showModal = ref(false)
const editingId = ref<number | null>(null)
const saving = ref(false)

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

async function load() {
  try {
    const res = await apiGet<{ plans: Plan[] }>('/api/admin/plans')
    plans.value = res.plans || []
  } catch (err: any) {
    showToast(err?.message || '读取套餐失败', 'error')
  }
}

async function fetchInbounds() {
  try {
    const res = await apiGet<{ inbounds: XUIInboundSummary[] }>('/api/admin/xui/inbounds')
    xuiInbounds.value = res.inbounds || []
    showToast(`已拉取 ${xuiInbounds.value.length} 个 3x-ui 入站`)
  } catch (err: any) {
    showToast(err?.message || '拉取入站失败', 'error')
  }
}

function openCreate() {
  editingId.value = null
  draft.name = ''
  draft.description = ''
  draft.traffic_limit_gb = 100
  draft.traffic_rate = 1
  trafficRateInput.value = '1'
  draft.valid_days = 0
  draft.device_limit = 3
  draft.reset_cycle = 'monthly'
  draft.inbound_bindings = []
  showModal.value = true
}

function openEdit(p: Plan) {
  editingId.value = p.id
  draft.name = p.name
  draft.description = p.description
  draft.traffic_limit_gb = p.traffic_limit_gb
  const rateVal = typeof p.traffic_rate === 'number' && Number.isFinite(p.traffic_rate) && p.traffic_rate >= 1 ? p.traffic_rate : 1
  draft.traffic_rate = rateVal
  trafficRateInput.value = String(Number(rateVal.toFixed(1)))
  draft.valid_days = p.valid_days
  draft.device_limit = p.device_limit
  draft.reset_cycle = p.reset_cycle
  draft.inbound_bindings = JSON.parse(JSON.stringify(p.inbound_bindings || []))
  showModal.value = true
}

function addBinding() {
  draft.inbound_bindings.push({
    inbound_id: 1,
    remark: '',
    public_host: '',
    public_port: 0,
    sni: '',
    ws_host: '',
    ws_path: '',
    flow: '',
    tls_override: '',
  })
}

function addBindingFromInbound(inb: XUIInboundSummary) {
  if (draft.inbound_bindings.some((b) => b.inbound_id === inb.id)) {
    showToast(`入站 #${inb.id} 已在列表中`, 'info')
    return
  }
  draft.inbound_bindings.push({
    inbound_id: inb.id,
    remark: inb.remark,
    public_host: '',
    public_port: 0,
    sni: inb.sni || '',
    ws_host: inb.ws_host || '',
    ws_path: inb.ws_path || '',
    flow: '',
    tls_override: '',
  })
}

async function onSave() {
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
  saving.value = true
  try {
    if (editingId.value) {
      await apiPut(`/api/admin/plans/${editingId.value}`, draft)
      showToast('套餐已更新')
    } else {
      await apiPost('/api/admin/plans', draft)
      showToast('套餐已创建')
    }
    showModal.value = false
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

onMounted(load)
</script>
