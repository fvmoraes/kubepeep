import { expect, test } from '@playwright/test'

const generation = 'gen_ai_settings'

interface AIState {
	enabled: boolean
	consent: { provider: string; policyVersion: string; acceptedAt: string } | null
	credentialState: string
	pendingRemovals: number
}

function shellData(path: string): unknown {
	if (path === '/api/v1/status') return { version: 'test', components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map(key => [key, { status: 'healthy' }])), selection: { clusterProfileId: 1, context: 'development', cluster: 'dev', scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation } }
	if (path === '/api/v1/session') return { csrfToken: 'csrf_ai', generation }
	if (path === '/api/v1/preferences') return { version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] }, filters: Object.fromEntries(['pods', 'workloads', 'events', 'logs'].map(name => [name, { version: 1, items: [] }])) }
	if (path === '/api/v1/namespace-scopes/1') return { namespaces: ['payments'], defaultNamespace: 'payments' }
	return []
}

test.beforeEach(async ({ page }) => {
	const state: AIState = { enabled: false, consent: null, credentialState: 'Unavailable', pendingRemovals: 0 }
	await page.route('**/api/v1/**', async route => {
		const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method()
		if (path === '/api/v1/ai-settings' && method === 'GET') return route.fulfill({ json: { data: state, meta: { generation } } })
		if (path === '/api/v1/ai-settings/enable' && method === 'POST') {
			const body = request.postDataJSON() as { provider: string; policyVersion: string }
			state.enabled = true
			state.consent = { provider: body.provider, policyVersion: body.policyVersion, acceptedAt: '2026-12-21T00:00:00Z' }
			return route.fulfill({ json: { data: state, meta: { generation } } })
		}
		if (path === '/api/v1/ai-settings/disable' && method === 'POST') {
			state.enabled = false; state.consent = null; state.credentialState = 'Unavailable'
			return route.fulfill({ json: { data: state, meta: { generation } } })
		}
		if (path === '/api/v1/stream') return route.fulfill({ contentType: 'text/event-stream', body: `event: meta\ndata: {"generation":"${generation}"}\n\n` })
		return route.fulfill({ json: { data: shellData(path), meta: { generation } } })
	})
})

test('AI settings card enables via an acceptance dialog with Cancel focused and Escape keeping AI off', async ({ page }) => {
	await page.goto('/settings')
	await expect(page.getByRole('heading', { name: 'Artificial Intelligence' })).toBeVisible()
	await expect(page.getByText('BETA', { exact: true })).toBeVisible()
	await expect(page.getByText(/AI Investigation is off/)).toBeVisible()

	const enable = page.getByRole('button', { name: 'Enable AI Investigation' })
	await enable.click()
	const dialog = page.getByRole('dialog', { name: 'Enable AI Investigation (BETA)' })
	await expect(dialog).toBeVisible()
	await expect(dialog).toHaveAttribute('aria-modal', 'true')
	await expect(page.getByRole('button', { name: 'Cancel' })).toBeFocused()

	// Escape keeps AI off and restores focus to the enable button.
	await page.keyboard.press('Escape')
	await expect(dialog).toBeHidden()
	await expect(enable).toBeFocused()
	await expect(page.getByText(/AI Investigation is off/)).toBeVisible()

	// Explicit acceptance enables Ollama (local inference, no API key).
	await enable.click()
	await page.getByRole('button', { name: 'I understand and want to enable AI' }).click()
	await expect(page.getByText(/Local inference · no API key/)).toBeVisible()
	await expect(page.getByText(/Enabled for Ollama/)).toBeVisible()

	// Disable returns to the off summary immediately.
	await page.getByRole('button', { name: 'Disable AI Investigation' }).click()
	await expect(page.getByText(/AI Investigation is off/)).toBeVisible()
})

test('AI enablement is keyboard operable end to end', async ({ page }) => {
	await page.goto('/settings')
	const enable = page.getByRole('button', { name: 'Enable AI Investigation' })
	await enable.focus()
	await expect(enable).toBeFocused()
	await page.keyboard.press('Enter')
	const dialog = page.getByRole('dialog', { name: 'Enable AI Investigation (BETA)' })
	await expect(dialog).toBeVisible()
	const accept = page.getByRole('button', { name: 'I understand and want to enable AI' })
	await accept.focus()
	await page.keyboard.press('Enter')
	await expect(page.getByText(/Local inference · no API key/)).toBeVisible()
})
