<template>
  <AppShell>
    <div v-if="data?.announcement" class="banner">
      <span class="banner-icon" aria-hidden="true">
        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
          <circle cx="12" cy="12" r="10" />
          <line x1="12" y1="16" x2="12" y2="12" />
          <line x1="12" y1="8" x2="12.01" y2="8" />
        </svg>
      </span>
      <div><strong>公告：</strong>{{ data.announcement }}</div>
    </div>

    <div v-if="loading" class="card" style="text-align: center; color: var(--text-muted);">
      正在加载个人看板...
    </div>

    <div v-else-if="dashboardError" class="banner banner-danger" role="alert" data-testid="member-dashboard-error">
      {{ dashboardError }}
      <button class="btn btn-sm" type="button" @click="fetchDashboard(true)">重新加载</button>
    </div>

    <template v-else-if="data">
      <div v-if="data.user.status !== 'active'" class="banner banner-danger">
        当前账号状态为 <strong>{{ statusLabel(data.user.status) }}</strong>，订阅链接已暂停服务。如有疑问请联系管理员。
      </div>

      <!-- 首行：紧凑白色全宽摘要卡片（对齐 3X-UI 顶部 4 列汇总条） -->
      <div class="summary-strip cols-4">
        <div class="summary-item">
          <div class="summary-label">当前套餐 & 状态</div>
          <div class="summary-value">
            <span>{{ data.plan?.name || (data.user.role === 'admin' ? '管理员账号' : '未分配') }}</span>
            <span class="badge" :class="statusBadgeClass(data.user.status)">
              {{ statusLabel(data.user.status) }}
            </span>
          </div>
          <div class="summary-sub">账号：{{ data.user.username }}</div>
        </div>

        <div class="summary-item">
          <div class="summary-label">总流量使用</div>
          <div class="summary-value">
            <span>{{ formatBytes(data.user.traffic_used_bytes) }}</span>
            <span class="summary-value-unit">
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
          <div class="summary-sub">
            ↑ {{ formatBytes(data.user.traffic_up_bytes) }} · ↓ {{ formatBytes(data.user.traffic_down_bytes) }}
          </div>
        </div>

        <div class="summary-item">
          <div class="summary-label">到期时间 & 下次重置</div>
          <div class="summary-value">{{ formatShortDate(data.user.expires_at) }}</div>
          <div class="summary-sub">
            下次重置：{{ data.user.next_reset_at ? formatShortDate(data.user.next_reset_at) : '不自动重置' }}
          </div>
        </div>

        <div class="summary-item">
          <div class="summary-label">已绑设备 / 节点数</div>
          <div class="summary-value">
            <span>{{ devicesData ? devicesData.devices.length : data.user.device_count }}</span>
            <span class="summary-value-unit">
              / {{ data.user.device_limit > 0 ? `${data.user.device_limit} 台` : '不限' }}
            </span>
          </div>
          <div class="summary-sub">套餐入口：{{ data.node_count }} 个</div>
        </div>
      </div>

      <!-- 第二行：全宽通用订阅地址卡片 -->
      <div class="card">
        <div class="card-header" style="margin-bottom: 8px;">
          <div>
            <h2 class="card-title">通用订阅地址</h2>
            <div class="form-hint">
              客户端通过此链接获取配置。实际下发条目取决于订阅格式和客户端内核。遇到“无兼容节点”时，请联系管理员核对套餐的分发范围。
            </div>
          </div>
        </div>

        <div v-if="!hasPlan" class="banner banner-warning sub-no-plan-banner" role="alert">
          <span class="banner-icon banner-icon-warning" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
              <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
              <line x1="12" y1="9" x2="12" y2="13" />
              <line x1="12" y1="17" x2="12.01" y2="17" />
            </svg>
          </span>
          <div class="sub-no-plan-body">
            <div class="sub-no-plan-title">当前账号暂未分配套餐，暂无订阅入口</div>
            <div class="sub-no-plan-desc">
              <template v-if="data.user.role === 'admin'">
                请前往
                <router-link to="/admin/users" class="inline-link">成员管理</router-link>
                为当前账号分配套餐，或使用已绑定套餐的成员账号订阅链接。
              </template>
              <template v-else>
                请联系管理员为您分配套餐后再复制订阅。
              </template>
            </div>
          </div>
        </div>

        <div v-if="hasPlan && data.node_count === 0 && subscriptionTargets.every(({ target }) => data?.target_counts?.[target] === 0)" class="banner banner-warning" role="status">套餐中暂无可下发入口，请联系管理员检查节点映射。</div>

        <div v-if="hasPlan" class="form-hint" data-testid="member-target-counts">{{ targetSummary }}</div>
        <div class="sub-url-box" :class="{ 'is-disabled': !hasPlan }" :aria-disabled="!hasPlan ? 'true' : undefined">
          <span class="mono sub-url-text">{{ data.sub_url }}</span>
        </div>

        <div class="sub-actions-row">
          <div class="btn-group">
            <button
              type="button"
              class="btn btn-primary"
              :disabled="!hasPlan"
              :title="!hasPlan ? '当前账号暂未分配套餐，暂无订阅入口' : '复制通用订阅链接'"
              @click="copySub(data.sub_url, '订阅链接')"
            >
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
                <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
              </svg>
              复制订阅链接
            </button>
            <button
              type="button"
              class="btn"
              :disabled="!hasPlan"
              :title="!hasPlan ? '当前账号暂未分配套餐，暂无订阅入口' : '显示通用订阅二维码'"
              @click="openQr('通用订阅二维码', data.sub_url)"
            >
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <rect x="3" y="3" width="7" height="7" rx="1" />
                <rect x="14" y="3" width="7" height="7" rx="1" />
                <rect x="3" y="14" width="7" height="7" rx="1" />
                <path d="M14 14h3v3h-3z" />
                <path d="M18 18h3v3h-3z" />
                <path d="M18 14h3" />
                <path d="M14 21h3" />
              </svg>
              显示二维码
            </button>
          </div>

          <button type="button" class="btn btn-soft-danger" @click="showResetModal = true">
            重置订阅
          </button>
        </div>

        <details class="sub-fallback-details" :class="{ 'is-disabled': !hasPlan }">
          <summary>客户端无法自动识别格式？展开手动复制</summary>
          <div class="sub-fallback-actions">
            <button
              v-for="link in manualSubscriptions"
              :key="link.target"
              type="button"
              class="text-action-btn"
              :data-target="link.target"
              :disabled="!hasPlan || data.target_counts?.[link.target] === 0"
              @click="copySub(link.url, link.name + '订阅链接')"
            >{{ data.target_counts?.[link.target] === 0 ? link.name + ' 无兼容节点' : '复制 ' + link.name }}</button>
          </div>
        </details>
      </div>

      <!-- 第三行：节点入口探测与我的设备（HWID） -->
      <div class="card">
        <div class="card-header">
          <div>
            <h3 class="card-title">节点入口探测</h3>
            <div class="form-hint">
              入口仅检测 TCP 连接或 TLS 握手。业务请求的验证结果单独列出。
              <span v-if="nodesLastProbedAt"> · 最近检测：{{ formatTimeShort(nodesLastProbedAt) }}</span>
            </div>
          </div>
          <button class="btn btn-sm" :disabled="nodesLoading" @click="fetchNodesStatus(true)">
            {{ nodesLoading ? '刷新中...' : '刷新状态' }}
          </button>
        </div>

        <div v-if="nodesError" class="banner banner-warning" role="alert">{{ nodesError }}</div>
        <div v-if="nodesLoading && !nodeStatuses.length" class="form-hint">正在读取入口探测结果…</div>
        <div v-else-if="!nodesError && nodeStatuses.length === 0" style="color: var(--text-muted); font-size: 13px;">
          当前套餐暂未分配可探测节点。
        </div>
        <div v-if="nodeStatuses.length" class="node-status-grid">
          <div v-for="node in nodeStatuses" :key="`${node.inbound_id}-${node.name}`" class="node-status-item">
            <div class="node-status-top">
              <div class="node-status-name">
                <span class="status-dot" :class="`status-dot-${node.status}`" />
                <span style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">{{ node.name }}</span>
              </div>
              <span class="badge" :class="probeBadgeClass(node.status)">
                {{ probeStatusLabel(node.status) }}
              </span>
            </div>
            <div class="node-status-meta">
              <div style="display: flex; align-items: center; gap: 4px; flex-wrap: wrap;">
                <span class="badge badge-purple">{{ node.protocol }}</span>
                <span class="badge badge-success">{{ node.network.toUpperCase() }}</span>
                <span v-if="node.security && node.security !== 'none'" class="badge badge-info">{{ node.security.toUpperCase() }}</span>
              </div>
              <span class="mono">
                <template v-if="node.status === 'online' || node.status === 'degraded'">
                  {{ node.latency_ms }} ms
                </template>
                <template v-else-if="node.status === 'offline'">不可达</template>
                <template v-else>待测</template>
              </span>
            </div>
            <div class="node-status-meta"><span>{{ node.probe_mode?.toUpperCase() || 'TCP/TLS' }} 入口探测</span></div>
            <div class="node-status-meta"><strong>业务请求：{{ businessLabel(node.protocol_status, node.protocol_evidence) }}</strong></div>
            <div class="node-status-meta">
              <span>近 10 次入口可达率：<strong>{{ node.checked_at ? `${node.uptime_pct}%` : '-' }}</strong></span>
              <span>{{ formatTimeShort(node.checked_at) }}</span>
            </div>
          </div>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <div>
            <h3 class="card-title">
              我的设备（HWID）
              <span v-if="devicesData" class="badge badge-purple">
                {{ devicesData.devices.length }} / {{ devicesData.device_limit > 0 ? `${devicesData.device_limit} 台` : '不限' }}
              </span>
            </h3>
            <div v-if="devicesData" class="form-hint" style="line-height: 1.6;">
              当前策略：<strong>{{ hwidModeLabel(devicesData.hwid_enforce_mode) }}</strong>
              <template v-if="devicesData.hwid_enforce_mode === 'track'">（携带 X-HWID 的客户端自动计入设备上限，老客户端兼容放行）</template>
              <template v-else-if="devicesData.hwid_enforce_mode === 'strict'">（仅允许携带 X-HWID 的客户端拉取订阅，推荐 Clash Mi 并开启 X-HWID 开关）</template>
              <template v-else>（当前未启用 HWID 拦截）</template>
              ·
              <template v-if="devicesData.self_unbind_weekly_limit > 0">
                近 7 天剩余自助解绑：<strong>{{ devicesData.self_unbind_remaining_7d }} / {{ devicesData.self_unbind_weekly_limit }} 次</strong>
              </template>
              <template v-else>
                成员自助解绑已关闭（需联系管理员解绑）
              </template>
            </div>
            <div class="form-hint" style="line-height: 1.6;">
              说明：标准版 Clash Verge Rev 默认不上报 <code>X-HWID</code>，设备列表不会自动刷新；请使用支持 <code>X-HWID</code> 的客户端（推荐
              <a href="https://github.com/KaringX/clashmi" target="_blank" rel="noopener noreferrer" class="inline-link">Clash Mi</a>，并在订阅配置中开启 <code>X-HWID</code> 开关后刷新一次订阅）。
            </div>
          </div>
          <button class="btn btn-sm" :disabled="devicesLoading" @click="fetchDevices(true)">
            {{ devicesLoading ? '刷新中...' : '刷新设备' }}
          </button>
        </div>

        <div v-if="!devicesData || devicesData.devices.length === 0" style="color: var(--text-muted); font-size: 13px; line-height: 1.6;">
          暂无已记录的 HWID 设备。请使用支持 <code>X-HWID</code> 的客户端（推荐
          <a href="https://github.com/KaringX/clashmi" target="_blank" rel="noopener noreferrer" class="inline-link">Clash Mi</a>，并在订阅配置中开启 <code>X-HWID</code> 开关后刷新一次订阅；也支持 Hiddify、Happ 等）完成登记。
        </div>
        <div v-else class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>设备型号</th>
                <th>系统 / 版本</th>
                <th>客户端版本</th>
                <th>设备标识 (HWID)</th>
                <th>最近活跃</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="dev in devicesData.devices" :key="dev.id">
                <td><strong>{{ dev.device_model || '未知型号' }}</strong></td>
                <td>
                  {{ dev.device_os || '-' }}
                  <span v-if="dev.os_version" style="color: var(--text-muted);">{{ dev.os_version }}</span>
                </td>
                <td class="mono">{{ dev.app_version || '-' }}</td>
                <td class="mono" :title="dev.hwid">{{ shortHWID(dev.hwid) }}</td>
                <td>
                  <div>{{ formatTimeShort(dev.last_seen_at) }}</div>
                  <div v-if="dev.last_ip" class="mono" style="color: var(--text-muted); font-size: 11px;">{{ dev.last_ip }}</div>
                </td>
                <td>
                  <button
                    class="btn btn-soft-danger btn-sm"
                    :disabled="devicesData.self_unbind_weekly_limit <= 0 || devicesData.self_unbind_remaining_7d <= 0"
                    :title="devicesData.self_unbind_weekly_limit <= 0 ? '站点未开启自助解绑' : devicesData.self_unbind_remaining_7d <= 0 ? '近 7 天自助解绑次数已用完' : '解绑此设备释放名额'"
                    @click="openUnbindModal(dev)"
                  >
                    解绑
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <!-- 底部两列：快速开始 & 账号安全 -->
      <div class="grid-2" style="margin-top: 12px;">
        <div class="card">
          <div class="card-header">
            <h3 class="card-title">快速开始</h3>
          </div>
          <p style="margin: 0 0 12px; font-size: 13px; color: var(--text-secondary);">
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
    <PanelModal
      :visible="showResetModal"
      title="确认重置订阅链接？"
      :busy="resetting"
      box-style="max-width: 460px;"
      test-id="dashboard-reset-sub-modal"
      @close="showResetModal = false"
    >
      <p style="color: var(--text-secondary); margin-top: 0; font-size: 13.5px;">
        重置后，系统会立即生成新的订阅 Token、同步轮换 3x-ui 节点 UUID，并<strong>同步清空当前已绑定的全部 HWID 设备记录</strong>（避免旧设备或泄露端继续占用设备名额）。<strong>旧订阅链接和旧节点配置将立刻失效</strong>，您需要在客户端中重新导入新链接。
      </p>
      <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
        <button type="button" class="btn btn-danger" :disabled="resetting" @click="onConfirmResetSub">
          {{ resetting ? '正在重置...' : '确认重置并清空设备' }}
        </button>
      </div>
    </PanelModal>

    <!-- 解绑设备二次确认弹窗 -->
    <PanelModal
      :visible="Boolean(unbindTarget)"
      title="确认解绑设备？"
      :busy="unbinding"
      box-style="max-width: 440px;"
      test-id="dashboard-unbind-device-modal"
      @close="unbindTarget = null"
    >
      <p v-if="unbindTarget" style="color: var(--text-secondary); margin-top: 0; font-size: 13.5px;">
        确定解绑设备 <strong>{{ unbindTarget.device_model || shortHWID(unbindTarget.hwid) }}</strong> 吗？解绑后会立即释放一个设备名额，并消耗 1 次近 7 天自助解绑额度（当前剩余 {{ devicesData?.self_unbind_remaining_7d ?? 0 }} 次）。
      </p>
      <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
        <button type="button" class="btn btn-danger" :disabled="unbinding" @click="onConfirmUnbind">
          {{ unbinding ? '解绑中...' : '确认解绑' }}
        </button>
      </div>
    </PanelModal>
  </AppShell>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { businessLabel } from '../utils/publishRoute'
import AppShell from '../components/AppShell.vue'
import PanelModal from '../components/PanelModal.vue'
import QrModal from '../components/QrModal.vue'
import { apiDelete, apiGetCached, apiPost, peekApiCache } from '../api/client'
import { authState, showToast } from '../stores/auth'
import type {
  DashboardData,
  MemberDevicesResponse,
  MemberNodeStatus,
  MemberNodesStatusResponse,
  UserDevice,
} from '../types'
import {
  copyText,
  formatBytes,
  formatShortDate,
  formatTimeShort,
  hwidModeLabel,
  probeStatusLabel,
  shortHWID,
  statusLabel,
} from '../utils/format'

const cachedDashboard = peekApiCache<DashboardData>('/api/member/dashboard')
const cachedDevices = peekApiCache<MemberDevicesResponse>('/api/member/devices')
const cachedNodes = peekApiCache<MemberNodesStatusResponse>('/api/member/nodes/status')

const dashboardError = ref('')
const loading = ref(!cachedDashboard)
const data = ref<DashboardData | null>(cachedDashboard || null)
const showResetModal = ref(false)
const resetting = ref(false)

const devicesLoading = ref(false)
const devicesData = ref<MemberDevicesResponse | null>(cachedDevices || null)
const unbindTarget = ref<UserDevice | null>(null)
const unbinding = ref(false)

const nodesError = ref('')
const nodesLoading = ref(false)
const nodeStatuses = ref<MemberNodeStatus[]>(cachedNodes?.nodes || [])
const nodesLastProbedAt = ref<string | null>(cachedNodes?.last_probed_at || null)
let unmounted = false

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

const hasPlan = computed(() => {
  if (!data.value) return false
  return data.value.user.plan_id != null && data.value.plan !== null
})

const subscriptionTargets = [
  { target: 'generic_uri', name: '通用 URI（V2Ray 格式）', url: 'v2ray_sub_url' },
  { target: 'xray_uri', name: 'Xray URI', url: 'xray_sub_url' },
  { target: 'mihomo_yaml', name: 'Mihomo YAML（Clash 格式）', url: 'clash_sub_url' },
  { target: 'mihomo_uri', name: 'Mihomo URI', url: 'mihomo_uri_sub_url' },
] as const

const manualSubscriptions = computed(() => subscriptionTargets.flatMap(({ target, name, url }) => {
  const href = data.value?.[url]
  return href ? [{ target, name, url: href }] : []
}))

const targetSummary = computed(() => {
  const counts = data.value?.target_counts
  if (!counts) return '各目标的兼容节点数待确认。'
  return subscriptionTargets.map(({ target, name }) => {
    const n = counts[target]
    if (typeof n !== 'number' || !Number.isSafeInteger(n) || n < 0) return name + ' 待确认'
    return name + (n === 0 ? ' 无兼容节点' : ' 可导出 ' + n + ' 个')
  }).join(' · ')
})

const trafficPercent = computed(() => {
  if (!data.value || data.value.user.traffic_limit_bytes <= 0) return 0
  return (data.value.user.traffic_used_bytes / data.value.user.traffic_limit_bytes) * 100
})

function statusBadgeClass(st: string) {
  if (st === 'active') return 'badge-success'
  if (st === 'traffic_exceeded') return 'badge-warning'
  return 'badge-danger'
}

function probeBadgeClass(st: string) {
  if (st === 'online') return 'badge-success'
  if (st === 'degraded') return 'badge-warning'
  if (st === 'offline') return 'badge-danger'
  return 'badge-muted'
}

async function fetchDashboard(force = false) {
  if (!data.value) {
    loading.value = true
  }
  const onError = (err: unknown) => {
    if (unmounted) return
    data.value = null
    dashboardError.value = err instanceof Error ? err.message : '读取成员看板失败，请重新加载。'
  }
  try {
    const res = await apiGetCached<DashboardData>('/api/member/dashboard', {
      force,
      onRevalidateError: onError,
      onRevalidate: (fresh) => {
        if (!unmounted) {
          dashboardError.value = ''
          data.value = fresh
          authState.user = fresh.user
        }
      },
    })
    if (!unmounted) {
      dashboardError.value = ''
      data.value = res
      authState.user = res.user
    }
  } catch (err) {
    onError(err)
  } finally {
    loading.value = false
  }
}

async function fetchDevices(force = false) {
  if (force || !devicesData.value) {
    devicesLoading.value = true
  }
  try {
    const res = await apiGetCached<MemberDevicesResponse>('/api/member/devices', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted) devicesData.value = fresh
      },
    })
    if (!unmounted) devicesData.value = res
  } catch (err: any) {
    showToast(err?.message || '读取设备列表失败', 'error')
  } finally {
    devicesLoading.value = false
  }
}

async function fetchNodesStatus(force = false) {
  nodesError.value = ''
  if (force || nodeStatuses.value.length === 0) {
    nodesLoading.value = true
  }
  try {
    const res = await apiGetCached<MemberNodesStatusResponse>('/api/member/nodes/status', {
      force,
      onRevalidate: (fresh) => {
        if (unmounted) return
        nodeStatuses.value = fresh.nodes || []
        nodesLastProbedAt.value = fresh.last_probed_at || null
      },
    })
    if (unmounted) return
    nodeStatuses.value = res.nodes || []
    nodesLastProbedAt.value = res.last_probed_at || null
  } catch (err: any) {
    nodesError.value = '入口探测读取失败：' + (err?.message || '请重试') + (nodeStatuses.value.length ? '（保留上次结果）' : '')
  } finally {
    nodesLoading.value = false
  }
}

async function copySub(url: string, label: string) {
  if (!hasPlan.value) return
  if (await copyText(url)) {
    showToast(`已复制${label}`)
  } else {
    showToast('复制失败，请手动选中复制', 'error')
  }
}

function openQr(title: string, text: string) {
  if (!hasPlan.value) return
  qrModal.title = title
  qrModal.text = text
  qrModal.visible = true
}

function openUnbindModal(dev: UserDevice) {
  unbindTarget.value = dev
}

async function onConfirmUnbind() {
  if (unbinding.value || !unbindTarget.value) return
  unbinding.value = true
  try {
    await apiDelete(`/api/member/devices/${unbindTarget.value.id}`)
    unbindTarget.value = null
    showToast('设备已解绑，名额已释放')
    await fetchDevices(true)
  } catch (err: any) {
    showToast(err?.message || '解绑失败', 'error')
  } finally {
    unbinding.value = false
  }
}

async function onConfirmResetSub() {
  if (resetting.value) return
  resetting.value = true
  try {
    await apiPost('/api/member/reset-sub')
    showResetModal.value = false
    showToast('订阅链接、节点凭证已重置，旧设备记录已清空')
    await Promise.all([fetchDashboard(true), fetchDevices(true)])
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

onMounted(() => {
  Promise.all([fetchDashboard(), fetchDevices(), fetchNodesStatus()])
})
onBeforeUnmount(() => {
  unmounted = true
})
</script>
