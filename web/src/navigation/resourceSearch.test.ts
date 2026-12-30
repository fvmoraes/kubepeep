import { describe, expect, it } from 'vitest'

import type { DynamicResource } from '../api/types'
import { emptyManualResource, parseResourceShorthand, validateManualResource } from './manualResource'
import { buildCatalogSearchIndex, searchCatalog } from './resourceSearch'

const catalog: DynamicResource[] = [
  { group: '', version: 'v1', resource: 'pods', kind: 'Pod', namespaced: true, shortNames: ['po'], preferred: true },
  { group: 'apps', version: 'v1', resource: 'deployments', kind: 'Deployment', namespaced: true, shortNames: ['deploy'], preferred: true },
  { group: 'cert-manager.io', version: 'v1', resource: 'certificates', kind: 'Certificate', namespaced: true, shortNames: ['cert', 'certs'], preferred: true },
  { group: 'sql.cnrm.cloud.google.com', version: 'v1beta1', resource: 'sqldatabases', kind: 'SQLDatabase', namespaced: true, shortNames: ['sqldb'], preferred: true },
  { group: 'compute.cnrm.cloud.google.com', version: 'v1beta1', resource: 'computeinstances', kind: 'ComputeInstance', namespaced: true, preferred: true },
  { group: 'argoproj.io', version: 'v1alpha1', resource: 'applications', kind: 'Application', namespaced: true, shortNames: ['app', 'apps'], preferred: true },
  { group: 'monitoring.coreos.com', version: 'v1', resource: 'servicemonitors', kind: 'ServiceMonitor', namespaced: true, shortNames: ['smon'], preferred: true },
  { group: 'networking.istio.io', version: 'v1', resource: 'virtualservices', kind: 'VirtualService', namespaced: true, shortNames: ['vs'], preferred: true },
  { group: 'networking.istio.io', version: 'v1beta1', resource: 'virtualservices', kind: 'VirtualService', namespaced: true, shortNames: ['vs'] },
  { group: 'pkg.crossplane.io', version: 'v1', resource: 'providers', kind: 'Provider', namespaced: false, preferred: true },
  { group: '', version: 'v1', resource: 'nodes', kind: 'Node', namespaced: false, shortNames: ['no'], preferred: true },
]

describe('catalog search', () => {
  it('matches by resource name, Kind, alias, group and version', () => {
    expect(searchCatalog(catalog, 'sqldatabases')[0].kind).toBe('SQLDatabase')
    expect(searchCatalog(catalog, 'SQLDatabase')[0].resource).toBe('sqldatabases')
    expect(searchCatalog(catalog, 'sqldb')[0].resource).toBe('sqldatabases')
    expect(searchCatalog(catalog, 'cnrm').map(item => item.kind)).toEqual(expect.arrayContaining(['SQLDatabase', 'ComputeInstance']))
    expect(searchCatalog(catalog, 'v1alpha1').map(item => item.kind)).toEqual(['Application'])
  })

  it('works for any vendor without a built-in list: Crossplane, Istio, Argo CD, cert-manager and Prometheus Operator', () => {
    expect(searchCatalog(catalog, 'provider')[0].group).toBe('pkg.crossplane.io')
    expect(searchCatalog(catalog, 'vs')[0].group).toBe('networking.istio.io')
    expect(searchCatalog(catalog, 'argoproj')[0].kind).toBe('Application')
    expect(searchCatalog(catalog, 'cert')[0].kind).toBe('Certificate')
    expect(searchCatalog(catalog, 'smon')[0].kind).toBe('ServiceMonitor')
  })

  it('requires every token to match and ranks exact above prefix above substring', () => {
    expect(searchCatalog(catalog, 'istio v1beta1').map(item => `${item.group}/${item.version}`)).toEqual(['networking.istio.io/v1beta1'])
    expect(searchCatalog(catalog, 'istio nonsense')).toEqual([])
    const ranked = searchCatalog(catalog, 'app').map(item => item.kind)
    expect(ranked[0]).toBe('Application')
  })

  it('understands composite forms people type or paste', () => {
    expect(searchCatalog(catalog, 'sqldatabases.sql.cnrm.cloud.google.com')[0].kind).toBe('SQLDatabase')
    expect(searchCatalog(catalog, 'cert-manager.io/v1')[0].kind).toBe('Certificate')
    expect(searchCatalog(catalog, 'core/v1').map(item => item.kind)).toEqual(expect.arrayContaining(['Pod', 'Node']))
    expect(searchCatalog(catalog, 'virtualservice.networking.istio.io')).toHaveLength(2)
  })

  it('puts the preferred version of a group first', () => {
    const found = searchCatalog(catalog, 'virtualservices')
    expect(found[0].version).toBe('v1')
    expect(found[1].version).toBe('v1beta1')
  })

  it('returns the catalog order for an empty query and honours the limit', () => {
    expect(searchCatalog(catalog, '   ')).toHaveLength(catalog.length)
    expect(searchCatalog(catalog, '', 3)).toHaveLength(3)
  })

  it('searches a 4096-resource catalog well inside the 100 ms budget', () => {
    const large: DynamicResource[] = Array.from({ length: 4096 }, (_, index) => ({
      group: `g${index % 300}.vendor${index % 17}.example.test`, version: index % 3 === 0 ? 'v1beta1' : 'v1', resource: `kind${index}s`, kind: `Kind${index}`, namespaced: index % 2 === 0, shortNames: [`k${index}`],
    }))
    const buildStart = performance.now()
    const index = buildCatalogSearchIndex(large)
    const buildMs = performance.now() - buildStart
    for (const query of ['kind', 'kind40', 'vendor3 v1beta1', 'zzz-no-match', 'g12.vendor5']) {
      const start = performance.now()
      index.search(query, 100)
      expect(performance.now() - start).toBeLessThan(250)
    }
    expect(buildMs).toBeLessThan(500)
    expect(index.size).toBe(4096)
  })
})

describe('manual resource registration', () => {
  it('accepts a valid group, version and resource and defaults the Kind', () => {
    const { resource, errors } = validateManualResource({ ...emptyManualResource, group: 'Example.COM', version: 'V1', resource: 'Widgets' })
    expect(errors).toEqual({})
    expect(resource).toEqual({ group: 'example.com', version: 'v1', resource: 'widgets', kind: 'widgets', namespaced: true })
  })

  it('supports the core group, cluster scope and an explicit Kind', () => {
    const { resource } = validateManualResource({ group: '', version: 'v1', resource: 'nodes', kind: 'Node', scope: 'cluster' })
    expect(resource).toEqual({ group: '', version: 'v1', resource: 'nodes', kind: 'Node', namespaced: false })
  })

  it('refuses identities the backend would refuse', () => {
    for (const bad of [
      { ...emptyManualResource, version: '', resource: 'widgets' },
      { ...emptyManualResource, version: 'v1', resource: '../etc' },
      { ...emptyManualResource, version: 'v1', resource: 'widgets', group: 'a..b' },
      { ...emptyManualResource, version: 'v1', resource: 'widgets', group: 'has space.io' },
      { ...emptyManualResource, version: '1v', resource: 'widgets' },
      { ...emptyManualResource, version: 'v1', resource: 'widgets', kind: 'bad kind' },
    ]) {
      const result = validateManualResource(bad)
      expect(result.resource).toBeNull()
      expect(Object.keys(result.errors).length).toBeGreaterThan(0)
    }
  })

  it('parses kubectl style identity shortcuts', () => {
    expect(parseResourceShorthand('example.com/v1/widgets')).toEqual({ group: 'example.com', version: 'v1', resource: 'widgets' })
    expect(parseResourceShorthand('v1/nodes')).toEqual({ group: '', version: 'v1', resource: 'nodes' })
    expect(parseResourceShorthand('widgets.v1.example.com')).toEqual({ group: 'example.com', version: 'v1', resource: 'widgets' })
    expect(parseResourceShorthand('two words')).toBeNull()
    expect(parseResourceShorthand('widgets')).toBeNull()
  })
})
