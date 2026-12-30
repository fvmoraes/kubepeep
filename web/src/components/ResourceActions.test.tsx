import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router'

import type { PodDetail, SelectionSummary, WorkloadDetail } from '../api/types'
import { PodActions, WorkloadActions } from './ResourceActions'
import { workloadActionCatalog, type WorkloadActionID } from './workloadActionCatalog'
import { ToastProvider } from './ui/Toast'

function json(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(status < 400 ? { data } : data), { status, headers: { 'Content-Type': 'application/json' } })
}

const selection: SelectionSummary = { clusterProfileId: 1, context: 'development', cluster: 'dev-cluster', scopeId: 7, scopeName: 'Finance', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation: 'gen_42' }

const workload: WorkloadDetail = {
  metadata: { namespace: 'payments', name: 'api', uid: 'uid-api', resourceVersion: '17', creationTimestamp: '2026-08-17T10:00:00Z', labels: {} },
  kind: 'Deployment', ready: 2, desired: 3, available: 2, updated: 3, status: 'Degraded', selector: { app: 'api' }, restartAt: null, conditions: [], containers: [{ name: 'api', image: 'example/api:1', ports: [] }], related: [],
}

const pod: PodDetail = {
  metadata: { namespace: 'payments', name: 'api-abc', uid: 'uid-pod', resourceVersion: '19', creationTimestamp: '2026-08-17T10:00:00Z', labels: {} },
  summary: { namespace: 'payments', name: 'api-abc', status: 'Running', ready: { current: 1, desired: 1 }, restarts: 0, node: 'worker-1', ip: '10.0.0.2', owner: { kind: 'ReplicaSet', name: 'api-xyz' }, ageSeconds: 60, problematic: false },
  conditions: [], containers: [{ spec: { name: 'api', image: 'example/api:1', ports: [] }, type: 'regular', ready: true, restartCount: 0, state: 'running', reason: null }], initContainers: [], ephemeralContainers: [], relatedEvents: [],
}

function wrapper(client: QueryClient, child: React.ReactNode) {
  return <QueryClientProvider client={client}><MemoryRouter><ToastProvider>{child}</ToastProvider></MemoryRouter></QueryClientProvider>
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.localStorage.clear()
  window.sessionStorage.clear()
})

describe('generation-bound authorized actions', () => {
  it('keeps unknown or denied workload capabilities disabled even without confirmation', async () => {
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
      const path = String(input)
      if (path.startsWith('/api/v1/permissions?')) return Promise.resolve(json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
        { capabilityId: 'deployments.restart', decision: 'denied' },
        { capabilityId: 'deployments.scale', decision: 'unknown' },
      ] }))
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    render(wrapper(client, <WorkloadActions detail={workload} selection={selection} />))

    expect(await screen.findByText(/denied by Kubernetes/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Restart Deployment' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Apply replicas' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Delete Deployment' })).toBeDisabled()
  })

  it('sends confirmed restart with CSRF and a fresh idempotency key', async () => {
    let restartInit: RequestInit | undefined
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request, init?: RequestInit) => {
      const path = String(input)
      if (path.startsWith('/api/v1/permissions?')) return Promise.resolve(json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
        { capabilityId: 'deployments.restart', decision: 'allowed' }, { capabilityId: 'deployments.scale', decision: 'allowed' },
        { capabilityId: 'deployments.delete', decision: 'allowed' },
      ] }))
      if (path === '/api/v1/session') return Promise.resolve(json({ csrfToken: 'csrf-action', origin: 'http://127.0.0.1:2748', generation: 'gen_42', expiresAt: '2026-08-17T18:00:00Z' }))
      if (path === '/api/v1/workloads/deployments/payments/api/restart') {
        restartInit = init
        return Promise.resolve(json({ accepted: true, action: 'restart', target: {}, generation: 'gen_42', resourceVersion: '18' }))
      }
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    const invalidateQueries = vi.spyOn(client, 'invalidateQueries')
    render(wrapper(client, <WorkloadActions detail={workload} selection={selection} />))

    const restartButton = await screen.findByRole('button', { name: 'Restart Deployment' })
    await waitFor(() => expect(restartButton).toBeEnabled())
    fireEvent.click(restartButton)
    const restartDialog = screen.getByRole('alertdialog', { name: 'Restart Deployment' })
    fireEvent.click(within(restartDialog).getByRole('checkbox'))
    fireEvent.click(within(restartDialog).getByRole('button', { name: 'Restart Deployment' }))

    expect(await screen.findByRole('status')).toHaveTextContent(/restart accepted/i)
    expect(invalidateQueries).toHaveBeenCalledWith({ queryKey: ['action-permissions', 'gen_42'] })
    expect(restartInit?.headers).toEqual(expect.objectContaining({ 'X-KubePeep-CSRF': 'csrf-action', 'Idempotency-Key': expect.stringMatching(/^kp-[0-9a-f]{32}$/) }))
    expect(JSON.parse(String(restartInit?.body))).toEqual(expect.objectContaining({ confirmed: true, expectedGeneration: 'gen_42', expectedResourceVersion: '17', consequenceCode: 'RECREATE_WORKLOAD_PODS' }))
  })

  it('refreshes capability hints immediately when execution is denied with 403', async () => {
    let permissionCalls = 0
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
      const path = String(input)
      if (path.startsWith('/api/v1/permissions?')) {
        permissionCalls += 1
        const permission = permissionCalls === 1 ? 'allowed' : 'denied'
        return Promise.resolve(json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
          { capabilityId: 'deployments.restart', decision: permission }, { capabilityId: 'deployments.scale', decision: permission },
          { capabilityId: 'deployments.delete', decision: permission },
        ] }))
      }
      if (path === '/api/v1/session') return Promise.resolve(json({ csrfToken: 'csrf-action', origin: 'http://127.0.0.1:2748', generation: 'gen_42', expiresAt: '2026-08-17T18:00:00Z' }))
      if (path === '/api/v1/workloads/deployments/payments/api/restart') {
        return Promise.resolve(json({ code: 'ACTION_FORBIDDEN', message: 'Kubernetes denied the action.' }, 403))
      }
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    const invalidateQueries = vi.spyOn(client, 'invalidateQueries')
    render(wrapper(client, <WorkloadActions detail={workload} selection={selection} />))

    const restartButton = await screen.findByRole('button', { name: 'Restart Deployment' })
    await waitFor(() => expect(restartButton).toBeEnabled())
    fireEvent.click(restartButton)
    const restartDialog = screen.getByRole('alertdialog', { name: 'Restart Deployment' })
    fireEvent.click(within(restartDialog).getByRole('checkbox'))
    fireEvent.click(within(restartDialog).getByRole('button', { name: 'Restart Deployment' }))

    // The denial surfaces in the toast; denied capabilities also render their
    // own PermissionHint alerts now, so scope by the failure text.
    expect(await screen.findByText(/ACTION_FORBIDDEN/)).toBeInTheDocument()
    await waitFor(() => expect(permissionCalls).toBeGreaterThan(1))
    expect(screen.getByRole('button', { name: 'Restart Deployment' })).toBeDisabled()
    expect(invalidateQueries).toHaveBeenCalledWith({ queryKey: ['action-permissions', 'gen_42'] })
  })

  it('deletes a workload through the shared flow with the reinforced confirmation the server asks for', async () => {
    const calls: Array<{ path: string; body?: Record<string, unknown> }> = []
    const previewItem = { collection: 'deployments', kind: 'Deployment', namespace: 'payments', name: 'api', uid: 'uid-api', risk: 2, riskReason: 'not_recreated', terminating: false, finalizers: [], permission: 'allowed' }
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request, init?: RequestInit) => {
      const path = String(input)
      const body = init?.body ? JSON.parse(String(init.body)) : undefined
      calls.push({ path, body })
      if (path.startsWith('/api/v1/permissions?')) return Promise.resolve(json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
        { capabilityId: 'deployments.restart', decision: 'allowed' }, { capabilityId: 'deployments.scale', decision: 'allowed' }, { capabilityId: 'deployments.delete', decision: 'allowed' },
      ] }))
      if (path === '/api/v1/session') return Promise.resolve(json({ csrfToken: 'csrf-action', origin: 'http://127.0.0.1:2748', generation: 'gen_42', expiresAt: '2026-08-17T18:00:00Z' }))
      if (path === '/api/v1/bulk-delete/preview') return Promise.resolve(json({ generation: 'gen_42', context: 'development', cluster: 'dev', level: 2, confirmWord: 'DELETE', namespaces: ['payments'], kinds: ['Deployment'], items: [previewItem], warnings: [] }))
      if (path === '/api/v1/bulk-delete') return Promise.resolve(json({ id: 'bulk_1', state: 'completed', generation: 'gen_42', level: 2, total: 1, done: 1, succeeded: 1, failed: 0, skipped: 0, results: [{ collection: 'deployments', kind: 'Deployment', namespace: 'payments', name: 'api', status: 'deleted' }], startedAt: 'x', finishedAt: 'y' }))
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    render(wrapper(client, <WorkloadActions detail={workload} selection={selection} />))

    const remove = await screen.findByRole('button', { name: 'Delete Deployment' })
    await waitFor(() => expect(remove).toBeEnabled())
    fireEvent.click(remove)
    const dialog = await screen.findByRole('alertdialog')
    const confirm = within(dialog).getByRole('button', { name: /^Delete/ })
    expect(confirm).toBeDisabled()
    fireEvent.click(within(dialog).getByRole('checkbox'))
    expect(confirm).toBeDisabled()
    fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'DELETE' } })
    expect(confirm).toBeEnabled()
    fireEvent.click(confirm)

    await waitFor(() => expect(calls.some((call) => call.path === '/api/v1/bulk-delete')).toBe(true))
    const start = calls.find((call) => call.path === '/api/v1/bulk-delete')?.body
    expect(start).toEqual(expect.objectContaining({ confirmed: true, acknowledged: true, typedConfirmation: 'DELETE', expectedGeneration: 'gen_42' }))
    expect(start?.items).toEqual([expect.objectContaining({ collection: 'deployments', namespace: 'payments', name: 'api', uid: 'uid-api' })])
  })

  it('opens exec only from an ephemeral ticket, echoes heartbeat, and closes on generation change', async () => {
    class MockWebSocket {
      static OPEN = 1
      static instances: MockWebSocket[] = []
      readonly url: string
      readonly protocols: string[]
      readyState = MockWebSocket.OPEN
      binaryType = ''
      onmessage: ((event: MessageEvent) => void) | null = null
      onerror: (() => void) | null = null
      onclose: (() => void) | null = null
      send = vi.fn()
      close = vi.fn()
      constructor(url: string, protocols: string[]) { this.url = url; this.protocols = protocols; MockWebSocket.instances.push(this) }
    }
    vi.stubGlobal('WebSocket', MockWebSocket)
    let currentGeneration = 'gen_42'
    let forward: unknown = null
    let preferences = { portForwards: [] }
    let portForwardInit: RequestInit | undefined
    let execInit: RequestInit | undefined
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request, init?: RequestInit) => {
      const path = String(input)
      if (path === '/api/v1/port-forwards') return Promise.resolve(json(forward ? [forward] : []))
      if (path === '/api/v1/preferences') { if (init?.method === 'PUT') preferences = JSON.parse(String(init.body)); return Promise.resolve(json(preferences)) }
      if (path.startsWith('/api/v1/permissions?')) return Promise.resolve(json({ generation: currentGeneration, complete: true, truncated: false, errors: [], decisions: [
        { capabilityId: 'pods.delete', decision: 'allowed' }, { capabilityId: 'pods.exec.create', decision: 'allowed' }, { capabilityId: 'pods.portforward.create', decision: 'allowed' },
      ] }))
      if (path === '/api/v1/session') return Promise.resolve(json({ csrfToken: 'csrf-pod', origin: 'http://127.0.0.1:2748', generation: currentGeneration, expiresAt: '2026-08-17T18:00:00Z' }))
      if (path === '/api/v1/pods/payments/api-abc/port-forward') {
        portForwardInit = init
        forward = { id: 'pf_1', clusterProfileId: 1, context: 'development', generation: currentGeneration, namespace: 'payments', pod: 'api-abc', remotePort: 8080, localAddress: '127.0.0.1', localPort: 49152, status: 'active', createdAt: '2026-08-17T10:00:00Z', expiresAt: '2026-08-17T18:00:00Z', endedAt: null, endReason: null }; return Promise.resolve(json(forward))
      }
      if (path === '/api/v1/pods/payments/api-abc/exec') {
        execInit = init
        return Promise.resolve(json({ sessionId: 'exec_1', websocketUrl: '/api/v1/exec/exec_1/stream', protocols: ['kubepeep.exec.v1', 'kp-ticket.ephemeral'], expiresAt: '2026-08-17T10:00:10Z' }))
      }
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    const view = render(wrapper(client, <PodActions detail={pod} selection={selection} />))

    const portForwardButton = await screen.findByRole('button', { name: 'Start port-forward' })
    await waitFor(() => expect(portForwardButton).toBeEnabled())
    fireEvent.click(portForwardButton)
    expect(await screen.findByText(/Loopback listener:/)).toHaveTextContent('127.0.0.1:49152')
    expect(portForwardInit?.headers).toEqual(expect.objectContaining({ 'X-KubePeep-CSRF': 'csrf-pod', 'Idempotency-Key': expect.stringMatching(/^kp-/) }))

    fireEvent.click(screen.getByRole('button', { name: 'Open exec session' }))
    await waitFor(() => expect(MockWebSocket.instances).toHaveLength(1))
    const socket = MockWebSocket.instances[0]
    expect(socket.url).toBe('/api/v1/exec/exec_1/stream')
    expect(socket.protocols).toEqual(['kubepeep.exec.v1', 'kp-ticket.ephemeral'])
    socket.onmessage?.({ data: JSON.stringify({ type: 'ready', sessionId: 'exec_1', generation: 'gen_42', tty: true, stdin: true }) } as MessageEvent)
    expect(await screen.findByText('Exec session ready.')).toBeInTheDocument()
    socket.onmessage?.({ data: JSON.stringify({ type: 'heartbeat', nonce: 'hb_test' }) } as MessageEvent)
    expect(socket.send).toHaveBeenCalledWith(JSON.stringify({ type: 'heartbeat', nonce: 'hb_test' }))
    expect(JSON.parse(String(execInit?.body))).toEqual(expect.objectContaining({ command: ['/bin/sh'], expectedGeneration: 'gen_42' }))
    expect(window.localStorage).toHaveLength(0)
    expect(window.sessionStorage).toHaveLength(0)

    currentGeneration = 'gen_43'
    view.rerender(wrapper(client, <PodActions detail={pod} selection={{ ...selection, generation: 'gen_43' }} />))
    expect(socket.close).toHaveBeenCalledWith(1000, 'page_closed')
  })
})

describe('workload action catalog RBAC matrix', () => {
  const states = ['allowed', 'denied', 'unknown', 'error'] as const
  const kinds = Object.keys(workloadActionCatalog) as WorkloadDetail['kind'][]

  function actionButtonName(kind: WorkloadDetail['kind'], action: WorkloadActionID): string {
    if (action === 'restart') return `Restart ${kind}`
    if (action === 'scale') return 'Decrease replicas'
    if (action === 'delete') return `Delete ${kind}`
    if (action === 'suspend') return 'Suspend schedule'
    return 'Run now'
  }

  it.each(kinds.flatMap((kind) => states.map((state) => ({ kind, state }))))(
    'renders $kind capabilities as $state',
    async ({ kind, state }) => {
      const definitions = workloadActionCatalog[kind]
      vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
        const path = String(input)
        if (path.startsWith('/api/v1/permissions?')) {
          if (state === 'error') return Promise.resolve(json({ code: 'CLUSTER_UNAVAILABLE', message: 'Permission check failed.' }, 503))
          return Promise.resolve(json({
            generation: selection.generation,
            complete: true,
            truncated: false,
            errors: [],
            decisions: definitions.map((action) => ({ capabilityId: action.capabilityID, decision: state })),
          }))
        }
        if (path.startsWith('/api/v1/hpas?')) {
          return Promise.resolve(json({ items: [], page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'collection' }, coverage: null }))
        }
        throw new Error(`Unexpected request: ${path}`)
      }))
      const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
      render(wrapper(client, <WorkloadActions detail={{ ...workload, kind }} selection={selection} />))

      if (state === 'error') {
        expect(await screen.findByText('Permission check failed; actions remain disabled.')).toBeInTheDocument()
      } else {
        await screen.findAllByText(state === 'allowed' ? /allowed \(the backend/ : state === 'denied' ? /denied by Kubernetes/ : /could not be verified/)
      }
      for (const action of definitions) {
        const button = screen.getByRole('button', { name: actionButtonName(kind, action.id) })
        if (state === 'allowed') await waitFor(() => expect(button).toBeEnabled())
        else expect(button).toBeDisabled()
      }
    },
  )
})

describe('denied capabilities name the exact check at the point of failure', () => {
  it.each([{ namespace: 'other' }, { resourceName: 'another-pod' }, { verb: '' }, { resource: '' }])('omits a mismatched or incomplete denial hint: %j', async (overrides) => {
    vi.stubGlobal('fetch', vi.fn(async () => json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
      { capabilityId: 'pods.exec.create', decision: 'denied', namespace: 'payments', apiGroup: '', resource: 'pods', subresource: 'exec', verb: 'create', resourceName: 'api-abc', ...overrides },
    ] })))
    const client = new QueryClient()
    render(wrapper(client, <PodActions detail={pod} selection={selection} />))
    await screen.findAllByText(/could not be verified/)
    expect(screen.queryByRole('alert', { name: 'Permission required' })).toBeNull()
  })
  it('a denied exec decision renders the exact SelfSubjectAccessReview hint', async () => {
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
      const path = String(input)
      if (path.startsWith('/api/v1/permissions?')) return Promise.resolve(json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
        { capabilityId: 'pods.delete', decision: 'denied', namespace: 'payments', apiGroup: '', resource: 'pods', subresource: '', verb: 'delete', resourceName: 'api-abc', reasonCode: 'OK' },
        { capabilityId: 'pods.exec.create', decision: 'denied', namespace: 'payments', apiGroup: '', resource: 'pods', subresource: 'exec', verb: 'create', resourceName: 'api-abc', reasonCode: 'OK' },
        { capabilityId: 'pods.portforward.create', decision: 'allowed', namespace: 'payments', apiGroup: '', resource: 'pods', subresource: 'portforward', verb: 'create', resourceName: 'api-abc', reasonCode: 'OK' },
      ] }))
      if (path.startsWith('/api/v1/pods/')) return Promise.resolve(json({ ticket: 'fixture-ticket', websocketUrl: 'ws://127.0.0.1.invalid/exec', protocols: [] }, 200))
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    render(wrapper(client, <PodActions detail={pod} selection={selection} />))

    const alerts = await screen.findAllByRole('alert', { name: 'Permission required' })
    const alert = alerts.find((node) => node.textContent?.includes('create pods/exec'))!
    expect(alert).toHaveTextContent(/cannot create pods\/exec in namespace payments \(target api-abc\)/)
    const link = within(alert).getByRole('link')
    expect(link).toHaveAttribute('href', `/permissions?capabilitySearch=${encodeURIComponent('create pods/exec payments api-abc')}`)
    expect(within(alert).getByText(/SelfSubjectAccessReview verb="create" resource="pods\/exec" namespace="payments" name="api-abc"/)).toBeInTheDocument()
  })

  it('a denied scale decision points at the workload scale subresource', async () => {
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
      const path = String(input)
      if (path.startsWith('/api/v1/permissions?')) return Promise.resolve(json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
        { capabilityId: 'deployments.restart', decision: 'denied', namespace: 'payments', apiGroup: 'apps', resource: 'deployments', subresource: '', verb: 'delete', resourceName: 'api', reasonCode: 'OK' },
        { capabilityId: 'deployments.scale', decision: 'denied', namespace: 'payments', apiGroup: 'apps', resource: 'deployments', subresource: 'scale', verb: 'update', resourceName: 'api', reasonCode: 'OK' },
        { capabilityId: 'deployments.delete', decision: 'denied', namespace: 'payments', apiGroup: 'apps', resource: 'deployments', subresource: '', verb: 'delete', resourceName: 'api', reasonCode: 'OK' },
      ] }))
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    render(wrapper(client, <WorkloadActions detail={workload} selection={selection} />))

    const alerts = await screen.findAllByRole('alert', { name: 'Permission required' })
    const scaleHint = alerts.find((alert) => alert.textContent?.includes('update apps/deployments/scale'))
    expect(scaleHint).toBeDefined()
    expect(scaleHint).toHaveTextContent(/in namespace payments \(target api\)/)
  })

  it('an inconclusive review never claims denial', async () => {
    vi.stubGlobal('fetch', vi.fn((input: string | URL | Request) => {
      const path = String(input)
      if (path.startsWith('/api/v1/permissions?')) return Promise.resolve(json({ generation: 'gen_42', complete: true, truncated: false, errors: [], decisions: [
        { capabilityId: 'deployments.restart', decision: 'unknown' },
        { capabilityId: 'deployments.scale', decision: 'unknown' },
        { capabilityId: 'deployments.delete', decision: 'unknown' },
      ] }))
      throw new Error(`Unexpected request: ${path}`)
    }))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
    render(wrapper(client, <WorkloadActions detail={workload} selection={selection} />))

    expect((await screen.findAllByText(/could not be verified; action disabled/)).length).toBeGreaterThanOrEqual(3)
    expect(screen.queryByRole('alert', { name: 'Permission required' })).not.toBeInTheDocument()
  })
})
