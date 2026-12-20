import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import { createElement, useEffect } from 'react'
import { afterEach, expect, it, vi } from 'vitest'
import { APIError } from '../../api/client'
import { AutoRefreshProvider } from './AutoRefreshProvider'
import { WarmInventoryCache, useWarmInventoryCache } from './WarmInventoryCache'
import { resetUXMetrics, trafficCounters } from '../../observability/uxMetrics'

const warmKeys = [
  ['resources', 'pods'],
  ['resources', 'services'],
  ['resources', 'configmaps'],
  ['resources', 'events'],
  ['resources', 'workloads'],
]

// Mirrors the real client path: a 429 answer becomes a thrown APIError that
// carries the Retry-After budget.
async function fetchEnvelope(): Promise<Response> {
  const response = await globalThis.fetch('/api/v1/warm')
  if (!response.ok) {
    const retryAfter = Number(response.headers.get('Retry-After') ?? 0)
    const payload = (await response.json()) as { code?: string }
    throw new APIError(response.status, { code: payload.code ?? 'UNKNOWN' }, undefined, retryAfter > 0 ? retryAfter * 1_000 : undefined)
  }
  return response
}

function metricCalls() {
  return (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.map(([input]) => String(input)).filter((path) => path.includes('/api/v1/'))
}

function WarmProbe({ keys }: { keys: string[][] }) {
  const register = useWarmInventoryCache()
  useEffect(() => {
    if (!register) return
    for (const key of keys) register(key)
  }, [register, keys])
  return null
}

function mount(auto: boolean, keys: string[][] = warmKeys): QueryClient {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    createElement(
      QueryClientProvider,
      { client: queryClient },
      createElement(AutoRefreshProvider, { initialEnabled: auto, children: createElement(WarmInventoryCache, null, createElement(WarmProbe, { keys })) }),
    ),
  )
  return queryClient
}

function seedWarmQueries(queryClient: QueryClient, error?: APIError) {
  for (const key of warmKeys) {
    const query = queryClient.getQueryCache().build(queryClient, { queryKey: key, queryFn: fetchEnvelope })
    query.setData({ page: { next: "" }, items: [] } as never)
    if (error) query.setState({ error, errorUpdatedAt: Date.now() })
  }
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetUXMetrics()
})

it('Auto off means zero warm-up queries', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: { page: { next: "" }, items: [] } }), { headers: { 'Content-Type': 'application/json' } })))
  const queryClient = mount(false)
  seedWarmQueries(queryClient)
  await vi.advanceTimersByTimeAsync(60_000)
  expect(metricCalls()).toHaveLength(0)
})

it('a hidden tab never issues warm-up queries', async () => {
  vi.useFakeTimers()
  const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: { page: { next: "" }, items: [] } }), { headers: { 'Content-Type': 'application/json' } })))
  const queryClient = mount(true)
  seedWarmQueries(queryClient)
  await vi.advanceTimersByTimeAsync(60_000)
  expect(metricCalls()).toHaveLength(0)
  visibility.mockRestore()
})

it('keeps visited inventories warm while Auto is on', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: { page: { next: "" }, items: [] } }), { headers: { 'Content-Type': 'application/json' } })))
  const queryClient = mount(true)
  seedWarmQueries(queryClient)
  await vi.advanceTimersByTimeAsync(20_000)
  expect(metricCalls().length).toBeGreaterThanOrEqual(warmKeys.length)
})

it('suspends every warm-up refresh while a throttled query is inside its Retry-After window', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ code: 'RATE_LIMITED', message: 'The cluster is throttling requests.' }), { status: 429, headers: { 'Content-Type': 'application/json', 'Retry-After': '30' } })))
  const queryClient = mount(true)
  seedWarmQueries(queryClient, new APIError(429, { code: 'RATE_LIMITED', message: 'The cluster is throttling requests.' }, undefined, 30_000))
  await vi.advanceTimersByTimeAsync(25_000)
  expect(metricCalls()).toHaveLength(0)
  // After the Retry-After window the warm cycle resumes.
  await vi.advanceTimersByTimeAsync(15_000)
  expect(metricCalls().length).toBeGreaterThan(0)
})

it('stops the current cycle as soon as the tab becomes hidden', async () => {
  vi.useFakeTimers()
  const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
  vi.stubGlobal('fetch', vi.fn(async () => {
    visibility.mockReturnValue('hidden')
    return new Response('{}')
  }))
  seedWarmQueries(mount(true))
  await vi.advanceTimersByTimeAsync(10_000)
  expect(metricCalls()).toHaveLength(1)
})

it('cuts background warm-up traffic by more than the 30% budget across a degraded window', async () => {
  vi.useFakeTimers()
  // Every warm query keeps answering 429 with Retry-After: 30 for the whole window.
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ code: 'RATE_LIMITED', message: 'The cluster is throttling requests.' }), { status: 429, headers: { 'Content-Type': 'application/json', 'Retry-After': '30' } })))
  const queryClient = mount(true)
  seedWarmQueries(queryClient)
  // Ten minutes of sustained cluster pressure.
  await vi.advanceTimersByTimeAsync(600_000)
  // The pre-item-09 cadence retried all five inventories every 5 s (600
  // attempts); the budget requires at least a 30% reduction.
  const baseline = (600 / 5) * warmKeys.length
  expect(metricCalls().length).toBeLessThanOrEqual(Math.floor(baseline * 0.7))
  expect(metricCalls()).toHaveLength(20)
})

it('reports local background-traffic counters without touching the cluster', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: { page: { next: "" }, items: [] } }), { headers: { 'Content-Type': 'application/json' } })))
  const queryClient = mount(true)
  seedWarmQueries(queryClient)
  await vi.advanceTimersByTimeAsync(20_000)
  const counters = trafficCounters()
  expect(counters.warm).toBeGreaterThan(0)
  expect(counters.visible).toBe(0)
  expect(counters.throttled).toBe(0)
})
