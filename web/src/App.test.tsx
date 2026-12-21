import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { App } from './App'

const placeholderRoutes = [
  ['/workloads', 'Workloads'],
  ['/pods', 'Pods'],
  ['/logs', 'Logs'],
  ['/events', 'Events'],
  ['/network', 'Network'],
  ['/config', 'Configuration'],
  ['/settings', 'Settings'],
] as const

function json(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(status < 400 ? { data } : data), { status, headers: { 'Content-Type': 'application/json' } })
}

function localStatus() {
  return {
    version: 'test', commit: 'unknown', buildDate: 'unknown', port: 2748,
    components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map((key) => [key, { status: key === 'application' ? 'healthy' : 'unknown', code: 'TEST', message: 'test', checkedAt: null }])),
    selection: null,
  }
}

function renderApp(path = '/', extra?: React.ReactNode, client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        {extra}
        <App />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.localStorage.clear()
  window.sessionStorage.clear()
})

describe('application shell', () => {
  it('renders the accessible loading state while bootstrap is pending', async () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => undefined)))
    renderApp()

    const panel = await screen.findByRole('status', { name: 'Preparing the local workspace' })
    expect(panel).toHaveAttribute('aria-live', 'polite')
    expect(panel).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByRole('navigation', { name: 'Primary navigation' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Open command center' }))
    expect(screen.getByRole('dialog', { name: 'Command center' })).toBeInTheDocument()
  })

  it('shows the empty context state without persisting remote data', async () => {
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
      if (String(input) === '/api/v1/cluster/profiles') {
        return Promise.resolve(json([]))
      }
      return Promise.resolve(json(localStatus()))
    }))

    renderApp()

    expect(await screen.findByRole('heading', { name: 'Choose a Kubernetes context' })).toBeInTheDocument()
    expect(screen.getByRole('navigation', { name: 'Primary navigation' })).toBeInTheDocument()
    expect(window.localStorage).toHaveLength(0)
    expect(window.sessionStorage).toHaveLength(0)
  })

  it('renders an offline state when the local API cannot be reached', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('offline')))
    renderApp()
    expect(await screen.findByRole('heading', { name: 'The local API is unavailable' })).toBeInTheDocument()
  })

  it('updates the header and overview from the active in-memory selection', async () => {
    const selected = {
      ...localStatus(),
      selection: {
        clusterProfileId: 1, context: 'development', cluster: 'dev-cluster', scopeId: 7,
        scopeName: 'Finance', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'payments',
        namespaceCount: 3, generation: 'gen_42',
      },
    }
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => Promise.resolve(
      String(input) === '/api/v1/cluster/profiles' ? json([]) : json(selected),
    )))
    renderApp()

    expect(await screen.findByRole('heading', { name: 'Cluster overview' })).toBeInTheDocument()
    expect(screen.getByText('development / Finance')).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: 'Namespace scope' })).toHaveAttribute('title', expect.stringContaining('dev-cluster'))
    expect(window.localStorage).toHaveLength(0)
    expect(window.sessionStorage).toHaveLength(0)
  })

  it('renders a distinct error state when the local API rejects the request', async () => {
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(json({
      code: 'INTERNAL',
      message: 'Internal server error.',
      requestId: 'req_test',
    }, 500))))
    renderApp()

    expect(await screen.findByRole('heading', { name: 'The local API returned an error' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'The local API is unavailable' })).not.toBeInTheDocument()
  })

  it('renders every placeholder route on a direct deep link', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('offline')))
    for (const [path, title] of placeholderRoutes) {
      const view = renderApp(path)
      expect(await screen.findByRole('heading', { name: title })).toBeInTheDocument()
      view.unmount()
    }
  })

  it('exposes the exact static application routes in the topbar command center', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('offline')))
    renderApp()

    fireEvent.click(screen.getByRole('button', { name: 'Open command center' }))
    const optionTexts = within(screen.getByRole('dialog', { name: 'Command center' })).getAllByRole('option').map((option) => option.textContent)
    expect(optionTexts).toEqual([
      expect.stringContaining('Overview'),
      expect.stringContaining('Nodes'),
      expect.stringContaining('Events'),
      expect.stringContaining('Namespaces'),
      expect.stringContaining('Leases'),
      expect.stringContaining('Workloads'),
      expect.stringContaining('Deployments'),
      expect.stringContaining('Pods'),
      expect.stringContaining('ReplicaSets'),
      expect.stringContaining('DaemonSets'),
      expect.stringContaining('StatefulSets'),
      expect.stringContaining('Jobs'),
      expect.stringContaining('CronJobs'),
      expect.stringContaining('Releases'),
      expect.stringContaining('Services'),
      expect.stringContaining('Endpoints'),
      expect.stringContaining('EndpointSlices'),
      expect.stringContaining('Ingresses'),
      expect.stringContaining('IngressClasses'),
      expect.stringContaining('NetworkPolicies'),
      expect.stringContaining('Gateway API'),
      expect.stringContaining('Port Forwarding'),
      expect.stringContaining('ConfigMaps'),
      expect.stringContaining('Secrets'),
      expect.stringContaining('ResourceQuotas'),
      expect.stringContaining('LimitRanges'),
      expect.stringContaining('HorizontalPodAutoscalers'),
      expect.stringContaining('PodDisruptionBudgets'),
      expect.stringContaining('Add Custom Resource'),
      expect.stringContaining('PersistentVolumes'),
      expect.stringContaining('PersistentVolumeClaims'),
      expect.stringContaining('VolumeAttachments'),
      expect.stringContaining('StorageClasses'),
      expect.stringContaining('CSINodes'),
      expect.stringContaining('CSIDrivers'),
      expect.stringContaining('ServiceAccounts'),
      expect.stringContaining('Roles'),
      expect.stringContaining('RoleBindings'),
      expect.stringContaining('ClusterRoles'),
      expect.stringContaining('ClusterRoleBindings'),
      expect.stringContaining('Permissions'),
      expect.stringContaining('CVEs'),
      expect.stringContaining('Logs'),
      expect.stringContaining('CustomResourceDefinitions'),
      expect.stringContaining('PriorityClasses'),
      expect.stringContaining('RuntimeClasses'),
      expect.stringContaining('Mutating Webhooks'),
      expect.stringContaining('Validating Webhooks'),
      expect.stringContaining('Settings'),
    ])

    fireEvent.change(screen.getByRole('combobox', { name: 'Search pages and resources' }), { target: { value: 'rbac' } })
    expect(screen.getByRole('option', { name: /Permissions/ })).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('option', { name: /Overview/ })).not.toBeInTheDocument())
  })

  it('finds current-context pins by their short names and follows pin changes', async () => {
    const selection = {
      clusterProfileId: 1, context: 'development', cluster: 'dev-cluster', scopeId: 7,
      scopeName: 'Payments', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'payments',
      namespaceCount: 1, generation: 'gen_42',
    }
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
      if (String(input) === '/api/v1/status') return Promise.resolve(json({ ...localStatus(), selection }))
      return Promise.resolve(json([]))
    }))
    const pin = { kind: 'SQLDatabase', group: 'sql.example.com', version: 'v1', resource: 'sqldatabases', namespaced: true, shortNames: ['sqldb'] }
    const preferences = {
      customViews: [
        { clusterProfileId: 1, context: 'development', cluster: 'dev-cluster', items: [pin] },
        { clusterProfileId: 1, context: 'staging', cluster: 'stage-cluster', items: [{ ...pin, kind: 'OtherDatabase' }] },
      ],
    }
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    client.setQueryData(['preferences'], preferences)
    function CurrentPath() {
      return <output aria-label="Current path">{useLocation().pathname}</output>
    }
    renderApp('/', <CurrentPath />, client)

    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })
    expect(await screen.findByRole('option', { name: /SQLDatabase/ })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /OtherDatabase/ })).not.toBeInTheDocument()

    const input = screen.getByRole('combobox', { name: 'Search pages and resources' })
    fireEvent.change(input, { target: { value: 'sqldb' } })
    const dialog = within(screen.getByRole('dialog', { name: 'Command center' }))
    await waitFor(() => expect(dialog.getAllByRole('option')).toHaveLength(1))
    expect(screen.getByRole('option', { name: /SQLDatabase/ })).toBeInTheDocument()

    await act(async () => { client.setQueryData(['preferences'], { customViews: preferences.customViews.slice(1) }) })
    await waitFor(() => expect(dialog.queryByRole('option', { name: /SQLDatabase/ })).not.toBeInTheDocument())
    await act(async () => { client.setQueryData(['preferences'], preferences) })
    expect(await dialog.findByRole('option', { name: /SQLDatabase/ })).toBeInTheDocument()

    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(screen.getByRole('status', { name: 'Current path' })).toHaveTextContent('/custom-resources/sql.example.com/v1/sqldatabases/n'))
  })

  it('globally refreshes only explicitly allowlisted active read queries', async () => {
    const unsafeQuery = vi.fn().mockResolvedValue('unsafe-result')
    const fetch = vi.fn((input: string | URL | Request) => Promise.resolve(
      String(input) === '/api/v1/cluster/profiles' ? json([]) : json(localStatus()),
    ))
    vi.stubGlobal('fetch', fetch)

    function UnsafeActiveQuery() {
      useQuery({ queryKey: ['future-unreviewed-query'], queryFn: unsafeQuery })
      return null
    }

    renderApp('/', <UnsafeActiveQuery />)
    await screen.findByRole('heading', { name: 'Choose a Kubernetes context' })
    await waitFor(() => expect(unsafeQuery).toHaveBeenCalledOnce())
    const statusCalls = () => fetch.mock.calls.filter(([input]) => String(input) === '/api/v1/status').length
    const statusCallsBeforeRefresh = statusCalls()

    expect(fireEvent.keyDown(document.body, { key: 'r', ctrlKey: true })).toBe(false)
    await waitFor(() => expect(statusCalls()).toBeGreaterThan(statusCallsBeforeRefresh))
    expect(unsafeQuery).toHaveBeenCalledOnce()
  })

  it('renders the explicit not-found error route', () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('offline')))
    renderApp('/not-a-kubepeep-route')

    const heading = screen.getByRole('heading', { name: 'Page not found' })
    expect(heading.closest('section')).toHaveAttribute('aria-live', 'assertive')
    // Groups start collapsed; expand Cluster to reach the Overview link.
    fireEvent.click(screen.getByRole('button', { name: 'Cluster' }))
    expect(screen.getAllByRole('link', { name: 'Overview' }).length).toBeGreaterThan(0)
  })
})

