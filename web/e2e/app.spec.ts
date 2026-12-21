import { expect, test } from '@playwright/test'

// Enabled destinations of the Kubernetes navigation tree, in sidebar order.
const navCatalog = [
  ['/', 'Overview', 'Cluster overview'],
  ['/nodes', 'Nodes', 'Nodes'],
  ['/events', 'Events', 'Events'],
  ['/namespaces', 'Namespaces', 'Create a namespace scope'],
  ['/leases', 'Leases', 'Leases'],
  ['/workloads', 'Overview', 'Workloads'],
  ['/workloads/kind/deployments', 'Deployments', 'Workloads'],
  ['/pods', 'Pods', 'Pods'],
  ['/workloads/kind/replicasets', 'ReplicaSets', 'Workloads'],
  ['/workloads/kind/daemonsets', 'DaemonSets', 'Workloads'],
  ['/workloads/kind/statefulsets', 'StatefulSets', 'Workloads'],
  ['/workloads/kind/jobs', 'Jobs', 'Workloads'],
  ['/workloads/kind/cronjobs', 'CronJobs', 'Workloads'],
  ['/helm/releases/secrets', 'Releases', 'Helm Releases'],
  ['/network/services', 'Services', 'Network'],
  ['/network/endpoints', 'Endpoints', 'Network'],
  ['/network/endpoint-slices', 'EndpointSlices', 'Network'],
  ['/network/ingresses', 'Ingresses', 'Network'],
  ['/network/ingress-classes', 'IngressClasses', 'Network'],
  ['/network/network-policies', 'NetworkPolicies', 'Network'],
  ['/network/gateway-api/gateways', 'Gateway API', 'Gateway API'],
  ['/network/port-forwards', 'Port Forwarding', 'Network'],
  ['/config/configmaps', 'ConfigMaps', 'Configuration'],
  ['/config/secrets', 'Secrets', 'Configuration'],
  ['/configuration/resource-quotas', 'ResourceQuotas', 'Configuration'],
  ['/configuration/limit-ranges', 'LimitRanges', 'Configuration'],
  ['/configuration/hpas', 'HorizontalPodAutoscalers', 'Configuration'],
  ['/configuration/pdbs', 'PodDisruptionBudgets', 'Configuration'],
  ['/custom-resources?add=1', 'Add Custom Resource', 'Custom resources'],
  ['/storage/persistent-volumes', 'PersistentVolumes', 'Storage'],
  ['/storage/persistent-volume-claims', 'PersistentVolumeClaims', 'Storage'],
  ['/storage/volume-attachments', 'VolumeAttachments', 'Storage'],
  ['/storage/storage-classes', 'StorageClasses', 'Storage'],
  ['/storage/csi-nodes', 'CSINodes', 'Storage'],
  ['/storage/csi-drivers', 'CSIDrivers', 'Storage'],
  ['/service-accounts', 'ServiceAccounts', 'ServiceAccounts'],
  ['/access/roles', 'Roles', 'Access Control'],
  ['/access/role-bindings', 'RoleBindings', 'Access Control'],
  ['/access/cluster-roles', 'ClusterRoles', 'Access Control'],
  ['/access/cluster-role-bindings', 'ClusterRoleBindings', 'Access Control'],
  ['/permissions', 'Permissions', 'Permission matrix'],
  ['/security/cves', 'CVEs', 'CVEs'],
  ['/logs', 'Logs', 'Logs'],
  ['/administration/customresourcedefinitions', 'CustomResourceDefinitions', 'Administration'],
  ['/administration/priority-classes', 'PriorityClasses', 'Administration'],
  ['/administration/runtime-classes', 'RuntimeClasses', 'Administration'],
  ['/administration/mutating-webhook-configurations', 'Mutating Webhooks', 'Administration'],
  ['/administration/validating-webhook-configurations', 'Validating Webhooks', 'Administration'],
  ['/settings', 'Settings', 'Settings'],
] as const

// Sidebar groups start collapsed (F6 default); expand every group so the
// full catalog is mounted.
async function expandSidebarGroups(page: import('@playwright/test').Page) {
  // One DOM pass avoids locator invalidation while React re-renders.
  await page.getByRole('navigation', { name: 'Primary navigation' }).evaluate((nav) => {
    nav.querySelectorAll<HTMLButtonElement>('button[aria-expanded="false"]').forEach((button) => button.click())
  })
}

test('serves the application shell and preserves History API navigation', async ({ page }) => {
  test.setTimeout(90_000)
  await page.route('**/api/v1/resource-discovery', (route) => route.fulfill({ json: {
    data: { resources: [], failures: [], truncated: false }, meta: { generation: 'gen_navigation' },
  } }))
  await page.route('**/api/v1/namespace-scopes?*', (route) => route.fulfill({ json: {
    data: [{ id: 1, clusterProfileId: 1, context: 'development', name: 'Restricted', mode: 'list', namespaces: ['allowed'], defaultNamespace: 'allowed', isDefault: true, version: 1 }],
    meta: { generation: 'gen_navigation' },
  } }))
  // Navigation is exercised with a resolved scope. Resource routes must not
  // mount while the initial status/default-scope decision is still pending.
  await page.route('**/api/v1/status', async (route) => {
    const components = Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map((name) => [name, {
      status: name === 'application' || name === 'cluster' ? 'healthy' : 'unknown', code: 'TEST', message: 'ready', checkedAt: null,
    }]))
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          version: 'test', commit: 'test', buildDate: 'test', port: 2748, components,
          selection: {
            clusterProfileId: 1, context: 'development', cluster: 'kind-kubepeep', scopeId: 1,
            scopeName: 'Restricted', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'allowed',
            namespaceCount: 1, generation: 'gen_navigation',
          },
        },
        meta: { generation: 'gen_navigation', collectedAt: '2026-09-29T12:00:00Z' },
      }),
    })
  })
  await page.goto('/')

  await expect(page.getByLabel('Primary navigation')).toBeVisible()
  await expect(page.getByRole('img', { name: 'KubePeep' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Cluster overview' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Open command center' })).toBeVisible()
  // Sidebar groups start collapsed (F6 default); expand every group so the
  // full catalog is mounted.
  await expandSidebarGroups(page)
  const renderedDestinations = await page.getByRole('navigation', { name: 'Primary navigation' }).getByRole('link').evaluateAll((links) => links.map((link) => {
    const url = new URL((link as HTMLAnchorElement).href)
    return [url.pathname + url.search, link.textContent?.trim() ?? '']
  }))
  expect(renderedDestinations).toEqual(navCatalog.map(([path, label]) => [path, label]))

  await page.keyboard.press('Control+k')
  await expect(page.getByRole('dialog', { name: 'Command center' })).toBeVisible()
  await page.getByRole('combobox', { name: 'Search pages and resources' }).fill('Workloads')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/workloads$/)
  await expect(page.getByRole('heading', { name: 'Workloads' })).toBeVisible()

  await page.keyboard.press('Shift+/')
  await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)

  await page.keyboard.press('Control+f')
  await expect(page.getByLabel('Search resources')).toBeFocused()
  await page.getByRole('heading', { name: 'Workloads' }).click()
  await page.evaluate(() => { (window as Window & { kubePeepShortcutDocument?: string }).kubePeepShortcutDocument = 'same-document' })
  await page.keyboard.press('Control+r')
  await expect.poll(() => page.evaluate(() => (window as Window & { kubePeepShortcutDocument?: string }).kubePeepShortcutDocument)).toBe('same-document')

  const navigation = page.getByRole('navigation', { name: 'Primary navigation' })
  for (const [path, , heading] of navCatalog) {
    await expandSidebarGroups(page)
    await navigation.locator(`a[href="${path}"]`).click()
    await expect(page).toHaveURL((url) => url.pathname + url.search === path)
    if (path === '/custom-resources?add=1') {
      await expect(page.getByRole('dialog', { name: 'Add custom resource' })).toBeVisible()
      await page.getByRole('button', { name: 'Close resource discovery' }).click()
    }
    await expect(navigation.locator(`a[href="${path}"]`)).toHaveAttribute('aria-current', 'page')
    await expect(page.getByRole('heading', { name: heading }).first()).toBeVisible()
    await page.reload()
    await expect(navigation.locator(`a[href="${path}"]`)).toHaveAttribute('aria-current', 'page')
    await expect(page.getByRole('heading', { name: heading }).first()).toBeVisible()
  }

  // Meta+b returns to the previous local history entry (the last catalog page
  // before Settings, which is now the Validating Webhooks destination).
  await page.keyboard.press('Meta+b')
  await expect(page).toHaveURL(/\/administration\/validating-webhook-configurations$/)
})

test('keeps the dashboard useful with partial data and an explicit bounded log scan', async ({ page }) => {
  const block = (value: unknown, overrides: Record<string, unknown> = {}) => ({
    value, complete: true, truncated: false,
    coverage: { requestedNamespaces: 1, completedNamespaces: 1, deniedNamespaces: [], failed: [] },
    errors: [], ...overrides,
  })
  const counters = {
    namespaces: { state: 'available', value: 1 }, podsTotal: { state: 'available', value: 3 },
    podsHealthy: { state: 'available', value: 2 }, podsProblematic: { state: 'available', value: 1 },
    workloadsDegraded: { state: 'available', value: 1 }, restarts: { state: 'available', value: 12 },
    warningEvents: { state: 'available', value: 2 }, possibleLogMatches: { state: 'notCollected', value: null },
  }
  const status = {
    version: 'test', commit: 'test', buildDate: 'test', port: 2748,
    components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map((name) => [name, {
      status: name === 'application' || name === 'cluster' ? 'healthy' : 'unknown', code: 'TEST', message: 'ready', checkedAt: null,
    }])),
    selection: {
      clusterProfileId: 1, context: 'development', cluster: 'kind-kubepeep', scopeId: 1, scopeName: 'Restricted',
      scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'allowed', namespaceCount: 1, generation: 'gen_e2e',
    },
  }

  await page.route('**/api/v1/**', async (route) => {
    const url = new URL(route.request().url())
    const path = `${url.pathname}${url.search}`
    let data: unknown
    if (path === '/api/v1/status') data = status
    else if (path === '/api/v1/cluster/profiles') data = []
    else if (path === '/api/v1/session') data = { csrfToken: 'csrf_e2e', origin: 'http://127.0.0.1:4173', generation: 'gen_e2e', expiresAt: '2026-08-10T13:00:00Z' }
    else if (path === '/api/v1/dashboard/summary') data = block(counters, { coverage: null })
    else if (path === '/api/v1/dashboard/problems') data = block([{
      resource: { kind: 'Pod', namespace: 'allowed', name: 'restart-pod' },
      namespace: 'allowed', pod: 'restart-pod', owner: { kind: 'Deployment', name: 'api' }, container: 'api', containerType: 'regular',
      status: 'Running', reason: 'CrashLoopBackOff', message: 'back-off restarting failed container', summary: 'Container is repeatedly crashing.', source: 'containerWaiting', severity: 'critical', ageSeconds: 180, actions: ['inspect', 'logs'],
    }])
    else if (path === '/api/v1/dashboard/restarts?limit=10') data = block([{
      namespace: 'allowed', pod: 'restart-pod', owner: { kind: 'Deployment', name: 'api' }, container: 'api', containerType: 'regular',
      restarts: 12, severity: 'critical', status: 'CrashLoopBackOff', lastReason: 'Error', ageSeconds: 180,
    }])
    else if (path === '/api/v1/dashboard/events') data = block([{
      timestamp: '2026-08-10T12:00:00Z', namespace: 'allowed', objectKind: 'Pod', objectName: 'restart-pod',
      reason: 'BackOff', message: 'Back-off restarting failed container', count: 2, source: 'kubelet', type: 'Warning',
    }])
    else if (path === '/api/v1/metrics') data = block({ collectedAt: '', windowSeconds: 0, pods: [], topCPU: [], topMemory: [] }, {
      complete: false, errors: [{ code: 'FEATURE_UNAVAILABLE', message: 'The optional feature is unavailable.' }],
    })
    else if (path === '/api/v1/dashboard/log-scan') data = block([{
      namespace: 'allowed', pod: 'restart-pod', container: 'api', workload: { kind: 'Deployment', name: 'api' },
      timestamp: '2026-08-10T12:00:00Z', excerpt: 'token=[REDACTED]', reasonCode: 'ERROR_KEYWORD', redacted: true, truncated: false,
    }])
    else data = []
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data, meta: { generation: 'gen_e2e', collectedAt: '2026-08-10T12:00:00Z' } }) })
  })

  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Cluster overview' })).toBeVisible()
  await expect(page.getByText('CrashLoopBackOff', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('Metrics API is not available. The rest of the dashboard is unaffected.')).toBeVisible()
  await expect(page.getByText('Scan has not been run')).toBeVisible()

  await page.getByRole('button', { name: 'Scan logs now' }).click()
  await expect(page.getByText('token=[REDACTED]')).toBeVisible()
  await expect(page.getByText('sensitive value redacted')).toBeVisible()
})

for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
  test(`keeps dashboard collection failures compact at ${viewport.width}px`, async ({ page }, testInfo) => {
    await page.setViewportSize(viewport)
    const errors = Array.from({ length: 22 }, (_, index) => ({ namespace: `namespace-with-a-long-name-${index}`, code: index === 0 ? 'FORBIDDEN' : 'UPSTREAM_TIMEOUT', message: index === 0 ? 'Access denied.' : 'Collection timed out.' }))
    const block = (value: unknown, extra = {}) => ({ value, complete: true, truncated: false, coverage: null, errors: [], ...extra })
    const counters = Object.fromEntries(['namespaces', 'podsTotal', 'podsHealthy', 'podsProblematic', 'workloadsDegraded', 'restarts', 'warningEvents', 'possibleLogMatches'].map((name) => [name, { state: 'unavailable', value: null }]))
    await page.route('**/api/v1/**', async (route) => {
      const path = new URL(route.request().url()).pathname
      let data: unknown = []
      if (path === '/api/v1/status') data = {
        version: 'test', commit: 'test', buildDate: 'test', port: 2748,
        components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map((name) => [name, { status: 'healthy', code: 'TEST', message: 'ready', checkedAt: null }])),
        selection: { clusterProfileId: 1, context: 'development', cluster: 'test', scopeId: 1, scopeName: 'All', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'allowed', namespaceCount: 22, generation: 'gen_e2e' },
      }
      else if (path === '/api/v1/dashboard/summary') data = block(counters, { complete: false, errors: [...errors, ...errors] })
      else if (path.startsWith('/api/v1/dashboard/')) data = block([])
      else if (path === '/api/v1/metrics') data = block({ collectedAt: '', windowSeconds: 0, pods: [], topCPU: [], topMemory: [] })
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data, meta: { generation: 'gen_e2e', collectedAt: '2026-08-10T12:00:00Z' } }) })
    })
    await page.goto('/')
    const section = page.getByRole('region', { name: 'Summary', exact: true })
    const disclosure = section.locator('summary')
    await expect(disclosure).toHaveText('Collection issues · 1 denied · 21 timed out')
    const list = section.getByRole('list', { name: 'Partial collection errors', includeHidden: true })
    await expect(list).toBeHidden()
    await expect(section.getByText('Pods', { exact: true })).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('dashboard-errors-collapsed.png') })
    await disclosure.focus()
    await page.keyboard.press('Enter')
    await expect(list).toBeVisible()
    await expect(list.locator('li')).toHaveCount(22)
    expect(await list.evaluate((element) => element.clientHeight)).toBeLessThanOrEqual(192)
    expect(await list.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(true)
    expect(await section.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true)
    await page.screenshot({ path: testInfo.outputPath('dashboard-errors-expanded.png') })
  })
}

test('searches Pods, sorts columns and builds the Logs catalog from exact capabilities', async ({ page }) => {
  const generation = 'gen_filters_e2e'
  const empty = { version: 1, items: [] as Array<{ id: string; name: string; query: Record<string, unknown> }> }
  let preferences = {
    version: 1,
    ui: { language: 'en' },
    logs: { wrap: false, timestamps: true, tailLines: 200 },
    dashboard: { logScanWindow: '15m', sectionOrder: ['summary'], hiddenSections: [] as string[] },
    filters: {
      workloads: empty,
      pods: { version: 1, items: [{ id: 'saved-worker', name: 'Worker failures', query: { namespace: ['payments'], status: ['Failed'], node: 'worker-9', sort: 'age', order: 'desc' } }] },
      events: empty,
      logs: empty,
    },
  }
  const podRequests: string[] = []
  const status = {
    version: 'test', commit: 'test', buildDate: 'test', port: 2748,
    components: Object.fromEntries(['application', 'sqlite', 'kubeconfig', 'context', 'cluster', 'metrics'].map((name) => [name, { status: 'healthy', code: 'TEST', message: 'ready', checkedAt: null }])),
    selection: { clusterProfileId: 1, context: 'development', cluster: 'kind-kubepeep', scopeId: 1, scopeName: 'Restricted', scopeMode: 'list', scopeSource: 'saved', defaultNamespace: 'payments', namespaceCount: 1, generation },
  }
  const pod = { namespace: 'payments', name: 'api-abc', status: 'Running', ready: { current: 1, desired: 1 }, restarts: 2, node: 'worker-1', ip: '10.0.0.8', owner: { kind: 'Deployment', name: 'api' }, ageSeconds: 60, problematic: false }

  await page.route('**/api/v1/**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const path = `${url.pathname}${url.search}`
    let data: unknown = []
    let meta: Record<string, unknown> = { generation }
    if (url.pathname === '/api/v1/status') data = status
    else if (url.pathname === '/api/v1/cluster/profiles') data = []
    else if (url.pathname === '/api/v1/session') data = { csrfToken: 'csrf_filters', origin: 'http://127.0.0.1:4173', generation, expiresAt: '2026-08-17T18:00:00Z' }
    else if (url.pathname === '/api/v1/preferences' && request.method() === 'PUT') {
      preferences = request.postDataJSON() as typeof preferences
      data = preferences
    } else if (url.pathname === '/api/v1/preferences') data = preferences
    else if (url.pathname === '/api/v1/pods' && url.searchParams.has('limit')) {
      podRequests.push(path)
      data = [pod]
      meta = { generation, page: { limit: 100, next: '', complete: true, truncated: false, filterScope: 'collection' }, coverage: null }
    } else if (url.pathname === '/api/v1/permissions') data = {
      generation, complete: true, truncated: false, errors: [], decisions: [{ capabilityId: 'pods.logs.get', namespace: 'payments', resourceName: 'api-abc', decision: 'allowed', apiGroup: '', resource: 'pods', subresource: 'log', verb: 'get', reasonCode: 'SAR_ALLOWED', expiresAt: null }],
    }
    else if (url.pathname === '/api/v1/pods/payments/api-abc') data = {
      metadata: { namespace: 'payments', name: 'api-abc', uid: 'uid-api', resourceVersion: '17', creationTimestamp: '2026-08-17T10:00:00Z', labels: {} },
      summary: pod, conditions: [], containers: [{ spec: { name: 'api', image: 'example/api:1', ports: [] }, type: 'regular', ready: true, restartCount: 2, state: 'running', reason: null }], initContainers: [], ephemeralContainers: [], relatedEvents: [],
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data, meta }) })
  })

  await page.goto('/pods')
  await expect(page.getByRole('heading', { name: 'Pods' })).toBeVisible()
  await expect.poll(() => podRequests.length).toBeGreaterThan(0)
  await expect(page.getByRole('button', { name: /Apply filters|Refresh/ })).toHaveCount(0)
  await page.getByLabel('Search resources').fill('backend')
  await expect.poll(() => podRequests.some((value) => new URL(value, 'http://127.0.0.1').searchParams.get('search') === 'backend')).toBe(true)
  await page.getByRole('button', { name: 'Restarts', exact: true }).click()
  await expect(page.getByRole('columnheader', { name: 'Restarts', exact: true })).toHaveAttribute('aria-sort', 'ascending')
  await page.getByRole('button', { name: 'Restarts', exact: true }).click()
  await expect(page.getByRole('columnheader', { name: 'Restarts', exact: true })).toHaveAttribute('aria-sort', 'descending')
  await page.getByLabel('Search resources').fill('')
  await expect(page.getByLabel('Search resources')).toHaveValue('')
  await expect(page.getByRole('button', { name: 'Open Pod api-abc in payments' })).toBeVisible()

  await expandSidebarGroups(page)
  await page.getByRole('link', { name: 'Logs', exact: true }).click()
  await expect(page.getByText('1 log-authorized Pod available in the complete bounded catalog.')).toBeVisible()
  await page.getByRole('combobox', { name: 'Namespace', exact: true }).selectOption('payments')
  await page.getByRole('combobox', { name: 'Pod', exact: true }).selectOption('api-abc')
  await page.getByRole('combobox', { name: 'Container', exact: true }).selectOption('api')
  await expect(page.getByRole('button', { name: 'Read logs' })).toBeEnabled()
})
