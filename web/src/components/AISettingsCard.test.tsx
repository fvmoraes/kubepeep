import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { AISettingsStatus } from '../api/types'
import { AISettingsCard } from './AISettingsCard'

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.restoreAllMocks() })

function statusFixture(overrides: Partial<AISettingsStatus> = {}): AISettingsStatus {
	return { enabled: false, consent: null, credentialState: 'Unavailable', pendingRemovals: 0, ...overrides }
}

function enabledExternal(overrides: Partial<AISettingsStatus> = {}): AISettingsStatus {
	return statusFixture({ enabled: true, consent: { provider: 'openai', policyVersion: '2026-01-beta', acceptedAt: '2026-12-21T00:00:00Z' }, ...overrides })
}

interface Harness {
	bodies: Array<{ path: string; body: unknown }>
	current: AISettingsStatus
}

function stubFetch(initial: AISettingsStatus): Harness {
	const harness: Harness = { bodies: [], current: initial }
	vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
		const path = String(input)
		const method = init?.method ?? 'GET'
		const body = init?.body ? JSON.parse(String(init.body)) : undefined
		harness.bodies.push({ path, body })
		const json = (data: unknown) => new Response(JSON.stringify(data), { status: 200, headers: { 'Content-Type': 'application/json' } })
		if (path.endsWith('/api/v1/session')) return json({ csrfToken: 'test', generation: 'gen', origin: 'http://127.0.0.1:2748' })
		if (path.endsWith('/api/v1/ai-settings') && method === 'GET') return json(harness.current)
		if (path.endsWith('/ai-settings/enable')) { harness.current = statusFixture({ enabled: true, consent: { provider: body.provider, policyVersion: body.policyVersion, acceptedAt: '2026-12-21T00:00:00Z' } }); return json(harness.current) }
		if (path.endsWith('/ai-settings/disable')) { harness.current = statusFixture(); return json(harness.current) }
		if (path.endsWith('/ai-settings/memory-consent')) return json(harness.current)
		if (path.endsWith('/ai-settings/credential/rotate')) return json({ state: 'Configured', removalPending: false })
		if (path.endsWith('/ai-settings/credential/remove')) { harness.current = { ...harness.current, credentialState: 'Unavailable' }; return json({ state: 'Unavailable', removalPending: false }) }
		if (path.endsWith('/ai-settings/credential')) { harness.current = { ...harness.current, credentialState: 'SessionOnly' }; return json({ state: 'SessionOnly', removalPending: false }) }
		if (path.endsWith('/ai-settings/reconcile')) { harness.current = { ...harness.current, pendingRemovals: 0 }; return json(harness.current) }
		throw new Error(`unexpected ${path}`)
	}))
	return harness
}

function renderCard() {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
	const utils = render(<QueryClientProvider client={client}><AISettingsCard /></QueryClientProvider>)
	return { client, ...utils }
}

async function clickEnabled(name: string | RegExp) {
	const button = await screen.findByRole('button', { name })
	await waitFor(() => expect(button).toBeEnabled())
	fireEvent.click(button)
	return button
}

it('opens the enable dialog with Cancel focused and Escape keeps AI off', async () => {
	stubFetch(statusFixture())
	const { client } = renderCard()
	await clickEnabled('Enable AI Investigation')
	const dialog = await screen.findByRole('dialog', { name: 'Enable AI Investigation (BETA)' })
	expect(dialog).toBeInTheDocument()
	await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel' })).toHaveFocus())
	fireEvent.keyDown(document, { key: 'Escape' })
	await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
	expect(screen.getByRole('button', { name: 'Enable AI Investigation' })).toHaveFocus()
	expect(screen.getByText(/AI Investigation is off/)).toBeInTheDocument()
	client.clear()
})

it('explicit acceptance enables Ollama with local inference and no API key', async () => {
	const harness = stubFetch(statusFixture())
	const { client } = renderCard()
	await clickEnabled('Enable AI Investigation')
	await clickEnabled('I understand and want to enable AI')
	await waitFor(() => expect(screen.getByText(/Local inference · no API key/)).toBeInTheDocument())
	expect(screen.queryByLabelText('API key')).not.toBeInTheDocument()
	const enableCall = harness.bodies.find((call) => call.path.endsWith('/ai-settings/enable'))
	expect(enableCall?.body).toMatchObject({ provider: 'ollama', accepted: true })
	client.clear()
})

it('disable returns to the off summary', async () => {
	stubFetch(statusFixture({ enabled: true, consent: { provider: 'ollama', policyVersion: '2026-01-beta', acceptedAt: '2026-12-21T00:00:00Z' } }))
	const { client } = renderCard()
	await clickEnabled('Disable AI Investigation')
	await waitFor(() => expect(screen.getByText(/AI Investigation is off/)).toBeInTheDocument())
	client.clear()
})

it('stores an external credential without echoing it and clears the input', async () => {
	const harness = stubFetch(enabledExternal())
	const { client } = renderCard()
	const input = await screen.findByLabelText('API key')
	fireEvent.change(input, { target: { value: 'sk-super-secret-value' } })
	await clickEnabled('Store credential')
	await waitFor(() => expect(screen.getByText(/Credential kept in session memory only/)).toBeInTheDocument())
	const storeCall = harness.bodies.find((call) => call.path.endsWith('/ai-settings/credential'))
	expect(storeCall?.body).toMatchObject({ provider: 'openai', secret: 'sk-super-secret-value' })
	expect((input as HTMLInputElement).value).toBe('')
	expect(screen.queryByText(/sk-super-secret-value/)).not.toBeInTheDocument()
	client.clear()
})

it('memory consent is explicit when the vault is unavailable', async () => {
	const harness = stubFetch(enabledExternal())
	const { client } = renderCard()
	const checkbox = await screen.findByRole('checkbox', { name: /Keep the credential in session memory only/ })
	fireEvent.click(checkbox)
	await waitFor(() => expect(harness.bodies.some((call) => call.path.endsWith('/memory-consent') && (call.body as { accepted: boolean }).accepted === true)).toBe(true))
	client.clear()
})

it('removes credentials and reports the revoked state', async () => {
	stubFetch(enabledExternal({ credentialState: 'Configured' }))
	const { client } = renderCard()
	await clickEnabled('Remove Credentials')
	await waitFor(() => expect(screen.getByText('Credential removed.')).toBeInTheDocument())
	client.clear()
})

it('shows pending removals and reconciles them', async () => {
	stubFetch(enabledExternal({ credentialState: 'Configured', pendingRemovals: 2 }))
	const { client } = renderCard()
	await screen.findByText(/2 old credential removal\(s\) pending/)
	await clickEnabled('Reconcile')
	await waitFor(() => expect(screen.getByText('Pending removals reconciled.')).toBeInTheDocument())
	client.clear()
})
