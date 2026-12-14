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
        <span>{{ authState.siteName }}</span>
      </div>
      <h1 class="auth-title">欢迎登录</h1>
      <p class="auth-subtitle">使用您的团队账号查看订阅、下载客户端与查阅教程</p>

      <div v-if="errorMsg" class="banner banner-danger">{{ errorMsg }}</div>

      <form @submit.prevent="onSubmit">
        <div class="form-group">
          <label class="form-label">用户名</label>
          <input v-model="username" class="input" autocomplete="username" required placeholder="请输入用户名" />
        </div>
        <div class="form-group">
          <label class="form-label">密码</label>
          <input v-model="password" type="password" class="input" autocomplete="current-password" required placeholder="请输入密码" />
        </div>
        <button class="btn btn-primary auth-submit-btn" :disabled="loading">
          {{ loading ? '登录中...' : '登录' }}
        </button>
      </form>

      <div class="auth-footer">
        有团队邀请码？ <router-link to="/register">立即凭码注册</router-link>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { apiPost } from '../api/client'
import { authState, showToast } from '../stores/auth'
import { toggleTheme, uiState } from '../stores/ui'
import type { User } from '../types'

const route = useRoute()
const router = useRouter()
const username = ref('')
const password = ref('')
const loading = ref(false)
const errorMsg = ref('')

async function onSubmit() {
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await apiPost<{ user: User }>('/api/auth/login', {
      username: username.value,
      password: password.value,
    })
    authState.user = res.user
    showToast(`欢迎回来，${res.user.username}`)
    const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/dashboard'
    router.push(redirect)
  } catch (err: any) {
    errorMsg.value = err?.message || '登录失败'
  } finally {
    loading.value = false
  }
}
</script>
