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

    <!-- 上传/添加/编辑弹窗 -->
    <PanelModal
      :visible="showModal"
      :title="editingId ? `编辑安装包 #${editingId}` : (mode === 'local' ? '上传本地客户端安装包' : '添加外部下载链接')"
      :dirty="isFormDirty"
      :busy="submitting"
      :saved-message="savedMessage"
      test-id="admin-download-form-modal"
      @close="closeModal"
    >
      <form @submit.prevent="onSubmit">
        <fieldset :disabled="submitting || createdWithoutId" class="panel-form-fieldset">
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

        <div v-if="mode === 'local' && !editingId && !createdWithoutId" class="form-group">
          <label class="form-label">选择安装包文件（最大 512MB）</label>
          <input ref="fileInputRef" type="file" class="input" required @change="onFileChange" />
        </div>
        <div
          v-else-if="mode === 'local' && savedDownload"
          class="form-group"
          style="padding: 10px 12px; border-radius: 6px; background: var(--surface-subtle); border: 1px solid var(--border);"
        >
          <div style="font-size: 12.5px; font-weight: 500; margin-bottom: 4px;">已托管本地文件</div>
          <div class="mono" style="font-size: 12px; color: var(--text-secondary);">
            {{ savedDownload.file_name }}（{{ formatBytes(savedDownload.file_size) }}）
          </div>
          <div v-if="savedDownload.sha256" class="mono" style="font-size: 11px; color: var(--text-muted); word-break: break-all; margin-top: 2px;">
            SHA256: {{ savedDownload.sha256 }}
          </div>
        </div>
        <div v-else-if="mode === 'external'" class="form-group">
          <label class="form-label">外部下载 URL</label>
          <input v-model="form.external_url" type="url" class="input mono" required placeholder="https://example.com/releases/client.exe" />
        </div>

        <div class="btn-group" style="justify-content: flex-end;">
          <button class="btn btn-primary" :disabled="submitting || createdWithoutId">
            {{
              submitting
                ? '处理中...'
                : createdWithoutId
                  ? '已创建（请关闭后重新进入编辑）'
                  : editingId
                    ? '保存修改'
                    : mode === 'local'
                      ? '上传并托管'
                      : '保存外链'
            }}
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
import { apiDelete, apiGetCached, apiPost, apiPut, apiUpload, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { DownloadItem } from '../../types'
import { formatBytes, platformLabel } from '../../utils/format'
import { isReliableEntityId, serializeBaseline } from '../../utils/panelCloseGuard'

const cachedDownloads = peekApiCache<{ downloads: DownloadItem[] }>('/api/admin/downloads')
const items = ref<DownloadItem[]>(cachedDownloads?.downloads || [])
let unmounted = false
const keyword = ref('')
const showModal = ref(false)
const mode = ref<'local' | 'external'>('local')
const editingId = ref<number | null>(null)
const createdWithoutId = ref(false)
const savedDownload = ref<DownloadItem | null>(null)
const submitting = ref(false)
const selectedFile = ref<File | null>(null)
const fileInputRef = ref<HTMLInputElement | null>(null)
const savedMessage = ref('')
const cleanSnapshot = ref('')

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

function serializeDownloadState(state: typeof form, fileSig: string): string {
  return serializeBaseline({
    ...state,
    file_sig: fileSig,
  })
}

function serializeDownloadForm(): string {
  const f = selectedFile.value
  return serializeDownloadState(form, f ? `${f.name}:${f.size}:${f.lastModified}` : '')
}

const currentDownloadSnapshot = computed(() => serializeDownloadForm())

const isFormDirty = computed(
  () => showModal.value && cleanSnapshot.value !== '' && currentDownloadSnapshot.value !== cleanSnapshot.value,
)

watch(currentDownloadSnapshot, (next, prev) => {
  if (showModal.value && prev && next !== prev && next !== cleanSnapshot.value && savedMessage.value) {
    savedMessage.value = ''
  }
})

function closeModal() {
  showModal.value = false
  editingId.value = null
  createdWithoutId.value = false
  savedDownload.value = null
  selectedFile.value = null
  savedMessage.value = ''
  cleanSnapshot.value = ''
}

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
  editingId.value = null
  createdWithoutId.value = false
  savedDownload.value = null
  savedMessage.value = ''
  form.name = ''
  form.platform = 'windows'
  form.version = ''
  form.description = ''
  form.external_url = ''
  form.sort_order = 10
  selectedFile.value = null
  cleanSnapshot.value = serializeDownloadForm()
  showModal.value = true
}

function onFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  selectedFile.value = input.files?.[0] || null
}

async function onSubmit() {
  if (submitting.value) return
  if (!editingId.value && createdWithoutId.value) {
    showToast('安装包已创建但未返回可靠 ID，请点击右上角 × 关闭后从列表重新进入编辑', 'info')
    return
  }
  savedMessage.value = ''
  const submittedForm = { ...form }
  const submittedFile = selectedFile.value

  if (!editingId.value && mode.value === 'local' && !submittedFile) {
    showToast('请选择文件', 'error')
    return
  }

  submitting.value = true
  try {
    if (editingId.value) {
      const submittedSnapshot = serializeDownloadState(submittedForm, '')
      const res = await apiPut<{ download?: DownloadItem }>(`/api/admin/downloads/${editingId.value}`, {
        name: submittedForm.name,
        platform: submittedForm.platform,
        version: submittedForm.version,
        description: submittedForm.description,
        external_url: mode.value === 'external' ? submittedForm.external_url : '',
        sort_order: submittedForm.sort_order,
      })
      if (res?.download) {
        savedDownload.value = res.download
      }
      cleanSnapshot.value = submittedSnapshot
      if (serializeDownloadForm() === submittedSnapshot) {
        savedMessage.value = `安装包 #${editingId.value} 信息已更新，可继续编辑或点击右上角 × 关闭`
      }
      showToast('安装包信息已更新')
    } else if (mode.value === 'local') {
      const fd = new FormData()
      fd.append('name', submittedForm.name)
      fd.append('platform', submittedForm.platform)
      fd.append('version', submittedForm.version)
      fd.append('description', submittedForm.description)
      fd.append('sort_order', String(submittedForm.sort_order))
      fd.append('file', submittedFile!)
      const res = await apiUpload<{ download?: DownloadItem }>('/api/admin/downloads', fd)
      const committedForm = {
        ...submittedForm,
        name: res?.download?.name ?? submittedForm.name,
        platform: res?.download?.platform ?? submittedForm.platform,
        version: res?.download?.version ?? submittedForm.version,
        description: res?.download?.description ?? submittedForm.description,
        sort_order: res?.download?.sort_order ?? submittedForm.sort_order,
      }
      if (isReliableEntityId(res?.download?.id)) {
        editingId.value = res.download.id
        savedDownload.value = res.download
      } else {
        createdWithoutId.value = true
      }
      // Only sync fields that were untouched during flight; preserve any newer edits.
      if (form.name === submittedForm.name) form.name = committedForm.name
      if (form.platform === submittedForm.platform) form.platform = committedForm.platform
      if (form.version === submittedForm.version) form.version = committedForm.version
      if (form.description === submittedForm.description) form.description = committedForm.description
      if (form.sort_order === submittedForm.sort_order) form.sort_order = committedForm.sort_order
      if (selectedFile.value === submittedFile) {
        selectedFile.value = null
        if (fileInputRef.value) fileInputRef.value.value = ''
      }
      const committedSnapshot = serializeDownloadState(committedForm, '')
      cleanSnapshot.value = committedSnapshot
      if (serializeDownloadForm() === committedSnapshot) {
        savedMessage.value = editingId.value
          ? `安装包已上传托管（#${editingId.value}），继续修改并保存将更新此记录`
          : '安装包已上传托管，但服务端未返回记录 ID；为防重复上传，请点击右上角 × 关闭后查看列表'
      }
      showToast(createdWithoutId.value ? '安装包已上传（未返回记录 ID，请关闭后查看列表）' : '安装包上传并托管成功')
    } else {
      const res = await apiPost<{ download?: DownloadItem }>('/api/admin/downloads', {
        ...submittedForm,
        storage_mode: 'external',
      })
      const committedForm = {
        ...submittedForm,
        name: res?.download?.name ?? submittedForm.name,
        platform: res?.download?.platform ?? submittedForm.platform,
        version: res?.download?.version ?? submittedForm.version,
        description: res?.download?.description ?? submittedForm.description,
        external_url: res?.download?.external_url ?? submittedForm.external_url,
        sort_order: res?.download?.sort_order ?? submittedForm.sort_order,
      }
      if (isReliableEntityId(res?.download?.id)) {
        editingId.value = res.download.id
        savedDownload.value = res.download
      } else {
        createdWithoutId.value = true
      }
      if (form.name === submittedForm.name) form.name = committedForm.name
      if (form.platform === submittedForm.platform) form.platform = committedForm.platform
      if (form.version === submittedForm.version) form.version = committedForm.version
      if (form.description === submittedForm.description) form.description = committedForm.description
      if (form.external_url === submittedForm.external_url) form.external_url = committedForm.external_url
      if (form.sort_order === submittedForm.sort_order) form.sort_order = committedForm.sort_order
      const committedSnapshot = serializeDownloadState(committedForm, '')
      cleanSnapshot.value = committedSnapshot
      if (serializeDownloadForm() === committedSnapshot) {
        savedMessage.value = editingId.value
          ? `外部下载链接已添加（#${editingId.value}），继续修改并保存将更新此记录`
          : '外部下载链接已添加，但服务端未返回记录 ID；为防重复创建，请点击右上角 × 关闭后查看列表'
      }
      showToast(createdWithoutId.value ? '外部下载链接已添加（未返回记录 ID，请关闭后查看列表）' : '外部下载链接已添加')
    }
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
