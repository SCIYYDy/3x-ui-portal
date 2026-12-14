import { createRouter, createWebHistory } from 'vue-router'
import { authState, loadInitialState } from '../stores/auth'

import SetupView from '../views/SetupView.vue'
import LoginView from '../views/LoginView.vue'
import RegisterView from '../views/RegisterView.vue'
import DashboardView from '../views/DashboardView.vue'
import DownloadsView from '../views/DownloadsView.vue'
import TutorialsView from '../views/TutorialsView.vue'
import AdminView from '../views/AdminView.vue'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/setup', name: 'setup', component: SetupView, meta: { public: true } },
    { path: '/login', name: 'login', component: LoginView, meta: { public: true } },
    { path: '/register', name: 'register', component: RegisterView, meta: { public: true } },
    { path: '/', name: 'dashboard', component: DashboardView, meta: { requiresAuth: true } },
    { path: '/downloads', name: 'downloads', component: DownloadsView, meta: { requiresAuth: true } },
    { path: '/tutorials', name: 'tutorials', component: TutorialsView, meta: { requiresAuth: true } },
    { path: '/admin', name: 'admin', component: AdminView, meta: { requiresAuth: true, requiresAdmin: true } },
    { path: '/:pathMatch(.*)*', redirect: '/' },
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
    return authState.user ? '/' : '/login'
  }

  if (to.meta.requiresAuth && !authState.user) {
    return { path: '/login', query: { redirect: to.fullPath } }
  }

  if (to.meta.requiresAdmin && authState.user?.role !== 'admin') {
    return '/'
  }

  if ((to.path === '/login' || to.path === '/register') && authState.user) {
    return '/'
  }

  return true
})

export default router
