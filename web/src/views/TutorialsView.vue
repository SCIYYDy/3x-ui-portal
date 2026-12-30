<template>
  <AppShell>
    <!-- 顶部快捷复制订阅条，边看教程边复制 -->
    <div v-if="subUrl" class="status-bar-card">
      <div class="status-bar-left">
        <span class="status-pill">
          <span class="status-pill-dot" :class="hasPlan ? 'is-online' : 'is-offline'" />
          <span>{{ hasPlan ? '通用订阅已就绪' : '暂未分配套餐' }}</span>
        </span>
        <span class="status-bar-meta">
          {{ hasPlan ? '一条链接自动适配主流客户端，配置时直接复制即可' : '当前账号暂未分配套餐，暂无可用节点，无法复制订阅链接' }}
        </span>
      </div>
      <div class="status-bar-actions">
        <button
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="!hasPlan"
          :title="!hasPlan ? '当前账号暂未分配套餐，暂无可用节点' : '复制通用订阅链接'"
          @click="copySub"
        >
          复制订阅链接
        </button>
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
      <div v-else-if="filtered.length === 0" class="empty-guide">
        <div class="empty-guide-title">
          {{ tutorials.length === 0 ? '暂未发布使用教程' : '当前平台暂未发布使用教程' }}
        </div>
        <div>
          {{
            tutorials.length === 0
              ? '当前站点尚未配置任何使用教程，请联系管理员配置。'
              : '当前平台暂未发布使用教程，请联系管理员配置，或切换其他平台标签查看。'
          }}
        </div>
        <div v-if="isAdmin" class="empty-guide-admin">
          <div>
            管理员提示：可前往「教程管理」按平台填写教程，推荐统一以
            <a
              href="https://github.com/KaringX/clashmi"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-link"
            >Clash Mi</a>
            为默认客户端，并注明在订阅配置中开启 <code>X-HWID</code> 开关后刷新一次订阅。
          </div>
          <div class="empty-guide-actions">
            <router-link to="/admin/tutorials" class="btn btn-primary btn-sm">前往教程管理</router-link>
          </div>
        </div>
      </div>
      <div v-else>
        <article
          v-for="tut in filtered"
          :key="tut.id"
          style="padding-bottom: 20px; margin-bottom: 20px; border-bottom: 1px solid var(--border-subtle);"
        >
          <div style="display: flex; align-items: center; gap: 8px; margin-bottom: 10px;">
            <h2 style="margin: 0; font-size: 17px;">{{ tut.title }}</h2>
            <span class="badge badge-purple">{{ platformLabel(tut.platform) }}</span>
          </div>
          <div class="markdown-body" v-html="renderSafeMarkdown(tut.content)" />
        </article>
      </div>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppShell from '../components/AppShell.vue'
import { apiGetCached, peekApiCache } from '../api/client'
import { authState, showToast } from '../stores/auth'
import type { DashboardData, Tutorial } from '../types'
import { copyText, platformLabel, renderSafeMarkdown } from '../utils/format'

const isAdmin = computed(() => authState.user?.role === 'admin')

const platforms = [
  { value: 'windows', label: 'Windows' },
  { value: 'macos', label: 'macOS' },
  { value: 'android', label: 'Android' },
  { value: 'ios', label: 'iOS' },
  { value: 'general', label: '常见问题' },
]

const cachedTutorials = peekApiCache<{ tutorials: Tutorial[] }>('/api/tutorials')
const cachedDash = peekApiCache<DashboardData>('/api/member/dashboard')
const activePlatform = ref('windows')
const loading = ref(!cachedTutorials)
const tutorials = ref<Tutorial[]>(cachedTutorials?.tutorials || [])
const subUrl = ref(cachedDash?.sub_url || '')
const hasPlan = ref(Boolean(cachedDash && cachedDash.user.plan_id != null && cachedDash.plan !== null))
let unmounted = false

const filtered = computed(() => tutorials.value.filter((t) => t.platform === activePlatform.value))

async function copySub() {
  if (!hasPlan.value || !subUrl.value) return
  if (await copyText(subUrl.value)) {
    showToast('已复制订阅链接')
  } else {
    showToast('复制失败，请手动复制', 'error')
  }
}

onMounted(async () => {
  try {
    const [tutRes, dashRes] = await Promise.all([
      apiGetCached<{ tutorials: Tutorial[] }>('/api/tutorials', {
        onRevalidate: (fresh) => {
          if (!unmounted) tutorials.value = fresh.tutorials || []
        },
      }),
      apiGetCached<DashboardData>('/api/member/dashboard', {
        onRevalidate: (fresh) => {
          if (!unmounted && fresh) {
            subUrl.value = fresh.sub_url
            hasPlan.value = fresh.user.plan_id != null && fresh.plan !== null
          }
        },
      }).catch(() => null),
    ])
    if (unmounted) return
    tutorials.value = tutRes.tutorials || []
    if (dashRes) {
      subUrl.value = dashRes.sub_url
      hasPlan.value = dashRes.user.plan_id != null && dashRes.plan !== null
    }
  } catch (err: any) {
    showToast(err?.message || '加载教程失败', 'error')
  } finally {
    loading.value = false
  }
})

onBeforeUnmount(() => {
  unmounted = true
})
</script>
