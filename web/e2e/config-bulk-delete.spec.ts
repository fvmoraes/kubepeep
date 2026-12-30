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
		if (path === '/api/v1/stream') return route.fulfill({ status: 503, json: { code: 'AUTHORIZATION_UNAVAILABLE', message: 'Live updates unavailable.' } })
		return route.fulfill({ json: { data: shellData(path), meta: { generation } } })
	})
})

const previewFor = (names: string[], level: 1 | 2 = 2) => ({ generation, context: 'development', cluster: 'dev', level, confirmWord: level === 2 ? 'DELETE' : undefined, namespaces: ['payments'], kinds: ['ConfigMap'], warnings: [],
	items: names.map(name => ({ collection: 'configmaps', kind: 'ConfigMap', namespace: 'payments', name, uid: `uid-${name}`, risk: level, riskReason: 'not_recreated', terminating: false, finalizers: [], permission: 'allowed' })) })
function bulkOperation(names: string[]) {
	return { id: 'bulk_1', state: 'completed', generation, level: 2, total: names.length, done: names.length, succeeded: names.length, failed: 0, skipped: 0, startedAt: '2026-12-28T00:00:00Z', finishedAt: '2026-12-28T00:00:01Z',
		results: names.map(name => ({ collection: 'configmaps', kind: 'ConfigMap', namespace: 'payments', name, status: 'deleted' })) }
}
test('bulk-deletes selected ConfigMaps after the reinforced confirmation the server requires', async ({ page }) => {
	const starts: Array<Record<string, unknown>> = []
	await page.route('**/api/v1/bulk-delete/preview', route => route.fulfill({ json: { data: previewFor(['a', 'b']), meta: { generation } } }))
	await page.route('**/api/v1/bulk-delete', route => {
		if (route.request().method() !== 'POST') return route.fallback()
		starts.push(route.request().postDataJSON())
		return route.fulfill({ json: { data: bulkOperation(['a', 'b']), meta: { generation } } })
	})
	await page.goto('/config/configmaps')
	await expect(page.getByRole('button', { name: 'Open ConfigMap a in payments' })).toBeVisible()
	await page.getByRole('checkbox', { name: 'Select row payments/a' }).click()
	await page.getByRole('checkbox', { name: 'Select row payments/b' }).click()
	const deleteButton = page.getByRole('button', { name: 'Delete selected' })
	await expect(deleteButton).toBeEnabled()
	await deleteButton.click()
	const dialog = page.getByRole('alertdialog')
	await expect(dialog).toBeVisible()
	await expect(dialog).toContainText('ConfigMap a')
	await expect(dialog).toContainText('ConfigMap b')
	const confirm = dialog.getByRole('button', { name: /^Delete/ })
	// Nothing is sent until the acknowledgement and the typed word are both given.
	await expect(confirm).toBeDisabled()
	await dialog.getByRole('checkbox').click()
	await expect(confirm).toBeDisabled()
	await dialog.getByRole('textbox').fill('DELETE')
	await expect(confirm).toBeEnabled()
	await confirm.click()
	await expect.poll(() => starts.length).toBe(1)
	expect(starts[0]).toMatchObject({ confirmed: true, acknowledged: true, typedConfirmation: 'DELETE', expectedGeneration: generation })
	expect((starts[0].items as Array<{ name: string }>).map(item => item.name)).toEqual(['a', 'b'])
})
test('Cancel in the confirmation dialog performs no deletion', async ({ page }) => {
	let starts = 0
	await page.route('**/api/v1/bulk-delete/preview', route => route.fulfill({ json: { data: previewFor(['a']), meta: { generation } } }))
	await page.route('**/api/v1/bulk-delete', route => {
		if (route.request().method() === 'POST') starts++
		return route.fallback()
	})
	await page.goto('/config/configmaps')
	await page.getByRole('checkbox', { name: 'Select row payments/a' }).click()
	await page.getByRole('button', { name: 'Delete selected' }).click()
	const dialog = page.getByRole('alertdialog')
	await expect(dialog).toBeVisible()
	await dialog.getByRole('button', { name: 'Cancel' }).click()
	await expect(dialog).toBeHidden()
	expect(starts).toBe(0)
})
