import type { EndpointSliceResource, Endpoints, IngressResource, ServiceResource } from '../api/types'

/** Text shown when a field has no value. */
export const emptyValue = '—'

/**
 * Age is the time since the object was created (metadata.creationTimestamp),
 * not how long it has been available or ready. It is derived when rendering,
 * so a cached list never shows a frozen age. `fallbackSeconds` serves a backend
 * that predates `createdAt`.
 */
export function ageSeconds(createdAt: string | undefined, fallbackSeconds?: number, now = Date.now()): number {
  if (createdAt) {
    const created = Date.parse(createdAt)
    if (Number.isFinite(created)) return Math.max(0, Math.floor((now - created) / 1000))
  }
  return Math.max(0, fallbackSeconds ?? 0)
}

/** spec.ingressClassName, with the legacy kubernetes.io/ingress.class annotation as fallback. */
export function ingressClass(item: Pick<IngressResource, 'className' | 'classLegacy'>): { label: string; legacy: boolean } {
  return item.className ? { label: item.className, legacy: Boolean(item.classLegacy) } : { label: emptyValue, legacy: false }
}

/** spec.rules[].host. An Ingress with only a default backend answers every host. */
export function ingressHosts(item: Pick<IngressResource, 'hosts'>): string[] {
  return item.hosts?.length ? item.hosts : ['*']
}

/** status.loadBalancer.ingress: IPs and hostnames. */
export function ingressAddresses(item: Pick<IngressResource, 'addresses'>): string[] {
  return item.addresses ?? []
}

/**
 * The IP column: spec.clusterIP / spec.clusterIPs (every family of a dual-stack
 * Service), "None" for a headless Service, the target of an ExternalName Service,
 * and any external IPs or load-balancer addresses as a second group.
 */
export function serviceIPs(item: ServiceResource): { cluster: string[]; external: string[] } {
  const external = [...(item.externalIPs ?? []), ...(item.loadBalancerAddresses ?? [])]
  if (item.headless) return { cluster: ['None'], external }
  const cluster = (item.clusterIPs ?? []).filter(value => value && value !== 'None')
  if (cluster.length === 0 && item.externalName) return { cluster: [item.externalName], external }
  return { cluster, external }
}

/** kubectl style: `80/TCP`, and `80:30080/TCP` when a node port is allocated. */
export function servicePorts(item: Pick<ServiceResource, 'ports'>): string[] {
  return (item.ports ?? []).map(port => `${port.port}${port.nodePort ? `:${port.nodePort}` : ''}/${port.protocol}`)
}

/** address:port with availability, one entry per address and port. */
export function endpointEntries(item: Pick<Endpoints, 'endpoints'>): Array<{ text: string; ready: boolean }> {
  return (item.endpoints ?? []).map(entry => ({
    text: `${entry.address.includes(':') && entry.port ? `[${entry.address}]` : entry.address}${entry.port ? `:${entry.port}` : ''}`,
    ready: entry.ready,
  }))
}

/** The Endpoints cell text, marking addresses that are not ready. */
export function endpointLabels(item: Pick<Endpoints, 'endpoints'>): string[] {
  return endpointEntries(item).map(entry => entry.ready ? entry.text : `${entry.text} (not ready)`)
}

/** EndpointSlice addresses, flattened, with the not-ready ones marked. */
export function sliceEndpointLabels(item: Pick<EndpointSliceResource, 'endpoints' | 'ports'>): string[] {
  const port = item.ports.find(candidate => candidate.port)?.port
  const labels: string[] = []
  for (const endpoint of item.endpoints) {
    for (const address of endpoint.addresses) {
      const text = port ? `${address.includes(':') ? `[${address}]` : address}:${port}` : address
      labels.push(endpoint.conditions.ready === false ? `${text} (not ready)` : text)
    }
  }
  return labels
}
