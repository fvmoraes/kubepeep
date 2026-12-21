import { expect, test } from '@playwright/test'

const generation = 'gen_ai_analysis'

function run(overrides: Record<string, unknown> = {}) {
	return {
		id: 'run_inv', mode: 'Environment', target: { kind: '', namespace: '', name: '' }, generation, context: 'development',
		clusterProfileId: 1, rulesVersion: 'v1', state: 'complete', revision: 3, createdAt: '2026-12-21T00:00:00Z', deadline: '2026-12-21T00:00:45Z',
		partial: false, progress: { collected: 1, pending: 0, denied: 0, operations: 1, domain: 'Workload' },
		findings: [{ rule: 'W2', domain: 'Workload', subject: { kind: 'Deployment', namespace: 'payments', name: 'api' }, code: 'ReplicasUnavailable', certainty: 'Confirmed', impact: 'Critical' }],
		...overrides,
	}
}

const previewReport = {
	preview: { findings: [{ rule: 'W2', domain: 'Workload', subjectAlias: 'subj_x', code: 'ReplicasUnavailable', certainty: 'Confirmed', impact: 'Critical' }] },
	sha256: 'hash123', estimatedTokens: 1200,
	shared: ['Known rule codes', 'Relations between ephemeral aliases'],
	notIncluded: ['Resource names', 'Namespaces', 'UIDs', 'Secrets and credential material'],
}

const analysisResult = {
	envelope: { observed: ['ReplicasUnavailable'], inference: ['Possible config gap'], hypotheses: [], recommendations: ['GetDeployment'], confidence: 'low', limitations: ['alias-only'] },
	promptTokens: 10, outputTokens: 20,
}

function shellData(path: string): unknown {
	if (path === '/api/v1/status') return { version: 'test', components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map(key => [key, { status: 'healthy' }])), selection: { clusterProfileId: 1, context: 'development', cluster: 'dev', scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation } }
	if (path === '/api/v1/session') return { csrfToken: 'csrf_ai', generation }
	if (path === '/api/v1/preferences') return { version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] }, filters: Object.fromEntries(['pods', 'workloads', 'events', 'logs'].map(name => [name, { version: 1, items: [] }])) }
	if (path === '/api/v1/namespace-scopes/1') return { namespaces: ['payments'], defaultNamespace: 'payments' }
	if (path === '/api/v1/ai-settings') return { enabled: true, consent: { provider: 'ollama', policyVersion: '2026-01-beta', acceptedAt: '2026-12-21T00:00:00Z' }, credentialState: 'Unavailable', pendingRemovals: 0 }
	if (path === '/api/v1/dashboard/summary') return { value: { namespaces: { state: 'available', value: 1 }, podsTotal: { state: 'available', value: 0 }, podsHealthy: { state: 'available', value: 0 }, podsProblematic: { state: 'available', value: 0 }, workloadsDegraded: { state: 'available', value: 0 }, restarts: { state: 'available', value: 0 }, warningEvents: { state: 'available', value: 0 }, possibleLogMatches: { state: 'notCollected', value: null } }, complete: true, truncated: false, coverage: { requestedNamespaces: 1, completedNamespaces: 1, deniedNamespaces: [], failed: [] }, errors: [] }
	return []
}

test.beforeEach(async ({ page }) => {
	await page.route('**/api/v1/**', async route => {
		const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method()
		if (path === '/api/v1/investigations/environment/start' && method === 'POST') return route.fulfill({ json: { data: run({ state: 'queued', revision: 1, findings: [] }) } })
		if (path === '/api/v1/investigations/run_inv' && method === 'GET') return route.fulfill({ json: { data: run() } })
		if (path === '/api/v1/investigations/run_inv/ai-preview' && method === 'GET') return route.fulfill({ json: { data: previewReport } })
		if (path === '/api/v1/investigations/run_inv/ai-analyze' && method === 'POST') return route.fulfill({ json: { data: analysisResult } })
		if (path === '/api/v1/stream') return route.fulfill({ contentType: 'text/event-stream', body: `event: meta\ndata: {"generation":"${generation}"}\n\n` })
		return route.fulfill({ json: { data: shellData(path), meta: { generation } } })
	})
})

async function openCompletedRun(page: import('@playwright/test').Page) {
	await page.goto('/')
	const section = page.getByRole('region', { name: 'Environment investigation' })
	await section.getByRole('button', { name: 'Start investigation' }).click()
	await expect(section).toContainText('Complete', { timeout: 10_000 })
	return section
}

test('AI analysis previews alias-only data and sends once with a separated result', async ({ page }) => {
	const section = await openCompletedRun(page)
	const trigger = section.getByRole('button', { name: 'AI Analysis (BETA)' })
	await expect(trigger).toBeVisible()
	await trigger.click()
	await expect(section.getByText('What will be shared')).toBeVisible()
	await expect(section.getByText('Not included')).toBeVisible()
	await expect(section.getByText(/Provider and region:/)).toBeVisible()
	await expect(section.getByText(/local loopback only/)).toBeVisible()
	await expect(section.getByText(/Maximum cost:/)).toBeVisible()
	// The preview payload region must not reveal real identities (the local
	// findings list legitimately shows them; only the export preview is alias-only).
	const previewRegion = section.getByRole('region', { name: 'Review before sending' })
	await expect(previewRegion).not.toContainText('payments')
	await section.getByRole('button', { name: 'Send once to Ollama (local)' }).click()
	await expect(section.getByText('Observed locally')).toBeVisible()
	await expect(section.getByText('AI inference')).toBeVisible()
	await expect(section.getByText('Recommendations (read-only checks)')).toBeVisible()
	await expect(section.getByText(/Local results are authoritative/)).toBeVisible()
})

test('Keep local cancels with no send and the panel is keyboard operable', async ({ page }) => {
	let sends = 0
	await page.route('**/api/v1/investigations/run_inv/ai-analyze', route => { sends++; return route.fulfill({ json: { data: analysisResult } }) })
	const section = await openCompletedRun(page)
	const trigger = section.getByRole('button', { name: 'AI Analysis (BETA)' })
	await trigger.focus()
	await expect(trigger).toBeFocused()
	await page.keyboard.press('Enter')
	await expect(section.getByText('What will be shared')).toBeVisible()
	await section.getByRole('button', { name: 'Keep local' }).click()
	await expect(trigger).toBeVisible()
	expect(sends).toBe(0)
})

for (const width of [360, 768, 1280]) {
	test(`AI analysis preview renders without overflow at ${width}px`, async ({ page }) => {
		await page.setViewportSize({ width, height: 900 })
		const section = await openCompletedRun(page)
		await section.getByRole('button', { name: 'AI Analysis (BETA)' }).click()
		await expect(section.getByText('What will be shared')).toBeVisible()
		const overflow = await section.evaluate(el => el.scrollWidth > el.clientWidth + 1)
		expect(overflow).toBe(false)
	})
}
