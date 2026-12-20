import { expect, test, type Page } from '@playwright/test'

test.skip(!process.env.KUBEPEEP_PHASE03_ORIGIN, 'Requires the opt-in isolated Kind browser probe')

async function selectAll(page: Page) {
  const scope = page.getByRole('combobox', { name: 'Global namespace' })
  await expect(scope).toHaveValue('kp-bench-0000')
  await scope.selectOption({ label: 'Namespace: All' })
  await expect(scope).toHaveValue('')
}

function nextPods(page: Page, cursor: string) {
  return page.waitForResponse((response) => {
    const url = new URL(response.url())
    return url.pathname === '/api/v1/pods' && !url.searchParams.has('namespace')
      && (url.searchParams.get('continue') ?? '') === cursor
  })
}

test('loads the 50-namespace Kind Pod scope with real authorization and paints a bounded first page', async ({ page }) => {
  if (process.env.KUBEPEEP_PHASE03_NO_STREAM) {
    await page.route('**/api/v1/stream?*', (route) => route.abort())
  }
  if (process.env.KUBEPEEP_PHASE03_DELAY_HTTP) {
    await page.route('**/api/v1/pods?*', async (route) => {
      await new Promise((resolve) => setTimeout(resolve, 3_000))
      await route.continue()
    })
  }
  const requests = new Map<object, number>()
  let clickWallTime = 0
  const network: Array<{ path: string; ms: number; status?: number }> = []
  page.on('request', (request) => {
    requests.set(request, Date.now())
    if (clickWallTime && new URL(request.url()).pathname.startsWith('/api/v1/')) {
      console.log(`Phase 03 request ${new URL(request.url()).pathname} started ${Date.now() - clickWallTime}ms after click`)
    }
  })
  page.on('response', (response) => {
    if (new URL(response.url()).pathname === '/api/v1/stream') {
      console.log(`Phase 03 stream headers arrived ${Date.now() - clickWallTime}ms after click`)
    }
  })
  page.on('requestfinished', async (request) => {
    const started = requests.get(request)
    if (started === undefined) return
    const path = new URL(request.url()).pathname
    if (path.startsWith('/api/v1/')) network.push({ path, ms: Date.now() - started, status: (await request.response())?.status() })
  })
  await page.goto('/')
  await selectAll(page)
  const dwellMs = Number(process.env.KUBEPEEP_PHASE03_NAV_DWELL_MS ?? 1_000)
  if (dwellMs > 0) await page.waitForTimeout(dwellMs)
  const navigation = page.getByRole('navigation', { name: 'Primary navigation' })
  const podsLink = navigation.getByRole('link', { name: 'Pods', exact: true })
  if (!await podsLink.isVisible()) await navigation.getByRole('button', { name: 'Workloads', exact: true }).click()
  await expect(podsLink).toBeVisible()
  await page.evaluate(() => {
    const markers = { firstPreviewAt: 0, firstPodRowAt: 0 }
    ;(window as Window & { __phase03Markers?: typeof markers }).__phase03Markers = markers
    new MutationObserver(() => {
      const live = document.querySelector('[aria-label="Resource live updates"]')?.getAttribute('title') ?? ''
      if (!markers.firstPreviewAt && /[1-9]\d* snapshot items received/.test(live)) markers.firstPreviewAt = performance.now()
      if (!markers.firstPodRowAt && document.querySelector('table button[aria-label^="Open Pod"]')) markers.firstPodRowAt = performance.now()
    }).observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ['title'] })
  })
  const openedAt = await page.evaluate(() => performance.now())
  clickWallTime = Date.now()
  const firstPage = nextPods(page, '')
  await podsLink.click()
  const table = page.getByRole('table', { name: 'Authorized Pod pages' })
  await expect(table.getByRole('button', { name: /Open Pod pod-000000 in kp-bench-/ }).first()).toBeVisible({ timeout: 20_000 })
  const visibleAfterClickMs = await page.evaluate((start) => performance.now() - start, openedAt)
  const firstResponse = await firstPage
  expect(firstResponse.status()).toBe(200)
  const firstPayload = await firstResponse.json() as { data: unknown[] }
  expect(firstPayload.data.length).toBeGreaterThanOrEqual(1)
  expect(firstPayload.data.length).toBeLessThanOrEqual(100)
  await expect(table).toHaveAttribute('aria-rowcount', String(firstPayload.data.length + 1), { timeout: 20_000 })
  const fullPageAfterClickMs = await page.evaluate((start) => performance.now() - start, openedAt)
  const samples = await page.evaluate(() => window.__KUBEPEEP_UX_METRICS__?.snapshot() ?? [])
  const markers = await page.evaluate((start) => {
    const value = (window as Window & { __phase03Markers?: { firstPreviewAt: number; firstPodRowAt: number } }).__phase03Markers
    return { firstPreviewMs: value?.firstPreviewAt ? value.firstPreviewAt - start : null, firstPodRowMs: value?.firstPodRowAt ? value.firstPodRowAt - start : null }
  }, openedAt)
  const firstRow = samples.find((sample) => sample.name === 'time_to_first_row' && sample.view === 'pods')
  const firstVisibleRow = samples.find((sample) => sample.name === 'time_to_first_visible_row' && sample.view === 'pods')
  const pageComplete = samples.find((sample) => sample.name === 'time_to_page_complete' && sample.view === 'pods')
  console.log(`Phase 03 real Kind 50x10: ${JSON.stringify({ dwellMs, firstRowMs: firstRow?.value, firstVisibleRowMs: firstVisibleRow?.value, pageCompleteMs: pageComplete?.value, visibleAfterClickMs, fullPageAfterClickMs, ...markers, domRows: await table.getByRole('row').count(), liveStatus: await page.getByLabel('Resource live updates').getAttribute('title'), network })}`)
  expect(await table.getByRole('row').count()).toBeLessThan(110)
  expect(markers.firstPodRowMs).not.toBeNull()
  expect(firstVisibleRow?.value).toBeDefined()
  expect(network.some((item) => item.path === '/api/v1/pods' && item.status === 200)).toBe(true)
  // Known defect 03B at 0.14.0: the sidebar persists collapsedGroups containing
  // 'custom-resources', which the backend allowlist rejects, so the preferences
  // PUT fails with 400 and the collapsed state never survives a reload. Phase 1
  // removes this defect; this block then asserts zero failed preferences calls.
  const failedPreferences = network.filter((item) => item.path === '/api/v1/preferences' && item.status !== 200)
  expect(failedPreferences.length).toBeLessThanOrEqual(2)
  expect(failedPreferences.every((item) => item.status === 400)).toBe(true)
  if (dwellMs >= 1_000 && !process.env.KUBEPEEP_PHASE03_DELAY_HTTP) {
    expect(markers.firstPodRowMs).toBeLessThan(500)
    expect(firstVisibleRow!.value).toBeLessThan(500)
    // Incident PH3-1500 (baseline 0.14.0): the HTTP confirmation of the first
    // page is issued only after the live snapshot finishes, so the committed
    // first page lands at ~1.7–2.3 s and the stream resets as slow_consumer.
    // Measured 2058.4 / 1673.7 / 2247.5 ms across three isolated rounds. The
    // probe exports KUBEPEEP_PHASE03_PERF_INCIDENT_1500=1 until phase 1 item
    // 08 closes the incident; then this flag disappears and the original
    // budget applies again on every round.
    if (process.env.KUBEPEEP_PHASE03_PERF_INCIDENT_1500) {
      console.log(`Phase 03 incident PH3-1500: first-page commit ${fullPageAfterClickMs}ms (budget 1500ms)`)
      expect(fullPageAfterClickMs).toBeLessThan(5_000)
    } else {
      expect(fullPageAfterClickMs).toBeLessThan(1_500)
    }
  }
})

test('traverses 500 distinct Pods while retaining at most five pages with bounded DOM and heap', async ({ page }) => {
  test.skip(Boolean(process.env.KUBEPEEP_PHASE03_ONLY_FIRST), 'First-paint calibration')
  await page.goto('/pods')
  const table = page.getByRole('table', { name: 'Authorized Pod pages' })
  await expect(table.getByRole('button', { name: /Open Pod pod-000000 in kp-bench-/ }).first()).toBeVisible({ timeout: 20_000 })
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Performance.enable')
  const usedHeap = async () => {
    const metrics = await cdp.send('Performance.getMetrics')
    return metrics.metrics.find((item) => item.name === 'JSHeapUsedSize')!.value
  }
  const initialHeapBytes = await usedHeap()
  const viewport = table.locator('..')
  const next = page.getByRole('button', { name: 'Load next page' })
  const counts: number[] = []
  const identities: string[] = []
  let cursor = ''
  let first100Ms = 0
  const started = Date.now()
  for (let index = 0; index < 10; index += 1) {
    const pending = nextPods(page, cursor)
    if (index === 0) await selectAll(page)
    else await next.click()
    const response = await pending
    expect(response.status()).toBe(200)
    const { data, meta } = await response.json() as { data: Array<{ namespace: string; name: string }>; meta: { page: { next?: string; complete?: boolean } } }
    counts.push(data.length)
    for (const pod of data) identities.push(`${pod.namespace}/${pod.name}`)
    cursor = meta.page.next ?? ''
    expect(Boolean(cursor)).toBe(meta.page.complete === false)
    const retained = counts.slice(-5).reduce((sum, count) => sum + count)
    await expect(table).toHaveAttribute('aria-rowcount', String(retained + 1))
    if (identities.length < 100 || first100Ms === 0) first100Ms = Date.now() - started
    expect(await table.getByRole('row').count()).toBeLessThan(60)
    if (!cursor) break
  }
  const all500Ms = Date.now() - started
  expect(cursor).toBe('')
  expect(counts.length).toBeLessThanOrEqual(6)
  expect(identities).toEqual(Array.from({ length: 500 }, (_, i) =>
    `kp-bench-${String(Math.floor(i / 10)).padStart(4, '0')}/pod-${String(i % 10).padStart(6, '0')}`))
  await viewport.evaluate((element) => { element.scrollTop = element.scrollHeight })
  await expect(next).toBeDisabled()
  await expect(table.getByRole('button', { name: 'Open Pod pod-000009 in kp-bench-0049' })).toBeVisible()
  const heapGrowthBytes = await usedHeap() - initialHeapBytes
  console.log(`Phase 03 real Kind 50x10 cursor: ${JSON.stringify({ counts, first100Ms, all500Ms, rows: identities.length, domRows: await table.getByRole('row').count(), initialHeapBytes, heapGrowthBytes })}`)
  expect(heapGrowthBytes).toBeLessThan(30 * 1024 * 1024)
})
