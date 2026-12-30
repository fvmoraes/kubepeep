import type { EndpointSliceResource, Endpoints, IngressClass, IngressResource, NetworkPolicy, ServiceResource } from '../../api/types'
import {
  ageSeconds, emptyValue, endpointLabels, ingressAddresses, ingressClass, ingressHosts, serviceIPs, servicePorts, sliceEndpointLabels,
} from '../../navigation/networkColumns'
import type { DataTableColumn } from '../ui'
import { ExpandableValues } from './ExpandableValues'
import { TableLink } from './TableLink'
import { age } from './format'

export type NetworkResourceTab = 'services' | 'endpoints' | 'ingresses' | 'ingress-classes' | 'endpoint-slices' | 'network-policies'
export type NetworkItem = ServiceResource | IngressResource | EndpointSliceResource | Endpoints | IngressClass | NetworkPolicy

/** The first-use layout of a network table; a saved user preference always wins. */
export interface NetworkLayout { order: string[]; visible: string[] }

const inNamespace = (item: NetworkItem) => 'namespace' in item ? item.namespace : ''
const createdOf = (item: NetworkItem): string | undefined => 'createdAt' in item ? item.createdAt : undefined
const ageOf = (item: NetworkItem) => ageSeconds(createdOf(item), 'ageSeconds' in item ? item.ageSeconds : undefined)

/**
 * Columns of the Network tables, in the order Kubernetes users expect:
 *
 *   Ingresses  Name, Class, Hosts, Address, Age
 *   Services   Name, Type, IP, Ports, Age
 *   Endpoints  Name, Endpoints, Age
 *
 * Namespace leads the row, like every other table, and starts visible only when
 * the view spans more than one namespace. Age is the time since creation.
 */
export function networkTableColumns({ tab, multiNamespace, open }: {
  tab: NetworkResourceTab
  multiNamespace: boolean
  open: (item: NetworkItem) => void
}): { columns: DataTableColumn<NetworkItem>[]; layout: NetworkLayout } {
  const namespace: DataTableColumn<NetworkItem> = { key: 'namespace', header: 'Namespace', cell: item => inNamespace(item) || emptyValue }
  const name: DataTableColumn<NetworkItem> = {
    key: 'name', header: 'Name',
    cell: item => <TableLink aria-label={`Open ${tab} ${item.name}${'namespace' in item ? ` in ${item.namespace}` : ''}`} onClick={() => open(item)} primary={item.name} />,
  }
  const ageColumn: DataTableColumn<NetworkItem> = { key: 'age', header: 'Age', width: '7%', value: ageOf, cell: item => age(ageOf(item)) }
  const layoutOf = (keys: string[]): NetworkLayout => {
    const ordered = ['namespace', ...keys]
    return { order: ordered, visible: multiNamespace ? ordered : keys }
  }

  switch (tab) {
    case 'ingresses': {
      const item = (row: NetworkItem) => row as IngressResource
      return {
        columns: [
          namespace, name,
          { key: 'class', header: 'Class', width: '13%', value: row => ingressClass(item(row)).label, cell: row => {
            const { label, legacy } = ingressClass(item(row))
            return legacy ? <span title="From the legacy kubernetes.io/ingress.class annotation">{label} <small>(legacy)</small></span> : label
          } },
          { key: 'hosts', header: 'Hosts', width: '28%', value: row => ingressHosts(item(row)).join(', '), cell: row => <ExpandableValues values={ingressHosts(item(row))} label={`All hosts of ${row.name}`} /> },
          { key: 'address', header: 'Address', width: '20%', value: row => ingressAddresses(item(row)).join(', ') || null, cell: row => <ExpandableValues values={ingressAddresses(item(row))} label={`All addresses of ${row.name}`} /> },
          ageColumn,
        ],
        layout: layoutOf(['name', 'class', 'hosts', 'address', 'age']),
      }
    }
    case 'services': {
      const item = (row: NetworkItem) => row as ServiceResource
      return {
        columns: [
          namespace, name,
          { key: 'type', header: 'Type', width: '11%', value: row => item(row).type, cell: row => item(row).type },
          { key: 'ip', header: 'IP', width: '20%', value: row => serviceIPs(item(row)).cluster.join(', ') || null, cell: row => {
            const { cluster, external } = serviceIPs(item(row))
            return <ExpandableValues values={cluster} secondary={external} label={`All IPs of ${row.name}`} />
          } },
          { key: 'ports', header: 'Ports', width: '22%', value: row => servicePorts(item(row)).join(', ') || null, cell: row => <ExpandableValues values={servicePorts(item(row))} label={`All ports of ${row.name}`} visible={3} /> },
          ageColumn,
        ],
        layout: layoutOf(['name', 'type', 'ip', 'ports', 'age']),
      }
    }
    case 'endpoints': {
      const item = (row: NetworkItem) => row as Endpoints
      return {
        columns: [
          namespace, name,
          { key: 'endpoints', header: 'Endpoints', width: '46%', value: row => endpointLabels(item(row)).join(', ') || null, cell: row => {
            const endpoints = item(row)
            const labels = endpointLabels(endpoints)
            if (labels.length === 0) return <span title="This Endpoints object lists no addresses">{emptyValue}</span>
            return <ExpandableValues values={labels} visible={3} label={`All endpoints of ${row.name}`}
              note={endpoints.truncated ? `Showing the first ${labels.length} of ${endpoints.readyCount + endpoints.notReadyCount} addresses.` : undefined} />
          } },
          ageColumn,
        ],
        layout: layoutOf(['name', 'endpoints', 'age']),
      }
    }
    case 'endpoint-slices': {
      const item = (row: NetworkItem) => row as EndpointSliceResource
      return {
        columns: [
          namespace, name,
          { key: 'type', header: 'Type', width: '9%', value: row => item(row).addressType, cell: row => item(row).addressType },
          { key: 'endpoints', header: 'Endpoints', width: '40%', value: row => sliceEndpointLabels(item(row)).join(', ') || null, cell: row => <ExpandableValues values={sliceEndpointLabels(item(row))} visible={3} label={`All endpoints of ${row.name}`} /> },
          ageColumn,
        ],
        layout: layoutOf(['name', 'type', 'endpoints', 'age']),
      }
    }
    case 'ingress-classes': {
      const item = (row: NetworkItem) => row as IngressClass
      return {
        columns: [
          name,
          { key: 'type', header: 'Controller', value: row => item(row).controller, cell: row => item(row).controller || emptyValue },
          { key: 'summary', header: 'Default', value: row => item(row).default ? 'default class' : null, cell: row => item(row).default ? 'default class' : emptyValue },
          ageColumn,
        ],
        layout: { order: ['name', 'type', 'summary', 'age'], visible: ['name', 'type', 'summary', 'age'] },
      }
    }
    case 'network-policies': {
      const item = (row: NetworkItem) => row as NetworkPolicy
      return {
        columns: [
          namespace, name,
          { key: 'type', header: 'Pod selector', value: row => item(row).podSelector || 'none', cell: row => item(row).podSelector || 'none' },
          { key: 'summary', header: 'Rules', value: row => item(row).ruleSummary.length, cell: row => `${item(row).ruleSummary.length} rules` },
          ageColumn,
        ],
        layout: layoutOf(['name', 'type', 'summary', 'age']),
      }
    }
  }
}
