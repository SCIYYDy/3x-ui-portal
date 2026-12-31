import { createRouter, createWebHistory } from 'vue-router'
import { clearAllApiCache, setApiCacheSession, setUnauthorizedHandler } from '../api/client'
import { authState, loadInitialState, showToast } from '../stores/auth'

import SetupView from '../views/SetupView.vue'
import LoginView from '../views/LoginView.vue'
import RegisterView from '../views/RegisterView.vue'
import DashboardView from '../views/DashboardView.vue'
import DownloadsView from '../views/DownloadsView.vue'
import TutorialsView from '../views/TutorialsView.vue'
import AdminView from '../views/AdminView.vue'

import AdminOverviewTab from '../components/admin/AdminOverviewTab.vue'
import AdminInboundsTab from '../components/admin/AdminInboundsTab.vue'
import AdminUsersTab from '../components/admin/AdminUsersTab.vue'
import AdminPlansTab from '../components/admin/AdminPlansTab.vue'
import AdminInvitesTab from '../components/admin/AdminInvitesTab.vue'
import AdminTutorialsTab from '../components/admin/AdminTutorialsTab.vue'
import AdminDownloadsTab from '../components/admin/AdminDownloadsTab.vue'
import AdminSettingsTab from '../components/admin/AdminSettingsTab.vue'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/setup', name: 'setup', component: SetupView, meta: { public: true } },
    { path: '/login', name: 'login', component: LoginView, meta: { public: true } },
    { path: '/register', name: 'register', component: RegisterView, meta: { public: true } },
    { path: '/', redirect: '/dashboard' },
    {
      path: '/dashboard',
      name: 'dashboard',
      component: DashboardView,
      meta: {
        requiresAuth: true,
        title: '个人概览',
        subtitle: '查看套餐流量、通用订阅地址、节点在线状态与已绑设备',
      },
    },
    {
      path: '/downloads',
      name: 'downloads',
      component: DownloadsView,
      meta: {
        requiresAuth: true,
        title: '软件下载',
        subtitle: '各平台推荐客户端直连下载与 SHA256 完整性校验',
      },
    },
    {
      path: '/tutorials',
      name: 'tutorials',
      component: TutorialsView,
      meta: {
        requiresAuth: true,
        title: '使用教程',
        subtitle: '按设备平台查阅配置步骤，轻松导入通用订阅链接',
      },
    },
    {
      path: '/admin',
      component: AdminView,
      redirect: '/admin/overview',
      meta: { requiresAuth: true, requiresAdmin: true },
      children: [
        {
          path: 'overview',
          name: 'admin-overview',
          component: AdminOverviewTab,
          meta: {
            title: '运维概览',
            subtitle: '站点全局统计、3x-ui 后端同步状态与单机节点探活',
          },
        },
        {
          path: 'inbounds',
          name: 'admin-inbounds',
          component: AdminInboundsTab,
          meta: {
            title: '入站管理',
            subtitle: '管理 3x-ui 入站配置、Portal 节点对接与共享 CF 地址池',
          },
        },
        {
          path: 'users',
          name: 'admin-users',
          component: AdminUsersTab,
          meta: {
            title: '成员管理',
            subtitle: '启停账号、续期、切换套餐、管理设备与重置凭证',
          },
        },
        {
          path: 'plans',
          name: 'admin-plans',
          component: AdminPlansTab,
          meta: {
            title: '套餐管理',
            subtitle: '配置流量配额、倍率、重置周期、可用节点与同步影响预览',
          },
        },
        {
          path: 'invites',
          name: 'admin-invites',
          component: AdminInvitesTab,
          meta: {
            title: '邀请码',
            subtitle: '生成与管理团队注册邀请码并追踪使用记录',
          },
        },
        {
          path: 'tutorials',
          name: 'admin-tutorials',
          component: AdminTutorialsTab,
          meta: {
            title: '教程管理',
            subtitle: '编辑与发布各平台 Markdown 图文使用说明',
          },
        },
        {
          path: 'downloads',
          name: 'admin-downloads',
          component: AdminDownloadsTab,
          meta: {
            title: '软件管理',
            subtitle: '上传本地托管安装包或维护外部下载镜像源',
          },
        },
        {
          path: 'settings',
          name: 'admin-settings',
          component: AdminSettingsTab,
          meta: {
            title: '系统设置',
            subtitle: '3x-ui 后端连接、HWID 管控策略、探活间隔与站点外观',
          },
        },
        {
          path: ':pathMatch(.*)*',
          redirect: '/admin/overview',
        },
      ],
    },
    { path: '/:pathMatch(.*)*', redirect: '/dashboard' },
  ],
})

router.beforeEach(async (to) => {
  if (!authState.initialized) {
    await loadInitialState()
  }

  if (authState.needsSetup) {
    if (to.path !== '/setup') return '/setup'
    return true
  }

  if (to.path === '/setup') {
    return authState.user ? '/dashboard' : '/login'
  }

  const requiresAuth = to.matched.some((r) => r.meta.requiresAuth)
  const requiresAdmin = to.matched.some((r) => r.meta.requiresAdmin)

  if (requiresAuth && !authState.user) {
    return { path: '/login', query: { redirect: to.fullPath } }
  }

  if (requiresAdmin && authState.user?.role !== 'admin') {
    return '/dashboard'
  }

  if ((to.path === '/login' || to.path === '/register') && authState.user) {
    return '/dashboard'
  }

  return true
})

let lastSessionExpiredAt = 0
let redirectingToLogin = false

setUnauthorizedHandler((url) => {
  if (!authState.initialized && url.startsWith('/api/auth/me')) {
    authState.user = null
    clearAllApiCache()
    setApiCacheSession(null)
    return false
  }
  const now = Date.now()
  const hadSession = authState.user !== null
  const withinExpiryBurst = lastSessionExpiredAt > 0 && now - lastSessionExpiredAt < 2500
  const isSessionExpired = hadSession || withinExpiryBurst

  authState.user = null
  clearAllApiCache()
  setApiCacheSession(null)
  const currentPath = router.currentRoute.value.path
  const isPublicPage = currentPath === '/login' || currentPath === '/register' || currentPath === '/setup'

  if (hadSession) {
    lastSessionExpiredAt = now
    showToast('登录已过期，请重新登录', 'error')
  }

  if (!isPublicPage && !redirectingToLogin) {
    redirectingToLogin = true
    const redirect = router.currentRoute.value.fullPath
    void router
      .replace({
        path: '/login',
        query: redirect && redirect !== '/login' ? { redirect } : undefined,
      })
      .finally(() => {
        redirectingToLogin = false
      })
  }
  return isSessionExpired
})

export default router
