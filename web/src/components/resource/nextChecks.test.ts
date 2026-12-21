import { describe, expect, it } from 'vitest'

import type { Investigation, IndexedResource } from '../../api/types'
import { nextChecks } from './nextChecks'

function investigation(target: IndexedResource, pods: IndexedResource[] = []): Investigation {
  return {
    target,
    ownerChain: [], pods, services: [], endpointSlices: [], configMaps: [], pvcs: [], events: [],
    coverage: [{ topic: 'pods', state: 'FRESH', complete: true, loadedNamespaces: [] }],
  }
}

describe('investigation next checks', () => {
  it('suggests previous logs for a crash-looping target Pod', () => {
    const value = investigation({ kind: 'Pod', namespace: 'payments', name: 'api', status: 'Running', reason: 'CrashLoopBackOff' })
    const checks = nextChecks(value)
    expect(checks).toHaveLength(1)
    expect(checks[0].text).toContain('Previous container')
    expect(checks[0].basis).toContain('CrashLoopBackOff')
    expect(checks[0].basis).toContain('payments/api')
  })

  it('suggests scheduling events for a Pending workload Pod without inventing causes', () => {
    const value = investigation(
      { kind: 'Deployment', namespace: 'payments', name: 'api' },
      [{ kind: 'Pod', namespace: 'payments', name: 'api-x1', status: 'Pending' }],
    )
    const checks = nextChecks(value)
    expect(checks).toHaveLength(1)
    expect(checks[0].text).toContain('Events page')
    expect(checks[0].text).toContain('api-x1')
  })

  it('returns no checks for healthy Pods and checks only the target Pod, not its siblings', () => {
    expect(nextChecks(investigation({ kind: 'Pod', namespace: 'payments', name: 'api', status: 'Running' }))).toEqual([])
    // A healthy sibling Pod must not suppress the pending check for the target,
    // and the healthy sibling must not produce a check of its own.
    const checks = nextChecks(investigation({ kind: 'Pod', namespace: 'payments', name: 'api', status: 'Pending' }, [
      { kind: 'Pod', namespace: 'payments', name: 'other', status: 'Running' },
    ]))
    expect(checks).toHaveLength(1)
    expect(checks[0].id).toBe('pending:payments/api')
    // The view never claims a cause without a source.
    expect(checks[0].text).not.toMatch(/because|caused by/i)
  })
})
