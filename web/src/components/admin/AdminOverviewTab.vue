<template>
  <div class="overview-page" data-testid="admin-overview-page">
    <!-- 顶部功能分组导航（复用软件下载/使用教程同一套 AntD 5 .tabs / .tab-btn 样式） -->
    <div class="overview-tabs-card">
      <div class="tabs overview-tabs" role="tablist" aria-label="运维概览功能分组">
        <button
          v-for="tab in overviewTabs"
          :key="tab.key"
          type="button"
          role="tab"
          class="tab-btn"
          :class="{ active: activeTab === tab.key }"
          :aria-selected="activeTab === tab.key"
          :data-testid="`overview-tab-${tab.key}`"
          @click="onSelectTab(tab.key)"
        >
          {{ tab.label }}
        </button>
      </div>
    </div>

    <!-- 分组 1：概览（运行状态、同步、四项核心指标 + 完整流量监控图表与操作） -->
    <div v-show="activeTab === 'overview'" data-testid="overview-panel-overview">
      <div v-if="loading && !overview" class="card" style="color: var(--text-muted); margin-bottom: 12px;">加载统计概览中...</div>
      <template v-else-if="overview">
        <!-- 首行：全宽 3X-UI 同款状态操作条卡片 -->
        <div class="status-bar-card">
          <div class="status-bar-left">
            <span class="status-pill">
              <span class="status-pill-dot" :class="overview.xui.connected ? 'is-online' : 'is-offline'" />
              <span>
                {{ overview.xui.connected ? `3x-ui 运行中 · ${overview.xui.version || 'v3'}` : '3x-ui 未连接' }}
              </span>
            </span>
            <span v-if="overview.xui.connected" class="status-bar-meta mono">
              入站 {{ overview.xui.inbound_count ?? 0 }}
            </span>
            <span v-if="overview.xui.base_url" class="status-bar-meta mono overview-url-meta">
              {{ overview.xui.base_url }}
            </span>
            <span v-else class="status-bar-meta">
              尚未配置 3x-ui 地址（请前往系统设置）
            </span>
            <span v-if="!overview.xui.connected && overview.xui.error" class="status-bar-meta" style="color: var(--danger);">
              {{ overview.xui.error }}
            </span>
            <button
              v-if="probeSummary.offline > 0 || probeSummary.degraded > 0"
              type="button"
              class="badge overview-probe-alert"
              :class="probeSummary.offline > 0 ? 'badge-danger' : 'badge-warning'"
              data-testid="overview-probe-alert"
              title="点击前往节点探测查看异常详情"
              @click="onSelectTab('probe')"
            >
              <template v-if="probeSummary.offline > 0">入口不可达 {{ probeSummary.offline }}</template>
              <template v-if="probeSummary.offline > 0 && probeSummary.degraded > 0"> · </template>
              <template v-if="probeSummary.degraded > 0">高延迟 {{ probeSummary.degraded }}</template>
            </button>
          </div>

          <div class="status-bar-actions">
            <button class="btn btn-outline-primary btn-sm" :disabled="syncing" @click="onSyncNow">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polyline points="23 4 23 10 17 10" />
                <polyline points="1 20 1 14 7 14" />
                <path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15" />
              </svg>
              {{ syncing ? '同步中...' : '同步流量' }}
            </button>
            <button class="btn btn-sm" :disabled="probing" @click="onProbeNow">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />
              </svg>
              {{ probing ? '探活中...' : '立即探活' }}
            </button>
            <button class="btn btn-sm" :disabled="testing" @click="onTestXUI">
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M5 12.55a11 11 0 0 1 14.08 0" />
                <path d="M1.42 9a16 16 0 0 1 21.16 0" />
                <path d="M8.53 16.11a6 6 0 0 1 6.95 0" />
                <line x1="12" y1="20" x2="12.01" y2="20" />
              </svg>
              {{ testing ? '测试中...' : '测试连接' }}
            </button>
          </div>
        </div>

        <!-- 最近同步信息轻提示条（如有） -->
        <div v-if="overview.last_sync" class="banner" style="padding: 8px 16px;">
          <span class="banner-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <circle cx="12" cy="12" r="10" />
              <polyline points="12 6 12 12 16 14" />
            </svg>
          </span>
          <div style="font-size: 12.5px; color: var(--text-secondary);">
            上次流量同步：<strong>{{ formatDate(overview.last_sync.completed_at) }}</strong> ·
            同步成员 {{ overview.last_sync.synced_users }} 人 ·
            超流停用 {{ overview.last_sync.disabled_exceeded }} ·
            到期停用 {{ overview.last_sync.disabled_expired }} ·
            周期重置 {{ overview.last_sync.reset_users }}
          </div>
        </div>

        <!-- 4 列等宽关键指标卡片（对齐 3X-UI 系统状态 4 卡；窄屏优先 2×2 紧凑排布，极窄单列） -->
        <div class="grid-4 overview-stat-grid" data-testid="overview-stat-grid">
          <div class="stat-card overview-stat-card">
            <div class="stat-label">
              <span class="stat-label-icon" aria-hidden="true">
                <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
                  <circle cx="9" cy="7" r="4" />
                  <path d="M23 21v-2a4 4 0 0 0-3-3.87" />
                  <path d="M16 3.13a4 4 0 0 1 0 7.75" />
                </svg>
              </span>
              团队成员总数
            </div>
            <div class="stat-value overview-stat-value">{{ overview.member_count }}</div>
            <div class="stat-sub">活跃 {{ overview.active_count }} · 停用 {{ overview.disabled_count }}</div>
          </div>

          <div class="stat-card overview-stat-card">
            <div class="stat-label">
              <span class="stat-label-icon" aria-hidden="true">
                <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
                  <line x1="12" y1="9" x2="12" y2="13" />
                  <line x1="12" y1="17" x2="12.01" y2="17" />
                </svg>
              </span>
              异常状态成员
            </div>
            <div class="stat-value overview-stat-value">{{ overview.expired_count + overview.exceeded_count }}</div>
            <div class="stat-sub">到期 {{ overview.expired_count }} · 超流 {{ overview.exceeded_count }}</div>
          </div>

          <div class="stat-card overview-stat-card">
            <div class="stat-label">
              <span class="stat-label-icon" aria-hidden="true">
                <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <polygon points="12 2 2 7 12 12 22 7 12 2" />
                  <polyline points="2 17 12 22 22 17" />
                  <polyline points="2 12 12 17 22 12" />
                </svg>
              </span>
              有效邀请码 / 套餐
            </div>
            <div class="stat-value overview-stat-value">{{ overview.active_invites }} / {{ overview.plan_count }}</div>
            <div class="stat-sub">当前可用邀请码与无金额套餐</div>
          </div>

          <div class="stat-card overview-stat-card">
            <div class="stat-label">
              <span class="stat-label-icon" aria-hidden="true">
                <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />
                </svg>
              </span>
              全员已用总流量
            </div>
            <div class="stat-value overview-stat-value">{{ formatBytes(overview.total_traffic_bytes) }}</div>
            <div class="stat-sub">多入站自动聚合统计</div>
          </div>
        </div>
      </template>

      <!-- 网卡流量监控与来源溯源（与概览合并呈现，切换分组以 v-show 保活不重复请求） -->
      <TrafficMonitorCard v-if="tabState.visited.overview" />
    </div>

    <!-- 分组 2：本机 IP 防护（首次切换懒挂载，切换保留搜索/筛选/展开状态，隐藏停用定时器） -->
    <div
      v-if="tabState.visited['ip-guard']"
      v-show="activeTab === 'ip-guard'"
      data-testid="overview-panel-ip-guard"
    >
      <IPGuardCard :active="activeTab === 'ip-guard'" />
    </div>

    <!-- 分组 3：节点探测（独立功能页） -->
    <div v-show="activeTab === 'probe'" data-testid="overview-panel-probe">
      <div class="card">
        <div class="card-header">
          <div>
            <h3 class="card-title">单机节点探活状态</h3>
            <div class="form-hint">
              每 {{ probeData.interval_seconds || 120 }} 秒自动探测入站/对外覆盖入口（TCP 或 TLS 握手）
              <span v-if="probeData.last_probed_at"> · 上次探活：{{ formatTimeShort(probeData.last_probed_at) }}</span>
            </div>
          </div>
          <div class="btn-group">
            <span class="badge badge-success">可达 {{ probeSummary.online }}</span>
            <span v-if="probeSummary.degraded > 0" class="badge badge-warning">高延迟 {{ probeSummary.degraded }}</span>
            <span v-if="probeSummary.offline > 0" class="badge badge-danger">不可达 {{ probeSummary.offline }}</span>
            <button class="btn btn-primary btn-sm" :disabled="probing" @click="onProbeNow">
              {{ probing ? '探活中...' : '立即探活' }}
            </button>
          </div>
        </div>

        <div v-if="loading && probeData.nodes.length === 0" style="color: var(--text-muted); font-size: 13px;">
          加载节点探测状态中...
        </div>
        <div v-else-if="probeData.nodes.length === 0" style="color: var(--text-muted); font-size: 13px;">
          暂无可探活节点。配置 3x-ui 并绑定套餐入站后，点击「立即探活」即可查看各入口连通性。
        </div>
        <div v-else class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>状态</th>
                <th>节点名称</th>
                <th>关联套餐</th>
                <th>协议 / 传输</th>
                <th>探活目标</th>
                <th>延迟</th>
                <th>近 10 次入口可达率</th>
                <th>最近检测</th>
                <th>错误信息</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="n in probeData.nodes" :key="`${n.inbound_id}-${n.target}`">
                <td>
                  <div style="display: flex; align-items: center; gap: 6px; white-space: nowrap;">
                    <span class="status-dot" :class="`status-dot-${n.status}`" />
                    <span class="badge" :class="probeBadgeClass(n.status)">{{ probeStatusLabel(n.status) }}</span>
                    <small class="form-hint">业务请求：{{ businessLabel(n.protocol_status, n.protocol_evidence) }}</small>
                  </div>
                </td>
                <td><strong>{{ n.name }}</strong></td>
                <td>
                  <span v-if="n.plan_names && n.plan_names.length > 0">{{ n.plan_names.join('、') }}</span>
                  <span v-else style="color: var(--text-muted);">未绑定套餐</span>
                </td>
                <td>
                  <div style="display: flex; align-items: center; gap: 4px; flex-wrap: wrap;">
                    <span class="badge badge-purple">{{ n.protocol }}</span>
                    <span class="badge badge-success">{{ n.network.toUpperCase() }}</span>
                    <span v-if="n.security && n.security !== 'none'" class="badge badge-info">{{ n.security.toUpperCase() }}</span>
                  </div>
                </td>
                <td class="mono">
                  {{ n.target }}
                  <span class="badge badge-muted" style="margin-left: 4px;">{{ n.probe_mode.toUpperCase() }}</span>
                </td>
                <td class="mono">
                  <template v-if="n.status === 'online' || n.status === 'degraded'">{{ n.latency_ms }} ms</template>
                  <template v-else>-</template>
                </td>
                <td>
                  <span v-if="n.sample_count > 0" class="badge badge-purple mono">{{ n.uptime_pct }}% ({{ n.sample_count }}次)</span>
                  <span v-else>-</span>
                </td>
                <td>{{ formatTimeShort(n.checked_at) }}</td>
                <td style="max-width: 240px; word-break: break-word; color: var(--danger); font-size: 12px;">
                  {{ n.error || '-' }}
                </td>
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
import { useRoute } from 'vue-router'
import { apiGetCached, apiPost, peekApiCache, setApiCacheData } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { AdminNodesStatusResponse, AdminOverview, SyncReport } from '../../types'
import { businessLabel } from '../../utils/publishRoute'
import { formatBytes, formatDate, formatTimeShort, probeStatusLabel } from '../../utils/format'
import {
  OVERVIEW_TABS,
  createOverviewTabState,
  selectOverviewTab,
  type OverviewTabKey,
} from '../../utils/ipGuard'
import IPGuardCard from './IPGuardCard.vue'
import TrafficMonitorCard from './TrafficMonitorCard.vue'

const route = useRoute()
const overviewTabs = OVERVIEW_TABS
const tabState = ref(createOverviewTabState(route.query.tab))
const activeTab = computed(() => tabState.value.active)

function onSelectTab(next: OverviewTabKey) {
  if (tabState.value.active === next) return
  tabState.value = selectOverviewTab(tabState.value, next)
}

const cachedOverview = peekApiCache<AdminOverview>('/api/admin/overview')
const cachedProbe = peekApiCache<AdminNodesStatusResponse>('/api/admin/nodes/status')

const loading = ref(!cachedOverview)
const testing = ref(false)
const syncing = ref(false)
const probing = ref(false)
const overview = ref<AdminOverview | null>(cachedOverview || null)
let unmounted = false

const probeData = reactive<AdminNodesStatusResponse>({
  nodes: cachedProbe?.nodes || [],
  last_probed_at: cachedProbe?.last_probed_at || null,
  interval_seconds: cachedProbe?.interval_seconds || 120,
})

const probeSummary = computed(() => {
  let online = 0
  let degraded = 0
  let offline = 0
  for (const n of probeData.nodes) {
    if (n.status === 'online') online++
    else if (n.status === 'degraded') degraded++
    else if (n.status === 'offline') offline++
  }
  return { online, degraded, offline }
})

function probeBadgeClass(st: string) {
  if (st === 'online') return 'badge-success'
  if (st === 'degraded') return 'badge-warning'
  if (st === 'offline') return 'badge-danger'
  return 'badge-muted'
}

function applyProbe(ps: AdminNodesStatusResponse) {
  probeData.nodes = ps.nodes || []
  probeData.last_probed_at = ps.last_probed_at || null
  probeData.interval_seconds = ps.interval_seconds || 120
}

async function load(force = false) {
  if (!overview.value) {
    loading.value = true
  }
  try {
    const [ov, ps] = await Promise.all([
      apiGetCached<AdminOverview>('/api/admin/overview', {
        force,
        onRevalidate: (fresh) => {
          if (!unmounted) overview.value = fresh
        },
      }),
      apiGetCached<AdminNodesStatusResponse>('/api/admin/nodes/status', {
        force,
        onRevalidate: (fresh) => {
          if (!unmounted) applyProbe(fresh)
        },
      }),
    ])
    if (unmounted) return
    overview.value = ov
    applyProbe(ps)
  } catch (err: any) {
    showToast(err?.message || '加载概览失败', 'error')
  } finally {
    loading.value = false
  }
}

async function onTestXUI() {
  testing.value = true
  try {
    const res = await apiPost<{ connected: boolean; api_version?: string; inbound_count?: number; error?: string }>('/api/admin/xui/test')
    if (res.connected) {
      showToast(`连接成功！版本 ${res.api_version}，共 ${res.inbound_count} 个入站`)
    } else {
      showToast(res.error || '连接失败', 'error')
    }
    await load(true)
  } catch (err: any) {
    showToast(err?.message || '测试失败', 'error')
  } finally {
    testing.value = false
  }
}

async function onSyncNow() {
  syncing.value = true
  try {
    const res = await apiPost<{ report: SyncReport }>('/api/admin/sync')
    showToast(`同步完成：处理 ${res.report.synced_users} 名成员`)
    await load(true)
  } catch (err: any) {
    showToast(err?.message || '同步失败', 'error')
  } finally {
    syncing.value = false
  }
}

async function onProbeNow() {
  probing.value = true
  try {
    const res = await apiPost<AdminNodesStatusResponse>('/api/admin/nodes/probe')
    applyProbe(res)
    setApiCacheData('/api/admin/nodes/status', res)
    showToast(`探活完成：共检测 ${probeData.nodes.length} 个节点`)
  } catch (err: any) {
    showToast(err?.message || '探活失败', 'error')
  } finally {
    probing.value = false
  }
}

onMounted(() => load())
onBeforeUnmount(() => {
  unmounted = true
})
</script>

<style scoped>
.overview-page {
  min-width: 0;
}

/* 顶部功能切换条：直接复用全局 .tabs / .tab-btn，卡片底与圆角同 .card 保持一致 */
.overview-tabs-card {
  background: var(--bg-card);
  border: var(--card-border);
  border-radius: var(--radius);
  padding: 4px 16px 0;
  box-shadow: var(--shadow);
  margin-bottom: 12px;
}

.overview-tabs {
  margin-bottom: 0;
  border-bottom-color: transparent;
  -webkit-overflow-scrolling: touch;
}

.overview-url-meta {
  overflow-wrap: anywhere;
  word-break: break-all;
}

.overview-probe-alert {
  border: none;
  font-family: inherit;
  cursor: pointer;
}

.overview-probe-alert:hover {
  opacity: 0.85;
}

.overview-stat-grid {
  margin-bottom: 12px;
}

.overview-stat-card {
  min-width: 0;
}

.overview-stat-value {
  overflow-wrap: anywhere;
}

@media (max-width: 640px) {
  .overview-tabs-card {
    padding: 4px 10px 0;
  }

  /* 窄屏（含 390px 手机）优先保持 2×2 紧凑排布，避免 4 张指标卡拉长首屏 */
  .overview-stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 10px;
  }

  .overview-stat-card {
    padding: 12px 13px;
  }

  .overview-stat-card .stat-label {
    font-size: 12px;
    margin-bottom: 6px;
  }

  .overview-stat-value {
    font-size: 21px;
  }

  .overview-stat-card .stat-sub {
    margin-top: 6px;
    font-size: 11.5px;
    line-height: 1.4;
  }
}

/* 极窄屏（< 360px）自动回退单列，确保可读且数值无截断 */
@media (max-width: 359px) {
  .overview-stat-grid {
    grid-template-columns: 1fr;
  }
}
</style>
