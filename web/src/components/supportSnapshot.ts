import type { QueryClient } from '@tanstack/react-query'
import { APIError } from '../api/client'
import type { Diagnostics, StatusData } from '../api/types'

const names = ['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'] as const
const codes = ['SQLITE_UNAVAILABLE', 'KUBECONFIG_NOT_FOUND', 'KUBECONFIG_INVALID', 'CONTEXT_NOT_FOUND',
  'AUTHENTICATION_UNAVAILABLE', 'FORBIDDEN', 'CLUSTER_UNAVAILABLE', 'REQUEST_TIMEOUT', 'TOO_MANY_REQUESTS']

function size(count?: number) {
  if (count === undefined || !Number.isSafeInteger(count) || count < 1) return 'unknown'
  return count === 1 ? '1' : count <= 10 ? '2-10' : count <= 100 ? '11-100' : '101+'
}

// Only project constants and validated scalars. Never serialize a cache object or error.
export function supportReport(client: QueryClient) {
  const status = client.getQueryData<StatusData>(['local-status'])
  const selection = status?.selection
  const generation = selection?.generation
  const query = generation ? client.getQueryState<Diagnostics>(['diagnostics', generation]) : undefined
  const diagnostics = query?.data?.generation === generation && !query?.error ? query?.data : undefined
  const latency = diagnostics?.performance?.apiServerLatency
  const errors = new Set<string>()
  const components = Object.fromEntries(names.map(name => {
    const component = status?.components?.[name]
    if (component) errors.add(component.code)
    const state = component?.status
    return [name, state === 'healthy' || state === 'degraded' || state === 'unhealthy' ? state : 'unknown']
  }))
  if (query?.error instanceof APIError) errors.add(query.error.code)
  if (generation) {
    for (const { state } of client.getQueryCache().findAll({ queryKey: ['dashboard', 'metrics', generation], type: 'all' })) {
      if (state.error instanceof APIError) {
        errors.add(state.error.code)
        if (components.metrics !== 'unhealthy') components.metrics = 'degraded'
      }
    }
  }
  if (Array.isArray(diagnostics?.errors)) {
    for (const error of diagnostics.errors) errors.add(error?.code)
  }
  if (diagnostics?.performance?.responses429) errors.add('TOO_MANY_REQUESTS')
  const mode = selection?.scopeMode
  return JSON.stringify({
    schema: 1,
    version: typeof status?.version === 'string' && /^v?\d{1,5}\.\d{1,5}\.\d{1,5}$/.test(status.version) ? status.version : 'unknown',
    mode: !status || (selection && mode !== 'single' && mode !== 'list' && mode !== 'all') ? 'unknown' : mode ?? 'none',
    namespaces: size(diagnostics?.cluster?.namespaces ?? (mode === 'all' ? undefined : selection?.namespaceCount)),
    coverage: diagnostics?.complete === true ? 'complete' : diagnostics?.complete === false ? 'partial' : 'unknown',
    apiP95Ms: latency && latency.samples > 0 && Number.isFinite(latency.p95Milliseconds) && latency.p95Milliseconds >= 0
      ? Math.round(latency.p95Milliseconds) : null,
    components,
    errors: codes.filter(code => errors.has(code)),
  }, null, 2)
}
