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
    </button>

    <div class="auth-card">
      <div class="brand auth-brand">
        <span class="brand-mark" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
            <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" />
            <path d="M12 22V12" />
            <path d="M21 7l-9 5-9-5" />
          </svg>
        </span>
        <span>首次初始化设置</span>
      </div>
      <h1 class="auth-title">创建管理员账号</h1>
      <p class="auth-subtitle">当前尚未初始化管理员。完成后即可进入后台配置 3x-ui 连接、套餐与邀请码。</p>

      <div v-if="errorMsg" class="banner banner-danger">{{ errorMsg }}</div>

      <form @submit.prevent="onSubmit">
        <div class="form-group">
          <label class="form-label">站点名称</label>
          <input v-model="form.site_name" class="input" placeholder="例如：团队节点门户" />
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
import { authState, showToast } from '../stores/auth'
import { toggleTheme, uiState } from '../stores/ui'
import type { User } from '../types'

const router = useRouter()
const loading = ref(false)
const errorMsg = ref('')
const form = reactive({
  site_name: '3x-ui 团队门户',
  username: 'admin',
  password: '',
})

async function onSubmit() {
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await apiPost<{ user: User }>('/api/setup', form)
    authState.needsSetup = false
    authState.user = res.user
    authState.siteName = form.site_name || authState.siteName
    showToast('管理员初始化成功')
    router.push('/admin/overview')
  } catch (err: any) {
    errorMsg.value = err?.message || '初始化失败'
  } finally {
    loading.value = false
  }
}
</script>
