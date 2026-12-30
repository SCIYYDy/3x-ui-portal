<template>
  <div>
    <!-- 顶部紧凑统计摘要卡 -->
    <div class="summary-strip cols-3">
      <div class="summary-item">
        <div class="summary-label">安装包总数</div>
        <div class="summary-value">{{ items.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">本地直连托管</div>
        <div class="summary-value">{{ downloadStats.local }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">外部下载源</div>
        <div class="summary-value">{{ downloadStats.external }}</div>
      </div>
    </div>

    <!-- 主表格卡片 -->
    <div class="card">
      <div class="table-toolbar">
        <div class="table-toolbar-left">
          <button class="btn btn-primary" @click="openModal('local')">+ 上传本地安装包</button>
          <button class="btn" @click="openModal('external')">添加外链下载</button>
          <div class="search-input-wrap">
            <span class="search-input-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="11" cy="11" r="8" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
            </span>
            <input v-model="keyword" class="input search-input" placeholder="搜索软件名称..." />
          </div>
        </div>
      </div>

      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>软件名称</th>
              <th>平台</th>
              <th>版本</th>
              <th>存储模式</th>
              <th>大小 / SHA256</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in filteredItems" :key="item.id">
              <td>
                <strong>{{ item.name }}</strong>
                <div v-if="item.description" class="form-hint" style="margin: 0;">{{ item.description }}</div>
              </td>
              <td><span class="badge badge-purple">{{ platformLabel(item.platform) }}</span></td>
              <td class="mono">{{ item.version || '-' }}</td>
              <td>
                <span class="badge" :class="item.storage_mode === 'local' ? 'badge-success' : 'badge-info'">
                  {{ item.storage_mode === 'local' ? '本地托管' : '外部链接' }}
                </span>
              </td>
              <td class="mono" style="font-size: 11px;">
                <div v-if="item.file_size > 0">{{ formatBytes(item.file_size) }} ({{ item.file_name }})</div>
                <div v-if="item.sha256" style="color: var(--text-muted);">{{ item.sha256.slice(0, 16) }}...</div>
                <div v-if="item.storage_mode === 'external'" style="color: var(--text-muted); max-width: 240px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">
                  {{ item.external_url }}
                </div>
              </td>
              <td>
                <div class="btn-group">
                  <a class="btn btn-sm" :href="item.download_url" target="_blank" rel="noopener noreferrer">下载</a>
                  <button class="btn btn-soft-danger btn-sm" @click="onDelete(item)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="filteredItems.length === 0">
              <td colspan="6" style="text-align: center; color: var(--text-muted);">暂无安装包记录</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 上传/添加弹窗 -->
    <div v-if="showModal" class="modal-backdrop" @click.self="showModal = false">
      <div class="modal-box">
        <div class="modal-header">
          <h3 class="modal-title">{{ mode === 'local' ? '上传本地客户端安装包' : '添加外部下载链接' }}</h3>
          <button class="btn btn-sm" @click="showModal = false">关闭</button>
        </div>

        <form @submit.prevent="onSubmit">
          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">软件名称</label>
              <input v-model="form.name" class="input" required placeholder="例如：Clash Mi" />
            </div>
            <div class="form-group">
              <label class="form-label">平台</label>
              <select v-model="form.platform" class="select">
                <option value="windows">Windows</option>
                <option value="macos">macOS</option>
                <option value="android">Android</option>
                <option value="ios">iOS</option>
                <option value="other">其他</option>
              </select>
            </div>
          </div>

          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">版本号</label>
              <input v-model="form.version" class="input mono" placeholder="例如：v2.2.3" />
            </div>
            <div class="form-group">
              <label class="form-label">排序权重</label>
              <input v-model.number="form.sort_order" type="number" class="input" />
            </div>
          </div>

          <div class="form-group">
            <label class="form-label">说明</label>
            <input v-model="form.description" class="input" placeholder="例如：Windows 64 位安装包（内置 Mihomo 内核）" />
          </div>

          <div v-if="mode === 'local'" class="form-group">
            <label class="form-label">选择安装包文件（最大 512MB）</label>
            <input type="file" class="input" required @change="onFileChange" />
          </div>
          <div v-else class="form-group">
            <label class="form-label">外部下载 URL</label>
            <input v-model="form.external_url" type="url" class="input mono" required placeholder="https://example.com/releases/client.exe" />
          </div>

          <div class="btn-group" style="justify-content: flex-end;">
            <button type="button" class="btn" @click="showModal = false">取消</button>
            <button class="btn btn-primary" :disabled="submitting">
              {{ submitting ? '处理中...' : (mode === 'local' ? '上传并托管' : '保存外链') }}
            </button>
          </div>
        </form>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { apiDelete, apiGetCached, apiPost, apiUpload, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { DownloadItem } from '../../types'
import { formatBytes, platformLabel } from '../../utils/format'

const cachedDownloads = peekApiCache<{ downloads: DownloadItem[] }>('/api/admin/downloads')
const items = ref<DownloadItem[]>(cachedDownloads?.downloads || [])
let unmounted = false
const keyword = ref('')
const showModal = ref(false)
const mode = ref<'local' | 'external'>('local')
const submitting = ref(false)
const selectedFile = ref<File | null>(null)

const downloadStats = computed(() => {
  let local = 0
  let external = 0
  for (const i of items.value) {
    if (i.storage_mode === 'local') local++
    else external++
  }
  return { local, external }
})

const filteredItems = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return items.value
  return items.value.filter(
    (i) => i.name.toLowerCase().includes(kw) || (i.description || '').toLowerCase().includes(kw),
  )
})

const form = reactive({
  name: '',
  platform: 'windows' as DownloadItem['platform'],
  version: '',
  description: '',
  external_url: '',
  sort_order: 10,
})

async function load(force = false) {
  try {
    const res = await apiGetCached<{ downloads: DownloadItem[] }>('/api/admin/downloads', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted) items.value = fresh.downloads || []
      },
    })
    if (!unmounted) items.value = res.downloads || []
  } catch (err: any) {
    showToast(err?.message || '读取下载列表失败', 'error')
  }
}

function openModal(m: 'local' | 'external') {
  mode.value = m
  form.name = ''
  form.platform = 'windows'
  form.version = ''
  form.description = ''
  form.external_url = ''
  form.sort_order = 10
  selectedFile.value = null
  showModal.value = true
}

function onFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  selectedFile.value = input.files?.[0] || null
}

async function onSubmit() {
  submitting.value = true
  try {
    if (mode.value === 'local') {
      if (!selectedFile.value) {
        showToast('请选择文件', 'error')
        return
      }
      const fd = new FormData()
      fd.append('name', form.name)
      fd.append('platform', form.platform)
      fd.append('version', form.version)
      fd.append('description', form.description)
      fd.append('sort_order', String(form.sort_order))
      fd.append('file', selectedFile.value)
      await apiUpload('/api/admin/downloads', fd)
      showToast('安装包上传并托管成功')
    } else {
      await apiPost('/api/admin/downloads', {
        ...form,
        storage_mode: 'external',
      })
      showToast('外部下载链接已添加')
    }
    showModal.value = false
    await load()
  } catch (err: any) {
    showToast(err?.message || '保存失败', 'error')
  } finally {
    submitting.value = false
  }
}

async function onDelete(item: DownloadItem) {
  if (!window.confirm(`确定删除「${item.name}」吗？本地托管文件将同时从磁盘删除。`)) return
  try {
    await apiDelete(`/api/admin/downloads/${item.id}`)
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
