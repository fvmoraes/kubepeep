import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, expect, it, vi } from 'vitest'
import { GlobalNamespaceProvider } from '../context/GlobalNamespace'
import { CVEsPage } from './SecurityPages'

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

const generation = 'gen_cves'

function status() {
	return { version: 'test', components: {}, selection: { clusterProfileId: 1, context: 'dev', cluster: 'dev', scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation } }
}

function report(overrides: Record<string, unknown> = {}) {
	return {
		namespace: 'payments', resourceKind: 'ReplicaSet', resourceName: 'api-abc', containerName: 'api',
		image: 'library/nginx:1.25', registry: 'index.docker.io', high: 1, critical: 1, truncated: false,
		vulnerabilities: [
			{ id: 'CVE-2026-0001', resource: 'libssl3', installedVersion: '3.0.2', fixedVersion: '3.0.2-1', severity: 'CRITICAL', title: 't', primaryLink: 'https://example.test/1', score: 9.8 },
			{ id: 'CVE-2026-0002', resource: 'zlib', installedVersion: '1.2', fixedVersion: '1.3', severity: 'HIGH', title: 't', primaryLink: '', score: 7.5 },
		],
		...overrides,
	}
}

function stubFetch(result: unknown, podDetail?: unknown) {
	vi.stubGlobal('fetch', vi.fn(async (input: string) => {
		const path = String(input)
		const json = (data: unknown) => new Response(JSON.stringify({ data, meta: { generation } }), { status: 200, headers: { 'Content-Type': 'application/json' } })
		if (path === '/api/v1/status') return json(status())
		if (path === '/api/v1/preferences') return json({ version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: [], hiddenSections: [] }, filters: {} })
		if (path === '/api/v1/namespace-scopes/1') return json({ namespaces: ['payments'], defaultNamespace: 'payments' })
		if (path === '/api/v1/image-vulnerabilities') return json(result)
		if (path.startsWith('/api/v1/pods/') && podDetail) return json(podDetail)
		throw new Error(`unexpected ${path}`)
	}))
}

function renderPage(initial = '/security/cves') {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
	const utils = render(
		<QueryClientProvider client={client}>
			<MemoryRouter initialEntries={[initial]}>
				<GlobalNamespaceProvider generation={generation} scopeId={1} scopeMode="list" defaultNamespace="payments">
					<CVEsPage />
				</GlobalNamespaceProvider>
			</MemoryRouter>
		</QueryClientProvider>,
	)
	return { client, ...utils }
}

it('shows fixable HIGH/CRITICAL CVEs with severity labels when available', async () => {
	stubFetch({ state: 'available', reports: [report()], deniedNamespaces: [] })
	const { client } = renderPage()
	await screen.findByText('CVE-2026-0001')
	expect(screen.getByText('CVE-2026-0002')).toBeInTheDocument()
	expect(screen.getByText('CRITICAL')).toBeInTheDocument()
	expect(screen.getByText('HIGH')).toBeInTheDocument()
	expect(screen.getByText('3.0.2-1')).toBeInTheDocument()
	client.clear()
})

it('distinguishes not-collected (no trivy-operator) from zero', async () => {
	stubFetch({ state: 'notCollected', reports: [], deniedNamespaces: [] })
	const { client } = renderPage()
	await screen.findByText(/trivy-operator not detected/)
	client.clear()
})

it('shows an authoritative zero when available with no fixable findings', async () => {
	stubFetch({ state: 'available', reports: [], deniedNamespaces: [] })
	const { client } = renderPage()
	await screen.findByText(/No fixable HIGH\/CRITICAL CVEs/)
	client.clear()
})

it('reports denied access distinctly', async () => {
	stubFetch({ state: 'denied', reports: [], deniedNamespaces: ['payments'] })
	const { client } = renderPage()
	await screen.findByText(/Access to trivy-operator vulnerability reports was denied/)
	client.clear()
})

it('filters to a Pod via the pod query parameter', async () => {
	const podDetail = { metadata: { namespace: 'payments', name: 'api-abc-xyz', uid: 'u', resourceVersion: '1', creationTimestamp: '2026-12-21T00:00:00Z', labels: {} }, summary: { namespace: 'payments', name: 'api-abc-xyz', owner: { kind: 'ReplicaSet', name: 'api-abc' }, containers: [{ name: 'api', type: 'regular', state: 'running', status: 'running', reason: null }] }, conditions: [], containers: [], initContainers: [], ephemeralContainers: [], relatedEvents: [] }
	stubFetch({ state: 'available', reports: [report(), report({ resourceName: 'other-rs', image: 'other/image:1' })], deniedNamespaces: [] }, podDetail)
	const { client } = renderPage('/security/cves?pod=payments/api-abc-xyz')
	await screen.findByText('CVE-2026-0001')
	await waitFor(() => expect(screen.queryByText('other/image:1')).not.toBeInTheDocument())
	expect(screen.getByText(/Filtered to Pod/)).toBeInTheDocument()
	client.clear()
})
