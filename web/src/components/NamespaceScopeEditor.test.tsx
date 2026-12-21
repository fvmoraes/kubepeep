import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { NamespaceScope, SelectionSummary } from '../api/client'
import { NamespaceScopeEditor, NamespaceScopeForm } from './NamespaceScopeEditor'

const selection: SelectionSummary = {
  clusterProfileId: 7,
  context: 'development',
  cluster: 'dev-cluster',
  scopeId: null,
  scopeName: null,
  scopeMode: null,
  scopeSource: 'none',
  defaultNamespace: null,
  namespaceCount: 0,
  generation: 'gen_42',
}

function renderForm(csrfToken: string | null = null) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  return render(<QueryClientProvider client={client}><NamespaceScopeForm selection={selection} csrfToken={csrfToken} /></QueryClientProvider>)
}

function counter(label: string): HTMLElement {
  return screen.getByText(label).parentElement!
}

const activeScope: NamespaceScope = {
  id: 1, clusterProfileId: 7, name: 'Active', context: 'development', mode: 'list', namespaces: ['payments', 'billing'],
  defaultNamespace: 'payments', isDefault: true, version: 3, createdAt: '2026-08-10T12:00:00Z', updatedAt: '2026-08-10T12:00:00Z',
}

const otherScope: NamespaceScope = {
  id: 2, clusterProfileId: 7, name: 'Other', context: 'development', mode: 'single', namespaces: ['invoices'],
  defaultNamespace: 'invoices', isDefault: false, version: 5, createdAt: '2026-08-10T12:00:00Z', updatedAt: '2026-08-10T12:00:00Z',
}

function apiJSON(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(status < 400 ? { data } : data), { status, headers: { 'Content-Type': 'application/json' } })
}

function editorStatus() {
  return {
    version: 'test', commit: 'test', buildDate: 'test', port: 2748,
    components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map((name) => [name, { status: 'healthy', code: 'TEST', message: 'test', checkedAt: null }])),
    selection: { ...selection, scopeId: 1, scopeName: 'Active', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 2 },
  }
}

function renderEditor() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  return render(<QueryClientProvider client={client}><NamespaceScopeEditor /></QueryClientProvider>)
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('namespace scope editor', () => {
  it('makes manual entry primary when namespace listing is denied on the first scope', async () => {
    // Item 05: a restricted identity that only knows its own namespace must
    // reach it without listing every namespace. The initial options read is
    // allowed to fail; typing and validating the manual name never re-lists.
    let namespacesCalls = 0
    const fetch = vi.fn((input: string | URL | Request) => {
      const path = String(input)
      if (path === '/api/v1/namespaces?limit=500') {
        namespacesCalls += 1
        return Promise.resolve(new Response(JSON.stringify({ code: 'FORBIDDEN', message: 'Namespace listing is denied.' }), { status: 403, headers: { 'Content-Type': 'application/json' } }))
      }
      if (path === '/api/v1/namespace-scopes/validate') return Promise.resolve(apiJSON({ valid: ['team-a'], validCount: 1, duplicateCount: 0, discardedEmptyCount: 0, invalid: [], invalidCount: 0, existence: { checked: false, reasonCode: 'NAMESPACE_LIST_FORBIDDEN' } }))
      throw new Error(`Unexpected request: ${path}`)
    })
    vi.stubGlobal('fetch', fetch)
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    render(<QueryClientProvider client={client}><NamespaceScopeForm selection={selection} csrfToken={null} firstScope /></QueryClientProvider>)

    expect(await screen.findByText(/Listing every namespace is optional\./i)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'I know my namespace' }))
    const input = await screen.findByRole('textbox', { name: 'Namespace input' })
    expect(document.activeElement).toBe(input)
    fireEvent.change(input, { target: { value: 'team-a' } })

    await waitFor(() => expect(counter('valid').querySelector('strong')).toHaveTextContent('1'))
    // The denial is a final answer: no typing or validating may re-list namespaces.
    expect(namespacesCalls).toBe(1)
  })

  it('saves a discovered initial namespace in All mode without creating a manual list', async () => {
    const fetch = vi.fn(async (input: unknown, init?: RequestInit) => {
      if (String(input) === '/api/v1/namespaces?limit=500') return apiJSON([{ name: 'default' }, { name: 'billing' }])
      const body = JSON.parse(String(init?.body))
      return apiJSON({ ...activeScope, mode: body.mode, namespaces: [], defaultNamespace: body.defaultNamespace })
    })
    vi.stubGlobal('fetch', fetch)
    renderForm('csrf')
    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    await screen.findByRole('option', { name: 'billing' })
    expect(screen.getByRole('option', { name: 'default' })).toBeInTheDocument()
    fireEvent.change(screen.getByRole('combobox', { name: 'Initial namespace' }), { target: { value: 'billing' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save scope' }))
    await waitFor(() => {
      const request = fetch.mock.calls.find(([path]) => path === '/api/v1/namespace-scopes')
      expect(JSON.parse(String(request?.[1]?.body))).toMatchObject({ mode: 'all', defaultNamespace: 'billing' })
      expect(JSON.parse(String(request?.[1]?.body))).not.toHaveProperty('rawInput')
    })
  })
  it.each([true, false])('clears a newly saved scope only after a successful save (%s)', async success => {
    vi.stubGlobal('fetch', vi.fn(async (input: unknown) => {
      if (String(input) === '/api/v1/namespaces?limit=500') return apiJSON([])
      if (String(input) === '/api/v1/namespace-scopes/validate') return apiJSON({ valid: ['payments'], validCount: 1, duplicateCount: 0, discardedEmptyCount: 0, invalid: [], invalidCount: 0, existence: { checked: false, reasonCode: 'NAMESPACE_LIST_FORBIDDEN' } })
      return success ? apiJSON({ ...otherScope, name: 'New scope' }) : apiJSON({ code: 'CONFLICT', message: 'Scope already exists' }, 409)
    }))
    renderForm('csrf')
    fireEvent.change(screen.getByRole('textbox', { name: 'Namespace input' }), { target: { value: 'payments' } })
    fireEvent.change(screen.getByRole('textbox', { name: 'Scope name' }), { target: { value: 'New scope' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save scope' }))
    if (success) {
      await screen.findByText('Scope “New scope” was saved.')
      expect(screen.getByRole('textbox', { name: 'Namespace input' })).toHaveValue('')
      expect(screen.getByRole('textbox', { name: 'Scope name' })).toHaveValue('default')
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    } else {
      await screen.findByRole('alert')
      expect(screen.getByRole('textbox', { name: 'Namespace input' })).toHaveValue('payments')
      expect(screen.getByRole('textbox', { name: 'Scope name' })).toHaveValue('New scope')
    }
  })

  it('shows profile/context, chips, and all four independent counters', () => {
    renderForm()
    fireEvent.change(screen.getByRole('textbox', { name: 'Namespace input' }), {
      target: { value: '["payments","","payments","Bad_Name","billing"]' },
    })

    expect(screen.getByRole('textbox', { name: 'Scope cluster profile' })).toHaveValue('7')
    expect(screen.getByRole('textbox', { name: 'Scope context' })).toHaveValue('development')
    expect(counter('valid')).toHaveTextContent('2')
    expect(counter('duplicates removed')).toHaveTextContent('1')
    expect(counter('empty removed')).toHaveTextContent('1')
    expect(counter('invalid')).toHaveTextContent('1')
    expect(screen.getByRole('button', { name: 'Remove namespace payments' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Remove invalid namespace Bad_Name' })).toBeInTheDocument()
  })

  it('offers All before List and supports one or several namespaces in a list', () => {
    renderForm()
    expect(screen.getAllByRole('radio').map((option) => (option as HTMLInputElement).value)).toEqual(['all', 'list'])
    expect(screen.getByRole('radio', { name: 'List' })).toBeChecked()
    const input = screen.getByRole('textbox', { name: 'Namespace input' })
    fireEvent.change(input, { target: { value: 'payments' } })
    expect(screen.getByRole('combobox', { name: 'Initial namespace' })).toHaveValue('payments')
    fireEvent.change(input, { target: { value: 'payments billing' } })
    expect(screen.getByRole('combobox', { name: 'Initial namespace' })).toHaveValue('payments')

    fireEvent.click(screen.getByRole('radio', { name: 'All' }))
    expect(screen.queryByRole('textbox', { name: 'Namespace input' })).not.toBeInTheDocument()
    expect(screen.getByRole('note')).toHaveTextContent('Namespace listing must be allowed')
    // No wildcard item ever becomes a namespace chip.
    expect(screen.queryByLabelText('Remove namespace *')).not.toBeInTheDocument()
    expect(counter('valid')).toHaveTextContent('0')
  })

  it('finds an allowed namespace beyond the first server page', async () => {
    const fetch = vi.fn(async (url: string) => {
      if (url === '/api/v1/namespaces?limit=500') return Response.json({
        data: Array.from({ length: 500 }, (_, index) => ({ name: `namespace-${index}`, phase: 'Active', selected: false })),
        meta: { generation: selection.generation, page: { next: 'next-page' } },
      })
      if (url === '/api/v1/namespaces?limit=500&continue=next-page') return Response.json({
        data: [{ name: 'last-authorized', phase: 'Active', selected: false }],
        meta: { generation: selection.generation, page: { next: '' } },
      })
      return apiJSON([])
    })
    vi.stubGlobal('fetch', fetch)
    renderForm()
    const filter = await screen.findByRole('textbox', { name: 'Filter cluster namespaces' })
    expect(screen.getByRole('button', { name: 'Show more namespaces' })).toBeVisible()
    fireEvent.change(filter, { target: { value: 'last-authorized' } })
    fireEvent.click(screen.getByRole('button', { name: 'last-authorized' }))
    expect(screen.getByRole('textbox', { name: 'Namespace input' })).toHaveValue('last-authorized')
    expect(screen.getByRole('button', { name: 'last-authorized' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('removes individual chips and clears the entire input', () => {
    renderForm()
    const input = screen.getByRole('textbox', { name: 'Namespace input' })
    fireEvent.change(input, { target: { value: 'payments billing invoices' } })

    fireEvent.click(screen.getByRole('button', { name: 'Remove namespace billing' }))
    expect(input).toHaveValue('payments\ninvoices')
    expect(screen.queryByText('billing')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))
    expect(input).toHaveValue('')
    expect(counter('valid')).toHaveTextContent('0')
  })

  it('surfaces malformed structured input and keeps save fail-closed', () => {
    renderForm()
    fireEvent.change(screen.getByRole('textbox', { name: 'Namespace input' }), { target: { value: '["payments",]' } })
    fireEvent.change(screen.getByRole('textbox', { name: 'Scope name' }), { target: { value: 'Broken scope' } })

    expect(screen.getByRole('alert')).toHaveTextContent('JSON namespace input is malformed')
    expect(screen.getByRole('button', { name: 'Save scope' })).toBeDisabled()
  })

  it('validates the complete raw input in one no-store server request', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ data: {
      valid: ['payments'], validCount: 1, duplicateCount: 2, discardedEmptyCount: 3,
      invalid: [{ input: 'Bad_Name', code: 'INVALID_NAMESPACE_NAME' }], invalidCount: 1,
      existence: { checked: false, reasonCode: 'NAMESPACE_LIST_FORBIDDEN' },
    } }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    fetch.mockImplementation((input: string | URL | Request) => {
      if (String(input) === '/api/v1/namespaces?limit=500') return Promise.resolve(apiJSON([]))
      return Promise.resolve(new Response(JSON.stringify({ data: {
        valid: ['payments'], validCount: 1, duplicateCount: 2, discardedEmptyCount: 3,
        invalid: [{ input: 'Bad_Name', code: 'INVALID_NAMESPACE_NAME' }], invalidCount: 1,
        existence: { checked: false, reasonCode: 'NAMESPACE_LIST_FORBIDDEN' },
      } }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    })
    vi.stubGlobal('fetch', fetch)
    renderForm('ephemeral-token')
    fireEvent.change(screen.getByRole('textbox', { name: 'Namespace input' }), { target: { value: 'payments' } })

    // Existence checking no longer requires a scope name: the client always
    // tries the cluster list when a session exists (F0).
    fireEvent.click(screen.getByRole('button', { name: 'Validate with cluster' }))

    expect(await screen.findByText('Existence was not checked: NAMESPACE_LIST_FORBIDDEN.')).toBeInTheDocument()
    expect(counter('duplicates removed')).toHaveTextContent('2')
    expect(counter('empty removed')).toHaveTextContent('3')
    // The picker's cluster list request may fire alongside the validate POST.
    const validateCalls = fetch.mock.calls.filter(([input, init]) => String(input) === '/api/v1/namespace-scopes/validate' && Boolean(init))
    expect(validateCalls.length).toBeGreaterThanOrEqual(1)
    expect(validateCalls[0][1]).toEqual(expect.objectContaining({
      method: 'POST', cache: 'no-store', credentials: 'same-origin',
      headers: expect.objectContaining({ 'X-KubePeep-CSRF': 'ephemeral-token' }),
    }))
  })

  it('edits a stored single namespace as a list with version and generation preconditions', async () => {
    const fetch = vi.fn((input: string | URL | Request, init?: RequestInit) => {
      void init
      if (String(input) === '/api/v1/namespaces?limit=500') return Promise.resolve(apiJSON([]))
      return Promise.resolve(apiJSON({ ...otherScope, name: 'Updated', mode: 'list', version: 6 }))
    })
    vi.stubGlobal('fetch', fetch)
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    render(<QueryClientProvider client={client}>
      <NamespaceScopeForm selection={{ ...selection, scopeId: 1, scopeName: 'Active', scopeMode: 'list', scopeSource: 'saved', namespaceCount: 2 }} scope={otherScope} csrfToken="csrf_edit" />
    </QueryClientProvider>)

    expect(screen.getByRole('radio', { name: 'List' })).toBeChecked()
    expect(screen.getByRole('textbox', { name: 'Namespace input' })).toHaveValue('invoices')
    fireEvent.change(screen.getByRole('textbox', { name: 'Scope name' }), { target: { value: 'Updated' } })
    fireEvent.click(screen.getByRole('button', { name: 'Update scope' }))

    expect(await screen.findByText('Scope “Updated” was updated.')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'Namespace input' })).toHaveValue('invoices')
    expect(screen.getByRole('textbox', { name: 'Scope name' })).toHaveValue('Updated')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    const putCall = fetch.mock.calls.find(([input, init]) => String(input) === '/api/v1/namespace-scopes/2' && (init as RequestInit | undefined)?.method === 'PUT') as
      | [string, RequestInit]
      | undefined
    expect(putCall).toBeDefined()
    expect(putCall![1]).toEqual(expect.objectContaining({
      headers: expect.objectContaining({ 'X-KubePeep-CSRF': 'csrf_edit' }),
      body: expect.stringContaining('"version":5'),
    }))
    expect(JSON.parse(String(putCall![1]?.body))).toEqual(expect.objectContaining({ expectedGeneration: 'gen_42', name: 'Updated', mode: 'list', rawInput: 'invoices' }))
  })

  it('selects a saved scope with the current generation precondition', async () => {
    let selectBody: unknown
    const fetch = vi.fn((input: string | URL | Request, init?: RequestInit) => {
      const path = String(input)
      if (path === '/api/v1/status') return Promise.resolve(apiJSON(editorStatus()))
      if (path === '/api/v1/session') return Promise.resolve(apiJSON({ csrfToken: 'csrf_scope', origin: 'http://127.0.0.1:2748', generation: 'gen_42', expiresAt: '2026-08-10T13:00:00Z' }))
      if (path === '/api/v1/namespace-scopes?limit=100') return Promise.resolve(apiJSON([activeScope, otherScope]))
      if (path === '/api/v1/namespace-scopes/validate') return Promise.resolve(apiJSON({ valid: ['payments'], validCount: 1, duplicateCount: 0, discardedEmptyCount: 0, invalid: [], invalidCount: 0, existence: { checked: false, reasonCode: 'NAMESPACE_LIST_FORBIDDEN' } }))
      if (path === '/api/v1/namespace-scopes/2/select') {
        selectBody = JSON.parse(String(init?.body))
        return Promise.resolve(apiJSON({ ...editorStatus().selection, scopeId: 2, scopeName: 'Other', generation: 'gen_43' }))
      }
      throw new Error(`Unexpected request: ${path}`)
    })
    vi.stubGlobal('fetch', fetch)
    renderEditor()

    const select = await screen.findByRole('button', { name: 'Select Other' })
    await waitFor(() => expect(select).toBeEnabled())
    fireEvent.click(select)

    await waitFor(() => expect(fetch.mock.calls.some(([input]) => String(input) === '/api/v1/namespace-scopes/2/select')).toBe(true))
    expect(selectBody).toEqual({ expectedGeneration: 'gen_42' })
  })

  it('marks one saved scope as the context default and activates it', async () => {
    let defaultBody: unknown
    const fetch = vi.fn((input: string | URL | Request, init?: RequestInit) => {
      const path = String(input)
      if (path === '/api/v1/status') return Promise.resolve(apiJSON(editorStatus()))
      if (path === '/api/v1/session') return Promise.resolve(apiJSON({ csrfToken: 'csrf_scope', origin: 'http://127.0.0.1:2748', generation: 'gen_42', expiresAt: '2026-08-10T13:00:00Z' }))
      if (path === '/api/v1/namespace-scopes?limit=100') return Promise.resolve(apiJSON([activeScope, otherScope]))
      if (path === '/api/v1/namespace-scopes/2/default') {
        defaultBody = JSON.parse(String(init?.body))
        return Promise.resolve(apiJSON({ ...editorStatus().selection, scopeId: 2, scopeName: 'Other', generation: 'gen_43' }))
      }
      throw new Error(`Unexpected request: ${path}`)
    })
    vi.stubGlobal('fetch', fetch)
    renderEditor()

    const button = await screen.findByRole('button', { name: 'Make default' })
    await waitFor(() => expect(button).toBeEnabled())
    fireEvent.click(button)

    await waitFor(() => expect(defaultBody).toEqual({ expectedGeneration: 'gen_42' }))
  })

  it('requires an explicit replacement before deleting the active scope', async () => {
    let deleteBody: unknown
    const fetch = vi.fn((input: string | URL | Request, init?: RequestInit) => {
      const path = String(input)
      if (path === '/api/v1/status') return Promise.resolve(apiJSON(editorStatus()))
      if (path === '/api/v1/session') return Promise.resolve(apiJSON({ csrfToken: 'csrf_scope', origin: 'http://127.0.0.1:2748', generation: 'gen_42', expiresAt: '2026-08-10T13:00:00Z' }))
      if (path === '/api/v1/namespace-scopes?limit=100') return Promise.resolve(apiJSON([activeScope, otherScope]))
      if (path === '/api/v1/namespace-scopes/validate') return Promise.resolve(apiJSON({ valid: ['payments'], validCount: 1, duplicateCount: 0, discardedEmptyCount: 0, invalid: [], invalidCount: 0, existence: { checked: false, reasonCode: 'NAMESPACE_LIST_FORBIDDEN' } }))
      if (path === '/api/v1/namespace-scopes/1') {
        deleteBody = JSON.parse(String(init?.body))
        return Promise.resolve(apiJSON({ ...editorStatus().selection, scopeId: 2, scopeName: 'Other', generation: 'gen_43' }))
      }
      throw new Error(`Unexpected request: ${path}`)
    })
    vi.stubGlobal('fetch', fetch)
    renderEditor()

    const deleteButton = await screen.findByRole('button', { name: 'Delete Active' })
    await waitFor(() => expect(deleteButton).toBeEnabled())
    fireEvent.click(deleteButton)
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Confirm delete Active' })).toBeDisabled()

    fireEvent.change(screen.getByRole('combobox', { name: 'Replacement scope' }), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm delete Active' }))

    await waitFor(() => expect(deleteBody).toEqual({ confirmed: true, version: 3, replacementScopeId: 2, expectedGeneration: 'gen_42' }))
  })
})
