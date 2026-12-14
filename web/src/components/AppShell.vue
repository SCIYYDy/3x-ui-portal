<template>
  <div>
    <header class="topbar">
      <div class="topbar-inner">
        <router-link to="/" class="brand">
          <span class="brand-mark">3X</span>
          <span>{{ authState.siteName }}</span>
        </router-link>

        <nav class="nav-links">
          <router-link to="/" class="nav-link" exact-active-class="router-link-active">个人中心</router-link>
          <router-link to="/downloads" class="nav-link">软件下载</router-link>
          <router-link to="/tutorials" class="nav-link">图文教程</router-link>
          <router-link v-if="authState.user?.role === 'admin'" to="/admin" class="nav-link">管理后台</router-link>
        </nav>

        <div class="topbar-right">
          <span class="badge badge-muted">{{ authState.user?.username }}</span>
          <button class="btn btn-sm" @click="onLogout">退出</button>
        </div>
      </div>
    </header>

    <main class="container">
      <slot />
    </main>
  </div>
</template>

<script setup lang="ts">
import { useRouter } from 'vue-router'
import { authState, logout, showToast } from '../stores/auth'

const router = useRouter()

async function onLogout() {
  await logout()
  showToast('已退出登录', 'info')
  router.push('/login')
}
</script>
