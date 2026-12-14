<template>
  <div class="auth-page">
    <div class="auth-card">
      <div class="brand" style="margin-bottom: 16px;">
        <span class="brand-mark">3X</span>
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
        <button class="btn btn-primary" style="width: 100%;" :disabled="loading">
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
    router.push('/admin')
  } catch (err: any) {
    errorMsg.value = err?.message || '初始化失败'
  } finally {
    loading.value = false
  }
}
</script>
