<template>
  <div>
    <div v-if="loading" class="card" style="color: var(--text-muted);">加载统计概览中...</div>
    <template v-else-if="overview">
      <div class="grid-4" style="margin-bottom: 16px;">
        <div class="stat-card">
          <div class="stat-label">团队成员总数</div>
          <div class="stat-value">{{ overview.member_count }}</div>
          <div class="stat-sub">活跃 {{ overview.active_count }} · 停用 {{ overview.disabled_count }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">异常状态成员</div>
          <div class="stat-value">{{ overview.expired_count + overview.exceeded_count }}</div>
          <div class="stat-sub">到期 {{ overview.expired_count }} · 超流 {{ overview.exceeded_count }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">有效邀请码 / 套餐</div>
          <div class="stat-value">{{ overview.active_invites }} / {{ overview.plan_count }}</div>
          <div class="stat-sub">当前可用邀请码与无金额套餐</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">全员已用总流量</div>
          <div class="stat-value">{{ formatBytes(overview.total_traffic_bytes) }}</div>
          <div class="stat-sub">多入站自动聚合统计</div>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <div>
            <h3 class="card-title">3x-ui 后端状态与流量同步</h3>
            <div class="form-hint">
              面板地址：{{ overview.xui.base_url || '尚未配置（请前往「3x-ui 与站点设置」配置）' }}
            </div>
          </div>
          <div class="btn-group">
            <button class="btn btn-sm" :disabled="testing" @click="onTestXUI">
              {{ testing ? '测试中...' : '测试 3x-ui 连接' }}
            </button>
            <button class="btn btn-primary btn-sm" :disabled="syncing" @click="onSyncNow">
              {{ syncing ? '同步中...' : '立即同步流量与状态' }}
            </button>
          </div>
        </div>

        <div style="display: flex; gap: 16px; flex-wrap: wrap; align-items: center;">
          <span class="badge" :class="overview.xui.connected ? 'badge-success' : 'badge-danger'">
            {{ overview.xui.connected ? '3x-ui 连接正常' : '3x-ui 未连接' }}
          </span>
          <span v-if="overview.xui.connected" style="font-size: 13px; color: var(--text-secondary);">
            识别 API 版本：<strong>{{ overview.xui.version }}</strong> · 入站数：<strong>{{ overview.xui.inbound_count ?? 0 }}</strong>
          </span>
          <span v-else-if="overview.xui.error" style="font-size: 13px; color: var(--danger);">
            {{ overview.xui.error }}
          </span>
        </div>

        <div v-if="overview.last_sync" style="margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--border); font-size: 13px; color: var(--text-secondary);">
          上次同步：{{ formatDate(overview.last_sync.completed_at) }} ·
          同步成员 {{ overview.last_sync.synced_users }} 人 ·
          超流停用 {{ overview.last_sync.disabled_exceeded }} ·
          到期停用 {{ overview.last_sync.disabled_expired }} ·
          周期重置 {{ overview.last_sync.reset_users }}
        </div>
      </div>

      <!-- 单机节点探活状态一览 -->
      <div class="card">
        <div class="card-header">
          <div>
            <h3 class="card-title">单机节点探活状态一览</h3>
            <div class="form-hint">
              自动每 {{ probeData.interval_seconds || 120 }} 秒探测入站/对外覆盖入口（优先探测 Public Host:Port）
              <span v-if="probeData.last_probed_at"> · 上次探活：{{ formatTimeShort(probeData.last_probed_at) }}</span>
            </div>
          </div>
          <div class="btn-group">
            <span class="badge badge-success">在线 {{ probeSummary.online }}</span>
            <span v-if="probeSummary.degraded > 0" class="badge badge-warning">高延迟 {{ probeSummary.degraded }}</span>
            <span v-if="probeSummary.offline > 0" class="badge badge-danger">离线 {{ probeSummary.offline }}</span>
            <button class="btn btn-primary btn-sm" :disabled="probing" @click="onProbeNow">
              {{ probing ? '探活中...' : '立即探活' }}
            </button>
          </div>
        </div>

        <div v-if="probeData.nodes.length === 0" style="color: var(--text-muted); font-size: 13px;">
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
                <th>近 10 次可用率</th>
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
                  </div>
                </td>
                <td><strong>{{ n.name }}</strong></td>
                <td>
                  <span v-if="n.plan_names && n.plan_names.length > 0">{{ n.plan_names.join('、') }}</span>
                  <span v-else style="color: var(--text-muted);">未绑定套餐</span>
                </td>
                <td class="mono">{{ n.protocol }} / {{ n.network }}<template v-if="n.security && n.security !== 'none'"> / {{ n.security }}</template></td>
                <td class="mono">
                  {{ n.target }}
                  <span class="badge badge-muted" style="margin-left: 4px; font-size: 11px;">{{ n.probe_mode.toUpperCase() }}</span>
                </td>
                <td class="mono">
                  <template v-if="n.status === 'online' || n.status === 'degraded'">{{ n.latency_ms }} ms</template>
                  <template v-else>-</template>
                </td>
                <td class="mono">
                  <template v-if="n.sample_count > 0">{{ n.uptime_pct }}% ({{ n.sample_count }}次)</template>
                  <template v-else>-</template>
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
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { apiGet, apiPost } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { AdminNodesStatusResponse, AdminOverview, SyncReport } from '../../types'
import { formatBytes, formatDate, formatTimeShort, probeStatusLabel } from '../../utils/format'

const loading = ref(true)
const testing = ref(false)
const syncing = ref(false)
const probing = ref(false)
const overview = ref<AdminOverview | null>(null)

const probeData = reactive<AdminNodesStatusResponse>({
  nodes: [],
  last_probed_at: null,
  interval_seconds: 120,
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

async function load() {
  loading.value = true
  try {
    const [ov, ps] = await Promise.all([
      apiGet<AdminOverview>('/api/admin/overview'),
      apiGet<AdminNodesStatusResponse>('/api/admin/nodes/status'),
    ])
    overview.value = ov
    probeData.nodes = ps.nodes || []
    probeData.last_probed_at = ps.last_probed_at || null
    probeData.interval_seconds = ps.interval_seconds || 120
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
    await load()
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
    await load()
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
    probeData.nodes = res.nodes || []
    probeData.last_probed_at = res.last_probed_at || null
    probeData.interval_seconds = res.interval_seconds || 120
    showToast(`探活完成：共检测 ${probeData.nodes.length} 个节点`)
  } catch (err: any) {
    showToast(err?.message || '探活失败', 'error')
  } finally {
    probing.value = false
  }
}

onMounted(load)
</script>
