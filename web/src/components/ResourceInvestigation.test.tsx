import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { LocalInvestigationResult } from '../api/types'
import { ResourceInvestigation } from './ResourceInvestigation'

afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

function json(data: unknown, status = 200): Response {
	return new Response(JSON.stringify(status < 400 ? { data } : data), { status, headers: { 'Content-Type': 'application/json' } })
}

function resultFixture(): LocalInvestigationResult {
	return {
		investigation: { target: { kind: 'Deployment', namespace: 'portal', name: 'api', uid: 'uid-api' }, ownerChain: [], pods: [], services: [], endpointSlices: [], configMaps: [], pvcs: [], events: [], coverage: [] },
		run: {
			id: 'run_1', mode: 'Resource', target: { kind: 'Deployment', namespace: 'portal', name: 'api' }, generation: 'gen', context: 'dev',
			clusterProfileId: 1, rulesVersion: 'v1', state: 'complete', revision: 4, createdAt: '2026-12-20T00:00:00Z', deadline: '2026-12-20T00:00:10Z', partial: false,
			progress: { collected: 0, pending: 0, denied: 0, operations: 0, domain: '' },
			findings: [{ rule: 'W2', domain: 'Workload', subject: { kind: 'Deployment', namespace: 'portal', name: 'api', uid: 'uid-api' }, code: 'ReplicasUnavailable', certainty: 'Confirmed', impact: 'Critical' }],
		},
	}
}

const target = { kind: 'Deployment', namespace: 'portal', name: 'api' }

function stubFetch(investigationResponse: () => Response) {
	vi.stubGlobal('fetch', vi.fn(async (input: string) => {
		if (input.endsWith('/session')) return json({ csrfToken: 'test', generation: 'gen' })
		if (input.endsWith('/investigations')) return investigationResponse()
		throw new Error(`unexpected ${input}`)
	}))
}

function renderPanel(props: Partial<{ generation: string; target: typeof target }> = {}) {
	const client = new QueryClient()
	const utils = render(
		<QueryClientProvider client={client}>
			<ResourceInvestigation target={props.target ?? target} generation={props.generation ?? 'gen'} />
		</QueryClientProvider>,
	)
	return { client, ...utils }
}

async function flush(ms = 20) { await act(async () => { await vi.advanceTimersByTimeAsync(ms) }) }

it('investigates and renders the neighborhood-scoped findings', async () => {
	vi.useFakeTimers()
	stubFetch(() => json(resultFixture()))
	const { client } = renderPanel()
	fireEvent.click(screen.getByRole('button', { name: 'Investigate' }))
	await flush()
	expect(screen.getByText('Deployment · portal/api')).toBeInTheDocument()
	expect(screen.getByText('ReplicasUnavailable')).toBeInTheDocument()
	expect(screen.getByText('Confirmed')).toBeInTheDocument()
	client.clear()
})

it('clears the result when the target or generation changes', async () => {
	vi.useFakeTimers()
	stubFetch(() => json(resultFixture()))
	const client = new QueryClient()
	const { rerender } = render(
		<QueryClientProvider client={client}><ResourceInvestigation target={target} generation="gen" /></QueryClientProvider>,
	)
	fireEvent.click(screen.getByRole('button', { name: 'Investigate' }))
	await flush()
	expect(screen.getByText('ReplicasUnavailable')).toBeInTheDocument()
	rerender(<QueryClientProvider client={client}><ResourceInvestigation target={target} generation="gen2" /></QueryClientProvider>)
	await flush()
	expect(screen.queryByText('ReplicasUnavailable')).not.toBeInTheDocument()
	client.clear()
})

it('surfaces an investigation error', async () => {
	vi.useFakeTimers()
	stubFetch(() => json({ code: 'GENERATION_CHANGED', message: 'The active selection changed.' }, 409))
	const { client } = renderPanel()
	fireEvent.click(screen.getByRole('button', { name: 'Investigate' }))
	await flush()
	expect(screen.getByRole('alert')).toHaveTextContent(/selection changed/)
	client.clear()
})

it('disables investigate without an active generation', () => {
	renderPanel({ generation: '' })
	expect(screen.getByRole('button', { name: 'Investigate' })).toBeDisabled()
})