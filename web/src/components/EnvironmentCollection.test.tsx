import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { DiagnosticRun } from '../api/types'
import { EnvironmentCollection } from './EnvironmentCollection'

afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

function json(data: unknown, status = 200): Response {
	return new Response(JSON.stringify(status < 400 ? { data } : data), { status, headers: { 'Content-Type': 'application/json' } })
}

function runFixture(overrides: Partial<DiagnosticRun>): DiagnosticRun {
	return {
		id: 'run_1', mode: 'Environment', target: { kind: '', namespace: '', name: '' }, generation: 'gen', context: 'dev',
		clusterProfileId: 1, rulesVersion: 'v1', state: 'queued', revision: 1, createdAt: '2026-12-20T00:00:00Z', deadline: '2026-12-20T00:00:45Z',
		partial: false, progress: { collected: 0, pending: 0, denied: 0, operations: 0, domain: '' }, findings: [], ...overrides,
	}
}

function renderCollection(csrfToken = 'test') {
	const client = new QueryClient()
	const utils = render(<QueryClientProvider client={client}><EnvironmentCollection generation="gen" csrfToken={csrfToken} /></QueryClientProvider>)
	return { client, ...utils }
}

async function flush(ms = 20) {
	await act(async () => { await vi.advanceTimersByTimeAsync(ms) })
}

it('starts, polls by revision and renders findings when complete', async () => {
	vi.useFakeTimers()
	let gets = 0
	vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
		if (input.endsWith('/environment/start')) return json(runFixture({ state: 'queued' }))
		if (input.endsWith('/investigations/run_1') && (!init || init.method === 'GET')) {
			gets++
			return gets === 1
				? json(runFixture({ state: 'collecting', revision: 2, progress: { collected: 1, pending: 1, denied: 1, operations: 1, domain: 'Config' } }))
				: json(runFixture({ state: 'complete', revision: 3, findings: [{ rule: 'C2', domain: 'Config', subject: { kind: 'ConfigMap', namespace: 'portal', name: 'missing' }, code: 'ConfigMapPending', certainty: 'Confirmed', impact: 'Warning' }] }))
		}
		throw new Error(`unexpected ${input}`)
	}))
	const { client } = renderCollection()
	fireEvent.click(screen.getByRole('button', { name: 'Start investigation' }))
	await flush()
	expect(screen.getByText(/1 of 2 checked/)).toBeInTheDocument()
	expect(screen.getByText(/1 denied/)).toBeInTheDocument()
	await flush(1100)
	expect(screen.getByText('Complete')).toBeInTheDocument()
	expect(screen.getByText('ConfigMap · portal/missing')).toBeInTheDocument()
	expect(screen.getByRole('button', { name: 'Cancel investigation' })).toBeDisabled()
	client.clear()
})

it('cancel retains a non-exportable partial local summary', async () => {
	vi.useFakeTimers()
	let cancelled = false
	vi.stubGlobal('fetch', vi.fn(async (input: string) => {
		if (input.endsWith('/environment/start')) return json(runFixture({ state: 'queued' }))
		if (input.endsWith('/cancel')) { cancelled = true; return json(runFixture({ state: 'cancelled', partial: true, revision: 5, findings: [] })) }
		if (input.endsWith('/investigations/run_1')) return cancelled
			? json(runFixture({ state: 'cancelled', partial: true, revision: 5, findings: [] }))
			: json(runFixture({ state: 'collecting', revision: 2, progress: { collected: 1, pending: 3, denied: 0, operations: 1, domain: 'Workload' } }))
		throw new Error(`unexpected ${input}`)
	}))
	const { client } = renderCollection()
	fireEvent.click(screen.getByRole('button', { name: 'Start investigation' }))
	await flush()
	fireEvent.click(screen.getByRole('button', { name: 'Cancel investigation' }))
	await flush()
	expect(screen.getByText('Partial local summary')).toBeInTheDocument()
	expect(screen.getByText(/not exportable/i)).toBeInTheDocument()
	expect(screen.getByRole('button', { name: 'Cancel investigation' })).toBeDisabled()
	client.clear()
})

it('clears the investigation when the selection generation changes', async () => {
	vi.useFakeTimers()
	vi.stubGlobal('fetch', vi.fn(async (input: string) => {
		if (input.endsWith('/environment/start')) return json(runFixture({ state: 'queued' }))
		if (input.endsWith('/investigations/run_1')) return json(runFixture({ state: 'collecting', revision: 2 }))
		throw new Error(`unexpected ${input}`)
	}))
	const client = new QueryClient()
	const { rerender } = render(<QueryClientProvider client={client}><EnvironmentCollection generation="gen" csrfToken="test" /></QueryClientProvider>)
	fireEvent.click(screen.getByRole('button', { name: 'Start investigation' }))
	await flush()
	expect(screen.getByRole('button', { name: 'Cancel investigation' })).toBeInTheDocument()
	rerender(<QueryClientProvider client={client}><EnvironmentCollection generation="gen2" csrfToken="test" /></QueryClientProvider>)
	await flush()
	expect(screen.getByRole('button', { name: 'Start investigation' })).toBeInTheDocument()
	expect(screen.queryByRole('button', { name: 'Cancel investigation' })).not.toBeInTheDocument()
	client.clear()
})

it('surfaces a busy collection as an error banner', async () => {
	vi.useFakeTimers()
	vi.stubGlobal('fetch', vi.fn(async (input: string) => {
		if (input.endsWith('/environment/start')) return json({ code: 'RATE_LIMITED', message: 'An investigation collection is already active.' }, 429)
		throw new Error(`unexpected ${input}`)
	}))
	const { client } = renderCollection()
	fireEvent.click(screen.getByRole('button', { name: 'Start investigation' }))
	await flush()
	expect(screen.getByRole('alert')).toHaveTextContent(/already active/)
	client.clear()
})

it('cancels the collection with Escape when focus is within the panel', async () => {
	vi.useFakeTimers()
	let cancelled = false
	vi.stubGlobal('fetch', vi.fn(async (input: string) => {
		if (input.endsWith('/environment/start')) return json(runFixture({ state: 'queued' }))
		if (input.endsWith('/cancel')) { cancelled = true; return json(runFixture({ state: 'cancelled', partial: true, revision: 5, findings: [] })) }
		if (input.endsWith('/investigations/run_1')) return cancelled
			? json(runFixture({ state: 'cancelled', partial: true, revision: 5, findings: [] }))
			: json(runFixture({ state: 'collecting', revision: 2, progress: { collected: 1, pending: 3, denied: 0, operations: 1, domain: 'Workload' } }))
		throw new Error(`unexpected ${input}`)
	}))
	const { client } = renderCollection()
	fireEvent.click(screen.getByRole('button', { name: 'Start investigation' }))
	await flush()
	const cancelButton = screen.getByRole('button', { name: 'Cancel investigation' })
	cancelButton.focus()
	fireEvent.keyDown(cancelButton, { key: 'Escape' })
	await flush()
	expect(screen.getByText('Partial local summary')).toBeInTheDocument()
	client.clear()
})