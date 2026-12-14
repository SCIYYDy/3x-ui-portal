<template>
  <AppShell>
    <div v-if="data?.announcement" class="banner">
      <strong>公告：</strong>{{ data.announcement }}
    </div>

    <div v-if="loading" class="card" style="text-align: center; color: var(--text-muted);">
      正在加载个人看板...
    </div>

    <template v-else-if="data">
      <div v-if="data.user.status !== 'active'" class="banner banner-danger">
        当前账号状态为 <strong>{{ statusLabel(data.user.status) }}</strong>，订阅链接已暂停服务。如有疑问请联系管理员。
      </div>

      <!-- 概览统计卡片 -->
      <div class="grid-4" style="margin-bottom: 16px;">
        <div class="stat-card">
          <div class="stat-label">当前套餐</div>
          <div class="stat-value" style="font-size: 18px;">
            {{ data.plan?.name || (data.user.role === 'admin' ? '管理员账号' : '未分配') }}
          </div>
          <div class="stat-sub">
            状态：
            <span class="badge" :class="statusBadgeClass(data.user.status)">
              {{ statusLabel(data.user.status) }}
            </span>
          </div>
        </div>

        <div class="stat-card">
          <div class="stat-label">流量使用（多节点汇总）</div>
          <div class="stat-value" style="font-size: 18px;">
            {{ formatBytes(data.user.traffic_used_bytes) }}
            <span style="font-size: 13px; font-weight: 500; color: var(--text-muted);">
              / {{ data.user.traffic_limit_bytes > 0 ? formatBytes(data.user.traffic_limit_bytes) : '不限' }}
            </span>
          </div>
          <div v-if="data.user.traffic_limit_bytes > 0" class="progress">
            <div
              class="progress-fill"
              :class="{ warn: trafficPercent >= 80 && trafficPercent < 95, danger: trafficPercent >= 95 }"
              :style="{ width: `${Math.min(100, trafficPercent)}%` }"
            />
          </div>
          <div class="stat-sub">
            ↑ {{ formatBytes(data.user.traffic_up_bytes) }} · ↓ {{ formatBytes(data.user.traffic_down_bytes) }}
          </div>
        </div>

        <div class="stat-card">
          <div class="stat-label">到期时间 & 下次重置</div>
          <div class="stat-value" style="font-size: 17px;">{{ formatShortDate(data.user.expires_at) }}</div>
          <div class="stat-sub">
            下次重置：{{ data.user.next_reset_at ? formatShortDate(data.user.next_reset_at) : '不自动重置' }}
          </div>
        </div>

        <div class="stat-card">
          <div class="stat-label">设备上限 & 节点数</div>
          <div class="stat-value" style="font-size: 18px;">
            {{ data.user.device_limit > 0 ? `${data.user.device_limit} 台` : '不限' }}
          </div>
          <div class="stat-sub">可用入站节点：{{ data.node_count }} 个</div>
        </div>
      </div>

      <!-- 订阅卡片 -->
      <div class="card">
        <div class="card-header">
          <div>
            <h2 class="card-title">个人统一订阅</h2>
            <div class="form-hint">自动识别 Clash / Mihomo / Shadowrocket / v2rayN 客户端格式，也可按需分别复制。</div>
          </div>
          <button class="btn btn-soft-danger btn-sm" @click="showResetModal = true">
            重置订阅链接
          </button>
        </div>

        <div class="sub-url-box">
          <span class="mono" style="flex: 1;">{{ data.sub_url }}</span>
          <button class="btn btn-primary btn-sm" @click="copySub(data.sub_url, '通用订阅链接')">复制</button>
        </div>

        <div class="btn-group">
          <a class="btn btn-primary" :href="clashImportHref">一键导入 Clash</a>
          <a class="btn btn-primary" :href="shadowrocketImportHref">一键导入 Shadowrocket</a>
          <button class="btn" @click="copySub(data.clash_sub_url, 'Clash YAML 链接')">复制 Clash 链接</button>
          <button class="btn" @click="copySub(data.v2ray_sub_url, 'V2Ray Base64 链接')">复制 V2Ray 链接</button>
          <button class="btn" @click="openQr('通用订阅二维码', data.sub_url)">通用二维码</button>
          <button class="btn" @click="openQr('Shadowrocket 扫码导入', shadowrocketImportHref)">小火箭二维码</button>
        </div>
      </div>

      <!-- 快捷入口 & 安全 -->
      <div class="grid-2" style="margin-top: 16px;">
        <div class="card">
          <div class="card-header">
            <h3 class="card-title">快速开始</h3>
          </div>
          <p style="margin: 0 0 14px; color: var(--text-secondary);">
            初次使用请先下载对应系统的客户端，再按图文教程导入上方订阅链接即可连接。
          </p>
          <div class="btn-group">
            <router-link to="/downloads" class="btn btn-primary">前往软件下载中心</router-link>
            <router-link to="/tutorials" class="btn">查看各平台图文教程</router-link>
          </div>
        </div>

        <div class="card">
          <div class="card-header">
            <h3 class="card-title">账号安全</h3>
          </div>
          <form @submit.prevent="onChangePassword">
            <div class="grid-2" style="gap: 10px;">
              <div class="form-group" style="margin-bottom: 10px;">
                <label class="form-label">当前密码</label>
                <input v-model="pwForm.old_password" type="password" class="input" required />
              </div>
              <div class="form-group" style="margin-bottom: 10px;">
                <label class="form-label">新密码（至少 6 位）</label>
                <input v-model="pwForm.new_password" type="password" class="input" required minlength="6" />
              </div>
            </div>
            <button class="btn" :disabled="pwLoading">{{ pwLoading ? '修改中...' : '修改登录密码' }}</button>
          </form>
        </div>
      </div>
    </template>

    <!-- 二维码弹窗 -->
    <QrModal :visible="qrModal.visible" :title="qrModal.title" :text="qrModal.text" @close="qrModal.visible = false" />

    <!-- 重置订阅二次确认弹窗 -->
    <div v-if="showResetModal" class="modal-backdrop" @click.self="showResetModal = false">
      <div class="modal-box" style="max-width: 440px;">
        <div class="modal-header">
          <h3 class="modal-title">确认重置订阅链接？</h3>
          <button class="btn btn-sm" @click="showResetModal = false">取消</button>
        </div>
        <p style="color: var(--text-secondary); margin-top: 0;">
          重置后，系统会立即生成新的订阅 Token 并同步轮换 3x-ui 节点 UUID。<strong>旧订阅链接和旧节点配置将立刻失效</strong>，您需要在客户端中重新导入新链接。
        </p>
        <div class="btn-group" style="justify-content: flex-end; margin-top: 18px;">
          <button class="btn" @click="showResetModal = false">取消</button>
          <button class="btn btn-danger" :disabled="resetting" @click="onConfirmResetSub">
            {{ resetting ? '正在重置...' : '确认重置' }}
          </button>
        </div>
      </div>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import AppShell from '../components/AppShell.vue'
import QrModal from '../components/QrModal.vue'
import { apiGet, apiPost } from '../api/client'
import { showToast } from '../stores/auth'
import type { DashboardData } from '../types'
import {
  buildClashImportURL,
  buildShadowrocketImportURL,
  copyText,
  formatBytes,
  formatShortDate,
  statusLabel,
} from '../utils/format'

const loading = ref(true)
const data = ref<DashboardData | null>(null)
const showResetModal = ref(false)
const resetting = ref(false)

const qrModal = reactive({
  visible: false,
  title: '',
  text: '',
})

const pwForm = reactive({
  old_password: '',
  new_password: '',
})
const pwLoading = ref(false)

const trafficPercent = computed(() => {
  if (!data.value || data.value.user.traffic_limit_bytes <= 0) return 0
  return (data.value.user.traffic_used_bytes / data.value.user.traffic_limit_bytes) * 100
})

const clashImportHref = computed(() =>
  data.value ? buildClashImportURL(data.value.clash_sub_url, data.value.site_name) : '#',
)

const shadowrocketImportHref = computed(() =>
  data.value ? buildShadowrocketImportURL(data.value.v2ray_sub_url, data.value.site_name) : '#',
)

function statusBadgeClass(st: string) {
  if (st === 'active') return 'badge-success'
  if (st === 'traffic_exceeded') return 'badge-warning'
  return 'badge-danger'
}

async function fetchDashboard() {
  loading.value = true
  try {
    data.value = await apiGet<DashboardData>('/api/member/dashboard')
  } catch (err: any) {
    showToast(err?.message || '加载失败', 'error')
  } finally {
    loading.value = false
  }
}

async function copySub(url: string, label: string) {
  if (await copyText(url)) {
    showToast(`已复制${label}`)
  } else {
    showToast('复制失败，请手动选中复制', 'error')
  }
}

function openQr(title: string, text: string) {
  qrModal.title = title
  qrModal.text = text
  qrModal.visible = true
}

async function onConfirmResetSub() {
  resetting.value = true
  try {
    await apiPost('/api/member/reset-sub')
    showResetModal.value = false
    showToast('订阅链接与节点凭证已重置')
    await fetchDashboard()
  } catch (err: any) {
    showToast(err?.message || '重置失败', 'error')
  } finally {
    resetting.value = false
  }
}

async function onChangePassword() {
  pwLoading.value = true
  try {
    await apiPost('/api/auth/password', pwForm)
    pwForm.old_password = ''
    pwForm.new_password = ''
    showToast('密码已更新')
  } catch (err: any) {
    showToast(err?.message || '修改密码失败', 'error')
  } finally {
    pwLoading.value = false
  }
}

onMounted(fetchDashboard)
</script>
