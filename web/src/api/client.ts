import {
  apiGetCached,
  clearAllApiCache,
  invalidateApiCache,
  invalidateForMutation,
  peekApiCache,
  setApiCacheData,
  setApiCacheFetcher,
  setApiCacheSession,
} from './cache'
export type { ApiCacheGetOptions } from './cache'
export {
  apiGetCached,
  clearAllApiCache,
  invalidateApiCache,
  invalidateForMutation,
  peekApiCache,
  setApiCacheData,
  setApiCacheSession,
}

export class ApiError extends Error {
  status: number
  data?: any
  constructor(status: number, message: string, data?: any) {
    super(message)
    this.status = status
    this.data = data
  }
}

type UnauthorizedHandler = (url: string) => boolean
let unauthorizedHandler: UnauthorizedHandler | null = null

export function setUnauthorizedHandler(handler: UnauthorizedHandler | null) {
  unauthorizedHandler = handler
}

function isAuthPublicEndpoint(url: string): boolean {
  return (
    url.startsWith('/api/auth/login') ||
    url.startsWith('/api/auth/logout') ||
    url.startsWith('/api/auth/register') ||
    url.startsWith('/api/setup')
  )
}

async function handleResponse<T>(res: Response, url: string): Promise<T> {
  const ct = res.headers.get('content-type') || ''
  let data: any = null
  if (ct.includes('application/json')) {
    data = await res.json().catch(() => null)
  } else {
    const text = await res.text().catch(() => '')
    data = text ? { error: text } : null
  }
  if (!res.ok) {
    if (res.status === 401 && !isAuthPublicEndpoint(url) && unauthorizedHandler) {
      const expired = unauthorizedHandler(url)
      if (expired) {
        throw new ApiError(res.status, '登录已过期，请重新登录', data)
      }
    }
    throw new ApiError(res.status, data?.error || `请求失败 (${res.status})`, data)
  }
  return data as T
}

export interface ApiRequestOptions {
  signal?: AbortSignal
}

export async function apiGet<T>(url: string, options?: ApiRequestOptions): Promise<T> {
  const res = await fetch(url, {
    method: 'GET',
    credentials: 'include',
    headers: { Accept: 'application/json' },
    signal: options?.signal,
  })
  return handleResponse<T>(res, url)
}

export async function apiPost<T>(url: string, body?: unknown, options?: ApiRequestOptions): Promise<T> {
  const res = await fetch(url, {
    method: 'POST',
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json',
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
    signal: options?.signal,
  })
  const data = await handleResponse<T>(res, url)
  invalidateForMutation(url)
  return data
}

export async function apiPut<T>(url: string, body?: unknown): Promise<T> {
  const res = await fetch(url, {
    method: 'PUT',
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json',
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  const data = await handleResponse<T>(res, url)
  invalidateForMutation(url)
  return data
}

export async function apiDelete<T>(url: string): Promise<T> {
  const res = await fetch(url, {
    method: 'DELETE',
    credentials: 'include',
    headers: { Accept: 'application/json' },
  })
  const data = await handleResponse<T>(res, url)
  invalidateForMutation(url)
  return data
}

export async function apiUpload<T>(url: string, formData: FormData): Promise<T> {
  const res = await fetch(url, {
    method: 'POST',
    credentials: 'include',
    body: formData,
  })
  const data = await handleResponse<T>(res, url)
  invalidateForMutation(url)
  return data
}

setApiCacheFetcher(apiGet)
