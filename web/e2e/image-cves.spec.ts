import { expect, test } from '@playwright/test'

const generation = 'gen_image_cves'

const pod = {
	namespace: 'payments', name: 'api-abc-xyz', uid: 'uid-pod', status: 'Running', ready: { current: 1, desired: 1 },
	restarts: 0, node: 'worker-1', ip: '10.0.0.1', owner: { kind: 'ReplicaSet', name: 'api-abc' }, ageSeconds: 60,
	problematic: false, containerCount: 1, containers: [{ name: 'api', type: 'regular', state: 'running', status: 'running', reason: null }],
}

const report = {
	namespace: 'payments', resourceKind: 'ReplicaSet', resourceName: 'api-abc', containerName: 'api',
	image: 'library/nginx:1.25', registry: 'index.docker.io', high: 2, critical: 1, truncated: false,
	vulnerabilities: [
		{ id: 'CVE-2026-0001', resource: 'libssl3', installedVersion: '3.0.2', fixedVersion: '3.0.2-1', severity: 'CRITICAL', title: 't', primaryLink: 'https://example.test/1', score: 9.8 },
		{ id: 'CVE-2026-0002', resource: 'zlib', installedVersion: '1.2', fixedVersion: '1.3', severity: 'HIGH', title: 't', primaryLink: '', score: 7.5 },
	],
}

const podDetail = {
	metadata: { namespace: 'payments', name: 'api-abc-xyz', uid: 'uid-pod', resourceVersion: '17', creationTimestamp: '2026-12-21T00:00:00Z', labels: {} },
	summary: pod, conditions: [], containers: [{ spec: { name: 'api', image: 'library/nginx:1.25', ports: [], resources: {}, environment: [], envFrom: [] }, type: 'regular', ready: true, restartCount: 0, state: 'running', reason: null }],
	initContainers: [], ephemeralContainers: [], relatedEvents: [],
}

function shellData(path: string): unknown {
	if (path === '/api/v1/status') return { version: 'test', components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map(key => [key, { status: key === 'metrics' ? 'unknown' : 'healthy' }])), selection: { clusterProfileId: 1, context: 'development', cluster: 'dev', scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation } }
	if (path === '/api/v1/session') return { csrfToken: 'csrf_cves', generation }
	if (path === '/api/v1/preferences') return { version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] }, filters: Object.fromEntries(['pods', 'workloads', 'events', 'logs'].map(name => [name, { version: 1, items: [] }])) }
	if (path === '/api/v1/namespace-scopes/1') return { namespaces: ['payments'], defaultNamespace: 'payments' }
	return []
}

test.beforeEach(async ({ page }) => {
	await page.route('**/api/v1/**', async route => {
		const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method()
		if (path === '/api/v1/pods' && method === 'GET') return route.fulfill({ json: { data: [pod], meta: { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'page' }, coverage: null } } })
		if (path === '/api/v1/pods/payments/api-abc-xyz' && method === 'GET') return route.fulfill({ json: { data: podDetail, meta: { generation } } })
		if (path === '/api/v1/image-vulnerabilities') return route.fulfill({ json: { data: { state: 'available', reports: [report], deniedNamespaces: [] }, meta: { generation } } })
		if (path === '/api/v1/stream') return route.fulfill({ status: 503, json: { code: 'AUTHORIZATION_UNAVAILABLE', message: 'Live updates unavailable.' } })
		return route.fulfill({ json: { data: shellData(path), meta: { generation } } })
	})
})

test('Pods list shows a fixable HIGH/CRITICAL CVE column that opens the Security CVEs window', async ({ page }) => {
	await page.goto('/pods')
	const counter = page.getByRole('button', { name: 'View CVEs for payments/api-abc-xyz' })
	await expect(counter).toBeVisible()
	await expect(counter).toContainText('1 critical')
	await expect(counter).toContainText('2 high')
	await counter.click()
	await expect(page).toHaveURL(/\/security\/cves\?pod=payments/)
	await expect(page.getByText('CVE-2026-0001')).toBeVisible()
	await expect(page.getByText('CVE-2026-0002')).toBeVisible()
	await expect(page.getByText('CRITICAL', { exact: true })).toBeVisible()
	await expect(page.getByText('HIGH', { exact: true })).toBeVisible()
	await expect(page.getByText(/Filtered to Pod/)).toBeVisible()
})

test('CVEs window distinguishes not-collected from a clean scan', async ({ page }) => {
	await page.route('**/api/v1/image-vulnerabilities', route => route.fulfill({ json: { data: { state: 'notCollected', reports: [], deniedNamespaces: [] }, meta: { generation } } }))
	await page.goto('/security/cves')
	await expect(page.getByText(/trivy-operator not detected/)).toBeVisible()
})
