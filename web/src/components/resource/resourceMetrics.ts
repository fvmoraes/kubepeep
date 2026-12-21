import { useAutoRefreshQueryOptions } from './AutoRefreshProvider'
import { useEffect, useMemo, useState } from 'react'
import { useQueries, useQuery } from '@tanstack/react-query'
import { getDashboardMetrics, getHPAs, getWorkloads } from '../../api/client'
import { recordTraffic } from '../../observability/uxMetrics'
import type { CollectionResult, ContainerMetric, DashboardMetrics, HorizontalPodAutoscaler, HPAResourceTarget, Pod, PodMetric, ResourceBudget, Workload } from '../../api/types'

const retentionMs = 120_000
// O backend aceita até 100 valores de `namespace` num bloco de dashboard.
// Além disso, uma única coleta do escopo inteiro custa menos do que uma
// consulta por namespace.
export const maximumRowMetricNamespaces = 100

// Coleta dispersa em lotes explícitos: cada lote cobre até 25 namespaces em
// uma única HTTP, preservando o teto de 100 valores por bloco do backend.
// Cenário 50 namespaces: 2 requisições em vez de 50 (item 08).
export const rowMetricBatchSize = 25
// Até esse número de namespaces a coleta segue por namespace: paginar dentro
// de poucos namespaces não pode revalidar lotes já respondidos (o cache
// incremental por namespace vale mais do que a economia de HTTP nesse porte).
export const rowMetricBatchThreshold = 8

// Divide namespaces distintos e ordenados em lotes explícitos para a coleta
// de métricas das linhas. `null` significa "não agrupar": conjunto vazio,
// conjunto pequeno (consulta por namespace) ou acima do teto do backend
// (consulta única do escopo).
export function rowMetricBatches(namespaces: string[]): string[][] | null {
  const needed = [...new Set(namespaces)].sort()
  if (needed.length <= rowMetricBatchThreshold || needed.length > maximumRowMetricNamespaces) return null
  const batches: string[][] = []
  for (let index = 0; index < needed.length; index += rowMetricBatchSize) {
    batches.push(needed.slice(index, index + rowMetricBatchSize))
  }
  return batches
}

export function useResourceMetrics(generation?: string, namespace?: string) {
  const autoRefresh = useAutoRefreshQueryOptions()
  const query = useQuery({
    queryKey: ['dashboard', 'metrics', generation, namespace],
    queryFn: ({ signal }) => { recordTraffic('measurement'); return getDashboardMetrics(signal, generation, namespace) },
    enabled: Boolean(generation),
    staleTime: 10_000,
    retry: false,
    ...autoRefresh,
    refetchInterval: autoRefresh.refetchInterval === false ? false : 15_000,
  })
  const [clock, setClock] = useState(() => {
    const now = Date.now()
    return { generation, now, initialDeadline: now + retentionMs }
  })
  useEffect(() => {
    if (clock.generation === generation) return
    const timer = window.setTimeout(() => {
      const now = Date.now()
      setClock({ generation, now, initialDeadline: now + retentionMs })
    }, 0)
    return () => window.clearTimeout(timer)
  }, [clock.generation, generation])
  const observed = query.data?.block.value
  const now = Math.max(clock.now, query.dataUpdatedAt)
  const view = useMemo(() => expireMetrics(observed, now, clock.initialDeadline), [observed, now, clock.initialDeadline])
  useEffect(() => {
    if (!Number.isFinite(view.nextExpiry)) return
    const timer = window.setTimeout(() => setClock((current) => ({ ...current, now: Date.now() })), Math.max(0, view.nextExpiry - Date.now()))
    return () => window.clearTimeout(timer)
  }, [view.nextExpiry, clock.now])
  const data = query.data && view.value ? { ...query.data, block: { ...query.data.block, value: view.value } } : undefined
  // A failed collection is final (defect 01): never report 'Collecting…' while
  // the provider already answered with an error.
  return { ...query, data, waitingForFirstSample: view.waiting && !query.isError }
}

export interface RowMetrics {
  /** Amostras válidas por `namespace/pod`, já expiradas no cliente. */
  metricsByPod: Map<string, PodMetric>
  /** Namespaces cuja primeira coleta ainda não devolveu nada. */
  pendingNamespaces: Set<string>
  /** Alguma coleta falhou ou devolveu erros parciais. */
  unavailable: boolean
}

// Coleta de métricas para as linhas carregadas de uma tabela: uma consulta por
// namespace presente nas linhas (até maximumRowMetricNamespaces) ou uma única
// coleta do escopo quando as linhas são mais dispersas do que isso. Cada
// namespace refresca de forma independente — paginar não refaz o trabalho já
// feito e amostras permanecem exibidas durante o refetch em background.
export function useRowMetrics(generation: string | undefined, namespaces: string[]): RowMetrics {
  const autoRefresh = useAutoRefreshQueryOptions()
  const needed = useMemo(() => [...new Set(namespaces)].sort(), [namespaces])
  const batches = useMemo(() => rowMetricBatches(needed), [needed])
  const scopeQuery = !batches && needed.length > maximumRowMetricNamespaces
  const perNamespace = !batches && !scopeQuery
  const targets = useMemo(() => (batches ? batches : scopeQuery ? [''] : needed), [batches, scopeQuery, needed])
  const queries = useQueries({
    queries: targets.map((target) => {
      const requested = batches ? (target as string[]) : perNamespace ? (target as string) : undefined
      return {
        queryKey: ['dashboard', 'metrics', generation, requested],
        queryFn: ({ signal }: { signal: AbortSignal }) => { recordTraffic('measurement'); return getDashboardMetrics(signal, generation, requested) },
        enabled: Boolean(generation),
        staleTime: 10_000,
        retry: false,
        ...autoRefresh,
        refetchInterval: autoRefresh.refetchInterval === false ? false : 15_000,
      }
    }),
  })
  const [clock, setClock] = useState(() => {
    const now = Date.now()
    return { generation, now, initialDeadline: now + retentionMs }
  })
  useEffect(() => {
    if (clock.generation === generation) return
    const timer = window.setTimeout(() => {
      const now = Date.now()
      setClock({ generation, now, initialDeadline: now + retentionMs })
    }, 0)
    return () => window.clearTimeout(timer)
  }, [clock.generation, generation])
  const latestUpdate = queries.reduce((latest, query) => Math.max(latest, query.dataUpdatedAt), 0)
  const now = Math.max(clock.now, latestUpdate)
  const merged = useMemo(() => {
    const metricsByPod = new Map<string, PodMetric>()
    const pendingNamespaces = new Set<string>()
    const next = { value: now < clock.initialDeadline ? clock.initialDeadline : Infinity }
    let unavailable = false
    queries.forEach((query, index) => {
      const response = query.data
      if (!response) {
        // A failed collection is a final answer, not a pending one (defect 01):
        // waiting forever would pin every affected row on 'Collecting…'. The
        // table keeps the samples it already has and flags unavailability.
        if (!query.isError) {
          if (batches) for (const namespace of batches[index]) pendingNamespaces.add(namespace)
          else if (perNamespace) pendingNamespaces.add(targets[index] as string)
          else needed.forEach((namespace) => pendingNamespaces.add(namespace))
        }
        unavailable = unavailable || query.isError
        return
      }
      const { complete, truncated, errors, coverage } = response.block
      unavailable ||= query.isError || !complete || truncated || errors.length > 0 ||
        Boolean(coverage && (coverage.completedNamespaces < coverage.requestedNamespaces ||
          coverage.deniedNamespaces?.length || coverage.failed?.length))
      for (const pod of expirePods(response.block.value.pods, now, next)) {
        metricsByPod.set(`${pod.namespace}/${pod.pod}`, pod)
      }
    })
    return { metricsByPod, pendingNamespaces, unavailable, nextExpiry: next.value }
    // `queries` e `targets` mudam de identidade a cada render; o memo é
    // recomputado por render, o que é barato perto da reconciliação da tabela.
  }, [queries, targets, batches, perNamespace, needed, now, clock.initialDeadline])
  useEffect(() => {
    if (!Number.isFinite(merged.nextExpiry)) return
    const timer = window.setTimeout(() => setClock((current) => ({ ...current, now: Date.now() })), Math.max(0, merged.nextExpiry - Date.now()))
    return () => window.clearTimeout(timer)
  }, [merged.nextExpiry, clock.now])
  return { metricsByPod: merged.metricsByPod, pendingNamespaces: merged.pendingNamespaces, unavailable: merged.unavailable }
}

function expireMetrics(value: DashboardMetrics | undefined, now: number, initialDeadline: number) {
  const next = { value: initialDeadline > now ? initialDeadline : Infinity }
  const pods = expirePods(value?.pods, now, next)
  const byPod = new Map(pods.map((pod) => [`${pod.namespace}/${pod.pod}`, pod]))
  const rank = (entries: DashboardMetrics['topCPU'], field: 'cpuMillicores' | 'memoryBytes') => entries.flatMap((entry) => {
    const pod = byPod.get(`${entry.namespace}/${entry.pod}`)
    if (!pod) return [entry]
    return pod[field] === undefined ? [] : [{ ...entry, cpuMillicores: pod.cpuMillicores, memoryBytes: pod.memoryBytes }]
  })
  return {
    value: value && pods && { ...value, pods, topCPU: rank(value.topCPU, 'cpuMillicores'), topMemory: rank(value.topMemory, 'memoryBytes') },
    waiting: now < initialDeadline && !pods.some((pod) => pod.sampledAt || pod.cpuMillicores !== undefined || pod.memoryBytes !== undefined),
    nextExpiry: next.value,
  }
}
// Remove pontos cujo timestamp + 120s já passou. Ausência de timestamp é
// tratada como válida: fixtures e provedores sem proveniência não são punidos.
function expirePods(pods: PodMetric[] | undefined, now: number, next: { value: number }): PodMetric[] {
  const expire = <T extends Pick<ContainerMetric, 'cpuMillicores' | 'memoryBytes' | 'cpuSampledAt' | 'memorySampledAt'>>(point: T, common?: string): T => {
    const valid = (timestamp?: string) => {
      if (!timestamp) return true
      const deadline = Date.parse(timestamp) + retentionMs
      if (!(deadline > now)) return false
      next.value = Math.min(next.value, deadline)
      return true
    }
    return {
      ...point,
      cpuMillicores: point.cpuMillicores !== undefined && valid(point.cpuSampledAt ?? common) ? point.cpuMillicores : undefined,
      memoryBytes: point.memoryBytes !== undefined && valid(point.memorySampledAt ?? common) ? point.memoryBytes : undefined,
    }
  }
  return pods?.map((pod) => ({ ...expire(pod, pod.sampledAt), containers: pod.containers.map((container) => expire(container, pod.sampledAt)) })) ?? []
}

export function matchesPodMetric(sample: PodMetric | undefined, uid?: string) {
  return sample && sample.uid === uid ? sample : undefined
}

async function boundedCatalog<T>(fetchPage: (cursor?: string) => Promise<CollectionResult<T>>) {
  const items: T[] = []
  let cursor: string | undefined
  for (let page = 0; page < 10; page++) {
    const response = await fetchPage(cursor)
    items.push(...response.items)
    cursor = response.page.next ?? undefined
    if (!cursor) return items
  }
  return items
}

export function useResourceHPAs(generation?: string, namespace?: string) {
  const hpas = useQuery({ queryKey: ['resource-hpas', generation, namespace ?? ''], queryFn: ({ signal }) => boundedCatalog((cursor) => getHPAs({ limit: 100, namespaces: namespace ? [namespace] : undefined, continueToken: cursor }, signal, generation)), enabled: Boolean(generation), staleTime: 30_000, retry: false })
  const replicas = useQuery({ queryKey: ['resource-hpa-owners', generation, namespace ?? ''], queryFn: ({ signal }) => boundedCatalog((cursor) => getWorkloads({ limit: 100, kinds: ['replicasets'], namespaces: namespace ? [namespace] : undefined, continueToken: cursor }, signal, generation)), enabled: Boolean(generation && hpas.data?.some((hpa) => hpa.targetKind === 'Deployment')), staleTime: 30_000, retry: false })
  return useMemo(() => ({ hpas: hpas.data ?? [], replicas: replicas.data ?? [] }), [hpas.data, replicas.data])
}

export function podHPA(pod: Pod, catalog: { hpas: HorizontalPodAutoscaler[]; replicas: Workload[] }) {
  let owner = pod.owner
  if (owner?.kind === 'ReplicaSet') owner = catalog.replicas.find((item) => item.namespace === pod.namespace && item.name === owner?.name)?.owner ?? owner
  return catalog.hpas.find((hpa) => hpa.namespace === pod.namespace && hpa.targetKind === owner?.kind && hpa.targetName === owner?.name)
}

export function resourceUsage(current: number | undefined, budget: ResourceBudget | undefined, resource: 'cpu' | 'memory', target?: HPAResourceTarget) {
  const request = resource === 'cpu' ? budget?.cpuRequestMillicores : budget?.memoryRequestBytes
  const limit = resource === 'cpu' ? budget?.cpuLimitMillicores : budget?.memoryLimitBytes
  const total = target?.utilization ? request : target?.averageValue ?? limit ?? request
  const basis = target?.utilization ? 'request · HPA' : target?.averageValue ? 'HPA target' : limit ? 'limit' : 'request'
  const percent = current !== undefined && Number.isFinite(current) && current >= 0 && total && total > 0 ? current / total * 100 : null
  const threshold = target?.utilization ?? (target?.averageValue ? 100 : 80)
  const tone = percent === null ? 'unknown' : percent > 90 ? 'danger' : percent >= Math.min(threshold, 90) ? 'warning' : 'healthy'
  return { total, percent, threshold, tone, basis }
}

export function podResourceUsage(pod: Pick<Pod, 'resources' | 'containerResources'>, sample: PodMetric | undefined, resource: 'cpu' | 'memory', hpa?: HorizontalPodAutoscaler) {
  const targets = hpa?.resourceTargets?.filter((target) => target.resource === resource) ?? []
  const target = targets.find((item) => !item.container) ?? targets[0]
  const metric = target?.container ? sample?.containers.find((container) => container.name === target.container) : sample
  return { resource, target, current: resource === 'cpu' ? metric?.cpuMillicores : metric?.memoryBytes, budget: target?.container ? pod.containerResources?.[target.container] : pod.resources }
}
