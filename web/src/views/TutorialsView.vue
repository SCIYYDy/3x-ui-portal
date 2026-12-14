<template>
  <AppShell>
    <!-- 顶部快捷复制订阅栏，方便边看教程边复制 -->
    <div v-if="subLinks.sub_url" class="card" style="padding: 14px 18px;">
      <div style="display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap;">
        <div style="font-size: 13px; color: var(--text-secondary);">
          <strong>快捷复制您的个人订阅链接：</strong>配置客户端时可直接点击复制，无需来回切换页面。
        </div>
        <div class="btn-group">
          <button class="btn btn-primary btn-sm" @click="copy(subLinks.sub_url, '通用订阅链接')">复制通用订阅</button>
          <button class="btn btn-sm" @click="copy(subLinks.clash_sub_url, 'Clash 订阅链接')">复制 Clash 链接</button>
          <button class="btn btn-sm" @click="copy(subLinks.v2ray_sub_url, 'V2Ray 订阅链接')">复制 V2Ray 链接</button>
        </div>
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

      <div v-if="loading" style="color: var(--text-muted); padding: 16px 0;">加载教程中...</div>
      <div v-else-if="filtered.length === 0" style="color: var(--text-muted); padding: 16px 0;">
        该分类暂无已发布教程。
      </div>
      <div v-else>
        <article
          v-for="tut in filtered"
          :key="tut.id"
          style="padding-bottom: 24px; margin-bottom: 24px; border-bottom: 1px solid var(--border);"
        >
          <div style="display: flex; align-items: center; gap: 10px; margin-bottom: 10px;">
            <h2 style="margin: 0; font-size: 19px;">{{ tut.title }}</h2>
            <span class="badge badge-info">{{ platformLabel(tut.platform) }}</span>
          </div>
          <div class="markdown-body" v-html="renderSafeMarkdown(tut.content)" />
        </article>
      </div>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import AppShell from '../components/AppShell.vue'
import { apiGet } from '../api/client'
import { showToast } from '../stores/auth'
import type { DashboardData, Tutorial } from '../types'
import { copyText, platformLabel, renderSafeMarkdown } from '../utils/format'

const platforms = [
  { value: 'windows', label: 'Windows' },
  { value: 'macos', label: 'macOS' },
  { value: 'ios', label: 'iOS' },
  { value: 'android', label: 'Android' },
  { value: 'general', label: '常见问题' },
]

const activePlatform = ref('windows')
const loading = ref(true)
const tutorials = ref<Tutorial[]>([])
const subLinks = reactive({
  sub_url: '',
  v2ray_sub_url: '',
  clash_sub_url: '',
})

const filtered = computed(() => tutorials.value.filter((t) => t.platform === activePlatform.value))

async function copy(val: string, label: string) {
  if (await copyText(val)) showToast(`已复制${label}`)
}

onMounted(async () => {
  try {
    const [tutRes, dashRes] = await Promise.all([
      apiGet<{ tutorials: Tutorial[] }>('/api/tutorials'),
      apiGet<DashboardData>('/api/member/dashboard').catch(() => null),
    ])
    tutorials.value = tutRes.tutorials || []
    if (dashRes) {
      subLinks.sub_url = dashRes.sub_url
      subLinks.v2ray_sub_url = dashRes.v2ray_sub_url
      subLinks.clash_sub_url = dashRes.clash_sub_url
    }
  } catch (err: any) {
    showToast(err?.message || '加载教程失败', 'error')
  } finally {
    loading.value = false
  }
})
</script>
