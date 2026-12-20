import { APIError } from '../../api/client'
import { isGatewayCollection } from '../../navigation/gateway'
import { isHelmCollection } from '../../navigation/helm'
import { parseDynamicCollection } from '../../navigation/dynamic'

export const autoRefreshInterval = 5_000

const inventories = new Set(['pods', 'workloads', 'events', 'nodes', 'services', 'endpoints', 'ingresses', 'ingress-classes', 'endpoint-slices', 'network-policies', 'configmaps', 'secrets', 'leases', 'persistent-volumes', 'persistent-volume-claims', 'volume-attachments', 'storage-classes', 'csi-nodes', 'csi-drivers', 'service-accounts', 'resource-quotas', 'limit-ranges', 'hpas', 'pdbs', 'roles', 'role-bindings', 'cluster-roles', 'cluster-role-bindings', 'customresourcedefinitions', 'priority-classes', 'runtime-classes', 'mutating-webhook-configurations', 'validating-webhook-configurations'])

/** A failed authorization review is retryable; only explicit denial or stale identity stops polling. */
export function resourceRefreshInterval(error: unknown): number | false {
  if (error instanceof APIError && (error.status === 403 || error.code === 'GENERATION_CHANGED')) return false
  // Under 429 pressure the next attempt waits out the Retry-After budget the
  // server answered with (or a deterministic multiple of the calm cadence).
  const throttled = throttledWindow(error)
  if (throttled > 0) return throttled
  // AUTHORIZATION_UNAVAILABLE is an unknown decision, not a grant. The next
  // bounded read must pass backend authorization before rows can reappear.
  return autoRefreshInterval
}

/** Recovery cadence for a 429 without a Retry-After answer: three calm cycles. */
export const throttledRetryInterval = 15_000

/**
 * Milliseconds a throttled query must stay suspended, or 0 when the failure
 * is not 429-class. The window counts from the error's own timestamp, so
 * background work can skip whole cycles while the cluster is under pressure.
 */
export function throttledWindow(error: unknown): number {
  if (!(error instanceof APIError)) return 0
  const throttled = error.status === 429 || error.code === 'RATE_LIMITED' || error.code === 'UPSTREAM_THROTTLED'
  if (!throttled) return 0
  return error.retryAfterMs ?? throttledRetryInterval
}

/** Refresh only bounded inventories. Detail, log and Secret data reads are explicit. */
export function inventoryRefreshInterval(query: { queryKey: readonly unknown[]; state: { error: unknown; data: unknown } }): number | false {
  if (!inventories.has(String(query.queryKey[1])) && !isGatewayCollection(String(query.queryKey[1])) && !isHelmCollection(String(query.queryKey[1])) && !parseDynamicCollection(String(query.queryKey[1]))) return false
  const data = query.state.data
  return data === undefined || data && typeof data === 'object' && ('page' in data || 'pages' in data) ? resourceRefreshInterval(query.state.error) : false
}
