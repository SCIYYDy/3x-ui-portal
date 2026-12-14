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
      <h1 class="auth-title">邀请码注册</h1>
      <p class="auth-subtitle">无需邮箱验证，凭团队邀请码即可自助开通节点订阅</p>

      <div v-if="errorMsg" class="banner banner-danger">{{ errorMsg }}</div>

      <form @submit.prevent="onSubmit">
        <div class="form-group">
          <label class="form-label">邀请码</label>
          <input v-model="form.invite_code" class="input mono" required placeholder="请输入邀请码" />
        </div>
        <div class="form-group">
          <label class="form-label">用户名</label>
          <input v-model="form.username" class="input" required placeholder="3-32位字母/数字/._-" />
        </div>
        <div class="form-group">
          <label class="form-label">登录密码</label>
          <input v-model="form.password" type="password" class="input" required minlength="6" placeholder="至少 6 位密码" />
        </div>
        <div class="form-group">
          <label class="form-label">确认密码</label>
          <input v-model="confirmPassword" type="password" class="input" required minlength="6" placeholder="再次输入密码" />
        </div>
        <button class="btn btn-primary auth-submit-btn" :disabled="loading">
          {{ loading ? '正在自动开户...' : '注册并获取订阅' }}
        </button>
      </form>

      <div class="auth-footer">
        已有账号？ <router-link to="/login">返回登录</router-link>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { apiPost } from '../api/client'
import { authState, showToast } from '../stores/auth'
import { toggleTheme, uiState } from '../stores/ui'
import type { User } from '../types'

const route = useRoute()
const router = useRouter()

const form = reactive({
  invite_code: '',
  username: '',
  password: '',
})
const confirmPassword = ref('')
const loading = ref(false)
const errorMsg = ref('')

onMounted(() => {
  const code = route.query.code
  if (typeof code === 'string' && code.trim()) {
    form.invite_code = code.trim()
  }
})

async function onSubmit() {
  if (form.password !== confirmPassword.value) {
    errorMsg.value = '两次输入的密码不一致'
    return
  }
  loading.value = true
  errorMsg.value = ''
  try {
    const res = await apiPost<{ user: User }>('/api/auth/register', form)
    authState.user = res.user
    showToast('注册成功，已为您自动开通节点订阅！')
    router.push('/dashboard')
  } catch (err: any) {
    errorMsg.value = err?.message || '注册失败'
  } finally {
    loading.value = false
  }
}
</script>
