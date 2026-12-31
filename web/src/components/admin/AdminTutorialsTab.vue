<template>
  <div>
    <!-- 顶部紧凑统计摘要卡 -->
    <div class="summary-strip cols-3">
      <div class="summary-item">
        <div class="summary-label">教程总数</div>
        <div class="summary-value">{{ tutorials.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">已发布</div>
        <div class="summary-value">{{ tutorialStats.published }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">草稿</div>
        <div class="summary-value">{{ tutorialStats.draft }}</div>
      </div>
    </div>

    <!-- 主表格卡片 -->
    <div class="card">
      <div class="table-toolbar">
        <div class="table-toolbar-left">
          <button class="btn btn-primary" @click="openCreate">+ 新建教程</button>
          <div class="search-input-wrap">
            <span class="search-input-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="11" cy="11" r="8" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
            </span>
            <input v-model="keyword" class="input search-input" placeholder="搜索教程标题..." />
          </div>
          <select v-model="platformFilter" class="select" style="width: 130px;">
            <option value="">全部平台</option>
            <option value="windows">Windows</option>
            <option value="macos">macOS</option>
            <option value="android">Android</option>
            <option value="ios">iOS</option>
            <option value="general">通用说明</option>
          </select>
        </div>
      </div>

      <div v-if="tutorials.length === 0" class="empty-guide">
        <div class="empty-guide-title">尚未创建使用教程</div>
        <div>
          门户初始化后默认不预置硬编码客户端教程，请点击上方 <strong>+ 新建教程</strong> 按平台补充说明。推荐统一以
          <a
            href="https://github.com/KaringX/clashmi"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-link"
          >Clash Mi</a>
          为默认客户端，并在教程中注明：在订阅配置中开启 <code>X-HWID</code> 开关后刷新一次订阅（标准版 Clash Verge Rev 默认不上报 <code>X-HWID</code>）。
        </div>
        <div class="empty-guide-actions">
          <button type="button" class="btn btn-primary btn-sm" @click="openCreate">+ 新建教程</button>
        </div>
      </div>

      <div v-else class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>排序</th>
              <th>标题</th>
              <th>平台分类</th>
              <th>状态</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="t in filteredTutorials" :key="t.id">
              <td class="mono">{{ t.sort_order }}</td>
              <td><strong>{{ t.title }}</strong></td>
              <td><span class="badge badge-purple">{{ platformLabel(t.platform) }}</span></td>
              <td>
                <span class="badge" :class="t.published ? 'badge-success' : 'badge-muted'">
                  {{ t.published ? '已发布' : '草稿' }}
                </span>
              </td>
              <td>
                <div class="btn-group">
                  <button class="btn btn-sm" @click="openEdit(t)">编辑</button>
                  <button class="btn btn-soft-danger btn-sm" @click="onDelete(t)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="filteredTutorials.length === 0">
              <td colspan="5" style="text-align: center; color: var(--text-muted);">暂无匹配教程</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 编辑/新建教程弹窗（带 Markdown 实时预览） -->
    <PanelModal
      :visible="showModal"
      :title="editingId ? `编辑教程 #${editingId}` : '新建教程'"
      :dirty="isFormDirty"
      :busy="saving"
      :saved-message="savedMessage"
      box-class="wide"
      box-style="max-width: 960px;"
      test-id="admin-tutorial-form-modal"
      @close="closeModal"
    >
      <form @submit.prevent="onSave">
        <fieldset :disabled="saving || createdWithoutId" class="panel-form-fieldset">
          <div class="grid-3">
          <div class="form-group">
            <label class="form-label">教程标题</label>
            <input v-model="draft.title" class="input" required placeholder="例如：Windows / macOS 快速上手（Clash Mi）" />
          </div>
          <div class="form-group">
            <label class="form-label">平台分类</label>
            <select v-model="draft.platform" class="select">
              <option value="windows">Windows</option>
              <option value="macos">macOS</option>
              <option value="android">Android</option>
              <option value="ios">iOS</option>
              <option value="general">通用说明</option>
            </select>
          </div>
          <div class="form-group">
            <label class="form-label">排序权重（越小越靠前）</label>
            <div style="display: flex; gap: 10px; align-items: center;">
              <input v-model.number="draft.sort_order" type="number" class="input" style="max-width: 100px;" />
              <label style="display: flex; align-items: center; gap: 6px; cursor: pointer; font-size: 13px;">
                <input v-model="draft.published" type="checkbox" /> 已发布
              </label>
            </div>
          </div>
        </div>

        <div class="grid-2">
          <div class="form-group">
            <label class="form-label">Markdown 内容</label>
            <textarea
              v-model="draft.content"
              class="textarea mono"
              style="min-height: 300px;"
              required
              placeholder="支持 Markdown 语法。推荐填写客户端下载与导入步骤，例如推荐使用 Clash Mi（https://github.com/KaringX/clashmi），并注明在订阅配置中开启 X-HWID 开关后刷新一次订阅。"
            />
          </div>
          <div class="form-group">
            <label class="form-label">实时预览（XSS 安全渲染）</label>
            <div
              class="markdown-body"
              style="border: 1px solid var(--border); border-radius: 6px; padding: 12px; min-height: 300px; max-height: 360px; overflow-y: auto; background: var(--surface-subtle);"
              v-html="renderSafeMarkdown(draft.content)"
            />
          </div>
        </div>

          <div class="btn-group" style="justify-content: flex-end;">
            <button class="btn btn-primary" :disabled="saving || createdWithoutId">
              {{
                saving
                  ? '保存中...'
                  : createdWithoutId
                    ? '已创建（请关闭后重新进入编辑）'
                    : editingId
                      ? '保存修改'
                      : '保存教程'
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
import { apiDelete, apiGetCached, apiPost, apiPut, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { Tutorial } from '../../types'
import { platformLabel, renderSafeMarkdown } from '../../utils/format'
import { isReliableEntityId, serializeBaseline } from '../../utils/panelCloseGuard'

const cachedTutorials = peekApiCache<{ tutorials: Tutorial[] }>('/api/admin/tutorials')
const tutorials = ref<Tutorial[]>(cachedTutorials?.tutorials || [])
let unmounted = false
const keyword = ref('')
const platformFilter = ref('')
const showModal = ref(false)
const editingId = ref<number | null>(null)
const createdWithoutId = ref(false)
const saving = ref(false)
const savedMessage = ref('')
const cleanSnapshot = ref('')

const tutorialStats = computed(() => {
  let published = 0
  let draftCount = 0
  for (const t of tutorials.value) {
    if (t.published) published++
    else draftCount++
  }
  return { published, draft: draftCount }
})

const filteredTutorials = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return tutorials.value.filter((t) => {
    if (platformFilter.value && t.platform !== platformFilter.value) return false
    if (kw && !t.title.toLowerCase().includes(kw)) return false
    return true
  })
})

const draft = reactive({
  title: '',
  platform: 'windows' as Tutorial['platform'],
  content: '',
  sort_order: 10,
  published: true,
})

function serializeDraft(): string {
  return serializeBaseline({ ...draft })
}

const currentDraftSnapshot = computed(() => serializeDraft())

const isFormDirty = computed(
  () => showModal.value && cleanSnapshot.value !== '' && currentDraftSnapshot.value !== cleanSnapshot.value,
)

watch(currentDraftSnapshot, (next, prev) => {
  if (showModal.value && prev && next !== prev && next !== cleanSnapshot.value && savedMessage.value) {
    savedMessage.value = ''
  }
})

function closeModal() {
  showModal.value = false
  createdWithoutId.value = false
  savedMessage.value = ''
  cleanSnapshot.value = ''
}

async function load(force = false) {
  try {
    const res = await apiGetCached<{ tutorials: Tutorial[] }>('/api/admin/tutorials', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted) tutorials.value = fresh.tutorials || []
      },
    })
    if (!unmounted) tutorials.value = res.tutorials || []
  } catch (err: any) {
    showToast(err?.message || '读取教程失败', 'error')
  }
}

function openCreate() {
  editingId.value = null
  createdWithoutId.value = false
  savedMessage.value = ''
  draft.title = ''
  draft.platform = 'windows'
  draft.content = ''
  draft.sort_order = 10
  draft.published = true
  cleanSnapshot.value = serializeDraft()
  showModal.value = true
}

function openEdit(t: Tutorial) {
  editingId.value = t.id
  createdWithoutId.value = false
  savedMessage.value = ''
  draft.title = t.title
  draft.platform = t.platform
  draft.content = t.content
  draft.sort_order = t.sort_order
  draft.published = t.published
  cleanSnapshot.value = serializeDraft()
  showModal.value = true
}

async function onSave() {
  if (saving.value) return
  if (!editingId.value && createdWithoutId.value) {
    showToast('教程已创建但未返回可靠 ID，请点击右上角 × 关闭后从列表重新进入编辑', 'info')
    return
  }
  savedMessage.value = ''
  const submittedSnapshot = serializeDraft()
  const payload = { ...draft }
  saving.value = true
  try {
    if (editingId.value) {
      await apiPut<{ tutorial?: Tutorial }>(`/api/admin/tutorials/${editingId.value}`, payload)
      cleanSnapshot.value = submittedSnapshot
      if (serializeDraft() === submittedSnapshot) {
        savedMessage.value = `教程 #${editingId.value} 已保存，可继续编辑或点击右上角 × 关闭`
      }
      showToast('教程已更新')
    } else {
      const res = await apiPost<{ tutorial?: Tutorial }>('/api/admin/tutorials', payload)
      if (isReliableEntityId(res?.tutorial?.id)) {
        editingId.value = res.tutorial.id
      } else {
        createdWithoutId.value = true
      }
      cleanSnapshot.value = submittedSnapshot
      if (serializeDraft() === submittedSnapshot) {
        savedMessage.value = editingId.value
          ? `教程已创建（#${editingId.value}），继续修改并保存将更新此教程`
          : '教程已创建，但服务端未返回教程 ID；为防重复创建，请点击右上角 × 关闭后从列表重新进入编辑'
      }
      showToast(createdWithoutId.value ? '教程已创建（未返回教程 ID，请关闭后从列表重新进入编辑）' : '教程已创建')
    }
    await load()
  } catch (err: any) {
    showToast(err?.message || '保存失败', 'error')
  } finally {
    saving.value = false
  }
}

async function onDelete(t: Tutorial) {
  if (!window.confirm(`确定删除教程「${t.title}」吗？`)) return
  try {
    await apiDelete(`/api/admin/tutorials/${t.id}`)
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
