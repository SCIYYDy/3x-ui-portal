import { reactive } from 'vue'
import { apiGet, apiPost, clearAllApiCache, setApiCacheSession } from '../api/client'
import type { User } from '../types'
import { applySiteFavicon } from '../utils/favicon'

interface ToastItem {
  id: number
  type: 'success' | 'error' | 'info'
  message: string
}

let toastSeq = 1

export const authState = reactive({
  initialized: false,
  needsSetup: false,
  siteName: 'Portal',
  siteLogoUrl: '',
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

export function syncAuthSessionUser(user: User | null) {
  authState.user = user
  if (user) {
    setApiCacheSession(`${user.id}:${user.username}:${user.role}`)
  } else {
    clearAllApiCache()
    setApiCacheSession(null)
  }
}

let initialStatePromise: Promise<void> | null = null

export async function loadInitialState() {
  if (initialStatePromise) {
    return initialStatePromise
  }
  initialStatePromise = (async () => {
    try {
      const pub = await apiGet<{
        site_name: string
        announcement: string
        site_logo_url?: string
        needs_setup: boolean
        public_base_url: string
      }>('/api/public/site')
      authState.siteName = (pub.site_name || '').trim() || 'Portal'
      authState.siteLogoUrl = pub.site_logo_url || ''
      authState.announcement = pub.announcement || ''
      authState.needsSetup = pub.needs_setup
      authState.publicBaseURL = pub.public_base_url || window.location.origin
      document.title = authState.siteName
      applySiteFavicon(authState.siteLogoUrl)
    } catch {
      // ignore
    }

    if (!authState.needsSetup) {
      try {
        const me = await apiGet<{ user: User }>('/api/auth/me')
        syncAuthSessionUser(me.user)
      } catch {
        syncAuthSessionUser(null)
      }
    } else {
      syncAuthSessionUser(null)
    }
    authState.initialized = true
  })().finally(() => {
    initialStatePromise = null
  })
  return initialStatePromise
}

export async function logout() {
  try {
    await apiPost('/api/auth/logout')
  } catch {
    // ignore
  }
  syncAuthSessionUser(null)
}
