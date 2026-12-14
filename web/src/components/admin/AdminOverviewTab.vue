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
    </template>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { apiGet, apiPost } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { AdminOverview, SyncReport } from '../../types'
import { formatBytes, formatDate } from '../../utils/format'

const loading = ref(true)
const testing = ref(false)
const syncing = ref(false)
const overview = ref<AdminOverview | null>(null)

async function load() {
  loading.value = true
  try {
    overview.value = await apiGet<AdminOverview>('/api/admin/overview')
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

onMounted(load)
</script>
