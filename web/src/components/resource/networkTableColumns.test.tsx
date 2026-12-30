import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { Endpoints, IngressResource, ServiceResource } from '../../api/types'
import { DataTable } from '../ui'
import { networkTableColumns, type NetworkItem, type NetworkResourceTab } from './networkTableColumns'

afterEach(cleanup)

const created = new Date(Date.now() - 3 * 3600_000).toISOString()

function renderTable(tab: NetworkResourceTab, rows: NetworkItem[], multiNamespace: boolean, open = vi.fn()) {
  const { columns, layout } = networkTableColumns({ tab, multiNamespace, open })
  render(<DataTable caption={`${tab} table`} rows={rows} columns={columns} defaultLayout={layout} getRowKey={row => `${'namespace' in row ? row.namespace : ''}/${row.name}`} columnVisibility={{ hidden: [], useInitialVisibility: true, toggle: () => {}, reset: () => {} }} virtualize={false} />)
  return { columns, layout, open }
}
const headers = () => screen.getAllByRole('columnheader').map(header => header.textContent?.replace(/\s+/g, ' ').trim()).filter(Boolean)

const ingress: IngressResource = {
  namespace: 'shop', name: 'web', createdAt: created, className: 'nginx', hosts: ['a.example.test', 'b.example.test', 'c.example.test', 'd.example.test'],
  addresses: ['203.0.113.10', 'lb.example.test'], paths: [], tlsHosts: [],
}
const service: ServiceResource = {
  namespace: 'shop', name: 'api', createdAt: created, type: 'LoadBalancer', clusterIPs: ['10.0.0.1', 'fd00::1'], externalIPs: [], loadBalancerAddresses: ['203.0.113.9'],
  ports: [{ name: 'http', protocol: 'TCP', port: 80, targetPort: { type: 'number', value: 80 }, nodePort: 30080, appProtocol: null }], selector: null, externalEndpoints: [],
}
const endpoints: Endpoints = {
  namespace: 'shop', name: 'api', createdAt: created, readyCount: 1, notReadyCount: 1, ports: [], truncated: false, ageSeconds: 1,
  endpoints: [{ address: '10.0.0.1', port: 80, ready: true }, { address: '10.0.0.2', port: 80, ready: false }],
}

describe('Ingress table', () => {
  it('shows Name, Class, Hosts, Address, Age in that order for one namespace', () => {
    renderTable('ingresses', [ingress], false)
    expect(headers()).toEqual(['Name', 'Class', 'Hosts', 'Address', 'Age'])
  })
  it('adds Namespace in front when the view spans several namespaces', () => {
    renderTable('ingresses', [ingress], true)
    expect(headers()).toEqual(['Namespace', 'Name', 'Class', 'Hosts', 'Address', 'Age'])
  })
  it('lists the first hosts and opens the complete list on demand', () => {
    renderTable('ingresses', [ingress], false)
    expect(screen.getByText('a.example.test, b.example.test')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'All hosts of web' }))
    const popover = screen.getByRole('dialog', { name: 'All hosts of web' })
    expect(within(popover).getAllByRole('listitem').map(item => item.textContent)).toEqual(['a.example.test', 'b.example.test', 'c.example.test', 'd.example.test'])
  })
  it('shows IP and hostname addresses and the age since creation', () => {
    renderTable('ingresses', [ingress], false)
    expect(screen.getByText('203.0.113.10, lb.example.test')).toBeInTheDocument()
    expect(screen.getByText('3h')).toBeInTheDocument()
  })
  it('marks a class that came from the legacy annotation', () => {
    renderTable('ingresses', [{ ...ingress, className: 'traefik', classLegacy: true }], false)
    expect(screen.getByText('traefik')).toBeInTheDocument()
    expect(screen.getByText('(legacy)')).toBeInTheDocument()
  })
})

describe('Service table', () => {
  it('shows Name, Type, IP, Ports, Age in that order', () => {
    renderTable('services', [service], false)
    expect(headers()).toEqual(['Name', 'Type', 'IP', 'Ports', 'Age'])
  })
  it('shows both cluster IPs of a dual-stack Service and keeps the external address reachable', () => {
    renderTable('services', [service], false)
    expect(screen.getByText('10.0.0.1, fd00::1')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'All IPs of api' }))
    expect(within(screen.getByRole('dialog', { name: 'All IPs of api' })).getByText('203.0.113.9')).toBeInTheDocument()
  })
  it('shows node ports and protocols', () => {
    renderTable('services', [service], false)
    expect(screen.getByText('80:30080/TCP')).toBeInTheDocument()
  })
  it('shows None for a headless Service and the target for ExternalName', () => {
    renderTable('services', [{ ...service, name: 'headless', clusterIPs: ['None'], headless: true, loadBalancerAddresses: [], ports: [] }, { ...service, name: 'ext', type: 'ExternalName', clusterIPs: [], externalName: 'db.example.test', loadBalancerAddresses: [], ports: [] }], false)
    expect(screen.getByText('None')).toBeInTheDocument()
    expect(screen.getByText('db.example.test')).toBeInTheDocument()
  })
})

describe('Endpoints table', () => {
  it('shows Name, Endpoints, Age in that order', () => {
    renderTable('endpoints', [endpoints], false)
    expect(headers()).toEqual(['Name', 'Endpoints', 'Age'])
  })
  it('shows addresses with availability', () => {
    renderTable('endpoints', [endpoints], false)
    expect(screen.getByText('10.0.0.1:80, 10.0.0.2:80 (not ready)')).toBeInTheDocument()
  })
  it('says so when the object lists no addresses', () => {
    renderTable('endpoints', [{ ...endpoints, endpoints: [], readyCount: 0, notReadyCount: 0 }], false)
    expect(screen.getByTitle('This Endpoints object lists no addresses')).toBeInTheDocument()
  })
  it('tells the user when the server bounded the list', () => {
    const many = Array.from({ length: 64 }, (_, index) => ({ address: `10.0.${index}.1`, port: 80, ready: true }))
    renderTable('endpoints', [{ ...endpoints, endpoints: many, readyCount: 200, notReadyCount: 0, truncated: true }], false)
    fireEvent.click(screen.getByRole('button', { name: 'All endpoints of api' }))
    expect(screen.getByRole('note')).toHaveTextContent('Showing the first 64 of 200 addresses.')
  })
})

describe('Age sorting', () => {
  it('sorts by the object age, oldest last when ascending', () => {
    const young: Endpoints = { ...endpoints, name: 'young', createdAt: new Date(Date.now() - 60_000).toISOString() }
    const old: Endpoints = { ...endpoints, name: 'old', createdAt: new Date(Date.now() - 5 * 86_400_000).toISOString() }
    renderTable('endpoints', [old, young], false)
    fireEvent.click(screen.getAllByRole('button', { name: /Sort loaded rows|Age/ }).find(button => button.textContent?.includes('Age'))!)
    const names = screen.getAllByRole('row').slice(1).map(row => within(row).queryByRole('button', { name: /^Open endpoints/ })?.getAttribute('aria-label'))
    expect(names).toEqual(['Open endpoints young in shop', 'Open endpoints old in shop'])
  })
})
