<template>
  <div>
    <!-- 顶部紧凑统计摘要卡（对齐 3X-UI 入站页顶栏） -->
    <div class="summary-strip cols-4">
      <div class="summary-item">
        <div class="summary-label">成员总数</div>
        <div class="summary-value">{{ users.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">正常活跃</div>
        <div class="summary-value">{{ userStats.active }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">停用 / 异常</div>
        <div class="summary-value">{{ userStats.inactive }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">总流量汇总</div>
        <div class="summary-value">{{ formatBytes(userStats.totalTraffic) }}</div>
      </div>
    </div>

    <!-- 主表格卡片 -->
    <div class="card">
      <div class="table-toolbar">
        <div class="table-toolbar-left">
          <button type="button" class="btn btn-primary" @click="load(true)">
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <polyline points="23 4 23 10 17 10" />
              <polyline points="1 20 1 14 7 14" />
              <path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15" />
            </svg>
            刷新列表
          </button>
          <div class="search-input-wrap">
            <span class="search-input-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="11" cy="11" r="8" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
            </span>
            <input v-model="keyword" class="input search-input" placeholder="搜索用户名..." />
          </div>
          <select v-model="statusFilter" class="select" style="width: 130px;">
            <option value="">全部状态</option>
            <option value="active">正常</option>
            <option value="disabled">停用</option>
            <option value="expired">已到期</option>
            <option value="traffic_exceeded">流量超限</option>
          </select>
        </div>
      </div>

      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>用户名</th>
              <th>角色</th>
              <th>状态</th>
              <th>套餐</th>
              <th>已绑设备</th>
              <th>流量使用</th>
              <th>到期时间</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="u in filteredUsers" :key="u.id">
              <td><strong>{{ u.username }}</strong></td>
              <td>
                <span class="badge" :class="u.role === 'admin' ? 'badge-info' : 'badge-muted'">
                  {{ u.role === 'admin' ? '管理员' : '成员' }}
                </span>
              </td>
              <td>
                <span class="badge" :class="badgeForStatus(u.status)">{{ statusLabel(u.status) }}</span>
              </td>
              <td>{{ u.plan_name || '-' }}</td>
              <td>
                <span class="badge mono" :class="u.device_limit > 0 && u.device_count >= u.device_limit ? 'badge-warning' : 'badge-muted'">
                  {{ u.device_count }} / {{ u.device_limit > 0 ? u.device_limit : '∞' }}
                </span>
              </td>
              <td :title="rawTrafficTooltip(u)">
                <span class="badge badge-purple mono">
                  {{ formatBytes(u.traffic_used_bytes) }} /
                  {{ u.traffic_limit_bytes > 0 ? formatBytes(u.traffic_limit_bytes) : '∞' }}
                </span>
                <div
                  v-if="rawTrafficTotal(u) > 0 || u.traffic_used_bytes > 0"
                  class="form-hint mono"
                  style="margin: 2px 0 0; font-size: 11px;"
                >
                  原始：{{ formatBytes(rawTrafficTotal(u)) }}
                </div>
              </td>
              <td>
                <span class="badge badge-purple">{{ formatShortDate(u.expires_at) }}</span>
              </td>
              <td>
                <div class="btn-group">
                  <button class="btn btn-sm" @click="openEdit(u)">编辑/续期</button>
                  <button class="btn btn-sm" @click="openDevices(u)">设备管理</button>
                  <button class="btn btn-sm" @click="onToggleStatus(u)">
                    {{ u.status === 'active' ? '停用' : '启用' }}
                  </button>
                  <button class="btn btn-sm" @click="onResetTraffic(u)">重置流量</button>
                  <button class="btn btn-sm" @click="onResetSub(u)">重置订阅</button>
                  <button class="btn btn-sm" @click="openResetPw(u)">改密</button>
                  <button v-if="u.role !== 'admin'" class="btn btn-soft-danger btn-sm" @click="onDelete(u)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="filteredUsers.length === 0">
              <td colspan="8" style="text-align: center; color: var(--text-muted);">暂无匹配成员</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 编辑成员弹窗 -->
    <PanelModal
      :visible="editModal.visible"
      :title="`编辑成员：${editModal.username}`"
      :dirty="isEditDirty"
      :busy="saving"
      :saved-message="editModal.savedMessage"
      test-id="admin-user-edit-modal"
      @close="closeEditModal"
    >
      <form @submit.prevent="onSaveEdit">
        <fieldset :disabled="saving" class="panel-form-fieldset">
          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">状态</label>
              <select v-model="editForm.status" class="select">
                <option value="active">正常</option>
                <option value="disabled">停用</option>
                <option value="expired">已到期</option>
                <option value="traffic_exceeded">流量超限</option>
              </select>
            </div>
            <div class="form-group">
              <label class="form-label">绑定套餐</label>
              <select v-model.number="editForm.plan_id" class="select" @change="onPlanChange">
                <option :value="0">不修改</option>
                <option v-for="p in plans" :key="p.id" :value="p.id">
                  {{ p.name }}（{{ p.traffic_limit_gb > 0 ? `${p.traffic_limit_gb}GB` : '不限流量' }} / {{ p.device_limit > 0 ? `${p.device_limit}台` : '不限设备' }} / {{ p.inbound_bindings?.length || 0 }}节点）
                </option>
              </select>
            </div>
          </div>

          <div v-if="isPlanSwitching && selectedPlan" class="banner" style="margin-bottom: 14px; align-items: flex-start;">
            <div style="font-size: 12.5px; line-height: 1.55;">
              <strong>将切换至「{{ selectedPlan.name }}」：</strong>
              已自动填充新套餐默认配置（流量上限 {{ selectedPlan.traffic_limit_gb > 0 ? `${selectedPlan.traffic_limit_gb} GB` : '不限' }}、设备上限 {{ selectedPlan.device_limit > 0 ? `${selectedPlan.device_limit} 台` : '不限' }}、重置周期「{{ resetCycleLabel(selectedPlan.reset_cycle) }}」、可用节点 {{ selectedPlan.inbound_bindings?.length || 0 }} 个），保存时将自动迁移 3x-ui 入站客户端；历史已用流量保持不变，后续流量按新套餐倍率增量计费。如需单独微调，可直接修改下方数值覆盖。
            </div>
          </div>

          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">
                流量上限 GB（0 表示不限）
                <span v-if="isPlanSwitching && !manualOverrides.traffic_limit_gb" class="form-hint" style="display: inline; margin-left: 4px;">· 跟随新套餐</span>
                <span v-else-if="isPlanSwitching && manualOverrides.traffic_limit_gb" class="form-hint" style="display: inline; margin-left: 4px; color: var(--accent);">· 手动覆盖</span>
              </label>
              <input
                v-model.number="editForm.traffic_limit_gb"
                type="number"
                min="0"
                step="0.5"
                class="input"
                @input="onManualTrafficLimitInput"
              />
            </div>
            <div class="form-group">
              <label class="form-label">
                最大设备数（0 表示不限）
                <span v-if="isPlanSwitching && !manualOverrides.device_limit" class="form-hint" style="display: inline; margin-left: 4px;">· 跟随新套餐</span>
                <span v-else-if="isPlanSwitching && manualOverrides.device_limit" class="form-hint" style="display: inline; margin-left: 4px; color: var(--accent);">· 手动覆盖</span>
              </label>
              <input
                v-model.number="editForm.device_limit"
                type="number"
                min="0"
                class="input"
                @input="onManualDeviceLimitInput"
              />
            </div>
          </div>

          <div v-if="isPlanSwitching && selectedPlan" class="form-group" style="margin-bottom: 12px;">
            <label style="display: flex; align-items: center; gap: 6px; cursor: pointer; font-size: 13px;">
              <input
                v-model="editForm.apply_plan_expiry"
                type="checkbox"
                :disabled="editForm.clear_expiry || editForm.extend_days > 0"
              />
              按新套餐重算到期时间（{{ selectedPlan.valid_days > 0 ? `自今日起 ${selectedPlan.valid_days} 天` : '长期有效' }}，当前：{{ formatShortDate(editOriginal.expires_at) }}）
            </label>
          </div>

          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">快捷续期（增加天数）</label>
              <input
                v-model.number="editForm.extend_days"
                type="number"
                min="0"
                class="input"
                :disabled="editForm.clear_expiry"
                placeholder="例如 30"
                @input="onExtendDaysInput"
              />
            </div>
            <div class="form-group" style="display: flex; align-items: flex-end; padding-bottom: 6px;">
              <label style="display: flex; align-items: center; gap: 6px; cursor: pointer; font-size: 13px;">
                <input v-model="editForm.clear_expiry" type="checkbox" @change="onClearExpiryChange" />
                设为长期有效（清除到期时间）
              </label>
            </div>
          </div>

          <div class="btn-group" style="justify-content: flex-end;">
            <button class="btn btn-primary" :disabled="saving">{{ saving ? '同步中...' : '保存并同步 3x-ui' }}</button>
          </div>
        </fieldset>
      </form>
    </PanelModal>

    <!-- 设备管理弹窗 -->
    <PanelModal
      :visible="devicesModal.visible"
      :title="`设备管理：${devicesModal.username}`"
      :busy="devicesModal.busy"
      box-class="wide"
      test-id="admin-user-devices-modal"
      @close="devicesModal.visible = false"
    >
      <template #header-meta>
        <span class="badge badge-purple">
          {{ devicesModal.devices.length }} / {{ devicesModal.deviceLimit > 0 ? `${devicesModal.deviceLimit} 台` : '不限' }}
        </span>
      </template>
      <template #header-subtitle>
        <div class="form-hint">管理员强制踢出不受每周自助解绑次数限制。</div>
      </template>
      <template #header-actions>
        <button
          v-if="devicesModal.devices.length > 0"
          type="button"
          class="btn btn-soft-danger btn-sm"
          :disabled="devicesModal.busy"
          @click="onClearAllDevices"
        >
          清空全部设备
        </button>
      </template>

      <div v-if="devicesModal.loading" style="color: var(--text-muted);">加载设备列表中...</div>
      <template v-else>
          <div v-if="devicesModal.devices.length === 0" style="color: var(--text-muted); font-size: 13px; margin-bottom: 16px; line-height: 1.6;">
            该成员当前暂无已绑定的 HWID 设备（标准版 Clash Verge Rev 默认不上报 <code>X-HWID</code>，设备列表不会自动刷新；请使用支持 <code>X-HWID</code> 的客户端，推荐
            <a href="https://github.com/KaringX/clashmi" target="_blank" rel="noopener noreferrer" class="inline-link">Clash Mi</a>
            并在订阅配置中开启 <code>X-HWID</code> 开关后刷新一次订阅）。
          </div>
          <div v-else class="table-wrap" style="margin-bottom: 18px;">
            <table class="table">
              <thead>
                <tr>
                  <th>设备型号</th>
                  <th>系统 / 版本</th>
                  <th>客户端</th>
                  <th>HWID</th>
                  <th>最近 IP</th>
                  <th>最近活跃</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="d in devicesModal.devices" :key="d.id">
                  <td><strong>{{ d.device_model || '未知型号' }}</strong></td>
                  <td>{{ d.device_os || '-' }} {{ d.os_version }}</td>
                  <td class="mono">{{ d.app_version || '-' }}</td>
                  <td class="mono" :title="d.hwid">{{ shortHWID(d.hwid) }}</td>
                  <td class="mono">{{ d.last_ip || '-' }}</td>
                  <td>{{ formatTimeShort(d.last_seen_at) }}</td>
                  <td>
                    <button
                      class="btn btn-soft-danger btn-sm"
                      :disabled="devicesModal.busy"
                      @click="onAdminKickDevice(d)"
                    >
                      踢出
                    </button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div style="border-top: 1px solid var(--border-subtle); padding-top: 14px;">
            <h4 style="margin: 0 0 10px; font-size: 14px;">近期解绑日志（最近 50 条）</h4>
            <div v-if="devicesModal.logs.length === 0" style="color: var(--text-muted); font-size: 13px;">
              暂无解绑记录。
            </div>
            <div v-else class="table-wrap">
              <table class="table">
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>操作方</th>
                    <th>设备型号</th>
                    <th>HWID</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="log in devicesModal.logs" :key="log.id">
                    <td>{{ formatTimeShort(log.created_at) }}</td>
                    <td>
                      <span class="badge" :class="log.actor === 'admin' ? 'badge-info' : 'badge-muted'">
                        {{ log.actor === 'admin' ? '管理员' : '成员自助' }}
                      </span>
                    </td>
                    <td>{{ log.device_model || '-' }}</td>
                    <td class="mono" :title="log.hwid">{{ shortHWID(log.hwid) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </template>
    </PanelModal>

    <!-- 重置密码弹窗 -->
    <PanelModal
      :visible="pwModal.visible"
      :title="`重置密码：${pwModal.username}`"
      :dirty="pwModal.password.length > 0"
      :busy="pwModal.saving"
      :saved-message="pwModal.savedMessage"
      box-style="max-width: 400px;"
      test-id="admin-user-pw-modal"
      @close="closePwModal"
    >
      <form @submit.prevent="onSavePw">
        <fieldset :disabled="pwModal.saving" class="panel-form-fieldset">
          <div class="form-group">
            <label class="form-label">新密码（至少 6 位）</label>
            <input v-model="pwModal.password" type="password" minlength="6" required class="input" />
          </div>
          <div class="btn-group" style="justify-content: flex-end;">
            <button class="btn btn-primary" :disabled="pwModal.saving || pwModal.password.length === 0">
              {{ pwModal.saving ? '重置中...' : '确认重置' }}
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
import { apiDelete, apiGet, apiGetCached, apiPost, apiPut, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { AdminUserDevicesResponse, DeviceUnbindLog, Plan, User, UserDevice } from '../../types'
import { formatBytes, formatShortDate, formatTimeShort, resetCycleLabel, shortHWID, statusLabel } from '../../utils/format'
import { serializeBaseline } from '../../utils/panelCloseGuard'

const cachedUsers = peekApiCache<{ users: User[] }>('/api/admin/users')
const cachedPlans = peekApiCache<{ plans: Plan[] }>('/api/admin/plans')
const users = ref<User[]>(cachedUsers?.users || [])
const plans = ref<Plan[]>(cachedPlans?.plans || [])
let unmounted = false
const keyword = ref('')
const statusFilter = ref('')
const saving = ref(false)

const editModal = reactive({ visible: false, userId: 0, username: '', savedMessage: '' })
const editCleanSnapshot = ref('')
const editOriginal = reactive({
  status: 'active',
  plan_id: 0,
  traffic_limit_gb: 0,
  device_limit: 0,
  expires_at: null as string | null,
})
const editForm = reactive({
  status: 'active',
  plan_id: 0,
  traffic_limit_gb: 0,
  device_limit: 0,
  extend_days: 0,
  clear_expiry: false,
  apply_plan_expiry: false,
})
const manualOverrides = reactive({
  traffic_limit_gb: false,
  device_limit: false,
})

function serializeEditForm(): string {
  return serializeBaseline({ ...editForm })
}

const currentEditSnapshot = computed(() => serializeEditForm())

const isEditDirty = computed(
  () => editModal.visible && editCleanSnapshot.value !== '' && currentEditSnapshot.value !== editCleanSnapshot.value,
)

watch(currentEditSnapshot, (next, prev) => {
  if (editModal.visible && prev && next !== prev && next !== editCleanSnapshot.value && editModal.savedMessage) {
    editModal.savedMessage = ''
  }
})

function closeEditModal() {
  editModal.visible = false
  editModal.savedMessage = ''
  editCleanSnapshot.value = ''
}

const selectedPlan = computed<Plan | null>(() => {
  if (!editForm.plan_id) return null
  return plans.value.find((p) => p.id === editForm.plan_id) || null
})

const isPlanSwitching = computed(() => editForm.plan_id > 0 && editForm.plan_id !== editOriginal.plan_id)

const devicesModal = reactive<{
  visible: boolean
  loading: boolean
  busy: boolean
  userId: number
  username: string
  deviceLimit: number
  devices: UserDevice[]
  logs: DeviceUnbindLog[]
}>({
  visible: false,
  loading: false,
  busy: false,
  userId: 0,
  username: '',
  deviceLimit: 0,
  devices: [],
  logs: [],
})

const pwModal = reactive({
  visible: false,
  userId: 0,
  username: '',
  password: '',
  saving: false,
  savedMessage: '',
})

function closePwModal() {
  pwModal.visible = false
  pwModal.password = ''
  pwModal.savedMessage = ''
}

watch(
  () => pwModal.password,
  (next) => {
    if (pwModal.visible && next.length > 0 && pwModal.savedMessage) {
      pwModal.savedMessage = ''
    }
  },
)

const userStats = computed(() => {
  let active = 0
  let inactive = 0
  let totalTraffic = 0
  for (const u of users.value) {
    if (u.status === 'active') active++
    else inactive++
    totalTraffic += u.traffic_used_bytes || 0
  }
  return { active, inactive, totalTraffic }
})

const filteredUsers = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return users.value.filter((u) => {
    if (statusFilter.value && u.status !== statusFilter.value) return false
    if (kw && !u.username.toLowerCase().includes(kw)) return false
    return true
  })
})

function badgeForStatus(st: string) {
  if (st === 'active') return 'badge-success'
  if (st === 'traffic_exceeded') return 'badge-warning'
  return 'badge-danger'
}

function rawTrafficTotal(u: User): number {
  return (u.raw_traffic_up_bytes || 0) + (u.raw_traffic_down_bytes || 0)
}

function rawTrafficTooltip(u: User): string {
  const rawUp = u.raw_traffic_up_bytes || 0
  const rawDown = u.raw_traffic_down_bytes || 0
  return `计费流量：↑ ${formatBytes(u.traffic_up_bytes)} · ↓ ${formatBytes(u.traffic_down_bytes)}（合计 ${formatBytes(u.traffic_used_bytes)}）\n真实原始流量：↑ ${formatBytes(rawUp)} · ↓ ${formatBytes(rawDown)}（合计 ${formatBytes(rawUp + rawDown)}）`
}

async function load(force = false) {
  try {
    const [uRes, pRes] = await Promise.all([
      apiGetCached<{ users: User[] }>('/api/admin/users', {
        force,
        onRevalidate: (fresh) => {
          if (!unmounted) users.value = fresh.users || []
        },
      }),
      apiGetCached<{ plans: Plan[] }>('/api/admin/plans', {
        force,
        onRevalidate: (fresh) => {
          if (!unmounted) plans.value = fresh.plans || []
        },
      }),
    ])
    if (unmounted) return
    users.value = uRes.users || []
    plans.value = pRes.plans || []
  } catch (err: any) {
    showToast(err?.message || '读取成员列表失败', 'error')
  }
}

function openEdit(u: User) {
  const limitGB = u.traffic_limit_bytes > 0 ? Number((u.traffic_limit_bytes / 1024 ** 3).toFixed(2)) : 0
  editModal.userId = u.id
  editModal.username = u.username
  editModal.savedMessage = ''
  editOriginal.status = u.status
  editOriginal.plan_id = u.plan_id || 0
  editOriginal.traffic_limit_gb = limitGB
  editOriginal.device_limit = u.device_limit
  editOriginal.expires_at = u.expires_at || null

  editForm.status = u.status
  editForm.plan_id = u.plan_id || 0
  editForm.traffic_limit_gb = limitGB
  editForm.device_limit = u.device_limit
  editForm.extend_days = 0
  editForm.clear_expiry = false
  editForm.apply_plan_expiry = false
  manualOverrides.traffic_limit_gb = false
  manualOverrides.device_limit = false
  editCleanSnapshot.value = serializeEditForm()
  editModal.visible = true
}

function onManualTrafficLimitInput() {
  if (isPlanSwitching.value && selectedPlan.value) {
    manualOverrides.traffic_limit_gb = Number(editForm.traffic_limit_gb) !== selectedPlan.value.traffic_limit_gb
  } else {
    manualOverrides.traffic_limit_gb = Number(editForm.traffic_limit_gb) !== editOriginal.traffic_limit_gb
  }
}

function onManualDeviceLimitInput() {
  if (isPlanSwitching.value && selectedPlan.value) {
    manualOverrides.device_limit = Number(editForm.device_limit) !== selectedPlan.value.device_limit
  } else {
    manualOverrides.device_limit = Number(editForm.device_limit) !== editOriginal.device_limit
  }
}

function onClearExpiryChange() {
  if (editForm.clear_expiry) {
    editForm.extend_days = 0
    editForm.apply_plan_expiry = false
  }
}

function onExtendDaysInput() {
  if (Number(editForm.extend_days) > 0) {
    editForm.apply_plan_expiry = false
  }
}

function onPlanChange() {
  editForm.clear_expiry = false
  editForm.extend_days = 0
  manualOverrides.traffic_limit_gb = false
  manualOverrides.device_limit = false

  if (isPlanSwitching.value && selectedPlan.value) {
    editForm.traffic_limit_gb = selectedPlan.value.traffic_limit_gb
    editForm.device_limit = selectedPlan.value.device_limit
    editForm.apply_plan_expiry = true
  } else {
    editForm.traffic_limit_gb = editOriginal.traffic_limit_gb
    editForm.device_limit = editOriginal.device_limit
    editForm.apply_plan_expiry = false
  }
}

async function onSaveEdit() {
  if (saving.value) return
  editModal.savedMessage = ''

  const limitGB = Number(editForm.traffic_limit_gb)
  const devLimit = Number(editForm.device_limit)
  const extendDays = Number(editForm.extend_days || 0)
  if (!Number.isFinite(limitGB) || limitGB < 0) {
    showToast('流量上限不能小于 0', 'error')
    return
  }
  if (!Number.isFinite(devLimit) || devLimit < 0 || !Number.isInteger(devLimit)) {
    showToast('最大设备数必须为非负整数', 'error')
    return
  }
  if (!Number.isFinite(extendDays) || extendDays < 0 || !Number.isInteger(extendDays)) {
    showToast('快捷续期天数必须为非负整数', 'error')
    return
  }

  const submittedForm = { ...editForm }
  const payload: Record<string, any> = {}
  const switchingPlan = isPlanSwitching.value

  if (submittedForm.status !== editOriginal.status) {
    payload.status = submittedForm.status
  }

  if (switchingPlan) {
    payload.plan_id = submittedForm.plan_id
    payload.apply_plan_defaults = true
    if (!submittedForm.clear_expiry && !(extendDays > 0)) {
      payload.apply_plan_expiry = submittedForm.apply_plan_expiry
    }
    if (manualOverrides.traffic_limit_gb) {
      payload.traffic_limit_gb = limitGB
    }
    if (manualOverrides.device_limit) {
      payload.device_limit = devLimit
    }
  } else {
    if (manualOverrides.traffic_limit_gb || limitGB !== editOriginal.traffic_limit_gb) {
      payload.traffic_limit_gb = limitGB
    }
    if (manualOverrides.device_limit || devLimit !== editOriginal.device_limit) {
      payload.device_limit = devLimit
    }
  }

  if (submittedForm.clear_expiry) {
    payload.clear_expiry = true
  } else if (extendDays > 0) {
    payload.extend_days = extendDays
  }

  saving.value = true
  try {
    const res = await apiPut<{ user?: User }>(`/api/admin/users/${editModal.userId}`, payload)
    const committedStatus = res?.user ? res.user.status : submittedForm.status
    const committedPlanId = res?.user ? res.user.plan_id || 0 : submittedForm.plan_id
    const committedLimitGB = res?.user
      ? res.user.traffic_limit_bytes > 0
        ? Number((res.user.traffic_limit_bytes / 1024 ** 3).toFixed(2))
        : 0
      : limitGB
    const committedDeviceLimit = res?.user ? res.user.device_limit : devLimit
    const committedExpiresAt = res?.user ? res.user.expires_at || null : editOriginal.expires_at

    editOriginal.status = committedStatus
    editOriginal.plan_id = committedPlanId
    editOriginal.traffic_limit_gb = committedLimitGB
    editOriginal.device_limit = committedDeviceLimit
    editOriginal.expires_at = committedExpiresAt

    // Only apply post-save resets/normalization to fields untouched during flight; preserve any newer edits.
    if (editForm.status === submittedForm.status) editForm.status = committedStatus
    if (editForm.plan_id === submittedForm.plan_id) editForm.plan_id = committedPlanId
    if (editForm.traffic_limit_gb === submittedForm.traffic_limit_gb) editForm.traffic_limit_gb = committedLimitGB
    if (editForm.device_limit === submittedForm.device_limit) editForm.device_limit = committedDeviceLimit
    if (editForm.extend_days === submittedForm.extend_days) editForm.extend_days = 0
    if (editForm.clear_expiry === submittedForm.clear_expiry) editForm.clear_expiry = false
    if (editForm.apply_plan_expiry === submittedForm.apply_plan_expiry) editForm.apply_plan_expiry = false
    manualOverrides.traffic_limit_gb = false
    manualOverrides.device_limit = false

    const committedBaseline = serializeBaseline({
      status: committedStatus,
      plan_id: committedPlanId,
      traffic_limit_gb: committedLimitGB,
      device_limit: committedDeviceLimit,
      extend_days: 0,
      clear_expiry: false,
      apply_plan_expiry: false,
    })
    editCleanSnapshot.value = committedBaseline
    if (serializeEditForm() === committedBaseline) {
      editModal.savedMessage = `成员「${editModal.username}」配置已保存并同步 3x-ui（到期：${formatShortDate(editOriginal.expires_at)}）`
    }
    showToast('成员信息已更新并同步 3x-ui')
    await load()
  } catch (err: any) {
    showToast(err?.message || '更新失败', 'error')
  } finally {
    saving.value = false
  }
}

async function openDevices(u: User) {
  devicesModal.visible = true
  devicesModal.userId = u.id
  devicesModal.username = u.username
  devicesModal.deviceLimit = u.device_limit
  await refreshUserDevices()
}

async function refreshUserDevices() {
  devicesModal.loading = true
  try {
    const res = await apiGet<AdminUserDevicesResponse>(`/api/admin/users/${devicesModal.userId}/devices`)
    devicesModal.devices = res.devices || []
    devicesModal.logs = res.unbind_logs || []
    devicesModal.deviceLimit = res.device_limit
  } catch (err: any) {
    showToast(err?.message || '读取设备列表失败', 'error')
  } finally {
    devicesModal.loading = false
  }
}

async function onAdminKickDevice(dev: UserDevice) {
  if (!window.confirm(`确定强制踢出设备「${dev.device_model || shortHWID(dev.hwid)}」吗？`)) return
  devicesModal.busy = true
  try {
    await apiDelete(`/api/admin/users/${devicesModal.userId}/devices/${dev.id}`)
    showToast('已强制解绑该设备')
    await Promise.all([refreshUserDevices(), load()])
  } catch (err: any) {
    showToast(err?.message || '解绑失败', 'error')
  } finally {
    devicesModal.busy = false
  }
}

async function onClearAllDevices() {
  if (!window.confirm(`确定清空成员「${devicesModal.username}」名下全部已绑设备吗？`)) return
  devicesModal.busy = true
  try {
    await apiDelete(`/api/admin/users/${devicesModal.userId}/devices`)
    showToast('已清空全部设备')
    await Promise.all([refreshUserDevices(), load()])
  } catch (err: any) {
    showToast(err?.message || '清空失败', 'error')
  } finally {
    devicesModal.busy = false
  }
}

async function onToggleStatus(u: User) {
  const nextStatus = u.status === 'active' ? 'disabled' : 'active'
  try {
    await apiPut(`/api/admin/users/${u.id}`, { status: nextStatus })
    showToast(nextStatus === 'active' ? `已启用 ${u.username}` : `已停用 ${u.username}`)
    await load()
  } catch (err: any) {
    showToast(err?.message || '操作失败', 'error')
  }
}

async function onResetTraffic(u: User) {
  if (!window.confirm(`确定重置成员「${u.username}」的全部入站流量吗？`)) return
  try {
    await apiPost(`/api/admin/users/${u.id}/reset-traffic`)
    showToast(`已重置 ${u.username} 的流量`)
    await load()
  } catch (err: any) {
    showToast(err?.message || '重置失败', 'error')
  }
}

async function onResetSub(u: User) {
  if (!window.confirm(`确定重置「${u.username}」的订阅链接和 3x-ui UUID 吗？旧订阅将立即失效，且已绑定的 HWID 设备记录也会同步清空。`)) return
  try {
    await apiPost(`/api/admin/users/${u.id}/reset-sub`)
    showToast(`已重置 ${u.username} 的订阅凭证并清空旧设备`)
    await load()
  } catch (err: any) {
    showToast(err?.message || '重置失败', 'error')
  }
}

function openResetPw(u: User) {
  pwModal.userId = u.id
  pwModal.username = u.username
  pwModal.password = ''
  pwModal.saving = false
  pwModal.savedMessage = ''
  pwModal.visible = true
}

async function onSavePw() {
  if (pwModal.saving || !pwModal.password) return
  pwModal.savedMessage = ''
  const submittedPassword = pwModal.password
  pwModal.saving = true
  try {
    await apiPost(`/api/admin/users/${pwModal.userId}/reset-password`, { new_password: submittedPassword })
    if (pwModal.password === submittedPassword) {
      pwModal.password = ''
      pwModal.savedMessage = `成员「${pwModal.username}」的登录密码已重置，可点击右上角 × 关闭`
    }
    showToast('密码已重置')
  } catch (err: any) {
    showToast(err?.message || '重置密码失败', 'error')
  } finally {
    pwModal.saving = false
  }
}

async function onDelete(u: User) {
  if (!window.confirm(`确定删除成员「${u.username}」并清理其 3x-ui 客户端吗？`)) return
  try {
    await apiDelete(`/api/admin/users/${u.id}`)
    showToast('成员已删除')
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
