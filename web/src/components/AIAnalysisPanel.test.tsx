import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { AIAnalysisPanel } from './AIAnalysisPanel'

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

const previewReport = {
	preview: { findings: [{ rule: 'W2', domain: 'Workload', subjectAlias: 'subj_x', code: 'ReplicasUnavailable', certainty: 'Confirmed', impact: 'Critical' }] },
	sha256: 'hash123',
	estimatedTokens: 1200,
	shared: ['Known rule codes', 'Relations between ephemeral aliases'],
	notIncluded: ['Resource names', 'Namespaces', 'UIDs', 'Secrets and credential material'],
}

const analysisResult = {
	envelope: { observed: ['ReplicasUnavailable'], inference: ['Possible config gap'], hypotheses: [], recommendations: ['GetDeployment'], confidence: 'low', limitations: ['alias-only'] },
	promptTokens: 10,
	outputTokens: 20,
}

function stubFetch() {
	const calls: Array<{ path: string; body: unknown }> = []
	vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
		const path = String(input)
		const body = init?.body ? JSON.parse(String(init.body)) : undefined
		calls.push({ path, body })
		const json = (data: unknown) => new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } })
		if (path.endsWith('/ai-preview')) return json(previewReport)
		if (path.endsWith('/ai-analyze')) return json(analysisResult)
		throw new Error(`unexpected ${path}`)
	}))
	return calls
}

function renderPanel() {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
	const utils = render(
		<QueryClientProvider client={client}>
			<AIAnalysisPanel runId="run_1" csrfToken="test" provider="ollama" providerLabel="Ollama (local)" local />
		</QueryClientProvider>,
	)
	return { client, ...utils }
}

it('opens the preview with shared/not-included sections and performs no send', async () => {
	const calls = stubFetch()
	const { client } = renderPanel()
	fireEvent.click(screen.getByRole('button', { name: 'AI Analysis (BETA)' }))
	await screen.findByText('What will be shared')
	expect(screen.getByText('Not included')).toBeInTheDocument()
	expect(screen.getByText(/Provider and region:/)).toBeInTheDocument()
	expect(screen.getByText(/Maximum cost:/)).toBeInTheDocument()
	expect(screen.getByText(/Retention and limitations:/)).toBeInTheDocument()
	expect(screen.getByText(/local loopback only/)).toBeInTheDocument()
	// Only the local preview read happened; no provider send.
	expect(calls.some((call) => call.path.endsWith('/ai-analyze'))).toBe(false)
	expect(screen.queryByText(/payments/)).not.toBeInTheDocument()
	client.clear()
})

it('Keep local cancels with zero send', async () => {
	const calls = stubFetch()
	const { client } = renderPanel()
	fireEvent.click(screen.getByRole('button', { name: 'AI Analysis (BETA)' }))
	await screen.findByText('What will be shared')
	fireEvent.click(screen.getByRole('button', { name: 'Keep local' }))
	await waitFor(() => expect(screen.getByRole('button', { name: 'AI Analysis (BETA)' })).toBeInTheDocument())
	expect(calls.some((call) => call.path.endsWith('/ai-analyze'))).toBe(false)
	client.clear()
})

it('Send once binds the consent to the preview hash and separates the result', async () => {
	const calls = stubFetch()
	const { client } = renderPanel()
	fireEvent.click(screen.getByRole('button', { name: 'AI Analysis (BETA)' }))
	await screen.findByText('What will be shared')
	fireEvent.click(screen.getByRole('button', { name: 'Send once to Ollama (local)' }))
	await screen.findByText('Observed locally')
	const send = calls.find((call) => call.path.endsWith('/ai-analyze'))
	expect(send?.body).toMatchObject({ provider: 'ollama', payloadSha256: 'hash123', accepted: true })
	expect(screen.getByText('AI inference')).toBeInTheDocument()
	expect(screen.getByText('Recommendations (read-only checks)')).toBeInTheDocument()
	expect(screen.getByText('GetDeployment')).toBeInTheDocument()
	expect(screen.getByText(/confidence: low/)).toBeInTheDocument()
	expect(screen.getByText(/Local results are authoritative/)).toBeInTheDocument()
	client.clear()
})
