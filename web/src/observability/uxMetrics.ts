export type UXMetricName =
  | 'time_to_first_row'
  | 'time_to_first_visible_row'
  | 'time_to_page_complete'
  | 'filter_interaction_latency'
  | 'sort_interaction_latency'
  | 'rendered_row_count'
  | 'time_to_shell_ready'

export interface UXMetricSample {
  name: UXMetricName
  view: string
  value: number
  unit: 'milliseconds' | 'rows'
  recordedAt: number
}

export interface UXMetricsInspector {
  snapshot: () => UXMetricSample[]
  /** Low-cardinality background-traffic counters (visible/warm/measurement/throttled). */
  traffic: () => TrafficCounters
  reset: () => void
}

export type ListRequestID = string
export type ListInteractionID = string

export interface ListRequestTimingOptions {
  view?: string
  interactionId?: ListInteractionID
}

declare global {
  interface Window {
    __KUBEPEEP_UX_METRICS__?: UXMetricsInspector
  }
}

interface RequestTiming {
  view: string
  startedAt: number
  interactionId?: ListInteractionID
  firstRowRecorded: boolean
  pageCompleteRecorded: boolean
}

interface InteractionTiming {
  view: string
  kind: 'filter' | 'sort'
  startedAt: number
}

const maximumSamples = 256
const maximumPendingRequests = 256
const maximumPendingInteractions = 256
const allowedViews = new Set([
  'access',
  'administration',
  'config',
  'configuration',
  'events',
  'leases',
  'network',
  'nodes',
  'overview',
  'pods',
  'service-accounts',
  'storage',
  'workloads',
])

const samples: UXMetricSample[] = []
const requestTimings = new Map<ListRequestID, RequestTiming>()
const interactionTimings = new Map<ListInteractionID, InteractionTiming>()
let rowsToRequest = new WeakMap<readonly unknown[], ListRequestID>()
let queryToInteraction = new WeakMap<object, ListInteractionID>()
let requestSequence = 0
let interactionSequence = 0
let shellReadyRecorded = false
let pendingNavigation: { view: string; startedAt: number } | null = null

function now(): number {
  return typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now()
}

export function currentUXView(pathname = typeof window === 'undefined' ? '' : window.location.pathname): string {
  const segment = pathname.split('/').filter(Boolean)[0] ?? 'overview'
  return allowedViews.has(segment) ? segment : segment === '' ? 'overview' : 'other'
}

/** Start the user-perceived clock before same-tab client-side navigation. */
export function beginViewNavigation(pathname: string): void {
  pendingNavigation = { view: currentUXView(pathname), startedAt: now() }
}

function normalizedView(view: string): string {
  return allowedViews.has(view) ? view : view === 'overview' ? view : 'other'
}

function record(name: UXMetricName, value: number, unit: UXMetricSample['unit'], view: string): void {
  if (!Number.isFinite(value) || value < 0) return
  samples.push({ name, view: normalizedView(view), value, unit, recordedAt: Date.now() })
  if (samples.length > maximumSamples) samples.splice(0, samples.length - maximumSamples)
}

// The submit token is attached out-of-band to the exact applied-query state
// object. WeakMap storage keeps it out of query keys, URLs, samples and logs.
export function bindListInteraction<T extends object>(queryState: T, interactionId: ListInteractionID): T {
  queryToInteraction.set(queryState, interactionId)
  return queryState
}

export function listInteractionFor(queryState: object): ListInteractionID | undefined {
  return queryToInteraction.get(queryState)
}

// Every transport attempt gets a unique internal identity. An interaction is
// accepted only when the exact query that received its token starts a request;
// unrelated requests in the same view cannot capture it.
export function beginListRequest(options: ListRequestTimingOptions = {}): ListRequestID {
  const view = normalizedView(options.view ?? currentUXView())
  const candidate = options.interactionId ? interactionTimings.get(options.interactionId) : undefined
  const interactionId = candidate?.view === view ? options.interactionId : undefined
  const requestId = `list-${++requestSequence}`
  requestTimings.set(requestId, {
    view,
    startedAt: now(),
    interactionId,
    firstRowRecorded: false,
    pageCompleteRecorded: false,
  })

  if (requestTimings.size > maximumPendingRequests) {
    const oldest = requestTimings.keys().next().value as ListRequestID | undefined
    if (oldest) cancelListRequest(oldest)
  }
  return requestId
}

export function beginListInteraction(kind: 'filter' | 'sort', view = currentUXView()): ListInteractionID {
  const interactionId = `interaction-${++interactionSequence}`
  interactionTimings.set(interactionId, { view: normalizedView(view), kind, startedAt: now() })
  if (interactionTimings.size > maximumPendingInteractions) {
    const oldest = interactionTimings.keys().next().value as ListInteractionID | undefined
    if (oldest) interactionTimings.delete(oldest)
  }
  return interactionId
}

export function associateListRequestRows(requestId: ListRequestID, rows: readonly unknown[]): void {
  if (requestTimings.has(requestId)) rowsToRequest.set(rows, requestId)
}

export function cancelListRequest(requestId: ListRequestID): void {
  requestTimings.delete(requestId)
}

export function completeListRequest(requestId: ListRequestID, hasRows: boolean): void {
  const completedAt = now()
  const timing = requestTimings.get(requestId)
  if (!timing || timing.pageCompleteRecorded) return

  record('time_to_page_complete', completedAt - timing.startedAt, 'milliseconds', timing.view)
  timing.pageCompleteRecorded = true

  if (timing.interactionId) {
    const interaction = interactionTimings.get(timing.interactionId)
    if (interaction) {
      record(interaction.kind === 'sort' ? 'sort_interaction_latency' : 'filter_interaction_latency', completedAt - interaction.startedAt, 'milliseconds', timing.view)
      interactionTimings.delete(timing.interactionId)
    }
  }

  if (!hasRows || timing.firstRowRecorded) requestTimings.delete(requestId)
}

// DataTable calls this from a passive effect after committing its rows. The
// WeakMap associates that exact result array with the transport attempt that
// produced it; cached arrays do not create duplicate samples and same-sized
// refetches still carry a distinct identity.
export function recordFirstRowRendered(rows: readonly unknown[]): void {
  if (rows.length === 0) return
  const requestId = rowsToRequest.get(rows)
  if (!requestId) return
  const timing = requestTimings.get(requestId)
  if (!timing || timing.firstRowRecorded) return
  record('time_to_first_row', now() - timing.startedAt, 'milliseconds', timing.view)
  timing.firstRowRecorded = true
  if (timing.pageCompleteRecorded) requestTimings.delete(requestId)
}

// A prefetched or streamed preview has no HTTP request identity. Capture its
// first committed row from the navigation click without changing transport
// attempt metrics used for refresh, filter and sort diagnostics.
export function recordVisibleRowRendered(rows: readonly unknown[]): void {
  if (rows.length === 0 || !pendingNavigation) return
  const view = currentUXView()
  if (pendingNavigation.view !== view) return
  const elapsed = now() - pendingNavigation.startedAt
  pendingNavigation = null
  if (elapsed <= 30_000) record('time_to_first_visible_row', elapsed, 'milliseconds', view)
}

export function recordRenderedRowCount(rows: number, view = currentUXView()): void {
  record('rendered_row_count', rows, 'rows', view)
}

export function recordShellReady(): void {
  if (shellReadyRecorded) return
  shellReadyRecorded = true
  record('time_to_shell_ready', now(), 'milliseconds', 'overview')
  // The native host measures from process startup, not navigationStart.
  try {
    (window as Window & { runtime?: { EventsEmit?: (name: string) => void } }).runtime?.EventsEmit?.('kubepeep:shell-ready')
  } catch {
    // Browser timing remains valid when the optional desktop bridge is absent.
  }
}

export function snapshotUXMetrics(): UXMetricSample[] {
  return samples.map((sample) => ({ ...sample }))
}

export type TrafficClass = 'visible' | 'warm' | 'measurement' | 'throttled'

export interface TrafficCounters {
  /** List pages the operator can see (no prefetch or speculative work). */
  visible: number
  /** Visited-inventory warm refreshes issued by the background cycle. */
  warm: number
  /** Active metrics/diagnostic collections for loaded rows. */
  measurement: number
  /** Cycles skipped because a throttled query is inside its Retry-After window. */
  throttled: number
}

const traffic: TrafficCounters = { visible: 0, warm: 0, measurement: 0, throttled: 0 }

/** Low-cardinality background-traffic counters for the local report. */
export function recordTraffic(kind: TrafficClass): void {
  traffic[kind] += 1
}

export function trafficCounters(): TrafficCounters {
  return { ...traffic }
}

export function resetUXMetrics(): void {
  samples.length = 0
  requestTimings.clear()
  interactionTimings.clear()
  rowsToRequest = new WeakMap<readonly unknown[], ListRequestID>()
  queryToInteraction = new WeakMap<object, ListInteractionID>()
  requestSequence = 0
  interactionSequence = 0
  shellReadyRecorded = false
  pendingNavigation = null
  traffic.visible = 0
  traffic.warm = 0
  traffic.measurement = 0
  traffic.throttled = 0
}

if (typeof window !== 'undefined') {
  window.__KUBEPEEP_UX_METRICS__ = { snapshot: snapshotUXMetrics, reset: resetUXMetrics, traffic: trafficCounters }
}
