import { describe, expect, it, vi } from 'vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import { createElement } from 'react'
import { podHPA, podResourceUsage, resourceUsage, rowMetricBatches, useRowMetrics } from './resourceMetrics'
import type { HorizontalPodAutoscaler, Pod, PodMetric, Workload } from '../../api/types'

function block(pods: unknown[], errors: unknown[] = []) {
  return { complete: true, truncated: false, errors, coverage: null, value: { collectedAt: '2026-10-06T12:00:00Z', windowSeconds: 30, pods, topCPU: [], topMemory: [] } }
}

// O envelope do dashboard valida meta.generation contra a geração ativa.
function payload(pods: unknown[], errors: unknown[] = []) {
  return { data: block(pods, errors), meta: { generation: 'gen_rows' } }
}

function jsonResponse(body: unknown) {
  return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })
}

function RowProbe({ generation, namespaces }: { generation?: string; namespaces: string[] }) {
  const state = useRowMetrics(generation, namespaces)
  const withValues = [...state.metricsByPod.values()].filter((pod) => pod.cpuMillicores !== undefined || pod.memoryBytes !== undefined).length
  return createElement('div', null, `pending=${state.pendingNamespaces.size} samples=${state.metricsByPod.size} values=${withValues} unavailable=${state.unavailable}`)
}

function metricCalls() {
  return (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.map(([input]) => String(input)).filter((path) => path.startsWith('/api/v1/metrics'))
}


describe('row metrics', () => {
  it.each([
    { truncated: true },
    { complete: false },
    { coverage: { requestedNamespaces: 2, completedNamespaces: 1, deniedNamespaces: ['other'], failed: [] } },
  ])('reports partial coverage even without explicit errors: %j', async (partial) => {
    const client = new QueryClient()
    client.setQueryData(['dashboard', 'metrics', 'gen_rows', 'payments'], {
      block: { ...block([{ namespace: 'payments', pod: 'api', cpuMillicores: 10, containers: [] }]), ...partial },
    })
    const view = render(createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments'] })))
    expect(view.container.textContent).toBe('pending=0 samples=1 values=1 unavailable=true')
    view.unmount()
  })
  it('stops waiting on a denied or unavailable collection and shows no sample instead', async () => {
    // Defect 01 at 0.14.0: a failed metrics query kept its namespaces in the
    // pending set forever, so every affected Pod row rendered 'Collecting…'
    // even though the provider answer was final.
    vi.stubGlobal('fetch', vi.fn(async (input: string | URL | Request) => {
      const namespace = new URL(String(input), 'http://127.0.0.1:2748').searchParams.get('namespace') ?? ''
      return namespace === 'payments'
        ? new Response(JSON.stringify({ code: 'FEATURE_UNAVAILABLE', message: 'Metrics Server is unavailable.' }), { status: 503, headers: { 'Content-Type': 'application/json' } })
        : new Response(JSON.stringify({ code: 'FORBIDDEN', message: 'Metrics are forbidden.' }), { status: 403, headers: { 'Content-Type': 'application/json' } })
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const element = createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments', 'billing'] }))
    const view = render(element)
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(2))
    view.rerender(element)
    expect(view.container.textContent).toBe('pending=0 samples=0 values=0 unavailable=true')
    vi.unstubAllGlobals()
  })

  it('fetches one collection per namespace present in the loaded rows and merges the samples', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string | URL | Request) => {
      const namespace = new URL(String(input), 'http://127.0.0.1:2748').searchParams.get('namespace') ?? ''
      const pods = namespace === 'payments'
        ? [{ namespace: 'payments', pod: 'api', uid: 'uid-api', cpuMillicores: 250, memoryBytes: 67108864, containers: [] }]
        : [{ namespace: 'billing', pod: 'worker', uid: 'uid-worker', cpuMillicores: 10, memoryBytes: 1024, containers: [] }]
      return jsonResponse(payload(pods))
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const element = createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments', 'billing'] }))
    const view = render(element)
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(2))
    const requested = metricCalls().map((path) => new URL(path, 'http://127.0.0.1:2748').searchParams.get('namespace')).sort()
    expect(requested).toEqual(['billing', 'payments'])
    view.rerender(element)
    // Ambas as coletas resolveram: nenhum namespace segue pendente e as duas
    // amostras aparecem no mapa mesclado, prontas para as células da tabela.
    expect(view.container.textContent).toBe('pending=0 samples=2 values=2 unavailable=false')
    vi.unstubAllGlobals()
  })

  it('reports partial provider failures without losing namespaces that answered', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string | URL | Request) => {
      const namespace = new URL(String(input), 'http://127.0.0.1:2748').searchParams.get('namespace') ?? ''
      return namespace === 'billing'
        ? jsonResponse(payload([], [{ namespace: 'billing', code: 'FORBIDDEN', message: 'denied' }]))
        : jsonResponse(payload([{ namespace: 'payments', pod: 'api', uid: 'uid-api', cpuMillicores: 250, memoryBytes: 67108864, containers: [] }]))
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const element = createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments', 'billing'] }))
    const view = render(element)
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(2))
    view.rerender(element)
    expect(view.container.textContent).toBe('pending=0 samples=1 values=1 unavailable=true')
    vi.unstubAllGlobals()
  })

  it('fetches each namespace once as the loaded rows grow, never refetching what answered', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string | URL | Request) => {
      const namespace = new URL(String(input), 'http://127.0.0.1:2748').searchParams.get('namespace') ?? ''
      const pods = namespace === 'billing' ? [{ namespace: 'billing', pod: 'worker', uid: 'uid-worker', cpuMillicores: 10, memoryBytes: 1024, containers: [] }] : []
      return jsonResponse(payload(pods))
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const view = render(createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments'] })))
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(1))
    view.rerender(createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments', 'billing'] })))
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(2))
    expect(metricCalls().filter((path) => path.includes('namespace=payments'))).toHaveLength(1)
    expect(metricCalls().filter((path) => path.includes('namespace=billing'))).toHaveLength(1)
    vi.unstubAllGlobals()
  })

  it('deduplicates namespaces repeated across rows into a single collection', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => jsonResponse(payload([]))))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments', 'payments', 'payments'] })))
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(1))
    expect(metricCalls()[0]).toBe('/api/v1/metrics?namespace=payments&limit=500')
    vi.unstubAllGlobals()
  })

  it('drops sample values past the 120s client tolerance while keeping the pod row', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => jsonResponse(payload([
      { namespace: 'payments', pod: 'stale', uid: 'uid-stale', cpuMillicores: 100, memoryBytes: 1024, sampledAt: new Date(Date.now() - 121_000).toISOString(), containers: [] },
      { namespace: 'payments', pod: 'fresh', uid: 'uid-fresh', cpuMillicores: 50, memoryBytes: 512, sampledAt: new Date().toISOString(), containers: [] },
    ]))))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const element = createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: ['payments'] }))
    const view = render(element)
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(1))
    view.rerender(element)
    expect(view.container.textContent).toBe('pending=0 samples=2 values=1 unavailable=false')
    vi.unstubAllGlobals()
  })

  it('falls back to a single scope-wide collection when rows span more namespaces than the request ceiling', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => jsonResponse(payload([]))))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const element = createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: Array.from({ length: 120 }, (_, index) => `ns-${index}`) }))
    const view = render(element)
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(1))
    expect(metricCalls()[0]).toBe('/api/v1/metrics')
    view.rerender(element)
    // Resposta vazia autoritativa não é "collecting": nada fica pendente.
    expect(view.container.textContent).toBe('pending=0 samples=0 values=0 unavailable=false')
    vi.unstubAllGlobals()
  })
})

const budget = { cpuRequestMillicores: 100, cpuLimitMillicores: 200, memoryRequestBytes: 1024, memoryLimitBytes: 2048 }

describe('row metric batches', () => {
  const dispersed = (count: number) => Array.from({ length: count }, (_, index) => `ns-${String(index).padStart(2, '0')}`)

  it('keeps per-namespace collections for small row sets', () => {
    expect(rowMetricBatches([])).toBeNull()
    expect(rowMetricBatches(['payments'])).toBeNull()
    expect(rowMetricBatches(dispersed(8))).toBeNull()
  })

  it('batches dispersed rows into explicit small blocks', () => {
    const fifty = dispersed(50)
    expect(rowMetricBatches(fifty)).toEqual([fifty.slice(0, 25), fifty.slice(25)])
    expect(rowMetricBatches(dispersed(9))).toEqual([dispersed(9)])
  })

  it('covers the 99/100/101 request-ceiling boundaries', () => {
    expect(rowMetricBatches(dispersed(99))?.map((batch) => batch.length)).toEqual([25, 25, 25, 24])
    expect(rowMetricBatches(dispersed(100))?.map((batch) => batch.length)).toEqual([25, 25, 25, 25])
    expect(rowMetricBatches(dispersed(101))).toBeNull()
  })

  it('deduplicates and sorts namespaces before batching', () => {
    const batches = rowMetricBatches(['ns-b', 'ns-a', 'ns-b', 'ns-c', 'ns-d', 'ns-e', 'ns-f', 'ns-g', 'ns-h', 'ns-i'])
    expect(batches).toEqual([['ns-a', 'ns-b', 'ns-c', 'ns-d', 'ns-e', 'ns-f', 'ns-g', 'ns-h', 'ns-i']])
  })

  it('collects dispersed rows with one explicit batch per block instead of one call per namespace', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string | URL | Request) => {
      const url = new URL(String(input), 'http://127.0.0.1:2748')
      const pods = url.searchParams.getAll('namespace').map((namespace) => ({ namespace, pod: `pod-${namespace}`, uid: `uid-${namespace}`, cpuMillicores: 10, memoryBytes: 1024, containers: [] }))
      return jsonResponse(payload(pods))
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const element = createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: dispersed(20) }))
    const view = render(element)
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(1))
    const sizes = metricCalls().map((path) => new URL(path, 'http://127.0.0.1:2748').searchParams.getAll('namespace').length)
    expect(sizes).toEqual([20])
    view.rerender(element)
    // O lote respondeu pelo bloco inteiro: nenhum namespace pendente e as 20
    // amostras presentes no mapa mesclado.
    expect(view.container.textContent).toBe('pending=0 samples=20 values=20 unavailable=false')
    vi.unstubAllGlobals()
  })

  it('marks a failed batch unavailable without pinning its namespaces as collecting', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string | URL | Request) => {
      const url = new URL(String(input), 'http://127.0.0.1:2748')
      const first = url.searchParams.getAll('namespace')[0]
      if (first === 'ns-00') return new Response(JSON.stringify({ code: 'FEATURE_UNAVAILABLE', message: 'Metrics Server is unavailable.' }), { status: 503, headers: { 'Content-Type': 'application/json' } })
      const pods = url.searchParams.getAll('namespace').map((namespace) => ({ namespace, pod: `pod-${namespace}`, uid: `uid-${namespace}`, cpuMillicores: 10, memoryBytes: 1024, containers: [] }))
      return jsonResponse(payload(pods))
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const element = createElement(QueryClientProvider, { client }, createElement(RowProbe, { generation: 'gen_rows', namespaces: dispersed(30) }))
    const view = render(element)
    await vi.waitFor(() => expect(metricCalls()).toHaveLength(2))
    view.rerender(element)
    // O lote que falhou é uma resposta final (defeito 01): os seus namespaces
    // não ficam presos em 'Collecting…'; o lote saudável mantém as amostras.
    expect(view.container.textContent).toBe('pending=0 samples=5 values=5 unavailable=true')
    vi.unstubAllGlobals()
  })
})

describe('resource bars', () => {
  it.each([[79, 'healthy'], [80, 'warning'], [90, 'warning'], [91, 'danger'], [120, 'danger']] as const)('classifies %d%% without losing over-capacity usage', (percent, tone) => {
    expect(resourceUsage(percent * 2, budget, 'cpu')).toMatchObject({ percent, tone, total: 200 })
  })
  it('uses HPA utilization against requests instead of limits', () => {
    expect(resourceUsage(65, budget, 'cpu', { resource: 'cpu', utilization: 60, averageValue: null })).toMatchObject({ total: 100, percent: 65, threshold: 60, tone: 'warning' })
  })
  it('keeps missing budgets and absent samples distinct from zero', () => {
    expect(resourceUsage(0, budget, 'cpu')).toMatchObject({ percent: 0, tone: 'healthy' })
    expect(resourceUsage(undefined, budget, 'cpu')).toMatchObject({ percent: null, tone: 'unknown' })
    expect(resourceUsage(10, undefined, 'cpu')).toMatchObject({ percent: null, tone: 'unknown' })
  })
  it('matches container HPA to that container usage and budget', () => {
    const target = { resource: 'cpu', container: 'api', utilization: 60, averageValue: null }
    const hpa = { resourceTargets: [target] } as HorizontalPodAutoscaler
    const pod = { resources: budget, containerResources: { api: { ...budget, cpuRequestMillicores: 50 } } }
    const sample = { cpuMillicores: 1000, containers: [{ name: 'api', cpuMillicores: 35, memoryBytes: 100 }] } as PodMetric
    const usage = podResourceUsage(pod, sample, 'cpu', hpa)
    expect(resourceUsage(usage.current, usage.budget, usage.resource, usage.target)).toMatchObject({ percent: 70, total: 50, tone: 'warning' })
  })
  it('resolves Deployment HPA through the real ReplicaSet owner', () => {
    const hpa = { namespace: 'ns', targetKind: 'Deployment', targetName: 'api' } as HorizontalPodAutoscaler
    const pod = { namespace: 'ns', owner: { kind: 'ReplicaSet', name: 'unrelated-hash' } } as Pod
    const replica = { namespace: 'ns', name: 'unrelated-hash', owner: { kind: 'Deployment', name: 'api' } } as Workload
    expect(podHPA(pod, { hpas: [hpa], replicas: [replica] })).toBe(hpa)
    expect(podHPA(pod, { hpas: [{ ...hpa, namespace: 'other' }], replicas: [replica] })).toBeUndefined()
  })
})
