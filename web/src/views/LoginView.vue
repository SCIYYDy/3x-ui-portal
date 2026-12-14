<template>
  <div class="auth-page">
    <div class="auth-card">
      <div class="brand" style="margin-bottom: 16px;">
        <span class="brand-mark">3X</span>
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
        <button class="btn btn-primary" style="width: 100%; margin-top: 4px;" :disabled="loading">
          {{ loading ? '登录中...' : '登录' }}
        </button>
      </form>

      <div style="margin-top: 18px; text-align: center; font-size: 13px; color: var(--text-muted);">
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
    const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/'
    router.push(redirect)
  } catch (err: any) {
    errorMsg.value = err?.message || '登录失败'
  } finally {
    loading.value = false
  }
}
</script>
