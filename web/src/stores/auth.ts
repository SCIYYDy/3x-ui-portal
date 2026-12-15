import { reactive } from 'vue'
import { apiGet, apiPost } from '../api/client'
import type { User } from '../types'

interface ToastItem {
  id: number
  type: 'success' | 'error' | 'info'
  message: string
}

let toastSeq = 1

export const authState = reactive({
  initialized: false,
  needsSetup: false,
  siteName: '3x-ui 团队门户',
  announcement: '',
  publicBaseURL: '',
  user: null as User | null,
  toasts: [] as ToastItem[],
})

export function showToast(message: string, type: 'success' | 'error' | 'info' = 'success') {
  if (authState.toasts.some((t) => t.message === message && t.type === type)) {
    return
  }
  const id = toastSeq++
  authState.toasts.push({ id, type, message })
  setTimeout(() => {
    const idx = authState.toasts.findIndex((t) => t.id === id)
    if (idx !== -1) authState.toasts.splice(idx, 1)
  }, 3200)
}

export async function loadInitialState() {
  try {
    const pub = await apiGet<{
      site_name: string
      announcement: string
      needs_setup: boolean
      public_base_url: string
    }>('/api/public/site')
    authState.siteName = pub.site_name || '3x-ui 团队门户'
    authState.announcement = pub.announcement || ''
    authState.needsSetup = pub.needs_setup
    authState.publicBaseURL = pub.public_base_url || window.location.origin
    document.title = authState.siteName
  } catch {
    // ignore
  }

  if (!authState.needsSetup) {
    try {
      const me = await apiGet<{ user: User }>('/api/auth/me')
      authState.user = me.user
    } catch {
      authState.user = null
    }
  } else {
    authState.user = null
  }
  authState.initialized = true
}

export async function logout() {
  try {
    await apiPost('/api/auth/logout')
  } catch {
    // ignore
  }
  authState.user = null
}
