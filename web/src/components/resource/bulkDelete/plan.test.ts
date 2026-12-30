import { describe, expect, it } from 'vitest'

import type { BulkDeleteOperation, BulkDeletePreview, BulkDeletePreviewItem, BulkDeleteResult } from '../../../api/types'
import { actionableItems, attention, confirmationFor, countLabel, deleteRowFor, outcome, scopeText, skippedItems, statusPresentation } from './plan'

const previewItem = (name: string, overrides: Partial<BulkDeletePreviewItem> = {}): BulkDeletePreviewItem => ({
  collection: 'pods', kind: 'Pod', namespace: 'payments', name, uid: `server-${name}`, risk: 1, riskReason: 'controller_recreates', terminating: false, finalizers: [], permission: 'allowed', ...overrides,
})
const preview = (items: BulkDeletePreviewItem[], level: 1 | 2 = 1): BulkDeletePreview => ({
  generation: 'g', context: 'dev', cluster: 'dev-cluster', level, namespaces: ['payments'], kinds: ['Pod'], items, warnings: [],
})
const operation = (results: BulkDeleteResult[], overrides: Partial<BulkDeleteOperation> = {}): BulkDeleteOperation => {
  const done = results.filter(result => !['pending', 'deleting'].includes(result.status)).length
  const count = (statuses: string[]) => results.filter(result => statuses.includes(result.status)).length
  return {
    id: 'bulk_1', state: 'completed', generation: 'g', level: 1, total: results.length, done,
    succeeded: count(['accepted', 'deleted', 'terminating', 'recreated']), failed: count(['conflict', 'forbidden', 'not_deletable', 'failed']), skipped: count(['already_terminating', 'not_found', 'canceled']),
    results, startedAt: 't', finishedAt: 't', ...overrides,
  }
}
const result = (name: string, status: BulkDeleteResult['status']): BulkDeleteResult => ({ collection: 'pods', kind: 'Pod', namespace: 'payments', name, status })

describe('confirmation level', () => {
  it('asks for the standard acknowledgement alone at level 1', () => {
    expect(confirmationFor(1)).toEqual({ acknowledgementLabel: 'I understand this action cannot be undone.' })
  })
  it('asks for the consequences checkbox and the exact word DELETE at level 2', () => {
    expect(confirmationFor(2)).toEqual({ acknowledgementLabel: 'I understand the consequences of this action', confirmationText: 'DELETE' })
  })
})

describe('what is sent to the server', () => {
  it('sends only objects without a problem, keeping the identity the user selected', () => {
    const rows = [{ collection: 'pods', namespace: 'payments', name: 'a', uid: 'selected-a' }, { collection: 'pods', namespace: 'payments', name: 'b' }, { collection: 'pods', namespace: 'payments', name: 'c', uid: 'selected-c' }]
    const items = actionableItems(preview([previewItem('a'), previewItem('b'), previewItem('c', { problem: 'NOT_FOUND' })]), rows)
    expect(items).toEqual([
      { collection: 'pods', namespace: 'payments', name: 'a', uid: 'selected-a' },
      // The list carried no identity, so the one observed at preview time is used.
      { collection: 'pods', namespace: 'payments', name: 'b', uid: 'server-b' },
    ])
  })
  it('never lets the previewed identity replace one the user selected', () => {
    const [item] = actionableItems(preview([previewItem('a', { uid: 'replacement' })]), [{ collection: 'pods', namespace: 'payments', name: 'a', uid: 'selected' }])
    expect(item.uid).toBe('selected')
  })
  it('lists the skipped objects with their reason', () => {
    expect(skippedItems(preview([previewItem('a'), previewItem('b', { problem: 'ALREADY_TERMINATING' })])).map(item => item.name)).toEqual(['b'])
  })
  it('omits the namespace of a cluster-scoped object', () => {
    const [item] = actionableItems(preview([previewItem('node-1', { collection: 'nodes', kind: 'Node', namespace: undefined })]), [{ collection: 'nodes', name: 'node-1', uid: 'u' }])
    expect(item).toEqual({ collection: 'nodes', namespace: undefined, name: 'node-1', uid: 'u' })
  })
})

describe('row to object', () => {
  it('reads flat rows, nested metadata rows and cluster-scoped rows', () => {
    expect(deleteRowFor('services')({ namespace: 'p', name: 'api', uid: 'u' })).toEqual({ collection: 'services', namespace: 'p', name: 'api', uid: 'u' })
    expect(deleteRowFor('secrets')({ metadata: { namespace: 'p', name: 's', uid: 'u' } })).toEqual({ collection: 'secrets', namespace: 'p', name: 's', uid: 'u' })
    expect(deleteRowFor('nodes')({ name: 'n1' })).toEqual({ collection: 'nodes', namespace: undefined, name: 'n1', uid: undefined })
  })
  it('chooses the collection per row for tables that mix kinds, and skips rows it cannot name', () => {
    const pick = deleteRowFor<{ kind: string; name: string }>(row => ({ Deployment: 'deployments' } as Record<string, string>)[row.kind] ?? null)
    expect(pick({ kind: 'Deployment', name: 'api' })?.collection).toBe('deployments')
    expect(pick({ kind: 'Unknown', name: 'x' })).toBeNull()
    expect(deleteRowFor('pods')({ namespace: 'p' })).toBeNull()
  })
})

describe('honest outcome', () => {
  it('is a failure when nothing was deleted', () => {
    expect(outcome(operation([result('a', 'forbidden'), result('b', 'conflict')]))).toMatchObject({ tone: 'error', title: 'Nothing was deleted' })
  })
  it('is a warning when some failed or are waiting for finalizers', () => {
    expect(outcome(operation([result('a', 'deleted'), result('b', 'forbidden')]))).toMatchObject({ tone: 'warning', title: 'Deleted 1 object', detail: '1 deleted · 1 failed' })
    expect(outcome(operation([result('a', 'terminating')]))).toMatchObject({ tone: 'warning' })
    expect(outcome(operation([result('a', 'terminating')])).detail).toContain('waiting for finalizers')
  })
  it('is a success only when everything was deleted', () => {
    expect(outcome(operation([result('a', 'deleted'), result('b', 'deleted')]))).toMatchObject({ tone: 'success', title: 'Deleted 2 objects' })
  })
  it('says an operation was canceled and how far it got', () => {
    expect(outcome(operation([result('a', 'deleted'), result('b', 'canceled')], { state: 'canceled' }))).toMatchObject({ tone: 'warning', title: 'Canceled after 1 object' })
  })
  it('reports skipped objects without calling them failures', () => {
    expect(outcome(operation([result('a', 'deleted'), result('b', 'not_found')])).detail).toBe('1 deleted · 1 skipped')
  })
})

describe('presentation', () => {
  it('orders the objects that need attention, worst first, and leaves out the successes', () => {
    const results = [result('ok', 'deleted'), result('gone', 'not_found'), result('held', 'terminating'), result('bad', 'failed'), result('denied', 'forbidden')]
    expect(attention(results).map(item => item.name)).toEqual(['bad', 'denied', 'held', 'gone'])
  })
  it('gives every status a label, and danger only to real failures', () => {
    for (const status of ['pending', 'deleting', 'accepted', 'deleted', 'terminating', 'recreated', 'already_terminating', 'not_found', 'conflict', 'forbidden', 'not_deletable', 'failed', 'canceled'] as const) {
      expect(statusPresentation(status).label.length).toBeGreaterThan(0)
    }
    expect(statusPresentation('deleted').variant).toBe('healthy')
    expect(statusPresentation('conflict').variant).toBe('danger')
    expect(statusPresentation('terminating').variant).toBe('warning')
  })
  it('names the kind when it is single, and says resources when mixed', () => {
    expect(countLabel(3, ['Pod'])).toBe('3 Pods')
    expect(countLabel(1, ['Deployment'])).toBe('1 Deployment')
    expect(countLabel(5, ['Pod', 'Service'])).toBe('5 resources')
  })
})

describe('scope wording', () => {
  it('says the selection covers only the loaded rows', () => {
    expect(scopeText({ loaded: 100, hasMore: false })).toBe('Selection covers only the 100 loaded rows.')
    expect(scopeText({ loaded: 1, hasMore: false })).toBe('Selection covers only the 1 loaded row.')
  })
  it('warns that more results exist beyond the loaded rows', () => {
    expect(scopeText({ loaded: 100, hasMore: true })).toContain('More results exist that are not loaded yet')
  })
  it('says when column filters narrow the loaded rows', () => {
    expect(scopeText({ loaded: 20, hasMore: false, filtered: true })).toContain('that match the column filters')
  })
})
