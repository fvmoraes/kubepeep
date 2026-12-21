import { expect, test } from '@playwright/test'

const generation = 'gen_data_edit'
const b64 = (value: string) => Buffer.from(value, 'utf-8').toString('base64')

function shellData(path: string): unknown {
	if (path === '/api/v1/status') return { version: 'test', components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map(key => [key, { status: 'healthy' }])), selection: { clusterProfileId: 1, context: 'development', cluster: 'dev', scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation } }
	if (path === '/api/v1/session') return { csrfToken: 'csrf_data', generation }
	if (path === '/api/v1/preferences') return { version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] }, filters: Object.fromEntries(['pods', 'workloads', 'events', 'logs'].map(name => [name, { version: 1, items: [] }])) }
	if (path === '/api/v1/namespace-scopes/1') return { namespaces: ['payments'], defaultNamespace: 'payments' }
	return []
}

const yamlDoc = `apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: payments\n  uid: uid-settings\n  resourceVersion: "9"\ndata:\n  MODE: production\n  SECRET: ${b64('hidden')}\n`

test.beforeEach(async ({ page }) => {
	await page.route('**/api/v1/**', async route => {
		const request = route.request(), url = new URL(request.url()), path = url.pathname, method = request.method()
		if (path === '/api/v1/configmaps' && method === 'GET') return route.fulfill({ json: { data: [{ namespace: 'payments', name: 'settings', uid: 'uid-settings', creationTimestamp: '2026-12-21T00:00:00Z' }], meta: { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'page' }, coverage: null } } })
		if (path === '/api/v1/configmaps/payments/settings' && method === 'GET') return route.fulfill({ json: { data: { metadata: { namespace: 'payments', name: 'settings', uid: 'uid-settings', resourceVersion: '9', creationTimestamp: '2026-12-21T00:00:00Z', labels: {} }, entries: [
			{ key: 'MODE', field: 'data', encoding: 'utf-8', value: 'production', truncated: false },
			{ key: 'SECRET', field: 'data', encoding: 'base64', value: b64('hidden'), truncated: false },
		], totalBytes: 32, truncated: false }, meta: { generation } } })
		if (path === '/api/v1/permissions') return route.fulfill({ json: { data: { generation, complete: true, truncated: false, errors: [], decisions: [{ capabilityId: 'yaml.configmaps.update', namespace: 'payments', resourceName: 'settings', decision: 'allowed' }] }, meta: { generation } } })
		if (path === '/api/v1/resources/configmaps/payments/settings/yaml' && method === 'GET') return route.fulfill({ json: { data: { yaml: yamlDoc, kind: 'ConfigMap', updateCapability: 'yaml.configmaps.update', generation }, meta: { generation } } })
		if (path === '/api/v1/resources/configmaps/payments/settings/yaml' && method === 'PUT') return route.fulfill({ json: { data: { accepted: true, resourceVersion: '10' }, meta: { generation } } })
		if (path === '/api/v1/stream') return route.fulfill({ status: 503, json: { code: 'AUTHORIZATION_UNAVAILABLE', message: 'Live updates unavailable.' } })
		return route.fulfill({ json: { data: shellData(path), meta: { generation } } })
	})
})

test('decodes, edits and re-encodes a Base64 value inline, with rollback of the manual edit', async ({ page }) => {
	const puts: string[] = []
	await page.route('**/api/v1/resources/configmaps/payments/settings/yaml', route => {
		if (route.request().method() === 'PUT') { puts.push(route.request().postDataJSON().yaml); return route.fulfill({ json: { data: { accepted: true, resourceVersion: '10' }, meta: { generation } } }) }
		return route.fallback()
	})
	await page.goto('/config/configmaps/payments/settings')
	const panel = page.locator('.workspace-panel')
	await panel.getByRole('tab', { name: 'Data', exact: true }).click()
	const secretEntry = panel.locator('details', { hasText: 'SECRET' })
	await secretEntry.locator('summary').click()
	await secretEntry.getByRole('button', { name: 'Decode' }).click()
	await expect(secretEntry.locator('pre')).toContainText('hidden')
	await secretEntry.getByRole('button', { name: 'Edit value' }).click()
	const textarea = secretEntry.getByRole('textbox')
	await expect(textarea).toHaveValue('hidden')
	await textarea.fill('newhidden')
	await secretEntry.getByRole('button', { name: 'Save value' }).click()
	await expect.poll(() => puts.length).toBe(1)
	expect(puts[0]).toContain(`SECRET: ${b64('newhidden')}`)
	expect(puts[0]).toContain('MODE: production')
	// Rollback appears only after the manual edit and restores the previous value.
	await secretEntry.locator('summary').click()
	await secretEntry.getByRole('button', { name: 'Rollback last value' }).click()
	await expect.poll(() => puts.length).toBe(2)
	expect(puts[1]).toContain(`SECRET: ${b64('hidden')}`)
})

test('edits a UTF-8 value as plain text', async ({ page }) => {
	const puts: string[] = []
	await page.route('**/api/v1/resources/configmaps/payments/settings/yaml', route => {
		if (route.request().method() === 'PUT') { puts.push(route.request().postDataJSON().yaml); return route.fulfill({ json: { data: { accepted: true, resourceVersion: '10' }, meta: { generation } } }) }
		return route.fallback()
	})
	await page.goto('/config/configmaps/payments/settings')
	const panel = page.locator('.workspace-panel')
	await panel.getByRole('tab', { name: 'Data', exact: true }).click()
	const modeEntry = panel.locator('details', { hasText: 'MODE' })
	await modeEntry.locator('summary').click()
	await modeEntry.getByRole('button', { name: 'Edit value' }).click()
	await expect(modeEntry.getByRole('textbox')).toHaveValue('production')
	await modeEntry.getByRole('textbox').fill('staging')
	await modeEntry.getByRole('button', { name: 'Save value' }).click()
	await expect.poll(() => puts.length).toBe(1)
	expect(puts[0]).toContain('MODE: staging')
})
