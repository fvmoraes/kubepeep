import { expect, test } from '@playwright/test'

const generation = 'gen_investigation'

function run(overrides: Record<string, unknown> = {}) {
	return {
		id: 'run_inv', mode: 'Environment', target: { kind: '', namespace: '', name: '' }, generation, context: 'development',
		clusterProfileId: 1, rulesVersion: 'v1', state: 'queued', revision: 1, createdAt: '2026-10-01T00:00:00Z', deadline: '2026-10-01T00:00:45Z',
		partial: false, progress: { collected: 0, pending: 0, denied: 0, operations: 0, domain: '' }, findings: [], ...overrides,
	}
}

const findings = [{ rule: 'C2', domain: 'Config', subject: { kind: 'ConfigMap', namespace: 'payments', name: 'missing' }, code: 'ConfigMapPending', certainty: 'Confirmed', impact: 'Warning', evidence: ['AuthorizedGet404'] }]

function block(value: unknown) {
	return { value, complete: true, truncated: false, coverage: { requestedNamespaces: 1, completedNamespaces: 1, deniedNamespaces: [], failed: [] }, errors: [] }
}

test.beforeEach(async ({ page }) => {
	let gets = 0
	await page.route('**/api/v1/**', async route => {
		const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method()
		// Async Environment collection endpoints.
		if (path === '/api/v1/investigations/environment/start' && method === 'POST') return route.fulfill({ json: { data: run() } })
		if (path === '/api/v1/investigations/run_inv/cancel') return route.fulfill({ json: { data: run({ state: 'cancelled', partial: true, revision: 9, findings: [] }) } })
		if (path === '/api/v1/investigations/run_inv' && method === 'GET') {
			gets++
			return route.fulfill({ json: { data: gets === 1 ? run({ state: 'collecting', revision: 2, progress: { collected: 1, pending: 1, denied: 1, operations: 1, domain: 'Config' } }) : run({ state: 'complete', revision: 3, findings }) } })
		}
		// Shell + dashboard blocks (empty) so the Overview renders the investigation.
		let data: unknown = []
		if (path === '/api/v1/status') data = { version: 'test', components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map(key => [key, { status: 'healthy' }])), selection: { clusterProfileId: 1, context: 'development', cluster: 'dev', scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation } }
		else if (path === '/api/v1/session') data = { csrfToken: 'csrf_inv', generation }
		else if (path === '/api/v1/preferences') data = { version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] }, filters: Object.fromEntries(['pods', 'workloads', 'events', 'logs'].map(name => [name, { version: 1, items: [] }])) }
		else if (path === '/api/v1/namespace-scopes/1') data = { namespaces: ['payments'], defaultNamespace: 'payments' }
		else if (path === '/api/v1/stream') return route.fulfill({ contentType: 'text/event-stream', body: `event: meta\ndata: {"generation":"${generation}"}\n\n` })
		else if (path === '/api/v1/dashboard/summary') data = block({ namespaces: { state: 'available', value: 1 }, podsTotal: { state: 'available', value: 0 }, podsHealthy: { state: 'available', value: 0 }, podsProblematic: { state: 'available', value: 0 }, workloadsDegraded: { state: 'available', value: 0 }, restarts: { state: 'available', value: 0 }, warningEvents: { state: 'available', value: 0 }, possibleLogMatches: { state: 'notCollected', value: null } })
		else if (path === '/api/v1/dashboard/problems' || path === '/api/v1/dashboard/restarts' || path === '/api/v1/dashboard/events' || path === '/api/v1/dashboard/namespace-health') data = block([])
		else if (path === '/api/v1/metrics') data = block({ collectedAt: '2026-10-01T00:00:00Z', windowSeconds: 30, pods: [], topCPU: [], topMemory: [] })
		await route.fulfill({ json: { data, meta: { generation } } })
	})
})

test('Environment collection starts, shows progress and completes with findings in the Overview', async ({ page }) => {
	await page.goto('/')
	const section = page.getByRole('region', { name: 'Environment investigation' })
	await section.getByRole('button', { name: 'Start investigation' }).click()
	await expect(section.getByRole('status')).toContainText('1 of 2 checked')
	await expect(section.getByRole('status')).toContainText('1 denied')
	await expect(section).toContainText('Complete', { timeout: 10_000 })
	await expect(section).toContainText('ConfigMap · payments/missing')
	await expect(section).toContainText('ConfigMapPending')
	await expect(section.getByRole('button', { name: 'Cancel investigation' })).toBeDisabled()
})

test('Environment collection cancel retains a non-exportable partial summary', async ({ page }) => {
	// Keep the run collecting until cancel; after cancel the progress read reflects
	// the cancelled partial so the local summary is retained.
	let cancelled = false
	await page.route('**/api/v1/investigations/run_inv/cancel', route => { cancelled = true; return route.fulfill({ json: { data: run({ state: 'cancelled', partial: true, revision: 9, findings: [] }) } }) })
	await page.route('**/api/v1/investigations/run_inv', route => route.fulfill({ json: { data: cancelled ? run({ state: 'cancelled', partial: true, revision: 9, findings: [] }) : run({ state: 'collecting', revision: 2, progress: { collected: 1, pending: 3, denied: 0, operations: 1, domain: 'Workload' } }) } }))
	await page.goto('/')
	const section = page.getByRole('region', { name: 'Environment investigation' })
	await section.getByRole('button', { name: 'Start investigation' }).click()
	await expect(section.getByRole('button', { name: 'Cancel investigation' })).toBeEnabled()
	await section.getByRole('button', { name: 'Cancel investigation' }).click()
	await expect(section).toContainText('Partial local summary')
	await expect(section).toContainText('not exportable')
	await expect(section.getByRole('button', { name: 'Cancel investigation' })).toBeDisabled()
})

test('Environment investigation is keyboard operable with a polite live status and text badges', async ({ page }) => {
	await page.goto('/')
	const section = page.getByRole('region', { name: 'Environment investigation' })
	const start = section.getByRole('button', { name: 'Start investigation' })
	await start.focus()
	await expect(start).toBeFocused()
	await page.keyboard.press('Enter')
	const status = section.getByRole('status')
	await expect(status).toHaveAttribute('aria-live', 'polite')
	await expect(status).toContainText('1 of 2 checked')
	await expect(section).toContainText('Complete', { timeout: 10_000 })
	// Certainty/impact badges carry text, never color alone.
	await expect(section.getByText('Confirmed', { exact: true })).toBeVisible()
	await expect(section.getByText('Warning', { exact: true })).toBeVisible()
	// Findings are grouped under labelled domain sections with semantic lists.
	await expect(section.getByRole('region', { name: 'Config findings' })).toBeVisible()
})

for (const width of [360, 768, 1280]) {
	test(`Environment investigation has no horizontal overflow at ${width}px`, async ({ page }) => {
		await page.setViewportSize({ width, height: 800 })
		await page.goto('/')
		const section = page.getByRole('region', { name: 'Environment investigation' })
		await section.getByRole('button', { name: 'Start investigation' }).click()
		await expect(section).toContainText('Complete', { timeout: 10_000 })
		const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
		expect(overflow).toBeLessThanOrEqual(0)
	})
}

test('Environment investigation respects reduced motion', async ({ page }) => {
	await page.emulateMedia({ reducedMotion: 'reduce' })
	await page.goto('/')
	const section = page.getByRole('region', { name: 'Environment investigation' })
	const start = section.getByRole('button', { name: 'Start investigation' })
	// The global reduced-motion rule collapses transitions/animations to ~0.
	const duration = await start.evaluate(el => getComputedStyle(el).transitionDuration)
	expect(parseFloat(duration)).toBeLessThan(0.01)
	await start.click()
	await expect(section).toContainText('Complete', { timeout: 10_000 })
})