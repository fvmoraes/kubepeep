import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { BulkDeleteOperation, BulkDeletePreview, BulkDeletePreviewItem, BulkDeleteResult } from '../../../api/types'
import { Button } from '../../ui'
import { ToastProvider } from '../../ui/Toast'
import type { DeleteRow } from './plan'
import { useBulkDelete, type BulkDeleteSelection } from './useBulkDelete'

const selection: BulkDeleteSelection = { clusterProfileId: 3, context: 'development', cluster: 'dev-cluster', generation: 'gen_1' }

function envelope(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(status < 400 ? { data } : data), { status, headers: { 'Content-Type': 'application/json' } })
}

const item = (name: string, overrides: Partial<BulkDeletePreviewItem> = {}): BulkDeletePreviewItem => ({
  collection: 'pods', kind: 'Pod', namespace: 'payments', name, uid: `uid-${name}`, risk: 1, riskReason: 'controller_recreates', terminating: false, finalizers: [], permission: 'allowed', ...overrides,
})
const preview = (items: BulkDeletePreviewItem[], level: 1 | 2 = 1, extra: Partial<BulkDeletePreview> = {}): BulkDeletePreview => ({
  generation: 'gen_1', context: 'development', cluster: 'dev-cluster', level, confirmWord: level === 2 ? 'DELETE' : undefined,
  namespaces: ['payments'], kinds: [...new Set(items.map(entry => entry.kind))], items, warnings: [], ...extra,
})
const result = (name: string, status: BulkDeleteResult['status'], extra: Partial<BulkDeleteResult> = {}): BulkDeleteResult => ({ collection: 'pods', kind: 'Pod', namespace: 'payments', name, status, ...extra })
const operation = (results: BulkDeleteResult[], state: BulkDeleteOperation['state'] = 'completed', level: 1 | 2 = 1): BulkDeleteOperation => {
  const count = (statuses: string[]) => results.filter(entry => statuses.includes(entry.status)).length
  return {
    id: 'bulk_1', state, generation: 'gen_1', level, total: results.length, done: results.filter(entry => !['pending', 'deleting'].includes(entry.status)).length,
    succeeded: count(['accepted', 'deleted', 'terminating', 'recreated']), failed: count(['conflict', 'forbidden', 'not_deletable', 'failed']), skipped: count(['already_terminating', 'not_found', 'canceled']),
    results, startedAt: '2026-01-01T00:00:00Z', finishedAt: state === 'running' ? null : '2026-01-01T00:00:02Z',
  }
}

interface Server {
  previews: Array<Record<string, unknown>>
  starts: Array<Record<string, unknown>>
  cancels: number
  handlers: Partial<Record<'preview' | 'start' | 'poll' | 'cancel', () => Response | Promise<Response>>>
}

function installServer(server: Server) {
  vi.stubGlobal('fetch', vi.fn((input: string | URL | Request, init?: RequestInit) => {
    const path = String(input)
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    const respond = (kind: keyof Server['handlers']) => Promise.resolve(server.handlers[kind]?.() ?? envelope({}, 500))
    if (path === '/api/v1/session') return Promise.resolve(envelope({ csrfToken: 'csrf', generation: 'gen_1', origin: 'http://127.0.0.1', expiresAt: 'x' }))
    if (path === '/api/v1/bulk-delete/preview') { server.previews.push(body); return respond('preview') }
    if (path === '/api/v1/bulk-delete' && init?.method === 'POST') { server.starts.push(body); return respond('start') }
    if (path === '/api/v1/bulk-delete/bulk_1/cancel') { server.cancels += 1; return respond('cancel') }
    if (path === '/api/v1/bulk-delete/bulk_1') return respond('poll')
    throw new Error(`Unexpected request: ${path}`)
  }))
}

const newServer = (handlers: Server['handlers']): Server => ({ previews: [], starts: [], cancels: 0, handlers })

function Harness({ rows, current = selection, onFinished }: { rows: DeleteRow[]; current?: BulkDeleteSelection | null; onFinished?: (operation: BulkDeleteOperation) => void }) {
  const bulk = useBulkDelete(current, { onFinished })
  return <>
    <Button onClick={() => void bulk.start(rows, { loaded: rows.length, hasMore: true })}>Delete selected</Button>
    <span data-testid="busy">{String(bulk.busy)}</span>
    {bulk.flow}
  </>
}

function renderHarness(props: Parameters<typeof Harness>[0], client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  const view = render(<QueryClientProvider client={client}><ToastProvider><Harness {...props} /></ToastProvider></QueryClientProvider>)
  const rerender = (next: Parameters<typeof Harness>[0]) => view.rerender(<QueryClientProvider client={client}><ToastProvider><Harness {...next} /></ToastProvider></QueryClientProvider>)
  return { ...view, rerender, client }
}

const pods = (...names: string[]): DeleteRow[] => names.map(name => ({ collection: 'pods', namespace: 'payments', name, uid: `uid-${name}` }))

afterEach(() => { cleanup(); vi.unstubAllGlobals() })

describe('standard confirmation (level 1)', () => {
  it('shows the objects, cluster, context and namespaces, and needs only the acknowledgement', async () => {
    const server = newServer({
      preview: () => envelope(preview([item('api-1'), item('api-2')])),
      start: () => envelope(operation([result('api-1', 'pending'), result('api-2', 'pending')], 'running')),
      poll: () => envelope(operation([result('api-1', 'deleted'), result('api-2', 'deleted')])),
    })
    installServer(server)
    renderHarness({ rows: pods('api-1', 'api-2') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Delete 2 Pods' })
    expect(dialog).toHaveTextContent('dev-cluster')
    expect(dialog).toHaveTextContent('development')
    expect(dialog).toHaveTextContent('payments')
    expect(dialog).toHaveTextContent('Selection covers only the 2 loaded rows.')
    expect(dialog).toHaveTextContent('More results exist that are not loaded yet')
    expect(within(dialog).getAllByText(/ns payments/)).toHaveLength(2)
    expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
    const confirm = within(dialog).getByRole('button', { name: 'Delete' })
    expect(confirm).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeEnabled()
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'I understand this action cannot be undone.' }))
    expect(confirm).toBeEnabled()
    fireEvent.click(confirm)
    await screen.findByRole('dialog', { name: 'Deleted 2 objects' })
    expect(server.starts[0]).toMatchObject({ action: 'bulkDelete', confirmed: true, acknowledged: true, typedConfirmation: '', expectedGeneration: 'gen_1', target: { clusterProfileId: 3, context: 'development' } })
  })

  it('never sends anything before the user confirms, and Cancel changes nothing', async () => {
    const server = newServer({ preview: () => envelope(preview([item('api-1')])) })
    installServer(server)
    renderHarness({ rows: pods('api-1') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(server.starts).toHaveLength(0)
    expect(screen.getByTestId('busy')).toHaveTextContent('false')
  })
})

describe('reinforced confirmation (level 2)', () => {
  const reinforcedServer = (overrides: Partial<Server['handlers']> = {}) => newServer({
    preview: () => envelope(preview([item('db', { collection: 'persistent-volume-claims', kind: 'PersistentVolumeClaim', risk: 2, riskReason: 'critical_resource', finalizers: ['kubernetes.io/pvc-protection'] })], 2, {
      kinds: ['PersistentVolumeClaim'], warnings: [{ code: 'storage_data', message: 'Deleting a PersistentVolumeClaim can delete the bound volume and its data.', kinds: ['PersistentVolumeClaim'] }],
    })),
    start: () => envelope(operation([result('db', 'pending')], 'running', 2)),
    poll: () => envelope(operation([result('db', 'terminating', { finalizers: ['kubernetes.io/pvc-protection'] })], 'completed', 2)),
    ...overrides,
  })
  const rows: DeleteRow[] = [{ collection: 'persistent-volume-claims', namespace: 'payments', name: 'db', uid: 'uid-db' }]

  it('keeps Delete disabled until the checkbox is ticked and DELETE is typed exactly', async () => {
    const server = reinforcedServer()
    installServer(server)
    renderHarness({ rows })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Delete 1 PersistentVolumeClaim' })
    const confirm = within(dialog).getByRole('button', { name: 'Delete' })
    expect(confirm).toBeDisabled()
    expect(dialog).toHaveTextContent('Reinforced confirmation')
    expect(dialog).toHaveTextContent('Deleting a PersistentVolumeClaim can delete the bound volume and its data.')
    expect(dialog).toHaveTextContent('finalizers')
    expect(dialog).toHaveTextContent('never removes finalizers')
    const typed = within(dialog).getByRole('textbox')
    // Only the word: still disabled.
    fireEvent.change(typed, { target: { value: 'DELETE' } })
    expect(confirm).toBeDisabled()
    // Only the checkbox: still disabled.
    fireEvent.change(typed, { target: { value: '' } })
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'I understand the consequences of this action' }))
    expect(confirm).toBeDisabled()
    // Wrong case and near misses never enable it.
    for (const wrong of ['delete', 'Delete', 'DELETE!', 'DELET', 'persistentvolumeclaim']) {
      fireEvent.change(typed, { target: { value: wrong } })
      expect(confirm).toBeDisabled()
    }
    fireEvent.change(typed, { target: { value: 'DELETE' } })
    expect(confirm).toBeEnabled()
    expect(server.starts).toHaveLength(0)
    fireEvent.click(confirm)
    await screen.findByRole('dialog', { name: /Deleted 1 object/ })
    expect(server.starts[0]).toMatchObject({ acknowledged: true, typedConfirmation: 'DELETE' })
  })

  it('reports an object held by a finalizer as terminating and names the finalizer', async () => {
    installServer(reinforcedServer())
    renderHarness({ rows })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('checkbox'))
    fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'DELETE' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    const panel = await screen.findByRole('dialog', { name: /Deleted 1 object/ })
    const attention = within(panel).getByLabelText('Objects that need attention')
    expect(attention).toHaveTextContent('Terminating')
    expect(attention).toHaveTextContent('kubernetes.io/pvc-protection')
    expect(panel).toHaveTextContent('waiting for finalizers')
  })
})

describe('the server decides', () => {
  it('shows the new requirement when the server raises the level after the preview', async () => {
    let starts = 0
    const server = newServer({
      preview: () => envelope(starts === 0 ? preview([item('api-1')]) : preview([item('api-1', { risk: 2, riskReason: 'owner_unverified' })], 2)),
      start: () => { starts += 1; return envelope({ code: 'CONFIRMATION_REQUIRED', message: 'The confirmation does not satisfy the risk of this delete.' }, 428) },
    })
    installServer(server)
    renderHarness({ rows: pods('api-1') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    let dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('checkbox'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.getByRole('alertdialog')).toHaveTextContent('The confirmation this selection requires changed'))
    dialog = screen.getByRole('alertdialog')
    expect(within(dialog).getByRole('textbox')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Delete' })).toBeDisabled()
    expect(server.previews).toHaveLength(2)
  })

  it('does not send objects the preview found unusable, and says why', async () => {
    const server = newServer({
      preview: () => envelope(preview([item('live'), item('gone', { problem: 'NOT_FOUND' }), item('stuck', { problem: 'ALREADY_TERMINATING', terminating: true })])),
      start: () => envelope(operation([result('live', 'pending')], 'running')),
      poll: () => envelope(operation([result('live', 'deleted')])),
    })
    installServer(server)
    renderHarness({ rows: pods('live', 'gone', 'stuck') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Delete 1 Pod' })
    expect(dialog).toHaveTextContent('2 selected objects are not included')
    fireEvent.click(within(dialog).getByText(/2 selected objects are not included/))
    expect(dialog).toHaveTextContent('Pod gone: no longer exists')
    expect(dialog).toHaveTextContent('Pod stuck: it is already being deleted')
    fireEvent.click(within(dialog).getByRole('checkbox'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await screen.findByRole('dialog', { name: 'Deleted 1 object' })
    expect(server.starts[0].items).toEqual([{ collection: 'pods', namespace: 'payments', name: 'live', uid: 'uid-live' }])
  })

  it('opens no dialog when nothing can be deleted', async () => {
    const server = newServer({ preview: () => envelope(preview([item('gone', { problem: 'NOT_FOUND' })])) })
    installServer(server)
    renderHarness({ rows: pods('gone') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    await waitFor(() => expect(screen.getByTestId('busy')).toHaveTextContent('false'))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(server.starts).toHaveLength(0)
    expect(await screen.findByRole('alert')).toHaveTextContent('Nothing can be deleted')
  })

  it('warns when the user may not be allowed to delete some objects', async () => {
    installServer(newServer({ preview: () => envelope(preview([item('a'), item('b', { permission: 'denied' })])) }))
    renderHarness({ rows: pods('a', 'b') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('do not appear to be allowed to delete 1')
  })

  it('reports a failed preview without opening a dialog and lets the user retry', async () => {
    installServer(newServer({ preview: () => envelope({ code: 'CLUSTER_UNAVAILABLE', message: 'The Kubernetes API is unavailable.' }, 503) }))
    renderHarness({ rows: pods('a') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not check the selection')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(screen.getByTestId('busy')).toHaveTextContent('false')
  })

  it('keeps the confirmation open and shows the error when starting fails', async () => {
    installServer(newServer({
      preview: () => envelope(preview([item('a')])),
      start: () => envelope({ code: 'BUSY', message: 'Too many bulk operations are running. Wait for one to finish.' }, 429),
    }))
    renderHarness({ rows: pods('a') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('checkbox'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    expect(await within(await screen.findByRole('alertdialog')).findByRole('alert')).toHaveTextContent('Too many bulk operations are running')
  })
})

describe('progress and results', () => {
  it('shows progress while running, offers to cancel the rest, and keeps results after the operation ends', async () => {
    let phase: 'running' | 'canceled' = 'running'
    const server = newServer({
      preview: () => envelope(preview([item('a'), item('b'), item('c')])),
      start: () => envelope(operation([result('a', 'deleting'), result('b', 'pending'), result('c', 'pending')], 'running')),
      poll: () => envelope(phase === 'running'
        ? operation([result('a', 'deleted'), result('b', 'deleting'), result('c', 'pending')], 'running')
        : operation([result('a', 'deleted'), result('b', 'deleted'), result('c', 'canceled')], 'canceled')),
      cancel: () => { phase = 'canceled'; return envelope(operation([result('a', 'deleted'), result('b', 'deleted'), result('c', 'canceled')], 'canceled')) },
    })
    installServer(server)
    const onFinished = vi.fn()
    renderHarness({ rows: pods('a', 'b', 'c'), onFinished })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('checkbox'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    const progress = await screen.findByRole('dialog', { name: 'Deleting 3 Pods' })
    expect(within(progress).getByRole('progressbar')).toHaveAttribute('aria-valuemax', '3')
    expect(onFinished).not.toHaveBeenCalled()
    fireEvent.click(within(progress).getByRole('button', { name: 'Cancel remaining' }))
    const finished = await screen.findByRole('dialog', { name: 'Canceled after 2 objects' })
    expect(server.cancels).toBe(1)
    expect(within(finished).getByRole('button', { name: 'Close' })).toBeInTheDocument()
    expect(finished).toHaveTextContent('Canceled')
    await waitFor(() => expect(onFinished).toHaveBeenCalledTimes(1))
    fireEvent.click(within(finished).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByTestId('busy')).toHaveTextContent('false')
  })

  it('does not allow a second delete while one is open', async () => {
    installServer(newServer({
      preview: () => envelope(preview([item('a')])),
      start: () => envelope(operation([result('a', 'deleting')], 'running')),
      poll: () => envelope(operation([result('a', 'deleting')], 'running')),
    }))
    renderHarness({ rows: pods('a') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('checkbox'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await screen.findByRole('dialog', { name: 'Deleting 1 Pod' })
    expect(screen.getByTestId('busy')).toHaveTextContent('true')
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  })
})

describe('changing the environment', () => {
  it('discards the confirmation when the context changes, so a delete cannot continue elsewhere', async () => {
    const server = newServer({ preview: () => envelope(preview([item('a')])) })
    installServer(server)
    const view = renderHarness({ rows: pods('a') })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    await screen.findByRole('alertdialog')
    act(() => view.rerender({ rows: pods('a'), current: { ...selection, context: 'production', cluster: 'prod-cluster', generation: 'gen_2' } }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())
    expect(server.starts).toHaveLength(0)
  })

  it('does nothing without a selected cluster', async () => {
    const server = newServer({})
    installServer(server)
    renderHarness({ rows: pods('a'), current: null })
    fireEvent.click(screen.getByRole('button', { name: 'Delete selected' }))
    expect(server.previews).toHaveLength(0)
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })
})
