<template>
  <div class="card">
    <div class="card-header">
      <div>
        <h3 class="card-title">教程管理</h3>
        <div class="form-hint">支持 Markdown 编辑与实时安全预览，系统首次启动已内置各平台中文教程。</div>
      </div>
      <button class="btn btn-primary btn-sm" @click="openCreate">新建教程</button>
    </div>

    <div class="table-wrap">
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
          <tr v-for="t in tutorials" :key="t.id">
            <td class="mono">{{ t.sort_order }}</td>
            <td><strong>{{ t.title }}</strong></td>
            <td><span class="badge badge-info">{{ platformLabel(t.platform) }}</span></td>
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
        </tbody>
      </table>
    </div>

    <!-- 编辑/新建教程弹窗（带 Markdown 实时预览） -->
    <div v-if="showModal" class="modal-backdrop" @click.self="showModal = false">
      <div class="modal-box wide" style="max-width: 960px;">
        <div class="modal-header">
          <h3 class="modal-title">{{ editingId ? '编辑教程' : '新建教程' }}</h3>
          <button class="btn btn-sm" @click="showModal = false">关闭</button>
        </div>

        <form @submit.prevent="onSave">
          <div class="grid-3">
            <div class="form-group">
              <label class="form-label">教程标题</label>
              <input v-model="draft.title" class="input" required />
            </div>
            <div class="form-group">
              <label class="form-label">平台分类</label>
              <select v-model="draft.platform" class="select">
                <option value="windows">Windows</option>
                <option value="macos">macOS</option>
                <option value="ios">iOS</option>
                <option value="android">Android</option>
                <option value="general">通用说明</option>
              </select>
            </div>
            <div class="form-group">
              <label class="form-label">排序权重（越小越靠前）</label>
              <div style="display: flex; gap: 10px; align-items: center;">
                <input v-model.number="draft.sort_order" type="number" class="input" style="max-width: 100px;" />
                <label style="display: flex; align-items: center; gap: 6px; cursor: pointer;">
                  <input v-model="draft.published" type="checkbox" /> 已发布
                </label>
              </div>
            </div>
          </div>

          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">Markdown 内容</label>
              <textarea v-model="draft.content" class="textarea mono" style="min-height: 300px;" required />
            </div>
            <div class="form-group">
              <label class="form-label">实时预览（XSS 安全渲染）</label>
              <div
                class="markdown-body"
                style="border: 1px solid var(--border); border-radius: 8px; padding: 12px; min-height: 300px; max-height: 360px; overflow-y: auto; background: var(--surface-subtle);"
                v-html="renderSafeMarkdown(draft.content)"
              />
            </div>
          </div>

          <div class="btn-group" style="justify-content: flex-end;">
            <button type="button" class="btn" @click="showModal = false">取消</button>
            <button class="btn btn-primary" :disabled="saving">{{ saving ? '保存中...' : '保存教程' }}</button>
          </div>
        </form>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { apiDelete, apiGet, apiPost, apiPut } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { Tutorial } from '../../types'
import { platformLabel, renderSafeMarkdown } from '../../utils/format'

const tutorials = ref<Tutorial[]>([])
const showModal = ref(false)
const editingId = ref<number | null>(null)
const saving = ref(false)

const draft = reactive({
  title: '',
  platform: 'windows' as Tutorial['platform'],
  content: '',
  sort_order: 10,
  published: true,
})

async function load() {
  try {
    const res = await apiGet<{ tutorials: Tutorial[] }>('/api/admin/tutorials')
    tutorials.value = res.tutorials || []
  } catch (err: any) {
    showToast(err?.message || '读取教程失败', 'error')
  }
}

function openCreate() {
  editingId.value = null
  draft.title = ''
  draft.platform = 'windows'
  draft.content = '## 步骤 1\n\n请填写使用说明...'
  draft.sort_order = 10
  draft.published = true
  showModal.value = true
}

function openEdit(t: Tutorial) {
  editingId.value = t.id
  draft.title = t.title
  draft.platform = t.platform
  draft.content = t.content
  draft.sort_order = t.sort_order
  draft.published = t.published
  showModal.value = true
}

async function onSave() {
  saving.value = true
  try {
    if (editingId.value) {
      await apiPut(`/api/admin/tutorials/${editingId.value}`, draft)
      showToast('教程已更新')
    } else {
      await apiPost('/api/admin/tutorials', draft)
      showToast('教程已创建')
    }
    showModal.value = false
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

onMounted(load)
</script>
