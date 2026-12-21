import { expect, test, type Page } from '@playwright/test'
import type { DynamicResource, Preferences } from '../src/api/types'

const sql: DynamicResource = { group: 'sql.cnrm.cloud.google.com', version: 'v1beta1', resource: 'sqldatabases', kind: 'SQLDatabase', namespaced: true, shortNames: ['sqldb'] }
const sqlYaml = 'apiVersion: sql.cnrm.cloud.google.com/v1beta1\nkind: SQLDatabase\nmetadata:\n  name: billing\nspec:\n  value: c2VjcmV0\n' + '# scroll fixture\n'.repeat(100)
const node: DynamicResource = { group: '', version: 'v1', resource: 'nodes', kind: 'Node', namespaced: false, shortNames: ['no'] }
const emptyPreferences = (): Preferences => ({ version: 1, ui: { language: 'en' }, logs: { wrap: false, timestamps: true, tailLines: 200 }, dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] }, filters: { pods: { version: 1, items: [] }, workloads: { version: 1, items: [] }, events: { version: 1, items: [] }, logs: { version: 1, items: [] } }, columns: { hidden: {} }, customViews: [] })
const pageMeta = { limit: 100, next: '', complete: true, truncated: false, filterScope: 'collection' }
async function mockViews(page: Page, catalog = [sql, node]) {
  const state = { preferences: emptyPreferences(), context: 'development', writes: [] as string[], inventory: [] as URL[], documents: 0 }
  await page.route('**/api/v1/**', async route => {
    const request = route.request(); const url = new URL(request.url()); const path = url.pathname
    const generation = `gen-${state.context}`
    let data: unknown = []
    if (path === '/api/v1/status') data = { version: 'test', selection: { clusterProfileId: 1, context: state.context, cluster: state.context, scopeId: 1, scopeMode: 'list', scopeName: 'Payments', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 2, generation }, components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map(key => [key, { status: 'healthy' }])) }
    else if (path === '/api/v1/preferences') { if (request.method() === 'PUT') state.preferences = request.postDataJSON(); data = state.preferences }
    else if (path === '/api/v1/session') data = { csrfToken: 'csrf', generation }
    else if (path === '/api/v1/namespace-scopes/1') data = { namespaces: ['payments', 'other'], defaultNamespace: 'payments' }
    else if (path === '/api/v1/resource-discovery') data = { resources: catalog, failures: [], truncated: false }
    else if (path.startsWith('/api/v1/dynamic-resources/')) {
      const parts = path.split('/'); const isNode = parts[6] === 'nodes'
      const item = { name: isNode ? 'worker-1' : 'billing', namespace: isNode ? undefined : 'payments', kind: isNode ? 'Node' : 'SQLDatabase', uid: 'u1', resourceVersion: 'rv1', ageSeconds: 180, columns: [{ name: 'Name', type: 'string', format: 'name' }, { name: 'Status', type: 'string' }, { name: 'Instance', type: 'string' }, { name: 'Message', type: 'string', priority: 1 }], cells: [isNode ? 'worker-1' : 'billing', 'Ready', 'production-db', 'Private networking enabled'] }
      if (path.endsWith('/yaml')) { state.documents++; data = { yaml: isNode ? 'apiVersion: v1\nkind: Node\nmetadata:\n  name: worker-1\n' : sqlYaml, generation } }
      else if (parts.length === 8) { state.inventory.push(url); data = [item] } else data = item
    }
    else if (path === '/api/v1/pods') data = [{ name: 'api-with-a-very-long-resource-name', namespace: 'payments', status: 'Running', ready: { current: 1, desired: 1 }, restarts: 0, containerCount: 1, containers: [{ name: 'api', state: 'running', ready: true }], node: 'worker-1', ageSeconds: 20 }]
    else if (path === '/api/v1/workloads') data = [{ name: 'api', namespace: 'payments', kind: 'Deployment', status: 'Healthy', ready: 1, desired: 1, available: 1, updated: 1, ageSeconds: 20 }]
    else if (path === '/api/v1/stream') { await route.fulfill({ status: 503, json: { code: 'CLUSTER_UNAVAILABLE', message: 'Fixture stream unavailable' } }); return }
    if (!['GET', 'HEAD'].includes(request.method())) state.writes.push(path)
    await route.fulfill({ json: { data, meta: { generation, page: pageMeta, coverage: null } } })
  })
  return state
}

test('discover, pin and inspect CRDs with printer columns and a fixed overlay', async ({ page }, testInfo) => {
  const state = await mockViews(page)
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/workloads/custom?add=1')
  const dialog = page.getByRole('dialog', { name: 'Add custom resource' })
  const resourceSearch = dialog.getByRole('searchbox', { name: 'Search available resources' })
  await expect(dialog).toBeVisible()
  await resourceSearch.fill('sqldb')
  await expect(dialog.getByRole('button', { name: 'Pin Node core v1' })).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('discovery-desktop.png') })
  await dialog.getByRole('button', { name: 'Pin SQLDatabase sql.cnrm.cloud.google.com v1beta1' }).click()
  await expect(dialog.getByRole('button', { name: 'Pinned SQLDatabase sql.cnrm.cloud.google.com v1beta1' })).toBeDisabled()
  await expect(dialog).toBeVisible()
  await expect(resourceSearch).toHaveValue('sqldb')
  await expect(page).toHaveURL(/\/workloads\/custom\?add=1$/)
  await resourceSearch.fill('node')
  await dialog.getByRole('button', { name: 'Pin Node core v1' }).click()
  await expect(dialog.getByRole('button', { name: 'Pinned Node core v1' })).toBeDisabled()
  await expect(resourceSearch).toHaveValue('node')
  await dialog.getByRole('button', { name: 'Close resource discovery' }).click()
  await expect(page.getByRole('button', { name: 'Open SQLDatabase billing' })).toBeVisible()
  expect(state.preferences.customViews?.[0].items).toEqual([sql, node])
  await expect(page.getByRole('region', { name: 'Custom Resources', exact: true }).getByRole('link')).toHaveText(['Add Custom Resource', 'SQLDatabase', 'Node'])
  expect(state.inventory.at(-1)?.searchParams.get('namespace')).toBe('payments')
  await expect(page.getByRole('columnheader', { name: 'Status', exact: true })).toBeVisible()
  await expect(page.getByRole('columnheader', { name: 'Message', exact: true })).toHaveCount(0)
  const initial = (await page.locator('.resource-list-pane').boundingBox())!
  await page.getByRole('button', { name: 'Open SQLDatabase billing' }).click()
  await expect(page.getByRole('region', { name: 'SQLDatabase billing' })).toBeVisible()
  await expect(page.getByText('Private networking enabled', { exact: true })).toBeVisible()
  expect((await page.locator('.resource-detail-slot').boundingBox())!.height / 900).toBeCloseTo(.7, 2)
  expect((await page.locator('.resource-list-pane').boundingBox())!.height).toBeCloseTo(initial.height, 0)
  expect(state.documents).toBe(0)
  await page.screenshot({ path: testInfo.outputPath('custom-detail-desktop.png') })
  await page.getByRole('tab', { name: 'YAML', exact: true }).click()
  const preview = page.getByRole('region', { name: 'YAML document', exact: true })
  const previewCode = preview.locator('code')
  await expect(preview).toHaveCount(0)
  expect(state.documents).toBe(0)
  await page.getByRole('button', { name: 'Load authorized YAML' }).click()
  await expect(preview).toContainText('value: c2VjcmV0')
  expect(state.documents).toBe(1)
  await expect(previewCode).toHaveCSS('font-family', /Roboto Mono/)
  await expect(previewCode).toHaveCSS('font-size', '14px')
  await expect(previewCode.locator('span[style*="color:"]').first()).toBeVisible()
  await expect(page.getByRole('textbox', { name: /^(Search|Find) in YAML$/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: /Apply|Edit YAML/ })).toHaveCount(0)
  await preview.hover()
  await page.mouse.wheel(0, 240)
  await expect.poll(() => preview.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
  expect(await page.locator('.workspace-tab-content').evaluate(element => element.scrollTop)).toBe(0)
  await page.getByRole('button', { name: 'Close resource workspace' }).click()
  await expect(page.locator('.resource-detail-slot')).not.toBeVisible()
  await page.reload()
  await expect(page.getByRole('button', { name: 'Open SQLDatabase billing' })).toBeVisible()
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: 'Add custom resource', exact: true }).click()
  await expect(dialog).toBeInViewport({ ratio: .99 })
  await page.screenshot({ path: testInfo.outputPath('discovery-mobile.png') })
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  expect(state.writes.every(path => path === '/api/v1/preferences')).toBe(true)
})

test('pinning keeps catalog scroll and adds the filtered resource to Ctrl+K', async ({ page }) => {
  const catalog = Array.from({ length: 36 }, (_, index): DynamicResource => ({
    kind: `Widget${index}`, group: 'sample.example.com', version: 'v1', resource: `widgets${index}`, namespaced: true, shortNames: [`wdgt${index}`],
  }))
  const state = await mockViews(page, catalog)
  await page.goto('/workloads/custom?add=1')
  const dialog = page.getByRole('dialog', { name: 'Add custom resource' })
  const search = dialog.getByRole('searchbox', { name: 'Search available resources' })
  await search.fill('sample')
  const results = dialog.locator('.resource-discovery-results')
  const first = dialog.getByRole('button', { name: 'Pin Widget34 sample.example.com v1', exact: true })
  await first.scrollIntoViewIfNeeded()
  await results.evaluate(list => { list.scrollTop = list.scrollHeight })
  const position = await results.evaluate(list => list.scrollTop)
  expect(position).toBeGreaterThan(0)
  await first.click()
  await expect(dialog.getByRole('button', { name: 'Pinned Widget34 sample.example.com v1', exact: true })).toBeDisabled()
  expect(await results.evaluate(list => list.scrollTop)).toBe(position)
  await dialog.getByRole('button', { name: 'Pin Widget35 sample.example.com v1', exact: true }).click()
  await expect(dialog.getByRole('button', { name: 'Pinned Widget35 sample.example.com v1', exact: true })).toBeDisabled()
  expect(await results.evaluate(list => list.scrollTop)).toBe(position)
  await expect(search).toHaveValue('sample')
  await expect(page).toHaveURL(/\/workloads\/custom\?add=1$/)
  expect(state.preferences.customViews?.[0].items).toEqual(catalog.slice(-2))
  const openAfterClick = await dialog.getByRole('button', { name: 'Close resource discovery' }).evaluate(button => {
    const nativeDialog = button.closest('dialog')
    button.click()
    return nativeDialog?.open
  })
  expect(openAfterClick).toBe(false)
  await expect(dialog).not.toBeVisible()
  await expect(page).toHaveURL(/\/workloads\/custom$/)

  await page.keyboard.press('Control+k')
  const commandCenter = page.getByRole('dialog', { name: 'Command center' })
  const command = commandCenter.getByRole('combobox', { name: 'Search pages and resources' })
  await expect(command).toBeFocused()
  await page.keyboard.type('wdgt35')
  await expect(command).toHaveValue('wdgt35')
  await expect(commandCenter.getByRole('option')).toHaveCount(1)
  await expect(commandCenter.getByRole('option', { name: /Widget35/, selected: true })).toBeVisible()
  await command.press('Enter')
  await expect(page).toHaveURL(/\/custom-resources\/sample\.example\.com\/v1\/widgets35\/n$/)
  await expect(page.getByRole('table', { name: 'Widget35 resources' })).toBeVisible()
})

test('pins native cluster resources, reorders views and isolates contexts', async ({ page }) => {
  const state = await mockViews(page)
  state.preferences.customViews = [{ clusterProfileId: 1, context: 'development', cluster: 'development', items: [sql, node] }]
  await page.goto('/workloads/custom')
  await page.getByRole('navigation', { name: 'Pinned resource views' }).getByRole('link', { name: 'Node core' }).click()
  await expect(page.getByRole('button', { name: 'Open Node worker-1' })).toBeVisible()
  expect(state.inventory.at(-1)?.searchParams.has('namespace')).toBe(false)
  await page.getByRole('button', { name: 'Open Node worker-1' }).click()
  await page.getByRole('tab', { name: 'YAML', exact: true }).click()
  const preview = page.getByRole('region', { name: 'YAML document', exact: true })
  await expect(preview).toHaveCount(0)
  expect(state.documents).toBe(0)
  await page.getByRole('button', { name: 'Load authorized YAML', exact: true }).click()
  await expect(preview).toContainText('kind: Node')
  await expect(preview.locator('code')).toHaveCSS('font-size', '14px')
  await expect(page.getByRole('textbox', { name: /^(Search|Find) in YAML$/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Edit YAML', exact: true })).toHaveCount(0)
  expect(state.documents).toBe(1)
  await page.getByRole('button', { name: 'Close resource workspace' }).click()
  await page.getByRole('button', { name: 'Manage Node core v1' }).click()
  await page.getByRole('button', { name: 'Move left', exact: true }).click()
  await expect.poll(() => state.preferences.customViews?.[0].items[0].kind).toBe('Node')
  await page.reload()
  await expect(page.getByRole('navigation', { name: 'Pinned resource views' }).getByRole('link').first()).toHaveText('Node core')
  await page.getByRole('button', { name: 'Manage Node core v1' }).click()
  await page.getByRole('button', { name: 'Remove view', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Open SQLDatabase billing' })).toBeVisible()
  expect(state.preferences.customViews?.[0].items).toEqual([sql])
  state.context = 'staging'
  await page.reload()
  await expect(page.getByText('Your resource views, in this context')).toBeVisible()
  expect(state.preferences.customViews?.[0].items).toEqual([sql])
  state.context = 'development'
  await page.reload()
  await expect(page.getByRole('button', { name: 'Open SQLDatabase billing' })).toBeVisible()
})

test('initial columns fit the viewport, then preserve visibility and drag order across reloads', async ({ page }, testInfo) => {
  const state = await mockViews(page)
  await page.goto('/pods')
  const headers = () => page.locator('table thead th[aria-label]').evaluateAll(elements => elements.map(element => element.getAttribute('aria-label')))
  await expect.poll(headers).toEqual(['Namespace', 'Pod', 'Status', 'Ready', 'Restarts', 'CVEs', 'CPU', 'Memory', 'Type'])
  for (const width of [1280, 1440, 1920]) {
    await page.setViewportSize({ width, height: 900 })
    expect(await page.locator('.data-table').evaluate(element => element.scrollWidth <= element.clientWidth + 1)).toBe(true)
  }
  await page.screenshot({ path: testInfo.outputPath('initial-pod-columns.png') })
  await page.setViewportSize({ width: 390, height: 844 })
  await expect.poll(headers).toEqual(['Namespace', 'Pod', 'Status'])
  expect(await page.locator('.data-table').evaluate(element => element.scrollWidth <= element.clientWidth + 1)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('initial-pod-columns-mobile.png') })
  await page.setViewportSize({ width: 1440, height: 900 })
  await expect.poll(headers).toHaveLength(9)
  await page.getByRole('button', { name: 'Choose visible columns' }).click()
  await page.getByRole('checkbox', { name: 'Containers', exact: true }).check()
  await expect.poll(() => state.preferences.columns?.hidden.pods).toEqual(['node', 'owner', 'ip', 'age'])
  await page.keyboard.press('Escape')
  await page.getByRole('columnheader', { name: 'CVEs', exact: true }).dragTo(page.getByRole('columnheader', { name: 'Status', exact: true }))
  await expect.poll(() => state.preferences.columns?.order?.pods?.slice(0, 3)).toEqual(['namespace', 'name', 'cves'])
  await page.reload()
  await expect.poll(headers).toEqual(['Namespace', 'Pod', 'CVEs', 'Status', 'Ready', 'Restarts', 'CPU', 'Memory', 'Type', 'Containers'])
  await page.goto('/workloads/kind/deployments')
  await expect.poll(headers).toEqual(['Namespace', 'Name', 'Status', 'Ready / Progress', 'Type', 'Age'])
  expect(state.preferences.columns?.order?.pods?.slice(0, 3)).toEqual(['namespace', 'name', 'cves'])
})
