export type ComponentStatus = 'healthy' | 'degraded' | 'unhealthy' | 'unknown'

export interface ComponentState {
  status: ComponentStatus
  code: string
  message: string
  checkedAt: string | null
}

export type NamespaceScopeMode = 'single' | 'list' | 'all'
export type NamespaceScopeSource = 'saved' | 'cli' | 'none'

export interface SelectionSummary {
  clusterProfileId: number
  context: string
  cluster: string
  scopeId: number | null
  scopeName: string | null
  scopeMode: NamespaceScopeMode | null
  scopeSource: NamespaceScopeSource
  defaultNamespace: string | null
  namespaceCount: number
  generation: string
}

export interface SelectionData extends SelectionSummary {
  components?: Partial<Record<'cluster', ComponentState>>
}

export interface StatusData {
  version: string
  commit: string
  buildDate: string
  port: number
  components: Record<'application' | 'sqlite' | 'kubeconfig' | 'context' | 'cluster' | 'metrics', ComponentState>
  selection: SelectionSummary | null
}

export interface SessionData {
  csrfToken: string
  origin: string
  generation: string
  expiresAt: string
}

export interface KubeconfigFileDisplay {
  position: number
  displayPath: string
}

export interface ClusterProfile {
  id: number
  name: string
  context: string | null
  isDefault: boolean
  kubeconfigFiles: KubeconfigFileDisplay[]
}

export interface KubernetesContext {
  clusterProfileId: number
  name: string
  cluster: string
  selected: boolean
}

export interface SelectContextRequest {
  clusterProfileId: number
  context: string
  setDefault: boolean
  expectedGeneration: string
}

export interface Namespace {
  name: string
  phase: string
  selected: boolean
}

export interface NamespaceScope {
  id: number
  clusterProfileId: number
  name: string
  context: string
  mode: NamespaceScopeMode
  namespaces: string[]
  defaultNamespace: string | null
  isDefault: boolean
  version: number
  createdAt: string
  updatedAt: string
}

export interface InvalidNamespace {
  input: string
  code: 'INVALID_NAMESPACE_NAME' | string
}

export interface NamespaceExistence {
  checked: boolean
  reasonCode?: string
}

export interface NamespaceScopeValidation {
  valid: string[]
  validCount: number
  duplicateCount: number
  discardedEmptyCount: number
  invalid: InvalidNamespace[]
  invalidCount: number
  existence: NamespaceExistence
}

export interface NamespaceScopeInput {
  clusterProfileId: number
  name?: string
  context: string
  mode: NamespaceScopeMode
  namespaces?: string[]
  rawInput?: string
  defaultNamespace?: string | null
}

export interface NamespaceScopeWriteRequest extends NamespaceScopeInput {
  name: string
}

export interface NamespaceScopeUpdateRequest extends NamespaceScopeWriteRequest {
  version: number
  expectedGeneration: string
}

export interface NamespaceScopeDeleteRequest {
  confirmed: true
  version: number
  replacementScopeId?: number
  returnToSetup?: boolean
  expectedGeneration: string
}

export interface SelectNamespaceScopeRequest {
  expectedGeneration: string
}

export type CapabilityDecision = 'allowed' | 'denied' | 'unknown'

export interface Capability {
  capabilityId: string
  namespace: string
  apiGroup: string
  resource: string
  subresource: string
  verb: string
  resourceName: string
  decision: CapabilityDecision
  reasonCode: string
  expiresAt: string | null
}

export interface CapabilityError {
  namespace?: string
  code: string
  message: string
}

export interface CapabilityMatrix {
  generation: string
  decisions: Capability[]
  complete: boolean
  truncated: boolean
  errors: CapabilityError[]
}

export interface PermissionQuery {
  namespaces?: string[]
  capabilityIds?: string[]
  resourceNames?: string[]
  refresh?: boolean
}

export type CounterState = 'available' | 'denied' | 'unavailable' | 'notCollected' | 'collecting' | 'truncated'

export interface DashboardCounter {
  state: CounterState
  value: number | null
}

export interface DashboardSummary {
  namespaces: DashboardCounter
  podsTotal: DashboardCounter
  podsHealthy: DashboardCounter
  podsProblematic: DashboardCounter
  workloadsDegraded: DashboardCounter
  restarts: DashboardCounter
  warningEvents: DashboardCounter
  possibleLogMatches: DashboardCounter
}

export interface DashboardNamespaceHealth {
  namespace: string
  problematicPods: number
  containerRestarts: number
  degradedWorkloads: number
}

export interface DashboardPartialError {
  namespace?: string
  code: string
  message: string
}

export interface DashboardCoverage {
  requestedNamespaces: number
  completedNamespaces: number
  deniedNamespaces: string[]
  failed: DashboardPartialError[]
}

export interface DashboardBlock<T> {
  value: T
  complete: boolean
  truncated: boolean
  coverage: DashboardCoverage | null
  errors: DashboardPartialError[]
}

export interface DashboardResponse<T> {
  block: DashboardBlock<T>
  meta?: EnvelopeMeta
}

export interface ResourceRef {
  apiGroup?: string
  kind: string
  namespace?: string
  name: string
  uid?: string
}

export type ContainerType = 'regular' | 'init' | 'ephemeral'
export type RestartSeverity = 'healthy' | 'attention' | 'warning' | 'critical'

export interface DashboardRestart {
  namespace: string
  pod: string
  owner: ResourceRef | null
  container: string
  containerType: ContainerType
  restarts: number
  severity: RestartSeverity
  status: string
  lastReason: string
  ageSeconds: number
}

export type ProblemSource = 'podStatus' | 'containerWaiting' | 'containerTerminated' | 'containerStatus' | 'condition' | 'event' | 'workloadStatus' | 'pvcStatus' | 'nodeCondition'
export type ProblemSeverity = 'info' | 'warning' | 'critical'

export interface DashboardProblem {
	resource: ResourceRef
  namespace: string
	pod?: string
  owner: ResourceRef | null
  container: string | null
  containerType: ContainerType | null
  status: string
  reason: string | null
  message: string | null
	summary: string
  source: ProblemSource
  severity: ProblemSeverity
  ageSeconds: number
	actions: Array<'inspect' | 'logs'>
}

export interface IndexCoverage {
	topic: string
	state: 'FRESH' | 'STALE' | 'REFRESHING' | 'PARTIAL' | 'EXPIRED'
	complete: boolean
	loadedNamespaces: string[]
}

export interface IndexedResource {
	apiGroup?: string
	kind: string
	namespace?: string
	name: string
	/** Distinguishes a recreated object (same namespace/name, new UID). */
	uid?: string
	status?: string
	/** Inventory-only attention reason for Pods (for example CrashLoopBackOff). */
	reason?: string
}

export interface LocalResourceIndex {
	generation: string
	collectedAt: string
	coverage: IndexCoverage[]
	resources: IndexedResource[]
	namespaceCounts: Array<{ namespace: string; resources: Record<string, number> }>
}

export interface Investigation {
	target: IndexedResource
	ownerChain: IndexedResource[]
	pods: IndexedResource[]
	services: IndexedResource[]
	endpointSlices: IndexedResource[]
	configMaps: IndexedResource[]
	pvcs: IndexedResource[]
	events: IndexedResource[]
	coverage: IndexCoverage[]
}

export type DiagnosticCertainty = 'Confirmed' | 'Potential' | 'Unknown' | 'Incomplete' | 'NotApplicable' | 'PermissionDenied'
export type DiagnosticImpact = 'Critical' | 'Warning' | 'Info'

export interface DiagnosticSubject {
	apiGroup?: string
	kind: string
	namespace?: string
	name: string
	uid?: string
}

export interface DiagnosticFinding {
	rule: string
	domain: 'Workload' | 'Storage' | 'Network' | 'Config' | 'Event' | ''
	subject: DiagnosticSubject
	code: string
	certainty: DiagnosticCertainty
	impact: DiagnosticImpact
	evidence?: string[]
	gaps?: string[]
	nextCheck?: string
	counts?: Record<string, number>
}

export type DiagnosticRunState = 'queued' | 'collecting' | 'evaluating' | 'complete' | 'partial' | 'cancelled' | 'failed'

export interface DiagnosticProgress {
	collected: number
	pending: number
	denied: number
	operations: number
	domain: 'Workload' | 'Storage' | 'Network' | 'Config' | 'Event' | ''
}

export interface DiagnosticRun {
	id: string
	mode: 'Resource' | 'Environment'
	target: { kind: string; namespace: string; name: string }
	generation: string
	context: string
	clusterProfileId: number
	rulesVersion: string
	state: DiagnosticRunState
	revision: number
	createdAt: string
	deadline: string
	findings?: DiagnosticFinding[]
	partial: boolean
	progress: DiagnosticProgress
}

export interface LocalInvestigationResult {
	investigation: Investigation
	run: DiagnosticRun
}

export interface LatencyPercentiles {
	p50Milliseconds: number
	p95Milliseconds: number
	p99Milliseconds: number
	maxMilliseconds: number
	samples: number
}

export interface Diagnostics {
	generation: string
	collectedAt: string
	performance: {
		apiServerLatency: LatencyPercentiles
		cacheHitRatio: number | null
		activeWatches: number
		requestsPerMinute: number
		responses429: number
		watchReconnects: number
		resourceSync: Array<{ resource: string; latency: LatencyPercentiles }>
	}
	cluster: {
		kubernetesVersion: string | null
		namespaces: number
		totals: Record<string, number>
		kubepeep: { resourceCacheEntries: number; resourceCacheBytes: number; collectionCacheEntries: number; collectionCacheBytes: number; cursorBytes: number; activeWatches: number }
	}
	namespaces: Array<{ namespace: string; resources: Record<string, number>; problems: Record<ProblemSeverity, number>; restarts: number | null; listLatencyMilliseconds: number | null; complete: boolean }>
	cacheCoverage: IndexCoverage[]
	complete: boolean
	errors: DashboardPartialError[]
}

export interface DashboardEvent {
  timestamp: string | null
  namespace: string
  objectKind: string
  objectName: string
  reason: string
  message: string
  count: number
  source: string | null
  type: string
}

export type LogReasonCode = 'ERROR_KEYWORD' | 'JSON_ERROR_LEVEL' | 'JSON_ERROR_FIELD' | 'STACK_TRACE' | 'OOM' | 'PANIC'

export interface DashboardLogMatch {
  namespace: string
  pod: string
  container: string
  workload: ResourceRef | null
  timestamp: string | null
  excerpt: string
  reasonCode: LogReasonCode
  redacted: boolean
  truncated: boolean
}

export interface LogScanRequest {
  window: '15m' | '30m' | '1h' | '4h'
  tailLines: number
  maxPods: number
  maxConcurrentContainers: number
}

export interface ContainerMetric {
  name: string
  cpuMillicores?: number
  memoryBytes?: number
  cpuSampledAt?: string
  memorySampledAt?: string
}

export interface PodMetric {
  namespace: string
  pod: string
  uid?: string
  cpuMillicores?: number
  memoryBytes?: number
  sampledAt?: string
  origin?: string
  cpuSampledAt?: string
  memorySampledAt?: string
  containers: ContainerMetric[]
}

export interface MetricRank {
  namespace: string
  pod: string
  cpuMillicores?: number
  memoryBytes?: number
}

export interface DashboardMetrics {
  collectedAt: string
  windowSeconds: number
  pods: PodMetric[]
  topCPU: MetricRank[]
  topMemory: MetricRank[]
}

export interface PageQuery {
  limit?: number
  continueToken?: string
  search?: string
}

export interface EnvelopeMeta {
  requestId?: string
  generation?: string
  collectedAt?: string
  continue?: string
  page?: CollectionPageMeta
  coverage?: DashboardCoverage | null
}

export interface Envelope<T> {
  data: T
  meta?: EnvelopeMeta
}

export interface APIErrorPayload {
  code?: string
  message?: string
  requestId?: string
  details?: unknown
}

export interface CollectionPageMeta {
  jobRunsPartial?: boolean
  limit: number
  next: string
  complete: boolean
  truncated: boolean
  filterScope: 'page' | 'collection'
}

export interface CollectionResult<T> {
  items: T[]
  page: CollectionPageMeta
  coverage: DashboardCoverage | null
  generation?: string
  collectedAt?: string
  snapshotRenewed?: boolean
}

export interface ResourceListQuery extends PageQuery {
  /** Ephemeral client-only UX correlation; never serialized into the request. */
  uxInteractionId?: string
  /** Speculative shell reads do not create a visible-row timing sample. */
  skipUXTiming?: boolean
  /** Schedules only an automatic next-page fetch behind visible LIST work. */
  prefetch?: boolean
  /** Internal scheduler intent; unrelated background reads reserve more capacity for visible work. */
  priority?: 'likely-next' | 'unrelated'
  namespaces?: string[]
  kinds?: string[]
  statuses?: string[]
  sort?: string
  order?: 'asc' | 'desc'
  workload?: string
  node?: string
  restarts?: 'any' | 'gt0' | 'gte3' | 'gte10'
  problematic?: boolean
  latestJobRuns?: boolean
  objectKind?: string
  objectUid?: string
  reason?: string
  addressType?: string
  labelSelector?: string
  fieldSelector?: string
}

export interface ResourceMetadata {
  namespace: string
  name: string
  uid: string
  resourceVersion: string
  creationTimestamp: string
  labels: Record<string, string>
}

export interface Condition {
  type: string
  status: 'True' | 'False' | 'Unknown' | string
  reason: string | null
  message: string | null
  lastTransitionTime: string | null
}

export interface ContainerPort {
  name: string | null
  containerPort: number
  protocol: string
}

export interface ResourceBudget {
  cpuRequestMillicores: number | null
  cpuLimitMillicores: number | null
  memoryRequestBytes: number | null
  memoryLimitBytes: number | null
}

export interface EnvironmentSource {
  kind: 'Secret' | 'ConfigMap' | 'Field' | 'Resource'
  name: string
  key?: string
  prefix?: string
  optional: boolean
}

export interface EnvironmentVariable {
  name: string
  value: string | null
  source?: EnvironmentSource
}

export interface ContainerSpec {
  resources?: ResourceBudget
  environment?: EnvironmentVariable[]
  envFrom?: EnvironmentSource[]
  name: string
  image: string
  ports: ContainerPort[]
}

export type WorkloadStatus = 'Healthy' | 'Progressing' | 'Degraded' | 'Suspended' | 'Completed' | 'Failed' | 'Unknown'

export interface Workload {
  owner?: ResourceOwner
  resources?: ResourceBudget
  namespace: string
  kind: 'Deployment' | 'StatefulSet' | 'DaemonSet' | 'Job' | 'CronJob' | 'ReplicaSet'
  name: string
  uid?: string
  ready: number | null
  desired: number | null
  available: number | null
  updated: number | null
  status: WorkloadStatus
  ageSeconds: number
  configMapRefs?: ConfigRef[]
  secretRefs?: ConfigRef[]
}

export interface WorkloadDetail {
  resources?: ResourceBudget
  configMaps?: string[]
  secrets?: string[]
  metadata: ResourceMetadata
  kind: Workload['kind']
  ready: number | null
  desired: number | null
  available: number | null
  updated: number | null
  status: WorkloadStatus
  selector: Record<string, string> | null
  restartAt: string | null
  conditions: Condition[]
  containers: ContainerSpec[]
  related: ResourceRef[]
  podHistory?: PodHistoryEntry[]
}

export interface ReadyCount {
  current: number
  desired: number
}

export interface ResourceOwner {
  kind: string
  name: string
}

export interface ConfigRef {
  name: string
  optional: boolean
  kind: 'Env' | 'EnvFrom' | 'Volume' | 'Projected' | 'ImagePullSecret'
}

export interface ContainerProbe {
  liveness: boolean
  readiness: boolean
  startup: boolean
}

export interface Pod {
  uid?: string
  containerCount?: number
  containers?: PodContainerSummary[]
  containerResources?: Record<string, ResourceBudget>
  resources?: ResourceBudget
  configMaps?: string[]
  secrets?: string[]
  configMapRefs?: ConfigRef[]
  secretRefs?: ConfigRef[]
  portNames?: string[]
  containerProbes?: Record<string, ContainerProbe>
  namespace: string
  name: string
  status: 'Running' | 'Pending' | 'Succeeded' | 'Failed' | 'Unknown'
  ready: ReadyCount
  restarts: number
  node: string | null
  ip: string | null
  owner: ResourceOwner | null
  ageSeconds: number
  problematic: boolean
  starting?: boolean
  terminating?: boolean
}

export interface PodContainerSummary {
  name: string
  type: ContainerType
  state: 'waiting' | 'running' | 'terminated' | 'unknown'
  status: 'running' | 'problem' | 'starting' | 'inactive'
  reason: string | null
}

export interface PodContainer {
  spec: ContainerSpec
  type: ContainerType
  ready: boolean | null
  restartCount: number
  state: 'waiting' | 'running' | 'terminated' | 'unknown'
  reason: string | null
}

export interface PodDetail {
  metadata: ResourceMetadata
  summary: Pod
  conditions: Condition[]
  containers: PodContainer[]
  initContainers: PodContainer[]
  ephemeralContainers: PodContainer[]
  relatedEvents: ResourceRef[]
  podHistory?: PodHistoryEntry[]
}

export interface PodHistoryEntry {
  objectKind?: 'Pod' | 'Deployment'
  id: string
  podUid: string
  podName: string
  kind: 'restart' | 'status' | 'event'
  occurredAt: string
  observedAt: string
  container?: string
  reason?: string
  message?: string
  eventType?: string
  count: number
  exitCode?: number
}

export interface PodHistoryPage {
  items: PodHistoryEntry[]
  next?: string
}

export interface EventResource {
	name?: string
  uid?: string
  objectAPIVersion?: string
  objectNamespace?: string
  objectUid?: string
  timestamp: string | null
  namespace: string
  objectKind: string
  objectName: string
  reason: string
  message: string
  count: number
  source: string | null
  type: 'Normal' | 'Warning' | 'Unknown'
}

export interface TypedValue {
  type: 'number' | 'name'
  value: number | string
}

export interface ServicePort {
  name: string | null
  protocol: string
  port: number
  targetPort: TypedValue
  nodePort: number | null
  appProtocol: string | null
}

export interface ServiceResource {
  namespace: string
  name: string
  uid?: string
  /** metadata.creationTimestamp; Age is derived from it when rendered. */
  createdAt?: string
  type: string
  clusterIPs: string[]
  /** spec.clusterIP is "None": there is no virtual IP. */
  headless?: boolean
  externalName?: string
  externalIPs?: string[]
  loadBalancerAddresses?: string[]
  ports: ServicePort[]
  selector: Record<string, string> | null
  externalEndpoints: Array<{ address: string; port: number; protocol: string }>
}

export interface ServiceDetail {
  metadata: ResourceMetadata
  summary: ServiceResource
  sessionAffinity: string
  externalTrafficPolicy: string | null
  ipFamilies: string[]
  healthCheckNodePort: number | null
}

export interface IngressBackend {
  serviceName: string
  servicePort: TypedValue
}

export interface IngressPath {
  host: string
  path: string
  pathType: string
  backend: IngressBackend
}

export interface IngressResource {
  namespace: string
  name: string
  uid?: string
  createdAt?: string
  className: string | null
  /** The class came from the legacy kubernetes.io/ingress.class annotation. */
  classLegacy?: boolean
  addresses?: string[]
  hosts: string[]
  paths: IngressPath[]
  tlsHosts: string[]
}

export interface IngressDetail {
  metadata: ResourceMetadata
  summary: IngressResource
  defaultBackend: IngressBackend | null
  loadBalancerAddresses: string[]
}

export interface EndpointSliceResource {
  namespace: string
  name: string
  uid?: string
  createdAt?: string
  addressType: 'IPv4' | 'IPv6' | 'FQDN' | 'Unknown'
  ports: Array<{ name: string | null; protocol: string | null; port: number | null; appProtocol: string | null }>
  endpoints: Array<{
    addresses: string[]
    hostname: string | null
    nodeName: string | null
    zone: string | null
    conditions: { ready: boolean | null; serving: boolean | null; terminating: boolean | null }
    targetRef: ResourceRef | null
  }>
}

export interface EndpointSliceDetail {
  metadata: ResourceMetadata
  summary: EndpointSliceResource
}

export interface ConfigMapResource {
  namespace: string
  name: string
  uid: string
  creationTimestamp: string
}

export interface ConfigMapDetail {
  metadata: ResourceMetadata
  entries: Array<{ key: string; field?: 'data' | 'binaryData'; encoding: 'utf-8' | 'base64'; value: string; truncated: boolean }>
  totalBytes: number
  truncated: boolean
}

export interface SecretMetadata {
  apiVersion: 'v1'
  kind: 'Secret'
  metadata: {
    name: string
    namespace: string
    uid: string
    creationTimestamp: string
    deletionTimestamp?: string
  }
}

export interface NodeSummary {
  name: string
  status: string
  ready: boolean
  roles: string[]
  kubeletVersion: string
  internalIP: string | null
  ageSeconds: number
}

export interface NodeTaint {
  key: string
  value: string
  effect: string
}

export interface NodeDetail {
  metadata: ResourceMetadata
  status: string
  ready: boolean
  roles: string[]
  kubeletVersion: string
  internalIP: string | null
  conditions: Condition[]
  capacity: Record<string, string> | null
  allocatable: Record<string, string> | null
  taints: NodeTaint[]
  truncated: boolean
}

export interface Lease {
  namespace: string
  name: string
  holderName: string
  durationSeconds: number
  renewTime: string | null
  ageSeconds: number
}

export interface LeaseDetail {
  metadata: ResourceMetadata
  holderName: string
  durationSeconds: number
  renewTime: string | null
  acquireTime: string | null
}

export interface VolumeClaimRef {
  namespace: string
  name: string
}

export interface PersistentVolume {
  name: string
  status: string
  capacity: string
  accessModes: string[]
  reclaimPolicy: string
  storageClass: string
  claim: VolumeClaimRef | null
  ageSeconds: number
}

export interface PersistentVolumeDetail {
  metadata: ResourceMetadata
  status: string
  capacity: Record<string, string> | null
  accessModes: string[]
  reclaimPolicy: string
  storageClass: string
  volumeMode: string
  claim: VolumeClaimRef | null
  reason: string | null
  message: string | null
  omitted: string[]
}

export interface PersistentVolumeClaim {
  namespace: string
  name: string
  uid?: string
  status: string
  volumeName: string
  capacity: string | null
  accessModes: string[]
  storageClass: string | null
  ageSeconds: number
}

export interface PersistentVolumeClaimDetail {
  metadata: ResourceMetadata
  status: string
  volumeName: string
  capacity: Record<string, string> | null
  accessModes: string[]
  storageClass: string | null
  volumeMode: string
  conditions: Condition[]
  truncated: boolean
}

export interface StorageClass {
  name: string
  provisioner: string
  default: boolean
  reclaimPolicy: string
  volumeBindingMode: string
  allowVolumeExpansion: boolean
  ageSeconds: number
}

export interface StorageClassDetail {
  metadata: ResourceMetadata
  provisioner: string
  default: boolean
  reclaimPolicy: string
  volumeBindingMode: string
  allowVolumeExpansion: boolean
  omitted: string[]
}

export interface CSIDriver {
  name: string
  attachRequired: boolean
  podInfoOnMount: boolean
  storageCapacity: boolean
  ageSeconds: number
}

export interface CSIDriverDetail {
  metadata: ResourceMetadata
  attachRequired: boolean
  podInfoOnMount: boolean
  storageCapacity: boolean
  fsGroupPolicy: string
}

export interface CSINode {
  name: string
  driverCount: number
  ageSeconds: number
}

export interface CSINodeDriver {
  name: string
  nodeID: string
  topologyKeys: string[]
}

export interface CSINodeDetail {
  metadata: ResourceMetadata
  driverCount: number
  drivers: CSINodeDriver[]
  truncated: boolean
}

export interface VolumeAttachment {
  name: string
  nodeName: string
  attacher: string
  volumeName: string
  attached: boolean
  ageSeconds: number
}

export interface VolumeAttachmentDetail {
  metadata: ResourceMetadata
  nodeName: string
  attacher: string
  volumeName: string
  persistentVolumeName: string
  attached: boolean
  omitted: string[]
}

export interface NamespaceObjectDetail {
  metadata: ResourceMetadata
  status: string
  conditions: Condition[]
}

export interface ServiceAccount {
  namespace: string
  name: string
  uid: string
  ageSeconds: number
}

export interface ResourceQuota {
  namespace: string
  name: string
  hard: Record<string, string> | null
  used: Record<string, string> | null
  truncated: boolean
}

export interface LimitRangeItem {
  type: string
  max: Record<string, string> | null
  min: Record<string, string> | null
  default: Record<string, string> | null
  defaultRequest: Record<string, string> | null
  maxLimitRequestRatio: Record<string, string> | null
}

export interface LimitRange {
  namespace: string
  name: string
  uid: string
  items: LimitRangeItem[]
  truncated: boolean
}

export interface HPAResourceTarget {
  resource: 'cpu' | 'memory'
  container?: string
  utilization: number | null
  averageValue: number | null
}

export interface HorizontalPodAutoscaler {
  resourceTargets?: HPAResourceTarget[]
  namespace: string
  name: string
  uid?: string
  targetKind: string
  targetName: string
  minReplicas: number | null
  maxReplicas: number
  currentReplicas: number
  desiredReplicas: number
  conditions: Condition[]
  metricNames: string[]
  truncated: boolean
  ageSeconds: number
}

export interface RBACRule {
  apiGroups: string[]
  resources: string[]
  verbs: string[]
}

export interface RBACSubject {
  kind: string
  name: string
  namespace?: string
}

export interface Role {
  namespace: string
  name: string
  uid?: string
  ruleCount: number
  ageSeconds: number
}

export interface RoleDetail {
  metadata: ResourceMetadata
  ruleCount: number
  rules: RBACRule[]
  truncated: boolean
}

export interface Binding {
  namespace: string
  name: string
  uid?: string
  roleRefKind: string
  roleRefName: string
  subjects: RBACSubject[]
  truncated: boolean
  ageSeconds: number
}

export interface CRDVersion {
  name: string
  served: boolean
  storage: boolean
}

export interface CustomResourceDefinition {
  name: string
  uid?: string
  group: string
  kind: string
  scope: string
  versions: CRDVersion[]
  conditions: Condition[]
  truncated: boolean
  ageSeconds: number
}

export interface PriorityClass {
  name: string
  value: number
  globalDefault: boolean
  preemptionPolicy: string | null
  ageSeconds: number
}

export interface RuntimeClass {
  name: string
  handler: string
  overhead: Record<string, string> | null
  ageSeconds: number
}

export interface WebhookRule {
  name: string
  failurePolicy: string | null
  rules: RBACRule[]
  truncated: boolean
}

export interface WebhookConfiguration {
  name: string
  webhookCount: number
  webhooks: WebhookRule[]
  truncated: boolean
  ageSeconds: number
}

export interface IngressClass {
  name: string
  uid?: string
  controller: string
  default: boolean
  parameters: string | null
  ageSeconds: number
}

export interface NetworkPolicy {
  namespace: string
  name: string
  uid?: string
  podSelector: string
  policyTypes: string[]
  ruleSummary: string[]
  ageSeconds: number
}

export interface EndpointEntry { address: string; port?: number; protocol?: string; ready: boolean }

export interface Endpoints {
  namespace: string
  name: string
  uid?: string
  createdAt?: string
  /** address:port pairs with availability, bounded by the server. */
  endpoints?: EndpointEntry[]
  readyCount: number
  notReadyCount: number
  ports: string[]
  truncated: boolean
  ageSeconds: number
}

export interface PodDisruptionBudget {
  namespace: string
  name: string
  minAvailable: { isInt: boolean; int: number; string: string } | null
  maxUnavailable: { isInt: boolean; int: number; string: string } | null
  currentHealthy: number
  desiredHealthy: number
  disruptionsAllowed: number
  expectedPods: number
  selector: Record<string, string> | null
  ageSeconds: number
}

export interface LogLine {
  timestamp: string | null
  text: string
  truncated: boolean
}

export interface LogRead {
  container: string
  previous: boolean
  lines: LogLine[]
  truncated: boolean
}

export interface LogQuery {
  container: string
  previous?: boolean
  timestamps?: boolean
  tailLines?: number
  since?: string
}

export type SavedFilterCollection = 'workloads' | 'pods' | 'events' | 'logs'

export interface SavedFilter {
  id: string
  name: string
  query: Record<string, unknown>
}

export interface SavedFilterSet {
  version: 1
  items: SavedFilter[]
}

export interface SavedPortForward {
  clusterProfileId: number
  context: string
  namespace: string
  kind: 'Pod' | 'Service'
  name: string
  remotePort: number
  localPort: number
}

export interface Preferences {
  portForwards?: SavedPortForward[]
  customViews?: CustomViewContext[]
  version: 1
  ui: { language: 'en' | 'pt-BR'; contextColors?: Array<{ clusterProfileId: number; context: string; color: string }> }
  logs: { wrap: boolean; timestamps: boolean; tailLines: number }
  dashboard: { logScanWindow: '15m' | '30m' | '1h' | '4h'; sectionOrder: string[]; hiddenSections: string[] }
  filters: Record<SavedFilterCollection, SavedFilterSet>
  favorites?: FavoriteSet
  shell?: ShellPreferences
  columns?: ColumnPreferences
  recent?: RecentSet
}

export interface DynamicResource {
  group: string
  version: string
  resource: string
  kind: string
  namespaced: boolean
  shortNames?: string[]
  /** The version the API server prefers for its group. Presentation only. */
  preferred?: boolean
}
export interface CustomViewContext { clusterProfileId: number; context: string; cluster: string; items: DynamicResource[] }
export interface DiscoveryFailure { groupVersion: string; code: string; message: string }
/**
 * The cached API catalog. It always says how old it is: `syncedAt` is the last
 * successful sync, `fresh` is true only inside the freshness window, `syncing`
 * means a refresh is running, and `origin` says where the data came from.
 * Every field after `truncated` is optional so an older backend still parses.
 */
export interface ResourceDiscovery {
  resources: DynamicResource[]
  failures: DiscoveryFailure[]
  truncated: boolean
  syncedAt?: string | null
  fresh?: boolean
  syncing?: boolean
  origin?: 'memory' | 'disk' | 'none'
  source?: 'aggregated' | 'legacy'
  added?: number
  removed?: number
  lastError?: DiscoveryFailure
}
export interface DynamicColumn { name: string; type: string; format?: string; priority?: number }
export interface DynamicRow {
  name: string; namespace?: string; kind: string; uid?: string; resourceVersion?: string; createdAt?: string; ageSeconds: number
  columns: DynamicColumn[]; cells: string[]; truncated?: boolean
}

export interface ShellPreferences {
  sidebarCompact: boolean
  collapsedGroups: string[]
}

export interface ColumnPreferences {
  hidden: Record<string, string[]>
  order?: Record<string, string[]>
}

export interface RecentSet {
  version: 1
  items: Array<{ kind: string; namespace?: string; name: string; recordedAt: string }>
}

export type FavoriteKind =
  | 'pod'
  | 'deployment'
  | 'statefulset'
  | 'daemonset'
  | 'job'
  | 'cronjob'
  | 'service'
  | 'ingress'
  | 'endpointslice'
  | 'configmap'
  | 'secret'
  | 'node'
  | 'persistentvolume'
  | 'storageclass'
  | 'ingressclass'
  | 'priorityclass'
  | 'runtimeclass'
  | 'customresourcedefinition'

export interface FavoriteItem {
  id: string
  kind: FavoriteKind
  namespace?: string
  name: string
}

export interface FavoriteSet {
  version: 1
  items: FavoriteItem[]
}

export interface YAMLDiffLine {
  kind: 'same' | 'added' | 'removed'
  text: string
}

export interface YAMLDiff {
  absent: boolean
  truncated: boolean
  lines: YAMLDiffLine[]
}

export type ActionWorkloadKind = 'Deployment' | 'StatefulSet' | 'DaemonSet' | 'Job' | 'CronJob' | 'ReplicaSet'

export interface ActionTarget {
  clusterProfileId: number
  context: string
  namespace: string
  kind: ActionWorkloadKind | 'Pod' | 'Service' | 'Secret' | 'ConfigMap'
  name: string
}

export interface ConfirmedAction {
  confirmed: true
  target: ActionTarget
  expectedGeneration: string
}

export interface RestartActionRequest extends ConfirmedAction {
  action: 'restart'
  consequenceCode: 'RECREATE_WORKLOAD_PODS'
  expectedResourceVersion: string
}

export interface DeploymentRollbackPlan {
  uid: string
  resourceVersion: string
  currentRevision: number
  previousRevision: number
  images: Array<{ container: string; init: boolean; current: string; previous: string }>
  currentConfigMaps: string[]
  previousConfigMaps: string[]
  otherDifferences: string[]
  settings?: Array<{ field: string; current: string; previous: string }>
  generation: string
  reviewToken: string
  blocked?: 'paused' | 'pendingRevision'
}

export interface DeploymentRollbackRequest extends ConfirmedAction {
  action: 'rollbackDeployment'
  consequenceCode: 'ROLLBACK_DEPLOYMENT_IMAGES'
  reviewToken: string
}

export interface ScaleActionRequest extends ConfirmedAction {
  replicas: number
  action: 'scale'
  consequenceCode: 'CHANGE_REPLICA_COUNT'
  expectedResourceVersion: string
}

export interface DeleteConfirmationFields {
  /** "I understand the consequences of this action" (reinforced deletes). */
  acknowledged?: boolean
  /** Exactly DELETE (reinforced deletes). */
  typedConfirmation?: string
}

export interface PodDeleteActionRequest extends ConfirmedAction, DeleteConfirmationFields {
  action: 'deletePod'
  consequenceCode: 'DELETE_POD'
  expectedUid: string
  expectedResourceVersion: string
}

export interface WorkloadDeleteActionRequest extends ConfirmedAction, DeleteConfirmationFields {
  action: 'deleteWorkload'
  consequenceCode: 'DELETE_RESOURCE'
  expectedUid: string
  expectedResourceVersion: string
}

export interface ResourceDeleteRequest extends ConfirmedAction, DeleteConfirmationFields {
  action: 'deleteResource'
  consequenceCode: 'DELETE_RESOURCE'
  expectedUid: string
  expectedResourceVersion: string
}

export interface CronJobSuspendActionRequest extends ConfirmedAction {
  suspend: boolean
  action: 'updateCronJobSuspend'
  consequenceCode: 'SUSPEND_CRONJOB' | 'RESUME_CRONJOB'
  expectedResourceVersion: string
}

export interface CronJobTriggerActionRequest extends ConfirmedAction {
  action: 'triggerCronJob'
  consequenceCode: 'CREATE_JOB_FROM_CRONJOB'
}

export interface PortForwardCreateRequest extends ConfirmedAction {
  remotePort: number
  localPort: number | null
  action: 'portForward'
  consequenceCode: 'EXPOSE_POD_PORT_LOCALLY' | 'EXPOSE_SERVICE_PORT_LOCALLY'
}

export interface ExecInit extends ConfirmedAction {
  container: string
  command: string[]
  tty: boolean
  stdin: boolean
  action: 'exec'
  consequenceCode: 'OPEN_INTERACTIVE_PROCESS'
}

export interface ActionAccepted {
  accepted: true
  action: string
  target: ActionTarget
  generation: string
  resourceVersion: string | null
  replicas?: number
}

export interface PortForward {
  sourceKind?: 'Pod' | 'Service'
  sourceName?: string
  sourcePort?: number
  id: string
  clusterProfileId: number
  context: string
  generation: string
  namespace: string
  pod: string
  remotePort: number
  localAddress: '127.0.0.1'
  localPort: number
  status: 'active' | 'closed' | 'expired' | 'podGone' | 'failed'
  createdAt: string
  expiresAt: string
  endedAt: string | null
  endReason: string | null
}

export interface ExecTicket {
  sessionId: string
  websocketUrl: string
  protocols: string[]
  expiresAt: string
}
export interface GatewayResource {
 name: string
 namespace: string
 uid: string
 resourceVersion: string
 apiVersion: string
 kind: string
 status: string
 className: string
 controllerName?: string
 hosts: string[]
 addresses: string[]
 listeners: number
 rules: number
 ageSeconds: number
 conditions: Array<{type: string; status: string; reason: string | null; message: string | null; lastTransitionTime: string | null}>
 related: ResourceRef[]
}
export interface HelmRelease {
 name: string
 namespace: string
 driver: 'secrets' | 'configmaps'
 status: string
 revision: number
 storageName: string
 uid: string
 resourceVersion: string
 ageSeconds: number
 chart?: string
 appVersion?: string
 updatedAt?: string
 related: ResourceRef[]
 history?: Array<{revision: number; status: string; updatedAt: string}>
}
export interface HelmDocument {
 document: string
 format: 'values' | 'manifest'
 revision: number
 uid: string
 resourceVersion: string
}
export interface HelmMutation {
 expectedGeneration: string
 expectedRevision: number
 expectedUid: string
 expectedResourceVersion: string
 confirmed: boolean
 action: 'values' | 'rollback'
 values?: string
 revision?: number
}

// AI investigation settings (5E). The credential state never reveals the key.
export type AICredentialState = 'Unavailable' | 'SessionOnly' | 'Configured'
export interface AIConsent {
 provider: string
 policyVersion: string
 acceptedAt: string
}
export interface AISettingsStatus {
 enabled: boolean
 consent: AIConsent | null
 credentialState: AICredentialState
 pendingRemovals: number
}
export interface AICredentialResult {
 state: AICredentialState
 removalPending: boolean
}

// AI analysis preview and result (5D/5F). The preview is alias-only; the result
// separates local observations from AI inference and read-only recommendations.
export interface AIPreviewReport {
 preview: { findings: Array<{ rule: string; domain: string; subjectAlias: string; code: string; certainty: string; impact: string }> }
 sha256: string
 estimatedTokens: number
 shared: string[]
 notIncluded: string[]
}
export interface AIAnalysisEnvelope {
 observed: string[]
 inference: string[]
 hypotheses: string[]
 recommendations: string[]
 confidence: string
 limitations: string[]
}
export interface AIAnalysisResult {
 envelope: AIAnalysisEnvelope
 promptTokens: number
 outputTokens: number
}
export interface AIAnalysisConsent {
 provider: string
 policyVersion: string
 payloadSha256: string
 accepted: boolean
}

// Image vulnerability scanning (trivy-operator). Only fixable HIGH/CRITICAL CVEs
// are surfaced. state distinguishes coverage (notCollected/denied) from an
// authoritative zero (available with no findings).
export interface ImageVulnerability {
  id: string
  resource: string
  installedVersion: string
  fixedVersion: string
  severity: 'HIGH' | 'CRITICAL'
  title: string
  primaryLink: string
  score: number
}
export interface ImageVulnerabilityReport {
  namespace: string
  resourceKind: string
  resourceName: string
  containerName: string
  image: string
  registry: string
  high: number
  critical: number
  vulnerabilities: ImageVulnerability[]
  truncated: boolean
}
export type ImageVulnerabilityState = 'available' | 'notCollected' | 'denied'
export interface ImageVulnerabilityResult {
  state: ImageVulnerabilityState
  reports: ImageVulnerabilityReport[]
  deniedNamespaces: string[]
}

/** The confirmation level the server enforces: 1 is standard, 2 adds typing DELETE. */
export type DeleteRiskLevel = 1 | 2
export type DeleteProblem = 'NOT_FOUND' | 'NOT_DELETABLE' | 'NOT_IN_CATALOG' | 'ALREADY_TERMINATING' | 'REPLACED'

export interface BulkDeleteItemRequest {
  /** A registered collection ("pods") or "dynamic:group:version:resource:n|c". */
  collection: string
  namespace?: string
  name: string
  /** The identity that was selected. Sent as a precondition so a recreated object is never deleted. */
  uid?: string
}

export interface BulkDeleteTarget { clusterProfileId: number; context: string }

export interface BulkDeletePreviewItem {
  collection: string
  kind: string
  namespace?: string
  name: string
  uid?: string
  risk: DeleteRiskLevel
  riskReason: string
  problem?: DeleteProblem
  terminating: boolean
  finalizers: string[]
  permission: 'allowed' | 'denied' | 'unknown'
}

export interface BulkDeleteWarning { code: string; message: string; kinds: string[] }

export interface BulkDeletePreview {
  generation: string
  context: string
  cluster: string
  level: DeleteRiskLevel
  confirmWord?: string
  namespaces: string[]
  kinds: string[]
  items: BulkDeletePreviewItem[]
  warnings: BulkDeleteWarning[]
}

export type BulkDeleteStatus =
  | 'pending' | 'deleting' | 'accepted' | 'deleted' | 'terminating' | 'recreated'
  | 'already_terminating' | 'not_found' | 'conflict' | 'forbidden' | 'not_deletable' | 'failed' | 'canceled'

export interface BulkDeleteResult {
  collection: string
  kind: string
  namespace?: string
  name: string
  status: BulkDeleteStatus
  code?: string
  message?: string
  finalizers?: string[]
}

export interface BulkDeleteOperation {
  id: string
  state: 'running' | 'completed' | 'canceled'
  generation: string
  level: DeleteRiskLevel
  total: number
  done: number
  succeeded: number
  failed: number
  skipped: number
  results: BulkDeleteResult[]
  startedAt: string
  finishedAt: string | null
  replayed?: boolean
}

export interface BulkDeleteStartRequest {
  expectedGeneration: string
  action: 'bulkDelete'
  confirmed: true
  acknowledged: boolean
  typedConfirmation: string
  target: BulkDeleteTarget
  items: BulkDeleteItemRequest[]
}
