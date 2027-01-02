import { marked } from 'marked'
import DOMPurify from 'dompurify'

marked.setOptions({
  gfm: true,
  breaks: true,
})

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let val = bytes
  let idx = 0
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024
    idx++
  }
  return `${val >= 100 ? val.toFixed(0) : val >= 10 ? val.toFixed(1) : val.toFixed(2)} ${units[idx]}`
}

export function formatDate(iso: string | null | undefined): string {
  if (!iso) return '长期有效'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '-'
  return d.toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
}

export function formatShortDate(iso: string | null | undefined): string {
  if (!iso) return '不限'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '-'
  return d.toLocaleDateString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  })
}

export function statusLabel(status: string): string {
  switch (status) {
    case 'active':
      return '正常'
    case 'disabled':
      return '已停用'
    case 'expired':
      return '已到期'
    case 'traffic_exceeded':
      return '流量超限'
    default:
      return status
  }
}

export function platformLabel(p: string): string {
  switch (p) {
    case 'windows':
      return 'Windows'
    case 'macos':
      return 'macOS'
    case 'ios':
      return 'iOS'
    case 'android':
      return 'Android'
    case 'general':
      return '通用说明'
    default:
      return '其他'
  }
}

export function resetCycleLabel(c: string): string {
  switch (c) {
    case 'monthly':
      return '每月 1 日重置'
    case 'every_30d':
      return '每 30 天重置'
    case 'none':
      return '不自动重置'
    default:
      return c
  }
}

export function hwidModeLabel(mode: string): string {
  switch (mode) {
    case 'off':
      return '已关闭'
    case 'track':
      return '兼容记录'
    case 'strict':
      return '严格强制'
    default:
      return mode
  }
}

export function probeStatusLabel(status: string): string {
  switch (status) {
    case 'online':
      return '入口可达'
    case 'degraded':
      return '高延迟'
    case 'offline':
      return '入口不可达'
    default:
      return '待检测'
  }
}

export function formatTimeShort(iso: string | null | undefined): string {
  if (!iso) return '尚未检测'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '-'
  return d.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}

export function shortHWID(hwid: string): string {
  if (!hwid) return '-'
  if (hwid.length <= 16) return hwid
  return `${hwid.slice(0, 8)}…${hwid.slice(-6)}`
}

export function renderSafeMarkdown(md: string): string {
  const rawHtml = marked.parse(md || '', { async: false }) as string
  return DOMPurify.sanitize(rawHtml, {
    USE_PROFILES: { html: true },
  })
}

export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Fallback below
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.left = '-9999px'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

export function buildClashImportURL(clashSubURL: string, name: string): string {
  return `clash://install-config?url=${encodeURIComponent(clashSubURL)}&name=${encodeURIComponent(name || '3x-ui-portal')}`
}

export function buildShadowrocketImportURL(v2raySubURL: string, name: string): string {
  const bytes = new TextEncoder().encode(v2raySubURL)
  let binary = ''
  for (const b of bytes) {
    binary += String.fromCharCode(b)
  }
  const b64 = btoa(binary)
  return `shadowrocket://add/sub://${b64}?remark=${encodeURIComponent(name || '3x-ui-portal')}`
}
