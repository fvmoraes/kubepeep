import { expect, it } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { supportReport } from './supportSnapshot'
import { APIError } from '../api/client'

it('distinguishes cached metrics failures in the active generation', async () => {
  const client = new QueryClient()
  client.setQueryData(['local-status'], { selection: { generation: 'active' } })
  for (const generation of ['old', 'active']) {
    await client.prefetchQuery({ queryKey: ['dashboard', 'metrics', generation, 'sentinel'], queryFn: () => {
      throw new APIError(503, { code: generation === 'active' ? 'REQUEST_TIMEOUT' : 'FORBIDDEN', message: 'sentinel' })
    } })
  }
  expect(JSON.parse(supportReport(client))).toMatchObject({ components: { metrics: 'degraded' }, errors: ['REQUEST_TIMEOUT'] })
})

it.each([
  ['local', 'sqlite', 'SQLITE_UNAVAILABLE'],
  ['RBAC', 'cluster', 'FORBIDDEN'],
  ['network', 'cluster', 'REQUEST_TIMEOUT'],
  ['Metrics Server', 'metrics', 'CLUSTER_UNAVAILABLE'],
  ['version', 'application', 'unknown'],
])('keeps only bounded evidence for a %s ticket', (ticket, name, code) => {
  const client = new QueryClient()
  client.setQueryData(['local-status'], {
    version: ticket === 'version' ? '0.12.0' : '0.14.0-sentinel',
    selection: { generation: 'sentinel', scopeMode: 'list', cluster: 'sentinel' },
    components: { [name]: { status: 'degraded', code, message: 'sentinel' }, context: { status: 'sentinel', code: 'sentinel' }, sentinel: {} },
  })
  client.setQueryData(['diagnostics', 'sentinel'], {
    generation: 'sentinel', complete: false, cluster: { namespaces: 45, totals: { sentinel: 1 } },
    performance: { apiServerLatency: { samples: 1, p95Milliseconds: 42 }, extra: 'sentinel' },
    namespaces: [{ namespace: 'sentinel' }], errors: [{ code: 'sentinel', message: 'sentinel' }],
  })
  const text = supportReport(client)
  expect(text).not.toContain('sentinel')
  expect(JSON.parse(text)).toEqual({
    schema: 1, version: ticket === 'version' ? '0.12.0' : 'unknown',
    mode: 'list', namespaces: '11-100', coverage: 'partial', apiP95Ms: 42,
    errors: ticket === 'version' ? [] : [code],
    components: { application: 'unknown', sqlite: 'unknown', context: 'unknown', cluster: 'unknown', metrics: 'unknown', kubeconfig: 'unknown', [name]: 'degraded' },
  })
})

it('ignores stale generation data and malformed selection fields', () => {
  const client = new QueryClient()
  client.setQueryData(['local-status'], { selection: { generation: 'new', scopeMode: 'sentinel', namespaceCount: 'sentinel' } })
  client.setQueryData(['diagnostics', 'new'], { generation: 'old', complete: true, errors: [{ code: 'FORBIDDEN' }] })
  expect(JSON.parse(supportReport(client))).toMatchObject({ mode: 'unknown', namespaces: 'unknown', coverage: 'unknown', errors: [] })
})
