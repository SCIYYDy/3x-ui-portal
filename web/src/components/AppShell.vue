<template>
  <div class="app-layout" :class="{ 'sider-is-collapsed': uiState.siderCollapsed }">
    <!-- 移动端抽屉遮罩 -->
    <div
      v-if="mobileDrawerOpen"
      class="sider-backdrop"
      @click="mobileDrawerOpen = false"
    />

    <!-- 左侧固定侧边栏（3x-ui v3.12.0 Sticky Sider） -->
    <aside
      class="app-sider"
      :class="{
        'is-collapsed': uiState.siderCollapsed,
        'is-mobile-open': mobileDrawerOpen,
      }"
    >
      <!-- 顶部 58px 品牌区 -->
      <div class="sider-header">
        <router-link to="/dashboard" class="sider-brand" :title="authState.siteName" @click="mobileDrawerOpen = false">
          <span class="brand-mark" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
              <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" />
              <path d="M12 22V12" />
              <path d="M21 7l-9 5-9-5" />
            </svg>
          </span>
          <span class="sider-brand-name">{{ authState.siteName }}</span>
        </router-link>

        <button
          type="button"
          class="sider-collapse-btn desktop-only"
          :title="uiState.siderCollapsed ? '展开侧边栏' : '折叠侧边栏'"
          :aria-label="uiState.siderCollapsed ? '展开侧边栏' : '折叠侧边栏'"
          @click="toggleSiderCollapsed"
        >
          <svg
            v-if="!uiState.siderCollapsed"
            viewBox="0 0 24 24"
            width="16"
            height="16"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <rect x="3" y="4" width="18" height="16" rx="2" />
            <path d="M9 4v16" />
            <path d="M15 9l-3 3 3 3" />
          </svg>
          <svg
            v-else
            viewBox="0 0 24 24"
            width="16"
            height="16"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <rect x="3" y="4" width="18" height="16" rx="2" />
            <path d="M9 4v16" />
            <path d="M13 9l3 3-3 3" />
          </svg>
        </button>

        <button
          type="button"
          class="sider-collapse-btn mobile-only"
          aria-label="关闭菜单"
          @click="mobileDrawerOpen = false"
        >
          <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <path d="M18 6L6 18" />
            <path d="M6 6l12 12" />
          </svg>
        </button>
      </div>

      <!-- 中部主导航菜单 -->
      <nav class="sider-nav" aria-label="主导航">
        <!-- 成员分组 -->
        <div class="sider-group">
          <div class="sider-group-label">成员服务</div>

          <router-link
            to="/dashboard"
            class="sider-item"
            :title="uiState.siderCollapsed ? '个人概览' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <rect x="3" y="3" width="7" height="9" rx="1.5" />
                <rect x="14" y="3" width="7" height="5" rx="1.5" />
                <rect x="14" y="12" width="7" height="9" rx="1.5" />
                <rect x="3" y="16" width="7" height="5" rx="1.5" />
              </svg>
            </span>
            <span class="sider-item-label">个人概览</span>
          </router-link>

          <router-link
            to="/downloads"
            class="sider-item"
            :title="uiState.siderCollapsed ? '软件下载' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
                <polyline points="7 10 12 15 17 10" />
                <line x1="12" y1="15" x2="12" y2="3" />
              </svg>
            </span>
            <span class="sider-item-label">软件下载</span>
          </router-link>

          <router-link
            to="/tutorials"
            class="sider-item"
            :title="uiState.siderCollapsed ? '使用教程' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20" />
                <path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z" />
              </svg>
            </span>
            <span class="sider-item-label">使用教程</span>
          </router-link>
        </div>

        <!-- 管理分组（仅 admin 可见） -->
        <div v-if="isAdmin" class="sider-group">
          <div class="sider-group-divider" />
          <div class="sider-group-label">管理面板</div>

          <router-link
            to="/admin/overview"
            class="sider-item"
            :title="uiState.siderCollapsed ? '运维概览' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />
              </svg>
            </span>
            <span class="sider-item-label">运维概览</span>
          </router-link>

          <router-link
            to="/admin/users"
            class="sider-item"
            :title="uiState.siderCollapsed ? '成员管理' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
                <circle cx="9" cy="7" r="4" />
                <path d="M23 21v-2a4 4 0 0 0-3-3.87" />
                <path d="M16 3.13a4 4 0 0 1 0 7.75" />
              </svg>
            </span>
            <span class="sider-item-label">成员管理</span>
          </router-link>

          <router-link
            to="/admin/plans"
            class="sider-item"
            :title="uiState.siderCollapsed ? '套餐管理' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <polygon points="12 2 2 7 12 12 22 7 12 2" />
                <polyline points="2 17 12 22 22 17" />
                <polyline points="2 12 12 17 22 12" />
              </svg>
            </span>
            <span class="sider-item-label">套餐管理</span>
          </router-link>

          <router-link
            to="/admin/invites"
            class="sider-item"
            :title="uiState.siderCollapsed ? '邀请码' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <path d="M21 2l-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0l3 3L22 7l-3-3m-3.5 3.5L19 4" />
              </svg>
            </span>
            <span class="sider-item-label">邀请码</span>
          </router-link>

          <router-link
            to="/admin/tutorials"
            class="sider-item"
            :title="uiState.siderCollapsed ? '教程管理' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7" />
                <path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z" />
              </svg>
            </span>
            <span class="sider-item-label">教程管理</span>
          </router-link>

          <router-link
            to="/admin/downloads"
            class="sider-item"
            :title="uiState.siderCollapsed ? '软件管理' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z" />
                <polyline points="3.27 6.96 12 12.01 20.73 6.96" />
                <line x1="12" y1="22.08" x2="12" y2="12" />
              </svg>
            </span>
            <span class="sider-item-label">软件管理</span>
          </router-link>

          <router-link
            to="/admin/settings"
            class="sider-item"
            :title="uiState.siderCollapsed ? '系统设置' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="12" cy="12" r="3" />
                <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z" />
              </svg>
            </span>
            <span class="sider-item-label">系统设置</span>
          </router-link>
        </div>
      </nav>

      <!-- 底部实用工具区（sider-utility） -->
      <div class="sider-utility">
        <button
          type="button"
          class="sider-util-btn"
          :title="uiState.theme === 'dark' ? '切换为亮色模式' : '切换为暗色模式'"
          @click="toggleTheme"
        >
          <span class="sider-item-icon" aria-hidden="true">
            <svg
              v-if="uiState.theme === 'dark'"
              viewBox="0 0 24 24"
              width="17"
              height="17"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <circle cx="12" cy="12" r="5" />
              <line x1="12" y1="1" x2="12" y2="3" />
              <line x1="12" y1="21" x2="12" y2="23" />
              <line x1="4.22" y1="4.22" x2="5.64" y2="5.64" />
              <line x1="18.36" y1="18.36" x2="19.78" y2="19.78" />
              <line x1="1" y1="12" x2="3" y2="12" />
              <line x1="21" y1="12" x2="23" y2="12" />
              <line x1="4.22" y1="19.78" x2="5.64" y2="18.36" />
              <line x1="18.36" y1="5.64" x2="19.78" y2="4.22" />
            </svg>
            <svg
              v-else
              viewBox="0 0 24 24"
              width="17"
              height="17"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
            </svg>
          </span>
          <span class="sider-item-label">{{ uiState.theme === 'dark' ? '亮色模式' : '暗色模式' }}</span>
        </button>

        <div class="sider-user-card" :title="`${authState.user?.username || ''} (${isAdmin ? '管理员' : '成员'})`">
          <span class="sider-user-avatar">{{ userInitial }}</span>
          <div class="sider-user-meta">
            <div class="sider-user-name">{{ authState.user?.username }}</div>
            <span class="sider-role-badge" :class="isAdmin ? 'is-admin' : 'is-member'">
              {{ isAdmin ? '管理员' : '成员' }}
            </span>
          </div>
        </div>

        <button
          type="button"
          class="sider-util-btn sider-logout-btn"
          :title="uiState.siderCollapsed ? '退出登录' : undefined"
          @click="onLogout"
        >
          <span class="sider-item-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
              <polyline points="16 17 21 12 16 7" />
              <line x1="21" y1="12" x2="9" y2="12" />
            </svg>
          </span>
          <span class="sider-item-label">退出登录</span>
        </button>
      </div>
    </aside>

    <!-- 右侧主内容区 -->
    <div class="app-main">
      <!-- 移动端顶部抽屉栏（< 900px 可见） -->
      <header class="mobile-topbar">
        <button
          type="button"
          class="mobile-menu-btn"
          aria-label="打开导航菜单"
          @click="mobileDrawerOpen = true"
        >
          <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <line x1="3" y1="6" x2="21" y2="6" />
            <line x1="3" y1="12" x2="21" y2="12" />
            <line x1="3" y1="18" x2="21" y2="18" />
          </svg>
        </button>

        <div class="mobile-topbar-brand">
          <span class="brand-mark brand-mark-sm" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
              <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" />
              <path d="M12 22V12" />
              <path d="M21 7l-9 5-9-5" />
            </svg>
          </span>
          <span class="mobile-topbar-title">{{ authState.siteName }}</span>
        </div>

        <button
          type="button"
          class="mobile-menu-btn"
          :title="uiState.theme === 'dark' ? '切换为亮色模式' : '切换为暗色模式'"
          @click="toggleTheme"
        >
          <svg
            v-if="uiState.theme === 'dark'"
            viewBox="0 0 24 24"
            width="18"
            height="18"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <circle cx="12" cy="12" r="5" />
            <line x1="12" y1="1" x2="12" y2="3" />
            <line x1="12" y1="21" x2="12" y2="23" />
            <line x1="4.22" y1="4.22" x2="5.64" y2="5.64" />
            <line x1="18.36" y1="18.36" x2="19.78" y2="19.78" />
            <line x1="1" y1="12" x2="3" y2="12" />
            <line x1="21" y1="12" x2="23" y2="12" />
            <line x1="4.22" y1="19.78" x2="5.64" y2="18.36" />
            <line x1="18.36" y1="5.64" x2="19.78" y2="4.22" />
          </svg>
          <svg
            v-else
            viewBox="0 0 24 24"
            width="18"
            height="18"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
          </svg>
        </button>
      </header>

      <!-- 简洁页面标题栏（仅显示当前页面标题与副标题，无重复导航 Tab） -->
      <div class="page-shell">
        <div v-if="resolvedTitle" class="page-header">
          <div>
            <h1 class="page-title">{{ resolvedTitle }}</h1>
            <p v-if="resolvedSubtitle" class="page-subtitle">{{ resolvedSubtitle }}</p>
          </div>
          <div v-if="$slots['header-extra']" class="page-header-extra">
            <slot name="header-extra" />
          </div>
        </div>

        <main class="page-body">
          <slot />
        </main>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { authState, logout, showToast } from '../stores/auth'
import { toggleSiderCollapsed, toggleTheme, uiState } from '../stores/ui'

const props = defineProps<{
  title?: string
  subtitle?: string
}>()

const route = useRoute()
const router = useRouter()
const mobileDrawerOpen = ref(false)

const isAdmin = computed(() => authState.user?.role === 'admin')

const userInitial = computed(() => {
  const name = authState.user?.username?.trim()
  return name ? name.slice(0, 1).toUpperCase() : 'U'
})

const resolvedTitle = computed(() => {
  if (props.title) return props.title
  return typeof route.meta.title === 'string' ? route.meta.title : ''
})

const resolvedSubtitle = computed(() => {
  if (props.subtitle) return props.subtitle
  return typeof route.meta.subtitle === 'string' ? route.meta.subtitle : ''
})

watch(
  () => route.fullPath,
  () => {
    mobileDrawerOpen.value = false
  },
)

async function onLogout() {
  mobileDrawerOpen.value = false
  await logout()
  showToast('已退出登录', 'info')
  router.push('/login')
}
</script>
