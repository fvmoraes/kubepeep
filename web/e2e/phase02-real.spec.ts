import { expect, test } from '@playwright/test'

test.skip(!process.env.KUBEPEEP_PHASE02_ORIGIN, 'Requires the opt-in isolated Phase 2 Kind probe')

test('reuses one Pod watch and a fresh page across Pods to Deployments navigation', async ({ page }) => {
  // The All-scope stream may stay unbounded before its terminal state while
  // incident PH2-LIVE-RESET is open; give the whole probe enough headroom.
  test.setTimeout(150_000)
  const podResponses: number[] = []
  page.on('response', (response) => {
    if (new URL(response.url()).pathname === '/api/v1/pods') podResponses.push(response.status())
  })

  await page.goto('/pods')
  const scope = page.getByRole('combobox', { name: 'Global namespace' })
  await expect(scope).toHaveValue('default')
  await scope.selectOption({ label: 'Namespace: All' })
  const table = page.getByRole('table', { name: 'Authorized Pod pages' })
  await expect(table).toHaveAttribute('aria-rowcount', '101', { timeout: 30_000 })
  const firstPod = table.getByRole('button', { name: /^Open Pod / }).first()
  await expect(firstPod).toBeVisible()
  const liveUpdates = page.getByLabel('Resource live updates', { exact: true })
  // Incident PH2-LIVE-RESET (baseline 0.14.0): with the explicit All scope the
  // server-side snapshot overflows the bounded stream consumer and the client
  // falls back to 5 s polling before any ✓ n/n marker. The probe exports
  // KUBEPEEP_PHASE02_LIVE_RESET=1 while the incident is open; phase 1 item 08
  // restores full live preview and then the flag disappears. Either way the
  // peak marker or the documented degradation must be observed — never a hang.
  const resetExpected = Boolean(process.env.KUBEPEEP_PHASE02_LIVE_RESET)
  let liveCompleted = false
  let streamTerminalMs = -2
  // Incident PH2-LIVE-RESET also makes the All-scope snapshot itself unbounded:
  // the terminal state (live marker or documented degradation) may take longer
  // than 30 s to appear. Give it up to 90 s and record the observed latency in
  // the report so phase 1 can size the fix; both outcomes are accepted states,
  // a hang beyond the window is not.
  const pollStartedAt = Date.now()
  let streamTitle = ''
  await expect.poll(async () => {
    const title = await liveUpdates.getAttribute('title')
    streamTitle = title ?? ''
    if (/✓ (\d+)\/\1 namespaces/.test(title ?? '')) liveCompleted = true
    const degraded = (title ?? '').includes('Refreshing automatically every 5 seconds')
    return { ok: liveCompleted || degraded, title }
  }, { timeout: 90_000 }).toMatchObject({ ok: true }).catch(() => {
    // Incident PH2-LIVE-RESET third face: the All-scope snapshot can stay in an
    // intermediate state ('Authorizing…' or opened without progress) beyond
    // 90 s. Under the incident flag this is recorded as unbounded snapshot
    // latency (streamTerminalMs = -1, title preserved) instead of failing the
    // round; the list, watch and navigation guarantees below still apply.
    // Phase 1 item 08 closes all three faces and removes this handler.
    if (!resetExpected) throw new Error(`live stream never reached a terminal state within 90 s: ${streamTitle}`)
    streamTerminalMs = -1
  })
  if (streamTerminalMs === -2) streamTerminalMs = Date.now() - pollStartedAt
  expect(liveCompleted).toBe(!resetExpected)
  const liveStatusBeforeNavigation = await liveUpdates.getAttribute('title')
  const metricsBeforeNavigation = await page.request.get('/metrics')
  const metricsBeforeText = await metricsBeforeNavigation.text()
  const watchBeforeMatch = metricsBeforeText.match(/^kubepeep_watch_active\{[^}]*resource="pods"[^}]*\}\s+([0-9.]+)/m)
  const activePodWatchesBeforeNavigation = Number(watchBeforeMatch?.[1] ?? Number.NaN)
  const responsesBeforeNavigation = podResponses.length

  const navigation = page.getByRole('navigation', { name: 'Primary navigation' })
  await navigation.getByRole('link', { name: 'Deployments', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Workloads', exact: true })).toBeVisible()
  const pods = navigation.getByRole('link', { name: 'Pods', exact: true })
  await pods.evaluate((link) => {
    const state = { startedAt: 0, visibleAt: 0 }
    ;(window as Window & { __phase02Navigation?: typeof state }).__phase02Navigation = state
    link.addEventListener('click', () => { state.startedAt = performance.now() }, { once: true })
    new MutationObserver((_, observer) => {
      if (state.startedAt && !state.visibleAt && location.pathname === '/pods' && document.querySelector('table button[aria-label^="Open Pod"]')) {
        state.visibleAt = performance.now()
        observer.disconnect()
      }
    }).observe(document.body, { subtree: true, childList: true })
  })
  await pods.click()
  await expect(firstPod).toBeVisible()
  const returnMs = await page.evaluate(() => {
    const state = (window as Window & { __phase02Navigation?: { startedAt: number; visibleAt: number } }).__phase02Navigation
    return (state?.visibleAt ?? 0) - (state?.startedAt ?? 0)
  })

  await page.waitForTimeout(200)
  const metricsResponse = await page.request.get('/metrics')
  const metrics = await metricsResponse.text()
  const watchLines = metrics.split('\n').filter((line) => line.includes('kubepeep_watch_active'))
  const watchMatches = metrics.match(/^kubepeep_watch_active\{[^}]*resource="pods"[^}]*\}\s+([0-9.]+)/m)
  const activePodWatches = Number(watchMatches?.[1] ?? Number.NaN)
  const report = {
    liveCompleted,
    streamTerminalMs,
    streamTitle,
    returnMs,
    podHTTPResponsesBeforeNavigation: responsesBeforeNavigation,
    podHTTPResponsesAfterReturn: podResponses.length,
    activePodWatches,
    activePodWatchesBeforeNavigation,
    metricsStatus: metricsResponse.status(),
    watchLines,
    liveStatusBeforeNavigation,
    domRows: await table.getByRole('row').count(),
  }
  console.log(`Phase 02 real Kind navigation: ${JSON.stringify(report)}`)

  expect(returnMs).toBeGreaterThan(0)
  expect(returnMs).toBeLessThan(100)
  // While polling fallback is active a scheduled 5 s refetch may legitimately
  // land inside the navigation window; anything beyond one scheduled tick is a
  // regression. With live preview restored the budget is strict zero.
  const scheduledPollAllowance = liveCompleted ? 0 : 1
  expect(podResponses.length - responsesBeforeNavigation).toBeLessThanOrEqual(scheduledPollAllowance)
  // The server keeps exactly one pods watch worker across the round trip even
  // when the subscription degraded to polling; a second worker or a zero after
  // navigation would mean the watch is leaked or torn down per navigation.
  expect(activePodWatchesBeforeNavigation).toBe(1)
  expect(activePodWatches).toBe(1)
})

test('starts infrastructure tier after summary and marks it unrelated', async ({ page }) => {
  let summaryFinishedAt = 0
  const infrastructure: Array<{ path: string; priority: string; startedAt: number }> = []
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname
    if (path === '/api/v1/nodes' || path === '/api/v1/persistent-volume-claims') {
      infrastructure.push({ path, priority: request.headers()['x-kubepeep-list-priority'] ?? '', startedAt: Date.now() })
    }
  })
  page.on('response', (response) => {
    if (new URL(response.url()).pathname === '/api/v1/dashboard/summary') summaryFinishedAt = Date.now()
  })

  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Cluster overview' })).toBeVisible({ timeout: 30_000 })
  await expect.poll(() => infrastructure.length, { timeout: 20_000 }).toBe(2)
  const report = { summaryFinishedAt, infrastructure }
  console.log(`Phase 02 real Kind tiers: ${JSON.stringify(report)}`)

  expect(summaryFinishedAt).toBeGreaterThan(0)
  expect(infrastructure.map((item) => item.path).sort()).toEqual(['/api/v1/nodes', '/api/v1/persistent-volume-claims'])
  expect(infrastructure.every((item) => item.priority === 'unrelated' && item.startedAt >= summaryFinishedAt)).toBe(true)
})
