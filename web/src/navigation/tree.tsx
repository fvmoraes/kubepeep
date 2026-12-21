import {
  Anchor,
  ArrowLeftRight,
  Boxes,
  Braces,
  CalendarClock,
  Container,
  Database,
  FileCog,
  FileText,
  Gauge,
  Globe,
  HardDrive,
  KeyRound,
  Layers,
  LayoutDashboard,
  Lock,
  Network,
  Package,
  Plus,
  Rocket,
  Ruler,
  ScrollText,
  Server,
  Settings,
  ShieldAlert,
  Ship,
  ShieldCheck,
  Split,
  Timer,
  TrendingUp,
  Users,
  Waypoints,
  type LucideIcon,
} from 'lucide-react'

export interface NavItem {
  id: string
  label: string
  /** Route path. Undefined = not implemented yet (rendered disabled). */
  path?: string
  icon: LucideIcon
  /** Short tooltip text for the compact sidebar. */
  tip?: string
  /** Extra search terms for the command palette. */
  keywords?: string[]
}

export interface NavGroup {
  id: string
  label: string
  items: NavItem[]
}

/**
 * Single source of truth for the Kubernetes navigation tree.
 * Items without a path are prepared for future backend support and render
 * as disabled entries with a "coming soon" tooltip.
 */
export const navGroups: NavGroup[] = [
  {
    id: 'cluster',
    label: 'Cluster',
    items: [
      { id: 'overview', label: 'Overview', path: '/', icon: LayoutDashboard, tip: 'Overview', keywords: ['dashboard', 'health'] },
      { id: 'nodes', label: 'Nodes', path: '/nodes', icon: Server, tip: 'Nodes' },
      { id: 'events', label: 'Events', path: '/events', icon: FileText, tip: 'Events', keywords: ['warning', 'reason'] },
      { id: 'namespaces', label: 'Namespaces', path: '/namespaces', icon: Boxes, tip: 'Namespaces', keywords: ['scope'] },
      { id: 'leases', label: 'Leases', path: '/leases', icon: Timer, tip: 'Leases' },
    ],
  },
  {
    id: 'workloads',
    label: 'Workloads',
    items: [
      { id: 'workloads-overview', label: 'Overview', path: '/workloads', icon: Gauge, tip: 'Workloads' },
      { id: 'deployments', label: 'Deployments', path: '/workloads/kind/deployments', icon: Rocket, tip: 'Deployments' },
      { id: 'pods', label: 'Pods', path: '/pods', icon: Container, tip: 'Pods' },
      { id: 'replicasets', label: 'ReplicaSets', path: '/workloads/kind/replicasets', icon: Layers, tip: 'ReplicaSets' },
      { id: 'daemonsets', label: 'DaemonSets', path: '/workloads/kind/daemonsets', icon: Boxes, tip: 'DaemonSets' },
      { id: 'statefulsets', label: 'StatefulSets', path: '/workloads/kind/statefulsets', icon: Database, tip: 'StatefulSets' },
      { id: 'jobs', label: 'Jobs', path: '/workloads/kind/jobs', icon: Package, tip: 'Jobs' },
      { id: 'cronjobs', label: 'CronJobs', path: '/workloads/kind/cronjobs', icon: CalendarClock, tip: 'CronJobs' },
    ],
  },
  {
    id: 'helm',
    label: 'Helm',
    items: [
      { id: 'helm-releases', label: 'Releases', path: '/helm/releases/secrets', icon: Ship, tip: 'Helm Releases' },
    ],
  },
  {
    id: 'network',
    label: 'Network',
    items: [
      { id: 'services', label: 'Services', path: '/network/services', icon: Network, tip: 'Services' },
      { id: 'endpoints', label: 'Endpoints', path: '/network/endpoints', icon: ArrowLeftRight, tip: 'Endpoints' },
      { id: 'endpoint-slices', label: 'EndpointSlices', path: '/network/endpoint-slices', icon: Split, tip: 'EndpointSlices' },
      { id: 'ingresses', label: 'Ingresses', path: '/network/ingresses', icon: Globe, tip: 'Ingresses' },
      { id: 'ingress-classes', label: 'IngressClasses', path: '/network/ingress-classes', icon: Waypoints, tip: 'IngressClasses' },
      { id: 'network-policies', label: 'NetworkPolicies', path: '/network/network-policies', icon: Braces, tip: 'NetworkPolicies' },
      { id: 'gateway-api', label: 'Gateway API', path: '/network/gateway-api/gateways', icon: Anchor, tip: 'Gateway API' },
      { id: 'port-forwarding', label: 'Port Forwarding', path: '/network/port-forwards', icon: ArrowLeftRight, tip: 'Port Forwarding' },
    ],
  },
  {
    id: 'configuration',
    label: 'Configuration',
    items: [
      { id: 'configmaps', label: 'ConfigMaps', path: '/config/configmaps', icon: Braces, tip: 'ConfigMaps' },
      { id: 'secrets', label: 'Secrets', path: '/config/secrets', icon: Lock, tip: 'Secrets' },
      { id: 'resource-quotas', label: 'ResourceQuotas', path: '/configuration/resource-quotas', icon: Gauge, tip: 'ResourceQuotas' },
      { id: 'limit-ranges', label: 'LimitRanges', path: '/configuration/limit-ranges', icon: Ruler, tip: 'LimitRanges' },
      { id: 'hpa', label: 'HorizontalPodAutoscalers', path: '/configuration/hpas', icon: TrendingUp, tip: 'Horizontal Pod Autoscalers' },
      { id: 'pdb', label: 'PodDisruptionBudgets', path: '/configuration/pdbs', icon: ShieldCheck, tip: 'Pod Disruption Budgets' },
    ],
  },
  {
    id: 'custom-resources',
    label: 'Custom Resources',
    items: [
      { id: 'custom-resources-add', label: 'Add Custom Resource', path: '/custom-resources?add=1', icon: Plus, tip: 'Add a resource view for this context', keywords: ['CRD', 'dynamic', 'custom', 'resources'] },
    ],
  },
  {
    id: 'storage',
    label: 'Storage',
    items: [
      { id: 'pv', label: 'PersistentVolumes', path: '/storage/persistent-volumes', icon: HardDrive, tip: 'Persistent Volumes' },
      { id: 'pvc', label: 'PersistentVolumeClaims', path: '/storage/persistent-volume-claims', icon: HardDrive, tip: 'Persistent Volume Claims' },
      { id: 'volume-attachments', label: 'VolumeAttachments', path: '/storage/volume-attachments', icon: HardDrive, tip: 'Volume Attachments' },
      { id: 'storage-classes', label: 'StorageClasses', path: '/storage/storage-classes', icon: HardDrive, tip: 'Storage Classes' },
      { id: 'csi-nodes', label: 'CSINodes', path: '/storage/csi-nodes', icon: HardDrive, tip: 'CSI Nodes' },
      { id: 'csi-drivers', label: 'CSIDrivers', path: '/storage/csi-drivers', icon: HardDrive, tip: 'CSI Drivers' },
    ],
  },
  {
    id: 'access-control',
    label: 'Access Control',
    items: [
      { id: 'service-accounts', label: 'ServiceAccounts', path: '/service-accounts', icon: Users, tip: 'Service Accounts' },
      { id: 'roles', label: 'Roles', path: '/access/roles', icon: KeyRound, tip: 'Roles' },
      { id: 'role-bindings', label: 'RoleBindings', path: '/access/role-bindings', icon: KeyRound, tip: 'Role Bindings' },
      { id: 'cluster-roles', label: 'ClusterRoles', path: '/access/cluster-roles', icon: KeyRound, tip: 'Cluster Roles' },
      { id: 'cluster-role-bindings', label: 'ClusterRoleBindings', path: '/access/cluster-role-bindings', icon: KeyRound, tip: 'Cluster Role Bindings' },
      { id: 'permissions', label: 'Permissions', path: '/permissions', icon: ShieldCheck, tip: 'Permissions', keywords: ['rbac', 'authorization'] },
    ],
  },
  {
    id: 'security',
    label: 'Security',
    items: [
      { id: 'cves', label: 'CVEs', path: '/security/cves', icon: ShieldAlert, tip: 'Image CVEs', keywords: ['vulnerability', 'cve', 'trivy', 'image', 'security'] },
    ],
  },
  {
    id: 'observability',
    label: 'Observability',
    items: [
      { id: 'logs', label: 'Logs', path: '/logs', icon: ScrollText, tip: 'Logs' },
    ],
  },
  {
    id: 'administration',
    label: 'Administration',
    items: [
      { id: 'crds', label: 'CustomResourceDefinitions', path: '/administration/customresourcedefinitions', icon: FileCog, tip: 'CRDs' },
      { id: 'priority-classes', label: 'PriorityClasses', path: '/administration/priority-classes', icon: Layers, tip: 'Priority Classes' },
      { id: 'runtime-classes', label: 'RuntimeClasses', path: '/administration/runtime-classes', icon: Container, tip: 'Runtime Classes' },
      { id: 'admission-webhooks', label: 'Mutating Webhooks', path: '/administration/mutating-webhook-configurations', icon: FileCog, tip: 'Mutating Webhooks' },
      { id: 'validating-webhooks', label: 'Validating Webhooks', path: '/administration/validating-webhook-configurations', icon: FileCog, tip: 'Validating Webhooks' },
    ],
  },
]

/** Pinned at the bottom of the sidebar, outside the Kubernetes tree. */
export const settingsNavItem: NavItem = {
  id: 'settings',
  label: 'Settings',
  path: '/settings',
  icon: Settings,
  tip: 'Settings',
  keywords: ['preferences'],
}

export function activeNavItem(pathname: string): NavItem | undefined {
  const defaultRoutes: Record<string, string> = { '/network': '/network/services', '/config': '/config/configmaps', '/storage': '/storage/persistent-volumes', '/configuration': '/configuration/resource-quotas', '/administration': '/administration/customresourcedefinitions', '/security': '/security/cves' }
  const workloadDetail = pathname.match(/^\/workloads\/(deployments|statefulsets|daemonsets|replicasets|jobs|cronjobs)\//)
  const path = workloadDetail ? `/workloads/kind/${workloadDetail[1]}` : pathname.replace(/^\/workloads\/custom(?=\/|$)/, '/custom-resources').split('?')[0]
  const resolved = defaultRoutes[path] ?? path
  return [...navGroups.flatMap((group) => group.items), settingsNavItem]
    .filter((item) => { const target = item.path?.split('?')[0]; return target && (resolved === target || (target !== '/' && resolved.startsWith(`${target}/`))) })
    .sort((left, right) => right.path!.length - left.path!.length)[0]
}
