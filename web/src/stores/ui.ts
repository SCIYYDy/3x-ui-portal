import { reactive } from 'vue'

export type ThemeMode = 'light' | 'dark'

const THEME_STORAGE_KEY = 'portal-theme'
const SIDER_STORAGE_KEY = 'portal-sider-collapsed'

function readStoredTheme(): ThemeMode {
  try {
    const val = window.localStorage.getItem(THEME_STORAGE_KEY)
    if (val === 'dark' || val === 'light') return val
  } catch {
    // ignore storage errors
  }
  return 'light'
}

function readStoredSiderCollapsed(): boolean {
  try {
    return window.localStorage.getItem(SIDER_STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

export const uiState = reactive({
  theme: 'light' as ThemeMode,
  siderCollapsed: false,
})

function applyThemeToDOM(theme: ThemeMode) {
  const root = document.documentElement
  root.setAttribute('data-theme', theme)
  root.classList.toggle('dark', theme === 'dark')
}

export function initUIState() {
  uiState.theme = readStoredTheme()
  uiState.siderCollapsed = readStoredSiderCollapsed()
  applyThemeToDOM(uiState.theme)
}

export function setTheme(theme: ThemeMode) {
  uiState.theme = theme
  applyThemeToDOM(theme)
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, theme)
  } catch {
    // ignore storage errors
  }
}

export function toggleTheme() {
  setTheme(uiState.theme === 'dark' ? 'light' : 'dark')
}

export function toggleSiderCollapsed() {
  uiState.siderCollapsed = !uiState.siderCollapsed
  try {
    window.localStorage.setItem(SIDER_STORAGE_KEY, uiState.siderCollapsed ? '1' : '0')
  } catch {
    // ignore storage errors
  }
}
