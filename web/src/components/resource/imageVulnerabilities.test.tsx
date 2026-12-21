import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router'
import { afterEach, expect, it } from 'vitest'
import type { ImageVulnerabilityReport, Pod } from '../../api/types'
import { podVulnerabilitySummary, reportMatchesPod, reportsForPod, VulnerabilityCounter } from './imageVulnerabilities'

afterEach(cleanup)

function pod(overrides: Partial<Pod> = {}): Pod {
	return {
		namespace: 'payments', name: 'api-abc-xyz', status: 'Running', ready: { current: 1, desired: 1 },
		restarts: 0, node: 'n1', ip: '10.0.0.1', owner: { kind: 'ReplicaSet', name: 'api-abc' }, ageSeconds: 60,
		problematic: false, containers: [{ name: 'api', type: 'regular', state: 'running', status: 'running', reason: null }],
		...overrides,
	}
}

function report(overrides: Partial<ImageVulnerabilityReport> = {}): ImageVulnerabilityReport {
	return {
		namespace: 'payments', resourceKind: 'ReplicaSet', resourceName: 'api-abc', containerName: 'api',
		image: 'library/nginx:1.25', registry: 'index.docker.io', high: 2, critical: 1, vulnerabilities: [], truncated: false,
		...overrides,
	}
}

it('matches a report by owner and container in the same namespace', () => {
	expect(reportMatchesPod(report(), pod())).toBe(true)
	expect(reportMatchesPod(report({ namespace: 'other' }), pod())).toBe(false)
	expect(reportMatchesPod(report({ resourceName: 'other-rs' }), pod())).toBe(false)
	expect(reportMatchesPod(report({ containerName: 'sidecar' }), pod())).toBe(false)
})

it('matches a standalone Pod report by Pod kind and name', () => {
	const standalone = pod({ owner: null, name: 'solo' })
	expect(reportMatchesPod(report({ resourceKind: 'Pod', resourceName: 'solo' }), standalone)).toBe(true)
	expect(reportMatchesPod(report({ resourceKind: 'Pod', resourceName: 'other' }), standalone)).toBe(false)
})

it('sums only fixable HIGH/CRITICAL counts across matching reports', () => {
	const summary = podVulnerabilitySummary(pod(), [report(), report({ high: 1, critical: 0 }), report({ namespace: 'other' })])
	expect(summary).toEqual({ high: 3, critical: 1, scanned: true })
})

it('marks a Pod with no matching report as not scanned', () => {
	expect(podVulnerabilitySummary(pod(), [report({ resourceName: 'other-rs' })])).toEqual({ high: 0, critical: 0, scanned: false })
})

it('reportsForPod filters to matching reports', () => {
	const matching = report()
	const reports = [matching, report({ resourceName: 'other-rs' }), report({ namespace: 'other' })]
	expect(reportsForPod(pod(), reports)).toEqual([matching])
})

function LocationProbe() {
	return <output aria-label="route">{useLocation().pathname}{useLocation().search}</output>
}

it('counter shows colored counts and navigates to the CVEs window filtered to the Pod', () => {
	render(
		<MemoryRouter initialEntries={['/pods']}>
			<VulnerabilityCounter pod={pod()} summary={{ high: 2, critical: 1, scanned: true }} />
			<LocationProbe />
		</MemoryRouter>,
	)
	expect(screen.getByText('1 critical')).toBeInTheDocument()
	expect(screen.getByText('2 high')).toBeInTheDocument()
	fireEvent.click(screen.getByRole('button', { name: 'View CVEs for payments/api-abc-xyz' }))
	expect(screen.getByLabelText('route')).toHaveTextContent('/security/cves?pod=payments%2Fapi-abc-xyz')
})

it('counter shows a dash when the Pod was not scanned', () => {
	render(
		<MemoryRouter>
			<VulnerabilityCounter pod={pod()} summary={{ high: 0, critical: 0, scanned: false }} />
		</MemoryRouter>,
	)
	expect(screen.getByText('—')).toBeInTheDocument()
	expect(screen.queryByRole('button')).not.toBeInTheDocument()
})
