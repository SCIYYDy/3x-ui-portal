<template>
  <div class="app-layout" :class="{ 'sider-is-collapsed': uiState.siderCollapsed }">
    <!-- 移动端抽屉遮罩（防误关闭：遮罩点击/外部触控/拖出松开/Esc 均不关闭，仅右上角 × 或正常导航关闭） -->
    <div
      v-if="mobileDrawerOpen"
      class="sider-backdrop"
      data-drawer-backdrop
      @click.self.stop
      @mousedown.self.stop
      @mouseup.self.stop
      @pointerdown.self.stop
      @pointerup.self.stop
      @touchstart.self.stop
      @touchend.self.stop
    />

    <!-- 左侧固定侧边栏（严格对齐 3X-UI v3.12.0） -->
    <aside
      ref="drawerAsideRef"
      class="app-sider"
      :class="{
        'is-collapsed': uiState.siderCollapsed,
        'is-mobile-open': mobileDrawerOpen,
      }"
      :aria-modal="mobileDrawerOpen ? 'true' : undefined"
      :role="mobileDrawerOpen ? 'dialog' : undefined"
      data-mobile-drawer
    >
      <!-- 顶部 54px 品牌与极简图标行 -->
      <div class="sider-header">
        <router-link
          to="/dashboard"
          class="sider-brand"
          :title="authState.siteName"
          @click="mobileDrawerOpen = false"
        >
          <span class="sider-brand-name">{{ displayBrandName }}</span>
        </router-link>

        <div class="sider-header-actions">
          <!-- 固定 / 折叠侧边栏图钉图标 -->
          <button
            type="button"
            class="sider-icon-btn desktop-only"
            :class="{ 'is-active': !uiState.siderCollapsed }"
            :title="uiState.siderCollapsed ? '展开并固定侧边栏' : '折叠侧边栏'"
            :aria-label="uiState.siderCollapsed ? '展开侧边栏' : '折叠侧边栏'"
            @click="toggleSiderCollapsed"
          >
            <svg
              viewBox="0 0 24 24"
              width="15"
              height="15"
              fill="none"
              stroke="currentColor"
              stroke-width="1.9"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <path d="M12 17v5" />
              <path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z" />
            </svg>
          </button>

          <!-- 亮 / 暗色主题切换图标 -->
          <button
            type="button"
            class="sider-icon-btn"
            :title="uiState.theme === 'dark' ? '切换为亮色模式' : '切换为暗色模式'"
            :aria-label="uiState.theme === 'dark' ? '切换为亮色模式' : '切换为暗色模式'"
            @click="toggleTheme"
          >
            <svg
              v-if="uiState.theme === 'dark'"
              viewBox="0 0 24 24"
              width="15"
              height="15"
              fill="none"
              stroke="currentColor"
              stroke-width="1.9"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <circle cx="12" cy="12" r="4.5" />
              <line x1="12" y1="2" x2="12" y2="4" />
              <line x1="12" y1="20" x2="12" y2="22" />
              <line x1="4.93" y1="4.93" x2="6.34" y2="6.34" />
              <line x1="17.66" y1="17.66" x2="19.07" y2="19.07" />
              <line x1="2" y1="12" x2="4" y2="12" />
              <line x1="20" y1="12" x2="22" y2="12" />
              <line x1="4.93" y1="19.07" x2="6.34" y2="17.66" />
              <line x1="17.66" y1="6.34" x2="19.07" y2="4.93" />
            </svg>
            <svg
              v-else
              viewBox="0 0 24 24"
              width="15"
              height="15"
              fill="none"
              stroke="currentColor"
              stroke-width="1.9"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
            </svg>
          </button>

          <button
            ref="drawerCloseBtnRef"
            type="button"
            class="sider-icon-btn mobile-only"
            aria-label="关闭菜单"
            title="关闭菜单"
            data-drawer-close-btn
            @click="closeMobileDrawer"
          >
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <path d="M18 6L6 18" />
              <path d="M6 6l12 12" />
            </svg>
          </button>
        </div>
      </div>

      <!-- 中部主导航菜单（无多余灰字分组头，仅以细线分隔成员与管理菜单） -->
      <nav class="sider-nav" aria-label="主导航">
        <router-link
          to="/dashboard"
          class="sider-item"
          :title="uiState.siderCollapsed ? '个人概览' : undefined"
          @click="mobileDrawerOpen = false"
        >
          <span class="sider-item-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
              <circle cx="12" cy="12" r="9" />
              <path d="M12 12l4-3" />
              <path d="M8.5 16.5a5.5 5.5 0 0 1 7 0" />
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
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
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
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
              <path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20" />
              <path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z" />
            </svg>
          </span>
          <span class="sider-item-label">使用教程</span>
        </router-link>

        <template v-if="isAdmin">
          <div class="sider-divider" />

          <router-link
            to="/admin/overview"
            class="sider-item"
            :title="uiState.siderCollapsed ? '运维概览' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
                <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />
              </svg>
            </span>
            <span class="sider-item-label">运维概览</span>
          </router-link>

          <router-link
            to="/admin/inbounds"
            class="sider-item"
            :title="uiState.siderCollapsed ? '入站管理' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
                <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                <polyline points="15 3 21 3 21 9" />
                <line x1="10" y1="14" x2="21" y2="3" />
              </svg>
            </span>
            <span class="sider-item-label">入站管理</span>
          </router-link>

          <router-link
            to="/admin/users"
            class="sider-item"
            :title="uiState.siderCollapsed ? '成员管理' : undefined"
            @click="mobileDrawerOpen = false"
          >
            <span class="sider-item-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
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
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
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
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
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
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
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
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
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
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="12" cy="12" r="3" />
                <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z" />
              </svg>
            </span>
            <span class="sider-item-label">系统设置</span>
          </router-link>
        </template>
      </nav>

      <!-- 底部极简退出与用户行（严格对齐 3X-UI 左下角） -->
      <div class="sider-footer">
        <button
          type="button"
          class="sider-logout-btn"
          :title="uiState.siderCollapsed ? '登出' : undefined"
          @click="onLogout"
        >
          <span class="sider-item-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
              <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
              <polyline points="16 17 21 12 16 7" />
              <line x1="21" y1="12" x2="9" y2="12" />
            </svg>
          </span>
          <span class="sider-item-label">登出</span>
        </button>

        <div
          class="sider-user-foot"
          :title="`${authState.user?.username || ''} (${isAdmin ? '管理员' : '成员'})`"
        >
          <svg
            viewBox="0 0 24 24"
            width="13"
            height="13"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
            style="flex-shrink: 0;"
          >
            <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
            <circle cx="12" cy="7" r="4" />
          </svg>
          <span class="sider-user-foot-text">
            {{ authState.user?.username }} · {{ isAdmin ? '管理员' : '成员' }}
          </span>
        </div>
      </div>
    </aside>

    <!-- 右侧 100% 全宽流式主内容区 -->
    <div class="app-main">
      <!-- 移动端顶部抽屉栏（< 900px 可见） -->
      <header class="mobile-topbar">
        <button
          ref="drawerOpenBtnRef"
          type="button"
          class="mobile-menu-btn"
          aria-label="打开导航菜单"
          @click="openMobileDrawer"
        >
          <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <line x1="3" y1="6" x2="21" y2="6" />
            <line x1="3" y1="12" x2="21" y2="12" />
            <line x1="3" y1="18" x2="21" y2="18" />
          </svg>
        </button>

        <span class="mobile-topbar-title">{{ displayBrandName }}</span>

        <button
          type="button"
          class="mobile-menu-btn"
          :title="uiState.theme === 'dark' ? '切换为亮色模式' : '切换为暗色模式'"
          @click="toggleTheme"
        >
          <svg
            v-if="uiState.theme === 'dark'"
            viewBox="0 0 24 24"
            width="17"
            height="17"
            fill="none"
            stroke="currentColor"
            stroke-width="1.9"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <circle cx="12" cy="12" r="4.5" />
            <line x1="12" y1="2" x2="12" y2="4" />
            <line x1="12" y1="20" x2="12" y2="22" />
            <line x1="4.93" y1="4.93" x2="6.34" y2="6.34" />
            <line x1="17.66" y1="17.66" x2="19.07" y2="19.07" />
            <line x1="2" y1="12" x2="4" y2="12" />
            <line x1="20" y1="12" x2="22" y2="12" />
            <line x1="4.93" y1="19.07" x2="6.34" y2="17.66" />
            <line x1="17.66" y1="6.34" x2="19.07" y2="4.93" />
          </svg>
          <svg
            v-else
            viewBox="0 0 24 24"
            width="17"
            height="17"
            fill="none"
            stroke="currentColor"
            stroke-width="1.9"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
          </svg>
        </button>
      </header>

      <div class="page-shell">
        <main class="page-body">
          <slot />
        </main>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { authState, logout, showToast } from '../stores/auth'
import { toggleSiderCollapsed, toggleTheme, uiState } from '../stores/ui'
import {
  computeFocusTrapTarget,
  getFocusableElements,
  isNativePopupControl,
  nextPanelLayerId,
  panelLayerStack,
} from '../utils/panelCloseGuard'

const route = useRoute()
const router = useRouter()
const mobileDrawerOpen = ref(false)
const drawerLayerId = nextPanelLayerId('drawer')
const drawerAsideRef = ref<HTMLElement | null>(null)
const drawerCloseBtnRef = ref<HTMLButtonElement | null>(null)
const drawerOpenBtnRef = ref<HTMLButtonElement | null>(null)
let drawerKeydownBound = false

const isAdmin = computed(() => authState.user?.role === 'admin')

const displayBrandName = computed(() => {
  const name = (authState.siteName || '').trim()
  if (!name || name === '3x-ui 团队门户') return '3X-UI Portal'
  return name
})

function onDrawerWindowKeydown(e: KeyboardEvent) {
  if (!mobileDrawerOpen.value) return
  if (!panelLayerStack.isTopLayer(drawerLayerId)) return

  if (e.key === 'Tab') {
    const container = drawerAsideRef.value
    if (!container) return
    const focusables = getFocusableElements(container)
    if (focusables.length === 0) return
    const activeEl = document.activeElement as HTMLElement | null
    const currentIdx = activeEl ? focusables.indexOf(activeEl) : -1
    const targetIdx = computeFocusTrapTarget(focusables.length, currentIdx, e.shiftKey)
    if (targetIdx !== null) {
      e.preventDefault()
      focusables[targetIdx].focus()
    }
    return
  }

  if (e.key !== 'Escape') return
  if (isNativePopupControl(e.target as HTMLElement | null)) return
  // Esc never closes the mobile navigation drawer
  e.stopPropagation()
}

function bindDrawerKeydown() {
  if (drawerKeydownBound || typeof window === 'undefined') return
  window.addEventListener('keydown', onDrawerWindowKeydown)
  drawerKeydownBound = true
}

function unbindDrawerKeydown() {
  if (!drawerKeydownBound || typeof window === 'undefined') return
  window.removeEventListener('keydown', onDrawerWindowKeydown)
  drawerKeydownBound = false
}

function openMobileDrawer() {
  mobileDrawerOpen.value = true
}

function closeMobileDrawer() {
  const decision = panelLayerStack.evaluateClose(drawerLayerId, 'close_button')
  if (decision.action !== 'close') return
  mobileDrawerOpen.value = false
}

watch(mobileDrawerOpen, (isOpen, wasOpen) => {
  if (isOpen && !wasOpen) {
    panelLayerStack.register(drawerLayerId)
    bindDrawerKeydown()
    void nextTick(() => {
      drawerCloseBtnRef.value?.focus()
    })
  } else if (!isOpen && wasOpen) {
    panelLayerStack.unregister(drawerLayerId)
    unbindDrawerKeydown()
    if (drawerOpenBtnRef.value && drawerOpenBtnRef.value.isConnected) {
      void nextTick(() => {
        drawerOpenBtnRef.value?.focus()
      })
    }
  }
})

watch(
  () => route.fullPath,
  () => {
    mobileDrawerOpen.value = false
  },
)

onBeforeUnmount(() => {
  panelLayerStack.unregister(drawerLayerId)
  unbindDrawerKeydown()
})

async function onLogout() {
  mobileDrawerOpen.value = false
  await logout()
  showToast('已退出登录', 'info')
  router.push('/login')
}
</script>
