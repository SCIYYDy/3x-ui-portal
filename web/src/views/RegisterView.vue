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
      <div class="auth-brand">{{ displayBrandName }}</div>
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
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { apiPost } from '../api/client'
import { authState, showToast, syncAuthSessionUser } from '../stores/auth'
import { toggleTheme, uiState } from '../stores/ui'
import type { User } from '../types'

const route = useRoute()
const router = useRouter()

const displayBrandName = computed(() => {
  const name = (authState.siteName || '').trim()
  if (!name || name === '3x-ui 团队门户') return '3X-UI Portal'
  return name
})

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
    syncAuthSessionUser(res.user)
    showToast('注册成功，已为您自动开通节点订阅！')
    router.push('/dashboard')
  } catch (err: any) {
    errorMsg.value = err?.message || '注册失败'
  } finally {
    loading.value = false
  }
}
</script>
