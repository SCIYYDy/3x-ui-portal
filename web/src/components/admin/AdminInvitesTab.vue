<template>
  <div>
    <!-- 顶部紧凑统计摘要卡 -->
    <div class="summary-strip cols-3">
      <div class="summary-item">
        <div class="summary-label">邀请码总数</div>
        <div class="summary-value">{{ invites.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">当前有效</div>
        <div class="summary-value">{{ inviteStats.active }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">累计使用次数</div>
        <div class="summary-value">{{ inviteStats.totalUsed }}</div>
      </div>
    </div>

    <!-- 主表格卡片 -->
    <div class="card">
      <div class="table-toolbar">
        <div class="table-toolbar-left">
          <button class="btn btn-primary" @click="openCreate">+ 生成邀请码</button>
          <div class="search-input-wrap">
            <span class="search-input-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="11" cy="11" r="8" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
            </span>
            <input v-model="keyword" class="input search-input" placeholder="搜索邀请码或备注..." />
          </div>
        </div>
      </div>

      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>邀请码</th>
              <th>绑定套餐</th>
              <th>已用 / 上限</th>
              <th>过期时间</th>
              <th>状态</th>
              <th>备注</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="inv in filteredInvites" :key="inv.id">
              <td class="mono"><strong>{{ inv.code }}</strong></td>
              <td><span class="badge badge-info">{{ inv.plan_name || `#${inv.plan_id}` }}</span></td>
              <td>
                <span class="badge badge-purple mono">{{ inv.used_count }} / {{ inv.max_uses === 0 ? '∞' : inv.max_uses }}</span>
              </td>
              <td>{{ formatDate(inv.expires_at) }}</td>
              <td>
                <span class="badge" :class="inv.status === 'active' ? 'badge-success' : 'badge-danger'">
                  {{ inv.status === 'active' ? '有效' : '已作废' }}
                </span>
              </td>
              <td>{{ inv.note || '-' }}</td>
              <td>
                <div class="btn-group">
                  <button class="btn btn-sm" @click="copyInviteLink(inv.code)">复制注册链接</button>
                  <button class="btn btn-sm" @click="viewUsages(inv)">使用记录</button>
                  <button v-if="inv.status === 'active'" class="btn btn-soft-danger btn-sm" @click="onRevoke(inv)">作废</button>
                  <button class="btn btn-sm" @click="onDelete(inv)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="filteredInvites.length === 0">
              <td colspan="7" style="text-align: center; color: var(--text-muted);">暂无邀请码</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 生成邀请码弹窗 -->
    <div v-if="showCreate" class="modal-backdrop" @click.self="showCreate = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3 class="modal-title">生成邀请码</h3>
          <button class="btn btn-sm" @click="showCreate = false">关闭</button>
        </div>
        <form @submit.prevent="onCreate">
          <div class="form-group">
            <label class="form-label">绑定套餐</label>
            <select v-model.number="createForm.plan_id" class="select" required>
              <option v-for="p in plans" :key="p.id" :value="p.id">{{ p.name }}</option>
            </select>
          </div>
          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">自定义邀请码（留空则自动随机生成）</label>
              <input v-model="createForm.code" class="input mono" placeholder="可选，如 TEAM2026" />
            </div>
            <div class="form-group">
              <label class="form-label">批量生成数量（未自定义时生效）</label>
              <input v-model.number="createForm.count" type="number" min="1" max="50" class="input" :disabled="!!createForm.code" />
            </div>
          </div>
          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">最大使用次数（0 表示不限）</label>
              <input v-model.number="createForm.max_uses" type="number" min="0" class="input" />
            </div>
            <div class="form-group">
              <label class="form-label">有效天数（0 表示长期有效）</label>
              <input v-model.number="createForm.expire_days" type="number" min="0" class="input" />
            </div>
          </div>
          <div class="form-group">
            <label class="form-label">备注</label>
            <input v-model="createForm.note" class="input" placeholder="例如：新入职研发同学" />
          </div>
          <div class="btn-group" style="justify-content: flex-end;">
            <button type="button" class="btn" @click="showCreate = false">取消</button>
            <button class="btn btn-primary" :disabled="creating">{{ creating ? '生成中...' : '确认生成' }}</button>
          </div>
        </form>
      </div>
    </div>

    <!-- 使用记录弹窗 -->
    <div v-if="usageModal.visible" class="modal-backdrop" @click.self="usageModal.visible = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3 class="modal-title">邀请码 {{ usageModal.code }} 使用记录</h3>
          <button class="btn btn-sm" @click="usageModal.visible = false">关闭</button>
        </div>
        <div class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>注册用户</th>
                <th>使用时间</th>
                <th>客户端 IP</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="u in usageModal.usages" :key="u.id">
                <td><strong>{{ u.username }}</strong></td>
                <td>{{ formatDate(u.used_at) }}</td>
                <td class="mono">{{ u.client_ip || '-' }}</td>
              </tr>
              <tr v-if="usageModal.usages.length === 0">
                <td colspan="3" style="text-align: center; color: var(--text-muted);">暂无使用记录</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { apiDelete, apiGet, apiGetCached, apiPost, peekApiCache } from '../../api/client'
import { authState, showToast } from '../../stores/auth'
import type { InviteCode, InviteUsage, Plan } from '../../types'
import { copyText, formatDate } from '../../utils/format'

const cachedInvites = peekApiCache<{ invites: InviteCode[] }>('/api/admin/invites')
const cachedPlans = peekApiCache<{ plans: Plan[] }>('/api/admin/plans')
const invites = ref<InviteCode[]>(cachedInvites?.invites || [])
const plans = ref<Plan[]>(cachedPlans?.plans || [])
let unmounted = false
const keyword = ref('')
const showCreate = ref(false)
const creating = ref(false)

const inviteStats = computed(() => {
  let active = 0
  let totalUsed = 0
  for (const inv of invites.value) {
    if (inv.status === 'active') active++
    totalUsed += inv.used_count || 0
  }
  return { active, totalUsed }
})

const filteredInvites = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return invites.value
  return invites.value.filter(
    (inv) => inv.code.toLowerCase().includes(kw) || (inv.note || '').toLowerCase().includes(kw),
  )
})

const createForm = reactive({
  plan_id: 0,
  code: '',
  count: 1,
  max_uses: 1,
  expire_days: 7,
  note: '',
})

const usageModal = reactive({
  visible: false,
  code: '',
  usages: [] as InviteUsage[],
})

async function load(force = false) {
  try {
    const [invRes, planRes] = await Promise.all([
      apiGetCached<{ invites: InviteCode[] }>('/api/admin/invites', {
        force,
        onRevalidate: (fresh) => {
          if (!unmounted) invites.value = fresh.invites || []
        },
      }),
      apiGetCached<{ plans: Plan[] }>('/api/admin/plans', {
        force,
        onRevalidate: (fresh) => {
          if (unmounted) return
          plans.value = fresh.plans || []
          if (!createForm.plan_id && plans.value.length > 0) {
            createForm.plan_id = plans.value[0].id
          }
        },
      }),
    ])
    if (unmounted) return
    invites.value = invRes.invites || []
    plans.value = planRes.plans || []
    if (!createForm.plan_id && plans.value.length > 0) {
      createForm.plan_id = plans.value[0].id
    }
  } catch (err: any) {
    showToast(err?.message || '读取邀请码失败', 'error')
  }
}

function openCreate() {
  if (plans.value.length === 0) {
    showToast('请先在「套餐管理」中创建至少一个套餐', 'error')
    return
  }
  createForm.code = ''
  createForm.count = 1
  createForm.max_uses = 1
  createForm.expire_days = 7
  createForm.note = ''
  createForm.plan_id = plans.value[0].id
  showCreate.value = true
}

async function onCreate() {
  creating.value = true
  try {
    const res = await apiPost<{ invites: InviteCode[] }>('/api/admin/invites', createForm)
    showToast(`成功生成 ${res.invites.length} 个邀请码`)
    showCreate.value = false
    await load()
  } catch (err: any) {
    showToast(err?.message || '生成失败', 'error')
  } finally {
    creating.value = false
  }
}

async function copyInviteLink(code: string) {
  const base = authState.publicBaseURL || window.location.origin
  const url = `${base}/register?code=${encodeURIComponent(code)}`
  if (await copyText(url)) {
    showToast('已复制带邀请码的注册链接')
  }
}

async function viewUsages(inv: InviteCode) {
  try {
    const res = await apiGet<{ usages: InviteUsage[] }>(`/api/admin/invites/${inv.id}/usages`)
    usageModal.code = inv.code
    usageModal.usages = res.usages || []
    usageModal.visible = true
  } catch (err: any) {
    showToast(err?.message || '读取使用记录失败', 'error')
  }
}

async function onRevoke(inv: InviteCode) {
  if (!window.confirm(`确定作废邀请码 ${inv.code} 吗？`)) return
  try {
    await apiPost(`/api/admin/invites/${inv.id}/revoke`)
    showToast('邀请码已作废')
    await load()
  } catch (err: any) {
    showToast(err?.message || '作废失败', 'error')
  }
}

async function onDelete(inv: InviteCode) {
  if (!window.confirm(`确定删除邀请码 ${inv.code} 吗？`)) return
  try {
    await apiDelete(`/api/admin/invites/${inv.id}`)
    showToast('已删除')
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
