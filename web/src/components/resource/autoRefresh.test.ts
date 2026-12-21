import { QueryClient } from '@tanstack/react-query'
import { expect, it } from 'vitest'
import { APIError } from '../../api/client'
import { inventoryRefreshInterval, resourceRefreshInterval, throttledWindow } from './autoRefresh'

it('polls bounded inventories but never denied queries or explicit data/detail reads', () => {
  const client = new QueryClient()
  const query = client.getQueryCache().build(client, { queryKey: ['resources', 'pods'] })
  expect(inventoryRefreshInterval(query)).toBe(5_000)
  query.setData({ page: { next: '' }, items: [] })
  expect(inventoryRefreshInterval(query)).toBe(5_000)
  query.setData({ pages: [{ items: [] }], pageParams: [''] })
  expect(inventoryRefreshInterval(query)).toBe(5_000)
  query.setState({ error: new APIError(403, { code: 'FORBIDDEN', message: 'Denied' }) })
  expect(inventoryRefreshInterval(query)).toBe(false)
  query.setState({ error: null })
  query.setData({ entries: [{ key: 'secret', value: 'value' }] })
  expect(inventoryRefreshInterval(query)).toBe(false)
  const detail = client.getQueryCache().build(client, { queryKey: ['resources', 'pod-detail'] })
  expect(inventoryRefreshInterval(detail)).toBe(false)
  client.clear()
})

it.each([
  [503, 'AUTHORIZATION_UNAVAILABLE', 5_000],
  [504, 'UPSTREAM_TIMEOUT', 5_000],
  [401, 'AUTHENTICATION_UNAVAILABLE', 5_000],
  [403, 'FORBIDDEN', false],
  [409, 'GENERATION_CHANGED', false],
] as const)('uses a bounded recovery interval for %s/%s', (status, code, interval) => {
  const error = new APIError(status, { code, message: 'Resource request failed.' })
  expect(resourceRefreshInterval(error)).toBe(interval)
  for (const data of [undefined, { pages: [{ items: [] }], pageParams: [''] }]) {
    expect(inventoryRefreshInterval({ queryKey: ['resources', 'pods'], state: { error, data } })).toBe(interval)
  }
  expect(inventoryRefreshInterval({ queryKey: ['resources', 'pod-detail'], state: { error, data: undefined } })).toBe(false)
  expect(inventoryRefreshInterval({ queryKey: ['resources', 'secrets'], state: { error, data: { entries: [] } } })).toBe(false)
})

it('honors Retry-After on 429 and keeps unrelated recovery cadences unchanged', () => {
  const throttled = new APIError(429, { code: 'RATE_LIMITED', message: 'The cluster is throttling requests.' }, undefined, 30_000)
  expect(resourceRefreshInterval(throttled)).toBe(30_000)
  expect(throttledWindow(throttled)).toBe(30_000)
  const noHeader = new APIError(429, { code: 'RATE_LIMITED', message: 'The cluster is throttling requests.' })
  expect(resourceRefreshInterval(noHeader)).toBe(15_000)
  expect(throttledWindow(noHeader)).toBe(15_000)
  const metricsThrottled = new APIError(429, { code: 'UPSTREAM_THROTTLED', message: 'The Metrics API is throttling collection.' })
  expect(throttledWindow(metricsThrottled)).toBe(15_000)
  expect(throttledWindow(new APIError(503, { code: 'AUTHORIZATION_UNAVAILABLE', message: 'Unavailable' }))).toBe(0)
  expect(throttledWindow(null)).toBe(0)
})

it('clears the throttle window once a collection answers again', () => {
  expect(resourceRefreshInterval(null)).toBe(5_000)
  expect(throttledWindow(null)).toBe(0)
})
