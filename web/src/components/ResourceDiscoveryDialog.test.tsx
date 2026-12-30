import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'

import type { DynamicResource, ResourceDiscovery, SelectionSummary } from '../api/types'
import { ResourceDiscoveryDialog } from './ResourceDiscoveryDialog'
import { catalogQueryKey } from './resource/useResourceCatalog'

const selection: SelectionSummary = { clusterProfileId: 1, context: 'development', cluster: 'dev-cluster', scopeId: 7, scopeName: 'Finance', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation: 'gen_1' }
const sql: DynamicResource = { group: 'sql.cnrm.cloud.google.com', version: 'v1beta1', resource: 'sqldatabases', kind: 'SQLDatabase', namespaced: true, shortNames: ['sqldb'], preferred: true }
const cert: DynamicResource = { group: 'cert-manager.io', version: 'v1', resource: 'certificates', kind: 'Certificate', namespaced: true, shortNames: ['cert'], preferred: true }

const catalog = (overrides: Partial<ResourceDiscovery> = {}): ResourceDiscovery => ({
  resources: [sql, cert], failures: [], truncated: false, syncedAt: new Date(Date.now() - 3 * 60_000).toISOString(), fresh: true, syncing: false, origin: 'memory', source: 'aggregated', added: 0, removed: 0, ...overrides,
})

function envelope(data: unknown): Response {
  return new Response(JSON.stringify({ data, meta: { generation: selection.generation } }), { status: 200, headers: { 'Content-Type': 'application/json' } })
}

beforeAll(() => {
  HTMLDialogElement.prototype.showModal ??= function showModal() { this.setAttribute('open', '') }
  HTMLDialogElement.prototype.close ??= function close() { this.removeAttribute('open') }
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

function renderDialog(options: { client?: QueryClient; onAdd?: (resource: DynamicResource) => Promise<void>; views?: DynamicResource[] } = {}) {
  const client = options.client ?? new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const onAdd = options.onAdd ?? vi.fn(async () => {})
  render(<QueryClientProvider client={client}><ResourceDiscoveryDialog selection={selection} views={options.views ?? []} busy={false} maxViews={32} onClose={() => {}} onAdd={onAdd} /></QueryClientProvider>)
  return { client, onAdd }
}

describe('Add custom resource', () => {
  it('shows the cached catalog immediately, before any request completes', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    client.setQueryData(catalogQueryKey(selection), catalog())
    renderDialog({ client })
    // Synchronous: fetch never resolves in this test, so this can only come from the cache.
    expect(screen.getByRole('button', { name: 'Pin SQLDatabase sql.cnrm.cloud.google.com v1beta1' })).toBeInTheDocument()
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('Last synced 3m ago')
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('aggregated discovery')
  })

  it('filters locally as the user types, by name, Kind, alias, group and version', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog())
    renderDialog({ client })
    const search = screen.getByRole('searchbox', { name: 'Search available resources' })
    for (const [query, expected, absent] of [['sqldb', 'SQLDatabase', 'Certificate'], ['cert-manager', 'Certificate', 'SQLDatabase'], ['v1beta1', 'SQLDatabase', 'Certificate'], ['Certificate', 'Certificate', 'SQLDatabase']] as const) {
      fireEvent.change(search, { target: { value: query } })
      expect(screen.queryByRole('button', { name: new RegExp(`^Pin ${expected} `) })).toBeInTheDocument()
      expect(screen.queryByRole('button', { name: new RegExp(`^Pin ${absent} `) })).not.toBeInTheDocument()
    }
  })

  it('never calls a stale catalog current and says when the data is cached', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog({ fresh: false, origin: 'disk', syncedAt: new Date(Date.now() - 3 * 3_600_000).toISOString() }))
    renderDialog({ client })
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('Last synced 3h ago')
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('restored from the local cache')
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('may be out of date')
  })

  it('keeps the list visible and reports the failure when a sync fails', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog({ fresh: false, lastError: { groupVersion: '', code: 'UPSTREAM_TIMEOUT', message: 'The Kubernetes API request timed out.' } }))
    renderDialog({ client })
    expect(screen.getByRole('note')).toHaveTextContent('The last sync failed (UPSTREAM_TIMEOUT). Showing the last valid catalog from 3m ago.')
    expect(screen.getByRole('button', { name: /^Pin SQLDatabase/ })).toBeInTheDocument()
  })

  it('shows added and removed resources since the previous sync', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog({ added: 3, removed: 1 }))
    renderDialog({ client })
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('+3 / −1 since the previous sync')
  })

  it('Sync resources replaces the catalog without emptying the list while it runs', async () => {
    let finish: (response: Response) => void = () => {}
    const fetchMock = vi.fn((input: string | URL | Request) => {
      if (String(input).includes('refresh=true')) return new Promise<Response>(resolve => { finish = resolve })
      return new Promise<Response>(() => {})
    })
    vi.stubGlobal('fetch', fetchMock)
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog())
    renderDialog({ client })
    fireEvent.click(screen.getByRole('button', { name: 'Sync resources' }))
    expect(await screen.findByRole('button', { name: 'Syncing…' })).toBeDisabled()
    expect(screen.getByRole('button', { name: /^Pin SQLDatabase/ })).toBeInTheDocument()
    finish(envelope(catalog({ resources: [sql], added: 0, removed: 1, syncedAt: new Date().toISOString() })))
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Pin Certificate/ })).not.toBeInTheDocument())
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('Last synced just now')
    expect(screen.getByTestId('catalog-sync-info')).toHaveTextContent('−1')
  })

  it('lets the user register a resource by GVR while discovery is still running', async () => {
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(envelope({ resources: [], failures: [], truncated: false, syncedAt: null, fresh: false, syncing: true, origin: 'none', added: 0, removed: 0 }))))
    const { onAdd } = renderDialog()
    expect(await screen.findByText('Discovering resources in the background…')).toBeInTheDocument()
    fireEvent.click(screen.getByText('Add by Group, Version and Resource'))
    fireEvent.change(screen.getByLabelText('Group'), { target: { value: 'Config.Example.com' } })
    fireEvent.change(screen.getByLabelText('Version'), { target: { value: 'v1alpha1' } })
    fireEvent.change(screen.getByLabelText('Resource (plural)'), { target: { value: 'Widgets' } })
    fireEvent.change(screen.getByLabelText('Scope'), { target: { value: 'cluster' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add resource' }))
    await waitFor(() => expect(onAdd).toHaveBeenCalledWith({ group: 'config.example.com', version: 'v1alpha1', resource: 'widgets', kind: 'widgets', namespaced: false }))
  })

  it('refuses an invalid GVR with field messages and does not save anything', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog())
    const { onAdd } = renderDialog({ client })
    fireEvent.click(screen.getByText('Add by Group, Version and Resource'))
    fireEvent.change(screen.getByLabelText('Version'), { target: { value: '9' } })
    fireEvent.change(screen.getByLabelText('Resource (plural)'), { target: { value: '../x' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add resource' }))
    expect(await screen.findAllByRole('alert')).toHaveLength(2)
    expect(onAdd).not.toHaveBeenCalled()
  })

  it('uses the catalog Kind and scope when a manual GVR is already known', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog())
    const { onAdd } = renderDialog({ client })
    fireEvent.click(screen.getByText('Add by Group, Version and Resource'))
    fireEvent.change(screen.getByLabelText('Group'), { target: { value: 'sql.cnrm.cloud.google.com' } })
    fireEvent.change(screen.getByLabelText('Version'), { target: { value: 'v1beta1' } })
    fireEvent.change(screen.getByLabelText('Resource (plural)'), { target: { value: 'sqldatabases' } })
    fireEvent.change(screen.getByLabelText('Scope'), { target: { value: 'cluster' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add resource' }))
    await waitFor(() => expect(onAdd).toHaveBeenCalledWith(sql))
  })

  it('offers to add a pasted identity manually when nothing in the catalog matches', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog())
    renderDialog({ client })
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search available resources' }), { target: { value: 'new.example.com/v1/gadgets' } })
    fireEvent.click(screen.getByRole('button', { name: /Add “new.example.com\/v1\/gadgets” manually/ }))
    expect(screen.getByLabelText('Group')).toHaveValue('new.example.com')
    expect(screen.getByLabelText('Resource (plural)')).toHaveValue('gadgets')
  })

  it('pins the only match on Enter and disables resources that are already pinned', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    const client = new QueryClient()
    client.setQueryData(catalogQueryKey(selection), catalog())
    const { onAdd } = renderDialog({ client, views: [cert] })
    expect(screen.getByRole('button', { name: 'Pinned Certificate cert-manager.io v1' })).toBeDisabled()
    const search = screen.getByRole('searchbox', { name: 'Search available resources' })
    fireEvent.change(search, { target: { value: 'sqldb' } })
    fireEvent.keyDown(search, { key: 'Enter' })
    await waitFor(() => expect(onAdd).toHaveBeenCalledWith(sql))
    expect(within(screen.getByRole('dialog', { hidden: true })).queryByText('Certificate')).not.toBeInTheDocument()
  })
})
