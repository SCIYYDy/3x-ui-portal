<template>
  <div class="card">
    <div class="card-header">
      <div>
        <h3 class="card-title">成员管理</h3>
        <div class="form-hint">支持启停账号、续期、切换套餐、管理已绑 HWID 设备、重置流量、重置订阅凭证与重置密码。</div>
      </div>
      <input v-model="keyword" class="input" style="max-width: 240px;" placeholder="搜索用户名..." />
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
            <td class="mono">
              <span class="badge" :class="u.device_limit > 0 && u.device_count >= u.device_limit ? 'badge-warning' : 'badge-muted'">
                {{ u.device_count }} / {{ u.device_limit > 0 ? u.device_limit : '不限' }}
              </span>
            </td>
            <td class="mono">
              {{ formatBytes(u.traffic_used_bytes) }} /
              {{ u.traffic_limit_bytes > 0 ? formatBytes(u.traffic_limit_bytes) : '不限' }}
            </td>
            <td>{{ formatShortDate(u.expires_at) }}</td>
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
        </tbody>
      </table>
    </div>

    <!-- 编辑成员弹窗 -->
    <div v-if="editModal.visible" class="modal-backdrop" @click.self="editModal.visible = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3 class="modal-title">编辑成员：{{ editModal.username }}</h3>
          <button class="btn btn-sm" @click="editModal.visible = false">关闭</button>
        </div>
        <form @submit.prevent="onSaveEdit">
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
              <select v-model.number="editForm.plan_id" class="select">
                <option :value="0">不修改</option>
                <option v-for="p in plans" :key="p.id" :value="p.id">{{ p.name }}</option>
              </select>
            </div>
          </div>

          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">流量上限 GB（0 表示不限）</label>
              <input v-model.number="editForm.traffic_limit_gb" type="number" min="0" step="0.5" class="input" />
            </div>
            <div class="form-group">
              <label class="form-label">最大设备数（0 表示不限）</label>
              <input v-model.number="editForm.device_limit" type="number" min="0" class="input" />
            </div>
          </div>

          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">快捷续期（增加天数）</label>
              <input v-model.number="editForm.extend_days" type="number" min="0" class="input" placeholder="例如 30" />
            </div>
            <div class="form-group" style="display: flex; align-items: flex-end; padding-bottom: 8px;">
              <label style="display: flex; align-items: center; gap: 6px; cursor: pointer;">
                <input v-model="editForm.clear_expiry" type="checkbox" />
                设为长期有效（清除到期时间）
              </label>
            </div>
          </div>

          <div class="btn-group" style="justify-content: flex-end;">
            <button type="button" class="btn" @click="editModal.visible = false">取消</button>
            <button class="btn btn-primary" :disabled="saving">{{ saving ? '同步中...' : '保存并同步 3x-ui' }}</button>
          </div>
        </form>
      </div>
    </div>

    <!-- 设备管理弹窗 -->
    <div v-if="devicesModal.visible" class="modal-backdrop" @click.self="devicesModal.visible = false">
      <div class="modal-box wide">
        <div class="modal-header">
          <div>
            <h3 class="modal-title">
              设备管理：{{ devicesModal.username }}
              <span class="badge badge-info" style="margin-left: 6px;">
                {{ devicesModal.devices.length }} / {{ devicesModal.deviceLimit > 0 ? `${devicesModal.deviceLimit} 台` : '不限' }}
              </span>
            </h3>
            <div class="form-hint">管理员强制踢出不受每周自助解绑次数限制。</div>
          </div>
          <div class="btn-group">
            <button
              v-if="devicesModal.devices.length > 0"
              class="btn btn-soft-danger btn-sm"
              :disabled="devicesModal.busy"
              @click="onClearAllDevices"
            >
              清空全部设备
            </button>
            <button class="btn btn-sm" @click="devicesModal.visible = false">关闭</button>
          </div>
        </div>

        <div v-if="devicesModal.loading" style="color: var(--text-muted);">加载设备列表中...</div>
        <template v-else>
          <div v-if="devicesModal.devices.length === 0" style="color: var(--text-muted); font-size: 13px; margin-bottom: 16px;">
            该成员当前暂无已绑定的 HWID 设备。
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

          <div style="border-top: 1px solid var(--border); padding-top: 14px;">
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
      </div>
    </div>

    <!-- 重置密码弹窗 -->
    <div v-if="pwModal.visible" class="modal-backdrop" @click.self="pwModal.visible = false">
      <div class="modal-box" style="max-width: 400px;">
        <div class="modal-header">
          <h3 class="modal-title">重置密码：{{ pwModal.username }}</h3>
          <button class="btn btn-sm" @click="pwModal.visible = false">关闭</button>
        </div>
        <form @submit.prevent="onSavePw">
          <div class="form-group">
            <label class="form-label">新密码（至少 6 位）</label>
            <input v-model="pwModal.password" type="password" minlength="6" required class="input" />
          </div>
          <div class="btn-group" style="justify-content: flex-end;">
            <button type="button" class="btn" @click="pwModal.visible = false">取消</button>
            <button class="btn btn-primary">确认重置</button>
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
import type { AdminUserDevicesResponse, DeviceUnbindLog, Plan, User, UserDevice } from '../../types'
import { formatBytes, formatShortDate, formatTimeShort, shortHWID, statusLabel } from '../../utils/format'

const users = ref<User[]>([])
const plans = ref<Plan[]>([])
const keyword = ref('')
const saving = ref(false)

const editModal = reactive({ visible: false, userId: 0, username: '' })
const editForm = reactive({
  status: 'active',
  plan_id: 0,
  traffic_limit_gb: 0,
  device_limit: 0,
  extend_days: 0,
  clear_expiry: false,
})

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

const pwModal = reactive({ visible: false, userId: 0, username: '', password: '' })

const filteredUsers = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return users.value
  return users.value.filter((u) => u.username.toLowerCase().includes(kw))
})

function badgeForStatus(st: string) {
  if (st === 'active') return 'badge-success'
  if (st === 'traffic_exceeded') return 'badge-warning'
  return 'badge-danger'
}

async function load() {
  try {
    const [uRes, pRes] = await Promise.all([
      apiGet<{ users: User[] }>('/api/admin/users'),
      apiGet<{ plans: Plan[] }>('/api/admin/plans'),
    ])
    users.value = uRes.users || []
    plans.value = pRes.plans || []
  } catch (err: any) {
    showToast(err?.message || '读取成员列表失败', 'error')
  }
}

function openEdit(u: User) {
  editModal.userId = u.id
  editModal.username = u.username
  editForm.status = u.status
  editForm.plan_id = u.plan_id || 0
  editForm.traffic_limit_gb = u.traffic_limit_bytes > 0 ? Number((u.traffic_limit_bytes / 1024 ** 3).toFixed(2)) : 0
  editForm.device_limit = u.device_limit
  editForm.extend_days = 0
  editForm.clear_expiry = false
  editModal.visible = true
}

async function onSaveEdit() {
  saving.value = true
  try {
    const payload: any = {
      status: editForm.status,
      traffic_limit_gb: editForm.traffic_limit_gb,
      device_limit: editForm.device_limit,
      clear_expiry: editForm.clear_expiry,
    }
    if (editForm.plan_id > 0) payload.plan_id = editForm.plan_id
    if (editForm.extend_days > 0) payload.extend_days = editForm.extend_days
    await apiPut(`/api/admin/users/${editModal.userId}`, payload)
    showToast('成员信息已更新并同步 3x-ui')
    editModal.visible = false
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
  pwModal.visible = true
}

async function onSavePw() {
  try {
    await apiPost(`/api/admin/users/${pwModal.userId}/reset-password`, { new_password: pwModal.password })
    showToast('密码已重置')
    pwModal.visible = false
  } catch (err: any) {
    showToast(err?.message || '重置密码失败', 'error')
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

onMounted(load)
</script>
