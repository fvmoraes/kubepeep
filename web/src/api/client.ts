import type {
APIErrorPayload,
AIAnalysisConsent,
AIAnalysisResult,
AICredentialResult,
AIPreviewReport,
AISettingsStatus,
CapabilityMatrix,
ClusterProfile,
CollectionResult,
ConfigMapDetail,
ConfigMapResource,
Endpoints,
DashboardBlock,
DashboardEvent,
DashboardLogMatch,
DashboardMetrics,
DashboardNamespaceHealth,
DashboardProblem,
DashboardResponse,
DashboardRestart,
DashboardSummary,
Diagnostics,
DiagnosticRun,
Investigation,
LocalInvestigationResult,
LocalResourceIndex,
Envelope,
EndpointSliceDetail,
EndpointSliceResource,
EventResource,
ExecTicket,
IngressDetail,
IngressResource,
HorizontalPodAutoscaler,
KubernetesContext,
Binding,
CustomResourceDefinition,
CSIDriver,
CSIDriverDetail,
CSINode,
CSINodeDetail,
IngressClass,
Lease,
LeaseDetail,
NetworkPolicy,
NamespaceObjectDetail,
LimitRange,
NodeDetail,
NodeSummary,
PodDisruptionBudget,
PersistentVolume,
PersistentVolumeClaim,
PersistentVolumeClaimDetail,
ResourceQuota,
ServiceAccount,
PersistentVolumeDetail,
StorageClass,
StorageClassDetail,
VolumeAttachment,
VolumeAttachmentDetail,
WebhookConfiguration,
YAMLDiff,
LogScanRequest,
LogQuery,
LogRead,
Namespace,
NamespaceScope,
NamespaceScopeDeleteRequest,
NamespaceScopeInput,
NamespaceScopeUpdateRequest,
NamespaceScopeValidation,
NamespaceScopeWriteRequest,
PageQuery,
Pod,
PodDeleteActionRequest,
PodDetail,
PortForward,
PortForwardCreateRequest,
Preferences,
PermissionQuery,
SelectContextRequest,
SelectionData,
SelectNamespaceScopeRequest,
SecretMetadata,
ServiceDetail,
ServiceResource,
SessionData,
StatusData,
ResourceListQuery,
RestartActionRequest,
Role,
RoleDetail,
RuntimeClass,
ScaleActionRequest,
ExecInit,
WorkloadDeleteActionRequest,
CronJobSuspendActionRequest,
CronJobTriggerActionRequest,
Workload,
WorkloadDetail,
PriorityClass,
GatewayResource,
HelmRelease,
HelmDocument,
HelmMutation,
} from './types'
import type { GatewayCollection } from '../navigation/gateway'
import type { HelmDriver } from '../navigation/helm'
import { cancelListRequest, associateListRequestRows, beginListRequest, completeListRequest } from '../observability/uxMetrics'
import { desktopRequest } from './desktop'

export type * from './types'

export class APIError extends Error {
  readonly status: number
  readonly code: string
  readonly requestId?: string
  readonly details?: unknown
  /** Retry-After honored by the refresh budget; absent when the answer carried none. */
  readonly retryAfterMs?: number

  constructor(status: number, payload: APIErrorPayload, requestId?: string, retryAfterMs?: number) {
    super(payload.message ?? 'The local API returned an unexpected response.')
    this.name = 'APIError'
    this.status = status
    this.code = payload.code ?? 'UNKNOWN'
    this.requestId = requestId ?? payload.requestId
    this.details = payload.details
    this.retryAfterMs = retryAfterMs
  }
}

/** Retry-After is seconds per HTTP semantics; anything else is ignored. */
function retryAfterMsFrom(response: ResponseLike): number | undefined {
  const header = response.headers.get('Retry-After')?.trim()
  if (!header) return undefined
  const delay = /^\d+$/.test(header) ? Number(header) * 1_000
    : header.endsWith(' GMT') ? Date.parse(header) - Date.now() : NaN
  return Number.isFinite(delay) && delay > 0 ? Math.min(delay, 2_147_483_647) : undefined
}

// requestIdFrom extracts the backend correlation id (O-04) so support and
// logs can be joined on the same identifier shown in the JSONL log file.
function requestIdFrom(response: ResponseLike): string | undefined {
  return response.headers.get('X-Request-ID') ?? undefined
}

async function decodeJSON(response: ResponseLike): Promise<unknown> {
  const contentType = response.headers.get('content-type') ?? ''
  if (!contentType.toLowerCase().startsWith('application/json')) {
    throw new APIError(response.status, { code: 'INVALID_RESPONSE' }, requestIdFrom(response))
  }
  return response.json()
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  return (await requestEnvelope<T>(path, init)).data
}

async function requestEnvelope<T>(path: string, init: RequestInit = {}): Promise<Envelope<T>> {
  const response = await transport(path, init)
  if (response.status === 204) {
    return { data: undefined as T }
  }
  const body = (await decodeJSON(response)) as Envelope<T> & APIErrorPayload
  if (!response.ok) {
    throw new APIError(response.status, body, requestIdFrom(response), retryAfterMsFrom(response))
  }
  if (body && typeof body === 'object' && 'data' in body) {
    return body
  }
  // Keep the local client compatible with an already-unwrapped block while
  // the public contract continues to use the standard data/meta envelope.
  return { data: body as T }
}

interface ResponseLike {
  status: number
  ok: boolean
  headers: { get(name: string): string | null }
  json(): Promise<unknown>
  text(): Promise<string>
}

async function transport(path: string, init: RequestInit): Promise<ResponseLike> {
  const method = init.method ?? 'GET'
  if (method !== 'GET' && method !== 'POST' && method !== 'PUT' && method !== 'DELETE') {
    return fetch(path, {
      ...init,
      headers: { Accept: 'application/json', ...init.headers },
      cache: 'no-store',
      credentials: 'same-origin',
    })
  }
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (init.headers) {
    for (const [name, value] of Object.entries(init.headers as Record<string, string>)) {
      headers[name] = value
    }
  }
  const desktop = await desktopRequest(method, path, headers, init.body ? String(init.body) : undefined, init.signal)
  if (desktop) return desktop
  return fetch(path, {
    ...init,
    headers: { Accept: 'application/json', ...init.headers },
    cache: 'no-store',
    credentials: 'same-origin',
  })
}

async function dashboardRequest<T>(path: string, init: RequestInit = {}, expectedGeneration?: string): Promise<DashboardResponse<T>> {
	const response = await requestEnvelope<DashboardBlock<T>>(path, init)
  const candidate = response.data
	if (!candidate || typeof candidate !== 'object' || !('value' in candidate)) {
		throw new APIError(502, { code: 'INVALID_RESPONSE', message: 'The dashboard returned an invalid response.' })
	}
	if (expectedGeneration && response.meta?.generation !== expectedGeneration) {
		throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The dashboard response belongs to another selection generation.' })
	}
  return {
    block: {
      ...candidate,
      complete: candidate.complete === true,
      truncated: candidate.truncated === true,
      coverage: candidate.coverage ?? null,
      errors: Array.isArray(candidate.errors) ? candidate.errors : [],
    },
    meta: response.meta,
  }
}

function queryString(entries: Array<[string, string | number | boolean | undefined]>): string {
  const query = new URLSearchParams()
  for (const [key, value] of entries) {
    if (value !== undefined) {
      query.append(key, String(value))
    }
  }
  const encoded = query.toString()
  return encoded === '' ? '' : `?${encoded}`
}

function mutation<T>(path: string, method: 'POST' | 'PUT' | 'DELETE', body: unknown, csrfToken: string, signal?: AbortSignal, allowSessionHeal = true): Promise<T> {
  // A generation change rotates the local session nonce, so a cached token
  // can be rejected after switching contexts. Heal once with a fresh session
  // instead of stranding the operator on CSRF_REJECTED.
  return request<T>(path, {
    method,
    headers: {
      'Content-Type': 'application/json',
      'X-KubePeep-CSRF': csrfToken,
    },
    body: JSON.stringify(body),
    signal,
  }).catch(async (error) => {
    if (
      allowSessionHeal &&
      error instanceof APIError &&
      error.status === 403 &&
      error.code === 'CSRF_REJECTED' &&
      signal?.aborted !== true
    ) {
      const fresh = await getSession(signal)
      return mutation<T>(path, method, body, fresh.csrfToken, signal, false)
    }
    throw error
  })
}

function resourceQuery(options: ResourceListQuery = {}): string {
  const entries: Array<[string, string | number | boolean | undefined]> = [
    ['limit', options.limit],
    ['continue', options.continueToken],
    ['search', options.search],
    ['sort', options.sort],
    ['order', options.order],
    ['workload', options.workload],
    ['node', options.node],
    ['restarts', options.restarts],
    ['problematic', options.problematic],
    ['latestJobRuns', options.latestJobRuns],
    ['objectKind', options.objectKind],
    ['objectUid', options.objectUid],
    ['reason', options.reason],
    ['addressType', options.addressType],
    ['labelSelector', options.labelSelector],
    ['fieldSelector', options.fieldSelector],
  ]
  for (const namespace of options.namespaces ?? []) entries.push(['namespace', namespace])
  for (const kind of options.kinds ?? []) entries.push(['kind', kind])
  for (const status of options.statuses ?? []) entries.push(['status', status])
  return queryString(entries)
}

async function collectionRequest<T>(path: string, options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<T>> {
  const uxRequestId = options.skipUXTiming ? null : beginListRequest({ interactionId: options.uxInteractionId })
  try {
    let response: Envelope<T[]>
    let snapshotRenewed = false
    try {
        const priority = options.priority ?? (options.prefetch ? 'likely-next' : undefined)
        response = await requestEnvelope<T[]>(`${path}${resourceQuery(options)}`, { method: 'GET', signal, headers: priority ? { 'X-KubePeep-List-Priority': priority } : undefined })
    } catch (error) {
      if (!options.continueToken || !(error instanceof APIError) || (error.status !== 410 && error.code !== 'CURSOR_EXPIRED') || signal?.aborted) throw error
      // Kubernetes expired the paginated LIST checkpoint. Restart at the
      // first page with the same filters instead of surfacing a fatal error.
      response = await requestEnvelope<T[]>(`${path}${resourceQuery({ ...options, continueToken: undefined })}`, { method: 'GET', signal })
      snapshotRenewed = true
    }
    if (!Array.isArray(response.data)) {
      throw new APIError(502, { code: 'INVALID_RESPONSE', message: 'The resource collection returned an invalid response.' })
    }
    if (expectedGeneration && response.meta?.generation !== expectedGeneration) {
      throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The resource response belongs to another selection generation.' })
    }
    if (uxRequestId) {
      associateListRequestRows(uxRequestId, response.data)
      completeListRequest(uxRequestId, response.data.length > 0)
    }
    return {
      items: response.data,
      page: response.meta?.page ?? {
        limit: options.limit ?? response.data.length,
        next: '',
        complete: false,
        truncated: true,
        filterScope: 'page',
      },
      coverage: response.meta?.coverage ?? null,
      generation: response.meta?.generation,
      collectedAt: response.meta?.collectedAt,
      snapshotRenewed,
    }
  } catch (error) {
    if (uxRequestId) cancelListRequest(uxRequestId)
    throw error
  }
}

async function resourceRequest<T>(path: string, signal?: AbortSignal, expectedGeneration?: string): Promise<T> {
  const response = await requestEnvelope<T>(path, { method: 'GET', signal })
  if (expectedGeneration && response.meta?.generation !== expectedGeneration) {
    throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The resource response belongs to another selection generation.' })
  }
  return response.data
}

function resourcePath(value: string): string {
  return encodeURIComponent(value)
}

export function createIdempotencyKey(): string {
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  return `kp-${Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('')}`
}

export async function getStatus(signal?: AbortSignal): Promise<StatusData> {
  return request<StatusData>('/api/v1/status', { method: 'GET', signal })
}

export function getSession(signal?: AbortSignal): Promise<SessionData> {
  return request<SessionData>('/api/v1/session', { method: 'GET', signal })
}

export function getClusterProfiles(signal?: AbortSignal): Promise<ClusterProfile[]> {
  return request<ClusterProfile[]>('/api/v1/cluster/profiles', { method: 'GET', signal })
}

export function importKubeconfig(body: { path?: string; content?: string }, csrfToken: string): Promise<ClusterProfile> {
  return mutation<ClusterProfile>('/api/v1/cluster/profiles/import', 'POST', body, csrfToken)
}

export function removeKubeconfig(id: number, expectedGeneration: string, csrfToken: string, position?: number): Promise<void> {
  return mutation<void>(`/api/v1/cluster/profiles/${id}`, 'DELETE', { confirmed: true, expectedGeneration, position }, csrfToken)
}

export function getActiveClusterProfile(signal?: AbortSignal): Promise<ClusterProfile> {
  return request<ClusterProfile>('/api/v1/cluster/profile', { method: 'GET', signal })
}

export function getContexts(clusterProfileId: number, signal?: AbortSignal): Promise<KubernetesContext[]> {
  const query = queryString([['clusterProfileId', clusterProfileId]])
  return request<KubernetesContext[]>(`/api/v1/contexts${query}`, { method: 'GET', signal })
}

export function selectContext(body: SelectContextRequest, csrfToken: string, signal?: AbortSignal): Promise<SelectionData> {
  return mutation<SelectionData>('/api/v1/contexts/select', 'POST', body, csrfToken, signal)
}

export function getNamespaces(page: PageQuery = {}, signal?: AbortSignal): Promise<Namespace[]> {
  const query = queryString([
    ['limit', page.limit],
    ['continue', page.continueToken],
    ['search', page.search],
  ])
  return request<Namespace[]>(`/api/v1/namespaces${query}`, { method: 'GET', signal })
}

export async function getNamespaceOptions(signal?: AbortSignal, expectedGeneration?: string): Promise<Namespace[]> {
  const namespaces = new Map<string, Namespace>()
  const seenCursors = new Set<string>()
  let continueToken = ''
  do {
    const query = queryString([['limit', 500], ['continue', continueToken || undefined]])
    const result = await requestEnvelope<Namespace[]>(`/api/v1/namespaces${query}`, { method: 'GET', signal })
    if (expectedGeneration && result.meta?.generation && result.meta.generation !== expectedGeneration) {
      throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The namespace selection changed. Try again.' })
    }
    for (const namespace of result.data) namespaces.set(namespace.name, namespace)
    continueToken = result.meta?.page?.next ?? ''
    if (continueToken && seenCursors.has(continueToken)) {
      throw new APIError(503, { code: 'CLUSTER_UNAVAILABLE', message: 'The namespace list is incomplete. Try again or enter names manually.' })
    }
    seenCursors.add(continueToken)
  } while (continueToken)
  return [...namespaces.values()]
}

export function getNamespaceScopes(page: PageQuery = {}, signal?: AbortSignal): Promise<NamespaceScope[]> {
  const query = queryString([
    ['limit', page.limit],
    ['continue', page.continueToken],
    ['search', page.search],
  ])
  return request<NamespaceScope[]>(`/api/v1/namespace-scopes${query}`, { method: 'GET', signal })
}

export async function getDefaultNamespaceScope(signal?: AbortSignal): Promise<{ scope: NamespaceScope | null; hasScopes: boolean }> {
  let continueToken = ''
  let hasScopes = false
  do {
    const query = queryString([['limit', 100], ['continue', continueToken || undefined]])
    const result = await requestEnvelope<NamespaceScope[]>(`/api/v1/namespace-scopes${query}`, { method: 'GET', signal })
    hasScopes ||= result.data.length > 0
    const scope = result.data.find((item) => item.isDefault)
    if (scope) return { scope, hasScopes }
    continueToken = result.meta?.page?.next ?? ''
  } while (continueToken)
  return { scope: null, hasScopes }
}

export async function getNamespaceScopeOptions(signal?: AbortSignal): Promise<NamespaceScope[]> {
  const scopes: NamespaceScope[] = []
  let continueToken = ''
  do {
    const query = queryString([['limit', 100], ['continue', continueToken || undefined]])
    const result = await requestEnvelope<NamespaceScope[]>(`/api/v1/namespace-scopes${query}`, { method: 'GET', signal })
    scopes.push(...result.data)
    continueToken = result.meta?.page?.next ?? ''
  } while (continueToken)
  return scopes
}

export function getNamespaceScope(id: number, signal?: AbortSignal): Promise<NamespaceScope> {
  return request<NamespaceScope>(`/api/v1/namespace-scopes/${id}`, { method: 'GET', signal })
}

export function validateNamespaceScope(body: NamespaceScopeInput, csrfToken: string, signal?: AbortSignal): Promise<NamespaceScopeValidation> {
  return mutation<NamespaceScopeValidation>('/api/v1/namespace-scopes/validate', 'POST', body, csrfToken, signal)
}

export function createNamespaceScope(body: NamespaceScopeWriteRequest, csrfToken: string, signal?: AbortSignal): Promise<NamespaceScope> {
  return mutation<NamespaceScope>('/api/v1/namespace-scopes', 'POST', body, csrfToken, signal)
}

export function updateNamespaceScope(id: number, body: NamespaceScopeUpdateRequest, csrfToken: string, signal?: AbortSignal): Promise<NamespaceScope> {
  return mutation<NamespaceScope>(`/api/v1/namespace-scopes/${id}`, 'PUT', body, csrfToken, signal)
}

export function deleteNamespaceScope(id: number, body: NamespaceScopeDeleteRequest, csrfToken: string, signal?: AbortSignal): Promise<SelectionData | undefined> {
  return mutation<SelectionData | undefined>(`/api/v1/namespace-scopes/${id}`, 'DELETE', body, csrfToken, signal)
}

export function selectNamespaceScope(id: number, body: SelectNamespaceScopeRequest, csrfToken: string, signal?: AbortSignal): Promise<SelectionData> {
  return mutation<SelectionData>(`/api/v1/namespace-scopes/${id}/select`, 'POST', body, csrfToken, signal)
}

export function setDefaultNamespaceScope(id: number, body: SelectNamespaceScopeRequest, csrfToken: string, signal?: AbortSignal): Promise<SelectionData> {
  return mutation<SelectionData>(`/api/v1/namespace-scopes/${id}/default`, 'PUT', body, csrfToken, signal)
}

export async function getPermissions(options: PermissionQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CapabilityMatrix> {
  const entries: Array<[string, string | number | boolean | undefined]> = []
  for (const namespace of options.namespaces ?? []) {
    entries.push(['namespace', namespace])
  }
  for (const capability of options.capabilityIds ?? []) {
    entries.push(['capability', capability])
  }
  for (const resourceName of options.resourceNames ?? []) {
    entries.push(['resourceName', resourceName])
  }
  entries.push(['refresh', options.refresh])
  const matrix = await request<CapabilityMatrix>(`/api/v1/permissions${queryString(entries)}`, { method: 'GET', signal })
  if (expectedGeneration && matrix.generation !== expectedGeneration) {
    throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The permission response belongs to another selection generation.' })
  }
  return matrix
}

export function getDashboardSummary(signal?: AbortSignal, expectedGeneration?: string): Promise<DashboardResponse<DashboardSummary>> {
	return dashboardRequest<DashboardSummary>('/api/v1/dashboard/summary', { method: 'GET', signal }, expectedGeneration)
}

export function getDashboardProblems(signal?: AbortSignal, expectedGeneration?: string): Promise<DashboardResponse<DashboardProblem[]>> {
	return dashboardRequest<DashboardProblem[]>('/api/v1/dashboard/problems', { method: 'GET', signal }, expectedGeneration)
}

export function getDashboardRestarts(limit = 10, signal?: AbortSignal, expectedGeneration?: string): Promise<DashboardResponse<DashboardRestart[]>> {
	return dashboardRequest<DashboardRestart[]>(`/api/v1/dashboard/restarts${queryString([['limit', limit]])}`, { method: 'GET', signal }, expectedGeneration)
}

export function getDashboardEvents(signal?: AbortSignal, expectedGeneration?: string): Promise<DashboardResponse<DashboardEvent[]>> {
	return dashboardRequest<DashboardEvent[]>('/api/v1/dashboard/events', { method: 'GET', signal }, expectedGeneration)
}

export function getDashboardMetrics(signal?: AbortSignal, expectedGeneration?: string, namespace?: string | string[]): Promise<DashboardResponse<DashboardMetrics>> {
  const namespaces = Array.isArray(namespace) ? namespace : namespace ? [namespace] : []
  const entries: Array<[string, string | number | boolean | undefined]> = namespaces.map((value) => ['namespace', value])
  if (namespaces.length) entries.push(['limit', 500])
  return dashboardRequest<DashboardMetrics>(`/api/v1/metrics${queryString(entries)}`, { method: 'GET', signal }, expectedGeneration)
}

export function getDashboardNamespaceHealth(signal?: AbortSignal, expectedGeneration?: string): Promise<DashboardResponse<DashboardNamespaceHealth[]>> {
	return dashboardRequest<DashboardNamespaceHealth[]>('/api/v1/dashboard/namespace-health', { method: 'GET', signal }, expectedGeneration)
}

export function getDiagnostics(signal?: AbortSignal, expectedGeneration?: string): Promise<Diagnostics> {
	return request<Diagnostics>('/api/v1/diagnostics', { method: 'GET', signal }).then((value) => {
		if (expectedGeneration && value.generation !== expectedGeneration) throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The diagnostics response belongs to another selection generation.' })
		return value
	})
}

export function getLocalResourceIndex(signal?: AbortSignal, expectedGeneration?: string): Promise<LocalResourceIndex> {
	return request<LocalResourceIndex>('/api/v1/local-index', { method: 'GET', signal }).then((value) => {
		if (expectedGeneration && value.generation !== expectedGeneration) throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The local index belongs to another selection generation.' })
		return value
	})
}

export function getInvestigation(kind: string, namespace: string, name: string, signal?: AbortSignal): Promise<Investigation> {
	return request<Investigation>(`/api/v1/investigation/${resourcePath(kind)}/${resourcePath(namespace)}/${resourcePath(name)}`, { method: 'GET', signal })
}

// runLocalInvestigation starts the expanded local Resource investigation: the
// seven groups plus deterministic six-state findings, all from the cached
// index. It is a local control protected by the session CSRF nonce; it never
// mutates Kubernetes and performs no extra cluster read.
export function runLocalInvestigation(target: { kind: string; namespace: string; name: string }, csrfToken: string, signal?: AbortSignal): Promise<LocalInvestigationResult> {
	return mutation<LocalInvestigationResult>('/api/v1/investigations', 'POST', target, csrfToken, signal)
}

// runEnvironmentInvestigation starts the domain-aggregated local investigation
// over the cached index. Like the Resource run it is a CSRF-protected local
// control that performs no extra cluster read in this increment.
export function runEnvironmentInvestigation(csrfToken: string, signal?: AbortSignal): Promise<DiagnosticRun> {
	return mutation<DiagnosticRun>('/api/v1/investigations/environment', 'POST', {}, csrfToken, signal)
}

// startEnvironmentCollection starts an async Environment collection beyond the
// cache. It returns the queued run immediately (opaque id); poll getInvestigationRun
// for progress/delta by revision and cancelInvestigation to stop. CSRF-protected
// local control; the collection is bounded by an operation budget and never
// mutates Kubernetes.
export function startEnvironmentCollection(csrfToken: string, signal?: AbortSignal): Promise<DiagnosticRun> {
	return mutation<DiagnosticRun>('/api/v1/investigations/environment/start', 'POST', {}, csrfToken, signal)
}

// getInvestigationRun returns a run snapshot (state, revision, progress, findings)
// for bounded local polling. The revision lets the caller detect delta; an expired
// or discarded run rejects with 410.
export function getInvestigationRun(id: string, signal?: AbortSignal): Promise<DiagnosticRun> {
	return request<DiagnosticRun>(`/api/v1/investigations/${encodeURIComponent(id)}`, { method: 'GET', signal })
}

// cancelInvestigation idempotently cancels a run. A terminal or unknown run
// rejects with 409; cancellation retains the local partial summary and never
// recovers bytes already sent.
export function cancelInvestigation(id: string, csrfToken: string, signal?: AbortSignal): Promise<DiagnosticRun> {
	return mutation<DiagnosticRun>(`/api/v1/investigations/${encodeURIComponent(id)}/cancel`, 'POST', {}, csrfToken, signal)
}

// AI investigation settings (5E). Responses carry states and consent metadata
// only; a credential travels solely in the request body to the local core and
// is never echoed, cached or stored by the client.
export function getAISettings(signal?: AbortSignal): Promise<AISettingsStatus> {
	return request<AISettingsStatus>('/api/v1/ai-settings', { method: 'GET', signal })
}

export function enableAISettings(provider: string, policyVersion: string, csrfToken: string, signal?: AbortSignal): Promise<AISettingsStatus> {
	return mutation<AISettingsStatus>('/api/v1/ai-settings/enable', 'POST', { provider, policyVersion, accepted: true }, csrfToken, signal)
}

export function disableAISettings(csrfToken: string, signal?: AbortSignal): Promise<AISettingsStatus> {
	return mutation<AISettingsStatus>('/api/v1/ai-settings/disable', 'POST', {}, csrfToken, signal)
}

export function consentAIMemoryOnly(accepted: boolean, csrfToken: string, signal?: AbortSignal): Promise<AISettingsStatus> {
	return mutation<AISettingsStatus>('/api/v1/ai-settings/memory-consent', 'POST', { accepted }, csrfToken, signal)
}

export function storeAICredential(provider: string, secret: string, csrfToken: string, signal?: AbortSignal): Promise<AICredentialResult> {
	return mutation<AICredentialResult>('/api/v1/ai-settings/credential', 'POST', { provider, secret }, csrfToken, signal)
}

export function rotateAICredential(provider: string, secret: string, csrfToken: string, signal?: AbortSignal): Promise<AICredentialResult> {
	return mutation<AICredentialResult>('/api/v1/ai-settings/credential/rotate', 'POST', { provider, secret }, csrfToken, signal)
}

export function removeAICredentials(provider: string, csrfToken: string, signal?: AbortSignal): Promise<AICredentialResult> {
	return mutation<AICredentialResult>('/api/v1/ai-settings/credential/remove', 'POST', { provider }, csrfToken, signal)
}

export function reconcileAIRemovals(csrfToken: string, signal?: AbortSignal): Promise<AISettingsStatus> {
	return mutation<AISettingsStatus>('/api/v1/ai-settings/reconcile', 'POST', {}, csrfToken, signal)
}

// getAIPreview returns the alias-only preview report for a run (local read; no
// provider call). analyzeAI performs one consent-bound send; without a valid
// payload-bound consent the server performs zero egress.
export function getAIPreview(runId: string, signal?: AbortSignal): Promise<AIPreviewReport> {
	return request<AIPreviewReport>(`/api/v1/investigations/${encodeURIComponent(runId)}/ai-preview`, { method: 'GET', signal })
}

export function analyzeAI(runId: string, consent: AIAnalysisConsent, csrfToken: string, signal?: AbortSignal): Promise<AIAnalysisResult> {
	return mutation<AIAnalysisResult>(`/api/v1/investigations/${encodeURIComponent(runId)}/ai-analyze`, 'POST', consent, csrfToken, signal)
}

export function getYAMLDiff(collection: string, namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<YAMLDiff> {
	return requestEnvelope<YAMLDiff>(`/api/v1/resources/${encodeURIComponent(collection)}/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/yaml-diff`, { method: 'GET', signal }).then((response) => {
		if (expectedGeneration && response.meta?.generation && response.meta.generation !== expectedGeneration) {
			throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The YAML diff belongs to another selection generation.' })
		}
		return response.data
	})
}

export function scanDashboardLogs(body: LogScanRequest, csrfToken: string, signal?: AbortSignal, expectedGeneration?: string): Promise<DashboardResponse<DashboardLogMatch[]>> {
	return dashboardRequest<DashboardLogMatch[]>('/api/v1/dashboard/log-scan', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'X-KubePeep-CSRF': csrfToken,
    },
    body: JSON.stringify(body),
    signal,
	}, expectedGeneration)
}

export function getWorkloads(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Workload>> {
  return collectionRequest<Workload>('/api/v1/workloads', options, signal, expectedGeneration)
}

export async function getWorkload(kind: string, namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<WorkloadDetail> {
  const data = await resourceRequest<WorkloadDetail>(`/api/v1/workloads/${resourcePath(kind)}/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
  return { ...data, conditions: data.conditions ?? [], containers: data.containers ?? [], related: data.related ?? [] }
}

export function getPods(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Pod>> {
  return collectionRequest<Pod>('/api/v1/pods', options, signal, expectedGeneration)
}

export function getPod(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<PodDetail> {
  return resourceRequest<PodDetail>(`/api/v1/pods/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getPodLogs(namespace: string, name: string, options: LogQuery, signal?: AbortSignal, expectedGeneration?: string): Promise<LogRead> {
  const query = queryString([
    ['container', options.container],
    ['previous', options.previous],
    ['timestamps', options.timestamps],
    ['tailLines', options.tailLines],
    ['since', options.since],
  ])
  return resourceRequest<LogRead>(`/api/v1/pods/${resourcePath(namespace)}/${resourcePath(name)}/logs${query}`, signal, expectedGeneration)
}

export function getEvents(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<EventResource>> {
  return collectionRequest<EventResource>('/api/v1/events', options, signal, expectedGeneration)
}

export function getResourceHistory(collection: 'pods' | 'deployments', namespace: string, name: string, uid: string, cursor: string, signal: AbortSignal, generation: string): Promise<import('./types').PodHistoryPage> {
  const prefix = collection === 'pods' ? 'pods' : 'workloads/deployments'
  const query = queryString([['uid', uid], ['cursor', cursor || undefined]])
  return resourceRequest(`/api/v1/${prefix}/${resourcePath(namespace)}/${resourcePath(name)}/history${query}`, signal, generation)
}

export function getServices(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<ServiceResource>> {
  return collectionRequest<ServiceResource>('/api/v1/services', options, signal, expectedGeneration)
}

export function getService(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<ServiceDetail> {
  return resourceRequest<ServiceDetail>(`/api/v1/services/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getIngresses(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<IngressResource>> {
  return collectionRequest<IngressResource>('/api/v1/ingresses', options, signal, expectedGeneration)
}

export function getIngress(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<IngressDetail> {
  return resourceRequest<IngressDetail>(`/api/v1/ingresses/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getEndpointSlices(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<EndpointSliceResource>> {
  return collectionRequest<EndpointSliceResource>('/api/v1/endpoint-slices', options, signal, expectedGeneration)
}

export function getEndpointSlice(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<EndpointSliceDetail> {
  return resourceRequest<EndpointSliceDetail>(`/api/v1/endpoint-slices/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getConfigMaps(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<ConfigMapResource>> {
  return collectionRequest<ConfigMapResource>('/api/v1/configmaps', options, signal, expectedGeneration)
}

export function getConfigMap(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<ConfigMapDetail> {
  return resourceRequest<ConfigMapDetail>(`/api/v1/configmaps/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getSecrets(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<SecretMetadata>> {
  return collectionRequest<SecretMetadata>('/api/v1/secrets', options, signal, expectedGeneration)
}

export function getSecret(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<SecretMetadata> {
  return resourceRequest<SecretMetadata>(`/api/v1/secrets/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getNodes(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<NodeSummary>> {
  return collectionRequest<NodeSummary>('/api/v1/nodes', options, signal, expectedGeneration)
}

export function getNode(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<NodeDetail> {
  return resourceRequest<NodeDetail>(`/api/v1/nodes/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getLeases(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Lease>> {
  return collectionRequest<Lease>('/api/v1/leases', options, signal, expectedGeneration)
}

export function getLease(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<LeaseDetail> {
  return resourceRequest<LeaseDetail>(`/api/v1/leases/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getPersistentVolumes(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<PersistentVolume>> {
  return collectionRequest<PersistentVolume>('/api/v1/persistent-volumes', options, signal, expectedGeneration)
}

export function getPersistentVolume(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<PersistentVolumeDetail> {
  return resourceRequest<PersistentVolumeDetail>(`/api/v1/persistent-volumes/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getPersistentVolumeClaims(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<PersistentVolumeClaim>> {
  return collectionRequest<PersistentVolumeClaim>('/api/v1/persistent-volume-claims', options, signal, expectedGeneration)
}

export function getPersistentVolumeClaim(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<PersistentVolumeClaimDetail> {
  return resourceRequest<PersistentVolumeClaimDetail>(`/api/v1/persistent-volume-claims/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getStorageClasses(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<StorageClass>> {
  return collectionRequest<StorageClass>('/api/v1/storage-classes', options, signal, expectedGeneration)
}

export function getStorageClass(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<StorageClassDetail> {
  return resourceRequest<StorageClassDetail>(`/api/v1/storage-classes/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getCSIDrivers(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<CSIDriver>> {
  return collectionRequest<CSIDriver>('/api/v1/csi-drivers', options, signal, expectedGeneration)
}

export function getCSIDriver(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<CSIDriverDetail> {
  return resourceRequest<CSIDriverDetail>(`/api/v1/csi-drivers/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getCSINodes(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<CSINode>> {
  return collectionRequest<CSINode>('/api/v1/csi-nodes', options, signal, expectedGeneration)
}

export function getCSINode(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<CSINodeDetail> {
  return resourceRequest<CSINodeDetail>(`/api/v1/csi-nodes/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getVolumeAttachments(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<VolumeAttachment>> {
  return collectionRequest<VolumeAttachment>('/api/v1/volume-attachments', options, signal, expectedGeneration)
}

export function getVolumeAttachment(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<VolumeAttachmentDetail> {
  return resourceRequest<VolumeAttachmentDetail>(`/api/v1/volume-attachments/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getNamespaceObject(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<NamespaceObjectDetail> {
  return resourceRequest<NamespaceObjectDetail>(`/api/v1/namespaces/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getServiceAccounts(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<ServiceAccount>> {
  return collectionRequest<ServiceAccount>('/api/v1/service-accounts', options, signal, expectedGeneration)
}

export function getServiceAccount(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<ServiceAccount> {
  return resourceRequest<ServiceAccount>(`/api/v1/service-accounts/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getResourceQuotas(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<ResourceQuota>> {
  return collectionRequest<ResourceQuota>('/api/v1/resource-quotas', options, signal, expectedGeneration)
}

export function getResourceQuota(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<ResourceQuota> {
  return resourceRequest<ResourceQuota>(`/api/v1/resource-quotas/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getLimitRanges(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<LimitRange>> {
  return collectionRequest<LimitRange>('/api/v1/limit-ranges', options, signal, expectedGeneration)
}

export function getLimitRange(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<LimitRange> {
  return resourceRequest<LimitRange>(`/api/v1/limit-ranges/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getHPAs(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<HorizontalPodAutoscaler>> {
  return collectionRequest<HorizontalPodAutoscaler>('/api/v1/hpas', options, signal, expectedGeneration)
}

export function getHPA(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<HorizontalPodAutoscaler> {
  return resourceRequest<HorizontalPodAutoscaler>(`/api/v1/hpas/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getPDBs(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<PodDisruptionBudget>> {
  return collectionRequest<PodDisruptionBudget>('/api/v1/pdbs', options, signal, expectedGeneration)
}

export function getPDB(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<PodDisruptionBudget> {
  return resourceRequest<PodDisruptionBudget>(`/api/v1/pdbs/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getRoles(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Role>> {
  return collectionRequest<Role>('/api/v1/roles', options, signal, expectedGeneration)
}

export function getRole(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<RoleDetail> {
  return resourceRequest<RoleDetail>(`/api/v1/roles/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getRoleBindings(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Binding>> {
  return collectionRequest<Binding>('/api/v1/role-bindings', options, signal, expectedGeneration)
}

export function getRoleBinding(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<Binding> {
  return resourceRequest<Binding>(`/api/v1/role-bindings/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getNetworkPolicies(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<NetworkPolicy>> {
  return collectionRequest<NetworkPolicy>('/api/v1/network-policies', options, signal, expectedGeneration)
}

export function getNetworkPolicy(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<NetworkPolicy> {
  return resourceRequest<NetworkPolicy>(`/api/v1/network-policies/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getEndpointsList(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Endpoints>> {
  return collectionRequest<Endpoints>('/api/v1/endpoints', options, signal, expectedGeneration)
}

export function getEndpointsItem(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<Endpoints> {
  return resourceRequest<Endpoints>(`/api/v1/endpoints/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getClusterRoles(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Role>> {
  return collectionRequest<Role>('/api/v1/cluster-roles', options, signal, expectedGeneration)
}

export function getClusterRole(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<RoleDetail> {
  return resourceRequest<RoleDetail>(`/api/v1/cluster-roles/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getClusterRoleBindings(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<Binding>> {
  return collectionRequest<Binding>('/api/v1/cluster-role-bindings', options, signal, expectedGeneration)
}

export function getClusterRoleBinding(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<Binding> {
  return resourceRequest<Binding>(`/api/v1/cluster-role-bindings/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getCustomResourceDefinitions(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<CustomResourceDefinition>> {
  return collectionRequest<CustomResourceDefinition>('/api/v1/customresourcedefinitions', options, signal, expectedGeneration)
}

export function getCustomResourceDefinition(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<CustomResourceDefinition> {
  return resourceRequest<CustomResourceDefinition>(`/api/v1/customresourcedefinitions/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getPriorityClasses(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<PriorityClass>> {
  return collectionRequest<PriorityClass>('/api/v1/priority-classes', options, signal, expectedGeneration)
}

export function getPriorityClass(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<PriorityClass> {
  return resourceRequest<PriorityClass>(`/api/v1/priority-classes/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getRuntimeClasses(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<RuntimeClass>> {
  return collectionRequest<RuntimeClass>('/api/v1/runtime-classes', options, signal, expectedGeneration)
}

export function getRuntimeClass(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<RuntimeClass> {
  return resourceRequest<RuntimeClass>(`/api/v1/runtime-classes/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getMutatingWebhookConfigurations(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<WebhookConfiguration>> {
  return collectionRequest<WebhookConfiguration>('/api/v1/mutating-webhook-configurations', options, signal, expectedGeneration)
}

export function getMutatingWebhookConfiguration(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<WebhookConfiguration> {
  return resourceRequest<WebhookConfiguration>(`/api/v1/mutating-webhook-configurations/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getValidatingWebhookConfigurations(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<WebhookConfiguration>> {
  return collectionRequest<WebhookConfiguration>('/api/v1/validating-webhook-configurations', options, signal, expectedGeneration)
}

export function getValidatingWebhookConfiguration(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<WebhookConfiguration> {
  return resourceRequest<WebhookConfiguration>(`/api/v1/validating-webhook-configurations/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getIngressClasses(options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<IngressClass>> {
  return collectionRequest<IngressClass>('/api/v1/ingress-classes', options, signal, expectedGeneration)
}

export function getIngressClass(name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<IngressClass> {
  return resourceRequest<IngressClass>(`/api/v1/ingress-classes/${resourcePath(name)}`, signal, expectedGeneration)
}

export function getPreferences(signal?: AbortSignal): Promise<Preferences> {
  return request<Preferences>('/api/v1/preferences', { method: 'GET', signal })
}

export function putPreferences(value: Preferences, csrfToken: string, signal?: AbortSignal): Promise<Preferences> {
  return mutation<Preferences>('/api/v1/preferences', 'PUT', value, csrfToken, signal)
}

export function restartWorkload(kind: string, namespace: string, name: string, body: RestartActionRequest, csrfToken: string, idempotencyKey: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return request<import('./types').ActionAccepted>(`/api/v1/workloads/${resourcePath(kind)}/${resourcePath(namespace)}/${resourcePath(name)}/restart`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-KubePeep-CSRF': csrfToken, 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(body),
    signal,
  })
}

export function scaleWorkload(kind: string, namespace: string, name: string, body: ScaleActionRequest, csrfToken: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return mutation<import('./types').ActionAccepted>(`/api/v1/workloads/${resourcePath(kind)}/${resourcePath(namespace)}/${resourcePath(name)}/scale`, 'PUT', body, csrfToken, signal)
}

export function previewDeploymentRollback(namespace: string, name: string, signal?: AbortSignal): Promise<import('./types').DeploymentRollbackPlan> {
  return request(`/api/v1/workloads/deployments/${resourcePath(namespace)}/${resourcePath(name)}/rollback`, { signal })
}

export function applyDeploymentRollback(namespace: string, name: string, body: import('./types').DeploymentRollbackRequest, csrfToken: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return mutation(`/api/v1/workloads/deployments/${resourcePath(namespace)}/${resourcePath(name)}/rollback`, 'POST', body, csrfToken, signal)
}

export function deletePod(namespace: string, name: string, body: PodDeleteActionRequest, csrfToken: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return mutation<import('./types').ActionAccepted>(`/api/v1/pods/${resourcePath(namespace)}/${resourcePath(name)}`, 'DELETE', body, csrfToken, signal)
}

export function deleteWorkload(kind: string, namespace: string, name: string, body: WorkloadDeleteActionRequest, csrfToken: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return mutation<import('./types').ActionAccepted>(`/api/v1/workloads/${resourcePath(kind)}/${resourcePath(namespace)}/${resourcePath(name)}`, 'DELETE', body, csrfToken, signal)
}

export function deleteResource(collection: string, namespace: string, name: string, body: import('./types').ResourceDeleteRequest, csrfToken: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return mutation<import('./types').ActionAccepted>(`/api/v1/resources/${resourcePath(collection)}/${resourcePath(namespace)}/${resourcePath(name)}`, 'DELETE', body, csrfToken, signal)
}

/** Dry run: classifies risk and reads finalizers and termination. Changes nothing. */
export function previewBulkDelete(body: { expectedGeneration: string; target: import('./types').BulkDeleteTarget; items: import('./types').BulkDeleteItemRequest[] }, csrfToken: string, signal?: AbortSignal): Promise<import('./types').BulkDeletePreview> {
  return mutation<import('./types').BulkDeletePreview>('/api/v1/bulk-delete/preview', 'POST', body, csrfToken, signal)
}

export function startBulkDelete(body: import('./types').BulkDeleteStartRequest, csrfToken: string, signal?: AbortSignal): Promise<import('./types').BulkDeleteOperation> {
  return mutation<import('./types').BulkDeleteOperation>('/api/v1/bulk-delete', 'POST', body, csrfToken, signal)
}

export function getBulkDelete(id: string, signal?: AbortSignal): Promise<import('./types').BulkDeleteOperation> {
  return request<import('./types').BulkDeleteOperation>(`/api/v1/bulk-delete/${resourcePath(id)}`, { method: 'GET', signal })
}

export function cancelBulkDelete(id: string, csrfToken: string, signal?: AbortSignal): Promise<import('./types').BulkDeleteOperation> {
  return mutation<import('./types').BulkDeleteOperation>(`/api/v1/bulk-delete/${resourcePath(id)}/cancel`, 'POST', {}, csrfToken, signal)
}

export function updateCronJobSuspend(namespace: string, name: string, body: CronJobSuspendActionRequest, csrfToken: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return mutation<import('./types').ActionAccepted>(`/api/v1/workloads/cronjobs/${resourcePath(namespace)}/${resourcePath(name)}/suspend`, 'PUT', body, csrfToken, signal)
}

export function triggerCronJob(namespace: string, name: string, body: CronJobTriggerActionRequest, csrfToken: string, idempotencyKey: string, signal?: AbortSignal): Promise<import('./types').ActionAccepted> {
  return request<import('./types').ActionAccepted>(`/api/v1/workloads/cronjobs/${resourcePath(namespace)}/${resourcePath(name)}/trigger`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-KubePeep-CSRF': csrfToken, 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(body),
    signal,
  })
}

export function createPortForward(namespace: string, name: string, body: PortForwardCreateRequest, csrfToken: string, idempotencyKey: string, signal?: AbortSignal): Promise<PortForward> {
  return request<PortForward>(`/api/v1/pods/${resourcePath(namespace)}/${resourcePath(name)}/port-forward`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-KubePeep-CSRF': csrfToken, 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(body),
    signal,
  })
}

export function createServicePortForward(namespace: string, name: string, body: PortForwardCreateRequest, csrfToken: string, idempotencyKey: string, signal?: AbortSignal): Promise<PortForward> {
  return request<PortForward>(`/api/v1/services/${resourcePath(namespace)}/${resourcePath(name)}/port-forward`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-KubePeep-CSRF': csrfToken, 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(body),
    signal,
  })
}

export async function getPortForwards(signal?: AbortSignal, expectedGeneration?: string): Promise<PortForward[]> {
  const sessions = await request<PortForward[]>('/api/v1/port-forwards', { method: 'GET', signal })
  if (!Array.isArray(sessions) || sessions.some((session) => session.localAddress !== '127.0.0.1')) {
    throw new APIError(502, { code: 'INVALID_RESPONSE', message: 'The port-forward collection contains a non-loopback or invalid session.' })
  }
  if (expectedGeneration && sessions.some((session) => session.generation !== expectedGeneration)) {
    throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The port-forward collection belongs to another selection generation.' })
  }
  return sessions
}

export function closePortForward(id: string, expectedGeneration: string, csrfToken: string, signal?: AbortSignal): Promise<void> {
  return mutation<void>(`/api/v1/port-forwards/${resourcePath(id)}`, 'DELETE', { confirmed: true, expectedGeneration }, csrfToken, signal)
}

export function createExecTicket(namespace: string, name: string, body: ExecInit, csrfToken: string, signal?: AbortSignal): Promise<ExecTicket> {
  return mutation<ExecTicket>(`/api/v1/pods/${resourcePath(namespace)}/${resourcePath(name)}/exec`, 'POST', body, csrfToken, signal)
}

export function getSecretData(namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<ConfigMapDetail> {
  return resourceRequest<ConfigMapDetail>(`/api/v1/secrets/${resourcePath(namespace)}/${resourcePath(name)}/data`, signal, expectedGeneration)
}

// getImageVulnerabilities reads the scope's trivy-operator image CVEs (fixable
// HIGH/CRITICAL only). Read-only; an absent trivy-operator is state notCollected.
export function getImageVulnerabilities(signal?: AbortSignal): Promise<import('./types').ImageVulnerabilityResult> {
  return request<import('./types').ImageVulnerabilityResult>('/api/v1/image-vulnerabilities', { method: 'GET', signal })
}

export interface ResourceYAMLDocument {
  yaml: string
  kind: string
  updateCapability: string
  generation: string
}

export interface ResourceYAMLRequest {
  confirmed: true
  action: 'updateResource'
  consequenceCode: 'UPDATE_RESOURCE'
  target: { clusterProfileId: number; context: string; namespace: string; kind: string; name: string }
  expectedGeneration: string
  expectedUid: string
  expectedResourceVersion: string
  yaml: string
}

function resourceYAMLPath(collection: string, namespace: string | null, name: string) {
  const target = namespace ? `${resourcePath(namespace)}/${resourcePath(name)}` : resourcePath(name)
  return `/api/v1/resources/${resourcePath(collection)}/${target}/yaml`
}

export async function getResourceYAML(collection: string, namespace: string | null, name: string, generation: string, signal?: AbortSignal): Promise<ResourceYAMLDocument> {
  const document = await request<ResourceYAMLDocument>(resourceYAMLPath(collection, namespace, name), { signal })
  if (document.generation !== generation) throw new APIError(409, { code: 'GENERATION_CHANGED', message: 'The active selection changed. Load YAML again.' })
  return document
}

export function saveResourceYAML(collection: string, namespace: string | null, name: string, body: ResourceYAMLRequest, csrfToken: string, signal?: AbortSignal): Promise<{ accepted: boolean; resourceVersion: string }> {
  return mutation(resourceYAMLPath(collection, namespace, name), 'PUT', body, csrfToken, signal)
}
export function getResourceDiscovery(refresh = false, signal?: AbortSignal, expectedGeneration?: string): Promise<ResourceDiscovery> {
  return resourceRequest<ResourceDiscovery>(`/api/v1/resource-discovery${refresh ? '?refresh=true' : ''}`, signal, expectedGeneration)
}
export function getDynamicResources(resource: DynamicResource, options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<DynamicRow>> {
  return collectionRequest<DynamicRow>(`/api/v1/dynamic-resources/${dynamicResourceSegments(resource)}`, options, signal, expectedGeneration)
}
export function getDynamicResource(resource: DynamicResource, namespace: string | null, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<DynamicRow> {
  return resourceRequest<DynamicRow>(`/api/v1/dynamic-resources/${dynamicResourceSegments(resource)}/${resourcePath(namespace || '_')}/${resourcePath(name)}`, signal, expectedGeneration)
}
export function getDynamicYAML(resource: DynamicResource, namespace: string | null, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<{ yaml: string; generation: string }> {
  return resourceRequest(`/api/v1/dynamic-resources/${dynamicResourceSegments(resource)}/${resourcePath(namespace || '_')}/${resourcePath(name)}/yaml`, signal, expectedGeneration)
}
export function getGatewayResources(collection: GatewayCollection, options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<GatewayResource>> {
  return collectionRequest<GatewayResource>(`/api/v1/${collection}`, options, signal, expectedGeneration)
}
export function getGatewayResource(collection: GatewayCollection, namespace: string | null, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<GatewayResource> {
  return resourceRequest<GatewayResource>(`/api/v1/${collection}/${namespace ? resourcePath(namespace) + '/' : ''}${resourcePath(name)}`, signal, expectedGeneration)
}

export function getHelmReleases(driver: HelmDriver, options: ResourceListQuery = {}, signal?: AbortSignal, expectedGeneration?: string): Promise<CollectionResult<HelmRelease>> {
  return collectionRequest<HelmRelease>(`/api/v1/helm/releases/${driver}`, options, signal, expectedGeneration)
}
export function getHelmRelease(driver: HelmDriver, namespace: string, name: string, signal?: AbortSignal, expectedGeneration?: string): Promise<HelmRelease> {
  return resourceRequest<HelmRelease>(`/api/v1/helm/releases/${driver}/${resourcePath(namespace)}/${resourcePath(name)}`, signal, expectedGeneration)
}
export function getHelmDocument(driver: HelmDriver, namespace: string, name: string, format: 'values' | 'manifest', signal?: AbortSignal, expectedGeneration?: string): Promise<HelmDocument> {
  return resourceRequest<HelmDocument>(`/api/v1/helm/releases/${driver}/${resourcePath(namespace)}/${resourcePath(name)}/${format}`, signal, expectedGeneration)
}
export function applyHelmRelease(driver: HelmDriver, namespace: string, name: string, body: HelmMutation, csrfToken: string, signal?: AbortSignal): Promise<{ accepted: boolean; revision: number; status: string }> {
  return mutation(`/api/v1/helm/releases/${driver}/${resourcePath(namespace)}/${resourcePath(name)}`, 'POST', body, csrfToken, signal)
}
import type { DynamicResource, DynamicRow, ResourceDiscovery } from './types'
import { dynamicResourceSegments } from '../navigation/dynamic'

export function getReleaseUpdate(signal?: AbortSignal): Promise<{ currentVersion: string; latestVersion?: string; available: boolean }> {
  return request('/api/v1/releases/latest', { signal })
}
