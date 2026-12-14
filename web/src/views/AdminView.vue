<template>
  <AppShell>
    <div style="display: flex; align-items: center; justify-content: space-between; margin-bottom: 12px; flex-wrap: wrap; gap: 8px;">
      <h1 style="margin: 0; font-size: 20px;">管理后台</h1>
      <span class="badge badge-info">管理员视图</span>
    </div>

    <div class="tabs">
      <button
        v-for="tab in tabs"
        :key="tab.key"
        class="tab-btn"
        :class="{ active: activeTab === tab.key }"
        @click="activeTab = tab.key"
      >
        {{ tab.label }}
      </button>
    </div>

    <AdminOverviewTab v-if="activeTab === 'overview'" />
    <AdminSettingsTab v-else-if="activeTab === 'settings'" />
    <AdminPlansTab v-else-if="activeTab === 'plans'" />
    <AdminInvitesTab v-else-if="activeTab === 'invites'" />
    <AdminUsersTab v-else-if="activeTab === 'users'" />
    <AdminTutorialsTab v-else-if="activeTab === 'tutorials'" />
    <AdminDownloadsTab v-else-if="activeTab === 'downloads'" />
  </AppShell>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import AppShell from '../components/AppShell.vue'
import AdminOverviewTab from '../components/admin/AdminOverviewTab.vue'
import AdminSettingsTab from '../components/admin/AdminSettingsTab.vue'
import AdminPlansTab from '../components/admin/AdminPlansTab.vue'
import AdminInvitesTab from '../components/admin/AdminInvitesTab.vue'
import AdminUsersTab from '../components/admin/AdminUsersTab.vue'
import AdminTutorialsTab from '../components/admin/AdminTutorialsTab.vue'
import AdminDownloadsTab from '../components/admin/AdminDownloadsTab.vue'

const tabs = [
  { key: 'overview', label: '概览统计' },
  { key: 'settings', label: '3x-ui 与站点设置' },
  { key: 'plans', label: '套餐管理' },
  { key: 'invites', label: '邀请码管理' },
  { key: 'users', label: '成员管理' },
  { key: 'tutorials', label: '教程管理' },
  { key: 'downloads', label: '软件安装包' },
] as const

const activeTab = ref<(typeof tabs)[number]['key']>('overview')
</script>
