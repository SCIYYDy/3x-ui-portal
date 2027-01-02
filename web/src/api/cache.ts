export const DEFAULT_STALE_TIME_MS = 12_000 // 12s fresh window
export const DEFAULT_MAX_AGE_MS = 5 * 60_000 // 5min max cache retention

export interface CacheFetcherOptions {
  signal?: AbortSignal
}

export type CacheFetcher = <T>(url: string, options?: CacheFetcherOptions) => Promise<T>

export interface ApiCacheGetOptions<T = unknown> {
  staleTime?: number
  maxAge?: number
  force?: boolean
  signal?: AbortSignal
  onRevalidate?: (data: T) => void
  onRevalidateError?: (err: unknown) => void
  fetcher?: CacheFetcher
}

interface CacheEntry<T = unknown> {
  data: T
  updatedAt: number
  sessionKey: string
}

interface InFlightEntry<T = unknown> {
  promise: Promise<T>
  startedSeq: number
  sessionKey: string
}

const cacheStore = new Map<string, CacheEntry>()
const inFlightStore = new Map<string, InFlightEntry>()

let defaultFetcher: CacheFetcher | null = null
let currentSessionKey = 'anon'
let cacheGeneration = 0
let mutationSeq = 0
const keyInvalidatedSeq = new Map<string, number>()
let nowFn: () => number = () => Date.now()

export function setApiCacheFetcher(fetcher: CacheFetcher) {
  defaultFetcher = fetcher
}

export function setApiCacheClock(fn: () => number) {
  nowFn = fn
}

export function getApiCacheSession(): string {
  return currentSessionKey
}

/**
 * Binds cache ownership to a specific authenticated session (e.g. user ID / username).
 * Switching accounts or logging out clears all cached data and invalidates any in-flight requests.
 */
export function setApiCacheSession(sessionKey: string | null) {
  const next = (sessionKey || '').trim() || 'anon'
  if (next !== currentSessionKey) {
    currentSessionKey = next
    clearAllApiCache()
  }
}

/**
 * Immediately clears all cached entries and prevents any in-flight request from writing back.
 */
export function clearAllApiCache() {
  cacheGeneration++
  mutationSeq++
  cacheStore.clear()
  inFlightStore.clear()
  keyInvalidatedSeq.clear()
}

function matchesPrefix(url: string, prefix: string): boolean {
  const cleanPrefix = prefix.replace(/\/+$/, '')
  if (!cleanPrefix) return false
  return (
    url === cleanPrefix ||
    url.startsWith(`${cleanPrefix}/`) ||
    url.startsWith(`${cleanPrefix}?`)
  )
}

function maxInvalidatedSeqFor(url: string): number {
  let maxSeq = 0
  for (const [prefix, seq] of keyInvalidatedSeq.entries()) {
    if (matchesPrefix(url, prefix) && seq > maxSeq) {
      maxSeq = seq
    }
  }
  return maxSeq
}

/**
 * Synchronously reads cached data for url if present for the active session and within maxAge.
 */
export function peekApiCache<T>(url: string, maxAge = DEFAULT_MAX_AGE_MS): T | undefined {
  const entry = cacheStore.get(url)
  if (!entry) return undefined
  if (entry.sessionKey !== currentSessionKey) {
    cacheStore.delete(url)
    return undefined
  }
  const age = nowFn() - entry.updatedAt
  if (age > maxAge) {
    cacheStore.delete(url)
    return undefined
  }
  return entry.data as T
}

/**
 * Updates cached value directly (useful when a mutation already returns fresh state).
 */
export function setApiCacheData<T>(url: string, data: T) {
  cacheStore.set(url, {
    data,
    updatedAt: nowFn(),
    sessionKey: currentSessionKey,
  })
}

/**
 * Invalidates all cached entries and in-flight deductions matching any of the given URL prefixes.
 */
export function invalidateApiCache(prefixes: string[]) {
  if (!prefixes || prefixes.length === 0) return
  mutationSeq++
  const seq = mutationSeq

  for (const raw of prefixes) {
    const p = raw.replace(/\/+$/, '')
    if (!p) continue
    keyInvalidatedSeq.set(p, seq)
  }

  for (const key of Array.from(cacheStore.keys())) {
    if (prefixes.some((p) => matchesPrefix(key, p))) {
      cacheStore.delete(key)
    }
  }

  for (const key of Array.from(inFlightStore.keys())) {
    if (prefixes.some((p) => matchesPrefix(key, p))) {
      inFlightStore.delete(key)
    }
  }
}

const MUTATION_INVALIDATION_RULES: Array<{ match: (path: string) => boolean; prefixes: string[] }> = [
  {
    match: (p) => matchesPrefix(p, '/api/admin/plans') && !/^\/api\/admin\/plans\/\d+\/preview\/?$/.test(p),
    prefixes: [
      '/api/admin/plans',
      '/api/admin/node-catalog',
      '/api/admin/users',
      '/api/admin/invites',
      '/api/admin/overview',
      '/api/admin/nodes/status',
      '/api/member/dashboard',
      '/api/member/nodes/status',
      '/api/dashboard',
    ],
  },
  {
    match: (p) =>
      (matchesPrefix(p, '/api/admin/node-catalog') && !/^\/api\/admin\/node-catalog\/\d+\/preview\/?$/.test(p)) ||
      (matchesPrefix(p, '/api/admin/cf-pool') && p !== '/api/admin/cf-pool/preview'),
    prefixes: [
      '/api/admin/node-catalog',
      '/api/admin/cf-pool',
      '/api/admin/plans',
      '/api/admin/overview',
      '/api/admin/nodes/status',
      '/api/member/dashboard',
      '/api/member/nodes/status',
      '/api/dashboard',
    ],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/downloads'),
    prefixes: ['/api/admin/downloads', '/api/downloads'],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/tutorials'),
    prefixes: ['/api/admin/tutorials', '/api/tutorials'],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/invites'),
    prefixes: ['/api/admin/invites', '/api/admin/overview'],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/users'),
    prefixes: [
      '/api/admin/users',
      '/api/admin/overview',
      '/api/member/dashboard',
      '/api/member/devices',
      '/api/member/nodes/status',
      '/api/dashboard',
      '/api/me/devices',
    ],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/xui/inbounds') || matchesPrefix(p, '/api/admin/inbounds'),
    prefixes: [
      '/api/admin/xui/inbounds',
      '/api/admin/inbounds',
      '/api/admin/node-catalog',
      '/api/admin/plans',
      '/api/admin/overview',
      '/api/admin/nodes/status',
      '/api/member/dashboard',
      '/api/member/nodes/status',
      '/api/dashboard',
    ],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/settings') || matchesPrefix(p, '/api/admin/rulesets'),
    prefixes: [
      '/api/admin/settings',
      '/api/admin/rulesets',
      '/api/member/dashboard',
      '/api/member/devices',
      '/api/dashboard',
    ],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/site-logo'),
    prefixes: ['/api/admin/settings'],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/sync'),
    prefixes: ['/api/admin/overview', '/api/admin/users', '/api/member/dashboard', '/api/dashboard'],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/nodes/probe'),
    prefixes: ['/api/admin/nodes/status', '/api/admin/overview', '/api/member/nodes/status'],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/traffic/sample'),
    prefixes: ['/api/admin/traffic/summary', '/api/admin/traffic/non-node/top'],
  },
  {
    match: (p) => matchesPrefix(p, '/api/admin/ip-guard'),
    prefixes: [
      '/api/admin/ip-guard/overview',
      '/api/admin/ip-guard/bans',
      '/api/admin/ip-guard/anomalies',
      '/api/admin/ip-guard/ips',
    ],
  },
  {
    match: (p) =>
      matchesPrefix(p, '/api/member') ||
      matchesPrefix(p, '/api/dashboard') ||
      matchesPrefix(p, '/api/me'),
    prefixes: [
      '/api/member/dashboard',
      '/api/member/devices',
      '/api/member/nodes/status',
      '/api/dashboard',
      '/api/me/devices',
      '/api/admin/users',
      '/api/admin/overview',
    ],
  },
]

/**
 * Automatically invalidates dependent cache keys after a successful write request.
 */
export function invalidateForMutation(url: string): string[] {
  const path = url.split('?')[0] || url
  const matchedPrefixes = new Set<string>()
  for (const rule of MUTATION_INVALIDATION_RULES) {
    if (rule.match(path)) {
      for (const prefix of rule.prefixes) {
        matchedPrefixes.add(prefix)
      }
    }
  }
  const list = Array.from(matchedPrefixes)
  if (list.length > 0) {
    invalidateApiCache(list)
  }
  return list
}

function startFetch<T>(url: string, fetcher: CacheFetcher, force: boolean, signal?: AbortSignal): Promise<T> {
  const existing = inFlightStore.get(url)
  if (!force && existing && existing.sessionKey === currentSessionKey) {
    return existing.promise as Promise<T>
  }

  const genAtStart = cacheGeneration
  const sessionAtStart = currentSessionKey
  const seqAtStart = mutationSeq

  // Do not pass caller's abort signal into a shared in-flight request unless this is a dedicated forced fetch,
  // so one component unmounting doesn't abort a shared deduplicated request for another mounted consumer.
  const fetchOptions = force && signal ? { signal } : undefined

  const promise = fetcher<T>(url, fetchOptions)
    .then((data) => {
      const invalidatedAfterStart = maxInvalidatedSeqFor(url) > seqAtStart
      if (genAtStart === cacheGeneration && sessionAtStart === currentSessionKey && !invalidatedAfterStart) {
        cacheStore.set(url, {
          data,
          updatedAt: nowFn(),
          sessionKey: sessionAtStart,
        })
      }
      return data
    })
    .finally(() => {
      const cur = inFlightStore.get(url)
      if (cur && cur.promise === promise) {
        inFlightStore.delete(url)
      }
    })

  inFlightStore.set(url, {
    promise,
    startedSeq: seqAtStart,
    sessionKey: sessionAtStart,
  })
  return promise
}

/**
 * Stale-While-Revalidate (SWR) GET helper with in-flight request deduplication and session isolation.
 * - Fresh hit (age <= staleTime): resolves immediately with cached data, no network request.
 * - Stale hit (staleTime < age <= maxAge): resolves immediately with cached data and triggers
 *   a silent background revalidation calling options.onRevalidate(freshData) upon completion.
 * - Cache miss / expired / force=true: executes (or joins) an in-flight GET request and caches the result.
 */
export async function apiGetCached<T>(url: string, options: ApiCacheGetOptions<T> = {}): Promise<T> {
  const staleTime = options.staleTime ?? DEFAULT_STALE_TIME_MS
  const maxAge = options.maxAge ?? DEFAULT_MAX_AGE_MS
  const force = Boolean(options.force)
  const fetcher = options.fetcher ?? defaultFetcher

  if (!fetcher) {
    throw new Error('API cache fetcher is not configured')
  }

  if (!force) {
    const entry = cacheStore.get(url)
    if (entry && entry.sessionKey === currentSessionKey) {
      const age = nowFn() - entry.updatedAt
      if (age <= maxAge) {
        if (age > staleTime) {
          const genAtStart = cacheGeneration
          const sessionAtStart = currentSessionKey
          const seqAtStart = mutationSeq
          void startFetch<T>(url, fetcher, false)
            .then((fresh) => {
              const invalidatedAfterStart = maxInvalidatedSeqFor(url) > seqAtStart
              if (genAtStart === cacheGeneration && sessionAtStart === currentSessionKey && !invalidatedAfterStart) {
                options.onRevalidate?.(fresh)
              }
            })
            .catch((err) => {
              options.onRevalidateError?.(err)
            })
        }
        return entry.data as T
      }
      cacheStore.delete(url)
    }
  }

  return startFetch<T>(url, fetcher, force, options.signal)
}
