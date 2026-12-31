<template>
  <div class="auth-page">
    <button
      type="button"
      class="auth-theme-btn"
      :title="uiState.theme === 'dark' ? '切换为亮色模式' : '切换为暗色模式'"
      @click="toggleTheme"
    >
      <svg
        v-if="uiState.theme === 'dark'"
        viewBox="0 0 24 24"
        width="16"
        height="16"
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
        width="16"
        height="16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.9"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
      </svg>
    </button>

    <div class="auth-card">
      <div class="auth-brand">3X-UI Portal</div>
      <h1 class="auth-title">首次初始化设置</h1>
      <p class="auth-subtitle">当前尚未初始化管理员。完成后即可进入后台配置 3x-ui 连接、套餐与邀请码。</p>

      <div v-if="errorMsg" class="banner banner-danger">{{ errorMsg }}</div>

      <form @submit.prevent="onSubmit">
        <div class="form-group">
          <label class="form-label">站点名称</label>
          <input v-model="form.site_name" class="input" placeholder="例如：3X-UI Portal" />
        </div>
        <div class="form-group">
          <label class="form-label">管理员用户名</label>
          <input v-model="form.username" class="input" required placeholder="3-32位字母/数字" />
        </div>
        <div class="form-group">
          <label class="form-label">管理员密码</label>
          <input v-model="form.password" type="password" class="input" required minlength="6" placeholder="至少 6 位" />
        </div>
        <button class="btn btn-primary auth-submit-btn" :disabled="loading">
          {{ loading ? '初始化中...' : '完成初始化并登录' }}
        </button>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { apiPost } from '../api/client'
import { authState, showToast, syncAuthSessionUser } from '../stores/auth'
import { toggleTheme, uiState } from '../stores/ui'
import type { User } from '../types'

const router = useRouter()
const loading = ref(false)
const errorMsg = ref('')
const form = reactive({
  site_name: '3X-UI Portal',
  username: 'admin',
  password: '',
})

async function onSubmit() {
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await apiPost<{ user: User }>('/api/setup', form)
    authState.needsSetup = false
    syncAuthSessionUser(res.user)
    const nextSiteName = (form.site_name || '').trim() || authState.siteName || 'Portal'
    authState.siteName = nextSiteName
    document.title = nextSiteName
    showToast('管理员初始化成功')
    router.push('/admin/overview')
  } catch (err: any) {
    errorMsg.value = err?.message || '初始化失败'
  } finally {
    loading.value = false
  }
}
</script>
