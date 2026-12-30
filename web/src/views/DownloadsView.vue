<template>
  <AppShell>
    <!-- 顶部紧凑统计摘要卡 -->
    <div class="summary-strip cols-3">
      <div class="summary-item">
        <div class="summary-label">可用客户端总数</div>
        <div class="summary-value">{{ items.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">本地直连托管</div>
        <div class="summary-value">{{ localCount }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">支持平台数</div>
        <div class="summary-value">{{ coveredPlatformCount }}</div>
      </div>
    </div>

    <div class="card">
      <div class="tabs">
        <button
          v-for="p in platforms"
          :key="p.value"
          class="tab-btn"
          :class="{ active: activePlatform === p.value }"
          @click="activePlatform = p.value"
        >
          {{ p.label }}
        </button>
      </div>

      <div v-if="loading" style="color: var(--text-muted); padding: 16px 0;">加载中...</div>
      <div v-else-if="filtered.length === 0" style="color: var(--text-muted); padding: 16px 0; font-size: 13px;">
        当前平台暂无可用安装包，请联系管理员在后台上传或添加外链。
      </div>
      <div v-else class="grid-3">
        <div v-for="item in filtered" :key="item.id" class="download-card">
          <div>
            <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px; margin-bottom: 6px;">
              <strong style="font-size: 14.5px;">{{ item.name }}</strong>
              <span class="badge badge-purple">{{ platformLabel(item.platform) }}</span>
            </div>
            <div style="font-size: 12px; color: var(--text-muted); margin-bottom: 8px;">
              <span v-if="item.version">版本：{{ item.version }}</span>
              <span v-if="item.file_size > 0"> · 大小：{{ formatBytes(item.file_size) }}</span>
              <span> · {{ item.storage_mode === 'local' ? '本地直连托管' : '外部下载源' }}</span>
            </div>
            <p v-if="item.description" style="margin: 0 0 8px; color: var(--text-secondary); font-size: 13px;">
              {{ item.description }}
            </p>
            <div v-if="item.sha256" class="mono" style="font-size: 11px; color: var(--text-muted); word-break: break-all;">
              SHA256: {{ item.sha256 }}
            </div>
          </div>
          <div class="btn-group">
            <a
              class="btn btn-primary btn-sm"
              :href="item.download_url"
              :target="item.storage_mode === 'external' ? '_blank' : undefined"
              rel="noopener noreferrer"
            >
              立即下载
            </a>
            <button v-if="item.sha256" class="btn btn-sm" @click="onCopyHash(item.sha256)">复制 SHA256</button>
          </div>
        </div>
      </div>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppShell from '../components/AppShell.vue'
import { apiGetCached, peekApiCache } from '../api/client'
import { showToast } from '../stores/auth'
import type { DownloadItem } from '../types'
import { copyText, formatBytes, platformLabel } from '../utils/format'

const platforms = [
  { value: 'all', label: '全部平台' },
  { value: 'windows', label: 'Windows' },
  { value: 'macos', label: 'macOS' },
  { value: 'android', label: 'Android' },
  { value: 'ios', label: 'iOS' },
  { value: 'other', label: '其他' },
]

const cachedDownloads = peekApiCache<{ downloads: DownloadItem[] }>('/api/downloads')
const activePlatform = ref('all')
const loading = ref(!cachedDownloads)
const items = ref<DownloadItem[]>(cachedDownloads?.downloads || [])
let unmounted = false

const localCount = computed(() => items.value.filter((i) => i.storage_mode === 'local').length)
const coveredPlatformCount = computed(() => new Set(items.value.map((i) => i.platform)).size)

const filtered = computed(() => {
  if (activePlatform.value === 'all') return items.value
  return items.value.filter((i) => i.platform === activePlatform.value)
})

async function onCopyHash(hash: string) {
  if (await copyText(hash)) showToast('已复制 SHA256 校验值')
}

onMounted(async () => {
  try {
    const res = await apiGetCached<{ downloads: DownloadItem[] }>('/api/downloads', {
      onRevalidate: (fresh) => {
        if (!unmounted) items.value = fresh.downloads || []
      },
    })
    if (!unmounted) items.value = res.downloads || []
  } catch (err: any) {
    showToast(err?.message || '加载下载列表失败', 'error')
  } finally {
    loading.value = false
  }
})

onBeforeUnmount(() => {
  unmounted = true
})
</script>
