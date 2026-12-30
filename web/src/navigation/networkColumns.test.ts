import { describe, expect, it } from 'vitest'

import type { Endpoints, EndpointSliceResource, ServiceResource, ServicePort } from '../api/types'
import { ageSeconds, endpointEntries, endpointLabels, ingressAddresses, ingressClass, ingressHosts, serviceIPs, servicePorts, sliceEndpointLabels } from './networkColumns'

const service = (overrides: Partial<ServiceResource> = {}): ServiceResource => ({
  namespace: 'shop', name: 'api', type: 'ClusterIP', clusterIPs: ['10.0.0.1'], ports: [], selector: null, externalEndpoints: [], ...overrides,
})

describe('Age', () => {
  const now = Date.parse('2026-03-01T12:30:00Z')
  it('counts from creation, not from availability', () => {
    expect(ageSeconds('2026-03-01T10:30:00Z', undefined, now)).toBe(2 * 3600)
  })
  it('is derived at render time so a cached object never shows a frozen age', () => {
    const created = '2026-03-01T10:30:00Z'
    expect(ageSeconds(created, 7200, now + 3600_000)).toBe(3 * 3600)
  })
  it('falls back to the server age for an older backend and never goes negative', () => {
    expect(ageSeconds(undefined, 90, now)).toBe(90)
    expect(ageSeconds('2026-03-01T13:30:00Z', undefined, now)).toBe(0)
    expect(ageSeconds('not a date', 12, now)).toBe(12)
    expect(ageSeconds(undefined, undefined, now)).toBe(0)
  })
})

describe('Ingress columns', () => {
  it('reports the class, marking the legacy annotation fallback', () => {
    expect(ingressClass({ className: 'nginx' })).toEqual({ label: 'nginx', legacy: false })
    expect(ingressClass({ className: 'traefik', classLegacy: true })).toEqual({ label: 'traefik', legacy: true })
    expect(ingressClass({ className: null })).toEqual({ label: '—', legacy: false })
  })
  it('lists every host and shows * for an Ingress with only a default backend', () => {
    expect(ingressHosts({ hosts: ['a.example.test', 'b.example.test'] })).toEqual(['a.example.test', 'b.example.test'])
    expect(ingressHosts({ hosts: [] })).toEqual(['*'])
  })
  it('lists IP and hostname addresses and tolerates a backend without them', () => {
    expect(ingressAddresses({ addresses: ['203.0.113.10', 'lb.example.test'] })).toEqual(['203.0.113.10', 'lb.example.test'])
    expect(ingressAddresses({})).toEqual([])
  })
})

describe('Service columns', () => {
  const port = (value: number, nodePort: number | null = null, protocol = 'TCP'): ServicePort => ({ name: null, protocol, port: value, targetPort: { type: 'number', value }, nodePort, appProtocol: null })
  it('shows every cluster IP of a dual-stack Service', () => {
    expect(serviceIPs(service({ clusterIPs: ['10.0.0.1', 'fd00::1'] })).cluster).toEqual(['10.0.0.1', 'fd00::1'])
  })
  it('shows None for a headless Service', () => {
    expect(serviceIPs(service({ clusterIPs: ['None'], headless: true })).cluster).toEqual(['None'])
  })
  it('shows the target of an ExternalName Service', () => {
    expect(serviceIPs(service({ type: 'ExternalName', clusterIPs: [], externalName: 'db.example.test' })).cluster).toEqual(['db.example.test'])
  })
  it('keeps external IPs and load balancer addresses as a separate group', () => {
    const result = serviceIPs(service({ type: 'LoadBalancer', externalIPs: ['198.51.100.4'], loadBalancerAddresses: ['203.0.113.9', 'elb.example.test'] }))
    expect(result.cluster).toEqual(['10.0.0.1'])
    expect(result.external).toEqual(['198.51.100.4', '203.0.113.9', 'elb.example.test'])
  })
  it('does not break on an older backend that omits the new fields', () => {
    expect(serviceIPs(service({ clusterIPs: undefined as unknown as string[] })).cluster).toEqual([])
  })
  it('renders ports kubectl style, with node ports and protocols', () => {
    expect(servicePorts({ ports: [port(80), port(443, 30443), port(53, null, 'UDP')] })).toEqual(['80/TCP', '443:30443/TCP', '53/UDP'])
    expect(servicePorts({ ports: [] })).toEqual([])
  })
})

describe('Endpoints columns', () => {
  const endpoints = (entries: Endpoints['endpoints']): Endpoints => ({ namespace: 'shop', name: 'api', readyCount: 1, notReadyCount: 1, ports: [], endpoints: entries, truncated: false, ageSeconds: 5 })
  it('shows address:port and marks addresses that are not ready', () => {
    const value = endpoints([{ address: '10.0.0.1', port: 8080, protocol: 'TCP', ready: true }, { address: '10.0.0.2', port: 8080, protocol: 'TCP', ready: false }])
    expect(endpointLabels(value)).toEqual(['10.0.0.1:8080', '10.0.0.2:8080 (not ready)'])
    expect(endpointEntries(value).map(entry => entry.ready)).toEqual([true, false])
  })
  it('brackets IPv6 addresses and omits a missing port', () => {
    expect(endpointLabels(endpoints([{ address: 'fd00::1', port: 80, ready: true }, { address: '10.0.0.9', ready: true }]))).toEqual(['[fd00::1]:80', '10.0.0.9'])
  })
  it('is empty for an object with no addresses or an older backend', () => {
    expect(endpointLabels(endpoints([]))).toEqual([])
    expect(endpointLabels({ endpoints: undefined })).toEqual([])
  })
  it('flattens EndpointSlice addresses with readiness', () => {
    const slice: EndpointSliceResource = {
      namespace: 'shop', name: 'api-abc', addressType: 'IPv4', ports: [{ name: null, protocol: 'TCP', port: 8080, appProtocol: null }],
      endpoints: [
        { addresses: ['10.0.0.1'], hostname: null, nodeName: null, zone: null, conditions: { ready: true, serving: true, terminating: false }, targetRef: null },
        { addresses: ['10.0.0.2', '10.0.0.3'], hostname: null, nodeName: null, zone: null, conditions: { ready: false, serving: false, terminating: false }, targetRef: null },
      ],
    }
    expect(sliceEndpointLabels(slice)).toEqual(['10.0.0.1:8080', '10.0.0.2:8080 (not ready)', '10.0.0.3:8080 (not ready)'])
  })
})
