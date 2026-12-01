import { expect, test } from '@playwright/test'
import { readFile } from 'node:fs/promises'

// Shared mock fabric for the post-MVP features: global resource search
// (F7-04), saved favorites (F7-01) and the YAML diff against last-applied
// (F7-02). All cluster data is route-mocked; nothing reaches a real API.
const generation = 'gen_features_e2e'

function statusPayload() {
  return {
    version: 'test', commit: 'test', buildDate: 'test', port: 2748,
    components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map((name) => [name, {
      status: name === 'application' || name === 'cluster' ? 'healthy' : 'unknown', code: 'TEST', message: 'ready', checkedAt: null,
    }])),
    selection: {
      clusterProfileId: 1, context: 'development', cluster: 'kind-kubepeep', scopeId: 1, scopeName: 'Restricted',
      scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation,
    },
  }
}

const pod = { namespace: 'payments', name: 'api-abc', status: 'Running', ready: { current: 1, desired: 1 }, restarts: 0, node: 'worker-1', ip: '10.0.0.8', owner: { kind: 'Deployment', name: 'api' }, ageSeconds: 60, problematic: false }

const node = { name: 'worker-1', status: 'Ready', ready: true, roles: ['control-plane'], kubeletVersion: '1.32.0', internalIP: '192.168.8.10', ageSeconds: 86400 }

let preferences = {
  version: 1 as const,
  ui: { language: 'en' as const },
  logs: { wrap: false, timestamps: true, tailLines: 200 },
  dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] as string[] },
  filters: {
    workloads: { version: 1 as const, items: [] },
    pods: { version: 1 as const, items: [] },
    events: { version: 1 as const, items: [] },
    logs: { version: 1 as const, items: [] },
  },
  favorites: { version: 1 as const, items: [] as Array<{ id: string; kind: string; namespace: string; name: string }> },
}

const meta = { generation }

test.beforeEach(async ({ context }) => {
  preferences = {
    version: 1,
    ui: { language: 'en' },
    logs: { wrap: false, timestamps: true, tailLines: 200 },
    dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] },
    filters: {
      workloads: { version: 1, items: [] },
      pods: { version: 1, items: [] },
      events: { version: 1, items: [] },
      logs: { version: 1, items: [] },
    },
    favorites: { version: 1, items: [] },
  }
  await context.route('**/api/v1/**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    let data: unknown = []
    let responseMeta: Record<string, unknown> = meta
    if (url.pathname === '/api/v1/status') data = statusPayload()
    else if (url.pathname === '/api/v1/cluster/profiles') data = []
    else if (url.pathname === '/api/v1/session') data = { csrfToken: 'csrf_features', origin: 'http://127.0.0.1:4173', generation, expiresAt: '2026-09-02T18:00:00Z' }
    else if (url.pathname === '/api/v1/preferences' && request.method() === 'PUT') {
      preferences = request.postDataJSON() as typeof preferences
      data = preferences
    } else if (url.pathname === '/api/v1/preferences') data = preferences
    else if (url.pathname === '/api/v1/pods' && url.searchParams.has('limit')) {
      data = [pod]
      responseMeta = { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'collection' }, coverage: null }
    } else if (url.pathname === '/api/v1/pods/payments/api-abc') {
      data = {
        metadata: { namespace: 'payments', name: 'api-abc', uid: 'uid-api', resourceVersion: '17', creationTimestamp: '2026-08-17T10:00:00Z', labels: {} },
        summary: pod,
        conditions: [],
        containers: [{ spec: { name: 'api', image: 'example/api:1', ports: [] }, type: 'regular', ready: true, restartCount: 0, state: 'running', reason: null }],
        initContainers: [],
        ephemeralContainers: [],
        relatedEvents: [],
      }
    } else if (url.pathname === '/api/v1/resources/pods/payments/api-abc/yaml') {
      data = { generation, kind: 'Pod', updateCapability: 'yaml.pods.update', yaml: 'apiVersion: v1\nkind: Pod\nmetadata:\n  name: api-abc\n  namespace: payments\n  uid: uid-api\n  resourceVersion: "17"\n  annotations:\n    example: "1"\nspec:\n  containers:\n  - name: api\n    image: example/api:1\n' }
    } else if (url.pathname === '/api/v1/permissions') {
      data = { generation, decisions: [], truncated: false }
    } else if (url.pathname === '/api/v1/resources/pods/payments/api-abc/yaml-diff') {
      data = {
        absent: false, truncated: false,
        lines: [
          { kind: 'same', text: 'metadata:' },
          { kind: 'removed', text: '  example: "1"' },
          { kind: 'added', text: '  example: "2"' },
        ],
      }
    } else if (url.pathname === '/api/v1/nodes' && url.searchParams.has('limit')) {
      data = [node]
      responseMeta = { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'page' }, coverage: { requestedNamespaces: 0, completedNamespaces: 0, deniedNamespaces: [], failed: [] } }
    } else if (url.pathname === '/api/v1/nodes/worker-1') {
      data = {
        metadata: { namespace: '', name: 'worker-1', uid: 'uid-node', resourceVersion: '42', creationTimestamp: '2026-06-01T10:00:00Z', labels: {} },
        status: 'Ready', ready: true, roles: ['control-plane'], kubeletVersion: '1.32.0', internalIP: '192.168.8.10',
        conditions: [{ type: 'Ready', status: 'True', reason: 'KubeletReady', message: 'kubelet is posting ready status', lastTransitionTime: '2026-06-01T10:05:00Z' }],
        capacity: { cpu: '8', memory: '16Gi' }, allocatable: { cpu: '8', memory: '16Gi' }, taints: [], truncated: false,
      }
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data, meta: responseMeta }) })
  })
})

test('global search navigates to resources already loaded in the session (F7-04)', async ({ page }) => {
  await page.goto('/pods')
  await expect(page.getByRole('heading', { name: 'Pods' })).toBeVisible()
  await page.waitForTimeout(300) // allow the bounded pod page cache to populate

  await page.keyboard.press('Control+k')
  const input = page.getByRole('combobox', { name: 'Search pages and resources' })
  await input.fill('api-abc')
  const option = page.getByRole('option', { name: /api-abc/ })
  await expect(option).toBeVisible()
  await option.click()
  await expect(page).toHaveURL(/\/pods\/payments\/api-abc$/)
  await page.keyboard.press('Control+k')
  await input.fill('api-abc')
  await expect(option).toHaveCount(1)
  await expect(page.getByRole('dialog', { name: 'Command center' })).not.toContainText('recent')
  await expect(page.getByRole('button', { name: 'clear recent' })).toHaveCount(0)
})

test('favorite star persists through the allowlisted preferences PUT (F7-01)', async ({ page }) => {
  await page.goto('/pods')
  await expect(page.getByRole('heading', { name: 'Pods' })).toBeVisible()
  await page.waitForTimeout(300)

  await page.getByRole('button', { name: /Open Pod api-abc in payments/i }).click()
  await expect(page).toHaveURL(/\/pods\/payments\/api-abc$/)
  await expect(page.getByRole('region', { name: 'Pod api-abc' })).toBeVisible()
  const star = page.getByRole('button', { name: 'Add api-abc to favorites' })
  await expect(star).toBeEnabled()
  await star.click()

  await expect.poll(() => preferences.favorites?.items.length).toBe(1)
  expect(preferences.favorites.items[0]).toMatchObject({ kind: 'pod', namespace: 'payments', name: 'api-abc' })
  await expect(page.getByRole('button', { name: 'Remove api-abc from favorites' })).toBeVisible()

  await page.keyboard.press('Control+k')
  const input = page.getByRole('combobox', { name: 'Search pages and resources' })
  await input.fill('favorite')
  await expect(page.getByRole('option', { name: /deployment · payments|pod · payments/i }).first()).toBeVisible()
})

test('yaml diff preserves indentation and closes on demand or YAML reload (F7-02)', async ({ page }) => {
  await page.goto('/pods')
  await expect(page.getByRole('heading', { name: 'Pods' })).toBeVisible()
  await page.waitForTimeout(300)

  await page.getByRole('button', { name: /Open Pod api-abc in payments/i }).click()
  await expect(page).toHaveURL(/\/pods\/payments\/api-abc$/)
  await expect(page.getByRole('region', { name: 'Pod api-abc' })).toBeVisible()
  await page.getByRole('tab', { name: 'YAML' }).click()
  const load = page.getByRole('button', { name: 'Load authorized YAML' })
  const preview = page.getByLabel('YAML document', { exact: true })
  const openDiff = page.getByRole('button', { name: 'Diff vs last-applied' })
  const closeDiff = page.getByRole('button', { name: 'Close diff' })
  await load.click()
  await expect(preview).toContainText('resourceVersion: "17"')

  await openDiff.click()
  const diff = page.getByLabel('YAML diff against last-applied')
  await expect(diff).toBeVisible()
  expect(await diff.locator(':scope > div').allTextContents()).toEqual(['  metadata:', '-   example: "1"', '+   example: "2"'])
  await expect(diff).toHaveCSS('white-space', 'pre')
  await expect(diff).toHaveCSS('font-size', '14px')
  await expect(diff).toHaveCSS('line-height', '21px')

  await closeDiff.click()
  await expect(diff).toHaveCount(0)
  await expect(preview).toBeVisible()

  await openDiff.click()
  await expect(diff).toBeVisible()
  let finishReload!: () => void
  const reload = new Promise<void>((resolve) => { finishReload = resolve })
  await page.route('**/api/v1/resources/pods/payments/api-abc/yaml', async (route) => {
    await reload
    return route.fulfill({ json: { data: {
      generation, kind: 'Pod', updateCapability: 'yaml.pods.update', yaml: 'apiVersion: v1\nkind: Pod\nmetadata:\n  resourceVersion: "18"\n',
    }, meta } })
  })
  await load.click()
  try {
    await expect(page.getByRole('button', { name: 'Loading YAML…' })).toBeDisabled()
    await expect(diff).toHaveCount(0)
    await expect(openDiff).toBeDisabled()
  } finally {
    finishReload()
  }
  await expect(preview).toContainText('resourceVersion: "18"')
  await expect(diff).toHaveCount(0)
  await expect(openDiff).toHaveAttribute('aria-expanded', 'false')

  await page.route('**/api/v1/resources/pods/payments/api-abc/yaml-diff', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: { absent: true, truncated: false, lines: [] }, meta }) })
  })
  await openDiff.click()
  const baselineMissing = page.getByText('No last-applied baseline was found.')
  await expect(baselineMissing).toBeVisible()
  await expect(diff).toHaveCount(0)
  await closeDiff.click()
  await expect(baselineMissing).toHaveCount(0)
})

test('YAML preview wraps long values and copies or downloads the original text', async ({ page }) => {
  const yaml = `apiVersion: v1\nkind: Pod\nmetadata:\n  annotations:\n    longValue: ${'A'.repeat(1000)}\n`
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (value: string) => { sessionStorage.setItem('copied-yaml-test', value) } },
    })
  })
  await page.route('**/api/v1/resources/pods/payments/api-abc/yaml', (route) => route.fulfill({ json: { data: {
    generation, kind: 'Pod', updateCapability: 'yaml.pods.update', yaml,
  }, meta } }))
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/pods/payments/api-abc')
  await page.getByRole('tab', { name: 'YAML' }).click()
  await page.getByRole('button', { name: 'Load authorized YAML' }).click()
  const preview = page.getByRole('region', { name: 'YAML document', exact: true })
  const overflow = () => preview.locator('code').evaluate((code) => {
    const scrollContainer = code.parentElement!
    return scrollContainer.scrollWidth - scrollContainer.clientWidth
  })
  await expect.poll(overflow).toBeGreaterThan(100)
  await page.getByRole('button', { name: 'Wrap', exact: true }).click()
  await expect.poll(overflow).toBeLessThanOrEqual(1)

  const copy = page.getByRole('button', { name: 'Copy YAML to clipboard' })
  await copy.click()
  await expect(copy).toHaveText('Copied')
  expect(await page.evaluate(() => sessionStorage.getItem('copied-yaml-test'))).toBe(yaml)
  const downloading = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download YAML' }).click()
  const download = await downloading
  expect(download.suggestedFilename()).toBe('resource.yaml')
  expect(await readFile((await download.path())!, 'utf8')).toBe(yaml)

  await page.getByRole('button', { name: 'Unwrap', exact: true }).click()
  await expect.poll(overflow).toBeGreaterThan(100)
})

test('bulk namespace paste previews counts and saves one scope without cluster discovery (U12)', async ({ page, context }) => {
  test.setTimeout(60_000)
  const savedScopes: Array<{ id: number; clusterProfileId: number; context: string; name: string; mode: string; namespaces: string[]; isDefault: boolean }> = []
  // Context-level routes registered after beforeEach win route precedence.
  await context.route(/\/api\/v1\/namespace-scopes/, async (route) => {
    const request = route.request()
    if (request.method() === 'GET') {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: savedScopes, meta }) })
      return
    }
    if (new URL(request.url()).pathname.endsWith('validate')) {
      // Denial keeps the syntactically valid list intact (U12 contract); the
      // mock applies the same name rule as the real backend.
      const body = request.postDataJSON() as { rawInput?: string }
      const valid: string[] = []
      const invalid: Array<{ input: string; code: string }> = []
      for (const name of new Set((body.rawInput ?? '').split(/[\s,]+/).map((item) => item.trim()).filter(Boolean))) {
        if (/^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$/.test(name) && name.length <= 63) valid.push(name)
        else invalid.push({ input: name, code: 'INVALID_NAMESPACE_NAME' })
      }
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: { valid, validCount: valid.length, duplicateCount: 0, discardedEmptyCount: 0, invalid, invalidCount: invalid.length, existence: { checked: false, reasonCode: 'NAMESPACE_LIST_FORBIDDEN' } }, meta }) })
      return
    }
    if (request.method() === 'POST') {
      const payload = request.postDataJSON() as { name?: string; mode: string; rawInput?: string }
      const parsed = payload.rawInput?.split(/[\s,]+/).map((item) => item.trim()).filter(Boolean) ?? []
      const scope = { id: savedScopes.length + 1, clusterProfileId: 1, context: 'development', name: payload.name ?? 'Batch', mode: payload.mode, namespaces: [...new Set(parsed)], isDefault: savedScopes.length === 0 }
      savedScopes.push(scope)
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: { ...scope, defaultNamespace: scope.namespaces[0] ?? null, version: 1, createdAt: '2026-09-05T00:00:00Z', updatedAt: '2026-09-05T00:00:00Z' }, meta }) })
      return
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [], meta }) })
  })
  await context.route('**/api/v1/namespace-scopes/1/select*', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: { selected: true }, meta }) })
  })
  await context.route(/\/api\/v1\/namespaces(\?.*)?$/, async (route) => {
    await route.fulfill({ status: 403, contentType: 'application/json', body: JSON.stringify({ code: 'FORBIDDEN', message: 'list namespaces denied' }) })
  })

  await page.goto('/namespaces')
  await expect(page.getByRole('heading', { name: 'Create your first namespace scope' })).toBeVisible()
  await page.getByLabel('Scope name').fill('Batch fleet')
  await expect(page.getByRole('radio', { name: 'All' })).toBeDisabled()
  await page.getByRole('button', { name: 'Continue' }).click()
  const input = page.getByLabel('Namespace input')
  const names = Array.from({ length: 100 }, (_, index) => `fleet-${String(index + 1).padStart(3, '0')}`)
  await input.fill(`${names.join(', ')}, fleet-001, invalid_name,`)
  await expect(page.getByText('duplicates removed', { exact: false })).toBeVisible()
  await expect(page.locator('[aria-label="Namespace validation counters"]')).toContainText('100')
  await expect(page.locator('[aria-label="Parsed namespaces"]')).toContainText('invalid_name')

  // Invalid entries keep the save fail-closed until they are explicitly removed.
  await page.getByRole('button', { name: 'Remove invalid namespace invalid_name' }).click({ timeout: 15_000 })
  // The automatic existence check runs without any click: the client tried to
  // list namespaces, was denied, and still offers the save (U12).
  await expect(page.getByText('Namespace listing is denied for this identity')).toBeVisible()
  await page.getByRole('button', { name: 'Create default scope' }).click()
  await expect.poll(() => savedScopes.length).toBe(1)
  expect(savedScopes[0].namespaces).toHaveLength(100)
  await expect(page.getByText('Scope “Batch fleet” was saved as the default.')).toBeVisible()

  // The mocked session already carries scopeId 1, so the saved scope renders as active.
  await expect(page.getByRole('button', { name: /Edit Batch fleet/i })).toBeVisible()
  await expect(page.getByText('active', { exact: true })).toBeVisible()
})

test('nodes lists and details without namespace scope and honors authorization (R02/V1)', async ({ page }) => {
  await page.goto('/nodes')
  await expect(page.getByRole('heading', { name: 'Nodes' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Open Node worker-1' })).toBeVisible()
  await expect(page.getByText('Cluster-scoped result')).toBeVisible()

  await page.getByRole('button', { name: /Open Node worker-1/i }).click()
  await expect(page).toHaveURL(/\/nodes\/worker-1$/)
  await expect(page.getByRole('region', { name: 'Node worker-1' })).toBeVisible()
  await expect(page.getByText('control-plane').first()).toBeVisible()
  await expect(page.getByText('Kubelet', { exact: true })).toBeVisible()
  await expect(page.getByText('1.32.0').first()).toBeVisible()
  await page.getByRole('tab', { name: 'Conditions' }).click()
  await expect(page.getByText('Condition', { exact: true })).toBeVisible()
})

test('nodes route is reachable from the sidebar navigation tree (V1-08)', async ({ page }) => {
  await page.goto('/')
  await page.getByRole('navigation', { name: 'Primary navigation' }).getByRole('link', { name: 'Nodes', exact: true }).click()
  await expect(page).toHaveURL(/\/nodes$/)
  await expect(page.getByRole('heading', { name: 'Nodes' })).toBeVisible()
})

test('storage tabs render honest states and navigate (R23-R27/V2)', async ({ page }) => {
  const pv = { name: 'pv-data', status: 'Available', capacity: '10Gi', accessModes: ['ReadWriteOnce'], reclaimPolicy: 'Retain', storageClass: 'standard', claim: null, ageSeconds: 3600 }
  await page.route('**/api/v1/persistent-volumes*', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [pv], meta: { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'page' }, coverage: { requestedNamespaces: 0, completedNamespaces: 0, deniedNamespaces: [], failed: [] } } }) })
  })
  await page.route('**/api/v1/persistent-volume-claims*', async (route) => {
    await route.fulfill({ status: 403, contentType: 'application/json', body: JSON.stringify({ code: 'FORBIDDEN', message: 'Access to this resource was denied.' }) })
  })

  await page.goto('/storage/persistent-volumes')
  await expect(page.getByRole('heading', { name: 'Storage' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Open pv-data' })).toBeVisible()
  // No fictitious namespace fan-out for cluster-scoped lists.
  await expect(page.getByText('Cluster-scoped result')).toBeVisible()

  await page.getByRole('navigation', { name: 'Storage resources', exact: true }).getByRole('link', { name: 'PersistentVolumeClaims', exact: true }).click()
  await expect(page).toHaveURL(/\/storage\/persistent-volume-claims$/)
  // Denial is authoritative: never an empty result.
  await expect(page.getByText('Access to this resource was denied.')).toBeVisible()
})

test('leases page lists authorized leases in the scoped namespaces (R05/V2)', async ({ page }) => {
  const lease = { namespace: 'payments', name: 'leader-election', holderName: 'api-abc', durationSeconds: 15, renewTime: '2026-09-05T01:00:00Z', ageSeconds: 120 }
  await page.route('**/api/v1/leases?*', async (route) => {
    const url = new URL(route.request().url())
    const data = url.pathname === '/api/v1/leases' ? [lease] : []
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data, meta: { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'page' }, coverage: { requestedNamespaces: 1, completedNamespaces: 1, deniedNamespaces: [], failed: [] } } }) })
  })

  await page.goto('/leases')
  await expect(page.getByRole('heading', { name: 'Leases' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Open Lease leader-election in payments' })).toBeVisible()
  await expect(page.getByText('api-abc').first()).toBeVisible()
})


test('the first scope can be picked and becomes the active default (U12 picker path)', async ({ page, context }) => {
  test.setTimeout(60_000)
  const savedScopes: Array<{ id: number; clusterProfileId: number; context: string; name: string; mode: string; namespaces: string[]; isDefault: boolean; defaultNamespace: string | null; version: number }> = []
  let selected: number | null = null
  const currentSelection = () => ({
    ...statusPayload().selection,
    scopeId: selected,
    scopeName: selected ? savedScopes[0].name : null,
    scopeMode: selected ? savedScopes[0].mode : null,
    scopeSource: selected ? 'saved' : 'none',
    defaultNamespace: selected ? savedScopes[0].defaultNamespace : null,
    namespaceCount: selected ? savedScopes[0].namespaces.length : 0,
  })
  await context.route('**/api/v1/status', async (route) => {
    await route.fulfill({ json: { data: { ...statusPayload(), selection: currentSelection() }, meta } })
  })
  await context.route('**/api/v1/namespaces?*', async (route) => {
    const continued = new URL(route.request().url()).searchParams.get('continue') === 'next-namespaces'
    const names = continued ? ['beta', 'gamma'] : ['alpha']
    const data = names.map((name) => ({ name, phase: 'Active', selected: false }))
    await route.fulfill({ json: { data, meta: { ...meta, page: { next: continued ? '' : 'next-namespaces', limit: 500 } } } })
  })
  await context.route(/\/api\/v1\/namespace-scopes/, async (route) => {
    const request = route.request()
    if (request.method() === 'GET') {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: savedScopes, meta }) })
      return
    }
    if (new URL(request.url()).pathname.endsWith('/select')) {
      expect(savedScopes[0].isDefault).toBe(true)
      expect(request.postDataJSON()).toEqual({ expectedGeneration: generation })
      selected = savedScopes[0].id
      await route.fulfill({ json: { data: currentSelection(), meta } })
      return
    }
    if (new URL(request.url()).pathname.endsWith('validate')) {
      const body = request.postDataJSON() as { rawInput?: string }
      const names = [...new Set((body.rawInput ?? '').split(/[\s,]+/).map((item) => item.trim()).filter(Boolean))]
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: { valid: names, validCount: names.length, duplicateCount: 0, discardedEmptyCount: 0, invalid: [], invalidCount: 0, existence: { checked: true, reasonCode: 'NAMESPACE_LIST_ALLOWED' } }, meta }) })
      return
    }
    if (request.method() === 'POST') {
      const payload = request.postDataJSON() as { name?: string; mode: string; rawInput?: string }
      const parsed = payload.rawInput?.split(/[\s,]+/).map((item) => item.trim()).filter(Boolean) ?? []
      const scope = { id: savedScopes.length + 1, clusterProfileId: 1, context: 'development', name: payload.name ?? 'Picked', mode: payload.mode, namespaces: [...new Set(parsed)], isDefault: savedScopes.length === 0, defaultNamespace: parsed[0] ?? null, version: 1 }
      savedScopes.push(scope)
      await route.fulfill({ json: { data: scope, meta } })
      return
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: [], meta }) })
  })

  await page.goto('/namespaces')
  await expect(page.getByRole('heading', { name: 'Create your first namespace scope' })).toBeVisible()
  await expect(page.getByLabel('Scope name')).toHaveValue('default')
  await expect(page.getByRole('radio', { name: 'List' })).toBeChecked()
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('Namespaces in this cluster (3)')).toBeVisible()

  await page.getByRole('button', { name: 'alpha', exact: true }).click()
  await page.getByRole('textbox', { name: 'Filter cluster namespaces' }).fill('beta')
  await page.getByRole('button', { name: 'beta', exact: true }).click()
  await expect(page.getByText('2 selected')).toBeVisible()
  await expect(page.getByLabel('Namespace input')).not.toBeVisible()

  await page.getByRole('button', { name: 'Create default scope' }).click()
  await expect.poll(() => selected).toBe(1)
  expect(savedScopes[0]).toMatchObject({ name: 'default', namespaces: ['alpha', 'beta'], isDefault: true })
  await expect(page.getByText('active', { exact: true })).toBeVisible()
  await expect(page.getByLabel('Scope name')).toHaveValue('default-2')
})

test('a kubeconfig file can be removed and added back without removing the remaining source', async ({ page, context }) => {
  let removed = false
  await context.route('**/api/v1/cluster/profiles', route => route.fulfill({ json: { data: [{
    id: 1, name: 'Combined', isDefault: true, kubeconfigFiles: [
      ...(!removed ? [{ position: 0, displayPath: 'first.yaml' }] : []),
      { position: 1, displayPath: 'remaining.yaml' },
    ],
  }], meta } }))
  await context.route('**/api/v1/cluster/profiles/1', async (route) => {
    expect(route.request().method()).toBe('DELETE')
    expect(route.request().headers()['x-kubepeep-csrf']).toBe('csrf_features')
    expect(route.request().postDataJSON()).toEqual({ confirmed: true, expectedGeneration: generation, position: 0 })
    removed = true
    await route.fulfill({ status: 204 })
  })
  await context.route('**/api/v1/cluster/profiles/import', async (route) => {
    expect(route.request().postDataJSON()).toEqual({ path: '/example/first.yaml' })
    removed = false
    await route.fulfill({ json: { data: { id: 1, name: 'Combined', isDefault: true, kubeconfigFiles: [
      { position: 0, displayPath: 'first.yaml' }, { position: 1, displayPath: 'remaining.yaml' },
    ] }, meta } })
  })

  await page.goto('/')
  await page.getByRole('button', { name: 'Manage kubeconfigs' }).click()
  await page.getByRole('button', { name: 'Remove first.yaml' }).click()
  const confirmation = page.getByRole('dialog', { name: 'Remove kubeconfig?' })
  await expect(confirmation).toContainText('The file stays on disk')
  expect(removed).toBe(false)
  await confirmation.getByRole('button', { name: 'Remove kubeconfig' }).click()
  await expect(page.getByRole('button', { name: 'Remove remaining.yaml' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Remove first.yaml' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('option', { name: 'remaining.yaml', exact: true })).toBeAttached()

  await page.getByRole('button', { name: 'Add kubeconfig' }).click()
  const importer = page.getByRole('dialog', { name: 'Add kubeconfig' })
  await importer.getByRole('button', { name: 'Use local path' }).click()
  await importer.getByRole('textbox', { name: 'Local kubeconfig path' }).fill('/example/first.yaml')
  await importer.getByRole('button', { name: 'Add source' }).click()
  await expect(importer).toHaveCount(0)
  await page.getByRole('button', { name: 'Manage kubeconfigs' }).click()
  await expect(page.getByRole('button', { name: 'Remove first.yaml' })).toBeVisible()
})

test('pod inventory and detail show lifecycle states without a problem badge', async ({ page }) => {
  const starting = { ...pod, status: 'Pending', ready: { current: 0, desired: 1 }, starting: true }
  const terminating = { ...pod, name: 'retiring-api', status: 'Failed', terminating: true }
  await page.route('**/api/v1/pods?*', async (route) => {
    await route.fulfill({ json: { data: [starting, terminating], meta: { ...meta, page: { limit: 100, next: '', complete: true } } } })
  })
  await page.route('**/api/v1/pods/payments/api-abc', async (route) => {
    await route.fulfill({ json: { data: {
      metadata: { namespace: 'payments', name: pod.name, uid: 'uid-api', resourceVersion: '17', creationTimestamp: '2026-08-17T10:00:00Z', labels: {} },
      summary: starting,
      conditions: [], containers: [], initContainers: [], ephemeralContainers: [], relatedEvents: [],
    }, meta } })
  })

  await page.goto('/pods')
  const openStarting = page.getByRole('button', { name: 'Open Pod api-abc in payments' })
  const startingRow = page.getByRole('row').filter({ has: openStarting })
  const terminatingRow = page.getByRole('row').filter({ has: page.getByRole('button', { name: 'Open Pod retiring-api in payments' }) })
  await expect(startingRow.getByText('Starting', { exact: true })).toBeVisible()
  await expect(terminatingRow.getByText('Terminating', { exact: true })).toBeVisible()
  await expect(startingRow.getByText('problem', { exact: true })).toHaveCount(0)
  await expect(terminatingRow.getByText('problem', { exact: true })).toHaveCount(0)

  await openStarting.click()
  await expect(page.getByRole('tabpanel').getByText('Starting', { exact: true })).toBeVisible()
})

for (const transport of ['web', 'desktop-bridge'] as const) {
  test(`Pod without related events stays visible via ${transport}`, async ({ page }) => {
    const errors: string[] = []
    page.on('pageerror', (error) => errors.push(error.message))
    if (transport === 'desktop-bridge') {
		// Exercises the frontend Wails transport; native runtime is a separate gate.
		await page.addInitScript(() => {
			const requests = new Map<string, AbortController>()
			const invoke = async (method: string, path: string, headers: Record<string, string>, body: string, signal?: AbortSignal) => {
				const response = await fetch(path, { method, headers, body: body || undefined, signal })
				return { status: response.status, headers: { 'Content-Type': [response.headers.get('Content-Type') ?? 'application/json'] }, body: await response.text() }
			}
			Object.assign(window, { go: { desktop: { Bridge: {
				PlatformInfo: async () => ({ mode: 'desktop', streamBase: location.origin, version: 'test', commit: 'test', buildDate: 'test' }),
				Invoke: invoke,
				InvokeCancelable: async (requestID: string, method: string, path: string, headers: Record<string, string>, body: string) => {
					const controller = new AbortController()
					requests.set(requestID, controller)
					try {
						return await invoke(method, path, headers, body, controller.signal)
					} finally {
						requests.delete(requestID)
					}
				},
				Cancel: async (requestID: string) => { requests.get(requestID)?.abort() },
			} } } })
		})
    }
    await page.route('**/api/v1/pods/payments/api-abc', async (route) => {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: {
        metadata: { namespace: 'payments', name: 'api-abc', uid: 'uid-no-events', resourceVersion: '17', labels: {} },
        summary: pod, conditions: [], containers: [], initContainers: [], ephemeralContainers: [], relatedEvents: null,
      }, meta }) })
    })
    await page.goto(transport === 'desktop-bridge' ? '/' : '/pods')
    if (transport === 'desktop-bridge') {
      await expect(page.getByRole('heading', { name: 'Cluster overview' })).toBeVisible()
      await page.getByRole('button', { name: 'Workloads', exact: true }).click()
      await page.getByRole('link', { name: 'Pods', exact: true }).click()
    }
    await page.getByRole('button', { name: 'Open Pod api-abc in payments' }).click()
    await expect(page.getByRole('region', { name: 'Pod api-abc' })).toContainText('uid-no-events')
    await expect(page.getByRole('heading', { name: 'Pods', exact: true })).toBeVisible()
    if (transport === 'web') {
      await page.reload()
      await expect(page.getByRole('region', { name: 'Pod api-abc' })).toContainText('uid-no-events')
    }
    expect(errors).toEqual([])
  })
}
