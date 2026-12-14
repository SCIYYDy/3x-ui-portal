<template>
  <div class="auth-page">
    <div class="auth-card">
      <div class="brand" style="margin-bottom: 16px;">
        <span class="brand-mark">3X</span>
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
        <button class="btn btn-primary" style="width: 100%; margin-top: 4px;" :disabled="loading">
          {{ loading ? '正在自动开户...' : '注册并获取订阅' }}
        </button>
      </form>

      <div style="margin-top: 18px; text-align: center; font-size: 13px; color: var(--text-muted);">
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
    router.push('/')
  } catch (err: any) {
    errorMsg.value = err?.message || '注册失败'
  } finally {
    loading.value = false
  }
}
</script>
