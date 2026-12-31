import assert from 'node:assert/strict'
import test from 'node:test'
import {
  apiGetCached,
  clearAllApiCache,
  invalidateApiCache,
  invalidateForMutation,
  peekApiCache,
  setApiCacheClock,
  setApiCacheSession,
} from '../src/api/cache.ts'

function createDeferred<T>() {
  let resolve!: (val: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

test('SWR cache hit within staleTime, background revalidate when stale, and expiry after maxAge', async () => {
  let now = 1_000_000
  setApiCacheClock(() => now)
  setApiCacheSession('1:admin:admin')
  clearAllApiCache()

  let fetchCount = 0
  const fetcher = async <T>(url: string): Promise<T> => {
    fetchCount++
    return { url, seq: fetchCount } as T
  }

  // 1. Cold miss -> fetches once
  const first = await apiGetCached<{ url: string; seq: number }>('/api/admin/plans', {
    staleTime: 10_000,
    maxAge: 60_000,
    fetcher,
  })
  assert.equal(first.seq, 1)
  assert.equal(fetchCount, 1)
  assert.deepEqual(peekApiCache('/api/admin/plans'), { url: '/api/admin/plans', seq: 1 })

  // 2. Fresh hit (5s later < 10s staleTime) -> 0 extra fetches
  now += 5_000
  const second = await apiGetCached<{ url: string; seq: number }>('/api/admin/plans', {
    staleTime: 10_000,
    maxAge: 60_000,
    fetcher,
  })
  assert.equal(second.seq, 1)
  assert.equal(fetchCount, 1)

  // 3. Stale hit (15s later > 10s staleTime, <= 60s maxAge) -> returns stale immediately AND revalidates in background
  now += 10_000
  const revalidated = createDeferred<{ url: string; seq: number }>()
  const third = await apiGetCached<{ url: string; seq: number }>('/api/admin/plans', {
    staleTime: 10_000,
    maxAge: 60_000,
    fetcher,
    onRevalidate: (fresh) => revalidated.resolve(fresh),
  })
  assert.equal(third.seq, 1)
  const freshData = await revalidated.promise
  assert.equal(freshData.seq, 2)
  assert.equal(fetchCount, 2)
  assert.deepEqual(peekApiCache('/api/admin/plans'), { url: '/api/admin/plans', seq: 2 })

  // 4. Force refresh skips cache and fetches seq=3
  const forced = await apiGetCached<{ url: string; seq: number }>('/api/admin/plans', {
    staleTime: 10_000,
    maxAge: 60_000,
    force: true,
    fetcher,
  })
  assert.equal(forced.seq, 3)
  assert.equal(fetchCount, 3)

  // 5. After maxAge -> cache expired, awaits fresh fetch seq=4
  now += 61_000
  assert.equal(peekApiCache('/api/admin/plans', 60_000), undefined)
  const afterExpiry = await apiGetCached<{ url: string; seq: number }>('/api/admin/plans', {
    staleTime: 10_000,
    maxAge: 60_000,
    fetcher,
  })
  assert.equal(afterExpiry.seq, 4)
  assert.equal(fetchCount, 4)
})

test('In-flight request deduplication shares one network request across concurrent callers', async () => {
  let now = 2_000_000
  setApiCacheClock(() => now)
  setApiCacheSession('1:admin:admin')
  clearAllApiCache()

  let fetchCount = 0
  const deferred = createDeferred<{ items: string[] }>()
  const fetcher = async <T>(): Promise<T> => {
    fetchCount++
    return (await deferred.promise) as T
  }

  const p1 = apiGetCached<{ items: string[] }>('/api/admin/users', { fetcher })
  const p2 = apiGetCached<{ items: string[] }>('/api/admin/users', { fetcher })
  const p3 = apiGetCached<{ items: string[] }>('/api/admin/users', { fetcher })

  assert.equal(fetchCount, 1)
  deferred.resolve({ items: ['alice', 'bob'] })

  const [r1, r2, r3] = await Promise.all([p1, p2, p3])
  assert.deepEqual(r1.items, ['alice', 'bob'])
  assert.deepEqual(r2.items, ['alice', 'bob'])
  assert.deepEqual(r3.items, ['alice', 'bob'])
  assert.equal(fetchCount, 1)
})

test('Mutation invalidation clears dependent resources while preserving unrelated cache entries', async () => {
  let now = 3_000_000
  setApiCacheClock(() => now)
  setApiCacheSession('1:admin:admin')
  clearAllApiCache()

  const seed = async (url: string, val: string) =>
    apiGetCached<string>(url, { fetcher: async <T>() => val as T })

  await seed('/api/admin/plans', 'plans-v1')
  await seed('/api/admin/users', 'users-v1')
  await seed('/api/admin/invites', 'invites-v1')
  await seed('/api/admin/overview', 'overview-v1')
  await seed('/api/member/dashboard', 'dash-v1')
  await seed('/api/admin/tutorials', 'tutorials-v1')
  await seed('/api/downloads', 'downloads-v1')

  // Mutating a plan invalidates plans/node-catalog/users/invites/overview/dashboard, NOT tutorials or downloads
  const invalidated = invalidateForMutation('/api/admin/plans/3')
  assert.ok(invalidated.includes('/api/admin/plans'))
  assert.ok(invalidated.includes('/api/admin/node-catalog'))
  assert.ok(invalidated.includes('/api/admin/users'))
  assert.ok(invalidated.includes('/api/admin/invites'))
  assert.ok(invalidated.includes('/api/admin/overview'))
  assert.ok(invalidated.includes('/api/member/dashboard'))
  assert.equal(peekApiCache('/api/admin/plans'), undefined)
  assert.equal(peekApiCache('/api/admin/users'), undefined)
  assert.equal(peekApiCache('/api/admin/invites'), undefined)
  assert.equal(peekApiCache('/api/admin/overview'), undefined)
  assert.equal(peekApiCache('/api/member/dashboard'), undefined)
  assert.equal(peekApiCache('/api/admin/tutorials'), 'tutorials-v1')
  assert.equal(peekApiCache('/api/downloads'), 'downloads-v1')

  // Dry-run plan preview POST must NOT invalidate any caches
  await seed('/api/admin/plans', 'plans-v2')
  await seed('/api/admin/node-catalog', 'catalog-v1')
  const previewInv = invalidateForMutation('/api/admin/plans/3/preview')
  assert.deepEqual(previewInv, [])
  assert.equal(peekApiCache('/api/admin/plans'), 'plans-v2')
  assert.equal(peekApiCache('/api/admin/node-catalog'), 'catalog-v1')

  // Mutating node-catalog or cf-pool invalidates node-catalog, plans, overview, dashboard
  await seed('/api/admin/overview', 'overview-v2')
  await seed('/api/member/dashboard', 'dash-v1b')
  const cfPoolInv = invalidateForMutation('/api/admin/cf-pool/refresh')
  assert.ok(cfPoolInv.includes('/api/admin/node-catalog'))
  assert.ok(cfPoolInv.includes('/api/admin/plans'))
  assert.equal(peekApiCache('/api/admin/node-catalog'), undefined)
  assert.equal(peekApiCache('/api/admin/plans'), undefined)
  assert.equal(peekApiCache('/api/admin/overview'), undefined)
  assert.equal(peekApiCache('/api/member/dashboard'), undefined)
  assert.equal(peekApiCache('/api/admin/tutorials'), 'tutorials-v1')

  // Mutating xui inbounds also invalidates node-catalog
  await seed('/api/admin/node-catalog', 'catalog-v2')
  const inbInv = invalidateForMutation('/api/admin/xui/inbounds/4/enable')
  assert.ok(inbInv.includes('/api/admin/node-catalog'))
  assert.equal(peekApiCache('/api/admin/node-catalog'), undefined)

  // Mutating downloads invalidates both /api/admin/downloads and /api/downloads
  await seed('/api/admin/downloads', 'adm-dl-v1')
  invalidateForMutation('/api/admin/downloads/9')
  assert.equal(peekApiCache('/api/admin/downloads'), undefined)
  assert.equal(peekApiCache('/api/downloads'), undefined)
  assert.equal(peekApiCache('/api/admin/tutorials'), 'tutorials-v1')

  // Mutating settings/rulesets invalidates settings, rulesets, dashboard
  await seed('/api/admin/settings', 'settings-v1')
  await seed('/api/admin/rulesets', 'rulesets-v1')
  await seed('/api/member/dashboard', 'dash-v2')
  invalidateForMutation('/api/admin/rulesets/sync')
  assert.equal(peekApiCache('/api/admin/settings'), undefined)
  assert.equal(peekApiCache('/api/admin/rulesets'), undefined)
  assert.equal(peekApiCache('/api/member/dashboard'), undefined)

  // Mutating site-logo invalidates /api/admin/settings while preserving unrelated caches
  await seed('/api/admin/settings', 'settings-v2')
  await seed('/api/admin/rulesets', 'rulesets-v2')
  const logoInvalidated = invalidateForMutation('/api/admin/site-logo')
  assert.deepEqual(logoInvalidated, ['/api/admin/settings'])
  assert.equal(peekApiCache('/api/admin/settings'), undefined)
  assert.equal(peekApiCache('/api/admin/rulesets'), 'rulesets-v2')
  assert.equal(peekApiCache('/api/admin/tutorials'), 'tutorials-v1')

  // Mutating member devices invalidates member dashboard/devices & admin users
  await seed('/api/member/devices', 'dev-v1')
  await seed('/api/admin/users', 'users-v2')
  invalidateForMutation('/api/member/devices/7')
  assert.equal(peekApiCache('/api/member/devices'), undefined)
  assert.equal(peekApiCache('/api/admin/users'), undefined)

  // Mutating IP guard invalidates IP guard overview, bans, anomalies, and IP details without affecting unrelated caches
  await seed('/api/admin/ip-guard/overview', 'ipg-v1')
  await seed('/api/admin/ip-guard/bans?status=history', 'ipg-bans-v1')
  await seed('/api/admin/ip-guard/anomalies', 'ipg-anom-v1')
  await seed('/api/admin/ip-guard/ips/198.51.100.5', 'ipg-detail-v1')
  const ipgInv = invalidateForMutation('/api/admin/ip-guard/bans')
  assert.ok(ipgInv.includes('/api/admin/ip-guard/overview'))
  assert.ok(ipgInv.includes('/api/admin/ip-guard/bans'))
  assert.ok(ipgInv.includes('/api/admin/ip-guard/anomalies'))
  assert.ok(ipgInv.includes('/api/admin/ip-guard/ips'))
  assert.equal(peekApiCache('/api/admin/ip-guard/overview'), undefined)
  assert.equal(peekApiCache('/api/admin/ip-guard/bans?status=history'), undefined)
  assert.equal(peekApiCache('/api/admin/ip-guard/anomalies'), undefined)
  assert.equal(peekApiCache('/api/admin/ip-guard/ips/198.51.100.5'), undefined)
  assert.equal(peekApiCache('/api/admin/tutorials'), 'tutorials-v1')
})

test('In-flight GET started before mutation does not pollute cache with stale response', async () => {
  let now = 4_000_000
  setApiCacheClock(() => now)
  setApiCacheSession('1:admin:admin')
  clearAllApiCache()

  const slowGet = createDeferred<string>()
  const p = apiGetCached<string>('/api/admin/tutorials', {
    fetcher: async <T>() => (await slowGet.promise) as T,
  })

  // Mutation happens while GET is still in flight
  invalidateApiCache(['/api/admin/tutorials'])

  // Slow GET resolves after mutation
  slowGet.resolve('stale-tutorials')
  const val = await p
  assert.equal(val, 'stale-tutorials')
  assert.equal(peekApiCache('/api/admin/tutorials'), undefined)
})

test('Session isolation clears cache on account switch or logout and blocks cross-session writes', async () => {
  let now = 5_000_000
  setApiCacheClock(() => now)
  setApiCacheSession('1:alice:member')
  clearAllApiCache()

  await apiGetCached('/api/member/dashboard', {
    fetcher: async <T>() => ({ user: 'alice' }) as T,
  })
  assert.deepEqual(peekApiCache('/api/member/dashboard'), { user: 'alice' })

  // Start an in-flight request for alice, then switch session to bob before it resolves
  const alicePending = createDeferred<{ user: string }>()
  const pAlice = apiGetCached<{ user: string }>('/api/member/devices', {
    fetcher: async <T>() => (await alicePending.promise) as T,
  })

  setApiCacheSession('2:bob:member')
  assert.equal(peekApiCache('/api/member/dashboard'), undefined)

  // Alice's delayed response must NEVER enter Bob's cache
  alicePending.resolve({ user: 'alice' })
  await pAlice
  assert.equal(peekApiCache('/api/member/devices'), undefined)

  // Logout clears everything
  await apiGetCached('/api/member/dashboard', {
    fetcher: async <T>() => ({ user: 'bob' }) as T,
  })
  assert.deepEqual(peekApiCache('/api/member/dashboard'), { user: 'bob' })
  setApiCacheSession(null)
  assert.equal(peekApiCache('/api/member/dashboard'), undefined)
})
