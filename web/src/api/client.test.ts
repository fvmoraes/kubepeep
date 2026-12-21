import { afterEach, describe, expect, it, vi } from 'vitest'

import { APIError, getContexts, getDashboardRestarts, getDashboardSummary, getPermissions, getPods, getStatus, runEnvironmentInvestigation, runLocalInvestigation, scanDashboardLogs, selectContext } from './client'

function json(data: unknown): Response {
  return new Response(JSON.stringify({ data }), { status: 200, headers: { 'Content-Type': 'application/json; charset=utf-8' } })
}

afterEach(() => vi.unstubAllGlobals())

describe('local API client security boundary', () => {
	it('renews an expired list cursor once without changing filters or generation', async () => {
		const fetch = vi.fn()
			.mockResolvedValueOnce(new Response(JSON.stringify({ code: 'CURSOR_EXPIRED', message: 'Expired' }), { status: 410, headers: { 'Content-Type': 'application/json' } }))
			.mockResolvedValueOnce(new Response(JSON.stringify({ data: [], meta: { generation: 'gen', page: { limit: 25, next: '', complete: true, truncated: false, filterScope: 'page' } } }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
		vi.stubGlobal('fetch', fetch)

		const result = await getPods({ limit: 25, search: 'api', continueToken: 'old', prefetch: true }, undefined, 'gen')

		expect(result.snapshotRenewed).toBe(true)
		expect(fetch.mock.calls.map((call) => call[0])).toEqual(['/api/v1/pods?limit=25&continue=old&search=api', '/api/v1/pods?limit=25&search=api'])
		expect(fetch.mock.calls[0][1].headers).toMatchObject({ 'X-KubePeep-List-Priority': 'likely-next' })
		expect(fetch.mock.calls[1][1].headers).not.toHaveProperty('X-KubePeep-List-Priority')
	})

	it('keeps an explicit next-page request visible', async () => {
		const fetch = vi.fn().mockResolvedValue(json([]))
		vi.stubGlobal('fetch', fetch)
		await getPods({ limit: 100, continueToken: 'next' })
		expect(fetch.mock.calls[0][1].headers).not.toHaveProperty('X-KubePeep-List-Priority')
	})

	it('marks unrelated background collection work for the global scheduler', async () => {
		const fetch = vi.fn().mockResolvedValue(json([]))
		vi.stubGlobal('fetch', fetch)

		await getPods({ limit: 100, priority: 'unrelated', skipUXTiming: true })

		expect(fetch.mock.calls[0][1].headers).toMatchObject({ 'X-KubePeep-List-Priority': 'unrelated' })
	})

	it('does not renew a forbidden cursor', async () => {
		const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({ code: 'FORBIDDEN', message: 'Denied' }), { status: 403, headers: { 'Content-Type': 'application/json' } }))
		vi.stubGlobal('fetch', fetch)

		await expect(getPods({ continueToken: 'old' })).rejects.toMatchObject({ status: 403, code: 'FORBIDDEN' })
		expect(fetch).toHaveBeenCalledTimes(1)
	})
	it('encodes normalized resource selectors without dropping cancellation', async () => {
		const controller = new AbortController()
		const fetch = vi.fn().mockResolvedValue(json([]))
		vi.stubGlobal('fetch', fetch)

		await getPods({ limit: 25, labelSelector: 'app=api', fieldSelector: 'spec.nodeName=worker-1' }, controller.signal)

		expect(fetch).toHaveBeenCalledWith('/api/v1/pods?limit=25&labelSelector=app%3Dapi&fieldSelector=spec.nodeName%3Dworker-1', expect.objectContaining({ signal: controller.signal }))
	})

  it('uses no-store, same-origin credentials, and forwards cancellation', async () => {
    const controller = new AbortController()
    const fetch = vi.fn().mockResolvedValue(json([]))
    vi.stubGlobal('fetch', fetch)

    await getContexts(42, controller.signal)

    expect(fetch).toHaveBeenCalledWith('/api/v1/contexts?clusterProfileId=42', expect.objectContaining({
      cache: 'no-store',
      credentials: 'same-origin',
      signal: controller.signal,
    }))
  })

  it('builds bounded repeated permission query parameters without arbitrary SAR fields', async () => {
    const fetch = vi.fn().mockResolvedValue(json({ generation: 'gen_1', decisions: [], complete: true, truncated: false, errors: [] }))
    vi.stubGlobal('fetch', fetch)

    await getPermissions({ namespaces: ['payments', 'billing'], capabilityIds: ['pods.list'], resourceNames: ['api'], refresh: true })

    expect(fetch.mock.calls[0][0]).toBe('/api/v1/permissions?namespace=payments&namespace=billing&capability=pods.list&resourceName=api&refresh=true')
  })

  it('sends the ephemeral CSRF token only as a mutation header', async () => {
    const fetch = vi.fn().mockResolvedValue(json({ generation: 'gen_2' }))
    vi.stubGlobal('fetch', fetch)

    await selectContext({ clusterProfileId: 1, context: 'development', setDefault: true, expectedGeneration: 'gen_1' }, 'ephemeral-token')

    expect(fetch).toHaveBeenCalledWith('/api/v1/contexts/select', expect.objectContaining({
      method: 'POST',
      cache: 'no-store',
      credentials: 'same-origin',
      headers: expect.objectContaining({ 'X-KubePeep-CSRF': 'ephemeral-token' }),
    }))
    expect(String(fetch.mock.calls[0][0])).not.toContain('ephemeral-token')
  })

	it('keeps dashboard metadata while normalizing a bounded block', async () => {
    const controller = new AbortController()
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({
      data: { value: { namespaces: { state: 'available', value: 0 } }, complete: true, truncated: false, coverage: null, errors: [] },
      meta: { generation: 'gen_42', collectedAt: '2026-08-10T12:00:00Z' },
    }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    vi.stubGlobal('fetch', fetch)

    const response = await getDashboardSummary(controller.signal)

    expect(response.meta?.generation).toBe('gen_42')
    expect(response.block.complete).toBe(true)
    expect(fetch).toHaveBeenCalledWith('/api/v1/dashboard/summary', expect.objectContaining({ signal: controller.signal }))
	})

	it('rejects a dashboard response from another selection generation', async () => {
		const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({
			data: { value: [], complete: true, truncated: false, coverage: null, errors: [] },
			meta: { generation: 'gen_old', collectedAt: '2026-08-10T12:00:00Z' },
		}), { status: 200, headers: { 'Content-Type': 'application/json' } }))
		vi.stubGlobal('fetch', fetch)

		await expect(getDashboardSummary(undefined, 'gen_current')).rejects.toMatchObject({
			status: 409,
			code: 'GENERATION_CHANGED',
		})
	})

  it('uses the documented restart limit and sends log scan settings only in the CSRF-protected body', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(json({ value: [], complete: true, truncated: false, coverage: null, errors: [] })))
    vi.stubGlobal('fetch', fetch)

    await getDashboardRestarts(10)
    await scanDashboardLogs({ window: '30m', tailLines: 200, maxPods: 20, maxConcurrentContainers: 4 }, 'scan-token')

    expect(fetch.mock.calls[0][0]).toBe('/api/v1/dashboard/restarts?limit=10')
    expect(fetch.mock.calls[1][0]).toBe('/api/v1/dashboard/log-scan')
    expect(fetch.mock.calls[1][1]).toEqual(expect.objectContaining({
      method: 'POST',
      headers: expect.objectContaining({ 'X-KubePeep-CSRF': 'scan-token' }),
      body: JSON.stringify({ window: '30m', tailLines: 200, maxPods: 20, maxConcurrentContainers: 4 }),
    }))
    expect(String(fetch.mock.calls[1][0])).not.toContain('scan-token')
  })
})

it('honors an HTTP date in Retry-After', async () => {
  const now = Date.UTC(2026, 11, 20, 12)
  const clock = vi.spyOn(Date, 'now').mockReturnValue(now)
  try {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"code":"RATE_LIMITED"}', {
      status: 429, headers: { 'Content-Type': 'application/json', 'Retry-After': new Date(now + 30_000).toUTCString() },
    })))
    await expect(getStatus()).rejects.toMatchObject({ retryAfterMs: 30_000 })
  } finally {
    clock.mockRestore()
    vi.unstubAllGlobals()
  }
})

it('carries Retry-After from a 429 answer into the API error budget', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ code: 'RATE_LIMITED', message: 'The cluster is throttling requests.' }), { status: 429, headers: { 'Content-Type': 'application/json', 'Retry-After': '30' } })))
  let thrown: unknown = null
  try {
    await getStatus()
  } catch (error) {
    thrown = error
  }
  expect(thrown).toBeInstanceOf(APIError)
  expect((thrown as InstanceType<typeof APIError>).status).toBe(429)
  expect((thrown as InstanceType<typeof APIError>).retryAfterMs).toBe(30_000)
  vi.unstubAllGlobals()
})

describe('runLocalInvestigation', () => {
	it('posts a validated target with the session CSRF nonce and returns groups plus a run', async () => {
		const payload = { investigation: { target: { kind: 'Deployment', namespace: 'portal', name: 'api', uid: 'uid-api' }, ownerChain: [], pods: [], services: [], endpointSlices: [], configMaps: [], pvcs: [], events: [], coverage: [] }, run: { id: 'run_x', mode: 'Resource', target: { kind: 'Deployment', namespace: 'portal', name: 'api' }, generation: 'gen', context: 'dev', clusterProfileId: 1, rulesVersion: 'v1', state: 'complete', revision: 4, createdAt: '2026-12-20T00:00:00Z', deadline: '2026-12-20T00:00:10Z', partial: false, findings: [{ rule: 'W2', subject: { kind: 'Deployment', namespace: 'portal', name: 'api', uid: 'uid-api' }, code: 'ReplicasUnavailable', certainty: 'Confirmed', impact: 'Critical' }] } }
		const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(payload), { status: 200, headers: { 'Content-Type': 'application/json' } }))
		vi.stubGlobal('fetch', fetch)

		const result = await runLocalInvestigation({ kind: 'Deployment', namespace: 'portal', name: 'api' }, 'nonce')

		expect(fetch.mock.calls[0][0]).toBe('/api/v1/investigations')
		expect(fetch.mock.calls[0][1].method).toBe('POST')
		expect(fetch.mock.calls[0][1].headers).toMatchObject({ 'Content-Type': 'application/json', 'X-KubePeep-CSRF': 'nonce' })
		expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ kind: 'Deployment', namespace: 'portal', name: 'api' })
		expect(result.investigation.target.uid).toBe('uid-api')
		expect(result.run.state).toBe('complete')
		expect(result.run.findings?.[0].certainty).toBe('Confirmed')
	})
})

describe('runEnvironmentInvestigation', () => {
	it('posts an empty body with the session CSRF nonce and returns the run', async () => {
		const payload = { id: 'run_env', mode: 'Environment', target: { kind: '', namespace: '', name: '' }, generation: 'gen', context: 'dev', clusterProfileId: 1, rulesVersion: 'v1', state: 'complete', revision: 4, createdAt: '2026-12-20T00:00:00Z', deadline: '2026-12-20T00:00:45Z', partial: false, findings: [] }
		const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(payload), { status: 200, headers: { 'Content-Type': 'application/json' } }))
		vi.stubGlobal('fetch', fetch)

		const result = await runEnvironmentInvestigation('nonce')

		expect(fetch.mock.calls[0][0]).toBe('/api/v1/investigations/environment')
		expect(fetch.mock.calls[0][1].method).toBe('POST')
		expect(fetch.mock.calls[0][1].headers).toMatchObject({ 'X-KubePeep-CSRF': 'nonce' })
		expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({})
		expect(result.mode).toBe('Environment')
		expect(result.state).toBe('complete')
	})
})
