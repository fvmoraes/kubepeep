import { expect, test } from '@playwright/test'

test.skip(!process.env.KUBEPEEP_PHASE02_ORIGIN, 'Requires the opt-in isolated Phase 2 Kind probe')

test('reuses one Pod watch and a fresh page across Pods to Deployments navigation', async ({ page }) => {
  test.setTimeout(150_000)
  const podResponses: number[] = []
  let podsRequestsInFlight = 0
  page.on('request', (request) => {
    if (new URL(request.url()).pathname === '/api/v1/pods') podsRequestsInFlight += 1
  })
  page.on('requestfailed', (request) => {
    if (new URL(request.url()).pathname === '/api/v1/pods') podsRequestsInFlight -= 1
  })
  page.on('response', (response) => {
    if (new URL(response.url()).pathname === '/api/v1/pods') {
      podResponses.push(response.status())
      podsRequestsInFlight -= 1
    }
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
  // Incident PH2-LIVE-RESET is closed (item 08): the session paces snapshot
  // delivery against the bounded consumer, so the explicit All scope keeps
  // the live preview with its stable ✓ n/n transcript instead of falling
  // back to 5 s polling (baseline resets at 20–32 ms, snapshot unbounded
  // beyond 90 s). A missing or degraded marker fails the round.
  let liveCompleted = false
  let streamTerminalMs = -2
  const pollStartedAt = Date.now()
  let streamTitle = ''
  await expect.poll(async () => {
    const title = await liveUpdates.getAttribute('title')
    streamTitle = title ?? ''
    if (/✓ (\d+)\/\1 namespaces/.test(title ?? '')) liveCompleted = true
    const degraded = (title ?? '').includes('Refreshing automatically every 5 seconds')
    return { ok: liveCompleted || degraded, title }
  }, { timeout: 90_000 }).toMatchObject({ ok: true }).catch(() => {
    throw new Error(`live stream never reached a terminal state within 90 s: ${streamTitle}`)
  })
  if (streamTerminalMs === -2) streamTerminalMs = Date.now() - pollStartedAt
  expect(liveCompleted).toBe(true)
  // The snapshot-final HTTP confirmation (scheduleInvalidate(250) in
  // ResourceLiveUpdates) is designed live-update behavior, and so are the
  // delta-coalesced screen refreshes. Wait until the confirmation response
  // arrived and no Pod request is in flight (plus a quiet gap), so the
  // strict-zero assertion below counts only genuinely extra Pod LISTs.
  await expect.poll(() => podResponses.length, { timeout: 15_000, intervals: [100] }).toBeGreaterThanOrEqual(2)
  await expect.poll(() => podsRequestsInFlight, { timeout: 15_000, intervals: [50] }).toBe(0)
  await page.waitForTimeout(400)
  await expect.poll(() => podsRequestsInFlight, { timeout: 15_000, intervals: [50] }).toBe(0)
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
  // The hot return opens a fresh stream session (the frontend never resumes
  // with Last-Event-ID), which replays the transactional snapshot and then
  // confirms it with exactly one fresh Pod page — the tested "fresh page"
  // behavior. Anything beyond that single confirmation in the window is a
  // regression: it would mean polling ticks (5 s fallback) or duplicate
  // lists. Delta-coalesced refreshes settled before the window baseline.
  expect(podResponses.length - responsesBeforeNavigation).toBe(1)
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
