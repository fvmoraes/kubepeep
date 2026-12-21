import { expect, test } from '@playwright/test'

const generation = 'gen_config_bulk'

function shellData(path: string): unknown {
	if (path === '/api/v1/status') return { version: 'test', components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map(key => [key, { status: 'healthy' }])), selection: { clusterProfileId: 1, context: 'development', cluster: 'dev', scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation } }
	if (path === '/api/v1/session') return { csrfToken: 'csrf_cfg', generation }
	if (path === '/api/v1/preferences') return { version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] }, filters: Object.fromEntries(['pods', 'workloads', 'events', 'logs'].map(name => [name, { version: 1, items: [] }])) }
	if (path === '/api/v1/namespace-scopes/1') return { namespaces: ['payments'], defaultNamespace: 'payments' }
	return []
}

const yamlDoc = (name: string) => `apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: ${name}\n  namespace: payments\n  uid: uid-${name}\n  resourceVersion: "9"\ndata:\n  k: v\n`

test.beforeEach(async ({ page }) => {
	await page.route('**/api/v1/**', async route => {
		const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method()
		if (path === '/api/v1/configmaps' && method === 'GET') return route.fulfill({ json: { data: [
			{ namespace: 'payments', name: 'a', uid: 'uid-a', creationTimestamp: '2026-12-21T00:00:00Z' },
			{ namespace: 'payments', name: 'b', uid: 'uid-b', creationTimestamp: '2026-12-21T00:00:00Z' },
		], meta: { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'page' }, coverage: null } } })
		if (path === '/api/v1/permissions') return route.fulfill({ json: { data: { generation, complete: true, truncated: false, errors: [], decisions: [
			{ capabilityId: 'configmaps.delete', namespace: 'payments', resourceName: 'a', decision: 'allowed' },
			{ capabilityId: 'configmaps.delete', namespace: 'payments', resourceName: 'b', decision: 'allowed' },
		] }, meta: { generation } } })
		if (path.endsWith('/yaml') && method === 'GET') return route.fulfill({ json: { data: { yaml: yamlDoc(path.includes('/a/') ? 'a' : 'b'), kind: 'ConfigMap', updateCapability: 'yaml.configmaps.update', generation }, meta: { generation } } })
		if (path.startsWith('/api/v1/resources/configmaps/payments/') && method === 'DELETE') return route.fulfill({ json: { data: { accepted: true }, meta: { generation } } })
		if (path === '/api/v1/stream') return route.fulfill({ status: 503, json: { code: 'AUTHORIZATION_UNAVAILABLE', message: 'Live updates unavailable.' } })
		return route.fulfill({ json: { data: shellData(path), meta: { generation } } })
	})
})

test('bulk-deletes selected ConfigMaps after a confirmation dialog listing every target', async ({ page }) => {
	const deleted: string[] = []
	await page.route('**/api/v1/resources/configmaps/payments/*', route => {
		if (route.request().method() === 'DELETE') { deleted.push(new URL(route.request().url()).pathname); return route.fulfill({ json: { data: { accepted: true }, meta: { generation } } }) }
		return route.fallback()
	})
	await page.goto('/config/configmaps')
	await expect(page.getByRole('button', { name: 'Open ConfigMap a in payments' })).toBeVisible()
	await page.getByRole('checkbox', { name: 'Select row payments/a' }).click()
	await page.getByRole('checkbox', { name: 'Select row payments/b' }).click()
	const deleteButton = page.getByRole('button', { name: 'Delete selected' })
	await expect(deleteButton).toBeEnabled()
	await deleteButton.click()
	const dialog = page.getByRole('alertdialog', { name: 'Delete 2 ConfigMaps' })
	await expect(dialog).toBeVisible()
	await expect(dialog).toContainText('This action cannot be undone.')
	// Confirm is gated by the explicit acknowledgement.
	await dialog.getByRole('checkbox').click()
	await dialog.getByRole('button', { name: 'Delete selected' }).click()
	await expect.poll(() => deleted.length).toBe(2)
	expect(deleted.some(p => p.endsWith('/a'))).toBe(true)
	expect(deleted.some(p => p.endsWith('/b'))).toBe(true)
})

test('Cancel in the confirmation dialog performs no deletion', async ({ page }) => {
	let deletes = 0
	await page.route('**/api/v1/resources/configmaps/payments/*', route => {
		if (route.request().method() === 'DELETE') { deletes++; return route.fulfill({ json: { data: { accepted: true }, meta: { generation } } }) }
		return route.fallback()
	})
	await page.goto('/config/configmaps')
	await page.getByRole('checkbox', { name: 'Select row payments/a' }).click()
	await page.getByRole('button', { name: 'Delete selected' }).click()
	const dialog = page.getByRole('alertdialog', { name: 'Delete 1 ConfigMap' })
	await expect(dialog).toBeVisible()
	await dialog.getByRole('button', { name: 'Cancel' }).click()
	await expect(dialog).toBeHidden()
	expect(deletes).toBe(0)
})
